package service

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"go.uber.org/zap"
)

// Carpool upstream device grouping by platform.
//
// With the account switch on, a carpool account sends upstream one device id
// per platform group (OS family + OS major + arch) instead of one per real
// device. Device slots, cycle admissions and everything else keep counting
// real devices; only the device_id inside metadata.user_id changes.
//
// The platform state of a real device lives in its CarpoolDeviceRecord
// (claude_carpool_recorded_v1:<account>), separate from the display-only
// Last* hints, and is changed only inside the admission WATCH transaction:
//
//   - "undecided" (no state) is not "decided empty": a record without state,
//     a request without both valid X-Stainless headers, or a request while
//     the switch is off writes nothing and keeps the first decision open;
//   - a complete self-report (headers valid, body section consistent with
//     them, major known; Linux has no major by design) sets source=self;
//   - otherwise the first decision for a (family, arch) borrows the major of
//     the most recently self-reported admitted device of the same account and
//     platform (source=borrowed), or records an empty major (source=none);
//   - a decided state is re-decided only when both headers are valid and
//     name another (family, arch); a borrowed/none state changes otherwise
//     only by a self-report.

const (
	CarpoolPlatformSourceSelf     = "self"
	CarpoolPlatformSourceBorrowed = "borrowed"
	CarpoolPlatformSourceNone     = "none"

	// ClaudeOAuthCarpoolGroupDeviceIDsKey is the account.extra switch.
	ClaudeOAuthCarpoolGroupDeviceIDsKey = "claude_oauth_carpool_group_device_ids"

	claudeOAuthCarpoolGroupDeviceIDContext = "claude-oauth-device-id:v1-carpool-platform-group"

	carpoolGroupFallbackWarnInterval = time.Hour
)

// CarpoolPlatformInput is what one request may contribute to the platform
// state of its device. nil = leave the state untouched (switch off, or the
// request is not eligible to write: a header missing/unknown, or the body
// section conflicting with the headers).
type CarpoolPlatformInput struct {
	Family string // windows / macos / linux (from X-Stainless-Os)
	Arch   string // x64 / arm64 (from X-Stainless-Arch)
	// SelfReport: the body carried a complete environment section that
	// agrees with the headers and yields a major (Linux: always "").
	SelfReport bool
	Major      string
}

// carpoolPlatformInputFromResult maps one request parse to the state input.
func carpoolPlatformInputFromResult(result claudeDevicePlatformResult) *CarpoolPlatformInput {
	if !isKnownClaudeDeviceFamily(result.HeaderFamily) || !isKnownCarpoolPlatformArch(result.HeaderArch) {
		return nil
	}
	if result.BodyUndetermined || result.BodyConflict || (result.BodyFound && !result.BodyVerified) {
		// A body that cannot be judged (rejected section, overflow without
		// a complete section), conflicts, or cannot be verified against the
		// headers (e.g. "Platform: linux" with "OS Version: FreeBSD 14")
		// never writes platform state (not even a first decision).
		return nil
	}
	in := &CarpoolPlatformInput{Family: result.HeaderFamily, Arch: result.HeaderArch}
	if result.BodyFound && result.Sample.Family == result.HeaderFamily {
		switch {
		case result.HeaderFamily == ClaudeDevicePlatformFamilyLinux:
			in.SelfReport = true
		case isValidCarpoolPlatformMajor(result.HeaderFamily, result.Sample.Major):
			in.SelfReport = true
			in.Major = result.Sample.Major
		}
	}
	return in
}

// CarpoolPlatformInputForRequest is the platform input of one inbound
// request (headers + decoded system/messages); nil = do not touch state.
func CarpoolPlatformInputForRequest(headers http.Header, system any, messages []any) *CarpoolPlatformInput {
	return carpoolPlatformInputFromResult(parseClaudeDevicePlatform(headers, system, messages))
}

func isKnownCarpoolPlatformArch(arch string) bool {
	return arch == ClaudeDevicePlatformArchX64 || arch == ClaudeDevicePlatformArchARM64
}

// isValidCarpoolPlatformMajor: a non-empty major the parser can produce.
func isValidCarpoolPlatformMajor(family, major string) bool {
	switch family {
	case ClaudeDevicePlatformFamilyMacOS:
		for _, known := range claudeDevicePlatformDarwinMajors {
			if major == known {
				return true
			}
		}
	case ClaudeDevicePlatformFamilyWindows:
		return major == "10" || major == "11"
	}
	return false
}

// carpoolPlatformDecided reports a decided state (the first decision has
// been made for the recorded family/arch).
func carpoolPlatformDecided(record *CarpoolDeviceRecord) bool {
	if record == nil || !isKnownClaudeDeviceFamily(record.PlatformFamily) || !isKnownCarpoolPlatformArch(record.PlatformArch) {
		return false
	}
	switch record.PlatformSource {
	case CarpoolPlatformSourceSelf, CarpoolPlatformSourceBorrowed, CarpoolPlatformSourceNone:
		return true
	}
	return false
}

// ApplyCarpoolPlatformState updates the platform state of record (in place)
// for one request. It runs inside the admission transaction after the
// device is known to be admitted. nowMillis (Redis TIME) is called only for
// a self-report; candidates (the admitted records of the same account) is
// called at most once and only for a first decision of a non-Linux
// platform. Errors abort the transaction.
func ApplyCarpoolPlatformState(record *CarpoolDeviceRecord, in *CarpoolPlatformInput, nowMillis func() (int64, error), candidates func() ([]*CarpoolDeviceRecord, error)) error {
	if record == nil || in == nil || !isKnownClaudeDeviceFamily(in.Family) || !isKnownCarpoolPlatformArch(in.Arch) {
		return nil
	}
	if in.SelfReport {
		major := in.Major
		if in.Family == ClaudeDevicePlatformFamilyLinux {
			major = ""
		} else if !isValidCarpoolPlatformMajor(in.Family, major) {
			return nil
		}
		now, err := nowMillis()
		if err != nil {
			return err
		}
		record.PlatformFamily, record.PlatformArch, record.PlatformMajor = in.Family, in.Arch, major
		record.PlatformSource = CarpoolPlatformSourceSelf
		record.PlatformSelfAt = now
		return nil
	}
	if carpoolPlatformDecided(record) && record.PlatformFamily == in.Family && record.PlatformArch == in.Arch {
		// Decided for this platform: obey it (borrowed/none stay fixed
		// until a self-report).
		return nil
	}
	// First decision for this (family, arch).
	record.PlatformFamily, record.PlatformArch = in.Family, in.Arch
	record.PlatformMajor, record.PlatformSource, record.PlatformSelfAt = "", CarpoolPlatformSourceNone, 0
	if in.Family == ClaudeDevicePlatformFamilyLinux {
		return nil
	}
	items, err := candidates()
	if err != nil {
		return err
	}
	if best := bestCarpoolPlatformCandidate(items, record.DeviceKey, in.Family, in.Arch); best != nil {
		record.PlatformMajor = best.PlatformMajor
		record.PlatformSource = CarpoolPlatformSourceBorrowed
	}
	return nil
}

// bestCarpoolPlatformCandidate picks the admitted self-reported record of
// the same platform with the latest self-report (ties: smallest DeviceKey).
// Borrowed/none records are never candidates.
func bestCarpoolPlatformCandidate(items []*CarpoolDeviceRecord, selfKey, family, arch string) *CarpoolDeviceRecord {
	var best *CarpoolDeviceRecord
	for _, item := range items {
		if item == nil || item.DeviceKey == selfKey || item.PlatformSource != CarpoolPlatformSourceSelf {
			continue
		}
		if item.PlatformFamily != family || item.PlatformArch != arch || !isValidCarpoolPlatformMajor(family, item.PlatformMajor) {
			continue
		}
		if best == nil || item.PlatformSelfAt > best.PlatformSelfAt ||
			(item.PlatformSelfAt == best.PlatformSelfAt && item.DeviceKey < best.DeviceKey) {
			best = item
		}
	}
	return best
}

// CarpoolPlatformGroupKey returns family|major|arch of a decided record.
func CarpoolPlatformGroupKey(record *CarpoolDeviceRecord) (string, bool) {
	if !carpoolPlatformDecided(record) {
		return "", false
	}
	return record.PlatformFamily + "|" + record.PlatformMajor + "|" + record.PlatformArch, true
}

// computeOAuthCarpoolGroupDeviceID derives the upstream device id of one
// platform group of one account (never shared across accounts).
func (s *IdentityService) computeOAuthCarpoolGroupDeviceID(accountID int64, groupKey string) string {
	if accountID <= 0 || strings.TrimSpace(groupKey) == "" {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(s.normalizedSecret()))
	_, _ = mac.Write([]byte(claudeOAuthCarpoolGroupDeviceIDContext))
	_, _ = mac.Write([]byte{'\n'})
	_, _ = mac.Write([]byte(strconv.FormatInt(accountID, 10)))
	_, _ = mac.Write([]byte{':'})
	_, _ = mac.Write([]byte(groupKey))
	return hex.EncodeToString(mac.Sum(nil))
}

// carpoolGroupFallbackWarner logs at most one WARN per interval per
// process, counting requests of grouping-enabled accounts that fell back to
// the per-device id because the device platform is unknown.
type carpoolGroupFallbackWarner struct {
	mu       sync.Mutex
	count    int64
	lastWarn time.Time
	now      func() time.Time
	warn     func(count int64, accountID int64)
}

var carpoolGroupFallback = &carpoolGroupFallbackWarner{
	now: time.Now,
	warn: func(count int64, accountID int64) {
		logger.L().Warn("claude oauth carpool device grouping fell back to per-device id (device platform unknown)",
			zap.Int64("count_since_last_warn", count), zap.Int64("last_account_id", accountID))
	},
}

func (w *carpoolGroupFallbackWarner) note(accountID int64) {
	w.mu.Lock()
	w.count++
	now := w.now()
	if !w.lastWarn.IsZero() && now.Sub(w.lastWarn) < carpoolGroupFallbackWarnInterval {
		w.mu.Unlock()
		return
	}
	count := w.count
	w.count = 0
	w.lastWarn = now
	w.mu.Unlock()
	w.warn(count, accountID)
}

// ErrClaudeOAuthCarpoolGroupDeviceIDsNeedLimit rejects enabling upstream
// device grouping on a carpool account with unlimited devices.
var ErrClaudeOAuthCarpoolGroupDeviceIDsNeedLimit = infraerrors.BadRequest(
	"CARPOOL_GROUP_DEVICE_IDS_REQUIRE_DEVICE_LIMIT",
	"claude_oauth_carpool_group_device_ids requires a finite carpool device limit (turn off unlimited devices first)",
)

// validateClaudeOAuthCarpoolGroupDeviceIDs rejects a save that enables
// device grouping on a carpool account with unlimited devices.
func validateClaudeOAuthCarpoolGroupDeviceIDs(account *Account) error {
	if account == nil || account.Extra == nil || !account.IsClaudeOAuthCarpoolUnlimitedDevices() {
		return nil
	}
	if enabled, ok := account.Extra[ClaudeOAuthCarpoolGroupDeviceIDsKey].(bool); ok && enabled {
		return ErrClaudeOAuthCarpoolGroupDeviceIDsNeedLimit
	}
	return nil
}
