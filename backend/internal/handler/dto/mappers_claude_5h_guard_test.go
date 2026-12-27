package dto

import (
	"encoding/json"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestAccountFromService_Claude5hNewSessionGuard(t *testing.T) {
	t.Run("anthropic oauth defaults to enabled 80", func(t *testing.T) {
		out := AccountFromService(&service.Account{
			Platform: service.PlatformAnthropic,
			Type:     service.AccountTypeOAuth,
		})
		require.NotNil(t, out.ClaudeOAuth5hNewSessionGuardEnabled)
		require.True(t, *out.ClaudeOAuth5hNewSessionGuardEnabled)
		require.NotNil(t, out.ClaudeOAuth5hNewSessionGuardThresholdPercent)
		require.Equal(t, 80.0, *out.ClaudeOAuth5hNewSessionGuardThresholdPercent)
	})

	t.Run("anthropic setup token serializes explicit false and custom threshold", func(t *testing.T) {
		out := AccountFromService(&service.Account{
			Platform: service.PlatformAnthropic,
			Type:     service.AccountTypeSetupToken,
			Extra: map[string]any{
				service.ClaudeOAuth5hNewSessionGuardEnabledKey:          false,
				service.ClaudeOAuth5hNewSessionGuardThresholdPercentKey: 92.5,
			},
		})
		require.NotNil(t, out.ClaudeOAuth5hNewSessionGuardEnabled)
		require.False(t, *out.ClaudeOAuth5hNewSessionGuardEnabled)
		require.NotNil(t, out.ClaudeOAuth5hNewSessionGuardThresholdPercent)
		require.Equal(t, 92.5, *out.ClaudeOAuth5hNewSessionGuardThresholdPercent)

		raw, err := json.Marshal(out)
		require.NoError(t, err)
		require.Contains(t, string(raw), `"claude_oauth_5h_new_session_guard_enabled":false`)
		require.Contains(t, string(raw), `"claude_oauth_5h_new_session_guard_threshold_percent":92.5`)
	})

	t.Run("non-anthropic-oauth leaves fields nil", func(t *testing.T) {
		for _, acc := range []*service.Account{
			{Platform: service.PlatformAnthropic, Type: service.AccountTypeAPIKey},
			{Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth},
		} {
			out := AccountFromService(acc)
			require.Nil(t, out.ClaudeOAuth5hNewSessionGuardEnabled)
			require.Nil(t, out.ClaudeOAuth5hNewSessionGuardThresholdPercent)
		}
	})
}
