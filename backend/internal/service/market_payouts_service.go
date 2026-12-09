package service

import (
	"context"
	"errors"
	"fmt"
	"html"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/chain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"go.uber.org/zap"
)

// OwnerPayoutTOTPVerifier verifies a user's TOTP code (rate limited).
type OwnerPayoutTOTPVerifier interface {
	VerifyCode(ctx context.Context, userID int64, code string) error
}

// OwnerPayoutEmailSender sends one notice.
type OwnerPayoutEmailSender interface {
	SendEmail(ctx context.Context, to, subject, body string) error
}

// OwnerPayoutSolanaAccounts reads Solana accounts ((nil, nil) = no account).
type OwnerPayoutSolanaAccounts interface {
	GetAccount(ctx context.Context, address, commitment string) (*chain.SolanaAccount, error)
}

// OwnerPayoutUserReader loads the signed-in user for re-authentication.
type OwnerPayoutUserReader interface {
	GetByID(ctx context.Context, id int64) (*User, error)
}

const ownerPayoutNoticeTimeout = 20 * time.Second

type OwnerPayoutService struct {
	repo        OwnerPayoutRepository
	settingRepo SettingRepository
	users       OwnerPayoutUserReader
	totp        OwnerPayoutTOTPVerifier
	email       OwnerPayoutEmailSender
	solana      OwnerPayoutSolanaAccounts
	// notify runs the email notice (nil = in a goroutine); tests swap it.
	notify func(func())
}

// NewOwnerPayoutService wires the service. The Solana account reader is
// built from crypto_pay.solana_rpc_url (independent of the deposit master
// switch); without it Solana addresses are rejected as "chain unavailable".
func NewOwnerPayoutService(repo OwnerPayoutRepository, settingRepo SettingRepository, userRepo UserRepository, totpService *TotpService, emailService *EmailService, cfg *config.Config) *OwnerPayoutService {
	s := &OwnerPayoutService{repo: repo, settingRepo: settingRepo, users: userRepo}
	if totpService != nil {
		s.totp = totpService
	}
	if emailService != nil {
		s.email = emailService
	}
	if cfg != nil {
		if url := strings.TrimSpace(cfg.CryptoPay.SolanaRPCURL); url != "" {
			if r, err := chain.NewSolanaAccountReader(chain.RPCOptions{URL: url, Timeout: 15 * time.Second}); err == nil {
				s.solana = r
			} else {
				logger.L().Warn("owner payouts: solana account reader not configured")
			}
		}
	}
	return s
}

func (s *OwnerPayoutService) ready() error {
	if s == nil || s.repo == nil {
		return ErrOwnerPayoutUnavailable
	}
	return nil
}

// Settings reads the payout settings (defaults for missing rows).
func (s *OwnerPayoutService) Settings(ctx context.Context) (OwnerPayoutSettings, error) {
	if s == nil || s.settingRepo == nil {
		return ParseOwnerPayoutSettings(nil), nil
	}
	values, err := s.settingRepo.GetMultiple(ctx, OwnerPayoutSettingKeys())
	if err != nil {
		return OwnerPayoutSettings{}, err
	}
	return ParseOwnerPayoutSettings(values), nil
}

// RequestsOpen: whether owners may create payout requests, i.e. the admin
// switch owner_payout_enabled (missing row = off). The switch also gates
// the payer's signing (chain state payouts_enabled mirror), so turning it
// off stops new requests and new signatures together.
func (s *OwnerPayoutService) RequestsOpen(ctx context.Context) (bool, error) {
	st, err := s.Settings(ctx)
	if err != nil {
		return false, err
	}
	return st.Enabled, nil
}

// UpdateSettings validates and stores every payout setting (admin).
func (s *OwnerPayoutService) UpdateSettings(ctx context.Context, in OwnerPayoutSettings) (OwnerPayoutSettings, error) {
	if err := s.ready(); err != nil {
		return OwnerPayoutSettings{}, err
	}
	if err := in.Validate(); err != nil {
		return OwnerPayoutSettings{}, err
	}
	if err := s.repo.UpdatePayoutSettings(ctx, map[string]string{
		SettingKeyOwnerPayoutEnabled:           strconv.FormatBool(in.Enabled),
		SettingKeyOwnerPayoutMinUSD:            in.MinUSD.String(),
		SettingKeyOwnerPayoutApprovalThreshold: in.ApprovalThresholdUSD.String(),
	}); err != nil {
		return OwnerPayoutSettings{}, err
	}
	return s.Settings(ctx)
}

// OwnerPayoutReauth is the re-authentication of an address change: the
// account password, plus the TOTP code when two-factor is enabled.
type OwnerPayoutReauth struct {
	Password string
	TOTPCode string
}

// reauthenticate returns the user after the password (and TOTP) checks.
func (s *OwnerPayoutService) reauthenticate(ctx context.Context, userID int64, in OwnerPayoutReauth) (*User, error) {
	if s.users == nil {
		return nil, ErrOwnerPayoutUnavailable
	}
	user, err := s.users.GetByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	if user.PasswordHash == "" {
		return nil, ErrOwnerPayoutPasswordNotSet
	}
	if in.Password == "" {
		return nil, ErrPasswordRequired
	}
	if !user.CheckPassword(in.Password) {
		return nil, ErrPasswordIncorrect
	}
	if user.TotpEnabled {
		code := strings.TrimSpace(in.TOTPCode)
		if code == "" {
			return nil, ErrOwnerPayoutTOTPRequired
		}
		if s.totp == nil {
			return nil, ErrOwnerPayoutUnavailable
		}
		if err := s.totp.VerifyCode(ctx, userID, code); err != nil {
			return nil, err
		}
	}
	return user, nil
}

// ValidateEVMPayoutAddress checks the original input (EIP-55 when mixed
// case), rejects the zero address and the token contracts, and returns the
// checksummed address.
func ValidateEVMPayoutAddress(input string) (string, error) {
	addr, err := chain.ParseEVMPayoutAddress(strings.TrimSpace(input))
	if errors.Is(err, chain.ErrEVMChecksum) {
		return "", ErrOwnerPayoutAddressChecksum
	}
	if err != nil {
		return "", ErrOwnerPayoutInvalidAddress
	}
	lower := strings.ToLower(addr)
	if lower == "0x0000000000000000000000000000000000000000" {
		return "", ErrOwnerPayoutAddressForbidden
	}
	for _, a := range chain.MainnetAssets() {
		if a.Network.Family() == chain.FamilyEVM && strings.ToLower(a.Contract) == lower {
			return "", ErrOwnerPayoutAddressForbidden
		}
	}
	return addr, nil
}

// solanaReservedAddresses cannot be payout wallets.
func solanaReservedAddress(addr string) bool {
	switch addr {
	case chain.SolanaSystemProgram, chain.SolanaTokenProgram, chain.AssociatedTokenProgram:
		return true
	}
	for _, a := range chain.MainnetAssets() {
		if a.Network.Family() == chain.FamilySolana && a.Contract == addr {
			return true
		}
	}
	return false
}

// validateSolanaPayoutAddress: canonical base58 of 32 bytes on the ed25519
// curve; any existing account at the address must be a plain System-owned,
// non-executable wallet; the canonical ATA (owner + mint + classic Token
// Program) must exist, be owned by the Token Program, hold this mint for
// this owner and be initialized (not frozen). Returns the address and ATA.
func (s *OwnerPayoutService) validateSolanaPayoutAddress(ctx context.Context, asset chain.Asset, input string) (string, string, error) {
	addr := strings.TrimSpace(input)
	raw, err := chain.DecodeSolanaPubkey(addr)
	if err != nil {
		return "", "", ErrOwnerPayoutInvalidAddress
	}
	if solanaReservedAddress(addr) {
		return "", "", ErrOwnerPayoutAddressForbidden
	}
	if !chain.IsOnEd25519Curve(raw) {
		return "", "", ErrOwnerPayoutAddressNotWallet
	}
	ata, err := chain.SolanaATA(addr, asset.Contract, chain.SolanaTokenProgram)
	if err != nil {
		return "", "", ErrOwnerPayoutInvalidAddress
	}
	if s.solana == nil {
		return "", "", ErrOwnerPayoutChainUnavailable
	}
	acct, err := s.solana.GetAccount(ctx, addr, chain.CommitmentConfirmed)
	if err != nil {
		logger.L().Warn("owner payouts: solana getAccountInfo failed", zap.String("role", "wallet"), zap.Error(err))
		return "", "", ErrOwnerPayoutChainUnavailable
	}
	// A plain wallet: System-owned, not executable, no data (a nonce or
	// other System-owned data account is not a payout wallet).
	if acct != nil && (acct.Executable || acct.Owner != chain.SolanaSystemProgram || len(acct.Data) != 0) {
		return "", "", ErrOwnerPayoutAddressNotWallet
	}
	tokenAcct, err := s.solana.GetAccount(ctx, ata, chain.CommitmentConfirmed)
	if err != nil {
		logger.L().Warn("owner payouts: solana getAccountInfo failed", zap.String("role", "token_account"), zap.Error(err))
		return "", "", ErrOwnerPayoutChainUnavailable
	}
	if tokenAcct == nil {
		return "", "", ErrOwnerPayoutTokenAccountMiss
	}
	if tokenAcct.Owner != chain.SolanaTokenProgram || tokenAcct.Executable {
		return "", "", ErrOwnerPayoutTokenAccountBad
	}
	parsed, err := chain.ParseSolanaTokenAccount(tokenAcct.Data)
	if err != nil || parsed.Mint != asset.Contract || parsed.Owner != addr {
		return "", "", ErrOwnerPayoutTokenAccountBad
	}
	switch parsed.State {
	case chain.SolanaTokenAccountInitialized:
	case chain.SolanaTokenAccountFrozen:
		return "", "", ErrOwnerPayoutTokenAccountFrzn
	default:
		return "", "", ErrOwnerPayoutTokenAccountBad
	}
	return addr, ata, nil
}

// OwnerPayoutDestinationRequest is PUT /hosted/payouts/destinations.
type OwnerPayoutDestinationRequest struct {
	Network string
	Asset   string
	Address string
	OwnerPayoutReauth
}

// OwnerPayoutDestinationsView is GET /hosted/payouts/destinations.
type OwnerPayoutDestinationsView struct {
	Items []OwnerPayoutDestinationView `json:"items"`
	AsOf  time.Time                    `json:"as_of"`
}

type OwnerPayoutDestinationView struct {
	ID           int64     `json:"id"`
	Network      string    `json:"network"`
	Asset        string    `json:"asset"`
	Address      string    `json:"address"`
	TokenAccount *string   `json:"token_account"`
	CreatedAt    time.Time `json:"created_at"`
	UsableAt     time.Time `json:"usable_at"`
	// Usable: usable_at ≤ as_of (the database time of the read).
	Usable bool `json:"usable"`
}

func ownerPayoutDestinationView(d OwnerPayoutDestination, asOf time.Time) OwnerPayoutDestinationView {
	return OwnerPayoutDestinationView{ID: d.ID, Network: d.Network, Asset: d.Asset, Address: d.Address, TokenAccount: d.TokenAccount,
		CreatedAt: d.CreatedAt, UsableAt: d.UsableAt, Usable: !d.UsableAt.After(asOf)}
}

// Destinations lists the user's current address versions.
func (s *OwnerPayoutService) Destinations(ctx context.Context, userID int64) (*OwnerPayoutDestinationsView, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	rows, asOf, err := s.repo.CurrentDestinations(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := &OwnerPayoutDestinationsView{Items: make([]OwnerPayoutDestinationView, 0, len(rows)), AsOf: asOf}
	for _, d := range rows {
		out.Items = append(out.Items, ownerPayoutDestinationView(d, asOf))
	}
	return out, nil
}

// SetDestination validates the address, re-authenticates and stores a new
// version (24 h cooldown by the database clock), then emails a notice.
// Order: cheap format checks → re-authentication → chain checks → store.
func (s *OwnerPayoutService) SetDestination(ctx context.Context, userID int64, in OwnerPayoutDestinationRequest) (*OwnerPayoutDestinationView, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	asset, ok := OwnerPayoutOfferedAsset(strings.TrimSpace(in.Network), strings.TrimSpace(in.Asset))
	if !ok {
		return nil, ErrOwnerPayoutInvalidAsset
	}
	var evmAddr string
	if asset.Network.Family() == chain.FamilyEVM {
		addr, err := ValidateEVMPayoutAddress(in.Address)
		if err != nil {
			return nil, err
		}
		evmAddr = addr
	} else {
		raw, err := chain.DecodeSolanaPubkey(strings.TrimSpace(in.Address))
		if err != nil {
			return nil, ErrOwnerPayoutInvalidAddress
		}
		if !chain.IsOnEd25519Curve(raw) {
			return nil, ErrOwnerPayoutAddressNotWallet
		}
	}
	user, err := s.reauthenticate(ctx, userID, in.OwnerPayoutReauth)
	if err != nil {
		return nil, err
	}
	input := OwnerPayoutDestinationInput{UserID: userID, Network: string(asset.Network), Asset: asset.Symbol, Address: evmAddr}
	if asset.Network.Family() == chain.FamilySolana {
		addr, ata, err := s.validateSolanaPayoutAddress(ctx, asset, in.Address)
		if err != nil {
			return nil, err
		}
		input.Address = addr
		input.TokenAccount = &ata
	}
	created, previous, err := s.repo.SetDestination(ctx, input)
	if err != nil {
		return nil, err
	}
	logger.L().Info("owner payout destination set",
		zap.Int64("user_id", userID), zap.Int64("destination_id", created.ID),
		zap.String("network", created.Network), zap.String("asset", created.Asset), zap.Bool("replaced", previous != nil))
	s.sendNotice(ctx, user, "收款地址已更新 / Payout address changed", ownerPayoutSetNoticeBody(created))
	view := ownerPayoutDestinationView(*created, created.CreatedAt)
	return &view, nil
}

// RevokeDestination revokes the current version of (network, asset) when
// it is expectedID, the version the owner saw (ErrOwnerPayoutDestChanged
// otherwise: nothing is revoked).
func (s *OwnerPayoutService) RevokeDestination(ctx context.Context, userID int64, network, assetSymbol string, expectedID int64, reauth OwnerPayoutReauth) (*OwnerPayoutDestination, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	asset, ok := OwnerPayoutAsset(strings.TrimSpace(network), strings.TrimSpace(assetSymbol))
	if !ok {
		return nil, ErrOwnerPayoutUnknownAsset
	}
	if expectedID <= 0 {
		return nil, ErrOwnerPayoutInvalidRequest
	}
	user, err := s.reauthenticate(ctx, userID, reauth)
	if err != nil {
		return nil, err
	}
	revoked, err := s.repo.RevokeDestination(ctx, userID, string(asset.Network), asset.Symbol, expectedID)
	if err != nil {
		return nil, err
	}
	logger.L().Info("owner payout destination revoked",
		zap.Int64("user_id", userID), zap.Int64("destination_id", revoked.ID),
		zap.String("network", revoked.Network), zap.String("asset", revoked.Asset))
	s.sendNotice(ctx, user, "收款地址已删除 / Payout address removed", ownerPayoutRevokeNoticeBody(revoked))
	return revoked, nil
}

// sendNotice emails the user's verified address in the background; a
// failure is logged and never fails the change. Synthetic (third-party
// login) addresses are skipped.
func (s *OwnerPayoutService) sendNotice(ctx context.Context, user *User, subject, body string) {
	if s.email == nil || user == nil {
		return
	}
	to := strings.TrimSpace(user.Email)
	if to == "" || strings.HasSuffix(strings.ToLower(to), ".invalid") {
		return
	}
	siteName := "SAiAi"
	if s.settingRepo != nil {
		if v, err := s.settingRepo.GetValue(ctx, SettingKeySiteName); err == nil && strings.TrimSpace(v) != "" {
			siteName = strings.TrimSpace(v)
		}
	}
	userID := user.ID
	send := func() {
		sendCtx, cancel := context.WithTimeout(context.Background(), ownerPayoutNoticeTimeout)
		defer cancel()
		if err := s.email.SendEmail(sendCtx, to, EmailSubject(siteName, subject), body); err != nil {
			logger.L().Warn("owner payout address notice not sent", zap.Int64("user_id", userID), zap.Error(err))
		}
	}
	if s.notify != nil {
		s.notify(send)
		return
	}
	go send()
}

func ownerPayoutSetNoticeBody(d *OwnerPayoutDestination) string {
	return fmt.Sprintf(`<p>你的号主收款地址已更新 / Your payout address was changed.</p>
<p>网络 / Network: %s<br>币种 / Asset: %s<br>地址 / Address: %s<br>设置时间 / Set at (UTC): %s<br>可用于提现 / Usable from (UTC): %s</p>
<p>如果这不是你本人操作，请立即修改密码并删除该地址。<br>If this was not you, change your password and remove this address now.</p>`,
		html.EscapeString(d.Network), html.EscapeString(d.Asset), html.EscapeString(d.Address),
		d.CreatedAt.UTC().Format(time.RFC3339), d.UsableAt.UTC().Format(time.RFC3339))
}

func ownerPayoutRevokeNoticeBody(d *OwnerPayoutDestination) string {
	return fmt.Sprintf(`<p>你的号主收款地址已删除 / Your payout address was removed.</p>
<p>网络 / Network: %s<br>币种 / Asset: %s<br>地址 / Address: %s</p>
<p>如果这不是你本人操作，请立即修改密码。<br>If this was not you, change your password now.</p>`,
		html.EscapeString(d.Network), html.EscapeString(d.Asset), html.EscapeString(d.Address))
}

// OwnerPayoutRequestView is the owner's view of a request. It never says
// anything about the approval threshold, a review by an administrator, the
// decision, its note or its author:
//   - pending_approval is shown as "processing" (a neutral 处理中);
//   - a rejected request (cancelled with decision rejected) is shown as
//     "refunded": the amount is back in available earnings (RefundedAt =
//     the time it was returned, CancelledAt nil).
//
// CanCancel is the server's answer to "may the owner cancel it now"
// (pending approval or queued: nothing claimed yet).
type OwnerPayoutRequestView struct {
	ID          int64      `json:"id"`
	RequestID   string     `json:"request_id"`
	Network     string     `json:"network"`
	Asset       string     `json:"asset"`
	Address     string     `json:"address"`
	Amount      string     `json:"amount"`
	Status      string     `json:"status"`
	CanCancel   bool       `json:"can_cancel"`
	FinalTxID   *string    `json:"final_tx_id"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	PaidAt      *time.Time `json:"paid_at"`
	RefundedAt  *time.Time `json:"refunded_at"`
	CancelledAt *time.Time `json:"cancelled_at"`
	Replayed    bool       `json:"replayed"`
}

// OwnerPayoutViewStatusProcessing is the owner-facing status of a request
// waiting for an administrator.
const OwnerPayoutViewStatusProcessing = "processing"

// OwnerPayoutCancellable reports a status the owner may cancel (nothing
// claimed yet).
func OwnerPayoutCancellable(status string) bool {
	return status == OwnerPayoutStatusPendingApproval || status == OwnerPayoutStatusQueued
}

func ownerPayoutRequestView(r *OwnerPayoutRequest) *OwnerPayoutRequestView {
	v := &OwnerPayoutRequestView{ID: r.ID, RequestID: r.RequestID, Network: r.Network, Asset: r.Asset, Address: r.Address,
		Amount: OwnerPayoutCentsDecimal(r.AmountCents).StringFixed(2), Status: r.Status, CanCancel: OwnerPayoutCancellable(r.Status),
		FinalTxID: r.FinalTxID, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, PaidAt: r.PaidAt, RefundedAt: r.RefundedAt,
		CancelledAt: r.CancelledAt, Replayed: r.Replayed}
	switch {
	case r.Status == OwnerPayoutStatusPendingApproval:
		v.Status = OwnerPayoutViewStatusProcessing
	case r.Status == OwnerPayoutStatusCancelled && r.ApprovalDecision != nil && *r.ApprovalDecision == OwnerPayoutDecisionRejected:
		v.Status = OwnerPayoutStatusRefunded
		v.RefundedAt, v.CancelledAt = r.CancelledAt, nil
	}
	return v
}

// OwnerPayoutCreateRequest is POST /hosted/payouts. ExpectedDestinationID
// is the address version the owner confirmed.
type OwnerPayoutCreateRequest struct {
	RequestID             string
	Network               string
	Asset                 string
	Amount                string
	ExpectedDestinationID int64
}

// CreateRequest validates and stores a payout request. The address version
// the owner confirmed must still be the current one: it is compared before
// any chain call (Solana re-checks the wallet and ATA of exactly that
// version) and again, authoritatively, under the wallet lock.
func (s *OwnerPayoutService) CreateRequest(ctx context.Context, ownerUserID int64, req OwnerPayoutCreateRequest) (*OwnerPayoutRequestView, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	asset, ok := OwnerPayoutOfferedAsset(strings.TrimSpace(req.Network), strings.TrimSpace(req.Asset))
	if !ok {
		return nil, ErrOwnerPayoutInvalidAsset
	}
	requestID, err := NormalizeOwnerEarningRequestID(req.RequestID)
	if err != nil {
		return nil, ErrOwnerPayoutInvalidRequestID
	}
	amount, err := ParseOwnerPayoutAmount(req.Amount)
	if err != nil {
		return nil, err
	}
	if req.ExpectedDestinationID <= 0 {
		return nil, ErrOwnerPayoutInvalidRequest
	}
	in := OwnerPayoutCreateInput{OwnerUserID: ownerUserID, RequestID: requestID, Network: string(asset.Network), Asset: asset.Symbol, Amount: amount,
		ExpectedDestinationID: req.ExpectedDestinationID}
	// A replay of a committed request returns it without any chain check
	// (the repository repeats this lookup under the wallet lock).
	if view, found, err := s.replayed(ctx, in); err != nil || found {
		return view, err
	}
	if err := s.checkExpectedDestination(ctx, asset, in); err != nil {
		// The same submission may have committed meanwhile (a retry racing
		// its original, then the address changed): answer it as a replay,
		// never as a refusal of a payout that exists.
		// Only a lookup that definitely finds nothing lets the refusal stand;
		// a failed lookup leaves the outcome open (retryable 5xx: the client
		// keeps the request id and retries the same payload).
		view, found, rerr := s.replayed(ctx, in)
		switch {
		case found:
			return view, rerr
		case rerr != nil:
			logger.L().Warn("owner payout: replay lookup after a refused pre-check failed",
				zap.Int64("owner_user_id", in.OwnerUserID), zap.Error(rerr))
			return nil, ErrOwnerPayoutUnavailable
		}
		return nil, err
	}
	rec, err := s.repo.CreatePayoutRequest(ctx, in)
	if err != nil {
		return nil, err
	}
	if !rec.Replayed {
		logger.L().Info("owner payout requested", zap.Int64("owner_user_id", ownerUserID), zap.Int64("payout_id", rec.ID),
			zap.String("network", rec.Network), zap.String("asset", rec.Asset), zap.Int64("amount_cents", rec.AmountCents))
	}
	return ownerPayoutRequestView(rec), nil
}

// replayed looks up the owner's request with this key: found with the same
// payload = the stored request (replayed), found with another payload =
// ErrOwnerPayoutConflict, not found = (nil, false, nil).
func (s *OwnerPayoutService) replayed(ctx context.Context, in OwnerPayoutCreateInput) (*OwnerPayoutRequestView, bool, error) {
	existing, err := s.repo.GetPayoutRequestByKey(ctx, in.OwnerUserID, in.RequestID)
	switch {
	case errors.Is(err, ErrOwnerPayoutNotFound):
		return nil, false, nil
	case err != nil:
		return nil, false, err
	case !in.SamePayload(existing):
		return nil, true, ErrOwnerPayoutConflict
	}
	existing.Replayed = true
	return ownerPayoutRequestView(existing), true, nil
}

// checkExpectedDestination: the version the owner confirmed must be the
// current one (a stale view never reaches the chain check or the debit);
// Solana re-checks the wallet and canonical token account of exactly that
// version (they may have been closed or frozen since the address was set;
// no reader = fail closed). A version not usable yet by the database clock
// is refused before any RPC call. The repository repeats the version and
// usability check under the wallet lock.
func (s *OwnerPayoutService) checkExpectedDestination(ctx context.Context, asset chain.Asset, in OwnerPayoutCreateInput) error {
	dest, now, err := s.repo.CurrentDestination(ctx, in.OwnerUserID, in.Network, in.Asset)
	if errors.Is(err, ErrOwnerPayoutNoDestination) {
		return ErrOwnerPayoutDestChanged
	}
	if err != nil {
		return err
	}
	if dest.ID != in.ExpectedDestinationID || dest.UsableAt.After(now) {
		return ErrOwnerPayoutDestChanged
	}
	if asset.Network.Family() == chain.FamilySolana {
		_, ata, err := s.validateSolanaPayoutAddress(ctx, asset, dest.Address)
		if err != nil {
			return err
		}
		if dest.TokenAccount == nil || *dest.TokenAccount != ata {
			return ErrOwnerPayoutTokenAccountBad
		}
	}
	return nil
}

// CancelRequest cancels the owner's request while nothing is claimed
// (pending approval or queued) and refunds it.
func (s *OwnerPayoutService) CancelRequest(ctx context.Context, ownerUserID, id int64) (*OwnerPayoutRequestView, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if id <= 0 {
		return nil, ErrOwnerPayoutNotFound
	}
	rec, err := s.repo.CancelPayoutRequest(ctx, ownerUserID, id)
	if err != nil {
		return nil, err
	}
	if !rec.Replayed {
		logger.L().Info("owner payout cancelled", zap.Int64("owner_user_id", ownerUserID), zap.Int64("payout_id", rec.ID))
	}
	return ownerPayoutRequestView(rec), nil
}

func normalizeOwnerPayoutPage(cursor int64, limit int) (int, error) {
	if cursor < 0 || limit < 0 || limit > OwnerPayoutListMaxLimit {
		return 0, ErrOwnerPayoutInvalidQuery
	}
	if limit == 0 {
		limit = OwnerPayoutListDefaultLimit
	}
	return limit, nil
}

type OwnerPayoutRequestsPage struct {
	Items      []*OwnerPayoutRequestView `json:"items"`
	NextCursor *int64                    `json:"next_cursor"`
}

// Requests pages the owner's own requests.
func (s *OwnerPayoutService) Requests(ctx context.Context, ownerUserID, cursor int64, limit int) (*OwnerPayoutRequestsPage, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if ownerUserID <= 0 {
		return nil, ErrOwnerPayoutInvalidQuery
	}
	limit, err := normalizeOwnerPayoutPage(cursor, limit)
	if err != nil {
		return nil, err
	}
	rows, err := s.repo.ListPayoutRequests(ctx, OwnerPayoutRequestQuery{OwnerUserID: ownerUserID, BeforeID: cursor, Limit: limit})
	if err != nil {
		return nil, err
	}
	out := &OwnerPayoutRequestsPage{Items: make([]*OwnerPayoutRequestView, 0, len(rows))}
	for i := range rows {
		out.Items = append(out.Items, ownerPayoutRequestView(&rows[i]))
	}
	if len(rows) > 0 {
		out.NextCursor = ownerEarningNextCursor(len(rows), limit, rows[len(rows)-1].ID)
	}
	return out, nil
}

// OwnerPayoutConfigView is GET /hosted/payouts/config.
type OwnerPayoutConfigView struct {
	// RequestsOpen: whether payout requests can be created (the admin
	// switch owner_payout_enabled).
	RequestsOpen bool     `json:"requests_open"`
	MinUSD       string   `json:"min_usd"`
	Networks     []string `json:"networks"`
	Assets       []string `json:"assets"`
}

// Config is the owner-facing payout configuration: the minimum only (no
// cap, no approval threshold).
func (s *OwnerPayoutService) Config(ctx context.Context) (*OwnerPayoutConfigView, error) {
	st, err := s.Settings(ctx)
	if err != nil {
		return nil, err
	}
	return &OwnerPayoutConfigView{RequestsOpen: st.Enabled, MinUSD: st.MinUSD.StringFixed(2),
		Networks: slices.Clone(OwnerPayoutOfferedNetworks), Assets: slices.Clone(OwnerPayoutOfferedAssets)}, nil
}

// DecideRequest is an administrator's approve / reject of a request waiting
// for approval (see OwnerPayoutRepository.DecidePayoutRequest). note is
// optional (trimmed; empty = none; at most 500 characters).
func (s *OwnerPayoutService) DecideRequest(ctx context.Context, adminUserID, id int64, decision string, note *string) (*OwnerPayoutRequest, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if id <= 0 {
		return nil, ErrOwnerPayoutNotFound
	}
	if adminUserID <= 0 || (decision != OwnerPayoutDecisionApproved && decision != OwnerPayoutDecisionRejected) {
		return nil, ErrOwnerPayoutInvalidDecision
	}
	var cleaned *string
	if note != nil {
		v := strings.TrimSpace(*note)
		if utf8.RuneCountInString(v) > OwnerPayoutDecisionNoteMaxChars || !utf8.ValidString(v) || strings.ContainsRune(v, 0) {
			return nil, ErrOwnerPayoutInvalidDecision
		}
		if v != "" {
			cleaned = &v
		}
	}
	rec, err := s.repo.DecidePayoutRequest(ctx, OwnerPayoutDecisionInput{AdminUserID: adminUserID, RequestID: id, Decision: decision, Note: cleaned})
	if err != nil {
		return nil, err
	}
	if !rec.Replayed {
		logger.L().Info("owner payout "+decision, zap.Int64("admin_user_id", adminUserID), zap.Int64("payout_id", rec.ID),
			zap.Int64("owner_user_id", rec.OwnerUserID), zap.Int64("amount_cents", rec.AmountCents))
	}
	return rec, nil
}

type AdminOwnerPayoutRequestsPage struct {
	Items      []OwnerPayoutRequest `json:"items"`
	NextCursor *int64               `json:"next_cursor"`
}

// AdminRequests pages every owner's requests (read-only).
func (s *OwnerPayoutService) AdminRequests(ctx context.Context, ownerUserID int64, status string, cursor int64, limit int) (*AdminOwnerPayoutRequestsPage, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if ownerUserID < 0 || (status != "" && !IsOwnerPayoutStatus(status)) {
		return nil, ErrOwnerPayoutInvalidQuery
	}
	limit, err := normalizeOwnerPayoutPage(cursor, limit)
	if err != nil {
		return nil, err
	}
	rows, err := s.repo.ListPayoutRequests(ctx, OwnerPayoutRequestQuery{OwnerUserID: ownerUserID, Status: status, BeforeID: cursor, Limit: limit})
	if err != nil {
		return nil, err
	}
	if rows == nil {
		rows = []OwnerPayoutRequest{}
	}
	out := &AdminOwnerPayoutRequestsPage{Items: rows}
	if len(rows) > 0 {
		out.NextCursor = ownerEarningNextCursor(len(rows), limit, rows[len(rows)-1].ID)
	}
	return out, nil
}

type AdminOwnerPayoutDestinationsPage struct {
	Items      []OwnerPayoutDestination `json:"items"`
	NextCursor *int64                   `json:"next_cursor"`
}

// AdminDestinations pages address versions, revoked included (read-only).
func (s *OwnerPayoutService) AdminDestinations(ctx context.Context, ownerUserID, cursor int64, limit int) (*AdminOwnerPayoutDestinationsPage, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if ownerUserID < 0 {
		return nil, ErrOwnerPayoutInvalidQuery
	}
	limit, err := normalizeOwnerPayoutPage(cursor, limit)
	if err != nil {
		return nil, err
	}
	rows, err := s.repo.ListDestinationVersions(ctx, OwnerPayoutDestinationQuery{OwnerUserID: ownerUserID, BeforeID: cursor, Limit: limit})
	if err != nil {
		return nil, err
	}
	if rows == nil {
		rows = []OwnerPayoutDestination{}
	}
	out := &AdminOwnerPayoutDestinationsPage{Items: rows}
	if len(rows) > 0 {
		out.NextCursor = ownerEarningNextCursor(len(rows), limit, rows[len(rows)-1].ID)
	}
	return out, nil
}
