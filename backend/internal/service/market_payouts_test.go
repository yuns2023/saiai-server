//go:build unit

package service

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/chain"
	"github.com/mr-tron/base58"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
)

func TestParseOwnerPayoutAmount(t *testing.T) {
	ok := map[string]int64{"10": 1000, "10.5": 1050, "10.50": 1050, " 200.00 ": 20000, "0.01": 1, "1000000": 100000000}
	for raw, cents := range ok {
		got, err := ParseOwnerPayoutAmount(raw)
		require.NoError(t, err, raw)
		require.False(t, got.All, raw)
		require.Equal(t, cents, got.Cents, raw)
		require.Equal(t, decimal.NewFromInt(cents).String(), got.Requested(), raw)
	}
	for _, raw := range []string{"all", "ALL", " All "} {
		got, err := ParseOwnerPayoutAmount(raw)
		require.NoError(t, err, raw)
		require.True(t, got.All)
		require.Equal(t, OwnerPayoutRequestedAll, got.Requested())
	}
	// More than 2 decimals is rejected, never rounded ($9.999 does not
	// become $10.00).
	for _, raw := range []string{"9.999", "10.001", "0", "0.00", "-1", "1e3", "", " ", "10.", ".5", "1,000", "NaN", "1000000.01", "abc", "0x10"} {
		_, err := ParseOwnerPayoutAmount(raw)
		require.ErrorIs(t, err, ErrOwnerPayoutInvalidAmount, raw)
	}
}

func TestOwnerPayoutFloorCents(t *testing.T) {
	cases := map[string]int64{"9.999": 999, "10.005": 1000, "10": 1000, "0.009": 0, "0": 0, "-3": 0, "123.4567890123": 12345}
	for raw, want := range cases {
		require.Equal(t, want, OwnerPayoutFloorCents(decimal.RequireFromString(raw)), raw)
	}
	require.Equal(t, "9.99", OwnerPayoutCentsDecimal(999).StringFixed(2))
}

func TestOwnerPayoutSettings(t *testing.T) {
	s := ParseOwnerPayoutSettings(nil)
	require.False(t, s.Enabled)
	require.True(t, s.MinUSD.Equal(decimal.NewFromInt(10)))
	require.True(t, s.MaxUSD.Equal(decimal.NewFromInt(200)))
	require.True(t, s.DailyCapUSD.Equal(decimal.NewFromInt(300)))
	s = ParseOwnerPayoutSettings(map[string]string{SettingKeyOwnerPayoutEnabled: "true", SettingKeyOwnerPayoutMinUSD: "12.5",
		SettingKeyOwnerPayoutMaxUSD: "1.234", SettingKeyOwnerPayoutDailyCapUSD: "-1"})
	require.True(t, s.Enabled)
	require.True(t, s.MinUSD.Equal(decimal.RequireFromString("12.5")))
	require.True(t, s.MaxUSD.Equal(decimal.NewFromInt(200)), "invalid → default")
	require.True(t, s.DailyCapUSD.Equal(decimal.NewFromInt(300)), "invalid → default")
	require.NoError(t, ParseOwnerPayoutSettings(nil).Validate())
	bad := ParseOwnerPayoutSettings(nil)
	bad.MinUSD = decimal.NewFromInt(201)
	require.ErrorIs(t, bad.Validate(), ErrOwnerPayoutInvalidSettings)
	bad = ParseOwnerPayoutSettings(nil)
	bad.DailyCapUSD = decimal.NewFromInt(199)
	require.ErrorIs(t, bad.Validate(), ErrOwnerPayoutInvalidSettings)
	bad = ParseOwnerPayoutSettings(nil)
	bad.MaxUSD = decimal.RequireFromString("100.001")
	require.ErrorIs(t, bad.Validate(), ErrOwnerPayoutInvalidSettings)
}

func TestValidateEVMPayoutAddress(t *testing.T) {
	// EIP-55 reference vectors.
	for _, addr := range []string{
		"0x5aAeb6053F3E94C9b9A09f33669435E7Ef1BeAed",
		"0xfB6916095ca1df60bB79Ce92cE3Ea74c37c5d359",
		"0xdbF03B407c01E7cD3CBea99509d93f8DDDC8C6FB",
		"0xD1220A0cf47c7B9Be7A2E6BA89F429762e7b9aDb",
	} {
		got, err := ValidateEVMPayoutAddress(addr)
		require.NoError(t, err, addr)
		require.Equal(t, addr, got)
		// All lower / all upper hex digits carry no checksum: accepted and
		// stored checksummed.
		got, err = ValidateEVMPayoutAddress("0x" + strings.ToLower(addr[2:]))
		require.NoError(t, err)
		require.Equal(t, addr, got)
		got, err = ValidateEVMPayoutAddress("0x" + strings.ToUpper(addr[2:]))
		require.NoError(t, err)
		require.Equal(t, addr, got)
		// One flipped letter in a mixed-case input fails the checksum.
		flipped := []byte(addr)
		for i := 2; i < len(flipped); i++ {
			c := flipped[i]
			if c >= 'a' && c <= 'f' {
				flipped[i] = c - 32
				break
			}
			if c >= 'A' && c <= 'F' {
				flipped[i] = c + 32
				break
			}
		}
		_, err = ValidateEVMPayoutAddress(string(flipped))
		require.ErrorIs(t, err, ErrOwnerPayoutAddressChecksum, string(flipped))
	}
	for _, raw := range []string{"", "0x", "0X5aAeb6053F3E94C9b9A09f33669435E7Ef1BeAed", "5aAeb6053F3E94C9b9A09f33669435E7Ef1BeAed",
		"0x5aAeb6053F3E94C9b9A09f33669435E7Ef1BeAe", "0x5aAeb6053F3E94C9b9A09f33669435E7Ef1BeAedd", "0x5aAeb6053F3E94C9b9A09f33669435E7Ef1BeAeg"} {
		_, err := ValidateEVMPayoutAddress(raw)
		require.ErrorIs(t, err, ErrOwnerPayoutInvalidAddress, raw)
	}
	_, err := ValidateEVMPayoutAddress("0x0000000000000000000000000000000000000000")
	require.ErrorIs(t, err, ErrOwnerPayoutAddressForbidden)
	for _, contract := range []string{"0xaf88d065e77c8cc2239327c5edb3a432268e5831", "0xFD086BC7CD5C481DCC9C85EBE478A1C0B69FCBB9"} {
		_, err := ValidateEVMPayoutAddress(contract)
		require.ErrorIs(t, err, ErrOwnerPayoutAddressForbidden, contract)
	}
}

// ---- fakes ----

type fakeSolanaAccounts struct {
	accounts map[string]*chain.SolanaAccount
	err      error
	calls    []string
}

func (f *fakeSolanaAccounts) GetAccount(_ context.Context, address, _ string) (*chain.SolanaAccount, error) {
	f.calls = append(f.calls, address)
	if f.err != nil {
		return nil, f.err
	}
	return f.accounts[address], nil
}

type payoutRepoStub struct {
	OwnerPayoutRepository
	set      []OwnerPayoutDestinationInput
	revoked  int
	creates  []OwnerPayoutCreateInput
	dest     *OwnerPayoutDestination
	existing *OwnerPayoutRequest
}

func (r *payoutRepoStub) GetPayoutRequestByKey(_ context.Context, _ int64, requestID string) (*OwnerPayoutRequest, error) {
	if r.existing != nil && r.existing.RequestID == requestID {
		cp := *r.existing
		return &cp, nil
	}
	return nil, ErrOwnerPayoutNotFound
}

func (r *payoutRepoStub) CurrentDestination(context.Context, int64, string, string) (*OwnerPayoutDestination, error) {
	if r.dest == nil {
		return nil, ErrOwnerPayoutNoDestination
	}
	return r.dest, nil
}

func (r *payoutRepoStub) SetDestination(_ context.Context, in OwnerPayoutDestinationInput) (*OwnerPayoutDestination, *OwnerPayoutDestination, error) {
	r.set = append(r.set, in)
	at := time.Unix(1_800_000_000, 0).UTC()
	return &OwnerPayoutDestination{ID: int64(len(r.set)), UserID: in.UserID, Network: in.Network, Asset: in.Asset, Address: in.Address,
		TokenAccount: in.TokenAccount, CreatedAt: at, UsableAt: at.Add(24 * time.Hour)}, nil, nil
}

func (r *payoutRepoStub) RevokeDestination(_ context.Context, userID int64, network, asset string) (*OwnerPayoutDestination, error) {
	r.revoked++
	return &OwnerPayoutDestination{ID: 1, UserID: userID, Network: network, Asset: asset, Address: "x"}, nil
}

func (r *payoutRepoStub) CreatePayoutRequest(_ context.Context, in OwnerPayoutCreateInput) (*OwnerPayoutRequest, error) {
	r.creates = append(r.creates, in)
	return &OwnerPayoutRequest{ID: 5, RequestID: in.RequestID, Network: in.Network, Asset: in.Asset, AmountCents: in.Amount.Cents, Status: OwnerPayoutStatusQueued}, nil
}

type payoutUsers struct{ user *User }

func (u payoutUsers) GetByID(context.Context, int64) (*User, error) { return u.user, nil }

type payoutTOTP struct {
	err   error
	codes []string
}

func (p *payoutTOTP) VerifyCode(_ context.Context, _ int64, code string) error {
	p.codes = append(p.codes, code)
	return p.err
}

type payoutEmail struct {
	sent []string
	err  error
}

func (e *payoutEmail) SendEmail(_ context.Context, to, subject, _ string) error {
	e.sent = append(e.sent, to+"|"+subject)
	return e.err
}

type payoutSettingRepo struct{ SettingRepository }

func (payoutSettingRepo) GetValue(context.Context, string) (string, error) { return "ccyou", nil }

func payoutTestUser(t *testing.T, password string, totpEnabled bool) *User {
	t.Helper()
	u := &User{ID: 7, Email: "owner@example.com", TotpEnabled: totpEnabled}
	if password != "" {
		hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
		require.NoError(t, err)
		u.PasswordHash = string(hash)
	}
	return u
}

func newPayoutTestService(user *User, sol *fakeSolanaAccounts) (*OwnerPayoutService, *payoutRepoStub, *payoutTOTP, *payoutEmail) {
	repo := &payoutRepoStub{}
	totp := &payoutTOTP{}
	email := &payoutEmail{}
	s := &OwnerPayoutService{repo: repo, settingRepo: payoutSettingRepo{}, users: payoutUsers{user}, totp: totp, email: email,
		notify: func(f func()) { f() }}
	if sol != nil {
		s.solana = sol
	}
	return s, repo, totp, email
}

// solanaWallet returns a deterministic on-curve wallet address.
func solanaWallet(seed string) string {
	sum := sha256.Sum256([]byte(seed))
	// An ed25519 private key is seed || public key.
	return base58.Encode(ed25519.NewKeyFromSeed(sum[:])[ed25519.SeedSize:])
}

func tokenAccountData(t *testing.T, mint, owner string, state byte) []byte {
	t.Helper()
	m, err := chain.DecodeSolanaPubkey(mint)
	require.NoError(t, err)
	o, err := chain.DecodeSolanaPubkey(owner)
	require.NoError(t, err)
	data := make([]byte, chain.SolanaTokenAccountLen)
	copy(data[0:32], m)
	copy(data[32:64], o)
	data[64] = 5
	data[108] = state
	return data
}

const testPassword = "TEST_ONLY_" + "pass" + "word"

func TestOwnerPayoutSetDestinationReauth(t *testing.T) {
	ctx := context.Background()
	evm := map[string]string{"network": OwnerPayoutNetworkArbitrum, "asset": "USDC", "address": "0x5aaeb6053f3e94c9b9a09f33669435e7ef1beaed"}
	req := func(password, code string) OwnerPayoutDestinationRequest {
		return OwnerPayoutDestinationRequest{Network: evm["network"], Asset: evm["asset"], Address: evm["address"],
			OwnerPayoutReauth: OwnerPayoutReauth{Password: password, TOTPCode: code}}
	}

	t.Run("no password set", func(t *testing.T) {
		s, repo, _, _ := newPayoutTestService(payoutTestUser(t, "", false), nil)
		_, err := s.SetDestination(ctx, 7, req("anything", ""))
		require.ErrorIs(t, err, ErrOwnerPayoutPasswordNotSet)
		require.Empty(t, repo.set)
	})
	t.Run("password required and checked", func(t *testing.T) {
		s, repo, _, _ := newPayoutTestService(payoutTestUser(t, testPassword, false), nil)
		_, err := s.SetDestination(ctx, 7, req("", ""))
		require.ErrorIs(t, err, ErrPasswordRequired)
		_, err = s.SetDestination(ctx, 7, req("wrong", ""))
		require.ErrorIs(t, err, ErrPasswordIncorrect)
		require.Empty(t, repo.set)
	})
	t.Run("totp required when enabled", func(t *testing.T) {
		s, repo, totp, _ := newPayoutTestService(payoutTestUser(t, testPassword, true), nil)
		_, err := s.SetDestination(ctx, 7, req(testPassword, " "))
		require.ErrorIs(t, err, ErrOwnerPayoutTOTPRequired)
		totp.err = ErrTotpInvalidCode
		_, err = s.SetDestination(ctx, 7, req(testPassword, "123456"))
		require.ErrorIs(t, err, ErrTotpInvalidCode)
		require.Empty(t, repo.set)
		totp.err = nil
		_, err = s.SetDestination(ctx, 7, req(testPassword, "123456"))
		require.NoError(t, err)
		require.Equal(t, []string{"123456", "123456"}, totp.codes)
		require.Len(t, repo.set, 1)
	})
	t.Run("success stores checksummed address and emails", func(t *testing.T) {
		s, repo, totp, email := newPayoutTestService(payoutTestUser(t, testPassword, false), nil)
		view, err := s.SetDestination(ctx, 7, req(testPassword, ""))
		require.NoError(t, err)
		require.Empty(t, totp.codes, "no TOTP without 2FA")
		require.Equal(t, "0x5aAeb6053F3E94C9b9A09f33669435E7Ef1BeAed", repo.set[0].Address)
		require.Nil(t, repo.set[0].TokenAccount)
		require.Equal(t, "0x5aAeb6053F3E94C9b9A09f33669435E7Ef1BeAed", view.Address)
		require.False(t, view.Usable)
		require.Len(t, email.sent, 1)
		require.True(t, strings.HasPrefix(email.sent[0], "owner@example.com|"))
		// A failing notice never fails the change.
		email.err = errors.New("smtp down")
		_, err = s.SetDestination(ctx, 7, req(testPassword, ""))
		require.NoError(t, err)
		require.Len(t, repo.set, 2)
	})
	t.Run("synthetic email skipped", func(t *testing.T) {
		u := payoutTestUser(t, testPassword, false)
		u.Email = "x@github-connect.invalid"
		s, _, _, email := newPayoutTestService(u, nil)
		_, err := s.SetDestination(ctx, 7, req(testPassword, ""))
		require.NoError(t, err)
		require.Empty(t, email.sent)
	})
	t.Run("bad address rejected before re-authentication", func(t *testing.T) {
		s, repo, _, _ := newPayoutTestService(payoutTestUser(t, testPassword, false), nil)
		r := req("wrong", "")
		r.Address = "0x5aAeb6053F3E94C9b9A09f33669435E7Ef1BeAeD"
		_, err := s.SetDestination(ctx, 7, r)
		require.ErrorIs(t, err, ErrOwnerPayoutAddressChecksum)
		r.Network = "ethereum"
		_, err = s.SetDestination(ctx, 7, r)
		require.ErrorIs(t, err, ErrOwnerPayoutInvalidAsset)
		require.Empty(t, repo.set)
	})
	t.Run("revoke re-authenticates", func(t *testing.T) {
		s, repo, _, email := newPayoutTestService(payoutTestUser(t, testPassword, false), nil)
		_, err := s.RevokeDestination(ctx, 7, OwnerPayoutNetworkArbitrum, "USDC", OwnerPayoutReauth{Password: "wrong"})
		require.ErrorIs(t, err, ErrPasswordIncorrect)
		require.Zero(t, repo.revoked)
		_, err = s.RevokeDestination(ctx, 7, OwnerPayoutNetworkArbitrum, "USDC", OwnerPayoutReauth{Password: testPassword})
		require.NoError(t, err)
		require.Equal(t, 1, repo.revoked)
		require.Len(t, email.sent, 1)
	})
}

func TestOwnerPayoutSolanaDestination(t *testing.T) {
	ctx := context.Background()
	usdc, ok := OwnerPayoutAsset(OwnerPayoutNetworkSolana, "USDC")
	require.True(t, ok)
	usdt, _ := OwnerPayoutAsset(OwnerPayoutNetworkSolana, "USDT")
	wallet := solanaWallet("payout-wallet")
	ata, err := chain.SolanaATA(wallet, usdc.Contract, chain.SolanaTokenProgram)
	require.NoError(t, err)
	goodATA := &chain.SolanaAccount{Owner: chain.SolanaTokenProgram, Data: tokenAccountData(t, usdc.Contract, wallet, chain.SolanaTokenAccountInitialized)}

	set := func(t *testing.T, sol *fakeSolanaAccounts, address string) (*payoutRepoStub, error) {
		s, repo, _, _ := newPayoutTestService(payoutTestUser(t, testPassword, false), sol)
		_, err := s.SetDestination(ctx, 7, OwnerPayoutDestinationRequest{Network: OwnerPayoutNetworkSolana, Asset: "USDC", Address: address,
			OwnerPayoutReauth: OwnerPayoutReauth{Password: testPassword}})
		return repo, err
	}

	t.Run("wallet without account and a good ATA", func(t *testing.T) {
		repo, err := set(t, &fakeSolanaAccounts{accounts: map[string]*chain.SolanaAccount{ata: goodATA}}, wallet)
		require.NoError(t, err)
		require.Equal(t, wallet, repo.set[0].Address)
		require.Equal(t, ata, *repo.set[0].TokenAccount)
	})
	t.Run("system-owned wallet account", func(t *testing.T) {
		_, err := set(t, &fakeSolanaAccounts{accounts: map[string]*chain.SolanaAccount{
			wallet: {Owner: chain.SolanaSystemProgram, Lamports: 1}, ata: goodATA}}, wallet)
		require.NoError(t, err)
	})
	cases := map[string]struct {
		accounts map[string]*chain.SolanaAccount
		address  string
		rpcErr   error
		want     error
	}{
		"token account address":  {accounts: map[string]*chain.SolanaAccount{wallet: {Owner: chain.SolanaTokenProgram}, ata: goodATA}, address: wallet, want: ErrOwnerPayoutAddressNotWallet},
		"executable":             {accounts: map[string]*chain.SolanaAccount{wallet: {Owner: chain.SolanaSystemProgram, Executable: true}, ata: goodATA}, address: wallet, want: ErrOwnerPayoutAddressNotWallet},
		"system data account":    {accounts: map[string]*chain.SolanaAccount{wallet: {Owner: chain.SolanaSystemProgram, Data: make([]byte, 80)}, ata: goodATA}, address: wallet, want: ErrOwnerPayoutAddressNotWallet},
		"other program owner":    {accounts: map[string]*chain.SolanaAccount{wallet: {Owner: chain.AssociatedTokenProgram}, ata: goodATA}, address: wallet, want: ErrOwnerPayoutAddressNotWallet},
		"PDA (off curve)":        {address: ata, want: ErrOwnerPayoutAddressNotWallet},
		"mint":                   {address: usdc.Contract, want: ErrOwnerPayoutAddressForbidden},
		"other mint":             {address: usdt.Contract, want: ErrOwnerPayoutAddressForbidden},
		"non-canonical":          {address: "1" + wallet, want: ErrOwnerPayoutInvalidAddress},
		"not base58":             {address: "0OIl" + wallet[4:], want: ErrOwnerPayoutInvalidAddress},
		"ATA missing":            {accounts: map[string]*chain.SolanaAccount{}, address: wallet, want: ErrOwnerPayoutTokenAccountMiss},
		"ATA wrong program":      {accounts: map[string]*chain.SolanaAccount{ata: {Owner: chain.SolanaSystemProgram, Data: goodATA.Data}}, address: wallet, want: ErrOwnerPayoutTokenAccountBad},
		"ATA wrong mint":         {accounts: map[string]*chain.SolanaAccount{ata: {Owner: chain.SolanaTokenProgram, Data: tokenAccountData(t, usdt.Contract, wallet, 1)}}, address: wallet, want: ErrOwnerPayoutTokenAccountBad},
		"ATA wrong owner":        {accounts: map[string]*chain.SolanaAccount{ata: {Owner: chain.SolanaTokenProgram, Data: tokenAccountData(t, usdc.Contract, solanaWallet("other"), 1)}}, address: wallet, want: ErrOwnerPayoutTokenAccountBad},
		"ATA frozen":             {accounts: map[string]*chain.SolanaAccount{ata: {Owner: chain.SolanaTokenProgram, Data: tokenAccountData(t, usdc.Contract, wallet, chain.SolanaTokenAccountFrozen)}}, address: wallet, want: ErrOwnerPayoutTokenAccountFrzn},
		"ATA uninitialized":      {accounts: map[string]*chain.SolanaAccount{ata: {Owner: chain.SolanaTokenProgram, Data: tokenAccountData(t, usdc.Contract, wallet, 0)}}, address: wallet, want: ErrOwnerPayoutTokenAccountBad},
		"ATA with extensions":    {accounts: map[string]*chain.SolanaAccount{ata: {Owner: chain.SolanaTokenProgram, Data: append(tokenAccountData(t, usdc.Contract, wallet, 1), 0)}}, address: wallet, want: ErrOwnerPayoutTokenAccountBad},
		"RPC unavailable":        {address: wallet, rpcErr: errors.New("timeout"), want: ErrOwnerPayoutChainUnavailable},
		"system program address": {address: chain.SolanaSystemProgram, want: ErrOwnerPayoutAddressForbidden},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			repo, err := set(t, &fakeSolanaAccounts{accounts: c.accounts, err: c.rpcErr}, c.address)
			require.ErrorIs(t, err, c.want)
			require.Empty(t, repo.set)
		})
	}
	t.Run("no RPC configured", func(t *testing.T) {
		s, repo, _, _ := newPayoutTestService(payoutTestUser(t, testPassword, false), nil)
		_, err := s.SetDestination(ctx, 7, OwnerPayoutDestinationRequest{Network: OwnerPayoutNetworkSolana, Asset: "USDC", Address: wallet,
			OwnerPayoutReauth: OwnerPayoutReauth{Password: testPassword}})
		require.ErrorIs(t, err, ErrOwnerPayoutChainUnavailable)
		require.Empty(t, repo.set)
	})
	t.Run("no RPC call before re-authentication", func(t *testing.T) {
		sol := &fakeSolanaAccounts{accounts: map[string]*chain.SolanaAccount{ata: goodATA}}
		s, _, _, _ := newPayoutTestService(payoutTestUser(t, testPassword, false), sol)
		_, err := s.SetDestination(ctx, 7, OwnerPayoutDestinationRequest{Network: OwnerPayoutNetworkSolana, Asset: "USDC", Address: wallet,
			OwnerPayoutReauth: OwnerPayoutReauth{Password: "wrong"}})
		require.ErrorIs(t, err, ErrPasswordIncorrect)
		require.Empty(t, sol.calls)
	})
}

func TestOwnerPayoutCreateRequestValidation(t *testing.T) {
	ctx := context.Background()
	s, repo, _, _ := newPayoutTestService(payoutTestUser(t, testPassword, false), nil)
	repo.dest = &OwnerPayoutDestination{ID: 41, Network: OwnerPayoutNetworkArbitrum, Asset: "USDT", Address: "0x5aAeb6053F3E94C9b9A09f33669435E7Ef1BeAed"}
	view, err := s.CreateRequest(ctx, 7, "9F1C2B9E-6F00-4E43-9C5A-111111111111", OwnerPayoutNetworkArbitrum, "USDT", "12.50")
	require.NoError(t, err)
	require.Equal(t, "12.50", view.Amount)
	require.Equal(t, OwnerPayoutCreateInput{OwnerUserID: 7, RequestID: "9f1c2b9e-6f00-4e43-9c5a-111111111111", Network: OwnerPayoutNetworkArbitrum,
		Asset: "USDT", Amount: OwnerPayoutAmount{Cents: 1250}, DestinationID: 41}, repo.creates[0])
	for _, c := range []struct {
		id, network, asset, amount string
		want                       error
	}{
		{"nope", OwnerPayoutNetworkArbitrum, "USDC", "10", ErrOwnerPayoutInvalidRequestID},
		{"9f1c2b9e-6f00-4e43-9c5a-111111111111", "ethereum", "USDC", "10", ErrOwnerPayoutInvalidAsset},
		{"9f1c2b9e-6f00-4e43-9c5a-111111111111", OwnerPayoutNetworkArbitrum, "DAI", "10", ErrOwnerPayoutInvalidAsset},
		{"9f1c2b9e-6f00-4e43-9c5a-111111111111", OwnerPayoutNetworkArbitrum, "USDC", "9.999", ErrOwnerPayoutInvalidAmount},
	} {
		_, err := s.CreateRequest(ctx, 7, c.id, c.network, c.asset, c.amount)
		require.ErrorIs(t, err, c.want)
	}
	require.Len(t, repo.creates, 1)
}

// B1: a Solana request re-checks the wallet and its canonical ATA before the
// debit (fail closed without a reader); a replay of a committed request
// returns it without any chain call.
func TestOwnerPayoutCreateRequestSolanaRecheck(t *testing.T) {
	ctx := context.Background()
	usdc, _ := OwnerPayoutAsset(OwnerPayoutNetworkSolana, "USDC")
	wallet := solanaWallet("payout-wallet")
	ata, err := chain.SolanaATA(wallet, usdc.Contract, chain.SolanaTokenProgram)
	require.NoError(t, err)
	goodATA := &chain.SolanaAccount{Owner: chain.SolanaTokenProgram, Data: tokenAccountData(t, usdc.Contract, wallet, chain.SolanaTokenAccountInitialized)}
	dest := &OwnerPayoutDestination{ID: 9, Network: OwnerPayoutNetworkSolana, Asset: "USDC", Address: wallet, TokenAccount: &ata}
	const id = "9f1c2b9e-6f00-4e43-9c5a-333333333333"
	create := func(sol *fakeSolanaAccounts, d *OwnerPayoutDestination) (*payoutRepoStub, error) {
		s, repo, _, _ := newPayoutTestService(payoutTestUser(t, testPassword, false), sol)
		repo.dest = d
		_, err := s.CreateRequest(ctx, 7, id, OwnerPayoutNetworkSolana, "USDC", "all")
		return repo, err
	}

	repo, err := create(nil, dest)
	require.ErrorIs(t, err, ErrOwnerPayoutChainUnavailable, "no reader: fail closed")
	require.Empty(t, repo.creates)
	repo, err = create(&fakeSolanaAccounts{accounts: map[string]*chain.SolanaAccount{ata: goodATA}}, dest)
	require.NoError(t, err)
	require.Equal(t, int64(9), repo.creates[0].DestinationID)
	repo, err = create(&fakeSolanaAccounts{accounts: map[string]*chain.SolanaAccount{}}, dest)
	require.ErrorIs(t, err, ErrOwnerPayoutTokenAccountMiss, "ATA closed since the address was set")
	require.Empty(t, repo.creates)
	frozen := &chain.SolanaAccount{Owner: chain.SolanaTokenProgram, Data: tokenAccountData(t, usdc.Contract, wallet, chain.SolanaTokenAccountFrozen)}
	_, err = create(&fakeSolanaAccounts{accounts: map[string]*chain.SolanaAccount{ata: frozen}}, dest)
	require.ErrorIs(t, err, ErrOwnerPayoutTokenAccountFrzn)
	other := "Es9vMFrzaCERmJfrF4H2FYD4KCoNkY11McCe8BenwNYB"
	mismatch := *dest
	mismatch.TokenAccount = &other
	repo, err = create(&fakeSolanaAccounts{accounts: map[string]*chain.SolanaAccount{ata: goodATA}}, &mismatch)
	require.ErrorIs(t, err, ErrOwnerPayoutTokenAccountBad, "snapshot ATA must be the canonical one")
	require.Empty(t, repo.creates)
	_, err = create(&fakeSolanaAccounts{err: errors.New("timeout")}, dest)
	require.ErrorIs(t, err, ErrOwnerPayoutChainUnavailable)

	// Replay: no RPC (reader errors would surface), no new create.
	sol := &fakeSolanaAccounts{err: errors.New("must not be called")}
	s, repo, _, _ := newPayoutTestService(payoutTestUser(t, testPassword, false), sol)
	repo.existing = &OwnerPayoutRequest{ID: 3, RequestID: id, Network: OwnerPayoutNetworkSolana, Asset: "USDC", RequestedAmount: "all", AmountCents: 1500}
	view, err := s.CreateRequest(ctx, 7, id, OwnerPayoutNetworkSolana, "USDC", "all")
	require.NoError(t, err)
	require.True(t, view.Replayed)
	require.Equal(t, "15.00", view.Amount)
	require.Empty(t, sol.calls)
	require.Empty(t, repo.creates)
	_, err = s.CreateRequest(ctx, 7, id, OwnerPayoutNetworkSolana, "USDC", "15")
	require.ErrorIs(t, err, ErrOwnerPayoutConflict)
	require.Empty(t, sol.calls)
}
