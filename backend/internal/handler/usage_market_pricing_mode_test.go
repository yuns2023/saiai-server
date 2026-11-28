//go:build unit

package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/handler/admin"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// usage_logs.market_pricing_mode reaches every usage-log item of the user
// and admin usage APIs (list and single record): "ask" / "fixed" / null; on
// an ask row rate_multiplier is the locked ask.
type marketModeUsageRepo struct {
	service.UsageLogRepository
	rows []service.UsageLog
}

func (r *marketModeUsageRepo) ListWithFilters(_ context.Context, params pagination.PaginationParams, _ usagestats.UsageLogFilters) ([]service.UsageLog, *pagination.PaginationResult, error) {
	return r.rows, &pagination.PaginationResult{Total: int64(len(r.rows)), Page: params.Page, PageSize: params.PageSize, Pages: 1}, nil
}

func (r *marketModeUsageRepo) GetByID(_ context.Context, id int64) (*service.UsageLog, error) {
	for i := range r.rows {
		if r.rows[i].ID == id {
			row := r.rows[i]
			return &row, nil
		}
	}
	return nil, service.ErrUsageLogNotFound
}

func marketModeRows() []service.UsageLog {
	ask, fixed := service.MarketPricingAsk, service.MarketPricingFixed
	return []service.UsageLog{
		{ID: 1, UserID: 42, RequestID: "r1", Model: "claude-x", RateMultiplier: 0.35, MarketPricingMode: &ask},
		{ID: 2, UserID: 42, RequestID: "r2", Model: "claude-x", RateMultiplier: 0.3, MarketPricingMode: &fixed},
		{ID: 3, UserID: 42, RequestID: "r3", Model: "claude-x", RateMultiplier: 1},
	}
}

func usageItemsByID(t *testing.T, body []byte) map[int64]map[string]json.RawMessage {
	t.Helper()
	var envelope struct {
		Data struct {
			Items []map[string]json.RawMessage `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(body, &envelope), string(body))
	out := map[int64]map[string]json.RawMessage{}
	for _, item := range envelope.Data.Items {
		var id int64
		require.NoError(t, json.Unmarshal(item["id"], &id))
		out[id] = item
	}
	return out
}

func TestUsageAPIsSerializeMarketPricingMode(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &marketModeUsageRepo{rows: marketModeRows()}
	usageSvc := service.NewUsageService(repo, nil, nil, nil)
	user := NewUsageHandler(usageSvc, nil)
	adm := admin.NewUsageHandler(usageSvc, nil, nil, nil)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 42})
		c.Next()
	})
	r.GET("/usage", user.List)
	r.GET("/usage/:id", user.GetByID)
	r.GET("/admin/usage", adm.List)

	for _, path := range []string{"/usage", "/admin/usage"} {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		items := usageItemsByID(t, rec.Body.Bytes())
		require.Len(t, items, 3, path)
		require.JSONEq(t, `"ask"`, string(items[1]["market_pricing_mode"]), path)
		require.JSONEq(t, `0.35`, string(items[1]["rate_multiplier"]), "%s: the locked ask", path)
		require.JSONEq(t, `"fixed"`, string(items[2]["market_pricing_mode"]), path)
		raw, present := items[3]["market_pricing_mode"]
		require.True(t, present, "%s: the field is always present", path)
		require.Equal(t, "null", string(raw), path)
		require.NotContains(t, rec.Body.String(), "cap_rate", path)
	}

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/usage/1", nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var single struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &single))
	require.JSONEq(t, `"ask"`, string(single.Data["market_pricing_mode"]))
}
