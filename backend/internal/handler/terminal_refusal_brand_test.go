//go:build unit

package handler

import (
	"encoding/json"
	"net/http"
	"testing"
	"unicode"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// Original texts, copied independently: unbranded sites keep them.
const (
	baselineBillingKeyRate1d      = "api key 日限额已用完"
	baselineHostedSharedTerminal  = "该托管号正在共享中，请在托管页切回「自用」后再使用。"
	baselineBillingSubscriptionWk = "weekly usage limit exceeded"
)

func requireNoHan(t *testing.T, text string) {
	t.Helper()
	for _, r := range text {
		require.False(t, unicode.Is(unicode.Han, r), text)
	}
}

// The API key 5h/1d/7d cap refusal changes only its text on a customized
// site: same status, code and x-should-retry.
func TestBillingErrorResponseKeyLimitFollowsBrand(t *testing.T) {
	branded := handlerTestBrand(t, "CCYou.dev", "aitp init")
	for _, tc := range []struct {
		name  string
		brand service.ClientBrand
		err   error
		code  string
		want  string
	}{
		{"unbranded key cap", service.ClientBrand{}, service.ErrAPIKeyRateLimit1dExceeded, "rate_limit_exceeded", baselineBillingKeyRate1d},
		{"branded key cap", branded, service.ErrAPIKeyRateLimit1dExceeded, "rate_limit_exceeded", branded.LimitErrorMessage(service.ErrAPIKeyRateLimit1dExceeded)},
		{"unbranded subscription", service.ClientBrand{}, service.ErrWeeklyLimitExceeded, "billing_error", baselineBillingSubscriptionWk},
		{"branded subscription unchanged", branded, service.ErrWeeklyLimitExceeded, "billing_error", baselineBillingSubscriptionWk},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := brandedTestContext(t, http.MethodPost, "/v1/messages", tc.brand)
			status, code, message := billingErrorResponse(c, tc.err)
			wantStatus := http.StatusTooManyRequests
			if tc.code == "billing_error" {
				wantStatus = http.StatusForbidden
			}
			require.Equal(t, wantStatus, status)
			require.Equal(t, tc.code, code)
			require.Equal(t, tc.want, message)
			if tc.code == "rate_limit_exceeded" {
				require.Equal(t, "false", c.Writer.Header().Get("x-should-retry"))
			} else {
				// A bare subscription error is not a business rejection here.
				require.Empty(t, c.Writer.Header().Get("x-should-retry"))
			}
		})
	}
	text := branded.LimitErrorMessage(service.ErrAPIKeyRateLimit1dExceeded)
	require.Contains(t, text, "daily cap")
	require.Contains(t, text, "API keys page")
	requireNoHan(t, text)
}

func TestMessagesHostedAccountShared403Branded(t *testing.T) {
	branded := handlerTestBrand(t, "CCYou.dev", "aitp init")
	for _, tc := range []struct {
		brand service.ClientBrand
		want  string
	}{{service.ClientBrand{}, baselineHostedSharedTerminal}, {branded, branded.HostedAccountSharedMessage()}} {
		h, _, key := newHostedSharedHarness(t)
		rec := h.serve(t, key, entrypointT3CodeUA, entrypointBody("cli"), func(c *gin.Context) {
			ctx := service.WithAccountUserID(c.Request.Context(), h.user.ID)
			if tc.brand.Customized() {
				ctx = service.WithClientBrand(ctx, tc.brand)
			}
			c.Request = c.Request.WithContext(ctx)
		})
		require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
		require.Equal(t, "false", rec.Header().Get("x-should-retry"))
		require.Empty(t, rec.Header().Get("Retry-After"))
		var body struct {
			Error struct {
				Type    string `json:"type"`
				Message string `json:"message"`
			} `json:"error"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		require.Equal(t, "HOSTED_ACCOUNT_SHARED", body.Error.Type)
		require.Equal(t, tc.want, body.Error.Message)
	}
	requireNoHan(t, branded.HostedAccountSharedMessage())
	require.Contains(t, branded.HostedAccountSharedMessage(), "Hosted accounts page")
}
