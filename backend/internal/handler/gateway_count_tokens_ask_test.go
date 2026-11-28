//go:build unit

package handler

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

// count_tokens on a free pricing tier answers 404 right after the model
// check: before the group's model block (no 403), the request shape,
// billing, device checks and selection. The handler has no services, so
// any of those would panic.
func TestCountTokensAskTier404BeforeModelBlockAndDeviceCheck(t *testing.T) {
	gin.SetMode(gin.TestMode)
	min, max, step := decimal.RequireFromString("0.3"), decimal.RequireFromString("0.6"), decimal.RequireFromString("0.05")
	plan := "pro"
	gid := int64(30)
	group := &service.Group{ID: gid, Name: "T1-Ask", Platform: service.PlatformAnthropic, Status: service.StatusActive,
		SubscriptionType: service.SubscriptionTypeStandard, RateMultiplier: 1, MarketTier: true, MarketPlan: &plan,
		MarketPricing: service.MarketPricingAsk, MarketAskMin: &min, MarketAskMax: &max, MarketAskStep: &step,
		BlockedModelPatterns: []string{"claude-*"}}
	run := func(g *service.Group) *httptest.ResponseRecorder {
		key := &service.APIKey{ID: 5, UserID: 9, GroupID: &gid, Group: g, Status: service.StatusActive,
			User: &service.User{ID: 9, Status: service.StatusActive}}
		h := &GatewayHandler{}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages/count_tokens",
			bytes.NewBufferString(`{"model":"claude-sonnet-4-5","messages":[{"role":"user","content":"hi"}]}`))
		c.Set(string(middleware2.ContextKeyAPIKey), key)
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 9})
		h.CountTokens(c)
		return w
	}
	w := run(group)
	require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "not_found_error")

	// A fixed tier with the same block keeps the 403.
	fixed := *group
	fixed.MarketPricing, fixed.MarketAskMin, fixed.MarketAskMax, fixed.MarketAskStep = service.MarketPricingFixed, nil, nil, nil
	w = run(&fixed)
	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
}
