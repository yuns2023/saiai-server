//go:build unit

package service

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func newTestOpenAIMarketBilling(t *testing.T) *BillingService {
	t.Helper()
	ps := &PricingService{
		pricingData: map[string]*LiteLLMModelPricing{
			"gpt-5.1": {
				InputCostPerToken:  2e-6,
				OutputCostPerToken: 8e-6,
			},
		},
	}
	return NewBillingService(&config.Config{}, ps)
}

func makeOpenAIMarketOAuthAccount(id, ownerID, hostedGID, tierID int64, ask *decimal.Decimal) Account {
	acc := Account{
		ID:          id,
		Name:        "codex-seller",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 4,
		OwnerUserID: &ownerID,
		GroupIDs:    []int64{hostedGID},
		Extra:       map[string]any{"max_sessions": 10}, // live Codex accounts carry max_sessions
	}
	if tierID > 0 {
		acc.MarketGroupIDs = []int64{tierID}
		acc.MarketListing = &AccountMarketListing{
			GroupID:     tierID,
			OwnerUserID: ownerID,
			Version:     2,
			AskRate:     ask,
		}
	}
	return acc
}

func TestOpenAIMarketAskSelectionAdmissionAndLockedAskBilling(t *testing.T) {
	tierID := int64(90)
	owner1, owner2 := int64(71), int64(72)
	buyerID := int64(88)
	askExpensive := decimal.RequireFromString("1.4")
	askCheap := decimal.RequireFromString("0.6")
	capRate := decimal.RequireFromString("1.0")

	expensive := makeOpenAIMarketOAuthAccount(701, owner1, 10, tierID, &askExpensive)
	cheap := makeOpenAIMarketOAuthAccount(702, owner2, 11, tierID, &askCheap)

	accRepo := stubOpenAIAccountRepo{accounts: []Account{expensive, cheap}}
	billingRepo := &openAIRecordUsageBillingRepoStub{}
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	cfg := &config.Config{}
	slots := newDualSlotCache()

	svc := &OpenAIGatewayService{
		accountRepo:         accRepo,
		usageLogRepo:        usageRepo,
		usageBillingRepo:    billingRepo,
		billingService:      newTestOpenAIMarketBilling(t),
		billingCacheService: &BillingCacheService{},
		deferredService:     &DeferredService{},
		concurrencyService:  NewConcurrencyService(slots),
		cfg:                 cfg,
	}

	plan := "pro"
	askRange := &MarketAskRange{
		Min:  decimal.RequireFromString("0.1"),
		Max:  decimal.RequireFromString("2.0"),
		Step: decimal.RequireFromString("0.05"),
	}
	store := &fakeMarketStore{
		facts: func(req *MarketAdmissionRequest) *MarketAuthoritativeFacts {
			var acc Account
			if req.AccountID == 702 {
				acc = cheap
			} else {
				acc = expensive
			}
			return &MarketAuthoritativeFacts{
				MarketEnabled:         true,
				FreePricingEnabled:    true,
				AccountFound:          true,
				Account:               &acc,
				OwnerUserStatus:       StatusActive,
				LatestOwnerEventID:    1,
				LatestOwnerEventOwner: acc.OwnerUserID,
				Listing: &MarketListing{
					AccountID:       acc.ID,
					OwnerUserID:     *acc.OwnerUserID,
					Plan:            &plan,
					Status:          MarketListingStatusListed,
					SelectedGroupID: &tierID,
					Version:         acc.MarketListing.Version,
					AskRate:         acc.MarketListing.AskRate,
				},
				MembershipSource:   AccountGroupSourceMarket,
				GroupFound:         true,
				GroupActive:        true,
				GroupPlatform:      PlatformOpenAI,
				GroupMarketTier:    true,
				GroupMarketPlan:    &plan,
				GroupMarketPricing: MarketPricingAsk,
				GroupAskRange:      askRange,
				GroupRate:          1.0,
				Key:                &MarketAdmissionKey{Found: true, Active: true, UserID: buyerID, GroupID: &tierID, Cap: &capRate},
			}
		},
	}
	rt := newTestMultiPlatformMarketRuntime(t, store, &MarketDispatchState{
		Enabled:            true,
		FreePricingEnabled: true,
		ListedAccountIDs:   []int64{701, 702},
		ListedQuotes: []MarketListedQuote{
			{AccountID: 701, GroupID: tierID, AskRate: &askExpensive},
			{AccountID: 702, GroupID: tierID, AskRate: &askCheap},
		},
	})
	svc.SetMarketRuntime(rt)

	tier := &Group{
		ID:               tierID,
		Platform:         PlatformOpenAI,
		Status:           StatusActive,
		SubscriptionType: SubscriptionTypeStandard,
		RateMultiplier:   1.0,
		MarketTier:       true,
		MarketPricing:    MarketPricingAsk,
		Hydrated:         true,
	}
	apiKey := &APIKey{
		ID:            910,
		UserID:        buyerID,
		GroupID:       &tierID,
		Group:         tier,
		MarketMaxRate: &capRate,
		User:          &User{ID: buyerID, Status: StatusActive, Balance: 100},
	}

	// 1. Missing cap -> ErrMarketAskCapMissing
	noCapKey := *apiKey
	noCapKey.MarketMaxRate = nil
	noCapCtx := WithMarketDispatch(context.Background(), &noCapKey)
	_, _, err := svc.SelectAccountWithScheduler(noCapCtx, &tierID, "", "", "gpt-5.1", nil, OpenAIUpstreamTransportHTTPSSE)
	require.ErrorIs(t, err, ErrMarketAskCapMissing)

	// 2. Cap below all sellers -> ErrMarketNoSellerUnderCap
	lowCap := decimal.RequireFromString("0.5")
	lowCapKey := *apiKey
	lowCapKey.MarketMaxRate = &lowCap
	lowCapCtx := WithMarketDispatch(context.Background(), &lowCapKey)
	_, _, err = svc.SelectAccountWithScheduler(lowCapCtx, &tierID, "", "", "gpt-5.1", nil, OpenAIUpstreamTransportHTTPSSE)
	require.ErrorIs(t, err, ErrMarketNoSellerUnderCap)

	// 3. Valid cap -> selects cheapest seller (702, ask=0.6), admits, and settles at locked ask 0.6.
	ctx := WithMarketDispatch(context.Background(), apiKey)
	ctx = context.WithValue(ctx, ctxkey.ClientRequestID, "req-openai-mkt-1")
	sel, _, err := svc.SelectAccountWithScheduler(ctx, &tierID, "", "sess-1", "gpt-5.1", nil, OpenAIUpstreamTransportHTTPSSE)
	require.NoError(t, err)
	require.NotNil(t, sel)
	require.NotNil(t, sel.Account)
	require.Equal(t, int64(702), sel.Account.ID, "must select cheapest listed Codex OAuth seller")
	require.NotNil(t, sel.Market)
	require.True(t, sel.Market.IsBuyer())
	require.True(t, sel.Market.Ask.Equal(askCheap))
	require.GreaterOrEqual(t, slots.buyerAcquires, 1, "buyer requests must acquire dual buyer slot")
	if sel.ReleaseFunc != nil {
		defer sel.ReleaseFunc()
	}

	ctx, attempt := WithMarketAttempt(ctx, sel.Market)
	err = svc.admitOpenAIForwardMarket(ctx, nil, sel.Account, "gpt-5.1")
	require.NoError(t, err)
	require.Len(t, store.inserted, 1)
	require.Equal(t, int64(702), store.inserted[0].AccountID)

	marketPath, proof := attempt.SettlementFields()
	require.True(t, marketPath)
	require.NotNil(t, proof)

	err = svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID: "resp_1",
			Usage:     OpenAIUsage{InputTokens: 1000, OutputTokens: 500},
			Model:     "gpt-5.1",
		},
		APIKey:           apiKey,
		User:             apiKey.User,
		Account:          sel.Account,
		BillingRequestID: "client:req-openai-mkt-1",
		MarketPath:       marketPath,
		Market:           proof,
		MarketPrice:      attempt.PriceSnapshot(),
		MarketQuote:      attempt.FrozenQuote(),
	})
	require.NoError(t, err)
	require.Equal(t, 1, billingRepo.calls)
	require.True(t, billingRepo.lastCmd.MarketPath)
	require.NotNil(t, billingRepo.lastCmd.Settlement)
	require.NotNil(t, billingRepo.lastCmd.Settlement.Market)
	require.Equal(t, proof.AdmissionID, billingRepo.lastCmd.Settlement.Market.AdmissionID)
	require.Equal(t, MarketBillingRequestID(proof.RequestRef), billingRepo.lastCmd.RequestID)
	require.NotNil(t, usageRepo.lastLog)
	require.InDelta(t, 0.6, usageRepo.lastLog.RateMultiplier, 1e-9)
	require.NotNil(t, usageRepo.lastLog.MarketPricingMode)
	require.Equal(t, MarketPricingAsk, *usageRepo.lastLog.MarketPricingMode)
	// Base cost = 1000*2e-6 + 500*8e-6 = 0.006; at locked ask 0.6 => 0.0036
	require.InDelta(t, 0.0036, billingRepo.lastCmd.BalanceCost, 1e-9)
}

func TestOpenAIMarketWSPerTurnAdmissionAndMidSessionUnlist(t *testing.T) {
	tierID := int64(91)
	ownerID := int64(73)
	buyerID := int64(89)
	askRate := decimal.RequireFromString("0.85")
	capRate := decimal.RequireFromString("1.0")

	seller := makeOpenAIMarketOAuthAccount(801, ownerID, 12, tierID, &askRate)
	listed := true

	plan := "pro"
	askRange := &MarketAskRange{
		Min:  decimal.RequireFromString("0.1"),
		Max:  decimal.RequireFromString("2.0"),
		Step: decimal.RequireFromString("0.05"),
	}
	store := &fakeMarketStore{
		facts: func(req *MarketAdmissionRequest) *MarketAuthoritativeFacts {
			var listing *MarketListing
			if listed {
				listing = &MarketListing{
					AccountID:       seller.ID,
					OwnerUserID:     ownerID,
					Plan:            &plan,
					Status:          MarketListingStatusListed,
					SelectedGroupID: &tierID,
					Version:         2,
					AskRate:         &askRate,
				}
			}
			return &MarketAuthoritativeFacts{
				MarketEnabled:         true,
				FreePricingEnabled:    true,
				AccountFound:          true,
				Account:               &seller,
				OwnerUserStatus:       StatusActive,
				LatestOwnerEventID:    1,
				LatestOwnerEventOwner: seller.OwnerUserID,
				Listing:               listing,
				MembershipSource:      AccountGroupSourceMarket,
				GroupFound:            true,
				GroupActive:           true,
				GroupPlatform:         PlatformOpenAI,
				GroupMarketTier:       true,
				GroupMarketPlan:       &plan,
				GroupMarketPricing:    MarketPricingAsk,
				GroupAskRange:         askRange,
				GroupRate:             1.0,
				Key:                   &MarketAdmissionKey{Found: true, Active: true, UserID: buyerID, GroupID: &tierID, Cap: &capRate},
			}
		},
	}
	rt := newTestMultiPlatformMarketRuntime(t, store, &MarketDispatchState{
		Enabled:            true,
		FreePricingEnabled: true,
		ListedAccountIDs:   []int64{801},
	})

	svc := &OpenAIGatewayService{
		billingService: newTestOpenAIMarketBilling(t),
		cfg:            &config.Config{},
		market:         rt,
	}

	tier := &Group{
		ID:               tierID,
		Platform:         PlatformOpenAI,
		Status:           StatusActive,
		SubscriptionType: SubscriptionTypeStandard,
		RateMultiplier:   1.0,
		MarketTier:       true,
		MarketPricing:    MarketPricingAsk,
		Hydrated:         true,
	}
	apiKey := &APIKey{
		ID:            911,
		UserID:        buyerID,
		GroupID:       &tierID,
		Group:         tier,
		MarketMaxRate: &capRate,
		User:          &User{ID: buyerID, Status: StatusActive, Balance: 50},
	}
	sel := &MarketSelection{
		Class:               MarketClassBuyer,
		AccountID:           seller.ID,
		GroupID:             tierID,
		OwnerUserID:         ownerID,
		ListingVersion:      2,
		Concurrency:         seller.Concurrency,
		BuyerMaxConcurrency: seller.Concurrency,
		PricingMode:         MarketPricingAsk,
		Ask:                 &askRate,
	}

	// Turn 1 admitted with distinct request_ref.
	a1, err := svc.AdmitOpenAIWSTurnMarket(context.Background(), apiKey, &seller, sel, "gpt-5.1", "client:ws-turn-1")
	require.NoError(t, err)
	require.NotNil(t, a1)
	ok1, proof1 := a1.SettlementFields()
	require.True(t, ok1)
	require.Equal(t, "ws-turn-1", proof1.RequestRef)

	// Turn 2 admitted with distinct request_ref & admission row.
	a2, err := svc.AdmitOpenAIWSTurnMarket(context.Background(), apiKey, &seller, sel, "gpt-5.1", "client:ws-turn-2")
	require.NoError(t, err)
	require.NotNil(t, a2)
	ok2, proof2 := a2.SettlementFields()
	require.True(t, ok2)
	require.Equal(t, "ws-turn-2", proof2.RequestRef)
	require.NotEqual(t, proof1.AdmissionID, proof2.AdmissionID)
	require.Len(t, store.inserted, 2)

	// Turn 3: owner unlists mid-session -> admission MUST fail without inserting row #3!
	listed = false
	a3, err := svc.AdmitOpenAIWSTurnMarket(context.Background(), apiKey, &seller, sel, "gpt-5.1", "client:ws-turn-3")
	require.Error(t, err)
	require.ErrorIs(t, err, ErrMarketListingInvalidated)
	require.Nil(t, a3)
	require.Len(t, store.inserted, 2, "unadmitted WS turn must never insert a market_admissions row")
}

func TestOpenAIMarketHostedExclusivityAndControlFilter(t *testing.T) {
	tierID := int64(92)
	hostedID := int64(62)
	ownerID := int64(74)
	askRate := decimal.RequireFromString("0.9")

	listedAcc := makeOpenAIMarketOAuthAccount(851, ownerID, hostedID, tierID, &askRate)
	unlistedAcc := makeOpenAIMarketOAuthAccount(852, ownerID, hostedID, 0, nil)

	store := &fakeMarketStore{sharedTotal: 1, shared: []int64{851}}
	rt := newTestMultiPlatformMarketRuntime(t, store, &MarketDispatchState{
		Enabled:            true,
		FreePricingEnabled: true,
		ListedAccountIDs:   []int64{851},
		FullySharedGroups:  map[int64]int64{hostedID: ownerID},
	})
	svc := &OpenAIGatewayService{market: rt, cfg: &config.Config{}}

	tier := &Group{ID: tierID, Platform: PlatformOpenAI, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard, RateMultiplier: 1.0, MarketTier: true, MarketPricing: MarketPricingAsk, Hydrated: true}
	hosted := &Group{ID: hostedID, Platform: PlatformOpenAI, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard, IsExclusive: true, HostedUsageEnabled: true, RateMultiplier: 0.1, Hydrated: true}

	// HostedAccountSharedBlocked returns true when all owner hosted accounts are shared.
	hostedKey := &APIKey{ID: 1, UserID: ownerID, GroupID: &hostedID, Group: hosted}
	require.True(t, svc.HostedAccountSharedBlocked(context.Background(), hostedKey, true))

	// Control account filter:
	// - Hosted owner group excludes listedAcc (851) and keeps unlistedAcc (852).
	hostedCtx := WithMarketDispatch(context.Background(), hostedKey)
	filteredHosted := svc.filterOpenAIControlAccounts(hostedCtx, []Account{listedAcc, unlistedAcc}, &hostedID)
	require.Len(t, filteredHosted, 1)
	require.Equal(t, int64(852), filteredHosted[0].ID)

	// - Market tier includes active listedAcc (851) and excludes unlistedAcc (852).
	tierKey := &APIKey{ID: 2, UserID: 88, GroupID: &tierID, Group: tier}
	tierCtx := WithMarketDispatch(context.Background(), tierKey)
	filteredTier := svc.filterOpenAIControlAccounts(tierCtx, []Account{listedAcc, unlistedAcc}, &tierID)
	require.Len(t, filteredTier, 1)
	require.Equal(t, int64(851), filteredTier[0].ID)
}

func TestOpenAIMarketRecordUsageRefusesRunModeSimple(t *testing.T) {
	tierID := int64(93)
	billingRepo := &openAIRecordUsageBillingRepoStub{}
	svc := &OpenAIGatewayService{
		usageLogRepo:     &openAIRecordUsageLogRepoStub{inserted: true},
		usageBillingRepo: billingRepo,
		billingService:   newTestOpenAIMarketBilling(t),
		cfg:              &config.Config{RunMode: config.RunModeSimple},
	}
	tier := &Group{ID: tierID, Platform: PlatformOpenAI, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard, RateMultiplier: 1.0, MarketTier: true, Hydrated: true}
	apiKey := &APIKey{ID: 1, UserID: 88, GroupID: &tierID, Group: tier, User: &User{ID: 88, Status: StatusActive, Balance: 50}}
	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result:     &OpenAIForwardResult{RequestID: "r1", Model: "gpt-5.1", Usage: OpenAIUsage{InputTokens: 100, OutputTokens: 50}},
		APIKey:     apiKey,
		User:       apiKey.User,
		Account:    &Account{ID: 701, Platform: PlatformOpenAI, Type: AccountTypeOAuth},
		MarketPath: true,
		Market:     &MarketSettlementProof{AdmissionID: 1, RequestRef: "req-simple", AccountID: 701, GroupID: tierID, BuyerUserID: 88},
	})
	require.ErrorIs(t, err, ErrMarketSettlementRequiresLedger)
	require.Zero(t, billingRepo.calls)
}

type openAIMarketBaselineCacheStub struct {
	*stickyOwnershipStub
	baselines             map[string]MarketAskBaseline
	writes                int
	getOwnerErr           error
	ownerGetSessions      []string
	ownerClaimSessions    []string
	ownerConfirmSessions  []string
	baselineGetSessions   []string
	baselineWriteSessions []string
}

func newOpenAIMarketBaselineCacheStub() *openAIMarketBaselineCacheStub {
	return &openAIMarketBaselineCacheStub{
		stickyOwnershipStub: &stickyOwnershipStub{
			mockGatewayCacheForPlatform: &mockGatewayCacheForPlatform{
				sessionBindings: map[string]int64{},
			},
		},
		baselines: map[string]MarketAskBaseline{},
	}
}

func (c *openAIMarketBaselineCacheStub) GetStickyOwnership(ctx context.Context, group int64, session string) (string, error) {
	c.ownerGetSessions = append(c.ownerGetSessions, session)
	if c.getOwnerErr != nil {
		return "", c.getOwnerErr
	}
	return c.stickyOwnershipStub.GetStickyOwnership(ctx, group, session)
}

func (c *openAIMarketBaselineCacheStub) ClaimStickyOwnership(ctx context.Context, group int64, session, previous, token string, account int64, ttl time.Duration) (bool, error) {
	c.ownerClaimSessions = append(c.ownerClaimSessions, session)
	return c.stickyOwnershipStub.ClaimStickyOwnership(ctx, group, session, previous, token, account, ttl)
}

func (c *openAIMarketBaselineCacheStub) ConfirmStickyOwnership(ctx context.Context, group int64, session, token string, account int64, ttl time.Duration) (bool, error) {
	c.ownerConfirmSessions = append(c.ownerConfirmSessions, session)
	return c.stickyOwnershipStub.ConfirmStickyOwnership(ctx, group, session, token, account, ttl)
}

func (c *openAIMarketBaselineCacheStub) baselineKey(groupID int64, sessionHash string, apiKeyID int64) string {
	return sessionHash + ":" + decimal.NewFromInt(groupID).String() + ":" + decimal.NewFromInt(apiKeyID).String()
}

func (c *openAIMarketBaselineCacheStub) GetMarketAskBaseline(_ context.Context, groupID int64, sessionHash string, apiKeyID int64) (*MarketAskBaseline, error) {
	c.baselineGetSessions = append(c.baselineGetSessions, sessionHash)
	b, ok := c.baselines[c.baselineKey(groupID, sessionHash, apiKeyID)]
	if !ok {
		return nil, nil
	}
	cp := b
	return &cp, nil
}

func (c *openAIMarketBaselineCacheStub) WriteMarketAskBaseline(_ context.Context, groupID int64, sessionHash string, apiKeyID int64, b MarketAskBaseline) (bool, error) {
	c.baselineWriteSessions = append(c.baselineWriteSessions, sessionHash)
	if b.OwnershipToken == "" || c.token != b.OwnershipToken || c.sessionBindings[sessionHash] != b.AccountID {
		return false, nil
	}
	c.baselines[c.baselineKey(groupID, sessionHash, apiKeyID)] = b
	c.writes++
	return true, nil
}

func TestOpenAIMarketAskBaselinePersistedAndPreservesStickySeller(t *testing.T) {
	tierID := int64(94)
	owner1, owner2 := int64(71), int64(72)
	buyerID := int64(88)
	askA := decimal.RequireFromString("0.8")
	askB := decimal.RequireFromString("0.5")
	capRate := decimal.RequireFromString("1.0")
	plan := "pro"
	askRange := &MarketAskRange{
		Min:  decimal.RequireFromString("0.1"),
		Max:  decimal.RequireFromString("2.0"),
		Step: decimal.RequireFromString("0.05"),
	}

	sellerA := makeOpenAIMarketOAuthAccount(901, owner1, 10, tierID, &askA)
	sellerB := makeOpenAIMarketOAuthAccount(902, owner2, 11, tierID, &askB)

	// Start with only seller A available so Turn 1 selects A at ask=0.8.
	repoAccounts := []Account{sellerA}
	accRepo := &dynamicOpenAIAccountRepo{accounts: &repoAccounts}
	cache := newOpenAIMarketBaselineCacheStub()
	billingRepo := &openAIRecordUsageBillingRepoStub{}
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	slots := newDualSlotCache()

	svc := &OpenAIGatewayService{
		accountRepo:         accRepo,
		cache:               cache,
		usageLogRepo:        usageRepo,
		usageBillingRepo:    billingRepo,
		billingService:      newTestOpenAIMarketBilling(t),
		billingCacheService: &BillingCacheService{},
		deferredService:     &DeferredService{},
		concurrencyService:  NewConcurrencyService(slots),
		cfg:                 &config.Config{},
	}

	store := &fakeMarketStore{
		facts: func(req *MarketAdmissionRequest) *MarketAuthoritativeFacts {
			var acc Account
			for _, a := range repoAccounts {
				if a.ID == req.AccountID {
					acc = a
					break
				}
			}
			return &MarketAuthoritativeFacts{
				MarketEnabled:         true,
				FreePricingEnabled:    true,
				AccountFound:          true,
				Account:               &acc,
				OwnerUserStatus:       StatusActive,
				LatestOwnerEventID:    1,
				LatestOwnerEventOwner: acc.OwnerUserID,
				Listing: &MarketListing{
					AccountID:       acc.ID,
					OwnerUserID:     *acc.OwnerUserID,
					Plan:            &plan,
					Status:          MarketListingStatusListed,
					SelectedGroupID: &tierID,
					Version:         acc.MarketListing.Version,
					AskRate:         acc.MarketListing.AskRate,
				},
				MembershipSource:   AccountGroupSourceMarket,
				GroupFound:         true,
				GroupActive:        true,
				GroupPlatform:      PlatformOpenAI,
				GroupMarketTier:    true,
				GroupMarketPlan:    &plan,
				GroupMarketPricing: MarketPricingAsk,
				GroupAskRange:      askRange,
				GroupRate:          1.0,
				Key:                &MarketAdmissionKey{Found: true, Active: true, UserID: buyerID, GroupID: &tierID, Cap: &capRate},
			}
		},
	}
	rt := newTestMultiPlatformMarketRuntime(t, store, &MarketDispatchState{
		Enabled:            true,
		FreePricingEnabled: true,
		ListedAccountIDs:   []int64{901, 902},
		ListedQuotes: []MarketListedQuote{
			{AccountID: 901, GroupID: tierID, AskRate: &askA},
			{AccountID: 902, GroupID: tierID, AskRate: &askB},
		},
	})
	svc.SetMarketRuntime(rt)

	tier := &Group{
		ID:               tierID,
		Platform:         PlatformOpenAI,
		Status:           StatusActive,
		SubscriptionType: SubscriptionTypeStandard,
		RateMultiplier:   1.0,
		MarketTier:       true,
		MarketPricing:    MarketPricingAsk,
		Hydrated:         true,
	}
	apiKey := &APIKey{
		ID:            920,
		UserID:        buyerID,
		GroupID:       &tierID,
		Group:         tier,
		MarketMaxRate: &capRate,
		User:          &User{ID: buyerID, Status: StatusActive, Balance: 100},
	}

	// Turn 1: selects seller A, populates StickyOwnership, admits, and settles with MarketBaseline.
	ctx1 := context.WithValue(WithMarketDispatch(context.Background(), apiKey), ctxkey.ClientRequestID, "req-baseline-1")
	sel1, _, err := svc.SelectAccountWithScheduler(ctx1, &tierID, "", "sess-sticky-ask", "gpt-5.1", nil, OpenAIUpstreamTransportHTTPSSE)
	require.NoError(t, err)
	require.Equal(t, int64(901), sel1.Account.ID)
	require.NotEmpty(t, sel1.StickyOwnership, "ask selection must populate StickyOwnership")

	ctx1, attempt1 := WithMarketAttempt(ctx1, sel1.Market)
	require.NoError(t, svc.admitOpenAIForwardMarket(ctx1, nil, sel1.Account, "gpt-5.1"))
	if sel1.ReleaseFunc != nil {
		sel1.ReleaseFunc()
	}
	mp1, proof1 := attempt1.SettlementFields()
	require.True(t, mp1)
	require.NoError(t, svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result:           &OpenAIForwardResult{RequestID: "r1", Model: "gpt-5.1", Usage: OpenAIUsage{InputTokens: 100, OutputTokens: 50}},
		APIKey:           apiKey,
		User:             apiKey.User,
		Account:          sel1.Account,
		BillingRequestID: MarketBillingRequestID(proof1.RequestRef),
		MarketPath:       mp1,
		Market:           proof1,
		MarketPrice:      attempt1.PriceSnapshot(),
		MarketQuote:      attempt1.FrozenQuote(),
		MarketBaseline: &MarketAskBaselineInput{
			GroupID:        tierID,
			SessionHash:    "sess-sticky-ask",
			OwnershipToken: sel1.StickyOwnership,
		},
	}))
	require.Equal(t, 1, cache.writes, "RecordUsage must write settled ask baseline")
	// Verify every ownership and baseline call used the "openai:" session namespace matching BindStickySession.
	require.NotEmpty(t, cache.ownerClaimSessions)
	for _, s := range append(append(append(append([]string(nil), cache.ownerGetSessions...), cache.ownerClaimSessions...), cache.ownerConfirmSessions...), cache.baselineWriteSessions...) {
		require.Equal(t, "openai:sess-sticky-ask", s, "ownership and baseline keys must use openai: session namespace")
	}
	require.Equal(t, int64(901), cache.sessionBindings["openai:sess-sticky-ask"])
	require.NotContains(t, cache.sessionBindings, "sess-sticky-ask", "must never create a duplicate unprefixed sticky key")

	// Turn 2: cheaper seller B (0.5) appears while sticky seller A remains at 0.8 (<= settled baseline 0.8).
	// Sticky seller A MUST be preserved!
	repoAccounts = []Account{sellerA, sellerB}
	ctx2 := WithMarketDispatch(context.Background(), apiKey)
	sel2, dec2, err := svc.SelectAccountWithScheduler(ctx2, &tierID, "", "sess-sticky-ask", "gpt-5.1", nil, OpenAIUpstreamTransportHTTPSSE)
	require.NoError(t, err)
	require.Equal(t, int64(901), sel2.Account.ID, "sticky seller must be preserved when its ask did not rise above settled baseline")
	require.True(t, dec2.StickySessionHit)
	require.Equal(t, sel1.StickyOwnership, sel2.StickyOwnership)
	if sel2.ReleaseFunc != nil {
		sel2.ReleaseFunc()
	}

	// Turn 3: sticky seller A raises its ask to 0.9 (> settled baseline 0.8).
	// Must switch to cheaper seller B (0.5) under a new sticky ownership token!
	askARaised := decimal.RequireFromString("0.9")
	sellerARaised := makeOpenAIMarketOAuthAccount(901, owner1, 10, tierID, &askARaised)
	repoAccounts = []Account{sellerARaised, sellerB}
	ctx3 := WithMarketDispatch(context.Background(), apiKey)
	sel3, _, err := svc.SelectAccountWithScheduler(ctx3, &tierID, "", "sess-sticky-ask", "gpt-5.1", nil, OpenAIUpstreamTransportHTTPSSE)
	require.NoError(t, err)
	require.Equal(t, int64(902), sel3.Account.ID, "must switch to cheaper seller when sticky seller raises ask above baseline")
	require.NotEqual(t, sel1.StickyOwnership, sel3.StickyOwnership)
	if sel3.ReleaseFunc != nil {
		sel3.ReleaseFunc()
	}
}

type dynamicOpenAIAccountRepo struct {
	stubOpenAIAccountRepo
	accounts *[]Account
}

func (r *dynamicOpenAIAccountRepo) ListSchedulableByGroupIDAndPlatform(_ context.Context, _ int64, _ string) ([]Account, error) {
	return append([]Account(nil), (*r.accounts)...), nil
}

func (r *dynamicOpenAIAccountRepo) GetByID(_ context.Context, id int64) (*Account, error) {
	for i := range *r.accounts {
		if (*r.accounts)[i].ID == id {
			cp := (*r.accounts)[i]
			return &cp, nil
		}
	}
	return nil, ErrAccountNotFound
}

func TestOpenAIMarketAskSelectionSetsSessionLimitNewlyRegistered(t *testing.T) {
	tierID := int64(95)
	ownerID := int64(75)
	buyerID := int64(88)
	askRate := decimal.RequireFromString("0.7")
	capRate := decimal.RequireFromString("1.0")

	seller := makeOpenAIMarketOAuthAccount(911, ownerID, 10, tierID, &askRate)
	accRepo := stubOpenAIAccountRepo{accounts: []Account{seller}}
	sessCache := &stubOpenAISessionLimitCache{
		activeCounts: map[int64]int{911: 0},
		hasSession:   map[int64]bool{911: false},
		registerRes:  map[int64]bool{911: true},
	}
	slots := newDualSlotCache()
	store := &fakeMarketStore{}
	rt := newTestMultiPlatformMarketRuntime(t, store, &MarketDispatchState{
		Enabled:            true,
		FreePricingEnabled: true,
		ListedAccountIDs:   []int64{911},
		ListedQuotes:       []MarketListedQuote{{AccountID: 911, GroupID: tierID, AskRate: &askRate}},
	})
	svc := &OpenAIGatewayService{
		accountRepo:        accRepo,
		sessionLimitCache:  sessCache,
		billingService:     newTestOpenAIMarketBilling(t),
		concurrencyService: NewConcurrencyService(slots),
		cfg:                &config.Config{},
		market:             rt,
	}

	tier := &Group{ID: tierID, Platform: PlatformOpenAI, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard, RateMultiplier: 1.0, MarketTier: true, MarketPricing: MarketPricingAsk, Hydrated: true}
	apiKey := &APIKey{ID: 921, UserID: buyerID, GroupID: &tierID, Group: tier, MarketMaxRate: &capRate, User: &User{ID: buyerID, Status: StatusActive, Balance: 50}}

	// First selection for new session: SessionLimitNewlyRegistered MUST be true.
	ctx := WithMarketDispatch(context.Background(), apiKey)
	sel, _, err := svc.SelectAccountWithScheduler(ctx, &tierID, "", "new-sess-1", "gpt-5.1", nil, OpenAIUpstreamTransportHTTPSSE)
	require.NoError(t, err)
	require.True(t, sel.SessionLimitNewlyRegistered, "ask selector must mark newly registered sessions so rejected selections clean up")
	require.Equal(t, "new-sess-1", sel.SessionLimitSessionHash)
	if sel.ReleaseFunc != nil {
		sel.ReleaseFunc()
	}

	// Simulate rejection cleanup via ReleaseNewlyRegisteredOpenAISession -> removes session from cache.
	svc.ReleaseNewlyRegisteredOpenAISession(ctx, sel.Account, sel.SessionLimitSessionHash)
	require.Len(t, sessCache.removeCalls, 1)
	require.Equal(t, "new-sess-1", sessCache.removeCalls[0].sessionHash)

	// Existing session (hasSession=true): SessionLimitNewlyRegistered MUST be false.
	sessCache.hasSession[911] = true
	sel2, _, err := svc.SelectAccountWithScheduler(ctx, &tierID, "", "existing-sess-2", "gpt-5.1", nil, OpenAIUpstreamTransportHTTPSSE)
	require.NoError(t, err)
	require.False(t, sel2.SessionLimitNewlyRegistered)
	if sel2.ReleaseFunc != nil {
		sel2.ReleaseFunc()
	}
}

func TestOpenAIChatGPTBoundAccountBlockedWhenListedAndPreservesWaitPlanAccountID(t *testing.T) {
	hostedID := int64(64)
	tierID := int64(96)
	ownerID := int64(76)
	askRate := decimal.RequireFromString("0.9")

	// Start with an unlisted hosted account bound to a native ChatGPT conversation.
	acc := makeOpenAIMarketOAuthAccount(951, ownerID, hostedID, 0, nil)
	repoAccounts := []Account{acc}
	accRepo := &dynamicOpenAIAccountRepo{accounts: &repoAccounts}

	store := &fakeMarketStore{
		sharedTotal: 1,
		shared:      []int64{951},
		facts: func(req *MarketAdmissionRequest) *MarketAuthoritativeFacts {
			a := repoAccounts[0]
			var listing *MarketListing
			if len(a.MarketGroupIDs) > 0 {
				listing = &MarketListing{AccountID: a.ID, OwnerUserID: ownerID, Status: MarketListingStatusListed, SelectedGroupID: &tierID}
			}
			return &MarketAuthoritativeFacts{
				MarketEnabled:       true,
				AccountFound:        true,
				Account:             &a,
				Listing:             listing,
				MembershipSource:    AccountGroupSourceAdmin,
				GroupFound:          true,
				GroupActive:         true,
				GroupPlatform:       PlatformOpenAI,
				GroupHosted:         true,
				GroupExclusive:      true,
				OwnerGroupQualified: true,
				OwnerUserStatus:     StatusActive,
			}
		},
	}
	rt := newTestMultiPlatformMarketRuntime(t, store, &MarketDispatchState{
		Enabled:            true,
		FreePricingEnabled: true,
		ListedAccountIDs:   nil,
	})

	// 1. Unlisted hosted account succeeds AND SelectChatGPTBoundAccount sets WaitPlan.AccountID == account.ID!
	busySlots := &mockConcurrencyCache{acquireResults: map[int64]bool{951: false}}
	svc := &OpenAIGatewayService{
		accountRepo:        accRepo,
		concurrencyService: NewConcurrencyService(busySlots),
		market:             rt,
		cfg:                &config.Config{},
	}
	hosted := &Group{ID: hostedID, Platform: PlatformOpenAI, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard, IsExclusive: true, HostedUsageEnabled: true, RateMultiplier: 0.1, Hydrated: true}
	hostedKey := &APIKey{ID: 1, UserID: ownerID, GroupID: &hostedID, Group: hosted}

	ctxUnlisted := WithMarketDispatch(context.Background(), hostedKey)
	sel, err := svc.SelectChatGPTBoundAccount(ctxUnlisted, &hostedID, 951)
	require.NoError(t, err)
	require.NotNil(t, sel)
	require.NotNil(t, sel.WaitPlan)
	require.Equal(t, int64(951), sel.WaitPlan.AccountID, "SelectChatGPTBoundAccount must preserve account.ID on WaitPlan")

	// 1b. Transient store/DB error during VerifyHostedOwnerNotListed MUST return
	// ChatGPTBoundAccountStore (preserving client device/conversation binding),
	// NOT ChatGPTBoundAccountPermanent!
	store.admitErr = errors.New("postgres read timeout")
	ctxStoreErr := WithMarketDispatch(context.Background(), hostedKey)
	_, err = svc.SelectChatGPTBoundAccount(ctxStoreErr, &hostedID, 951)
	var unavail *ChatGPTBoundAccountUnavailableError
	require.ErrorAs(t, err, &unavail)
	require.Equal(t, ChatGPTBoundAccountStore, unavail.Kind, "transient market admission DB error must preserve ChatGPT binding")
	require.Equal(t, ChatGPTBoundReasonStoreError, unavail.Reason)
	store.admitErr = nil

	// 2. Owner lists the account on the market (even before local registry refreshes, authoritative DB catches it!).
	listedAcc := makeOpenAIMarketOAuthAccount(951, ownerID, hostedID, tierID, &askRate)
	repoAccounts = []Account{listedAcc}

	ctxListed := WithMarketDispatch(context.Background(), hostedKey)
	_, err = svc.SelectChatGPTBoundAccount(ctxListed, &hostedID, 951)
	require.ErrorAs(t, err, &unavail)
	require.Equal(t, ChatGPTBoundAccountPermanent, unavail.Kind, "definitively listed account must return permanent denial")
	require.True(t, MarketSharedEvidence(ctxListed), "listed bound hosted account must record shared evidence for HOSTED_ACCOUNT_SHARED")
	require.True(t, svc.HostedAccountSharedBlocked(ctxListed, hostedKey, true))

	// 3. VerifyChatGPTBoundMarketSafety also blocks pre-send even if local registry was stale.
	ctxSafety := WithMarketDispatch(context.Background(), hostedKey)
	err = svc.VerifyChatGPTBoundMarketSafety(ctxSafety, hostedKey, &listedAcc)
	require.Error(t, err)
	require.True(t, MarketSharedEvidence(ctxSafety))
}

func TestOpenAIMarketStickyOwnershipRotatesOnSellerChange(t *testing.T) {
	tierID := int64(97)
	cache := newOpenAIMarketBaselineCacheStub()
	// Seller A (901) currently holds ownership on "openai:sess-rotate".
	cache.token = "901:gen-a"
	cache.sessionBindings["openai:sess-rotate"] = 901

	svc := &OpenAIGatewayService{cache: cache, cfg: &config.Config{}}

	// Seller B (902) is selected (e.g. via previous_response_id) while passing seller A's token as preferredToken.
	// EnsureOpenAIMarketStickyOwnership MUST rotate to a new token with prefix "902:" and never reuse "901:gen-a".
	tokB := svc.EnsureOpenAIMarketStickyOwnership(context.Background(), &tierID, "sess-rotate", 902, "901:gen-a")
	require.NotEmpty(t, tokB)
	require.True(t, strings.HasPrefix(tokB, "902:"), "rotated token must belong to seller B, got %q", tokB)
	require.NotEqual(t, "901:gen-a", tokB)
	require.Equal(t, tokB, cache.token)
	require.Equal(t, int64(902), cache.sessionBindings["openai:sess-rotate"])
}

func TestOpenAIMarketAskRequiresVerifiedNonemptyOwnershipToPromotePricierSeller(t *testing.T) {
	tierID := int64(98)
	owner1, owner2 := int64(71), int64(72)
	buyerID := int64(88)
	askA := decimal.RequireFromString("0.8")
	askB := decimal.RequireFromString("0.5")
	capRate := decimal.RequireFromString("1.0")

	sellerA := makeOpenAIMarketOAuthAccount(931, owner1, 10, tierID, &askA)
	sellerB := makeOpenAIMarketOAuthAccount(932, owner2, 11, tierID, &askB)
	accRepo := stubOpenAIAccountRepo{accounts: []Account{sellerA, sellerB}}

	for _, tc := range []struct {
		name        string
		ownerToken  string
		getOwnerErr error
	}{
		{"ownership_evicted_empty", "", nil},
		{"ownership_lookup_error", "931:stale", errors.New("redis unavailable")},
		{"ownership_generation_mismatch", "931:other-gen", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cache := newOpenAIMarketBaselineCacheStub()
			// Sticky binding points to pricier seller A, and a stale baseline exists for A.
			cache.sessionBindings["openai:sess-evict"] = 931
			cache.baselines[cache.baselineKey(tierID, "openai:sess-evict", 930)] = MarketAskBaseline{
				AccountID:      931,
				OwnershipToken: "931:stale",
				AdmissionID:    10,
				Ask:            askA,
			}
			cache.token = tc.ownerToken
			cache.getOwnerErr = tc.getOwnerErr

			store := &fakeMarketStore{}
			rt := newTestMultiPlatformMarketRuntime(t, store, &MarketDispatchState{
				Enabled:            true,
				FreePricingEnabled: true,
				ListedAccountIDs:   []int64{931, 932},
				ListedQuotes: []MarketListedQuote{
					{AccountID: 931, GroupID: tierID, AskRate: &askA},
					{AccountID: 932, GroupID: tierID, AskRate: &askB},
				},
			})
			svc := &OpenAIGatewayService{
				accountRepo:        accRepo,
				cache:              cache,
				billingService:     newTestOpenAIMarketBilling(t),
				concurrencyService: NewConcurrencyService(newDualSlotCache()),
				cfg:                &config.Config{},
				market:             rt,
			}

			tier := &Group{ID: tierID, Platform: PlatformOpenAI, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard, RateMultiplier: 1.0, MarketTier: true, MarketPricing: MarketPricingAsk, Hydrated: true}
			apiKey := &APIKey{ID: 930, UserID: buyerID, GroupID: &tierID, Group: tier, MarketMaxRate: &capRate, User: &User{ID: buyerID, Status: StatusActive, Balance: 50}}

			ctx := WithMarketDispatch(context.Background(), apiKey)
			sel, _, err := svc.SelectAccountWithScheduler(ctx, &tierID, "", "sess-evict", "gpt-5.1", nil, OpenAIUpstreamTransportHTTPSSE)
			require.NoError(t, err)
			require.NotNil(t, sel)
			require.Equal(t, int64(932), sel.Account.ID, "cheaper seller B must win when sticky ownership is not verified nonempty and matching")
			if sel.ReleaseFunc != nil {
				sel.ReleaseFunc()
			}
		})
	}
}
