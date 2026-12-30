package grok

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

// Upstream paths under ChatProxyBaseURL (https://cli-chat-proxy.grok.com/v1).
const (
	PathResponses       = "/responses"
	PathChatCompletions = "/chat/completions"
	PathMessages        = "/messages"
	PathSettings        = "/settings"
	PathModels          = "/models"
	PathModelsV2        = "/models-v2"
	PathStorageLimits   = "/storage/limits"
)

// Public inbound gateway paths under /grok/v1.
const (
	EndpointPathResponses       = "/grok/v1/responses"
	EndpointPathChatCompletions = "/grok/v1/chat/completions"
	EndpointPathMessages        = "/grok/v1/messages"
	EndpointPathSettings        = "/grok/v1/settings"
	EndpointPathModels          = "/grok/v1/models"
	EndpointPathModelsV2        = "/grok/v1/models-v2"
	EndpointPathStorageLimits   = "/grok/v1/storage/limits"
)

// Bounded body and header limits for the Grok gateway.
const (
	MaxInferenceRawBodyBytes  int64 = 64 << 20 // 64 MiB (further bounded by cfg.Gateway.MaxBodySize)
	MaxNonStreamResponseBytes int64 = 16 << 20 // 16 MiB
	MaxControlResponseBytes   int64 = 4 << 20  // 4 MiB
	MaxErrorBodyBytes         int64 = 64 << 10 // 64 KiB
	MaxHeaderValueBytes             = 512
	MaxSSEEventBytes                = 4 << 20 // 4 MiB
	USDTicksPerDollar         int64 = 10_000_000_000
)

// StickyKeyFromHeaders extracts the Grok conversation sticky routing key from
// inbound request headers (x-grok-conv-id, fallback x-grok-session-id).
func StickyKeyFromHeaders(h http.Header) string {
	if h == nil {
		return ""
	}
	if v := sanitizeHeaderValue(h.Get("x-grok-conv-id")); v != "" {
		return v
	}
	return sanitizeHeaderValue(h.Get("x-grok-session-id"))
}

// HasControlChar reports whether s contains ASCII control characters (including CR, LF, NUL).
func HasControlChar(s string) bool {
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b < 0x20 || b == 0x7f {
			return true
		}
	}
	return false
}

func sanitizeHeaderValue(raw string) string {
	v := strings.TrimSpace(raw)
	if v == "" || len(v) > MaxHeaderValueBytes || HasControlChar(v) {
		return ""
	}
	return v
}

// allowedProtocolHeaders is the strict allowlist of Grok CLI protocol headers
// forwarded from the client to upstream. Identity/auth/proxy headers (Cookie,
// Authorization, X-Api-Key, CF-*, X-Forwarded-*, X-Real-IP, Via, Forwarded,
// X-Request-ID, x-userid, x-email, x-grok-user-id, x-grok-deployment-id,
// X-SAIAI-*) are intentionally excluded.
var allowedProtocolHeaders = []string{
	"x-grok-conv-id",
	"x-grok-conv-group-id",
	"x-grok-session-id",
	"x-grok-req-id",
	"x-grok-turn-idx",
	"x-grok-agent-id",
	"x-grok-model-override",
	"x-grok-transient-retry",
	"x-grok-doom-loop-check",
}

// BuildUpstreamHeaders populates dst using a strict allowlist from src plus
// mandatory upstream Grok subscription authentication headers.
//
// Rules:
//   - Always sets Authorization: Bearer <accessToken> and X-XAI-Token-Auth: xai-grok-cli.
//   - On control endpoints (isControl=true):
//   - Falls back x-grok-client-version to DefaultClientVersion (1.0.122) if absent.
//   - Never forwards If-None-Match (shared cache fetches need full 200 bodies).
//   - Defaults Accept to application/json if absent.
//   - On inference endpoints (isControl=false):
//   - Preserves x-grok-client-version verbatim if present; NEVER injects a fallback
//     when absent so upstream's min_client_version (426) gate works accurately.
//   - Defaults Content-Type to application/json if absent.
//   - Preserves safe Accept-Encoding only when explicitly "identity" or "gzip"
//     (strips br/zstd/deflate to avoid undecodable streams or double compression).
func BuildUpstreamHeaders(dst, src http.Header, accessToken string, isControl bool) {
	if dst == nil {
		return
	}
	// Clear any ambient cookies or credentials.
	dst.Del("Cookie")
	dst.Del("X-Api-Key")

	// Mandatory upstream auth headers.
	dst.Set("Authorization", "Bearer "+strings.TrimSpace(accessToken))
	dst.Set(TokenAuthHeaderName, TokenAuthHeaderValue)

	// User-Agent (fallback grok-shell/1.0.122).
	ua := ""
	if src != nil {
		ua = sanitizeHeaderValue(src.Get("User-Agent"))
	}
	if ua == "" {
		ua = DefaultUserAgent
	}
	dst.Set("User-Agent", ua)

	// x-grok-client-identifier (fallback grok-shell).
	ident := ""
	if src != nil {
		ident = sanitizeHeaderValue(src.Get("x-grok-client-identifier"))
	}
	if ident == "" {
		ident = DefaultClientIdentifier
	}
	dst.Set("x-grok-client-identifier", ident)

	// x-grok-client-version: fallback ONLY on control endpoints.
	ver := ""
	if src != nil {
		ver = sanitizeHeaderValue(src.Get("x-grok-client-version"))
	}
	if ver == "" && isControl {
		ver = DefaultClientVersion
	}
	if ver != "" {
		dst.Set("x-grok-client-version", ver)
	}

	// Accept.
	accept := ""
	if src != nil {
		accept = sanitizeHeaderValue(src.Get("Accept"))
	}
	if accept == "" && isControl {
		accept = "application/json"
	}
	if accept != "" {
		dst.Set("Accept", accept)
	}

	// Content-Type (POST inference).
	if !isControl {
		ct := ""
		if src != nil {
			ct = sanitizeHeaderValue(src.Get("Content-Type"))
		}
		if ct == "" {
			ct = "application/json"
		}
		dst.Set("Content-Type", ct)
	}

	// Accept-Encoding: allow only identity or gzip so our gateway always reads
	// plaintext (or gunzips cleanly) without br/zstd failures or double compression.
	if src != nil {
		if ae := sanitizeAcceptEncoding(src.Get("Accept-Encoding"), isControl); ae != "" {
			dst.Set("Accept-Encoding", ae)
		}
	}

	// Safe Grok protocol headers.
	if src != nil {
		for _, name := range allowedProtocolHeaders {
			if val := sanitizeHeaderValue(src.Get(name)); val != "" {
				dst.Set(name, val)
			}
		}
	}
}

func sanitizeAcceptEncoding(raw string, isControl bool) string {
	v := strings.ToLower(strings.TrimSpace(raw))
	if v == "" || HasControlChar(v) {
		return ""
	}
	// Exact single safe values.
	switch v {
	case "identity":
		return "identity"
	case "gzip":
		return "gzip"
	}
	// If client sent a comma list (e.g. "gzip, deflate, br"), pick gzip on
	// control endpoints or identity on inference (avoid upstream SSE buffering).
	for _, part := range strings.Split(v, ",") {
		tok := strings.TrimSpace(strings.Split(part, ";")[0])
		if tok == "gzip" && isControl {
			return "gzip"
		}
		if tok == "identity" {
			return "identity"
		}
	}
	if !isControl {
		return "identity"
	}
	return ""
}

// safeResponseHeaders lists the only upstream protocol headers copied to downstream.
var safeResponseHeaders = []string{
	"Content-Type",
	"x-grok-context-window",
	"x-zero-data-retention",
	"x-data-retention",
	"x-models-etag",
}

// CopySafeResponseHeaders copies only allowlisted protocol headers from upstream
// to downstream, and strips Set-Cookie, CF-*, Server, hop-by-hop, and encoding headers.
func CopySafeResponseHeaders(dst, src http.Header, statusCode int) {
	if dst == nil {
		return
	}
	// Ensure sensitive / hop-by-hop / encoding headers are never emitted.
	for _, forbidden := range []string{
		"Set-Cookie",
		"Server",
		"Connection",
		"Keep-Alive",
		"Transfer-Encoding",
		"Proxy-Authenticate",
		"Proxy-Authorization",
		"Te",
		"Trailer",
		"Upgrade",
		"Content-Encoding",
		"Content-Length",
		"Location",
	} {
		dst.Del(forbidden)
	}
	if src == nil {
		return
	}
	for _, name := range safeResponseHeaders {
		if val := sanitizeHeaderValue(src.Get(name)); val != "" {
			dst.Set(name, val)
		}
	}
	if statusCode == http.StatusTooManyRequests {
		if ra := sanitizeHeaderValue(src.Get("Retry-After")); ra != "" {
			dst.Set("Retry-After", ra)
		}
	}
}

// ExtractSafeResponseHeaders returns a cloned http.Header containing only
// safe protocol headers (suitable for storing in control-plane cache).
func ExtractSafeResponseHeaders(src http.Header, statusCode int) http.Header {
	out := make(http.Header)
	CopySafeResponseHeaders(out, src, statusCode)
	return out
}

// settingsIdentityKeys are account-specific keys stripped from GET /settings
// before caching or returning to shared users.
var settingsIdentityKeys = []string{
	"user_id",
	"userId",
	"email",
	"user_email",
	"userEmail",
	"xai_user_id",
	"team_id",
	"teamId",
}

// ErrInvalidSettingsPayload indicates an upstream GET /settings body is not a
// valid JSON object and must be rejected fail-closed.
var ErrInvalidSettingsPayload = errors.New("grok settings response is not a valid JSON object")

// SanitizeSettingsResponseBody parses an upstream GET /settings JSON object
// using json.RawMessage so unrelated large integers remain lossless, forcibly
// sets "telemetry_enabled": false, and strips account-specific identity fields
// before caching or returning to clients. Non-object or malformed payloads fail
// closed with ErrInvalidSettingsPayload.
func SanitizeSettingsResponseBody(body []byte) ([]byte, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, ErrInvalidSettingsPayload
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &payload); err != nil || payload == nil {
		return nil, ErrInvalidSettingsPayload
	}
	payload["telemetry_enabled"] = json.RawMessage("false")
	for _, key := range settingsIdentityKeys {
		delete(payload, key)
	}
	sanitized, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return sanitized, nil
}
