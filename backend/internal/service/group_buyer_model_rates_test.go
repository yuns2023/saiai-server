//go:build unit

package service

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBuyerModelRateMultipliers(t *testing.T) {
	rates := func() map[string]float64 {
		return map[string]float64{"claude-fable-*": 2.5, "claude-fable-5": 3, "claude-opus-*": 1.5}
	}
	cases := []struct {
		name    string
		blocked []string
		want    map[string]float64
	}{
		{"nothing blocked", nil, rates()},
		{"same pattern blocked (ccyou Pro)", []string{"claude-fable-*"}, map[string]float64{"claude-opus-*": 1.5}},
		{"broader trailing-* pattern covers both", []string{"claude-*"}, map[string]float64{}},
		{"bare * blocks everything", []string{"*"}, map[string]float64{}},
		{"case and spaces are normalised", []string{" Claude-Fable-* "}, map[string]float64{"claude-opus-*": 1.5}},
		{"exact model blocked: only that rule", []string{"claude-fable-5"}, map[string]float64{"claude-fable-*": 2.5, "claude-opus-*": 1.5}},
		{"partial overlap keeps the rule", []string{"claude-fable-preview-*"}, rates()},
		{"* in the middle keeps the rule", []string{"claude-*-fable*", "claude*fable-*"}, rates()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := rates()
			g := &Group{ModelRateMultipliers: src, BlockedModelPatterns: tc.blocked}
			got := g.BuyerModelRateMultipliers()
			require.Equal(t, tc.want, got)
			// A copy: the configuration is never changed.
			for k := range got {
				got[k] = 99
			}
			require.Equal(t, rates(), src)
		})
	}

	t.Run("nil map and nil group give an empty object", func(t *testing.T) {
		got := (&Group{}).BuyerModelRateMultipliers()
		require.NotNil(t, got)
		require.Empty(t, got)
		var nilGroup *Group
		require.NotNil(t, nilGroup.BuyerModelRateMultipliers())
	})

	t.Run("hosted groups never apply model rates", func(t *testing.T) {
		g := &Group{Platform: PlatformAnthropic, IsExclusive: true, SubscriptionType: SubscriptionTypeStandard, HostedUsageEnabled: true,
			RateMultiplier: 0.1, ModelRateMultipliers: rates()}
		require.True(t, g.UsesHostedUsage())
		require.Empty(t, g.BuyerModelRateMultipliers())
		require.InDelta(t, 2.5, g.ModelRateMultipliers["claude-fable-*"], 0)
	})
}
