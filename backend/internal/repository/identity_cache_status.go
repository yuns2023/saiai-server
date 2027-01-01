package repository

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

var _ service.StatusDeviceRoomReader = (*identityCache)(nil)

// NewStatusDeviceRoomReader is the read-only device registry view of the
// status page (same keys as the identity cache and the concurrency cache;
// the slot TTL is the concurrency cache's, from the same setting).
func NewStatusDeviceRoomReader(rdb *redis.Client, cfg *config.Config) service.StatusDeviceRoomReader {
	minutes := 0
	if cfg != nil {
		minutes = cfg.Gateway.ConcurrencySlotTTLMinutes
	}
	return &identityCache{rdb: rdb, statusSlotTTLSeconds: concurrencySlotTTLSeconds(minutes)}
}

// statusLeaseFloor is the exclusive ZCOUNT lower bound of the live leases at
// Redis time now: acquireBuyerScript trims scores <= now - ttl, so a lease is
// live iff its score > now - ttl.
func statusLeaseFloor(nowUnix int64, ttlSeconds int) string {
	return "(" + strconv.FormatInt(nowUnix-int64(ttlSeconds), 10)
}

// ReadStatusDeviceRoom answers, for the public status page, whether each
// account's device registry would admit a new device now — the new-device
// branch of GetOrCreateCarpoolDeviceMarket (total recorded devices < limit;
// with a cycle budget of Admissions > 0, the budget's generation matches and
// Used < Quota, see readCarpoolAdmissionBudget) — with reads only: one
// MULTI/EXEC per batch (HLEN + GET of each account read in one atomic step),
// no WATCH, no write, no overflow record. On request it also reads the
// current-minute RPM counter and the cached window cost, and always the
// account's live total and buyer concurrency leases (ZCOUNT above the TTL
// floor at Redis TIME, no trimming), read-only.
//
// A missing hash is zero devices and a missing budget a fresh cycle (known);
// a failed command, a timeout or a budget that does not decode is unknown,
// never zero.
func (c *identityCache) ReadStatusDeviceRoom(ctx context.Context, queries []service.StatusDeviceRoomQuery) []service.StatusDeviceRoom {
	out := make([]service.StatusDeviceRoom, len(queries))
	if len(queries) == 0 {
		return out
	}
	// RPM counters are keyed by the Redis server's minute (RPMCacheImpl) and
	// leases are live by the Redis server's clock (acquireBuyerScript): one
	// TIME for the batch; without it the RPM values and lease counts are
	// unknown.
	nowUnix, haveTime := int64(0), false
	if t, err := c.rdb.Time(ctx).Result(); err == nil {
		nowUnix, haveTime = t.Unix(), true
	}
	minute := nowUnix / 60
	ttl := c.statusSlotTTLSeconds
	if ttl <= 0 {
		ttl = concurrencySlotTTLSeconds(0)
	}
	type pending struct {
		count    *redis.IntCmd
		budget   *redis.StringCmd
		rpm      *redis.StringCmd
		cost     *redis.StringCmd
		sessions *redis.IntCmd
		total    *redis.IntCmd
		buyer    *redis.IntCmd
	}
	// TIME may have used up the caller's budget: start nothing after it.
	if ctx.Err() != nil {
		return out
	}
	cmds := make([]pending, len(queries))
	_, err := c.rdb.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		for i, q := range queries {
			if !q.NoDeviceRegistry {
				cmds[i].count = pipe.HLen(ctx, carpoolRecordedKey(q.AccountID))
			}
			if !q.NoDeviceRegistry && statusUsesBudget(q.Policy) {
				cmds[i].budget = pipe.Get(ctx, carpoolAdmissionBudgetKey(q.AccountID))
			}
			if q.RPMNeeded && haveTime {
				cmds[i].rpm = pipe.Get(ctx, fmt.Sprintf("%s%d:%d", rpmKeyPrefix, q.AccountID, minute))
			}
			if haveTime {
				// Live leases only, counted without trimming (the
				// acquire script's ZREMRANGEBYSCORE is a write).
				floor := statusLeaseFloor(nowUnix, ttl)
				cmds[i].total = pipe.ZCount(ctx, accountSlotKey(q.AccountID), floor, "+inf")
				cmds[i].buyer = pipe.ZCount(ctx, accountBuyerSlotKey(q.AccountID), floor, "+inf")
				if q.SessionLimitMax > 0 {
					idleSec := q.SessionIdleTimeoutSeconds
					if idleSec <= 0 {
						idleSec = 5 * 60
					}
					sessionFloor := statusLeaseFloor(nowUnix, idleSec)
					cmds[i].sessions = pipe.ZCount(ctx, fmt.Sprintf("%s%d", sessionLimitKeyPrefix, q.AccountID), sessionFloor, "+inf")
				}
			}
			if q.WindowCostNeeded {
				cmds[i].cost = pipe.Get(ctx, windowCostKey(q.AccountID))
			}
		}
		return nil
	})
	// A transport failure (dial, timeout, cancelled context) can leave the
	// commands without their own error and a zero value: everything is
	// unknown. A server reply error (redis.Nil for a missing budget,
	// WRONGTYPE...) is judged per command.
	var replyErr redis.Error
	if err != nil && !errors.As(err, &replyErr) {
		return out
	}
	for i, q := range queries {
		out[i] = statusDeviceRoomFromReplies(q, cmds[i].count, cmds[i].budget)
		if q.RPMNeeded && cmds[i].rpm != nil {
			out[i].RPM, out[i].RPMKnown = statusIntReply(cmds[i].rpm)
		}
		if q.WindowCostNeeded && cmds[i].cost != nil {
			out[i].WindowCost, out[i].WindowCostHit, out[i].WindowCostKnown = statusFloatReply(cmds[i].cost)
		}
		if q.SessionLimitMax > 0 {
			out[i].Sessions, out[i].SessionsKnown = statusCountReply(cmds[i].sessions)
		}
		out[i].Leases, out[i].BuyerLeases, out[i].LeasesKnown = statusLeaseReplies(cmds[i].total, cmds[i].buyer)
	}
	return out
}

// statusCountReply: one live ZSET count; a missing key is 0 (known), a failed
// or unsent command is unknown.
func statusCountReply(cmd *redis.IntCmd) (int, bool) {
	if cmd == nil {
		return 0, false
	}
	n, err := cmd.Result()
	if err != nil {
		return 0, false
	}
	return int(n), true
}

// statusLeaseReplies: the live total and buyer lease counts; a missing set is
// 0 (known), a failed or unsent command unknown.
func statusLeaseReplies(total, buyer *redis.IntCmd) (int, int, bool) {
	if total == nil || buyer == nil {
		return 0, 0, false
	}
	t, err := total.Result()
	if err != nil {
		return 0, 0, false
	}
	b, err := buyer.Result()
	if err != nil {
		return 0, 0, false
	}
	return int(t), int(b), true
}

// statusIntReply: a missing counter is 0 (known); a failed or non-integer
// reply is unknown (the RPM cache's batch read maps those to 0).
func statusIntReply(cmd *redis.StringCmd) (int, bool) {
	raw, err := cmd.Result()
	if errors.Is(err, redis.Nil) {
		return 0, true
	}
	if err != nil {
		return 0, false
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

// statusFloatReply: (value, hit, known); a missing key is a known miss.
func statusFloatReply(cmd *redis.StringCmd) (float64, bool, bool) {
	raw, err := cmd.Result()
	if errors.Is(err, redis.Nil) {
		return 0, false, true
	}
	if err != nil {
		return 0, false, false
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0, false, false
	}
	return v, true, true
}

func statusUsesBudget(policy *service.CarpoolAdmissionPolicy) bool {
	return policy != nil && policy.Admissions > 0
}

func statusDeviceRoomFromReplies(q service.StatusDeviceRoomQuery, count *redis.IntCmd, budgetCmd *redis.StringCmd) service.StatusDeviceRoom {
	unknown := service.StatusDeviceRoom{}
	if q.NoDeviceRegistry {
		// No device registry (platform relay): nothing to read, room known.
		return service.StatusDeviceRoom{Known: true, Room: true}
	}
	// Same order as the admission: no limit is full, an invalid policy is
	// an admission error (unknown), not "full".
	if q.Limit <= 0 {
		return service.StatusDeviceRoom{Known: true, Room: false}
	}
	if q.Policy != nil && (q.Policy.Generation == "" || q.Policy.Admissions < 0) {
		return unknown
	}
	if count == nil {
		return unknown
	}
	n, err := count.Result()
	if err != nil {
		return unknown
	}
	if !statusUsesBudget(q.Policy) || n >= int64(q.Limit) {
		return service.StatusDeviceRoom{Known: true, Room: carpoolMarketNewDeviceFits(n, q.Limit, nil, q.Policy)}
	}
	if budgetCmd == nil {
		return unknown
	}
	raw, err := budgetCmd.Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		return unknown
	}
	budget, err := carpoolAdmissionBudgetFromRaw(raw, err == nil, *q.Policy)
	if err != nil {
		return unknown
	}
	return service.StatusDeviceRoom{Known: true, Room: carpoolMarketNewDeviceFits(n, q.Limit, budget, q.Policy)}
}
