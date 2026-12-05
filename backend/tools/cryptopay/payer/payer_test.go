package payer

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/mr-tron/base58"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/chain"
	"github.com/Wei-Shaw/sub2api/internal/payout"
)

// Test keys are derived at run time from split, obviously fake seeds (no
// key literal in the repository).
func testSecret(tag string) []byte {
	h := sha256.Sum256([]byte("payer-unit-test-" + "not-a-real-" + "key/" + tag))
	return h[:]
}

func writeSecret(t *testing.T, content string, mode os.FileMode) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
	return p
}

func testEVMKey(t *testing.T, tag string) *EVMKey {
	t.Helper()
	k, err := LoadEVMKey(writeSecret(t, hex.EncodeToString(testSecret(tag))+"\n", 0o400))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func testSolanaKey(t *testing.T, tag string) *SolanaKey {
	t.Helper()
	k, err := LoadSolanaKey(writeSecret(t, hex.EncodeToString(testSecret(tag)), 0o600))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestSecretFileChecks(t *testing.T) {
	secret := hex.EncodeToString(testSecret("evm"))
	for _, mode := range []os.FileMode{0o644, 0o640, 0o604, 0o700} {
		if _, err := LoadEVMKey(writeSecret(t, secret, mode)); err == nil || !strings.Contains(err.Error(), "mode") {
			t.Fatalf("mode %o accepted: %v", mode, err)
		}
	}
	good := writeSecret(t, secret, 0o400)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(good, link); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadEVMKey(link); err == nil {
		t.Fatal("symlink accepted")
	}
	if _, err := LoadEVMKey(filepath.Dir(good)); err == nil {
		t.Fatal("directory accepted")
	}
	// Errors never echo the content.
	bad := "zz" + secret[2:]
	_, err := LoadEVMKey(writeSecret(t, bad, 0o400))
	if err == nil || strings.Contains(err.Error(), secret[2:10]) || strings.Contains(err.Error(), "'z'") {
		t.Fatalf("bad hex error leaks content: %v", err)
	}
	k, err := LoadEVMKey(good)
	if err != nil {
		t.Fatal(err)
	}
	priv, _ := crypto.ToECDSA(testSecret("evm"))
	if k.Address() != strings.ToLower(crypto.PubkeyToAddress(priv.PublicKey).Hex()) {
		t.Fatal("address mismatch")
	}
	for _, s := range []string{fmt.Sprint(k), fmt.Sprintf("%v %+v %#v %s", k, k, k, k), fmt.Sprint(*k)} {
		if strings.Contains(s, secret[:16]) {
			t.Fatalf("key printed: %s", s)
		}
	}
	sk := testSolanaKey(t, "sol")
	solHex := hex.EncodeToString(testSecret("sol"))[:16]
	for _, out := range []string{fmt.Sprintf("%v %+v %#v %s %x %q", sk, sk, sk, sk, sk, sk),
		fmt.Sprintf("%v %+v %#v %s %x %q", *sk, *sk, *sk, *sk, *sk, *sk), fmt.Sprint([]any{*sk, sk})} {
		if strings.Contains(out, solHex) || strings.Contains(out, "priv") || !strings.Contains(out, "redacted") {
			t.Fatalf("solana key printed: %s", out)
		}
	}
	ek := *k
	for _, out := range []string{fmt.Sprintf("%v %+v %#v %x %d", ek, ek, ek, ek, ek), fmt.Sprint(struct{ K EVMKey }{ek})} {
		if strings.Contains(out, secret[:16]) || !strings.Contains(out, "redacted") {
			t.Fatalf("EVM key printed: %s", out)
		}
	}
	if sk.Address() != base58.Encode(ed25519.NewKeyFromSeed(testSecret("sol"))[ed25519.SeedSize:]) {
		t.Fatal("solana address mismatch")
	}
}

func TestKeygen(t *testing.T) {
	dir := t.TempDir()
	for _, network := range []string{payout.NetworkArbitrum, payout.NetworkSolana} {
		p := filepath.Join(dir, network+".key")
		addr, err := Keygen(network, p)
		if err != nil {
			t.Fatal(err)
		}
		st, err := os.Stat(p)
		if err != nil || st.Mode().Perm() != 0o400 {
			t.Fatalf("mode %v %v", st.Mode(), err)
		}
		if _, err := Keygen(network, p); err == nil {
			t.Fatal("overwrite allowed")
		}
		data, _ := os.ReadFile(p)
		if strings.Contains(addr, strings.TrimSpace(string(data))) {
			t.Fatal("address contains the secret")
		}
	}
	if _, err := Keygen("ethereum", filepath.Join(dir, "x")); err == nil {
		t.Fatal("unknown network accepted")
	}
}

// ---- EVM sign / verify ----

const (
	usdcArb = "0xaf88d065e77c8cc2239327c5edb3a432268e5831"
	usdtArb = "0xfd086bc7cd5c481dcc9c85ebe478a1c0b69fcbb9"
	dest    = "0x5aaeb6053f3e94c9b9a09f33669435e7ef1beaed"
)

func evmPlan(sender string) payout.TxPlan {
	return payout.TxPlan{Network: payout.NetworkArbitrum, RequestID: 1, Sender: sender, Contract: usdcArb, Recipient: dest,
		AmountUnits: 12_340_000, ChainID: payout.ArbitrumChainID, Nonce: 7, GasLimit: 100_000,
		MaxFeePerGas: big.NewInt(30_000_000), MaxPriorityFeePerGas: big.NewInt(0)}
}

func TestEVMSignVerify(t *testing.T) {
	k := testEVMKey(t, "evm")
	s := NewEVMSigner(k, 1)
	plan := evmPlan(k.Address())
	raw, err := s.Sign(plan)
	if err != nil {
		t.Fatal(err)
	}
	v, err := EVMVerifier{}.Verify(raw, plan)
	if err != nil {
		t.Fatal(err)
	}
	var tx types.Transaction
	if err := tx.UnmarshalBinary(raw); err != nil || v.TxID != strings.ToLower(tx.Hash().Hex()) {
		t.Fatalf("tx id %s vs %s (%v)", v.TxID, tx.Hash().Hex(), err)
	}
	if v.MaxFeeNative.String() != "3000000000000" {
		t.Fatalf("max fee %s", v.MaxFeeNative)
	}
	// Stored-bytes re-verification (fee fields unset) also passes.
	stored := plan
	stored.MaxFeePerGas, stored.MaxPriorityFeePerGas, stored.GasLimit = nil, nil, 0
	if _, err := (EVMVerifier{}).Verify(raw, stored); err != nil {
		t.Fatal(err)
	}
}

// signRaw signs an arbitrary dynamic-fee tx (for vectors the signer refuses to build).
func signRaw(t *testing.T, key []byte, chainID int64, nonce uint64, to string, value *big.Int, data []byte, gas uint64, maxFee *big.Int) []byte {
	t.Helper()
	priv, err := crypto.ToECDSA(key)
	if err != nil {
		t.Fatal(err)
	}
	addr := common.HexToAddress(to)
	tx := types.NewTx(&types.DynamicFeeTx{ChainID: big.NewInt(chainID), Nonce: nonce, GasTipCap: big.NewInt(0), GasFeeCap: maxFee,
		Gas: gas, To: &addr, Value: value, Data: data})
	signed, err := types.SignTx(tx, types.LatestSignerForChainID(big.NewInt(chainID)), priv)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := signed.MarshalBinary()
	return raw
}

func TestEVMVerifyRejectsMutations(t *testing.T) {
	k := testEVMKey(t, "evm")
	s := NewEVMSigner(k, 1)
	want := evmPlan(k.Address())
	mutate := func(f func(p *payout.TxPlan)) []byte {
		p := evmPlan(k.Address())
		f(&p)
		raw, err := s.Sign(p)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	good, _ := s.Sign(want)
	flipped := append([]byte(nil), good...)
	flipped[len(flipped)-5] ^= 0x01
	data := evmCalldata(dest, 12_340_000)
	other := NewEVMSigner(testEVMKey(t, "other"), 1)
	otherRaw, _ := other.Sign(evmPlan(other.key.Address()))
	vectors := map[string][]byte{
		"recipient":        mutate(func(p *payout.TxPlan) { p.Recipient = "0x000000000000000000000000000000000000dead" }),
		"amount +1 unit":   mutate(func(p *payout.TxPlan) { p.AmountUnits++ }),
		"amount ×100":      mutate(func(p *payout.TxPlan) { p.AmountUnits *= 100 }),
		"contract (USDT)":  mutate(func(p *payout.TxPlan) { p.Contract = usdtArb }),
		"nonce":            mutate(func(p *payout.TxPlan) { p.Nonce++ }),
		"max fee":          mutate(func(p *payout.TxPlan) { p.MaxFeePerGas = big.NewInt(30_000_001) }),
		"gas":              mutate(func(p *payout.TxPlan) { p.GasLimit = 100_001 }),
		"fee above cap":    mutate(func(p *payout.TxPlan) { p.MaxFeePerGas = big.NewInt(200_000_000) }),
		"chain id 1":       signRaw(t, testSecret("evm"), 1, 7, usdcArb, big.NewInt(0), data, 100_000, big.NewInt(30_000_000)),
		"ETH value":        signRaw(t, testSecret("evm"), payout.ArbitrumChainID, 7, usdcArb, big.NewInt(1), data, 100_000, big.NewInt(30_000_000)),
		"another sender":   otherRaw,
		"bit flip":         flipped,
		"not a transfer":   signRaw(t, testSecret("evm"), payout.ArbitrumChainID, 7, usdcArb, big.NewInt(0), append([]byte{0x09, 0x5e, 0xa7, 0xb3}, data[4:]...), 100_000, big.NewInt(30_000_000)),
		"to the recipient": signRaw(t, testSecret("evm"), payout.ArbitrumChainID, 7, dest, big.NewInt(0), data, 100_000, big.NewInt(30_000_000)),
	}
	for name, raw := range vectors {
		if _, err := (EVMVerifier{}).Verify(raw, want); err == nil {
			t.Errorf("%s: mutated transaction accepted", name)
		}
	}
	// Hard caps hold even when the plan itself asks for more (a plan is
	// never trusted to raise them), with and without plan fee fields.
	for name, f := range map[string]func(p *payout.TxPlan){
		"max fee per gas above cap": func(p *payout.TxPlan) { p.MaxFeePerGas = big.NewInt(100_000_001) },
		"gas above cap":             func(p *payout.TxPlan) { p.GasLimit = payout.EVMMaxGasLimit + 1 },
		"tip above max fee":         func(p *payout.TxPlan) { p.MaxPriorityFeePerGas = big.NewInt(30_000_001) },
	} {
		p := evmPlan(k.Address())
		f(&p)
		raw, err := s.Sign(p)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := (EVMVerifier{}).Verify(raw, p); err == nil {
			t.Errorf("%s: accepted with the same plan", name)
		}
		p.MaxFeePerGas, p.MaxPriorityFeePerGas, p.GasLimit = nil, nil, 0
		if _, err := (EVMVerifier{}).Verify(raw, p); err == nil {
			t.Errorf("%s: accepted in stored mode", name)
		}
	}
	// Plans that must be refused whatever the bytes.
	for name, f := range map[string]func(p *payout.TxPlan){
		"recipient = sender":     func(p *payout.TxPlan) { p.Recipient = k.Address() },
		"recipient = zero":       func(p *payout.TxPlan) { p.Recipient = "0x0000000000000000000000000000000000000000" },
		"contract not listed":    func(p *payout.TxPlan) { p.Contract = "0x0000000000000000000000000000000000000001" },
		"chain id in plan":       func(p *payout.TxPlan) { p.ChainID = 1 },
		"recipient = token addr": func(p *payout.TxPlan) { p.Recipient = usdcArb },
	} {
		p := evmPlan(k.Address())
		f(&p)
		if _, err := (EVMVerifier{}).Verify(good, p); err == nil {
			t.Errorf("%s: plan accepted", name)
		}
	}
}

// ---- Solana sign / verify ----

const (
	usdcSol = "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v"
	usdtSol = "Es9vMFrzaCERmJfrF4H2FYD4KCoNkY11McCe8BenwNYB"
	solDest = "9WzDXwBbmkg8ZTbNMqUxvQRAyrZzDsGYdLVL9zYtAWWM"
)

func ata(t *testing.T, owner, mint string) string {
	t.Helper()
	a, err := chain.SolanaATA(owner, mint, chain.SolanaTokenProgram)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func solPlan(t *testing.T, sender string) payout.TxPlan {
	h := sha256.Sum256([]byte("blockhash"))
	return payout.TxPlan{Network: payout.NetworkSolana, RequestID: 2, Sender: sender, Contract: usdcSol, Recipient: ata(t, solDest, usdcSol),
		RecipientOwner: solDest, SourceTokenAccount: ata(t, sender, usdcSol), TokenProgram: chain.SolanaTokenProgram, AmountUnits: 15_000_000,
		Blockhash: base58.Encode(h[:]), LastValidBlockHeight: 1000, ContextSlot: 900, ComputeUnitLimit: 60_000, ComputeUnitPrice: 5000}
}

func TestSolanaSignVerify(t *testing.T) {
	k := testSolanaKey(t, "sol")
	s := NewSolanaSigner(k, 1)
	plan := solPlan(t, k.Address())
	raw, err := s.Sign(plan)
	if err != nil {
		t.Fatal(err)
	}
	v, err := SolanaVerifier{}.Verify(raw, plan)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.TxID) < 64 || v.MaxFeeNative.String() != "5300" {
		t.Fatalf("tx id %q fee %s", v.TxID, v.MaxFeeNative)
	}
	stored := plan
	stored.ComputeUnitLimit, stored.ComputeUnitPrice, stored.SourceTokenAccount = 0, 0, ""
	if _, err := (SolanaVerifier{}).Verify(raw, stored); err != nil {
		t.Fatal(err)
	}
	// The unsigned simulation bytes never verify (zero signature).
	unsigned, err := s.Unsigned(plan)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (SolanaVerifier{}).Verify(unsigned, plan); err == nil {
		t.Fatal("unsigned bytes verified")
	}
}

func TestSolanaVerifyRejectsMutations(t *testing.T) {
	k := testSolanaKey(t, "sol")
	s := NewSolanaSigner(k, 1)
	want := solPlan(t, k.Address())
	mutate := func(f func(p *payout.TxPlan)) []byte {
		p := solPlan(t, k.Address())
		f(&p)
		raw, err := s.Sign(p)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	otherOwner := base58.Encode(ed25519.NewKeyFromSeed(testSecret("someone"))[ed25519.SeedSize:])
	good, _ := s.Sign(want)
	flipped := append([]byte(nil), good...)
	flipped[len(flipped)-3] ^= 0x01
	other := NewSolanaSigner(testSolanaKey(t, "other"), 1)
	otherRaw, _ := other.Sign(solPlan(t, other.key.Address()))
	vectors := map[string][]byte{
		"recipient ATA":  mutate(func(p *payout.TxPlan) { p.Recipient, p.RecipientOwner = ata(t, otherOwner, usdcSol), otherOwner }),
		"amount":         mutate(func(p *payout.TxPlan) { p.AmountUnits++ }),
		"mint (USDT)":    mutate(func(p *payout.TxPlan) { p.Contract = usdtSol }),
		"blockhash":      mutate(func(p *payout.TxPlan) { h := sha256.Sum256([]byte("other")); p.Blockhash = base58.Encode(h[:]) }),
		"CU price":       mutate(func(p *payout.TxPlan) { p.ComputeUnitPrice++ }),
		"CU price cap":   mutate(func(p *payout.TxPlan) { p.ComputeUnitPrice = payout.SolanaMaxCUPrice + 1 }),
		"CU limit cap":   mutate(func(p *payout.TxPlan) { p.ComputeUnitLimit = payout.SolanaComputeUnitLimit + 1 }),
		"another signer": otherRaw,
		"bit flip":       flipped,
		"source account": mutate(func(p *payout.TxPlan) { p.SourceTokenAccount = ata(t, otherOwner, usdcSol) }),
	}
	for name, raw := range vectors {
		if _, err := (SolanaVerifier{}).Verify(raw, want); err == nil {
			t.Errorf("%s: mutated transaction accepted", name)
		}
	}
	for name, f := range map[string]func(p *payout.TxPlan){
		"CU price above cap": func(p *payout.TxPlan) { p.ComputeUnitPrice = payout.SolanaMaxCUPrice + 1 },
		"CU limit above cap": func(p *payout.TxPlan) { p.ComputeUnitLimit = payout.SolanaComputeUnitLimit + 1 },
	} {
		p := solPlan(t, k.Address())
		f(&p)
		raw, err := s.Sign(p)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := (SolanaVerifier{}).Verify(raw, p); err == nil {
			t.Errorf("%s: accepted with the same plan", name)
		}
	}
	for name, f := range map[string]func(p *payout.TxPlan){
		"recipient not the owner's canonical ATA": func(p *payout.TxPlan) { p.Recipient = ata(t, otherOwner, usdcSol) },
		"destination = hot wallet":                func(p *payout.TxPlan) { p.RecipientOwner, p.Recipient = k.Address(), ata(t, k.Address(), usdcSol) },
		"mint not listed":                         func(p *payout.TxPlan) { p.Contract = otherOwner },
	} {
		p := solPlan(t, k.Address())
		f(&p)
		if _, err := (SolanaVerifier{}).Verify(good, p); err == nil {
			t.Errorf("%s: plan accepted", name)
		}
	}
}
