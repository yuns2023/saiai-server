//go:build unit

package service

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/chain"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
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
	require.True(t, s.ApprovalThresholdUSD.Equal(decimal.NewFromInt(200)))
	require.Equal(t, []string{SettingKeyOwnerPayoutEnabled, SettingKeyOwnerPayoutMinUSD, SettingKeyOwnerPayoutApprovalThreshold}, OwnerPayoutSettingKeys(),
		"the retired max / daily cap keys are never read")
	s = ParseOwnerPayoutSettings(map[string]string{SettingKeyOwnerPayoutEnabled: "true", SettingKeyOwnerPayoutMinUSD: "12.5",
		SettingKeyOwnerPayoutApprovalThreshold: "1.234", "owner_payout_max_usd": "50", "owner_payout_daily_cap_usd": "60"})
	require.True(t, s.Enabled)
	require.True(t, s.MinUSD.Equal(decimal.RequireFromString("12.5")))
	require.True(t, s.ApprovalThresholdUSD.Equal(decimal.RequireFromString("0.01")), "an unreadable stored threshold reviews everything")
	s = ParseOwnerPayoutSettings(map[string]string{SettingKeyOwnerPayoutApprovalThreshold: ""})
	require.True(t, s.ApprovalThresholdUSD.Equal(decimal.RequireFromString("0.01")))
	s = ParseOwnerPayoutSettings(map[string]string{SettingKeyOwnerPayoutMinUSD: "12"})
	require.True(t, s.ApprovalThresholdUSD.Equal(decimal.NewFromInt(200)), "a missing row is the default")
	s = ParseOwnerPayoutSettings(map[string]string{SettingKeyOwnerPayoutApprovalThreshold: "350.5"})
	require.True(t, s.ApprovalThresholdUSD.Equal(decimal.RequireFromString("350.5")))
	require.NoError(t, ParseOwnerPayoutSettings(nil).Validate())
	ok := ParseOwnerPayoutSettings(nil)
	ok.MinUSD, ok.ApprovalThresholdUSD = decimal.NewFromInt(50), decimal.NewFromInt(50)
	require.NoError(t, ok.Validate(), "min = threshold is allowed")
	bad := ParseOwnerPayoutSettings(nil)
	bad.MinUSD = decimal.NewFromInt(201)
	require.ErrorIs(t, bad.Validate(), ErrOwnerPayoutInvalidSettings, "min above the threshold")
	bad = ParseOwnerPayoutSettings(nil)
	bad.ApprovalThresholdUSD = decimal.RequireFromString("100.001")
	require.ErrorIs(t, bad.Validate(), ErrOwnerPayoutInvalidSettings)
	bad = ParseOwnerPayoutSettings(nil)
	bad.ApprovalThresholdUSD = decimal.NewFromInt(100001)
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
	revokeID []int64
	creates  []OwnerPayoutCreateInput
	dest     *OwnerPayoutDestination
	existing *OwnerPayoutRequest
	// existingFrom: the lookup (1-based) from which existing is visible
	// (0 = always), to simulate a commit between two lookups.
	existingFrom int
	lookups      int
	// lookupErrFrom: the lookup (1-based) from which the key lookup fails
	// (0 = never).
	lookupErrFrom int
	// now is the database time CurrentDestination reports.
	now time.Time
	// decisions: approve / reject calls that reached the repository.
	decisions []OwnerPayoutDecisionInput
}

func (r *payoutRepoStub) DecidePayoutRequest(_ context.Context, in OwnerPayoutDecisionInput) (*OwnerPayoutRequest, error) {
	r.decisions = append(r.decisions, in)
	return &OwnerPayoutRequest{ID: in.RequestID, Status: OwnerPayoutStatusQueued, ApprovalDecision: &in.Decision}, nil
}

func (r *payoutRepoStub) GetPayoutRequestByKey(_ context.Context, _ int64, requestID string) (*OwnerPayoutRequest, error) {
	r.lookups++
	if r.lookupErrFrom > 0 && r.lookups >= r.lookupErrFrom {
		return nil, errors.New("db down")
	}
	if r.existing != nil && r.existing.RequestID == requestID && r.lookups >= r.existingFrom {
		cp := *r.existing
		return &cp, nil
	}
	return nil, ErrOwnerPayoutNotFound
}

func (r *payoutRepoStub) CurrentDestination(context.Context, int64, string, string) (*OwnerPayoutDestination, time.Time, error) {
	if r.dest == nil {
		return nil, time.Time{}, ErrOwnerPayoutNoDestination
	}
	now := r.now
	if now.IsZero() {
		now = time.Unix(1_800_000_000, 0).UTC()
	}
	return r.dest, now, nil
}

func (r *payoutRepoStub) SetDestination(_ context.Context, in OwnerPayoutDestinationInput) (*OwnerPayoutDestination, *OwnerPayoutDestination, error) {
	r.set = append(r.set, in)
	at := time.Unix(1_800_000_000, 0).UTC()
	return &OwnerPayoutDestination{ID: int64(len(r.set)), UserID: in.UserID, Network: in.Network, Asset: in.Asset, Address: in.Address,
		TokenAccount: in.TokenAccount, CreatedAt: at, UsableAt: at.Add(24 * time.Hour)}, nil, nil
}

func (r *payoutRepoStub) RevokeDestination(_ context.Context, userID int64, network, asset string, expectedID int64) (*OwnerPayoutDestination, error) {
	r.revoked++
	r.revokeID = append(r.revokeID, expectedID)
	return &OwnerPayoutDestination{ID: expectedID, UserID: userID, Network: network, Asset: asset, Address: "x"}, nil
}

func (r *payoutRepoStub) CreatePayoutRequest(_ context.Context, in OwnerPayoutCreateInput) (*OwnerPayoutRequest, error) {
	r.creates = append(r.creates, in)
	return &OwnerPayoutRequest{ID: 5, RequestID: in.RequestID, Network: in.Network, Asset: in.Asset, AmountCents: in.Amount.Cents, Status: OwnerPayoutStatusQueued,
		DestinationID: in.ExpectedDestinationID}, nil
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

// GetMultiple: no payout setting rows (code defaults).
func (payoutSettingRepo) GetMultiple(context.Context, []string) (map[string]string, error) {
	return map[string]string{}, nil
}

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
	offerArbitrumForTest(t)
	ctx := context.Background()
	evm := map[string]string{"network": OwnerPayoutNetworkArbitrum, "asset": "USDT", "address": "0x5aaeb6053f3e94c9b9a09f33669435e7ef1beaed"}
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
	t.Run("USDC is not offered: refused before re-authentication", func(t *testing.T) {
		s, repo, totp, email := newPayoutTestService(payoutTestUser(t, testPassword, true), nil)
		for _, network := range []string{OwnerPayoutNetworkArbitrum, OwnerPayoutNetworkSolana} {
			r := req(testPassword, "123456")
			r.Network, r.Asset = network, "USDC"
			_, err := s.SetDestination(ctx, 7, r)
			require.ErrorIs(t, err, ErrOwnerPayoutInvalidAsset, network)
		}
		require.Empty(t, totp.codes, "no TOTP attempt is spent")
		require.Empty(t, repo.set)
		require.Empty(t, email.sent)
	})
	// Revoking keeps accepting every known asset (a USDC version, should one
	// ever exist, can still be removed).
	t.Run("revoke re-authenticates", func(t *testing.T) {
		s, repo, _, email := newPayoutTestService(payoutTestUser(t, testPassword, false), nil)
		_, err := s.RevokeDestination(ctx, 7, OwnerPayoutNetworkArbitrum, "USDC", 12, OwnerPayoutReauth{Password: "wrong"})
		require.ErrorIs(t, err, ErrPasswordIncorrect)
		require.Zero(t, repo.revoked)
		_, err = s.RevokeDestination(ctx, 7, OwnerPayoutNetworkArbitrum, "USDC", 12, OwnerPayoutReauth{Password: testPassword})
		require.NoError(t, err)
		require.Equal(t, 1, repo.revoked)
		require.Equal(t, []int64{12}, repo.revokeID, "the expected version reaches the repository")
		require.Len(t, email.sent, 1)
		// An unknown pair keeps the same code with the revoke wording.
		_, err = s.RevokeDestination(ctx, 7, OwnerPayoutNetworkArbitrum, "DAI", 12, OwnerPayoutReauth{Password: testPassword})
		require.ErrorIs(t, err, ErrOwnerPayoutInvalidAsset)
		require.Contains(t, err.Error(), "USDC or USDT")
		require.Equal(t, 1, repo.revoked)
	})
	t.Run("revoke requires the expected version before re-authentication", func(t *testing.T) {
		s, repo, totp, _ := newPayoutTestService(payoutTestUser(t, testPassword, true), nil)
		for _, id := range []int64{0, -1} {
			_, err := s.RevokeDestination(ctx, 7, OwnerPayoutNetworkArbitrum, "USDC", id, OwnerPayoutReauth{Password: testPassword, TOTPCode: "123456"})
			require.ErrorIs(t, err, ErrOwnerPayoutInvalidRequest)
		}
		require.Zero(t, repo.revoked)
		require.Empty(t, totp.codes, "no TOTP attempt is spent on an invalid request")
	})
}

func TestOwnerPayoutSolanaDestination(t *testing.T) {
	ctx := context.Background()
	usdt, ok := OwnerPayoutAsset(OwnerPayoutNetworkSolana, "USDT")
	require.True(t, ok)
	usdc, _ := OwnerPayoutAsset(OwnerPayoutNetworkSolana, "USDC")
	wallet := solanaWallet("payout-wallet")
	ata, err := chain.SolanaATA(wallet, usdt.Contract, chain.SolanaTokenProgram)
	require.NoError(t, err)
	goodATA := &chain.SolanaAccount{Owner: chain.SolanaTokenProgram, Data: tokenAccountData(t, usdt.Contract, wallet, chain.SolanaTokenAccountInitialized)}

	set := func(t *testing.T, sol *fakeSolanaAccounts, address string) (*payoutRepoStub, error) {
		s, repo, _, _ := newPayoutTestService(payoutTestUser(t, testPassword, false), sol)
		_, err := s.SetDestination(ctx, 7, OwnerPayoutDestinationRequest{Network: OwnerPayoutNetworkSolana, Asset: "USDT", Address: address,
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
		"mint":                   {address: usdt.Contract, want: ErrOwnerPayoutAddressForbidden},
		"other mint":             {address: usdc.Contract, want: ErrOwnerPayoutAddressForbidden},
		"non-canonical":          {address: "1" + wallet, want: ErrOwnerPayoutInvalidAddress},
		"not base58":             {address: "0OIl" + wallet[4:], want: ErrOwnerPayoutInvalidAddress},
		"ATA missing":            {accounts: map[string]*chain.SolanaAccount{}, address: wallet, want: ErrOwnerPayoutTokenAccountMiss},
		"ATA wrong program":      {accounts: map[string]*chain.SolanaAccount{ata: {Owner: chain.SolanaSystemProgram, Data: goodATA.Data}}, address: wallet, want: ErrOwnerPayoutTokenAccountBad},
		"ATA wrong mint":         {accounts: map[string]*chain.SolanaAccount{ata: {Owner: chain.SolanaTokenProgram, Data: tokenAccountData(t, usdc.Contract, wallet, 1)}}, address: wallet, want: ErrOwnerPayoutTokenAccountBad},
		"ATA wrong owner":        {accounts: map[string]*chain.SolanaAccount{ata: {Owner: chain.SolanaTokenProgram, Data: tokenAccountData(t, usdt.Contract, solanaWallet("other"), 1)}}, address: wallet, want: ErrOwnerPayoutTokenAccountBad},
		"ATA frozen":             {accounts: map[string]*chain.SolanaAccount{ata: {Owner: chain.SolanaTokenProgram, Data: tokenAccountData(t, usdt.Contract, wallet, chain.SolanaTokenAccountFrozen)}}, address: wallet, want: ErrOwnerPayoutTokenAccountFrzn},
		"ATA uninitialized":      {accounts: map[string]*chain.SolanaAccount{ata: {Owner: chain.SolanaTokenProgram, Data: tokenAccountData(t, usdt.Contract, wallet, 0)}}, address: wallet, want: ErrOwnerPayoutTokenAccountBad},
		"ATA with extensions":    {accounts: map[string]*chain.SolanaAccount{ata: {Owner: chain.SolanaTokenProgram, Data: append(tokenAccountData(t, usdt.Contract, wallet, 1), 0)}}, address: wallet, want: ErrOwnerPayoutTokenAccountBad},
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
		_, err := s.SetDestination(ctx, 7, OwnerPayoutDestinationRequest{Network: OwnerPayoutNetworkSolana, Asset: "USDT", Address: wallet,
			OwnerPayoutReauth: OwnerPayoutReauth{Password: testPassword}})
		require.ErrorIs(t, err, ErrOwnerPayoutChainUnavailable)
		require.Empty(t, repo.set)
	})
	t.Run("no RPC call before re-authentication", func(t *testing.T) {
		sol := &fakeSolanaAccounts{accounts: map[string]*chain.SolanaAccount{ata: goodATA}}
		s, _, _, _ := newPayoutTestService(payoutTestUser(t, testPassword, false), sol)
		_, err := s.SetDestination(ctx, 7, OwnerPayoutDestinationRequest{Network: OwnerPayoutNetworkSolana, Asset: "USDT", Address: wallet,
			OwnerPayoutReauth: OwnerPayoutReauth{Password: "wrong"}})
		require.ErrorIs(t, err, ErrPasswordIncorrect)
		require.Empty(t, sol.calls)
	})
}

func createReq(id, network, asset, amount string, destID int64) OwnerPayoutCreateRequest {
	return OwnerPayoutCreateRequest{RequestID: id, Network: network, Asset: asset, Amount: amount, ExpectedDestinationID: destID}
}

func TestOwnerPayoutCreateRequestValidation(t *testing.T) {
	offerArbitrumForTest(t)
	ctx := context.Background()
	s, repo, _, _ := newPayoutTestService(payoutTestUser(t, testPassword, false), nil)
	repo.dest = &OwnerPayoutDestination{ID: 41, Network: OwnerPayoutNetworkArbitrum, Asset: "USDT", Address: "0x5aAeb6053F3E94C9b9A09f33669435E7Ef1BeAed"}
	view, err := s.CreateRequest(ctx, 7, createReq("9F1C2B9E-6F00-4E43-9C5A-111111111111", OwnerPayoutNetworkArbitrum, "USDT", "12.50", 41))
	require.NoError(t, err)
	require.Equal(t, "12.50", view.Amount)
	require.Equal(t, OwnerPayoutStatusQueued, view.Status)
	require.True(t, view.CanCancel)
	require.Equal(t, OwnerPayoutCreateInput{OwnerUserID: 7, RequestID: "9f1c2b9e-6f00-4e43-9c5a-111111111111", Network: OwnerPayoutNetworkArbitrum,
		Asset: "USDT", Amount: OwnerPayoutAmount{Cents: 1250}, ExpectedDestinationID: 41}, repo.creates[0])
	for _, c := range []struct {
		id, network, asset, amount string
		dest                       int64
		want                       error
	}{
		{"nope", OwnerPayoutNetworkArbitrum, "USDT", "10", 41, ErrOwnerPayoutInvalidRequestID},
		{"9f1c2b9e-6f00-4e43-9c5a-111111111111", "ethereum", "USDC", "10", 41, ErrOwnerPayoutInvalidAsset},
		{"9f1c2b9e-6f00-4e43-9c5a-111111111111", OwnerPayoutNetworkArbitrum, "DAI", "10", 41, ErrOwnerPayoutInvalidAsset},
		{"9f1c2b9e-6f00-4e43-9c5a-111111111111", OwnerPayoutNetworkArbitrum, "USDC", "10", 41, ErrOwnerPayoutInvalidAsset},
		{"9f1c2b9e-6f00-4e43-9c5a-111111111111", OwnerPayoutNetworkSolana, "USDC", "10", 41, ErrOwnerPayoutInvalidAsset},
		{"9f1c2b9e-6f00-4e43-9c5a-111111111111", OwnerPayoutNetworkArbitrum, "USDT", "9.999", 41, ErrOwnerPayoutInvalidAmount},
		{"9f1c2b9e-6f00-4e43-9c5a-111111111111", OwnerPayoutNetworkArbitrum, "USDT", "10", 0, ErrOwnerPayoutInvalidRequest},
		{"9f1c2b9e-6f00-4e43-9c5a-111111111111", OwnerPayoutNetworkArbitrum, "USDT", "10", -41, ErrOwnerPayoutInvalidRequest},
	} {
		_, err := s.CreateRequest(ctx, 7, createReq(c.id, c.network, c.asset, c.amount, c.dest))
		require.ErrorIs(t, err, c.want)
	}
	require.Len(t, repo.creates, 1)
}

// The address version the owner confirmed must be the current one before
// anything else happens (no chain call, no create); a replay compares the
// version as part of the payload.
func TestOwnerPayoutCreateRequestExpectedDestination(t *testing.T) {
	offerArbitrumForTest(t)
	ctx := context.Background()
	const id = "9f1c2b9e-6f00-4e43-9c5a-444444444444"
	s, repo, _, _ := newPayoutTestService(payoutTestUser(t, testPassword, false), nil)
	repo.dest = &OwnerPayoutDestination{ID: 41, Network: OwnerPayoutNetworkArbitrum, Asset: "USDT", Address: "0x5aAeb6053F3E94C9b9A09f33669435E7Ef1BeAed"}
	_, err := s.CreateRequest(ctx, 7, createReq(id, OwnerPayoutNetworkArbitrum, "USDT", "10", 40))
	require.ErrorIs(t, err, ErrOwnerPayoutDestChanged, "replaced since the owner saw it")
	repo.dest = nil
	_, err = s.CreateRequest(ctx, 7, createReq(id, OwnerPayoutNetworkArbitrum, "USDT", "10", 41))
	require.ErrorIs(t, err, ErrOwnerPayoutDestChanged, "removed since the owner saw it")
	require.Empty(t, repo.creates)

	// Replay of a stored request: same version = the stored one; another
	// version = conflict (never re-pointed).
	repo.existing = &OwnerPayoutRequest{ID: 3, RequestID: id, Network: OwnerPayoutNetworkArbitrum, Asset: "USDT", RequestedAmount: "1000",
		DestinationID: 41, AmountCents: 1000, Status: OwnerPayoutStatusPendingApproval}
	view, err := s.CreateRequest(ctx, 7, createReq(id, OwnerPayoutNetworkArbitrum, "USDT", "10", 41))
	require.NoError(t, err)
	require.True(t, view.Replayed)
	require.Equal(t, OwnerPayoutViewStatusProcessing, view.Status, "a replay is projected like any read")
	_, err = s.CreateRequest(ctx, 7, createReq(id, OwnerPayoutNetworkArbitrum, "USDT", "10", 42))
	require.ErrorIs(t, err, ErrOwnerPayoutConflict)
	require.Empty(t, repo.creates)
}

func ptrString(v string) *string { return &v }

// A retry racing its original: the key is not committed at the first
// lookup, the original commits and the address is replaced before the
// pre-check. The answer is the stored request (same payload) or a conflict
// (other payload), never DESTINATION_CHANGED for a payout that exists.
func TestOwnerPayoutCreateRequestRetryRacesOriginal(t *testing.T) {
	offerArbitrumForTest(t)
	ctx := context.Background()
	const id = "9f1c2b9e-6f00-4e43-9c5a-555555555555"
	for _, c := range []struct {
		amount string
		want   error
	}{{"10", nil}, {"11", ErrOwnerPayoutConflict}} {
		s, repo, _, _ := newPayoutTestService(payoutTestUser(t, testPassword, false), nil)
		repo.dest = &OwnerPayoutDestination{ID: 42, Network: OwnerPayoutNetworkArbitrum, Asset: "USDT", Address: "0x5aAeb6053F3E94C9b9A09f33669435E7Ef1BeAed"}
		repo.existing = &OwnerPayoutRequest{ID: 3, RequestID: id, Network: OwnerPayoutNetworkArbitrum, Asset: "USDT", RequestedAmount: "1000",
			DestinationID: 41, AmountCents: 1000}
		repo.existingFrom = 2
		view, err := s.CreateRequest(ctx, 7, createReq(id, OwnerPayoutNetworkArbitrum, "USDT", c.amount, 41))
		if c.want == nil {
			require.NoError(t, err)
			require.True(t, view.Replayed)
			require.Equal(t, int64(3), view.ID)
		} else {
			require.ErrorIs(t, err, c.want)
		}
		require.Equal(t, 2, repo.lookups)
		require.Empty(t, repo.creates)
	}
	// Nothing committed (the second lookup definitely misses): the refusal
	// stands.
	s, repo, _, _ := newPayoutTestService(payoutTestUser(t, testPassword, false), nil)
	repo.dest = &OwnerPayoutDestination{ID: 42, Network: OwnerPayoutNetworkArbitrum, Asset: "USDT"}
	_, err := s.CreateRequest(ctx, 7, createReq(id, OwnerPayoutNetworkArbitrum, "USDT", "10", 41))
	require.ErrorIs(t, err, ErrOwnerPayoutDestChanged)

	// First lookup misses, the address is replaced, the second lookup
	// fails: the outcome is unknown, so a retryable 5xx (the client keeps
	// the request id), never DESTINATION_CHANGED.
	s, repo, _, _ = newPayoutTestService(payoutTestUser(t, testPassword, false), nil)
	repo.dest = &OwnerPayoutDestination{ID: 42, Network: OwnerPayoutNetworkArbitrum, Asset: "USDT"}
	repo.lookupErrFrom = 2
	_, err = s.CreateRequest(ctx, 7, createReq(id, OwnerPayoutNetworkArbitrum, "USDT", "10", 41))
	require.ErrorIs(t, err, ErrOwnerPayoutUnavailable)
	require.NotErrorIs(t, err, ErrOwnerPayoutDestChanged)
	require.GreaterOrEqual(t, infraerrors.Code(err), 500, "not a definite refusal")
	require.Equal(t, 2, repo.lookups)
	require.Empty(t, repo.creates)
}

// A version still cooling by the database clock is refused before any RPC
// call (the repository re-checks under the lock).
func TestOwnerPayoutCreateRequestCoolingBeforeRPC(t *testing.T) {
	ctx := context.Background()
	usdt, _ := OwnerPayoutAsset(OwnerPayoutNetworkSolana, "USDT")
	wallet := solanaWallet("payout-wallet")
	ata, err := chain.SolanaATA(wallet, usdt.Contract, chain.SolanaTokenProgram)
	require.NoError(t, err)
	goodATA := &chain.SolanaAccount{Owner: chain.SolanaTokenProgram, Data: tokenAccountData(t, usdt.Contract, wallet, chain.SolanaTokenAccountInitialized)}
	now := time.Unix(1_800_000_000, 0).UTC()
	for _, c := range []struct {
		usableAt time.Time
		want     error
		rpc      int
	}{{now.Add(time.Second), ErrOwnerPayoutDestChanged, 0}, {now, nil, 2}} {
		sol := &fakeSolanaAccounts{accounts: map[string]*chain.SolanaAccount{ata: goodATA}}
		s, repo, _, _ := newPayoutTestService(payoutTestUser(t, testPassword, false), sol)
		repo.now = now
		repo.dest = &OwnerPayoutDestination{ID: 9, Network: OwnerPayoutNetworkSolana, Asset: "USDT", Address: wallet, TokenAccount: &ata, UsableAt: c.usableAt}
		_, err := s.CreateRequest(ctx, 7, createReq("9f1c2b9e-6f00-4e43-9c5a-666666666666", OwnerPayoutNetworkSolana, "USDT", "10", 9))
		if c.want == nil {
			require.NoError(t, err)
			require.Len(t, repo.creates, 1)
		} else {
			require.ErrorIs(t, err, c.want)
			require.Empty(t, repo.creates)
		}
		require.Len(t, sol.calls, c.rpc)
	}
}

func TestOwnerPayoutCreateInputSamePayload(t *testing.T) {
	in := OwnerPayoutCreateInput{Network: OwnerPayoutNetworkArbitrum, Asset: "USDC", Amount: OwnerPayoutAmount{Cents: 1000}, ExpectedDestinationID: 41}
	stored := &OwnerPayoutRequest{Network: OwnerPayoutNetworkArbitrum, Asset: "USDC", RequestedAmount: "1000", DestinationID: 41}
	require.True(t, in.SamePayload(stored))
	for _, mutate := range []func(*OwnerPayoutRequest){
		func(r *OwnerPayoutRequest) { r.DestinationID = 42 },
		func(r *OwnerPayoutRequest) { r.RequestedAmount = "1001" },
		func(r *OwnerPayoutRequest) { r.Asset = "USDT" },
		func(r *OwnerPayoutRequest) { r.Network = OwnerPayoutNetworkSolana },
	} {
		other := *stored
		mutate(&other)
		require.False(t, in.SamePayload(&other))
	}
}

// The owner never sees the approval step: pending_approval is a neutral
// "processing" that can still be cancelled, a rejection reads as returned
// to available earnings, and nothing about the threshold, the decision,
// its note or its author is in the view.
func TestOwnerPayoutRequestViewProjection(t *testing.T) {
	at := time.Unix(1_800_000_000, 0).UTC()
	rejected, approved := OwnerPayoutDecisionRejected, OwnerPayoutDecisionApproved
	threshold, note := "200.00", "too large for a first payout"
	admin := int64(9)
	for _, c := range []struct {
		name      string
		in        OwnerPayoutRequest
		status    string
		canCancel bool
	}{
		{"pending", OwnerPayoutRequest{Status: OwnerPayoutStatusPendingApproval}, OwnerPayoutViewStatusProcessing, true},
		{"queued", OwnerPayoutRequest{Status: OwnerPayoutStatusQueued}, OwnerPayoutStatusQueued, true},
		{"approved, queued", OwnerPayoutRequest{Status: OwnerPayoutStatusQueued, ApprovalDecision: &approved}, OwnerPayoutStatusQueued, true},
		{"reserved", OwnerPayoutRequest{Status: OwnerPayoutStatusReserved}, OwnerPayoutStatusReserved, false},
		{"signed", OwnerPayoutRequest{Status: OwnerPayoutStatusSigned}, OwnerPayoutStatusSigned, false},
		{"review", OwnerPayoutRequest{Status: OwnerPayoutStatusReview}, OwnerPayoutStatusReview, false},
		{"paid", OwnerPayoutRequest{Status: OwnerPayoutStatusPaid}, OwnerPayoutStatusPaid, false},
		{"owner cancelled", OwnerPayoutRequest{Status: OwnerPayoutStatusCancelled, CancelledAt: &at}, OwnerPayoutStatusCancelled, false},
		{"rejected", OwnerPayoutRequest{Status: OwnerPayoutStatusCancelled, CancelledAt: &at, ApprovalDecision: &rejected}, OwnerPayoutStatusRefunded, false},
	} {
		c.in.ApprovalThresholdAtCreate, c.in.DecisionNote, c.in.DecidedByAdminID, c.in.DecidedByAdminEmail = &threshold, &note, &admin, "admin@example.com"
		v := ownerPayoutRequestView(&c.in)
		require.Equal(t, c.status, v.Status, c.name)
		require.Equal(t, c.canCancel, v.CanCancel, c.name)
		raw, err := json.Marshal(v)
		require.NoError(t, err)
		for _, leak := range []string{"threshold", "approv", "decision", "decided", "note", "admin", "quota", "200.00", "pending", "reject", "review_"} {
			require.NotContains(t, strings.ToLower(string(raw)), leak, c.name)
		}
		if c.name == "rejected" {
			require.Equal(t, &at, v.RefundedAt)
			require.Nil(t, v.CancelledAt)
		}
	}
}

func TestOwnerPayoutConfigOnlyMinimum(t *testing.T) {
	s := &OwnerPayoutService{}
	v, err := s.Config(context.Background())
	require.NoError(t, err)
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	require.JSONEq(t, `{"requests_open":false,"min_usd":"10.00","networks":["solana-mainnet"],"assets":["USDT"]}`, string(raw))
}

func TestOwnerPayoutDecideValidation(t *testing.T) {
	ctx := context.Background()
	s, repo, _, _ := newPayoutTestService(payoutTestUser(t, testPassword, false), nil)
	long := strings.Repeat("长", OwnerPayoutDecisionNoteMaxChars+1)
	exact := strings.Repeat("长", OwnerPayoutDecisionNoteMaxChars)
	blank := "  \t "
	for _, c := range []struct {
		admin, id int64
		decision  string
		note      *string
		want      error
	}{
		{0, 5, OwnerPayoutDecisionApproved, nil, ErrOwnerPayoutInvalidDecision},
		{9, 0, OwnerPayoutDecisionApproved, nil, ErrOwnerPayoutNotFound},
		{9, 5, "maybe", nil, ErrOwnerPayoutInvalidDecision},
		{9, 5, OwnerPayoutDecisionRejected, &long, ErrOwnerPayoutInvalidDecision},
	} {
		_, err := s.DecideRequest(ctx, c.admin, c.id, c.decision, c.note)
		require.ErrorIs(t, err, c.want)
	}
	require.Empty(t, repo.decisions)
	_, err := s.DecideRequest(ctx, 9, 5, OwnerPayoutDecisionRejected, &exact)
	require.NoError(t, err)
	_, err = s.DecideRequest(ctx, 9, 5, OwnerPayoutDecisionApproved, &blank)
	require.NoError(t, err)
	require.Len(t, repo.decisions, 2)
	require.Equal(t, exact, *repo.decisions[0].Note)
	require.Nil(t, repo.decisions[1].Note, "a blank note is no note")
	require.Equal(t, int64(9), repo.decisions[1].AdminUserID)
}

// B1: a Solana request re-checks the wallet and its canonical ATA before the
// debit (fail closed without a reader); a replay of a committed request
// returns it without any chain call.
func TestOwnerPayoutCreateRequestSolanaRecheck(t *testing.T) {
	ctx := context.Background()
	usdt, _ := OwnerPayoutAsset(OwnerPayoutNetworkSolana, "USDT")
	wallet := solanaWallet("payout-wallet")
	ata, err := chain.SolanaATA(wallet, usdt.Contract, chain.SolanaTokenProgram)
	require.NoError(t, err)
	goodATA := &chain.SolanaAccount{Owner: chain.SolanaTokenProgram, Data: tokenAccountData(t, usdt.Contract, wallet, chain.SolanaTokenAccountInitialized)}
	dest := &OwnerPayoutDestination{ID: 9, Network: OwnerPayoutNetworkSolana, Asset: "USDT", Address: wallet, TokenAccount: &ata}
	const id = "9f1c2b9e-6f00-4e43-9c5a-333333333333"
	create := func(sol *fakeSolanaAccounts, d *OwnerPayoutDestination) (*payoutRepoStub, error) {
		s, repo, _, _ := newPayoutTestService(payoutTestUser(t, testPassword, false), sol)
		repo.dest = d
		_, err := s.CreateRequest(ctx, 7, createReq(id, OwnerPayoutNetworkSolana, "USDT", "all", d.ID))
		return repo, err
	}

	repo, err := create(nil, dest)
	require.ErrorIs(t, err, ErrOwnerPayoutChainUnavailable, "no reader: fail closed")
	require.Empty(t, repo.creates)
	okSol := &fakeSolanaAccounts{accounts: map[string]*chain.SolanaAccount{ata: goodATA}}
	repo, err = create(okSol, dest)
	require.NoError(t, err)
	require.Equal(t, int64(9), repo.creates[0].ExpectedDestinationID)
	require.Equal(t, []string{wallet, ata}, okSol.calls, "the expected version's wallet and ATA are checked")
	// A stale expected version never reaches the chain.
	staleSol := &fakeSolanaAccounts{accounts: map[string]*chain.SolanaAccount{ata: goodATA}}
	s0, repo0, _, _ := newPayoutTestService(payoutTestUser(t, testPassword, false), staleSol)
	repo0.dest = dest
	_, err = s0.CreateRequest(ctx, 7, createReq(id, OwnerPayoutNetworkSolana, "USDT", "all", 8))
	require.ErrorIs(t, err, ErrOwnerPayoutDestChanged)
	require.Empty(t, staleSol.calls)
	require.Empty(t, repo0.creates)
	repo, err = create(&fakeSolanaAccounts{accounts: map[string]*chain.SolanaAccount{}}, dest)
	require.ErrorIs(t, err, ErrOwnerPayoutTokenAccountMiss, "ATA closed since the address was set")
	require.Empty(t, repo.creates)
	frozen := &chain.SolanaAccount{Owner: chain.SolanaTokenProgram, Data: tokenAccountData(t, usdt.Contract, wallet, chain.SolanaTokenAccountFrozen)}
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
	repo.existing = &OwnerPayoutRequest{ID: 3, RequestID: id, Network: OwnerPayoutNetworkSolana, Asset: "USDT", RequestedAmount: "all", AmountCents: 1500,
		DestinationID: 9}
	view, err := s.CreateRequest(ctx, 7, createReq(id, OwnerPayoutNetworkSolana, "USDT", "all", 9))
	require.NoError(t, err)
	require.True(t, view.Replayed)
	require.Equal(t, "15.00", view.Amount)
	require.Empty(t, sol.calls)
	require.Empty(t, repo.creates)
	_, err = s.CreateRequest(ctx, 7, createReq(id, OwnerPayoutNetworkSolana, "USDT", "15", 9))
	require.ErrorIs(t, err, ErrOwnerPayoutConflict)
	_, err = s.CreateRequest(ctx, 7, createReq(id, OwnerPayoutNetworkSolana, "USDT", "all", 10))
	require.ErrorIs(t, err, ErrOwnerPayoutConflict, "another address version is another payload")
	require.Empty(t, sol.calls)
}

// offerArbitrumForTest offers Arbitrum One again for one test: the EVM
// path stays in the code (only the offer was dropped, 2026-12-06), so the
// tests written against it keep exercising it.
func offerArbitrumForTest(t *testing.T) {
	t.Helper()
	prev := OwnerPayoutOfferedNetworks
	OwnerPayoutOfferedNetworks = []string{OwnerPayoutNetworkArbitrum, OwnerPayoutNetworkSolana}
	t.Cleanup(func() { OwnerPayoutOfferedNetworks = prev })
}

// Solana USDT only: the config offers exactly OwnerPayoutOfferedNetworks ×
// OwnerPayoutOfferedAssets; the offered lookup refuses Arbitrum One and
// USDC while the known-asset lookup (reads, revoke, payer) still finds
// them.
func TestOwnerPayoutOfferedAssets(t *testing.T) {
	require.Equal(t, []string{"USDT"}, OwnerPayoutOfferedAssets)
	require.Equal(t, []string{OwnerPayoutNetworkSolana}, OwnerPayoutOfferedNetworks)
	s, _, _, _ := newPayoutTestService(payoutTestUser(t, testPassword, false), nil)
	cfg, err := s.Config(context.Background())
	require.NoError(t, err)
	require.Equal(t, []string{"USDT"}, cfg.Assets)
	require.Equal(t, []string{OwnerPayoutNetworkSolana}, cfg.Networks)
	cfg.Assets[0], cfg.Networks[0] = "X", "Y"
	require.Equal(t, []string{"USDT"}, OwnerPayoutOfferedAssets, "the view is a copy")
	require.Equal(t, []string{OwnerPayoutNetworkSolana}, OwnerPayoutOfferedNetworks, "the view is a copy")
	_, ok := OwnerPayoutOfferedAsset(OwnerPayoutNetworkSolana, "USDT")
	require.True(t, ok)
	for _, c := range [][2]string{{OwnerPayoutNetworkSolana, "USDC"}, {OwnerPayoutNetworkArbitrum, "USDT"}, {OwnerPayoutNetworkArbitrum, "USDC"}, {"ethereum", "USDT"}} {
		_, ok := OwnerPayoutOfferedAsset(c[0], c[1])
		require.False(t, ok, c)
	}
	for _, network := range []string{OwnerPayoutNetworkArbitrum, OwnerPayoutNetworkSolana} {
		for _, asset := range []string{"USDC", "USDT"} {
			_, ok := OwnerPayoutAsset(network, asset)
			require.True(t, ok, network+" "+asset)
		}
	}
}

// Arbitrum One is not offered: a new address or request is refused before
// re-authentication, any RPC and any write; removing an existing Arbitrum
// address still works.
func TestOwnerPayoutArbitrumNotOffered(t *testing.T) {
	ctx := context.Background()
	const evm = "0x5aAeb6053F3E94C9b9A09f33669435E7Ef1BeAed"
	sol := &fakeSolanaAccounts{}
	s, repo, totp, email := newPayoutTestService(payoutTestUser(t, testPassword, true), sol)
	_, err := s.SetDestination(ctx, 7, OwnerPayoutDestinationRequest{Network: OwnerPayoutNetworkArbitrum, Asset: "USDT", Address: evm,
		OwnerPayoutReauth: OwnerPayoutReauth{Password: testPassword, TOTPCode: "123456"}})
	require.ErrorIs(t, err, ErrOwnerPayoutInvalidAsset)
	require.Contains(t, err.Error(), "solana-mainnet")
	require.Empty(t, totp.codes, "no TOTP attempt is spent")
	require.Empty(t, repo.set)
	require.Empty(t, email.sent)

	repo.dest = &OwnerPayoutDestination{ID: 41, Network: OwnerPayoutNetworkArbitrum, Asset: "USDT", Address: evm}
	_, err = s.CreateRequest(ctx, 7, createReq("9f1c2b9e-6f00-4e43-9c5a-777777777777", OwnerPayoutNetworkArbitrum, "USDT", "10", 41))
	require.ErrorIs(t, err, ErrOwnerPayoutInvalidAsset)
	require.Zero(t, repo.lookups, "no replay lookup")
	require.Empty(t, repo.creates)
	require.Empty(t, sol.calls)

	revoked, err := s.RevokeDestination(ctx, 7, OwnerPayoutNetworkArbitrum, "USDT", 12, OwnerPayoutReauth{Password: testPassword, TOTPCode: "123456"})
	require.NoError(t, err)
	require.NotNil(t, revoked)
	require.Equal(t, 1, repo.revoked)
	require.Equal(t, []int64{12}, repo.revokeID)
}
