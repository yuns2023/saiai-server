package service

import (
	"slices"

	"github.com/shopspring/decimal"
)

// Price ladder of the public status page: per free-pricing tier, a few 最高价
// (key max price) steps and, for each, whether a NEW buyer device on a fresh
// non-sticky session would find an account priced at or below that step.
//
// The steps come from the tier's configuration (range and grid), never from
// the owners' prices. Each step answers "how many distinct accounts could take
// a new buyer device right now at this cap": 0 → none, 1–2 → tight, ≥ 3 →
// ample. The check keeps a lower bound (confirmed accounts) and an upper bound
// (confirmed plus undetermined ones); a step is published only when both
// bounds give the same grade, otherwise it is unknown. No count, price or
// account is ever published.

// Price step states (contract: unknown values render as unknown).
const (
	StatusStepAmple   = "ample"
	StatusStepTight   = "tight"
	StatusStepNone    = "none"
	StatusStepUnknown = "unknown"
)

const (
	// statusStepAmpleMin: this many distinct accounts make a step ample.
	statusStepAmpleMin = 3
	// statusMaxPriceSteps bounds the ladder (lowest, highest, three anchors).
	statusMaxPriceSteps = 5
)

// statusStepAnchors are the 10% / 15% / 20% of the official price, in 1e-4
// units (the market rate scale).
var statusStepAnchors = []int64{1000, 1500, 2000}

// StatusPriceStep is one published step: a cap and its state.
type StatusPriceStep struct {
	MaxRate decimal.Decimal
	State   string
}

// statusRateUnits converts a valid market rate (≤ 4 decimals, < 1e6) to
// integer 1e-4 units.
func statusRateUnits(v decimal.Decimal) int64 {
	return v.Shift(marketRateDecimals).IntPart()
}

// statusPriceSteps returns the caps of a tier's ladder, ascending (nil for an
// invalid range). The lowest and the highest valid ask are always steps; the
// 10% / 15% / 20% anchors inside the range are snapped down to the grid. With
// no anchor strictly inside and at least three grid points, the points about
// one third and two thirds along the grid are used instead. At most 5 steps.
func statusPriceSteps(r *MarketAskRange) []decimal.Decimal {
	if !r.Valid() {
		return nil
	}
	lo, hi, step := statusRateUnits(r.Min), statusRateUnits(r.Max), statusRateUnits(r.Step)
	if step <= 0 || lo > hi {
		return nil
	}
	// n: index of the highest valid ask on the grid lo + k*step.
	n := (hi - lo) / step
	idx := []int64{0, n}
	interior := false
	for _, a := range statusStepAnchors {
		if a < lo || a > hi {
			continue
		}
		k := (a - lo) / step
		if k > 0 && k < n {
			interior = true
		}
		idx = append(idx, k)
	}
	if !interior && n >= 2 {
		// Rounded to the nearest grid index (n/3 + ½, 2n/3 + ½).
		idx = append(idx, (2*n+3)/6, (4*n+3)/6)
	}
	slices.Sort(idx)
	idx = slices.Compact(idx)
	if len(idx) > statusMaxPriceSteps {
		idx = idx[:statusMaxPriceSteps]
	}
	out := make([]decimal.Decimal, len(idx))
	for i, k := range idx {
		out[i] = decimal.New(lo+k*step, -marketRateDecimals)
	}
	return out
}

// statusAskWithinCap is the buyer's price filter: an account serves a key
// when its ask is at or below the key's cap, compared as exact decimals
// (marketAskCandidates, marketAskFreshUnderCap, evaluateMarketAskQuote).
func statusAskWithinCap(ask, capRate decimal.Decimal) bool {
	return !ask.GreaterThan(capRate)
}

// statusStepGrade grades a number of distinct accounts.
func statusStepGrade(n int) string {
	switch {
	case n >= statusStepAmpleMin:
		return StatusStepAmple
	case n > 0:
		return StatusStepTight
	default:
		return StatusStepNone
	}
}

// statusLadder tallies one tier: every account is bucketed by its ask into
// the first step that covers it (so a step's total is a prefix sum), as
// confirmed (can take a new buyer device) or pending (not decided: unread,
// unread at the scan budget, or a failed read).
type statusLadder struct {
	steps     []decimal.Decimal
	confirmed []int
	pending   []int
	// unknownAll: the listings could not be read (no finite upper bound).
	unknownAll bool
}

func newStatusLadder(r *MarketAskRange) *statusLadder {
	steps := statusPriceSteps(r)
	if len(steps) == 0 {
		return nil
	}
	return &statusLadder{steps: steps, confirmed: make([]int, len(steps)), pending: make([]int, len(steps))}
}

// bucket is the first step whose cap covers the ask (-1: above every step,
// which a valid ask never is).
func (l *statusLadder) bucket(ask decimal.Decimal) int {
	if l == nil {
		return -1
	}
	for i, s := range l.steps {
		if statusAskWithinCap(ask, s) {
			return i
		}
	}
	return -1
}

// bounds returns the lower and upper bound of step i.
func (l *statusLadder) bounds(i int) (lower, upper int) {
	for b := 0; b <= i; b++ {
		lower += l.confirmed[b]
		upper += l.confirmed[b] + l.pending[b]
	}
	return lower, upper
}

// undecidedFrom reports whether any step at or above bucket b still has
// bounds of different grades (an account in bucket b can change it).
func (l *statusLadder) undecidedFrom(b int) bool {
	if l == nil || b < 0 || l.unknownAll {
		return false
	}
	lower, upper := l.bounds(b)
	for i := b; i < len(l.steps); i++ {
		if i > b {
			lower += l.confirmed[i]
			upper += l.confirmed[i] + l.pending[i]
		}
		if statusStepGrade(lower) != statusStepGrade(upper) {
			return true
		}
	}
	return false
}

// states publishes the ladder: a grade where both bounds agree, else unknown.
func (l *statusLadder) states() []StatusPriceStep {
	if l == nil {
		return nil
	}
	out := make([]StatusPriceStep, len(l.steps))
	lower, upper := 0, 0
	for i, s := range l.steps {
		lower += l.confirmed[i]
		upper += l.confirmed[i] + l.pending[i]
		state := StatusStepUnknown
		if !l.unknownAll && statusStepGrade(lower) == statusStepGrade(upper) {
			state = statusStepGrade(lower)
		}
		out[i] = StatusPriceStep{MaxRate: s, State: state}
	}
	return out
}

// statusStepsWithState copies the caps of a published ladder with one state
// (a degraded snapshot keeps the steps, never their old grades).
func statusStepsWithState(in []StatusPriceStep, state string) []StatusPriceStep {
	if in == nil {
		return nil
	}
	out := make([]StatusPriceStep, len(in))
	for i, s := range in {
		out[i] = StatusPriceStep{MaxRate: s.MaxRate, State: state}
	}
	return out
}
