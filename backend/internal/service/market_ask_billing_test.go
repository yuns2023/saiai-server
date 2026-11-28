//go:build unit

package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

// Free pricing billing: the locked ask is the group rate factor; every other
// factor (token classes incl. cache, long context, model rate, discount,
// account cost) is unchanged.

const askSampleModel = "claude-ask-sample"

// askSampleBilling prices askSampleModel so that the sample request below
// costs exactly 10 at the standard price, with cache tokens and the
// long-context unit price applied:
// input 1M × 2e-6 (1e-6 × 2) + output 2M × 3e-6 (2e-6 × 1.5) +
// cache read 10M × 2e-7 (1e-7 × 2) = 2 + 6 + 2 = 10.
func askSampleBilling(t *testing.T) *BillingService {
	t.Helper()
	cfg := &config.Config{}
	cfg.Pricing.DataDir, cfg.Pricing.UpdateIntervalHours = t.TempDir(), 24
	require.NoError(t, os.WriteFile(filepath.Join(cfg.Pricing.DataDir, "model_pricing.json"), []byte(`{"`+askSampleModel+`":{
		"input_cost_per_token":0.000001,"output_cost_per_token":0.000002,
		"cache_read_input_token_cost":0.0000001,"cache_creation_input_token_cost":0.00000125,
		"long_context_input_token_threshold":100,"long_context_input_cost_multiplier":2,"long_context_output_cost_multiplier":1.5,
		"long_context_cache_read_cost_multiplier":2,"long_context_cache_creation_cost_multiplier":2,
		"litellm_provider":"anthropic","mode":"chat"}}`), 0o600))
	pricing := NewPricingService(cfg, nil)
	require.NoError(t, pricing.Initialize())
	t.Cleanup(pricing.Stop)
	return NewBillingService(cfg, pricing)
}

func askSampleResult() *ForwardResult {
	return &ForwardResult{RequestID: "msg_ask_sample", Model: askSampleModel, Duration: time.Second,
		Usage: ClaudeUsage{InputTokens: 1_000_000, OutputTokens: 2_000_000, CacheReadInputTokens: 10_000_000}}
}

func askSampleProof() *MarketSettlementProof {
	return &MarketSettlementProof{AdmissionID: 77, AttemptID: "att-77", RequestRef: "client-req-ask", AccountID: 1, GroupID: askTierID,
		BuyerUserID: mktBuyer, APIKeyID: askKeyID}
}

// askSampleGroup is the priced ask tier of the sample (model rate 2).
func askSampleGroup() *Group {
	group := askTierGroup()
	group.RateMultiplier = 1.7 // never used for an ask sale
	group.ModelRateMultipliers = map[string]float64{askSampleModel: 2}
	return group
}

func askSampleInput(quote *MarketQuote) *RecordUsageInput {
	group := askSampleGroup()
	gid := askTierID
	discount := 0.8
	return &RecordUsageInput{
		Result:           askSampleResult(),
		APIKey:           &APIKey{ID: askKeyID, UserID: mktBuyer, GroupID: &gid, Group: group, MarketMaxRate: fpDec("0.3"), Quota: 100, RateLimit5h: 50},
		User:             &User{ID: mktBuyer, PaygDiscountMultiplier: &discount, PaygDiscountOverrideEnabled: true},
		Account:          &Account{ID: 1, Platform: PlatformAnthropic, Type: AccountTypeSetupToken},
		APIKeyService:    &openAIRecordUsageAPIKeyQuotaStub{},
		MarketPath:       true,
		Market:           askSampleProof(),
		MarketQuote:      quote,
		BillingRequestID: "client:client-req-ask",
		MarketPrice:      &MarketPriceSnapshot{Model: askSampleModel, PricingMode: MarketPricingAsk, AskRate: fpDec("0.3"), CapRate: fpDec("0.3")},
	}
}

func newAskBillingService(t *testing.T) (*GatewayService, *openAIRecordUsageLogRepoStub, *openAIRecordUsageBillingRepoStub) {
	t.Helper()
	usageRepo := &openAIRecordUsageLogRepoStub{}
	billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
	svc := newGatewayRecordUsageServiceWithBillingRepoForTest(usageRepo, billingRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{})
	svc.billingService = askSampleBilling(t)
	return svc, usageRepo, billingRepo
}

// The reconciliation sample of the design: standard cost 10 (cache tokens
// and the long-context unit price included), ask = cap = 0.30, model rate
// 2, discount 0.80 → charged 4.80; cut 0.20 → owner 3.84, platform 0.96;
// self purchase → owner 0. rate_multiplier is the ask, model rate and
// discount stay separate, the account cost is TotalCost.
func TestMarketAskBillingReconciliationSample(t *testing.T) {
	svc, usageRepo, billingRepo := newAskBillingService(t)
	quote := &MarketQuote{Mode: MarketPricingAsk, Ask: fpDec("0.30"), Cap: fpDec("0.30")}
	require.NoError(t, svc.RecordUsage(context.Background(), askSampleInput(quote)))

	log := usageRepo.lastLog
	require.NotNil(t, log)
	require.InDelta(t, 10, log.TotalCost, 1e-9, "standard cost incl. cache and long context")
	require.InDelta(t, 4.8, log.ActualCost, 1e-9)
	require.InDelta(t, 0.3, log.RateMultiplier, 1e-12, "rate_multiplier = the locked ask")
	require.InDelta(t, 2, *log.ModelRateMultiplier, 1e-12)
	require.InDelta(t, 0.8, *log.UserPaygDiscountMultiplier, 1e-12)
	require.NotNil(t, log.MarketPricingMode)
	require.Equal(t, MarketPricingAsk, *log.MarketPricingMode)
	require.NotNil(t, log.PricingSnapshot)
	require.NotNil(t, log.PricingSnapshot.LongContext)
	require.True(t, log.PricingSnapshot.LongContext.Applied, "long-context unit price applied")

	cmd := billingRepo.lastCmd
	require.NotNil(t, cmd)
	require.InDelta(t, 4.8, cmd.BalanceCost, 1e-9, "balance charge at the ask")
	require.InDelta(t, 4.8, cmd.APIKeyQuotaCost, 1e-9, "key quota at the ask")
	require.InDelta(t, 4.8, cmd.APIKeyRateLimitCost, 1e-9, "rate-limit counters at the ask")
	require.True(t, cmd.Settlement.MarketQuote.Equal(quote), "the settlement checks the quote against the admission")
	require.InDelta(t, 10, cmd.Settlement.StandardCost, 1e-9)

	charged := decimal.NewFromFloat(cmd.BalanceCost).Round(10)
	split, err := ComputeSharedSaleSplit(charged, decimal.RequireFromString("0.2"), false, true)
	require.NoError(t, err)
	require.Equal(t, "4.8", split.Charged.String())
	require.Equal(t, "3.84", split.OwnerEarning.String())
	require.Equal(t, "0.96", split.PlatformAmount.String())
	self, err := ComputeSharedSaleSplit(charged, decimal.RequireFromString("0.2"), true, true)
	require.NoError(t, err)
	require.True(t, self.OwnerEarning.IsZero())
	require.Equal(t, "4.8", self.PlatformAmount.String())

	// The admission-time audit carries the quote.
	audit := MarketPriceAuditFrom(cmd.Settlement.MarketPrice)
	require.Equal(t, MarketPricingAsk, audit.PricingMode)
	require.Equal(t, "0.3", *audit.AskRate)
	require.Equal(t, "0.3", *audit.CapRate)
}

// A fixed-tier market sale and a non-market sale keep their price exactly.
func TestMarketAskBillingLeavesOtherSalesUnchanged(t *testing.T) {
	svc, usageRepo, billingRepo := newAskBillingService(t)
	in := askSampleInput(&MarketQuote{Mode: MarketPricingFixed})
	in.APIKey.Group.MarketPricing = MarketPricingFixed
	in.MarketPrice = nil
	require.NoError(t, svc.RecordUsage(context.Background(), in))
	require.InDelta(t, 1.7, usageRepo.lastLog.RateMultiplier, 1e-12, "fixed tier: the group rate")
	require.InDelta(t, 10*1.7*2*0.8, billingRepo.lastCmd.BalanceCost, 1e-9)
	require.Equal(t, MarketPricingFixed, *usageRepo.lastLog.MarketPricingMode)

	// A fixed-tier market copy without a frozen quote: billed exactly as
	// before, without any read (the settlement still requires a fixed row).
	store := &fakeMarketStore{byIDErr: errors.New("db down")}
	svc.market = NewMarketRuntime(store)
	noQuote := askSampleInput(nil)
	noQuote.APIKey.Group.MarketPricing = MarketPricingFixed
	noQuote.MarketPrice = nil
	require.NoError(t, svc.RecordUsage(context.Background(), noQuote))
	require.Zero(t, store.byIDReads)
	require.InDelta(t, 10*1.7*2*0.8, billingRepo.lastCmd.BalanceCost, 1e-9)
	require.False(t, billingRepo.lastCmd.Settlement.MarketQuote.IsAsk())

	plain := askSampleInput(nil)
	plain.MarketPath, plain.Market, plain.BillingRequestID, plain.MarketPrice = false, nil, "", nil
	plain.APIKey.Group.MarketPricing = MarketPricingFixed
	require.NoError(t, svc.RecordUsage(context.Background(), plain))
	require.Nil(t, usageRepo.lastLog.MarketPricingMode, "non-market rows: NULL")
	require.InDelta(t, 1.7, usageRepo.lastLog.RateMultiplier, 1e-12)
	require.Nil(t, billingRepo.lastCmd.Settlement.MarketQuote)
}

// A worker copy without the frozen quote recovers it from the admission row
// by proof before any amount (so the fingerprint and the dedupe claim
// follow the locked ask); a failed recovery bills nothing.
func TestMarketAskQuoteRecoveryBeforeClaim(t *testing.T) {
	svc, usageRepo, billingRepo := newAskBillingService(t)
	store := &fakeMarketStore{byID: map[int64]*MarketAdmission{77: {ID: 77, AttemptID: "att-77", RequestRef: "client-req-ask", AccountID: 1,
		GroupID: askTierID, OwnerUserID: mktOwner, BuyerUserID: mktBuyer, APIKeyID: askKeyID,
		PricingMode: MarketPricingAsk, AskRate: fpDec("0.3"), CapRate: fpDec("0.35")}}}
	svc.market = NewMarketRuntime(store)
	groups := &mockGroupRepoForGateway{groups: map[int64]*Group{askTierID: askSampleGroup()}}
	svc.groupRepo = groups
	require.NoError(t, svc.RecordUsage(context.Background(), askSampleInput(nil)))
	require.Equal(t, 1, store.byIDReads)
	require.Zero(t, groups.getByIDLiteCalls, "the copy carries the priced group: no reload")
	require.InDelta(t, 4.8, billingRepo.lastCmd.BalanceCost, 1e-9)
	require.Equal(t, "0.35", billingRepo.lastCmd.Settlement.MarketQuote.Cap.String())
	require.Equal(t, "0.35", billingRepo.lastCmd.Settlement.MarketPrice.CapRate.String(),
		"the audit carries the quote the charge used, not a separate copy")
	recovered := billingRepo.lastCmd.RequestFingerprint

	// Same request with the frozen copy: identical command (replays dedupe).
	require.NoError(t, svc.RecordUsage(context.Background(), askSampleInput(&MarketQuote{Mode: MarketPricingAsk, Ask: fpDec("0.3"), Cap: fpDec("0.35")})))
	require.Equal(t, recovered, billingRepo.lastCmd.RequestFingerprint, "the amount fingerprint follows the locked ask either way")
	require.Equal(t, 1, store.byIDReads, "a frozen quote needs no read")

	// An unknown copy (empty quote object, or nil on a group whose pricing
	// is not confirmed) is recovered from the row and the normalized quote
	// is billed, never the caller's object.
	reads := store.byIDReads
	empty := askSampleInput(&MarketQuote{})
	require.NoError(t, svc.RecordUsage(context.Background(), empty))
	require.Equal(t, reads+1, store.byIDReads)
	require.InDelta(t, 4.8, billingRepo.lastCmd.BalanceCost, 1e-9)
	require.True(t, billingRepo.lastCmd.Settlement.MarketQuote.IsAsk())
	require.Equal(t, "0.35", billingRepo.lastCmd.Settlement.MarketQuote.Cap.String())
	incomplete := askSampleInput(&MarketQuote{Mode: MarketPricingAsk, Ask: fpDec("0.3")})
	require.NoError(t, svc.RecordUsage(context.Background(), incomplete))
	require.Equal(t, reads+2, store.byIDReads, "an incomplete ask quote is unknown")
	// A copy without the priced group (or with another one) reloads the
	// proof's group before any amount: the same 4.80 and the same amount
	// fingerprint as the complete copy.
	noGroup := askSampleInput(nil)
	noGroup.APIKey.Group = nil
	require.NoError(t, svc.RecordUsage(context.Background(), noGroup))
	require.Equal(t, reads+3, store.byIDReads, "nil quote + unknown group: recovered")
	require.Equal(t, 1, groups.getByIDLiteCalls)
	require.True(t, billingRepo.lastCmd.Settlement.MarketQuote.IsAsk())
	require.InDelta(t, 4.8, billingRepo.lastCmd.BalanceCost, 1e-9, "the priced group's model rate 2 applies")
	require.Equal(t, recovered, billingRepo.lastCmd.RequestFingerprint)
	otherGroup := askSampleInput(&MarketQuote{Mode: MarketPricingAsk, Ask: fpDec("0.3"), Cap: fpDec("0.35")})
	otherGroup.APIKey.Group = &Group{ID: 41, Platform: PlatformAnthropic, RateMultiplier: 9, Hydrated: true}
	require.NoError(t, svc.RecordUsage(context.Background(), otherGroup))
	require.Equal(t, 2, groups.getByIDLiteCalls)
	require.InDelta(t, 4.8, billingRepo.lastCmd.BalanceCost, 1e-9)
	require.Equal(t, recovered, billingRepo.lastCmd.RequestFingerprint)
	require.Equal(t, askTierID, *billingRepo.lastCmd.Settlement.GroupID, "priced in the proof's group")
	unknownPricing := askSampleInput(nil)
	unknownPricing.APIKey.Group.MarketPricing = ""
	require.NoError(t, svc.RecordUsage(context.Background(), unknownPricing))
	require.Equal(t, reads+4, store.byIDReads, "a group without a confirmed pricing is not assumed fixed")

	// The same empty object on a fixed admission row: billed once at the
	// ordinary price (recovered as fixed).
	store.byID[78] = &MarketAdmission{ID: 78, AttemptID: "att-78", RequestRef: "client-req-ask", AccountID: 1, GroupID: askTierID,
		OwnerUserID: mktOwner, BuyerUserID: mktBuyer, APIKeyID: askKeyID, PricingMode: MarketPricingFixed}
	fixedRow := askSampleInput(&MarketQuote{})
	fixedRow.Market.AdmissionID, fixedRow.Market.AttemptID = 78, "att-78"
	fixedRow.APIKey.Group.MarketPricing = MarketPricingFixed
	fixedRow.MarketPrice = nil
	calls := billingRepo.calls
	require.NoError(t, svc.RecordUsage(context.Background(), fixedRow))
	require.Equal(t, calls+1, billingRepo.calls)
	require.False(t, billingRepo.lastCmd.Settlement.MarketQuote.IsAsk())
	require.InDelta(t, 10*1.7*2*0.8, billingRepo.lastCmd.BalanceCost, 1e-9)

	before := marketQuoteRecoveryFailures.Load()
	for name, setup := range map[string]func(){
		"db error":          func() { store.byIDErr = errors.New("db down") },
		"admission missing": func() { store.byIDErr = nil; store.byID = map[int64]*MarketAdmission{} },
		"identity mismatch": func() {
			store.byID = map[int64]*MarketAdmission{77: {ID: 77, AttemptID: "other", RequestRef: "client-req-ask", AccountID: 1, GroupID: askTierID,
				BuyerUserID: mktBuyer, APIKeyID: askKeyID, PricingMode: MarketPricingAsk, AskRate: fpDec("0.3"), CapRate: fpDec("0.3")}}
		},
		"incomplete quote": func() {
			store.byID = map[int64]*MarketAdmission{77: {ID: 77, AttemptID: "att-77", RequestRef: "client-req-ask", AccountID: 1, GroupID: askTierID,
				BuyerUserID: mktBuyer, APIKeyID: askKeyID, PricingMode: MarketPricingAsk, AskRate: fpDec("0.3")}}
		},
	} {
		setup()
		calls, logs := billingRepo.calls, usageRepo.calls
		err := svc.RecordUsage(context.Background(), askSampleInput(nil))
		require.ErrorIs(t, err, errMarketQuoteRecovery, name)
		require.Equal(t, calls, billingRepo.calls, "%s: no claim, no charge", name)
		require.Equal(t, logs, usageRepo.calls, "%s: no zero-amount usage row", name)
	}
	require.Equal(t, before+4, marketQuoteRecoveryFailures.Load(), "counted at the lookup")
	require.Equal(t, before+4, GetUsageSettlementMetricsSnapshot().MarketQuoteRecoveryFailed)

	// The priced group cannot be reloaded: a failed recovery, nothing billed.
	svc.groupRepo = &mockGroupRepoForGateway{groups: map[int64]*Group{}}
	calls, logs := billingRepo.calls, usageRepo.calls
	lost := askSampleInput(&MarketQuote{Mode: MarketPricingAsk, Ask: fpDec("0.3"), Cap: fpDec("0.35")})
	lost.APIKey.Group = nil
	require.ErrorIs(t, svc.RecordUsage(context.Background(), lost), errMarketQuoteRecovery)
	require.Equal(t, calls, billingRepo.calls)
	require.Equal(t, logs, usageRepo.calls)
	require.Equal(t, before+5, marketQuoteRecoveryFailures.Load())
}

// The baseline is written only after the settlement applied, for ask sales
// with an ownership token; a replay or a failed charge writes nothing.
func TestMarketAskBaselineWrittenAfterSettlement(t *testing.T) {
	svc, _, billingRepo := newAskBillingService(t)
	cache := &askBaselineCache{}
	svc.cache = cache
	quote := &MarketQuote{Mode: MarketPricingAsk, Ask: fpDec("0.3"), Cap: fpDec("0.3")}
	in := askSampleInput(quote)
	in.MarketBaseline = &MarketAskBaselineInput{GroupID: askTierID, SessionHash: "sess-1", OwnershipToken: "1:tok"}
	require.NoError(t, svc.RecordUsage(context.Background(), in))
	require.Len(t, cache.writes, 1)
	require.Equal(t, MarketAskBaseline{AccountID: 1, OwnershipToken: "1:tok", AdmissionID: 77, Ask: decimal.RequireFromString("0.3")}, cache.writes[0])

	billingRepo.result = &UsageBillingApplyResult{Applied: false}
	require.NoError(t, svc.RecordUsage(context.Background(), askSampleInput(quote)))
	in = askSampleInput(quote)
	in.MarketBaseline = &MarketAskBaselineInput{GroupID: askTierID, SessionHash: "sess-1", OwnershipToken: "1:tok"}
	require.NoError(t, svc.RecordUsage(context.Background(), in))
	require.Len(t, cache.writes, 1, "a replay writes no baseline")

	billingRepo.result, billingRepo.err = nil, errors.New("apply failed")
	require.Error(t, svc.RecordUsage(context.Background(), in))
	require.Len(t, cache.writes, 1, "a failed charge writes no baseline")

	billingRepo.result, billingRepo.err = &UsageBillingApplyResult{Applied: true}, nil
	in.MarketBaseline.OwnershipToken = ""
	require.NoError(t, svc.RecordUsage(context.Background(), in))
	require.Len(t, cache.writes, 1, "no ownership token: nothing to anchor the baseline")
}
