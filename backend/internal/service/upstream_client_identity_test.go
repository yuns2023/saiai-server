//go:build unit

package service

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	"github.com/Wei-Shaw/sub2api/internal/pkg/grok"
	"github.com/stretchr/testify/require"
)

func TestAntigravityClientIdentity_NormalizationAndHotToggle(t *testing.T) {
	t.Cleanup(func() {
		domain.SetAntigravityClientIdentity(domain.DefaultAntigravityClientIdentity())
	})

	acc := &Account{
		ID:       42,
		Platform: PlatformAntigravity,
		Type:     AccountTypeOAuth,
		Extra: map[string]any{
			antigravity.ExtraKeyGoogleID: "google-sub-42",
		},
	}
	expectedOSArch := antigravity.SelectOSArchForAccount("google-sub-42", 42)

	// Default policy: normalization enabled, pinned OS/Arch for this account regardless of inbound UA.
	domain.SetAntigravityClientIdentity(domain.DefaultAntigravityClientIdentity())
	uaWin := resolveAntigravityOutboundUserAgent(acc, "antigravity/cli/1.5.0 (aidev_client; os_type=windows; arch=amd64; cl=999; auth_method=consumer)", antigravity.DefaultUserAgent)
	uaMac := resolveAntigravityOutboundUserAgent(acc, "antigravity/cli/1.7.1 (aidev_client; os_type=darwin; arch=arm64; cl=1111; auth_method=consumer)", antigravity.DefaultUserAgent)
	wantDefault := antigravity.FormatUserAgent(antigravity.DefaultClientVersion, antigravity.DefaultClientCL, expectedOSArch.OSType, expectedOSArch.Arch)
	require.Equal(t, wantDefault, uaWin)
	require.Equal(t, wantDefault, uaMac)
	require.Equal(t, antigravity.DefaultAccountTrack, resolveAntigravityOutboundAccountTrack("custom-track"))

	// Background OAuth/quota context carries the exact same account-pinned UA.
	bgCtx := withAntigravityAccountUserAgent(context.Background(), acc)
	require.Equal(t, wantDefault, antigravity.RequestUserAgentFromContext(bgCtx))

	// Hot version+CL bump updates version/CL while preserving the account's OS/Arch.
	domain.SetAntigravityClientIdentity(domain.AntigravityClientIdentity{
		NormalizeEnabled: true,
		ClientVersion:    "1.9.0",
		ClientCL:         "2026010101",
	})
	uaBumped := resolveAntigravityOutboundUserAgent(acc, "antigravity/cli/1.5.0 (windows)", antigravity.DefaultUserAgent)
	require.Equal(t, antigravity.FormatUserAgent("1.9.0", "2026010101", expectedOSArch.OSType, expectedOSArch.Arch), uaBumped)

	// Hot disable falls back to passthrough.
	domain.SetAntigravityClientIdentity(domain.AntigravityClientIdentity{
		NormalizeEnabled: false,
		ClientVersion:    "1.9.0",
		ClientCL:         "2026010101",
	})
	require.Equal(t, "custom-agy/1.0", resolveAntigravityOutboundUserAgent(acc, "custom-agy/1.0", antigravity.DefaultUserAgent))
	require.Equal(t, "trk-1", resolveAntigravityOutboundAccountTrack("trk-1"))
}

func TestGrokClientIdentity_NormalizationAndHotToggle(t *testing.T) {
	t.Cleanup(func() {
		domain.SetGrokClientIdentity(domain.DefaultGrokClientIdentity())
	})

	domain.SetGrokClientIdentity(domain.DefaultGrokClientIdentity())
	ov := resolveGrokOutboundIdentityOverride()
	require.NotNil(t, ov)
	require.Equal(t, "grok-shell", ov.ClientIdentifier)
	require.Equal(t, "1.0.122", ov.ClientVersion)
	require.Equal(t, "grok-shell/1.0.122", ov.UserAgent)

	// Background OAuth/billing context matches gateway override.
	bgID, ok := grok.RequestIdentityFromContext(withGrokNormalizedIdentity(context.Background()))
	require.True(t, ok)
	require.Equal(t, *ov, bgID)

	// Hot bump to 2.0.31 updates both gateway override and background context.
	domain.SetGrokClientIdentity(domain.GrokClientIdentity{
		NormalizeEnabled: true,
		ClientIdentifier: "grok-shell",
		ClientVersion:    "2.0.31",
	})
	ov2 := resolveGrokOutboundIdentityOverride()
	require.NotNil(t, ov2)
	require.Equal(t, "2.0.31", ov2.ClientVersion)
	require.Equal(t, "grok-shell/2.0.31", ov2.UserAgent)

	// Hot disable returns nil override (passthrough) while keeping background version hot-updatable.
	domain.SetGrokClientIdentity(domain.GrokClientIdentity{
		NormalizeEnabled: false,
		ClientIdentifier: "grok-shell",
		ClientVersion:    "2.0.31",
	})
	require.Nil(t, resolveGrokOutboundIdentityOverride())
	bgID2, ok := grok.RequestIdentityFromContext(withGrokNormalizedIdentity(context.Background()))
	require.True(t, ok)
	require.Equal(t, "2.0.31", bgID2.ClientVersion)
}

func TestSwitchRefreshPreservesClientIdentityOnReadError(t *testing.T) {
	t.Cleanup(func() {
		domain.SetAntigravitySwitches(domain.AntigravitySwitches{})
		domain.SetAntigravityClientIdentity(domain.DefaultAntigravityClientIdentity())
		domain.SetGrokSwitches(domain.GrokSwitches{})
		domain.SetGrokClientIdentity(domain.DefaultGrokClientIdentity())
	})

	t.Run("antigravity", func(t *testing.T) {
		repo := &switchSettingRepo{
			values: map[string]string{
				SettingKeyAntigravityPlatformEnabled:    "true",
				SettingKeyAntigravityUANormalizeEnabled: "true",
				SettingKeyAntigravityClientVersion:      "1.8.5",
				SettingKeyAntigravityClientCL:           "1234567890",
			},
		}
		svc := NewAntigravitySwitchService(repo, 0)
		require.NoError(t, svc.Refresh(context.Background()))
		require.True(t, domain.AntigravityPlatformEnabled())
		require.Equal(t, "1.8.5", domain.CurrentAntigravityClientIdentity().ClientVersion)
		require.Equal(t, "1234567890", domain.CurrentAntigravityClientIdentity().ClientCL)

		// Transient DB error fails feature switches closed, but preserves last-known-good client identity.
		repo.getErr = errors.New("db unavailable")
		require.Error(t, svc.Refresh(context.Background()))
		require.False(t, domain.AntigravityPlatformEnabled())
		require.True(t, domain.CurrentAntigravityClientIdentity().NormalizeEnabled)
		require.Equal(t, "1.8.5", domain.CurrentAntigravityClientIdentity().ClientVersion)
	})

	t.Run("grok", func(t *testing.T) {
		repo := &switchSettingRepo{
			values: map[string]string{
				SettingKeyGrokPlatformEnabled:    "true",
				SettingKeyGrokUANormalizeEnabled: "true",
				SettingKeyGrokClientIdentifier:   "grok-shell",
				SettingKeyGrokClientVersion:      "2.0.31",
			},
		}
		svc := NewGrokSwitchService(repo, 0)
		require.NoError(t, svc.Refresh(context.Background()))
		require.True(t, domain.GrokPlatformEnabled())
		require.Equal(t, "2.0.31", domain.CurrentGrokClientIdentity().ClientVersion)

		repo.getErr = errors.New("db unavailable")
		require.Error(t, svc.Refresh(context.Background()))
		require.False(t, domain.GrokPlatformEnabled())
		require.True(t, domain.CurrentGrokClientIdentity().NormalizeEnabled)
		require.Equal(t, "2.0.31", domain.CurrentGrokClientIdentity().ClientVersion)
	})
}

func TestAntigravityOAuthAndGatewayShareNormalizedUserAgent(t *testing.T) {
	t.Cleanup(func() {
		domain.SetAntigravitySwitches(domain.AntigravitySwitches{})
		domain.SetAntigravityClientIdentity(domain.DefaultAntigravityClientIdentity())
	})
	domain.SetAntigravitySwitches(domain.AntigravitySwitches{
		PlatformEnabled:   true,
		SchedulingEnabled: true,
		GatewayEnabled:    true,
	})
	domain.SetAntigravityClientIdentity(domain.AntigravityClientIdentity{
		NormalizeEnabled: true,
		ClientVersion:    "1.6.9",
		ClientCL:         "1090000001",
	})

	var seenUAs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenUAs = append(seenUAs, r.Header.Get("User-Agent"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"quotaWindows":[]}`))
	}))
	defer srv.Close()

	acc := &Account{
		ID:       77,
		Platform: PlatformAntigravity,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			domain.AntigravityAccountMarkerKey: true,
			"access_token":                     "at-77",
		},
		Extra: map[string]any{
			antigravity.ExtraKeyGoogleID:  "google-77",
			antigravity.ExtraKeyProjectID: "proj-77",
		},
	}

	oa := antigravity.SelectOSArchForAccount("google-77", 77)
	wantUA := antigravity.FormatUserAgent("1.6.9", "1090000001", oa.OSType, oa.Arch)

	// 1. Background quota check via AntigravityOAuthService.
	client := antigravity.NewClient(antigravity.ClientConfig{
		ClientID:         "cid",
		ClientSecret:     "sec",
		CloudCodeBaseURL: srv.URL,
	})
	oauthSvc := &AntigravityOAuthService{client: client}
	_, err := oauthSvc.RetrieveQuotaForAccount(context.Background(), acc)
	require.NoError(t, err)

	// 2. Gateway request from a Windows client with a different version.
	gwSvc := &AntigravityGatewayService{cloudCodeBaseURL: srv.URL}
	req, err := gwSvc.buildUpstreamRequest(
		context.Background(),
		acc,
		AntigravityUpstreamStreamGenerateContent,
		"alt=sse",
		[]byte(`{}`),
		"identity",
		"application/json",
		"antigravity/cli/1.5.1 (aidev_client; os_type=windows; arch=amd64; cl=111; auth_method=consumer)",
		"custom-track",
		"at-77",
	)
	require.NoError(t, err)
	require.Equal(t, wantUA, req.Header.Get("User-Agent"))
	require.Equal(t, antigravity.DefaultAccountTrack, req.Header.Get("X-Aicode-Account-Track"))
	require.Equal(t, []string{wantUA}, seenUAs)
}
