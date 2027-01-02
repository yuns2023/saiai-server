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
	"github.com/Wei-Shaw/sub2api/internal/pkg/grok"
)

// Grok switch setting keys. Absent or any value other than exactly "true" is
// off (fail closed).
const (
	SettingKeyGrokPlatformEnabled    = "grok_platform_enabled"
	SettingKeyGrokUserVisibleEnabled = "grok_user_visible_enabled"
	SettingKeyGrokSchedulingEnabled  = "grok_scheduling_enabled"
	SettingKeyGrokGatewayEnabled     = "grok_gateway_enabled"

	// Outbound client identity normalization settings. NormalizeEnabled defaults
	// to true unless explicitly stored as "false".
	SettingKeyGrokUANormalizeEnabled = "grok_ua_normalize_enabled"
	SettingKeyGrokClientVersion      = "grok_client_version"
	SettingKeyGrokClientIdentifier   = "grok_client_identifier"
)

var grokSwitchKeys = []string{
	SettingKeyGrokPlatformEnabled,
	SettingKeyGrokUserVisibleEnabled,
	SettingKeyGrokSchedulingEnabled,
	SettingKeyGrokGatewayEnabled,
}

var grokClientIdentityKeys = []string{
	SettingKeyGrokUANormalizeEnabled,
	SettingKeyGrokClientVersion,
	SettingKeyGrokClientIdentifier,
}

var grokAllRefreshKeys = []string{
	SettingKeyGrokPlatformEnabled,
	SettingKeyGrokUserVisibleEnabled,
	SettingKeyGrokSchedulingEnabled,
	SettingKeyGrokGatewayEnabled,
	SettingKeyGrokUANormalizeEnabled,
	SettingKeyGrokClientVersion,
	SettingKeyGrokClientIdentifier,
}

// GrokSwitches is the stored (not dependency-applied) switch state.
type GrokSwitches = domain.GrokSwitches

// GrokClientIdentity is the outbound client version/UA normalization policy.
type GrokClientIdentity = domain.GrokClientIdentity

// GrokClientIdentityUpdate is a partial update: nil keeps the stored value.
type GrokClientIdentityUpdate struct {
	NormalizeEnabled *bool   `json:"normalize_enabled"`
	ClientIdentifier *string `json:"client_identifier"`
	ClientVersion    *string `json:"client_version"`
}

// ErrGrokClientIdentityInvalid reports an invalid client_identifier or client_version update.
var ErrGrokClientIdentityInvalid = errors.New("grok client identity: invalid client_identifier or client_version")

// ParseGrokClientIdentity reads stored values; NormalizeEnabled defaults to
// true unless explicitly stored as "false".
func ParseGrokClientIdentity(values map[string]string) GrokClientIdentity {
	norm := domain.DefaultGrokClientIdentity()
	if raw, ok := values[SettingKeyGrokUANormalizeEnabled]; ok {
		switch strings.TrimSpace(raw) {
		case "false":
			norm.NormalizeEnabled = false
		case "true":
			norm.NormalizeEnabled = true
		}
	}
	if ident := strings.TrimSpace(values[SettingKeyGrokClientIdentifier]); grok.ValidateClientIdentifier(ident) {
		norm.ClientIdentifier = ident
	}
	if ver := strings.TrimSpace(values[SettingKeyGrokClientVersion]); grok.ValidateClientVersion(ver) {
		norm.ClientVersion = ver
	}
	return norm.Normalized()
}

// GrokSwitchesUpdate is a partial update: nil keeps the stored value.
type GrokSwitchesUpdate struct {
	PlatformEnabled    *bool `json:"platform_enabled"`
	UserVisibleEnabled *bool `json:"user_visible_enabled"`
	SchedulingEnabled  *bool `json:"scheduling_enabled"`
	GatewayEnabled     *bool `json:"gateway_enabled"`
}

// ParseGrokSwitches reads stored values; only exactly "true" is on.
func ParseGrokSwitches(values map[string]string) GrokSwitches {
	return GrokSwitches{
		PlatformEnabled:    values[SettingKeyGrokPlatformEnabled] == "true",
		UserVisibleEnabled: values[SettingKeyGrokUserVisibleEnabled] == "true",
		SchedulingEnabled:  values[SettingKeyGrokSchedulingEnabled] == "true",
		GatewayEnabled:     values[SettingKeyGrokGatewayEnabled] == "true",
	}
}

// DefaultGrokSwitchRefreshInterval bounds how long another replica keeps an
// old switch state after a change.
const DefaultGrokSwitchRefreshInterval = 10 * time.Second

const grokSwitchReadTimeout = 5 * time.Second

// GrokSwitchService loads the grok switches from the settings table into the
// process-wide gate (domain.SetGrokSwitches) at start, every interval, and
// right after an admin update. A failed read publishes "all off" (fail closed).
type GrokSwitchService struct {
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

// NewGrokSwitchService creates the service (not started).
func NewGrokSwitchService(settingRepo SettingRepository, interval time.Duration) *GrokSwitchService {
	if interval <= 0 {
		interval = DefaultGrokSwitchRefreshInterval
	}
	rebuildCtx, rebuildCancel := context.WithCancel(context.Background())
	return &GrokSwitchService{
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
// at registration time.
func (s *GrokSwitchService) SetOnSchedulingEnabled(fn func(context.Context)) {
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
	alreadyEnabled := domain.GrokSchedulingEnabled()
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
func (s *GrokSwitchService) SetOnUserVisibleChanged(fn func()) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.onUserVisibleChanged = fn
	s.mu.Unlock()
}

func (s *GrokSwitchService) notifyUserVisibleChanged() {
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

func (s *GrokSwitchService) signalSchedulingEnabled() {
	if s == nil || s.rebuildNotifyCh == nil {
		return
	}
	select {
	case s.rebuildNotifyCh <- struct{}{}:
	default:
	}
}

func (s *GrokSwitchService) runRebuildWorker() {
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
func (s *GrokSwitchService) Get(ctx context.Context) (GrokSwitches, error) {
	if s == nil || s.settingRepo == nil {
		return GrokSwitches{}, fmt.Errorf("grok switches: no setting repository")
	}
	values, err := s.settingRepo.GetMultiple(ctx, grokSwitchKeys)
	if err != nil {
		return GrokSwitches{}, fmt.Errorf("grok switches: %w", err)
	}
	return ParseGrokSwitches(values), nil
}

// ErrGrokSwitchWriteFailed: the settings write failed; whether any row changed
// is unknown (re-read to see the stored state).
var ErrGrokSwitchWriteFailed = errors.New("grok switches: write failed, stored state unknown")

// ErrGrokSwitchReloadFailed: the settings write succeeded but reading it back
// failed. This process now runs with every switch off (fail closed) until the
// next successful refresh.
var ErrGrokSwitchReloadFailed = errors.New("grok switches: saved, but reload failed; this replica runs with all switches off until the next refresh")

// Refresh publishes the stored switches to this process. On a read error it
// publishes all off and returns the error.
func (s *GrokSwitchService) Refresh(ctx context.Context) error {
	_, userVisibleChanged, err := s.refresh(ctx)
	if userVisibleChanged {
		s.notifyUserVisibleChanged()
	}
	return err
}

func (s *GrokSwitchService) refresh(ctx context.Context) (GrokSwitches, bool, error) {
	if s == nil {
		prevEff := domain.CurrentGrokSwitches()
		domain.SetGrokSwitches(GrokSwitches{})
		return GrokSwitches{}, prevEff.UserVisibleEnabled, fmt.Errorf("grok switches: no setting repository")
	}
	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), grokSwitchReadTimeout)
	defer cancel()
	s.mu.Lock()
	prevEff := domain.CurrentGrokSwitches()
	if s.settingRepo == nil {
		domain.SetGrokSwitches(GrokSwitches{})
		userVisibleChanged := prevEff.UserVisibleEnabled
		s.mu.Unlock()
		return GrokSwitches{}, userVisibleChanged, fmt.Errorf("grok switches: no setting repository")
	}
	values, err := s.settingRepo.GetMultiple(readCtx, grokAllRefreshKeys)
	if err != nil {
		// Switches fail closed to all-off; client identity keeps its last-known-good
		// (or default) policy so transient DB reads never leak raw client versions.
		domain.SetGrokSwitches(GrokSwitches{})
		userVisibleChanged := prevEff.UserVisibleEnabled
		s.mu.Unlock()
		return GrokSwitches{}, userVisibleChanged, fmt.Errorf("grok switches: %w", err)
	}
	sw := ParseGrokSwitches(values)
	identity := ParseGrokClientIdentity(values)
	domain.SetGrokSwitches(sw)
	domain.SetGrokClientIdentity(identity)
	nextEff := domain.CurrentGrokSwitches()
	shouldNotify := !prevEff.SchedulingEnabled && nextEff.SchedulingEnabled
	userVisibleChanged := prevEff.UserVisibleEnabled != nextEff.UserVisibleEnabled
	s.mu.Unlock()
	if shouldNotify {
		s.signalSchedulingEnabled()
	}
	return sw, userVisibleChanged, nil
}

// GetClientIdentity reads the stored Grok outbound client identity policy from
// the database without mutating process-wide state.
func (s *GrokSwitchService) GetClientIdentity(ctx context.Context) (GrokClientIdentity, error) {
	if s == nil || s.settingRepo == nil {
		return GrokClientIdentity{}, fmt.Errorf("grok client identity: no setting repository")
	}
	values, err := s.settingRepo.GetMultiple(ctx, grokClientIdentityKeys)
	if err != nil {
		return GrokClientIdentity{}, fmt.Errorf("grok client identity: %w", err)
	}
	return ParseGrokClientIdentity(values), nil
}

// UpdateClientIdentityWithBefore validates and persists partial updates to the
// Grok outbound client identity policy, then republishes only the identity
// state (leaving feature-gate switches untouched).
func (s *GrokSwitchService) UpdateClientIdentityWithBefore(ctx context.Context, in GrokClientIdentityUpdate) (before GrokClientIdentity, beforeErr error, after GrokClientIdentity, err error) {
	if s == nil || s.settingRepo == nil {
		return GrokClientIdentity{}, fmt.Errorf("grok client identity: no setting repository"), GrokClientIdentity{}, fmt.Errorf("grok client identity: no setting repository")
	}
	values := map[string]string{}
	if in.NormalizeEnabled != nil {
		values[SettingKeyGrokUANormalizeEnabled] = fmt.Sprintf("%t", *in.NormalizeEnabled)
	}
	if in.ClientIdentifier != nil {
		ident := strings.TrimSpace(*in.ClientIdentifier)
		if !grok.ValidateClientIdentifier(ident) {
			return GrokClientIdentity{}, nil, GrokClientIdentity{}, ErrGrokClientIdentityInvalid
		}
		values[SettingKeyGrokClientIdentifier] = ident
	}
	if in.ClientVersion != nil {
		ver := strings.TrimSpace(*in.ClientVersion)
		if !grok.ValidateClientVersion(ver) {
			return GrokClientIdentity{}, nil, GrokClientIdentity{}, ErrGrokClientIdentityInvalid
		}
		values[SettingKeyGrokClientVersion] = ver
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	before, beforeErr = s.GetClientIdentity(ctx)
	if len(values) > 0 {
		if writeErr := s.settingRepo.SetMultiple(ctx, values); writeErr != nil {
			_, _ = s.refreshClientIdentity(ctx)
			return before, beforeErr, GrokClientIdentity{}, fmt.Errorf("%w: %v", ErrGrokSwitchWriteFailed, writeErr)
		}
	}
	after, reloadErr := s.refreshClientIdentity(ctx)
	if reloadErr != nil {
		return before, beforeErr, GrokClientIdentity{}, fmt.Errorf("%w: %v", ErrGrokSwitchReloadFailed, reloadErr)
	}
	return before, beforeErr, after, nil
}

func (s *GrokSwitchService) refreshClientIdentity(ctx context.Context) (GrokClientIdentity, error) {
	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), grokSwitchReadTimeout)
	defer cancel()
	s.mu.Lock()
	defer s.mu.Unlock()
	id, err := s.GetClientIdentity(readCtx)
	if err != nil {
		return GrokClientIdentity{}, err
	}
	domain.SetGrokClientIdentity(id)
	return id, nil
}

// Update writes the given switches (nil keeps the stored value), then
// republishes this process's state and returns the stored state read back
// by that refresh.
func (s *GrokSwitchService) Update(ctx context.Context, in GrokSwitchesUpdate) (GrokSwitches, error) {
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
func (s *GrokSwitchService) UpdateWithBefore(ctx context.Context, in GrokSwitchesUpdate) (before GrokSwitches, beforeErr error, after GrokSwitches, err error) {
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

func (s *GrokSwitchService) updateLocked(ctx context.Context, in GrokSwitchesUpdate) (GrokSwitches, bool, error) {
	values := map[string]string{}
	put := func(key string, v *bool) {
		if v != nil {
			values[key] = fmt.Sprintf("%t", *v)
		}
	}
	put(SettingKeyGrokPlatformEnabled, in.PlatformEnabled)
	put(SettingKeyGrokUserVisibleEnabled, in.UserVisibleEnabled)
	put(SettingKeyGrokSchedulingEnabled, in.SchedulingEnabled)
	put(SettingKeyGrokGatewayEnabled, in.GatewayEnabled)
	if len(values) > 0 {
		if err := s.settingRepo.SetMultiple(ctx, values); err != nil {
			_, userVisibleChanged, _ := s.refresh(ctx)
			return GrokSwitches{}, userVisibleChanged, fmt.Errorf("%w: %v", ErrGrokSwitchWriteFailed, err)
		}
	}
	sw, userVisibleChanged, err := s.refresh(ctx)
	if err != nil {
		return GrokSwitches{}, userVisibleChanged, fmt.Errorf("%w: %v", ErrGrokSwitchReloadFailed, err)
	}
	return sw, userVisibleChanged, nil
}

// Start loads the switches once and keeps refreshing them every interval.
func (s *GrokSwitchService) Start() {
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
		slog.Warn("grok_switches.refresh_failed", "error", err)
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
					slog.Warn("grok_switches.refresh_failed", "error", err)
				}
			}
		}
	}()
}

// Stop ends the refresh loop and waits for any async scheduling rebuild callback.
func (s *GrokSwitchService) Stop() {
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
