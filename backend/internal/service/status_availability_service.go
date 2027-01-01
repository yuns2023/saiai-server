package service

import (
	"context"
	"errors"
	"math"
	"math/rand/v2"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"go.uber.org/zap"
	"golang.org/x/sync/singleflight"
)

// Public availability section of the status page
// (GET /api/v1/status/availability): per public free-pricing tier, 24 UTC
// hourly and 30 UTC daily buckets of the Messages success, capacity-rejected
// and failure rates, and the first-event latency of the successes.
//
// Rates are weighted per (tier, device, UTC minute): every device minute
// weighs 1 in total, split by the minute's own success / capacity / failure
// counts, so one device retrying in a loop weighs as one device minute per
// minute. Device = the request's device hash (StatusDeviceHash), else
// 'k:<api key id>'. Latency is per request (the successes' first_token_ms).
//
// Disclosure: a bucket is colored only with at least 3 distinct observed
// device hashes and 20 (hour) / 100 (day) device minutes; otherwise it is
// no_data with every number null. Latency needs 20 samples from 3 distinct
// device hashes. The current hour and today are partial: their state is
// shown, never a number. Buckets starting before the collection start
// (status_availability_since), and all buckets while Ops monitoring is off
// or its switch cannot be read, are no_data.

// Availability bucket states (contract).
const (
	StatusAvailabilityOK       = "ok"
	StatusAvailabilityDegraded = "degraded"
	StatusAvailabilityMajor    = "major"
	StatusAvailabilityNoData   = "no_data"
)

const (
	StatusAvailabilityHours = 24
	StatusAvailabilityDays  = 30

	statusAvailabilityTTL            = 5 * time.Minute
	statusAvailabilityRefreshTimeout = 10 * time.Second
	statusAvailabilityFailureTTL     = 5 * time.Second
	statusAvailabilityFailureJitter  = 3 * time.Second
	// statusAvailabilityTrustTTL: a failed refresh serves the last good
	// answer (its own generated_at) at most this long after it was read.
	statusAvailabilityTrustTTL       = 10 * time.Minute
	statusAvailabilitySingleflight   = "status_availability"
	statusAvailabilityMinDevices     = 3
	statusAvailabilityHourMinWeight  = 20
	statusAvailabilityDayMinWeight   = 100
	statusAvailabilityLatencySamples = 20
	statusAvailabilityOKRatio        = 0.99
	statusAvailabilityDegradedRatio  = 0.95
	statusAvailabilityRatioEpsilon   = 1e-9
)

// StatusAvailability is one answer of the availability section.
type StatusAvailability struct {
	GeneratedAt   time.Time
	CoverageStart *time.Time
	Tiers         []StatusAvailabilityTier
}

// StatusAvailabilityTier: one public tier, oldest bucket first.
type StatusAvailabilityTier struct {
	ID       int64
	Platform string
	Name     string
	Hours    []StatusAvailabilityBucket
	Days     []StatusAvailabilityBucket
}

// StatusAvailabilityBucket: numbers are nil unless the bucket is closed and
// colored (percentages with one decimal, latency in whole milliseconds).
type StatusAvailabilityBucket struct {
	Start        time.Time
	Partial      bool
	State        string
	SuccessPct   *float64
	CapacityPct  *float64
	ErrorPct     *float64
	LatencyP50Ms *int64
	LatencyP95Ms *int64
}

// StatusAvailabilityQuery is one read: Messages rows with From ≤ created_at
// < To (latency per hour from HourFrom). CatalogOnly reads the tiers only.
type StatusAvailabilityQuery struct {
	From        time.Time
	HourFrom    time.Time
	To          time.Time
	CatalogOnly bool
}

// StatusAvailabilityData is the database part of a refresh (one snapshot).
type StatusAvailabilityData struct {
	Tiers   []StatusAvailabilityTierRef
	Minutes []StatusDeviceMinute
	Latency []StatusLatencyBucket
}

// StatusAvailabilityTierRef: a public tier in the Key form's order.
type StatusAvailabilityTierRef struct {
	GroupID  int64
	Platform string
	Name     string
}

// StatusDeviceMinute: the final outcome counts of one device in one UTC
// minute of one tier (rows of both log tables may share a key; they add up).
type StatusDeviceMinute struct {
	GroupID int64
	// Device: the device hash, or "k:<api key id>" when the row had none.
	Device string
	// Hashed: Device is a real device hash (counted by the disclosure
	// threshold); false for the Key fallback.
	Hashed   bool
	Minute   int64 // unix minutes
	Success  int64
	Capacity int64
	Failure  int64
}

// StatusLatencyBucket: first-event latency of the successes of one tier in
// one UTC hour (Hourly) or day.
type StatusLatencyBucket struct {
	GroupID int64
	Hourly  bool
	Start   time.Time
	Samples int64
	// Devices: distinct non-null device hashes among the samples.
	Devices int64
	P50     float64
	P95     float64
}

// StatusAvailabilityReader reads the catalog and the aggregates in one
// read-only snapshot.
type StatusAvailabilityReader interface {
	LoadStatusAvailability(ctx context.Context, q StatusAvailabilityQuery) (*StatusAvailabilityData, error)
}

// statusAvailabilityInputs: the settings an answer was computed with; an
// answer is reused only for the same inputs.
type statusAvailabilityInputs struct {
	collecting         bool
	since              time.Time // zero = no collection start
	antigravityVisible bool
	grokVisible        bool
}

func (a statusAvailabilityInputs) equal(b statusAvailabilityInputs) bool {
	return a.collecting == b.collecting &&
		a.since.Equal(b.since) &&
		a.antigravityVisible == b.antigravityVisible &&
		a.grokVisible == b.grokVisible
}

func (a statusAvailabilityInputs) platformVisible(platform string) bool {
	switch platform {
	case PlatformAntigravity:
		return a.antigravityVisible
	case PlatformGrok:
		return a.grokVisible
	default:
		return true
	}
}

type statusAvailabilitySettings struct {
	enabled  bool
	inputs   statusAvailabilityInputs
	loadedAt time.Time
}

type statusAvailabilitySnapshot struct {
	answer *StatusAvailability
	// catalog: the tier list of the last successful read (no_data answers
	// after a failed read).
	catalog     []StatusAvailabilityTierRef
	inputs      statusAvailabilityInputs
	readAt      time.Time // when the catalog was read (trust window)
	expiresAt   time.Time
	unavailable bool
}

// StatusAvailabilityService answers the availability section.
type StatusAvailabilityService struct {
	settingRepo SettingRepository
	reader      StatusAvailabilityReader
	cfg         *config.Config
	now         func() time.Time

	settingsMu    sync.Mutex
	settingsCache *statusAvailabilitySettings
	settingsSF    singleflight.Group

	snapshot atomic.Pointer[statusAvailabilitySnapshot]
	lastGood atomic.Pointer[statusAvailabilitySnapshot]
	sf       singleflight.Group
	lastWarn sync.Map // event -> *atomic.Int64 (unix seconds)
}

// NewStatusAvailabilityService builds the availability service.
func NewStatusAvailabilityService(settingRepo SettingRepository, reader StatusAvailabilityReader, cfg *config.Config) *StatusAvailabilityService {
	return &StatusAvailabilityService{settingRepo: settingRepo, reader: reader, cfg: cfg, now: time.Now}
}

// Get answers one request. The switches are read first (2 s cache, a failed
// read is a 503, never a cached answer); the answer is shared by all requests
// of the process for 5 minutes.
func (s *StatusAvailabilityService) Get(ctx context.Context) (*StatusAvailability, error) {
	st, err := s.loadSettings(ctx)
	if err != nil {
		s.warn("status_availability.settings_unreadable", err)
		return nil, ErrStatusUnavailable
	}
	if !st.enabled {
		return nil, ErrStatusPageDisabled
	}
	snap, err := s.currentSnapshot(ctx, st.inputs)
	if err != nil {
		return nil, err
	}
	if snap.unavailable || snap.answer == nil {
		return nil, ErrStatusUnavailable
	}
	return cloneStatusAvailability(snap.answer), nil
}

// loadSettings reads both switches, the Ops monitoring switch and the
// collection start (2 s cache, one read per replica at a time with its own
// timeout).
func (s *StatusAvailabilityService) loadSettings(ctx context.Context) (*statusAvailabilitySettings, error) {
	now := s.now()
	s.settingsMu.Lock()
	cached := s.settingsCache
	s.settingsMu.Unlock()
	if cached != nil {
		if age := now.Sub(cached.loadedAt); age >= 0 && age < statusSettingsTTL {
			return cached, nil
		}
	}
	// The read, the parse and the publish all run inside the flight: a
	// waiter never publishes an older result over a newer one.
	ch := s.settingsSF.DoChan("settings", func() (any, error) {
		s.settingsMu.Lock()
		cached := s.settingsCache
		s.settingsMu.Unlock()
		if cached != nil {
			if age := s.now().Sub(cached.loadedAt); age >= 0 && age < statusSettingsTTL {
				return cached, nil
			}
		}
		readCtx, cancel := context.WithTimeout(context.Background(), statusSettingsReadTimeout)
		defer cancel()
		readAt := s.now()
		values, err := s.settingRepo.GetMultiple(readCtx, []string{
			SettingKeyStatusPageEnabled, SettingKeyStatusAvailabilityEnabled,
			SettingKeyOpsMonitoringEnabled, SettingKeyStatusAvailabilitySince,
		})
		if err != nil {
			return nil, err
		}
		st := s.parseSettings(values, readAt)
		s.settingsMu.Lock()
		s.settingsCache = st
		s.settingsMu.Unlock()
		return st, nil
	})
	timer := time.NewTimer(statusSettingsReadTimeout)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		return nil, context.DeadlineExceeded
	case res := <-ch:
		if res.Err != nil {
			return nil, res.Err
		}
		st, ok := res.Val.(*statusAvailabilitySettings)
		if !ok || st == nil {
			return nil, errors.New("status availability settings: unexpected result")
		}
		return st, nil
	}
}

func (s *StatusAvailabilityService) parseSettings(values map[string]string, loadedAt time.Time) *statusAvailabilitySettings {
	st := &statusAvailabilitySettings{
		enabled:  values[SettingKeyStatusPageEnabled] == "true" && values[SettingKeyStatusAvailabilityEnabled] == "true",
		loadedAt: loadedAt,
	}
	// Collection: the config hard switch and the Ops monitoring switch (a
	// missing key is the site default, on). Anything else is no_data.
	st.inputs.collecting = (s.cfg == nil || s.cfg.Ops.Enabled) && !isFalseSettingValue(values[SettingKeyOpsMonitoringEnabled])
	st.inputs.antigravityVisible = domain.AntigravityUserVisible()
	st.inputs.grokVisible = domain.GrokUserVisible()
	if raw := strings.TrimSpace(values[SettingKeyStatusAvailabilitySince]); raw != "" {
		if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
			st.inputs.since = t.UTC()
		} else {
			s.warn("status_availability.since_invalid", err)
		}
	}
	return st
}

// currentSnapshot returns the cached answer when it is valid for these
// inputs, else refreshes once per process (singleflight; the refresh has its
// own timeout, not the request's).
func (s *StatusAvailabilityService) currentSnapshot(ctx context.Context, inputs statusAvailabilityInputs) (*statusAvailabilitySnapshot, error) {
	snap, err := s.flightSnapshot(ctx, inputs)
	if err != nil || snap.inputs.equal(inputs) {
		return snap, err
	}
	// The flight this request joined ran for other inputs (a switch changed
	// in between): once more for these inputs.
	snap, err = s.flightSnapshot(ctx, inputs)
	if err != nil || snap.inputs.equal(inputs) {
		return snap, err
	}
	// Still not for these inputs: never their numbers.
	return s.noDataSnapshot(snap, inputs), nil
}

func (s *StatusAvailabilityService) flightSnapshot(ctx context.Context, inputs statusAvailabilityInputs) (*statusAvailabilitySnapshot, error) {
	if snap := s.validSnapshot(inputs); snap != nil {
		return snap, nil
	}
	ch := s.sf.DoChan(statusAvailabilitySingleflight, func() (any, error) {
		// Re-check: another flight may have finished meanwhile.
		if snap := s.validSnapshot(inputs); snap != nil {
			return snap, nil
		}
		refreshCtx, cancel := context.WithTimeout(context.Background(), statusAvailabilityRefreshTimeout)
		defer cancel()
		snap := s.refresh(refreshCtx, inputs)
		s.snapshot.Store(snap)
		return snap, nil
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-ch:
		snap, ok := res.Val.(*statusAvailabilitySnapshot)
		if res.Err != nil || !ok || snap == nil {
			return nil, ErrStatusUnavailable
		}
		return snap, nil
	}
}

func (s *StatusAvailabilityService) validSnapshot(inputs statusAvailabilityInputs) *statusAvailabilitySnapshot {
	snap := s.snapshot.Load()
	if snap == nil || !snap.inputs.equal(inputs) || !s.now().Before(snap.expiresAt) {
		return nil
	}
	return snap
}

// refresh reads and computes one answer. A failed read keeps the last good
// answer (with its own generated_at) for at most statusAvailabilityTrustTTL
// after it was read, retried after a short backoff; with no trusted copy
// the answer is unavailable (503).
func (s *StatusAvailabilityService) refresh(ctx context.Context, inputs statusAvailabilityInputs) *statusAvailabilitySnapshot {
	asOf := s.now()
	w := statusAvailabilityWindows(asOf)
	q := StatusAvailabilityQuery{From: w.dayStart, HourFrom: w.hourStart, To: asOf, CatalogOnly: !inputs.collecting || inputs.since.IsZero()}
	if q.From.Before(inputs.since) {
		q.From = inputs.since
	}
	if q.HourFrom.Before(inputs.since) {
		q.HourFrom = inputs.since
	}
	data, err := s.reader.LoadStatusAvailability(ctx, q)
	if err == nil && data == nil {
		err = errors.New("status availability: empty read")
	}
	if err != nil {
		s.warn("status_availability.refresh_failed", err)
		// Trust and backoff run from when the failure is seen (a slow read
		// must not stretch the trust window or use up its own backoff).
		return s.failedSnapshot(s.now(), inputs)
	}
	snap := &statusAvailabilitySnapshot{
		answer:    buildStatusAvailability(asOf, inputs, data),
		catalog:   append([]StatusAvailabilityTierRef(nil), data.Tiers...),
		inputs:    inputs,
		readAt:    asOf,
		expiresAt: asOf.Add(statusAvailabilityTTL),
	}
	s.lastGood.Store(snap)
	return snap
}

func (s *StatusAvailabilityService) failedSnapshot(now time.Time, inputs statusAvailabilityInputs) *statusAvailabilitySnapshot {
	jitter := time.Duration(rand.Int64N(int64(statusAvailabilityFailureJitter)))
	expiresAt := now.Add(statusAvailabilityFailureTTL + jitter)
	good := s.lastGood.Load()
	if good == nil || now.Sub(good.readAt) > statusAvailabilityTrustTTL || good.answer == nil {
		return &statusAvailabilitySnapshot{inputs: inputs, expiresAt: expiresAt, unavailable: true}
	}
	if deadline := good.readAt.Add(statusAvailabilityTrustTTL); expiresAt.After(deadline) {
		expiresAt = deadline
	}
	if !good.inputs.equal(inputs) {
		// The switches changed since the last good read: its catalog with
		// every bucket no_data, never its numbers.
		snap := s.noDataSnapshot(good, inputs)
		snap.expiresAt = expiresAt
		return snap
	}
	return &statusAvailabilitySnapshot{
		answer: good.answer, catalog: good.catalog, inputs: inputs,
		readAt: good.readAt, expiresAt: expiresAt,
	}
}

// noDataSnapshot is from's tier list with every bucket no_data for inputs,
// stamped with from's own time (never cached beyond from's expiry).
func (s *StatusAvailabilityService) noDataSnapshot(from *statusAvailabilitySnapshot, inputs statusAvailabilityInputs) *statusAvailabilitySnapshot {
	if from == nil || from.unavailable || from.answer == nil {
		return &statusAvailabilitySnapshot{inputs: inputs, unavailable: true}
	}
	noDataInputs := statusAvailabilityInputs{
		since:              inputs.since,
		antigravityVisible: inputs.antigravityVisible,
		grokVisible:        inputs.grokVisible,
	}
	answer := buildStatusAvailability(from.answer.GeneratedAt, noDataInputs, &StatusAvailabilityData{Tiers: from.catalog})
	return &statusAvailabilitySnapshot{
		answer: answer, catalog: from.catalog, inputs: inputs,
		readAt: from.readAt, expiresAt: from.expiresAt,
	}
}

type statusAvailabilityWindow struct {
	hourStart time.Time // first of the 24 hourly buckets
	dayStart  time.Time // first of the 30 daily buckets (UTC midnight)
}

func statusAvailabilityWindows(asOf time.Time) statusAvailabilityWindow {
	u := asOf.UTC()
	hour := u.Truncate(time.Hour)
	day := time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
	return statusAvailabilityWindow{
		hourStart: hour.Add(-time.Duration(StatusAvailabilityHours-1) * time.Hour),
		dayStart:  day.AddDate(0, 0, -(StatusAvailabilityDays - 1)),
	}
}

// statusBucketAcc accumulates one bucket: the three weights (each device
// minute adds 1 in total) and the distinct real device hashes.
type statusBucketAcc struct {
	success, capacity, failure float64
	deviceMinutes              int64
	hashes                     map[string]struct{}
}

func (a *statusBucketAcc) add(dev string, hashed bool, ws, wc, wf float64) {
	a.success += ws
	a.capacity += wc
	a.failure += wf
	a.deviceMinutes++
	if hashed {
		if a.hashes == nil {
			a.hashes = make(map[string]struct{})
		}
		a.hashes[dev] = struct{}{}
	}
}

type statusDeviceMinuteKey struct {
	group  int64
	device string
	minute int64
}

type statusDeviceMinuteCounts struct {
	hashed                     bool
	success, capacity, failure int64
}

type statusLatencyKey struct {
	group  int64
	hourly bool
	start  int64
}

// buildStatusAvailability computes the answer of one read. The order is
// fixed: both tables are merged per (tier, device, UTC minute) into three
// counts, each device minute is split into three weights summing to 1
// (non-integer division), and only then are the weights summed per hour and
// per day; device counts are taken per final bucket.
func buildStatusAvailability(asOf time.Time, inputs statusAvailabilityInputs, data *StatusAvailabilityData) *StatusAvailability {
	w := statusAvailabilityWindows(asOf)
	out := &StatusAvailability{GeneratedAt: asOf, Tiers: make([]StatusAvailabilityTier, 0, len(data.Tiers))}
	if !inputs.since.IsZero() {
		v := inputs.since
		out.CoverageStart = &v
	}
	visibleTiers := make([]StatusAvailabilityTierRef, 0, len(data.Tiers))
	for _, t := range data.Tiers {
		if inputs.platformVisible(statusTierPlatform(t.Platform)) {
			visibleTiers = append(visibleTiers, t)
		}
	}
	tierIndex := make(map[int64]int, len(visibleTiers))
	for i, t := range visibleTiers {
		tierIndex[t.GroupID] = i
	}
	hours := make([][StatusAvailabilityHours]statusBucketAcc, len(visibleTiers))
	days := make([][StatusAvailabilityDays]statusBucketAcc, len(visibleTiers))

	merged := make(map[statusDeviceMinuteKey]*statusDeviceMinuteCounts, len(data.Minutes))
	for _, m := range data.Minutes {
		if _, ok := tierIndex[m.GroupID]; !ok || m.Device == "" {
			continue
		}
		k := statusDeviceMinuteKey{group: m.GroupID, device: m.Device, minute: m.Minute}
		c := merged[k]
		if c == nil {
			c = &statusDeviceMinuteCounts{}
			merged[k] = c
		}
		c.hashed = c.hashed || m.Hashed
		c.success += nonNegativeCount(m.Success)
		c.capacity += nonNegativeCount(m.Capacity)
		c.failure += nonNegativeCount(m.Failure)
	}
	hourStart, dayStart := w.hourStart.Unix(), w.dayStart.Unix()
	for k, c := range merged {
		n := c.success + c.capacity + c.failure
		if n <= 0 {
			continue
		}
		ws := float64(c.success) / float64(n)
		wc := float64(c.capacity) / float64(n)
		wf := float64(c.failure) / float64(n)
		ti := tierIndex[k.group]
		sec := k.minute * 60
		if hi := floorDiv(sec-hourStart, 3600); hi >= 0 && hi < StatusAvailabilityHours {
			hours[ti][hi].add(k.device, c.hashed, ws, wc, wf)
		}
		if di := floorDiv(sec-dayStart, 86400); di >= 0 && di < StatusAvailabilityDays {
			days[ti][di].add(k.device, c.hashed, ws, wc, wf)
		}
	}
	latency := make(map[statusLatencyKey]StatusLatencyBucket, len(data.Latency))
	for _, l := range data.Latency {
		latency[statusLatencyKey{group: l.GroupID, hourly: l.Hourly, start: l.Start.Unix()}] = l
	}

	for i, t := range visibleTiers {
		tier := StatusAvailabilityTier{
			ID: t.GroupID, Platform: statusTierPlatform(t.Platform), Name: t.Name,
			Hours: make([]StatusAvailabilityBucket, StatusAvailabilityHours),
			Days:  make([]StatusAvailabilityBucket, StatusAvailabilityDays),
		}
		for h := 0; h < StatusAvailabilityHours; h++ {
			start := w.hourStart.Add(time.Duration(h) * time.Hour)
			lat, hasLat := latency[statusLatencyKey{group: t.GroupID, hourly: true, start: start.Unix()}]
			tier.Hours[h] = statusAvailabilityBucket(start, h == StatusAvailabilityHours-1, inputs, &hours[i][h], statusAvailabilityHourMinWeight, lat, hasLat)
		}
		for d := 0; d < StatusAvailabilityDays; d++ {
			start := w.dayStart.AddDate(0, 0, d)
			lat, hasLat := latency[statusLatencyKey{group: t.GroupID, hourly: false, start: start.Unix()}]
			tier.Days[d] = statusAvailabilityBucket(start, d == StatusAvailabilityDays-1, inputs, &days[i][d], statusAvailabilityDayMinWeight, lat, hasLat)
		}
		out.Tiers = append(out.Tiers, tier)
	}
	return out
}

func statusAvailabilityBucket(start time.Time, partial bool, inputs statusAvailabilityInputs, acc *statusBucketAcc, minWeight int64, lat StatusLatencyBucket, hasLat bool) StatusAvailabilityBucket {
	b := StatusAvailabilityBucket{Start: start, Partial: partial, State: StatusAvailabilityNoData}
	// Not collecting, no collection start, or the bucket starts before it
	// (a bucket that spans the start is grey as a whole).
	if !inputs.collecting || inputs.since.IsZero() || start.Before(inputs.since) {
		return b
	}
	if len(acc.hashes) < statusAvailabilityMinDevices || acc.deviceMinutes < minWeight {
		return b
	}
	total := acc.success + acc.capacity + acc.failure
	if total <= 0 {
		return b
	}
	ratio := acc.success / total
	// The weights are sums of fractions: an exact 99% or 95% may come out a
	// few ulps short, so the cut-offs allow a tiny tolerance.
	switch {
	case ratio >= statusAvailabilityOKRatio-statusAvailabilityRatioEpsilon:
		b.State = StatusAvailabilityOK
	case ratio >= statusAvailabilityDegradedRatio-statusAvailabilityRatioEpsilon:
		b.State = StatusAvailabilityDegraded
	default:
		b.State = StatusAvailabilityMajor
	}
	if partial {
		// Partial buckets: the color only.
		return b
	}
	// The success rate is truncated (never shown as 99.0% for a 98.96%
	// degraded bucket); the other two are rounded.
	b.SuccessPct = floatPtr(math.Floor(ratio*1000+1e-9) / 10)
	b.CapacityPct = floatPtr(math.Round(acc.capacity/total*1000) / 10)
	b.ErrorPct = floatPtr(math.Round(acc.failure/total*1000) / 10)
	if hasLat && lat.Samples >= statusAvailabilityLatencySamples && lat.Devices >= statusAvailabilityMinDevices &&
		validStatusLatency(lat.P50) && validStatusLatency(lat.P95) {
		p50, p95 := int64(math.Round(lat.P50)), int64(math.Round(lat.P95))
		b.LatencyP50Ms, b.LatencyP95Ms = &p50, &p95
	}
	return b
}

func validStatusLatency(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0
}

func floatPtr(v float64) *float64 { return &v }

func nonNegativeCount(v int64) int64 {
	if v < 0 {
		return 0
	}
	return v
}

func floorDiv(a, b int64) int64 {
	q := a / b
	if (a%b != 0) && ((a < 0) != (b < 0)) {
		q--
	}
	return q
}

func cloneStatusAvailability(a *StatusAvailability) *StatusAvailability {
	out := *a
	if a.CoverageStart != nil {
		v := *a.CoverageStart
		out.CoverageStart = &v
	}
	out.Tiers = make([]StatusAvailabilityTier, len(a.Tiers))
	for i, t := range a.Tiers {
		t.Hours = append([]StatusAvailabilityBucket(nil), t.Hours...)
		t.Days = append([]StatusAvailabilityBucket(nil), t.Days...)
		out.Tiers[i] = t
	}
	return &out
}

// warn logs each event at most once per hour per replica.
func (s *StatusAvailabilityService) warn(event string, err error) {
	now := s.now().Unix()
	v, _ := s.lastWarn.LoadOrStore(event, new(atomic.Int64))
	lastWarn, ok := v.(*atomic.Int64)
	if !ok {
		return
	}
	last := lastWarn.Load()
	if last != 0 && now-last < int64(statusWarnInterval/time.Second) {
		return
	}
	if !lastWarn.CompareAndSwap(last, now) {
		return
	}
	fields := []zap.Field{zap.String("event", event)}
	if err != nil && !errors.Is(err, context.Canceled) {
		fields = append(fields, zap.Error(err))
	}
	logger.L().Warn("status availability degraded", fields...)
}
