//go:build unit

package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

type marketAwareG3AccountRepo struct {
	*g3AccountRepo
}

func (r *marketAwareG3AccountRepo) ListSchedulableByGroupIDAndPlatform(_ context.Context, groupID int64, platform string) ([]Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Account
	for _, a := range r.accounts {
		if a.Platform != platform {
			continue
		}
		if slices.Contains(a.GroupIDs, groupID) || slices.Contains(a.MarketGroupIDs, groupID) {
			out = append(out, *cloneG3Account(a))
		}
	}
	return out, nil
}

func newTestAGYMarketBilling(t *testing.T) *BillingService {
	t.Helper()
	ps := &PricingService{
		pricingData: map[string]*LiteLLMModelPricing{
			"gemini-2.5-pro": {
				InputCostPerToken:       1e-6,
				OutputCostPerToken:      2e-6,
				CacheReadInputTokenCost: 2.5e-7,
			},
		},
	}
	return NewBillingService(&config.Config{}, ps)
}

func newTestMultiPlatformMarketRuntime(t *testing.T, store *fakeMarketStore, state *MarketDispatchState) *MarketRuntime {
	t.Helper()
	store.state = state
	rt := NewMarketRuntime(store)
	require.True(t, rt.Refresh(context.Background()))
	return rt
}

func TestAntigravityMarketAskStreamAdmitsAndSettlesAtLockedAsk(t *testing.T) {
	setAGYSwitchesForG3Test(t, domain.AntigravitySwitches{
		PlatformEnabled:    true,
		UserVisibleEnabled: true,
		SchedulingEnabled:  true,
		GatewayEnabled:     true,
	})

	var upstreamAuth string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "data: {\"response\":{\"usageMetadata\":{\"promptTokenCount\":1000,\"candidatesTokenCount\":500,\"cachedContentTokenCount\":0}}}\n\n")
	}))
	defer upstream.Close()

	tierID := int64(50)
	owner1, owner2 := int64(71), int64(72)
	buyerID := int64(88)
	askExpensive := decimal.RequireFromString("1.5")
	askCheap := decimal.RequireFromString("0.8")
	capRate := decimal.RequireFromString("1.0")

	expensiveAcc := makeMarkedAGYAccount(201, []int64{10}, 1, "tok-expensive")
	expensiveAcc.OwnerUserID = &owner1
	expensiveAcc.MarketGroupIDs = []int64{tierID}
	expensiveAcc.MarketListing = &AccountMarketListing{GroupID: tierID, OwnerUserID: owner1, Version: 1, AskRate: &askExpensive}

	cheapAcc := makeMarkedAGYAccount(202, []int64{11}, 1, "tok-cheap")
	cheapAcc.OwnerUserID = &owner2
	cheapAcc.MarketGroupIDs = []int64{tierID}
	cheapAcc.MarketListing = &AccountMarketListing{GroupID: tierID, OwnerUserID: owner2, Version: 3, AskRate: &askCheap}

	repo := &marketAwareG3AccountRepo{g3AccountRepo: newG3AccountRepo(expensiveAcc, cheapAcc)}
	usageRepo := &g3UsageLogRepo{}
	billingRepo := &g3UsageBillingRepo{}
	slots := newDualSlotCache()
	cfg := &config.Config{
		Gateway: config.GatewayConfig{
			Scheduling: config.GatewaySchedulingConfig{DbFallbackEnabled: true},
		},
	}
	snap := NewSchedulerSnapshotService(newG3SchedulerCache(), nil, repo, &g3GroupRepo{}, cfg)
	svc := NewAntigravityGatewayService(
		repo, nil, nil, usageRepo, billingRepo, nil, nil, nil,
		snap, NewConcurrencyService(slots), newTestAGYMarketBilling(t),
		&BillingCacheService{}, &DeferredService{}, nil, newG3StickyStore(), nil, cfg,
	)
	svc.SetCloudCodeBaseURLForTest(upstream.URL)

	plan := "pro"
	askRange := &MarketAskRange{
		Min:  decimal.RequireFromString("0.1"),
		Max:  decimal.RequireFromString("2.0"),
		Step: decimal.RequireFromString("0.05"),
	}
	store := &fakeMarketStore{
		facts: func(req *MarketAdmissionRequest) *MarketAuthoritativeFacts {
			acc, _ := repo.GetByID(context.Background(), req.AccountID)
			return &MarketAuthoritativeFacts{
				MarketEnabled:         true,
				FreePricingEnabled:    true,
				AccountFound:          true,
				Account:               acc,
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
				GroupPlatform:      PlatformAntigravity,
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
		ListedAccountIDs:   []int64{201, 202},
		ListedQuotes: []MarketListedQuote{
			{AccountID: 201, GroupID: tierID, AskRate: &askExpensive},
			{AccountID: 202, GroupID: tierID, AskRate: &askCheap},
		},
	})
	svc.SetMarketRuntime(rt)

	tier := &Group{
		ID:               tierID,
		Platform:         PlatformAntigravity,
		Status:           StatusActive,
		SubscriptionType: SubscriptionTypeStandard,
		RateMultiplier:   1.0,
		MarketTier:       true,
		MarketPricing:    MarketPricingAsk,
		Hydrated:         true,
	}
	apiKey := &APIKey{
		ID:            901,
		UserID:        buyerID,
		GroupID:       &tierID,
		Group:         tier,
		MarketMaxRate: &capRate,
		User:          &User{ID: buyerID, Status: StatusActive, Balance: 50},
	}

	w := newG3ResponseWriter()
	err := svc.HandleStreamGenerateContent(context.Background(), &AntigravityStreamRequest{
		APIKey:         apiKey,
		User:           apiKey.User,
		GroupID:        tierID,
		RequestedModel: "gemini-2.5-pro",
		RawBody:        []byte(`{"model":"gemini-2.5-pro","request":{"contents":[]}}`),
		RequestID:      "agy-mkt-req-1",
		Writer:         w,
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, w.status)
	require.Equal(t, "Bearer tok-cheap", upstreamAuth, "must select cheapest listed seller")
	require.GreaterOrEqual(t, slots.buyerAcquires, 1, "buyer requests must acquire dual buyer slot")

	// Authoritative admission row inserted before upstream send.
	require.Len(t, store.inserted, 1)
	require.Equal(t, int64(202), store.inserted[0].AccountID)
	require.Equal(t, MarketPricingAsk, store.inserted[0].PricingMode)
	require.True(t, store.inserted[0].AskRate.Equal(askCheap))

	// Atomic settlement via UsageBillingRepository with locked ask multiplier and MarketProof.
	require.Len(t, billingRepo.commands, 1)
	cmd := billingRepo.commands[0]
	require.True(t, cmd.MarketPath)
	require.NotNil(t, cmd.Settlement)
	require.NotNil(t, cmd.Settlement.Market)
	require.Equal(t, store.inserted[0].ID, cmd.Settlement.Market.AdmissionID)
	require.Equal(t, MarketBillingRequestID(store.inserted[0].RequestRef), cmd.RequestID)
	require.NotNil(t, cmd.Settlement.MarketQuote)
	require.Equal(t, MarketPricingAsk, cmd.Settlement.MarketQuote.Mode)
	require.Len(t, usageRepo.logs, 1)
	require.InDelta(t, 0.8, usageRepo.logs[0].RateMultiplier, 1e-9)
	require.NotNil(t, usageRepo.logs[0].MarketPricingMode)
	require.Equal(t, MarketPricingAsk, *usageRepo.logs[0].MarketPricingMode)
	// Base cost = 1000*1e-6 + 500*2e-6 = 0.002; at locked ask 0.8 => 0.0016
	require.InDelta(t, 0.0016, cmd.BalanceCost, 1e-9)
}

func TestAntigravityMarketAskGatesAndHostedExclusivityAndRunModeSimple(t *testing.T) {
	setAGYSwitchesForG3Test(t, domain.AntigravitySwitches{
		PlatformEnabled:    true,
		UserVisibleEnabled: true,
		SchedulingEnabled:  true,
		GatewayEnabled:     true,
	})

	var upstreamHits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	tierID := int64(51)
	hostedID := int64(61)
	ownerID := int64(77)
	askHigh := decimal.RequireFromString("2.0")
	capLow := decimal.RequireFromString("1.0")

	listedAcc := makeMarkedAGYAccount(301, []int64{hostedID}, 1, "tok-listed")
	listedAcc.OwnerUserID = &ownerID
	listedAcc.MarketGroupIDs = []int64{tierID}
	listedAcc.MarketListing = &AccountMarketListing{GroupID: tierID, OwnerUserID: ownerID, Version: 1, AskRate: &askHigh}

	repo := &marketAwareG3AccountRepo{g3AccountRepo: newG3AccountRepo(listedAcc)}
	cfg := &config.Config{
		Gateway: config.GatewayConfig{
			Scheduling: config.GatewaySchedulingConfig{DbFallbackEnabled: true},
		},
	}
	snap := NewSchedulerSnapshotService(newG3SchedulerCache(), nil, repo, &g3GroupRepo{}, cfg)
	svc := NewAntigravityGatewayService(
		repo, nil, nil, &g3UsageLogRepo{}, &g3UsageBillingRepo{}, nil, nil, nil,
		snap, NewConcurrencyService(newDualSlotCache()), newTestAGYMarketBilling(t),
		&BillingCacheService{}, &DeferredService{}, nil, newG3StickyStore(), nil, cfg,
	)
	svc.SetCloudCodeBaseURLForTest(upstream.URL)

	store := &fakeMarketStore{
		sharedTotal: 1,
		shared:      []int64{301},
	}
	rt := newTestMultiPlatformMarketRuntime(t, store, &MarketDispatchState{
		Enabled:            true,
		FreePricingEnabled: true,
		ListedAccountIDs:   []int64{301},
		ListedQuotes:       []MarketListedQuote{{AccountID: 301, GroupID: tierID, AskRate: &askHigh}},
		FullySharedGroups:  map[int64]int64{hostedID: ownerID},
	})
	svc.SetMarketRuntime(rt)

	tier := &Group{ID: tierID, Platform: PlatformAntigravity, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard, RateMultiplier: 1.0, MarketTier: true, MarketPricing: MarketPricingAsk, Hydrated: true}
	hosted := &Group{ID: hostedID, Platform: PlatformAntigravity, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard, IsExclusive: true, HostedUsageEnabled: true, RateMultiplier: 0.1, Hydrated: true}

	// 1. Missing cap -> 403 MARKET_CAP_REQUIRED
	err := svc.HandleStreamGenerateContent(context.Background(), &AntigravityStreamRequest{
		APIKey:         &APIKey{ID: 1, UserID: 88, GroupID: &tierID, Group: tier, User: &User{ID: 88, Status: StatusActive, Balance: 10}},
		User:           &User{ID: 88, Status: StatusActive, Balance: 10},
		GroupID:        tierID,
		RequestedModel: "gemini-2.5-pro",
		RawBody:        []byte(`{"model":"gemini-2.5-pro"}`),
		RequestID:      "req-no-cap",
		Writer:         newG3ResponseWriter(),
	})
	var gwErr *AntigravityGatewayError
	require.ErrorAs(t, err, &gwErr)
	require.Equal(t, http.StatusForbidden, gwErr.Status)
	require.Equal(t, MarketCapRequiredType, gwErr.Type)

	// 2. Seller ask above buyer cap -> 503 MARKET_NO_SELLER_UNDER_CAP
	err = svc.HandleStreamGenerateContent(context.Background(), &AntigravityStreamRequest{
		APIKey:         &APIKey{ID: 1, UserID: 88, GroupID: &tierID, Group: tier, MarketMaxRate: &capLow, User: &User{ID: 88, Status: StatusActive, Balance: 10}},
		User:           &User{ID: 88, Status: StatusActive, Balance: 10},
		GroupID:        tierID,
		RequestedModel: "gemini-2.5-pro",
		RawBody:        []byte(`{"model":"gemini-2.5-pro"}`),
		RequestID:      "req-above-cap",
		Writer:         newG3ResponseWriter(),
	})
	require.ErrorAs(t, err, &gwErr)
	require.Equal(t, http.StatusServiceUnavailable, gwErr.Status)
	require.Equal(t, MarketNoSellerUnderCapType, gwErr.Type)

	// 3. Owner self-use on hosted group whose account is shared -> 403 HOSTED_ACCOUNT_SHARED
	err = svc.HandleStreamGenerateContent(context.Background(), &AntigravityStreamRequest{
		APIKey:         &APIKey{ID: 2, UserID: ownerID, GroupID: &hostedID, Group: hosted, User: &User{ID: ownerID, Status: StatusActive, Balance: 10}},
		User:           &User{ID: ownerID, Status: StatusActive, Balance: 10},
		GroupID:        hostedID,
		RequestedModel: "gemini-2.5-pro",
		RawBody:        []byte(`{"model":"gemini-2.5-pro"}`),
		RequestID:      "req-hosted-shared",
		Writer:         newG3ResponseWriter(),
	})
	require.ErrorAs(t, err, &gwErr)
	require.Equal(t, http.StatusForbidden, gwErr.Status)
	require.Equal(t, HostedAccountSharedErrorType, gwErr.Type)

	// 4. RunModeSimple refuses buyer requests on market tier before upstream send.
	cfg.RunMode = config.RunModeSimple
	capHigh := decimal.RequireFromString("5.0")
	err = svc.HandleStreamGenerateContent(context.Background(), &AntigravityStreamRequest{
		APIKey:         &APIKey{ID: 1, UserID: 88, GroupID: &tierID, Group: tier, MarketMaxRate: &capHigh, User: &User{ID: 88, Status: StatusActive, Balance: 10}},
		User:           &User{ID: 88, Status: StatusActive, Balance: 10},
		GroupID:        tierID,
		RequestedModel: "gemini-2.5-pro",
		RawBody:        []byte(`{"model":"gemini-2.5-pro"}`),
		RequestID:      "req-simple-mode",
		Writer:         newG3ResponseWriter(),
	})
	require.Error(t, err)
	require.Zero(t, upstreamHits.Load(), "upstream must never be called for any rejected gate")
}

func TestAntigravityMarketControlRPC_AllowsListedOnMarketTierAndExcludesOnHosted(t *testing.T) {
	setAGYSwitchesForG3Test(t, domain.AntigravitySwitches{
		PlatformEnabled:    true,
		UserVisibleEnabled: true,
		SchedulingEnabled:  true,
		GatewayEnabled:     true,
	})

	var upstreamHits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"models":[{"name":"gemini-2.5-pro"}]}`)
	}))
	defer upstream.Close()

	tierID := int64(52)
	hostedID := int64(62)
	ownerID := int64(77)
	askRate := decimal.RequireFromString("0.9")

	listedAcc := makeMarkedAGYAccount(401, []int64{hostedID}, 1, "tok-seller")
	listedAcc.OwnerUserID = &ownerID
	listedAcc.MarketGroupIDs = []int64{tierID}
	listedAcc.MarketListing = &AccountMarketListing{GroupID: tierID, OwnerUserID: ownerID, Version: 1, AskRate: &askRate}

	repo := &marketAwareG3AccountRepo{g3AccountRepo: newG3AccountRepo(listedAcc)}
	cfg := &config.Config{
		Gateway: config.GatewayConfig{
			Scheduling: config.GatewaySchedulingConfig{DbFallbackEnabled: true},
		},
	}
	snap := NewSchedulerSnapshotService(newG3SchedulerCache(), nil, repo, &g3GroupRepo{}, cfg)
	svc := NewAntigravityGatewayService(
		repo, nil, nil, &g3UsageLogRepo{}, &g3UsageBillingRepo{}, nil, nil, nil,
		snap, NewConcurrencyService(newDualSlotCache()), newTestAGYMarketBilling(t),
		&BillingCacheService{}, &DeferredService{}, nil, newG3StickyStore(), nil, cfg,
	)
	svc.SetCloudCodeBaseURLForTest(upstream.URL)

	store := &fakeMarketStore{}
	rt := newTestMultiPlatformMarketRuntime(t, store, &MarketDispatchState{
		Enabled:            true,
		FreePricingEnabled: true,
		ListedAccountIDs:   []int64{401},
	})
	svc.SetMarketRuntime(rt)

	tier := &Group{ID: tierID, Platform: PlatformAntigravity, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard, RateMultiplier: 1.0, MarketTier: true, MarketPricing: MarketPricingAsk, Hydrated: true}
	hosted := &Group{ID: hostedID, Platform: PlatformAntigravity, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard, IsExclusive: true, HostedUsageEnabled: true, RateMultiplier: 0.1, Hydrated: true}

	// 1. Hosted owner group control RPC MUST NOT touch owner's listed account.
	_, err := svc.HandleControlRPC(context.Background(), &AntigravityControlRequest{
		APIKey:          &APIKey{ID: 1, UserID: ownerID, GroupID: &hostedID, Group: hosted},
		User:            &User{ID: ownerID, Status: StatusActive},
		GroupID:         hostedID,
		InboundEndpoint: AntigravityEndpointFetchAvailableModels,
		UpstreamPath:    AntigravityEndpointFetchAvailableModels,
		RawBody:         []byte(`{}`),
		DecodedBody:     []byte(`{}`),
	})
	require.Error(t, err)
	require.Zero(t, upstreamHits.Load())

	// 2. Market tier control RPC succeeds using active listed seller WITHOUT creating any market_admissions row.
	resp, err := svc.HandleControlRPC(context.Background(), &AntigravityControlRequest{
		APIKey:          &APIKey{ID: 2, UserID: 88, GroupID: &tierID, Group: tier},
		User:            &User{ID: 88, Status: StatusActive},
		GroupID:         tierID,
		InboundEndpoint: AntigravityEndpointFetchAvailableModels,
		UpstreamPath:    AntigravityEndpointFetchAvailableModels,
		RawBody:         []byte(`{}`),
		DecodedBody:     []byte(`{}`),
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, int32(1), upstreamHits.Load())
	require.Empty(t, store.inserted, "control RPC must never create a market_admissions row")
}
