package repository

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestUsageLogRepositoryCreateSyncRequestTypeAndLegacyFields(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageLogRepository{sql: db}

	createdAt := time.Date(2025, 1, 1, 12, 0, 0, 0, time.UTC)
	log := &service.UsageLog{
		UserID:       1,
		APIKeyID:     2,
		AccountID:    3,
		RequestID:    "req-1",
		Model:        "gpt-5",
		InputTokens:  10,
		OutputTokens: 20,
		TotalCost:    1,
		ActualCost:   1,
		BillingType:  service.BillingTypeBalance,
		RequestType:  service.RequestTypeWSV2,
		Stream:       false,
		OpenAIWSMode: false,
		CreatedAt:    createdAt,
	}

	mock.ExpectQuery("INSERT INTO usage_logs").
		WithArgs(
			log.UserID,
			log.APIKeyID,
			log.AccountID,
			log.RequestID,
			sqlmock.AnyArg(), // session_id
			log.Model,
			sqlmock.AnyArg(), // upstream_model
			sqlmock.AnyArg(), // group_id
			sqlmock.AnyArg(), // subscription_id
			log.InputTokens,
			log.OutputTokens,
			log.CacheCreationTokens,
			log.CacheReadTokens,
			log.CacheCreation5mTokens,
			log.CacheCreation1hTokens,
			log.InputCost,
			log.OutputCost,
			log.CacheCreationCost,
			log.CacheCreation5mCost,
			log.CacheCreation1hCost,
			log.CacheReadCost,
			log.TotalCost,
			log.ActualCost,
			log.RateMultiplier,
			log.AccountRateMultiplier,
			log.BillingType,
			int16(service.RequestTypeWSV2),
			true,
			true,
			sqlmock.AnyArg(), // duration_ms
			sqlmock.AnyArg(), // first_token_ms
			sqlmock.AnyArg(), // user_agent
			sqlmock.AnyArg(), // ip_address
			log.ImageCount,
			sqlmock.AnyArg(), // image_size
			sqlmock.AnyArg(), // media_type
			sqlmock.AnyArg(), // service_tier
			sqlmock.AnyArg(), // reasoning_effort
			sqlmock.AnyArg(), // inbound_endpoint
			sqlmock.AnyArg(), // upstream_endpoint
			log.CacheTTLOverridden,
			createdAt,
			1.0,              // default model rate
			1.0,              // legacy account payg discount
			1.0,              // default user payg discount
			nil,              // historical pricing snapshot
			nil,              // no moderation correlation
			nil,              // historical metering snapshot
			nil,              // no smart switch trace
			nil,              // no upstream stop_reason
			nil,              // client attestation not collected
			nil,              // no client entrypoint warning
			nil,              // request body size unknown
			sql.NullString{}, // not a market sale
			nil,              // resale_rate (ordinary key)
			nil,              // buyer_cost (ordinary key)
			sql.NullString{}, // no device id
			sql.NullInt64{},  // decoded body size unknown
		).
		WillReturnRows(sqlmock.NewRows([]string{"id", "created_at"}).AddRow(int64(99), createdAt))

	inserted, err := repo.Create(context.Background(), log)
	require.NoError(t, err)
	require.True(t, inserted)
	require.Equal(t, int64(99), log.ID)
	require.Nil(t, log.ServiceTier)
	require.Equal(t, service.RequestTypeWSV2, log.RequestType)
	require.True(t, log.Stream)
	require.True(t, log.OpenAIWSMode)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageLogRepositoryCreate_PersistsServiceTier(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageLogRepository{sql: db}

	createdAt := time.Date(2025, 1, 2, 12, 0, 0, 0, time.UTC)
	serviceTier := "priority"
	log := &service.UsageLog{
		UserID:      1,
		APIKeyID:    2,
		AccountID:   3,
		RequestID:   "req-service-tier",
		Model:       "gpt-5.4",
		ServiceTier: &serviceTier,
		CreatedAt:   createdAt,
	}

	mock.ExpectQuery("INSERT INTO usage_logs").
		WithArgs(
			log.UserID,
			log.APIKeyID,
			log.AccountID,
			log.RequestID,
			sqlmock.AnyArg(), // session_id
			log.Model,
			sqlmock.AnyArg(),
			sqlmock.AnyArg(),
			sqlmock.AnyArg(),
			log.InputTokens,
			log.OutputTokens,
			log.CacheCreationTokens,
			log.CacheReadTokens,
			log.CacheCreation5mTokens,
			log.CacheCreation1hTokens,
			log.InputCost,
			log.OutputCost,
			log.CacheCreationCost,
			log.CacheCreation5mCost,
			log.CacheCreation1hCost,
			log.CacheReadCost,
			log.TotalCost,
			log.ActualCost,
			log.RateMultiplier,
			log.AccountRateMultiplier,
			log.BillingType,
			int16(service.RequestTypeSync),
			false,
			false,
			sqlmock.AnyArg(),
			sqlmock.AnyArg(),
			sqlmock.AnyArg(),
			sqlmock.AnyArg(),
			log.ImageCount,
			sqlmock.AnyArg(),
			sqlmock.AnyArg(),
			serviceTier,
			sqlmock.AnyArg(),
			sqlmock.AnyArg(),
			sqlmock.AnyArg(),
			log.CacheTTLOverridden,
			createdAt,
			1.0,              // default model rate
			1.0,              // legacy account payg discount
			1.0,              // default user payg discount
			nil,              // historical pricing snapshot
			nil,              // no moderation correlation
			nil,              // historical metering snapshot
			nil,              // no smart switch trace
			nil,              // no upstream stop_reason
			nil,              // client attestation not collected
			nil,              // no client entrypoint warning
			nil,              // request body size unknown
			sql.NullString{}, // not a market sale
			nil,              // resale_rate (ordinary key)
			nil,              // buyer_cost (ordinary key)
			sql.NullString{}, // no device id
			sql.NullInt64{},  // decoded body size unknown
		).
		WillReturnRows(sqlmock.NewRows([]string{"id", "created_at"}).AddRow(int64(100), createdAt))

	inserted, err := repo.Create(context.Background(), log)
	require.NoError(t, err)
	require.True(t, inserted)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageLogRepositoryListWithFiltersRequestTypePriority(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageLogRepository{sql: db}

	requestType := int16(service.RequestTypeWSV2)
	stream := false
	filters := usagestats.UsageLogFilters{
		RequestType: &requestType,
		Stream:      &stream,
		ExactTotal:  true,
	}

	mock.ExpectQuery("SELECT COUNT\\(\\*\\) FROM usage_logs WHERE \\(request_type = \\$1 OR \\(request_type = 0 AND openai_ws_mode = TRUE\\)\\)").
		WithArgs(requestType).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(0)))
	mock.ExpectQuery("SELECT .* FROM usage_logs WHERE \\(request_type = \\$1 OR \\(request_type = 0 AND openai_ws_mode = TRUE\\)\\) ORDER BY id DESC LIMIT \\$2 OFFSET \\$3").
		WithArgs(requestType, 20, 0).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	logs, page, err := repo.ListWithFilters(context.Background(), pagination.PaginationParams{Page: 1, PageSize: 20}, filters)
	require.NoError(t, err)
	require.Empty(t, logs)
	require.NotNil(t, page)
	require.Equal(t, int64(0), page.Total)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageLogRepositoryListWithFiltersTotalCostThreshold(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageLogRepository{sql: db}
	threshold := 2.0
	filters := usagestats.UsageLogFilters{TotalCostGT: &threshold, ExactTotal: true}

	mock.ExpectQuery("SELECT COUNT\\(\\*\\) FROM usage_logs WHERE total_cost > \\$1").
		WithArgs(threshold).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(0)))
	mock.ExpectQuery("SELECT .* FROM usage_logs WHERE total_cost > \\$1 ORDER BY id DESC LIMIT \\$2 OFFSET \\$3").
		WithArgs(threshold, 20, 0).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	logs, _, err := repo.ListWithFilters(context.Background(), pagination.PaginationParams{Page: 1, PageSize: 20}, filters)
	require.NoError(t, err)
	require.Empty(t, logs)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageLogRepositoryListWithFiltersSessionIDPrefix(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageLogRepository{sql: db}

	filters := usagestats.UsageLogFilters{
		SessionID:  "sess-abc",
		ExactTotal: true,
	}

	mock.ExpectQuery(regexp.QuoteMeta("SELECT COUNT(*) FROM usage_logs WHERE session_id LIKE $1 ESCAPE '\\'")).
		WithArgs("sess-abc%").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(0)))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT "+usageLogSelectColumns+" FROM usage_logs WHERE session_id LIKE $1 ESCAPE '\\' ORDER BY id DESC LIMIT $2 OFFSET $3")).
		WithArgs("sess-abc%", 20, 0).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	logs, page, err := repo.ListWithFilters(context.Background(), pagination.PaginationParams{Page: 1, PageSize: 20}, filters)
	require.NoError(t, err)
	require.Empty(t, logs)
	require.NotNil(t, page)
	require.Equal(t, int64(0), page.Total)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageLogRepositoryListWithFiltersSessionIDFullUUIDExact(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageLogRepository{sql: db}

	sessionID := "00000000-0000-4000-8000-000000000007"
	filters := usagestats.UsageLogFilters{
		SessionID:  sessionID,
		ExactTotal: true,
	}

	mock.ExpectQuery("SELECT COUNT\\(\\*\\) FROM usage_logs WHERE session_id = \\$1").
		WithArgs(sessionID).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(0)))
	mock.ExpectQuery("SELECT .* FROM usage_logs WHERE session_id = \\$1 ORDER BY id DESC LIMIT \\$2 OFFSET \\$3").
		WithArgs(sessionID, 20, 0).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	logs, page, err := repo.ListWithFilters(context.Background(), pagination.PaginationParams{Page: 1, PageSize: 20}, filters)
	require.NoError(t, err)
	require.Empty(t, logs)
	require.NotNil(t, page)
	require.Equal(t, int64(0), page.Total)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageLogRepositoryGetUsageTrendWithFiltersRequestTypePriority(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageLogRepository{sql: db}

	start := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(24 * time.Hour)
	requestType := int16(service.RequestTypeStream)
	stream := true

	mock.ExpectQuery("AND \\(request_type = \\$3 OR \\(request_type = 0 AND stream = TRUE AND openai_ws_mode = FALSE\\)\\)").
		WithArgs(start, end, requestType).
		WillReturnRows(sqlmock.NewRows([]string{"date", "requests", "input_tokens", "output_tokens", "cache_creation_tokens", "cache_read_tokens", "total_tokens", "cost", "actual_cost"}))

	trend, err := repo.GetUsageTrendWithFilters(context.Background(), start, end, "day", 0, 0, 0, 0, "", &requestType, &stream, nil, "", "")
	require.NoError(t, err)
	require.Empty(t, trend)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageLogRepositoryGetModelStatsWithFiltersRequestTypePriority(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageLogRepository{sql: db}

	start := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(24 * time.Hour)
	requestType := int16(service.RequestTypeWSV2)
	stream := false

	mock.ExpectQuery("AND \\(request_type = \\$3 OR \\(request_type = 0 AND openai_ws_mode = TRUE\\)\\)").
		WithArgs(start, end, requestType).
		WillReturnRows(sqlmock.NewRows([]string{"model", "requests", "input_tokens", "output_tokens", "cache_creation_tokens", "cache_read_tokens", "total_tokens", "cost", "actual_cost"}))

	stats, err := repo.GetModelStatsWithFilters(context.Background(), start, end, 0, 0, 0, 0, &requestType, &stream, nil, "", "")
	require.NoError(t, err)
	require.Empty(t, stats)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageLogRepositoryGetStatsWithFiltersRequestTypePriority(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageLogRepository{sql: db}

	requestType := int16(service.RequestTypeSync)
	stream := true
	filters := usagestats.UsageLogFilters{
		RequestType: &requestType,
		Stream:      &stream,
	}

	mock.ExpectQuery("FROM usage_logs\\s+WHERE \\(request_type = \\$1 OR \\(request_type = 0 AND stream = FALSE AND openai_ws_mode = FALSE\\)\\)").
		WithArgs(requestType).
		WillReturnRows(sqlmock.NewRows([]string{
			"total_requests",
			"total_input_tokens",
			"total_output_tokens",
			"total_cache_creation_tokens",
			"total_cache_read_tokens",
			"total_cache_tokens",
			"total_cost",
			"total_actual_cost",
			"total_balance_cost", "total_subscription_cost", "total_unclassified_cost",
			"total_account_cost",
			"avg_duration_ms",
			"total_metered_cost",
			"subscription_revenue", "subscription_revenue_unpriced_cost",
		}).AddRow(int64(1), int64(2), int64(3), int64(1), int64(3), int64(4), 1.2, 1.0, 0.3, 0.6, 0.1, 1.2, 20.0, nil, 0.25, 0.2))

	stats, err := repo.GetStatsWithFilters(context.Background(), filters)
	require.NoError(t, err)
	require.Equal(t, 0.3, stats.TotalBalanceCost)
	require.Equal(t, 0.6, stats.TotalSubscriptionCost)
	require.Equal(t, 0.1, stats.TotalUnclassifiedCost)
	require.Equal(t, int64(1), stats.TotalRequests)
	require.Equal(t, int64(1), stats.TotalCacheCreationTokens)
	require.Equal(t, int64(3), stats.TotalCacheReadTokens)
	require.Equal(t, int64(9), stats.TotalTokens)
	// Account cost is returned without an account filter; no hosted rows → nil.
	require.NotNil(t, stats.TotalAccountCost)
	require.Equal(t, 1.2, *stats.TotalAccountCost)
	require.Nil(t, stats.TotalMeteredCost)
	require.Equal(t, 0.25, *stats.TotalSubscriptionRevenue)
	require.Equal(t, 0.2, *stats.SubscriptionRevenueUnpricedCost)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageLogRepositoryGetStatsWithFiltersSessionID(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageLogRepository{sql: db}

	filters := usagestats.UsageLogFilters{
		SessionID: "sess-stats",
	}

	mock.ExpectQuery("FROM usage_logs\\s+WHERE " + regexp.QuoteMeta("session_id LIKE $1 ESCAPE '\\'")).
		WithArgs("sess-stats%").
		WillReturnRows(sqlmock.NewRows([]string{
			"total_requests",
			"total_input_tokens",
			"total_output_tokens",
			"total_cache_creation_tokens",
			"total_cache_read_tokens",
			"total_cache_tokens",
			"total_cost",
			"total_actual_cost",
			"total_balance_cost", "total_subscription_cost", "total_unclassified_cost",
			"total_account_cost",
			"avg_duration_ms",
			"total_metered_cost",
			"subscription_revenue", "subscription_revenue_unpriced_cost",
		}).AddRow(int64(1), int64(2), int64(3), int64(1), int64(3), int64(4), 1.2, 1.0, 0.3, 0.6, 0.1, 0.9, 20.0, 0.25, 0.0, 0.0))

	stats, err := repo.GetStatsWithFilters(context.Background(), filters)
	require.NoError(t, err)
	require.Equal(t, 0.3, stats.TotalBalanceCost)
	require.Equal(t, 0.6, stats.TotalSubscriptionCost)
	require.Equal(t, 0.1, stats.TotalUnclassifiedCost)
	require.Equal(t, int64(1), stats.TotalRequests)
	require.Equal(t, int64(1), stats.TotalCacheCreationTokens)
	require.Equal(t, int64(3), stats.TotalCacheReadTokens)
	require.Equal(t, int64(9), stats.TotalTokens)
	require.NotNil(t, stats.TotalAccountCost)
	require.Equal(t, 0.9, *stats.TotalAccountCost)
	require.NotNil(t, stats.TotalMeteredCost)
	require.Equal(t, 0.25, *stats.TotalMeteredCost)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageLogRepositoryGetUserSpendingRanking(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageLogRepository{sql: db}

	start := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(24 * time.Hour)

	// User 3 is hosted: zero actual_cost, ranked by its standard cost.
	rows := sqlmock.NewRows([]string{"user_id", "email", "cost", "actual_cost", "requests", "hosted_requests", "tokens",
		"request_body_bytes_total", "request_body_bytes_avg", "request_body_bytes_max", "request_body_bytes_known_count",
		"subscription_revenue", "subscription_revenue_unpriced_cost",
		"total_cost", "total_actual_cost", "total_requests", "total_tokens",
		"total_subscription_revenue", "total_subscription_revenue_unpriced_cost",
		"balance_cost", "subscription_cost", "unclassified_cost",
		"total_balance_cost", "total_subscription_cost", "total_unclassified_cost"}).
		AddRow(int64(3), "gamma@example.com", 20.0, 0.0, int64(5), int64(5), int64(300), int64(0), nil, nil, int64(0), 0.0, 0.0, 50.0, 25.0, int64(30), int64(2600), 8.0, 2.5, 0.0, 0.0, 0.0, 10.0, 15.0, 0.0).
		AddRow(int64(2), "beta@example.com", 15.0, 12.5, int64(9), int64(0), int64(900), int64(3000), int64(1000), int64(2000), int64(3), 8.0, 0.0, 50.0, 25.0, int64(30), int64(2600), 8.0, 2.5, 0.0, 12.5, 0.0, 10.0, 15.0, 0.0).
		AddRow(int64(1), "alpha@example.com", 15.0, 12.5, int64(8), int64(0), int64(800), int64(0), int64(0), int64(0), int64(2), 0.0, 2.5, 50.0, 25.0, int64(30), int64(2600), 8.0, 2.5, 10.0, 2.5, 0.0, 10.0, 15.0, 0.0)

	mock.ExpectQuery(`(?s)WITH user_spend AS \(.*SUM\(u.total_cost\).*COUNT\(\*\) FILTER \(WHERE u.metered_cost IS NOT NULL\).*WHERE u.created_at >= \$1 AND u.created_at < \$2\s+GROUP BY.*SUM\(cost\) OVER \(\).*ORDER BY cost DESC, actual_cost DESC, tokens DESC, user_id ASC\s+LIMIT \$3`).
		WithArgs(start, end, 12).
		WillReturnRows(rows)

	got, err := repo.GetUserSpendingRanking(context.Background(), start, end, 12, usagestats.SpendingRankingSortCost)
	require.NoError(t, err)
	require.Equal(t, &usagestats.UserSpendingRankingResponse{
		Ranking: []usagestats.UserSpendingRankingItem{
			{UserID: 3, Email: "gamma@example.com", Cost: 20.0, ActualCost: 0, Requests: 5, HostedRequests: 5, Tokens: 300},
			{UserID: 2, Email: "beta@example.com", Cost: 15.0, ActualCost: 12.5, Requests: 9, Tokens: 900,
				RequestBodySizeStats:     usagestats.RequestBodySizeStats{RequestBodyBytesTotal: 3000, RequestBodyBytesAvg: int64Ptr(1000), RequestBodyBytesMax: int64Ptr(2000), RequestBodyBytesKnownCount: 3},
				SubscriptionRevenueStats: usagestats.SubscriptionRevenueStats{SubscriptionRevenue: 8.0, SubscriptionCost: 12.5}},
			// Known empty bodies: avg/max are 0, not NULL.
			{UserID: 1, Email: "alpha@example.com", Cost: 15.0, ActualCost: 12.5, Requests: 8, Tokens: 800,
				RequestBodySizeStats:     usagestats.RequestBodySizeStats{RequestBodyBytesAvg: int64Ptr(0), RequestBodyBytesMax: int64Ptr(0), RequestBodyBytesKnownCount: 2},
				SubscriptionRevenueStats: usagestats.SubscriptionRevenueStats{SubscriptionRevenueUnpricedCost: 2.5, BalanceCost: 10.0, SubscriptionCost: 2.5}},
		},
		TotalCost:       50.0,
		TotalActualCost: 25.0,
		TotalRequests:   30,
		TotalTokens:     2600,
		TotalSubscriptionRevenueStats: usagestats.TotalSubscriptionRevenueStats{
			TotalSubscriptionRevenue: 8.0, TotalSubscriptionRevenueUnpricedCost: 2.5,
			TotalBalanceCost: 10.0, TotalSubscriptionCost: 15.0,
		},
	}, got)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageLogRepositoryGetUserSpendingRankingSortByRequestBodyBytes(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageLogRepository{sql: db}
	start := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(24 * time.Hour)

	order := `request_body_bytes_total DESC, request_body_bytes_max DESC NULLS LAST, cost DESC, actual_cost DESC, tokens DESC, user_id ASC`
	mock.ExpectQuery(`(?s)WITH user_spend AS \(.*COALESCE\(SUM\(u.request_body_bytes\), 0\)::bigint AS request_body_bytes_total.*COUNT\(u.request_body_bytes\) AS request_body_bytes_known_count.*`+
		`ORDER BY `+order+`\s+LIMIT \$3.*FROM ranked\s+ORDER BY `+order+`\s*$`).
		WithArgs(start, end, 5).
		WillReturnRows(sqlmock.NewRows([]string{"user_id"}))
	_, err := repo.GetUserSpendingRanking(context.Background(), start, end, 5, usagestats.SpendingRankingSortRequestBodyBytes)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())

	_, err = repo.GetUserSpendingRanking(context.Background(), start, end, 5, usagestats.SpendingRankingSort("tokens"))
	require.Error(t, err)
}

func TestBuildRequestTypeFilterConditionLegacyFallback(t *testing.T) {
	tests := []struct {
		name      string
		request   int16
		wantWhere string
		wantArg   int16
	}{
		{
			name:      "sync_with_legacy_fallback",
			request:   int16(service.RequestTypeSync),
			wantWhere: "(request_type = $3 OR (request_type = 0 AND stream = FALSE AND openai_ws_mode = FALSE))",
			wantArg:   int16(service.RequestTypeSync),
		},
		{
			name:      "stream_with_legacy_fallback",
			request:   int16(service.RequestTypeStream),
			wantWhere: "(request_type = $3 OR (request_type = 0 AND stream = TRUE AND openai_ws_mode = FALSE))",
			wantArg:   int16(service.RequestTypeStream),
		},
		{
			name:      "ws_v2_with_legacy_fallback",
			request:   int16(service.RequestTypeWSV2),
			wantWhere: "(request_type = $3 OR (request_type = 0 AND openai_ws_mode = TRUE))",
			wantArg:   int16(service.RequestTypeWSV2),
		},
		{
			name:      "invalid_request_type_normalized_to_unknown",
			request:   int16(99),
			wantWhere: "request_type = $3",
			wantArg:   int16(service.RequestTypeUnknown),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			where, args := buildRequestTypeFilterCondition(3, tt.request)
			require.Equal(t, tt.wantWhere, where)
			require.Equal(t, []any{tt.wantArg}, args)
		})
	}
}

func TestBuildSessionIDFilterCondition(t *testing.T) {
	uuid := "00000000-0000-4000-8000-000000000007"
	condition, arg := buildSessionIDFilterCondition("session_id", 2, uuid)
	require.Equal(t, "session_id = $2", condition)
	require.Equal(t, uuid, arg)

	condition, arg = buildSessionIDFilterCondition("session_id", 3, `abc_def%ghi\jkl`)
	require.Equal(t, `session_id LIKE $3 ESCAPE '\'`, condition)
	require.Equal(t, `abc\_def\%ghi\\jkl%`, arg)
}

type usageLogScannerStub struct {
	values []any
}

func (s usageLogScannerStub) Scan(dest ...any) error {
	if len(dest) != len(s.values) {
		return fmt.Errorf("scan arg count mismatch: got %d want %d", len(dest), len(s.values))
	}
	for i := range dest {
		dv := reflect.ValueOf(dest[i])
		if dv.Kind() != reflect.Ptr {
			return fmt.Errorf("dest[%d] is not pointer", i)
		}
		dv.Elem().Set(reflect.ValueOf(s.values[i]))
	}
	return nil
}

func TestScanUsageLogRequestTypeAndLegacyFallback(t *testing.T) {
	t.Run("request_type_ws_v2_overrides_legacy", func(t *testing.T) {
		now := time.Now().UTC()
		log, err := scanUsageLog(usageLogScannerStub{values: []any{
			int64(1),  // id
			int64(10), // user_id
			int64(20), // api_key_id
			int64(30), // account_id
			sql.NullString{Valid: true, String: "req-1"},
			sql.NullString{},  // session_id
			"gpt-5",           // model
			sql.NullString{},  // upstream_model
			sql.NullInt64{},   // group_id
			sql.NullInt64{},   // subscription_id
			1,                 // input_tokens
			2,                 // output_tokens
			3,                 // cache_creation_tokens
			4,                 // cache_read_tokens
			5,                 // cache_creation_5m_tokens
			6,                 // cache_creation_1h_tokens
			0.1,               // input_cost
			0.2,               // output_cost
			0.3,               // cache_creation_cost
			0.35,              // cache_creation_5m_cost
			0.36,              // cache_creation_1h_cost
			0.4,               // cache_read_cost
			1.0,               // total_cost
			0.9,               // actual_cost
			1.0,               // rate_multiplier
			sql.NullFloat64{}, // account_rate_multiplier
			int16(service.BillingTypeBalance),
			int16(service.RequestTypeWSV2),
			false, // legacy stream
			false, // legacy openai ws
			sql.NullInt64{},
			sql.NullInt64{},
			sql.NullString{},
			sql.NullString{},
			0,
			sql.NullString{},
			sql.NullString{},
			sql.NullString{Valid: true, String: "priority"},
			sql.NullString{},
			sql.NullString{},
			sql.NullString{},
			false,
			now,
			1.0,               // model rate
			1.0,               // legacy account payg discount
			1.0,               // user payg discount
			[]byte(nil),       // historical pricing snapshot
			sql.NullFloat64{}, // historical metering snapshot
			[]byte(nil),       // smart switching trace
			sql.NullString{},  // stop_reason
			sql.NullInt16{},   // client_attestation
			[]byte(nil),       // client_entrypoint
			sql.NullInt64{},   // request_body_bytes
			sql.NullInt64{},   // account_owner_user_id
			sql.NullString{},  // market_pricing_mode
			sql.NullFloat64{}, // resale_rate
			sql.NullFloat64{}, // buyer_cost
			sql.NullInt64{},   // request_decoded_body_bytes
		}})
		require.NoError(t, err)
		require.NotNil(t, log.ServiceTier)
		require.Equal(t, "priority", *log.ServiceTier)
		require.Equal(t, service.RequestTypeWSV2, log.RequestType)
		require.Nil(t, log.RequestBodyBytes)
		require.True(t, log.Stream)
		require.True(t, log.OpenAIWSMode)
	})

	t.Run("request_type_unknown_falls_back_to_legacy", func(t *testing.T) {
		now := time.Now().UTC()
		log, err := scanUsageLog(usageLogScannerStub{values: []any{
			int64(2),
			int64(11),
			int64(21),
			int64(31),
			sql.NullString{Valid: true, String: "req-2"},
			sql.NullString{},
			"gpt-5",
			sql.NullString{},
			sql.NullInt64{},
			sql.NullInt64{},
			1, 2, 3, 4, 5, 6,
			0.1, 0.2, 0.3, 0.35, 0.36, 0.4, 1.0, 0.9,
			1.0,
			sql.NullFloat64{},
			int16(service.BillingTypeBalance),
			int16(service.RequestTypeUnknown),
			true,
			false,
			sql.NullInt64{},
			sql.NullInt64{},
			sql.NullString{},
			sql.NullString{},
			0,
			sql.NullString{},
			sql.NullString{},
			sql.NullString{Valid: true, String: "flex"},
			sql.NullString{},
			sql.NullString{},
			sql.NullString{},
			false,
			now,
			1.0,               // model rate
			1.0,               // legacy account payg discount
			1.0,               // user payg discount
			[]byte(nil),       // historical pricing snapshot
			sql.NullFloat64{}, // historical metering snapshot
			[]byte(nil),       // smart switching trace
			sql.NullString{},  // stop_reason
			sql.NullInt16{},   // client_attestation
			[]byte(nil),       // client_entrypoint
			sql.NullInt64{},   // request_body_bytes
			sql.NullInt64{},   // account_owner_user_id
			sql.NullString{},  // market_pricing_mode
			sql.NullFloat64{}, // resale_rate
			sql.NullFloat64{}, // buyer_cost
			sql.NullInt64{},   // request_decoded_body_bytes
		}})
		require.NoError(t, err)
		require.NotNil(t, log.ServiceTier)
		require.Equal(t, "flex", *log.ServiceTier)
		require.Equal(t, service.RequestTypeStream, log.RequestType)
		require.True(t, log.Stream)
		require.False(t, log.OpenAIWSMode)
	})

	t.Run("service_tier_is_scanned", func(t *testing.T) {
		now := time.Now().UTC()
		log, err := scanUsageLog(usageLogScannerStub{values: []any{
			int64(3),
			int64(12),
			int64(22),
			int64(32),
			sql.NullString{Valid: true, String: "req-3"},
			sql.NullString{},
			"gpt-5.4",
			sql.NullString{},
			sql.NullInt64{},
			sql.NullInt64{},
			1, 2, 3, 4, 5, 6,
			0.1, 0.2, 0.3, 0.35, 0.36, 0.4, 1.0, 0.9,
			1.0,
			sql.NullFloat64{},
			int16(service.BillingTypeBalance),
			int16(service.RequestTypeSync),
			false,
			false,
			sql.NullInt64{},
			sql.NullInt64{},
			sql.NullString{},
			sql.NullString{},
			0,
			sql.NullString{},
			sql.NullString{},
			sql.NullString{Valid: true, String: "priority"},
			sql.NullString{},
			sql.NullString{},
			sql.NullString{},
			false,
			now,
			1.0,               // model rate
			1.0,               // legacy account payg discount
			1.0,               // user payg discount
			[]byte(nil),       // historical pricing snapshot
			sql.NullFloat64{}, // historical metering snapshot
			[]byte(nil),       // smart switching trace
			sql.NullString{Valid: true, String: "refusal"}, // stop_reason
			sql.NullInt16{Valid: true, Int16: 5},           // client_attestation
			[]byte(`{"ua":"t3-code","body":"t3-code","body_status":"valid","reason":"ua_not_allowed","group_id":3,"policy":"observe"}`), // client_entrypoint
			sql.NullInt64{Valid: true, Int64: 0},       // request_body_bytes: genuinely empty body, not NULL
			sql.NullInt64{},                            // account_owner_user_id
			sql.NullString{Valid: true, String: "ask"}, // market_pricing_mode
			sql.NullFloat64{},                          // resale_rate
			sql.NullFloat64{},                          // buyer_cost
			sql.NullInt64{Valid: true, Int64: 4096},    // request_decoded_body_bytes
		}})
		require.NoError(t, err)
		require.NotNil(t, log.RequestDecodedBodyBytes)
		require.Equal(t, int64(4096), *log.RequestDecodedBodyBytes)
		require.NotNil(t, log.ServiceTier)
		require.Equal(t, "priority", *log.ServiceTier)
		require.NotNil(t, log.StopReason)
		require.Equal(t, "refusal", *log.StopReason)
		require.NotNil(t, log.ClientAttestation)
		require.Equal(t, int16(5), *log.ClientAttestation)
		require.NotNil(t, log.ClientEntrypoint)
		require.Equal(t, "t3-code", log.ClientEntrypoint.UA)
		require.Equal(t, int64(3), log.ClientEntrypoint.GroupID)
		require.NotNil(t, log.RequestBodyBytes)
		require.Equal(t, int64(0), *log.RequestBodyBytes)
		require.NotNil(t, log.MarketPricingMode)
		require.Equal(t, "ask", *log.MarketPricingMode)
	})

}

func TestPrepareUsageLogInsertBillingFactorDefaultsAndFreeRate(t *testing.T) {
	log := &service.UsageLog{RequestID: "billing-factors", RateMultiplier: 1}
	prepared := prepareUsageLogInsert(log)
	require.Len(t, prepared.args, len(usageLogInsertArgTypes))
	require.Equal(t, 1.0, prepared.args[42])
	require.Equal(t, 1.0, prepared.args[43])
	require.Equal(t, 1.0, prepared.args[44])

	zero := 0.0
	log.ModelRateMultiplier = &zero
	log.AccountPaygDiscountMultiplier = &zero
	log.UserPaygDiscountMultiplier = &zero
	prepared = prepareUsageLogInsert(log)
	require.Equal(t, 0.0, prepared.args[42])
	require.Equal(t, 0.0, prepared.args[43])
	require.Equal(t, 0.0, prepared.args[44])
}

func TestUsageTrendQuarterHourPreservesFilters(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageLogRepository{sql: db}
	start := time.Date(2026, 10, 18, 0, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	columns := []string{"date", "requests", "input_tokens", "output_tokens", "cache_creation_tokens", "cache_read_tokens", "total_tokens", "cost", "actual_cost"}
	expression := regexp.QuoteMeta(trendDateExpression("15m", "created_at"))
	mock.ExpectQuery(expression+`(?s).*user_id = \$3 AND api_key_id = \$4 AND account_id = \$5 AND group_id = \$6 AND model = \$7`).
		WithArgs(start, end, int64(1), int64(2), int64(3), int64(4), "model").
		WillReturnRows(sqlmock.NewRows(columns).AddRow("2026-10-18 00:15", 2, 10, 5, 10, 80, 105, 1, 1))
	rows, err := repo.GetUsageTrendWithFilters(context.Background(), start, end, "15m", 1, 2, 3, 4, "model", nil, nil, nil, "", "")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "2026-10-18 00:15", rows[0].Date)
	mock.ExpectQuery(expression+`(?s).*WHERE user_id = \$1`).WithArgs(int64(1), start, end).
		WillReturnRows(sqlmock.NewRows(columns))
	_, err = repo.GetUserUsageTrendByUserID(context.Background(), 1, start, end, "15m")
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
	require.False(t, shouldUsePreaggregatedTrend("15m", 0, 0, 0, 0, "", nil, nil, nil, "", ""))
	require.Equal(t, "TO_CHAR(created_at, 'YYYY-MM-DD')", trendDateExpression("'; DROP TABLE users; --", "created_at"))
}

// Classification uses the persisted type, not the nullable subscription relation.
func TestUsageStatsBillingBreakdownFilters(t *testing.T) {
	for _, billingType := range []int8{0, 1, 2} {
		t.Run(fmt.Sprint(billingType), func(t *testing.T) {
			db, mock := newSQLMock(t)
			repo := &usageLogRepository{sql: db}
			start := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
			end := start.Add(time.Hour)
			query := `(?s)SUM\(actual_cost\) FILTER \(WHERE billing_type = 0\).*SUM\(actual_cost\) FILTER \(WHERE billing_type = 1\).*SUM\(actual_cost\) FILTER \(WHERE billing_type IS NULL OR billing_type NOT IN \(0, 1\)\).*FROM usage_logs\s+WHERE user_id = \$1 AND api_key_id = \$2 AND billing_type = \$3 AND created_at >= \$4 AND created_at < \$5`
			buckets := []float64{0, 0, 0}
			buckets[billingType] = 2
			mock.ExpectQuery(query).WithArgs(int64(7), int64(8), int16(billingType), start, end).
				WillReturnRows(sqlmock.NewRows([]string{"requests", "input", "output", "write", "read", "cache", "base", "total", "balance", "subscription", "unclassified", "account", "duration", "metered", "revenue", "unpriced"}).AddRow(1, 0, 0, 0, 0, 0, 3, 2, buckets[0], buckets[1], buckets[2], 3, 10, nil, 0, 0))
			stats, err := repo.GetStatsWithFilters(context.Background(), usagestats.UsageLogFilters{UserID: 7, APIKeyID: 8, BillingType: &billingType, StartTime: &start, EndTime: &end})
			require.NoError(t, err)
			require.Equal(t, buckets[0], stats.TotalBalanceCost)
			require.Equal(t, buckets[1], stats.TotalSubscriptionCost)
			require.Equal(t, buckets[2], stats.TotalUnclassifiedCost)
			require.Equal(t, stats.TotalActualCost, stats.TotalBalanceCost+stats.TotalSubscriptionCost+stats.TotalUnclassifiedCost)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func int64Ptr(value int64) *int64 {
	return &value
}
