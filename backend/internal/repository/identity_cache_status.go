package repository

import (
	"context"
	"errors"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

var _ service.StatusDeviceRoomReader = (*identityCache)(nil)

// NewStatusDeviceRoomReader is the read-only device registry view of the
// status page (same keys as the identity cache).
func NewStatusDeviceRoomReader(rdb *redis.Client) service.StatusDeviceRoomReader {
	return &identityCache{rdb: rdb}
}

// ReadStatusDeviceRoom answers, for the public status page, whether each
// account's device registry would admit a new device now — the new-device
// branch of GetOrCreateCarpoolDeviceMarket (total recorded devices < limit;
// with a cycle budget of Admissions > 0, the budget's generation matches and
// Used < Quota, see readCarpoolAdmissionBudget) — with reads only: one
// MULTI/EXEC per batch (HLEN + GET of each account read in one atomic step),
// no WATCH, no write, no overflow record.
//
// A missing hash is zero devices and a missing budget a fresh cycle (known);
// a failed command, a timeout or a budget that does not decode is unknown,
// never zero.
func (c *identityCache) ReadStatusDeviceRoom(ctx context.Context, queries []service.StatusDeviceRoomQuery) []service.StatusDeviceRoom {
	out := make([]service.StatusDeviceRoom, len(queries))
	if len(queries) == 0 {
		return out
	}
	type pending struct {
		count  *redis.IntCmd
		budget *redis.StringCmd
	}
	cmds := make([]pending, len(queries))
	_, err := c.rdb.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		for i, q := range queries {
			cmds[i].count = pipe.HLen(ctx, carpoolRecordedKey(q.AccountID))
			if statusUsesBudget(q.Policy) {
				cmds[i].budget = pipe.Get(ctx, carpoolAdmissionBudgetKey(q.AccountID))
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
	}
	return out
}

func statusUsesBudget(policy *service.CarpoolAdmissionPolicy) bool {
	return policy != nil && policy.Admissions > 0
}

func statusDeviceRoomFromReplies(q service.StatusDeviceRoomQuery, count *redis.IntCmd, budgetCmd *redis.StringCmd) service.StatusDeviceRoom {
	unknown := service.StatusDeviceRoom{}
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
	if err != nil && !errors.Is(err, redis.Nil) {
		return unknown
	}
	if n >= int64(q.Limit) {
		return service.StatusDeviceRoom{Known: true, Room: false}
	}
	if !statusUsesBudget(q.Policy) {
		return service.StatusDeviceRoom{Known: true, Room: true}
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
	room := budget.Generation == q.Policy.Generation && budget.Used < budget.Quota
	return service.StatusDeviceRoom{Known: true, Room: room}
}
