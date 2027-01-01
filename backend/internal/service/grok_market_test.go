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
	"github.com/Wei-Shaw/sub2api/internal/pkg/grok"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

type marketAwareGrokAccountRepo struct {
	*grokTestAccountRepo
}

func (r *marketAwareGrokAccountRepo) ListSchedulableByGroupIDAndPlatform(_ context.Context, groupID int64, platform string) ([]Account, error) {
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

func TestGrokMarketAskInferenceStreamingAndNonStreamingAdmitsAndSettlesAtLockedAsk(t *testing.T) {
	setGrokSwitchesForGatewayTest(t, domain.GrokSwitches{
		PlatformEnabled:    true,
		UserVisibleEnabled: true,
		SchedulingEnabled:  true,
		GatewayEnabled:     true,
	})

	for _, tc := range []struct {
		name            string
		endpointKind    grok.EndpointKind
		inboundEndpoint string
		upstreamPath    string
		stream          bool
	}{
		{"responses_sse", grok.EndpointResponses, grok.EndpointPathResponses, grok.PathResponses, true},
		{"chat_completions_json", grok.EndpointChatCompletions, grok.EndpointPathChatCompletions, grok.PathChatCompletions, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var upstreamAuth string
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				upstreamAuth = r.Header.Get("Authorization")
				if tc.stream {
					w.Header().Set("Content-Type", "text/event-stream")
					w.WriteHeader(http.StatusOK)
					_, _ = io.WriteString(w, "event: response.completed\n"+
						"data: {\"type\":\"response.completed\",\"response\":{\"model\":\"grok-4.7\",\"usage\":{\"input_tokens\":1000,\"output_tokens\":200}}}\n\n")
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, `{"id":"chatcmpl-1","model":"grok-4.7","choices":[{"index":0,"message":{"role":"assistant","content":"hi"}}],"usage":{"prompt_tokens":1000,"completion_tokens":200}}`)
			}))
			defer upstream.Close()

			tierID := int64(70)
			owner1, owner2 := int64(71), int64(72)
			buyerID := int64(88)
			askExpensive := decimal.RequireFromString("1.5")
			askCheap := decimal.RequireFromString("0.75")
			capRate := decimal.RequireFromString("1.0")

			expensiveAcc := makeMarkedGrokAccount(501, []int64{10}, 1, "tok-grok-expensive")
			expensiveAcc.OwnerUserID = &owner1
			expensiveAcc.MarketGroupIDs = []int64{tierID}
			expensiveAcc.MarketListing = &AccountMarketListing{GroupID: tierID, OwnerUserID: owner1, Version: 1, AskRate: &askExpensive}

			cheapAcc := makeMarkedGrokAccount(502, []int64{11}, 1, "tok-grok-cheap")
			cheapAcc.OwnerUserID = &owner2
			cheapAcc.MarketGroupIDs = []int64{tierID}
			cheapAcc.MarketListing = &AccountMarketListing{GroupID: tierID, OwnerUserID: owner2, Version: 2, AskRate: &askCheap}

			repo := &marketAwareGrokAccountRepo{grokTestAccountRepo: newGrokTestAccountRepo(expensiveAcc, cheapAcc)}
			usageRepo := &grokCaptureUsageRepo{}
			billingRepo := &grokCaptureBillingRepo{}
			cfg := &config.Config{
				Gateway: config.GatewayConfig{
					Scheduling: config.GatewaySchedulingConfig{DbFallbackEnabled: true},
				},
			}
			slots := newDualSlotCache()
			snap := NewSchedulerSnapshotService(newG3SchedulerCache(), nil, repo, &g3GroupRepo{}, cfg)
			svc := NewGrokGatewayService(
				repo, nil, nil, usageRepo, billingRepo, nil, nil, nil,
				snap, NewConcurrencyService(slots), newTestGrokPricingBilling(t),
				&BillingCacheService{}, &DeferredService{}, nil, newGrokMemStickyStore(), NewGrokControlCache(), nil, cfg,
			)
			svc.SetChatProxyBaseURLForTest(upstream.URL)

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
						GroupPlatform:      PlatformGrok,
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
				ListedAccountIDs:   []int64{501, 502},
				ListedQuotes: []MarketListedQuote{
					{AccountID: 501, GroupID: tierID, AskRate: &askExpensive},
					{AccountID: 502, GroupID: tierID, AskRate: &askCheap},
				},
			})
			svc.SetMarketRuntime(rt)

			tier := &Group{
				ID:               tierID,
				Platform:         PlatformGrok,
				Status:           StatusActive,
				SubscriptionType: SubscriptionTypeStandard,
				RateMultiplier:   1.0,
				MarketTier:       true,
				MarketPricing:    MarketPricingAsk,
				Hydrated:         true,
			}
			apiKey := &APIKey{
				ID:            902,
				UserID:        buyerID,
				GroupID:       &tierID,
				Group:         tier,
				MarketMaxRate: &capRate,
				User:          &User{ID: buyerID, Status: StatusActive, Balance: 50},
			}

			body := `{"model":"grok-4.7","stream":false,"messages":[{"role":"user","content":"hi"}]}`
			if tc.stream {
				body = `{"model":"grok-4.7","stream":true,"input":"hi"}`
			}
			rec := httptest.NewRecorder()
			err := svc.HandleInference(context.Background(), &GrokInferenceRequest{
				EndpointKind:    tc.endpointKind,
				InboundEndpoint: tc.inboundEndpoint,
				UpstreamPath:    tc.upstreamPath,
				APIKey:          apiKey,
				User:            apiKey.User,
				GroupID:         tierID,
				RequestedModel:  "grok-4.7",
				RawBody:         []byte(body),
				RequestID:       "grok-mkt-" + tc.name,
				Writer:          rec,
			})
			require.NoError(t, err)
			require.Equal(t, http.StatusOK, rec.Code)
			require.Equal(t, "Bearer tok-grok-cheap", upstreamAuth)
			require.GreaterOrEqual(t, slots.buyerAcquires, 1, "buyer requests must acquire dual buyer slot")

			require.Len(t, store.inserted, 1)
			require.Equal(t, int64(502), store.inserted[0].AccountID)
			require.Equal(t, MarketPricingAsk, store.inserted[0].PricingMode)
			require.True(t, store.inserted[0].AskRate.Equal(askCheap))

			require.Len(t, billingRepo.cmds, 1)
			cmd := billingRepo.cmds[0]
			require.True(t, cmd.MarketPath)
			require.NotNil(t, cmd.Settlement)
			require.NotNil(t, cmd.Settlement.Market)
			require.Equal(t, store.inserted[0].ID, cmd.Settlement.Market.AdmissionID)
			require.Equal(t, MarketBillingRequestID(store.inserted[0].RequestRef), cmd.RequestID)
			require.NotNil(t, cmd.Settlement.MarketQuote)
			require.Equal(t, MarketPricingAsk, cmd.Settlement.MarketQuote.Mode)

			lastLog := usageRepo.last()
			require.NotNil(t, lastLog)
			require.InDelta(t, 0.75, lastLog.RateMultiplier, 1e-9)
			require.NotNil(t, lastLog.MarketPricingMode)
			require.Equal(t, MarketPricingAsk, *lastLog.MarketPricingMode)
		})
	}
}

func TestGrokMarketAskGatesHostedExclusivityAndControl(t *testing.T) {
	setGrokSwitchesForGatewayTest(t, domain.GrokSwitches{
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
		_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"grok-4.7"}]}`)
	}))
	defer upstream.Close()

	tierID := int64(71)
	hostedID := int64(81)
	ownerID := int64(77)
	askHigh := decimal.RequireFromString("2.0")
	capLow := decimal.RequireFromString("1.0")

	listedAcc := makeMarkedGrokAccount(601, []int64{hostedID}, 1, "tok-grok-listed")
	listedAcc.OwnerUserID = &ownerID
	listedAcc.MarketGroupIDs = []int64{tierID}
	listedAcc.MarketListing = &AccountMarketListing{GroupID: tierID, OwnerUserID: ownerID, Version: 1, AskRate: &askHigh}

	repo := &marketAwareGrokAccountRepo{grokTestAccountRepo: newGrokTestAccountRepo(listedAcc)}
	cfg := &config.Config{
		Gateway: config.GatewayConfig{
			Scheduling: config.GatewaySchedulingConfig{DbFallbackEnabled: true},
		},
	}
	snap := NewSchedulerSnapshotService(newG3SchedulerCache(), nil, repo, &g3GroupRepo{}, cfg)
	svc := NewGrokGatewayService(
		repo, nil, nil, &grokCaptureUsageRepo{}, &grokCaptureBillingRepo{}, nil, nil, nil,
		snap, NewConcurrencyService(newDualSlotCache()), newTestGrokPricingBilling(t),
		&BillingCacheService{}, &DeferredService{}, nil, newGrokMemStickyStore(), NewGrokControlCache(), nil, cfg,
	)
	svc.SetChatProxyBaseURLForTest(upstream.URL)

	store := &fakeMarketStore{sharedTotal: 1, shared: []int64{601}}
	rt := newTestMultiPlatformMarketRuntime(t, store, &MarketDispatchState{
		Enabled:            true,
		FreePricingEnabled: true,
		ListedAccountIDs:   []int64{601},
		ListedQuotes:       []MarketListedQuote{{AccountID: 601, GroupID: tierID, AskRate: &askHigh}},
		FullySharedGroups:  map[int64]int64{hostedID: ownerID},
	})
	svc.SetMarketRuntime(rt)

	tier := &Group{ID: tierID, Platform: PlatformGrok, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard, RateMultiplier: 1.0, MarketTier: true, MarketPricing: MarketPricingAsk, Hydrated: true}
	hosted := &Group{ID: hostedID, Platform: PlatformGrok, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard, IsExclusive: true, HostedUsageEnabled: true, RateMultiplier: 0.1, Hydrated: true}

	// 1. Missing cap -> 403 MARKET_CAP_REQUIRED
	err := svc.HandleInference(context.Background(), &GrokInferenceRequest{
		EndpointKind:   grok.EndpointResponses,
		UpstreamPath:   grok.PathResponses,
		APIKey:         &APIKey{ID: 1, UserID: 88, GroupID: &tierID, Group: tier, User: &User{ID: 88, Status: StatusActive, Balance: 10}},
		User:           &User{ID: 88, Status: StatusActive, Balance: 10},
		GroupID:        tierID,
		RequestedModel: "grok-4.7",
		RawBody:        []byte(`{"model":"grok-4.7"}`),
		RequestID:      "grok-no-cap",
		Writer:         httptest.NewRecorder(),
	})
	var gwErr *GrokGatewayError
	require.ErrorAs(t, err, &gwErr)
	require.Equal(t, http.StatusForbidden, gwErr.Status)
	require.Equal(t, MarketCapRequiredType, gwErr.Type)

	// 2. Seller ask above cap -> 503 MARKET_NO_SELLER_UNDER_CAP
	err = svc.HandleInference(context.Background(), &GrokInferenceRequest{
		EndpointKind:   grok.EndpointResponses,
		UpstreamPath:   grok.PathResponses,
		APIKey:         &APIKey{ID: 1, UserID: 88, GroupID: &tierID, Group: tier, MarketMaxRate: &capLow, User: &User{ID: 88, Status: StatusActive, Balance: 10}},
		User:           &User{ID: 88, Status: StatusActive, Balance: 10},
		GroupID:        tierID,
		RequestedModel: "grok-4.7",
		RawBody:        []byte(`{"model":"grok-4.7"}`),
		RequestID:      "grok-above-cap",
		Writer:         httptest.NewRecorder(),
	})
	require.ErrorAs(t, err, &gwErr)
	require.Equal(t, http.StatusServiceUnavailable, gwErr.Status)
	require.Equal(t, MarketNoSellerUnderCapType, gwErr.Type)

	// 3. Hosted owner exclusivity -> 403 HOSTED_ACCOUNT_SHARED
	err = svc.HandleInference(context.Background(), &GrokInferenceRequest{
		EndpointKind:   grok.EndpointResponses,
		UpstreamPath:   grok.PathResponses,
		APIKey:         &APIKey{ID: 2, UserID: ownerID, GroupID: &hostedID, Group: hosted, User: &User{ID: ownerID, Status: StatusActive, Balance: 10}},
		User:           &User{ID: ownerID, Status: StatusActive, Balance: 10},
		GroupID:        hostedID,
		RequestedModel: "grok-4.7",
		RawBody:        []byte(`{"model":"grok-4.7"}`),
		RequestID:      "grok-hosted-shared",
		Writer:         httptest.NewRecorder(),
	})
	require.ErrorAs(t, err, &gwErr)
	require.Equal(t, http.StatusForbidden, gwErr.Status)
	require.Equal(t, HostedAccountSharedErrorType, gwErr.Type)

	// 4. Hosted control GET must NOT touch listed account.
	_, err = svc.HandleControl(context.Background(), &GrokControlRequest{
		APIKey:          &APIKey{ID: 2, UserID: ownerID, GroupID: &hostedID, Group: hosted},
		User:            &User{ID: ownerID, Status: StatusActive},
		GroupID:         hostedID,
		InboundEndpoint: grok.EndpointPathModels,
		UpstreamPath:    grok.PathModels,
	})
	require.Error(t, err)
	require.Zero(t, upstreamHits.Load())

	// 5. Market tier control GET succeeds via listed seller WITHOUT creating any market_admissions row.
	resp, err := svc.HandleControl(context.Background(), &GrokControlRequest{
		APIKey:          &APIKey{ID: 1, UserID: 88, GroupID: &tierID, Group: tier},
		User:            &User{ID: 88, Status: StatusActive},
		GroupID:         tierID,
		InboundEndpoint: grok.EndpointPathModels,
		UpstreamPath:    grok.PathModels,
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, int32(1), upstreamHits.Load())
	require.Empty(t, store.inserted)
}
