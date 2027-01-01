//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestMultiPlatformMarketValidationAndEligibility(t *testing.T) {
	// Supported platforms
	askPlan := "pro"
	askMin := decimal.RequireFromString("0.1")
	askMax := decimal.RequireFromString("2.0")
	askStep := decimal.RequireFromString("0.05")
	for _, p := range []string{PlatformAnthropic, PlatformOpenAI, PlatformAntigravity, PlatformGrok} {
		require.True(t, IsMarketSupportedPlatform(p), p)
		gFixed := &Group{Platform: p, SubscriptionType: SubscriptionTypeStandard, RateMultiplier: 1.0, MarketTier: true}
		require.NoError(t, gFixed.ValidateMarketTier(), "fixed %s", p)
		gAsk := &Group{
			Platform:         p,
			SubscriptionType: SubscriptionTypeStandard,
			RateMultiplier:   1.0,
			MarketTier:       true,
			MarketPlan:       &askPlan,
			MarketPricing:    MarketPricingAsk,
			MarketAskMin:     &askMin,
			MarketAskMax:     &askMax,
			MarketAskStep:    &askStep,
		}
		require.NoError(t, gAsk.ValidateMarketTier(), "ask %s", p)
	}
	for _, p := range []string{PlatformGemini, "", "unknown"} {
		require.False(t, IsMarketSupportedPlatform(p), p)
		g := &Group{Platform: p, SubscriptionType: SubscriptionTypeStandard, RateMultiplier: 1.0, MarketTier: true}
		require.ErrorIs(t, g.ValidateMarketTier(), ErrMarketTierInvalid, p)
	}

	// OpenAI OAuth eligibility: allows max_sessions > 0 (live Codex accounts carry max_sessions: 10).
	openAIOAuth := &Account{
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Extra:    map[string]any{"max_sessions": 10},
	}
	require.Empty(t, MarketAccountIneligibleReason(openAIOAuth))

	// OpenAI non-OAuth rejected with MarketReasonNotOAuth.
	openAIAPIKey := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	require.Equal(t, MarketReasonNotOAuth, MarketAccountIneligibleReason(openAIAPIKey))
	openAISetup := &Account{Platform: PlatformOpenAI, Type: AccountTypeSetupToken}
	require.Equal(t, MarketReasonNotOAuth, MarketAccountIneligibleReason(openAISetup))

	// Antigravity: requires OAuth + agy_v2 marker.
	agyMarked := &Account{
		Platform:    PlatformAntigravity,
		Type:        AccountTypeOAuth,
		Credentials: map[string]any{AntigravityAccountMarkerKey: true},
	}
	require.Empty(t, MarketAccountIneligibleReason(agyMarked))
	agyUnmarked := &Account{
		Platform:    PlatformAntigravity,
		Type:        AccountTypeOAuth,
		Credentials: map[string]any{"access_token": "tok"},
	}
	require.Equal(t, MarketReasonMissingPlatformMark, MarketAccountIneligibleReason(agyUnmarked))
	agyNonOAuth := &Account{
		Platform:    PlatformAntigravity,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{AntigravityAccountMarkerKey: true},
	}
	require.Equal(t, MarketReasonNotOAuth, MarketAccountIneligibleReason(agyNonOAuth))

	// Grok: requires OAuth + grok_v1 marker.
	grokMarked := &Account{
		Platform:    PlatformGrok,
		Type:        AccountTypeOAuth,
		Credentials: map[string]any{GrokAccountMarkerKey: true},
	}
	require.Empty(t, MarketAccountIneligibleReason(grokMarked))
	grokUnmarked := &Account{
		Platform:    PlatformGrok,
		Type:        AccountTypeOAuth,
		Credentials: map[string]any{"access_token": "tok"},
	}
	require.Equal(t, MarketReasonMissingPlatformMark, MarketAccountIneligibleReason(grokUnmarked))
	grokNonOAuth := &Account{
		Platform:    PlatformGrok,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{GrokAccountMarkerKey: true},
	}
	require.Equal(t, MarketReasonNotOAuth, MarketAccountIneligibleReason(grokNonOAuth))

	// Unsupported platform rejected.
	require.Equal(t, MarketReasonNotAnthropic, MarketAccountIneligibleReason(&Account{Platform: PlatformGemini, Type: AccountTypeOAuth}))

	// IsMarketAccountSchedulable dispatches per platform (Account.IsSchedulable() is Anthropic/OpenAI only).
	setAGYSwitchesForG3Test(t, domain.AntigravitySwitches{PlatformEnabled: true, SchedulingEnabled: true, GatewayEnabled: true})
	setGrokSwitchesForGatewayTest(t, domain.GrokSwitches{PlatformEnabled: true, SchedulingEnabled: true, GatewayEnabled: true})

	agySched := makeMarkedAGYAccount(10, []int64{1}, 1, "tok")
	require.False(t, agySched.IsSchedulable(), "Account.IsSchedulable stays Anthropic/OpenAI only")
	require.True(t, IsMarketAccountSchedulable(agySched))
	delete(agySched.Credentials, AntigravityAccountMarkerKey)
	require.False(t, IsMarketAccountSchedulable(agySched))

	grokSched := makeMarkedGrokAccount(11, []int64{1}, 1, "tok")
	require.False(t, grokSched.IsSchedulable(), "Account.IsSchedulable stays Anthropic/OpenAI only")
	require.True(t, IsMarketAccountSchedulable(grokSched))
	delete(grokSched.Credentials, GrokAccountMarkerKey)
	require.False(t, IsMarketAccountSchedulable(grokSched))

	openAISched := &Account{ID: 12, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 2}
	require.True(t, IsMarketAccountSchedulable(openAISched))
	paused := time.Now().UTC()
	openAISched.OwnerPausedAt = &paused
	require.False(t, IsMarketAccountSchedulable(openAISched))
}

type platformCapturingMarketRepo struct {
	fakeMarketRepo
	tierPlatformQueries [][2]string
}

func (r *platformCapturingMarketRepo) ListPlanTierOptions(_ context.Context, plan, platform string, _ *int64) ([]MarketTierOption, error) {
	r.tierPlatformQueries = append(r.tierPlatformQueries, [2]string{plan, platform})
	out := make([]MarketTierOption, len(r.tiers))
	copy(out, r.tiers)
	return out, nil
}

func TestMarketListingServicePlatformScopedAndVisibilityGating(t *testing.T) {
	ctx := context.Background()
	ownerID := int64(7)
	plan := "pro"
	grokAcc := makeMarkedGrokAccount(21, []int64{40}, 1, "tok")
	grokAcc.OwnerUserID = &ownerID
	grokAcc.Concurrency = 3

	repo := &platformCapturingMarketRepo{
		fakeMarketRepo: fakeMarketRepo{
			account: grokAcc,
			listing: &MarketListing{
				AccountID:   grokAcc.ID,
				OwnerUserID: ownerID,
				Plan:        &plan,
				Status:      MarketListingStatusUnlisted,
				Version:     1,
			},
			tiers: []MarketTierOption{{GroupID: 55, Name: "grok-pro-tier", RateMultiplier: 1.0, Available: true}},
		},
	}
	settings := &marketSettingRepo{values: map[string]string{
		SettingKeyMarketEnabled: "true",
	}}
	svc := NewMarketListingService(repo, settings)

	// 1. When Grok user visibility is OFF:
	//    - OwnerGet hides available tiers (never leaks hidden platform tiers).
	//    - OwnerSetWithAsk(listed=true) is refused with ErrGroupPlatformNotUserVisible.
	//    - OwnerSetWithAsk(listed=false) (unlist) is still allowed.
	//    - AdminGet still queries with platform=grok and returns tiers.
	setGrokSwitchesForGatewayTest(t, domain.GrokSwitches{
		PlatformEnabled:    true,
		UserVisibleEnabled: false,
		SchedulingEnabled:  true,
		GatewayEnabled:     true,
	})

	ownerView, err := svc.OwnerGet(ctx, ownerID, grokAcc.ID)
	require.NoError(t, err)
	require.Empty(t, ownerView.AllowedTiers, "hidden platform must not expose tiers to owner")
	require.False(t, ownerView.CanList)

	_, err = svc.OwnerSetWithAsk(ctx, ownerID, grokAcc.ID, 55, true, MarketRateInput{})
	require.ErrorIs(t, err, ErrGroupPlatformNotUserVisible)

	// Unlist remains allowed even when platform is hidden, AND an already-listed
	// account on a hidden platform must show CanUnlist=true (skipping cooldown)
	// and allow switching back to self-use.
	tierID := int64(55)
	cooldownUntil := time.Now().Add(2 * time.Hour)
	repo.listing.Status = MarketListingStatusListed
	repo.listing.SelectedGroupID = &tierID
	repo.nextSwitch = &cooldownUntil
	listedHiddenView, err := svc.OwnerGet(ctx, ownerID, grokAcc.ID)
	require.NoError(t, err)
	require.Empty(t, listedHiddenView.AllowedTiers)
	require.False(t, listedHiddenView.CanList)
	require.True(t, listedHiddenView.CanUnlist, "already-listed account on hidden platform must be able to unlist immediately")
	require.Nil(t, listedHiddenView.NextSwitchAt, "hidden platform take-back skips switch cooldown")

	_, err = svc.OwnerSetWithAsk(ctx, ownerID, grokAcc.ID, 0, false, MarketRateInput{})
	require.NoError(t, err)
	// Restore unlisted state for subsequent checks.
	repo.listing.Status = MarketListingStatusUnlisted
	repo.listing.SelectedGroupID = nil
	repo.nextSwitch = nil

	// AdminGet queries with account.Platform == PlatformGrok (never PlatformAnthropic!).
	repo.tierPlatformQueries = nil
	adminView, err := svc.AdminGet(ctx, grokAcc.ID)
	require.NoError(t, err)
	require.Len(t, adminView.AllowedTiers, 1)
	require.Equal(t, [][2]string{{plan, PlatformGrok}}, repo.tierPlatformQueries)

	// 2. When Grok user visibility is ON:
	//    - OwnerGet queries with platform=grok and exposes tiers.
	//    - OwnerSetWithAsk(listed=true) passes validation.
	setGrokSwitchesForGatewayTest(t, domain.GrokSwitches{
		PlatformEnabled:    true,
		UserVisibleEnabled: true,
		SchedulingEnabled:  true,
		GatewayEnabled:     true,
	})
	repo.tierPlatformQueries = nil
	ownerView, err = svc.OwnerGet(ctx, ownerID, grokAcc.ID)
	require.NoError(t, err)
	require.Len(t, ownerView.AllowedTiers, 1)
	require.True(t, ownerView.CanList)
	require.Equal(t, [][2]string{{plan, PlatformGrok}}, repo.tierPlatformQueries)

	_, err = svc.OwnerSetWithAsk(ctx, ownerID, grokAcc.ID, 55, true, MarketRateInput{})
	require.NoError(t, err)
}
