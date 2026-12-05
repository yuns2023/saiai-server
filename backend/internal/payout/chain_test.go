package payout

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mr-tron/base58"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/chain"
)

// ---- fake JSON-RPC ----

type rpcFake struct {
	mu       sync.Mutex
	handlers map[string]func(params json.RawMessage) (any, int)
	calls    map[string]int
}

func newRPCFake(t *testing.T) (*rpcFake, string) {
	f := &rpcFake{handlers: map[string]func(json.RawMessage) (any, int){}, calls: map[string]int{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		_ = json.Unmarshal(body, &req)
		f.mu.Lock()
		f.calls[req.Method]++
		h := f.handlers[req.Method]
		f.mu.Unlock()
		if h == nil {
			t.Errorf("unexpected RPC %s", req.Method)
			http.Error(w, "no handler", 500)
			return
		}
		res, status := h(req.Params)
		if status != 0 && status != 200 {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": res})
	}))
	t.Cleanup(srv.Close)
	return f, srv.URL
}

func (f *rpcFake) on(method string, h func(params json.RawMessage) (any, int)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.handlers[method] = h
}

func (f *rpcFake) result(method string, v any) {
	f.on(method, func(json.RawMessage) (any, int) { return v, 0 })
}

func (f *rpcFake) count(method string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[method]
}

// ---- EVM ----

const (
	tSender    = "0x00000000000000000000000000000000000000a1"
	tRecipient = "0x5aaeb6053f3e94c9b9a09f33669435e7ef1beaed"
	tUSDC      = "0xaf88d065e77c8cc2239327c5edb3a432268e5831"
	tTx        = "0x1111111111111111111111111111111111111111111111111111111111111111"
	tBlockHash = "0x2222222222222222222222222222222222222222222222222222222222222222"
)

func evmReq() Request {
	return Request{ID: 9, Network: NetworkArbitrum, Asset: "USDC", AssetContract: tUSDC, Address: "0x5aAeb6053F3E94C9b9A09f33669435E7Ef1BeAed",
		AmountCents: 1234, AmountUnits: 12_340_000}
}

func evmIntent() Intent { return Intent{ID: 1, Sender: tSender, EVMNonce: 7} }

func receipt(status string, logs []map[string]any) map[string]any {
	return map[string]any{"transactionHash": tTx, "blockHash": tBlockHash, "blockNumber": "0x64", "from": tSender, "to": tUSDC,
		"status": status, "gasUsed": "0x186a0", "effectiveGasPrice": "0x989680", "logs": logs}
}

func transferLog(from, to string, units uint64) map[string]any {
	return map[string]any{"address": tUSDC, "transactionHash": tTx, "blockHash": tBlockHash, "removed": false,
		"topics": []string{evmTransferTopic, "0x" + evmWord(from), "0x" + evmWord(to)}, "data": fmt.Sprintf("0x%064x", units)}
}

func evmFake(t *testing.T) (*rpcFake, *EVMChain) {
	f, url := newRPCFake(t)
	c, err := NewEVMChain(chain.RPCOptions{URL: url})
	require.NoError(t, err)
	f.on("eth_getBlockByNumber", func(p json.RawMessage) (any, int) {
		var args []any
		_ = json.Unmarshal(p, &args)
		switch args[0] {
		case "finalized":
			return map[string]any{"number": "0x70", "hash": "0x" + strings.Repeat("3", 64)}, 0
		case "latest":
			return map[string]any{"number": "0x80", "hash": "0x" + strings.Repeat("4", 64), "baseFeePerGas": "0x989680"}, 0
		default:
			return map[string]any{"number": args[0], "hash": tBlockHash}, 0
		}
	})
	return f, c
}

func nonceHandler(latest, pending, finalized uint64) func(json.RawMessage) (any, int) {
	return func(p json.RawMessage) (any, int) {
		var args []any
		_ = json.Unmarshal(p, &args)
		switch args[1] {
		case "latest":
			return fmt.Sprintf("0x%x", latest), 0
		case "pending":
			return fmt.Sprintf("0x%x", pending), 0
		default:
			return fmt.Sprintf("0x%x", finalized), 0
		}
	}
}

func TestEVMOutcomeFiveWays(t *testing.T) {
	ctx := context.Background()
	att := Attempt{TxID: tTx}
	cases := []struct {
		name    string
		receipt any
		nonces  [3]uint64
		block   string // receipt block number override
		canon   string
		want    OutcomeKind
		rebcast bool
	}{
		{name: "not mined", receipt: nil, nonces: [3]uint64{7, 8, 7}, want: OutcomeNotFinal, rebcast: true},
		{name: "nonce consumed at finalized by another tx", receipt: nil, nonces: [3]uint64{8, 8, 8}, want: OutcomeNonceConsumedUnknown},
		{name: "consumed at latest only", receipt: nil, nonces: [3]uint64{8, 8, 7}, want: OutcomeNotFinal},
		{name: "mined above finalized", receipt: receipt("0x1", []map[string]any{transferLog(tSender, tRecipient, 12_340_000)}), block: "0x75", want: OutcomeNotFinal},
		{name: "non-canonical block", receipt: receipt("0x1", []map[string]any{transferLog(tSender, tRecipient, 12_340_000)}), canon: "0x" + strings.Repeat("5", 64), want: OutcomeNotFinal, rebcast: true},
		{name: "final failed", receipt: receipt("0x0", nil), want: OutcomeFinalFailed},
		{name: "reverted receipt with a transfer log", receipt: receipt("0x0", []map[string]any{transferLog(tSender, tRecipient, 12_340_000)}), want: OutcomeInsufficient},
		{name: "final exact", receipt: receipt("0x1", []map[string]any{transferLog(tSender, tRecipient, 12_340_000)}), want: OutcomeFinalExact},
		{name: "wrong amount", receipt: receipt("0x1", []map[string]any{transferLog(tSender, tRecipient, 12_340_001)}), want: OutcomeFinalAnomalous},
		{name: "wrong recipient", receipt: receipt("0x1", []map[string]any{transferLog(tSender, tSender, 12_340_000)}), want: OutcomeFinalAnomalous},
		{name: "extra log", receipt: receipt("0x1", []map[string]any{transferLog(tSender, tRecipient, 12_340_000), transferLog(tSender, tRecipient, 1)}), want: OutcomeFinalAnomalous},
		{name: "receipt of another sender", receipt: func() any { r := receipt("0x1", nil); r["from"] = tRecipient; return r }(), want: OutcomeInsufficient},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, c := evmFake(t)
			f.on("eth_getTransactionCount", nonceHandler(tc.nonces[0], tc.nonces[1], tc.nonces[2]))
			r := tc.receipt
			if m, ok := r.(map[string]any); ok && tc.block != "" {
				m["blockNumber"] = tc.block
			}
			f.result("eth_getTransactionReceipt", r)
			if tc.canon != "" {
				f.on("eth_getBlockByNumber", func(p json.RawMessage) (any, int) {
					var args []any
					_ = json.Unmarshal(p, &args)
					if args[0] == "finalized" {
						return map[string]any{"number": "0x70", "hash": "0x" + strings.Repeat("3", 64)}, 0
					}
					return map[string]any{"number": args[0], "hash": tc.canon}, 0
				})
			}
			out, err := c.Outcome(ctx, evmReq(), evmIntent(), att)
			require.NoError(t, err)
			require.Equal(t, tc.want, out.Kind, out.Reason)
			require.Equal(t, tc.rebcast, out.Rebroadcast)
			if tc.want == OutcomeFinalExact || tc.want == OutcomeFinalFailed {
				require.Equal(t, "1000000000000", out.Fee.String()) // 100000 gas × 0.01 gwei
			}
		})
	}
}

func TestEVMOutcomeRPCErrorsAreErrors(t *testing.T) {
	for _, status := range []int{500, 503, 429} {
		f, c := evmFake(t)
		f.on("eth_getTransactionReceipt", func(json.RawMessage) (any, int) { return nil, status })
		_, err := c.Outcome(context.Background(), evmReq(), evmIntent(), Attempt{TxID: tTx})
		var ce *chain.RPCCallError
		require.ErrorAs(t, err, &ce)
		require.Equal(t, status, ce.HTTPStatus)
	}
}

func TestEVMPreflight(t *testing.T) {
	ctx := context.Background()
	key := PayerKey{Network: NetworkArbitrum, Address: tSender, KeyVersion: 1}
	setup := func(t *testing.T, tokenUnits, wei uint64, simOK bool) (*rpcFake, *EVMChain) {
		f, c := evmFake(t)
		f.result("eth_getBalance", fmt.Sprintf("0x%x", wei))
		f.on("eth_call", func(p json.RawMessage) (any, int) {
			if strings.Contains(string(p), "0x70a08231") {
				return fmt.Sprintf("0x%064x", tokenUnits), 0
			}
			if simOK {
				return "0x" + strings.Repeat("0", 63) + "1", 0
			}
			return "0x" + strings.Repeat("0", 64), 0
		})
		f.result("eth_estimateGas", "0xea60") // 60000
		f.on("eth_getTransactionCount", nonceHandler(7, 7, 7))
		return f, c
	}
	_, c := setup(t, 20_000_000, 1e15, true)
	pre, err := c.Preflight(ctx, evmReq(), key)
	require.NoError(t, err)
	require.Equal(t, uint64(100_000), pre.GasLimit) // 60000 × 1.5 + 10000
	require.Equal(t, "30000000", pre.MaxFeePerGas.String())
	require.Equal(t, uint64(7), pre.NonceFinalized)

	_, c = setup(t, 1, 1e15, true)
	_, err = c.Preflight(ctx, evmReq(), key)
	nr, ok := AsNotReady(err)
	require.True(t, ok)
	require.False(t, nr.Global, "token shortage is asset-specific")

	_, c = setup(t, 20_000_000, 10, true)
	_, err = c.Preflight(ctx, evmReq(), key)
	nr, ok = AsNotReady(err)
	require.True(t, ok)
	require.True(t, nr.Global)
	require.Contains(t, nr.Reason, "ETH")

	_, c = setup(t, 20_000_000, 1e15, false)
	_, err = c.Preflight(ctx, evmReq(), key)
	nr, ok = AsNotReady(err)
	require.True(t, ok)
	require.False(t, nr.Global, "a reverting destination only blocks this request")

	f, c := setup(t, 20_000_000, 1e15, true)
	f.on("eth_getBlockByNumber", func(json.RawMessage) (any, int) {
		return map[string]any{"number": "0x80", "hash": "0x" + strings.Repeat("4", 64), "baseFeePerGas": "0x3b9aca00"}, 0 // 1 gwei
	})
	_, err = c.Preflight(ctx, evmReq(), key)
	nr, ok = AsNotReady(err)
	require.True(t, ok)
	require.Contains(t, nr.Reason, "base fee")
}

func TestEVMCheckWallet(t *testing.T) {
	key := PayerKey{Network: NetworkArbitrum, Address: tSender, KeyVersion: 1}
	cases := []struct {
		name   string
		view   WalletLedgerView
		nonces [3]uint64
		ok     bool
		err    bool
	}{
		{"idle, equal", WalletLedgerView{NextNonce: 7, ExpectedNonce: 7, LiveNonce: -1}, [3]uint64{7, 7, 7}, true, false},
		{"idle, chain ahead", WalletLedgerView{NextNonce: 7, ExpectedNonce: 7, LiveNonce: -1}, [3]uint64{7, 8, 7}, false, false},
		{"idle, chain behind", WalletLedgerView{NextNonce: 7, ExpectedNonce: 7, LiveNonce: -1}, [3]uint64{6, 6, 6}, false, true},
		{"live with attempt, mined", WalletLedgerView{NextNonce: 8, ExpectedNonce: 8, LiveNonce: 7, LiveHasAttempt: true}, [3]uint64{8, 8, 7}, true, false},
		{"live with attempt, above", WalletLedgerView{NextNonce: 8, ExpectedNonce: 8, LiveNonce: 7, LiveHasAttempt: true}, [3]uint64{9, 9, 8}, false, false},
		{"live without attempt, consumed", WalletLedgerView{NextNonce: 8, ExpectedNonce: 8, LiveNonce: 7}, [3]uint64{8, 8, 8}, false, false},
		{"no allocator row", WalletLedgerView{NextNonce: -1, ExpectedNonce: -1, LiveNonce: -1}, [3]uint64{0, 0, 0}, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, c := evmFake(t)
			f.on("eth_getTransactionCount", nonceHandler(tc.nonces[0], tc.nonces[1], tc.nonces[2]))
			ok, _, err := c.CheckWallet(context.Background(), key, tc.view)
			require.Equal(t, tc.err, err != nil, "%v", err)
			require.Equal(t, tc.ok, ok)
		})
	}
}

// ---- Solana ----

func b58t(tag string) string {
	h := sha256.Sum256([]byte("payout-unit/" + tag))
	return base58.Encode(h[:])
}

var (
	tSolPayer = b58t("payer")
	tSolDest  = "9WzDXwBbmkg8ZTbNMqUxvQRAyrZzDsGYdLVL9zYtAWWM"
	tSolSig   = base58.Encode(append(make([]byte, 63), 7))
)

const tSolMint = "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v"

func solReq(t *testing.T) Request {
	ata, err := chain.SolanaATA(tSolDest, tSolMint, chain.SolanaTokenProgram)
	require.NoError(t, err)
	return Request{ID: 5, Network: NetworkSolana, Asset: "USDC", AssetContract: tSolMint, Address: tSolDest, TokenAccount: ata,
		AmountCents: 1500, AmountUnits: 15_000_000}
}

func solFake(t *testing.T) (*rpcFake, *SolanaChain) {
	f, url := newRPCFake(t)
	c, err := NewSolanaChain(chain.RPCOptions{URL: url})
	require.NoError(t, err)
	return f, c
}

func tokenAccountData(t *testing.T, mint, owner string, amount uint64, state byte) string {
	m, err := chain.DecodeSolanaPubkey(mint)
	require.NoError(t, err)
	o, err := chain.DecodeSolanaPubkey(owner)
	require.NoError(t, err)
	d := make([]byte, chain.SolanaTokenAccountLen)
	copy(d[0:32], m)
	copy(d[32:64], o)
	binary.LittleEndian.PutUint64(d[64:72], amount)
	d[108] = state
	return base64.StdEncoding.EncodeToString(d)
}

func accountInfo(data string) map[string]any {
	return map[string]any{"context": map[string]any{"slot": 10}, "value": map[string]any{
		"data": []string{data, "base64"}, "executable": false, "lamports": 2039280, "owner": chain.SolanaTokenProgram}}
}

func TestSolanaPreflight(t *testing.T) {
	ctx := context.Background()
	key := PayerKey{Network: NetworkSolana, Address: tSolPayer, KeyVersion: 1}
	req := solReq(t)
	hotATA, err := chain.SolanaATA(tSolPayer, tSolMint, chain.SolanaTokenProgram)
	require.NoError(t, err)
	run := func(t *testing.T, destState byte, destExists bool, hotUnits, lamports uint64) (*Preflight, error) {
		f, c := solFake(t)
		f.on("getAccountInfo", func(p json.RawMessage) (any, int) {
			var args []any
			_ = json.Unmarshal(p, &args)
			switch args[0] {
			case req.TokenAccount:
				if !destExists {
					return map[string]any{"context": map[string]any{"slot": 10}, "value": nil}, 0
				}
				return accountInfo(tokenAccountData(t, tSolMint, tSolDest, 0, destState)), 0
			case hotATA:
				return accountInfo(tokenAccountData(t, tSolMint, tSolPayer, hotUnits, 1)), 0
			}
			return nil, 500
		})
		f.result("getBalance", map[string]any{"context": map[string]any{"slot": 10}, "value": lamports})
		f.result("getRecentPrioritizationFees", []map[string]any{{"slot": 1, "prioritizationFee": 0}, {"slot": 2, "prioritizationFee": 5000}})
		return c.Preflight(ctx, req, key)
	}
	pre, err := run(t, 1, true, 20_000_000, 1e9)
	require.NoError(t, err)
	require.Equal(t, hotATA, pre.SourceTokenAcct)
	require.Equal(t, uint64(5000), pre.ComputeUnitPrice)

	for _, tc := range []struct {
		name            string
		state           byte
		exists          bool
		units, lamports uint64
		global          bool
		reasonContains  string
	}{
		{"destination ATA missing", 1, false, 20_000_000, 1e9, false, "does not exist"},
		{"destination ATA frozen", 2, true, 20_000_000, 1e9, false, "frozen"},
		{"hot wallet token short", 1, true, 1, 1e9, false, "balance"},
		{"hot wallet SOL short", 1, true, 20_000_000, 1000, true, "SOL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := run(t, tc.state, tc.exists, tc.units, tc.lamports)
			nr, ok := AsNotReady(err)
			require.True(t, ok, "%v", err)
			require.Equal(t, tc.global, nr.Global)
			require.Contains(t, nr.Reason, tc.reasonContains)
		})
	}
}

func solTxResult(t *testing.T, req Request, errJSON any, hotDelta, destDelta int64, extra bool) map[string]any {
	hotATA, err := chain.SolanaATA(tSolPayer, tSolMint, chain.SolanaTokenProgram)
	require.NoError(t, err)
	keys := []map[string]any{{"pubkey": tSolPayer, "signer": true}, {"pubkey": hotATA}, {"pubkey": req.TokenAccount}, {"pubkey": tSolMint}, {"pubkey": b58t("other")}}
	bal := func(idx int, owner string, amt int64) map[string]any {
		return map[string]any{"accountIndex": idx, "mint": tSolMint, "owner": owner, "programId": chain.SolanaTokenProgram,
			"uiTokenAmount": map[string]any{"amount": fmt.Sprint(amt)}}
	}
	pre := []map[string]any{bal(1, tSolPayer, 100_000_000), bal(2, tSolDest, 5)}
	post := []map[string]any{bal(1, tSolPayer, 100_000_000+hotDelta), bal(2, tSolDest, 5+destDelta)}
	if extra {
		pre = append(pre, bal(4, b58t("x"), 10))
		post = append(post, bal(4, b58t("x"), 11))
	}
	return map[string]any{"slot": 77, "meta": map[string]any{"err": errJSON, "fee": 5050, "preTokenBalances": pre, "postTokenBalances": post},
		"transaction": map[string]any{"signatures": []string{tSolSig}, "message": map[string]any{"accountKeys": keys}}}
}

func TestSolanaOutcome(t *testing.T) {
	ctx := context.Background()
	req := solReq(t)
	intent := Intent{Sender: tSolPayer, EVMNonce: -1}
	att := Attempt{TxID: tSolSig, SolanaLastValidBlock: 1000}
	finalized := map[string]any{"context": map[string]any{"slot": 1}, "value": []any{map[string]any{"slot": 77, "err": nil, "confirmationStatus": "finalized"}}}
	finalizedErr := map[string]any{"context": map[string]any{"slot": 1}, "value": []any{map[string]any{"slot": 77, "err": map[string]any{"InstructionError": []any{2, "Custom"}}, "confirmationStatus": "finalized"}}}
	otherSlot := map[string]any{"context": map[string]any{"slot": 1}, "value": []any{map[string]any{"slot": 78, "err": nil, "confirmationStatus": "finalized"}}}
	notFound := map[string]any{"context": map[string]any{"slot": 1}, "value": []any{nil}}
	cases := []struct {
		name     string
		statuses []any // successive getSignatureStatuses results
		height   uint64
		tx       any
		want     OutcomeKind
		rebcast  bool
	}{
		{"unknown, blockhash valid", []any{notFound}, 999, nil, OutcomeNotFinal, true},
		{"unknown after expiry", []any{notFound, notFound}, 1001, nil, OutcomeExpiredUnknown, false},
		{"found on the re-check after expiry", []any{notFound, finalized}, 1001, solTxResult(t, req, nil, -15_000_000, 15_000_000, false), OutcomeFinalExact, false},
		{"confirmed only", []any{map[string]any{"context": map[string]any{"slot": 1}, "value": []any{map[string]any{"slot": 77, "err": nil, "confirmationStatus": "confirmed"}}}}, 0, nil, OutcomeNotFinal, false},
		{"final failed", []any{finalizedErr}, 0, solTxResult(t, req, map[string]any{"InstructionError": []any{2, "Custom"}}, 0, 0, false), OutcomeFinalFailed, false},
		{"status ok but tx failed (contradiction)", []any{finalized}, 0, solTxResult(t, req, map[string]any{"InstructionError": []any{2, "Custom"}}, 0, 0, false), OutcomeInsufficient, false},
		{"status failed but tx ok (contradiction)", []any{finalizedErr}, 0, solTxResult(t, req, nil, -15_000_000, 15_000_000, false), OutcomeInsufficient, false},
		{"status slot differs", []any{otherSlot}, 0, solTxResult(t, req, nil, -15_000_000, 15_000_000, false), OutcomeInsufficient, false},
		{"status and tx carry different errors", []any{finalizedErr}, 0, solTxResult(t, req, map[string]any{"InstructionError": []any{2, "Other"}}, 0, 0, false), OutcomeInsufficient, false},
		{"failed but tokens moved (contradiction, never refund)", []any{finalizedErr}, 0, solTxResult(t, req, map[string]any{"InstructionError": []any{2, "Custom"}}, -15_000_000, 15_000_000, false), OutcomeInsufficient, false},
		{"unknown after expiry but in the finalized ledger", []any{notFound, notFound}, 1001, solTxResult(t, req, nil, -15_000_000, 15_000_000, false), OutcomeFinalExact, false},
		{"final exact", []any{finalized}, 0, solTxResult(t, req, nil, -15_000_000, 15_000_000, false), OutcomeFinalExact, false},
		{"amount differs", []any{finalized}, 0, solTxResult(t, req, nil, -15_000_001, 15_000_001, false), OutcomeFinalAnomalous, false},
		{"another account changed", []any{finalized}, 0, solTxResult(t, req, nil, -15_000_000, 15_000_000, true), OutcomeFinalAnomalous, false},
		{"finalized but tx unavailable", []any{finalized}, 0, nil, OutcomeInsufficient, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, c := solFake(t)
			n := 0
			f.on("getSignatureStatuses", func(json.RawMessage) (any, int) {
				r := tc.statuses[n]
				if n < len(tc.statuses)-1 {
					n++
				}
				return r, 0
			})
			f.result("getBlockHeight", tc.height)
			f.result("getTransaction", tc.tx)
			out, err := c.Outcome(ctx, req, intent, att)
			require.NoError(t, err)
			require.Equal(t, tc.want, out.Kind, out.Reason)
			require.Equal(t, tc.rebcast, out.Rebroadcast)
			if tc.want == OutcomeFinalExact || tc.want == OutcomeFinalFailed {
				require.Equal(t, "5050", out.Fee.String())
			}
			if tc.want == OutcomeInsufficient && tc.tx != nil {
				require.True(t, out.Review, "contradictory evidence goes to review")
			}
		})
	}
}

func TestSolanaCheckWallet(t *testing.T) {
	ctx := context.Background()
	key := PayerKey{Network: NetworkSolana, Address: tSolPayer, KeyVersion: 1}
	known, incoming, unknown := b58t("known")+"1", b58t("incoming")+"2", b58t("unknown")+"3"
	f, c := solFake(t)
	f.on("getSignaturesForAddress", func(json.RawMessage) (any, int) {
		return []map[string]any{{"signature": unknown}, {"signature": incoming}, {"signature": known}}, 0
	})
	f.on("getTransaction", func(p json.RawMessage) (any, int) {
		var args []any
		_ = json.Unmarshal(p, &args)
		signer := args[0] == unknown
		return map[string]any{"slot": 1, "meta": map[string]any{"err": nil, "fee": 5000, "preTokenBalances": []any{}, "postTokenBalances": []any{}},
			"transaction": map[string]any{"signatures": []string{fmt.Sprint(args[0])},
				"message": map[string]any{"accountKeys": []map[string]any{{"pubkey": b58t("funder"), "signer": true}, {"pubkey": tSolPayer, "signer": signer}}}}}, 0
	})
	ok, reason, err := c.CheckWallet(ctx, key, WalletLedgerView{KnownTxIDs: map[string]bool{known: true}})
	require.NoError(t, err)
	require.False(t, ok)
	require.Contains(t, reason, unknown)

	// Once the unknown one is a known attempt, the incoming one is cached
	// and only newer signatures are fetched afterwards.
	ok, _, err = c.CheckWallet(ctx, key, WalletLedgerView{KnownTxIDs: map[string]bool{known: true, unknown: true}})
	require.NoError(t, err)
	require.True(t, ok)
	before := f.count("getTransaction")
	ok, _, err = c.CheckWallet(ctx, key, WalletLedgerView{KnownTxIDs: map[string]bool{known: true, unknown: true}})
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, before, f.count("getTransaction"))
}

// ---- notifier ----

type recSender struct {
	msgs []string
	err  error
}

func (r *recSender) Send(_ context.Context, text string) error {
	r.msgs = append(r.msgs, text)
	return r.err
}

func TestNotifierDedupe(t *testing.T) {
	s := &recSender{err: errors.New("down")}
	n := NewNotifier(s, nil)
	now := n.now()
	n.now = func() time.Time { return now }
	ctx := context.Background()
	n.Alert(ctx, AlertLowFunds, "arbitrum-one", "low")
	n.Alert(ctx, AlertLowFunds, "arbitrum-one", "low again")
	n.Alert(ctx, AlertLowFunds, "solana-mainnet", "low")
	n.Event(ctx, NoticePaid, 1, "paid 1")
	n.Event(ctx, NoticePaid, 1, "paid 1 again")
	require.Equal(t, []string{"low", "low", "paid 1"}, s.msgs, "at most one alert per (kind, network) per hour")
	n.Alert(ctx, AlertFrozen, "arbitrum-one", "frozen")
	require.Len(t, s.msgs, 4)
	n.now = func() time.Time { return now.Add(AlertInterval) }
	n.Alert(ctx, AlertLowFunds, "arbitrum-one", "low after an hour")
	require.Len(t, s.msgs, 5)
	require.Equal(t, "#3 arbitrum-one USDC 12.34 → 0x5aAe…eAed", RequestLine(3, "arbitrum-one", "USDC", 1234, "0x5aAeb6053F3E94C9b9A09f33669435E7Ef1BeAed"))
}

func TestTelegramErrorsNeverIncludeToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		_, _ = w.Write([]byte(`{"ok":false,"description":"Unauthorized ` + r.URL.Path + `"}`))
	}))
	defer srv.Close()
	token := "12345:" + "TESTTOKEN" + "abcdef"
	err := NewTelegramSender(token, "-100", nil, srv.URL).Send(context.Background(), "hi")
	require.Error(t, err)
	require.NotContains(t, err.Error(), "TESTTOKEN")
	err = NewTelegramSender(token, "-100", nil, "http://127.0.0.1:1").Send(context.Background(), "hi")
	require.Error(t, err)
	require.NotContains(t, err.Error(), "TESTTOKEN")
}

func TestSolanaMaxFee(t *testing.T) {
	require.Equal(t, big.NewInt(17_000), SolanaMaxTxFeeLamports(SolanaComputeUnitLimit, SolanaMaxCUPrice))
	require.Equal(t, 0, EVMMaxTxFeeWei.Cmp(big.NewInt(100_000_000_000_000)))
}

func TestSolanaStatusWithoutErrFieldIsAnError(t *testing.T) {
	f, c := solFake(t)
	f.result("getSignatureStatuses", map[string]any{"context": map[string]any{"slot": 1},
		"value": []any{map[string]any{"slot": 77, "confirmationStatus": "finalized"}}})
	_, err := c.Outcome(context.Background(), solReq(t), Intent{Sender: tSolPayer, EVMNonce: -1}, Attempt{TxID: tSolSig, SolanaLastValidBlock: 1000})
	require.Error(t, err)
}

func TestSolanaIncompleteTransactionGoesToReview(t *testing.T) {
	ctx := context.Background()
	finalized := map[string]any{"context": map[string]any{"slot": 1}, "value": []any{map[string]any{"slot": 77, "err": nil, "confirmationStatus": "finalized"}}}
	notFound := map[string]any{"context": map[string]any{"slot": 1}, "value": []any{nil}}
	strip := func(field string) map[string]any {
		tx := solTxResult(t, solReq(t), nil, -15_000_000, 15_000_000, false)
		meta, ok := tx["meta"].(map[string]any)
		require.True(t, ok)
		switch field {
		case "slot":
			delete(tx, "slot")
		case "slot0":
			tx["slot"] = 0
		default:
			delete(meta, field)
		}
		return tx
	}
	for _, field := range []string{"slot", "slot0", "err", "fee", "preTokenBalances", "postTokenBalances"} {
		for _, late := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/late=%v", field, late), func(t *testing.T) {
				f, c := solFake(t)
				if late {
					f.result("getSignatureStatuses", notFound)
					f.result("getBlockHeight", 1001)
				} else {
					f.result("getSignatureStatuses", finalized)
				}
				f.result("getTransaction", strip(field))
				out, err := c.Outcome(ctx, solReq(t), Intent{Sender: tSolPayer, EVMNonce: -1}, Attempt{TxID: tSolSig, SolanaLastValidBlock: 1000})
				require.NoError(t, err, "an incomplete detail is evidence for review, not a retry")
				require.Equal(t, OutcomeInsufficient, out.Kind, out.Reason)
				require.True(t, out.Review)
			})
		}
	}
	// RPC unavailable stays a retryable error.
	f, c := solFake(t)
	f.result("getSignatureStatuses", finalized)
	f.on("getTransaction", func(json.RawMessage) (any, int) { return nil, 503 })
	_, err := c.Outcome(ctx, solReq(t), Intent{Sender: tSolPayer, EVMNonce: -1}, Attempt{TxID: tSolSig, SolanaLastValidBlock: 1000})
	var ce *chain.RPCCallError
	require.ErrorAs(t, err, &ce)
}

func TestFrozenCodePriority(t *testing.T) {
	require.Equal(t, FreezeDBRegressed, FrozenCode([]string{FreezeOperator, FreezeWalletHistory, FreezeDBRegressed}))
	require.Equal(t, FreezeWalletHistory, FrozenCode([]string{FreezeOperator, FreezeWalletHistory}))
	require.Equal(t, FreezeOperator, FrozenCode([]string{FreezeOperator}))
	require.Equal(t, "unknown", FrozenCode(nil))
	require.Equal(t, FreezeOperator, freezeCodeOf("operator: notes mention database_regressed: earlier"))
	require.Equal(t, "unknown", freezeCodeOf("something else"))
}

func TestSolanaLateLedgerLookupSettlesOnlyExactSuccess(t *testing.T) {
	ctx := context.Background()
	req := solReq(t)
	intent := Intent{Sender: tSolPayer, EVMNonce: -1}
	att := Attempt{TxID: tSolSig, SolanaLastValidBlock: 1000}
	notFound := map[string]any{"context": map[string]any{"slot": 1}, "value": []any{nil}}
	ok := solTxResult(t, req, nil, -15_000_000, 15_000_000, false)
	failed := solTxResult(t, req, map[string]any{"InstructionError": []any{2, "Custom"}}, 0, 0, false)
	noFee := solTxResult(t, req, nil, -15_000_000, 15_000_000, false)
	m, _ := noFee["meta"].(map[string]any)
	delete(m, "fee")
	other := solTxResult(t, req, nil, -15_000_000, 15_000_000, false)
	other["slot"] = 78
	cases := []struct {
		name  string
		reads []any // successive getTransaction results
		want  OutcomeKind
	}{
		{"exact success, both reads agree", []any{ok, ok}, OutcomeFinalExact},
		{"failed (never refunded from a late lookup)", []any{failed, failed}, OutcomeInsufficient},
		{"reads disagree", []any{ok, other}, OutcomeInsufficient},
		{"second read missing", []any{ok, nil}, OutcomeInsufficient},
		{"fee missing", []any{noFee, noFee}, OutcomeInsufficient},
		{"success with token movement elsewhere", []any{solTxResult(t, req, nil, -15_000_000, 15_000_000, true), solTxResult(t, req, nil, -15_000_000, 15_000_000, true)}, OutcomeInsufficient},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, c := solFake(t)
			f.result("getSignatureStatuses", notFound)
			f.result("getBlockHeight", 1001)
			n := 0
			f.on("getTransaction", func(json.RawMessage) (any, int) {
				r := tc.reads[n]
				if n < len(tc.reads)-1 {
					n++
				}
				return r, 0
			})
			out, err := c.Outcome(ctx, req, intent, att)
			require.NoError(t, err)
			require.Equal(t, tc.want, out.Kind, out.Reason)
			if tc.want == OutcomeInsufficient {
				require.True(t, out.Review)
			}
		})
	}
}

func TestSolanaErrFalseIsNotAFailure(t *testing.T) {
	f, c := solFake(t)
	f.result("getSignatureStatuses", map[string]any{"context": map[string]any{"slot": 1},
		"value": []any{map[string]any{"slot": 77, "err": false, "confirmationStatus": "finalized"}}})
	f.result("getTransaction", solTxResult(t, solReq(t), false, 0, 0, false))
	out, err := c.Outcome(context.Background(), solReq(t), Intent{Sender: tSolPayer, EVMNonce: -1}, Attempt{TxID: tSolSig, SolanaLastValidBlock: 1000})
	require.NoError(t, err)
	require.Equal(t, OutcomeInsufficient, out.Kind)
	require.True(t, out.Review)
}

func TestSolanaLateLookupMalformedFirstReadNeedsNoSecondRead(t *testing.T) {
	f, c := solFake(t)
	f.result("getSignatureStatuses", map[string]any{"context": map[string]any{"slot": 1}, "value": []any{nil}})
	f.result("getBlockHeight", 1001)
	malformed := solTxResult(t, solReq(t), nil, -15_000_000, 15_000_000, false)
	delete(malformed, "slot")
	n := 0
	f.on("getTransaction", func(json.RawMessage) (any, int) {
		n++
		if n == 1 {
			return malformed, 0
		}
		return nil, 504 // the second read would time out
	})
	out, err := c.Outcome(context.Background(), solReq(t), Intent{Sender: tSolPayer, EVMNonce: -1}, Attempt{TxID: tSolSig, SolanaLastValidBlock: 1000})
	require.NoError(t, err)
	require.Equal(t, OutcomeInsufficient, out.Kind)
	require.True(t, out.Review, "review (and the refund block) without waiting for the second read")
	require.Equal(t, 1, n)
}

func TestSolanaLateLookupExtraMovementNeedsNoSecondRead(t *testing.T) {
	f, c := solFake(t)
	f.result("getSignatureStatuses", map[string]any{"context": map[string]any{"slot": 1}, "value": []any{nil}})
	f.result("getBlockHeight", 1001)
	extra := solTxResult(t, solReq(t), nil, -15_000_000, 15_000_000, true)
	n := 0
	f.on("getTransaction", func(json.RawMessage) (any, int) {
		n++
		if n == 1 {
			return extra, 0
		}
		return nil, 504
	})
	out, err := c.Outcome(context.Background(), solReq(t), Intent{Sender: tSolPayer, EVMNonce: -1}, Attempt{TxID: tSolSig, SolanaLastValidBlock: 1000})
	require.NoError(t, err)
	require.Equal(t, OutcomeInsufficient, out.Kind)
	require.True(t, out.Review, "review and the refund block without a second read")
	require.Equal(t, 1, n)
}
