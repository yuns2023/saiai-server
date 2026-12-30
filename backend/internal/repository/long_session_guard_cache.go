package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

const (
	longSessionGuardTaintPrefix       = "saiai:long_session_guard:taint:"
	longSessionGuardTaintAlertPrefix  = "saiai:long_session_guard:taint_alerted:"
	longSessionGuardOriginPrefix      = "saiai:long_session_guard:origin:"
	longSessionGuardStatsHourPrefix   = "saiai:long_session_guard:stats:h:"
	longSessionGuardStatsDayPrefix    = "saiai:long_session_guard:stats:d:"
	longSessionGuardStatsHourTTL      = 48 * time.Hour
	longSessionGuardStatsDayTTL       = 35 * 24 * time.Hour
	longSessionGuardStatsHourBuckets  = 24
	longSessionGuardStatsDayBuckets   = 7
	longSessionGuardHourBucketLayout  = "2006010215"
	longSessionGuardDayBucketLayout   = "20060102"
)

type longSessionGuardCache struct {
	rdb *redis.Client
}

// NewLongSessionGuardCache creates a Redis-backed LongSessionGuardCache.
func NewLongSessionGuardCache(rdb *redis.Client) service.LongSessionGuardCache {
	return &longSessionGuardCache{rdb: rdb}
}

func longSessionGuardTaintKey(groupID int64, sessionHash string) string {
	return fmt.Sprintf("%s%d:%s", longSessionGuardTaintPrefix, groupID, sessionHash)
}

func longSessionGuardTaintAlertKey(groupID int64, sessionHash string) string {
	return fmt.Sprintf("%s%d:%s", longSessionGuardTaintAlertPrefix, groupID, sessionHash)
}

func longSessionGuardOriginKey(groupID int64, sessionHash string) string {
	return fmt.Sprintf("%s%d:%s", longSessionGuardOriginPrefix, groupID, sessionHash)
}

func longSessionGuardStatsHourKey(groupID int64, ts time.Time) string {
	return fmt.Sprintf("%s%d:%s", longSessionGuardStatsHourPrefix, groupID, ts.UTC().Format(longSessionGuardHourBucketLayout))
}

func longSessionGuardStatsDayKey(groupID int64, ts time.Time) string {
	return fmt.Sprintf("%s%d:%s", longSessionGuardStatsDayPrefix, groupID, ts.UTC().Format(longSessionGuardDayBucketLayout))
}

func (c *longSessionGuardCache) GetTaint(ctx context.Context, groupID int64, sessionHash string) (*service.LongSessionTaintRecord, error) {
	if c == nil || c.rdb == nil {
		return nil, nil
	}
	raw, err := c.rdb.Get(ctx, longSessionGuardTaintKey(groupID, sessionHash)).Result()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return nil, nil
		}
		return nil, err
	}
	var rec service.LongSessionTaintRecord
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return nil, err
	}
	return &rec, nil
}

func (c *longSessionGuardCache) SetTaint(ctx context.Context, groupID int64, sessionHash string, rec service.LongSessionTaintRecord, ttl time.Duration) error {
	if c == nil || c.rdb == nil {
		return nil
	}
	if ttl <= 0 {
		ttl = service.DefaultLongSessionTaintTTL
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return c.rdb.Set(ctx, longSessionGuardTaintKey(groupID, sessionHash), raw, ttl).Err()
}

func (c *longSessionGuardCache) AcquireTaintAlertDedupe(ctx context.Context, groupID int64, sessionHash string, ttl time.Duration) (bool, error) {
	if c == nil || c.rdb == nil {
		return false, nil
	}
	if ttl <= 0 {
		ttl = service.DefaultLongSessionTaintAlertDedupeTTL
	}
	return c.rdb.SetNX(ctx, longSessionGuardTaintAlertKey(groupID, sessionHash), "1", ttl).Result()
}

func (c *longSessionGuardCache) GetOriginAccountID(ctx context.Context, groupID int64, sessionHash string) (int64, error) {
	if c == nil || c.rdb == nil {
		return 0, nil
	}
	val, err := c.rdb.Get(ctx, longSessionGuardOriginKey(groupID, sessionHash)).Int64()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return 0, nil
		}
		return 0, err
	}
	return val, nil
}

func (c *longSessionGuardCache) SetOriginAccountID(ctx context.Context, groupID int64, sessionHash string, accountID int64, ttl time.Duration) error {
	if c == nil || c.rdb == nil || accountID <= 0 {
		return nil
	}
	if ttl <= 0 {
		ttl = service.DefaultLongSessionOriginTTL
	}
	return c.rdb.Set(ctx, longSessionGuardOriginKey(groupID, sessionHash), accountID, ttl).Err()
}

func (c *longSessionGuardCache) IncrementStat(ctx context.Context, groupID int64, metric string, now time.Time) error {
	if c == nil || c.rdb == nil || metric == "" {
		return nil
	}
	pipe := c.rdb.Pipeline()
	hourGlobal := longSessionGuardStatsHourKey(0, now)
	dayGlobal := longSessionGuardStatsDayKey(0, now)
	pipe.HIncrBy(ctx, hourGlobal, metric, 1)
	pipe.Expire(ctx, hourGlobal, longSessionGuardStatsHourTTL)
	pipe.HIncrBy(ctx, dayGlobal, metric, 1)
	pipe.Expire(ctx, dayGlobal, longSessionGuardStatsDayTTL)
	if groupID > 0 {
		hourGroup := longSessionGuardStatsHourKey(groupID, now)
		dayGroup := longSessionGuardStatsDayKey(groupID, now)
		pipe.HIncrBy(ctx, hourGroup, metric, 1)
		pipe.Expire(ctx, hourGroup, longSessionGuardStatsHourTTL)
		pipe.HIncrBy(ctx, dayGroup, metric, 1)
		pipe.Expire(ctx, dayGroup, longSessionGuardStatsDayTTL)
	}
	_, err := pipe.Exec(ctx)
	return err
}

func (c *longSessionGuardCache) GetStats(ctx context.Context, groupID int64, now time.Time) (service.LongSessionGuardWindowStats, service.LongSessionGuardWindowStats, error) {
	var w24h, w7d service.LongSessionGuardWindowStats
	if c == nil || c.rdb == nil {
		return w24h, w7d, nil
	}
	if groupID < 0 {
		groupID = 0
	}
	utcNow := now.UTC()
	pipe := c.rdb.Pipeline()
	hourCmds := make([]*redis.MapStringStringCmd, longSessionGuardStatsHourBuckets)
	for i := 0; i < longSessionGuardStatsHourBuckets; i++ {
		ts := utcNow.Add(-time.Duration(i) * time.Hour)
		hourCmds[i] = pipe.HGetAll(ctx, longSessionGuardStatsHourKey(groupID, ts))
	}
	dayCmds := make([]*redis.MapStringStringCmd, longSessionGuardStatsDayBuckets)
	for i := 0; i < longSessionGuardStatsDayBuckets; i++ {
		ts := utcNow.AddDate(0, 0, -i)
		dayCmds[i] = pipe.HGetAll(ctx, longSessionGuardStatsDayKey(groupID, ts))
	}
	if _, err := pipe.Exec(ctx); err != nil && !errors.Is(err, redis.Nil) {
		return w24h, w7d, err
	}
	for _, cmd := range hourCmds {
		accumulateLongSessionStats(&w24h, cmd.Val())
	}
	for _, cmd := range dayCmds {
		accumulateLongSessionStats(&w7d, cmd.Val())
	}
	return w24h, w7d, nil
}

func accumulateLongSessionStats(dst *service.LongSessionGuardWindowStats, fields map[string]string) {
	if dst == nil || len(fields) == 0 {
		return
	}
	if v, err := strconv.ParseInt(fields[service.LongSessionStatHotBlocked], 10, 64); err == nil {
		dst.HotBlocked += v
	}
	if v, err := strconv.ParseInt(fields[service.LongSessionStatTaintBlocked], 10, 64); err == nil {
		dst.TaintBlocked += v
	}
	if v, err := strconv.ParseInt(fields[service.LongSessionStatDeadOriginBlocked], 10, 64); err == nil {
		dst.DeadOriginBlocked += v
	}
	if v, err := strconv.ParseInt(fields[service.LongSessionStatSoftOriginHit], 10, 64); err == nil {
		dst.SoftOriginHit += v
	}
}
