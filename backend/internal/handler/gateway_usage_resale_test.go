//go:build unit

package handler

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func mustDec(t *testing.T, s string) *decimal.Decimal {
	t.Helper()
	v, err := decimal.NewFromString(s)
	require.NoError(t, err)
	return &v
}

// resaleBannedKeys must never appear anywhere in a resale key's /v1/usage
// response: they leak the owner's cost, balance, billing source, plan, hosting
// fee, subscription, or the resale rate itself.
var resaleBannedKeys = []string{
	"cost", "metered_cost", "rate_multiplier", "market_pricing_mode",
	"balance", "billing", "billing_mode", "planName", "hosted_fee_rate",
	"usage_basis", "usage_cost", "resale_rate",
}

// assertNoBannedKeys walks the decoded JSON and fails on any banned key, at any
// depth. "actual_cost" (the buyer amount) is allowed; "cost" alone is not, and
// anything starting with "subscription" is refused.
func assertNoBannedKeys(t *testing.T, v any, path string) {
	t.Helper()
	switch node := v.(type) {
	case map[string]any:
		for k, child := range node {
			for _, bad := range resaleBannedKeys {
				if k == bad {
					t.Fatalf("banned key %q at %s", k, path)
				}
			}
			if strings.HasPrefix(k, "subscription") {
				t.Fatalf("subscription key %q at %s", k, path)
			}
			assertNoBannedKeys(t, child, path+"."+k)
		}
	case []any:
		for i, child := range node {
			assertNoBannedKeys(t, child, path)
			_ = i
		}
	}
}

func serveResaleUsage(t *testing.T, repo *usageViewsRepoStub, apiKey *service.APIKey, rawQuery string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	url := "/v1/usage"
	if rawQuery != "" {
		url += "?" + rawQuery
	}
	c.Request = httptest.NewRequest(http.MethodGet, url, nil)
	c.Set(string(middleware2.ContextKeyAPIKey), apiKey)
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: apiKey.UserID})
	h := &GatewayHandler{
		usageService: service.NewUsageService(repo, nil, nil, nil),
		cfg:          &config.Config{JWT: config.JWTConfig{Secret: usageViewsTestSecret}},
	}
	h.Usage(c)
	var body map[string]any
	if rec.Body.Len() > 0 {
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
	}
	return rec, body
}

func resaleKey() *service.APIKey {
	// The snapshot says ordinary; the DB (authoritative read) decides resale.
	return &service.APIKey{ID: 100, UserID: 7, Status: service.StatusAPIKeyActive}
}

func resaleDBView(rate float64) *usagestats.APIKeyAuthoritativeUsage {
	r := rate
	return &usagestats.APIKeyAuthoritativeUsage{Found: true, ResaleRate: &r, Quota: 10, QuotaUsed: 3, Status: service.StatusAPIKeyActive}
}

func TestResaleUsageDefaultViewWhitelist(t *testing.T) {
	buyer := 0.75
	repo := &usageViewsRepoStub{
		authView: resaleDBView(0.3),
		resaleUsage: &usagestats.ResaleBuyerUsage{
			Total: usagestats.ResaleBuyerSummary{Requests: 2, TotalTokens: 10, ActualCost: 1.5, Partial: true},
			Range: usagestats.ResaleBuyerSummary{Requests: 2, ActualCost: 1.5},
			ModelStats: []usagestats.ResaleBuyerModelStat{
				{Model: "fable", Requests: 2, ActualCost: 1.5},
			},
		},
		listLogs: []service.UsageLog{
			{ID: 1, Model: "fable", CreatedAt: time.Now(), BuyerCost: &buyer},
			{ID: 2, Model: "fable", CreatedAt: time.Now()}, // NULL buyer cost
		},
	}
	rec, body := serveResaleUsage(t, repo, resaleKey(), "")
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "resale", body["usage_view"])
	require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))

	// Quota alias + top-level remaining in buyer dollars from the DB read.
	quota := body["quota"].(map[string]any)
	require.Equal(t, float64(10), quota["limit"])
	require.Equal(t, float64(3), quota["used"])
	require.Equal(t, float64(7), quota["remaining"])
	require.Equal(t, float64(7), body["remaining"])
	keyLimits := body["key_limits"].(map[string]any)
	require.Equal(t, true, keyLimits["configured"])

	// The buyer sees buyer_cost as actual_cost, with the partial flag.
	usage := body["usage"].(map[string]any)
	total := usage["total"].(map[string]any)
	require.Equal(t, 1.5, total["actual_cost"])
	require.Equal(t, true, total["partial"])

	// Recent rows: NULL buyer cost renders actual_cost null.
	recent := body["recent_usage"].(map[string]any)
	records := recent["records"].([]any)
	require.Len(t, records, 2)
	require.Equal(t, 0.75, records[0].(map[string]any)["actual_cost"])
	require.Nil(t, records[1].(map[string]any)["actual_cost"])

	assertNoBannedKeys(t, body, "$")
}

func TestResaleUsageStatusFromAuthoritativeRow(t *testing.T) {
	// The DB row says disabled while the auth snapshot still says active; the
	// buyer response reports the authoritative status, consistent with isValid.
	view := resaleDBView(0.3)
	view.Status = service.StatusAPIKeyDisabled
	repo := &usageViewsRepoStub{authView: view}
	key := &service.APIKey{ID: 100, UserID: 7, Status: service.StatusAPIKeyActive}
	rec, body := serveResaleUsage(t, repo, key, "")
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, service.StatusAPIKeyDisabled, body["status"])
	require.Equal(t, false, body["isValid"])
}

func TestResaleUsageStatusPrecedence(t *testing.T) {
	past := time.Now().Add(-time.Hour)
	// A disabled key stays disabled (and invalid) even when it is also expired
	// or over quota — the admin status takes precedence.
	t.Run("disabled and expired", func(t *testing.T) {
		v := resaleDBView(0.3)
		v.Status = service.StatusAPIKeyDisabled
		v.ExpiresAt = &past
		_, body := serveResaleUsage(t, &usageViewsRepoStub{authView: v}, &service.APIKey{ID: 100, UserID: 7, Status: service.StatusAPIKeyActive}, "")
		require.Equal(t, service.StatusAPIKeyDisabled, body["status"])
		require.Equal(t, false, body["isValid"])
	})
	t.Run("disabled and exhausted", func(t *testing.T) {
		v := resaleDBView(0.3)
		v.Status = service.StatusAPIKeyDisabled
		v.Quota, v.QuotaUsed = 10, 10
		_, body := serveResaleUsage(t, &usageViewsRepoStub{authView: v}, &service.APIKey{ID: 100, UserID: 7, Status: service.StatusAPIKeyActive}, "")
		require.Equal(t, service.StatusAPIKeyDisabled, body["status"])
		require.Equal(t, false, body["isValid"])
	})
	// An active key over quota is exhausted but still valid (mirrors the owner path).
	t.Run("active and exhausted", func(t *testing.T) {
		v := resaleDBView(0.3)
		v.Quota, v.QuotaUsed = 10, 10
		_, body := serveResaleUsage(t, &usageViewsRepoStub{authView: v}, &service.APIKey{ID: 100, UserID: 7, Status: service.StatusAPIKeyActive}, "")
		require.Equal(t, service.StatusAPIKeyQuotaExhausted, body["status"])
		require.Equal(t, true, body["isValid"])
	})
}

func TestResaleUsageExpiresAtNullWhenUnset(t *testing.T) {
	repo := &usageViewsRepoStub{authView: resaleDBView(0.3)}
	_, body := serveResaleUsage(t, repo, resaleKey(), "")
	require.Contains(t, body, "expires_at")
	require.Nil(t, body["expires_at"])
	require.Contains(t, body, "days_until_expiry")
	require.Nil(t, body["days_until_expiry"])
}

func TestResaleUsageFailsClosed(t *testing.T) {
	// snapshot resale but DB ordinary -> 503, never the owner view.
	t.Run("snapshot resale, DB ordinary", func(t *testing.T) {
		key := &service.APIKey{ID: 100, UserID: 7, Status: service.StatusAPIKeyActive, ResaleRate: mustDec(t, "0.3"), User: &service.User{ID: 7, Balance: 999}}
		repo := &usageViewsRepoStub{authView: &usagestats.APIKeyAuthoritativeUsage{Found: true, ResaleRate: nil}}
		rec, _ := serveResaleUsage(t, repo, key, "")
		require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	})
	t.Run("DB read error", func(t *testing.T) {
		repo := &usageViewsRepoStub{authErr: errors.New("db down")}
		rec, _ := serveResaleUsage(t, repo, resaleKey(), "")
		require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	})
	t.Run("key row missing", func(t *testing.T) {
		repo := &usageViewsRepoStub{authView: &usagestats.APIKeyAuthoritativeUsage{Found: false}}
		rec, _ := serveResaleUsage(t, repo, resaleKey(), "")
		require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	})
}

func TestResaleUsageAnalyticsRefused(t *testing.T) {
	repo := &usageViewsRepoStub{authView: resaleDBView(0.3)}
	rec, body := serveResaleUsage(t, repo, resaleKey(), "view=analytics")
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Equal(t, "NOT_AVAILABLE_FOR_RESALE_KEY", body["error"].(map[string]any)["code"])
}

func TestResaleUsageRecordsRejectsOwnerFilters(t *testing.T) {
	for _, q := range []string{"view=records&group_id=5", "view=records&billing_type=0", "view=records&group_id="} {
		repo := &usageViewsRepoStub{authView: resaleDBView(0.3)}
		rec, body := serveResaleUsage(t, repo, resaleKey(), q)
		require.Equal(t, http.StatusBadRequest, rec.Code, q)
		require.Equal(t, "NOT_AVAILABLE_FOR_RESALE_KEY", body["error"].(map[string]any)["code"], q)
	}
}

func TestResaleUsageRecordsWhitelist(t *testing.T) {
	buyer := 0.42
	repo := &usageViewsRepoStub{
		authView: resaleDBView(0.3),
		records:  []service.UsageLog{{ID: 1, Model: "fable", CreatedAt: time.Now(), BuyerCost: &buyer}},
	}
	rec, body := serveResaleUsage(t, repo, resaleKey(), "view=records")
	require.Equal(t, http.StatusOK, rec.Code)
	require.True(t, repo.recordsQuery.ResaleOnly)
	assertNoBannedKeys(t, body, "$")
	records := body["records"].([]any)
	require.Equal(t, 0.42, records[0].(map[string]any)["actual_cost"])
}

func TestResaleRecentUsageReadFailure503(t *testing.T) {
	repo := &usageViewsRepoStub{authView: resaleDBView(0.3), listErr: errors.New("read down")}
	rec, _ := serveResaleUsage(t, repo, resaleKey(), "")
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
}
