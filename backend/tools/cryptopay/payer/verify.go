package payer

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/chain"
	"github.com/Wei-Shaw/sub2api/internal/payout"
	"github.com/Wei-Shaw/sub2api/tools/cryptopay/sweep"
)

// The verifiers decode signed bytes with code paths independent of the
// builders (sweep.DecodeEVMSigned on go-ethereum's decoder for EVM; the
// library-free sweep.ParseSolanaWire for Solana) and compare every field
// with the plan. A plan with unset fee fields (re-verification of stored
// bytes before a broadcast) checks the fee caps only.

const (
	computeBudgetProgram = "ComputeBudget111111111111111111111111111111"
	zeroEVMAddress       = "0x0000000000000000000000000000000000000000"
)

func whitelisted(network, contract string) (chain.Asset, bool) {
	for _, a := range chain.MainnetAssets() {
		if string(a.Network) == network && a.Contract == contract {
			return a, true
		}
	}
	return chain.Asset{}, false
}

// EVMVerifier checks signed Arbitrum payouts.
type EVMVerifier struct{}

// Verify implements payout.Verifier.
func (EVMVerifier) Verify(raw []byte, p payout.TxPlan) (payout.Verified, error) {
	var v payout.Verified
	if p.Network != payout.NetworkArbitrum || p.ChainID != payout.ArbitrumChainID {
		return v, errors.New("verify: plan is not for Arbitrum One")
	}
	contract := strings.ToLower(p.Contract)
	if _, ok := whitelisted(payout.NetworkArbitrum, contract); !ok {
		return v, errors.New("verify: token contract is not whitelisted")
	}
	recipient := strings.ToLower(p.Recipient)
	sender := strings.ToLower(p.Sender)
	if recipient == sender || recipient == zeroEVMAddress || recipient == contract {
		return v, errors.New("verify: forbidden recipient")
	}
	d, err := sweep.DecodeEVMSigned(raw) // type 2, chain id 42161, no access list, transfer calldata only
	if err != nil {
		return v, fmt.Errorf("verify: %w", err)
	}
	switch {
	case d.From != sender:
		return v, errors.New("verify: signer is not the hot wallet")
	case d.Nonce != p.Nonce:
		return v, errors.New("verify: nonce differs from the intent")
	case d.To != contract:
		return v, errors.New("verify: transaction is not sent to the token contract")
	case d.Value.Sign() != 0:
		return v, errors.New("verify: transaction carries ETH value")
	case !d.IsTransfer:
		return v, errors.New("verify: calldata is not an ERC-20 transfer")
	case d.Recipient != recipient:
		return v, errors.New("verify: transfer recipient differs from the request")
	case !d.Amount.IsUint64() || d.Amount.Uint64() != p.AmountUnits || p.AmountUnits == 0:
		return v, errors.New("verify: transfer amount differs from the request")
	}
	if d.MaxFee.Cmp(payout.EVMMaxFeePerGas) > 0 || d.GasLimit > payout.EVMMaxGasLimit || d.GasLimit < payout.EVMMinGasLimit ||
		d.MaxPriority.Cmp(d.MaxFee) > 0 {
		return v, errors.New("verify: fee fields exceed the hard caps")
	}
	if p.MaxFeePerGas != nil && (d.MaxFee.Cmp(p.MaxFeePerGas) != 0 || d.GasLimit != p.GasLimit ||
		p.MaxPriorityFeePerGas == nil || d.MaxPriority.Cmp(p.MaxPriorityFeePerGas) != 0) {
		return v, errors.New("verify: fee fields differ from the plan")
	}
	v.MaxFeeNative = new(big.Int).Mul(new(big.Int).SetUint64(d.GasLimit), d.MaxFee)
	if v.MaxFeeNative.Cmp(payout.EVMMaxTxFeeWei) > 0 {
		return v, errors.New("verify: worst-case fee exceeds the per-transaction cap")
	}
	v.TxID = strings.ToLower(d.Hash)
	v.Signer = d.From
	return v, nil
}

// SolanaVerifier checks signed Solana payouts.
type SolanaVerifier struct{}

func u64le(v uint64) []byte {
	b := make([]byte, 8)
	binary.LittleEndian.PutUint64(b, v)
	return b
}

// Verify implements payout.Verifier.
func (SolanaVerifier) Verify(raw []byte, p payout.TxPlan) (payout.Verified, error) {
	var v payout.Verified
	if p.Network != payout.NetworkSolana {
		return v, errors.New("verify: plan is not for Solana")
	}
	asset, ok := whitelisted(payout.NetworkSolana, p.Contract)
	if !ok || asset.TokenProgram != chain.SolanaTokenProgram || p.TokenProgram != asset.TokenProgram {
		return v, errors.New("verify: mint is not whitelisted")
	}
	if p.Blockhash == "" || p.AmountUnits == 0 {
		return v, errors.New("verify: plan has no blockhash or amount")
	}
	// Both token accounts are derived here, not taken from the plan.
	src, err := chain.SolanaATA(p.Sender, asset.Contract, asset.TokenProgram)
	if err != nil {
		return v, errors.New("verify: invalid hot wallet address")
	}
	dst, err := chain.SolanaATA(p.RecipientOwner, asset.Contract, asset.TokenProgram)
	if err != nil {
		return v, errors.New("verify: invalid destination owner")
	}
	if dst != p.Recipient {
		return v, errors.New("verify: destination token account is not the canonical ATA of the destination owner")
	}
	if p.RecipientOwner == p.Sender || dst == src {
		return v, errors.New("verify: destination is the hot wallet")
	}
	if p.SourceTokenAccount != "" && p.SourceTokenAccount != src {
		return v, errors.New("verify: plan source token account is not the hot wallet ATA")
	}
	w, err := sweep.ParseSolanaWire(raw) // legacy message only; every signature verified
	if err != nil {
		return v, fmt.Errorf("verify: %w", err)
	}
	if w.NumSigners != 1 || len(w.Keys) == 0 || w.Keys[0] != p.Sender || !w.Signer[p.Sender] {
		return v, errors.New("verify: the only signer and fee payer must be the hot wallet")
	}
	if w.Blockhash != p.Blockhash {
		return v, errors.New("verify: recent blockhash differs from the plan")
	}
	if len(w.Instructions) != 3 {
		return v, fmt.Errorf("verify: %d instructions, want 3", len(w.Instructions))
	}
	limitIx, priceIx, xfer := w.Instructions[0], w.Instructions[1], w.Instructions[2]
	if limitIx.Program != computeBudgetProgram || len(limitIx.Accounts) != 0 || len(limitIx.Data) != 5 || limitIx.Data[0] != 2 {
		return v, errors.New("verify: instruction 0 is not SetComputeUnitLimit")
	}
	if priceIx.Program != computeBudgetProgram || len(priceIx.Accounts) != 0 || len(priceIx.Data) != 9 || priceIx.Data[0] != 3 {
		return v, errors.New("verify: instruction 1 is not SetComputeUnitPrice")
	}
	limit := binary.LittleEndian.Uint32(limitIx.Data[1:])
	price := binary.LittleEndian.Uint64(priceIx.Data[1:])
	if limit == 0 || limit > payout.SolanaComputeUnitLimit || price > payout.SolanaMaxCUPrice {
		return v, errors.New("verify: compute budget exceeds the hard caps")
	}
	if p.ComputeUnitLimit != 0 && (limit != p.ComputeUnitLimit || price != p.ComputeUnitPrice) {
		return v, errors.New("verify: compute budget differs from the plan")
	}
	want := append(append([]byte{12}, u64le(p.AmountUnits)...), 6)
	if xfer.Program != asset.TokenProgram || !bytes.Equal(xfer.Data, want) || len(xfer.Accounts) != 4 ||
		xfer.Accounts[0].Key != src || xfer.Accounts[1].Key != asset.Contract || xfer.Accounts[2].Key != dst || xfer.Accounts[3].Key != p.Sender {
		return v, errors.New("verify: instruction 2 is not transferChecked(hot ATA → destination ATA, exact amount)")
	}
	wantWritable := map[string]bool{p.Sender: true, src: true, dst: true}
	for _, k := range w.Keys {
		if w.Writable[k] != wantWritable[k] {
			return v, fmt.Errorf("verify: account %s has unexpected writability", k)
		}
	}
	if len(w.Keys) != 6 { // payer, src, dst, mint, compute budget, token program
		return v, fmt.Errorf("verify: %d account keys, want 6", len(w.Keys))
	}
	v.MaxFeeNative = payout.SolanaMaxTxFeeLamports(limit, price)
	v.TxID = w.Signature
	v.Signer = w.Keys[0]
	return v, nil
}
