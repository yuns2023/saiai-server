package dto

import (
	"encoding/json"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func marketListingTestAccount(id int64, listing *service.AccountMarketListing) *service.Account {
	return &service.Account{
		ID:             id,
		Name:           "acc",
		Platform:       service.PlatformAnthropic,
		Type:           service.AccountTypeOAuth,
		GroupIDs:       []int64{3},
		Groups:         []*service.Group{{ID: 3, Name: "admin-group"}},
		AccountGroups:  []service.AccountGroup{{AccountID: id, GroupID: 3}},
		MarketGroupIDs: []int64{7},
		MarketListing:  listing,
	}
}

func decodeJSONObject(t *testing.T, v any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, json.Unmarshal(raw, &out))
	return out
}

func TestAdminAccountMarketListingProjection(t *testing.T) {
	ask := decimal.RequireFromString("0.0400")
	listed := &service.AccountMarketListing{GroupID: 7, OwnerUserID: 42, Version: 9, AskRate: &ask}
	fixed := &service.AccountMarketListing{GroupID: 8, OwnerUserID: 42, Version: 2}

	cases := []struct {
		name    string
		listing *service.AccountMarketListing
		want    any
	}{
		{"free pricing tier", listed, map[string]any{"group_id": float64(7), "status": "listed", "ask_rate": "0.04"}},
		{"fixed tier", fixed, map[string]any{"group_id": float64(8), "status": "listed", "ask_rate": nil}},
		{"not listed", nil, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			acc := marketListingTestAccount(11, tc.listing)
			group := &service.Group{ID: 3, Name: "admin-group", AccountGroups: []service.AccountGroup{{AccountID: 11, GroupID: 3, Account: acc}}}
			// Every admin account mapper path: shallow, full, and the account
			// nested under an admin group's account_groups.
			shallow := decodeJSONObject(t, AccountFromServiceShallow(acc))
			full := decodeJSONObject(t, AccountFromService(acc))
			adminGroup := decodeJSONObject(t, GroupFromServiceAdmin(group))
			agList, ok := adminGroup["account_groups"].([]any)
			require.True(t, ok)
			require.Len(t, agList, 1)
			ag, ok := agList[0].(map[string]any)
			require.True(t, ok)
			nested, ok := ag["account"].(map[string]any)
			require.True(t, ok)

			for path, out := range map[string]map[string]any{"shallow": shallow, "full": full, "nested": nested} {
				got, present := out["market_listing"]
				require.True(t, present, "%s: market_listing must always be present (null when not listed)", path)
				require.Equal(t, tc.want, got, path)
				if obj, isObj := got.(map[string]any); isObj {
					require.Len(t, obj, 3, "%s: no owner/version in the admin projection", path)
					require.NotContains(t, obj, "owner_user_id")
					require.NotContains(t, obj, "version")
				}
				// The listing never joins the admin bindings.
				require.Equal(t, []any{float64(3)}, out["group_ids"], path)
				require.NotContains(t, out, "market_group_ids", path)
			}
			groups, ok := full["groups"].([]any)
			require.True(t, ok)
			require.Len(t, groups, 1)
		})
	}
}

func TestUserFacingPayloadsCarryNoMarketListing(t *testing.T) {
	ask := decimal.RequireFromString("0.04")
	acc := marketListingTestAccount(11, &service.AccountMarketListing{GroupID: 7, OwnerUserID: 42, Version: 9, AskRate: &ask})
	group := &service.Group{ID: 3, Name: "admin-group", AccountGroups: []service.AccountGroup{{AccountID: 11, GroupID: 3, Account: acc}}}
	log := &service.UsageLog{ID: 1, AccountID: acc.ID, Account: acc, GroupID: &group.ID, Group: group}
	key := &service.APIKey{ID: 1, Group: group}

	payloads := map[string]any{
		"public group":    GroupFromService(group),
		"account summary": AccountSummaryFromService(acc),
		"user usage log":  UsageLogFromService(log),
		"user api key":    APIKeyFromService(key),
	}
	for name, payload := range payloads {
		raw, err := json.Marshal(payload)
		require.NoError(t, err)
		require.NotContains(t, string(raw), "market_listing", name)
		require.NotContains(t, string(raw), "ask_rate", name)
	}
}
