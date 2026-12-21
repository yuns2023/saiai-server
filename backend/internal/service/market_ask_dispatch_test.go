//go:build unit

package service

import (
	"context"
	"errors"
	"math"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

// Free pricing (B), BE2: ask selection, locked-quote final admission and
// the gateway outcomes (unit level; the repository side is covered by the
// integration tests).

const (
	askTierID = int64(40)
	askKeyID  = int64(78)
	askModel  = "claude-fable-5"
)

func askTierGroup() *Group {
	plan := "max"
	return &Group{ID: askTierID, Name: "T1-Ask", Platform: PlatformAnthropic, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard,
		RateMultiplier: 1, MarketTier: true, MarketPlan: &plan, MarketPricing: MarketPricingAsk,
		MarketAskMin: fpDec("0.3"), MarketAskMax: fpDec("0.6"), MarketAskStep: fpDec("0.05"), Hydrated: true}
}

func askGroups() map[int64]*Group {
	g := mktGroups()
	g[askTierID] = askTierGroup()
	return g
}

// askListed is a listed account of the ask tier with the given ask and
// concurrency.
func askListed(id int64, ask string, concurrency int) Account {
	a := mktListedAccount(id)
	a.Concurrency = concurrency
	a.MarketGroupIDs = []int64{askTierID}
	a.MarketListing = &AccountMarketListing{GroupID: askTierID, OwnerUserID: mktOwner, Version: 3, AskRate: fpDec(ask)}
	return a
}

// askSlotCache: the dual slot store plus controllable load reads.
type askSlotCache struct {
	*dualSlotCache
	mu       sync.Mutex
	loadErr  error
	loadRate map[int64]int // overrides the computed load rate (stale reads)
	waiting  map[int64]int
}

func (c *askSlotCache) GetAccountsLoadBatch(ctx context.Context, accounts []AccountWithConcurrency) (map[int64]*AccountLoadInfo, error) {
	c.mu.Lock()
	loadErr := c.loadErr
	c.mu.Unlock()
	if loadErr != nil {
		return nil, loadErr
	}
	out, err := c.dualSlotCache.GetAccountsLoadBatch(ctx, accounts)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for id, info := range out {
		if rate, ok := c.loadRate[id]; ok {
			info.LoadRate = rate
		}
		info.WaitingCount = c.waiting[id]
	}
	return out, nil
}

func (c *askSlotCache) GetAccountWaitingCount(_ context.Context, id int64) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.waiting[id], nil
}

type askEnv struct {
	*marketEnv
	slots *askSlotCache
}

// unfilteredAskAccountRepo returns every configured account regardless of
// IsSchedulable, simulating a stale scheduler snapshot so marketAskCandidates'
// own seller-activity guard is directly tested.
type unfilteredAskAccountRepo struct {
	*mockAccountRepoForPlatform
}

func (r *unfilteredAskAccountRepo) ListSchedulableByGroupIDAndPlatforms(_ context.Context, _ int64, _ []string) ([]Account, error) {
	return append([]Account(nil), r.accounts...), nil
}

func (r *unfilteredAskAccountRepo) ListSchedulableByGroupIDAndPlatform(_ context.Context, _ int64, _ string) ([]Account, error) {
	return append([]Account(nil), r.accounts...), nil
}

func newAskEnv(t *testing.T, accounts []Account) *askEnv {
	t.Helper()
	env := newMarketEnv(t, accounts)
	slots := &askSlotCache{dualSlotCache: env.slots, waiting: map[int64]int{}, loadRate: map[int64]int{}}
	env.svc.concurrencyService = NewConcurrencyService(slots)
	env.svc.groupRepo = &mockGroupRepoForGateway{groups: askGroups()}
	env.svc.cfg.Gateway.Scheduling.FallbackMaxWaiting = 2
	env.svc.cfg.Gateway.Scheduling.FallbackWaitTimeout = 30 * time.Second
	env.rt.SetState(askState(true, true, accounts))
	return &askEnv{marketEnv: env, slots: slots}
}

// askState is the registry poll of the given listed accounts.
func askState(enabled, freePricing bool, accounts []Account) *MarketDispatchState {
	st := &MarketDispatchState{Enabled: enabled, FreePricingEnabled: freePricing}
	now := time.Now()
	for i := range accounts {
		a := &accounts[i]
		st.ListedAccountIDs = append(st.ListedAccountIDs, a.ID)
		if a.MarketListing != nil {
			if MarketAskSellerActive(a, a.MarketListing.OwnerUserID, now) {
				st.ListedQuotes = append(st.ListedQuotes, MarketListedQuote{AccountID: a.ID, GroupID: a.MarketListing.GroupID, AskRate: a.MarketListing.AskRate})
			} else {
				st.InactiveListedAccountIDs = append(st.InactiveListedAccountIDs, a.ID)
			}
		}
	}
	return st
}

func askKey(capRate string) *APIKey {
	gid := askTierID
	key := &APIKey{ID: askKeyID, UserID: mktBuyer, GroupID: &gid, Group: askTierGroup(), User: &User{ID: mktBuyer, Status: StatusActive}}
	if capRate != "" {
		key.MarketMaxRate = fpDec(capRate)
	}
	return key
}

func askBuyerCtx(capRate string) context.Context {
	ctx := WithAccountUserID(context.Background(), mktBuyer)
	ctx = WithAccountAPIKeyID(ctx, askKeyID)
	ctx = context.WithValue(ctx, ctxkey.Group, askTierGroup())
	return WithMarketDispatch(ctx, askKey(capRate))
}

func (e *askEnv) selectAsk(t *testing.T, ctx context.Context, excluded map[int64]struct{}) (*AccountSelectionResult, error) {
	t.Helper()
	gid := askTierID
	return e.svc.SelectAccountWithLoadAwareness(ctx, &gid, "", askModel, excluded, "")
}

// fill takes every slot of an account (another buyer's leases).
func (e *askEnv) fill(t *testing.T, id int64, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		ok, err := e.slots.AcquireAccountBuyerSlot(context.Background(), id, n, n, "other-"+strings.Repeat("x", i+1))
		require.NoError(t, err)
		require.True(t, ok)
	}
}

// ---- comparator ----

func TestMarketAskComparatorOrder(t *testing.T) {
	mk := func(id int64, ask string, priority int, affinity bool, load int) *marketAskCandidate {
		return &marketAskCandidate{account: &Account{ID: id, Priority: priority}, ask: decimal.RequireFromString(ask), affinity: affinity, loadRate: load}
	}
	// Ask beats everything; priority, affinity and load only within one ask.
	require.True(t, marketAskLess(mk(1, "0.3", 9, false, 99), mk(2, "0.35", 1, true, 0)))
	require.True(t, marketAskLess(mk(1, "0.3", 1, false, 99), mk(2, "0.30", 2, true, 0)), "same ask: priority first")
	require.True(t, marketAskLess(mk(1, "0.3", 1, true, 99), mk(2, "0.3", 1, false, 0)), "same ask and priority: device affinity")
	require.True(t, marketAskLess(mk(1, "0.3", 1, false, 10), mk(2, "0.3", 1, false, 20)), "then load")
	require.False(t, marketAskLess(mk(1, "0.3", 1, false, 10), mk(2, "0.3", 1, false, 10)), "full tie: the random draw decides")
}

// ---- selection ----

// E2E 1: seller A (ask 0.3) has no slot, seller B (ask 0.4) is free: a new
// session is served by B at once, never a wait on A.
func TestMarketAskTriesEverySlotBeforeWaiting(t *testing.T) {
	env := newAskEnv(t, []Account{askListed(1, "0.3", 1), askListed(2, "0.4", 1)})
	env.fill(t, 1, 1)
	res, err := env.selectAsk(t, askBuyerCtx("0.5"), nil)
	require.NoError(t, err)
	require.True(t, res.Acquired, "an immediate slot, no wait plan")
	require.Equal(t, int64(2), res.Account.ID)
	require.Nil(t, res.WaitPlan)
	require.Equal(t, MarketPricingAsk, res.Market.PricingMode)
	require.Equal(t, "0.4", res.Market.Ask.String(), "the quote the candidate was selected with")
	require.NotEmpty(t, res.Market.LeaseID)
	res.ReleaseFunc()

	// Both free: the cheaper one, whatever its load / priority.
	env = newAskEnv(t, []Account{askListed(1, "0.3", 2), askListed(2, "0.4", 2)})
	b := env.svc.accountRepo.(*mockAccountRepoForPlatform)
	b.accounts[0].Priority, b.accounts[1].Priority = 9, 1
	for i := 0; i < 20; i++ {
		res, err = env.selectAsk(t, askBuyerCtx("0.5"), nil)
		require.NoError(t, err)
		require.Equal(t, int64(1), res.Account.ID, "ask first, priority only within one ask")
		res.ReleaseFunc()
	}

	// A stale LoadRate ≥ 100 never skips a slot try.
	env.slots.loadRate[1] = 150
	res, err = env.selectAsk(t, askBuyerCtx("0.5"), nil)
	require.NoError(t, err)
	require.True(t, res.Acquired)
	require.Equal(t, int64(1), res.Account.ID)
	res.ReleaseFunc()
}

func TestMarketAskWaitPlans(t *testing.T) {
	env := newAskEnv(t, []Account{askListed(1, "0.3", 1), askListed(2, "0.4", 1)})
	env.fill(t, 1, 1)
	env.fill(t, 2, 1)
	ctx := askBuyerCtx("0.5")
	res, err := env.selectAsk(t, ctx, nil)
	require.NoError(t, err)
	require.False(t, res.Acquired)
	require.NotNil(t, res.WaitPlan)
	require.Equal(t, int64(1), res.Account.ID, "all full: wait on the cheapest")
	require.Same(t, res.Market, res.WaitPlan.Market, "the wait plan and the result share one MarketSelection")
	require.Equal(t, 2, res.WaitPlan.MaxWaiting)

	// The cheap queue is full, the pricier one has room: queue there.
	env.slots.waiting[1] = 2
	res, err = env.selectAsk(t, ctx, nil)
	require.NoError(t, err)
	require.Equal(t, int64(2), res.Account.ID)
	require.NotNil(t, res.WaitPlan)

	// Every queue at or below the cap is full: the existing 429, never
	// NO_SELLER_UNDER_CAP.
	env.slots.waiting[2] = 2
	_, err = env.selectAsk(t, ctx, nil)
	require.ErrorIs(t, err, ErrMarketAskQueueFull)
	require.NotErrorIs(t, err, ErrMarketNoSellerUnderCap)

	// Enqueue race: the plan's queue filled after the read; the account is
	// never offered as a wait plan again (its slot still is tried).
	env.slots.waiting = map[int64]int{}
	res, err = env.selectAsk(t, ctx, nil)
	require.NoError(t, err)
	require.Equal(t, int64(1), res.Account.ID)
	require.True(t, MarkMarketAskWaitRace(ctx, res))
	require.False(t, MarkMarketAskWaitRace(ctx, res), "a second race on the same plan keeps the 429")
	res, err = env.selectAsk(t, ctx, nil)
	require.NoError(t, err)
	require.Equal(t, int64(2), res.Account.ID, "reselect after the race")
	require.True(t, MarkMarketAskWaitRace(ctx, res))
	_, err = env.selectAsk(t, ctx, nil)
	require.ErrorIs(t, err, ErrMarketAskQueueFull, "both raced: the queue-full answer")
	// A freed slot is still taken immediately.
	require.NoError(t, env.slots.ReleaseAccountBuyerSlot(context.Background(), 2, "other-x"))
	res, err = env.selectAsk(t, ctx, nil)
	require.NoError(t, err)
	require.True(t, res.Acquired)
	require.Equal(t, int64(2), res.Account.ID)
	res.ReleaseFunc()

	// A plain (fixed-tier) wait plan never takes the race path.
	require.False(t, MarkMarketAskWaitRace(ctx, &AccountSelectionResult{Account: &Account{ID: 9}, Market: &MarketSelection{Class: MarketClassBuyer}}))
}

func TestMarketAskNoSellerUnderCapGating(t *testing.T) {
	env := newAskEnv(t, []Account{askListed(1, "0.45", 2), askListed(2, "0.5", 2)})
	_, err := env.selectAsk(t, askBuyerCtx("0.4"), nil)
	require.ErrorIs(t, err, ErrMarketNoSellerUnderCap)
	require.ErrorIs(t, err, ErrNoAvailableAccounts)

	res, err := env.selectAsk(t, askBuyerCtx("0.45"), nil)
	require.NoError(t, err, "ask == cap qualifies")
	require.Equal(t, int64(1), res.Account.ID)
	res.ReleaseFunc()

	// Market off / free pricing off / unpriced model: their own reasons,
	// decided before the (then empty) candidate list.
	var unavailable *MarketAskUnavailableError
	env.rt.SetState(&MarketDispatchState{Enabled: false, FreePricingEnabled: true, ListedAccountIDs: []int64{1, 2}})
	_, err = env.selectAsk(t, askBuyerCtx("0.4"), nil)
	require.ErrorAs(t, err, &unavailable)
	require.Equal(t, marketRefusalMarketDisabled, unavailable.Reason)
	require.NotErrorIs(t, err, ErrMarketNoSellerUnderCap)
	env.rt.SetState(&MarketDispatchState{Enabled: true, FreePricingEnabled: false, ListedAccountIDs: []int64{1, 2}})
	_, err = env.selectAsk(t, askBuyerCtx("0.4"), nil)
	require.ErrorAs(t, err, &unavailable)
	require.Equal(t, marketRefusalFreePricingDisabled, unavailable.Reason)
	require.NotErrorIs(t, err, ErrMarketNoSellerUnderCap)
	env.rt.SetState(&MarketDispatchState{Enabled: true, FreePricingEnabled: true, ListedAccountIDs: []int64{1, 2}})
	zero := askTierGroup()
	zero.ModelRateMultipliers = map[string]float64{askModel: 0}
	gid := askTierID
	key := askKey("0.4")
	key.Group = zero
	ctx := WithMarketDispatch(context.WithValue(WithAccountUserID(context.Background(), mktBuyer), ctxkey.Group, zero), key)
	_, err = env.svc.SelectAccountWithLoadAwareness(ctx, &gid, "", askModel, nil, "")
	require.ErrorAs(t, err, &unavailable)
	require.Equal(t, marketRefusalNotPriced, unavailable.Reason)
	require.NotErrorIs(t, err, ErrMarketNoSellerUnderCap)

	// No final admission on the path (count_tokens, Ops): plain "no accounts".
	_, err = env.svc.SelectAccountWithLoadAwareness(context.WithValue(WithAccountUserID(context.Background(), mktBuyer), ctxkey.Group, askTierGroup()),
		&gid, "", askModel, nil, "")
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	require.NotErrorIs(t, err, ErrMarketNoSellerUnderCap)
	require.False(t, errors.As(err, &unavailable))

	// A key without cap (the handler answers 403 first; selection guard).
	_, err = env.selectAsk(t, askBuyerCtx(""), nil)
	require.ErrorIs(t, err, ErrMarketAskCapMissing)

	// Temporary automatic cooldowns (rate limit, overload, temp-unschedulable)
	// at or below the cap still count as live sellers: the generic selection
	// failure, not NO_SELLER.
	future := time.Now().Add(5 * time.Minute)
	for _, mutate := range []func(*Account){
		func(a *Account) { a.RateLimitResetAt = &future },
		func(a *Account) { a.OverloadUntil = &future },
		func(a *Account) { a.TempUnschedulableUntil = &future },
	} {
		limited := askListed(3, "0.35", 2)
		mutate(&limited)
		env = newAskEnv(t, []Account{limited, askListed(4, "0.6", 2)})
		_, err = env.selectAsk(t, askBuyerCtx("0.4"), nil)
		require.ErrorIs(t, err, ErrNoAvailableAccounts)
		require.NotErrorIs(t, err, ErrMarketNoSellerUnderCap)
	}

	// Persistently stopped or structurally ineligible listings stay marked
	// listed for sharing isolation, but never block MARKET_NO_SELLER_UNDER_CAP
	// when live sellers all quote above the cap — even if a stale scheduler
	// cache still returns them in accounts.
	past := time.Now().Add(-time.Minute)
	otherOwner := mktOwner + 99
	for name, mutate := range map[string]func(*Account){
		"status_error":    func(a *Account) { a.Status = StatusError },
		"status_disabled": func(a *Account) { a.Status = StatusDisabled },
		"schedulable_off": func(a *Account) { a.Schedulable = false },
		"owner_paused":    func(a *Account) { a.OwnerPausedAt = &past },
		"owner_withdraw":  func(a *Account) { a.OwnerWithdrawRequestedAt = &past },
		"self_no_proxy":   func(a *Account) { a.SelfOnboarded = true; a.ProxyID = nil; a.Proxy = nil },
		"expired":         func(a *Account) { a.AutoPauseOnExpired = true; a.ExpiresAt = &past },
		"concurrency_0":   func(a *Account) { a.Concurrency = 0 },
		"pinned_mode":     func(a *Account) { a.Extra["claude_oauth_mode"] = ClaudeOAuthModePinned },
		"owner_mismatch":  func(a *Account) { a.OwnerUserID = &otherOwner },
		"token_disabled": func(a *Account) {
			a.Extra["claude_oauth_disable_token_refresh"] = true
			a.Extra["claude_oauth_token_disable_before_expiry_minutes"] = 10
			a.Credentials["expires_at"] = strconv.FormatInt(time.Now().Add(5*time.Minute).Unix(), 10)
		},
	} {
		zombie := askListed(3, "0.35", 2)
		mutate(&zombie)
		live := askListed(4, "0.6", 2)
		env = newAskEnv(t, []Account{zombie, live})
		// Inject a stale scheduler cache snapshot that still returns zombie
		// so marketAskCandidates itself is exercised, not only ListedQuotes.
		env.svc.accountRepo = &unfilteredAskAccountRepo{
			mockAccountRepoForPlatform: env.svc.accountRepo.(*mockAccountRepoForPlatform),
		}
		require.True(t, env.rt.IsListed(zombie.ID), "%s: listing remains shared", name)
		_, err = env.selectAsk(t, askBuyerCtx("0.4"), nil)
		require.ErrorIs(t, err, ErrMarketNoSellerUnderCap, name)
	}

	// Owner disabled/deleted in DB: scheduler snapshot has no users.status so
	// accounts still carries the active account, while the registry poll puts
	// it in InactiveListedAccountIDs (and omits it from ListedQuotes).
	ownerOff := askListed(3, "0.35", 2)
	live := askListed(4, "0.6", 2)
	env = newAskEnv(t, []Account{ownerOff, live})
	st := askState(true, true, []Account{live})
	st.ListedAccountIDs = append(st.ListedAccountIDs, ownerOff.ID)
	st.InactiveListedAccountIDs = []int64{ownerOff.ID}
	env.rt.SetState(st)
	require.True(t, env.rt.IsListed(ownerOff.ID))
	_, err = env.selectAsk(t, askBuyerCtx("0.4"), nil)
	require.ErrorIs(t, err, ErrMarketNoSellerUnderCap, "inactive owner must not block NO_SELLER end-to-end")

	// Temporarily rate-limited seller present in a stale scheduler snapshot
	// still blocks NO_SELLER.
	rl := askListed(3, "0.35", 2)
	rl.RateLimitResetAt = &future
	env = newAskEnv(t, []Account{rl, live})
	env.svc.accountRepo = &unfilteredAskAccountRepo{
		mockAccountRepoForPlatform: env.svc.accountRepo.(*mockAccountRepoForPlatform),
	}
	_, err = env.selectAsk(t, askBuyerCtx("0.4"), nil)
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	require.NotErrorIs(t, err, ErrMarketNoSellerUnderCap)

	// One stale snapshot (no ask) drops only that candidate and never
	// proves "no seller".
	stale := askListed(5, "0.3", 2)
	stale.MarketListing.AskRate = nil
	env = newAskEnv(t, []Account{stale, askListed(6, "0.35", 2)})
	res, err = env.selectAsk(t, askBuyerCtx("0.4"), nil)
	require.NoError(t, err)
	require.Equal(t, int64(6), res.Account.ID)
	res.ReleaseFunc()
	env = newAskEnv(t, []Account{stale, askListed(6, "0.5", 2)})
	_, err = env.selectAsk(t, askBuyerCtx("0.4"), nil)
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	require.NotErrorIs(t, err, ErrMarketNoSellerUnderCap)
}

// An account excluded for this request counts as a seller ≤ cap by its
// latest known ask: excluded after a real failure (ask ≤ cap) → the generic
// answer; excluded because its ask was raised above the cap → NO_SELLER.
func TestMarketAskExcludedAccountsAndLatestCap(t *testing.T) {
	env := newAskEnv(t, []Account{askListed(1, "0.3", 2)})
	ctx := askBuyerCtx("0.4")
	excluded := map[int64]struct{}{1: {}}
	_, err := env.selectAsk(t, ctx, excluded)
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	require.NotErrorIs(t, err, ErrMarketNoSellerUnderCap, "a real failure keeps its own error")

	// The final admission read the raised ask (0.45 > 0.4). Even if an earlier
	// wait-time cache copy recorded 0.3, authoritative DB facts clear it.
	marketAskObserveCachedAsk(ctx, 1, fpDec("0.3"))
	require.True(t, marketAskCachedAtOrBelow(ctx, decimal.RequireFromString("0.4")))
	marketAskObserve(ctx, 1, askTierID, &MarketAuthoritativeFacts{Listing: &MarketListing{AskRate: fpDec("0.45")}})
	require.False(t, marketAskCachedAtOrBelow(ctx, decimal.RequireFromString("0.4")), "authoritative DB facts supersede wait-time cache copy")
	_, err = env.selectAsk(t, ctx, excluded)
	require.ErrorIs(t, err, ErrMarketNoSellerUnderCap)

	// Without a fresh successful registry poll "no seller" is never
	// confirmed (a failing poll keeps an old state).
	env.rt.setState(askState(true, true, []Account{askListed(1, "0.3", 2)}), time.Now().Add(-time.Minute))
	_, err = env.selectAsk(t, ctx, excluded)
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	require.NotErrorIs(t, err, ErrMarketNoSellerUnderCap)
	env.rt.SetState(askState(true, true, []Account{askListed(1, "0.3", 2)}))

	// Authoritative DB refusal proving a persistent stop or unlisting overrides
	// both stale scheduler snapshots and stale 2s registry entries for this
	// request, and clears any wait-time cached ask.
	for name, facts := range map[string]*MarketAuthoritativeFacts{
		"unlisted": {
			GroupFound: true, AccountFound: true,
			Listing: &MarketListing{Status: MarketListingStatusUnlisted, OwnerUserID: mktOwner, AskRate: fpDec("0.3")},
		},
		"status_error": func() *MarketAuthoritativeFacts {
			a := askListed(1, "0.3", 2)
			a.Status = StatusError
			return &MarketAuthoritativeFacts{
				GroupFound: true, AccountFound: true, Account: &a, MembershipSource: AccountGroupSourceMarket,
				OwnerUserStatus: StatusActive, Listing: &MarketListing{Status: MarketListingStatusListed, SelectedGroupID: ptr64(askTierID), OwnerUserID: mktOwner, AskRate: fpDec("0.3")},
			}
		}(),
		"owner_inactive": func() *MarketAuthoritativeFacts {
			a := askListed(1, "0.3", 2)
			return &MarketAuthoritativeFacts{
				GroupFound: true, AccountFound: true, Account: &a, MembershipSource: AccountGroupSourceMarket,
				OwnerUserStatus: StatusDisabled, Listing: &MarketListing{Status: MarketListingStatusListed, SelectedGroupID: ptr64(askTierID), OwnerUserID: mktOwner, AskRate: fpDec("0.3")},
			}
		}(),
	} {
		ctxInact := askBuyerCtx("0.4")
		marketAskObserveCachedAsk(ctxInact, 1, fpDec("0.3"))
		marketAskObserve(ctxInact, 1, askTierID, facts)
		require.False(t, marketAskCachedAtOrBelow(ctxInact, decimal.RequireFromString("0.4")), name)
		_, err = env.selectAsk(t, ctxInact, excluded)
		require.ErrorIs(t, err, ErrMarketNoSellerUnderCap, name)
	}

	// A fresher ask read in the database also wins over a copy without one.
	stale := askListed(1, "0.3", 2)
	stale.MarketListing.AskRate = nil
	env = newAskEnv(t, []Account{stale})
	ctx = askBuyerCtx("0.4")
	marketAskObserve(ctx, 1, askTierID, &MarketAuthoritativeFacts{Listing: &MarketListing{AskRate: fpDec("0.45")}})
	_, err = env.selectAsk(t, ctx, excluded)
	require.ErrorIs(t, err, ErrMarketNoSellerUnderCap)

	// A lowered cap read in an admission snapshot drives every later
	// selection of the request: the cheaper seller is still found.
	env = newAskEnv(t, []Account{askListed(1, "0.4", 2), askListed(2, "0.35", 2), askListed(3, "0.3", 2)})
	ctx = askBuyerCtx("0.5")
	env.fill(t, 3, 2)
	res, err := env.selectAsk(t, ctx, nil)
	require.NoError(t, err)
	require.Equal(t, int64(2), res.Account.ID)
	res.ReleaseFunc()
	marketAskObserve(ctx, 2, askTierID, &MarketAuthoritativeFacts{Key: &MarketAdmissionKey{Found: true, Cap: fpDec("0.3")},
		Listing: &MarketListing{AskRate: fpDec("0.35")}})
	require.Equal(t, "0.3", marketAskCap(ctx).String())
	res, err = env.selectAsk(t, ctx, map[int64]struct{}{2: {}})
	require.NoError(t, err)
	require.Equal(t, int64(3), res.Account.ID, "only the 0.3 seller is at or below the lowered cap")
	require.NotNil(t, res.WaitPlan, "its slots are full: wait there")
}

// LoadBatchEnabled=false, a failed load read and the legacy order never
// bring an ask tier back to the generic layers; a trading caller of the
// account-only entry is refused.
func TestMarketAskGenericLayersUnreachable(t *testing.T) {
	for _, mode := range []string{"batch_off", "load_error"} {
		env := newAskEnv(t, []Account{askListed(1, "0.4", 1), askListed(2, "0.3", 1)})
		switch mode {
		case "batch_off":
			env.svc.cfg.Gateway.Scheduling.LoadBatchEnabled = false
		case "load_error":
			env.slots.loadErr = errors.New("redis down")
		}
		env.fill(t, 2, 1)
		res, err := env.selectAsk(t, askBuyerCtx("0.5"), nil)
		require.NoError(t, err, mode)
		require.True(t, res.Acquired, mode)
		require.Equal(t, int64(1), res.Account.ID, "%s: the ask path tries every slot (the generic path would wait on the cheaper)", mode)
		require.Equal(t, MarketPricingAsk, res.Market.PricingMode, mode)
		res.ReleaseFunc()
		_, err = env.selectAsk(t, askBuyerCtx("0.2"), nil)
		require.ErrorIs(t, err, ErrMarketNoSellerUnderCap, mode)
	}

	env := newAskEnv(t, []Account{askListed(1, "0.4", 1)})
	gid := askTierID
	_, err := env.svc.SelectAccountForModelWithExclusions(askBuyerCtx("0.5"), &gid, "", askModel, nil)
	require.ErrorIs(t, err, errMarketAskGenericPath, "trading callers never use the account-only entry on an ask tier")
	readOnly := context.WithValue(WithAccountUserID(context.Background(), mktBuyer), ctxkey.Group, askTierGroup())
	_, err = env.svc.SelectAccountForModelWithExclusions(readOnly, &gid, "", askModel, nil)
	require.ErrorIs(t, err, ErrNoAvailableAccounts, "read-only: no listed account without a final admission, no slot")
	total, buyer := env.slots.counts(1)
	require.Zero(t, total+buyer)

	// Non-ask groups are untouched by the guard.
	plain := mktPlatformAccount(7, mktPlain)
	env2 := newMarketEnv(t, []Account{plain})
	pid := mktPlain
	acc, err := env2.svc.SelectAccountForModelWithExclusions(buyerCtx(mktPlain), &pid, "", askModel, nil)
	require.NoError(t, err)
	require.Equal(t, int64(7), acc.ID)
}

// The sticky account with a valid baseline (same buyer key, ownership
// generation and account; current ask ≤ baseline) is tried first; a raised
// ask, another generation or no baseline prices like a new session.
type askBaselineCache struct {
	oauthStickyGatewayCacheStub
	baseline *MarketAskBaseline
	err      error
	writes   []MarketAskBaseline
}

func (c *askBaselineCache) GetMarketAskBaseline(context.Context, int64, string, int64) (*MarketAskBaseline, error) {
	return c.baseline, c.err
}

func (c *askBaselineCache) WriteMarketAskBaseline(_ context.Context, _ int64, _ string, _ int64, b MarketAskBaseline) (bool, error) {
	c.writes = append(c.writes, b)
	return true, nil
}

func TestMarketAskStickyBaseline(t *testing.T) {
	env := newAskEnv(t, []Account{askListed(1, "0.35", 2), askListed(2, "0.3", 2)})
	cache := &askBaselineCache{}
	env.svc.cache = cache
	gid := askTierID
	sel := func(token string) *AccountSelectionResult {
		t.Helper()
		ctx := WithPrefetchedStickySession(askBuyerCtx("0.5"), 1, askTierID, false)
		ctx = withStickyOwnershipCurrent(ctx, token)
		res, err := env.svc.selectAccountWithMarketRetry(ctx, &gid, "sess-1", askModel, nil, "")
		require.NoError(t, err)
		res.ReleaseFunc()
		return res
	}
	require.Equal(t, int64(2), sel("tok").Account.ID, "no baseline: new-session pricing (cheapest)")
	cache.baseline = &MarketAskBaseline{AccountID: 1, OwnershipToken: "tok", AdmissionID: 9, Ask: decimal.RequireFromString("0.35")}
	require.Equal(t, int64(1), sel("tok").Account.ID, "ask ≤ baseline: the bound account first")
	require.Equal(t, int64(2), sel("other").Account.ID, "another ownership generation: new-session pricing")
	cache.baseline.Ask = decimal.RequireFromString("0.3")
	require.Equal(t, int64(2), sel("tok").Account.ID, "the seller raised the ask above the baseline: priced again")
	cache.baseline = &MarketAskBaseline{AccountID: 1, OwnershipToken: "tok", Ask: decimal.RequireFromString("0.4")}
	cache.err = errors.New("redis down")
	require.Equal(t, int64(2), sel("tok").Account.ID, "read error: new-session pricing")
	cache.err = nil
	// No slot on the bound account: compared with the others (never its
	// wait plan directly).
	env.fill(t, 1, 2)
	require.Equal(t, int64(2), sel("tok").Account.ID)
	// Above the cap the bound account is never used, baseline or not.
	ctx := withStickyOwnershipCurrent(WithPrefetchedStickySession(askBuyerCtx("0.3"), 1, askTierID, false), "tok")
	res, err := env.svc.selectAccountWithMarketRetry(ctx, &gid, "sess-1", askModel, nil, "")
	require.NoError(t, err)
	require.Equal(t, int64(2), res.Account.ID)
	res.ReleaseFunc()
}

// ---- final admission ----

func askFacts(ask, capRate string) *MarketAuthoritativeFacts {
	acc := askListed(1, ask, 4)
	acc.Extra = map[string]any{"claude_oauth_mode": ClaudeOAuthModeCarpool, "claude_oauth_carpool_device_limit": 5}
	selected, owner, gid := askTierID, mktOwner, askTierID
	f := &MarketAuthoritativeFacts{AccountFound: true, Account: &acc, MembershipSource: AccountGroupSourceMarket,
		GroupFound: true, GroupMarketTier: true, GroupActive: true, GroupPlatform: PlatformAnthropic, GroupMarketPlan: mktPlan(),
		GroupMarketPricing: MarketPricingAsk, GroupAskRange: askTierGroup().AskRange(), FreePricingEnabled: true,
		OwnerUserStatus: StatusActive, LatestOwnerEventID: 50, LatestOwnerEventOwner: &owner, MarketEnabled: true, GroupRate: 1,
		Listing: &MarketListing{AccountID: 1, OwnerUserID: mktOwner, Plan: mktPlan(), SelectedGroupID: &selected,
			Status: MarketListingStatusListed, Version: 3, AskRate: fpDec(ask)},
		Key: &MarketAdmissionKey{Found: true, Active: true, UserID: mktBuyer, GroupID: &gid}}
	if capRate != "" {
		f.Key.Cap = fpDec(capRate)
	}
	return f
}

func askSelection(ask string) *MarketSelection {
	return &MarketSelection{Class: MarketClassBuyer, AccountID: 1, GroupID: askTierID, OwnerUserID: mktOwner, ListingVersion: 3,
		Concurrency: 4, BuyerMaxConcurrency: 4, DeviceLimit: 5, PricingMode: MarketPricingAsk, Ask: fpDec(ask), LeaseID: "lease-1"}
}

func TestMarketAskFinalAdmissionReasons(t *testing.T) {
	req := &MarketAdmissionRequest{Class: MarketClassBuyer, AccountID: 1, GroupID: askTierID, AuthUserID: mktBuyer, APIKeyID: askKeyID}
	reason := func(sel *MarketSelection, f *MarketAuthoritativeFacts) string {
		return MarketFinalAdmissionReason(context.Background(), sel, req, f, askModel)
	}
	require.Equal(t, "", reason(askSelection("0.35"), askFacts("0.35", "0.4")))
	require.Equal(t, "", reason(askSelection("0.4"), askFacts("0.4", "0.4")), "ask == cap")

	terminal := map[string]func(f *MarketAuthoritativeFacts){
		marketRefusalFreePricingDisabled: func(f *MarketAuthoritativeFacts) { f.FreePricingEnabled = false },
		marketRefusalMarketDisabled:      func(f *MarketAuthoritativeFacts) { f.MarketEnabled = false },
		marketRefusalKeyInactive:         func(f *MarketAuthoritativeFacts) { f.Key.Active = false },
		marketRefusalCapMissing:          func(f *MarketAuthoritativeFacts) { f.Key.Cap = nil },
		marketRefusalNotPriced:           func(f *MarketAuthoritativeFacts) { f.GroupModelRates = map[string]float64{askModel: 0} },
	}
	moved := func(f *MarketAuthoritativeFacts) { other := int64(41); f.Key.GroupID = &other }
	otherUser := func(f *MarketAuthoritativeFacts) { f.Key.UserID = 99 }
	missing := func(f *MarketAuthoritativeFacts) { f.Key = &MarketAdmissionKey{} }
	for want, mutate := range terminal {
		f := askFacts("0.35", "0.4")
		mutate(f)
		got := reason(askSelection("0.35"), f)
		require.Equal(t, want, got)
		require.True(t, MarketAskTerminalReason(got), got)
	}
	for _, mutate := range []func(*MarketAuthoritativeFacts){moved, otherUser} {
		f := askFacts("0.35", "0.4")
		mutate(f)
		require.Equal(t, marketRefusalKeyMoved, reason(askSelection("0.35"), f))
	}
	f := askFacts("0.35", "0.4")
	missing(f)
	require.Equal(t, marketRefusalKeyInactive, reason(askSelection("0.35"), f))
	// Request-wide refusals are judged before any seller state, so a seller
	// that changed at the same time (paused, ask raised) never hides them.
	f = askFacts("0.45", "0.4")
	f.GroupModelRates = map[string]float64{askModel: 0}
	require.Equal(t, marketRefusalNotPriced, reason(askSelection("0.45"), f))
	f = askFacts("0.35", "0.4")
	f.Account.Schedulable, f.Key.Cap = false, nil
	require.Equal(t, marketRefusalCapMissing, reason(askSelection("0.35"), f))
	f = askFacts("0.35", "0.4")
	f.Account.Schedulable, f.MarketEnabled = false, false
	require.Equal(t, marketRefusalMarketDisabled, reason(askSelection("0.35"), f))
	f = askFacts("0.35", "0.4")
	f.AccountFound, f.Account = false, nil
	other := int64(41)
	f.Key.GroupID = &other
	require.Equal(t, marketRefusalKeyMoved, reason(askSelection("0.35"), f))

	reselect := map[string]struct {
		sel *MarketSelection
		f   *MarketAuthoritativeFacts
	}{
		"ask above the (lowered) cap, version unchanged": {askSelection("0.35"), askFacts("0.35", "0.3")},
		"ask changed since the selection":                {askSelection("0.3"), askFacts("0.35", "0.4")},
		"ask off the grid":                               {askSelection("0.33"), askFacts("0.33", "0.4")},
		"ask below the range":                            {askSelection("0.25"), askFacts("0.25", "0.4")},
		"no ask on the listing":                          {askSelection("0.35"), func() *MarketAuthoritativeFacts { f := askFacts("0.35", "0.4"); f.Listing.AskRate = nil; return f }()},
		"selected without a quote":                       {&MarketSelection{Class: MarketClassBuyer, AccountID: 1, GroupID: askTierID, OwnerUserID: mktOwner, ListingVersion: 3, Concurrency: 4, BuyerMaxConcurrency: 4, DeviceLimit: 5}, askFacts("0.35", "0.4")},
	}
	for name, c := range reselect {
		got := reason(c.sel, c.f)
		require.Equal(t, marketRefusalQuoteInvalid, got, name)
		require.True(t, marketRefusalInvalidatesListing(got), name)
		require.False(t, MarketAskTerminalReason(got), name)
	}
	f = askFacts("0.35", "0.4")
	f.Listing.Version = 4
	require.Equal(t, "listing_changed", reason(askSelection("0.35"), f), "a version change keeps its own (reselecting) reason")

	// Platform class in an ask tier: refused, never trusting the request.
	platform := &MarketSelection{Class: MarketClassPlatform, AccountID: 1, GroupID: askTierID}
	pf := askFacts("0.35", "0.4")
	pf.Account.OwnerUserID = nil
	pf.MembershipSource = AccountGroupSourceAdmin
	pf.Listing = nil
	require.Equal(t, marketRefusalAskBuyerOnly, EvaluateMarketAdmission(platform, &MarketAdmissionRequest{Class: MarketClassPlatform}, pf))

	// Fixed tiers: bit-for-bit the previous rules (no key or quote facts).
	fixed := askFacts("0.35", "0.4")
	fixed.GroupMarketPricing, fixed.Key, fixed.GroupAskRange, fixed.FreePricingEnabled, fixed.Listing.AskRate = MarketPricingFixed, nil, nil, false, nil
	plainSel := askSelection("0.35")
	plainSel.PricingMode, plainSel.Ask = "", nil
	require.Equal(t, "", reason(plainSel, fixed))
	fixed.MarketEnabled = false
	require.Equal(t, "market_disabled", reason(plainSel, fixed))
	require.True(t, marketRefusalInvalidatesListing("market_disabled"), "fixed tiers still reselect")
}

func TestDecodeMarketQuote(t *testing.T) {
	q, err := DecodeMarketQuote(&MarketAdmission{PricingMode: MarketPricingAsk, AskRate: fpDec("0.3"), CapRate: fpDec("0.3")})
	require.NoError(t, err)
	require.True(t, q.IsAsk())
	f, ok := q.GroupRateFactor()
	require.True(t, ok)
	require.InDelta(t, 0.3, f, 1e-12)
	q, err = DecodeMarketQuote(&MarketAdmission{PricingMode: MarketPricingFixed})
	require.NoError(t, err)
	require.False(t, q.IsAsk())
	_, ok = q.GroupRateFactor()
	require.False(t, ok)
	for name, a := range map[string]*MarketAdmission{
		"ask without cap":     {PricingMode: MarketPricingAsk, AskRate: fpDec("0.3")},
		"ask above cap":       {PricingMode: MarketPricingAsk, AskRate: fpDec("0.4"), CapRate: fpDec("0.3")},
		"fixed with rates":    {PricingMode: MarketPricingFixed, AskRate: fpDec("0.3"), CapRate: fpDec("0.3")},
		"unknown mode":        {PricingMode: "bid"},
		"over-precision ask":  {PricingMode: MarketPricingAsk, AskRate: fpDec("0.30001"), CapRate: fpDec("0.4")},
		"zero ask":            {PricingMode: MarketPricingAsk, AskRate: fpDec("0"), CapRate: fpDec("0.4")},
		"nil admission (row)": nil,
	} {
		_, err := DecodeMarketQuote(a)
		require.ErrorIs(t, err, ErrMarketQuoteInvalid, name)
	}
	// Settlement check: an ask admission billed without its quote, or with
	// another quote, is an integrity error; a fixed one without a quote is
	// the old path.
	ask := &MarketAdmission{ID: 5, PricingMode: MarketPricingAsk, AskRate: fpDec("0.3"), CapRate: fpDec("0.4")}
	cmd := &UsageBillingCommand{Settlement: &UsageSettlementInput{}}
	require.ErrorIs(t, CheckMarketQuote(cmd, ask), ErrMarketSettlementIntegrity)
	cmd.Settlement.MarketQuote = &MarketQuote{Mode: MarketPricingAsk, Ask: fpDec("0.35"), Cap: fpDec("0.4")}
	require.ErrorIs(t, CheckMarketQuote(cmd, ask), ErrMarketSettlementIntegrity)
	cmd.Settlement.MarketQuote = &MarketQuote{Mode: MarketPricingAsk, Ask: fpDec("0.30"), Cap: fpDec("0.4000")}
	require.NoError(t, CheckMarketQuote(cmd, ask), "decimal equality")
	require.NoError(t, CheckMarketQuote(&UsageBillingCommand{Settlement: &UsageSettlementInput{}}, &MarketAdmission{PricingMode: MarketPricingFixed}))
}

// askForwardEnv: one listed ask-tier account served through Forward.
func askForwardEnv(t *testing.T, ask string) (*marketEnv, *queuedClaudeCodeUpstream, *Account) {
	t.Helper()
	env, upstream, acc := marketForwardEnv(t)
	acc.MarketGroupIDs = []int64{askTierID}
	acc.MarketListing = &AccountMarketListing{GroupID: askTierID, OwnerUserID: mktOwner, Version: 3, AskRate: fpDec(ask)}
	env.svc.groupRepo = &mockGroupRepoForGateway{groups: askGroups()}
	env.rt.SetState(&MarketDispatchState{Enabled: true, FreePricingEnabled: true, ListedAccountIDs: []int64{1}})
	env.store.facts = func(*MarketAdmissionRequest) *MarketAuthoritativeFacts {
		f := askFacts(ask, "0.4")
		f.Account.ID = acc.ID
		f.Account.Concurrency = 4
		return f
	}
	return env, upstream, acc
}

func askForwardCtx(t *testing.T, base context.Context, capRate, ask string) (context.Context, *MarketAttempt) {
	t.Helper()
	ctx := WithAccountUserID(base, mktBuyer)
	ctx = context.WithValue(ctx, ctxkey.ClientRequestID, "client-req-ask")
	ctx = context.WithValue(ctx, ctxkey.Group, askTierGroup())
	ctx = WithMarketDispatch(ctx, askKey(capRate))
	return WithMarketAttempt(ctx, askSelection(ask))
}

func TestMarketAskForwardLocksTheCommittedQuote(t *testing.T) {
	env, upstream, acc := askForwardEnv(t, "0.35")
	c, _, parsed := claudeCodeCacheSafeRetryContext(t)
	ctx, attempt := askForwardCtx(t, c.Request.Context(), "0.4", "0.35")
	_, err := env.svc.Forward(ctx, c, acc, parsed)
	require.NoError(t, err)
	require.Equal(t, 1, upstream.calls)
	require.Len(t, env.store.inserted, 1)
	q := attempt.FrozenQuote()
	require.True(t, q.IsAsk())
	require.Equal(t, "0.35", q.Ask.String())
	require.Equal(t, "0.4", q.Cap.String(), "the cap read in the admission snapshot")
	require.Equal(t, MarketPricingAsk, attempt.Price.PricingMode, "audit copy carries the quote")
	require.Equal(t, "0.35", attempt.Price.AskRate.String())
	// The request-level price cache never holds the ask.
	d := marketDispatchFromContext(ctx)
	d.mu.Lock()
	cached := d.priceSnap
	d.mu.Unlock()
	if cached != nil {
		require.Nil(t, cached.AskRate)
	}

	// Unknown commit: the row confirmed by attempt id is the quote source.
	env, upstream, acc = askForwardEnv(t, "0.35")
	env.store.admitErr = context.DeadlineExceeded
	env.svc.market.store = &confirmOnAdmitStore{fakeMarketStore: env.store, onAdmit: func(attemptID string) {
		env.store.confirm = &MarketAdmission{ID: 501, AttemptID: attemptID, RequestRef: "client-req-ask", AccountID: acc.ID, GroupID: askTierID,
			OwnerUserID: mktOwner, BuyerUserID: mktBuyer, APIKeyID: askKeyID, PricingMode: MarketPricingAsk, AskRate: fpDec("0.35"), CapRate: fpDec("0.38")}
	}}
	c, _, parsed = claudeCodeCacheSafeRetryContext(t)
	ctx, attempt = askForwardCtx(t, c.Request.Context(), "0.4", "0.35")
	_, err = env.svc.Forward(ctx, c, acc, parsed)
	require.NoError(t, err)
	require.Equal(t, 1, upstream.calls)
	require.Equal(t, "0.38", attempt.FrozenQuote().Cap.String(), "the committed row, not the request's cap")

	// The committed row lacks the ask quote of an ask selection: no send.
	env, upstream, acc = askForwardEnv(t, "0.35")
	env.store.admitErr = context.DeadlineExceeded
	env.svc.market.store = &confirmOnAdmitStore{fakeMarketStore: env.store, onAdmit: func(attemptID string) {
		env.store.confirm = &MarketAdmission{ID: 502, AttemptID: attemptID, RequestRef: "client-req-ask", AccountID: acc.ID, GroupID: askTierID,
			OwnerUserID: mktOwner, BuyerUserID: mktBuyer, APIKeyID: askKeyID, PricingMode: MarketPricingFixed}
	}}
	c, _, parsed = claudeCodeCacheSafeRetryContext(t)
	ctx, attempt = askForwardCtx(t, c.Request.Context(), "0.4", "0.35")
	_, err = env.svc.Forward(ctx, c, acc, parsed)
	require.ErrorIs(t, err, ErrMarketAdmissionRejected)
	require.Zero(t, upstream.calls)
	require.Nil(t, attempt.FrozenQuote())
}

// confirmOnAdmitStore lets the unknown-commit confirmation see the attempt
// id the admission generated.
type confirmOnAdmitStore struct {
	*fakeMarketStore
	onAdmit func(attemptID string)
}

func (s *confirmOnAdmitStore) AdmitMarketCandidate(ctx context.Context, req *MarketAdmissionRequest, evaluate func(*MarketAuthoritativeFacts) string) (*MarketAdmissionVerdict, error) {
	s.onAdmit(req.AttemptID)
	return s.fakeMarketStore.AdmitMarketCandidate(ctx, req, evaluate)
}

func TestMarketAskForwardRefusals(t *testing.T) {
	// A lowered cap (version unchanged): reselect without the account, the
	// latest cap recorded for the next selection, nothing sent.
	env, upstream, acc := askForwardEnv(t, "0.35")
	env.store.facts = func(*MarketAdmissionRequest) *MarketAuthoritativeFacts {
		f := askFacts("0.35", "0.3")
		f.Account.ID = acc.ID
		return f
	}
	c, _, parsed := claudeCodeCacheSafeRetryContext(t)
	ctx, _ := askForwardCtx(t, c.Request.Context(), "0.4", "0.35")
	_, err := env.svc.Forward(ctx, c, acc, parsed)
	var failover *UpstreamFailoverError
	require.ErrorAs(t, err, &failover)
	require.True(t, failover.MarketInvalidated, "market_quote_invalid reselects without cache-read billing")
	require.False(t, failover.ForceCacheBilling)
	require.Zero(t, upstream.calls)
	require.Equal(t, "0.3", marketAskCap(ctx).String())
	seen, ok := marketAskSeenAsk(ctx, acc.ID)
	require.True(t, ok)
	require.Equal(t, "0.35", seen.String())

	// Terminal: no failover, the request ends.
	for _, mutate := range []func(*MarketAuthoritativeFacts){
		func(f *MarketAuthoritativeFacts) { f.FreePricingEnabled = false },
		func(f *MarketAuthoritativeFacts) { f.Key.Cap = nil },
		func(f *MarketAuthoritativeFacts) { other := int64(41); f.Key.GroupID = &other },
	} {
		env, upstream, acc = askForwardEnv(t, "0.35")
		env.store.facts = func(*MarketAdmissionRequest) *MarketAuthoritativeFacts {
			f := askFacts("0.35", "0.4")
			f.Account.ID = acc.ID
			mutate(f)
			return f
		}
		c, _, parsed = claudeCodeCacheSafeRetryContext(t)
		ctx, _ = askForwardCtx(t, c.Request.Context(), "0.4", "0.35")
		_, err = env.svc.Forward(ctx, c, acc, parsed)
		var terminal *MarketAskTerminalError
		require.ErrorAs(t, err, &terminal)
		require.False(t, errors.As(err, &failover), "no per-seller exclusion")
		require.Zero(t, upstream.calls)
	}
}

func TestMarketAskRevalidateAfterWait(t *testing.T) {
	acc := askListed(1, "0.35", 2)
	env := newAskEnv(t, []Account{acc})
	gid := askTierID
	env.store.askKey = &MarketAdmissionKey{Found: true, Active: true, UserID: mktBuyer, GroupID: &gid, Cap: fpDec("0.4")}
	ctx := askBuyerCtx("0.4")
	selection := func(ask string, version int64) *AccountSelectionResult {
		sel := askSelection(ask)
		sel.ListingVersion = version
		copied := acc
		return &AccountSelectionResult{Account: &copied, Market: sel}
	}
	require.NoError(t, env.svc.MarketAskRevalidateAfterWait(ctx, selection("0.35", 3)))

	// The buyer lowered the cap while queued.
	env.store.askKey.Cap = fpDec("0.3")
	err := env.svc.MarketAskRevalidateAfterWait(ctx, selection("0.35", 3))
	var failover *UpstreamFailoverError
	require.ErrorAs(t, err, &failover)
	require.True(t, failover.MarketInvalidated)
	require.Equal(t, "0.3", marketAskCap(ctx).String())

	// The seller raised the ask while queued (new listing version).
	env.store.askKey.Cap = fpDec("0.4")
	ctx = askBuyerCtx("0.4")
	err = env.svc.MarketAskRevalidateAfterWait(ctx, selection("0.3", 2))
	require.ErrorAs(t, err, &failover)

	// The fresh copy is temporarily rate-limited: its cache ask (0.3 ≤ cap)
	// keeps "no seller" from being confirmed, while never being recorded as a
	// database fact.
	repo := env.svc.accountRepo.(*mockAccountRepoForPlatform)
	reset := time.Now().Add(5 * time.Minute)
	repo.accounts[0].RateLimitResetAt = &reset
	repo.accounts[0].MarketListing.AskRate = fpDec("0.3")
	ctx = askBuyerCtx("0.4")
	err = env.svc.MarketAskRevalidateAfterWait(ctx, selection("0.35", 3))
	require.ErrorAs(t, err, &failover)
	_, seenOK := marketAskSeenAsk(ctx, 1)
	require.False(t, seenOK)
	require.True(t, marketAskCachedAtOrBelow(ctx, decimal.RequireFromString("0.4")))
	env.rt.SetState(askState(true, true, []Account{askListed(1, "0.45", 2)}))
	_, err = env.selectAsk(t, ctx, map[int64]struct{}{1: {}})
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	require.NotErrorIs(t, err, ErrMarketNoSellerUnderCap, "the registry says 0.45, the cache 0.3: not confirmed")
	repo.accounts[0].RateLimitResetAt = nil

	// A persistently stopped fresh copy (status=error or schedulable=false)
	// does not record a cached ask, so reselection can confirm NO_SELLER.
	repo.accounts[0].Status = StatusError
	ctx = askBuyerCtx("0.4")
	err = env.svc.MarketAskRevalidateAfterWait(ctx, selection("0.35", 3))
	require.ErrorAs(t, err, &failover)
	require.False(t, marketAskCachedAtOrBelow(ctx, decimal.RequireFromString("0.4")))
	_, err = env.selectAsk(t, ctx, map[int64]struct{}{1: {}})
	require.ErrorIs(t, err, ErrMarketNoSellerUnderCap)
	repo.accounts[0].Status = StatusActive
	repo.accounts[0].MarketListing.AskRate = fpDec("0.35")

	// The cap was cleared: terminal (403).
	env.store.askKey.Cap = nil
	err = env.svc.MarketAskRevalidateAfterWait(ctx, selection("0.35", 3))
	var terminal *MarketAskTerminalError
	require.ErrorAs(t, err, &terminal)
	require.True(t, terminal.CapRequired())

	// A failed key read keeps the known cap (the final admission decides).
	env.store.askKeyErr = errors.New("db down")
	require.NoError(t, env.svc.MarketAskRevalidateAfterWait(askBuyerCtx("0.4"), selection("0.35", 3)))

	// Fixed tiers and plain selections: untouched.
	require.NoError(t, env.svc.MarketAskRevalidateAfterWait(ctx, &AccountSelectionResult{Account: &Account{ID: 9}, Market: &MarketSelection{Class: MarketClassBuyer}}))
	require.NoError(t, env.svc.MarketAskRevalidateAfterWait(ctx, &AccountSelectionResult{Account: &Account{ID: 9}}))
}

// The cap was lowered to 0.40 and the seller lowered its ask to 0.35 while
// the request waited, but the scheduler's cache copy still says 0.45: the
// cache copy must not override the registry (0.35 ≤ 0.40), so "no seller"
// is not confirmed.
func TestMarketAskStaleCacheNeverConfirmsNoSeller(t *testing.T) {
	acc := askListed(1, "0.45", 2)
	env := newAskEnv(t, []Account{acc})
	fresh := askListed(1, "0.35", 2)
	fresh.MarketListing.Version = 4
	env.rt.SetState(askState(true, true, []Account{fresh}))
	gid := askTierID
	env.store.askKey = &MarketAdmissionKey{Found: true, Active: true, UserID: mktBuyer, GroupID: &gid, Cap: fpDec("0.40")}
	ctx := askBuyerCtx("0.5")
	sel := askSelection("0.45")
	copied := acc
	err := env.svc.MarketAskRevalidateAfterWait(ctx, &AccountSelectionResult{Account: &copied, Market: sel})
	var failover *UpstreamFailoverError
	require.ErrorAs(t, err, &failover, "0.45 > the lowered cap 0.40")
	require.Equal(t, "0.4", marketAskCap(ctx).String())
	_, seenOK := marketAskSeenAsk(ctx, 1)
	require.False(t, seenOK, "a cache copy is not a database fact")
	_, err = env.selectAsk(t, ctx, map[int64]struct{}{1: {}})
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	require.NotErrorIs(t, err, ErrMarketNoSellerUnderCap)
}

// A switch read failure keeps the last successfully read value; a switch
// never read is unknown (a retryable generic answer, never "off").
func TestMarketAskSwitchReadFailures(t *testing.T) {
	fixedSeller := mktListedAccount(2) // listed in the fixed tier mktTier
	env := newAskEnv(t, []Account{askListed(1, "0.3", 2), fixedSeller})
	env.svc.groupRepo = &mockGroupRepoForGateway{groups: askGroups()}
	env.rt.SetState(&MarketDispatchState{Enabled: true, FreePricingReadFailed: true, EnabledReadFailed: true, ListedAccountIDs: []int64{1, 2},
		ListedQuotes: []MarketListedQuote{{AccountID: 1, GroupID: askTierID, AskRate: fpDec("0.3")}, {AccountID: 2, GroupID: mktTier}}})
	require.True(t, env.rt.FreePricingEnabled(), "the last successful read is kept")
	require.False(t, env.rt.Enabled(), "fixed tiers: a failed market_enabled read is off for that poll (as before)")
	// The same poll: the fixed-tier seller is excluded, the ask tier keeps
	// the last successfully read value.
	fixedCtx := withMarketRequestedModel(withMarketSelectionGroup(context.WithValue(buyerCtx(mktTier), ctxkey.Group, mktGroups()[mktTier]), ptr64(mktTier)), askModel)
	class, _ := env.svc.classifyMarketCandidate(fixedCtx, &fixedSeller)
	require.Equal(t, MarketClassExcluded, class)
	res, err := env.selectAsk(t, askBuyerCtx("0.4"), nil)
	require.NoError(t, err)
	require.Equal(t, int64(1), res.Account.ID)
	res.ReleaseFunc()

	for _, st := range []*MarketDispatchState{{EnabledReadFailed: true}, {Enabled: true, FreePricingReadFailed: true}} {
		rt := NewMarketRuntime(env.store)
		st.ListedAccountIDs = []int64{1}
		rt.SetState(st)
		env.svc.market = rt
		_, err = env.selectAsk(t, askBuyerCtx("0.4"), nil)
		var unavailable *MarketAskUnavailableError
		require.ErrorAs(t, err, &unavailable)
		require.Equal(t, marketRefusalStateUnknown, unavailable.Reason, "never read: unknown, not off")
		_, _, noRetry := MarketAskReasonAnswer(unavailable.Reason)
		require.False(t, noRetry)
	}
}

// Confirmed, deterministic refusals tell the client not to retry; a moved
// key and unconfirmed reasons do not. A price that could not be evaluated
// is not a confirmed zero model rate.
func TestMarketAskReasonAnswers(t *testing.T) {
	for reason, want := range map[string]struct {
		errType string
		noRetry bool
	}{
		marketRefusalMarketDisabled:      {"MARKET_DISABLED", true},
		marketRefusalFreePricingDisabled: {"MARKET_FREE_PRICING_DISABLED", true},
		marketRefusalNotPriced:           {"MARKET_MODEL_NOT_PRICED", true},
		marketRefusalKeyInactive:         {"MARKET_KEY_INACTIVE", true},
		marketRefusalKeyMoved:            {"MARKET_KEY_MOVED", false},
		marketRefusalStateUnknown:        {"api_error", false},
		marketRefusalPriceUnavailable:    {"api_error", false},
	} {
		errType, message, noRetry := MarketAskReasonAnswer(reason)
		require.Equal(t, want.errType, errType, reason)
		require.Equal(t, want.noRetry, noRetry, reason)
		require.NotEmpty(t, message)
	}
	env := newAskEnv(t, []Account{askListed(1, "0.3", 2)})
	gid := askTierID
	_, err := env.svc.SelectAccountWithLoadAwareness(askBuyerCtx("0.4"), &gid, "", "not-a-model-TEST-ONLY", nil, "")
	var unavailable *MarketAskUnavailableError
	require.ErrorAs(t, err, &unavailable)
	require.Equal(t, marketRefusalPriceUnavailable, unavailable.Reason, "no price entry is not a confirmed zero rate")

	// A configured model rate ≤ 0 or non-finite is a confirmed refusal.
	for _, rate := range []float64{0, -1, math.NaN(), math.Inf(1)} {
		g := askTierGroup()
		g.ModelRateMultipliers = map[string]float64{askModel: rate}
		key := askKey("0.4")
		key.Group = g
		ctx := WithMarketDispatch(context.WithValue(WithAccountUserID(context.Background(), mktBuyer), ctxkey.Group, g), key)
		require.True(t, marketAskModelRateZero(marketDispatchFromContext(ctx), g, askModel), "%v", rate)
		f := askFacts("0.35", "0.4")
		f.GroupModelRates = map[string]float64{askModel: rate}
		req := &MarketAdmissionRequest{Class: MarketClassBuyer, AccountID: 1, GroupID: askTierID, AuthUserID: mktBuyer, APIKeyID: askKeyID}
		require.Equal(t, marketRefusalNotPriced, MarketFinalAdmissionReason(context.Background(), askSelection("0.35"), req, f, askModel), "%v", rate)
	}
	// The tier's own group rate never prices an ask sale (the ask replaces it).
	f := askFacts("0.35", "0.4")
	f.GroupRate = 0
	req := &MarketAdmissionRequest{Class: MarketClassBuyer, AccountID: 1, GroupID: askTierID, AuthUserID: mktBuyer, APIKeyID: askKeyID}
	require.Equal(t, "", MarketFinalAdmissionReason(context.Background(), askSelection("0.35"), req, f, askModel))
}

// A forced platform without a group context: the billed key's group is
// used (same id as the key's group_id and the scheduled group), so an ask
// tier never reaches the generic layers.
func TestMarketAskForcedPlatformUsesTheKeyGroup(t *testing.T) {
	env := newAskEnv(t, []Account{askListed(1, "0.3", 2)})
	gid := askTierID
	ctx := WithAccountUserID(context.Background(), mktBuyer)
	ctx = context.WithValue(ctx, ctxkey.ForcePlatform, PlatformAnthropic)
	ctx = WithMarketDispatch(ctx, askKey("0.4"))
	res, err := env.svc.SelectAccountWithLoadAwareness(ctx, &gid, "", askModel, nil, "")
	require.NoError(t, err)
	require.Equal(t, MarketPricingAsk, res.Market.PricingMode, "the ask selection served it")
	res.ReleaseFunc()
	_, err = env.svc.SelectAccountForModelWithExclusions(ctx, &gid, "", askModel, nil)
	require.ErrorIs(t, err, errMarketAskGenericPath)

	// The key's group must be the scheduled group with the key's group_id.
	other := int64(41)
	mismatch := askKey("0.4")
	mismatch.GroupID = &other
	ctx = context.WithValue(WithAccountUserID(context.Background(), mktBuyer), ctxkey.ForcePlatform, PlatformAnthropic)
	ctx = WithMarketDispatch(ctx, mismatch)
	require.Nil(t, env.svc.marketAskGroupFor(ctx, nil, &gid))
	// Forced to another (retired) platform: never an ask-tier account; the
	// platform itself is refused before any selection.
	ctx = context.WithValue(WithAccountUserID(context.Background(), mktBuyer), ctxkey.ForcePlatform, PlatformAntigravity)
	ctx = WithMarketDispatch(ctx, askKey("0.4"))
	_, err = env.svc.SelectAccountWithLoadAwareness(ctx, &gid, "", askModel, nil, "")
	require.ErrorIs(t, err, ErrPlatformRetired)
	require.NotErrorIs(t, err, ErrMarketNoSellerUnderCap)
}

func TestMarketAskKeyMissingCap(t *testing.T) {
	require.True(t, MarketAskKeyMissingCap(askKey("")))
	require.False(t, MarketAskKeyMissingCap(askKey("0.4")))
	fixed := askKey("")
	fixed.Group = mktGroups()[mktTier]
	gid := mktTier
	fixed.GroupID = &gid
	require.False(t, MarketAskKeyMissingCap(fixed), "a fixed tier ignores the cap")
	require.False(t, MarketAskKeyMissingCap(nil))
}

// The model's price entry disappeared while the request waited and the wait
// already flushed an SSE ping: an ask-tier request ends with an SSE error
// event (headers are committed); a fixed tier keeps its previous answer.
func TestMarketAskMissingPriceAfterPingIsSSE(t *testing.T) {
	for _, askTier := range []bool{true, false} {
		var (
			env      *marketEnv
			upstream *queuedClaudeCodeUpstream
			acc      *Account
		)
		if askTier {
			env, upstream, acc = askForwardEnv(t, "0.35")
		} else {
			env, upstream, acc = marketForwardEnv(t)
		}
		c, rec, parsed := claudeCodeCacheSafeRetryContext(t)
		parsed.Model = "not-a-model-TEST-ONLY"
		c.Header("Content-Type", "text/event-stream")
		_, _ = c.Writer.WriteString("data: {\"type\": \"ping\"}\n\n")
		c.Writer.Flush()
		var ctx context.Context
		if askTier {
			ctx, _ = askForwardCtx(t, c.Request.Context(), "0.4", "0.35")
		} else {
			ctx, _ = buyerForwardCtx(t, c.Request.Context())
		}
		_, err := env.svc.Forward(ctx, c, acc, parsed)
		require.Error(t, err)
		require.Zero(t, upstream.calls)
		body := rec.Body.String()
		if askTier {
			require.Contains(t, body, `data: {"type":"error","error":{"type":"invalid_request_error","message":`)
			require.NotContains(t, body, `{"error":{"message"`, "never a plain JSON body after the ping")
		} else {
			require.Contains(t, body, `{"error":{"message"`, "fixed tiers: the previous answer, unchanged")
		}
	}
}

// The re-pricing of the final admission fails while the tier's model rate
// is fine (here the buyer's discount became 0 while the request waited):
// request-wide for an ask tier — the request ends with the retryable
// price_unavailable, no seller is excluded and no admission is attempted; a
// fixed tier keeps its previous behaviour (the candidate is invalidated and
// the request reselects).
func TestMarketAskFinalRepricingFailureIsRequestWide(t *testing.T) {
	zero := 0.0
	env, upstream, acc := askForwardEnv(t, "0.35")
	c, _, parsed := claudeCodeCacheSafeRetryContext(t)
	ctx := WithAccountUserID(c.Request.Context(), mktBuyer)
	ctx = context.WithValue(ctx, ctxkey.ClientRequestID, "client-req-ask")
	ctx = context.WithValue(ctx, ctxkey.Group, askTierGroup())
	key := askKey("0.4")
	key.User.PaygDiscountMultiplier, key.User.PaygDiscountOverrideEnabled = &zero, true
	ctx = WithMarketDispatch(ctx, key)
	ctx, attempt := WithMarketAttempt(ctx, askSelection("0.35"))
	_, err := env.svc.Forward(ctx, c, acc, parsed)
	var terminal *MarketAskTerminalError
	require.ErrorAs(t, err, &terminal)
	require.Equal(t, marketRefusalPriceUnavailable, terminal.Reason)
	var failover *UpstreamFailoverError
	require.False(t, errors.As(err, &failover), "no per-seller exclusion, no second seller")
	require.Empty(t, env.store.requests, "no admission attempted")
	require.Zero(t, upstream.calls)
	require.Nil(t, attempt.FrozenQuote())
	_, _, noRetry := MarketAskReasonAnswer(terminal.Reason)
	require.False(t, noRetry, "retryable: no x-should-retry: false")

	// A configured zero model rate in the same place stays the confirmed
	// MARKET_MODEL_NOT_PRICED.
	env, _, acc = askForwardEnv(t, "0.35")
	c, _, parsed = claudeCodeCacheSafeRetryContext(t)
	g := askTierGroup()
	g.ModelRateMultipliers = map[string]float64{"claude-fable-5": 0}
	ctx = WithAccountUserID(c.Request.Context(), mktBuyer)
	ctx = context.WithValue(ctx, ctxkey.ClientRequestID, "client-req-ask")
	ctx = context.WithValue(ctx, ctxkey.Group, g)
	zeroRateKey := askKey("0.4")
	zeroRateKey.Group = g
	ctx = WithMarketDispatch(ctx, zeroRateKey)
	ctx, _ = WithMarketAttempt(ctx, askSelection("0.35"))
	_, err = env.svc.Forward(ctx, c, acc, parsed)
	require.ErrorAs(t, err, &terminal)
	require.Equal(t, marketRefusalNotPriced, terminal.Reason)

	// Fixed tier, same failure: unchanged (invalidated, reselect).
	env, upstream, acc = marketForwardEnv(t)
	c, _, parsed = claudeCodeCacheSafeRetryContext(t)
	gid := mktTier
	fixedKey := &APIKey{ID: mktKey, UserID: mktBuyer, GroupID: &gid, Group: mktGroups()[mktTier],
		User: &User{ID: mktBuyer, Status: StatusActive, PaygDiscountMultiplier: &zero, PaygDiscountOverrideEnabled: true}}
	ctx = WithAccountUserID(c.Request.Context(), mktBuyer)
	ctx = context.WithValue(ctx, ctxkey.ClientRequestID, "client-req-1")
	ctx = context.WithValue(ctx, ctxkey.Group, &Group{ID: mktTier, Platform: PlatformAnthropic, Status: StatusActive, RateMultiplier: 1.2, MarketTier: true, Hydrated: true})
	ctx = WithMarketDispatch(ctx, fixedKey)
	ctx, _ = WithMarketAttempt(ctx, &MarketSelection{Class: MarketClassBuyer, AccountID: 1, GroupID: mktTier, OwnerUserID: mktOwner,
		ListingVersion: 3, Concurrency: 4, BuyerMaxConcurrency: 4, DeviceLimit: 5, LeaseID: "lease-1"})
	_, err = env.svc.Forward(ctx, c, acc, parsed)
	require.ErrorAs(t, err, &failover)
	require.True(t, failover.MarketInvalidated)
	require.False(t, errors.As(err, &terminal))
	require.Zero(t, upstream.calls)
}
