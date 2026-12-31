package service

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	pkgopenai "github.com/Wei-Shaw/sub2api/internal/pkg/openai"
)

// OpenAICodexFixedUAVersionProvider returns the global Codex version stamped
// into fixed single-UA presets (backed by SettingService).
type OpenAICodexFixedUAVersionProvider interface {
	GetCodexFixedUAVersion(ctx context.Context) string
}

const (
	// OpenAICodexUAModeKey stores the per-account Codex User-Agent policy mode
	// in account.extra: "off" (default, cleaned on save), "normalize", or "fixed".
	OpenAICodexUAModeKey = "openai_codex_ua_mode"
	// OpenAICodexUAFixedPresetKey stores the fixed single-UA OS preset when
	// openai_codex_ua_mode == "fixed": "linux", "windows", or "macos".
	OpenAICodexUAFixedPresetKey = "openai_codex_ua_fixed_preset"
	// OpenAICodexUANormalizeEnabledKey is the legacy PR #406 boolean key kept
	// for backward-compatible reads and automatically migrated/cleaned on writes.
	OpenAICodexUANormalizeEnabledKey = "openai_codex_ua_normalize_enabled"

	OpenAICodexUAModeOff       = "off"
	OpenAICodexUAModeNormalize = "normalize"
	OpenAICodexUAModeFixed     = "fixed"

	OpenAICodexUAFixedPresetLinux   = "linux"
	OpenAICodexUAFixedPresetWindows = "windows"
	OpenAICodexUAFixedPresetMacOS   = "macos"

	codexFixedUAOriginator = "codex_cli_rs"

	codexNormalizedWindowsOS = "Windows 10.0.26100"
	codexNormalizedLinuxOS   = "Ubuntu 24.4.0"
	codexNormalizedMacOS     = "Mac OS 15.7.2"

	codexNormalizedTerminalUnknown = "unknown"
	codexNormalizedTerminalLinux   = "xterm-256color"
	codexNormalizedTerminalMacOS   = "Apple_Terminal/455.1"
)

var (
	// ErrInvalidOpenAICodexUAMode rejects unknown or non-string openai_codex_ua_mode values.
	ErrInvalidOpenAICodexUAMode = infraerrors.BadRequest(
		"INVALID_CODEX_UA_MODE",
		"openai_codex_ua_mode must be one of off, normalize, fixed",
	)
	// ErrInvalidOpenAICodexUAFixedPreset rejects unknown, non-string, or missing presets when mode=fixed.
	ErrInvalidOpenAICodexUAFixedPreset = infraerrors.BadRequest(
		"INVALID_CODEX_UA_FIXED_PRESET",
		"openai_codex_ua_fixed_preset must be one of linux, windows, macos",
	)
	// ErrInvalidOpenAICodexUANormalize rejects non-boolean values for legacy openai_codex_ua_normalize_enabled.
	ErrInvalidOpenAICodexUANormalize = infraerrors.BadRequest(
		"INVALID_CODEX_UA_NORMALIZE",
		"openai_codex_ua_normalize_enabled must be a boolean",
	)
	// ErrUnsupportedOpenAICodexUAPolicy rejects enabling Codex UA policy on non-OpenAI-OAuth or relay accounts.
	ErrUnsupportedOpenAICodexUAPolicy = infraerrors.BadRequest(
		"UNSUPPORTED_CODEX_UA_POLICY",
		"openai_codex_ua_mode is only supported for non-relay OpenAI OAuth accounts",
	)
	// ErrUnsupportedOpenAICodexUANormalize aliases ErrUnsupportedOpenAICodexUAPolicy for compatibility.
	ErrUnsupportedOpenAICodexUANormalize = ErrUnsupportedOpenAICodexUAPolicy

	// codexUAPrefixRegex matches the "<entrypoint>/<major>.<minor>.<patch>[-pre] "
	// prefix emitted by codex-rs and embedded Codex clients, rejecting non-Codex
	// browser UAs like "Mozilla/5.0 (...)".
	codexUAPrefixRegex = regexp.MustCompile(`^([^/]+)/(\d+\.\d+\.\d+(?:-\S+)?)\s+$`)
)

// IsValidCodexFixedUAVersion reports whether raw is a strict SemVer without
// build metadata (MAJOR.MINOR.PATCH[-PRERELEASE]), safe for User-Agent/Version
// headers and client_version queries.
func IsValidCodexFixedUAVersion(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	parsed, ok := pkgopenai.ParseCodexSemver(trimmed)
	return ok && parsed.String() == trimmed
}

// NormalizeCodexFixedUAVersion returns trimmed raw if valid, otherwise
// DefaultCodexFixedUAVersion so fixed UAs are always well-formed.
func NormalizeCodexFixedUAVersion(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if IsValidCodexFixedUAVersion(trimmed) {
		return trimmed
	}
	return DefaultCodexFixedUAVersion
}

// BuildFixedOpenAICodexUserAgent builds the canonical codex_cli_rs User-Agent
// for one of the built-in OS presets ("linux", "windows", "macos") using the
// provided global version (falling back to DefaultCodexFixedUAVersion).
func BuildFixedOpenAICodexUserAgent(preset, version string) (string, string, bool) {
	resolvedVersion := NormalizeCodexFixedUAVersion(version)
	switch strings.ToLower(strings.TrimSpace(preset)) {
	case OpenAICodexUAFixedPresetLinux:
		return codexFixedUAOriginator + "/" + resolvedVersion + " (" + codexNormalizedLinuxOS + "; x86_64) " + codexNormalizedTerminalLinux, resolvedVersion, true
	case OpenAICodexUAFixedPresetWindows:
		return codexFixedUAOriginator + "/" + resolvedVersion + " (" + codexNormalizedWindowsOS + "; x86_64) " + codexNormalizedTerminalUnknown, resolvedVersion, true
	case OpenAICodexUAFixedPresetMacOS:
		return codexFixedUAOriginator + "/" + resolvedVersion + " (" + codexNormalizedMacOS + "; arm64) " + codexNormalizedTerminalMacOS, resolvedVersion, true
	default:
		return "", "", false
	}
}

func parseOpenAICodexUAModeValue(raw any) (string, error) {
	if raw == nil {
		return OpenAICodexUAModeOff, nil
	}
	s, ok := raw.(string)
	if !ok {
		return "", ErrInvalidOpenAICodexUAMode
	}
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", OpenAICodexUAModeOff:
		return OpenAICodexUAModeOff, nil
	case OpenAICodexUAModeNormalize:
		return OpenAICodexUAModeNormalize, nil
	case OpenAICodexUAModeFixed:
		return OpenAICodexUAModeFixed, nil
	default:
		return "", ErrInvalidOpenAICodexUAMode
	}
}

func parseOpenAICodexUAFixedPresetValue(raw any) (string, error) {
	if raw == nil {
		return "", nil
	}
	s, ok := raw.(string)
	if !ok {
		return "", ErrInvalidOpenAICodexUAFixedPreset
	}
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "":
		return "", nil
	case OpenAICodexUAFixedPresetLinux:
		return OpenAICodexUAFixedPresetLinux, nil
	case OpenAICodexUAFixedPresetWindows:
		return OpenAICodexUAFixedPresetWindows, nil
	case OpenAICodexUAFixedPresetMacOS:
		return OpenAICodexUAFixedPresetMacOS, nil
	default:
		return "", ErrInvalidOpenAICodexUAFixedPreset
	}
}

func parseLegacyOpenAICodexUANormalizeValue(raw any) (bool, error) {
	if raw == nil {
		return false, nil
	}
	b, ok := raw.(bool)
	if !ok {
		return false, ErrInvalidOpenAICodexUANormalize
	}
	return b, nil
}

func hasOpenAICodexUAPolicyPatchKeys(extra map[string]any) bool {
	if len(extra) == 0 {
		return false
	}
	_, hasMode := extra[OpenAICodexUAModeKey]
	_, hasPreset := extra[OpenAICodexUAFixedPresetKey]
	_, hasLegacy := extra[OpenAICodexUANormalizeEnabledKey]
	return hasMode || hasPreset || hasLegacy
}

// resolveOpenAICodexUAPolicyFromExtra resolves mode and preset from extra.
// Explicit openai_codex_ua_mode takes precedence over legacy
// openai_codex_ua_normalize_enabled.
func resolveOpenAICodexUAPolicyFromExtra(extra map[string]any) (string, string, error) {
	if len(extra) == 0 {
		return OpenAICodexUAModeOff, "", nil
	}
	rawMode, hasMode := extra[OpenAICodexUAModeKey]
	rawPreset, hasPreset := extra[OpenAICodexUAFixedPresetKey]
	rawLegacy, hasLegacy := extra[OpenAICodexUANormalizeEnabledKey]

	var preset string
	if hasPreset {
		var err error
		preset, err = parseOpenAICodexUAFixedPresetValue(rawPreset)
		if err != nil {
			return "", "", err
		}
	}
	var legacyEnabled bool
	if hasLegacy {
		var err error
		legacyEnabled, err = parseLegacyOpenAICodexUANormalizeValue(rawLegacy)
		if err != nil {
			return "", "", err
		}
	}

	mode := OpenAICodexUAModeOff
	if hasMode {
		var err error
		mode, err = parseOpenAICodexUAModeValue(rawMode)
		if err != nil {
			return "", "", err
		}
	} else if legacyEnabled {
		mode = OpenAICodexUAModeNormalize
	}
	return mode, preset, nil
}

// ValidateOpenAICodexUAPolicyExtraPatch validates incoming Codex UA policy keys
// on an account update patch (before merging with existing extra).
func ValidateOpenAICodexUAPolicyExtraPatch(extra map[string]any) error {
	if len(extra) == 0 {
		return nil
	}
	_, _, err := resolveOpenAICodexUAPolicyFromExtra(extra)
	return err
}

// ValidateOpenAICodexUAPolicyBulkPatch validates incoming Codex UA policy keys
// on a bulk update patch, requiring a valid preset when mode is fixed.
func ValidateOpenAICodexUAPolicyBulkPatch(extra map[string]any) error {
	if !hasOpenAICodexUAPolicyPatchKeys(extra) {
		return nil
	}
	mode, preset, err := resolveOpenAICodexUAPolicyFromExtra(extra)
	if err != nil {
		return err
	}
	if mode == OpenAICodexUAModeFixed && preset == "" {
		return ErrInvalidOpenAICodexUAFixedPreset
	}
	// Reject setting preset alone without mode/legacy key in bulk updates
	// (including empty/nil preset), otherwise mode would resolve to "off"
	// and destructively wipe existing normalize/fixed policies.
	_, hasMode := extra[OpenAICodexUAModeKey]
	_, hasLegacy := extra[OpenAICodexUANormalizeEnabledKey]
	if !hasMode && !hasLegacy {
		if _, hasPreset := extra[OpenAICodexUAFixedPresetKey]; hasPreset {
			return ErrInvalidOpenAICodexUAMode
		}
	}
	return nil
}

// ValidateOpenAICodexUAPolicyExtra validates a complete account.extra map.
func ValidateOpenAICodexUAPolicyExtra(extra map[string]any) error {
	mode, preset, err := resolveOpenAICodexUAPolicyFromExtra(extra)
	if err != nil {
		return err
	}
	if mode == OpenAICodexUAModeFixed && preset == "" {
		return ErrInvalidOpenAICodexUAFixedPreset
	}
	return nil
}

// ValidateOpenAICodexUANormalizeExtra validates Codex UA policy fields in extra
// (kept as a compatibility alias for callers/tests).
func ValidateOpenAICodexUANormalizeExtra(extra map[string]any) error {
	return ValidateOpenAICodexUAPolicyExtraPatch(extra)
}

// NormalizeOpenAICodexUAPolicyExtra validates and normalizes Codex UA policy
// keys in place. Off/default values and the legacy boolean key are cleaned so
// account.extra stays free of default or stale noise.
func NormalizeOpenAICodexUAPolicyExtra(extra map[string]any) error {
	if len(extra) == 0 {
		return nil
	}
	mode, preset, err := resolveOpenAICodexUAPolicyFromExtra(extra)
	if err != nil {
		return err
	}
	delete(extra, OpenAICodexUANormalizeEnabledKey)
	switch mode {
	case OpenAICodexUAModeOff:
		delete(extra, OpenAICodexUAModeKey)
		delete(extra, OpenAICodexUAFixedPresetKey)
	case OpenAICodexUAModeNormalize:
		extra[OpenAICodexUAModeKey] = OpenAICodexUAModeNormalize
		delete(extra, OpenAICodexUAFixedPresetKey)
	case OpenAICodexUAModeFixed:
		if preset == "" {
			return ErrInvalidOpenAICodexUAFixedPreset
		}
		extra[OpenAICodexUAModeKey] = OpenAICodexUAModeFixed
		extra[OpenAICodexUAFixedPresetKey] = preset
	}
	return nil
}

// NormalizeOpenAICodexUANormalizeExtra aliases NormalizeOpenAICodexUAPolicyExtra.
func NormalizeOpenAICodexUANormalizeExtra(extra map[string]any) error {
	return NormalizeOpenAICodexUAPolicyExtra(extra)
}

// openAICodexUAPolicyDeleteKeysForPatch reports which JSONB keys in
// accounts.extra must be deleted during BulkUpdateAccounts when applying extra.
func openAICodexUAPolicyDeleteKeysForPatch(extra map[string]any) []string {
	if !hasOpenAICodexUAPolicyPatchKeys(extra) {
		return nil
	}
	mode, _, err := resolveOpenAICodexUAPolicyFromExtra(extra)
	if err != nil {
		return nil
	}
	switch mode {
	case OpenAICodexUAModeOff:
		return []string{OpenAICodexUAModeKey, OpenAICodexUAFixedPresetKey, OpenAICodexUANormalizeEnabledKey}
	case OpenAICodexUAModeNormalize:
		return []string{OpenAICodexUAFixedPresetKey, OpenAICodexUANormalizeEnabledKey}
	case OpenAICodexUAModeFixed:
		return []string{OpenAICodexUANormalizeEnabledKey}
	default:
		return nil
	}
}

func validateOpenAICodexUAPolicyForAccount(account *Account) error {
	if account == nil || len(account.Extra) == 0 {
		return nil
	}
	mode, preset, err := resolveOpenAICodexUAPolicyFromExtra(account.Extra)
	if err != nil {
		return err
	}
	if mode == OpenAICodexUAModeOff {
		return nil
	}
	if mode == OpenAICodexUAModeFixed && preset == "" {
		return ErrInvalidOpenAICodexUAFixedPreset
	}
	if !account.IsOpenAIOAuth() || account.IsOpenAICodexNativeRelay() {
		return ErrUnsupportedOpenAICodexUAPolicy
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

	normalized := prefix + "(" + normOS + "; " + rawArch + ")" + normAfter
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

// ResolveOpenAICodexEffectiveUserAgent returns the effective outbound Codex
// User-Agent for account according to its UA policy (off/normalize/fixed).
func ResolveOpenAICodexEffectiveUserAgent(account *Account, raw, fixedVersion string) string {
	if account == nil || !account.IsOpenAIOAuth() || account.IsOpenAICodexNativeRelay() {
		return raw
	}
	switch account.GetOpenAICodexUAMode() {
	case OpenAICodexUAModeNormalize:
		normalized, _ := NormalizeOpenAICodexUserAgent(raw)
		return normalized
	case OpenAICodexUAModeFixed:
		if fixedUA, _, ok := BuildFixedOpenAICodexUserAgent(account.GetOpenAICodexUAFixedPreset(), fixedVersion); ok {
			return fixedUA
		}
		return raw
	default:
		return raw
	}
}

// NormalizeOpenAICodexUserAgentForAccount applies the account's Codex UA policy
// using DefaultCodexFixedUAVersion when a global setting version is not needed.
func NormalizeOpenAICodexUserAgentForAccount(account *Account, raw string) string {
	return ResolveOpenAICodexEffectiveUserAgent(account, raw, DefaultCodexFixedUAVersion)
}

func setDeduplicatedHeader(headers http.Header, name, value string) {
	for _, k := range sortedMatchingHeaderKeys(headers, name) {
		delete(headers, k)
	}
	headers.Set(name, value)
}

// applyOpenAICodexUAPolicy applies account's Codex UA policy to outbound headers
// in place without mutating any caller-owned inbound headers:
//   - normalize: rewrites User-Agent within the same OS family.
//   - fixed: rewrites User-Agent to the preset fixed UA, aligns originator to
//     codex_cli_rs, and aligns any present version header to the global version.
func applyOpenAICodexUAPolicy(account *Account, headers http.Header, fixedVersion string) bool {
	if account == nil || !account.IsOpenAIOAuth() || account.IsOpenAICodexNativeRelay() || len(headers) == 0 {
		return false
	}
	switch account.GetOpenAICodexUAMode() {
	case OpenAICodexUAModeNormalize:
		raw := headerValueFold(headers, "user-agent")
		if raw == "" {
			return false
		}
		normalized, changed := NormalizeOpenAICodexUserAgent(raw)
		if !changed {
			return false
		}
		setDeduplicatedHeader(headers, "User-Agent", normalized)
		return true
	case OpenAICodexUAModeFixed:
		fixedUA, resolvedVer, ok := BuildFixedOpenAICodexUserAgent(account.GetOpenAICodexUAFixedPreset(), fixedVersion)
		if !ok {
			return false
		}
		setDeduplicatedHeader(headers, "User-Agent", fixedUA)
		setDeduplicatedHeader(headers, "originator", codexFixedUAOriginator)
		if len(sortedMatchingHeaderKeys(headers, "version")) > 0 {
			setDeduplicatedHeader(headers, "version", resolvedVer)
		}
		return true
	default:
		return false
	}
}

// applyOpenAICodexModelsURLVersion aligns all client_version query parameters
// on outbound /codex/models URLs when the account uses fixed single-UA mode,
// while preserving the verbatim order, encoding, and duplicates of unrelated
// query parameters.
func applyOpenAICodexModelsURLVersion(account *Account, requestURL *url.URL, fixedVersion string) bool {
	if account == nil || account.GetOpenAICodexUAMode() != OpenAICodexUAModeFixed || requestURL == nil || requestURL.RawQuery == "" {
		return false
	}
	resolvedVer := NormalizeCodexFixedUAVersion(fixedVersion)
	encodedVer := url.QueryEscape(resolvedVer)
	segments := strings.Split(requestURL.RawQuery, "&")
	changed := false
	for i, seg := range segments {
		if seg == "" {
			continue
		}
		rawKey, rawVal, hasEq := strings.Cut(seg, "=")
		key, err := url.QueryUnescape(rawKey)
		if err != nil || key != "client_version" {
			continue
		}
		if hasEq && rawVal == encodedVer {
			continue
		}
		segments[i] = rawKey + "=" + encodedVer
		changed = true
	}
	if !changed {
		return false
	}
	requestURL.RawQuery = strings.Join(segments, "&")
	return true
}

// SetCodexFixedUAVersionProvider attaches the optional global setting provider
// supplying the Codex version for fixed single-UA presets.
func (s *OpenAIGatewayService) SetCodexFixedUAVersionProvider(provider OpenAICodexFixedUAVersionProvider) {
	if s == nil {
		return
	}
	s.codexFixedUAVersionProvider = provider
}

func (s *OpenAIGatewayService) codexFixedUAVersion(ctx context.Context) string {
	if s == nil || s.codexFixedUAVersionProvider == nil {
		return DefaultCodexFixedUAVersion
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return NormalizeCodexFixedUAVersion(s.codexFixedUAVersionProvider.GetCodexFixedUAVersion(ctx))
}

func (s *OpenAIGatewayService) applyOpenAICodexUAPolicy(ctx context.Context, account *Account, headers http.Header) bool {
	if account == nil || account.GetOpenAICodexUAMode() == OpenAICodexUAModeOff {
		return false
	}
	var fixedVersion string
	if account.GetOpenAICodexUAMode() == OpenAICodexUAModeFixed {
		fixedVersion = s.codexFixedUAVersion(ctx)
	}
	return applyOpenAICodexUAPolicy(account, headers, fixedVersion)
}
