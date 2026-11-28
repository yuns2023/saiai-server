//go:build unit

package server_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func contractDec(s string) *decimal.Decimal {
	v := decimal.RequireFromString(s)
	return &v
}

func contractAskGroup(deps *contractDeps) service.Group {
	plan := "pro"
	return service.Group{ID: 30, Name: "T1-Ask", Platform: service.PlatformAnthropic, RateMultiplier: 1, Status: service.StatusActive,
		SubscriptionType: service.SubscriptionTypeStandard, MarketTier: true, MarketPlan: &plan, MarketPricing: service.MarketPricingAsk,
		MarketAskMin: contractDec("0.3"), MarketAskMax: contractDec("0.6"), MarketAskStep: contractDec("0.0500"),
		CreatedAt: deps.now, UpdatedAt: deps.now}
}

// The base group DTO (groups/available, the key's embedded group) carries
// the pricing and the range as decimal strings; the key carries its cap.
func TestFreePricingFieldsReachUserJSON(t *testing.T) {
	deps := newContractDeps(t)
	ask := contractAskGroup(deps)
	deps.groupRepo.SetActive([]service.Group{ask})
	deps.userSubRepo.SetActiveByUserID(1, nil)
	status, body := doRequest(t, deps.router, http.MethodGet, "/api/v1/groups/available", "", nil)
	require.Equal(t, http.StatusOK, status, body)
	var groups struct {
		Data []map[string]json.RawMessage `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &groups))
	require.Len(t, groups.Data, 1)
	g := groups.Data[0]
	require.JSONEq(t, `"ask"`, string(g["market_pricing"]))
	require.JSONEq(t, `"0.3"`, string(g["market_ask_min"]), "a string, never a float")
	require.JSONEq(t, `"0.6"`, string(g["market_ask_max"]))
	require.JSONEq(t, `"0.05"`, string(g["market_ask_step"]))
	require.NotContains(t, body, "market_plan", "the plan stays admin-only")

	gid := ask.ID
	deps.apiKeyRepo.MustSeed(&service.APIKey{ID: 100, UserID: 1, Key: "sk_custom_1234567890", Name: "Key One", Status: service.StatusActive,
		GroupID: &gid, Group: &ask, MarketMaxRate: contractDec("0.45"), CreatedAt: deps.now, UpdatedAt: deps.now})
	status, body = doRequest(t, deps.router, http.MethodGet, "/api/v1/keys?page=1&page_size=10", "", nil)
	require.Equal(t, http.StatusOK, status, body)
	var keys struct {
		Data struct {
			Items []map[string]json.RawMessage `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &keys))
	require.Len(t, keys.Data.Items, 1)
	require.JSONEq(t, `"0.45"`, string(keys.Data.Items[0]["market_max_rate"]))
	var embedded map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(keys.Data.Items[0]["group"], &embedded))
	require.JSONEq(t, `"ask"`, string(embedded["market_pricing"]))
	require.JSONEq(t, `"0.05"`, string(embedded["market_ask_step"]))
}
