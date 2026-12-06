package payout

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"sort"
	"strconv"
	"sync"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/chain"
)

// Solana constants and hard caps. Max fee of one payout transaction =
// 5000 lamports (one signature) + ceil(CU limit × CU price / 1e6)
// ≤ 5000 + 60,000 × 200,000 / 1e6 = 17,000 lamports.
const (
	SolanaMainnetGenesis     = "5eykt4UsFv8P8NJdTREpY1vzqKqZKvdpKuc147dw2N9d"
	SolanaComputeUnitLimit   = uint32(60_000)
	SolanaMinCUPrice         = uint64(1_000)
	SolanaMaxCUPrice         = uint64(200_000)
	SolanaLamportsPerSig     = uint64(5_000)
	SolanaFeePayerReserve    = uint64(1_000_000) // keep the hot wallet rent-exempt with margin
	solanaMaxSignaturePages  = 20
	solanaSignaturePageLimit = 1000
	solanaMaxTxVersion       = 0
	solanaFinalized          = "finalized"
	solanaConfirmed          = "confirmed"
)

// SolanaMaxTxFeeLamports is the worst-case fee of one payout transaction.
func SolanaMaxTxFeeLamports(cuLimit uint32, cuPrice uint64) *big.Int {
	prio := new(big.Int).Mul(new(big.Int).SetUint64(uint64(cuLimit)), new(big.Int).SetUint64(cuPrice))
	prio.Add(prio, big.NewInt(999_999))
	prio.Quo(prio, big.NewInt(1_000_000))
	return prio.Add(prio, new(big.Int).SetUint64(SolanaLamportsPerSig))
}

// SolanaChain reads Solana mainnet over JSON-RPC and broadcasts.
type SolanaChain struct {
	rpc *chain.RPC

	mu sync.Mutex
	// Wallet-history cursor of CheckWallet: newest signature already
	// checked, and signatures known to be incoming (not signed by the wallet).
	checkedUntil map[string]string
	incoming     map[string]bool
	// Last walk per wallet (reconcile output): signatures seen, oldest,
	// and the slot range covered.
	walkCount  map[string]int
	walkOldest map[string]string
	walkSlots  map[string][2]uint64
	// observed: ledger-known signatures seen on chain, per wallet.
	observed map[string]map[string]bool
}

// LastWalk reports the signatures seen by the last CheckWallet of addr,
// the oldest one and the slot range [min, max] of the walk.
func (c *SolanaChain) LastWalk(addr string) (int, string, uint64, uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	r := c.walkSlots[addr]
	return c.walkCount[addr], c.walkOldest[addr], r[0], r[1]
}

// NewSolanaChain builds the client (no network request).
func NewSolanaChain(opts chain.RPCOptions) (*SolanaChain, error) {
	r, err := chain.NewRPC(opts)
	if err != nil {
		return nil, err
	}
	return &SolanaChain{rpc: r, checkedUntil: map[string]string{}, incoming: map[string]bool{},
		walkCount: map[string]int{}, walkOldest: map[string]string{}, walkSlots: map[string][2]uint64{},
		observed: map[string]map[string]bool{}}, nil
}

// Network implements Chain.
func (c *SolanaChain) Network() string { return NetworkSolana }

// CheckGenesis verifies the RPC serves Solana mainnet.
func (c *SolanaChain) CheckGenesis(ctx context.Context) error {
	raw, err := c.rpc.Call(ctx, "getGenesisHash", []any{})
	if err != nil {
		return err
	}
	var h string
	if err := json.Unmarshal(raw, &h); err != nil || h != SolanaMainnetGenesis {
		return errors.New("payout: Solana RPC is not mainnet (genesis hash differs)")
	}
	return nil
}

func (c *SolanaChain) account(ctx context.Context, addr, commitment string) (*chain.SolanaAccount, error) {
	raw, err := c.rpc.Call(ctx, "getAccountInfo", []any{addr, map[string]any{"encoding": "base64", "commitment": commitment}})
	if err != nil {
		return nil, err
	}
	var info struct {
		Context *struct {
			Slot *uint64 `json:"slot"`
		} `json:"context"`
		Value json.RawMessage `json:"value"`
	}
	if err := json.Unmarshal(raw, &info); err != nil || info.Context == nil || info.Context.Slot == nil || len(info.Value) == 0 {
		return nil, errors.New("payout: getAccountInfo: malformed response")
	}
	if chain.IsJSONNull(info.Value) {
		return nil, nil
	}
	var v struct {
		Data       []string `json:"data"`
		Executable *bool    `json:"executable"`
		Lamports   *uint64  `json:"lamports"`
		Owner      string   `json:"owner"`
	}
	if err := json.Unmarshal(info.Value, &v); err != nil || v.Executable == nil || v.Lamports == nil || len(v.Data) != 2 || v.Data[1] != "base64" {
		return nil, errors.New("payout: getAccountInfo: malformed account")
	}
	data, err := base64.StdEncoding.DecodeString(v.Data[0])
	if err != nil {
		return nil, errors.New("payout: getAccountInfo: invalid base64")
	}
	return &chain.SolanaAccount{Owner: v.Owner, Executable: *v.Executable, Lamports: *v.Lamports, Data: data, ContextSlot: *info.Context.Slot}, nil
}

// tokenAccount reads and checks a classic SPL token account: owned by the
// Token Program, mint and owner as expected, initialized and not frozen.
// Returns (nil, reason) when it is missing or unusable.
func (c *SolanaChain) tokenAccount(ctx context.Context, addr, mint, owner, commitment string) (*chain.SolanaTokenAccount, string, error) {
	acct, err := c.account(ctx, addr, commitment)
	if err != nil {
		return nil, "", err
	}
	if acct == nil {
		return nil, "token account does not exist", nil
	}
	if acct.Owner != chain.SolanaTokenProgram || acct.Executable {
		return nil, "account is not a classic SPL token account", nil
	}
	ta, err := chain.ParseSolanaTokenAccount(acct.Data)
	if err != nil {
		return nil, "account is not a classic SPL token account", nil
	}
	switch {
	case ta.Mint != mint:
		return nil, "token account has another mint", nil
	case ta.Owner != owner:
		return nil, "token account has another owner", nil
	case ta.State == chain.SolanaTokenAccountFrozen:
		return nil, "token account is frozen", nil
	case ta.State != chain.SolanaTokenAccountInitialized:
		return nil, "token account is not initialized", nil
	}
	return ta, "", nil
}

func (c *SolanaChain) lamports(ctx context.Context, addr string) (uint64, error) {
	raw, err := c.rpc.Call(ctx, "getBalance", []any{addr, map[string]any{"commitment": solanaConfirmed}})
	if err != nil {
		return 0, err
	}
	var r struct {
		Value *uint64 `json:"value"`
	}
	if err := json.Unmarshal(raw, &r); err != nil || r.Value == nil {
		return 0, errors.New("payout: getBalance: malformed response")
	}
	return *r.Value, nil
}

func (c *SolanaChain) cuPrice(ctx context.Context, accounts []string) (uint64, error) {
	raw, err := c.rpc.Call(ctx, "getRecentPrioritizationFees", []any{accounts})
	if err != nil {
		return 0, err
	}
	var fees []struct {
		Slot uint64  `json:"slot"`
		Fee  *uint64 `json:"prioritizationFee"`
	}
	if err := json.Unmarshal(raw, &fees); err != nil {
		return 0, errors.New("payout: getRecentPrioritizationFees: malformed response")
	}
	vals := make([]uint64, 0, len(fees))
	for _, f := range fees {
		if f.Fee != nil {
			vals = append(vals, *f.Fee)
		}
	}
	price := SolanaMinCUPrice
	if len(vals) > 0 {
		sort.Slice(vals, func(i, j int) bool { return vals[i] < vals[j] })
		p := vals[(len(vals)*3)/4]
		if p > price {
			price = p
		}
	}
	if price > SolanaMaxCUPrice {
		price = SolanaMaxCUPrice
	}
	return price, nil
}

// Preflight implements Chain: the destination token account is the
// canonical ATA (owner, mint, classic Token Program), initialized and not
// frozen; the hot wallet's ATA holds the amount; the wallet holds the
// worst-case fee plus its reserve.
func (c *SolanaChain) Preflight(ctx context.Context, req Request, key PayerKey) (*Preflight, error) {
	if req.AmountUnits <= 0 {
		return nil, errors.New("payout: non-positive amount")
	}
	asset, ok := assetOf(req.Network, req.Asset)
	if !ok || asset.Contract != req.AssetContract {
		return nil, errors.New("payout: request asset is not whitelisted")
	}
	destATA, err := chain.SolanaATA(req.Address, asset.Contract, asset.TokenProgram)
	if err != nil {
		return nil, &NotReady{Reason: "destination is not a valid Solana wallet address"}
	}
	if destATA != req.TokenAccount {
		return nil, &NotReady{Reason: "destination token account is not the canonical ATA of the address"}
	}
	hotATA, err := chain.SolanaATA(key.Address, asset.Contract, asset.TokenProgram)
	if err != nil {
		return nil, err
	}
	if destATA == hotATA || req.Address == key.Address {
		return nil, &NotReady{Reason: "destination is the payout hot wallet"}
	}
	if _, reason, err := c.tokenAccount(ctx, destATA, asset.Contract, req.Address, solanaConfirmed); err != nil {
		return nil, err
	} else if reason != "" {
		return nil, &NotReady{Reason: "destination " + reason + " (the platform never creates token accounts)"}
	}
	hot, reason, err := c.tokenAccount(ctx, hotATA, asset.Contract, key.Address, solanaConfirmed)
	if err != nil {
		return nil, err
	}
	pre := &Preflight{SourceTokenAcct: hotATA}
	if reason != "" {
		return pre, &NotReady{Reason: "hot wallet " + reason, Global: true}
	}
	pre.TokenBalance = new(big.Int).SetUint64(hot.Amount)
	if hot.Amount < uint64(req.AmountUnits) {
		return pre, &NotReady{Reason: fmt.Sprintf("hot wallet %s balance is below the payout amount; waiting for a manual top-up", req.Asset)}
	}
	lam, err := c.lamports(ctx, key.Address)
	if err != nil {
		return nil, err
	}
	pre.NativeBalance = new(big.Int).SetUint64(lam)
	price, err := c.cuPrice(ctx, []string{key.Address, hotATA, destATA})
	if err != nil {
		return nil, err
	}
	worst := SolanaMaxTxFeeLamports(SolanaComputeUnitLimit, price)
	if new(big.Int).SetUint64(lam).Cmp(new(big.Int).Add(worst, new(big.Int).SetUint64(SolanaFeePayerReserve))) < 0 {
		return pre, &NotReady{Reason: "hot wallet SOL is below the fee plus reserve; waiting for a manual top-up", Global: true}
	}
	pre.ComputeUnitLimit, pre.ComputeUnitPrice = SolanaComputeUnitLimit, price
	return pre, nil
}

// Balances implements BalanceReader: the hot wallet's canonical token
// account of the asset and its SOL, both at confirmed commitment.
func (c *SolanaChain) Balances(ctx context.Context, key PayerKey, symbol string) (WalletBalances, error) {
	asset, ok := assetOf(NetworkSolana, symbol)
	if !ok {
		return WalletBalances{}, errors.New("payout: balance asset is not whitelisted")
	}
	hotATA, err := chain.SolanaATA(key.Address, asset.Contract, asset.TokenProgram)
	if err != nil {
		return WalletBalances{}, err
	}
	var b WalletBalances
	ta, reason, err := c.tokenAccount(ctx, hotATA, asset.Contract, key.Address, solanaConfirmed)
	if err != nil {
		return WalletBalances{}, err
	}
	if reason != "" {
		b.TokenNote = reason
	} else {
		b.Token = new(big.Int).SetUint64(ta.Amount)
	}
	lam, err := c.lamports(ctx, key.Address)
	if err != nil {
		return WalletBalances{}, err
	}
	b.Native = new(big.Int).SetUint64(lam)
	return b, nil
}

func assetOf(network, symbol string) (chain.Asset, bool) {
	for _, a := range chain.MainnetAssets() {
		if string(a.Network) == network && a.Symbol == symbol {
			return a, true
		}
	}
	return chain.Asset{}, false
}

// PrepareSolana implements Chain: a finalized recent blockhash with its
// lastValidBlockHeight and the context slot.
func (c *SolanaChain) PrepareSolana(ctx context.Context) (string, uint64, uint64, error) {
	raw, err := c.rpc.Call(ctx, "getLatestBlockhash", []any{map[string]any{"commitment": solanaFinalized}})
	if err != nil {
		return "", 0, 0, err
	}
	var r struct {
		Context *struct {
			Slot *uint64 `json:"slot"`
		} `json:"context"`
		Value *struct {
			Blockhash            string  `json:"blockhash"`
			LastValidBlockHeight *uint64 `json:"lastValidBlockHeight"`
		} `json:"value"`
	}
	if err := json.Unmarshal(raw, &r); err != nil || r.Context == nil || r.Context.Slot == nil || r.Value == nil || r.Value.LastValidBlockHeight == nil {
		return "", 0, 0, errors.New("payout: getLatestBlockhash: malformed response")
	}
	if _, err := chain.DecodeSolanaPubkey(r.Value.Blockhash); err != nil {
		return "", 0, 0, errors.New("payout: getLatestBlockhash: invalid blockhash")
	}
	if *r.Value.LastValidBlockHeight > math.MaxInt64 || *r.Context.Slot > math.MaxInt64 || *r.Value.LastValidBlockHeight == 0 {
		return "", 0, 0, errors.New("payout: getLatestBlockhash: height out of range")
	}
	return r.Value.Blockhash, *r.Value.LastValidBlockHeight, *r.Context.Slot, nil
}

// Simulate implements Chain: simulateTransaction of the UNSIGNED bytes
// (zero signature, sigVerify off) — it can never land.
func (c *SolanaChain) Simulate(ctx context.Context, _ TxPlan, unsigned []byte) error {
	raw, err := c.rpc.Call(ctx, "simulateTransaction", []any{base64.StdEncoding.EncodeToString(unsigned), map[string]any{
		"encoding": "base64", "sigVerify": false, "replaceRecentBlockhash": false, "commitment": solanaConfirmed,
	}})
	if err != nil {
		return err
	}
	var r struct {
		Value map[string]json.RawMessage `json:"value"`
	}
	if err := json.Unmarshal(raw, &r); err != nil || r.Value == nil {
		return errors.New("payout: simulateTransaction: malformed response")
	}
	simErr, present := r.Value["err"]
	if !present {
		return errors.New("payout: simulateTransaction: no err field")
	}
	if string(simErr) != "null" {
		return &NotReady{Reason: "the token transfer fails in simulation"}
	}
	return nil
}

// Broadcast implements Chain (sendTransaction, preflight on).
func (c *SolanaChain) Broadcast(ctx context.Context, raw []byte) error {
	_, err := c.rpc.Call(ctx, "sendTransaction", []any{base64.StdEncoding.EncodeToString(raw), map[string]any{
		"encoding": "base64", "skipPreflight": false, "preflightCommitment": solanaConfirmed,
	}})
	return err
}

type solStatus struct {
	Slot               uint64          `json:"slot"`
	Err                json.RawMessage `json:"err"`
	ConfirmationStatus *string         `json:"confirmationStatus"`
}

func (c *SolanaChain) signatureStatus(ctx context.Context, sig string) (*solStatus, error) {
	raw, err := c.rpc.Call(ctx, "getSignatureStatuses", []any{[]string{sig}, map[string]any{"searchTransactionHistory": true}})
	if err != nil {
		return nil, err
	}
	var r struct {
		Value []json.RawMessage `json:"value"`
	}
	if err := json.Unmarshal(raw, &r); err != nil || len(r.Value) != 1 {
		return nil, errors.New("payout: getSignatureStatuses: malformed response")
	}
	if chain.IsJSONNull(r.Value[0]) {
		return nil, nil
	}
	var st solStatus
	if err := json.Unmarshal(r.Value[0], &st); err != nil {
		return nil, errors.New("payout: getSignatureStatuses: malformed status")
	}
	// "slot" and "err" must be present (err: null on success).
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(r.Value[0], &keys); err != nil {
		return nil, errors.New("payout: getSignatureStatuses: malformed status")
	}
	if _, ok := keys["slot"]; !ok || st.Slot == 0 {
		return nil, errors.New("payout: getSignatureStatuses: status without slot")
	}
	if e, ok := keys["err"]; !ok || len(e) == 0 {
		return nil, errors.New("payout: getSignatureStatuses: status without err")
	}
	st.Err = keys["err"]
	return &st, nil
}

func (c *SolanaChain) finalizedBlockHeight(ctx context.Context) (uint64, error) {
	raw, err := c.rpc.Call(ctx, "getBlockHeight", []any{map[string]any{"commitment": solanaFinalized}})
	if err != nil {
		return 0, err
	}
	var h *uint64
	if err := json.Unmarshal(raw, &h); err != nil || h == nil {
		return 0, errors.New("payout: getBlockHeight: malformed response")
	}
	return *h, nil
}

// FinalizedBlockHeight is the finalized block height (start-up hold).
func (c *SolanaChain) FinalizedBlockHeight(ctx context.Context) (uint64, error) {
	return c.finalizedBlockHeight(ctx)
}

type solTokenBalance struct {
	AccountIndex  int    `json:"accountIndex"`
	Mint          string `json:"mint"`
	Owner         string `json:"owner"`
	ProgramID     string `json:"programId"`
	UITokenAmount struct {
		Amount string `json:"amount"`
	} `json:"uiTokenAmount"`
}

type solTx struct {
	Slot *uint64 `json:"slot"`
	// Malformed: the RPC returned the transaction but a required field is
	// missing (slot, meta, meta.err, fee, token balance lists, signature).
	// Such evidence is never settled on (review); it is not a retryable
	// RPC failure.
	Malformed string `json:"-"`
	Meta      *struct {
		Err               json.RawMessage   `json:"err"`
		Fee               *uint64           `json:"fee"`
		PreTokenBalances  []solTokenBalance `json:"preTokenBalances"`
		PostTokenBalances []solTokenBalance `json:"postTokenBalances"`
	} `json:"meta"`
	Transaction struct {
		Signatures []string `json:"signatures"`
		Message    struct {
			AccountKeys []struct {
				Pubkey string `json:"pubkey"`
				Signer bool   `json:"signer"`
			} `json:"accountKeys"`
		} `json:"message"`
	} `json:"transaction"`
}

func (c *SolanaChain) transaction(ctx context.Context, sig string) (*solTx, error) {
	raw, err := c.rpc.Call(ctx, "getTransaction", []any{sig, map[string]any{
		"commitment": solanaFinalized, "encoding": "jsonParsed", "maxSupportedTransactionVersion": solanaMaxTxVersion,
	}})
	if err != nil {
		return nil, err
	}
	if chain.IsJSONNull(raw) {
		return nil, nil
	}
	var tx solTx
	if err := json.Unmarshal(raw, &tx); err != nil {
		return nil, errors.New("payout: getTransaction: malformed response")
	}
	var shape struct {
		Meta map[string]json.RawMessage `json:"meta"`
	}
	if err := json.Unmarshal(raw, &shape); err != nil {
		return nil, errors.New("payout: getTransaction: malformed response")
	}
	switch {
	case tx.Slot == nil || *tx.Slot == 0:
		tx.Malformed = "transaction without a slot"
	case tx.Meta == nil:
		tx.Malformed = "transaction without meta"
	case len(tx.Transaction.Signatures) == 0:
		tx.Malformed = "transaction without signatures"
	case tx.Meta.Fee == nil:
		tx.Malformed = "transaction without a fee"
	}
	if tx.Malformed == "" {
		if e, ok := shape.Meta["err"]; !ok || len(e) == 0 {
			tx.Malformed = "meta without err"
		} else {
			tx.Meta.Err = e
		}
		for _, k := range []string{"preTokenBalances", "postTokenBalances"} {
			if v, ok := shape.Meta[k]; !ok || chain.IsJSONNull(v) {
				tx.Malformed = "meta without token balance lists"
			}
		}
	}
	return &tx, nil
}

// Outcome implements Chain for Solana. Final = confirmationStatus
// "finalized" and getTransaction(finalized). Expired = finalized block
// height > lastValidBlockHeight while the signature is still unknown
// (checked again after reading the height) — history unknown, never proof.
func (c *SolanaChain) Outcome(ctx context.Context, req Request, intent Intent, att Attempt) (Outcome, error) {
	st, err := c.signatureStatus(ctx, att.TxID)
	if err != nil {
		return Outcome{}, err
	}
	ev := map[string]any{"tx_id": att.TxID, "last_valid_block_height": att.SolanaLastValidBlock, "blockhash": att.SolanaBlockhash}
	if st == nil {
		h, err := c.finalizedBlockHeight(ctx)
		if err != nil {
			return Outcome{}, err
		}
		ev["finalized_block_height"] = h
		if h <= att.SolanaLastValidBlock {
			return Outcome{Kind: OutcomeNotFinal, Evidence: ev, Reason: "not landed yet", Rebroadcast: true}, nil
		}
		st2, err := c.signatureStatus(ctx, att.TxID)
		if err != nil {
			return Outcome{}, err
		}
		if st2 == nil {
			// Last look in the finalized ledger before calling it unknown.
			late, err := c.transaction(ctx, att.TxID)
			if err != nil {
				return Outcome{}, err
			}
			if late == nil {
				ev["signature_status"] = nil
				ev["transaction"] = nil
				return Outcome{Kind: OutcomeExpiredUnknown, Evidence: ev,
					Reason: "blockhash expired and the signature is unknown to the RPC; not proof of non-payment"}, nil
			}
			ev["found_by"] = "getTransaction"
			return c.lateOutcome(ctx, req, intent, att, late, ev)
		}
		st = st2
	}
	ev["slot"] = st.Slot
	if st.ConfirmationStatus == nil || *st.ConfirmationStatus != solanaFinalized {
		return Outcome{Kind: OutcomeNotFinal, Evidence: ev, Reason: "landed; waiting for finality"}, nil
	}
	tx, err := c.transaction(ctx, att.TxID)
	if err != nil {
		return Outcome{}, err
	}
	if tx == nil {
		return Outcome{Kind: OutcomeInsufficient, Evidence: ev, Reason: "finalized status but the transaction is not available"}, nil
	}
	if tx.Malformed != "" {
		return Outcome{Kind: OutcomeInsufficient, Review: true, Evidence: ev, Reason: "finalized transaction is incomplete: " + tx.Malformed}, nil
	}
	if tx.Transaction.Signatures[0] != att.TxID {
		return Outcome{Kind: OutcomeInsufficient, Review: true, Evidence: ev, Reason: "the RPC returned another transaction"}, nil
	}
	fee := new(big.Int).SetUint64(*tx.Meta.Fee)
	ev["fee_lamports"] = fee.String()
	ev["slot"] = *tx.Slot
	// Errors must be real Solana errors (null, a name or an object), and
	// the status and the transaction must tell the same story.
	if !validSolanaErr(st.Err) || !validSolanaErr(tx.Meta.Err) {
		return Outcome{Kind: OutcomeInsufficient, Review: true, Evidence: ev, Reason: "error field is not a Solana error value"}, nil
	}
	if st.Slot != *tx.Slot || !sameJSON(st.Err, tx.Meta.Err) {
		return Outcome{Kind: OutcomeInsufficient, Review: true, Evidence: ev, Reason: "signature status and transaction disagree (slot or error)"}, nil
	}
	if !chain.IsJSONNull(tx.Meta.Err) {
		ev["err"] = json.RawMessage(tx.Meta.Err)
		// A failed transaction moves no tokens; any token balance change
		// contradicts the failure (never refund on such evidence).
		if reason := solanaNoTokenChange(tx); reason != "" {
			ev["anomaly"] = reason
			return Outcome{Kind: OutcomeInsufficient, Review: true, Evidence: ev, Fee: fee,
				Reason: "failed transaction with token balance changes (contradictory evidence)"}, nil
		}
		return Outcome{Kind: OutcomeFinalFailed, Evidence: ev, Fee: fee, Reason: "transaction failed (final)"}, nil
	}
	asset, ok := assetOf(req.Network, req.Asset)
	if !ok {
		return Outcome{}, errors.New("payout: request asset is not whitelisted")
	}
	hotATA, err := chain.SolanaATA(intent.Sender, asset.Contract, asset.TokenProgram)
	if err != nil {
		return Outcome{}, err
	}
	if reason := solanaExactTransfer(tx, asset, intent.Sender, hotATA, req); reason != "" {
		ev["anomaly"] = reason
		return Outcome{Kind: OutcomeFinalAnomalous, Evidence: ev, Fee: fee, Reason: "final success with unexpected effects: " + reason}, nil
	}
	ev["transfer"] = map[string]any{"mint": asset.Contract, "from": hotATA, "to": req.TokenAccount, "units": fmt.Sprint(req.AmountUnits)}
	return Outcome{Kind: OutcomeFinalExact, Evidence: ev, Fee: fee}, nil
}

// solanaExactTransfer: the only token balance changes are the hot
// wallet's ATA −amount and the destination ATA +amount, both of the
// asset's mint and the expected owners. "" when exact.
func solanaExactTransfer(tx *solTx, asset chain.Asset, sender, hotATA string, req Request) string {
	keys := tx.Transaction.Message.AccountKeys
	seenKey := map[string]bool{}
	for _, k := range keys {
		if seenKey[k.Pubkey] {
			return "duplicate account key"
		}
		seenKey[k.Pubkey] = true
	}
	type bal struct {
		mint, owner, program string
		amount               *big.Int
	}
	read := func(list []solTokenBalance) (map[int]bal, string) {
		out := map[int]bal{}
		for _, b := range list {
			if b.AccountIndex < 0 || b.AccountIndex >= len(keys) {
				return nil, "token balance index out of range"
			}
			if _, dup := out[b.AccountIndex]; dup {
				return nil, "duplicate token balance entry"
			}
			v, ok := new(big.Int).SetString(b.UITokenAmount.Amount, 10)
			if !ok || v.Sign() < 0 {
				return nil, "malformed token amount"
			}
			out[b.AccountIndex] = bal{b.Mint, b.Owner, b.ProgramID, v}
		}
		return out, ""
	}
	pre, reason := read(tx.Meta.PreTokenBalances)
	if reason != "" {
		return reason
	}
	post, reason := read(tx.Meta.PostTokenBalances)
	if reason != "" {
		return reason
	}
	idx := map[int]bool{}
	for i := range pre {
		idx[i] = true
	}
	for i := range post {
		idx[i] = true
	}
	want := map[string]*big.Int{
		hotATA:           new(big.Int).Neg(new(big.Int).SetUint64(uint64(req.AmountUnits))),
		req.TokenAccount: new(big.Int).SetUint64(uint64(req.AmountUnits)),
	}
	wantOwner := map[string]string{hotATA: sender, req.TokenAccount: req.Address}
	seen := map[string]bool{}
	for i := range idx {
		p, okP := pre[i]
		q, okQ := post[i]
		if !okP || !okQ {
			return "a token account was created or closed"
		}
		if p.mint != q.mint || p.owner != q.owner || p.program != q.program {
			return "token account identity changed"
		}
		delta := new(big.Int).Sub(q.amount, p.amount)
		key := keys[i].Pubkey
		w, expected := want[key]
		if !expected {
			if delta.Sign() != 0 {
				return "another token account changed balance"
			}
			continue
		}
		if p.mint != asset.Contract || (p.program != "" && p.program != asset.TokenProgram) || p.owner != wantOwner[key] {
			return "token account mint, program or owner differs"
		}
		if delta.Cmp(w) != 0 {
			return "token amount differs"
		}
		seen[key] = true
	}
	if !seen[hotATA] || !seen[req.TokenAccount] {
		return "expected token balance entries are missing"
	}
	return ""
}

// CheckWallet implements Chain: every finalized signature of the hot
// wallet that the wallet signed is a persisted attempt. The first call
// walks the whole history (bounded); later calls only newer signatures.
func (c *SolanaChain) CheckWallet(ctx context.Context, key PayerKey, v WalletLedgerView) (bool, string, error) {
	c.mu.Lock()
	until := c.checkedUntil[key.Address]
	c.mu.Unlock()
	var newest, oldest string
	var minSlot, maxSlot uint64
	seen := 0
	before := ""
	var unknown []string
	for page := 0; ; page++ {
		if page >= solanaMaxSignaturePages {
			return false, "", errors.New("payout: hot wallet history is longer than the check bound")
		}
		opts := map[string]any{"limit": solanaSignaturePageLimit, "commitment": solanaFinalized}
		if before != "" {
			opts["before"] = before
		}
		if until != "" {
			opts["until"] = until
		}
		raw, err := c.rpc.Call(ctx, "getSignaturesForAddress", []any{key.Address, opts})
		if err != nil {
			return false, "", err
		}
		var sigs []struct {
			Signature string `json:"signature"`
			Slot      uint64 `json:"slot"`
		}
		if err := json.Unmarshal(raw, &sigs); err != nil {
			return false, "", errors.New("payout: getSignaturesForAddress: malformed response")
		}
		for _, s := range sigs {
			if s.Signature == "" {
				return false, "", errors.New("payout: getSignaturesForAddress: empty signature")
			}
			if newest == "" {
				newest = s.Signature
			}
			oldest = s.Signature
			if seen == 0 || s.Slot < minSlot {
				minSlot = s.Slot
			}
			if s.Slot > maxSlot {
				maxSlot = s.Slot
			}
			seen++
			c.mu.Lock()
			known := v.KnownTxIDs[s.Signature] || c.incoming[key.Address+"/"+s.Signature]
			if v.KnownTxIDs[s.Signature] {
				if c.observed[key.Address] == nil {
					c.observed[key.Address] = map[string]bool{}
				}
				c.observed[key.Address][s.Signature] = true
			}
			c.mu.Unlock()
			if !known {
				unknown = append(unknown, s.Signature)
			}
		}
		if len(sigs) < solanaSignaturePageLimit {
			break
		}
		before = sigs[len(sigs)-1].Signature
	}
	for _, sig := range unknown {
		tx, err := c.transaction(ctx, sig)
		if err != nil {
			return false, "", err
		}
		if tx == nil {
			return false, "", errors.New("payout: a finalized wallet signature has no transaction yet")
		}
		if tx.Malformed != "" {
			return false, "", errors.New("payout: wallet history transaction is incomplete: " + tx.Malformed)
		}
		if tx.Transaction.Signatures[0] != sig {
			return false, "", errors.New("payout: wallet history transaction does not match its signature")
		}
		signed, present := false, false
		for _, k := range tx.Transaction.Message.AccountKeys {
			if k.Pubkey == key.Address {
				present = true
				signed = signed || k.Signer
			}
		}
		if !present {
			return false, "", errors.New("payout: wallet history transaction does not involve the wallet")
		}
		if signed {
			return false, "the hot wallet signed a transaction the ledger does not know: " + sig, nil
		}
		c.mu.Lock()
		c.incoming[key.Address+"/"+sig] = true
		c.mu.Unlock()
	}
	c.mu.Lock()
	c.walkCount[key.Address], c.walkOldest[key.Address] = seen, oldest
	c.walkSlots[key.Address] = [2]uint64{minSlot, maxSlot}
	if newest != "" {
		c.checkedUntil[key.Address] = newest
	}
	c.mu.Unlock()
	return true, "", nil
}

// ParseU64 parses a decimal uint64 (CLI helpers).
func ParseU64(s string) (uint64, error) { return strconv.ParseUint(s, 10, 64) }

// solanaNoTokenChange: every token balance entry has the same account,
// mint, owner and amount before and after. "" when nothing moved.
func solanaNoTokenChange(tx *solTx) string {
	if len(tx.Meta.PreTokenBalances) != len(tx.Meta.PostTokenBalances) {
		return "token accounts appeared or disappeared"
	}
	pre := map[int]solTokenBalance{}
	for _, b := range tx.Meta.PreTokenBalances {
		if _, dup := pre[b.AccountIndex]; dup {
			return "duplicate token balance entry"
		}
		pre[b.AccountIndex] = b
	}
	seenPost := map[int]bool{}
	for _, q := range tx.Meta.PostTokenBalances {
		if seenPost[q.AccountIndex] {
			return "duplicate token balance entry"
		}
		seenPost[q.AccountIndex] = true
		p, ok := pre[q.AccountIndex]
		if !ok || p.Mint != q.Mint || p.Owner != q.Owner {
			return "token account identity changed"
		}
		a, okA := new(big.Int).SetString(p.UITokenAmount.Amount, 10)
		b, okB := new(big.Int).SetString(q.UITokenAmount.Amount, 10)
		if !okA || !okB || a.Cmp(b) != 0 {
			return "a token balance changed"
		}
	}
	return ""
}

// sameJSON compares two JSON values semantically (key order, spacing).
func sameJSON(a, b json.RawMessage) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	xa, err1 := json.Marshal(x)
	yb, err2 := json.Marshal(y)
	return err1 == nil && err2 == nil && string(xa) == string(yb)
}

// FirstAvailableSlot is getFirstAvailableBlock: 0 means the RPC serves
// the whole ledger history.
func (c *SolanaChain) FirstAvailableSlot(ctx context.Context) (uint64, error) {
	raw, err := c.rpc.Call(ctx, "getFirstAvailableBlock", []any{})
	if err != nil {
		return 0, err
	}
	var v *uint64
	if err := json.Unmarshal(raw, &v); err != nil || v == nil {
		return 0, errors.New("payout: getFirstAvailableBlock: malformed response")
	}
	return *v, nil
}

// validSolanaErr: JSON null, a non-empty string (error name) or a
// non-empty object; anything else (false, 0, [], {}) is malformed.
func validSolanaErr(raw json.RawMessage) bool {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return false
	}
	switch x := v.(type) {
	case nil:
		return true
	case string:
		return x != ""
	case map[string]any:
		return len(x) > 0
	}
	return false
}

// lateOutcome judges a transaction found only through getTransaction
// (finalized) after the blockhash expired and two status lookups returned
// nothing. Such evidence may only settle an EXACT success: it is read
// twice and both reads must agree; a failure, malformed fields or any
// other effect goes to review (never a refund).
func (c *SolanaChain) lateOutcome(ctx context.Context, req Request, intent Intent, att Attempt, first *solTx, ev map[string]any) (Outcome, error) {
	review := func(reason string) (Outcome, error) {
		return Outcome{Kind: OutcomeInsufficient, Review: true, Evidence: ev, Reason: "late ledger lookup: " + reason}, nil
	}
	// Everything the first read already decides is decided before the
	// second read (a second-read timeout must not delay a review verdict).
	if first.Malformed != "" {
		return review("the transaction is incomplete: " + first.Malformed)
	}
	if first.Transaction.Signatures[0] != att.TxID {
		return review("the RPC returned another transaction")
	}
	if string(first.Meta.Err) != "null" {
		return review("the transaction is not a success")
	}
	asset, ok := assetOf(req.Network, req.Asset)
	if !ok {
		return Outcome{}, errors.New("payout: request asset is not whitelisted")
	}
	hotATA, err := chain.SolanaATA(intent.Sender, asset.Contract, asset.TokenProgram)
	if err != nil {
		return Outcome{}, err
	}
	if reason := solanaExactTransfer(first, asset, intent.Sender, hotATA, req); reason != "" {
		ev["anomaly"] = reason
		return review("success with unexpected effects: " + reason)
	}
	// Only an exact success on the first read earns the confirming read.
	second, err := c.transaction(ctx, att.TxID)
	if err != nil {
		return Outcome{}, err
	}
	if second == nil {
		return review("the second read did not return the transaction")
	}
	if second.Malformed != "" {
		return review("the transaction is incomplete on the second read: " + second.Malformed)
	}
	a, errA := json.Marshal(first)
	b, errB := json.Marshal(second)
	if errA != nil || errB != nil || string(a) != string(b) {
		return review("two reads of the transaction disagree")
	}
	tx := first
	fee := new(big.Int).SetUint64(*tx.Meta.Fee)
	ev["fee_lamports"] = fee.String()
	ev["slot"] = *tx.Slot
	ev["transfer"] = map[string]any{"mint": asset.Contract, "from": hotATA, "to": req.TokenAccount, "units": fmt.Sprint(req.AmountUnits)}
	return Outcome{Kind: OutcomeFinalExact, Evidence: ev, Fee: fee}, nil
}

// ObservedKnown returns the ledger-known signatures the wallet history
// check has seen on chain for addr.
func (c *SolanaChain) ObservedKnown(addr string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]string, 0, len(c.observed[addr]))
	for sig := range c.observed[addr] {
		out = append(out, sig)
	}
	return out
}
