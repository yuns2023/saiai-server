//go:build unit

package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type stubOpenAISessionLimitCache struct {
	mu sync.Mutex

	activeCounts map[int64]int
	hasSession   map[int64]bool
	retryAfter   map[int64]time.Duration
	registerRes  map[int64]bool
	registerErr  error
	touchErr     error
	countErr     error
	retryErr     error

	registerCalls []openAISessionCall
	touchCalls    []openAISessionCall
	removeCalls   []openAISessionCall
	countCalls    [][]int64
	retryCalls    [][]int64
	lastMaxSess   map[int64]int
}

type openAISessionCall struct {
	accountID   int64
	sessionHash string
	maxSessions int
	idleTimeout time.Duration
}

func (c *stubOpenAISessionLimitCache) RegisterSession(_ context.Context, accountID int64, sessionUUID string, maxSessions int, idleTimeout time.Duration) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.registerCalls = append(c.registerCalls, openAISessionCall{
		accountID: accountID, sessionHash: sessionUUID, maxSessions: maxSessions, idleTimeout: idleTimeout,
	})
	if c.registerErr != nil {
		return true, c.registerErr
	}
	if allowed, ok := c.registerRes[accountID]; ok {
		return allowed, nil
	}
	return true, nil
}

func (c *stubOpenAISessionLimitCache) RefreshSession(_ context.Context, _ int64, _ string, _ time.Duration) error {
	return nil
}

func (c *stubOpenAISessionLimitCache) TouchSession(_ context.Context, accountID int64, sessionUUID string, idleTimeout time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.touchCalls = append(c.touchCalls, openAISessionCall{
		accountID: accountID, sessionHash: sessionUUID, idleTimeout: idleTimeout,
	})
	return c.touchErr
}

func (c *stubOpenAISessionLimitCache) GetActiveSessionCount(_ context.Context, accountID int64) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.activeCounts[accountID], nil
}

func (c *stubOpenAISessionLimitCache) GetActiveSessionCountBatch(_ context.Context, accountIDs []int64, _ map[int64]time.Duration) (map[int64]int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	copied := append([]int64(nil), accountIDs...)
	c.countCalls = append(c.countCalls, copied)
	if c.countErr != nil {
		return nil, c.countErr
	}
	out := make(map[int64]int, len(accountIDs))
	for _, id := range accountIDs {
		if v, ok := c.activeCounts[id]; ok {
			out[id] = v
		}
	}
	return out, nil
}

func (c *stubOpenAISessionLimitCache) GetAccountSessionStatusBatch(_ context.Context, accountIDs []int64, _ map[int64]time.Duration, _ string) (map[int64]SessionAccountStatus, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	copied := append([]int64(nil), accountIDs...)
	c.countCalls = append(c.countCalls, copied)
	if c.countErr != nil {
		return nil, c.countErr
	}
	out := make(map[int64]SessionAccountStatus, len(accountIDs))
	for _, id := range accountIDs {
		count, hasCount := c.activeCounts[id]
		hasSess := c.hasSession != nil && c.hasSession[id]
		if hasCount || hasSess {
			out[id] = SessionAccountStatus{Count: count, HasSession: hasSess}
		}
	}
	return out, nil
}

func (c *stubOpenAISessionLimitCache) RemoveSession(_ context.Context, accountID int64, sessionUUID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.removeCalls = append(c.removeCalls, openAISessionCall{accountID: accountID, sessionHash: sessionUUID})
	return nil
}

func (c *stubOpenAISessionLimitCache) GetOldestSessionRetryAfterBatch(_ context.Context, accountIDs []int64, _ map[int64]time.Duration, maxSessions map[int64]int) (map[int64]time.Duration, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	copied := append([]int64(nil), accountIDs...)
	c.retryCalls = append(c.retryCalls, copied)
	c.lastMaxSess = maxSessions
	if c.retryErr != nil {
		return nil, c.retryErr
	}
	out := make(map[int64]time.Duration, len(accountIDs))
	for _, id := range accountIDs {
		if v, ok := c.retryAfter[id]; ok {
			out[id] = v
		}
	}
	return out, nil
}

func (c *stubOpenAISessionLimitCache) IsSessionActive(_ context.Context, _ int64, _ string) (bool, error) {
	return false, nil
}

func (c *stubOpenAISessionLimitCache) GetWindowCost(_ context.Context, _ int64) (float64, bool, error) {
	return 0, false, nil
}

func (c *stubOpenAISessionLimitCache) SetWindowCost(_ context.Context, _ int64, _ float64) error {
	return nil
}

func (c *stubOpenAISessionLimitCache) GetWindowCostBatch(_ context.Context, _ []int64) (map[int64]float64, error) {
	return nil, nil
}

type sessionLimitConcurrencyCache struct {
	stubConcurrencyCache
	acquireOK   map[int64]bool
	loadRates   map[int64]int
	acquireCnt  map[int64]int
	releaseCnt  map[int64]int
	mu          sync.Mutex
}

func (c *sessionLimitConcurrencyCache) AcquireAccountSlot(_ context.Context, accountID int64, _ int, _ string) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.acquireCnt == nil {
		c.acquireCnt = make(map[int64]int)
	}
	c.acquireCnt[accountID]++
	if ok, exists := c.acquireOK[accountID]; exists {
		return ok, nil
	}
	return true, nil
}

func (c *sessionLimitConcurrencyCache) ReleaseAccountSlot(_ context.Context, accountID int64, _ string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.releaseCnt == nil {
		c.releaseCnt = make(map[int64]int)
	}
	c.releaseCnt[accountID]++
	return nil
}

func (c *sessionLimitConcurrencyCache) GetAccountConcurrencyBatch(_ context.Context, _ []int64) (map[int64]int, error) {
	return map[int64]int{}, nil
}

func (c *sessionLimitConcurrencyCache) GetAccountsLoadBatch(_ context.Context, accounts []AccountWithConcurrency) (map[int64]*AccountLoadInfo, error) {
	out := make(map[int64]*AccountLoadInfo, len(accounts))
	for _, acc := range accounts {
		rate := 0
		if c.loadRates != nil {
			rate = c.loadRates[acc.ID]
		}
		out[acc.ID] = &AccountLoadInfo{AccountID: acc.ID, LoadRate: rate}
	}
	return out, nil
}

func makeOpenAIOAuthAccount(id int64, priority int, maxSessions int, idleMin int) Account {
	extra := map[string]any{}
	if maxSessions > 0 {
		extra["max_sessions"] = maxSessions
	}
	if idleMin > 0 {
		extra["session_idle_timeout_minutes"] = idleMin
	}
	return Account{
		ID:          id,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 5,
		Priority:    priority,
		Extra:       extra,
	}
}

func TestAccountSessionLimitHelpers(t *testing.T) {
	openaiOAuth := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Extra: map[string]any{}}
	require.True(t, openaiOAuth.SupportsSessionLimit())
	require.Equal(t, 15, openaiOAuth.GetSessionIdleTimeoutMinutes())
	require.Equal(t, 0, openaiOAuth.GetMaxSessions())

	openaiOAuth.Extra["max_sessions"] = -3
	require.Equal(t, 0, openaiOAuth.GetMaxSessions())
	openaiOAuth.Extra["max_sessions"] = 10
	openaiOAuth.Extra["session_idle_timeout_minutes"] = 20
	require.Equal(t, 10, openaiOAuth.GetMaxSessions())
	require.Equal(t, 20, openaiOAuth.GetSessionIdleTimeoutMinutes())

	anthropicOAuth := &Account{Platform: PlatformAnthropic, Type: AccountTypeOAuth, Extra: map[string]any{}}
	require.True(t, anthropicOAuth.SupportsSessionLimit())
	require.Equal(t, 5, anthropicOAuth.GetSessionIdleTimeoutMinutes())

	openaiAPIKey := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Extra: map[string]any{"max_sessions": 5}}
	require.False(t, openaiAPIKey.SupportsSessionLimit())
}

func TestValidateSessionLimitExtra(t *testing.T) {
	require.NoError(t, ValidateSessionLimitExtra(nil))
	require.NoError(t, ValidateSessionLimitExtra(map[string]any{}))
	require.NoError(t, ValidateSessionLimitExtra(map[string]any{"max_sessions": 0, "session_idle_timeout_minutes": 15}))
	require.NoError(t, ValidateSessionLimitExtra(map[string]any{"max_sessions": float64(10), "session_idle_timeout_minutes": float64(1440)}))
	require.NoError(t, ValidateSessionLimitExtra(map[string]any{"max_sessions": nil, "session_idle_timeout_minutes": nil}))

	require.ErrorIs(t, ValidateSessionLimitExtra(map[string]any{"max_sessions": -1}), ErrInvalidMaxSessions)
	require.ErrorIs(t, ValidateSessionLimitExtra(map[string]any{"max_sessions": 1.5}), ErrInvalidMaxSessions)
	require.ErrorIs(t, ValidateSessionLimitExtra(map[string]any{"max_sessions": "10"}), ErrInvalidMaxSessions)

	require.ErrorIs(t, ValidateSessionLimitExtra(map[string]any{"session_idle_timeout_minutes": 0}), ErrInvalidSessionIdleTimeoutMinutes)
	require.ErrorIs(t, ValidateSessionLimitExtra(map[string]any{"session_idle_timeout_minutes": 1441}), ErrInvalidSessionIdleTimeoutMinutes)
	require.ErrorIs(t, ValidateSessionLimitExtra(map[string]any{"session_idle_timeout_minutes": 5.5}), ErrInvalidSessionIdleTimeoutMinutes)
	require.ErrorIs(t, ValidateSessionLimitExtra(map[string]any{"session_idle_timeout_minutes": "15"}), ErrInvalidSessionIdleTimeoutMinutes)
}

func TestOpenAICodexDeviceHash(t *testing.T) {
	sum := sha256.Sum256([]byte("install-uuid-123"))
	want := hex.EncodeToString(sum[:])

	// Header takes precedence over body.
	got := OpenAICodexDeviceHash("  install-uuid-123  ", []byte(`{"client_metadata":{"x-codex-installation-id":"other"}}`))
	require.NotNil(t, got)
	require.Equal(t, want, *got)

	// Falls back to body client_metadata.x-codex-installation-id.
	gotBody := OpenAICodexDeviceHash("   ", []byte(`{"client_metadata":{"x-codex-installation-id":"  install-uuid-123 "}}`))
	require.NotNil(t, gotBody)
	require.Equal(t, want, *gotBody)

	// Empty or non-string returns nil.
	require.Nil(t, OpenAICodexDeviceHash("", nil))
	require.Nil(t, OpenAICodexDeviceHash(" ", []byte(`{"client_metadata":{"x-codex-installation-id":123}}`)))
	require.Nil(t, OpenAICodexDeviceHash("", []byte(`{"client_metadata":{}}`)))
}

func TestOpenAISessionLimit_SchedulerPrefersLowerSessionRatioAndSkipsFull(t *testing.T) {
	ctx := context.Background()
	groupID := int64(20001)
	accHighRatio := makeOpenAIOAuthAccount(1, 0, 10, 15) // 9/10 = 0.9
	accLowRatio := makeOpenAIOAuthAccount(2, 0, 10, 15)  // 2/10 = 0.2
	accFull := makeOpenAIOAuthAccount(3, 0, 5, 15)       // 5/5 = full

	limitCache := &stubOpenAISessionLimitCache{
		activeCounts: map[int64]int{1: 9, 2: 2, 3: 5},
	}
	cc := &sessionLimitConcurrencyCache{loadRates: map[int64]int{1: 20, 2: 20, 3: 0}}
	svc := &OpenAIGatewayService{
		accountRepo:        stubOpenAIAccountRepo{accounts: []Account{accHighRatio, accLowRatio, accFull}},
		cache:              &stubGatewayCache{},
		cfg:                &config.Config{},
		concurrencyService: NewConcurrencyService(cc),
		sessionLimitCache:  limitCache,
	}

	// Repeated runs must always choose accLowRatio (ratio 0.2 < 0.9) and never accFull.
	for i := 0; i < 10; i++ {
		selection, decision, err := svc.SelectAccountWithScheduler(ctx, &groupID, "", fmt.Sprintf("new-sess-ratio-%d", i), "gpt-5", nil, OpenAIUpstreamTransportAny)
		require.NoError(t, err)
		require.NotNil(t, selection)
		require.Equal(t, int64(2), selection.Account.ID)
		require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
	}
}

func TestOpenAISessionLimit_FullHighPriorityFallsThroughToLowerPriority(t *testing.T) {
	ctx := context.Background()
	groupID := int64(20002)
	tier1 := makeOpenAIOAuthAccount(11, 0, 2, 15)
	tier2 := makeOpenAIOAuthAccount(12, 10, 2, 15)

	limitCache := &stubOpenAISessionLimitCache{
		activeCounts: map[int64]int{11: 2, 12: 0},
	}
	svc := &OpenAIGatewayService{
		accountRepo:        stubOpenAIAccountRepo{accounts: []Account{tier1, tier2}},
		cache:              &stubGatewayCache{},
		cfg:                &config.Config{},
		concurrencyService: NewConcurrencyService(&sessionLimitConcurrencyCache{}),
		sessionLimitCache:  limitCache,
	}

	selection, _, err := svc.SelectAccountWithScheduler(ctx, &groupID, "", "overflow-sess", "gpt-5", nil, OpenAIUpstreamTransportAny)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.Equal(t, int64(12), selection.Account.ID)
}

func TestOpenAISessionLimit_AllFullReturnsErrorWithEarliestRetryAfter(t *testing.T) {
	ctx := context.Background()
	groupID := int64(20003)
	acc1 := makeOpenAIOAuthAccount(21, 0, 2, 15)
	acc2 := makeOpenAIOAuthAccount(22, 1, 2, 15)

	limitCache := &stubOpenAISessionLimitCache{
		activeCounts: map[int64]int{21: 2, 22: 2},
		retryAfter:   map[int64]time.Duration{21: 90 * time.Second, 22: 25 * time.Second},
	}
	svc := &OpenAIGatewayService{
		accountRepo:        stubOpenAIAccountRepo{accounts: []Account{acc1, acc2}},
		cache:              &stubGatewayCache{},
		cfg:                &config.Config{},
		concurrencyService: NewConcurrencyService(&sessionLimitConcurrencyCache{}),
		sessionLimitCache:  limitCache,
	}

	selection, _, err := svc.SelectAccountWithScheduler(ctx, &groupID, "", "blocked-sess", "gpt-5", nil, OpenAIUpstreamTransportAny)
	require.Nil(t, selection)
	var limitErr *OpenAISessionLimitError
	require.ErrorAs(t, err, &limitErr)
	require.False(t, limitErr.MixedQuotaGuard)
	require.Equal(t, 25*time.Second, limitErr.RetryAfter)
}

func TestOpenAISessionLimit_MixedQuotaGuardAndSessionLimit(t *testing.T) {
	ctx := context.Background()
	groupID := int64(20004)
	resetAt := time.Now().Add(40 * time.Second)
	accQuota := makeOpenAIOAuthAccount(31, 0, 5, 15)
	accQuota.Extra["codex_5h_used_percent"] = 95.0
	accQuota.Extra["codex_5h_reset_at"] = resetAt.Format(time.RFC3339)

	accSessionFull := makeOpenAIOAuthAccount(32, 0, 2, 15)

	limitCache := &stubOpenAISessionLimitCache{
		activeCounts: map[int64]int{31: 0, 32: 2},
		retryAfter:   map[int64]time.Duration{32: 120 * time.Second},
	}
	svc := &OpenAIGatewayService{
		accountRepo:        stubOpenAIAccountRepo{accounts: []Account{accQuota, accSessionFull}},
		cache:              &stubGatewayCache{},
		cfg:                &config.Config{},
		concurrencyService: NewConcurrencyService(&sessionLimitConcurrencyCache{}),
		sessionLimitCache:  limitCache,
	}

	selection, _, err := svc.SelectAccountWithScheduler(ctx, &groupID, "", "mixed-blocked-sess", "gpt-5", nil, OpenAIUpstreamTransportAny)
	require.Nil(t, selection)
	var limitErr *OpenAISessionLimitError
	require.ErrorAs(t, err, &limitErr)
	require.True(t, limitErr.MixedQuotaGuard)
	require.Greater(t, limitErr.RetryAfter, time.Duration(0))
	require.LessOrEqual(t, limitErr.RetryAfter, 45*time.Second)
}

func TestOpenAISessionLimit_StickyHitOnFullAccountAllowedAndTouched(t *testing.T) {
	ctx := context.Background()
	groupID := int64(20005)
	stickyAcc := makeOpenAIOAuthAccount(41, 0, 2, 15)

	limitCache := &stubOpenAISessionLimitCache{
		activeCounts: map[int64]int{41: 2}, // already full!
		registerRes:  map[int64]bool{41: false},
	}
	gwCache := &stubGatewayCache{sessionBindings: map[string]int64{"openai:existing-sess": 41}}
	svc := &OpenAIGatewayService{
		accountRepo:        stubOpenAIAccountRepo{accounts: []Account{stickyAcc}},
		cache:              gwCache,
		cfg:                &config.Config{},
		concurrencyService: NewConcurrencyService(&sessionLimitConcurrencyCache{}),
		sessionLimitCache:  limitCache,
	}

	selection, decision, err := svc.SelectAccountWithScheduler(ctx, &groupID, "", "existing-sess", "gpt-5", nil, OpenAIUpstreamTransportAny)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.Equal(t, int64(41), selection.Account.ID)
	require.True(t, decision.StickySessionHit)
	require.Empty(t, limitCache.registerCalls, "sticky hit must never call RegisterSession")
	require.Len(t, limitCache.touchCalls, 1)
	require.Equal(t, "existing-sess", limitCache.touchCalls[0].sessionHash)
	require.Equal(t, 15*time.Minute, limitCache.touchCalls[0].idleTimeout)
}

func TestOpenAISessionLimit_RaceDenialReleasesConcurrencySlotAndFallsBack(t *testing.T) {
	ctx := context.Background()
	groupID := int64(20006)
	acc1 := makeOpenAIOAuthAccount(51, 0, 2, 15)
	acc2 := makeOpenAIOAuthAccount(52, 0, 2, 15)

	// Both appear to have 1/2 free on batch read, but acc1 loses the atomic RegisterSession race.
	limitCache := &stubOpenAISessionLimitCache{
		activeCounts: map[int64]int{51: 1, 52: 1},
		registerRes:  map[int64]bool{51: false, 52: true},
	}
	cc := &sessionLimitConcurrencyCache{}
	svc := &OpenAIGatewayService{
		accountRepo:        stubOpenAIAccountRepo{accounts: []Account{acc1, acc2}},
		cache:              &stubGatewayCache{},
		cfg:                &config.Config{},
		concurrencyService: NewConcurrencyService(cc),
		sessionLimitCache:  limitCache,
	}

	selection, _, err := svc.SelectAccountWithScheduler(ctx, &groupID, "", "race-sess", "gpt-5", nil, OpenAIUpstreamTransportAny)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.Equal(t, int64(52), selection.Account.ID)
	// If acc1 was tried first and rejected, its concurrency slot must have been released.
	if cc.acquireCnt[51] > 0 {
		require.Equal(t, cc.acquireCnt[51], cc.releaseCnt[51], "race-rejected account slot must be released")
	}
}

func TestOpenAISessionLimit_WaitPlanRequiresPostAcquireCheck(t *testing.T) {
	ctx := context.Background()
	groupID := int64(20007)
	accBusy := makeOpenAIOAuthAccount(61, 0, 5, 15)
	accFull := makeOpenAIOAuthAccount(62, 0, 2, 15)

	limitCache := &stubOpenAISessionLimitCache{
		activeCounts: map[int64]int{61: 1, 62: 2},
	}
	cc := &sessionLimitConcurrencyCache{
		acquireOK: map[int64]bool{61: false, 62: true},
		loadRates: map[int64]int{61: 100, 62: 0},
	}
	svc := &OpenAIGatewayService{
		accountRepo:        stubOpenAIAccountRepo{accounts: []Account{accBusy, accFull}},
		cache:              &stubGatewayCache{},
		cfg:                &config.Config{},
		concurrencyService: NewConcurrencyService(cc),
		sessionLimitCache:  limitCache,
	}

	selection, _, err := svc.SelectAccountWithScheduler(ctx, &groupID, "", "wait-sess", "gpt-5", nil, OpenAIUpstreamTransportAny)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.Equal(t, int64(61), selection.Account.ID)
	require.NotNil(t, selection.WaitPlan)
	require.True(t, selection.SessionLimitCheckRequired)
	require.Equal(t, "wait-sess", selection.SessionLimitSessionHash)
}

func TestOpenAISessionLimit_EmptySessionHashAndAPIKeyBypass(t *testing.T) {
	ctx := context.Background()
	groupID := int64(20008)
	accFull := makeOpenAIOAuthAccount(71, 0, 1, 15)
	limitCache := &stubOpenAISessionLimitCache{
		activeCounts: map[int64]int{71: 1},
		registerRes:  map[int64]bool{71: false},
	}
	svc := &OpenAIGatewayService{
		accountRepo:        stubOpenAIAccountRepo{accounts: []Account{accFull}},
		cache:              &stubGatewayCache{},
		cfg:                &config.Config{},
		concurrencyService: NewConcurrencyService(&sessionLimitConcurrencyCache{}),
		sessionLimitCache:  limitCache,
	}

	selection, _, err := svc.SelectAccountWithScheduler(ctx, &groupID, "", "", "gpt-5", nil, OpenAIUpstreamTransportAny)
	require.NoError(t, err)
	require.Equal(t, int64(71), selection.Account.ID)

	// API Key account ignores max_sessions.
	apiKeyAcc := Account{
		ID: 72, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Status: StatusActive, Schedulable: true, Concurrency: 5,
		Extra: map[string]any{"max_sessions": 1},
	}
	limitCache.activeCounts[72] = 5
	limitCache.registerRes[72] = false
	svc.accountRepo = stubOpenAIAccountRepo{accounts: []Account{apiKeyAcc}}

	selection, _, err = svc.SelectAccountWithScheduler(ctx, &groupID, "", "apikey-sess", "gpt-5", nil, OpenAIUpstreamTransportAny)
	require.NoError(t, err)
	require.Equal(t, int64(72), selection.Account.ID)
}

func TestOpenAISessionTouchThrottle(t *testing.T) {
	now := time.Now()
	throttle := newOpenAISessionTouchThrottle(30 * time.Second)
	throttle.nowFn = func() time.Time { return now }

	require.True(t, throttle.allow(1, "s1"))
	require.False(t, throttle.allow(1, "s1"))
	require.True(t, throttle.allow(1, "s2"))
	require.True(t, throttle.allow(2, "s1"))

	now = now.Add(31 * time.Second)
	require.True(t, throttle.allow(1, "s1"))
}

func TestOpenAISessionLimit_FailOpenOnCacheError(t *testing.T) {
	ctx := context.Background()
	acc := makeOpenAIOAuthAccount(81, 0, 1, 15)
	limitCache := &stubOpenAISessionLimitCache{
		registerErr: errors.New("redis down"),
		countErr:    errors.New("redis down"),
	}
	svc := &OpenAIGatewayService{sessionLimitCache: limitCache}
	require.True(t, svc.CheckAndRegisterOpenAISession(ctx, &acc, "sess-1"))
	require.Nil(t, svc.getOpenAISessionStatusBatch(ctx, []*Account{&acc}, "sess-1"))
}

type groupCapacityOpenAIAccountRepo struct {
	AccountRepository
	accounts []Account
}

func (r groupCapacityOpenAIAccountRepo) ListSchedulableByGroupID(_ context.Context, _ int64) ([]Account, error) {
	return r.accounts, nil
}

func TestGroupCapacityService_IncludesOpenAIOAuthSessions(t *testing.T) {
	ctx := context.Background()
	groupID := int64(900)
	acc := makeOpenAIOAuthAccount(91, 0, 10, 15)
	limitCache := &stubOpenAISessionLimitCache{activeCounts: map[int64]int{91: 4}}
	svc := NewGroupCapacityService(
		groupCapacityOpenAIAccountRepo{accounts: []Account{acc}},
		nil,
		NewConcurrencyService(&sessionLimitConcurrencyCache{}),
		limitCache,
		nil,
	)
	summary, err := svc.getGroupCapacity(ctx, groupID)
	require.NoError(t, err)
	require.Equal(t, 10, summary.SessionsMax)
	require.Equal(t, 4, summary.SessionsUsed)
}

func TestOpenAISessionLimit_AllQuotaGuardedKeepsLegacyError(t *testing.T) {
	ctx := context.Background()
	groupID := int64(20009)
	resetAt := time.Now().Add(90 * time.Second)
	acc := makeOpenAIOAuthAccount(95, 0, 5, 15)
	acc.Extra["codex_5h_used_percent"] = 95.0
	acc.Extra["codex_5h_reset_at"] = resetAt.Format(time.RFC3339)

	limitCache := &stubOpenAISessionLimitCache{activeCounts: map[int64]int{95: 0}}
	svc := &OpenAIGatewayService{
		accountRepo:        stubOpenAIAccountRepo{accounts: []Account{acc}},
		cache:              &stubGatewayCache{},
		cfg:                &config.Config{},
		concurrencyService: NewConcurrencyService(&sessionLimitConcurrencyCache{}),
		sessionLimitCache:  limitCache,
	}

	selection, _, err := svc.SelectAccountWithScheduler(ctx, &groupID, "", "quota-only-sess", "gpt-5", nil, OpenAIUpstreamTransportAny)
	require.Nil(t, selection)
	var quotaErr *OpenAINewSessionQuotaGuardError
	require.ErrorAs(t, err, &quotaErr)
	var limitErr *OpenAISessionLimitError
	require.False(t, errors.As(err, &limitErr))
}

func TestOpenAISessionLimit_SelectAccountWithLoadAwarenessFallback(t *testing.T) {
	ctx := context.Background()
	groupID := int64(20010)
	accFull := makeOpenAIOAuthAccount(101, 0, 1, 15)
	accFree := makeOpenAIOAuthAccount(102, 0, 5, 15)

	limitCache := &stubOpenAISessionLimitCache{
		activeCounts: map[int64]int{101: 1, 102: 0},
		retryAfter:   map[int64]time.Duration{101: 30 * time.Second},
	}
	cc := &sessionLimitConcurrencyCache{}
	svc := &OpenAIGatewayService{
		accountRepo:        stubOpenAIAccountRepo{accounts: []Account{accFull, accFree}},
		cache:              &stubGatewayCache{},
		cfg:                &config.Config{Gateway: config.GatewayConfig{Scheduling: config.GatewaySchedulingConfig{LoadBatchEnabled: true}}},
		concurrencyService: NewConcurrencyService(cc),
		sessionLimitCache:  limitCache,
	}

	selection, err := svc.SelectAccountWithLoadAwareness(ctx, &groupID, "la-sess", "gpt-5", nil)
	require.NoError(t, err)
	require.Equal(t, int64(102), selection.Account.ID)

	// When only full account remains, SelectAccountWithLoadAwareness returns OpenAISessionLimitError.
	svc.accountRepo = stubOpenAIAccountRepo{accounts: []Account{accFull}}
	selection, err = svc.SelectAccountWithLoadAwareness(ctx, &groupID, "la-sess-full", "gpt-5", nil)
	require.Nil(t, selection)
	var limitErr *OpenAISessionLimitError
	require.ErrorAs(t, err, &limitErr)
	require.Equal(t, 30*time.Second, limitErr.RetryAfter)

	// Non-batch path releases slot and returns OpenAISessionLimitError on RegisterSession denial.
	limitCache.registerRes = map[int64]bool{101: false}
	svc.cfg.Gateway.Scheduling.LoadBatchEnabled = false
	selection, err = svc.SelectAccountWithLoadAwareness(ctx, &groupID, "nonbatch-sess", "gpt-5", nil)
	require.Nil(t, selection)
	require.ErrorAs(t, err, &limitErr)
	require.Equal(t, cc.acquireCnt[101], cc.releaseCnt[101])
}

func TestOpenAIRecordUsage_PropagatesDeviceHash(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	billingRepo := &openAIRecordUsageBillingRepoStub{}
	userRepo := &openAIRecordUsageUserRepoStub{}
	svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(usageRepo, billingRepo, userRepo, nil, nil)
	svc.cfg.RunMode = config.RunModeSimple

	hash := OpenAICodexDeviceHash("install-abc-123", nil)
	require.NotNil(t, hash)

	account := &Account{ID: 7, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive}
	user := &User{ID: 9}
	apiKey := &APIKey{ID: 11, UserID: 9}

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		DeviceHash: hash,
		Result: &OpenAIForwardResult{
			RequestID: "resp_1",
			Model:     "gpt-5",
			Usage:     OpenAIUsage{InputTokens: 100, OutputTokens: 20},
		},
		APIKey:  apiKey,
		User:    user,
		Account: account,
	})
	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.NotNil(t, usageRepo.lastLog.DeviceHash)
	require.Equal(t, *hash, *usageRepo.lastLog.DeviceHash)

	// Nil DeviceHash stays SQL NULL (nil pointer).
	err = svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		DeviceHash: nil,
		Result: &OpenAIForwardResult{
			RequestID: "resp_2",
			Model:     "gpt-5",
			Usage:     OpenAIUsage{InputTokens: 100, OutputTokens: 20},
		},
		APIKey:  apiKey,
		User:    user,
		Account: account,
	})
	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.Nil(t, usageRepo.lastLog.DeviceHash)
}

func TestOpenAIAdmittedSessionHash_ContextPinning(t *testing.T) {
	gin.SetMode(gin.TestMode)
	require.Equal(t, "", OpenAIAdmittedSessionHash(nil))
	SetOpenAIAdmittedSessionHash(nil, "ignored")

	c, _ := gin.CreateTestContext(nil)
	require.Equal(t, "", OpenAIAdmittedSessionHash(c))
	SetOpenAIAdmittedSessionHash(c, "  ws-fallback-session-hash  ")
	require.Equal(t, "ws-fallback-session-hash", OpenAIAdmittedSessionHash(c))
}

func TestOpenAISessionLimit_ExpiredStickyStillInZSetIsAdmitted(t *testing.T) {
	ctx := context.Background()
	groupID := int64(20011)
	acc := makeOpenAIOAuthAccount(111, 0, 1, 120) // idleTimeout > 60m sticky TTL

	// Sticky binding has already expired (empty gwCache), but session is still in Redis ZSET.
	limitCache := &stubOpenAISessionLimitCache{
		activeCounts: map[int64]int{111: 1},
		hasSession:   map[int64]bool{111: true},
		registerRes:  map[int64]bool{111: true},
	}
	svc := &OpenAIGatewayService{
		accountRepo:        stubOpenAIAccountRepo{accounts: []Account{acc}},
		cache:              &stubGatewayCache{},
		cfg:                &config.Config{},
		concurrencyService: NewConcurrencyService(&sessionLimitConcurrencyCache{}),
		sessionLimitCache:  limitCache,
	}

	selection, decision, err := svc.SelectAccountWithScheduler(ctx, &groupID, "", "returning-after-61m", "gpt-5", nil, OpenAIUpstreamTransportAny)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.Equal(t, int64(111), selection.Account.ID)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
	require.Len(t, limitCache.registerCalls, 1)
}

func TestOpenAISessionLimit_NonBatchDelaysStickyAndTriesNextCandidate(t *testing.T) {
	ctx := context.Background()
	groupID := int64(20012)
	accA := makeOpenAIOAuthAccount(121, 0, 1, 15)
	accB := makeOpenAIOAuthAccount(122, 1, 5, 15)

	// accA looks free in batch status (0/1) so it is picked first by priority,
	// then loses RegisterSession race. accB must be selected and ONLY accB bound as sticky.
	limitCache := &stubOpenAISessionLimitCache{
		activeCounts: map[int64]int{121: 0, 122: 0},
		registerRes:  map[int64]bool{121: false, 122: true},
	}
	gwCache := &stubGatewayCache{sessionBindings: map[string]int64{}}
	cc := &sessionLimitConcurrencyCache{}
	svc := &OpenAIGatewayService{
		accountRepo:        stubOpenAIAccountRepo{accounts: []Account{accA, accB}},
		cache:              gwCache,
		cfg:                &config.Config{Gateway: config.GatewayConfig{Scheduling: config.GatewaySchedulingConfig{LoadBatchEnabled: false}}},
		concurrencyService: NewConcurrencyService(cc),
		sessionLimitCache:  limitCache,
	}

	selection, err := svc.SelectAccountWithLoadAwareness(ctx, &groupID, "nb-race-sess", "gpt-5", nil)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.Equal(t, int64(122), selection.Account.ID)
	require.Equal(t, cc.acquireCnt[121], cc.releaseCnt[121], "race-rejected slot on accA must be released")
	require.Equal(t, int64(122), gwCache.sessionBindings["openai:nb-race-sess"], "sticky must bind accB, never rejected accA")
}

type countingOpenAISnapshotCache struct {
	openAISnapshotCacheStub
	mu           sync.Mutex
	getAccountBy map[int64]int
}

func (c *countingOpenAISnapshotCache) GetAccount(ctx context.Context, accountID int64) (*Account, error) {
	c.mu.Lock()
	if c.getAccountBy == nil {
		c.getAccountBy = make(map[int64]int)
	}
	c.getAccountBy[accountID]++
	c.mu.Unlock()
	return c.openAISnapshotCacheStub.GetAccount(ctx, accountID)
}

func TestOpenAISessionLimit_HotPathSkipsFullPoolQuotaGuardScan(t *testing.T) {
	ctx := context.Background()
	groupID := int64(20013)
	tier1 := makeOpenAIOAuthAccount(131, 0, 10, 15)
	tier2 := makeOpenAIOAuthAccount(132, 10, 10, 15)
	tier3 := makeOpenAIOAuthAccount(133, 20, 10, 15)

	snap := &countingOpenAISnapshotCache{
		openAISnapshotCacheStub: openAISnapshotCacheStub{
			snapshotAccounts: []*Account{&tier1, &tier2, &tier3},
			accountsByID:     map[int64]*Account{131: &tier1, 132: &tier2, 133: &tier3},
		},
	}
	svc := &OpenAIGatewayService{
		accountRepo:        stubOpenAIAccountRepo{accounts: []Account{tier1, tier2, tier3}},
		cache:              &stubGatewayCache{},
		cfg:                &config.Config{},
		schedulerSnapshot:  &SchedulerSnapshotService{cache: snap},
		concurrencyService: NewConcurrencyService(&sessionLimitConcurrencyCache{}),
		sessionLimitCache:  &stubOpenAISessionLimitCache{},
	}

	selection, _, err := svc.SelectAccountWithScheduler(ctx, &groupID, "", "hotpath-sess", "gpt-5", nil, OpenAIUpstreamTransportAny)
	require.NoError(t, err)
	require.Equal(t, int64(131), selection.Account.ID)
	require.Equal(t, 0, snap.getAccountBy[132], "lower-priority tier 2 must not be fetched on tier 1 hit")
	require.Equal(t, 0, snap.getAccountBy[133], "lower-priority tier 3 must not be fetched on tier 1 hit")
}

func TestOpenAISessionLimit_NewlyRegisteredFlagAndMaxSessionsPassed(t *testing.T) {
	ctx := context.Background()
	groupID := int64(20014)
	acc := makeOpenAIOAuthAccount(141, 0, 2, 15)

	// New session (status present, HasSession=false) sets SessionLimitNewlyRegistered=true.
	limitCache := &stubOpenAISessionLimitCache{
		activeCounts: map[int64]int{141: 0},
		hasSession:   map[int64]bool{141: false},
		registerRes:  map[int64]bool{141: true},
		retryAfter:   map[int64]time.Duration{141: 42 * time.Second},
	}
	svc := &OpenAIGatewayService{
		accountRepo:        stubOpenAIAccountRepo{accounts: []Account{acc}},
		cache:              &stubGatewayCache{},
		cfg:                &config.Config{},
		concurrencyService: NewConcurrencyService(&sessionLimitConcurrencyCache{}),
		sessionLimitCache:  limitCache,
	}
	selection, _, err := svc.SelectAccountWithScheduler(ctx, &groupID, "", "brand-new-sess", "gpt-5", nil, OpenAIUpstreamTransportAny)
	require.NoError(t, err)
	require.True(t, selection.SessionLimitNewlyRegistered)
	require.Equal(t, "brand-new-sess", selection.SessionLimitSessionHash)

	// Returning session already in ZSET sets SessionLimitNewlyRegistered=false.
	limitCache.activeCounts[141] = 2
	limitCache.hasSession[141] = true
	selection, _, err = svc.SelectAccountWithScheduler(ctx, &groupID, "", "returning-sess", "gpt-5", nil, OpenAIUpstreamTransportAny)
	require.NoError(t, err)
	require.False(t, selection.SessionLimitNewlyRegistered)

	// When status read fails (unknown prior state), do NOT mark newly registered.
	limitCache.countErr = errors.New("redis blip")
	selection, _, err = svc.SelectAccountWithScheduler(ctx, &groupID, "", "unknown-state-sess", "gpt-5", nil, OpenAIUpstreamTransportAny)
	require.NoError(t, err)
	require.False(t, selection.SessionLimitNewlyRegistered)

	// GetOpenAISessionLimitRetryAfter forwards maxSessions map for count>max rank calculation.
	d := svc.GetOpenAISessionLimitRetryAfter(ctx, []*Account{&acc})
	require.Equal(t, 42*time.Second, d)
	require.Equal(t, 2, limitCache.lastMaxSess[141])
}

func TestOpenAISessionLimit_NonBatchLinearScanNoDuplicateResolve(t *testing.T) {
	ctx := context.Background()
	groupID := int64(20015)
	acc1 := makeOpenAIOAuthAccount(151, 0, 1, 15)
	acc2 := makeOpenAIOAuthAccount(152, 0, 1, 15)
	acc3 := makeOpenAIOAuthAccount(153, 0, 5, 15)

	snap := &countingOpenAISnapshotCache{
		openAISnapshotCacheStub: openAISnapshotCacheStub{
			snapshotAccounts: []*Account{&acc1, &acc2, &acc3},
			accountsByID:     map[int64]*Account{151: &acc1, 152: &acc2, 153: &acc3},
		},
	}
	limitCache := &stubOpenAISessionLimitCache{
		activeCounts: map[int64]int{151: 0, 152: 0, 153: 0},
		registerRes:  map[int64]bool{151: false, 152: false, 153: true},
	}
	svc := &OpenAIGatewayService{
		accountRepo:        stubOpenAIAccountRepo{accounts: []Account{acc1, acc2, acc3}},
		cache:              &stubGatewayCache{sessionBindings: map[string]int64{}},
		cfg:                &config.Config{Gateway: config.GatewayConfig{Scheduling: config.GatewaySchedulingConfig{LoadBatchEnabled: false}}},
		schedulerSnapshot:  &SchedulerSnapshotService{cache: snap},
		concurrencyService: NewConcurrencyService(&sessionLimitConcurrencyCache{}),
		sessionLimitCache:  limitCache,
	}

	selection, err := svc.SelectAccountWithLoadAwareness(ctx, &groupID, "linear-sess", "gpt-5", nil)
	require.NoError(t, err)
	require.Equal(t, int64(153), selection.Account.ID)
	require.LessOrEqual(t, snap.getAccountBy[151], 1)
	require.LessOrEqual(t, snap.getAccountBy[152], 1)
	require.LessOrEqual(t, snap.getAccountBy[153], 1)
}
