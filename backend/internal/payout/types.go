// Package payout is the owner payout payer (号主提现 BE-2): it claims
// queued owner_payout_requests, has them signed by the hot wallet, persists
// the signed bytes before anything leaves the process, broadcasts only
// bytes read back from the database, verifies finality and settles each
// request as paid, refunded or review.
//
// The package holds the state machine, the Postgres store and the chain
// readers (plain JSON-RPC through internal/cryptopay/chain). Key handling,
// transaction building, signing and the independent decode-and-compare
// live in the separate tools module (backend/tools/cryptopay/payer), so
// go-ethereum and solana-go never enter the gateway module graph; the
// payer binary is backend/tools/cryptopay/cmd/cryptopay-payer.
//
// Persistence contract: migrations/141_owner_payouts.sql. The database
// triggers repeat every precondition below; the code checks them itself,
// under the same locks, so a trigger rejection is a bug signal, not the
// control flow.
//
// Lock order (shared with BE-1): owner_earning_wallets → request →
// intent → chain state → payer key → nonce allocator (evm_senders). The
// daily quota is retired (migration 145): no principal cap, the hot wallet
// balance is the ceiling; requests above the approval threshold reach the
// payer only after an administrator approved them (pending_approval →
// queued). The admin switch is read from the
// payouts_enabled mirror on the chain state row; the settings row is only
// share-locked when the payer creates a chain state row (settings → chain
// state, the same order as the switch itself).
package payout

import (
	"context"
	"errors"
	"math/big"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/chain"
)

// Networks (owner_payout_requests.network).
const (
	NetworkArbitrum = string(chain.ArbitrumOne)
	NetworkSolana   = string(chain.SolanaMainnet)

	ArbitrumChainID = 42161
)

// Request statuses. StatusPendingApproval: waits for an administrator
// (migration 145); never claimed, never in flight.
const (
	StatusPendingApproval = "pending_approval"
	StatusQueued          = "queued"
	StatusReserved        = "reserved"
	StatusSigned          = "signed"
	StatusConfirming      = "confirming"
	StatusReview          = "review"
	StatusPaid            = "paid"
	StatusRefunded        = "refunded"
	StatusCancelled       = "cancelled"
)

// Attempt states.
const (
	AttemptSigned    = "signed"
	AttemptBroadcast = "broadcast"
	AttemptSucceeded = "succeeded"
	AttemptFailed    = "failed"
	AttemptExpired   = "expired"
	// AttemptAbsentProven is never produced by this payer (v1): it needs
	// positive evidence that the signature never landed.
	AttemptAbsentProven = "absent_proven"
)

// Setting keys read by the payer (the master switch only; there is no
// principal cap since migration 145).
const (
	SettingEnabled = "owner_payout_enabled"
)

// Request is the payer's view of one owner_payout_requests row.
type Request struct {
	ID            int64
	OwnerUserID   int64
	DestinationID int64
	Network       string
	Asset         string
	AssetContract string
	Address       string
	TokenAccount  string // Solana only
	AmountCents   int64
	AmountUnits   int64
	Status        string
	IntentVersion int
	ClaimVersion  int64
	PayerAddress  string
	KeyVersion    int
	StatusReason  string
	CreatedAt     time.Time
	UpdatedAt     time.Time
	ReservedAt    *time.Time
	SignedAt      *time.Time
	ReviewAt      *time.Time
	// AutoRefundBlocked: the permanent "no automatic refund" marker
	// (migration 142) is set.
	AutoRefundBlocked bool
}

// Intent is one owner_payout_intents row.
type Intent struct {
	ID                int64
	RequestID         int64
	Network           string
	IntentVersion     int
	ClaimVersion      int64
	Sender            string
	KeyVersion        int
	EVMNonce          int64 // -1 for Solana
	ChainStateVersion int64
	State             string
	CreatedAt         time.Time
}

// Attempt is one owner_payout_attempts row.
type Attempt struct {
	ID                   int64
	IntentID             int64
	Network              string
	TxID                 string
	SignedTx             []byte
	SolanaBlockhash      string
	SolanaLastValidBlock uint64
	SolanaContextSlot    uint64
	State                string
	BroadcastCount       int
	CreatedAt            time.Time
	LastBroadcastAt      *time.Time
}

// Final reports a frozen attempt outcome. expired (Solana: history
// unknown) is not final: it is still tracked and may become succeeded,
// failed or absent_proven; it never unlocks a refund or a new attempt.
func (a Attempt) Final() bool {
	return a.State == AttemptSucceeded || a.State == AttemptFailed || a.State == AttemptAbsentProven
}

// PayerKey is the configured hot wallet of one network (public part only).
type PayerKey struct {
	Network    string
	Address    string // EVM lowercase 0x; Solana base58
	KeyVersion int
}

// TxPlan is everything that determines the signed transaction. The engine
// builds it from the request snapshot, the intent and the fee parameters;
// the signer encodes it and the verifier decodes the signed bytes and
// compares them with it field by field.
type TxPlan struct {
	Network     string
	RequestID   int64
	Sender      string // hot wallet
	Contract    string // EVM token contract / Solana mint
	Recipient   string // EVM: recipient address (lowercase); Solana: destination token account
	AmountUnits uint64

	// EVM
	ChainID              int64
	Nonce                uint64
	GasLimit             uint64
	MaxFeePerGas         *big.Int
	MaxPriorityFeePerGas *big.Int

	// Solana
	RecipientOwner       string // destination wallet (owner of Recipient)
	SourceTokenAccount   string // hot wallet ATA of the mint
	TokenProgram         string
	Blockhash            string
	LastValidBlockHeight uint64
	ContextSlot          uint64
	ComputeUnitLimit     uint32
	ComputeUnitPrice     uint64 // micro-lamports per CU
}

// Signer signs a plan with the hot wallet key held in memory. It never
// returns or logs key material.
type Signer interface {
	Key() PayerKey
	Sign(plan TxPlan) ([]byte, error)
	// Unsigned encodes the plan with zeroed signatures (Solana
	// simulation); nil for EVM.
	Unsigned(plan TxPlan) ([]byte, error)
}

// Verified is the result of the independent decode-and-compare.
type Verified struct {
	TxID string
	// Signer is the address recovered from the signature (EVM lowercase
	// 0x; Solana base58 fee payer).
	Signer string
	// MaxFeeNative is the worst-case fee of the transaction (wei / lamports).
	MaxFeeNative *big.Int
}

// Verifier decodes signed bytes without the builder's code path and
// checks them against the plan (recipient, contract/mint, exact units,
// sender, chain id / blockhash, fee caps). Any difference is an error.
type Verifier interface {
	Verify(raw []byte, plan TxPlan) (Verified, error)
}

// NotReady says why a request cannot be claimed or signed now. Global =
// the reason applies to the whole network (balance, gas, fees), so no
// other queued request is tried this round.
type NotReady struct {
	Reason string
	Global bool
}

func (n *NotReady) Error() string { return n.Reason }

// AsNotReady unwraps a *NotReady.
func AsNotReady(err error) (*NotReady, bool) {
	var nr *NotReady
	if errors.As(err, &nr) {
		return nr, true
	}
	return nil, false
}

// Preflight is what the chain reports before a claim.
type Preflight struct {
	// EVM: the sender nonce at latest / pending / finalized; all three must
	// equal the nonce the database allocates.
	NonceLatest, NoncePending, NonceFinalized uint64
	GasLimit                                  uint64
	MaxFeePerGas, MaxPriorityFeePerGas        *big.Int
	// Solana
	ComputeUnitLimit uint32
	ComputeUnitPrice uint64
	SourceTokenAcct  string
	// Balances (informational, for alerts).
	TokenBalance  *big.Int
	NativeBalance *big.Int
}

// WalletBalances is the hot wallet's balance of one payout asset and of
// the fee coin, read without any request (idle low-funds check).
type WalletBalances struct {
	// Token is nil when the wallet's token account is missing or unusable;
	// TokenNote then says why.
	Token     *big.Int
	TokenNote string
	Native    *big.Int
}

// BalanceReader is implemented by chains that read the hot wallet's
// balances on their own (read-only; never part of a claim).
type BalanceReader interface {
	Balances(ctx context.Context, key PayerKey, asset string) (WalletBalances, error)
}

// OutcomeKind is the five-way finality verdict plus the two cases that
// mean "something else happened".
type OutcomeKind int

const (
	// OutcomeNotFinal: not seen, or seen but not final yet.
	OutcomeNotFinal OutcomeKind = iota
	// OutcomeFinalFailed: final, the transaction failed; no transfer.
	OutcomeFinalFailed
	// OutcomeFinalExact: final success, exactly the planned transfer.
	OutcomeFinalExact
	// OutcomeFinalAnomalous: final success but the effects differ.
	OutcomeFinalAnomalous
	// OutcomeInsufficient: the chain data is inconsistent or incomplete.
	OutcomeInsufficient
	// OutcomeExpiredUnknown (Solana): finalized height > lastValidBlockHeight
	// and the signature is unknown. Not proof of non-payment.
	OutcomeExpiredUnknown
	// OutcomeNonceConsumedUnknown (EVM): the intent's nonce is consumed at
	// finalized and this transaction has no receipt.
	OutcomeNonceConsumedUnknown
)

func (k OutcomeKind) String() string {
	switch k {
	case OutcomeNotFinal:
		return "not_final"
	case OutcomeFinalFailed:
		return "final_failed"
	case OutcomeFinalExact:
		return "final_exact"
	case OutcomeFinalAnomalous:
		return "final_anomalous"
	case OutcomeInsufficient:
		return "insufficient_evidence"
	case OutcomeExpiredUnknown:
		return "expired_unknown"
	case OutcomeNonceConsumedUnknown:
		return "nonce_consumed_unknown"
	}
	return "unknown"
}

// Outcome is one verification of one attempt.
type Outcome struct {
	Kind     OutcomeKind
	Reason   string
	Evidence map[string]any
	// Fee actually charged (wei / lamports) for landed transactions.
	Fee *big.Int
	// Rebroadcast: the transaction may still land; resending the same
	// bytes is useful.
	Rebroadcast bool
	// Review: the evidence contradicts itself; move the request to review
	// now (never settle on it).
	Review bool
}

// Chain is the read / broadcast side of one network.
type Chain interface {
	Network() string
	// Preflight checks the hot wallet (token balance, gas), the destination
	// (Solana: canonical token account, initialized, not frozen) and reads
	// the fee parameters. Not claimable now → *NotReady.
	Preflight(ctx context.Context, req Request, key PayerKey) (*Preflight, error)
	// PrepareSolana reads a recent finalized blockhash (Solana only).
	PrepareSolana(ctx context.Context) (blockhash string, lastValid, contextSlot uint64, err error)
	// Simulate runs the planned transfer without a valid signature (EVM:
	// done in Preflight; Solana: simulateTransaction with sigVerify off on
	// the unsigned bytes, which can never land). Failure → *NotReady.
	Simulate(ctx context.Context, plan TxPlan, unsigned []byte) error
	// Outcome verifies one attempt.
	Outcome(ctx context.Context, req Request, intent Intent, att Attempt) (Outcome, error)
	// Broadcast sends signed bytes. An error never means "not sent".
	Broadcast(ctx context.Context, raw []byte) error
	// CheckWallet compares the hot wallet's on-chain history with the
	// ledger (EVM: nonce accounting; Solana: every signature the wallet
	// signed is a known attempt). ok=false → inconsistency (freeze).
	CheckWallet(ctx context.Context, key PayerKey, view WalletLedgerView) (ok bool, reason string, err error)
}

// WalletLedgerView is what the database knows about one hot wallet.
type WalletLedgerView struct {
	// EVM
	NextNonce      int64 // allocator next_nonce (-1 = no sender row)
	ExpectedNonce  int64 // the nonce the allocator would hand out next
	LiveNonce      int64 // nonce of the active intent (-1 = none)
	LiveHasAttempt bool  // the active intent has a signed attempt
	SenderFrozen   bool
	// Every persisted attempt tx id of this sender.
	KnownTxIDs map[string]bool
}

// ErrBusy: another payer holds the network or the request moved on.
var ErrBusy = errors.New("payout: request or network is busy")
