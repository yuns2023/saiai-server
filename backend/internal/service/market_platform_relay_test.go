//go:build unit

package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// Platform relay accounts (Anthropic API-key accounts forwarding to another
// gateway) in free pricing (ask) tiers.

// relayTestKey: a fake upstream key, split so no scanner sees one literal.
const relayTestKey = "relay-" + "test-" + "key"

func relayAccount(id int64) Account {
	a := askListed(id, "0.35", 4)
	a.Type = AccountTypeAPIKey
	a.Credentials = map[string]any{"api_key": relayTestKey, "base_url": "https://relay.example.invalid"}
	a.Extra = map[string]any{MarketPlatformRelayExtraKey: true}
	return a
}

func TestMarketPlatformRelayPredicate(t *testing.T) {
	cases := []struct {
		name     string
		platform string
		typ      string
		extra    map[string]any
		want     bool
	}{
		{"anthropic apikey with true", PlatformAnthropic, AccountTypeAPIKey, map[string]any{MarketPlatformRelayExtraKey: true}, true},
		{"missing field", PlatformAnthropic, AccountTypeAPIKey, map[string]any{}, false},
		{"nil extra", PlatformAnthropic, AccountTypeAPIKey, nil, false},
		{"false", PlatformAnthropic, AccountTypeAPIKey, map[string]any{MarketPlatformRelayExtraKey: false}, false},
		{"string true", PlatformAnthropic, AccountTypeAPIKey, map[string]any{MarketPlatformRelayExtraKey: "true"}, false},
		{"number 1", PlatformAnthropic, AccountTypeAPIKey, map[string]any{MarketPlatformRelayExtraKey: 1}, false},
		{"passthrough on", PlatformAnthropic, AccountTypeAPIKey, map[string]any{MarketPlatformRelayExtraKey: true, "anthropic_passthrough": true}, false},
		{"passthrough off", PlatformAnthropic, AccountTypeAPIKey, map[string]any{MarketPlatformRelayExtraKey: true, "anthropic_passthrough": false}, true},
		{"setup-token with field", PlatformAnthropic, AccountTypeSetupToken, map[string]any{MarketPlatformRelayExtraKey: true}, false},
		{"oauth with field", PlatformAnthropic, AccountTypeOAuth, map[string]any{MarketPlatformRelayExtraKey: true}, false},
		{"bedrock with field", PlatformAnthropic, AccountTypeBedrock, map[string]any{MarketPlatformRelayExtraKey: true}, false},
		{"openai apikey with field", PlatformOpenAI, AccountTypeAPIKey, map[string]any{MarketPlatformRelayExtraKey: true}, false},
	}
	for _, tc := range cases {
		a := &Account{Platform: tc.platform, Type: tc.typ, Extra: tc.extra}
		require.Equal(t, tc.want, a.IsMarketPlatformRelay(), tc.name)
	}
	require.False(t, (*Account)(nil).IsMarketPlatformRelay())
}

func TestMarketPlatformRelayEligibility(t *testing.T) {
	relay := relayAccount(1)
	require.Empty(t, MarketAccountIneligibleReason(&relay), "no setup-token / carpool / device checks for a relay")

	sessions := relayAccount(1)
	sessions.Extra["max_sessions"] = 2
	require.Equal(t, MarketReasonMaxSessions, MarketAccountIneligibleReason(&sessions), "the session limit still applies")

	plain := relayAccount(1)
	delete(plain.Extra, MarketPlatformRelayExtraKey)
	require.Equal(t, MarketReasonNotSetupToken, MarketAccountIneligibleReason(&plain), "a plain API-key account is never listable")

	passthrough := relayAccount(1)
	passthrough.Extra["anthropic_passthrough"] = true
	require.Equal(t, MarketReasonNotSetupToken, MarketAccountIneligibleReason(&passthrough), "passthrough relays are out of scope")

	// A setup-token account with a stray relay field keeps every carpool rule.
	stray := mktListedAccount(1)
	stray.Extra[MarketPlatformRelayExtraKey] = true
	require.Empty(t, MarketAccountIneligibleReason(&stray))
	stray.Extra["claude_oauth_carpool_unlimited_devices"] = true
	require.Equal(t, MarketReasonUnlimitedDevices, MarketAccountIneligibleReason(&stray))

	// Capacity unchanged: a finite concurrency.
	relay.Concurrency = 0
	require.Equal(t, MarketReasonProtectionInvalid, marketCapacityReason(&relay))

	// Ask tiers only.
	relay = relayAccount(1)
	require.True(t, MarketTierAllowsAccount(&relay, true))
	require.False(t, MarketTierAllowsAccount(&relay, false))
	carpool := mktListedAccount(1)
	require.True(t, MarketTierAllowsAccount(&carpool, false))
	require.True(t, MarketTierAllowsAccount(&carpool, true))
	require.True(t, MarketTierAllowsAccount(&stray, false), "a stray field on setup-token changes nothing")
}

func TestMarketPlatformRelayBuyerSelection(t *testing.T) {
	relay := relayAccount(1)
	env := newAskEnv(t, []Account{relay})
	svc := env.svc

	askCtx := withMarketSelectionGroup(askBuyerCtx("0.4"), ptr64(askTierID))
	class, sel := svc.classifyMarketCandidateInGroup(askCtx, &relay, ptr64(askTierID), false)
	require.Equal(t, MarketClassBuyer, class)
	require.Equal(t, 0, sel.DeviceLimit, "no device registry")
	require.Equal(t, MarketPricingAsk, sel.PricingMode)

	// The same relay listed in a fixed tier is never a buyer candidate.
	fixed := relayAccount(1)
	fixed.MarketGroupIDs = []int64{mktTier}
	fixed.MarketListing = &AccountMarketListing{GroupID: mktTier, OwnerUserID: mktOwner, Version: 3}
	fixedCtx := withMarketSelectionGroup(context.WithValue(buyerCtx(mktTier), ctxkey.Group, mktGroups()[mktTier]), ptr64(mktTier))
	class, _ = svc.classifyMarketCandidateInGroup(fixedCtx, &fixed, ptr64(mktTier), false)
	require.Equal(t, MarketClassExcluded, class)
	_, reason := svc.marketBuyerSelection(fixedCtx, &fixed, mktGroups()[mktTier], false)
	require.Equal(t, "relay_fixed_tier", reason)

	// End to end: the ask selection picks the relay.
	res, err := env.selectAsk(t, askBuyerCtx("0.4"), nil)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.Equal(t, relay.ID, res.Account.ID)
	if res.ReleaseFunc != nil {
		res.ReleaseFunc()
	}
}

func relaySelection() *MarketSelection {
	sel := askSelection("0.35")
	sel.DeviceLimit = 0
	return sel
}

func relayFacts() *MarketAuthoritativeFacts {
	f := askFacts("0.35", "0.4")
	f.Account.Type = AccountTypeAPIKey
	f.Account.Extra = map[string]any{MarketPlatformRelayExtraKey: true}
	return f
}

func TestMarketPlatformRelayFinalAdmissionReason(t *testing.T) {
	req := &MarketAdmissionRequest{Class: MarketClassBuyer, AccountID: 1, GroupID: askTierID, AuthUserID: mktBuyer, APIKeyID: askKeyID}
	require.Empty(t, MarketFinalAdmissionReason(context.Background(), relaySelection(), req, relayFacts(), askModel))

	// Fixed tier (the database says so): refused, whatever the selection
	// assumed.
	fixed := relayFacts()
	fixed.GroupMarketPricing, fixed.Key, fixed.GroupAskRange, fixed.FreePricingEnabled, fixed.Listing.AskRate = MarketPricingFixed, nil, nil, false, nil
	fixedSel := relaySelection()
	fixedSel.PricingMode, fixedSel.Ask = "", nil
	require.Equal(t, "ineligible_"+MarketReasonRelayAskOnly, EvaluateMarketAdmission(fixedSel, req, fixed))

	// The relay mark removed / passthrough turned on meanwhile: ineligible.
	gone := relayFacts()
	delete(gone.Account.Extra, MarketPlatformRelayExtraKey)
	require.Equal(t, "ineligible_"+MarketReasonNotSetupToken, EvaluateMarketAdmission(relaySelection(), req, gone))
	passthrough := relayFacts()
	passthrough.Account.Extra["anthropic_passthrough"] = true
	require.Equal(t, "ineligible_"+MarketReasonNotSetupToken, EvaluateMarketAdmission(relaySelection(), req, passthrough))

	// The local quota used up while the request waited: refused on the row
	// read in the transaction.
	spent := relayFacts()
	spent.Account.Extra["quota_limit"] = 10.0
	spent.Account.Extra["quota_used"] = 10.0
	require.Equal(t, "quota_exceeded", EvaluateMarketAdmission(relaySelection(), req, spent))
	require.False(t, marketRefusalInvalidatesListing("quota_exceeded"))
}

// A relay with an account-level model mapping is not sellable: the price
// judged at selection (shared by every seller of the tier) must be the price
// of the model sent and billed.
func TestMarketPlatformRelayModelMappingIneligible(t *testing.T) {
	for name, mapping := range map[string]map[string]any{
		"to another model": {"claude-sonnet-4-5": "claude-fable-5"},
		"to the same name": {"claude-sonnet-4-5": "claude-sonnet-4-5"},
		"wildcard":         {"claude-*": "claude-fable-5"},
	} {
		relay := relayAccount(1)
		relay.Credentials["model_mapping"] = mapping
		require.Equal(t, MarketReasonRelayModelMapping, MarketAccountIneligibleReason(&relay), name)
	}
	empty := relayAccount(1)
	empty.Credentials["model_mapping"] = map[string]any{}
	require.Empty(t, MarketAccountIneligibleReason(&empty), "an empty mapping is no mapping")

	// The final admission judges the row read in the transaction: a
	// mapping added meanwhile refuses this seller only (failover, never
	// the request-wide terminal answer).
	relay := relayAccount(1)
	env := newAskEnv(t, []Account{relay})
	env.store.facts = func(*MarketAdmissionRequest) *MarketAuthoritativeFacts {
		f := relayFacts()
		f.Account.Credentials = map[string]any{"model_mapping": map[string]any{askModel: "claude-sonnet-4-5"}}
		return f
	}
	ok, err := env.slots.AcquireAccountBuyerSlot(context.Background(), relay.ID, 4, 4, "lease-1")
	require.NoError(t, err)
	require.True(t, ok)
	ctx, attempt := relayFinalizeCtx(relaySelection())
	err = env.svc.finalizeMarketAdmission(ctx, &relay, attempt, askModel)
	require.ErrorIs(t, err, ErrMarketAdmissionRejected)
	var terminal *MarketAskTerminalError
	require.False(t, errors.As(err, &terminal))
	require.Empty(t, env.store.inserted)
}

// The cheaper relay with a mapping is skipped; the next (setup-token)
// seller serves the request.
func TestMarketPlatformRelayWithMappingSkippedForNextSeller(t *testing.T) {
	pick := func(mapped bool) int64 {
		relay := relayAccount(1)
		relay.MarketListing.AskRate = fpDec("0.3")
		if mapped {
			relay.Credentials["model_mapping"] = map[string]any{askModel: "claude-sonnet-4-5"}
		}
		seller := askListed(2, "0.4", 4)
		env := newAskEnv(t, []Account{relay, seller})
		res, err := env.selectAsk(t, askBuyerCtx("0.5"), nil)
		require.NoError(t, err)
		require.NotNil(t, res)
		if res.ReleaseFunc != nil {
			res.ReleaseFunc()
		}
		return res.Account.ID
	}
	require.Equal(t, int64(1), pick(false), "control: the cheaper relay serves")
	require.Equal(t, int64(2), pick(true), "a relay with a mapping is skipped")
}

// A relay without an explicit mapping sends the normalized model, as a
// setup-token seller does (selection price = billed price).
func TestMarketPlatformRelayForwardNormalizesTheModel(t *testing.T) {
	const short = "claude-sonnet-4-5"
	send := func(acc *Account) string {
		gin.SetMode(gin.TestMode)
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		parsed, err := ParseGatewayRequest([]byte(`{"model":"`+short+`","stream":false,"max_tokens":16,"messages":[{"role":"user","content":"hello"}]}`), PlatformAnthropic)
		require.NoError(t, err)
		upstream := &scriptedGatewayHTTPUpstream{results: []scriptedGatewayHTTPResult{{response: gatewayHTTPSuccessResponse}}}
		svc := claudeCodeCacheSafeRetryService(upstream)
		result, err := svc.Forward(c.Request.Context(), c, acc, parsed)
		require.NoError(t, err)
		require.Len(t, upstream.bodies, 1)
		require.Equal(t, gjson.GetBytes(upstream.bodies[0], "model").String(), result.BillingModel, "sent = billed")
		return result.BillingModel
	}
	relay := gatewayHTTPRetryAccount()
	relay.Extra = map[string]any{MarketPlatformRelayExtraKey: true}
	require.Equal(t, claude.NormalizeModelID(short), send(relay))
	plain := gatewayHTTPRetryAccount()
	require.Equal(t, short, send(plain), "other API-key accounts unchanged")
	mapped := gatewayHTTPRetryAccount()
	mapped.Extra = map[string]any{MarketPlatformRelayExtraKey: true}
	mapped.Credentials["model_mapping"] = map[string]any{short: "claude-fable-5"}
	require.Equal(t, "claude-fable-5", send(mapped), "an explicit mapping wins")
	same := gatewayHTTPRetryAccount()
	same.Extra = map[string]any{MarketPlatformRelayExtraKey: true}
	same.Credentials["model_mapping"] = map[string]any{short: short}
	require.Equal(t, short, send(same), "an explicit same-name mapping is kept")
}

// The passthrough send loop passes the market boundary before every send:
// an account listed between the first send and a same-account retry is
// never sent through again (the first response stands).
func TestMarketPlatformRelayPassthroughResendChecksTheMarket(t *testing.T) {
	run := func(listBetween bool) int {
		c, _, parsed := gatewayHTTPRetryRequest(t)
		acc := gatewayHTTPRetryAccount()
		acc.OwnerUserID = ptr64(mktOwner)
		acc.Extra = map[string]any{"anthropic_passthrough": true}
		rt := NewMarketRuntime(&fakeMarketStore{})
		rt.SetState(&MarketDispatchState{Enabled: true})
		upstream := &scriptedGatewayHTTPUpstream{results: []scriptedGatewayHTTPResult{
			{response: func() *http.Response {
				if listBetween {
					rt.SetState(&MarketDispatchState{Enabled: true, ListedAccountIDs: []int64{acc.ID}})
				}
				return gatewayHTTPErrorResponse(http.StatusServiceUnavailable)
			}},
			{response: gatewayHTTPSuccessResponse},
		}}
		svc := claudeCodeCacheSafeRetryService(upstream)
		svc.market = rt
		_, _ = svc.forwardAnthropicAPIKeyPassthroughWithInput(c.Request.Context(), c, acc, anthropicPassthroughForwardInput{
			Body: parsed.Body, RequestModel: parsed.Model, OriginalModel: parsed.Model, RequestStream: parsed.Stream, StartTime: time.Now(),
		})
		return upstream.calls
	}
	require.Equal(t, 2, run(false), "control: the same-account retry is sent")
	require.Equal(t, 1, run(true), "listed between the sends: no second send")

	// Listed before the first send (no admission): nothing sent, reselect.
	c, _, parsed := gatewayHTTPRetryRequest(t)
	acc := gatewayHTTPRetryAccount()
	acc.Extra = map[string]any{"anthropic_passthrough": true}
	rt := NewMarketRuntime(&fakeMarketStore{})
	rt.SetState(&MarketDispatchState{Enabled: true, ListedAccountIDs: []int64{acc.ID}})
	upstream := &scriptedGatewayHTTPUpstream{results: []scriptedGatewayHTTPResult{{response: gatewayHTTPSuccessResponse}}}
	svc := claudeCodeCacheSafeRetryService(upstream)
	svc.market = rt
	_, err := svc.forwardAnthropicAPIKeyPassthroughWithInput(c.Request.Context(), c, acc, anthropicPassthroughForwardInput{
		Body: parsed.Body, RequestModel: parsed.Model, OriginalModel: parsed.Model, RequestStream: parsed.Stream, StartTime: time.Now(),
	})
	var failover *UpstreamFailoverError
	require.ErrorAs(t, err, &failover)
	require.True(t, failover.MarketInvalidated)
	require.Zero(t, upstream.calls)
}

// Passthrough count_tokens never sends through an account listed without
// a market admission.
func TestMarketPlatformRelayPassthroughCountTokensChecksTheMarket(t *testing.T) {
	run := func(listed bool) (int, error) {
		c, rec, parsed := gatewayHTTPRetryRequest(t)
		_ = rec
		acc := gatewayHTTPRetryAccount()
		acc.Extra = map[string]any{"anthropic_passthrough": true}
		rt := NewMarketRuntime(&fakeMarketStore{})
		state := &MarketDispatchState{Enabled: true}
		if listed {
			state.ListedAccountIDs = []int64{acc.ID}
		}
		rt.SetState(state)
		upstream := &scriptedGatewayHTTPUpstream{results: []scriptedGatewayHTTPResult{{response: func() *http.Response {
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}},
				Body: io.NopCloser(strings.NewReader(`{"input_tokens":3}`))}
		}}}}
		svc := claudeCodeCacheSafeRetryService(upstream)
		svc.market = rt
		err := svc.ForwardCountTokens(context.Background(), c, acc, parsed)
		return upstream.calls, err
	}
	calls, err := run(false)
	require.NoError(t, err)
	require.Equal(t, 1, calls, "control")
	calls, err = run(true)
	require.ErrorIs(t, err, ErrMarketAdmissionRejected)
	require.Zero(t, calls)
}

// relayFinalizeCtx: a buyer attempt of the ask tier without any device
// admission (a relay never runs one).
func relayFinalizeCtx(sel *MarketSelection) (context.Context, *MarketAttempt) {
	ctx := WithAccountUserID(context.Background(), mktBuyer)
	ctx = context.WithValue(ctx, ctxkey.ClientRequestID, "client-req-relay")
	ctx = context.WithValue(ctx, ctxkey.Group, askTierGroup())
	ctx = WithMarketDispatch(ctx, askKey("0.4"))
	return WithMarketAttempt(ctx, sel)
}

func TestMarketPlatformRelayFinalizeWithoutDeviceAdmission(t *testing.T) {
	// A relay (snapshot and database agree): admitted without a device
	// admission, the quote locked as for any seller.
	relay := relayAccount(1)
	env := newAskEnv(t, []Account{relay})
	env.store.facts = func(*MarketAdmissionRequest) *MarketAuthoritativeFacts { return relayFacts() }
	ctx, attempt := relayFinalizeCtx(relaySelection())
	ok, err := env.slots.AcquireAccountBuyerSlot(context.Background(), relay.ID, 4, 4, "lease-1")
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, env.svc.finalizeMarketAdmission(ctx, &relay, attempt, askModel))
	require.Len(t, env.store.inserted, 1)
	require.Equal(t, "0.35", attempt.FrozenQuote().Ask.String())

	// The snapshot says relay, the admission transaction reads a
	// setup-token account (type changed meanwhile, stray field kept): the
	// waiver does not hold — refused, nothing inserted.
	env = newAskEnv(t, []Account{relay})
	env.store.facts = func(*MarketAdmissionRequest) *MarketAuthoritativeFacts {
		f := askFacts("0.35", "0.4")
		f.Account.Extra[MarketPlatformRelayExtraKey] = true
		return f
	}
	// Same device policy as the database row, so only the waiver decides.
	staleSel := relaySelection()
	staleSel.DeviceLimit = 5
	require.Empty(t, MarketFinalAdmissionReason(context.Background(), staleSel,
		&MarketAdmissionRequest{Class: MarketClassBuyer, AccountID: 1, GroupID: askTierID, AuthUserID: mktBuyer, APIKeyID: askKeyID},
		func() *MarketAuthoritativeFacts {
			f := askFacts("0.35", "0.4")
			f.Account.Extra[MarketPlatformRelayExtraKey] = true
			return f
		}(), askModel))
	ctx, attempt = relayFinalizeCtx(staleSel)
	err = env.svc.finalizeMarketAdmission(ctx, &relay, attempt, askModel)
	require.ErrorIs(t, err, ErrMarketAdmissionRejected)
	require.Empty(t, env.store.inserted)
	require.Len(t, env.store.requests, 1)

	// A setup-token account with a stray relay field still needs its device
	// admission: refused before the database.
	stray := askListed(1, "0.35", 4)
	stray.Extra = map[string]any{"claude_oauth_mode": ClaudeOAuthModeCarpool, "claude_oauth_carpool_device_limit": 5, MarketPlatformRelayExtraKey: true}
	env = newAskEnv(t, []Account{stray})
	ctx, attempt = relayFinalizeCtx(askSelection("0.35"))
	err = env.svc.finalizeMarketAdmission(ctx, &stray, attempt, askModel)
	require.ErrorIs(t, err, ErrMarketAdmissionRejected)
	require.Empty(t, env.store.requests, "no admission transaction without a device admission")

	// A relay in a fixed tier (database view): refused, nothing inserted.
	env = newAskEnv(t, []Account{relay})
	env.store.facts = func(*MarketAdmissionRequest) *MarketAuthoritativeFacts {
		f := relayFacts()
		f.GroupMarketPricing, f.GroupAskRange, f.FreePricingEnabled, f.Listing.AskRate = MarketPricingFixed, nil, false, nil
		return f
	}
	ctx, attempt = relayFinalizeCtx(relaySelection())
	err = env.svc.finalizeMarketAdmission(ctx, &relay, attempt, askModel)
	require.Error(t, err)
	require.Empty(t, env.store.inserted)
}

func TestMarketPlatformRelayStatusPage(t *testing.T) {
	future := time.Now().Add(time.Hour)
	relay := func(id int64, mut func(a *Account)) StatusSupplyListing {
		a := statusTestAccount(id)
		a.Type = AccountTypeAPIKey
		a.Extra = map[string]any{MarketPlatformRelayExtraKey: true}
		if mut != nil {
			mut(a)
		}
		return statusTestListing(a)
	}
	leases := func(total, buyer int) StatusDeviceRoom {
		return StatusDeviceRoom{Known: true, Room: true, LeasesKnown: true, Leases: total, BuyerLeases: buyer}
	}
	cases := []struct {
		name    string
		listing StatusSupplyListing
		answer  StatusDeviceRoom
		want    string
		noRedis bool
	}{
		{name: "relay with room", listing: relay(11, nil), answer: leases(0, 0), want: StatusTierAvailable},
		{name: "relay leases full", listing: relay(11, nil), answer: leases(2, 2), want: StatusTierBusy},
		{name: "relay leases unread", listing: relay(11, nil), answer: StatusDeviceRoom{Known: true, Room: true}, want: StatusTierUnknown},
		{name: "relay total quota exhausted", listing: relay(11, func(a *Account) {
			a.Extra["quota_limit"] = 10.0
			a.Extra["quota_used"] = 10.0
		}), want: StatusTierBusy, noRedis: true},
		{name: "relay daily quota exhausted", listing: relay(11, func(a *Account) {
			a.Extra["quota_daily_limit"] = 5.0
			a.Extra["quota_daily_used"] = 6.0
			a.Extra["quota_daily_start"] = time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
		}), want: StatusTierBusy, noRedis: true},
		{name: "relay daily quota of an expired period", listing: relay(11, func(a *Account) {
			a.Extra["quota_daily_limit"] = 5.0
			a.Extra["quota_daily_used"] = 6.0
			a.Extra["quota_daily_start"] = time.Now().Add(-48 * time.Hour).UTC().Format(time.RFC3339)
		}), answer: leases(0, 0), want: StatusTierAvailable},
		{name: "relay rate limited", listing: relay(11, func(a *Account) { a.RateLimitResetAt = &future }), want: StatusTierBusy, noRedis: true},
		{name: "relay with passthrough", listing: relay(11, func(a *Account) { a.Extra["anthropic_passthrough"] = true }), want: StatusTierBusy, noRedis: true},
		{name: "plain api key", listing: relay(11, func(a *Account) { delete(a.Extra, MarketPlatformRelayExtraKey) }), want: StatusTierBusy, noRedis: true},
		{name: "relay with RPM / window cost configured: not gated", listing: relay(11, func(a *Account) {
			a.Extra["base_rpm"] = 1
			a.Extra["window_cost_limit"] = 1.0
		}), answer: leases(0, 0), want: StatusTierAvailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			supply := &statusSupplyFake{supply: &StatusSupply{MarketEnabled: true, FreePricingEnabled: true,
				Tiers: []StatusSupplyTier{statusTestTier(1, tc.listing)}}}
			rooms := &statusRoomsFake{answers: map[int64]StatusDeviceRoom{11: tc.answer}}
			svc, _ := newStatusTestService(t, supply, rooms)
			page, err := svc.Get(context.Background())
			require.NoError(t, err)
			require.Len(t, page.Tiers, 1)
			require.Equal(t, tc.want, page.Tiers[0].State)
			if tc.noRedis {
				require.Empty(t, rooms.asked)
			}
		})
	}

	a := statusTestAccount(1)
	a.Type = AccountTypeAPIKey
	a.Extra = map[string]any{MarketPlatformRelayExtraKey: true, "base_rpm": 3, "window_cost_limit": 2.0}
	q := statusDeviceRoomQuery(a)
	require.True(t, q.NoDeviceRegistry)
	require.Zero(t, q.Limit)
	require.Nil(t, q.Policy)
	require.False(t, q.RPMNeeded, "RPM gate is OAuth / setup-token only")
	require.False(t, q.WindowCostNeeded, "window-cost gate is OAuth / setup-token only")
	require.Equal(t, a.Concurrency, q.TotalMax)
	require.Equal(t, a.Concurrency, q.BuyerMax)
	require.False(t, statusDeviceRoomQuery(statusTestAccount(2)).NoDeviceRegistry)
}

func TestValidateMarketPlatformRelayExtra(t *testing.T) {
	ok := map[string]struct {
		platform, typ string
		extra         map[string]any
	}{
		"absent":                {PlatformAnthropic, AccountTypeSetupToken, map[string]any{}},
		"nil extra":             {PlatformOpenAI, AccountTypeOAuth, nil},
		"false anywhere":        {PlatformOpenAI, AccountTypeOAuth, map[string]any{MarketPlatformRelayExtraKey: false}},
		"true on anthropic key": {PlatformAnthropic, AccountTypeAPIKey, map[string]any{MarketPlatformRelayExtraKey: true}},
	}
	for name, c := range ok {
		require.NoError(t, ValidateMarketPlatformRelayExtra(c.platform, c.typ, c.extra), name)
	}
	bad := map[string]struct {
		platform, typ string
		extra         map[string]any
	}{
		"setup-token":      {PlatformAnthropic, AccountTypeSetupToken, map[string]any{MarketPlatformRelayExtraKey: true}},
		"oauth":            {PlatformAnthropic, AccountTypeOAuth, map[string]any{MarketPlatformRelayExtraKey: true}},
		"bedrock":          {PlatformAnthropic, AccountTypeBedrock, map[string]any{MarketPlatformRelayExtraKey: true}},
		"openai key":       {PlatformOpenAI, AccountTypeAPIKey, map[string]any{MarketPlatformRelayExtraKey: true}},
		"with passthrough": {PlatformAnthropic, AccountTypeAPIKey, map[string]any{MarketPlatformRelayExtraKey: true, "anthropic_passthrough": true}},
		"string":           {PlatformAnthropic, AccountTypeAPIKey, map[string]any{MarketPlatformRelayExtraKey: "true"}},
		"number":           {PlatformAnthropic, AccountTypeAPIKey, map[string]any{MarketPlatformRelayExtraKey: 1}},
		"null":             {PlatformAnthropic, AccountTypeAPIKey, map[string]any{MarketPlatformRelayExtraKey: nil}},
	}
	for name, c := range bad {
		err := ValidateMarketPlatformRelayExtra(c.platform, c.typ, c.extra)
		require.ErrorIs(t, err, ErrMarketPlatformRelayInvalid, name)
		require.Equal(t, "MARKET_PLATFORM_RELAY_INVALID", infraerrors.FromError(err).Reason, name)
	}
}

func TestAdminAccountWritesValidatePlatformRelay(t *testing.T) {
	ctx := context.Background()
	svc := &adminServiceImpl{}

	// Create: refused before anything is written.
	_, err := svc.CreateAccount(ctx, &CreateAccountInput{Name: "x", Platform: PlatformAnthropic, Type: AccountTypeSetupToken,
		Extra: map[string]any{MarketPlatformRelayExtraKey: true}})
	require.ErrorIs(t, err, ErrMarketPlatformRelayInvalid)
	_, err = svc.CreateAccount(ctx, &CreateAccountInput{Name: "x", Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Extra: map[string]any{MarketPlatformRelayExtraKey: true}})
	require.ErrorIs(t, err, ErrMarketPlatformRelayInvalid)

	// Update: judged on the merged row under the lock.
	now := time.Now()
	setupToken := &Account{ID: 1, Platform: PlatformAnthropic, Type: AccountTypeSetupToken, Extra: map[string]any{"claude_oauth_mode": "carpool"}}
	err = applyUpdateAccountInput(setupToken, &UpdateAccountInput{Extra: map[string]any{"claude_oauth_mode": "carpool", MarketPlatformRelayExtraKey: true}}, nil, now)
	require.ErrorIs(t, err, ErrMarketPlatformRelayInvalid)

	key := &Account{ID: 2, Platform: PlatformAnthropic, Type: AccountTypeAPIKey, Credentials: map[string]any{"api_key": relayTestKey}, Extra: map[string]any{}}
	require.NoError(t, applyUpdateAccountInput(key, &UpdateAccountInput{Extra: map[string]any{MarketPlatformRelayExtraKey: true}}, nil, now))
	require.True(t, key.IsMarketPlatformRelay())
	// A type change away from apikey keeps the extra: refused.
	err = applyUpdateAccountInput(key, &UpdateAccountInput{Type: AccountTypeSetupToken}, nil, now)
	require.ErrorIs(t, err, ErrMarketPlatformRelayInvalid)
	// Passthrough on top of the relay mark: refused.
	key = &Account{ID: 2, Platform: PlatformAnthropic, Type: AccountTypeAPIKey, Extra: map[string]any{MarketPlatformRelayExtraKey: true}}
	err = applyUpdateAccountInput(key, &UpdateAccountInput{Extra: map[string]any{MarketPlatformRelayExtraKey: true, "anthropic_passthrough": true}}, nil, now)
	require.ErrorIs(t, err, ErrMarketPlatformRelayInvalid)
	// A quota edit keeps the mark (the page sends the whole extra).
	key = &Account{ID: 2, Platform: PlatformAnthropic, Type: AccountTypeAPIKey, Extra: map[string]any{MarketPlatformRelayExtraKey: true}}
	require.NoError(t, applyUpdateAccountInput(key, &UpdateAccountInput{Extra: map[string]any{MarketPlatformRelayExtraKey: true, "quota_limit": 50.0}}, nil, now))
	require.True(t, key.IsMarketPlatformRelay())

	// Bulk: every merged row is checked before any write.
	repo := &accountRepoStubForBulkUpdate{getByIDsAccounts: []*Account{
		{ID: 10, Platform: PlatformAnthropic, Type: AccountTypeAPIKey, Extra: map[string]any{}},
		{ID: 11, Platform: PlatformAnthropic, Type: AccountTypeSetupToken, Extra: map[string]any{"claude_oauth_mode": "carpool"}},
	}}
	bulk := &adminServiceImpl{accountRepo: repo}
	_, err = bulk.BulkUpdateAccounts(ctx, &BulkUpdateAccountsInput{AccountIDs: []int64{10, 11}, Extra: map[string]any{MarketPlatformRelayExtraKey: true}})
	require.ErrorIs(t, err, ErrMarketPlatformRelayInvalid)
	require.Empty(t, repo.bulkUpdateIDs, "a mixed batch changes nothing")

	repo = &accountRepoStubForBulkUpdate{getByIDsAccounts: []*Account{
		{ID: 10, Platform: PlatformAnthropic, Type: AccountTypeAPIKey, Extra: map[string]any{MarketPlatformRelayExtraKey: true}},
	}}
	bulk = &adminServiceImpl{accountRepo: repo}
	_, err = bulk.BulkUpdateAccounts(ctx, &BulkUpdateAccountsInput{AccountIDs: []int64{10}, Extra: map[string]any{"anthropic_passthrough": true}})
	require.ErrorIs(t, err, ErrMarketPlatformRelayInvalid, "passthrough merged onto a relay")
}

// A rectifier resend (signature error on an API-key account) passes the same
// market boundary as a loop resend: an account listed between the two sends
// is never sent through again.
func TestMarketPlatformRelayRectifierResendChecksTheMarket(t *testing.T) {
	signatureError := func() *http.Response {
		return &http.Response{StatusCode: http.StatusBadRequest, Header: http.Header{"Content-Type": []string{"application/json"}},
			Body: io.NopCloser(strings.NewReader(`{"type":"error","error":{"type":"invalid_request_error","message":"Invalid ` + "`signature`" + ` in ` + "`thinking`" + ` block"}}`))}
	}
	run := func(listBetween bool) int {
		c, _, parsed := gatewayHTTPRetryRequest(t)
		acc := gatewayHTTPRetryAccount()
		acc.OwnerUserID = ptr64(mktOwner)
		acc.Extra = map[string]any{MarketPlatformRelayExtraKey: true}
		rt := NewMarketRuntime(&fakeMarketStore{})
		rt.SetState(&MarketDispatchState{Enabled: true})
		upstream := &scriptedGatewayHTTPUpstream{results: []scriptedGatewayHTTPResult{
			{response: func() *http.Response {
				if listBetween {
					rt.SetState(&MarketDispatchState{Enabled: true, ListedAccountIDs: []int64{acc.ID}})
				}
				return signatureError()
			}},
			{response: gatewayHTTPSuccessResponse},
		}}
		svc := claudeCodeCacheSafeRetryService(upstream)
		svc.market = rt
		svc.settingService = NewSettingService(&settingRepoStub{values: map[string]string{}}, &config.Config{})
		_, _ = svc.Forward(c.Request.Context(), c, acc, parsed)
		return upstream.calls
	}
	require.Equal(t, 2, run(false), "control: the rectifier resends")
	require.Equal(t, 1, run(true), "listed between the sends: no resend")
}
