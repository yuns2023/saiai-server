//go:build unit

package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

var uuidV4Pattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func TestParseOpenAICodexPlatformBucket(t *testing.T) {
	tests := []struct {
		name string
		ua   string
		want string
		ok   bool
	}{
		// Windows 11 builds (>= 22000)
		{"win11_22000", "codex_cli_rs/0.180.0 (Windows 10.0.22000; x86_64) WindowsTerminal", "windows|11|x64", true},
		{"win11_22631", "codex_cli_rs/0.180.0 (Windows 10.0.22631; x86_64)", "windows|11|x64", true},
		{"win11_26100", "codex-tui/0.180.0 (Windows 10.0.26100; x86_64)", "windows|11|x64", true},
		{"win11_26200", "Codex Desktop/26.1218.14179.0 (Windows 10.0.26200; x86_64)", "windows|11|x64", true},
		{"win11_26300", "codex_cli_rs/0.180.0 (Windows 10.0.26300; x86_64)", "windows|11|x64", true},
		{"win11_28000", "codex_cli_rs/0.180.0 (Windows 10.0.28000; x86_64)", "windows|11|x64", true},
		{"win11_explicit", "codex_cli_rs/0.180.0 (Windows 11 23H2; x86_64)", "windows|11|x64", true},
		{"win11_arm64", "codex_cli_rs/0.180.0 (Windows 10.0.26100; aarch64)", "windows|11|arm64", true},
		// Windows 10 builds (< 22000) and NT 10.0
		{"win10_18363", "codex_cli_rs/0.180.0 (Windows 10.0.18363; x86_64)", "windows|10|x64", true},
		{"win10_19045", "codex_cli_rs/0.180.0 (Windows 10.0.19045; x86_64)", "windows|10|x64", true},
		{"win_nt_10_win64_x64", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36", "windows|10|x64", true},
		{"win_nt_10_x64", "Codex Desktop/26.1218.0 (Windows NT 10.0; x64)", "windows|10|x64", true},
		{"win10_no_build", "codex_cli_rs/0.180.0 (Windows 10; amd64)", "windows|10|x64", true},
		{"win12_future", "codex_cli_rs/0.180.0 (Windows 12.0; x64)", "windows|12|x64", true},
		// macOS (CLI & Desktop share bucket)
		{"macos_14_arm64", "codex_cli_rs/0.180.0 (macOS 14.5.0; arm64)", "macos|14|arm64", true},
		{"macos_15_cli", "codex_cli_rs/0.180.0 (Mac OS 15.7.3; arm64)", "macos|15|arm64", true},
		{"macos_15_desktop", "Codex Desktop/26.1218.14179.0 (Mac OS 15.7.3; arm64)", "macos|15|arm64", true},
		{"macos_26_arm64", "codex-vscode/0.180.0 (Mac OS 26.2.0; arm64)", "macos|26|arm64", true},
		{"macos_27_arm64", "codex_cli_rs/0.180.0 (Mac OS 27.0.0; arm64)", "macos|27|arm64", true},
		{"osx_15_x64", "codex_cli_rs/0.180.0 (OS X 15.1; x86_64)", "macos|15|x64", true},
		{"macos_x_15_x64", "codex_cli_rs/0.180.0 (Mac OS X 15.1; x86_64)", "macos|15|x64", true},
		// Linux distros
		{"ubuntu_22", "codex_cli_rs/0.180.0 (Ubuntu 22.4.0; x86_64)", "linux|ubuntu|x64", true},
		{"ubuntu_24", "codex_cli_rs/0.180.0 (Ubuntu 24.4.0; x86_64)", "linux|ubuntu|x64", true},
		{"ubuntu_26", "codex_cli_rs/0.180.0 (Ubuntu 26.4.0; x86_64)", "linux|ubuntu|x64", true},
		{"debian_13", "codex_cli_rs/0.180.0 (Debian 13.0.0; x86_64)", "linux|debian|x64", true},
		{"debian_arm64", "codex_cli_rs/0.180.0 (Debian GNU/Linux 12; aarch64)", "linux|debian|arm64", true},
		{"arch_unknown", "codex_cli_rs/0.180.0 (Arch Linux Unknown; x86_64)", "linux|arch|x64", true},
		{"fedora", "codex_cli_rs/0.180.0 (Fedora 41.0.0; x86_64)", "linux|fedora|x64", true},
		{"alpine", "codex_cli_rs/0.180.0 (Alpine 3.20; aarch64)", "linux|alpine|arm64", true},
		{"centos", "codex_cli_rs/0.180.0 (CentOS 9; x86_64)", "linux|centos|x64", true},
		{"rocky", "codex_cli_rs/0.180.0 (Rocky Linux 9; x86_64)", "linux|rocky|x64", true},
		{"alma", "codex_cli_rs/0.180.0 (AlmaLinux 9; x86_64)", "linux|alma|x64", true},
		{"opensuse", "codex_cli_rs/0.180.0 (openSUSE Tumbleweed; x86_64)", "linux|opensuse|x64", true},
		{"suse", "codex_cli_rs/0.180.0 (SUSE Linux 15; x86_64)", "linux|suse|x64", true},
		{"kali", "codex_cli_rs/0.180.0 (Kali 2024.4; x86_64)", "linux|kali|x64", true},
		{"manjaro", "codex_cli_rs/0.180.0 (Manjaro Linux; x86_64)", "linux|manjaro|x64", true},
		{"nixos", "codex_cli_rs/0.180.0 (NixOS 24.11; arm64)", "linux|nixos|arm64", true},
		{"gentoo", "codex_cli_rs/0.180.0 (Gentoo; x86_64)", "linux|gentoo|x64", true},
		{"rhel", "codex_cli_rs/0.180.0 (Red Hat Enterprise Linux 9; x86_64)", "linux|rhel|x64", true},
		{"mint", "codex_cli_rs/0.180.0 (Linux Mint 22; x86_64)", "linux|mint|x64", true},
		{"pop", "codex_cli_rs/0.180.0 (Pop!_OS 22.04; x86_64)", "linux|pop|x64", true},
		{"endeavouros", "codex_cli_rs/0.180.0 (EndeavourOS; x86_64)", "linux|endeavouros|x64", true},
		{"void", "codex_cli_rs/0.180.0 (Void Linux; x86_64)", "linux|void|x64", true},
		{"amazon", "codex_cli_rs/0.180.0 (Amazon Linux 2023; aarch64)", "linux|amazon|arm64", true},
		{"oracle", "codex_cli_rs/0.180.0 (Oracle Linux 9; x86_64)", "linux|oracle|x64", true},
		{"linux_other", "codex_cli_rs/0.180.0 (Linux 6.8.0; x86_64)", "linux|other|x64", true},
		// Invalid / unknown
		{"empty", "", "", false},
		{"no_parens", "codex_cli_rs/0.180.0", "", false},
		{"no_semicolon", "codex_cli_rs/0.180.0 (Mac OS 15.0)", "", false},
		{"unknown_os", "codex_cli_rs/0.180.0 (FreeBSD 14.0; x86_64)", "", false},
		{"unknown_arch", "codex_cli_rs/0.180.0 (Ubuntu 24.4; riscv64)", "", false},
		{"unclosed_paren", "codex_cli_rs/0.180.0 (Ubuntu 24.4; x86_64", "", false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := ParseOpenAICodexPlatformBucket(tc.ua)
			require.Equal(t, tc.ok, ok)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestOpenAICodexInstallationIDDerivationAndIsolation(t *testing.T) {
	secret := strings.Repeat("x", 32)
	pA1 := deriveOpenAICodexInstallationUUID(secret, openAICodexInstallationIDPlatformCtx, 10, "macos|26|arm64")
	pA2 := deriveOpenAICodexInstallationUUID(secret, openAICodexInstallationIDPlatformCtx, 10, "macos|26|arm64")
	pB := deriveOpenAICodexInstallationUUID(secret, openAICodexInstallationIDPlatformCtx, 20, "macos|26|arm64")
	pADiffPlat := deriveOpenAICodexInstallationUUID(secret, openAICodexInstallationIDPlatformCtx, 10, "windows|11|x64")

	require.Regexp(t, uuidV4Pattern, pA1)
	require.Equal(t, pA1, pA2)
	require.NotEqual(t, pA1, pB)
	require.NotEqual(t, pA1, pADiffPlat)

	dA := deriveOpenAICodexInstallationUUID(secret, openAICodexInstallationIDDeviceCtx, 10, "macos|26|arm64")
	dB := deriveOpenAICodexInstallationUUID(secret, openAICodexInstallationIDDeviceCtx, 20, "macos|26|arm64")
	dADiffDev := deriveOpenAICodexInstallationUUID(secret, openAICodexInstallationIDDeviceCtx, 10, "other-device")
	require.Regexp(t, uuidV4Pattern, dA)
	require.NotEqual(t, pA1, dA, "platform and device domains must be separated")
	require.NotEqual(t, dA, dB)
	require.NotEqual(t, dA, dADiffDev)

	// Empty secret falls back deterministically.
	f1 := deriveOpenAICodexInstallationUUID("", openAICodexInstallationIDPlatformCtx, 10, "linux|ubuntu|x64")
	f2 := deriveOpenAICodexInstallationUUID("   ", openAICodexInstallationIDPlatformCtx, 10, "linux|ubuntu|x64")
	require.Regexp(t, uuidV4Pattern, f1)
	require.Equal(t, f1, f2)
}

func TestOpenAICodexInstallationIDFallbackWarner(t *testing.T) {
	saved := codexInstallationIDFallback
	defer func() { codexInstallationIDFallback = saved }()

	now := time.Date(2026, 12, 29, 4, 0, 0, 0, time.UTC)
	var counts []int64
	var lastIDs []int64
	codexInstallationIDFallback = &codexInstallationIDFallbackWarner{
		now: func() time.Time { return now },
		warn: func(count, accountID int64) {
			counts = append(counts, count)
			lastIDs = append(lastIDs, accountID)
		},
	}

	acct := &Account{ID: 7, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Extra: map[string]any{OpenAICodexInstallationIDModeKey: OpenAICodexInstallationIDModePlatform}}
	id1, ok := resolveTargetCodexInstallationID("secret", acct, "weird-ua-no-os", "raw-uuid-1")
	require.True(t, ok)
	require.Regexp(t, uuidV4Pattern, id1)
	require.Equal(t, deriveOpenAICodexInstallationUUID("secret", openAICodexInstallationIDDeviceCtx, 7, "raw-uuid-1"), id1)
	require.Equal(t, []int64{1}, counts)

	// Within 1 hour: suppressed.
	now = now.Add(30 * time.Minute)
	_, ok = resolveTargetCodexInstallationID("secret", acct, "weird-ua-no-os", "raw-uuid-2")
	require.True(t, ok)
	require.Len(t, counts, 1)

	// After 1 hour: emits aggregated count.
	now = now.Add(31 * time.Minute)
	acct2 := &Account{ID: 8, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Extra: map[string]any{OpenAICodexInstallationIDModeKey: OpenAICodexInstallationIDModePlatform}}
	_, ok = resolveTargetCodexInstallationID("secret", acct2, "weird-ua-no-os", "raw-uuid-3")
	require.True(t, ok)
	require.Equal(t, []int64{1, 2}, counts)
	require.Equal(t, []int64{7, 8}, lastIDs)
}

func TestOpenAICodexInstallationIDRewriteHeadersAndBody(t *testing.T) {
	rawID := "11111111-1111-4111-8111-111111111111"
	targetID := "22222222-2222-4222-8222-222222222222"

	// Non-canonical lowercase + canonical uppercase duplicate headers must merge cleanly.
	headers := http.Header{
		"x-codex-installation-id": []string{rawID},
		"X-Codex-Installation-Id": []string{rawID},
		"x-codex-turn-metadata":   []string{`{"installation_id":"` + rawID + `","turn":1,"cwd":"/tmp"}`},
		"X-Codex-Turn-Metadata":   []string{`{"installation_id":"` + rawID + `","turn":2}`},
	}
	require.True(t, rewriteOpenAICodexInstallationIDHeaders(headers, targetID))
	require.Equal(t, []string{targetID}, headers["x-codex-installation-id"])
	require.NotContains(t, headers, "X-Codex-Installation-Id")
	require.Len(t, headers["x-codex-turn-metadata"], 2)
	require.NotContains(t, headers, "X-Codex-Turn-Metadata")
	seenTurns := map[int64]string{}
	for _, meta := range headers["x-codex-turn-metadata"] {
		require.Equal(t, targetID, gjson.Get(meta, "installation_id").String())
		seenTurns[gjson.Get(meta, "turn").Int()] = gjson.Get(meta, "cwd").String()
	}
	require.Equal(t, "/tmp", seenTurns[1])
	require.Contains(t, seenTurns, int64(2))

	// Malformed turn-metadata stays untouched.
	badHeaders := http.Header{"x-codex-turn-metadata": []string{`{not-json`}}
	require.False(t, rewriteOpenAICodexInstallationIDHeaders(badHeaders, targetID))
	require.Equal(t, []string{`{not-json`}, badHeaders["x-codex-turn-metadata"])

	// Body with both fields: both rewritten and JSON escaping valid.
	body := []byte(`{"model":"gpt-5.4","client_metadata":{"x-codex-installation-id":"` + rawID + `","x-codex-turn-metadata":"{\"installation_id\":\"` + rawID + `\",\"sandbox\":\"workspace-write\"}","keep":"yes"}}`)
	rewritten, changed := rewriteOpenAICodexInstallationIDBody(body, targetID)
	require.True(t, changed)
	require.True(t, gjson.ValidBytes(rewritten))
	require.Equal(t, targetID, gjson.GetBytes(rewritten, "client_metadata.x-codex-installation-id").String())
	meta := gjson.GetBytes(rewritten, "client_metadata.x-codex-turn-metadata").String()
	require.True(t, gjson.Valid(meta))
	require.Equal(t, targetID, gjson.Get(meta, "installation_id").String())
	require.Equal(t, "workspace-write", gjson.Get(meta, "sandbox").String())
	require.Equal(t, "yes", gjson.GetBytes(rewritten, "client_metadata.keep").String())
	// Original slice untouched.
	require.Equal(t, rawID, gjson.GetBytes(body, "client_metadata.x-codex-installation-id").String())

	// Old client without installation-id fields: zero injection, no copy.
	oldBody := []byte(`{"model":"gpt-5.4","input":"hello"}`)
	same, changed := rewriteOpenAICodexInstallationIDBody(oldBody, targetID)
	require.False(t, changed)
	require.Equal(t, oldBody, same)
	require.False(t, gjson.GetBytes(same, "client_metadata").Exists())
}

func TestOpenAICodexInstallationIDHTTPAndZstdAndFailover(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rawID := "11111111-1111-4111-8111-111111111111"
	plainBody := []byte(`{"model":"gpt-5.4","client_metadata":{"x-codex-installation-id":"` + rawID + `","x-codex-turn-metadata":"{\"installation_id\":\"` + rawID + `\",\"t\":1}"}}`)
	wireZstd, err := openai.EncodeCodexRequestZstd(plainBody)
	require.NoError(t, err)

	cfg := &config.Config{}
	cfg.JWT.Secret = strings.Repeat("x", 32)
	svc := &OpenAIGatewayService{cfg: cfg}

	accountA := &Account{ID: 101, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Extra: map[string]any{OpenAICodexInstallationIDModeKey: OpenAICodexInstallationIDModePlatform}}
	accountB := &Account{ID: 202, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Extra: map[string]any{OpenAICodexInstallationIDModeKey: OpenAICodexInstallationIDModePlatform}}
	passthroughAcct := &Account{ID: 303, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	nativeRelayAcct := &Account{ID: 404, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Extra: map[string]any{
		"openai_upstream_protocol":       OpenAIUpstreamProtocolCodexNativeRelayV1,
		OpenAICodexInstallationIDModeKey: OpenAICodexInstallationIDModePlatform,
	}}

	makeCtx := func(contentEncoding string, withDecodedCache bool, raw []byte) *gin.Context {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		req := httptest.NewRequest(http.MethodPost, "/backend-api/codex/responses", bytes.NewReader(raw))
		req.Header = http.Header{
			"User-Agent":              []string{"codex_cli_rs/0.180.0 (Mac OS 26.2.0; arm64)"},
			"x-codex-installation-id": []string{rawID},
			"x-codex-turn-metadata":   []string{`{"installation_id":"` + rawID + `"}`},
		}
		if contentEncoding != "" {
			req.Header.Set("Content-Encoding", contentEncoding)
		}
		c.Request = req
		if withDecodedCache {
			c.Set(OpenAIDecodedRequestBodyKey, plainBody)
		}
		return c
	}

	// Passthrough & Native Relay: zero rewrite.
	cPass := makeCtx("zstd", true, wireZstd)
	gotBody, target, err := svc.prepareOpenAICodexInstallationIDHTTP(cPass, passthroughAcct, wireZstd)
	require.NoError(t, err)
	require.Empty(t, target)
	require.Equal(t, wireZstd, gotBody)

	cRelay := makeCtx("zstd", true, wireZstd)
	gotBody, target, err = svc.prepareOpenAICodexInstallationIDHTTP(cRelay, nativeRelayAcct, wireZstd)
	require.NoError(t, err)
	require.Empty(t, target)
	require.Equal(t, wireZstd, gotBody)

	// Zstd with cache + failover A -> B: A and B get distinct UUID v4 values; original request untouched.
	cZstd := makeCtx("zstd", true, wireZstd)
	origHash := OpenAICodexDeviceHash(cZstd.GetHeader("x-codex-installation-id"), plainBody)
	require.NotNil(t, origHash)

	sendA, targetA, err := svc.prepareOpenAICodexInstallationIDHTTP(cZstd, accountA, wireZstd)
	require.NoError(t, err)
	require.Regexp(t, uuidV4Pattern, targetA)
	decodedA, err := decodeCodexRequestZstdBounded(sendA, 1<<20)
	require.NoError(t, err)
	require.Equal(t, targetA, gjson.GetBytes(decodedA, "client_metadata.x-codex-installation-id").String())
	require.Equal(t, targetA, gjson.Get(gjson.GetBytes(decodedA, "client_metadata.x-codex-turn-metadata").String(), "installation_id").String())

	// Failover to Account B using the same unmodified gin.Context and wireZstd.
	sendB, targetB, err := svc.prepareOpenAICodexInstallationIDHTTP(cZstd, accountB, wireZstd)
	require.NoError(t, err)
	require.Regexp(t, uuidV4Pattern, targetB)
	require.NotEqual(t, targetA, targetB)
	decodedB, err := decodeCodexRequestZstdBounded(sendB, 1<<20)
	require.NoError(t, err)
	require.Equal(t, targetB, gjson.GetBytes(decodedB, "client_metadata.x-codex-installation-id").String())
	require.Equal(t, rawID, cZstd.Request.Header["x-codex-installation-id"][0])
	require.Equal(t, origHash, OpenAICodexDeviceHash(cZstd.GetHeader("x-codex-installation-id"), plainBody))

	// Zstd without cache fallback still works.
	cNoCache := makeCtx("zstd", false, wireZstd)
	sendFallback, targetFallback, err := svc.prepareOpenAICodexInstallationIDHTTP(cNoCache, accountA, wireZstd)
	require.NoError(t, err)
	require.Equal(t, targetA, targetFallback)
	decodedFallback, err := decodeCodexRequestZstdBounded(sendFallback, 1<<20)
	require.NoError(t, err)
	require.Equal(t, targetA, gjson.GetBytes(decodedFallback, "client_metadata.x-codex-installation-id").String())

	// Corrupted zstd fails closed.
	cBadZstd := makeCtx("zstd", false, []byte("not-valid-zstd"))
	_, _, err = svc.prepareOpenAICodexInstallationIDHTTP(cBadZstd, accountA, []byte("not-valid-zstd"))
	require.Error(t, err)

	// Old client zstd body without installation-id: byte-for-byte identical.
	oldPlain := []byte(`{"model":"gpt-5.4","input":"old-cli"}`)
	oldWire, err := openai.EncodeCodexRequestZstd(oldPlain)
	require.NoError(t, err)
	cOld := makeCtx("zstd", false, oldWire)
	delete(cOld.Request.Header, "x-codex-installation-id")
	delete(cOld.Request.Header, "x-codex-turn-metadata")
	sendOld, targetOld, err := svc.prepareOpenAICodexInstallationIDHTTP(cOld, accountA, oldWire)
	require.NoError(t, err)
	require.Empty(t, targetOld)
	require.True(t, bytes.Equal(oldWire, sendOld))
}

func TestOpenAIWSV2PassthroughInstallationIDRewriteAndFailover(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rawID := "11111111-1111-4111-8111-111111111111"
	rawID2 := "33333333-3333-4333-8333-333333333333"
	cfg := &config.Config{}
	cfg.JWT.Secret = strings.Repeat("x", 32)
	cfg.Security.URLAllowlist.Enabled = false
	cfg.Gateway.OpenAIWS.Enabled = true
	cfg.Gateway.OpenAIWS.OAuthEnabled = true
	cfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true
	cfg.Gateway.OpenAIWS.ModeRouterV2Enabled = true
	cfg.Gateway.OpenAIWS.IngressModeDefault = OpenAIWSIngressModePassthrough
	cfg.Gateway.OpenAIWS.DialTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.ReadTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.WriteTimeoutSeconds = 3

	accountA := &Account{ID: 501, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Concurrency: 1, Extra: map[string]any{
		OpenAICodexInstallationIDModeKey:               OpenAICodexInstallationIDModePlatform,
		"openai_oauth_responses_websockets_v2_enabled": true,
		"openai_oauth_responses_websockets_v2_mode":    OpenAIWSIngressModePassthrough,
	}}
	accountB := &Account{ID: 502, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Concurrency: 1, Extra: map[string]any{
		OpenAICodexInstallationIDModeKey:               OpenAICodexInstallationIDModePlatform,
		"openai_oauth_responses_websockets_v2_enabled": true,
		"openai_oauth_responses_websockets_v2_mode":    OpenAIWSIngressModePassthrough,
	}}
	expectedA := deriveOpenAICodexInstallationUUID(cfg.JWT.Secret, openAICodexInstallationIDPlatformCtx, 501, "linux|ubuntu|x64")
	expectedB := deriveOpenAICodexInstallationUUID(cfg.JWT.Secret, openAICodexInstallationIDPlatformCtx, 502, "linux|ubuntu|x64")

	firstFrame := []byte(`{"type":"response.create","model":"gpt-5.4","client_metadata":{"x-codex-installation-id":"` + rawID + `","x-codex-turn-metadata":"{\"installation_id\":\"` + rawID + `\",\"tz\":\"UTC\"}"}}`)
	secondFrame := []byte(`{"type":"response.create","model":"gpt-5.4","client_metadata":{"x-codex-installation-id":"` + rawID2 + `","x-codex-turn-metadata":"{\"installation_id\":\"` + rawID2 + `\"}"}}`)

	var mu sync.Mutex
	var capturedHeaders []http.Header
	var capturedUpstreamWrites [][]byte
	writeCh := make(chan int, 4)
	attempt := 0
	dialer := openAIWSDialerFunc(func(_ context.Context, _ string, headers http.Header, _ string) (openAIWSClientConn, int, http.Header, error) {
		mu.Lock()
		attempt++
		cur := attempt
		copied := make(http.Header, len(headers))
		for k, v := range headers {
			copied[k] = append([]string(nil), v...)
		}
		capturedHeaders = append(capturedHeaders, copied)
		mu.Unlock()
		if cur == 1 {
			return nil, http.StatusTooManyRequests, http.Header{}, errors.New("429 rate limited")
		}
		return &gatedWSWriteConn{
			openAIWSCaptureConn: &openAIWSCaptureConn{},
			events: [][]byte{
				[]byte(`{"type":"response.completed","response":{"id":"resp_1","usage":{"input_tokens":1,"output_tokens":1}}}`),
				[]byte(`{"type":"response.completed","response":{"id":"resp_2","usage":{"input_tokens":1,"output_tokens":1}}}`),
			},
			writeCh: writeCh,
			onWrite: func(p []byte) {
				mu.Lock()
				capturedUpstreamWrites = append(capturedUpstreamWrites, append([]byte(nil), p...))
				n := len(capturedUpstreamWrites)
				mu.Unlock()
				writeCh <- n
			},
		}, http.StatusSwitchingProtocols, http.Header{}, nil
	})
	svc := &OpenAIGatewayService{cfg: cfg, openaiWSPassthroughDialer: dialer, openaiWSResolver: NewOpenAIWSProtocolResolver(cfg), cache: &stubGatewayCache{}}

	var clientSawRawFirstFrame bool
	serverDone := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(serverDone)
		conn, err := coderws.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.CloseNow() }()
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = r
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		typ, first, err := conn.Read(ctx)
		if err != nil {
			return
		}
		clientSawRawFirstFrame = gjson.GetBytes(first, "client_metadata.x-codex-installation-id").String() == rawID
		hooks := &OpenAIWSIngressHooks{
			TransformUpstreamPayload: func(_ int, payload []byte) ([]byte, error) {
				// Simulate timezone transform running before installation-id rewrite.
				return bytes.ReplaceAll(payload, []byte("UTC"), []byte("America/New_York")), nil
			},
			OnAccountExhausted: func(failoverErr *OpenAIWSAccountFailoverError) (*OpenAIWSFailoverTarget, error) {
				// Confirm replay payload keeps the original raw ID.
				require.Equal(t, rawID, gjson.GetBytes(failoverErr.ReplayPayload(), "client_metadata.x-codex-installation-id").String())
				return &OpenAIWSFailoverTarget{Account: accountB, Token: "TOKEN_B"}, nil
			},
		}
		wsErr := svc.ProxyResponsesWebSocketFromClient(ctx, c, conn, accountA, "TOKEN_A", typ, first, hooks)
		if wsErr != nil {
			t.Logf("ProxyResponsesWebSocketFromClient error: %v", wsErr)
		}
	}))
	defer server.Close()

	dialHeaders := http.Header{
		"User-Agent":              []string{"codex_cli_rs/0.180.0 (Ubuntu 24.4.0; x86_64)"},
		"originator":              []string{"codex_cli_rs"},
		"x-codex-installation-id": []string{rawID},
		"x-codex-turn-metadata":   []string{`{"installation_id":"` + rawID + `"}`},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	clientConn, _, err := coderws.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), &coderws.DialOptions{HTTPHeader: dialHeaders})
	require.NoError(t, err)
	defer func() { _ = clientConn.CloseNow() }()

	require.NoError(t, clientConn.Write(ctx, coderws.MessageText, firstFrame))
	_, _, err = clientConn.Read(ctx)
	require.NoError(t, err)
	require.NoError(t, clientConn.Write(ctx, coderws.MessageText, secondFrame))
	_, _, err = clientConn.Read(ctx)
	require.NoError(t, err)
	_ = clientConn.Close(coderws.StatusNormalClosure, "")
	<-serverDone

	require.True(t, clientSawRawFirstFrame)
	require.Len(t, capturedHeaders, 2)
	// Attempt 1 used Account A's UUID.
	require.Equal(t, expectedA, headerValueFold(capturedHeaders[0], "x-codex-installation-id"))
	require.Equal(t, expectedA, extractTurnMetadataInstallationID(headerValueFold(capturedHeaders[0], "x-codex-turn-metadata")))
	// Attempt 2 (after early 429 failover) used Account B's UUID.
	require.Equal(t, expectedB, headerValueFold(capturedHeaders[1], "x-codex-installation-id"))
	require.Equal(t, expectedB, extractTurnMetadataInstallationID(headerValueFold(capturedHeaders[1], "x-codex-turn-metadata")))

	require.Len(t, capturedUpstreamWrites, 2)
	for _, w := range capturedUpstreamWrites {
		require.Equal(t, expectedB, gjson.GetBytes(w, "client_metadata.x-codex-installation-id").String())
		meta := gjson.GetBytes(w, "client_metadata.x-codex-turn-metadata").String()
		require.Equal(t, expectedB, gjson.Get(meta, "installation_id").String())
	}
	// Timezone transform composed cleanly on frame 1.
	require.Contains(t, gjson.GetBytes(capturedUpstreamWrites[0], "client_metadata.x-codex-turn-metadata").String(), "America/New_York")
}

type openAIWSDialerFunc func(ctx context.Context, wsURL string, headers http.Header, proxyURL string) (openAIWSClientConn, int, http.Header, error)

func (f openAIWSDialerFunc) Dial(ctx context.Context, wsURL string, headers http.Header, proxyURL string) (openAIWSClientConn, int, http.Header, error) {
	return f(ctx, wsURL, headers, proxyURL)
}

type gatedWSWriteConn struct {
	*openAIWSCaptureConn
	events  [][]byte
	index   int
	writeCh chan int
	onWrite func([]byte)
}

func (g *gatedWSWriteConn) WriteFrame(_ context.Context, _ coderws.MessageType, payload []byte) error {
	if g.onWrite != nil {
		g.onWrite(payload)
	}
	return nil
}
func (g *gatedWSWriteConn) ReadFrame(ctx context.Context) (coderws.MessageType, []byte, error) {
	if g.index >= len(g.events) {
		return 0, nil, io.EOF
	}
	wantWrite := g.index + 1
	for {
		select {
		case n := <-g.writeCh:
			if n >= wantWrite {
				payload := g.events[g.index]
				g.index++
				return coderws.MessageText, payload, nil
			}
		case <-ctx.Done():
			return 0, nil, ctx.Err()
		}
	}
}

func TestOpenAICodexInstallationIDDeviceModeWSLaterFrameAndValidation(t *testing.T) {
	cfg := &config.Config{}
	cfg.JWT.Secret = strings.Repeat("x", 32)
	svc := &OpenAIGatewayService{cfg: cfg}
	acct := &Account{ID: 601, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Extra: map[string]any{OpenAICodexInstallationIDModeKey: OpenAICodexInstallationIDModeDevice}}

	// No ID on handshake or first frame; later frame carries one -> must still rewrite.
	rw, err := svc.newOpenAICodexInstallationIDWSRewriter(acct, http.Header{"User-Agent": []string{"codex_cli_rs/0.180.0 (Ubuntu 24.4.0; x86_64)"}}, nil, []byte(`{"type":"response.create"}`))
	require.NoError(t, err)
	require.NotNil(t, rw)
	require.False(t, rw.rewriteHandshakeHeaders(http.Header{}))
	laterRaw := "44444444-4444-4444-8444-444444444444"
	laterFrame := []byte(`{"type":"response.create","client_metadata":{"x-codex-installation-id":"` + laterRaw + `","x-codex-turn-metadata":"{\"installation_id\":\"` + laterRaw + `\"}"}}`)
	out, changed, err := rw.rewriteFrame(laterFrame)
	require.NoError(t, err)
	require.True(t, changed)
	want := deriveOpenAICodexInstallationUUID(cfg.JWT.Secret, openAICodexInstallationIDDeviceCtx, 601, laterRaw)
	require.Equal(t, want, gjson.GetBytes(out, "client_metadata.x-codex-installation-id").String())
	require.Equal(t, want, gjson.Get(gjson.GetBytes(out, "client_metadata.x-codex-turn-metadata").String(), "installation_id").String())

	// Native relay and non-OAuth return nil rewriter and passthrough mode.
	relay := &Account{ID: 602, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Extra: map[string]any{
		"openai_upstream_protocol":       OpenAIUpstreamProtocolCodexNativeRelayV1,
		OpenAICodexInstallationIDModeKey: OpenAICodexInstallationIDModePlatform,
	}}
	require.Equal(t, OpenAICodexInstallationIDModePassthrough, relay.GetOpenAICodexInstallationIDMode())
	relayRW, err := svc.newOpenAICodexInstallationIDWSRewriter(relay, http.Header{}, nil, laterFrame)
	require.NoError(t, err)
	require.Nil(t, relayRW)

	// Validation & normalization.
	require.NoError(t, ValidateOpenAICodexInstallationIDExtra(nil))
	require.NoError(t, ValidateOpenAICodexInstallationIDExtra(map[string]any{OpenAICodexInstallationIDModeKey: ""}))
	require.NoError(t, ValidateOpenAICodexInstallationIDExtra(map[string]any{OpenAICodexInstallationIDModeKey: "passthrough"}))
	require.NoError(t, ValidateOpenAICodexInstallationIDExtra(map[string]any{OpenAICodexInstallationIDModeKey: "PLATFORM"}))
	require.NoError(t, ValidateOpenAICodexInstallationIDExtra(map[string]any{OpenAICodexInstallationIDModeKey: "device"}))
	require.ErrorIs(t, ValidateOpenAICodexInstallationIDExtra(map[string]any{OpenAICodexInstallationIDModeKey: "bogus"}), ErrInvalidOpenAICodexInstallationIDMode)
	require.ErrorIs(t, ValidateOpenAICodexInstallationIDExtra(map[string]any{OpenAICodexInstallationIDModeKey: true}), ErrInvalidOpenAICodexInstallationIDMode)

	extra := map[string]any{OpenAICodexInstallationIDModeKey: "passthrough", "keep": 1}
	require.NoError(t, NormalizeOpenAICodexInstallationIDExtra(extra))
	require.NotContains(t, extra, OpenAICodexInstallationIDModeKey)
	require.Equal(t, 1, extra["keep"])

	require.ErrorIs(t, validateOpenAICodexInstallationIDForAccount(relay), ErrUnsupportedOpenAICodexInstallationIDMode)
	claude := &Account{ID: 603, Platform: PlatformAnthropic, Type: AccountTypeOAuth, Extra: map[string]any{OpenAICodexInstallationIDModeKey: "platform"}}
	require.ErrorIs(t, validateOpenAICodexInstallationIDForAccount(claude), ErrUnsupportedOpenAICodexInstallationIDMode)
}

func TestAdminServiceBulkUpdateCodexInstallationIDMode(t *testing.T) {
	openAI := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Extra: map[string]any{OpenAICodexInstallationIDModeKey: "platform"}}
	anthropic := &Account{ID: 2, Platform: PlatformAnthropic, Type: AccountTypeOAuth, Extra: map[string]any{}}
	repo := &singleDeviceBulkRepo{
		accountRepoStubForBulkUpdate: accountRepoStubForBulkUpdate{getByIDsAccounts: []*Account{openAI, anthropic}},
	}
	adminSvc := &adminServiceImpl{accountRepo: repo}

	// Reject enabling non-passthrough on non-OpenAI-OAuth.
	_, err := adminSvc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{
		AccountIDs: []int64{1, 2},
		Extra:      map[string]any{OpenAICodexInstallationIDModeKey: "device"},
	})
	require.ErrorIs(t, err, ErrUnsupportedOpenAICodexInstallationIDMode)

	// Reject invalid enum value.
	_, err = adminSvc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{
		AccountIDs: []int64{1},
		Extra:      map[string]any{OpenAICodexInstallationIDModeKey: "invalid"},
	})
	require.ErrorIs(t, err, ErrInvalidOpenAICodexInstallationIDMode)

	// Setting passthrough removes the key via ExtraDeleteKeys instead of leaving stale platform/device.
	_, err = adminSvc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{
		AccountIDs: []int64{1},
		Extra:      map[string]any{OpenAICodexInstallationIDModeKey: "passthrough"},
	})
	require.NoError(t, err)
	require.NotContains(t, repo.lastBulk.Extra, OpenAICodexInstallationIDModeKey)
	require.Equal(t, []string{OpenAICodexInstallationIDModeKey}, repo.lastBulk.ExtraDeleteKeys)
}

func TestOpenAICodexInstallationIDDuplicateMetadataMatrix(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rawID1 := "11111111-1111-4111-8111-111111111111"
	rawID2 := "99999999-9999-4999-8999-999999999999"

	cfg := &config.Config{}
	cfg.JWT.Secret = strings.Repeat("x", 32)
	svc := &OpenAIGatewayService{cfg: cfg}
	platformAcct := &Account{ID: 701, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Extra: map[string]any{OpenAICodexInstallationIDModeKey: OpenAICodexInstallationIDModePlatform}}
	deviceAcct := &Account{ID: 702, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Extra: map[string]any{OpenAICodexInstallationIDModeKey: OpenAICodexInstallationIDModeDevice}}
	passthroughAcct := &Account{ID: 703, Platform: PlatformOpenAI, Type: AccountTypeOAuth}

	cases := []struct {
		name    string
		headers http.Header
		body    []byte
	}{
		{
			name:    "dup_top_level_client_metadata",
			headers: http.Header{"User-Agent": []string{"codex_cli_rs/0.180.0 (Ubuntu 24.4.0; x86_64)"}},
			body:    []byte(`{"model":"gpt-5.4","client_metadata":{"x-codex-installation-id":"` + rawID1 + `"},"client_metadata":{"x-codex-installation-id":"` + rawID2 + `"}}`),
		},
		{
			name:    "dup_client_metadata_installation_id_even_with_empty",
			headers: http.Header{"User-Agent": []string{"codex_cli_rs/0.180.0 (Ubuntu 24.4.0; x86_64)"}},
			body:    []byte(`{"model":"gpt-5.4","client_metadata":{"x-codex-installation-id":"` + rawID1 + `","x-codex-installation-id":""}}`),
		},
		{
			name:    "dup_client_metadata_turn_metadata_even_with_non_string",
			headers: http.Header{"User-Agent": []string{"codex_cli_rs/0.180.0 (Ubuntu 24.4.0; x86_64)"}},
			body:    []byte(`{"model":"gpt-5.4","client_metadata":{"x-codex-turn-metadata":"{\"installation_id\":\"` + rawID1 + `\"}","x-codex-turn-metadata":123}}`),
		},
		{
			name: "dup_header_turn_metadata_installation_id",
			headers: http.Header{
				"User-Agent":            []string{"codex_cli_rs/0.180.0 (Ubuntu 24.4.0; x86_64)"},
				"x-codex-turn-metadata": []string{`{"installation_id":"` + rawID1 + `","installation_id":"` + rawID2 + `"}`},
			},
			body: []byte(`{"model":"gpt-5.4"}`),
		},
		{
			name:    "dup_body_turn_metadata_installation_id",
			headers: http.Header{"User-Agent": []string{"codex_cli_rs/0.180.0 (Ubuntu 24.4.0; x86_64)"}},
			body:    []byte(`{"model":"gpt-5.4","client_metadata":{"x-codex-turn-metadata":"{\"installation_id\":\"` + rawID1 + `\",\"installation_id\":\"` + rawID2 + `\"}"}}`),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, acct := range []*Account{platformAcct, deviceAcct} {
				// HTTP plaintext
				cPlain, _ := gin.CreateTestContext(httptest.NewRecorder())
				reqPlain := httptest.NewRequest(http.MethodPost, "/backend-api/codex/responses", bytes.NewReader(tc.body))
				reqPlain.Header = tc.headers.Clone()
				cPlain.Request = reqPlain
				_, _, err := svc.prepareOpenAICodexInstallationIDHTTP(cPlain, acct, tc.body)
				require.ErrorIs(t, err, ErrDuplicateCodexInstallationMetadata)

				// HTTP zstd
				wire, encErr := openai.EncodeCodexRequestZstd(tc.body)
				require.NoError(t, encErr)
				cZstd, _ := gin.CreateTestContext(httptest.NewRecorder())
				reqZstd := httptest.NewRequest(http.MethodPost, "/backend-api/codex/responses", bytes.NewReader(wire))
				reqZstd.Header = tc.headers.Clone()
				reqZstd.Header.Set("Content-Encoding", "zstd")
				cZstd.Request = reqZstd
				_, _, err = svc.prepareOpenAICodexInstallationIDHTTP(cZstd, acct, wire)
				require.ErrorIs(t, err, ErrDuplicateCodexInstallationMetadata)

				// WS handshake / first frame
				_, err = svc.newOpenAICodexInstallationIDWSRewriter(acct, tc.headers, nil, tc.body)
				require.ErrorIs(t, err, ErrDuplicateCodexInstallationMetadata)

				// WS later frame (for body-based duplicates)
				if tc.name != "dup_header_turn_metadata_installation_id" {
					rw, rwErr := svc.newOpenAICodexInstallationIDWSRewriter(acct, http.Header{"User-Agent": []string{"codex_cli_rs/0.180.0 (Ubuntu 24.4.0; x86_64)"}}, nil, []byte(`{"type":"response.create"}`))
					require.NoError(t, rwErr)
					_, _, err = rw.rewriteFrame(tc.body)
					require.ErrorIs(t, err, ErrDuplicateCodexInstallationMetadata)
				}
			}

			// Passthrough mode is completely unaffected.
			cPass, _ := gin.CreateTestContext(httptest.NewRecorder())
			reqPass := httptest.NewRequest(http.MethodPost, "/backend-api/codex/responses", bytes.NewReader(tc.body))
			reqPass.Header = tc.headers.Clone()
			cPass.Request = reqPass
			out, target, err := svc.prepareOpenAICodexInstallationIDHTTP(cPass, passthroughAcct, tc.body)
			require.NoError(t, err)
			require.Empty(t, target)
			require.Equal(t, tc.body, out)
		})
	}
}

func TestOpenAICodexInstallationIDNativeImagesAndModels(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rawID := "11111111-1111-4111-8111-111111111111"
	dupMeta := `{"installation_id":"` + rawID + `","installation_id":"22222222-2222-4222-8222-222222222222"}`

	cfg := &config.Config{}
	cfg.JWT.Secret = strings.Repeat("x", 32)
	cfg.Security.URLAllowlist.Enabled = false

	oauthPlatform := &Account{
		ID: 801, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Concurrency: 1,
		Credentials: map[string]any{"access_token": "TEST_ONLY_OAUTH_TOKEN"},
		Extra:       map[string]any{OpenAICodexInstallationIDModeKey: OpenAICodexInstallationIDModePlatform},
	}
	oauthDevice := &Account{
		ID: 802, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Concurrency: 1,
		Credentials: map[string]any{"access_token": "TEST_ONLY_OAUTH_TOKEN"},
		Extra:       map[string]any{OpenAICodexInstallationIDModeKey: OpenAICodexInstallationIDModeDevice},
	}
	nativeRelay := &Account{
		ID: 803, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Concurrency: 1,
		Credentials: map[string]any{"api_key": "TEST_ONLY_RELAY_KEY", "base_url": "https://relay.example.com"},
		Extra: map[string]any{
			"openai_upstream_protocol":       OpenAIUpstreamProtocolCodexNativeRelayV1,
			OpenAICodexInstallationIDModeKey: OpenAICodexInstallationIDModePlatform,
		},
	}
	wantPlatform := deriveOpenAICodexInstallationUUID(cfg.JWT.Secret, openAICodexInstallationIDPlatformCtx, oauthPlatform.ID, "macos|26|arm64")
	wantDevice := deriveOpenAICodexInstallationUUID(cfg.JWT.Secret, openAICodexInstallationIDDeviceCtx, oauthDevice.ID, rawID)

	// 1. ForwardNativeCodexImage: JSON body + header rewritten for OAuth platform; untouched for nativeRelay.
	t.Run("native_images_json_and_relay_and_multipart_and_dup", func(t *testing.T) {
		jsonBody := []byte(`{"model":"gpt-image-1","prompt":"cat","client_metadata":{"x-codex-installation-id":"` + rawID + `","x-codex-turn-metadata":"{\"installation_id\":\"` + rawID + `\"}"}}`)
		makeImgCtx := func(contentType string, payload []byte, turnMeta string) *gin.Context {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			req := httptest.NewRequest(http.MethodPost, "/backend-api/codex/images/generations", bytes.NewReader(payload))
			req.Header = http.Header{
				"User-Agent":              []string{"codex_cli_rs/0.180.0 (Mac OS 26.2.0; arm64)"},
				"originator":              []string{"codex_cli_rs"},
				"Content-Type":            []string{contentType},
				"x-codex-installation-id": []string{rawID},
				"x-codex-turn-metadata":   []string{turnMeta},
			}
			c.Request = req
			return c
		}

		// OAuth platform + JSON body
		var capturedReq *http.Request
		var capturedBody []byte
		imgUpstream := &capturingHTTPUpstream{fn: func(req *http.Request) (*http.Response, error) {
			capturedReq = req
			b, _ := io.ReadAll(req.Body)
			capturedBody = b
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"data":[{"b64_json":"AA=="}]}`)),
			}, nil
		}}
		imgSvc := &OpenAIGatewayService{cfg: cfg, httpUpstream: imgUpstream, cache: &stubGatewayCache{}}
		c := makeImgCtx("application/json", jsonBody, `{"installation_id":"`+rawID+`"}`)
		_, err := imgSvc.ForwardNativeCodexImage(context.Background(), c, oauthPlatform, OpenAIImageEndpointGenerations, jsonBody, "gpt-image-1", "1024x1024")
		require.NoError(t, err)
		require.Equal(t, wantPlatform, headerValueFold(capturedReq.Header, "x-codex-installation-id"))
		require.Equal(t, wantPlatform, extractTurnMetadataInstallationID(headerValueFold(capturedReq.Header, "x-codex-turn-metadata")))
		require.Equal(t, wantPlatform, gjson.GetBytes(capturedBody, "client_metadata.x-codex-installation-id").String())
		require.Equal(t, wantPlatform, gjson.Get(gjson.GetBytes(capturedBody, "client_metadata.x-codex-turn-metadata").String(), "installation_id").String())
		// Original request headers and slice untouched.
		require.Equal(t, rawID, c.Request.Header["x-codex-installation-id"][0])
		require.Equal(t, rawID, gjson.GetBytes(jsonBody, "client_metadata.x-codex-installation-id").String())

		// OAuth device + multipart body: header rewritten, multipart body byte-for-byte intact.
		multipartBody := []byte("--b\r\nContent-Disposition: form-data; name=\"prompt\"\r\n\r\nhello\r\n--b--\r\n")
		cMP := makeImgCtx("multipart/form-data; boundary=b", multipartBody, `{"installation_id":"`+rawID+`"}`)
		_, err = imgSvc.ForwardNativeCodexImage(context.Background(), cMP, oauthDevice, OpenAIImageEndpointEdits, multipartBody, "gpt-image-1", "1024x1024")
		require.NoError(t, err)
		require.Equal(t, wantDevice, headerValueFold(capturedReq.Header, "x-codex-installation-id"))
		require.Equal(t, multipartBody, capturedBody)

		// Native relay: passes through raw ID verbatim.
		cRelay := makeImgCtx("application/json", jsonBody, `{"installation_id":"`+rawID+`"}`)
		_, err = imgSvc.ForwardNativeCodexImage(context.Background(), cRelay, nativeRelay, OpenAIImageEndpointGenerations, jsonBody, "gpt-image-1", "1024x1024")
		require.NoError(t, err)
		require.Equal(t, rawID, headerValueFold(capturedReq.Header, "x-codex-installation-id"))
		require.Equal(t, rawID, gjson.GetBytes(capturedBody, "client_metadata.x-codex-installation-id").String())

		// Duplicate turn-metadata key rejected fail-closed with ErrDuplicateCodexInstallationMetadata.
		cDup := makeImgCtx("application/json", jsonBody, dupMeta)
		_, err = imgSvc.ForwardNativeCodexImage(context.Background(), cDup, oauthPlatform, OpenAIImageEndpointGenerations, jsonBody, "gpt-image-1", "1024x1024")
		require.ErrorIs(t, err, ErrDuplicateCodexInstallationMetadata)

		// Zstd JSON body reuses OpenAIDecodedRequestBodyKey without re-decoding wire bytes.
		invalidWire := []byte("not-actually-zstd-wire-bytes")
		cZstdCached := makeImgCtx("application/json", invalidWire, `{"installation_id":"`+rawID+`"}`)
		cZstdCached.Request.Header.Set("Content-Encoding", "zstd")
		cZstdCached.Set(OpenAIDecodedRequestBodyKey, jsonBody)
		_, err = imgSvc.ForwardNativeCodexImage(context.Background(), cZstdCached, oauthPlatform, OpenAIImageEndpointGenerations, invalidWire, "gpt-image-1", "1024x1024")
		require.NoError(t, err)
		require.Equal(t, wantPlatform, headerValueFold(capturedReq.Header, "x-codex-installation-id"))
		require.Equal(t, wantPlatform, extractTurnMetadataInstallationID(headerValueFold(capturedReq.Header, "x-codex-turn-metadata")))
		decodedImgBody, err := decodeCodexRequestZstdBounded(capturedBody, 1<<20)
		require.NoError(t, err)
		require.Equal(t, wantPlatform, gjson.GetBytes(decodedImgBody, "client_metadata.x-codex-installation-id").String())
		require.Equal(t, wantPlatform, gjson.Get(gjson.GetBytes(decodedImgBody, "client_metadata.x-codex-turn-metadata").String(), "installation_id").String())
	})

	// 2. FetchNativeCodexModelsManifest: rewrites headers for OAuth; untouched for nativeRelay; rejects duplicates.
	t.Run("codex_models_manifest_and_relay_and_dup", func(t *testing.T) {
		var capturedReq *http.Request
		modelsUpstream := &capturingHTTPUpstream{fn: func(req *http.Request) (*http.Response, error) {
			capturedReq = req
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"models":[]}`)),
			}, nil
		}}
		modelsCfg := *cfg
		modelsCfg.Gateway.TLSFingerprint.Enabled = true
		oauthPlatformTLS := *oauthPlatform
		oauthPlatformTLS.Extra = map[string]any{
			OpenAICodexInstallationIDModeKey: OpenAICodexInstallationIDModePlatform,
			"enable_tls_fingerprint":         true,
		}
		modelsSvc := &OpenAIGatewayService{cfg: &modelsCfg, httpUpstream: modelsUpstream, cache: &stubGatewayCache{}}

		incoming := http.Header{
			"User-Agent":              []string{"codex_cli_rs/0.180.0 (Mac OS 26.2.0; arm64)"},
			"originator":              []string{"codex_cli_rs"},
			"x-codex-installation-id": []string{rawID},
			"x-codex-turn-metadata":   []string{`{"installation_id":"` + rawID + `"}`},
		}
		_, err := modelsSvc.FetchNativeCodexModelsManifest(context.Background(), &oauthPlatformTLS, "client_version=0.180.0", "", incoming)
		require.NoError(t, err)
		require.Equal(t, wantPlatform, headerValueFold(capturedReq.Header, "x-codex-installation-id"))
		require.Equal(t, wantPlatform, extractTurnMetadataInstallationID(headerValueFold(capturedReq.Header, "x-codex-turn-metadata")))
		// Incoming headers untouched.
		require.Equal(t, rawID, incoming["x-codex-installation-id"][0])

		// Native relay passes through raw ID verbatim.
		_, err = modelsSvc.FetchNativeCodexModelsManifest(context.Background(), nativeRelay, "client_version=0.180.0", "", incoming)
		require.NoError(t, err)
		require.Equal(t, rawID, headerValueFold(capturedReq.Header, "x-codex-installation-id"))

		// Duplicate turn-metadata rejected with ErrDuplicateCodexInstallationMetadata (HTTP 400).
		dupIncoming := incoming.Clone()
		dupIncoming["x-codex-turn-metadata"] = []string{dupMeta}
		_, err = modelsSvc.FetchNativeCodexModelsManifest(context.Background(), oauthDevice, "client_version=0.180.0", "", dupIncoming)
		require.ErrorIs(t, err, ErrDuplicateCodexInstallationMetadata)
		require.False(t, IsRetryableCodexModelsManifestError(err))
	})
}

type capturingHTTPUpstream struct {
	fn func(req *http.Request) (*http.Response, error)
}

func (u *capturingHTTPUpstream) Do(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	return u.fn(req)
}

func (u *capturingHTTPUpstream) DoWithTLS(req *http.Request, _ string, _ int64, _ int, _ bool) (*http.Response, error) {
	return u.fn(req)
}

func (u *capturingHTTPUpstream) DoWithTransportPolicy(req *http.Request, _ string, _ int64, _ int, _ tlsfingerprint.TransportPolicy) (*http.Response, error) {
	return u.fn(req)
}
