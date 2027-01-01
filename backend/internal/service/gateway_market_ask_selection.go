package service

import (
	"context"
	"math"
	mathrand "math/rand"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/shopspring/decimal"
	"go.uber.org/zap"
)

// Free pricing (B), BE2: the selection of an ask tier.
//
// selectAccountWithLoadAwareness branches here once the real group is
// resolved (claude_code_only), the market context is set and
// attachMarketSelection is registered, before the batch / non-batch split:
// LoadBatchEnabled=false, a failed load read and the legacy order never
// bring an ask tier back to the generic layers (model routing, the sticky
// layer, the load-aware layer, the fallback queue).
//
//  1. Gates, each with its own reason and decided before any candidate is
//     judged: a final-admission path (Messages), market on, free pricing on,
//     the billed key on this tier with a cap, a priced model (model rate > 0).
//     Only after all of them can an empty candidate set mean
//     MARKET_NO_SELLER_UNDER_CAP.
//  2. Candidates: buyer class only (listed in this tier; platform accounts
//     never serve an ask tier), a listing snapshot with an ask (a snapshot
//     without one drops only that candidate), ask ≤ cap, and every
//     eligibility check of the generic layers (schedulable, platform, model
//     support and model rate limit, allowlists, quota, window cost, RPM; the
//     new-session 5h gate on the fresh copy).
//  3. Order: ask ascending; priority, device affinity (a registered carpool
//     device), load and a random draw order candidates of the same ask only.
//  4. Sticky: with a valid baseline (same buyer key, same ownership
//     generation, same account) and a current ask ≤ baseline, the bound
//     account's slot is tried first; otherwise it is an ordinary candidate (a
//     raised ask is priced like a new session and may still win).
//  5. An immediate slot (dual ZSET) is tried on EVERY candidate in that order
//     before any wait plan; an old LoadRate ≥ 100 never skips a try.
//  6. Wait plan: by (ask, queue length); a full queue is skipped so that a
//     pricier queue with room is used; an enqueue race removes that account
//     from the wait plans of this request (MarkMarketAskWaitRace).

type marketAskSelectInput struct {
	group             *Group
	groupID           *int64
	sessionHash       string
	requestedModel    string
	excluded          map[int64]struct{}
	stickyAccountID   int64
	stickyFromPointer bool
	platform          string
	hasForcePlatform  bool
	sessionKey        func(*Account) string
	cfg               config.GatewaySchedulingConfig
}

type marketAskCandidate struct {
	account   *Account
	ask       decimal.Decimal
	sticky    bool
	affinity  bool
	loadRate  int
	waiting   int
	loadKnown bool
}

// marketAskGates are the request-wide conditions of an ask-tier selection;
// it returns the cap the request prices against.
func (s *GatewayService) marketAskGates(ctx context.Context, group *Group, requestedModel string) (*decimal.Decimal, error) {
	dispatch := marketDispatchFromContext(ctx)
	if dispatch == nil {
		// No final admission on this path (count_tokens, Ops retries, other
		// handlers): a listed account is never used.
		return nil, ErrNoAvailableAccounts
	}
	// A switch never read successfully is unknown, not "off" (a retryable
	// generic answer, never a confirmed refusal).
	if on, known := s.market.enabledState(); !known {
		return nil, &MarketAskUnavailableError{Reason: marketRefusalStateUnknown}
	} else if !on {
		return nil, &MarketAskUnavailableError{Reason: marketRefusalMarketDisabled}
	}
	if on, known := s.market.freePricingState(); !known {
		return nil, &MarketAskUnavailableError{Reason: marketRefusalStateUnknown}
	} else if !on {
		return nil, &MarketAskUnavailableError{Reason: marketRefusalFreePricingDisabled}
	}
	if !marketKeyBilledTo(dispatch, authUserIDFromContext(ctx), group.ID) {
		return nil, ErrNoAvailableAccounts
	}
	capRate := marketAskCap(ctx)
	if capRate == nil {
		return nil, ErrMarketAskCapMissing
	}
	if _, ok := s.marketPrice(ctx, dispatch, group, requestedModel); !ok {
		if marketAskModelRateZero(dispatch, group, requestedModel) {
			// Confirmed: the tier configures a model rate ≤ 0 (or a
			// non-finite one) for this model.
			return nil, &MarketAskUnavailableError{Reason: marketRefusalNotPriced}
		}
		// Any other price failure (no price entry, a lookup failure) is not
		// a confirmed refusal: the retryable generic answer.
		return nil, &MarketAskUnavailableError{Reason: marketRefusalPriceUnavailable}
	}
	return capRate, nil
}

// marketAskModelRateZero: the billed key's tier configures a model rate
// ≤ 0 or a non-finite one for the model (the only confirmed "not priced" of
// an ask tier; a price that cannot be evaluated is not).
func marketAskModelRateZero(dispatch *MarketDispatch, group *Group, model string) bool {
	g := group
	if dispatch != nil && dispatch.APIKey.Group != nil && group != nil && dispatch.APIKey.Group.ID == group.ID {
		g = dispatch.APIKey.Group
	}
	if g == nil {
		return false
	}
	return marketModelRateConfiguredInvalid(g.ModelRateMultipliers, claude.NormalizeModelID(strings.TrimSpace(model)))
}

// marketModelRateConfiguredInvalid: the configured model rate factor (as
// stored, before Group.ModelRateFor's sanitizing) is ≤ 0 or non-finite.
func marketModelRateConfiguredInvalid(rates map[string]float64, model string) bool {
	name := strings.ToLower(strings.TrimSpace(model))
	if name == "" {
		return false
	}
	v, ok := rates[name]
	if !ok {
		return false
	}
	return math.IsNaN(v) || math.IsInf(v, 0) || v <= 0
}

func (s *GatewayService) selectMarketAskAccount(ctx context.Context, in marketAskSelectInput) (*AccountSelectionResult, error) {
	if in.hasForcePlatform && in.platform != PlatformAnthropic {
		// An ask tier sells anthropic setup-token accounts only.
		return nil, ErrNoAvailableAccounts
	}
	if s.isRunModeSimple() {
		// Simple mode never sells (listed accounts are excluded there).
		return nil, ErrNoAvailableAccounts
	}
	capRate, err := s.marketAskGates(ctx, in.group, in.requestedModel)
	if err != nil {
		return nil, err
	}
	// Unfiltered: the market classification runs below per candidate, and a
	// seller that is temporarily unavailable right now (rate limited,
	// overloaded, temp-unschedulable, a stale snapshot) still counts when
	// deciding whether any live seller quotes at or below the cap.
	accounts, useMixed, err := s.listSchedulableAccountsUnfiltered(ctx, in.groupID, in.platform, in.hasForcePlatform)
	if err != nil {
		return nil, err
	}
	ctx = s.withWindowCostPrefetch(ctx, accounts)
	ctx = s.withRPMPrefetch(ctx, accounts)

	cands, underCap := s.marketAskCandidates(ctx, in, accounts, useMixed, *capRate)
	if len(cands) == 0 {
		if noStickyRebindAccountID(ctx) > 0 {
			return nil, ErrLongSessionBoundAccountUnavailable
		}
		// Confirmed only when neither the scheduler's copies nor the
		// listing registry (which also sees live sellers the scheduler does
		// not list right now: rate limited, overloaded, temp-unschedulable)
		// know an active seller at or below the cap.
		if !underCap && !marketAskCachedAtOrBelow(ctx, *capRate) &&
			!s.market.askTierHasSellerAtOrBelow(in.group.ID, *capRate, func(id int64) (decimal.Decimal, bool) {
				return marketAskSeenAsk(ctx, id)
			}, func(id int64) bool {
				return marketAskSeenInactive(ctx, id)
			}) {
			logger.FromContext(ctx).Info("gateway.market_no_seller_under_cap",
				zap.Int64("group_id", derefGroupID(in.groupID)), zap.String("cap", capRate.String()))
			return nil, ErrMarketNoSellerUnderCap
		}
		return nil, s.marketAskSelectionFailure(ctx, in, accounts, useMixed)
	}
	s.rankMarketAskCandidates(ctx, cands)

	tried := make(map[int64]bool, len(cands))
	if c := marketAskFind(cands, in.stickyAccountID); c != nil && s.marketAskBaselineHolds(ctx, in, c) {
		tried[c.account.ID] = true
		if res := s.tryMarketAskSlot(ctx, in, c, *capRate); res != nil {
			s.touchStickyHit(ctx, in.groupID, in.sessionHash, res.Account, in.stickyFromPointer)
			return res, nil
		}
	}
	for _, c := range cands {
		if tried[c.account.ID] {
			continue
		}
		tried[c.account.ID] = true
		if res := s.tryMarketAskSlot(ctx, in, c, *capRate); res != nil {
			if c.sticky {
				s.touchStickyHit(ctx, in.groupID, in.sessionHash, res.Account, in.stickyFromPointer)
			} else {
				s.setStickySessionAccount(ctx, in.groupID, in.sessionHash, res.Account.ID, in.stickyAccountID)
			}
			return res, nil
		}
	}
	return s.marketAskWaitPlan(ctx, in, cands, *capRate, accounts, useMixed)
}

// MarketAskSellerActive reports whether a listed account is a live,
// persistently eligible seller when confirming MARKET_NO_SELLER_UNDER_CAP.
// Temporary automatic cooldowns (rate limits, upstream overload,
// temp-unschedulable, utilization/quota/RPM/concurrency/device-slot limits)
// stay true so buyers are not told to raise their cap during a transient
// pause; persistent stops or structural ineligibility (non-active status such
// as error/disabled, admin schedulable=false, owner pause/withdraw, missing
// self-onboard proxy, account expiry, disabled OAuth token refresh past its
// scheduling cutoff, concurrency <= 0, non-Anthropic platform, owner mismatch,
// or MarketAccountIneligibleReason) return false.
func MarketAskSellerActive(a *Account, listingOwnerUserID int64, now time.Time) bool {
	if a == nil || !a.IsActive() || !a.Schedulable || a.IsOwnerOrProxyBlocked() {
		return false
	}
	if a.AutoPauseOnExpired && a.ExpiresAt != nil && !now.Before(*a.ExpiresAt) {
		return false
	}
	if a.Concurrency <= 0 || !IsMarketSupportedPlatform(a.Platform) {
		return false
	}
	switch a.Platform {
	case PlatformAnthropic:
		if a.IsClaudeOAuthTokenSchedulingDisabled(now) {
			return false
		}
	case PlatformAntigravity:
		if !IsAntigravityAccountUsable(a.Platform, a.Credentials) {
			return false
		}
	case PlatformGrok:
		if !IsGrokAccountUsable(a.Platform, a.Credentials) {
			return false
		}
	}
	if a.OwnerUserID == nil || (listingOwnerUserID > 0 && *a.OwnerUserID != listingOwnerUserID) {
		return false
	}
	if MarketAccountIneligibleReason(a) != "" {
		return false
	}
	return true
}

// marketAskCandidates filters the listed buyer candidates of the tier. It
// also reports whether any live seller of the tier quotes an ask at or below
// the cap at all — eligible or not, excluded for this request or not (by its
// latest known ask), and an active seller whose quote is unknown (a snapshot
// without an ask, a registry listing the cached copy does not show yet)
// counts as one: only when no active seller can be at or below the cap is the
// result MARKET_NO_SELLER_UNDER_CAP.
func (s *GatewayService) marketAskCandidates(ctx context.Context, in marketAskSelectInput, accounts []Account, useMixed bool, capRate decimal.Decimal) ([]*marketAskCandidate, bool) {
	underCap := false
	now := time.Now()
	out := make([]*marketAskCandidate, 0, len(accounts))
	lockedID := noStickyRebindAccountID(ctx)
	for i := range accounts {
		acc := &accounts[i]
		if lockedID > 0 && acc.ID != lockedID {
			continue
		}
		snapshotAsk, listedHere := marketAskSellerQuote(acc, in.group.ID)
		var listingOwner int64
		if acc.MarketListing != nil {
			listingOwner = acc.MarketListing.OwnerUserID
		}
		sellerActive := MarketAskSellerActive(acc, listingOwner, now) &&
			!marketAskSeenInactive(ctx, acc.ID) &&
			!s.market.isInactiveListed(acc.ID)
		if !sellerActive {
			continue
		}
		if listedHere || s.marketAccountListed(acc) {
			// The ask this request read in the database wins over the copy.
			seen, seenOK := marketAskSeenAsk(ctx, acc.ID)
			switch {
			case seenOK:
				if !seen.GreaterThan(capRate) {
					underCap = true
				}
			case !listedHere || snapshotAsk == nil:
				underCap = true // quote unknown: never "no seller"
			case !snapshotAsk.GreaterThan(capRate):
				underCap = true
			}
		}
		if _, excluded := in.excluded[acc.ID]; excluded {
			continue
		}
		class, sel := s.classifyMarketCandidateInGroup(ctx, acc, in.groupID, true)
		if class != MarketClassBuyer || sel == nil || sel.Ask == nil || sel.Ask.GreaterThan(capRate) {
			// Buyer class only; a snapshot without an ask drops this one only.
			continue
		}
		if seen, ok := marketAskSeenAsk(ctx, acc.ID); ok && seen.GreaterThan(capRate) {
			continue
		}
		sticky := in.stickyAccountID > 0 && acc.ID == in.stickyAccountID
		if sticky && shouldClearStickySession(acc, in.requestedModel) {
			s.clearRejectedSticky(ctx, in.groupID, in.sessionHash, in.stickyFromPointer)
			sticky = false
		}
		if !s.marketAskEligible(ctx, in, acc, useMixed, sticky) {
			continue
		}
		out = append(out, &marketAskCandidate{account: acc, ask: *sel.Ask, sticky: sticky})
	}
	return out, underCap
}

// marketAskSellerQuote: the snapshot's ask of an account listed in this
// tier (listedHere=false for any other account).
func marketAskSellerQuote(acc *Account, groupID int64) (*decimal.Decimal, bool) {
	if acc == nil || acc.MarketListing == nil || acc.MarketListing.GroupID != groupID || !slices.Contains(acc.MarketGroupIDs, groupID) {
		return nil, false
	}
	return marketListingAsk(acc), true
}

// marketAskEligible is the eligibility of the generic layers.
func (s *GatewayService) marketAskEligible(ctx context.Context, in marketAskSelectInput, acc *Account, useMixed, sticky bool) bool {
	return s.isAccountSchedulableForSelection(ctx, acc) &&
		s.isAccountAllowedForPlatform(acc, in.platform, useMixed) &&
		(in.requestedModel == "" || s.isModelSupportedByAccountWithContext(ctx, acc, in.requestedModel)) &&
		s.isAccountSchedulableForModelSelection(ctx, acc, in.requestedModel) &&
		s.isAccountSchedulableForQuota(acc) &&
		s.isAccountSchedulableForWindowCost(ctx, acc, sticky) &&
		s.isAccountSchedulableForRPM(ctx, acc, sticky)
}

// rankMarketAskCandidates orders by ask, then (same ask only) priority,
// device affinity, load and a random draw.
func (s *GatewayService) rankMarketAskCandidates(ctx context.Context, cands []*marketAskCandidate) {
	plain := make([]*Account, 0, len(cands))
	for _, c := range cands {
		plain = append(plain, c.account)
	}
	if s.concurrencyService != nil {
		loads := make([]AccountWithConcurrency, 0, len(cands))
		for _, c := range cands {
			loads = append(loads, AccountWithConcurrency{ID: c.account.ID, MaxConcurrency: c.account.EffectiveLoadFactor()})
		}
		// A failed load read only loses the load tie-break: every candidate
		// is still tried.
		if loadMap, err := s.concurrencyService.GetAccountsLoadBatch(ctx, loads); err == nil && loadMap != nil {
			s.adjustMarketBuyerLoads(ctx, plain, loadMap)
			for _, c := range cands {
				if info := loadMap[c.account.ID]; info != nil {
					c.loadRate, c.waiting, c.loadKnown = info.LoadRate, info.WaitingCount, true
				}
			}
		}
	}
	membership := s.carpoolMembership(ctx, plain)
	for _, c := range cands {
		c.affinity = membership[c.account.ID]
	}
	mathrand.Shuffle(len(cands), func(i, j int) { cands[i], cands[j] = cands[j], cands[i] })
	sort.SliceStable(cands, func(i, j int) bool { return marketAskLess(cands[i], cands[j]) })
}

// marketAskLess is the one comparator of an ask tier.
func marketAskLess(a, b *marketAskCandidate) bool {
	if c := a.ask.Cmp(b.ask); c != 0 {
		return c < 0
	}
	if a.account.Priority != b.account.Priority {
		return a.account.Priority < b.account.Priority
	}
	if a.affinity != b.affinity {
		return a.affinity
	}
	return a.loadRate < b.loadRate
}

func marketAskFind(cands []*marketAskCandidate, accountID int64) *marketAskCandidate {
	if accountID <= 0 {
		return nil
	}
	for _, c := range cands {
		if c.account.ID == accountID {
			return c
		}
	}
	return nil
}

// marketAskBaselineHolds: the session's baseline belongs to this buyer key,
// the current ownership generation and the bound account, and the account's
// current ask is not above it. Missing, expired, of another generation or
// unreadable = price like a new session.
func (s *GatewayService) marketAskBaselineHolds(ctx context.Context, in marketAskSelectInput, c *marketAskCandidate) bool {
	token := stickyOwnershipCurrentFromContext(ctx)
	dispatch := marketDispatchFromContext(ctx)
	if !c.sticky || token == "" || in.sessionHash == "" || dispatch == nil {
		return false
	}
	cache, ok := s.cache.(MarketAskBaselineCache)
	if !ok {
		return false
	}
	b, err := cache.GetMarketAskBaseline(ctx, derefGroupID(in.groupID), in.sessionHash, dispatch.APIKey.ID)
	if err != nil || b == nil || b.AccountID != c.account.ID || b.OwnershipToken != token {
		return false
	}
	return !c.ask.GreaterThan(b.Ask)
}

// tryMarketAskSlot takes an immediate buyer lease on the fresh copy (still
// a buyer of the same listing version, ask ≤ cap, schedulable, the
// new-session 5h gate unless bound).
func (s *GatewayService) tryMarketAskSlot(ctx context.Context, in marketAskSelectInput, c *marketAskCandidate, capRate decimal.Decimal) *AccountSelectionResult {
	fresh := s.resolveFreshAccountForSessionAdmission(ctx, c.account, c.sticky)
	if fresh == nil || !marketAskFreshUnderCap(fresh, capRate) {
		return nil
	}
	res, err := s.tryAcquireAccountSlot(ctx, fresh)
	if err != nil || res == nil || !res.Acquired {
		return nil
	}
	if !s.checkAndRegisterSession(ctx, fresh, in.sessionKey(fresh)) {
		if res.ReleaseFunc != nil {
			res.ReleaseFunc()
		}
		return nil
	}
	return &AccountSelectionResult{Account: fresh, Acquired: true, ReleaseFunc: res.ReleaseFunc}
}

func marketAskFreshUnderCap(fresh *Account, capRate decimal.Decimal) bool {
	ask := marketListingAsk(fresh)
	return ask != nil && !ask.GreaterThan(capRate)
}

// marketAskWaitPlan: no candidate had a free slot. Among the candidates (all
// at or below the cap), the cheapest queue with room, then the shortest.
func (s *GatewayService) marketAskWaitPlan(ctx context.Context, in marketAskSelectInput, cands []*marketAskCandidate, capRate decimal.Decimal, accounts []Account, useMixed bool) (*AccountSelectionResult, error) {
	maxWaiting, timeout := in.cfg.FallbackMaxWaiting, in.cfg.FallbackWaitTimeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	queueFull := false
	plans := make([]*marketAskCandidate, 0, len(cands))
	for _, c := range cands {
		if marketAskWaitRaced(ctx, c.account.ID) {
			queueFull = true
			continue
		}
		if !c.loadKnown && s.concurrencyService != nil {
			if n, err := s.concurrencyService.GetAccountWaitingCount(ctx, c.account.ID); err == nil {
				c.waiting = n
			}
		}
		if maxWaiting > 0 && c.waiting >= maxWaiting {
			queueFull = true
			continue
		}
		plans = append(plans, c)
	}
	sort.SliceStable(plans, func(i, j int) bool {
		if c := plans[i].ask.Cmp(plans[j].ask); c != 0 {
			return c < 0
		}
		return plans[i].waiting < plans[j].waiting
	})
	for _, c := range plans {
		fresh := s.resolveFreshAccountForSessionAdmission(ctx, c.account, c.sticky)
		if fresh == nil || !marketAskFreshUnderCap(fresh, capRate) {
			continue
		}
		if !s.checkAndRegisterSession(ctx, fresh, in.sessionKey(fresh)) {
			continue
		}
		s.setStickySessionAccount(ctx, in.groupID, in.sessionHash, fresh.ID, in.stickyAccountID)
		return &AccountSelectionResult{
			Account: fresh,
			WaitPlan: &AccountWaitPlan{
				AccountID:      fresh.ID,
				MaxConcurrency: fresh.Concurrency,
				Timeout:        timeout,
				MaxWaiting:     maxWaiting,
			},
		}, nil
	}
	if queueFull && len(plans) == 0 {
		// Every candidate's queue is full (or raced): the existing 429.
		return nil, ErrMarketAskQueueFull
	}
	return nil, s.marketAskSelectionFailure(ctx, in, accounts, useMixed)
}

// marketAskSelectionFailure: sellers at or below the cap exist but none can
// be used now (rate limits, quota, window cost, a changed snapshot, ...):
// the generic "no available accounts" with the selection statistics.
func (s *GatewayService) marketAskSelectionFailure(ctx context.Context, in marketAskSelectInput, accounts []Account, useMixed bool) error {
	stats := s.logDetailedSelectionFailure(ctx, in.groupID, in.sessionHash, in.requestedModel, in.platform, accounts, in.excluded, useMixed)
	if in.requestedModel != "" {
		return newSelectionFailureError(in.requestedModel, stats)
	}
	return ErrNoAvailableAccounts
}

// MarketAskRevalidateAfterWait re-checks an ask-tier buyer selection once
// its wait plan obtained a lease (dequeue, initial-serial re-acquire): the
// fresh copy is still a buyer of the tier with the same listing version and
// ask, and that ask is at or below the latest cap (the key row read by id).
// nil = continue; an UpstreamFailoverError (MarketInvalidated) = release the
// lease and reselect without the account; a MarketAskTerminalError = end
// the request. A failed key read keeps the known cap (the final admission
// decides in its own snapshot).
func (s *GatewayService) MarketAskRevalidateAfterWait(ctx context.Context, selection *AccountSelectionResult) error {
	if selection == nil || selection.Account == nil || selection.Market == nil || !selection.Market.IsBuyer() ||
		selection.Market.PricingMode != MarketPricingAsk {
		return nil
	}
	sel := selection.Market
	dispatch := marketDispatchFromContext(ctx)
	if dispatch == nil {
		return marketInvalidatedFailoverError(ErrMarketListingInvalidated)
	}
	if s.market != nil && s.market.store != nil {
		readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), marketAdmissionConfirmWindow)
		key, err := s.market.store.GetMarketAskKey(readCtx, dispatch.APIKey.ID)
		cancel()
		if err == nil && key != nil {
			if reason := evaluateMarketAskTerminal(&MarketAdmissionRequest{AuthUserID: authUserIDFromContext(ctx), GroupID: sel.GroupID,
				APIKeyID: dispatch.APIKey.ID}, &MarketAuthoritativeFacts{FreePricingEnabled: true, Key: key}); reason != "" {
				return &MarketAskTerminalError{Reason: reason}
			}
			marketAskObserveCap(ctx, key.Cap)
		}
	}
	capRate := marketAskCap(ctx)
	fresh := selection.Account
	if s.schedulerSnapshot != nil || s.accountRepo != nil {
		current, err := s.getSchedulableAccount(ctx, selection.Account.ID)
		if err != nil || current == nil {
			return marketInvalidatedFailoverError(ErrMarketListingInvalidated)
		}
		fresh = current
	}
	// Trust / carpool allowlists / admin deny list as stored now (they may
	// have been tightened while the request waited).
	if !accountAllowsUser(ctx, fresh) {
		logMarketAdmission(ctx, sel, "dequeue_not_allowed", nil)
		return marketInvalidatedFailoverError(ErrMarketListingInvalidated)
	}
	groupID := sel.GroupID
	// The fresh cache copy's ask (also of a live seller temporarily unable
	// to serve now: rate limited, overloaded, temp-unschedulable) keeps a
	// later "no seller" from being confirmed when it is at or below the cap;
	// persistently stopped accounts (error/disabled, schedulable=false,
	// owner paused/withdrawn, expired) do not count, and being a cache copy,
	// it never overrides the database or the registry.
	var freshListingOwner int64
	if fresh.MarketListing != nil {
		freshListingOwner = fresh.MarketListing.OwnerUserID
	}
	if MarketAskSellerActive(fresh, freshListingOwner, time.Now()) && !marketAskSeenInactive(ctx, fresh.ID) {
		if ask, listedHere := marketAskSellerQuote(fresh, groupID); listedHere && ask != nil {
			marketAskObserveCachedAsk(ctx, fresh.ID, ask)
		}
	}
	class, freshSel := s.classifyMarketCandidateInGroup(ctx, fresh, &groupID, false)
	if class != MarketClassBuyer || freshSel == nil || freshSel.ListingVersion != sel.ListingVersion ||
		!equalMarketRate(freshSel.Ask, sel.Ask) || capRate == nil || sel.Ask == nil || sel.Ask.GreaterThan(*capRate) {
		logMarketAdmission(ctx, sel, "dequeue_"+marketRefusalQuoteInvalid, nil)
		return marketInvalidatedFailoverError(ErrMarketListingInvalidated)
	}
	return nil
}

// marketAskGroupFor returns the free pricing tier the selection schedules
// on, nil for every other group. With a forced platform the restriction
// check resolves no group; the tier is then taken from the request's group
// context (set by the key authentication) and is never treated as a plain
// group. Without that context the generic path cannot sell either (a listed
// account is excluded when its group is unknown).
func (s *GatewayService) marketAskGroupFor(ctx context.Context, group *Group, groupID *int64) *Group {
	if group != nil {
		if group.IsMarketAsk() {
			return group
		}
		return nil
	}
	if g := s.groupForMarket(ctx, groupID); g.IsMarketAsk() {
		return g
	}
	// No group context (a forced platform without it): the billed key's own
	// group, only when its id, the key's group_id and the scheduled group
	// are the same group.
	if d := marketDispatchFromContext(ctx); d != nil && groupID != nil && d.APIKey.GroupID != nil && d.APIKey.Group != nil &&
		d.APIKey.Group.ID == *groupID && *d.APIKey.GroupID == *groupID && d.APIKey.Group.IsMarketAsk() {
		return d.APIKey.Group
	}
	return nil
}
