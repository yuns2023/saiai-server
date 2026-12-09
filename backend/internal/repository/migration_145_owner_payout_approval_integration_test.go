//go:build integration

package repository

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/payout"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/migrations"
)

// migrationsBefore serves the embedded migrations whose file name sorts
// before `before` (a database as it was before that migration).
type migrationsBefore struct {
	fs.FS
	before string
}

func (m migrationsBefore) ReadDir(name string) ([]fs.DirEntry, error) {
	all, err := fs.ReadDir(m.FS, name)
	if err != nil {
		return nil, err
	}
	var out []fs.DirEntry
	for _, e := range all {
		if e.Name() < m.before {
			out = append(out, e)
		}
	}
	return out, nil
}

func (m migrationsBefore) Glob(pattern string) ([]string, error) {
	all, err := fs.Glob(m.FS, pattern)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, n := range all {
		if n < m.before {
			out = append(out, n)
		}
	}
	return out, nil
}

// Migration 145 on a database that already holds payout rows of the
// previous shape (quota day reserved / claimed / released): it applies on
// PostgreSQL 18, keeps those rows valid, and the new code reads, cancels and
// pays them (they are never routed to approval).
func TestMigration145OnExistingPayoutRows(t *testing.T) {
	ctx := context.Background()
	name := "m145_" + strings.ReplaceAll(uuid.NewString()[:8], "-", "")
	_, err := integrationDB.ExecContext(ctx, `CREATE DATABASE `+name)
	require.NoError(t, err)
	u, err := url.Parse(integrationPostgresDSN)
	require.NoError(t, err)
	u.Path = "/" + name
	db, err := sql.Open("postgres", u.String())
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = db.Close()
		_, _ = integrationDB.ExecContext(context.Background(), `DROP DATABASE IF EXISTS `+name+` WITH (FORCE)`)
	})

	require.NoError(t, applyMigrationsFS(ctx, db, migrationsBefore{FS: migrations.FS, before: "145_"}))
	var has145 bool
	require.NoError(t, db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.columns
		WHERE table_name = 'owner_payout_requests' AND column_name = 'approval_threshold_cents_at_create')`).Scan(&has145))
	require.False(t, has145)

	exec := func(q string, args ...any) {
		t.Helper()
		_, err := db.ExecContext(ctx, q, args...)
		require.NoError(t, err, q)
	}
	const payer = "0x00000000000000000000000000000000000000a1"
	exec(`INSERT INTO owner_payout_payer_keys (network, key_version, public_key) VALUES ('arbitrum-one', 1, $1)`, payer)
	exec(`INSERT INTO owner_payout_chain_state (network, signing_paused, payouts_enabled) VALUES ('arbitrum-one', FALSE, TRUE)`)
	exec(`INSERT INTO owner_payout_evm_senders (chain_id, sender, next_nonce) VALUES (42161, $1, 7)`, payer)
	exec(`INSERT INTO settings (key, value) VALUES ('owner_payout_enabled', 'true'), ('owner_payout_max_usd', '200'), ('owner_payout_daily_cap_usd', '300')`)

	// Three requests created by the previous server (its exact insert and
	// quota reservation): one stays queued, one is cancelled the old way
	// (quota released), one is claimed the old way (quota claimed).
	legacy := func(cents int64) (owner, id int64) {
		t.Helper()
		require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO users (email, password_hash) VALUES ($1, 'TEST_ONLY') RETURNING id`,
			"m145-"+uuid.NewString()+"@example.invalid").Scan(&owner))
		var dest int64
		require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO owner_payout_destinations (user_id, network, asset, address, created_at, usable_at)
			VALUES ($1, 'arbitrum-one', 'USDC', $2, clock_timestamp(), clock_timestamp()) RETURNING id`, owner, payoutTestEVMAddress).Scan(&dest))
		tx, err := db.BeginTx(ctx, nil)
		require.NoError(t, err)
		_, err = tx.ExecContext(ctx, "SET LOCAL session_replication_role = replica")
		require.NoError(t, err)
		_, err = tx.ExecContext(ctx, `UPDATE owner_payout_destinations SET created_at = created_at - INTERVAL '2 days',
			usable_at = usable_at - INTERVAL '2 days' WHERE id = $1`, dest)
		require.NoError(t, err)
		require.NoError(t, tx.Commit())
		tx, err = db.BeginTx(ctx, nil)
		require.NoError(t, err)
		defer func() { _ = tx.Rollback() }()
		var entry int64
		amount := service.OwnerPayoutCentsDecimal(cents).String()
		require.NoError(t, tx.QueryRowContext(ctx, `INSERT INTO owner_earning_entries (owner_user_id, kind, amount) VALUES ($1, 'payout', -($2::numeric)) RETURNING id`,
			owner, amount).Scan(&entry))
		var day string
		require.NoError(t, tx.QueryRowContext(ctx, `SELECT (now() AT TIME ZONE 'UTC')::date::text`).Scan(&day))
		_, err = tx.ExecContext(ctx, `INSERT INTO owner_payout_daily_quota (day) VALUES ($1::date) ON CONFLICT (day) DO NOTHING`, day)
		require.NoError(t, err)
		_, err = tx.ExecContext(ctx, `UPDATE owner_payout_daily_quota SET committed_cents = committed_cents + $2 WHERE day = $1::date`, day, cents)
		require.NoError(t, err)
		require.NoError(t, tx.QueryRowContext(ctx, `INSERT INTO owner_payout_requests (owner_user_id, request_id, requested_amount, destination_id, network, asset,
				asset_contract, address, token_account, amount_cents, amount_units, amount, quota_day, payout_entry_id, created_at, updated_at)
			VALUES ($1, $2, $3, $4, 'arbitrum-one', 'USDC', '0xaf88d065e77c8cc2239327c5edb3a432268e5831', $5, NULL, $6, $7, $8::numeric, $9::date, $10, now(), now())
			RETURNING id`, owner, uuid.NewString(), fmt.Sprint(cents), dest, payoutTestEVMAddress, cents, cents*10000, amount, day, entry).Scan(&id))
		require.NoError(t, tx.Commit())
		return owner, id
	}
	queuedOwner, queuedID := legacy(1500)
	cancelledOwner, cancelledID := legacy(2000)
	_, claimedID := legacy(2500)
	// The old cancel.
	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	var refund int64
	require.NoError(t, tx.QueryRowContext(ctx, `INSERT INTO owner_earning_entries (owner_user_id, kind, amount, reverses_entry_id)
		SELECT owner_user_id, 'payout_refund', amount, payout_entry_id FROM owner_payout_requests WHERE id = $1 RETURNING id`, cancelledID).Scan(&refund))
	_, err = tx.ExecContext(ctx, `UPDATE owner_payout_requests SET status = 'cancelled', refund_entry_id = $2, quota_state = 'released',
		cancelled_at = clock_timestamp() WHERE id = $1`, cancelledID, refund)
	require.NoError(t, err)
	require.NoError(t, tx.Commit())
	// The old claim (no intent yet: the payer could still void it).
	exec(`UPDATE owner_payout_requests SET status = 'reserved', claim_version = 1, intent_version = 1, payer_address = $2, key_version = 1,
		reserved_at = clock_timestamp(), quota_state = 'claimed', claimed_quota_day = quota_day WHERE id = $1`, claimedID, payer)

	// Migration 145 (and any later file) over these rows.
	require.NoError(t, applyMigrationsFS(ctx, db, migrations.FS))
	var nullable string
	var def sql.NullString
	require.NoError(t, db.QueryRowContext(ctx, `SELECT is_nullable, column_default FROM information_schema.columns
		WHERE table_name = 'owner_payout_requests' AND column_name = 'quota_state'`).Scan(&nullable, &def))
	require.Equal(t, "YES", nullable)
	require.False(t, def.Valid, "no default: new rows carry no quota")
	for _, c := range []string{"owner_payout_requests_status_check", "owner_payout_requests_quota_check", "owner_payout_requests_approval_check"} {
		var valid bool
		require.NoError(t, db.QueryRowContext(ctx, `SELECT convalidated FROM pg_constraint WHERE conname = $1`, c).Scan(&valid), c)
		require.True(t, valid, c)
	}
	var idxDef string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT pg_get_indexdef(i.indexrelid) FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
		WHERE c.relname = 'owner_payout_requests_open_key' AND i.indisvalid AND i.indisunique`).Scan(&idxDef))
	require.Contains(t, idxDef, "pending_approval")

	// The new code over the old rows.
	repo := &ownerPayoutRepository{db: db}
	rows, err := repo.ListPayoutRequests(ctx, service.OwnerPayoutRequestQuery{Limit: 10})
	require.NoError(t, err)
	require.Len(t, rows, 3)
	for _, r := range rows {
		require.Nil(t, r.ApprovalThresholdAtCreate, "never routed to approval")
	}
	_, err = repo.DecidePayoutRequest(ctx, service.OwnerPayoutDecisionInput{AdminUserID: 1, RequestID: queuedID, Decision: service.OwnerPayoutDecisionApproved})
	require.ErrorIs(t, err, service.ErrOwnerPayoutNotPendingApproval)
	cancelled, err := repo.CancelPayoutRequest(ctx, queuedOwner, queuedID)
	require.NoError(t, err)
	require.Equal(t, service.OwnerPayoutStatusCancelled, cancelled.Status)
	again, err := repo.CancelPayoutRequest(ctx, cancelledOwner, cancelledID)
	require.NoError(t, err)
	require.True(t, again.Replayed)

	// The payer voids the old claim and claims it again, quota untouched.
	store := payout.NewStore(db)
	r, err := store.Request(ctx, claimedID)
	require.NoError(t, err)
	require.NoError(t, store.VoidClaim(ctx, claimedID, r.ClaimVersion, "test"))
	r, err = store.Request(ctx, claimedID)
	require.NoError(t, err)
	_, _, err = store.Claim(ctx, payout.ClaimInput{Request: *r, Key: payout.PayerKey{Network: payout.NetworkArbitrum, Address: payer, KeyVersion: 1},
		NonceLatest: 7, NoncePending: 7, NonceFinalized: 7})
	require.NoError(t, err)
	var state string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT quota_state FROM owner_payout_requests WHERE id = $1`, claimedID).Scan(&state))
	require.Equal(t, "claimed", state, "frozen as it was")

	// A request created now carries the snapshot and no quota.
	owner, _ := legacyOwnerWithEarnings(t, db, "300")
	rec, err := repo.CreatePayoutRequest(ctx, service.OwnerPayoutCreateInput{OwnerUserID: owner, RequestID: uuid.NewString(),
		Network: service.OwnerPayoutNetworkArbitrum, Asset: "USDC", Amount: service.OwnerPayoutAmount{Cents: 25000}, ExpectedDestinationID: destOf(t, db, owner)})
	require.NoError(t, err)
	require.Equal(t, service.OwnerPayoutStatusPendingApproval, rec.Status, "default threshold $200")
}

// legacyOwnerWithEarnings: a user with matured earnings and a usable
// Arbitrum USDC destination, written directly (the fixture helpers use the
// shared database).
func legacyOwnerWithEarnings(t *testing.T, db *sql.DB, amount string) (int64, int64) {
	t.Helper()
	ctx := context.Background()
	var owner int64
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO users (email, password_hash) VALUES ($1, 'TEST_ONLY') RETURNING id`,
		"m145-"+uuid.NewString()+"@example.invalid").Scan(&owner))
	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(ctx, "SET LOCAL session_replication_role = replica")
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, `INSERT INTO owner_earning_entries (owner_user_id, kind, amount, settlement_event_id, available_at)
		VALUES ($1, 'accrue', $2::numeric, 0, $3)`, owner, amount, time.Now().Add(-time.Hour))
	require.NoError(t, err)
	var dest int64
	require.NoError(t, tx.QueryRowContext(ctx, `INSERT INTO owner_payout_destinations (user_id, network, asset, address, created_at, usable_at)
		VALUES ($1, 'arbitrum-one', 'USDC', $2, now() - INTERVAL '2 days', now() - INTERVAL '1 day') RETURNING id`, owner, payoutTestEVMAddress).Scan(&dest))
	require.NoError(t, tx.Commit())
	return owner, dest
}

func destOf(t *testing.T, db *sql.DB, owner int64) int64 {
	t.Helper()
	var id int64
	require.NoError(t, db.QueryRowContext(context.Background(), `SELECT id FROM owner_payout_destinations WHERE user_id = $1 AND revoked_at IS NULL`, owner).Scan(&id))
	return id
}
