//go:build unit

package service

import (
	"context"
	"errors"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func ladderDec(s string) decimal.Decimal { return decimal.RequireFromString(s) }

// ladderRange: 3%–30% by 1% (the ccyou tiers' shape): steps 3/10/15/20/30.
func ladderRange() *MarketAskRange {
	return &MarketAskRange{Min: ladderDec("0.03"), Max: ladderDec("0.30"), Step: ladderDec("0.01")}
}

func ladderTier(listings ...StatusSupplyListing) StatusSupplyTier {
	t := statusTestTier(1, listings...)
	t.AskRange = ladderRange()
	return t
}

func ladderListing(id int64, ask string, mut ...func(a *Account, l *StatusSupplyListing)) StatusSupplyListing {
	a := statusTestAccount(id)
	l := statusTestListing(a)
	v := ladderDec(ask)
	l.AskRate = &v
	for _, m := range mut {
		m(a, &l)
	}
	return l
}

func ladderCaps(steps []StatusPriceStep) []string {
	out := make([]string, len(steps))
	for i, s := range steps {
		out[i] = s.MaxRate.StringFixed(4)
	}
	return out
}

func ladderStates(steps []StatusPriceStep) []string {
	out := make([]string, len(steps))
	for i, s := range steps {
		out[i] = s.State
	}
	return out
}

func runLadder(t *testing.T, supply *StatusSupply, answers map[int64]StatusDeviceRoom) (*StatusPage, *statusRoomsFake, *statusSupplyFake) {
	t.Helper()
	fake := &statusSupplyFake{supply: supply}
	rooms := &statusRoomsFake{answers: answers}
	svc, _ := newStatusTestService(t, fake, rooms)
	page, err := svc.Get(context.Background())
	require.NoError(t, err)
	return page, rooms, fake
}

func openSupply(tiers ...StatusSupplyTier) *StatusSupply {
	return &StatusSupply{MarketEnabled: true, FreePricingEnabled: true, Tiers: tiers}
}

// ---- steps come from configuration ----

func TestStatusPriceStepsFromConfiguration(t *testing.T) {
	rng := func(lo, hi, step string) *MarketAskRange {
		return &MarketAskRange{Min: ladderDec(lo), Max: ladderDec(hi), Step: ladderDec(step)}
	}
	cases := []struct {
		name string
		r    *MarketAskRange
		want []string
	}{
		{"3%–30% by 1%: lowest, anchors, highest", ladderRange(), []string{"0.0300", "0.1000", "0.1500", "0.2000", "0.3000"}},
		{"off-grid max and anchors snap down", rng("0.03", "0.30", "0.04"), []string{"0.0300", "0.0700", "0.1500", "0.1900", "0.2700"}},
		{"no interior anchor: about 1/3 and 2/3", rng("0.30", "0.60", "0.05"), []string{"0.3000", "0.4000", "0.5000", "0.6000"}},
		{"no interior anchor on a long grid", rng("0.21", "0.90", "0.01"), []string{"0.2100", "0.4400", "0.6700", "0.9000"}},
		{"anchors collapse onto the grid", rng("0.05", "0.25", "0.10"), []string{"0.0500", "0.1500", "0.2500"}},
		{"anchor at an end is not interior", rng("0.10", "0.20", "0.05"), []string{"0.1000", "0.1500", "0.2000"}},
		{"two valid prices", rng("0.12", "0.13", "0.01"), []string{"0.1200", "0.1300"}},
		{"one valid price (max off grid)", rng("0.12", "0.125", "0.01"), []string{"0.1200"}},
		{"one valid price (min == max)", rng("0.2", "0.2", "0.01"), []string{"0.2000"}},
		{"huge grid is not enumerated", rng("0.0001", "999999", "0.0001"), []string{"0.0001", "0.1000", "0.1500", "0.2000", "999999.0000"}},
		{"min above max", rng("0.3", "0.2", "0.01"), nil},
		{"zero step", &MarketAskRange{Min: ladderDec("0.1"), Max: ladderDec("0.2"), Step: decimal.Zero}, nil},
		{"five decimals", rng("0.03001", "0.30", "0.01"), nil},
		{"no range", nil, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := statusPriceSteps(tc.r)
			if tc.want == nil {
				require.Nil(t, got)
				return
			}
			caps := make([]string, len(got))
			for i, c := range got {
				caps[i] = c.StringFixed(4)
				require.True(t, tc.r.Allows(c), "every step is a valid ask of the tier: %s", caps[i])
			}
			require.Equal(t, tc.want, caps)
		})
	}

	// Any valid range: 1–5 ascending steps, each a valid ask, the first the
	// minimum and the last the highest valid ask.
	r := rand.New(rand.NewPCG(7, 11))
	for i := 0; i < 2000; i++ {
		lo := int64(1 + r.IntN(5000))
		hi := lo + int64(r.IntN(10000))
		step := int64(1 + r.IntN(3000))
		rg := &MarketAskRange{Min: decimal.New(lo, -4), Max: decimal.New(hi, -4), Step: decimal.New(step, -4)}
		got := statusPriceSteps(rg)
		require.NotEmpty(t, got)
		require.LessOrEqual(t, len(got), statusMaxPriceSteps)
		require.True(t, got[0].Equal(rg.Min))
		require.True(t, got[len(got)-1].Equal(decimal.New(lo+(hi-lo)/step*step, -4)))
		for k, c := range got {
			require.True(t, rg.Allows(c))
			if k > 0 {
				require.True(t, c.GreaterThan(got[k-1]))
			}
		}
	}
}

// ---- the buyer's price filter is the dispatch's ----

func TestStatusAskWithinCapMatchesDispatch(t *testing.T) {
	pairs := [][2]string{
		{"0.15", "0.15"}, {"0.15", "0.1500"}, {"0.1500", "0.15"}, {"0.1501", "0.15"}, {"0.1499", "0.15"},
		{"0.03", "0.30"}, {"0.30", "0.03"}, {"0.2", "0.20000"}, {"1", "0.9999"},
	}
	rng := &MarketAskRange{Min: ladderDec("0.0001"), Max: ladderDec("10"), Step: ladderDec("0.0001")}
	for _, p := range pairs {
		ask, capRate := ladderDec(p[0]), ladderDec(p[1])
		want := statusAskWithinCap(ask, capRate)
		acc := &Account{MarketListing: &AccountMarketListing{AskRate: &ask}}
		require.Equal(t, want, marketAskFreshUnderCap(acc, capRate), "selection filter %v", p)
		sel := &MarketSelection{PricingMode: MarketPricingAsk, Ask: &ask}
		facts := &MarketAuthoritativeFacts{Listing: &MarketListing{AskRate: &ask}, GroupAskRange: rng, Key: &MarketAdmissionKey{Cap: &capRate}}
		require.Equal(t, want, evaluateMarketAskQuote(sel, facts) == "", "final admission %v", p)
	}
}

// ---- grades, bounds and exclusions ----

func TestStatusLadderGrades(t *testing.T) {
	unreadable := func(_ *Account, l *StatusSupplyListing) {
		l.Account = nil
		l.AccountUnreadable = true
	}
	cases := []struct {
		name     string
		listings []StatusSupplyListing
		answers  map[int64]StatusDeviceRoom
		want     []string // steps 3/10/15/20/30
		tier     string
	}{
		{name: "ask equal to a step counts there",
			listings: []StatusSupplyListing{ladderListing(11, "0.15")}, answers: map[int64]StatusDeviceRoom{11: roomYes},
			want: []string{"none", "none", "tight", "tight", "tight"}, tier: StatusTierAvailable},
		{name: "ask written with another scale",
			listings: []StatusSupplyListing{ladderListing(11, "0.1500")}, answers: map[int64]StatusDeviceRoom{11: roomYes},
			want: []string{"none", "none", "tight", "tight", "tight"}, tier: StatusTierAvailable},
		{name: "ask between steps counts from the next one up",
			listings: []StatusSupplyListing{ladderListing(11, "0.12")}, answers: map[int64]StatusDeviceRoom{11: roomYes},
			want: []string{"none", "none", "tight", "tight", "tight"}, tier: StatusTierAvailable},
		{name: "off-grid ask never sells",
			listings: []StatusSupplyListing{ladderListing(11, "0.155")}, answers: map[int64]StatusDeviceRoom{11: roomYes},
			want: []string{"none", "none", "none", "none", "none"}, tier: StatusTierBusy},
		{name: "ask above the range never sells",
			listings: []StatusSupplyListing{ladderListing(11, "0.31")}, answers: map[int64]StatusDeviceRoom{11: roomYes},
			want: []string{"none", "none", "none", "none", "none"}, tier: StatusTierBusy},
		{name: "several accounts at one price",
			listings: []StatusSupplyListing{ladderListing(11, "0.10"), ladderListing(12, "0.10"), ladderListing(13, "0.10")},
			answers:  map[int64]StatusDeviceRoom{11: roomYes, 12: roomYes, 13: roomYes},
			want:     []string{"none", "ample", "ample", "ample", "ample"}, tier: StatusTierAvailable},
		{name: "3 confirmed is ample",
			listings: []StatusSupplyListing{ladderListing(11, "0.03"), ladderListing(12, "0.15"), ladderListing(13, "0.30")},
			answers:  map[int64]StatusDeviceRoom{11: roomYes, 12: roomYes, 13: roomYes},
			want:     []string{"tight", "tight", "tight", "tight", "ample"}, tier: StatusTierAvailable},
		{name: "2 confirmed + 1 unknown is unknown",
			listings: []StatusSupplyListing{ladderListing(11, "0.10"), ladderListing(12, "0.10"), ladderListing(13, "0.10")},
			answers:  map[int64]StatusDeviceRoom{11: roomYes, 12: roomYes, 13: roomError},
			want:     []string{"none", "unknown", "unknown", "unknown", "unknown"}, tier: StatusTierAvailable},
		{name: "1 confirmed + 1 unknown is tight",
			listings: []StatusSupplyListing{ladderListing(11, "0.10"), ladderListing(12, "0.10")},
			answers:  map[int64]StatusDeviceRoom{11: roomYes, 12: roomError},
			want:     []string{"none", "tight", "tight", "tight", "tight"}, tier: StatusTierAvailable},
		{name: "unknown only above a decided step",
			listings: []StatusSupplyListing{ladderListing(11, "0.03"), ladderListing(12, "0.03"), ladderListing(13, "0.20")},
			answers:  map[int64]StatusDeviceRoom{11: roomYes, 12: roomYes, 13: roomError},
			want:     []string{"tight", "tight", "tight", "unknown", "unknown"}, tier: StatusTierAvailable},
		{name: "unreadable account is undetermined at its own ask",
			listings: []StatusSupplyListing{ladderListing(11, "0.20", unreadable)},
			want:     []string{"none", "none", "none", "unknown", "unknown"}, tier: StatusTierUnknown},
		{name: "unreadable account with an invalid ask never sells",
			listings: []StatusSupplyListing{ladderListing(11, "0.155", unreadable)},
			want:     []string{"none", "none", "none", "none", "none"}, tier: StatusTierBusy},
		{name: "platform-sourced (no market membership)",
			listings: []StatusSupplyListing{ladderListing(11, "0.03", func(_ *Account, l *StatusSupplyListing) { l.MarketMember = false })},
			answers:  map[int64]StatusDeviceRoom{11: roomYes},
			want:     []string{"none", "none", "none", "none", "none"}, tier: StatusTierBusy},
		{name: "pinned-mode account",
			listings: []StatusSupplyListing{ladderListing(11, "0.03", func(a *Account, _ *StatusSupplyListing) { a.Extra["claude_oauth_mode"] = ClaudeOAuthModePinned })},
			answers:  map[int64]StatusDeviceRoom{11: roomYes},
			want:     []string{"none", "none", "none", "none", "none"}, tier: StatusTierBusy},
		{name: "trusted-only account",
			listings: []StatusSupplyListing{ladderListing(11, "0.03", func(a *Account, _ *StatusSupplyListing) { a.Extra["claude_oauth_carpool_trusted_only"] = true })},
			answers:  map[int64]StatusDeviceRoom{11: roomYes},
			want:     []string{"none", "none", "none", "none", "none"}, tier: StatusTierBusy},
		{name: "specific keys only",
			listings: []StatusSupplyListing{ladderListing(11, "0.03", func(a *Account, _ *StatusSupplyListing) {
				a.Extra["claude_oauth_carpool_users_only"] = true
				a.CarpoolUserIDs = []int64{4}
			})},
			answers: map[int64]StatusDeviceRoom{11: roomYes},
			want:    []string{"none", "none", "none", "none", "none"}, tier: StatusTierBusy},
		{name: "no buyer capacity (no owner reservation exists since #270: the whole account is the buyers')",
			listings: []StatusSupplyListing{ladderListing(11, "0.03", func(a *Account, _ *StatusSupplyListing) { a.Concurrency = 0 })},
			answers:  map[int64]StatusDeviceRoom{11: roomYes},
			want:     []string{"none", "none", "none", "none", "none"}, tier: StatusTierBusy},
		{name: "registry full: existing devices continue, no new device fits",
			listings: []StatusSupplyListing{ladderListing(11, "0.03")}, answers: map[int64]StatusDeviceRoom{11: roomFull},
			want: []string{"none", "none", "none", "none", "none"}, tier: StatusTierBusy},
		{name: "rpm at base: sticky sessions only",
			listings: []StatusSupplyListing{ladderListing(11, "0.03", func(a *Account, _ *StatusSupplyListing) { a.Extra["base_rpm"] = 10 })},
			answers:  map[int64]StatusDeviceRoom{11: {Known: true, Room: true, RPM: 10, RPMKnown: true}},
			want:     []string{"none", "none", "none", "none", "none"}, tier: StatusTierBusy},
		{name: "just repriced (ask-change interval running) still sells at its current ask",
			listings: []StatusSupplyListing{ladderListing(11, "0.10")}, answers: map[int64]StatusDeviceRoom{11: roomYes},
			want: []string{"none", "tight", "tight", "tight", "tight"}, tier: StatusTierAvailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			page, _, _ := runLadder(t, openSupply(ladderTier(tc.listings...)), tc.answers)
			require.Len(t, page.Tiers, 1)
			require.Equal(t, []string{"0.0300", "0.1000", "0.1500", "0.2000", "0.3000"}, ladderCaps(page.Tiers[0].PriceSteps))
			require.Equal(t, tc.want, ladderStates(page.Tiers[0].PriceSteps))
			require.Equal(t, tc.tier, page.Tiers[0].State)
		})
	}
}

// ---- whole-page cases ----

func TestStatusLadderPageCases(t *testing.T) {
	allOf := func(s string) []string { return []string{s, s, s, s, s} }
	seller := ladderListing(11, "0.03")

	t.Run("listing read failure: every step unknown", func(t *testing.T) {
		supply := openSupply(ladderTier())
		supply.ListingsReadError = errors.New("listings")
		page, rooms, _ := runLadder(t, supply, nil)
		require.Equal(t, allOf("unknown"), ladderStates(page.Tiers[0].PriceSteps))
		require.Equal(t, StatusTierUnknown, page.Tiers[0].State)
		require.Empty(t, rooms.asked)
	})
	t.Run("switches unread: every step unknown", func(t *testing.T) {
		supply := &StatusSupply{SwitchesUnread: true, ListingsReadError: errors.New("switch"), Tiers: []StatusSupplyTier{ladderTier()}}
		page, _, _ := runLadder(t, supply, nil)
		require.Equal(t, allOf("unknown"), ladderStates(page.Tiers[0].PriceSteps))
	})
	t.Run("market off, free pricing off, inactive tier: every step none", func(t *testing.T) {
		for _, supply := range []*StatusSupply{
			{MarketEnabled: false, FreePricingEnabled: true, Tiers: []StatusSupplyTier{ladderTier(seller)}},
			{MarketEnabled: true, FreePricingEnabled: false, Tiers: []StatusSupplyTier{ladderTier(seller)}},
			openSupply(func() StatusSupplyTier { t := ladderTier(seller); t.Active = false; return t }()),
		} {
			page, rooms, _ := runLadder(t, supply, map[int64]StatusDeviceRoom{11: roomYes})
			require.Equal(t, allOf("none"), ladderStates(page.Tiers[0].PriceSteps))
			require.Equal(t, StatusTierClosed, page.Tiers[0].State)
			require.Empty(t, rooms.asked)
		}
	})
	t.Run("tier without a valid range: no ladder", func(t *testing.T) {
		tier := ladderTier(seller)
		tier.AskRange = nil
		page, _, _ := runLadder(t, openSupply(tier), map[int64]StatusDeviceRoom{11: roomYes})
		require.Nil(t, page.Tiers[0].PriceSteps)
	})
	t.Run("maintenance: no ladder, no scan", func(t *testing.T) {
		fake := &statusSupplyFake{supply: openSupply(ladderTier(seller))}
		rooms := &statusRoomsFake{answers: map[int64]StatusDeviceRoom{11: roomYes}}
		svc, repo := newStatusTestService(t, fake, rooms)
		repo.set(SettingKeyMaintenanceModeEnabled, "true")
		page, err := svc.Get(context.Background())
		require.NoError(t, err)
		require.True(t, page.Maintenance.Enabled)
		require.Equal(t, StatusTierClosed, page.Tiers[0].State)
		require.Nil(t, page.Tiers[0].PriceSteps)
		require.Empty(t, rooms.asked)
	})
	t.Run("status page disabled: 404", func(t *testing.T) {
		fake := &statusSupplyFake{supply: openSupply(ladderTier(seller))}
		svc, repo := newStatusTestService(t, fake, &statusRoomsFake{})
		repo.set(SettingKeyStatusPageEnabled, "false")
		_, err := svc.Get(context.Background())
		require.ErrorIs(t, err, ErrStatusPageDisabled)
		require.Zero(t, fake.calls.Load())
	})
	t.Run("failed refresh keeps the caps, never the grades", func(t *testing.T) {
		fake := &statusSupplyFake{supply: openSupply(ladderTier(seller))}
		svc, _ := newStatusTestService(t, fake, &statusRoomsFake{answers: map[int64]StatusDeviceRoom{11: roomYes}})
		first, err := svc.Get(context.Background())
		require.NoError(t, err)
		require.Equal(t, allOf("tight"), ladderStates(first.Tiers[0].PriceSteps))
		fake.mu.Lock()
		fake.err = errors.New("db down")
		fake.mu.Unlock()
		svc.snapshot.Store(nil)
		page, err := svc.Get(context.Background())
		require.NoError(t, err)
		require.Equal(t, StatusTierUnknown, page.Tiers[0].State)
		require.Equal(t, ladderCaps(first.Tiers[0].PriceSteps), ladderCaps(page.Tiers[0].PriceSteps))
		require.Equal(t, allOf("unknown"), ladderStates(page.Tiers[0].PriceSteps))
	})
	t.Run("an unknown step is retried soon", func(t *testing.T) {
		fake := &statusSupplyFake{supply: openSupply(ladderTier(ladderListing(11, "0.10"), ladderListing(12, "0.10"), ladderListing(13, "0.10")))}
		svc, _ := newStatusTestService(t, fake, &statusRoomsFake{answers: map[int64]StatusDeviceRoom{11: roomYes, 12: roomYes, 13: roomError}})
		page, err := svc.Get(context.Background())
		require.NoError(t, err)
		// The tier itself is known (available); only a step is unknown.
		require.Equal(t, StatusTierAvailable, page.Tiers[0].State)
		snap := svc.snapshot.Load()
		require.LessOrEqual(t, snap.expiresAt.Sub(snap.catalogAt), statusFailureTTL+statusFailureJitter)
	})
	t.Run("all known: held for the full TTL", func(t *testing.T) {
		fake := &statusSupplyFake{supply: openSupply(ladderTier(seller))}
		svc, _ := newStatusTestService(t, fake, &statusRoomsFake{answers: map[int64]StatusDeviceRoom{11: roomYes}})
		_, err := svc.Get(context.Background())
		require.NoError(t, err)
		snap := svc.snapshot.Load()
		require.Equal(t, statusSnapshotTTL, snap.expiresAt.Sub(snap.catalogAt))
	})
}

// ---- scanning: no early exit, skip only what cannot change an answer ----

func TestStatusLadderReadsPastTheFirstAvailable(t *testing.T) {
	// The first batch confirms the tier (one seller at 3%), but the 30% step
	// is still tight-or-ample: the scan goes on to the next batch (the old
	// check stopped at the first available seller).
	tier := ladderTier()
	answers := map[int64]StatusDeviceRoom{}
	for id := int64(1); id <= statusRoomBatchSize; id++ {
		tier.Listings = append(tier.Listings, ladderListing(id, "0.03"))
		answers[id] = roomFull
	}
	answers[1] = roomYes
	for id := int64(101); id <= 102; id++ {
		tier.Listings = append(tier.Listings, ladderListing(id, "0.30"))
		answers[id] = roomYes
	}
	page, rooms, _ := runLadder(t, openSupply(tier), answers)
	require.Len(t, rooms.asked, statusRoomBatchSize+2)
	require.Equal(t, StatusTierAvailable, page.Tiers[0].State)
	require.Equal(t, []string{"tight", "tight", "tight", "tight", "ample"}, ladderStates(page.Tiers[0].PriceSteps))
}

func TestStatusLadderSkipsWhatCannotChangeAnAnswer(t *testing.T) {
	// 3 cheap sellers decide every step (ample) in the first batch; the
	// 100 pricier ones of the next batches are never read.
	tier := ladderTier()
	answers := map[int64]StatusDeviceRoom{}
	for id := int64(1); id <= 100; id++ {
		tier.Listings = append(tier.Listings, ladderListing(id, "0.30"))
		answers[id] = roomYes
	}
	for id := int64(101); id <= 103; id++ {
		tier.Listings = append(tier.Listings, ladderListing(id, "0.03"))
		answers[id] = roomYes
	}
	page, rooms, _ := runLadder(t, openSupply(tier), answers)
	require.Len(t, rooms.asked, statusRoomBatchSize, "one batch decides every step")
	require.Subset(t, rooms.asked, []int64{101, 102, 103}, "cheapest asks are read first")
	require.Equal(t, []string{"ample", "ample", "ample", "ample", "ample"}, ladderStates(page.Tiers[0].PriceSteps))

	// Blocked cheap sellers decide nothing: every account is read.
	for id := int64(101); id <= 103; id++ {
		answers[id] = roomFull
	}
	for id := int64(1); id <= 100; id++ {
		answers[id] = roomFull
	}
	page, rooms, _ = runLadder(t, openSupply(tier), answers)
	require.Len(t, rooms.asked, 103)
	require.Equal(t, []string{"none", "none", "none", "none", "none"}, ladderStates(page.Tiers[0].PriceSteps))
}

func TestStatusLadderBudgetLeavesUnreadInTheUpperBound(t *testing.T) {
	tier := ladderTier()
	for id := int64(1); id <= 2*statusRoomBatchSize; id++ {
		tier.Listings = append(tier.Listings, ladderListing(id, "0.15"))
	}
	fake := &statusSupplyFake{supply: openSupply(tier)}
	rooms := &slowRooms{}
	repo := &statusSettingsRepo{values: map[string]string{SettingKeyStatusPageEnabled: "true"}}
	svc := NewStatusPageService(repo, NewSettingService(repo, &config.Config{}), fake, rooms, nil, &config.Config{})
	svc.scanBudget = 20 * time.Millisecond
	page, err := svc.Get(context.Background())
	require.NoError(t, err)
	require.Equal(t, []string{"none", "none", "unknown", "unknown", "unknown"}, ladderStates(page.Tiers[0].PriceSteps))
}

func TestStatusLadderReadsDoNotGrowWithSteps(t *testing.T) {
	// The same accounts under ladders of 1, 2, 4 and 5 steps: one database
	// read, and each account's registry/RPM/cost read at most once.
	ranges := []*MarketAskRange{
		{Min: ladderDec("0.03"), Max: ladderDec("0.03"), Step: ladderDec("0.01")},
		{Min: ladderDec("0.03"), Max: ladderDec("0.04"), Step: ladderDec("0.01")},
		{Min: ladderDec("0.03"), Max: ladderDec("0.09"), Step: ladderDec("0.01")},
		ladderRange(),
	}
	wantSteps := []int{1, 2, 4, 5}
	for i, rg := range ranges {
		tier := ladderTier()
		tier.AskRange = rg
		answers := map[int64]StatusDeviceRoom{}
		for id := int64(1); id <= 10; id++ {
			tier.Listings = append(tier.Listings, ladderListing(id, "0.03", func(a *Account, _ *StatusSupplyListing) {
				a.Extra["base_rpm"] = 10
				a.Extra["window_cost_limit"] = 50.0
			}))
			// Blocked: nothing decides early, every account must be read.
			answers[id] = StatusDeviceRoom{Known: true, Room: false, LeasesKnown: true, RPMKnown: true, WindowCostKnown: true, WindowCostHit: true}
		}
		page, rooms, fake := runLadder(t, openSupply(tier), answers)
		require.Len(t, page.Tiers[0].PriceSteps, wantSteps[i])
		require.EqualValues(t, 1, fake.calls.Load(), "one database snapshot")
		require.Len(t, rooms.asked, 10, "each account read once, whatever the number of steps")
	}
}

// ---- the published grades are true and monotone ----

func TestStatusLadderGradesAreTrueAndMonotone(t *testing.T) {
	rank := map[string]int{StatusStepNone: 0, StatusStepTight: 1, StatusStepAmple: 2}
	r := rand.New(rand.NewPCG(3, 5))
	for round := 0; round < 300; round++ {
		tier := ladderTier()
		answers := map[int64]StatusDeviceRoom{}
		type truth struct {
			ask  decimal.Decimal
			room bool
		}
		var truths []truth
		n := r.IntN(9)
		for id := int64(1); id <= int64(n); id++ {
			ask := decimal.New(int64(300+100*r.IntN(28)), -4) // 0.03–0.30, on the grid
			var mut []func(*Account, *StatusSupplyListing)
			var room bool
			switch r.IntN(4) {
			case 0:
				answers[id] = roomYes
				room = true
			case 1:
				answers[id] = roomFull
			case 2:
				answers[id] = roomError
				room = r.IntN(2) == 0 // the truth behind a failed read: either
			case 3:
				mut = append(mut, func(_ *Account, l *StatusSupplyListing) { l.Account = nil; l.AccountUnreadable = true })
				room = r.IntN(2) == 0
			}
			tier.Listings = append(tier.Listings, ladderListing(id, ask.String(), mut...))
			truths = append(truths, truth{ask: ask, room: room})
		}
		page, _, _ := runLadder(t, openSupply(tier), answers)
		steps := page.Tiers[0].PriceSteps
		require.Len(t, steps, 5)
		last := -1
		for _, st := range steps {
			if st.State == StatusStepUnknown {
				continue
			}
			// True: whatever the undetermined accounts really are, a
			// published grade is the grade of the real count.
			actual := 0
			for _, tr := range truths {
				if tr.room && statusAskWithinCap(tr.ask, st.MaxRate) {
					actual++
				}
			}
			require.Equal(t, statusStepGrade(actual), st.State, "round %d cap %s", round, st.MaxRate)
			// Monotone: never worse at a higher cap.
			require.GreaterOrEqual(t, rank[st.State], last, "round %d", round)
			last = rank[st.State]
		}
	}
}

func TestStatusLadderResponseHasNoCounts(t *testing.T) {
	page, _, _ := runLadder(t, openSupply(ladderTier(ladderListing(11, "0.10"), ladderListing(12, "0.12"))),
		map[int64]StatusDeviceRoom{11: roomYes, 12: roomYes})
	for _, st := range page.Tiers[0].PriceSteps {
		require.Contains(t, []string{StatusStepAmple, StatusStepTight, StatusStepNone, StatusStepUnknown}, st.State)
		require.False(t, strings.ContainsAny(st.State, "0123456789"))
		// Caps are configuration: the owners' 0.12 is never a step.
		require.False(t, st.MaxRate.Equal(ladderDec("0.12")))
	}
}

func TestStatusScanOrderInterleavesTiersCheapestFirst(t *testing.T) {
	c := func(tier, bucket int, id int64) statusCandidate {
		return statusCandidate{tier: tier, bucket: bucket, account: &Account{ID: id}}
	}
	perTier := [][]statusCandidate{
		{c(0, 4, 1), c(0, 0, 2), c(0, 2, 3), c(0, 0, 4)},
		nil,
		{c(2, 1, 5)},
		{c(3, 3, 6), c(3, 0, 7)},
	}
	var ids []int64
	for _, x := range statusScanOrder(perTier) {
		ids = append(ids, x.account.ID)
	}
	// Round 1: each tier's cheapest; then the large tier alone, by step
	// (same step keeps the database order).
	require.Equal(t, []int64{2, 5, 7, 4, 6, 3, 1}, ids)
	require.Empty(t, statusScanOrder([][]statusCandidate{nil, nil}))
}

// ---- buyer concurrency leases (acquireBuyerScript's two limits) ----

func TestStatusBuyerSlotFreeMirrorsTheAcquireScript(t *testing.T) {
	cases := []struct {
		total, buyer, totalMax, buyerMax int
		want                             bool
	}{
		{0, 0, 1, 1, true},
		{1, 1, 1, 1, false}, // C=1 with one live buyer lease
		{1, 0, 1, 1, false}, // C=1 with one live owner/platform lease
		{1, 1, 2, 2, true},
		{2, 1, 2, 2, false},
		{1, 1, 2, 1, false}, // a reservation (R=1) would leave no buyer slot
		{0, 0, 0, 0, false}, // no capacity
	}
	for _, tc := range cases {
		require.Equal(t, tc.want, statusBuyerSlotFree(tc.total, tc.buyer, tc.totalMax, tc.buyerMax), "%+v", tc)
	}
	// The query passes the limits buyer dispatch uses: Concurrency for both
	// (marketBuyerSelection: no owner reservation).
	a := statusTestAccount(1)
	a.Concurrency = 3
	q := statusDeviceRoomQuery(a)
	require.Equal(t, 3, q.TotalMax)
	require.Equal(t, 3, q.BuyerMax)
}

func TestStatusLadderBuyerConcurrency(t *testing.T) {
	leases := func(total, buyer int) StatusDeviceRoom {
		return StatusDeviceRoom{Known: true, Room: true, Leases: total, BuyerLeases: buyer, LeasesKnown: true}
	}
	one := func(a *Account, _ *StatusSupplyListing) { a.Concurrency = 1 }
	cases := []struct {
		name  string
		room  StatusDeviceRoom
		want  []string
		state string
	}{
		{"C=1, one live lease, device slot free: no new buyer request fits", leases(1, 1), []string{"none", "none", "none", "none", "none"}, StatusTierBusy},
		{"C=1, an owner lease fills the total", leases(1, 0), []string{"none", "none", "none", "none", "none"}, StatusTierBusy},
		{"C=1, no live lease (an expired one is not counted by the reader)", leases(0, 0), []string{"none", "tight", "tight", "tight", "tight"}, StatusTierAvailable},
		{"lease count unreadable: undetermined", StatusDeviceRoom{Known: true, Room: true}, []string{"none", "unknown", "unknown", "unknown", "unknown"}, StatusTierUnknown},
		{"registry full beats an unreadable lease count", StatusDeviceRoom{Known: true, Room: false}, []string{"none", "none", "none", "none", "none"}, StatusTierBusy},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			page, _, _ := runLadder(t, openSupply(ladderTier(ladderListing(11, "0.10", one))), map[int64]StatusDeviceRoom{11: tc.room})
			require.Equal(t, tc.want, ladderStates(page.Tiers[0].PriceSteps))
			require.Equal(t, tc.state, page.Tiers[0].State, "the plan state uses the same predicate")
		})
	}
}

func TestStatusUnreadableAccountExcludedByItsListingRow(t *testing.T) {
	unreadable := func(_ *Account, l *StatusSupplyListing) { l.Account = nil; l.AccountUnreadable = true }
	for name, mut := range map[string]func(*Account, *StatusSupplyListing){
		"no market membership": func(_ *Account, l *StatusSupplyListing) { l.MarketMember = false },
		"plan mismatch":        func(_ *Account, l *StatusSupplyListing) { p := "pro"; l.ListingPlan = &p },
		"owner inactive":       func(_ *Account, l *StatusSupplyListing) { l.OwnerUserStatus = "disabled" },
		"ownership moved":      func(_ *Account, l *StatusSupplyListing) { o := int64(9); l.LatestOwnerEventOwner = &o },
	} {
		t.Run(name, func(t *testing.T) {
			page, _, _ := runLadder(t, openSupply(ladderTier(ladderListing(11, "0.10", mut, unreadable))), nil)
			require.Equal(t, []string{"none", "none", "none", "none", "none"}, ladderStates(page.Tiers[0].PriceSteps), "never in the upper bound")
			require.Equal(t, StatusTierBusy, page.Tiers[0].State)
		})
	}
}

func TestStatusSkipsUsageLogReadThatCannotChangeAnything(t *testing.T) {
	withCost := func(a *Account, _ *StatusSupplyListing) { a.Extra["window_cost_limit"] = 50.0 }
	miss := StatusDeviceRoom{Known: true, Room: true, LeasesKnown: true, WindowCostKnown: true}
	run := func(cheap StatusDeviceRoom) ([]string, int32) {
		tier := ladderTier(
			ladderListing(1, "0.03"), ladderListing(2, "0.03"), ladderListing(3, "0.03"),
			ladderListing(4, "0.30", withCost),
		)
		stats := &statusWindowStatsFake{cost: 1}
		fake := &statusSupplyFake{supply: openSupply(tier)}
		rooms := &statusRoomsFake{answers: map[int64]StatusDeviceRoom{1: cheap, 2: cheap, 3: cheap, 4: miss}}
		repo := &statusSettingsRepo{values: map[string]string{SettingKeyStatusPageEnabled: "true"}}
		svc := NewStatusPageService(repo, NewSettingService(repo, &config.Config{}), fake, rooms, stats, &config.Config{})
		page, err := svc.Get(context.Background())
		require.NoError(t, err)
		return ladderStates(page.Tiers[0].PriceSteps), stats.calls.Load()
	}
	// Three cheap sellers in the same batch already make every step ample:
	// the pricier seller's usage-log read is skipped (it stays undecided).
	states, calls := run(roomYes)
	require.Equal(t, []string{"ample", "ample", "ample", "ample", "ample"}, states)
	require.Zero(t, calls)
	// Cheap sellers blocked: the 30% step depends on it, so it is read.
	states, calls = run(roomFull)
	require.Equal(t, []string{"none", "none", "none", "none", "tight"}, states)
	require.EqualValues(t, 1, calls)
}
