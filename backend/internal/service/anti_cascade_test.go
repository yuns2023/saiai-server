//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestParsedRequestHasAssistantHistory(t *testing.T) {
	var nilReq *ParsedRequest
	require.False(t, nilReq.HasAssistantHistory())

	singleTurn, err := ParseGatewayRequest([]byte(`{"model":"claude-sonnet-4-20250514","messages":[{"role":"user","content":"hi"}]}`), PlatformAnthropic)
	require.NoError(t, err)
	require.False(t, singleTurn.HasAssistantHistory())

	multiTurn, err := ParseGatewayRequest([]byte(`{"model":"claude-sonnet-4-20250514","messages":[{"role":"user","content":"hi"},{"role":"assistant","content":"hello"},{"role":"user","content":"more"}]}`), PlatformAnthropic)
	require.NoError(t, err)
	require.True(t, multiTurn.HasAssistantHistory())

	caseInsensitive := &ParsedRequest{Messages: []any{"bad", map[string]any{"role": " Assistant "}}}
	require.True(t, caseInsensitive.HasAssistantHistory())
}

func TestValidateDisableLongSessionFailoverPlatform(t *testing.T) {
	require.NoError(t, validateDisableLongSessionFailoverPlatform(false, PlatformAnthropic))
	require.NoError(t, validateDisableLongSessionFailoverPlatform(false, PlatformOpenAI))
	require.NoError(t, validateDisableLongSessionFailoverPlatform(true, PlatformAnthropic))

	err := validateDisableLongSessionFailoverPlatform(true, PlatformOpenAI)
	require.Error(t, err)
	require.Contains(t, err.Error(), "disable_long_session_failover")
}

func TestAuthSnapshotWithoutDisableLongSessionFailoverDefaultsFalse(t *testing.T) {
	var snap APIKeyAuthGroupSnapshot
	require.NoError(t, json.Unmarshal([]byte(`{"id":1,"platform":"anthropic","status":"active"}`), &snap))
	require.False(t, snap.DisableLongSessionFailover)
}

func TestRejectStickyRebind(t *testing.T) {
	released := false
	res := &AccountSelectionResult{
		Account:     &Account{ID: 2},
		Acquired:    true,
		ReleaseFunc: func() { released = true },
	}
	got, err := rejectStickyRebind(res, 1)
	require.Nil(t, got)
	require.ErrorIs(t, err, ErrLongSessionBoundAccountUnavailable)
	require.True(t, released)

	released = false
	res2 := &AccountSelectionResult{
		Account:     &Account{ID: 1},
		Acquired:    true,
		ReleaseFunc: func() { released = true },
	}
	got, err = rejectStickyRebind(res2, 1)
	require.NoError(t, err)
	require.Same(t, res2, got)
	require.False(t, released)
}

type refusalGuardCacheStub struct {
	count        int64
	cooldownSec  int64
	evalErr      error
	recordErr    error
	dedupeOK     bool
	dedupeErr    error
	dedupeCalls  int
	cooldownSets int
	lastCDTTL    time.Duration
}

func (s *refusalGuardCacheStub) RecordRefusal(_ context.Context, _ int64, _ int64, _ time.Duration, _ string) (int64, error) {
	if s.recordErr != nil {
		return 0, s.recordErr
	}
	s.count++
	return s.count, nil
}

func (s *refusalGuardCacheStub) AcquireAlertDedupe(_ context.Context, _ int64, _ time.Duration) (bool, error) {
	s.dedupeCalls++
	if s.dedupeErr != nil {
		return false, s.dedupeErr
	}
	if !s.dedupeOK {
		return false, nil
	}
	s.dedupeOK = false
	return true, nil
}

func (s *refusalGuardCacheStub) SetCooldown(_ context.Context, _ int64, ttl time.Duration) error {
	s.cooldownSets++
	s.lastCDTTL = ttl
	return nil
}

func (s *refusalGuardCacheStub) Evaluate(_ context.Context, _ int64, _ int64, _ time.Duration) (int64, int64, error) {
	if s.evalErr != nil {
		return 0, 0, s.evalErr
	}
	return s.count, s.cooldownSec, nil
}

type alertEventRepoStub struct {
	OpsRepository
	events []*OpsAlertEvent
}

func (s *alertEventRepoStub) CreateAlertEvent(_ context.Context, event *OpsAlertEvent) (*OpsAlertEvent, error) {
	s.events = append(s.events, event)
	return event, nil
}

func TestRefusalGuardServiceLifecycleAndFailOpen(t *testing.T) {
	cache := &refusalGuardCacheStub{dedupeOK: true}
	opsRepo := &alertEventRepoStub{}
	cfg := &config.Config{}
	cfg.Gateway.RefusalGuard = config.GatewayRefusalGuardConfig{
		Enabled:                true,
		WindowMinutes:          10,
		AlertThreshold:         3,
		BlockFailoverThreshold: 3,
		CooldownThreshold:      5,
		CooldownMinutes:        10,
		AlertDedupeMinutes:     30,
	}
	svc := NewRefusalGuardService(cache, opsRepo, cfg)
	ctx := context.Background()

	// Below thresholds: no alert, no block, no cooldown.
	svc.RecordRefusal(ctx, 7, 11, 22, "claude-sonnet-4", "req-1")
	svc.RecordRefusal(ctx, 7, 11, 22, "claude-sonnet-4", "req-2")
	require.Empty(t, opsRepo.events)
	require.Equal(t, 0, cache.cooldownSets)
	dec := svc.Evaluate(ctx, 7)
	require.False(t, dec.Blocked)
	require.False(t, dec.BlockFailover)
	require.Equal(t, int64(2), dec.Count)

	// Hit alert + block failover threshold (3): alert emitted once.
	svc.RecordRefusal(ctx, 7, 11, 22, "claude-sonnet-4", "req-3")
	require.Len(t, opsRepo.events, 1)
	require.Equal(t, "warning", opsRepo.events[0].Severity)
	require.Equal(t, int64(0), opsRepo.events[0].RuleID)
	dec = svc.Evaluate(ctx, 7)
	require.False(t, dec.Blocked)
	require.True(t, dec.BlockFailover)

	// Hit 4: deduped alert, still no cooldown.
	svc.RecordRefusal(ctx, 7, 11, 22, "claude-sonnet-4", "req-4")
	require.Len(t, opsRepo.events, 1)
	require.Equal(t, 0, cache.cooldownSets)

	// Hit 5: cooldown activated.
	svc.RecordRefusal(ctx, 7, 11, 22, "claude-sonnet-4", "req-5")
	require.Equal(t, 1, cache.cooldownSets)
	require.Equal(t, 10*time.Minute, cache.lastCDTTL)

	// During cooldown: blocked with Retry-After.
	cache.cooldownSec = 120
	dec = svc.Evaluate(ctx, 7)
	require.True(t, dec.Blocked)
	require.True(t, dec.BlockFailover)
	require.Equal(t, int64(120), dec.RetryAfterSeconds)

	// Redis failure must fail open.
	cache.evalErr = errors.New("redis down")
	dec = svc.Evaluate(ctx, 7)
	require.False(t, dec.Blocked)
	require.False(t, dec.BlockFailover)
}

type usageLogCreateStub struct {
	UsageLogRepository
	inserted bool
	err      error
}

func (s *usageLogCreateStub) Create(_ context.Context, log *UsageLog) (bool, error) {
	if s.err != nil {
		return false, s.err
	}
	if s.inserted {
		log.ID = 99
	}
	return s.inserted, nil
}

func TestPersistUsageLogRecordsRefusalGuardOnlyWhenInserted(t *testing.T) {
	cache := &refusalGuardCacheStub{dedupeOK: true}
	cfg := &config.Config{}
	cfg.Gateway.RefusalGuard = config.GatewayRefusalGuardConfig{
		Enabled:                true,
		WindowMinutes:          10,
		AlertThreshold:         5,
		BlockFailoverThreshold: 5,
		CooldownThreshold:      15,
		CooldownMinutes:        10,
		AlertDedupeMinutes:     30,
	}
	refusal := "refusal"
	guard := NewRefusalGuardService(cache, nil, cfg)
	repo := &usageLogCreateStub{inserted: false}
	gw := &GatewayService{usageLogRepo: repo, refusalGuard: guard}

	// Duplicate insert (inserted=false) must not increment refusal counter.
	gw.persistUsageLogWithMeta(context.Background(), &UsageLog{APIKeyID: 12, UserID: 3, AccountID: 4, StopReason: &refusal}, nil, refusalGuardPersistMeta{})
	require.Equal(t, int64(0), cache.count)

	// Newly inserted row increments counter even when refusalAudit is nil.
	repo.inserted = true
	gw.persistUsageLogWithMeta(context.Background(), &UsageLog{APIKeyID: 12, UserID: 3, AccountID: 4, StopReason: &refusal}, nil, refusalGuardPersistMeta{})
	require.Equal(t, int64(1), cache.count)
}

func TestCarpoolPauseOverlapExactAndRetention(t *testing.T) {
	windows := []CarpoolPauseWindow{
		{Start: 500, End: 400},
		{Start: 200, End: 350},
		{Start: 100, End: 220},
		{Start: 300, End: 320},
		{Start: 500, End: 600},
	}
	// Merged: [100,350] (250s) and [500,600] (100s). Total overlap with [100,600] = 350s.
	require.Equal(t, int64(350), CarpoolPauseOverlapSeconds(100, 600, windows))
	require.Equal(t, int64(100), CarpoolPauseOverlapSeconds(150, 250, windows))
	require.Equal(t, int64(0), CarpoolPauseOverlapSeconds(360, 490, windows))
	require.Equal(t, int64(0), CarpoolPauseOverlapSeconds(200, 200, windows))

	// Merge drops intervals older than 30 days and caps to 16 newest windows.
	now := int64(40 * 24 * 3600)
	var many []CarpoolPauseWindow
	many = append(many, CarpoolPauseWindow{Start: 10, End: 100}) // expired (>30d old)
	for i := 0; i < 20; i++ {
		start := now - int64(25*24*3600) + int64(i*3600)
		many = append(many, CarpoolPauseWindow{Start: start, End: start + 1800})
	}
	merged := MergeCarpoolPauseWindow(many, now-600, now, now)
	require.Len(t, merged, maxCarpoolPauseWindows)
	require.Equal(t, now, merged[len(merged)-1].End)
	require.Greater(t, merged[0].Start, int64(100))
}

type carpoolPauseRepoStub struct {
	*carpoolMaintenanceAccountRepoStub
	recorded []CarpoolPauseWindow
}

func (s *carpoolPauseRepoStub) RecordCarpoolPauseWindow(_ context.Context, _ int64, startUnix, endUnix int64) error {
	s.recorded = append(s.recorded, CarpoolPauseWindow{Start: startUnix, End: endUnix})
	return nil
}

type carpoolPolicyCaptureCacheStub struct {
	*carpoolMaintenanceCacheStub
	policies []CarpoolAdmissionPolicy
}

func (s *carpoolPolicyCaptureCacheStub) ResetCarpoolAdmissionCycle(_ context.Context, id int64, limit int, policy CarpoolAdmissionPolicy, due string) (int, error) {
	s.policies = append(s.policies, policy)
	return s.carpoolMaintenanceCacheStub.ResetCarpoolAdmissionCycle(context.Background(), id, limit, policy, due)
}

func TestMaintainCarpoolSlotsSkipsEvictionDuringRateLimitAndPassesPauseWindows(t *testing.T) {
	base := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	limitedAt := base.Add(-48 * time.Hour)
	resetAt := base.Add(24 * time.Hour)

	acc := newAutoCarpoolAccount(1, 10)
	acc.Extra[CarpoolNextMaintenanceKey] = base.Format(time.RFC3339)
	acc.RateLimitedAt = &limitedAt
	acc.RateLimitResetAt = &resetAt

	repo := &carpoolPauseRepoStub{carpoolMaintenanceAccountRepoStub: &carpoolMaintenanceAccountRepoStub{accounts: map[int64]*Account{1: acc}}}
	cache := &carpoolPolicyCaptureCacheStub{carpoolMaintenanceCacheStub: &carpoolMaintenanceCacheStub{}}
	svc := NewCarpoolMaintenanceService(repo, cache, nil)

	// While actively rate-limited: do not evict, record elapsed pause slice, advance due time.
	stats, err := svc.runOnce(context.Background(), base)
	require.NoError(t, err)
	require.Empty(t, cache.calls)
	require.Equal(t, 1, stats.AlreadyProcessed)
	require.Len(t, repo.recorded, 1)
	require.Equal(t, CarpoolPauseWindow{Start: limitedAt.Unix(), End: base.Unix()}, repo.recorded[0])
	require.Equal(t, base.Add(24*time.Hour).Format(time.RFC3339), acc.GetCarpoolNextMaintenance())

	// After rate limit ends: next due pass forwards the merged pause window.
	after := base.Add(24 * time.Hour)
	stats, err = svc.runOnce(context.Background(), after)
	require.NoError(t, err)
	require.Len(t, cache.calls, 1)
	require.Len(t, cache.policies, 1)
	require.Contains(t, cache.policies[0].PauseWindows, CarpoolPauseWindow{Start: limitedAt.Unix(), End: resetAt.Unix()})
	_ = stats

	// NormalizeCarpoolMaintenance preserves server-owned pause windows and drops submitted ones.
	acc.Extra[CarpoolPauseWindowsKey] = []CarpoolPauseWindow{{Start: limitedAt.Unix(), End: resetAt.Unix()}}
	prev := cloneCarpoolMaintenanceAccount(acc)
	acc.Extra[CarpoolPauseWindowsKey] = []CarpoolPauseWindow{{Start: 1, End: 999999}}
	NormalizeCarpoolMaintenance(acc, &prev, after)
	require.Equal(t, []CarpoolPauseWindow{{Start: limitedAt.Unix(), End: resetAt.Unix()}}, acc.GetCarpoolPauseWindows())
}

func TestMaintainCarpoolSlotsNoRepeatedPauseWindowWrites(t *testing.T) {
	base := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)

	t.Run("active rate limit before due writes zero times across repeated ticks", func(t *testing.T) {
		limitedAt := base.Add(-2 * time.Hour)
		resetAt := base.Add(6 * time.Hour)
		acc := newAutoCarpoolAccount(1, 10)
		acc.Extra[CarpoolNextMaintenanceKey] = base.Add(2 * time.Hour).Format(time.RFC3339)
		acc.RateLimitedAt = &limitedAt
		acc.RateLimitResetAt = &resetAt
		repo := &carpoolPauseRepoStub{carpoolMaintenanceAccountRepoStub: &carpoolMaintenanceAccountRepoStub{accounts: map[int64]*Account{1: acc}}}
		cache := &carpoolPolicyCaptureCacheStub{carpoolMaintenanceCacheStub: &carpoolMaintenanceCacheStub{}}
		svc := NewCarpoolMaintenanceService(repo, cache, nil)

		for i := 0; i < 3; i++ {
			stats, err := svc.runOnce(context.Background(), base.Add(time.Duration(i)*time.Minute))
			require.NoError(t, err)
			require.Equal(t, 1, stats.AlreadyProcessed)
		}
		require.Empty(t, repo.recorded)
		require.Empty(t, cache.calls)
	})

	t.Run("ended rate limit already recorded writes zero times after first persistence", func(t *testing.T) {
		limitedAt := base.Add(-10 * time.Hour)
		resetAt := base.Add(-2 * time.Hour)
		acc := newAutoCarpoolAccount(1, 10)
		acc.Extra[CarpoolNextMaintenanceKey] = base.Add(2 * time.Hour).Format(time.RFC3339)
		acc.RateLimitedAt = &limitedAt
		acc.RateLimitResetAt = &resetAt
		repo := &carpoolPauseRepoStub{carpoolMaintenanceAccountRepoStub: &carpoolMaintenanceAccountRepoStub{accounts: map[int64]*Account{1: acc}}}
		cache := &carpoolPolicyCaptureCacheStub{carpoolMaintenanceCacheStub: &carpoolMaintenanceCacheStub{}}
		svc := NewCarpoolMaintenanceService(repo, cache, nil)

		// First tick records the ended window once.
		_, err := svc.runOnce(context.Background(), base)
		require.NoError(t, err)
		require.Len(t, repo.recorded, 1)

		// Simulate that the DB now holds the merged window; subsequent ticks must not write.
		acc.Extra[CarpoolPauseWindowsKey] = []CarpoolPauseWindow{{Start: limitedAt.Unix(), End: resetAt.Unix()}}
		for i := 1; i <= 3; i++ {
			_, err = svc.runOnce(context.Background(), base.Add(time.Duration(i)*time.Minute))
			require.NoError(t, err)
		}
		require.Len(t, repo.recorded, 1)
	})
}

type lockedSelectionCacheStub struct {
	GatewayCache
	stickyAccountID int64
	deleteCalls     int
}

func (c *lockedSelectionCacheStub) GetSessionAccountID(_ context.Context, _ int64, _ string) (int64, error) {
	return c.stickyAccountID, nil
}

func (c *lockedSelectionCacheStub) SetSessionAccountID(_ context.Context, _ int64, _ string, accountID int64, _ time.Duration) error {
	c.stickyAccountID = accountID
	return nil
}

func (c *lockedSelectionCacheStub) DeleteSessionAccountID(_ context.Context, _ int64, _ string) error {
	c.deleteCalls++
	c.stickyAccountID = 0
	return nil
}

type lockedSelectionAccountRepoStub struct {
	AccountRepository
	accounts []Account
}

func (r *lockedSelectionAccountRepoStub) ListByGroup(_ context.Context, _ int64) ([]Account, error) {
	return r.accounts, nil
}

func (r *lockedSelectionAccountRepoStub) ListSchedulableByGroupIDAndPlatform(_ context.Context, _ int64, _ string) ([]Account, error) {
	return r.accounts, nil
}

func (r *lockedSelectionAccountRepoStub) ListSchedulableByGroupIDAndPlatforms(_ context.Context, _ int64, _ []string) ([]Account, error) {
	return r.accounts, nil
}

func (r *lockedSelectionAccountRepoStub) ListSchedulableByPlatform(_ context.Context, _ string) ([]Account, error) {
	return r.accounts, nil
}

func (r *lockedSelectionAccountRepoStub) ListSchedulableByPlatforms(_ context.Context, _ []string) ([]Account, error) {
	return r.accounts, nil
}

type lockedSelectionSessionCacheStub struct {
	SessionLimitCache
	registerCalls map[int64]int
}

func (c *lockedSelectionSessionCacheStub) RegisterSession(_ context.Context, accountID int64, _ string, _ int, _ time.Duration) (bool, error) {
	if c.registerCalls == nil {
		c.registerCalls = make(map[int64]int)
	}
	c.registerCalls[accountID]++
	return true, nil
}

func TestLockedAccountSelectionPreservesStickyAndNeverTouchesOtherAccounts(t *testing.T) {
	future := time.Now().Add(time.Hour)
	groupID := int64(42)
	group := &Group{ID: groupID, Platform: PlatformAnthropic, Status: StatusActive, Hydrated: true, DisableLongSessionFailover: true}
	accA := Account{
		ID:               101,
		Platform:         PlatformAnthropic,
		Type:             AccountTypeOAuth,
		Status:           StatusActive,
		Schedulable:      true,
		Concurrency:      5,
		RateLimitResetAt: &future, // temporarily rate-limited
	}
	accB := Account{
		ID:          102,
		Platform:    PlatformAnthropic,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 5,
		Extra:       map[string]any{"max_sessions": 2},
	}

	gwCache := &lockedSelectionCacheStub{stickyAccountID: accA.ID}
	sessCache := &lockedSelectionSessionCacheStub{}
	repo := &lockedSelectionAccountRepoStub{accounts: []Account{accA, accB}}
	cfg := &config.Config{}
	cfg.Gateway.Scheduling.LoadBatchEnabled = true

	gw := &GatewayService{
		accountRepo:       repo,
		cache:             gwCache,
		sessionLimitCache: sessCache,
		cfg:               cfg,
	}

	// Test both load-batch enabled (with concurrencyService nil => falls back to locked no-load-batch path)
	// and direct locked selection path with clearRejectedSticky.
	ctx := WithNoStickyRebind(context.Background(), accA.ID)
	ctx = gw.withGroupContext(ctx, group)
	ctx = WithPrefetchedStickySession(ctx, accA.ID, groupID, false)

	// (a)+(b)+(c): First and second attempts return ErrLongSessionBoundAccountUnavailable,
	// sticky binding A is preserved in Redis, and account B's RegisterSession is never called.
	for i := 0; i < 2; i++ {
		res, err := gw.SelectAccountWithLoadAwareness(ctx, &groupID, "sess-locked", "claude-sonnet-4-20250514", nil, `{"session_id":"s1"}`)
		require.Nil(t, res)
		require.ErrorIs(t, err, ErrLongSessionBoundAccountUnavailable)
	}
	require.Equal(t, accA.ID, gwCache.stickyAccountID)
	require.Equal(t, 0, gwCache.deleteCalls)
	require.Equal(t, 0, sessCache.registerCalls[accB.ID])

	// Also verify clearRejectedSticky is a no-op under WithNoStickyRebind.
	gw.clearRejectedSticky(ctx, &groupID, "sess-locked", false)
	require.Equal(t, accA.ID, gwCache.stickyAccountID)
	require.Equal(t, 0, gwCache.deleteCalls)

	// With LoadBatchEnabled + concurrencyService present: B still must never be touched.
	cs := &ConcurrencyService{}
	gwWithCS := &GatewayService{
		accountRepo:        repo,
		cache:              gwCache,
		sessionLimitCache:  sessCache,
		concurrencyService: cs,
		cfg:                cfg,
	}
	res, err := gwWithCS.SelectAccountWithLoadAwareness(ctx, &groupID, "sess-locked", "claude-sonnet-4-20250514", nil, `{"session_id":"s1"}`)
	require.Nil(t, res)
	require.ErrorIs(t, err, ErrLongSessionBoundAccountUnavailable)
	require.Equal(t, accA.ID, gwCache.stickyAccountID)
	require.Equal(t, 0, gwCache.deleteCalls)
	require.Equal(t, 0, sessCache.registerCalls[accB.ID])
}

type ownershipLockedCacheStub struct {
	lockedSelectionCacheStub
	owner      string
	claimCalls int
}

func (c *ownershipLockedCacheStub) GetStickyOwnership(_ context.Context, _ int64, _ string) (string, error) {
	return c.owner, nil
}

func (c *ownershipLockedCacheStub) ClaimStickyOwnership(_ context.Context, _ int64, _ string, _, _ string, _ int64, _ time.Duration) (bool, error) {
	c.claimCalls++
	return true, nil
}

func (c *ownershipLockedCacheStub) ConfirmStickyOwnership(_ context.Context, _ int64, _ string, _ string, _ int64, _ time.Duration) (bool, error) {
	return true, nil
}

func (c *ownershipLockedCacheStub) RenewStickyOwnership(_ context.Context, _ int64, _ string, _ string, _ time.Duration) (bool, error) {
	return true, nil
}

func TestNoStickyRebindPolicyLocksToLiveOwnershipEvenWhenInitialBoundIsZero(t *testing.T) {
	future := time.Now().Add(time.Hour)
	groupID := int64(55)
	group := &Group{ID: groupID, Platform: PlatformAnthropic, Status: StatusActive, Hydrated: true, DisableLongSessionFailover: true}
	accA := Account{
		ID:               201,
		Platform:         PlatformAnthropic,
		Type:             AccountTypeOAuth,
		Status:           StatusActive,
		Schedulable:      true,
		Concurrency:      5,
		RateLimitResetAt: &future, // owner is currently unavailable
	}
	accB := Account{
		ID:          202,
		Platform:    PlatformAnthropic,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 5,
		Extra:       map[string]any{"max_sessions": 2},
	}

	cache := &ownershipLockedCacheStub{
		lockedSelectionCacheStub: lockedSelectionCacheStub{stickyAccountID: 0},
		owner:                    "201:live-token",
	}
	sessCache := &lockedSelectionSessionCacheStub{}
	repo := &lockedSelectionAccountRepoStub{accounts: []Account{accA, accB}}
	cfg := &config.Config{}
	cfg.Gateway.Scheduling.LoadBatchEnabled = true
	gw := &GatewayService{
		accountRepo:       repo,
		cache:             cache,
		sessionLimitCache: sessCache,
		cfg:               cfg,
	}

	ctx := SetClaudeCodeClient(context.Background(), true)
	ctx = gw.withGroupContext(ctx, group)
	ctx = WithNoStickyRebindPolicy(ctx, 0)

	res, err := gw.SelectAccountWithLoadAwareness(ctx, &groupID, "sess-live-owner", "claude-sonnet-4-20250514", nil, `{"session_id":"s-live"}`)
	require.Nil(t, res)
	require.ErrorIs(t, err, ErrLongSessionBoundAccountUnavailable)
	require.Equal(t, 0, cache.claimCalls)
	require.Equal(t, "201:live-token", cache.owner)
	require.Equal(t, 0, sessCache.registerCalls[accB.ID])
}

func TestSelectLockedAccountWithoutLoadBatchChecksGroupMembership(t *testing.T) {
	groupID := int64(77)
	otherGroupID := int64(88)
	acc := Account{
		ID:            301,
		Platform:      PlatformAnthropic,
		Type:          AccountTypeOAuth,
		Status:        StatusActive,
		Schedulable:   true,
		Concurrency:   5,
		AccountGroups: []AccountGroup{{AccountID: 301, GroupID: otherGroupID}}, // removed from group 77
	}
	sessCache := &lockedSelectionSessionCacheStub{}
	repo := &lockedSelectionAccountRepoStub{accounts: []Account{acc}}
	gw := &GatewayService{
		accountRepo:       repo,
		sessionLimitCache: sessCache,
		cfg:               &config.Config{},
	}

	res, err := gw.selectLockedAccountWithoutLoadBatch(
		context.Background(),
		&groupID,
		"sess-removed",
		"claude-sonnet-4-20250514",
		nil,
		PlatformAnthropic,
		false,
		acc.ID,
		false,
		func(*Account) string { return "sess-removed" },
		&config.GatewaySchedulingConfig{},
	)
	require.Nil(t, res)
	require.ErrorIs(t, err, ErrLongSessionBoundAccountUnavailable)
	require.Equal(t, 0, sessCache.registerCalls[acc.ID])
}
