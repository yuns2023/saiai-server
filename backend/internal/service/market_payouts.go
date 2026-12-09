package service

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/chain"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/shopspring/decimal"
)

// Owner payouts (号主提现), BE-1: payout destinations, the payout request /
// cancel data path and the balance formula. No signing and no chain
// sending; see migrations/141_owner_payouts.sql for the persistence
// contract shared with the payer (BE-2).
//
// Ledger: a request debits a payout entry (< 0) in the same transaction
// that stores the request; a cancellation (owner: pending approval or
// queued) or an administrator's rejection (pending approval) credits one
// payout_refund entry in one transaction. At database time t:
//
//	available = Σ accrue/reverse(available_at ≤ t) + Σ convert + Σ payout + Σ payout_refund
//	frozen    = Σ accrue/reverse(available_at > t)            (unchanged)
//
// Create (owner): READ COMMITTED; wallet FOR UPDATE → t → idempotency by
// (owner, request_id): same normalized payload (network, asset, requested
// amount, expected destination version) = the original request, other
// payload = conflict → amount ("all" floors available to cents) → minimum
// → available → owner active → the expected destination version is the
// current usable one (not revoked, usable_at ≤ t; otherwise
// DESTINATION_CHANGED) → no other open request → payout entry + request.
// There is no maximum and no daily cap (2026-12-09): the hot wallet
// balance is the ceiling. A request strictly above the approval threshold
// (owner_payout_approval_threshold_usd, snapshotted on the row) starts
// pending_approval and waits for an administrator (approve → queued, reject
// → cancelled with a refund); any other starts queued and is paid
// automatically. Owners never see the threshold or the review step.
//
// HTTP: every entry point that would create a payout debit returns
// ErrOwnerPayoutNotAvailable while the admin switch owner_payout_enabled is
// off (RequestsOpen); destinations, listing and cancel always work.

// Payout networks and assets (chain.MainnetAssets only).
const (
	OwnerPayoutNetworkArbitrum = string(chain.ArbitrumOne)
	OwnerPayoutNetworkSolana   = string(chain.SolanaMainnet)

	// Request statuses (owner_payout_requests.status).
	OwnerPayoutStatusPendingApproval = "pending_approval"
	OwnerPayoutStatusQueued          = "queued"
	OwnerPayoutStatusReserved        = "reserved"
	OwnerPayoutStatusSigned          = "signed"
	OwnerPayoutStatusConfirming      = "confirming"
	OwnerPayoutStatusReview          = "review"
	OwnerPayoutStatusPaid            = "paid"
	OwnerPayoutStatusRefunded        = "refunded"
	OwnerPayoutStatusCancelled       = "cancelled"

	// Ledger entry statuses of payout rows (GET earnings/entries).
	OwnerEarningStatusPayoutPending = "payout_pending"
	OwnerEarningStatusPaid          = "paid"
	OwnerEarningStatusRefunded      = "refunded"
	OwnerEarningStatusRefund        = "refund"

	// OwnerPayoutRequestedAll is the requested amount of "withdraw all".
	OwnerPayoutRequestedAll = "all"

	// OwnerPayoutMaxCents bounds one request (DB CHECK).
	OwnerPayoutMaxCents = 100000000
	// OwnerPayoutUnitsPerCent: USDC / USDT have 6 decimals.
	OwnerPayoutUnitsPerCent = 10000

	OwnerPayoutListMaxLimit     = 100
	OwnerPayoutListDefaultLimit = 20
)

// Settings (defaults in code; rows are not seeded). The former owner_payout_max_usd / owner_payout_daily_cap_usd rows are no
// longer read (caps removed 2026-12-09); old rows stay in settings.
const (
	SettingKeyOwnerPayoutEnabled           = "owner_payout_enabled"
	SettingKeyOwnerPayoutMinUSD            = "owner_payout_min_usd"
	SettingKeyOwnerPayoutApprovalThreshold = "owner_payout_approval_threshold_usd"
)

var (
	DefaultOwnerPayoutMinUSD               = decimal.NewFromInt(10)
	DefaultOwnerPayoutApprovalThresholdUSD = decimal.NewFromInt(200)
	ownerPayoutSettingFloor                = decimal.RequireFromString("0.01")
	ownerPayoutSettingCeiling              = decimal.NewFromInt(100000)
)

// Approval decisions (owner_payout_requests.approval_decision).
const (
	OwnerPayoutDecisionApproved = "approved"
	OwnerPayoutDecisionRejected = "rejected"
	// OwnerPayoutDecisionNoteMaxChars bounds the optional note (DB CHECK).
	OwnerPayoutDecisionNoteMaxChars = 500
)

var (
	ErrOwnerPayoutUnavailable  = infraerrors.ServiceUnavailable("OWNER_PAYOUT_UNAVAILABLE", "owner payouts are unavailable")
	ErrOwnerPayoutNotAvailable = infraerrors.Forbidden("OWNER_PAYOUT_NOT_AVAILABLE", "payout requests are not open yet")
	ErrOwnerPayoutInvalidAsset = infraerrors.BadRequest("OWNER_PAYOUT_INVALID_ASSET", "network must be solana-mainnet and asset must be USDT")
	// ErrOwnerPayoutUnknownAsset: same code (errors.Is-equal) for paths on
	// existing state (revoke), which still accept every known asset.
	ErrOwnerPayoutUnknownAsset     = infraerrors.BadRequest("OWNER_PAYOUT_INVALID_ASSET", "network must be arbitrum-one or solana-mainnet and asset USDC or USDT")
	ErrOwnerPayoutInvalidAddress   = infraerrors.BadRequest("OWNER_PAYOUT_INVALID_ADDRESS", "the address is not a valid address of this network")
	ErrOwnerPayoutAddressChecksum  = infraerrors.BadRequest("OWNER_PAYOUT_ADDRESS_CHECKSUM", "the address mixes upper and lower case but fails its EIP-55 checksum; paste it again exactly as your wallet shows it")
	ErrOwnerPayoutAddressForbidden = infraerrors.BadRequest("OWNER_PAYOUT_ADDRESS_FORBIDDEN", "this address cannot receive payouts (zero address, token contract, mint or program)")
	ErrOwnerPayoutAddressNotWallet = infraerrors.BadRequest("OWNER_PAYOUT_ADDRESS_NOT_WALLET", "the address is not a wallet address (token account, mint, program or program-derived address)")
	ErrOwnerPayoutTokenAccountMiss = infraerrors.BadRequest("OWNER_PAYOUT_TOKEN_ACCOUNT_MISSING", "this wallet has no associated token account for USDT yet; receive any amount of USDT on Solana to this address first")
	ErrOwnerPayoutTokenAccountBad  = infraerrors.BadRequest("OWNER_PAYOUT_TOKEN_ACCOUNT_INVALID", "the wallet's token account for the asset is not a valid token account")
	ErrOwnerPayoutTokenAccountFrzn = infraerrors.BadRequest("OWNER_PAYOUT_TOKEN_ACCOUNT_FROZEN", "the wallet's token account for the asset is frozen")
	ErrOwnerPayoutChainUnavailable = infraerrors.ServiceUnavailable("OWNER_PAYOUT_CHAIN_UNAVAILABLE", "the address cannot be checked on chain right now; try again later")
	ErrOwnerPayoutPasswordNotSet   = infraerrors.BadRequest("OWNER_PAYOUT_PASSWORD_NOT_SET", "set an account password first (use password reset if you signed up with a third-party login)")
	ErrOwnerPayoutTOTPRequired     = infraerrors.BadRequest("OWNER_PAYOUT_TOTP_REQUIRED", "your two-factor code is required")
	ErrOwnerPayoutNoDestination    = infraerrors.NotFound("OWNER_PAYOUT_NO_DESTINATION", "no payout address is set for this network and asset")
	ErrOwnerPayoutDestChanged      = infraerrors.Conflict("OWNER_PAYOUT_DESTINATION_CHANGED", "the payout address changed while the request was checked; try again")
	ErrOwnerPayoutCooling          = infraerrors.Conflict("OWNER_PAYOUT_DESTINATION_COOLING", "a new payout address can be used 24 hours after it was set")
	ErrOwnerPayoutInvalidAmount    = infraerrors.BadRequest("OWNER_PAYOUT_INVALID_AMOUNT", "amount must be \"all\" or a positive number with at most 2 decimal places")
	// ErrOwnerPayoutInvalidHTTPAmount: the same reason for POST
	// /hosted/payouts, whose contract has no "all".
	ErrOwnerPayoutInvalidHTTPAmount = infraerrors.BadRequest("OWNER_PAYOUT_INVALID_AMOUNT", "amount must be a positive decimal with at most 2 decimal places (at most 32 characters)")
	ErrOwnerPayoutInvalidRequestID  = infraerrors.BadRequest("OWNER_PAYOUT_INVALID_REQUEST_ID", "request_id must be a UUID")
	ErrOwnerPayoutBelowMinimum      = infraerrors.BadRequest("OWNER_PAYOUT_BELOW_MINIMUM", "amount is below the minimum payout")
	ErrOwnerPayoutInsufficient      = infraerrors.Conflict("OWNER_PAYOUT_INSUFFICIENT", "amount exceeds the available earnings")
	ErrOwnerPayoutConflict          = infraerrors.Conflict("OWNER_PAYOUT_REQUEST_CONFLICT", "request_id was already used with a different network, asset, amount or address version")
	ErrOwnerPayoutOpenRequest       = infraerrors.Conflict("OWNER_PAYOUT_OPEN_REQUEST", "you already have a payout in progress")
	ErrOwnerPayoutOwnerDisabled     = infraerrors.Forbidden("OWNER_PAYOUT_OWNER_DISABLED", "your account cannot request payouts")
	ErrOwnerPayoutNotFound          = infraerrors.NotFound("OWNER_PAYOUT_NOT_FOUND", "payout request not found")
	ErrOwnerPayoutNetworkFrozen     = infraerrors.Conflict("OWNER_PAYOUT_NETWORK_FROZEN", "payouts on this network are frozen for reconciliation; try again later")
	ErrOwnerPayoutNotCancellable    = infraerrors.Conflict("OWNER_PAYOUT_NOT_CANCELLABLE", "the payout is already being processed and can no longer be cancelled")
	ErrOwnerPayoutInvalidQuery      = infraerrors.BadRequest("OWNER_PAYOUT_INVALID_QUERY", "invalid cursor, limit, owner or status")
	ErrOwnerPayoutInvalidSettings   = infraerrors.BadRequest("OWNER_PAYOUT_INVALID_SETTINGS", "send exactly enabled, min_usd and approval_threshold_usd; amounts 0.01–100000 with at most 2 decimals and min ≤ approval threshold")
	// Administrator approval (pending_approval requests).
	ErrOwnerPayoutNotPendingApproval = infraerrors.Conflict("OWNER_PAYOUT_NOT_PENDING_APPROVAL", "the payout is not waiting for approval (the owner cancelled it, or it never needed one)")
	ErrOwnerPayoutDecisionConflict   = infraerrors.Conflict("OWNER_PAYOUT_DECISION_CONFLICT", "the opposite decision was already made on this payout")
	ErrOwnerPayoutInvalidDecision    = infraerrors.BadRequest("OWNER_PAYOUT_INVALID_DECISION", "the body must be empty or {\"note\": string} with at most 500 characters")
	// ErrOwnerPayoutInvalidRequest: the body is not the documented object
	// (malformed or oversized JSON, an unknown or missing field, a value of
	// the wrong type, destination_id not a positive integer).
	ErrOwnerPayoutInvalidRequest = infraerrors.BadRequest("OWNER_PAYOUT_INVALID_REQUEST", "the request body is invalid: send exactly the documented fields, destination_id being the id of the address version shown")
)

// OwnerPayoutSettings is the parsed settings block.
type OwnerPayoutSettings struct {
	// Enabled: the payout master switch: opens new requests
	// (RequestsOpen) and lets the payer sign (chain state mirror).
	Enabled bool            `json:"enabled"`
	MinUSD  decimal.Decimal `json:"min_usd"`
	// ApprovalThresholdUSD: a request strictly above it waits for an
	// administrator. Never shown to owners.
	ApprovalThresholdUSD decimal.Decimal `json:"approval_threshold_usd"`
	// ThresholdUnreadable: a threshold row exists but cannot be read
	// (written outside the admin API). New requests are refused until an
	// administrator saves the settings again (ApprovalThresholdUSD then
	// holds the default, for the form only); never routed by a guess.
	ThresholdUnreadable bool `json:"-"`
}

func OwnerPayoutSettingKeys() []string {
	return []string{SettingKeyOwnerPayoutEnabled, SettingKeyOwnerPayoutMinUSD, SettingKeyOwnerPayoutApprovalThreshold}
}

func validOwnerPayoutSettingAmount(v decimal.Decimal) bool {
	return !v.LessThan(ownerPayoutSettingFloor) && !v.GreaterThan(ownerPayoutSettingCeiling) && v.Equal(v.Truncate(2))
}

// ParseOwnerPayoutSettings: a missing or invalid value means its default.
func ParseOwnerPayoutSettings(values map[string]string) OwnerPayoutSettings {
	out := OwnerPayoutSettings{
		Enabled:              values[SettingKeyOwnerPayoutEnabled] == "true",
		MinUSD:               DefaultOwnerPayoutMinUSD,
		ApprovalThresholdUSD: DefaultOwnerPayoutApprovalThresholdUSD,
	}
	for _, f := range []struct {
		key string
		dst *decimal.Decimal
	}{{SettingKeyOwnerPayoutMinUSD, &out.MinUSD}, {SettingKeyOwnerPayoutApprovalThreshold, &out.ApprovalThresholdUSD}} {
		if v, err := decimal.NewFromString(strings.TrimSpace(values[f.key])); err == nil && validOwnerPayoutSettingAmount(v) {
			*f.dst = v
		}
	}
	// Only a missing threshold row means the default; one that exists but
	// cannot be read stops new requests (see ThresholdUnreadable).
	if raw, ok := values[SettingKeyOwnerPayoutApprovalThreshold]; ok {
		if v, err := decimal.NewFromString(strings.TrimSpace(raw)); err != nil || !validOwnerPayoutSettingAmount(v) {
			out.ThresholdUnreadable = true
		}
	}
	// A stored minimum above the threshold (written outside the admin API)
	// is left as is: every request then waits for approval, the cautious
	// direction; the admin form refuses to save it until fixed.
	return out
}

// Validate checks an admin update: each amount 0.01–100000 with ≤ 2
// decimals, min ≤ approval threshold.
func (s OwnerPayoutSettings) Validate() error {
	for _, v := range []decimal.Decimal{s.MinUSD, s.ApprovalThresholdUSD} {
		if !validOwnerPayoutSettingAmount(v) {
			return ErrOwnerPayoutInvalidSettings
		}
	}
	if s.MinUSD.GreaterThan(s.ApprovalThresholdUSD) {
		return ErrOwnerPayoutInvalidSettings
	}
	return nil
}

// OwnerPayoutCents converts a ≤ 2-decimal USD amount to cents.
func OwnerPayoutCents(usd decimal.Decimal) int64 {
	return usd.Mul(decimal.NewFromInt(100)).Floor().IntPart()
}

// OwnerPayoutFloorCents floors an available balance to whole cents
// ("withdraw all"); never rounds up, 0 for a non-positive balance.
func OwnerPayoutFloorCents(available decimal.Decimal) int64 {
	if !available.IsPositive() {
		return 0
	}
	return available.Mul(decimal.NewFromInt(100)).Floor().IntPart()
}

// OwnerPayoutCentsDecimal is cents / 100.
func OwnerPayoutCentsDecimal(cents int64) decimal.Decimal {
	return decimal.New(cents, -2)
}

// OwnerPayoutAmount is a parsed amount: All, or Cents > 0.
type OwnerPayoutAmount struct {
	All   bool
	Cents int64
}

// Requested is the normalized idempotency payload of the amount.
func (a OwnerPayoutAmount) Requested() string {
	if a.All {
		return OwnerPayoutRequestedAll
	}
	return decimal.NewFromInt(a.Cents).String()
}

// ParseOwnerPayoutAmount accepts "all" or a plain positive decimal with at
// most 2 decimal places; more digits are rejected, never rounded.
func ParseOwnerPayoutAmount(raw string) (OwnerPayoutAmount, error) {
	s := strings.TrimSpace(raw)
	if strings.EqualFold(s, OwnerPayoutRequestedAll) {
		return OwnerPayoutAmount{All: true}, nil
	}
	if s == "" || len(s) > maxRedeemPurchaseAmountChars || !redeemPurchaseAmountRe.MatchString(s) {
		return OwnerPayoutAmount{}, ErrOwnerPayoutInvalidAmount
	}
	d, err := decimal.NewFromString(s)
	if err != nil || !d.IsPositive() {
		return OwnerPayoutAmount{}, ErrOwnerPayoutInvalidAmount
	}
	cents := d.Mul(decimal.NewFromInt(100))
	if !cents.Equal(cents.Truncate(0)) || cents.GreaterThan(decimal.NewFromInt(OwnerPayoutMaxCents)) {
		return OwnerPayoutAmount{}, ErrOwnerPayoutInvalidAmount
	}
	return OwnerPayoutAmount{Cents: cents.IntPart()}, nil
}

// OwnerPayoutOfferedAssets are the asset symbols owners can choose for NEW
// payout state (a new destination, a new request), on every payout network.
// USDT only by user decision (2026-12-06): the payout hot wallets are funded
// with USDT only, so a USDC destination would leave the payer "not ready"
// for a network-wide reason and block that network's queue. Reading,
// revoking, cancelling and the payer/settlement paths still accept every
// known asset (OwnerPayoutAsset, chain.MainnetAssets).
var OwnerPayoutOfferedAssets = []string{"USDT"}

// OwnerPayoutOfferedNetworks are the networks owners can choose for NEW
// payout state. Solana only by user decision (2026-12-06): Arbitrum One is
// dropped for payouts to cut maintenance (one hot wallet, one gas coin).
// Deposits keep both chains; reading, revoking, cancelling and the
// payer/settlement paths still accept every known network.
var OwnerPayoutOfferedNetworks = []string{OwnerPayoutNetworkSolana}

// OwnerPayoutAsset finds a known payout asset (any chain.MainnetAssets
// row): for reading, revoking and settling existing state.
func OwnerPayoutAsset(network, asset string) (chain.Asset, bool) {
	for _, a := range chain.MainnetAssets() {
		if string(a.Network) == network && a.Symbol == asset {
			return a, true
		}
	}
	return chain.Asset{}, false
}

// OwnerPayoutOfferedAsset finds a known payout asset on an offered network
// (OwnerPayoutOfferedNetworks) that is also offered
// (OwnerPayoutOfferedAssets): for creating new owner payout state.
func OwnerPayoutOfferedAsset(network, asset string) (chain.Asset, bool) {
	a, ok := OwnerPayoutAsset(network, asset)
	if !ok || !slices.Contains(OwnerPayoutOfferedNetworks, string(a.Network)) || !slices.Contains(OwnerPayoutOfferedAssets, a.Symbol) {
		return chain.Asset{}, false
	}
	return a, true
}

// OwnerPayoutDestination is one immutable address version.
type OwnerPayoutDestination struct {
	ID           int64      `json:"id"`
	UserID       int64      `json:"user_id"`
	Network      string     `json:"network"`
	Asset        string     `json:"asset"`
	Address      string     `json:"address"`
	TokenAccount *string    `json:"token_account"`
	CreatedAt    time.Time  `json:"created_at"`
	UsableAt     time.Time  `json:"usable_at"`
	RevokedAt    *time.Time `json:"revoked_at"`
	// OwnerEmail: filled by the admin list only (omitted when empty).
	OwnerEmail string `json:"owner_email,omitempty"`
}

// OwnerPayoutDestinationInput is a validated new version.
type OwnerPayoutDestinationInput struct {
	UserID       int64
	Network      string
	Asset        string
	Address      string
	TokenAccount *string
}

// OwnerPayoutCreateInput is a validated request. ExpectedDestinationID is
// the address version the owner confirmed (the id shown with the address)
// and the one the service checked (Solana: wallet and ATA on chain); the
// repository rejects the request with ErrOwnerPayoutDestChanged unless it
// is the current usable version of (owner, network, asset).
type OwnerPayoutCreateInput struct {
	OwnerUserID           int64
	RequestID             string
	Network               string
	Asset                 string
	Amount                OwnerPayoutAmount
	ExpectedDestinationID int64
}

// SamePayload reports whether a stored request has this input's normalized
// idempotency payload (network, asset, requested amount, destination
// version).
func (in OwnerPayoutCreateInput) SamePayload(r *OwnerPayoutRequest) bool {
	return r.Network == in.Network && r.Asset == in.Asset && r.RequestedAmount == in.Amount.Requested() &&
		r.DestinationID == in.ExpectedDestinationID
}

// OwnerPayoutRequest is one stored request (admin shape).
type OwnerPayoutRequest struct {
	ID              int64           `json:"id"`
	OwnerUserID     int64           `json:"owner_user_id"`
	OwnerEmail      string          `json:"owner_email,omitempty"`
	RequestID       string          `json:"request_id"`
	RequestedAmount string          `json:"requested_amount"`
	DestinationID   int64           `json:"destination_id"`
	Network         string          `json:"network"`
	Asset           string          `json:"asset"`
	AssetContract   string          `json:"asset_contract"`
	Address         string          `json:"address"`
	TokenAccount    *string         `json:"token_account"`
	AmountCents     int64           `json:"amount_cents"`
	AmountUnits     int64           `json:"amount_units"`
	Amount          decimal.Decimal `json:"-"`
	AmountText      string          `json:"amount"`
	Status          string          `json:"status"`
	IntentVersion   int             `json:"intent_version"`
	ClaimVersion    int64           `json:"claim_version"`
	PayerAddress    *string         `json:"payer_address"`
	KeyVersion      *int            `json:"key_version"`
	PayoutEntryID   int64           `json:"payout_entry_id"`
	RefundEntryID   *int64          `json:"refund_entry_id"`
	FinalTxID       *string         `json:"final_tx_id"`
	FeeNativeUnits  *string         `json:"fee_native_units"`
	FeeAsset        *string         `json:"fee_asset"`
	FeeUSD          *string         `json:"fee_usd"`
	StatusReason    *string         `json:"status_reason"`
	CreatedAt       time.Time       `json:"created_at"`
	UpdatedAt       time.Time       `json:"updated_at"`
	PaidAt          *time.Time      `json:"paid_at"`
	RefundedAt      *time.Time      `json:"refunded_at"`
	CancelledAt     *time.Time      `json:"cancelled_at"`
	// Approval (administrators only; never in the owner view).
	// ApprovalThresholdAtCreate: the threshold snapshotted when the request
	// was created ("200.00"); nil for requests created before approvals
	// existed (never routed to approval).
	ApprovalThresholdAtCreate *string    `json:"approval_threshold_at_create"`
	ApprovalDecision          *string    `json:"approval_decision"`
	DecidedByAdminID          *int64     `json:"decided_by_admin_id"`
	DecidedByAdminEmail       string     `json:"decided_by_admin_email"`
	DecidedAt                 *time.Time `json:"decided_at"`
	DecisionNote              *string    `json:"decision_note"`
	// NotifiedAt: when the payer delivered the "new payout request" notice
	// (nil = not yet, or a request from before migration 145).
	NotifiedAt *time.Time `json:"notified_at"`
	// Replayed: an idempotent repeat returned the original (create), the
	// request was already cancelled (cancel) or the same decision was
	// already stored (approve / reject).
	Replayed bool `json:"replayed"`
}

// OwnerPayoutDecisionInput is an administrator's approve / reject.
type OwnerPayoutDecisionInput struct {
	AdminUserID int64
	RequestID   int64
	Decision    string // OwnerPayoutDecisionApproved | OwnerPayoutDecisionRejected
	Note        *string
}

// OwnerPayoutRequestQuery pages requests (keyset by id, newest first).
// OwnerUserID 0 = every owner (admin); Status "" = any.
type OwnerPayoutRequestQuery struct {
	OwnerUserID int64
	Status      string
	BeforeID    int64
	Limit       int
}

// OwnerPayoutDestinationQuery pages address versions (admin; includes
// revoked versions). OwnerUserID 0 = every owner.
type OwnerPayoutDestinationQuery struct {
	OwnerUserID int64
	BeforeID    int64
	Limit       int
}

// OwnerPayoutRepository is the payout store (see the repository for the
// transaction shapes).
type OwnerPayoutRepository interface {
	// CurrentDestinations returns the unrevoked versions of the user and the
	// database time.
	CurrentDestinations(ctx context.Context, userID int64) ([]OwnerPayoutDestination, time.Time, error)
	// SetDestination revokes the current version of (user, network, asset)
	// if any and inserts the new one, under the owner's wallet lock. Returns
	// the new version and the revoked one (nil if none).
	SetDestination(ctx context.Context, in OwnerPayoutDestinationInput) (*OwnerPayoutDestination, *OwnerPayoutDestination, error)
	// RevokeDestination revokes the current version of (user, network,
	// asset) if it is expectedID (ErrOwnerPayoutDestChanged otherwise,
	// including when there is no current version).
	RevokeDestination(ctx context.Context, userID int64, network, asset string, expectedID int64) (*OwnerPayoutDestination, error)
	// CurrentDestination returns the unrevoked version of (user, network,
	// asset) (ErrOwnerPayoutNoDestination when none).
	CurrentDestination(ctx context.Context, userID int64, network, asset string) (*OwnerPayoutDestination, time.Time, error)
	// GetPayoutRequestByKey returns the owner's request with this
	// idempotency key (ErrOwnerPayoutNotFound when none).
	GetPayoutRequestByKey(ctx context.Context, ownerUserID int64, requestID string) (*OwnerPayoutRequest, error)
	CreatePayoutRequest(ctx context.Context, in OwnerPayoutCreateInput) (*OwnerPayoutRequest, error)
	// UpdatePayoutSettings writes the settings rows and, when
	// owner_payout_enabled changes, bumps every chain state_version in the
	// same transaction.
	UpdatePayoutSettings(ctx context.Context, values map[string]string) error
	CancelPayoutRequest(ctx context.Context, ownerUserID, requestID int64) (*OwnerPayoutRequest, error)
	// DecidePayoutRequest approves (pending_approval → queued) or rejects
	// (pending_approval → cancelled + refund) a request. The same decision
	// again returns the stored request (Replayed); the opposite decision is
	// ErrOwnerPayoutDecisionConflict; a request that is not waiting for
	// approval and has no decision is ErrOwnerPayoutNotPendingApproval.
	DecidePayoutRequest(ctx context.Context, in OwnerPayoutDecisionInput) (*OwnerPayoutRequest, error)
	ListPayoutRequests(ctx context.Context, q OwnerPayoutRequestQuery) ([]OwnerPayoutRequest, error)
	ListDestinationVersions(ctx context.Context, q OwnerPayoutDestinationQuery) ([]OwnerPayoutDestination, error)
}

// IsOwnerPayoutStatus reports a known request status.
func IsOwnerPayoutStatus(s string) bool {
	switch s {
	case OwnerPayoutStatusPendingApproval, OwnerPayoutStatusQueued, OwnerPayoutStatusReserved, OwnerPayoutStatusSigned, OwnerPayoutStatusConfirming,
		OwnerPayoutStatusReview, OwnerPayoutStatusPaid, OwnerPayoutStatusRefunded, OwnerPayoutStatusCancelled:
		return true
	}
	return false
}
