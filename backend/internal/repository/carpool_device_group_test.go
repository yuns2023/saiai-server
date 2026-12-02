package repository

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

// Redis-backed tests of the carpool device platform state (upstream device
// grouping). They need a task-owned Redis on a Unix socket
// (SAIAI_TEST_CARPOOL_REDIS_SOCKET) and skip otherwise (CI).

type commandCounter struct{ hvals atomic.Int64 }

func (h *commandCounter) DialHook(next redis.DialHook) redis.DialHook {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		return next(ctx, network, addr)
	}
}

func (h *commandCounter) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		if strings.EqualFold(cmd.Name(), "hvals") {
			h.hvals.Add(1)
		}
		return next(ctx, cmd)
	}
}

func (h *commandCounter) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}

func carpoolGroupRedis(t *testing.T) (*redis.Client, *commandCounter) {
	t.Helper()
	socket := os.Getenv("SAIAI_TEST_CARPOOL_REDIS_SOCKET")
	if socket == "" {
		t.Skip("task-owned Redis Unix socket not supplied")
	}
	require.True(t, filepath.IsAbs(socket))
	rdb := redis.NewClient(&redis.Options{Network: "unix", Addr: socket})
	counter := &commandCounter{}
	rdb.AddHook(counter)
	t.Cleanup(func() { _ = rdb.Close() })
	return rdb, counter
}

func carpoolGroupAccountID(t *testing.T, rdb *redis.Client) int64 {
	t.Helper()
	id := time.Now().UnixNano()
	t.Cleanup(func() {
		_ = rdb.Del(context.Background(), carpoolRecordedKey(id), carpoolOverflowKey(id), carpoolAdmissionBudgetKey(id)).Err()
	})
	return id
}

func macInput(arch, major string) *service.CarpoolPlatformInput {
	in := &service.CarpoolPlatformInput{Family: "macos", Arch: arch}
	if major != "" {
		in.SelfReport, in.Major = true, major
	}
	return in
}

func readCarpoolRecord(t *testing.T, rdb *redis.Client, accountID int64, device string) service.CarpoolDeviceRecord {
	t.Helper()
	raw, err := rdb.HGet(context.Background(), carpoolRecordedKey(accountID), carpoolDeviceField(device)).Result()
	require.NoError(t, err)
	var record service.CarpoolDeviceRecord
	require.NoError(t, json.Unmarshal([]byte(raw), &record))
	return record
}

func TestCarpoolDeviceGroupRedis_BorrowNoneAndSelf(t *testing.T) {
	rdb, counter := carpoolGroupRedis(t)
	ctx := context.Background()
	cache := &identityCache{rdb: rdb}
	id := carpoolGroupAccountID(t, rdb)
	admit := func(device string, in *service.CarpoolPlatformInput) *service.CarpoolDeviceRecord {
		record, err := cache.GetOrCreateCarpoolDevice(ctx, id, device, service.ClientHints{Platform: in}, 10, time.Now().Unix())
		require.NoError(t, err)
		return record
	}

	// Legacy C (no platform fields) and explicit-none D exist already.
	legacy, err := json.Marshal(service.CarpoolDeviceRecord{DeviceKey: carpoolDeviceField("C"), OriginalDeviceID: "C", CreatedAt: 1, LastSeenAt: 1})
	require.NoError(t, err)
	require.NoError(t, rdb.HSet(ctx, carpoolRecordedKey(id), carpoolDeviceField("C"), legacy).Err())
	none, err := json.Marshal(service.CarpoolDeviceRecord{DeviceKey: carpoolDeviceField("D"), OriginalDeviceID: "D", CreatedAt: 1, LastSeenAt: 1,
		PlatformFamily: "macos", PlatformArch: "arm64", PlatformSource: service.CarpoolPlatformSourceNone})
	require.NoError(t, err)
	require.NoError(t, rdb.HSet(ctx, carpoolRecordedKey(id), carpoolDeviceField("D"), none).Err())

	a := admit("A", macInput("arm64", "15"))
	require.Equal(t, service.CarpoolPlatformSourceSelf, a.PlatformSource)
	require.Positive(t, a.PlatformSelfAt, "Redis TIME in ms")
	require.InDelta(t, time.Now().UnixMilli(), a.PlatformSelfAt, float64(time.Minute.Milliseconds()))
	require.Equal(t, int64(0), counter.hvals.Load())

	c := admit("C", macInput("arm64", ""))
	require.Equal(t, "15", c.PlatformMajor)
	require.Equal(t, service.CarpoolPlatformSourceBorrowed, c.PlatformSource)
	require.Equal(t, int64(1), counter.hvals.Load())
	require.Equal(t, *c, readCarpoolRecord(t, rdb, id, "C"), "the returned record is the committed one")

	d := admit("D", macInput("arm64", ""))
	require.Equal(t, "", d.PlatformMajor)
	require.Equal(t, service.CarpoolPlatformSourceNone, d.PlatformSource)
	require.Equal(t, int64(1), counter.hvals.Load(), "decided devices never scan")

	d = admit("D", macInput("arm64", "26"))
	require.Equal(t, service.CarpoolPlatformSourceSelf, d.PlatformSource)
	require.Equal(t, "26", d.PlatformMajor)

	// A request with no platform input (switch off / not eligible) writes
	// no platform state on an undecided device and keeps a decided one.
	e := admit("E", nil)
	require.Empty(t, e.PlatformSource)
	require.Equal(t, *e, readCarpoolRecord(t, rdb, id, "E"))
	c = admit("C", nil)
	require.Equal(t, "15", c.PlatformMajor)

	// Case 2: missing arch = nil input (state kept); explicit x64 re-decides.
	c = admit("C", &service.CarpoolPlatformInput{Family: "macos", Arch: "x64"})
	require.Equal(t, "x64", c.PlatformArch)
	require.Equal(t, "", c.PlatformMajor, "no x64 self-reporter: never keeps the arm64 borrow")
	require.Equal(t, service.CarpoolPlatformSourceNone, c.PlatformSource)
}

func TestCarpoolDeviceGroupRedis_SameMillisecondTieBreak(t *testing.T) {
	rdb, _ := carpoolGroupRedis(t)
	ctx := context.Background()
	cache := &identityCache{rdb: rdb}
	for _, order := range [][2]string{{"aaa", "bbb"}, {"bbb", "aaa"}} {
		id := carpoolGroupAccountID(t, rdb)
		for _, device := range order {
			major := map[string]string{"aaa": "15", "bbb": "26"}[device]
			raw, err := json.Marshal(service.CarpoolDeviceRecord{DeviceKey: carpoolDeviceField(device), OriginalDeviceID: device,
				PlatformFamily: "macos", PlatformArch: "arm64", PlatformMajor: major, PlatformSource: service.CarpoolPlatformSourceSelf, PlatformSelfAt: 42})
			require.NoError(t, err)
			require.NoError(t, rdb.HSet(ctx, carpoolRecordedKey(id), carpoolDeviceField(device), raw).Err())
		}
		// A busy borrowed device is never a candidate.
		busy, err := json.Marshal(service.CarpoolDeviceRecord{DeviceKey: carpoolDeviceField("busy"), OriginalDeviceID: "busy", LastSeenAt: time.Now().Unix(),
			PlatformFamily: "macos", PlatformArch: "arm64", PlatformMajor: "14", PlatformSource: service.CarpoolPlatformSourceBorrowed})
		require.NoError(t, err)
		require.NoError(t, rdb.HSet(ctx, carpoolRecordedKey(id), carpoolDeviceField("busy"), busy).Err())

		record, err := cache.GetOrCreateCarpoolDevice(ctx, id, "C", service.ClientHints{Platform: macInput("arm64", "")}, 10, time.Now().Unix())
		require.NoError(t, err)
		want := map[bool]string{true: "15", false: "26"}[carpoolDeviceField("aaa") < carpoolDeviceField("bbb")]
		require.Equal(t, want, record.PlatformMajor)
	}
}

func TestCarpoolDeviceGroupRedis_ConcurrentSelfReportWins(t *testing.T) {
	rdb, _ := carpoolGroupRedis(t)
	ctx := context.Background()
	for round := 0; round < 20; round++ {
		id := carpoolGroupAccountID(t, rdb)
		seed := &identityCache{rdb: rdb}
		_, err := seed.GetOrCreateCarpoolDevice(ctx, id, "A", service.ClientHints{Platform: macInput("arm64", "15")}, 10, 1)
		require.NoError(t, err)
		var wg sync.WaitGroup
		for _, in := range []*service.CarpoolPlatformInput{macInput("arm64", "26"), macInput("arm64", "")} {
			wg.Add(1)
			go func(in *service.CarpoolPlatformInput) {
				defer wg.Done()
				// Separate cache instances model gateway replicas.
				other := &identityCache{rdb: rdb}
				if _, err := other.GetOrCreateCarpoolDevice(ctx, id, "C", service.ClientHints{Platform: in}, 10, 2); err != nil {
					t.Errorf("admit: %v", err)
				}
			}(in)
		}
		wg.Wait()
		c := readCarpoolRecord(t, rdb, id, "C")
		require.Equal(t, service.CarpoolPlatformSourceSelf, c.PlatformSource, "round %d", round)
		require.Equal(t, "26", c.PlatformMajor, "round %d", round)
	}
}

func TestCarpoolDeviceGroupRedis_FullRejectNeverScans(t *testing.T) {
	rdb, counter := carpoolGroupRedis(t)
	ctx := context.Background()
	cache := &identityCache{rdb: rdb}
	id := carpoolGroupAccountID(t, rdb)
	_, err := cache.GetOrCreateCarpoolDevice(ctx, id, "A", service.ClientHints{Platform: macInput("arm64", "15")}, 1, 1)
	require.NoError(t, err)
	_, err = cache.GetOrCreateCarpoolDevice(ctx, id, "B", service.ClientHints{Platform: macInput("arm64", "")}, 1, 1)
	require.ErrorIs(t, err, service.ErrClaudeOAuthCarpoolDevicesFull)
	require.Equal(t, int64(0), counter.hvals.Load())
	exists, err := rdb.HExists(ctx, carpoolRecordedKey(id), carpoolDeviceField("B")).Result()
	require.NoError(t, err)
	require.False(t, exists)

	// Market path: same.
	_, err = cache.GetOrCreateCarpoolDeviceMarket(ctx, id, "B", service.ClientHints{Platform: macInput("arm64", "")}, 1, 1, nil, service.MarketDeviceAdmission{Class: service.MarketDeviceClassBuyer})
	require.ErrorIs(t, err, service.ErrClaudeOAuthCarpoolDevicesFull)
	require.Equal(t, int64(0), counter.hvals.Load())
}

func TestCarpoolDeviceGroupRedis_MarketOwnerAndBuyer(t *testing.T) {
	rdb, _ := carpoolGroupRedis(t)
	ctx := context.Background()
	cache := &identityCache{rdb: rdb}
	id := carpoolGroupAccountID(t, rdb)
	owner, err := cache.GetOrCreateCarpoolDeviceMarket(ctx, id, "owner", service.ClientHints{Platform: macInput("arm64", "15")}, 5, 1, nil, service.MarketDeviceAdmission{Class: service.MarketDeviceClassOwner})
	require.NoError(t, err)
	require.Equal(t, service.MarketDeviceClassOwner, owner.Class)
	require.Equal(t, service.CarpoolPlatformSourceSelf, owner.PlatformSource)

	buyer, err := cache.GetOrCreateCarpoolDeviceMarket(ctx, id, "buyer", service.ClientHints{Platform: macInput("arm64", "")}, 5, 1, nil, service.MarketDeviceAdmission{Class: service.MarketDeviceClassBuyer})
	require.NoError(t, err)
	require.Equal(t, service.MarketDeviceClassBuyer, buyer.Class)
	require.Equal(t, "15", buyer.PlatformMajor)
	require.Equal(t, service.CarpoolPlatformSourceBorrowed, buyer.PlatformSource)

	// Existing device on the market path: class kept, state obeyed.
	buyer, err = cache.GetOrCreateCarpoolDeviceMarket(ctx, id, "buyer", service.ClientHints{Platform: macInput("arm64", "")}, 5, 2, nil, service.MarketDeviceAdmission{Class: service.MarketDeviceClassOwner})
	require.NoError(t, err)
	require.Equal(t, service.MarketDeviceClassBuyer, buyer.Class)
	require.Equal(t, "15", buyer.PlatformMajor)
	require.Equal(t, *buyer, readCarpoolRecord(t, rdb, id, "buyer"))
}

func TestCarpoolDeviceGroupRedis_IdentityServiceEndToEnd(t *testing.T) {
	rdb, _ := carpoolGroupRedis(t)
	ctx := context.Background()
	cache := &identityCache{rdb: rdb}
	identity := service.NewIdentityService(cache, "TEST_ONLY_SECRET")
	id := carpoolGroupAccountID(t, rdb)
	account := &service.Account{ID: id, Platform: service.PlatformAnthropic, Type: service.AccountTypeOAuth, Extra: map[string]any{
		"claude_oauth_mode": "carpool", "claude_oauth_carpool_device_limit": 4, service.ClaudeOAuthCarpoolGroupDeviceIDsKey: true,
	}}
	metadata := func(device string) string { return fmt.Sprintf(`{"device_id":%q}`, device) }
	_, err := identity.EnsureCarpoolDeviceAllowedWithPlatform(ctx, account, metadata("A"), nil, macInput("arm64", "15"))
	require.NoError(t, err)
	record, err := identity.EnsureCarpoolDeviceAllowedWithPlatform(ctx, account, metadata("B"), nil, macInput("arm64", ""))
	require.NoError(t, err)
	require.Equal(t, "15", record.PlatformMajor)

	overview, err := identity.ListCarpoolDevices(ctx, account)
	require.NoError(t, err)
	require.True(t, overview.GroupDeviceIDs)
	require.Len(t, overview.RecordedItems, 2)
	for _, item := range overview.RecordedItems {
		require.Equal(t, "macos|15|arm64", item.GroupKey)
		require.True(t, item.DerivedGrouped)
		require.NotEqual(t, item.PublicDeviceID, item.DerivedUpstreamDeviceID)
	}
	require.Equal(t, overview.RecordedItems[0].DerivedUpstreamDeviceID, overview.RecordedItems[1].DerivedUpstreamDeviceID, "one id per group")
	require.NotEqual(t, overview.RecordedItems[0].PublicDeviceID, overview.RecordedItems[1].PublicDeviceID)

	// Switch off: derived id is the per-device id; nothing was cleared.
	account.Extra[service.ClaudeOAuthCarpoolGroupDeviceIDsKey] = false
	overview, err = identity.ListCarpoolDevices(ctx, account)
	require.NoError(t, err)
	require.False(t, overview.GroupDeviceIDs)
	for _, item := range overview.RecordedItems {
		require.Equal(t, "macos|15|arm64", item.GroupKey)
		require.False(t, item.DerivedGrouped)
		require.Equal(t, item.PublicDeviceID, item.DerivedUpstreamDeviceID)
	}
}

func TestCarpoolDeviceGroupRedis_UnusableBodyLeavesStateUntouched(t *testing.T) {
	rdb, counter := carpoolGroupRedis(t)
	ctx := context.Background()
	cache := &identityCache{rdb: rdb}
	identity := service.NewIdentityService(cache, "TEST_ONLY_SECRET")
	id := carpoolGroupAccountID(t, rdb)
	account := &service.Account{ID: id, Platform: service.PlatformAnthropic, Type: service.AccountTypeOAuth, Extra: map[string]any{
		"claude_oauth_mode": "carpool", "claude_oauth_carpool_device_limit": 4, service.ClaudeOAuthCarpoolGroupDeviceIDsKey: true,
	}}
	headers := http.Header{}
	headers.Set("X-Stainless-Os", "Windows")
	headers.Set("X-Stainless-Arch", "x64")
	conflicting := []any{map[string]any{"role": "system", "content": "# Environment\n - Platform: win32\n - Platform: darwin\n - OS Version: Windows 11 Pro 10.0.26200\n"}}
	input := service.CarpoolPlatformInputForRequest(headers, nil, conflicting)
	require.Nil(t, input)
	metadata := func(device string) string { return fmt.Sprintf(`{"device_id":%q}`, device) }

	// (a) self record: platform state byte-identical after the request.
	first, err := identity.EnsureCarpoolDeviceAllowedWithPlatform(ctx, account, metadata("A"), nil, macInput("arm64", "15"))
	require.NoError(t, err)
	require.Equal(t, service.CarpoolPlatformSourceSelf, first.PlatformSource)
	rawRecord := func(field string) service.CarpoolDeviceRecord {
		raw, err := rdb.HGet(ctx, carpoolRecordedKey(id), field).Result()
		require.NoError(t, err)
		var record service.CarpoolDeviceRecord
		require.NoError(t, json.Unmarshal([]byte(raw), &record))
		return record
	}
	beforeRaw := rawRecord(first.DeviceKey)
	_, err = identity.EnsureCarpoolDeviceAllowedWithPlatform(ctx, account, metadata("A"), headers, input)
	require.NoError(t, err)
	after := rawRecord(first.DeviceKey)
	require.Equal(t, [5]any{beforeRaw.PlatformFamily, beforeRaw.PlatformArch, beforeRaw.PlatformMajor, beforeRaw.PlatformSource, beforeRaw.PlatformSelfAt},
		[5]any{after.PlatformFamily, after.PlatformArch, after.PlatformMajor, after.PlatformSource, after.PlatformSelfAt})

	// (b) undecided device: stays undecided, no scan.
	second, err := identity.EnsureCarpoolDeviceAllowedWithPlatform(ctx, account, metadata("B"), headers, input)
	require.NoError(t, err)
	b := rawRecord(second.DeviceKey)
	require.Empty(t, b.PlatformSource)
	require.Empty(t, b.PlatformFamily)
	require.Equal(t, int64(0), counter.hvals.Load())

	// (c) overflow without a section: no input.
	long := make([]any, 0, 1100)
	for i := 0; i < 1100; i++ {
		long = append(long, map[string]any{"role": "user", "content": "x"})
	}
	require.Nil(t, service.CarpoolPlatformInputForRequest(headers, nil, long))
}
