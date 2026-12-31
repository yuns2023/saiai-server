//go:build unit

package dto

import (
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestAccountFromServiceShallowOpenAICodexUANormalizeEnabled(t *testing.T) {
	enabledAcct := &service.Account{
		ID:       1,
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeOAuth,
		Extra:    map[string]any{service.OpenAICodexUANormalizeEnabledKey: true},
	}
	got := AccountFromServiceShallow(enabledAcct).OpenAICodexUANormalizeEnabled
	require.NotNil(t, got)
	require.True(t, *got)

	disabledAcct := &service.Account{
		ID:       2,
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeOAuth,
		Extra:    map[string]any{service.OpenAICodexUANormalizeEnabledKey: false},
	}
	require.Nil(t, AccountFromServiceShallow(disabledAcct).OpenAICodexUANormalizeEnabled)

	unsetAcct := &service.Account{
		ID:       3,
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeOAuth,
	}
	require.Nil(t, AccountFromServiceShallow(unsetAcct).OpenAICodexUANormalizeEnabled)

	relayAcct := &service.Account{
		ID:       4,
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeAPIKey,
		Extra: map[string]any{
			service.OpenAICodexUANormalizeEnabledKey: true,
			"openai_upstream_protocol":               service.OpenAIUpstreamProtocolCodexNativeRelayV1,
		},
	}
	require.Nil(t, AccountFromServiceShallow(relayAcct).OpenAICodexUANormalizeEnabled)

	apiKeyAcct := &service.Account{
		ID:       5,
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeAPIKey,
		Extra:    map[string]any{service.OpenAICodexUANormalizeEnabledKey: true},
	}
	require.Nil(t, AccountFromServiceShallow(apiKeyAcct).OpenAICodexUANormalizeEnabled)

	anthropicAcct := &service.Account{
		ID:       6,
		Platform: service.PlatformAnthropic,
		Type:     service.AccountTypeOAuth,
		Extra:    map[string]any{service.OpenAICodexUANormalizeEnabledKey: true},
	}
	require.Nil(t, AccountFromServiceShallow(anthropicAcct).OpenAICodexUANormalizeEnabled)
}
