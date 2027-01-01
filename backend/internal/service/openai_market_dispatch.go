package service

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.uber.org/zap"
)

// OpenAI/Codex sharing market integration: candidate classification, ask-tier
// selection, buyer dual-slot acquisition, authoritative HTTP & WS per-turn
// admission, and hosted owner exclusivity.

// SetMarketRuntime wires the process-wide sharing market runtime.
func (s *OpenAIGatewayService) SetMarketRuntime(rt *MarketRuntime) {
	if s != nil {
		s.market = rt
	}
}

// MarketRuntime returns the wired MarketRuntime (nil when disabled).
func (s *OpenAIGatewayService) MarketRuntime() *MarketRuntime {
	if s == nil {
		return nil
	}
	return s.market
}

// SetGroupRepo wires the group repository used for market group lookups and
// worker-side priced group reload.
func (s *OpenAIGatewayService) SetGroupRepo(repo GroupRepository) {
	if s != nil {
		s.groupRepo = repo
	}
}

// HostedAccountSharedBlocked reports whether every live account of the owner's
// exclusive hosted group is authoritatively confirmed as currently shared.
func (s *OpenAIGatewayService) HostedAccountSharedBlocked(ctx context.Context, apiKey *APIKey, evidence bool) bool {
	if s == nil {
		return false
	}
	return s.market.HostedAccountSharedBlocked(ctx, apiKey, evidence)
}

func (s *OpenAIGatewayService) isRunModeSimple() bool {
	return s != nil && s.cfg != nil && s.cfg.RunMode == config.RunModeSimple
}

func (s *OpenAIGatewayService) openAIMarketGroupFor(ctx context.Context, groupID *int64) *Group {
	if d := marketDispatchFromContext(ctx); d != nil && d.APIKey != nil && d.APIKey.Group != nil {
		if groupID == nil || d.APIKey.Group.ID == *groupID {
			return d.APIKey.Group
		}
	}
	if groupID != nil && *groupID > 0 && s != nil && s.groupRepo != nil {
		g, err := s.groupRepo.GetByIDLite(ctx, *groupID)
		if err == nil && g != nil {
			return g
		}
	}
	return nil
}

func (s *OpenAIGatewayService) openAIMarketUserRate(ctx context.Context, userID, groupID int64, groupDefault float64) float64 {
	if s != nil && s.userGroupRateResolver != nil {
		return s.userGroupRateResolver.Resolve(ctx, userID, groupID, groupDefault)
	}
	return groupDefault
}

func (s *OpenAIGatewayService) openAIMarketPrice(ctx context.Context, d *MarketDispatch, group *Group, model string) (*MarketPriceSnapshot, bool) {
	return CachedMultiPlatformMarketPrice(ctx, d, group, model, StandardMarketModelPricingFunc(s.billingService), s.openAIMarketUserRate)
}

func (s *OpenAIGatewayService) openAIMarketPriceFresh(ctx context.Context, d *MarketDispatch, group *Group, model string) (*MarketPriceSnapshot, bool) {
	return ComputeMultiPlatformMarketPrice(ctx, d, group, model, StandardMarketModelPricingFunc(s.billingService), s.openAIMarketUserRate)
}

func (s *OpenAIGatewayService) classifyOpenAIMarketCandidate(ctx context.Context, account *Account, group *Group, model string, sellable bool) (string, *MarketSelection) {
	if s == nil {
		return MarketClassNone, nil
	}
	if s.market == nil && (group == nil || !group.MarketTier) {
		return MarketClassNone, nil
	}
	dispatch := marketDispatchFromContext(ctx)
	priceCheck := func() bool {
		_, ok := s.openAIMarketPrice(ctx, dispatch, group, model)
		return ok
	}
	return s.market.ClassifyMultiPlatformCandidate(ctx, s.isRunModeSimple(), account, group, sellable, priceCheck)
}

// filterOpenAIControlAccounts filters candidates for non-billed OpenAI control
// endpoints (such as /v1/models and /backend-api/codex/models):
//   - On a market tier: allows active listed buyer accounts and unowned admin
//     platform accounts (no market_admissions row).
//   - On a non-market / hosted owner group: excludes listed accounts.
func (s *OpenAIGatewayService) filterOpenAIControlAccounts(ctx context.Context, accounts []Account, groupID *int64) []Account {
	if s == nil || s.market == nil || len(accounts) == 0 {
		return accounts
	}
	group := s.openAIMarketGroupFor(ctx, groupID)
	if group == nil {
		// Without group metadata, never expose a listed account on a control path.
		out := make([]Account, 0, len(accounts))
		for i := range accounts {
			if !s.market.marketAccountListed(&accounts[i]) {
				out = append(out, accounts[i])
			}
		}
		return out
	}
	out := make([]Account, 0, len(accounts))
	for i := range accounts {
		if s.market.IsMultiPlatformControlCandidate(&accounts[i], group) {
			out = append(out, accounts[i])
		}
	}
	return out
}

func (s *OpenAIGatewayService) tryAcquireOpenAIAccountSlot(ctx context.Context, account *Account, marketSel *MarketSelection) (*AcquireResult, error) {
	if account == nil {
		return &AcquireResult{}, nil
	}
	if marketSel.IsBuyer() {
		if s.concurrencyService == nil {
			return &AcquireResult{Acquired: true, ReleaseFunc: func() {}}, nil
		}
		res, err := s.concurrencyService.AcquireAccountBuyerSlot(ctx, account.ID, marketSel.Concurrency, marketSel.BuyerMaxConcurrency)
		if err == nil && res != nil && res.Acquired {
			marketSel.LeaseID = res.LeaseID
		}
		return res, err
	}
	return s.tryAcquireAccountSlot(ctx, account.ID, account.Concurrency)
}

// OpenAIMarketStickySessionKey returns the Redis session key namespace used by
// OpenAI sticky bindings ("openai:" + sessionHash) so sticky ownership and
// market ask baselines share the exact same key partition as BindStickySession.
func (s *OpenAIGatewayService) OpenAIMarketStickySessionKey(sessionHash string) string {
	return s.openAISessionCacheKey(sessionHash)
}

// EnsureOpenAIMarketStickyOwnership ensures the sticky ownership generation
// token in Redis matches accountID for (groupID, openAISessionCacheKey(sessionHash))
// and confirms the sticky binding with TTL so WriteMultiPlatformAskBaseline
// can record the settled ask baseline safely.
func (s *OpenAIGatewayService) EnsureOpenAIMarketStickyOwnership(
	ctx context.Context,
	groupID *int64,
	sessionHash string,
	accountID int64,
	preferredToken string,
) string {
	cacheKey := s.openAISessionCacheKey(sessionHash)
	if s == nil || s.cache == nil || groupID == nil || *groupID <= 0 || cacheKey == "" || accountID <= 0 {
		return ""
	}
	prefix := strconv.FormatInt(accountID, 10) + ":"
	ttl := s.openAIWSSessionStickyTTL()
	ownerCache, ok := s.cache.(stickyOwnershipCache)
	if !ok {
		if preferredToken != "" && strings.HasPrefix(preferredToken, prefix) {
			return preferredToken
		}
		return fmt.Sprintf("%d:%s", accountID, uuid.NewString())
	}
	gid := *groupID
	cur, err := ownerCache.GetStickyOwnership(ctx, gid, cacheKey)
	if err != nil {
		return ""
	}
	if preferredToken != "" && strings.HasPrefix(preferredToken, prefix) && cur == preferredToken {
		if confirmed, cErr := ownerCache.ConfirmStickyOwnership(ctx, gid, cacheKey, preferredToken, accountID, ttl); cErr == nil && confirmed {
			return preferredToken
		}
	}
	if cur != "" && strings.HasPrefix(cur, prefix) {
		if confirmed, cErr := ownerCache.ConfirmStickyOwnership(ctx, gid, cacheKey, cur, accountID, ttl); cErr == nil && confirmed {
			return cur
		}
	}
	tok := fmt.Sprintf("%d:%s", accountID, uuid.NewString())
	claimed, cErr := ownerCache.ClaimStickyOwnership(ctx, gid, cacheKey, cur, tok, accountID, ttl)
	if cErr == nil && claimed {
		if confirmed, confErr := ownerCache.ConfirmStickyOwnership(ctx, gid, cacheKey, tok, accountID, ttl); confErr == nil && confirmed {
			return tok
		}
	}
	if cur2, rErr := ownerCache.GetStickyOwnership(ctx, gid, cacheKey); rErr == nil && cur2 != "" && strings.HasPrefix(cur2, prefix) {
		if confirmed, confErr := ownerCache.ConfirmStickyOwnership(ctx, gid, cacheKey, cur2, accountID, ttl); confErr == nil && confirmed {
			return cur2
		}
	}
	return ""
}

func (s *OpenAIGatewayService) selectOpenAIMarketAskAccount(
	ctx context.Context,
	sched *defaultOpenAIAccountScheduler,
	req OpenAIAccountScheduleRequest,
	group *Group,
) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
	decision := OpenAIAccountScheduleDecision{Layer: openAIAccountScheduleLayerLoadBalance}
	if s.isRunModeSimple() {
		return nil, decision, ErrNoAvailableAccounts
	}
	dispatch := marketDispatchFromContext(ctx)
	priceCheck := func() bool {
		_, ok := s.openAIMarketPrice(ctx, dispatch, group, req.RequestedModel)
		return ok
	}
	modelRateZero := func() bool {
		return MultiPlatformAskModelRateZero(dispatch, group, req.RequestedModel)
	}
	capRate, err := s.market.CheckMultiPlatformAskGates(ctx, group, req.RequestedModel, priceCheck, modelRateZero)
	if err != nil {
		return nil, decision, err
	}

	accounts, err := s.listSchedulableAccounts(ctx, req.GroupID)
	if err != nil {
		return nil, decision, err
	}
	now := time.Now()
	underCap := false
	askCands := make([]*MultiPlatformAskCandidate, 0, len(accounts))
	plainPtrs := make([]*Account, 0, len(accounts))

	for i := range accounts {
		acc := &accounts[i]
		snapshotAsk, listedHere := marketAskSellerQuote(acc, group.ID)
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
		if listedHere || s.market.marketAccountListed(acc) {
			seen, seenOK := marketAskSeenAsk(ctx, acc.ID)
			switch {
			case seenOK:
				if !seen.GreaterThan(*capRate) {
					underCap = true
				}
			case !listedHere || snapshotAsk == nil:
				underCap = true
			case !snapshotAsk.GreaterThan(*capRate):
				underCap = true
			}
		}
		if req.ExcludedIDs != nil {
			if _, excluded := req.ExcludedIDs[acc.ID]; excluded {
				continue
			}
		}
		if !acc.IsSchedulable() || !acc.IsOpenAI() {
			continue
		}
		if !sched.isAccountRequestCompatible(acc, req) {
			continue
		}
		class, sel := s.classifyOpenAIMarketCandidate(ctx, acc, group, req.RequestedModel, true)
		if class != MarketClassBuyer || sel == nil || sel.Ask == nil || sel.Ask.GreaterThan(*capRate) {
			continue
		}
		if seen, ok := marketAskSeenAsk(ctx, acc.ID); ok && seen.GreaterThan(*capRate) {
			continue
		}
		askCands = append(askCands, &MultiPlatformAskCandidate{
			Account:      acc,
			Selection:    sel,
			Ask:          *sel.Ask,
			AffinityTier: acc.ClientOSAffinityTier(req.ClientOSFamily),
		})
		plainPtrs = append(plainPtrs, acc)
	}

	decision.CandidateCount = len(askCands)
	if len(askCands) == 0 {
		if s.market.ConfirmMultiPlatformNoSellerUnderCap(ctx, group, *capRate, underCap) {
			return nil, decision, ErrMarketNoSellerUnderCap
		}
		return nil, decision, ErrNoAvailableAccounts
	}

	if s.concurrencyService != nil {
		loadReq := make([]AccountWithConcurrency, len(askCands))
		for i, c := range askCands {
			loadReq[i] = AccountWithConcurrency{ID: c.Account.ID, MaxConcurrency: c.Account.EffectiveLoadFactor()}
		}
		if loadMap, lErr := s.concurrencyService.GetAccountsLoadBatch(ctx, loadReq); lErr == nil && loadMap != nil {
			s.market.AdjustMultiPlatformBuyerLoads(ctx, s.concurrencyService, group, plainPtrs, loadMap)
			for _, c := range askCands {
				if info := loadMap[c.Account.ID]; info != nil {
					c.LoadRate, c.Waiting, c.LoadKnown = info.LoadRate, info.WaitingCount, true
				}
			}
		}
	}
	RankMultiPlatformAskCandidates(askCands)

	// Sticky preference: if the sticky account (previous_response_id or session_hash)
	// is still an eligible buyer candidate at or below the cheapest ask (or within its
	// settled ask baseline), try it first; if its ask rose above cap or it was unlisted,
	// drop the stale sticky and pick from the ranked candidates.
	var stickyID int64
	if strings.TrimSpace(req.PreviousResponseID) != "" {
		if store := s.getOpenAIWSStateStore(); store != nil {
			if req.UseUserScope {
				stickyID, _ = store.GetResponseAccountForUser(ctx, req.UserID, strings.TrimSpace(req.PreviousResponseID))
			} else {
				stickyID, _ = store.GetResponseAccount(ctx, derefGroupID(req.GroupID), strings.TrimSpace(req.PreviousResponseID))
			}
		}
	}
	if stickyID <= 0 {
		stickyID = req.StickyAccountID
	}
	var sessionStatuses map[int64]SessionAccountStatus
	if strings.TrimSpace(req.SessionHash) != "" {
		sessionStatuses = s.getOpenAISessionStatusBatch(ctx, plainPtrs, req.SessionHash)
	}

	if stickyID > 0 {
		var stickyCand *MultiPlatformAskCandidate
		for _, c := range askCands {
			if c.Account.ID == stickyID {
				stickyCand = c
				break
			}
		}
		if stickyCand == nil {
			if strings.TrimSpace(req.SessionHash) != "" {
				_ = s.deleteStickySessionAccountID(ctx, req.GroupID, req.SessionHash)
			}
		} else {
			promote := !stickyCand.Ask.GreaterThan(askCands[0].Ask)
			stickyOwnership := ""
			cacheKey := s.openAISessionCacheKey(req.SessionHash)
			stickyPrefix := strconv.FormatInt(stickyCand.Account.ID, 10) + ":"
			ownerCache, hasOwnerCache := s.cache.(stickyOwnershipCache)
			if cacheKey != "" && hasOwnerCache {
				if tok, err := ownerCache.GetStickyOwnership(ctx, group.ID, cacheKey); err == nil && tok != "" && strings.HasPrefix(tok, stickyPrefix) {
					stickyOwnership = tok
				}
			}
			if !promote && dispatch != nil && cacheKey != "" {
				// When the cache tracks sticky ownership, require a verified
				// nonempty ownership token belonging to stickyCand before
				// promoting a pricier seller over a cheaper one.
				if !hasOwnerCache || stickyOwnership != "" {
					if bCache, ok := s.cache.(MarketAskBaselineCache); ok {
						if b, err := bCache.GetMarketAskBaseline(ctx, group.ID, cacheKey, dispatch.APIKey.ID); err == nil && b != nil && b.AccountID == stickyCand.Account.ID {
							if (!hasOwnerCache && b.OwnershipToken != "" && strings.HasPrefix(b.OwnershipToken, stickyPrefix)) ||
								(hasOwnerCache && b.OwnershipToken == stickyOwnership) {
								if !stickyCand.Ask.GreaterThan(b.Ask) {
									promote = true
									if stickyOwnership == "" {
										stickyOwnership = b.OwnershipToken
									}
								}
							}
						}
					}
				}
			}
			if promote {
				fresh := s.resolveFreshSchedulableOpenAIAccount(ctx, stickyCand.Account, req.RequestedModel)
				if fresh != nil && sched.isAccountRequestCompatible(fresh, req) && marketAskFreshUnderCap(fresh, *capRate) {
					if class, freshSel := s.classifyOpenAIMarketCandidate(ctx, fresh, group, req.RequestedModel, false); class == MarketClassBuyer && freshSel != nil && freshSel.Ask != nil && !freshSel.Ask.GreaterThan(*capRate) {
						res, acquireErr := s.tryAcquireOpenAIAccountSlot(ctx, fresh, freshSel)
						if acquireErr == nil && res != nil && res.Acquired {
							if strings.TrimSpace(req.SessionHash) != "" {
								_ = sched.bindStickySession(ctx, req, fresh.ID)
								stickyOwnership = s.EnsureOpenAIMarketStickyOwnership(ctx, req.GroupID, req.SessionHash, fresh.ID, stickyOwnership)
								s.TouchOpenAISession(ctx, fresh, req.SessionHash)
							}
							decision.Layer = openAIAccountScheduleLayerSessionSticky
							decision.StickySessionHit = true
							decision.SelectedAccountID = fresh.ID
							decision.SelectedAccountType = fresh.Type
							return &AccountSelectionResult{
								Account:         fresh,
								Acquired:        true,
								ReleaseFunc:     res.ReleaseFunc,
								Market:          freshSel,
								StickyOwnership: stickyOwnership,
							}, decision, nil
						}
					}
				}
			}
		}
	}

	var sessionLimited []*Account
	hasQuotaGuarded := false
	raceRejected := make(map[int64]struct{})

	for _, c := range askCands {
		fresh := s.resolveFreshSchedulableOpenAIAccount(ctx, c.Account, req.RequestedModel)
		if fresh == nil || !sched.isAccountRequestCompatible(fresh, req) || !marketAskFreshUnderCap(fresh, *capRate) {
			continue
		}
		if s.shouldRejectNewSessionForHighFiveHourUsage(fresh, now) {
			hasQuotaGuarded = true
			continue
		}
		if isOpenAISessionFullForSession(fresh, req.SessionHash, sessionStatuses) {
			sessionLimited = append(sessionLimited, fresh)
			continue
		}
		class, freshSel := s.classifyOpenAIMarketCandidate(ctx, fresh, group, req.RequestedModel, false)
		if class != MarketClassBuyer || freshSel == nil || freshSel.Ask == nil || freshSel.Ask.GreaterThan(*capRate) {
			continue
		}
		res, acquireErr := s.tryAcquireOpenAIAccountSlot(ctx, fresh, freshSel)
		if acquireErr != nil {
			return nil, decision, acquireErr
		}
		if res != nil && res.Acquired {
			if !s.CheckAndRegisterOpenAISession(ctx, fresh, req.SessionHash) {
				if res.ReleaseFunc != nil {
					res.ReleaseFunc()
				}
				raceRejected[fresh.ID] = struct{}{}
				sessionLimited = append(sessionLimited, fresh)
				continue
			}
			stickyOwnership := ""
			if strings.TrimSpace(req.SessionHash) != "" {
				_ = sched.bindStickySession(ctx, req, fresh.ID)
				stickyOwnership = s.EnsureOpenAIMarketStickyOwnership(ctx, req.GroupID, req.SessionHash, fresh.ID, "")
			}
			_, statusKnown := sessionStatuses[fresh.ID]
			newlyRegistered := statusKnown && !sessionStatuses[fresh.ID].HasSession && isOpenAISessionLimitActive(fresh, req.SessionHash)
			decision.SelectedAccountID = fresh.ID
			decision.SelectedAccountType = fresh.Type
			return &AccountSelectionResult{
				Account:                     fresh,
				Acquired:                    true,
				ReleaseFunc:                 res.ReleaseFunc,
				SessionLimitSessionHash:     strings.TrimSpace(req.SessionHash),
				SessionLimitNewlyRegistered: newlyRegistered,
				Market:                      freshSel,
				StickyOwnership:             stickyOwnership,
			}, decision, nil
		}
	}

	// No immediate slot: build a WaitPlan on the cheapest queue with room.
	cfg := s.schedulingConfig()
	maxWaiting, timeout := cfg.FallbackMaxWaiting, cfg.FallbackWaitTimeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	queueFull := false
	for _, c := range askCands {
		if marketAskWaitRaced(ctx, c.Account.ID) {
			queueFull = true
			continue
		}
		if _, raced := raceRejected[c.Account.ID]; raced {
			continue
		}
		if !c.LoadKnown && s.concurrencyService != nil {
			if n, err := s.concurrencyService.GetAccountWaitingCount(ctx, c.Account.ID); err == nil {
				c.Waiting = n
			}
		}
		if maxWaiting > 0 && c.Waiting >= maxWaiting {
			queueFull = true
			continue
		}
		fresh := s.resolveFreshSchedulableOpenAIAccount(ctx, c.Account, req.RequestedModel)
		if fresh == nil || !sched.isAccountRequestCompatible(fresh, req) || !marketAskFreshUnderCap(fresh, *capRate) {
			continue
		}
		if s.shouldRejectNewSessionForHighFiveHourUsage(fresh, now) {
			hasQuotaGuarded = true
			continue
		}
		if isOpenAISessionFullForSession(fresh, req.SessionHash, sessionStatuses) {
			sessionLimited = append(sessionLimited, fresh)
			continue
		}
		class, freshSel := s.classifyOpenAIMarketCandidate(ctx, fresh, group, req.RequestedModel, false)
		if class != MarketClassBuyer || freshSel == nil || freshSel.Ask == nil || freshSel.Ask.GreaterThan(*capRate) {
			continue
		}
		decision.SelectedAccountID = fresh.ID
		decision.SelectedAccountType = fresh.Type
		return &AccountSelectionResult{
			Account:                   fresh,
			SessionLimitCheckRequired: isOpenAISessionLimitActive(fresh, req.SessionHash),
			SessionLimitSessionHash:   strings.TrimSpace(req.SessionHash),
			Market:                    freshSel,
			WaitPlan: &AccountWaitPlan{
				AccountID:      fresh.ID,
				MaxConcurrency: freshSel.Concurrency,
				Timeout:        timeout,
				MaxWaiting:     maxWaiting,
				Market:         freshSel,
			},
		}, decision, nil
	}
	if queueFull {
		return nil, decision, ErrMarketAskQueueFull
	}
	if len(sessionLimited) > 0 {
		return nil, decision, &OpenAISessionLimitError{
			RetryAfter:      s.GetOpenAISessionLimitRetryAfter(ctx, sessionLimited),
			MixedQuotaGuard: hasQuotaGuarded,
		}
	}
	return nil, decision, ErrNoAvailableAccounts
}

// MarketAskRevalidateAfterWait re-checks an OpenAI ask-tier buyer selection
// once its wait plan obtained a lease.
func (s *OpenAIGatewayService) MarketAskRevalidateAfterWait(ctx context.Context, selection *AccountSelectionResult) error {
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
			authUser := authUserIDFromContext(ctx)
			if authUser <= 0 && dispatch.APIKey != nil {
				authUser = dispatch.APIKey.UserID
			}
			if reason := evaluateMarketAskTerminal(&MarketAdmissionRequest{AuthUserID: authUser, GroupID: sel.GroupID,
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
	if !accountAllowsUser(ctx, fresh) {
		logMarketAdmission(ctx, sel, "dequeue_not_allowed", nil)
		return marketInvalidatedFailoverError(ErrMarketListingInvalidated)
	}
	groupID := sel.GroupID
	var freshListingOwner int64
	if fresh.MarketListing != nil {
		freshListingOwner = fresh.MarketListing.OwnerUserID
	}
	if MarketAskSellerActive(fresh, freshListingOwner, time.Now()) && !marketAskSeenInactive(ctx, fresh.ID) {
		if ask, listedHere := marketAskSellerQuote(fresh, groupID); listedHere && ask != nil {
			marketAskObserveCachedAsk(ctx, fresh.ID, ask)
		}
	}
	group := s.openAIMarketGroupFor(ctx, &groupID)
	class, freshSel := s.classifyOpenAIMarketCandidate(ctx, fresh, group, "", false)
	if class != MarketClassBuyer || freshSel == nil || freshSel.ListingVersion != sel.ListingVersion ||
		!equalMarketRate(freshSel.Ask, sel.Ask) || capRate == nil || sel.Ask == nil || sel.Ask.GreaterThan(*capRate) {
		logMarketAdmission(ctx, sel, "dequeue_"+marketRefusalQuoteInvalid, nil)
		return marketInvalidatedFailoverError(ErrMarketListingInvalidated)
	}
	return nil
}

// admitOpenAIForwardMarket runs the authoritative pre-send market admission
// (buyer / owner / platform) or hosted owner exclusivity check before OpenAI
// HTTP Forward sends upstream.
func (s *OpenAIGatewayService) admitOpenAIForwardMarket(ctx context.Context, c *gin.Context, account *Account, mappedModel string) error {
	if s == nil || account == nil {
		return nil
	}
	attempt := marketAttemptFromContext(ctx)
	dispatch := marketDispatchFromContext(ctx)
	var group *Group
	if attempt != nil && attempt.Selection != nil {
		gid := attempt.Selection.GroupID
		group = s.openAIMarketGroupFor(ctx, &gid)
	} else if dispatch != nil && dispatch.APIKey != nil {
		group = dispatch.APIKey.Group
	}
	if attempt == nil || attempt.Selection == nil {
		if s.market == nil {
			return nil
		}
		if group != nil && group.UsesHostedUsage() && group.IsExclusive && !group.MarketTier && account.OwnerUserID != nil {
			if err := s.market.VerifyHostedOwnerNotListed(ctx, account, group, s.isRunModeSimple()); err != nil {
				return marketAdmissionError(ctx, err)
			}
			return nil
		}
		if s.market.marketAccountListed(account) {
			return marketAdmissionError(ctx, ErrMarketListingInvalidated)
		}
		return nil
	}
	requestRef, _ := ctx.Value(ctxkey.ClientRequestID).(string)
	if strings.TrimSpace(requestRef) == "" && c != nil && c.Request != nil {
		requestRef, _ = c.Request.Context().Value(ctxkey.ClientRequestID).(string)
	}
	requestRef = MarketBillingRequestRefFromID(requestRef)
	priceModel := strings.TrimSpace(mappedModel)
	priceEval := func() (*MarketPriceSnapshot, bool) {
		return s.openAIMarketPriceFresh(ctx, dispatch, group, priceModel)
	}
	modelRateZero := func() bool {
		return MultiPlatformAskModelRateZero(dispatch, group, priceModel)
	}
	if err := s.market.AdmitMultiPlatformAttempt(
		ctx, account, attempt, group, priceModel, requestRef,
		s.isRunModeSimple(), s.concurrencyService, priceEval, modelRateZero,
	); err != nil {
		return marketAdmissionError(ctx, err)
	}
	return nil
}

// AdmitOpenAIWSTurnMarket runs the authoritative pre-send market admission for
// a single WebSocket turn (Turn 1, Turn N > 1, or failover replay turn).
// Each billable buyer turn receives its own unique turnRequestRef and inserts
// its own immutable market_admissions row so every WS turn settles atomically.
func (s *OpenAIGatewayService) AdmitOpenAIWSTurnMarket(
	ctx context.Context,
	apiKey *APIKey,
	account *Account,
	marketSel *MarketSelection,
	model string,
	turnRequestRef string,
) (*MarketAttempt, error) {
	if s == nil || account == nil {
		return nil, nil
	}
	var group *Group
	if apiKey != nil {
		group = apiKey.Group
	}
	if marketSel == nil {
		if s.market == nil {
			return nil, nil
		}
		if group != nil && group.UsesHostedUsage() && group.IsExclusive && !group.MarketTier && account.OwnerUserID != nil {
			if err := s.market.VerifyHostedOwnerNotListed(ctx, account, group, s.isRunModeSimple()); err != nil {
				return nil, err
			}
			return nil, nil
		}
		if s.market.marketAccountListed(account) {
			return nil, ErrMarketListingInvalidated
		}
		return nil, nil
	}
	selCopy := *marketSel
	if selCopy.Ask != nil {
		v := *selCopy.Ask
		selCopy.Ask = &v
	}
	attempt := &MarketAttempt{Selection: &selCopy}
	dispatch := marketDispatchFromContext(ctx)
	if dispatch == nil && apiKey != nil {
		ctx = WithMarketDispatch(ctx, apiKey)
		dispatch = marketDispatchFromContext(ctx)
	}
	if group == nil && selCopy.GroupID > 0 {
		gid := selCopy.GroupID
		group = s.openAIMarketGroupFor(ctx, &gid)
	}
	priceModel := strings.TrimSpace(model)
	priceEval := func() (*MarketPriceSnapshot, bool) {
		return s.openAIMarketPriceFresh(ctx, dispatch, group, priceModel)
	}
	modelRateZero := func() bool {
		return MultiPlatformAskModelRateZero(dispatch, group, priceModel)
	}
	if err := s.market.AdmitMultiPlatformAttempt(
		ctx, account, attempt, group, priceModel, MarketBillingRequestRefFromID(turnRequestRef),
		s.isRunModeSimple(), s.concurrencyService, priceEval, modelRateZero,
	); err != nil {
		logger.FromContext(ctx).Info("openai.ws_turn_market_admission_rejected",
			zap.Int64("account_id", account.ID),
			zap.Int64("group_id", selCopy.GroupID),
			zap.String("class", selCopy.Class),
			zap.Error(err),
		)
		return nil, err
	}
	return attempt, nil
}
