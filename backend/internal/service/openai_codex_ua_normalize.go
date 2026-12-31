package service

import (
	"net/http"
	"regexp"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const (
	// OpenAICodexUANormalizeEnabledKey stores the per-account opt-in flag in account.extra.
	// When true on a non-relay OpenAI OAuth account, outbound Codex User-Agent headers
	// normalize OS minor version/distro and terminal tokens within the same OS family
	// while keeping the client entrypoint, version, OS family, and CPU architecture intact.
	OpenAICodexUANormalizeEnabledKey = "openai_codex_ua_normalize_enabled"

	codexNormalizedWindowsOS = "Windows 10.0.26100"
	codexNormalizedLinuxOS   = "Ubuntu 24.4.0"
	codexNormalizedMacOS     = "Mac OS 15.7.2"

	codexNormalizedTerminalUnknown = "unknown"
	codexNormalizedTerminalLinux   = "xterm-256color"
	codexNormalizedTerminalMacOS   = "Apple_Terminal/455.1"
)

var (
	// ErrInvalidOpenAICodexUANormalize rejects non-boolean values for openai_codex_ua_normalize_enabled.
	ErrInvalidOpenAICodexUANormalize = infraerrors.BadRequest(
		"INVALID_CODEX_UA_NORMALIZE",
		"openai_codex_ua_normalize_enabled must be a boolean",
	)
	// ErrUnsupportedOpenAICodexUANormalize rejects enabling UA normalization on non-OpenAI-OAuth or relay accounts.
	ErrUnsupportedOpenAICodexUANormalize = infraerrors.BadRequest(
		"UNSUPPORTED_CODEX_UA_NORMALIZE",
		"openai_codex_ua_normalize_enabled is only supported for non-relay OpenAI OAuth accounts",
	)

	// codexUAPrefixRegex matches the "<entrypoint>/<major>.<minor>.<patch>[-pre] "
	// prefix emitted by codex-rs and embedded Codex clients, rejecting non-Codex
	// browser UAs like "Mozilla/5.0 (...)".
	codexUAPrefixRegex = regexp.MustCompile(`^([^/]+)/(\d+\.\d+\.\d+(?:-\S+)?)\s+$`)
)

// ValidateOpenAICodexUANormalizeExtra validates the optional
// openai_codex_ua_normalize_enabled key in account.extra.
func ValidateOpenAICodexUANormalizeExtra(extra map[string]any) error {
	if len(extra) == 0 {
		return nil
	}
	raw, ok := extra[OpenAICodexUANormalizeEnabledKey]
	if !ok || raw == nil {
		return nil
	}
	if _, ok := raw.(bool); !ok {
		return ErrInvalidOpenAICodexUANormalize
	}
	return nil
}

// NormalizeOpenAICodexUANormalizeExtra validates and normalizes
// openai_codex_ua_normalize_enabled in place. False/nil values are removed
// so account.extra stays free of default noise.
func NormalizeOpenAICodexUANormalizeExtra(extra map[string]any) error {
	if err := ValidateOpenAICodexUANormalizeExtra(extra); err != nil {
		return err
	}
	if len(extra) == 0 {
		return nil
	}
	raw, ok := extra[OpenAICodexUANormalizeEnabledKey]
	if !ok {
		return nil
	}
	enabled, ok := raw.(bool)
	if !ok || !enabled {
		delete(extra, OpenAICodexUANormalizeEnabledKey)
		return nil
	}
	extra[OpenAICodexUANormalizeEnabledKey] = true
	return nil
}

// isClearOpenAICodexUANormalizePatch reports whether extra explicitly clears
// openai_codex_ua_normalize_enabled (false or nil).
func isClearOpenAICodexUANormalizePatch(extra map[string]any) bool {
	if len(extra) == 0 {
		return false
	}
	raw, ok := extra[OpenAICodexUANormalizeEnabledKey]
	if !ok {
		return false
	}
	if raw == nil {
		return true
	}
	enabled, ok := raw.(bool)
	return ok && !enabled
}

func validateOpenAICodexUANormalizeForAccount(account *Account) error {
	if account == nil || len(account.Extra) == 0 {
		return nil
	}
	if err := ValidateOpenAICodexUANormalizeExtra(account.Extra); err != nil {
		return err
	}
	raw, ok := account.Extra[OpenAICodexUANormalizeEnabledKey]
	if !ok || raw == nil {
		return nil
	}
	enabled, ok := raw.(bool)
	if !ok {
		return ErrInvalidOpenAICodexUANormalize
	}
	if !enabled {
		return nil
	}
	if !account.IsOpenAIOAuth() || account.IsOpenAICodexNativeRelay() {
		return ErrUnsupportedOpenAICodexUANormalize
	}
	return nil
}

// NormalizeOpenAICodexUserAgent normalizes OS minor version/distro and terminal
// token within the same OS family for a Codex-shaped User-Agent string:
//
//	<entrypoint>/<version> (<os>; <arch>) <terminal> (<client>; <ver>)
//
// It preserves the client entrypoint, version, OS family (Windows/Linux/macOS),
// CPU architecture, and trailing client metadata. Unrecognized or malformed UAs
// are returned unchanged (fail-open).
func NormalizeOpenAICodexUserAgent(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return raw, false
	}
	openIdx := strings.IndexByte(trimmed, '(')
	if openIdx <= 0 {
		return raw, false
	}
	prefix := trimmed[:openIdx]
	prefixMatch := codexUAPrefixRegex.FindStringSubmatch(prefix)
	if len(prefixMatch) < 2 {
		return raw, false
	}
	entrypoint := strings.ToLower(strings.TrimSpace(prefixMatch[1]))
	if entrypoint == "" {
		return raw, false
	}
	closeRel := strings.IndexByte(trimmed[openIdx+1:], ')')
	if closeRel <= 0 {
		return raw, false
	}
	closeIdx := openIdx + 1 + closeRel
	segment := trimmed[openIdx+1 : closeIdx]
	parts := strings.Split(segment, ";")
	// Official and embedded codex-rs UAs emit exactly two semicolon-separated
	// fields inside the platform parenthesis: "<os>; <arch>". Reject extra fields
	// so browser UAs (e.g. "Windows NT 10.0; Win64; x64") or extended custom
	// platform segments fail open instead of silently dropping metadata.
	if len(parts) != 2 {
		return raw, false
	}
	osPart := strings.TrimSpace(parts[0])
	rawArch := strings.TrimSpace(parts[1])
	if osPart == "" || rawArch == "" || strings.EqualFold(rawArch, "win64") {
		return raw, false
	}
	if _, ok := normalizeOpenAICodexArch(rawArch); !ok {
		return raw, false
	}

	osKey, ok := parseOpenAICodexPlatformOS(osPart)
	if !ok {
		return raw, false
	}

	var normOS, normTerminal string
	switch {
	case strings.HasPrefix(osKey, "windows|"):
		normOS = codexNormalizedWindowsOS
		normTerminal = codexNormalizedTerminalUnknown
	case strings.HasPrefix(osKey, "linux|"):
		normOS = codexNormalizedLinuxOS
		if entrypoint == "codex_vscode" || entrypoint == "codex desktop" {
			normTerminal = codexNormalizedTerminalUnknown
		} else {
			normTerminal = codexNormalizedTerminalLinux
		}
	case strings.HasPrefix(osKey, "macos|"):
		normOS = codexNormalizedMacOS
		if entrypoint == "codex_vscode" {
			normTerminal = codexNormalizedTerminalUnknown
		} else {
			normTerminal = codexNormalizedTerminalMacOS
		}
	default:
		return raw, false
	}

	afterParen := trimmed[closeIdx+1:]
	normAfter := normalizeOpenAICodexUATerminalSuffix(afterParen, normTerminal)

	var b strings.Builder
	b.Grow(len(trimmed))
	b.WriteString(prefix)
	b.WriteByte('(')
	b.WriteString(normOS)
	b.WriteString("; ")
	b.WriteString(rawArch)
	b.WriteByte(')')
	b.WriteString(normAfter)
	normalized := b.String()
	if normalized == raw {
		return raw, false
	}
	return normalized, true
}

func normalizeOpenAICodexUATerminalSuffix(afterParen, normTerminal string) string {
	if strings.TrimSpace(afterParen) == "" {
		return afterParen
	}
	if tailParenIdx := strings.IndexByte(afterParen, '('); tailParenIdx >= 0 {
		between := strings.TrimSpace(afterParen[:tailParenIdx])
		if between == "" || strings.ContainsAny(between, " \t\r\n") {
			return afterParen
		}
		return " " + normTerminal + " " + afterParen[tailParenIdx:]
	}
	token := strings.TrimSpace(afterParen)
	if token == "" || strings.ContainsAny(token, " \t\r\n") {
		return afterParen
	}
	return " " + normTerminal
}

// NormalizeOpenAICodexUserAgentForAccount applies same-OS UA normalization when
// enabled on the target non-relay OpenAI OAuth account.
func NormalizeOpenAICodexUserAgentForAccount(account *Account, raw string) string {
	if account == nil || !account.IsOpenAICodexUANormalizeEnabled() {
		return raw
	}
	normalized, _ := NormalizeOpenAICodexUserAgent(raw)
	return normalized
}

// applyOpenAICodexNormalizedUserAgent rewrites User-Agent in outbound headers in
// place when enabled on account, deduplicating any casing variants.
func applyOpenAICodexNormalizedUserAgent(account *Account, headers http.Header) bool {
	if account == nil || !account.IsOpenAICodexUANormalizeEnabled() || len(headers) == 0 {
		return false
	}
	raw := headerValueFold(headers, "user-agent")
	if raw == "" {
		return false
	}
	normalized, changed := NormalizeOpenAICodexUserAgent(raw)
	if !changed {
		return false
	}
	for _, k := range sortedMatchingHeaderKeys(headers, "user-agent") {
		delete(headers, k)
	}
	headers.Set("User-Agent", normalized)
	return true
}
