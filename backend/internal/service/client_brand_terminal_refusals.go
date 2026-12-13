package service

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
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
// site replaces the API key 5-hour / daily / 7-day cap texts (the originals
// are Chinese) and shows every reset time in UTC with the time left, instead
// of the server's configured timezone. Subscription limits keep their
// (English) wording; only their reset time is rendered that way (round 3).
func (b ClientBrand) LimitErrorMessage(err error) string {
	if !b.Customized() || err == nil {
		return LimitErrorMessage(err)
	}
	var subLimitErr *SubscriptionLimitError
	if errors.As(err, &subLimitErr) {
		return subLimitErr.messageEN(time.Now())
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

// Round 3: the remaining Claude Code terminal refusals of a customized site.
// Same contract as above.

// The original texts of round 3; clients get the ClientBrand methods.
const (
	invalidAPIKeyMessage                        = "Invalid API key"
	apiKeyDisabledMessage                       = "API key is disabled"
	apiKeyGroupInactiveMessage                  = "API key group is not active"
	insufficientAccountBalanceMessage           = "Insufficient account balance"
	countTokensTemporarilyUnavailableMessage    = "count_tokens is temporarily unavailable"
	claudeOAuthMetadataUserIDRequiredMessage    = "Claude OAuth requests require a valid metadata.user_id"
	claudeOAuthSingleDeviceBetaRequiredMessage  = "Claude OAuth single_device mode requires anthropic-beta to include oauth-2025-04-20"
	claudeOAuthSingleDeviceAdmissionFullMessage = "This single_device account has reached its incoming device limit."
	// Account settings refusals only an administrator can fix.
	claudeOAuthAccountUUIDRequiredMessage   = "Claude OAuth requests require account.extra.account_uuid"
	claudeOAuthFixedDeviceIDRequiredMessage = "Claude OAuth single_device mode requires account.extra.claude_oauth_fixed_device_id"
	claudeOAuthFixedHeadersInvalidMessage   = "Claude OAuth single_device fixed headers are invalid"
	// apiKeyStatusInactive is the status the user key API writes for
	// Disable (older/internal callers write StatusAPIKeyDisabled).
	apiKeyStatusInactive = "inactive"
)

// InvalidAPIKeyMessage replaces the 401 INVALID_API_KEY "Invalid API key" of
// the API key middleware (every route but the Responses routes, which have
// their own Codex text). It also answers a key whose stored data is
// incomplete, so the customized text does not claim the key was deleted.
func (b ClientBrand) InvalidAPIKeyMessage() string {
	if !b.Customized() {
		return invalidAPIKeyMessage
	}
	return "Invalid API key: this site could not validate the key your client sent. Check your keys on the API keys page; if you created a new key, " +
		b.setupStepEN() + " to set up your client with it."
}

// APIKeyDisabledMessage replaces the 401 API_KEY_DISABLED text for a key in
// status. The refusal covers every state but active, expired and
// quota_exhausted; the API keys page offers Enable only for "inactive", so
// other states get "use another key".
func (b ClientBrand) APIKeyDisabledMessage(status string) string {
	if !b.Customized() {
		return apiKeyDisabledMessage
	}
	if status == apiKeyStatusInactive {
		return "This API key is disabled. Enable it on the API keys page, or use another key."
	}
	return "This API key cannot be used. Use another key from the API keys page, or contact support."
}

// APIKeyGroupInactiveMessage replaces the 403 GROUP_INACTIVE text (the
// key's group was disabled or removed).
func (b ClientBrand) APIKeyGroupInactiveMessage() string {
	if !b.Customized() {
		return apiKeyGroupInactiveMessage
	}
	return "This API key's group is not active. Choose another group with Edit on the API keys page if one is available, or use another key."
}

// ModelNotAllowedMessage replaces the 403 "Model <model> is not allowed for
// this group" of the Messages and count_tokens handlers (the key's group
// blocks the requested model).
func (b ClientBrand) ModelNotAllowedMessage(model string) string {
	if !b.Customized() {
		return fmt.Sprintf("Model %s is not allowed for this group", model)
	}
	// The requested model is not echoed: the branded 400 reaches downstream
	// gateways, and official sub2api disables an account when a 400 body
	// contains phrases such as "credit balance", which a crafted model name
	// matching a wildcard block could carry.
	return "The requested model is not available in this API key's group. Switch models with /model, or choose a group that offers it with Edit on the API keys page."
}

// noAvailableAccountsForModelMessageEN is the customized "no available
// accounts supporting model" answer. That refusal covers accounts that do
// not offer the model and accounts that are busy, limited or excluded right
// now, in the key's group, a fallback group or the ungrouped pool, so the
// text names neither a cause nor a group and drops the internal counters.
func noAvailableAccountsForModelMessageEN(model string) string {
	return fmt.Sprintf("No available accounts: no account can take model %s for this request right now. Retry in a minute. "+
		"If this keeps happening, switch models with /model, or choose another group with Edit on the API keys page.", model)
}

// CountTokensTemporarilyUnavailableMessage replaces the count_tokens 503
// "count_tokens is temporarily unavailable" (the selected account changed
// state before the token count was sent).
func (b ClientBrand) CountTokensTemporarilyUnavailableMessage() string {
	if !b.Customized() {
		return countTokensTemporarilyUnavailableMessage
	}
	return countTokensTemporarilyUnavailableMessage + ". Retry in a minute. If this keeps happening, contact support."
}

// InsufficientAccountBalanceMessage adds the top-up step to an "insufficient
// (account) balance" refusal (original is the unbranded text) on a
// customized site.
func (b ClientBrand) InsufficientAccountBalanceMessage(original string) string {
	if !b.Customized() {
		return original
	}
	msg := strings.TrimRight(original, ". ")
	if r, size := utf8.DecodeRuneInString(msg); size > 0 {
		msg = string(unicode.ToUpper(r)) + msg[size:]
	}
	return msg + ". Top up on the Top up page, then retry."
}

// ClaudeOAuthMetadataUserIDRequiredMessage replaces the 400 for a request
// without a valid metadata.user_id (the official client always sends one).
func (b ClientBrand) ClaudeOAuthMetadataUserIDRequiredMessage() string {
	if !b.Customized() {
		return claudeOAuthMetadataUserIDRequiredMessage
	}
	return claudeOAuthMetadataUserIDRequiredMessage + ", which the official Claude Code client sends. " + b.officialClientStepEN()
}

// ClaudeOAuthSingleDeviceBetaRequiredMessage replaces the 400 for a
// single_device request without the OAuth beta flag.
func (b ClientBrand) ClaudeOAuthSingleDeviceBetaRequiredMessage() string {
	if !b.Customized() {
		return claudeOAuthSingleDeviceBetaRequiredMessage
	}
	return claudeOAuthSingleDeviceBetaRequiredMessage + ", which the official Claude Code client sends. " + b.officialClientStepEN()
}

// ClaudeOAuthSingleDeviceAdmissionFullMessage replaces the single_device
// incoming device limit text on the count_tokens 400. The Messages account
// failover keeps the original: its body is matched by error passthrough
// rules.
func (b ClientBrand) ClaudeOAuthSingleDeviceAdmissionFullMessage() string {
	if !b.Customized() {
		return claudeOAuthSingleDeviceAdmissionFullMessage
	}
	return claudeOAuthSingleDeviceAdmissionFullMessage + " Keep using a device that already works with this site, or contact support to free a slot."
}

// CarpoolBillingMismatchMessage replaces carpoolBillingMismatchMessage on
// the client 400 (Ops keeps the constant). The check can also fail for a
// client the gateway does not know yet, so the text does not blame the
// client and offers support.
func (b ClientBrand) CarpoolBillingMismatchMessage() string {
	if !b.Customized() {
		return carpoolBillingMismatchMessage
	}
	return carpoolBillingMismatchMessage + ": the billing header of this request could not be verified. " + b.officialClientStepEN() +
		" If this keeps happening, contact support."
}

// officialClientStepEN is the English "use the official client" step.
func (b ClientBrand) officialClientStepEN() string {
	return "Use the official Claude Code client; if it is already installed, " + b.setupStepEN() + " and try again."
}

// ClaudeOAuthAccountMisconfiguredMessage replaces the 400 of a Claude OAuth
// account whose settings are incomplete or invalid (account_uuid, the
// single_device fixed device ID or fixed headers); original is the
// unbranded text. The user cannot fix these, so the customized text keeps
// the original as the reason and says to retry or contact support. These
// refusals are returned to the client directly (ClientRequestError), never
// as a failover body matched by error passthrough rules.
func (b ClientBrand) ClaudeOAuthAccountMisconfiguredMessage(original string) string {
	if !b.Customized() {
		return original
	}
	return original + ". This account is misconfigured on our side. Retry later or contact support."
}
