//go:build unit

package dto

import (
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestAccountFromServiceShallowOpenAICodexInstallationIDMode(t *testing.T) {
	platformAcct := &service.Account{
		ID:       1,
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeOAuth,
		Extra:    map[string]any{service.OpenAICodexInstallationIDModeKey: service.OpenAICodexInstallationIDModePlatform},
	}
	require.Equal(t, "platform", AccountFromServiceShallow(platformAcct).OpenAICodexInstallationIDMode)

	deviceAcct := &service.Account{
		ID:       2,
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeOAuth,
		Extra:    map[string]any{service.OpenAICodexInstallationIDModeKey: service.OpenAICodexInstallationIDModeDevice},
	}
	require.Equal(t, "device", AccountFromServiceShallow(deviceAcct).OpenAICodexInstallationIDMode)

	passthroughAcct := &service.Account{
		ID:       3,
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeOAuth,
		Extra:    map[string]any{service.OpenAICodexInstallationIDModeKey: service.OpenAICodexInstallationIDModePassthrough},
	}
	require.Empty(t, AccountFromServiceShallow(passthroughAcct).OpenAICodexInstallationIDMode)

	relayAcct := &service.Account{
		ID:       4,
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeAPIKey,
		Extra: map[string]any{
			"openai_upstream_protocol":               service.OpenAIUpstreamProtocolCodexNativeRelayV1,
			service.OpenAICodexInstallationIDModeKey: service.OpenAICodexInstallationIDModePlatform,
		},
	}
	require.Empty(t, AccountFromServiceShallow(relayAcct).OpenAICodexInstallationIDMode)

	anthropicAcct := &service.Account{
		ID:       5,
		Platform: service.PlatformAnthropic,
		Type:     service.AccountTypeOAuth,
		Extra:    map[string]any{service.OpenAICodexInstallationIDModeKey: service.OpenAICodexInstallationIDModePlatform},
	}
	require.Empty(t, AccountFromServiceShallow(anthropicAcct).OpenAICodexInstallationIDMode)
}
