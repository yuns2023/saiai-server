package service

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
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
// Each tier also carries a price ladder (status_price_ladder.go): the same
// judgement per 最高价 step, from the same reads. What the page does not
// judge: the rest of the buyer's own key (balance, model), concurrency slots
// and model-specific limits.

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
	statusMaxInFlightReads    = 8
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

// StatusTier is one public tier (group id, platform and name only). PriceSteps
// is its price ladder (status_price_ladder.go), from the same check as State;
// nil = no ladder (maintenance, or a tier without a valid ask range).
type StatusTier struct {
	ID         int64
	Platform   string
	Name       string
	State      string
	PriceSteps []StatusPriceStep
}

// StatusSupply is the database part of a check (one snapshot).
type StatusSupply struct {
	MarketEnabled      bool
	FreePricingEnabled bool
	// Tiers: the public free-pricing (ask) tiers across visible platforms in
	// the Key form's order (sort_order, id), inactive ones included.
	Tiers []StatusSupplyTier
	// ListingsReadError: the tiers were read but their listings or account
	// facts were not (open tiers are unknown, not a 503).
	ListingsReadError error
	// SwitchesUnread: market_enabled / free pricing could not be read
	// (active tiers are unknown, not closed).
	SwitchesUnread bool
}

// StatusSupplyTier is one tier and its listed accounts.
type StatusSupplyTier struct {
	GroupID  int64
	Platform string
	Name     string
	Active   bool
	Plan     *string
	AskRange *MarketAskRange
	Listings []StatusSupplyListing
}

func statusTierPlatform(p string) string {
	if p == "" {
		return PlatformAnthropic
	}
	return p
}

type statusPlatformSwitches struct {
	antigravityVisible bool
	antigravityGateway bool
	grokVisible        bool
	grokGateway        bool
}

func currentStatusPlatformSwitches() statusPlatformSwitches {
	return statusPlatformSwitches{
		antigravityVisible: domain.AntigravityUserVisible(),
		antigravityGateway: domain.AntigravityGatewayEnabled(),
		grokVisible:        domain.GrokUserVisible(),
		grokGateway:        domain.GrokGatewayEnabled(),
	}
}

func (sw statusPlatformSwitches) platformVisible(platform string) bool {
	switch platform {
	case PlatformAntigravity:
		return sw.antigravityVisible
	case PlatformGrok:
		return sw.grokVisible
	default:
		return true
	}
}

func (sw statusPlatformSwitches) platformGatewayOpen(platform string) bool {
	switch platform {
	case PlatformAntigravity:
		return sw.antigravityGateway
	case PlatformGrok:
		return sw.grokGateway
	default:
		return true
	}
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
	// NoDeviceRegistry: the account has no device registry (platform
	// relay): the device room is known and free without a read; the leases
	// are still read.
	NoDeviceRegistry bool
	// RPMNeeded: also read the account's current-minute RPM counter (Redis
	// TIME minute, as the RPM cache counts it). WindowCostNeeded: also read
	// the cached 5h window cost.
	RPMNeeded        bool
	WindowCostNeeded bool
	// SessionLimitMax: OpenAI max_sessions (> 0 checks active sessions in
	// session_limit:account:{id} within SessionIdleTimeoutSeconds).
	SessionLimitMax           int
	SessionIdleTimeoutSeconds int
	// TotalMax / BuyerMax: the two concurrency limits the buyer dispatch
	// passes to the buyer lease (MarketSelection.Concurrency and
	// BuyerMaxConcurrency, see statusBuyerSlotFree).
	TotalMax int
	BuyerMax int
}

// StatusDeviceRoom is the answer; Known=false when a read failed (connection
// error, timeout, corrupt budget), never treated as zero.
type StatusDeviceRoom struct {
	Known bool
	Room  bool
	// RPM of the current minute (missing key = 0); RPMKnown=false on a
	// failed read.
	RPM      int
	RPMKnown bool
	// WindowCost: the cached window cost when WindowCostHit; a miss is
	// read from the usage log (never written back). WindowCostKnown=false
	// on a failed or corrupt read.
	WindowCost      float64
	WindowCostHit   bool
	WindowCostKnown bool
	// Sessions: active session count in session_limit:account:{id} when
	// SessionLimitMax > 0; SessionsKnown=false on a failed read.
	Sessions      int
	SessionsKnown bool
	// Leases / BuyerLeases: the account's live (unexpired at Redis TIME)
	// total and buyer concurrency leases, counted without trimming;
	// LeasesKnown=false on a failed read.
	Leases      int
	BuyerLeases int
	LeasesKnown bool
}

// StatusWindowStatsReader reads an account's window usage (the usage log
// read of the gateway's window-cost check, without its cache write-back).
type StatusWindowStatsReader interface {
	GetAccountWindowStats(ctx context.Context, accountID int64, startTime time.Time) (*usagestats.AccountStats, error)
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
	// catalogAt: when the tier list was read (trust window of the catalog).
	catalogAt   time.Time
	expiresAt   time.Time
	maintenance bool
	switches    statusPlatformSwitches
	unavailable bool
}

// StatusPageService answers the public status page.
type StatusPageService struct {
	settingRepo SettingRepository
	settings    *SettingService
	supply      StatusSupplyReader
	rooms       StatusDeviceRoomReader
	windowStats StatusWindowStatsReader
	cfg         *config.Config
	now         func() time.Time
	scanBudget  time.Duration

	settingsMu    sync.Mutex
	settingsCache *statusSettings

	snapshot atomic.Pointer[statusSnapshot]
	lastGood atomic.Pointer[statusSnapshot]
	// verifiedAt: sample time of the last check that verified the supply
	// (at least one seller decided from successful reads, or nothing to
	// read). A check that verified nothing reports this time, never a
	// fresh one.
	verifiedAt        atomic.Pointer[time.Time]
	firstUnverifiedAt atomic.Pointer[time.Time]
	// readSlots caps the status reads in flight process-wide (Redis batches
	// and usage-log reads); a slot is freed only when the call returns, so
	// abandoned reads past the budget cannot pile up.
	readSlots  chan struct{}
	sf         singleflight.Group
	settingsSF singleflight.Group
	lastWarn   sync.Map // event -> *atomic.Int64 (unix seconds)
}

// NewStatusPageService builds the status page service.
func NewStatusPageService(settingRepo SettingRepository, settings *SettingService, supply StatusSupplyReader, rooms StatusDeviceRoomReader, windowStats StatusWindowStatsReader, cfg *config.Config) *StatusPageService {
	return &StatusPageService{
		settingRepo: settingRepo,
		settings:    settings,
		supply:      supply,
		rooms:       rooms,
		windowStats: windowStats,
		readSlots:   make(chan struct{}, statusMaxInFlightReads),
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
	page := &StatusPage{}
	// The maintenance state must be known: an unread switch never lets a
	// cached green through (the page answers "couldn't verify"). Read with
	// its own short timeout, one read per replica at a time.
	if s.settings != nil {
		m, mErr := s.readMaintenance(ctx)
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
	// The notice window is decided when the answer is built (after a
	// possibly slow refresh).
	if st.notice.EffectiveAt(s.now()) {
		n := *st.notice
		page.Notice = &n
	}
	return page, nil
}

// readMaintenance is GetMaintenanceStatus with its own timeout, coalesced.
func (s *StatusPageService) readMaintenance(ctx context.Context) (MaintenanceStatus, error) {
	v, err := s.coalescedRead(ctx, "maintenance", func(c context.Context) (any, error) {
		return s.settings.GetMaintenanceStatus(c)
	})
	if err != nil {
		return MaintenanceStatus{}, err
	}
	m, ok := v.(MaintenanceStatus)
	if !ok {
		return MaintenanceStatus{}, errors.New("status page: unexpected maintenance result")
	}
	return m, nil
}

// coalescedRead runs one read per key per replica at a time on its own
// timeout (not the request's), and stops waiting at that timeout.
func (s *StatusPageService) coalescedRead(ctx context.Context, key string, read func(context.Context) (any, error)) (any, error) {
	ch := s.settingsSF.DoChan(key, func() (any, error) {
		readCtx, cancel := context.WithTimeout(context.Background(), statusSettingsReadTimeout)
		defer cancel()
		return read(readCtx)
	})
	timer := time.NewTimer(statusSettingsReadTimeout)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		return nil, context.DeadlineExceeded
	case res := <-ch:
		return res.Val, res.Err
	}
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
	raw, err := s.coalescedRead(ctx, "status_settings", func(c context.Context) (any, error) {
		return s.settingRepo.GetMultiple(c, []string{SettingKeyStatusPageEnabled, SettingKeyStatusNotice})
	})
	if err != nil {
		return nil, err
	}
	values, ok := raw.(map[string]string)
	if !ok {
		return nil, errors.New("status settings: unexpected result")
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
// current maintenance state and platform switches, else refreshes it once per
// process (singleflight; the refresh has its own timeout, not the request's).
func (s *StatusPageService) currentSnapshot(ctx context.Context, maintenance bool) (*statusSnapshot, error) {
	sw := currentStatusPlatformSwitches()
	if snap := s.snapshot.Load(); snap != nil && snap.maintenance == maintenance && snap.switches == sw && s.now().Before(snap.expiresAt) {
		return snap, nil
	}
	key := fmt.Sprintf("%s:%t:%t:%t:%t:%t",
		statusSingleflightKey, maintenance,
		sw.antigravityVisible, sw.antigravityGateway,
		sw.grokVisible, sw.grokGateway)
	ch := s.sf.DoChan(key, func() (any, error) {
		// Re-check: another flight may have finished meanwhile.
		if snap := s.snapshot.Load(); snap != nil && snap.maintenance == maintenance && snap.switches == sw && s.now().Before(snap.expiresAt) {
			return snap, nil
		}
		refreshCtx, cancel := context.WithTimeout(context.Background(), statusRefreshTimeout)
		defer cancel()
		snap := s.refresh(refreshCtx, maintenance, sw)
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
func (s *StatusPageService) refresh(ctx context.Context, maintenance bool, sw statusPlatformSwitches) *statusSnapshot {
	supply, err := s.supply.LoadStatusSupply(ctx, !maintenance)
	// Kept with its monotonic reading (TTL and trust checks); the handler
	// formats it in UTC.
	sampledAt := s.now()
	if err != nil {
		s.warn("status_page.refresh_failed", err)
		return s.failedSnapshot(sampledAt, maintenance, sw)
	}
	var (
		tiers      []StatusTier
		readErrors bool
		verified   bool
	)
	generatedAt := sampledAt
	if maintenance {
		tiers = closedStatusTiers(supply, sw)
	} else {
		tiers, readErrors, verified = s.evaluate(ctx, supply, sw)
		if verified {
			at := sampledAt
			s.verifiedAt.Store(&at)
		} else if t0 := s.verifiedAt.Load(); t0 != nil {
			// Nothing was verified: the provable states (unknown, closed)
			// with the time of the last verified check, never a fresh one.
			generatedAt = *t0
		} else {
			// Nothing verified yet since start: the first degraded sample
			// time stays pinned until a check verifies the supply.
			at := sampledAt
			s.firstUnverifiedAt.CompareAndSwap(nil, &at)
			generatedAt = *s.firstUnverifiedAt.Load()
		}
	}
	expiresAt := sampledAt.Add(statusSnapshotTTL)
	if readErrors {
		s.warn("status_page.unknown_read_errors", supply.ListingsReadError)
		// An unknown caused by a read error is retried soon, not held 30 s.
		expiresAt = sampledAt.Add(statusFailureTTL + time.Duration(rand.Int64N(int64(statusFailureJitter))))
	}
	snap := &statusSnapshot{
		tiers:       tiers,
		generatedAt: generatedAt,
		catalogAt:   sampledAt,
		expiresAt:   expiresAt,
		maintenance: maintenance,
		switches:    sw,
	}
	s.lastGood.Store(snap)
	return snap
}

func (s *StatusPageService) failedSnapshot(now time.Time, maintenance bool, sw statusPlatformSwitches) *statusSnapshot {
	jitter := time.Duration(rand.Int64N(int64(statusFailureJitter)))
	snap := &statusSnapshot{expiresAt: now.Add(statusFailureTTL + jitter), maintenance: maintenance, switches: sw}
	good := s.lastGood.Load()
	if good == nil || now.Sub(good.catalogAt) > statusCatalogTrustTTL {
		snap.unavailable = true
		return snap
	}
	state := StatusTierUnknown
	if maintenance {
		state = StatusTierClosed
	}
	snap.tiers = make([]StatusTier, 0, len(good.tiers))
	for _, t := range good.tiers {
		platform := statusTierPlatform(t.Platform)
		if !sw.platformVisible(platform) {
			continue
		}
		tierState := state
		if !maintenance && !sw.platformGatewayOpen(platform) {
			tierState = StatusTierClosed
		}
		item := StatusTier{ID: t.ID, Platform: platform, Name: t.Name, State: tierState}
		if !maintenance {
			// The steps are configuration; their grades are not re-served.
			stepState := StatusStepUnknown
			if tierState == StatusTierClosed {
				stepState = StatusStepNone
			}
			item.PriceSteps = statusStepsWithState(t.PriceSteps, stepState)
		}
		snap.tiers = append(snap.tiers, item)
	}
	// Never re-stamped: the last verified check (else the sample time of the
	// data the tier list came from).
	snap.generatedAt = good.generatedAt
	if t0 := s.verifiedAt.Load(); t0 != nil {
		snap.generatedAt = *t0
	} else if first := s.firstUnverifiedAt.Load(); first != nil {
		// Still nothing verified: the pinned first degraded time, never a
		// later catalog or maintenance sample time.
		snap.generatedAt = *first
	}
	if deadline := good.catalogAt.Add(statusCatalogTrustTTL); snap.expiresAt.After(deadline) {
		snap.expiresAt = deadline
	}
	return snap
}

func closedStatusTiers(supply *StatusSupply, sw statusPlatformSwitches) []StatusTier {
	out := make([]StatusTier, 0, len(supply.Tiers))
	for _, t := range supply.Tiers {
		platform := statusTierPlatform(t.Platform)
		if !sw.platformVisible(platform) {
			continue
		}
		out = append(out, StatusTier{ID: t.GroupID, Platform: platform, Name: t.Name, State: StatusTierClosed})
	}
	return out
}

// statusListingVerdict is the per-listing judgement before the device
// registry read.
type statusListingVerdict int

const (
	// statusListingUnable: listed, but confirmed unable to take a new
	// device of an ordinary buyer now (paused, inactive, rate-limited,
	// account gone, restricted to trusted/specific users...).
	statusListingUnable statusListingVerdict = iota
	// statusListingCandidate: passes every check except the device room.
	statusListingCandidate
	// statusListingUnknown: the account facts could not be read.
	statusListingUnknown
)

func statusShouldRejectNewSessionForHighFiveHourUsage(acc *Account, now time.Time, cfg *config.Config) bool {
	if acc != nil && acc.IsOpenAIOAuth() {
		policy := defaultNewSessionQuotaGuardPolicy()
		if cfg != nil &&
			cfg.Gateway.Scheduling.OpenAINewSessionQuotaGuardThresholdPercent >= 1 &&
			cfg.Gateway.Scheduling.OpenAINewSessionQuotaGuardThresholdPercent <= 100 {
			policy.Enabled = cfg.Gateway.Scheduling.OpenAINewSessionQuotaGuardEnabled
			policy.ThresholdPercent = cfg.Gateway.Scheduling.OpenAINewSessionQuotaGuardThresholdPercent
		}
		return shouldRejectNewSessionForHighFiveHourUsageWithPolicy(acc, now, policy)
	}
	return shouldRejectNewSessionForHighFiveHourUsage(acc, now)
}

// evaluateStatusListing applies the buyer admission's account checks to one
// listing (EvaluateMarketAdmission buyer branch, the cached buyer selection
// and the 5h new-session gate) without a buyer key: the buyer's max price is
// judged by the price ladder, per step.
func evaluateStatusListing(tier *StatusSupplyTier, l *StatusSupplyListing, now time.Time) statusListingVerdict {
	return evaluateStatusListingWithConfig(tier, l, now, nil)
}

func evaluateStatusListingWithConfig(tier *StatusSupplyTier, l *StatusSupplyListing, now time.Time, cfg *config.Config) statusListingVerdict {
	// Listing quote valid in the tier's range and grid (evaluateMarketAskQuote):
	// judged first, from the listing row alone, so that an account whose facts
	// were not read is still placed on the ladder by its (known) ask.
	if l.AskRate == nil || tier.AskRange == nil || !tier.AskRange.Valid() || !tier.AskRange.Allows(*l.AskRate) {
		return statusListingUnable
	}
	// Exclusions decided by the listing row alone (membership source, plan,
	// owner status, latest ownership event) come before the account facts:
	// a listing they exclude never adds to the upper bounds.
	if !l.MarketMember {
		return statusListingUnable
	}
	if l.ListingPlan == nil || tier.Plan == nil || *l.ListingPlan != *tier.Plan {
		return statusListingUnable
	}
	if l.OwnerUserStatus != StatusActive {
		return statusListingUnable
	}
	if l.LatestOwnerEventOwner == nil || *l.LatestOwnerEventOwner != l.ListingOwnerUserID {
		return statusListingUnable
	}
	if l.AccountUnreadable {
		return statusListingUnknown
	}
	acc := l.Account
	if acc == nil || acc.ID != l.AccountID {
		return statusListingUnable
	}
	// Accounts restricted to trusted or specific users never serve an
	// ordinary new buyer (no trust flag, no user/key in the context); the
	// tier still has listings (busy, not closed).
	if !accountAllowsUser(context.Background(), acc) {
		return statusListingUnable
	}
	tierPlatform := statusTierPlatform(tier.Platform)
	// Pinned-mode accounts are not carpool: MarketAccountIneligibleReason
	// below refuses them, as classifyMarketCandidateInGroup does.
	if acc.Platform != tierPlatform {
		return statusListingUnable
	}
	if acc.OwnerUserID == nil || *acc.OwnerUserID != l.ListingOwnerUserID {
		return statusListingUnable
	}
	if MarketAccountIneligibleReason(acc) != "" {
		return statusListingUnable
	}
	// Schedulability includes platform-specific checks (AGY/Grok markers &
	// switches, cooldowns), owner pause/withdraw and self-onboarded proxy
	// status (IsOwnerOrProxyBlocked).
	if !isMarketAccountSchedulableAt(acc, now) || acc.IsOwnerOrProxyBlocked() {
		return statusListingUnable
	}
	if acc.Concurrency <= 0 {
		return statusListingUnable
	}
	if statusShouldRejectNewSessionForHighFiveHourUsage(acc, now, cfg) {
		return statusListingUnable
	}
	// The local API-key quota (total / daily / weekly) the selection applies
	// (isAccountSchedulableForQuota).
	if acc.IsAPIKeyOrBedrock() && acc.IsQuotaExceeded() {
		return statusListingUnable
	}
	if acc.Platform == PlatformAnthropic && !acc.IsMarketPlatformRelay() && acc.GetClaudeOAuthCarpoolDeviceLimit() <= 0 {
		return statusListingUnable
	}
	return statusListingCandidate
}

// statusDeviceRoomQuery is the device registry question of a candidate, with
// the same limit and cycle policy as the market device admission.
func statusDeviceRoomQuery(acc *Account) StatusDeviceRoomQuery {
	switch acc.Platform {
	case PlatformAnthropic:
		if acc.IsMarketPlatformRelay() {
			// A platform relay has no device registry, and the gateway's RPM and
			// window-cost gates apply to OAuth / setup-token accounts only: the
			// buyer leases decide.
			return StatusDeviceRoomQuery{
				AccountID: acc.ID, NoDeviceRegistry: true,
				TotalMax: acc.Concurrency,
				BuyerMax: acc.Concurrency,
			}
		}
		q := StatusDeviceRoomQuery{
			AccountID: acc.ID, Limit: acc.GetClaudeOAuthCarpoolDeviceLimit(),
			// The gateway's new-session RPM and window-cost gates apply only
			// when configured on the account.
			RPMNeeded:        acc.GetBaseRPM() > 0,
			WindowCostNeeded: acc.GetWindowCostLimit() > 0,
			// marketBuyerSelection: no owner reservation, the buyer cap is the
			// whole account (Concurrency == BuyerMaxConcurrency).
			TotalMax: acc.Concurrency,
			BuyerMax: acc.Concurrency,
		}
		if acc.IsClaudeOAuthCarpoolAutoExpandEnabled() {
			p := acc.CarpoolAdmissionPolicy()
			q.Policy = &p
		}
		return q
	case PlatformOpenAI:
		// OpenAI accounts do not use Claude's carpool device registry, and
		// GatewayService bypasses RPM and window-cost checks for non-Anthropic
		// accounts; concurrency leases and max_sessions decide immediate room.
		return StatusDeviceRoomQuery{
			AccountID:                 acc.ID,
			NoDeviceRegistry:          true,
			SessionLimitMax:           acc.GetMaxSessions(),
			SessionIdleTimeoutSeconds: acc.GetSessionIdleTimeoutMinutes() * 60,
			TotalMax:                  acc.Concurrency,
			BuyerMax:                  acc.Concurrency,
		}
	default:
		// Antigravity and Grok market accounts have no Claude device registry;
		// buyer concurrency leases decide immediate room.
		return StatusDeviceRoomQuery{
			AccountID:        acc.ID,
			NoDeviceRegistry: true,
			TotalMax:         acc.Concurrency,
			BuyerMax:         acc.Concurrency,
		}
	}
}

// statusBuyerSlotFree is the buyer lease condition of acquireBuyerScript
// (concurrency_cache_market.go): both limits ≥ 1, live total leases < the
// total limit and live buyer leases < the buyer limit. An account at either
// limit takes no new buyer request right now.
func statusBuyerSlotFree(total, buyer, totalMax, buyerMax int) bool {
	return totalMax >= 1 && buyerMax >= 1 && total < totalMax && buyer < buyerMax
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
	tier    int
	account *Account
	query   StatusDeviceRoomQuery
	// bucket: the ladder step of the account's ask (-1 without a ladder).
	bucket int
}

type statusOutcome int

const (
	statusOutcomeUnknown statusOutcome = iota
	statusOutcomeRoom
	statusOutcomeBlocked
	// statusOutcomeSkipped: deciding needs a further read (the usage log)
	// that can no longer change any published answer; the candidate stays
	// undetermined (in the upper bounds) without counting as a read error.
	statusOutcomeSkipped
)

// evaluate decides every tier and its price ladder from one pass: each
// account's dynamic facts are read at most once whatever the number of
// steps. readErrors reports unknowns (tier or step) caused by failed reads
// (or the scan budget); verified reports that the check decided at least
// one seller from successful reads (or had nothing to read).
func (s *StatusPageService) evaluate(ctx context.Context, supply *StatusSupply, sw statusPlatformSwitches) ([]StatusTier, bool, bool) {
	now := s.now()
	visibleTiers := make([]StatusSupplyTier, 0, len(supply.Tiers))
	for _, t := range supply.Tiers {
		if sw.platformVisible(statusTierPlatform(t.Platform)) {
			visibleTiers = append(visibleTiers, t)
		}
	}
	tallies := make([]statusTierTally, len(visibleTiers))
	open := make([]bool, len(visibleTiers))
	ladders := make([]*statusLadder, len(visibleTiers))
	perTier := make([][]statusCandidate, len(visibleTiers))
	readErrors := false
	listings, decided := 0, 0
	// Simple run mode never dispatches to listed accounts.
	simple := s.cfg != nil && s.cfg.RunMode == config.RunModeSimple
	marketOpen := supply.MarketEnabled && supply.FreePricingEnabled && !simple
	for i := range visibleTiers {
		tier := &visibleTiers[i]
		platform := statusTierPlatform(tier.Platform)
		platformOpen := sw.platformGatewayOpen(platform)
		ladder := newStatusLadder(tier.AskRange)
		ladders[i] = ladder
		// Closed: market or free pricing off, the tier inactive, or the
		// platform's gateway disabled.
		if supply.SwitchesUnread && tier.Active && platformOpen && !simple {
			open[i] = true
			tallies[i].unknown = true
			if ladder != nil {
				ladder.unknownAll = true
			}
			readErrors = true
			continue
		}
		if !marketOpen || !tier.Active || !platformOpen {
			// Nothing can be sold: every step is none.
			continue
		}
		open[i] = true
		if supply.ListingsReadError != nil {
			// The catalog was read, its listings were not: no finite upper
			// bound, every step unknown.
			tallies[i].unknown = true
			if ladder != nil {
				ladder.unknownAll = true
			}
			readErrors = true
			continue
		}
		for j := range tier.Listings {
			l := &tier.Listings[j]
			listings++
			switch evaluateStatusListingWithConfig(tier, l, now, s.cfg) {
			case statusListingUnable:
				decided++
				tallies[i].listed = true
			case statusListingUnknown:
				tallies[i].listed = true
				tallies[i].unknown = true
				readErrors = true
				// The ask is valid (judged first): undetermined at its step.
				if b := ladder.bucket(*l.AskRate); b >= 0 {
					ladder.pending[b]++
				}
			case statusListingCandidate:
				tallies[i].listed = true
				b := ladder.bucket(*l.AskRate)
				if b >= 0 {
					ladder.pending[b]++
				}
				perTier[i] = append(perTier[i], statusCandidate{tier: i, account: l.Account, query: statusDeviceRoomQuery(l.Account), bucket: b})
			}
		}
	}

	// needed: a candidate is read only while its outcome can still change
	// something published (the tier state, or a step at or above its own).
	needed := func(c statusCandidate) bool {
		if ladder := ladders[c.tier]; ladder != nil && c.bucket >= 0 {
			return ladder.undecidedFrom(c.bucket)
		}
		return !tallies[c.tier].available
	}
	candidates := statusScanOrder(perTier)
	if len(candidates) > 0 {
		scanCtx, cancel := context.WithTimeout(ctx, s.scanBudget)
		defer cancel()
		for start := 0; start < len(candidates); {
			batch := make([]statusCandidate, 0, statusRoomBatchSize)
			for start < len(candidates) && len(batch) < statusRoomBatchSize {
				c := candidates[start]
				start++
				if needed(c) {
					batch = append(batch, c)
				}
			}
			if len(batch) == 0 {
				break
			}
			if scanCtx.Err() != nil {
				// Out of budget: whatever is still needed stays undecided
				// (pending in the upper bounds, unknown for its tier).
				for _, c := range batch {
					tallies[c.tier].unknown = true
				}
				for _, c := range candidates[start:] {
					if needed(c) {
						tallies[c.tier].unknown = true
					}
				}
				readErrors = true
				break
			}
			queries := make([]StatusDeviceRoomQuery, len(batch))
			for k, c := range batch {
				queries[k] = c.query
			}
			results, ok := s.readRooms(scanCtx, queries)
			for k, c := range batch {
				var r StatusDeviceRoom
				read := ok && k < len(results)
				if read {
					r = results[k]
				}
				ladder := ladders[c.tier]
				// Earlier results of this batch may have decided every
				// step this candidate could change: its per-account usage
				// log read (window-cost cache miss) is then skipped.
				switch s.candidateOutcome(scanCtx, c, r, read, needed(c)) {
				case statusOutcomeRoom:
					decided++
					tallies[c.tier].available = true
					if ladder != nil && c.bucket >= 0 {
						ladder.pending[c.bucket]--
						ladder.confirmed[c.bucket]++
					}
				case statusOutcomeBlocked:
					decided++
					if ladder != nil && c.bucket >= 0 {
						ladder.pending[c.bucket]--
					}
				case statusOutcomeSkipped:
					// Stays pending; nothing it could change is open.
				default:
					// Stays pending: counted in the upper bounds only.
					tallies[c.tier].unknown = true
					readErrors = true
				}
			}
		}
	}

	out := make([]StatusTier, len(visibleTiers))
	anyUnknown := false
	for i, t := range visibleTiers {
		state := StatusTierClosed
		if open[i] {
			state = statusTierState(tallies[i])
		}
		out[i] = StatusTier{ID: t.GroupID, Platform: statusTierPlatform(t.Platform), Name: t.Name, State: state, PriceSteps: ladders[i].states()}
		if state == StatusTierUnknown {
			anyUnknown = true
		}
		for _, st := range out[i].PriceSteps {
			if st.State == StatusStepUnknown {
				anyUnknown = true
			}
		}
	}
	verified := supply.ListingsReadError == nil && (listings == 0 || decided > 0)
	// readErrors only matters when it changed an answer (a tier or a step):
	// those are retried soon, not held for the full snapshot TTL.
	return out, readErrors && anyUnknown, verified
}

// statusScanOrder interleaves the tiers' candidates (one of each tier in
// turn, so one large tier cannot spend the whole scan budget), each tier's
// by ascending ladder step: the cheapest steps are decided first, and every
// account read also counts for each step above its own. Exhausted tiers
// leave the rotation (linear in the number of candidates).
func statusScanOrder(perTier [][]statusCandidate) []statusCandidate {
	total := 0
	active := make([][]statusCandidate, 0, len(perTier))
	for _, cs := range perTier {
		if len(cs) == 0 {
			continue
		}
		sort.SliceStable(cs, func(a, b int) bool { return cs[a].bucket < cs[b].bucket })
		total += len(cs)
		active = append(active, cs)
	}
	out := make([]statusCandidate, 0, total)
	for len(active) > 0 {
		next := active[:0]
		for _, cs := range active {
			out = append(out, cs[0])
			if len(cs) > 1 {
				next = append(next, cs[1:])
			}
		}
		active = next
	}
	return out
}

// readRooms runs the registry reads and stops waiting at the scan budget:
// the shared Redis client does not honor context deadlines on socket reads
// (ContextTimeoutEnabled off; same approach as the client proof nonce
// store), so a slow reply is abandoned (ok=false) instead of holding the
// refresh past the budget. A reply that arrives late is discarded.
func (s *StatusPageService) readRooms(ctx context.Context, queries []StatusDeviceRoomQuery) ([]StatusDeviceRoom, bool) {
	if !s.acquireReadSlot(ctx) {
		return nil, false
	}
	done := make(chan []StatusDeviceRoom, 1)
	go func() {
		defer s.releaseReadSlot()
		done <- s.rooms.ReadStatusDeviceRoom(ctx, queries)
	}()
	select {
	case r := <-done:
		return r, ctx.Err() == nil
	case <-ctx.Done():
		return nil, false
	}
}

// candidateOutcome combines the registry room with the buyer concurrency
// lease limits and the gateway's new-session RPM and window-cost gates (a
// new device is a new session: sticky-only counts as blocked). Any confirmed
// block decides "blocked"; otherwise any unread value is unknown. mayReadMore
// = false: a usage-log read would no longer change any answer (skipped).
func (s *StatusPageService) candidateOutcome(ctx context.Context, c statusCandidate, r StatusDeviceRoom, read, mayReadMore bool) statusOutcome {
	if !read {
		return statusOutcomeUnknown
	}
	unknown := false
	if !r.Known {
		unknown = true
	} else if !r.Room {
		return statusOutcomeBlocked
	}
	if !r.LeasesKnown || r.Leases < 0 || r.BuyerLeases < 0 {
		unknown = true
	} else if !statusBuyerSlotFree(r.Leases, r.BuyerLeases, c.query.TotalMax, c.query.BuyerMax) {
		return statusOutcomeBlocked
	}
	if c.query.SessionLimitMax > 0 {
		if !r.SessionsKnown || r.Sessions < 0 {
			unknown = true
		} else if r.Sessions >= c.query.SessionLimitMax {
			return statusOutcomeBlocked
		}
	}
	acc := c.account
	if c.query.RPMNeeded {
		if !r.RPMKnown || r.RPM < 0 {
			unknown = true
		} else if acc.CheckRPMSchedulability(r.RPM) != WindowCostSchedulable {
			return statusOutcomeBlocked
		}
	}
	if c.query.WindowCostNeeded {
		cost, known := r.WindowCost, r.WindowCostKnown
		if known && !r.WindowCostHit {
			if unknown {
				return statusOutcomeUnknown
			}
			if !mayReadMore {
				return statusOutcomeSkipped
			}
			cost, known = s.readWindowCost(ctx, acc)
		}
		if !known || !validStatusCost(cost) {
			unknown = true
		} else if acc.CheckWindowCostSchedulability(cost) != WindowCostSchedulable {
			return statusOutcomeBlocked
		}
	}
	if unknown || ctx.Err() != nil {
		return statusOutcomeUnknown
	}
	return statusOutcomeRoom
}

// readWindowCost reads the window's standard cost from the usage log on a
// cache miss, read-only (the gateway path also writes the cache; this one
// does not), bounded by the scan budget.
func (s *StatusPageService) readWindowCost(ctx context.Context, acc *Account) (float64, bool) {
	if s.windowStats == nil {
		return 0, false
	}
	type result struct {
		stats *usagestats.AccountStats
		err   error
	}
	if !s.acquireReadSlot(ctx) {
		return 0, false
	}
	done := make(chan result, 1)
	start := acc.GetCurrentWindowStartTime()
	go func() {
		defer s.releaseReadSlot()
		st, err := s.windowStats.GetAccountWindowStats(ctx, acc.ID, start)
		done <- result{st, err}
	}()
	select {
	case r := <-done:
		if r.err != nil || r.stats == nil || ctx.Err() != nil || !validStatusCost(r.stats.StandardCost) {
			return 0, false
		}
		return r.stats.StandardCost, true
	case <-ctx.Done():
		return 0, false
	}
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

// acquireReadSlot starts a status read only before the budget ends and while
// a process-wide slot is free (otherwise the candidate is unknown).
func (s *StatusPageService) acquireReadSlot(ctx context.Context) bool {
	if ctx.Err() != nil || s.readSlots == nil {
		return false
	}
	select {
	case s.readSlots <- struct{}{}:
		return true
	default:
		return false
	}
}

func (s *StatusPageService) releaseReadSlot() { <-s.readSlots }

// validStatusCost: a window cost that is negative or not finite is corrupt
// (unknown), never "under the limit".
func validStatusCost(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0
}
