//go:build unit

package service

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestNormalizeOpenAICodexUserAgent(t *testing.T) {
	tests := []struct {
		name        string
		raw         string
		want        string
		wantChanged bool
		wantBucket  string
		wantTLSOS   tlsfingerprint.CodexPlatform
	}{
		{
			name:        "windows_desktop_win11_build_26300",
			raw:         "Codex Desktop/0.180.0-alpha.5.1 (Windows 10.0.26300; x86_64) unknown (Codex Desktop; 26.1218.102019)",
			want:        "Codex Desktop/0.180.0-alpha.5.1 (Windows 10.0.26100; x86_64) unknown (Codex Desktop; 26.1218.102019)",
			wantChanged: true,
			wantBucket:  "windows|11|x64",
			wantTLSOS:   tlsfingerprint.CodexPlatformWindows,
		},
		{
			name:        "windows_desktop_already_canonical",
			raw:         "Codex Desktop/0.180.0-alpha.5.1 (Windows 10.0.26100; x86_64) unknown (Codex Desktop; 26.1218.102019)",
			want:        "Codex Desktop/0.180.0-alpha.5.1 (Windows 10.0.26100; x86_64) unknown (Codex Desktop; 26.1218.102019)",
			wantChanged: false,
			wantBucket:  "windows|11|x64",
			wantTLSOS:   tlsfingerprint.CodexPlatformWindows,
		},
		{
			name:        "windows_tui_win10_and_terminal",
			raw:         "codex-tui/0.180.0 (Windows 10.0.19045; x86_64) WindowsTerminal (codex-tui; 0.180.0)",
			want:        "codex-tui/0.180.0 (Windows 10.0.26100; x86_64) unknown (codex-tui; 0.180.0)",
			wantChanged: true,
			wantBucket:  "windows|11|x64",
			wantTLSOS:   tlsfingerprint.CodexPlatformWindows,
		},
		{
			name:        "windows_vscode_win10",
			raw:         "codex_vscode/0.180.0-alpha.5.1 (Windows 10.0.19045; x86_64) unknown (VS Code; 26.1218.51550)",
			want:        "codex_vscode/0.180.0-alpha.5.1 (Windows 10.0.26100; x86_64) unknown (VS Code; 26.1218.51550)",
			wantChanged: true,
			wantBucket:  "windows|11|x64",
			wantTLSOS:   tlsfingerprint.CodexPlatformWindows,
		},
		{
			name:        "windows_tui_vscode_terminal",
			raw:         "codex-tui/0.180.0 (Windows 10.0.26300; x86_64) vscode/1.151.1 (codex-tui; 0.180.0)",
			want:        "codex-tui/0.180.0 (Windows 10.0.26100; x86_64) unknown (codex-tui; 0.180.0)",
			wantChanged: true,
			wantBucket:  "windows|11|x64",
			wantTLSOS:   tlsfingerprint.CodexPlatformWindows,
		},
		{
			name:        "linux_debian_tui",
			raw:         "codex-tui/0.180.0 (Debian 13.0.0; x86_64) xterm-256color (codex-tui; 0.180.0)",
			want:        "codex-tui/0.180.0 (Ubuntu 24.4.0; x86_64) xterm-256color (codex-tui; 0.180.0)",
			wantChanged: true,
			wantBucket:  "linux|ubuntu|x64",
			wantTLSOS:   tlsfingerprint.CodexPlatformLinux,
		},
		{
			name:        "linux_ubuntu_22_ghostty_exec",
			raw:         "codex_exec/0.177.4 (Ubuntu 22.4.0; x86_64) ghostty/1.3.2-dev (codex_exec; 0.177.4)",
			want:        "codex_exec/0.177.4 (Ubuntu 24.4.0; x86_64) xterm-256color (codex_exec; 0.177.4)",
			wantChanged: true,
			wantBucket:  "linux|ubuntu|x64",
			wantTLSOS:   tlsfingerprint.CodexPlatformLinux,
		},
		{
			name:        "linux_vscode_keeps_unknown_terminal",
			raw:         "codex_vscode/0.167.0 (Ubuntu 22.4.0; x86_64) unknown (VS Code; 26.1007.21434)",
			want:        "codex_vscode/0.167.0 (Ubuntu 24.4.0; x86_64) unknown (VS Code; 26.1007.21434)",
			wantChanged: true,
			wantBucket:  "linux|ubuntu|x64",
			wantTLSOS:   tlsfingerprint.CodexPlatformLinux,
		},
		{
			name:        "linux_ubuntu_26_vte_tui",
			raw:         "codex-tui/0.180.0 (Ubuntu 26.4.0; x86_64) VTE/6800 (codex-tui; 0.180.0)",
			want:        "codex-tui/0.180.0 (Ubuntu 24.4.0; x86_64) xterm-256color (codex-tui; 0.180.0)",
			wantChanged: true,
			wantBucket:  "linux|ubuntu|x64",
			wantTLSOS:   tlsfingerprint.CodexPlatformLinux,
		},
		{
			name:        "macos_desktop_27_apple_terminal",
			raw:         "Codex Desktop/0.180.0-alpha.5.1 (Mac OS 27.3.1; arm64) Apple_Terminal/489.11 (Codex Desktop; 26.1218.51550)",
			want:        "Codex Desktop/0.180.0-alpha.5.1 (Mac OS 15.7.2; arm64) Apple_Terminal/455.1 (Codex Desktop; 26.1218.51550)",
			wantChanged: true,
			wantBucket:  "macos|15|arm64",
			wantTLSOS:   tlsfingerprint.CodexPlatformMacOS,
		},
		{
			name:        "macos_desktop_27_unknown_terminal",
			raw:         "Codex Desktop/0.180.0-alpha.5.1 (Mac OS 27.3.0; arm64) unknown (Codex Desktop; 26.1218.102019)",
			want:        "Codex Desktop/0.180.0-alpha.5.1 (Mac OS 15.7.2; arm64) Apple_Terminal/455.1 (Codex Desktop; 26.1218.102019)",
			wantChanged: true,
			wantBucket:  "macos|15|arm64",
			wantTLSOS:   tlsfingerprint.CodexPlatformMacOS,
		},
		{
			name:        "macos_tui_iterm",
			raw:         "codex-tui/0.159.2 (Mac OS 26.5.2; arm64) iTerm.app/3.7.2 (codex-tui; 0.180.0)",
			want:        "codex-tui/0.159.2 (Mac OS 15.7.2; arm64) Apple_Terminal/455.1 (codex-tui; 0.180.0)",
			wantChanged: true,
			wantBucket:  "macos|15|arm64",
			wantTLSOS:   tlsfingerprint.CodexPlatformMacOS,
		},
		{
			name:        "macos_vscode_keeps_unknown_terminal",
			raw:         "codex_vscode/0.178.0-alpha.5 (Mac OS 26.6.2; arm64) unknown (VS Code; 26.1212.42035)",
			want:        "codex_vscode/0.178.0-alpha.5 (Mac OS 15.7.2; arm64) unknown (VS Code; 26.1212.42035)",
			wantChanged: true,
			wantBucket:  "macos|15|arm64",
			wantTLSOS:   tlsfingerprint.CodexPlatformMacOS,
		},
		{
			name:        "no_trailing_client_paren_with_terminal",
			raw:         "codex_cli_rs/0.163.0 (Debian 12.0; x86_64) ghostty/1.0",
			want:        "codex_cli_rs/0.163.0 (Ubuntu 24.4.0; x86_64) xterm-256color",
			wantChanged: true,
			wantBucket:  "linux|ubuntu|x64",
			wantTLSOS:   tlsfingerprint.CodexPlatformLinux,
		},
		{
			name:        "no_terminal_suffix_does_not_inject_terminal",
			raw:         "codex_cli_rs/0.163.0 (Debian 12.0; x86_64)",
			want:        "codex_cli_rs/0.163.0 (Ubuntu 24.4.0; x86_64)",
			wantChanged: true,
			wantBucket:  "linux|ubuntu|x64",
			wantTLSOS:   tlsfingerprint.CodexPlatformLinux,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, changed := NormalizeOpenAICodexUserAgent(tc.raw)
			require.Equal(t, tc.want, got)
			require.Equal(t, tc.wantChanged, changed)

			// Idempotent on second pass.
			again, changedAgain := NormalizeOpenAICodexUserAgent(got)
			require.Equal(t, got, again)
			require.False(t, changedAgain)

			// Compatible with platform installation-id bucketing.
			bucket, ok := ParseOpenAICodexPlatformBucket(got)
			require.True(t, ok)
			require.Equal(t, tc.wantBucket, bucket)

			// Compatible with Codex TLS fingerprint baseline selection.
			parsed, ok := tlsfingerprint.ParseCodexUserAgent(got)
			require.True(t, ok)
			require.Equal(t, tc.wantTLSOS, parsed.Platform)
		})
	}
}

func TestNormalizeOpenAICodexUserAgentFailOpen(t *testing.T) {
	cases := []string{
		"",
		"   ",
		"codex_cli_rs/0.104.0",
		"curl/8.5.0",
		"codex-tui/0.180.0 (FreeBSD 14.0; x86_64) xterm",
		"codex-tui/0.180.0 (Ubuntu 24.4.0; riscv64) xterm",
		"no-slash (Ubuntu 24.4.0; x86_64) xterm",
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko)",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36",
		"Mozilla/5.0 (Windows NT 10.0; x64) AppleWebKit/537.36",
		"codex-tui/0.180.0 (Windows 10.0.26300; extra; x86_64) xterm (codex-tui; 0.180.0)",
		"codex-tui/0.180.0 (Windows 10.0.26300; Win64) xterm",
	}
	for _, raw := range cases {
		got, changed := NormalizeOpenAICodexUserAgent(raw)
		require.Equal(t, raw, got, "raw=%q", raw)
		require.False(t, changed, "raw=%q", raw)
	}
}

func TestOpenAICodexUANormalizeUnifiesPlatformInstallationID(t *testing.T) {
	acctOff := &Account{
		ID:       101,
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Extra: map[string]any{
			OpenAICodexInstallationIDModeKey: OpenAICodexInstallationIDModePlatform,
		},
	}
	acctOn := &Account{
		ID:       101,
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Extra: map[string]any{
			OpenAICodexInstallationIDModeKey: OpenAICodexInstallationIDModePlatform,
			OpenAICodexUANormalizeEnabledKey: true,
		},
	}
	secret := "test-jwt-secret"

	// Windows 10 vs Windows 11 split when off, unified when on.
	win10UA := "codex_vscode/0.180.0-alpha.5.1 (Windows 10.0.19045; x86_64) unknown (VS Code; 26.1218.51550)"
	win11UA := "Codex Desktop/0.180.0-alpha.5.1 (Windows 10.0.26300; x86_64) unknown (Codex Desktop; 26.1218.102019)"
	idWin10Off, ok := resolveTargetCodexInstallationID(secret, acctOff, win10UA, "raw-a")
	require.True(t, ok)
	idWin11Off, ok := resolveTargetCodexInstallationID(secret, acctOff, win11UA, "raw-b")
	require.True(t, ok)
	require.NotEqual(t, idWin10Off, idWin11Off)

	idWin10On, ok := resolveTargetCodexInstallationID(secret, acctOn, win10UA, "raw-a")
	require.True(t, ok)
	idWin11On, ok := resolveTargetCodexInstallationID(secret, acctOn, win11UA, "raw-b")
	require.True(t, ok)
	require.Equal(t, idWin10On, idWin11On)

	// Debian vs Ubuntu unified when on.
	debUA := "codex-tui/0.180.0 (Debian 13.0.0; x86_64) xterm-256color (codex-tui; 0.180.0)"
	ubuUA := "codex_exec/0.177.4 (Ubuntu 22.4.0; x86_64) ghostty/1.3.2-dev (codex_exec; 0.177.4)"
	idDebOn, ok := resolveTargetCodexInstallationID(secret, acctOn, debUA, "raw-c")
	require.True(t, ok)
	idUbuOn, ok := resolveTargetCodexInstallationID(secret, acctOn, ubuUA, "raw-d")
	require.True(t, ok)
	require.Equal(t, idDebOn, idUbuOn)

	// macOS 15 vs 26 vs 27 unified when on.
	mac15UA := "Codex Desktop/0.166.0-alpha.5.1 (Mac OS 15.5.0; arm64) Apple_Terminal/455.1 (Codex Desktop; 26.1027.61615)"
	mac27UA := "Codex Desktop/0.180.0-alpha.5.1 (Mac OS 27.3.1; arm64) Apple_Terminal/489.11 (Codex Desktop; 26.1218.51550)"
	idMac15On, ok := resolveTargetCodexInstallationID(secret, acctOn, mac15UA, "raw-e")
	require.True(t, ok)
	idMac27On, ok := resolveTargetCodexInstallationID(secret, acctOn, mac27UA, "raw-f")
	require.True(t, ok)
	require.Equal(t, idMac15On, idMac27On)

	// Different OS families stay distinct.
	require.NotEqual(t, idWin10On, idDebOn)
	require.NotEqual(t, idWin10On, idMac15On)
	require.NotEqual(t, idDebOn, idMac15On)
}

func TestOpenAICodexUANormalizeHTTPWSImagesModelsAndFailoverIsolation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rawUA := "codex-tui/0.180.0 (Debian 13.0.0; x86_64) ghostty/1.3.2-dev (codex-tui; 0.180.0)"
	wantUA := "codex-tui/0.180.0 (Ubuntu 24.4.0; x86_64) xterm-256color (codex-tui; 0.180.0)"

	cfg := &config.Config{}
	cfg.JWT.Secret = "unit-secret"
	cfg.Gateway.TLSFingerprint.Enabled = true

	acctOn := &Account{
		ID:          201,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Concurrency: 5,
		Credentials: map[string]any{
			"chatgpt_account_id": "acct-201",
			"access_token":       "tok-201",
		},
		Extra: map[string]any{
			OpenAICodexUANormalizeEnabledKey: true,
			OpenAICodexInstallationIDModeKey: OpenAICodexInstallationIDModePlatform,
			"enable_tls_fingerprint":         true,
		},
	}
	acctOff := &Account{
		ID:          202,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Concurrency: 5,
		Credentials: map[string]any{"chatgpt_account_id": "acct-202"},
	}

	svc := &OpenAIGatewayService{cfg: cfg}

	t.Run("http_buildUpstreamRequest_and_failover_isolation", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader([]byte(`{"model":"gpt-6.3-astra"}`)))
		req.Header.Set("User-Agent", rawUA)
		req.Header.Set("originator", "codex-tui")
		c.Request = req

		upOn, err := svc.buildUpstreamRequest(context.Background(), c, acctOn, []byte(`{"model":"gpt-6.3-astra"}`), "tok", true, "", true)
		require.NoError(t, err)
		require.Equal(t, wantUA, upOn.Header.Get("User-Agent"))
		// Inbound request header must stay untouched for logging and failover.
		require.Equal(t, rawUA, c.Request.Header.Get("User-Agent"))

		// Failover to disabled account keeps original UA.
		upOff, err := svc.buildUpstreamRequest(context.Background(), c, acctOff, []byte(`{"model":"gpt-6.3-astra"}`), "tok", true, "", true)
		require.NoError(t, err)
		require.Equal(t, rawUA, upOff.Header.Get("User-Agent"))
	})

	t.Run("ws_headers_and_rewriter_alignment", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		req := httptest.NewRequest(http.MethodGet, "/v1/responses", nil)
		req.Header.Set("User-Agent", rawUA)
		req.Header.Set("originator", "codex-tui")
		req.Header.Set("x-codex-installation-id", "raw-device-1")
		c.Request = req

		wsDecision := OpenAIWSProtocolDecision{Transport: OpenAIUpstreamTransportResponsesWebsocketV2}
		hdrOn, _ := svc.buildOpenAIWSHeaders(c, acctOn, "tok", wsDecision, true, "", "", "")
		require.Equal(t, wantUA, hdrOn.Get("User-Agent"))
		require.Equal(t, rawUA, c.Request.Header.Get("User-Agent"))

		rw, err := svc.newOpenAICodexInstallationIDWSRewriter(acctOn, hdrOn, c.Request.Header, nil)
		require.NoError(t, err)
		require.NotNil(t, rw)
		expectedID, ok := resolveTargetCodexInstallationID(cfg.JWT.Secret, acctOn, wantUA, "raw-device-1")
		require.True(t, ok)
		require.Equal(t, expectedID, rw.handshakeTargetID)

		hdrOff, _ := svc.buildOpenAIWSHeaders(c, acctOff, "tok", wsDecision, true, "", "", "")
		require.Equal(t, rawUA, hdrOff.Get("User-Agent"))
	})

	t.Run("native_images_and_models_manifest", func(t *testing.T) {
		upstream := &policyRecordingUpstream{
			httpUpstreamRecorder: httpUpstreamRecorder{
				resp: &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewBufferString(`{"models":[]}`)),
				},
			},
		}
		svcWithUp := &OpenAIGatewayService{cfg: cfg, httpUpstream: upstream}

		inHdr := http.Header{}
		inHdr.Set("User-Agent", rawUA)
		inHdr.Set("originator", "codex-tui")
		inHdr.Set("x-codex-installation-id", "raw-device-2")

		_, err := svcWithUp.FetchNativeCodexModelsManifest(context.Background(), acctOn, "client_version=0.180.0", "", inHdr)
		require.NoError(t, err)
		require.NotNil(t, upstream.lastReq)
		require.Equal(t, wantUA, upstream.lastReq.Header.Get("User-Agent"))
		require.Equal(t, rawUA, inHdr.Get("User-Agent"))
		require.Equal(t, tlsfingerprint.CodexTransportPolicyFor(tlsfingerprint.RoleHTTP, wantUA), upstream.policies[0])

		expectedID, ok := resolveTargetCodexInstallationID(cfg.JWT.Secret, acctOn, wantUA, "raw-device-2")
		require.True(t, ok)
		require.Equal(t, expectedID, upstream.lastReq.Header.Get("x-codex-installation-id"))

		// Native Codex image path also normalizes outbound UA and aligns installation_id + TLS policy.
		upstream.lastReq = nil
		upstream.policies = nil
		upstream.resp = &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(bytes.NewBufferString(`{"data":[]}`)),
		}
		imgRec := httptest.NewRecorder()
		imgCtx, _ := gin.CreateTestContext(imgRec)
		imgReq := httptest.NewRequest(http.MethodPost, "/backend-api/codex/images/generations", bytes.NewReader([]byte(`{"model":"gpt-image-2"}`)))
		imgReq.Header.Set("Content-Type", "application/json")
		imgReq.Header.Set("User-Agent", rawUA)
		imgReq.Header.Set("originator", "codex-tui")
		imgReq.Header.Set("x-codex-installation-id", "raw-device-3")
		imgCtx.Request = imgReq

		_, err = svcWithUp.ForwardNativeCodexImage(context.Background(), imgCtx, acctOn, OpenAIImageEndpointGenerations, []byte(`{"model":"gpt-image-2"}`), "gpt-image-2", "1024x1024")
		require.NoError(t, err)
		require.NotNil(t, upstream.lastReq)
		require.Equal(t, wantUA, upstream.lastReq.Header.Get("User-Agent"))
		require.Equal(t, rawUA, imgCtx.Request.Header.Get("User-Agent"))
		require.Equal(t, tlsfingerprint.CodexTransportPolicyFor(tlsfingerprint.RoleHTTP, wantUA), upstream.policies[0])
		expectedImgID, ok := resolveTargetCodexInstallationID(cfg.JWT.Secret, acctOn, wantUA, "raw-device-3")
		require.True(t, ok)
		require.Equal(t, expectedImgID, upstream.lastReq.Header.Get("x-codex-installation-id"))
	})
}

func TestOpenAICodexUANormalizeValidationAndExtraCleanup(t *testing.T) {
	require.NoError(t, ValidateOpenAICodexUAPolicyExtraPatch(nil))
	require.NoError(t, ValidateOpenAICodexUAPolicyExtraPatch(map[string]any{OpenAICodexUAModeKey: OpenAICodexUAModeOff}))
	require.NoError(t, ValidateOpenAICodexUAPolicyExtraPatch(map[string]any{OpenAICodexUAModeKey: OpenAICodexUAModeNormalize}))
	require.NoError(t, ValidateOpenAICodexUAPolicyExtraPatch(map[string]any{
		OpenAICodexUAModeKey:        OpenAICodexUAModeFixed,
		OpenAICodexUAFixedPresetKey: OpenAICodexUAFixedPresetLinux,
	}))
	require.NoError(t, ValidateOpenAICodexUAPolicyExtraPatch(map[string]any{OpenAICodexUANormalizeEnabledKey: true}))
	require.NoError(t, ValidateOpenAICodexUAPolicyExtraPatch(map[string]any{OpenAICodexUANormalizeEnabledKey: false}))
	require.NoError(t, ValidateOpenAICodexUAPolicyExtraPatch(map[string]any{OpenAICodexUANormalizeEnabledKey: nil}))
	require.ErrorIs(t, ValidateOpenAICodexUAPolicyExtraPatch(map[string]any{OpenAICodexUANormalizeEnabledKey: "true"}), ErrInvalidOpenAICodexUANormalize)
	require.ErrorIs(t, ValidateOpenAICodexUAPolicyExtraPatch(map[string]any{OpenAICodexUAModeKey: "bogus"}), ErrInvalidOpenAICodexUAMode)
	require.ErrorIs(t, ValidateOpenAICodexUAPolicyExtraPatch(map[string]any{OpenAICodexUAModeKey: 123}), ErrInvalidOpenAICodexUAMode)
	require.ErrorIs(t, ValidateOpenAICodexUAPolicyExtraPatch(map[string]any{OpenAICodexUAFixedPresetKey: "freebsd"}), ErrInvalidOpenAICodexUAFixedPreset)

	// Bulk patch requires preset when fixed, and forbids bare preset without mode (even empty/nil).
	require.ErrorIs(t, ValidateOpenAICodexUAPolicyBulkPatch(map[string]any{OpenAICodexUAModeKey: OpenAICodexUAModeFixed}), ErrInvalidOpenAICodexUAFixedPreset)
	require.ErrorIs(t, ValidateOpenAICodexUAPolicyBulkPatch(map[string]any{OpenAICodexUAFixedPresetKey: OpenAICodexUAFixedPresetLinux}), ErrInvalidOpenAICodexUAMode)
	require.ErrorIs(t, ValidateOpenAICodexUAPolicyBulkPatch(map[string]any{OpenAICodexUAFixedPresetKey: ""}), ErrInvalidOpenAICodexUAMode)
	require.ErrorIs(t, ValidateOpenAICodexUAPolicyBulkPatch(map[string]any{OpenAICodexUAFixedPresetKey: nil}), ErrInvalidOpenAICodexUAMode)
	require.NoError(t, ValidateOpenAICodexUAPolicyBulkPatch(map[string]any{
		OpenAICodexUAModeKey:        OpenAICodexUAModeFixed,
		OpenAICodexUAFixedPresetKey: "WINDOWS",
	}))

	// Legacy boolean cleanup & migration.
	extraFalse := map[string]any{OpenAICodexUANormalizeEnabledKey: false, "keep": 1}
	require.NoError(t, NormalizeOpenAICodexUAPolicyExtra(extraFalse))
	require.NotContains(t, extraFalse, OpenAICodexUANormalizeEnabledKey)
	require.NotContains(t, extraFalse, OpenAICodexUAModeKey)
	require.Equal(t, 1, extraFalse["keep"])

	extraLegacyTrue := map[string]any{OpenAICodexUANormalizeEnabledKey: true}
	require.NoError(t, NormalizeOpenAICodexUAPolicyExtra(extraLegacyTrue))
	require.NotContains(t, extraLegacyTrue, OpenAICodexUANormalizeEnabledKey)
	require.Equal(t, OpenAICodexUAModeNormalize, extraLegacyTrue[OpenAICodexUAModeKey])

	// Switching from fixed -> normalize cleans fixed preset and legacy key.
	extraFixedToNorm := map[string]any{
		OpenAICodexUAModeKey:             OpenAICodexUAModeNormalize,
		OpenAICodexUAFixedPresetKey:      OpenAICodexUAFixedPresetLinux,
		OpenAICodexUANormalizeEnabledKey: true,
	}
	require.NoError(t, NormalizeOpenAICodexUAPolicyExtra(extraFixedToNorm))
	require.Equal(t, OpenAICodexUAModeNormalize, extraFixedToNorm[OpenAICodexUAModeKey])
	require.NotContains(t, extraFixedToNorm, OpenAICodexUAFixedPresetKey)
	require.NotContains(t, extraFixedToNorm, OpenAICodexUANormalizeEnabledKey)

	// Explicit mode=off overrides legacy boolean true and deletes all keys.
	extraOverrideOff := map[string]any{
		OpenAICodexUAModeKey:             OpenAICodexUAModeOff,
		OpenAICodexUAFixedPresetKey:      OpenAICodexUAFixedPresetMacOS,
		OpenAICodexUANormalizeEnabledKey: true,
	}
	require.NoError(t, NormalizeOpenAICodexUAPolicyExtra(extraOverrideOff))
	require.Empty(t, extraOverrideOff)

	// Fixed mode normalizes casing and deletes legacy key.
	extraFixed := map[string]any{
		OpenAICodexUAModeKey:             " FIXED ",
		OpenAICodexUAFixedPresetKey:      " MacOS ",
		OpenAICodexUANormalizeEnabledKey: true,
	}
	require.NoError(t, NormalizeOpenAICodexUAPolicyExtra(extraFixed))
	require.Equal(t, map[string]any{
		OpenAICodexUAModeKey:        OpenAICodexUAModeFixed,
		OpenAICodexUAFixedPresetKey: OpenAICodexUAFixedPresetMacOS,
	}, extraFixed)

	// Bulk delete keys match each mode transition.
	require.ElementsMatch(t,
		[]string{OpenAICodexUAModeKey, OpenAICodexUAFixedPresetKey, OpenAICodexUANormalizeEnabledKey},
		openAICodexUAPolicyDeleteKeysForPatch(map[string]any{OpenAICodexUAModeKey: OpenAICodexUAModeOff}),
	)
	require.ElementsMatch(t,
		[]string{OpenAICodexUAFixedPresetKey, OpenAICodexUANormalizeEnabledKey},
		openAICodexUAPolicyDeleteKeysForPatch(map[string]any{OpenAICodexUAModeKey: OpenAICodexUAModeNormalize}),
	)
	require.ElementsMatch(t,
		[]string{OpenAICodexUANormalizeEnabledKey},
		openAICodexUAPolicyDeleteKeysForPatch(map[string]any{
			OpenAICodexUAModeKey:        OpenAICodexUAModeFixed,
			OpenAICodexUAFixedPresetKey: OpenAICodexUAFixedPresetLinux,
		}),
	)
	require.Nil(t, openAICodexUAPolicyDeleteKeysForPatch(map[string]any{"other": true}))

	// Account-type restrictions.
	require.NoError(t, validateOpenAICodexUAPolicyForAccount(&Account{
		Platform: PlatformOpenAI, Type: AccountTypeOAuth,
		Extra: map[string]any{
			OpenAICodexUAModeKey:        OpenAICodexUAModeFixed,
			OpenAICodexUAFixedPresetKey: OpenAICodexUAFixedPresetLinux,
		},
	}))
	require.ErrorIs(t, validateOpenAICodexUAPolicyForAccount(&Account{
		Platform: PlatformOpenAI, Type: AccountTypeOAuth,
		Extra: map[string]any{OpenAICodexUAModeKey: OpenAICodexUAModeFixed},
	}), ErrInvalidOpenAICodexUAFixedPreset)
	require.ErrorIs(t, validateOpenAICodexUAPolicyForAccount(&Account{
		Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Extra: map[string]any{
			OpenAICodexUAModeKey:        OpenAICodexUAModeFixed,
			OpenAICodexUAFixedPresetKey: OpenAICodexUAFixedPresetLinux,
		},
	}), ErrUnsupportedOpenAICodexUAPolicy)
	require.ErrorIs(t, validateOpenAICodexUAPolicyForAccount(&Account{
		Platform: PlatformAnthropic, Type: AccountTypeOAuth,
		Extra: map[string]any{OpenAICodexUAModeKey: OpenAICodexUAModeNormalize},
	}), ErrUnsupportedOpenAICodexUAPolicy)
	require.ErrorIs(t, validateOpenAICodexUAPolicyForAccount(&Account{
		Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Extra: map[string]any{
			OpenAICodexUAModeKey:       OpenAICodexUAModeNormalize,
			"openai_upstream_protocol": OpenAIUpstreamProtocolCodexNativeRelayV1,
		},
	}), ErrUnsupportedOpenAICodexUAPolicy)
}

type stubCodexFixedUAVersionProvider struct {
	version string
}

func (s stubCodexFixedUAVersionProvider) GetCodexFixedUAVersion(context.Context) string {
	return s.version
}

func TestBuildFixedOpenAICodexUserAgentAndVersionValidation(t *testing.T) {
	require.True(t, IsValidCodexFixedUAVersion("0.180.0"))
	require.True(t, IsValidCodexFixedUAVersion("0.185.0-alpha.2"))
	require.False(t, IsValidCodexFixedUAVersion(""))
	require.False(t, IsValidCodexFixedUAVersion("v0.180.0"))
	require.False(t, IsValidCodexFixedUAVersion("0.180.0+build"))
	require.Equal(t, DefaultCodexFixedUAVersion, NormalizeCodexFixedUAVersion(""))
	require.Equal(t, DefaultCodexFixedUAVersion, NormalizeCodexFixedUAVersion("bad"))
	require.Equal(t, "0.184.0", NormalizeCodexFixedUAVersion(" 0.184.0 "))

	ua, ver, ok := BuildFixedOpenAICodexUserAgent("linux", "0.184.0")
	require.True(t, ok)
	require.Equal(t, "0.184.0", ver)
	require.Equal(t, "codex_cli_rs/0.184.0 (Ubuntu 24.4.0; x86_64) xterm-256color", ua)
	bucket, ok := ParseOpenAICodexPlatformBucket(ua)
	require.True(t, ok)
	require.Equal(t, "linux|ubuntu|x64", bucket)

	ua, ver, ok = BuildFixedOpenAICodexUserAgent("windows", "")
	require.True(t, ok)
	require.Equal(t, DefaultCodexFixedUAVersion, ver)
	require.Equal(t, "codex_cli_rs/"+DefaultCodexFixedUAVersion+" (Windows 10.0.26100; x86_64) unknown", ua)
	bucket, ok = ParseOpenAICodexPlatformBucket(ua)
	require.True(t, ok)
	require.Equal(t, "windows|11|x64", bucket)

	ua, ver, ok = BuildFixedOpenAICodexUserAgent("macos", "0.185.0")
	require.True(t, ok)
	require.Equal(t, "0.185.0", ver)
	require.Equal(t, "codex_cli_rs/0.185.0 (Mac OS 15.7.2; arm64) Apple_Terminal/455.1", ua)
	bucket, ok = ParseOpenAICodexPlatformBucket(ua)
	require.True(t, ok)
	require.Equal(t, "macos|15|arm64", bucket)

	_, _, ok = BuildFixedOpenAICodexUserAgent("solaris", "0.185.0")
	require.False(t, ok)
}

type sequenceCodexFixedUAVersionProvider struct {
	versions []string
	idx      int
}

func (s *sequenceCodexFixedUAVersionProvider) GetCodexFixedUAVersion(context.Context) string {
	if len(s.versions) == 0 {
		return DefaultCodexFixedUAVersion
	}
	if s.idx >= len(s.versions) {
		return s.versions[len(s.versions)-1]
	}
	v := s.versions[s.idx]
	s.idx++
	return v
}

func TestOpenAICodexModelsURLVersionPreservesOrderAndResolvesOnce(t *testing.T) {
	cfg := &config.Config{}
	cfg.Gateway.TLSFingerprint.Enabled = true
	acctFixed := &Account{
		ID:          309,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Concurrency: 5,
		Credentials: map[string]any{
			"chatgpt_account_id": "acct-309",
			"access_token":       "tok-309",
		},
		Extra: map[string]any{
			OpenAICodexUAModeKey:        OpenAICodexUAModeFixed,
			OpenAICodexUAFixedPresetKey: OpenAICodexUAFixedPresetLinux,
			"enable_tls_fingerprint":    true,
		},
	}

	// Keep the test strictly offline even if transport policy falls back.
	origModelsURL := chatgptCodexModelsURL
	chatgptCodexModelsURL = "http://127.0.0.1:1/backend-api/codex/models"
	t.Cleanup(func() { chatgptCodexModelsURL = origModelsURL })

	upstream := &policyRecordingUpstream{
		httpUpstreamRecorder: httpUpstreamRecorder{
			resp: &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewBufferString(`{"models":[]}`)),
			},
		},
	}
	provider := &sequenceCodexFixedUAVersionProvider{versions: []string{"0.185.0", "0.186.0"}}
	svc := &OpenAIGatewayService{cfg: cfg, httpUpstream: upstream}
	svc.SetCodexFixedUAVersionProvider(provider)

	inHdr := http.Header{}
	inHdr.Set("User-Agent", "Codex Desktop/0.174.0 (Windows 10.0.26200; x86_64) unknown")
	inHdr.Set("originator", "Codex Desktop")
	inHdr.Set("version", "0.174.0")

	// Preserve non-sorted order, duplicate keys, and rewrite every duplicate client_version.
	rawQuery := "z=1&client_version=0.185.0&a=2&client_version=0.170.0&z=3"
	_, err := svc.FetchNativeCodexModelsManifest(context.Background(), acctFixed, rawQuery, "", inHdr)
	require.NoError(t, err)
	require.NotNil(t, upstream.lastReq)
	require.Equal(t, "z=1&client_version=0.185.0&a=2&client_version=0.185.0&z=3", upstream.lastReq.URL.RawQuery)
	// Provider was read exactly once: query and headers both observe 0.185.0, never mixed with 0.186.0.
	require.Equal(t, 1, provider.idx)
	require.Equal(t, "codex_cli_rs/0.185.0 (Ubuntu 24.4.0; x86_64) xterm-256color", upstream.lastReq.Header.Get("User-Agent"))
	require.Equal(t, "0.185.0", upstream.lastReq.Header.Get("version"))
}

func TestOpenAICodexFixedSingleUAPolicyAllPathsAndCrossOSUnification(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rawWinUA := "Codex Desktop/0.174.0-alpha.17 (Windows 10.0.26200; x86_64) unknown (Codex Desktop; 26.1201.41126)"
	rawMacUA := "codex_vscode/0.179.0 (Mac OS 26.3.1; arm64) unknown (VS Code; 26.1210.0)"
	wantFixedUA := "codex_cli_rs/0.185.0 (Ubuntu 24.4.0; x86_64) xterm-256color"

	cfg := &config.Config{}
	cfg.JWT.Secret = "unit-secret"
	cfg.Gateway.TLSFingerprint.Enabled = true

	acctFixed := &Account{
		ID:          301,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Concurrency: 5,
		Credentials: map[string]any{
			"chatgpt_account_id": "acct-301",
			"access_token":       "tok-301",
		},
		Extra: map[string]any{
			OpenAICodexUAModeKey:             OpenAICodexUAModeFixed,
			OpenAICodexUAFixedPresetKey:      OpenAICodexUAFixedPresetLinux,
			OpenAICodexInstallationIDModeKey: OpenAICodexInstallationIDModePlatform,
			"enable_tls_fingerprint":         true,
		},
	}
	acctOff := &Account{
		ID:          302,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Concurrency: 5,
		Credentials: map[string]any{"chatgpt_account_id": "acct-302"},
	}

	// Cross-OS requests collapse into ONE installation_id UUID on a fixed-preset account.
	idFromWin, ok := resolveTargetCodexInstallationID(cfg.JWT.Secret, acctFixed, rawWinUA, "dev-win")
	require.True(t, ok)
	idFromMac, ok := resolveTargetCodexInstallationID(cfg.JWT.Secret, acctFixed, rawMacUA, "dev-mac")
	require.True(t, ok)
	idFromEmpty, ok := resolveTargetCodexInstallationID(cfg.JWT.Secret, acctFixed, "", "dev-empty")
	require.True(t, ok)
	require.Equal(t, idFromWin, idFromMac)
	require.Equal(t, idFromWin, idFromEmpty)

	svc := &OpenAIGatewayService{cfg: cfg}
	svc.SetCodexFixedUAVersionProvider(stubCodexFixedUAVersionProvider{version: "0.185.0"})

	t.Run("http_rewrites_ua_originator_version_and_preserves_inbound_for_failover", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader([]byte(`{"model":"gpt-6.3-astra"}`)))
		req.Header.Set("User-Agent", rawWinUA)
		req.Header.Set("originator", "Codex Desktop")
		req.Header.Set("version", "0.174.0-alpha.17")
		c.Request = req

		upFixed, err := svc.buildUpstreamRequest(context.Background(), c, acctFixed, []byte(`{"model":"gpt-6.3-astra"}`), "tok", true, "", true)
		require.NoError(t, err)
		require.Equal(t, wantFixedUA, upFixed.Header.Get("User-Agent"))
		require.Equal(t, "codex_cli_rs", upFixed.Header.Get("originator"))
		require.Equal(t, "0.185.0", upFixed.Header.Get("version"))
		// TLS policy selects Linux OpenSSL matching the fixed outbound UA.
		require.Equal(t,
			tlsfingerprint.CodexTransportPolicyFor(tlsfingerprint.RoleHTTP, wantFixedUA),
			codexTransportPolicyFor(cfg, acctFixed, tlsfingerprint.RoleHTTP, upFixed.Header.Get("User-Agent")),
		)
		// Inbound headers remain untouched for logging and failover.
		require.Equal(t, rawWinUA, c.Request.Header.Get("User-Agent"))
		require.Equal(t, "Codex Desktop", c.Request.Header.Get("originator"))
		require.Equal(t, "0.174.0-alpha.17", c.Request.Header.Get("version"))

		// Absent version header is not fabricated.
		req.Header.Del("version")
		upNoVer, err := svc.buildUpstreamRequest(context.Background(), c, acctFixed, []byte(`{"model":"gpt-6.3-astra"}`), "tok", true, "", true)
		require.NoError(t, err)
		require.Equal(t, wantFixedUA, upNoVer.Header.Get("User-Agent"))
		require.Equal(t, "codex_cli_rs", upNoVer.Header.Get("originator"))
		require.Empty(t, upNoVer.Header.Get("version"))

		// Failover to off account keeps original Windows UA and originator.
		upOff, err := svc.buildUpstreamRequest(context.Background(), c, acctOff, []byte(`{"model":"gpt-6.3-astra"}`), "tok", true, "", true)
		require.NoError(t, err)
		require.Equal(t, rawWinUA, upOff.Header.Get("User-Agent"))
		require.Equal(t, "Codex Desktop", upOff.Header.Get("originator"))
	})

	t.Run("ws_rewrites_ua_originator_version_and_preserves_ws_headers", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		req := httptest.NewRequest(http.MethodGet, "/v1/responses", nil)
		req.Header.Set("User-Agent", rawWinUA)
		req.Header.Set("originator", "Codex Desktop")
		req.Header.Set("version", "0.174.0-alpha.17")
		req.Header.Set("OpenAI-Beta", "responses_websockets=2026-02-06")
		req.Header.Set("x-codex-installation-id", "dev-win")
		c.Request = req

		wsDecision := OpenAIWSProtocolDecision{Transport: OpenAIUpstreamTransportResponsesWebsocketV2}
		hdr, _ := svc.buildOpenAIWSHeaders(c, acctFixed, "tok", wsDecision, true, "", "", "")
		require.Equal(t, wantFixedUA, hdr.Get("User-Agent"))
		require.Equal(t, "codex_cli_rs", hdr.Get("originator"))
		require.Equal(t, "0.185.0", hdr.Get("version"))
		require.Equal(t, "responses_websockets=2026-02-06", hdr.Get("OpenAI-Beta"))
		require.Equal(t, rawWinUA, c.Request.Header.Get("User-Agent"))
		require.Equal(t, "Codex Desktop", c.Request.Header.Get("originator"))
	})

	t.Run("models_and_native_images_align_ua_originator_version_query_and_tls", func(t *testing.T) {
		upstream := &policyRecordingUpstream{
			httpUpstreamRecorder: httpUpstreamRecorder{
				resp: &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewBufferString(`{"models":[]}`)),
				},
			},
		}
		svcWithUp := &OpenAIGatewayService{cfg: cfg, httpUpstream: upstream}
		svcWithUp.SetCodexFixedUAVersionProvider(stubCodexFixedUAVersionProvider{version: "0.185.0"})

		inHdr := http.Header{}
		inHdr.Set("User-Agent", rawWinUA)
		inHdr.Set("originator", "Codex Desktop")
		inHdr.Set("version", "0.174.0-alpha.17")
		inHdr.Set("x-codex-installation-id", "dev-win")

		_, err := svcWithUp.FetchNativeCodexModelsManifest(context.Background(), acctFixed, "client_version=0.174.0-alpha.17&foo=bar", "", inHdr)
		require.NoError(t, err)
		require.NotNil(t, upstream.lastReq)
		require.Equal(t, wantFixedUA, upstream.lastReq.Header.Get("User-Agent"))
		require.Equal(t, "codex_cli_rs", upstream.lastReq.Header.Get("originator"))
		require.Equal(t, "0.185.0", upstream.lastReq.Header.Get("version"))
		require.Equal(t, "0.185.0", upstream.lastReq.URL.Query().Get("client_version"))
		require.Equal(t, "bar", upstream.lastReq.URL.Query().Get("foo"))
		require.Equal(t, tlsfingerprint.CodexTransportPolicyFor(tlsfingerprint.RoleHTTP, wantFixedUA), upstream.policies[0])
		require.Equal(t, idFromWin, upstream.lastReq.Header.Get("x-codex-installation-id"))
		require.Equal(t, rawWinUA, inHdr.Get("User-Agent"))

		// Synthetic models fetch (no incoming headers) also applies fixed UA, Version, and client_version.
		upstream.lastReq = nil
		upstream.policies = nil
		upstream.resp = &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(bytes.NewBufferString(`{"models":[]}`)),
		}
		_, err = svcWithUp.FetchCodexModelsManifest(context.Background(), acctFixed, "0.174.0", "")
		require.NoError(t, err)
		require.NotNil(t, upstream.lastReq)
		require.Equal(t, wantFixedUA, upstream.lastReq.Header.Get("User-Agent"))
		require.Equal(t, "codex_cli_rs", upstream.lastReq.Header.Get("originator"))
		require.Equal(t, "0.185.0", upstream.lastReq.Header.Get("version"))
		require.Equal(t, "0.185.0", upstream.lastReq.URL.Query().Get("client_version"))

		// Native Codex image path aligns UA, originator, version, installation_id, and TLS policy.
		upstream.lastReq = nil
		upstream.policies = nil
		upstream.resp = &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(bytes.NewBufferString(`{"data":[]}`)),
		}
		imgRec := httptest.NewRecorder()
		imgCtx, _ := gin.CreateTestContext(imgRec)
		imgReq := httptest.NewRequest(http.MethodPost, "/backend-api/codex/images/generations", bytes.NewReader([]byte(`{"model":"gpt-image-2"}`)))
		imgReq.Header.Set("Content-Type", "application/json")
		imgReq.Header.Set("User-Agent", rawWinUA)
		imgReq.Header.Set("originator", "Codex Desktop")
		imgReq.Header.Set("version", "0.174.0-alpha.17")
		imgReq.Header.Set("x-codex-installation-id", "dev-win")
		imgCtx.Request = imgReq

		_, err = svcWithUp.ForwardNativeCodexImage(context.Background(), imgCtx, acctFixed, OpenAIImageEndpointGenerations, []byte(`{"model":"gpt-image-2"}`), "gpt-image-2", "1024x1024")
		require.NoError(t, err)
		require.NotNil(t, upstream.lastReq)
		require.Equal(t, wantFixedUA, upstream.lastReq.Header.Get("User-Agent"))
		require.Equal(t, "codex_cli_rs", upstream.lastReq.Header.Get("originator"))
		require.Equal(t, "0.185.0", upstream.lastReq.Header.Get("version"))
		require.Equal(t, idFromWin, upstream.lastReq.Header.Get("x-codex-installation-id"))
		require.Equal(t, tlsfingerprint.CodexTransportPolicyFor(tlsfingerprint.RoleHTTP, wantFixedUA), upstream.policies[0])
		require.Equal(t, rawWinUA, imgCtx.Request.Header.Get("User-Agent"))
	})
}
