package service

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"go.uber.org/zap"
)

// Free pricing (B), BE2: the locked quote of an ask-tier sale, its gateway
// errors, the per-request quote evidence and the billing-side quote rules.
//
// The immutable market_admissions row is the only quote source. The final
// admission (one REPEATABLE READ transaction) reads the listing's ask, the
// tier's range, market_free_pricing_enabled and the billed key row by id
// (not deleted, active, not expired, same user and same tier, its cap), and
// inserts pricing_mode='ask' with ask_rate and cap_rate. Every path that
// learns the committed row (first insert, the 40001 rerun, the unknown-commit
// lookup by attempt id, the usage worker's recovery by proof and the
// settlement transaction's own read) decodes it with DecodeMarketQuote and
// checks its identity. The quote is frozen on the attempt before the first
// upstream send and billed at exactly that ask (the group rate factor);
// token classes, long context, model rate, user discount and the account
// cost (TotalCost) are unchanged.
//
// Promise: the conditions hold at the snapshot of the finally successful
// admission transaction. A cap lowered, a key moved or a switch turned off
// after that snapshot is in flight: the request settles normally at its
// locked quote. Nothing locks the key or the settings rows.

const (
	// MarketNoSellerUnderCapType is the gateway error type (reason) when an
	// ask tier has no seller whose ask is at or below the key's cap.
	MarketNoSellerUnderCapType    = "MARKET_NO_SELLER_UNDER_CAP"
	MarketNoSellerUnderCapMessage = "No account is available at or below this key's max price right now. Retry in a minute, or raise the max price on the API keys page."
	// MarketCapRequiredType is the gateway error type (reason) of a key bound
	// to an ask tier without a cap (403, before any queue).
	MarketCapRequiredType           = "MARKET_CAP_REQUIRED"
	MarketCapRequiredGatewayMessage = "This key uses free pricing but has no max price yet. Set one on the API keys page, then retry."

	// marketRefusalQuoteInvalid: the ask-tier quote no longer holds for this
	// candidate (no ask on the listing, ask off the range or grid, ask above
	// the latest cap, ask changed since the selection). A market invalidation:
	// the account is excluded for the request and the selection runs again
	// with the latest cap.
	marketRefusalQuoteInvalid = "market_quote_invalid"
	// marketRefusalAskBuyerOnly: an ask tier sells only to the buyer class
	// (judged on the database group row; platform accounts never serve it).
	marketRefusalAskBuyerOnly = "ask_buyer_only"

	// Terminal refusals of an ask-tier admission: no other seller can help,
	// so the request ends (no per-seller exclusion).
	marketRefusalFreePricingDisabled = "free_pricing_disabled"
	marketRefusalKeyInactive         = "key_inactive"
	marketRefusalKeyMoved            = "key_moved"
	marketRefusalCapMissing          = "cap_missing"
	marketRefusalMarketDisabled      = "market_disabled"
	marketRefusalNotPriced           = "not_priced"

	// Retryable, unconfirmed: a switch never read successfully, a model
	// price that could not be evaluated (not a configured zero rate).
	marketRefusalStateUnknown     = "market_state_unknown"
	marketRefusalPriceUnavailable = "price_unavailable"
)

// MarketAskReasonAnswer is the gateway answer of an ask-tier refusal reason
// (selection gate or terminal admission refusal): the machine-readable
// error type, the message, and whether retrying cannot help (the handler
// then sends x-should-retry: false). Confirmed, deterministic refusals get
// their own type; anything unconfirmed keeps the generic retryable answer.
func MarketAskReasonAnswer(reason string) (errType, message string, noRetry bool) {
	switch reason {
	case marketRefusalMarketDisabled:
		return "MARKET_DISABLED", "The sharing market is closed right now, so this key can't be used. Try again later.", true
	case marketRefusalFreePricingDisabled:
		return "MARKET_FREE_PRICING_DISABLED", "Free pricing is closed right now, so this key can't be used. Try again later.", true
	case marketRefusalNotPriced:
		return "MARKET_MODEL_NOT_PRICED", "This pricing tier doesn't offer this model. Switch models with /model.", true
	case marketRefusalKeyInactive:
		return "MARKET_KEY_INACTIVE", "This key is disabled, expired or deleted. Check its status and expiry on the API keys page; if you replace it, update the key in your client and retry.", true
	case marketRefusalKeyMoved:
		// The key moved to another group: a retry uses the new group.
		return "MARKET_KEY_MOVED", "This key's group just changed. Retry the request.", false
	case marketRefusalStateUnknown:
		// Unconfirmed: a market switch could not be read. Retryable.
		return "api_error", "No available accounts: the free pricing market could not be checked just now. Retry in a minute.", false
	case marketRefusalPriceUnavailable:
		// Unconfirmed: the model price could not be evaluated. Retryable.
		return "api_error", "No available accounts: the price of this request could not be worked out just now. Retry in a minute. If this keeps happening, contact support.", false
	}
	return "api_error", "No available accounts: " + reason, false
}

// MarketAskReasonIsProductRefusal reports whether an ask-tier refusal
// reason is a confirmed product decision (market or free pricing closed by
// the site, an unpriced model, the key inactive or moved) rather than a
// failure: Ops logs it as a business limit and the public availability does
// not count it. Unconfirmed reasons (a switch never read, a price lookup that
// failed) and unknown ones stay failures.
func MarketAskReasonIsProductRefusal(reason string) bool {
	switch reason {
	case marketRefusalMarketDisabled, marketRefusalFreePricingDisabled, marketRefusalNotPriced,
		marketRefusalKeyInactive, marketRefusalKeyMoved:
		return true
	}
	return false
}

var (
	// ErrMarketNoSellerUnderCap: after every gate of the ask selection passed
	// (market on, free pricing on, priced model, cap present), no buyer
	// candidate of the tier quotes an ask at or below the cap.
	ErrMarketNoSellerUnderCap = fmt.Errorf("%w: no seller with an ask at or below the cap", ErrNoAvailableAccounts)
	// ErrMarketAskQueueFull: sellers at or below the cap exist, none has a
	// free slot and every wait queue among them is full (the existing 429).
	ErrMarketAskQueueFull = fmt.Errorf("%w: every wait queue at or below the cap is full", ErrNoAvailableAccounts)
	// ErrMarketAskCapMissing: the billed key is on an ask tier without a cap
	// (the handler answers 403 MARKET_CAP_REQUIRED before any queue; this is
	// the selection-side guard).
	ErrMarketAskCapMissing = fmt.Errorf("%w: the key on a free pricing tier has no cap", ErrNoAvailableAccounts)
	// errMarketAskGenericPath: an ask tier reached a generic selection layer
	// on a trading path (unreachable by construction; asserted by tests).
	errMarketAskGenericPath = fmt.Errorf("%w: free pricing tiers use the ask selection only", ErrNoAvailableAccounts)
)

// MarketAskUnavailableError is an ask-tier selection gate that failed for its
// own reason (market off, free pricing off, unpriced model): never reported
// as MARKET_NO_SELLER_UNDER_CAP.
type MarketAskUnavailableError struct{ Reason string }

func (e *MarketAskUnavailableError) Error() string {
	return ErrNoAvailableAccounts.Error() + ": " + e.Reason
}
func (e *MarketAskUnavailableError) Unwrap() error { return ErrNoAvailableAccounts }

// MarketAskTerminalError is a terminal refusal of an ask-tier final
// admission (key moved or inactive, cap missing, market or free pricing
// off, model rate 0): the request ends, nothing was sent.
type MarketAskTerminalError struct{ Reason string }

func (e *MarketAskTerminalError) Error() string {
	return ErrNoAvailableAccounts.Error() + ": " + e.Reason
}

// CapRequired: answered as 403 MARKET_CAP_REQUIRED.
func (e *MarketAskTerminalError) CapRequired() bool {
	return e != nil && e.Reason == marketRefusalCapMissing
}

// MarketAskTerminalReason: the refusals of an ask-tier admission that no
// other seller can resolve.
func MarketAskTerminalReason(reason string) bool {
	switch reason {
	case marketRefusalFreePricingDisabled, marketRefusalKeyInactive, marketRefusalKeyMoved, marketRefusalCapMissing,
		marketRefusalMarketDisabled, marketRefusalNotPriced:
		return true
	}
	return false
}

// MarketAskKeyMissingCap reports a key bound to a free pricing tier without
// a cap (the handler's 403 precheck, before any user queue or flush).
func MarketAskKeyMissingCap(apiKey *APIKey) bool {
	return apiKey != nil && apiKey.GroupID != nil && apiKey.Group != nil && apiKey.Group.ID == *apiKey.GroupID &&
		apiKey.Group.IsMarketAsk() && apiKey.MarketMaxRate == nil
}

// ---------------------------------------------------------------------------
// Quote

// MarketQuote is the locked price of one market admission: Mode fixed (both
// rates nil) or ask (0 < Ask ≤ Cap, at most 4 decimals each).
type MarketQuote struct {
	Mode string
	Ask  *decimal.Decimal
	Cap  *decimal.Decimal
}

// IsAsk reports an ask quote.
func (q *MarketQuote) IsAsk() bool { return q != nil && q.Mode == MarketPricingAsk }

func (q *MarketQuote) clone() *MarketQuote {
	if q == nil {
		return nil
	}
	out := &MarketQuote{Mode: q.Mode}
	if q.Ask != nil {
		v := *q.Ask
		out.Ask = &v
	}
	if q.Cap != nil {
		v := *q.Cap
		out.Cap = &v
	}
	return out
}

// GroupRateFactor is the group rate factor an ask sale is billed with (the
// locked ask). ok=false for a fixed quote.
func (q *MarketQuote) GroupRateFactor() (float64, bool) {
	if !q.IsAsk() || q.Ask == nil {
		return 0, false
	}
	f, _ := q.Ask.Float64()
	return f, true
}

// Equal compares two quotes exactly (mode and decimal values).
func (q *MarketQuote) Equal(o *MarketQuote) bool {
	if q == nil || o == nil {
		return q == nil && o == nil
	}
	return q.Mode == o.Mode && equalMarketRate(q.Ask, o.Ask) && equalMarketRate(q.Cap, o.Cap)
}

func equalMarketRate(a, b *decimal.Decimal) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}

// ErrMarketQuoteInvalid: a stored admission row whose quote is incomplete or
// inconsistent (never written by this binary: the CHECK and the INSERT
// trigger of migration 139 refuse it).
var ErrMarketQuoteInvalid = errors.New("market admission quote invalid")

// DecodeMarketQuote is the one decoder of an admission row's quote (first
// insert, 40001 rerun, unknown-commit lookup, usage worker recovery and the
// settlement transaction). "" is a fixed admission (rows built in memory).
func DecodeMarketQuote(adm *MarketAdmission) (*MarketQuote, error) {
	if adm == nil {
		return nil, fmt.Errorf("%w: no admission", ErrMarketQuoteInvalid)
	}
	switch adm.PricingMode {
	case "", MarketPricingFixed:
		if adm.AskRate != nil || adm.CapRate != nil {
			return nil, fmt.Errorf("%w: fixed admission %d carries rates", ErrMarketQuoteInvalid, adm.ID)
		}
		return &MarketQuote{Mode: MarketPricingFixed}, nil
	case MarketPricingAsk:
	default:
		return nil, fmt.Errorf("%w: admission %d pricing mode %q", ErrMarketQuoteInvalid, adm.ID, adm.PricingMode)
	}
	if adm.AskRate == nil || adm.CapRate == nil || !validMarketRateValue(*adm.AskRate) || !validMarketRateValue(*adm.CapRate) ||
		adm.AskRate.GreaterThan(*adm.CapRate) {
		return nil, fmt.Errorf("%w: ask admission %d without a complete quote", ErrMarketQuoteInvalid, adm.ID)
	}
	ask, capRate := *adm.AskRate, *adm.CapRate
	return &MarketQuote{Mode: MarketPricingAsk, Ask: &ask, Cap: &capRate}, nil
}

// marketAdmissionMatchesRequest: the committed row is the one this attempt
// inserted (shared by the first insert, the 40001 rerun and the
// unknown-commit lookup by attempt id).
func marketAdmissionMatchesRequest(adm *MarketAdmission, req *MarketAdmissionRequest) bool {
	return adm != nil && req != nil && adm.ID > 0 && adm.AttemptID == req.AttemptID && adm.RequestRef == req.RequestRef &&
		adm.AccountID == req.AccountID && adm.GroupID == req.GroupID && adm.BuyerUserID == req.AuthUserID &&
		adm.APIKeyID == req.APIKeyID
}

// marketAdmissionMatchesProof: the row named by a settlement proof carries
// every proof field (the usage worker's quote recovery).
func marketAdmissionMatchesProof(adm *MarketAdmission, p *MarketSettlementProof) bool {
	return adm != nil && p != nil && adm.ID == p.AdmissionID && adm.AttemptID == p.AttemptID && adm.RequestRef == p.RequestRef &&
		adm.AccountID == p.AccountID && adm.GroupID == p.GroupID && adm.BuyerUserID == p.BuyerUserID && adm.APIKeyID == p.APIKeyID
}

// CheckMarketQuote compares the quote a market command was billed with
// against the stored admission (settlement transaction): an ask admission
// billed without its quote, or with another quote, is an integrity error
// (the whole charge rolls back). A command without a quote matches only a
// fixed admission (a fixed-tier sale is billed at the ordinary price).
func CheckMarketQuote(cmd *UsageBillingCommand, adm *MarketAdmission) error {
	stored, err := DecodeMarketQuote(adm)
	if err != nil {
		return marketIntegrityError("%v", err)
	}
	var billed *MarketQuote
	if cmd != nil && cmd.Settlement != nil {
		billed = cmd.Settlement.MarketQuote
	}
	if billed == nil {
		if stored.IsAsk() {
			return marketIntegrityError("ask admission %d billed without its quote", adm.ID)
		}
		return nil
	}
	if !billed.Equal(stored) {
		return marketIntegrityError("billed quote does not match admission %d", adm.ID)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Per-request quote evidence

// marketAskObserve records what a refused ask-tier final admission read in
// its snapshot: the key's latest cap (used by every later selection of the
// request, so a lowered cap still finds a cheaper seller) and the account's
// current ask or authoritative inactivity/unlisting (superseding any earlier
// wait-time cache copy for that account).
func marketAskObserve(ctx context.Context, accountID, groupID int64, f *MarketAuthoritativeFacts) {
	d := marketDispatchFromContext(ctx)
	if d == nil || d.evidence == nil || f == nil {
		return
	}
	d.evidence.mu.Lock()
	defer d.evidence.mu.Unlock()
	if f.Key != nil && f.Key.Found && f.Key.Cap != nil {
		v := *f.Key.Cap
		d.evidence.askCap = &v
	}
	// Authoritative database facts for this seller always supersede an
	// earlier wait-time scheduler cache copy.
	if f.Listing != nil || f.Account != nil || f.GroupFound {
		delete(d.evidence.askCached, accountID)
	}
	if marketAskFactsInactive(groupID, f, time.Now()) {
		if d.evidence.askInactive == nil {
			d.evidence.askInactive = map[int64]struct{}{}
		}
		d.evidence.askInactive[accountID] = struct{}{}
		delete(d.evidence.askSeen, accountID)
		return
	}
	if f.Listing != nil && f.Listing.AskRate != nil {
		if d.evidence.askSeen == nil {
			d.evidence.askSeen = map[int64]decimal.Decimal{}
		}
		d.evidence.askSeen[accountID] = *f.Listing.AskRate
		delete(d.evidence.askInactive, accountID)
	}
}

// marketAskFactsInactive reports whether the populated fields of an
// authoritative admission snapshot prove the seller is not a live, eligible
// listing in groupID (unlisted/moved, missing account or listing,
// persistently stopped/ineligible account, inactive owner, plan/membership
// or owner-event mismatch). Unpopulated zero fields (e.g. partial synthetic
// facts in unit tests) never trigger inactivity.
func marketAskFactsInactive(groupID int64, f *MarketAuthoritativeFacts, now time.Time) bool {
	if f == nil {
		return false
	}
	if f.GroupFound && (!f.AccountFound || f.Listing == nil) {
		return true
	}
	var listingOwner int64
	if f.Listing != nil {
		listingOwner = f.Listing.OwnerUserID
		if f.Listing.Status != "" {
			if f.Listing.Status != MarketListingStatusListed {
				return true
			}
			if groupID > 0 && (f.Listing.SelectedGroupID == nil || *f.Listing.SelectedGroupID != groupID) {
				return true
			}
		}
	}
	if f.Account != nil && !MarketAskSellerActive(f.Account, listingOwner, now) {
		return true
	}
	if f.OwnerUserStatus != "" && f.OwnerUserStatus != StatusActive {
		return true
	}
	if f.GroupFound && f.MembershipSource != AccountGroupSourceMarket {
		return true
	}
	if f.GroupFound && f.Listing != nil && f.Listing.Plan != nil && f.GroupMarketPlan != nil && *f.Listing.Plan != *f.GroupMarketPlan {
		return true
	}
	if f.LatestOwnerEventOwner != nil && listingOwner > 0 && *f.LatestOwnerEventOwner != listingOwner {
		return true
	}
	return false
}

// marketAskSeenInactive reports whether an authoritative admission snapshot
// in this request already proved accountID is not an active listed seller of
// the tier.
func marketAskSeenInactive(ctx context.Context, accountID int64) bool {
	d := marketDispatchFromContext(ctx)
	if d == nil || d.evidence == nil {
		return false
	}
	d.evidence.mu.Lock()
	defer d.evidence.mu.Unlock()
	_, ok := d.evidence.askInactive[accountID]
	return ok
}

// marketAskObserveCap records a cap read after a wait (dequeue check).
func marketAskObserveCap(ctx context.Context, capRate *decimal.Decimal) {
	d := marketDispatchFromContext(ctx)
	if d == nil || d.evidence == nil || capRate == nil {
		return
	}
	v := *capRate
	d.evidence.mu.Lock()
	d.evidence.askCap = &v
	d.evidence.mu.Unlock()
}

// marketAskObserveCachedAsk records the ask of a scheduler cache copy read
// after a wait (evidence that a seller may be at or below the cap; never a
// database fact).
func marketAskObserveCachedAsk(ctx context.Context, accountID int64, ask *decimal.Decimal) {
	d := marketDispatchFromContext(ctx)
	if d == nil || d.evidence == nil || ask == nil {
		return
	}
	d.evidence.mu.Lock()
	if d.evidence.askCached == nil {
		d.evidence.askCached = map[int64]decimal.Decimal{}
	}
	d.evidence.askCached[accountID] = *ask
	d.evidence.mu.Unlock()
}

// marketAskCachedAtOrBelow: a cache copy read after a wait showed an ask at
// or below capRate (the database / registry may say otherwise: then "no
// seller" is not confirmed).
func marketAskCachedAtOrBelow(ctx context.Context, capRate decimal.Decimal) bool {
	d := marketDispatchFromContext(ctx)
	if d == nil || d.evidence == nil {
		return false
	}
	d.evidence.mu.Lock()
	defer d.evidence.mu.Unlock()
	for _, ask := range d.evidence.askCached {
		if !ask.GreaterThan(capRate) {
			return true
		}
	}
	return false
}

// marketAskCap is the cap the request prices against: the latest one a
// final admission (or a dequeue check) read in the database, else the
// key's cap at request start.
func marketAskCap(ctx context.Context) *decimal.Decimal {
	d := marketDispatchFromContext(ctx)
	if d == nil {
		return nil
	}
	if d.evidence != nil {
		d.evidence.mu.Lock()
		latest := d.evidence.askCap
		d.evidence.mu.Unlock()
		if latest != nil {
			v := *latest
			return &v
		}
	}
	if d.APIKey.MarketMaxRate == nil {
		return nil
	}
	v := *d.APIKey.MarketMaxRate
	return &v
}

// marketAskSeenAsk: the account's ask as last read in the database by this
// request (ok=false when never read).
func marketAskSeenAsk(ctx context.Context, accountID int64) (decimal.Decimal, bool) {
	d := marketDispatchFromContext(ctx)
	if d == nil || d.evidence == nil {
		return decimal.Zero, false
	}
	d.evidence.mu.Lock()
	defer d.evidence.mu.Unlock()
	v, ok := d.evidence.askSeen[accountID]
	return v, ok
}

// MarkMarketAskWaitRace records an enqueue race on an ask-tier wait plan
// (the queue filled between the selection's read and the enqueue): the
// account is no longer offered as a wait plan for this request (its slot is
// still tried) and the selection runs again instead of answering 429.
// Returns false for every other selection (the caller keeps its 429).
func MarkMarketAskWaitRace(ctx context.Context, selection *AccountSelectionResult) bool {
	if selection == nil || selection.Account == nil || selection.Market == nil || selection.Market.PricingMode != MarketPricingAsk {
		return false
	}
	d := marketDispatchFromContext(ctx)
	if d == nil || d.evidence == nil {
		return false
	}
	d.evidence.mu.Lock()
	defer d.evidence.mu.Unlock()
	if d.evidence.askWaitRace == nil {
		d.evidence.askWaitRace = map[int64]struct{}{}
	}
	if _, seen := d.evidence.askWaitRace[selection.Account.ID]; seen {
		// Already raced once: a second race on the same plan cannot happen
		// (it is never offered again); keep the 429 as a safety stop.
		return false
	}
	d.evidence.askWaitRace[selection.Account.ID] = struct{}{}
	return true
}

func marketAskWaitRaced(ctx context.Context, accountID int64) bool {
	d := marketDispatchFromContext(ctx)
	if d == nil || d.evidence == nil {
		return false
	}
	d.evidence.mu.Lock()
	defer d.evidence.mu.Unlock()
	_, ok := d.evidence.askWaitRace[accountID]
	return ok
}

// marketListingAsk is the ask of a listed account's cached copy (nil when
// the snapshot carries none: older snapshot or a fixed tier).
func marketListingAsk(a *Account) *decimal.Decimal {
	if a == nil || a.MarketListing == nil || a.MarketListing.AskRate == nil {
		return nil
	}
	v := *a.MarketListing.AskRate
	return &v
}

// ---------------------------------------------------------------------------
// Final admission (ask tier)

// MarketAdmissionKey is the billed key row read in the admission snapshot of
// an ask tier (by api_key_id).
type MarketAdmissionKey struct {
	Found bool
	// Active: not soft-deleted, status active, not expired (database time).
	Active  bool
	UserID  int64
	GroupID *int64
	Cap     *decimal.Decimal
}

// evaluateMarketAskTerminal is the request-wide part of an ask-tier buyer's
// final admission, on the admission snapshot ("" = continue): free pricing
// on, the billed key (read by api_key_id) not deleted, active, not expired,
// still the authenticated user's key on this tier, with a cap. Each refusal
// is terminal: no other seller can resolve it.
func evaluateMarketAskTerminal(req *MarketAdmissionRequest, f *MarketAuthoritativeFacts) string {
	if !f.FreePricingEnabled {
		return marketRefusalFreePricingDisabled
	}
	k := f.Key
	if k == nil || !k.Found || !k.Active {
		return marketRefusalKeyInactive
	}
	if req.APIKeyID <= 0 || k.UserID != req.AuthUserID || k.GroupID == nil || *k.GroupID != req.GroupID {
		return marketRefusalKeyMoved
	}
	if k.Cap == nil {
		return marketRefusalCapMissing
	}
	return ""
}

// evaluateMarketAskQuote is the seller part ("" = admit): the listing's ask
// is in the tier's range and on its grid, at or below the latest cap, and
// the ask the candidate was selected with. A refusal is
// market_quote_invalid: this seller is excluded and the selection runs
// again with the latest cap (a cheaper seller may still qualify).
func evaluateMarketAskQuote(sel *MarketSelection, f *MarketAuthoritativeFacts) string {
	if f.Listing == nil || f.Listing.AskRate == nil || f.GroupAskRange == nil || !f.GroupAskRange.Valid() ||
		!f.GroupAskRange.Allows(*f.Listing.AskRate) {
		return marketRefusalQuoteInvalid
	}
	ask := *f.Listing.AskRate
	if f.Key == nil || f.Key.Cap == nil || ask.GreaterThan(*f.Key.Cap) {
		return marketRefusalQuoteInvalid
	}
	if sel.PricingMode != MarketPricingAsk || sel.Ask == nil || !sel.Ask.Equal(ask) {
		return marketRefusalQuoteInvalid
	}
	return ""
}

// ---------------------------------------------------------------------------
// Billing: quote of a market usage record

// MarketAskBaselineInput is frozen by the handler for an ask sale: where the
// session's sticky baseline is written after the settlement commits.
type MarketAskBaselineInput struct {
	GroupID        int64
	SessionHash    string
	OwnershipToken string
}

var marketQuoteRecoveryFailures atomic.Uint64

// recordMarketQuoteRecoveryFailure: the usage worker could not recover the
// locked quote of a market sale (database read failed, admission missing,
// proof identity mismatch, invalid stored quote). Same treatment as a failed
// billing write: ERROR log and ops counter here, no usage row, no charge, no
// baseline; there is no persistent retry.
func recordMarketQuoteRecoveryFailure(proof *MarketSettlementProof, reason string, err error) {
	marketQuoteRecoveryFailures.Add(1)
	var admissionID int64
	if proof != nil {
		admissionID = proof.AdmissionID
	}
	logger.L().Error("market usage quote recovery failed; the sale is not billed",
		zap.Int64("admission_id", admissionID),
		zap.String("reason", reason),
		zap.Error(err),
	)
}

// errMarketQuoteRecovery is returned by RecordUsage when the quote could not
// be recovered.
var errMarketQuoteRecovery = errors.New("market usage quote recovery failed")

// resolveMarketUsageQuote returns the locked quote a market usage record is
// billed with: the copy frozen before the send, else recovered from the
// admission row by the proof, BEFORE any amount is computed (so the amount,
// its fingerprint and the dedupe claim all follow the locked ask). nil, nil
// for a market command without a proof (the settlement shape check refuses
// it as an integrity error, as before).
//
// The worker's copy is one of three: an explicit fixed quote (Mode
// "fixed", no rates), a complete ask quote, or unknown (nil, an empty mode,
// an incomplete or invalid quote). Only an unknown copy is recovered; the
// one shortcut without a read is a nil copy on a group confirmed fixed
// (market_pricing never changes), which bills at the ordinary price exactly
// as before (the settlement still requires its admission row to be fixed).
// The result is always the normalized quote, never the caller's object.
// ResolveUsageQuote returns the locked quote a market usage record is
// billed with: the copy frozen before the send, else recovered from the
// admission row by the proof, BEFORE any amount is computed.
func (r *MarketRuntime) ResolveUsageQuote(ctx context.Context, proof *MarketSettlementProof, frozen *MarketQuote, group *Group) (*MarketQuote, error) {
	if quote, known := normalizeFrozenMarketQuote(frozen); known {
		return quote, nil
	}
	if frozen == nil && group != nil && proof != nil && group.ID == proof.GroupID && group.MarketPricing == MarketPricingFixed {
		return &MarketQuote{Mode: MarketPricingFixed}, nil
	}
	if proof == nil {
		return nil, nil
	}
	if r == nil || r.store == nil {
		recordMarketQuoteRecoveryFailure(proof, "no_store", nil)
		return nil, errMarketQuoteRecovery
	}
	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), marketAdmissionConfirmWindow)
	adm, err := r.store.GetMarketAdmission(readCtx, proof.AdmissionID)
	cancel()
	switch {
	case errors.Is(err, ErrMarketAdmissionNotFound):
		recordMarketQuoteRecoveryFailure(proof, "admission_missing", err)
		return nil, fmt.Errorf("%w: %v", errMarketQuoteRecovery, err)
	case err != nil:
		recordMarketQuoteRecoveryFailure(proof, "db_error", err)
		return nil, fmt.Errorf("%w: %v", errMarketQuoteRecovery, err)
	}
	if !marketAdmissionMatchesProof(adm, proof) {
		recordMarketQuoteRecoveryFailure(proof, "identity_mismatch", nil)
		return nil, fmt.Errorf("%w: admission identity does not match the proof", errMarketQuoteRecovery)
	}
	quote, err := DecodeMarketQuote(adm)
	if err != nil {
		recordMarketQuoteRecoveryFailure(proof, "quote_invalid", err)
		return nil, fmt.Errorf("%w: %v", errMarketQuoteRecovery, err)
	}
	return quote, nil
}

// ReloadMarketPricedGroup reads the group named by a market proof (the priced
// tier) for a worker copy without it.
func ReloadMarketPricedGroup(ctx context.Context, groupRepo GroupRepository, proof *MarketSettlementProof) (*Group, error) {
	if groupRepo == nil {
		recordMarketQuoteRecoveryFailure(proof, "group_unavailable", nil)
		return nil, errMarketQuoteRecovery
	}
	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), marketAdmissionConfirmWindow)
	group, err := groupRepo.GetByIDLite(readCtx, proof.GroupID)
	cancel()
	if err != nil || group == nil || group.ID != proof.GroupID {
		recordMarketQuoteRecoveryFailure(proof, "group_reload", err)
		return nil, fmt.Errorf("%w: priced group %d: %v", errMarketQuoteRecovery, proof.GroupID, err)
	}
	return group, nil
}

func (s *GatewayService) resolveMarketUsageQuote(ctx context.Context, proof *MarketSettlementProof, frozen *MarketQuote, group *Group) (*MarketQuote, error) {
	var rt *MarketRuntime
	if s != nil {
		rt = s.market
	}
	return rt.ResolveUsageQuote(ctx, proof, frozen, group)
}

func (s *GatewayService) reloadMarketPricedGroup(ctx context.Context, proof *MarketSettlementProof) (*Group, error) {
	var repo GroupRepository
	if s != nil {
		repo = s.groupRepo
	}
	return ReloadMarketPricedGroup(ctx, repo, proof)
}

// normalizeFrozenMarketQuote classifies a frozen quote: an explicit fixed
// quote or a complete ask quote is known (returned normalized); nil, an
// empty or unknown mode and an incomplete quote are unknown.
func normalizeFrozenMarketQuote(q *MarketQuote) (*MarketQuote, bool) {
	if q == nil {
		return nil, false
	}
	switch q.Mode {
	case MarketPricingFixed:
		if q.Ask == nil && q.Cap == nil {
			return &MarketQuote{Mode: MarketPricingFixed}, true
		}
	case MarketPricingAsk:
		if quote, err := DecodeMarketQuote(&MarketAdmission{PricingMode: MarketPricingAsk, AskRate: q.Ask, CapRate: q.Cap}); err == nil {
			return quote, true
		}
	}
	return nil, false
}

// askTier: the attempt is a buyer selection of a free pricing tier.
func (a *MarketAttempt) askTier() bool {
	return a != nil && a.Selection != nil && a.Selection.PricingMode == MarketPricingAsk
}

// writeAnthropicSSEError ends a response whose SSE headers were already
// committed (a ping was flushed) with an Anthropic SSE error event.
func writeAnthropicSSEError(c *gin.Context, errType, message string) {
	if c == nil {
		return
	}
	event := `data: {"type":"error","error":{"type":` + strconv.Quote(errType) + `,"message":` + strconv.Quote(message) + `}}` + "\n\n"
	_, _ = c.Writer.WriteString(event)
	c.Writer.Flush()
}

// marketPricingModeForUsage is usage_logs.market_pricing_mode: "ask" /
// "fixed" for a market-path row, nil otherwise.
func marketPricingModeForUsage(marketPath bool, quote *MarketQuote) *string {
	if !marketPath {
		return nil
	}
	mode := MarketPricingFixed
	if quote.IsAsk() {
		mode = MarketPricingAsk
	}
	return &mode
}

// writeMarketAskBaseline stores the session's settled ask after the charge
// committed (best effort, one Redis Lua: the frozen ownership token is still
// the session owner, the confirmed binding points to the served account and
// has a positive PTTL, and a stored baseline of the same buyer, account and
// token is only replaced by a later admission; TTL = the binding's PTTL).
func (s *GatewayService) writeMarketAskBaseline(ctx context.Context, in *MarketAskBaselineInput, proof *MarketSettlementProof, quote *MarketQuote) {
	if s == nil || in == nil || proof == nil || !quote.IsAsk() || quote.Ask == nil ||
		strings.TrimSpace(in.OwnershipToken) == "" || strings.TrimSpace(in.SessionHash) == "" || in.GroupID <= 0 {
		return
	}
	cache, ok := s.cache.(MarketAskBaselineCache)
	if !ok {
		return
	}
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if _, err := cache.WriteMarketAskBaseline(writeCtx, in.GroupID, in.SessionHash, proof.APIKeyID, MarketAskBaseline{
		AccountID: proof.AccountID, OwnershipToken: in.OwnershipToken, AdmissionID: proof.AdmissionID, Ask: *quote.Ask,
	}); err != nil {
		logger.L().Warn("gateway.market_ask_baseline_write_failed",
			zap.Int64("group_id", in.GroupID), zap.Int64("admission_id", proof.AdmissionID), zap.Error(err))
	}
}

// MarketAskBaseline is the last settled ask of a session on its bound
// account, within one sticky ownership generation (best effort).
type MarketAskBaseline struct {
	AccountID      int64
	OwnershipToken string
	AdmissionID    int64
	Ask            decimal.Decimal
}

// MarketAskBaselineCache is the Redis side of the sticky baseline
// (market_ask_baseline:{group}:{session}:{api_key_id}); implemented by the
// gateway cache in the repository. Get returns nil, nil when no baseline
// exists.
type MarketAskBaselineCache interface {
	GetMarketAskBaseline(ctx context.Context, groupID int64, sessionHash string, apiKeyID int64) (*MarketAskBaseline, error)
	WriteMarketAskBaseline(ctx context.Context, groupID int64, sessionHash string, apiKeyID int64, b MarketAskBaseline) (bool, error)
}

// stickyOwnershipCurrentKey carries the ownership generation the outer
// selection read (the baseline must belong to it).
type stickyOwnershipCurrentKey struct{}

func withStickyOwnershipCurrent(ctx context.Context, token string) context.Context {
	return context.WithValue(ctx, stickyOwnershipCurrentKey{}, token)
}

func stickyOwnershipCurrentFromContext(ctx context.Context) string {
	v, _ := ctx.Value(stickyOwnershipCurrentKey{}).(string)
	return v
}
