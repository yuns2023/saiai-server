//go:build unit

package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

// applyUsageBilling (the only caller of applyResaleSettlement) must freeze the
// resale columns onto the usage log AND wire the buyer cost into the billing
// command, for wallet and hosted resale keys, without changing the owner's
// wallet charge. A normal key is unaffected.
func TestApplyUsageBillingWiresResaleBuyerCost(t *testing.T) {
	svc := newGatewayRecordUsageServiceForTest(&openAIRecordUsageLogRepoStub{}, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{})
	deps := svc.billingDeps()
	resale := mustDecimal(t, "0.3")

	walletGroup := &Group{ID: 1, RateMultiplier: 1, ModelRateMultipliers: map[string]float64{"claude-fable-*": 2.5}}
	hostedGroup := &Group{ID: 2, HostedUsageEnabled: true, IsExclusive: true, SubscriptionType: SubscriptionTypeStandard,
		Platform: PlatformAnthropic, RateMultiplier: 0.1, ModelRateMultipliers: map[string]float64{"claude-fable-*": 2.5}}

	// run settles one request and returns the frozen log + the captured command.
	run := func(group *Group, actualCost float64, metered *float64, priceMissing, resaleKey bool, reqID string) (*UsageLog, *UsageBillingCommand) {
		billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
		key := &APIKey{ID: 5, Quota: 100, RateLimit5h: 100, RateLimit1d: 100, RateLimit7d: 100, GroupID: &group.ID, Group: group}
		if resaleKey {
			r := resale
			key.ResaleRate = &r
		}
		usageLog := &UsageLog{APIKeyID: key.ID, RequestID: reqID, TotalCost: 1, ActualCost: actualCost}
		p := &postUsageBillingParams{
			Cost: &CostBreakdown{TotalCost: 1, ActualCost: actualCost}, User: &User{ID: 1}, APIKey: key, Account: &Account{ID: 1},
			BillingModel: "claude-fable-x", MeteredCost: metered, PriceMissing: priceMissing, APIKeyService: &openAIRecordUsageAPIKeyQuotaStub{},
		}
		_, err := applyUsageBilling(context.Background(), reqID, usageLog, p, deps, billingRepo)
		require.NoError(t, err)
		require.NotNil(t, billingRepo.lastCmd)
		return usageLog, billingRepo.lastCmd
	}

	// Wallet resale key: the owner ask/actual cost (0.03 vs 0.30) does not change
	// the buyer cost (1 x 2.5 x 0.3 = 0.75); the owner's wallet charge is the
	// actual cost, unchanged by resale.
	for i, actual := range []float64{0.03, 0.30} {
		log, cmd := run(walletGroup, actual, nil, false, true, "wallet-"+string(rune('a'+i)))
		require.InDelta(t, 0.3, floatOf(t, log.ResaleRate), 1e-9)
		require.InDelta(t, 0.75, floatOf(t, log.BuyerCost), 1e-9)
		require.InDelta(t, 0.75, cmd.APIKeyQuotaCost, 1e-9)
		require.InDelta(t, 0.75, cmd.APIKeyRateLimitCost, 1e-9)
		require.InDelta(t, actual, cmd.BalanceCost, 1e-9) // owner charge unchanged
	}

	// Hosted resale key: buyer cost is still 0.75 (uses TotalCost, not the
	// hosted metered/fee), key counters by buyer cost.
	metered := 1.0
	log, cmd := run(hostedGroup, 0.1, &metered, false, true, "hosted")
	require.InDelta(t, 0.75, floatOf(t, log.BuyerCost), 1e-9)
	require.InDelta(t, 0.75, cmd.APIKeyQuotaCost, 1e-9)
	require.InDelta(t, 0.75, cmd.APIKeyRateLimitCost, 1e-9)

	// PriceMissing: buyer_cost NULL, resale_rate still frozen, key costs zero.
	log, cmd = run(walletGroup, 0, nil, true, true, "missing")
	require.InDelta(t, 0.3, floatOf(t, log.ResaleRate), 1e-9)
	require.Nil(t, log.BuyerCost)
	require.Zero(t, cmd.APIKeyQuotaCost)
	require.Zero(t, cmd.APIKeyRateLimitCost)

	// Normal key: both columns nil; key counters use the normal cost (ActualCost).
	log, cmd = run(walletGroup, 0.42, nil, false, false, "normal")
	require.Nil(t, log.ResaleRate)
	require.Nil(t, log.BuyerCost)
	require.InDelta(t, 0.42, cmd.APIKeyQuotaCost, 1e-9)
	require.InDelta(t, 0.42, cmd.APIKeyRateLimitCost, 1e-9)
}

func floatOf(t *testing.T, v *float64) float64 {
	t.Helper()
	require.NotNil(t, v)
	return *v
}
