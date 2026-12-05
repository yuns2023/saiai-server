//go:build unit

package server_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

// Buyers see a tier's per-model rates (e.g. Fable 2.5x) before they are
// charged: on /groups/available and on the key list's embedded group. The
// admin-only blocked_model_patterns stays out of both.
func TestModelRateMultipliersReachUserJSON(t *testing.T) {
	deps := newContractDeps(t)
	tier := contractAskGroup(deps)
	tier.ModelRateMultipliers = map[string]float64{"claude-fable-*": 2.5}
	tier.BlockedModelPatterns = []string{"claude-secret-*"}
	plain := service.Group{ID: 31, Name: "Plain", Platform: service.PlatformAnthropic, RateMultiplier: 1, Status: service.StatusActive,
		SubscriptionType: service.SubscriptionTypeStandard, CreatedAt: deps.now, UpdatedAt: deps.now}
	// ccyou Pro: Fable is refused there, so its 2.5x is never shown to buyers.
	pro := service.Group{ID: 32, Name: "Pro", Platform: service.PlatformAnthropic, RateMultiplier: 1, Status: service.StatusActive,
		SubscriptionType: service.SubscriptionTypeStandard, ModelRateMultipliers: map[string]float64{"claude-fable-*": 2.5},
		BlockedModelPatterns: []string{"claude-fable-*"}, CreatedAt: deps.now, UpdatedAt: deps.now}
	deps.groupRepo.SetActive([]service.Group{tier, plain, pro})
	deps.userSubRepo.SetActiveByUserID(1, nil)

	status, body := doRequest(t, deps.router, http.MethodGet, "/api/v1/groups/available", "", nil)
	require.Equal(t, http.StatusOK, status, body)
	var groups struct {
		Data []map[string]json.RawMessage `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &groups))
	require.Len(t, groups.Data, 3)
	rates, ok := groups.Data[0]["model_rate_multipliers"]
	require.True(t, ok, body)
	require.JSONEq(t, `{"claude-fable-*": 2.5}`, string(rates))
	rates, ok = groups.Data[1]["model_rate_multipliers"]
	require.True(t, ok, body)
	require.JSONEq(t, `{}`, string(rates), "none is an empty object, never null")
	rates, ok = groups.Data[2]["model_rate_multipliers"]
	require.True(t, ok, body)
	require.JSONEq(t, `{}`, string(rates), "a fully blocked model's multiple is not shown")
	require.NotContains(t, body, "blocked_model_patterns")
	require.NotContains(t, body, "claude-secret-")

	gid := tier.ID
	deps.apiKeyRepo.MustSeed(&service.APIKey{ID: 100, UserID: 1, Key: "sk_custom_1234567890", Name: "Key One", Status: service.StatusActive,
		GroupID: &gid, Group: &tier, CreatedAt: deps.now, UpdatedAt: deps.now})
	status, body = doRequest(t, deps.router, http.MethodGet, "/api/v1/keys?page=1&page_size=10", "", nil)
	require.Equal(t, http.StatusOK, status, body)
	var keys struct {
		Data struct {
			Items []map[string]json.RawMessage `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &keys))
	require.Len(t, keys.Data.Items, 1)
	var embedded map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(keys.Data.Items[0]["group"], &embedded))
	rates, ok = embedded["model_rate_multipliers"]
	require.True(t, ok, body)
	require.JSONEq(t, `{"claude-fable-*": 2.5}`, string(rates))
	require.NotContains(t, body, "blocked_model_patterns")
}
