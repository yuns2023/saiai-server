package payout

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/big"
	"sync"
	"sync/atomic"
	"time"
)

// NetworkSetup is one network of the payer process.
type NetworkSetup struct {
	Chain    Chain
	Signer   Signer   // nil = no usable key in this process: track only, never sign
	Verifier Verifier // required with Signer
	// DisabledReason explains a nil Signer (alerts).
	DisabledReason string
	// Trusted is the set of payer addresses this process accepts as the
	// signer of a stored attempt (current key + retired keys, from the
	// payer's configuration). Settlement of anything else freezes.
	Trusted []string
	// MaxTxFee is the hard cap of one transaction's worst-case fee
	// (wei / lamports); MaxDailyAttempts bounds signed attempts per UTC
	// day (the network's daily gas budget = MaxDailyAttempts × MaxTxFee).
	MaxTxFee         *big.Int
	MaxDailyAttempts int
	FeeAsset         string // ETH / SOL
	// Low-funds alert thresholds (token units, native units).
	LowToken  *big.Int
	LowNative *big.Int
	// BalanceAsset is the asset symbol the idle balance check reads every
	// Config.BalanceCheckInterval, queue or not ("" = no idle check).
	BalanceAsset string
}

// Config tunes the engine.
type Config struct {
	PollInterval time.Duration // default 15s
	// StaleClaim: a reserved request without an attempt older than this is
	// voided back to queued (crash / pause between claim and persist).
	StaleClaim time.Duration // default 2m
	// SolanaStartupHold: no Solana signing until this long after start,
	// so any transaction signed before a restart has expired before the
	// wallet history check runs.
	SolanaStartupHold time.Duration // default 3m
	// StuckAfter: a request not final this long after signing is moved to
	// review (still tracked) and alerted.
	StuckAfter time.Duration // default 30m
	// Rebroadcast interval of a not-final attempt.
	EVMRebroadcast    time.Duration // default 60s
	SolanaRebroadcast time.Duration // default 10s
	// SolanaHoldBlocks: after start, Solana signing waits until the
	// finalized block height has advanced this far past the height seen at
	// start, so every blockhash a previous run could have signed with has
	// expired before the wallet history check (default 300 > 150 validity).
	SolanaHoldBlocks uint64
	// BalanceCheckInterval: how often the hot wallet balances are read and
	// logged without any queued request (default 1h; a failed read is
	// retried after at most BalanceRetry).
	BalanceCheckInterval time.Duration
	Logf                 func(format string, args ...any)
	// Alive reports that the payer singleton lock is still held; when it
	// returns false nothing is signed or broadcast (nil = always alive).
	Alive func() bool
}

func (c *Config) defaults() {
	if c.PollInterval <= 0 {
		c.PollInterval = 15 * time.Second
	}
	if c.StaleClaim <= 0 {
		c.StaleClaim = 2 * time.Minute
	}
	if c.SolanaStartupHold < 0 {
		c.SolanaStartupHold = 0
	}
	if c.StuckAfter <= 0 {
		c.StuckAfter = 30 * time.Minute
	}
	if c.EVMRebroadcast <= 0 {
		c.EVMRebroadcast = 60 * time.Second
	}
	if c.SolanaRebroadcast <= 0 {
		c.SolanaRebroadcast = 10 * time.Second
	}
	if c.SolanaHoldBlocks == 0 {
		c.SolanaHoldBlocks = 300
	}
	if c.BalanceCheckInterval <= 0 {
		c.BalanceCheckInterval = time.Hour
	}
	if c.Logf == nil {
		c.Logf = func(string, ...any) {}
	}
}

type netState struct {
	NetworkSetup
	name        string
	ready       bool
	readyReason string
	identityOK  bool   // the RPC serves the expected chain
	startHeight uint64 // Solana finalized height at the first check (0 = not read)
	holding     bool   // Solana start-up hold: rebroadcast of stored attempts only
	// queueResume: the queued request id the claim scan resumes after (0 =
	// from the oldest): the last candidate it skipped for its own reason.
	queueResume int64
	// balanceKey: the usable key of the latest round whose RPC passed the
	// identity check (nil = none); written by the round, read by the
	// balance watch.
	balanceKey atomic.Pointer[PayerKey]
	// Balance watch only (its own goroutine): next read, and consecutive
	// reads that found the token account missing or unusable.
	nextBalanceCheck time.Time
	tokenNoteStreak  int
	// remembered: every attempt this process persisted or settled, and every
	// ledger-known signature the wallet history scan observed on chain. A
	// database that loses one, re-owns it or regresses its request has gone
	// back in time under this payer.
	remembered map[string]*anchor
}

// anchor is a remembered attempt.
type anchor struct {
	requestID int64
	status    string // "" = signed or later; paid / refunded = at least that final state
}

func (ns *netState) remember(txID string, requestID int64, status string) {
	if a, ok := ns.remembered[txID]; ok && a.status != "" && status == "" {
		return
	}
	ns.remembered[txID] = &anchor{requestID: requestID, status: status}
}

func (ns *netState) trusted(addr string) bool {
	for _, t := range ns.Trusted {
		if sameAddress(ns.name, t, addr) {
			return true
		}
	}
	return false
}

// Engine is the payer state machine.
type Engine struct {
	store    *Store
	notifier *Notifier
	cfg      Config
	nets     []*netState
	now      func() time.Time
	started  time.Time

	mu sync.Mutex
	// unsentPending: request notices already logged as undelivered.
	unsentPending map[int64]bool

	// Test hooks (nil in production).
	hookAfterClaim   func()
	hookAfterSign    func()
	hookAfterPersist func() error
	hookBeforeSend   func(requestID, attemptID int64)
	hookFreezeErr    func() error
}

// alive: the payer singleton lock is still held (always true without one).
func (e *Engine) alive() bool { return e.cfg.Alive == nil || e.cfg.Alive() }

// NewEngine builds an engine over the given networks.
func NewEngine(store *Store, notifier *Notifier, cfg Config, nets map[string]NetworkSetup) *Engine {
	cfg.defaults()
	if notifier == nil {
		notifier = NewNotifier(nil, cfg.Logf)
	}
	e := &Engine{store: store, notifier: notifier, cfg: cfg, now: time.Now, unsentPending: map[int64]bool{}}
	e.started = e.now()
	for _, name := range []string{NetworkArbitrum, NetworkSolana} {
		n, ok := nets[name]
		if !ok || n.Chain == nil {
			continue
		}
		if n.Signer != nil && (n.Verifier == nil || n.Signer.Key().Network != name) {
			n.Signer, n.DisabledReason = nil, "signer or verifier misconfigured"
		}
		e.nets = append(e.nets, &netState{NetworkSetup: n, name: name, remembered: map[string]*anchor{}})
	}
	return e
}

func (e *Engine) logf(format string, args ...any) { e.cfg.Logf(format, args...) }

// Run steps until ctx is done; the idle balance watch (watchBalances)
// runs beside the rounds from the end of the first one.
func (e *Engine) Run(ctx context.Context) {
	t := time.NewTicker(e.cfg.PollInterval)
	defer t.Stop()
	watching := false
	for {
		e.safeStep(ctx)
		if !watching {
			// After the first round: it sets the usable keys the watch reads with.
			watching = true
			go e.watchBalances(ctx)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (e *Engine) safeStep(ctx context.Context) {
	defer func() {
		if r := recover(); r != nil {
			// Never print the panic value: it could carry transaction data.
			e.logf("payer: step panicked; continuing")
			e.notifier.Alert(ctx, AlertError, "panic", "payer: internal error (panic) in a payout step; check the payer logs")
		}
	}()
	e.Step(ctx)
}

// Step runs one round: notifications, then every network.
func (e *Engine) Step(ctx context.Context) {
	e.notifyRequests(ctx)
	for _, ns := range e.nets {
		if err := e.stepNetwork(ctx, ns); err != nil {
			e.logf("payer %s: %v", ns.name, err)
			e.notifier.Alert(ctx, AlertError, ns.name, "payer "+ns.name+": a payout step failed; see the payer logs")
		}
	}
	e.alertStuck(ctx)
}

// noticeBatch / noticeBudget bound one round's request notices: they are
// sent synchronously (the marker is written only after a successful send)
// inside the payout round, so a slow channel delays a round by at most
// about noticeBudget plus one send; a failed or missing channel stops the
// batch at the first one.
const (
	noticeBatch  = 5
	noticeBudget = 20 * time.Second
)

// notifyRequests announces every request created from migration 145 on,
// once delivered (at least once: a crash between the send and the mark
// repeats it, a failed send is retried next round). The text says what the
// request is now, so an administrator is never asked to approve one that
// was already decided, cancelled or paid. Without a configured sender
// nothing is marked: the notices go out once a channel is configured (the
// log says so once per request per process).
func (e *Engine) notifyRequests(ctx context.Context) {
	if !e.alive() {
		return
	}
	list, err := e.store.UnnotifiedRequests(ctx, noticeBatch)
	if err != nil {
		e.logf("payer: unannounced requests read failed: %v", err)
		return
	}
	start := e.now()
	for _, q := range list {
		if e.now().Sub(start) > noticeBudget {
			return
		}
		if err := e.notifier.Deliver(ctx, RequestNotice(q)); err != nil {
			e.mu.Lock()
			first := !e.unsentPending[q.ID]
			e.unsentPending[q.ID] = true
			e.mu.Unlock()
			if first || !errors.Is(err, ErrNoSender) {
				e.logf("payer: notice of #%d not delivered (retried next round): %v", q.ID, err)
			}
			return
		}
		if err := e.store.MarkNotified(ctx, q.ID); err != nil {
			e.logf("payer: notice of #%d sent but not recorded (it will be sent again): %v", q.ID, err)
			return
		}
	}
}

// RequestNotice is the operator message of a new request as it is now.
func RequestNotice(q QueuedNotice) string {
	line := "New payout request " + RequestLine(q.ID, q.Network, q.Asset, q.AmountCents, q.Address)
	above := q.AmountCents > q.ThresholdCents
	review := fmt.Sprintf("above the %s review threshold", FormatCents(q.ThresholdCents))
	switch {
	case q.Status == StatusPendingApproval:
		return line + "; waiting for approval (" + review + "): approve or reject it in the admin backend (提现管理)"
	case q.Decision == "rejected":
		return line + " (" + review + "): already rejected, the amount went back to the owner"
	case q.Decision == "approved":
		return line + " (" + review + "): already approved, now " + q.Status
	case above && q.Status == StatusCancelled:
		return line + " (" + review + "): cancelled by the owner before a decision"
	case q.Status == StatusCancelled:
		return line + ": already cancelled by the owner"
	case q.Status == StatusQueued:
		return line
	default:
		return line + ": now " + q.Status
	}
}

func (e *Engine) alertStuck(ctx context.Context) {
	u, err := e.store.OldestUnresolved(ctx)
	if err != nil || u == nil {
		return
	}
	age := e.now().Sub(u.Since)
	if u.Status == StatusReview || age >= e.cfg.StuckAfter {
		e.notifier.Alert(ctx, AlertStuck, "all", fmt.Sprintf("Payouts need attention: %d unresolved; oldest #%d %s %s for %s",
			u.Count, u.ID, u.Network, u.Status, age.Truncate(time.Minute)))
	}
}

func (e *Engine) disable(ctx context.Context, ns *netState, reason string) {
	if ns.readyReason != reason {
		e.logf("payer %s: signing disabled: %s", ns.name, reason)
	}
	ns.ready, ns.holding, ns.readyReason = false, false, reason
	e.notifier.Alert(ctx, AlertDisabled, ns.name, "Payouts on "+ns.name+" are disabled (key or configuration); see the payer logs")
}

// Freeze reason codes. The stored frozen_reason is "<code>: <detail>";
// alerts carry the code only (details may hold RPC-supplied text).
const (
	FreezeWalletHistory   = "wallet_history_mismatch"
	FreezeNonceUnknown    = "nonce_consumed_unknown"
	FreezeAnomalous       = "anomalous_success"
	FreezeStoredAttempt   = "stored_attempt_invalid"
	FreezeFeeAboveMax     = "fee_above_signed_max"
	FreezeDBRegressed     = "database_regressed"
	FreezeUntrustedSigner = "untrusted_signer"
	FreezeNoLiveIntent    = "no_live_intent"
	FreezeOperator        = "operator"
)

// freezePriority orders freeze codes, most serious first.
var freezePriority = []string{FreezeDBRegressed, FreezeUntrustedSigner, FreezeStoredAttempt, FreezeNonceUnknown,
	FreezeAnomalous, FreezeFeeAboveMax, FreezeWalletHistory, FreezeNoLiveIntent, FreezeOperator}

// FrozenCode returns the most serious known code of a chain state's
// frozen_codes (never parsed from the free-text reason), or "unknown".
func FrozenCode(codes []string) string {
	seen := map[string]bool{}
	for _, c := range codes {
		seen[c] = true
	}
	for _, c := range freezePriority {
		if seen[c] {
			return c
		}
	}
	return "unknown"
}

func (e *Engine) freeze(ctx context.Context, ns *netState, code, detail string, evmSender string) {
	ns.ready, ns.holding, ns.readyReason = false, false, "frozen: "+code
	e.logf("payer %s: freezing (%s): %s", ns.name, code, detail)
	err := error(nil)
	if e.hookFreezeErr != nil {
		err = e.hookFreezeErr()
	}
	if err == nil {
		err = e.store.Freeze(ctx, ns.name, code+": "+detail, evmSender)
	}
	if err != nil {
		e.logf("payer %s: freeze failed (network stays not ready in this process): %v", ns.name, err)
		e.notifier.Alert(ctx, AlertError, ns.name, "Payouts on "+ns.name+": a freeze could not be stored; this payer stopped signing on it")
		return
	}
	e.notifier.Alert(ctx, AlertFrozen, ns.name, "Payouts on "+ns.name+" are FROZEN ("+code+")")
}

type identityChecker interface {
	CheckIdentity(ctx context.Context) error
}

// CheckIdentity verifies the EVM chain id.
func (c *EVMChain) CheckIdentity(ctx context.Context) error { return c.CheckChainID(ctx) }

// CheckIdentity verifies the Solana genesis hash.
func (c *SolanaChain) CheckIdentity(ctx context.Context) error { return c.CheckGenesis(ctx) }

// recoverNetwork is the start-up (and after-freeze) gate: chain identity,
// the Solana start-up hold, and the wallet history check against the
// ledger. Until it passes the network stays paused.
func (e *Engine) checkIdentity(ctx context.Context, ns *netState) error {
	if ns.identityOK {
		return nil
	}
	if ic, ok := ns.Chain.(identityChecker); ok {
		if err := ic.CheckIdentity(ctx); err != nil {
			return err
		}
	}
	ns.identityOK = true
	return nil
}

type heightReader interface {
	FinalizedBlockHeight(ctx context.Context) (uint64, error)
}

// recoverNetwork returns stop=true when it froze (or tried to freeze) the
// network: the caller ends this network's round at once — no in-flight
// settlement, void or rebroadcast — whether or not the freeze write
// succeeded.
func (e *Engine) recoverNetwork(ctx context.Context, ns *netState, key PayerKey) (stop bool, err error) {
	ns.holding = false // set again only while the start-up hold applies
	if ns.name == NetworkSolana {
		// During the hold, stored and re-verified attempts may still be
		// rebroadcast (holding); only new signatures wait.
		if e.now().Sub(e.started) < e.cfg.SolanaStartupHold {
			ns.holding, ns.readyReason = true, "start-up hold (earlier signatures must expire first)"
			return false, nil
		}
		if hr, ok := ns.Chain.(heightReader); ok {
			h, err := hr.FinalizedBlockHeight(ctx)
			if err != nil {
				ns.readyReason = "start-up hold: block height unavailable"
				return false, err
			}
			if ns.startHeight == 0 {
				ns.startHeight = h
			}
			if h <= ns.startHeight+e.cfg.SolanaHoldBlocks {
				ns.holding, ns.readyReason = true, "start-up hold (earlier blockhashes must expire first)"
				return false, nil
			}
		}
	}
	ok, code, reason, err := e.checkWallet(ctx, ns, key)
	if err != nil {
		ns.readyReason = "wallet check incomplete"
		return false, err
	}
	if !ok {
		e.freeze(ctx, ns, code, reason, evmSenderOf(key))
		return true, nil
	}
	ns.ready, ns.holding, ns.readyReason = true, false, ""
	return false, nil
}

func evmSenderOf(key PayerKey) string {
	if key.Network == NetworkArbitrum {
		return key.Address
	}
	return ""
}

// checkWallet returns ok, or the freeze code and detail: database
// continuity first (anchor + every attempt this process persisted), then
// the hot wallet's on-chain history against the ledger.
func (e *Engine) checkWallet(ctx context.Context, ns *netState, key PayerKey) (bool, string, string, error) {
	if ok, detail, err := e.checkContinuity(ctx, ns); err != nil || !ok {
		return ok, FreezeDBRegressed, detail, err
	}
	view, err := e.store.WalletView(ctx, key)
	if err != nil {
		return false, "", "", err
	}
	ok, reason, err := ns.Chain.CheckWallet(ctx, key, view)
	if err == nil && ok {
		rok, detail, rerr := e.rememberObserved(ctx, ns, key)
		if rerr != nil {
			return false, "", "", rerr
		}
		if !rok {
			return false, FreezeDBRegressed, detail, nil
		}
	}
	return ok, FreezeWalletHistory, reason, err
}

// checkContinuity: every remembered attempt is still in the database
// (one query), owned by the same request, and that request has not gone
// back (to queued / reserved / cancelled, or from paid / refunded).
func (e *Engine) checkContinuity(ctx context.Context, ns *netState) (bool, string, error) {
	if len(ns.remembered) == 0 {
		return true, "", nil
	}
	ids := make([]string, 0, len(ns.remembered))
	for id := range ns.remembered {
		ids = append(ids, id)
	}
	got, err := e.store.AnchorStatuses(ctx, ns.name, ids)
	if err != nil {
		return false, "", err
	}
	for id, a := range ns.remembered {
		st, found := got[id]
		switch {
		case !found:
			return false, fmt.Sprintf("attempt %s of #%d is gone", id, a.requestID), nil
		case st.RequestID != a.requestID:
			return false, fmt.Sprintf("attempt %s moved from #%d to #%d", id, a.requestID, st.RequestID), nil
		case st.Status != StatusSigned && st.Status != StatusConfirming && st.Status != StatusReview &&
			st.Status != StatusPaid && st.Status != StatusRefunded:
			return false, fmt.Sprintf("#%d regressed to %s", a.requestID, st.Status), nil
		case a.status != "" && st.Status != a.status:
			return false, fmt.Sprintf("#%d regressed from %s to %s", a.requestID, a.status, st.Status), nil
		}
	}
	return true, "", nil
}

// historyObserver is implemented by chains whose wallet check sees
// ledger-known signatures on chain (Solana).
type historyObserver interface {
	ObservedKnown(addr string) []string
}

// rememberObserved adds the ledger-known signatures the wallet history
// scan saw on chain to the remembered set.
func (e *Engine) rememberObserved(ctx context.Context, ns *netState, key PayerKey) (bool, string, error) {
	ho, ok := ns.Chain.(historyObserver)
	if !ok {
		return true, "", nil
	}
	var fresh []string
	for _, id := range ho.ObservedKnown(key.Address) {
		if _, known := ns.remembered[id]; !known {
			fresh = append(fresh, id)
		}
	}
	if len(fresh) == 0 {
		return true, "", nil
	}
	got, err := e.store.AnchorStatuses(ctx, ns.name, fresh)
	if err != nil {
		return false, "", err
	}
	for _, id := range fresh {
		st, found := got[id]
		if !found {
			// The scan matched it to the ledger moments ago.
			return false, "ledger-known attempt " + id + " seen on chain is gone", nil
		}
		status := ""
		if st.Status == StatusPaid || st.Status == StatusRefunded {
			status = st.Status
		}
		ns.remember(id, st.RequestID, status)
	}
	return true, "", nil
}

func (e *Engine) stepNetwork(ctx context.Context, ns *netState) error {
	if !e.alive() {
		return errors.New("payer singleton lock lost; not working")
	}
	release, ok, err := e.store.TryLockNetwork(ctx, ns.name)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	defer release()

	gate, err := e.store.ReadGate(ctx, ns.name)
	if err != nil {
		return err
	}
	var key *PayerKey
	if ns.Signer != nil {
		k := ns.Signer.Key()
		if gate.ActiveKey == k.Address && gate.ActiveKeyVersion == k.KeyVersion && (k.Network != NetworkArbitrum || gate.SenderRow) {
			key = &k
		} else {
			e.disable(ctx, ns, "the local payer key does not match the active payer key row (network, key_version, address)")
		}
	} else {
		e.disable(ctx, ns, ns.DisabledReason)
	}
	if err := e.checkIdentity(ctx, ns); err != nil {
		// Never settle, sign or broadcast through an RPC that failed its
		// chain identity check.
		ns.ready, ns.holding, ns.readyReason = false, false, "RPC identity check failed"
		ns.balanceKey.Store(nil)
		if _, perr := e.store.SyncPause(ctx, ns.name, true); perr != nil {
			return perr
		}
		return fmt.Errorf("RPC identity check: %w", err)
	}
	// The balance watch reads with this round's usable key (frozen, paused
	// or idle alike); it never runs inside the round or its lock.
	ns.balanceKey.Store(key)
	// Database continuity before anything writes (in-flight handling
	// included): a database that went back in time stops every write.
	if len(ns.remembered) > 0 {
		if ok, detail, err := e.checkContinuity(ctx, ns); err != nil {
			return err
		} else if !ok {
			e.freeze(ctx, ns, FreezeDBRegressed, detail, "")
			return nil
		}
	}
	if gate.Frozen && FrozenCode(gate.FrozenCodes) == FreezeDBRegressed {
		ns.ready, ns.holding, ns.readyReason = false, false, "frozen: "+FreezeDBRegressed
		e.notifier.Alert(ctx, AlertFrozen, ns.name, "Payouts on "+ns.name+" are FROZEN ("+FreezeDBRegressed+")")
		_, err := e.store.SyncPause(ctx, ns.name, true)
		return err
	}
	if gate.Frozen {
		ns.ready, ns.holding, ns.readyReason = false, false, "frozen"
		e.notifier.Alert(ctx, AlertFrozen, ns.name, "Payouts on "+ns.name+" are FROZEN ("+FrozenCode(gate.FrozenCodes)+")")
	} else if key != nil && !ns.ready {
		stop, rerr := e.recoverNetwork(ctx, ns, *key)
		if rerr != nil {
			e.logf("payer %s: recovery check: %v", ns.name, rerr)
		}
		if stop {
			// The recovery check froze (or failed to freeze) the network:
			// nothing else this round (no in-flight settlement, void or
			// rebroadcast). Best-effort pause; the round ends either way.
			if _, perr := e.store.SyncPause(ctx, ns.name, true); perr != nil {
				e.logf("payer %s: pause after freeze failed: %v", ns.name, perr)
			}
			return nil
		}
		gate, err = e.store.ReadGate(ctx, ns.name)
		if err != nil {
			return err
		}
	}
	// The mirror stays paused during the Solana start-up hold (no new
	// signature anywhere); stored attempts are still rebroadcast through
	// the broadcast gate, which does not depend on it.
	paused := !gate.Enabled || key == nil || gate.Frozen || !ns.ready
	if _, err := e.store.SyncPause(ctx, ns.name, paused); err != nil {
		return err
	}

	inflight, err := e.store.Inflight(ctx, ns.name)
	if err != nil {
		return err
	}
	if inflight != nil {
		return e.handleInflight(ctx, ns, key, inflight, !gate.Frozen && ns.ready)
	}
	if paused || key == nil || !ns.ready {
		return nil
	}
	return e.claimAndSign(ctx, ns, *key)
}

// ------------------------------------------------------------ claim --

// BalanceRetry bounds the wait after a failed idle balance read and the
// re-check of a token account found missing or unusable.
const BalanceRetry = 5 * time.Minute

// balanceTick is how often the balance watch looks for a due network;
// balanceReadTimeout bounds one network's read.
const (
	balanceTick        = 30 * time.Second
	balanceReadTimeout = time.Minute
)

// watchBalances runs the idle balance check beside the payout rounds
// until ctx is done. It holds no network lock and touches no database, so
// a slow RPC never delays a claim, a broadcast or a settlement.
func (e *Engine) watchBalances(ctx context.Context) {
	t := time.NewTicker(balanceTick)
	defer t.Stop()
	for {
		e.safeBalanceStep(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (e *Engine) safeBalanceStep(ctx context.Context) {
	defer func() {
		if r := recover(); r != nil {
			e.logf("payer: balance check panicked; continuing")
		}
	}()
	e.balanceStep(ctx)
}

// balanceStep checks every network that has a usable key and is due.
func (e *Engine) balanceStep(ctx context.Context) {
	for _, ns := range e.nets {
		if !e.alive() {
			return
		}
		if key := ns.balanceKey.Load(); key != nil {
			e.checkBalances(ctx, ns, *key)
		}
	}
}

// checkBalances reads the hot wallet balances once per
// BalanceCheckInterval (counted from the end of the previous read), logs
// them and alerts below the low-funds thresholds. A token account found
// missing or unusable is re-read after BalanceRetry and alerted only when
// two reads in a row agree (a lagging RPC node can briefly miss a new
// account). Read-only: a failed read is logged and retried sooner; it
// never changes the network's state.
func (e *Engine) checkBalances(ctx context.Context, ns *netState, key PayerKey) {
	br, ok := ns.Chain.(BalanceReader)
	if !ok || ns.BalanceAsset == "" || e.now().Before(ns.nextBalanceCheck) {
		return
	}
	rctx, cancel := context.WithTimeout(ctx, balanceReadTimeout)
	b, err := br.Balances(rctx, key, ns.BalanceAsset)
	cancel()
	done := e.now()
	retry := done.Add(min(BalanceRetry, e.cfg.BalanceCheckInterval))
	if err != nil {
		ns.nextBalanceCheck = retry
		e.logf("payer %s: hot wallet balance read failed: %v", ns.name, err)
		return
	}
	text := ns.balanceText(ns.BalanceAsset, b.Token, b.TokenNote, b.Native)
	if b.Token == nil && b.TokenNote != "" {
		ns.tokenNoteStreak++
		if ns.tokenNoteStreak < 2 {
			ns.nextBalanceCheck = retry
			e.logf("payer %s: hot wallet balance: %s; re-checking the token account", ns.name, text)
			e.lowFunds(ctx, ns, ns.BalanceAsset, nil, "", b.Native) // the fee coin alone
			return
		}
	} else {
		ns.tokenNoteStreak = 0
	}
	ns.nextBalanceCheck = done.Add(e.cfg.BalanceCheckInterval)
	e.logf("payer %s: hot wallet balance: %s", ns.name, text)
	e.lowFunds(ctx, ns, ns.BalanceAsset, b.Token, b.TokenNote, b.Native)
}

// lowFunds alerts when the token balance (or a missing/unusable token
// account, tokenNote) or the fee coin is below its threshold; nil
// balances without a note are unknown and never alert.
func (e *Engine) lowFunds(ctx context.Context, ns *netState, asset string, token *big.Int, tokenNote string, native *big.Int) {
	lowToken := ns.LowToken != nil && token != nil && token.Cmp(ns.LowToken) < 0
	unusable := token == nil && tokenNote != ""
	lowNative := ns.LowNative != nil && native != nil && native.Cmp(ns.LowNative) < 0
	if !lowToken && !unusable && !lowNative {
		return
	}
	head, act := "is low", "top up manually"
	switch {
	case unusable && (lowToken || lowNative):
		head, act = "needs attention", "check the hot wallet's "+asset+" token account and top up manually"
	case unusable:
		head, act = "needs attention", "check the hot wallet's "+asset+" token account (a top-up alone may not fix it)"
	}
	e.notifier.Alert(ctx, AlertLowFunds, ns.name, fmt.Sprintf("Payout hot wallet on %s %s: %s; %s",
		ns.name, head, ns.balanceText(asset, token, tokenNote, native), act))
}

// balanceText renders "USDT 49.00 (alert below 50.00), SOL 0.0040 (alert
// below 0.0050)"; unknown amounts are "?".
func (ns *netState) balanceText(asset string, token *big.Int, tokenNote string, native *big.Int) string {
	tokDec := -1 // unknown asset: raw units
	if a, found := assetOf(ns.name, asset); found {
		tokDec = int(a.Decimals)
	}
	natDec := -1
	switch ns.FeeAsset {
	case "SOL":
		natDec = 9
	case "ETH":
		natDec = 18
	}
	amount := func(v *big.Int, dec, shown int) string {
		if v == nil {
			return "?"
		}
		if dec < 0 {
			return v.String() + " units"
		}
		return FormatUnits(v, dec, shown)
	}
	tok := amount(token, tokDec, 2)
	if token == nil && tokenNote != "" {
		tok = "unusable (" + tokenNote + ")"
	}
	s := asset + " " + tok
	if ns.LowToken != nil {
		s += " (alert below " + amount(ns.LowToken, tokDec, 2) + ")"
	}
	fee := ns.FeeAsset
	if fee == "" {
		fee = "fee coin"
	}
	s += ", " + fee + " " + amount(native, natDec, 4)
	if ns.LowNative != nil {
		s += " (alert below " + amount(ns.LowNative, natDec, 4) + ")"
	}
	return s
}

func (e *Engine) claimAndSign(ctx context.Context, ns *netState, key PayerKey) error {
	ok, code, reason, err := e.checkWallet(ctx, ns, key)
	if err != nil {
		return err
	}
	if !ok {
		e.freeze(ctx, ns, code, reason, evmSenderOf(key))
		return nil
	}
	// Every queued request, oldest first, page by page: one the hot wallet
	// cannot pay yet (alerted with the gap) is skipped, never blocking the
	// ones behind it. The first claim ends the round (one in flight per
	// network). Progress is kept per network across rounds while nothing is
	// claimed: ns.queueResume is the last request this scan skipped for its
	// own reason; a claim and the end of the queue reset it to the oldest.
	// A round that stops early (an RPC
	// error, a network-wide wait, a busy claim, the maxQueuedScan bound)
	// resumes after it next time, so it retries the candidate it stopped on
	// and never starts over at the unpayable head; at the end of the queue
	// the next round starts from the oldest again.
	after := ns.queueResume
	for scanned := 0; scanned < maxQueuedScan; {
		cands, err := e.store.QueuedCandidatesAfter(ctx, ns.name, after, queuedPage)
		if err != nil {
			return err
		}
		for _, c := range cands {
			if scanned >= maxQueuedScan {
				return nil
			}
			scanned++
			pre, err := ns.Chain.Preflight(ctx, c, key)
			if pre != nil {
				e.lowFunds(ctx, ns, c.Asset, pre.TokenBalance, "", pre.NativeBalance)
				e.shortfall(ctx, ns, c, pre.TokenBalance)
			}
			if nr, isNR := AsNotReady(err); isNR {
				_ = e.store.SetQueuedReason(ctx, c.ID, nr.Reason)
				if nr.Global {
					return nil
				}
				ns.queueResume, after = c.ID, c.ID
				continue
			}
			if err != nil {
				return err
			}
			req, intent, err := e.store.Claim(ctx, ClaimInput{Request: c, Key: key, HotTokenAccount: pre.SourceTokenAcct,
				NonceLatest: pre.NonceLatest, NoncePending: pre.NoncePending, NonceFinalized: pre.NonceFinalized})
			var nm *ErrNonceMismatch
			switch {
			case err == nil:
			case errors.As(err, &nm):
				if nm.ChainAhead {
					e.freeze(ctx, ns, FreezeNonceUnknown, nm.Error(), key.Address)
					return nil
				}
				return err
			case errors.Is(err, ErrBusy), errors.Is(err, ErrGateClosed):
				return nil
			default:
				if nr, isNR := AsNotReady(err); isNR {
					_ = e.store.SetQueuedReason(ctx, c.ID, nr.Reason)
					if nr.Global {
						return nil
					}
					ns.queueResume, after = c.ID, c.ID
					continue
				}
				return err
			}
			// A claim restarts the next scan from the oldest queued request,
			// so a row that became queued behind the position (approved,
			// voided, re-queued) is reached: each claim costs at most
			// ceil(queue / maxQueuedScan) rounds plus the rounds an RPC error
			// stops early, and the position only carries a scan that has not
			// claimed anything yet.
			ns.queueResume = 0
			if e.hookAfterClaim != nil {
				e.hookAfterClaim()
			}
			return e.signAndPersist(ctx, ns, key, req, intent)
		}
		if len(cands) < queuedPage {
			// End of the queue: the next round starts from the oldest.
			ns.queueResume = 0
			return nil
		}
	}
	return nil
}

// queuedPage / maxQueuedScan: candidates read per page, and at most per
// round (each one costs a chain preflight).
const (
	queuedPage    = 100
	maxQueuedScan = 1000
)

// shortfall alerts when a queued request is larger than the hot wallet's
// balance of its asset (it waits for a top-up), once per AlertInterval per
// request and asset. An unknown balance never alerts.
func (e *Engine) shortfall(ctx context.Context, ns *netState, r Request, token *big.Int) {
	if token == nil || r.AmountUnits <= 0 {
		return
	}
	need := big.NewInt(r.AmountUnits)
	if token.Cmp(need) >= 0 {
		return
	}
	dec := 6
	if a, ok := assetOf(r.Network, r.Asset); ok {
		dec = int(a.Decimals)
	}
	gap := new(big.Int).Sub(need, token)
	// Shown in cents, rounded UP: a gap below one cent never reads "0.00".
	if dec > 2 {
		unit := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(dec-2)), nil)
		if rem := new(big.Int).Mod(gap, unit); rem.Sign() > 0 {
			gap.Add(gap, new(big.Int).Sub(unit, rem))
		}
	}
	e.notifier.Alert(ctx, AlertShortfall, fmt.Sprintf("%s/%s/#%d", ns.name, r.Asset, r.ID),
		fmt.Sprintf("Payout %s waits: the hot wallet holds %s %s, %s short; top up the hot wallet on %s",
			RequestLine(r.ID, r.Network, r.Asset, r.AmountCents, r.Address), r.Asset, FormatUnits(token, dec, 2),
			FormatUnits(gap, dec, 2), ns.name))
}

func (e *Engine) voidClaim(ctx context.Context, req *Request, reason string) {
	if err := e.store.VoidClaim(ctx, req.ID, req.ClaimVersion, reason); err != nil && !errors.Is(err, ErrBusy) {
		e.logf("payer: void claim of #%d failed: %v", req.ID, err)
	}
}

// signAndPersist: re-check the destination right before signing, build
// the plan from the request snapshot + intent, (Solana) simulate the
// unsigned bytes, sign in memory, verify independently, persist the full
// signed bytes (conditional), then broadcast the bytes read back from the
// database. Any failure before the persist commits discards the signature.
func (e *Engine) signAndPersist(ctx context.Context, ns *netState, key PayerKey, req *Request, intent *Intent) error {
	pre, err := ns.Chain.Preflight(ctx, *req, key)
	if nr, isNR := AsNotReady(err); isNR {
		e.voidClaim(ctx, req, nr.Reason)
		return nil
	}
	if err != nil {
		e.voidClaim(ctx, req, "chain check before signing failed; will retry")
		return err
	}
	if ns.name == NetworkArbitrum {
		n := uint64(intent.EVMNonce)
		if intent.EVMNonce < 0 || pre.NonceLatest != n || pre.NoncePending != n || pre.NonceFinalized != n {
			e.voidClaim(ctx, req, "EVM nonce moved before signing; claim released")
			if intent.EVMNonce >= 0 && (pre.NonceLatest > n || pre.NoncePending > n || pre.NonceFinalized > n) {
				e.freeze(ctx, ns, FreezeNonceUnknown, fmt.Sprintf("EVM nonce %d consumed before signing", n), key.Address)
			}
			return nil
		}
	}
	plan, err := e.buildPlan(ctx, ns, key, req, intent, pre)
	if err != nil {
		e.voidClaim(ctx, req, "could not prepare the transaction; will retry")
		return err
	}
	if ns.name == NetworkSolana {
		unsigned, err := ns.Signer.Unsigned(plan)
		if err != nil {
			e.voidClaim(ctx, req, "could not encode the transaction; will retry")
			return err
		}
		if err := ns.Chain.Simulate(ctx, plan, unsigned); err != nil {
			if nr, isNR := AsNotReady(err); isNR {
				e.voidClaim(ctx, req, nr.Reason)
				return nil
			}
			e.voidClaim(ctx, req, "simulation unavailable; will retry")
			return err
		}
	}
	// Sign, verify and persist inside the persist transaction: the key is
	// used only after every gate check passed under its locks.
	var raw []byte
	var v Verified
	errVerify := errors.New("verify")
	sign := func() (string, []byte, *big.Int, error) {
		if !e.alive() {
			return "", nil, nil, ErrGateClosed
		}
		r, err := ns.Signer.Sign(plan)
		if err != nil {
			return "", nil, nil, fmt.Errorf("sign: %w", err)
		}
		raw = r
		if e.hookAfterSign != nil {
			e.hookAfterSign()
		}
		vv, err := ns.Verifier.Verify(r, plan)
		if err == nil && (vv.MaxFeeNative == nil || ns.MaxTxFee == nil || vv.MaxFeeNative.Cmp(ns.MaxTxFee) > 0) {
			err = errors.New("worst-case fee is above the per-transaction cap")
		}
		if err != nil {
			return "", nil, nil, fmt.Errorf("%w: %v", errVerify, err)
		}
		v = vv
		return vv.TxID, r, vv.MaxFeeNative, nil
	}
	defer func() { wipe(raw) }()
	att, err := e.store.PersistSigned(ctx, PersistInput{Request: *req, Intent: *intent, Key: key, Sign: sign,
		Blockhash: plan.Blockhash, LastValidBlockHeight: plan.LastValidBlockHeight, ContextSlot: plan.ContextSlot,
		DailyGasBudget: ns.dailyGasBudget(), MaxDailyAttempts: ns.MaxDailyAttempts})
	if err == nil && e.hookAfterPersist != nil {
		err = e.hookAfterPersist()
	}
	if err != nil {
		if errors.Is(err, ErrSingletonLost) {
			return err // nothing signed; this process stops, the next payer voids the stale claim
		}
		if nr, isNR := AsNotReady(err); isNR {
			e.voidClaim(ctx, req, nr.Reason)
			return nil
		}
		if errors.Is(err, errVerify) {
			e.voidClaim(ctx, req, "the signed transaction failed independent verification; discarded")
			return fmt.Errorf("#%d: %w", req.ID, err)
		}
		// Commit outcome unknown → ask the database (only when bytes exist).
		var existing *Attempt
		if v.TxID != "" {
			var lerr error
			existing, lerr = e.store.AttemptByTxID(ctx, ns.name, v.TxID)
			if lerr != nil {
				return fmt.Errorf("persist #%d: %v (lookup: %v)", req.ID, err, lerr)
			}
		}
		if existing == nil || existing.IntentID != intent.ID || !bytes.Equal(existing.SignedTx, raw) {
			reason := "the claim changed before the signature was stored; discarded"
			switch {
			case errors.Is(err, ErrGateClosed):
				reason = "payouts were paused before signing; claim released"
			case errors.Is(err, ErrGasBudget):
				reason = "the network's daily gas budget is used up; claim released"
			}
			e.voidClaim(ctx, req, reason)
			if errors.Is(err, ErrGateClosed) || errors.Is(err, ErrBusy) || errors.Is(err, ErrGasBudget) {
				return nil
			}
			return fmt.Errorf("persist #%d: %w", req.ID, err)
		}
		att = existing
	}
	ns.remember(att.TxID, req.ID, "")
	cur, err := e.store.Request(ctx, req.ID)
	if err != nil {
		return err
	}
	return e.broadcast(ctx, ns, &key, cur, att.TxID, true, false)
}

func wipe(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

func (e *Engine) buildPlan(ctx context.Context, ns *netState, key PayerKey, req *Request, intent *Intent, pre *Preflight) (TxPlan, error) {
	if req.AmountUnits <= 0 || req.PayerAddress != key.Address || intent.Sender != key.Address ||
		req.AmountUnits != req.AmountCents*10000 {
		return TxPlan{}, errors.New("payout: plan precondition failed")
	}
	if asset, ok := assetOf(req.Network, req.Asset); !ok || asset.Contract != req.AssetContract {
		return TxPlan{}, errors.New("payout: asset is not whitelisted")
	}
	plan := TxPlan{Network: req.Network, RequestID: req.ID, Sender: key.Address, Contract: req.AssetContract, AmountUnits: uint64(req.AmountUnits)}
	switch req.Network {
	case NetworkArbitrum:
		if intent.EVMNonce < 0 || pre.MaxFeePerGas == nil {
			return TxPlan{}, errors.New("payout: EVM plan needs a nonce and fees")
		}
		plan.Recipient = lowerHex(req.Address)
		plan.ChainID, plan.Nonce = ArbitrumChainID, uint64(intent.EVMNonce)
		plan.GasLimit, plan.MaxFeePerGas, plan.MaxPriorityFeePerGas = pre.GasLimit, pre.MaxFeePerGas, pre.MaxPriorityFeePerGas
	case NetworkSolana:
		asset, ok := assetOf(req.Network, req.Asset)
		if !ok {
			return TxPlan{}, errors.New("payout: asset not whitelisted")
		}
		bh, lvbh, slot, err := ns.Chain.PrepareSolana(ctx)
		if err != nil {
			return TxPlan{}, err
		}
		plan.Recipient, plan.RecipientOwner, plan.SourceTokenAccount = req.TokenAccount, req.Address, pre.SourceTokenAcct
		plan.TokenProgram = asset.TokenProgram
		plan.Blockhash, plan.LastValidBlockHeight, plan.ContextSlot = bh, lvbh, slot
		plan.ComputeUnitLimit, plan.ComputeUnitPrice = pre.ComputeUnitLimit, pre.ComputeUnitPrice
	default:
		return TxPlan{}, errors.New("payout: unknown network")
	}
	return plan, nil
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

// storedPlan rebuilds the plan of a stored attempt for re-verification
// before broadcast: fee fields are left unset (caps only).
func storedPlan(req *Request, intent *Intent, att *Attempt) TxPlan {
	p := TxPlan{Network: req.Network, RequestID: req.ID, Sender: intent.Sender, Contract: req.AssetContract, AmountUnits: uint64(req.AmountUnits)}
	if req.Network == NetworkArbitrum {
		p.Recipient, p.ChainID, p.Nonce = lowerHex(req.Address), ArbitrumChainID, uint64(intent.EVMNonce)
	} else {
		p.Recipient, p.RecipientOwner, p.Blockhash = req.TokenAccount, req.Address, att.SolanaBlockhash
		if asset, ok := assetOf(req.Network, req.Asset); ok {
			p.TokenProgram = asset.TokenProgram
		}
	}
	return p
}

// broadcast sends an attempt's bytes as read from the database, after
// re-verifying them against the request snapshot, while the broadcast
// gate (pause / key / master switch) is share-locked.
// unexpired: the latest outcome check said the attempt can still land
// (Solana: finalized height ≤ lastValidBlockHeight); it is required for
// the only exception to "not paused" — a Solana network in this payer's
// start-up hold re-sending a stored, re-verified attempt.
func (e *Engine) broadcast(ctx context.Context, ns *netState, key *PayerKey, req *Request, txID string, first, unexpired bool) error {
	if key == nil || ns.Verifier == nil || req.PayerAddress != key.Address || req.KeyVersion != key.KeyVersion || !e.alive() {
		return nil
	}
	att, err := e.store.AttemptByTxID(ctx, ns.name, txID)
	if err != nil {
		return err
	}
	if att == nil || att.Final() || att.State == AttemptExpired {
		return nil
	}
	gate, err := e.store.ReadGate(ctx, ns.name)
	if err != nil {
		return err
	}
	holdException := ns.name == NetworkSolana && ns.holding && !ns.ready && unexpired
	allowed := gate.Open(*key) || (holdException && gate.OpenForBroadcast(*key))
	if !allowed {
		return nil
	}
	if !first && att.LastBroadcastAt != nil {
		every := e.cfg.EVMRebroadcast
		if ns.name == NetworkSolana {
			every = e.cfg.SolanaRebroadcast
		}
		if e.now().Sub(*att.LastBroadcastAt) < every {
			return nil
		}
	}
	intent, err := e.store.LiveIntent(ctx, req.ID)
	if err != nil {
		return err
	}
	if intent == nil || intent.ID != att.IntentID {
		return errors.New("payout: attempt does not belong to the live intent")
	}
	v, err := ns.Verifier.Verify(att.SignedTx, storedPlan(req, intent, att))
	if err == nil && v.TxID == att.TxID && (!sameAddress(ns.name, v.Signer, intent.Sender) || !ns.trusted(v.Signer)) {
		e.freeze(ctx, ns, FreezeUntrustedSigner, fmt.Sprintf("#%d not broadcast", req.ID), "")
		return fmt.Errorf("stored attempt of #%d has an untrusted signer", req.ID)
	}
	if err != nil || v.TxID != att.TxID {
		e.freeze(ctx, ns, FreezeStoredAttempt, fmt.Sprintf("#%d not broadcast", req.ID), "")
		return fmt.Errorf("stored attempt of #%d failed verification", req.ID)
	}
	if err := e.store.MarkBroadcasting(ctx, req.ID, att.ID); err != nil {
		if errors.Is(err, ErrBusy) {
			return nil
		}
		return err
	}
	if e.hookBeforeSend != nil {
		e.hookBeforeSend(req.ID, att.ID)
	}
	raw := att.SignedTx
	sendErr := e.store.WithBroadcastGate(ctx, *key, req.ID, att.ID, holdException, func() error {
		if !e.alive() {
			return ErrGateClosed
		}
		return ns.Chain.Broadcast(ctx, raw)
	})
	if sendErr != nil && !errors.Is(sendErr, ErrGateClosed) && !errors.Is(sendErr, ErrBusy) {
		// Never "not sent": the outcome check decides.
		e.logf("payer %s: broadcast of %s for #%d returned an error (outcome decided on chain): %v", ns.name, att.TxID, req.ID, sendErr)
	}
	return nil
}

// ---------------------------------------------------------- in flight --

// handleInflight tracks the in-flight request. voidOK: the network passed
// its recovery check and is not frozen — only then is a stale claim
// released back to queued (cancellable), because after a database restore
// a "reserved without attempt" row may describe a payment that happened.
func (e *Engine) handleInflight(ctx context.Context, ns *netState, key *PayerKey, req *Request, voidOK bool) error {
	if req.Status == StatusReserved {
		// No attempt can exist (signed is set in the persist transaction).
		// A stale claim is voided; a fresh one may be another payer mid-sign.
		if !voidOK {
			return nil
		}
		stale, err := e.store.ClaimIsStale(ctx, req.ID, e.cfg.StaleClaim)
		if err != nil || !stale {
			return err
		}
		e.voidClaim(ctx, req, "claim voided before signing (payer restarted, paused or failed); will retry")
		return nil
	}
	intent, err := e.store.LiveIntent(ctx, req.ID)
	if err != nil {
		return err
	}
	if intent == nil {
		e.freeze(ctx, ns, FreezeNoLiveIntent, fmt.Sprintf("#%d", req.ID), "")
		return nil
	}
	attempts, err := e.store.Attempts(ctx, intent.ID)
	if err != nil {
		return err
	}
	for i := range attempts {
		att := attempts[i]
		if att.Final() {
			continue
		}
		// Settle only an attempt whose stored bytes verify against the
		// request snapshot and whose tx id is the id of those bytes.
		if ns.Verifier == nil {
			return fmt.Errorf("#%d: no verifier configured; not settling", req.ID)
		}
		v, err := ns.Verifier.Verify(att.SignedTx, storedPlan(req, intent, &att))
		if err != nil || v.TxID != att.TxID || v.MaxFeeNative == nil ||
			(ns.MaxTxFee != nil && v.MaxFeeNative.Cmp(ns.MaxTxFee) > 0) {
			e.freeze(ctx, ns, FreezeStoredAttempt, fmt.Sprintf("attempt %s of #%d", att.TxID, req.ID), "")
			return nil
		}
		// Settle only what a trusted payer key (from the payer's own
		// configuration, not the database) signed.
		if !sameAddress(ns.name, v.Signer, intent.Sender) || !ns.trusted(v.Signer) {
			e.freeze(ctx, ns, FreezeUntrustedSigner, fmt.Sprintf("attempt %s of #%d", att.TxID, req.ID), "")
			return nil
		}
		out, err := ns.Chain.Outcome(ctx, *req, *intent, att)
		if err != nil {
			_ = e.maybeStuck(ctx, req, RequestLine(req.ID, req.Network, req.Asset, req.AmountCents, req.Address), "chain unavailable")
			return fmt.Errorf("outcome of #%d: %w", req.ID, err)
		}
		if out.Kind == OutcomeFinalExact || out.Kind == OutcomeFinalFailed || out.Kind == OutcomeFinalAnomalous {
			if out.Fee == nil {
				out = Outcome{Kind: OutcomeInsufficient, Reason: "final outcome without a fee"}
			} else if out.Fee.Cmp(v.MaxFeeNative) > 0 {
				// The chain charged more than the signed bytes allow: the
				// evidence or the fee model is wrong. Stop and alert.
				e.freeze(ctx, ns, FreezeFeeAboveMax, fmt.Sprintf("attempt %s of #%d fee %s > max %s", att.TxID, req.ID, out.Fee, v.MaxFeeNative), "")
				return nil
			}
		}
		if att.State == AttemptExpired && (out.Kind == OutcomeNotFinal || out.Kind == OutcomeExpiredUnknown) {
			// Still unknown: stays in review, never rebroadcast.
			continue
		}
		if done, err := e.applyOutcome(ctx, ns, key, req, intent, &att, out); done || err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) applyOutcome(ctx context.Context, ns *netState, key *PayerKey, req *Request, intent *Intent, att *Attempt, out Outcome) (bool, error) {
	line := RequestLine(req.ID, req.Network, req.Asset, req.AmountCents, req.Address)
	switch out.Kind {
	case OutcomeFinalExact:
		if err := e.store.MarkPaid(ctx, req.ID, att.ID, out, ns.FeeAsset); err != nil {
			return true, err
		}
		ns.remember(att.TxID, req.ID, StatusPaid)
		e.notifier.Event(ctx, NoticePaid, req.ID, "Payout paid "+line)
		return true, nil
	case OutcomeFinalFailed:
		refunded, err := e.store.SettleFailed(ctx, req.OwnerUserID, req.ID, att.ID, out)
		if errors.Is(err, ErrNetworkFrozen) {
			return true, nil // refunds wait until the network is reconciled
		}
		if errors.Is(err, ErrRefundBlocked) {
			return true, nil // blocked from automatic refund: a person decides
		}
		if err != nil {
			return true, err
		}
		if refunded {
			ns.remember(att.TxID, req.ID, StatusRefunded)
			e.notifier.Event(ctx, NoticeRefunded, req.ID, "Payout transaction failed on chain; refunded to the owner "+line)
		}
		return true, nil
	case OutcomeFinalAnomalous, OutcomeNonceConsumedUnknown:
		sender := ""
		if out.Kind == OutcomeNonceConsumedUnknown {
			sender = intent.Sender
		}
		code := FreezeAnomalous
		if out.Kind == OutcomeNonceConsumedUnknown {
			code = FreezeNonceUnknown
		}
		// An anomalous success moved money: never refund it automatically.
		if err := e.store.ReviewAndFreeze(ctx, req.ID, fmt.Sprintf("%s: #%d %s", code, req.ID, out.Reason), ns.name, sender,
			out.Kind == OutcomeFinalAnomalous); err != nil {
			return true, err
		}
		ns.ready, ns.holding, ns.readyReason = false, false, "frozen: "+code
		e.notifier.Alert(ctx, AlertFrozen, ns.name, "Payouts on "+ns.name+" are FROZEN ("+code+"); payout needs review "+line)
		return true, nil
	case OutcomeExpiredUnknown:
		if err := e.store.MarkReview(ctx, req.ID, out.Reason+"; money stays held until a human proves the outcome", att, out.Evidence, false); err != nil {
			return true, err
		}
		e.notifier.Alert(ctx, AlertReview, ns.name, "Payout needs review (blockhash expired, signature unknown) "+line)
		return true, nil
	case OutcomeInsufficient:
		if out.Review {
			if err := e.store.MarkReview(ctx, req.ID, ContradictionReasonPrefix+": "+out.Reason, nil, nil, true); err != nil {
				return true, err
			}
			e.notifier.Alert(ctx, AlertReview, ns.name, "Payout needs review (contradictory chain evidence) "+line)
			return true, nil
		}
		_ = e.store.SetInflightReason(ctx, req.ID, "insufficient chain evidence: "+out.Reason)
		return true, e.maybeStuck(ctx, req, line, "insufficient chain evidence: "+out.Reason)
	default: // not final
		if req.Status != StatusReview {
			_ = e.store.SetInflightReason(ctx, req.ID, out.Reason)
		}
		if att.State == AttemptSigned || out.Rebroadcast {
			if err := e.broadcast(ctx, ns, key, req, att.TxID, att.State == AttemptSigned, out.Rebroadcast); err != nil {
				return true, err
			}
		}
		return true, e.maybeStuck(ctx, req, line, "not final: "+out.Reason)
	}
}

func (e *Engine) maybeStuck(ctx context.Context, req *Request, line, reason string) error {
	if req.Status == StatusReview || req.SignedAt == nil || e.now().Sub(*req.SignedAt) < e.cfg.StuckAfter {
		return nil
	}
	if err := e.store.MarkReview(ctx, req.ID, "stuck: "+reason, nil, nil, false); err != nil {
		return err
	}
	e.notifier.Alert(ctx, AlertStuck, ns0(req), "Payout stuck "+line)
	return nil
}

func ns0(r *Request) string { return r.Network }

// dailyGasBudget = MaxDailyAttempts × MaxTxFee (nil = unbounded).
func (ns *netState) dailyGasBudget() *big.Int {
	if ns.MaxDailyAttempts <= 0 || ns.MaxTxFee == nil {
		return nil
	}
	return new(big.Int).Mul(big.NewInt(int64(ns.MaxDailyAttempts)), ns.MaxTxFee)
}
