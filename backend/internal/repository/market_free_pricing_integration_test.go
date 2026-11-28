//go:build integration

package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

// ---- helpers ----

func askDec(s string) *decimal.Decimal {
	v := decimal.RequireFromString(s)
	return &v
}

func askInput(s string) service.MarketRateInput {
	return service.MarketRateInput{Set: true, Value: &s}
}

// askTier creates a free pricing tier through the repository (its own plan).
func (f *marketFixture) askTier(t *testing.T, min, max, step string, exclusive bool) int64 {
	t.Helper()
	plan := marketTestPlan()
	g := &service.Group{
		Name: "ask-" + uuid.NewString(), Platform: service.PlatformAnthropic, RateMultiplier: 1, Status: service.StatusActive,
		SubscriptionType: service.SubscriptionTypeStandard, IsExclusive: exclusive,
		MarketTier: true, MarketPlan: &plan, MarketPricing: service.MarketPricingAsk,
		MarketAskMin: askDec(min), MarketAskMax: askDec(max), MarketAskStep: askDec(step),
	}
	require.NoError(t, f.groups.Create(context.Background(), g))
	f.groupIDs = append(f.groupIDs, g.ID)
	return g.ID
}

// freePricingSettings sets the two free pricing settings for the test and
// restores the previous rows afterwards.
func freePricingSettings(t *testing.T, enabled bool, intervalMinutes int) func(bool, int) {
	t.Helper()
	ctx := context.Background()
	keys := []string{service.SettingKeyMarketFreePricingEnabled, service.SettingKeyMarketAskChangeMinIntervalMinutes}
	previous := map[string]sql.NullString{}
	for _, key := range keys {
		var value sql.NullString
		if err := integrationDB.QueryRowContext(ctx, "SELECT value FROM settings WHERE key=$1", key).Scan(&value); err != nil {
			require.ErrorIs(t, err, sql.ErrNoRows)
		}
		previous[key] = value
	}
	t.Cleanup(func() {
		for key, value := range previous {
			if value.Valid {
				_, _ = integrationDB.ExecContext(context.Background(), "UPDATE settings SET value=$2 WHERE key=$1", key, value.String)
			} else {
				_, _ = integrationDB.ExecContext(context.Background(), "DELETE FROM settings WHERE key=$1", key)
			}
		}
	})
	set := func(on bool, minutes int) {
		for key, value := range map[string]string{keys[0]: fmt.Sprint(on), keys[1]: fmt.Sprint(minutes)} {
			_, err := integrationDB.ExecContext(ctx, `INSERT INTO settings (key, value, updated_at) VALUES ($1, $2, NOW())
				ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()`, key, value)
			require.NoError(t, err)
		}
	}
	set(enabled, intervalMinutes)
	return set
}

func (f *marketFixture) listingService() *service.MarketListingService {
	return service.NewMarketListingService(f.market, NewSettingRepository(integrationEntClient))
}

func (f *marketFixture) listAsk(accountID, owner, groupID int64, ask string) error {
	in := service.MarketRateInput{}
	if ask != "" {
		in = askInput(ask)
	}
	_, err := f.listingService().OwnerSetWithAsk(context.Background(), owner, accountID, groupID, true, in)
	return err
}

// requireAskReason checks the error reason and returns its metadata.
func requireAskReason(t *testing.T, err error, reason string) map[string]string {
	t.Helper()
	require.Error(t, err)
	app := infraerrors.FromError(err)
	require.Equal(t, reason, app.Reason, "%v", err)
	return app.Metadata
}

func requireConstraint(t *testing.T, err error, constraint string) {
	t.Helper()
	require.Error(t, err)
	var pqErr *pq.Error
	require.True(t, errors.As(err, &pqErr), "%v", err)
	require.Equal(t, constraint, pqErr.Constraint, "%v", err)
}

func listingAsk(t *testing.T, accountID int64) (string, sql.NullString, int64) {
	t.Helper()
	var (
		status  string
		ask     sql.NullString
		version int64
	)
	require.NoError(t, integrationDB.QueryRowContext(context.Background(),
		"SELECT status, ask_rate::text, version FROM account_market_listings WHERE account_id = $1", accountID).Scan(&status, &ask, &version))
	return status, ask, version
}

// ---- schema: CHECKs and triggers of migration 139 ----

func TestMarketFreePricingGroupSchema(t *testing.T) {
	ctx := context.Background()
	f := newMarketFixture(t)
	ask := f.askTier(t, "0.3", "0.6", "0.05", false)
	fixedTier := f.group(t, true)

	var pricing string
	var minV, maxV, stepV sql.NullString
	require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT market_pricing, market_ask_min::text, market_ask_max::text, market_ask_step::text
		FROM groups WHERE id = $1`, ask).Scan(&pricing, &minV, &maxV, &stepV))
	require.Equal(t, "ask", pricing)
	require.Equal(t, []string{"0.3000", "0.6000", "0.0500"}, []string{minV.String, maxV.String, stepV.String})
	got, err := f.groups.GetByIDLite(ctx, ask)
	require.NoError(t, err)
	require.True(t, got.IsMarketAsk())
	require.Equal(t, "0.05", got.MarketAskStep.String())
	plain, err := f.groups.GetByIDLite(ctx, fixedTier)
	require.NoError(t, err)
	require.Equal(t, service.MarketPricingFixed, plain.MarketPricing, "existing groups default to fixed")
	require.Nil(t, plain.MarketAskMin)

	// CHECK on insert: every incomplete / invalid ask configuration.
	plan := marketTestPlan()
	for name, g := range map[string]*service.Group{
		"no tier":   {MarketTier: false, MarketPlan: nil, MarketAskMin: askDec("0.3"), MarketAskMax: askDec("0.6"), MarketAskStep: askDec("0.05")},
		"no plan":   {MarketTier: true, MarketAskMin: askDec("0.3"), MarketAskMax: askDec("0.6"), MarketAskStep: askDec("0.05")},
		"no step":   {MarketTier: true, MarketPlan: &plan, MarketAskMin: askDec("0.3"), MarketAskMax: askDec("0.6")},
		"min > max": {MarketTier: true, MarketPlan: &plan, MarketAskMin: askDec("0.7"), MarketAskMax: askDec("0.6"), MarketAskStep: askDec("0.05")},
		"zero step": {MarketTier: true, MarketPlan: &plan, MarketAskMin: askDec("0.3"), MarketAskMax: askDec("0.6"), MarketAskStep: askDec("0")},
		"zero min":  {MarketTier: true, MarketPlan: &plan, MarketAskMin: askDec("0"), MarketAskMax: askDec("0.6"), MarketAskStep: askDec("0.05")},
		"fixed+rng": {MarketPricing: service.MarketPricingFixed, MarketAskMin: askDec("0.3")},
	} {
		g.Name = "ask-bad-" + uuid.NewString()
		g.Platform, g.RateMultiplier, g.Status, g.SubscriptionType = service.PlatformAnthropic, 1, service.StatusActive, service.SubscriptionTypeStandard
		if g.MarketPricing == "" {
			g.MarketPricing = service.MarketPricingAsk
		}
		err := f.groups.Create(ctx, g)
		require.Error(t, err, name)
		if g.ID > 0 {
			f.groupIDs = append(f.groupIDs, g.ID)
		}
	}
	// An unknown pricing value fails the CHECK (triggers bypassed, so the
	// immutability trigger does not answer first).
	{
		tx, err := integrationDB.BeginTx(ctx, nil)
		require.NoError(t, err)
		_, err = tx.ExecContext(ctx, "SET LOCAL session_replication_role = replica")
		require.NoError(t, err)
		_, err = tx.ExecContext(ctx, `UPDATE groups SET market_pricing = 'auction', market_ask_min = NULL, market_ask_max = NULL,
			market_ask_step = NULL WHERE id = $1`, fixedTier)
		requireConstraint(t, err, "groups_market_pricing_check")
		_ = tx.Rollback()
	}
	// NaN at the SQL level.
	for name, stmt := range map[string]string{
		"nan min":  `UPDATE groups SET market_ask_min = 'NaN' WHERE id = $1`,
		"nan step": `UPDATE groups SET market_ask_step = 'NaN' WHERE id = $1`,
		"nan max":  `UPDATE groups SET market_ask_max = 'NaN' WHERE id = $1`,
	} {
		_, err := integrationDB.ExecContext(ctx, stmt, ask)
		requireConstraint(t, err, "groups_market_pricing_check")
		_ = name
	}

	// Trigger: market_pricing immutable (both directions), no demotion, no
	// model routing (the Claude environment marker is not routing).
	_, err = integrationDB.ExecContext(ctx, `UPDATE groups SET market_pricing = 'fixed', market_ask_min = NULL,
		market_ask_max = NULL, market_ask_step = NULL WHERE id = $1`, ask)
	requireConstraint(t, err, "market_pricing_immutable")
	_, err = integrationDB.ExecContext(ctx, `UPDATE groups SET market_pricing = 'ask', market_ask_min = 0.3,
		market_ask_max = 0.6, market_ask_step = 0.05 WHERE id = $1`, fixedTier)
	requireConstraint(t, err, "market_pricing_immutable")
	_, err = integrationDB.ExecContext(ctx, `UPDATE groups SET market_tier = FALSE WHERE id = $1`, ask)
	requireConstraint(t, err, "market_pricing_immutable")
	_, err = integrationDB.ExecContext(ctx, `UPDATE groups SET model_routing = '{"claude-*":[1]}'::jsonb WHERE id = $1`, ask)
	requireConstraint(t, err, "market_ask_routing")
	_, err = integrationDB.ExecContext(ctx, `UPDATE groups SET model_routing = '{"__saiai_claude_environment_rewrite_v1__":[1]}'::jsonb WHERE id = $1`, ask)
	require.NoError(t, err, "the environment marker is not model routing")
	_, err = integrationDB.ExecContext(ctx, `UPDATE groups SET model_routing = '{"claude-*":[1]}'::jsonb WHERE id = $1`, fixedTier)
	require.NoError(t, err, "fixed tiers keep their routing rules")

	// Repository mapping: demotion, routing and range errors reach the API.
	stored, err := f.groups.GetByIDLite(ctx, ask)
	require.NoError(t, err)
	demote := *stored
	demote.MarketTier = false
	requireAskReason(t, f.groups.Update(ctx, &demote), "MARKET_PRICING_IMMUTABLE")
	routed := *stored
	routed.ModelRouting = map[string][]int64{"claude-*": {1}}
	requireAskReason(t, f.groups.Update(ctx, &routed), "MARKET_ASK_ROUTING_FORBIDDEN")
	narrow := *stored
	narrow.MarketAskMax, narrow.MarketAskMaxWrite = askDec("0.1"), true
	requireAskReason(t, f.groups.Update(ctx, &narrow), "MARKET_ASK_RANGE_INVALID")
}

func TestMarketFreePricingListingKeyAdmissionChecks(t *testing.T) {
	ctx := context.Background()
	f := newMarketFixture(t)
	owner := f.user(t)
	acc := f.account(t, owner)
	ask := f.askTier(t, "0.3", "0.6", "0.05", false)
	fixed := f.group(t, true)
	f.configure(t, acc, ask)

	for _, v := range []string{"0", "-1", "'NaN'"} {
		_, err := integrationDB.ExecContext(ctx, "UPDATE account_market_listings SET ask_rate = "+v+" WHERE account_id = $1", acc)
		requireConstraint(t, err, "account_market_listings_ask_rate_check")
	}
	// The events table carries the same CHECK (a NaN row is refused).
	_, err := integrationDB.ExecContext(ctx, `INSERT INTO account_market_listing_events (account_id, version, action, actor_role,
		owner_user_id, status, allowed_group_ids, reserved_concurrency, reserved_devices, reserved_admissions, cap_5h_pct, cap_7d_pct,
		sample_max_age_minutes, ask_rate) VALUES ($1, 999, 'owner_set_ask', 'owner', $2, 'listed', '{}', 0, 0, 0, 70, 60, 30, 'NaN')`, acc, owner)
	requireConstraint(t, err, "account_market_listing_events_ask_rate_check")

	keys := newAPIKeyRepositoryWithSQL(integrationEntClient, integrationDB)
	key := marketAuthKey(t, keys, owner, fixed)
	for _, v := range []string{"0", "-0.1", "'NaN'"} {
		_, err := integrationDB.ExecContext(ctx, "UPDATE api_keys SET market_max_rate = "+v+" WHERE id = $1", key.ID)
		requireConstraint(t, err, "api_keys_market_max_rate_check")
	}

	insert := func(group int64, mode string, askV, capV any) error {
		_, err := integrationDB.ExecContext(ctx, `INSERT INTO market_admissions (attempt_id, request_ref, account_id, group_id,
			owner_user_id, owner_event_id, listing_version, buyer_user_id, api_key_id, pricing_mode, ask_rate, cap_rate)
			VALUES ($1, 'ref', $2, $3, $4, 1, 1, $4, $5, $6, $7, $8)`, uuid.NewString(), acc, group, owner, key.ID, mode, askV, capV)
		return err
	}
	// Old binaries insert without the new columns: fine in a fixed tier,
	// refused in an ask tier (M4).
	oldStyle := func(group int64) error {
		_, err := integrationDB.ExecContext(ctx, `INSERT INTO market_admissions (attempt_id, request_ref, account_id, group_id,
			owner_user_id, owner_event_id, listing_version, buyer_user_id, api_key_id)
			VALUES ($1, 'ref', $2, $3, $4, 1, 1, $4, $5)`, uuid.NewString(), acc, group, owner, key.ID)
		return err
	}
	require.NoError(t, oldStyle(fixed), "a fixed-tier admission of the previous binary passes")
	requireConstraint(t, oldStyle(ask), "market_admissions_ask_quote")
	requireConstraint(t, insert(ask, "fixed", nil, nil), "market_admissions_ask_quote")
	requireConstraint(t, insert(ask, "ask", nil, "0.5"), "market_admissions_ask_quote")
	requireConstraint(t, insert(ask, "ask", "0.5", "0.4"), "market_admissions_pricing_check")
	requireConstraint(t, insert(ask, "ask", "NaN", "0.5"), "market_admissions_pricing_check")
	requireConstraint(t, insert(fixed, "fixed", "0.3", "0.4"), "market_admissions_pricing_check")
	requireConstraint(t, insert(fixed, "ask", "0.3", "0.4"), "market_admissions_ask_quote")
	requireConstraint(t, insert(fixed, "bid", nil, nil), "market_admissions_pricing_check")
	require.NoError(t, insert(ask, "ask", "0.35", "0.35"), "ask == cap is a valid quote")

	// The repository insert carries the quote and reads it back.
	a, err := insertMarketAdmissionTx(ctx, integrationDB, &service.MarketAdmission{AttemptID: uuid.NewString(), RequestRef: "ref",
		AccountID: acc, GroupID: ask, OwnerUserID: owner, OwnerEventID: 1, ListingVersion: 1, BuyerUserID: owner, APIKeyID: key.ID,
		PricingMode: service.MarketPricingAsk, AskRate: askDec("0.4"), CapRate: askDec("0.5")})
	require.NoError(t, err)
	require.Equal(t, "ask", a.PricingMode)
	require.Equal(t, "0.4", a.AskRate.String())
	back, err := f.market.GetMarketAdmissionByAttempt(ctx, a.AttemptID)
	require.NoError(t, err)
	require.Equal(t, "0.5", back.CapRate.String())
	_, err = insertMarketAdmissionTx(ctx, integrationDB, &service.MarketAdmission{AttemptID: uuid.NewString(), RequestRef: "ref",
		AccountID: acc, GroupID: ask, OwnerUserID: owner, OwnerEventID: 1, ListingVersion: 1, BuyerUserID: owner, APIKeyID: key.ID})
	requireConstraint(t, err, "market_admissions_ask_quote")

	var def string
	require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT pg_get_constraintdef(oid) || ' validated=' || convalidated
		FROM pg_constraint WHERE conname = 'usage_logs_market_pricing_mode_check'`).Scan(&def))
	require.Contains(t, def, "'fixed'")
	require.Contains(t, def, "'ask'")
	require.Contains(t, def, "validated=false", "NOT VALID: the large table is not scanned")
	var triggerEnabled string
	require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT tgenabled FROM pg_trigger
		WHERE tgname = 'market_admissions_pricing_guard' AND tgrelid = 'market_admissions'::regclass`).Scan(&triggerEnabled))
	require.Equal(t, "O", triggerEnabled, "the M4 trigger exists and is enabled")
}

func TestMarketAskTierRefusesAdminMembers(t *testing.T) {
	ctx := context.Background()
	f := newMarketFixture(t)
	owner := f.user(t)
	acc := f.account(t, owner)
	platform := f.account(t, 0)
	ask := f.askTier(t, "0.3", "0.6", "0.05", false)
	fixed := f.group(t, true)

	_, err := integrationDB.ExecContext(ctx, "INSERT INTO account_groups (account_id, group_id, priority, created_at) VALUES ($1, $2, 1, NOW())", platform, ask)
	requireConstraint(t, err, "market_ask_admin_member")
	requireAskReason(t, f.accounts.AddToGroup(ctx, platform, ask, 1), "MARKET_ASK_ADMIN_MEMBER_FORBIDDEN")
	requireAskReason(t, f.accounts.BindGroups(ctx, platform, []int64{fixed, ask}), "MARKET_ASK_ADMIN_MEMBER_FORBIDDEN")
	require.Empty(t, marketMemberships(t, platform), "the bulk bind rolled back")
	requireAskReason(t, f.groups.BindAccountsToGroup(ctx, ask, []int64{platform}), "MARKET_ASK_ADMIN_MEMBER_FORBIDDEN")

	// A market row is fine; changing its source to admin is refused.
	_, err = integrationDB.ExecContext(ctx, "INSERT INTO account_groups (account_id, group_id, priority, created_at, source) VALUES ($1, $2, 50, NOW(), 'market')", acc, ask)
	require.NoError(t, err)
	_, err = integrationDB.ExecContext(ctx, "UPDATE account_groups SET source = 'admin' WHERE account_id = $1 AND group_id = $2", acc, ask)
	requireConstraint(t, err, "market_ask_admin_member")
	_, err = integrationDB.ExecContext(ctx, "UPDATE account_groups SET priority = 7 WHERE account_id = $1 AND group_id = $2", acc, ask)
	require.NoError(t, err, "a priority update reads nothing")
	// Fixed tiers keep admin members.
	require.NoError(t, f.accounts.AddToGroup(ctx, platform, fixed, 1))
}

// R9: the ask check runs before the early return for non-negative values;
// fixed tiers keep the 136 rules; deletes stay allowed.
func TestMarketAskTierRefusesRateOverrides(t *testing.T) {
	ctx := context.Background()
	f := newMarketFixture(t)
	buyer := f.user(t)
	ask := f.askTier(t, "0.3", "0.6", "0.05", false)
	fixed := f.group(t, true)
	insert := func(group int64, rate string) error {
		_, err := integrationDB.ExecContext(ctx, `INSERT INTO user_group_rate_multipliers (user_id, group_id, rate_multiplier, created_at, updated_at)
			VALUES ($1, $2, `+rate+`, NOW(), NOW()) ON CONFLICT (user_id, group_id) DO UPDATE SET rate_multiplier = EXCLUDED.rate_multiplier`, buyer, group)
		return err
	}
	for _, rate := range []string{"0", "1.5", "0.0001"} {
		requireConstraint(t, insert(ask, rate), "market_ask_rate_override")
	}
	require.NoError(t, insert(fixed, "0"), "zero override on a fixed tier stays allowed (136)")
	requireConstraint(t, insert(fixed, "-1"), "market_tier_rate_override")

	rates := NewUserGroupRateRepository(integrationDB)
	requireAskReason(t, rates.SyncGroupRateMultipliers(ctx, ask, []service.GroupRateMultiplierInput{{UserID: buyer, RateMultiplier: 0}}),
		"MARKET_ASK_OVERRIDE_FORBIDDEN")
	zero := 0.0
	requireAskReason(t, rates.SyncUserGroupRates(ctx, buyer, map[int64]*float64{ask: &zero}), "MARKET_ASK_OVERRIDE_FORBIDDEN")

	// An override stored before (written with triggers bypassed) can be deleted.
	tx, err := integrationDB.BeginTx(ctx, nil)
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, "SET LOCAL session_replication_role = replica")
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, `INSERT INTO user_group_rate_multipliers (user_id, group_id, rate_multiplier, created_at, updated_at)
		VALUES ($1, $2, 1, NOW(), NOW())`, buyer, ask)
	require.NoError(t, err)
	require.NoError(t, tx.Commit())
	require.NoError(t, rates.SyncUserGroupRates(ctx, buyer, map[int64]*float64{ask: nil}), "deleting an override is allowed")
	var n int
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT count(*) FROM user_group_rate_multipliers WHERE group_id = $1", ask).Scan(&n))
	require.Zero(t, n)
}

// ---- owner listing and ask changes ----

func TestMarketOwnerAskLifecycle(t *testing.T) {
	ctx := context.Background()
	f := newMarketFixture(t)
	setFree := freePricingSettings(t, false, 60)
	owner := f.user(t)
	acc := f.account(t, owner)
	ask := f.askTier(t, "0.3", "0.6", "0.07", false) // grid 0.30 0.37 0.44 0.51 0.58; max 0.6 off grid
	fixed := f.group(t, true)
	f.configure(t, acc, ask, fixed)

	requireAskReason(t, f.listAsk(acc, owner, ask, "0.3"), "MARKET_FREE_PRICING_DISABLED")
	setFree(true, 60)
	meta := requireAskReason(t, f.listAsk(acc, owner, ask, ""), "MARKET_ASK_INVALID")
	require.Equal(t, map[string]string{"min": "0.3", "max": "0.6", "step": "0.07"}, meta)
	for _, bad := range []string{"0.31", "0.6", "0.29", "0.65", "0.30001", "abc", " 0.3"} {
		requireAskReason(t, f.listAsk(acc, owner, ask, bad), "MARKET_ASK_INVALID")
	}
	// An ask for a fixed tier is refused.
	requireAskReason(t, f.listAsk(acc, owner, fixed, "0.3"), "MARKET_ASK_INVALID")
	require.Equal(t, service.MarketListingStatusUnlisted, marketListingState(t, f, acc).Status)

	require.NoError(t, f.listAsk(acc, owner, ask, "0.58"), "the last grid point below max")
	status, askV, version := listingAsk(t, acc)
	require.Equal(t, "listed", status)
	require.Equal(t, "0.5800", askV.String)
	require.Equal(t, map[int64]string{ask: service.AccountGroupSourceMarket}, marketMemberships(t, acc))

	// Same tier, same ask (or no ask): idempotent before any limit.
	require.NoError(t, f.listAsk(acc, owner, ask, "0.58"))
	require.NoError(t, f.listAsk(acc, owner, 0, ""))
	_, _, again := listingAsk(t, acc)
	require.Equal(t, version, again)

	// A different ask inside the interval (measured from the listing that
	// set the current ask): 429 with next_ask_change_at.
	meta = requireAskReason(t, f.listAsk(acc, owner, ask, "0.44"), "MARKET_ASK_CHANGE_TOO_SOON")
	require.NotEmpty(t, meta["next_ask_change_at"])
	_, err := time.Parse(time.RFC3339, meta["next_ask_change_at"])
	require.NoError(t, err)
	require.NotEmpty(t, meta["retry_after_seconds"])
	view, err := f.listingService().OwnerGet(ctx, owner, acc)
	require.NoError(t, err)
	require.NotNil(t, view.NextAskChangeAt)
	require.Equal(t, "0.58", *view.AskRate)
	require.True(t, view.FreePricingEnabled)

	// Interval 0: the ask change goes through without touching the cooldown.
	f.setCooldownHours(t, 24)
	setFree(true, 0)
	requireAskReason(t, f.listAsk(acc, owner, ask, "0.45"), "MARKET_ASK_INVALID")
	require.NoError(t, f.listAsk(acc, owner, ask, "0.44"))
	status, askV, after := listingAsk(t, acc)
	require.Equal(t, "listed", status)
	require.Equal(t, "0.4400", askV.String)
	require.Equal(t, version+1, after)
	actions := marketEventActions(t, acc)
	require.Equal(t, service.MarketListingActionOwnerSetAsk, actions[len(actions)-1])
	var eventAsk sql.NullString
	require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT ask_rate::text FROM account_market_listing_events
		WHERE account_id = $1 ORDER BY version DESC LIMIT 1`, acc).Scan(&eventAsk))
	require.Equal(t, "0.4400", eventAsk.String)
	require.Equal(t, map[int64]string{ask: service.AccountGroupSourceMarket}, marketMemberships(t, acc), "membership untouched")
	// The ask change did not count as a switch: the cooldown still runs from
	// the owner_list (so switching to the fixed tier is refused), and the
	// interval of a new change now runs from the owner_set_ask.
	requireAskReason(t, f.listAsk(acc, owner, fixed, ""), "MARKET_SWITCH_COOLDOWN")
	setFree(true, 60)
	requireAskReason(t, f.listAsk(acc, owner, ask, "0.51"), "MARKET_ASK_CHANGE_TOO_SOON")

	// Free pricing off: no ask change, but taking the account back is
	// allowed at once (no cooldown).
	setFree(false, 0)
	requireAskReason(t, f.listAsk(acc, owner, ask, "0.51"), "MARKET_FREE_PRICING_DISABLED")
	view, err = f.listingService().OwnerGet(ctx, owner, acc)
	require.NoError(t, err)
	require.True(t, view.CanUnlist, "take-back from an ask tier while free pricing is off")
	require.False(t, view.FreePricingEnabled)
	_, err = f.listingService().OwnerSet(ctx, owner, acc, 0, false)
	require.NoError(t, err, "unlisting from an ask tier ignores the cooldown while free pricing is off")
	status, askV, _ = listingAsk(t, acc)
	require.Equal(t, "unlisted", status)
	require.False(t, askV.Valid, "the ask is cleared with the listing")
	require.Empty(t, marketMemberships(t, acc))
}

// R5: a range update unlists exactly the listings whose ask leaves the new
// range or grid; the others keep their version and membership.
func TestMarketAskRangeUpdateUnlistsOnlyOffGrid(t *testing.T) {
	ctx := context.Background()
	f := newMarketFixture(t)
	freePricingSettings(t, true, 0)
	ask := f.askTier(t, "0.3", "0.6", "0.05", false)
	var accs []int64
	for _, price := range []string{"0.3", "0.45", "0.6", "0.5"} {
		owner := f.user(t)
		acc := f.account(t, owner)
		f.configure(t, acc, ask)
		require.NoError(t, f.listAsk(acc, owner, ask, price))
		accs = append(accs, acc)
	}
	versions := map[int64]int64{}
	for _, acc := range accs {
		_, _, v := listingAsk(t, acc)
		versions[acc] = v
	}
	var outboxBefore int
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT count(*) FROM scheduler_outbox WHERE account_id = ANY($1)", pq.Array(accs)).Scan(&outboxBefore))

	update := func(mutate func(g *service.Group)) {
		t.Helper()
		g, err := f.groups.GetByIDLite(ctx, ask)
		require.NoError(t, err)
		mutate(g)
		require.NoError(t, f.groups.Update(ctx, g))
	}
	// Step 0.1 from 0.3: grid 0.3 0.4 0.5 0.6 → 0.45 leaves.
	update(func(g *service.Group) { g.MarketAskStep, g.MarketAskStepWrite = askDec("0.1"), true })
	expect := func(acc int64, listed bool) {
		t.Helper()
		status, askV, v := listingAsk(t, acc)
		if listed {
			require.Equal(t, "listed", status, "account %d", acc)
			require.Equal(t, versions[acc], v, "an allowed listing is not touched")
			require.Equal(t, map[int64]string{ask: service.AccountGroupSourceMarket}, marketMemberships(t, acc))
			return
		}
		require.Equal(t, "unlisted", status, "account %d", acc)
		require.False(t, askV.Valid)
		require.Equal(t, versions[acc]+1, v)
		require.Empty(t, marketMemberships(t, acc))
		actions := marketEventActions(t, acc)
		require.Equal(t, service.MarketListingActionGroupAskRangeChanged, actions[len(actions)-1])
		versions[acc] = v
	}
	expect(accs[0], true)
	expect(accs[1], false)
	expect(accs[2], true)
	expect(accs[3], true)
	var outboxAfter int
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT count(*) FROM scheduler_outbox WHERE account_id = ANY($1)", pq.Array(accs)).Scan(&outboxAfter))
	require.Equal(t, outboxBefore+2, outboxAfter, "one membership + one account event for the unlisted account")

	// Max 0.55: 0.6 leaves (0.5 stays even though the width is not a
	// multiple of the step).
	update(func(g *service.Group) { g.MarketAskMax, g.MarketAskMaxWrite = askDec("0.55"), true })
	expect(accs[0], true)
	expect(accs[2], false)
	expect(accs[3], true)
	// A stale save that carries no bound leaves the range alone.
	update(func(g *service.Group) {
		g.MarketAskMax = askDec("0.9")
		g.Description = "renamed"
	})
	got, err := f.groups.GetByIDLite(ctx, ask)
	require.NoError(t, err)
	require.Equal(t, "0.55", got.MarketAskMax.String())
	expect(accs[0], true)
	expect(accs[3], true)
}

// Lock order: the range update holds the group row (FOR UPDATE); an ask
// change takes the group FOR SHARE before reading the range and the
// listing, so it waits and is judged on the new range. Concurrent mixes of
// both never deadlock and never leave an off-grid listing.
func TestMarketAskLockOrderRangeUpdateVsAskChange(t *testing.T) {
	ctx := context.Background()
	f := newMarketFixture(t)
	freePricingSettings(t, true, 0)
	owner := f.user(t)
	acc := f.account(t, owner)
	ask := f.askTier(t, "0.3", "0.6", "0.05", false)
	f.configure(t, acc, ask)
	require.NoError(t, f.listAsk(acc, owner, ask, "0.3"))

	tx, err := integrationEntClient.Tx(ctx)
	require.NoError(t, err)
	txCtx := dbent.NewTxContext(ctx, tx)
	g, err := f.groups.GetByIDLite(ctx, ask)
	require.NoError(t, err)
	g.MarketAskStep, g.MarketAskStepWrite = askDec("0.1"), true
	txRepo := newGroupRepositoryWithSQL(tx.Client(), integrationDB)
	require.NoError(t, txRepo.Update(txCtx, g), "range update inside an open transaction (group row locked)")

	done := make(chan error, 1)
	go func() { done <- f.listAsk(acc, owner, ask, "0.45") }()
	select {
	case err := <-done:
		t.Fatalf("the ask change did not wait for the group lock: %v", err)
	case <-time.After(400 * time.Millisecond):
	}
	require.NoError(t, tx.Commit())
	select {
	case err := <-done:
		meta := requireAskReason(t, err, "MARKET_ASK_INVALID")
		require.Equal(t, "0.1", meta["step"], "judged on the committed new range")
	case <-time.After(10 * time.Second):
		t.Fatal("the ask change never finished")
	}

	// Mixed concurrent writers: no deadlock, no off-grid listing left.
	var wg sync.WaitGroup
	errs := make(chan error, 40)
	for i := 0; i < 10; i++ {
		wg.Add(2)
		step := []string{"0.05", "0.1"}[i%2]
		price := []string{"0.35", "0.4", "0.5", "0.55"}[i%4]
		go func() {
			defer wg.Done()
			g, err := f.groups.GetByIDLite(ctx, ask)
			if err != nil {
				errs <- err
				return
			}
			g.MarketAskStep, g.MarketAskStepWrite = askDec(step), true
			errs <- f.groups.Update(ctx, g)
		}()
		go func() {
			defer wg.Done()
			err := f.listAsk(acc, owner, ask, price)
			if r := infraerrors.Reason(err); r == "MARKET_ASK_INVALID" || r == "MARKET_GROUP_NOT_ALLOWED" {
				err = nil
			}
			if err != nil && infraerrors.Reason(err) == "MARKET_SWITCH_COOLDOWN" {
				err = nil
			}
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			require.False(t, strings.Contains(err.Error(), "deadlock"), "%v", err)
			require.NoError(t, err)
		}
	}
	var offGrid int
	require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT count(*) FROM account_market_listings l JOIN groups g ON g.id = l.selected_group_id
		WHERE l.status = 'listed' AND g.id = $1 AND (l.ask_rate IS NULL OR l.ask_rate < g.market_ask_min OR l.ask_rate > g.market_ask_max
		   OR mod(l.ask_rate - g.market_ask_min, g.market_ask_step) <> 0)`, ask).Scan(&offGrid))
	require.Zero(t, offGrid)
}

// ---- keys: auth projection, batch move ----

func TestAuthProjectionLoadsMarketCapAndPricing(t *testing.T) {
	ctx := context.Background()
	f := newMarketFixture(t)
	buyer := f.user(t)
	ask := f.askTier(t, "0.3", "0.6", "0.05", false)
	repo := newAPIKeyRepositoryWithSQL(integrationEntClient, integrationDB)
	gid := ask
	key := &service.APIKey{UserID: buyer, Key: "market-cap-" + uuid.NewString(), Name: "cap", GroupID: &gid, Status: service.StatusActive,
		MarketMaxRate: askDec("0.45")}
	require.NoError(t, repo.Create(ctx, key))
	t.Cleanup(func() {
		_, _ = integrationDB.ExecContext(context.Background(), "DELETE FROM api_keys WHERE id = $1", key.ID)
	})

	got, err := repo.GetByKeyForAuth(ctx, key.Key)
	require.NoError(t, err)
	require.NotNil(t, got.MarketMaxRate, "the auth projection selects market_max_rate (#237)")
	require.Equal(t, "0.45", got.MarketMaxRate.String())
	require.Equal(t, service.MarketPricingAsk, got.Group.MarketPricing)
	require.Equal(t, "0.3", got.Group.MarketAskMin.String())
	require.Equal(t, "0.05", got.Group.MarketAskStep.String())
	full, err := f.groups.GetByIDLite(ctx, ask)
	require.NoError(t, err)
	require.Equal(t, authOnlyGroupFields(full), authOnlyGroupFields(got.Group))
	byID, err := repo.GetByID(ctx, key.ID)
	require.NoError(t, err)
	require.Equal(t, "0.45", byID.MarketMaxRate.String())

	// Through the auth service and the real Redis cache (both directions).
	cfg := &config.Config{APIKeyAuth: config.APIKeyAuthCacheConfig{L2TTLSeconds: 60, NegativeTTLSeconds: 30}}
	svc := service.NewAPIKeyService(repo, nil, nil, nil, nil, NewAPIKeyCache(testRedis(t)), cfg)
	first, err := svc.GetByKey(ctx, key.Key)
	require.NoError(t, err)
	require.Equal(t, "0.45", first.MarketMaxRate.String())
	second, err := service.NewAPIKeyService(repo, nil, nil, nil, nil, NewAPIKeyCache(testRedis(t)), cfg).GetByKey(ctx, key.Key)
	require.NoError(t, err)
	require.Equal(t, "0.45", second.MarketMaxRate.String())
	require.Equal(t, "0.6", second.Group.MarketAskMax.String())

	// Update clears and sets through the version-guarded save.
	byID.MarketMaxRate = nil
	require.NoError(t, repo.Update(ctx, byID))
	cleared, err := repo.GetByID(ctx, key.ID)
	require.NoError(t, err)
	require.Nil(t, cleared.MarketMaxRate)
}

// M3: ReplaceUserGroup locks the moved keys, checks cap and smart switching
// for exactly that set, moves it and bumps every moved key's version; one
// invalid key rolls the whole replacement back.
func TestReplaceUserGroupIntoAskTier(t *testing.T) {
	ctx := context.Background()
	f := newMarketFixture(t)
	user := f.user(t)
	other := f.user(t)
	oldGroup := mustCreateGroup(t, integrationEntClient, &service.Group{Name: "old-" + uuid.NewString(), IsExclusive: true, RateMultiplier: 1})
	f.groupIDs = append(f.groupIDs, oldGroup.ID)
	ask := f.askTier(t, "0.3", "0.6", "0.05", true)
	keys := newAPIKeyRepositoryWithSQL(integrationEntClient, integrationDB)
	mk := func(owner int64, cap *decimal.Decimal, policy *domain.KeySmartSwitchPolicy) *service.APIKey {
		gid := oldGroup.ID
		k := &service.APIKey{UserID: owner, Key: "replace-" + uuid.NewString(), Name: "k", GroupID: &gid, Status: service.StatusActive,
			MarketMaxRate: cap, SmartSwitch: policy}
		require.NoError(t, keys.Create(ctx, k))
		t.Cleanup(func() {
			_, _ = integrationDB.ExecContext(context.Background(), "DELETE FROM api_keys WHERE id = $1", k.ID)
		})
		return k
	}
	good := mk(user, askDec("0.4"), nil)
	noCap := mk(user, nil, nil)
	foreign := mk(other, nil, nil)
	t.Cleanup(func() {
		_, _ = integrationDB.ExecContext(context.Background(), "DELETE FROM user_allowed_groups WHERE user_id = ANY($1)", pq.Array([]int64{user, other}))
	})
	admin := service.NewAdminService(NewUserRepository(integrationEntClient, integrationDB), f.groups, nil, nil, keys, nil, nil, nil, nil, nil,
		nil, integrationEntClient, nil, nil, nil, nil, nil, nil, nil)

	groupOf := func(k *service.APIKey) (int64, int64) {
		var g, v int64
		require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT group_id, smart_switch_version FROM api_keys WHERE id = $1", k.ID).Scan(&g, &v))
		return g, v
	}
	_, err := admin.ReplaceUserGroup(ctx, user, oldGroup.ID, ask)
	requireAskReason(t, err, "MARKET_CAP_REQUIRED")
	for _, k := range []*service.APIKey{good, noCap} {
		g, v := groupOf(k)
		require.Equal(t, oldGroup.ID, g, "rolled back as a whole")
		require.Zero(t, v)
	}

	// Below the minimum.
	_, err = integrationDB.ExecContext(ctx, "UPDATE api_keys SET market_max_rate = 0.2 WHERE id = $1", noCap.ID)
	require.NoError(t, err)
	meta := requireAskReason(t, func() error { _, err := admin.ReplaceUserGroup(ctx, user, oldGroup.ID, ask); return err }(), "MARKET_CAP_BELOW_MIN")
	require.Equal(t, "0.3", meta["min"])
	// A smart switching policy (disabled but naming groups) blocks the move.
	_, err = integrationDB.ExecContext(ctx, `UPDATE api_keys SET market_max_rate = 0.3,
		smart_switch = '{"enabled":false,"group_ids":[1]}'::jsonb WHERE id = $1`, noCap.ID)
	require.NoError(t, err)
	_, err = admin.ReplaceUserGroup(ctx, user, oldGroup.ID, ask)
	requireAskReason(t, err, "MARKET_ASK_SMART_SWITCH_FORBIDDEN")
	// A disabled empty policy does not.
	_, err = integrationDB.ExecContext(ctx, `UPDATE api_keys SET smart_switch = '{"enabled":false,"group_ids":[]}'::jsonb WHERE id = $1`, noCap.ID)
	require.NoError(t, err)
	res, err := admin.ReplaceUserGroup(ctx, user, oldGroup.ID, ask)
	require.NoError(t, err)
	require.Equal(t, int64(2), res.MigratedKeys)
	for _, k := range []*service.APIKey{good, noCap} {
		g, v := groupOf(k)
		require.Equal(t, ask, g)
		require.Equal(t, int64(1), v, "smart switch version bumped per moved key")
	}
	g, v := groupOf(foreign)
	require.Equal(t, oldGroup.ID, g, "only the user's keys move")
	require.Zero(t, v)

	// A save from a form loaded before the move conflicts instead of
	// writing the old group back.
	stale := *good
	stale.GroupID = &oldGroup.ID
	require.ErrorIs(t, keys.Update(ctx, &stale), service.ErrSmartSwitchConflict)

	// The move is checked against the target as locked in its transaction:
	// a minimum raised while the replacement waited for the group row
	// applies (the service read the old one before).
	back := mustCreateGroup(t, integrationEntClient, &service.Group{Name: "back-" + uuid.NewString(), IsExclusive: true, RateMultiplier: 1})
	f.groupIDs = append(f.groupIDs, back.ID)
	_, err = admin.ReplaceUserGroup(ctx, user, ask, back.ID)
	require.NoError(t, err)
	tx, err := integrationDB.BeginTx(ctx, nil)
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, "UPDATE groups SET market_ask_min = 0.5 WHERE id = $1", ask)
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() {
		_, err := admin.ReplaceUserGroup(ctx, user, back.ID, ask)
		done <- err
	}()
	select {
	case err := <-done:
		_ = tx.Rollback()
		t.Fatalf("the replacement did not wait for the group row: %v", err)
	case <-time.After(400 * time.Millisecond):
	}
	require.NoError(t, tx.Commit())
	select {
	case err := <-done:
		meta := requireAskReason(t, err, "MARKET_CAP_BELOW_MIN")
		require.Equal(t, "0.5", meta["min"], "judged on the committed minimum")
	case <-time.After(10 * time.Second):
		t.Fatal("the replacement never finished")
	}
	g, _ = groupOf(good)
	require.Equal(t, back.ID, g, "nothing moved")
}

// Without group_id, ask tiers are not listable while free pricing is off:
// the plan's fixed tier is chosen (no MARKET_TIER_REQUIRED); with only an
// ask tier the refusal names free pricing.
func TestMarketImplicitTierSkipsAskWhileFreePricingOff(t *testing.T) {
	f := newMarketFixture(t)
	setFree := freePricingSettings(t, false, 0)
	owner := f.user(t)
	acc := f.account(t, owner)
	fixed := f.group(t, true)
	ask := f.askTier(t, "0.3", "0.6", "0.05", false)
	f.configure(t, acc, fixed, ask)
	require.NoError(t, f.listAsk(acc, owner, 0, ""))
	l := marketListingState(t, f, acc)
	require.Equal(t, fixed, *l.SelectedGroupID)
	setFree(true, 0)
	_, err := f.listingService().OwnerSet(context.Background(), owner, acc, 0, false)
	require.NoError(t, err)
	requireAskReason(t, f.listAsk(acc, owner, 0, ""), "MARKET_TIER_REQUIRED")

	owner2 := f.user(t)
	acc2 := f.account(t, owner2)
	only := f.askTier(t, "0.3", "0.6", "0.05", false)
	f.configure(t, acc2, only)
	setFree(false, 0)
	requireAskReason(t, f.listAsk(acc2, owner2, 0, ""), "MARKET_FREE_PRICING_DISABLED")
}

// BE1: the admission snapshot carries the group's pricing from the
// database, so the final admission can refuse ask tiers.
func TestMarketAdmissionStateReadsPricing(t *testing.T) {
	ctx := context.Background()
	f := newMarketFixture(t)
	owner := f.user(t)
	acc := f.account(t, owner)
	ask := f.askTier(t, "0.3", "0.6", "0.05", false)
	var seen string
	_, err := f.market.AdmitMarket(ctx, &service.MarketAdmission{AttemptID: uuid.NewString(), RequestRef: "ref", AccountID: acc,
		GroupID: ask, BuyerUserID: owner, APIKeyID: 1}, func(state *service.MarketAdmissionState, _ *service.MarketAdmission) error {
		seen = state.GroupMarketPricing
		return errors.New("stop")
	})
	require.EqualError(t, err, "stop")
	require.Equal(t, service.MarketPricingAsk, seen)
	verdict, err := f.market.AdmitMarketCandidate(ctx, &service.MarketAdmissionRequest{Class: service.MarketClassPlatform, AccountID: acc,
		GroupID: ask}, func(facts *service.MarketAuthoritativeFacts) string { return facts.GroupMarketPricing })
	require.NoError(t, err)
	require.Equal(t, service.MarketPricingAsk, verdict.Reason)
}
