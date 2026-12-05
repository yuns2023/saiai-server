package payout

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/big"
	"sync"
	"time"
)

// NetworkSetup is one network of the payer process.
type NetworkSetup struct {
	Chain    Chain
	Signer   Signer   // nil = no usable key in this process: track only, never sign
	Verifier Verifier // required with Signer
	// DisabledReason explains a nil Signer (alerts).
	DisabledReason string
	// MaxTxFee is the hard cap of one transaction's worst-case fee
	// (wei / lamports); MaxDailyAttempts bounds signed attempts per UTC
	// day (the network's daily gas budget = MaxDailyAttempts × MaxTxFee).
	MaxTxFee         *big.Int
	MaxDailyAttempts int
	FeeAsset         string // ETH / SOL
	// Low-funds alert thresholds (token units, native units).
	LowToken  *big.Int
	LowNative *big.Int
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
	Logf              func(format string, args ...any)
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
	if c.Logf == nil {
		c.Logf = func(string, ...any) {}
	}
}

type netState struct {
	NetworkSetup
	name        string
	ready       bool
	readyReason string
	persisted   map[string]bool // attempt tx ids this process persisted
}

// Engine is the payer state machine.
type Engine struct {
	store    *Store
	notifier *Notifier
	cfg      Config
	nets     []*netState
	now      func() time.Time
	started  time.Time

	mu         sync.Mutex
	lastSeenID int64
	seenInit   bool

	// Test hooks (nil in production).
	hookAfterClaim   func()
	hookAfterSign    func()
	hookAfterPersist func() error
}

// NewEngine builds an engine over the given networks.
func NewEngine(store *Store, notifier *Notifier, cfg Config, nets map[string]NetworkSetup) *Engine {
	cfg.defaults()
	if notifier == nil {
		notifier = NewNotifier(nil, cfg.Logf)
	}
	e := &Engine{store: store, notifier: notifier, cfg: cfg, now: time.Now}
	e.started = e.now()
	for _, name := range []string{NetworkArbitrum, NetworkSolana} {
		n, ok := nets[name]
		if !ok || n.Chain == nil {
			continue
		}
		if n.Signer != nil && (n.Verifier == nil || n.Signer.Key().Network != name) {
			n.Signer, n.DisabledReason = nil, "signer or verifier misconfigured"
		}
		e.nets = append(e.nets, &netState{NetworkSetup: n, name: name, persisted: map[string]bool{}})
	}
	return e
}

func (e *Engine) logf(format string, args ...any) { e.cfg.Logf(format, args...) }

// Run steps until ctx is done.
func (e *Engine) Run(ctx context.Context) {
	t := time.NewTicker(e.cfg.PollInterval)
	defer t.Stop()
	for {
		e.safeStep(ctx)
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
	e.notifyNew(ctx)
	for _, ns := range e.nets {
		if err := e.stepNetwork(ctx, ns); err != nil {
			e.logf("payer %s: %v", ns.name, err)
			e.notifier.Alert(ctx, AlertError, ns.name, fmt.Sprintf("payer %s: step error: %v", ns.name, err))
		}
	}
	e.alertStuck(ctx)
}

func (e *Engine) notifyNew(ctx context.Context) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.seenInit {
		id, err := e.store.MaxRequestID(ctx)
		if err != nil {
			return
		}
		e.lastSeenID, e.seenInit = id, true
		return
	}
	list, err := e.store.QueuedSince(ctx, e.lastSeenID)
	if err != nil {
		return
	}
	for _, q := range list {
		e.lastSeenID = q.ID
		e.notifier.Event(ctx, NoticeQueued, q.ID, "New payout request "+RequestLine(q.ID, q.Network, q.Asset, q.AmountCents, q.Address))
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
	ns.ready, ns.readyReason = false, reason
	e.notifier.Alert(ctx, AlertDisabled, ns.name, fmt.Sprintf("Payouts on %s are disabled: %s", ns.name, reason))
}

func (e *Engine) freeze(ctx context.Context, ns *netState, reason string, evmSender string) {
	ns.ready, ns.readyReason = false, "frozen: "+reason
	if err := e.store.Freeze(ctx, ns.name, reason, evmSender); err != nil {
		e.logf("payer %s: freeze failed: %v", ns.name, err)
	}
	e.notifier.Alert(ctx, AlertFrozen, ns.name, fmt.Sprintf("Payouts on %s are FROZEN: %s", ns.name, reason))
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
func (e *Engine) recoverNetwork(ctx context.Context, ns *netState, key PayerKey) error {
	if ic, ok := ns.Chain.(identityChecker); ok {
		if err := ic.CheckIdentity(ctx); err != nil {
			ns.readyReason = "RPC identity check failed"
			return err
		}
	}
	if ns.name == NetworkSolana && e.now().Sub(e.started) < e.cfg.SolanaStartupHold {
		ns.readyReason = "start-up hold (earlier signatures must expire first)"
		return nil
	}
	ok, reason, err := e.checkWallet(ctx, ns, key)
	if err != nil {
		ns.readyReason = "wallet check incomplete"
		return err
	}
	if !ok {
		e.freeze(ctx, ns, reason, evmSenderOf(key))
		return nil
	}
	ns.ready, ns.readyReason = true, ""
	return nil
}

func evmSenderOf(key PayerKey) string {
	if key.Network == NetworkArbitrum {
		return key.Address
	}
	return ""
}

func (e *Engine) checkWallet(ctx context.Context, ns *netState, key PayerKey) (bool, string, error) {
	view, err := e.store.WalletView(ctx, key)
	if err != nil {
		return false, "", err
	}
	for txID := range ns.persisted {
		if !view.KnownTxIDs[txID] {
			return false, "the database no longer has an attempt this payer persisted (" + txID + "); database rollback?", nil
		}
	}
	return ns.Chain.CheckWallet(ctx, key, view)
}

func (e *Engine) stepNetwork(ctx context.Context, ns *netState) error {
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
	if gate.Frozen {
		ns.ready, ns.readyReason = false, "frozen: "+gate.FrozenReason
		e.notifier.Alert(ctx, AlertFrozen, ns.name, fmt.Sprintf("Payouts on %s are FROZEN: %s", ns.name, gate.FrozenReason))
	} else if key != nil && !ns.ready {
		if err := e.recoverNetwork(ctx, ns, *key); err != nil {
			e.logf("payer %s: recovery check: %v", ns.name, err)
		}
		gate, err = e.store.ReadGate(ctx, ns.name)
		if err != nil {
			return err
		}
	}
	paused := !(gate.Enabled && key != nil && ns.ready && !gate.Frozen)
	if _, err := e.store.SyncPause(ctx, ns.name, paused); err != nil {
		return err
	}

	inflight, err := e.store.Inflight(ctx, ns.name)
	if err != nil {
		return err
	}
	if inflight != nil {
		return e.handleInflight(ctx, ns, key, inflight)
	}
	if paused || key == nil {
		return nil
	}
	return e.claimAndSign(ctx, ns, *key)
}

// ------------------------------------------------------------ claim --

func (e *Engine) lowFunds(ctx context.Context, ns *netState, pre *Preflight) {
	if pre == nil {
		return
	}
	if (ns.LowToken != nil && pre.TokenBalance != nil && pre.TokenBalance.Cmp(ns.LowToken) < 0) ||
		(ns.LowNative != nil && pre.NativeBalance != nil && pre.NativeBalance.Cmp(ns.LowNative) < 0) {
		tok, nat := "?", "?"
		if pre.TokenBalance != nil {
			tok = pre.TokenBalance.String()
		}
		if pre.NativeBalance != nil {
			nat = pre.NativeBalance.String()
		}
		e.notifier.Alert(ctx, AlertLowFunds, ns.name, fmt.Sprintf("Payout hot wallet on %s is low: token units %s, %s units %s (top up manually)",
			ns.name, tok, ns.FeeAsset, nat))
	}
}

func (e *Engine) claimAndSign(ctx context.Context, ns *netState, key PayerKey) error {
	ok, reason, err := e.checkWallet(ctx, ns, key)
	if err != nil {
		return err
	}
	if !ok {
		e.freeze(ctx, ns, reason, evmSenderOf(key))
		return nil
	}
	cands, err := e.store.QueuedCandidates(ctx, ns.name, 20)
	if err != nil {
		return err
	}
	for _, c := range cands {
		pre, err := ns.Chain.Preflight(ctx, c, key)
		e.lowFunds(ctx, ns, pre)
		if nr, isNR := AsNotReady(err); isNR {
			_ = e.store.SetQueuedReason(ctx, c.ID, nr.Reason)
			if nr.Global {
				return nil
			}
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
				e.freeze(ctx, ns, nm.Error()+"; a transaction the ledger does not know consumed a nonce", key.Address)
				return nil
			}
			return err
		case errors.Is(err, ErrDailyCap):
			_ = e.store.SetQueuedReason(ctx, c.ID, "the site-wide daily payout cap (UTC day) is reached; waits for the next UTC day")
			return nil
		case errors.Is(err, ErrBusy), errors.Is(err, ErrGateClosed):
			return nil
		default:
			if nr, isNR := AsNotReady(err); isNR {
				_ = e.store.SetQueuedReason(ctx, c.ID, nr.Reason)
				if nr.Global {
					return nil
				}
				continue
			}
			return err
		}
		if e.hookAfterClaim != nil {
			e.hookAfterClaim()
		}
		return e.signAndPersist(ctx, ns, key, req, intent)
	}
	return nil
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
	raw, err := ns.Signer.Sign(plan)
	if err != nil {
		e.voidClaim(ctx, req, "signing failed; will retry")
		return fmt.Errorf("sign #%d: %w", req.ID, err)
	}
	defer wipe(raw)
	if e.hookAfterSign != nil {
		e.hookAfterSign()
	}
	v, err := ns.Verifier.Verify(raw, plan)
	if err == nil && (v.MaxFeeNative == nil || ns.MaxTxFee == nil || v.MaxFeeNative.Cmp(ns.MaxTxFee) > 0) {
		err = errors.New("worst-case fee is above the per-transaction cap")
	}
	if err != nil {
		e.voidClaim(ctx, req, "the signed transaction failed independent verification; discarded")
		e.notifier.Alert(ctx, AlertError, ns.name+"/verify", fmt.Sprintf("payer %s: signed transaction for #%d failed independent verification and was discarded", ns.name, req.ID))
		return fmt.Errorf("verify #%d: %w", req.ID, err)
	}
	att, err := e.store.PersistSigned(ctx, PersistInput{Request: *req, Intent: *intent, Key: key, TxID: v.TxID, SignedTx: raw,
		Blockhash: plan.Blockhash, LastValidBlockHeight: plan.LastValidBlockHeight, ContextSlot: plan.ContextSlot,
		MaxDailyAttempts: ns.MaxDailyAttempts})
	if err == nil && e.hookAfterPersist != nil {
		err = e.hookAfterPersist()
	}
	if err != nil {
		// Commit outcome unknown → ask the database.
		existing, lerr := e.store.AttemptByTxID(ctx, ns.name, v.TxID)
		if lerr != nil {
			return fmt.Errorf("persist #%d: %v (lookup: %v)", req.ID, err, lerr)
		}
		if existing == nil || !bytes.Equal(existing.SignedTx, raw) {
			reason := "the claim changed before the signature was stored; discarded"
			switch {
			case errors.Is(err, ErrGateClosed):
				reason = "payouts were paused before the signature was stored; discarded"
			case errors.Is(err, ErrGasBudget):
				reason = "the network's daily gas budget is used up; discarded"
			}
			e.voidClaim(ctx, req, reason)
			if errors.Is(err, ErrGateClosed) || errors.Is(err, ErrBusy) || errors.Is(err, ErrGasBudget) {
				return nil
			}
			return fmt.Errorf("persist #%d: %w", req.ID, err)
		}
		att = existing
	}
	ns.persisted[att.TxID] = true
	cur, err := e.store.Request(ctx, req.ID)
	if err != nil {
		return err
	}
	return e.broadcast(ctx, ns, &key, cur, att.TxID, true)
}

func wipe(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

func (e *Engine) buildPlan(ctx context.Context, ns *netState, key PayerKey, req *Request, intent *Intent, pre *Preflight) (TxPlan, error) {
	if req.AmountUnits <= 0 || req.PayerAddress != key.Address || intent.Sender != key.Address {
		return TxPlan{}, errors.New("payout: plan precondition failed")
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
func (e *Engine) broadcast(ctx context.Context, ns *netState, key *PayerKey, req *Request, txID string, first bool) error {
	if key == nil || ns.Verifier == nil || req.PayerAddress != key.Address || req.KeyVersion != key.KeyVersion {
		return nil
	}
	gate, err := e.store.ReadGate(ctx, ns.name)
	if err != nil {
		return err
	}
	if !gate.Open(*key) {
		return nil
	}
	att, err := e.store.AttemptByTxID(ctx, ns.name, txID)
	if err != nil {
		return err
	}
	if att == nil || att.Final() {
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
	if err != nil || v.TxID != att.TxID {
		e.freeze(ctx, ns, fmt.Sprintf("stored signed transaction of #%d does not verify against its request; not broadcast", req.ID), "")
		return fmt.Errorf("stored attempt of #%d failed verification", req.ID)
	}
	if err := e.store.MarkBroadcasting(ctx, req.ID, att.ID); err != nil {
		if errors.Is(err, ErrBusy) {
			return nil
		}
		return err
	}
	raw := att.SignedTx
	sendErr := e.store.WithBroadcastGate(ctx, *key, func() error { return ns.Chain.Broadcast(ctx, raw) })
	if sendErr != nil && !errors.Is(sendErr, ErrGateClosed) {
		// Never "not sent": the outcome check decides.
		e.logf("payer %s: broadcast of %s for #%d returned an error (outcome decided on chain): %v", ns.name, att.TxID, req.ID, sendErr)
	}
	return nil
}

// ---------------------------------------------------------- in flight --

func (e *Engine) handleInflight(ctx context.Context, ns *netState, key *PayerKey, req *Request) error {
	if req.Status == StatusReserved {
		// No attempt can exist (signed is set in the persist transaction).
		// A stale claim is voided; a fresh one may be another payer mid-sign.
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
		e.freeze(ctx, ns, fmt.Sprintf("in-flight request #%d has no live intent", req.ID), "")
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
		out, err := ns.Chain.Outcome(ctx, *req, *intent, att)
		if err != nil {
			return fmt.Errorf("outcome of #%d: %w", req.ID, err)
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
		delete(ns.persisted, att.TxID)
		e.notifier.Event(ctx, NoticePaid, req.ID, "Payout paid "+line)
		return true, nil
	case OutcomeFinalFailed:
		refunded, err := e.store.SettleFailed(ctx, req.OwnerUserID, req.ID, att.ID, out)
		if err != nil {
			return true, err
		}
		if refunded {
			delete(ns.persisted, att.TxID)
			e.notifier.Event(ctx, NoticeRefunded, req.ID, "Payout transaction failed on chain; refunded to the owner "+line)
		}
		return true, nil
	case OutcomeFinalAnomalous:
		if err := e.store.MarkReview(ctx, req.ID, out.Reason, nil, nil); err != nil {
			return true, err
		}
		e.freeze(ctx, ns, fmt.Sprintf("#%d: %s", req.ID, out.Reason), "")
		e.notifier.Alert(ctx, AlertReview, fmt.Sprint(req.ID), "Payout needs review "+line+": "+out.Reason)
		return true, nil
	case OutcomeNonceConsumedUnknown:
		if err := e.store.MarkReview(ctx, req.ID, out.Reason, nil, nil); err != nil {
			return true, err
		}
		e.freeze(ctx, ns, fmt.Sprintf("#%d: %s", req.ID, out.Reason), intent.Sender)
		e.notifier.Alert(ctx, AlertReview, fmt.Sprint(req.ID), "Payout needs review "+line+": "+out.Reason)
		return true, nil
	case OutcomeExpiredUnknown:
		if err := e.store.MarkReview(ctx, req.ID, out.Reason+"; money stays held until a human proves the outcome", att, out.Evidence); err != nil {
			return true, err
		}
		e.notifier.Alert(ctx, AlertReview, fmt.Sprint(req.ID), "Payout needs review "+line+": "+out.Reason)
		return true, nil
	case OutcomeInsufficient:
		_ = e.store.SetInflightReason(ctx, req.ID, "insufficient chain evidence: "+out.Reason)
		return true, e.maybeStuck(ctx, req, line, "insufficient chain evidence: "+out.Reason)
	default: // not final
		if req.Status != StatusReview {
			_ = e.store.SetInflightReason(ctx, req.ID, out.Reason)
		}
		if att.State == AttemptSigned || out.Rebroadcast {
			if err := e.broadcast(ctx, ns, key, req, att.TxID, att.State == AttemptSigned); err != nil {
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
	if err := e.store.MarkReview(ctx, req.ID, "stuck: "+reason, nil, nil); err != nil {
		return err
	}
	e.notifier.Alert(ctx, AlertReview, fmt.Sprint(req.ID), "Payout stuck "+line+": "+reason)
	return nil
}
