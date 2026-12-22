//go:build unit

package domain

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestIsAntigravityAccountManageable(t *testing.T) {
	defer SetAntigravitySwitches(AntigravitySwitches{})

	marked := map[string]any{AntigravityAccountMarkerKey: true}
	unmarked := map[string]any{"access_token": "old"}
	strMarker := map[string]any{AntigravityAccountMarkerKey: "true"}
	falseMarker := map[string]any{AntigravityAccountMarkerKey: false}

	// All switches off: always false.
	SetAntigravitySwitches(AntigravitySwitches{})
	require.False(t, IsAntigravityAccountManageable(PlatformAntigravity, AccountTypeOAuth, marked))
	require.False(t, IsAntigravityAccountUsable(PlatformAntigravity, marked))

	// PlatformEnabled only: manageable, NOT usable (scheduling still off).
	SetAntigravitySwitches(AntigravitySwitches{PlatformEnabled: true})
	require.True(t, IsAntigravityAccountManageable(PlatformAntigravity, AccountTypeOAuth, marked))
	require.False(t, IsAntigravityAccountUsable(PlatformAntigravity, marked))

	// Wrong platform / type / marker always rejected.
	require.False(t, IsAntigravityAccountManageable(PlatformAnthropic, AccountTypeOAuth, marked))
	require.False(t, IsAntigravityAccountManageable(PlatformAntigravity, AccountTypeSetupToken, marked))
	require.False(t, IsAntigravityAccountManageable(PlatformAntigravity, AccountTypeAPIKey, marked))
	require.False(t, IsAntigravityAccountManageable(PlatformAntigravity, AccountTypeOAuth, unmarked))
	require.False(t, IsAntigravityAccountManageable(PlatformAntigravity, AccountTypeOAuth, strMarker))
	require.False(t, IsAntigravityAccountManageable(PlatformAntigravity, AccountTypeOAuth, falseMarker))
	require.False(t, IsAntigravityAccountManageable(PlatformAntigravity, AccountTypeOAuth, nil))

	// SchedulingEnabled implies PlatformEnabled: both manageable and usable.
	SetAntigravitySwitches(AntigravitySwitches{PlatformEnabled: true, SchedulingEnabled: true})
	require.True(t, IsAntigravityAccountManageable(PlatformAntigravity, AccountTypeOAuth, marked))
	require.True(t, IsAntigravityAccountUsable(PlatformAntigravity, marked))
}
