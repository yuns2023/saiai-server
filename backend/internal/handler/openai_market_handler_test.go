//go:build unit

package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestOpenAIMarketHandlerResponsesAndWSRejections(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &OpenAIGatewayHandler{}

	// 1. MARKET_CAP_REQUIRED on ask tier without buyer cap -> 403 + x-should-retry: false.
	tierID := int64(50)
	askTier := &service.Group{
		ID:            tierID,
		Platform:      service.PlatformOpenAI,
		MarketTier:    true,
		MarketPricing: service.MarketPricingAsk,
		Hydrated:      true,
	}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	handled := h.writeMarketCapRequired(c, &service.APIKey{ID: 1, UserID: 2, GroupID: &tierID, Group: askTier}, false)
	require.True(t, handled)
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Equal(t, "false", w.Header().Get("x-should-retry"))
	var payload map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payload))
	errObj, _ := payload["error"].(map[string]any)
	require.Equal(t, service.MarketCapRequiredType, errObj["type"])

	// 2. MARKET_NO_SELLER_UNDER_CAP selection error -> 503 + x-should-retry: false.
	w2 := httptest.NewRecorder()
	c2, _ := gin.CreateTestContext(w2)
	c2.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	handled = h.writeMarketAskSelectionError(c2, service.ErrMarketNoSellerUnderCap, true, false)
	require.True(t, handled)
	require.Equal(t, http.StatusServiceUnavailable, w2.Code)
	require.Equal(t, "false", w2.Header().Get("x-should-retry"))
	require.Contains(t, w2.Body.String(), service.MarketNoSellerUnderCapType)

	// 3. WS market error mapping: mid-session unlist / cap missing / no seller under cap.
	w3 := httptest.NewRecorder()
	c3, _ := gin.CreateTestContext(w3)
	c3.Request = httptest.NewRequest(http.MethodGet, "/v1/responses", nil)

	rej, ok := openAIWSMarketRejectionFromErr(c3, service.ErrMarketListingInvalidated)
	require.True(t, ok)
	require.Equal(t, http.StatusServiceUnavailable, rej.status)
	require.Equal(t, "MARKET_LISTING_CHANGED", rej.errType)

	rej, ok = openAIWSMarketRejectionFromErr(c3, service.ErrMarketAskCapMissing)
	require.True(t, ok)
	require.Equal(t, http.StatusForbidden, rej.status)
	require.Equal(t, service.MarketCapRequiredType, rej.errType)

	rej, ok = openAIWSMarketRejectionFromErr(c3, service.ErrMarketNoSellerUnderCap)
	require.True(t, ok)
	require.Equal(t, http.StatusServiceUnavailable, rej.status)
	require.Equal(t, service.MarketNoSellerUnderCapType, rej.errType)

	// 4. AcquireAccountSlotForWaitPlan refuses AccountID <= 0 (never waits on account 0).
	ch := &ConcurrencyHelper{}
	streamStarted := false
	_, err := ch.AcquireAccountSlotForWaitPlan(c3, &service.AccountWaitPlan{AccountID: 0, MaxConcurrency: 1}, false, &streamStarted)
	require.Error(t, err)
	require.Contains(t, err.Error(), "account id")
}
