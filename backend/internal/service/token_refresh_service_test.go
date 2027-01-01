//go:build unit

package service

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

type tokenRefreshAccountRepo struct {
	mockAccountRepoBasic
	updateCalls    int
	setErrorCalls  int
	setTempCalls   int
	clearTempCalls int
	lastAccount    *Account
	lastErrorMsg   string
	updateErr      error
	// wholeRowUpdates counts Update calls; refresh must never use it.
	wholeRowUpdates int
}

func (r *tokenRefreshAccountRepo) Update(ctx context.Context, account *Account) error {
	r.wholeRowUpdates++
	return nil
}

// UpdateCredentials is the refresh write path; updateCalls/lastAccount keep
// their meaning for the existing tests.
func (r *tokenRefreshAccountRepo) UpdateCredentials(ctx context.Context, id int64, credentials map[string]any) error {
	r.updateCalls++
	r.lastAccount = &Account{ID: id, Credentials: credentials}
	if r.updateErr != nil {
		return r.updateErr
	}
	// Persist like the database: only the credentials column changes.
	if stored, ok := r.accountsByID[id]; ok {
		row := *stored
		row.Credentials = credentials
		r.accountsByID[id] = &row
	}
	return nil
}

func (r *tokenRefreshAccountRepo) SetError(ctx context.Context, id int64, errorMsg string) error {
	r.setErrorCalls++
	r.lastErrorMsg = errorMsg
	return nil
}

func (r *tokenRefreshAccountRepo) SetTempUnschedulable(ctx context.Context, id int64, until time.Time, reason string) error {
	r.setTempCalls++
	return nil
}

func (r *tokenRefreshAccountRepo) ClearTempUnschedulable(ctx context.Context, id int64) error {
	r.clearTempCalls++
	return nil
}

type tokenCacheInvalidatorStub struct {
	calls int
	err   error
}

func (s *tokenCacheInvalidatorStub) InvalidateToken(ctx context.Context, account *Account) error {
	s.calls++
	return s.err
}

type tempUnschedCacheStub struct {
	deleteCalls int
}

func (s *tempUnschedCacheStub) SetTempUnsched(ctx context.Context, accountID int64, state *TempUnschedState) error {
	return nil
}

func (s *tempUnschedCacheStub) GetTempUnsched(ctx context.Context, accountID int64) (*TempUnschedState, error) {
	return nil, nil
}

func (s *tempUnschedCacheStub) DeleteTempUnsched(ctx context.Context, accountID int64) error {
	s.deleteCalls++
	return nil
}

type tokenRefresherStub struct {
	credentials  map[string]any
	err          error
	refreshCalls int
}

func (r *tokenRefresherStub) CanRefresh(account *Account) bool {
	return true
}

func (r *tokenRefresherStub) NeedsRefresh(account *Account, refreshWindowDuration time.Duration) bool {
	return true
}

func (r *tokenRefresherStub) Refresh(ctx context.Context, account *Account) (map[string]any, error) {
	r.refreshCalls++
	if r.err != nil {
		return nil, r.err
	}
	return r.credentials, nil
}

func (r *tokenRefresherStub) CacheKey(account *Account) string {
	return "test:stub:" + account.Platform
}

func TestTokenRefreshService_RefreshWithRetry_InvalidatesCache(t *testing.T) {
	repo := &tokenRefreshAccountRepo{}
	invalidator := &tokenCacheInvalidatorStub{}
	cfg := &config.Config{
		TokenRefresh: config.TokenRefreshConfig{
			MaxRetries:          1,
			RetryBackoffSeconds: 0,
		},
	}
	service := NewTokenRefreshService(repo, nil, nil, invalidator, nil, cfg, nil)
	account := &Account{
		ID:       5,
		Platform: PlatformGemini,
		Type:     AccountTypeOAuth,
	}
	refresher := &tokenRefresherStub{
		credentials: map[string]any{
			"access_token": "new-token",
		},
	}

	err := service.refreshWithRetry(context.Background(), account, refresher, refresher, time.Hour)
	require.NoError(t, err)
	require.Equal(t, 1, repo.updateCalls)
	require.Equal(t, 1, invalidator.calls)
	require.Equal(t, "new-token", account.GetCredential("access_token"))
}

func TestTokenRefreshService_RefreshWithRetry_InvalidatorErrorIgnored(t *testing.T) {
	repo := &tokenRefreshAccountRepo{}
	invalidator := &tokenCacheInvalidatorStub{err: errors.New("invalidate failed")}
	cfg := &config.Config{
		TokenRefresh: config.TokenRefreshConfig{
			MaxRetries:          1,
			RetryBackoffSeconds: 0,
		},
	}
	service := NewTokenRefreshService(repo, nil, nil, invalidator, nil, cfg, nil)
	account := &Account{
		ID:       6,
		Platform: PlatformGemini,
		Type:     AccountTypeOAuth,
	}
	refresher := &tokenRefresherStub{
		credentials: map[string]any{
			"access_token": "token",
		},
	}

	err := service.refreshWithRetry(context.Background(), account, refresher, refresher, time.Hour)
	require.NoError(t, err)
	require.Equal(t, 1, repo.updateCalls)
	require.Equal(t, 1, invalidator.calls)
}

func TestTokenRefreshService_RefreshWithRetry_NilInvalidator(t *testing.T) {
	repo := &tokenRefreshAccountRepo{}
	cfg := &config.Config{
		TokenRefresh: config.TokenRefreshConfig{
			MaxRetries:          1,
			RetryBackoffSeconds: 0,
		},
	}
	service := NewTokenRefreshService(repo, nil, nil, nil, nil, cfg, nil)
	account := &Account{
		ID:       7,
		Platform: PlatformGemini,
		Type:     AccountTypeOAuth,
	}
	refresher := &tokenRefresherStub{
		credentials: map[string]any{
			"access_token": "token",
		},
	}

	err := service.refreshWithRetry(context.Background(), account, refresher, refresher, time.Hour)
	require.NoError(t, err)
	require.Equal(t, 1, repo.updateCalls)
}

// TestTokenRefreshService_RefreshWithRetry_Antigravity 测试 Antigravity 平台的缓存失效
func TestTokenRefreshService_RefreshWithRetry_NonOAuthAccount(t *testing.T) {
	repo := &tokenRefreshAccountRepo{}
	invalidator := &tokenCacheInvalidatorStub{}
	cfg := &config.Config{
		TokenRefresh: config.TokenRefreshConfig{
			MaxRetries:          1,
			RetryBackoffSeconds: 0,
		},
	}
	service := NewTokenRefreshService(repo, nil, nil, invalidator, nil, cfg, nil)
	account := &Account{
		ID:       9,
		Platform: PlatformGemini,
		Type:     AccountTypeAPIKey, // 非 OAuth
	}
	refresher := &tokenRefresherStub{
		credentials: map[string]any{
			"access_token": "token",
		},
	}

	err := service.refreshWithRetry(context.Background(), account, refresher, refresher, time.Hour)
	require.NoError(t, err)
	require.Equal(t, 1, repo.updateCalls)
	require.Equal(t, 0, invalidator.calls) // 非 OAuth 不触发缓存失效
}

// TestTokenRefreshService_RefreshWithRetry_OtherPlatformOAuth 测试所有 OAuth 平台都触发缓存失效
func TestTokenRefreshService_RefreshWithRetry_OtherPlatformOAuth(t *testing.T) {
	repo := &tokenRefreshAccountRepo{}
	invalidator := &tokenCacheInvalidatorStub{}
	cfg := &config.Config{
		TokenRefresh: config.TokenRefreshConfig{
			MaxRetries:          1,
			RetryBackoffSeconds: 0,
		},
	}
	service := NewTokenRefreshService(repo, nil, nil, invalidator, nil, cfg, nil)
	account := &Account{
		ID:       10,
		Platform: PlatformOpenAI, // OpenAI OAuth 账户
		Type:     AccountTypeOAuth,
	}
	refresher := &tokenRefresherStub{
		credentials: map[string]any{
			"access_token": "token",
		},
	}

	err := service.refreshWithRetry(context.Background(), account, refresher, refresher, time.Hour)
	require.NoError(t, err)
	require.Equal(t, 1, repo.updateCalls)
	require.Equal(t, 1, invalidator.calls) // 所有 OAuth 账户刷新后触发缓存失效
}

// TestTokenRefreshService_RefreshWithRetry_UpdateFailed 测试更新失败的情况
func TestTokenRefreshService_RefreshWithRetry_UpdateFailed(t *testing.T) {
	repo := &tokenRefreshAccountRepo{updateErr: errors.New("update failed")}
	invalidator := &tokenCacheInvalidatorStub{}
	cfg := &config.Config{
		TokenRefresh: config.TokenRefreshConfig{
			MaxRetries:          1,
			RetryBackoffSeconds: 0,
		},
	}
	service := NewTokenRefreshService(repo, nil, nil, invalidator, nil, cfg, nil)
	account := &Account{
		ID:       11,
		Platform: PlatformGemini,
		Type:     AccountTypeOAuth,
	}
	refresher := &tokenRefresherStub{
		credentials: map[string]any{
			"access_token": "token",
		},
	}

	err := service.refreshWithRetry(context.Background(), account, refresher, refresher, time.Hour)
	require.Error(t, err)
	require.Contains(t, err.Error(), "failed to save credentials")
	require.Equal(t, 1, repo.updateCalls)
	require.Equal(t, 0, invalidator.calls) // 更新失败时不应触发缓存失效
}

// TestTokenRefreshService_RefreshWithRetry_RefreshFailed 测试可重试错误耗尽不标记 error
func TestTokenRefreshService_RefreshWithRetry_RefreshFailed(t *testing.T) {
	repo := &tokenRefreshAccountRepo{}
	invalidator := &tokenCacheInvalidatorStub{}
	cfg := &config.Config{
		TokenRefresh: config.TokenRefreshConfig{
			MaxRetries:          2,
			RetryBackoffSeconds: 0,
		},
	}
	service := NewTokenRefreshService(repo, nil, nil, invalidator, nil, cfg, nil)
	account := &Account{
		ID:       12,
		Platform: PlatformGemini,
		Type:     AccountTypeOAuth,
	}
	refresher := &tokenRefresherStub{
		err: errors.New("refresh failed"),
	}

	err := service.refreshWithRetry(context.Background(), account, refresher, refresher, time.Hour)
	require.Error(t, err)
	require.Equal(t, 0, repo.updateCalls)   // 刷新失败不应更新
	require.Equal(t, 0, invalidator.calls)  // 刷新失败不应触发缓存失效
	require.Equal(t, 0, repo.setErrorCalls) // 可重试错误耗尽不标记 error，下个周期继续重试
}

// TestTokenRefreshService_RefreshWithRetry_AntigravityRefreshFailed 测试 Antigravity 刷新失败不设置错误状态
func TestTokenRefreshService_RefreshWithRetry_OpenAIInvalidRefreshTokenIsNonRetryable(t *testing.T) {
	repo := &tokenRefreshAccountRepo{}
	cfg := &config.Config{
		TokenRefresh: config.TokenRefreshConfig{
			MaxRetries:          3,
			RetryBackoffSeconds: 0,
		},
	}
	service := NewTokenRefreshService(repo, nil, nil, nil, nil, cfg, nil)
	account := &Account{
		ID:       17,
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
	}
	refreshErr := infraerrors.Newf(
		http.StatusBadGateway,
		"OPENAI_OAUTH_TOKEN_REFRESH_FAILED",
		`token refresh failed: status 400, body: {"error":"invalid_refresh_token"}`,
	)
	refresher := &tokenRefresherStub{err: refreshErr}

	err := service.refreshWithRetry(context.Background(), account, refresher, refresher, time.Hour)

	require.ErrorIs(t, err, refreshErr)
	require.Equal(t, 1, refresher.refreshCalls, "invalid refresh token must not enter retry/backoff")
	require.Equal(t, 1, repo.setErrorCalls)
	require.Contains(t, repo.lastErrorMsg, "invalid_refresh_token")
	require.Equal(t, 0, repo.setTempCalls, "non-retryable credentials must not become temporarily unschedulable")
}

// TestTokenRefreshService_RefreshWithRetry_ClearsTempUnschedulable 测试刷新成功后清除临时不可调度（DB + Redis）
func TestTokenRefreshService_RefreshWithRetry_ClearsTempUnschedulable(t *testing.T) {
	repo := &tokenRefreshAccountRepo{}
	invalidator := &tokenCacheInvalidatorStub{}
	tempCache := &tempUnschedCacheStub{}
	cfg := &config.Config{
		TokenRefresh: config.TokenRefreshConfig{
			MaxRetries:          1,
			RetryBackoffSeconds: 0,
		},
	}
	service := NewTokenRefreshService(repo, nil, nil, invalidator, nil, cfg, tempCache)
	until := time.Now().Add(10 * time.Minute)
	account := &Account{
		ID:                     15,
		Platform:               PlatformGemini,
		Type:                   AccountTypeOAuth,
		TempUnschedulableUntil: &until,
	}
	refresher := &tokenRefresherStub{
		credentials: map[string]any{
			"access_token": "new-token",
		},
	}

	err := service.refreshWithRetry(context.Background(), account, refresher, refresher, time.Hour)
	require.NoError(t, err)
	require.Equal(t, 1, repo.updateCalls)
	require.Equal(t, 1, repo.clearTempCalls)   // DB 清除
	require.Equal(t, 1, tempCache.deleteCalls) // Redis 缓存也应清除
}

// TestTokenRefreshService_RefreshWithRetry_NonRetryableErrorAllPlatforms 测试所有平台不可重试错误都 SetError
func TestTokenRefreshService_RefreshWithRetry_NonRetryableErrorAllPlatforms(t *testing.T) {
	tests := []struct {
		name     string
		platform string
	}{
		{name: "gemini", platform: PlatformGemini},
		{name: "anthropic", platform: PlatformAnthropic},
		{name: "openai", platform: PlatformOpenAI},
		{name: "antigravity", platform: PlatformAntigravity},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &tokenRefreshAccountRepo{}
			invalidator := &tokenCacheInvalidatorStub{}
			cfg := &config.Config{
				TokenRefresh: config.TokenRefreshConfig{
					MaxRetries:          3,
					RetryBackoffSeconds: 0,
				},
			}
			service := NewTokenRefreshService(repo, nil, nil, invalidator, nil, cfg, nil)
			account := &Account{
				ID:       16,
				Platform: tt.platform,
				Type:     AccountTypeOAuth,
			}
			refresher := &tokenRefresherStub{
				err: errors.New("invalid_grant: token revoked"),
			}

			err := service.refreshWithRetry(context.Background(), account, refresher, refresher, time.Hour)
			require.Error(t, err)
			require.Equal(t, 1, repo.setErrorCalls) // 所有平台不可重试错误都应 SetError
		})
	}
}

// TestIsNonRetryableRefreshError 测试不可重试错误判断
func TestIsNonRetryableRefreshError(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		expected bool
	}{
		{name: "nil_error", err: nil, expected: false},
		{name: "network_error", err: errors.New("network timeout"), expected: false},
		{name: "invalid_grant", err: errors.New("invalid_grant"), expected: true},
		{name: "invalid_refresh_token", err: errors.New("invalid_refresh_token"), expected: true},
		{name: "invalid_client", err: errors.New("invalid_client"), expected: true},
		{name: "unauthorized_client", err: errors.New("unauthorized_client"), expected: true},
		{name: "access_denied", err: errors.New("access_denied"), expected: true},
		{name: "invalid_grant_with_desc", err: errors.New("Error: invalid_grant - token revoked"), expected: true},
		{name: "case_insensitive", err: errors.New("INVALID_GRANT"), expected: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := isNonRetryableRefreshError(tt.err)
			require.Equal(t, tt.expected, result)
		})
	}
}

// ========== Path A (refreshAPI) 测试用例 ==========

// mockTokenCacheForRefreshAPI 用于 Path A 测试的 OAuthTokenCache mock
type mockTokenCacheForRefreshAPI struct {
	lockResult   bool
	lockErr      error
	releaseCalls int
}

func (m *mockTokenCacheForRefreshAPI) GetAccessToken(_ context.Context, _ string) (string, error) {
	return "", errors.New("not cached")
}

func (m *mockTokenCacheForRefreshAPI) SetAccessToken(_ context.Context, _ string, _ string, _ time.Duration) error {
	return nil
}

func (m *mockTokenCacheForRefreshAPI) DeleteAccessToken(_ context.Context, _ string) error {
	return nil
}

func (m *mockTokenCacheForRefreshAPI) AcquireRefreshLock(_ context.Context, _ string, _ time.Duration) (string, bool, error) {
	if m.lockErr != nil || !m.lockResult {
		return "", m.lockResult, m.lockErr
	}
	return "mock-lock-token", true, nil
}

func (m *mockTokenCacheForRefreshAPI) ReleaseRefreshLock(_ context.Context, _ string, _ string) error {
	m.releaseCalls++
	return nil
}

// buildPathAService 构建注入了 refreshAPI 的 service（Path A 测试辅助）
func buildPathAService(repo *tokenRefreshAccountRepo, cache OAuthTokenCache, invalidator TokenCacheInvalidator) (*TokenRefreshService, *tokenRefresherStub) {
	cfg := &config.Config{
		TokenRefresh: config.TokenRefreshConfig{
			MaxRetries:          1,
			RetryBackoffSeconds: 0,
		},
	}
	service := NewTokenRefreshService(repo, nil, nil, invalidator, nil, cfg, nil)
	refreshAPI := NewOAuthRefreshAPI(repo, cache)
	service.SetRefreshAPI(refreshAPI)

	refresher := &tokenRefresherStub{
		credentials: map[string]any{
			"access_token": "refreshed-token",
		},
	}
	return service, refresher
}

// TestPathA_Success 统一 API 路径正常成功：刷新 + DB 更新 + postRefreshActions
func TestPathA_Success(t *testing.T) {
	account := &Account{
		ID:       100,
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
	}
	repo := &tokenRefreshAccountRepo{}
	repo.accountsByID = map[int64]*Account{account.ID: account}
	invalidator := &tokenCacheInvalidatorStub{}
	cache := &mockTokenCacheForRefreshAPI{lockResult: true}

	service, refresher := buildPathAService(repo, cache, invalidator)

	err := service.refreshWithRetry(context.Background(), account, refresher, refresher, time.Hour)
	require.NoError(t, err)
	require.Equal(t, 1, repo.updateCalls)   // DB 更新被调用
	require.Equal(t, 1, invalidator.calls)  // 缓存失效被调用
	require.Equal(t, 1, cache.releaseCalls) // 锁被释放
}

// TestPathA_LockHeld 锁被其他 worker 持有 → 返回 errRefreshSkipped
func TestPathA_LockHeld(t *testing.T) {
	account := &Account{
		ID:       101,
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
	}
	repo := &tokenRefreshAccountRepo{}
	invalidator := &tokenCacheInvalidatorStub{}
	cache := &mockTokenCacheForRefreshAPI{lockResult: false} // 锁获取失败（被占）

	service, refresher := buildPathAService(repo, cache, invalidator)

	err := service.refreshWithRetry(context.Background(), account, refresher, refresher, time.Hour)
	require.ErrorIs(t, err, errRefreshSkipped)
	require.Equal(t, 0, repo.updateCalls)  // 不应更新 DB
	require.Equal(t, 0, invalidator.calls) // 不应触发缓存失效
}

// TestPathA_AlreadyRefreshed 二次检查发现已被其他路径刷新 → 返回 errRefreshSkipped
func TestPathA_AlreadyRefreshed(t *testing.T) {
	// NeedsRefresh 返回 false → RefreshIfNeeded 返回 {Refreshed: false}
	account := &Account{
		ID:       102,
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
	}
	repo := &tokenRefreshAccountRepo{}
	repo.accountsByID = map[int64]*Account{account.ID: account}
	invalidator := &tokenCacheInvalidatorStub{}
	cache := &mockTokenCacheForRefreshAPI{lockResult: true}

	service, _ := buildPathAService(repo, cache, invalidator)

	// 使用一个 NeedsRefresh 返回 false 的 stub
	noRefreshNeeded := &tokenRefresherStub{
		credentials: map[string]any{"access_token": "token"},
	}
	// 覆盖 NeedsRefresh 行为 — 我们需要一个新的 stub 类型
	alwaysFreshStub := &alwaysFreshRefresherStub{}

	err := service.refreshWithRetry(context.Background(), account, noRefreshNeeded, alwaysFreshStub, time.Hour)
	require.ErrorIs(t, err, errRefreshSkipped)
	require.Equal(t, 0, repo.updateCalls)
	require.Equal(t, 0, invalidator.calls)
}

// alwaysFreshRefresherStub 二次检查时认为不需要刷新（模拟已被其他路径刷新）
type alwaysFreshRefresherStub struct{}

func (r *alwaysFreshRefresherStub) CanRefresh(_ *Account) bool                    { return true }
func (r *alwaysFreshRefresherStub) NeedsRefresh(_ *Account, _ time.Duration) bool { return false }
func (r *alwaysFreshRefresherStub) Refresh(_ context.Context, _ *Account) (map[string]any, error) {
	return nil, errors.New("should not be called")
}
func (r *alwaysFreshRefresherStub) CacheKey(account *Account) string {
	return "test:fresh:" + account.Platform
}

// TestPathA_NonRetryableError 统一 API 路径返回不可重试错误 → SetError
func TestPathA_NonRetryableError(t *testing.T) {
	account := &Account{
		ID:       103,
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
	}
	repo := &tokenRefreshAccountRepo{}
	repo.accountsByID = map[int64]*Account{account.ID: account}
	invalidator := &tokenCacheInvalidatorStub{}
	cache := &mockTokenCacheForRefreshAPI{lockResult: true}

	service, _ := buildPathAService(repo, cache, invalidator)

	refresher := &tokenRefresherStub{
		err: errors.New("invalid_grant: token revoked"),
	}

	err := service.refreshWithRetry(context.Background(), account, refresher, refresher, time.Hour)
	require.Error(t, err)
	require.Equal(t, 1, repo.setErrorCalls) // 应标记 error 状态
	require.Equal(t, 0, repo.updateCalls)   // 不应更新 credentials
	require.Equal(t, 0, invalidator.calls)  // 不应触发缓存失效
}

// TestPathA_RetryableErrorExhausted 统一 API 路径可重试错误耗尽 → 不标记 error
func TestPathA_RetryableErrorExhausted(t *testing.T) {
	account := &Account{
		ID:       104,
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
	}
	repo := &tokenRefreshAccountRepo{}
	repo.accountsByID = map[int64]*Account{account.ID: account}
	invalidator := &tokenCacheInvalidatorStub{}
	cache := &mockTokenCacheForRefreshAPI{lockResult: true}

	cfg := &config.Config{
		TokenRefresh: config.TokenRefreshConfig{
			MaxRetries:          2,
			RetryBackoffSeconds: 0,
		},
	}
	service := NewTokenRefreshService(repo, nil, nil, invalidator, nil, cfg, nil)
	refreshAPI := NewOAuthRefreshAPI(repo, cache)
	service.SetRefreshAPI(refreshAPI)

	refresher := &tokenRefresherStub{
		err: errors.New("network timeout"),
	}

	err := service.refreshWithRetry(context.Background(), account, refresher, refresher, time.Hour)
	require.Error(t, err)
	require.Equal(t, 0, repo.setErrorCalls) // 可重试错误不标记 error
	require.Equal(t, 0, repo.updateCalls)   // 刷新失败不应更新
	require.Equal(t, 0, invalidator.calls)  // 不应触发缓存失效
}

// TestPathA_DBUpdateFailed 统一 API 路径 DB 更新失败 → 返回 error，不执行 postRefreshActions
func TestPathA_DBUpdateFailed(t *testing.T) {
	account := &Account{
		ID:       105,
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
	}
	repo := &tokenRefreshAccountRepo{updateErr: errors.New("db connection lost")}
	repo.accountsByID = map[int64]*Account{account.ID: account}
	invalidator := &tokenCacheInvalidatorStub{}
	cache := &mockTokenCacheForRefreshAPI{lockResult: true}

	service, refresher := buildPathAService(repo, cache, invalidator)

	err := service.refreshWithRetry(context.Background(), account, refresher, refresher, time.Hour)
	require.Error(t, err)
	require.Contains(t, err.Error(), "DB update failed")
	require.Equal(t, 1, repo.updateCalls)  // DB 更新被尝试
	require.Equal(t, 0, invalidator.calls) // DB 失败时不应触发缓存失效
}

// ========== 并发刷新与冷却跳过测试用例 ==========

type concurrentRefreshRepo struct {
	mockAccountRepoBasic
	mu              sync.Mutex
	activeAccounts  []Account
	updatedIDs      []int64
	updatedCreds    map[int64]map[string]any
	clearedTempIDs  []int64
	setTempIDs      []int64
	setErrorIDs     []int64
	tempCacheDelete []int64
}

func (r *concurrentRefreshRepo) ListActive(_ context.Context) ([]Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Account, len(r.activeAccounts))
	copy(out, r.activeAccounts)
	return out, nil
}

func (r *concurrentRefreshRepo) GetByID(ctx context.Context, id int64) (*Account, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.activeAccounts {
		if r.activeAccounts[i].ID == id {
			cp := r.activeAccounts[i]
			return &cp, nil
		}
	}
	return nil, ErrAccountNotFound
}

func (r *concurrentRefreshRepo) UpdateCredentials(ctx context.Context, id int64, credentials map[string]any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.updatedIDs = append(r.updatedIDs, id)
	if r.updatedCreds == nil {
		r.updatedCreds = make(map[int64]map[string]any)
	}
	r.updatedCreds[id] = credentials
	return nil
}

func (r *concurrentRefreshRepo) SetError(_ context.Context, id int64, _ string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.setErrorIDs = append(r.setErrorIDs, id)
	return nil
}

func (r *concurrentRefreshRepo) SetTempUnschedulable(_ context.Context, id int64, _ time.Time, _ string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.setTempIDs = append(r.setTempIDs, id)
	return nil
}

func (r *concurrentRefreshRepo) ClearTempUnschedulable(_ context.Context, id int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.clearedTempIDs = append(r.clearedTempIDs, id)
	return nil
}

func (r *concurrentRefreshRepo) SetTempUnsched(_ context.Context, _ int64, _ *TempUnschedState) error {
	return nil
}

func (r *concurrentRefreshRepo) GetTempUnsched(_ context.Context, _ int64) (*TempUnschedState, error) {
	return nil, nil
}

func (r *concurrentRefreshRepo) DeleteTempUnsched(_ context.Context, accountID int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tempCacheDelete = append(r.tempCacheDelete, accountID)
	return nil
}

type funcTokenRefresher struct {
	canRefresh   func(*Account) bool
	needsRefresh func(*Account, time.Duration) bool
	refresh      func(context.Context, *Account) (map[string]any, error)
}

func (f *funcTokenRefresher) CanRefresh(account *Account) bool {
	if f.canRefresh != nil {
		return f.canRefresh(account)
	}
	return true
}

func (f *funcTokenRefresher) NeedsRefresh(account *Account, d time.Duration) bool {
	if f.needsRefresh != nil {
		return f.needsRefresh(account, d)
	}
	return true
}

func (f *funcTokenRefresher) Refresh(ctx context.Context, account *Account) (map[string]any, error) {
	return f.refresh(ctx, account)
}

func (f *funcTokenRefresher) CacheKey(account *Account) string {
	return "test:func:" + account.Platform
}

func TestIsTokenRefreshRetryCooldownReason(t *testing.T) {
	tests := []struct {
		name     string
		reason   string
		expected bool
	}{
		{name: "generic_retry_exhausted", reason: "token refresh retry exhausted: context deadline exceeded", expected: true},
		{name: "antigravity_retry_exhausted", reason: AntigravityTempUnschedReasonPrefix + "transient", expected: true},
		{name: "grok_retry_exhausted", reason: GrokTempUnschedReasonPrefix + "rate_limited", expected: true},
		{name: "oauth_401_revoked", reason: "OAuth 401: OAuth access token has been revoked.", expected: false},
		{name: "auth_failed_401", reason: "Authentication failed (401): invalid or expired credentials", expected: false},
		{name: "admin_manual", reason: "admin_manual_hold", expected: false},
		{name: "empty", reason: "", expected: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.expected, isTokenRefreshRetryCooldownReason(tt.reason))
		})
	}
}

func TestTokenRefreshService_ProcessRefresh_ConcurrentAvoidsHeadOfLineBlocking(t *testing.T) {
	repo := &concurrentRefreshRepo{
		activeAccounts: []Account{
			{ID: 233, Name: "blocked-proxy", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive},
			{ID: 319, Name: "healthy-account", Platform: PlatformAnthropic, Type: AccountTypeOAuth, Status: StatusActive},
		},
	}
	cfg := &config.Config{
		TokenRefresh: config.TokenRefreshConfig{
			Enabled:                  true,
			RefreshBeforeExpiryHours: 1,
			MaxRetries:               1,
			RetryBackoffSeconds:      0,
		},
	}
	svc := NewTokenRefreshService(repo, nil, nil, nil, nil, cfg, nil)

	slowStarted := make(chan struct{})
	releaseSlow := make(chan struct{})
	fastDone := make(chan struct{})

	refresher := &funcTokenRefresher{
		refresh: func(_ context.Context, account *Account) (map[string]any, error) {
			if account.ID == 233 {
				close(slowStarted)
				<-releaseSlow
				return map[string]any{"access_token": "slow-ok"}, nil
			}
			defer close(fastDone)
			return map[string]any{"access_token": "fast-ok"}, nil
		},
	}
	svc.refreshers = []TokenRefresher{refresher}
	svc.executors = []OAuthRefreshExecutor{refresher}

	done := make(chan struct{})
	go func() {
		defer close(done)
		svc.processRefresh()
	}()

	select {
	case <-slowStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("slow account did not start refreshing")
	}

	// 即使排在前面的 #233 卡住，排在后面的 #319 也必须能并行完成，不被队头阻塞。
	select {
	case <-fastDone:
	case <-time.After(2 * time.Second):
		close(releaseSlow)
		t.Fatal("fast account was head-of-line blocked by slow account")
	}

	close(releaseSlow)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("processRefresh did not finish after releasing slow account")
	}

	repo.mu.Lock()
	defer repo.mu.Unlock()
	require.ElementsMatch(t, []int64{233, 319}, repo.updatedIDs)
}

func TestTokenRefreshService_ProcessRefresh_RespectsMaxConcurrencyBound(t *testing.T) {
	accounts := make([]Account, 0, 6)
	for i := int64(1); i <= 6; i++ {
		accounts = append(accounts, Account{
			ID:       i,
			Platform: PlatformOpenAI,
			Type:     AccountTypeOAuth,
			Status:   StatusActive,
		})
	}
	repo := &concurrentRefreshRepo{activeAccounts: accounts}
	cfg := &config.Config{
		TokenRefresh: config.TokenRefreshConfig{
			Enabled:                  true,
			RefreshBeforeExpiryHours: 1,
			MaxRetries:               1,
			RetryBackoffSeconds:      0,
		},
	}
	svc := NewTokenRefreshService(repo, nil, nil, nil, nil, cfg, nil)
	svc.maxConcurrency = 2

	var inFlight atomic.Int64
	var peak atomic.Int64
	refresher := &funcTokenRefresher{
		refresh: func(_ context.Context, _ *Account) (map[string]any, error) {
			cur := inFlight.Add(1)
			for {
				prev := peak.Load()
				if cur <= prev || peak.CompareAndSwap(prev, cur) {
					break
				}
			}
			time.Sleep(15 * time.Millisecond)
			inFlight.Add(-1)
			return map[string]any{"access_token": "ok"}, nil
		},
	}
	svc.refreshers = []TokenRefresher{refresher}
	svc.executors = []OAuthRefreshExecutor{refresher}

	svc.processRefresh()

	require.LessOrEqual(t, peak.Load(), int64(2), "worker pool must not exceed maxConcurrency")
	repo.mu.Lock()
	defer repo.mu.Unlock()
	require.Len(t, repo.updatedIDs, 6)
}

func TestTokenRefreshService_ProcessRefresh_SkipsRetryCooldownButRecoversOAuth401(t *testing.T) {
	future := time.Now().Add(8 * time.Minute)
	past := time.Now().Add(-1 * time.Minute)

	repo := &concurrentRefreshRepo{
		activeAccounts: []Account{
			{
				ID:                      1,
				Platform:                PlatformOpenAI,
				Type:                    AccountTypeOAuth,
				Status:                  StatusActive,
				TempUnschedulableUntil:  &future,
				TempUnschedulableReason: tokenRefreshRetryExhaustedReasonPrefix + " context deadline exceeded",
			},
			{
				ID:                      2,
				Platform:                PlatformOpenAI,
				Type:                    AccountTypeOAuth,
				Status:                  StatusActive,
				TempUnschedulableUntil:  &future,
				TempUnschedulableReason: AntigravityTempUnschedReasonPrefix + "transient",
			},
			{
				ID:                      3,
				Platform:                PlatformOpenAI,
				Type:                    AccountTypeOAuth,
				Status:                  StatusActive,
				TempUnschedulableUntil:  &future,
				TempUnschedulableReason: GrokTempUnschedReasonPrefix + "rate_limited",
			},
			{
				ID:                      4,
				Platform:                PlatformOpenAI,
				Type:                    AccountTypeOAuth,
				Status:                  StatusActive,
				TempUnschedulableUntil:  &past,
				TempUnschedulableReason: tokenRefreshRetryExhaustedReasonPrefix + " expired cooldown",
			},
			{
				ID:                      5,
				Platform:                PlatformAnthropic,
				Type:                    AccountTypeOAuth,
				Status:                  StatusActive,
				TempUnschedulableUntil:  &future,
				TempUnschedulableReason: "OAuth 401: OAuth access token has been revoked.",
			},
		},
	}

	cfg := &config.Config{
		TokenRefresh: config.TokenRefreshConfig{
			Enabled:                  true,
			RefreshBeforeExpiryHours: 1,
			MaxRetries:               1,
			RetryBackoffSeconds:      0,
		},
	}
	svc := NewTokenRefreshService(repo, nil, nil, nil, nil, cfg, repo)

	var calledMu sync.Mutex
	calledIDs := make([]int64, 0)
	refresher := &funcTokenRefresher{
		refresh: func(_ context.Context, account *Account) (map[string]any, error) {
			calledMu.Lock()
			calledIDs = append(calledIDs, account.ID)
			calledMu.Unlock()
			return map[string]any{"access_token": "refreshed"}, nil
		},
	}
	svc.refreshers = []TokenRefresher{refresher}
	svc.executors = []OAuthRefreshExecutor{refresher}

	svc.processRefresh()

	// 1/2/3 处于后台刷新失败冷却期内应被跳过；4 冷却已过期应重试；5 是 OAuth 401 冷却必须刷新并解除冷却。
	require.ElementsMatch(t, []int64{4, 5}, calledIDs)

	repo.mu.Lock()
	defer repo.mu.Unlock()
	require.ElementsMatch(t, []int64{4, 5}, repo.updatedIDs)
	require.Equal(t, []int64{5}, repo.clearedTempIDs)
	require.Equal(t, []int64{5}, repo.tempCacheDelete)
}

func TestTokenRefreshService_StopCancelsBackoffWithoutTempUnsched(t *testing.T) {
	repo := &concurrentRefreshRepo{
		activeAccounts: []Account{
			{ID: 77, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive},
		},
	}
	cfg := &config.Config{
		TokenRefresh: config.TokenRefreshConfig{
			Enabled:                  true,
			CheckIntervalMinutes:     60,
			RefreshBeforeExpiryHours: 1,
			MaxRetries:               3,
			RetryBackoffSeconds:      60, // 若不响应 ctx.Done() 会卡住 60s
		},
	}
	svc := NewTokenRefreshService(repo, nil, nil, nil, nil, cfg, nil)

	attempt1Done := make(chan struct{})
	refresher := &funcTokenRefresher{
		refresh: func(_ context.Context, _ *Account) (map[string]any, error) {
			select {
			case <-attempt1Done:
			default:
				close(attempt1Done)
			}
			return nil, errors.New("temporary network timeout")
		},
	}
	svc.refreshers = []TokenRefresher{refresher}
	svc.executors = []OAuthRefreshExecutor{refresher}

	svc.Start()
	select {
	case <-attempt1Done:
	case <-time.After(2 * time.Second):
		svc.Stop()
		t.Fatal("first refresh attempt did not run")
	}

	stopDone := make(chan struct{})
	go func() {
		defer close(stopDone)
		svc.Stop()
	}()

	select {
	case <-stopDone:
	case <-time.After(2 * time.Second):
		t.Fatal("Stop() blocked waiting for retry backoff")
	}

	repo.mu.Lock()
	defer repo.mu.Unlock()
	require.Empty(t, repo.setTempIDs, "shutdown cancellation must not mark account temp_unschedulable")
	require.Empty(t, repo.setErrorIDs, "shutdown cancellation must not mark account error")
}

func TestTokenRefreshService_StopPreservesInFlightRotatedTokenPersistence(t *testing.T) {
	repo := &concurrentRefreshRepo{
		activeAccounts: []Account{
			{ID: 88, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive},
		},
	}
	cfg := &config.Config{
		TokenRefresh: config.TokenRefreshConfig{
			Enabled:                  true,
			CheckIntervalMinutes:     60,
			RefreshBeforeExpiryHours: 1,
			MaxRetries:               1,
			RetryBackoffSeconds:      0,
		},
	}
	svc := NewTokenRefreshService(repo, nil, nil, nil, nil, cfg, nil)
	svc.SetRefreshAPI(NewOAuthRefreshAPI(repo, &mockTokenCacheForRefreshAPI{lockResult: true}))

	inRefresh := make(chan struct{})
	releaseRefresh := make(chan struct{})
	refresher := &funcTokenRefresher{
		refresh: func(_ context.Context, _ *Account) (map[string]any, error) {
			close(inRefresh)
			<-releaseRefresh
			return map[string]any{
				"access_token":  "rotated-access",
				"refresh_token": "rotated-refresh",
			}, nil
		},
	}
	svc.refreshers = []TokenRefresher{refresher}
	svc.executors = []OAuthRefreshExecutor{refresher}

	svc.Start()
	select {
	case <-inRefresh:
	case <-time.After(2 * time.Second):
		svc.Stop()
		t.Fatal("in-flight refresh did not start")
	}

	// 在上游令牌交换返回前触发 Stop()，确保已旋转的新 refresh_token 仍能完整落库，不因停机取消而丢失。
	stopDone := make(chan struct{})
	go func() {
		defer close(stopDone)
		svc.Stop()
	}()
	// 等 stopCh 已关闭后再放行上游响应，稳定复现“停机发生在交换与写库之间”的竞态。
	select {
	case <-svc.stopCh:
	case <-time.After(2 * time.Second):
		close(releaseRefresh)
		t.Fatal("stopCh was not closed by Stop()")
	}
	close(releaseRefresh)

	select {
	case <-stopDone:
	case <-time.After(2 * time.Second):
		t.Fatal("Stop() did not finish after in-flight refresh persisted")
	}

	repo.mu.Lock()
	defer repo.mu.Unlock()
	require.Equal(t, []int64{88}, repo.updatedIDs)
	require.Equal(t, "rotated-refresh", repo.updatedCreds[88]["refresh_token"])
	require.Empty(t, repo.setTempIDs)
	require.Empty(t, repo.setErrorIDs)
}
