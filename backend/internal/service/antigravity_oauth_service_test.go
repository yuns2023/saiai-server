//go:build unit

package service

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type agyFakeSessionStore struct {
	mu       sync.Mutex
	sessions map[string]*AntigravityOAuthSession
	saveErr  error
	consErr  error
	consumed int
}

func newAgyFakeSessionStore() *agyFakeSessionStore {
	return &agyFakeSessionStore{sessions: make(map[string]*AntigravityOAuthSession)}
}

func (s *agyFakeSessionStore) Save(_ context.Context, id string, sess *AntigravityOAuthSession, _ time.Duration) error {
	if s.saveErr != nil {
		return s.saveErr
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := *sess
	s.sessions[id] = &cp
	return nil
}

func (s *agyFakeSessionStore) ConsumeMatchingState(_ context.Context, id, state string) (*AntigravityOAuthSession, AntigravityOAuthConsumeResult, error) {
	if s.consErr != nil {
		return nil, AntigravityConsumeNotFound, s.consErr
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.sessions[id]
	if !ok {
		return nil, AntigravityConsumeNotFound, nil
	}
	if sess.State != state {
		return nil, AntigravityConsumeStateMismatch, nil
	}
	delete(s.sessions, id)
	s.consumed++
	cp := *sess
	return &cp, AntigravityConsumeOK, nil
}

type agyFakeTokenCache struct {
	mu          sync.Mutex
	acquired    bool
	lockErr     error
	lockHeld    bool
	released    int
	deletedKeys []string
	tempDeleted []int64
}

func newAgyFakeTokenCache() *agyFakeTokenCache {
	return &agyFakeTokenCache{acquired: true}
}

func (c *agyFakeTokenCache) GetAccessToken(context.Context, string) (string, error) { return "", nil }
func (c *agyFakeTokenCache) SetAccessToken(context.Context, string, string, time.Duration) error {
	return nil
}
func (c *agyFakeTokenCache) DeleteAccessToken(_ context.Context, key string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.deletedKeys = append(c.deletedKeys, key)
	return nil
}
func (c *agyFakeTokenCache) AcquireRefreshLock(context.Context, string, time.Duration) (string, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lockErr != nil {
		return "", false, c.lockErr
	}
	if c.lockHeld || !c.acquired {
		return "", false, nil
	}
	c.lockHeld = true
	return "lock-tok", true, nil
}
func (c *agyFakeTokenCache) ReleaseRefreshLock(context.Context, string, string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lockHeld = false
	c.released++
	return nil
}

type agyFakeTempUnschedCache struct {
	deleted []int64
}

func (c *agyFakeTempUnschedCache) SetTempUnsched(context.Context, int64, *TempUnschedState) error {
	return nil
}
func (c *agyFakeTempUnschedCache) GetTempUnsched(context.Context, int64) (*TempUnschedState, error) {
	return nil, nil
}
func (c *agyFakeTempUnschedCache) DeleteTempUnsched(_ context.Context, id int64) error {
	c.deleted = append(c.deleted, id)
	return nil
}

type agyFakeClient struct {
	clientID     string
	configured   bool
	exchangeFn   func(ctx context.Context, code, verifier, proxy string) (*antigravity.TokenResponse, error)
	refreshFn    func(ctx context.Context, rt, proxy string) (*antigravity.TokenResponse, error)
	userInfoFn   func(ctx context.Context, at, proxy string) (*antigravity.UserInfo, error)
	loadAssistFn func(ctx context.Context, at, proxy string) (*antigravity.LoadCodeAssistResponse, error)
	quotaFn      func(ctx context.Context, at, projectID, proxy string) (*antigravity.QuotaSummaryResponse, error)
}

func (c *agyFakeClient) ClientID() string   { return c.clientID }
func (c *agyFakeClient) IsConfigured() bool { return c.configured }
func (c *agyFakeClient) ExchangeCode(ctx context.Context, code, verifier, proxy string) (*antigravity.TokenResponse, error) {
	return c.exchangeFn(ctx, code, verifier, proxy)
}
func (c *agyFakeClient) RefreshToken(ctx context.Context, rt, proxy string) (*antigravity.TokenResponse, error) {
	return c.refreshFn(ctx, rt, proxy)
}
func (c *agyFakeClient) FetchUserInfo(ctx context.Context, at, proxy string) (*antigravity.UserInfo, error) {
	return c.userInfoFn(ctx, at, proxy)
}
func (c *agyFakeClient) LoadCodeAssist(ctx context.Context, at, proxy string) (*antigravity.LoadCodeAssistResponse, error) {
	return c.loadAssistFn(ctx, at, proxy)
}
func (c *agyFakeClient) RetrieveUserQuotaSummary(ctx context.Context, at, projectID, proxy string) (*antigravity.QuotaSummaryResponse, error) {
	return c.quotaFn(ctx, at, projectID, proxy)
}

type agyFakeAccountRepo struct {
	*mockAccountRepoBasic
	mu                sync.Mutex
	accounts          map[int64]*Account
	nextID            int64
	createdWithGroups map[int64][]int64
	createErr         error
	getByIDErr        error
	updateLockedHook  func(*Account)
	setErrorCalls     []string
	setTempCalls      []string
	clearTempCalls    int
	bulkUpdateCalls   int
	lastBulkUpdate    AccountBulkUpdate
}

func newAgyFakeAccountRepo() *agyFakeAccountRepo {
	return &agyFakeAccountRepo{
		mockAccountRepoBasic: &mockAccountRepoBasic{},
		accounts:             make(map[int64]*Account),
		nextID:               100,
		createdWithGroups:    make(map[int64][]int64),
	}
}

func (r *agyFakeAccountRepo) clone(a *Account) *Account {
	if a == nil {
		return nil
	}
	cp := *a
	if a.Credentials != nil {
		cp.Credentials = make(map[string]any, len(a.Credentials))
		for k, v := range a.Credentials {
			cp.Credentials[k] = v
		}
	}
	if a.Extra != nil {
		cp.Extra = make(map[string]any, len(a.Extra))
		for k, v := range a.Extra {
			cp.Extra[k] = v
		}
	}
	if a.GroupIDs != nil {
		cp.GroupIDs = append([]int64(nil), a.GroupIDs...)
	}
	if a.TempUnschedulableUntil != nil {
		t := *a.TempUnschedulableUntil
		cp.TempUnschedulableUntil = &t
	}
	return &cp
}

func (r *agyFakeAccountRepo) CreateWithGroups(ctx context.Context, a *Account, groupIDs []int64) error {
	if !IsAntigravityOAuthCreateContext(ctx) {
		return ErrPlatformUnsupported
	}
	if r.createErr != nil {
		return r.createErr
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nextID++
	a.ID = r.nextID
	a.CreatedAt = time.Now().UTC()
	a.UpdatedAt = a.CreatedAt
	a.GroupIDs = append([]int64(nil), groupIDs...)
	r.accounts[a.ID] = r.clone(a)
	r.createdWithGroups[a.ID] = append([]int64(nil), groupIDs...)
	return nil
}

func (r *agyFakeAccountRepo) GetByID(_ context.Context, id int64) (*Account, error) {
	if r.getByIDErr != nil {
		return nil, r.getByIDErr
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.accounts[id]
	if !ok {
		return nil, ErrAccountNotFound
	}
	return r.clone(a), nil
}

func (r *agyFakeAccountRepo) GetByIDs(_ context.Context, ids []int64) ([]*Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*Account
	for _, id := range ids {
		if a, ok := r.accounts[id]; ok {
			out = append(out, r.clone(a))
		}
	}
	return out, nil
}

func (r *agyFakeAccountRepo) UpdateLocked(_ context.Context, id int64, apply func(*Account) error) (*Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.accounts[id]
	if !ok {
		return nil, ErrAccountNotFound
	}
	working := r.clone(a)
	if r.updateLockedHook != nil {
		r.updateLockedHook(working)
	}
	if err := apply(working); err != nil {
		return nil, err
	}
	working.UpdatedAt = time.Now().UTC()
	r.accounts[id] = r.clone(working)
	return r.clone(working), nil
}

func (r *agyFakeAccountRepo) UpdateExtra(_ context.Context, id int64, updates map[string]any) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.accounts[id]
	if !ok {
		return ErrAccountNotFound
	}
	if a.Extra == nil {
		a.Extra = make(map[string]any, len(updates))
	}
	for k, v := range updates {
		a.Extra[k] = v
	}
	return nil
}

func (r *agyFakeAccountRepo) BindGroups(_ context.Context, id int64, groupIDs []int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if a, ok := r.accounts[id]; ok {
		a.GroupIDs = append([]int64(nil), groupIDs...)
	}
	return nil
}

func (r *agyFakeAccountRepo) SetError(_ context.Context, id int64, msg string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.setErrorCalls = append(r.setErrorCalls, msg)
	if a, ok := r.accounts[id]; ok {
		a.Status = StatusError
		a.ErrorMessage = msg
	}
	return nil
}

func (r *agyFakeAccountRepo) SetTempUnschedulable(_ context.Context, id int64, until time.Time, reason string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.setTempCalls = append(r.setTempCalls, reason)
	if a, ok := r.accounts[id]; ok {
		t := until
		a.TempUnschedulableUntil = &t
		a.TempUnschedulableReason = reason
	}
	return nil
}

func (r *agyFakeAccountRepo) ClearTempUnschedulable(_ context.Context, id int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.clearTempCalls++
	if a, ok := r.accounts[id]; ok {
		a.TempUnschedulableUntil = nil
		a.TempUnschedulableReason = ""
	}
	return nil
}

func (r *agyFakeAccountRepo) SetSchedulable(_ context.Context, id int64, schedulable bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if a, ok := r.accounts[id]; ok {
		a.Schedulable = schedulable
	}
	return nil
}

func (r *agyFakeAccountRepo) BulkUpdate(_ context.Context, _ []int64, updates AccountBulkUpdate) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.bulkUpdateCalls++
	r.lastBulkUpdate = updates
	return 1, nil
}

type agyFakeGroupRepo struct {
	GroupRepository
	groups map[int64]*Group
}

func (r *agyFakeGroupRepo) GetByID(_ context.Context, id int64) (*Group, error) {
	g, ok := r.groups[id]
	if !ok {
		return nil, ErrGroupNotFound
	}
	return g, nil
}

func (r *agyFakeGroupRepo) ExistsByIDs(_ context.Context, ids []int64) (map[int64]bool, error) {
	out := make(map[int64]bool, len(ids))
	for _, id := range ids {
		_, ok := r.groups[id]
		out[id] = ok
	}
	return out, nil
}

func (r *agyFakeGroupRepo) GetByIDLite(_ context.Context, id int64) (*Group, error) {
	return r.GetByID(context.Background(), id)
}

func TestAntigravityOAuthCreateLifecycleAndPreChecks(t *testing.T) {
	defer domain.SetAntigravitySwitches(domain.AntigravitySwitches{})
	domain.SetAntigravitySwitches(domain.AntigravitySwitches{PlatformEnabled: true})

	repo := newAgyFakeAccountRepo()
	groups := &agyFakeGroupRepo{groups: map[int64]*Group{
		1: {ID: 1, Platform: PlatformAntigravity},
		2: {ID: 2, Platform: PlatformAnthropic},
		3: {ID: 3, Platform: PlatformAntigravity, MarketTier: true},
		4: {ID: 4, Platform: PlatformAntigravity, HostedUsageEnabled: true},
		5: {ID: 5, Platform: PlatformAntigravity, MarketTier: true, MarketPricing: MarketPricingAsk},
	}}
	sessStore := newAgyFakeSessionStore()
	tokenCache := newAgyFakeTokenCache()
	invalidator := NewCompositeTokenCacheInvalidator(tokenCache)
	tempCache := &agyFakeTempUnschedCache{}
	svc := NewAntigravityOAuthService(repo, groups, nil, sessStore, tokenCache, invalidator, tempCache, &config.Config{})

	fakeClient := &agyFakeClient{
		clientID:   "test-client",
		configured: true,
		exchangeFn: func(context.Context, string, string, string) (*antigravity.TokenResponse, error) {
			return &antigravity.TokenResponse{RefreshToken: "rt-1", AccessToken: "ex-at"}, nil
		},
		refreshFn: func(context.Context, string, string) (*antigravity.TokenResponse, error) {
			return &antigravity.TokenResponse{AccessToken: "rf-at", ExpiresIn: 3600, Scope: "s1", TokenType: "Bearer"}, nil
		},
		userInfoFn: func(context.Context, string, string) (*antigravity.UserInfo, error) {
			return nil, errors.New("userinfo down")
		},
		loadAssistFn: func(context.Context, string, string) (*antigravity.LoadCodeAssistResponse, error) {
			return nil, errors.New("lca down")
		},
	}
	svc.SetClientForTest(fakeClient)

	authRes, err := svc.GenerateAuthURL(context.Background(), nil)
	require.NoError(t, err)
	require.Contains(t, authRes.AuthURL, "redirect_uri=https%3A%2F%2Fantigravity.google%2Foauth-callback")
	require.Contains(t, authRes.AuthURL, "code_challenge_method=S256")

	sessStore.mu.Lock()
	state := sessStore.sessions[authRes.SessionID].State
	sessStore.mu.Unlock()

	// Pre-checks for invalid groups MUST NOT consume the session (fixed market tier 3 and hosted group 4 are allowed; ask tier 5 is forbidden for admin members).
	for _, gid := range []int64{2, 5, 999} {
		_, err := svc.CreateAccountFromOAuth(context.Background(), AntigravityCreateFromOAuthInput{
			SessionID: authRes.SessionID,
			Code:      "code-1",
			State:     state,
			GroupIDs:  []int64{gid},
		})
		require.Error(t, err)
		require.Equal(t, 0, sessStore.consumed, "group %d must not consume session", gid)
	}
	require.NoError(t, validateAntigravityGroupIDs(context.Background(), groups, []int64{3}))
	require.NoError(t, validateAntigravityGroupIDs(context.Background(), groups, []int64{4}))

	// Wrong state must not consume session.
	_, err = svc.CreateAccountFromOAuth(context.Background(), AntigravityCreateFromOAuthInput{
		SessionID: authRes.SessionID,
		Code:      "code-1",
		State:     "wrong-state",
	})
	require.ErrorIs(t, err, ErrAntigravityOAuthStateMismatch)
	require.Equal(t, 0, sessStore.consumed)

	// Step 2 failure creates no account.
	fakeClient.refreshFn = func(context.Context, string, string) (*antigravity.TokenResponse, error) {
		return nil, &antigravity.OAuthError{Kind: antigravity.ErrKindTransient, HTTPStatus: 502}
	}
	_, err = svc.CreateAccountFromOAuth(context.Background(), AntigravityCreateFromOAuthInput{
		SessionID: authRes.SessionID,
		Code:      "code-1",
		State:     state,
	})
	require.Error(t, err)
	require.Empty(t, repo.accounts)

	// Re-generate session and succeed with degraded Step 3 & Step 4, no groups (I08).
	authRes2, err := svc.GenerateAuthURL(context.Background(), nil)
	require.NoError(t, err)
	sessStore.mu.Lock()
	state2 := sessStore.sessions[authRes2.SessionID].State
	sessStore.mu.Unlock()
	fakeClient.refreshFn = func(context.Context, string, string) (*antigravity.TokenResponse, error) {
		return &antigravity.TokenResponse{AccessToken: "rf-at-2", ExpiresIn: 3600, Scope: "s6", TokenType: "Bearer"}, nil
	}
	res, err := svc.CreateAccountFromOAuth(context.Background(), AntigravityCreateFromOAuthInput{
		SessionID: authRes2.SessionID,
		Code:      "code-2",
		State:     state2,
	})
	require.NoError(t, err)
	require.Equal(t, PlatformAntigravity, res.Account.Platform)
	require.Equal(t, AccountTypeOAuth, res.Account.Type)
	require.Empty(t, res.Account.GroupIDs, "empty group_ids must stay ungrouped")
	require.ElementsMatch(t, []string{AntigravityWarningUserInfoUnavailable, AntigravityWarningLoadCodeAssistUnavailable}, res.Warnings)

	stored := repo.accounts[res.Account.ID]
	require.Equal(t, true, stored.Credentials[AntigravityAccountMarkerKey])
	require.Equal(t, "rf-at-2", stored.Credentials["access_token"])
	require.Equal(t, "rt-1", stored.Credentials["refresh_token"])
	_, hasIDToken := stored.Credentials["id_token"]
	require.False(t, hasIDToken)
	require.Greater(t, stored.GetCredentialAsInt64("_token_version"), int64(0))
}

func TestAntigravityReauthIdentityAndR2Recovery(t *testing.T) {
	defer domain.SetAntigravitySwitches(domain.AntigravitySwitches{})
	domain.SetAntigravitySwitches(domain.AntigravitySwitches{PlatformEnabled: true})

	repo := newAgyFakeAccountRepo()
	legacyID := int64(1)
	repo.accounts[legacyID] = &Account{
		ID:          legacyID,
		Platform:    PlatformAntigravity,
		Type:        AccountTypeOAuth,
		Credentials: map[string]any{"access_token": "legacy"},
	}
	revokedID := int64(2)
	repo.accounts[revokedID] = &Account{
		ID:           revokedID,
		Platform:     PlatformAntigravity,
		Type:         AccountTypeOAuth,
		Status:       StatusError,
		ErrorMessage: AntigravityRevokedErrorPrefix + "oauth authorization rejected",
		Credentials: map[string]any{
			AntigravityAccountMarkerKey: true,
			"_token_version":            int64(100),
		},
		Extra: map[string]any{antigravity.ExtraKeyGoogleID: "gid-expected"},
	}
	otherErrID := int64(3)
	repo.accounts[otherErrID] = &Account{
		ID:           otherErrID,
		Platform:     PlatformAntigravity,
		Type:         AccountTypeOAuth,
		Status:       StatusError,
		ErrorMessage: "admin manual pause reason",
		Credentials: map[string]any{
			AntigravityAccountMarkerKey: true,
			"_token_version":            int64(100),
		},
		Extra: map[string]any{antigravity.ExtraKeyGoogleID: "gid-expected"},
	}

	sessStore := newAgyFakeSessionStore()
	tokenCache := newAgyFakeTokenCache()
	invalidator := NewCompositeTokenCacheInvalidator(tokenCache)
	usageCache := NewUsageCache()
	svc := NewAntigravityOAuthService(repo, nil, nil, sessStore, tokenCache, invalidator, &agyFakeTempUnschedCache{}, &config.Config{})
	svc.SetUsageCacheInvalidator(usageCache)

	fakeClient := &agyFakeClient{
		clientID:   "cid",
		configured: true,
		exchangeFn: func(context.Context, string, string, string) (*antigravity.TokenResponse, error) {
			return &antigravity.TokenResponse{RefreshToken: "rt-new"}, nil
		},
		refreshFn: func(context.Context, string, string) (*antigravity.TokenResponse, error) {
			return &antigravity.TokenResponse{AccessToken: "at-new", ExpiresIn: 3600}, nil
		},
		userInfoFn: func(context.Context, string, string) (*antigravity.UserInfo, error) {
			return &antigravity.UserInfo{ID: "gid-wrong", Email: "wrong@example.com"}, nil
		},
		loadAssistFn: func(context.Context, string, string) (*antigravity.LoadCodeAssistResponse, error) {
			return &antigravity.LoadCodeAssistResponse{CloudAICompanionProject: "proj-new"}, nil
		},
	}
	svc.SetClientForTest(fakeClient)

	gen := func() (string, string) {
		a, err := svc.GenerateAuthURL(context.Background(), nil)
		require.NoError(t, err)
		sessStore.mu.Lock()
		st := sessStore.sessions[a.SessionID].State
		sessStore.mu.Unlock()
		return a.SessionID, st
	}

	// Historical unmarked row rejected (I05).
	sid, st := gen()
	_, err := svc.ReauthAccount(context.Background(), legacyID, AntigravityReauthInput{SessionID: sid, Code: "c", State: st})
	require.ErrorIs(t, err, ErrAntigravityAccountNotManageable)

	// Identity mismatch rejected (409), account unchanged.
	sid, st = gen()
	_, err = svc.ReauthAccount(context.Background(), revokedID, AntigravityReauthInput{SessionID: sid, Code: "c", State: st})
	require.ErrorIs(t, err, ErrAntigravityReauthIdentityMismatch)
	require.Equal(t, int64(100), repo.accounts[revokedID].GetCredentialAsInt64("_token_version"))

	// UserInfo failure with stored google_id returns 502, account unchanged.
	fakeClient.userInfoFn = func(context.Context, string, string) (*antigravity.UserInfo, error) {
		return nil, errors.New("boom")
	}
	sid, st = gen()
	_, err = svc.ReauthAccount(context.Background(), revokedID, AntigravityReauthInput{SessionID: sid, Code: "c", State: st})
	require.ErrorIs(t, err, ErrAntigravityUserInfoUnavailable)

	// Matching identity succeeds, restores revoked error (R2), bumps version, invalidates token & usage caches.
	fakeClient.userInfoFn = func(context.Context, string, string) (*antigravity.UserInfo, error) {
		return &antigravity.UserInfo{ID: "gid-expected", Email: "ok@example.com"}, nil
	}
	usageCache.antigravityCache.Store("2:100", &antigravityUsageCache{info: &AntigravityQuotaInfo{}, timestamp: time.Now()})
	sid, st = gen()
	_, err = svc.ReauthAccount(context.Background(), revokedID, AntigravityReauthInput{SessionID: sid, Code: "c", State: st})
	require.NoError(t, err)
	require.Equal(t, StatusActive, repo.accounts[revokedID].Status)
	require.Equal(t, "", repo.accounts[revokedID].ErrorMessage)
	require.Greater(t, repo.accounts[revokedID].GetCredentialAsInt64("_token_version"), int64(100))
	require.Contains(t, tokenCache.deletedKeys, "antigravity:account:2")
	_, stillCached := usageCache.antigravityCache.Load("2:100")
	require.False(t, stillCached)

	// Non-revocation error status is NOT cleared on reauth (R2).
	sid, st = gen()
	_, err = svc.ReauthAccount(context.Background(), otherErrID, AntigravityReauthInput{SessionID: sid, Code: "c", State: st})
	require.NoError(t, err)
	require.Equal(t, StatusError, repo.accounts[otherErrID].Status)
	require.Equal(t, "admin manual pause reason", repo.accounts[otherErrID].ErrorMessage)
}

func TestAntigravityRefreshNeedsRefreshAndB7Matrix(t *testing.T) {
	defer domain.SetAntigravitySwitches(domain.AntigravitySwitches{})
	domain.SetAntigravitySwitches(domain.AntigravitySwitches{PlatformEnabled: true, SchedulingEnabled: true})

	fixedNow := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	svc := &AntigravityOAuthService{nowFunc: func() time.Time { return fixedNow }}
	refresher := NewAntigravityTokenRefresher(svc)

	// Missing expires_at -> false.
	require.False(t, refresher.NeedsRefresh(&Account{Credentials: map[string]any{}}, 10*time.Minute))
	// Within 60s minRefreshGap -> false even if expiring soon.
	require.False(t, refresher.NeedsRefresh(&Account{Credentials: map[string]any{
		"expires_at":        fixedNow.Add(30 * time.Second).Format(time.RFC3339),
		"last_refreshed_at": fixedNow.Add(-30 * time.Second).Format(time.RFC3339),
	}}, 10*time.Minute))
	// Short expires_in=600s -> effective window is max(1m, 200s)=200s.
	require.False(t, refresher.NeedsRefresh(&Account{Credentials: map[string]any{
		"expires_at":        fixedNow.Add(5 * time.Minute).Format(time.RFC3339),
		"expires_in":        int64(600),
		"last_refreshed_at": fixedNow.Add(-2 * time.Minute).Format(time.RFC3339),
	}}, 10*time.Minute))
	require.True(t, refresher.NeedsRefresh(&Account{Credentials: map[string]any{
		"expires_at":        fixedNow.Add(2 * time.Minute).Format(time.RFC3339),
		"expires_in":        int64(600),
		"last_refreshed_at": fixedNow.Add(-2 * time.Minute).Format(time.RFC3339),
	}}, 10*time.Minute))

	// B7 matrix through TokenRefreshService.refreshAntigravityWithRetry.
	makeAcc := func(id int64) *Account {
		return &Account{
			ID:       id,
			Platform: PlatformAntigravity,
			Type:     AccountTypeOAuth,
			Status:   StatusActive,
			Credentials: map[string]any{
				AntigravityAccountMarkerKey: true,
				"refresh_token":             "rt-1",
				"expires_at":                fixedNow.Add(2 * time.Minute).Format(time.RFC3339),
				"_token_version":            int64(1),
			},
		}
	}
	cases := []struct {
		name           string
		configured     bool
		lockErr        error
		refreshErr     error
		wantSkip       bool
		wantSetError   bool
		wantTempSet    bool
		wantErrPrefix  string
		wantTempPrefix string
	}{
		{name: "missing secret skips silently", configured: false, wantSkip: true},
		{name: "lock unavailable no error/temp", configured: true, lockErr: errors.New("redis down")},
		{name: "client config error no error/temp", configured: true, refreshErr: &antigravity.OAuthError{Kind: antigravity.ErrKindClientConfig, OAuthCode: "invalid_client"}},
		{name: "canceled no error/temp", configured: true, refreshErr: &antigravity.OAuthError{Kind: antigravity.ErrKindCanceled}},
		{name: "revoked sets error with R2 prefix", configured: true, refreshErr: &antigravity.OAuthError{Kind: antigravity.ErrKindAccountAuthRevoked, SafeMessage: "revoked"}, wantSetError: true, wantErrPrefix: AntigravityRevokedErrorPrefix},
		{name: "transient sets temp_unsched with R2 prefix", configured: true, refreshErr: &antigravity.OAuthError{Kind: antigravity.ErrKindTransient, HTTPStatus: 502}, wantTempSet: true, wantTempPrefix: AntigravityTempUnschedReasonPrefix},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := newAgyFakeAccountRepo()
			acc := makeAcc(10)
			repo.accounts[10] = acc
			tcCache := newAgyFakeTokenCache()
			tcCache.lockErr = tc.lockErr
			agySvc := NewAntigravityOAuthService(repo, nil, nil, nil, tcCache, NewCompositeTokenCacheInvalidator(tcCache), &agyFakeTempUnschedCache{}, &config.Config{})
			agySvc.nowFunc = func() time.Time { return fixedNow }
			agySvc.SetClientForTest(&agyFakeClient{
				clientID:   "cid",
				configured: tc.configured,
				refreshFn: func(context.Context, string, string) (*antigravity.TokenResponse, error) {
					return nil, tc.refreshErr
				},
			})
			trs := NewTokenRefreshService(repo, nil, nil, nil, nil, &config.Config{
				TokenRefresh: config.TokenRefreshConfig{MaxRetries: 1, RetryBackoffSeconds: 0},
			}, nil)
			trs.SetAntigravityOAuthService(agySvc)

			err := trs.refreshAntigravityWithRetry(context.Background(), acc)
			if tc.wantSkip {
				require.ErrorIs(t, err, errRefreshSkipped)
			}
			if tc.wantSetError {
				stored := repo.accounts[10]
				require.Equal(t, StatusError, stored.Status)
				require.True(t, strings.HasPrefix(stored.ErrorMessage, tc.wantErrPrefix))
			} else {
				stored := repo.accounts[10]
				require.NotEqual(t, StatusError, stored.Status)
				require.Empty(t, stored.ErrorMessage)
			}
			if tc.wantTempSet {
				stored := repo.accounts[10]
				require.NotNil(t, stored.TempUnschedulableUntil)
				require.True(t, strings.HasPrefix(stored.TempUnschedulableReason, tc.wantTempPrefix))
			} else {
				stored := repo.accounts[10]
				require.Nil(t, stored.TempUnschedulableUntil)
				require.Empty(t, stored.TempUnschedulableReason)
			}
		})
	}
}

func TestAntigravityConnectionTestAndUsageService(t *testing.T) {
	defer domain.SetAntigravitySwitches(domain.AntigravitySwitches{})
	domain.SetAntigravitySwitches(domain.AntigravitySwitches{PlatformEnabled: true})
	gin.SetMode(gin.TestMode)

	repo := newAgyFakeAccountRepo()
	repo.accounts[1] = &Account{
		ID:       1,
		Platform: PlatformAntigravity,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			AntigravityAccountMarkerKey: true,
			"access_token":              "valid-at",
			"expires_at":                time.Now().Add(time.Hour).Format(time.RFC3339),
			"_token_version":            int64(1),
		},
	}
	repo.accounts[2] = &Account{
		ID:       2,
		Platform: PlatformAntigravity,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			AntigravityAccountMarkerKey: true,
			"access_token":              "expired-at",
			"expires_at":                time.Now().Add(-time.Minute).Format(time.RFC3339),
		},
	}
	repo.accounts[3] = &Account{
		ID:          3,
		Platform:    PlatformAntigravity,
		Type:        AccountTypeOAuth,
		Credentials: map[string]any{"access_token": "legacy"},
	}

	var quotaCalls atomic.Int32
	zero := 0.0
	agySvc := NewAntigravityOAuthService(repo, nil, nil, nil, newAgyFakeTokenCache(), nil, nil, &config.Config{})
	agySvc.SetClientForTest(&agyFakeClient{
		configured: true,
		loadAssistFn: func(context.Context, string, string) (*antigravity.LoadCodeAssistResponse, error) {
			return &antigravity.LoadCodeAssistResponse{
				CloudAICompanionProject: "proj-test",
				PaidTier:                &antigravity.TierInfo{ID: "pro", Name: "Pro"},
			}, nil
		},
		quotaFn: func(ctx context.Context, _ string, _ string, _ string) (*antigravity.QuotaSummaryResponse, error) {
			quotaCalls.Add(1)
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return &antigravity.QuotaSummaryResponse{
				Description: "ok",
				Groups: []antigravity.QuotaGroup{{
					DisplayName: "Group",
					Buckets: []antigravity.QuotaBucket{
						{BucketID: "b0", DisplayName: "Zero", ResetTime: time.Now().Add(10 * time.Minute).UTC().Format(time.RFC3339), RemainingFraction: &zero},
						{BucketID: "bnil", DisplayName: "Unknown"},
					},
				}},
			}, nil
		},
	})

	testSvc := NewAccountTestService(repo, nil, &config.Config{})
	testSvc.SetAntigravityOAuthService(agySvc)

	// Valid account succeeds with SSE test_start -> content -> test_complete.
	res, err := testSvc.RunTestBackground(context.Background(), 1, "")
	require.NoError(t, err)
	require.Equal(t, "success", res.Status)
	require.Contains(t, res.ResponseText, "tier=Pro")

	// Expired token fails without implicit refresh (I15).
	res, err = testSvc.RunTestBackground(context.Background(), 2, "")
	require.NoError(t, err)
	require.Equal(t, "failed", res.Status)
	require.Contains(t, res.ErrorMessage, "expired")

	// Legacy unmarked row fails.
	res, err = testSvc.RunTestBackground(context.Background(), 3, "")
	require.NoError(t, err)
	require.Equal(t, "failed", res.Status)

	// Usage service: passive reads DB only (0 upstream), legacy rejected, active caches by _token_version and persists sanitized snapshot.
	usageCache := NewUsageCache()
	usageSvc := NewAccountUsageService(repo, nil, nil, usageCache, nil)
	usageSvc.SetAntigravityOAuthService(agySvc)

	// Switch off: passive usage still enforces ErrPlatformRetired.
	domain.SetAntigravitySwitches(domain.AntigravitySwitches{})
	_, err = usageSvc.GetPassiveUsage(context.Background(), 1)
	require.ErrorIs(t, err, ErrPlatformRetired)
	domain.SetAntigravitySwitches(domain.AntigravitySwitches{PlatformEnabled: true})

	// Legacy unmarked row rejected for both passive and active.
	_, err = usageSvc.GetPassiveUsage(context.Background(), 3)
	require.ErrorIs(t, err, ErrAntigravityAccountNotManageable)
	_, err = usageSvc.GetUsage(context.Background(), 3)
	require.ErrorIs(t, err, ErrAntigravityAccountNotManageable)

	// No snapshot yet: passive returns Source="passive", Antigravity=nil, 0 upstream calls.
	passiveEmpty, err := usageSvc.GetPassiveUsage(context.Background(), 1)
	require.NoError(t, err)
	require.Equal(t, "passive", passiveEmpty.Source)
	require.Nil(t, passiveEmpty.Antigravity)
	require.Equal(t, int32(0), quotaCalls.Load())

	// Canceled context must NOT negative-cache or persist snapshot.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = usageSvc.GetUsage(canceledCtx, 1)
	require.Error(t, err)
	_, poisoned := usageCache.antigravityCache.Load("1:1")
	require.False(t, poisoned)
	require.NotContains(t, repo.accounts[1].Extra, passiveUsageAntigravityQuotaKey)

	// First live query populates cache AND persists sanitized passive_usage_antigravity_* snapshot.
	info1, err := usageSvc.GetUsage(context.Background(), 1)
	require.NoError(t, err)
	require.Equal(t, "active", info1.Source)
	require.NotNil(t, info1.Antigravity)
	require.Equal(t, 0.0, *info1.Antigravity.Groups[0].Buckets[0].RemainingFraction)
	require.Equal(t, 100.0, *info1.Antigravity.Groups[0].Buckets[0].Utilization)
	require.NotNil(t, info1.Antigravity.Groups[0].Buckets[0].RemainingSeconds)
	require.Nil(t, info1.Antigravity.Groups[0].Buckets[1].RemainingFraction)

	require.Contains(t, repo.accounts[1].Extra, passiveUsageAntigravityQuotaKey)
	require.Contains(t, repo.accounts[1].Extra, passiveUsageAntigravitySampledAtKey)
	require.Equal(t, int64(1), repo.accounts[1].Extra[passiveUsageAntigravityTokenVersionKey])
	persistedMap, ok := repo.accounts[1].Extra[passiveUsageAntigravityQuotaKey].(map[string]any)
	require.True(t, ok)
	groups := persistedMap["groups"].([]any)
	buckets := groups[0].(map[string]any)["buckets"].([]any)
	b0 := buckets[0].(map[string]any)
	require.Equal(t, 100.0, b0["utilization"])
	require.NotContains(t, b0, "remaining_fraction")
	require.NotContains(t, b0, "remaining_seconds")
	require.NotContains(t, persistedMap, "access_token")
	require.NotContains(t, persistedMap, "email")

	// Passive read serves persisted snapshot with recomputed RemainingSeconds and 0 upstream calls.
	callsBeforePassive := quotaCalls.Load()
	passiveHit, err := usageSvc.GetPassiveUsage(context.Background(), 1)
	require.NoError(t, err)
	require.Equal(t, "passive", passiveHit.Source)
	require.NotNil(t, passiveHit.UpdatedAt)
	require.NotNil(t, passiveHit.Antigravity)
	require.Equal(t, 100.0, *passiveHit.Antigravity.Groups[0].Buckets[0].Utilization)
	require.NotNil(t, passiveHit.Antigravity.Groups[0].Buckets[0].RemainingSeconds)
	require.Greater(t, *passiveHit.Antigravity.Groups[0].Buckets[0].RemainingSeconds, 0)
	require.Nil(t, passiveHit.Antigravity.Groups[0].Buckets[1].Utilization)
	require.Equal(t, callsBeforePassive, quotaCalls.Load(), "passive usage must never call upstream Google")

	// Second active query hits cache without extra call.
	info2, err := usageSvc.GetUsage(context.Background(), 1)
	require.NoError(t, err)
	require.Equal(t, info1.UpdatedAt, info2.UpdatedAt)
	require.Equal(t, int32(2), quotaCalls.Load(), "canceled + 1 cached live call")

	// Routine OAuth token refresh bumps _token_version without changing _auth_version:
	// passive DB snapshot is retained (no fallback to empty "Query"), while the active
	// memory cache remains isolated by _token_version so an explicit query fetches fresh.
	repo.accounts[1].Credentials["_token_version"] = int64(2)
	passiveAfterRefresh, err := usageSvc.GetPassiveUsage(context.Background(), 1)
	require.NoError(t, err)
	require.Equal(t, "passive", passiveAfterRefresh.Source)
	require.NotNil(t, passiveAfterRefresh.UpdatedAt)
	require.NotNil(t, passiveAfterRefresh.Antigravity, "passive snapshot must survive routine _token_version refresh")
	require.Equal(t, 100.0, *passiveAfterRefresh.Antigravity.Groups[0].Buckets[0].Utilization)
	require.Equal(t, int32(2), quotaCalls.Load())

	_, err = usageSvc.GetUsage(context.Background(), 1)
	require.NoError(t, err)
	require.Equal(t, int32(3), quotaCalls.Load())
	require.Equal(t, int64(2), repo.accounts[1].Extra[passiveUsageAntigravityTokenVersionKey])

	// Reauthorization bumps _auth_version: even if a stale cross-instance in-flight
	// query subsequently writes an older snapshot with the old _auth_version, passive
	// reads must refuse to display quota belonging to the previous authorization.
	repo.accounts[1].Credentials[antigravityAuthVersionCredentialKey] = int64(10)
	passiveAfterReauthRace, err := usageSvc.GetPassiveUsage(context.Background(), 1)
	require.NoError(t, err)
	require.Equal(t, "passive", passiveAfterReauthRace.Source)
	require.Nil(t, passiveAfterReauthRace.Antigravity, "stale snapshot from previous _auth_version must not be reused after reauth")
	require.Equal(t, int32(3), quotaCalls.Load())

	// A fresh active query under the new _auth_version persists and is served passively,
	// and survives subsequent routine token refreshes.
	repo.accounts[1].Credentials["_token_version"] = int64(10)
	_, err = usageSvc.GetUsage(context.Background(), 1)
	require.NoError(t, err)
	require.Equal(t, int32(4), quotaCalls.Load())
	require.Equal(t, int64(10), repo.accounts[1].Extra[passiveUsageAntigravityAuthVersionKey])

	repo.accounts[1].Credentials["_token_version"] = int64(11)
	passiveNewAuthAfterRefresh, err := usageSvc.GetPassiveUsage(context.Background(), 1)
	require.NoError(t, err)
	require.NotNil(t, passiveNewAuthAfterRefresh.Antigravity)
	require.Equal(t, int32(4), quotaCalls.Load())

	// Explicit snapshot removal (reauthorization or ClearQuotaSnapshot) clears passive readout.
	delete(repo.accounts[1].Extra, passiveUsageAntigravityQuotaKey)
	delete(repo.accounts[1].Extra, passiveUsageAntigravitySampledAtKey)
	delete(repo.accounts[1].Extra, passiveUsageAntigravityTokenVersionKey)
	delete(repo.accounts[1].Extra, passiveUsageAntigravityAuthVersionKey)
	passiveCleared, err := usageSvc.GetPassiveUsage(context.Background(), 1)
	require.NoError(t, err)
	require.Equal(t, "passive", passiveCleared.Source)
	require.Nil(t, passiveCleared.Antigravity)
	require.Equal(t, int32(4), quotaCalls.Load())
}

func TestAntigravityAdminAndAccountServiceR1Protections(t *testing.T) {
	defer domain.SetAntigravitySwitches(domain.AntigravitySwitches{})
	domain.SetAntigravitySwitches(domain.AntigravitySwitches{PlatformEnabled: true})

	repo := newAgyFakeAccountRepo()
	repo.accounts[1] = &Account{
		ID:       1,
		Name:     "agy-1",
		Platform: PlatformAntigravity,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			AntigravityAccountMarkerKey: true,
			"access_token":              "latest-at",
			"_token_version":            int64(99),
		},
		Extra: map[string]any{
			antigravity.ExtraKeyGoogleID:  "gid-1",
			antigravity.ExtraKeyEmail:     "e@example.com",
			antigravity.ExtraKeyProjectID: "proj-1",
			"notes_flag":                  "old",
		},
	}
	repo.accounts[2] = &Account{
		ID:          2,
		Platform:    PlatformAntigravity,
		Type:        AccountTypeOAuth,
		Credentials: map[string]any{"access_token": "legacy"},
	}
	groups := &agyFakeGroupRepo{groups: map[int64]*Group{
		10: {ID: 10, Platform: PlatformAntigravity},
		20: {ID: 20, Platform: PlatformAnthropic},
		30: {ID: 30, Platform: PlatformAntigravity, MarketTier: true},
		35: {ID: 35, Platform: PlatformAntigravity, MarketTier: true, MarketPricing: MarketPricingAsk},
		40: {ID: 40, Platform: PlatformAntigravity, IsExclusive: true, SubscriptionType: SubscriptionTypeStandard, HostedUsageEnabled: true},
	}}

	adminSvc := &adminServiceImpl{accountRepo: repo, groupRepo: groups}
	accSvc := NewAccountService(repo, groups)

	// Reject credentials writes (even empty map).
	_, err := adminSvc.UpdateAccount(context.Background(), 1, &UpdateAccountInput{Credentials: map[string]any{}})
	require.ErrorIs(t, err, ErrAntigravityCredentialsManagedByOAuth)

	emptyCreds := map[string]any{}
	_, err = accSvc.Update(context.Background(), 1, UpdateAccountRequest{Credentials: &emptyCreds})
	require.Error(t, err)
	require.ErrorIs(t, err, ErrAntigravityCredentialsManagedByOAuth)

	// Reject historical unmarked account.
	_, err = adminSvc.SetAccountSchedulable(context.Background(), 2, true)
	require.ErrorIs(t, err, ErrAntigravityAccountNotManageable)

	// Reject type change and bad groups.
	_, err = adminSvc.UpdateAccount(context.Background(), 1, &UpdateAccountInput{Type: AccountTypeAPIKey})
	require.ErrorIs(t, err, ErrAntigravityTypeImmutable)
	badGroups := []int64{20}
	_, err = adminSvc.UpdateAccount(context.Background(), 1, &UpdateAccountInput{GroupIDs: &badGroups})
	require.ErrorIs(t, err, ErrAntigravityGroupInvalid)
	// Fixed market tier binding is allowed; ask tier admin membership is still rejected.
	marketGroups := []int64{30}
	_, err = adminSvc.UpdateAccount(context.Background(), 1, &UpdateAccountInput{GroupIDs: &marketGroups})
	require.NoError(t, err)
	require.Equal(t, []int64{30}, repo.accounts[1].GroupIDs)
	askMarketGroups := []int64{35}
	_, err = adminSvc.UpdateAccount(context.Background(), 1, &UpdateAccountInput{GroupIDs: &askMarketGroups})
	require.ErrorIs(t, err, ErrMarketAskAdminMemberForbidden)

	// Hosted Antigravity group binding is allowed.
	hostedGroups := []int64{40}
	_, err = adminSvc.UpdateAccount(context.Background(), 1, &UpdateAccountInput{GroupIDs: &hostedGroups})
	require.NoError(t, err)
	require.Equal(t, []int64{40}, repo.accounts[1].GroupIDs)

	// Ordinary edit preserves locked credentials and OAuth-owned extra keys (R1).
	_, err = adminSvc.UpdateAccount(context.Background(), 1, &UpdateAccountInput{
		Name: "agy-renamed",
		Extra: map[string]any{
			antigravity.ExtraKeyEmail: "spoofed@example.com",
			"notes_flag":              "new",
		},
	})
	require.NoError(t, err)
	after := repo.accounts[1]
	require.Equal(t, "agy-renamed", after.Name)
	require.Equal(t, "latest-at", after.Credentials["access_token"])
	require.Equal(t, int64(99), after.GetCredentialAsInt64("_token_version"))
	require.Equal(t, "e@example.com", after.Extra[antigravity.ExtraKeyEmail])
	require.Equal(t, "gid-1", after.Extra[antigravity.ExtraKeyGoogleID])
	require.Equal(t, "new", after.Extra["notes_flag"])

	// Bulk update rejects whole batch when credentials are supplied for antigravity.
	_, err = adminSvc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{
		AccountIDs:  []int64{1},
		Credentials: map[string]any{"access_token": "x"},
	})
	require.ErrorIs(t, err, ErrAntigravityCredentialsManagedByOAuth)
	require.Equal(t, 0, repo.bulkUpdateCalls)

	// Bulk update strips OAuth-owned extra keys before persisting.
	_, err = adminSvc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{
		AccountIDs: []int64{1},
		Extra: map[string]any{
			antigravity.ExtraKeyGoogleID: "spoof",
			"custom":                     "ok",
		},
	})
	require.NoError(t, err)
	_, hasSpoof := repo.lastBulkUpdate.Extra[antigravity.ExtraKeyGoogleID]
	require.False(t, hasSpoof)
	require.Equal(t, "ok", repo.lastBulkUpdate.Extra["custom"])

	// CopyAccountsFromGroupIDs filter keeps only marked oauth antigravity rows.
	filtered, err := adminSvc.filterManageableAntigravityAccountIDs(context.Background(), []int64{1, 2})
	require.NoError(t, err)
	require.Equal(t, []int64{1}, filtered)
}

func TestAntigravityReviewBlockersB1B2B4AndHardening(t *testing.T) {
	defer domain.SetAntigravitySwitches(domain.AntigravitySwitches{})
	domain.SetAntigravitySwitches(domain.AntigravitySwitches{PlatformEnabled: true, SchedulingEnabled: true})
	fixedNow := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

	// S1: GenerateAuthURL checks client_secret before writing to Redis.
	t.Run("S1 generate-auth-url fails closed without secret", func(t *testing.T) {
		store := newAgyFakeSessionStore()
		svc := NewAntigravityOAuthService(newAgyFakeAccountRepo(), nil, nil, store, newAgyFakeTokenCache(), nil, nil, &config.Config{})
		_, err := svc.GenerateAuthURL(context.Background(), nil)
		require.ErrorIs(t, err, ErrAntigravityOAuthNotConfigured)
		require.Empty(t, store.sessions)
	})

	// N2: CreateAccountFromOAuth rejects gid <= 0 instead of dropping it.
	t.Run("N2 rejects non-positive group id", func(t *testing.T) {
		svc := NewAntigravityOAuthService(newAgyFakeAccountRepo(), &agyFakeGroupRepo{}, nil, newAgyFakeSessionStore(), newAgyFakeTokenCache(), nil, nil, &config.Config{})
		svc.SetClientForTest(&agyFakeClient{clientID: "cid", configured: true})
		_, err := svc.CreateAccountFromOAuth(context.Background(), AntigravityCreateFromOAuthInput{
			SessionID: "s", Code: "c", State: "st", GroupIDs: []int64{0},
		})
		require.ErrorIs(t, err, ErrGroupNotFound)
	})

	// B1: V1 revocation / retry exhaustion racing with V2 reauth never corrupts V2.
	t.Run("B1 version-guarded revoke and temp_unsched", func(t *testing.T) {
		repo := newAgyFakeAccountRepo()
		repo.accounts[1] = &Account{
			ID:       1,
			Platform: PlatformAntigravity,
			Type:     AccountTypeOAuth,
			Status:   StatusActive,
			Credentials: map[string]any{
				AntigravityAccountMarkerKey: true,
				"refresh_token":             "rt-v1",
				"expires_at":                fixedNow.Add(time.Minute).Format(time.RFC3339),
				"_token_version":            float64(100), // JSON float64 compatibility
			},
		}
		repo.updateLockedHook = func(a *Account) {
			// Simulate concurrent V2 reauth committing before V1 failure writes.
			a.Credentials["_token_version"] = int64(200)
			a.Credentials["access_token"] = "v2-at"
		}
		tc := newAgyFakeTokenCache()
		svc := NewAntigravityOAuthService(repo, nil, nil, nil, tc, nil, nil, &config.Config{})
		svc.nowFunc = func() time.Time { return fixedNow }
		svc.SetClientForTest(&agyFakeClient{
			clientID:   "cid",
			configured: true,
			refreshFn: func(context.Context, string, string) (*antigravity.TokenResponse, error) {
				return nil, &antigravity.OAuthError{Kind: antigravity.ErrKindAccountAuthRevoked, SafeMessage: "revoked"}
			},
		})
		trs := NewTokenRefreshService(repo, nil, nil, nil, nil, &config.Config{
			TokenRefresh: config.TokenRefreshConfig{MaxRetries: 1},
		}, nil)
		trs.SetAntigravityOAuthService(svc)

		err := trs.refreshAntigravityWithRetry(context.Background(), repo.accounts[1])
		require.Error(t, err)
		require.Equal(t, StatusActive, repo.accounts[1].Status)
		require.Empty(t, repo.accounts[1].ErrorMessage)

		// Transient retry exhaustion also skips when V2 replaced V1.
		svc.SetClientForTest(&agyFakeClient{
			clientID:   "cid",
			configured: true,
			refreshFn: func(context.Context, string, string) (*antigravity.TokenResponse, error) {
				return nil, &antigravity.OAuthError{Kind: antigravity.ErrKindTransient, HTTPStatus: 502}
			},
		})
		err = trs.refreshAntigravityWithRetry(context.Background(), repo.accounts[1])
		require.Error(t, err)
		require.Nil(t, repo.accounts[1].TempUnschedulableUntil)
		require.Empty(t, repo.accounts[1].TempUnschedulableReason)
	})

	// B2: Inline recovery checks locked latest row; concurrent foreign reason survives and skips Redis delete.
	t.Run("B2 inline recovery preserves foreign temp_unsched reason", func(t *testing.T) {
		repo := newAgyFakeAccountRepo()
		until := fixedNow.Add(10 * time.Minute)
		repo.accounts[1] = &Account{
			ID:                      1,
			Platform:                PlatformAntigravity,
			Type:                    AccountTypeOAuth,
			Status:                  StatusActive,
			TempUnschedulableUntil:  &until,
			TempUnschedulableReason: AntigravityTempUnschedReasonPrefix + "transient",
			Credentials: map[string]any{
				AntigravityAccountMarkerKey: true,
				"refresh_token":             "rt-1",
				"expires_at":                fixedNow.Add(time.Minute).Format(time.RFC3339),
				"_token_version":            float64(50),
			},
		}
		repo.updateLockedHook = func(a *Account) {
			a.TempUnschedulableReason = "admin_manual_cooldown"
		}
		tempCache := &agyFakeTempUnschedCache{}
		svc := NewAntigravityOAuthService(repo, nil, nil, nil, newAgyFakeTokenCache(), nil, tempCache, &config.Config{})
		svc.nowFunc = func() time.Time { return fixedNow }
		svc.SetClientForTest(&agyFakeClient{
			clientID:   "cid",
			configured: true,
			refreshFn: func(context.Context, string, string) (*antigravity.TokenResponse, error) {
				return &antigravity.TokenResponse{AccessToken: "at-new", ExpiresIn: 3600}, nil
			},
		})
		res, err := svc.RefreshAccount(context.Background(), 1, AntigravityRefreshBackground)
		require.NoError(t, err)
		require.Equal(t, AntigravityRefreshOutcomeRefreshed, res.Outcome)
		require.Equal(t, "admin_manual_cooldown", repo.accounts[1].TempUnschedulableReason)
		require.NotNil(t, repo.accounts[1].TempUnschedulableUntil)
		require.Empty(t, tempCache.deleted)
		require.Greater(t, repo.accounts[1].GetCredentialAsInt64("_token_version"), int64(50))

		// When row still carries our own prefix, DB clears it AND Redis cache is deleted.
		repo.updateLockedHook = nil
		repo.accounts[1].TempUnschedulableReason = AntigravityTempUnschedReasonPrefix + "transient"
		repo.accounts[1].Credentials["last_refreshed_at"] = fixedNow.Add(-5 * time.Minute).Format(time.RFC3339Nano)
		repo.accounts[1].Credentials["expires_at"] = fixedNow.Add(time.Minute).Format(time.RFC3339)
		_, err = svc.RefreshAccount(context.Background(), 1, AntigravityRefreshBackground)
		require.NoError(t, err)
		require.Nil(t, repo.accounts[1].TempUnschedulableUntil)
		require.Empty(t, repo.accounts[1].TempUnschedulableReason)
		require.Equal(t, []int64{1}, tempCache.deleted)
	})

	// B4: AccountService.UpdateStatus uses row lock and rejects legacy rows.
	t.Run("B4 UpdateStatus preserves concurrent refresh and rejects legacy", func(t *testing.T) {
		repo := newAgyFakeAccountRepo()
		repo.accounts[1] = &Account{
			ID: 1, Platform: PlatformAntigravity, Type: AccountTypeOAuth, Status: StatusActive,
			Credentials: map[string]any{AntigravityAccountMarkerKey: true, "access_token": "v1", "_token_version": int64(1)},
		}
		repo.accounts[2] = &Account{
			ID: 2, Platform: PlatformAntigravity, Type: AccountTypeOAuth, Status: StatusActive,
			Credentials: map[string]any{"access_token": "legacy"},
		}
		repo.updateLockedHook = func(a *Account) {
			if a.ID == 1 {
				a.Credentials["access_token"] = "v2-refreshed"
				a.Credentials["_token_version"] = int64(2)
			}
		}
		accSvc := NewAccountService(repo, nil)
		require.NoError(t, accSvc.UpdateStatus(context.Background(), 1, StatusDisabled, "paused"))
		require.Equal(t, StatusDisabled, repo.accounts[1].Status)
		require.Equal(t, "v2-refreshed", repo.accounts[1].Credentials["access_token"])
		require.Equal(t, int64(2), repo.accounts[1].GetCredentialAsInt64("_token_version"))

		err := accSvc.UpdateStatus(context.Background(), 2, StatusDisabled, "x")
		require.ErrorIs(t, err, ErrAntigravityAccountNotManageable)
	})

	// S4: DB read failure under lock returns ErrAntigravityDBReadFailed and never retries/temp_unsched.
	t.Run("S4 DB read failure skipped without temp_unsched", func(t *testing.T) {
		repo := newAgyFakeAccountRepo()
		repo.getByIDErr = errors.New("db hiccup")
		svc := NewAntigravityOAuthService(repo, nil, nil, nil, newAgyFakeTokenCache(), nil, nil, &config.Config{})
		svc.SetClientForTest(&agyFakeClient{clientID: "cid", configured: true})
		trs := NewTokenRefreshService(repo, nil, nil, nil, nil, &config.Config{
			TokenRefresh: config.TokenRefreshConfig{MaxRetries: 2},
		}, nil)
		trs.SetAntigravityOAuthService(svc)
		err := trs.refreshAntigravityWithRetry(context.Background(), &Account{ID: 9, Platform: PlatformAntigravity})
		require.ErrorIs(t, err, ErrAntigravityDBReadFailed)
		require.Empty(t, repo.setErrorCalls)
		require.Empty(t, repo.setTempCalls)
	})

	// S6: UsageCache evicts old version keys for same account and sweeps expired entries when full.
	t.Run("S6 usage cache eviction and sweep", func(t *testing.T) {
		uc := NewUsageCache()
		now := time.Now()
		uc.storeAntigravityCacheEntry(42, "42:1", &antigravityUsageCache{info: &AntigravityQuotaInfo{}, timestamp: now}, now)
		uc.storeAntigravityCacheEntry(42, "42:2", &antigravityUsageCache{info: &AntigravityQuotaInfo{}, timestamp: now}, now)
		_, oldExists := uc.antigravityCache.Load("42:1")
		_, newExists := uc.antigravityCache.Load("42:2")
		require.False(t, oldExists)
		require.True(t, newExists)

		expiredTime := now.Add(-apiCacheTTL - time.Second)
		for i := 0; i < antigravityMaxCacheEntries; i++ {
			uc.antigravityCache.Store(strings.Repeat("k", 1)+string(rune(i+1000))+":1", &antigravityUsageCache{info: &AntigravityQuotaInfo{}, timestamp: expiredTime})
		}
		uc.storeAntigravityCacheEntry(99, "99:1", &antigravityUsageCache{info: &AntigravityQuotaInfo{}, timestamp: now}, now)
		remaining := 0
		uc.antigravityCache.Range(func(_, _ any) bool { remaining++; return true })
		require.Less(t, remaining, antigravityMaxCacheEntries)
	})

	// B1 follow-up: disabled / non-OAuth-error account stays untouched when stale refresh returns invalid_grant.
	t.Run("B1 markRevokedIfVersion preserves admin disabled status", func(t *testing.T) {
		repo := newAgyFakeAccountRepo()
		repo.accounts[1] = &Account{
			ID: 1, Platform: PlatformAntigravity, Type: AccountTypeOAuth, Status: StatusActive,
			Credentials: map[string]any{
				AntigravityAccountMarkerKey: true,
				"refresh_token":             "rt-1",
				"expires_at":                fixedNow.Add(time.Minute).Format(time.RFC3339),
				"_token_version":            int64(10),
			},
		}
		repo.updateLockedHook = func(a *Account) {
			// Admin disables account during upstream call without bumping _token_version.
			a.Status = StatusDisabled
			a.ErrorMessage = "admin disabled"
		}
		svc := NewAntigravityOAuthService(repo, nil, nil, nil, newAgyFakeTokenCache(), nil, nil, &config.Config{})
		svc.nowFunc = func() time.Time { return fixedNow }
		svc.SetClientForTest(&agyFakeClient{
			clientID:   "cid",
			configured: true,
			refreshFn: func(context.Context, string, string) (*antigravity.TokenResponse, error) {
				return nil, &antigravity.OAuthError{Kind: antigravity.ErrKindAccountAuthRevoked, SafeMessage: "revoked"}
			},
		})
		_, err := svc.RefreshAccount(context.Background(), 1, AntigravityRefreshBackground)
		require.Error(t, err)
		require.Equal(t, StatusActive, repo.accounts[1].Status, "UpdateLocked must roll back and not overwrite disabled state")
		require.Empty(t, repo.accounts[1].ErrorMessage)

		// Direct check when stored row is already StatusDisabled (same _token_version).
		repo.updateLockedHook = nil
		repo.accounts[1].Status = StatusDisabled
		repo.accounts[1].ErrorMessage = "admin disabled"
		svc.markRevokedIfVersion(context.Background(), 1, 10, "revoked")
		require.Equal(t, StatusDisabled, repo.accounts[1].Status)
		require.Equal(t, "admin disabled", repo.accounts[1].ErrorMessage)
	})

	// B2 follow-up: active non-OAuth temp_unsched (even shorter than new until) is never overwritten,
	// so a subsequent successful refresh keeps it intact.
	t.Run("B2 MarkTempUnschedulableIfVersion preserves shorter active non-OAuth reason", func(t *testing.T) {
		repo := newAgyFakeAccountRepo()
		adminUntil := fixedNow.Add(2 * time.Minute)
		repo.accounts[1] = &Account{
			ID:                      1,
			Platform:                PlatformAntigravity,
			Type:                    AccountTypeOAuth,
			Status:                  StatusActive,
			TempUnschedulableUntil:  &adminUntil,
			TempUnschedulableReason: "admin_manual_hold",
			Credentials: map[string]any{
				AntigravityAccountMarkerKey: true,
				"refresh_token":             "rt-1",
				"expires_at":                fixedNow.Add(time.Minute).Format(time.RFC3339),
				"_token_version":            int64(20),
			},
		}
		tempCache := &agyFakeTempUnschedCache{}
		svc := NewAntigravityOAuthService(repo, nil, nil, nil, newAgyFakeTokenCache(), nil, tempCache, &config.Config{})
		svc.nowFunc = func() time.Time { return fixedNow }

		err := svc.MarkTempUnschedulableIfVersion(context.Background(), 1, 20, fixedNow.Add(10*time.Minute), AntigravityTempUnschedReasonPrefix+"transient")
		require.NoError(t, err)
		require.Equal(t, "admin_manual_hold", repo.accounts[1].TempUnschedulableReason)
		require.True(t, adminUntil.Equal(*repo.accounts[1].TempUnschedulableUntil))

		// Subsequent successful refresh must keep the admin temp_unsched intact and not delete Redis cache.
		svc.SetClientForTest(&agyFakeClient{
			clientID:   "cid",
			configured: true,
			refreshFn: func(context.Context, string, string) (*antigravity.TokenResponse, error) {
				return &antigravity.TokenResponse{AccessToken: "at-new", ExpiresIn: 3600}, nil
			},
		})
		res, err := svc.RefreshAccount(context.Background(), 1, AntigravityRefreshBackground)
		require.NoError(t, err)
		require.Equal(t, AntigravityRefreshOutcomeRefreshed, res.Outcome)
		require.Equal(t, "admin_manual_hold", repo.accounts[1].TempUnschedulableReason)
		require.True(t, adminUntil.Equal(*repo.accounts[1].TempUnschedulableUntil))
		require.Empty(t, tempCache.deleted)
	})
}

func TestAntigravityRetrieveQuotaForAccountProjectID(t *testing.T) {
	orig := domain.CurrentAntigravitySwitches()
	defer domain.SetAntigravitySwitches(orig)
	domain.SetAntigravitySwitches(domain.AntigravitySwitches{PlatformEnabled: true})

	newAccount := func(id int64, extra map[string]any) *Account {
		return &Account{
			ID:       id,
			Platform: PlatformAntigravity,
			Type:     AccountTypeOAuth,
			Credentials: map[string]any{
				AntigravityAccountMarkerKey: true,
				"access_token":              "at-valid",
			},
			Extra: extra,
		}
	}

	t.Run("uses cached project_id without calling LoadCodeAssist", func(t *testing.T) {
		var lcaCalls, quotaCalls atomic.Int32
		var gotProject string
		svc := NewAntigravityOAuthService(nil, nil, nil, nil, nil, nil, nil, &config.Config{})
		svc.SetClientForTest(&agyFakeClient{
			configured: true,
			loadAssistFn: func(context.Context, string, string) (*antigravity.LoadCodeAssistResponse, error) {
				lcaCalls.Add(1)
				return nil, errors.New("should not be called")
			},
			quotaFn: func(_ context.Context, _ string, projectID string, _ string) (*antigravity.QuotaSummaryResponse, error) {
				quotaCalls.Add(1)
				gotProject = projectID
				return &antigravity.QuotaSummaryResponse{Description: "cached"}, nil
			},
		})

		acc := newAccount(1, map[string]any{antigravity.ExtraKeyProjectID: " aicode-consumers "})
		resp, err := svc.RetrieveQuotaForAccount(context.Background(), acc)
		require.NoError(t, err)
		require.Equal(t, "cached", resp.Description)
		require.Equal(t, int32(0), lcaCalls.Load())
		require.Equal(t, int32(1), quotaCalls.Load())
		require.Equal(t, "aicode-consumers", gotProject)
	})

	t.Run("falls back to LoadCodeAssist when project_id is empty", func(t *testing.T) {
		var lcaCalls, quotaCalls atomic.Int32
		var gotProject string
		svc := NewAntigravityOAuthService(nil, nil, nil, nil, nil, nil, nil, &config.Config{})
		svc.SetClientForTest(&agyFakeClient{
			configured: true,
			loadAssistFn: func(context.Context, string, string) (*antigravity.LoadCodeAssistResponse, error) {
				lcaCalls.Add(1)
				return &antigravity.LoadCodeAssistResponse{CloudAICompanionProject: " discovered-proj "}, nil
			},
			quotaFn: func(_ context.Context, _ string, projectID string, _ string) (*antigravity.QuotaSummaryResponse, error) {
				quotaCalls.Add(1)
				gotProject = projectID
				return &antigravity.QuotaSummaryResponse{Description: "fallback"}, nil
			},
		})

		acc := newAccount(2, map[string]any{antigravity.ExtraKeyProjectID: "   "})
		resp, err := svc.RetrieveQuotaForAccount(context.Background(), acc)
		require.NoError(t, err)
		require.Equal(t, "fallback", resp.Description)
		require.Equal(t, int32(1), lcaCalls.Load())
		require.Equal(t, int32(1), quotaCalls.Load())
		require.Equal(t, "discovered-proj", gotProject)
		// Read-only: must not mutate account.Extra in place.
		require.Equal(t, "   ", acc.Extra[antigravity.ExtraKeyProjectID])
	})

	t.Run("returns LoadCodeAssist error without calling quota summary", func(t *testing.T) {
		var quotaCalls atomic.Int32
		lcaErr := &antigravity.OAuthError{Kind: antigravity.ErrKindTransient, HTTPStatus: 503, RPCStatus: "UNAVAILABLE", SafeMessage: "upstream server error"}
		svc := NewAntigravityOAuthService(nil, nil, nil, nil, nil, nil, nil, &config.Config{})
		svc.SetClientForTest(&agyFakeClient{
			configured: true,
			loadAssistFn: func(context.Context, string, string) (*antigravity.LoadCodeAssistResponse, error) {
				return nil, lcaErr
			},
			quotaFn: func(context.Context, string, string, string) (*antigravity.QuotaSummaryResponse, error) {
				quotaCalls.Add(1)
				return nil, nil
			},
		})

		_, err := svc.RetrieveQuotaForAccount(context.Background(), newAccount(3, nil))
		require.ErrorIs(t, err, lcaErr)
		require.Equal(t, int32(0), quotaCalls.Load())
	})

	t.Run("returns transient error without calling quota summary when LoadCodeAssist returns empty project", func(t *testing.T) {
		var quotaCalls atomic.Int32
		svc := NewAntigravityOAuthService(nil, nil, nil, nil, nil, nil, nil, &config.Config{})
		svc.SetClientForTest(&agyFakeClient{
			configured: true,
			loadAssistFn: func(context.Context, string, string) (*antigravity.LoadCodeAssistResponse, error) {
				return &antigravity.LoadCodeAssistResponse{
					CloudAICompanionProject: "  ",
					CurrentTier:             &antigravity.TierInfo{ID: "free"},
					IneligibleTiers:         []antigravity.IneligibleTier{{ReasonCode: "UNSUPPORTED_LOCATION", TierID: "pro"}},
				}, nil
			},
			quotaFn: func(context.Context, string, string, string) (*antigravity.QuotaSummaryResponse, error) {
				quotaCalls.Add(1)
				return nil, nil
			},
		})

		_, err := svc.RetrieveQuotaForAccount(context.Background(), newAccount(4, nil))
		require.True(t, antigravity.IsOAuthErrorKind(err, antigravity.ErrKindTransient))
		require.Equal(t, int32(0), quotaCalls.Load())
	})

	t.Run("returns transient error without calling quota summary when LoadCodeAssist returns nil", func(t *testing.T) {
		var quotaCalls atomic.Int32
		svc := NewAntigravityOAuthService(nil, nil, nil, nil, nil, nil, nil, &config.Config{})
		svc.SetClientForTest(&agyFakeClient{
			configured: true,
			loadAssistFn: func(context.Context, string, string) (*antigravity.LoadCodeAssistResponse, error) {
				return nil, nil
			},
			quotaFn: func(context.Context, string, string, string) (*antigravity.QuotaSummaryResponse, error) {
				quotaCalls.Add(1)
				return nil, nil
			},
		})

		_, err := svc.RetrieveQuotaForAccount(context.Background(), newAccount(5, nil))
		require.True(t, antigravity.IsOAuthErrorKind(err, antigravity.ErrKindTransient))
		require.Equal(t, int32(0), quotaCalls.Load())
	})

	for _, tc := range []struct {
		name      string
		accountID int64
		cacheKey  string
		lcaErr    error
	}{
		{name: "context.Canceled", accountID: 6, cacheKey: "6:7", lcaErr: context.Canceled},
		{name: "context.DeadlineExceeded", accountID: 7, cacheKey: "7:7", lcaErr: context.DeadlineExceeded},
	} {
		t.Run("propagates "+tc.name+" from LoadCodeAssist without quota call or negative cache", func(t *testing.T) {
			var quotaCalls atomic.Int32
			svc := NewAntigravityOAuthService(nil, nil, nil, nil, nil, nil, nil, &config.Config{})
			svc.SetClientForTest(&agyFakeClient{
				configured: true,
				loadAssistFn: func(context.Context, string, string) (*antigravity.LoadCodeAssistResponse, error) {
					return nil, tc.lcaErr
				},
				quotaFn: func(context.Context, string, string, string) (*antigravity.QuotaSummaryResponse, error) {
					quotaCalls.Add(1)
					return nil, nil
				},
			})

			acc := newAccount(tc.accountID, nil)
			acc.Credentials["_token_version"] = int64(7)
			usageCache := NewUsageCache()
			usageSvc := NewAccountUsageService(nil, nil, nil, usageCache, nil)
			usageSvc.SetAntigravityOAuthService(svc)

			_, err := usageSvc.getAntigravityUsage(context.Background(), acc)
			require.ErrorIs(t, err, tc.lcaErr)
			require.Equal(t, int32(0), quotaCalls.Load())
			_, poisoned := usageCache.antigravityCache.Load(tc.cacheKey)
			require.False(t, poisoned)
		})
	}

	t.Run("collectSafeIneligibleReasons enforces canonical enum allowlist and discards unknown strings", func(t *testing.T) {
		reasons := collectSafeIneligibleReasons([]antigravity.IneligibleTier{
			{ReasonCode: "UNSUPPORTED_LOCATION"},
			{ReasonCode: " free text with user@example.com "},
			{ReasonCode: "UNSUPPORTED_LOCATION"},
			{ReasonCode: " validation_required "},
			{ReasonCode: "secret-token-123"},
			{ReasonCode: "ya29.fake"},
			{ReasonCode: "UNKNOWN_CUSTOM_ENUM"},
			{ReasonCode: ""},
		})
		require.Equal(t, []string{"UNSUPPORTED_LOCATION", "VALIDATION_REQUIRED"}, reasons)
	})
}
