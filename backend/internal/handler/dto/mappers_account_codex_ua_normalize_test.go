//go:build unit

package dto

import (
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestAccountFromServiceShallowOpenAICodexUAPolicy(t *testing.T) {
	normalizeAcct := &service.Account{
		ID:       1,
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeOAuth,
		Extra:    map[string]any{service.OpenAICodexUAModeKey: service.OpenAICodexUAModeNormalize},
	}
	gotNorm := AccountFromServiceShallow(normalizeAcct)
	require.Equal(t, service.OpenAICodexUAModeNormalize, gotNorm.OpenAICodexUAMode)
	require.Empty(t, gotNorm.OpenAICodexUAFixedPreset)

	fixedAcct := &service.Account{
		ID:       10,
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeOAuth,
		Extra: map[string]any{
			service.OpenAICodexUAModeKey:        service.OpenAICodexUAModeFixed,
			service.OpenAICodexUAFixedPresetKey: service.OpenAICodexUAFixedPresetLinux,
		},
	}
	gotFixed := AccountFromServiceShallow(fixedAcct)
	require.Equal(t, service.OpenAICodexUAModeFixed, gotFixed.OpenAICodexUAMode)
	require.Equal(t, service.OpenAICodexUAFixedPresetLinux, gotFixed.OpenAICodexUAFixedPreset)

	// Legacy boolean key still maps cleanly to normalize mode.
	legacyAcct := &service.Account{
		ID:       11,
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeOAuth,
		Extra:    map[string]any{service.OpenAICodexUANormalizeEnabledKey: true},
	}
	gotLegacy := AccountFromServiceShallow(legacyAcct)
	require.Equal(t, service.OpenAICodexUAModeNormalize, gotLegacy.OpenAICodexUAMode)
	require.Empty(t, gotLegacy.OpenAICodexUAFixedPreset)

	// Fixed mode without valid preset fails open to off (omitted).
	brokenFixedAcct := &service.Account{
		ID:       12,
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeOAuth,
		Extra:    map[string]any{service.OpenAICodexUAModeKey: service.OpenAICodexUAModeFixed},
	}
	gotBroken := AccountFromServiceShallow(brokenFixedAcct)
	require.Empty(t, gotBroken.OpenAICodexUAMode)
	require.Empty(t, gotBroken.OpenAICodexUAFixedPreset)

	disabledAcct := &service.Account{
		ID:       2,
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeOAuth,
		Extra:    map[string]any{service.OpenAICodexUAModeKey: service.OpenAICodexUAModeOff},
	}
	require.Empty(t, AccountFromServiceShallow(disabledAcct).OpenAICodexUAMode)

	unsetAcct := &service.Account{
		ID:       3,
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeOAuth,
	}
	require.Empty(t, AccountFromServiceShallow(unsetAcct).OpenAICodexUAMode)

	relayAcct := &service.Account{
		ID:       4,
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeAPIKey,
		Extra: map[string]any{
			service.OpenAICodexUAModeKey:        service.OpenAICodexUAModeFixed,
			service.OpenAICodexUAFixedPresetKey: service.OpenAICodexUAFixedPresetLinux,
			"openai_upstream_protocol":          service.OpenAIUpstreamProtocolCodexNativeRelayV1,
		},
	}
	require.Empty(t, AccountFromServiceShallow(relayAcct).OpenAICodexUAMode)

	apiKeyAcct := &service.Account{
		ID:       5,
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeAPIKey,
		Extra:    map[string]any{service.OpenAICodexUAModeKey: service.OpenAICodexUAModeNormalize},
	}
	require.Empty(t, AccountFromServiceShallow(apiKeyAcct).OpenAICodexUAMode)

	anthropicAcct := &service.Account{
		ID:       6,
		Platform: service.PlatformAnthropic,
		Type:     service.AccountTypeOAuth,
		Extra: map[string]any{
			service.OpenAICodexUAModeKey:        service.OpenAICodexUAModeFixed,
			service.OpenAICodexUAFixedPresetKey: service.OpenAICodexUAFixedPresetMacOS,
		},
	}
	require.Empty(t, AccountFromServiceShallow(anthropicAcct).OpenAICodexUAMode)
}
