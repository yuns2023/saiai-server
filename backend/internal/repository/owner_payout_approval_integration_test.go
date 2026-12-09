//go:build integration

package repository

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/payout"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Approval above the threshold (migration 145): routing by a snapshot with
// strict >, administrator decisions, the DB guard, races, and that an old
// payer never claims a request waiting for approval.

func decide(id, admin int64, decision string, note *string) (*service.OwnerPayoutRequest, error) {
	return newPayoutRepo().DecidePayoutRequest(context.Background(), service.OwnerPayoutDecisionInput{AdminUserID: admin, RequestID: id,
		Decision: decision, Note: note})
}

func requestStatus(t *testing.T, id int64) string {
	t.Helper()
	var st string
	require.NoError(t, integrationDB.QueryRowContext(context.Background(), `SELECT status FROM owner_payout_requests WHERE id = $1`, id).Scan(&st))
	return st
}

// Routing at the minimum and around a $200 threshold, the replay of a
// committed request, and the amount edges.
func TestOwnerPayoutApprovalRouting(t *testing.T) {
	ctx := context.Background()
	payoutDefaults(t)
	f := newPayoutFixture(t)
	repo := newPayoutRepo()

	for _, c := range []struct {
		amount string
		status string
		err    error
	}{
		{"9.99", "", service.ErrOwnerPayoutBelowMinimum},
		{"10", service.OwnerPayoutStatusQueued, nil},
		{"200", service.OwnerPayoutStatusQueued, nil},
		{"200.00", service.OwnerPayoutStatusQueued, nil},
		{"200.01", service.OwnerPayoutStatusPendingApproval, nil},
		{"1000", service.OwnerPayoutStatusPendingApproval, nil},
	} {
		s := payoutOwner(t, f, "1000")
		rec, err := repo.CreatePayoutRequest(ctx, payoutInput(s.owner, c.amount))
		if c.err != nil {
			require.ErrorIs(t, err, c.err, c.amount)
			continue
		}
		require.NoError(t, err, c.amount)
		require.Equal(t, c.status, rec.Status, c.amount)
		require.Equal(t, "200.00", *rec.ApprovalThresholdAtCreate)
		require.True(t, payoutBalances(t, s.owner).PayoutNet.Equal(rec.Amount), "debited at create, whatever the route")
	}

	// Replay of a pending request: the original, even after the threshold
	// moved above its amount (a snapshot, never re-routed).
	s := payoutOwner(t, f, "500")
	in := payoutInput(s.owner, "250")
	rec, err := repo.CreatePayoutRequest(ctx, in)
	require.NoError(t, err)
	require.Equal(t, service.OwnerPayoutStatusPendingApproval, rec.Status)
	setMarketSetting(t, service.SettingKeyOwnerPayoutApprovalThreshold, "1000")
	again, err := repo.CreatePayoutRequest(ctx, in)
	require.NoError(t, err)
	require.True(t, again.Replayed)
	require.Equal(t, rec.ID, again.ID)
	require.Equal(t, service.OwnerPayoutStatusPendingApproval, again.Status)
	require.Equal(t, "200.00", *again.ApprovalThresholdAtCreate)
	// The pending request holds the owner's single open slot.
	_, err = repo.CreatePayoutRequest(ctx, payoutInput(s.owner, "10"))
	require.ErrorIs(t, err, service.ErrOwnerPayoutOpenRequest)
	setMarketSetting(t, service.SettingKeyOwnerPayoutApprovalThreshold, "200")

	// "all" floors to cents and routes on the floored amount.
	all := payoutOwner(t, f, "250.009")
	allRec, err := repo.CreatePayoutRequest(ctx, payoutInput(all.owner, "all"))
	require.NoError(t, err)
	require.Equal(t, int64(25000), allRec.AmountCents)
	require.Equal(t, service.OwnerPayoutStatusPendingApproval, allRec.Status)
	exact := payoutOwner(t, f, "200.009")
	exactRec, err := repo.CreatePayoutRequest(ctx, payoutInput(exact.owner, "all"))
	require.NoError(t, err)
	require.Equal(t, service.OwnerPayoutStatusQueued, exactRec.Status, "200.00 is not above 200")

	// The largest amount the database accepts ($1,000,000 = 100000000
	// cents), with a 32-character amount text.
	big := payoutOwner(t, f, "1000000")
	text := "0000000000000000000001000000.00"
	text = strings.Repeat("0", 32-len(text)) + text
	require.Len(t, text, 32)
	bigRec, err := repo.CreatePayoutRequest(ctx, payoutInput(big.owner, text))
	require.NoError(t, err)
	require.Equal(t, int64(100000000), bigRec.AmountCents)
	require.Equal(t, service.OwnerPayoutStatusPendingApproval, bigRec.Status)
	_, err = service.ParseOwnerPayoutAmount("1000000.01")
	require.ErrorIs(t, err, service.ErrOwnerPayoutInvalidAmount, "above the per-request DB CHECK")
	_, err = service.ParseOwnerPayoutAmount("0" + text)
	require.ErrorIs(t, err, service.ErrOwnerPayoutInvalidAmount, "33 characters")
	approved := approvePending(t, bigRec.ID)
	require.Equal(t, service.OwnerPayoutStatusQueued, approved.Status)

	// "all" is held to the same per-request bound as a typed amount, before
	// anything is written: exactly 100000000 cents passes, one more cent
	// (from the floored balance) is INVALID_AMOUNT with no ledger entry.
	allMax := payoutOwner(t, f, "1000000.009")
	allMaxRec, err := repo.CreatePayoutRequest(ctx, payoutInput(allMax.owner, "all"))
	require.NoError(t, err)
	require.Equal(t, int64(100000000), allMaxRec.AmountCents)
	over := payoutOwner(t, f, "1000000.01")
	_, err = repo.CreatePayoutRequest(ctx, payoutInput(over.owner, "all"))
	require.ErrorIs(t, err, service.ErrOwnerPayoutInvalidAmount)
	payouts, _, _ := payoutLedgerCounts(t, over.owner)
	require.Zero(t, payouts, "no ledger entry written")
	require.True(t, payoutBalances(t, over.owner).Available.Equal(dec(t, "1000000.01")))
}

// A stored threshold that cannot be read (written outside the admin API)
// stops new requests before any debit; it is never replaced by a guess.
func TestOwnerPayoutUnreadableThresholdRefusesCreate(t *testing.T) {
	ctx := context.Background()
	payoutDefaults(t)
	f := newPayoutFixture(t)
	repo := newPayoutRepo()
	for _, bad := range []string{"abc", "", "0", "100000.01", "1.234"} {
		setMarketSetting(t, service.SettingKeyOwnerPayoutApprovalThreshold, bad)
		for _, amount := range []string{"0.01", "10", "250"} {
			s := payoutOwner(t, f, "300")
			_, err := repo.CreatePayoutRequest(ctx, payoutInput(s.owner, amount))
			require.ErrorIs(t, err, service.ErrOwnerPayoutUnavailable, "%q %s", bad, amount)
			payouts, _, _ := payoutLedgerCounts(t, s.owner)
			require.Zero(t, payouts, "%q %s: no debit", bad, amount)
		}
	}
	setMarketSetting(t, service.SettingKeyOwnerPayoutApprovalThreshold, "200")
	s := payoutOwner(t, f, "300")
	rec, err := repo.CreatePayoutRequest(ctx, payoutInput(s.owner, "250"))
	require.NoError(t, err)
	require.Equal(t, service.OwnerPayoutStatusPendingApproval, rec.Status)
}

// Approve / reject / owner cancel, their idempotency and conflicts, the
// audit columns and the owner's view of each outcome.
func TestOwnerPayoutApprovalDecisions(t *testing.T) {
	ctx := context.Background()
	payoutDefaults(t)
	f := newPayoutFixture(t)
	key := payerKey(t, service.OwnerPayoutNetworkArbitrum, payoutTestPayer)
	repo := newPayoutRepo()
	admin := f.user(0)
	_, err := integrationDB.ExecContext(ctx, `UPDATE users SET email = $2 WHERE id = $1`, admin, "approver-"+uuid.NewString()[:8]+"@example.com")
	require.NoError(t, err)
	svc := service.NewOwnerPayoutService(repo, nil, nil, nil, nil, nil)

	// Approve, then the same decision again (also after the payer claimed
	// it), the opposite decision, and a reject of a claimed request.
	a := payoutOwner(t, f, "300")
	ra, err := repo.CreatePayoutRequest(ctx, payoutInput(a.owner, "250"))
	require.NoError(t, err)
	note := "first big payout, checked"
	got, err := decide(ra.ID, admin, service.OwnerPayoutDecisionApproved, &note)
	require.NoError(t, err)
	require.False(t, got.Replayed)
	require.Equal(t, service.OwnerPayoutStatusQueued, got.Status)
	require.Equal(t, service.OwnerPayoutDecisionApproved, *got.ApprovalDecision)
	require.Equal(t, admin, *got.DecidedByAdminID)
	require.NotEmpty(t, got.DecidedByAdminEmail)
	require.NotNil(t, got.DecidedAt)
	require.Equal(t, note, *got.DecisionNote)
	decidedAt := *got.DecidedAt
	again, err := decide(ra.ID, admin+1, service.OwnerPayoutDecisionApproved, nil)
	require.NoError(t, err)
	require.True(t, again.Replayed)
	require.Equal(t, admin, *again.DecidedByAdminID, "the stored decision, not the repeat")
	require.True(t, decidedAt.Equal(*again.DecidedAt))
	_, err = decide(ra.ID, admin, service.OwnerPayoutDecisionRejected, nil)
	require.ErrorIs(t, err, service.ErrOwnerPayoutDecisionConflict)
	_, err = integrationDB.ExecContext(ctx, claimSQL, ra.ID, payoutTestPayer, key)
	require.NoError(t, err)
	_, err = decide(ra.ID, admin, service.OwnerPayoutDecisionRejected, nil)
	require.ErrorIs(t, err, service.ErrOwnerPayoutDecisionConflict, "rejecting a claimed request")
	again, err = decide(ra.ID, admin, service.OwnerPayoutDecisionApproved, nil)
	require.NoError(t, err)
	require.True(t, again.Replayed)
	require.Equal(t, service.OwnerPayoutStatusReserved, again.Status, "the row as it is now")
	_, err = repo.CancelPayoutRequest(ctx, a.owner, ra.ID)
	require.ErrorIs(t, err, service.ErrOwnerPayoutNotCancellable)

	// Reject: cancelled with the audit, refunded exactly as an owner cancel.
	b := payoutOwner(t, f, "300")
	rb, err := repo.CreatePayoutRequest(ctx, payoutInput(b.owner, "250"))
	require.NoError(t, err)
	require.True(t, payoutBalances(t, b.owner).Available.Equal(dec(t, "50")))
	rejected, err := decide(rb.ID, admin, service.OwnerPayoutDecisionRejected, nil)
	require.NoError(t, err)
	require.Equal(t, service.OwnerPayoutStatusCancelled, rejected.Status)
	require.Equal(t, service.OwnerPayoutDecisionRejected, *rejected.ApprovalDecision)
	require.Nil(t, rejected.DecisionNote)
	require.NotNil(t, rejected.RefundEntryID)
	require.True(t, payoutBalances(t, b.owner).Available.Equal(dec(t, "300")))
	payouts, refunds, intents := payoutLedgerCounts(t, b.owner)
	require.Equal(t, []int{1, 1, 0}, []int{payouts, refunds, intents})
	again, err = decide(rb.ID, admin, service.OwnerPayoutDecisionRejected, nil)
	require.NoError(t, err)
	require.True(t, again.Replayed)
	_, err = decide(rb.ID, admin, service.OwnerPayoutDecisionApproved, nil)
	require.ErrorIs(t, err, service.ErrOwnerPayoutDecisionConflict)
	// The owner's cancel of a rejected request returns it (nothing again).
	cancelled, err := repo.CancelPayoutRequest(ctx, b.owner, rb.ID)
	require.NoError(t, err)
	require.True(t, cancelled.Replayed)
	_, refunds, _ = payoutLedgerCounts(t, b.owner)
	require.Equal(t, 1, refunds)
	// The owner sees a rejection as returned to available earnings.
	page, err := svc.Requests(ctx, b.owner, 0, 10)
	require.NoError(t, err)
	require.Equal(t, service.OwnerPayoutStatusRefunded, page.Items[0].Status)
	require.NotNil(t, page.Items[0].RefundedAt)
	require.False(t, page.Items[0].CanCancel)
	var entryStatus string
	entries, err := newEarningRepo().ListEntries(ctx, b.owner, 0, 10)
	require.NoError(t, err)
	for _, e := range entries {
		if e.Kind == "payout" {
			entryStatus = e.Status
		}
	}
	require.Equal(t, service.OwnerEarningStatusRefunded, entryStatus)

	// The owner cancels while it waits: no decision; deciding afterwards is
	// NOT_PENDING_APPROVAL. A request below the threshold never needs one.
	c := payoutOwner(t, f, "300")
	rc, err := repo.CreatePayoutRequest(ctx, payoutInput(c.owner, "250"))
	require.NoError(t, err)
	view, err := svc.Requests(ctx, c.owner, 0, 10)
	require.NoError(t, err)
	require.Equal(t, service.OwnerPayoutViewStatusProcessing, view.Items[0].Status)
	require.True(t, view.Items[0].CanCancel)
	cancelled, err = repo.CancelPayoutRequest(ctx, c.owner, rc.ID)
	require.NoError(t, err)
	require.Nil(t, cancelled.ApprovalDecision)
	for _, d := range []string{service.OwnerPayoutDecisionApproved, service.OwnerPayoutDecisionRejected} {
		_, err = decide(rc.ID, admin, d, nil)
		require.ErrorIs(t, err, service.ErrOwnerPayoutNotPendingApproval)
	}
	small := payoutOwner(t, f, "300")
	rs, err := repo.CreatePayoutRequest(ctx, payoutInput(small.owner, "150"))
	require.NoError(t, err)
	_, err = decide(rs.ID, admin, service.OwnerPayoutDecisionApproved, nil)
	require.ErrorIs(t, err, service.ErrOwnerPayoutNotPendingApproval)
	_, err = decide(rs.ID+1_000_000, admin, service.OwnerPayoutDecisionApproved, nil)
	require.ErrorIs(t, err, service.ErrOwnerPayoutNotFound)

	// After an approval the owner may still cancel until the payer claims it.
	d := payoutOwner(t, f, "300")
	rd, err := repo.CreatePayoutRequest(ctx, payoutInput(d.owner, "250"))
	require.NoError(t, err)
	approvePending(t, rd.ID)
	cancelled, err = repo.CancelPayoutRequest(ctx, d.owner, rd.ID)
	require.NoError(t, err)
	require.Equal(t, service.OwnerPayoutStatusCancelled, cancelled.Status)
	require.Equal(t, service.OwnerPayoutDecisionApproved, *cancelled.ApprovalDecision)
	require.True(t, payoutBalances(t, d.owner).Available.Equal(dec(t, "300")))

	// The admin list filters by the new status; the decision columns never
	// touch the on-chain review columns of migration 142.
	e := payoutOwner(t, f, "300")
	re, err := repo.CreatePayoutRequest(ctx, payoutInput(e.owner, "250"))
	require.NoError(t, err)
	list, err := svc.AdminRequests(ctx, e.owner, service.OwnerPayoutStatusPendingApproval, 0, 10)
	require.NoError(t, err)
	require.Len(t, list.Items, 1)
	require.Equal(t, re.ID, list.Items[0].ID)
	var blocked, manual bool
	require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT auto_refund_blocked_at IS NOT NULL, manual_refund_authorized_at IS NOT NULL
		FROM owner_payout_requests WHERE id = $1`, ra.ID).Scan(&blocked, &manual))
	require.False(t, blocked)
	require.False(t, manual)
}

// A frozen network refuses a rejection (no money returns to the ledger
// until reconciliation), as it refuses an owner cancel; approving is fine.
func TestOwnerPayoutRejectWhileNetworkFrozen(t *testing.T) {
	ctx := context.Background()
	payoutDefaults(t)
	f := newPayoutFixture(t)
	s := payoutOwner(t, f, "300")
	rec, err := newPayoutRepo().CreatePayoutRequest(ctx, payoutInput(s.owner, "250"))
	require.NoError(t, err)
	_, err = integrationDB.ExecContext(ctx, `INSERT INTO owner_payout_chain_state (network, frozen_at, frozen_reason)
		VALUES ('arbitrum-one', clock_timestamp(), 'restore') ON CONFLICT (network) DO UPDATE SET frozen_at = clock_timestamp(), frozen_reason = 'restore'`)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = integrationDB.ExecContext(context.Background(), `DELETE FROM owner_payout_chain_state WHERE network = 'arbitrum-one'`)
	})
	_, err = decide(rec.ID, 1, service.OwnerPayoutDecisionRejected, nil)
	require.ErrorIs(t, err, service.ErrOwnerPayoutNetworkFrozen)
	require.Equal(t, service.OwnerPayoutStatusPendingApproval, requestStatus(t, rec.ID))
	require.True(t, payoutBalances(t, s.owner).PayoutNet.Equal(dec(t, "250")))
	approvePending(t, rec.ID)
}

// The database refuses every shortcut around the approval.
func TestOwnerPayoutApprovalGuards(t *testing.T) {
	ctx := context.Background()
	payoutDefaults(t)
	f := newPayoutFixture(t)
	key := payerKey(t, service.OwnerPayoutNetworkArbitrum, payoutTestPayer)
	s := payoutOwner(t, f, "500")
	rec, err := newPayoutRepo().CreatePayoutRequest(ctx, payoutInput(s.owner, "250"))
	require.NoError(t, err)
	exec := func(query string, args ...any) error {
		_, err := integrationDB.ExecContext(ctx, query, args...)
		return err
	}
	requirePQCodeOf(t, exec(`UPDATE owner_payout_requests SET status = 'queued' WHERE id = $1`, rec.ID), "23514", "queued only by an approval")
	requirePQCodeOf(t, exec(`UPDATE owner_payout_requests SET status = 'reserved', claim_version = 1, intent_version = 1,
		payer_address = $2, key_version = $3, reserved_at = clock_timestamp() WHERE id = $1`, rec.ID, payoutTestPayer, key), "23514", "never claimed while pending")
	requirePQCodeOf(t, exec(`UPDATE owner_payout_requests SET status = 'queued', approval_decision = 'approved' WHERE id = $1`, rec.ID),
		"23514", "half-written audit: no administrator")
	requirePQCodeOf(t, exec(`UPDATE owner_payout_requests SET approval_decision = 'approved', decided_by_admin_id = 1 WHERE id = $1`, rec.ID),
		"23514", "a decision without its transition")
	requirePQCodeOf(t, exec(`UPDATE owner_payout_requests SET status = 'queued', approval_decision = 'rejected', decided_by_admin_id = 1 WHERE id = $1`, rec.ID),
		"23514", "a rejection does not queue")
	requirePQCodeOf(t, exec(`UPDATE owner_payout_requests SET approval_threshold_cents_at_create = 100000 WHERE id = $1`, rec.ID),
		"23001", "the snapshot is immutable")
	requirePQCodeOf(t, exec(`UPDATE owner_payout_requests SET decision_note = 'x' WHERE id = $1`, rec.ID), "23514", "a note alone")
	// With the trigger bypassed, the CHECK still refuses a row above its
	// snapshot that is queued without an approval, and a half audit.
	for _, q := range []string{
		`UPDATE owner_payout_requests SET status = 'queued' WHERE id = $1`,
		`UPDATE owner_payout_requests SET status = 'queued', approval_decision = 'approved' WHERE id = $1`,
		`UPDATE owner_payout_requests SET status = 'queued', approval_decision = 'approved', decided_by_admin_id = 1 WHERE id = $1`,
		`UPDATE owner_payout_requests SET approval_threshold_cents_at_create = 30000 WHERE id = $1`,
		// A new row passed off as an old one (no snapshot, no quota): refused.
		`UPDATE owner_payout_requests SET approval_threshold_cents_at_create = NULL, status = 'queued' WHERE id = $1`,
	} {
		tx, err := integrationDB.BeginTx(ctx, nil)
		require.NoError(t, err)
		_, err = tx.ExecContext(ctx, "SET LOCAL session_replication_role = replica")
		require.NoError(t, err)
		_, err = tx.ExecContext(ctx, q, rec.ID)
		requirePQCodeOf(t, err, "23514", q)
		_ = tx.Rollback()
	}

	// The notification marker: once, on its own, stamped by the database.
	requirePQCodeOf(t, exec(`UPDATE owner_payout_requests SET notified_at = now(), status_reason = 'x' WHERE id = $1`, rec.ID), "23514",
		"the marker never rides along with another change")
	require.NoError(t, exec(`UPDATE owner_payout_requests SET notified_at = '2000-01-01' WHERE id = $1`, rec.ID))
	var stamped time.Time
	require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT notified_at FROM owner_payout_requests WHERE id = $1`, rec.ID).Scan(&stamped))
	require.True(t, stamped.After(time.Now().Add(-time.Hour)))
	requirePQCodeOf(t, exec(`UPDATE owner_payout_requests SET notified_at = NULL WHERE id = $1`, rec.ID), "23001")
	// It can still be set on a final row (cancelled before the payer's scan),
	// and only it.
	fin := payoutOwner(t, f, "300")
	finRec, err := newPayoutRepo().CreatePayoutRequest(ctx, payoutInput(fin.owner, "250"))
	require.NoError(t, err)
	_, err = newPayoutRepo().CancelPayoutRequest(ctx, fin.owner, finRec.ID)
	require.NoError(t, err)
	requirePQCodeOf(t, exec(`UPDATE owner_payout_requests SET notified_at = now(), status_reason = 'x' WHERE id = $1`, finRec.ID), "23514")
	require.NoError(t, exec(`UPDATE owner_payout_requests SET notified_at = now() WHERE id = $1`, finRec.ID))
	requirePQCodeOf(t, exec(`UPDATE owner_payout_requests SET status_reason = 'x' WHERE id = $1`, finRec.ID), "23001", "otherwise still frozen")

	// After the approval the decision is permanent.
	approvePending(t, rec.ID)
	requirePQCodeOf(t, exec(`UPDATE owner_payout_requests SET decision_note = 'changed' WHERE id = $1`, rec.ID), "23001")
	requirePQCodeOf(t, exec(`UPDATE owner_payout_requests SET decided_by_admin_id = 2 WHERE id = $1`, rec.ID), "23001")

	// Inserts: the snapshot is required and routes the status (strict >).
	tx, err := integrationDB.BeginTx(ctx, walletTxOptions)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	other := payoutOwner(t, f, "500")
	var destID int64
	require.NoError(t, tx.QueryRowContext(ctx, `SELECT id FROM owner_payout_destinations WHERE user_id = $1 AND revoked_at IS NULL`, other.owner).Scan(&destID))
	insert := func(status string, cents int64, threshold any) error {
		_, err := tx.ExecContext(ctx, "SAVEPOINT s")
		require.NoError(t, err)
		var entryID int64
		require.NoError(t, tx.QueryRowContext(ctx, `INSERT INTO owner_earning_entries (owner_user_id, kind, amount) VALUES ($1, 'payout', -($2::numeric / 100)) RETURNING id`,
			other.owner, cents).Scan(&entryID))
		_, err = tx.ExecContext(ctx, `INSERT INTO owner_payout_requests (owner_user_id, request_id, requested_amount, destination_id, network, asset,
			asset_contract, address, amount_cents, amount_units, amount, status, approval_threshold_cents_at_create, payout_entry_id, created_at, updated_at)
			VALUES ($1, $2, $3, $4, 'arbitrum-one', 'USDC', '0xaf88d065e77c8cc2239327c5edb3a432268e5831', $5, $6, $7, $8::numeric,
				$9, $10, $11, clock_timestamp(), clock_timestamp())`,
			other.owner, uuid.NewString(), strconv.FormatInt(cents, 10), destID, payoutTestEVMAddress, cents, cents*10000,
			service.OwnerPayoutCentsDecimal(cents).String(), status, threshold, entryID)
		_, rbErr := tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT s")
		require.NoError(t, rbErr)
		return err
	}
	requirePQCodeOf(t, insert("queued", 1000, nil), "23514", "no snapshot")
	requirePQCodeOf(t, insert("queued", 20001, 20000), "23514", "above the snapshot must wait")
	requirePQCodeOf(t, insert("pending_approval", 20000, 20000), "23514", "at the snapshot is not above it")
	requirePQCodeOf(t, insert("reserved", 1000, 20000), "23514")
	require.NoError(t, insert("pending_approval", 20001, 20000))
	require.NoError(t, insert("queued", 20000, 20000))
}

// approve / reject / cancel / claim race on one pending (or approved)
// request on separate connections: one coherent outcome, the refund at
// most once, the intent only for a claim.
func TestOwnerPayoutApprovalRaces(t *testing.T) {
	ctx := context.Background()
	payoutDefaults(t)
	f := newPayoutFixture(t)
	key := payerKey(t, service.OwnerPayoutNetworkArbitrum, payoutTestPayer)
	store := payout.NewStore(integrationDB)
	payerKeyArg := payout.PayerKey{Network: payout.NetworkArbitrum, KeyVersion: key, Address: payoutTestPayer}
	claim := func(id int64) error {
		r, err := store.Request(ctx, id)
		if err != nil {
			return err
		}
		if r.Status != payout.StatusQueued {
			return payout.ErrBusy
		}
		_, intent, err := store.Claim(ctx, payout.ClaimInput{Request: *r, Key: payerKeyArg, NonceLatest: 100, NoncePending: 100, NonceFinalized: 100})
		if err != nil {
			return err
		}
		// Release the claim and the network slot for the next round (no
		// attempt was signed: the intent is voided, the nonce reusable).
		return store.VoidClaim(ctx, id, intent.ClaimVersion, "test")
	}
	for round := 0; round < 12; round++ {
		s := payoutOwner(t, f, "300")
		rec, err := newPayoutRepo().CreatePayoutRequest(ctx, payoutInput(s.owner, "250"))
		require.NoError(t, err)
		if round%3 == 2 {
			approvePending(t, rec.ID) // the claim can win from here
		}
		errs := runConcurrently(4, func(i int) error {
			switch i {
			case 0:
				_, err := decide(rec.ID, 1, service.OwnerPayoutDecisionApproved, nil)
				return err
			case 1:
				_, err := decide(rec.ID, 1, service.OwnerPayoutDecisionRejected, nil)
				return err
			case 2:
				_, err := newPayoutRepo().CancelPayoutRequest(ctx, s.owner, rec.ID)
				return err
			default:
				return claim(rec.ID)
			}
		})
		// Every call ends with success or a business refusal, never a
		// database error (deadlock, aborted transaction).
		allowed := []error{service.ErrOwnerPayoutDecisionConflict, service.ErrOwnerPayoutNotPendingApproval, service.ErrOwnerPayoutNotCancellable, payout.ErrBusy}
		for i, err := range errs {
			if err == nil {
				continue
			}
			ok := false
			for _, a := range allowed {
				ok = ok || errors.Is(err, a)
			}
			require.True(t, ok, "round %d call %d: %v", round, i, err)
		}
		status := requestStatus(t, rec.ID)
		var decision *string
		require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT approval_decision FROM owner_payout_requests WHERE id = $1`, rec.ID).Scan(&decision))
		payouts, refunds, intents := payoutLedgerCounts(t, s.owner)
		require.Equal(t, 1, payouts, "round %d", round)
		b := payoutBalances(t, s.owner)
		switch status {
		case service.OwnerPayoutStatusCancelled:
			require.Equal(t, 1, refunds, "round %d: refunded exactly once", round)
			require.True(t, b.Available.Equal(dec(t, "300")), "round %d", round)
		case service.OwnerPayoutStatusQueued:
			require.Zero(t, refunds, "round %d", round)
			require.True(t, b.Available.Equal(dec(t, "50")), "round %d", round)
			require.NotNil(t, decision)
			require.Equal(t, service.OwnerPayoutDecisionApproved, *decision)
		default:
			t.Fatalf("round %d: unexpected status %s (errs %v)", round, status, errs)
		}
		// Approve and reject never both succeed as first decisions.
		if errs[0] == nil && errs[1] == nil {
			t.Fatalf("round %d: both decisions succeeded", round)
		}
		if errs[1] == nil {
			require.Equal(t, service.OwnerPayoutDecisionRejected, *decision)
		}
		if errs[3] == nil {
			require.Equal(t, 1, intents, "round %d: the claim made one intent", round)
		} else {
			require.Zero(t, intents, "round %d: no intent without a claim", round)
		}
	}
}

// A payer built before migration 145 reads queued rows only (its query was
// `status = 'queued'`) and claims with `WHERE id = $1 AND status = 'queued'`;
// both are run verbatim here against a pending request. Its scan of
// quota_day::text into a Go string would also fail on any row created
// from now on (NULL quota day), and its quota bookkeeping (claimed_quota_day
// / quota_state) is refused by the guard: it can never pay a new row.
func TestOwnerPayoutOldPayerNeverClaimsPending(t *testing.T) {
	ctx := context.Background()
	payoutDefaults(t)
	f := newPayoutFixture(t)
	key := payerKey(t, service.OwnerPayoutNetworkArbitrum, payoutTestPayer)
	s := payoutOwner(t, f, "500")
	rec, err := newPayoutRepo().CreatePayoutRequest(ctx, payoutInput(s.owner, "250"))
	require.NoError(t, err)

	rows, err := integrationDB.QueryContext(ctx, `SELECT id FROM owner_payout_requests
		WHERE network = $1 AND status = 'queued' ORDER BY id LIMIT $2`, "arbitrum-one", 100)
	require.NoError(t, err)
	for rows.Next() {
		var id int64
		require.NoError(t, rows.Scan(&id))
		require.NotEqual(t, rec.ID, id, "the old candidate query never returns a pending request")
	}
	require.NoError(t, rows.Close())
	res, err := integrationDB.ExecContext(ctx, `UPDATE owner_payout_requests
		SET status = 'reserved', claim_version = claim_version + 1, intent_version = intent_version + 1,
			payer_address = $2, key_version = $3, reserved_at = clock_timestamp(), status_reason = NULL
		WHERE id = $1 AND status = 'queued'`, rec.ID, payoutTestPayer, key)
	require.NoError(t, err)
	n, err := res.RowsAffected()
	require.NoError(t, err)
	require.Zero(t, n, "the old claim update matches nothing")
	var quotaText *string
	require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT quota_day::text FROM owner_payout_requests WHERE id = $1`, rec.ID).Scan(&quotaText))
	require.Nil(t, quotaText, "an old payer's string scan of it fails")

	// After the approval the old claim would match, but the old payer then
	// writes the quota columns in the same transaction: refused.
	approvePending(t, rec.ID)
	tx, err := integrationDB.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(ctx, `UPDATE owner_payout_requests SET status = 'reserved', claim_version = claim_version + 1,
		intent_version = intent_version + 1, payer_address = $2, key_version = $3, reserved_at = clock_timestamp()
		WHERE id = $1 AND status = 'queued'`, rec.ID, payoutTestPayer, key)
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, `UPDATE owner_payout_requests SET quota_state = 'claimed', claimed_quota_day = CURRENT_DATE WHERE id = $1`, rec.ID)
	requirePQCodeOf(t, err, "23001", "the retired quota is frozen")
}
