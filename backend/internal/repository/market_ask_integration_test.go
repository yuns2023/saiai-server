//go:build integration

package repository

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

// Free pricing (B), BE2: the locked quote in the database.

// askSale is an ask tier with one listed account (ask 0.35) and a buyer
// key bound to it with cap 0.4.
type askSale struct {
	f                 *marketFixture
	owner, buyer, acc int64
	tier, fixed       int64
	key               *service.APIKey
}

func newAskSale(t *testing.T) *askSale {
	t.Helper()
	f := newMarketFixture(t)
	freePricingSettings(t, true, 0)
	s := &askSale{f: f, owner: f.user(t), buyer: f.user(t)}
	s.acc = f.account(t, s.owner)
	s.tier = f.askTier(t, "0.3", "0.6", "0.05", false)
	s.fixed = f.group(t, true)
	f.configure(t, s.acc, s.tier)
	require.NoError(t, f.listAsk(s.acc, s.owner, s.tier, "0.35"))
	s.key = marketAuthKey(t, newAPIKeyRepositoryWithSQL(integrationEntClient, integrationDB), s.buyer, s.tier)
	s.exec(t, "UPDATE api_keys SET market_max_rate = '0.4' WHERE id = $1", s.key.ID)
	return s
}

func (s *askSale) exec(t *testing.T, q string, args ...any) {
	t.Helper()
	_, err := integrationDB.ExecContext(context.Background(), q, args...)
	require.NoError(t, err)
}

func (s *askSale) selection(t *testing.T, ask string) *service.MarketSelection {
	t.Helper()
	sel := buyerSelection(t, s.f, s.acc, s.tier, s.owner)
	sel.PricingMode, sel.Ask = service.MarketPricingAsk, askDec(ask)
	return sel
}

func (s *askSale) request() *service.MarketAdmissionRequest {
	req := buyerRequest(s.acc, s.tier, s.buyer)
	req.APIKeyID = s.key.ID
	return req
}

// admit runs the repository admission with the service's real final
// admission judgement (the billing model is priced, model rate 1).
func (s *askSale) admit(t *testing.T, sel *service.MarketSelection, req *service.MarketAdmissionRequest) *service.MarketAdmissionVerdict {
	t.Helper()
	verdict, err := s.f.market.AdmitMarketCandidate(context.Background(), req, func(facts *service.MarketAuthoritativeFacts) string {
		return service.MarketFinalAdmissionReason(context.Background(), sel, req, facts, "claude-sonnet-4")
	})
	require.NoError(t, err)
	return verdict
}

func TestMarketAskAdmissionLocksTheQuote(t *testing.T) {
	ctx := context.Background()
	s := newAskSale(t)

	req := s.request()
	v := s.admit(t, s.selection(t, "0.35"), req)
	require.True(t, v.Admitted, v.Reason)
	quote, err := service.DecodeMarketQuote(v.Admission)
	require.NoError(t, err)
	require.True(t, quote.IsAsk())
	require.Equal(t, "0.35", quote.Ask.String(), "the listing's ask from the snapshot")
	require.Equal(t, "0.4", quote.Cap.String(), "the key's cap from the snapshot")
	require.Equal(t, s.tier, v.Admission.GroupID, "group_id = the pricing tier")

	// The unknown-commit lookup by attempt id, the read by id and the
	// settlement transaction's own SELECT all decode the committed quote.
	byAttempt, err := s.f.market.GetMarketAdmissionByAttempt(ctx, req.AttemptID)
	require.NoError(t, err)
	byID, err := s.f.market.GetMarketAdmission(ctx, v.Admission.ID)
	require.NoError(t, err)
	tx, err := integrationDB.BeginTx(ctx, nil)
	require.NoError(t, err)
	inTx, err := loadMarketAdmissionTx(ctx, tx, v.Admission.ID)
	require.NoError(t, err)
	require.NoError(t, tx.Rollback())
	for _, row := range []*service.MarketAdmission{byAttempt, byID, inTx} {
		q, err := service.DecodeMarketQuote(row)
		require.NoError(t, err)
		require.True(t, q.Equal(quote))
	}

	// The registry poll carries the tier and ask; the free pricing switch.
	state, err := s.f.market.LoadMarketDispatchState(ctx)
	require.NoError(t, err)
	require.True(t, state.FreePricingEnabled)
	found := false
	for _, q := range state.ListedQuotes {
		if q.AccountID == s.acc {
			found = true
			require.Equal(t, s.tier, q.GroupID)
			require.Equal(t, "0.35", q.AskRate.String())
		}
	}
	require.True(t, found)
	// The scheduler's copy of the listed account carries the ask.
	acc, err := s.f.accounts.GetByID(ctx, s.acc)
	require.NoError(t, err)
	require.NotNil(t, acc.MarketListing)
	require.Equal(t, "0.35", acc.MarketListing.AskRate.String())
	// The dequeue check's key read.
	k, err := s.f.market.GetMarketAskKey(ctx, s.key.ID)
	require.NoError(t, err)
	require.True(t, k.Found && k.Active)
	require.Equal(t, "0.4", k.Cap.String())
	missing, err := s.f.market.GetMarketAskKey(ctx, 1<<50)
	require.NoError(t, err)
	require.False(t, missing.Found)
}

func TestMarketAskAdmissionRefusals(t *testing.T) {
	s := newAskSale(t)
	before := admissionCount(t, s.acc)
	refuse := func(name, want string, sel *service.MarketSelection) *service.MarketAdmissionVerdict {
		t.Helper()
		v := s.admit(t, sel, s.request())
		require.False(t, v.Admitted, name)
		require.Equal(t, want, v.Reason, name)
		require.Equal(t, before, admissionCount(t, s.acc), "%s: nothing inserted", name)
		return v
	}

	// A lowered cap, listing version unchanged: reselect, and the snapshot
	// carries the latest cap for it.
	s.exec(t, "UPDATE api_keys SET market_max_rate = '0.3' WHERE id = $1", s.key.ID)
	v := refuse("cap lowered", "market_quote_invalid", s.selection(t, "0.35"))
	require.Equal(t, "0.3", v.Facts.Key.Cap.String())
	require.Equal(t, "0.35", v.Facts.Listing.AskRate.String())
	s.exec(t, "UPDATE api_keys SET market_max_rate = '0.4' WHERE id = $1", s.key.ID)

	// Terminal refusals (no other seller can help).
	for _, c := range []struct {
		name, want, set, reset string
	}{
		{"cap cleared", "cap_missing", "UPDATE api_keys SET market_max_rate = NULL WHERE id = $1", "UPDATE api_keys SET market_max_rate = '0.4' WHERE id = $1"},
		{"key disabled", "key_inactive", "UPDATE api_keys SET status = 'disabled' WHERE id = $1", "UPDATE api_keys SET status = 'active' WHERE id = $1"},
		{"key expired", "key_inactive", "UPDATE api_keys SET expires_at = NOW() - interval '1 minute' WHERE id = $1", "UPDATE api_keys SET expires_at = NULL WHERE id = $1"},
		{"key deleted", "key_inactive", "UPDATE api_keys SET deleted_at = NOW() WHERE id = $1", "UPDATE api_keys SET deleted_at = NULL WHERE id = $1"},
		{"key moved", "key_moved", "UPDATE api_keys SET group_id = " + strconv.FormatInt(s.fixed, 10) + " WHERE id = $1",
			"UPDATE api_keys SET group_id = " + strconv.FormatInt(s.tier, 10) + " WHERE id = $1"},
	} {
		s.exec(t, c.set, s.key.ID)
		v := refuse(c.name, c.want, s.selection(t, "0.35"))
		require.True(t, service.MarketAskTerminalReason(v.Reason), c.name)
		s.exec(t, c.reset, s.key.ID)
	}
	setMarketSetting(t, service.SettingKeyMarketFreePricingEnabled, "false")
	refuse("free pricing off", "free_pricing_disabled", s.selection(t, "0.35"))
	setMarketSetting(t, service.SettingKeyMarketFreePricingEnabled, "true")

	// The owner changed the ask while the request waited: the version moved
	// on (reselect); the fresh quote is admitted at the new ask.
	stale := s.selection(t, "0.35")
	require.NoError(t, s.f.listAsk(s.acc, s.owner, s.tier, "0.4"))
	refuse("ask changed", "listing_changed", stale)
	sameVersion := s.selection(t, "0.35")
	refuse("selected at another ask", "market_quote_invalid", sameVersion)
	v = s.admit(t, s.selection(t, "0.4"), s.request())
	require.True(t, v.Admitted, v.Reason)
	require.Equal(t, "0.4", v.Admission.AskRate.String())
	require.Equal(t, "0.4", v.Admission.CapRate.String(), "ask == cap")
}

// A listing row changed after the snapshot (40001): the rerun is judged on
// its new snapshot, and the committed row (a cap raised meanwhile) is the
// quote.
func TestMarketAskAdmissionRerunUsesCommittedQuote(t *testing.T) {
	ctx := context.Background()
	s := newAskSale(t)
	// Another transaction holds an uncommitted write of the listing row and
	// raises the cap; the admission's share lock waits for it and, once it
	// commits after the admission's snapshot, fails with 40001.
	other, err := integrationDB.BeginTx(ctx, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = other.Rollback() })
	_, err = other.ExecContext(ctx, "UPDATE account_market_listings SET updated_at = NOW() WHERE account_id = $1", s.acc)
	require.NoError(t, err)
	_, err = other.ExecContext(ctx, "UPDATE api_keys SET market_max_rate = '0.45' WHERE id = $1", s.key.ID)
	require.NoError(t, err)

	sel, req := s.selection(t, "0.35"), s.request()
	type outcome struct {
		v   *service.MarketAdmissionVerdict
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		v, err := s.f.market.AdmitMarketCandidate(ctx, req, func(facts *service.MarketAuthoritativeFacts) string {
			return service.MarketFinalAdmissionReason(ctx, sel, req, facts, "claude-sonnet-4")
		})
		done <- outcome{v, err}
	}()
	require.Eventually(t, func() bool {
		var waiting int
		err := integrationDB.QueryRowContext(ctx, `SELECT count(*) FROM pg_stat_activity
			WHERE wait_event_type = 'Lock' AND query LIKE '%account_market_listings%FOR SHARE%'`).Scan(&waiting)
		return err == nil && waiting > 0
	}, 10*time.Second, 20*time.Millisecond, "the admission waits for the listing row")
	require.NoError(t, other.Commit())
	var got outcome
	select {
	case got = <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("admission did not finish")
	}
	require.NoError(t, got.err)
	require.True(t, got.v.Admitted, got.v.Reason)
	require.Equal(t, "0.45", got.v.Admission.CapRate.String(), "the rerun's snapshot")
	row, err := s.f.market.GetMarketAdmissionByAttempt(ctx, req.AttemptID)
	require.NoError(t, err)
	require.Equal(t, "0.45", row.CapRate.String())
	require.Equal(t, 1, admissionCount(t, s.acc))
}

// The reconciliation sample end to end (RecordUsage → billing transaction →
// shared_sale event): standard cost 10 incl. cache tokens and the
// long-context unit price, ask = cap = 0.30, model rate 2, discount 0.80
// → charged 4.80 = balance delta; cut 0.20 → owner 3.84, platform 0.96;
// rate_multiplier 0.3; a replay never charges twice; self purchase earns 0.
func TestMarketAskSettlementReconciliationSample(t *testing.T) {
	ctx := context.Background()
	setMarketCut(t, "0.2", 7)
	market := newMarketFixture(t)
	tier := market.askTier(t, "0.3", "0.6", "0.05", false)
	f := newMktFixture(t)
	owner := f.user(0)
	buyer := f.user(100)
	key := f.key(buyer)
	account, ownerEvent := f.account(owner)

	const model = "claude-ask-sample"
	cfg := &config.Config{}
	cfg.Default.RateMultiplier = 1
	cfg.Pricing.DataDir, cfg.Pricing.UpdateIntervalHours = t.TempDir(), 24
	require.NoError(t, os.WriteFile(filepath.Join(cfg.Pricing.DataDir, "model_pricing.json"), []byte(`{"`+model+`":{
		"input_cost_per_token":0.000001,"output_cost_per_token":0.000002,"cache_read_input_token_cost":0.0000001,
		"cache_creation_input_token_cost":0.00000125,"long_context_input_token_threshold":100,"long_context_input_cost_multiplier":2,
		"long_context_output_cost_multiplier":1.5,"long_context_cache_read_cost_multiplier":2,"long_context_cache_creation_cost_multiplier":2,
		"litellm_provider":"anthropic","mode":"chat"}}`), 0o600))
	pricing := service.NewPricingService(cfg, nil)
	require.NoError(t, pricing.Initialize())
	t.Cleanup(pricing.Stop)
	cache := service.NewBillingCacheService(nil, nil, nil, nil, cfg)
	t.Cleanup(cache.Stop)
	usage := newUsageLogRepositoryWithSQL(integrationEntClient, integrationDB)
	usage.db = nil // synchronous log insert
	// The stored tier carries the sample's model rate (a worker copy without
	// its group reloads it from here).
	_, err := integrationDB.ExecContext(ctx, `UPDATE groups SET model_rate_multipliers = '{"`+model+`": 2}'::jsonb WHERE id = $1`, tier)
	require.NoError(t, err)
	svc := service.NewGatewayService(nil, newGroupRepositoryWithSQL(integrationEntClient, integrationDB), usage, NewUsageBillingRepository(integrationEntClient, integrationDB), nil, nil, nil, nil, cfg,
		nil, nil, service.NewBillingService(cfg, pricing), nil, cache, nil, nil, &service.DeferredService{}, nil, nil, nil, nil, nil)
	svc.SetMarketRuntime(service.NewMarketRuntime(NewMarketDispatchStore(integrationDB)))

	admitAsk := func(buyerID, keyID int64) *service.MarketAdmission {
		a := &service.MarketAdmission{AttemptID: "att-" + uuid.NewString(), RequestRef: uuid.NewString(), AccountID: account, GroupID: tier,
			OwnerUserID: owner, OwnerEventID: ownerEvent, ListingVersion: 1, BuyerUserID: buyerID, APIKeyID: keyID,
			PricingMode: service.MarketPricingAsk, AskRate: askDec("0.30"), CapRate: askDec("0.30")}
		out, err := insertMarketAdmissionTx(ctx, integrationDB, a)
		require.NoError(t, err)
		return out
	}
	discount := 0.8
	group := &service.Group{ID: tier, Platform: service.PlatformAnthropic, RateMultiplier: 1.7, Status: service.StatusActive,
		SubscriptionType: service.SubscriptionTypeStandard, MarketTier: true, MarketPricing: service.MarketPricingAsk,
		ModelRateMultipliers: map[string]float64{model: 2}}
	// recordQuote bills one usage of admission a with the worker copy quote
	// (nil = none) in group g.
	recordQuote := func(a *service.MarketAdmission, buyerID, keyID int64, quote *service.MarketQuote, g *service.Group) error {
		gid := a.GroupID
		if g != nil {
			gid = g.ID
		}
		in := &service.RecordUsageInput{
			Result: &service.ForwardResult{RequestID: "upstream-" + uuid.NewString(), Model: model, Duration: time.Second,
				Usage: service.ClaudeUsage{InputTokens: 1_000_000, OutputTokens: 2_000_000, CacheReadInputTokens: 10_000_000}},
			APIKey:     &service.APIKey{ID: keyID, UserID: buyerID, GroupID: &gid, Group: g},
			User:       &service.User{ID: buyerID, PaygDiscountMultiplier: &discount, PaygDiscountOverrideEnabled: true},
			Account:    &service.Account{ID: account, Platform: service.PlatformAnthropic, Type: service.AccountTypeSetupToken},
			MarketPath: true,
			Market: &service.MarketSettlementProof{AdmissionID: a.ID, AttemptID: a.AttemptID, RequestRef: a.RequestRef, AccountID: a.AccountID,
				GroupID: a.GroupID, BuyerUserID: a.BuyerUserID, APIKeyID: a.APIKeyID},
			MarketQuote:      quote,
			BillingRequestID: service.ResolveUsageBillingRequestID(context.WithValue(ctx, ctxkey.ClientRequestID, a.RequestRef), ""),
		}
		return svc.RecordUsage(ctx, in)
	}
	record := func(a *service.MarketAdmission, buyerID, keyID int64, frozen bool) error {
		gid := tier
		in := &service.RecordUsageInput{
			Result: &service.ForwardResult{RequestID: "upstream-" + uuid.NewString(), Model: model, Duration: time.Second,
				Usage: service.ClaudeUsage{InputTokens: 1_000_000, OutputTokens: 2_000_000, CacheReadInputTokens: 10_000_000}},
			APIKey:     &service.APIKey{ID: keyID, UserID: buyerID, GroupID: &gid, Group: group},
			User:       &service.User{ID: buyerID, PaygDiscountMultiplier: &discount, PaygDiscountOverrideEnabled: true},
			Account:    &service.Account{ID: account, Platform: service.PlatformAnthropic, Type: service.AccountTypeSetupToken},
			MarketPath: true,
			Market: &service.MarketSettlementProof{AdmissionID: a.ID, AttemptID: a.AttemptID, RequestRef: a.RequestRef, AccountID: a.AccountID,
				GroupID: a.GroupID, BuyerUserID: a.BuyerUserID, APIKeyID: a.APIKeyID},
			MarketPrice:      &service.MarketPriceSnapshot{Model: model, PricingMode: service.MarketPricingAsk, AskRate: askDec("0.30"), CapRate: askDec("0.30")},
			BillingRequestID: service.ResolveUsageBillingRequestID(context.WithValue(ctx, ctxkey.ClientRequestID, a.RequestRef), ""),
		}
		if frozen {
			q, err := service.DecodeMarketQuote(a)
			require.NoError(t, err)
			in.MarketQuote = q
		}
		return svc.RecordUsage(ctx, in)
	}

	before := loadMktState(t, buyer, key, owner)
	a := admitAsk(buyer, key)
	require.NoError(t, record(a, buyer, key, true))
	after := loadMktState(t, buyer, key, owner)
	delta := dec(t, before.Balance).Sub(dec(t, after.Balance))
	got, err := newEarningRepo().SaleAudit(ctx, a.ID)
	require.NoError(t, err)
	require.NotNil(t, got.Settlement)
	charged := dec(t, got.Settlement.ChargedAmount)
	require.True(t, charged.Equal(dec(t, "4.8")), "charged %s", charged)
	require.True(t, delta.Equal(charged), "charged = balance delta (%s)", delta)
	require.Equal(t, "3.84", got.Settlement.OwnerEarning)
	require.Equal(t, "0.96", got.Settlement.PlatformAmount)
	require.True(t, got.Settlement.SplitConserved)
	require.Equal(t, "0.3", got.Settlement.FinalPrice.RateMultiplier, "rate_multiplier = the locked ask")
	require.Equal(t, "2", *got.Settlement.FinalPrice.ModelRateMultiplier)
	require.Equal(t, "0.8", *got.Settlement.FinalPrice.UserPaygDiscountMultiplier)
	require.Equal(t, "10", got.Settlement.FinalPrice.TotalCost, "account cost basis unchanged")
	require.Equal(t, service.MarketPricingAsk, got.Admission.PricingMode)
	require.Equal(t, "0.3", *got.Admission.AskRate)
	require.Equal(t, "0.3", *got.Admission.CapRate)
	require.Equal(t, service.MarketPricingAsk, got.AdmissionPrice.PricingMode, "admission_price carries the quote")
	require.Equal(t, "0.3", *got.AdmissionPrice.AskRate)
	var mode sql.NullString
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT market_pricing_mode FROM usage_logs WHERE request_id = $1 AND api_key_id = $2",
		service.MarketBillingRequestID(a.RequestRef), key).Scan(&mode))
	require.Equal(t, "ask", mode.String)
	// The owner ledger shows the sale's ask (never the cap or the buyer).
	entries, err := newEarningRepo().ListEntries(ctx, owner, 0, 10)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	require.Equal(t, "0.3", entries[0].AskRate.String())

	// Replay of the same usage (worker retry): no second charge.
	require.NoError(t, record(a, buyer, key, true))
	require.Equal(t, after.Balance, loadMktState(t, buyer, key, owner).Balance)

	// A worker copy without the quote recovers it from the admission row.
	b := admitAsk(buyer, key)
	require.NoError(t, record(b, buyer, key, false))
	got, err = newEarningRepo().SaleAudit(ctx, b.ID)
	require.NoError(t, err)
	require.True(t, dec(t, got.Settlement.ChargedAmount).Equal(dec(t, "4.8")))

	// A worker copy without its group: the proof's group is reloaded before
	// any amount — the same 4.80 and the same amount fingerprint as the
	// complete copy of sale a.
	ng := admitAsk(buyer, key)
	beforeNoGroup := loadMktState(t, buyer, key, owner)
	require.NoError(t, recordQuote(ng, buyer, key, nil, nil))
	require.True(t, dec(t, beforeNoGroup.Balance).Sub(dec(t, loadMktState(t, buyer, key, owner).Balance)).Equal(dec(t, "4.8")))
	fingerprint := func(adm *service.MarketAdmission) string {
		var fp string
		require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT request_fingerprint FROM usage_billing_dedup WHERE request_id = $1 AND api_key_id = $2",
			service.MarketBillingRequestID(adm.RequestRef), adm.APIKeyID).Scan(&fp))
		return fp
	}
	require.Equal(t, fingerprint(a), fingerprint(ng), "the amount fingerprint does not depend on the copy")

	// An unknown worker copy (an empty quote object) on an ask row is
	// recovered from the row: charged 4.80 at the locked ask.
	e := admitAsk(buyer, key)
	beforeEmpty := loadMktState(t, buyer, key, owner)
	require.NoError(t, recordQuote(e, buyer, key, &service.MarketQuote{}, group))
	got, err = newEarningRepo().SaleAudit(ctx, e.ID)
	require.NoError(t, err)
	require.True(t, dec(t, got.Settlement.ChargedAmount).Equal(dec(t, "4.8")))
	require.True(t, dec(t, beforeEmpty.Balance).Sub(dec(t, loadMktState(t, buyer, key, owner).Balance)).Equal(dec(t, "4.8")))

	// The same empty object on a fixed admission row (a fixed tier): billed
	// once at the ordinary price, a replay charges nothing more.
	fixedGroup := &service.Group{ID: 900000 + account, Platform: service.PlatformAnthropic, RateMultiplier: 1.5, Status: service.StatusActive,
		SubscriptionType: service.SubscriptionTypeStandard, MarketTier: true, MarketPricing: service.MarketPricingFixed}
	fixedRow, err := insertMarketAdmissionTx(ctx, integrationDB, &service.MarketAdmission{AttemptID: "att-" + uuid.NewString(), RequestRef: uuid.NewString(),
		AccountID: account, GroupID: fixedGroup.ID, OwnerUserID: owner, OwnerEventID: ownerEvent, ListingVersion: 1, BuyerUserID: buyer, APIKeyID: key})
	require.NoError(t, err)
	beforeFixed := loadMktState(t, buyer, key, owner)
	require.NoError(t, recordQuote(fixedRow, buyer, key, &service.MarketQuote{}, fixedGroup))
	afterFixed := loadMktState(t, buyer, key, owner)
	require.NoError(t, recordQuote(fixedRow, buyer, key, &service.MarketQuote{}, fixedGroup))
	require.Equal(t, afterFixed.Balance, loadMktState(t, buyer, key, owner).Balance, "replay: no second charge")
	got, err = newEarningRepo().SaleAudit(ctx, fixedRow.ID)
	require.NoError(t, err)
	fixedCharged := dec(t, got.Settlement.ChargedAmount)
	require.True(t, dec(t, beforeFixed.Balance).Sub(dec(t, afterFixed.Balance)).Equal(fixedCharged))
	require.True(t, fixedCharged.Equal(dec(t, "12")), "10 × 1.5 × 0.8 (no model rate on this group): %s", fixedCharged)

	// Self purchase: charged normally, the owner earns nothing.
	ownerKey := f.key(owner)
	_, err = integrationDB.ExecContext(ctx, "UPDATE users SET balance = 100 WHERE id = $1", owner)
	require.NoError(t, err)
	self := admitAsk(owner, ownerKey)
	require.NoError(t, record(self, owner, ownerKey, true))
	got, err = newEarningRepo().SaleAudit(ctx, self.ID)
	require.NoError(t, err)
	require.Equal(t, "0", got.Settlement.OwnerEarning)
	require.Equal(t, service.SettlementEarningZeroReasonSelfPurchase, *got.Settlement.EarningZeroReason)
	require.True(t, dec(t, got.Settlement.PlatformAmount).Equal(dec(t, "4.8")))
}

// The settlement transaction checks the billed quote against the admission
// row: another quote, or an ask admission billed without one, rolls back.
func TestMarketAskSettlementRefusesAnotherQuote(t *testing.T) {
	ctx := context.Background()
	setMarketCut(t, "0.2", 7)
	market := newMarketFixture(t)
	tier := market.askTier(t, "0.3", "0.6", "0.05", false)
	f := newMktFixture(t)
	s := basicSale(f, 100)
	s.group = tier
	a, err := insertMarketAdmissionTx(ctx, integrationDB, &service.MarketAdmission{AttemptID: "att-" + uuid.NewString(), RequestRef: uuid.NewString(),
		AccountID: s.account, GroupID: tier, OwnerUserID: s.owner, OwnerEventID: s.ownerEvent, ListingVersion: 1, BuyerUserID: s.buyer,
		APIKeyID: s.key, PricingMode: service.MarketPricingAsk, AskRate: askDec("0.35"), CapRate: askDec("0.4")})
	require.NoError(t, err)
	repo := NewUsageBillingRepository(nil, integrationDB)
	before := loadMktState(t, s.buyer, s.key, s.owner)
	for name, quote := range map[string]*service.MarketQuote{
		"no quote":      nil,
		"another ask":   {Mode: service.MarketPricingAsk, Ask: askDec("0.3"), Cap: askDec("0.4")},
		"another cap":   {Mode: service.MarketPricingAsk, Ask: askDec("0.35"), Cap: askDec("0.5")},
		"a fixed quote": {Mode: service.MarketPricingFixed},
	} {
		cmd := mktCommand(a, 1)
		cmd.Settlement.MarketQuote = quote
		_, err := repo.Apply(ctx, cmd)
		require.ErrorIs(t, err, service.ErrMarketSettlementIntegrity, name)
		require.Equal(t, before, loadMktState(t, s.buyer, s.key, s.owner), "%s: everything rolled back", name)
	}
	cmd := mktCommand(a, 1)
	cmd.Settlement.MarketQuote = &service.MarketQuote{Mode: service.MarketPricingAsk, Ask: askDec("0.35"), Cap: askDec("0.4")}
	res, err := repo.Apply(ctx, cmd)
	require.NoError(t, err)
	require.True(t, res.Applied)
}

func TestMarketAskBaselineLua(t *testing.T) {
	ctx := context.Background()
	rdb := testRedis(t)
	cache := &gatewayCache{rdb: rdb}
	const group, key = int64(40), int64(78)
	session := "sess-" + uuid.NewString()
	token := "11:" + uuid.NewString()
	setOwner := func(tok string) {
		require.NoError(t, rdb.Set(ctx, stickyOwnershipKey(group, session), tok, time.Minute).Err())
	}
	setConfirmed := func(account int64, ttl time.Duration) {
		require.NoError(t, rdb.Set(ctx, buildSessionKey(group, session), account, ttl).Err())
	}
	write := func(account, admission int64, ask string, tok string) bool {
		ok, err := cache.WriteMarketAskBaseline(ctx, group, session, key, service.MarketAskBaseline{AccountID: account, OwnershipToken: tok,
			AdmissionID: admission, Ask: decimal.RequireFromString(ask)})
		require.NoError(t, err)
		return ok
	}
	read := func() *service.MarketAskBaseline {
		b, err := cache.GetMarketAskBaseline(ctx, group, session, key)
		require.NoError(t, err)
		return b
	}

	require.Nil(t, read(), "no baseline yet")
	setOwner(token)
	require.False(t, write(11, 5, "0.3", token), "pending-only (no confirmed binding): skipped")
	setConfirmed(11, time.Hour)
	require.False(t, write(11, 5, "0.3", ""), "empty token")
	require.False(t, write(11, 5, "0.3", "11:other"), "token is not the current owner")
	require.False(t, write(12, 5, "0.3", token), "confirmed binding points to another account")
	require.True(t, write(11, 5, "0.3", token))
	b := read()
	require.Equal(t, &service.MarketAskBaseline{AccountID: 11, OwnershipToken: token, AdmissionID: 5, Ask: decimal.RequireFromString("0.3")}, b)
	confirmedTTL := rdb.PTTL(ctx, buildSessionKey(group, session)).Val()
	baselineTTL := rdb.PTTL(ctx, marketAskBaselineKey(group, session, key)).Val()
	require.Positive(t, baselineTTL)
	require.LessOrEqual(t, baselineTTL, confirmedTTL, "TTL = the confirmed binding's remaining PTTL")
	require.Greater(t, baselineTTL, confirmedTTL-5*time.Second)

	require.False(t, write(11, 4, "0.35", token), "an older admission of the same buyer, account and token never overwrites")
	require.Equal(t, "0.3", read().Ask.String())
	require.True(t, write(11, 9, "0.35", token))
	require.Equal(t, int64(9), read().AdmissionID)

	// A new generation (another token) replaces the baseline whatever its
	// admission id.
	token2 := "11:" + uuid.NewString()
	setOwner(token2)
	require.True(t, write(11, 3, "0.4", token2))
	require.Equal(t, token2, read().OwnershipToken)

	// The confirmed binding has no TTL (-1) or is gone (-2): skipped.
	setConfirmed(11, 0)
	require.False(t, write(11, 20, "0.3", token2), "PTTL -1")
	require.NoError(t, rdb.Del(ctx, buildSessionKey(group, session)).Err())
	require.False(t, write(11, 21, "0.3", token2), "PTTL -2")
	// Every baseline key carries a TTL.
	require.Positive(t, rdb.PTTL(ctx, marketAskBaselineKey(group, session, key)).Val())

	// Another buyer key of the same session has its own baseline.
	other, err := cache.GetMarketAskBaseline(ctx, group, session, key+1)
	require.NoError(t, err)
	require.Nil(t, other)

	// A malformed value reads as absent.
	require.NoError(t, rdb.HSet(ctx, marketAskBaselineKey(group, session, key), "ask", "x").Err())
	require.Nil(t, read())
}

func TestUsageLogMarketPricingModeRoundTrip(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	repo := newUsageLogRepositoryWithSQL(client, integrationDB)
	user := mustCreateUser(t, client, &service.User{Email: "usage-market-mode-" + uuid.NewString() + "@example.com"})
	apiKey := mustCreateApiKey(t, client, &service.APIKey{UserID: user.ID, Key: "sk-usage-market-mode-" + uuid.NewString(), Name: "k"})
	account := mustCreateAccount(t, client, &service.Account{Name: "acc-usage-market-mode-" + uuid.NewString()})
	t.Cleanup(func() {
		_, _ = integrationDB.ExecContext(context.Background(), "DELETE FROM usage_logs WHERE api_key_id = $1", apiKey.ID)
	})
	ask, fixed := service.MarketPricingAsk, service.MarketPricingFixed
	newLog := func(mode *string) *service.UsageLog {
		return &service.UsageLog{UserID: user.ID, APIKeyID: apiKey.ID, AccountID: account.ID, RequestID: uuid.NewString(),
			Model: "claude-x", InputTokens: 3, TotalCost: 0.1, ActualCost: 0.03, RateMultiplier: 0.3, MarketPricingMode: mode, CreatedAt: time.Now().UTC()}
	}
	stored := func(log *service.UsageLog) sql.NullString {
		var v sql.NullString
		require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT market_pricing_mode FROM usage_logs WHERE request_id = $1 AND api_key_id = $2",
			log.RequestID, apiKey.ID).Scan(&v))
		return v
	}
	batched := newLog(&ask)
	_, err := repo.Create(ctx, batched)
	require.NoError(t, err)
	got, err := repo.GetByID(ctx, batched.ID)
	require.NoError(t, err)
	require.NotNil(t, got.MarketPricingMode)
	require.Equal(t, ask, *got.MarketPricingMode)

	single := newLog(&fixed)
	_, err = repo.createSingle(ctx, integrationDB, single)
	require.NoError(t, err)
	require.Equal(t, fixed, stored(single).String)

	plain := newLog(nil)
	require.NoError(t, execUsageLogInsertNoResult(ctx, integrationDB, prepareUsageLogInsert(plain)))
	require.False(t, stored(plain).Valid, "non-market rows stay NULL")

	bestEffort := newLog(&ask)
	require.NoError(t, repo.CreateBestEffort(ctx, bestEffort))
	require.Eventually(t, func() bool {
		var v sql.NullString
		err := integrationDB.QueryRowContext(ctx, "SELECT market_pricing_mode FROM usage_logs WHERE request_id = $1 AND api_key_id = $2",
			bestEffort.RequestID, apiKey.ID).Scan(&v)
		return err == nil && v.String == ask
	}, 3*time.Second, 20*time.Millisecond)

	// The column CHECK refuses anything else.
	bad := "bid"
	_, err = repo.createSingle(ctx, integrationDB, newLog(&bad))
	requireConstraint(t, err, "usage_logs_market_pricing_mode_check")
}

func TestMarketAskDispatchStateSkipsZombieSellers(t *testing.T) {
	ctx := context.Background()
	s := newAskSale(t)

	hasQuote := func(accountID int64) (listed, quoted, inactive bool) {
		t.Helper()
		st, err := s.f.market.LoadMarketDispatchState(ctx)
		require.NoError(t, err)
		for _, id := range st.ListedAccountIDs {
			if id == accountID {
				listed = true
			}
		}
		for _, q := range st.ListedQuotes {
			if q.AccountID == accountID {
				quoted = true
			}
		}
		for _, id := range st.InactiveListedAccountIDs {
			if id == accountID {
				inactive = true
			}
		}
		return listed, quoted, inactive
	}

	listed, quoted, inactive := hasQuote(s.acc)
	require.True(t, listed)
	require.True(t, quoted)
	require.False(t, inactive)

	// Temporary cooldowns and auto_pause_on_expired=false stay in ListedQuotes
	// so transient pauses never misreport MARKET_NO_SELLER_UNDER_CAP.
	for _, c := range []struct{ name, set, reset string }{
		{"rate_limit", "UPDATE accounts SET rate_limit_reset_at = clock_timestamp() + interval '10 minutes' WHERE id = $1", "UPDATE accounts SET rate_limit_reset_at = NULL WHERE id = $1"},
		{"overload", "UPDATE accounts SET overload_until = clock_timestamp() + interval '10 minutes' WHERE id = $1", "UPDATE accounts SET overload_until = NULL WHERE id = $1"},
		{"temp_unschedulable", "UPDATE accounts SET temp_unschedulable_until = clock_timestamp() + interval '10 minutes' WHERE id = $1", "UPDATE accounts SET temp_unschedulable_until = NULL WHERE id = $1"},
		{"expired_auto_pause_off", "UPDATE accounts SET auto_pause_on_expired = FALSE, expires_at = clock_timestamp() - interval '1 minute' WHERE id = $1", "UPDATE accounts SET auto_pause_on_expired = TRUE, expires_at = NULL WHERE id = $1"},
	} {
		s.exec(t, c.set, s.acc)
		listed, quoted, inactive = hasQuote(s.acc)
		require.True(t, listed, c.name)
		require.True(t, quoted, c.name)
		require.False(t, inactive, c.name)
		s.exec(t, c.reset, s.acc)
	}

	// Self-onboarded proxy scenarios: disabled, deleted, or whitespace-only
	// host proxies block quoting; an active proxy with a non-blank host keeps
	// the seller quoted.
	var proxyID int64
	require.NoError(t, integrationDB.QueryRowContext(ctx,
		`INSERT INTO proxies (name, protocol, host, port, status, created_at, updated_at)
		 VALUES ($1, 'http', '127.0.0.1', 18080, 'active', NOW(), NOW()) RETURNING id`,
		"ask-zombie-proxy-"+uuid.NewString()).Scan(&proxyID))
	t.Cleanup(func() {
		_, _ = integrationDB.ExecContext(context.Background(), "DELETE FROM proxies WHERE id = $1", proxyID)
	})
	s.exec(t, "UPDATE accounts SET self_onboarded = TRUE, proxy_id = $2 WHERE id = $1", s.acc, proxyID)
	listed, quoted, inactive = hasQuote(s.acc)
	require.True(t, listed && quoted && !inactive, "self-onboarded with active proxy stays quoted")

	for _, c := range []struct{ name, set, reset string }{
		{"proxy_disabled", "UPDATE proxies SET status = 'inactive' WHERE id = $1", "UPDATE proxies SET status = 'active' WHERE id = $1"},
		{"proxy_deleted", "UPDATE proxies SET deleted_at = clock_timestamp() WHERE id = $1", "UPDATE proxies SET deleted_at = NULL WHERE id = $1"},
		{"proxy_whitespace_host", "UPDATE proxies SET host = E' \t\n ' WHERE id = $1", "UPDATE proxies SET host = '127.0.0.1' WHERE id = $1"},
	} {
		s.exec(t, c.set, proxyID)
		listed, quoted, inactive = hasQuote(s.acc)
		require.True(t, listed && !quoted && inactive, c.name)
		s.exec(t, c.reset, proxyID)
	}
	s.exec(t, "UPDATE accounts SET self_onboarded = FALSE, proxy_id = NULL WHERE id = $1", s.acc)

	// Persistently stopped or structurally ineligible accounts stay in
	// ListedAccountIDs (sharing isolation holds), move to
	// InactiveListedAccountIDs, and are omitted from ListedQuotes.
	otherOwner := s.f.user(t)
	for _, c := range []struct {
		name, set, reset string
		arg              any
	}{
		{"status_error", "UPDATE accounts SET status = 'error' WHERE id = $1", "UPDATE accounts SET status = 'active' WHERE id = $1", s.acc},
		{"schedulable_off", "UPDATE accounts SET schedulable = FALSE WHERE id = $1", "UPDATE accounts SET schedulable = TRUE WHERE id = $1", s.acc},
		{"owner_paused", "UPDATE accounts SET owner_paused_at = clock_timestamp() WHERE id = $1", "UPDATE accounts SET owner_paused_at = NULL WHERE id = $1", s.acc},
		{"owner_withdraw", "UPDATE accounts SET owner_withdraw_requested_at = clock_timestamp() WHERE id = $1", "UPDATE accounts SET owner_withdraw_requested_at = NULL WHERE id = $1", s.acc},
		{"expired", "UPDATE accounts SET auto_pause_on_expired = TRUE, expires_at = clock_timestamp() - interval '1 minute' WHERE id = $1", "UPDATE accounts SET expires_at = NULL WHERE id = $1", s.acc},
		{"self_no_proxy", "UPDATE accounts SET self_onboarded = TRUE, proxy_id = NULL WHERE id = $1", "UPDATE accounts SET self_onboarded = FALSE WHERE id = $1", s.acc},
		{"concurrency_zero", "UPDATE accounts SET concurrency = 0 WHERE id = $1", "UPDATE accounts SET concurrency = 4 WHERE id = $1", s.acc},
		{"pinned_mode", "UPDATE accounts SET extra = extra || '{\"claude_oauth_mode\":\"pinned\"}'::jsonb WHERE id = $1", "UPDATE accounts SET extra = extra || '{\"claude_oauth_mode\":\"carpool\"}'::jsonb WHERE id = $1", s.acc},
		{"account_deleted", "UPDATE accounts SET deleted_at = clock_timestamp() WHERE id = $1", "UPDATE accounts SET deleted_at = NULL WHERE id = $1", s.acc},
		{"owner_disabled", "UPDATE users SET status = 'disabled' WHERE id = $1", "UPDATE users SET status = 'active' WHERE id = $1", s.owner},
		{"owner_deleted", "UPDATE users SET deleted_at = clock_timestamp() WHERE id = $1", "UPDATE users SET deleted_at = NULL WHERE id = $1", s.owner},
	} {
		s.exec(t, c.set, c.arg)
		listed, quoted, inactive = hasQuote(s.acc)
		require.True(t, listed, "%s: remains in ListedAccountIDs", c.name)
		require.False(t, quoted, "%s: omitted from ListedQuotes", c.name)
		require.True(t, inactive, "%s: marked in InactiveListedAccountIDs", c.name)
		s.exec(t, c.reset, c.arg)
	}

	// Owner mismatch between accounts.owner_user_id and listing.owner_user_id.
	s.exec(t, "UPDATE accounts SET owner_user_id = $2 WHERE id = $1", s.acc, otherOwner)
	listed, quoted, inactive = hasQuote(s.acc)
	require.True(t, listed && !quoted && inactive, "owner_mismatch")
	s.exec(t, "UPDATE accounts SET owner_user_id = $2 WHERE id = $1", s.acc, s.owner)

	listed, quoted, inactive = hasQuote(s.acc)
	require.True(t, listed && quoted && !inactive)
}
