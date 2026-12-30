//go:build unit

package repository

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestLongSessionGuardCacheNilClientAndKeys(t *testing.T) {
	ctx := context.Background()
	c := NewLongSessionGuardCache(nil)
	now := time.Date(2026, 12, 30, 8, 15, 0, 0, time.UTC)

	rec, err := c.GetTaint(ctx, 1, "sess-hash")
	require.NoError(t, err)
	require.Nil(t, rec)

	require.NoError(t, c.SetTaint(ctx, 1, "sess-hash", service.LongSessionTaintRecord{Reason: "upstream_403"}, time.Hour))

	acquired, err := c.AcquireTaintAlertDedupe(ctx, 1, "sess-hash", time.Hour)
	require.NoError(t, err)
	require.False(t, acquired)

	originID, err := c.GetOriginAccountID(ctx, 1, "sess-hash")
	require.NoError(t, err)
	require.Equal(t, int64(0), originID)

	require.NoError(t, c.SetOriginAccountID(ctx, 1, "sess-hash", 42, time.Hour))
	require.NoError(t, c.IncrementStat(ctx, 1, service.LongSessionStatHotBlocked, now))

	w24h, w7d, err := c.GetStats(ctx, 1, now)
	require.NoError(t, err)
	require.Equal(t, service.LongSessionGuardWindowStats{}, w24h)
	require.Equal(t, service.LongSessionGuardWindowStats{}, w7d)

	require.Equal(t, "saiai:long_session_guard:taint:7:abc", longSessionGuardTaintKey(7, "abc"))
	require.Equal(t, "saiai:long_session_guard:taint_alerted:7:abc", longSessionGuardTaintAlertKey(7, "abc"))
	require.Equal(t, "saiai:long_session_guard:origin:7:abc", longSessionGuardOriginKey(7, "abc"))
	require.Equal(t, "saiai:long_session_guard:stats:h:7:2026123008", longSessionGuardStatsHourKey(7, now))
	require.Equal(t, "saiai:long_session_guard:stats:d:7:20261230", longSessionGuardStatsDayKey(7, now))
}

func TestAccumulateLongSessionStats(t *testing.T) {
	var dst service.LongSessionGuardWindowStats
	accumulateLongSessionStats(&dst, map[string]string{
		service.LongSessionStatHotBlocked:        "3",
		service.LongSessionStatTaintBlocked:      "2",
		service.LongSessionStatDeadOriginBlocked: "5",
		service.LongSessionStatSoftOriginHit:     "11",
	})
	accumulateLongSessionStats(&dst, map[string]string{
		service.LongSessionStatHotBlocked:        "1",
		service.LongSessionStatDeadOriginBlocked: "bad",
		service.LongSessionStatSoftOriginHit:     "4",
	})
	require.Equal(t, int64(4), dst.HotBlocked)
	require.Equal(t, int64(2), dst.TaintBlocked)
	require.Equal(t, int64(5), dst.DeadOriginBlocked)
	require.Equal(t, int64(15), dst.SoftOriginHit)
}
