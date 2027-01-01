//go:build integration

package repository

import (
	"context"
	"encoding/json"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

// statusTierByID picks the test's tiers out of the whole-site read (other
// tests' rows may exist in the shared database).
func statusTierByID(supply *service.StatusSupply, id int64) *service.StatusSupplyTier {
	for i := range supply.Tiers {
		if supply.Tiers[i].GroupID == id {
			return &supply.Tiers[i]
		}
	}
	return nil
}

func TestStatusSupplyReadsPublicAskTiersAndListings(t *testing.T) {
	ctx := context.Background()
	f := newMarketFixture(t)
	freePricingSettings(t, true, 0)
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := integrationDB.ExecContext(ctx, q, args...)
		require.NoError(t, err)
	}

	owner := f.user(t)
	listed := f.account(t, owner)
	delisted := f.account(t, owner)
	deletedAcc := f.account(t, owner)
	tier := f.askTier(t, "0.3", "0.6", "0.05", false)
	for _, acc := range []int64{listed, delisted, deletedAcc} {
		f.configure(t, acc, tier)
		require.NoError(t, f.listAsk(acc, owner, tier, "0.35"))
	}
	// Delisted: no longer counted. Soft-deleted account: the row stays,
	// the account facts are absent.
	exec("UPDATE account_market_listings SET status = 'unlisted' WHERE account_id = $1", delisted)
	exec("UPDATE accounts SET deleted_at = NOW() WHERE id = $1", deletedAcc)

	exclusive := f.askTier(t, "0.3", "0.6", "0.05", true)
	softDeleted := f.askTier(t, "0.3", "0.6", "0.05", false)
	exec("UPDATE groups SET deleted_at = NOW() WHERE id = $1", softDeleted)
	inactive := f.askTier(t, "0.3", "0.6", "0.05", false)
	exec("UPDATE groups SET status = 'inactive' WHERE id = $1", inactive)
	fixedTier := f.group(t, true)
	plain := f.group(t, false)
	// An unsupported platform cannot be a market tier (CHECK); an OpenAI
	// public ask tier is included, a hidden Antigravity ask tier is excluded
	// while its visibility switch is off, and a plain group is excluded.
	openaiTier := f.askTier(t, "0.3", "0.6", "0.05", false)
	_, err := integrationDB.ExecContext(ctx, "UPDATE groups SET platform = 'gemini' WHERE id = $1", openaiTier)
	requireConstraint(t, err, "groups_market_tier_check")
	_, err = integrationDB.ExecContext(ctx, "UPDATE groups SET platform = 'openai', market_plan = 'codex_plus' WHERE id = $1", openaiTier)
	require.NoError(t, err)
	agyTier := f.askTier(t, "0.3", "0.6", "0.05", false)
	_, err = integrationDB.ExecContext(ctx, "UPDATE groups SET platform = 'antigravity', market_plan = 'agy_pro' WHERE id = $1", agyTier)
	require.NoError(t, err)
	prevAgy := domain.CurrentAntigravitySwitches()
	t.Cleanup(func() { domain.SetAntigravitySwitches(prevAgy) })
	domain.SetAntigravitySwitches(domain.AntigravitySwitches{})
	openaiGroup := mustCreateGroup(t, integrationEntClient, &service.Group{Name: "status-openai", Platform: service.PlatformOpenAI, RateMultiplier: 1})
	f.groupIDs = append(f.groupIDs, openaiGroup.ID)
	// Ordering follows the Key form: sort_order, then id.
	exec("UPDATE groups SET sort_order = -1000 WHERE id = $1", inactive)

	repo := NewStatusSupplyReader(integrationDB)
	var supply *service.StatusSupply
	supply, err = repo.LoadStatusSupply(ctx, true)
	require.NoError(t, err)
	require.True(t, supply.MarketEnabled)
	require.True(t, supply.FreePricingEnabled)

	for _, excluded := range []int64{exclusive, softDeleted, fixedTier, plain, agyTier, openaiGroup.ID} {
		require.Nil(t, statusTierByID(supply, excluded), "group %d must not be a status tier", excluded)
	}
	gotOpenAI := statusTierByID(supply, openaiTier)
	require.NotNil(t, gotOpenAI, "an active OpenAI ask tier is included")
	require.Equal(t, service.PlatformOpenAI, gotOpenAI.Platform)

	domain.SetAntigravitySwitches(domain.AntigravitySwitches{PlatformEnabled: true, UserVisibleEnabled: true})
	supplyWithAgy, err := repo.LoadStatusSupply(ctx, false)
	require.NoError(t, err)
	gotAgy := statusTierByID(supplyWithAgy, agyTier)
	require.NotNil(t, gotAgy, "visible Antigravity ask tier is included")
	require.Equal(t, service.PlatformAntigravity, gotAgy.Platform)
	domain.SetAntigravitySwitches(domain.AntigravitySwitches{})
	in := statusTierByID(supply, inactive)
	require.NotNil(t, in, "an inactive tier is kept (shown closed)")
	require.False(t, in.Active)
	require.Empty(t, in.Listings)

	got := statusTierByID(supply, tier)
	require.NotNil(t, got)
	require.True(t, got.Active)
	require.NotNil(t, got.Plan)
	require.NotNil(t, got.AskRange)
	require.Equal(t, "0.05", got.AskRange.Step.String())
	require.Len(t, got.Listings, 2, "the delisted row is not read")
	byAccount := map[int64]service.StatusSupplyListing{}
	for _, l := range got.Listings {
		byAccount[l.AccountID] = l
	}
	l := byAccount[listed]
	require.NotNil(t, l.Account)
	require.Equal(t, listed, l.Account.ID)
	require.Equal(t, owner, l.ListingOwnerUserID)
	require.Equal(t, *got.Plan, *l.ListingPlan)
	require.Equal(t, "0.35", l.AskRate.String())
	require.True(t, l.MarketMember)
	require.Equal(t, service.StatusActive, l.OwnerUserStatus)
	require.NotNil(t, l.LatestOwnerEventOwner)
	require.Equal(t, owner, *l.LatestOwnerEventOwner)
	require.Equal(t, 5, l.Account.GetClaudeOAuthCarpoolDeviceLimit())
	require.Nil(t, byAccount[deletedAcc].Account, "a soft-deleted account has no facts")
	_, hasDelisted := byAccount[delisted]
	require.False(t, hasDelisted)

	// The inactive tier sorts first among the test's tiers.
	pos := map[int64]int{}
	for i, tt := range supply.Tiers {
		pos[tt.GroupID] = i
	}
	require.Less(t, pos[inactive], pos[tier])

	// Maintenance read: tiers only.
	bare, err := repo.LoadStatusSupply(ctx, false)
	require.NoError(t, err)
	bareTier := statusTierByID(bare, tier)
	require.NotNil(t, bareTier)
	require.Empty(t, bareTier.Listings)

	// The switches are read in the same snapshot.
	f.setMarketEnabled(t, false)
	off, err := repo.LoadStatusSupply(ctx, true)
	require.NoError(t, err)
	require.False(t, off.MarketEnabled)
	require.NoError(t, off.ListingsReadError)
	require.Empty(t, statusTierByID(off, tier).Listings, "market off: listings not read")
}

func TestStatusDeviceRoomReaderBudgetRules(t *testing.T) {
	ctx := context.Background()
	rdb := testRedis(t)
	cache := &identityCache{rdb: rdb}
	const base = int64(970_000_000)
	policy := func(gen string, admissions int) *service.CarpoolAdmissionPolicy {
		return &service.CarpoolAdmissionPolicy{Generation: gen, Admissions: admissions}
	}
	record := func(account int64, devices int) {
		for i := 0; i < devices; i++ {
			require.NoError(t, rdb.HSet(ctx, carpoolRecordedKey(account), carpoolDeviceField(string(rune('a'+i))), `{}`).Err())
		}
	}
	budget := func(account int64, b carpoolAdmissionBudget) {
		raw, err := json.Marshal(b)
		require.NoError(t, err)
		require.NoError(t, rdb.Set(ctx, carpoolAdmissionBudgetKey(account), raw, 0).Err())
	}

	record(base+2, 3)
	record(base+3, 1)
	budget(base+4, carpoolAdmissionBudget{Generation: "g2", Quota: 2, Used: 2})
	budget(base+5, carpoolAdmissionBudget{Generation: "g1", Quota: 2, Used: 2})
	budget(base+6, carpoolAdmissionBudget{Generation: "g3", Quota: 2, Used: 0})
	budget(base+7, carpoolAdmissionBudget{Generation: "g2", Quota: 1, Used: 1})
	require.NoError(t, rdb.Set(ctx, carpoolAdmissionBudgetKey(base+8), "{not json", 0).Err())
	require.NoError(t, rdb.Set(ctx, carpoolRecordedKey(base+9), "a string, not a hash", 0).Err())

	queries := []service.StatusDeviceRoomQuery{
		{AccountID: base + 1, Limit: 3},                           // empty registry: room
		{AccountID: base + 2, Limit: 3},                           // full
		{AccountID: base + 3, Limit: 3, Policy: policy("g2", 0)},  // Admissions 0: unlimited cycle, hard cap only
		{AccountID: base + 4, Limit: 3, Policy: policy("g2", 2)},  // same generation, used up
		{AccountID: base + 5, Limit: 3, Policy: policy("g2", 2)},  // older stored generation: fresh cycle
		{AccountID: base + 6, Limit: 3, Policy: policy("g2", 2)},  // newer stored generation: refused
		{AccountID: base + 7, Limit: 3, Policy: policy("g2", 3)},  // same generation, edited quota applies at once
		{AccountID: base + 8, Limit: 3, Policy: policy("g2", 2)},  // corrupt budget: unknown
		{AccountID: base + 9, Limit: 3},                           // wrong type: unknown
		{AccountID: base + 10, Limit: 3, Policy: policy("g2", 2)}, // no budget key yet: fresh cycle
		{AccountID: base + 11, Limit: 0},                          // no limit: full
	}
	got := cache.ReadStatusDeviceRoom(ctx, queries)
	want := []service.StatusDeviceRoom{
		{Known: true, Room: true, LeasesKnown: true},
		{Known: true, Room: false, LeasesKnown: true},
		{Known: true, Room: true, LeasesKnown: true},
		{Known: true, Room: false, LeasesKnown: true},
		{Known: true, Room: true, LeasesKnown: true},
		{Known: true, Room: false, LeasesKnown: true},
		{Known: true, Room: true, LeasesKnown: true},
		{Known: false, LeasesKnown: true},
		{Known: false, LeasesKnown: true},
		{Known: true, Room: true, LeasesKnown: true},
		{Known: true, Room: false, LeasesKnown: true},
	}
	require.Equal(t, want, got)

	// Nothing was written: no budget created, no overflow record.
	n, err := rdb.Exists(ctx, carpoolAdmissionBudgetKey(base+10), carpoolOverflowKey(base+2), carpoolRecordedKey(base+1)).Result()
	require.NoError(t, err)
	require.Zero(t, n)

	// A dead connection is unknown, never zero devices.
	deadClient := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", MaxRetries: -1, DialTimeout: 200 * time.Millisecond})
	t.Cleanup(func() { _ = deadClient.Close() })
	dead := &identityCache{rdb: deadClient}
	require.Equal(t, []service.StatusDeviceRoom{{}}, dead.ReadStatusDeviceRoom(ctx, queries[:1]))
}

func TestStatusDeviceRoomReaderRPMAndWindowCost(t *testing.T) {
	ctx := context.Background()
	rdb := testRedis(t)
	cache := &identityCache{rdb: rdb}
	const base = int64(971_000_000)
	now, err := rdb.Time(ctx).Result()
	require.NoError(t, err)
	minute := now.Unix() / 60
	rpmKey := func(id int64) string {
		return rpmKeyPrefix + strconv.FormatInt(id, 10) + ":" + strconv.FormatInt(minute, 10)
	}
	require.NoError(t, rdb.Set(ctx, rpmKey(base+1), "7", time.Minute).Err())
	require.NoError(t, rdb.Set(ctx, rpmKey(base+3), "not a number", time.Minute).Err())
	require.NoError(t, rdb.Set(ctx, windowCostKey(base+1), "12.5", time.Minute).Err())
	require.NoError(t, rdb.Set(ctx, windowCostKey(base+3), "garbage", time.Minute).Err())
	require.NoError(t, rdb.Set(ctx, rpmKey(base+5), "-1", time.Minute).Err())
	require.NoError(t, rdb.Set(ctx, windowCostKey(base+5), "-3.5", time.Minute).Err())
	require.NoError(t, rdb.Set(ctx, windowCostKey(base+6), "NaN", time.Minute).Err())

	queries := []service.StatusDeviceRoomQuery{
		{AccountID: base + 1, Limit: 3, RPMNeeded: true, WindowCostNeeded: true}, // both cached
		{AccountID: base + 2, Limit: 3, RPMNeeded: true, WindowCostNeeded: true}, // nothing stored: 0 RPM, cost miss
		{AccountID: base + 3, Limit: 3, RPMNeeded: true, WindowCostNeeded: true}, // corrupt values: unknown
		{AccountID: base + 4, Limit: 3},                                          // not asked
		{AccountID: base + 5, Limit: 3, RPMNeeded: true, WindowCostNeeded: true}, // negative values: unknown
		{AccountID: base + 6, Limit: 3, WindowCostNeeded: true},                  // NaN cost: unknown
	}
	got := cache.ReadStatusDeviceRoom(ctx, queries)
	require.Equal(t, service.StatusDeviceRoom{Known: true, Room: true, LeasesKnown: true, RPM: 7, RPMKnown: true, WindowCost: 12.5, WindowCostHit: true, WindowCostKnown: true}, got[0])
	require.Equal(t, service.StatusDeviceRoom{Known: true, Room: true, LeasesKnown: true, RPMKnown: true, WindowCostKnown: true}, got[1])
	require.Equal(t, service.StatusDeviceRoom{Known: true, Room: true, LeasesKnown: true}, got[2])
	require.Equal(t, service.StatusDeviceRoom{Known: true, Room: true, LeasesKnown: true}, got[3])
	require.Equal(t, service.StatusDeviceRoom{Known: true, Room: true, LeasesKnown: true}, got[4])
	require.Equal(t, service.StatusDeviceRoom{Known: true, Room: true, LeasesKnown: true}, got[5])

	// Read-only: no counter or cost key was created for the empty account.
	n, err := rdb.Exists(ctx, rpmKey(base+2), windowCostKey(base+2)).Result()
	require.NoError(t, err)
	require.Zero(t, n)
	ttl, err := rdb.TTL(ctx, rpmKey(base+1)).Result()
	require.NoError(t, err)
	require.LessOrEqual(t, ttl, time.Minute, "no TTL refresh")
}

// timeThenExpire expires the caller's context right after TIME returns.
type timeThenExpire struct {
	cancel    context.CancelFunc
	pipelines *atomic.Int32
}

func (h timeThenExpire) DialHook(next redis.DialHook) redis.DialHook { return next }
func (h timeThenExpire) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		err := next(ctx, cmd)
		if cmd.Name() == "time" {
			h.cancel()
		}
		return err
	}
}
func (h timeThenExpire) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []redis.Cmder) error {
		// Connection setup also pipelines (HELLO); count only the batches
		// started with the caller's already-expired context.
		if ctx.Err() != nil {
			h.pipelines.Add(1)
		}
		return next(ctx, cmds)
	}
}

func TestStatusDeviceRoomReaderStopsAfterTimeExpiresBudget(t *testing.T) {
	rdb := testRedis(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var pipelines atomic.Int32
	rdb.AddHook(timeThenExpire{cancel: cancel, pipelines: &pipelines})
	cache := &identityCache{rdb: rdb}
	got := cache.ReadStatusDeviceRoom(ctx, []service.StatusDeviceRoomQuery{{AccountID: 972_000_001, Limit: 3, RPMNeeded: true}})
	require.Equal(t, []service.StatusDeviceRoom{{}}, got, "no reads after the budget: unknown, never zero devices")
	require.Zero(t, pipelines.Load(), "the registry batch is not started after TIME used up the budget")
}

func TestStatusDeviceRoomReaderCountsLiveLeasesReadOnly(t *testing.T) {
	ctx := context.Background()
	rdb := testRedis(t)
	cache := &identityCache{rdb: rdb, statusSlotTTLSeconds: 600}
	const base = int64(973_000_000)
	now, err := rdb.Time(ctx).Result()
	require.NoError(t, err)
	at := func(age int64) float64 { return float64(now.Unix() - age) }
	add := func(key string, age int64, member string) {
		require.NoError(t, rdb.ZAdd(ctx, key, redis.Z{Score: at(age), Member: member}).Err())
	}
	// base+1: one live buyer lease (both sets), one owner lease (total only),
	// one lease exactly at the TTL (expired: the acquire script trims it).
	add(accountSlotKey(base+1), 5, "buyer-live")
	add(accountBuyerSlotKey(base+1), 5, "buyer-live")
	add(accountSlotKey(base+1), 30, "owner-live")
	add(accountSlotKey(base+1), 600, "expired")
	add(accountBuyerSlotKey(base+1), 600, "expired")
	// base+3: the buyer set is not a sorted set: unknown, never zero.
	require.NoError(t, rdb.Set(ctx, accountBuyerSlotKey(base+3), "x", 0).Err())

	got := cache.ReadStatusDeviceRoom(ctx, []service.StatusDeviceRoomQuery{
		{AccountID: base + 1, Limit: 3}, {AccountID: base + 2, Limit: 3}, {AccountID: base + 3, Limit: 3},
	})
	require.Equal(t, service.StatusDeviceRoom{Known: true, Room: true, Leases: 2, BuyerLeases: 1, LeasesKnown: true}, got[0])
	require.Equal(t, service.StatusDeviceRoom{Known: true, Room: true, LeasesKnown: true}, got[1], "no lease set: 0, known")
	require.False(t, got[2].LeasesKnown)

	// Nothing trimmed or created.
	n, err := rdb.ZCard(ctx, accountSlotKey(base+1)).Result()
	require.NoError(t, err)
	require.EqualValues(t, 3, n, "the expired member is still there")
	n, err = rdb.Exists(ctx, accountSlotKey(base+2), accountBuyerSlotKey(base+2)).Result()
	require.NoError(t, err)
	require.Zero(t, n)
}
