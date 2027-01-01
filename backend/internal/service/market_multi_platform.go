package service

import (
	"context"
	"errors"
	"fmt"
	"math"
	mathrand "math/rand"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"go.uber.org/zap"
)

// errMarketAdmissionStore tags transient store/DB/timeout failures during
// authoritative market admission so callers (e.g. bound ChatGPT conversations)
// can preserve client bindings instead of treating store hiccups as permanent
// account denials.
var errMarketAdmissionStore = errors.New("market admission store error")

// Cross-platform sharing market helpers for OpenAI/Codex, Antigravity, and
// Grok. Anthropic keeps its existing Claude-specific carpool/device path in
// market_dispatch.go and gateway_market_ask_selection.go untouched.

// MarketModelPricingFunc resolves the unit pricing for a platform's model.
type MarketModelPricingFunc func(model string) (*ModelPricing, bool)

// MarketUserRateFunc resolves the buyer's effective group rate multiplier
// (user override if present, else groupDefault).
type MarketUserRateFunc func(ctx context.Context, userID, groupID int64, groupDefault float64) float64

// StandardMarketModelPricingFunc wraps BillingService.GetModelPricing.
func StandardMarketModelPricingFunc(billing *BillingService) MarketModelPricingFunc {
	return func(model string) (*ModelPricing, bool) {
		if billing == nil {
			return nil, false
		}
		p, err := billing.GetModelPricing(model)
		if err != nil || p == nil {
			return nil, false
		}
		return p, true
	}
}

// AntigravityMarketModelPricingFunc wraps BillingService.GetAntigravityExactModelPricing.
func AntigravityMarketModelPricingFunc(billing *BillingService) MarketModelPricingFunc {
	return func(model string) (*ModelPricing, bool) {
		if billing == nil {
			return nil, false
		}
		return billing.GetAntigravityExactModelPricing(model)
	}
}

// MarketBillingRequestRefFromID normalizes an existing request ID into the
// raw request_ref expected by market_admissions so that
// MarketBillingRequestID(ref) == "client:" + ref matches CheckMarketCommandShape.
func MarketBillingRequestRefFromID(requestID string) string {
	ref := strings.TrimSpace(requestID)
	ref = strings.TrimPrefix(ref, "client:")
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return uuid.NewString()
	}
	if len(ref) > 128 {
		ref = ref[:128]
	}
	return ref
}

// ComputeMultiPlatformMarketPrice evaluates the sellability price inputs for
// OpenAI, Antigravity, or Grok. Zero or missing anywhere = not sellable.
func ComputeMultiPlatformMarketPrice(
	ctx context.Context,
	d *MarketDispatch,
	group *Group,
	model string,
	pricingFn MarketModelPricingFunc,
	userRateFn MarketUserRateFunc,
) (*MarketPriceSnapshot, bool) {
	model = strings.TrimSpace(model)
	if d == nil || d.APIKey == nil || group == nil || model == "" || pricingFn == nil {
		return nil, false
	}
	if d.APIKey.Group == nil || d.APIKey.Group.ID != group.ID {
		return nil, false
	}
	group = d.APIKey.Group
	pricing, ok := pricingFn(model)
	if !ok || pricing == nil || !(pricing.InputPricePerToken > 0) || !(pricing.OutputPricePerToken > 0) {
		return nil, false
	}
	userID := d.APIKey.UserID
	if d.APIKey.User != nil {
		userID = d.APIKey.User.ID
	}
	rate := group.RateMultiplier
	if userRateFn != nil {
		rate = userRateFn(ctx, userID, group.ID, group.RateMultiplier)
	}
	modelRate := group.ModelRateFor(model)
	discount := d.APIKey.User.PaygDiscountRate()
	for _, v := range []float64{rate, modelRate, discount} {
		if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
			return nil, false
		}
	}
	snap := &MarketPriceSnapshot{
		Model:          model,
		GroupRate:      rate,
		ModelRate:      modelRate,
		UserDiscount:   discount,
		InputPerToken:  pricing.InputPricePerToken,
		OutputPerToken: pricing.OutputPricePerToken,
	}
	if pricing.Snapshot != nil {
		snap.PriceVersion = pricing.Snapshot.Version
	}
	return snap, true
}

// CachedMultiPlatformMarketPrice caches ComputeMultiPlatformMarketPrice per
// request on MarketDispatch (keyed by model|groupID).
func CachedMultiPlatformMarketPrice(
	ctx context.Context,
	d *MarketDispatch,
	group *Group,
	model string,
	pricingFn MarketModelPricingFunc,
	userRateFn MarketUserRateFunc,
) (*MarketPriceSnapshot, bool) {
	if d == nil || group == nil {
		return nil, false
	}
	model = strings.TrimSpace(model)
	key := model + "|" + strconv.FormatInt(group.ID, 10)
	d.mu.Lock()
	if d.priceDone && d.priceKey == key {
		snap := d.priceSnap
		d.mu.Unlock()
		return snap, snap != nil
	}
	d.mu.Unlock()
	snap, ok := ComputeMultiPlatformMarketPrice(ctx, d, group, model, pricingFn, userRateFn)
	if !ok {
		snap = nil
	}
	d.mu.Lock()
	d.priceKey, d.priceSnap, d.priceDone = key, snap, true
	d.mu.Unlock()
	return snap, ok
}

// MultiPlatformAskModelRateZero reports whether the billed key's tier
// explicitly configures a model rate <= 0 or non-finite for model.
func MultiPlatformAskModelRateZero(dispatch *MarketDispatch, group *Group, model string) bool {
	g := group
	if dispatch != nil && dispatch.APIKey != nil && dispatch.APIKey.Group != nil && group != nil && dispatch.APIKey.Group.ID == group.ID {
		g = dispatch.APIKey.Group
	}
	if g == nil {
		return false
	}
	return marketModelRateConfiguredInvalid(g.ModelRateMultipliers, strings.TrimSpace(model))
}

// ClassifyMultiPlatformCandidate classifies an OpenAI, Antigravity, or Grok
// candidate account for scheduling in group. Mirrors Claude's
// classifyMarketCandidateInGroup semantics without Anthropic-specific carpool
// device rules.
func (r *MarketRuntime) ClassifyMultiPlatformCandidate(
	ctx context.Context,
	runModeSimple bool,
	account *Account,
	group *Group,
	sellable bool,
	priceCheck func() bool,
) (string, *MarketSelection) {
	if account == nil {
		return MarketClassExcluded, nil
	}
	listed := r.marketAccountListed(account) || marketOwnerCheckMarked(ctx, account.ID)
	if runModeSimple {
		if listed {
			return MarketClassExcluded, nil
		}
		return MarketClassNone, nil
	}
	if group == nil || !group.MarketTier {
		if !listed {
			return MarketClassNone, nil
		}
		if group == nil {
			return MarketClassExcluded, nil
		}
		sel := multiPlatformOwnerCandidate(ctx, account, group)
		if r.marketListingPending(account.ID) {
			if sel != nil {
				markMarketSharedEvidence(ctx)
			}
			return MarketClassExcluded, nil
		}
		if sel != nil {
			return MarketClassOwner, sel
		}
		return MarketClassExcluded, nil
	}

	// Market tier: strict platform match required.
	if !IsMarketSupportedPlatform(group.Platform) || account.Platform != group.Platform {
		return MarketClassExcluded, nil
	}
	if slices.Contains(account.MarketGroupIDs, group.ID) {
		sel, reason := r.multiPlatformBuyerSelection(ctx, account, group, sellable, priceCheck)
		if reason != "" {
			return MarketClassExcluded, nil
		}
		return MarketClassBuyer, sel
	}
	if !group.IsMarketAsk() && slices.Contains(account.GroupIDs, group.ID) && !listed && account.OwnerUserID == nil {
		return MarketClassPlatform, &MarketSelection{
			Class:       MarketClassPlatform,
			AccountID:   account.ID,
			GroupID:     group.ID,
			Concurrency: account.Concurrency,
		}
	}
	return MarketClassExcluded, nil
}

func multiPlatformOwnerCandidate(ctx context.Context, account *Account, group *Group) *MarketSelection {
	authUser := authUserIDFromContext(ctx)
	if authUser <= 0 {
		if d := marketDispatchFromContext(ctx); d != nil && d.APIKey != nil {
			authUser = d.APIKey.UserID
		}
	}
	if account == nil || group == nil || marketDispatchFromContext(ctx) == nil ||
		!group.UsesHostedUsage() || !group.IsExclusive || !group.IsActive() || group.MarketTier ||
		account.OwnerUserID == nil || authUser <= 0 || *account.OwnerUserID != authUser ||
		!slices.Contains(account.GroupIDs, group.ID) {
		return nil
	}
	return &MarketSelection{
		Class:       MarketClassOwner,
		AccountID:   account.ID,
		GroupID:     group.ID,
		OwnerUserID: authUser,
		Concurrency: account.Concurrency,
	}
}

func (r *MarketRuntime) multiPlatformBuyerSelection(
	ctx context.Context,
	account *Account,
	group *Group,
	sellable bool,
	priceCheck func() bool,
) (*MarketSelection, string) {
	dispatch := marketDispatchFromContext(ctx)
	if dispatch == nil {
		return nil, "no_final_admission"
	}
	if !r.MarketEnabledFor(group) {
		return nil, "market_disabled"
	}
	listing := account.MarketListing
	if listing == nil || listing.GroupID != group.ID || account.OwnerUserID == nil || *account.OwnerUserID != listing.OwnerUserID {
		return nil, "listing_snapshot"
	}
	if MarketAccountIneligibleReason(account) != "" || !IsMarketAccountSchedulable(account) {
		return nil, "ineligible"
	}
	if !MarketTierAllowsAccount(account, group.IsMarketAsk()) {
		return nil, "relay_fixed_tier"
	}
	if account.Concurrency <= 0 {
		return nil, "buyer_capacity"
	}
	sel := &MarketSelection{
		Class:               MarketClassBuyer,
		AccountID:           account.ID,
		GroupID:             group.ID,
		OwnerUserID:         listing.OwnerUserID,
		ListingVersion:      listing.Version,
		Concurrency:         account.Concurrency,
		BuyerMaxConcurrency: account.Concurrency,
		SelfPurchase:        dispatch.APIKey.UserID == listing.OwnerUserID,
	}
	if group.IsMarketAsk() {
		if listing.AskRate == nil {
			return nil, "no_ask"
		}
		ask := *listing.AskRate
		sel.PricingMode, sel.Ask = MarketPricingAsk, &ask
	}
	if !sellable {
		return sel, ""
	}
	if priceCheck != nil && !priceCheck() {
		return nil, "not_priced"
	}
	return sel, ""
}

// IsMultiPlatformControlCandidate checks whether an account may serve a
// non-billed control-plane request (e.g. fetchAvailableModels, loadCodeAssist,
// /grok/v1/models, /v1/models) in group:
//   - On a market tier: allows active listed buyer accounts of that tier (no
//     market_admissions row created) OR unowned admin platform accounts.
//   - On any non-market group (including owner hosted groups): excludes listed
//     accounts so an owner's shared account is never touched by hosted control
//     requests.
func (r *MarketRuntime) IsMultiPlatformControlCandidate(account *Account, group *Group) bool {
	if account == nil || group == nil {
		return false
	}
	if account.Platform != group.Platform {
		return false
	}
	listed := r.marketAccountListed(account)
	if !group.MarketTier {
		if listed {
			return false
		}
		return slices.Contains(account.GroupIDs, group.ID)
	}
	// Market tier control path: active listed seller OR unowned admin platform member.
	if slices.Contains(account.MarketGroupIDs, group.ID) {
		listing := account.MarketListing
		if listing == nil || listing.GroupID != group.ID || account.OwnerUserID == nil || *account.OwnerUserID != listing.OwnerUserID {
			return false
		}
		return MarketAccountIneligibleReason(account) == "" && IsMarketAccountSchedulable(account)
	}
	if !group.IsMarketAsk() && slices.Contains(account.GroupIDs, group.ID) && !listed && account.OwnerUserID == nil {
		return IsMarketAccountSchedulable(account)
	}
	return false
}

// CheckMultiPlatformAskGates evaluates the request-wide gates of an ask-tier
// selection and returns the buyer's cap rate.
func (r *MarketRuntime) CheckMultiPlatformAskGates(
	ctx context.Context,
	group *Group,
	requestedModel string,
	priceCheck func() bool,
	modelRateZero func() bool,
) (*decimal.Decimal, error) {
	dispatch := marketDispatchFromContext(ctx)
	if dispatch == nil {
		return nil, ErrNoAvailableAccounts
	}
	if on, known := r.enabledState(); !known {
		return nil, &MarketAskUnavailableError{Reason: marketRefusalStateUnknown}
	} else if !on {
		return nil, &MarketAskUnavailableError{Reason: marketRefusalMarketDisabled}
	}
	if on, known := r.freePricingState(); !known {
		return nil, &MarketAskUnavailableError{Reason: marketRefusalStateUnknown}
	} else if !on {
		return nil, &MarketAskUnavailableError{Reason: marketRefusalFreePricingDisabled}
	}
	authUser := authUserIDFromContext(ctx)
	if authUser <= 0 && dispatch.APIKey != nil {
		authUser = dispatch.APIKey.UserID
	}
	if !marketKeyBilledTo(dispatch, authUser, group.ID) {
		return nil, ErrNoAvailableAccounts
	}
	capRate := marketAskCap(ctx)
	if capRate == nil {
		return nil, ErrMarketAskCapMissing
	}
	if priceCheck != nil && !priceCheck() {
		if modelRateZero != nil && modelRateZero() {
			return nil, &MarketAskUnavailableError{Reason: marketRefusalNotPriced}
		}
		return nil, &MarketAskUnavailableError{Reason: marketRefusalPriceUnavailable}
	}
	return capRate, nil
}

// ConfirmMultiPlatformNoSellerUnderCap returns true only when neither the
// candidate scan nor the fresh registry knows any active seller at or below
// capRate.
func (r *MarketRuntime) ConfirmMultiPlatformNoSellerUnderCap(
	ctx context.Context,
	group *Group,
	capRate decimal.Decimal,
	underCapSeen bool,
) bool {
	if underCapSeen || group == nil || marketAskCachedAtOrBelow(ctx, capRate) {
		return false
	}
	if r == nil {
		return false
	}
	return !r.askTierHasSellerAtOrBelow(group.ID, capRate, func(id int64) (decimal.Decimal, bool) {
		return marketAskSeenAsk(ctx, id)
	}, func(id int64) bool {
		return marketAskSeenInactive(ctx, id)
	})
}

// AdjustMultiPlatformBuyerLoads adjusts candidate load rates for market buyer
// accounts using the tighter of total and buyer concurrency.
func (r *MarketRuntime) AdjustMultiPlatformBuyerLoads(
	ctx context.Context,
	concurrencyService *ConcurrencyService,
	group *Group,
	accounts []*Account,
	loads map[int64]*AccountLoadInfo,
) {
	if r == nil || concurrencyService == nil || group == nil || !group.MarketTier || len(accounts) == 0 || loads == nil {
		return
	}
	buyers := make(map[int64]*MarketSelection)
	ids := make([]int64, 0)
	for _, acc := range accounts {
		if class, sel := r.ClassifyMultiPlatformCandidate(ctx, false, acc, group, false, nil); class == MarketClassBuyer && sel != nil {
			buyers[acc.ID] = sel
			ids = append(ids, acc.ID)
		}
	}
	if len(ids) == 0 {
		return
	}
	counts, err := concurrencyService.GetAccountBuyerConcurrencyBatch(ctx, ids)
	if err != nil {
		counts = nil
	}
	for id, sel := range buyers {
		info := loads[id]
		if info == nil {
			info = &AccountLoadInfo{AccountID: id}
			loads[id] = info
		}
		if counts == nil {
			if info.LoadRate < 100 {
				info.LoadRate = 100
			}
			continue
		}
		buyerRate := (counts[id] + info.WaitingCount) * 100 / sel.BuyerMaxConcurrency
		totalRate := (info.CurrentConcurrency + info.WaitingCount) * 100 / sel.Concurrency
		for _, rate := range []int{buyerRate, totalRate} {
			if rate > info.LoadRate {
				info.LoadRate = rate
			}
		}
	}
}

// MultiPlatformAskCandidate is a ranked buyer candidate on a non-Anthropic ask tier.
type MultiPlatformAskCandidate struct {
	Account      *Account
	Selection    *MarketSelection
	Ask          decimal.Decimal
	AffinityTier int
	LoadRate     int
	Waiting      int
	LoadKnown    bool
}

// RankMultiPlatformAskCandidates sorts ask-tier candidates by ask ASC, then
// optional client affinity tier ASC, priority ASC, load rate ASC, with random
// tie-breaking among equal tuples.
func RankMultiPlatformAskCandidates(cands []*MultiPlatformAskCandidate) {
	if len(cands) <= 1 {
		return
	}
	mathrand.Shuffle(len(cands), func(i, j int) { cands[i], cands[j] = cands[j], cands[i] })
	sort.SliceStable(cands, func(i, j int) bool {
		a, b := cands[i], cands[j]
		if c := a.Ask.Cmp(b.Ask); c != 0 {
			return c < 0
		}
		if a.AffinityTier != b.AffinityTier {
			return a.AffinityTier < b.AffinityTier
		}
		if a.Account.Priority != b.Account.Priority {
			return a.Account.Priority < b.Account.Priority
		}
		return a.LoadRate < b.LoadRate
	})
}

// AdmitMultiPlatformAttempt runs the authoritative pre-send database admission
// for OpenAI, Antigravity, and Grok candidates (buyer, owner, or platform).
// For buyer attempts it inserts the immutable market_admissions row, verifies
// the locked quote, renews the dual buyer lease when concurrencyService is
// present, and freezes MarketPath/Proof/Price/Quote on attempt.
func (r *MarketRuntime) AdmitMultiPlatformAttempt(
	ctx context.Context,
	account *Account,
	attempt *MarketAttempt,
	group *Group,
	priceModel string,
	requestRef string,
	runModeSimple bool,
	concurrencyService *ConcurrencyService,
	priceEval func() (*MarketPriceSnapshot, bool),
	modelRateZero func() bool,
) error {
	if attempt == nil || attempt.Selection == nil {
		return nil
	}
	sel := attempt.Selection
	if account == nil || sel.AccountID != account.ID {
		return ErrMarketAdmissionRejected
	}
	if runModeSimple {
		return ErrMarketAdmissionRejected
	}
	if r == nil || r.store == nil {
		return fmt.Errorf("%w: %w", ErrMarketAdmissionRejected, errMarketAdmissionStore)
	}
	dispatch := marketDispatchFromContext(ctx)
	authUser := authUserIDFromContext(ctx)
	apiKeyID := authAPIKeyIDFromContext(ctx)
	if dispatch != nil && dispatch.APIKey != nil {
		if authUser <= 0 {
			authUser = dispatch.APIKey.UserID
		}
		if apiKeyID <= 0 {
			apiKeyID = dispatch.APIKey.ID
		}
	}
	req := &MarketAdmissionRequest{
		Class:      sel.Class,
		AccountID:  account.ID,
		GroupID:    sel.GroupID,
		AuthUserID: authUser,
		APIKeyID:   apiKeyID,
	}
	priceModel = strings.TrimSpace(priceModel)
	if sel.Class == MarketClassBuyer {
		if !marketKeyBilledTo(dispatch, authUser, sel.GroupID) {
			logMarketAdmission(ctx, sel, "billing_group_mismatch", nil)
			return ErrMarketAdmissionRejected
		}
		requestRef = strings.TrimSpace(requestRef)
		if requestRef == "" {
			logMarketAdmission(ctx, sel, "missing_request_ref", nil)
			return ErrMarketAdmissionRejected
		}
		var price *MarketPriceSnapshot
		ok := group != nil
		if ok && priceEval != nil {
			price, ok = priceEval()
		}
		if !ok {
			if sel.PricingMode == MarketPricingAsk && group != nil {
				reason := marketRefusalPriceUnavailable
				if modelRateZero != nil && modelRateZero() {
					reason = marketRefusalNotPriced
				}
				logMarketAdmission(ctx, sel, reason, nil)
				return &MarketAskTerminalError{Reason: reason}
			}
			logMarketAdmission(ctx, sel, "not_priced", nil)
			return ErrMarketListingInvalidated
		}
		attempt.Price = price
		req.AttemptID = uuid.NewString()
		req.RequestRef = requestRef
		req.APIKeyID = dispatch.APIKey.ID
	}
	if sel.Class == MarketClassOwner && !marketKeyBilledTo(dispatch, authUser, sel.GroupID) {
		logMarketAdmission(ctx, sel, "billing_group_mismatch", nil)
		return ErrMarketAdmissionRejected
	}
	if sel.Class == MarketClassOwner && r.marketListingPending(account.ID) {
		logMarketAdmission(ctx, sel, marketRefusalPending, nil)
		markMarketSharedEvidence(ctx)
		return ErrMarketListingInvalidated
	}

	admitCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), marketAdmissionTimeout)
	verdict, err := r.store.AdmitMarketCandidate(admitCtx, req, func(f *MarketAuthoritativeFacts) string {
		return MarketFinalAdmissionReason(ctx, sel, req, f, priceModel)
	})
	cancel()
	if err != nil {
		if sel.Class != MarketClassBuyer {
			logMarketAdmission(ctx, sel, "db_error", err)
			return fmt.Errorf("%w: %w", ErrMarketAdmissionRejected, errMarketAdmissionStore)
		}
		confirmCtx, confirmCancel := context.WithTimeout(context.WithoutCancel(ctx), marketAdmissionConfirmWindow)
		row, confirmErr := r.store.GetMarketAdmissionByAttempt(confirmCtx, req.AttemptID)
		confirmCancel()
		if confirmErr != nil || !marketAdmissionMatchesRequest(row, req) {
			logMarketAdmission(ctx, sel, "unknown_commit", err)
			return fmt.Errorf("%w: %w", ErrMarketAdmissionRejected, errMarketAdmissionStore)
		}
		verdict = &MarketAdmissionVerdict{Admitted: true, Admission: row}
	}
	if verdict == nil || !verdict.Admitted {
		reason := "rejected"
		if verdict != nil {
			reason = verdict.Reason
		}
		logMarketAdmission(ctx, sel, reason, nil)
		if reason == marketRefusalShared {
			markMarketSharedEvidence(ctx)
		}
		if verdict != nil && verdict.Facts != nil && verdict.Facts.GroupMarketPricing == MarketPricingAsk && sel.Class == MarketClassBuyer {
			marketAskObserve(ctx, account.ID, sel.GroupID, verdict.Facts)
			if MarketAskTerminalReason(reason) {
				return &MarketAskTerminalError{Reason: reason}
			}
		}
		if verdict != nil && marketRefusalInvalidatesListing(reason) {
			return ErrMarketListingInvalidated
		}
		return ErrMarketAdmissionRejected
	}
	if sel.Class == MarketClassOwner && r.marketListingPending(account.ID) {
		logMarketAdmission(ctx, sel, marketRefusalPending, nil)
		markMarketSharedEvidence(ctx)
		return ErrMarketListingInvalidated
	}
	if ctx.Err() != nil {
		logMarketAdmission(ctx, sel, "request_cancelled", ctx.Err())
		return ctx.Err()
	}
	if sel.Class == MarketClassBuyer {
		a := verdict.Admission
		if a == nil || !marketAdmissionMatchesRequest(a, req) {
			logMarketAdmission(ctx, sel, "admission_identity", nil)
			return ErrMarketAdmissionRejected
		}
		quote, quoteErr := DecodeMarketQuote(a)
		askExpected := sel.PricingMode == MarketPricingAsk ||
			(verdict.Facts != nil && verdict.Facts.GroupMarketPricing == MarketPricingAsk)
		if quoteErr != nil || quote.IsAsk() != askExpected || (quote.IsAsk() && !equalMarketRate(quote.Ask, sel.Ask)) {
			logMarketAdmission(ctx, sel, "quote_incomplete", quoteErr)
			return ErrMarketAdmissionRejected
		}
		if concurrencyService != nil {
			if held, renewErr := concurrencyService.RenewBuyerLease(ctx, account.ID, sel.LeaseID); renewErr != nil || !held {
				logMarketAdmission(ctx, sel, "lease_lost", renewErr)
				return ErrMarketAdmissionRejected
			}
		}
		attempt.MarketPath = true
		attempt.Quote = quote
		if attempt.Price != nil && quote.IsAsk() {
			attempt.Price.PricingMode = MarketPricingAsk
			attempt.Price.AskRate, attempt.Price.CapRate = quote.clone().Ask, quote.clone().Cap
		}
		attempt.Proof = &MarketSettlementProof{
			AdmissionID: a.ID,
			AttemptID:   a.AttemptID,
			RequestRef:  a.RequestRef,
			AccountID:   a.AccountID,
			GroupID:     a.GroupID,
			BuyerUserID: a.BuyerUserID,
			APIKeyID:    a.APIKeyID,
		}
	}
	return nil
}

// VerifyHostedOwnerNotListed runs an authoritative DB owner-path check
// (MarketClassOwner) before sending upstream on an exclusive hosted group so a
// listed/shared account can never serve owner self-use even if the local
// registry poll has not caught up yet.
func (r *MarketRuntime) VerifyHostedOwnerNotListed(
	ctx context.Context,
	account *Account,
	group *Group,
	runModeSimple bool,
) error {
	if r == nil || r.store == nil || account == nil || group == nil {
		return nil
	}
	if !group.UsesHostedUsage() || !group.IsExclusive || group.MarketTier || account.OwnerUserID == nil {
		return nil
	}
	sel := multiPlatformOwnerCandidate(ctx, account, group)
	if sel == nil {
		// If the account is listed locally and isn't a valid owner candidate,
		// block sending on this path.
		if r.marketAccountListed(account) {
			return ErrMarketListingInvalidated
		}
		return nil
	}
	attempt := &MarketAttempt{Selection: sel}
	return r.AdmitMultiPlatformAttempt(ctx, account, attempt, group, "", "", runModeSimple, nil, nil, nil)
}

// WriteMultiPlatformAskBaseline stores the session's settled ask after the
// charge committed (best effort).
func WriteMultiPlatformAskBaseline(ctx context.Context, cache GatewayCache, in *MarketAskBaselineInput, proof *MarketSettlementProof, quote *MarketQuote) {
	if cache == nil || in == nil || proof == nil || !quote.IsAsk() || quote.Ask == nil ||
		strings.TrimSpace(in.OwnershipToken) == "" || strings.TrimSpace(in.SessionHash) == "" || in.GroupID <= 0 {
		return
	}
	baselineCache, ok := cache.(MarketAskBaselineCache)
	if !ok {
		return
	}
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if _, err := baselineCache.WriteMarketAskBaseline(writeCtx, in.GroupID, in.SessionHash, proof.APIKeyID, MarketAskBaseline{
		AccountID: proof.AccountID, OwnershipToken: in.OwnershipToken, AdmissionID: proof.AdmissionID, Ask: *quote.Ask,
	}); err != nil {
		logger.L().Warn("gateway.market_ask_baseline_write_failed",
			zap.Int64("group_id", in.GroupID), zap.Int64("admission_id", proof.AdmissionID), zap.Error(err))
	}
}
