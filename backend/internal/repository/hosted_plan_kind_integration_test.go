//go:build integration

package repository

import (
	"context"
	"database/sql"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

// ---- helpers ----

// setAutoApproveSwitch stores hosted_self_onboard_auto_approve_enabled (or
// deletes the row for "missing") and restores the previous row afterwards.
func setAutoApproveSwitch(t *testing.T, value *string) {
	t.Helper()
	ctx := context.Background()
	key := service.SettingKeyHostedSelfOnboardAutoApproveEnabled
	var previous sql.NullString
	if err := integrationDB.QueryRowContext(ctx, "SELECT value FROM settings WHERE key=$1", key).Scan(&previous); err != nil {
		require.ErrorIs(t, err, sql.ErrNoRows)
	}
	t.Cleanup(func() {
		bg := context.Background()
		if previous.Valid {
			_, _ = integrationDB.ExecContext(bg, `INSERT INTO settings (key, value, updated_at) VALUES ($1, $2, NOW())
				ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, key, previous.String)
		} else {
			_, _ = integrationDB.ExecContext(bg, "DELETE FROM settings WHERE key=$1", key)
		}
	})
	var err error
	if value == nil {
		_, err = integrationDB.ExecContext(ctx, "DELETE FROM settings WHERE key=$1", key)
	} else {
		_, err = integrationDB.ExecContext(ctx, `INSERT INTO settings (key, value, updated_at) VALUES ($1, $2, NOW())
			ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()`, key, *value)
	}
	require.NoError(t, err)
}

// cleanupMarketRows removes the listings, listing events and tier groups the
// approvals of these owners created (before the fixture's own cleanup, which
// deletes the accounts: t.Cleanup runs last-registered first).
func cleanupMarketRows(t *testing.T, f *hostedFixture, tierIDs *[]int64) {
	t.Helper()
	t.Cleanup(func() {
		bg := context.Background()
		users := pq.Array(f.users)
		_, _ = integrationDB.ExecContext(bg, `DELETE FROM account_market_listing_events WHERE account_id IN (SELECT id FROM accounts WHERE owner_user_id = ANY($1))`, users)
		_, _ = integrationDB.ExecContext(bg, `DELETE FROM account_market_listings WHERE owner_user_id = ANY($1)`, users)
		if len(*tierIDs) > 0 {
			_, _ = integrationDB.ExecContext(bg, `DELETE FROM groups WHERE id = ANY($1)`, pq.Array(*tierIDs))
		}
	})
}

// liveTier creates a live, active anthropic market tier of plan.
func liveTier(t *testing.T, plan string, ids *[]int64) int64 {
	t.Helper()
	g := mustCreateGroup(t, integrationEntClient, &service.Group{Name: "tier-" + uuid.NewString()[:8], Platform: service.PlatformAnthropic, RateMultiplier: 0.5})
	_, err := integrationDB.ExecContext(context.Background(), "UPDATE groups SET market_tier = TRUE, market_plan = $2 WHERE id = $1", g.ID, plan)
	require.NoError(t, err)
	*ids = append(*ids, g.ID)
	return g.ID
}

func liveTierCount(t *testing.T, plan string) int {
	t.Helper()
	return hostedCountRows(t, `SELECT COUNT(*) FROM groups WHERE deleted_at IS NULL AND market_tier AND status = 'active'
		AND market_plan = $1 AND platform = 'anthropic'`, plan)
}

var hostedAutoProxy = &service.HostedProxyInput{Protocol: "socks5h", Host: "93.184.216.34", Port: 1080}

func (f *hostedFixture) submitKind(t *testing.T, userID int64, kind string, proxy *service.HostedProxyInput) *service.HostedApplication {
	t.Helper()
	app, err := f.repo.CreatePending(context.Background(), &service.HostedApplicationCreate{
		UserID: userID, DisplayName: "mine", Platform: service.PlatformAnthropic, UpstreamAccountUUID: uuid.NewString(),
		UpstreamEmail: "o@example.com", MaxPending: service.HostedSelfOnboardMaxPending, PlanKind: kind,
		Credentials: map[string]any{"access_token": "sk-ant-oat01-" + "INTEGRATIONSECRET", "expires_at": time.Now().Add(300 * 24 * time.Hour).Unix()},
		Proxy:       proxy,
	})
	require.NoError(t, err)
	require.Equal(t, kind, app.PlanKind)
	return app
}

func autoParams(id int64) service.HostedApproveParams {
	return service.HostedApproveParams{ApplicationID: id, UseSubmitted: true, Source: service.HostedApproveSourceAuto, Build: hostedTestSpec}
}

type appAudit struct {
	status       string
	autoApproved bool
	reviewedBy   sql.NullInt64
	reviewedAt   sql.NullTime
	accountID    sql.NullInt64
}

func readAppAudit(t *testing.T, id int64) appAudit {
	t.Helper()
	var a appAudit
	require.NoError(t, integrationDB.QueryRowContext(context.Background(),
		"SELECT status, auto_approved, reviewed_by, reviewed_at, account_id FROM hosted_account_applications WHERE id=$1", id).
		Scan(&a.status, &a.autoApproved, &a.reviewedBy, &a.reviewedAt, &a.accountID))
	return a
}

// ---- tests ----

func TestHostedAutoApproveCreatesAccountKindAndListing(t *testing.T) {
	ctx := context.Background()
	f := newHostedFixture(t)
	var tiers []int64
	cleanupMarketRows(t, f, &tiers)
	setAutoApproveSwitch(t, strPtr("true"))
	owner := f.user(t)
	tier := liveTier(t, "max", &tiers)

	// Team Premium sells as max: a live max tier exists → listing in 自用.
	app := f.submitKind(t, owner.ID, service.HostedPlanKindTeamPremium, hostedAutoProxy)
	res, err := f.repo.Approve(ctx, autoParams(app.ID))
	require.NoError(t, err)
	require.False(t, res.Replayed)
	require.True(t, res.Application.AutoApproved)
	require.Equal(t, service.HostedApplicationStatusApproved, res.Application.Status)
	require.Nil(t, res.Application.ReviewedBy)
	audit := readAppAudit(t, app.ID)
	require.True(t, audit.autoApproved)
	require.False(t, audit.reviewedBy.Valid, "no reviewer")
	require.True(t, audit.reviewedAt.Valid)

	acc, err := f.repo.accounts.GetByID(ctx, res.AccountID)
	require.NoError(t, err)
	require.NotNil(t, acc.ClaudePlanKind)
	require.Equal(t, service.HostedPlanKindTeamPremium, *acc.ClaudePlanKind)
	require.Equal(t, owner.ID, *acc.OwnerUserID)
	require.NotZero(t, res.CreatedProxy, "the user's own proxy")

	var plan, status string
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT plan, status FROM account_market_listings WHERE account_id=$1", res.AccountID).Scan(&plan, &status))
	require.Equal(t, "max", plan)
	require.Equal(t, service.MarketListingStatusUnlisted, status, "自用 until the owner shares")
	require.Equal(t, 1, hostedCountRows(t, `SELECT COUNT(*) FROM account_market_listing_events
		WHERE account_id=$1 AND actor_role='system' AND actor_user_id IS NULL`, res.AccountID))
	require.Equal(t, 1, hostedCountRows(t, "SELECT COUNT(*) FROM account_owner_events WHERE account_id=$1 AND admin_user_id IS NULL", res.AccountID))
	require.Zero(t, hostedCountRows(t, "SELECT COUNT(*) FROM account_groups WHERE account_id=$1 AND group_id=$2", res.AccountID, tier),
		"not in any market tier before the owner shares")
	require.Equal(t, []int64{res.GroupID}, acc.GroupIDs, "only the owner's exclusive group")

	// The owner's card reads the kind and the listing's plan.
	cards, err := f.owners.ListCurrentOwnedAccounts(ctx, owner.ID, 10)
	require.NoError(t, err)
	require.Len(t, cards, 1)
	require.Equal(t, service.HostedPlanKindTeamPremium, *cards[0].ClaudePlanKind)
	require.Equal(t, "max", *cards[0].MarketPlan)

	// Replay: the stored result, not a new automatic approval.
	again, err := f.repo.Approve(ctx, autoParams(app.ID))
	require.NoError(t, err)
	require.True(t, again.Replayed)
	require.Equal(t, res.AccountID, again.AccountID)
}

func TestHostedAutoApproveWithoutMatchingTierSkipsListing(t *testing.T) {
	ctx := context.Background()
	f := newHostedFixture(t)
	var tiers []int64
	cleanupMarketRows(t, f, &tiers)
	setAutoApproveSwitch(t, strPtr("true"))
	require.Zero(t, liveTierCount(t, "ultra"), "test assumes no live ultra tier")
	owner := f.user(t)

	app := f.submitKind(t, owner.ID, service.HostedPlanKindUltra, hostedAutoProxy)
	res, err := f.repo.Approve(ctx, autoParams(app.ID))
	require.NoError(t, err)
	require.True(t, res.Application.AutoApproved)
	require.Zero(t, hostedCountRows(t, "SELECT COUNT(*) FROM account_market_listings WHERE account_id=$1", res.AccountID))
	acc, err := f.repo.accounts.GetByID(ctx, res.AccountID)
	require.NoError(t, err)
	require.Equal(t, service.HostedPlanKindUltra, *acc.ClaudePlanKind)
	cards, err := f.owners.ListCurrentOwnedAccounts(ctx, owner.ID, 10)
	require.NoError(t, err)
	require.Nil(t, cards[0].MarketPlan, "no listing → null, not \"\"")
	require.Nil(t, cards[0].MarketStatus)

	// A manual approval with an explicit plan that has no tier keeps its error.
	app2 := f.submitKind(t, owner.ID, service.HostedPlanKindUltra, hostedAutoProxy)
	_, err = f.repo.Approve(ctx, service.HostedApproveParams{ApplicationID: app2.ID, AdminUserID: 1, UseSubmitted: true, Build: hostedTestSpec, MarketPlan: "ultra"})
	requireReason(t, err, "MARKET_PLAN_UNKNOWN")
	require.Equal(t, service.HostedApplicationStatusPending, readAppAudit(t, app2.ID).status)
}

func TestHostedAutoApproveRequiresSwitchAndOwnProxy(t *testing.T) {
	ctx := context.Background()
	f := newHostedFixture(t)
	var tiers []int64
	cleanupMarketRows(t, f, &tiers)
	owner := f.user(t)

	for name, value := range map[string]*string{"missing row": nil, "off": strPtr("false")} {
		setAutoApproveSwitch(t, value)
		app := f.submitKind(t, owner.ID, service.HostedPlanKindPro, hostedAutoProxy)
		_, err := f.repo.Approve(ctx, autoParams(app.ID))
		requireReason(t, err, "SELF_ONBOARD_AUTO_APPROVE_OFF")
		audit := readAppAudit(t, app.ID)
		require.Equal(t, service.HostedApplicationStatusPending, audit.status, name)
		require.False(t, audit.autoApproved, name)
		_, err = f.repo.Cancel(ctx, owner.ID, app.ID) // frees the pending slot
		require.NoError(t, err)
	}

	// Switch on, but the application uses the platform exchange proxy.
	setAutoApproveSwitch(t, strPtr("true"))
	app := f.submitKind(t, owner.ID, service.HostedPlanKindPro, nil)
	_, err := f.repo.Approve(ctx, autoParams(app.ID))
	requireReason(t, err, "SELF_ONBOARD_AUTO_APPROVE_OFF")
	require.Equal(t, service.HostedApplicationStatusPending, readAppAudit(t, app.ID).status)
	require.Zero(t, hostedCountRows(t, "SELECT COUNT(*) FROM accounts WHERE owner_user_id=$1", owner.ID))

	// An automatic approval cannot carry an administrator.
	p := autoParams(app.ID)
	p.AdminUserID = 1
	_, err = f.repo.Approve(ctx, p)
	require.Error(t, err)
}

// The switch is read inside the approval transaction: turning it off while an
// automatic approval waits for the settings row leaves the application pending.
func TestHostedAutoApproveSwitchOffInsideTransaction(t *testing.T) {
	ctx := context.Background()
	f := newHostedFixture(t)
	var tiers []int64
	cleanupMarketRows(t, f, &tiers)
	setAutoApproveSwitch(t, strPtr("true"))
	owner := f.user(t)
	app := f.submitKind(t, owner.ID, service.HostedPlanKindPro, hostedAutoProxy)

	// An administrator's settings save is in flight (row updated, not committed).
	admin, err := integrationDB.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = admin.Rollback() }()
	_, err = admin.ExecContext(ctx, "UPDATE settings SET value='false' WHERE key=$1", service.SettingKeyHostedSelfOnboardAutoApproveEnabled)
	require.NoError(t, err)

	done := make(chan error, 1)
	go func() {
		_, err := f.repo.Approve(ctx, autoParams(app.ID))
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("approval did not wait for the settings row: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	require.NoError(t, admin.Commit())
	requireReason(t, <-done, "SELF_ONBOARD_AUTO_APPROVE_OFF")
	audit := readAppAudit(t, app.ID)
	require.Equal(t, service.HostedApplicationStatusPending, audit.status)
	require.False(t, audit.accountID.Valid)
	require.Zero(t, hostedCountRows(t, "SELECT COUNT(*) FROM accounts WHERE owner_user_id=$1", owner.ID))
}

// An administrator's decision (or the user's cancel) that wins the row lock
// first is what the automatic approval ends with: it never overrides it.
func TestHostedAutoApproveLosesToAdminAndUser(t *testing.T) {
	ctx := context.Background()
	f := newHostedFixture(t)
	var tiers []int64
	cleanupMarketRows(t, f, &tiers)
	setAutoApproveSwitch(t, strPtr("true"))
	owner := f.user(t)
	proxy := f.proxy(t, service.StatusActive)

	// Reject / cancel first: InvalidState, the row keeps the winner's status.
	rejected := f.submitKind(t, owner.ID, service.HostedPlanKindPro, hostedAutoProxy)
	_, err := f.repo.Reject(ctx, 1, rejected.ID, "no")
	require.NoError(t, err)
	_, err = f.repo.Approve(ctx, autoParams(rejected.ID))
	requireReason(t, err, "SELF_ONBOARD_INVALID_STATE")
	require.Equal(t, service.HostedApplicationStatusRejected, readAppAudit(t, rejected.ID).status)

	cancelled := f.submitKind(t, owner.ID, service.HostedPlanKindPro, hostedAutoProxy)
	_, err = f.repo.Cancel(ctx, owner.ID, cancelled.ID)
	require.NoError(t, err)
	_, err = f.repo.Approve(ctx, autoParams(cancelled.ID))
	requireReason(t, err, "SELF_ONBOARD_INVALID_STATE")
	require.Equal(t, service.HostedApplicationStatusCancelled, readAppAudit(t, cancelled.ID).status)

	// An administrator approves while the automatic approval waits for the
	// row lock: it then replays the administrator's result (not auto).
	byAdmin := f.submitKind(t, owner.ID, service.HostedPlanKindMax, hostedAutoProxy)
	lock, err := integrationDB.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = lock.Rollback() }()
	_, err = lock.ExecContext(ctx, "SELECT 1 FROM hosted_account_applications WHERE id=$1 FOR UPDATE", byAdmin.ID)
	require.NoError(t, err)
	type out struct {
		res *service.HostedApproveResult
		err error
	}
	done := make(chan out, 1)
	go func() {
		res, err := f.repo.Approve(ctx, autoParams(byAdmin.ID))
		done <- out{res, err}
	}()
	time.Sleep(200 * time.Millisecond)
	require.NoError(t, lock.Rollback())
	// The admin approval races the waiting automatic one; whichever wins, exactly one account exists.
	adminRes, adminErr := f.repo.Approve(ctx, service.HostedApproveParams{ApplicationID: byAdmin.ID, AdminUserID: 1, ExistingProxyID: proxy.ID, Build: hostedTestSpec})
	got := <-done
	require.NoError(t, adminErr)
	require.NoError(t, got.err)
	require.Equal(t, adminRes.AccountID, got.res.AccountID)
	require.True(t, adminRes.Replayed != got.res.Replayed, "exactly one of them approved")
	audit := readAppAudit(t, byAdmin.ID)
	require.Equal(t, got.res.Replayed, !audit.autoApproved, "auto_approved only when the automatic approval won")
	require.Equal(t, audit.autoApproved, !audit.reviewedBy.Valid)
	require.Equal(t, 1, hostedCountRows(t, "SELECT COUNT(*) FROM accounts WHERE owner_user_id=$1", owner.ID))
}

// The generic whole-row Update never writes claude_plan_kind: a snapshot read
// before the kind was set cannot clear it.
func TestAccountGenericUpdateKeepsClaudePlanKind(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	repo := newAccountRepositoryWithSQL(client, integrationDB, nil)
	acc := mustCreateAccount(t, client, &service.Account{Name: "kind-" + uuid.NewString()[:8], Platform: service.PlatformAnthropic, Type: service.AccountTypeSetupToken})
	t.Cleanup(func() {
		_, _ = integrationDB.ExecContext(context.Background(), "DELETE FROM scheduler_outbox WHERE account_id=$1", acc.ID)
		_, _ = integrationDB.ExecContext(context.Background(), "DELETE FROM accounts WHERE id=$1", acc.ID)
	})
	stale, err := repo.GetByID(ctx, acc.ID)
	require.NoError(t, err)
	require.Nil(t, stale.ClaudePlanKind)

	hosted := &hostedApplicationRepository{client: client, db: integrationDB, accounts: repo}
	stored, err := hosted.SetAccountPlanKind(ctx, acc.ID, nil, strPtr(service.HostedPlanKindTeamStandard))
	require.NoError(t, err)
	require.Equal(t, service.PlatformAnthropic, stored.Platform)
	require.Equal(t, service.HostedPlanKindTeamStandard, *stored.PlanKind)

	stale.Name = "renamed"
	require.NoError(t, repo.Update(ctx, stale))
	after, err := repo.GetByID(ctx, acc.ID)
	require.NoError(t, err)
	require.Equal(t, "renamed", after.Name)
	require.NotNil(t, after.ClaudePlanKind, "stale snapshot must not clear the kind")
	require.Equal(t, service.HostedPlanKindTeamStandard, *after.ClaudePlanKind)
	require.NotNil(t, after.HostedPlanKind)
	require.Equal(t, service.HostedPlanKindTeamStandard, *after.HostedPlanKind)

	// A snapshot carrying another kind does not write it either.
	after.ClaudePlanKind = strPtr(service.HostedPlanKindUltra)
	after.HostedPlanKind = strPtr(service.HostedPlanKindUltra)
	require.NoError(t, repo.Update(ctx, after))
	again, err := repo.GetByID(ctx, acc.ID)
	require.NoError(t, err)
	require.Equal(t, service.HostedPlanKindTeamStandard, *again.ClaudePlanKind)
	require.Equal(t, service.HostedPlanKindTeamStandard, *again.HostedPlanKind)

	// UpdateLocked (the other generic writer) keeps it too.
	_, err = repo.UpdateLocked(ctx, acc.ID, func(a *service.Account) error {
		a.ClaudePlanKind = nil
		a.HostedPlanKind = nil
		a.Name = "locked"
		return nil
	})
	require.NoError(t, err)
	again, err = repo.GetByID(ctx, acc.ID)
	require.NoError(t, err)
	require.Equal(t, "locked", again.Name)
	require.Equal(t, service.HostedPlanKindTeamStandard, *again.ClaudePlanKind)
	require.Equal(t, service.HostedPlanKindTeamStandard, *again.HostedPlanKind)
}

func TestSetAccountPlanKindConditional(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	repo := newAccountRepositoryWithSQL(client, integrationDB, nil)
	hosted := &hostedApplicationRepository{client: client, db: integrationDB, accounts: repo}
	acc := mustCreateAccount(t, client, &service.Account{Name: "kind-" + uuid.NewString()[:8], Platform: service.PlatformAnthropic, Type: service.AccountTypeOAuth})
	codex := mustCreateAccount(t, client, &service.Account{Name: "kind-" + uuid.NewString()[:8], Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth})
	agy := mustCreateAccount(t, client, &service.Account{Name: "kind-" + uuid.NewString()[:8], Platform: service.PlatformAntigravity, Type: service.AccountTypeOAuth, Credentials: map[string]any{"agy_v2": true}})
	agyLegacy := mustCreateAccount(t, client, &service.Account{Name: "kind-" + uuid.NewString()[:8], Platform: service.PlatformAntigravity, Type: service.AccountTypeOAuth})
	grok := mustCreateAccount(t, client, &service.Account{Name: "kind-" + uuid.NewString()[:8], Platform: service.PlatformGrok, Type: service.AccountTypeOAuth, Credentials: map[string]any{"grok_v1": true}})
	gemini := mustCreateAccount(t, client, &service.Account{Name: "kind-" + uuid.NewString()[:8], Platform: service.PlatformGemini, Type: service.AccountTypeOAuth})
	t.Cleanup(func() {
		_, _ = integrationDB.ExecContext(context.Background(), "DELETE FROM accounts WHERE id = ANY($1)", pq.Array([]int64{acc.ID, codex.ID, agy.ID, agyLegacy.ID, grok.ID, gemini.ID}))
	})

	// Unowned live anthropic account: labelling works without an owner.
	_, err := hosted.SetAccountPlanKind(ctx, acc.ID, nil, strPtr(service.HostedPlanKindMax))
	require.NoError(t, err)
	// Stale expected value: conflict, nothing written.
	_, err = hosted.SetAccountPlanKind(ctx, acc.ID, nil, strPtr(service.HostedPlanKindPro))
	requireReason(t, err, "ACCOUNT_PLAN_KIND_CONFLICT")
	_, err = hosted.SetAccountPlanKind(ctx, acc.ID, strPtr(service.HostedPlanKindUltra), strPtr(service.HostedPlanKindPro))
	requireReason(t, err, "ACCOUNT_PLAN_KIND_CONFLICT")
	got, err := repo.GetByID(ctx, acc.ID)
	require.NoError(t, err)
	require.Equal(t, service.HostedPlanKindMax, *got.ClaudePlanKind)
	require.Equal(t, service.HostedPlanKindMax, *got.HostedPlanKind)
	// Right expected value: change, then clear.
	stored, err := hosted.SetAccountPlanKind(ctx, acc.ID, strPtr(service.HostedPlanKindMax), strPtr(service.HostedPlanKindTeamPremium))
	require.NoError(t, err)
	require.Equal(t, service.HostedPlanKindTeamPremium, *stored.PlanKind)
	stored, err = hosted.SetAccountPlanKind(ctx, acc.ID, strPtr(service.HostedPlanKindTeamPremium), nil)
	require.NoError(t, err)
	require.Nil(t, stored.PlanKind)

	// OpenAI / Codex account: sets hosted_plan_kind only, rejects cross-platform kind.
	_, err = hosted.SetAccountPlanKind(ctx, codex.ID, nil, strPtr(service.HostedPlanKindPro))
	requireReason(t, err, "SELF_ONBOARD_INVALID_INPUT")
	stored, err = hosted.SetAccountPlanKind(ctx, codex.ID, nil, strPtr(service.HostedPlanKindCodexPlus))
	require.NoError(t, err)
	require.Equal(t, service.PlatformOpenAI, stored.Platform)
	require.Equal(t, service.HostedPlanKindCodexPlus, *stored.PlanKind)
	gotCodex, err := repo.GetByID(ctx, codex.ID)
	require.NoError(t, err)
	require.Nil(t, gotCodex.ClaudePlanKind)
	require.NotNil(t, gotCodex.HostedPlanKind)
	require.Equal(t, service.HostedPlanKindCodexPlus, *gotCodex.HostedPlanKind)
	// Generic Update on non-Anthropic preserves hosted_plan_kind.
	gotCodex.Name = "codex-renamed"
	gotCodex.HostedPlanKind = nil
	require.NoError(t, repo.Update(ctx, gotCodex))
	gotCodexAfter, err := repo.GetByID(ctx, codex.ID)
	require.NoError(t, err)
	require.NotNil(t, gotCodexAfter.HostedPlanKind)
	require.Equal(t, service.HostedPlanKindCodexPlus, *gotCodexAfter.HostedPlanKind)

	// Legacy Anthropic row (only claude_plan_kind populated, hosted_plan_kind NULL):
	// GetByID coalesces HostedPlanKind and conditional update syncs both columns.
	_, err = integrationDB.ExecContext(ctx, "UPDATE accounts SET claude_plan_kind = 'pro', hosted_plan_kind = NULL WHERE id = $1", acc.ID)
	require.NoError(t, err)
	legacyGot, err := repo.GetByID(ctx, acc.ID)
	require.NoError(t, err)
	require.NotNil(t, legacyGot.HostedPlanKind)
	require.Equal(t, service.HostedPlanKindPro, *legacyGot.HostedPlanKind)
	stored, err = hosted.SetAccountPlanKind(ctx, acc.ID, strPtr(service.HostedPlanKindPro), strPtr(service.HostedPlanKindUltra))
	require.NoError(t, err)
	require.Equal(t, service.HostedPlanKindUltra, *stored.PlanKind)

	// Antigravity & Grok require their platform switches and v2/v1 markers.
	prevAgy := domain.CurrentAntigravitySwitches()
	prevGrok := domain.CurrentGrokSwitches()
	t.Cleanup(func() {
		domain.SetAntigravitySwitches(prevAgy)
		domain.SetGrokSwitches(prevGrok)
	})
	domain.SetAntigravitySwitches(domain.AntigravitySwitches{PlatformEnabled: false})
	domain.SetGrokSwitches(domain.GrokSwitches{PlatformEnabled: false})
	_, err = hosted.SetAccountPlanKind(ctx, agy.ID, nil, strPtr(service.HostedPlanKindAgyUltra))
	require.Error(t, err)
	_, err = hosted.SetAccountPlanKind(ctx, grok.ID, nil, strPtr(service.HostedPlanKindGrokHeavy))
	require.Error(t, err)

	domain.SetAntigravitySwitches(domain.AntigravitySwitches{PlatformEnabled: true})
	domain.SetGrokSwitches(domain.GrokSwitches{PlatformEnabled: true})
	// Legacy unmarked Antigravity account stays read-only.
	_, err = hosted.SetAccountPlanKind(ctx, agyLegacy.ID, nil, strPtr(service.HostedPlanKindAgyUltra))
	require.Error(t, err)
	// Marked Antigravity & Grok accounts succeed and enforce platform kind matching + CAS.
	stored, err = hosted.SetAccountPlanKind(ctx, agy.ID, nil, strPtr(service.HostedPlanKindAgyPro))
	require.NoError(t, err)
	require.Equal(t, service.PlatformAntigravity, stored.Platform)
	require.Equal(t, service.HostedPlanKindAgyPro, *stored.PlanKind)
	stored, err = hosted.SetAccountPlanKind(ctx, agy.ID, strPtr(service.HostedPlanKindAgyPro), strPtr(service.HostedPlanKindAgyUltra))
	require.NoError(t, err)
	require.Equal(t, service.HostedPlanKindAgyUltra, *stored.PlanKind)
	_, err = hosted.SetAccountPlanKind(ctx, agy.ID, strPtr(service.HostedPlanKindAgyPro), strPtr(service.HostedPlanKindAgyStandard))
	requireReason(t, err, "ACCOUNT_PLAN_KIND_CONFLICT")
	stored, err = hosted.SetAccountPlanKind(ctx, grok.ID, nil, strPtr(service.HostedPlanKindGrokHeavy))
	require.NoError(t, err)
	require.Equal(t, service.PlatformGrok, stored.Platform)
	require.Equal(t, service.HostedPlanKindGrokHeavy, *stored.PlanKind)

	// Unsupported platform or deleted: not found.
	_, err = hosted.SetAccountPlanKind(ctx, gemini.ID, nil, strPtr(service.HostedPlanKindPro))
	requireReason(t, err, "ACCOUNT_NOT_FOUND")
	_, err = integrationDB.ExecContext(ctx, "UPDATE accounts SET deleted_at = NOW() WHERE id=$1", acc.ID)
	require.NoError(t, err)
	_, err = hosted.SetAccountPlanKind(ctx, acc.ID, nil, strPtr(service.HostedPlanKindPro))
	requireReason(t, err, "ACCOUNT_NOT_FOUND")
}

func TestMigration144Checks(t *testing.T) {
	ctx := context.Background()
	tx := testEntTx(t)
	client := tx.Client()
	user := mustCreateUser(t, client, &service.User{Email: "m144-" + uuid.NewString() + "@example.invalid"})
	exec := func(q string, args ...any) error {
		_, err := client.ExecContext(ctx, "SAVEPOINT p")
		require.NoError(t, err)
		_, err = client.ExecContext(ctx, q, args...)
		if err != nil {
			_, rbErr := client.ExecContext(ctx, "ROLLBACK TO SAVEPOINT p")
			require.NoError(t, rbErr)
		}
		return err
	}
	insert := `INSERT INTO hosted_account_applications (user_id, display_name, upstream_account_uuid, credentials, plan_kind)
		VALUES ($1, 'n', $2, '{"access_token":"x"}', $3)`
	require.ErrorContains(t, exec(insert, user.ID, uuid.NewString(), "enterprise"), "hosted_account_applications_plan_kind_check")
	for _, kind := range []any{nil, "pro", "team_standard", "max", "team_premium", "ultra"} {
		require.NoError(t, exec(insert, user.ID, uuid.NewString(), kind), kind)
	}
	// auto_approved only on an approved, reviewed row without a reviewer.
	require.ErrorContains(t, exec(`UPDATE hosted_account_applications SET auto_approved = TRUE WHERE user_id=$1`, user.ID),
		"hosted_account_applications_auto_approved_check")
	require.ErrorContains(t, exec(`UPDATE hosted_account_applications SET status='approved', credentials=NULL, reviewed_at=NOW(), reviewed_by=1, auto_approved=TRUE WHERE user_id=$1`, user.ID),
		"hosted_account_applications_auto_approved_check")
	require.NoError(t, exec(`UPDATE hosted_account_applications SET status='approved', credentials=NULL, reviewed_at=NOW(), auto_approved=TRUE WHERE user_id=$1`, user.ID))

	acc := mustCreateAccount(t, client, &service.Account{Name: "m144-" + uuid.NewString()[:8]})
	require.ErrorContains(t, exec("UPDATE accounts SET claude_plan_kind='Pro' WHERE id=$1", acc.ID), "accounts_claude_plan_kind_check")
	require.NoError(t, exec("UPDATE accounts SET claude_plan_kind='team_standard' WHERE id=$1", acc.ID))

	// The switch row is seeded (as 'false' unless changed since).
	var n int
	require.NoError(t, scanSingleRow(ctx, client, "SELECT COUNT(*) FROM settings WHERE key=$1", []any{service.SettingKeyHostedSelfOnboardAutoApproveEnabled}, &n))
	require.Equal(t, 1, n)
}

// Second application of an owner who already has a hosted group (reused
// group), with and without a tier of its plan: only the owner may use the
// group, and nothing enters a market tier before the owner shares.
func TestHostedAutoApproveReusedOwnerGroup(t *testing.T) {
	ctx := context.Background()
	f := newHostedFixture(t)
	var tiers []int64
	cleanupMarketRows(t, f, &tiers)
	setAutoApproveSwitch(t, strPtr("true"))
	require.Zero(t, liveTierCount(t, "ultra"), "test assumes no live ultra tier")
	owner := f.user(t)
	other := f.user(t)
	tier := liveTier(t, "pro", &tiers)

	first := f.submitKind(t, owner.ID, service.HostedPlanKindPro, hostedAutoProxy)
	res1, err := f.repo.Approve(ctx, autoParams(first.ID))
	require.NoError(t, err)
	second := f.submitKind(t, owner.ID, service.HostedPlanKindUltra, hostedAutoProxy)
	res2, err := f.repo.Approve(ctx, autoParams(second.ID))
	require.NoError(t, err)
	require.Equal(t, res1.GroupID, res2.GroupID, "the owner's group is reused")
	require.True(t, res2.Application.AutoApproved)

	require.Equal(t, 1, hostedCountRows(t, "SELECT COUNT(*) FROM account_market_listings WHERE account_id=$1 AND plan='pro'", res1.AccountID))
	require.Zero(t, hostedCountRows(t, "SELECT COUNT(*) FROM account_market_listings WHERE account_id=$1", res2.AccountID))
	// Only the owner is allowed on the group; the other user is not.
	require.Equal(t, 1, hostedCountRows(t, "SELECT COUNT(*) FROM user_allowed_groups WHERE group_id=$1", res1.GroupID))
	require.Zero(t, hostedCountRows(t, "SELECT COUNT(*) FROM user_allowed_groups WHERE group_id=$1 AND user_id=$2", res1.GroupID, other.ID))
	var exclusive bool
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT is_exclusive FROM groups WHERE id=$1", res1.GroupID).Scan(&exclusive))
	require.True(t, exclusive)
	// No market membership (tier binding) for either account before the owner shares.
	require.Zero(t, hostedCountRows(t, "SELECT COUNT(*) FROM account_groups WHERE group_id=$1", tier))
	for _, id := range []int64{res1.AccountID, res2.AccountID} {
		require.Equal(t, 1, hostedCountRows(t, "SELECT COUNT(*) FROM account_groups WHERE account_id=$1", id), "only the owner group")
	}
}

// A batch settings save that writes both switches and automatic approvals run
// at the same time: they lock the rows in the same order, so neither side
// fails with a deadlock.
func TestHostedAutoApproveVersusSettingsSaveNoDeadlock(t *testing.T) {
	ctx := context.Background()
	f := newHostedFixture(t)
	var tiers []int64
	cleanupMarketRows(t, f, &tiers)
	setAutoApproveSwitch(t, strPtr("true"))
	owner := f.user(t)
	settings := &settingRepository{client: integrationEntClient}
	for round := 0; round < 3; round++ {
		app := f.submitKind(t, owner.ID, service.HostedPlanKindPro, hostedAutoProxy)
		var wg sync.WaitGroup
		var approveErr error
		saveErrs := make([]error, 5)
		wg.Add(1 + len(saveErrs))
		go func() {
			defer wg.Done()
			_, approveErr = f.repo.Approve(ctx, autoParams(app.ID))
		}()
		for i := range saveErrs {
			go func(i int) {
				defer wg.Done()
				saveErrs[i] = settings.SetMultiple(ctx, map[string]string{
					service.SettingKeyHostedSelfOnboardEnabled:            "true",
					service.SettingKeyHostedSelfOnboardAutoApproveEnabled: "true",
				})
			}(i)
		}
		wg.Wait()
		require.NoError(t, approveErr, "round %d", round)
		for _, err := range saveErrs {
			require.NoError(t, err, "round %d", round)
		}
	}
}
