package payout

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/chain"
)

const tSolUSDT = "Es9vMFrzaCERmJfrF4H2FYD4KCoNkY11McCe8BenwNYB"

func TestFormatUnits(t *testing.T) {
	for _, tc := range []struct {
		v              int64
		decimals, show int
		want           string
	}{
		{99_300_000, 6, 2, "99.30"},
		{49_999_999, 6, 2, "49.99"}, // truncated, never rounded up past a threshold
		{50_000_000, 6, 2, "50.00"},
		{0, 6, 2, "0.00"},
		{5_000, 6, 2, "0.00"},
		{49_000_000, 9, 4, "0.0490"},
		{5_000_000, 9, 4, "0.0050"},
		{4_999_999, 9, 4, "0.0049"},
		{1, 0, 2, "1"},
		{-1_500_000, 6, 2, "-1.50"},
	} {
		require.Equal(t, tc.want, FormatUnits(big.NewInt(tc.v), tc.decimals, tc.show), "%d/%d/%d", tc.v, tc.decimals, tc.show)
	}
	require.Equal(t, "0.0003", FormatUnits(big.NewInt(300_000_000_000_000), 18, 4))
	require.Equal(t, "?", FormatUnits(nil, 6, 2))
}

func TestSolanaBalances(t *testing.T) {
	ctx := context.Background()
	key := PayerKey{Network: NetworkSolana, Address: tSolPayer, KeyVersion: 1}
	hotATA, err := chain.SolanaATA(tSolPayer, tSolUSDT, chain.SolanaTokenProgram)
	require.NoError(t, err)
	run := func(t *testing.T, ata func() (any, int), lamports func() (any, int)) (WalletBalances, error) {
		f, c := solFake(t)
		f.on("getAccountInfo", func(p json.RawMessage) (any, int) {
			var args []any
			_ = json.Unmarshal(p, &args)
			if args[0] != hotATA {
				t.Errorf("read %v, want the hot wallet's canonical USDT account", args[0])
				return nil, 500
			}
			return ata()
		})
		f.on("getBalance", func(json.RawMessage) (any, int) { return lamports() })
		return c.Balances(ctx, key, "USDT")
	}
	sol := func(v uint64) func() (any, int) {
		return func() (any, int) { return map[string]any{"context": map[string]any{"slot": 10}, "value": v}, 0 }
	}

	b, err := run(t, func() (any, int) { return accountInfo(tokenAccountData(t, tSolUSDT, tSolPayer, 99_300_000, 1)), 0 }, sol(49_000_000))
	require.NoError(t, err)
	require.Equal(t, "99300000", b.Token.String())
	require.Equal(t, "49000000", b.Native.String())
	require.Empty(t, b.TokenNote)

	b, err = run(t, func() (any, int) { return map[string]any{"context": map[string]any{"slot": 10}, "value": nil}, 0 }, sol(1))
	require.NoError(t, err)
	require.Nil(t, b.Token)
	require.Contains(t, b.TokenNote, "does not exist")
	require.Equal(t, "1", b.Native.String())

	b, err = run(t, func() (any, int) { return accountInfo(tokenAccountData(t, tSolUSDT, tSolPayer, 5, 2)), 0 }, sol(1))
	require.NoError(t, err)
	require.Nil(t, b.Token)
	require.Contains(t, b.TokenNote, "frozen")

	_, err = run(t, func() (any, int) { return nil, 500 }, sol(1))
	require.Error(t, err)
	_, err = run(t, func() (any, int) { return accountInfo(tokenAccountData(t, tSolUSDT, tSolPayer, 5, 1)), 0 }, func() (any, int) { return nil, 500 })
	require.Error(t, err)

	_, c := solFake(t)
	_, err = c.Balances(ctx, key, "DOGE")
	require.ErrorContains(t, err, "not whitelisted")
}

func TestEVMBalances(t *testing.T) {
	ctx := context.Background()
	key := PayerKey{Network: NetworkArbitrum, Address: tSender, KeyVersion: 1}
	f, c := evmFake(t)
	f.result("eth_getBalance", fmt.Sprintf("0x%x", uint64(300_000_000_000_000)))
	f.on("eth_call", func(p json.RawMessage) (any, int) {
		if !strings.Contains(string(p), "0x70a08231") || !strings.Contains(strings.ToLower(string(p)), "0xfd086bc7cd5c481dcc9c85ebe478a1c0b69fcbb9") {
			t.Errorf("unexpected eth_call %s", p)
		}
		return fmt.Sprintf("0x%064x", 12_340_000), 0
	})
	b, err := c.Balances(ctx, key, "USDT")
	require.NoError(t, err)
	require.Equal(t, "12340000", b.Token.String())
	require.Equal(t, "300000000000000", b.Native.String())

	f.on("eth_getBalance", func(json.RawMessage) (any, int) { return nil, 500 })
	_, err = c.Balances(ctx, key, "USDT")
	require.Error(t, err)
}

// ---- engine idle check (no store: checkBalances never touches it) ----

type balanceStub struct {
	Chain // nil: only Network and Balances are called
	mu    sync.Mutex
	calls int
	b     WalletBalances
	err   error
}

func (s *balanceStub) Network() string { return NetworkSolana }

func (s *balanceStub) Balances(context.Context, PayerKey, string) (WalletBalances, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	return s.b, s.err
}

func (s *balanceStub) set(b WalletBalances, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.b, s.err = b, err
}

type captureSender struct {
	mu   sync.Mutex
	msgs []string
}

func (c *captureSender) Send(_ context.Context, text string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.msgs = append(c.msgs, text)
	return nil
}

func (c *captureSender) all() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.msgs...)
}

func TestEngineIdleBalanceCheck(t *testing.T) {
	ctx := context.Background()
	clock := time.Date(2026, 12, 6, 8, 0, 0, 0, time.UTC)
	now := func() time.Time { return clock }
	var logs []string
	logf := func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }
	stub := &balanceStub{b: WalletBalances{Token: big.NewInt(99_300_000), Native: big.NewInt(49_000_000)}}
	sender := &captureSender{}
	n := NewNotifier(sender, nil)
	n.now = now
	e := NewEngine(nil, n, Config{Logf: logf}, map[string]NetworkSetup{NetworkSolana: {Chain: stub, FeeAsset: "SOL",
		LowToken: big.NewInt(50_000_000), LowNative: big.NewInt(5_000_000), BalanceAsset: "USDT"}})
	e.now = now
	require.Len(t, e.nets, 1)
	ns, key := e.nets[0], PayerKey{Network: NetworkSolana, Address: tSolPayer, KeyVersion: 1}
	step := func(d time.Duration) {
		clock = clock.Add(d)
		e.checkBalances(ctx, ns, key)
	}

	// Start: read at once, logged, nothing low.
	step(0)
	require.Equal(t, 1, stub.calls)
	require.Contains(t, logs[len(logs)-1], "hot wallet balance: USDT 99.30 (alert below 50.00), SOL 0.0490 (alert below 0.0050)")
	require.Empty(t, sender.all())

	// Hourly, not per poll.
	step(59 * time.Minute)
	require.Equal(t, 1, stub.calls)
	step(time.Minute)
	require.Equal(t, 2, stub.calls)

	// Below the token threshold: one alert with readable amounts.
	stub.set(WalletBalances{Token: big.NewInt(49_990_000), Native: big.NewInt(49_000_000)}, nil)
	step(time.Hour)
	require.Equal(t, 3, stub.calls)
	msgs := sender.all()
	require.Len(t, msgs, 1)
	require.Equal(t, "Payout hot wallet on solana-mainnet is low: USDT 49.99 (alert below 50.00), SOL 0.0490 (alert below 0.0050); top up manually", msgs[0])

	// A failed read: logged, no alert, retried after BalanceRetry.
	stub.set(WalletBalances{}, errors.New("rpc down"))
	step(time.Hour)
	require.Equal(t, 4, stub.calls)
	require.Contains(t, logs[len(logs)-1], "hot wallet balance read failed: rpc down")
	step(BalanceRetry - time.Second)
	require.Equal(t, 4, stub.calls)
	step(time.Second)
	require.Equal(t, 5, stub.calls)
	require.Len(t, sender.all(), 1)

	// SOL low: alert (one per hour per scope).
	stub.set(WalletBalances{Token: big.NewInt(99_000_000), Native: big.NewInt(4_000_000)}, nil)
	step(time.Hour)
	msgs = sender.all()
	require.Len(t, msgs, 2)
	require.Contains(t, msgs[1], "is low: USDT 99.00 (alert below 50.00), SOL 0.0040 (alert below 0.0050); top up manually")

	// A missing token account: re-read after BalanceRetry, alerted only
	// when the second read agrees, with a check-the-account action.
	stub.set(WalletBalances{TokenNote: "token account does not exist", Native: big.NewInt(49_000_000)}, nil)
	step(time.Hour)
	require.Len(t, sender.all(), 2)
	require.Contains(t, logs[len(logs)-1], "USDT unusable (token account does not exist)")
	require.Contains(t, logs[len(logs)-1], "re-checking the token account")
	calls := stub.calls
	step(BalanceRetry - time.Second)
	require.Equal(t, calls, stub.calls)
	step(time.Second)
	msgs = sender.all()
	require.Len(t, msgs, 3)
	require.Equal(t, "Payout hot wallet on solana-mainnet needs attention: USDT unusable (token account does not exist) (alert below 50.00), SOL 0.0490 (alert below 0.0050); check the hot wallet's USDT token account (a top-up alone may not fix it)", msgs[2])
	// Back to normal resets the streak: the next missing read waits again.
	stub.set(WalletBalances{Token: big.NewInt(99_000_000), Native: big.NewInt(49_000_000)}, nil)
	step(time.Hour)
	stub.set(WalletBalances{TokenNote: "token account is frozen", Native: big.NewInt(1)}, nil)
	step(2 * time.Hour)
	msgs = sender.all()
	require.Len(t, msgs, 4, "the first unusable read still alerts a low fee coin")
	require.Contains(t, msgs[3], "is low: USDT ? (alert below 50.00), SOL 0.0000 (alert below 0.0050); top up manually")

	// Unknown amounts without a note never alert.
	stub.set(WalletBalances{}, nil)
	step(2 * time.Hour)
	require.Len(t, sender.all(), 4)
	require.Contains(t, logs[len(logs)-1], "USDT ? (alert below 50.00), SOL ? (alert below 0.0050)")

	// No asset configured: never read.
	ns.BalanceAsset = ""
	calls = stub.calls
	step(2 * time.Hour)
	require.Equal(t, calls, stub.calls)
}

func TestLowFundsPreflightPathUsesReadableAmounts(t *testing.T) {
	sender := &captureSender{}
	e := NewEngine(nil, NewNotifier(sender, nil), Config{}, map[string]NetworkSetup{NetworkArbitrum: {Chain: &balanceStub{}, FeeAsset: "ETH",
		LowToken: big.NewInt(50_000_000), LowNative: big.NewInt(300_000_000_000_000)}})
	ns := e.nets[0]
	e.lowFunds(context.Background(), ns, "USDC", big.NewInt(60_000_000), "", big.NewInt(100_000_000_000_000))
	msgs := sender.all()
	require.Len(t, msgs, 1)
	require.Equal(t, "Payout hot wallet on arbitrum-one is low: USDC 60.00 (alert below 50.00), ETH 0.0001 (alert below 0.0003); top up manually", msgs[0])
}
