package service

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/shopspring/decimal"
)

// Owner earnings per local day and account (GET /api/v1/hosted/earnings/daily).
//
// The days are calendar days of the user's timezone (the timezone package
// rules: an empty or unknown name falls back to the server timezone). Go
// computes them from one as_of: at most 31 local dates, each with its UTC
// [start, end) range taken from local midnights (so DST days are 23 or 25
// hours long), and hands the ranges to SQL. The zone name never reaches the
// database.
//
// Only accrue and reverse entries are counted (converts belong to no
// account; the summary card shows them). A reverse counts on the day it was
// written. Frozen vs available is judged once against as_of; "available"
// here means "no longer frozen", which is not the same as "can be converted"
// (converts and reverses are netted in the summary only).

const (
	OwnerEarningDailyDefaultDays = 30
	OwnerEarningDailyMaxDays     = 31
)

var ErrOwnerEarningInvalidDays = infraerrors.BadRequest("MARKET_EARNING_INVALID_DAYS", "days must be an integer between 1 and 31")

// OwnerEarningDay is one local calendar day: Date (YYYY-MM-DD in the user's
// timezone) and its UTC range [Start, End).
type OwnerEarningDay struct {
	Date  string
	Start time.Time
	End   time.Time
}

// OwnerEarningDailyQuery: Days are contiguous, oldest first; AsOf decides
// frozen vs available.
type OwnerEarningDailyQuery struct {
	OwnerUserID int64
	Days        []OwnerEarningDay
	AsOf        time.Time
}

// OwnerEarningDailyRow is one (day, account) aggregate.
type OwnerEarningDailyRow struct {
	Date         string
	AccountID    int64
	Sales        int64
	StandardCost decimal.Decimal
	Amount       decimal.Decimal
	Frozen       decimal.Decimal
	Available    decimal.Decimal
}

// OwnerEarningDailyItem is one row of GET /api/v1/hosted/earnings/daily.
// Amounts are exact decimal strings (USD); amount may be "0" or negative
// (reverses) and always equals frozen_amount + available_amount.
type OwnerEarningDailyItem struct {
	Date            string `json:"date"`
	AccountID       int64  `json:"account_id"`
	Sales           int64  `json:"sales"`
	StandardCost    string `json:"standard_cost"`
	Amount          string `json:"amount"`
	FrozenAmount    string `json:"frozen_amount"`
	AvailableAmount string `json:"available_amount"`
}

// OwnerEarningDailyView is the body of GET /api/v1/hosted/earnings/daily:
// items newest day first, then by account id; empty when nothing matched.
type OwnerEarningDailyView struct {
	AsOf  time.Time               `json:"as_of"`
	Items []OwnerEarningDailyItem `json:"items"`
}

// ParseOwnerEarningDailyDays reads ?days=: blank = 30, else an integer in
// [1, 31].
func ParseOwnerEarningDailyDays(raw string) (int, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return OwnerEarningDailyDefaultDays, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > OwnerEarningDailyMaxDays {
		return 0, ErrOwnerEarningInvalidDays
	}
	return n, nil
}

// OwnerEarningDays returns the n local days ending with as_of's local day
// (n = 1: today), oldest first. Each boundary is the first instant of a
// calendar date in loc (localDayStart; never "minus 24h"), shared between
// neighbors, so the ranges are contiguous. It is only used for the last
// ≤ 31 days before as_of; see localDayStart for the transitions it assumes.
func OwnerEarningDays(asOf time.Time, loc *time.Location, n int) []OwnerEarningDay {
	if loc == nil {
		loc = time.UTC
	}
	y, m, d := asOf.In(loc).Date()
	first := d - (n - 1)
	out := make([]OwnerEarningDay, 0, n)
	start := localDayStart(y, m, first, loc)
	for i := 0; i < n; i++ {
		day := first + i
		end := localDayStart(y, m, day+1, loc)
		out = append(out, OwnerEarningDay{
			// Calendar label without zone arithmetic.
			Date:  time.Date(y, m, day, 12, 0, 0, 0, time.UTC).Format("2006-01-02"),
			Start: start,
			End:   end,
		})
		start = end
	}
	return out
}

// localDayStart returns the first instant (UTC) whose calendar date in loc
// is (y, m, d) or later; d may overflow the month (calendar
// normalization). That is local midnight; where the zone skips midnight
// (clocks jump 00:00 → 01:00) it is the first instant after the gap, and a
// repeated midnight gives its first occurrence. time.Date alone may
// normalize a skipped midnight back to 23:00 of the previous day, which
// would move that hour into the wrong date.
func localDayStart(y int, m time.Month, d int, loc *time.Location) time.Time {
	calendar := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	ty, tm, td := calendar.Date()
	target := ty*10000 + int(tm)*100 + td
	reached := func(t time.Time) bool {
		ly, lm, ld := t.In(loc).Date()
		return ly*10000+int(lm)*100+ld >= target
	}
	if guess := time.Date(ty, tm, td, 0, 0, 0, 0, loc); reached(guess) && !reached(guess.Add(-time.Nanosecond)) {
		return guess.UTC()
	}
	// The binary search assumes the local date does not run backwards
	// across a date change inside the ±48h window, and that UTC offsets
	// (plus one skipped day) stay well inside it. That holds for current
	// IANA rules, but historical counterexamples exist: Antarctica/Casey at
	// 2010-03-04T14:59:59Z went from local 03-05 01:59:59 back to 03-04
	// 23:00, so for such a day the result is one valid boundary, not
	// necessarily the first. Callers only ask for the last ≤ 31 days.
	lo, hi := calendar.Add(-48*time.Hour), calendar.Add(48*time.Hour)
	for hi.Sub(lo) > time.Nanosecond {
		mid := lo.Add(hi.Sub(lo) / 2)
		if reached(mid) {
			hi = mid
		} else {
			lo = mid
		}
	}
	return hi.UTC()
}

// ValidateOwnerEarningDays checks the shape the daily query relies on: 1–31
// days, each Start ≤ End, each End = the next Start (contiguous, sorted).
func ValidateOwnerEarningDays(days []OwnerEarningDay) error {
	if len(days) < 1 || len(days) > OwnerEarningDailyMaxDays {
		return ErrOwnerEarningInvalidDays
	}
	for i, d := range days {
		if d.End.Before(d.Start) {
			return fmt.Errorf("owner earning day %s: end before start", d.Date)
		}
		if i > 0 && !days[i-1].End.Equal(d.Start) {
			return fmt.Errorf("owner earning day %s: not contiguous with %s", d.Date, days[i-1].Date)
		}
	}
	return nil
}

// Daily returns the owner's own earnings per local day and account.
func (s *OwnerEarningService) Daily(ctx context.Context, ownerUserID int64, rawDays, userTZ string) (*OwnerEarningDailyView, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if ownerUserID <= 0 {
		return nil, ErrOwnerEarningInvalidQuery
	}
	n, err := ParseOwnerEarningDailyDays(rawDays)
	if err != nil {
		return nil, err
	}
	asOf := s.clock().UTC()
	days := OwnerEarningDays(asOf, timezone.UserLocation(userTZ), n)
	rows, err := s.repo.DailyEarnings(ctx, OwnerEarningDailyQuery{OwnerUserID: ownerUserID, Days: days, AsOf: asOf})
	if err != nil {
		return nil, err
	}
	out := &OwnerEarningDailyView{AsOf: asOf, Items: make([]OwnerEarningDailyItem, 0, len(rows))}
	for _, r := range rows {
		out.Items = append(out.Items, OwnerEarningDailyItem{
			Date:            r.Date,
			AccountID:       r.AccountID,
			Sales:           r.Sales,
			StandardCost:    r.StandardCost.String(),
			Amount:          r.Amount.String(),
			FrozenAmount:    r.Frozen.String(),
			AvailableAmount: r.Available.String(),
		})
	}
	return out, nil
}

func (s *OwnerEarningService) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}
