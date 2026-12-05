package service

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"math"
	"regexp"
	"sync/atomic"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/shopspring/decimal"
)

// Per-key resale price. A key owner hands/sells a key to a buyer; the buyer
// checks usage with the key (GET /v1/usage). The owner sets a resale rate as a
// multiple of the site standard price, independent of the owner's own cost.
// Buyer amount per request = TotalCost (site standard price) × group model rate
// for the billed model × resale rate frozen at admission. The platform never
// settles between the two parties; the owner's real cost and wallet balance
// never reach the buyer.
//
// The mode is fixed at key creation (ordinary / resale) and cannot be switched
// afterward: a resale key may change its price (forward only), but is never
// turned off (end the handover by disabling the key). Wallet and hosted groups
// are allowed; subscription groups are refused.

var (
	// ErrKeyResaleRateInvalid: the resale_rate was sent but is not a decimal in
	// (0, 10] with at most 4 decimals (NaN/Inf/negative/0/>10/over-precision/
	// empty/whitespace/exponent/bool/array/object). The whole request fails and
	// nothing is cleared.
	ErrKeyResaleRateInvalid = infraerrors.BadRequest("KEY_RESALE_RATE_INVALID",
		"resale_rate must be a decimal string or number in (0, 10] with at most 4 decimals")
	// ErrKeyResaleDisabled: key_resale_enabled is off, so a new resale key is
	// refused (existing resale keys keep serving in resale mode).
	ErrKeyResaleDisabled = infraerrors.Forbidden("KEY_RESALE_DISABLED",
		"resale keys are not enabled")
	// ErrKeyResaleGroupUnsupported: a resale key may bind only wallet or hosted
	// groups, never a subscription group.
	ErrKeyResaleGroupUnsupported = infraerrors.BadRequest("KEY_RESALE_GROUP_UNSUPPORTED",
		"a resale key cannot bind a subscription group")
	// ErrKeyResaleModeImmutable: the resale mode is fixed at creation. An
	// ordinary key cannot be turned into a resale key, and a resale key cannot
	// be turned off (disable the key to end the handover).
	ErrKeyResaleModeImmutable = infraerrors.BadRequest("KEY_RESALE_MODE_IMMUTABLE",
		"the resale mode is set on create and cannot be changed (disable the key to end a handover)")
)

const (
	// resaleRateDecimals caps the stored precision (NUMERIC(10,4)).
	resaleRateDecimals = 4
	// resaleRateMin / resaleRateMax bound the resale rate (DB CHECK as well).
	resaleBuyerCostMax = 1000000.0
)

var (
	resaleRateMin = decimal.RequireFromString("0.0001")
	resaleRateMax = decimal.NewFromInt(10)
)

// resaleRatePattern: digits, optionally a dot and 1-4 digits; at most 2 integer
// digits (10 is the maximum). No sign, exponent, whitespace or "NaN".
var resaleRatePattern = regexp.MustCompile(`^[0-9]{1,2}(\.[0-9]{1,4})?$`)

// ParseResaleRate parses a resale rate: a decimal with at most 4 decimals in
// (0, 10]. Over-precision and out-of-range values are refused, never rounded.
func ParseResaleRate(s string) (decimal.Decimal, bool) {
	if !resaleRatePattern.MatchString(s) {
		return decimal.Zero, false
	}
	v, err := decimal.NewFromString(s)
	if err != nil || !v.IsPositive() {
		return decimal.Zero, false
	}
	if v.LessThan(resaleRateMin) || v.GreaterThan(resaleRateMax) {
		return decimal.Zero, false
	}
	if !v.Equal(v.Truncate(resaleRateDecimals)) {
		return decimal.Zero, false
	}
	return v, true
}

// ParseStoredResaleRate reads a NUMERIC(10,4) column value ("0.3000").
func ParseStoredResaleRate(s *string) *decimal.Decimal {
	if s == nil {
		return nil
	}
	v, err := decimal.NewFromString(*s)
	if err != nil {
		return nil
	}
	return &v
}

// ResaleRateString formats a resale rate for storage / JSON as a fixed
// 4-decimal string ("0.3000"), nil → nil. The fixed width matches the
// NUMERIC(10,4) column and gives the client a stable shape.
func ResaleRateString(v *decimal.Decimal) *string {
	if v == nil {
		return nil
	}
	s := v.StringFixed(resaleRateDecimals)
	return &s
}

// ResaleRateInput is a request field with presence: Set = the field was sent;
// Value nil = explicit JSON null; Malformed = sent but a bool / array / object.
// A string or a JSON number both carry the literal in Value.
type ResaleRateInput struct {
	Set       bool
	Value     *string
	Malformed bool
}

// isNull reports an explicit JSON null (the "turn off" signal).
func (in ResaleRateInput) isNull() bool {
	return in.Set && !in.Malformed && in.Value == nil
}

// parseValue validates a sent value. It is only meaningful when a value (not
// null, not absent) was sent: an empty / whitespace / malformed value is
// invalid, never treated as a clear.
func (in ResaleRateInput) parseValue() (decimal.Decimal, bool) {
	if in.Malformed || in.Value == nil {
		return decimal.Zero, false
	}
	return ParseResaleRate(*in.Value)
}

// ResaleRateInputFromJSON converts a raw JSON request field: absent (nil) = not
// sent; null = sent empty; a string or a JSON number = the value; a bool,
// array or object = malformed. Numbers are accepted (unlike market_max_rate)
// and validated with the same decimal rules as strings.
func ResaleRateInputFromJSON(raw json.RawMessage) ResaleRateInput {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return ResaleRateInput{}
	}
	if bytes.Equal(trimmed, []byte("null")) {
		return ResaleRateInput{Set: true}
	}
	if trimmed[0] == '"' {
		var text string
		if json.Unmarshal(trimmed, &text) != nil {
			return ResaleRateInput{Set: true, Malformed: true}
		}
		return ResaleRateInput{Set: true, Value: &text}
	}
	// A JSON number literal starts with a digit, '-' or '.'. Anything else
	// (true/false/[/{) is malformed; invalid numbers fail validation later.
	if c := trimmed[0]; (c >= '0' && c <= '9') || c == '-' || c == '.' {
		s := string(trimmed)
		return ResaleRateInput{Set: true, Value: &s}
	}
	return ResaleRateInput{Set: true, Malformed: true}
}

// resolveResaleRateForCreate returns the resale_rate to store for a new key
// (nil = ordinary key) or an error. Order: an uninterpretable value fails
// first, then the switch gate, then the group rule.
func resolveResaleRateForCreate(in ResaleRateInput, keyResaleEnabled bool, group *Group) (*decimal.Decimal, error) {
	if !in.Set || in.isNull() {
		return nil, nil
	}
	v, ok := in.parseValue()
	if !ok {
		return nil, ErrKeyResaleRateInvalid
	}
	if !keyResaleEnabled {
		return nil, ErrKeyResaleDisabled
	}
	if group != nil && group.IsSubscriptionType() {
		return nil, ErrKeyResaleGroupUnsupported
	}
	return &v, nil
}

// resolveResaleRateForUpdate decides the new resale_rate and whether the column
// must be written. current = the key's stored resale_rate (nil = ordinary key).
// Omitted keeps the stored value and never writes the column, so a concurrent
// old-client save cannot write back a stale rate.
func resolveResaleRateForUpdate(in ResaleRateInput, current *decimal.Decimal) (newRate *decimal.Decimal, write bool, err error) {
	if !in.Set {
		return current, false, nil
	}
	if in.isNull() {
		if current != nil {
			return nil, false, ErrKeyResaleModeImmutable
		}
		return nil, false, nil
	}
	v, ok := in.parseValue()
	if !ok {
		return nil, false, ErrKeyResaleRateInvalid
	}
	if current == nil {
		return nil, false, ErrKeyResaleModeImmutable
	}
	return &v, true, nil
}

// validateResaleKeyGroup refuses a resale key landing on a subscription group
// (bind on create, group change, smart-switch target).
func validateResaleKeyGroup(group *Group) error {
	if group != nil && group.IsSubscriptionType() {
		return ErrKeyResaleGroupUnsupported
	}
	return nil
}

// IsResale reports a resale key.
func (k *APIKey) IsResale() bool {
	return k != nil && k.ResaleRate != nil
}

// computeResaleBuyerCost returns the buyer-facing amount
// round(TotalCost × group model rate × resale_rate, 8) and whether it is
// storable. ok == false (PriceMissing / non-finite / out of decimal(20,8) /
// > 1,000,000) means buyer_cost is written NULL and the key counters are not
// incremented for that request. The buyer model rate is the finally served
// group's ModelRateFor(billedModel) — never applyUserBillingFactors' return
// (which is 1 for hosted).
func computeResaleBuyerCost(resaleRate decimal.Decimal, group *Group, cost *CostBreakdown, billingModel string, priceMissing bool) (float64, bool) {
	if priceMissing || cost == nil {
		return 0, false
	}
	total := cost.TotalCost
	if math.IsNaN(total) || math.IsInf(total, 0) || total < 0 {
		return 0, false
	}
	modelRate := group.ModelRateFor(billingModel)
	if math.IsNaN(modelRate) || math.IsInf(modelRate, 0) || modelRate < 0 {
		return 0, false
	}
	buyer := decimal.NewFromFloat(total).
		Mul(decimal.NewFromFloat(modelRate)).
		Mul(resaleRate).
		Round(8)
	f, _ := buyer.Float64()
	if math.IsNaN(f) || math.IsInf(f, 0) || f < 0 || f > resaleBuyerCostMax {
		return 0, false
	}
	return f, true
}

// resaleBuyerCostWarnAt is the unix second of the last "resale buyer cost
// unavailable" warning (0 = never). The warning is emitted at most once per
// hour per process.
var resaleBuyerCostWarnAt atomic.Int64

func warnResaleBuyerCostUnavailable() {
	now := time.Now().Unix()
	last := resaleBuyerCostWarnAt.Load()
	if now-last < 3600 {
		return
	}
	if resaleBuyerCostWarnAt.CompareAndSwap(last, now) {
		slog.Warn("resale buyer cost unavailable")
	}
}
