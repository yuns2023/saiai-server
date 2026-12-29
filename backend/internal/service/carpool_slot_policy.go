package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

const CarpoolNextMaintenanceKey = "claude_oauth_carpool_next_maintenance_at"
const CarpoolInitialMaintenanceKey = "claude_oauth_carpool_initial_maintenance_at"
const CarpoolMaintenanceGenerationKey = "claude_oauth_carpool_maintenance_generation"
const CarpoolPauseWindowsKey = "claude_oauth_carpool_pause_windows"

const (
	maxCarpoolPauseWindows             = 16
	carpoolPauseWindowRetentionSeconds = 30 * 24 * 3600
)

// CarpoolPauseWindow records a closed [Start, End] Unix-second interval during
// which the account was paused (e.g. rate-limited) and should not accrue
// carpool device idle eviction time.
type CarpoolPauseWindow struct {
	Start int64 `json:"start"`
	End   int64 `json:"end"`
}

// CarpoolEvictIdleHoursKey limits cycle evictions to devices unused for at
// least this many hours. Absent means DefaultCarpoolEvictIdleHours; an
// explicit 0 removes the restriction (the pre-existing behavior).
const CarpoolEvictIdleHoursKey = "claude_oauth_carpool_maintenance_evict_idle_hours"
const DefaultCarpoolEvictIdleHours = 24

// carpoolDecimalPattern is the decimal number syntax shared with the frontend
// normalizeCarpoolEvictIdleHours.
var carpoolDecimalPattern = regexp.MustCompile(`^[+-]?(\d+(\.\d*)?|\.\d+)([eE][+-]?\d+)?$`)

type CarpoolAdmissionPolicy struct {
	Generation string
	Admissions int
	InitialDue string
	// EvictIdleHours: a cycle reset only evicts records whose last use is at
	// least this many hours old; when none qualify, nothing is evicted that
	// cycle. 0 = any record may be evicted.
	EvictIdleHours int
	// PauseWindows holds recent account pause intervals (Unix seconds) whose
	// overlap with [lastSeenAt, now] is excluded from idle eviction time.
	PauseWindows []CarpoolPauseWindow
}

// CarpoolAdmissionCache keeps admission accounting atomic with device registration.
type CarpoolAdmissionCache interface {
	GetOrCreateCarpoolDeviceWithPolicy(context.Context, int64, string, ClientHints, int, int64, CarpoolAdmissionPolicy) (*CarpoolDeviceRecord, error)
	CarpoolAdmissionsRemaining(context.Context, int64, CarpoolAdmissionPolicy) (int, error)
}

func (a *Account) CarpoolAdmissionPolicy() CarpoolAdmissionPolicy {
	generation := a.getExtraString(CarpoolMaintenanceGenerationKey)
	if generation == "" {
		generation = "00000000000000000000"
	}
	return CarpoolAdmissionPolicy{
		Generation:     generation,
		Admissions:     a.GetCarpoolAdmissionsPerCycle(),
		InitialDue:     a.getExtraString(CarpoolInitialMaintenanceKey),
		EvictIdleHours: a.GetCarpoolEvictIdleHours(),
		PauseWindows:   a.GetCarpoolPauseWindows(),
	}
}

// GetCarpoolPauseWindows decodes the account's recorded rate-limit pause
// windows from accounts.extra. Malformed entries are ignored safely.
func (a *Account) GetCarpoolPauseWindows() []CarpoolPauseWindow {
	if a == nil || a.Extra == nil {
		return nil
	}
	raw, ok := a.Extra[CarpoolPauseWindowsKey]
	if !ok || raw == nil {
		return nil
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return nil
	}
	var windows []CarpoolPauseWindow
	if err := json.Unmarshal(encoded, &windows); err != nil {
		return nil
	}
	return normalizeCarpoolPauseWindows(windows, 0)
}

func normalizeCarpoolPauseWindows(windows []CarpoolPauseWindow, cutoffUnix int64) []CarpoolPauseWindow {
	if len(windows) == 0 {
		return nil
	}
	valid := make([]CarpoolPauseWindow, 0, len(windows))
	for _, w := range windows {
		if w.End <= w.Start {
			continue
		}
		if cutoffUnix > 0 && w.End <= cutoffUnix {
			continue
		}
		valid = append(valid, w)
	}
	if len(valid) == 0 {
		return nil
	}
	sort.Slice(valid, func(i, j int) bool {
		if valid[i].Start != valid[j].Start {
			return valid[i].Start < valid[j].Start
		}
		return valid[i].End < valid[j].End
	})
	merged := make([]CarpoolPauseWindow, 0, len(valid))
	for _, w := range valid {
		if n := len(merged); n > 0 && w.Start <= merged[n-1].End {
			if w.End > merged[n-1].End {
				merged[n-1].End = w.End
			}
			continue
		}
		merged = append(merged, w)
	}
	if len(merged) > maxCarpoolPauseWindows {
		merged = merged[len(merged)-maxCarpoolPauseWindows:]
	}
	return merged
}

// MergeCarpoolPauseWindow merges [startUnix, endUnix] into windows, drops
// intervals older than 30 days relative to nowUnix, collapses overlaps, and
// caps the list to the newest maxCarpoolPauseWindows entries.
func MergeCarpoolPauseWindow(windows []CarpoolPauseWindow, startUnix, endUnix, nowUnix int64) []CarpoolPauseWindow {
	combined := make([]CarpoolPauseWindow, 0, len(windows)+1)
	combined = append(combined, windows...)
	if endUnix > startUnix {
		combined = append(combined, CarpoolPauseWindow{Start: startUnix, End: endUnix})
	}
	cutoff := int64(0)
	if nowUnix > carpoolPauseWindowRetentionSeconds {
		cutoff = nowUnix - carpoolPauseWindowRetentionSeconds
	}
	return normalizeCarpoolPauseWindows(combined, cutoff)
}

// CarpoolPauseOverlapSeconds computes the total overlap in seconds between
// [lastSeenAt, now] and windows. Invalid (End <= Start), unsorted, and
// overlapping intervals are handled safely.
func CarpoolPauseOverlapSeconds(lastSeenAt, now int64, windows []CarpoolPauseWindow) int64 {
	if now <= lastSeenAt || len(windows) == 0 {
		return 0
	}
	normalized := normalizeCarpoolPauseWindows(windows, 0)
	var total int64
	for _, w := range normalized {
		if w.End <= lastSeenAt {
			continue
		}
		if w.Start >= now {
			break
		}
		start := lastSeenAt
		if w.Start > start {
			start = w.Start
		}
		end := now
		if w.End < end {
			end = w.End
		}
		if end > start {
			total += end - start
		}
	}
	return total
}

// GetCarpoolEvictIdleHours returns the minimum idle time (hours, 0–720) a
// registered device needs before a cycle reset may evict it.
func (a *Account) GetCarpoolEvictIdleHours() int {
	if a == nil || a.Extra == nil {
		return DefaultCarpoolEvictIdleHours
	}
	var f float64
	switch v := a.Extra[CarpoolEvictIdleHoursKey].(type) {
	case float64:
		f = v
	case float32:
		f = float64(v)
	case int:
		f = float64(v)
	case int64:
		f = float64(v)
	case json.Number:
		parsed, err := v.Float64()
		if err != nil {
			return DefaultCarpoolEvictIdleHours
		}
		f = parsed
	case string:
		// Only plain decimal strings count, matching the admin dialog; an
		// unparseable, blank or prefixed (0x/0b/inf) value must not silently
		// lift the restriction.
		// ASCII whitespace only: Go and JS disagree on Unicode spaces.
		trimmed := strings.Trim(v, " \t\n\r")
		if !carpoolDecimalPattern.MatchString(trimmed) {
			return DefaultCarpoolEvictIdleHours
		}
		parsed, err := strconv.ParseFloat(trimmed, 64)
		if err != nil {
			return DefaultCarpoolEvictIdleHours
		}
		f = parsed
	default:
		// Absent, null, booleans and other JSON types keep the default.
		return DefaultCarpoolEvictIdleHours
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return DefaultCarpoolEvictIdleHours
	}
	return int(math.Min(720, math.Max(0, f)))
}

// The legacy enable flag remains wire-compatible; expansion is no longer performed.
func (a *Account) GetCarpoolMaintenanceIntervalHours() int {
	n := a.getExtraInt("claude_oauth_carpool_maintenance_interval_hours")
	if n < 1 {
		return 24
	}
	return min(n, 720)
}
func (a *Account) GetCarpoolAdmissionsPerCycle() int {
	n := a.getExtraInt("claude_oauth_carpool_maintenance_admissions_per_cycle")
	if _, configured := a.Extra["claude_oauth_carpool_maintenance_admissions_per_cycle"]; !configured {
		n = a.getExtraInt("claude_oauth_carpool_maintenance_free_slots")
	}
	n = max(0, n)
	return min(n, a.GetClaudeOAuthCarpoolDeviceLimit())
}
func (a *Account) GetCarpoolNextMaintenance() string {
	return a.getExtraString(CarpoolNextMaintenanceKey)
}

// NormalizeCarpoolMaintenance protects the server-owned schedule from submitted
// extras. Enabling reserves first-cycle capacity on the next worker pass.
// Changing the interval retains the full-interval scheduling behavior.
func NormalizeCarpoolMaintenance(a, previous *Account, now time.Time) {
	if a.Extra == nil {
		return
	}
	delete(a.Extra, CarpoolNextMaintenanceKey)
	delete(a.Extra, CarpoolMaintenanceGenerationKey)
	delete(a.Extra, CarpoolInitialMaintenanceKey)
	delete(a.Extra, CarpoolPauseWindowsKey)
	if previous != nil {
		if prevWindows := previous.GetCarpoolPauseWindows(); len(prevWindows) > 0 {
			a.Extra[CarpoolPauseWindowsKey] = prevWindows
		}
	}
	if !a.IsClaudeOAuthCarpoolAutoExpandEnabled() {
		return
	}
	next := ""
	initialDue := ""
	generation := fmt.Sprintf("%020d", now.UnixNano())
	if previous != nil && previous.IsClaudeOAuthCarpoolAutoExpandEnabled() && previous.GetCarpoolMaintenanceIntervalHours() == a.GetCarpoolMaintenanceIntervalHours() {
		next = previous.GetCarpoolNextMaintenance()
		initialDue = previous.getExtraString(CarpoolInitialMaintenanceKey)
		generation = previous.CarpoolAdmissionPolicy().Generation
	}
	if previous == nil || !previous.IsClaudeOAuthCarpoolAutoExpandEnabled() {
		next = now.UTC().Format(time.RFC3339)
		initialDue = next
	}
	if _, err := time.Parse(time.RFC3339, next); err != nil {
		next = now.UTC().Add(time.Duration(a.GetCarpoolMaintenanceIntervalHours()) * time.Hour).Format(time.RFC3339)
	}
	a.Extra[CarpoolInitialMaintenanceKey] = initialDue
	a.Extra[CarpoolNextMaintenanceKey] = next
	a.Extra[CarpoolMaintenanceGenerationKey] = generation
}

type carpoolScheduleRepository interface {
	AdvanceCarpoolMaintenance(context.Context, int64, string, string) error
}
type carpoolPauseWindowRepository interface {
	RecordCarpoolPauseWindow(context.Context, int64, int64, int64) error
}
type carpoolSlotCache interface {
	ResetCarpoolAdmissionCycle(context.Context, int64, int, CarpoolAdmissionPolicy, string) (int, error)
}

func (s *CarpoolMaintenanceService) maintainCarpoolSlots(ctx context.Context, account *Account, now time.Time, stats *carpoolMaintenanceStats) error {
	current, err := s.accountRepo.GetByID(ctx, account.ID)
	if err != nil {
		return err
	}
	if !current.IsClaudeOAuthCarpoolAutoExpandEnabled() {
		return nil
	}
	repo, ok := s.accountRepo.(carpoolScheduleRepository)
	if !ok {
		return errors.New("carpool schedule repository unavailable")
	}
	policy := current.CarpoolAdmissionPolicy()
	existingWindows := policy.PauseWindows
	interval := time.Duration(current.GetCarpoolMaintenanceIntervalHours()) * time.Hour
	expected := current.GetCarpoolNextMaintenance()
	due, dueErr := time.Parse(time.RFC3339, expected)
	duePassed := dueErr == nil && !now.Before(due)

	if current.RateLimitedAt != nil && current.RateLimitResetAt != nil {
		startUnix := current.RateLimitedAt.Unix()
		resetUnix := current.RateLimitResetAt.Unix()
		isActiveRateLimit := now.Before(*current.RateLimitResetAt)
		endUnix := resetUnix
		if isActiveRateLimit {
			endUnix = now.Unix()
		}
		if endUnix > startUnix {
			merged := MergeCarpoolPauseWindow(existingWindows, startUnix, endUnix, now.Unix())
			policy.PauseWindows = merged
			// Avoid per-minute row locks and JSONB writes: persist only when the
			// merged list actually changed, and for an ongoing rate limit only at
			// a due-point boundary (completed rate limits persist once when first
			// observed after resetAt).
			if !slices.Equal(existingWindows, merged) && (!isActiveRateLimit || duePassed) {
				if pauseRepo, ok := s.accountRepo.(carpoolPauseWindowRepository); ok {
					_ = pauseRepo.RecordCarpoolPauseWindow(ctx, current.ID, startUnix, endUnix)
				}
			}
		}
	}
	if dueErr != nil {
		// Lazy migration: preserve the actual limit and wait a full interval.
		return repo.AdvanceCarpoolMaintenance(ctx, current.ID, expected, now.UTC().Add(interval).Format(time.RFC3339))
	}
	if !duePassed {
		stats.AlreadyProcessed++
		return nil
	}
	if current.RateLimitResetAt != nil && now.Before(*current.RateLimitResetAt) {
		// Account is currently paused by a rate limit: never evict devices while
		// paused, and defer next_maintenance_at to avoid spinning every minute.
		next := due.Add((now.Sub(due)/interval + 1) * interval).UTC().Format(time.RFC3339)
		if err := repo.AdvanceCarpoolMaintenance(ctx, current.ID, expected, next); err != nil {
			return err
		}
		stats.AlreadyProcessed++
		return nil
	}
	cache, ok := s.cache.(carpoolSlotCache)
	if !ok {
		return errors.New("carpool slot cache unavailable")
	}
	removed, err := cache.ResetCarpoolAdmissionCycle(ctx, current.ID, current.GetClaudeOAuthCarpoolDeviceLimit(), policy, expected)
	if err != nil {
		return err
	}
	// Skip missed periods while retaining the original account's schedule.
	next := due.Add((now.Sub(due)/interval + 1) * interval).UTC().Format(time.RFC3339)
	if err := repo.AdvanceCarpoolMaintenance(ctx, current.ID, expected, next); err != nil {
		return err
	}
	if removed > 0 {
		stats.Rotated++
	} else {
		stats.FreeCapacity++
	}
	return nil
}
