//go:build unit

package domain

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGrokSwitchesEffectiveAndHelpers(t *testing.T) {
	defer SetGrokSwitches(GrokSwitches{})

	// Dependency chain: PlatformEnabled gates everything; SchedulingEnabled gates GatewayEnabled.
	require.Equal(t, GrokSwitches{}, GrokSwitches{
		PlatformEnabled:    false,
		UserVisibleEnabled: true,
		SchedulingEnabled:  true,
		GatewayEnabled:     true,
	}.Effective())

	require.Equal(t, GrokSwitches{
		PlatformEnabled:    true,
		UserVisibleEnabled: true,
		SchedulingEnabled:  false,
		GatewayEnabled:     false,
	}, GrokSwitches{
		PlatformEnabled:    true,
		UserVisibleEnabled: true,
		SchedulingEnabled:  false,
		GatewayEnabled:     true,
	}.Effective())

	require.Equal(t, GrokSwitches{
		PlatformEnabled:    true,
		UserVisibleEnabled: false,
		SchedulingEnabled:  true,
		GatewayEnabled:     true,
	}, GrokSwitches{
		PlatformEnabled:    true,
		UserVisibleEnabled: false,
		SchedulingEnabled:  true,
		GatewayEnabled:     true,
	}.Effective())

	// IsSupportedPlatform and ValidateSupportedPlatform must never accept grok.
	SetGrokSwitches(GrokSwitches{
		PlatformEnabled:    true,
		UserVisibleEnabled: true,
		SchedulingEnabled:  true,
		GatewayEnabled:     true,
	})
	require.False(t, IsSupportedPlatform(PlatformGrok))
	require.ErrorIs(t, ValidateSupportedPlatform(PlatformGrok), ErrPlatformUnsupported)
	require.False(t, IsRetiredPlatform(PlatformGrok))
	require.True(t, IsGroupWritablePlatform(PlatformGrok))
	require.NoError(t, ValidateGroupWritablePlatform(PlatformGrok))
	require.True(t, IsGroupPlatformUserVisible(PlatformGrok))

	// All off: fail closed.
	SetGrokSwitches(GrokSwitches{})
	require.False(t, IsGroupWritablePlatform(PlatformGrok))
	require.ErrorIs(t, ValidateGroupWritablePlatform(PlatformGrok), ErrPlatformUnsupported)
	require.False(t, IsGroupPlatformUserVisible(PlatformGrok))
}

func TestIsGrokAccountManageableAndUsable(t *testing.T) {
	defer SetGrokSwitches(GrokSwitches{})

	marked := map[string]any{GrokAccountMarkerKey: true}
	unmarked := map[string]any{"access_token": "tok"}
	strMarker := map[string]any{GrokAccountMarkerKey: "true"}
	falseMarker := map[string]any{GrokAccountMarkerKey: false}

	// All switches off: always false.
	SetGrokSwitches(GrokSwitches{})
	require.False(t, IsGrokAccountManageable(PlatformGrok, AccountTypeOAuth, marked))
	require.False(t, IsGrokAccountUsable(PlatformGrok, marked))

	// PlatformEnabled only: manageable, NOT usable.
	SetGrokSwitches(GrokSwitches{PlatformEnabled: true})
	require.True(t, IsGrokAccountManageable(PlatformGrok, AccountTypeOAuth, marked))
	require.False(t, IsGrokAccountUsable(PlatformGrok, marked))

	// Wrong platform / type / marker always rejected.
	require.False(t, IsGrokAccountManageable(PlatformAnthropic, AccountTypeOAuth, marked))
	require.False(t, IsGrokAccountManageable(PlatformGrok, AccountTypeSetupToken, marked))
	require.False(t, IsGrokAccountManageable(PlatformGrok, AccountTypeAPIKey, marked))
	require.False(t, IsGrokAccountManageable(PlatformGrok, AccountTypeOAuth, unmarked))
	require.False(t, IsGrokAccountManageable(PlatformGrok, AccountTypeOAuth, strMarker))
	require.False(t, IsGrokAccountManageable(PlatformGrok, AccountTypeOAuth, falseMarker))
	require.False(t, IsGrokAccountManageable(PlatformGrok, AccountTypeOAuth, nil))

	// SchedulingEnabled implies PlatformEnabled: both manageable and usable.
	SetGrokSwitches(GrokSwitches{PlatformEnabled: true, SchedulingEnabled: true})
	require.True(t, IsGrokAccountManageable(PlatformGrok, AccountTypeOAuth, marked))
	require.True(t, IsGrokAccountUsable(PlatformGrok, marked))
}
