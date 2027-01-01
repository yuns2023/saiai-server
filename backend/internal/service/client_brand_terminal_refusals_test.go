//go:build unit

package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// Texts before the round-2 customized refusals, copied independently: an
// unbranded site (saiai.top, abapi) must keep them byte for byte.
const (
	baselineAPIKeyExpired              = "API key 已过期"
	baselineSmartSwitchAPIKeyExpired   = "API key has expired"
	baselineAPIKeyQuotaExhausted       = "API key 额度已用完"
	baselineAPIKeyRate5h               = "api key 5小时限额已用完"
	baselineAPIKeyRate1d               = "api key 日限额已用完"
	baselineAPIKeyRate7d               = "api key 7天限额已用完"
	baselineNoAvailableAccountsBare    = "No available accounts"
	baselineCountTokensUnavailable     = "Service temporarily unavailable"
	baselineCountTokensDevicesFull     = "Claude OAuth carpool devices are full for this account"
	baselineHostedAccountShared        = "该托管号正在共享中，请在托管页切回「自用」后再使用。"
	baselinePinnedGroupContextRequired = "Claude OAuth pinned 模式要求存在有效的分组上下文。"
	baselinePinnedDevicesFull          = "当前分组的 Claude OAuth pinned 设备槽已满。"
	baselinePinnedNoCCVersion          = "Claude OAuth pinned 模式要求使用原生 Claude Code 客户端（客户端版本=unknown，请求模型=claude-sonnet-4-5）：x-anthropic-billing-header 中缺少或包含无效的 cc_version"
	baselineMarketStateUnknown         = "No available accounts: market_state_unknown"
	baselineMarketPriceUnavailable     = "No available accounts: price_unavailable"
)

// opsClassifierWords are substrings Ops classifies messages by; a
// customized text must contain one exactly when its original did (no
// original here has "context canceled" or "insufficient_quota", so the
// customized texts must not either: the Ops log filters skip on them).
var opsClassifierWords = []string{"no available accounts", "upstream", "concurrency", "pending", "queue", "insufficient balance", "insufficient account balance", "context canceled", "insufficient_quota"}

func requireSameOpsWords(t *testing.T, original, customized string) {
	t.Helper()
	for _, word := range opsClassifierWords {
		require.Equal(t, strings.Contains(strings.ToLower(original), word), strings.Contains(strings.ToLower(customized), word),
			"Ops word %q: original %q, customized %q", word, original, customized)
	}
}

func terminalTestBrands(t *testing.T) (unbranded, branded []ClientBrand) {
	t.Helper()
	unset, err := NewClientBrand(" ", "  ")
	require.NoError(t, err)
	for _, tc := range [][2]string{{"CCYou.dev", "aitp init"}, {"CCYou.dev", ""}, {"", "aitp init"}} {
		b, err := NewClientBrand(tc[0], tc[1])
		require.NoError(t, err)
		branded = append(branded, b)
	}
	return []ClientBrand{{}, unset}, branded
}

func pinnedNoCCVersionBody() []byte {
	return []byte(`{"model":"claude-sonnet-4-5","messages":[{"role":"user","content":"hi"}]}`)
}

func TestTerminalRefusalsUnbrandedKeepOriginalTexts(t *testing.T) {
	unbranded, _ := terminalTestBrands(t)
	start := time.Now().Add(-time.Hour)
	limited := apiKeyRateLimitExceeded(ErrAPIKeyRateLimit5hExceeded, &start, RateLimitWindow5h)
	for _, b := range unbranded {
		require.Equal(t, baselineAPIKeyExpired, b.APIKeyExpiredMessage(baselineAPIKeyExpired))
		require.Equal(t, baselineSmartSwitchAPIKeyExpired, b.APIKeyExpiredMessage(baselineSmartSwitchAPIKeyExpired))
		require.Equal(t, baselineAPIKeyQuotaExhausted, b.APIKeyQuotaExhaustedMessage(baselineAPIKeyQuotaExhausted))
		require.Equal(t, baselineAPIKeyRate5h+"，将于 "+formatLimitResetTime(start.Add(RateLimitWindow5h))+" 重置", b.LimitErrorMessage(limited))
		require.Equal(t, baselineAPIKeyRate1d, b.LimitErrorMessage(ErrAPIKeyRateLimit1dExceeded))
		require.Equal(t, baselineAPIKeyRate7d, b.LimitErrorMessage(apiKeyRateLimitExceeded(ErrAPIKeyRateLimit7dExceeded, nil, RateLimitWindow7d)))
		require.Equal(t, "weekly usage limit exceeded", b.LimitErrorMessage(ErrWeeklyLimitExceeded))
		require.Equal(t, baselineNoAvailableAccountsBare, b.NoAvailableAccountsBareMessage())
		require.Equal(t, baselineCountTokensUnavailable, b.CountTokensUnavailableMessage())
		require.Equal(t, baselineCountTokensDevicesFull, b.CountTokensCarpoolDevicesFullMessage())
		require.Equal(t, baselineHostedAccountShared, b.HostedAccountSharedMessage())
		require.Equal(t, baselinePinnedGroupContextRequired, b.PinnedGroupContextRequiredMessage())
		require.Equal(t, baselinePinnedDevicesFull, b.PinnedDevicesFullMessage())
		msg, _, _, err := validatePinnedClaudeOAuthBillingWithResult(b, pinnedNoCCVersionBody(), "claude-sonnet-4-5", "")
		require.ErrorIs(t, err, ErrClaudeOAuthPinnedBillingValidationFailed)
		require.Equal(t, baselinePinnedNoCCVersion, msg)
		require.Equal(t, "claude oauth pinned billing validation failed: x-anthropic-billing-header 中缺少或包含无效的 cc_version", err.Error())
	}
	// The unbranded constants themselves.
	require.Equal(t, baselineHostedAccountShared, HostedAccountSharedMessage)
	require.Equal(t, baselineCountTokensDevicesFull, claudeOAuthCarpoolDevicesFullMessage)
}

func TestTerminalRefusalsBrandedSayWhatToDo(t *testing.T) {
	_, branded := terminalTestBrands(t)
	for _, b := range branded {
		expired := b.APIKeyExpiredMessage(baselineAPIKeyExpired)
		require.Equal(t, "This API key has expired. Create a new key on the API keys page and set up your client with it.", expired)
		require.Equal(t, expired, b.APIKeyExpiredMessage(baselineSmartSwitchAPIKeyExpired))
		quota := b.APIKeyQuotaExhaustedMessage(baselineAPIKeyQuotaExhausted)
		require.Equal(t, "This API key has used up its total cap. Use Edit on the API keys page to set a cap above this key's current usage, or use another key.", quota)

		require.Equal(t, "This API key has used up its daily cap. Wait for the window to reset, or raise the cap with Edit on the API keys page.", b.LimitErrorMessage(ErrAPIKeyRateLimit1dExceeded))
		past := time.Now().Add(-10 * 24 * time.Hour)
		require.Equal(t, "This API key has used up its 7-day cap. Wait for the window to reset, or raise the cap with Edit on the API keys page.",
			b.LimitErrorMessage(apiKeyRateLimitExceeded(ErrAPIKeyRateLimit7dExceeded, &past, RateLimitWindow7d)))
		start := time.Now().Add(-time.Hour)
		rate := b.LimitErrorMessage(apiKeyRateLimitExceeded(ErrAPIKeyRateLimit5hExceeded, &start, RateLimitWindow5h))
		require.Regexp(t, `^This API key has used up its 5-hour cap; it resets at \d{4}-\d\d-\d\d \d\d:\d\d UTC \(in about (3h 59m|4h)\)\. Wait for the reset, or raise the cap with Edit on the API keys page\.$`, rate)
		// Subscription limits keep their (English) original.
		require.Equal(t, LimitErrorMessage(ErrWeeklyLimitExceeded), b.LimitErrorMessage(ErrWeeklyLimitExceeded))

		bare := b.NoAvailableAccountsBareMessage()
		require.Equal(t, "No available accounts: no account could take this request right now. Retry in a minute. If this keeps happening, contact support.", bare)
		countTokens := b.CountTokensUnavailableMessage()
		require.Equal(t, "Service temporarily unavailable: token counting is not available for this request right now. Retry in a minute. If this keeps happening, contact support.", countTokens)
		devicesFull := b.CountTokensCarpoolDevicesFullMessage()
		require.Equal(t, "This Claude OAuth carpool account could not admit this device for token counting right now. Retry in a few minutes. If this keeps happening, contact support.", devicesFull)
		hosted := b.HostedAccountSharedMessage()
		require.Equal(t, "Every hosted account behind this key is being shared right now, so the key cannot use them. Switch one back to Self use on the Hosted accounts page, then retry.", hosted)
		pinnedGroup := b.PinnedGroupContextRequiredMessage()
		require.Equal(t, "Claude OAuth pinned mode could not find a valid group for this key. Contact support.", pinnedGroup)
		pinnedFull := b.PinnedDevicesFullMessage()
		require.Equal(t, "Claude OAuth pinned device slots of this group are full. Keep using a device that already works with this site, or contact support to free a slot.", pinnedFull)
		pinned, _, _, err := validatePinnedClaudeOAuthBillingWithResult(b, pinnedNoCCVersionBody(), "claude-sonnet-4-5", "")
		require.ErrorIs(t, err, ErrClaudeOAuthPinnedBillingValidationFailed)
		// The error (logs) keeps the original reason.
		require.Equal(t, "claude oauth pinned billing validation failed: x-anthropic-billing-header 中缺少或包含无效的 cc_version", err.Error())
		require.Equal(t, "Claude OAuth pinned mode requires the official Claude Code client (client version=unknown, model=claude-sonnet-4-5): cc_version is missing or invalid in x-anthropic-billing-header. Use the official Claude Code client; if it is already installed, "+b.setupStepEN()+" and try again.", pinned)

		pairs := [][2]string{
			{baselineAPIKeyExpired, expired}, {baselineAPIKeyQuotaExhausted, quota}, {baselineAPIKeyRate5h, rate},
			{baselineNoAvailableAccountsBare, bare}, {baselineCountTokensUnavailable, countTokens},
			{baselineCountTokensDevicesFull, devicesFull}, {baselineHostedAccountShared, hosted},
			{baselinePinnedGroupContextRequired, pinnedGroup}, {baselinePinnedDevicesFull, pinnedFull}, {baselinePinnedNoCCVersion, pinned},
		}
		for _, pair := range pairs {
			requireNoCJK(t, pair[1])
			require.NotContains(t, strings.ToLower(pair[1]), "saiai")
			requireSameOpsWords(t, pair[0], pair[1])
		}
		// Prefixes Ops and readers rely on.
		require.True(t, strings.HasPrefix(bare, baselineNoAvailableAccountsBare))
		require.True(t, strings.HasPrefix(countTokens, baselineCountTokensUnavailable))
	}
}

func TestFormatLimitResetTimeENIsUTCWithTimeLeft(t *testing.T) {
	now := time.Date(2026, 12, 5, 2, 40, 0, 0, time.UTC)
	reset := time.Date(2026, 12, 5, 13, 59, 30, 0, time.FixedZone("plus8", 8*3600)) // 05:59:30 UTC
	require.Equal(t, "2026-12-05 06:00 UTC (in about 3h 20m)", formatLimitResetTimeEN(reset, now))
	require.Equal(t, "This API key has used up its 7-day cap; it resets at 2026-12-05 06:00 UTC (in about 3h 20m). Wait for the reset, or raise the cap with Edit on the API keys page.",
		apiKeyRateLimitMessageEN("7-day", &reset, now))
	require.Equal(t, "This API key has used up its 7-day cap. Wait for the window to reset, or raise the cap with Edit on the API keys page.",
		apiKeyRateLimitMessageEN("7-day", &now, now))
}

func TestMarketAskUnconfirmedReasonsAreReadableAndRetryable(t *testing.T) {
	for reason, baseline := range map[string]string{
		marketRefusalStateUnknown:     baselineMarketStateUnknown,
		marketRefusalPriceUnavailable: baselineMarketPriceUnavailable,
	} {
		errType, message, noRetry := MarketAskReasonAnswer(reason)
		require.Equal(t, "api_error", errType)
		require.False(t, noRetry, reason)
		require.NotEqual(t, baseline, message)
		require.True(t, strings.HasPrefix(message, "No available accounts: "), message)
		require.NotContains(t, message, reason, "no internal reason name")
		require.Contains(t, message, "Retry in a minute.")
		requireNoCJK(t, message)
		requireSameOpsWords(t, baseline, message)
	}
	errType, message, noRetry := MarketAskReasonAnswer("some_new_reason")
	require.Equal(t, "api_error", errType)
	require.Equal(t, "No available accounts: some_new_reason", message)
	require.False(t, noRetry)
}

func TestForwardCountTokensBareNoAccountFollowsBrand(t *testing.T) {
	gin.SetMode(gin.TestMode)
	_, branded := terminalTestBrands(t)
	for _, tc := range []struct {
		brand ClientBrand
		want  string
	}{{ClientBrand{}, baselineNoAvailableAccountsBare}, {branded[0], branded[0].NoAvailableAccountsBareMessage()}} {
		a := &Account{Platform: PlatformAnthropic, Type: AccountTypeOAuth, Extra: map[string]any{"claude_oauth_carpool_trusted_only": true}}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages/count_tokens", nil)
		c.Request = c.Request.WithContext(WithClientBrand(c.Request.Context(), tc.brand))
		err := (&GatewayService{}).ForwardCountTokens(context.Background(), c, a, &ParsedRequest{})
		require.ErrorIs(t, err, ErrNoAvailableAccounts)
		require.Equal(t, http.StatusServiceUnavailable, w.Code)
		require.Equal(t, "error", gjson.Get(w.Body.String(), "type").String())
		require.Equal(t, "api_error", gjson.Get(w.Body.String(), "error.type").String())
		require.Equal(t, tc.want, gjson.Get(w.Body.String(), "error.message").String())
		require.Empty(t, w.Header().Get("x-should-retry"))
	}
}

func TestAntigravityQuotaBrandingFollowsBrand(t *testing.T) {
	unbranded, branded := terminalTestBrands(t)
	wantDefault := AntigravityQuotaBranding{
		BucketPrefix:       "saiai-",
		BalanceDisplayName: "SAIAI Balance",
		SummaryDescription: "SAIAI Gateway Quota",
		GroupDisplayName:   "SAIAI Plan",
		GroupDescription:   "Managed by SAIAI Gateway",
	}
	for _, b := range unbranded {
		require.Equal(t, wantDefault, b.AntigravityQuotaBranding())
	}
	for _, b := range branded {
		got := b.AntigravityQuotaBranding()
		require.Equal(t, "gateway-", got.BucketPrefix)
		if b.Name() != "" {
			require.Equal(t, b.Name()+" Balance", got.BalanceDisplayName)
			require.Equal(t, b.Name()+" Gateway Quota", got.SummaryDescription)
			require.Equal(t, b.Name()+" Plan", got.GroupDisplayName)
			require.Equal(t, "Managed by "+b.Name()+" Gateway", got.GroupDescription)
		} else {
			require.Equal(t, "Account Balance", got.BalanceDisplayName)
			require.Equal(t, "Gateway Quota", got.SummaryDescription)
			require.Equal(t, "Plan", got.GroupDisplayName)
			require.Equal(t, "Managed by Gateway", got.GroupDescription)
		}
		for _, field := range []string{got.BucketPrefix, got.BalanceDisplayName, got.SummaryDescription, got.GroupDisplayName, got.GroupDescription} {
			require.NotContains(t, strings.ToLower(field), "saiai")
		}
	}
}
