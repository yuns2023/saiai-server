//go:build unit

package service

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/grok"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/stretchr/testify/require"
)

type fakeGrokUsageLogRepo struct {
	UsageLogRepository
	stats *usagestats.AccountStats
}

func (r *fakeGrokUsageLogRepo) GetAccountWindowStats(_ context.Context, _ int64, _ time.Time) (*usagestats.AccountStats, error) {
	return r.stats, nil
}

type grokUsageAccountRepo struct {
	*fakeGrokAccountRepo
}

func (r *grokUsageAccountRepo) UpdateExtra(_ context.Context, id int64, updates map[string]any) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	acc, ok := r.accounts[id]
	if !ok {
		return ErrAccountNotFound
	}
	if acc.Extra == nil {
		acc.Extra = make(map[string]any)
	}
	for k, v := range updates {
		acc.Extra[k] = v
	}
	return nil
}

func setGrokPlatformEnabledForUsageTest(t *testing.T, enabled bool) {
	t.Helper()
	prev := domain.CurrentGrokSwitches()
	domain.SetGrokSwitches(domain.GrokSwitches{
		PlatformEnabled: enabled,
	})
	t.Cleanup(func() {
		domain.SetGrokSwitches(prev)
	})
}

func TestAccountUsageService_GrokActivePersistAndPassiveRead(t *testing.T) {
	setGrokPlatformEnabledForUsageTest(t, true)

	repo := &grokUsageAccountRepo{fakeGrokAccountRepo: newFakeGrokAccountRepo()}
	repo.accounts[10] = &Account{
		ID:       10,
		Name:     "grok-test",
		Platform: PlatformGrok,
		Type:     AccountTypeOAuth,
		Status:   StatusActive,
		Credentials: map[string]any{
			"grok_v1":        true,
			"access_token":   "at-valid-1",
			"refresh_token":  "rt-valid-1",
			"expires_at":     time.Now().Add(2 * time.Hour).UTC().Format(time.RFC3339),
			"_token_version": int64(3),
			"_auth_version":  int64(2),
		},
		Extra: map[string]any{},
	}

	pct := 9.0
	billingCalls := 0
	client := &fakeGrokOAuthClient{
		billingFn: func(_ context.Context, accessToken, _ string) (*grok.BillingResponse, error) {
			billingCalls++
			require.Equal(t, "at-valid-1", accessToken)
			return &grok.BillingResponse{
				Config: &grok.BillingConfig{
					CurrentPeriod: &grok.BillingPeriod{
						Type:  "USAGE_PERIOD_TYPE_WEEKLY",
						Start: "2026-12-30T05:59:33.188+00:00",
						End:   "2027-01-06T05:59:33.188+00:00",
					},
					CreditUsagePercent:   &pct,
					IsUnifiedBillingUser: true,
					ProductUsage: []grok.BillingProductUsage{
						{Product: "Cursor", UsagePercent: 7.0},
						{Product: "GrokChat", UsagePercent: 2.0},
					},
				},
			}, nil
		},
	}

	oauthSvc := NewGrokOAuthService(repo, nil, nil, nil, nil, &grokStubTokenCache{}, nil, nil, nil)
	oauthSvc.SetClientForTest(client)

	usageLogRepo := &fakeGrokUsageLogRepo{
		stats: &usagestats.AccountStats{
			Requests:     20,
			Tokens:       103936,
			Cost:         0.2335,
			StandardCost: 0.2335,
			UserCost:     0.2335,
		},
	}
	usageCache := NewUsageCache()
	usageSvc := NewAccountUsageService(repo, usageLogRepo, nil, usageCache, nil)
	usageSvc.SetGrokOAuthService(oauthSvc)
	oauthSvc.SetUsageCacheInvalidator(usageSvc)

	// 1. Before any active query, passive returns empty source=passive without calling upstream.
	passiveEmpty, err := usageSvc.GetPassiveUsage(context.Background(), 10)
	require.NoError(t, err)
	require.Equal(t, "passive", passiveEmpty.Source)
	require.Nil(t, passiveEmpty.Grok)
	require.Equal(t, 0, billingCalls)

	// 2. Active query fetches once, returns utilization + window stats, and persists sanitized Extra.
	active, err := usageSvc.GetUsage(context.Background(), 10)
	require.NoError(t, err)
	require.Equal(t, "active", active.Source)
	require.NotNil(t, active.Grok)
	require.Equal(t, "weekly", active.Grok.PeriodType)
	require.InDelta(t, 9.0, active.Grok.Utilization, 1e-6)
	require.Len(t, active.Grok.ProductUsage, 2)
	require.NotNil(t, active.Grok.ResetsAt)
	require.NotNil(t, active.Grok.WindowStats)
	require.Equal(t, int64(20), active.Grok.WindowStats.Requests)
	require.Equal(t, 1, billingCalls)

	// 3. Second active call within TTL hits cache without calling upstream.
	activeCached, err := usageSvc.GetUsage(context.Background(), 10)
	require.NoError(t, err)
	require.NotNil(t, activeCached.Grok)
	require.InDelta(t, 9.0, activeCached.Grok.Utilization, 1e-6)
	require.Equal(t, 1, billingCalls)

	// 4. Passive query now reads persisted snapshot from Account.Extra with 0 upstream calls.
	passive, err := usageSvc.GetPassiveUsage(context.Background(), 10)
	require.NoError(t, err)
	require.Equal(t, "passive", passive.Source)
	require.NotNil(t, passive.Grok)
	require.InDelta(t, 9.0, passive.Grok.Utilization, 1e-6)
	require.Equal(t, "weekly", passive.Grok.PeriodType)
	require.Equal(t, 1, billingCalls)

	// 5. Bumping _auth_version fences out the old snapshot on passive load.
	repo.accounts[10].Credentials["_auth_version"] = int64(99)
	passiveFenced, err := usageSvc.GetPassiveUsage(context.Background(), 10)
	require.NoError(t, err)
	require.Nil(t, passiveFenced.Grok)
}

func TestAccountUsageService_GrokErrorsAndSwitchGate(t *testing.T) {
	setGrokPlatformEnabledForUsageTest(t, true)

	repo := &grokUsageAccountRepo{fakeGrokAccountRepo: newFakeGrokAccountRepo()}
	repo.accounts[11] = &Account{
		ID:       11,
		Name:     "grok-err",
		Platform: PlatformGrok,
		Type:     AccountTypeOAuth,
		Status:   StatusActive,
		Credentials: map[string]any{
			"grok_v1":        true,
			"access_token":   "at-1",
			"expires_at":     time.Now().Add(2 * time.Hour).UTC().Format(time.RFC3339),
			"_token_version": int64(1),
		},
		Extra: map[string]any{},
	}

	calls := 0
	client := &fakeGrokOAuthClient{
		billingFn: func(_ context.Context, _, _ string) (*grok.BillingResponse, error) {
			calls++
			return nil, &grok.OAuthError{
				Kind:        grok.ErrKindRateLimited,
				HTTPStatus:  http.StatusTooManyRequests,
				SafeMessage: "rate limited",
			}
		},
	}

	oauthSvc := NewGrokOAuthService(repo, nil, nil, nil, nil, &grokStubTokenCache{}, nil, nil, nil)
	oauthSvc.SetClientForTest(client)

	usageSvc := NewAccountUsageService(repo, nil, nil, NewUsageCache(), nil)
	usageSvc.SetGrokOAuthService(oauthSvc)

	// Degrades to UsageInfo.Error with negative cache.
	info, err := usageSvc.GetUsage(context.Background(), 11)
	require.NoError(t, err)
	require.Equal(t, "grok_quota_rate_limited", info.Error)
	require.Nil(t, info.Grok)
	require.Equal(t, 1, calls)

	info2, err := usageSvc.GetUsage(context.Background(), 11)
	require.NoError(t, err)
	require.Equal(t, "grok_quota_rate_limited", info2.Error)
	require.Equal(t, 1, calls)

	// Cache invalidation allows a fresh fetch.
	usageSvc.InvalidateGrokUsageCache(11)
	_, err = usageSvc.GetUsage(context.Background(), 11)
	require.NoError(t, err)
	require.Equal(t, 2, calls)

	// Platform switch off fails closed with ErrPlatformRetired.
	domain.SetGrokSwitches(domain.GrokSwitches{PlatformEnabled: false})
	_, err = usageSvc.GetUsage(context.Background(), 11)
	require.ErrorIs(t, err, ErrPlatformRetired)
	_, err = usageSvc.GetPassiveUsage(context.Background(), 11)
	require.ErrorIs(t, err, ErrPlatformRetired)
}

func TestAccountUsageService_Grok401ForcesRefreshAndExpiredOmitsWindowStats(t *testing.T) {
	// SchedulingEnabled is intentionally false; PlatformEnabled is true.
	setGrokPlatformEnabledForUsageTest(t, true)

	repo := &grokUsageAccountRepo{fakeGrokAccountRepo: newFakeGrokAccountRepo()}
	repo.accounts[12] = &Account{
		ID:       12,
		Name:     "grok-401-refresh",
		Platform: PlatformGrok,
		Type:     AccountTypeOAuth,
		Status:   StatusActive,
		Credentials: map[string]any{
			"grok_v1":        true,
			"access_token":   "at-stale-not-expired",
			"refresh_token":  "rt-good-1",
			"expires_at":     time.Now().Add(4 * time.Hour).UTC().Format(time.RFC3339),
			"_token_version": int64(1),
			"_auth_version":  int64(1),
		},
		Extra: map[string]any{},
	}

	pct := 25.0
	refreshCalls := 0
	billingTokens := []string{}
	client := &fakeGrokOAuthClient{
		refreshFn: func(_ context.Context, rt, _ string) (*grok.TokenResponse, error) {
			refreshCalls++
			require.Equal(t, "rt-good-1", rt)
			return &grok.TokenResponse{
				AccessToken:  "at-fresh-2",
				RefreshToken: "rt-good-2",
				ExpiresIn:    21600,
			}, nil
		},
		billingFn: func(_ context.Context, accessToken, _ string) (*grok.BillingResponse, error) {
			billingTokens = append(billingTokens, accessToken)
			if accessToken == "at-stale-not-expired" {
				return nil, &grok.OAuthError{
					Kind:        grok.ErrKindTransient,
					HTTPStatus:  http.StatusUnauthorized,
					SafeMessage: "unauthorized",
				}
			}
			// Return an already-expired billing period to verify WindowStats are omitted.
			return &grok.BillingResponse{
				Config: &grok.BillingConfig{
					CurrentPeriod: &grok.BillingPeriod{
						Type:  "USAGE_PERIOD_TYPE_WEEKLY",
						Start: "2020-01-01T00:00:00Z",
						End:   "2020-01-08T00:00:00Z",
					},
					CreditUsagePercent: &pct,
				},
			}, nil
		},
	}

	oauthSvc := NewGrokOAuthService(repo, nil, nil, nil, nil, &grokStubTokenCache{}, nil, nil, nil)
	oauthSvc.SetClientForTest(client)

	usageLogRepo := &fakeGrokUsageLogRepo{
		stats: &usagestats.AccountStats{Requests: 99, Cost: 12.34},
	}
	usageSvc := NewAccountUsageService(repo, usageLogRepo, nil, NewUsageCache(), nil)
	usageSvc.SetGrokOAuthService(oauthSvc)

	info, err := usageSvc.GetUsage(context.Background(), 12)
	require.NoError(t, err)
	require.Empty(t, info.Error)
	require.NotNil(t, info.Grok)
	require.InDelta(t, 25.0, info.Grok.Utilization, 1e-6)
	require.Equal(t, 1, refreshCalls)
	require.Equal(t, []string{"at-stale-not-expired", "at-fresh-2"}, billingTokens)
	require.Nil(t, info.Grok.WindowStats, "expired billing period must omit open-ended window stats")
}
