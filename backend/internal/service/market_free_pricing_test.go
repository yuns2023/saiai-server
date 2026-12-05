//go:build unit

package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func fpDec(s string) *decimal.Decimal {
	v := decimal.RequireFromString(s)
	return &v
}

func fpInput(s string) MarketRateInput { return MarketRateInput{Set: true, Value: &s} }

func fpAskGroup(id int64) *Group {
	plan := "pro"
	return &Group{ID: id, Name: "ask", Platform: PlatformAnthropic, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard,
		RateMultiplier: 1, MarketTier: true, MarketPlan: &plan, MarketPricing: MarketPricingAsk,
		MarketAskMin: fpDec("0.3"), MarketAskMax: fpDec("0.6"), MarketAskStep: fpDec("0.07")}
}

func TestMarketRateParsingAndGrid(t *testing.T) {
	for _, ok := range []string{"0.3", "1", "0.0001", "999999.9999", "0.30"} {
		_, valid := ParseMarketRate(ok)
		require.True(t, valid, ok)
	}
	for _, bad := range []string{"", "0", "0.0000", "-0.1", "0.00001", "1e-1", "NaN", " 0.3", "0.3 ", "+0.3", ".3", "1000000", "0x1", "abc"} {
		_, valid := ParseMarketRate(bad)
		require.False(t, valid, bad)
	}
	r := fpAskGroup(1).AskRange()
	require.True(t, r.Valid())
	for ask, want := range map[string]bool{
		"0.3": true, "0.37": true, "0.58": true, // min and grid points
		"0.6":  false, // max is off this grid (width 0.3 is not a multiple of 0.07)
		"0.31": false, "0.29": false, "0.65": false,
	} {
		require.Equal(t, want, r.Allows(decimal.RequireFromString(ask)), ask)
	}
	onGridMax := &MarketAskRange{Min: decimal.RequireFromString("0.3"), Max: decimal.RequireFromString("0.6"), Step: decimal.RequireFromString("0.05")}
	require.True(t, onGridMax.Allows(decimal.RequireFromString("0.6")), "max on the grid is allowed")
	require.False(t, (&MarketAskRange{Min: decimal.RequireFromString("0.6"), Max: decimal.RequireFromString("0.3"),
		Step: decimal.RequireFromString("0.05")}).Valid())
	require.False(t, (&MarketAskRange{Min: decimal.RequireFromString("0.3"), Max: decimal.RequireFromString("0.6"),
		Step: decimal.RequireFromString("0.00001")}).Valid(), "over-precision is refused")

	for raw, want := range map[string]MarketRateInput{
		``:       {},
		`null`:   {Set: true},
		`"0.35"`: fpInput("0.35"),
		`0.35`:   {Set: true, Malformed: true},
		`{}`:     {Set: true, Malformed: true},
	} {
		require.Equal(t, want, MarketRateInputFromJSON(json.RawMessage(raw)), raw)
	}
}

func TestMarketPricingGroupRules(t *testing.T) {
	g := &Group{Platform: PlatformAnthropic, RateMultiplier: 1, SubscriptionType: SubscriptionTypeStandard, MarketTier: true}
	plan := "pro"
	g.MarketPlan = &plan
	require.NoError(t, applyMarketPricingCreate(g, "", MarketRateInput{}, MarketRateInput{}, MarketRateInput{}))
	require.Equal(t, MarketPricingFixed, g.MarketPricing)
	requireMarketReason(t, applyMarketPricingCreate(&Group{}, "fixed", fpInput("0.3"), MarketRateInput{}, MarketRateInput{}), "MARKET_ASK_RANGE_INVALID")
	requireMarketReason(t, applyMarketPricingCreate(&Group{}, "auction", MarketRateInput{}, MarketRateInput{}, MarketRateInput{}), "MARKET_ASK_RANGE_INVALID")
	requireMarketReason(t, applyMarketPricingCreate(&Group{}, "ask", fpInput("0.3"), fpInput("0.6"), MarketRateInput{}), "MARKET_ASK_RANGE_INVALID")
	requireMarketReason(t, applyMarketPricingCreate(&Group{}, "ask", fpInput("0.3"), fpInput("0.6"), fpInput("0.00001")), "MARKET_ASK_RANGE_INVALID")
	requireMarketReason(t, applyMarketPricingCreate(&Group{}, "ask", fpInput("0.3"), fpInput("0.6"), MarketRateInput{Set: true, Malformed: true}),
		"MARKET_ASK_RANGE_INVALID")

	ask := fpAskGroup(5)
	require.NoError(t, ask.ValidateMarketTier())
	noPlan := *ask
	noPlan.MarketPlan = nil
	requireMarketReason(t, noPlan.ValidateMarketTier(), "MARKET_ASK_RANGE_INVALID")
	notTier := *ask
	notTier.MarketTier = false
	requireMarketReason(t, notTier.ValidateMarketTier(), "MARKET_ASK_RANGE_INVALID")
	routed := *ask
	routed.ModelRouting = map[string][]int64{"claude-*": {1}}
	requireMarketReason(t, routed.ValidateMarketTier(), "MARKET_ASK_ROUTING_FORBIDDEN")

	fixedPricing := MarketPricingFixed
	askPricing := MarketPricingAsk
	no := false
	for name, tc := range map[string]struct {
		in     UpdateGroupInput
		reason string
	}{
		"pricing change":   {UpdateGroupInput{MarketPricing: &fixedPricing}, "MARKET_PRICING_IMMUTABLE"},
		"demote":           {UpdateGroupInput{MarketTier: &no}, "MARKET_PRICING_IMMUTABLE"},
		"clear plan":       {UpdateGroupInput{MarketPlanSet: true}, "MARKET_PRICING_IMMUTABLE"},
		"null bound":       {UpdateGroupInput{MarketAskMin: MarketRateInput{Set: true}}, "MARKET_ASK_RANGE_INVALID"},
		"number bound":     {UpdateGroupInput{MarketAskMax: MarketRateInput{Set: true, Malformed: true}}, "MARKET_ASK_RANGE_INVALID"},
		"copy accounts":    {UpdateGroupInput{CopyAccountsFromGroupIDs: []int64{9}}, "MARKET_ASK_ADMIN_MEMBER_FORBIDDEN"},
		"same pricing":     {UpdateGroupInput{MarketPricing: &askPricing}, ""},
		"new step":         {UpdateGroupInput{MarketAskStep: fpInput("0.05")}, ""},
		"absent keeps all": {UpdateGroupInput{}, ""},
	} {
		g := fpAskGroup(5)
		err := applyMarketPricingUpdate(g, &tc.in)
		if tc.reason == "" {
			require.NoError(t, err, name)
			continue
		}
		requireMarketReason(t, err, tc.reason)
	}
	g = fpAskGroup(5)
	require.NoError(t, applyMarketPricingUpdate(g, &UpdateGroupInput{MarketAskStep: fpInput("0.05")}))
	require.True(t, g.MarketAskStepWrite)
	require.False(t, g.MarketAskMinWrite || g.MarketAskMaxWrite, "only the sent bound is written")
	require.Equal(t, "0.05", g.MarketAskStep.String())

	fixed := &Group{MarketPricing: MarketPricingFixed}
	requireMarketReason(t, applyMarketPricingUpdate(fixed, &UpdateGroupInput{MarketAskMin: fpInput("0.3")}), "MARKET_ASK_RANGE_INVALID")
	requireMarketReason(t, applyMarketPricingUpdate(fixed, &UpdateGroupInput{MarketPricing: &askPricing}), "MARKET_PRICING_IMMUTABLE")
	require.NoError(t, applyMarketPricingUpdate(fixed, &UpdateGroupInput{MarketAskMin: MarketRateInput{Set: true}, MarketTier: &no}),
		"null bounds and demotion stay possible on fixed groups")
}

// askLookupGroupRepo answers the ask tier and market tier lookups.
type askLookupGroupRepo struct {
	GroupRepository
	ask, tiers  []int64
	askQueries  int
	tierQueries int
}

func (r *askLookupGroupRepo) ListMarketAskTierIDs(_ context.Context, ids []int64) ([]int64, error) {
	r.askQueries++
	var out []int64
	for _, id := range ids {
		for _, a := range r.ask {
			if a == id {
				out = append(out, id)
			}
		}
	}
	return out, nil
}

func (r *askLookupGroupRepo) ListMarketTierIDs(_ context.Context, ids []int64) ([]int64, error) {
	r.tierQueries++
	var out []int64
	for _, id := range ids {
		for _, a := range r.tiers {
			if a == id {
				out = append(out, id)
			}
		}
	}
	return out, nil
}

type panicRateRepo struct{ UserGroupRateRepository }

// R9: the ask check runs before the "valid everywhere" shortcut (a
// positive or zero override on an ask tier is refused); fixed tiers keep
// the 136 rules.
func TestMarketAskOverridePrecheckRunsFirst(t *testing.T) {
	ctx := context.Background()
	repo := &askLookupGroupRepo{ask: []int64{5}, tiers: []int64{5, 6}}
	s := &adminServiceImpl{groupRepo: repo, userGroupRateRepo: panicRateRepo{}}
	for _, rate := range []float64{0, 1.5, 0.0001} {
		err := s.validateMarketTierRateOverrides(ctx, []marketTierRateCheck{{groupID: 5, rate: rate}})
		requireMarketReason(t, err, "MARKET_ASK_OVERRIDE_FORBIDDEN")
	}
	require.NoError(t, s.validateMarketTierRateOverrides(ctx, []marketTierRateCheck{{groupID: 6, rate: 0}}))
	requireMarketReason(t, s.validateMarketTierRateOverrides(ctx, []marketTierRateCheck{{groupID: 6, rate: -1}}), "MARKET_TIER_RATE_OVERRIDE")
	// Batch: refused before the repository is touched (panicRateRepo).
	requireMarketReason(t, s.BatchSetGroupRateMultipliers(ctx, 5, []GroupRateMultiplierInput{{UserID: 1, RateMultiplier: 0}}),
		"MARKET_ASK_OVERRIDE_FORBIDDEN")
	// Deletes (nil) are not checked.
	require.Empty(t, userGroupRatesToCheck(map[int64]*float64{5: nil}))
}

func TestMarketAskAdminMemberPrecheck(t *testing.T) {
	ctx := context.Background()
	repo := &askLookupGroupRepo{ask: []int64{5}}
	requireMarketReason(t, rejectMarketAskAdminMembers(ctx, repo, []int64{4, 5}), "MARKET_ASK_ADMIN_MEMBER_FORBIDDEN")
	require.NoError(t, rejectMarketAskAdminMembers(ctx, repo, []int64{4}))
	s := &adminServiceImpl{groupRepo: repo}
	requireMarketReason(t, s.validateGroupIDsExist(ctx, []int64{5}), "MARKET_ASK_ADMIN_MEMBER_FORBIDDEN")
	_, err := s.CreateGroup(ctx, &CreateGroupInput{Name: "ask", Platform: PlatformAnthropic, RateMultiplier: 1, MarketTier: true,
		MarketPricing: MarketPricingAsk, MarketAskMin: fpInput("0.3"), MarketAskMax: fpInput("0.6"), MarketAskStep: fpInput("0.05"),
		CopyAccountsFromGroupIDs: []int64{4}})
	requireMarketReason(t, err, "MARKET_ASK_ADMIN_MEMBER_FORBIDDEN")
}

// Save: an ask tier as base or candidate is refused, also for a disabled
// policy that still names groups (before the !Enabled early return); a
// disabled empty policy passes.
func TestMarketAskSmartSwitchSave(t *testing.T) {
	ctx := context.Background()
	user := &User{ID: 1, Status: StatusActive, Balance: 10}
	groups := map[int64]*Group{1: {ID: 1, Platform: PlatformAnthropic, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard}, 3: fpAskGroup(3)}
	svc := &APIKeyService{groupRepo: smartGroupRepo{groups: groups}}
	base, ask := int64(1), int64(3)
	requireMarketReason(t, svc.validateSmartSwitch(ctx, user, &base, &domain.KeySmartSwitchPolicy{Enabled: false, GroupIDs: []int64{3}}, false),
		"MARKET_ASK_SMART_SWITCH_FORBIDDEN")
	requireMarketReason(t, svc.validateSmartSwitch(ctx, user, &ask, &domain.KeySmartSwitchPolicy{Enabled: false, GroupIDs: []int64{1}}, false),
		"MARKET_ASK_SMART_SWITCH_FORBIDDEN")
	requireMarketReason(t, svc.validateSmartSwitch(ctx, user, &ask, &domain.KeySmartSwitchPolicy{Enabled: true, GroupIDs: []int64{1}, PaygConfirmed: true}, false),
		"MARKET_ASK_SMART_SWITCH_FORBIDDEN")
	require.NoError(t, svc.validateSmartSwitch(ctx, user, &ask, &domain.KeySmartSwitchPolicy{Enabled: false, GroupIDs: []int64{}}, false),
		"a disabled empty policy is no policy")
	require.NoError(t, svc.validateSmartSwitch(ctx, user, &ask, nil, false))

	// With the repository lookup: one query, deleted ask tiers included.
	lookup := &askLookupGroupRepo{GroupRepository: smartGroupRepo{groups: groups}, ask: []int64{3, 77}}
	svc = &APIKeyService{groupRepo: lookup}
	requireMarketReason(t, svc.validateSmartSwitch(ctx, user, &base, &domain.KeySmartSwitchPolicy{Enabled: false, GroupIDs: []int64{77}}, false),
		"MARKET_ASK_SMART_SWITCH_FORBIDDEN")
	require.Equal(t, 1, lookup.askQueries)
	require.NoError(t, svc.validateSmartSwitch(ctx, user, &base, &domain.KeySmartSwitchPolicy{Enabled: false, GroupIDs: []int64{1}}, false))
}

type freshKeyRepo struct {
	APIKeyRepository
	fresh *APIKey
}

func (r freshKeyRepo) GetByID(context.Context, int64) (*APIKey, error) {
	copy := *r.fresh
	return &copy, nil
}

// Runtime: ask candidates are skipped; the base is the freshly read key
// binding (not the snapshot) and an ask base is refused.
func TestMarketAskSmartSwitchRuntime(t *testing.T) {
	ctx := context.Background()
	svc, key, _ := smartFixture()
	groupRepo, ok := svc.groupRepo.(smartGroupRepo)
	require.True(t, ok)
	groups := groupRepo.groups
	groups[2] = fpAskGroup(2)
	groups[1].DailyLimitUSD = nil
	sub, ok := svc.userSubRepo.(*smartSubRepo)
	require.True(t, ok)
	sub.err = ErrSubscriptionNotFound // group 1 is skipped, group 2 is an ask tier
	_, err := svc.SelectSmartSwitchGroup(ctx, key, "", nil, &SubscriptionService{})
	var exhausted *SmartSwitchExhaustedError
	require.ErrorAs(t, err, &exhausted)
	require.Equal(t, []string{"subscription_unavailable", "incompatible_group"}, exhausted.Reasons)

	// The snapshot still says group 1, the database binding moved to an ask
	// tier: the base is the fresh binding.
	groups[3] = fpAskGroup(3)
	moved := *key
	askID := int64(3)
	moved.GroupID = &askID
	svc.apiKeyRepo = freshKeyRepo{fresh: &moved}
	_, err = svc.SelectSmartSwitchGroup(ctx, key, "", nil, &SubscriptionService{})
	require.ErrorIs(t, err, ErrSmartSwitchInvalid)
}

type capKeyRepo struct {
	APIKeyRepository
	stored  *APIKey
	created *APIKey
	updated *APIKey
}

func (r *capKeyRepo) Create(_ context.Context, k *APIKey) error {
	r.created = k
	k.ID = 9
	return nil
}

func (r *capKeyRepo) GetByID(context.Context, int64) (*APIKey, error) {
	copy := *r.stored
	return &copy, nil
}

func (r *capKeyRepo) Update(_ context.Context, k *APIKey) error {
	r.updated = k
	return nil
}

func TestAPIKeyMarketCapRules(t *testing.T) {
	ctx := context.Background()
	user := &User{ID: 1, Status: StatusActive}
	groups := map[int64]*Group{1: {ID: 1, Platform: PlatformAnthropic, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard}, 3: fpAskGroup(3)}
	keys := &capKeyRepo{}
	svc := &APIKeyService{apiKeyRepo: keys, userRepo: smartUserRepo{user: user}, groupRepo: smartGroupRepo{groups: groups}, cfg: &config.Config{}}
	ask, plain := int64(3), int64(1)

	_, err := svc.Create(ctx, 1, CreateAPIKeyRequest{Name: "k", GroupID: &ask})
	requireMarketReason(t, err, "MARKET_CAP_REQUIRED")
	_, err = svc.Create(ctx, 1, CreateAPIKeyRequest{Name: "k", GroupID: &ask, MarketMaxRate: fpInput("0.29")})
	requireMarketReason(t, err, "MARKET_CAP_BELOW_MIN")
	_, err = svc.Create(ctx, 1, CreateAPIKeyRequest{Name: "k", GroupID: &ask, MarketMaxRate: fpInput("0.33333")})
	requireMarketReason(t, err, "MARKET_CAP_INVALID")
	_, err = svc.Create(ctx, 1, CreateAPIKeyRequest{Name: "k", GroupID: &ask, MarketMaxRate: MarketRateInput{Set: true, Malformed: true}})
	requireMarketReason(t, err, "MARKET_CAP_INVALID")
	created, err := svc.Create(ctx, 1, CreateAPIKeyRequest{Name: "k", GroupID: &ask, MarketMaxRate: fpInput("0.3")})
	require.NoError(t, err, "cap == min, off the grid is fine (cap need not be on the grid)")
	require.Equal(t, "0.3", created.MarketMaxRate.String())
	created, err = svc.Create(ctx, 1, CreateAPIKeyRequest{Name: "k", GroupID: &plain, MarketMaxRate: fpInput("0.1")})
	require.NoError(t, err, "a fixed group stores the cap (ignored)")
	require.Equal(t, "0.1", created.MarketMaxRate.String())

	// Update: presence semantics, validated against the final group.
	keys.stored = &APIKey{ID: 9, UserID: 1, GroupID: &ask, MarketMaxRate: fpDec("0.4"), Status: StatusActive}
	_, err = svc.Update(ctx, 9, 1, UpdateAPIKeyRequest{})
	require.NoError(t, err)
	require.Equal(t, "0.4", keys.updated.MarketMaxRate.String(), "absent keeps")
	_, err = svc.Update(ctx, 9, 1, UpdateAPIKeyRequest{MarketMaxRate: MarketRateInput{Set: true}})
	requireMarketReason(t, err, "MARKET_CAP_REQUIRED")
	_, err = svc.Update(ctx, 9, 1, UpdateAPIKeyRequest{MarketMaxRate: fpInput("0.2")})
	requireMarketReason(t, err, "MARKET_CAP_BELOW_MIN")
	_, err = svc.Update(ctx, 9, 1, UpdateAPIKeyRequest{MarketMaxRate: fpInput("0.55")})
	require.NoError(t, err)
	require.Equal(t, "0.55", keys.updated.MarketMaxRate.String())
	// Moving to a fixed group may clear the cap; moving back needs one.
	_, err = svc.Update(ctx, 9, 1, UpdateAPIKeyRequest{GroupID: &plain, MarketMaxRate: MarketRateInput{Set: true}})
	require.NoError(t, err)
	require.Nil(t, keys.updated.MarketMaxRate)
	keys.stored = &APIKey{ID: 9, UserID: 1, GroupID: &plain, Status: StatusActive}
	_, err = svc.Update(ctx, 9, 1, UpdateAPIKeyRequest{GroupID: &ask})
	requireMarketReason(t, err, "MARKET_CAP_REQUIRED")
	moved, err := svc.Update(ctx, 9, 1, UpdateAPIKeyRequest{GroupID: &ask, MarketMaxRate: fpInput("0.4")})
	require.NoError(t, err)
	require.True(t, moved.Group.IsMarketAsk(), "the response carries the new group")

	// A save that changes neither cap nor group is still checked against
	// the final group (here the minimum was raised above the stored cap;
	// the group comes with the key row).
	raised := fpAskGroup(3)
	raised.MarketAskMin = fpDec("0.5")
	name := "renamed"
	keys.stored = &APIKey{ID: 9, UserID: 1, GroupID: &ask, Group: raised, MarketMaxRate: fpDec("0.4"), Status: StatusActive}
	_, err = svc.Update(ctx, 9, 1, UpdateAPIKeyRequest{Name: &name})
	app := requireMarketReasonApp(t, err, "MARKET_CAP_BELOW_MIN")
	require.Equal(t, "0.5", app.Metadata["min"])
	_, err = svc.Update(ctx, 9, 1, UpdateAPIKeyRequest{Name: &name, GroupID: &ask})
	requireMarketReason(t, err, "MARKET_CAP_BELOW_MIN")
}

type adminKeyRepo struct {
	APIKeyRepository
	key     *APIKey
	updates int
}

func (r *adminKeyRepo) GetByID(context.Context, int64) (*APIKey, error) {
	copy := *r.key
	return &copy, nil
}

func (r *adminKeyRepo) Update(context.Context, *APIKey) error {
	r.updates++
	return nil
}

func TestAdminKeyMoveIntoAskTier(t *testing.T) {
	ctx := context.Background()
	groups := map[int64]*Group{3: fpAskGroup(3)}
	keys := &adminKeyRepo{key: &APIKey{ID: 9, UserID: 1, Status: StatusActive}}
	s := &adminServiceImpl{apiKeyRepo: keys, groupRepo: smartGroupRepo{groups: groups}}
	ask := int64(3)
	_, err := s.AdminUpdateAPIKeyGroupID(ctx, 9, &ask)
	requireMarketReason(t, err, "MARKET_CAP_REQUIRED")
	keys.key.MarketMaxRate = fpDec("0.1")
	_, err = s.AdminUpdateAPIKeyGroupID(ctx, 9, &ask)
	app := requireMarketReasonApp(t, err, "MARKET_CAP_BELOW_MIN")
	require.Equal(t, "0.3", app.Metadata["min"])
	keys.key.MarketMaxRate = fpDec("0.5")
	keys.key.SmartSwitch = &domain.KeySmartSwitchPolicy{GroupIDs: []int64{1}}
	_, err = s.AdminUpdateAPIKeyGroupID(ctx, 9, &ask)
	requireMarketReason(t, err, "MARKET_ASK_SMART_SWITCH_FORBIDDEN")
	require.Zero(t, keys.updates)
	keys.key.SmartSwitch = &domain.KeySmartSwitchPolicy{GroupIDs: []int64{}}
	_, err = s.AdminUpdateAPIKeyGroupID(ctx, 9, &ask)
	require.NoError(t, err)
	require.Equal(t, 1, keys.updates)
}

// An ask tier admits the buyer class only, judged on the database facts
// (BE2 replaced BE1's blanket ask_pricing_pending refusal; the full ask
// rules are in market_ask_dispatch_test.go).
func TestMarketAdmissionAskTierBuyerOnly(t *testing.T) {
	owner := int64(7)
	acc := &Account{ID: 11, Platform: PlatformAnthropic, Type: AccountTypeSetupToken, Concurrency: 3, Status: StatusActive, Schedulable: true,
		OwnerUserID: &owner, Extra: map[string]any{"claude_oauth_mode": "carpool", "claude_oauth_carpool_device_limit": 5}}
	group := int64(3)
	plan := "pro"
	facts := func(pricing string) *MarketAuthoritativeFacts {
		eventOwner := owner
		return &MarketAuthoritativeFacts{AccountFound: true, Account: acc, GroupFound: true, GroupActive: true, GroupPlatform: PlatformAnthropic,
			GroupMarketTier: true, GroupMarketPlan: &plan, GroupMarketPricing: pricing, MarketEnabled: true,
			MembershipSource: AccountGroupSourceMarket, OwnerUserStatus: StatusActive, LatestOwnerEventID: 1, LatestOwnerEventOwner: &eventOwner,
			Listing: &MarketListing{AccountID: 11, OwnerUserID: owner, Plan: &plan, SelectedGroupID: &group, Status: MarketListingStatusListed, Version: 2}}
	}
	limit, budget, admissions, generation := marketDevicePolicy(acc)
	buyer := &MarketSelection{Class: MarketClassBuyer, AccountID: 11, GroupID: 3, OwnerUserID: owner, ListingVersion: 2, Concurrency: 3,
		BuyerMaxConcurrency: 3, DeviceLimit: limit, CycleBudget: budget, CycleAdmissions: admissions, CycleGeneration: generation}
	req := &MarketAdmissionRequest{Class: MarketClassBuyer, AccountID: 11, GroupID: 3, AuthUserID: 9}
	require.Equal(t, "", EvaluateMarketAdmission(buyer, req, facts(MarketPricingFixed)), "the fixture admits in a fixed tier")
	require.Equal(t, marketRefusalFreePricingDisabled, EvaluateMarketAdmission(buyer, req, facts(MarketPricingAsk)),
		"an ask tier needs the ask facts of the snapshot (switch, key, quote)")

	platform := &MarketSelection{Class: MarketClassPlatform, AccountID: 11, GroupID: 3}
	acc.OwnerUserID = nil
	f := facts(MarketPricingAsk)
	f.MembershipSource = AccountGroupSourceAdmin
	f.Listing = nil
	require.Equal(t, marketRefusalAskBuyerOnly, EvaluateMarketAdmission(platform, req, f))
	require.True(t, marketRefusalInvalidatesListing(marketRefusalAskBuyerOnly))
	f.GroupMarketPricing = MarketPricingFixed
	require.Equal(t, "", EvaluateMarketAdmission(platform, req, f))
}

// count_tokens in an ask tier: 404 right after the group is resolved, no
// selection and no member count.
func TestMarketAskTierCountTokensUnsupported(t *testing.T) {
	g := fpAskGroup(3)
	g.Hydrated = true
	ctx := context.WithValue(context.Background(), ctxkey.Group, g)
	id := int64(3)
	s := &GatewayService{}
	_, err := s.SelectMarketTierCountTokensAccount(ctx, &id, "claude-sonnet")
	require.ErrorIs(t, err, ErrMarketCountTokensUnsupported)
	s = &GatewayService{groupRepo: smartGroupRepo{groups: map[int64]*Group{3: fpAskGroup(3)}}}
	_, err = s.SelectMarketTierCountTokensAccount(context.Background(), &id, "claude-sonnet")
	require.ErrorIs(t, err, ErrMarketCountTokensUnsupported, "resolved from the repository without a context group")
}

func TestMarketFreePricingSettings(t *testing.T) {
	d := ParseMarketSettings(nil)
	require.False(t, d.FreePricingEnabled)
	require.Equal(t, 60, d.AskChangeMinIntervalMinutes)
	p := ParseMarketSettings(map[string]string{SettingKeyMarketFreePricingEnabled: "true", SettingKeyMarketAskChangeMinIntervalMinutes: "0"})
	require.True(t, p.FreePricingEnabled)
	require.Zero(t, p.AskChangeMinIntervalMinutes, "an explicit 0 is kept")
	require.Equal(t, 60, ParseMarketSettings(map[string]string{SettingKeyMarketAskChangeMinIntervalMinutes: "1441"}).AskChangeMinIntervalMinutes)
	require.Equal(t, 60, ParseMarketSettings(map[string]string{SettingKeyMarketAskChangeMinIntervalMinutes: "-1"}).AskChangeMinIntervalMinutes)
	require.Contains(t, MarketSettingKeys(), SettingKeyMarketFreePricingEnabled)
	require.Contains(t, MarketSettingKeys(), SettingKeyMarketAskChangeMinIntervalMinutes)

	updates := map[string]string{}
	marketSettingUpdates(&SystemSettings{Market: &p, MarketFields: []string{SettingKeyMarketFreePricingEnabled}}, updates)
	require.Equal(t, map[string]string{SettingKeyMarketFreePricingEnabled: "true"}, updates, "only the sent key is written")
	updates = map[string]string{}
	marketSettingUpdates(&SystemSettings{Market: &p}, updates)
	require.Equal(t, "0", updates[SettingKeyMarketAskChangeMinIntervalMinutes])
}

// Owner view: ask tiers carry pricing and range, stay visible but are not
// listable while free pricing is off; the listed ask and next change time.
func TestOwnerMarketViewFreePricing(t *testing.T) {
	ctx := context.Background()
	pro := "pro"
	min, max, step := "0.3", "0.6", "0.05"
	repo := &fakeMarketRepo{account: marketTestAccount(7), tiers: []MarketTierOption{{GroupID: 3, Name: "T1-Ask", Plan: &pro, Available: true,
		Pricing: MarketPricingAsk, AskMin: &min, AskMax: &max, AskStep: &step}}}
	repo.listing = &MarketListing{AccountID: 11, OwnerUserID: 7, Plan: &pro, Status: MarketListingStatusUnlisted, Version: 1}
	settings := &marketSettingRepo{values: map[string]string{SettingKeyMarketEnabled: "true"}}
	svc := NewMarketListingService(repo, settings)

	view, err := svc.OwnerGet(ctx, 7, 11)
	require.NoError(t, err)
	require.False(t, view.FreePricingEnabled)
	require.Len(t, view.AllowedTiers, 1, "ask tiers stay in allowed_tiers")
	require.Equal(t, []string{MarketReasonNoAllowedTier}, view.UnavailableReasons)
	require.False(t, view.CanList)
	require.Nil(t, view.AskRate)
	require.Nil(t, view.NextAskChangeAt)

	settings.values[SettingKeyMarketFreePricingEnabled] = "true"
	view, err = svc.OwnerGet(ctx, 7, 11)
	require.NoError(t, err)
	require.True(t, view.CanList, view.UnavailableReasons)

	// Listed at 0.45, inside the interval and the switch cooldown.
	group := int64(3)
	repo.listing = &MarketListing{AccountID: 11, OwnerUserID: 7, Plan: &pro, Status: MarketListingStatusListed, SelectedGroupID: &group,
		Version: 2, AskRate: fpDec("0.45")}
	next := time.Date(2026, 11, 29, 8, 0, 0, 300_000_000, time.UTC)
	repo.nextAsk, repo.nextSwitch = &next, &next
	settings.values[SettingKeyMarketAskChangeMinIntervalMinutes] = "30"
	view, err = svc.OwnerGet(ctx, 7, 11)
	require.NoError(t, err)
	require.Equal(t, "0.45", *view.AskRate)
	require.Equal(t, time.Date(2026, 11, 29, 8, 0, 1, 0, time.UTC), *view.NextAskChangeAt, "rounded up to the second")
	require.Equal(t, []int{30}, repo.askIntervals[len(repo.askIntervals)-1:])
	require.False(t, view.CanUnlist, "inside the switch cooldown")
	settings.values[SettingKeyMarketFreePricingEnabled] = "false"
	view, err = svc.OwnerGet(ctx, 7, 11)
	require.NoError(t, err)
	require.True(t, view.CanUnlist, "take-back from an ask tier while free pricing is off")

	// The ask reaches the repository parsed; malformed / sent flags.
	_, err = svc.OwnerSetWithAsk(ctx, 7, 11, 3, true, fpInput("0.5"))
	require.NoError(t, err)
	require.True(t, repo.lastOwnerSet.AskSent)
	require.Equal(t, "0.5", repo.lastOwnerSet.AskRate.String())
	_, err = svc.OwnerSetWithAsk(ctx, 7, 11, 3, true, fpInput("0.123456"))
	require.NoError(t, err)
	require.True(t, repo.lastOwnerSet.AskMalformed, "judged by the repository against the tier range")
	_, err = svc.OwnerSetWithAsk(ctx, 7, 11, 0, false, fpInput("x"))
	require.NoError(t, err)
	require.False(t, repo.lastOwnerSet.AskMalformed || repo.lastOwnerSet.AskSent, "ignored when unlisting")
}

func TestMarketAskAuthSnapshotRoundTrip(t *testing.T) {
	svc := &APIKeyService{}
	gid := int64(3)
	key := &APIKey{ID: 1, UserID: 2, GroupID: &gid, Status: StatusActive, MarketMaxRate: fpDec("0.45"), User: &User{ID: 2, Status: StatusActive},
		Group: fpAskGroup(3)}
	snap := svc.snapshotFromAPIKey(key)
	require.Equal(t, apiKeyAuthSnapshotSchemaVersion, snap.SchemaVersion)
	require.Equal(t, 10, apiKeyAuthSnapshotSchemaVersion)
	raw, err := json.Marshal(snap)
	require.NoError(t, err)
	require.Contains(t, string(raw), `"market_max_rate":"0.45"`)
	require.Contains(t, string(raw), `"market_pricing":"ask"`)
	var decoded APIKeyAuthSnapshot
	require.NoError(t, json.Unmarshal(raw, &decoded))
	back := svc.snapshotToAPIKey("k", &decoded)
	require.Equal(t, "0.45", back.MarketMaxRate.String())
	require.True(t, back.Group.IsMarketAsk())
	require.Equal(t, "0.07", back.Group.MarketAskStep.String())
	require.True(t, back.Group.AskRange().Allows(decimal.RequireFromString("0.37")))
}

func requireMarketReasonApp(t *testing.T, err error, reason string) *infraerrors.ApplicationError {
	t.Helper()
	requireMarketReason(t, err, reason)
	return infraerrors.FromError(err)
}

type rejectingAskRateRepo struct {
	marketTierRateRepo
}

func (r *rejectingAskRateRepo) SyncUserGroupRates(context.Context, int64, map[int64]*float64) error {
	return ErrMarketAskOverrideForbidden
}

// A database refusal of an override on an ask tier (the precheck missed it,
// e.g. no lookup) is reported, not swallowed as a 200.
func TestUpdateUserReportsAskOverrideRefusal(t *testing.T) {
	groups, _ := newMarketTierRepos()
	users := &marketUserRepo{userRepoStub: userRepoStub{user: &User{ID: 5, Role: RoleUser, Status: StatusActive}}}
	invalidator := &authCacheInvalidatorStub{}
	svc := &adminServiceImpl{groupRepo: groups, userGroupRateRepo: &rejectingAskRateRepo{}, userRepo: users, authCacheInvalidator: invalidator}
	rate := 0.0
	_, err := svc.UpdateUser(context.Background(), 5, &UpdateUserInput{Status: StatusDisabled, GroupRates: map[int64]*float64{2: &rate}})
	requireMarketReason(t, err, "MARKET_ASK_OVERRIDE_FORBIDDEN")
	require.Equal(t, 1, users.updates, "the user change was committed")
	require.Equal(t, []int64{5}, invalidator.userIDs, "and its cache invalidation still ran")
}
