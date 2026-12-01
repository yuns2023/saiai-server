//go:build integration

package repository

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

// The admin account list read (ListWithFilters) keeps the owner's market
// listing apart from the admin bindings, and the admin DTO projects it as
// market_listing without leaking it into group_ids.
func TestAdminAccountListCarriesMarketListingApartFromBindings(t *testing.T) {
	ctx := context.Background()
	f := newMarketFixture(t)
	owner := f.user(t)
	tier := f.group(t, true)
	ordinary := f.group(t, false)
	acc := f.account(t, owner)
	f.configure(t, acc, tier)
	_, err := f.list(acc, owner, tier)
	require.NoError(t, err)
	require.NoError(t, f.accounts.BindGroups(ctx, acc, []int64{ordinary}))

	find := func() service.Account {
		t.Helper()
		var name string
		require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT name FROM accounts WHERE id = $1", acc).Scan(&name))
		page, _, err := f.accounts.ListWithFilters(ctx, pagination.PaginationParams{Page: 1, PageSize: 50}, "", "", "", name, 0, service.AccountListSort{})
		require.NoError(t, err)
		for _, a := range page {
			if a.ID == acc {
				return a
			}
		}
		t.Fatalf("account %d missing from the admin list", acc)
		return service.Account{}
	}

	listed := find()
	require.Equal(t, []int64{ordinary}, listed.GroupIDs)
	require.Equal(t, []int64{tier}, listed.MarketGroupIDs)
	require.NotNil(t, listed.MarketListing)
	require.Equal(t, tier, listed.MarketListing.GroupID)
	require.Nil(t, listed.MarketListing.AskRate, "fixed tier: no ask")

	raw, err := json.Marshal(dto.AccountFromService(&listed))
	require.NoError(t, err)
	var out map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &out))
	require.JSONEq(t, `{"group_id":`+strconv.FormatInt(tier, 10)+`,"status":"listed","ask_rate":null}`, string(out["market_listing"]))
	require.JSONEq(t, `[`+strconv.FormatInt(ordinary, 10)+`]`, string(out["group_ids"]))

	// Back to self-use: no listing, the admin binding stays.
	svc := service.NewMarketListingService(f.market, NewSettingRepository(integrationEntClient))
	_, err = svc.OwnerSet(ctx, owner, acc, 0, false)
	require.NoError(t, err)
	unlisted := find()
	require.Equal(t, []int64{ordinary}, unlisted.GroupIDs)
	require.Nil(t, unlisted.MarketListing)
	raw, err = json.Marshal(dto.AccountFromService(&unlisted))
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(raw, &out))
	require.Equal(t, "null", string(out["market_listing"]))
}
