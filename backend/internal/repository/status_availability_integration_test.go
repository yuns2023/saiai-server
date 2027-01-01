//go:build integration

package repository

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

func availabilityHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func availabilityStrPtr(s string) *string { return &s }

type availabilityFixture struct {
	userID, keyID, accountID int64
	usage                    *usageLogRepository
	ops                      service.OpsRepository
}

func newAvailabilityFixture(t *testing.T, f *marketFixture) *availabilityFixture {
	t.Helper()
	client := testEntClient(t)
	userID := f.user(t)
	key := mustCreateApiKey(t, client, &service.APIKey{UserID: userID, Key: "TEST_ONLY_" + uuid.NewString(), Name: "availability"})
	account := mustCreateAccount(t, client, &service.Account{Name: "availability-" + uuid.NewString(), Type: service.AccountTypeOAuth, Platform: service.PlatformAnthropic})
	af := &availabilityFixture{userID: userID, keyID: key.ID, accountID: account.ID,
		usage: newUsageLogRepositoryWithSQL(client, integrationDB), ops: NewOpsRepository(integrationDB)}
	// Registered after the market fixture: runs first (LIFO), before its
	// groups and users are deleted.
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = integrationDB.ExecContext(bg, "DELETE FROM usage_logs WHERE api_key_id = $1", key.ID)
		_, _ = integrationDB.ExecContext(bg, "DELETE FROM ops_error_logs WHERE api_key_id = $1 OR group_id = ANY($2)", key.ID, pq.Array(f.groupIDs))
		_, _ = integrationDB.ExecContext(bg, "DELETE FROM api_keys WHERE id = $1", key.ID)
		_, _ = integrationDB.ExecContext(bg, "DELETE FROM accounts WHERE id = $1", account.ID)
	})
	return af
}

func (af *availabilityFixture) usageLog(group int64, endpoint string, device *string, at time.Time, firstToken *int) *service.UsageLog {
	return &service.UsageLog{UserID: af.userID, APIKeyID: af.keyID, AccountID: af.accountID, RequestID: "TEST_ONLY_" + uuid.NewString(),
		Model: "fable", GroupID: &group, InboundEndpoint: &endpoint, DeviceHash: device, FirstTokenMs: firstToken, CreatedAt: at}
}

func (af *availabilityFixture) opsRow(group int64, path string, device *string, at time.Time, status int, phase, errType string, business, countTokens bool) *service.OpsInsertErrorLogInput {
	key := af.keyID
	return &service.OpsInsertErrorLogInput{
		RequestID: "TEST_ONLY_" + uuid.NewString(), APIKeyID: &key, UserID: &af.userID, GroupID: &group,
		Platform: service.PlatformAnthropic, RequestPath: path, DeviceHash: device,
		ErrorPhase: phase, ErrorType: errType, Severity: "P1", StatusCode: status,
		IsBusinessLimited: business, IsCountTokens: countTokens, ErrorMessage: "TEST_ONLY", CreatedAt: at,
	}
}

func readDeviceHash(t *testing.T, table, requestID string) *string {
	t.Helper()
	var v *string
	require.NoError(t, integrationDB.QueryRowContext(context.Background(),
		"SELECT device_hash FROM "+table+" WHERE request_id = $1", requestID).Scan(&v))
	return v
}

// device_hash is written by every usage insert path (the worker's batched
// create, the single insert, the best-effort batch and its single-row
// fallback) and by both Ops insert paths; NULL when absent.
func TestStatusAvailabilityDeviceHashWritten(t *testing.T) {
	ctx := context.Background()
	f := newMarketFixture(t)
	tier := f.askTier(t, "0.3", "0.6", "0.05", false)
	af := newAvailabilityFixture(t, f)
	hash := availabilityHash("TEST_ONLY_DEVICE")
	now := time.Now().UTC()

	batched := af.usageLog(tier, "/v1/messages", availabilityStrPtr(hash), now, nil)
	inserted, err := af.usage.Create(ctx, batched)
	require.NoError(t, err)
	require.True(t, inserted)
	require.Equal(t, hash, *readDeviceHash(t, "usage_logs", batched.RequestID))

	single := af.usageLog(tier, "/v1/messages", availabilityStrPtr(hash), now, nil)
	_, err = af.usage.createSingle(ctx, integrationDB, single)
	require.NoError(t, err)
	require.Equal(t, hash, *readDeviceHash(t, "usage_logs", single.RequestID))

	bestEffort := af.usageLog(tier, "/v1/messages", availabilityStrPtr(hash), now, nil)
	require.NoError(t, af.usage.CreateBestEffort(ctx, bestEffort))
	require.Equal(t, hash, *readDeviceHash(t, "usage_logs", bestEffort.RequestID))

	// The best-effort batch query itself and its single-row fallback.
	direct := af.usageLog(tier, "/v1/messages", availabilityStrPtr(hash), now, nil)
	query, args := buildUsageLogBestEffortInsertQuery([]usageLogInsertPrepared{prepareUsageLogInsert(direct)})
	_, err = integrationDB.ExecContext(ctx, query, args...)
	require.NoError(t, err)
	require.Equal(t, hash, *readDeviceHash(t, "usage_logs", direct.RequestID))
	fallback := af.usageLog(tier, "/v1/messages", availabilityStrPtr(hash), now, nil)
	require.NoError(t, execUsageLogInsertNoResult(ctx, integrationDB, prepareUsageLogInsert(fallback)))
	require.Equal(t, hash, *readDeviceHash(t, "usage_logs", fallback.RequestID))
	// The worker's batch query with two rows.
	b1 := af.usageLog(tier, "/v1/messages", availabilityStrPtr(hash), now, nil)
	b2 := af.usageLog(tier, "/v1/messages", nil, now, nil)
	k1, k2 := usageLogBatchKey(b1.RequestID, b1.APIKeyID), usageLogBatchKey(b2.RequestID, b2.APIKeyID)
	insertedMap, _, _, err := af.usage.batchInsertUsageLogs(integrationDB, []string{k1, k2},
		map[string]usageLogInsertPrepared{k1: prepareUsageLogInsert(b1), k2: prepareUsageLogInsert(b2)})
	require.NoError(t, err)
	require.True(t, insertedMap[k1] && insertedMap[k2])
	require.Equal(t, hash, *readDeviceHash(t, "usage_logs", b1.RequestID))
	require.Nil(t, readDeviceHash(t, "usage_logs", b2.RequestID), "no device id: NULL")

	// Ops: single and batch inserts.
	one := af.opsRow(tier, "/v1/messages", availabilityStrPtr(hash), now, 500, "internal", "api_error", false, false)
	_, err = af.ops.InsertErrorLog(ctx, one)
	require.NoError(t, err)
	require.Equal(t, hash, *readDeviceHash(t, "ops_error_logs", one.RequestID))
	two := af.opsRow(tier, "/v1/messages", availabilityStrPtr(hash), now, 429, "routing", "rate_limit_error", false, false)
	three := af.opsRow(tier, "/v1/messages", nil, now, 429, "routing", "rate_limit_error", false, false)
	n, err := af.ops.BatchInsertErrorLogs(ctx, []*service.OpsInsertErrorLogInput{two, three})
	require.NoError(t, err)
	require.EqualValues(t, 2, n)
	require.Equal(t, hash, *readDeviceHash(t, "ops_error_logs", two.RequestID))
	require.Nil(t, readDeviceHash(t, "ops_error_logs", three.RequestID))
}

// marked: the Ops logger's dependency-failure marker.
func marked(in *service.OpsInsertErrorLogInput) *service.OpsInsertErrorLogInput {
	in.ErrorSource = service.OpsErrorSourceGatewayDependency
	return in
}

type availabilityMinuteKey struct {
	group  int64
	device string
}

// The read classifies realistic rows: only /v1/messages, the final status,
// business limits and count_tokens excluded, failures vs capacity, the Key
// fallback for a NULL device, only public tiers.
func TestStatusAvailabilityReadClassifiesRealisticRows(t *testing.T) {
	ctx := context.Background()
	f := newMarketFixture(t)
	tier := f.askTier(t, "0.3", "0.6", "0.05", false)
	notTier := f.group(t, false)
	af := newAvailabilityFixture(t, f)

	// The previous closed UTC hour, minute 10.
	hour := time.Now().UTC().Truncate(time.Hour).Add(-time.Hour)
	at := hour.Add(10 * time.Minute)
	minute := at.Unix() / 60
	devA := availabilityHash("TEST_ONLY_A")
	devB := availabilityHash("TEST_ONLY_B")

	ms := func(v int) *int { return &v }
	// Successes: two for device A in the same minute, one with no device
	// (the Key fallback), one count_tokens row and one in a non-tier group.
	for _, l := range []*service.UsageLog{
		af.usageLog(tier, "/v1/messages", &devA, at, ms(800)),
		af.usageLog(tier, "/v1/messages", &devA, at.Add(20*time.Second), ms(1200)),
		af.usageLog(tier, "/v1/messages", nil, at, ms(500)),
		af.usageLog(tier, "/v1/messages/count_tokens", &devA, at, nil),
		af.usageLog(notTier, "/v1/messages", &devA, at, ms(1)),
		af.usageLog(tier, "/v1/messages", &devA, time.Now().UTC().Add(time.Hour), ms(1)), // after To
	} {
		_, err := af.usage.createSingle(ctx, integrationDB, l)
		require.NoError(t, err)
	}

	rows := []*service.OpsInsertErrorLogInput{
		// Recovered upstream error: final status 200, never counted.
		af.opsRow(tier, "/v1/messages", &devB, at, 200, "upstream", "upstream_error", false, false),
		// Business 503 (MARKET_NO_SELLER_UNDER_CAP) and the user's own
		// wait queue 429 (marked): excluded.
		af.opsRow(tier, "/v1/messages", &devB, at, 503, "request", "MARKET_NO_SELLER_UNDER_CAP", true, false),
		af.opsRow(tier, "/v1/messages", &devB, at, 429, "request", "rate_limit_error", true, false),
		// count_tokens and /v1/models: other endpoints.
		af.opsRow(tier, "/v1/messages/count_tokens", &devB, at, 429, "routing", "rate_limit_error", false, true),
		af.opsRow(tier, "/v1/models", &devB, at, 503, "routing", "api_error", false, false),
		// Counted for device B: a 500 failure, a no-free-device 429
		// (capacity), an unmarked 429 whose body did not parse (phase
		// internal, api_error: still capacity), a marked slot-store 429
		// (failure), a marked billing 403 with an unparseable body
		// (failure), and unmarked 403s (not counted, whatever their phase).
		af.opsRow(tier, "/v1/messages", &devB, at, 500, "internal", "api_error", false, false),
		af.opsRow(tier, "/v1/messages", &devB, at, 429, "upstream", "rate_limit_error", false, false),
		af.opsRow(tier, "/v1/messages", &devB, at, 429, "internal", "api_error", false, false),
		marked(af.opsRow(tier, "/v1/messages", &devB, at, 429, "internal", "rate_limit_error", false, false)),
		marked(af.opsRow(tier, "/v1/messages", &devB, at, 403, "internal", "api_error", false, false)),
		af.opsRow(tier, "/v1/messages", &devB, at, 403, "internal", "billing_error", false, false),
		af.opsRow(tier, "/v1/messages", &devB, at, 403, "request", "billing_error", false, false),
		// NULL device: the Key fallback (a capacity 429).
		af.opsRow(tier, "/v1/messages", nil, at, 429, "routing", "rate_limit_error", false, false),
		// A non-tier group: never read.
		af.opsRow(notTier, "/v1/messages", &devB, at, 500, "internal", "api_error", false, false),
	}
	// NULL device and NULL key: not counted.
	orphan := af.opsRow(tier, "/v1/messages", nil, at, 500, "internal", "api_error", false, false)
	orphan.APIKeyID = nil
	rows = append(rows, orphan)
	_, err := af.ops.BatchInsertErrorLogs(ctx, rows)
	require.NoError(t, err)

	reader := NewStatusAvailabilityReader(integrationDB)
	to := time.Now().UTC()
	data, err := reader.LoadStatusAvailability(ctx, service.StatusAvailabilityQuery{From: hour, HourFrom: hour, To: to})
	require.NoError(t, err)

	var tierListed bool
	for _, tr := range data.Tiers {
		require.NotEqual(t, notTier, tr.GroupID, "only public ask tiers")
		tierListed = tierListed || tr.GroupID == tier
	}
	require.True(t, tierListed)

	type counts struct {
		hashed                     bool
		minute                     int64
		success, capacity, failure int64
	}
	got := map[availabilityMinuteKey]*counts{}
	for _, m := range data.Minutes {
		require.NotEqual(t, notTier, m.GroupID)
		if m.GroupID != tier {
			continue
		}
		k := availabilityMinuteKey{group: m.GroupID, device: m.Device}
		c := got[k]
		if c == nil {
			c = &counts{hashed: m.Hashed, minute: m.Minute}
			got[k] = c
		}
		require.Equal(t, minute, m.Minute)
		c.success += m.Success
		c.capacity += m.Capacity
		c.failure += m.Failure
	}
	keyDev := "k:" + itoa(int(af.keyID))
	require.Equal(t, &counts{hashed: true, minute: minute, success: 2}, got[availabilityMinuteKey{tier, devA}])
	require.Equal(t, &counts{hashed: true, minute: minute, capacity: 2, failure: 3}, got[availabilityMinuteKey{tier, devB}])
	require.Equal(t, &counts{hashed: false, minute: minute, success: 1, capacity: 1}, got[availabilityMinuteKey{tier, keyDev}])
	keys := make([]string, 0, len(got))
	for k := range got {
		keys = append(keys, k.device)
	}
	sort.Strings(keys)
	require.Len(t, keys, 3, "%v", keys)

	// Latency: the successes of the tier in the hour and its day (count
	// tokens and other groups excluded); devices = distinct hashes.
	var hourly, daily *service.StatusLatencyBucket
	for i := range data.Latency {
		l := &data.Latency[i]
		if l.GroupID != tier {
			continue
		}
		if l.Hourly && l.Start.Equal(hour) {
			hourly = l
		}
		if !l.Hourly && l.Start.Equal(time.Date(hour.Year(), hour.Month(), hour.Day(), 0, 0, 0, 0, time.UTC)) {
			daily = l
		}
	}
	require.NotNil(t, hourly)
	require.EqualValues(t, 3, hourly.Samples)
	require.EqualValues(t, 1, hourly.Devices)
	require.InDelta(t, 800, hourly.P50, 1e-9)
	require.NotNil(t, daily)
	require.EqualValues(t, 3, daily.Samples)

	// Catalog only: no aggregates.
	data, err = reader.LoadStatusAvailability(ctx, service.StatusAvailabilityQuery{From: hour, HourFrom: hour, To: to, CatalogOnly: true})
	require.NoError(t, err)
	require.Empty(t, data.Minutes)
	require.Empty(t, data.Latency)
	require.NotEmpty(t, data.Tiers)
}

// Migration 143 wrote the collection start once (RFC 3339 UTC).
func TestStatusAvailabilityMigrationWroteSince(t *testing.T) {
	var raw string
	require.NoError(t, integrationDB.QueryRowContext(context.Background(),
		"SELECT value FROM settings WHERE key = $1", service.SettingKeyStatusAvailabilitySince).Scan(&raw))
	ts, err := time.Parse(time.RFC3339, raw)
	require.NoError(t, err)
	require.Equal(t, time.UTC, ts.Location())
	require.WithinDuration(t, time.Now(), ts, 24*time.Hour)
}

func TestStatusAvailabilityMultiPlatformEndpointsAndDisclosure(t *testing.T) {
	ctx := context.Background()
	f := newMarketFixture(t)
	af := newAvailabilityFixture(t, f)

	prevAgy := domain.CurrentAntigravitySwitches()
	prevGrok := domain.CurrentGrokSwitches()
	t.Cleanup(func() {
		domain.SetAntigravitySwitches(prevAgy)
		domain.SetGrokSwitches(prevGrok)
	})
	domain.SetAntigravitySwitches(domain.AntigravitySwitches{PlatformEnabled: true, UserVisibleEnabled: true})
	domain.SetGrokSwitches(domain.GrokSwitches{PlatformEnabled: true, UserVisibleEnabled: true})

	openaiTier := f.askTier(t, "0.03", "0.30", "0.01", false)
	_, err := integrationDB.ExecContext(ctx, "UPDATE groups SET platform = 'openai', market_plan = 'codex_plus' WHERE id = $1", openaiTier)
	require.NoError(t, err)
	agyTier := f.askTier(t, "0.03", "0.30", "0.01", false)
	_, err = integrationDB.ExecContext(ctx, "UPDATE groups SET platform = 'antigravity', market_plan = 'agy_pro' WHERE id = $1", agyTier)
	require.NoError(t, err)
	grokTier := f.askTier(t, "0.03", "0.30", "0.01", false)
	_, err = integrationDB.ExecContext(ctx, "UPDATE groups SET platform = 'grok', market_plan = 'grok_pro' WHERE id = $1", grokTier)
	require.NoError(t, err)

	hour := time.Now().UTC().Truncate(time.Hour).Add(-2 * time.Hour)
	at := hour.Add(10 * time.Minute)
	to := hour.Add(time.Hour)
	devA := availabilityHash("TEST_ONLY_CODEX_A")
	ms := 400

	// OpenAI: /v1/responses and /responses alias are counted; /v1/responses/compact is excluded.
	for _, tc := range []struct{ inbound, upstream string }{
		{"/v1/responses", "/v1/responses"},
		{"/responses", "/v1/responses"},
		{"/v1/responses", "/v1/responses/compact"},
	} {
		row := af.usageLog(openaiTier, tc.inbound, availabilityStrPtr(devA), at, &ms)
		up := tc.upstream
		row.UpstreamEndpoint = &up
		_, err = af.usage.createSingle(ctx, integrationDB, row)
		require.NoError(t, err)
	}
	// Antigravity & Grok: primary generation counted with user_id fallback ('u:<id>'); control plane excluded.
	_, err = af.usage.createSingle(ctx, integrationDB, af.usageLog(agyTier, "/antigravity/v1internal:streamGenerateContent", nil, at, &ms))
	require.NoError(t, err)
	_, err = af.usage.createSingle(ctx, integrationDB, af.usageLog(agyTier, "/antigravity/v1internal:loadCodeAssist", nil, at, &ms))
	require.NoError(t, err)
	_, err = af.usage.createSingle(ctx, integrationDB, af.usageLog(grokTier, "/grok/v1/responses", nil, at, &ms))
	require.NoError(t, err)
	_, err = af.usage.createSingle(ctx, integrationDB, af.usageLog(grokTier, "/grok/v1/models", nil, at, &ms))
	require.NoError(t, err)

	reader := NewStatusAvailabilityReader(integrationDB)
	data, err := reader.LoadStatusAvailability(ctx, service.StatusAvailabilityQuery{From: hour, HourFrom: hour, To: to})
	require.NoError(t, err)

	byGroup := map[int64]service.StatusDeviceMinute{}
	for _, m := range data.Minutes {
		byGroup[m.GroupID] = m
	}
	require.EqualValues(t, 2, byGroup[openaiTier].Success, "/v1/responses + /responses counted, compact excluded")
	require.True(t, byGroup[openaiTier].Hashed)

	userKey := "u:" + itoa(int(af.userID))
	require.EqualValues(t, 1, byGroup[agyTier].Success)
	require.Equal(t, userKey, byGroup[agyTier].Device)
	require.True(t, byGroup[agyTier].Hashed)

	require.EqualValues(t, 1, byGroup[grokTier].Success)
	require.Equal(t, userKey, byGroup[grokTier].Device)
	require.True(t, byGroup[grokTier].Hashed)
}
