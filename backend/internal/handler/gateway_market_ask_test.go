//go:build unit

package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

// Free pricing gateway answers at the handler (Messages).

const askHandlerTier = int64(53)

func askHandlerDec(s string) *decimal.Decimal {
	v := decimal.RequireFromString(s)
	return &v
}

func askHandlerGroup() *service.Group {
	g := anthropicGroup(askHandlerTier, service.ClaudeEntrypointPolicyOff)
	plan := "pro"
	g.MarketTier, g.MarketPlan, g.MarketPricing = true, &plan, service.MarketPricingAsk
	g.MarketAskMin, g.MarketAskMax, g.MarketAskStep = askHandlerDec("0.3"), askHandlerDec("0.6"), askHandlerDec("0.05")
	g.ClaudeOAuthRequestGateDisabled = true // the request-shape gate is not under test
	return g
}

// askHandlerStore: the registry poll and nothing else (the tests end
// before any admission).
type askHandlerStore struct {
	sharedMarketStore
	state *service.MarketDispatchState
}

func (s *askHandlerStore) LoadMarketDispatchState(context.Context) (*service.MarketDispatchState, error) {
	return s.state, nil
}

// countingConcurrency records the user wait counter and slot calls.
type countingConcurrency struct {
	stopReasonConcurrency
	mu           sync.Mutex
	waitCounts   int
	userAcquires int
}

func (c *countingConcurrency) IncrementWaitCount(ctx context.Context, id int64, max int) (bool, error) {
	c.mu.Lock()
	c.waitCounts++
	c.mu.Unlock()
	return true, nil
}

func (c *countingConcurrency) AcquireUserSlot(context.Context, int64, int, string) (bool, error) {
	c.mu.Lock()
	c.userAcquires++
	c.mu.Unlock()
	return false, nil // the user slot is busy: a wait would ping
}

// newAskHarness serves one listed setup-token account of the ask tier with
// the given ask; the registry reports market and free pricing as given.
func newAskHarness(t *testing.T, ask string, marketOn, freePricing bool) *entrypointHarness {
	t.Helper()
	h := newEntrypointHarness(t, map[int64]*service.Group{askHandlerTier: askHandlerGroup()}, askHandlerTier)
	owner := int64(5)
	acc := &h.lab.accounts[0]
	acc.Type, acc.OwnerUserID = service.AccountTypeSetupToken, &owner
	acc.Credentials = map[string]any{"access_token": "TEST_ONLY_SETUP", "base_url": h.upstreamU}
	acc.Extra = map[string]any{"claude_oauth_mode": service.ClaudeOAuthModeCarpool, "claude_oauth_carpool_device_limit": 5}
	acc.MarketGroupIDs = []int64{askHandlerTier}
	acc.MarketListing = &service.AccountMarketListing{GroupID: askHandlerTier, OwnerUserID: owner, Version: 2, AskRate: askHandlerDec(ask)}
	store := &askHandlerStore{state: &service.MarketDispatchState{Enabled: marketOn, FreePricingEnabled: freePricing,
		ListedAccountIDs: []int64{acc.ID},
		ListedQuotes:     []service.MarketListedQuote{{AccountID: acc.ID, GroupID: askHandlerTier, AskRate: askHandlerDec(ask)}}}}
	rt := service.NewMarketRuntime(store)
	require.True(t, rt.Refresh(context.Background()))
	h.handler.gatewayService.SetMarketRuntime(rt)
	return h
}

func askHandlerKey(h *entrypointHarness, capRate string) *service.APIKey {
	key := h.key(askHandlerTier)
	if capRate != "" {
		key.MarketMaxRate = askHandlerDec(capRate)
	}
	return key
}

func serveAskBuyer(t *testing.T, h *entrypointHarness, key *service.APIKey, body string, capture **gin.Context) *httptest.ResponseRecorder {
	t.Helper()
	return h.serve(t, key, entrypointT3CodeUA, body, func(c *gin.Context) {
		c.Request = c.Request.WithContext(service.WithAccountUserID(c.Request.Context(), h.user.ID))
		if capture != nil {
			*capture = c
		}
	})
}

type gatewayErrorBody struct {
	Type  string `json:"type"`
	Error struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
}

func decodeGatewayError(t *testing.T, rec *httptest.ResponseRecorder) gatewayErrorBody {
	t.Helper()
	var body gatewayErrorBody
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body), rec.Body.String())
	return body
}

// A key on an ask tier without a cap: 403 MARKET_CAP_REQUIRED before any
// user queue (whose wait would flush an SSE ping), even for a stream.
func TestMessagesMarketCapRequiredBeforeAnyQueue(t *testing.T) {
	h := newAskHarness(t, "0.35", true, true)
	counting := &countingConcurrency{}
	original := h.handler.concurrencyHelper
	h.handler.concurrencyHelper = NewConcurrencyHelper(service.NewConcurrencyService(counting), SSEPingFormatClaude, 10*time.Millisecond)
	body := strings.Replace(entrypointBody("cli"), `"max_tokens":16`, `"max_tokens":16,"stream":true`, 1)
	var captured *gin.Context
	rec := serveAskBuyer(t, h, askHandlerKey(h, ""), body, &captured)
	res := rec.Result()
	require.Equal(t, http.StatusForbidden, res.StatusCode, rec.Body.String())
	require.Equal(t, "false", res.Header.Get("x-should-retry"))
	require.Empty(t, res.Header.Get("Retry-After"))
	require.NotContains(t, res.Header.Get("Content-Type"), "event-stream", "no SSE started")
	got := decodeGatewayError(t, rec)
	require.Equal(t, service.MarketCapRequiredType, got.Error.Type)
	require.Equal(t, service.MarketCapRequiredGatewayMessage, got.Error.Message)
	require.Zero(t, counting.waitCounts, "answered before the user wait counter")
	require.Zero(t, counting.userAcquires, "answered before the user slot")
	require.Zero(t, h.lab.upstreamCalls())
	require.True(t, service.IsOpsUserLimit(captured), "Ops: the buyer's own setting")

	// With a cap (or on a fixed tier) the precheck writes nothing.
	h.handler.concurrencyHelper = original
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	require.False(t, h.handler.writeMarketCapRequired(c, askHandlerKey(h, "0.4"), false))
	fixed := h.key(askHandlerTier)
	fixed.Group = anthropicGroup(askHandlerTier, service.ClaudeEntrypointPolicyOff)
	require.False(t, h.handler.writeMarketCapRequired(c, fixed, false))
	require.False(t, c.Writer.Written())
}

// No seller at or below the cap: 503 MARKET_NO_SELLER_UNDER_CAP with
// x-should-retry: false and no Retry-After.
func TestMessagesMarketNoSellerUnderCap(t *testing.T) {
	h := newAskHarness(t, "0.5", true, true)
	var captured *gin.Context
	rec := serveAskBuyer(t, h, askHandlerKey(h, "0.4"), entrypointBody("cli"), &captured)
	require.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
	require.Equal(t, "false", rec.Header().Get("x-should-retry"))
	require.Empty(t, rec.Header().Get("Retry-After"))
	got := decodeGatewayError(t, rec)
	require.Equal(t, service.MarketNoSellerUnderCapType, got.Error.Type)
	require.Equal(t, service.MarketNoSellerUnderCapMessage, got.Error.Message)
	require.Zero(t, h.lab.upstreamCalls())
	require.True(t, service.IsOpsUserLimit(captured))

	// Market off / free pricing off: their own (generic) answer, never
	// NO_SELLER_UNDER_CAP, even though no seller is at or below the cap.
	for _, c := range []struct {
		market, free bool
		errType      string
	}{{false, true, "MARKET_DISABLED"}, {true, false, "MARKET_FREE_PRICING_DISABLED"}} {
		h = newAskHarness(t, "0.5", c.market, c.free)
		rec = serveAskBuyer(t, h, askHandlerKey(h, "0.4"), entrypointBody("cli"), nil)
		require.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
		require.NotContains(t, rec.Body.String(), service.MarketNoSellerUnderCapType)
		require.Equal(t, "false", rec.Header().Get("x-should-retry"), "a confirmed switch-off: retrying cannot help")
		require.Empty(t, rec.Header().Get("Retry-After"))
		got = decodeGatewayError(t, rec)
		require.Equal(t, c.errType, got.Error.Type, "machine-readable reason")
	}
}

func TestMarketAskSelectionErrorAnswers(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &GatewayHandler{}
	newCtx := func() (*gin.Context, *httptest.ResponseRecorder) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		return c, rec
	}
	// After an SSE ping only an SSE error event is possible.
	c, rec := newCtx()
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	require.True(t, h.writeMarketAskSelectionError(c, service.ErrMarketNoSellerUnderCap, nil, true))
	require.Contains(t, rec.Body.String(), `data: {"type":"error","error":{"type":"MARKET_NO_SELLER_UNDER_CAP"`)
	require.Contains(t, rec.Body.String(), service.MarketNoSellerUnderCapMessage)
	require.Empty(t, rec.Header().Get("x-should-retry"), "headers are committed by then")

	// Post-admission reselect exhaustion (only market invalidations so far):
	// still the machine-readable reason.
	fs := NewFailoverState(3, false)
	fs.HandleFailoverError(context.Background(), nil, 1, service.PlatformAnthropic, &service.UpstreamFailoverError{StatusCode: 503, MarketInvalidated: true})
	c, rec = newCtx()
	require.True(t, h.writeMarketAskSelectionError(c, service.ErrMarketNoSellerUnderCap, fs, false))
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	require.Equal(t, "false", rec.Header().Get("x-should-retry"))
	// A real upstream failure keeps its own error.
	fs.HandleFailoverError(context.Background(), &noopTempUnscheduler{}, 2, service.PlatformAnthropic, &service.UpstreamFailoverError{StatusCode: 502})
	c, _ = newCtx()
	require.False(t, h.writeMarketAskSelectionError(c, service.ErrMarketNoSellerUnderCap, fs, false))
	require.False(t, h.writeMarketAskSelectionError(c, service.ErrMarketAskQueueFull, fs, false))

	// Queue full: the existing 429.
	c, rec = newCtx()
	require.True(t, h.writeMarketAskSelectionError(c, service.ErrMarketAskQueueFull, nil, false))
	require.Equal(t, http.StatusTooManyRequests, rec.Code)
	require.Contains(t, rec.Body.String(), "Too many pending requests")
	// Cap missing at selection: 403.
	c, rec = newCtx()
	require.True(t, h.writeMarketAskSelectionError(c, service.ErrMarketAskCapMissing, nil, false))
	require.Equal(t, http.StatusForbidden, rec.Code)
	// Other errors: not ours.
	c, _ = newCtx()
	require.False(t, h.writeMarketAskSelectionError(c, service.ErrNoAvailableAccounts, nil, false))
	require.False(t, h.writeMarketAskSelectionError(c, errors.New("x"), nil, false))

	// Terminal admission refusals: cap cleared → 403; the deterministic ones
	// → 503 with their own type and x-should-retry: false; a moved key keeps
	// the client's retries (the retry uses the new group).
	c, rec = newCtx()
	require.True(t, h.writeMarketAskTerminal(c, &service.MarketAskTerminalError{Reason: "cap_missing"}, false))
	require.Equal(t, http.StatusForbidden, rec.Code)
	require.Equal(t, "false", rec.Header().Get("x-should-retry"))
	for reason, errType := range map[string]string{"key_inactive": "MARKET_KEY_INACTIVE", "market_disabled": "MARKET_DISABLED",
		"free_pricing_disabled": "MARKET_FREE_PRICING_DISABLED", "not_priced": "MARKET_MODEL_NOT_PRICED"} {
		c, rec = newCtx()
		require.True(t, h.writeMarketAskTerminal(c, &service.MarketAskTerminalError{Reason: reason}, false))
		require.Equal(t, http.StatusServiceUnavailable, rec.Code, reason)
		require.Equal(t, "false", rec.Header().Get("x-should-retry"), reason)
		require.Equal(t, errType, decodeGatewayError(t, rec).Error.Type, reason)
	}
	c, rec = newCtx()
	require.True(t, h.writeMarketAskTerminal(c, &service.MarketAskTerminalError{Reason: "key_moved"}, false))
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	require.Empty(t, rec.Header().Get("x-should-retry"), "a moved key: a retry may succeed")
	require.Equal(t, "MARKET_KEY_MOVED", decodeGatewayError(t, rec).Error.Type)
	require.NotContains(t, rec.Body.String(), service.MarketNoSellerUnderCapType)
	// A request-wide re-pricing failure of the final admission: the generic
	// retryable 503 (no header), SSE after a ping.
	c, rec = newCtx()
	require.True(t, h.writeMarketAskTerminal(c, &service.MarketAskTerminalError{Reason: "price_unavailable"}, false))
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	require.Empty(t, rec.Header().Get("x-should-retry"))
	require.Equal(t, "api_error", decodeGatewayError(t, rec).Error.Type)
	c, rec = newCtx()
	require.True(t, h.writeMarketAskTerminal(c, &service.MarketAskTerminalError{Reason: "price_unavailable"}, true))
	require.Contains(t, rec.Body.String(), `data: {"type":"error","error":{"type":"api_error"`)
	// Unconfirmed gate reasons keep the generic retryable answer.
	c, rec = newCtx()
	require.True(t, h.writeMarketAskSelectionError(c, &service.MarketAskUnavailableError{Reason: "market_state_unknown"}, nil, false))
	require.Empty(t, rec.Header().Get("x-should-retry"))
	require.Equal(t, "api_error", decodeGatewayError(t, rec).Error.Type)
	// After a ping: only the SSE error event (with the type).
	c, rec = newCtx()
	require.True(t, h.writeMarketAskTerminal(c, &service.MarketAskTerminalError{Reason: "market_disabled"}, true))
	require.Contains(t, rec.Body.String(), `"type":"MARKET_DISABLED"`)
	require.Empty(t, rec.Header().Get("x-should-retry"))
	c, _ = newCtx()
	require.False(t, h.writeMarketAskTerminal(c, service.ErrMarketAdmissionRejected, false))
}

type noopTempUnscheduler struct{}

func (noopTempUnscheduler) TempUnscheduleRetryableError(context.Context, int64, *service.UpstreamFailoverError) {
}
