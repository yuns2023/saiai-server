//go:build unit

package dto

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

// The public group DTO (groups/available, a key's embedded group) carries the
// per-model rates so buyers see them before they are charged. Nil becomes {}
// (never null) and the map is a copy, not an alias of the service group's.
func TestPublicGroupModelRateMultipliers(t *testing.T) {
	t.Run("nil becomes an empty object", func(t *testing.T) {
		out := GroupFromService(&service.Group{ID: 1})
		require.NotNil(t, out.ModelRateMultipliers)
		require.Empty(t, out.ModelRateMultipliers)
		raw, err := json.Marshal(out)
		require.NoError(t, err)
		var obj map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(raw, &obj))
		rates, ok := obj["model_rate_multipliers"]
		require.True(t, ok)
		require.JSONEq(t, `{}`, string(rates))
	})

	t.Run("map is copied, not aliased", func(t *testing.T) {
		src := map[string]float64{"claude-fable-*": 2.5}
		g := &service.Group{ID: 2, ModelRateMultipliers: src}
		for _, out := range []*Group{GroupFromService(g), GroupFromServiceShallow(g)} {
			require.Equal(t, map[string]float64{"claude-fable-*": 2.5}, out.ModelRateMultipliers)
			out.ModelRateMultipliers["claude-fable-*"] = 9
			require.InDelta(t, 2.5, src["claude-fable-*"], 0)
		}
	})

	t.Run("public JSON exposes the rates but no admin-only fields", func(t *testing.T) {
		g := &service.Group{ID: 3, ModelRateMultipliers: map[string]float64{"claude-fable-*": 2.5},
			BlockedModelPatterns: []string{"claude-secret-*"}, ModelRouting: map[string][]int64{"claude-*": {1}}}
		obj := groupJSON(t, GroupFromService(g))
		require.JSONEq(t, `{"claude-fable-*": 2.5}`, string(obj["model_rate_multipliers"]))
		require.NotContains(t, obj, "blocked_model_patterns")
		require.NotContains(t, obj, "model_routing")
	})

	// ccyou Pro: Fable is blocked and also carries 2.5x. Buyers must not be
	// told about a multiple that can never apply; admins keep the full rule
	// (saving the admin form must not overwrite it with {}).
	t.Run("blocked models: buyer view drops the rule, admin keeps it", func(t *testing.T) {
		g := &service.Group{ID: 9, ModelRateMultipliers: map[string]float64{"claude-fable-*": 2.5},
			BlockedModelPatterns: []string{"claude-fable-*"}}
		for _, pub := range []*Group{GroupFromService(g), GroupFromServiceShallow(g)} {
			require.JSONEq(t, `{}`, string(groupJSON(t, pub)["model_rate_multipliers"]))
		}
		admin := groupJSON(t, GroupFromServiceAdmin(g))
		require.JSONEq(t, `{"claude-fable-*": 2.5}`, string(admin["model_rate_multipliers"]))
		require.JSONEq(t, `["claude-fable-*"]`, string(admin["blocked_model_patterns"]))
	})

	t.Run("hosted groups: buyer view {}, admin keeps the configuration", func(t *testing.T) {
		g := &service.Group{ID: 5, Platform: service.PlatformAnthropic, IsExclusive: true, SubscriptionType: service.SubscriptionTypeStandard,
			HostedUsageEnabled: true, RateMultiplier: 0.1, ModelRateMultipliers: map[string]float64{"claude-fable-*": 2.5}}
		require.True(t, g.UsesHostedUsage())
		require.JSONEq(t, `{}`, string(groupJSON(t, GroupFromService(g))["model_rate_multipliers"]))
		require.JSONEq(t, `{"claude-fable-*": 2.5}`, string(groupJSON(t, GroupFromServiceAdmin(g))["model_rate_multipliers"]))
	})

	t.Run("admin JSON has exactly one model_rate_multipliers", func(t *testing.T) {
		g := &service.Group{ID: 4, ModelRateMultipliers: map[string]float64{"claude-fable-*": 2.5}}
		admin := GroupFromServiceAdmin(g)
		raw, err := json.Marshal(admin)
		require.NoError(t, err)
		require.Equal(t, 1, countJSONKey(t, raw, "model_rate_multipliers"))
		require.JSONEq(t, `{"claude-fable-*": 2.5}`, string(groupJSON(t, admin)["model_rate_multipliers"]))
		// Admin copy, not an alias either.
		admin.ModelRateMultipliers["claude-fable-*"] = 9
		require.InDelta(t, 2.5, g.ModelRateMultipliers["claude-fable-*"], 0)
		nilAdmin := groupJSON(t, GroupFromServiceAdmin(&service.Group{ID: 6}))
		require.JSONEq(t, `{}`, string(nilAdmin["model_rate_multipliers"]))
	})
}

func groupJSON(t *testing.T, v any) map[string]json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	var obj map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &obj))
	return obj
}

// countJSONKey counts top-level occurrences of key in a JSON object (a map
// decode would silently collapse duplicates).
func countJSONKey(t *testing.T, raw []byte, key string) int {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	require.NoError(t, err)
	require.Equal(t, json.Delim('{'), tok)
	n := 0
	for dec.More() {
		k, err := dec.Token()
		require.NoError(t, err)
		name, ok := k.(string)
		require.True(t, ok)
		if name == key {
			n++
		}
		var skip json.RawMessage
		require.NoError(t, dec.Decode(&skip))
	}
	return n
}
