package payout

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"sync"
	"time"

	"github.com/lib/pq"
	"github.com/shopspring/decimal"
)

// Store is the payer's Postgres access. Every state change is one READ
// COMMITTED transaction that takes its row locks in the package lock order
// (see the package comment) and re-checks its preconditions under them.
type Store struct {
	db *sql.DB

	mu        sync.Mutex
	singleton *Singleton // set by AcquireSingleton; nil = not checked (tests, CLI)
}

// NewStore wraps a database handle.
func NewStore(db *sql.DB) *Store { return &Store{db: db} }

// DB exposes the handle (reconcile, tests).
func (s *Store) DB() *sql.DB { return s.db }

var txRC = &sql.TxOptions{Isolation: sql.LevelReadCommitted}

// Errors returned by the store.
var (
	// ErrGateClosed: payouts are disabled, the network is paused or frozen,
	// the payer key is not the active key, or the EVM sender is frozen.
	ErrGateClosed = errors.New("payout: signing is not authorized (disabled, paused, frozen or key changed)")
	// ErrDailyCap: the site-wide UTC daily cap has no room for the request.
	ErrDailyCap = errors.New("payout: the site-wide daily cap (UTC day) is reached")
	// ErrRefundBlocked: the request carries the permanent auto refund block.
	ErrRefundBlocked = errors.New("payout: automatic refund is blocked for this request; a person must resolve it")
	// ErrNetworkFrozen: refunds wait while the network is frozen.
	ErrNetworkFrozen = errors.New("payout: the network is frozen; refunds wait until it is reconciled")
	// ErrGasBudget: the per-network daily gas budget is used up.
	ErrGasBudget = errors.New("payout: the daily gas budget of this network is used up")
)

// ErrNonceMismatch: the allocator's next nonce differs from the chain.
type ErrNonceMismatch struct {
	DBNonce                       int64
	Latest, Pending, Finalized    uint64
	ChainAhead                    bool
	SenderRowMissing, SenderFrozn bool
}

func (e *ErrNonceMismatch) Error() string {
	if e.SenderRowMissing {
		return "payout: no EVM nonce allocator row for the payer key"
	}
	return fmt.Sprintf("payout: EVM nonce mismatch: ledger %d, chain latest %d pending %d finalized %d", e.DBNonce, e.Latest, e.Pending, e.Finalized)
}

// ---------------------------------------------------------------- reads --

const requestColumns = `id, owner_user_id, destination_id, network, asset, asset_contract, address, COALESCE(token_account, ''),
	amount_cents, amount_units, status, intent_version, claim_version, COALESCE(payer_address, ''), COALESCE(key_version, 0),
	quota_day::text, quota_state, COALESCE(claimed_quota_day::text, ''), COALESCE(status_reason, ''), created_at, updated_at,
	reserved_at, signed_at, review_at, auto_refund_blocked_at IS NOT NULL`

func scanRequest(scan func(...any) error) (*Request, error) {
	var r Request
	var reserved, signed, review sql.NullTime
	if err := scan(&r.ID, &r.OwnerUserID, &r.DestinationID, &r.Network, &r.Asset, &r.AssetContract, &r.Address, &r.TokenAccount,
		&r.AmountCents, &r.AmountUnits, &r.Status, &r.IntentVersion, &r.ClaimVersion, &r.PayerAddress, &r.KeyVersion,
		&r.QuotaDay, &r.QuotaState, &r.ClaimedQuotaDay, &r.StatusReason, &r.CreatedAt, &r.UpdatedAt,
		&reserved, &signed, &review, &r.AutoRefundBlocked); err != nil {
		return nil, err
	}
	for _, f := range []struct {
		src sql.NullTime
		dst **time.Time
	}{{reserved, &r.ReservedAt}, {signed, &r.SignedAt}, {review, &r.ReviewAt}} {
		if f.src.Valid {
			v := f.src.Time
			*f.dst = &v
		}
	}
	return &r, nil
}

type queryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func getRequest(ctx context.Context, q queryer, where string, args ...any) (*Request, error) {
	return scanRequest(q.QueryRowContext(ctx, `SELECT `+requestColumns+` FROM owner_payout_requests WHERE `+where, args...).Scan)
}

// Request reads one request.
func (s *Store) Request(ctx context.Context, id int64) (*Request, error) {
	return getRequest(ctx, s.db, `id = $1`, id)
}

// Inflight returns the in-flight request (reserved … review) of a network,
// or nil (the schema allows at most one).
func (s *Store) Inflight(ctx context.Context, network string) (*Request, error) {
	r, err := getRequest(ctx, s.db, `network = $1 AND status IN ('reserved', 'signed', 'confirming', 'review') ORDER BY id LIMIT 1`, network)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return r, err
}

// QueuedCandidates returns queued requests of a network, oldest first.
func (s *Store) QueuedCandidates(ctx context.Context, network string, limit int) ([]Request, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+requestColumns+` FROM owner_payout_requests
		WHERE network = $1 AND status = 'queued' ORDER BY id LIMIT $2`, network, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Request
	for rows.Next() {
		r, err := scanRequest(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, *r)
	}
	return out, rows.Err()
}

const intentColumns = `id, request_id, network, intent_version, claim_version, sender, key_version, COALESCE(evm_nonce, -1),
	chain_state_version, state, created_at`

func scanIntent(scan func(...any) error) (*Intent, error) {
	var i Intent
	if err := scan(&i.ID, &i.RequestID, &i.Network, &i.IntentVersion, &i.ClaimVersion, &i.Sender, &i.KeyVersion, &i.EVMNonce,
		&i.ChainStateVersion, &i.State, &i.CreatedAt); err != nil {
		return nil, err
	}
	return &i, nil
}

// LiveIntent returns the non-voided intent of a request (at most one), or nil.
func (s *Store) LiveIntent(ctx context.Context, requestID int64) (*Intent, error) {
	i, err := scanIntent(s.db.QueryRowContext(ctx, `SELECT `+intentColumns+` FROM owner_payout_intents
		WHERE request_id = $1 AND state <> 'voided' ORDER BY id DESC LIMIT 1`, requestID).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return i, err
}

const attemptColumns = `id, intent_id, network, tx_id, signed_tx, COALESCE(solana_blockhash, ''),
	COALESCE(solana_last_valid_block_height, 0), COALESCE(solana_context_slot, 0), state, broadcast_count, created_at, last_broadcast_at`

func scanAttempt(scan func(...any) error) (*Attempt, error) {
	var a Attempt
	var last sql.NullTime
	if err := scan(&a.ID, &a.IntentID, &a.Network, &a.TxID, &a.SignedTx, &a.SolanaBlockhash, &a.SolanaLastValidBlock,
		&a.SolanaContextSlot, &a.State, &a.BroadcastCount, &a.CreatedAt, &last); err != nil {
		return nil, err
	}
	if last.Valid {
		v := last.Time
		a.LastBroadcastAt = &v
	}
	return &a, nil
}

// Attempts lists the attempts of an intent, oldest first.
func (s *Store) Attempts(ctx context.Context, intentID int64) ([]Attempt, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+attemptColumns+` FROM owner_payout_attempts WHERE intent_id = $1 ORDER BY id`, intentID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Attempt
	for rows.Next() {
		a, err := scanAttempt(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, *a)
	}
	return out, rows.Err()
}

// AttemptByTxID finds an attempt (nil when none).
func (s *Store) AttemptByTxID(ctx context.Context, network, txID string) (*Attempt, error) {
	a, err := scanAttempt(s.db.QueryRowContext(ctx, `SELECT `+attemptColumns+` FROM owner_payout_attempts
		WHERE network = $1 AND tx_id = $2`, network, txID).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return a, err
}

// Gate is the signing authorization of one network as stored.
type Gate struct {
	Enabled          bool // owner_payout_enabled
	ChainRow         bool
	Paused           bool
	Frozen           bool
	FrozenReason     string
	FrozenCodes      []string
	StateVersion     int64
	ActiveKeyVersion int
	ActiveKey        string
	SenderRow        bool // EVM: allocator row of the active key
	SenderFrozen     bool
	DailyCapCents    int64
}

// Open reports whether new signing / broadcasting with key is authorized.
func (g Gate) Open(key PayerKey) bool {
	return !g.Paused && g.OpenForBroadcast(key)
}

// OpenForBroadcast: re-sending persisted bytes is allowed while the payer
// mirror is paused (start-up hold), never when disabled, frozen or re-keyed.
func (g Gate) OpenForBroadcast(key PayerKey) bool {
	return g.Enabled && g.ChainRow && !g.Frozen && g.ActiveKeyVersion == key.KeyVersion &&
		g.ActiveKey == key.Address && (key.Network != NetworkArbitrum || (g.SenderRow && !g.SenderFrozen))
}

// ReadGate reads the gate without locks (decisions are re-checked under
// locks inside the writing transactions).
func (s *Store) ReadGate(ctx context.Context, network string) (Gate, error) {
	var g Gate
	settings, err := readSettings(ctx, s.db, "")
	if err != nil {
		return g, err
	}
	g.Enabled, g.DailyCapCents = settings.enabled, settings.dailyCapCents
	var frozenAt sql.NullTime
	var reason sql.NullString
	var mirrored bool
	var codes []string
	err = s.db.QueryRowContext(ctx, `SELECT signing_paused, state_version, frozen_at, frozen_reason, payouts_enabled, frozen_codes
		FROM owner_payout_chain_state WHERE network = $1`,
		network).Scan(&g.Paused, &g.StateVersion, &frozenAt, &reason, &mirrored, pq.Array(&codes))
	switch {
	case errors.Is(err, sql.ErrNoRows):
		g.Paused = true
	case err != nil:
		return g, err
	default:
		g.ChainRow, g.Frozen, g.FrozenReason, g.FrozenCodes = true, frozenAt.Valid, reason.String, codes
	}
	// The switch as the signing transactions see it: the setting and its
	// mirror on the chain state row must both be on.
	g.Enabled = g.Enabled && g.ChainRow && mirrored
	err = s.db.QueryRowContext(ctx, `SELECT key_version, public_key FROM owner_payout_payer_keys WHERE network = $1 AND retired_at IS NULL`,
		network).Scan(&g.ActiveKeyVersion, &g.ActiveKey)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return g, err
	}
	if network == NetworkArbitrum && g.ActiveKey != "" {
		var sf sql.NullTime
		err = s.db.QueryRowContext(ctx, `SELECT frozen_at FROM owner_payout_evm_senders WHERE chain_id = $1 AND sender = $2`,
			ArbitrumChainID, g.ActiveKey).Scan(&sf)
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return g, err
		default:
			g.SenderRow, g.SenderFrozen = true, sf.Valid
		}
	}
	return g, nil
}

type payerSettings struct {
	enabled       bool
	dailyCapCents int64
}

var (
	defaultDailyCapUSD = decimal.NewFromInt(300)
	settingFloor       = decimal.RequireFromString("0.01")
	settingCeiling     = decimal.NewFromInt(100000)
)

// parseDailyCapCents mirrors service.ParseOwnerPayoutSettings: a missing
// or invalid value means the default ($300).
func parseDailyCapCents(raw string) int64 {
	v := defaultDailyCapUSD
	if d, err := decimal.NewFromString(strings.TrimSpace(raw)); err == nil &&
		!d.LessThan(settingFloor) && !d.GreaterThan(settingCeiling) && d.Equal(d.Truncate(2)) {
		v = d
	}
	return v.Mul(decimal.NewFromInt(100)).Floor().IntPart()
}

// readSettings reads the payer settings; lock = "" or "FOR SHARE". A
// share lock serializes with an admin update of the same rows.
func readSettings(ctx context.Context, q queryer, lock string) (payerSettings, error) {
	rows, err := q.QueryContext(ctx, `SELECT key, value FROM settings WHERE key = ANY($1) ORDER BY key `+lock,
		pq.Array([]string{SettingEnabled, SettingDailyCapUSD}))
	if err != nil {
		return payerSettings{}, err
	}
	defer func() { _ = rows.Close() }()
	values := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return payerSettings{}, err
		}
		values[k] = v
	}
	if err := rows.Err(); err != nil {
		return payerSettings{}, err
	}
	return payerSettings{enabled: values[SettingEnabled] == "true", dailyCapCents: parseDailyCapCents(values[SettingDailyCapUSD])}, nil
}

// anyVersionBroadcast: the only broadcast exception to "not paused": a
// Solana network in this payer's start-up hold re-sending a stored,
// re-verified, unexpired attempt (the mirror stays paused during the hold
// so that no new signature is authorized anywhere). Still needs the
// switch, no freeze and the active key.
const anyVersionBroadcast = -2

// lockGateTx share-locks and checks, in lock order, the chain state
// (payouts_enabled mirror of the admin switch, not paused unless
// anyVersionBroadcast, not frozen), the active payer key and (EVM) the
// sender row. wantVersion >= 0 also requires that chain state version.
// Returns the version read.
func lockGateTx(ctx context.Context, tx *sql.Tx, key PayerKey, wantVersion int64, senderLock string) (int64, error) {
	var paused, enabled bool
	var version int64
	var frozen sql.NullTime
	err := tx.QueryRowContext(ctx, `SELECT signing_paused, state_version, frozen_at, payouts_enabled FROM owner_payout_chain_state
		WHERE network = $1 FOR SHARE`, key.Network).Scan(&paused, &version, &frozen, &enabled)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrGateClosed
	}
	if err != nil {
		return 0, err
	}
	// payouts_enabled is the admin switch mirrored by the switch's own
	// transaction; it is read under this share lock (never the settings
	// row, whose writer locks settings before chain state).
	if !enabled || (paused && wantVersion != anyVersionBroadcast) || frozen.Valid || (wantVersion >= 0 && version != wantVersion) {
		return 0, ErrGateClosed
	}
	var active bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM owner_payout_payer_keys
		WHERE network = $1 AND key_version = $2 AND public_key = $3 AND retired_at IS NULL FOR SHARE)`,
		key.Network, key.KeyVersion, key.Address).Scan(&active); err != nil {
		return 0, err
	}
	if !active {
		return 0, ErrGateClosed
	}
	if key.Network == NetworkArbitrum {
		var sf sql.NullTime
		err := tx.QueryRowContext(ctx, `SELECT frozen_at FROM owner_payout_evm_senders WHERE chain_id = $1 AND sender = $2 `+senderLock,
			ArbitrumChainID, key.Address).Scan(&sf)
		if errors.Is(err, sql.ErrNoRows) {
			return 0, ErrGateClosed
		}
		if err != nil {
			return 0, err
		}
		if sf.Valid {
			return 0, ErrGateClosed
		}
	}
	return version, nil
}

// --------------------------------------------------------- chain state --

// EnsureChainState inserts the network's control row (paused) if missing.
func (s *Store) EnsureChainState(ctx context.Context, network string) error {
	var exists bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM owner_payout_chain_state WHERE network = $1)`, network).Scan(&exists); err != nil || exists {
		return err
	}
	tx, err := s.db.BeginTx(ctx, txRC)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := ensureChainStateTx(ctx, tx, network); err != nil {
		return err
	}
	return tx.Commit()
}

// ensureChainStateTx creates the network's control row (paused) with
// payouts_enabled copied from the owner_payout_enabled setting while that
// settings row is share-locked — the same lock the admin switch takes
// (FOR UPDATE) before mirroring itself into every chain state row, so the
// new row can never miss a switch change. Lock order: settings → chain
// state (as the admin switch).
func ensureChainStateTx(ctx context.Context, tx *sql.Tx, network string) error {
	if _, err := tx.ExecContext(ctx, `INSERT INTO settings (key, value, updated_at) VALUES ($1, 'false', NOW())
		ON CONFLICT (key) DO NOTHING`, SettingEnabled); err != nil {
		return err
	}
	var value string
	if err := tx.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = $1 FOR SHARE`, SettingEnabled).Scan(&value); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO owner_payout_chain_state (network, payouts_enabled) VALUES ($1, $2)
		ON CONFLICT (network) DO NOTHING`, network, value == "true")
	return err
}

// SyncPause sets signing_paused, bumping state_version when it changes
// (an intent created under another version can no longer be signed).
func (s *Store) SyncPause(ctx context.Context, network string, paused bool) (bool, error) {
	if err := s.EnsureChainState(ctx, network); err != nil {
		return false, err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE owner_payout_chain_state
		SET signing_paused = $2, state_version = state_version + 1, updated_at = clock_timestamp()
		WHERE network = $1 AND signing_paused IS DISTINCT FROM $2 AND ($2 OR frozen_at IS NULL)`, network, paused)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func clipReason(s string) string {
	if len(s) > 480 {
		s = s[:480] + "…"
	}
	return s
}

// Freeze pauses and freezes a network (and the EVM sender when given)
// until a human runs unfreeze. Chain state is locked before the sender.
func (s *Store) Freeze(ctx context.Context, network, reason, evmSender string) error {
	tx, err := s.db.BeginTx(ctx, txRC)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	reason = clipReason(reason)
	if err := ensureChainStateTx(ctx, tx, network); err != nil {
		return err
	}
	if err := freezeChainTx(ctx, tx, network, reason); err != nil {
		return err
	}
	if evmSender != "" {
		if _, err := tx.ExecContext(ctx, `UPDATE owner_payout_evm_senders
			SET frozen_at = COALESCE(frozen_at, clock_timestamp()), frozen_reason = COALESCE(frozen_reason, $3), updated_at = clock_timestamp()
			WHERE chain_id = $1 AND sender = $2`, ArbitrumChainID, evmSender, reason); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// freezeChainTx freezes a network (pause + version bump) with the cause
// code taken from reason ("code: detail"). The code goes into frozen_codes
// (exact, deduplicated); the free text goes into frozen_reason (truncated,
// never used for decisions). If the network is already frozen, a code it
// does not have yet is appended and bumps the version, so an unfreeze whose
// check started before it fails its compare-and-set.
func freezeChainTx(ctx context.Context, tx *sql.Tx, network, reason string) error {
	code := freezeCodeOf(reason)
	if _, err := tx.ExecContext(ctx, `UPDATE owner_payout_chain_state
		SET signing_paused = TRUE, frozen_at = clock_timestamp(), frozen_reason = left($2, 500), frozen_codes = ARRAY[$3]::text[],
			state_version = state_version + 1, updated_at = clock_timestamp()
		WHERE network = $1 AND frozen_at IS NULL`, network, reason, code); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE owner_payout_chain_state
		SET frozen_codes = array_append(frozen_codes, $3::text),
			frozen_reason = left(COALESCE(frozen_reason, '') || ' | ' || $2, 500),
			state_version = state_version + 1, updated_at = clock_timestamp()
		WHERE network = $1 AND frozen_at IS NOT NULL AND NOT ($3::text = ANY(frozen_codes))`, network, reason, code)
	return err
}

// freezeCodeOf: the known code prefix of a reason, else "unknown".
func freezeCodeOf(reason string) string {
	code, _, _ := strings.Cut(reason, ":")
	for _, c := range freezePriority {
		if code == c {
			return c
		}
	}
	return "unknown"
}

// Unfreeze clears the freeze of a network and of its EVM sender (the
// caller re-ran the wallet check first). The network stays paused until
// the payer syncs it.
func (s *Store) Unfreeze(ctx context.Context, network, evmSender string, expectVersion int64) error {
	tx, err := s.db.BeginTx(ctx, txRC)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `UPDATE owner_payout_chain_state
		SET signing_paused = TRUE, frozen_at = NULL, frozen_reason = NULL, frozen_codes = '{}',
			state_version = state_version + 1, updated_at = clock_timestamp()
		WHERE network = $1 AND state_version = $2`, network, expectVersion)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return errors.New("payout: the chain state changed since the check; run unfreeze again")
	}
	if evmSender != "" {
		if _, err := tx.ExecContext(ctx, `UPDATE owner_payout_evm_senders SET frozen_at = NULL, frozen_reason = NULL, updated_at = clock_timestamp()
			WHERE chain_id = $1 AND sender = $2`, ArbitrumChainID, evmSender); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ------------------------------------------------------------- claim --

// ClaimInput is one claim attempt of a queued request.
type ClaimInput struct {
	Request Request // as read while queued
	Key     PayerKey
	// HotTokenAccount: Solana hot wallet ATA of the asset (never a destination).
	HotTokenAccount string
	// EVM: the sender nonce the chain reports; the allocated nonce must
	// equal all three.
	NonceLatest, NoncePending, NonceFinalized uint64
	// Payer-side ceilings from the payer's own configuration (never from
	// the database): one request, and the site-wide UTC day. Settings can
	// only tighten them.
	HardMaxCents, HardDailyCents int64
}

// Claim moves a queued request to reserved with a new claim / intent
// version, allocates the EVM nonce, inserts the intent and claims the
// request's amount on today's UTC quota day, all in one transaction.
// Per-request blockers return *NotReady (the request stays queued).
func (s *Store) Claim(ctx context.Context, in ClaimInput) (*Request, *Intent, error) {
	req, key := in.Request, in.Key
	if req.Network != key.Network {
		return nil, nil, errors.New("payout: claim key network mismatch")
	}
	tx, err := s.db.BeginTx(ctx, txRC)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback() }()

	// 1. request row.
	cur, err := getRequest(ctx, tx, `id = $1 FOR UPDATE`, req.ID)
	if err != nil {
		return nil, nil, err
	}
	if cur.Status != StatusQueued || cur.ClaimVersion != req.ClaimVersion || cur.IntentVersion != req.IntentVersion {
		return nil, nil, ErrBusy
	}
	// Payer-side ceilings (configured outside the database).
	if in.HardMaxCents <= 0 || cur.AmountCents > in.HardMaxCents || cur.AmountUnits != cur.AmountCents*10000 {
		return nil, nil, &NotReady{Reason: "amount is above the payer's single-payout ceiling"}
	}
	if asset, ok := assetOf(cur.Network, cur.Asset); !ok || asset.Contract != cur.AssetContract {
		return nil, nil, &NotReady{Reason: "asset is not a whitelisted payout asset"}
	}
	// 2. owner and destination version still usable; never pay the hot wallet.
	var userStatus string
	var deleted sql.NullTime
	err = tx.QueryRowContext(ctx, `SELECT status, deleted_at FROM users WHERE id = $1 FOR SHARE`, cur.OwnerUserID).Scan(&userStatus, &deleted)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (deleted.Valid || userStatus != "active")) {
		return nil, nil, &NotReady{Reason: "owner account is disabled or deleted"}
	}
	if err != nil {
		return nil, nil, err
	}
	var usable bool
	err = tx.QueryRowContext(ctx, `SELECT revoked_at IS NULL AND usable_at <= clock_timestamp()
			AND address = $2 AND token_account IS NOT DISTINCT FROM NULLIF($3, '')
		FROM owner_payout_destinations WHERE id = $1 FOR SHARE`, cur.DestinationID, cur.Address, cur.TokenAccount).Scan(&usable)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !usable) {
		return nil, nil, &NotReady{Reason: "payout address version was revoked or replaced; the owner can cancel and request again"}
	}
	if err != nil {
		return nil, nil, err
	}
	var isPayerKey bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM owner_payout_payer_keys WHERE network = $1
		AND CASE WHEN $1 = 'arbitrum-one' THEN lower(public_key) = lower($2) ELSE public_key = $2 END)`,
		cur.Network, cur.Address).Scan(&isPayerKey); err != nil {
		return nil, nil, err
	}
	if isPayerKey || sameAddress(cur.Network, cur.Address, key.Address) || (cur.TokenAccount != "" && cur.TokenAccount == in.HotTokenAccount) {
		return nil, nil, &NotReady{Reason: "destination is a payout hot wallet"}
	}
	// 3. chain state → payer key → sender (share locks), checked here; the
	// trigger repeats the chain state / key check on the update below.
	// The allocator row is taken FOR UPDATE right away (never share-locked
	// then upgraded, which could deadlock two claims of different requests).
	version, err := lockGateTx(ctx, tx, key, -1, "FOR UPDATE")
	if err != nil {
		return nil, nil, err
	}
	// 4. the claim.
	claimed, err := scanRequest(tx.QueryRowContext(ctx, `UPDATE owner_payout_requests
		SET status = 'reserved', claim_version = claim_version + 1, intent_version = intent_version + 1,
			payer_address = $2, key_version = $3, reserved_at = clock_timestamp(), status_reason = NULL
		WHERE id = $1 AND status = 'queued'
		RETURNING `+requestColumns, req.ID, key.Address, key.KeyVersion).Scan)
	if err != nil {
		if isUniqueViolation(err, "owner_payout_requests_inflight_key") {
			return nil, nil, ErrBusy
		}
		return nil, nil, err
	}
	// 5. EVM nonce from the allocator (lowest reusable voided nonce, else
	// next_nonce); it must equal the chain's nonce at latest, pending and
	// finalized.
	nonce := int64(-1)
	var chainID any
	if key.Network == NetworkArbitrum {
		var next int64
		var frozen sql.NullTime
		err := tx.QueryRowContext(ctx, `SELECT next_nonce, frozen_at FROM owner_payout_evm_senders
			WHERE chain_id = $1 AND sender = $2 FOR UPDATE`, ArbitrumChainID, key.Address).Scan(&next, &frozen)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil, &ErrNonceMismatch{SenderRowMissing: true}
		}
		if err != nil {
			return nil, nil, err
		}
		if frozen.Valid {
			return nil, nil, ErrGateClosed
		}
		expected, err := expectedNonceTx(ctx, tx, key.Address, next)
		if err != nil {
			return nil, nil, err
		}
		if uint64(expected) != in.NonceLatest || uint64(expected) != in.NoncePending || uint64(expected) != in.NonceFinalized {
			return nil, nil, &ErrNonceMismatch{DBNonce: expected, Latest: in.NonceLatest, Pending: in.NoncePending, Finalized: in.NonceFinalized,
				ChainAhead: in.NonceLatest > uint64(expected) || in.NoncePending > uint64(expected) || in.NonceFinalized > uint64(expected)}
		}
		if expected == next {
			if _, err := tx.ExecContext(ctx, `UPDATE owner_payout_evm_senders SET next_nonce = next_nonce + 1, updated_at = clock_timestamp()
				WHERE chain_id = $1 AND sender = $2`, ArbitrumChainID, key.Address); err != nil {
				return nil, nil, err
			}
		}
		nonce, chainID = expected, ArbitrumChainID
	}
	// 6. the intent (chain state version observed under the share lock).
	var nonceArg any
	if nonce >= 0 {
		nonceArg = nonce
	}
	intent, err := scanIntent(tx.QueryRowContext(ctx, `INSERT INTO owner_payout_intents
			(request_id, network, intent_version, claim_version, sender, key_version, chain_id, evm_nonce, chain_state_version)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING `+intentColumns, claimed.ID, claimed.Network, claimed.IntentVersion, claimed.ClaimVersion, key.Address, key.KeyVersion,
		chainID, nonceArg, version).Scan)
	if err != nil {
		return nil, nil, err
	}
	// 7. quota: count the amount on today's UTC day (database clock).
	st, err := readSettings(ctx, tx, "")
	if err != nil {
		return nil, nil, err
	}
	capCents := st.dailyCapCents
	if in.HardDailyCents < capCents {
		capCents = in.HardDailyCents
	}
	if err := claimQuotaTx(ctx, tx, claimed, capCents); err != nil {
		return nil, nil, err
	}
	// The master switch was checked on the chain state row (payouts_enabled
	// mirror, share-locked in step 3); the claim trigger re-checks it.

	out, err := getRequest(ctx, tx, `id = $1`, claimed.ID)
	if err != nil {
		return nil, nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, err
	}
	return out, intent, nil
}

// expectedNonceTx: the lowest nonce of a voided intent that no live intent
// reuses, else next. Caller holds the allocator row.
func expectedNonceTx(ctx context.Context, q queryer, sender string, next int64) (int64, error) {
	var reusable sql.NullInt64
	if err := q.QueryRowContext(ctx, `SELECT min(v.evm_nonce) FROM owner_payout_intents v
		WHERE v.chain_id = $1 AND v.sender = $2 AND v.state = 'voided' AND v.evm_nonce < $3
			AND NOT EXISTS (SELECT 1 FROM owner_payout_intents x
				WHERE x.chain_id = v.chain_id AND x.sender = v.sender AND x.evm_nonce = v.evm_nonce AND x.state <> 'voided')`,
		ArbitrumChainID, sender, next).Scan(&reusable); err != nil {
		return 0, err
	}
	if reusable.Valid {
		return reusable.Int64, nil
	}
	return next, nil
}

// claimQuotaTx moves the request's amount to today's UTC quota day
// (database clock), within the cap; days are locked in ascending order.
func claimQuotaTx(ctx context.Context, tx *sql.Tx, r *Request, capCents int64) error {
	var today string
	if err := tx.QueryRowContext(ctx, `SELECT (clock_timestamp() AT TIME ZONE 'UTC')::date::text`).Scan(&today); err != nil {
		return err
	}
	eff := r.QuotaDay
	if r.ClaimedQuotaDay != "" {
		eff = r.ClaimedQuotaDay
	}
	switch {
	case eff == today:
	case eff > today:
		return &NotReady{Reason: "quota day is in the future (database clock moved back?)", Global: true}
	default:
		if _, err := tx.ExecContext(ctx, `INSERT INTO owner_payout_daily_quota (day) VALUES ($1::date) ON CONFLICT (day) DO NOTHING`, today); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT day FROM owner_payout_daily_quota WHERE day IN ($1::date, $2::date) ORDER BY day FOR UPDATE`, eff, today)
		if err != nil {
			return err
		}
		locked := 0
		for rows.Next() {
			locked++
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if locked != 2 {
			return fmt.Errorf("payout %d: quota day %s has no row", r.ID, eff)
		}
		res, err := tx.ExecContext(ctx, `UPDATE owner_payout_daily_quota SET committed_cents = committed_cents - $2, updated_at = clock_timestamp()
			WHERE day = $1::date AND committed_cents >= $2`, eff, r.AmountCents)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return fmt.Errorf("payout %d: quota day %s cannot release %d cents", r.ID, eff, r.AmountCents)
		}
		res, err = tx.ExecContext(ctx, `UPDATE owner_payout_daily_quota SET committed_cents = committed_cents + $2, updated_at = clock_timestamp()
			WHERE day = $1::date AND committed_cents + $2 <= $3`, today, r.AmountCents, capCents)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return ErrDailyCap
		}
	}
	_, err := tx.ExecContext(ctx, `UPDATE owner_payout_requests SET quota_state = 'claimed', claimed_quota_day = $2::date WHERE id = $1`, r.ID, today)
	return err
}

// SetQueuedReason records why a queued request waits (no state change).
func (s *Store) SetQueuedReason(ctx context.Context, id int64, reason string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE owner_payout_requests SET status_reason = $2
		WHERE id = $1 AND status = 'queued' AND status_reason IS DISTINCT FROM $2`, id, clipReason(reason))
	return err
}

// VoidClaim voids the claim of a reserved request that has no attempt:
// the intent becomes voided (its EVM nonce reusable) and the request
// returns to queued (cancellable) with a reason. The quota stays claimed
// on its day.
func (s *Store) VoidClaim(ctx context.Context, requestID int64, claimVersion int64, reason string) error {
	tx, err := s.db.BeginTx(ctx, txRC)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	cur, err := getRequest(ctx, tx, `id = $1 FOR UPDATE`, requestID)
	if err != nil {
		return err
	}
	if cur.Status != StatusReserved || cur.ClaimVersion != claimVersion {
		return ErrBusy
	}
	var attempts int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM owner_payout_attempts a JOIN owner_payout_intents i ON i.id = a.intent_id
		WHERE i.request_id = $1`, requestID).Scan(&attempts); err != nil {
		return err
	}
	if attempts != 0 {
		return fmt.Errorf("payout %d: has a signed attempt; the claim cannot be voided", requestID)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE owner_payout_intents SET state = 'voided', closed_at = clock_timestamp()
		WHERE request_id = $1 AND state = 'active'`, requestID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE owner_payout_requests SET status = 'queued', status_reason = $2
		WHERE id = $1 AND status = 'reserved'`, requestID, clipReason(reason)); err != nil {
		return err
	}
	return tx.Commit()
}

// ----------------------------------------------------------- persist --

// PersistInput is a verified signed transaction of the current claim.
type PersistInput struct {
	Request  Request
	Intent   Intent
	Key      PayerKey
	TxID     string
	SignedTx []byte
	// Solana
	Blockhash            string
	LastValidBlockHeight uint64
	ContextSlot          uint64
	// DailyGasBudget bounds, per network and UTC day of creation, the sum
	// of max_fee_native_units of the day's attempts (whatever their state),
	// this attempt's included (nil = no check); MaxDailyAttempts bounds
	// their number (0 = no check).
	DailyGasBudget   *big.Int
	MaxDailyAttempts int
	// MaxFeeNative is the worst-case fee of SignedTx when Sign is nil.
	MaxFeeNative *big.Int
	// HardDailyCents bounds the principal of attempts signed per UTC day
	// across all networks (payer-side ceiling, 0 = no check).
	HardDailyCents int64
	// Sign, when set, is called after every check passed and while the
	// locks are held (so a pause committed before it is seen and a pause
	// issued during it waits); it returns the verified tx id and the
	// signed bytes. Otherwise TxID / SignedTx are used as given.
	Sign func() (txID string, raw []byte, maxFee *big.Int, err error)
}

// PersistSigned stores the full signed bytes and advances the request to
// signed, conditional on the claim and intent versions, the chain state
// version the intent saw, the active key and the master switch, in one
// transaction. On any error the caller discards the signature (after
// checking AttemptByTxID when the commit outcome is unknown).
func (s *Store) PersistSigned(ctx context.Context, in PersistInput) (*Attempt, error) {
	tx, err := s.db.BeginTx(ctx, txRC)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	cur, err := getRequest(ctx, tx, `id = $1 FOR UPDATE`, in.Request.ID)
	if err != nil {
		return nil, err
	}
	if cur.Status != StatusReserved || cur.ClaimVersion != in.Intent.ClaimVersion || cur.IntentVersion != in.Intent.IntentVersion ||
		cur.PayerAddress != in.Key.Address || cur.KeyVersion != in.Key.KeyVersion {
		return nil, ErrBusy
	}
	// Owner and destination version re-checked under share locks: a ban or
	// revocation committed before this point stops the signature.
	if err := checkOwnerAndDestinationTx(ctx, tx, cur); err != nil {
		return nil, err
	}
	itn, err := scanIntent(tx.QueryRowContext(ctx, `SELECT `+intentColumns+` FROM owner_payout_intents WHERE id = $1 FOR UPDATE`, in.Intent.ID).Scan)
	if err != nil {
		return nil, err
	}
	if itn.State != "active" || itn.RequestID != cur.ID || itn.ClaimVersion != cur.ClaimVersion || itn.IntentVersion != cur.IntentVersion ||
		itn.Sender != in.Key.Address || itn.KeyVersion != in.Key.KeyVersion || itn.EVMNonce != in.Intent.EVMNonce {
		return nil, ErrBusy
	}
	// The version read here (under the share lock, equal to the claim's)
	// is the signer's authorization, written explicitly on the attempt.
	authorized, err := lockGateTx(ctx, tx, in.Key, itn.ChainStateVersion, "FOR SHARE")
	if err != nil {
		return nil, err
	}
	// One lock for every network: the site-wide daily ceiling and the
	// attempt that consumes it are serialized across payers / networks.
	// One timestamp is used for counting and for the attempt's created_at.
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext('owner_payout_payer'), hashtext('daily_ceiling'))`); err != nil {
		return nil, err
	}
	var now time.Time
	if err := tx.QueryRowContext(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
		return nil, err
	}
	dayStart := time.Date(now.UTC().Year(), now.UTC().Month(), now.UTC().Day(), 0, 0, 0, 0, time.UTC)
	var existing, attemptsToday int
	var gasToday string
	var signedToday int64
	if err := tx.QueryRowContext(ctx, `SELECT
			(SELECT count(*) FROM owner_payout_attempts WHERE intent_id = $1),
			(SELECT count(*) FROM owner_payout_attempts WHERE network = $2 AND created_at >= $3),
			(SELECT COALESCE(sum(max_fee_native_units), 0)::text FROM owner_payout_attempts WHERE network = $2 AND created_at >= $3),
			(SELECT COALESCE(sum(r.amount_cents), 0) FROM owner_payout_attempts a
				JOIN owner_payout_intents i ON i.id = a.intent_id JOIN owner_payout_requests r ON r.id = i.request_id
				WHERE a.created_at >= $3)`,
		itn.ID, cur.Network, dayStart).Scan(&existing, &attemptsToday, &gasToday, &signedToday); err != nil {
		return nil, err
	}
	if existing != 0 {
		// v1 never re-signs: one intent, one signed transaction.
		return nil, ErrBusy
	}
	gasUsed, ok := new(big.Int).SetString(gasToday, 10)
	if !ok {
		return nil, errors.New("payout: gas budget sum is not an integer")
	}
	// Gas: the signed max fee of every attempt of the UTC day counts, final
	// or not (an actual fee reported by the RPC or the database could be
	// understated).
	if (in.MaxDailyAttempts > 0 && attemptsToday >= in.MaxDailyAttempts) ||
		(in.DailyGasBudget != nil && gasUsed.Cmp(in.DailyGasBudget) >= 0) {
		return nil, ErrGasBudget
	}
	if in.HardDailyCents > 0 && signedToday+cur.AmountCents > in.HardDailyCents {
		return nil, ErrDailyCap
	}

	if err := s.checkSingletonTx(ctx, tx); err != nil {
		return nil, err
	}
	if in.Sign != nil {
		txID, raw, maxFee, err := in.Sign()
		if err != nil {
			return nil, err
		}
		in.TxID, in.SignedTx, in.MaxFeeNative = txID, raw, maxFee
	}
	if in.MaxFeeNative == nil || in.MaxFeeNative.Sign() < 0 {
		return nil, errors.New("payout: signed transaction has no max fee")
	}
	if in.DailyGasBudget != nil && new(big.Int).Add(gasUsed, in.MaxFeeNative).Cmp(in.DailyGasBudget) > 0 {
		return nil, ErrGasBudget
	}
	var bh, lvbh, slot any
	if cur.Network == NetworkSolana {
		bh, lvbh, slot = in.Blockhash, int64(in.LastValidBlockHeight), int64(in.ContextSlot)
	}
	att, err := scanAttempt(tx.QueryRowContext(ctx, `INSERT INTO owner_payout_attempts
			(intent_id, network, tx_id, signed_tx, solana_blockhash, solana_last_valid_block_height, solana_context_slot,
			 max_fee_native_units, authorized_state_version, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8::numeric, $9, $10, $10) RETURNING `+attemptColumns,
		itn.ID, cur.Network, in.TxID, in.SignedTx, bh, lvbh, slot, in.MaxFeeNative.String(), authorized, now).Scan)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE owner_payout_requests SET status = 'signed', signed_at = clock_timestamp(), status_reason = NULL
		WHERE id = $1 AND status = 'reserved'`, cur.ID); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return att, nil
}

// checkOwnerAndDestinationTx: the owner is active, the request's
// destination version is still the usable current version, and its
// address is no payer key of the network. Caller holds the request row.
func checkOwnerAndDestinationTx(ctx context.Context, tx *sql.Tx, cur *Request) error {
	var userStatus string
	var deleted sql.NullTime
	err := tx.QueryRowContext(ctx, `SELECT status, deleted_at FROM users WHERE id = $1 FOR SHARE`, cur.OwnerUserID).Scan(&userStatus, &deleted)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (deleted.Valid || userStatus != "active")) {
		return &NotReady{Reason: "owner account is disabled or deleted"}
	}
	if err != nil {
		return err
	}
	var usable bool
	err = tx.QueryRowContext(ctx, `SELECT revoked_at IS NULL AND usable_at <= clock_timestamp()
			AND address = $2 AND token_account IS NOT DISTINCT FROM NULLIF($3, '')
		FROM owner_payout_destinations WHERE id = $1 FOR SHARE`, cur.DestinationID, cur.Address, cur.TokenAccount).Scan(&usable)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !usable) {
		return &NotReady{Reason: "payout address version was revoked or replaced; the owner can cancel and request again"}
	}
	if err != nil {
		return err
	}
	var isPayerKey bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM owner_payout_payer_keys WHERE network = $1
		AND CASE WHEN $1 = 'arbitrum-one' THEN lower(public_key) = lower($2) ELSE public_key = $2 END)`,
		cur.Network, cur.Address).Scan(&isPayerKey); err != nil {
		return err
	}
	if isPayerKey {
		return &NotReady{Reason: "destination is a payout hot wallet"}
	}
	return nil
}

// AnchorStatus returns the request id and status owning an attempt tx id
// (found=false when the attempt is gone).
func (s *Store) AnchorStatus(ctx context.Context, network, txID string) (int64, string, bool, error) {
	var id int64
	var status string
	err := s.db.QueryRowContext(ctx, `SELECT r.id, r.status FROM owner_payout_attempts a
		JOIN owner_payout_intents i ON i.id = a.intent_id JOIN owner_payout_requests r ON r.id = i.request_id
		WHERE a.network = $1 AND a.tx_id = $2`, network, txID).Scan(&id, &status)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", false, nil
	}
	return id, status, err == nil, err
}

// --------------------------------------------------------- broadcast --

// MarkBroadcasting records that the attempt is about to be (re)sent:
// broadcast_count + 1, state broadcast, request signed → confirming.
func (s *Store) MarkBroadcasting(ctx context.Context, requestID, attemptID int64) error {
	tx, err := s.db.BeginTx(ctx, txRC)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	cur, err := getRequest(ctx, tx, `id = $1 FOR UPDATE`, requestID)
	if err != nil {
		return err
	}
	if cur.Status != StatusSigned && cur.Status != StatusConfirming && cur.Status != StatusReview {
		return ErrBusy
	}
	res, err := tx.ExecContext(ctx, `UPDATE owner_payout_attempts
		SET broadcast_count = broadcast_count + 1, state = 'broadcast',
			first_broadcast_at = COALESCE(first_broadcast_at, clock_timestamp()), last_broadcast_at = clock_timestamp()
		WHERE id = $1 AND state IN ('signed', 'broadcast')
			AND intent_id IN (SELECT id FROM owner_payout_intents WHERE request_id = $2 AND state = 'active')`, attemptID, requestID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrBusy
	}
	if _, err := tx.ExecContext(ctx, `UPDATE owner_payout_requests SET status = 'confirming', confirming_at = clock_timestamp()
		WHERE id = $1 AND status = 'signed'`, requestID); err != nil {
		return err
	}
	return tx.Commit()
}

// WithBroadcastGate runs send inside one transaction that first share-locks,
// in lock order, the request (still signed / confirming / review), its
// active intent and the attempt (not final), then the chain state, the
// active key and the EVM sender: the network must be enabled
// (payouts_enabled), not frozen and not paused — except, with
// solanaHold, a Solana network in this payer's start-up hold re-sending a
// stored, re-verified, unexpired attempt. A pause, freeze or settlement
// committed before this transaction stops the send; one issued during it
// waits until the send returns.
func (s *Store) WithBroadcastGate(ctx context.Context, key PayerKey, requestID, attemptID int64, solanaHold bool, send func() error) error {
	tx, err := s.db.BeginTx(ctx, txRC)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var status string
	if err := tx.QueryRowContext(ctx, `SELECT status FROM owner_payout_requests WHERE id = $1 FOR SHARE`, requestID).Scan(&status); err != nil {
		return err
	}
	if status != StatusSigned && status != StatusConfirming && status != StatusReview {
		return ErrBusy
	}
	var attState string
	err = tx.QueryRowContext(ctx, `SELECT a.state FROM owner_payout_intents i JOIN owner_payout_attempts a ON a.intent_id = i.id
		WHERE i.request_id = $1 AND i.state = 'active' AND a.id = $2 FOR SHARE OF i, a`, requestID, attemptID).Scan(&attState)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrBusy
	}
	if err != nil {
		return err
	}
	if attState != AttemptSigned && attState != AttemptBroadcast {
		return ErrBusy
	}
	want := int64(-1)
	if solanaHold {
		if key.Network != NetworkSolana {
			return ErrGateClosed
		}
		want = anyVersionBroadcast
	}
	if _, err := lockGateTx(ctx, tx, key, want, "FOR SHARE"); err != nil {
		return err
	}
	if err := s.checkSingletonTx(ctx, tx); err != nil {
		return err
	}
	sendErr := send()
	if err := tx.Commit(); err != nil && sendErr == nil {
		return err
	}
	return sendErr
}

// ------------------------------------------------------------ settle --

func evidenceJSON(ev map[string]any) ([]byte, error) {
	if ev == nil {
		ev = map[string]any{}
	}
	return json.Marshal(ev)
}

func feeArg(fee *big.Int) any {
	if fee == nil {
		return nil
	}
	return fee.String()
}

func lockLiveTx(ctx context.Context, tx *sql.Tx, requestID, attemptID int64) (*Request, *Intent, *Attempt, error) {
	cur, err := getRequest(ctx, tx, `id = $1 FOR UPDATE`, requestID)
	if err != nil {
		return nil, nil, nil, err
	}
	if cur.Status != StatusSigned && cur.Status != StatusConfirming && cur.Status != StatusReview {
		return nil, nil, nil, ErrBusy
	}
	att, err := scanAttempt(tx.QueryRowContext(ctx, `SELECT `+attemptColumns+` FROM owner_payout_attempts WHERE id = $1`, attemptID).Scan)
	if err != nil {
		return nil, nil, nil, err
	}
	itn, err := scanIntent(tx.QueryRowContext(ctx, `SELECT `+intentColumns+` FROM owner_payout_intents WHERE id = $1 FOR UPDATE`, att.IntentID).Scan)
	if err != nil {
		return nil, nil, nil, err
	}
	if itn.RequestID != cur.ID || itn.State != "active" || itn.ClaimVersion != cur.ClaimVersion || itn.IntentVersion != cur.IntentVersion {
		return nil, nil, nil, ErrBusy
	}
	if att.Final() {
		return nil, nil, nil, ErrBusy
	}
	return cur, itn, att, nil
}

// MarkPaid settles an exact final success: attempt succeeded (evidence,
// actual fee), request paid with the final tx id, intent closed.
func (s *Store) MarkPaid(ctx context.Context, requestID, attemptID int64, out Outcome, feeAsset string) error {
	if out.Kind != OutcomeFinalExact || out.Fee == nil {
		return errors.New("payout: MarkPaid needs an exact final outcome with its fee")
	}
	ev, err := evidenceJSON(out.Evidence)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, txRC)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	cur, itn, att, err := lockLiveTx(ctx, tx, requestID, attemptID)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE owner_payout_attempts SET state = 'succeeded', outcome_evidence = $2::jsonb,
		fee_native_units = $3::numeric, finalized_at = clock_timestamp() WHERE id = $1`, att.ID, string(ev), feeArg(out.Fee)); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE owner_payout_requests SET status = 'paid', final_tx_id = $2, final_evidence = $3::jsonb,
		fee_native_units = $4::numeric, fee_asset = $5, paid_at = clock_timestamp(), status_reason = NULL WHERE id = $1`,
		cur.ID, att.TxID, string(ev), feeArg(out.Fee), feeAsset); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE owner_payout_intents SET state = 'closed', closed_at = clock_timestamp() WHERE id = $1`, itn.ID); err != nil {
		return err
	}
	return tx.Commit()
}

// SettleFailed records a final failed attempt (no transfer, fee charged)
// and, when every attempt of the request is failed, refunds the request in
// the same transaction: one payout_refund entry, status refunded, quota
// released, intent closed. Lock order: wallet → request → intent → quota.
func (s *Store) SettleFailed(ctx context.Context, ownerUserID, requestID, attemptID int64, out Outcome) (bool, error) {
	if out.Kind != OutcomeFinalFailed || out.Fee == nil {
		return false, errors.New("payout: SettleFailed needs a final failed outcome with its fee")
	}
	ev, err := evidenceJSON(out.Evidence)
	if err != nil {
		return false, err
	}
	tx, err := s.db.BeginTx(ctx, txRC)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT INTO owner_earning_wallets (user_id) VALUES ($1) ON CONFLICT (user_id) DO NOTHING`, ownerUserID); err != nil {
		return false, err
	}
	var locked int64
	if err := tx.QueryRowContext(ctx, `SELECT user_id FROM owner_earning_wallets WHERE user_id = $1 FOR UPDATE`, ownerUserID).Scan(&locked); err != nil {
		return false, err
	}
	cur, itn, att, err := lockLiveTx(ctx, tx, requestID, attemptID)
	if err != nil {
		return false, err
	}
	if cur.OwnerUserID != ownerUserID {
		return false, errors.New("payout: owner mismatch")
	}
	var frozenNet bool
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT frozen_at IS NOT NULL FROM owner_payout_chain_state
		WHERE network = $1 FOR SHARE), FALSE)`, cur.Network).Scan(&frozenNet); err != nil {
		return false, err
	}
	if frozenNet {
		// No money returns to the ledger while the network is frozen.
		return false, ErrNetworkFrozen
	}
	if cur.AutoRefundBlocked {
		// Contradictory or anomalous evidence was seen: a person decides;
		// never an automatic refund (migration 142 enforces it too).
		return false, ErrRefundBlocked
	}
	if _, err := tx.ExecContext(ctx, `UPDATE owner_payout_attempts SET state = 'failed', outcome_evidence = $2::jsonb,
		fee_native_units = $3::numeric, finalized_at = clock_timestamp() WHERE id = $1`, att.ID, string(ev), feeArg(out.Fee)); err != nil {
		return false, err
	}
	// Refund only when every attempt of the request is proven failed
	// (expired = history unknown never counts).
	var total, failed int
	if err := tx.QueryRowContext(ctx, `SELECT count(*), count(*) FILTER (WHERE a.state = 'failed')
		FROM owner_payout_attempts a JOIN owner_payout_intents i ON i.id = a.intent_id WHERE i.request_id = $1`, cur.ID).Scan(&total, &failed); err != nil {
		return false, err
	}
	if total == 0 || failed != total {
		if _, err := tx.ExecContext(ctx, `UPDATE owner_payout_requests SET status = 'review', review_at = clock_timestamp(), status_reason = $2
			WHERE id = $1 AND status <> 'review'`, cur.ID, "an attempt failed but other attempts are not proven failed"); err != nil {
			return false, err
		}
		return false, tx.Commit()
	}
	var refundID int64
	if err := tx.QueryRowContext(ctx, `INSERT INTO owner_earning_entries (owner_user_id, kind, amount, reverses_entry_id)
		SELECT p.owner_user_id, 'payout_refund', -p.amount, p.id FROM owner_earning_entries p
		JOIN owner_payout_requests r ON r.payout_entry_id = p.id
		WHERE r.id = $1 AND p.kind = 'payout' AND p.owner_user_id = $2
		RETURNING id`, cur.ID, ownerUserID).Scan(&refundID); err != nil {
		return false, err
	}
	var quotaDay string
	var cents int64
	if err := tx.QueryRowContext(ctx, `UPDATE owner_payout_requests SET status = 'refunded', refund_entry_id = $2, quota_state = 'released',
			refunded_at = clock_timestamp(), status_reason = $3
		WHERE id = $1 RETURNING COALESCE(claimed_quota_day, quota_day)::text, amount_cents`,
		cur.ID, refundID, "the payout transaction failed on chain (no transfer); the amount is back in available earnings").Scan(&quotaDay, &cents); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE owner_payout_intents SET state = 'closed', closed_at = clock_timestamp() WHERE id = $1`, itn.ID); err != nil {
		return false, err
	}
	res, err := tx.ExecContext(ctx, `UPDATE owner_payout_daily_quota SET committed_cents = committed_cents - $2, updated_at = clock_timestamp()
		WHERE day = $1::date AND committed_cents >= $2`, quotaDay, cents)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return false, fmt.Errorf("payout %d: quota day %s cannot release %d cents", cur.ID, quotaDay, cents)
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// MarkReview moves an in-flight request to review with a reason (the
// money stays held, the network's in-flight slot stays taken). When
// expire is set, that attempt is frozen as expired (Solana, history
// unknown) with its evidence.
func (s *Store) MarkReview(ctx context.Context, requestID int64, reason string, expire *Attempt, evidence map[string]any, blockRefund bool) error {
	tx, err := s.db.BeginTx(ctx, txRC)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	cur, err := getRequest(ctx, tx, `id = $1 FOR UPDATE`, requestID)
	if err != nil {
		return err
	}
	if cur.Status != StatusSigned && cur.Status != StatusConfirming && cur.Status != StatusReview {
		return ErrBusy
	}
	if expire != nil {
		ev, err := evidenceJSON(evidence)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE owner_payout_attempts SET state = 'expired', outcome_evidence = $2::jsonb,
			finalized_at = clock_timestamp() WHERE id = $1 AND network = 'solana-mainnet' AND state IN ('signed', 'broadcast')`,
			expire.ID, string(ev)); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE owner_payout_requests SET status = 'review', review_at = COALESCE(review_at, clock_timestamp()),
		status_reason = CASE WHEN status_reason LIKE $3 THEN status_reason ELSE $2 END,
		auto_refund_blocked_at = CASE WHEN $4 THEN COALESCE(auto_refund_blocked_at, clock_timestamp()) ELSE auto_refund_blocked_at END
		WHERE id = $1`, cur.ID, clipReason(reason), ContradictionReasonPrefix+"%", blockRefund); err != nil {
		return err
	}
	return tx.Commit()
}

// SetInflightReason updates the reason of an in-flight request (no state change).
func (s *Store) SetInflightReason(ctx context.Context, id int64, reason string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE owner_payout_requests SET status_reason = $2
		WHERE id = $1 AND status IN ('signed', 'confirming') AND status_reason IS DISTINCT FROM $2`, id, clipReason(reason))
	return err
}

// ------------------------------------------------------- wallet view --

// WalletView summarizes what the ledger knows about a hot wallet.
func (s *Store) WalletView(ctx context.Context, key PayerKey) (WalletLedgerView, error) {
	v := WalletLedgerView{NextNonce: -1, ExpectedNonce: -1, LiveNonce: -1, KnownTxIDs: map[string]bool{}}
	rows, err := s.db.QueryContext(ctx, `SELECT a.tx_id FROM owner_payout_attempts a JOIN owner_payout_intents i ON i.id = a.intent_id
		WHERE i.network = $1 AND i.sender = $2`, key.Network, key.Address)
	if err != nil {
		return v, err
	}
	for rows.Next() {
		var txID string
		if err := rows.Scan(&txID); err != nil {
			_ = rows.Close()
			return v, err
		}
		v.KnownTxIDs[txID] = true
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return v, err
	}
	if key.Network != NetworkArbitrum {
		return v, nil
	}
	err = s.db.QueryRowContext(ctx, `SELECT COALESCE(i.evm_nonce, -1), EXISTS (SELECT 1 FROM owner_payout_attempts a WHERE a.intent_id = i.id)
		FROM owner_payout_intents i WHERE i.network = $1 AND i.sender = $2 AND i.state = 'active'`,
		key.Network, key.Address).Scan(&v.LiveNonce, &v.LiveHasAttempt)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return v, err
	}
	var next int64
	var frozen sql.NullTime
	err = s.db.QueryRowContext(ctx, `SELECT next_nonce, frozen_at FROM owner_payout_evm_senders WHERE chain_id = $1 AND sender = $2`,
		ArbitrumChainID, key.Address).Scan(&next, &frozen)
	if errors.Is(err, sql.ErrNoRows) {
		return v, nil
	}
	if err != nil {
		return v, err
	}
	v.NextNonce, v.SenderFrozen = next, frozen.Valid
	exp, err := expectedNonceTx(ctx, s.db, key.Address, next)
	if err != nil {
		return v, err
	}
	v.ExpectedNonce = exp
	return v, nil
}

// -------------------------------------------------- advisory lock --

// TryLockNetwork takes a session advisory lock for one network so two
// payer processes do not work the same network at once. It is an
// optimization: correctness comes from the conditional updates.
func (s *Store) TryLockNetwork(ctx context.Context, network string) (func(), bool, error) {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return nil, false, err
	}
	var ok bool
	if err := conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock(hashtext('owner_payout_payer'), hashtext($1))`, network).Scan(&ok); err != nil {
		_ = conn.Close()
		return nil, false, err
	}
	if !ok {
		_ = conn.Close()
		return nil, false, nil
	}
	return func() {
		_, _ = conn.ExecContext(context.Background(), `SELECT pg_advisory_unlock(hashtext('owner_payout_payer'), hashtext($1))`, network)
		_ = conn.Close()
	}, true, nil
}

// ------------------------------------------------------ notifications --

// QueuedNotice is one new queued request for the operator channel.
type QueuedNotice struct {
	ID          int64
	Network     string
	Asset       string
	AmountCents int64
	Address     string
}

// MaxRequestID is the highest request id (0 when none).
func (s *Store) MaxRequestID(ctx context.Context) (int64, error) {
	var id int64
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(max(id), 0) FROM owner_payout_requests`).Scan(&id)
	return id, err
}

// QueuedSince lists requests created after afterID that are still queued.
func (s *Store) QueuedSince(ctx context.Context, afterID int64) ([]QueuedNotice, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, network, asset, amount_cents, address FROM owner_payout_requests
		WHERE id > $1 ORDER BY id LIMIT 100`, afterID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []QueuedNotice
	for rows.Next() {
		var q QueuedNotice
		if err := rows.Scan(&q.ID, &q.Network, &q.Asset, &q.AmountCents, &q.Address); err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	return out, rows.Err()
}

// Unresolved is the oldest request that needs attention.
type Unresolved struct {
	ID      int64
	Network string
	Status  string
	Since   time.Time
	Reason  string
	Count   int
}

// OldestUnresolved returns the oldest in-flight request (or nil) and the
// number of in-flight / review requests.
func (s *Store) OldestUnresolved(ctx context.Context) (*Unresolved, error) {
	var u Unresolved
	err := s.db.QueryRowContext(ctx, `SELECT id, network, status, COALESCE(reserved_at, created_at), COALESCE(status_reason, ''),
			count(*) OVER ()
		FROM owner_payout_requests WHERE status IN ('reserved', 'signed', 'confirming', 'review')
		ORDER BY COALESCE(reserved_at, created_at) LIMIT 1`).Scan(&u.ID, &u.Network, &u.Status, &u.Since, &u.Reason, &u.Count)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

// ----------------------------------------------------------- keys --

// InstallKey registers a payer public key as the active key of its
// network (no other active key may exist), ensures the paused chain state
// row and, for EVM, creates the nonce allocator at the chain's nonce. The
// chain state version is bumped.
func (s *Store) InstallKey(ctx context.Context, key PayerKey, evmNextNonce int64) error {
	tx, err := s.db.BeginTx(ctx, txRC)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := ensureChainStateTx(ctx, tx, key.Network); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE owner_payout_chain_state SET signing_paused = TRUE, state_version = state_version + 1,
		updated_at = clock_timestamp() WHERE network = $1`, key.Network); err != nil {
		return err
	}
	var active int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM owner_payout_payer_keys WHERE network = $1 AND retired_at IS NULL`, key.Network).Scan(&active); err != nil {
		return err
	}
	if active != 0 {
		return errors.New("payout: the network already has an active payer key; retire it first")
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO owner_payout_payer_keys (network, key_version, public_key) VALUES ($1, $2, $3)`,
		key.Network, key.KeyVersion, key.Address); err != nil {
		return err
	}
	if key.Network == NetworkArbitrum {
		if evmNextNonce < 0 {
			return errors.New("payout: EVM key install needs the chain nonce")
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO owner_payout_evm_senders (chain_id, sender, next_nonce) VALUES ($1, $2, $3)`,
			ArbitrumChainID, key.Address, evmNextNonce); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// RetireKey retires the active payer key of a network when no request of
// that network is in flight. The network is paused and its version bumped.
func (s *Store) RetireKey(ctx context.Context, network string, keyVersion int) error {
	tx, err := s.db.BeginTx(ctx, txRC)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	// Pause first (the row lock serializes with claims, which share-lock
	// it), then require that nothing is in flight.
	if _, err := tx.ExecContext(ctx, `UPDATE owner_payout_chain_state SET signing_paused = TRUE, state_version = state_version + 1,
		updated_at = clock_timestamp() WHERE network = $1`, network); err != nil {
		return err
	}
	var inflight int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM owner_payout_requests WHERE network = $1
		AND status IN ('reserved', 'signed', 'confirming', 'review')`, network).Scan(&inflight); err != nil {
		return err
	}
	if inflight != 0 {
		return errors.New("payout: a request of this network is in flight; it must settle before the key is retired")
	}
	res, err := tx.ExecContext(ctx, `UPDATE owner_payout_payer_keys SET retired_at = clock_timestamp()
		WHERE network = $1 AND key_version = $2 AND retired_at IS NULL`, network, keyVersion)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return errors.New("payout: no such active key")
	}
	return tx.Commit()
}

func isUniqueViolation(err error, constraint string) bool {
	var pqErr *pq.Error
	return errors.As(err, &pqErr) && pqErr.Code == "23505" && (constraint == "" || pqErr.Constraint == constraint)
}

// ClaimIsStale reports a reserved request whose claim is older than d
// (database clock).
func (s *Store) ClaimIsStale(ctx context.Context, id int64, d time.Duration) (bool, error) {
	var stale bool
	err := s.db.QueryRowContext(ctx, `SELECT status = 'reserved' AND reserved_at < clock_timestamp() - make_interval(secs => $2)
		FROM owner_payout_requests WHERE id = $1`, id, d.Seconds()).Scan(&stale)
	return stale, err
}

// StoredKey is one owner_payout_payer_keys row.
type StoredKey struct {
	PayerKey
	Retired bool
}

// PayerKeys lists every payer key (public keys only).
func (s *Store) PayerKeys(ctx context.Context) ([]StoredKey, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT network, key_version, public_key, retired_at IS NOT NULL FROM owner_payout_payer_keys ORDER BY network, key_version`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []StoredKey
	for rows.Next() {
		var k StoredKey
		if err := rows.Scan(&k.Network, &k.KeyVersion, &k.Address, &k.Retired); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// ReviewAndFreeze moves an in-flight request to review and freezes its
// network (and the EVM sender when given) in one transaction. Lock order:
// request → chain state → allocator.
func (s *Store) ReviewAndFreeze(ctx context.Context, requestID int64, reason, network, evmSender string, blockRefund bool) error {
	tx, err := s.db.BeginTx(ctx, txRC)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	cur, err := getRequest(ctx, tx, `id = $1 FOR UPDATE`, requestID)
	if err != nil {
		return err
	}
	if cur.Status != StatusSigned && cur.Status != StatusConfirming && cur.Status != StatusReview {
		return ErrBusy
	}
	reason = clipReason(reason)
	if _, err := tx.ExecContext(ctx, `UPDATE owner_payout_requests SET status = 'review', review_at = COALESCE(review_at, clock_timestamp()),
		status_reason = CASE WHEN status_reason LIKE $3 THEN status_reason ELSE $2 END,
		auto_refund_blocked_at = CASE WHEN $4 THEN COALESCE(auto_refund_blocked_at, clock_timestamp()) ELSE auto_refund_blocked_at END
		WHERE id = $1`, cur.ID, reason, ContradictionReasonPrefix+"%", blockRefund); err != nil {
		return err
	}
	if err := freezeChainTx(ctx, tx, network, reason); err != nil {
		return err
	}
	if evmSender != "" {
		if _, err := tx.ExecContext(ctx, `UPDATE owner_payout_evm_senders
			SET frozen_at = COALESCE(frozen_at, clock_timestamp()), frozen_reason = COALESCE(frozen_reason, $3), updated_at = clock_timestamp()
			WHERE chain_id = $1 AND sender = $2`, ArbitrumChainID, evmSender, reason); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// sameAddress compares addresses: case-insensitive on Arbitrum only,
// exact on Solana (base58 is case-sensitive).
func sameAddress(network, a, b string) bool {
	if network == NetworkArbitrum {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// ContradictionReasonPrefix marks a request that saw contradictory chain
// evidence: it stays in review and is never refunded automatically.
const ContradictionReasonPrefix = "contradictory chain evidence"

// AnchorState is the owner request and status of a remembered attempt.
type AnchorState struct {
	RequestID int64
	Status    string
}

// AnchorStatuses looks up remembered attempt tx ids in one query; absent
// ids are missing from the result.
func (s *Store) AnchorStatuses(ctx context.Context, network string, txIDs []string) (map[string]AnchorState, error) {
	out := map[string]AnchorState{}
	if len(txIDs) == 0 {
		return out, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT a.tx_id, r.id, r.status FROM owner_payout_attempts a
		JOIN owner_payout_intents i ON i.id = a.intent_id JOIN owner_payout_requests r ON r.id = i.request_id
		WHERE a.network = $1 AND a.tx_id = ANY($2)`, network, pq.Array(txIDs))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var tx string
		var st AnchorState
		if err := rows.Scan(&tx, &st.RequestID, &st.Status); err != nil {
			return nil, err
		}
		out[tx] = st
	}
	return out, rows.Err()
}

// singletonKey is the payer singleton advisory lock (one bigint key:
// pg_locks shows classid 0, objid = key, objsubid 1).
const singletonKey = 1885436271

// Singleton is the process-wide payer lock: a session advisory lock held
// on a dedicated connection for the life of the process. Exactly one payer
// process may run (two payers after a database rollback could each see
// a different past and double-pay). Every signing and send transaction
// re-checks in pg_locks that this connection's backend still holds it.
type Singleton struct {
	conn *sql.Conn
	pid  int
	lost chan struct{}
	once sync.Once
	stop chan struct{}
}

// ErrSingletonHeld: another payer process holds the lock.
var ErrSingletonHeld = errors.New("payout: another payer process is running (payer singleton lock is held)")

// ErrSingletonLost: this process no longer holds the payer singleton lock.
var ErrSingletonLost = errors.New("payout: the payer singleton lock is no longer held; stopping")

// AcquireSingleton takes the lock or fails with ErrSingletonHeld, and
// makes this store's signing / send transactions check it. The lock
// connection is also probed every interval; a failed probe or check
// closes Lost().
func (s *Store) AcquireSingleton(ctx context.Context, interval time.Duration) (*Singleton, error) {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	var ok bool
	if err := conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock($1)`, int64(singletonKey)).Scan(&ok); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if !ok {
		_ = conn.Close()
		return nil, ErrSingletonHeld
	}
	sg := &Singleton{conn: conn, lost: make(chan struct{}), stop: make(chan struct{})}
	if err := conn.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&sg.pid); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if interval <= 0 {
		interval = 5 * time.Second
	}
	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-sg.stop:
				return
			case <-t.C:
				pctx, cancel := context.WithTimeout(context.Background(), interval)
				var one int
				err := conn.QueryRowContext(pctx, `SELECT 1`).Scan(&one)
				cancel()
				if err != nil {
					sg.markLost()
					return
				}
			}
		}
	}()
	s.mu.Lock()
	s.singleton = sg
	s.mu.Unlock()
	return sg, nil
}

func (sg *Singleton) markLost() { sg.once.Do(func() { close(sg.lost) }) }

// PID is the backend pid of the lock connection.
func (sg *Singleton) PID() int { return sg.pid }

// checkSingletonTx: inside a signing / send transaction, the lock
// connection's backend still holds the payer singleton lock (pg_locks), so
// a lost lock is noticed at once, not at the next probe.
func (s *Store) checkSingletonTx(ctx context.Context, tx *sql.Tx) error {
	s.mu.Lock()
	sg := s.singleton
	s.mu.Unlock()
	if sg == nil {
		return nil
	}
	var held bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_locks WHERE locktype = 'advisory' AND granted
		AND classid = 0 AND objid = $1 AND objsubid = 1 AND pid = $2)`, int64(singletonKey), sg.pid).Scan(&held); err != nil {
		return err
	}
	if !held {
		sg.markLost()
		return ErrSingletonLost
	}
	return nil
}

// Lost is closed when the lock is known to be lost.
func (sg *Singleton) Lost() <-chan struct{} { return sg.lost }

// Alive reports that the lock was held as of the last probe or check.
func (sg *Singleton) Alive() bool {
	select {
	case <-sg.lost:
		return false
	default:
		return true
	}
}

// Release unlocks and closes the connection.
func (sg *Singleton) Release() {
	close(sg.stop)
	_, _ = sg.conn.ExecContext(context.Background(), `SELECT pg_advisory_unlock($1)`, int64(singletonKey))
	_ = sg.conn.Close()
}
