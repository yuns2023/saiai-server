//go:build integration

package repository

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

func TestOwnerChangePlanAndAdminLockIntegration(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	accRepo := newAccountRepositoryWithSQL(client, integrationDB, nil)
	market := newMarketListingRepository(client, integrationDB, nil)

	prevAgy := domain.CurrentAntigravitySwitches()
	t.Cleanup(func() { domain.SetAntigravitySwitches(prevAgy) })
	domain.SetAntigravitySwitches(domain.AntigravitySwitches{
		PlatformEnabled:    true,
		UserVisibleEnabled: true,
		SchedulingEnabled:  true,
		GatewayEnabled:     true,
	})

	// Ensure market_enabled = true during test and restore previous setting afterwards.
	var prevMarketEnabled sql.NullString
	err := integrationDB.QueryRowContext(ctx, "SELECT value FROM settings WHERE key = $1", service.SettingKeyMarketEnabled).Scan(&prevMarketEnabled)
	if err != nil {
		require.ErrorIs(t, err, sql.ErrNoRows)
	}
	_, err = integrationDB.ExecContext(ctx, `
		INSERT INTO settings (key, value, updated_at) VALUES ($1, 'true', NOW())
		ON CONFLICT (key) DO UPDATE SET value = 'true', updated_at = NOW()`,
		service.SettingKeyMarketEnabled)
	require.NoError(t, err)
	t.Cleanup(func() {
		if prevMarketEnabled.Valid {
			_, _ = integrationDB.ExecContext(context.Background(), "UPDATE settings SET value = $2 WHERE key = $1", service.SettingKeyMarketEnabled, prevMarketEnabled.String)
		} else {
			_, _ = integrationDB.ExecContext(context.Background(), "DELETE FROM settings WHERE key = $1", service.SettingKeyMarketEnabled)
		}
	})

	owner := mustCreateUser(t, client, &service.User{Email: "plan-owner-" + uuid.NewString() + "@example.invalid"})
	stranger := mustCreateUser(t, client, &service.User{Email: "plan-stranger-" + uuid.NewString() + "@example.invalid"})

	// Create market tier groups for Antigravity (agy_pro, agy_ultra) and Anthropic (pro, max).
	var agyProTier, agyUltraTier, claudeProTier, claudeMaxTier int64
	createTier := func(name, platform, plan string) int64 {
		var id int64
		err := integrationDB.QueryRowContext(ctx, `
			INSERT INTO groups (name, platform, status, rate_multiplier, market_tier, market_plan, market_pricing, market_ask_min, market_ask_max, market_ask_step, created_at, updated_at)
			VALUES ($1, $2, 'active', 1.0, true, $3, 'ask', 0.05, 0.50, 0.05, NOW(), NOW())
			RETURNING id`, name+"-"+uuid.NewString()[:6], platform, plan).Scan(&id)
		require.NoError(t, err)
		return id
	}
	agyProTier = createTier("AGY-Pro", service.PlatformAntigravity, "agy_pro")
	agyUltraTier = createTier("AGY-Ultra", service.PlatformAntigravity, "agy_ultra")
	claudeProTier = createTier("Claude-Pro", service.PlatformAnthropic, "pro")
	claudeMaxTier = createTier("Claude-Max", service.PlatformAnthropic, "max")

	agyAcc := mustCreateAccount(t, client, &service.Account{
		Name:        "agy-plan-" + uuid.NewString()[:8],
		Platform:    service.PlatformAntigravity,
		Type:        service.AccountTypeOAuth,
		Concurrency: 3,
		Status:      service.StatusActive,
		Schedulable: true,
		Credentials: map[string]any{"agy_v2": true},
		Extra:       map[string]any{},
	})
	claudeAcc := mustCreateAccount(t, client, &service.Account{
		Name:        "claude-plan-" + uuid.NewString()[:8],
		Platform:    service.PlatformAnthropic,
		Type:        service.AccountTypeSetupToken,
		Concurrency: 3,
		Status:      service.StatusActive,
		Schedulable: true,
		Extra: map[string]any{
			"claude_oauth_mode":           service.ClaudeOAuthModeCarpool,
			"claude_oauth_carpool_limit":  5,
			"claude_oauth_carpool_window": 24,
		},
	})

	_, err = integrationDB.ExecContext(ctx, "UPDATE accounts SET owner_user_id = $2, hosted_plan_kind = 'agy_pro' WHERE id = $1", agyAcc.ID, owner.ID)
	require.NoError(t, err)
	_, err = integrationDB.ExecContext(ctx, "UPDATE accounts SET owner_user_id = $2, claude_plan_kind = 'pro', hosted_plan_kind = 'pro' WHERE id = $1", claudeAcc.ID, owner.ID)
	require.NoError(t, err)

	t.Cleanup(func() {
		bg := context.Background()
		accIDs := pq.Array([]int64{agyAcc.ID, claudeAcc.ID})
		grpIDs := pq.Array([]int64{agyProTier, agyUltraTier, claudeProTier, claudeMaxTier})
		_, _ = integrationDB.ExecContext(bg, "DELETE FROM scheduler_outbox WHERE account_id = ANY($1)", accIDs)
		_, _ = integrationDB.ExecContext(bg, "DELETE FROM account_groups WHERE account_id = ANY($1)", accIDs)
		_, _ = integrationDB.ExecContext(bg, "DELETE FROM account_market_listings WHERE account_id = ANY($1)", accIDs)
		_, _ = integrationDB.ExecContext(bg, "DELETE FROM accounts WHERE id = ANY($1)", accIDs)
		_, _ = integrationDB.ExecContext(bg, "DELETE FROM groups WHERE id = ANY($1)", grpIDs)
		_, _ = integrationDB.ExecContext(bg, "DELETE FROM users WHERE id = ANY($1)", pq.Array([]int64{owner.ID, stranger.ID}))
	})

	// Admin configures both accounts in unlisted mode.
	_, err = market.AdminConfigure(ctx, service.MarketAdminConfigureParams{
		AccountID: agyAcc.ID, AdminUserID: 1, Plan: "agy_pro",
	})
	require.NoError(t, err)
	_, err = market.AdminConfigure(ctx, service.MarketAdminConfigureParams{
		AccountID: claudeAcc.ID, AdminUserID: 1, Plan: "pro",
	})
	require.NoError(t, err)

	// 1. Non-owner is refused with 404.
	_, err = market.OwnerChangePlan(ctx, service.MarketOwnerPlanChangeParams{
		OwnerUserID: stranger.ID, AccountID: agyAcc.ID, PlanKind: service.HostedPlanKindAgyUltra, CooldownHours: 24,
	})
	requireReason(t, err, "HOSTED_ACCOUNT_NOT_FOUND")

	// 2. Cross-platform plan kind is refused with 400.
	_, err = market.OwnerChangePlan(ctx, service.MarketOwnerPlanChangeParams{
		OwnerUserID: owner.ID, AccountID: agyAcc.ID, PlanKind: service.HostedPlanKindMax, CooldownHours: 24,
	})
	requireReason(t, err, "SELF_ONBOARD_INVALID_INPUT")

	// 3. Plan with no active market tier is refused with MARKET_PLAN_UNKNOWN.
	_, err = market.OwnerChangePlan(ctx, service.MarketOwnerPlanChangeParams{
		OwnerUserID: owner.ID, AccountID: agyAcc.ID, PlanKind: service.HostedPlanKindAgyStandard, CooldownHours: 24,
	})
	requireReason(t, err, "MARKET_PLAN_UNKNOWN")

	// 4. Idempotent no-op when same plan_kind & market_plan: version unchanged, no cooldown consumed.
	before, err := market.GetListing(ctx, agyAcc.ID)
	require.NoError(t, err)
	noop, err := market.OwnerChangePlan(ctx, service.MarketOwnerPlanChangeParams{
		OwnerUserID: owner.ID, AccountID: agyAcc.ID, PlanKind: service.HostedPlanKindAgyPro, CooldownHours: 24,
	})
	require.NoError(t, err)
	require.Equal(t, before.Version, noop.Version)
	nextAt, err := market.NextOwnerPlanChangeAt(ctx, agyAcc.ID, 24)
	require.NoError(t, err)
	require.Nil(t, nextAt)

	// 5. Listed account cannot change plan until switched back to self-use.
	_, err = integrationDB.ExecContext(ctx, `
		UPDATE account_market_listings
		   SET status = 'listed', selected_group_id = $2, allowed_group_ids = ARRAY[$2::bigint], ask_rate = 0.10, listed_at = NOW()
		 WHERE account_id = $1`, agyAcc.ID, agyProTier)
	require.NoError(t, err)
	_, err = market.OwnerChangePlan(ctx, service.MarketOwnerPlanChangeParams{
		OwnerUserID: owner.ID, AccountID: agyAcc.ID, PlanKind: service.HostedPlanKindAgyUltra, CooldownHours: 24,
	})
	requireReason(t, err, "MARKET_PLAN_CHANGE_REQUIRES_UNLISTED")

	// Switch back to unlisted.
	_, err = integrationDB.ExecContext(ctx, `
		UPDATE account_market_listings
		   SET status = 'unlisted', selected_group_id = NULL, allowed_group_ids = '{}', ask_rate = NULL, listed_at = NULL
		 WHERE account_id = $1`, agyAcc.ID)
	require.NoError(t, err)

	// 5b. Legacy unlisted row with NULL plan must not be granted a plan by the owner.
	_, err = integrationDB.ExecContext(ctx, "UPDATE account_market_listings SET plan = NULL WHERE account_id = $1", agyAcc.ID)
	require.NoError(t, err)
	_, err = market.OwnerChangePlan(ctx, service.MarketOwnerPlanChangeParams{
		OwnerUserID: owner.ID, AccountID: agyAcc.ID, PlanKind: service.HostedPlanKindAgyUltra, CooldownHours: 24,
	})
	requireReason(t, err, "MARKET_ACCOUNT_NOT_ELIGIBLE")
	_, err = integrationDB.ExecContext(ctx, "UPDATE account_market_listings SET plan = 'agy_pro' WHERE account_id = $1", agyAcc.ID)
	require.NoError(t, err)

	// 6. Owner changes unlisted Antigravity account from agy_pro -> agy_ultra: updates both hosted_plan_kind and listing.plan.
	changed, err := market.OwnerChangePlan(ctx, service.MarketOwnerPlanChangeParams{
		OwnerUserID: owner.ID, AccountID: agyAcc.ID, PlanKind: service.HostedPlanKindAgyUltra, CooldownHours: 24,
	})
	require.NoError(t, err)
	require.NotNil(t, changed.Plan)
	require.Equal(t, "agy_ultra", *changed.Plan)
	gotAgy, err := accRepo.GetByID(ctx, agyAcc.ID)
	require.NoError(t, err)
	require.Nil(t, gotAgy.ClaudePlanKind)
	require.NotNil(t, gotAgy.HostedPlanKind)
	require.Equal(t, service.HostedPlanKindAgyUltra, *gotAgy.HostedPlanKind)

	// 7. Immediate second change hits 24h anti-arbitrage cooldown.
	_, err = market.OwnerChangePlan(ctx, service.MarketOwnerPlanChangeParams{
		OwnerUserID: owner.ID, AccountID: agyAcc.ID, PlanKind: service.HostedPlanKindAgyPro, CooldownHours: 24,
	})
	requireReason(t, err, "MARKET_PLAN_CHANGE_COOLDOWN")
	nextAt, err = market.NextOwnerPlanChangeAt(ctx, agyAcc.ID, 24)
	require.NoError(t, err)
	require.NotNil(t, nextAt)
	require.True(t, nextAt.After(time.Now().Add(23*time.Hour)))

	// 8. Admin lock prevents owner plan change and survives stale generic repo.Update & UpdateLocked; unlock restores it.
	staleBeforeLock, err := accRepo.GetByID(ctx, claudeAcc.ID)
	require.NoError(t, err)
	lockTrue := true
	_, err = market.AdminConfigure(ctx, service.MarketAdminConfigureParams{
		AccountID: claudeAcc.ID, AdminUserID: 1, Plan: "pro", PlanLocked: &lockTrue,
	})
	require.NoError(t, err)
	// Stale whole-row Update (captured before the lock) must preserve market_plan_locked.
	staleBeforeLock.Name = claudeAcc.Name + "-stale"
	require.NoError(t, accRepo.Update(ctx, staleBeforeLock))
	// UpdateLocked wiping Extra must also preserve market_plan_locked.
	_, err = accRepo.UpdateLocked(ctx, claudeAcc.ID, func(a *service.Account) error {
		a.Extra = map[string]any{
			"claude_oauth_mode":           service.ClaudeOAuthModeCarpool,
			"claude_oauth_carpool_limit":  5,
			"claude_oauth_carpool_window": 24,
		}
		return nil
	})
	require.NoError(t, err)
	facts, err := market.GetAccountFacts(ctx, claudeAcc.ID)
	require.NoError(t, err)
	require.True(t, facts.IsMarketPlanLocked(), "stale Update/UpdateLocked must not remove market_plan_locked")
	_, err = market.OwnerChangePlan(ctx, service.MarketOwnerPlanChangeParams{
		OwnerUserID: owner.ID, AccountID: claudeAcc.ID, PlanKind: service.HostedPlanKindTeamPremium, CooldownHours: 24,
	})
	requireReason(t, err, "MARKET_PLAN_LOCKED")

	// Capture locked snapshot, then unlock via AdminConfigure: stale snapshot must not re-lock on Update.
	staleWhileLocked, err := accRepo.GetByID(ctx, claudeAcc.ID)
	require.NoError(t, err)
	lockFalse := false
	_, err = market.AdminConfigure(ctx, service.MarketAdminConfigureParams{
		AccountID: claudeAcc.ID, AdminUserID: 1, Plan: "pro", PlanLocked: &lockFalse,
	})
	require.NoError(t, err)
	staleWhileLocked.Name = claudeAcc.Name + "-unlocked"
	require.NoError(t, accRepo.Update(ctx, staleWhileLocked))
	factsAfterUnlock, err := market.GetAccountFacts(ctx, claudeAcc.ID)
	require.NoError(t, err)
	require.False(t, factsAfterUnlock.IsMarketPlanLocked(), "stale Update must not restore cleared market_plan_locked")
	changedClaude, err := market.OwnerChangePlan(ctx, service.MarketOwnerPlanChangeParams{
		OwnerUserID: owner.ID, AccountID: claudeAcc.ID, PlanKind: service.HostedPlanKindTeamPremium, CooldownHours: 24,
	})
	require.NoError(t, err)
	require.Equal(t, "max", *changedClaude.Plan)
	gotClaude, err := accRepo.GetByID(ctx, claudeAcc.ID)
	require.NoError(t, err)
	require.NotNil(t, gotClaude.ClaudePlanKind)
	require.Equal(t, service.HostedPlanKindTeamPremium, *gotClaude.ClaudePlanKind)
	require.NotNil(t, gotClaude.HostedPlanKind)
	require.Equal(t, service.HostedPlanKindTeamPremium, *gotClaude.HostedPlanKind)
}
