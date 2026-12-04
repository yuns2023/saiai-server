package service

import (
	"errors"
	"fmt"
	"time"
)

// Terminal refusals of a customized site, round 2 (round 1 is in
// client_brand.go). Same contract: an unbranded site gets the original text
// byte for byte; a customized one gets English that says what happened and
// what to do on that site. Status codes, error types/codes, retry headers
// and framing never change. Prefixes Ops reads by substring are kept
// ("No available accounts", "Service temporarily unavailable"), and no
// customized text adds a word Ops classifies by ("no available accounts",
// "upstream", "concurrency", "pending", "queue", "insufficient balance")
// unless the original already had it.

// APIKeyExpiredMessage is the 403 API_KEY_EXPIRED text of the API key
// middleware; original is the text the call site sends when unbranded. A
// customized site's key page cannot extend an existing key's expiry, so the
// step is a new key.
func (b ClientBrand) APIKeyExpiredMessage(original string) string {
	if !b.Customized() {
		return original
	}
	return "This API key has expired. Create a new key on the API keys page and set up your client with it."
}

// APIKeyQuotaExhaustedMessage is the 429 API_KEY_QUOTA_EXHAUSTED text (the
// key's own total spending cap is used up); original is the unbranded text.
func (b ClientBrand) APIKeyQuotaExhaustedMessage(original string) string {
	if !b.Customized() {
		return original
	}
	return "This API key has used up its total cap. Use Edit on the API keys page to set a cap above this key's current usage, or use another key."
}

// LimitErrorMessage is the package LimitErrorMessage for b. A customized
// site replaces only the API key 5-hour / daily / 7-day cap texts (the
// originals are Chinese) and shows the reset time in UTC with the time left,
// instead of the server's configured timezone. Subscription limits keep
// their (English) original.
func (b ClientBrand) LimitErrorMessage(err error) string {
	if !b.Customized() || err == nil {
		return LimitErrorMessage(err)
	}
	var window string
	switch {
	case errors.Is(err, ErrAPIKeyRateLimit5hExceeded):
		window = "5-hour"
	case errors.Is(err, ErrAPIKeyRateLimit1dExceeded):
		window = "daily"
	case errors.Is(err, ErrAPIKeyRateLimit7dExceeded):
		window = "7-day"
	default:
		return LimitErrorMessage(err)
	}
	var resetAt *time.Time
	var keyLimitErr *APIKeyRateLimitError
	if errors.As(err, &keyLimitErr) {
		resetAt = keyLimitErr.resetAt
	}
	return apiKeyRateLimitMessageEN(window, resetAt, time.Now())
}

func apiKeyRateLimitMessageEN(window string, resetAt *time.Time, now time.Time) string {
	msg := "This API key has used up its " + window + " cap"
	if resetAt != nil && resetAt.After(now) {
		msg += "; it resets at " + formatLimitResetTimeEN(*resetAt, now) +
			". Wait for the reset, or raise the cap with Edit on the API keys page."
		return msg
	}
	return msg + ". Wait for the window to reset, or raise the cap with Edit on the API keys page."
}

// formatLimitResetTimeEN renders a reset time for an international reader:
// rounded up to the minute like formatLimitResetTime, in UTC, with the time
// left, e.g. "2026-12-05 06:00 UTC (in about 3h 20m)".
func formatLimitResetTimeEN(t, now time.Time) string {
	rounded := t.Add(time.Minute - time.Nanosecond).Truncate(time.Minute).UTC()
	return fmt.Sprintf("%s (in about %s)", rounded.Format("2006-01-02 15:04 UTC"), formatApproxWait(t.Sub(now)))
}

// NoAvailableAccountsBareMessage replaces the bare "No available accounts"
// 503 (no account slot and no wait plan, a failed recheck after the wait,
// a count_tokens account the user may no longer use). Several paths share
// it, so the customized text names no single cause.
func (b ClientBrand) NoAvailableAccountsBareMessage() string {
	if !b.Customized() {
		return "No available accounts"
	}
	return "No available accounts: no account could take this request right now. Retry in a minute. If this keeps happening, contact support."
}

// CountTokensUnavailableMessage replaces the count_tokens 503 "Service
// temporarily unavailable" after a failed account selection.
func (b ClientBrand) CountTokensUnavailableMessage() string {
	if !b.Customized() {
		return countTokensUnavailableMessage
	}
	return countTokensUnavailableMessage + ": token counting is not available for this request right now. Retry in a minute. If this keeps happening, contact support."
}

// CountTokensCarpoolDevicesFullMessage replaces
// claudeOAuthCarpoolDevicesFullMessage on the count_tokens 400 (no failover
// there: the account's device admission refused this device). The refusal
// covers a full registry and an exhausted new-device quota, so the
// customized text names neither.
func (b ClientBrand) CountTokensCarpoolDevicesFullMessage() string {
	if !b.Customized() {
		return claudeOAuthCarpoolDevicesFullMessage
	}
	return "This Claude OAuth carpool account could not admit this device for token counting right now. Retry in a few minutes. If this keeps happening, contact support."
}

// HostedAccountSharedMessage replaces HostedAccountSharedMessage (the
// constant) for the 403 HOSTED_ACCOUNT_SHARED.
func (b ClientBrand) HostedAccountSharedMessage() string {
	if !b.Customized() {
		return HostedAccountSharedMessage
	}
	return "Every hosted account behind this key is being shared right now, so the key cannot use them. Switch one back to Self use on the Hosted accounts page, then retry."
}

// PinnedGroupContextRequiredMessage replaces
// claudeOAuthPinnedGroupContextRequiredMessage.
func (b ClientBrand) PinnedGroupContextRequiredMessage() string {
	if !b.Customized() {
		return claudeOAuthPinnedGroupContextRequiredMessage
	}
	return "Claude OAuth pinned mode could not find a valid group for this key. Contact support."
}

// PinnedDevicesFullMessage replaces claudeOAuthPinnedDevicesFullMessage.
func (b ClientBrand) PinnedDevicesFullMessage() string {
	if !b.Customized() {
		return claudeOAuthPinnedDevicesFullMessage
	}
	return "Claude OAuth pinned device slots of this group are full. Keep using a device that already works with this site, or contact support to free a slot."
}

const (
	// countTokensUnavailableMessage is the original count_tokens selection
	// failure text; clients get ClientBrand.CountTokensUnavailableMessage.
	countTokensUnavailableMessage = "Service temporarily unavailable"
	// The original pinned-mode texts; clients get the ClientBrand methods.
	claudeOAuthPinnedGroupContextRequiredMessage = "Claude OAuth pinned 模式要求存在有效的分组上下文。"
	claudeOAuthPinnedDevicesFullMessage          = "当前分组的 Claude OAuth pinned 设备槽已满。"
)
