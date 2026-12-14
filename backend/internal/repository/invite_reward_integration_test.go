//go:build integration

package repository

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Invite reward settlement on PostgreSQL (migration 147). The tests share the
// settings table and run one after another: each one turns the switch on
// before it creates its invitees, so they sign up after invite_reward_since.

type inviteRewardEnv struct {
	t       *testing.T
	ctx     context.Context
	svc     *service.InviteRewardService
	repo    service.InviteRewardRepository
	account *service.Account
	users   []int64
}

func newInviteRewardEnv(t *testing.T) *inviteRewardEnv {
	t.Helper()
	ctx := context.Background()
	repo := NewInviteRewardRepository(integrationEntClient)
	e := &inviteRewardEnv{
		t:    t,
		ctx:  ctx,
		repo: repo,
		svc: service.NewInviteRewardService(integrationDB, integrationEntClient, repo,
			NewUserRepository(integrationEntClient, integrationDB), NewRedeemCodeRepository(integrationEntClient), nil, nil),
		account: mustCreateAccount(t, integrationEntClient, &service.Account{Name: "invite-reward-" + uuid.NewString()}),
	}
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = integrationDB.ExecContext(bg, `DELETE FROM usage_logs WHERE account_id = $1`, e.account.ID)
		_, _ = integrationDB.ExecContext(bg, `DELETE FROM api_keys WHERE user_id = ANY($1)`, int64Array(e.users))
		_, _ = integrationDB.ExecContext(bg, `DELETE FROM invite_rewards WHERE invitee_user_id = ANY($1) OR inviter_user_id = ANY($1)`, int64Array(e.users))
		_, _ = integrationDB.ExecContext(bg, `DELETE FROM redeem_codes WHERE used_by = ANY($1)`, int64Array(e.users))
		_, _ = integrationDB.ExecContext(bg, `DELETE FROM users WHERE id = ANY($1)`, int64Array(e.users))
		_, _ = integrationDB.ExecContext(bg, `DELETE FROM accounts WHERE id = $1`, e.account.ID)
	})
	e.setSettings(map[string]string{
		service.SettingKeyInviteRewardEnabled:           "true",
		service.SettingKeyInviteRewardAmountUSD:         "1",
		service.SettingKeyInviteRewardThresholdUSD:      "0.5",
		service.SettingKeyInviteRewardInviterMonthlyCap: "10",
	})
	return e
}

// setSettings goes through the same repository call as the admin bulk save.
func (e *inviteRewardEnv) setSettings(values map[string]string) {
	e.t.Helper()
	require.NoError(e.t, NewSettingRepository(integrationEntClient).SetMultiple(e.ctx, values))
}

func (e *inviteRewardEnv) since() string {
	e.t.Helper()
	var v string
	require.NoError(e.t, integrationDB.QueryRowContext(e.ctx, `SELECT value FROM settings WHERE key = 'invite_reward_since'`).Scan(&v))
	return v
}

func (e *inviteRewardEnv) user(balance float64, invitedBy int64, createdAt time.Time) int64 {
	e.t.Helper()
	u := mustCreateUser(e.t, integrationEntClient, &service.User{
		Email:     fmt.Sprintf("invite-reward-%s@example.com", uuid.NewString()),
		Balance:   balance,
		CreatedAt: createdAt,
	})
	e.users = append(e.users, u.ID)
	if invitedBy != 0 {
		_, err := integrationDB.ExecContext(e.ctx, `UPDATE users SET invited_by_user_id = $2 WHERE id = $1`, u.ID, invitedBy)
		require.NoError(e.t, err)
	}
	return u.ID
}

// spend writes one usage log of the user (billing_type 0 = balance, 1 = subscription).
func (e *inviteRewardEnv) spend(userID int64, actual float64, billingType int) {
	e.t.Helper()
	key := mustCreateApiKey(e.t, integrationEntClient, &service.APIKey{UserID: userID, Key: "sk-" + "ir-" + uuid.NewString(), Name: "ir"})
	_, err := integrationDB.ExecContext(e.ctx, `INSERT INTO usage_logs (user_id, api_key_id, account_id, request_id, model, total_cost, actual_cost, billing_type)
		VALUES ($1, $2, $3, $4, 'TEST_ONLY_model', $5, $5, $6)`, userID, key.ID, e.account.ID, uuid.NewString(), actual, billingType)
	require.NoError(e.t, err)
}

func (e *inviteRewardEnv) balance(userID int64) string {
	e.t.Helper()
	var v string
	require.NoError(e.t, integrationDB.QueryRowContext(e.ctx, `SELECT balance::numeric(20,2)::text FROM users WHERE id = $1`, userID).Scan(&v))
	return v
}

type inviteRewardLedgerRow struct {
	value  string
	status string
	notes  string
}

func (e *inviteRewardEnv) ledger(userID int64) []inviteRewardLedgerRow {
	e.t.Helper()
	rows, err := integrationDB.QueryContext(e.ctx, `SELECT value::numeric(20,2)::text, status, notes FROM redeem_codes WHERE used_by = $1 AND type = 'invite_reward' ORDER BY id`, userID)
	require.NoError(e.t, err)
	defer func() { _ = rows.Close() }()
	var out []inviteRewardLedgerRow
	for rows.Next() {
		var r inviteRewardLedgerRow
		require.NoError(e.t, rows.Scan(&r.value, &r.status, &r.notes))
		out = append(out, r)
	}
	require.NoError(e.t, rows.Err())
	return out
}

func (e *inviteRewardEnv) reward(inviteeID int64) (status, inviteeAmount, inviterAmount string, ok bool) {
	e.t.Helper()
	err := integrationDB.QueryRowContext(e.ctx, `SELECT inviter_status, invitee_amount::numeric(20,2)::text, inviter_amount::numeric(20,2)::text FROM invite_rewards WHERE invitee_user_id = $1`, inviteeID).
		Scan(&status, &inviteeAmount, &inviterAmount)
	if err != nil {
		return "", "", "", false
	}
	return status, inviteeAmount, inviterAmount, true
}

// fillSlots records n earlier granted settlements of the inviter (other invitees) inside the window.
func (e *inviteRewardEnv) fillSlots(inviterID int64, n int) {
	e.t.Helper()
	for i := 0; i < n; i++ {
		invitee := e.user(0, inviterID, time.Time{})
		_, err := integrationDB.ExecContext(e.ctx, `INSERT INTO invite_rewards (invitee_user_id, inviter_user_id, threshold_usd, reward_usd, inviter_cap,
			invitee_amount, inviter_amount, inviter_status, invitee_spend_at_grant, created_at)
			VALUES ($1, $2, 0.5, 1, 10, 1, 1, 'granted', 0.5, clock_timestamp() - interval '1 day')`, invitee, inviterID)
		require.NoError(e.t, err)
	}
}

func int64Array(ids []int64) any { return pq.Array(ids) }

func TestInviteReward_NegativeBalanceIdempotentAndNotATopUp(t *testing.T) {
	e := newInviteRewardEnv(t)
	inviter := e.user(0, 0, time.Time{})
	invitee := e.user(-1.20, inviter, time.Time{})

	// Subscription usage does not count; 0.30 of wallet usage is not enough.
	e.spend(invitee, 5, 1)
	e.spend(invitee, 0.30, 0)
	res, err := e.svc.Settle(e.ctx, invitee)
	require.NoError(t, err)
	require.False(t, res.Settled)
	require.Equal(t, "below_threshold", res.Skip)

	e.spend(invitee, 0.20, 0)
	due, err := e.repo.ListDue(e.ctx, time.Unix(0, 0), decimal.RequireFromString("0.5"), 1000)
	require.NoError(t, err)
	require.Contains(t, due, invitee)

	res, err = e.svc.Settle(e.ctx, invitee)
	require.NoError(t, err)
	require.True(t, res.Settled)
	require.Equal(t, service.InviteRewardStatusGranted, res.Reward.InviterStatus)
	require.Equal(t, "-0.20", e.balance(invitee), "a negative balance takes the reward as an increment")
	require.Equal(t, "1.00", e.balance(inviter))
	for _, id := range []int64{invitee, inviter} {
		rows := e.ledger(id)
		require.Len(t, rows, 1)
		require.Equal(t, "1.00", rows[0].value)
		require.Equal(t, service.StatusUsed, rows[0].status)
		require.NotContains(t, rows[0].notes, fmt.Sprint(invitee))
		require.NotContains(t, rows[0].notes, fmt.Sprint(inviter))
	}
	var spendAt string
	require.NoError(t, integrationDB.QueryRowContext(e.ctx, `SELECT invitee_spend_at_grant::numeric(20,2)::text FROM invite_rewards WHERE invitee_user_id = $1`, invitee).Scan(&spendAt))
	require.Equal(t, "0.50", spendAt)

	// Rerun: settled once, ever.
	res, err = e.svc.Settle(e.ctx, invitee)
	require.NoError(t, err)
	require.False(t, res.Settled)
	require.Equal(t, "already_settled", res.Skip)
	_, err = e.svc.RunPass(e.ctx)
	require.NoError(t, err)
	require.Equal(t, "-0.20", e.balance(invitee))
	require.Equal(t, "1.00", e.balance(inviter))
	require.Len(t, e.ledger(invitee), 1)
	require.Len(t, e.ledger(inviter), 1)
	due, err = e.repo.ListDue(e.ctx, time.Unix(0, 0), decimal.RequireFromString("0.5"), 1000)
	require.NoError(t, err)
	require.NotContains(t, due, invitee)

	// The reward is not a top-up: no invitation eligibility, not in total_recharged.
	invites := NewUserInviteRepository(integrationEntClient)
	redeem := NewRedeemCodeRepository(integrationEntClient)
	for _, id := range []int64{invitee, inviter} {
		ok, err := invites.HasQualifyingTopUp(e.ctx, id)
		require.NoError(t, err)
		require.False(t, ok)
		total, err := redeem.SumPositiveBalanceByUser(e.ctx, id)
		require.NoError(t, err)
		require.Zero(t, total)
	}

	// The inviter's page: the code row says granted, the counts include it.
	out, err := e.svc.Overview(e.ctx, inviter, []service.UserInviteCode{{Code: "x", Status: service.StatusUsed, InviteeUserID: invitee}})
	require.NoError(t, err)
	require.Equal(t, 1, out.SlotsUsed)
	require.Equal(t, 1, out.GrantedTotal)
	out, err = e.svc.Overview(e.ctx, invitee, nil)
	require.NoError(t, err)
	require.Equal(t, service.InviteRewardViewPaid, out.Mine)
}

func TestInviteReward_CapWithConcurrentQualifiers(t *testing.T) {
	e := newInviteRewardEnv(t)
	inviter := e.user(0, 0, time.Time{})
	e.fillSlots(inviter, 9)
	a := e.user(0, inviter, time.Time{})
	b := e.user(0, inviter, time.Time{})
	e.spend(a, 0.5, 0)
	e.spend(b, 0.5, 0)

	var wg sync.WaitGroup
	results := make([]*service.InviteRewardResult, 2)
	errs := make([]error, 2)
	start := make(chan struct{})
	for i, id := range []int64{a, b} {
		wg.Add(1)
		go func(i int, id int64) {
			defer wg.Done()
			<-start
			results[i], errs[i] = e.svc.Settle(e.ctx, id)
		}(i, id)
	}
	close(start)
	wg.Wait()
	require.NoError(t, errs[0])
	require.NoError(t, errs[1])
	require.True(t, results[0].Settled)
	require.True(t, results[1].Settled)

	statuses := map[string]int64{}
	for _, id := range []int64{a, b} {
		status, inviteeAmount, inviterAmount, ok := e.reward(id)
		require.True(t, ok)
		statuses[status] = id
		switch status {
		case service.InviteRewardStatusGranted:
			require.Equal(t, "1.00", inviteeAmount)
			require.Equal(t, "1.00", inviterAmount)
			require.Equal(t, "1.00", e.balance(id))
			require.Len(t, e.ledger(id), 1)
		case service.InviteRewardStatusCapped:
			require.Equal(t, "0.00", inviteeAmount, "capped: the invitee gets nothing either")
			require.Equal(t, "0.00", inviterAmount)
			require.Equal(t, "0.00", e.balance(id))
			require.Empty(t, e.ledger(id), "capped: no history rows")
		default:
			t.Fatalf("unexpected status %q", status)
		}
	}
	require.Len(t, statuses, 2, "one granted (the 10th), one capped (the 11th)")
	require.Equal(t, "1.00", e.balance(inviter), "the inviter is paid once")
	require.Len(t, e.ledger(inviter), 1)

	// Capped is final: nothing is paid later.
	res, err := e.svc.Settle(e.ctx, statuses[service.InviteRewardStatusCapped])
	require.NoError(t, err)
	require.False(t, res.Settled)
	out, err := e.svc.Overview(e.ctx, statuses[service.InviteRewardStatusCapped], nil)
	require.NoError(t, err)
	require.Equal(t, service.InviteRewardStatusCapped, out.Mine)
}

func TestInviteReward_InactiveInviterUsesASlot(t *testing.T) {
	e := newInviteRewardEnv(t)
	inviter := e.user(0, 0, time.Time{})
	e.fillSlots(inviter, 9)
	_, err := integrationDB.ExecContext(e.ctx, `UPDATE users SET deleted_at = NOW() WHERE id = $1`, inviter)
	require.NoError(t, err)
	a := e.user(0, inviter, time.Time{})
	b := e.user(0, inviter, time.Time{})
	e.spend(a, 0.6, 0)
	e.spend(b, 0.6, 0)

	res, err := e.svc.Settle(e.ctx, a)
	require.NoError(t, err)
	require.True(t, res.Settled)
	status, inviteeAmount, inviterAmount, _ := e.reward(a)
	require.Equal(t, service.InviteRewardStatusInviterInactive, status, "soft-deleted inviter")
	require.Equal(t, "1.00", inviteeAmount)
	require.Equal(t, "0.00", inviterAmount)
	require.Equal(t, "1.00", e.balance(a), "the invitee is still paid")
	require.Equal(t, "0.00", e.balance(inviter))
	require.Empty(t, e.ledger(inviter))

	res, err = e.svc.Settle(e.ctx, b)
	require.NoError(t, err)
	require.True(t, res.Settled)
	status, inviteeAmount, inviterAmount, _ = e.reward(b)
	require.Equal(t, service.InviteRewardStatusCapped, status, "inviter_inactive used the 10th slot")
	require.Equal(t, "0.00", inviteeAmount)
	require.Equal(t, "0.00", inviterAmount)
	require.Equal(t, "0.00", e.balance(b))

	// The admin count is granted only (9), the cap count includes inviter_inactive (10).
	counts, err := e.repo.InviterCounts(e.ctx, []int64{inviter})
	require.NoError(t, err)
	require.Equal(t, 10, counts[inviter].SlotsUsed)
	require.Equal(t, 9, counts[inviter].GrantedRecent)
	require.Equal(t, 9, counts[inviter].GrantedTotal)
}

func TestInviteReward_MissingOrDisabledInviter(t *testing.T) {
	e := newInviteRewardEnv(t)
	// An inviter id with no users row: the lock finds only the invitee.
	var missing int64
	require.NoError(t, integrationDB.QueryRowContext(e.ctx, `SELECT COALESCE(MAX(id), 0) + 1000000 FROM users`).Scan(&missing))
	a := e.user(0, missing, time.Time{})
	e.spend(a, 0.5, 0)
	res, err := e.svc.Settle(e.ctx, a)
	require.NoError(t, err)
	require.True(t, res.Settled)
	status, _, _, _ := e.reward(a)
	require.Equal(t, service.InviteRewardStatusInviterInactive, status)
	require.Equal(t, "1.00", e.balance(a))

	disabled := mustCreateUser(t, integrationEntClient, &service.User{Email: "ir-disabled-" + uuid.NewString() + "@example.com", Status: service.StatusDisabled})
	e.users = append(e.users, disabled.ID)
	b := e.user(0, disabled.ID, time.Time{})
	e.spend(b, 0.5, 0)
	res, err = e.svc.Settle(e.ctx, b)
	require.NoError(t, err)
	require.True(t, res.Settled)
	status, _, _, _ = e.reward(b)
	require.Equal(t, service.InviteRewardStatusInviterInactive, status)
	require.Equal(t, "0.00", e.balance(disabled.ID))

	// A disabled invitee is not settled (no row) until it is active again.
	c := e.user(0, missing, time.Time{})
	e.spend(c, 0.5, 0)
	_, err = integrationDB.ExecContext(e.ctx, `UPDATE users SET status = $2 WHERE id = $1`, c, service.StatusDisabled)
	require.NoError(t, err)
	res, err = e.svc.Settle(e.ctx, c)
	require.NoError(t, err)
	require.Equal(t, "invitee_inactive", res.Skip)
	_, _, _, ok := e.reward(c)
	require.False(t, ok)
}

func TestInviteReward_PreSinceInviteeNeverPaid(t *testing.T) {
	e := newInviteRewardEnv(t)
	inviter := e.user(0, 0, time.Time{})
	old := e.user(0, inviter, time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC))
	e.spend(old, 5, 0)
	since := e.since()

	for round := 0; round < 2; round++ {
		res, err := e.svc.Settle(e.ctx, old)
		require.NoError(t, err)
		require.Equal(t, "before_since", res.Skip)
		_, err = e.svc.RunPass(e.ctx)
		require.NoError(t, err)
		_, _, _, ok := e.reward(old)
		require.False(t, ok)
		// Off and on again through the bulk save: the start does not move.
		e.setSettings(map[string]string{service.SettingKeyInviteRewardEnabled: "false"})
		res, err = e.svc.Settle(e.ctx, old)
		require.NoError(t, err)
		require.Equal(t, "disabled", res.Skip)
		e.setSettings(map[string]string{service.SettingKeyInviteRewardEnabled: "true"})
		require.Equal(t, since, e.since())
	}
	require.Equal(t, "0.00", e.balance(old))
	require.Equal(t, "0.00", e.balance(inviter))

	out, err := e.svc.Overview(e.ctx, inviter, []service.UserInviteCode{{Code: "x", Status: service.StatusUsed, InviteeUserID: old, InviteeCreatedAt: time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)}})
	require.NoError(t, err)
	require.Equal(t, 0, out.SlotsUsed)
	out, err = e.svc.Overview(e.ctx, old, nil)
	require.NoError(t, err)
	require.Equal(t, service.InviteRewardViewNone, out.Mine, "never pending before the start")
}

func TestInviteReward_SinceStampedOnceByTheDatabase(t *testing.T) {
	e := newInviteRewardEnv(t)
	prev := e.since()
	t.Cleanup(func() {
		_, _ = integrationDB.ExecContext(context.Background(), `UPDATE settings SET value = $1 WHERE key = 'invite_reward_since'`, prev)
		_, _ = integrationDB.ExecContext(context.Background(), `UPDATE settings SET value = 'true' WHERE key = 'invite_reward_enabled'`)
	})

	// Never turned on: no start, and nothing is settled while it is missing.
	_, err := integrationDB.ExecContext(e.ctx, `DELETE FROM settings WHERE key = 'invite_reward_since'`)
	require.NoError(t, err)
	e.setSettings(map[string]string{service.SettingKeyInviteRewardEnabled: "false", service.SettingKeyInviteRewardAmountUSD: "1"})
	var n int
	require.NoError(t, integrationDB.QueryRowContext(e.ctx, `SELECT COUNT(*) FROM settings WHERE key = 'invite_reward_since'`).Scan(&n))
	require.Zero(t, n, "off: no start")

	// Two admins turn it on at the same time (bulk saves of every invite field).
	before := time.Now().UTC().Add(-time.Second)
	// Each writer reads the start right after its own save committed: every
	// one must already see the same value (a later save never replaces it).
	var wg sync.WaitGroup
	errs := make([]error, 4)
	seen := make([]string, 4)
	start := make(chan struct{})
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			errs[i] = NewSettingRepository(integrationEntClient).SetMultiple(context.Background(), map[string]string{
				service.SettingKeyInviteRewardEnabled:           "true",
				service.SettingKeyInviteRewardAmountUSD:         "1",
				service.SettingKeyInviteRewardThresholdUSD:      "0.5",
				service.SettingKeyInviteRewardInviterMonthlyCap: "10",
			})
			if errs[i] == nil {
				errs[i] = integrationDB.QueryRowContext(context.Background(), `SELECT value FROM settings WHERE key = 'invite_reward_since'`).Scan(&seen[i])
			}
		}(i)
	}
	close(start)
	wg.Wait()
	for _, err := range errs {
		require.NoError(t, err)
	}
	first := e.since()
	for i, v := range seen {
		require.Equal(t, first, v, "writer %d saw a different start right after its save", i)
	}
	parsed, err := time.Parse(time.RFC3339Nano, first)
	require.NoError(t, err)
	require.True(t, parsed.After(before), "stamped now, in UTC: %s", first)
	cfg := service.ParseInviteRewardSettings(map[string]string{service.SettingKeyInviteRewardSince: first})
	require.NotNil(t, cfg.Since)

	// Later saves (off, on, on again, other settings) never move it.
	for _, v := range []string{"false", "true", "true"} {
		e.setSettings(map[string]string{service.SettingKeyInviteRewardEnabled: v, service.SettingKeyInviteRewardInviterMonthlyCap: "5"})
		require.Equal(t, first, e.since())
	}
	// Switch on but the start missing (row removed by hand): nothing is paid.
	inviter := e.user(0, 0, time.Time{})
	invitee := e.user(0, inviter, time.Time{})
	e.spend(invitee, 1, 0)
	_, err = integrationDB.ExecContext(e.ctx, `DELETE FROM settings WHERE key = 'invite_reward_since'`)
	require.NoError(t, err)
	res, err := e.svc.Settle(e.ctx, invitee)
	require.NoError(t, err)
	require.False(t, res.Settled)
	require.Equal(t, "disabled", res.Skip)
	_, err = e.svc.RunPass(e.ctx)
	require.NoError(t, err)
	_, _, _, ok := e.reward(invitee)
	require.False(t, ok)
	require.Equal(t, "0.00", e.balance(invitee))
	require.Equal(t, "0.00", e.balance(inviter))
	_, err = integrationDB.ExecContext(e.ctx, `INSERT INTO settings (key, value) VALUES ('invite_reward_since', $1)`, first)
	require.NoError(t, err)

	// The admin settings view reads the stamped start.
	settingSvc := service.NewSettingService(NewSettingRepository(integrationEntClient), &config.Config{})
	all, err := settingSvc.GetAllSettings(e.ctx)
	require.NoError(t, err)
	require.NotNil(t, all.InviteReward.Since)
	require.True(t, all.InviteReward.Since.Equal(parsed))
}

func TestInviteReward_SwitchOffPauses(t *testing.T) {
	e := newInviteRewardEnv(t)
	inviter := e.user(0, 0, time.Time{})
	// Switched off first; the invitee signs up and spends while it is off.
	e.setSettings(map[string]string{service.SettingKeyInviteRewardEnabled: "false"})
	a := e.user(0, inviter, time.Time{})
	e.spend(a, 0.5, 0)
	res, err := e.svc.Settle(e.ctx, a)
	require.NoError(t, err)
	require.Equal(t, "disabled", res.Skip)
	n, err := e.svc.RunPass(e.ctx)
	require.NoError(t, err)
	require.Zero(t, n)
	out, err := e.svc.Overview(e.ctx, a, nil)
	require.NoError(t, err)
	require.Equal(t, service.InviteRewardViewPaused, out.Mine, "off: paused, not pending and not never")

	// On again: people who signed up while it was off are counted.
	e.setSettings(map[string]string{service.SettingKeyInviteRewardEnabled: "true"})
	out, err = e.svc.Overview(e.ctx, a, nil)
	require.NoError(t, err)
	require.Equal(t, service.InviteRewardViewPending, out.Mine)
	require.NotNil(t, out.MySpentUSD)
	require.Equal(t, 0.5, *out.MySpentUSD)
	_, err = e.svc.RunPass(e.ctx)
	require.NoError(t, err)
	status, _, _, ok := e.reward(a)
	require.True(t, ok)
	require.Equal(t, service.InviteRewardStatusGranted, status)
}

func TestInviteReward_TableConstraints(t *testing.T) {
	e := newInviteRewardEnv(t)
	ctx := context.Background()
	insert := func(status string, inviteeAmount, inviterAmount float64, invitee, inviter int64) error {
		_, err := integrationDB.ExecContext(ctx, `INSERT INTO invite_rewards (invitee_user_id, inviter_user_id, threshold_usd, reward_usd, inviter_cap,
			invitee_amount, inviter_amount, inviter_status, invitee_spend_at_grant, created_at)
			VALUES ($1, $2, 0.5, 1, 10, $3, $4, $5, 0.5, NOW())`, invitee, inviter, inviteeAmount, inviterAmount, status)
		return err
	}
	inviter := e.user(0, 0, time.Time{})
	invitee := e.user(0, inviter, time.Time{})
	var missing int64
	require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) + 1000000 FROM users`).Scan(&missing))
	require.Error(t, insert("capped", 1, 0, invitee, inviter), "capped pays nobody")
	require.Error(t, insert("inviter_inactive", 1, 1, invitee, inviter), "an inactive inviter gets nothing")
	require.Error(t, insert("granted", 1, 0, invitee, inviter))
	require.Error(t, insert("granted", 1, 1, invitee, invitee), "not oneself")
	require.Error(t, insert("other", 0, 0, invitee, inviter))
	require.Error(t, insert("granted", 1, 1, missing, inviter), "the invitee must be a users row")
	require.NoError(t, insert("inviter_inactive", 1, 0, invitee, missing), "the inviter need not exist")
	require.Error(t, insert("granted", 1, 1, invitee, inviter), "one row per invitee")
}

// failingRedeemRepo fails the history write of one user (once), inside the
// settlement transaction.
type failingRedeemRepo struct {
	service.RedeemCodeRepository
	failFor int64
	failed  bool
}

func (r *failingRedeemRepo) Create(ctx context.Context, code *service.RedeemCode) error {
	if !r.failed && code.UsedBy != nil && *code.UsedBy == r.failFor {
		r.failed = true
		return fmt.Errorf("injected history failure")
	}
	return r.RedeemCodeRepository.Create(ctx, code)
}

func TestInviteReward_SecondLedgerWriteFailureRollsEverythingBack(t *testing.T) {
	e := newInviteRewardEnv(t)
	inviter := e.user(0.25, 0, time.Time{})
	invitee := e.user(-1.20, inviter, time.Time{})
	e.spend(invitee, 0.5, 0)

	redeem := &failingRedeemRepo{RedeemCodeRepository: NewRedeemCodeRepository(integrationEntClient), failFor: inviter}
	svc := service.NewInviteRewardService(integrationDB, integrationEntClient, e.repo,
		NewUserRepository(integrationEntClient, integrationDB), redeem, nil, nil)

	// The invitee is credited first; the inviter's history row (the second
	// party) fails: nothing of the settlement may remain.
	_, err := svc.Settle(e.ctx, invitee)
	require.Error(t, err)
	require.True(t, redeem.failed)
	_, _, _, ok := e.reward(invitee)
	require.False(t, ok, "no reward row")
	require.Equal(t, "-1.20", e.balance(invitee))
	require.Equal(t, "0.25", e.balance(inviter))
	require.Empty(t, e.ledger(invitee))
	require.Empty(t, e.ledger(inviter))

	// A retry settles it completely, once.
	res, err := svc.Settle(e.ctx, invitee)
	require.NoError(t, err)
	require.True(t, res.Settled)
	status, _, _, ok := e.reward(invitee)
	require.True(t, ok)
	require.Equal(t, service.InviteRewardStatusGranted, status)
	require.Equal(t, "-0.20", e.balance(invitee))
	require.Equal(t, "1.25", e.balance(inviter))
	require.Len(t, e.ledger(invitee), 1)
	require.Len(t, e.ledger(inviter), 1)
}
