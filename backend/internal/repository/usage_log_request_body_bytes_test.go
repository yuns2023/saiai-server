//go:build unit

package repository

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestUsageLogRequestBodyBytesInAllInsertPaths(t *testing.T) {
	size := int64(12345)
	log := &service.UsageLog{RequestID: "body-bytes", APIKeyID: 2, RequestBodyBytes: &size}
	prepared := prepareUsageLogInsert(log)
	require.Len(t, prepared.args, len(usageLogInsertArgTypes))
	// request_body_bytes is followed by market_pricing_mode.
	last := len(usageLogInsertArgTypes) - 6
	require.Equal(t, "bigint", usageLogInsertArgTypes[last])
	want := sql.NullInt64{Int64: 12345, Valid: true}
	require.Equal(t, want, prepared.args[last])

	// NULL (unknown) and 0 (empty body) must stay distinct.
	require.Equal(t, sql.NullInt64{}, prepareUsageLogInsert(&service.UsageLog{RequestID: "none", APIKeyID: 2}).args[last])
	zero := int64(0)
	require.Equal(t, sql.NullInt64{Int64: 0, Valid: true}, prepareUsageLogInsert(&service.UsageLog{RequestID: "zero", APIKeyID: 2, RequestBodyBytes: &zero}).args[last])

	key := usageLogBatchKey(log.RequestID, log.APIKeyID)
	batchQuery, batchArgs := buildUsageLogBatchInsertQuery([]string{key}, map[string]usageLogInsertPrepared{key: prepared})
	// input CTE column list, INSERT column list and SELECT ... FROM input.
	require.Equal(t, 3, strings.Count(batchQuery, "request_body_bytes"))
	require.Contains(t, batchQuery, "::bigint")
	require.Equal(t, want, batchArgs[len(batchArgs)-6])

	bestEffortQuery, bestEffortArgs := buildUsageLogBestEffortInsertQuery([]usageLogInsertPrepared{prepared})
	require.Equal(t, 3, strings.Count(bestEffortQuery, "request_body_bytes"))
	require.Equal(t, want, bestEffortArgs[len(bestEffortArgs)-6])

	require.Equal(t, 1, strings.Count(usageLogSelectColumns, "request_body_bytes"))
	require.True(t, strings.HasSuffix(usageLogSelectColumns, ", request_body_bytes, account_owner_user_id, market_pricing_mode, resale_rate, buyer_cost, request_decoded_body_bytes"))
}

// usage_logs.request_decoded_body_bytes is the last insert argument (bigint)
// on every insert path, NULL when unknown, and is read back by the scanner.
func TestUsageLogRequestDecodedBodyBytesInAllInsertPaths(t *testing.T) {
	size := int64(98765)
	log := &service.UsageLog{RequestID: "decoded-bytes", APIKeyID: 2, RequestDecodedBodyBytes: &size}
	prepared := prepareUsageLogInsert(log)
	require.Len(t, prepared.args, len(usageLogInsertArgTypes))
	last := len(usageLogInsertArgTypes) - 1
	require.Equal(t, "bigint", usageLogInsertArgTypes[last])
	want := sql.NullInt64{Int64: 98765, Valid: true}
	require.Equal(t, want, prepared.args[last])
	require.Equal(t, sql.NullInt64{}, prepareUsageLogInsert(&service.UsageLog{RequestID: "none", APIKeyID: 2}).args[last])

	key := usageLogBatchKey(log.RequestID, log.APIKeyID)
	batchQuery, batchArgs := buildUsageLogBatchInsertQuery([]string{key}, map[string]usageLogInsertPrepared{key: prepared})
	require.Equal(t, 3, strings.Count(batchQuery, "request_decoded_body_bytes"), "input CTE, INSERT column list, SELECT")
	require.Equal(t, want, batchArgs[len(batchArgs)-1])
	bestEffortQuery, bestEffortArgs := buildUsageLogBestEffortInsertQuery([]usageLogInsertPrepared{prepared})
	require.Equal(t, 3, strings.Count(bestEffortQuery, "request_decoded_body_bytes"))
	require.Equal(t, want, bestEffortArgs[len(bestEffortArgs)-1])
	require.Equal(t, 1, strings.Count(usageLogSelectColumns, "request_decoded_body_bytes"))
	require.True(t, strings.HasSuffix(usageLogSelectColumns, ", buyer_cost, request_decoded_body_bytes"))
}
