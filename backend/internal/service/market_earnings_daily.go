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
// (n = 1: today), oldest first. Boundaries are local midnights computed by
// calendar arithmetic (never "minus 24h"), shared between neighbors, so
// the ranges are contiguous.
func OwnerEarningDays(asOf time.Time, loc *time.Location, n int) []OwnerEarningDay {
	if loc == nil {
		loc = time.UTC
	}
	local := asOf.In(loc)
	y, m, d := local.Date()
	first := d - (n - 1)
	midnight := func(day int) time.Time { return time.Date(y, m, day, 0, 0, 0, 0, loc).UTC() }
	out := make([]OwnerEarningDay, 0, n)
	for i := 0; i < n; i++ {
		day := first + i
		out = append(out, OwnerEarningDay{
			// Calendar label without zone arithmetic (a skipped local
			// midnight cannot move it).
			Date:  time.Date(y, m, day, 12, 0, 0, 0, time.UTC).Format("2006-01-02"),
			Start: midnight(day),
			End:   midnight(day + 1),
		})
	}
	return out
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
