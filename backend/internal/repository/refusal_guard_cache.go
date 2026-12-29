package repository

import (
	"context"
	"fmt"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

const (
	refusalGuardKeyPrefix      = "saiai:refusal_guard:key:"
	refusalGuardAlertedPrefix  = "saiai:refusal_guard:alerted:"
	refusalGuardCooldownPrefix = "saiai:refusal_guard:cooldown:"
)

var refusalGuardRecordScript = redis.NewScript(`
local key = KEYS[1]
local now = tonumber(ARGV[1])
local cutoff = tonumber(ARGV[2])
local member = ARGV[3]
local ttl_ms = tonumber(ARGV[4])
redis.call('ZREMRANGEBYSCORE', key, '-inf', cutoff)
redis.call('ZADD', key, now, member)
local count = redis.call('ZCARD', key)
redis.call('PEXPIRE', key, ttl_ms)
return count
`)

var refusalGuardEvaluateScript = redis.NewScript(`
local zkey = KEYS[1]
local ckey = KEYS[2]
local cutoff = tonumber(ARGV[1])
local ttl = redis.call('TTL', ckey)
redis.call('ZREMRANGEBYSCORE', zkey, '-inf', cutoff)
local count = redis.call('ZCARD', zkey)
if ttl < 0 then
	ttl = 0
end
return {count, ttl}
`)

type refusalGuardCache struct {
	rdb *redis.Client
}

// NewRefusalGuardCache creates a Redis-backed RefusalGuardCache.
func NewRefusalGuardCache(rdb *redis.Client) service.RefusalGuardCache {
	return &refusalGuardCache{rdb: rdb}
}

func refusalGuardZSetKey(apiKeyID int64) string {
	return fmt.Sprintf("%s%d", refusalGuardKeyPrefix, apiKeyID)
}

func refusalGuardAlertedKey(apiKeyID int64) string {
	return fmt.Sprintf("%s%d", refusalGuardAlertedPrefix, apiKeyID)
}

func refusalGuardCooldownKey(apiKeyID int64) string {
	return fmt.Sprintf("%s%d", refusalGuardCooldownPrefix, apiKeyID)
}

func (c *refusalGuardCache) RecordRefusal(ctx context.Context, apiKeyID int64, nowUnixMs int64, window time.Duration, member string) (int64, error) {
	if c == nil || c.rdb == nil {
		return 0, nil
	}
	windowMs := window.Milliseconds()
	if windowMs <= 0 {
		windowMs = int64((10 * time.Minute).Milliseconds())
	}
	cutoff := nowUnixMs - windowMs
	// Keep slightly longer than the window so concurrent evaluations stay consistent.
	ttlMs := windowMs + 60_000
	return refusalGuardRecordScript.Run(ctx, c.rdb, []string{refusalGuardZSetKey(apiKeyID)}, nowUnixMs, cutoff, member, ttlMs).Int64()
}

func (c *refusalGuardCache) AcquireAlertDedupe(ctx context.Context, apiKeyID int64, ttl time.Duration) (bool, error) {
	if c == nil || c.rdb == nil {
		return false, nil
	}
	if ttl <= 0 {
		ttl = 30 * time.Minute
	}
	return c.rdb.SetNX(ctx, refusalGuardAlertedKey(apiKeyID), "1", ttl).Result()
}

func (c *refusalGuardCache) SetCooldown(ctx context.Context, apiKeyID int64, ttl time.Duration) error {
	if c == nil || c.rdb == nil {
		return nil
	}
	if ttl <= 0 {
		ttl = 10 * time.Minute
	}
	return c.rdb.Set(ctx, refusalGuardCooldownKey(apiKeyID), "1", ttl).Err()
}

func (c *refusalGuardCache) Evaluate(ctx context.Context, apiKeyID int64, nowUnixMs int64, window time.Duration) (int64, int64, error) {
	if c == nil || c.rdb == nil {
		return 0, 0, nil
	}
	windowMs := window.Milliseconds()
	if windowMs <= 0 {
		windowMs = int64((10 * time.Minute).Milliseconds())
	}
	cutoff := nowUnixMs - windowMs
	vals, err := refusalGuardEvaluateScript.Run(ctx, c.rdb, []string{refusalGuardZSetKey(apiKeyID), refusalGuardCooldownKey(apiKeyID)}, cutoff).Int64Slice()
	if err != nil {
		return 0, 0, err
	}
	if len(vals) < 2 {
		return 0, 0, nil
	}
	return vals[0], vals[1], nil
}
