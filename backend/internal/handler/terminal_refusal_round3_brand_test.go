//go:build unit

package handler

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// Round-3 handler texts, copied independently: unbranded sites keep them.
const (
	baselineHandlerModelNotAllowed     = "Model " + entrypointModel + " is not allowed for this group"
	baselineHandlerCountTokensFailed   = "Service temporarily unavailable"
	baselineHandlerInsufficientBalance = "insufficient balance"
)

func withBrand(brand service.ClientBrand, userID int64) func(*gin.Context) {
	return func(c *gin.Context) {
		ctx := service.WithAccountUserID(c.Request.Context(), userID)
		if brand.Customized() {
			ctx = service.WithClientBrand(ctx, brand)
		}
		c.Request = c.Request.WithContext(ctx)
	}
}

func (h *entrypointHarness) serveCountTokens(t *testing.T, apiKey *service.APIKey, body string, setup func(*gin.Context)) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	req := httptest.NewRequest(http.MethodPost, "/v1/messages/count_tokens", bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", entrypointT3CodeUA)
	c.Request = req
	c.Set(string(middleware2.ContextKeyAPIKey), apiKey)
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: h.user.ID, Concurrency: h.user.Concurrency})
	if setup != nil {
		setup(c)
	}
	h.handler.CountTokens(c)
	return rec
}

func requireAnthropicError(t *testing.T, rec *httptest.ResponseRecorder, status int, errType, message string) {
	t.Helper()
	require.Equal(t, status, rec.Code, rec.Body.String())
	require.Equal(t, "error", gjson.Get(rec.Body.String(), "type").String())
	require.Equal(t, errType, gjson.Get(rec.Body.String(), "error.type").String())
	require.Equal(t, message, gjson.Get(rec.Body.String(), "error.message").String())
	require.Empty(t, rec.Header().Get("x-should-retry"))
	require.Empty(t, rec.Header().Get("Retry-After"))
}

// The group's model block, on Messages and count_tokens, from the handler
// entry: permission_error, the text follows the brand, and branded sites
// answer 400 (a per-request rejection, see userScopedRejectStatus).
func TestModelNotAllowedFollowsBrandAtEntry(t *testing.T) {
	branded := handlerTestBrand(t, "CCYou.dev", "aitp init")
	for _, tc := range []struct {
		brand  service.ClientBrand
		want   string
		status int
	}{{service.ClientBrand{}, baselineHandlerModelNotAllowed, http.StatusForbidden}, {branded, branded.ModelNotAllowedMessage(entrypointModel), http.StatusBadRequest}} {
		group := anthropicGroup(entrypointGroupA, service.ClaudeEntrypointPolicyOff)
		group.BlockedModelPatterns = []string{"claude-sonnet-*"}
		h := newEntrypointHarness(t, map[int64]*service.Group{entrypointGroupA: group}, entrypointGroupA)
		rec := h.serve(t, h.key(entrypointGroupA), entrypointT3CodeUA, entrypointBody("cli"), withBrand(tc.brand, h.user.ID))
		requireAnthropicError(t, rec, tc.status, "permission_error", tc.want)
		rec = h.serveCountTokens(t, h.key(entrypointGroupA), entrypointBody("cli"), withBrand(tc.brand, h.user.ID))
		requireAnthropicError(t, rec, tc.status, "permission_error", tc.want)
		require.Zero(t, h.lab.upstreamCalls())
	}
	requireNoHan(t, branded.ModelNotAllowedMessage(entrypointModel))
	require.Contains(t, branded.ModelNotAllowedMessage(entrypointModel), "/model")
}

// count_tokens with no account in the key's group: the 503 of the failed
// selection (a #293 gap) from the handler entry.
func TestCountTokensSelectionFailureFollowsBrandAtEntry(t *testing.T) {
	branded := handlerTestBrand(t, "CCYou.dev", "aitp init")
	for _, tc := range []struct {
		brand service.ClientBrand
		want  string
	}{{service.ClientBrand{}, baselineHandlerCountTokensFailed}, {branded, branded.CountTokensUnavailableMessage()}} {
		h := newEntrypointHarness(t, map[int64]*service.Group{
			entrypointGroupA: anthropicGroup(entrypointGroupA, service.ClaudeEntrypointPolicyOff),
			entrypointGroupB: anthropicGroup(entrypointGroupB, service.ClaudeEntrypointPolicyOff),
		}, entrypointGroupA)
		rec := h.serveCountTokens(t, h.key(entrypointGroupB), entrypointBody("cli"), withBrand(tc.brand, h.user.ID))
		requireAnthropicError(t, rec, http.StatusServiceUnavailable, "api_error", tc.want)
		require.Zero(t, h.lab.upstreamCalls())
	}
}

// Subscription limits (reset time) and an empty balance in the handler's
// billing check: same status, code and x-should-retry; only the text follows
// the brand.
func TestBillingErrorResponseSubscriptionAndBalanceFollowBrand(t *testing.T) {
	branded := handlerTestBrand(t, "CCYou.dev", "aitp init")
	weeklyLimit := 10.0
	windowStart := time.Now().Add(3*time.Hour - 7*24*time.Hour) // resets in 3 hours
	sub := &service.UserSubscription{WeeklyUsageUSD: 10, WeeklyWindowStart: &windowStart}
	limited := sub.ExhaustedLimitError(&service.Group{Name: "CC3000", WeeklyLimitUSD: &weeklyLimit})
	var limitErr *service.SubscriptionLimitError
	require.ErrorAs(t, limited, &limitErr)
	for _, tc := range []struct {
		name    string
		brand   service.ClientBrand
		err     error
		want    string
		pattern string
	}{
		{"unbranded subscription reset", service.ClientBrand{}, limited, limited.Error(), ""},
		{"branded subscription reset", branded, limited, "", `^weekly usage limit exceeded \(subscription group "CC3000"\), resets at \d{4}-\d\d-\d\d \d\d:\d\d UTC \(in about (3h|2h 59m)\)$`},
		{"unbranded balance", service.ClientBrand{}, service.ErrInsufficientBalance, baselineHandlerInsufficientBalance, ""},
		{"branded balance", branded, service.ErrInsufficientBalance, "Insufficient balance. Top up on the Top up page, then retry.", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := brandedTestContext(t, http.MethodPost, "/v1/messages", tc.brand)
			status, code, message := billingErrorResponse(c, tc.err)
			require.Equal(t, http.StatusForbidden, status)
			require.Equal(t, "billing_error", code)
			require.Equal(t, "false", c.Writer.Header().Get("x-should-retry"))
			if tc.pattern != "" {
				require.Regexp(t, tc.pattern, message)
			} else {
				require.Equal(t, tc.want, message)
			}
			if tc.brand.Customized() {
				requireNoHan(t, message)
			}
		})
	}
	require.NotContains(t, limited.Error(), "UTC")

	// A billing-service 503 that wraps a limit or balance cause keeps its
	// own text on every site.
	for _, cause := range []error{limited, service.ErrInsufficientBalance} {
		wrapped := service.ErrBillingServiceUnavailable.WithCause(cause)
		for _, brand := range []service.ClientBrand{{}, branded} {
			c, _ := brandedTestContext(t, http.MethodPost, "/v1/messages", brand)
			wantStatus, wantCode, wantMessage := billingErrorDetails(wrapped)
			status, code, message := billingErrorResponse(c, wrapped)
			require.Equal(t, http.StatusServiceUnavailable, status)
			require.Equal(t, wantCode, code)
			require.Equal(t, wantStatus, status)
			require.Equal(t, wantMessage, message)
		}
	}
}

// Messages when no account of the key's group can take the model (none in
// the group, or none offering it): the model-specific selection 503 from the
// handler entry. Same status and type; the branded text drops the internal
// counters.
func TestMessagesNoAccountForModelFollowsBrandAtEntry(t *testing.T) {
	branded := handlerTestBrand(t, "CCYou.dev", "aitp init")
	const unbrandedPrefix = "No available accounts: no available accounts supporting model: " + entrypointModel + " (total="
	for _, scenario := range []string{"empty group", "model not offered"} {
		for _, brand := range []service.ClientBrand{{}, branded} {
			groups := map[int64]*service.Group{entrypointGroupA: anthropicGroup(entrypointGroupA, service.ClaudeEntrypointPolicyOff)}
			keyGroup := entrypointGroupA
			if scenario == "empty group" {
				groups[entrypointGroupB] = anthropicGroup(entrypointGroupB, service.ClaudeEntrypointPolicyOff)
				keyGroup = entrypointGroupB
			}
			h := newEntrypointHarness(t, groups, entrypointGroupA)
			if scenario == "model not offered" {
				h.lab.accounts[0].Credentials["model_mapping"] = map[string]any{entrypointHaikuModel: entrypointHaikuModel}
			}
			rec := h.serve(t, h.key(keyGroup), entrypointT3CodeUA, entrypointBody("cli"), withBrand(brand, h.user.ID))
			require.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
			require.Equal(t, "api_error", gjson.Get(rec.Body.String(), "error.type").String())
			require.Empty(t, rec.Header().Get("x-should-retry"))
			require.Empty(t, rec.Header().Get("Retry-After"))
			message := gjson.Get(rec.Body.String(), "error.message").String()
			if brand.Customized() {
				require.Equal(t, "No available accounts: no account can take model "+entrypointModel+
					" for this request right now. Retry in a minute. If this keeps happening, switch models with /model, or choose another group with Edit on the API keys page.", message, scenario)
			} else {
				require.True(t, strings.HasPrefix(message, unbrandedPrefix), message)
			}
			require.Zero(t, h.lab.upstreamCalls())
		}
	}
}
