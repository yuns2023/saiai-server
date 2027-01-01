//go:build unit

package repository

import (
	"errors"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

// The status page's read-only registry view and the market device admission
// decide a new device with the same predicate (carpoolMarketNewDeviceFits) on
// the same budget reading (carpoolAdmissionBudgetFromRaw). This feeds both
// the same stored state and compares.
func TestStatusDeviceRoomMatchesMarketAdmission(t *testing.T) {
	policy := func(gen string, admissions int) *service.CarpoolAdmissionPolicy {
		return &service.CarpoolAdmissionPolicy{Generation: gen, Admissions: admissions}
	}
	cases := []struct {
		name   string
		count  int64
		limit  int
		policy *service.CarpoolAdmissionPolicy
		raw    *string // stored budget (nil = no key)
		want   bool
	}{
		{name: "room, no budget", count: 2, limit: 3, want: true},
		{name: "existing devices fill the registry", count: 3, limit: 3, want: false},
		{name: "unlimited cycle (admissions 0): device cap only", count: 2, limit: 3, policy: policy("g2", 0), want: true},
		{name: "no budget yet: fresh cycle", count: 0, limit: 3, policy: policy("g2", 2), want: true},
		{name: "same generation, used up", count: 1, limit: 3, policy: policy("g2", 2), raw: statusRawBudget(`{"generation":"g2","quota":2,"used":2,"market_classified":true}`), want: false},
		{name: "same generation, room", count: 1, limit: 3, policy: policy("g2", 2), raw: statusRawBudget(`{"generation":"g2","quota":2,"used":1,"buyer_used":1,"market_classified":true}`), want: true},
		{name: "older stored generation: the new cycle starts", count: 1, limit: 3, policy: policy("g2", 2), raw: statusRawBudget(`{"generation":"g1","quota":2,"used":2}`), want: true},
		{name: "newer stored generation: refused", count: 1, limit: 3, policy: policy("g2", 2), raw: statusRawBudget(`{"generation":"g3","quota":2,"used":0}`), want: false},
		{name: "edited quota applies at once", count: 1, limit: 3, policy: policy("g2", 3), raw: statusRawBudget(`{"generation":"g2","quota":2,"used":2}`), want: true},
		{name: "old classification budget with room (buyer_used absent)", count: 1, limit: 3, policy: policy("g2", 2), raw: statusRawBudget(`{"generation":"g2","quota":2,"used":1}`), want: true},
		{name: "old classification budget used up", count: 1, limit: 3, policy: policy("g2", 2), raw: statusRawBudget(`{"generation":"g2","quota":2,"used":2}`), want: false},
		{name: "budget with room but the registry is full", count: 3, limit: 3, policy: policy("g2", 2), raw: statusRawBudget(`{"generation":"g2","quota":2,"used":0}`), want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			q := service.StatusDeviceRoomQuery{AccountID: 1, Limit: tc.limit, Policy: tc.policy}
			var budgetCmd *redis.StringCmd
			if statusUsesBudget(tc.policy) {
				if tc.raw == nil {
					budgetCmd = redis.NewStringResult("", redis.Nil)
				} else {
					budgetCmd = redis.NewStringResult(*tc.raw, nil)
				}
			}
			got := statusDeviceRoomFromReplies(q, redis.NewIntResult(tc.count, nil), budgetCmd)
			require.True(t, got.Known)
			require.Equal(t, tc.want, got.Room, "status view")

			// The admission's own steps (GetOrCreateCarpoolDeviceMarket):
			// read the budget against the policy, upgrade an unclassified
			// one, then decide.
			allowed := tc.count < int64(tc.limit)
			if allowed && statusUsesBudget(tc.policy) {
				raw, found := "", tc.raw != nil
				if found {
					raw = *tc.raw
				}
				budget, err := carpoolAdmissionBudgetFromRaw(raw, found, *tc.policy)
				require.NoError(t, err)
				if !budget.MarketClassified {
					budget.BuyerUsed = budget.Used
					budget.MarketClassified = true
				}
				allowed = carpoolMarketNewDeviceFits(tc.count, tc.limit, budget, tc.policy)
			}
			require.Equal(t, tc.want, allowed, "market admission")
		})
	}

	// A failed read is unknown, never room or full.
	q := service.StatusDeviceRoomQuery{AccountID: 1, Limit: 3, Policy: policy("g2", 2)}
	require.False(t, statusDeviceRoomFromReplies(q, redis.NewIntResult(0, errors.New("io")), nil).Known)
	require.False(t, statusDeviceRoomFromReplies(q, redis.NewIntResult(0, nil), redis.NewStringResult("{bad", nil)).Known)
	require.False(t, statusDeviceRoomFromReplies(q, redis.NewIntResult(0, nil), redis.NewStringResult("", errors.New("io"))).Known)
}

func statusRawBudget(s string) *string { return &s }

func TestStatusLeaseCountReadOnlyRules(t *testing.T) {
	// The acquire script trims scores <= now - ttl: a lease exactly at the
	// TTL is expired, one second younger is live.
	require.Equal(t, "(1000", statusLeaseFloor(1600, 600))

	total, buyer, known := statusLeaseReplies(redis.NewIntResult(2, nil), redis.NewIntResult(1, nil))
	require.True(t, known)
	require.Equal(t, 2, total)
	require.Equal(t, 1, buyer)
	_, _, known = statusLeaseReplies(redis.NewIntResult(0, errors.New("WRONGTYPE")), redis.NewIntResult(0, nil))
	require.False(t, known, "a failed count is unknown, never zero leases")
	_, _, known = statusLeaseReplies(nil, nil)
	require.False(t, known, "no Redis TIME: not counted, unknown")

	require.Equal(t, 15*60, concurrencySlotTTLSeconds(0), "same default as the concurrency cache")
	require.Equal(t, 5*60, concurrencySlotTTLSeconds(5))
}

// A platform relay has no device registry: room known and free without any
// device read (no HLEN / budget command sent); the leases decide.
func TestStatusDeviceRoomNoDeviceRegistry(t *testing.T) {
	q := service.StatusDeviceRoomQuery{AccountID: 1, NoDeviceRegistry: true, TotalMax: 2, BuyerMax: 2}
	got := statusDeviceRoomFromReplies(q, nil, nil)
	require.True(t, got.Known)
	require.True(t, got.Room)
	// Even with a policy or a zero limit the registry is never consulted.
	q.Policy = &service.CarpoolAdmissionPolicy{Generation: "", Admissions: -1}
	got = statusDeviceRoomFromReplies(q, redis.NewIntResult(0, errors.New("WRONGTYPE")), nil)
	require.True(t, got.Known)
	require.True(t, got.Room)
	// A registry account with the same replies stays unknown / full.
	require.False(t, statusDeviceRoomFromReplies(service.StatusDeviceRoomQuery{AccountID: 1, Limit: 3}, nil, nil).Known)
	require.Equal(t, service.StatusDeviceRoom{Known: true, Room: false}, statusDeviceRoomFromReplies(service.StatusDeviceRoomQuery{AccountID: 1}, nil, nil))

	n, known := statusCountReply(redis.NewIntResult(4, nil))
	require.True(t, known)
	require.Equal(t, 4, n)
	_, known = statusCountReply(redis.NewIntResult(0, errors.New("WRONGTYPE")))
	require.False(t, known)
	_, known = statusCountReply(nil)
	require.False(t, known)
}
