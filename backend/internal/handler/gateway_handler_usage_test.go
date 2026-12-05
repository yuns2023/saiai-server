//go:build unit

package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// ownerPathUsageRepo confirms the key as ordinary (the authoritative read runs
// for every key now) and makes the best-effort stats reads fail, so the
// owner-facing response carries quota/billing without usage sections — the same
// shape these tests asserted when usageService was nil.
type ownerPathUsageRepo struct {
	service.UsageLogRepository
}

func (ownerPathUsageRepo) GetAPIKeyAuthoritativeUsage(context.Context, int64) (*usagestats.APIKeyAuthoritativeUsage, error) {
	return &usagestats.APIKeyAuthoritativeUsage{Found: true}, nil
}

func (ownerPathUsageRepo) GetAPIKeyDashboardStats(context.Context, int64) (*usagestats.UserDashboardStats, error) {
	return nil, errors.New("no stats")
}

func (ownerPathUsageRepo) GetAPIKeyStatsAggregated(context.Context, int64, time.Time, time.Time) (*usagestats.UsageStats, error) {
	return nil, errors.New("no stats")
}

func (ownerPathUsageRepo) GetModelStatsWithFilters(context.Context, time.Time, time.Time, int64, int64, int64, int64, *int16, *bool, *int8, string, string) ([]usagestats.ModelStat, error) {
	return nil, errors.New("no stats")
}

func (ownerPathUsageRepo) ListWithFilters(context.Context, pagination.PaginationParams, usagestats.UsageLogFilters) ([]service.UsageLog, *pagination.PaginationResult, error) {
	return nil, nil, errors.New("no stats")
}

// ownerUsageHandler wires the usage service the authoritative read now requires.
func ownerUsageHandler() *GatewayHandler {
	return &GatewayHandler{usageService: service.NewUsageService(ownerPathUsageRepo{}, nil, nil, nil)}
}

func TestGatewayUsageReturnsSubscriptionAndKeyQuotaTogether(t *testing.T) {
	gin.SetMode(gin.TestMode)
	now := time.Now()
	dailyLimit := 10.0
	group := &service.Group{
		ID:               42,
		Name:             "Team subscription",
		SubscriptionType: service.SubscriptionTypeSubscription,
		DailyLimitUSD:    &dailyLimit,
	}
	user := &service.User{ID: 7, Balance: 99}
	apiKey := &service.APIKey{
		ID:        100,
		UserID:    user.ID,
		Status:    service.StatusAPIKeyActive,
		Quota:     20,
		QuotaUsed: 3,
		User:      user,
		Group:     group,
	}
	subscription := &service.UserSubscription{
		ID:               55,
		UserID:           user.ID,
		GroupID:          group.ID,
		Status:           service.SubscriptionStatusActive,
		ExpiresAt:        now.Add(48 * time.Hour),
		DailyWindowStart: ptrTime(now.Add(-time.Hour)),
		DailyUsageUSD:    4,
	}

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/usage", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), apiKey)
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: user.ID})
	c.Set(string(middleware2.ContextKeySubscription), subscription)

	ownerUsageHandler().Usage(c)

	require.Equal(t, http.StatusOK, recorder.Code)
	require.Equal(t, "no-store", recorder.Header().Get("Cache-Control"))
	require.Contains(t, recorder.Header().Values("Vary"), "Authorization")
	require.Contains(t, recorder.Header().Values("Vary"), "X-API-Key")

	var response map[string]any
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
	require.Equal(t, "quota_limited", response["mode"])
	require.Equal(t, "subscription", response["billing_mode"])
	require.Equal(t, "Team subscription", response["planName"])
	require.Equal(t, float64(17), response["remaining"])
	require.NotContains(t, response, "balance")

	quota := response["quota"].(map[string]any)
	require.Equal(t, float64(17), quota["remaining"])
	keyLimits := response["key_limits"].(map[string]any)
	require.Equal(t, true, keyLimits["configured"])
	require.NotNil(t, keyLimits["total"])
	billing := response["billing"].(map[string]any)
	require.Equal(t, "subscription", billing["type"])
	require.Equal(t, true, billing["available"])
	require.Equal(t, true, billing["shared"])
	sub := response["subscription"].(map[string]any)
	require.Equal(t, true, sub["shared"])
	require.Equal(t, float64(4), sub["daily_usage_usd"])
	require.Equal(t, float64(6), sub["remaining"])
	require.NotEmpty(t, sub["daily_reset_at"])
}

func TestGatewayUsageDoesNotFallBackToWalletWhenSubscriptionIsMissing(t *testing.T) {
	gin.SetMode(gin.TestMode)
	group := &service.Group{
		ID:               43,
		Name:             "Missing subscription",
		SubscriptionType: service.SubscriptionTypeSubscription,
	}
	user := &service.User{ID: 11, Balance: 500}
	apiKey := &service.APIKey{
		ID:     104,
		UserID: user.ID,
		Status: service.StatusAPIKeyActive,
		User:   user,
		Group:  group,
	}

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/usage", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), apiKey)
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: user.ID})

	ownerUsageHandler().Usage(c)

	require.Equal(t, http.StatusOK, recorder.Code)
	var response map[string]any
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
	require.Equal(t, "subscription", response["billing_mode"])
	require.Equal(t, "not_found", response["subscription_status"])
	require.NotContains(t, response, "balance")
	require.NotContains(t, response, "remaining")
	billing := response["billing"].(map[string]any)
	require.Equal(t, false, billing["available"])
}

func TestGatewayUsageReturnsWalletAndKeyQuotaTogether(t *testing.T) {
	gin.SetMode(gin.TestMode)
	user := &service.User{ID: 8, Balance: 9}
	apiKey := &service.APIKey{
		ID:        101,
		UserID:    user.ID,
		Status:    service.StatusAPIKeyActive,
		Quota:     25,
		QuotaUsed: 7,
		User:      user,
	}

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/usage", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), apiKey)
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: user.ID})

	ownerUsageHandler().Usage(c)

	require.Equal(t, http.StatusOK, recorder.Code)
	var response map[string]any
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
	require.Equal(t, "quota_limited", response["mode"])
	require.Equal(t, "balance", response["billing_mode"])
	require.Equal(t, float64(18), response["remaining"])
	require.NotContains(t, response, "balance")
	billing := response["billing"].(map[string]any)
	require.Equal(t, "wallet", billing["type"])
	require.Equal(t, true, billing["available"])
	require.Equal(t, false, billing["balance_visible"])
	require.NotContains(t, billing, "balance")
}

func TestGatewayUsageShowsWalletBalanceOnlyWithoutKeyLimits(t *testing.T) {
	gin.SetMode(gin.TestMode)
	user := &service.User{ID: 9, Balance: 13}
	apiKey := &service.APIKey{
		ID:     102,
		UserID: user.ID,
		Status: service.StatusAPIKeyActive,
		User:   user,
	}

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/usage", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), apiKey)
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: user.ID})

	ownerUsageHandler().Usage(c)

	require.Equal(t, http.StatusOK, recorder.Code)
	var response map[string]any
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
	require.Equal(t, "unrestricted", response["mode"])
	require.Equal(t, float64(13), response["balance"])
	require.Equal(t, float64(13), response["remaining"])
	keyLimits := response["key_limits"].(map[string]any)
	require.Equal(t, false, keyLimits["configured"])
	billing := response["billing"].(map[string]any)
	require.Equal(t, "wallet", billing["type"])
	require.Equal(t, true, billing["balance_visible"])
	require.Equal(t, float64(13), billing["balance"])
}

func TestGatewayUsageHidesWalletBalanceForWindowLimitOnly(t *testing.T) {
	gin.SetMode(gin.TestMode)
	user := &service.User{ID: 10, Balance: 27}
	apiKey := &service.APIKey{
		ID:          103,
		UserID:      user.ID,
		Status:      service.StatusAPIKeyActive,
		RateLimit1d: 8,
		User:        user,
	}

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/usage", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), apiKey)
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: user.ID})

	ownerUsageHandler().Usage(c)

	require.Equal(t, http.StatusOK, recorder.Code)
	var response map[string]any
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
	require.Equal(t, "quota_limited", response["mode"])
	require.NotContains(t, response, "balance")
	require.NotContains(t, response, "remaining")
	billing := response["billing"].(map[string]any)
	require.Equal(t, false, billing["balance_visible"])
}

func TestPublicKeyUsageRecordsDescribeNativeChatImages(t *testing.T) {
	path, media := "/chatgpt/backend-api/f/conversation", "image"
	records := publicKeyUsageRecords([]service.UsageLog{{
		Model: "gpt-5-6", InboundEndpoint: &path, MediaType: &media,
		ImageCount: 2, ActualCost: .05, TotalCost: .05, OutputCost: .04, RequestType: service.RequestTypeStream,
	}})
	require.Len(t, records, 1)
	require.Equal(t, "turn", records[0].BillingUnit)
	require.Equal(t, "unknown", records[0].TokenUsageSource)
	require.Equal(t, "image", *records[0].MediaType)
	require.Equal(t, 2, records[0].ImageCount)
	require.InDelta(t, .05, records[0].ActualCost, 1e-12)
	require.InDelta(t, .01, *records[0].NativeChatTurnCostUSD, 1e-12)
	require.InDelta(t, .04, *records[0].NativeChatImageCostUSD, 1e-12)
	require.Nil(t, records[0].ImageSize)
}

func TestPublicKeyUsageRecordsExcludeInternalIdentifiers(t *testing.T) {
	duration := 241
	logs := []service.UsageLog{{
		ID:                  91,
		UserID:              7,
		APIKeyID:            100,
		AccountID:           88,
		Model:               "claude-sonnet",
		InputTokens:         11,
		OutputTokens:        7,
		CacheCreationTokens: 3,
		CacheReadTokens:     5,
		ActualCost:          0.42,
		DurationMs:          &duration,
		RequestType:         service.RequestTypeStream,
		CreatedAt:           time.Unix(100, 0),
	}}

	encoded, err := json.Marshal(publicKeyUsageRecords(logs))
	require.NoError(t, err)
	var records []map[string]any
	require.NoError(t, json.Unmarshal(encoded, &records))
	require.Len(t, records, 1)
	require.Equal(t, float64(26), records[0]["total_tokens"])
	require.Equal(t, "stream", records[0]["request_type"])
	require.NotContains(t, records[0], "id")
	require.NotContains(t, records[0], "user_id")
	require.NotContains(t, records[0], "api_key_id")
	require.NotContains(t, records[0], "account_id")
	require.NotContains(t, records[0], "session_id")
	require.NotContains(t, records[0], "ip_address")
	// Non-ask rows (plain and fixed-tier market sales) keep the old shape.
	require.NotContains(t, records[0], "market_pricing_mode")
	require.NotContains(t, records[0], "rate_multiplier")
	fixed := service.MarketPricingFixed
	logs[0].MarketPricingMode, logs[0].RateMultiplier = &fixed, 0.3
	encoded, err = json.Marshal(publicKeyUsageRecords(logs))
	require.NoError(t, err)
	require.NotContains(t, string(encoded), "market_pricing_mode")
	require.NotContains(t, string(encoded), "rate_multiplier")

	// An ask sale adds its mode and the locked ask it was billed at.
	ask := service.MarketPricingAsk
	logs[0].MarketPricingMode, logs[0].RateMultiplier = &ask, 0.35
	encoded, err = json.Marshal(publicKeyUsageRecords(logs))
	require.NoError(t, err)
	require.Contains(t, string(encoded), `"market_pricing_mode":"ask"`)
	require.Contains(t, string(encoded), `"rate_multiplier":0.35`)
	require.NotContains(t, string(encoded), "cap")
}

func TestBuildSubscriptionUsageDetailsTreatsExpiredWindowsAsReset(t *testing.T) {
	dailyLimit := 12.0
	weeklyLimit := 30.0
	group := &service.Group{
		DailyLimitUSD:  &dailyLimit,
		WeeklyLimitUSD: &weeklyLimit,
	}
	now := time.Now()
	subscription := &service.UserSubscription{
		Status:            service.SubscriptionStatusActive,
		ExpiresAt:         now.Add(24 * time.Hour),
		DailyWindowStart:  ptrTime(now.Add(-25 * time.Hour)),
		WeeklyWindowStart: ptrTime(now.Add(-time.Hour)),
		DailyUsageUSD:     11,
		WeeklyUsageUSD:    9,
	}

	details := buildSubscriptionUsageDetails(group, subscription)

	require.Equal(t, float64(0), details["daily_usage_usd"])
	require.NotContains(t, details, "daily_reset_at")
	require.Equal(t, float64(9), details["weekly_usage_usd"])
	require.Equal(t, float64(12), details["remaining"])
	require.Contains(t, details, "weekly_reset_at")
	// The read-only query must not mutate the cached subscription object.
	require.Equal(t, float64(11), subscription.DailyUsageUSD)
	require.NotNil(t, subscription.DailyWindowStart)
}

func TestUsageAPIKeyStatusUsesRuntimeExpiry(t *testing.T) {
	expiresAt := time.Now().Add(-time.Minute)
	apiKey := &service.APIKey{
		Status:    service.StatusAPIKeyActive,
		ExpiresAt: &expiresAt,
	}
	require.Equal(t, service.StatusAPIKeyExpired, usageAPIKeyStatus(apiKey))
}

func ptrTime(value time.Time) *time.Time {
	return &value
}

func TestGatewayUsageHostedExemptionDoesNotExposeWallet(t *testing.T) {
	for _, quota := range []float64{0, 200} {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodGet, "/v1/usage", nil)
		c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{ID: 2, Status: service.StatusAPIKeyActive, Quota: quota,
			User:  &service.User{ID: 1, Balance: 999},
			Group: &service.Group{Platform: service.PlatformOpenAI, SubscriptionType: service.SubscriptionTypeStandard, IsExclusive: true, HostedUsageEnabled: true}})
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 1})
		ownerUsageHandler().Usage(c)
		require.Equal(t, http.StatusOK, recorder.Code)
		var response map[string]any
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
		require.Equal(t, "standard_reference", response["usage_basis"])
		require.NotContains(t, response, "balance")
		billing := response["billing"].(map[string]any)
		require.Equal(t, true, billing["available"])
		require.Equal(t, true, billing["charge_exempt"])
		require.Equal(t, false, billing["balance_visible"])
		require.NotContains(t, billing, "balance")
	}
}

func TestGatewayUsageHostedWithFeeUsesWallet(t *testing.T) {
	for _, balance := range []float64{0, 5} {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodGet, "/v1/usage", nil)
		c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{ID: 2, Status: service.StatusAPIKeyActive,
			User: &service.User{ID: 1, Balance: balance},
			Group: &service.Group{Platform: service.PlatformAnthropic, SubscriptionType: service.SubscriptionTypeStandard,
				IsExclusive: true, HostedUsageEnabled: true, RateMultiplier: 0.1}})
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 1})
		ownerUsageHandler().Usage(c)
		require.Equal(t, http.StatusOK, recorder.Code)
		var response map[string]any
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
		require.Equal(t, "自有账号托管", response["planName"])
		require.Equal(t, "standard_reference", response["usage_basis"])
		require.Equal(t, 0.1, response["hosted_fee_rate"])
		billing, ok := response["billing"].(map[string]any)
		require.True(t, ok)
		require.NotContains(t, billing, "charge_exempt", "a hosted group with a fee is charged")
		require.Equal(t, balance > 0, billing["available"], "availability follows the wallet")
	}
}
