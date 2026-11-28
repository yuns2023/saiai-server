//go:build integration

package repository

import (
	"context"
	"database/sql"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// A key or account deleted while its request ran only loses its own usage
// counters: the charge, the dedup claim and the settlement event still commit.

type deletedKeyCounters struct {
	Status                       string
	QuotaUsed                    float64
	Usage5h, Usage1d, Usage7d    float64
	Window5h, Window1d, Window7d sql.NullTime
	Deleted                      bool
}

func loadDeletedKeyCounters(t *testing.T, keyID int64) deletedKeyCounters {
	t.Helper()
	var c deletedKeyCounters
	require.NoError(t, integrationDB.QueryRowContext(context.Background(), `
		SELECT status, quota_used, usage_5h, usage_1d, usage_7d, window_5h_start, window_1d_start, window_7d_start, deleted_at IS NOT NULL
		FROM api_keys WHERE id = $1`, keyID).Scan(&c.Status, &c.QuotaUsed, &c.Usage5h, &c.Usage1d, &c.Usage7d,
		&c.Window5h, &c.Window1d, &c.Window7d, &c.Deleted))
	return c
}

func softDeleteAPIKey(t *testing.T, keyID int64) {
	t.Helper()
	require.NoError(t, NewAPIKeyRepository(integrationEntClient, integrationDB).Delete(context.Background(), keyID))
}

func deletedCounterSkips() uint64 {
	return service.GetUsageSettlementMetricsSnapshot().DeletedCounterSkips
}

func TestUsageBillingDeletedKeyStillCharges(t *testing.T) {
	for _, deleted := range []bool{true, false} {
		name := "active key"
		if deleted {
			name = "deleted key"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			f := newSettlementFixture(t, service.PlatformAnthropic)
			f.setOwner(t, &f.user.ID)
			_, err := integrationDB.ExecContext(ctx, `UPDATE api_keys SET quota = 1, rate_limit_5h = 10, rate_limit_1d = 10, rate_limit_7d = 10 WHERE id = $1`, f.key.ID)
			require.NoError(t, err)
			if deleted {
				softDeleteAPIKey(t, f.key.ID)
			}
			repo := NewUsageBillingRepository(nil, integrationDB)
			requestID := "deleted-key-" + uuid.NewString()
			cmd := f.hostedCmd(requestID, 1.25, 1.25, 1)
			cmd.APIKeyRateLimitCost = 1.25
			skipsBefore := deletedCounterSkips()

			res, err := repo.Apply(ctx, cmd)
			require.NoError(t, err)
			require.True(t, res.Applied)

			state := loadSettlementBillingState(t, f)
			require.InDelta(t, 98.75, state.Balance, 1e-9, "balance charged")
			require.Equal(t, 1, state.Dedup, "dedup claimed")
			ev, ok := loadSettlementEvent(t, requestID, f.key.ID)
			require.True(t, ok, "settlement event recorded")
			require.InDelta(t, 1.25, ev.ChargeInput, 1e-12)
			counters := loadDeletedKeyCounters(t, f.key.ID)
			require.Equal(t, deleted, counters.Deleted, "never resurrected")
			if deleted {
				require.False(t, res.APIKeyQuotaExhausted)
				require.Equal(t, service.StatusAPIKeyActive, counters.Status)
				require.Zero(t, counters.QuotaUsed)
				require.Zero(t, counters.Usage5h)
				require.Zero(t, counters.Usage1d)
				require.Zero(t, counters.Usage7d)
				require.False(t, counters.Window5h.Valid || counters.Window1d.Valid || counters.Window7d.Valid)
				require.Equal(t, skipsBefore+2, deletedCounterSkips(), "quota and rate limit skips counted")
			} else {
				require.True(t, res.APIKeyQuotaExhausted)
				require.Equal(t, service.StatusAPIKeyQuotaExhausted, counters.Status)
				require.InDelta(t, 1.25, counters.QuotaUsed, 1e-9)
				require.InDelta(t, 1.25, counters.Usage5h, 1e-9)
				require.InDelta(t, 1.25, counters.Usage1d, 1e-9)
				require.InDelta(t, 1.25, counters.Usage7d, 1e-9)
				require.True(t, counters.Window5h.Valid && counters.Window1d.Valid && counters.Window7d.Valid)
				require.Equal(t, skipsBefore, deletedCounterSkips())
			}

			// Replay: nothing new.
			res, err = repo.Apply(ctx, cmd)
			require.NoError(t, err)
			require.False(t, res.Applied)
			require.Equal(t, state, loadSettlementBillingState(t, f))
			require.Equal(t, 1, countSettlementEvents(t, f.key.ID))
			require.Equal(t, counters, loadDeletedKeyCounters(t, f.key.ID))
		})
	}
}

func TestUsageBillingDeletedAccountStillCharges(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	repo := NewUsageBillingRepository(client, integrationDB)
	user := mustCreateUser(t, client, &service.User{Email: "deleted-account-" + uuid.NewString() + "@example.invalid", PasswordHash: "TEST_ONLY", Balance: 100})
	key := mustCreateApiKey(t, client, &service.APIKey{UserID: user.ID, Key: "TEST_ONLY_" + uuid.NewString(), Name: "deleted-account"})
	account := mustCreateAccount(t, client, &service.Account{Name: "deleted-account-" + uuid.NewString(), Type: service.AccountTypeAPIKey,
		Extra: map[string]any{"quota_limit": 2.0}})
	_, err := integrationDB.ExecContext(ctx, "UPDATE accounts SET deleted_at = NOW() WHERE id = $1", account.ID)
	require.NoError(t, err)
	skipsBefore := deletedCounterSkips()

	requestID := uuid.NewString()
	cmd := &service.UsageBillingCommand{RequestID: requestID, APIKeyID: key.ID, UserID: user.ID, AccountID: account.ID,
		AccountType: service.AccountTypeAPIKey, BalanceCost: 1.5, AccountQuotaCost: 3}
	res, err := repo.Apply(ctx, cmd)
	require.NoError(t, err)
	require.True(t, res.Applied)
	res, err = repo.Apply(ctx, cmd)
	require.NoError(t, err)
	require.False(t, res.Applied)

	var balance float64
	var dedup, outbox int
	var quotaUsed sql.NullString
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT balance FROM users WHERE id = $1", user.ID).Scan(&balance))
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT count(*) FROM usage_billing_dedup WHERE request_id = $1 AND api_key_id = $2", requestID, key.ID).Scan(&dedup))
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT extra->>'quota_used' FROM accounts WHERE id = $1", account.ID).Scan(&quotaUsed))
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT count(*) FROM scheduler_outbox WHERE account_id = $1", account.ID).Scan(&outbox))
	require.InDelta(t, 98.5, balance, 1e-9, "charged exactly once")
	require.Equal(t, 1, dedup)
	require.False(t, quotaUsed.Valid, "deleted account quota untouched")
	require.Zero(t, outbox)
	require.Equal(t, skipsBefore+1, deletedCounterSkips())
}

func TestMarketSettlementDeletedBuyerKeyStillSettles(t *testing.T) {
	ctx := context.Background()
	setMarketCut(t, "0.2", 7)
	f := newMktFixture(t)
	s := basicSale(f, 100)
	_, err := integrationDB.ExecContext(ctx, "UPDATE api_keys SET rate_limit_5h = 10 WHERE id = $1", s.key)
	require.NoError(t, err)
	repo := NewUsageBillingRepository(nil, integrationDB)
	a := f.admit(s)
	softDeleteAPIKey(t, s.key)
	cmd := mktCommand(a, 2)
	cmd.APIKeyRateLimitCost = 2
	before := loadMktState(t, s.buyer, s.key, s.owner)
	skipsBefore := deletedCounterSkips()

	res, err := repo.Apply(ctx, cmd)
	require.NoError(t, err)
	require.True(t, res.Applied)
	require.False(t, res.APIKeyQuotaExhausted)

	after := loadMktState(t, s.buyer, s.key, s.owner)
	require.True(t, dec(t, before.Balance).Sub(dec(t, after.Balance)).Equal(dec(t, "2")), "buyer charged")
	require.Equal(t, before.Quota, after.Quota, "deleted key quota untouched")
	require.Equal(t, before.Dedup+1, after.Dedup)
	require.Equal(t, before.Events+1, after.Events)
	require.Equal(t, before.Entries+1, after.Entries)
	ev, ok := loadMktEvent(t, a)
	require.True(t, ok)
	require.True(t, dec(t, ev.Charged).Equal(dec(t, "2")))
	accrue, ok := loadAccrue(t, ev.ID)
	require.True(t, ok)
	require.True(t, dec(t, accrue.Amount).Equal(dec(t, "1.6")), accrue.Amount)
	counters := loadDeletedKeyCounters(t, s.key)
	require.True(t, counters.Deleted)
	require.Zero(t, counters.Usage5h)
	require.False(t, counters.Window5h.Valid)
	require.Equal(t, skipsBefore+2, deletedCounterSkips())

	res, err = repo.Apply(ctx, cmd)
	require.NoError(t, err)
	require.False(t, res.Applied)
	require.Equal(t, after, loadMktState(t, s.buyer, s.key, s.owner), "replay: no double charge")
}

// The service path: the last request of a key deleted mid-stream gets its
// usage row and its balance charge.
func TestRecordUsageDeletedKeyWritesUsageAndCharges(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	f := newSettlementFixture(t, service.PlatformOpenAI)
	_, err := integrationDB.ExecContext(ctx, "UPDATE api_keys SET rate_limit_5h = 10 WHERE id = $1", f.key.ID)
	require.NoError(t, err)
	f.key.RateLimit5h = 10
	require.True(t, f.key.Quota > 0 && f.key.HasRateLimits())
	cfg := &config.Config{}
	cfg.Default.RateMultiplier = 1
	cache := service.NewBillingCacheService(nil, nil, nil, nil, cfg)
	t.Cleanup(cache.Stop)
	usage := newUsageLogRepositoryWithSQL(client, integrationDB)
	usage.db = nil // synchronous insert
	svc := service.NewOpenAIGatewayService(nil, usage, NewUsageBillingRepository(client, integrationDB), nil, nil, nil, nil, cfg, nil, nil, nil, nil, cache, nil, &service.DeferredService{}, nil)
	identity := service.ResolveChatGPTTurnBillingIdentity([]byte(`{"messages":[{"id":"TEST_ONLY_DELETED_KEY_TURN"}],"model":"gpt-6-pro"}`), "")
	t.Cleanup(func() {
		_, err := integrationDB.ExecContext(context.Background(), "DELETE FROM usage_logs WHERE api_key_id = $1", f.key.ID)
		assert.NoError(t, err)
		_, err = integrationDB.ExecContext(context.Background(), "DELETE FROM usage_billing_dedup WHERE api_key_id = $1", f.key.ID)
		assert.NoError(t, err)
	})

	// The request authenticated with the key; the user deletes it before
	// the usage is recorded.
	softDeleteAPIKey(t, f.key.ID)
	input := &service.OpenAIChatGPTTurnUsageInput{RequestID: identity.RequestID, RequestPayloadHash: identity.PayloadHash,
		BasePriceUSD: 0.05, RequestedModel: "gpt-6-pro", Account: f.account, APIKey: f.key, User: f.user,
		InboundEndpoint: "/chatgpt/backend-api/f/conversation", APIKeyService: nativeChatQuotaUpdater{}}
	require.NoError(t, svc.RecordChatGPTTurnUsage(ctx, input))
	require.NoError(t, svc.RecordChatGPTTurnUsage(ctx, input), "replay")

	var logs int
	var actualCost float64
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT count(*), COALESCE(SUM(actual_cost), 0) FROM usage_logs WHERE api_key_id = $1", f.key.ID).Scan(&logs, &actualCost))
	require.Equal(t, 1, logs, "usage row written once")
	require.InDelta(t, 0.05, actualCost, 1e-12)
	state := loadSettlementBillingState(t, f)
	require.InDelta(t, 100-actualCost, state.Balance, 1e-9, "balance charged once by the usage cost")
	require.Equal(t, 1, state.Dedup)
	counters := loadDeletedKeyCounters(t, f.key.ID)
	require.True(t, counters.Deleted)
	require.Zero(t, counters.QuotaUsed)
	require.Zero(t, counters.Usage5h)
}

// The skip is reported only for a committed charge: a later failure rolls
// back everything and leaves the metric and the WARN interval untouched.
func TestUsageBillingDeletedKeySkipRolledBackIsNotReported(t *testing.T) {
	previousWarn := deletedCounterLastWarn.Load()
	t.Cleanup(func() { deletedCounterLastWarn.Store(previousWarn) })
	deletedCounterLastWarn.Store(0)

	t.Run("normal path", func(t *testing.T) {
		ctx := context.Background()
		f := newSettlementFixture(t, service.PlatformAnthropic)
		f.setOwner(t, &f.user.ID)
		_, err := integrationDB.ExecContext(ctx, "UPDATE api_keys SET rate_limit_5h = 10 WHERE id = $1", f.key.ID)
		require.NoError(t, err)
		softDeleteAPIKey(t, f.key.ID)
		id := "deleted-key-orphan-" + uuid.NewString()
		_, err = integrationDB.ExecContext(ctx, `INSERT INTO usage_settlement_events (request_id, api_key_id, category, rule_version, buyer_user_id, account_id, owner_source, self_purchase, standard_cost, charge_input, charge_source)
			VALUES ($1, $2, 'hosted_self', 1, $3, $4, 'settlement', false, 1, 1, 'balance')`, id, f.key.ID, f.user.ID, f.account.ID)
		require.NoError(t, err)
		before := loadSettlementBillingState(t, f)
		skipsBefore := deletedCounterSkips()

		cmd := f.hostedCmd(id, 1, 1, 1)
		cmd.APIKeyRateLimitCost = 1
		_, err = NewUsageBillingRepository(nil, integrationDB).Apply(ctx, cmd)
		require.ErrorIs(t, err, service.ErrUsageSettlementEventConflict)
		require.Equal(t, before, loadSettlementBillingState(t, f), "balance and dedup rolled back")
		require.Equal(t, skipsBefore, deletedCounterSkips())
		require.Zero(t, deletedCounterLastWarn.Load(), "no WARN for a rolled-back charge")
	})

	t.Run("market path", func(t *testing.T) {
		ctx := context.Background()
		setMarketCut(t, "0.2", 7)
		f := newMktFixture(t)
		s := basicSale(f, 100)
		fn := "mkt_deleted_key_fail_" + fmt.Sprint(s.owner)
		_, err := integrationDB.ExecContext(ctx, fmt.Sprintf(`
			CREATE FUNCTION %s() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN
				IF NEW.owner_user_id = %d THEN RAISE EXCEPTION 'injected entry failure'; END IF;
				RETURN NEW;
			END $$;
			CREATE TRIGGER %s BEFORE INSERT ON owner_earning_entries FOR EACH ROW EXECUTE FUNCTION %s();`, fn, s.owner, fn, fn))
		require.NoError(t, err)
		t.Cleanup(func() {
			_, _ = integrationDB.ExecContext(context.Background(), fmt.Sprintf("DROP TRIGGER IF EXISTS %s ON owner_earning_entries; DROP FUNCTION IF EXISTS %s();", fn, fn))
		})
		a := f.admit(s)
		softDeleteAPIKey(t, s.key)
		before := loadMktState(t, s.buyer, s.key, s.owner)
		skipsBefore := deletedCounterSkips()

		_, err = NewUsageBillingRepository(nil, integrationDB).Apply(ctx, mktCommand(a, 1))
		require.ErrorContains(t, err, "injected entry failure")
		require.Equal(t, before, loadMktState(t, s.buyer, s.key, s.owner))
		require.Equal(t, skipsBefore, deletedCounterSkips())
		require.Zero(t, deletedCounterLastWarn.Load())
	})
}

// Smart switch PAYG and subscription charges of a deleted key: the payer and
// the amount are unchanged.
func TestUsageBillingDeletedKeySmartSwitchAndSubscription(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	repo := NewUsageBillingRepository(client, integrationDB)

	t.Run("smart switch payg", func(t *testing.T) {
		f := newSettlementFixture(t, service.PlatformAnthropic)
		_, err := integrationDB.ExecContext(ctx, "UPDATE api_keys SET rate_limit_5h = 10, rate_limit_1d = 10, rate_limit_7d = 10 WHERE id = $1", f.key.ID)
		require.NoError(t, err)
		softDeleteAPIKey(t, f.key.ID)
		requestID := uuid.NewString()
		cmd := &service.UsageBillingCommand{RequestID: requestID, APIKeyID: f.key.ID, UserID: f.user.ID, AccountID: f.account.ID,
			AccountType: f.account.Type, BalanceCost: 0.75, SmartSwitchPaygCost: 0.75, APIKeyQuotaCost: 0.75, APIKeyRateLimitCost: 0.75}
		res, err := repo.Apply(ctx, cmd)
		require.NoError(t, err)
		require.True(t, res.Applied)
		res, err = repo.Apply(ctx, cmd)
		require.NoError(t, err)
		require.False(t, res.Applied)

		state := loadSettlementBillingState(t, f)
		require.InDelta(t, 99.25, state.Balance, 1e-9, "same user, same amount, once")
		require.Equal(t, 1, state.Dedup)
		var payg float64
		require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT smart_switch_payg_used FROM api_keys WHERE id = $1", f.key.ID).Scan(&payg))
		require.InDelta(t, 0.75, payg, 1e-9, "pre-existing: payg counter has no deleted_at filter")
		counters := loadDeletedKeyCounters(t, f.key.ID)
		require.Zero(t, counters.QuotaUsed)
		require.Zero(t, counters.Usage5h+counters.Usage1d+counters.Usage7d)
		require.False(t, counters.Window5h.Valid || counters.Window1d.Valid || counters.Window7d.Valid)
	})

	t.Run("subscription", func(t *testing.T) {
		user := mustCreateUser(t, client, &service.User{Email: "deleted-key-sub-" + uuid.NewString() + "@example.invalid", PasswordHash: "TEST_ONLY", Balance: 100})
		group := mustCreateGroup(t, client, &service.Group{Name: "deleted-key-sub-" + uuid.NewString(), Platform: service.PlatformAnthropic,
			SubscriptionType: service.SubscriptionTypeSubscription})
		key := mustCreateApiKey(t, client, &service.APIKey{UserID: user.ID, GroupID: &group.ID, Key: "TEST_ONLY_" + uuid.NewString(), Name: "deleted-key-sub",
			Quota: 10, RateLimit5h: 10})
		sub := mustCreateSubscription(t, client, &service.UserSubscription{UserID: user.ID, GroupID: group.ID})
		softDeleteAPIKey(t, key.ID)
		requestID := uuid.NewString()
		cmd := &service.UsageBillingCommand{RequestID: requestID, APIKeyID: key.ID, UserID: user.ID, SubscriptionID: &sub.ID,
			SubscriptionCost: 2.5, APIKeyQuotaCost: 2.5, APIKeyRateLimitCost: 2.5}
		res, err := repo.Apply(ctx, cmd)
		require.NoError(t, err)
		require.True(t, res.Applied)
		require.False(t, res.APIKeyQuotaExhausted)
		res, err = repo.Apply(ctx, cmd)
		require.NoError(t, err)
		require.False(t, res.Applied)

		var daily, balance float64
		var dedup int
		require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT daily_usage_usd FROM user_subscriptions WHERE id = $1", sub.ID).Scan(&daily))
		require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT balance FROM users WHERE id = $1", user.ID).Scan(&balance))
		require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT count(*) FROM usage_billing_dedup WHERE request_id = $1 AND api_key_id = $2", requestID, key.ID).Scan(&dedup))
		require.InDelta(t, 2.5, daily, 1e-9, "subscription usage counted once")
		require.InDelta(t, 100, balance, 1e-9, "balance untouched")
		require.Equal(t, 1, dedup)
		counters := loadDeletedKeyCounters(t, key.ID)
		require.Zero(t, counters.QuotaUsed)
		require.Zero(t, counters.Usage5h)
	})
}
