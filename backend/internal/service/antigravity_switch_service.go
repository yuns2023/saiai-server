package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
)

// Antigravity switch setting keys (PR-G1). Absent or any value other than
// exactly "true" is off. None of them is a retired key removed by migration 149.
const (
	SettingKeyAntigravityPlatformEnabled    = "antigravity_platform_enabled"
	SettingKeyAntigravityUserVisibleEnabled = "antigravity_user_visible_enabled"
	SettingKeyAntigravitySchedulingEnabled  = "antigravity_scheduling_enabled"
	SettingKeyAntigravityGatewayEnabled     = "antigravity_gateway_enabled"

	// Outbound User-Agent normalization settings. NormalizeEnabled defaults to
	// true unless explicitly stored as "false".
	SettingKeyAntigravityUANormalizeEnabled = "antigravity_ua_normalize_enabled"
	SettingKeyAntigravityClientVersion      = "antigravity_client_version"
	SettingKeyAntigravityClientCL           = "antigravity_client_cl"
)

var antigravitySwitchKeys = []string{
	SettingKeyAntigravityPlatformEnabled,
	SettingKeyAntigravityUserVisibleEnabled,
	SettingKeyAntigravitySchedulingEnabled,
	SettingKeyAntigravityGatewayEnabled,
}

var antigravityClientIdentityKeys = []string{
	SettingKeyAntigravityUANormalizeEnabled,
	SettingKeyAntigravityClientVersion,
	SettingKeyAntigravityClientCL,
}

var antigravityAllRefreshKeys = []string{
	SettingKeyAntigravityPlatformEnabled,
	SettingKeyAntigravityUserVisibleEnabled,
	SettingKeyAntigravitySchedulingEnabled,
	SettingKeyAntigravityGatewayEnabled,
	SettingKeyAntigravityUANormalizeEnabled,
	SettingKeyAntigravityClientVersion,
	SettingKeyAntigravityClientCL,
}

// AntigravitySwitches is the stored (not dependency-applied) switch state.
type AntigravitySwitches = domain.AntigravitySwitches

// AntigravityClientIdentity is the outbound User-Agent normalization policy.
type AntigravityClientIdentity = domain.AntigravityClientIdentity

// AntigravityClientIdentityUpdate is a partial update: nil keeps the stored value.
type AntigravityClientIdentityUpdate struct {
	NormalizeEnabled *bool   `json:"normalize_enabled"`
	ClientVersion    *string `json:"client_version"`
	ClientCL         *string `json:"client_cl"`
}

// ErrAntigravityClientIdentityInvalid reports an invalid client_version or client_cl update.
var ErrAntigravityClientIdentityInvalid = errors.New("antigravity client identity: invalid client_version or client_cl")

// ParseAntigravityClientIdentity reads stored values; NormalizeEnabled defaults
// to true unless explicitly stored as "false".
func ParseAntigravityClientIdentity(values map[string]string) AntigravityClientIdentity {
	norm := domain.DefaultAntigravityClientIdentity()
	if raw, ok := values[SettingKeyAntigravityUANormalizeEnabled]; ok {
		switch strings.TrimSpace(raw) {
		case "false":
			norm.NormalizeEnabled = false
		case "true":
			norm.NormalizeEnabled = true
		}
	}
	if v := strings.TrimSpace(values[SettingKeyAntigravityClientVersion]); antigravity.ValidateClientVersion(v) {
		norm.ClientVersion = v
	}
	if cl := strings.TrimSpace(values[SettingKeyAntigravityClientCL]); antigravity.ValidateClientCL(cl) {
		norm.ClientCL = cl
	}
	return norm.Normalized()
}

// AntigravitySwitchesUpdate is a partial update: nil keeps the stored value.
type AntigravitySwitchesUpdate struct {
	PlatformEnabled    *bool `json:"platform_enabled"`
	UserVisibleEnabled *bool `json:"user_visible_enabled"`
	SchedulingEnabled  *bool `json:"scheduling_enabled"`
	GatewayEnabled     *bool `json:"gateway_enabled"`
}

// ParseAntigravitySwitches reads stored values; only exactly "true" is on.
func ParseAntigravitySwitches(values map[string]string) AntigravitySwitches {
	return AntigravitySwitches{
		PlatformEnabled:    values[SettingKeyAntigravityPlatformEnabled] == "true",
		UserVisibleEnabled: values[SettingKeyAntigravityUserVisibleEnabled] == "true",
		SchedulingEnabled:  values[SettingKeyAntigravitySchedulingEnabled] == "true",
		GatewayEnabled:     values[SettingKeyAntigravityGatewayEnabled] == "true",
	}
}

// DefaultAntigravitySwitchRefreshInterval bounds how long another replica keeps
// an old switch state after a change.
const DefaultAntigravitySwitchRefreshInterval = 10 * time.Second

const antigravitySwitchReadTimeout = 5 * time.Second

// AntigravitySwitchService loads the antigravity switches from the settings
// table into the process-wide gate (domain.SetAntigravitySwitches) at start,
// every interval and right after an admin update. A failed read publishes
// "all off" (fail closed): the switches only ever widen access.
type AntigravitySwitchService struct {
	settingRepo SettingRepository
	interval    time.Duration

	writeMu sync.Mutex // serializes Update/UpdateWithBefore (lock order: writeMu -> mu)
	mu      sync.Mutex // serializes Refresh/Update publication, callback registration, and Start/Stop state

	onSchedulingEnabled  func(context.Context)
	onUserVisibleChanged func()
	rebuildNotifyCh      chan struct{}
	rebuildWorkerStarted bool
	rebuildCtx           context.Context
	rebuildCancel        context.CancelFunc

	stopCh   chan struct{}
	stopOnce sync.Once
	wg       sync.WaitGroup
	started  bool
	stopped  bool
}

// NewAntigravitySwitchService creates the service (not started).
func NewAntigravitySwitchService(settingRepo SettingRepository, interval time.Duration) *AntigravitySwitchService {
	if interval <= 0 {
		interval = DefaultAntigravitySwitchRefreshInterval
	}
	rebuildCtx, rebuildCancel := context.WithCancel(context.Background())
	return &AntigravitySwitchService{
		settingRepo:     settingRepo,
		interval:        interval,
		rebuildNotifyCh: make(chan struct{}, 1),
		rebuildCtx:      rebuildCtx,
		rebuildCancel:   rebuildCancel,
		stopCh:          make(chan struct{}),
	}
}

// SetOnSchedulingEnabled registers a callback invoked asynchronously (without
// holding mu or writeMu) whenever the effective SchedulingEnabled switch
// transitions from false to true, and immediately once if it is already true
// at registration time. Concurrent notifications coalesce in a buffered
// size-1 channel so a trailing rebuild is never dropped.
func (s *AntigravitySwitchService) SetOnSchedulingEnabled(fn func(context.Context)) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.onSchedulingEnabled = fn
	if fn == nil || s.stopped {
		s.mu.Unlock()
		return
	}
	startWorker := !s.rebuildWorkerStarted
	if startWorker {
		s.rebuildWorkerStarted = true
		s.wg.Add(1)
	}
	alreadyEnabled := domain.AntigravitySchedulingEnabled()
	s.mu.Unlock()

	if startWorker {
		go s.runRebuildWorker()
	}
	if alreadyEnabled {
		s.signalSchedulingEnabled()
	}
}

// SetOnUserVisibleChanged registers a callback invoked outside both mu and
// writeMu whenever the effective UserVisibleEnabled switch changes (including
// fail-closed true -> false transitions on read errors).
func (s *AntigravitySwitchService) SetOnUserVisibleChanged(fn func()) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.onUserVisibleChanged = fn
	s.mu.Unlock()
}

func (s *AntigravitySwitchService) notifyUserVisibleChanged() {
	if s == nil {
		return
	}
	s.mu.Lock()
	fn := s.onUserVisibleChanged
	s.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func (s *AntigravitySwitchService) signalSchedulingEnabled() {
	if s == nil || s.rebuildNotifyCh == nil {
		return
	}
	select {
	case s.rebuildNotifyCh <- struct{}{}:
	default:
	}
}

func (s *AntigravitySwitchService) runRebuildWorker() {
	defer s.wg.Done()
	for {
		select {
		case <-s.stopCh:
			return
		case <-s.rebuildNotifyCh:
			s.mu.Lock()
			fn := s.onSchedulingEnabled
			stopped := s.stopped
			ctx := s.rebuildCtx
			s.mu.Unlock()
			if stopped || fn == nil {
				continue
			}
			fn(ctx)
		}
	}
}

// Get reads the stored switches from the database (not the process cache).
func (s *AntigravitySwitchService) Get(ctx context.Context) (AntigravitySwitches, error) {
	if s == nil || s.settingRepo == nil {
		return AntigravitySwitches{}, fmt.Errorf("antigravity switches: no setting repository")
	}
	values, err := s.settingRepo.GetMultiple(ctx, antigravitySwitchKeys)
	if err != nil {
		return AntigravitySwitches{}, fmt.Errorf("antigravity switches: %w", err)
	}
	return ParseAntigravitySwitches(values), nil
}

// ErrAntigravitySwitchWriteFailed: the settings write failed; whether any
// row changed is unknown (re-read to see the stored state).
var ErrAntigravitySwitchWriteFailed = errors.New("antigravity switches: write failed, stored state unknown")

// ErrAntigravitySwitchReloadFailed: the settings write succeeded but reading
// it back failed. This process now runs with every switch off (fail closed)
// until the next successful refresh.
var ErrAntigravitySwitchReloadFailed = errors.New("antigravity switches: saved, but reload failed; this replica runs with all switches off until the next refresh")

// Refresh publishes the stored switches to this process. On a read error it
// publishes all off and returns the error. It is the only place that
// changes the runtime state: Get (used by the admin GET) never does, so a
// failed admin read leaves the running switches as they are.
func (s *AntigravitySwitchService) Refresh(ctx context.Context) error {
	_, userVisibleChanged, err := s.refresh(ctx)
	if userVisibleChanged {
		s.notifyUserVisibleChanged()
	}
	return err
}

// refresh is Refresh returning the stored state it read and published, and
// whether the effective UserVisibleEnabled state changed.
func (s *AntigravitySwitchService) refresh(ctx context.Context) (AntigravitySwitches, bool, error) {
	if s == nil {
		prevEff := domain.CurrentAntigravitySwitches()
		domain.SetAntigravitySwitches(AntigravitySwitches{})
		return AntigravitySwitches{}, prevEff.UserVisibleEnabled, fmt.Errorf("antigravity switches: no setting repository")
	}
	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), antigravitySwitchReadTimeout)
	defer cancel()
	s.mu.Lock()
	prevEff := domain.CurrentAntigravitySwitches()
	if s.settingRepo == nil {
		domain.SetAntigravitySwitches(AntigravitySwitches{})
		userVisibleChanged := prevEff.UserVisibleEnabled
		s.mu.Unlock()
		return AntigravitySwitches{}, userVisibleChanged, fmt.Errorf("antigravity switches: no setting repository")
	}
	values, err := s.settingRepo.GetMultiple(readCtx, antigravityAllRefreshKeys)
	if err != nil {
		// Switches fail closed to all-off; client identity keeps its last-known-good
		// (or default) policy so transient DB reads never leak raw client UAs.
		domain.SetAntigravitySwitches(AntigravitySwitches{})
		userVisibleChanged := prevEff.UserVisibleEnabled
		s.mu.Unlock()
		return AntigravitySwitches{}, userVisibleChanged, fmt.Errorf("antigravity switches: %w", err)
	}
	sw := ParseAntigravitySwitches(values)
	identity := ParseAntigravityClientIdentity(values)
	domain.SetAntigravitySwitches(sw)
	domain.SetAntigravityClientIdentity(identity)
	nextEff := domain.CurrentAntigravitySwitches()
	shouldNotify := !prevEff.SchedulingEnabled && nextEff.SchedulingEnabled
	userVisibleChanged := prevEff.UserVisibleEnabled != nextEff.UserVisibleEnabled
	s.mu.Unlock()
	if shouldNotify {
		s.signalSchedulingEnabled()
	}
	return sw, userVisibleChanged, nil
}

// GetClientIdentity reads the stored Antigravity outbound User-Agent policy
// from the database without mutating process-wide state.
func (s *AntigravitySwitchService) GetClientIdentity(ctx context.Context) (AntigravityClientIdentity, error) {
	if s == nil || s.settingRepo == nil {
		return AntigravityClientIdentity{}, fmt.Errorf("antigravity client identity: no setting repository")
	}
	values, err := s.settingRepo.GetMultiple(ctx, antigravityClientIdentityKeys)
	if err != nil {
		return AntigravityClientIdentity{}, fmt.Errorf("antigravity client identity: %w", err)
	}
	return ParseAntigravityClientIdentity(values), nil
}

// UpdateClientIdentityWithBefore validates and persists partial updates to the
// Antigravity outbound User-Agent policy, then republishes only the client
// identity state (leaving feature-gate switches untouched).
func (s *AntigravitySwitchService) UpdateClientIdentityWithBefore(ctx context.Context, in AntigravityClientIdentityUpdate) (before AntigravityClientIdentity, beforeErr error, after AntigravityClientIdentity, err error) {
	if s == nil || s.settingRepo == nil {
		return AntigravityClientIdentity{}, fmt.Errorf("antigravity client identity: no setting repository"), AntigravityClientIdentity{}, fmt.Errorf("antigravity client identity: no setting repository")
	}
	values := map[string]string{}
	if in.NormalizeEnabled != nil {
		values[SettingKeyAntigravityUANormalizeEnabled] = fmt.Sprintf("%t", *in.NormalizeEnabled)
	}
	if in.ClientVersion != nil {
		v := strings.TrimSpace(*in.ClientVersion)
		if !antigravity.ValidateClientVersion(v) {
			return AntigravityClientIdentity{}, nil, AntigravityClientIdentity{}, ErrAntigravityClientIdentityInvalid
		}
		values[SettingKeyAntigravityClientVersion] = v
	}
	if in.ClientCL != nil {
		cl := strings.TrimSpace(*in.ClientCL)
		if !antigravity.ValidateClientCL(cl) {
			return AntigravityClientIdentity{}, nil, AntigravityClientIdentity{}, ErrAntigravityClientIdentityInvalid
		}
		values[SettingKeyAntigravityClientCL] = cl
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	before, beforeErr = s.GetClientIdentity(ctx)
	if len(values) > 0 {
		if writeErr := s.settingRepo.SetMultiple(ctx, values); writeErr != nil {
			_, _ = s.refreshClientIdentity(ctx)
			return before, beforeErr, AntigravityClientIdentity{}, fmt.Errorf("%w: %v", ErrAntigravitySwitchWriteFailed, writeErr)
		}
	}
	after, reloadErr := s.refreshClientIdentity(ctx)
	if reloadErr != nil {
		return before, beforeErr, AntigravityClientIdentity{}, fmt.Errorf("%w: %v", ErrAntigravitySwitchReloadFailed, reloadErr)
	}
	return before, beforeErr, after, nil
}

func (s *AntigravitySwitchService) refreshClientIdentity(ctx context.Context) (AntigravityClientIdentity, error) {
	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), antigravitySwitchReadTimeout)
	defer cancel()
	s.mu.Lock()
	defer s.mu.Unlock()
	id, err := s.GetClientIdentity(readCtx)
	if err != nil {
		return AntigravityClientIdentity{}, err
	}
	domain.SetAntigravityClientIdentity(id)
	return id, nil
}

// Update writes the given switches (nil keeps the stored value), then
// republishes this process's state and returns the stored state read back
// by that refresh. Other replicas follow within one interval.
func (s *AntigravitySwitchService) Update(ctx context.Context, in AntigravitySwitchesUpdate) (AntigravitySwitches, error) {
	s.writeMu.Lock()
	after, userVisibleChanged, err := s.updateLocked(ctx, in)
	s.writeMu.Unlock()
	if userVisibleChanged {
		s.notifyUserVisibleChanged()
	}
	return after, err
}

// UpdateWithBefore reads the pre-update stored state, writes the given
// switches, and refreshes this process under one write lock so concurrent
// admin updates produce consistent before/after audit states.
func (s *AntigravitySwitchService) UpdateWithBefore(ctx context.Context, in AntigravitySwitchesUpdate) (before AntigravitySwitches, beforeErr error, after AntigravitySwitches, err error) {
	s.writeMu.Lock()
	before, beforeErr = s.Get(ctx)
	var userVisibleChanged bool
	after, userVisibleChanged, err = s.updateLocked(ctx, in)
	s.writeMu.Unlock()
	if userVisibleChanged {
		s.notifyUserVisibleChanged()
	}
	return before, beforeErr, after, err
}

func (s *AntigravitySwitchService) updateLocked(ctx context.Context, in AntigravitySwitchesUpdate) (AntigravitySwitches, bool, error) {
	values := map[string]string{}
	put := func(key string, v *bool) {
		if v != nil {
			values[key] = fmt.Sprintf("%t", *v)
		}
	}
	put(SettingKeyAntigravityPlatformEnabled, in.PlatformEnabled)
	put(SettingKeyAntigravityUserVisibleEnabled, in.UserVisibleEnabled)
	put(SettingKeyAntigravitySchedulingEnabled, in.SchedulingEnabled)
	put(SettingKeyAntigravityGatewayEnabled, in.GatewayEnabled)
	if len(values) > 0 {
		if err := s.settingRepo.SetMultiple(ctx, values); err != nil {
			// Unknown outcome: republish whatever is stored now.
			_, userVisibleChanged, _ := s.refresh(ctx)
			return AntigravitySwitches{}, userVisibleChanged, fmt.Errorf("%w: %v", ErrAntigravitySwitchWriteFailed, err)
		}
	}
	sw, userVisibleChanged, err := s.refresh(ctx)
	if err != nil {
		return AntigravitySwitches{}, userVisibleChanged, fmt.Errorf("%w: %v", ErrAntigravitySwitchReloadFailed, err)
	}
	return sw, userVisibleChanged, nil
}

// Start loads the switches once and keeps refreshing them every interval.
func (s *AntigravitySwitchService) Start() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.started || s.stopped {
		s.mu.Unlock()
		return
	}
	s.started = true
	s.wg.Add(1)
	s.mu.Unlock()
	if err := s.Refresh(context.Background()); err != nil {
		slog.Warn("antigravity_switches.refresh_failed", "error", err)
	}
	go func() {
		defer s.wg.Done()
		select {
		case <-s.stopCh:
			return
		default:
		}
		ticker := time.NewTicker(s.interval)
		defer ticker.Stop()
		for {
			select {
			case <-s.stopCh:
				return
			case <-ticker.C:
				if err := s.Refresh(context.Background()); err != nil {
					slog.Warn("antigravity_switches.refresh_failed", "error", err)
				}
			}
		}
	}()
}

// Stop ends the refresh loop and waits for any async scheduling rebuild callback.
func (s *AntigravitySwitchService) Stop() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.stopped = true
	s.stopOnce.Do(func() {
		close(s.stopCh)
		if s.rebuildCancel != nil {
			s.rebuildCancel()
		}
	})
	s.mu.Unlock()
	s.wg.Wait()
}
