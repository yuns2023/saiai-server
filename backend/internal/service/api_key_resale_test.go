//go:build unit

package service

import (
	"encoding/json"
	"testing"

	"github.com/shopspring/decimal"
)

func mustDecimal(t *testing.T, s string) decimal.Decimal {
	t.Helper()
	v, err := decimal.NewFromString(s)
	if err != nil {
		t.Fatalf("decimal %q: %v", s, err)
	}
	return v
}

func TestParseResaleRate(t *testing.T) {
	valid := map[string]string{
		"0.3":    "0.3",
		"0.3000": "0.3000",
		"1":      "1",
		"10":     "10",
		"0.0001": "0.0001",
		"2.5":    "2.5",
	}
	for in, want := range valid {
		got, ok := ParseResaleRate(in)
		if !ok {
			t.Errorf("ParseResaleRate(%q) = not ok, want ok", in)
			continue
		}
		if !got.Equal(mustDecimal(t, want)) {
			t.Errorf("ParseResaleRate(%q) = %s, want %s", in, got, want)
		}
	}
	invalid := []string{
		"", " ", " 0.3", "0.3 ", "0", "0.0", "0.00005", // empty/whitespace/zero/too small
		"-1", "-0.3", "10.0001", "11", "100", // negative / over range
		"0.30000", "0.12345", // over precision (>4 decimals)
		"1e2", "1E2", "3e-1", // exponent
		"NaN", "Inf", "+1", "abc", "0x1", // non-numeric / sign / junk
	}
	for _, in := range invalid {
		if _, ok := ParseResaleRate(in); ok {
			t.Errorf("ParseResaleRate(%q) = ok, want not ok", in)
		}
	}
}

func TestResaleRateInputFromJSON(t *testing.T) {
	cases := []struct {
		raw       string
		set       bool
		null      bool
		malformed bool
		value     string
	}{
		{raw: ``, set: false},
		{raw: `null`, set: true, null: true},
		{raw: `"0.3"`, set: true, value: "0.3"},
		{raw: `0.3`, set: true, value: "0.3"},
		{raw: `2.5`, set: true, value: "2.5"},
		{raw: `""`, set: true, value: ""},     // empty string -> invalid later, not null
		{raw: `"  "`, set: true, value: "  "}, // whitespace -> invalid later
		{raw: `true`, set: true, malformed: true},
		{raw: `false`, set: true, malformed: true},
		{raw: `[]`, set: true, malformed: true},
		{raw: `{}`, set: true, malformed: true},
		{raw: `-1`, set: true, value: "-1"}, // passed through, rejected by ParseResaleRate
	}
	for _, c := range cases {
		in := ResaleRateInputFromJSON(json.RawMessage(c.raw))
		if in.Set != c.set {
			t.Errorf("%q: Set=%v want %v", c.raw, in.Set, c.set)
		}
		if in.isNull() != c.null {
			t.Errorf("%q: isNull=%v want %v", c.raw, in.isNull(), c.null)
		}
		if in.Malformed != c.malformed {
			t.Errorf("%q: Malformed=%v want %v", c.raw, in.Malformed, c.malformed)
		}
		if !c.null && !c.malformed && c.set {
			if in.Value == nil || *in.Value != c.value {
				t.Errorf("%q: Value=%v want %q", c.raw, in.Value, c.value)
			}
		}
	}
}

func TestResolveResaleRateForCreate(t *testing.T) {
	sub := &Group{SubscriptionType: SubscriptionTypeSubscription}
	wallet := &Group{SubscriptionType: SubscriptionTypeStandard}
	j := func(s string) ResaleRateInput { return ResaleRateInputFromJSON(json.RawMessage(s)) }

	// absent / null -> ordinary key, no error
	for _, raw := range []string{``, `null`} {
		rate, err := resolveResaleRateForCreate(j(raw), true, wallet)
		if err != nil || rate != nil {
			t.Errorf("create %q: rate=%v err=%v, want nil,nil", raw, rate, err)
		}
	}
	// value, switch on, wallet -> set
	rate, err := resolveResaleRateForCreate(j(`"0.3"`), true, wallet)
	if err != nil || rate == nil || !rate.Equal(mustDecimal(t, "0.3")) {
		t.Errorf("create 0.3: rate=%v err=%v", rate, err)
	}
	// value, switch off -> KEY_RESALE_DISABLED
	if _, err := resolveResaleRateForCreate(j(`"0.3"`), false, wallet); err != ErrKeyResaleDisabled {
		t.Errorf("create switch off: err=%v want ErrKeyResaleDisabled", err)
	}
	// value, switch on, subscription group -> KEY_RESALE_GROUP_UNSUPPORTED
	if _, err := resolveResaleRateForCreate(j(`"0.3"`), true, sub); err != ErrKeyResaleGroupUnsupported {
		t.Errorf("create subscription: err=%v want ErrKeyResaleGroupUnsupported", err)
	}
	// invalid value fails first (even with switch off)
	for _, raw := range []string{`"0"`, `"11"`, `""`, `true`, `[]`} {
		if _, err := resolveResaleRateForCreate(j(raw), false, wallet); err != ErrKeyResaleRateInvalid {
			t.Errorf("create %q: err=%v want ErrKeyResaleRateInvalid", raw, err)
		}
	}
}

func TestResolveResaleRateForUpdate(t *testing.T) {
	cur := mustDecimal(t, "0.3")
	j := func(s string) ResaleRateInput { return ResaleRateInputFromJSON(json.RawMessage(s)) }

	// ordinary key (current nil)
	if rate, write, err := resolveResaleRateForUpdate(j(``), nil); err != nil || write || rate != nil {
		t.Errorf("ordinary omit: %v %v %v", rate, write, err)
	}
	if rate, write, err := resolveResaleRateForUpdate(j(`null`), nil); err != nil || write || rate != nil {
		t.Errorf("ordinary null: %v %v %v", rate, write, err) // no-op, allowed
	}
	if _, _, err := resolveResaleRateForUpdate(j(`"0.5"`), nil); err != ErrKeyResaleModeImmutable {
		t.Errorf("ordinary set value: want immutable, got %v", err)
	}

	// resale key (current non-nil)
	if rate, write, err := resolveResaleRateForUpdate(j(``), &cur); err != nil || write || rate == nil {
		t.Errorf("resale omit: %v %v %v", rate, write, err) // keep, don't write
	}
	if _, _, err := resolveResaleRateForUpdate(j(`null`), &cur); err != ErrKeyResaleModeImmutable {
		t.Errorf("resale null: want immutable, got %v", err)
	}
	rate, write, err := resolveResaleRateForUpdate(j(`"0.5"`), &cur)
	if err != nil || !write || rate == nil || !rate.Equal(mustDecimal(t, "0.5")) {
		t.Errorf("resale change price: %v %v %v", rate, write, err)
	}
	// invalid new value
	if _, _, err := resolveResaleRateForUpdate(j(`"99"`), &cur); err != ErrKeyResaleRateInvalid {
		t.Errorf("resale invalid: want invalid, got %v", err)
	}
}

func TestComputeResaleBuyerCost(t *testing.T) {
	// Acceptance: standard price 1, model 2.5x, resale 0.3 -> 0.75000000 for
	// both wallet and hosted (buyer cost uses TotalCost, not ActualCost).
	group := &Group{ModelRateMultipliers: map[string]float64{"fable": 2.5}}
	resale := mustDecimal(t, "0.3")

	// Wallet: ActualCost already discounted; TotalCost is the standard price.
	wallet := &CostBreakdown{TotalCost: 1, ActualCost: 0.42}
	if got, ok := computeResaleBuyerCost(resale, group, wallet, "fable", false); !ok || got != 0.75 {
		t.Errorf("wallet buyer cost = %v ok=%v, want 0.75", got, ok)
	}
	// Hosted: ActualCost is the hosting fee / 0; TotalCost unchanged.
	hosted := &CostBreakdown{TotalCost: 1, ActualCost: 0}
	if got, ok := computeResaleBuyerCost(resale, group, hosted, "fable", false); !ok || got != 0.75 {
		t.Errorf("hosted buyer cost = %v ok=%v, want 0.75", got, ok)
	}
	// ask 0.03 vs 0.30 (owner's cost) does not change buyer cost: buyer cost is
	// computed from TotalCost, never the owner ask.
	for _, actual := range []float64{0.03, 0.30} {
		c := &CostBreakdown{TotalCost: 1, ActualCost: actual}
		if got, ok := computeResaleBuyerCost(resale, group, c, "fable", false); !ok || got != 0.75 {
			t.Errorf("ask %v: buyer cost = %v ok=%v, want 0.75", actual, got, ok)
		}
	}

	// NULL branches: price missing, non-finite total, out of range.
	if _, ok := computeResaleBuyerCost(resale, group, &CostBreakdown{TotalCost: 1}, "fable", true); ok {
		t.Error("price missing: want not ok")
	}
	if _, ok := computeResaleBuyerCost(resale, nil, nil, "fable", false); ok {
		t.Error("nil cost: want not ok")
	}
	huge := &CostBreakdown{TotalCost: 1e9}
	if _, ok := computeResaleBuyerCost(resale, group, huge, "fable", false); ok {
		t.Error("over 1,000,000: want not ok")
	}
	// Zero total is a valid buyer cost of 0 (counts request, amount 0).
	if got, ok := computeResaleBuyerCost(resale, group, &CostBreakdown{TotalCost: 0}, "fable", false); !ok || got != 0 {
		t.Errorf("zero total: got %v ok=%v, want 0,true", got, ok)
	}
}

func TestApiKeyUsageCostResale(t *testing.T) {
	buyer := 0.75
	// Resale key with a buyer cost meters by buyer cost.
	p := &postUsageBillingParams{Cost: &CostBreakdown{ActualCost: 0.42}, ResaleKey: true, ResaleBuyerCost: &buyer}
	if got := apiKeyUsageCost(p); got != 0.75 {
		t.Errorf("resale key cost = %v, want 0.75", got)
	}
	// Resale key without a buyer cost does not increment (0).
	p = &postUsageBillingParams{Cost: &CostBreakdown{ActualCost: 0.42}, ResaleKey: true}
	if got := apiKeyUsageCost(p); got != 0 {
		t.Errorf("resale key no buyer cost = %v, want 0", got)
	}
	// Ordinary key unchanged (ActualCost).
	p = &postUsageBillingParams{Cost: &CostBreakdown{ActualCost: 0.42}}
	if got := apiKeyUsageCost(p); got != 0.42 {
		t.Errorf("ordinary key cost = %v, want 0.42", got)
	}
}

func TestResaleSnapshotRoundTrip(t *testing.T) {
	s := &APIKeyService{}
	rate := mustDecimal(t, "0.3")
	key := &APIKey{
		ID: 7, UserID: 3, Key: "sk-x", Status: StatusActive,
		ResaleRate: &rate,
		User:       &User{ID: 3, Status: "active"},
	}
	snap := s.snapshotFromAPIKey(key)
	if snap == nil || snap.ResaleRate == nil || !snap.ResaleRate.Equal(rate) {
		t.Fatalf("snapshot resale rate = %v, want 0.3", snap.ResaleRate)
	}
	if snap.SchemaVersion != apiKeyAuthSnapshotSchemaVersion {
		t.Fatalf("schema version = %d, want %d", snap.SchemaVersion, apiKeyAuthSnapshotSchemaVersion)
	}
	back := s.snapshotToAPIKey(key.Key, snap)
	if back.ResaleRate == nil || !back.ResaleRate.Equal(rate) {
		t.Fatalf("roundtrip resale rate = %v, want 0.3", back.ResaleRate)
	}
	// An older snapshot version is rejected (would decode a resale key as
	// ordinary and show the owner's balance).
	old := *snap
	old.SchemaVersion = apiKeyAuthSnapshotSchemaVersion - 1
	if _, used, _ := s.applyAuthCacheEntry(key.Key, &APIKeyAuthCacheEntry{Snapshot: &old}); used {
		t.Error("stale snapshot version accepted, want rejected")
	}
}
