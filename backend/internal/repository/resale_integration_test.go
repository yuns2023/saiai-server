//go:build integration

package repository

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

func decPtr(t *testing.T, s string) *decimal.Decimal {
	t.Helper()
	v, err := decimal.NewFromString(s)
	require.NoError(t, err)
	return &v
}

// cleanupResaleRows hard-deletes committed rows (testEntClient does not roll
// back) so suite-wide aggregates are not polluted. FK order: child rows first.
func cleanupResaleRows(t *testing.T, userIDs, groupIDs, accountIDs, keyIDs []int64) {
	t.Cleanup(func() {
		bg := context.Background()
		keys, users, groups, accounts := pq.Array(keyIDs), pq.Array(userIDs), pq.Array(groupIDs), pq.Array(accountIDs)
		for _, stmt := range []struct {
			q    string
			args []any
		}{
			{"DELETE FROM usage_billing_dedup WHERE api_key_id = ANY($1)", []any{keys}},
			{"DELETE FROM usage_settlement_events WHERE api_key_id = ANY($1)", []any{keys}},
			{"DELETE FROM usage_logs WHERE api_key_id = ANY($1)", []any{keys}},
			{"DELETE FROM api_keys WHERE id = ANY($1) OR user_id = ANY($2)", []any{keys, users}},
			{"DELETE FROM accounts WHERE id = ANY($1)", []any{accounts}},
			{"DELETE FROM groups WHERE id = ANY($1)", []any{groups}},
			{"DELETE FROM users WHERE id = ANY($1)", []any{users}},
		} {
			_, _ = integrationDB.ExecContext(bg, stmt.q, stmt.args...)
		}
	})
}

// Migration 140: api_keys.resale_rate exists, old rows are NULL, and the CHECK
// rejects 0 / 10.0001 / NaN on new writes while accepting values in (0, 10].
func TestResaleMigration140CheckConstraint(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	user := mustCreateUser(t, client, &service.User{Email: "resale-mig-" + uuid.NewString() + "@example.invalid", PasswordHash: "TEST_ONLY"})
	// An ordinary key created without resale_rate reads back NULL.
	plain := mustCreateApiKey(t, client, &service.APIKey{UserID: user.ID, Key: "TEST_ONLY_" + uuid.NewString(), Name: "plain"})
	var raw *string
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT resale_rate::text FROM api_keys WHERE id=$1", plain.ID).Scan(&raw))
	require.Nil(t, raw)
	cleanupResaleRows(t, []int64{user.ID}, nil, nil, []int64{plain.ID})

	insert := func(val string) error {
		_, err := integrationDB.ExecContext(ctx,
			"INSERT INTO api_keys (user_id, key, name, status, resale_rate) VALUES ($1, $2, 'r', 'active', "+val+")",
			user.ID, "TEST_ONLY_"+uuid.NewString())
		return err
	}
	require.NoError(t, insert("0.3000"))
	require.NoError(t, insert("10"))
	require.NoError(t, insert("0.0001"))
	require.Error(t, insert("0"))       // below the minimum
	require.Error(t, insert("10.0001")) // above the maximum
	require.Error(t, insert("'NaN'"))   // NaN refused
}

// A resale key may never be moved into a subscription group: the bulk move
// loads subscription_type (target) and resale_rate (keys) so the caller's
// validate can refuse the whole batch; nothing is moved.
func TestResaleBulkMoveIntoSubscriptionRefused(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	repo := NewAPIKeyRepository(client, integrationDB)
	user := mustCreateUser(t, client, &service.User{Email: "resale-move-" + uuid.NewString() + "@example.invalid", PasswordHash: "TEST_ONLY"})
	oldGroup := mustCreateGroup(t, client, &service.Group{Name: "old-" + uuid.NewString()})
	subGroup := mustCreateGroup(t, client, &service.Group{Name: "sub-" + uuid.NewString(), SubscriptionType: service.SubscriptionTypeSubscription})

	resaleK := &service.APIKey{UserID: user.ID, Key: "TEST_ONLY_" + uuid.NewString(), Name: "resale", GroupID: &oldGroup.ID, ResaleRate: decPtr(t, "0.3")}
	require.NoError(t, repo.Create(ctx, resaleK))
	plainK := &service.APIKey{UserID: user.ID, Key: "TEST_ONLY_" + uuid.NewString(), Name: "plain", GroupID: &oldGroup.ID}
	require.NoError(t, repo.Create(ctx, plainK))
	cleanupResaleRows(t, []int64{user.ID}, []int64{oldGroup.ID, subGroup.ID}, nil, []int64{resaleK.ID, plainK.ID})

	errRefused := errors.New("resale into subscription refused")
	validate := func(target *service.Group, keys []service.APIKey) error {
		for i := range keys {
			if keys[i].IsResale() && target.IsSubscriptionType() {
				return errRefused
			}
		}
		return nil
	}
	_, err := repo.UpdateGroupIDByUserAndGroup(ctx, user.ID, oldGroup.ID, subGroup.ID, validate)
	require.ErrorIs(t, err, errRefused)

	// Nothing moved: both keys are still on the old group.
	for _, id := range []int64{resaleK.ID, plainK.ID} {
		var gid int64
		require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT group_id FROM api_keys WHERE id=$1", id).Scan(&gid))
		require.Equal(t, oldGroup.ID, gid)
	}
}

// usage_logs.resale_rate / buyer_cost persist through the real insert paths and
// read back; a resale row with no buyer cost keeps resale_rate and a NULL
// buyer_cost. The billing repo then increments quota_used and each window by
// the buyer cost.
func TestResaleUsageLogColumnsAndCounters(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	user := mustCreateUser(t, client, &service.User{Email: "resale-log-" + uuid.NewString() + "@example.invalid", PasswordHash: "TEST_ONLY", Balance: 100})
	key := mustCreateApiKey(t, client, &service.APIKey{UserID: user.ID, Key: "TEST_ONLY_" + uuid.NewString(), Name: "resale-log", Quota: 100, RateLimit5h: 100, RateLimit1d: 100, RateLimit7d: 100})
	account := mustCreateAccount(t, client, &service.Account{Name: "resale-log-" + uuid.NewString(), Type: service.AccountTypeOAuth, Platform: service.PlatformAnthropic})
	usage := newUsageLogRepositoryWithSQL(client, integrationDB)
	cleanupResaleRows(t, []int64{user.ID}, nil, []int64{account.ID}, []int64{key.ID})

	rate, buyer := 0.3, 0.75
	logWithCost := &service.UsageLog{UserID: user.ID, APIKeyID: key.ID, AccountID: account.ID, RequestID: "TEST_ONLY_" + uuid.NewString(),
		Model: "fable", TotalCost: 1, ActualCost: 0.42, ResaleRate: &rate, BuyerCost: &buyer, CreatedAt: time.Now()}
	inserted, err := usage.Create(ctx, logWithCost)
	require.NoError(t, err)
	require.True(t, inserted)
	back, err := usage.GetByID(ctx, logWithCost.ID)
	require.NoError(t, err)
	require.NotNil(t, back.ResaleRate)
	require.InDelta(t, 0.3, *back.ResaleRate, 1e-9)
	require.NotNil(t, back.BuyerCost)
	require.InDelta(t, 0.75, *back.BuyerCost, 1e-9)

	// PriceMissing: resale_rate written, buyer_cost NULL.
	logNoCost := &service.UsageLog{UserID: user.ID, APIKeyID: key.ID, AccountID: account.ID, RequestID: "TEST_ONLY_" + uuid.NewString(),
		Model: "fable", TotalCost: 0, ResaleRate: &rate, CreatedAt: time.Now()}
	require.NoError(t, usage.CreateBestEffort(ctx, logNoCost))
	var rr, bc *float64
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT resale_rate, buyer_cost FROM usage_logs WHERE request_id=$1 AND api_key_id=$2", logNoCost.RequestID, key.ID).Scan(&rr, &bc))
	require.NotNil(t, rr)
	require.Nil(t, bc)

	// The billing command increments quota_used and each window by buyer_cost
	// (the value the gateway sets as APIKeyQuotaCost/APIKeyRateLimitCost for a
	// resale key).
	billing := NewUsageBillingRepository(client, integrationDB)
	cmd := &service.UsageBillingCommand{RequestID: "TEST_ONLY_" + uuid.NewString(), APIKeyID: key.ID, UserID: user.ID, AccountID: account.ID,
		APIKeyQuotaCost: buyer, APIKeyRateLimitCost: buyer}
	cmd.Normalize()
	res, err := billing.Apply(ctx, cmd)
	require.NoError(t, err)
	require.True(t, res.Applied)
	var quotaUsed, u5h, u1d, u7d float64
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT quota_used, usage_5h, usage_1d, usage_7d FROM api_keys WHERE id=$1", key.ID).Scan(&quotaUsed, &u5h, &u1d, &u7d))
	require.InDelta(t, 0.75, quotaUsed, 1e-9)
	require.InDelta(t, 0.75, u5h, 1e-9)
	require.InDelta(t, 0.75, u1d, 1e-9)
	require.InDelta(t, 0.75, u7d, 1e-9)
}

// A stale rename that omits resale_rate must not revert a committed price
// change: the resale_rate column is written only on an actual price change, and
// the version guard rejects the stale save.
func TestResaleConcurrentOldClientPUTKeepsPrice(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	repo := NewAPIKeyRepository(client, integrationDB)
	user := mustCreateUser(t, client, &service.User{Email: "resale-put-" + uuid.NewString() + "@example.invalid", PasswordHash: "TEST_ONLY"})
	created := &service.APIKey{UserID: user.ID, Key: "TEST_ONLY_" + uuid.NewString(), Name: "resale", ResaleRate: decPtr(t, "0.3")}
	require.NoError(t, repo.Create(ctx, created))
	cleanupResaleRows(t, []int64{user.ID}, nil, nil, []int64{created.ID})

	// Two forms loaded at the same version.
	stale, err := repo.GetByID(ctx, created.ID)
	require.NoError(t, err)
	priceChange, err := repo.GetByID(ctx, created.ID)
	require.NoError(t, err)

	// The price change commits first.
	priceChange.ResaleRate = decPtr(t, "0.5")
	priceChange.ResaleRateChangedOnSave = true
	require.NoError(t, repo.Update(ctx, priceChange))

	// The stale rename omits resale_rate (ResaleRateChangedOnSave stays false);
	// the version guard rejects it.
	stale.Name = "renamed"
	require.Error(t, repo.Update(ctx, stale))

	var raw string
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT resale_rate::text FROM api_keys WHERE id=$1", created.ID).Scan(&raw))
	require.Equal(t, "0.5000", raw)
}
