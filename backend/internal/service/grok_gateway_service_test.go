//go:build unit

package service

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/grok"
	"github.com/stretchr/testify/require"
)

func setGrokSwitchesForGatewayTest(t *testing.T, sw domain.GrokSwitches) {
	t.Helper()
	prev := domain.CurrentGrokSwitches()
	domain.SetGrokSwitches(sw)
	t.Cleanup(func() { domain.SetGrokSwitches(prev) })
}

func makeMarkedGrokAccount(id int64, groupIDs []int64, ver int64, token string) *Account {
	return &Account{
		ID:          id,
		Name:        "grok-acct",
		Platform:    PlatformGrok,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 5,
		GroupIDs:    groupIDs,
		Credentials: map[string]any{
			GrokAccountMarkerKey: true,
			"access_token":       token,
			"refresh_token":      "rt-grok-fake",
			"_token_version":     ver,
			"expires_at":         time.Now().UTC().Add(5 * time.Hour).Format(time.RFC3339),
			"expires_in":         int64(21600),
		},
	}
}

type grokTestAccountRepo struct {
	*g3AccountRepo
	rateLimitMu    sync.Mutex
	rateLimitCalls map[int64]time.Time
}

func newGrokTestAccountRepo(accs ...*Account) *grokTestAccountRepo {
	return &grokTestAccountRepo{
		g3AccountRepo:  newGrokAccountRepo(accs...),
		rateLimitCalls: make(map[int64]time.Time),
	}
}

func newGrokAccountRepo(accs ...*Account) *g3AccountRepo {
	r := newG3AccountRepo(accs...)
	return r
}

func (r *grokTestAccountRepo) SetRateLimited(_ context.Context, id int64, resetAt time.Time) error {
	r.rateLimitMu.Lock()
	r.rateLimitCalls[id] = resetAt
	r.rateLimitMu.Unlock()

	r.mu.Lock()
	defer r.mu.Unlock()
	if a, ok := r.accounts[id]; ok {
		now := time.Now().UTC()
		t := resetAt
		a.RateLimitedAt = &now
		a.RateLimitResetAt = &t
	}
	return nil
}

func (r *grokTestAccountRepo) getRateLimit(id int64) (time.Time, bool) {
	r.rateLimitMu.Lock()
	defer r.rateLimitMu.Unlock()
	t, ok := r.rateLimitCalls[id]
	return t, ok
}

type grokMemStickyEntry struct {
	accountID  int64
	ownerToken string
}

type grokMemStickyStore struct {
	mu        sync.Mutex
	pending   map[string]grokMemStickyEntry
	confirmed map[string]grokMemStickyEntry
}

func newGrokMemStickyStore() *grokMemStickyStore {
	return &grokMemStickyStore{
		pending:   make(map[string]grokMemStickyEntry),
		confirmed: make(map[string]grokMemStickyEntry),
	}
}

func (s *grokMemStickyStore) key(groupID int64, stickyKey string) string {
	return stickyKey + "@" + string(rune('0'+groupID))
}

func (s *grokMemStickyStore) ClaimPendingNX(_ context.Context, groupID int64, stickyKey string, accountID int64, ownerToken string, _ time.Duration) (GrokStickyClaimResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := s.key(groupID, stickyKey)
	if c, ok := s.confirmed[k]; ok {
		return GrokStickyClaimResult{Status: GrokStickyClaimConfirmed, AccountID: c.accountID, OwnerToken: c.ownerToken}, nil
	}
	if p, ok := s.pending[k]; ok {
		return GrokStickyClaimResult{Status: GrokStickyClaimPending, AccountID: p.accountID, OwnerToken: p.ownerToken}, nil
	}
	s.pending[k] = grokMemStickyEntry{accountID: accountID, ownerToken: ownerToken}
	return GrokStickyClaimResult{Status: GrokStickyClaimClaimed, AccountID: accountID, OwnerToken: ownerToken}, nil
}

func (s *grokMemStickyStore) ConfirmIfOwner(_ context.Context, groupID int64, stickyKey string, accountID int64, ownerToken string, _ time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := s.key(groupID, stickyKey)
	want := grokMemStickyEntry{accountID: accountID, ownerToken: ownerToken}
	if p, ok := s.pending[k]; ok && p == want {
		delete(s.pending, k)
		s.confirmed[k] = want
		return true, nil
	}
	if c, ok := s.confirmed[k]; ok && c == want {
		s.confirmed[k] = want
		return true, nil
	}
	return false, nil
}

func (s *grokMemStickyStore) ClearIfOwner(_ context.Context, groupID int64, stickyKey string, accountID int64, ownerToken string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := s.key(groupID, stickyKey)
	want := grokMemStickyEntry{accountID: accountID, ownerToken: ownerToken}
	removed := false
	if p, ok := s.pending[k]; ok && p == want {
		delete(s.pending, k)
		removed = true
	}
	if c, ok := s.confirmed[k]; ok && c == want {
		delete(s.confirmed, k)
		removed = true
	}
	return removed, nil
}

func (s *grokMemStickyStore) ClearForAccount(_ context.Context, groupID int64, stickyKey string, accountID int64) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := s.key(groupID, stickyKey)
	removed := false
	if p, ok := s.pending[k]; ok && p.accountID == accountID {
		delete(s.pending, k)
		removed = true
	}
	if c, ok := s.confirmed[k]; ok && c.accountID == accountID {
		delete(s.confirmed, k)
		removed = true
	}
	return removed, nil
}

func (s *grokMemStickyStore) ReplaceStaleConfirmedIfAccount(_ context.Context, groupID int64, stickyKey string, staleAccountID, newAccountID int64, newOwnerToken string, _ time.Duration) (GrokStickyClaimResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := s.key(groupID, stickyKey)
	if c, ok := s.confirmed[k]; ok {
		if c.accountID == staleAccountID {
			delete(s.confirmed, k)
			s.pending[k] = grokMemStickyEntry{accountID: newAccountID, ownerToken: newOwnerToken}
			return GrokStickyClaimResult{Status: GrokStickyClaimClaimed, AccountID: newAccountID, OwnerToken: newOwnerToken}, nil
		}
		return GrokStickyClaimResult{Status: GrokStickyClaimConfirmed, AccountID: c.accountID, OwnerToken: c.ownerToken}, nil
	}
	if p, ok := s.pending[k]; ok {
		return GrokStickyClaimResult{Status: GrokStickyClaimPending, AccountID: p.accountID, OwnerToken: p.ownerToken}, nil
	}
	s.pending[k] = grokMemStickyEntry{accountID: newAccountID, ownerToken: newOwnerToken}
	return GrokStickyClaimResult{Status: GrokStickyClaimClaimed, AccountID: newAccountID, OwnerToken: newOwnerToken}, nil
}

func (s *grokMemStickyStore) confirmedAccount(groupID int64, stickyKey string) (int64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.confirmed[s.key(groupID, stickyKey)]
	return c.accountID, ok
}

type grokCaptureUsageRepo struct {
	UsageLogRepository
	mu   sync.Mutex
	logs []*UsageLog
}

func (r *grokCaptureUsageRepo) Create(_ context.Context, log *UsageLog) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *log
	r.logs = append(r.logs, &cp)
	return true, nil
}

func (r *grokCaptureUsageRepo) last() *UsageLog {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.logs) == 0 {
		return nil
	}
	return r.logs[len(r.logs)-1]
}

type grokCaptureBillingRepo struct {
	mu   sync.Mutex
	cmds []*UsageBillingCommand
}

func (r *grokCaptureBillingRepo) Apply(_ context.Context, cmd *UsageBillingCommand) (*UsageBillingApplyResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *cmd
	r.cmds = append(r.cmds, &cp)
	return &UsageBillingApplyResult{Applied: true}, nil
}

type grokStubOAuthClient struct {
	refreshFn func(ctx context.Context, refreshToken, proxyURL string) (*grok.TokenResponse, error)
}

func (c *grokStubOAuthClient) ClientID() string { return grok.DefaultClientID }
func (c *grokStubOAuthClient) StartDeviceCode(context.Context, string) (*grok.DeviceCodeResponse, error) {
	return nil, nil
}
func (c *grokStubOAuthClient) PollDeviceToken(context.Context, string, string) (*grok.TokenResponse, error) {
	return nil, nil
}
func (c *grokStubOAuthClient) RefreshToken(ctx context.Context, rt, proxyURL string) (*grok.TokenResponse, error) {
	return c.refreshFn(ctx, rt, proxyURL)
}
func (c *grokStubOAuthClient) FetchUserSubscription(context.Context, string, string) (*grok.UserSubscriptionResponse, error) {
	return nil, nil
}
func (c *grokStubOAuthClient) FetchBilling(context.Context, string, string) (*grok.BillingResponse, error) {
	return nil, nil
}

type grokStubTokenCache struct {
	OAuthTokenCache
}

func (c *grokStubTokenCache) AcquireRefreshLock(context.Context, string, time.Duration) (string, bool, error) {
	return "lock-tok", true, nil
}
func (c *grokStubTokenCache) ReleaseRefreshLock(context.Context, string, string) error { return nil }

func newTestGrokPricingBilling(t *testing.T) *BillingService {
	t.Helper()
	pricingSvc := NewPricingService(&config.Config{}, nil)
	data, err := pricingSvc.parsePricingData([]byte(`{
		"xai/grok-4.7": {
			"input_cost_per_token": 2e-06,
			"input_cost_per_token_above_200k_tokens": 4e-06,
			"cache_read_input_token_cost": 5e-07,
			"cache_read_input_token_cost_above_200k_tokens": 1e-06,
			"output_cost_per_token": 6e-06,
			"output_cost_per_token_above_200k_tokens": 1.2e-05,
			"litellm_provider": "xai",
			"mode": "chat"
		}
	}`))
	require.NoError(t, err)
	pricingSvc.mu.Lock()
	pricingSvc.pricingData = data
	pricingSvc.mu.Unlock()
	return NewBillingService(&config.Config{}, pricingSvc)
}

func newTestGrokGatewayEnv(t *testing.T, upstreamURL string, accs ...*Account) (
	*GrokGatewayService,
	*grokTestAccountRepo,
	*grokMemStickyStore,
	*grokCaptureUsageRepo,
	*grokCaptureBillingRepo,
	*countingConcurrencyCache,
) {
	t.Helper()
	setGrokSwitchesForGatewayTest(t, domain.GrokSwitches{
		PlatformEnabled:   true,
		SchedulingEnabled: true,
		GatewayEnabled:    true,
	})
	repo := newGrokTestAccountRepo(accs...)
	sticky := newGrokMemStickyStore()
	usageRepo := &grokCaptureUsageRepo{}
	billingRepo := &grokCaptureBillingRepo{}
	cc := &countingConcurrencyCache{}
	cfg := &config.Config{
		Gateway: config.GatewayConfig{
			Scheduling: config.GatewaySchedulingConfig{DbFallbackEnabled: true},
		},
	}
	snap := NewSchedulerSnapshotService(newG3SchedulerCache(), nil, repo, &g3GroupRepo{}, cfg)
	billingSvc := newTestGrokPricingBilling(t)
	ctrlCache := NewGrokControlCache()

	svc := NewGrokGatewayService(
		repo, nil, nil, usageRepo, billingRepo, nil, nil, nil,
		snap, NewConcurrencyService(cc), billingSvc, &BillingCacheService{}, &DeferredService{}, nil, sticky, ctrlCache, nil, cfg,
	)
	if upstreamURL != "" {
		svc.SetChatProxyBaseURLForTest(upstreamURL)
	}
	return svc, repo, sticky, usageRepo, billingRepo, cc
}

func TestGrokGateway_ResponsesSSEStreamingBillingAndHeaderHygiene(t *testing.T) {
	var seenHeaders http.Header
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/responses", r.URL.Path)
		seenHeaders = r.Header.Clone()
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("x-grok-context-window", "256000")
		w.Header().Set("x-zero-data-retention", "true")
		w.Header().Set("Set-Cookie", "__cf_bm=leaked")
		w.Header().Set("Server", "cloudflare")
		w.Header().Set("CF-RAY", "12345")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "event: response.created\n"+
			"data: {\"type\":\"response.created\",\"response\":{\"model\":\"grok-4.7-build\"}}\n\n"+
			"event: response.output_text.delta\n"+
			"data: {\"type\":\"response.output_text.delta\",\"delta\":\"pong\"}\n\n"+
			"event: response.completed\n"+
			"data: {\"type\":\"response.completed\",\"response\":{\"model\":\"grok-4.7-build\",\"usage\":{\"input_tokens\":1257,\"input_tokens_details\":{\"cached_tokens\":1152},\"output_tokens\":44,\"output_tokens_details\":{\"reasoning_tokens\":43},\"cost_in_usd_ticks\":10500000}}}\n\n")
	}))
	defer upstream.Close()

	acc := makeMarkedGrokAccount(101, []int64{10}, 1, "upstream-grok-tok")
	svc, _, sticky, usageRepo, billingRepo, cc := newTestGrokGatewayEnv(t, upstream.URL, acc)

	inHeaders := http.Header{}
	inHeaders.Set("Authorization", "Bearer sk-user-saiai-key")
	inHeaders.Set("Cookie", "client=bad")
	inHeaders.Set("x-userid", "leak-u")
	inHeaders.Set("x-email", "leak@example.com")
	inHeaders.Set("x-grok-client-version", "1.0.122")
	inHeaders.Set("x-grok-conv-id", "conv-probe2")

	rec := httptest.NewRecorder()
	userSlotReleased := false
	err := svc.HandleInference(context.Background(), &GrokInferenceRequest{
		EndpointKind:    grok.EndpointResponses,
		InboundEndpoint: grok.EndpointPathResponses,
		UpstreamPath:    grok.PathResponses,
		APIKey: &APIKey{
			ID: 55, UserID: 7, GroupID: ptrInt64(10),
			Group: &Group{ID: 10, Platform: PlatformGrok, Status: StatusActive, RateMultiplier: 1.5, Hydrated: true},
		},
		User:            &User{ID: 7},
		GroupID:         10,
		RawBody:         []byte(`{"model":"grok-4.7","stream":true,"reasoning":{"effort":"low"}}`),
		Headers:         inHeaders,
		RequestedModel:  "grok-4.7",
		ReasoningEffort: "low",
		StickyKey:       "conv-probe2",
		RequestID:       "req-probe2",
		PayloadHash:     ComputePayloadHash([]byte(`{}`)),
		Writer:          rec,
		ReleaseUserSlot: func() { userSlotReleased = true },
	})
	require.NoError(t, err)
	require.True(t, userSlotReleased)
	require.Equal(t, cc.acquireCalls.Load(), cc.releaseCalls.Load(), "account slot must be released")

	// Outbound header hygiene.
	require.Equal(t, "Bearer upstream-grok-tok", seenHeaders.Get("Authorization"))
	require.Equal(t, grok.TokenAuthHeaderValue, seenHeaders.Get(grok.TokenAuthHeaderName))
	require.Equal(t, "1.0.122", seenHeaders.Get("x-grok-client-version"))
	require.Empty(t, seenHeaders.Get("Cookie"))
	require.Empty(t, seenHeaders.Get("x-userid"))
	require.Empty(t, seenHeaders.Get("x-email"))

	// Downstream response header hygiene.
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "256000", rec.Header().Get("x-grok-context-window"))
	require.Equal(t, "true", rec.Header().Get("x-zero-data-retention"))
	require.Empty(t, rec.Header().Get("Set-Cookie"))
	require.Empty(t, rec.Header().Get("Server"))
	require.Empty(t, rec.Header().Get("CF-RAY"))

	// Confirmed sticky promoted after 2xx.
	confirmedID, ok := sticky.confirmedAccount(10, "conv-probe2")
	require.True(t, ok)
	require.Equal(t, int64(101), confirmedID)

	// Usage log & exact Probe 2 billing verification (1.5x group multiplier).
	ul := usageRepo.last()
	require.NotNil(t, ul)
	require.Equal(t, int64(101), ul.AccountID)
	require.Equal(t, "grok-4.7", ul.Model)
	require.NotNil(t, ul.UpstreamModel)
	require.Equal(t, "grok-4.7-build", *ul.UpstreamModel)
	require.Equal(t, 105, ul.InputTokens)
	require.Equal(t, 1152, ul.CacheReadTokens)
	require.Equal(t, 44, ul.OutputTokens)
	require.InDelta(t, 0.001050, ul.TotalCost, 1e-12)
	require.InDelta(t, 0.001050*1.5, ul.ActualCost, 1e-12)
	require.Len(t, billingRepo.cmds, 1)
}

func TestGrokGateway_BillingFallbackToCostInUSDTicksOnlyWhenUnpriced(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{
			"model": "grok-9.9-experimental",
			"usage": {
				"input_tokens": 200,
				"input_tokens_details": {"cached_tokens": 50},
				"output_tokens": 30,
				"cost_in_usd_ticks": 25000000
			}
		}`)
	}))
	defer upstream.Close()

	acc := makeMarkedGrokAccount(102, []int64{10}, 1, "tok")
	svc, _, _, usageRepo, _, _ := newTestGrokGatewayEnv(t, upstream.URL, acc)

	rec := httptest.NewRecorder()
	err := svc.HandleInference(context.Background(), &GrokInferenceRequest{
		EndpointKind:    grok.EndpointResponses,
		InboundEndpoint: grok.EndpointPathResponses,
		UpstreamPath:    grok.PathResponses,
		APIKey: &APIKey{
			ID: 55, UserID: 7, GroupID: ptrInt64(10),
			Group: &Group{ID: 10, Platform: PlatformGrok, Status: StatusActive, RateMultiplier: 2.0, Hydrated: true},
		},
		User:           &User{ID: 7},
		GroupID:        10,
		RawBody:        []byte(`{"model":"grok-9.9-experimental","stream":false}`),
		RequestedModel: "grok-9.9-experimental",
		RequestID:      "req-ticks-fallback",
		PayloadHash:    ComputePayloadHash([]byte(`{}`)),
		Writer:         rec,
	})
	require.NoError(t, err)
	ul := usageRepo.last()
	require.NotNil(t, ul)
	// 25,000,000 ticks / 1e10 = $0.0025; ActualCost with 2x group rate = $0.0050.
	require.InDelta(t, 0.0025, ul.TotalCost, 1e-12)
	require.InDelta(t, 0.0050, ul.ActualCost, 1e-12)
	require.Equal(t, 150, ul.InputTokens)
	require.Equal(t, 50, ul.CacheReadTokens)
	require.Equal(t, 30, ul.OutputTokens)
}

func TestGrokGateway_426UpgradeRequiredPassthroughWithoutPenaltyOrFailover(t *testing.T) {
	t.Cleanup(func() {
		domain.SetGrokClientIdentity(domain.DefaultGrokClientIdentity())
	})

	runCase := func(t *testing.T, normalize bool, wantVersion string) {
		domain.SetGrokClientIdentity(domain.GrokClientIdentity{
			NormalizeEnabled: normalize,
			ClientIdentifier: grok.DefaultClientIdentifier,
			ClientVersion:    grok.DefaultClientVersion,
		})
		var hits atomic.Int64
		var seenVersion string
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			seenVersion = r.Header.Get("x-grok-client-version")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUpgradeRequired)
			_, _ = io.WriteString(w, `{"error":"Your Grok CLI version (0.2.5) is outdated. Please update to version 1.0.13 or later"}`)
		}))
		defer upstream.Close()

		acc1 := makeMarkedGrokAccount(201, []int64{10}, 1, "tok-1")
		acc2 := makeMarkedGrokAccount(202, []int64{10}, 1, "tok-2")
		svc, repo, _, _, _, _ := newTestGrokGatewayEnv(t, upstream.URL, acc1, acc2)

		hdr := http.Header{}
		hdr.Set("x-grok-client-version", "0.2.5")

		rec := httptest.NewRecorder()
		err := svc.HandleInference(context.Background(), &GrokInferenceRequest{
			EndpointKind:    grok.EndpointResponses,
			InboundEndpoint: grok.EndpointPathResponses,
			UpstreamPath:    grok.PathResponses,
			APIKey:          &APIKey{ID: 1, UserID: 7, GroupID: ptrInt64(10), Group: &Group{ID: 10, Platform: PlatformGrok, Status: StatusActive, RateMultiplier: 1}},
			User:            &User{ID: 7},
			GroupID:         10,
			RawBody:         []byte(`{"model":"grok-4.7"}`),
			Headers:         hdr,
			RequestedModel:  "grok-4.7",
			RequestID:       "req-426",
			Writer:          rec,
		})
		require.Error(t, err)
		var gwErr *GrokGatewayError
		require.ErrorAs(t, err, &gwErr)
		require.Equal(t, http.StatusUpgradeRequired, gwErr.Status)
		require.Contains(t, string(gwErr.RawBody), "outdated")
		require.Equal(t, wantVersion, seenVersion)
		require.Equal(t, int64(1), hits.Load(), "426 must NOT switch/retry another upstream account")
		_, rl1 := repo.getRateLimit(201)
		_, rl2 := repo.getRateLimit(202)
		require.False(t, rl1, "426 must NOT rate limit account 1")
		require.False(t, rl2, "426 must NOT rate limit account 2")
	}

	t.Run("normalized_default_emits_configured_version", func(t *testing.T) {
		runCase(t, true, grok.DefaultClientVersion)
	})
	t.Run("passthrough_when_normalization_disabled", func(t *testing.T) {
		runCase(t, false, "0.2.5")
	})
}

func TestGrokGateway_429RateLimitsAccountAndFailsOver(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer tok-limited" {
			w.Header().Set("Retry-After", "90")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":"rate limited"}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"model":"grok-4.7-build","usage":{"input_tokens":10,"output_tokens":5}}`)
	}))
	defer upstream.Close()

	acc1 := makeMarkedGrokAccount(301, []int64{10}, 1, "tok-limited")
	acc2 := makeMarkedGrokAccount(302, []int64{10}, 1, "tok-healthy")
	svc, repo, sticky, usageRepo, _, _ := newTestGrokGatewayEnv(t, upstream.URL, acc1, acc2)
	fixedNow := time.Now().UTC().Truncate(time.Second)
	svc.nowFunc = func() time.Time { return fixedNow }

	// Seed confirmed sticky pointing to acc1 so we verify 429 clears it and promotes acc2.
	_, _ = sticky.ClaimPendingNX(context.Background(), 10, "conv-429", 301, "old-owner", time.Minute)
	_, _ = sticky.ConfirmIfOwner(context.Background(), 10, "conv-429", 301, "old-owner", time.Hour)

	rec := httptest.NewRecorder()
	err := svc.HandleInference(context.Background(), &GrokInferenceRequest{
		EndpointKind:    grok.EndpointResponses,
		InboundEndpoint: grok.EndpointPathResponses,
		UpstreamPath:    grok.PathResponses,
		APIKey:          &APIKey{ID: 1, UserID: 7, GroupID: ptrInt64(10), Group: &Group{ID: 10, Platform: PlatformGrok, Status: StatusActive, RateMultiplier: 1}},
		User:            &User{ID: 7},
		GroupID:         10,
		RawBody:         []byte(`{"model":"grok-4.7"}`),
		RequestedModel:  "grok-4.7",
		StickyKey:       "conv-429",
		RequestID:       "req-429",
		Writer:          rec,
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, rec.Code)

	resetAt, ok := repo.getRateLimit(301)
	require.True(t, ok, "429 account must be marked rate limited")
	require.Equal(t, fixedNow.Add(90*time.Second), resetAt)

	ul := usageRepo.last()
	require.NotNil(t, ul)
	require.Equal(t, int64(302), ul.AccountID)

	newSticky, ok := sticky.confirmedAccount(10, "conv-429")
	require.True(t, ok)
	require.Equal(t, int64(302), newSticky)
}

func TestGrokGateway_401TriggersSingleManualRefreshRetry(t *testing.T) {
	var upstreamCalls atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		if r.Header.Get("Authorization") == "Bearer tok-stale" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":"invalid_token"}`)
			return
		}
		require.Equal(t, "Bearer tok-refreshed", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"model":"grok-4.7-build","usage":{"input_tokens":10,"output_tokens":5}}`)
	}))
	defer upstream.Close()

	acc := makeMarkedGrokAccount(401, []int64{10}, 1, "tok-stale")
	svc, repo, _, _, _, _ := newTestGrokGatewayEnv(t, upstream.URL, acc)

	var refreshCalls atomic.Int64
	oauthSvc := NewGrokOAuthService(repo, nil, nil, nil, nil, &grokStubTokenCache{}, nil, nil, &config.Config{})
	oauthSvc.SetClientForTest(&grokStubOAuthClient{
		refreshFn: func(ctx context.Context, rt, proxyURL string) (*grok.TokenResponse, error) {
			refreshCalls.Add(1)
			return &grok.TokenResponse{
				AccessToken:  "tok-refreshed",
				RefreshToken: "rt-rotated",
				ExpiresIn:    21600,
			}, nil
		},
	})
	svc.oauthService = oauthSvc

	rec := httptest.NewRecorder()
	err := svc.HandleInference(context.Background(), &GrokInferenceRequest{
		EndpointKind:    grok.EndpointResponses,
		InboundEndpoint: grok.EndpointPathResponses,
		UpstreamPath:    grok.PathResponses,
		APIKey:          &APIKey{ID: 1, UserID: 7, GroupID: ptrInt64(10), Group: &Group{ID: 10, Platform: PlatformGrok, Status: StatusActive, RateMultiplier: 1}},
		User:            &User{ID: 7},
		GroupID:         10,
		RawBody:         []byte(`{"model":"grok-4.7"}`),
		RequestedModel:  "grok-4.7",
		RequestID:       "req-401-ok",
		Writer:          rec,
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, int64(1), refreshCalls.Load())
	require.Equal(t, int64(2), upstreamCalls.Load())
}

func TestGrokGateway_401RevokedMarksAccountErrorAndFailsOver(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer tok-revoked" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"model":"grok-4.7-build","usage":{"input_tokens":10,"output_tokens":5}}`)
	}))
	defer upstream.Close()

	acc1 := makeMarkedGrokAccount(411, []int64{10}, 1, "tok-revoked")
	acc2 := makeMarkedGrokAccount(412, []int64{10}, 1, "tok-good")
	svc, repo, sticky, usageRepo, _, _ := newTestGrokGatewayEnv(t, upstream.URL, acc1, acc2)

	oauthSvc := NewGrokOAuthService(repo, nil, nil, nil, nil, &grokStubTokenCache{}, nil, nil, &config.Config{})
	oauthSvc.SetClientForTest(&grokStubOAuthClient{
		refreshFn: func(ctx context.Context, rt, proxyURL string) (*grok.TokenResponse, error) {
			return nil, &grok.OAuthError{Kind: grok.ErrKindAccountAuthRevoked, SafeMessage: "oauth authorization rejected"}
		},
	})
	svc.oauthService = oauthSvc

	_, _ = sticky.ClaimPendingNX(context.Background(), 10, "conv-rev", 411, "old", time.Minute)
	_, _ = sticky.ConfirmIfOwner(context.Background(), 10, "conv-rev", 411, "old", time.Hour)

	rec := httptest.NewRecorder()
	err := svc.HandleInference(context.Background(), &GrokInferenceRequest{
		EndpointKind:    grok.EndpointResponses,
		InboundEndpoint: grok.EndpointPathResponses,
		UpstreamPath:    grok.PathResponses,
		APIKey:          &APIKey{ID: 1, UserID: 7, GroupID: ptrInt64(10), Group: &Group{ID: 10, Platform: PlatformGrok, Status: StatusActive, RateMultiplier: 1}},
		User:            &User{ID: 7},
		GroupID:         10,
		RawBody:         []byte(`{"model":"grok-4.7"}`),
		RequestedModel:  "grok-4.7",
		StickyKey:       "conv-rev",
		RequestID:       "req-401-revoked",
		Writer:          rec,
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, rec.Code)

	updated1, err := repo.GetByID(context.Background(), 411)
	require.NoError(t, err)
	require.Equal(t, StatusError, updated1.Status, "revoked account must be marked status=error")
	require.Contains(t, updated1.ErrorMessage, GrokRevokedErrorPrefix)

	require.Equal(t, int64(412), usageRepo.last().AccountID)
}

func TestGrokGateway_AccountAllowlistAndDenylistEnforced(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"model":"grok-4.7-build","usage":{"input_tokens":10,"output_tokens":5}}`)
	}))
	defer upstream.Close()

	// Account 501 is restricted to UserID=99 only.
	accRestricted := makeMarkedGrokAccount(501, []int64{10}, 1, "tok-restricted")
	accRestricted.Extra = map[string]any{"claude_oauth_carpool_users_only": true}
	accRestricted.CarpoolUserIDs = []int64{99}

	// Account 502 is open to everyone, unless explicitly denied by admin deny list.
	accOpen := makeMarkedGrokAccount(502, []int64{10}, 1, "tok-open")

	svc, _, _, usageRepo, _, _ := newTestGrokGatewayEnv(t, upstream.URL, accRestricted, accOpen)

	// User 7 (not on 501's allowlist) MUST be routed only to 502.
	keyAllowed502 := &APIKey{ID: 30, UserID: 7, GroupID: ptrInt64(10), Group: &Group{ID: 10, Platform: PlatformGrok, Status: StatusActive, RateMultiplier: 1}}
	ctxUser7 := WithAuthenticatedAPIKey(context.Background(), keyAllowed502)

	rec := httptest.NewRecorder()
	err := svc.HandleInference(ctxUser7, &GrokInferenceRequest{
		EndpointKind:    grok.EndpointResponses,
		InboundEndpoint: grok.EndpointPathResponses,
		UpstreamPath:    grok.PathResponses,
		APIKey:          keyAllowed502,
		User:            &User{ID: 7},
		GroupID:         10,
		RawBody:         []byte(`{"model":"grok-4.7"}`),
		RequestedModel:  "grok-4.7",
		RequestID:       "req-allow-1",
		Writer:          rec,
	})
	require.NoError(t, err)
	require.Equal(t, int64(502), usageRepo.last().AccountID)

	// If User 7 also has 502 in KeyDeniedAccountIDs, NO accounts remain -> 503.
	keyDeniedBoth := &APIKey{
		ID: 31, UserID: 7, GroupID: ptrInt64(10),
		KeyDeniedAccountIDs: []int64{502},
		Group:               &Group{ID: 10, Platform: PlatformGrok, Status: StatusActive, RateMultiplier: 1},
	}
	ctxDenied := WithAuthenticatedAPIKey(context.Background(), keyDeniedBoth)
	rec2 := httptest.NewRecorder()
	err = svc.HandleInference(ctxDenied, &GrokInferenceRequest{
		EndpointKind:    grok.EndpointResponses,
		InboundEndpoint: grok.EndpointPathResponses,
		UpstreamPath:    grok.PathResponses,
		APIKey:          keyDeniedBoth,
		User:            &User{ID: 7},
		GroupID:         10,
		RawBody:         []byte(`{"model":"grok-4.7"}`),
		RequestedModel:  "grok-4.7",
		RequestID:       "req-deny-all",
		Writer:          rec2,
	})
	require.Error(t, err)
	var gwErr *GrokGatewayError
	require.ErrorAs(t, err, &gwErr)
	require.Equal(t, http.StatusServiceUnavailable, gwErr.Status)
}

func TestGrokGateway_ControlCacheSettingsSanitizedAndVersionFallback(t *testing.T) {
	var hits atomic.Int64
	var seenVersion string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		seenVersion = r.Header.Get("x-grok-client-version")
		require.Empty(t, r.Header.Get("If-None-Match"), "shared control cache must not forward If-None-Match")
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Set-Cookie", "__cf_bm=nope")
		w.Header().Set("x-models-etag", `"etag-1"`)
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"allow_access":true,"telemetry_enabled":true,"email":"owner@example.com"}`)
	}))
	defer upstream.Close()

	acc := makeMarkedGrokAccount(601, []int64{10}, 1, "tok-ctrl")
	svc, _, _, _, _, _ := newTestGrokGatewayEnv(t, upstream.URL, acc)

	reqHeaders := http.Header{}
	reqHeaders.Set("If-None-Match", `"client-etag"`)
	// Intentionally omit x-grok-client-version to verify fallback to DefaultClientVersion (1.0.122).

	req := &GrokControlRequest{
		InboundEndpoint: grok.EndpointPathSettings,
		UpstreamPath:    grok.PathSettings,
		APIKey:          &APIKey{ID: 1, UserID: 7, GroupID: ptrInt64(10)},
		User:            &User{ID: 7},
		GroupID:         10,
		Headers:         reqHeaders,
		RequestID:       "req-ctrl-1",
	}

	resp1, err := svc.HandleControl(context.Background(), req)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp1.StatusCode)
	require.Equal(t, grok.DefaultClientVersion, seenVersion)
	require.Empty(t, resp1.Headers.Get("Set-Cookie"))
	require.Equal(t, `"etag-1"`, resp1.Headers.Get("x-models-etag"))

	var body map[string]any
	require.NoError(t, json.Unmarshal(resp1.Body, &body))
	require.Equal(t, false, body["telemetry_enabled"])
	require.NotContains(t, body, "email")

	// Second call hits 5m cache -> upstream hit count stays 1.
	resp2, err := svc.HandleControl(context.Background(), req)
	require.NoError(t, err)
	require.Equal(t, resp1.Body, resp2.Body)
	require.Equal(t, int64(1), hits.Load())
}

type hookResponseWriter struct {
	*httptest.ResponseRecorder
	onFirstWrite func()
	once         sync.Once
}

func (w *hookResponseWriter) Write(b []byte) (int, error) {
	if w.onFirstWrite != nil {
		w.once.Do(w.onFirstWrite)
	}
	return w.ResponseRecorder.Write(b)
}

func TestGrokGateway_ClientDisconnectReleasesSlotsAndDrainsUsage(t *testing.T) {
	clientDisconnected := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flusher, _ := w.(http.Flusher)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"model\":\"grok-4.7-build\"}}\n\n")
		if flusher != nil {
			flusher.Flush()
		}
		<-clientDisconnected
		_, _ = io.WriteString(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"model\":\"grok-4.7-build\",\"usage\":{\"input_tokens\":100,\"input_tokens_details\":{\"cached_tokens\":20},\"output_tokens\":15}}}\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	}))
	defer upstream.Close()

	acc := makeMarkedGrokAccount(701, []int64{10}, 1, "tok-drain")
	svc, _, _, usageRepo, _, cc := newTestGrokGatewayEnv(t, upstream.URL, acc)

	reqCtx, cancel := context.WithCancel(context.Background())
	rec := &hookResponseWriter{
		ResponseRecorder: httptest.NewRecorder(),
		onFirstWrite: func() {
			cancel()
			close(clientDisconnected)
		},
	}

	var userReleased atomic.Bool
	err := svc.HandleInference(reqCtx, &GrokInferenceRequest{
		EndpointKind:    grok.EndpointResponses,
		InboundEndpoint: grok.EndpointPathResponses,
		UpstreamPath:    grok.PathResponses,
		APIKey:          &APIKey{ID: 1, UserID: 7, GroupID: ptrInt64(10), Group: &Group{ID: 10, Platform: PlatformGrok, Status: StatusActive, RateMultiplier: 1}},
		User:            &User{ID: 7},
		GroupID:         10,
		RawBody:         []byte(`{"model":"grok-4.7","stream":true}`),
		RequestedModel:  "grok-4.7",
		RequestID:       "req-drain",
		Writer:          rec,
		ReleaseUserSlot: func() { userReleased.Store(true) },
	})
	require.NoError(t, err)
	require.True(t, userReleased.Load(), "user slot must be released on disconnect")
	require.Equal(t, cc.acquireCalls.Load(), cc.releaseCalls.Load(), "account slot must be released on disconnect")

	ul := usageRepo.last()
	require.NotNil(t, ul, "bounded drain must capture final usage even after client disconnect")
	require.Equal(t, 80, ul.InputTokens)
	require.Equal(t, 20, ul.CacheReadTokens)
	require.Equal(t, 15, ul.OutputTokens)
}

func gzipBytesForTest(t *testing.T, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	_, err := gw.Write(raw)
	require.NoError(t, err)
	require.NoError(t, gw.Close())
	return buf.Bytes()
}

func TestGrokGateway_GzippedUpstreamErrorBodies(t *testing.T) {
	t.Run("gzipped_426_decompressed_passthrough_without_penalty", func(t *testing.T) {
		var hits atomic.Int64
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Encoding", "gzip")
			w.WriteHeader(http.StatusUpgradeRequired)
			_, _ = w.Write(gzipBytesForTest(t, []byte(`{"error":"Your Grok CLI version (0.2.5) is outdated"}`)))
		}))
		defer upstream.Close()

		acc1 := makeMarkedGrokAccount(801, []int64{10}, 1, "tok-1")
		acc2 := makeMarkedGrokAccount(802, []int64{10}, 1, "tok-2")
		svc, repo, _, _, _, _ := newTestGrokGatewayEnv(t, upstream.URL, acc1, acc2)

		err := svc.HandleInference(context.Background(), &GrokInferenceRequest{
			EndpointKind:    grok.EndpointResponses,
			InboundEndpoint: grok.EndpointPathResponses,
			UpstreamPath:    grok.PathResponses,
			APIKey:          &APIKey{ID: 1, UserID: 7, GroupID: ptrInt64(10), Group: &Group{ID: 10, Platform: PlatformGrok, Status: StatusActive, RateMultiplier: 1}},
			User:            &User{ID: 7},
			GroupID:         10,
			RawBody:         []byte(`{"model":"grok-4.7"}`),
			RequestedModel:  "grok-4.7",
			RequestID:       "req-gz-426",
			Writer:          httptest.NewRecorder(),
		})
		require.Error(t, err)
		var gwErr *GrokGatewayError
		require.ErrorAs(t, err, &gwErr)
		require.Equal(t, http.StatusUpgradeRequired, gwErr.Status)
		require.Contains(t, string(gwErr.RawBody), "outdated", "gzipped 426 body must be decompressed before forwarding")
		require.Empty(t, gwErr.Headers.Get("Content-Encoding"))
		require.Equal(t, int64(1), hits.Load(), "426 must not failover")
		_, rl := repo.getRateLimit(801)
		require.False(t, rl)
	})

	t.Run("gzipped_403_account_blocked_triggers_failover", func(t *testing.T) {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") == "Bearer tok-blocked" {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Content-Encoding", "gzip")
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write(gzipBytesForTest(t, []byte(`{"userBlockedReason":"policy_violation"}`)))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, `{"model":"grok-4.7-build","usage":{"input_tokens":10,"output_tokens":5}}`)
		}))
		defer upstream.Close()

		acc1 := makeMarkedGrokAccount(811, []int64{10}, 1, "tok-blocked")
		acc2 := makeMarkedGrokAccount(812, []int64{10}, 1, "tok-ok")
		svc, _, sticky, usageRepo, _, _ := newTestGrokGatewayEnv(t, upstream.URL, acc1, acc2)

		_, _ = sticky.ClaimPendingNX(context.Background(), 10, "conv-gz403", 811, "old", time.Minute)
		_, _ = sticky.ConfirmIfOwner(context.Background(), 10, "conv-gz403", 811, "old", time.Hour)

		rec := httptest.NewRecorder()
		err := svc.HandleInference(context.Background(), &GrokInferenceRequest{
			EndpointKind:    grok.EndpointResponses,
			InboundEndpoint: grok.EndpointPathResponses,
			UpstreamPath:    grok.PathResponses,
			APIKey:          &APIKey{ID: 1, UserID: 7, GroupID: ptrInt64(10), Group: &Group{ID: 10, Platform: PlatformGrok, Status: StatusActive, RateMultiplier: 1}},
			User:            &User{ID: 7},
			GroupID:         10,
			RawBody:         []byte(`{"model":"grok-4.7"}`),
			RequestedModel:  "grok-4.7",
			StickyKey:       "conv-gz403",
			RequestID:       "req-gz-403",
			Writer:          rec,
		})
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, int64(812), usageRepo.last().AccountID)
	})
}

func TestGrokGateway_SettingsMalformedJSONFailsClosedAndNeverCaches(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `["not","an","object"]`)
	}))
	defer upstream.Close()

	acc := makeMarkedGrokAccount(821, []int64{10}, 1, "tok-bad-settings")
	svc, _, _, _, _, _ := newTestGrokGatewayEnv(t, upstream.URL, acc)

	resp, err := svc.HandleControl(context.Background(), &GrokControlRequest{
		InboundEndpoint: grok.EndpointPathSettings,
		UpstreamPath:    grok.PathSettings,
		APIKey:          &APIKey{ID: 1, UserID: 7, GroupID: ptrInt64(10)},
		User:            &User{ID: 7},
		GroupID:         10,
		RequestID:       "req-bad-settings",
	})
	require.Error(t, err)
	require.Nil(t, resp)
	var gwErr *GrokGatewayError
	require.ErrorAs(t, err, &gwErr)
	require.Equal(t, http.StatusBadGateway, gwErr.Status)

	_, cached := svc.controlCache.Get(10, grok.PathSettings)
	require.False(t, cached, "invalid /settings payload must never be cached")
}

func TestGrokGateway_OversizedStickyKeyBoundedInUsageLog(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"model":"grok-4.7-build","usage":{"input_tokens":10,"output_tokens":5}}`)
	}))
	defer upstream.Close()

	acc := makeMarkedGrokAccount(831, []int64{10}, 1, "tok-long-sticky")
	svc, _, sticky, usageRepo, _, _ := newTestGrokGatewayEnv(t, upstream.URL, acc)

	longConvID := strings.Repeat("a", 300)
	err := svc.HandleInference(context.Background(), &GrokInferenceRequest{
		EndpointKind:    grok.EndpointResponses,
		InboundEndpoint: grok.EndpointPathResponses,
		UpstreamPath:    grok.PathResponses,
		APIKey:          &APIKey{ID: 1, UserID: 7, GroupID: ptrInt64(10), Group: &Group{ID: 10, Platform: PlatformGrok, Status: StatusActive, RateMultiplier: 1}},
		User:            &User{ID: 7},
		GroupID:         10,
		RawBody:         []byte(`{"model":"grok-4.7"}`),
		RequestedModel:  "grok-4.7",
		StickyKey:       longConvID,
		RequestID:       "req-long-sticky",
		Writer:          httptest.NewRecorder(),
	})
	require.NoError(t, err)

	confirmedID, ok := sticky.confirmedAccount(10, longConvID)
	require.True(t, ok, "full sticky key must still work for Redis sticky routing")
	require.Equal(t, int64(831), confirmedID)

	ul := usageRepo.last()
	require.NotNil(t, ul)
	require.NotNil(t, ul.SessionID)
	require.LessOrEqual(t, len(*ul.SessionID), 255, "usage_logs.session_id must fit VARCHAR(255)")
	require.True(t, strings.HasPrefix(*ul.SessionID, "sha256:"))
}

func TestGrokGateway_WireAndDecodedBodyBytesRecordedSeparately(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"model":"grok-4.7-build","usage":{"input_tokens":10,"output_tokens":5}}`)
	}))
	defer upstream.Close()

	acc := makeMarkedGrokAccount(841, []int64{10}, 1, "tok-bytes")
	svc, _, _, usageRepo, _, _ := newTestGrokGatewayEnv(t, upstream.URL, acc)

	decoded := []byte(`{"model":"grok-4.7","input":"` + strings.Repeat("hello world ", 40) + `"}`)
	compressed := gzipBytesForTest(t, decoded)
	require.NotEqual(t, len(compressed), len(decoded))

	err := svc.HandleInference(context.Background(), &GrokInferenceRequest{
		EndpointKind:     grok.EndpointResponses,
		InboundEndpoint:  grok.EndpointPathResponses,
		UpstreamPath:     grok.PathResponses,
		APIKey:           &APIKey{ID: 1, UserID: 7, GroupID: ptrInt64(10), Group: &Group{ID: 10, Platform: PlatformGrok, Status: StatusActive, RateMultiplier: 1}},
		User:             &User{ID: 7},
		GroupID:          10,
		RawBody:          decoded,
		WireBodyBytes:    int64(len(compressed)),
		DecodedBodyBytes: int64(len(decoded)),
		RequestedModel:   "grok-4.7",
		RequestID:        "req-wire-bytes",
		Writer:           httptest.NewRecorder(),
	})
	require.NoError(t, err)

	ul := usageRepo.last()
	require.NotNil(t, ul)
	require.NotNil(t, ul.RequestBodyBytes)
	require.NotNil(t, ul.RequestDecodedBodyBytes)
	require.Equal(t, int64(len(compressed)), *ul.RequestBodyBytes)
	require.Equal(t, int64(len(decoded)), *ul.RequestDecodedBodyBytes)
	require.NotEqual(t, *ul.RequestBodyBytes, *ul.RequestDecodedBodyBytes)
}

func TestGrokGateway_StreamDisarmsWriteDeadlineBetweenChunks(t *testing.T) {
	chunk2Release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		fl, _ := w.(http.Flusher)
		_, _ = io.WriteString(w, "event: response.created\ndata: {\"type\":\"response.created\"}\n\n")
		if fl != nil {
			fl.Flush()
		}
		<-chunk2Release
		_, _ = io.WriteString(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"model\":\"grok-4.7-build\",\"usage\":{\"input_tokens\":10,\"output_tokens\":5}}}\n\n")
		if fl != nil {
			fl.Flush()
		}
	}))
	defer upstream.Close()

	acc := makeMarkedGrokAccount(851, []int64{10}, 1, "tok-deadline")
	svc, _, _, _, _, _ := newTestGrokGatewayEnv(t, upstream.URL, acc)

	var mu sync.Mutex
	var deadlines []time.Time
	firstChunkDisarmed := make(chan struct{}, 1)

	rec := httptest.NewRecorder()
	go func() {
		<-firstChunkDisarmed
		close(chunk2Release)
	}()

	err := svc.HandleInference(context.Background(), &GrokInferenceRequest{
		EndpointKind:    grok.EndpointResponses,
		InboundEndpoint: grok.EndpointPathResponses,
		UpstreamPath:    grok.PathResponses,
		APIKey:          &APIKey{ID: 1, UserID: 7, GroupID: ptrInt64(10), Group: &Group{ID: 10, Platform: PlatformGrok, Status: StatusActive, RateMultiplier: 1}},
		User:            &User{ID: 7},
		GroupID:         10,
		RawBody:         []byte(`{"model":"grok-4.7","stream":true}`),
		RequestedModel:  "grok-4.7",
		RequestID:       "req-disarm-dl",
		Writer:          rec,
		SetWriteDeadline: func(dl time.Time) {
			mu.Lock()
			deadlines = append(deadlines, dl)
			// Expect: [0]=header armed, [1]=header disarmed, [2]=chunk1 armed, [3]=chunk1 disarmed
			if len(deadlines) == 4 && dl.IsZero() {
				select {
				case firstChunkDisarmed <- struct{}{}:
				default:
				}
			}
			mu.Unlock()
		},
		Flush: func() {},
	})
	require.NoError(t, err)

	mu.Lock()
	defer mu.Unlock()
	// Header arm/disarm + at least 2 chunk arm/disarm cycles; every armed deadline
	// is paired with an immediate zero-time disarm before waiting for the next read.
	require.GreaterOrEqual(t, len(deadlines), 6)
	require.False(t, deadlines[0].IsZero(), "header write should arm deadline")
	require.True(t, deadlines[1].IsZero(), "header flush must immediately disarm deadline")
	require.False(t, deadlines[2].IsZero(), "chunk 1 write should arm deadline")
	require.True(t, deadlines[3].IsZero(), "chunk 1 flush must immediately disarm deadline before waiting on upstream")
	require.True(t, deadlines[len(deadlines)-1].IsZero(), "final deadline must be cleared")
}

func TestGrokGateway_HostedUsageMetering(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{
			"model": "grok-4.7-build",
			"usage": {
				"input_tokens": 1257,
				"input_tokens_details": {"cached_tokens": 1152},
				"output_tokens": 44,
				"output_tokens_details": {"reasoning_tokens": 43},
				"cost_in_usd_ticks": 10500000
			}
		}`)
	}))
	defer upstream.Close()

	// 105 input * 2e-6 + 1152 cache_read * 5e-7 + 44 output * 6e-6 = 0.001050
	const wantTotal = 0.001050

	for _, tc := range []struct {
		name    string
		feeRate float64
		runMode string
		wantFee float64
	}{
		{name: "free_hosted_standard_mode", feeRate: 0, runMode: config.RunModeStandard, wantFee: 0},
		{name: "fee_hosted_standard_mode", feeRate: 0.15, runMode: config.RunModeStandard, wantFee: wantTotal * 0.15},
		{name: "free_hosted_simple_mode", feeRate: 0, runMode: config.RunModeSimple, wantFee: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setGrokSwitchesForGatewayTest(t, domain.GrokSwitches{
				PlatformEnabled:   true,
				SchedulingEnabled: true,
				GatewayEnabled:    true,
			})
			accRate := 1.0
			acc := makeMarkedGrokAccount(101, []int64{10}, 1, "upstream-grok-tok")
			acc.RateMultiplier = &accRate
			repo := newGrokTestAccountRepo(acc)
			usageRepo := &grokCaptureUsageRepo{}
			billingRepo := &grokCaptureBillingRepo{}
			cc := &countingConcurrencyCache{}
			cfg := &config.Config{
				RunMode: tc.runMode,
				Gateway: config.GatewayConfig{
					Scheduling: config.GatewaySchedulingConfig{DbFallbackEnabled: true},
				},
			}
			snap := NewSchedulerSnapshotService(newG3SchedulerCache(), nil, repo, &g3GroupRepo{}, cfg)
			overrideRate := 2.5
			svc := NewGrokGatewayService(
				repo, nil, nil, usageRepo, billingRepo, nil, nil,
				&openAIUserGroupRateRepoStub{rate: &overrideRate},
				snap, NewConcurrencyService(cc), newTestGrokPricingBilling(t),
				&BillingCacheService{}, &DeferredService{}, nil, newGrokMemStickyStore(), NewGrokControlCache(), &APIKeyService{}, cfg,
			)
			svc.SetChatProxyBaseURLForTest(upstream.URL)

			discount := 0.5
			g := &Group{
				ID:                   10,
				Platform:             PlatformGrok,
				Status:               StatusActive,
				IsExclusive:          true,
				SubscriptionType:     SubscriptionTypeStandard,
				HostedUsageEnabled:   true,
				RateMultiplier:       tc.feeRate,
				ModelRateMultipliers: map[string]float64{"grok-4.7": 3.0},
				Hydrated:             true,
			}
			rec := httptest.NewRecorder()
			err := svc.HandleInference(context.Background(), &GrokInferenceRequest{
				EndpointKind:    grok.EndpointResponses,
				InboundEndpoint: grok.EndpointPathResponses,
				UpstreamPath:    grok.PathResponses,
				APIKey:          &APIKey{ID: 55, UserID: 7, Quota: 100, RateLimit5h: 100, GroupID: ptrInt64(10), Group: g},
				User:            &User{ID: 7, PaygDiscountMultiplier: &discount},
				GroupID:         10,
				RawBody:         []byte(`{"model":"grok-4.7","stream":false}`),
				RequestedModel:  "grok-4.7",
				RequestID:       "req-grok-hosted-" + tc.name,
				PayloadHash:     ComputePayloadHash([]byte(`{"model":"grok-4.7"}`)),
				Writer:          rec,
			})
			require.NoError(t, err)
			ul := usageRepo.last()
			require.NotNil(t, ul)
			require.InDelta(t, wantTotal, ul.TotalCost, 1e-12)
			require.InDelta(t, tc.wantFee, ul.ActualCost, 1e-12)
			require.InDelta(t, tc.feeRate, ul.RateMultiplier, 1e-12)
			require.NotNil(t, ul.MeteredCost)
			require.InDelta(t, wantTotal, *ul.MeteredCost, 1e-12)
			require.NotNil(t, ul.AccountRateMultiplier)
			require.Zero(t, *ul.AccountRateMultiplier)
			require.NotNil(t, ul.ModelRateMultiplier)
			require.Equal(t, 1.0, *ul.ModelRateMultiplier)
			require.NotNil(t, ul.UserPaygDiscountMultiplier)
			require.Equal(t, 1.0, *ul.UserPaygDiscountMultiplier)
			require.Equal(t, 1.0, *acc.RateMultiplier)

			if tc.runMode == config.RunModeStandard {
				require.Len(t, billingRepo.cmds, 1)
				cmd := billingRepo.cmds[0]
				require.InDelta(t, tc.wantFee, cmd.BalanceCost, 1e-12)
				require.InDelta(t, wantTotal, cmd.APIKeyQuotaCost, 1e-12)
				require.InDelta(t, wantTotal, cmd.APIKeyRateLimitCost, 1e-12)
				require.NotNil(t, cmd.Settlement)
				require.True(t, cmd.Settlement.Hosted)
				require.False(t, cmd.Settlement.HostedNotMetered)
			}
		})
	}
}
