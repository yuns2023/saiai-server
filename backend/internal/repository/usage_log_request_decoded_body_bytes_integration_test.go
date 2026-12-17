//go:build integration

package repository

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// usage_logs.request_decoded_body_bytes (migration 149) round-trips through
// every insert path next to request_body_bytes; NULL stays NULL.
func TestUsageLogRepositoryRequestDecodedBodyBytesRoundTrip(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	repo := newUsageLogRepositoryWithSQL(client, integrationDB)

	user := mustCreateUser(t, client, &service.User{Email: fmt.Sprintf("usage-decoded-bytes-%d@example.com", time.Now().UnixNano())})
	apiKey := mustCreateApiKey(t, client, &service.APIKey{UserID: user.ID, Key: "sk-usage-decoded-bytes-" + uuid.NewString(), Name: "k"})
	account := mustCreateAccount(t, client, &service.Account{Name: "acc-usage-decoded-bytes-" + uuid.NewString()})
	wire := int64(40 << 10)
	newLog := func(decoded *int64) *service.UsageLog {
		return &service.UsageLog{UserID: user.ID, APIKeyID: apiKey.ID, AccountID: account.ID, RequestID: uuid.NewString(),
			Model: "claude-x", InputTokens: 3, TotalCost: 0.1, ActualCost: 0.1, RequestBodyBytes: &wire,
			RequestDecodedBodyBytes: decoded, CreatedAt: time.Now().UTC()}
	}
	stored := func(log *service.UsageLog) (*int64, *int64) {
		var wireValue, decodedValue *int64
		require.NoError(t, integrationDB.QueryRowContext(ctx,
			"SELECT request_body_bytes, request_decoded_body_bytes FROM usage_logs WHERE request_id = $1 AND api_key_id = $2",
			log.RequestID, apiKey.ID).Scan(&wireValue, &decodedValue))
		return wireValue, decodedValue
	}
	decoded := int64(100 << 10)

	batched := newLog(&decoded)
	_, err := repo.Create(ctx, batched)
	require.NoError(t, err)
	got, err := repo.GetByID(ctx, batched.ID)
	require.NoError(t, err)
	require.NotNil(t, got.RequestDecodedBodyBytes)
	require.Equal(t, decoded, *got.RequestDecodedBodyBytes)
	require.Equal(t, wire, *got.RequestBodyBytes)

	null := newLog(nil)
	_, err = repo.Create(ctx, null)
	require.NoError(t, err)
	_, decodedValue := stored(null)
	require.Nil(t, decodedValue)
	got, err = repo.GetByID(ctx, null.ID)
	require.NoError(t, err)
	require.Nil(t, got.RequestDecodedBodyBytes)

	single := newLog(&decoded)
	_, err = repo.createSingle(ctx, integrationDB, single)
	require.NoError(t, err)
	wireValue, decodedValue := stored(single)
	require.Equal(t, wire, *wireValue)
	require.Equal(t, decoded, *decodedValue)

	fallback := newLog(&decoded)
	require.NoError(t, execUsageLogInsertNoResult(ctx, integrationDB, prepareUsageLogInsert(fallback)))
	_, decodedValue = stored(fallback)
	require.Equal(t, decoded, *decodedValue)

	bestEffort := newLog(&decoded)
	require.NoError(t, repo.CreateBestEffort(ctx, bestEffort))
	require.Eventually(t, func() bool {
		var value *int64
		err := integrationDB.QueryRowContext(ctx, "SELECT request_decoded_body_bytes FROM usage_logs WHERE request_id = $1 AND api_key_id = $2", bestEffort.RequestID, apiKey.ID).Scan(&value)
		return err == nil && value != nil && *value == decoded
	}, 3*time.Second, 20*time.Millisecond)
}
