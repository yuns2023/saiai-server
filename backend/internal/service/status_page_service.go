package service

import (
	"context"
	"errors"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/shopspring/decimal"
	"go.uber.org/zap"
	"golang.org/x/sync/singleflight"
)

// Public status page (GET /api/v1/status): per free-pricing (ask) tier,
// whether a new device of an ordinary buyer would find room right now.
//
// The check is read-only: it reuses the judgements of the buyer admission
// (EvaluateMarketAdmission's buyer branch, MarketAccountIneligibleReason,
// Account.IsSchedulable, accountAllowsUser, the 5h new-session gate) and of
// the market device registry's new-device branch
// (GetOrCreateCarpoolDeviceMarket), on one database snapshot plus batched
// Redis reads. It never calls the scheduler or the device admission and never
// writes anything (no slots, sessions, device or refusal records).
//
// What the page does not judge: the buyer's own key (max price, balance,
// model), per-request limits (concurrency slots, RPM, window cost) and
// model-specific limits.

// Status tier states (contract: unknown values render as unknown).
const (
	StatusTierAvailable = "available"
	StatusTierBusy      = "busy"
	StatusTierClosed    = "closed"
	StatusTierUnknown   = "unknown"
)

const (
	statusSnapshotTTL         = 30 * time.Second
	statusFailureTTL          = 5 * time.Second
	statusFailureJitter       = 3 * time.Second
	statusRefreshTimeout      = 5 * time.Second
	statusScanBudget          = 2 * time.Second
	statusCatalogTrustTTL     = 10 * time.Minute
	statusSettingsTTL         = 2 * time.Second
	statusRoomBatchSize       = 64
	statusWarnInterval        = time.Hour
	statusSingleflightKey     = "status_snapshot"
	statusSettingsReadTimeout = 2 * time.Second
)

var (
	// ErrStatusPageDisabled: the site has the page off (the route answers 404).
	ErrStatusPageDisabled = infraerrors.NotFound("NOT_FOUND", "Not found")
	// ErrStatusUnavailable: the catalog could not be read and no trusted copy
	// exists (contract: 503 STATUS_UNAVAILABLE, never a fake green).
	ErrStatusUnavailable = infraerrors.ServiceUnavailable("STATUS_UNAVAILABLE", "We couldn't verify the status right now")
)

// StatusPage is one answer of the status page.
type StatusPage struct {
	GeneratedAt time.Time
	Maintenance MaintenanceStatus
	Notice      *StatusNotice
	Tiers       []StatusTier
}

// StatusTier is one public tier (group id and name only).
type StatusTier struct {
	ID    int64
	Name  string
	State string
}

// StatusSupply is the database part of a check (one snapshot).
type StatusSupply struct {
	MarketEnabled      bool
	FreePricingEnabled bool
	// Tiers: the public Anthropic ask tiers in the Key form's order
	// (sort_order, id), inactive ones included.
	Tiers []StatusSupplyTier
	// ListingsReadError: the tiers were read but their listings or account
	// facts were not (open tiers are unknown, not a 503).
	ListingsReadError error
}

// StatusSupplyTier is one tier and its listed accounts.
type StatusSupplyTier struct {
	GroupID  int64
	Name     string
	Active   bool
	Plan     *string
	AskRange *MarketAskRange
	Listings []StatusSupplyListing
}

// StatusSupplyListing is one 'listed' row whose selected group is the tier.
type StatusSupplyListing struct {
	AccountID          int64
	ListingOwnerUserID int64
	ListingPlan        *string
	AskRate            *decimal.Decimal
	// Account: the live account (nil when missing or deleted).
	Account *Account
	// AccountUnreadable: the account row exists but its stored JSON did not
	// decode (the listing is unknown, not missing).
	AccountUnreadable bool
	// MarketMember: the account has a source='market' membership in the tier.
	MarketMember bool
	// OwnerUserStatus: status of the listing owner ("" = missing/deleted).
	OwnerUserStatus string
	// LatestOwnerEventOwner: new owner of the latest owner event (nil = none).
	LatestOwnerEventOwner *int64
}

// StatusSupplyReader reads the catalog, listings and account facts in one
// read-only snapshot.
type StatusSupplyReader interface {
	// LoadStatusSupply: withListings=false reads the switches and the tier
	// list only (maintenance: no supply scan).
	LoadStatusSupply(ctx context.Context, withListings bool) (*StatusSupply, error)
}

// StatusDeviceRoomQuery asks whether an account's device registry has room
// for a new device (Policy nil = no cycle budget).
type StatusDeviceRoomQuery struct {
	AccountID int64
	Limit     int
	Policy    *CarpoolAdmissionPolicy
}

// StatusDeviceRoom is the answer; Known=false when a read failed (connection
// error, timeout, corrupt budget), never treated as zero.
type StatusDeviceRoom struct {
	Known bool
	Room  bool
}

// StatusDeviceRoomReader reads device registries without writing. The
// result has one entry per query, in order.
type StatusDeviceRoomReader interface {
	ReadStatusDeviceRoom(ctx context.Context, queries []StatusDeviceRoomQuery) []StatusDeviceRoom
}

type statusSettings struct {
	enabled  bool
	notice   *StatusNotice
	loadedAt time.Time
}

type statusSnapshot struct {
	tiers       []StatusTier
	generatedAt time.Time
	expiresAt   time.Time
	maintenance bool
	unavailable bool
}

// StatusPageService answers the public status page.
type StatusPageService struct {
	settingRepo SettingRepository
	settings    *SettingService
	supply      StatusSupplyReader
	rooms       StatusDeviceRoomReader
	cfg         *config.Config
	now         func() time.Time
	scanBudget  time.Duration

	settingsMu    sync.Mutex
	settingsCache *statusSettings

	snapshot   atomic.Pointer[statusSnapshot]
	lastGood   atomic.Pointer[statusSnapshot]
	sf         singleflight.Group
	settingsSF singleflight.Group
	lastWarn   sync.Map // event -> *atomic.Int64 (unix seconds)
}

// NewStatusPageService builds the status page service.
func NewStatusPageService(settingRepo SettingRepository, settings *SettingService, supply StatusSupplyReader, rooms StatusDeviceRoomReader, cfg *config.Config) *StatusPageService {
	return &StatusPageService{
		settingRepo: settingRepo,
		settings:    settings,
		supply:      supply,
		rooms:       rooms,
		cfg:         cfg,
		now:         time.Now,
		scanBudget:  statusScanBudget,
	}
}

// Get answers one request. The switch, notice and maintenance state are read
// per request (short caches, ≤ 2 s); the supply check is shared by all
// requests for 30 s (failures for a few seconds).
func (s *StatusPageService) Get(ctx context.Context) (*StatusPage, error) {
	st, err := s.loadSettings(ctx)
	if err != nil {
		return nil, ErrStatusUnavailable
	}
	if !st.enabled {
		return nil, ErrStatusPageDisabled
	}
	now := s.now()
	page := &StatusPage{}
	if st.notice.EffectiveAt(now) {
		n := *st.notice
		page.Notice = &n
	}
	// The maintenance state must be known: an unread switch never lets a
	// cached green through (the page answers "couldn't verify").
	if s.settings != nil {
		m, mErr := s.settings.GetMaintenanceStatus(ctx)
		if mErr != nil {
			s.warn("status_page.maintenance_unreadable", mErr)
			return nil, ErrStatusUnavailable
		}
		if m.Enabled {
			page.Maintenance = m
		}
	}
	snap, err := s.currentSnapshot(ctx, page.Maintenance.Enabled)
	if err != nil {
		return nil, err
	}
	if snap.unavailable {
		return nil, ErrStatusUnavailable
	}
	page.GeneratedAt = snap.generatedAt
	page.Tiers = append([]StatusTier(nil), snap.tiers...)
	return page, nil
}

// loadSettings reads status_page_enabled and status_notice (2 s cache, one
// read per replica at a time with its own timeout). A failed read is an
// error: a stale "enabled" or notice is never served after an admin turned
// it off. A stored notice that does not decode is dropped (logged).
func (s *StatusPageService) loadSettings(ctx context.Context) (*statusSettings, error) {
	now := s.now()
	s.settingsMu.Lock()
	cached := s.settingsCache
	s.settingsMu.Unlock()
	if cached != nil {
		if age := now.Sub(cached.loadedAt); age >= 0 && age < statusSettingsTTL {
			return cached, nil
		}
	}
	ch := s.settingsSF.DoChan("status_settings", func() (any, error) {
		readCtx, cancel := context.WithTimeout(context.Background(), statusSettingsReadTimeout)
		defer cancel()
		return s.settingRepo.GetMultiple(readCtx, []string{SettingKeyStatusPageEnabled, SettingKeyStatusNotice})
	})
	var values map[string]string
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return nil, res.Err
		}
		v, ok := res.Val.(map[string]string)
		if !ok {
			return nil, errors.New("status settings: unexpected result")
		}
		values = v
	}
	st := &statusSettings{enabled: values[SettingKeyStatusPageEnabled] == "true", loadedAt: now}
	if notice, nErr := parseStatusNotice(values[SettingKeyStatusNotice]); nErr != nil {
		s.warn("status_page.notice_invalid", nErr)
	} else {
		st.notice = notice
	}
	s.settingsMu.Lock()
	s.settingsCache = st
	s.settingsMu.Unlock()
	return st, nil
}

// currentSnapshot returns the cached check when it is still valid for the
// current maintenance state, else refreshes it once per process
// (singleflight; the refresh has its own timeout, not the request's).
func (s *StatusPageService) currentSnapshot(ctx context.Context, maintenance bool) (*statusSnapshot, error) {
	if snap := s.snapshot.Load(); snap != nil && snap.maintenance == maintenance && s.now().Before(snap.expiresAt) {
		return snap, nil
	}
	key := statusSingleflightKey
	if maintenance {
		key += ":maintenance"
	}
	ch := s.sf.DoChan(key, func() (any, error) {
		// Re-check: another flight may have finished meanwhile.
		if snap := s.snapshot.Load(); snap != nil && snap.maintenance == maintenance && s.now().Before(snap.expiresAt) {
			return snap, nil
		}
		refreshCtx, cancel := context.WithTimeout(context.Background(), statusRefreshTimeout)
		defer cancel()
		snap := s.refresh(refreshCtx, maintenance)
		s.snapshot.Store(snap)
		return snap, nil
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-ch:
		snap, ok := res.Val.(*statusSnapshot)
		if res.Err != nil || !ok || snap == nil {
			return nil, ErrStatusUnavailable
		}
		return snap, nil
	}
}

// refresh runs one check. A failed database read keeps the last good tier
// list (all unknown, or closed in maintenance) with its own sample time; with
// no trusted copy the result is unavailable (503).
func (s *StatusPageService) refresh(ctx context.Context, maintenance bool) *statusSnapshot {
	supply, err := s.supply.LoadStatusSupply(ctx, !maintenance)
	// Kept with its monotonic reading (TTL and trust checks); the handler
	// formats it in UTC.
	sampledAt := s.now()
	if err != nil {
		s.warn("status_page.refresh_failed", err)
		return s.failedSnapshot(sampledAt, maintenance)
	}
	var (
		tiers      []StatusTier
		readErrors bool
	)
	if maintenance {
		tiers = closedStatusTiers(supply)
	} else {
		tiers, readErrors = s.evaluate(ctx, supply)
	}
	expiresAt := sampledAt.Add(statusSnapshotTTL)
	if readErrors {
		s.warn("status_page.unknown_read_errors", supply.ListingsReadError)
		// An unknown caused by a read error is retried soon, not held 30 s.
		expiresAt = sampledAt.Add(statusFailureTTL + time.Duration(rand.Int64N(int64(statusFailureJitter))))
	}
	snap := &statusSnapshot{
		tiers:       tiers,
		generatedAt: sampledAt,
		expiresAt:   expiresAt,
		maintenance: maintenance,
	}
	s.lastGood.Store(snap)
	return snap
}

func (s *StatusPageService) failedSnapshot(now time.Time, maintenance bool) *statusSnapshot {
	jitter := time.Duration(rand.Int64N(int64(statusFailureJitter)))
	snap := &statusSnapshot{expiresAt: now.Add(statusFailureTTL + jitter), maintenance: maintenance}
	good := s.lastGood.Load()
	if good == nil || now.Sub(good.generatedAt) > statusCatalogTrustTTL {
		snap.unavailable = true
		return snap
	}
	state := StatusTierUnknown
	if maintenance {
		state = StatusTierClosed
	}
	snap.tiers = make([]StatusTier, len(good.tiers))
	for i, t := range good.tiers {
		snap.tiers[i] = StatusTier{ID: t.ID, Name: t.Name, State: state}
	}
	// Never re-stamped: the sample time of the data the tier list came from.
	snap.generatedAt = good.generatedAt
	if deadline := good.generatedAt.Add(statusCatalogTrustTTL); snap.expiresAt.After(deadline) {
		snap.expiresAt = deadline
	}
	return snap
}

func closedStatusTiers(supply *StatusSupply) []StatusTier {
	out := make([]StatusTier, 0, len(supply.Tiers))
	for _, t := range supply.Tiers {
		out = append(out, StatusTier{ID: t.GroupID, Name: t.Name, State: StatusTierClosed})
	}
	return out
}

// statusListingVerdict is the per-listing judgement before the device
// registry read.
type statusListingVerdict int

const (
	// statusListingExcluded: not a seller an ordinary buyer can reach
	// (account gone, restricted to trusted/specific users).
	statusListingExcluded statusListingVerdict = iota
	// statusListingUnable: listed, but confirmed unable to take a new
	// device now (paused, inactive, rate-limited, misconfigured...).
	statusListingUnable
	// statusListingCandidate: passes every check except the device room.
	statusListingCandidate
	// statusListingUnknown: the account facts could not be read.
	statusListingUnknown
)

// evaluateStatusListing applies the buyer admission's account checks to one
// listing (EvaluateMarketAdmission buyer branch, the cached buyer selection
// and the 5h new-session gate) without a buyer key: the buyer's max price is
// ignored on purpose.
func evaluateStatusListing(tier *StatusSupplyTier, l *StatusSupplyListing, now time.Time, guard NewSessionQuotaGuardPolicy) statusListingVerdict {
	if l.AccountUnreadable {
		return statusListingUnknown
	}
	acc := l.Account
	if acc == nil || acc.ID != l.AccountID {
		return statusListingExcluded
	}
	// Accounts restricted to trusted or specific users never serve an
	// ordinary new buyer (no trust flag, no user/key in the context).
	if !accountAllowsUser(context.Background(), acc) {
		return statusListingExcluded
	}
	if acc.Platform != PlatformAnthropic || !l.MarketMember {
		return statusListingUnable
	}
	if l.ListingPlan == nil || tier.Plan == nil || *l.ListingPlan != *tier.Plan {
		return statusListingUnable
	}
	if acc.OwnerUserID == nil || *acc.OwnerUserID != l.ListingOwnerUserID {
		return statusListingUnable
	}
	if l.OwnerUserStatus != StatusActive {
		return statusListingUnable
	}
	if l.LatestOwnerEventOwner == nil || *l.LatestOwnerEventOwner != l.ListingOwnerUserID {
		return statusListingUnable
	}
	if MarketAccountIneligibleReason(acc) != "" {
		return statusListingUnable
	}
	// Schedulability includes the owner pause/withdraw and the proxy of a
	// self-onboarded account (IsOwnerOrProxyBlocked).
	if !acc.IsSchedulable() || acc.IsOwnerOrProxyBlocked() {
		return statusListingUnable
	}
	if acc.Concurrency <= 0 {
		return statusListingUnable
	}
	// Listing quote valid in the tier's range and grid (the buyer's cap is
	// not judged here).
	if l.AskRate == nil || tier.AskRange == nil || !tier.AskRange.Valid() || !tier.AskRange.Allows(*l.AskRate) {
		return statusListingUnable
	}
	if shouldRejectNewSessionForHighFiveHourUsageWithPolicy(acc, now, guard) {
		return statusListingUnable
	}
	if acc.GetClaudeOAuthCarpoolDeviceLimit() <= 0 {
		return statusListingUnable
	}
	return statusListingCandidate
}

// statusDeviceRoomQuery is the device registry question of a candidate, with
// the same limit and cycle policy as the market device admission.
func statusDeviceRoomQuery(acc *Account) StatusDeviceRoomQuery {
	q := StatusDeviceRoomQuery{AccountID: acc.ID, Limit: acc.GetClaudeOAuthCarpoolDeviceLimit()}
	if acc.IsClaudeOAuthCarpoolAutoExpandEnabled() {
		p := acc.CarpoolAdmissionPolicy()
		q.Policy = &p
	}
	return q
}

type statusTierTally struct {
	listed    bool
	unknown   bool
	available bool
}

// statusTierState aggregates a tier: any confirmed-available ⇒ available;
// else any unknown ⇒ unknown; else listed ⇒ busy; else closed.
func statusTierState(t statusTierTally) string {
	switch {
	case t.available:
		return StatusTierAvailable
	case t.unknown:
		return StatusTierUnknown
	case t.listed:
		return StatusTierBusy
	default:
		return StatusTierClosed
	}
}

type statusCandidate struct {
	tier  int
	query StatusDeviceRoomQuery
}

// evaluate decides every tier; readErrors reports unknowns caused by failed
// reads (or the scan budget).
func (s *StatusPageService) evaluate(ctx context.Context, supply *StatusSupply) ([]StatusTier, bool) {
	now := s.now()
	guard := newSessionQuotaGuardPolicyFromConfig(s.cfg)
	tallies := make([]statusTierTally, len(supply.Tiers))
	open := make([]bool, len(supply.Tiers))
	var candidates []statusCandidate
	readErrors := false
	// Simple run mode never dispatches to listed accounts.
	simple := s.cfg != nil && s.cfg.RunMode == config.RunModeSimple
	marketOpen := supply.MarketEnabled && supply.FreePricingEnabled && !simple
	for i := range supply.Tiers {
		tier := &supply.Tiers[i]
		// Closed: market or free pricing off, or the tier inactive.
		if !marketOpen || !tier.Active {
			continue
		}
		open[i] = true
		if supply.ListingsReadError != nil {
			// The catalog was read, its listings were not: unknown.
			tallies[i].unknown = true
			readErrors = true
			continue
		}
		for j := range tier.Listings {
			l := &tier.Listings[j]
			switch evaluateStatusListing(tier, l, now, guard) {
			case statusListingExcluded:
				continue
			case statusListingUnable:
				tallies[i].listed = true
			case statusListingUnknown:
				tallies[i].listed = true
				tallies[i].unknown = true
				readErrors = true
			case statusListingCandidate:
				tallies[i].listed = true
				candidates = append(candidates, statusCandidate{tier: i, query: statusDeviceRoomQuery(l.Account)})
			}
		}
	}

	if len(candidates) > 0 {
		scanCtx, cancel := context.WithTimeout(ctx, s.scanBudget)
		defer cancel()
		for start := 0; start < len(candidates); {
			// Tiers already confirmed available need no more reads.
			batch := make([]statusCandidate, 0, statusRoomBatchSize)
			for start < len(candidates) && len(batch) < statusRoomBatchSize {
				c := candidates[start]
				start++
				if !tallies[c.tier].available {
					batch = append(batch, c)
				}
			}
			if len(batch) == 0 {
				break
			}
			if scanCtx.Err() != nil {
				// Out of budget: whatever is still undecided is unknown.
				for _, c := range batch {
					tallies[c.tier].unknown = true
				}
				for _, c := range candidates[start:] {
					tallies[c.tier].unknown = true
				}
				readErrors = true
				break
			}
			queries := make([]StatusDeviceRoomQuery, len(batch))
			for k, c := range batch {
				queries[k] = c.query
			}
			results := s.rooms.ReadStatusDeviceRoom(scanCtx, queries)
			late := scanCtx.Err() != nil
			for k, c := range batch {
				if late || k >= len(results) || !results[k].Known {
					tallies[c.tier].unknown = true
					readErrors = true
					continue
				}
				if results[k].Room {
					tallies[c.tier].available = true
				}
			}
		}
	}

	out := make([]StatusTier, len(supply.Tiers))
	for i, t := range supply.Tiers {
		state := StatusTierClosed
		if open[i] {
			state = statusTierState(tallies[i])
		}
		out[i] = StatusTier{ID: t.GroupID, Name: t.Name, State: state}
	}
	// readErrors only matters when it changed a tier's answer.
	if readErrors {
		readErrors = false
		for i := range out {
			if out[i].State == StatusTierUnknown {
				readErrors = true
				break
			}
		}
	}
	return out, readErrors
}

// newSessionQuotaGuardPolicyFromConfig is the 5h new-session gate policy the
// gateway uses (GatewayService.shouldRejectNewSessionForHighFiveHourUsage).
func newSessionQuotaGuardPolicyFromConfig(cfg *config.Config) NewSessionQuotaGuardPolicy {
	policy := defaultNewSessionQuotaGuardPolicy()
	if cfg != nil &&
		cfg.Gateway.Scheduling.OpenAINewSessionQuotaGuardThresholdPercent >= 1 &&
		cfg.Gateway.Scheduling.OpenAINewSessionQuotaGuardThresholdPercent <= 100 {
		policy.Enabled = cfg.Gateway.Scheduling.OpenAINewSessionQuotaGuardEnabled
		policy.ThresholdPercent = cfg.Gateway.Scheduling.OpenAINewSessionQuotaGuardThresholdPercent
	}
	return policy
}

// warn logs each event at most once per hour per replica.
func (s *StatusPageService) warn(event string, err error) {
	now := s.now().Unix()
	v, _ := s.lastWarn.LoadOrStore(event, new(atomic.Int64))
	lastWarn, ok := v.(*atomic.Int64)
	if !ok {
		return
	}
	last := lastWarn.Load()
	if last != 0 && now-last < int64(statusWarnInterval/time.Second) {
		return
	}
	if !lastWarn.CompareAndSwap(last, now) {
		return
	}
	fields := []zap.Field{zap.String("event", event)}
	if err != nil && !errors.Is(err, context.Canceled) {
		fields = append(fields, zap.Error(err))
	}
	logger.L().Warn("status page check degraded", fields...)
}
