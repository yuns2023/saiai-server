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
			BlockedModelPatterns: []string{"claude-fable-*"}, ModelRouting: map[string][]int64{"claude-*": {1}}}
		raw, err := json.Marshal(GroupFromService(g))
		require.NoError(t, err)
		var obj map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(raw, &obj))
		rates, ok := obj["model_rate_multipliers"]
		require.True(t, ok)
		require.JSONEq(t, `{"claude-fable-*": 2.5}`, string(rates))
		require.NotContains(t, obj, "blocked_model_patterns")
		require.NotContains(t, obj, "model_routing")
	})

	t.Run("admin JSON has exactly one model_rate_multipliers", func(t *testing.T) {
		g := &service.Group{ID: 4, ModelRateMultipliers: map[string]float64{"claude-fable-*": 2.5},
			BlockedModelPatterns: []string{"claude-fable-*"}}
		raw, err := json.Marshal(GroupFromServiceAdmin(g))
		require.NoError(t, err)
		require.Equal(t, 1, countJSONKey(t, raw, "model_rate_multipliers"))
		var obj map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(raw, &obj))
		rates, ok := obj["model_rate_multipliers"]
		require.True(t, ok)
		require.JSONEq(t, `{"claude-fable-*": 2.5}`, string(rates))
		blocked, ok := obj["blocked_model_patterns"]
		require.True(t, ok)
		require.JSONEq(t, `["claude-fable-*"]`, string(blocked))
	})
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
