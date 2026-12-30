package domain

import (
	"sync/atomic"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

// ErrGrokGroupPlatformChange refuses changing the platform of a group from or
// to grok: its keys would silently change platform. Create a new group instead.
var ErrGrokGroupPlatformChange = infraerrors.BadRequest(
	"GROUP_PLATFORM_CHANGE_NOT_ALLOWED",
	"a group cannot be moved to or from the grok platform; create a new group instead",
)

// GrokAccountMarkerKey is the credentials key that marks an account created by
// the Grok OAuth Device Code flow. Only a JSON boolean true counts.
const GrokAccountMarkerKey = "grok_v1"

// GrokSwitches are the stored switch values for the Grok platform.
// Every switch is off unless its settings row holds exactly "true"; a missing
// row, a failed read, or a process that has not loaded the switches yet all
// mean off (fail closed).
type GrokSwitches struct {
	// PlatformEnabled enables the grok platform for admin group/account
	// management and Device Code OAuth onboarding.
	PlatformEnabled bool `json:"platform_enabled"`
	// UserVisibleEnabled lets users see and bind grok groups.
	// Requires PlatformEnabled.
	UserVisibleEnabled bool `json:"user_visible_enabled"`
	// SchedulingEnabled lets marked (grok_v1) accounts into grok scheduler
	// buckets and background token refresh. Requires PlatformEnabled.
	SchedulingEnabled bool `json:"scheduling_enabled"`
	// GatewayEnabled lets the dedicated Grok gateway endpoints serve requests
	// (Server PR-2). Existing Claude/OpenAI routes still refuse grok groups
	// whatever this says. Requires SchedulingEnabled.
	GatewayEnabled bool `json:"gateway_enabled"`
}

// Effective applies the dependencies between the Grok switches.
func (s GrokSwitches) Effective() GrokSwitches {
	out := GrokSwitches{PlatformEnabled: s.PlatformEnabled}
	if !out.PlatformEnabled {
		return out
	}
	out.UserVisibleEnabled = s.UserVisibleEnabled
	out.SchedulingEnabled = s.SchedulingEnabled
	out.GatewayEnabled = s.SchedulingEnabled && s.GatewayEnabled
	return out
}

// grokSwitches holds the effective switches of this process; nil means not
// loaded yet (all off).
var grokSwitches atomic.Pointer[GrokSwitches]

// SetGrokSwitches publishes the switches for this process (stored values;
// dependencies are applied here).
func SetGrokSwitches(s GrokSwitches) {
	eff := s.Effective()
	grokSwitches.Store(&eff)
}

// CurrentGrokSwitches returns the effective switches of this process.
func CurrentGrokSwitches() GrokSwitches {
	if p := grokSwitches.Load(); p != nil {
		return *p
	}
	return GrokSwitches{}
}

// GrokPlatformEnabled reports whether grok groups and accounts may be managed.
func GrokPlatformEnabled() bool { return CurrentGrokSwitches().PlatformEnabled }

// GrokUserVisible reports whether users may see and bind grok groups.
func GrokUserVisible() bool { return CurrentGrokSwitches().UserVisibleEnabled }

// GrokSchedulingEnabled reports whether marked grok accounts may be bucketed
// and refreshed in the background.
func GrokSchedulingEnabled() bool { return CurrentGrokSwitches().SchedulingEnabled }

// GrokGatewayEnabled reports whether the dedicated Grok gateway endpoints may
// serve requests (requires SchedulingEnabled -> PlatformEnabled).
func GrokGatewayEnabled() bool { return CurrentGrokSwitches().GatewayEnabled }

// HasGrokAccountMarker reports whether credentials carry the grok_v1 marker as
// a JSON boolean true.
func HasGrokAccountMarker(credentials map[string]any) bool {
	v, ok := credentials[GrokAccountMarkerKey].(bool)
	return ok && v
}

// IsGrokAccountUsable reports whether an account may enter grok scheduling or
// background refresh: platform grok, SchedulingEnabled on, and grok_v1 marker
// strictly boolean true.
func IsGrokAccountUsable(platform string, credentials map[string]any) bool {
	return platform == PlatformGrok && GrokSchedulingEnabled() && HasGrokAccountMarker(credentials)
}

// IsGrokAccountManageable reports whether a grok account may be managed by
// admin OAuth flows (edit, reauth, manual/batch refresh, connection test):
// PlatformEnabled on, type exactly oauth, and grok_v1 marker strictly boolean
// true.
func IsGrokAccountManageable(platform, accountType string, credentials map[string]any) bool {
	return platform == PlatformGrok &&
		GrokPlatformEnabled() &&
		accountType == AccountTypeOAuth &&
		HasGrokAccountMarker(credentials)
}
