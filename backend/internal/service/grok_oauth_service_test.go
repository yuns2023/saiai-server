//go:build unit

package service

import (
	"context"
	"errors"
	"maps"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/grok"
	"github.com/stretchr/testify/require"
)

type fakeGrokSessionStore struct {
	mu       sync.Mutex
	sessions map[string]*GrokOAuthSession
	lastTTL  map[string]time.Duration
}

func newFakeGrokSessionStore() *fakeGrokSessionStore {
	return &fakeGrokSessionStore{
		sessions: make(map[string]*GrokOAuthSession),
		lastTTL:  make(map[string]time.Duration),
	}
}

func (s *fakeGrokSessionStore) Save(_ context.Context, sessionID string, session *GrokOAuthSession, ttl time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := *session
	s.sessions[sessionID] = &cp
	s.lastTTL[sessionID] = ttl
	return nil
}

func (s *fakeGrokSessionStore) Update(_ context.Context, sessionID string, session *GrokOAuthSession, ttl time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.sessions[sessionID]; !exists {
		return nil
	}
	cp := *session
	s.sessions[sessionID] = &cp
	s.lastTTL[sessionID] = ttl
	return nil
}

func (s *fakeGrokSessionStore) Get(_ context.Context, sessionID string) (*GrokOAuthSession, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.sessions[sessionID]
	if !ok {
		return nil, nil
	}
	cp := *v
	return &cp, nil
}

func (s *fakeGrokSessionStore) Delete(_ context.Context, sessionID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sessions, sessionID)
	return nil
}

type fakeGrokOAuthClient struct {
	startFn   func(ctx context.Context, proxyURL string) (*grok.DeviceCodeResponse, error)
	pollFn    func(ctx context.Context, deviceCode, proxyURL string) (*grok.TokenResponse, error)
	refreshFn func(ctx context.Context, refreshToken, proxyURL string) (*grok.TokenResponse, error)
	subFn     func(ctx context.Context, accessToken, proxyURL string) (*grok.UserSubscriptionResponse, error)
	billingFn func(ctx context.Context, accessToken, proxyURL string) (*grok.BillingResponse, error)
}

func (f *fakeGrokOAuthClient) ClientID() string { return grok.DefaultClientID }
func (f *fakeGrokOAuthClient) StartDeviceCode(ctx context.Context, proxyURL string) (*grok.DeviceCodeResponse, error) {
	return f.startFn(ctx, proxyURL)
}
func (f *fakeGrokOAuthClient) PollDeviceToken(ctx context.Context, deviceCode, proxyURL string) (*grok.TokenResponse, error) {
	return f.pollFn(ctx, deviceCode, proxyURL)
}
func (f *fakeGrokOAuthClient) RefreshToken(ctx context.Context, refreshToken, proxyURL string) (*grok.TokenResponse, error) {
	return f.refreshFn(ctx, refreshToken, proxyURL)
}
func (f *fakeGrokOAuthClient) FetchUserSubscription(ctx context.Context, accessToken, proxyURL string) (*grok.UserSubscriptionResponse, error) {
	return f.subFn(ctx, accessToken, proxyURL)
}
func (f *fakeGrokOAuthClient) FetchBilling(ctx context.Context, accessToken, proxyURL string) (*grok.BillingResponse, error) {
	if f.billingFn == nil {
		return &grok.BillingResponse{Config: &grok.BillingConfig{}}, nil
	}
	return f.billingFn(ctx, accessToken, proxyURL)
}

type fakeGrokAccountRepo struct {
	AccountRepository
	mu              sync.Mutex
	nextID          int64
	accounts        map[int64]*Account
	lastCreateCtxOK bool
}

func newFakeGrokAccountRepo() *fakeGrokAccountRepo {
	return &fakeGrokAccountRepo{nextID: 100, accounts: make(map[int64]*Account)}
}

func (r *fakeGrokAccountRepo) CreateWithGroups(ctx context.Context, account *Account, groupIDs []int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lastCreateCtxOK = IsGrokOAuthCreateContext(ctx)
	r.nextID++
	account.ID = r.nextID
	account.GroupIDs = append([]int64(nil), groupIDs...)
	cp := *account
	cp.Credentials = maps.Clone(account.Credentials)
	cp.Extra = maps.Clone(account.Extra)
	r.accounts[account.ID] = &cp
	return nil
}

func (r *fakeGrokAccountRepo) GetByID(_ context.Context, id int64) (*Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	acc, ok := r.accounts[id]
	if !ok {
		return nil, ErrAccountNotFound
	}
	cp := *acc
	cp.Credentials = maps.Clone(acc.Credentials)
	cp.Extra = maps.Clone(acc.Extra)
	return &cp, nil
}

func (r *fakeGrokAccountRepo) UpdateLocked(ctx context.Context, id int64, fn func(*Account) error) (*Account, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	acc, ok := r.accounts[id]
	if !ok {
		return nil, ErrAccountNotFound
	}
	cp := *acc
	cp.Credentials = maps.Clone(acc.Credentials)
	cp.Extra = maps.Clone(acc.Extra)
	if err := fn(&cp); err != nil {
		return nil, err
	}
	r.accounts[id] = &cp
	out := cp
	out.Credentials = maps.Clone(cp.Credentials)
	out.Extra = maps.Clone(cp.Extra)
	return &out, nil
}

type fakeGrokProxyRepo struct {
	ProxyRepository
	proxies map[int64]*Proxy
	err     error
}

func (r *fakeGrokProxyRepo) GetByID(_ context.Context, id int64) (*Proxy, error) {
	if r.err != nil {
		return nil, r.err
	}
	p, ok := r.proxies[id]
	if !ok {
		return nil, ErrProxyNotFound
	}
	return p, nil
}

type fakeGrokGroupRepo struct {
	GroupRepository
	groups map[int64]*Group
}

func (r *fakeGrokGroupRepo) GetByID(_ context.Context, id int64) (*Group, error) {
	g, ok := r.groups[id]
	if !ok {
		return nil, ErrGroupNotFound
	}
	return g, nil
}

type fakeGrokAPIKeyRepo struct {
	APIKeyRepository
	keys map[int64]*APIKey
}

func (r *fakeGrokAPIKeyRepo) GetByID(_ context.Context, id int64) (*APIKey, error) {
	k, ok := r.keys[id]
	if !ok {
		return nil, ErrAPIKeyNotFound
	}
	return k, nil
}

type fakeGrokTokenCache struct {
	OAuthTokenCache
	mu    sync.Mutex
	locks map[string]string
}

func newFakeGrokTokenCache() *fakeGrokTokenCache {
	return &fakeGrokTokenCache{locks: make(map[string]string)}
}

func (c *fakeGrokTokenCache) AcquireRefreshLock(_ context.Context, key string, _ time.Duration) (string, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, held := c.locks[key]; held {
		return "", false, nil
	}
	c.locks[key] = "tok-1"
	return "tok-1", true, nil
}

func (c *fakeGrokTokenCache) ReleaseRefreshLock(_ context.Context, key, token string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.locks[key] == token {
		delete(c.locks, key)
	}
	return nil
}

type fakeGrokSettingRepo struct {
	SettingRepository
	mu      sync.Mutex
	values  map[string]string
	readErr error
}

func (r *fakeGrokSettingRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.readErr != nil {
		return nil, r.readErr
	}
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if v, ok := r.values[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}

func (r *fakeGrokSettingRepo) SetMultiple(_ context.Context, values map[string]string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.values == nil {
		r.values = map[string]string{}
	}
	for k, v := range values {
		r.values[k] = v
	}
	return nil
}

func TestGrokSwitchService_FailClosedAndCallbacks(t *testing.T) {
	defer domain.SetGrokSwitches(domain.GrokSwitches{})
	domain.SetGrokSwitches(domain.GrokSwitches{})

	repo := &fakeGrokSettingRepo{values: map[string]string{}}
	svc := NewGrokSwitchService(repo, time.Hour)
	defer svc.Stop()

	var schedCalls atomic.Int32
	var visCalls atomic.Int32
	svc.SetOnSchedulingEnabled(func(context.Context) { schedCalls.Add(1) })
	svc.SetOnUserVisibleChanged(func() { visCalls.Add(1) })

	require.NoError(t, svc.Refresh(context.Background()))
	require.False(t, domain.GrokPlatformEnabled())

	tVal := true
	_, err := svc.Update(context.Background(), GrokSwitchesUpdate{
		PlatformEnabled:    &tVal,
		UserVisibleEnabled: &tVal,
		SchedulingEnabled:  &tVal,
	})
	require.NoError(t, err)
	require.True(t, domain.GrokPlatformEnabled())
	require.True(t, domain.GrokUserVisible())
	require.True(t, domain.GrokSchedulingEnabled())
	require.False(t, domain.GrokGatewayEnabled())
	require.Equal(t, int32(1), visCalls.Load())
	require.Eventually(t, func() bool { return schedCalls.Load() >= 1 }, time.Second, 10*time.Millisecond)

	// Read error fails closed and fires user-visible change callback.
	repo.readErr = errors.New("db down")
	require.Error(t, svc.Refresh(context.Background()))
	require.False(t, domain.GrokPlatformEnabled())
	require.False(t, domain.GrokUserVisible())
	require.Equal(t, int32(2), visCalls.Load())
}

func TestGrokOAuthService_DeviceFlowAndAllowlist(t *testing.T) {
	defer domain.SetGrokSwitches(domain.GrokSwitches{})
	domain.SetGrokSwitches(domain.GrokSwitches{PlatformEnabled: true})

	store := newFakeGrokSessionStore()
	accRepo := newFakeGrokAccountRepo()
	grpRepo := &fakeGrokGroupRepo{groups: map[int64]*Group{
		10: {ID: 10, Platform: PlatformGrok},
		20: {ID: 20, Platform: PlatformAnthropic},
	}}
	keyRepo := &fakeGrokAPIKeyRepo{keys: map[int64]*APIKey{
		77: {ID: 77, UserID: 5, Name: "dev-key"},
	}}

	pollAttempt := 0
	client := &fakeGrokOAuthClient{
		startFn: func(context.Context, string) (*grok.DeviceCodeResponse, error) {
			return &grok.DeviceCodeResponse{
				DeviceCode:              "dev-secret-xyz",
				UserCode:                "WXYZ-1234",
				VerificationURI:         "https://accounts.x.ai/oauth2/device",
				VerificationURIComplete: "https://accounts.x.ai/oauth2/device?user_code=WXYZ-1234",
				ExpiresIn:               1800,
				Interval:                5,
			}, nil
		},
		pollFn: func(context.Context, string, string) (*grok.TokenResponse, error) {
			pollAttempt++
			if pollAttempt == 1 {
				return nil, &grok.OAuthError{Kind: grok.ErrKindAuthorizationPending, OAuthCode: "authorization_pending"}
			}
			if pollAttempt == 2 {
				return nil, &grok.OAuthError{Kind: grok.ErrKindSlowDown, OAuthCode: "slow_down"}
			}
			return &grok.TokenResponse{
				AccessToken:  "at-live-1",
				RefreshToken: "rt-live-1",
				ExpiresIn:    21600,
				TokenType:    "Bearer",
			}, nil
		},
		subFn: func(context.Context, string, string) (*grok.UserSubscriptionResponse, error) {
			return &grok.UserSubscriptionResponse{
				UserID:                    "xai_u_42",
				Email:                     "owner@example.com",
				SubscriptionTier:          "GrokPro",
				HasGrokCodeAccess:         true,
				CodingDataRetentionOptOut: true,
			}, nil
		},
	}

	svc := NewGrokOAuthService(accRepo, grpRepo, nil, keyRepo, store, newFakeGrokTokenCache(), nil, nil, &config.Config{})
	svc.SetClientForTest(client)
	clock := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	svc.nowFunc = func() time.Time { return clock }

	dcRes, err := svc.StartDeviceAuthorization(context.Background(), nil)
	require.NoError(t, err)
	require.NotEmpty(t, dcRes.SessionID)
	require.Equal(t, "WXYZ-1234", dcRes.UserCode)

	// Invalid group platform is rejected before consuming session.
	_, err = svc.CreateAccountFromDevice(context.Background(), GrokCreateFromDeviceInput{
		SessionID: dcRes.SessionID,
		GroupIDs:  []int64{20},
	})
	require.ErrorIs(t, err, ErrGrokGroupInvalid)

	// Attempt 1: authorization_pending must NOT delete session.
	_, err = svc.CreateAccountFromDevice(context.Background(), GrokCreateFromDeviceInput{
		SessionID: dcRes.SessionID,
		GroupIDs:  []int64{10},
	})
	require.ErrorIs(t, err, ErrGrokAuthorizationPending)
	sess, _ := store.Get(context.Background(), dcRes.SessionID)
	require.NotNil(t, sess)

	// Advance past initial 5s interval before next upstream poll.
	clock = clock.Add(5 * time.Second)

	// Attempt 2: slow_down must NOT delete session.
	_, err = svc.CreateAccountFromDevice(context.Background(), GrokCreateFromDeviceInput{
		SessionID: dcRes.SessionID,
		GroupIDs:  []int64{10},
	})
	require.ErrorIs(t, err, ErrGrokSlowDown)
	sess, _ = store.Get(context.Background(), dcRes.SessionID)
	require.NotNil(t, sess)

	// Advance past extended 10s interval before final poll.
	clock = clock.Add(10 * time.Second)

	// Attempt 3: succeeds, deletes session, persists grok_v1 + allowlist + rate_multiplier.
	rate := 1.5
	allowOnly := true
	userIDs := []int64{5, 6}
	keyIDs := []int64{77}
	res, err := svc.CreateAccountFromDevice(context.Background(), GrokCreateFromDeviceInput{
		SessionID:        dcRes.SessionID,
		Name:             "SuperGrok #1",
		Concurrency:      8,
		Priority:         10,
		RateMultiplier:   &rate,
		GroupIDs:         []int64{10},
		CarpoolUsersOnly: &allowOnly,
		CarpoolUserIDs:   &userIDs,
		CarpoolAPIKeyIDs: &keyIDs,
	})
	require.NoError(t, err)
	require.True(t, accRepo.lastCreateCtxOK)
	require.Equal(t, PlatformGrok, res.Account.Platform)
	require.Equal(t, AccountTypeOAuth, res.Account.Type)
	require.Equal(t, "GrokPro", res.SubscriptionTier)
	require.Equal(t, "xai_u_42", res.XAIUserID)

	// Session must be deleted after success.
	sess, _ = store.Get(context.Background(), dcRes.SessionID)
	require.Nil(t, sess)

	saved, err := accRepo.GetByID(context.Background(), res.Account.ID)
	require.NoError(t, err)
	require.True(t, HasGrokAccountMarker(saved.Credentials))
	require.Equal(t, "at-live-1", saved.GetCredential("access_token"))
	require.Equal(t, "rt-live-1", saved.GetCredential("refresh_token"))
	require.Greater(t, saved.GetCredentialAsInt64("_token_version"), int64(0))
	require.Greater(t, saved.GetCredentialAsInt64("_auth_version"), int64(0))
	require.Equal(t, true, saved.Extra["claude_oauth_carpool_users_only"])
	require.Equal(t, []int64{5, 6}, saved.CarpoolUserIDs)
	require.Len(t, saved.CarpoolAPIKeys, 1)
	require.Equal(t, int64(77), saved.CarpoolAPIKeys[0].ID)
}

func TestGrokOAuthService_RefreshRotationAndReauth(t *testing.T) {
	defer domain.SetGrokSwitches(domain.GrokSwitches{})
	domain.SetGrokSwitches(domain.GrokSwitches{PlatformEnabled: true, SchedulingEnabled: true})

	store := newFakeGrokSessionStore()
	accRepo := newFakeGrokAccountRepo()
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)

	accRepo.accounts[1] = &Account{
		ID:       1,
		Name:     "grok-1",
		Platform: PlatformGrok,
		Type:     AccountTypeOAuth,
		Status:   StatusActive,
		Credentials: map[string]any{
			GrokAccountMarkerKey: true,
			"access_token":       "old-at",
			"refresh_token":      "old-rt",
			"expires_at":         now.Add(15 * time.Minute).Format(time.RFC3339),
			"expires_in":         int64(21600),
			"_token_version":     int64(100),
			"_auth_version":      int64(50),
		},
		Extra: map[string]any{
			grok.ExtraKeyXAIUserID: "xai_u_1",
		},
	}

	client := &fakeGrokOAuthClient{
		refreshFn: func(_ context.Context, rt, _ string) (*grok.TokenResponse, error) {
			require.Equal(t, "old-rt", rt)
			return &grok.TokenResponse{
				AccessToken:  "new-at",
				RefreshToken: "rotated-rt",
				ExpiresIn:    21600,
			}, nil
		},
		subFn: func(_ context.Context, at, _ string) (*grok.UserSubscriptionResponse, error) {
			require.Equal(t, "new-at", at)
			return &grok.UserSubscriptionResponse{
				UserID:            "xai_u_1",
				SubscriptionTier:  "GrokPro",
				HasGrokCodeAccess: true,
			}, nil
		},
	}

	svc := NewGrokOAuthService(accRepo, nil, nil, nil, store, newFakeGrokTokenCache(), nil, nil, &config.Config{})
	svc.SetClientForTest(client)
	svc.nowFunc = func() time.Time { return now }

	// NeedsRefresh: 15m left < 30m window -> true.
	refresher := NewGrokTokenRefresher(svc)
	require.True(t, refresher.CanRefresh(accRepo.accounts[1]))
	require.True(t, refresher.NeedsRefresh(accRepo.accounts[1], 0))

	// Refresh rotates RT, bumps _token_version, preserves _auth_version.
	rfRes, err := svc.RefreshAccount(context.Background(), 1, GrokRefreshBackground)
	require.NoError(t, err)
	require.Equal(t, GrokRefreshOutcomeRefreshed, rfRes.Outcome)
	require.Equal(t, "new-at", rfRes.Account.GetCredential("access_token"))
	require.Equal(t, "rotated-rt", rfRes.Account.GetCredential("refresh_token"))
	require.Greater(t, rfRes.Account.GetCredentialAsInt64("_token_version"), int64(100))
	require.Equal(t, int64(50), rfRes.Account.GetCredentialAsInt64("_auth_version"))

	// TestAccountConnection calls GET /v1/user?include=subscription without mutating token.
	sub, err := svc.TestAccountConnection(context.Background(), rfRes.Account)
	require.NoError(t, err)
	require.Equal(t, "GrokPro", sub.SubscriptionTier)

	// Reauth with mismatched xai_user_id must fail with 409.
	require.NoError(t, store.Save(context.Background(), "sess-mismatch", &GrokOAuthSession{
		DeviceCode: "dc-2",
		ExpiresAt:  now.Add(10 * time.Minute),
	}, 10*time.Minute))
	client.pollFn = func(context.Context, string, string) (*grok.TokenResponse, error) {
		return &grok.TokenResponse{AccessToken: "at-other", RefreshToken: "rt-other", ExpiresIn: 21600}, nil
	}
	client.subFn = func(context.Context, string, string) (*grok.UserSubscriptionResponse, error) {
		return &grok.UserSubscriptionResponse{UserID: "xai_u_DIFFERENT", HasGrokCodeAccess: true}, nil
	}
	_, err = svc.ReauthAccountFromDevice(context.Background(), 1, GrokReauthInput{SessionID: "sess-mismatch"})
	require.ErrorIs(t, err, ErrGrokReauthIdentityMismatch)
}

func TestGrokOAuthService_RefreshAndReauthPersistWhenGateClosesMidFlight(t *testing.T) {
	defer domain.SetGrokSwitches(domain.GrokSwitches{})

	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)

	t.Run("refresh persists rotated token after switches turn off mid-flight", func(t *testing.T) {
		domain.SetGrokSwitches(domain.GrokSwitches{PlatformEnabled: true, SchedulingEnabled: true})
		accRepo := newFakeGrokAccountRepo()
		accRepo.accounts[1] = &Account{
			ID:       1,
			Name:     "grok-1",
			Platform: PlatformGrok,
			Type:     AccountTypeOAuth,
			Status:   StatusActive,
			Credentials: map[string]any{
				GrokAccountMarkerKey: true,
				"access_token":       "old-at",
				"refresh_token":      "old-rt",
				"expires_at":         now.Add(10 * time.Minute).Format(time.RFC3339),
				"expires_in":         int64(21600),
				"_token_version":     int64(10),
				"_auth_version":      int64(5),
			},
		}
		client := &fakeGrokOAuthClient{
			refreshFn: func(_ context.Context, _ string, _ string) (*grok.TokenResponse, error) {
				// Simulate admin disabling both switches while upstream refresh is in flight.
				domain.SetGrokSwitches(domain.GrokSwitches{PlatformEnabled: false, SchedulingEnabled: false})
				return &grok.TokenResponse{
					AccessToken:  "new-at-midflight",
					RefreshToken: "rotated-rt-midflight",
					ExpiresIn:    21600,
				}, nil
			},
		}
		svc := NewGrokOAuthService(accRepo, nil, nil, nil, newFakeGrokSessionStore(), newFakeGrokTokenCache(), nil, nil, &config.Config{})
		svc.SetClientForTest(client)
		svc.nowFunc = func() time.Time { return now }

		res, err := svc.RefreshAccount(context.Background(), 1, GrokRefreshBackground)
		require.NoError(t, err)
		require.Equal(t, GrokRefreshOutcomeRefreshed, res.Outcome)
		saved, err := accRepo.GetByID(context.Background(), 1)
		require.NoError(t, err)
		require.Equal(t, "new-at-midflight", saved.GetCredential("access_token"))
		require.Equal(t, "rotated-rt-midflight", saved.GetCredential("refresh_token"))
	})

	t.Run("reauth persists rotated token after platform switch turns off mid-flight", func(t *testing.T) {
		domain.SetGrokSwitches(domain.GrokSwitches{PlatformEnabled: true})
		store := newFakeGrokSessionStore()
		require.NoError(t, store.Save(context.Background(), "sess-gate", &GrokOAuthSession{
			DeviceCode: "dc-gate",
			ExpiresAt:  now.Add(10 * time.Minute),
			Interval:   5,
		}, 10*time.Minute))
		accRepo := newFakeGrokAccountRepo()
		accRepo.accounts[2] = &Account{
			ID:       2,
			Name:     "grok-2",
			Platform: PlatformGrok,
			Type:     AccountTypeOAuth,
			Status:   StatusError,
			Credentials: map[string]any{
				GrokAccountMarkerKey: true,
				"access_token":       "old-at",
				"refresh_token":      "old-rt",
				"_token_version":     int64(10),
				"_auth_version":      int64(5),
			},
			Extra: map[string]any{grok.ExtraKeyXAIUserID: "xai_u_2"},
		}
		client := &fakeGrokOAuthClient{
			pollFn: func(context.Context, string, string) (*grok.TokenResponse, error) {
				domain.SetGrokSwitches(domain.GrokSwitches{PlatformEnabled: false})
				return &grok.TokenResponse{
					AccessToken:  "reauth-at",
					RefreshToken: "reauth-rt",
					ExpiresIn:    21600,
				}, nil
			},
			subFn: func(context.Context, string, string) (*grok.UserSubscriptionResponse, error) {
				return &grok.UserSubscriptionResponse{
					UserID:            "xai_u_2",
					SubscriptionTier:  "GrokPro",
					HasGrokCodeAccess: true,
				}, nil
			},
		}
		svc := NewGrokOAuthService(accRepo, nil, nil, nil, store, newFakeGrokTokenCache(), nil, nil, &config.Config{})
		svc.SetClientForTest(client)
		svc.nowFunc = func() time.Time { return now }

		res, err := svc.ReauthAccountFromDevice(context.Background(), 2, GrokReauthInput{SessionID: "sess-gate"})
		require.NoError(t, err)
		require.Equal(t, StatusActive, res.Account.Status)
		saved, err := accRepo.GetByID(context.Background(), 2)
		require.NoError(t, err)
		require.Equal(t, "reauth-rt", saved.GetCredential("refresh_token"))
	})
}

func TestGrokOAuthService_RefreshAndReauthPersistOnCallerCancel(t *testing.T) {
	defer domain.SetGrokSwitches(domain.GrokSwitches{})
	domain.SetGrokSwitches(domain.GrokSwitches{PlatformEnabled: true, SchedulingEnabled: true})

	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)

	t.Run("refresh commits rotated token even when caller cancels right after upstream returns", func(t *testing.T) {
		accRepo := newFakeGrokAccountRepo()
		accRepo.accounts[1] = &Account{
			ID:       1,
			Name:     "grok-1",
			Platform: PlatformGrok,
			Type:     AccountTypeOAuth,
			Status:   StatusActive,
			Credentials: map[string]any{
				GrokAccountMarkerKey: true,
				"access_token":       "old-at",
				"refresh_token":      "old-rt",
				"expires_at":         now.Add(10 * time.Minute).Format(time.RFC3339),
				"expires_in":         int64(21600),
				"_token_version":     int64(10),
				"_auth_version":      int64(5),
			},
		}
		reqCtx, cancel := context.WithCancel(context.Background())
		client := &fakeGrokOAuthClient{
			refreshFn: func(_ context.Context, _ string, _ string) (*grok.TokenResponse, error) {
				// Simulate caller disconnect right as upstream finishes rotating the token.
				cancel()
				return &grok.TokenResponse{
					AccessToken:  "new-at-canceled",
					RefreshToken: "rotated-rt-canceled",
					ExpiresIn:    21600,
				}, nil
			},
		}
		svc := NewGrokOAuthService(accRepo, nil, nil, nil, newFakeGrokSessionStore(), newFakeGrokTokenCache(), nil, nil, &config.Config{})
		svc.SetClientForTest(client)
		svc.nowFunc = func() time.Time { return now }

		res, err := svc.RefreshAccount(reqCtx, 1, GrokRefreshManual)
		require.NoError(t, err)
		require.Equal(t, GrokRefreshOutcomeRefreshed, res.Outcome)
		saved, err := accRepo.GetByID(context.Background(), 1)
		require.NoError(t, err)
		require.Equal(t, "rotated-rt-canceled", saved.GetCredential("refresh_token"))
	})

	t.Run("reauth commits rotated token even when caller cancels right after upstream verification", func(t *testing.T) {
		store := newFakeGrokSessionStore()
		require.NoError(t, store.Save(context.Background(), "sess-cancel", &GrokOAuthSession{
			DeviceCode: "dc-cancel",
			ExpiresAt:  now.Add(10 * time.Minute),
			Interval:   5,
		}, 10*time.Minute))
		accRepo := newFakeGrokAccountRepo()
		accRepo.accounts[2] = &Account{
			ID:       2,
			Name:     "grok-2",
			Platform: PlatformGrok,
			Type:     AccountTypeOAuth,
			Status:   StatusActive,
			Credentials: map[string]any{
				GrokAccountMarkerKey: true,
				"access_token":       "old-at",
				"refresh_token":      "old-rt",
				"_token_version":     int64(10),
				"_auth_version":      int64(5),
			},
			Extra: map[string]any{grok.ExtraKeyXAIUserID: "xai_u_2"},
		}
		reqCtx, cancel := context.WithCancel(context.Background())
		client := &fakeGrokOAuthClient{
			pollFn: func(context.Context, string, string) (*grok.TokenResponse, error) {
				return &grok.TokenResponse{
					AccessToken:  "reauth-at-cancel",
					RefreshToken: "reauth-rt-cancel",
					ExpiresIn:    21600,
				}, nil
			},
			subFn: func(context.Context, string, string) (*grok.UserSubscriptionResponse, error) {
				cancel()
				return &grok.UserSubscriptionResponse{
					UserID:            "xai_u_2",
					SubscriptionTier:  "GrokPro",
					HasGrokCodeAccess: true,
				}, nil
			},
		}
		svc := NewGrokOAuthService(accRepo, nil, nil, nil, store, newFakeGrokTokenCache(), nil, nil, &config.Config{})
		svc.SetClientForTest(client)
		svc.nowFunc = func() time.Time { return now }

		res, err := svc.ReauthAccountFromDevice(reqCtx, 2, GrokReauthInput{SessionID: "sess-cancel"})
		require.NoError(t, err)
		require.NotNil(t, res.Account)
		saved, err := accRepo.GetByID(context.Background(), 2)
		require.NoError(t, err)
		require.Equal(t, "reauth-rt-cancel", saved.GetCredential("refresh_token"))
	})
}

func TestGrokOAuthService_ReauthRejectsEmptyUpstreamUserID(t *testing.T) {
	defer domain.SetGrokSwitches(domain.GrokSwitches{})
	domain.SetGrokSwitches(domain.GrokSwitches{PlatformEnabled: true})

	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	store := newFakeGrokSessionStore()
	require.NoError(t, store.Save(context.Background(), "sess-empty-uid", &GrokOAuthSession{
		DeviceCode: "dc-empty",
		ExpiresAt:  now.Add(10 * time.Minute),
		Interval:   5,
	}, 10*time.Minute))

	accRepo := newFakeGrokAccountRepo()
	accRepo.accounts[1] = &Account{
		ID:       1,
		Name:     "grok-1",
		Platform: PlatformGrok,
		Type:     AccountTypeOAuth,
		Status:   StatusActive,
		Credentials: map[string]any{
			GrokAccountMarkerKey: true,
			"access_token":       "old-at",
			"refresh_token":      "old-rt",
			"_token_version":     int64(10),
			"_auth_version":      int64(5),
		},
		Extra: map[string]any{grok.ExtraKeyXAIUserID: "xai_u_existing"},
	}

	client := &fakeGrokOAuthClient{
		pollFn: func(context.Context, string, string) (*grok.TokenResponse, error) {
			return &grok.TokenResponse{AccessToken: "at-new", RefreshToken: "rt-new", ExpiresIn: 21600}, nil
		},
		subFn: func(context.Context, string, string) (*grok.UserSubscriptionResponse, error) {
			return &grok.UserSubscriptionResponse{
				UserID:            "   ", // missing upstream identity
				HasGrokCodeAccess: true,
			}, nil
		},
	}

	svc := NewGrokOAuthService(accRepo, nil, nil, nil, store, newFakeGrokTokenCache(), nil, nil, &config.Config{})
	svc.SetClientForTest(client)
	svc.nowFunc = func() time.Time { return now }

	_, err := svc.ReauthAccountFromDevice(context.Background(), 1, GrokReauthInput{SessionID: "sess-empty-uid"})
	require.ErrorIs(t, err, ErrGrokReauthIdentityMismatch)

	// Existing credentials must remain untouched.
	saved, err := accRepo.GetByID(context.Background(), 1)
	require.NoError(t, err)
	require.Equal(t, "old-rt", saved.GetCredential("refresh_token"))
}

func TestGrokOAuthService_ReauthFailsWhenConfiguredProxyUnavailable(t *testing.T) {
	defer domain.SetGrokSwitches(domain.GrokSwitches{})
	domain.SetGrokSwitches(domain.GrokSwitches{PlatformEnabled: true})

	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	store := newFakeGrokSessionStore()
	require.NoError(t, store.Save(context.Background(), "sess-proxy", &GrokOAuthSession{
		DeviceCode: "dc-proxy",
		ExpiresAt:  now.Add(10 * time.Minute),
		Interval:   5,
	}, 10*time.Minute))

	missingProxyID := int64(999)
	accRepo := newFakeGrokAccountRepo()
	accRepo.accounts[1] = &Account{
		ID:       1,
		Name:     "grok-proxy",
		Platform: PlatformGrok,
		Type:     AccountTypeOAuth,
		Status:   StatusActive,
		ProxyID:  &missingProxyID,
		Credentials: map[string]any{
			GrokAccountMarkerKey: true,
			"access_token":       "old-at",
			"refresh_token":      "old-rt",
			"_token_version":     int64(10),
		},
	}

	pollCalls := 0
	client := &fakeGrokOAuthClient{
		pollFn: func(context.Context, string, string) (*grok.TokenResponse, error) {
			pollCalls++
			return &grok.TokenResponse{AccessToken: "at", RefreshToken: "rt", ExpiresIn: 21600}, nil
		},
	}
	proxyRepo := &fakeGrokProxyRepo{proxies: map[int64]*Proxy{}}

	svc := NewGrokOAuthService(accRepo, nil, proxyRepo, nil, store, newFakeGrokTokenCache(), nil, nil, &config.Config{})
	svc.SetClientForTest(client)
	svc.nowFunc = func() time.Time { return now }

	_, err := svc.ReauthAccountFromDevice(context.Background(), 1, GrokReauthInput{SessionID: "sess-proxy"})
	require.Error(t, err)
	require.Equal(t, 0, pollCalls, "must not fall back to direct egress when configured account proxy cannot be resolved")
}

func TestGrokOAuthService_DevicePollIntervalAndSlowDownBackoff(t *testing.T) {
	defer domain.SetGrokSwitches(domain.GrokSwitches{})
	domain.SetGrokSwitches(domain.GrokSwitches{PlatformEnabled: true})

	clock := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	store := newFakeGrokSessionStore()
	accRepo := newFakeGrokAccountRepo()

	pollCalls := 0
	client := &fakeGrokOAuthClient{
		startFn: func(context.Context, string) (*grok.DeviceCodeResponse, error) {
			return &grok.DeviceCodeResponse{
				DeviceCode:              "dc-interval",
				UserCode:                "INTV-1234",
				VerificationURI:         "https://accounts.x.ai/oauth2/device",
				VerificationURIComplete: "https://accounts.x.ai/oauth2/device?user_code=INTV-1234",
				ExpiresIn:               600,
				Interval:                5,
			}, nil
		},
		pollFn: func(context.Context, string, string) (*grok.TokenResponse, error) {
			pollCalls++
			switch pollCalls {
			case 1:
				return nil, &grok.OAuthError{Kind: grok.ErrKindAuthorizationPending, OAuthCode: "authorization_pending"}
			case 2:
				return nil, &grok.OAuthError{Kind: grok.ErrKindSlowDown, OAuthCode: "slow_down"}
			default:
				return &grok.TokenResponse{AccessToken: "at-ok", RefreshToken: "rt-ok", ExpiresIn: 21600}, nil
			}
		},
		subFn: func(context.Context, string, string) (*grok.UserSubscriptionResponse, error) {
			return &grok.UserSubscriptionResponse{
				UserID:            "xai_u_intv",
				SubscriptionTier:  "GrokPro",
				HasGrokCodeAccess: true,
			}, nil
		},
	}

	svc := NewGrokOAuthService(accRepo, nil, nil, nil, store, newFakeGrokTokenCache(), nil, nil, &config.Config{})
	svc.SetClientForTest(client)
	svc.nowFunc = func() time.Time { return clock }

	dc, err := svc.StartDeviceAuthorization(context.Background(), nil)
	require.NoError(t, err)

	// Poll 1 at t=0s -> upstream returns authorization_pending, sets NextPollAfter = t+5s.
	_, err = svc.CreateAccountFromDevice(context.Background(), GrokCreateFromDeviceInput{SessionID: dc.SessionID})
	require.ErrorIs(t, err, ErrGrokAuthorizationPending)
	require.Equal(t, 1, pollCalls)

	sess, _ := store.Get(context.Background(), dc.SessionID)
	require.NotNil(t, sess)
	require.Equal(t, int64(5), sess.Interval)
	require.Equal(t, clock.Add(5*time.Second), sess.NextPollAfter)

	// Immediate re-poll at t=2s -> rejected locally with ErrGrokSlowDown WITHOUT calling xAI.
	clock = clock.Add(2 * time.Second)
	_, err = svc.CreateAccountFromDevice(context.Background(), GrokCreateFromDeviceInput{SessionID: dc.SessionID})
	require.ErrorIs(t, err, ErrGrokSlowDown)
	require.Equal(t, 1, pollCalls, "poll before NextPollAfter must not hit xAI")

	// Poll 2 at t=5s -> hits xAI, upstream returns slow_down -> Interval increases 5s -> 10s, NextPollAfter = t+15s.
	clock = clock.Add(3 * time.Second)
	_, err = svc.CreateAccountFromDevice(context.Background(), GrokCreateFromDeviceInput{SessionID: dc.SessionID})
	require.ErrorIs(t, err, ErrGrokSlowDown)
	require.Equal(t, 2, pollCalls)

	sess, _ = store.Get(context.Background(), dc.SessionID)
	require.NotNil(t, sess)
	require.Equal(t, int64(10), sess.Interval)
	require.Equal(t, clock.Add(10*time.Second), sess.NextPollAfter)
	require.Equal(t, 595*time.Second, store.lastTTL[dc.SessionID])

	// Re-poll at t=11s (+6s after slow_down, still < +10s) -> blocked locally without calling xAI.
	clock = clock.Add(6 * time.Second)
	_, err = svc.CreateAccountFromDevice(context.Background(), GrokCreateFromDeviceInput{SessionID: dc.SessionID})
	require.ErrorIs(t, err, ErrGrokSlowDown)
	require.Equal(t, 2, pollCalls, "poll during extended slow_down backoff must not hit xAI")

	// Poll 3 at t=15s (+10s after slow_down) -> hits xAI and completes account creation.
	clock = clock.Add(4 * time.Second)
	res, err := svc.CreateAccountFromDevice(context.Background(), GrokCreateFromDeviceInput{SessionID: dc.SessionID})
	require.NoError(t, err)
	require.Equal(t, 3, pollCalls)
	require.Equal(t, "xai_u_intv", res.XAIUserID)
}

func TestValidateGrokGroupIDsAllowsHostedAndFixedMarketAndRejectsAskOrCrossPlatform(t *testing.T) {
	grpRepo := &agyFakeGroupRepo{groups: map[int64]*Group{
		10: {ID: 10, Platform: PlatformGrok, SubscriptionType: SubscriptionTypeStandard},
		20: {ID: 20, Platform: PlatformAnthropic, SubscriptionType: SubscriptionTypeStandard},
		30: {ID: 30, Platform: PlatformGrok, SubscriptionType: SubscriptionTypeStandard, MarketTier: true},
		35: {ID: 35, Platform: PlatformGrok, SubscriptionType: SubscriptionTypeStandard, MarketTier: true, MarketPricing: MarketPricingAsk},
		40: {ID: 40, Platform: PlatformGrok, IsExclusive: true, SubscriptionType: SubscriptionTypeStandard, HostedUsageEnabled: true},
	}}

	require.NoError(t, validateGrokGroupIDs(context.Background(), grpRepo, []int64{10}))
	require.NoError(t, validateGrokGroupIDs(context.Background(), grpRepo, []int64{30}))
	require.NoError(t, validateGrokGroupIDs(context.Background(), grpRepo, []int64{40}))
	require.ErrorIs(t, validateGrokGroupIDs(context.Background(), grpRepo, []int64{20}), ErrGrokGroupInvalid)
	require.ErrorIs(t, validateGrokGroupIDs(context.Background(), grpRepo, []int64{35}), ErrMarketAskAdminMemberForbidden)
}
