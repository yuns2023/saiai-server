//go:build unit

package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func mustLoadLocation(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	require.NoError(t, err)
	return loc
}

func utc(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339Nano, s)
	require.NoError(t, err)
	return v.UTC()
}

// Local days come from local midnights by calendar arithmetic: DST days are
// 23 and 25 hours long, neighbors share their boundary, labels are the local
// dates, and days=1 is the local today (inclusive start).
func TestOwnerEarningDaysLocalMidnights(t *testing.T) {
	ny := mustLoadLocation(t, "America/New_York")

	spring := OwnerEarningDays(utc(t, "2026-03-09T16:00:00Z"), ny, 3)
	require.Equal(t, []OwnerEarningDay{
		{Date: "2026-03-07", Start: utc(t, "2026-03-07T05:00:00Z"), End: utc(t, "2026-03-08T05:00:00Z")},
		{Date: "2026-03-08", Start: utc(t, "2026-03-08T05:00:00Z"), End: utc(t, "2026-03-09T04:00:00Z")},
		{Date: "2026-03-09", Start: utc(t, "2026-03-09T04:00:00Z"), End: utc(t, "2026-03-10T04:00:00Z")},
	}, spring)
	require.Equal(t, 23*time.Hour, spring[1].End.Sub(spring[1].Start))

	autumn := OwnerEarningDays(utc(t, "2026-11-02T18:00:00Z"), ny, 2)
	require.Equal(t, "2026-11-01", autumn[0].Date)
	require.Equal(t, 25*time.Hour, autumn[0].End.Sub(autumn[0].Start))
	require.Equal(t, utc(t, "2026-11-02T05:00:00Z"), autumn[1].Start)

	// days=1: today only; the local midnight itself is already today.
	today := OwnerEarningDays(utc(t, "2026-03-09T04:00:00Z"), ny, 1)
	require.Equal(t, []OwnerEarningDay{{Date: "2026-03-09", Start: utc(t, "2026-03-09T04:00:00Z"), End: utc(t, "2026-03-10T04:00:00Z")}}, today)
	require.Equal(t, "2026-03-08", OwnerEarningDays(utc(t, "2026-03-09T03:59:59.999999Z"), ny, 1)[0].Date)

	// Skipped midnights (clocks jump 00:00 → 01:00): the day starts at the
	// first instant after the gap, never at 23:00 of the previous day.
	saoPaulo := OwnerEarningDays(utc(t, "2018-11-04T15:00:00Z"), mustLoadLocation(t, "America/Sao_Paulo"), 2)
	require.Equal(t, []OwnerEarningDay{
		{Date: "2018-11-03", Start: utc(t, "2018-11-03T03:00:00Z"), End: utc(t, "2018-11-04T03:00:00Z")},
		{Date: "2018-11-04", Start: utc(t, "2018-11-04T03:00:00Z"), End: utc(t, "2018-11-05T02:00:00Z")},
	}, saoPaulo)
	require.Equal(t, "2018-11-03", OwnerEarningDays(utc(t, "2018-11-04T02:59:59.999999Z"), mustLoadLocation(t, "America/Sao_Paulo"), 1)[0].Date)
	santiago := OwnerEarningDays(utc(t, "2026-09-06T12:00:00Z"), mustLoadLocation(t, "America/Santiago"), 2)
	require.Equal(t, utc(t, "2026-09-06T04:00:00Z"), santiago[1].Start)
	require.Equal(t, 24*time.Hour, santiago[0].End.Sub(santiago[0].Start))
	// Repeated midnight (01:00 → 00:00): its first occurrence.
	havana := OwnerEarningDays(utc(t, "2026-11-01T12:00:00Z"), mustLoadLocation(t, "America/Havana"), 1)
	require.Equal(t, utc(t, "2026-11-01T04:00:00Z"), havana[0].Start)
	// A skipped calendar day is an empty range.
	apia := OwnerEarningDays(utc(t, "2011-12-30T12:00:00Z"), mustLoadLocation(t, "Pacific/Apia"), 3)
	require.Equal(t, []string{"2011-12-29", "2011-12-30", "2011-12-31"}, []string{apia[0].Date, apia[1].Date, apia[2].Date})
	require.Equal(t, apia[1].Start, apia[1].End)
	require.Equal(t, 24*time.Hour, apia[2].End.Sub(apia[2].Start))
	require.NoError(t, ValidateOwnerEarningDays(apia))

	// 31 days across a month boundary, contiguous and accepted.
	month := OwnerEarningDays(utc(t, "2026-12-01T10:00:00Z"), time.UTC, 31)
	require.Len(t, month, 31)
	require.Equal(t, "2026-11-01", month[0].Date)
	require.Equal(t, "2026-12-01", month[30].Date)
	require.NoError(t, ValidateOwnerEarningDays(month))
	require.NoError(t, ValidateOwnerEarningDays(spring))

	require.ErrorIs(t, ValidateOwnerEarningDays(nil), ErrOwnerEarningInvalidDays)
	require.ErrorIs(t, ValidateOwnerEarningDays(OwnerEarningDays(utc(t, "2026-12-01T10:00:00Z"), time.UTC, 32)), ErrOwnerEarningInvalidDays)
	gap := []OwnerEarningDay{spring[0], spring[2]}
	require.Error(t, ValidateOwnerEarningDays(gap), "days must be contiguous")
	backwards := []OwnerEarningDay{{Date: "x", Start: spring[0].End, End: spring[0].Start}}
	require.Error(t, ValidateOwnerEarningDays(backwards))
}

// Every day of two years in zones with midnight, half-hour and day-skipping
// transitions: Start is the first instant of the labelled local date (the
// instant before it is an earlier date), and days chain without gaps.
func TestOwnerEarningDaysStartAtFirstLocalInstant(t *testing.T) {
	zones := []string{"UTC", "America/New_York", "Europe/London", "America/Sao_Paulo", "America/Santiago", "America/Havana",
		"America/Asuncion", "Asia/Beirut", "Australia/Lord_Howe", "Pacific/Chatham", "Asia/Kolkata", "Pacific/Apia"}
	for _, zone := range zones {
		loc := mustLoadLocation(t, zone)
		for _, year := range []int{2011, 2018, 2026} {
			days := OwnerEarningDays(time.Date(year, 12, 31, 12, 0, 0, 0, loc), loc, 1)
			for at := time.Date(year, 1, 31, 12, 0, 0, 0, loc); at.Year() == year; at = at.AddDate(0, 0, 31) {
				days = append(days, OwnerEarningDays(at, loc, OwnerEarningDailyMaxDays)...)
			}
			for _, day := range days {
				label := day.Date
				require.False(t, day.End.Before(day.Start), "%s %s", zone, label)
				require.Less(t, day.Start.Add(-time.Nanosecond).In(loc).Format("2006-01-02"), label, "%s %s: instant before the start", zone, label)
				if day.End.After(day.Start) {
					require.Equal(t, label, day.Start.In(loc).Format("2006-01-02"), "%s %s: start", zone, label)
					require.Equal(t, label, day.End.Add(-time.Nanosecond).In(loc).Format("2006-01-02"), "%s %s: last instant", zone, label)
				}
			}
		}
	}
}

func TestParseOwnerEarningDailyDays(t *testing.T) {
	for raw, want := range map[string]int{"": 30, "  ": 30, "1": 1, "31": 31, " 7 ": 7} {
		got, err := ParseOwnerEarningDailyDays(raw)
		require.NoError(t, err, raw)
		require.Equal(t, want, got, raw)
	}
	for _, raw := range []string{"0", "32", "-1", "1.5", "abc", "1e1", "99999999999999999999"} {
		_, err := ParseOwnerEarningDailyDays(raw)
		require.ErrorIs(t, err, ErrOwnerEarningInvalidDays, raw)
	}
}

type dailyEarningsRepo struct {
	OwnerEarningRepository
	queries []OwnerEarningDailyQuery
	rows    []OwnerEarningDailyRow
}

func (r *dailyEarningsRepo) DailyEarnings(_ context.Context, q OwnerEarningDailyQuery) ([]OwnerEarningDailyRow, error) {
	r.queries = append(r.queries, q)
	return r.rows, nil
}

// The service builds the days from its own as_of in the user's timezone
// (unknown or empty → the server timezone) and formats exact decimals.
func TestOwnerEarningDailyServiceDaysAndFormatting(t *testing.T) {
	ctx := context.Background()
	repo := &dailyEarningsRepo{rows: []OwnerEarningDailyRow{{Date: "2026-03-09", AccountID: 5, Sales: 2,
		StandardCost: decimal.RequireFromString("1.2500000000"), Amount: decimal.RequireFromString("-0.3000000000"),
		Frozen: decimal.RequireFromString("0.7000000000"), Available: decimal.RequireFromString("-1.0000000000")}}}
	svc := NewOwnerEarningService(repo, nil, nil, nil)
	asOf := utc(t, "2026-03-09T16:00:00Z")
	svc.now = func() time.Time { return asOf }

	view, err := svc.Daily(ctx, 7, "3", "America/New_York")
	require.NoError(t, err)
	require.Len(t, repo.queries, 1)
	q := repo.queries[0]
	require.Equal(t, int64(7), q.OwnerUserID)
	require.Equal(t, asOf, q.AsOf)
	require.Equal(t, OwnerEarningDays(asOf, mustLoadLocation(t, "America/New_York"), 3), q.Days)
	require.Equal(t, asOf, view.AsOf)
	require.Equal(t, []OwnerEarningDailyItem{{Date: "2026-03-09", AccountID: 5, Sales: 2, StandardCost: "1.25", Amount: "-0.3",
		FrozenAmount: "0.7", AvailableAmount: "-1"}}, view.Items)

	for _, tz := range []string{"", "Mars/Olympus"} {
		_, err = svc.Daily(ctx, 7, "", tz)
		require.NoError(t, err)
		last := repo.queries[len(repo.queries)-1]
		require.Equal(t, OwnerEarningDays(asOf, timezone.Location(), OwnerEarningDailyDefaultDays), last.Days, "fallback for %q", tz)
	}

	repo.rows = nil
	view, err = svc.Daily(ctx, 7, "1", "UTC")
	require.NoError(t, err)
	require.NotNil(t, view.Items)
	raw, err := json.Marshal(view)
	require.NoError(t, err)
	require.Contains(t, string(raw), `"items":[]`)

	calls := len(repo.queries)
	for _, bad := range []struct {
		owner int64
		days  string
	}{{0, "1"}, {-1, "1"}, {7, "0"}, {7, "32"}, {7, "x"}} {
		_, err = svc.Daily(ctx, bad.owner, bad.days, "UTC")
		require.Error(t, err, bad)
	}
	require.Len(t, repo.queries, calls, "rejected before the repository")
}

// Labels only on current accounts (from the same statement as
// "current"); every card gets owner_earning strings, "0" when missing.
func TestListOwnedAccountsLabelsAndEarnings(t *testing.T) {
	platform := PlatformAnthropic
	name, email, listed := "Work Max", "up@example.invalid", MarketListingStatusListed
	repo := &hostedOwnerRepoStub{
		labels: []HostedOwnerCurrentAccount{
			{AccountID: 5, ApplicationName: &name, UpstreamEmail: &email, MarketStatus: &listed},
			// Deleted between the two reads: not returned by GetByIDs, so
			// shown as a past account without labels.
			{AccountID: 9, ApplicationName: &name, UpstreamEmail: &email},
		},
		ever: []HostedOwnerHistoricalAccount{{AccountID: 3, Platform: &platform}, {AccountID: 5}, {AccountID: 9}},
		earnings: map[int64]HostedOwnerEarningTotals{
			5: {Last24h: decimal.RequireFromString("0.5000000000"), Last7d: decimal.RequireFromString("-1.2500000000")},
			3: {Last7d: decimal.RequireFromString("2")},
		},
	}
	accounts := &hostedOwnerAccountsStub{rows: []*Account{{ID: 5, Platform: PlatformAnthropic, Type: AccountTypeSetupToken,
		Status: StatusActive, Schedulable: true}}}
	svc := NewHostedOwnerService(repo, accounts)
	now := utc(t, "2026-12-01T10:00:00Z")
	svc.now = func() time.Time { return now }

	list, err := svc.ListOwnedAccounts(context.Background(), 1)
	require.NoError(t, err)
	require.Len(t, list.Items, 3)
	cur, past3, past9 := list.Items[0], list.Items[1], list.Items[2]
	require.Equal(t, int64(5), cur.AccountID)
	require.True(t, cur.Current)
	require.Equal(t, "Work Max", *cur.ApplicationName)
	require.Equal(t, "up@example.invalid", *cur.UpstreamEmail)
	require.Equal(t, "listed", *cur.MarketStatus)
	require.Equal(t, "0.5", cur.Last24h.OwnerEarning)
	require.Equal(t, "-1.25", cur.Last7d.OwnerEarning)

	require.Equal(t, int64(3), past3.AccountID)
	require.False(t, past3.Current)
	require.Nil(t, past3.ApplicationName)
	require.Equal(t, "0", past3.Last24h.OwnerEarning)
	require.Equal(t, "2", past3.Last7d.OwnerEarning)

	require.Equal(t, int64(9), past9.AccountID)
	require.False(t, past9.Current, "only accounts the account read returned are current")
	require.Nil(t, past9.ApplicationName)
	require.Nil(t, past9.UpstreamEmail)
	require.Nil(t, past9.MarketStatus)
	require.Equal(t, "0", past9.Last7d.OwnerEarning)

	require.Equal(t, [][4]any{{int64(1), now.Add(-7 * 24 * time.Hour), now.Add(-24 * time.Hour), now}}, repo.earningCalls)

	raw, err := json.Marshal(list.Items[1])
	require.NoError(t, err)
	for _, key := range []string{`"application_name":null`, `"upstream_email":null`, `"market_status":null`, `"owner_earning":"2"`} {
		require.Contains(t, string(raw), key)
	}

	// No accounts at all: no earnings query.
	empty := &hostedOwnerRepoStub{labels: []HostedOwnerCurrentAccount{}}
	list, err = NewHostedOwnerService(empty, accounts).ListOwnedAccounts(context.Background(), 1)
	require.NoError(t, err)
	require.Empty(t, list.Items)
	require.Empty(t, empty.earningCalls)
}

// owner_share_rate = 1 − cut (4 decimals) on every view; ask_rank /
// ask_rank_total are asked for only while listed with an ask, and are both
// set or both null.
func TestOwnerMarketViewShareRateAndAskRank(t *testing.T) {
	ctx := context.Background()
	pro := "pro"
	group := int64(3)
	repo := &fakeMarketRepo{account: marketTestAccount(7)}
	settings := &marketSettingRepo{values: map[string]string{}}
	svc := NewMarketListingService(repo, settings)

	view, err := svc.OwnerGet(ctx, 7, 11)
	require.NoError(t, err)
	require.Equal(t, "0.8000", view.OwnerShareRate, "default cut 0.2")
	require.Nil(t, view.AskRank)
	require.Nil(t, view.AskRankTotal)
	for cut, want := range map[string]string{"0.25": "0.7500", "1": "0.0000", "0": "1.0000", "0.1234": "0.8766", "bad": "0.8000"} {
		settings.values[SettingKeyMarketPlatformCutRate] = cut
		view, err = svc.OwnerGet(ctx, 7, 11)
		require.NoError(t, err)
		require.Equal(t, want, view.OwnerShareRate, cut)
	}
	delete(settings.values, SettingKeyMarketPlatformCutRate)

	// Unlisted, or listed in a fixed tier: no rank query.
	repo.listing = &MarketListing{AccountID: 11, OwnerUserID: 7, Plan: &pro, Status: MarketListingStatusUnlisted, Version: 1}
	repo.askRank = &MarketAskRank{Rank: 1, Total: 1}
	view, err = svc.OwnerGet(ctx, 7, 11)
	require.NoError(t, err)
	require.Nil(t, view.AskRank)
	repo.listing = &MarketListing{AccountID: 11, OwnerUserID: 7, Plan: &pro, Status: MarketListingStatusListed, SelectedGroupID: &group, Version: 2}
	view, err = svc.OwnerGet(ctx, 7, 11)
	require.NoError(t, err)
	require.Nil(t, view.AskRank)
	require.Empty(t, repo.rankQueries)

	// Listed with an ask: the repository decides (owner and account passed).
	repo.listing.AskRate = fpDec("0.05")
	repo.askRank = &MarketAskRank{Rank: 2, Total: 7, Version: 2}
	view, err = svc.OwnerGet(ctx, 7, 11)
	require.NoError(t, err)
	require.Equal(t, int64(2), *view.AskRank)
	require.Equal(t, int64(7), *view.AskRankTotal)
	require.Equal(t, [][2]int64{{7, 11}}, repo.rankQueries)
	// The listing changed between the two reads: no rank next to this ask.
	repo.askRank = &MarketAskRank{Rank: 1, Total: 7, Version: 3}
	view, err = svc.OwnerGet(ctx, 7, 11)
	require.NoError(t, err)
	require.Nil(t, view.AskRank)
	require.Nil(t, view.AskRankTotal)
	repo.askRank = nil
	view, err = svc.OwnerGet(ctx, 7, 11)
	require.NoError(t, err)
	require.Nil(t, view.AskRank)
	require.Nil(t, view.AskRankTotal)

	raw, err := json.Marshal(view)
	require.NoError(t, err)
	require.Contains(t, string(raw), `"ask_rank":null`)
	require.Contains(t, string(raw), `"ask_rank_total":null`)
	require.Contains(t, string(raw), `"owner_share_rate":"0.8000"`)
}
