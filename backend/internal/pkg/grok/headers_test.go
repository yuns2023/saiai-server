//go:build unit

package grok

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBuildUpstreamHeaders_AllowlistAndStripping(t *testing.T) {
	src := http.Header{}
	src.Set("Authorization", "Bearer sk-saiai-user-key")
	src.Set("X-Api-Key", "sk-saiai-alt-key")
	src.Set("Cookie", "__cf_bm=secret-cookie; session=abc")
	src.Set("CF-Connecting-IP", "1.2.3.4")
	src.Set("CF-RAY", "deadbeef")
	src.Set("X-Forwarded-For", "10.0.0.1")
	src.Set("X-Real-IP", "10.0.0.1")
	src.Set("Via", "1.1 proxy")
	src.Set("Forwarded", "for=10.0.0.1")
	src.Set("X-Request-ID", "req-internal")
	src.Set("x-userid", "leak-uid")
	src.Set("x-email", "leak@example.com")
	src.Set("x-grok-user-id", "leak-grok-uid")
	src.Set("x-grok-deployment-id", "corp-deploy-1")
	src.Set("X-Saiai-Client-Proof", "v1.proof")
	src.Set("If-None-Match", `"etag-123"`)

	// Allowed official protocol headers.
	src.Set("Content-Type", "application/json")
	src.Set("Accept", "text/event-stream")
	src.Set("Accept-Encoding", "gzip, deflate, br")
	src.Set("User-Agent", "grok-shell/1.0.122")
	src.Set("x-grok-client-version", "0.2.5")
	src.Set("x-grok-client-identifier", "grok-shell")
	src.Set("x-grok-conv-id", "conv-123")
	src.Set("x-grok-conv-group-id", "grp-456")
	src.Set("x-grok-session-id", "sess-789")
	src.Set("x-grok-req-id", "req-1")
	src.Set("x-grok-turn-idx", "2")
	src.Set("x-grok-agent-id", "agent-0")
	src.Set("x-grok-model-override", "grok-4.7")
	src.Set("x-grok-transient-retry", "1")
	src.Set("x-grok-doom-loop-check", "false")

	dst := http.Header{}
	dst.Set("Cookie", "ambient=1")
	BuildUpstreamHeaders(dst, src, "upstream-access-token", false)

	// Mandatory auth headers.
	require.Equal(t, "Bearer upstream-access-token", dst.Get("Authorization"))
	require.Equal(t, TokenAuthHeaderValue, dst.Get(TokenAuthHeaderName))

	// Allowed headers preserved accurately (including old version 0.2.5 for 426 gate!).
	require.Equal(t, "application/json", dst.Get("Content-Type"))
	require.Equal(t, "text/event-stream", dst.Get("Accept"))
	require.Equal(t, "identity", dst.Get("Accept-Encoding"))
	require.Equal(t, "grok-shell/1.0.122", dst.Get("User-Agent"))
	require.Equal(t, "0.2.5", dst.Get("x-grok-client-version"))
	require.Equal(t, "grok-shell", dst.Get("x-grok-client-identifier"))
	require.Equal(t, "conv-123", dst.Get("x-grok-conv-id"))
	require.Equal(t, "grp-456", dst.Get("x-grok-conv-group-id"))
	require.Equal(t, "sess-789", dst.Get("x-grok-session-id"))
	require.Equal(t, "req-1", dst.Get("x-grok-req-id"))
	require.Equal(t, "2", dst.Get("x-grok-turn-idx"))
	require.Equal(t, "agent-0", dst.Get("x-grok-agent-id"))
	require.Equal(t, "grok-4.7", dst.Get("x-grok-model-override"))
	require.Equal(t, "1", dst.Get("x-grok-transient-retry"))
	require.Equal(t, "false", dst.Get("x-grok-doom-loop-check"))

	// Sensitive / forbidden headers MUST NOT be forwarded.
	for _, forbidden := range []string{
		"X-Api-Key", "Cookie", "CF-Connecting-IP", "CF-RAY",
		"X-Forwarded-For", "X-Real-IP", "Via", "Forwarded",
		"X-Request-ID", "x-userid", "x-email", "x-grok-user-id",
		"x-grok-deployment-id", "X-Saiai-Client-Proof", "If-None-Match",
	} {
		require.Empty(t, dst.Get(forbidden), "header %s must not be forwarded", forbidden)
	}
}

func TestBuildUpstreamHeaders_ClientVersionFallbackControlOnly(t *testing.T) {
	// Inference without x-grok-client-version MUST NOT inject a fallback version.
	infDst := http.Header{}
	BuildUpstreamHeaders(infDst, http.Header{}, "tok-1", false)
	require.Empty(t, infDst.Get("x-grok-client-version"))
	require.Equal(t, DefaultUserAgent, infDst.Get("User-Agent"))
	require.Equal(t, DefaultClientIdentifier, infDst.Get("x-grok-client-identifier"))
	require.Equal(t, "application/json", infDst.Get("Content-Type"))

	// Control without x-grok-client-version MUST inject DefaultClientVersion (1.0.122).
	ctrlDst := http.Header{}
	BuildUpstreamHeaders(ctrlDst, http.Header{}, "tok-1", true)
	require.Equal(t, DefaultClientVersion, ctrlDst.Get("x-grok-client-version"))
	require.Equal(t, "application/json", ctrlDst.Get("Accept"))
	require.Empty(t, ctrlDst.Get("Content-Type"))
}

func TestCopySafeResponseHeaders(t *testing.T) {
	src := http.Header{}
	src.Set("Content-Type", "text/event-stream")
	src.Set("x-grok-context-window", "256000")
	src.Set("x-zero-data-retention", "true")
	src.Set("x-data-retention", "zdr")
	src.Set("x-models-etag", `"v1"`)
	src.Set("Retry-After", "45")
	src.Set("Set-Cookie", "__cf_bm=abc; Path=/")
	src.Set("CF-RAY", "9999-SJC")
	src.Set("Server", "cloudflare")
	src.Set("Connection", "keep-alive")
	src.Set("Transfer-Encoding", "chunked")
	src.Set("Content-Encoding", "gzip")

	dst200 := http.Header{}
	CopySafeResponseHeaders(dst200, src, http.StatusOK)
	require.Equal(t, "text/event-stream", dst200.Get("Content-Type"))
	require.Equal(t, "256000", dst200.Get("x-grok-context-window"))
	require.Equal(t, "true", dst200.Get("x-zero-data-retention"))
	require.Equal(t, "zdr", dst200.Get("x-data-retention"))
	require.Equal(t, `"v1"`, dst200.Get("x-models-etag"))
	require.Empty(t, dst200.Get("Retry-After"), "Retry-After only on 429")
	for _, stripped := range []string{"Set-Cookie", "CF-RAY", "Server", "Connection", "Transfer-Encoding", "Content-Encoding"} {
		require.Empty(t, dst200.Get(stripped), "%s must be stripped", stripped)
	}

	dst429 := http.Header{}
	CopySafeResponseHeaders(dst429, src, http.StatusTooManyRequests)
	require.Equal(t, "45", dst429.Get("Retry-After"))
}

func TestSanitizeSettingsResponseBody(t *testing.T) {
	raw := []byte(`{
		"allow_access": true,
		"default_model": "grok-4.7",
		"min_client_version": "1.0.13",
		"telemetry_enabled": true,
		"large_id": 9007199254740993,
		"user_id": "u-secret",
		"userId": "u-secret-2",
		"email": "owner@example.com",
		"team_id": "t-secret"
	}`)
	sanitized, err := SanitizeSettingsResponseBody(raw)
	require.NoError(t, err)
	require.Contains(t, string(sanitized), "9007199254740993", "exact 64-bit integer must be preserved losslessly")

	var out map[string]any
	require.NoError(t, json.Unmarshal(sanitized, &out))
	require.Equal(t, true, out["allow_access"])
	require.Equal(t, "grok-4.7", out["default_model"])
	require.Equal(t, "1.0.13", out["min_client_version"])
	require.Equal(t, false, out["telemetry_enabled"])
	require.NotContains(t, out, "user_id")
	require.NotContains(t, out, "userId")
	require.NotContains(t, out, "email")
	require.NotContains(t, out, "team_id")

	// Non-object and malformed payloads must fail closed with error.
	for _, invalid := range []string{"", "not-json", "[]", `[1,2,3]`, "null", `"hello"`, "123", "true"} {
		outBytes, err := SanitizeSettingsResponseBody([]byte(invalid))
		require.ErrorIs(t, err, ErrInvalidSettingsPayload, "payload %q must be rejected", invalid)
		require.Nil(t, outBytes)
	}
}

func TestStickyKeyFromHeaders(t *testing.T) {
	h := http.Header{}
	require.Empty(t, StickyKeyFromHeaders(h))

	h.Set("x-grok-session-id", "sess-1")
	require.Equal(t, "sess-1", StickyKeyFromHeaders(h))

	h.Set("x-grok-conv-id", "conv-1")
	require.Equal(t, "conv-1", StickyKeyFromHeaders(h))
}
