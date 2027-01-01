//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

// ---- fakes ----

type statusSettingsRepo struct {
	SettingRepository
	mu       sync.Mutex
	values   map[string]string
	err      error
	failKeys map[string]bool
	reads    int
}

func (r *statusSettingsRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reads++
	if r.err != nil {
		return nil, r.err
	}
	for _, k := range keys {
		if r.failKeys[k] {
			return nil, errors.New("read failed")
		}
	}
	out := map[string]string{}
	for _, k := range keys {
		if v, ok := r.values[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}

func (r *statusSettingsRepo) Set(_ context.Context, key, value string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return r.err
	}
	r.values[key] = value
	return nil
}

func (r *statusSettingsRepo) set(key, value string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.values[key] = value
}

type statusSupplyFake struct {
	mu       sync.Mutex
	supply   *StatusSupply
	err      error
	calls    atomic.Int32
	listings []bool
	block    chan struct{}
	onLoad   func()
}

func (f *statusSupplyFake) LoadStatusSupply(_ context.Context, withListings bool) (*StatusSupply, error) {
	f.calls.Add(1)
	if f.block != nil {
		<-f.block
	}
	if f.onLoad != nil {
		f.onLoad()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listings = append(f.listings, withListings)
	if f.err != nil {
		return nil, f.err
	}
	cp := *f.supply
	cp.Tiers = append([]StatusSupplyTier(nil), f.supply.Tiers...)
	if !withListings {
		for i := range cp.Tiers {
			cp.Tiers[i].Listings = nil
		}
	}
	return &cp, nil
}

type statusRoomsFake struct {
	mu      sync.Mutex
	answers map[int64]StatusDeviceRoom
	asked   []int64
}

func (f *statusRoomsFake) ReadStatusDeviceRoom(_ context.Context, queries []StatusDeviceRoomQuery) []StatusDeviceRoom {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]StatusDeviceRoom, len(queries))
	for i, q := range queries {
		f.asked = append(f.asked, q.AccountID)
		out[i] = f.answers[q.AccountID]
	}
	return out
}

// ---- builders ----

const statusTestPlan = "max"

func statusTestAccount(id int64) *Account {
	owner := int64(500)
	return &Account{
		ID: id, Platform: PlatformAnthropic, Type: AccountTypeSetupToken, Status: StatusActive, Schedulable: true,
		Concurrency: 2, OwnerUserID: &owner,
		Extra: map[string]any{"claude_oauth_mode": "carpool", "claude_oauth_carpool_device_limit": 3},
	}
}

func statusTestListing(acc *Account) StatusSupplyListing {
	plan := statusTestPlan
	owner := int64(500)
	ask := decimal.RequireFromString("0.35")
	return StatusSupplyListing{
		AccountID: acc.ID, ListingOwnerUserID: 500, ListingPlan: &plan, AskRate: &ask, Account: acc,
		MarketMember: true, OwnerUserStatus: StatusActive, LatestOwnerEventOwner: &owner,
	}
}

func statusTestTier(id int64, listings ...StatusSupplyListing) StatusSupplyTier {
	plan := statusTestPlan
	return StatusSupplyTier{
		GroupID: id, Name: "Tier", Active: true, Plan: &plan,
		AskRange: &MarketAskRange{Min: decimal.RequireFromString("0.3"), Max: decimal.RequireFromString("0.6"), Step: decimal.RequireFromString("0.05")},
		Listings: listings,
	}
}

func newStatusTestService(t *testing.T, supply *statusSupplyFake, rooms *statusRoomsFake) (*StatusPageService, *statusSettingsRepo) {
	t.Helper()
	repo := &statusSettingsRepo{values: map[string]string{SettingKeyStatusPageEnabled: "true"}}
	svc := NewStatusPageService(repo, NewSettingService(repo, &config.Config{}), supply, rooms, nil, &config.Config{})
	return svc, repo
}

var (
	roomYes   = StatusDeviceRoom{Known: true, Room: true, LeasesKnown: true}
	roomFull  = StatusDeviceRoom{Known: true, Room: false, LeasesKnown: true}
	roomError = StatusDeviceRoom{}
)

// ---- tier state table ----

func TestStatusTierStates(t *testing.T) {
	future := time.Now().Add(time.Hour)
	mk := func(id int64, mut func(a *Account, l *StatusSupplyListing)) StatusSupplyListing {
		a := statusTestAccount(id)
		l := statusTestListing(a)
		if mut != nil {
			mut(a, &l)
		}
		return l
	}
	cases := []struct {
		name    string
		tier    StatusSupplyTier
		market  bool
		free    bool
		answers map[int64]StatusDeviceRoom
		want    string
		noRedis bool
	}{
		{name: "room", tier: statusTestTier(1, mk(11, nil)), answers: map[int64]StatusDeviceRoom{11: roomYes}, want: StatusTierAvailable},
		{name: "full", tier: statusTestTier(1, mk(11, nil)), answers: map[int64]StatusDeviceRoom{11: roomFull}, want: StatusTierBusy},
		{name: "one full + one read error", tier: statusTestTier(1, mk(11, nil), mk(12, nil)),
			answers: map[int64]StatusDeviceRoom{11: roomFull, 12: roomError}, want: StatusTierUnknown},
		{name: "one ok + one read error", tier: statusTestTier(1, mk(11, nil), mk(12, nil)),
			answers: map[int64]StatusDeviceRoom{11: roomError, 12: roomYes}, want: StatusTierAvailable},
		{name: "paused sole seller", tier: statusTestTier(1, mk(11, func(a *Account, _ *StatusSupplyListing) { a.OwnerPausedAt = &future })),
			want: StatusTierBusy, noRedis: true},
		{name: "withdraw requested", tier: statusTestTier(1, mk(11, func(a *Account, _ *StatusSupplyListing) { a.OwnerWithdrawRequestedAt = &future })),
			want: StatusTierBusy, noRedis: true},
		{name: "rate limited", tier: statusTestTier(1, mk(11, func(a *Account, _ *StatusSupplyListing) { a.RateLimitResetAt = &future })),
			want: StatusTierBusy, noRedis: true},
		{name: "self-onboarded without proxy", tier: statusTestTier(1, mk(11, func(a *Account, _ *StatusSupplyListing) { a.SelfOnboarded = true })),
			want: StatusTierBusy, noRedis: true},
		{name: "zero concurrency", tier: statusTestTier(1, mk(11, func(a *Account, _ *StatusSupplyListing) { a.Concurrency = 0 })),
			want: StatusTierBusy, noRedis: true},
		{name: "quote off grid", tier: statusTestTier(1, mk(11, func(_ *Account, l *StatusSupplyListing) {
			v := decimal.RequireFromString("0.33")
			l.AskRate = &v
		})), want: StatusTierBusy, noRedis: true},
		{name: "plan mismatch", tier: statusTestTier(1, mk(11, func(_ *Account, l *StatusSupplyListing) {
			p := "pro"
			l.ListingPlan = &p
		})), want: StatusTierBusy, noRedis: true},
		{name: "not a market member", tier: statusTestTier(1, mk(11, func(_ *Account, l *StatusSupplyListing) { l.MarketMember = false })),
			want: StatusTierBusy, noRedis: true},
		{name: "owner inactive", tier: statusTestTier(1, mk(11, func(_ *Account, l *StatusSupplyListing) { l.OwnerUserStatus = "disabled" })),
			want: StatusTierBusy, noRedis: true},
		{name: "owner event of another owner", tier: statusTestTier(1, mk(11, func(_ *Account, l *StatusSupplyListing) {
			other := int64(9)
			l.LatestOwnerEventOwner = &other
		})), want: StatusTierBusy, noRedis: true},
		{name: "max sessions configured", tier: statusTestTier(1, mk(11, func(a *Account, _ *StatusSupplyListing) { a.Extra["max_sessions"] = 2 })),
			want: StatusTierBusy, noRedis: true},
		{name: "5h window over the gate", tier: statusTestTier(1, mk(11, func(a *Account, _ *StatusSupplyListing) {
			a.Extra["session_window_utilization"] = 0.95
			a.SessionWindowEnd = &future
		})), want: StatusTierBusy, noRedis: true},
		{name: "trusted-only sole seller", tier: statusTestTier(1, mk(11, func(a *Account, _ *StatusSupplyListing) {
			a.Extra["claude_oauth_carpool_trusted_only"] = true
		})), want: StatusTierBusy, noRedis: true},
		{name: "specific users only", tier: statusTestTier(1, mk(11, func(a *Account, _ *StatusSupplyListing) {
			a.Extra["claude_oauth_carpool_users_only"] = true
			a.CarpoolUserIDs = []int64{7}
		})), want: StatusTierBusy, noRedis: true},
		{name: "account deleted", tier: statusTestTier(1, mk(11, func(_ *Account, l *StatusSupplyListing) { l.Account = nil })),
			want: StatusTierBusy, noRedis: true},
		{name: "account unreadable", tier: statusTestTier(1, mk(11, func(_ *Account, l *StatusSupplyListing) {
			l.Account = nil
			l.AccountUnreadable = true
		})), want: StatusTierUnknown, noRedis: true},
		{name: "zero listings", tier: statusTestTier(1), want: StatusTierClosed, noRedis: true},
		{name: "inactive group", tier: func() StatusSupplyTier { t := statusTestTier(1, mk(11, nil)); t.Active = false; return t }(),
			answers: map[int64]StatusDeviceRoom{11: roomYes}, want: StatusTierClosed, noRedis: true},
		{name: "market off", tier: statusTestTier(1, mk(11, nil)), market: false, free: true,
			answers: map[int64]StatusDeviceRoom{11: roomYes}, want: StatusTierClosed, noRedis: true},
		{name: "free pricing off", tier: statusTestTier(1, mk(11, nil)), market: true, free: false,
			answers: map[int64]StatusDeviceRoom{11: roomYes}, want: StatusTierClosed, noRedis: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			market, free := true, true
			if tc.name == "market off" || tc.name == "free pricing off" {
				market, free = tc.market, tc.free
			}
			supply := &statusSupplyFake{supply: &StatusSupply{MarketEnabled: market, FreePricingEnabled: free, Tiers: []StatusSupplyTier{tc.tier}}}
			rooms := &statusRoomsFake{answers: tc.answers}
			svc, _ := newStatusTestService(t, supply, rooms)
			page, err := svc.Get(context.Background())
			require.NoError(t, err)
			require.Len(t, page.Tiers, 1)
			require.Equal(t, tc.want, page.Tiers[0].State)
			if tc.noRedis {
				require.Empty(t, rooms.asked, "no device registry read")
			}
		})
	}
}

// Every step is decided (ample) after the first batch: the rest is never
// read (status_price_ladder_test.go covers reading past the first seller).
func TestStatusStopsScanningOnceEveryStepIsDecided(t *testing.T) {
	tier := statusTestTier(1)
	for id := int64(1); id <= 200; id++ {
		tier.Listings = append(tier.Listings, statusTestListing(statusTestAccount(id)))
	}
	answers := map[int64]StatusDeviceRoom{}
	for id := int64(1); id <= 200; id++ {
		answers[id] = roomYes
	}
	rooms := &statusRoomsFake{answers: answers}
	supply := &statusSupplyFake{supply: &StatusSupply{MarketEnabled: true, FreePricingEnabled: true, Tiers: []StatusSupplyTier{tier}}}
	svc, _ := newStatusTestService(t, supply, rooms)
	page, err := svc.Get(context.Background())
	require.NoError(t, err)
	require.Equal(t, StatusTierAvailable, page.Tiers[0].State)
	require.Len(t, rooms.asked, statusRoomBatchSize, "one batch, then every step is decided")
}

// slowRooms answers after the scan budget: the first batch's results arrive
// late (unknown), the rest is never read.
type slowRooms struct{ calls atomic.Int32 }

func (r *slowRooms) ReadStatusDeviceRoom(ctx context.Context, queries []StatusDeviceRoomQuery) []StatusDeviceRoom {
	r.calls.Add(1)
	<-ctx.Done()
	out := make([]StatusDeviceRoom, len(queries))
	for i := range out {
		out[i] = StatusDeviceRoom{Known: true, Room: true, LeasesKnown: true} // late: must not count
	}
	return out
}

func TestStatusScanBudgetEndsUnknown(t *testing.T) {
	tier := statusTestTier(1)
	for id := int64(1); id <= 2*statusRoomBatchSize; id++ {
		tier.Listings = append(tier.Listings, statusTestListing(statusTestAccount(id)))
	}
	supply := &statusSupplyFake{supply: &StatusSupply{MarketEnabled: true, FreePricingEnabled: true, Tiers: []StatusSupplyTier{tier}}}
	rooms := &slowRooms{}
	repo := &statusSettingsRepo{values: map[string]string{SettingKeyStatusPageEnabled: "true"}}
	svc := NewStatusPageService(repo, NewSettingService(repo, &config.Config{}), supply, rooms, nil, &config.Config{})
	svc.scanBudget = 20 * time.Millisecond
	page, err := svc.Get(context.Background())
	require.NoError(t, err)
	require.Equal(t, StatusTierUnknown, page.Tiers[0].State, "undecided at the budget is unknown, never busy")
	require.EqualValues(t, 1, rooms.calls.Load())
}

func TestStatusDeviceRoomQueryPolicy(t *testing.T) {
	a := statusTestAccount(1)
	q := statusDeviceRoomQuery(a)
	require.Equal(t, 3, q.Limit)
	require.Nil(t, q.Policy, "no cycle budget without the flag")
	a.Extra["claude_oauth_carpool_auto_expand_enabled"] = true
	a.Extra["claude_oauth_carpool_maintenance_admissions_per_cycle"] = 2
	a.Extra[CarpoolMaintenanceGenerationKey] = "00000000000000000042"
	q = statusDeviceRoomQuery(a)
	require.NotNil(t, q.Policy)
	require.Equal(t, 2, q.Policy.Admissions)
	require.Equal(t, "00000000000000000042", q.Policy.Generation)
	// Same policy as the market device admission.
	limit, budget, admissions, generation := marketDevicePolicy(a)
	require.Equal(t, limit, q.Limit)
	require.True(t, budget)
	require.Equal(t, admissions, q.Policy.Admissions)
	require.Equal(t, generation, q.Policy.Generation)
}

func TestStatusFiveHourGuardPolicyMatchesGateway(t *testing.T) {
	now := time.Now()
	future := now.Add(time.Hour)
	tier := statusTestTier(1)

	defaultAcc := statusTestAccount(1)
	defaultAcc.Extra["session_window_utilization"] = 0.85
	defaultAcc.SessionWindowEnd = &future

	disabledAcc := statusTestAccount(2)
	disabledAcc.Extra["session_window_utilization"] = 0.95
	disabledAcc.Extra[ClaudeOAuth5hNewSessionGuardEnabledKey] = false
	disabledAcc.SessionWindowEnd = &future

	customHighAcc := statusTestAccount(3)
	customHighAcc.Extra["session_window_utilization"] = 0.85
	customHighAcc.Extra[ClaudeOAuth5hNewSessionGuardEnabledKey] = true
	customHighAcc.Extra[ClaudeOAuth5hNewSessionGuardThresholdPercentKey] = 90.0
	customHighAcc.SessionWindowEnd = &future

	configs := []*config.Config{nil, {}, func() *config.Config {
		c := &config.Config{}
		c.Gateway.Scheduling.OpenAINewSessionQuotaGuardEnabled = false
		c.Gateway.Scheduling.OpenAINewSessionQuotaGuardThresholdPercent = 80
		return c
	}(), func() *config.Config {
		c := &config.Config{}
		c.Gateway.Scheduling.OpenAINewSessionQuotaGuardEnabled = true
		c.Gateway.Scheduling.OpenAINewSessionQuotaGuardThresholdPercent = 50
		return c
	}()}

	for _, cfg := range configs {
		gw := &GatewayService{cfg: cfg}
		for _, tc := range []struct {
			acc    *Account
			reject bool
		}{
			{defaultAcc, true},
			{disabledAcc, false},
			{customHighAcc, false},
		} {
			require.Equal(t, tc.reject, gw.shouldRejectNewSessionForHighFiveHourUsage(tc.acc, now))
			listing := statusTestListing(tc.acc)
			verdict := evaluateStatusListing(&tier, &listing, now, nil)
			if tc.reject {
				require.Equal(t, statusListingUnable, verdict)
			} else {
				require.Equal(t, statusListingCandidate, verdict)
			}
		}
	}
}

// ---- maintenance, switch, 503 ----

func TestStatusMaintenanceClosesAllWithoutScan(t *testing.T) {
	supply := &statusSupplyFake{supply: &StatusSupply{MarketEnabled: true, FreePricingEnabled: true,
		Tiers: []StatusSupplyTier{statusTestTier(1, statusTestListing(statusTestAccount(11))), statusTestTier(2)}}}
	rooms := &statusRoomsFake{answers: map[int64]StatusDeviceRoom{11: roomYes}}
	svc, repo := newStatusTestService(t, supply, rooms)
	repo.set(SettingKeyMaintenanceModeEnabled, "true")
	repo.set(SettingKeyMaintenanceMessage, "Upgrading")
	page, err := svc.Get(context.Background())
	require.NoError(t, err)
	require.True(t, page.Maintenance.Enabled)
	require.Equal(t, "Upgrading", page.Maintenance.Message)
	require.Len(t, page.Tiers, 2)
	for _, tier := range page.Tiers {
		require.Equal(t, StatusTierClosed, tier.State)
	}
	require.Empty(t, rooms.asked, "no supply scan in maintenance")
	require.Equal(t, []bool{false}, supply.listings, "tier list only")
}

func TestStatusDisabledIsNotFound(t *testing.T) {
	supply := &statusSupplyFake{supply: &StatusSupply{}}
	svc, repo := newStatusTestService(t, supply, &statusRoomsFake{})
	repo.set(SettingKeyStatusPageEnabled, "false")
	_, err := svc.Get(context.Background())
	require.ErrorIs(t, err, ErrStatusPageDisabled)
	require.Zero(t, supply.calls.Load())
}

func TestStatusCatalogUnreadableWithoutCacheIs503(t *testing.T) {
	supply := &statusSupplyFake{err: errors.New("db down")}
	svc, _ := newStatusTestService(t, supply, &statusRoomsFake{})
	_, err := svc.Get(context.Background())
	require.ErrorIs(t, err, ErrStatusUnavailable)
	// The failure is cached briefly (no hammering).
	_, err = svc.Get(context.Background())
	require.ErrorIs(t, err, ErrStatusUnavailable)
	require.EqualValues(t, 1, supply.calls.Load())
}

// ---- cache ----

func TestStatusCacheHitAndFailureKeepsSampleTime(t *testing.T) {
	now := time.Date(2026, 12, 5, 7, 0, 0, 0, time.UTC)
	supply := &statusSupplyFake{supply: &StatusSupply{MarketEnabled: true, FreePricingEnabled: true,
		Tiers: []StatusSupplyTier{statusTestTier(1, statusTestListing(statusTestAccount(11)))}}}
	rooms := &statusRoomsFake{answers: map[int64]StatusDeviceRoom{11: roomYes}}
	svc, _ := newStatusTestService(t, supply, rooms)
	svc.now = func() time.Time { return now }

	page, err := svc.Get(context.Background())
	require.NoError(t, err)
	require.Equal(t, StatusTierAvailable, page.Tiers[0].State)
	require.Equal(t, now, page.GeneratedAt)

	// Hit: no recompute within 30 s.
	now = now.Add(20 * time.Second)
	page, err = svc.Get(context.Background())
	require.NoError(t, err)
	require.EqualValues(t, 1, supply.calls.Load())
	require.Equal(t, now.Add(-20*time.Second), page.GeneratedAt)

	// Expired + failing refresh: the old green is not served as fresh.
	now = now.Add(20 * time.Second)
	supply.mu.Lock()
	supply.err = errors.New("db down")
	supply.mu.Unlock()
	page, err = svc.Get(context.Background())
	require.NoError(t, err)
	require.EqualValues(t, 2, supply.calls.Load())
	require.Equal(t, StatusTierUnknown, page.Tiers[0].State)
	require.Equal(t, now.Add(-40*time.Second), page.GeneratedAt, "sample time never re-stamped")

	// Beyond the trust window: 503.
	now = now.Add(statusCatalogTrustTTL + time.Minute)
	_, err = svc.Get(context.Background())
	require.ErrorIs(t, err, ErrStatusUnavailable)

	// Recovery: a fresh sample.
	now = now.Add(10 * time.Second)
	supply.mu.Lock()
	supply.err = nil
	supply.mu.Unlock()
	page, err = svc.Get(context.Background())
	require.NoError(t, err)
	require.Equal(t, StatusTierAvailable, page.Tiers[0].State)
	require.Equal(t, now, page.GeneratedAt)
}

func TestStatusMaintenanceToggleRefreshesImmediately(t *testing.T) {
	supply := &statusSupplyFake{supply: &StatusSupply{MarketEnabled: true, FreePricingEnabled: true,
		Tiers: []StatusSupplyTier{statusTestTier(1, statusTestListing(statusTestAccount(11)))}}}
	rooms := &statusRoomsFake{answers: map[int64]StatusDeviceRoom{11: roomYes}}
	svc, repo := newStatusTestService(t, supply, rooms)
	now := time.Now()
	svc.now = func() time.Time { return now }
	page, err := svc.Get(context.Background())
	require.NoError(t, err)
	require.Equal(t, StatusTierAvailable, page.Tiers[0].State)
	repo.set(SettingKeyMaintenanceModeEnabled, "true")
	// The maintenance status has its own 2 s cache.
	svc.settings.maintenanceCache.Store((*cachedMaintenanceStatus)(nil))
	page, err = svc.Get(context.Background())
	require.NoError(t, err)
	require.True(t, page.Maintenance.Enabled)
	require.Equal(t, StatusTierClosed, page.Tiers[0].State, "a cached green is not served during maintenance")
}

func TestStatusSingleflight(t *testing.T) {
	block := make(chan struct{})
	supply := &statusSupplyFake{block: block, supply: &StatusSupply{MarketEnabled: true, FreePricingEnabled: true,
		Tiers: []StatusSupplyTier{statusTestTier(1)}}}
	svc, _ := newStatusTestService(t, supply, &statusRoomsFake{})
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := svc.Get(context.Background())
			errs <- err
		}()
	}
	require.Eventually(t, func() bool { return supply.calls.Load() >= 1 }, time.Second, 5*time.Millisecond)
	time.Sleep(50 * time.Millisecond) // let the other callers join the flight
	close(block)
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	require.EqualValues(t, 1, supply.calls.Load())
}

func TestStatusRequestCancelDoesNotCancelRefresh(t *testing.T) {
	block := make(chan struct{})
	supply := &statusSupplyFake{block: block, supply: &StatusSupply{MarketEnabled: true, FreePricingEnabled: true,
		Tiers: []StatusSupplyTier{statusTestTier(1)}}}
	svc, _ := newStatusTestService(t, supply, &statusRoomsFake{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := svc.Get(ctx)
		done <- err
	}()
	require.Eventually(t, func() bool { return supply.calls.Load() == 1 }, time.Second, 5*time.Millisecond)
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)
	close(block)
	require.Eventually(t, func() bool { return svc.snapshot.Load() != nil }, time.Second, 5*time.Millisecond)
	page, err := svc.Get(context.Background())
	require.NoError(t, err)
	require.Equal(t, StatusTierClosed, page.Tiers[0].State)
	require.EqualValues(t, 1, supply.calls.Load(), "the finished refresh is reused")
}

// ---- notice ----

func TestStatusNoticeWindowAndValidation(t *testing.T) {
	start := time.Date(2026, 12, 5, 8, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	n := &StatusNotice{Text: "  Maintenance tonight  ", StartsAt: &start, EndsAt: &end}
	require.NoError(t, n.Normalize())
	require.Equal(t, "Maintenance tonight", n.Text)
	require.False(t, n.EffectiveAt(start.Add(-time.Second)))
	require.True(t, n.EffectiveAt(start), "start is inclusive")
	require.True(t, n.EffectiveAt(end.Add(-time.Second)))
	require.False(t, n.EffectiveAt(end), "end is exclusive")
	open := &StatusNotice{Text: "x"}
	require.NoError(t, open.Normalize())
	require.True(t, open.EffectiveAt(start))

	for name, bad := range map[string]*StatusNotice{
		"empty":       {Text: "   "},
		"too long":    {Text: strings.Repeat("a", StatusNoticeMaxRunes+1)},
		"same bounds": {Text: "x", StartsAt: &start, EndsAt: &start},
		"reversed":    {Text: "x", StartsAt: &end, EndsAt: &start},
		"control":     {Text: "a\x00b"},
	} {
		require.Error(t, bad.Normalize(), name)
	}
	long := []rune{}
	for i := 0; i < StatusNoticeMaxRunes; i++ {
		long = append(long, '维')
	}
	require.NoError(t, (&StatusNotice{Text: string(long)}).Normalize(), "500 characters, not bytes")
	require.NoError(t, (&StatusNotice{Text: "line 1\r\nline 2"}).Normalize())

	// Zone offsets are stored in UTC.
	zone := time.FixedZone("UTC+8", 8*3600)
	local := time.Date(2026, 12, 5, 16, 0, 0, 0, zone)
	z := &StatusNotice{Text: "x", StartsAt: &local}
	require.NoError(t, z.Normalize())
	require.Equal(t, time.UTC, z.StartsAt.Location())
	require.True(t, z.StartsAt.Equal(start))
}

func TestStatusNoticeServedOnlyInsideWindow(t *testing.T) {
	supply := &statusSupplyFake{supply: &StatusSupply{MarketEnabled: true, FreePricingEnabled: true}}
	svc, repo := newStatusTestService(t, supply, &statusRoomsFake{})
	now := time.Date(2026, 12, 5, 7, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return now }
	start, end := now.Add(time.Hour), now.Add(2*time.Hour)
	_, err := svc.settings.SetStatusNotice(context.Background(), &StatusNotice{Text: "Planned work", StartsAt: &start, EndsAt: &end})
	require.NoError(t, err)

	page, err := svc.Get(context.Background())
	require.NoError(t, err)
	require.Nil(t, page.Notice, "not yet effective")

	now = start
	page, err = svc.Get(context.Background())
	require.NoError(t, err)
	require.NotNil(t, page.Notice)
	require.Equal(t, "Planned work", page.Notice.Text)

	now = end
	page, err = svc.Get(context.Background())
	require.NoError(t, err)
	require.Nil(t, page.Notice, "ended")

	// A corrupt stored notice is dropped, the page stays up.
	repo.set(SettingKeyStatusNotice, "{oops")
	now = start.Add(time.Minute)
	page, err = svc.Get(context.Background())
	require.NoError(t, err)
	require.Nil(t, page.Notice)

	require.NoError(t, svc.settings.ClearStatusNotice(context.Background()))
	got, err := svc.settings.GetStatusNotice(context.Background())
	require.NoError(t, err)
	require.Nil(t, got)
}

func TestStatusSettingsReadFailureIsUnavailable(t *testing.T) {
	supply := &statusSupplyFake{supply: &StatusSupply{MarketEnabled: true, FreePricingEnabled: true}}
	svc, repo := newStatusTestService(t, supply, &statusRoomsFake{})
	now := time.Now()
	svc.now = func() time.Time { return now }
	_, err := svc.Get(context.Background())
	require.NoError(t, err)
	repo.mu.Lock()
	repo.err = errors.New("db down")
	repo.mu.Unlock()
	now = now.Add(time.Second)
	_, err = svc.Get(context.Background())
	require.NoError(t, err, "within the 2 s settings cache")
	now = now.Add(5 * time.Second)
	_, err = svc.Get(context.Background())
	require.ErrorIs(t, err, ErrStatusUnavailable, "a stale enabled/notice is never served")
}

func TestStatusMaintenanceUnreadableIsUnavailable(t *testing.T) {
	supply := &statusSupplyFake{supply: &StatusSupply{MarketEnabled: true, FreePricingEnabled: true,
		Tiers: []StatusSupplyTier{statusTestTier(1, statusTestListing(statusTestAccount(11)))}}}
	rooms := &statusRoomsFake{answers: map[int64]StatusDeviceRoom{11: roomYes}}
	svc, repo := newStatusTestService(t, supply, rooms)
	page, err := svc.Get(context.Background())
	require.NoError(t, err)
	require.Equal(t, StatusTierAvailable, page.Tiers[0].State)
	repo.mu.Lock()
	repo.failKeys = map[string]bool{SettingKeyMaintenanceModeEnabled: true}
	repo.mu.Unlock()
	svc.settings.maintenanceCache.Store((*cachedMaintenanceStatus)(nil))
	_, err = svc.Get(context.Background())
	require.ErrorIs(t, err, ErrStatusUnavailable, "the cached green is not served with an unknown maintenance state")
}

func TestStatusListingsUnreadableKeepsCatalog(t *testing.T) {
	inactive := statusTestTier(2)
	inactive.Active = false
	supply := &statusSupplyFake{supply: &StatusSupply{MarketEnabled: true, FreePricingEnabled: true,
		Tiers: []StatusSupplyTier{statusTestTier(1), inactive}, ListingsReadError: errors.New("listings query failed")}}
	svc, _ := newStatusTestService(t, supply, &statusRoomsFake{})
	now := time.Now()
	svc.now = func() time.Time { return now }
	page, err := svc.Get(context.Background())
	require.NoError(t, err, "no 503 when the catalog itself was read")
	require.Equal(t, StatusTierUnknown, page.Tiers[0].State)
	require.Equal(t, StatusTierClosed, page.Tiers[1].State, "a closed tier stays closed")
	// Read errors are retried soon (failure TTL), not held 30 s.
	now = now.Add(statusFailureTTL + statusFailureJitter)
	_, err = svc.Get(context.Background())
	require.NoError(t, err)
	require.EqualValues(t, 2, supply.calls.Load())
}

func TestStatusSimpleRunModeIsClosed(t *testing.T) {
	supply := &statusSupplyFake{supply: &StatusSupply{MarketEnabled: true, FreePricingEnabled: true,
		Tiers: []StatusSupplyTier{statusTestTier(1, statusTestListing(statusTestAccount(11)))}}}
	rooms := &statusRoomsFake{answers: map[int64]StatusDeviceRoom{11: roomYes}}
	repo := &statusSettingsRepo{values: map[string]string{SettingKeyStatusPageEnabled: "true"}}
	cfg := &config.Config{RunMode: config.RunModeSimple}
	svc := NewStatusPageService(repo, NewSettingService(repo, cfg), supply, rooms, nil, cfg)
	page, err := svc.Get(context.Background())
	require.NoError(t, err)
	require.Equal(t, StatusTierClosed, page.Tiers[0].State)
	require.Empty(t, rooms.asked)
}

func TestStatusPageEnabledIsInjectedPublicSetting(t *testing.T) {
	for raw, want := range map[string]bool{"true": true, "false": false, "": false} {
		repo := &statusSettingsRepo{values: map[string]string{}}
		if raw != "" {
			repo.values[SettingKeyStatusPageEnabled] = raw
		}
		svc := NewSettingService(repo, &config.Config{})
		pub, err := svc.GetPublicSettings(context.Background())
		require.NoError(t, err)
		require.Equal(t, want, pub.StatusPageEnabled)
		injected, err := svc.GetPublicSettingsForInjection(context.Background())
		require.NoError(t, err)
		data, err := json.Marshal(injected)
		require.NoError(t, err)
		if want {
			require.Contains(t, string(data), `"status_page_enabled":true`, "window.__APP_CONFIG__ carries the switch")
		} else {
			require.Contains(t, string(data), `"status_page_enabled":false`, "always present, never omitted")
		}
	}
}

// ---- window cost / RPM gates ----

type statusWindowStatsFake struct {
	cost  float64
	err   error
	calls atomic.Int32
}

func (f *statusWindowStatsFake) GetAccountWindowStats(context.Context, int64, time.Time) (*usagestats.AccountStats, error) {
	f.calls.Add(1)
	if f.err != nil {
		return nil, f.err
	}
	return &usagestats.AccountStats{StandardCost: f.cost}, nil
}

func TestStatusRPMAndWindowCostGates(t *testing.T) {
	withRPM := func(a *Account) { a.Extra["base_rpm"] = 10 }
	withCost := func(a *Account) { a.Extra["window_cost_limit"] = 50.0 }
	cases := []struct {
		name   string
		setup  func(a *Account)
		room   StatusDeviceRoom
		stats  *statusWindowStatsFake
		want   string
		dbRead bool
	}{
		{name: "rpm under base", setup: withRPM, room: StatusDeviceRoom{Known: true, Room: true, LeasesKnown: true, RPM: 3, RPMKnown: true}, want: StatusTierAvailable},
		{name: "rpm at base (sticky only)", setup: withRPM, room: StatusDeviceRoom{Known: true, Room: true, LeasesKnown: true, RPM: 10, RPMKnown: true}, want: StatusTierBusy},
		{name: "rpm unreadable", setup: withRPM, room: StatusDeviceRoom{Known: true, Room: true, LeasesKnown: true}, want: StatusTierUnknown},
		{name: "rpm blocked beats unknown device", setup: withRPM, room: StatusDeviceRoom{RPM: 99, RPMKnown: true}, want: StatusTierBusy},
		{name: "cost cached under limit", setup: withCost, room: StatusDeviceRoom{Known: true, Room: true, LeasesKnown: true, WindowCost: 10, WindowCostHit: true, WindowCostKnown: true}, want: StatusTierAvailable},
		{name: "cost cached in sticky reserve", setup: withCost, room: StatusDeviceRoom{Known: true, Room: true, LeasesKnown: true, WindowCost: 50, WindowCostHit: true, WindowCostKnown: true}, want: StatusTierBusy},
		{name: "cost unreadable", setup: withCost, room: StatusDeviceRoom{Known: true, Room: true, LeasesKnown: true}, want: StatusTierUnknown},
		{name: "cost miss read from usage log", setup: withCost, room: StatusDeviceRoom{Known: true, Room: true, LeasesKnown: true, WindowCostKnown: true},
			stats: &statusWindowStatsFake{cost: 60}, want: StatusTierBusy, dbRead: true},
		{name: "cost miss usage log under limit", setup: withCost, room: StatusDeviceRoom{Known: true, Room: true, LeasesKnown: true, WindowCostKnown: true},
			stats: &statusWindowStatsFake{cost: 1}, want: StatusTierAvailable, dbRead: true},
		{name: "cost miss usage log fails", setup: withCost, room: StatusDeviceRoom{Known: true, Room: true, LeasesKnown: true, WindowCostKnown: true},
			stats: &statusWindowStatsFake{err: errors.New("db")}, want: StatusTierUnknown, dbRead: true},
		{name: "device full skips the usage log", setup: withCost, room: StatusDeviceRoom{Known: true, Room: false, LeasesKnown: true, WindowCostKnown: true},
			stats: &statusWindowStatsFake{cost: 1}, want: StatusTierBusy},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := statusTestAccount(11)
			tc.setup(a)
			supply := &statusSupplyFake{supply: &StatusSupply{MarketEnabled: true, FreePricingEnabled: true,
				Tiers: []StatusSupplyTier{statusTestTier(1, statusTestListing(a))}}}
			rooms := &statusRoomsFake{answers: map[int64]StatusDeviceRoom{11: tc.room}}
			repo := &statusSettingsRepo{values: map[string]string{SettingKeyStatusPageEnabled: "true"}}
			var stats StatusWindowStatsReader
			if tc.stats != nil {
				stats = tc.stats
			}
			svc := NewStatusPageService(repo, NewSettingService(repo, &config.Config{}), supply, rooms, stats, &config.Config{})
			page, err := svc.Get(context.Background())
			require.NoError(t, err)
			require.Equal(t, tc.want, page.Tiers[0].State)
			if tc.stats != nil {
				require.Equal(t, tc.dbRead, tc.stats.calls.Load() == 1)
			}
		})
	}
	q := statusDeviceRoomQuery(func() *Account { a := statusTestAccount(1); withRPM(a); withCost(a); return a }())
	require.True(t, q.RPMNeeded)
	require.True(t, q.WindowCostNeeded)
	q = statusDeviceRoomQuery(statusTestAccount(1))
	require.False(t, q.RPMNeeded, "no RPM read when no base RPM")
	require.False(t, q.WindowCostNeeded)
}

// ---- generated_at is never re-stamped by a check that verified nothing ----

func TestStatusUnverifiedCheckKeepsVerifiedTime(t *testing.T) {
	t0 := time.Date(2026, 12, 5, 7, 0, 0, 0, time.UTC)
	now := t0
	tierWithSeller := statusTestTier(1, statusTestListing(statusTestAccount(11)))
	supply := &statusSupplyFake{supply: &StatusSupply{MarketEnabled: true, FreePricingEnabled: true,
		Tiers: []StatusSupplyTier{tierWithSeller, statusTestTier(2)}}}
	rooms := &statusRoomsFake{answers: map[int64]StatusDeviceRoom{11: roomYes}}
	svc, _ := newStatusTestService(t, supply, rooms)
	svc.now = func() time.Time { return now }
	page, err := svc.Get(context.Background())
	require.NoError(t, err)
	require.Equal(t, t0, page.GeneratedAt)
	require.Equal(t, StatusTierAvailable, page.Tiers[0].State)

	// Every candidate read errors: nothing verified, the time stays t0.
	now = t0.Add(time.Minute)
	rooms.mu.Lock()
	rooms.answers[11] = roomError
	rooms.mu.Unlock()
	page, err = svc.Get(context.Background())
	require.NoError(t, err)
	require.Equal(t, StatusTierUnknown, page.Tiers[0].State)
	require.Equal(t, StatusTierClosed, page.Tiers[1].State, "zero listings is still provably closed")
	require.Equal(t, t0, page.GeneratedAt, "never a fresh time for an unverified check")

	// The listings query fails: same.
	now = t0.Add(2 * time.Minute)
	supply.mu.Lock()
	supply.supply.ListingsReadError = errors.New("listings query failed")
	supply.mu.Unlock()
	page, err = svc.Get(context.Background())
	require.NoError(t, err)
	require.Equal(t, StatusTierUnknown, page.Tiers[0].State)
	require.Equal(t, t0, page.GeneratedAt)

	// A verified check moves the time again.
	now = t0.Add(3 * time.Minute)
	supply.mu.Lock()
	supply.supply.ListingsReadError = nil
	supply.mu.Unlock()
	rooms.mu.Lock()
	rooms.answers[11] = roomFull
	rooms.mu.Unlock()
	page, err = svc.Get(context.Background())
	require.NoError(t, err)
	require.Equal(t, StatusTierBusy, page.Tiers[0].State)
	require.Equal(t, now, page.GeneratedAt)
}

func TestStatusAccountsUnreadableKeepsListings(t *testing.T) {
	l := statusTestListing(statusTestAccount(11))
	l.Account, l.AccountUnreadable = nil, true
	supply := &statusSupplyFake{supply: &StatusSupply{MarketEnabled: true, FreePricingEnabled: true,
		Tiers: []StatusSupplyTier{statusTestTier(1, l), statusTestTier(2)}}}
	svc, _ := newStatusTestService(t, supply, &statusRoomsFake{})
	page, err := svc.Get(context.Background())
	require.NoError(t, err)
	require.Equal(t, StatusTierUnknown, page.Tiers[0].State)
	require.Equal(t, StatusTierClosed, page.Tiers[1].State)
}

// ---- the scan budget bounds a reader that ignores its context ----

type stuckRooms struct{ release chan struct{} }

func (r *stuckRooms) ReadStatusDeviceRoom(_ context.Context, queries []StatusDeviceRoomQuery) []StatusDeviceRoom {
	<-r.release // ignores ctx, like a socket read past ReadTimeout
	out := make([]StatusDeviceRoom, len(queries))
	for i := range out {
		out[i] = roomYes
	}
	return out
}

func TestStatusScanBudgetBoundsIgnoringReader(t *testing.T) {
	supply := &statusSupplyFake{supply: &StatusSupply{MarketEnabled: true, FreePricingEnabled: true,
		Tiers: []StatusSupplyTier{statusTestTier(1, statusTestListing(statusTestAccount(11)))}}}
	rooms := &stuckRooms{release: make(chan struct{})}
	defer close(rooms.release)
	repo := &statusSettingsRepo{values: map[string]string{SettingKeyStatusPageEnabled: "true"}}
	svc := NewStatusPageService(repo, NewSettingService(repo, &config.Config{}), supply, rooms, nil, &config.Config{})
	svc.scanBudget = 50 * time.Millisecond
	start := time.Now()
	page, err := svc.Get(context.Background())
	require.NoError(t, err)
	require.Less(t, time.Since(start), time.Second, "stops waiting at the budget")
	require.Equal(t, StatusTierUnknown, page.Tiers[0].State)
}

// ---- the notice is decided when the answer is built ----

func TestStatusNoticeDecidedAfterRefresh(t *testing.T) {
	start := time.Date(2026, 12, 5, 8, 0, 0, 0, time.UTC)
	now := start.Add(-time.Second)
	supply := &statusSupplyFake{supply: &StatusSupply{MarketEnabled: true, FreePricingEnabled: true}}
	svc, _ := newStatusTestService(t, supply, &statusRoomsFake{})
	svc.now = func() time.Time { return now }
	_, err := svc.settings.SetStatusNotice(context.Background(), &StatusNotice{Text: "Now", StartsAt: &start})
	require.NoError(t, err)
	// The (slow) refresh crosses the notice start.
	supply.onLoad = func() { now = start }
	page, err := svc.Get(context.Background())
	require.NoError(t, err)
	require.NotNil(t, page.Notice, "the window is judged at answer time")
}

func TestStatusNoticeCorruptIsReported(t *testing.T) {
	repo := &statusSettingsRepo{values: map[string]string{SettingKeyStatusNotice: "{oops"}}
	_, err := NewSettingService(repo, &config.Config{}).GetStatusNotice(context.Background())
	require.ErrorIs(t, err, ErrStatusNoticeCorrupt)
}

// ---- final round ----

func TestStatusSwitchesUnreadIsUnknownNotClosed(t *testing.T) {
	inactive := statusTestTier(2)
	inactive.Active = false
	supply := &statusSupplyFake{supply: &StatusSupply{SwitchesUnread: true, ListingsReadError: errors.New("switch read failed"),
		Tiers: []StatusSupplyTier{statusTestTier(1), inactive}}}
	svc, _ := newStatusTestService(t, supply, &statusRoomsFake{})
	now := time.Now()
	svc.now = func() time.Time { return now }
	page, err := svc.Get(context.Background())
	require.NoError(t, err)
	require.Equal(t, StatusTierUnknown, page.Tiers[0].State, "an unread switch is not a confirmed close")
	require.Equal(t, StatusTierClosed, page.Tiers[1].State, "an inactive tier is closed")
	now = now.Add(statusFailureTTL + statusFailureJitter)
	_, err = svc.Get(context.Background())
	require.NoError(t, err)
	require.EqualValues(t, 2, supply.calls.Load(), "short failure TTL, not 30 s")

	// A switch read as off is a confirmed close.
	off := &statusSupplyFake{supply: &StatusSupply{MarketEnabled: false, FreePricingEnabled: true, Tiers: []StatusSupplyTier{statusTestTier(1)}}}
	svc2, _ := newStatusTestService(t, off, &statusRoomsFake{})
	page, err = svc2.Get(context.Background())
	require.NoError(t, err)
	require.Equal(t, StatusTierClosed, page.Tiers[0].State)
}

func TestStatusColdStartPinsFirstUnverifiedTime(t *testing.T) {
	first := time.Date(2026, 12, 5, 7, 0, 0, 0, time.UTC)
	now := first
	supply := &statusSupplyFake{supply: &StatusSupply{MarketEnabled: true, FreePricingEnabled: true,
		Tiers: []StatusSupplyTier{statusTestTier(1, statusTestListing(statusTestAccount(11)))}}}
	rooms := &statusRoomsFake{answers: map[int64]StatusDeviceRoom{11: roomError}}
	svc, _ := newStatusTestService(t, supply, rooms)
	svc.now = func() time.Time { return now }
	for i := 0; i < 3; i++ {
		page, err := svc.Get(context.Background())
		require.NoError(t, err)
		require.Equal(t, StatusTierUnknown, page.Tiers[0].State)
		require.Equal(t, first, page.GeneratedAt, "never advanced by an unverified refresh")
		now = now.Add(statusFailureTTL + statusFailureJitter)
	}
	rooms.mu.Lock()
	rooms.answers[11] = roomFull
	rooms.mu.Unlock()
	page, err := svc.Get(context.Background())
	require.NoError(t, err)
	require.Equal(t, StatusTierBusy, page.Tiers[0].State)
	require.Equal(t, now, page.GeneratedAt, "the first verified check moves the time")
}

func TestStatusReadCapAndCorruptCounters(t *testing.T) {
	// All process-wide read slots busy: the candidate is unknown, no read starts.
	supply := &statusSupplyFake{supply: &StatusSupply{MarketEnabled: true, FreePricingEnabled: true,
		Tiers: []StatusSupplyTier{statusTestTier(1, statusTestListing(statusTestAccount(11)))}}}
	rooms := &statusRoomsFake{answers: map[int64]StatusDeviceRoom{11: roomYes}}
	svc, _ := newStatusTestService(t, supply, rooms)
	for i := 0; i < cap(svc.readSlots); i++ {
		svc.readSlots <- struct{}{}
	}
	page, err := svc.Get(context.Background())
	require.NoError(t, err)
	require.Equal(t, StatusTierUnknown, page.Tiers[0].State)
	require.Empty(t, rooms.asked)

	// Negative RPM, non-finite or negative window cost: unknown.
	for name, tc := range map[string]struct {
		setup func(a *Account)
		room  StatusDeviceRoom
		stats *statusWindowStatsFake
	}{
		"negative rpm": {setup: func(a *Account) { a.Extra["base_rpm"] = 10 }, room: StatusDeviceRoom{Known: true, Room: true, LeasesKnown: true, RPM: -5, RPMKnown: true}},
		"negative cached cost": {setup: func(a *Account) { a.Extra["window_cost_limit"] = 50.0 },
			room: StatusDeviceRoom{Known: true, Room: true, LeasesKnown: true, WindowCost: -1, WindowCostHit: true, WindowCostKnown: true}},
		"NaN usage-log cost": {setup: func(a *Account) { a.Extra["window_cost_limit"] = 50.0 },
			room: StatusDeviceRoom{Known: true, Room: true, LeasesKnown: true, WindowCostKnown: true}, stats: &statusWindowStatsFake{cost: math.NaN()}},
	} {
		a := statusTestAccount(11)
		tc.setup(a)
		sup := &statusSupplyFake{supply: &StatusSupply{MarketEnabled: true, FreePricingEnabled: true,
			Tiers: []StatusSupplyTier{statusTestTier(1, statusTestListing(a))}}}
		repo := &statusSettingsRepo{values: map[string]string{SettingKeyStatusPageEnabled: "true"}}
		var stats StatusWindowStatsReader
		if tc.stats != nil {
			stats = tc.stats
		}
		s := NewStatusPageService(repo, NewSettingService(repo, &config.Config{}), sup, &statusRoomsFake{answers: map[int64]StatusDeviceRoom{11: tc.room}}, stats, &config.Config{})
		p, err := s.Get(context.Background())
		require.NoError(t, err, name)
		require.Equal(t, StatusTierUnknown, p.Tiers[0].State, name)
	}
}

func TestStatusCatalogFailureKeepsPinnedColdStartTime(t *testing.T) {
	t0 := time.Date(2026, 12, 5, 7, 0, 0, 0, time.UTC)
	now := t0
	supply := &statusSupplyFake{supply: &StatusSupply{MarketEnabled: true, FreePricingEnabled: true,
		Tiers: []StatusSupplyTier{statusTestTier(1, statusTestListing(statusTestAccount(11)))}}}
	svc, repo := newStatusTestService(t, supply, &statusRoomsFake{answers: map[int64]StatusDeviceRoom{11: roomError}})
	svc.now = func() time.Time { return now }
	page, err := svc.Get(context.Background())
	require.NoError(t, err)
	require.Equal(t, t0, page.GeneratedAt, "cold start, unverified: pinned")

	// Maintenance succeeds at t1 (catalog only).
	now = t0.Add(time.Minute)
	repo.set(SettingKeyMaintenanceModeEnabled, "true")
	svc.settings.maintenanceCache.Store((*cachedMaintenanceStatus)(nil))
	_, err = svc.Get(context.Background())
	require.NoError(t, err)

	// Maintenance off, the catalog read fails: still t0.
	now = t0.Add(2 * time.Minute)
	repo.set(SettingKeyMaintenanceModeEnabled, "false")
	svc.settings.maintenanceCache.Store((*cachedMaintenanceStatus)(nil))
	supply.mu.Lock()
	supply.err = errors.New("db down")
	supply.mu.Unlock()
	page, err = svc.Get(context.Background())
	require.NoError(t, err)
	require.Equal(t, StatusTierUnknown, page.Tiers[0].State)
	require.Equal(t, t0, page.GeneratedAt)
}

func TestStatusMultiPlatformTiersAndSwitches(t *testing.T) {
	prevAgy := domain.CurrentAntigravitySwitches()
	prevGrok := domain.CurrentGrokSwitches()
	t.Cleanup(func() {
		domain.SetAntigravitySwitches(prevAgy)
		domain.SetGrokSwitches(prevGrok)
	})

	owner := int64(5)
	ask := decimal.RequireFromString("0.10")
	rng := &MarketAskRange{Min: decimal.RequireFromString("0.03"), Max: decimal.RequireFromString("0.30"), Step: decimal.RequireFromString("0.01")}
	codexPlan, agyPlan, grokPlan := "codex_plus", "agy_pro", "grok_pro"

	codexAcc := &Account{
		ID: 20, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive,
		Schedulable: true, Concurrency: 3, OwnerUserID: &owner,
		Extra: map[string]any{
			"max_sessions":                 2,
			"session_idle_timeout_minutes": 15,
			// Anthropic-only gates must be ignored for OpenAI status checks.
			"base_rpm":          1,
			"window_cost_limit": 1.0,
		},
	}
	agyAcc := &Account{
		ID: 21, Platform: PlatformAntigravity, Type: AccountTypeOAuth, Status: StatusActive,
		Schedulable: true, Concurrency: 2, OwnerUserID: &owner,
		Credentials: map[string]any{AntigravityAccountMarkerKey: true},
	}
	grokAcc := &Account{
		ID: 22, Platform: PlatformGrok, Type: AccountTypeOAuth, Status: StatusActive,
		Schedulable: true, Concurrency: 2, OwnerUserID: &owner,
		Credentials: map[string]any{GrokAccountMarkerKey: true},
	}

	makeListing := func(acc *Account, plan string) StatusSupplyListing {
		p := plan
		return StatusSupplyListing{
			AccountID: acc.ID, ListingOwnerUserID: owner, ListingPlan: &p, AskRate: &ask,
			Account: acc, MarketMember: true, OwnerUserStatus: StatusActive, LatestOwnerEventOwner: &owner,
		}
	}

	supply := &statusSupplyFake{supply: &StatusSupply{
		MarketEnabled: true, FreePricingEnabled: true,
		Tiers: []StatusSupplyTier{
			{GroupID: 16, Platform: PlatformOpenAI, Name: "Codex Plus", Active: true, Plan: &codexPlan, AskRange: rng, Listings: []StatusSupplyListing{makeListing(codexAcc, codexPlan)}},
			{GroupID: 20, Platform: PlatformAntigravity, Name: "Antigravity Pro", Active: true, Plan: &agyPlan, AskRange: rng, Listings: []StatusSupplyListing{makeListing(agyAcc, agyPlan)}},
			{GroupID: 22, Platform: PlatformGrok, Name: "Grok Pro", Active: true, Plan: &grokPlan, AskRange: rng, Listings: []StatusSupplyListing{makeListing(grokAcc, grokPlan)}},
		},
	}}
	rooms := &statusRoomsFake{answers: map[int64]StatusDeviceRoom{
		20: {Known: true, Room: true, LeasesKnown: true, Sessions: 1, SessionsKnown: true},
		21: {Known: true, Room: true, LeasesKnown: true},
		22: {Known: true, Room: true, LeasesKnown: true},
	}}
	svc, _ := newStatusTestService(t, supply, rooms)

	// AGY/Grok visibility off: only Codex is exposed and available.
	domain.SetAntigravitySwitches(domain.AntigravitySwitches{})
	domain.SetGrokSwitches(domain.GrokSwitches{})
	page, err := svc.Get(context.Background())
	require.NoError(t, err)
	require.Len(t, page.Tiers, 1)
	require.Equal(t, PlatformOpenAI, page.Tiers[0].Platform)
	require.Equal(t, StatusTierAvailable, page.Tiers[0].State)

	// AGY visible but gateway off, Grok fully on: cache invalidates immediately.
	domain.SetAntigravitySwitches(domain.AntigravitySwitches{PlatformEnabled: true, UserVisibleEnabled: true})
	domain.SetGrokSwitches(domain.GrokSwitches{PlatformEnabled: true, UserVisibleEnabled: true, SchedulingEnabled: true, GatewayEnabled: true})
	page, err = svc.Get(context.Background())
	require.NoError(t, err)
	require.Len(t, page.Tiers, 3)
	require.Equal(t, StatusTierAvailable, page.Tiers[0].State)
	require.Equal(t, PlatformAntigravity, page.Tiers[1].Platform)
	require.Equal(t, StatusTierClosed, page.Tiers[1].State, "gateway off keeps visible tier closed")
	require.Equal(t, PlatformGrok, page.Tiers[2].Platform)
	require.Equal(t, StatusTierAvailable, page.Tiers[2].State)

	// AGY fully on, Codex hits max_sessions=2: AGY becomes available, Codex becomes busy.
	domain.SetAntigravitySwitches(domain.AntigravitySwitches{PlatformEnabled: true, UserVisibleEnabled: true, SchedulingEnabled: true, GatewayEnabled: true})
	rooms.mu.Lock()
	rooms.answers[20] = StatusDeviceRoom{Known: true, Room: true, LeasesKnown: true, Sessions: 2, SessionsKnown: true}
	rooms.mu.Unlock()
	page, err = svc.Get(context.Background())
	require.NoError(t, err)
	require.Equal(t, StatusTierBusy, page.Tiers[0].State, "Codex at max_sessions is busy")
	require.Equal(t, StatusTierAvailable, page.Tiers[1].State, "AGY with all switches on is available")
	require.Equal(t, StatusTierAvailable, page.Tiers[2].State)

	// If DB fails right after AGY visibility is turned off, failedSnapshot never leaks AGY from lastGood.
	domain.SetAntigravitySwitches(domain.AntigravitySwitches{})
	supply.mu.Lock()
	supply.err = errors.New("db down")
	supply.mu.Unlock()
	page, err = svc.Get(context.Background())
	require.NoError(t, err)
	require.Len(t, page.Tiers, 2)
	for _, tier := range page.Tiers {
		require.NotEqual(t, PlatformAntigravity, tier.Platform)
	}
}
