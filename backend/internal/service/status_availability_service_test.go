//go:build unit

package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/stretchr/testify/require"
)

type availabilitySettingsRepo struct {
	SettingRepository
	mu     sync.Mutex
	values map[string]string
	err    error
	reads  int
}

func (r *availabilitySettingsRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reads++
	if r.err != nil {
		return nil, r.err
	}
	out := map[string]string{}
	for _, k := range keys {
		if v, ok := r.values[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}

func (r *availabilitySettingsRepo) set(k, v string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.values[k] = v
}

type availabilityReader struct {
	mu      sync.Mutex
	data    *StatusAvailabilityData
	err     error
	calls   int
	queries []StatusAvailabilityQuery
}

func (r *availabilityReader) LoadStatusAvailability(_ context.Context, q StatusAvailabilityQuery) (*StatusAvailabilityData, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	r.queries = append(r.queries, q)
	if r.err != nil {
		return nil, r.err
	}
	if q.CatalogOnly {
		return &StatusAvailabilityData{Tiers: r.data.Tiers}, nil
	}
	return r.data, nil
}

// availabilityAsOf: 2026-12-07 10:30 UTC; the last closed hour is 09:00,
// the last closed day 2026-12-06.
var availabilityAsOf = time.Date(2026, 12, 7, 10, 30, 0, 0, time.UTC)

var availabilitySince = time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)

func availabilityCollecting() statusAvailabilityInputs {
	return statusAvailabilityInputs{collecting: true, since: availabilitySince}
}

func availabilityMinute(t time.Time) int64 { return t.Unix() / 60 }

// hourIndex 22 = 09:00–10:00 UTC (closed), 23 = 10:00 (partial).
func availabilityHourStart(idx int) time.Time {
	return statusAvailabilityWindows(availabilityAsOf).hourStart.Add(time.Duration(idx) * time.Hour)
}

func devMinutes(group int64, dev string, hashed bool, start time.Time, minutes int, s, c, f int64) []StatusDeviceMinute {
	out := make([]StatusDeviceMinute, 0, minutes)
	for i := 0; i < minutes; i++ {
		out = append(out, StatusDeviceMinute{GroupID: group, Device: dev, Hashed: hashed,
			Minute: availabilityMinute(start.Add(time.Duration(i) * time.Minute)), Success: s, Capacity: c, Failure: f})
	}
	return out
}

func availabilityData(minutes ...[]StatusDeviceMinute) *StatusAvailabilityData {
	d := &StatusAvailabilityData{Tiers: []StatusAvailabilityTierRef{{GroupID: 12, Name: "Max"}, {GroupID: 13, Name: "Pro"}}}
	for _, m := range minutes {
		d.Minutes = append(d.Minutes, m...)
	}
	return d
}

func requirePct(t *testing.T, want float64, got *float64, name string) {
	t.Helper()
	require.NotNil(t, got, name)
	require.InDelta(t, want, *got, 1e-9, name)
}

func requireNoNumbers(t *testing.T, b StatusAvailabilityBucket) {
	t.Helper()
	require.Nil(t, b.SuccessPct)
	require.Nil(t, b.CapacityPct)
	require.Nil(t, b.ErrorPct)
	require.Nil(t, b.LatencyP50Ms)
	require.Nil(t, b.LatencyP95Ms)
}

// The same device in the same minute weighs 1 in total, whichever table
// and however many requests its outcomes came from.
func TestStatusAvailabilityWeightInvariant(t *testing.T) {
	h := availabilityHourStart(22)
	minutes := [][]StatusDeviceMinute{
		// Device a, minute 0: one success (usage) + one capacity and two
		// failures (errors), split into two rows of the error table.
		{{GroupID: 12, Device: "a", Hashed: true, Minute: availabilityMinute(h), Success: 1}},
		{{GroupID: 12, Device: "a", Hashed: true, Minute: availabilityMinute(h), Capacity: 1, Failure: 1}},
		{{GroupID: 12, Device: "a", Hashed: true, Minute: availabilityMinute(h), Failure: 1}},
		devMinutes(12, "a", true, h.Add(time.Minute), 6, 50, 0, 0), // 50 requests per minute still weigh 1
		devMinutes(12, "b", true, h, 7, 1, 0, 0),
		devMinutes(12, "c", true, h, 7, 1, 0, 0),
	}
	out := buildStatusAvailability(availabilityAsOf, availabilityCollecting(), availabilityData(minutes...))
	b := out.Tiers[0].Hours[22]
	require.False(t, b.Partial)
	// 21 device minutes: a@0 = 0.25 success + 0.25 capacity + 0.5 failure.
	require.Equal(t, StatusAvailabilityDegraded, b.State) // 20.25/21 = 96.43%
	requirePct(t, 96.4, b.SuccessPct, "success")
	requirePct(t, 1.2, b.CapacityPct, "capacity")
	requirePct(t, 2.4, b.ErrorPct, "error")

	// The accumulator itself: total weight == device minutes.
	acc := &statusBucketAcc{}
	acc.add("a", true, 0.25, 0.25, 0.5)
	acc.add("b", true, 1, 0, 0)
	require.Equal(t, int64(2), acc.deviceMinutes)
	require.InDelta(t, 2.0, acc.success+acc.capacity+acc.failure, 1e-12)
}

// A persistent failure of one device must be able to turn a bucket red: one
// device failing once in each of 18 minutes and two devices succeeding one
// minute each is 2 / 20 = 10% success.
func TestStatusAvailabilityPersistentFailureCounterexample(t *testing.T) {
	h := availabilityHourStart(22)
	out := buildStatusAvailability(availabilityAsOf, availabilityCollecting(), availabilityData(
		devMinutes(12, "a", true, h, 18, 0, 0, 1),
		devMinutes(12, "b", true, h.Add(30*time.Minute), 1, 1, 0, 0),
		devMinutes(12, "c", true, h.Add(31*time.Minute), 1, 1, 0, 0),
	))
	b := out.Tiers[0].Hours[22]
	require.Equal(t, StatusAvailabilityMajor, b.State)
	requirePct(t, 10, b.SuccessPct, "success")
	requirePct(t, 0, b.CapacityPct, "capacity")
	requirePct(t, 90, b.ErrorPct, "error")

	// The other direction: one device's storm in one minute (1000
	// failures) is one device minute out of 20.
	out = buildStatusAvailability(availabilityAsOf, availabilityCollecting(), availabilityData(
		devMinutes(12, "a", true, h, 1, 0, 0, 1000),
		devMinutes(12, "b", true, h, 10, 1, 0, 0),
		devMinutes(12, "c", true, h, 9, 1, 0, 0),
	))
	b = out.Tiers[0].Hours[22]
	require.Equal(t, StatusAvailabilityDegraded, b.State)
	requirePct(t, 95, b.SuccessPct, "success")
}

func TestStatusAvailabilityDisclosureThresholds(t *testing.T) {
	h := availabilityHourStart(22)
	// Two real device hashes and plenty of Key-fallback device minutes:
	// fewer than 3 observed device hashes → no_data, no numbers.
	out := buildStatusAvailability(availabilityAsOf, availabilityCollecting(), availabilityData(
		devMinutes(12, "a", true, h, 20, 1, 0, 0),
		devMinutes(12, "b", true, h, 20, 1, 0, 0),
		devMinutes(12, "k:1", false, h, 20, 1, 0, 0),
		devMinutes(12, "k:2", false, h, 20, 1, 0, 0),
	))
	b := out.Tiers[0].Hours[22]
	require.Equal(t, StatusAvailabilityNoData, b.State)
	requireNoNumbers(t, b)

	// 3 hashes but only 19 device minutes in the hour → no_data.
	out = buildStatusAvailability(availabilityAsOf, availabilityCollecting(), availabilityData(
		devMinutes(12, "a", true, h, 17, 1, 0, 0),
		devMinutes(12, "b", true, h, 1, 1, 0, 0),
		devMinutes(12, "c", true, h, 1, 1, 0, 0),
	))
	require.Equal(t, StatusAvailabilityNoData, out.Tiers[0].Hours[22].State)
	// The Key fallback counts toward the device minutes (not the hashes).
	out = buildStatusAvailability(availabilityAsOf, availabilityCollecting(), availabilityData(
		devMinutes(12, "a", true, h, 17, 1, 0, 0),
		devMinutes(12, "b", true, h, 1, 1, 0, 0),
		devMinutes(12, "c", true, h, 1, 1, 0, 0),
		devMinutes(12, "k:9", false, h, 1, 0, 1, 0),
	))
	b = out.Tiers[0].Hours[22]
	require.Equal(t, StatusAvailabilityDegraded, b.State)
	requirePct(t, 95, b.SuccessPct, "success")
	requirePct(t, 5, b.CapacityPct, "capacity")

	// The day bucket needs 100 device minutes: 3 devices × 33 = 99 → no_data.
	day := statusAvailabilityWindows(availabilityAsOf).dayStart.AddDate(0, 0, 28)
	out = buildStatusAvailability(availabilityAsOf, availabilityCollecting(), availabilityData(
		devMinutes(12, "a", true, day, 33, 1, 0, 0),
		devMinutes(12, "b", true, day, 33, 1, 0, 0),
		devMinutes(12, "c", true, day, 33, 1, 0, 0),
	))
	require.Equal(t, StatusAvailabilityNoData, out.Tiers[0].Days[28].State)
	out = buildStatusAvailability(availabilityAsOf, availabilityCollecting(), availabilityData(
		devMinutes(12, "a", true, day, 34, 1, 0, 0),
		devMinutes(12, "b", true, day, 33, 1, 0, 0),
		devMinutes(12, "c", true, day, 33, 1, 0, 0),
	))
	d := out.Tiers[0].Days[28]
	require.Equal(t, StatusAvailabilityOK, d.State)
	requirePct(t, 100, d.SuccessPct, "success")
	require.Equal(t, day, d.Start)
	// The other tier has no samples: listed, all no_data.
	require.Equal(t, "Pro", out.Tiers[1].Name)
	for _, b := range out.Tiers[1].Hours {
		require.Equal(t, StatusAvailabilityNoData, b.State)
	}
}

func TestStatusAvailabilityPartialBucketsHaveNoNumbers(t *testing.T) {
	cur := availabilityHourStart(23)
	data := availabilityData(
		devMinutes(12, "a", true, cur, 10, 1, 0, 0),
		devMinutes(12, "b", true, cur, 10, 1, 0, 0),
		devMinutes(12, "c", true, cur, 10, 0, 1, 0),
	)
	data.Latency = []StatusLatencyBucket{{GroupID: 12, Hourly: true, Start: cur, Samples: 100, Devices: 3, P50: 800, P95: 2000}}
	out := buildStatusAvailability(availabilityAsOf, availabilityCollecting(), data)
	b := out.Tiers[0].Hours[23]
	require.True(t, b.Partial)
	require.Equal(t, StatusAvailabilityMajor, b.State)
	requireNoNumbers(t, b)
	today := out.Tiers[0].Days[29]
	require.True(t, today.Partial)
	require.Equal(t, time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC), today.Start)
	requireNoNumbers(t, today)
	for i := 0; i < 23; i++ {
		require.False(t, out.Tiers[0].Hours[i].Partial)
	}
}

func TestStatusAvailabilityLatencyThresholds(t *testing.T) {
	h := availabilityHourStart(22)
	data := availabilityData(
		devMinutes(12, "a", true, h, 10, 1, 0, 0),
		devMinutes(12, "b", true, h, 10, 1, 0, 0),
		devMinutes(12, "c", true, h, 10, 1, 0, 0),
	)
	data.Latency = []StatusLatencyBucket{{GroupID: 12, Hourly: true, Start: h, Samples: 20, Devices: 3, P50: 812.4, P95: 2500.6}}
	out := buildStatusAvailability(availabilityAsOf, availabilityCollecting(), data)
	b := out.Tiers[0].Hours[22]
	require.NotNil(t, b.LatencyP50Ms)
	require.Equal(t, int64(812), *b.LatencyP50Ms)
	require.Equal(t, int64(2501), *b.LatencyP95Ms)

	for _, l := range []StatusLatencyBucket{
		{GroupID: 12, Hourly: true, Start: h, Samples: 19, Devices: 3, P50: 1, P95: 2},
		{GroupID: 12, Hourly: true, Start: h, Samples: 200, Devices: 2, P50: 1, P95: 2},
		{GroupID: 12, Hourly: false, Start: h, Samples: 200, Devices: 3, P50: 1, P95: 2}, // a day row never fills an hour
	} {
		data.Latency = []StatusLatencyBucket{l}
		out = buildStatusAvailability(availabilityAsOf, availabilityCollecting(), data)
		require.Nil(t, out.Tiers[0].Hours[22].LatencyP50Ms, fmt.Sprintf("%+v", l))
		require.Equal(t, StatusAvailabilityOK, out.Tiers[0].Hours[22].State)
	}
}

func TestStatusAvailabilityCoverageAndCollection(t *testing.T) {
	h := availabilityHourStart(22)
	data := availabilityData(
		devMinutes(12, "a", true, h, 10, 1, 0, 0),
		devMinutes(12, "b", true, h, 10, 1, 0, 0),
		devMinutes(12, "c", true, h, 10, 1, 0, 0),
	)
	// The collection started inside the bucket: the whole bucket is grey.
	inputs := statusAvailabilityInputs{collecting: true, since: h.Add(time.Second)}
	out := buildStatusAvailability(availabilityAsOf, inputs, data)
	require.Equal(t, StatusAvailabilityNoData, out.Tiers[0].Hours[22].State)
	require.NotNil(t, out.CoverageStart)
	require.Equal(t, h.Add(time.Second), *out.CoverageStart)
	// Exactly at the bucket start: counted.
	out = buildStatusAvailability(availabilityAsOf, statusAvailabilityInputs{collecting: true, since: h}, data)
	require.Equal(t, StatusAvailabilityOK, out.Tiers[0].Hours[22].State)
	// The day that contains the start stays grey.
	require.Equal(t, StatusAvailabilityNoData, out.Tiers[0].Days[29].State)
	// No collection start, or Ops monitoring off: everything no_data.
	for _, in := range []statusAvailabilityInputs{{collecting: true}, {collecting: false, since: availabilitySince}} {
		out = buildStatusAvailability(availabilityAsOf, in, data)
		for _, tier := range out.Tiers {
			for _, b := range append(append([]StatusAvailabilityBucket(nil), tier.Hours...), tier.Days...) {
				require.Equal(t, StatusAvailabilityNoData, b.State)
				requireNoNumbers(t, b)
			}
		}
	}
}

func TestStatusAvailabilityWindows(t *testing.T) {
	w := statusAvailabilityWindows(availabilityAsOf)
	require.Equal(t, time.Date(2026, 12, 6, 11, 0, 0, 0, time.UTC), w.hourStart)
	require.Equal(t, time.Date(2026, 11, 8, 0, 0, 0, 0, time.UTC), w.dayStart)
	out := buildStatusAvailability(availabilityAsOf, availabilityCollecting(), availabilityData())
	require.Len(t, out.Tiers[0].Hours, StatusAvailabilityHours)
	require.Len(t, out.Tiers[0].Days, StatusAvailabilityDays)
	require.Equal(t, time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC), out.Tiers[0].Hours[23].Start)
	require.Equal(t, time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC), out.Tiers[0].Days[29].Start)
	// A row outside the windows (before the first hour) is not in an hour
	// bucket but is in its day.
	early := w.hourStart.Add(-time.Minute)
	out = buildStatusAvailability(availabilityAsOf, availabilityCollecting(), availabilityData(
		devMinutes(12, "a", true, early, 1, 0, 0, 1),
	))
	for _, b := range out.Tiers[0].Hours {
		require.Equal(t, StatusAvailabilityNoData, b.State)
	}
}

// ---- Get: switches, cache, stale limits ----

func newAvailabilityService(t *testing.T, values map[string]string, reader *availabilityReader) (*StatusAvailabilityService, *availabilitySettingsRepo, *time.Time) {
	t.Helper()
	repo := &availabilitySettingsRepo{values: values}
	cfg := &config.Config{}
	cfg.Ops.Enabled = true
	svc := NewStatusAvailabilityService(repo, reader, cfg)
	now := availabilityAsOf
	svc.now = func() time.Time { return now }
	return svc, repo, &now
}

func availabilityOnSettings() map[string]string {
	return map[string]string{
		SettingKeyStatusPageEnabled:         "true",
		SettingKeyStatusAvailabilityEnabled: "true",
		SettingKeyStatusAvailabilitySince:   FormatStatusAvailabilitySince(availabilitySince),
	}
}

func availabilityHealthyData() *StatusAvailabilityData {
	h := availabilityHourStart(22)
	return availabilityData(
		devMinutes(12, "a", true, h, 10, 1, 0, 0),
		devMinutes(12, "b", true, h, 10, 1, 0, 0),
		devMinutes(12, "c", true, h, 10, 1, 0, 0),
	)
}

func TestStatusAvailabilitySwitches(t *testing.T) {
	for name, values := range map[string]map[string]string{
		"page off":         {SettingKeyStatusPageEnabled: "false", SettingKeyStatusAvailabilityEnabled: "true"},
		"availability off": {SettingKeyStatusPageEnabled: "true", SettingKeyStatusAvailabilityEnabled: "false"},
		"both missing":     {},
	} {
		t.Run(name, func(t *testing.T) {
			reader := &availabilityReader{data: availabilityHealthyData()}
			svc, _, _ := newAvailabilityService(t, values, reader)
			_, err := svc.Get(context.Background())
			require.ErrorIs(t, err, ErrStatusPageDisabled)
			require.Zero(t, reader.calls, "the switch is checked before any read")
		})
	}
	reader := &availabilityReader{data: availabilityHealthyData()}
	svc, repo, _ := newAvailabilityService(t, availabilityOnSettings(), reader)
	repo.err = errors.New("db down")
	_, err := svc.Get(context.Background())
	require.ErrorIs(t, err, ErrStatusUnavailable)
	require.Zero(t, reader.calls)
}

// A cached answer is never served after the switch went off (≤ 2 s).
func TestStatusAvailabilitySwitchCheckedBeforeCache(t *testing.T) {
	reader := &availabilityReader{data: availabilityHealthyData()}
	svc, repo, now := newAvailabilityService(t, availabilityOnSettings(), reader)
	_, err := svc.Get(context.Background())
	require.NoError(t, err)
	repo.set(SettingKeyStatusAvailabilityEnabled, "false")
	*now = now.Add(3 * time.Second)
	_, err = svc.Get(context.Background())
	require.ErrorIs(t, err, ErrStatusPageDisabled)
	require.Equal(t, 1, reader.calls)
}

func TestStatusAvailabilityCacheAndStaleLimits(t *testing.T) {
	reader := &availabilityReader{data: availabilityHealthyData()}
	svc, _, now := newAvailabilityService(t, availabilityOnSettings(), reader)
	first, err := svc.Get(context.Background())
	require.NoError(t, err)
	require.Equal(t, availabilityAsOf, first.GeneratedAt)
	require.Equal(t, StatusAvailabilityOK, first.Tiers[0].Hours[22].State)
	q := reader.queries[0]
	require.Equal(t, availabilityAsOf, q.To)
	require.Equal(t, statusAvailabilityWindows(availabilityAsOf).dayStart, q.From)
	require.Equal(t, statusAvailabilityWindows(availabilityAsOf).hourStart, q.HourFrom)
	require.False(t, q.CatalogOnly)

	// Within 5 minutes: the same answer, no read.
	*now = availabilityAsOf.Add(4 * time.Minute)
	again, err := svc.Get(context.Background())
	require.NoError(t, err)
	require.Equal(t, 1, reader.calls)
	require.Equal(t, availabilityAsOf, again.GeneratedAt)
	// The answer is a copy: callers cannot change the cache.
	again.Tiers[0].Name = "changed"
	third, _ := svc.Get(context.Background())
	require.Equal(t, "Max", third.Tiers[0].Name)

	// After 5 minutes the read fails: the last answer with its own time.
	reader.err = errors.New("timeout")
	*now = availabilityAsOf.Add(6 * time.Minute)
	stale, err := svc.Get(context.Background())
	require.NoError(t, err)
	require.Equal(t, 2, reader.calls)
	require.Equal(t, availabilityAsOf, stale.GeneratedAt, "never re-stamped")
	require.Equal(t, StatusAvailabilityOK, stale.Tiers[0].Hours[22].State)
	// Backoff: a failure is retried after 5–8 s, not on every request.
	*now = availabilityAsOf.Add(6*time.Minute + time.Second)
	_, err = svc.Get(context.Background())
	require.NoError(t, err)
	require.Equal(t, 2, reader.calls)
	*now = availabilityAsOf.Add(6*time.Minute + 9*time.Second)
	_, err = svc.Get(context.Background())
	require.NoError(t, err)
	require.Equal(t, 3, reader.calls)

	// Beyond 10 minutes after the last good read: 503.
	*now = availabilityAsOf.Add(10*time.Minute + time.Second)
	_, err = svc.Get(context.Background())
	require.ErrorIs(t, err, ErrStatusUnavailable)

	// Recovery: a fresh answer with a fresh time.
	reader.err = nil
	*now = availabilityAsOf.Add(11 * time.Minute)
	fresh, err := svc.Get(context.Background())
	require.NoError(t, err)
	require.Equal(t, availabilityAsOf.Add(11*time.Minute), fresh.GeneratedAt)
}

func TestStatusAvailabilityFirstReadFailureIsUnavailable(t *testing.T) {
	reader := &availabilityReader{data: availabilityHealthyData(), err: errors.New("down")}
	svc, _, _ := newAvailabilityService(t, availabilityOnSettings(), reader)
	_, err := svc.Get(context.Background())
	require.ErrorIs(t, err, ErrStatusUnavailable)
}

// Ops monitoring switched off: every bucket no_data at once (≤ 2 s), even
// when the cached answer is still fresh and even when the read fails.
func TestStatusAvailabilityMonitoringOff(t *testing.T) {
	reader := &availabilityReader{data: availabilityHealthyData()}
	svc, repo, now := newAvailabilityService(t, availabilityOnSettings(), reader)
	_, err := svc.Get(context.Background())
	require.NoError(t, err)

	repo.set(SettingKeyOpsMonitoringEnabled, "false")
	reader.err = errors.New("down")
	*now = availabilityAsOf.Add(3 * time.Second)
	out, err := svc.Get(context.Background())
	require.NoError(t, err)
	for _, b := range out.Tiers[0].Hours {
		require.Equal(t, StatusAvailabilityNoData, b.State)
		requireNoNumbers(t, b)
	}
	require.Len(t, out.Tiers, 2, "the last catalog is kept")

	// With a working read: a catalog-only read, all no_data.
	reader.err = nil
	*now = availabilityAsOf.Add(20 * time.Second)
	out, err = svc.Get(context.Background())
	require.NoError(t, err)
	require.True(t, reader.queries[len(reader.queries)-1].CatalogOnly)
	require.Equal(t, StatusAvailabilityNoData, out.Tiers[0].Hours[22].State)

	// The config hard switch: the same.
	repo.set(SettingKeyOpsMonitoringEnabled, "true")
	svc.cfg.Ops.Enabled = false
	*now = availabilityAsOf.Add(30 * time.Second)
	out, err = svc.Get(context.Background())
	require.NoError(t, err)
	require.Equal(t, StatusAvailabilityNoData, out.Tiers[0].Hours[22].State)
}

func TestStatusAvailabilitySinceLimitsTheRead(t *testing.T) {
	reader := &availabilityReader{data: availabilityHealthyData()}
	values := availabilityOnSettings()
	since := availabilityHourStart(20).Add(15 * time.Minute)
	values[SettingKeyStatusAvailabilitySince] = FormatStatusAvailabilitySince(since)
	svc, _, _ := newAvailabilityService(t, values, reader)
	out, err := svc.Get(context.Background())
	require.NoError(t, err)
	require.Equal(t, since, reader.queries[0].From)
	require.Equal(t, since, reader.queries[0].HourFrom)
	require.Equal(t, since, *out.CoverageStart)
	require.Equal(t, StatusAvailabilityNoData, out.Tiers[0].Hours[20].State)
	require.Equal(t, StatusAvailabilityOK, out.Tiers[0].Hours[22].State)

	// Missing or unparsable start: no coverage, catalog only.
	for _, raw := range []string{"", "yesterday"} {
		values[SettingKeyStatusAvailabilitySince] = raw
		reader2 := &availabilityReader{data: availabilityHealthyData()}
		svc2, _, _ := newAvailabilityService(t, values, reader2)
		out, err = svc2.Get(context.Background())
		require.NoError(t, err)
		require.Nil(t, out.CoverageStart)
		require.True(t, reader2.queries[0].CatalogOnly)
		require.Equal(t, StatusAvailabilityNoData, out.Tiers[0].Hours[22].State)
	}
}

func TestStatusDeviceHash(t *testing.T) {
	// Same value as claude_user_devices.device_hash (sha256 of the trimmed id).
	h := StatusDeviceHash(`{"device_id":"  dev-1  ","account_uuid":"","session_id":"s"}`)
	require.NotNil(t, h)
	sum := sha256.Sum256([]byte("dev-1"))
	require.Equal(t, hex.EncodeToString(sum[:]), *h)
	require.Len(t, *h, 64)
	require.Equal(t, *StatusDeviceHash(`{"device_id":"dev-1","session_id":"s"}`), *h)
	require.Nil(t, StatusDeviceHash(""))
	require.Nil(t, StatusDeviceHash(`{"device_id":"","session_id":"s"}`))
	require.Nil(t, StatusDeviceHash("not-metadata"))
}

// Exact cut-offs keep their color despite float sums: 19 successes + 1
// failure per device minute is exactly 95% (degraded, not major); 99 + 1 is
// exactly 99% (ok).
func TestStatusAvailabilityExactThresholds(t *testing.T) {
	h := availabilityHourStart(22)
	for _, tc := range []struct {
		s, f  int64
		state string
		pct   float64
	}{{19, 1, StatusAvailabilityDegraded, 95}, {99, 1, StatusAvailabilityOK, 99}} {
		out := buildStatusAvailability(availabilityAsOf, availabilityCollecting(), availabilityData(
			devMinutes(12, "a", true, h, 23, tc.s, 0, tc.f),
			devMinutes(12, "b", true, h, 23, tc.s, 0, tc.f),
			devMinutes(12, "c", true, h, 23, tc.s, 0, tc.f),
		))
		b := out.Tiers[0].Hours[22]
		require.Equal(t, tc.state, b.State)
		requirePct(t, tc.pct, b.SuccessPct, "success")
	}
}

// A read that fails slowly is judged at the time the failure is seen: the
// last good answer is not served past 10 minutes of age.
type slowFailReader struct {
	now   *time.Time
	calls int
}

func (r *slowFailReader) LoadStatusAvailability(_ context.Context, q StatusAvailabilityQuery) (*StatusAvailabilityData, error) {
	r.calls++
	if r.calls == 1 {
		return availabilityHealthyData(), nil
	}
	*r.now = r.now.Add(10 * time.Second) // the failing read takes 10 s
	return nil, errors.New("timeout")
}

func TestStatusAvailabilitySlowFailureTrustWindow(t *testing.T) {
	values := availabilityOnSettings()
	repo := &availabilitySettingsRepo{values: values}
	cfg := &config.Config{}
	cfg.Ops.Enabled = true
	now := availabilityAsOf
	reader := &slowFailReader{now: &now}
	svc := NewStatusAvailabilityService(repo, reader, cfg)
	svc.now = func() time.Time { return now }
	_, err := svc.Get(context.Background())
	require.NoError(t, err)
	// Starts at 9m55s, fails at 10m05s: no longer trusted.
	now = availabilityAsOf.Add(9*time.Minute + 55*time.Second)
	_, err = svc.Get(context.Background())
	require.ErrorIs(t, err, ErrStatusUnavailable)
	// The backoff runs from the failure: no new read right after it.
	_, err = svc.Get(context.Background())
	require.ErrorIs(t, err, ErrStatusUnavailable)
	require.Equal(t, 2, reader.calls)
}

func TestFormatStatusAvailabilitySinceRoundsUp(t *testing.T) {
	require.Equal(t, "2026-12-07T10:00:01Z", FormatStatusAvailabilitySince(time.Date(2026, 12, 7, 10, 0, 0, 400, time.UTC)))
	require.Equal(t, "2026-12-07T10:00:00Z", FormatStatusAvailabilitySince(time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)))
}

func TestStatusAvailabilityPlatformVisibilitySwitch(t *testing.T) {
	prevAgy := domain.CurrentAntigravitySwitches()
	prevGrok := domain.CurrentGrokSwitches()
	t.Cleanup(func() {
		domain.SetAntigravitySwitches(prevAgy)
		domain.SetGrokSwitches(prevGrok)
	})

	data := &StatusAvailabilityData{
		Tiers: []StatusAvailabilityTierRef{
			{GroupID: 9, Platform: PlatformAnthropic, Name: "Pro"},
			{GroupID: 16, Platform: PlatformOpenAI, Name: "Codex Plus"},
			{GroupID: 20, Platform: PlatformAntigravity, Name: "Antigravity Pro"},
			{GroupID: 22, Platform: PlatformGrok, Name: "Grok Pro"},
		},
	}
	reader := &availabilityReader{data: data}
	svc, _, now := newAvailabilityService(t, availabilityOnSettings(), reader)

	domain.SetAntigravitySwitches(domain.AntigravitySwitches{})
	domain.SetGrokSwitches(domain.GrokSwitches{})
	out, err := svc.Get(context.Background())
	require.NoError(t, err)
	require.Len(t, out.Tiers, 2)
	require.Equal(t, PlatformAnthropic, out.Tiers[0].Platform)
	require.Equal(t, PlatformOpenAI, out.Tiers[1].Platform)

	// Enabling AGY visibility invalidates the snapshot after settings TTL (2s).
	domain.SetAntigravitySwitches(domain.AntigravitySwitches{PlatformEnabled: true, UserVisibleEnabled: true})
	*now = availabilityAsOf.Add(3 * time.Second)
	out, err = svc.Get(context.Background())
	require.NoError(t, err)
	require.Len(t, out.Tiers, 3)
	require.Equal(t, PlatformAntigravity, out.Tiers[2].Platform)

	// Disabling AGY visibility during a reader failure hides AGY in the fallback snapshot too.
	domain.SetAntigravitySwitches(domain.AntigravitySwitches{})
	reader.err = errors.New("db down")
	*now = availabilityAsOf.Add(6 * time.Second)
	out, err = svc.Get(context.Background())
	require.NoError(t, err)
	require.Len(t, out.Tiers, 2)
	for _, tier := range out.Tiers {
		require.NotEqual(t, PlatformAntigravity, tier.Platform)
	}
}
