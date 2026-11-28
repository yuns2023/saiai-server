//go:build integration

package repository

import (
	"context"
	"database/sql"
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
