//go:build unit

package service

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type longSessionGuardCacheStub struct {
	taints     map[string]LongSessionTaintRecord
	origins    map[string]int64
	deduped    map[string]bool
	stats24h   map[int64]LongSessionGuardWindowStats
	stats7d    map[int64]LongSessionGuardWindowStats
	failErr    error
	lastMetric string
}

func newLongSessionGuardCacheStub() *longSessionGuardCacheStub {
	return &longSessionGuardCacheStub{
		taints:   make(map[string]LongSessionTaintRecord),
		origins:  make(map[string]int64),
		deduped:  make(map[string]bool),
		stats24h: make(map[int64]LongSessionGuardWindowStats),
		stats7d:  make(map[int64]LongSessionGuardWindowStats),
	}
}

func (s *longSessionGuardCacheStub) key(gid int64, hash string) string {
	return hash + "#" + string(rune('0'+gid))
}

func (s *longSessionGuardCacheStub) GetTaint(_ context.Context, groupID int64, sessionHash string) (*LongSessionTaintRecord, error) {
	if s.failErr != nil {
		return nil, s.failErr
	}
	rec, ok := s.taints[s.key(groupID, sessionHash)]
	if !ok {
		return nil, nil
	}
	cp := rec
	return &cp, nil
}

func (s *longSessionGuardCacheStub) SetTaint(_ context.Context, groupID int64, sessionHash string, rec LongSessionTaintRecord, _ time.Duration) error {
	if s.failErr != nil {
		return s.failErr
	}
	s.taints[s.key(groupID, sessionHash)] = rec
	return nil
}

func (s *longSessionGuardCacheStub) AcquireTaintAlertDedupe(_ context.Context, groupID int64, sessionHash string, _ time.Duration) (bool, error) {
	if s.failErr != nil {
		return false, s.failErr
	}
	k := s.key(groupID, sessionHash)
	if s.deduped[k] {
		return false, nil
	}
	s.deduped[k] = true
	return true, nil
}

func (s *longSessionGuardCacheStub) GetOriginAccountID(_ context.Context, groupID int64, sessionHash string) (int64, error) {
	if s.failErr != nil {
		return 0, s.failErr
	}
	return s.origins[s.key(groupID, sessionHash)], nil
}

func (s *longSessionGuardCacheStub) SetOriginAccountID(_ context.Context, groupID int64, sessionHash string, accountID int64, _ time.Duration) error {
	if s.failErr != nil {
		return s.failErr
	}
	s.origins[s.key(groupID, sessionHash)] = accountID
	return nil
}

func (s *longSessionGuardCacheStub) IncrementStat(_ context.Context, groupID int64, metric string, _ time.Time) error {
	if s.failErr != nil {
		return s.failErr
	}
	s.lastMetric = metric
	add := func(m map[int64]LongSessionGuardWindowStats, gid int64) {
		st := m[gid]
		switch metric {
		case LongSessionStatHotBlocked:
			st.HotBlocked++
		case LongSessionStatTaintBlocked:
			st.TaintBlocked++
		case LongSessionStatDeadOriginBlocked:
			st.DeadOriginBlocked++
		case LongSessionStatSoftOriginHit:
			st.SoftOriginHit++
		}
		m[gid] = st
	}
	add(s.stats24h, 0)
	add(s.stats7d, 0)
	if groupID > 0 {
		add(s.stats24h, groupID)
		add(s.stats7d, groupID)
	}
	return nil
}

func (s *longSessionGuardCacheStub) GetStats(_ context.Context, groupID int64, _ time.Time) (LongSessionGuardWindowStats, LongSessionGuardWindowStats, error) {
	if s.failErr != nil {
		return LongSessionGuardWindowStats{}, LongSessionGuardWindowStats{}, s.failErr
	}
	return s.stats24h[groupID], s.stats7d[groupID], nil
}

type longSessionAccountRepoStub struct {
	mockAccountRepoBasic
	accounts map[int64]*Account
	err      error
}

func (r *longSessionAccountRepoStub) GetByID(_ context.Context, id int64) (*Account, error) {
	if r.err != nil {
		return nil, r.err
	}
	acc, ok := r.accounts[id]
	if !ok {
		return nil, ErrAccountNotFound
	}
	return acc, nil
}

func TestLongSessionGuardService_TaintAndDeduplicatedAlert(t *testing.T) {
	ctx := context.Background()
	cache := newLongSessionGuardCacheStub()
	opsRepo := &alertEventRepoStub{}
	svc := NewLongSessionGuardService(cache, nil, opsRepo)
	gid := int64(5)

	require.Nil(t, svc.CheckTaint(ctx, &gid, "abcdef1234567890"))

	svc.MarkTainted(ctx, &gid, "abcdef1234567890", LongSessionTaintRecord{
		Reason:    LongSessionTaintReasonUpstream403,
		AccountID: 101,
		APIKeyID:  202,
		UserID:    303,
	})
	rec := svc.CheckTaint(ctx, &gid, "abcdef1234567890")
	require.NotNil(t, rec)
	require.Equal(t, LongSessionTaintReasonUpstream403, rec.Reason)
	require.Equal(t, int64(101), rec.AccountID)
	require.Len(t, opsRepo.events, 1)
	require.Equal(t, "long_session_guard", opsRepo.events[0].Dimensions["source"])

	// Second taint on same session within dedupe window must not spam ops_alert_events.
	svc.MarkTainted(ctx, &gid, "abcdef1234567890", LongSessionTaintRecord{
		Reason:    LongSessionTaintReasonCyberRefusal,
		AccountID: 101,
		APIKeyID:  202,
		UserID:    303,
	})
	require.Len(t, opsRepo.events, 1)
}

func TestLongSessionGuardService_ResolveOriginDistinguishesDeadFromRateLimitedOrDisabled(t *testing.T) {
	ctx := context.Background()
	cache := newLongSessionGuardCacheStub()
	future := time.Now().Add(2 * time.Hour)
	repo := &longSessionAccountRepoStub{
		accounts: map[int64]*Account{
			10: {ID: 10, Platform: PlatformAnthropic, Status: StatusError},
			11: {ID: 11, Platform: PlatformAnthropic, Status: StatusActive, RateLimitResetAt: &future},
			12: {ID: 12, Platform: PlatformAnthropic, Status: StatusDisabled},
			13: {ID: 13, Platform: PlatformAnthropic, Status: StatusActive, Schedulable: true},
		},
	}
	svc := NewLongSessionGuardService(cache, repo, nil)
	gid := int64(3)

	// Dead / banned account (StatusError) -> deadOrigin=true.
	svc.RecordOrigin(ctx, &gid, "sess-dead", 10)
	originID, dead := svc.ResolveOrigin(ctx, &gid, "sess-dead")
	require.Equal(t, int64(10), originID)
	require.True(t, dead)

	// Rate-limited active account -> NOT deadOrigin (allows graceful fallback).
	svc.RecordOrigin(ctx, &gid, "sess-rl", 11)
	originID, dead = svc.ResolveOrigin(ctx, &gid, "sess-rl")
	require.Equal(t, int64(11), originID)
	require.False(t, dead)

	// Manually disabled for maintenance -> NOT deadOrigin.
	svc.RecordOrigin(ctx, &gid, "sess-disabled", 12)
	originID, dead = svc.ResolveOrigin(ctx, &gid, "sess-disabled")
	require.Equal(t, int64(12), originID)
	require.False(t, dead)

	// Healthy account -> soft-prefer origin.
	svc.RecordOrigin(ctx, &gid, "sess-healthy", 13)
	originID, dead = svc.ResolveOrigin(ctx, &gid, "sess-healthy")
	require.Equal(t, int64(13), originID)
	require.False(t, dead)

	// Deleted account -> fail open with 0, false.
	svc.RecordOrigin(ctx, &gid, "sess-deleted", 999)
	originID, dead = svc.ResolveOrigin(ctx, &gid, "sess-deleted")
	require.Equal(t, int64(0), originID)
	require.False(t, dead)

	// Redis failure -> fail open.
	cache.failErr = errors.New("redis down")
	require.Nil(t, svc.CheckTaint(ctx, &gid, "sess-dead"))
	originID, dead = svc.ResolveOrigin(ctx, &gid, "sess-dead")
	require.Equal(t, int64(0), originID)
	require.False(t, dead)
}

func TestLongSessionGuardService_ClassifyAnthropicSessionTaint(t *testing.T) {
	ctx := context.Background()
	repo := &longSessionAccountRepoStub{
		accounts: map[int64]*Account{
			1: {ID: 1, Platform: PlatformAnthropic, Type: AccountTypeOAuth, Status: StatusActive},
			2: {ID: 2, Platform: PlatformAnthropic, Type: AccountTypeOAuth, Status: StatusError},
		},
	}
	svc := NewLongSessionGuardService(nil, repo, nil)

	// 403 -> tainted.
	reason, tainted := svc.ClassifyAnthropicSessionTaint(ctx, repo.accounts[1], http.StatusForbidden, []byte(`{"error":{"message":"forbidden"}}`))
	require.True(t, tainted)
	require.Equal(t, LongSessionTaintReasonUpstream403, reason)

	// 400 org disabled -> tainted.
	reason, tainted = svc.ClassifyAnthropicSessionTaint(ctx, repo.accounts[1], http.StatusBadRequest, []byte(`{"error":{"message":"This organization has been disabled."}}`))
	require.True(t, tainted)
	require.Equal(t, LongSessionTaintReasonUpstreamOrgDisabled, reason)

	// Normal 400 -> NOT tainted.
	_, tainted = svc.ClassifyAnthropicSessionTaint(ctx, repo.accounts[1], http.StatusBadRequest, []byte(`{"error":{"message":"invalid_request_error"}}`))
	require.False(t, tainted)

	// First-time OAuth 401 (account stays StatusActive/temp-unsched) -> NOT tainted.
	_, tainted = svc.ClassifyAnthropicSessionTaint(ctx, repo.accounts[1], http.StatusUnauthorized, nil)
	require.False(t, tainted)

	// Escalated OAuth 401 (account now StatusError) -> tainted.
	reason, tainted = svc.ClassifyAnthropicSessionTaint(ctx, repo.accounts[2], http.StatusUnauthorized, nil)
	require.True(t, tainted)
	require.Equal(t, LongSessionTaintReasonUpstream401Error, reason)

	// 429 / 529 / 503 -> NOT tainted.
	_, tainted = svc.ClassifyAnthropicSessionTaint(ctx, repo.accounts[1], http.StatusTooManyRequests, nil)
	require.False(t, tainted)
	_, tainted = svc.ClassifyAnthropicSessionTaint(ctx, repo.accounts[1], 529, nil)
	require.False(t, tainted)
	_, tainted = svc.ClassifyAnthropicSessionTaint(ctx, repo.accounts[1], http.StatusServiceUnavailable, nil)
	require.False(t, tainted)

	// Non-Anthropic account -> NOT tainted.
	_, tainted = svc.ClassifyAnthropicSessionTaint(ctx, &Account{ID: 3, Platform: PlatformOpenAI, Type: AccountTypeOAuth}, http.StatusForbidden, nil)
	require.False(t, tainted)
}

func TestPersistUsageLogWithMeta_TaintsCyberAndBurstRefusal(t *testing.T) {
	ctx := context.Background()
	refusalCache := &refusalGuardCacheStub{dedupeOK: true}
	cfg := &config.Config{}
	cfg.Gateway.RefusalGuard = config.GatewayRefusalGuardConfig{
		Enabled:                true,
		WindowMinutes:          10,
		AlertThreshold:         2,
		BlockFailoverThreshold: 2,
		CooldownThreshold:      5,
		CooldownMinutes:        10,
		AlertDedupeMinutes:     30,
	}
	refusalGuard := NewRefusalGuardService(refusalCache, nil, cfg)
	guardCache := newLongSessionGuardCacheStub()
	longGuard := NewLongSessionGuardService(guardCache, nil, nil)
	repo := &usageLogCreateStub{inserted: true}
	gw := &GatewayService{
		usageLogRepo:     repo,
		refusalGuard:     refusalGuard,
		longSessionGuard: longGuard,
	}
	refusal := "refusal"
	gid := int64(9)

	// 1st refusal with cyber category immediately taints session even before burst threshold.
	gw.persistUsageLogWithMeta(ctx, &UsageLog{APIKeyID: 12, UserID: 3, AccountID: 4, StopReason: &refusal}, nil, refusalGuardPersistMeta{
		EffectiveGroupID:  &gid,
		StickySessionHash: "sess-cyber",
		RefusalCategory:   "cyber",
	})
	rec := longGuard.CheckTaint(ctx, &gid, "sess-cyber")
	require.NotNil(t, rec)
	require.Equal(t, LongSessionTaintReasonCyberRefusal, rec.Reason)

	// 2nd refusal hits refusal burst threshold (2 >= 2) and taints the second session too.
	gw.persistUsageLogWithMeta(ctx, &UsageLog{APIKeyID: 12, UserID: 3, AccountID: 4, StopReason: &refusal}, nil, refusalGuardPersistMeta{
		EffectiveGroupID:  &gid,
		StickySessionHash: "sess-burst",
	})
	rec = longGuard.CheckTaint(ctx, &gid, "sess-burst")
	require.NotNil(t, rec)
	require.Equal(t, LongSessionTaintReasonRefusalBurst, rec.Reason)
}

type softOriginConcurrencyCacheStub struct {
	ConcurrencyCache
}

func (c *softOriginConcurrencyCacheStub) AcquireAccountSlot(context.Context, int64, int, string) (bool, error) {
	return true, nil
}
func (c *softOriginConcurrencyCacheStub) ReleaseAccountSlot(context.Context, int64, string) error {
	return nil
}
func (c *softOriginConcurrencyCacheStub) GetAccountConcurrencyBatch(_ context.Context, ids []int64) (map[int64]int, error) {
	res := make(map[int64]int, len(ids))
	for _, id := range ids {
		res[id] = 0
	}
	return res, nil
}
func (c *softOriginConcurrencyCacheStub) GetAccountWaitingCount(context.Context, int64) (int, error) {
	return 0, nil
}
func (c *softOriginConcurrencyCacheStub) GetAccountsLoadBatch(_ context.Context, accounts []AccountWithConcurrency) (map[int64]*AccountLoadInfo, error) {
	res := make(map[int64]*AccountLoadInfo, len(accounts))
	for _, acc := range accounts {
		res[acc.ID] = &AccountLoadInfo{AccountID: acc.ID, CurrentConcurrency: 0, WaitingCount: 0, LoadRate: 0}
	}
	return res, nil
}

func TestSelectAccountWithLoadAwareness_SoftOriginPrefersHealthyAndFallsBackWhenRateLimited(t *testing.T) {
	ctx := context.Background()
	groupID := int64(7)
	group := &Group{ID: groupID, Platform: PlatformAnthropic, Status: StatusActive, Hydrated: true, DisableLongSessionFailover: true}
	future := time.Now().Add(2 * time.Hour)

	accOrigin := Account{
		ID:            501,
		Name:          "origin",
		Platform:      PlatformAnthropic,
		Type:          AccountTypeOAuth,
		Status:        StatusActive,
		Schedulable:   true,
		Concurrency:   5,
		Priority:      50,
		AccountGroups: []AccountGroup{{GroupID: groupID}},
	}
	accOther := Account{
		ID:            502,
		Name:          "other",
		Platform:      PlatformAnthropic,
		Type:          AccountTypeOAuth,
		Status:        StatusActive,
		Schedulable:   true,
		Concurrency:   5,
		Priority:      1,
		AccountGroups: []AccountGroup{{GroupID: groupID}},
	}

	svc := &GatewayService{
		accountRepo: &lockedSelectionAccountRepoStub{
			accounts: []Account{accOrigin, accOther},
		},
		concurrencyService: NewConcurrencyService(&softOriginConcurrencyCacheStub{}),
		cfg:                &config.Config{},
	}
	svc.cfg.Gateway.Scheduling.LoadBatchEnabled = true

	// Case 1: Origin account is healthy -> even with lower priority (50 vs 1), soft origin selects accOrigin.
	selCtx := svc.withGroupContext(ctx, group)
	selCtx = WithNoStickyRebindPolicy(selCtx, 0)
	selCtx = WithSoftOriginAccount(selCtx, accOrigin.ID)
	res, err := svc.selectAccountWithLoadAwareness(selCtx, &groupID, "next-day-sess", "claude-sonnet-4", nil, "")
	require.NoError(t, err)
	require.NotNil(t, res)
	require.Equal(t, accOrigin.ID, res.Account.ID)
	if res.ReleaseFunc != nil {
		res.ReleaseFunc()
	}

	// Case 2: Origin account is rate-limited -> must NOT return ErrLongSessionBoundAccountUnavailable; falls back to accOther!
	accOriginRL := accOrigin
	accOriginRL.RateLimitResetAt = &future
	svc.accountRepo = &lockedSelectionAccountRepoStub{
		accounts: []Account{accOriginRL, accOther},
	}
	res2, err := svc.selectAccountWithLoadAwareness(selCtx, &groupID, "next-day-sess", "claude-sonnet-4", nil, "")
	require.NoError(t, err)
	require.NotNil(t, res2)
	require.Equal(t, accOther.ID, res2.Account.ID)
	if res2.ReleaseFunc != nil {
		res2.ReleaseFunc()
	}
}

func TestLongSessionGuardKeyIsolatesUsersAndSkipsMissingSessionID(t *testing.T) {
	meta := `{"device_id":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","account_uuid":"acc-1","session_id":"11111111-2222-3333-4444-555555555555"}`
	kUser1 := LongSessionGuardKey(1, meta)
	kUser2 := LongSessionGuardKey(2, meta)
	require.NotEmpty(t, kUser1)
	require.NotEmpty(t, kUser2)
	require.NotEqual(t, kUser1, kUser2, "different authenticated users must never share persistent guard keys")

	// Legacy underscore format with 64-hex device_id also works.
	legacyMeta := `user_0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef_account_acc1_session_11111111-2222-3333-4444-555555555555`
	require.NotEmpty(t, LongSessionGuardKey(1, legacyMeta))

	// Missing metadata or missing session_id must return empty key (never fall back to shared prompt hash).
	require.Empty(t, LongSessionGuardKey(1, ""))
	require.Empty(t, LongSessionGuardKey(0, meta))
	require.Empty(t, LongSessionGuardKey(1, `{"device_id":"only-device"}`))
}

func TestUpstreamObservationCapturesCyberRefusalCategoryWhenAuditDisabled(t *testing.T) {
	// Non-streaming with refusal_audit disabled (maxResponseBytes = -1)
	nonStreamBody := []byte(`{"stop_reason":"refusal","stop_details":{"type":"refusal","category":"cyber"},"content":[{"type":"text","text":"nope"}]}`)
	obs := observeAnthropicNonStreamBodyWithLimit(nonStreamBody, -1)
	res := &ForwardResult{}
	obs.applyTo(res)
	require.NotNil(t, res.StopReason)
	require.Equal(t, "refusal", *res.StopReason)
	require.Equal(t, "cyber", res.RefusalCategory)
	require.Nil(t, res.RefusalResponse, "response body snapshot must stay nil when refusal_audit is disabled")

	// Streaming with refusal_audit disabled (maxResponseBytes = -1)
	streamObs := anthropicUpstreamObservation{maxResponseBytes: -1}
	streamObs.observeStreamData(`{"type":"content_block_delta","delta":{"type":"text_delta","text":"secret text"}}`)
	streamObs.observeStreamData(`{"type":"message_delta","delta":{"stop_reason":"refusal","stop_details":{"type":"refusal","category":"cyber"}}}`)
	streamRes := &ForwardResult{}
	streamObs.applyTo(streamRes)
	require.NotNil(t, streamRes.StopReason)
	require.Equal(t, "refusal", *streamRes.StopReason)
	require.Equal(t, "cyber", streamRes.RefusalCategory)
	require.Nil(t, streamRes.RefusalResponse)
}

func TestSelectAccountWithLoadAwareness_SoftOriginLegacyPathWithoutLoadBatch(t *testing.T) {
	ctx := context.Background()
	groupID := int64(7)
	group := &Group{ID: groupID, Platform: PlatformAnthropic, Status: StatusActive, Hydrated: true, DisableLongSessionFailover: true}

	accOrigin := Account{
		ID:            601,
		Name:          "origin",
		Platform:      PlatformAnthropic,
		Type:          AccountTypeOAuth,
		Status:        StatusActive,
		Schedulable:   true,
		Concurrency:   5,
		Priority:      50,
		AccountGroups: []AccountGroup{{GroupID: groupID}},
	}
	accOther := Account{
		ID:            602,
		Name:          "other",
		Platform:      PlatformAnthropic,
		Type:          AccountTypeOAuth,
		Status:        StatusActive,
		Schedulable:   true,
		Concurrency:   5,
		Priority:      1,
		AccountGroups: []AccountGroup{{GroupID: groupID}},
	}

	repo := &longSessionLegacyAccountRepoStub{
		lockedSelectionAccountRepoStub: lockedSelectionAccountRepoStub{accounts: []Account{accOrigin, accOther}},
		byID:                           map[int64]*Account{accOrigin.ID: &accOrigin, accOther.ID: &accOther},
	}
	svc := &GatewayService{
		accountRepo: repo,
		cfg:         &config.Config{}, // LoadBatchEnabled=false, concurrencyService=nil
	}

	selCtx := svc.withGroupContext(ctx, group)
	selCtx = WithNoStickyRebindPolicy(selCtx, 0)
	selCtx = WithSoftOriginAccount(selCtx, accOrigin.ID)

	res, err := svc.selectAccountWithLoadAwareness(selCtx, &groupID, "legacy-next-day-sess", "claude-sonnet-4", nil, "")
	require.NoError(t, err)
	require.NotNil(t, res)
	require.Equal(t, accOrigin.ID, res.Account.ID)

	// When origin is rate-limited, legacy path falls back to accOther instead of failing closed.
	future := time.Now().Add(2 * time.Hour)
	accOriginRL := accOrigin
	accOriginRL.RateLimitResetAt = &future
	repo.accounts = []Account{accOriginRL, accOther}
	repo.byID[accOrigin.ID] = &accOriginRL

	res2, err := svc.selectAccountWithLoadAwareness(selCtx, &groupID, "legacy-next-day-sess", "claude-sonnet-4", nil, "")
	require.NoError(t, err)
	require.NotNil(t, res2)
	require.Equal(t, accOther.ID, res2.Account.ID)
}

type longSessionLegacyAccountRepoStub struct {
	lockedSelectionAccountRepoStub
	byID map[int64]*Account
}

func (r *longSessionLegacyAccountRepoStub) GetByID(_ context.Context, id int64) (*Account, error) {
	if acc, ok := r.byID[id]; ok {
		return acc, nil
	}
	return nil, ErrAccountNotFound
}

