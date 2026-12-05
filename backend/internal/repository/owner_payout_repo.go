package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/shopspring/decimal"
)

// Owner payouts (BE-1). See service/market_payouts.go and migration 141.
//
// Lock order (every writer, see migration 141): owner_earning_wallets row →
// owner_payout_destinations / owner_payout_requests rows of that owner →
// owner_payout_intents row → owner_payout_chain_state row →
// owner_payout_evm_senders row → owner_payout_daily_quota rows (ascending
// date). Create, cancel and every destination change hold the owner's
// wallet lock, so a destination cannot be revoked or replaced while a
// request reads it. A path that updates an intent locks its request row
// first (SELECT ... FOR UPDATE); the guard triggers re-lock it as a
// backstop.

type ownerPayoutRepository struct {
	db *sql.DB
}

func NewOwnerPayoutRepository(sqlDB *sql.DB) service.OwnerPayoutRepository {
	return &ownerPayoutRepository{db: sqlDB}
}

const ownerPayoutDestinationColumns = `id, user_id, network, asset, address, token_account, created_at, usable_at, revoked_at`

func scanOwnerPayoutDestination(scan func(...any) error) (service.OwnerPayoutDestination, error) {
	var d service.OwnerPayoutDestination
	var tokenAccount sql.NullString
	var revokedAt sql.NullTime
	if err := scan(&d.ID, &d.UserID, &d.Network, &d.Asset, &d.Address, &tokenAccount, &d.CreatedAt, &d.UsableAt, &revokedAt); err != nil {
		return d, err
	}
	d.TokenAccount = nullStringPtr(tokenAccount)
	if revokedAt.Valid {
		v := revokedAt.Time
		d.RevokedAt = &v
	}
	return d, nil
}

func (r *ownerPayoutRepository) CurrentDestinations(ctx context.Context, userID int64) ([]service.OwnerPayoutDestination, time.Time, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, time.Time{}, err
	}
	defer func() { _ = tx.Rollback() }()
	var now time.Time
	if err := tx.QueryRowContext(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
		return nil, time.Time{}, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT `+ownerPayoutDestinationColumns+`
		FROM owner_payout_destinations WHERE user_id = $1 AND revoked_at IS NULL ORDER BY network, asset`, userID)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer func() { _ = rows.Close() }()
	out := []service.OwnerPayoutDestination{}
	for rows.Next() {
		d, err := scanOwnerPayoutDestination(rows.Scan)
		if err != nil {
			return nil, time.Time{}, err
		}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, time.Time{}, err
	}
	return out, now, nil
}

// revokeCurrentDestinationTx revokes the unrevoked version of (user,
// network, asset), if any (the trigger stamps revoked_at).
func revokeCurrentDestinationTx(ctx context.Context, tx *sql.Tx, userID int64, network, asset string) (*service.OwnerPayoutDestination, error) {
	d, err := scanOwnerPayoutDestination(tx.QueryRowContext(ctx, `
		UPDATE owner_payout_destinations SET revoked_at = clock_timestamp()
		WHERE user_id = $1 AND network = $2 AND asset = $3 AND revoked_at IS NULL
		RETURNING `+ownerPayoutDestinationColumns, userID, network, asset).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &d, nil
}

// SetDestination: wallet lock → revoke the current version → insert the new
// version (created_at / usable_at stamped by the trigger), one transaction.
// Re-adding the same address is a new version with a new cooldown.
func (r *ownerPayoutRepository) SetDestination(ctx context.Context, in service.OwnerPayoutDestinationInput) (*service.OwnerPayoutDestination, *service.OwnerPayoutDestination, error) {
	tx, err := r.db.BeginTx(ctx, walletTxOptions)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := lockOwnerWalletsTx(ctx, tx, []int64{in.UserID}); err != nil {
		return nil, nil, err
	}
	if payer, err := isPayerKeyTx(ctx, tx, in.Network, in.Address); err != nil {
		return nil, nil, err
	} else if payer {
		return nil, nil, service.ErrOwnerPayoutAddressForbidden
	}
	previous, err := revokeCurrentDestinationTx(ctx, tx, in.UserID, in.Network, in.Asset)
	if err != nil {
		return nil, nil, err
	}
	created, err := scanOwnerPayoutDestination(tx.QueryRowContext(ctx, `
		INSERT INTO owner_payout_destinations (user_id, network, asset, address, token_account, created_at, usable_at)
		VALUES ($1, $2, $3, $4, $5, clock_timestamp(), clock_timestamp() + INTERVAL '24 hours')
		RETURNING `+ownerPayoutDestinationColumns, in.UserID, in.Network, in.Asset, in.Address, nullableStringPtr(in.TokenAccount)).Scan)
	if err != nil {
		return nil, nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, err
	}
	return &created, previous, nil
}

// isPayerKeyTx: the address is a payer public key of the network (any key
// version, retired included; EVM hex case-insensitively, Solana base58
// exactly — the same SQL function the guard triggers use).
func isPayerKeyTx(ctx context.Context, tx *sql.Tx, network, address string) (bool, error) {
	var found bool
	err := tx.QueryRowContext(ctx, `SELECT owner_payout_is_payer_key($1, $2)`, network, address).Scan(&found)
	return found, err
}

// isConstraintError: a database error raised for the named constraint
// (CHECK or a guard trigger raising with CONSTRAINT = name).
func isConstraintError(err error, constraint string) bool {
	var pqErr *pq.Error
	return errors.As(err, &pqErr) && pqErr.Constraint == constraint
}

func nullableStringPtr(v *string) any {
	if v == nil {
		return nil
	}
	return *v
}

// RevokeDestination: wallet lock → revoke the current version of (user,
// network, asset) only if it is expectedID. No current version, or another
// one (replaced since the owner saw it), revokes nothing:
// ErrOwnerPayoutDestChanged.
func (r *ownerPayoutRepository) RevokeDestination(ctx context.Context, userID int64, network, asset string, expectedID int64) (*service.OwnerPayoutDestination, error) {
	if expectedID <= 0 {
		return nil, service.ErrOwnerPayoutDestChanged
	}
	tx, err := r.db.BeginTx(ctx, walletTxOptions)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := lockOwnerWalletsTx(ctx, tx, []int64{userID}); err != nil {
		return nil, err
	}
	d, err := scanOwnerPayoutDestination(tx.QueryRowContext(ctx, `
		UPDATE owner_payout_destinations SET revoked_at = clock_timestamp()
		WHERE user_id = $1 AND network = $2 AND asset = $3 AND revoked_at IS NULL AND id = $4
		RETURNING `+ownerPayoutDestinationColumns, userID, network, asset, expectedID).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, service.ErrOwnerPayoutDestChanged
	}
	if err != nil {
		return nil, err
	}
	revoked := &d
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return revoked, nil
}

// CurrentDestination returns the unrevoked version and the database time
// of the read (for a usability check by the database clock).
func (r *ownerPayoutRepository) CurrentDestination(ctx context.Context, userID int64, network, asset string) (*service.OwnerPayoutDestination, time.Time, error) {
	row := r.db.QueryRowContext(ctx, `SELECT `+ownerPayoutDestinationColumns+`, clock_timestamp()
		FROM owner_payout_destinations WHERE user_id = $1 AND network = $2 AND asset = $3 AND revoked_at IS NULL`,
		userID, network, asset)
	var now time.Time
	d, err := scanOwnerPayoutDestination(func(dest ...any) error { return row.Scan(append(dest, &now)...) })
	if errors.Is(err, sql.ErrNoRows) {
		return nil, time.Time{}, service.ErrOwnerPayoutNoDestination
	}
	if err != nil {
		return nil, time.Time{}, err
	}
	return &d, now, nil
}

func (r *ownerPayoutRepository) GetPayoutRequestByKey(ctx context.Context, ownerUserID int64, requestID string) (*service.OwnerPayoutRequest, error) {
	p, err := scanOwnerPayoutRequest(r.db.QueryRowContext(ctx, `SELECT `+ownerPayoutRequestColumns+ownerPayoutRequestFrom+`
		WHERE r.owner_user_id = $1 AND r.request_id = $2`, ownerUserID, requestID).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, service.ErrOwnerPayoutNotFound
	}
	return p, err
}

// UpdatePayoutSettings writes the settings rows in one READ COMMITTED
// transaction:
//  1. create the owner_payout_enabled row with the code default 'false' if
//     missing (so the next statement always has a row to lock; concurrent
//     first writers queue on its unique key) and lock it FOR UPDATE;
//  2. write the given keys in sorted key order (no lock-order deadlock
//     between two writers);
//  3. mirror the switch into every chain state row (payouts_enabled) and,
//     when it changed, bump every state_version (a stale signer's
//     authorization no longer matches).
func (r *ownerPayoutRepository) UpdatePayoutSettings(ctx context.Context, values map[string]string) error {
	tx, err := r.db.BeginTx(ctx, walletTxOptions)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT INTO settings (key, value, updated_at) VALUES ($1, 'false', NOW())
		ON CONFLICT (key) DO NOTHING`, service.SettingKeyOwnerPayoutEnabled); err != nil {
		return err
	}
	var old string
	if err := tx.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = $1 FOR UPDATE`, service.SettingKeyOwnerPayoutEnabled).Scan(&old); err != nil {
		return err
	}
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if _, err := tx.ExecContext(ctx, `INSERT INTO settings (key, value, updated_at) VALUES ($1, $2, NOW())
			ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = EXCLUDED.updated_at`, k, values[k]); err != nil {
			return err
		}
	}
	if next, ok := values[service.SettingKeyOwnerPayoutEnabled]; ok {
		enabled := next == "true"
		if _, err := tx.ExecContext(ctx, `UPDATE owner_payout_chain_state
			SET payouts_enabled = $1,
				state_version = state_version + CASE WHEN $2 THEN 1 ELSE 0 END,
				updated_at = clock_timestamp()`, enabled, (old == "true") != enabled); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ListDestinationVersions pages address versions with the owner's email
// (admin; ” when the user row is gone).
func (r *ownerPayoutRepository) ListDestinationVersions(ctx context.Context, q service.OwnerPayoutDestinationQuery) ([]service.OwnerPayoutDestination, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT d.id, d.user_id, d.network, d.asset, d.address, d.token_account, d.created_at, d.usable_at, d.revoked_at,
			COALESCE(u.email, '')
		FROM owner_payout_destinations d LEFT JOIN users u ON u.id = d.user_id
		WHERE ($1::bigint = 0 OR d.user_id = $1) AND ($2::bigint = 0 OR d.id < $2)
		ORDER BY d.id DESC LIMIT $3`, q.OwnerUserID, q.BeforeID, q.Limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []service.OwnerPayoutDestination{}
	for rows.Next() {
		var email string
		d, err := scanOwnerPayoutDestination(func(dest ...any) error { return rows.Scan(append(dest, &email)...) })
		if err != nil {
			return nil, err
		}
		d.OwnerEmail = email
		out = append(out, d)
	}
	return out, rows.Err()
}

const ownerPayoutRequestColumns = `r.id, r.owner_user_id, COALESCE(u.email, ''), r.request_id, r.requested_amount, r.destination_id,
	r.network, r.asset, r.asset_contract, r.address, r.token_account, r.amount_cents, r.amount_units, r.amount::text,
	r.status, r.intent_version, r.claim_version, r.payer_address, r.key_version,
	to_char(r.quota_day, 'YYYY-MM-DD'), to_char(r.claimed_quota_day, 'YYYY-MM-DD'), r.quota_state,
	r.payout_entry_id, r.refund_entry_id, r.final_tx_id, r.fee_native_units::text, r.fee_asset, r.fee_usd::text,
	r.status_reason, r.created_at, r.updated_at, r.paid_at, r.refunded_at, r.cancelled_at`

const ownerPayoutRequestFrom = ` FROM owner_payout_requests r LEFT JOIN users u ON u.id = r.owner_user_id`

func scanOwnerPayoutRequest(scan func(...any) error) (*service.OwnerPayoutRequest, error) {
	var p service.OwnerPayoutRequest
	var amount string
	var tokenAccount, payer, finalTx, feeUnits, feeAsset, feeUSD, reason, claimedDay sql.NullString
	var keyVersion sql.NullInt32
	var refundID sql.NullInt64
	var paidAt, refundedAt, cancelledAt sql.NullTime
	if err := scan(&p.ID, &p.OwnerUserID, &p.OwnerEmail, &p.RequestID, &p.RequestedAmount, &p.DestinationID,
		&p.Network, &p.Asset, &p.AssetContract, &p.Address, &tokenAccount, &p.AmountCents, &p.AmountUnits, &amount,
		&p.Status, &p.IntentVersion, &p.ClaimVersion, &payer, &keyVersion, &p.QuotaDay, &claimedDay, &p.QuotaState,
		&p.PayoutEntryID, &refundID, &finalTx, &feeUnits, &feeAsset, &feeUSD,
		&reason, &p.CreatedAt, &p.UpdatedAt, &paidAt, &refundedAt, &cancelledAt); err != nil {
		return nil, err
	}
	d, err := decimal.NewFromString(amount)
	if err != nil {
		return nil, fmt.Errorf("parse payout amount: %w", err)
	}
	p.Amount = d
	p.AmountText = service.OwnerPayoutCentsDecimal(p.AmountCents).StringFixed(2)
	p.TokenAccount = nullStringPtr(tokenAccount)
	p.PayerAddress = nullStringPtr(payer)
	if keyVersion.Valid {
		v := int(keyVersion.Int32)
		p.KeyVersion = &v
	}
	p.RefundEntryID = nullInt64Ptr(refundID)
	p.FinalTxID = nullStringPtr(finalTx)
	p.FeeNativeUnits = nullStringPtr(feeUnits)
	p.FeeAsset = nullStringPtr(feeAsset)
	p.FeeUSD = nullStringPtr(feeUSD)
	p.StatusReason = nullStringPtr(reason)
	p.ClaimedQuotaDay = nullStringPtr(claimedDay)
	for _, f := range []struct {
		src sql.NullTime
		dst **time.Time
	}{{paidAt, &p.PaidAt}, {refundedAt, &p.RefundedAt}, {cancelledAt, &p.CancelledAt}} {
		if f.src.Valid {
			v := f.src.Time
			*f.dst = &v
		}
	}
	return &p, nil
}

func getOwnerPayoutRequestTx(ctx context.Context, tx *sql.Tx, where string, args ...any) (*service.OwnerPayoutRequest, error) {
	return scanOwnerPayoutRequest(tx.QueryRowContext(ctx, `SELECT `+ownerPayoutRequestColumns+ownerPayoutRequestFrom+` WHERE `+where, args...).Scan)
}

func (r *ownerPayoutRepository) ListPayoutRequests(ctx context.Context, q service.OwnerPayoutRequestQuery) ([]service.OwnerPayoutRequest, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+ownerPayoutRequestColumns+ownerPayoutRequestFrom+`
		WHERE ($1::bigint = 0 OR r.owner_user_id = $1) AND ($2::text = '' OR r.status = $2) AND ($3::bigint = 0 OR r.id < $3)
		ORDER BY r.id DESC LIMIT $4`, q.OwnerUserID, q.Status, q.BeforeID, q.Limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []service.OwnerPayoutRequest{}
	for rows.Next() {
		p, err := scanOwnerPayoutRequest(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

// loadOwnerPayoutSettingsTx reads the payout settings on the transaction.
func loadOwnerPayoutSettingsTx(ctx context.Context, q sqlQueryer) (service.OwnerPayoutSettings, error) {
	rows, err := q.QueryContext(ctx, `SELECT key, value FROM settings WHERE key = ANY($1)`, pq.Array(service.OwnerPayoutSettingKeys()))
	if err != nil {
		return service.OwnerPayoutSettings{}, err
	}
	defer func() { _ = rows.Close() }()
	values := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return service.OwnerPayoutSettings{}, err
		}
		values[k] = v
	}
	if err := rows.Err(); err != nil {
		return service.OwnerPayoutSettings{}, err
	}
	return service.ParseOwnerPayoutSettings(values), nil
}

// CreatePayoutRequest: wallet lock → t → idempotency → settings → amount →
// min / max → available → owner active → destination → open request →
// daily quota → payout entry + request, one READ COMMITTED transaction.
func (r *ownerPayoutRepository) CreatePayoutRequest(ctx context.Context, in service.OwnerPayoutCreateInput) (*service.OwnerPayoutRequest, error) {
	tx, err := r.db.BeginTx(ctx, walletTxOptions)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	t, err := lockOwnerWalletsTx(ctx, tx, []int64{in.OwnerUserID})
	if err != nil {
		return nil, err
	}

	// Idempotency first: a retry of a committed request returns it whatever
	// changed since (balance, settings, destination, status).
	requested := in.Amount.Requested()
	existing, err := getOwnerPayoutRequestTx(ctx, tx, `r.owner_user_id = $1 AND r.request_id = $2`, in.OwnerUserID, in.RequestID)
	if err == nil {
		if !in.SamePayload(existing) {
			return nil, service.ErrOwnerPayoutConflict
		}
		existing.Replayed = true
		return existing, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}

	settings, err := loadOwnerPayoutSettingsTx(ctx, tx)
	if err != nil {
		return nil, err
	}
	balances, err := ownerEarningBalancesAt(ctx, tx, in.OwnerUserID, t)
	if err != nil {
		return nil, err
	}
	cents := in.Amount.Cents
	if in.Amount.All {
		cents = service.OwnerPayoutFloorCents(balances.Available)
	}
	if minCents := service.OwnerPayoutCents(settings.MinUSD); cents < minCents {
		return nil, service.ErrOwnerPayoutBelowMinimum.WithMetadata(map[string]string{"min_usd": settings.MinUSD.StringFixed(2)})
	}
	if maxCents := service.OwnerPayoutCents(settings.MaxUSD); cents > maxCents {
		return nil, service.ErrOwnerPayoutAboveMaximum.WithMetadata(map[string]string{"max_usd": settings.MaxUSD.StringFixed(2)})
	}
	amount := service.OwnerPayoutCentsDecimal(cents)
	if amount.GreaterThan(balances.Available) {
		return nil, service.ErrOwnerPayoutInsufficient.WithMetadata(map[string]string{"available": balances.Available.String()})
	}

	var status string
	err = tx.QueryRowContext(ctx, `SELECT status FROM users WHERE id = $1 AND deleted_at IS NULL`, in.OwnerUserID).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, service.ErrOwnerPayoutOwnerDisabled
	}
	if err != nil {
		return nil, err
	}
	if status != service.StatusActive {
		return nil, service.ErrOwnerPayoutOwnerDisabled
	}

	// The expected version (the one the owner confirmed and the service
	// checked; Solana: wallet + ATA on chain) must be the current usable
	// version of (owner, network, asset). None, another one (replaced or
	// revoked meanwhile) or one still cooling is DESTINATION_CHANGED.
	dest, err := scanOwnerPayoutDestination(tx.QueryRowContext(ctx, `SELECT `+ownerPayoutDestinationColumns+`
		FROM owner_payout_destinations WHERE user_id = $1 AND network = $2 AND asset = $3 AND revoked_at IS NULL`,
		in.OwnerUserID, in.Network, in.Asset).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, service.ErrOwnerPayoutDestChanged
	}
	if err != nil {
		return nil, err
	}
	if in.ExpectedDestinationID <= 0 || dest.ID != in.ExpectedDestinationID || dest.UsableAt.After(t) {
		return nil, service.ErrOwnerPayoutDestChanged
	}
	// A payer key may have been installed after the address was set.
	if payer, err := isPayerKeyTx(ctx, tx, dest.Network, dest.Address); err != nil {
		return nil, err
	} else if payer {
		return nil, service.ErrOwnerPayoutAddressForbidden
	}

	var open bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM owner_payout_requests
		WHERE owner_user_id = $1 AND status IN ('queued', 'reserved', 'signed', 'confirming', 'review'))`, in.OwnerUserID).Scan(&open); err != nil {
		return nil, err
	}
	if open {
		return nil, service.ErrOwnerPayoutOpenRequest
	}

	// Site-wide daily cap: the UTC day of t, reserved in this transaction.
	day := t.UTC().Format(time.DateOnly)
	capCents := service.OwnerPayoutCents(settings.DailyCapUSD)
	if _, err := tx.ExecContext(ctx, `INSERT INTO owner_payout_daily_quota (day) VALUES ($1::date) ON CONFLICT (day) DO NOTHING`, day); err != nil {
		return nil, err
	}
	var committed int64
	err = tx.QueryRowContext(ctx, `
		UPDATE owner_payout_daily_quota SET committed_cents = committed_cents + $2, updated_at = clock_timestamp()
		WHERE day = $1::date AND committed_cents + $2 <= $3
		RETURNING committed_cents`, day, cents, capCents).Scan(&committed)
	if errors.Is(err, sql.ErrNoRows) {
		var used int64
		if qerr := tx.QueryRowContext(ctx, `SELECT committed_cents FROM owner_payout_daily_quota WHERE day = $1::date`, day).Scan(&used); qerr != nil {
			return nil, qerr
		}
		remaining := capCents - used
		if remaining < 0 {
			remaining = 0
		}
		return nil, service.ErrOwnerPayoutDailyCap.WithMetadata(map[string]string{
			"remaining_usd": service.OwnerPayoutCentsDecimal(remaining).StringFixed(2), "day": day})
	}
	if err != nil {
		return nil, err
	}

	var entryID int64
	if err := tx.QueryRowContext(ctx, `
		INSERT INTO owner_earning_entries (owner_user_id, kind, amount) VALUES ($1, 'payout', -($2::numeric)) RETURNING id
	`, in.OwnerUserID, amount.String()).Scan(&entryID); err != nil {
		return nil, err
	}
	asset, ok := service.OwnerPayoutAsset(in.Network, in.Asset)
	if !ok {
		return nil, service.ErrOwnerPayoutInvalidAsset
	}
	var id int64
	err = tx.QueryRowContext(ctx, `
		INSERT INTO owner_payout_requests (owner_user_id, request_id, requested_amount, destination_id, network, asset,
			asset_contract, address, token_account, amount_cents, amount_units, amount, quota_day, payout_entry_id,
			created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12::numeric, $13::date, $14, $15, $15)
		RETURNING id`,
		in.OwnerUserID, in.RequestID, requested, dest.ID, dest.Network, dest.Asset,
		asset.Contract, dest.Address, nullableStringPtr(dest.TokenAccount), cents, cents*service.OwnerPayoutUnitsPerCent, amount.String(),
		day, entryID, t).Scan(&id)
	if isUniqueViolation(err, "owner_payout_requests_open_key") {
		return nil, service.ErrOwnerPayoutOpenRequest
	}
	if err != nil {
		return nil, err
	}
	rec, err := getOwnerPayoutRequestTx(ctx, tx, `r.id = $1`, id)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return rec, nil
}

// CancelPayoutRequest: wallet lock → the owner's request → refund entry →
// conditional update (status still queued; a concurrent claim makes it
// affect no row and the whole transaction rolls back) → quota release on
// the effective quota day, one transaction. Cancelling an already cancelled
// request returns it.
//
// Quota contract for the payer: while quota_state <> 'released' the amount
// is counted exactly once, on COALESCE(claimed_quota_day, quota_day). A
// claim on a later UTC day moves it (decrement the request day, increment
// the claimed day within the cap) in the claim transaction.
func (r *ownerPayoutRepository) CancelPayoutRequest(ctx context.Context, ownerUserID, requestID int64) (*service.OwnerPayoutRequest, error) {
	tx, err := r.db.BeginTx(ctx, walletTxOptions)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := lockOwnerWalletsTx(ctx, tx, []int64{ownerUserID}); err != nil {
		return nil, err
	}
	cur, err := getOwnerPayoutRequestTx(ctx, tx, `r.id = $1 AND r.owner_user_id = $2`, requestID, ownerUserID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, service.ErrOwnerPayoutNotFound
	}
	if err != nil {
		return nil, err
	}
	if cur.Status == service.OwnerPayoutStatusCancelled {
		cur.Replayed = true
		return cur, nil
	}
	if cur.Status != service.OwnerPayoutStatusQueued {
		return nil, service.ErrOwnerPayoutNotCancellable
	}
	var refundID int64
	err = tx.QueryRowContext(ctx, `
		INSERT INTO owner_earning_entries (owner_user_id, kind, amount, reverses_entry_id)
		SELECT p.owner_user_id, 'payout_refund', -p.amount, p.id
		FROM owner_earning_entries p
		WHERE p.id = $1 AND p.kind = 'payout' AND p.owner_user_id = $2
		RETURNING id`, cur.PayoutEntryID, ownerUserID).Scan(&refundID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: refund of payout entry %d", errOwnerEarningGuard, cur.PayoutEntryID)
	}
	if err != nil {
		return nil, err
	}
	// The amount is counted on the effective quota day (the claimed day if
	// the payer moved it, else the request day) until released; read it
	// from the row this update locks.
	var quotaDay string
	var cents int64
	err = tx.QueryRowContext(ctx, `
		UPDATE owner_payout_requests
		SET status = 'cancelled', refund_entry_id = $3, quota_state = 'released', cancelled_at = clock_timestamp()
		WHERE id = $1 AND owner_user_id = $2 AND status = 'queued' AND quota_state <> 'released'
		RETURNING COALESCE(claimed_quota_day, quota_day)::text, amount_cents`, requestID, ownerUserID, refundID).Scan(&quotaDay, &cents)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, service.ErrOwnerPayoutNotCancellable
	}
	if isConstraintError(err, "owner_payout_network_frozen") {
		return nil, service.ErrOwnerPayoutNetworkFrozen
	}
	if err != nil {
		return nil, err
	}
	res, err := tx.ExecContext(ctx, `
		UPDATE owner_payout_daily_quota SET committed_cents = committed_cents - $2, updated_at = clock_timestamp()
		WHERE day = $1::date AND committed_cents >= $2`, quotaDay, cents)
	if err != nil {
		return nil, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return nil, err
	}
	if n != 1 {
		return nil, fmt.Errorf("owner payout %d: daily quota %s cannot release %d cents", requestID, quotaDay, cents)
	}
	out, err := getOwnerPayoutRequestTx(ctx, tx, `r.id = $1`, requestID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return out, nil
}
