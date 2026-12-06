package payout

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/chain"
)

// EVM limits (hard-coded; nothing read from the database or the RPC can
// raise them). Max fee of one payout transaction = gas limit × max fee per
// gas ≤ 1,000,000 × 0.1 gwei = 0.0001 ETH.
var (
	EVMMaxFeePerGas  = big.NewInt(100_000_000) // 0.1 gwei (same default cap as the offline sweep)
	EVMMinFeePerGas  = big.NewInt(20_000_000)  // 0.02 gwei floor (Arbitrum minimum base fee is 0.01 gwei)
	EVMMaxGasLimit   = uint64(1_000_000)
	EVMMinGasLimit   = uint64(21_000)
	EVMMaxTxFeeWei   = new(big.Int).Mul(big.NewInt(1_000_000), big.NewInt(100_000_000))
	evmTransferTopic = "0xddf252ad1be2c89b69c2b068fc378daa952ba7f163c4a11628f55a4df523b3ef"
)

// EVMChain reads Arbitrum One over JSON-RPC and broadcasts raw transactions.
type EVMChain struct {
	rpc *chain.RPC
}

// NewEVMChain builds the client (no network request).
func NewEVMChain(opts chain.RPCOptions) (*EVMChain, error) {
	r, err := chain.NewRPC(opts)
	if err != nil {
		return nil, err
	}
	return &EVMChain{rpc: r}, nil
}

// Network implements Chain.
func (c *EVMChain) Network() string { return NetworkArbitrum }

func hexU64(raw json.RawMessage) (uint64, error) {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return 0, fmt.Errorf("payout: expected a hex quantity")
	}
	v, ok := parseHexBig(s)
	if !ok || !v.IsUint64() {
		return 0, fmt.Errorf("payout: invalid hex quantity %q", clipText(s))
	}
	return v.Uint64(), nil
}

func parseHexBig(s string) (*big.Int, bool) {
	if !strings.HasPrefix(s, "0x") || len(s) < 3 || len(s) > 66 {
		return nil, false
	}
	v, ok := new(big.Int).SetString(s[2:], 16)
	if !ok || v.Sign() < 0 {
		return nil, false
	}
	return v, true
}

func hexBigField(s string) (*big.Int, error) {
	v, ok := parseHexBig(s)
	if !ok {
		return nil, fmt.Errorf("payout: invalid hex quantity %q", clipText(s))
	}
	return v, nil
}

func clipText(s string) string {
	if len(s) > 40 {
		return s[:40] + "…"
	}
	return s
}

// CheckChainID verifies eth_chainId = 42161.
func (c *EVMChain) CheckChainID(ctx context.Context) error {
	raw, err := c.rpc.Call(ctx, "eth_chainId", []any{})
	if err != nil {
		return err
	}
	id, err := hexU64(raw)
	if err != nil {
		return err
	}
	if id != ArbitrumChainID {
		return fmt.Errorf("payout: EVM RPC chain id %d, want %d", id, ArbitrumChainID)
	}
	return nil
}

// Nonce returns eth_getTransactionCount at tag.
func (c *EVMChain) Nonce(ctx context.Context, addr, tag string) (uint64, error) {
	raw, err := c.rpc.Call(ctx, "eth_getTransactionCount", []any{addr, tag})
	if err != nil {
		return 0, err
	}
	return hexU64(raw)
}

// Nonces returns the sender nonce at latest, pending and finalized.
func (c *EVMChain) Nonces(ctx context.Context, addr string) (latest, pending, finalized uint64, err error) {
	if latest, err = c.Nonce(ctx, addr, "latest"); err != nil {
		return
	}
	if pending, err = c.Nonce(ctx, addr, "pending"); err != nil {
		return
	}
	finalized, err = c.Nonce(ctx, addr, "finalized")
	return
}

func (c *EVMChain) balance(ctx context.Context, addr string) (*big.Int, error) {
	raw, err := c.rpc.Call(ctx, "eth_getBalance", []any{addr, "latest"})
	if err != nil {
		return nil, err
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, errors.New("payout: eth_getBalance: not a hex quantity")
	}
	return hexBigField(s)
}

// Balances implements BalanceReader: the hot wallet's token balance of the
// asset and its ETH, at latest.
func (c *EVMChain) Balances(ctx context.Context, key PayerKey, symbol string) (WalletBalances, error) {
	asset, ok := assetOf(NetworkArbitrum, symbol)
	if !ok {
		return WalletBalances{}, errors.New("payout: balance asset is not whitelisted")
	}
	tok, err := c.tokenBalance(ctx, asset.Contract, key.Address)
	if err != nil {
		return WalletBalances{}, err
	}
	native, err := c.balance(ctx, key.Address)
	if err != nil {
		return WalletBalances{}, err
	}
	return WalletBalances{Token: tok, Native: native}, nil
}

func evmWord(addr string) string {
	return strings.Repeat("0", 24) + strings.TrimPrefix(strings.ToLower(addr), "0x")
}

func evmTransferCalldata(recipient string, amount uint64) string {
	return "0xa9059cbb" + evmWord(recipient) + fmt.Sprintf("%064x", amount)
}

func (c *EVMChain) tokenBalance(ctx context.Context, contract, owner string) (*big.Int, error) {
	raw, err := c.rpc.Call(ctx, "eth_call", []any{map[string]any{"to": contract, "data": "0x70a08231" + evmWord(owner)}, "latest"})
	if err != nil {
		return nil, err
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil || len(s) != 66 {
		return nil, errors.New("payout: balanceOf: unexpected result")
	}
	return hexBigField(s)
}

type evmBlock struct {
	Number        string  `json:"number"`
	Hash          string  `json:"hash"`
	BaseFeePerGas *string `json:"baseFeePerGas"`
}

func (c *EVMChain) block(ctx context.Context, tag string) (*evmBlock, error) {
	raw, err := c.rpc.Call(ctx, "eth_getBlockByNumber", []any{tag, false})
	if err != nil {
		return nil, err
	}
	if chain.IsJSONNull(raw) {
		return nil, fmt.Errorf("payout: block %s not available", tag)
	}
	var b evmBlock
	if err := json.Unmarshal(raw, &b); err != nil {
		return nil, errors.New("payout: eth_getBlockByNumber: decode")
	}
	if _, ok := parseHexBig(b.Number); !ok || !isHex32(b.Hash) {
		return nil, errors.New("payout: eth_getBlockByNumber: malformed block")
	}
	return &b, nil
}

func isHex32(s string) bool {
	if len(s) != 66 || !strings.HasPrefix(s, "0x") {
		return false
	}
	_, err := hex.DecodeString(s[2:])
	return err == nil
}

// Preflight implements Chain: the token transfer simulates successfully
// from the hot wallet (eth_call, unsigned), the wallet holds the amount and
// the worst-case fee, and the fee parameters are within the hard caps.
func (c *EVMChain) Preflight(ctx context.Context, req Request, key PayerKey) (*Preflight, error) {
	if req.AmountUnits <= 0 {
		return nil, errors.New("payout: non-positive amount")
	}
	units := uint64(req.AmountUnits)
	tokenBal, err := c.tokenBalance(ctx, req.AssetContract, key.Address)
	if err != nil {
		return nil, err
	}
	native, err := c.balance(ctx, key.Address)
	if err != nil {
		return nil, err
	}
	pre := &Preflight{TokenBalance: tokenBal, NativeBalance: native}
	if tokenBal.Cmp(new(big.Int).SetUint64(units)) < 0 {
		// Asset-specific: other assets / smaller requests may still be payable.
		return pre, &NotReady{Reason: fmt.Sprintf("hot wallet %s balance is below the payout amount; waiting for a manual top-up", req.Asset)}
	}
	latest, err := c.block(ctx, "latest")
	if err != nil {
		return nil, err
	}
	if latest.BaseFeePerGas == nil {
		return nil, errors.New("payout: latest block has no base fee")
	}
	baseFee, err := hexBigField(*latest.BaseFeePerGas)
	if err != nil {
		return nil, err
	}
	// max fee = clamp(2 × base fee + 0.01 gwei, floor, cap); it must leave
	// 25 % headroom over the current base fee, else wait (no fee bumps
	// later, so an underpriced transaction would be stuck).
	maxFee := new(big.Int).Add(new(big.Int).Mul(baseFee, big.NewInt(2)), big.NewInt(10_000_000))
	if maxFee.Cmp(EVMMinFeePerGas) < 0 {
		maxFee.Set(EVMMinFeePerGas)
	}
	if maxFee.Cmp(EVMMaxFeePerGas) > 0 {
		maxFee.Set(EVMMaxFeePerGas)
	}
	if new(big.Int).Mul(maxFee, big.NewInt(4)).Cmp(new(big.Int).Mul(baseFee, big.NewInt(5))) < 0 {
		return pre, &NotReady{Reason: "Arbitrum base fee is above the payer's fee cap; waiting", Global: true}
	}
	call := map[string]any{"from": key.Address, "to": req.AssetContract, "data": evmTransferCalldata(req.Address, units)}
	raw, err := c.rpc.Call(ctx, "eth_call", []any{call, "latest"})
	if err != nil {
		var ce *chain.RPCCallError
		if errors.As(err, &ce) && ce.Kind == chain.RPCKindRPCError {
			return pre, &NotReady{Reason: "the token transfer to this address reverts in simulation"}
		}
		return nil, err
	}
	var ret string
	if err := json.Unmarshal(raw, &ret); err != nil || ret != "0x"+strings.Repeat("0", 63)+"1" {
		return pre, &NotReady{Reason: "the token transfer to this address does not return true in simulation"}
	}
	raw, err = c.rpc.Call(ctx, "eth_estimateGas", []any{call})
	if err != nil {
		var ce *chain.RPCCallError
		if errors.As(err, &ce) && ce.Kind == chain.RPCKindRPCError {
			return pre, &NotReady{Reason: "gas estimation for the token transfer fails"}
		}
		return nil, err
	}
	est, err := hexU64(raw)
	if err != nil {
		return nil, err
	}
	if est > EVMMaxGasLimit {
		return pre, &NotReady{Reason: "estimated gas is above the payer's gas cap; waiting", Global: true}
	}
	gas := est*3/2 + 10_000
	if gas < EVMMinGasLimit {
		gas = EVMMinGasLimit
	}
	if gas > EVMMaxGasLimit {
		return pre, &NotReady{Reason: "estimated gas is above the payer's gas cap; waiting", Global: true}
	}
	worst := new(big.Int).Mul(new(big.Int).SetUint64(gas), maxFee)
	if worst.Cmp(EVMMaxTxFeeWei) > 0 {
		return pre, &NotReady{Reason: "worst-case fee is above the per-transaction cap", Global: true}
	}
	if native.Cmp(worst) < 0 {
		return pre, &NotReady{Reason: "hot wallet ETH is below the worst-case gas fee; waiting for a manual top-up", Global: true}
	}
	pre.NonceLatest, pre.NoncePending, pre.NonceFinalized, err = c.Nonces(ctx, key.Address)
	if err != nil {
		return nil, err
	}
	pre.GasLimit, pre.MaxFeePerGas, pre.MaxPriorityFeePerGas = gas, maxFee, big.NewInt(0)
	return pre, nil
}

// PrepareSolana implements Chain (unused on EVM).
func (c *EVMChain) PrepareSolana(context.Context) (string, uint64, uint64, error) {
	return "", 0, 0, errors.New("payout: not a Solana network")
}

// Broadcast implements Chain (eth_sendRawTransaction). "already known" /
// "nonce too low" style errors are expected on a resend and returned as
// errors like any other; the caller never treats an error as "not sent".
func (c *EVMChain) Broadcast(ctx context.Context, raw []byte) error {
	_, err := c.rpc.Call(ctx, "eth_sendRawTransaction", []any{"0x" + hex.EncodeToString(raw)})
	return err
}

type evmLog struct {
	Address         string   `json:"address"`
	Topics          []string `json:"topics"`
	Data            string   `json:"data"`
	TransactionHash string   `json:"transactionHash"`
	BlockHash       string   `json:"blockHash"`
	Removed         bool     `json:"removed"`
}

type evmReceipt struct {
	TransactionHash   string   `json:"transactionHash"`
	BlockHash         string   `json:"blockHash"`
	BlockNumber       string   `json:"blockNumber"`
	From              string   `json:"from"`
	To                *string  `json:"to"`
	Status            string   `json:"status"`
	GasUsed           string   `json:"gasUsed"`
	EffectiveGasPrice string   `json:"effectiveGasPrice"`
	Logs              []evmLog `json:"logs"`
}

// Outcome implements Chain for Arbitrum One. Final = the receipt block is
// at or below the finalized head and the canonical block at that height
// has the receipt's block hash.
func (c *EVMChain) Outcome(ctx context.Context, req Request, intent Intent, att Attempt) (Outcome, error) {
	if intent.EVMNonce < 0 {
		return Outcome{}, errors.New("payout: EVM intent without nonce")
	}
	nonce := uint64(intent.EVMNonce)
	raw, err := c.rpc.Call(ctx, "eth_getTransactionReceipt", []any{att.TxID})
	if err != nil {
		return Outcome{}, err
	}
	if chain.IsJSONNull(raw) {
		fin, err := c.Nonce(ctx, intent.Sender, "finalized")
		if err != nil {
			return Outcome{}, err
		}
		ev := map[string]any{"tx_id": att.TxID, "receipt": nil, "intent_nonce": nonce, "nonce_finalized": fin}
		if fin > nonce {
			// Double-check the receipt after reading the finalized nonce.
			raw2, err := c.rpc.Call(ctx, "eth_getTransactionReceipt", []any{att.TxID})
			if err != nil {
				return Outcome{}, err
			}
			if chain.IsJSONNull(raw2) {
				return Outcome{Kind: OutcomeNonceConsumedUnknown, Evidence: ev,
					Reason: fmt.Sprintf("EVM nonce %d is consumed at finalized but this transaction has no receipt", nonce)}, nil
			}
			raw = raw2
		} else {
			latest, err := c.Nonce(ctx, intent.Sender, "latest")
			if err != nil {
				return Outcome{}, err
			}
			ev["nonce_latest"] = latest
			if latest > nonce {
				return Outcome{Kind: OutcomeNotFinal, Evidence: ev, Reason: "nonce consumed at latest; waiting for a receipt / finality"}, nil
			}
			return Outcome{Kind: OutcomeNotFinal, Evidence: ev, Reason: "not mined yet", Rebroadcast: true}, nil
		}
	}
	var r evmReceipt
	if err := json.Unmarshal(raw, &r); err != nil {
		return Outcome{Kind: OutcomeInsufficient, Reason: "receipt does not decode"}, nil
	}
	ev := map[string]any{"tx_id": att.TxID, "block_number": r.BlockNumber, "block_hash": strings.ToLower(r.BlockHash), "status": r.Status}
	bn, ok := parseHexBig(r.BlockNumber)
	if !ok || !bn.IsUint64() || !isHex32(r.BlockHash) || !strings.EqualFold(r.TransactionHash, att.TxID) ||
		!strings.EqualFold(r.From, intent.Sender) || r.To == nil || !strings.EqualFold(*r.To, req.AssetContract) {
		return Outcome{Kind: OutcomeInsufficient, Evidence: ev, Reason: "receipt does not belong to this transaction"}, nil
	}
	fin, err := c.block(ctx, "finalized")
	if err != nil {
		return Outcome{}, err
	}
	finN, _ := parseHexBig(fin.Number)
	ev["finalized_head"] = fin.Number
	if bn.Cmp(finN) > 0 {
		return Outcome{Kind: OutcomeNotFinal, Evidence: ev, Reason: "mined; waiting for finality"}, nil
	}
	if bn.Cmp(finN) == 0 && !strings.EqualFold(fin.Hash, r.BlockHash) {
		return Outcome{Kind: OutcomeInsufficient, Evidence: ev, Reason: "finalized block at the receipt height has another hash"}, nil
	}
	canon, err := c.block(ctx, "0x"+bn.Text(16))
	if err != nil {
		return Outcome{}, err
	}
	if cn, ok := parseHexBig(canon.Number); !ok || cn.Cmp(bn) != 0 {
		return Outcome{Kind: OutcomeInsufficient, Evidence: ev, Reason: "block lookup returned another height"}, nil
	}
	if !strings.EqualFold(canon.Hash, r.BlockHash) {
		ev["canonical_hash"] = strings.ToLower(canon.Hash)
		return Outcome{Kind: OutcomeNotFinal, Evidence: ev, Reason: "receipt block is not canonical; waiting", Rebroadcast: true}, nil
	}
	gasUsed, err1 := hexBigField(r.GasUsed)
	price, err2 := hexBigField(r.EffectiveGasPrice)
	if err1 != nil || err2 != nil {
		return Outcome{Kind: OutcomeInsufficient, Evidence: ev, Reason: "receipt fee fields are malformed"}, nil
	}
	fee := new(big.Int).Mul(gasUsed, price)
	ev["fee_wei"] = fee.String()
	switch r.Status {
	case "0x0":
		if len(r.Logs) != 0 {
			return Outcome{Kind: OutcomeInsufficient, Review: true, Evidence: ev, Reason: "reverted receipt carries logs (contradictory evidence)"}, nil
		}
		return Outcome{Kind: OutcomeFinalFailed, Evidence: ev, Fee: fee, Reason: "transaction reverted (final)"}, nil
	case "0x1":
	default:
		return Outcome{Kind: OutcomeInsufficient, Evidence: ev, Reason: "receipt status is not 0x0 / 0x1"}, nil
	}
	if reason := evmExactTransfer(r, req, intent.Sender); reason != "" {
		ev["anomaly"] = reason
		return Outcome{Kind: OutcomeFinalAnomalous, Evidence: ev, Fee: fee, Reason: "final success with unexpected effects: " + reason}, nil
	}
	ev["transfer"] = map[string]any{"contract": strings.ToLower(req.AssetContract), "from": intent.Sender,
		"to": strings.ToLower(req.Address), "units": fmt.Sprint(req.AmountUnits)}
	return Outcome{Kind: OutcomeFinalExact, Evidence: ev, Fee: fee}, nil
}

// evmExactTransfer: the receipt has exactly one log, the token's
// Transfer(sender → recipient, amount units). Returns "" when exact.
func evmExactTransfer(r evmReceipt, req Request, sender string) string {
	if len(r.Logs) != 1 {
		return fmt.Sprintf("%d logs, want exactly 1 Transfer", len(r.Logs))
	}
	l := r.Logs[0]
	want := fmt.Sprintf("0x%064x", req.AmountUnits)
	switch {
	case l.Removed:
		return "log removed"
	case !strings.EqualFold(l.Address, req.AssetContract):
		return "log emitted by another contract"
	case !strings.EqualFold(l.TransactionHash, r.TransactionHash) || !strings.EqualFold(l.BlockHash, r.BlockHash):
		return "log of another transaction or block"
	case len(l.Topics) != 3 || !strings.EqualFold(l.Topics[0], evmTransferTopic):
		return "log is not an ERC-20 Transfer"
	case !strings.EqualFold(l.Topics[1], "0x"+evmWord(sender)):
		return "Transfer from another address"
	case !strings.EqualFold(l.Topics[2], "0x"+evmWord(req.Address)):
		return "Transfer to another address"
	case !strings.EqualFold(l.Data, want):
		return "Transfer amount differs"
	}
	return ""
}

// CheckWallet implements Chain: every nonce the sender used is explained
// by the ledger. With a live intent at nonce N the chain may be at N (not
// mined) or N+1 (mined, only if it has an attempt); otherwise exactly at
// the allocator's next nonce. Above → an unknown transaction (not ok);
// below → inconsistent data (error, retry).
func (c *EVMChain) CheckWallet(ctx context.Context, key PayerKey, v WalletLedgerView) (bool, string, error) {
	if v.NextNonce < 0 {
		return false, "no nonce allocator row for the payer key", nil
	}
	if v.SenderFrozen {
		return false, "the EVM sender is frozen", nil
	}
	latest, pending, finalized, err := c.Nonces(ctx, key.Address)
	if err != nil {
		return false, "", err
	}
	lo, hi := uint64(v.ExpectedNonce), uint64(v.ExpectedNonce)
	if v.LiveNonce >= 0 {
		lo, hi = uint64(v.LiveNonce), uint64(v.LiveNonce)
		if v.LiveHasAttempt {
			hi++
		}
	}
	for _, n := range []uint64{latest, pending, finalized} {
		if n > hi {
			return false, fmt.Sprintf("hot wallet nonce on chain (latest %d pending %d finalized %d) is above the ledger (%d); a transaction the ledger does not know was sent",
				latest, pending, finalized, hi), nil
		}
	}
	for _, n := range []uint64{latest, pending, finalized} {
		if n < lo {
			return false, "", fmt.Errorf("payout: hot wallet nonce on chain (latest %d pending %d finalized %d) is below the ledger (%d); waiting for consistent data",
				latest, pending, finalized, lo)
		}
	}
	return true, "", nil
}

// Simulate implements Chain: the EVM transfer was simulated (eth_call)
// and gas-estimated in Preflight.
func (c *EVMChain) Simulate(context.Context, TxPlan, []byte) error { return nil }
