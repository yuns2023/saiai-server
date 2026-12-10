//go:build integration

package repository

import (
	"context"
	"testing"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

// Platform relay accounts (Anthropic API-key accounts with
// extra.market_platform_relay = true) in free pricing tiers.

// relayAccount creates an owned Anthropic API-key relay account.
func (f *marketFixture) relayAccount(t *testing.T, owner int64, relay bool) int64 {
	t.Helper()
	extra := map[string]any{}
	if relay {
		extra[service.MarketPlatformRelayExtraKey] = true
	}
	acc := mustCreateAccount(t, integrationEntClient, &service.Account{
		Name: "relay " + uuid.NewString(), Platform: service.PlatformAnthropic, Type: service.AccountTypeAPIKey,
		Concurrency: 4, Extra: extra,
		Credentials: map[string]any{"api_key": "relay-" + "it-" + "key", "base_url": "https://relay.example.invalid"},
	})
	f.accountIDs = append(f.accountIDs, acc.ID)
	_, err := f.owners.SetAccountOwner(context.Background(), acc.ID, &owner, 1)
	require.NoError(t, err)
	return acc.ID
}

func requireNotEligibleReason(t *testing.T, err error, reason string) {
	t.Helper()
	require.Error(t, err)
	app := infraerrors.FromError(err)
	require.Equal(t, "MARKET_ACCOUNT_NOT_ELIGIBLE", app.Reason, "%v", err)
	require.Equal(t, reason, app.Metadata["reason"], "%v", err)
}

func TestMarketPlatformRelayListing(t *testing.T) {
	ctx := context.Background()
	f := newMarketFixture(t)
	freePricingSettings(t, true, 0)
	owner := f.user(t)

	fixedTier := f.group(t, true)
	askTier := f.askTier(t, "0.3", "0.6", "0.05", false)

	// A plan with fixed tiers only: a relay cannot be configured for it.
	relay := f.relayAccount(t, owner, true)
	_, err := f.market.AdminConfigure(ctx, service.MarketAdminConfigureParams{AccountID: relay, AdminUserID: 1, Plan: marketGroupPlan(t, fixedTier)})
	requireNotEligibleReason(t, err, service.MarketReasonRelayAskOnly)
	_, err = f.listingService().AdminConfigure(ctx, 1, relay, marketGroupPlan(t, fixedTier))
	requireNotEligibleReason(t, err, service.MarketReasonRelayAskOnly)

	// A relay with a model mapping (read from the locked row) is refused.
	mapped := f.relayAccount(t, owner, true)
	_, err = integrationDB.ExecContext(ctx, `UPDATE accounts SET credentials = credentials ||
		jsonb_build_object('model_mapping', jsonb_build_object('claude-fable-5', 'claude-sonnet-4-5')) WHERE id = $1`, mapped)
	require.NoError(t, err)
	_, err = f.listingService().AdminConfigure(ctx, 1, mapped, marketGroupPlan(t, askTier))
	requireNotEligibleReason(t, err, service.MarketReasonRelayModelMapping)
	facts, err := f.market.GetAccountFacts(ctx, mapped)
	require.NoError(t, err)
	require.Equal(t, service.MarketReasonRelayModelMapping, service.MarketAccountIneligibleReason(facts))

	// A plain API-key account is never configurable.
	plain := f.relayAccount(t, owner, false)
	_, err = f.listingService().AdminConfigure(ctx, 1, plain, marketGroupPlan(t, askTier))
	requireNotEligibleReason(t, err, service.MarketReasonNotSetupToken)

	// A plan with a fixed and an ask tier: configurable; listing into the
	// fixed tier is refused, the ask tier is allowed.
	f.configure(t, relay, askTier, fixedTier)
	view, err := f.listingService().OwnerGet(ctx, owner, relay)
	require.NoError(t, err)
	require.True(t, view.CanList, "%v", view.UnavailableReasons)
	// Per tier: the fixed tier is not available to a relay.
	adminView, err := f.listingService().AdminGet(ctx, relay)
	require.NoError(t, err)
	require.Equal(t, []int64{askTier}, adminView.Listing.AllowedGroupIDs)
	for _, tier := range view.AllowedTiers {
		require.Equal(t, tier.GroupID == askTier, tier.Available, "tier %d", tier.GroupID)
	}
	requireNotEligibleReason(t, f.listAsk(relay, owner, fixedTier, ""), service.MarketReasonRelayAskOnly)
	status, _, _ := listingAsk(t, relay)
	require.Equal(t, service.MarketListingStatusUnlisted, status)

	// No explicit tier: the fixed tier does not make the choice ambiguous.
	require.NoError(t, f.listAsk(relay, owner, 0, "0.5"))
	status, ask, _ := listingAsk(t, relay)
	require.Equal(t, service.MarketListingStatusListed, status)
	require.Equal(t, "0.5000", ask.String)
	listing, err := f.market.GetListing(ctx, relay)
	require.NoError(t, err)
	require.Equal(t, askTier, *listing.SelectedGroupID)

	// Ask changes work as for any seller.
	require.NoError(t, f.listAsk(relay, owner, askTier, "0.55"))
	_, ask, _ = listingAsk(t, relay)
	require.Equal(t, "0.5500", ask.String)

	// The owner view of a relay whose plan has fixed tiers only: nothing
	// to list into.
	relay2 := f.relayAccount(t, owner, true)
	// Configured with the ask tier's plan; then a fixed tier joins the
	// plan and the ask tier is deactivated (test setup through SQL).
	f.configure(t, relay2, askTier)
	otherFixed := f.group(t, true)
	_, err = integrationDB.ExecContext(ctx, "UPDATE groups SET market_plan = $2 WHERE id = $1", otherFixed, marketGroupPlan(t, askTier))
	require.NoError(t, err)
	_, err = integrationDB.ExecContext(ctx, "UPDATE groups SET status = 'inactive' WHERE id = $1", askTier)
	require.NoError(t, err)
	view, err = f.listingService().OwnerGet(ctx, owner, relay2)
	require.NoError(t, err)
	require.False(t, view.CanList)
	require.Contains(t, view.UnavailableReasons, service.MarketReasonNoAllowedTier)
	requireNotEligibleReason(t, f.listAsk(relay2, owner, 0, ""), service.MarketReasonRelayAskOnly)
}

func TestStatusDeviceRoomReaderNoDeviceRegistry(t *testing.T) {
	ctx := context.Background()
	rdb := testRedis(t)
	cache := &identityCache{rdb: rdb}
	const base = int64(972_000_000)
	now, err := rdb.Time(ctx).Result()
	require.NoError(t, err)

	// A wrong-type registry key would make HLEN fail: it is never read.
	require.NoError(t, rdb.Set(ctx, carpoolRecordedKey(base+1), "a string, not a hash", 0).Err())
	require.NoError(t, rdb.ZAdd(ctx, accountSlotKey(base+1), redis.Z{Score: float64(now.Unix()), Member: "lease-a"}).Err())
	require.NoError(t, rdb.ZAdd(ctx, accountBuyerSlotKey(base+1), redis.Z{Score: float64(now.Unix()), Member: "lease-a"}).Err())

	got := cache.ReadStatusDeviceRoom(ctx, []service.StatusDeviceRoomQuery{
		{AccountID: base + 1, NoDeviceRegistry: true, TotalMax: 2, BuyerMax: 2},
		{AccountID: base + 2, NoDeviceRegistry: true, TotalMax: 2, BuyerMax: 2},
		{AccountID: base + 1, Limit: 3},
	})
	require.Equal(t, service.StatusDeviceRoom{Known: true, Room: true, LeasesKnown: true, Leases: 1, BuyerLeases: 1}, got[0])
	require.Equal(t, service.StatusDeviceRoom{Known: true, Room: true, LeasesKnown: true}, got[1])
	require.False(t, got[2].Known, "the registry account still reads (and fails on) its registry")
}

// A setup-token account listed in a fixed tier, then converted into a relay:
// re-running the admin configuration unlists it (a relay never stays in a
// fixed tier).
func TestMarketPlatformRelayConvertedFromFixedListing(t *testing.T) {
	ctx := context.Background()
	f := newMarketFixture(t)
	freePricingSettings(t, true, 0)
	owner := f.user(t)
	fixedTier := f.group(t, true)
	askTier := f.askTier(t, "0.3", "0.6", "0.05", false)
	acc := f.account(t, owner)
	f.configure(t, acc, fixedTier, askTier)
	_, err := f.list(acc, owner, fixedTier)
	require.NoError(t, err)

	_, err = integrationDB.ExecContext(ctx, `UPDATE accounts SET type = 'apikey',
		extra = jsonb_build_object('market_platform_relay', true) WHERE id = $1`, acc)
	require.NoError(t, err)
	_, err = f.listingService().AdminConfigure(ctx, 1, acc, marketGroupPlan(t, fixedTier))
	require.NoError(t, err)
	listing, err := f.market.GetListing(ctx, acc)
	require.NoError(t, err)
	require.Equal(t, service.MarketListingStatusUnlisted, listing.Status)
	require.Nil(t, listing.SelectedGroupID)
	require.NoError(t, f.listAsk(acc, owner, askTier, "0.4"))
}
