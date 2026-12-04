//go:build unit

package service

import (
	"errors"
	"fmt"
	"testing"
	"unicode"

	"github.com/stretchr/testify/require"
)

// Texts before the customized gateway refusals, copied independently: an
// unbranded site (saiai.top, abapi) must keep them byte for byte.
const (
	baselineCarpoolDevicesFull = "No available Claude OAuth carpool account has free device slots. Please retry later or contact your administrator."
	baselineClaudeDeviceLimit  = "Claude Code device limit reached. Redeem a device code or contact your administrator."
)

func requireNoCJK(t *testing.T, text string) {
	t.Helper()
	for _, r := range text {
		require.False(t, unicode.Is(unicode.Han, r), "CJK in %q", text)
	}
}

func TestGatewayRefusalsUnbrandedKeepOriginalTexts(t *testing.T) {
	unset, err := NewClientBrand(" ", "  ")
	require.NoError(t, err)
	for _, b := range []ClientBrand{{}, unset} {
		require.Equal(t, baselineCarpoolDevicesFull, b.CarpoolDevicesFullMessage(false))
		require.Equal(t, baselineCarpoolDevicesFull, b.CarpoolDevicesFullMessage(true))
		require.Equal(t, baselineClaudeDeviceLimit, b.ClaudeDeviceLimitMessage())
		require.Equal(t, "No available accounts: no available accounts", b.NoAvailableAccountsMessage(ErrNoAvailableAccounts))
		other := fmt.Errorf("%w: session ownership changed; retry request", ErrNoAvailableAccounts)
		require.Equal(t, "No available accounts: "+other.Error(), b.NoAvailableAccountsMessage(other))
		require.Equal(t, "No available accounts: ", b.NoAvailableAccountsMessage(nil))
	}
}

func TestGatewayRefusalsBrandedSayWhatToDo(t *testing.T) {
	for _, tc := range [][2]string{{"CCYou.dev", "aitp init"}, {"CCYou.dev", ""}, {"", "aitp init"}} {
		b, err := NewClientBrand(tc[0], tc[1])
		require.NoError(t, err)

		full := b.CarpoolDevicesFullMessage(false)
		require.Equal(t, "No available Claude OAuth carpool account could admit this device right now. Retry in a few minutes.", full)
		ask := b.CarpoolDevicesFullMessage(true)
		require.Equal(t, full+" If this persists, raising the max price on the API keys page may make more accounts available.", ask)

		require.Equal(t, "Claude Code device limit reached for your account. Keep using a device that already works with this site, or contact support to free a slot.", b.ClaudeDeviceLimitMessage())

		require.Equal(t, "No available accounts: we couldn't find an eligible account for this request. Retry in a minute. If this keeps happening, contact support.", b.NoAvailableAccountsMessage(ErrNoAvailableAccounts))
		// Only the bare reason is replaced; any other reason stays visible.
		other := fmt.Errorf("%w: session ownership changed; retry request", ErrNoAvailableAccounts)
		require.Equal(t, "No available accounts: "+other.Error(), b.NoAvailableAccountsMessage(other))
		plain := errors.New("group lookup failed")
		require.Equal(t, "No available accounts: group lookup failed", b.NoAvailableAccountsMessage(plain))

		for _, text := range []string{full, ask, b.ClaudeDeviceLimitMessage(), b.NoAvailableAccountsMessage(ErrNoAvailableAccounts), b.DeviceAuthorizationUnavailableMessage()} {
			requireNoCJK(t, text)
		}
		// Ops groups refusals by these prefixes.
		require.Regexp(t, `^No available Claude OAuth carpool account`, full)
		require.Regexp(t, `^No available accounts`, b.NoAvailableAccountsMessage(ErrNoAvailableAccounts))
	}
}

func TestMarketAskRefusalsAreEnglish(t *testing.T) {
	requireNoCJK(t, MarketNoSellerUnderCapMessage)
	requireNoCJK(t, MarketCapRequiredGatewayMessage)
	for _, reason := range []string{
		marketRefusalMarketDisabled, marketRefusalFreePricingDisabled, marketRefusalNotPriced,
		marketRefusalKeyInactive, marketRefusalKeyMoved, marketRefusalStateUnknown,
	} {
		_, message, _ := MarketAskReasonAnswer(reason)
		require.NotEmpty(t, message)
		requireNoCJK(t, message)
	}
}
