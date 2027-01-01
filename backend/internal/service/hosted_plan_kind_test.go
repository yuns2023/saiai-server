//go:build unit

package service

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHostedPlanKindMultiPlatformValidationAndMapping(t *testing.T) {
	validByPlatform := map[string]map[string]string{
		PlatformAnthropic: {
			HostedPlanKindPro:          "pro",
			HostedPlanKindTeamStandard: "pro",
			HostedPlanKindMax:          "max",
			HostedPlanKindTeamPremium:  "max",
			HostedPlanKindUltra:        "ultra",
		},
		PlatformOpenAI: {
			HostedPlanKindCodexPlus: "codex_plus",
			HostedPlanKindCodexPro:  "codex_pro",
			HostedPlanKindCodexTeam: "codex_team",
		},
		PlatformAntigravity: {
			HostedPlanKindAgyStandard: "agy_standard",
			HostedPlanKindAgyPro:      "agy_pro",
			HostedPlanKindAgyUltra:    "agy_ultra",
		},
		PlatformGrok: {
			HostedPlanKindGrokPro:   "grok_pro",
			HostedPlanKindGrokHeavy: "grok_heavy",
		},
	}

	allPlatforms := []string{PlatformAnthropic, PlatformOpenAI, PlatformAntigravity, PlatformGrok}
	for platform, kinds := range validByPlatform {
		for kind, wantMarketPlan := range kinds {
			require.True(t, ValidHostedPlanKindForPlatform(platform, kind), "platform=%s kind=%s", platform, kind)
			require.Equal(t, wantMarketPlan, MarketPlanForKind(kind), "kind=%s", kind)

			// ValidHostedPlanKind stays strictly Claude-only.
			require.Equal(t, platform == PlatformAnthropic, ValidHostedPlanKind(kind), "ValidHostedPlanKind(%s)", kind)

			// Cross-platform mismatches must be rejected.
			for _, other := range allPlatforms {
				if other == platform {
					continue
				}
				require.False(t, ValidHostedPlanKindForPlatform(other, kind), "other=%s must reject kind=%s", other, kind)
			}
		}
	}

	for _, bad := range []string{"", "Pro", "codex", "agy_free", "grok_free", "enterprise", " pro"} {
		require.Empty(t, MarketPlanForKind(bad), bad)
		require.False(t, ValidHostedPlanKind(bad), bad)
		for _, p := range allPlatforms {
			require.False(t, ValidHostedPlanKindForPlatform(p, bad), "platform=%s kind=%s", p, bad)
		}
	}
	require.False(t, ValidHostedPlanKindForPlatform("gemini", HostedPlanKindPro))
	require.False(t, ValidHostedPlanKindForPlatform("", HostedPlanKindPro))
}
