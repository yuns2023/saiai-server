//go:build unit

package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// Texts before the round-3 customized refusals, copied independently: an
// unbranded site (saiai.top, abapi) must keep them byte for byte.
const (
	baselineInvalidAPIKey             = "Invalid API key"
	baselineAPIKeyDisabled            = "API key is disabled"
	baselineAPIKeyGroupInactive       = "API key group is not active"
	baselineModelNotAllowed           = "Model claude-opus-4-5 is not allowed for this group"
	baselineInsufficientAccount       = "Insufficient account balance"
	baselineInsufficientBalance       = "insufficient balance"
	baselineCountTokensTemporarily    = "count_tokens is temporarily unavailable"
	baselineMetadataUserIDRequired    = "Claude OAuth requests require a valid metadata.user_id"
	baselineSingleDeviceBetaRequired  = "Claude OAuth single_device mode requires anthropic-beta to include oauth-2025-04-20"
	baselineSingleDeviceAdmissionFull = "This single_device account has reached its incoming device limit."
	baselineCarpoolBillingMismatch    = "Claude OAuth carpool billing header integrity check failed"
	baselineAccountUUIDRequired       = "Claude OAuth requests require account.extra.account_uuid"
	baselineFixedDeviceIDRequired     = "Claude OAuth single_device mode requires account.extra.claude_oauth_fixed_device_id"
	baselineFixedHeadersInvalid       = "Claude OAuth single_device fixed headers are invalid"
	baselineSupportingModelPrefix     = "No available accounts: no available accounts supporting model: claude-opus-4-5 (total="
)

func TestRound3RefusalsUnbrandedKeepOriginalTexts(t *testing.T) {
	unbranded, _ := terminalTestBrands(t)
	selection := newSelectionFailureError("claude-opus-4-5", selectionFailureStats{Total: 2, ModelUnsupported: 2})
	for _, b := range unbranded {
		require.Equal(t, baselineInvalidAPIKey, b.InvalidAPIKeyMessage())
		require.Equal(t, baselineAPIKeyDisabled, b.APIKeyDisabledMessage("inactive"))
		require.Equal(t, baselineAPIKeyDisabled, b.APIKeyDisabledMessage(StatusAPIKeyDisabled))
		require.Equal(t, baselineAPIKeyGroupInactive, b.APIKeyGroupInactiveMessage())
		require.Equal(t, baselineModelNotAllowed, b.ModelNotAllowedMessage("claude-opus-4-5"))
		require.Equal(t, baselineInsufficientAccount, b.InsufficientAccountBalanceMessage(baselineInsufficientAccount))
		require.Equal(t, baselineInsufficientBalance, b.InsufficientAccountBalanceMessage(baselineInsufficientBalance))
		require.Equal(t, baselineCountTokensTemporarily, b.CountTokensTemporarilyUnavailableMessage())
		require.Equal(t, baselineMetadataUserIDRequired, b.ClaudeOAuthMetadataUserIDRequiredMessage())
		require.Equal(t, baselineSingleDeviceBetaRequired, b.ClaudeOAuthSingleDeviceBetaRequiredMessage())
		require.Equal(t, baselineSingleDeviceAdmissionFull, b.ClaudeOAuthSingleDeviceAdmissionFullMessage())
		require.Equal(t, baselineCarpoolBillingMismatch, b.CarpoolBillingMismatchMessage())
		for _, original := range []string{baselineAccountUUIDRequired, baselineFixedDeviceIDRequired, baselineFixedHeadersInvalid} {
			require.Equal(t, original, b.ClaudeOAuthAccountMisconfiguredMessage(original))
		}
		supporting := b.NoAvailableAccountsMessage(selection)
		require.True(t, strings.HasPrefix(supporting, baselineSupportingModelPrefix), supporting)
		require.Equal(t, "No available accounts: "+selection.Error(), supporting)
	}
	// The unbranded constants themselves.
	require.Equal(t, baselineCarpoolBillingMismatch, carpoolBillingMismatchMessage)
	require.Equal(t, baselineInsufficientBalance, LimitErrorMessage(ErrInsufficientBalance))
	require.Equal(t, baselineAccountUUIDRequired, claudeOAuthAccountUUIDRequiredMessage)
	require.Equal(t, baselineFixedDeviceIDRequired, claudeOAuthFixedDeviceIDRequiredMessage)
	require.Equal(t, baselineFixedHeadersInvalid, claudeOAuthFixedHeadersInvalidMessage)
}

func TestRound3RefusalsBrandedSayWhatToDo(t *testing.T) {
	_, branded := terminalTestBrands(t)
	selection := newSelectionFailureError("claude-opus-4-5", selectionFailureStats{Total: 2, ModelUnsupported: 2})
	for _, b := range branded {
		step := b.setupStepEN()
		invalid := b.InvalidAPIKeyMessage()
		require.Equal(t, "Invalid API key: this site could not validate the key your client sent. Check your keys on the API keys page; if you created a new key, "+step+" to set up your client with it.", invalid)
		disabled := b.APIKeyDisabledMessage("inactive")
		require.Equal(t, "This API key is disabled. Enable it on the API keys page, or use another key.", disabled)
		// The API keys page offers Enable only for "inactive".
		unusable := b.APIKeyDisabledMessage(StatusAPIKeyDisabled)
		require.Equal(t, "This API key cannot be used. Use another key from the API keys page, or contact support.", unusable)
		require.Equal(t, unusable, b.APIKeyDisabledMessage("some_future_state"))
		group := b.APIKeyGroupInactiveMessage()
		require.Equal(t, "This API key's group is not active. Choose another group with Edit on the API keys page if one is available, or use another key.", group)
		model := b.ModelNotAllowedMessage("claude-opus-4-5")
		require.Equal(t, "The requested model is not available in this API key's group. Switch models with /model, or choose a group that offers it with Edit on the API keys page.", model)
		account := b.InsufficientAccountBalanceMessage(baselineInsufficientAccount)
		require.Equal(t, "Insufficient account balance. Top up on the Top up page, then retry.", account)
		balance := b.InsufficientAccountBalanceMessage(baselineInsufficientBalance)
		require.Equal(t, "Insufficient balance. Top up on the Top up page, then retry.", balance)
		countTokens := b.CountTokensTemporarilyUnavailableMessage()
		require.Equal(t, "count_tokens is temporarily unavailable. Retry in a minute. If this keeps happening, contact support.", countTokens)
		official := "Use the official Claude Code client; if it is already installed, " + step + " and try again."
		metadata := b.ClaudeOAuthMetadataUserIDRequiredMessage()
		require.Equal(t, "Claude OAuth requests require a valid metadata.user_id, which the official Claude Code client sends. "+official, metadata)
		beta := b.ClaudeOAuthSingleDeviceBetaRequiredMessage()
		require.Equal(t, "Claude OAuth single_device mode requires anthropic-beta to include oauth-2025-04-20, which the official Claude Code client sends. "+official, beta)
		singleFull := b.ClaudeOAuthSingleDeviceAdmissionFullMessage()
		require.Equal(t, "This single_device account has reached its incoming device limit. Keep using a device that already works with this site, or contact support to free a slot.", singleFull)
		mismatch := b.CarpoolBillingMismatchMessage()
		require.Equal(t, "Claude OAuth carpool billing header integrity check failed: the billing header of this request could not be verified. "+official+" If this keeps happening, contact support.", mismatch)
		supporting := b.NoAvailableAccountsMessage(selection)
		require.Equal(t, "No available accounts: no account can take model claude-opus-4-5 for this request right now. Retry in a minute. If this keeps happening, switch models with /model, or choose another group with Edit on the API keys page.", supporting)
		require.NotContains(t, supporting, "total=", "no internal counters")
		misconfigured := make([]string, 0, 3)
		for _, original := range []string{baselineAccountUUIDRequired, baselineFixedDeviceIDRequired, baselineFixedHeadersInvalid} {
			got := b.ClaudeOAuthAccountMisconfiguredMessage(original)
			require.Equal(t, original+". This account is misconfigured on our side. Retry later or contact support.", got)
			misconfigured = append(misconfigured, got)
		}

		pairs := [][2]string{
			{baselineInvalidAPIKey, invalid}, {baselineAPIKeyDisabled, disabled}, {baselineAPIKeyDisabled, unusable}, {baselineAPIKeyGroupInactive, group},
			{baselineModelNotAllowed, model}, {baselineInsufficientAccount, account}, {baselineInsufficientBalance, balance},
			{baselineCountTokensTemporarily, countTokens}, {baselineMetadataUserIDRequired, metadata},
			{baselineSingleDeviceBetaRequired, beta}, {baselineSingleDeviceAdmissionFull, singleFull},
			{baselineCarpoolBillingMismatch, mismatch}, {baselineSupportingModelPrefix, supporting},
			{baselineAccountUUIDRequired, misconfigured[0]}, {baselineFixedDeviceIDRequired, misconfigured[1]}, {baselineFixedHeadersInvalid, misconfigured[2]},
		}
		for _, pair := range pairs {
			requireNoCJK(t, pair[1])
			require.NotContains(t, strings.ToLower(pair[1]), "saiai")
			requireSameOpsWords(t, pair[0], pair[1])
		}
		// Prefixes Ops and readers rely on.
		require.True(t, strings.HasPrefix(supporting, "No available accounts"))
		require.True(t, strings.HasPrefix(countTokens, baselineCountTokensTemporarily))
		require.True(t, strings.HasPrefix(mismatch, baselineCarpoolBillingMismatch))
		require.True(t, strings.HasPrefix(model, "The requested model "))
		require.NotContains(t, model, "claude-opus-4-5", "branded 400 must not echo the requested model")
	}
}

// Only the plain SelectionFailureError text is replaced: the bare sentinel
// keeps the #291 text, and a reason that wraps it with more context stays
// as is.
func TestNoAvailableAccountsMessageModelReasonOnlyWhenUnwrapped(t *testing.T) {
	_, branded := terminalTestBrands(t)
	b := branded[0]
	plain := newPlainSelectionFailureError("claude-opus-4-5", selectionFailureStats{Total: 1})
	require.Equal(t, b.NoAvailableAccountsMessage(ErrNoAvailableAccounts), b.NoAvailableAccountsMessage(plain))
	wrapped := fmt.Errorf("fallback group: %w", newSelectionFailureError("claude-opus-4-5", selectionFailureStats{Total: 1}))
	require.Equal(t, "No available accounts: "+wrapped.Error(), b.NoAvailableAccountsMessage(wrapped))
}

func TestSubscriptionLimitResetFollowsBrand(t *testing.T) {
	unbranded, branded := terminalTestBrands(t)
	reset := time.Now().Add(2*time.Hour + 30*time.Minute)
	limited := &SubscriptionLimitError{err: ErrWeeklyLimitExceeded, groupName: "CC3000", resetAt: &reset}
	original := `weekly usage limit exceeded (subscription group "CC3000"), resets at ` + formatLimitResetTime(reset)
	ctx := context.Background()
	for _, b := range unbranded {
		require.Equal(t, original, b.LimitErrorMessage(limited))
		require.Equal(t, []string{original}, appendSubscriptionLimitDetail(WithClientBrand(ctx, b), nil, limited))
	}
	require.Equal(t, []string{original}, appendSubscriptionLimitDetail(ctx, nil, limited))
	for _, b := range branded {
		message := b.LimitErrorMessage(limited)
		require.Regexp(t, `^weekly usage limit exceeded \(subscription group "CC3000"\), resets at \d{4}-\d\d-\d\d \d\d:\d\d UTC \(in about (2h 30m|2h 29m)\)$`, message)
		requireSameOpsWords(t, original, message)
		require.Equal(t, []string{message}, appendSubscriptionLimitDetail(WithClientBrand(ctx, b), nil, limited))
		// Without a reset time still in the future, add a support step
		// instead of promising a window reset.
		for _, r := range []*time.Time{nil, ptr(time.Now().Add(-time.Hour))} {
			noReset := &SubscriptionLimitError{err: ErrDailyLimitExceeded, groupName: "CC3000", resetAt: r}
			got := b.LimitErrorMessage(noReset)
			require.Equal(t, `daily usage limit exceeded (subscription group "CC3000"). If this persists, contact support.`, got)
			require.NotContains(t, got, "resets at")
			requireSameOpsWords(t, noReset.Message(), got)
			requireNoCJK(t, got)
		}
		// Unbranded keeps the plain original with no support step (and no
		// reset when there is none).
		require.Equal(t, `daily usage limit exceeded (subscription group "CC3000")`,
			(&SubscriptionLimitError{err: ErrDailyLimitExceeded, groupName: "CC3000"}).Message())
	}

	now := time.Date(2026, 12, 5, 2, 40, 0, 0, time.UTC)
	at := time.Date(2026, 12, 5, 13, 59, 30, 0, time.FixedZone("plus8", 8*3600)) // 05:59:30 UTC
	e := &SubscriptionLimitError{err: ErrFiveHourLimitExceeded, groupName: "Max", resetAt: &at}
	require.Equal(t, `5-hour usage limit exceeded (subscription group "Max"), resets at 2026-12-05 06:00 UTC (in about 3h 20m)`, e.messageEN(now))
	require.Equal(t, `5-hour usage limit exceeded (subscription group "Max"). If this persists, contact support.`, e.messageEN(at.Add(time.Minute)))
}

// The three account-settings refusals are delivered as a ClientRequestError
// (returned straight to the client), not as an UpstreamFailoverError whose
// body error passthrough rules would match. So branding their text, unlike
// the single_device Messages failover, cannot change which rule applies.
func TestClaudeOAuthAccountMisconfiguredIsDirectClientError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	s := &GatewayService{}
	for _, forCountTokens := range []bool{false, true} {
		for _, original := range []string{claudeOAuthAccountUUIDRequiredMessage, claudeOAuthFixedDeviceIDRequiredMessage, claudeOAuthFixedHeadersInvalidMessage} {
			branded, err := NewClientBrand("CCYou.dev", "aitp init")
			require.NoError(t, err)
			msg := branded.ClaudeOAuthAccountMisconfiguredMessage(original)
			got := s.claudeOAuthClientRequestError(nil, forCountTokens, msg, ErrClaudeOAuthAccountUUIDRequired)
			var clientErr *ClientRequestError
			require.ErrorAs(t, got, &clientErr)
			require.Equal(t, http.StatusBadRequest, clientErr.StatusCode)
			require.Equal(t, "invalid_request_error", clientErr.ErrorType)
			require.Equal(t, msg, clientErr.Message)
			var failover *UpstreamFailoverError
			require.False(t, errors.As(got, &failover), "must not be a failover (passthrough-matched) error")
		}
	}
}
