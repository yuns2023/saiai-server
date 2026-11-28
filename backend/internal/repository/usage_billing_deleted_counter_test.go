//go:build unit

package repository

import (
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestDeletedCounterWarnDueOncePerInterval(t *testing.T) {
	previous := deletedCounterLastWarn.Load()
	t.Cleanup(func() { deletedCounterLastWarn.Store(previous) })
	deletedCounterLastWarn.Store(0)

	start := int64(1)
	require.True(t, deletedCounterWarnDue(start), "first skip of the process logs")
	require.False(t, deletedCounterWarnDue(start))
	require.False(t, deletedCounterWarnDue(start+int64(deletedCounterWarnInterval)-1))
	require.True(t, deletedCounterWarnDue(start+int64(deletedCounterWarnInterval)))
	require.False(t, deletedCounterWarnDue(start+int64(deletedCounterWarnInterval)+int64(time.Minute)))
}

func TestReportDeletedCounterSkipsCountsEverySkip(t *testing.T) {
	previous := deletedCounterLastWarn.Load()
	t.Cleanup(func() { deletedCounterLastWarn.Store(previous) })
	// Within the WARN interval: logging is suppressed, counting is not.
	deletedCounterLastWarn.Store(time.Now().UnixNano())

	before := service.GetUsageSettlementMetricsSnapshot().DeletedCounterSkips
	cmd := &service.UsageBillingCommand{RequestID: "deleted-counter", APIKeyID: 7, UserID: 3}
	reportDeletedCounterSkips(cmd, nil)
	require.Equal(t, before, service.GetUsageSettlementMetricsSnapshot().DeletedCounterSkips)
	reportDeletedCounterSkips(cmd, []deletedCounterSkip{
		{counter: deletedCounterAPIKeyQuota, targetID: 7},
		{counter: deletedCounterAPIKeyRateLimit, targetID: 7},
	})
	require.Equal(t, before+2, service.GetUsageSettlementMetricsSnapshot().DeletedCounterSkips)
}
