//go:build unit

package repository

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

// usage_logs.market_pricing_mode ("ask" / "fixed" / NULL) is written by
// every insert path (single, batch, best effort, fallback) and read back.
func TestUsageLogMarketPricingModeInAllInsertPaths(t *testing.T) {
	ask := service.MarketPricingAsk
	log := &service.UsageLog{RequestID: "market-mode", APIKeyID: 2, MarketPricingMode: &ask}
	prepared := prepareUsageLogInsert(log)
	require.Len(t, prepared.args, len(usageLogInsertArgTypes))
	last := len(usageLogInsertArgTypes) - 5
	require.Equal(t, "text", usageLogInsertArgTypes[last])
	want := sql.NullString{String: "ask", Valid: true}
	require.Equal(t, want, prepared.args[last])
	require.Equal(t, sql.NullString{}, prepareUsageLogInsert(&service.UsageLog{RequestID: "plain", APIKeyID: 2}).args[last], "non-market rows: NULL")

	key := usageLogBatchKey(log.RequestID, log.APIKeyID)
	batchQuery, batchArgs := buildUsageLogBatchInsertQuery([]string{key}, map[string]usageLogInsertPrepared{key: prepared})
	require.Equal(t, 3, strings.Count(batchQuery, "market_pricing_mode"), "input CTE, INSERT column list, SELECT")
	require.Equal(t, want, batchArgs[len(batchArgs)-5])
	bestEffortQuery, bestEffortArgs := buildUsageLogBestEffortInsertQuery([]usageLogInsertPrepared{prepared})
	require.Equal(t, 3, strings.Count(bestEffortQuery, "market_pricing_mode"))
	require.Equal(t, want, bestEffortArgs[len(bestEffortArgs)-5])
	require.Equal(t, 1, strings.Count(usageLogSelectColumns, "market_pricing_mode"))
	require.True(t, strings.HasSuffix(usageLogSelectColumns, ", market_pricing_mode, resale_rate, buyer_cost, request_decoded_body_bytes"))
}
