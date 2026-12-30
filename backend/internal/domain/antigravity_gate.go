package domain

import (
	"sync/atomic"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

// ErrAntigravityGroupPlatformChange refuses changing the platform of a group
// from or to antigravity: its keys would silently change platform. Create a
// new group instead.
var ErrAntigravityGroupPlatformChange = infraerrors.BadRequest(
	"GROUP_PLATFORM_CHANGE_NOT_ALLOWED",
	"a group cannot be moved to or from the antigravity platform; create a new group instead",
)

// Antigravity is being re-introduced behind runtime switches (PR-G1). Every
// switch is off unless its settings row holds exactly "true"; a missing row, a
// failed read or a process that has not loaded the switches yet all mean off.
// With every switch off the platform behaves exactly as when it was retired.
//
// The switches only ever widen the new, explicitly named antigravity helpers
// below. IsSupportedPlatform, ValidateSupportedPlatform and
// Account.IsSchedulable keep meaning "anthropic or openai": every existing
// Claude/OpenAI path refuses antigravity groups and accounts whatever the
// switches say.

// AntigravityAccountMarkerKey is the credentials key that marks an account
// created by the new Antigravity OAuth flow (PR-G2). Historical antigravity
// rows never carry it; they stay archived (never scheduled, refreshed or
// offered) even with every switch on. Only a JSON boolean true counts.
const AntigravityAccountMarkerKey = "agy_v2"

// AntigravitySwitches are the stored switch values.
type AntigravitySwitches struct {
	// PlatformEnabled restores the platform name: admins may create and edit
	// antigravity groups, and antigravity stops being reported as retired.
	PlatformEnabled bool `json:"platform_enabled"`
	// UserVisibleEnabled lets users see and bind antigravity groups.
	// Requires PlatformEnabled.
	UserVisibleEnabled bool `json:"user_visible_enabled"`
	// SchedulingEnabled lets marked (agy_v2) accounts into the antigravity
	// scheduler buckets and the background token refresh. Requires
	// PlatformEnabled.
	SchedulingEnabled bool `json:"scheduling_enabled"`
	// GatewayEnabled lets the dedicated Antigravity entry (/antigravity/v1internal:*)
	// serve requests (PR-G3). Existing Claude/OpenAI routes still refuse
	// antigravity groups whatever this says. Requires SchedulingEnabled.
	GatewayEnabled bool `json:"gateway_enabled"`
}

// Effective applies the dependencies between the switches.
func (s AntigravitySwitches) Effective() AntigravitySwitches {
	out := AntigravitySwitches{PlatformEnabled: s.PlatformEnabled}
	if !out.PlatformEnabled {
		return out
	}
	out.UserVisibleEnabled = s.UserVisibleEnabled
	out.SchedulingEnabled = s.SchedulingEnabled
	out.GatewayEnabled = s.SchedulingEnabled && s.GatewayEnabled
	return out
}

// antigravitySwitches holds the effective switches of this process; nil means
// not loaded yet (all off).
var antigravitySwitches atomic.Pointer[AntigravitySwitches]

// SetAntigravitySwitches publishes the switches for this process (stored
// values; dependencies are applied here).
func SetAntigravitySwitches(s AntigravitySwitches) {
	eff := s.Effective()
	antigravitySwitches.Store(&eff)
}

// CurrentAntigravitySwitches returns the effective switches of this process.
func CurrentAntigravitySwitches() AntigravitySwitches {
	if p := antigravitySwitches.Load(); p != nil {
		return *p
	}
	return AntigravitySwitches{}
}

// AntigravityPlatformEnabled reports whether antigravity groups may be written.
func AntigravityPlatformEnabled() bool { return CurrentAntigravitySwitches().PlatformEnabled }

// AntigravityUserVisible reports whether users may see and bind antigravity groups.
func AntigravityUserVisible() bool { return CurrentAntigravitySwitches().UserVisibleEnabled }

// AntigravitySchedulingEnabled reports whether marked antigravity accounts may
// be bucketed and refreshed.
func AntigravitySchedulingEnabled() bool { return CurrentAntigravitySwitches().SchedulingEnabled }

// AntigravityGatewayEnabled reports whether the dedicated Antigravity gateway
// endpoints may serve requests (requires SchedulingEnabled -> PlatformEnabled).
func AntigravityGatewayEnabled() bool { return CurrentAntigravitySwitches().GatewayEnabled }

// IsGroupWritablePlatform reports whether a group may be created on platform
// (or keep platform on update): anthropic and openai always, antigravity
// only while AntigravityPlatformEnabled is on, grok only while
// GrokPlatformEnabled is on.
func IsGroupWritablePlatform(platform string) bool {
	if IsSupportedPlatform(platform) {
		return true
	}
	if platform == PlatformAntigravity {
		return AntigravityPlatformEnabled()
	}
	return platform == PlatformGrok && GrokPlatformEnabled()
}

// ValidateGroupWritablePlatform is ValidateSupportedPlatform for group writes.
func ValidateGroupWritablePlatform(platform string) error {
	if IsGroupWritablePlatform(platform) {
		return nil
	}
	return ValidateSupportedPlatform(platform)
}

// IsGroupPlatformUserVisible reports whether a group of platform may be listed
// to or bound by users. Antigravity and Grok are gated by their respective
// UserVisibleEnabled switches; other platforms keep their previous behavior.
func IsGroupPlatformUserVisible(platform string) bool {
	switch platform {
	case PlatformAntigravity:
		return AntigravityUserVisible()
	case PlatformGrok:
		return GrokUserVisible()
	default:
		return true
	}
}

// HasAntigravityAccountMarker reports whether credentials carry the agy_v2
// marker as a JSON boolean true.
func HasAntigravityAccountMarker(credentials map[string]any) bool {
	v, ok := credentials[AntigravityAccountMarkerKey].(bool)
	return ok && v
}

// IsAntigravityAccountUsable reports whether an account may enter antigravity
// scheduling or refresh: platform antigravity, SchedulingEnabled on and the
// agy_v2 marker present. Historical rows (no marker) are never usable.
func IsAntigravityAccountUsable(platform string, credentials map[string]any) bool {
	return platform == PlatformAntigravity && AntigravitySchedulingEnabled() && HasAntigravityAccountMarker(credentials)
}

// IsAntigravityAccountManageable reports whether an antigravity account may be
// managed by PR-G2 flows (edit, reauth, manual/batch refresh, connection test,
// active quota query): PlatformEnabled on, type exactly oauth, and the agy_v2
// marker strictly boolean true. Historical unmarked rows and non-oauth rows
// are never manageable.
func IsAntigravityAccountManageable(platform, accountType string, credentials map[string]any) bool {
	return platform == PlatformAntigravity &&
		AntigravityPlatformEnabled() &&
		accountType == AccountTypeOAuth &&
		HasAntigravityAccountMarker(credentials)
}
