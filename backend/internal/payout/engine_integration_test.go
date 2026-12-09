//go:build integration

package payout_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/mr-tron/base58"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/chain"
	"github.com/Wei-Shaw/sub2api/internal/payout"
)

// ---- fixture: committed rows, hard-deleted in t.Cleanup ----

const (
	evmPayer = "0x00000000000000000000000000000000000000a1"
	evmDest  = "0x5aAeb6053F3E94C9b9A09f33669435E7Ef1BeAed"
	solDest  = "9WzDXwBbmkg8ZTbNMqUxvQRAyrZzDsGYdLVL9zYtAWWM"
	usdcArb  = "0xaf88d065e77c8cc2239327c5edb3a432268e5831"
	usdcSol  = "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v"
)

// Fake 32-byte values in base58 built at run time (no literal keys).
func b58(tag string) string {
	h := sha256.Sum256([]byte("payout-test/" + tag))
	return base58.Encode(h[:])
}

var (
	solPayer  = b58("payer")
	hotATA    = b58("hot-ata")
	blockhash = b58("blockhash")
)

func solDestATA(t *testing.T) string {
	t.Helper()
	ata, err := chain.SolanaATA(solDest, usdcSol, chain.SolanaTokenProgram)
	require.NoError(t, err)
	return ata
}

func resetDB(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	tx, err := testDB.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	for _, q := range []string{
		"SET LOCAL session_replication_role = replica",
		"DELETE FROM owner_payout_attempts",
		"DELETE FROM owner_payout_intents",
		"DELETE FROM owner_payout_requests",
		"DELETE FROM owner_payout_destinations",
		"DELETE FROM owner_payout_daily_quota",
		"DELETE FROM owner_payout_evm_senders",
		"DELETE FROM owner_payout_payer_keys",
		"DELETE FROM owner_payout_chain_state",
		"DELETE FROM owner_earning_entries WHERE kind IN ('payout', 'payout_refund')",
		"DELETE FROM owner_earning_wallets",
		"DELETE FROM settings WHERE key LIKE 'owner_payout_%'",
		"DELETE FROM users WHERE email LIKE 'payout-it-%'",
	} {
		_, err := tx.ExecContext(ctx, q)
		require.NoError(t, err, q)
	}
	require.NoError(t, tx.Commit())
}

type fixture struct {
	t     *testing.T
	ctx   context.Context
	store *payout.Store
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	resetDB(t)
	t.Cleanup(func() { resetDB(t) })
	f := &fixture{t: t, ctx: context.Background(), store: payout.NewStore(testDB)}
	f.setting(payout.SettingEnabled, "true")
	f.exec(`INSERT INTO owner_payout_payer_keys (network, key_version, public_key) VALUES ('arbitrum-one', 1, $1), ('solana-mainnet', 1, $2)`, evmPayer, solPayer)
	f.exec(`INSERT INTO owner_payout_chain_state (network, payouts_enabled) VALUES ('arbitrum-one', TRUE), ('solana-mainnet', TRUE)`)
	f.exec(`INSERT INTO owner_payout_evm_senders (chain_id, sender, next_nonce) VALUES (42161, $1, 7)`, evmPayer)
	return f
}

func (f *fixture) exec(q string, args ...any) {
	f.t.Helper()
	_, err := testDB.ExecContext(f.ctx, q, args...)
	require.NoError(f.t, err, q)
}

// replica runs one statement with triggers bypassed (fixture surgery).
func (f *fixture) replica(q string, args ...any) {
	f.t.Helper()
	tx, err := testDB.BeginTx(f.ctx, nil)
	require.NoError(f.t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(f.ctx, "SET LOCAL session_replication_role = replica")
	require.NoError(f.t, err)
	_, err = tx.ExecContext(f.ctx, q, args...)
	require.NoError(f.t, err, q)
	require.NoError(f.t, tx.Commit())
}

// setting writes a settings row; the admin switch is mirrored into every
// chain state row with a version bump, as the BE-1 admin path does.
func (f *fixture) setting(k, v string) {
	f.exec(`INSERT INTO settings (key, value) VALUES ($1, $2) ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, k, v)
	if k == payout.SettingEnabled {
		f.exec(`UPDATE owner_payout_chain_state SET payouts_enabled = $1, state_version = state_version + 1`, v == "true")
	}
}

// request inserts a queued request (owner, usable destination, payout
// entry; no quota since migration 145, a threshold snapshot far above it)
// with triggers bypassed, as the server would have created it; createdAgo
// shifts its creation into the past.
func (f *fixture) request(network string, cents int64, createdAgo time.Duration) int64 {
	f.t.Helper()
	return f.requestAs(network, cents, createdAgo, payout.StatusQueued, 100000000)
}

// pending inserts a request waiting for approval (above a $200 snapshot).
func (f *fixture) pending(network string, cents int64) int64 {
	f.t.Helper()
	require.Greater(f.t, cents, int64(20000))
	return f.requestAs(network, cents, 0, payout.StatusPendingApproval, 20000)
}

// approve is an administrator's approval (pending_approval → queued with
// the audit), as the server writes it.
func (f *fixture) approve(id int64) {
	f.t.Helper()
	f.exec(`UPDATE owner_payout_requests SET status = 'queued', approval_decision = 'approved', decided_by_admin_id = 1,
		decided_at = clock_timestamp() WHERE id = $1 AND status = 'pending_approval'`, id)
}

func (f *fixture) requestAs(network string, cents int64, createdAgo time.Duration, status string, thresholdCents int64) int64 {
	f.t.Helper()
	id, commit := f.requestTx(network, cents, createdAgo, status, thresholdCents)
	commit()
	return id
}

// requestTx inserts the request in a transaction the caller commits later
// (an id taken before a later id commits).
func (f *fixture) requestTx(network string, cents int64, createdAgo time.Duration, status string, thresholdCents int64) (int64, func()) {
	f.t.Helper()
	tx, err := testDB.BeginTx(f.ctx, nil)
	require.NoError(f.t, err)
	_, err = tx.ExecContext(f.ctx, "SET LOCAL session_replication_role = replica")
	require.NoError(f.t, err)
	var uid int64
	require.NoError(f.t, tx.QueryRowContext(f.ctx, `INSERT INTO users (email, password_hash) VALUES ($1, 'TEST_ONLY') RETURNING id`,
		"payout-it-"+uuid.NewString()+"@example.invalid").Scan(&uid))
	addr, contract, tokenAcct := evmDest, usdcArb, any(nil)
	if network == payout.NetworkSolana {
		addr, contract, tokenAcct = solDest, usdcSol, solDestATA(f.t)
	}
	var destID int64
	require.NoError(f.t, tx.QueryRowContext(f.ctx, `INSERT INTO owner_payout_destinations (user_id, network, asset, address, token_account, created_at, usable_at)
		VALUES ($1, $2, 'USDC', $3, $4, now() - interval '3 days', now() - interval '2 days') RETURNING id`, uid, network, addr, tokenAcct).Scan(&destID))
	amount := fmt.Sprintf("%d.%02d", cents/100, cents%100)
	var entryID int64
	require.NoError(f.t, tx.QueryRowContext(f.ctx, `INSERT INTO owner_earning_entries (owner_user_id, kind, amount) VALUES ($1, 'payout', -($2::numeric)) RETURNING id`,
		uid, amount).Scan(&entryID))
	var id int64
	require.NoError(f.t, tx.QueryRowContext(f.ctx, `INSERT INTO owner_payout_requests (owner_user_id, request_id, requested_amount, destination_id, network, asset,
			asset_contract, address, token_account, amount_cents, amount_units, amount, status, approval_threshold_cents_at_create,
			payout_entry_id, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, 'USDC', $6, $7, $8, $9, $13, $10::numeric, $14, $15,
			$12, clock_timestamp() - $11::interval, clock_timestamp() - $11::interval)
		RETURNING id`, uid, uuid.NewString(), fmt.Sprint(cents), destID, network, contract, addr, tokenAcct, cents, amount,
		fmt.Sprintf("%d seconds", int64(createdAgo.Seconds())), entryID, cents*10000, status, thresholdCents).Scan(&id))
	return id, func() { require.NoError(f.t, tx.Commit()) }
}

func (f *fixture) req(id int64) *payout.Request {
	f.t.Helper()
	r, err := f.store.Request(f.ctx, id)
	require.NoError(f.t, err)
	return r
}

func (f *fixture) count(q string, args ...any) int {
	f.t.Helper()
	var n int
	require.NoError(f.t, testDB.QueryRowContext(f.ctx, q, args...).Scan(&n))
	return n
}

func (f *fixture) attempts(id int64) []payout.Attempt {
	f.t.Helper()
	rows, err := testDB.QueryContext(f.ctx, `SELECT a.tx_id, a.signed_tx, a.state, a.broadcast_count FROM owner_payout_attempts a
		JOIN owner_payout_intents i ON i.id = a.intent_id WHERE i.request_id = $1 ORDER BY a.id`, id)
	require.NoError(f.t, err)
	defer func() { _ = rows.Close() }()
	var out []payout.Attempt
	for rows.Next() {
		var a payout.Attempt
		require.NoError(f.t, rows.Scan(&a.TxID, &a.SignedTx, &a.State, &a.BroadcastCount))
		out = append(out, a)
	}
	return out
}

func (f *fixture) frozen(network string) bool {
	return f.count(`SELECT count(*) FROM owner_payout_chain_state WHERE network = $1 AND frozen_at IS NOT NULL`, network) == 1
}

// ---- fakes ----

type fakeChain struct {
	network string
	mu      sync.Mutex

	nonce        uint64
	preflightErr func(call int) error
	preCalls     int
	outcome      func(att payout.Attempt) (payout.Outcome, error)
	broadcastErr func(n int) error
	broadcasts   [][]byte
	walletOK     bool
	walletReason string
	walletErr    error
	simulateErr  error
	identityErr  error
	observe      bool // implement history observation (ObservedKnown)
	observed     []string
	extraSeen    []string               // signatures the scan "matched to the ledger" in addition
	balances     *payout.WalletBalances // nil: the idle check reads zeros
	// tokenBalance: the hot wallet's token units seen by Preflight (nil =
	// plenty); a request above it waits (NotReady), as the real chains do.
	tokenBalance *big.Int
	balanceCalls int
	balanceGate  chan struct{} // non-nil: Balances blocks until it is closed
}

func (c *fakeChain) Balances(context.Context, payout.PayerKey, string) (payout.WalletBalances, error) {
	if c.balanceGate != nil {
		<-c.balanceGate
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.balanceCalls++
	if c.balances == nil {
		return payout.WalletBalances{Token: big.NewInt(0), Native: big.NewInt(0)}, nil
	}
	return *c.balances, nil
}

func (c *fakeChain) balanceReads() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.balanceCalls
}

type sentTexts struct {
	mu   sync.Mutex
	msgs []string
}

func (s *sentTexts) Send(_ context.Context, text string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.msgs = append(s.msgs, text)
	return nil
}

func (s *sentTexts) all() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.msgs...)
}

func (c *fakeChain) ObservedKnown(string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.observe {
		return nil
	}
	return append([]string(nil), c.observed...)
}

func (c *fakeChain) CheckIdentity(context.Context) error { return c.identityErr }

func newFakeChain(network string) *fakeChain {
	return &fakeChain{network: network, nonce: 7, walletOK: true,
		outcome: func(payout.Attempt) (payout.Outcome, error) {
			return payout.Outcome{Kind: payout.OutcomeNotFinal, Reason: "not mined yet", Rebroadcast: true}, nil
		}}
}

func (c *fakeChain) Network() string { return c.network }

func (c *fakeChain) Preflight(_ context.Context, req payout.Request, _ payout.PayerKey) (*payout.Preflight, error) {
	c.mu.Lock()
	c.preCalls++
	n := c.preCalls
	c.mu.Unlock()
	pre := &payout.Preflight{TokenBalance: big.NewInt(1e12), NativeBalance: big.NewInt(1e18)}
	if c.preflightErr != nil {
		if err := c.preflightErr(n); err != nil {
			return pre, err
		}
	}
	if c.tokenBalance != nil {
		pre.TokenBalance = new(big.Int).Set(c.tokenBalance)
		if big.NewInt(req.AmountUnits).Cmp(c.tokenBalance) > 0 {
			return pre, &payout.NotReady{Reason: "hot wallet " + req.Asset + " balance is below the payout amount; waiting for a manual top-up"}
		}
	}
	if c.network == payout.NetworkArbitrum {
		pre.NonceLatest, pre.NoncePending, pre.NonceFinalized = c.nonce, c.nonce, c.nonce
		pre.GasLimit, pre.MaxFeePerGas, pre.MaxPriorityFeePerGas = 100_000, big.NewInt(30_000_000), big.NewInt(0)
	} else {
		pre.SourceTokenAcct, pre.ComputeUnitLimit, pre.ComputeUnitPrice = hotATA, 60_000, 1_000
	}
	return pre, nil
}

func (c *fakeChain) PrepareSolana(context.Context) (string, uint64, uint64, error) {
	return blockhash, 1000, 900, nil
}

func (c *fakeChain) Simulate(context.Context, payout.TxPlan, []byte) error { return c.simulateErr }

func (c *fakeChain) Outcome(_ context.Context, _ payout.Request, _ payout.Intent, att payout.Attempt) (payout.Outcome, error) {
	return c.outcome(att)
}

func (c *fakeChain) Broadcast(_ context.Context, raw []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.broadcasts = append(c.broadcasts, append([]byte(nil), raw...))
	if c.broadcastErr != nil {
		return c.broadcastErr(len(c.broadcasts))
	}
	return nil
}

func (c *fakeChain) CheckWallet(_ context.Context, _ payout.PayerKey, v payout.WalletLedgerView) (bool, string, error) {
	c.mu.Lock()
	c.observed = c.observed[:0]
	for id := range v.KnownTxIDs {
		c.observed = append(c.observed, id)
	}
	c.observed = append(c.observed, c.extraSeen...)
	c.mu.Unlock()
	return c.walletOK, c.walletReason, c.walletErr
}

func (c *fakeChain) sent() [][]byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([][]byte(nil), c.broadcasts...)
}

// fakeSigner "signs" by serializing the plan; mutate lets a test corrupt it.
type fakeSigner struct {
	key    payout.PayerKey
	mutate func(p *payout.TxPlan)
	signs  int
	mu     sync.Mutex
}

func (s *fakeSigner) Key() payout.PayerKey { return s.key }

func (s *fakeSigner) Unsigned(p payout.TxPlan) ([]byte, error) {
	b, err := json.Marshal(p)
	return append([]byte("unsigned:"), b...), err
}

func (s *fakeSigner) Sign(p payout.TxPlan) ([]byte, error) {
	s.mu.Lock()
	s.signs++
	s.mu.Unlock()
	if s.mutate != nil {
		s.mutate(&p)
	}
	return json.Marshal(p)
}

func (s *fakeSigner) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.signs
}

type fakeVerifier struct{}

func (fakeVerifier) Verify(raw []byte, want payout.TxPlan) (payout.Verified, error) {
	var got payout.TxPlan
	if err := json.Unmarshal(raw, &got); err != nil {
		return payout.Verified{}, err
	}
	if got.Network != want.Network || got.Sender != want.Sender || got.Recipient != want.Recipient || got.Contract != want.Contract ||
		got.AmountUnits != want.AmountUnits || got.Nonce != want.Nonce || got.Blockhash != want.Blockhash || got.RequestID != want.RequestID {
		return payout.Verified{}, errors.New("fake verify: mismatch")
	}
	v := payout.Verified{MaxFeeNative: big.NewInt(100_000), Signer: got.Sender}
	if want.Network == payout.NetworkArbitrum {
		h := sha256.Sum256(raw)
		v.TxID = "0x" + hex.EncodeToString(h[:])
	} else {
		h := sha512.Sum512(raw)
		v.TxID = base58.Encode(h[:])
	}
	return v, nil
}

func engineFor(f *fixture, c *fakeChain, s *fakeSigner, tweak func(*payout.Config)) *payout.Engine {
	cfg := payout.Config{StaleClaim: time.Nanosecond, SolanaStartupHold: 0, EVMRebroadcast: time.Nanosecond, SolanaRebroadcast: time.Nanosecond,
		Logf: f.t.Logf}
	if tweak != nil {
		tweak(&cfg)
	}
	setup := payout.NetworkSetup{Chain: c, Signer: s, Verifier: fakeVerifier{}, MaxTxFee: big.NewInt(1_000_000), MaxDailyAttempts: 50, FeeAsset: "ETH",
		Trusted: []string{evmPayer, solPayer}}
	if c.network == payout.NetworkSolana {
		setup.FeeAsset = "SOL"
	}
	return payout.NewEngine(f.store, payout.NewNotifier(nil, f.t.Logf), cfg, map[string]payout.NetworkSetup{c.network: setup})
}

func evmSigner() *fakeSigner {
	return &fakeSigner{key: payout.PayerKey{Network: payout.NetworkArbitrum, Address: evmPayer, KeyVersion: 1}}
}

func solSigner() *fakeSigner {
	return &fakeSigner{key: payout.PayerKey{Network: payout.NetworkSolana, Address: solPayer, KeyVersion: 1}}
}

func exact(fee int64) func(payout.Attempt) (payout.Outcome, error) {
	return func(att payout.Attempt) (payout.Outcome, error) {
		return payout.Outcome{Kind: payout.OutcomeFinalExact, Fee: big.NewInt(fee), Evidence: map[string]any{"tx_id": att.TxID}}, nil
	}
}

// ---- tests ----

func TestEngineEVMHappyPath(t *testing.T) {
	f := newFixture(t)
	id := f.request(payout.NetworkArbitrum, 1234, 0)
	c, s := newFakeChain(payout.NetworkArbitrum), evmSigner()
	e := engineFor(f, c, s, nil)

	e.Step(f.ctx) // recovery + claim + sign + persist + first broadcast
	r := f.req(id)
	require.Equal(t, payout.StatusConfirming, r.Status)
	atts := f.attempts(id)
	require.Len(t, atts, 1)
	require.Equal(t, payout.AttemptBroadcast, atts[0].State)
	require.Equal(t, 1, atts[0].BroadcastCount)
	sent := c.sent()
	require.Len(t, sent, 1)
	require.True(t, bytes.Equal(sent[0], atts[0].SignedTx), "broadcast bytes must be the persisted bytes")
	// Nonce 7 allocated to the intent; allocator moved to 8.
	require.Equal(t, 1, f.count(`SELECT count(*) FROM owner_payout_intents WHERE request_id = $1 AND evm_nonce = 7 AND state = 'active'`, id))
	require.Equal(t, 1, f.count(`SELECT count(*) FROM owner_payout_evm_senders WHERE next_nonce = 8`))
	require.Equal(t, 0, f.count(`SELECT count(*) FROM owner_payout_chain_state WHERE network = 'arbitrum-one' AND signing_paused`))

	c.outcome = exact(4242)
	e.Step(f.ctx)
	r = f.req(id)
	require.Equal(t, payout.StatusPaid, r.Status)
	require.Equal(t, 1, f.count(`SELECT count(*) FROM owner_payout_requests WHERE id = $1 AND final_tx_id = $2 AND fee_native_units = 4242 AND fee_asset = 'ETH'`, id, atts[0].TxID))
	require.Equal(t, 1, f.count(`SELECT count(*) FROM owner_payout_intents WHERE request_id = $1 AND state = 'closed'`, id))
	require.Equal(t, 1, s.count())
	require.Equal(t, 0, f.count(`SELECT count(*) FROM owner_earning_entries WHERE kind = 'payout_refund'`))
}

func TestEngineCrashBeforePersistVoidsAndResignsSameNonce(t *testing.T) {
	f := newFixture(t)
	id := f.request(payout.NetworkArbitrum, 1500, 0)
	c, s := newFakeChain(payout.NetworkArbitrum), evmSigner()
	e := engineFor(f, c, s, nil)
	payout.SetTestHooks(e, nil, func() { panic("crash after sign, before persist") }, nil)
	require.Panics(t, func() { e.Step(f.ctx) })
	r := f.req(id)
	require.Equal(t, payout.StatusReserved, r.Status)
	require.Empty(t, f.attempts(id))
	require.Empty(t, c.sent(), "nothing may leave the process before the bytes are persisted")

	// A new process: the stale claim is voided (nonce reusable), then re-signed.
	e2 := engineFor(f, c, s, nil)
	e2.Step(f.ctx) // voids
	require.Equal(t, payout.StatusQueued, f.req(id).Status)
	require.Equal(t, 1, f.count(`SELECT count(*) FROM owner_payout_intents WHERE request_id = $1 AND state = 'voided' AND evm_nonce = 7`, id))
	e2.Step(f.ctx) // reclaims with the voided nonce 7
	require.Equal(t, payout.StatusConfirming, f.req(id).Status)
	require.Equal(t, 1, f.count(`SELECT count(*) FROM owner_payout_intents WHERE request_id = $1 AND state = 'active' AND evm_nonce = 7`, id))
	require.Equal(t, 1, f.count(`SELECT count(*) FROM owner_payout_evm_senders WHERE next_nonce = 8`))
	require.Len(t, f.attempts(id), 1)
	require.Len(t, c.sent(), 1)
}

func TestEngineCrashAfterPersistBroadcastsStoredBytes(t *testing.T) {
	f := newFixture(t)
	id := f.request(payout.NetworkArbitrum, 1500, 0)
	c, s := newFakeChain(payout.NetworkArbitrum), evmSigner()
	e := engineFor(f, c, s, nil)
	payout.SetTestHooks(e, nil, nil, func() error { panic("crash after persist, before broadcast") })
	require.Panics(t, func() { e.Step(f.ctx) })
	require.Equal(t, payout.StatusSigned, f.req(id).Status)
	atts := f.attempts(id)
	require.Len(t, atts, 1)
	require.Equal(t, payout.AttemptSigned, atts[0].State)
	require.Empty(t, c.sent())

	e2 := engineFor(f, c, s, nil)
	e2.Step(f.ctx)
	require.Equal(t, payout.StatusConfirming, f.req(id).Status)
	sent := c.sent()
	require.Len(t, sent, 1)
	require.True(t, bytes.Equal(sent[0], atts[0].SignedTx))
	require.Equal(t, 1, s.count(), "never re-signed after the bytes were persisted")
	require.Len(t, f.attempts(id), 1)
}

func TestEnginePersistCommitUnknownIsResolvedFromDB(t *testing.T) {
	f := newFixture(t)
	id := f.request(payout.NetworkArbitrum, 1500, 0)
	c, s := newFakeChain(payout.NetworkArbitrum), evmSigner()
	e := engineFor(f, c, s, nil)
	// The persist committed but the caller saw an error (connection lost).
	payout.SetTestHooks(e, nil, nil, func() error { return errors.New("connection reset during commit") })
	e.Step(f.ctx)
	require.Equal(t, payout.StatusConfirming, f.req(id).Status)
	require.Len(t, f.attempts(id), 1)
	require.Len(t, c.sent(), 1)
}

func TestEngineBroadcastTimeoutThenSuccess(t *testing.T) {
	f := newFixture(t)
	id := f.request(payout.NetworkArbitrum, 1500, 0)
	c, s := newFakeChain(payout.NetworkArbitrum), evmSigner()
	c.broadcastErr = func(n int) error {
		if n == 1 {
			return &chain.RPCCallError{Method: "eth_sendRawTransaction", Kind: chain.RPCKindTimeout}
		}
		return nil
	}
	e := engineFor(f, c, s, nil)
	e.Step(f.ctx)
	require.Equal(t, payout.StatusConfirming, f.req(id).Status, "a broadcast error is never 'not sent'")
	e.Step(f.ctx) // not final → rebroadcast the same bytes
	sent := c.sent()
	require.Len(t, sent, 2)
	require.True(t, bytes.Equal(sent[0], sent[1]))
	c.outcome = exact(1)
	e.Step(f.ctx)
	require.Equal(t, payout.StatusPaid, f.req(id).Status)
	require.Equal(t, 1, s.count())
	require.Equal(t, 2, f.attempts(id)[0].BroadcastCount)
}

func TestEngineRPCErrorsChangeNothing(t *testing.T) {
	f := newFixture(t)
	id := f.request(payout.NetworkArbitrum, 1500, 0)
	c, s := newFakeChain(payout.NetworkArbitrum), evmSigner()
	e := engineFor(f, c, s, nil)
	e.Step(f.ctx)
	for _, status := range []int{500, 502, 429} {
		c.outcome = func(payout.Attempt) (payout.Outcome, error) {
			return payout.Outcome{}, &chain.RPCCallError{Method: "eth_getTransactionReceipt", Kind: chain.RPCKindHTTPStatus, HTTPStatus: status}
		}
		e.Step(f.ctx)
		require.Equal(t, payout.StatusConfirming, f.req(id).Status)
	}
	// Preflight RPC failure on a queued request: stays queued, no claim.
	id2 := f.request(payout.NetworkSolana, 1500, 0)
	sc := newFakeChain(payout.NetworkSolana)
	sc.preflightErr = func(int) error {
		return &chain.RPCCallError{Method: "getAccountInfo", Kind: chain.RPCKindHTTPStatus, HTTPStatus: 503}
	}
	engineFor(f, sc, solSigner(), nil).Step(f.ctx)
	require.Equal(t, payout.StatusQueued, f.req(id2).Status)
	require.Equal(t, 0, f.count(`SELECT count(*) FROM owner_payout_intents WHERE request_id = $1`, id2))
}

func TestStoreTwoPayersRaceExactlyOneSigns(t *testing.T) {
	f := newFixture(t)
	f.exec(`UPDATE owner_payout_chain_state SET signing_paused = FALSE`)
	id := f.request(payout.NetworkArbitrum, 1500, 0)
	key := payout.PayerKey{Network: payout.NetworkArbitrum, Address: evmPayer, KeyVersion: 1}
	queued := *f.req(id)

	// Two claims of the same queued request on separate connections.
	type res struct {
		r   *payout.Request
		i   *payout.Intent
		err error
	}
	results := make(chan res, 2)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for k := 0; k < 2; k++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			r, i, err := f.store.Claim(f.ctx, payout.ClaimInput{Request: queued, Key: key, NonceLatest: 7, NoncePending: 7, NonceFinalized: 7})
			results <- res{r, i, err}
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	var won []res
	for x := range results {
		if x.err == nil {
			won = append(won, x)
		} else {
			require.ErrorIs(t, x.err, payout.ErrBusy)
		}
	}
	require.Len(t, won, 1)

	// Two processes both holding the winning claim persist different bytes.
	r, it := won[0].r, won[0].i
	errs := make(chan error, 2)
	start2 := make(chan struct{})
	var wg2 sync.WaitGroup
	for k := 0; k < 2; k++ {
		wg2.Add(1)
		go func(k int) {
			defer wg2.Done()
			<-start2
			h := sha256.Sum256([]byte(fmt.Sprint("bytes-", k)))
			_, err := f.store.PersistSigned(f.ctx, payout.PersistInput{Request: *r, Intent: *it, Key: key,
				TxID: "0x" + hex.EncodeToString(h[:]), SignedTx: []byte(fmt.Sprint("bytes-", k)), MaxFeeNative: big.NewInt(1)})
			errs <- err
		}(k)
	}
	close(start2)
	wg2.Wait()
	close(errs)
	ok := 0
	for err := range errs {
		if err == nil {
			ok++
		}
	}
	require.Equal(t, 1, ok)
	require.Len(t, f.attempts(id), 1)

	// Engine level: two engines stepping concurrently sign once.
	id2 := f.request(payout.NetworkSolana, 1700, 0)
	c := newFakeChain(payout.NetworkSolana)
	s1, s2 := solSigner(), solSigner()
	e1, e2 := engineFor(f, c, s1, nil), engineFor(f, c, s2, nil)
	var wg3 sync.WaitGroup
	for _, e := range []*payout.Engine{e1, e2} {
		wg3.Add(1)
		go func(e *payout.Engine) {
			defer wg3.Done()
			for n := 0; n < 3; n++ {
				e.Step(f.ctx)
			}
		}(e)
	}
	wg3.Wait()
	require.Len(t, f.attempts(id2), 1)
}

func TestEnginePauseBetweenClaimAndSign(t *testing.T) {
	for _, tc := range []struct {
		name  string
		pause func(f *fixture)
	}{
		{"master switch off", func(f *fixture) { f.setting(payout.SettingEnabled, "false") }},
		{"pause and resume (version bump)", func(f *fixture) {
			f.exec(`UPDATE owner_payout_chain_state SET state_version = state_version + 2 WHERE network = 'arbitrum-one'`)
		}},
		{"chain frozen", func(f *fixture) {
			f.exec(`UPDATE owner_payout_chain_state SET frozen_at = now(), frozen_reason = 'test' WHERE network = 'arbitrum-one'`)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			id := f.request(payout.NetworkArbitrum, 1500, 0)
			c, s := newFakeChain(payout.NetworkArbitrum), evmSigner()
			e := engineFor(f, c, s, nil)
			payout.SetTestHooks(e, func() { tc.pause(f) }, nil, nil)
			e.Step(f.ctx)
			r := f.req(id)
			require.Equal(t, payout.StatusQueued, r.Status, "claim voided")
			require.Contains(t, r.StatusReason, "paused before signing")
			require.Equal(t, 0, s.count(), "the key is never used after a pause committed")
			require.Empty(t, f.attempts(id))
			require.Empty(t, c.sent())
			require.Equal(t, 1, f.count(`SELECT count(*) FROM owner_payout_intents WHERE request_id = $1 AND state = 'voided'`, id))
		})
	}
}

func TestEngineSolanaATAClosedBeforeSign(t *testing.T) {
	f := newFixture(t)
	id := f.request(payout.NetworkSolana, 1500, 0)
	c, s := newFakeChain(payout.NetworkSolana), solSigner()
	c.preflightErr = func(call int) error {
		if call >= 2 { // the re-check right before signing
			return &payout.NotReady{Reason: "destination token account does not exist (the platform never creates token accounts)"}
		}
		return nil
	}
	e := engineFor(f, c, s, nil)
	e.Step(f.ctx)
	r := f.req(id)
	require.Equal(t, payout.StatusQueued, r.Status)
	require.Contains(t, r.StatusReason, "token account does not exist")
	require.Equal(t, 0, s.count())
	require.Empty(t, f.attempts(id))
	// Simulation failure is handled the same way.
	c.preflightErr = nil
	c.simulateErr = &payout.NotReady{Reason: "the token transfer fails in simulation"}
	e.Step(f.ctx)
	require.Equal(t, payout.StatusQueued, f.req(id).Status)
	require.Equal(t, 0, s.count())
}

func TestEngineInsufficientBalanceStaysQueued(t *testing.T) {
	f := newFixture(t)
	id := f.request(payout.NetworkArbitrum, 1500, 0)
	c, s := newFakeChain(payout.NetworkArbitrum), evmSigner()
	c.preflightErr = func(int) error {
		return &payout.NotReady{Reason: "hot wallet ETH is below the worst-case gas fee; waiting for a manual top-up", Global: true}
	}
	e := engineFor(f, c, s, nil)
	e.Step(f.ctx)
	r := f.req(id)
	require.Equal(t, payout.StatusQueued, r.Status)
	require.Contains(t, r.StatusReason, "manual top-up")
	require.Equal(t, 0, f.count(`SELECT count(*) FROM owner_payout_intents`))
}

func TestEngineSolanaExpiredUnknownStaysReview(t *testing.T) {
	f := newFixture(t)
	id := f.request(payout.NetworkSolana, 1500, 0)
	c, s := newFakeChain(payout.NetworkSolana), solSigner()
	e := engineFor(f, c, s, nil)
	e.Step(f.ctx)
	require.Equal(t, payout.StatusConfirming, f.req(id).Status)
	c.outcome = func(att payout.Attempt) (payout.Outcome, error) {
		return payout.Outcome{Kind: payout.OutcomeExpiredUnknown, Reason: "blockhash expired and the signature is unknown",
			Evidence: map[string]any{"finalized_block_height": 1001}}, nil
	}
	e.Step(f.ctx)
	r := f.req(id)
	require.Equal(t, payout.StatusReview, r.Status)
	require.Zero(t, f.count(`SELECT count(*) FROM owner_earning_entries WHERE kind = 'payout_refund'`), "the money stays held")
	atts := f.attempts(id)
	require.Equal(t, payout.AttemptExpired, atts[0].State)
	require.Equal(t, 0, f.count(`SELECT count(*) FROM owner_earning_entries WHERE kind = 'payout_refund'`))
	// Further steps neither re-sign nor refund; the network stays blocked.
	f.request(payout.NetworkSolana, 1600, 0)
	for n := 0; n < 3; n++ {
		e.Step(f.ctx)
	}
	require.Equal(t, 1, s.count())
	require.Equal(t, payout.StatusReview, f.req(id).Status)
	require.Equal(t, 1, f.count(`SELECT count(*) FROM owner_payout_attempts`))
	require.Len(t, c.sent(), 1, "an expired attempt is never rebroadcast")
	// expired is not final: a later finalized success still settles it.
	c.outcome = exact(5000)
	e.Step(f.ctx)
	require.Equal(t, payout.StatusPaid, f.req(id).Status)

	// Signature found after all (late status) → paid on a fresh request.
	f2 := newFixture(t)
	id2 := f2.request(payout.NetworkSolana, 1500, 0)
	c2 := newFakeChain(payout.NetworkSolana)
	e2 := engineFor(f2, c2, solSigner(), nil)
	e2.Step(f2.ctx)
	c2.outcome = exact(5000)
	e2.Step(f2.ctx)
	require.Equal(t, payout.StatusPaid, f2.req(id2).Status)
	require.Equal(t, 1, f2.count(`SELECT count(*) FROM owner_payout_requests WHERE id = $1 AND fee_asset = 'SOL'`, id2))
}

func TestEngineEVMNonceConsumedByUnknownTx(t *testing.T) {
	// In flight: the intent's nonce is consumed at finalized by another tx.
	f := newFixture(t)
	id := f.request(payout.NetworkArbitrum, 1500, 0)
	c, s := newFakeChain(payout.NetworkArbitrum), evmSigner()
	e := engineFor(f, c, s, nil)
	e.Step(f.ctx)
	c.outcome = func(payout.Attempt) (payout.Outcome, error) {
		return payout.Outcome{Kind: payout.OutcomeNonceConsumedUnknown, Reason: "EVM nonce 7 is consumed at finalized but this transaction has no receipt"}, nil
	}
	e.Step(f.ctx)
	require.Equal(t, payout.StatusReview, f.req(id).Status)
	require.True(t, f.frozen(payout.NetworkArbitrum))
	require.Equal(t, 1, f.count(`SELECT count(*) FROM owner_payout_evm_senders WHERE frozen_at IS NOT NULL`))
	require.Equal(t, 0, f.count(`SELECT count(*) FROM owner_earning_entries WHERE kind = 'payout_refund'`))

	// Before a claim: the chain nonce is ahead of the ledger → freeze, no claim.
	f2 := newFixture(t)
	id2 := f2.request(payout.NetworkArbitrum, 1500, 0)
	c2 := newFakeChain(payout.NetworkArbitrum)
	c2.nonce = 8
	engineFor(f2, c2, evmSigner(), nil).Step(f2.ctx)
	require.Equal(t, payout.StatusQueued, f2.req(id2).Status)
	require.True(t, f2.frozen(payout.NetworkArbitrum))
	require.Equal(t, 0, f2.count(`SELECT count(*) FROM owner_payout_intents`))
}

func TestEngineFinalFailedRefundsOnlyWhenProven(t *testing.T) {
	f := newFixture(t)
	id := f.request(payout.NetworkArbitrum, 2500, 0)
	c, s := newFakeChain(payout.NetworkArbitrum), evmSigner()
	e := engineFor(f, c, s, nil)
	e.Step(f.ctx)
	// Not final / insufficient evidence: no refund.
	c.outcome = func(payout.Attempt) (payout.Outcome, error) {
		return payout.Outcome{Kind: payout.OutcomeInsufficient, Reason: "receipt does not belong to this transaction"}, nil
	}
	e.Step(f.ctx)
	require.Equal(t, payout.StatusConfirming, f.req(id).Status)
	c.outcome = func(payout.Attempt) (payout.Outcome, error) {
		return payout.Outcome{Kind: payout.OutcomeFinalFailed, Fee: big.NewInt(777), Evidence: map[string]any{"status": "0x0"}}, nil
	}
	e.Step(f.ctx)
	r := f.req(id)
	require.Equal(t, payout.StatusRefunded, r.Status)
	require.Equal(t, 1, f.count(`SELECT count(*) FROM owner_earning_entries e JOIN owner_payout_requests r ON r.refund_entry_id = e.id
		WHERE r.id = $1 AND e.kind = 'payout_refund' AND e.amount = 25.00`, id))
	require.Equal(t, payout.AttemptFailed, f.attempts(id)[0].State)
	require.Equal(t, 1, f.count(`SELECT count(*) FROM owner_earning_entries WHERE kind = 'payout_refund'`), "refunded once")
	require.Equal(t, 1, s.count())
	// Later rounds never refund it again.
	e.Step(f.ctx)
	e.Step(f.ctx)
	require.Equal(t, 1, f.count(`SELECT count(*) FROM owner_earning_entries WHERE kind = 'payout_refund'`))
	require.Equal(t, payout.StatusRefunded, f.req(id).Status)
}

func TestEngineAnomalousSuccessGoesToReview(t *testing.T) {
	f := newFixture(t)
	id := f.request(payout.NetworkArbitrum, 1500, 0)
	c, s := newFakeChain(payout.NetworkArbitrum), evmSigner()
	e := engineFor(f, c, s, nil)
	e.Step(f.ctx)
	c.outcome = func(payout.Attempt) (payout.Outcome, error) {
		return payout.Outcome{Kind: payout.OutcomeFinalAnomalous, Fee: big.NewInt(1), Reason: "final success with unexpected effects: 2 logs"}, nil
	}
	e.Step(f.ctx)
	r := f.req(id)
	require.Equal(t, payout.StatusReview, r.Status)
	require.True(t, f.frozen(payout.NetworkArbitrum))
	require.Equal(t, 0, f.count(`SELECT count(*) FROM owner_earning_entries WHERE kind = 'payout_refund'`))
	require.Equal(t, 0, f.count(`SELECT count(*) FROM owner_payout_requests WHERE status = 'paid'`))
}

func TestEngineVerificationFailureDiscardsSignature(t *testing.T) {
	f := newFixture(t)
	id := f.request(payout.NetworkArbitrum, 1500, 0)
	c, s := newFakeChain(payout.NetworkArbitrum), evmSigner()
	s.mutate = func(p *payout.TxPlan) { p.Recipient = "0x000000000000000000000000000000000000dead" }
	e := engineFor(f, c, s, nil)
	e.Step(f.ctx)
	r := f.req(id)
	require.Equal(t, payout.StatusQueued, r.Status)
	require.Contains(t, r.StatusReason, "independent verification")
	require.Empty(t, f.attempts(id))
	require.Empty(t, c.sent())
}

func TestEngineNoPrincipalCapButGasBudget(t *testing.T) {
	// Created yesterday, claimed today, with a former cap setting and quota
	// row that would have refused it: no principal cap any more.
	f := newFixture(t)
	f.setting("owner_payout_daily_cap_usd", "20")
	f.setting("owner_payout_max_usd", "10")
	f.exec(`INSERT INTO owner_payout_daily_quota (day, committed_cents) VALUES ((clock_timestamp() AT TIME ZONE 'UTC')::date, 1000)`)
	id := f.request(payout.NetworkArbitrum, 1500, 26*time.Hour)
	c := newFakeChain(payout.NetworkArbitrum)
	engineFor(f, c, evmSigner(), nil).Step(f.ctx)
	r := f.req(id)
	require.Equal(t, payout.StatusConfirming, r.Status)
	require.Equal(t, 1, f.count(`SELECT count(*) FROM owner_payout_daily_quota WHERE committed_cents = 1000`), "the retired quota table is not written")

	// Gas budget: one attempt per day allowed and already used.
	f2 := newFixture(t)
	id2 := f2.request(payout.NetworkSolana, 1500, 0)
	c2 := newFakeChain(payout.NetworkSolana)
	e2 := engineFor(f2, c2, solSigner(), nil)
	e2.Step(f2.ctx)
	c2.outcome = exact(1)
	e2.Step(f2.ctx)
	require.Equal(t, payout.StatusPaid, f2.req(id2).Status)
	id3 := f2.request(payout.NetworkSolana, 1500, 0)
	setup := payout.NetworkSetup{Chain: c2, Signer: solSigner(), Verifier: fakeVerifier{}, MaxTxFee: big.NewInt(100_000), MaxDailyAttempts: 1, FeeAsset: "SOL",
		Trusted: []string{solPayer}}
	e3 := payout.NewEngine(f2.store, nil, payout.Config{StaleClaim: time.Nanosecond, Logf: t.Logf}, map[string]payout.NetworkSetup{payout.NetworkSolana: setup})
	e3.Step(f2.ctx)
	r3 := f2.req(id3)
	require.Equal(t, payout.StatusQueued, r3.Status)
	require.Contains(t, r3.StatusReason, "gas budget")
}

func TestEngineKeyMismatchAndRecoveryFreeze(t *testing.T) {
	f := newFixture(t)
	id := f.request(payout.NetworkArbitrum, 1500, 0)
	c := newFakeChain(payout.NetworkArbitrum)
	wrong := &fakeSigner{key: payout.PayerKey{Network: payout.NetworkArbitrum, Address: evmPayer, KeyVersion: 2}}
	engineFor(f, c, wrong, nil).Step(f.ctx)
	require.Equal(t, payout.StatusQueued, f.req(id).Status)
	require.Equal(t, 1, f.count(`SELECT count(*) FROM owner_payout_chain_state WHERE network = 'arbitrum-one' AND signing_paused`))

	// Recovery: the wallet history does not match the ledger → frozen.
	c.walletOK, c.walletReason = false, "hot wallet nonce on chain is above the ledger"
	engineFor(f, c, evmSigner(), nil).Step(f.ctx)
	require.True(t, f.frozen(payout.NetworkArbitrum))
	require.Equal(t, payout.StatusQueued, f.req(id).Status)

	// Owner disabled / destination revoked: request waits with a reason.
	f2 := newFixture(t)
	id2 := f2.request(payout.NetworkArbitrum, 1500, 0)
	f2.exec(`UPDATE users SET status = 'disabled' WHERE id = (SELECT owner_user_id FROM owner_payout_requests WHERE id = $1)`, id2)
	engineFor(f2, newFakeChain(payout.NetworkArbitrum), evmSigner(), nil).Step(f2.ctx)
	r := f2.req(id2)
	require.Equal(t, payout.StatusQueued, r.Status)
	require.Contains(t, r.StatusReason, "owner account")
}

func TestEngineDestinationIsHotWalletRejected(t *testing.T) {
	f := newFixture(t)
	id := f.request(payout.NetworkArbitrum, 1500, 0)
	// Point the payer key at the destination address (simulates the hot
	// wallet being entered as a payout address).
	f.replica(`DELETE FROM owner_payout_payer_keys WHERE network = 'arbitrum-one'`)
	f.replica(`DELETE FROM owner_payout_evm_senders`)
	dest := lowerHex(evmDest)
	f.exec(`INSERT INTO owner_payout_payer_keys (network, key_version, public_key) VALUES ('arbitrum-one', 1, $1)`, dest)
	f.exec(`INSERT INTO owner_payout_evm_senders (chain_id, sender, next_nonce) VALUES (42161, $1, 7)`, dest)
	s := &fakeSigner{key: payout.PayerKey{Network: payout.NetworkArbitrum, Address: dest, KeyVersion: 1}}
	engineFor(f, newFakeChain(payout.NetworkArbitrum), s, nil).Step(f.ctx)
	r := f.req(id)
	require.Equal(t, payout.StatusQueued, r.Status)
	require.Contains(t, r.StatusReason, "hot wallet")
	require.Equal(t, 0, s.count())
}

func lowerHex(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'F' {
			b[i] = c + 32
		}
	}
	return string(b)
}

func TestReconcileDBChecks(t *testing.T) {
	f := newFixture(t)
	id := f.request(payout.NetworkArbitrum, 1500, 0)
	c := newFakeChain(payout.NetworkArbitrum)
	e := engineFor(f, c, evmSigner(), nil)
	e.Step(f.ctx)
	c.outcome = exact(1)
	e.Step(f.ctx)
	require.Equal(t, payout.StatusPaid, f.req(id).Status)
	var lines []string
	rec := &payout.Reconcile{Store: f.store, Chains: map[string]payout.Chain{payout.NetworkArbitrum: c},
		Keys:      []payout.PayerKey{{Network: payout.NetworkArbitrum, Address: evmPayer, KeyVersion: 1}},
		Verifiers: map[string]payout.Verifier{payout.NetworkArbitrum: fakeVerifier{}},
		Trusted:   map[string][]string{payout.NetworkArbitrum: {evmPayer}},
		Out:       func(format string, a ...any) { lines = append(lines, fmt.Sprintf(format, a...)) }}
	n, err := rec.Run(f.ctx)
	require.NoError(t, err)
	require.Zero(t, n, "%v", lines)

	// The retired quota table is no longer checked (a stray row is not a
	// mismatch); breaking the chain view is one.
	f.exec(`INSERT INTO owner_payout_daily_quota (day, committed_cents) VALUES ('2026-01-01', 12345)`)
	c.outcome = func(payout.Attempt) (payout.Outcome, error) {
		return payout.Outcome{Kind: payout.OutcomeFinalFailed, Fee: big.NewInt(1)}, nil
	}
	lines = nil
	n, err = rec.Run(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n, "%v", lines)
}

func TestEnginePausedSignedAttemptIsTrackedNotBroadcast(t *testing.T) {
	f := newFixture(t)
	id := f.request(payout.NetworkArbitrum, 1500, 0)
	c, s := newFakeChain(payout.NetworkArbitrum), evmSigner()
	e := engineFor(f, c, s, nil)
	payout.SetTestHooks(e, nil, nil, func() error { panic("crash after persist, before broadcast") })
	require.Panics(t, func() { e.Step(f.ctx) })
	require.Equal(t, payout.StatusSigned, f.req(id).Status)

	f.setting(payout.SettingEnabled, "false")
	e2 := engineFor(f, c, s, nil)
	e2.Step(f.ctx)
	e2.Step(f.ctx)
	require.Empty(t, c.sent(), "paused: no broadcast")
	require.Equal(t, payout.StatusSigned, f.req(id).Status)
	require.Equal(t, 1, f.count(`SELECT count(*) FROM owner_payout_chain_state WHERE network = 'arbitrum-one' AND signing_paused`))
	// Tracking continues while paused: a final outcome still settles.
	c.outcome = exact(9)
	e2.Step(f.ctx)
	require.Equal(t, payout.StatusPaid, f.req(id).Status)

	// Resumed: a signed attempt is broadcast from the stored bytes.
	id2 := f.request(payout.NetworkArbitrum, 1600, 0)
	c.outcome = func(payout.Attempt) (payout.Outcome, error) {
		return payout.Outcome{Kind: payout.OutcomeNotFinal, Reason: "not mined yet", Rebroadcast: true}, nil
	}
	f.setting(payout.SettingEnabled, "true")
	c.nonce = 8
	e2.Step(f.ctx)
	require.Equal(t, payout.StatusConfirming, f.req(id2).Status)
	require.Len(t, c.sent(), 1)
}

func TestEngineDoesNotSettleThroughUnidentifiedRPC(t *testing.T) {
	f := newFixture(t)
	id := f.request(payout.NetworkArbitrum, 1500, 0)
	c, s := newFakeChain(payout.NetworkArbitrum), evmSigner()
	e := engineFor(f, c, s, nil)
	e.Step(f.ctx)
	require.Equal(t, payout.StatusConfirming, f.req(id).Status)
	c.outcome = exact(1)
	c.identityErr = errors.New("wrong chain id")
	e2 := engineFor(f, c, s, nil) // a new process: identity not yet established
	e2.Step(f.ctx)
	require.Equal(t, payout.StatusConfirming, f.req(id).Status, "no settlement through an RPC that failed its identity check")
	require.Equal(t, 1, f.count(`SELECT count(*) FROM owner_payout_chain_state WHERE network = 'arbitrum-one' AND signing_paused`))
	c.identityErr = nil
	e2.Step(f.ctx)
	require.Equal(t, payout.StatusPaid, f.req(id).Status)
}

func TestEngineStoredBytesMustVerifyBeforeSettlement(t *testing.T) {
	f := newFixture(t)
	id := f.request(payout.NetworkArbitrum, 1500, 0)
	c, s := newFakeChain(payout.NetworkArbitrum), evmSigner()
	e := engineFor(f, c, s, nil)
	e.Step(f.ctx)
	// A database writer swaps the stored bytes (triggers bypassed).
	tx, err := testDB.BeginTx(f.ctx, nil)
	require.NoError(t, err)
	_, err = tx.ExecContext(f.ctx, "SET LOCAL session_replication_role = replica")
	require.NoError(t, err)
	_, err = tx.ExecContext(f.ctx, `UPDATE owner_payout_attempts SET signed_tx = convert_to('{"Network":"arbitrum-one"}', 'UTF8')`)
	require.NoError(t, err)
	require.NoError(t, tx.Commit())
	c.outcome = func(payout.Attempt) (payout.Outcome, error) {
		return payout.Outcome{Kind: payout.OutcomeFinalFailed, Fee: big.NewInt(1)}, nil
	}
	e.Step(f.ctx)
	require.NotEqual(t, payout.StatusRefunded, f.req(id).Status)
	require.True(t, f.frozen(payout.NetworkArbitrum))
	require.Equal(t, 0, f.count(`SELECT count(*) FROM owner_earning_entries WHERE kind = 'payout_refund'`))
}

func TestEngineFrozenNetworkKeepsStaleClaim(t *testing.T) {
	f := newFixture(t)
	id := f.request(payout.NetworkArbitrum, 1500, 0)
	c, s := newFakeChain(payout.NetworkArbitrum), evmSigner()
	e := engineFor(f, c, s, nil)
	payout.SetTestHooks(e, func() {
		f.exec(`UPDATE owner_payout_chain_state SET frozen_at = now(), frozen_reason = 'restore check' WHERE network = 'arbitrum-one'`)
		panic("crash after claim")
	}, nil, nil)
	require.Panics(t, func() { e.Step(f.ctx) })
	require.Equal(t, payout.StatusReserved, f.req(id).Status)
	e2 := engineFor(f, c, s, nil)
	e2.Step(f.ctx)
	e2.Step(f.ctx)
	require.Equal(t, payout.StatusReserved, f.req(id).Status, "a frozen network never releases a claim back to cancellable")
}

// No principal ceiling in the payer any more (2026-12-09): one payout above
// the old $200 single ceiling and a UTC day above the old $300 total are
// paid with the mock chain, including a request created on the previous
// UTC day.
func TestEngineNoCeilings(t *testing.T) {
	f := newFixture(t)
	big1 := f.request(payout.NetworkArbitrum, 20001, 26*time.Hour) // $200.01, created yesterday (UTC)
	c, s := newFakeChain(payout.NetworkArbitrum), evmSigner()
	e := engineFor(f, c, s, nil)
	e.Step(f.ctx)
	c.outcome = exact(1)
	e.Step(f.ctx)
	require.Equal(t, payout.StatusPaid, f.req(big1).Status)

	big2 := f.request(payout.NetworkSolana, 25000, 0) // + $250 today: $450 > $300
	sc, ss := newFakeChain(payout.NetworkSolana), solSigner()
	es := engineFor(f, sc, ss, nil)
	es.Step(f.ctx)
	sc.outcome = exact(5000)
	es.Step(f.ctx)
	require.Equal(t, payout.StatusPaid, f.req(big2).Status)
	big3 := f.request(payout.NetworkArbitrum, 100000000, 0) // the $1,000,000 per-request maximum
	c.nonce = 8                                             // big1 used nonce 7
	e.Step(f.ctx)
	e.Step(f.ctx)
	require.Equal(t, payout.StatusPaid, f.req(big3).Status)
	require.Equal(t, 0, f.count(`SELECT count(*) FROM owner_earning_entries WHERE kind = 'payout_refund'`))
	require.Equal(t, 3, f.count(`SELECT count(*) FROM owner_payout_requests WHERE status = 'paid'`))
}

func TestEngineFeeAboveSignedMaxFreezes(t *testing.T) {
	f := newFixture(t)
	id := f.request(payout.NetworkArbitrum, 1500, 0)
	c, s := newFakeChain(payout.NetworkArbitrum), evmSigner()
	e := engineFor(f, c, s, nil)
	e.Step(f.ctx)
	require.Equal(t, 1, f.count(`SELECT count(*) FROM owner_payout_attempts WHERE max_fee_native_units = 100000`))
	c.outcome = exact(100_001)
	e.Step(f.ctx)
	require.NotEqual(t, payout.StatusPaid, f.req(id).Status)
	require.True(t, f.frozen(payout.NetworkArbitrum))
}

// Two networks persist their signed attempts concurrently: no principal
// ceiling refuses either (the advisory lock still serializes the per-network
// gas budget counting).
func TestStoreNoDailyCeilingAcrossNetworks(t *testing.T) {
	f := newFixture(t)
	f.exec(`UPDATE owner_payout_chain_state SET signing_paused = FALSE`)
	evmID := f.request(payout.NetworkArbitrum, 7500, 0)
	solID := f.request(payout.NetworkSolana, 7500, 0)
	keys := map[int64]payout.PayerKey{
		evmID: {Network: payout.NetworkArbitrum, Address: evmPayer, KeyVersion: 1},
		solID: {Network: payout.NetworkSolana, Address: solPayer, KeyVersion: 1},
	}
	type claimed struct {
		r *payout.Request
		i *payout.Intent
	}
	var cl []claimed
	for _, id := range []int64{evmID, solID} {
		in := payout.ClaimInput{Request: *f.req(id), Key: keys[id], HotTokenAccount: hotATA}
		if id == evmID {
			in.NonceLatest, in.NoncePending, in.NonceFinalized = 7, 7, 7
		}
		r, i, err := f.store.Claim(f.ctx, in)
		require.NoError(t, err)
		cl = append(cl, claimed{r, i})
	}
	errs := make(chan error, 2)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for k, c := range cl {
		wg.Add(1)
		go func(k int, c claimed) {
			defer wg.Done()
			<-start
			raw := []byte(fmt.Sprint("daily-", k))
			txID := ""
			if c.r.Network == payout.NetworkArbitrum {
				h := sha256.Sum256(raw)
				txID = "0x" + hex.EncodeToString(h[:])
			} else {
				h := sha512.Sum512(raw)
				txID = base58.Encode(h[:])
			}
			_, err := f.store.PersistSigned(f.ctx, payout.PersistInput{Request: *c.r, Intent: *c.i, Key: keys[c.r.ID], TxID: txID, SignedTx: raw,
				MaxFeeNative: big.NewInt(1), Blockhash: blockhash, LastValidBlockHeight: 1000, ContextSlot: 900})
			errs <- err
		}(k, c)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	require.Equal(t, 2, f.count(`SELECT count(*) FROM owner_payout_requests WHERE status = 'signed'`))
}

func TestEngineDetectsDatabaseRegressionWhileRunning(t *testing.T) {
	f := newFixture(t)
	id := f.request(payout.NetworkSolana, 1500, 0)
	c, s := newFakeChain(payout.NetworkSolana), solSigner()
	e := engineFor(f, c, s, nil)
	e.Step(f.ctx)
	c.outcome = exact(5000)
	e.Step(f.ctx)
	require.Equal(t, payout.StatusPaid, f.req(id).Status)
	// The database goes back in time under the running payer.
	f.replica(`DELETE FROM owner_payout_attempts`)
	f.replica(`DELETE FROM owner_payout_intents`)
	f.replica(`UPDATE owner_payout_requests SET status = 'queued', final_tx_id = NULL, final_evidence = NULL, paid_at = NULL,
		fee_native_units = NULL, fee_asset = NULL WHERE id = $1`, id)
	e.Step(f.ctx)
	e.Step(f.ctx)
	require.Equal(t, 1, s.count(), "never signed twice")
	require.True(t, f.frozen(payout.NetworkSolana))
	require.Equal(t, 1, f.count(`SELECT count(*) FROM owner_payout_chain_state WHERE network = 'solana-mainnet' AND frozen_reason LIKE 'database_regressed:%'`))
}

func TestEngineSettlesOnlyTrustedSigners(t *testing.T) {
	f := newFixture(t)
	id := f.request(payout.NetworkArbitrum, 1500, 0)
	c, s := newFakeChain(payout.NetworkArbitrum), evmSigner()
	engineFor(f, c, s, nil).Step(f.ctx)
	c.outcome = exact(1)
	// A payer process whose configuration does not trust the DB's sender
	// (no local key either).
	setup := payout.NetworkSetup{Chain: c, Verifier: fakeVerifier{}, MaxTxFee: big.NewInt(1_000_000), FeeAsset: "ETH",
		Trusted: []string{"0x00000000000000000000000000000000000000b2"}, DisabledReason: "no key file"}
	e := payout.NewEngine(f.store, nil, payout.Config{Logf: t.Logf}, map[string]payout.NetworkSetup{payout.NetworkArbitrum: setup})
	e.Step(f.ctx)
	require.NotEqual(t, payout.StatusPaid, f.req(id).Status)
	require.True(t, f.frozen(payout.NetworkArbitrum))
	require.Equal(t, 1, f.count(`SELECT count(*) FROM owner_payout_chain_state WHERE frozen_reason LIKE 'untrusted_signer:%'`))
	// Trusted (key offline): settles.
	f.replica(`UPDATE owner_payout_chain_state SET frozen_at = NULL, frozen_reason = NULL`)
	setup.Trusted = []string{evmPayer}
	e = payout.NewEngine(f.store, nil, payout.Config{Logf: t.Logf}, map[string]payout.NetworkSetup{payout.NetworkArbitrum: setup})
	e.Step(f.ctx)
	require.Equal(t, payout.StatusPaid, f.req(id).Status)
}

func TestEngineOwnerBannedBeforeSigning(t *testing.T) {
	f := newFixture(t)
	id := f.request(payout.NetworkArbitrum, 1500, 0)
	c, s := newFakeChain(payout.NetworkArbitrum), evmSigner()
	e := engineFor(f, c, s, nil)
	payout.SetTestHooks(e, func() {
		f.exec(`UPDATE users SET status = 'disabled' WHERE id = (SELECT owner_user_id FROM owner_payout_requests WHERE id = $1)`, id)
	}, nil, nil)
	e.Step(f.ctx)
	r := f.req(id)
	require.Equal(t, payout.StatusQueued, r.Status)
	require.Contains(t, r.StatusReason, "owner account")
	require.Equal(t, 0, s.count())
}

func TestEngineSolanaHoldStillRebroadcastsStoredBytes(t *testing.T) {
	f := newFixture(t)
	id := f.request(payout.NetworkSolana, 1500, 0)
	c, s := newFakeChain(payout.NetworkSolana), solSigner()
	e := engineFor(f, c, s, nil)
	payout.SetTestHooks(e, nil, nil, func() error { panic("crash after persist") })
	require.Panics(t, func() { e.Step(f.ctx) })
	id2 := f.request(payout.NetworkSolana, 1600, 0)
	e2 := engineFor(f, c, s, func(cfg *payout.Config) { cfg.SolanaStartupHold = time.Hour })
	e2.Step(f.ctx)
	require.Len(t, c.sent(), 1, "stored bytes are rebroadcast during the hold")
	require.Equal(t, 1, f.count(`SELECT count(*) FROM owner_payout_chain_state WHERE network = 'solana-mainnet' AND signing_paused`),
		"the shared signing gate stays closed during the hold")
	require.Equal(t, payout.StatusConfirming, f.req(id).Status)
	require.Equal(t, payout.StatusQueued, f.req(id2).Status)
	require.Equal(t, 1, s.count(), "no new signature during the hold")
}

func TestEngineContradictionNeverRefunds(t *testing.T) {
	f := newFixture(t)
	id := f.request(payout.NetworkSolana, 1500, 0)
	c, s := newFakeChain(payout.NetworkSolana), solSigner()
	e := engineFor(f, c, s, nil)
	e.Step(f.ctx)
	c.outcome = func(payout.Attempt) (payout.Outcome, error) {
		return payout.Outcome{Kind: payout.OutcomeInsufficient, Review: true, Fee: big.NewInt(1), Reason: "failed transaction with token balance changes"}, nil
	}
	e.Step(f.ctx)
	require.Equal(t, payout.StatusReview, f.req(id).Status)
	// The RPC later reports a plain failure: still no automatic refund.
	c.outcome = func(payout.Attempt) (payout.Outcome, error) {
		return payout.Outcome{Kind: payout.OutcomeFinalFailed, Fee: big.NewInt(1)}, nil
	}
	e.Step(f.ctx)
	e.Step(f.ctx)
	r := f.req(id)
	require.Equal(t, payout.StatusReview, r.Status)
	require.Contains(t, r.StatusReason, payout.ContradictionReasonPrefix)
	require.Equal(t, 0, f.count(`SELECT count(*) FROM owner_earning_entries WHERE kind = 'payout_refund'`))
}

func TestStoreNewChainStateCopiesTheSwitch(t *testing.T) {
	f := newFixture(t)
	f.replica(`DELETE FROM owner_payout_chain_state WHERE network = 'solana-mainnet'`)
	_, err := f.store.SyncPause(f.ctx, payout.NetworkSolana, true)
	require.NoError(t, err)
	require.Equal(t, 1, f.count(`SELECT count(*) FROM owner_payout_chain_state WHERE network = 'solana-mainnet' AND payouts_enabled AND signing_paused`))
	f.setting(payout.SettingEnabled, "false")
	f.replica(`DELETE FROM owner_payout_chain_state WHERE network = 'solana-mainnet'`)
	require.NoError(t, f.store.Freeze(f.ctx, payout.NetworkSolana, payout.FreezeOperator+": restore", ""))
	require.Equal(t, 1, f.count(`SELECT count(*) FROM owner_payout_chain_state WHERE network = 'solana-mainnet' AND NOT payouts_enabled AND frozen_at IS NOT NULL`))
}

func TestEngineFrozenNetworkWaitsToRefund(t *testing.T) {
	f := newFixture(t)
	id := f.request(payout.NetworkArbitrum, 1500, 0)
	c, s := newFakeChain(payout.NetworkArbitrum), evmSigner()
	e := engineFor(f, c, s, nil)
	e.Step(f.ctx)
	require.NoError(t, f.store.Freeze(f.ctx, payout.NetworkArbitrum, payout.FreezeOperator+": test", ""))
	c.outcome = func(payout.Attempt) (payout.Outcome, error) {
		return payout.Outcome{Kind: payout.OutcomeFinalFailed, Fee: big.NewInt(1)}, nil
	}
	e.Step(f.ctx)
	require.NotEqual(t, payout.StatusRefunded, f.req(id).Status)
	require.Equal(t, 0, f.count(`SELECT count(*) FROM owner_earning_entries WHERE kind = 'payout_refund'`))
	f.replica(`UPDATE owner_payout_chain_state SET frozen_at = NULL, frozen_reason = NULL`)
	e.Step(f.ctx)
	require.Equal(t, payout.StatusRefunded, f.req(id).Status)
}

func TestEngineRefundBlockIsPermanent(t *testing.T) {
	f := newFixture(t)
	id := f.request(payout.NetworkSolana, 1500, 0)
	c, s := newFakeChain(payout.NetworkSolana), solSigner()
	e := engineFor(f, c, s, nil)
	e.Step(f.ctx)
	// 1. contradiction → review + durable block.
	c.outcome = func(payout.Attempt) (payout.Outcome, error) {
		return payout.Outcome{Kind: payout.OutcomeInsufficient, Review: true, Reason: "failed transaction with token balance changes"}, nil
	}
	e.Step(f.ctx)
	require.Equal(t, 1, f.count(`SELECT count(*) FROM owner_payout_requests WHERE id = $1 AND status = 'review' AND auto_refund_blocked_at IS NOT NULL`, id))
	// 2. anomalous success → freeze (reason rewritten).
	c.outcome = func(payout.Attempt) (payout.Outcome, error) {
		return payout.Outcome{Kind: payout.OutcomeFinalAnomalous, Fee: big.NewInt(1), Reason: "2 transfers"}, nil
	}
	e.Step(f.ctx)
	require.True(t, f.frozen(payout.NetworkSolana))
	// 3. an operator unfreezes; 4. the chain now reports a plain failure.
	f.replica(`UPDATE owner_payout_chain_state SET frozen_at = NULL, frozen_reason = NULL`)
	c.outcome = func(payout.Attempt) (payout.Outcome, error) {
		return payout.Outcome{Kind: payout.OutcomeFinalFailed, Fee: big.NewInt(1)}, nil
	}
	e2 := engineFor(f, c, s, nil)
	e2.Step(f.ctx)
	e2.Step(f.ctx)
	require.NotEqual(t, payout.StatusRefunded, f.req(id).Status)
	require.Equal(t, 0, f.count(`SELECT count(*) FROM owner_earning_entries WHERE kind = 'payout_refund'`))
	// The database refuses to clear the block or refund around it.
	_, err := testDB.ExecContext(f.ctx, `UPDATE owner_payout_requests SET auto_refund_blocked_at = NULL WHERE id = $1`, id)
	require.Error(t, err)
	_, err = testDB.ExecContext(f.ctx, `UPDATE owner_payout_requests SET auto_refund_blocked_at = auto_refund_blocked_at - interval '1 day' WHERE id = $1`, id)
	require.Error(t, err)
}

func TestSingletonSecondPayerFails(t *testing.T) {
	f := newFixture(t)
	a, err := f.store.AcquireSingleton(f.ctx, time.Second)
	require.NoError(t, err)
	_, err = payout.NewStore(testDB).AcquireSingleton(f.ctx, time.Second)
	require.ErrorIs(t, err, payout.ErrSingletonHeld)
	require.True(t, a.Alive())
	a.Release()
	b, err := f.store.AcquireSingleton(f.ctx, time.Second)
	require.NoError(t, err)
	b.Release()
}

func TestEngineRemembersObservedHistory(t *testing.T) {
	f := newFixture(t)
	id := f.request(payout.NetworkSolana, 1500, 0)
	c, s := newFakeChain(payout.NetworkSolana), solSigner()
	e := engineFor(f, c, s, nil)
	e.Step(f.ctx)
	c.outcome = exact(5000)
	e.Step(f.ctx)
	require.Equal(t, payout.StatusPaid, f.req(id).Status)
	// A new payer process (no memory of its own) whose history scan sees
	// the paid signature as ledger-known.
	c.observe = true
	e2 := engineFor(f, c, s, nil)
	e2.Step(f.ctx)
	f.replica(`DELETE FROM owner_payout_attempts`)
	f.replica(`DELETE FROM owner_payout_intents`)
	f.replica(`UPDATE owner_payout_requests SET status = 'queued', final_tx_id = NULL, final_evidence = NULL, paid_at = NULL,
		fee_native_units = NULL, fee_asset = NULL WHERE id = $1`, id)
	e2.Step(f.ctx)
	require.Equal(t, 1, s.count())
	require.True(t, f.frozen(payout.NetworkSolana))
}

func TestEnginePausedNetworkDoesNotBroadcast(t *testing.T) {
	f := newFixture(t)
	id := f.request(payout.NetworkArbitrum, 1500, 0)
	c, s := newFakeChain(payout.NetworkArbitrum), evmSigner()
	e := engineFor(f, c, s, nil)
	payout.SetTestHooks(e, nil, nil, func() error { panic("crash after persist") })
	require.Panics(t, func() { e.Step(f.ctx) })
	c.walletErr = errors.New("history unavailable") // recovery cannot complete → paused
	e2 := engineFor(f, c, s, nil)
	e2.Step(f.ctx)
	e2.Step(f.ctx)
	require.Empty(t, c.sent())
	require.Equal(t, payout.StatusSigned, f.req(id).Status)
}

func TestEngineSettledBeforeSendIsNotSent(t *testing.T) {
	f := newFixture(t)
	id := f.request(payout.NetworkArbitrum, 1500, 0)
	c, s := newFakeChain(payout.NetworkArbitrum), evmSigner()
	e := engineFor(f, c, s, nil)
	payout.SetSendHook(e, func(reqID, attID int64) {
		require.NoError(t, f.store.MarkPaid(f.ctx, reqID, attID, payout.Outcome{Kind: payout.OutcomeFinalExact, Fee: big.NewInt(1),
			Evidence: map[string]any{"by": "concurrent settlement"}}, "ETH"))
	})
	e.Step(f.ctx)
	require.Equal(t, payout.StatusPaid, f.req(id).Status)
	require.Empty(t, c.sent(), "a final attempt is never sent")
}

func TestStoreFreezeKeepsEveryCause(t *testing.T) {
	f := newFixture(t)
	require.NoError(t, f.store.Freeze(f.ctx, payout.NetworkArbitrum, payout.FreezeOperator+": maintenance", ""))
	v1 := f.count(`SELECT state_version::int FROM owner_payout_chain_state WHERE network = 'arbitrum-one'`)
	require.NoError(t, f.store.Freeze(f.ctx, payout.NetworkArbitrum, payout.FreezeDBRegressed+": attempt gone", ""))
	require.NoError(t, f.store.Freeze(f.ctx, payout.NetworkArbitrum, payout.FreezeDBRegressed+": attempt gone again", ""))
	// A new kind of cause is appended and bumps the version (an unfreeze
	// that read v1 fails its compare-and-set); a repeated kind does neither.
	require.Equal(t, 1, f.count(`SELECT count(*) FROM owner_payout_chain_state WHERE network = 'arbitrum-one'
		AND frozen_reason LIKE 'operator: maintenance | database_regressed: attempt gone' AND state_version = $1`, v1+1))
	require.Error(t, f.store.Unfreeze(f.ctx, payout.NetworkArbitrum, "", int64(v1)))
	g, err := f.store.ReadGate(f.ctx, payout.NetworkArbitrum)
	require.NoError(t, err)
	require.Equal(t, payout.FreezeDBRegressed, payout.FrozenCode(g.FrozenCodes))
}

// manualRefund is the operator procedure documented in the PR body: under
// the wallet → request → intent lock order, record the attempt's evidence
// (absent_proven) if needed, authorize, refund. (Since migration 145 there
// is no quota to release: the quota columns are frozen.)
func manualRefund(t *testing.T, f *fixture, id int64, note string, absentProven bool) error {
	return manualRefundTx(t, f, id, note, absentProven, true)
}

func manualRefundTx(t *testing.T, f *fixture, id int64, note string, absentProven, authorize bool) error {
	t.Helper()
	tx, err := testDB.BeginTx(f.ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	var owner, cents int64
	if err := tx.QueryRowContext(f.ctx, `SELECT owner_user_id FROM owner_payout_requests WHERE id = $1`, id).Scan(&owner); err != nil {
		return err
	}
	if _, err := tx.ExecContext(f.ctx, `INSERT INTO owner_earning_wallets (user_id) VALUES ($1) ON CONFLICT DO NOTHING`, owner); err != nil {
		return err
	}
	if _, err := tx.ExecContext(f.ctx, `SELECT 1 FROM owner_earning_wallets WHERE user_id = $1 FOR UPDATE`, owner); err != nil {
		return err
	}
	if err := tx.QueryRowContext(f.ctx, `SELECT amount_cents FROM owner_payout_requests
		WHERE id = $1 FOR UPDATE`, id).Scan(&cents); err != nil {
		return err
	}
	if absentProven {
		if _, err := tx.ExecContext(f.ctx, `UPDATE owner_payout_attempts SET state = 'absent_proven', finalized_at = clock_timestamp(),
			outcome_evidence = '{"observed_finalized_block_height": 1200, "observed_finalized_slot": 1500,
				"proof_window": {"from_slot": 900, "to_slot": 1500}, "sources": ["operator archive check"]}'::jsonb
			WHERE intent_id IN (SELECT id FROM owner_payout_intents WHERE request_id = $1) AND state IN ('signed', 'broadcast', 'expired')`, id); err != nil {
			return err
		}
	}
	if authorize {
		if _, err := tx.ExecContext(f.ctx, `UPDATE owner_payout_requests SET manual_refund_authorized_at = clock_timestamp(), manual_refund_note = $2
			WHERE id = $1 AND manual_refund_note IS NULL`, id, note); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(f.ctx, `WITH e AS (
			INSERT INTO owner_earning_entries (owner_user_id, kind, amount, reverses_entry_id)
			SELECT owner_user_id, 'payout_refund', amount, payout_entry_id FROM owner_payout_requests WHERE id = $1 RETURNING id)
		UPDATE owner_payout_requests SET status = 'refunded', refund_entry_id = (SELECT id FROM e),
			refunded_at = clock_timestamp() WHERE id = $1`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(f.ctx, `UPDATE owner_payout_intents SET state = 'closed', closed_at = clock_timestamp()
		WHERE request_id = $1 AND state = 'active'`, id); err != nil {
		return err
	}
	return tx.Commit()
}

func TestManualRefundOfBlockedRequest(t *testing.T) {
	f := newFixture(t)
	id := f.request(payout.NetworkSolana, 1500, 0)
	c, s := newFakeChain(payout.NetworkSolana), solSigner()
	e := engineFor(f, c, s, nil)
	e.Step(f.ctx)
	c.outcome = func(payout.Attempt) (payout.Outcome, error) {
		return payout.Outcome{Kind: payout.OutcomeInsufficient, Review: true, Reason: "failed transaction with token balance changes"}, nil
	}
	e.Step(f.ctx)
	require.True(t, f.req(id).AutoRefundBlocked)
	// Automatic refund path: rejected.
	c.outcome = func(payout.Attempt) (payout.Outcome, error) {
		return payout.Outcome{Kind: payout.OutcomeFinalFailed, Fee: big.NewInt(1)}, nil
	}
	e.Step(f.ctx)
	require.Equal(t, payout.StatusReview, f.req(id).Status)
	// Evidence recorded but no authorization: the 142 trigger rejects it.
	err := manualRefundTx(t, f, id, "", true, false)
	require.Error(t, err)
	require.Contains(t, err.Error(), "blocked from automatic refund")
	// A note alone, while the attempt is neither failed nor absent_proven: rejected.
	require.Error(t, manualRefund(t, f, id, "checked the chain by hand", false))
	// An empty note: rejected.
	require.Error(t, manualRefund(t, f, id, "   ", true))
	// Authorized + proven absent: refunded.
	require.NoError(t, manualRefund(t, f, id, "explorer + archive node: never landed", true))
	r := f.req(id)
	require.Equal(t, payout.StatusRefunded, r.Status)
	require.Equal(t, 1, f.count(`SELECT count(*) FROM owner_earning_entries WHERE kind = 'payout_refund'`))
	_, err = testDB.ExecContext(f.ctx, `UPDATE owner_payout_requests SET manual_refund_note = 'changed' WHERE id = $1`, id)
	require.Error(t, err)
}

func TestSingletonLossRefusesSignAndSend(t *testing.T) {
	f := newFixture(t)
	evmID := f.request(payout.NetworkArbitrum, 1500, 0)
	c, s := newFakeChain(payout.NetworkArbitrum), evmSigner()
	e := engineFor(f, c, s, nil)
	payout.SetTestHooks(e, nil, nil, func() error { panic("crash after persist") })
	require.Panics(t, func() { e.Step(f.ctx) })
	require.Equal(t, payout.StatusSigned, f.req(evmID).Status)

	sg, err := f.store.AcquireSingleton(f.ctx, time.Hour) // the probe never fires in this test
	require.NoError(t, err)
	defer sg.Release()
	_, err = testDB.ExecContext(f.ctx, `SELECT pg_terminate_backend($1)`, sg.PID())
	require.NoError(t, err)
	require.True(t, sg.Alive(), "the cached probe has not noticed yet")

	// Send refused.
	engineFor(f, c, s, nil).Step(f.ctx)
	require.Empty(t, c.sent())
	require.False(t, sg.Alive())
	// Sign refused.
	solID := f.request(payout.NetworkSolana, 1600, 0)
	sc, ss := newFakeChain(payout.NetworkSolana), solSigner()
	engineFor(f, sc, ss, nil).Step(f.ctx)
	require.Equal(t, 0, ss.count())
	require.Equal(t, 0, f.count(`SELECT count(*) FROM owner_payout_attempts a JOIN owner_payout_intents i ON i.id = a.intent_id WHERE i.request_id = $1`, solID))
}

func TestEngineObservedSignatureMissingFreezes(t *testing.T) {
	f := newFixture(t)
	f.request(payout.NetworkSolana, 1500, 0)
	c, s := newFakeChain(payout.NetworkSolana), solSigner()
	c.observe = true
	c.extraSeen = []string{b58("a-signature-the-ledger-no-longer-has") + b58("x")}
	engineFor(f, c, s, nil).Step(f.ctx)
	require.True(t, f.frozen(payout.NetworkSolana))
	require.Equal(t, 1, f.count(`SELECT count(*) FROM owner_payout_chain_state WHERE network = 'solana-mainnet' AND frozen_reason LIKE 'database_regressed:%'`))
	require.Equal(t, 0, s.count())
}

func TestEngineAttemptChangedBeforeSendIsNotSent(t *testing.T) {
	f := newFixture(t)
	id := f.request(payout.NetworkSolana, 1500, 0)
	c, s := newFakeChain(payout.NetworkSolana), solSigner()
	e := engineFor(f, c, s, nil)
	payout.SetSendHook(e, func(_, attID int64) {
		f.exec(`UPDATE owner_payout_attempts SET state = 'expired', finalized_at = clock_timestamp(),
			outcome_evidence = '{"by": "another writer"}'::jsonb WHERE id = $1`, attID)
	})
	e.Step(f.ctx)
	require.Empty(t, c.sent(), "an attempt made expired/final before the send is never sent")
	require.Equal(t, payout.AttemptExpired, f.attempts(id)[0].State)
}

func TestStoreFreezeCodesAreExact(t *testing.T) {
	f := newFixture(t)
	// A note that merely mentions the code does not stand for it.
	require.NoError(t, f.store.Freeze(f.ctx, payout.NetworkArbitrum, payout.FreezeOperator+": notes mention database_regressed: earlier", ""))
	v1 := f.count(`SELECT state_version::int FROM owner_payout_chain_state WHERE network = 'arbitrum-one'`)
	require.NoError(t, f.store.Freeze(f.ctx, payout.NetworkArbitrum, payout.FreezeDBRegressed+": attempt gone", ""))
	require.Equal(t, 1, f.count(`SELECT count(*) FROM owner_payout_chain_state WHERE network = 'arbitrum-one'
		AND frozen_codes = ARRAY['operator', 'database_regressed']::text[] AND state_version = $1`, v1+1))
	// A long note fills the free text; codes are unaffected.
	long := strings.Repeat("x", 700)
	require.NoError(t, f.store.Freeze(f.ctx, payout.NetworkSolana, payout.FreezeOperator+": "+long, ""))
	require.NoError(t, f.store.Freeze(f.ctx, payout.NetworkSolana, payout.FreezeUntrustedSigner+": attempt", ""))
	g, err := f.store.ReadGate(f.ctx, payout.NetworkSolana)
	require.NoError(t, err)
	require.Equal(t, []string{payout.FreezeOperator, payout.FreezeUntrustedSigner}, g.FrozenCodes)
	require.Equal(t, payout.FreezeUntrustedSigner, payout.FrozenCode(g.FrozenCodes))
	require.LessOrEqual(t, len([]rune(g.FrozenReason)), 500)
	// Unfreeze clears both (compare-and-set on the version).
	require.NoError(t, f.store.Unfreeze(f.ctx, payout.NetworkSolana, "", g.StateVersion))
	require.Equal(t, 1, f.count(`SELECT count(*) FROM owner_payout_chain_state WHERE network = 'solana-mainnet'
		AND frozen_at IS NULL AND frozen_reason IS NULL AND frozen_codes = '{}'`))
}

func TestEngineRegressionInRecoveryEndsTheRound(t *testing.T) {
	f := newFixture(t)
	id := f.request(payout.NetworkSolana, 1500, 0)
	c, s := newFakeChain(payout.NetworkSolana), solSigner()
	e := engineFor(f, c, s, nil)
	e.Step(f.ctx)
	require.Equal(t, payout.StatusConfirming, f.req(id).Status)
	// A new process: its recovery check finds a regression while the
	// request is in flight and the chain would now report it paid.
	c.outcome = exact(5000)
	c.observe = true
	c.extraSeen = []string{b58("gone") + b58("y")}
	engineFor(f, c, s, nil).Step(f.ctx)
	require.True(t, f.frozen(payout.NetworkSolana))
	require.Equal(t, payout.StatusConfirming, f.req(id).Status, "not settled in the round that found the regression")
}

func TestEngineRegressionInRecoveryEndsTheRoundEvenIfFreezeFails(t *testing.T) {
	f := newFixture(t)
	id := f.request(payout.NetworkSolana, 1500, 0)
	c, s := newFakeChain(payout.NetworkSolana), solSigner()
	engineFor(f, c, s, nil).Step(f.ctx)
	require.Equal(t, payout.StatusConfirming, f.req(id).Status)
	c.outcome = exact(5000)
	c.observe = true
	c.extraSeen = []string{b58("gone2") + b58("z")}
	e2 := engineFor(f, c, s, nil)
	payout.SetFreezeErrHook(e2, func() error { return errors.New("injected: freeze write failed") })
	e2.Step(f.ctx)
	e2.Step(f.ctx)
	require.False(t, f.frozen(payout.NetworkSolana), "the freeze write failed")
	require.Equal(t, payout.StatusConfirming, f.req(id).Status, "still not settled: the recovery check ends the round itself")
}

// The idle balance watch reads with the usable key of the latest round,
// whether or not payouts are open or anything is queued, at most once per
// interval; without a usable key, or after a failed RPC identity check, it
// never reads; a blocked read never holds up a payout round.
func TestEngineIdleBalanceCheck(t *testing.T) {
	f := newFixture(t)
	f.setting(payout.SettingEnabled, "false") // payouts closed, queue empty
	build := func(c *fakeChain, s payout.Signer, sender payout.Sender, interval time.Duration) *payout.Engine {
		setup := payout.NetworkSetup{Chain: c, Signer: s, Verifier: fakeVerifier{}, MaxTxFee: big.NewInt(1_000_000), MaxDailyAttempts: 50,
			FeeAsset: "SOL", Trusted: []string{solPayer}, LowToken: big.NewInt(50_000_000), LowNative: big.NewInt(5_000_000), BalanceAsset: "USDT"}
		return payout.NewEngine(f.store, payout.NewNotifier(sender, t.Logf),
			payout.Config{SolanaStartupHold: 0, StaleClaim: time.Nanosecond, SolanaRebroadcast: time.Nanosecond, BalanceCheckInterval: interval, Logf: t.Logf},
			map[string]payout.NetworkSetup{payout.NetworkSolana: setup})
	}

	c, sender := newFakeChain(payout.NetworkSolana), &sentTexts{}
	c.balances = &payout.WalletBalances{Token: big.NewInt(49_000_000), Native: big.NewInt(1_000_000_000)}
	e := build(c, solSigner(), sender, 0)
	payout.BalanceStep(f.ctx, e)
	require.Equal(t, 0, c.balanceReads(), "no key before the first round")
	e.Step(f.ctx)
	require.Equal(t, 0, c.balanceReads(), "the payout round itself never reads balances")
	payout.BalanceStep(f.ctx, e)
	require.Equal(t, 1, c.balanceReads())
	var low []string
	for _, m := range sender.all() {
		if strings.Contains(m, "is low") {
			low = append(low, m)
		}
	}
	require.Equal(t, []string{"Payout hot wallet on solana-mainnet is low: USDT 49.00 (alert below 50.00), SOL 1.0000 (alert below 0.0050); top up manually"}, low)
	e.Step(f.ctx)
	payout.BalanceStep(f.ctx, e)
	require.Equal(t, 1, c.balanceReads(), "hourly, not per poll")
	require.Equal(t, 0, f.count(`SELECT count(*) FROM owner_payout_requests`))

	// No usable key (signing disabled): the wallet address is not trusted, no read.
	c2 := newFakeChain(payout.NetworkSolana)
	e2 := build(c2, nil, nil, time.Nanosecond)
	e2.Step(f.ctx)
	payout.BalanceStep(f.ctx, e2)
	require.Equal(t, 0, c2.balanceReads())

	// An RPC that failed its identity check (checked until it passes once)
	// is never read through.
	c3 := newFakeChain(payout.NetworkSolana)
	c3.identityErr = errors.New("wrong genesis")
	e3 := build(c3, solSigner(), nil, time.Nanosecond)
	e3.Step(f.ctx)
	payout.BalanceStep(f.ctx, e3)
	require.Equal(t, 0, c3.balanceReads())
	c3.identityErr = nil
	e3.Step(f.ctx)
	payout.BalanceStep(f.ctx, e3)
	require.Equal(t, 1, c3.balanceReads())
}

// A balance read that never returns does not hold up a claim, a signature
// or a broadcast.
func TestEngineBlockedBalanceReadDoesNotBlockPayout(t *testing.T) {
	f := newFixture(t)
	id := f.request(payout.NetworkSolana, 1500, 0)
	c, s := newFakeChain(payout.NetworkSolana), solSigner()
	c.balanceGate = make(chan struct{})
	setup := payout.NetworkSetup{Chain: c, Signer: s, Verifier: fakeVerifier{}, MaxTxFee: big.NewInt(1_000_000), MaxDailyAttempts: 50,
		FeeAsset: "SOL", Trusted: []string{solPayer}, LowToken: big.NewInt(50_000_000), LowNative: big.NewInt(5_000_000), BalanceAsset: "USDT"}
	e := payout.NewEngine(f.store, nil, payout.Config{SolanaStartupHold: 0, StaleClaim: time.Nanosecond, SolanaRebroadcast: time.Nanosecond, Logf: t.Logf},
		map[string]payout.NetworkSetup{payout.NetworkSolana: setup})
	e.Step(f.ctx) // sets the key (start-up checks)
	done := make(chan struct{})
	go func() { payout.BalanceStep(f.ctx, e); close(done) }()
	require.Eventually(t, func() bool {
		for i := 0; i < 3 && len(c.sent()) == 0; i++ {
			e.Step(f.ctx)
		}
		return len(c.sent()) > 0
	}, 10*time.Second, 10*time.Millisecond)
	require.Equal(t, payout.StatusConfirming, f.req(id).Status)
	select {
	case <-done:
		t.Fatal("the balance read should still be blocked")
	default:
	}
	close(c.balanceGate)
	<-done
	require.Equal(t, 1, c.balanceReads())
}

// ---- approval above the threshold (migration 145) ----

func engineWithSender(f *fixture, c *fakeChain, s *fakeSigner, sender payout.Sender) *payout.Engine {
	setup := payout.NetworkSetup{Chain: c, Signer: s, Verifier: fakeVerifier{}, MaxTxFee: big.NewInt(1_000_000), MaxDailyAttempts: 500, FeeAsset: "ETH",
		Trusted: []string{evmPayer, solPayer}}
	if c.network == payout.NetworkSolana {
		setup.FeeAsset = "SOL"
	}
	return payout.NewEngine(f.store, payout.NewNotifier(sender, f.t.Logf),
		payout.Config{StaleClaim: time.Nanosecond, EVMRebroadcast: time.Nanosecond, SolanaRebroadcast: time.Nanosecond, Logf: f.t.Logf},
		map[string]payout.NetworkSetup{c.network: setup})
}

// flakySender fails its first `fail` sends.
type flakySender struct {
	sentTexts
	fail int
}

func (s *flakySender) Send(ctx context.Context, text string) error {
	s.mu.Lock()
	if s.fail > 0 {
		s.fail--
		s.mu.Unlock()
		return errors.New("telegram: http 502")
	}
	s.mu.Unlock()
	return s.sentTexts.Send(ctx, text)
}

func matching(msgs []string, sub string) []string {
	var out []string
	for _, m := range msgs {
		if strings.Contains(m, sub) {
			out = append(out, m)
		}
	}
	return out
}

// A request waiting for approval is never claimed; once approved it is
// paid like any queued request.
func TestEnginePendingApprovalIsPaidOnlyAfterApproval(t *testing.T) {
	f := newFixture(t)
	id := f.pending(payout.NetworkArbitrum, 25000)
	c, s := newFakeChain(payout.NetworkArbitrum), evmSigner()
	e := engineFor(f, c, s, nil)
	for i := 0; i < 3; i++ {
		e.Step(f.ctx)
	}
	require.Equal(t, payout.StatusPendingApproval, f.req(id).Status)
	require.Zero(t, f.count(`SELECT count(*) FROM owner_payout_intents`))
	require.Zero(t, s.count())
	cands, err := f.store.QueuedCandidates(f.ctx, payout.NetworkArbitrum, 100)
	require.NoError(t, err)
	require.Empty(t, cands)

	f.approve(id)
	e.Step(f.ctx)
	require.Equal(t, payout.StatusConfirming, f.req(id).Status)
	c.outcome = exact(1)
	e.Step(f.ctx)
	require.Equal(t, payout.StatusPaid, f.req(id).Status)
	require.Equal(t, 1, s.count())
	require.Equal(t, 1, f.count(`SELECT count(*) FROM owner_payout_intents WHERE request_id = $1`, id))
}

// Every request created from migration 145 on is announced once
// delivered, whatever happens around it: created while the payer was
// stopped, a first send that fails, a commit that lands after a later id,
// a decision made before the first scan. The text says what the request
// is now. Nothing is announced twice once recorded.
func TestEngineRequestNotices(t *testing.T) {
	f := newFixture(t)
	early := f.pending(payout.NetworkArbitrum, 30000)    // created while no payer ran
	small := f.request(payout.NetworkSolana, 1500, 0)    // too
	approved := f.pending(payout.NetworkArbitrum, 25000) // approved before the payer's first scan
	f.approve(approved)
	c := newFakeChain(payout.NetworkArbitrum)
	sender := &flakySender{fail: 1}
	e := engineWithSender(f, c, evmSigner(), sender)
	e.Step(f.ctx) // the first send fails: nothing recorded
	require.Zero(t, f.count(`SELECT count(*) FROM owner_payout_requests WHERE notified_at IS NOT NULL`))
	e = engineWithSender(f, c, evmSigner(), sender) // a restart loses nothing
	e.Step(f.ctx)
	require.Equal(t, 3, f.count(`SELECT count(*) FROM owner_payout_requests WHERE notified_at IS NOT NULL`))
	all := sender.all()
	require.Len(t, matching(all, fmt.Sprintf("#%d ", early)), 1, "%v", all)
	require.Contains(t, matching(all, fmt.Sprintf("#%d ", early))[0], "arbitrum-one USDC 300.00")
	require.Contains(t, matching(all, fmt.Sprintf("#%d ", early))[0], "waiting for approval (above the 200.00 review threshold)")
	require.Contains(t, matching(all, fmt.Sprintf("#%d ", approved))[0], "already approved, now ")
	require.NotContains(t, matching(all, fmt.Sprintf("#%d ", approved))[0], "waiting for approval")
	require.True(t, strings.HasPrefix(matching(all, fmt.Sprintf("#%d ", small))[0], fmt.Sprintf("New payout request #%d solana-mainnet USDC 15.00", small)))

	// An id taken first but committed after a later one: announced once it
	// commits.
	first, commitFirst := f.requestTx(payout.NetworkSolana, 1600, 0, payout.StatusQueued, 100000000)
	second := f.request(payout.NetworkSolana, 1700, 0)
	require.Greater(t, second, first)
	e.Step(f.ctx)
	require.Len(t, matching(sender.all(), fmt.Sprintf("#%d ", second)), 1)
	commitFirst()
	e.Step(f.ctx)
	require.Len(t, matching(sender.all(), fmt.Sprintf("#%d ", first)), 1)

	// Cancelled (here: rejected) before the scan: said so, a final row is
	// still recorded.
	rejected := f.pending(payout.NetworkSolana, 40000)
	f.exec(`WITH e AS (INSERT INTO owner_earning_entries (owner_user_id, kind, amount, reverses_entry_id)
			SELECT owner_user_id, 'payout_refund', amount, payout_entry_id FROM owner_payout_requests WHERE id = $1 RETURNING id)
		UPDATE owner_payout_requests SET status = 'cancelled', cancelled_at = clock_timestamp(), refund_entry_id = (SELECT id FROM e),
			approval_decision = 'rejected', decided_by_admin_id = 1, decided_at = clock_timestamp() WHERE id = $1`, rejected)
	e.Step(f.ctx)
	require.Contains(t, matching(sender.all(), fmt.Sprintf("#%d ", rejected))[0], "already rejected")
	require.Equal(t, 1, f.count(`SELECT count(*) FROM owner_payout_requests WHERE id = $1 AND notified_at IS NOT NULL`, rejected))

	// Many more rounds and a restart: each request announced exactly once.
	for i := 0; i < 3; i++ {
		e.Step(f.ctx)
	}
	e = engineWithSender(f, c, evmSigner(), sender)
	e.Step(f.ctx)
	for _, id := range []int64{early, small, approved, first, second, rejected} {
		require.Len(t, matching(sender.all(), fmt.Sprintf("#%d ", id)), 1, "#%d", id)
	}
}

// A queued request larger than the hot wallet's balance waits with an
// alert that names the gap (once per hour per request and asset), and never
// blocks the payable requests behind it — even more than a page of them.
func TestEngineShortfallAlertAndNoStarvation(t *testing.T) {
	f := newFixture(t)
	var unpayable []int64
	for i := 0; i < 101; i++ {
		unpayable = append(unpayable, f.request(payout.NetworkArbitrum, 50000, 0))
	}
	payable := f.request(payout.NetworkArbitrum, 5000, 0)
	c := newFakeChain(payout.NetworkArbitrum)
	c.tokenBalance = big.NewInt(120_000_000) // $120
	sender := &sentTexts{}
	e := engineWithSender(f, c, evmSigner(), sender)
	e.Step(f.ctx)
	require.Equal(t, payout.StatusConfirming, f.req(payable).Status, "the 102nd request is reached")
	r := f.req(unpayable[0])
	require.Equal(t, payout.StatusQueued, r.Status)
	require.Contains(t, r.StatusReason, "below the payout amount")
	first := matching(sender.all(), fmt.Sprintf("Payout #%d ", unpayable[0]))
	require.Len(t, first, 1)
	require.Contains(t, first[0], "holds USDC 120.00, 380.00 short")
	require.Len(t, matching(sender.all(), " short; top up"), 101)

	c.outcome = exact(1)
	e.Step(f.ctx)
	require.Equal(t, payout.StatusPaid, f.req(payable).Status)
	e.Step(f.ctx)
	require.Len(t, matching(sender.all(), fmt.Sprintf("Payout #%d ", unpayable[0])), 1, "deduped")

	// Topped up: the oldest is paid next.
	c.tokenBalance = big.NewInt(1e12)
	c.nonce = 8 // the paid transaction used nonce 7
	c.outcome = newFakeChain(payout.NetworkArbitrum).outcome
	e.Step(f.ctx)
	require.Equal(t, payout.StatusConfirming, f.req(unpayable[0]).Status)
}

// A shortfall below one cent reads as 0.01, never 0.00.
func TestEngineShortfallBelowOneCent(t *testing.T) {
	f := newFixture(t)
	tiny := f.request(payout.NetworkArbitrum, 1000, 0)
	c := newFakeChain(payout.NetworkArbitrum)
	c.tokenBalance = big.NewInt(9_999_999)
	sender := &sentTexts{}
	engineWithSender(f, c, evmSigner(), sender).Step(f.ctx)
	msgs := matching(sender.all(), fmt.Sprintf("Payout #%d ", tiny))
	require.Len(t, msgs, 1)
	require.Contains(t, msgs[0], "holds USDC 9.99, 0.01 short")
}

// More than one round's scan of unpayable requests: the next round goes on
// from where the last one stopped, so a payable request behind them is paid.
func TestEngineQueueScanResumesAcrossRounds(t *testing.T) {
	f := newFixture(t)
	for i := 0; i < payout.MaxQueuedScanForTest+50; i++ {
		f.request(payout.NetworkArbitrum, 50000, 0)
	}
	payable := f.request(payout.NetworkArbitrum, 5000, 0)
	c := newFakeChain(payout.NetworkArbitrum)
	c.tokenBalance = big.NewInt(120_000_000)
	e := engineFor(f, c, evmSigner(), nil)
	e.Step(f.ctx)
	require.Equal(t, payout.StatusQueued, f.req(payable).Status, "past this round's scan")
	e.Step(f.ctx)
	require.Equal(t, payout.StatusConfirming, f.req(payable).Status)
}

// Without a notification channel the pending-approval notice is not marked
// delivered: it goes out once a channel is configured.
func TestEnginePendingApprovalNoticeWaitsForAChannel(t *testing.T) {
	f := newFixture(t)
	id := f.pending(payout.NetworkArbitrum, 30000)
	c := newFakeChain(payout.NetworkArbitrum)
	engineFor(f, c, evmSigner(), nil).Step(f.ctx) // no sender
	require.Zero(t, f.count(`SELECT count(*) FROM owner_payout_requests WHERE notified_at IS NOT NULL`))
	sender := &sentTexts{}
	engineWithSender(f, c, evmSigner(), sender).Step(f.ctx)
	require.Equal(t, 1, f.count(`SELECT count(*) FROM owner_payout_requests WHERE id = $1 AND notified_at IS NOT NULL`, id))
	require.Len(t, matching(sender.all(), "waiting for approval"), 1)
}

// A periodic RPC rate limit (here: every 100th preflight fails) never
// starves the payable request behind a long unpayable head: each round goes
// on from the last candidate it finished with.
func TestEngineQueueScanSurvivesRateLimits(t *testing.T) {
	f := newFixture(t)
	for i := 0; i < 150; i++ {
		f.request(payout.NetworkArbitrum, 50000, 0)
	}
	payable := f.request(payout.NetworkArbitrum, 5000, 0)
	c := newFakeChain(payout.NetworkArbitrum)
	c.tokenBalance = big.NewInt(120_000_000)
	c.preflightErr = func(n int) error {
		if n%100 == 0 {
			return errors.New("rpc: 429 too many requests")
		}
		return nil
	}
	e := engineFor(f, c, evmSigner(), nil)
	for i := 0; i < 5 && f.req(payable).Status == payout.StatusQueued; i++ {
		e.Step(f.ctx)
	}
	require.Equal(t, payout.StatusConfirming, f.req(payable).Status)
}

// Alerts go out from a bounded queue: a stalled channel never holds up a
// round (the payable request is claimed at once), the per-request dedupe
// holds, and a dropped alert is sent on its next occurrence.
func TestEngineAlertsDoNotBlockTheRound(t *testing.T) {
	f := newFixture(t)
	var unpayable []int64
	for i := 0; i < 20; i++ {
		unpayable = append(unpayable, f.request(payout.NetworkArbitrum, 50000, 0))
	}
	payable := f.request(payout.NetworkArbitrum, 5000, 0)
	c := newFakeChain(payout.NetworkArbitrum)
	c.tokenBalance = big.NewInt(120_000_000)
	sender := &blockingSender{release: make(chan struct{})}
	n := payout.NewNotifier(sender, t.Logf)
	n.StartAsync(4)
	setup := payout.NetworkSetup{Chain: c, Signer: evmSigner(), Verifier: fakeVerifier{}, MaxTxFee: big.NewInt(1_000_000), MaxDailyAttempts: 500,
		FeeAsset: "ETH", Trusted: []string{evmPayer}}
	e := payout.NewEngine(f.store, n, payout.Config{StaleClaim: time.Nanosecond, EVMRebroadcast: time.Nanosecond, Logf: t.Logf},
		map[string]payout.NetworkSetup{payout.NetworkArbitrum: setup})
	f.exec(`UPDATE owner_payout_requests SET notified_at = now()`) // only the alerts here
	start := time.Now()
	e.Step(f.ctx)
	require.Less(t, time.Since(start), 10*time.Second, "the round never waits on the channel")
	require.Equal(t, payout.StatusConfirming, f.req(payable).Status)
	close(sender.release)
	require.True(t, n.Flush(10*time.Second))
	sent := len(matching(sender.all(), " short; top up"))
	require.Greater(t, sent, 0)
	require.Less(t, sent, len(unpayable), "the queue is bounded: the rest were dropped")
	// The dropped ones are sent on their next occurrence; the sent ones are
	// deduped for the hour.
	c.outcome = exact(1)
	e.Step(f.ctx) // settles the payable request
	e.Step(f.ctx) // scans the unpayable ones again
	require.True(t, n.Flush(10*time.Second))
	e.Step(f.ctx)
	require.True(t, n.Flush(10*time.Second))
	for _, id := range unpayable {
		require.LessOrEqual(t, len(matching(sender.all(), fmt.Sprintf("Payout #%d ", id))), 1, "#%d deduped", id)
	}
}

type blockingSender struct {
	sentTexts
	release chan struct{}
}

func (s *blockingSender) Send(ctx context.Context, text string) error {
	<-s.release
	return s.sentTexts.Send(ctx, text)
}

// A request that becomes queued behind the scan position (here: approved
// after the payer skipped a later unaffordable one) is reached within a
// bounded number of rounds, even while newer payable requests keep
// arriving: a claim restarts the scan from the oldest.
func TestEngineApprovedBehindTheScanPositionIsReached(t *testing.T) {
	f := newFixture(t)
	c := newFakeChain(payout.NetworkSolana)
	c.tokenBalance = big.NewInt(1_000_000_000) // $1,000
	c.outcome = exact(5000)
	e := engineFor(f, c, solSigner(), nil)
	early := f.pending(payout.NetworkSolana, 25000)      // #40: $250, waiting for approval
	tooBig := f.request(payout.NetworkSolana, 200000, 0) // #41: $2,000, unaffordable
	first := f.request(payout.NetworkSolana, 5000, 0)    // #42: payable
	e.Step(f.ctx)                                        // skips #41, claims #42
	require.Equal(t, payout.StatusQueued, f.req(tooBig).Status)
	require.NotEqual(t, payout.StatusQueued, f.req(first).Status)
	f.approve(early)
	claimedEarly := false
	for round := 0; round < 12 && !claimedEarly; round++ {
		f.request(payout.NetworkSolana, 5000, 0) // newer payable requests keep arriving
		e.Step(f.ctx)
		claimedEarly = f.req(early).Status != payout.StatusQueued
	}
	require.True(t, claimedEarly, "the approved request behind the position is claimed")
	require.Equal(t, payout.StatusQueued, f.req(tooBig).Status)
}

// A claim voided after the scan moved on (a crash between claim and
// signing, then the stale claim voided) is claimed again before the newer
// requests behind it.
func TestEngineVoidedClaimIsRetriedFirst(t *testing.T) {
	f := newFixture(t)
	c := newFakeChain(payout.NetworkSolana)
	c.tokenBalance = big.NewInt(100_000_000) // $100
	tooBig := f.request(payout.NetworkSolana, 50000, 0)
	voided := f.request(payout.NetworkSolana, 5000, 0)
	newer := f.request(payout.NetworkSolana, 5000, 0)
	e := engineFor(f, c, solSigner(), nil)
	payout.SetTestHooks(e, func() { panic("crash after claim") }, nil, nil)
	require.Panics(t, func() { e.Step(f.ctx) })
	require.Equal(t, payout.StatusReserved, f.req(voided).Status)
	payout.SetTestHooks(e, nil, nil, nil)
	e.Step(f.ctx) // the stale claim is voided
	require.Equal(t, payout.StatusQueued, f.req(voided).Status)
	e.Step(f.ctx)
	require.Equal(t, payout.StatusConfirming, f.req(voided).Status)
	require.Equal(t, payout.StatusQueued, f.req(newer).Status)
	require.Equal(t, payout.StatusQueued, f.req(tooBig).Status)
}
