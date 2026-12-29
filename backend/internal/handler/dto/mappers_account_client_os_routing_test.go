//go:build unit

package dto

import (
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestAccountFromServiceShallow_ClientOSRouting(t *testing.T) {
	t.Run("anthropic oauth prefer", func(t *testing.T) {
		acc := &service.Account{
			ID:       1,
			Platform: service.PlatformAnthropic,
			Type:     service.AccountTypeOAuth,
			Extra: map[string]any{
				service.ClientOSRoutingModeKey:    "prefer",
				service.ClientOSRoutingTargetsKey: []any{"linux", "windows"},
			},
		}
		out := AccountFromServiceShallow(acc)
		require.Equal(t, service.ClientOSRoutingModePrefer, out.ClientOSRoutingMode)
		require.Equal(t, []string{service.ClientOSFamilyWindows, service.ClientOSFamilyLinux}, out.ClientOSRoutingTargets)
	})

	t.Run("openai oauth strict", func(t *testing.T) {
		acc := &service.Account{
			ID:       2,
			Platform: service.PlatformOpenAI,
			Type:     service.AccountTypeOAuth,
			Extra: map[string]any{
				service.ClientOSRoutingModeKey:    "strict",
				service.ClientOSRoutingTargetsKey: []string{"macos"},
			},
		}
		out := AccountFromServiceShallow(acc)
		require.Equal(t, service.ClientOSRoutingModeStrict, out.ClientOSRoutingMode)
		require.Equal(t, []string{service.ClientOSFamilyMacOS}, out.ClientOSRoutingTargets)
	})

	t.Run("unsupported account omits fields", func(t *testing.T) {
		acc := &service.Account{
			ID:       3,
			Platform: service.PlatformAnthropic,
			Type:     service.AccountTypeAPIKey,
			Extra: map[string]any{
				service.ClientOSRoutingModeKey:    "strict",
				service.ClientOSRoutingTargetsKey: []string{"windows"},
			},
		}
		out := AccountFromServiceShallow(acc)
		require.Empty(t, out.ClientOSRoutingMode)
		require.Empty(t, out.ClientOSRoutingTargets)
	})
}
