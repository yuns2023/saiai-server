package service

import (
	"bytes"
	"context"
	"encoding/json"
	"regexp"
	"strconv"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/shopspring/decimal"
)

// Free pricing (B), BE1: schema, admin / owner / key rules. No sale happens
// in an ask tier yet: market_free_pricing_enabled defaults to false, owners
// cannot list into ask tiers while it is off, and the final admission
// refuses every admission into an ask tier (EvaluateMarketAdmission) until
// BE2 adds the ask selection, the locked quote and its billing.
//
// Prices (ask, cap, range bounds) are multipliers of the standard price,
// fixed-point decimals with at most 4 decimals (NUMERIC(10,4)), exchanged as
// decimal strings, never floats.

const (
	MarketPricingFixed = "fixed"
	MarketPricingAsk   = "ask"

	// MarketListingActionOwnerSetAsk: the owner changed the ask of a listing
	// in the same ask tier (not a mode switch: never counted by the
	// 共享/自用 cooldown; limited by market_ask_change_min_interval_minutes).
	MarketListingActionOwnerSetAsk = "owner_set_ask"
	// MarketListingActionGroupAskRangeChanged: the tier's ask range changed
	// and the listing's ask is no longer allowed (unlisted like a demotion,
	// only that listing).
	MarketListingActionGroupAskRangeChanged = "group_ask_range_changed"

	// marketRefusalAskPending: BE1 refuses every admission into an ask tier
	// (buyer and platform classes), judged on the group row in the database.
	marketRefusalAskPending = "ask_pricing_pending"

	marketRateDecimals = 4
	// DefaultMarketAskChangeMinIntervalMinutes / MaxMarketAskChangeMinIntervalMinutes
	// bound market_ask_change_min_interval_minutes (0 = no limit).
	DefaultMarketAskChangeMinIntervalMinutes = 60
	MaxMarketAskChangeMinIntervalMinutes     = 1440
)

// MarketAskPriceActions are the events that set the current ask of a
// listing: the interval of market_ask_change_min_interval_minutes runs from
// the latest of them that carries an ask (listing into an ask tier, switching
// into one, or an ask change).
var MarketAskPriceActions = []string{MarketListingActionOwnerList, MarketListingActionOwnerSwitch, MarketListingActionOwnerSetAsk}

var (
	ErrMarketPricingImmutable = infraerrors.BadRequest("MARKET_PRICING_IMMUTABLE",
		"market_pricing is set on create only; an ask tier stays a tier with a plan (delete the group instead)")
	ErrMarketAskRangeInvalid = infraerrors.BadRequest("MARKET_ASK_RANGE_INVALID",
		"an ask tier needs market_tier, a market_plan and market_ask_min/max/step as decimal strings with at most 4 decimals, min > 0, step > 0, min <= max; a fixed group has no range")
	ErrMarketAskRoutingForbidden = infraerrors.BadRequest("MARKET_ASK_ROUTING_FORBIDDEN",
		"an ask tier cannot use model routing")
	ErrMarketAskOverrideForbidden = infraerrors.BadRequest("MARKET_ASK_OVERRIDE_FORBIDDEN",
		"an ask tier does not take user rate overrides")
	ErrMarketAskAdminMemberForbidden = infraerrors.BadRequest("MARKET_ASK_ADMIN_MEMBER_FORBIDDEN",
		"an ask tier has no admin-bound accounts (owners list their accounts)")
	ErrMarketFreePricingDisabled = infraerrors.BadRequest("MARKET_FREE_PRICING_DISABLED",
		"free pricing is not enabled")
	ErrMarketCapRequired = infraerrors.BadRequest("MARKET_CAP_REQUIRED",
		"a key bound to an ask tier needs market_max_rate")
	ErrMarketCapInvalid = infraerrors.BadRequest("MARKET_CAP_INVALID",
		"market_max_rate must be a positive decimal string with at most 4 decimals")
	ErrMarketAskSmartSwitchForbidden = infraerrors.BadRequest("MARKET_ASK_SMART_SWITCH_FORBIDDEN",
		"smart switching cannot use an ask tier as its base or candidate group")
)

// NewMarketAskInvalidError: the ask is outside the tier's range or off its
// grid (metadata min/max/step as decimal strings); r = nil for an ask sent
// to a fixed tier (no metadata).
func NewMarketAskInvalidError(r *MarketAskRange) error {
	err := infraerrors.BadRequest("MARKET_ASK_INVALID",
		"ask_rate must be a decimal string within [min, max] on the grid min + k*step")
	if r == nil {
		return err
	}
	return err.WithMetadata(map[string]string{
		"min": r.Min.String(), "max": r.Max.String(), "step": r.Step.String(),
	})
}

// NewMarketAskChangeTooSoonError is the 429 of an ask change inside the
// interval: metadata next_ask_change_at (RFC3339, database time, rounded up)
// and retry_after_seconds (copied into Retry-After by the handler).
func NewMarketAskChangeTooSoonError(next time.Time, retryAfterSeconds int64) error {
	if retryAfterSeconds < 1 {
		retryAfterSeconds = 1
	}
	at := ceilToSecond(next).Format(time.RFC3339)
	return infraerrors.TooManyRequests("MARKET_ASK_CHANGE_TOO_SOON", "the ask can be changed again at "+at).
		WithMetadata(map[string]string{
			"next_ask_change_at":  at,
			"retry_after_seconds": strconv.FormatInt(retryAfterSeconds, 10),
		})
}

// NewMarketCapBelowMinError: the key's cap is below the tier's minimum ask.
func NewMarketCapBelowMinError(min decimal.Decimal) error {
	return infraerrors.BadRequest("MARKET_CAP_BELOW_MIN", "market_max_rate is below the tier's minimum ask "+min.String()).
		WithMetadata(map[string]string{"min": min.String()})
}

// marketRatePattern: digits, optionally a dot and 1-4 digits; at most 6
// integer digits (NUMERIC(10,4)). No sign, exponent, whitespace or "NaN".
var marketRatePattern = regexp.MustCompile(`^[0-9]{1,6}(\.[0-9]{1,4})?$`)

// ParseMarketRate parses a price multiplier (ask, cap, range bound): a
// decimal string with at most 4 decimals and > 0. Over-precision is refused,
// never rounded.
func ParseMarketRate(s string) (decimal.Decimal, bool) {
	if !marketRatePattern.MatchString(s) {
		return decimal.Zero, false
	}
	v, err := decimal.NewFromString(s)
	if err != nil || !v.IsPositive() {
		return decimal.Zero, false
	}
	return v, true
}

// ParseStoredMarketRate reads a NUMERIC(10,4) column value ("0.3000").
func ParseStoredMarketRate(s *string) *decimal.Decimal {
	if s == nil {
		return nil
	}
	v, err := decimal.NewFromString(*s)
	if err != nil {
		return nil
	}
	return &v
}

// MarketRateString formats a rate for storage / JSON (nil → nil).
func MarketRateString(v *decimal.Decimal) *string {
	if v == nil {
		return nil
	}
	s := v.String()
	return &s
}

// MarketAskRange is the ask range of a free pricing tier.
type MarketAskRange struct {
	Min  decimal.Decimal
	Max  decimal.Decimal
	Step decimal.Decimal
}

func validMarketRateValue(v decimal.Decimal) bool {
	return v.IsPositive() && v.Equal(v.Truncate(marketRateDecimals)) && v.LessThan(decimal.NewFromInt(1000000))
}

// Valid: min > 0, step > 0, min <= max, at most 4 decimals each. The width
// need not be a multiple of step.
func (r *MarketAskRange) Valid() bool {
	return r != nil && validMarketRateValue(r.Min) && validMarketRateValue(r.Max) && validMarketRateValue(r.Step) &&
		!r.Min.GreaterThan(r.Max)
}

// Allows reports an ask in [min, max] on the grid min + k*step (ask == min is
// always on the grid; ask == max only when it lies on the grid).
func (r *MarketAskRange) Allows(ask decimal.Decimal) bool {
	if r == nil || !validMarketRateValue(ask) || ask.LessThan(r.Min) || ask.GreaterThan(r.Max) || !r.Step.IsPositive() {
		return false
	}
	return ask.Sub(r.Min).Mod(r.Step).IsZero()
}

// NormalizeMarketPricing maps "" (groups built before migration 139 or
// in-memory test groups) to fixed.
func NormalizeMarketPricing(p string) string {
	if p == MarketPricingAsk {
		return MarketPricingAsk
	}
	return MarketPricingFixed
}

// IsMarketAsk reports a free pricing (ask) group.
func (g *Group) IsMarketAsk() bool {
	return g != nil && g.MarketPricing == MarketPricingAsk
}

// AskRange returns the stored range of an ask group (nil when incomplete or
// not an ask group).
func (g *Group) AskRange() *MarketAskRange {
	if !g.IsMarketAsk() || g.MarketAskMin == nil || g.MarketAskMax == nil || g.MarketAskStep == nil {
		return nil
	}
	return &MarketAskRange{Min: *g.MarketAskMin, Max: *g.MarketAskMax, Step: *g.MarketAskStep}
}

// validateMarketPricing checks the free pricing rules of a group as it will
// be stored (also enforced by the migration 139 CHECK and trigger): fixed
// groups have no range; an ask group is a market tier with a plan, a valid
// range and no model routing.
func (g *Group) validateMarketPricing() error {
	if g == nil {
		return nil
	}
	switch g.MarketPricing {
	case "", MarketPricingFixed:
		if g.MarketAskMin != nil || g.MarketAskMax != nil || g.MarketAskStep != nil {
			return ErrMarketAskRangeInvalid
		}
		return nil
	case MarketPricingAsk:
	default:
		return ErrMarketAskRangeInvalid
	}
	if !g.MarketTier || g.MarketPlan == nil || !g.AskRange().Valid() {
		return ErrMarketAskRangeInvalid
	}
	if len(g.ModelRouting) > 0 {
		return ErrMarketAskRoutingForbidden
	}
	return nil
}

// MarketAskTierLookup is implemented by the group repository: which of the
// given groups (deleted ones included: pricing never changes) are ask tiers.
type MarketAskTierLookup interface {
	ListMarketAskTierIDs(ctx context.Context, groupIDs []int64) ([]int64, error)
}

// marketAskTierIDs returns the ask tiers among groupIDs. These prechecks
// only give clear errors early; the migration 139 triggers are the
// guarantee, so a repository without the lookup (test doubles) skips them.
func marketAskTierIDs(ctx context.Context, repo GroupRepository, groupIDs []int64) ([]int64, error) {
	if len(groupIDs) == 0 {
		return nil, nil
	}
	lookup, ok := repo.(MarketAskTierLookup)
	if !ok {
		return nil, nil
	}
	return lookup.ListMarketAskTierIDs(ctx, groupIDs)
}

// rejectMarketAskAdminMembers refuses an admin binding into an ask tier
// before anything is written (the account_groups trigger is the guarantee).
func rejectMarketAskAdminMembers(ctx context.Context, repo GroupRepository, groupIDs []int64) error {
	ids, err := marketAskTierIDs(ctx, repo, groupIDs)
	if err != nil {
		return err
	}
	if len(ids) > 0 {
		return ErrMarketAskAdminMemberForbidden
	}
	return nil
}

// marketSmartSwitchPolicyPresent: a policy that can route (enabled) or names
// candidate groups. A disabled empty policy object is no policy.
func marketSmartSwitchPolicyPresent(p *domain.KeySmartSwitchPolicy) bool {
	return p != nil && (p.Enabled || len(p.GroupIDs) > 0)
}

// MarketRateInput is a decimal-string request field with presence: Set =
// the field was sent; Value nil = null or ""; Malformed = sent but not a
// string (e.g. a JSON number: prices are never floats).
type MarketRateInput struct {
	Set       bool
	Value     *string
	Malformed bool
}

// parse returns (nil, true) for absent / null / "", (v, true) for a valid
// rate and (nil, false) otherwise.
func (in MarketRateInput) parse() (*decimal.Decimal, bool) {
	if in.Malformed {
		return nil, false
	}
	if !in.Set || in.Value == nil || *in.Value == "" {
		return nil, true
	}
	v, ok := ParseMarketRate(*in.Value)
	if !ok {
		return nil, false
	}
	return &v, true
}

// sentValue reports a field that was sent with a non-empty value or
// malformed.
func (in MarketRateInput) sentValue() bool {
	return in.Malformed || (in.Set && in.Value != nil && *in.Value != "")
}

// applyMarketPricingCreate fills the pricing fields of a new group.
func applyMarketPricingCreate(g *Group, pricing string, min, max, step MarketRateInput) error {
	switch pricing {
	case "", MarketPricingFixed:
		if min.sentValue() || max.sentValue() || step.sentValue() {
			return ErrMarketAskRangeInvalid
		}
		g.MarketPricing = MarketPricingFixed
		return nil
	case MarketPricingAsk:
	default:
		return ErrMarketAskRangeInvalid
	}
	g.MarketPricing = MarketPricingAsk
	for _, f := range []struct {
		in  MarketRateInput
		out **decimal.Decimal
	}{{min, &g.MarketAskMin}, {max, &g.MarketAskMax}, {step, &g.MarketAskStep}} {
		v, ok := f.in.parse()
		if !ok || v == nil {
			return ErrMarketAskRangeInvalid
		}
		*f.out = v
	}
	return nil
}

// applyMarketPricingUpdate applies a group update to the pricing fields:
// market_pricing never changes; an ask tier is never demoted and keeps a
// plan; each range bound sent replaces the stored one (absent keeps it,
// null is invalid on an ask tier); a fixed group takes no range.
func applyMarketPricingUpdate(g *Group, input *UpdateGroupInput) error {
	current := g.MarketPricing
	if current == "" {
		current = MarketPricingFixed
	}
	if input.MarketPricing != nil && *input.MarketPricing != current {
		return ErrMarketPricingImmutable
	}
	if current != MarketPricingAsk {
		if input.MarketAskMin.sentValue() || input.MarketAskMax.sentValue() || input.MarketAskStep.sentValue() {
			return ErrMarketAskRangeInvalid
		}
		return nil
	}
	if input.MarketTier != nil && !*input.MarketTier {
		return ErrMarketPricingImmutable
	}
	if input.MarketPlanSet && normalizeGroupMarketPlan(input.MarketPlan) == nil {
		return ErrMarketPricingImmutable
	}
	if len(input.CopyAccountsFromGroupIDs) > 0 {
		return ErrMarketAskAdminMemberForbidden
	}
	for _, f := range []struct {
		in    MarketRateInput
		out   **decimal.Decimal
		write *bool
	}{
		{input.MarketAskMin, &g.MarketAskMin, &g.MarketAskMinWrite},
		{input.MarketAskMax, &g.MarketAskMax, &g.MarketAskMaxWrite},
		{input.MarketAskStep, &g.MarketAskStep, &g.MarketAskStepWrite},
	} {
		if !f.in.Set && !f.in.Malformed {
			continue
		}
		v, ok := f.in.parse()
		if !ok || v == nil {
			return ErrMarketAskRangeInvalid
		}
		*f.out = v
		*f.write = true
	}
	return nil
}

// validateMarketKeyCap checks a key's cap against the group it is finally
// bound to: an ask tier needs a cap >= its minimum ask; other groups may
// store a cap (ignored).
func validateMarketKeyCap(group *Group, cap *decimal.Decimal) error {
	if !group.IsMarketAsk() {
		return nil
	}
	if cap == nil {
		return ErrMarketCapRequired
	}
	if r := group.AskRange(); r != nil && cap.LessThan(r.Min) {
		return NewMarketCapBelowMinError(r.Min)
	}
	return nil
}

// validateMarketKeyMove checks a key that an admin moves into group: its
// stored cap, and no present smart switching policy on an ask tier.
func validateMarketKeyMove(group *Group, key *APIKey) error {
	if key == nil {
		return nil
	}
	if err := validateMarketKeyCap(group, key.MarketMaxRate); err != nil {
		return err
	}
	if group.IsMarketAsk() && marketSmartSwitchPolicyPresent(key.SmartSwitch) {
		return ErrMarketAskSmartSwitchForbidden
	}
	return nil
}

// MarketRateInputFromJSON converts a raw JSON request field: absent (nil)
// = not sent; null = sent empty; a string = the value; anything else (a
// number, an object) = malformed.
func MarketRateInputFromJSON(raw json.RawMessage) MarketRateInput {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return MarketRateInput{}
	}
	if bytes.Equal(trimmed, []byte("null")) {
		return MarketRateInput{Set: true}
	}
	var text string
	if trimmed[0] != '"' || json.Unmarshal(trimmed, &text) != nil {
		return MarketRateInput{Set: true, Malformed: true}
	}
	return MarketRateInput{Set: true, Value: &text}
}
