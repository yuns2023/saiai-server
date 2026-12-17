//go:build unit

package repository

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

// usage_logs.device_hash is written by every insert path (single, batch,
// best effort, fallback): the second-to-last argument, text, SQL NULL when absent.
func TestUsageLogDeviceHashInAllInsertPaths(t *testing.T) {
	hash := strings.Repeat("ab", 32)
	log := &service.UsageLog{RequestID: "device-hash", APIKeyID: 2, DeviceHash: &hash}
	prepared := prepareUsageLogInsert(log)
	require.Len(t, prepared.args, len(usageLogInsertArgTypes))
	last := len(usageLogInsertArgTypes) - 2
	require.Equal(t, "text", usageLogInsertArgTypes[last])
	want := sql.NullString{String: hash, Valid: true}
	require.Equal(t, want, prepared.args[last])
	empty := ""
	require.Equal(t, sql.NullString{}, prepareUsageLogInsert(&service.UsageLog{RequestID: "none", APIKeyID: 2}).args[last], "no device id: NULL")
	require.Equal(t, sql.NullString{}, prepareUsageLogInsert(&service.UsageLog{RequestID: "empty", APIKeyID: 2, DeviceHash: &empty}).args[last], "never an empty string")

	key := usageLogBatchKey(log.RequestID, log.APIKeyID)
	batchQuery, batchArgs := buildUsageLogBatchInsertQuery([]string{key}, map[string]usageLogInsertPrepared{key: prepared})
	require.Equal(t, 3, strings.Count(batchQuery, "device_hash"), "input CTE, INSERT column list, SELECT")
	require.Equal(t, want, batchArgs[len(batchArgs)-2])
	bestEffortQuery, bestEffortArgs := buildUsageLogBestEffortInsertQuery([]usageLogInsertPrepared{prepared})
	require.Equal(t, 3, strings.Count(bestEffortQuery, "device_hash"))
	require.Equal(t, want, bestEffortArgs[len(bestEffortArgs)-2])
	// Never read back into any DTO.
	require.NotContains(t, usageLogSelectColumns, "device_hash")
}

// ops_error_logs.device_hash: the last insert argument, NULL when absent.
func TestOpsErrorLogDeviceHashArg(t *testing.T) {
	hash := strings.Repeat("cd", 32)
	args := opsInsertErrorLogArgs(&service.OpsInsertErrorLogInput{DeviceHash: &hash})
	require.Equal(t, sql.NullString{String: hash, Valid: true}, args[len(args)-1])
	require.Equal(t, 40, len(args))
	require.Contains(t, insertOpsErrorLogSQL, "device_hash")
	require.Contains(t, insertOpsErrorLogSQL, "$40")
	args = opsInsertErrorLogArgs(&service.OpsInsertErrorLogInput{})
	require.Equal(t, sql.NullString{}, args[len(args)-1])
}
