package service

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/gin-gonic/gin"
	"github.com/klauspost/compress/zstd"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
	"go.uber.org/zap"
)

const (
	// OpenAICodexInstallationIDModeKey stores the per-account rewrite mode in account.extra.
	OpenAICodexInstallationIDModeKey = "openai_codex_installation_id_mode"

	OpenAICodexInstallationIDModePassthrough = "passthrough"
	OpenAICodexInstallationIDModePlatform    = "platform"
	OpenAICodexInstallationIDModeDevice      = "device"

	// OpenAIDecodedRequestBodyKey holds the decoded plaintext JSON request body
	// on gin.Context when the handler decoded an encoded wire body (e.g. zstd).
	OpenAIDecodedRequestBodyKey = "openai_decoded_request_body"

	openAICodexInstallationIDHeader         = "x-codex-installation-id"
	openAICodexTurnMetadataHeader           = "x-codex-turn-metadata"
	openAICodexInstallationIDPlatformCtx    = "openai-codex-installation-id:v1-platform"
	openAICodexInstallationIDDeviceCtx      = "openai-codex-installation-id:v1-device"
	openAICodexInstallationIDFallbackCtx    = "openai-codex-installation-id:v1-secret-fallback"
	openAICodexInstallationIDWarnInterval   = time.Hour
	openAICodexInstallationIDMaxDecodeBytes = 256 * 1024 * 1024
)

var (
	// ErrInvalidOpenAICodexInstallationIDMode rejects non-string or unknown values.
	ErrInvalidOpenAICodexInstallationIDMode = infraerrors.BadRequest(
		"INVALID_CODEX_INSTALLATION_ID_MODE",
		"openai_codex_installation_id_mode must be one of passthrough, platform, device",
	)
	// ErrUnsupportedOpenAICodexInstallationIDMode rejects enabling rewrite on non-OpenAI-OAuth or native relay accounts.
	ErrUnsupportedOpenAICodexInstallationIDMode = infraerrors.BadRequest(
		"UNSUPPORTED_CODEX_INSTALLATION_ID_MODE",
		"openai_codex_installation_id_mode is only supported for OpenAI OAuth accounts",
	)
	// ErrDuplicateCodexInstallationMetadata rejects ambiguous duplicate JSON keys
	// in Codex installation-id metadata when isolation rewriting is enabled.
	ErrDuplicateCodexInstallationMetadata = infraerrors.BadRequest(
		"DUPLICATE_CODEX_INSTALLATION_METADATA",
		"duplicate Codex installation metadata key is not allowed when installation-id rewriting is enabled",
	)

	codexWinBuildRegex   = regexp.MustCompile(`(?i)\bwindows\s+10\.0\.(\d+)\b`)
	codexWinNT10Regex    = regexp.MustCompile(`(?i)\bwindows\s+nt\s+10\.0\b`)
	codexWinMajorRegex   = regexp.MustCompile(`(?i)\bwindows\s+(\d+)(?:\.\d+)*\b`)
	codexMacOSMajorRegex = regexp.MustCompile(`(?i)\b(?:mac\s+os\s+x|mac\s+os|macos|os\s+x)\s+(\d+)(?:\.\d+)*\b`)

	codexLinuxDistroPatterns = []struct {
		name string
		re   *regexp.Regexp
	}{
		{"endeavouros", regexp.MustCompile(`(?i)\bendeavouros\b`)},
		{"opensuse", regexp.MustCompile(`(?i)\bopensuse\b`)},
		{"amazon", regexp.MustCompile(`(?i)\bamazon\b`)},
		{"oracle", regexp.MustCompile(`(?i)\boracle\b`)},
		{"ubuntu", regexp.MustCompile(`(?i)\bubuntu\b`)},
		{"debian", regexp.MustCompile(`(?i)\bdebian\b`)},
		{"fedora", regexp.MustCompile(`(?i)\bfedora\b`)},
		{"alpine", regexp.MustCompile(`(?i)\balpine\b`)},
		{"centos", regexp.MustCompile(`(?i)\bcentos\b`)},
		{"rocky", regexp.MustCompile(`(?i)\brocky\b`)},
		{"alma", regexp.MustCompile(`(?i)\balma(?:linux)?\b`)},
		{"kali", regexp.MustCompile(`(?i)\bkali\b`)},
		{"manjaro", regexp.MustCompile(`(?i)\bmanjaro\b`)},
		{"nixos", regexp.MustCompile(`(?i)\bnixos\b`)},
		{"gentoo", regexp.MustCompile(`(?i)\bgentoo\b`)},
		{"rhel", regexp.MustCompile(`(?i)(?:\brhel\b|\bred\s+hat\b)`)},
		{"mint", regexp.MustCompile(`(?i)\bmint\b`)},
		{"pop", regexp.MustCompile(`(?i)(?:pop!_os|pop_os|\bpop\s+os\b|\bpop\b)`)},
		{"suse", regexp.MustCompile(`(?i)\bsuse\b`)},
		{"void", regexp.MustCompile(`(?i)\bvoid\b`)},
		{"arch", regexp.MustCompile(`(?i)\barch\b`)},
		{"other", regexp.MustCompile(`(?i)\blinux\b`)},
	}
)

type codexInstallationIDFallbackWarner struct {
	mu       sync.Mutex
	count    int64
	lastWarn time.Time
	now      func() time.Time
	warn     func(count int64, accountID int64)
}

var codexInstallationIDFallback = &codexInstallationIDFallbackWarner{
	now: time.Now,
	warn: func(count int64, accountID int64) {
		logger.L().Warn("openai codex installation id rewrite fell back to device mode (user-agent platform unknown)",
			zap.Int64("count_since_last_warn", count),
			zap.Int64("last_account_id", accountID),
		)
	},
}

func (w *codexInstallationIDFallbackWarner) note(accountID int64) {
	w.mu.Lock()
	w.count++
	now := w.now()
	if !w.lastWarn.IsZero() && now.Sub(w.lastWarn) < openAICodexInstallationIDWarnInterval {
		w.mu.Unlock()
		return
	}
	count := w.count
	w.count = 0
	w.lastWarn = now
	w.mu.Unlock()
	w.warn(count, accountID)
}

// ValidateOpenAICodexInstallationIDExtra validates the optional
// openai_codex_installation_id_mode key in account.extra.
func ValidateOpenAICodexInstallationIDExtra(extra map[string]any) error {
	if len(extra) == 0 {
		return nil
	}
	raw, ok := extra[OpenAICodexInstallationIDModeKey]
	if !ok || raw == nil {
		return nil
	}
	s, ok := raw.(string)
	if !ok {
		return ErrInvalidOpenAICodexInstallationIDMode
	}
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", OpenAICodexInstallationIDModePassthrough, OpenAICodexInstallationIDModePlatform, OpenAICodexInstallationIDModeDevice:
		return nil
	default:
		return ErrInvalidOpenAICodexInstallationIDMode
	}
}

// NormalizeOpenAICodexInstallationIDExtra validates and normalizes
// openai_codex_installation_id_mode in place. Empty/nil/passthrough values are
// deleted so account.extra stays free of default noise.
func NormalizeOpenAICodexInstallationIDExtra(extra map[string]any) error {
	if err := ValidateOpenAICodexInstallationIDExtra(extra); err != nil {
		return err
	}
	if len(extra) == 0 {
		return nil
	}
	raw, ok := extra[OpenAICodexInstallationIDModeKey]
	if !ok {
		return nil
	}
	if raw == nil {
		delete(extra, OpenAICodexInstallationIDModeKey)
		return nil
	}
	rawStr, ok := raw.(string)
	if !ok {
		return ErrInvalidOpenAICodexInstallationIDMode
	}
	mode := strings.ToLower(strings.TrimSpace(rawStr))
	if mode == "" || mode == OpenAICodexInstallationIDModePassthrough {
		delete(extra, OpenAICodexInstallationIDModeKey)
		return nil
	}
	extra[OpenAICodexInstallationIDModeKey] = mode
	return nil
}

// isClearOpenAICodexInstallationIDModePatch reports whether extra explicitly
// sets openai_codex_installation_id_mode to a clearing/default value.
func isClearOpenAICodexInstallationIDModePatch(extra map[string]any) bool {
	if len(extra) == 0 {
		return false
	}
	raw, ok := extra[OpenAICodexInstallationIDModeKey]
	if !ok {
		return false
	}
	if raw == nil {
		return true
	}
	s, ok := raw.(string)
	if !ok {
		return false
	}
	mode := strings.ToLower(strings.TrimSpace(s))
	return mode == "" || mode == OpenAICodexInstallationIDModePassthrough
}

func validateOpenAICodexInstallationIDForAccount(account *Account) error {
	if account == nil || len(account.Extra) == 0 {
		return nil
	}
	if err := ValidateOpenAICodexInstallationIDExtra(account.Extra); err != nil {
		return err
	}
	raw, ok := account.Extra[OpenAICodexInstallationIDModeKey]
	if !ok || raw == nil {
		return nil
	}
	rawStr, ok := raw.(string)
	if !ok {
		return ErrInvalidOpenAICodexInstallationIDMode
	}
	mode := strings.ToLower(strings.TrimSpace(rawStr))
	if mode == "" || mode == OpenAICodexInstallationIDModePassthrough {
		return nil
	}
	if !account.IsOpenAIOAuth() || account.IsOpenAICodexNativeRelay() {
		return ErrUnsupportedOpenAICodexInstallationIDMode
	}
	return nil
}

// ParseOpenAICodexPlatformBucket parses the OS/distro and CPU architecture from
// the first parenthesized segment of a Codex / browser User-Agent string.
// CLI and Desktop clients on the same OS/distro/arch intentionally share a bucket.
func ParseOpenAICodexPlatformBucket(userAgent string) (string, bool) {
	openIdx := strings.IndexByte(userAgent, '(')
	if openIdx < 0 {
		return "", false
	}
	closeRel := strings.IndexByte(userAgent[openIdx+1:], ')')
	if closeRel <= 0 {
		return "", false
	}
	segment := userAgent[openIdx+1 : openIdx+1+closeRel]
	parts := strings.Split(segment, ";")
	if len(parts) < 2 {
		return "", false
	}
	osPart := strings.TrimSpace(parts[0])
	if osPart == "" {
		return "", false
	}
	arch := ""
	for i := len(parts) - 1; i >= 1; i-- {
		if normalized, ok := normalizeOpenAICodexArch(parts[i]); ok {
			arch = normalized
			break
		}
	}
	if arch == "" {
		return "", false
	}
	osKey, ok := parseOpenAICodexPlatformOS(osPart)
	if !ok {
		return "", false
	}
	return osKey + "|" + arch, true
}

func normalizeOpenAICodexArch(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "x86_64", "amd64", "x64", "win64":
		return "x64", true
	case "arm64", "aarch64":
		return "arm64", true
	default:
		return "", false
	}
}

func parseOpenAICodexPlatformOS(osPart string) (string, bool) {
	if m := codexWinBuildRegex.FindStringSubmatch(osPart); len(m) == 2 {
		build, err := strconv.Atoi(m[1])
		if err != nil {
			return "", false
		}
		if build >= 22000 {
			return "windows|11", true
		}
		return "windows|10", true
	}
	if codexWinNT10Regex.MatchString(osPart) {
		return "windows|10", true
	}
	if m := codexWinMajorRegex.FindStringSubmatch(osPart); len(m) == 2 {
		major, err := strconv.Atoi(m[1])
		if err != nil || major <= 0 {
			return "", false
		}
		return fmt.Sprintf("windows|%d", major), true
	}
	if m := codexMacOSMajorRegex.FindStringSubmatch(osPart); len(m) == 2 {
		major, err := strconv.Atoi(m[1])
		if err != nil || major <= 0 {
			return "", false
		}
		return fmt.Sprintf("macos|%d", major), true
	}
	for _, p := range codexLinuxDistroPatterns {
		if p.re.MatchString(osPart) {
			return "linux|" + p.name, true
		}
	}
	return "", false
}

func deriveOpenAICodexInstallationUUID(secret, domainCtx string, accountID int64, key string) string {
	if strings.TrimSpace(secret) == "" {
		secret = openAICodexInstallationIDFallbackCtx
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(domainCtx))
	_, _ = mac.Write([]byte{'\n'})
	_, _ = mac.Write([]byte(strconv.FormatInt(accountID, 10)))
	_, _ = mac.Write([]byte{':'})
	_, _ = mac.Write([]byte(key))
	sum := mac.Sum(nil)
	var b [16]byte
	copy(b[:], sum[:16])
	b[6] = (b[6] & 0x0f) | 0x40 // RFC 4122 version 4
	b[8] = (b[8] & 0x3f) | 0x80 // RFC 4122 variant 10xx
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func (s *OpenAIGatewayService) openAICodexInstallationIDSecret() string {
	if s != nil && s.cfg != nil {
		if secret := strings.TrimSpace(s.cfg.JWT.Secret); secret != "" {
			return secret
		}
	}
	return openAICodexInstallationIDFallbackCtx
}

func sortedMatchingHeaderKeys(headers http.Header, target string) []string {
	var keys []string
	for k := range headers {
		if strings.EqualFold(k, target) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	return keys
}

func headerValueFold(headers http.Header, target string) string {
	for _, k := range sortedMatchingHeaderKeys(headers, target) {
		for _, v := range headers[k] {
			if trimmed := strings.TrimSpace(v); trimmed != "" {
				return trimmed
			}
		}
	}
	return ""
}

func extractTurnMetadataInstallationID(raw string) string {
	if !gjson.Valid(raw) {
		return ""
	}
	res := gjson.Get(raw, "installation_id")
	if !res.Exists() || res.Type != gjson.String {
		return ""
	}
	return strings.TrimSpace(res.String())
}

func extractRawCodexInstallationIDFromHeaders(headers http.Header) string {
	if len(headers) == 0 {
		return ""
	}
	if id := headerValueFold(headers, openAICodexInstallationIDHeader); id != "" {
		return id
	}
	for _, k := range sortedMatchingHeaderKeys(headers, openAICodexTurnMetadataHeader) {
		for _, v := range headers[k] {
			if id := extractTurnMetadataInstallationID(v); id != "" {
				return id
			}
		}
	}
	return ""
}

func extractRawCodexInstallationIDFromBody(body []byte) string {
	if len(body) == 0 {
		return ""
	}
	if res := gjson.GetBytes(body, "client_metadata.x-codex-installation-id"); res.Exists() && res.Type == gjson.String {
		if id := strings.TrimSpace(res.String()); id != "" {
			return id
		}
	}
	if res := gjson.GetBytes(body, "client_metadata.x-codex-turn-metadata"); res.Exists() && res.Type == gjson.String {
		if id := extractTurnMetadataInstallationID(res.String()); id != "" {
			return id
		}
	}
	return ""
}

func extractRawCodexInstallationID(headers http.Header, body []byte) string {
	if id := extractRawCodexInstallationIDFromHeaders(headers); id != "" {
		return id
	}
	return extractRawCodexInstallationIDFromBody(body)
}

func resolveTargetCodexInstallationID(secret string, account *Account, userAgent string, rawID string) (string, bool) {
	if account == nil || !account.IsOpenAIOAuth() || account.IsOpenAICodexNativeRelay() {
		return "", false
	}
	mode := account.GetOpenAICodexInstallationIDMode()
	if mode == OpenAICodexInstallationIDModePassthrough {
		return "", false
	}
	if mode == OpenAICodexInstallationIDModePlatform {
		effectiveUA := NormalizeOpenAICodexUserAgentForAccount(account, userAgent)
		if bucket, ok := ParseOpenAICodexPlatformBucket(effectiveUA); ok {
			return deriveOpenAICodexInstallationUUID(secret, openAICodexInstallationIDPlatformCtx, account.ID, bucket), true
		}
		codexInstallationIDFallback.note(account.ID)
	}
	trimmedRaw := strings.TrimSpace(rawID)
	if trimmedRaw == "" {
		return "", false
	}
	return deriveOpenAICodexInstallationUUID(secret, openAICodexInstallationIDDeviceCtx, account.ID, trimmedRaw), true
}

func preferredHeaderKey(keys []string, fallback string) string {
	for _, k := range keys {
		if k == fallback {
			return k
		}
	}
	if len(keys) > 0 {
		return keys[0]
	}
	return fallback
}

// rewriteOpenAICodexInstallationIDHeaders rewrites x-codex-installation-id and
// x-codex-turn-metadata.installation_id across all casing variants in headers,
// merging duplicates so no original value can leak alongside the rewritten one.
func rewriteOpenAICodexInstallationIDHeaders(headers http.Header, targetID string) bool {
	if len(headers) == 0 || targetID == "" {
		return false
	}
	changed := false

	idKeys := sortedMatchingHeaderKeys(headers, openAICodexInstallationIDHeader)
	if len(idKeys) > 0 {
		hasNonEmpty := false
		for _, k := range idKeys {
			for _, v := range headers[k] {
				if strings.TrimSpace(v) != "" {
					hasNonEmpty = true
					break
				}
			}
			if hasNonEmpty {
				break
			}
		}
		if hasNonEmpty {
			keepKey := preferredHeaderKey(idKeys, openAICodexInstallationIDHeader)
			for _, k := range idKeys {
				delete(headers, k)
			}
			headers[keepKey] = []string{targetID}
			changed = true
		}
	}

	metaKeys := sortedMatchingHeaderKeys(headers, openAICodexTurnMetadataHeader)
	if len(metaKeys) > 0 {
		metaChanged := false
		var updatedValues []string
		for _, k := range metaKeys {
			for _, v := range headers[k] {
				if extractTurnMetadataInstallationID(v) != "" {
					if updated, err := sjson.Set(v, "installation_id", targetID); err == nil {
						updatedValues = append(updatedValues, updated)
						metaChanged = true
						continue
					}
				}
				updatedValues = append(updatedValues, v)
			}
		}
		if metaChanged {
			keepKey := preferredHeaderKey(metaKeys, openAICodexTurnMetadataHeader)
			for _, k := range metaKeys {
				delete(headers, k)
			}
			headers[keepKey] = updatedValues
			changed = true
		}
	}

	return changed
}

// rewriteOpenAICodexInstallationIDBody replaces client_metadata.x-codex-installation-id
// and client_metadata.x-codex-turn-metadata.installation_id only when already present
// as non-empty strings. Returns (body, false) without copying when absent.
func rewriteOpenAICodexInstallationIDBody(body []byte, targetID string) ([]byte, bool) {
	if len(body) == 0 || targetID == "" {
		return body, false
	}
	idRes := gjson.GetBytes(body, "client_metadata.x-codex-installation-id")
	hasID := idRes.Exists() && idRes.Type == gjson.String && strings.TrimSpace(idRes.String()) != ""

	var metaStr string
	hasMetaID := false
	metaRes := gjson.GetBytes(body, "client_metadata.x-codex-turn-metadata")
	if metaRes.Exists() && metaRes.Type == gjson.String {
		metaStr = metaRes.String()
		hasMetaID = extractTurnMetadataInstallationID(metaStr) != ""
	}

	if !hasID && !hasMetaID {
		return body, false
	}

	out := body
	changed := false
	if hasID {
		if updated, err := sjson.SetBytes(out, "client_metadata.x-codex-installation-id", targetID); err == nil {
			out = updated
			changed = true
		}
	}
	if hasMetaID {
		if updatedMeta, err := sjson.Set(metaStr, "installation_id", targetID); err == nil {
			if updated, err := sjson.SetBytes(out, "client_metadata.x-codex-turn-metadata", updatedMeta); err == nil {
				out = updated
				changed = true
			}
		}
	}
	return out, changed
}

func decodeCodexRequestZstdBounded(body []byte, maxDecodedBytes int64) ([]byte, error) {
	decoder, err := zstd.NewReader(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("initialize zstd request decoder: %w", err)
	}
	defer decoder.Close()
	if maxDecodedBytes <= 0 {
		maxDecodedBytes = openAICodexInstallationIDMaxDecodeBytes
	}
	decoded, err := io.ReadAll(io.LimitReader(decoder, maxDecodedBytes+1))
	if err != nil {
		return nil, fmt.Errorf("decode zstd request body: %w", err)
	}
	if int64(len(decoded)) > maxDecodedBytes {
		return nil, fmt.Errorf("decoded request body exceeds %d bytes", maxDecodedBytes)
	}
	return decoded, nil
}

func countJSONObjectKeyString(raw string, targetKey string) (int, bool) {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' || !gjson.Valid(trimmed) {
		return 0, false
	}
	count := 0
	gjson.Parse(trimmed).ForEach(func(key, _ gjson.Result) bool {
		if key.String() == targetKey {
			count++
		}
		return true
	})
	return count, true
}

// validateNoDuplicateCodexInstallationMetadata fails closed when a request
// carries duplicate JSON keys that could cause gjson/sjson rewriting to leave
// a second raw installation ID intact for the upstream. Only invoked when
// isolation rewriting (platform/device) is enabled.
func validateNoDuplicateCodexInstallationMetadata(headers http.Header, body []byte) error {
	for _, k := range sortedMatchingHeaderKeys(headers, openAICodexTurnMetadataHeader) {
		for _, v := range headers[k] {
			if n, ok := countJSONObjectKeyString(v, "installation_id"); ok && n > 1 {
				return ErrDuplicateCodexInstallationMetadata
			}
		}
	}
	if len(body) == 0 {
		return nil
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || trimmed[0] != '{' || !gjson.ValidBytes(trimmed) {
		return nil
	}
	clientMetaCount := 0
	var dupErr error
	gjson.ParseBytes(trimmed).ForEach(func(key, val gjson.Result) bool {
		if key.String() != "client_metadata" {
			return true
		}
		clientMetaCount++
		if clientMetaCount > 1 {
			dupErr = ErrDuplicateCodexInstallationMetadata
			return false
		}
		if val.IsObject() {
			installIDCount := 0
			turnMetaCount := 0
			val.ForEach(func(mk, mv gjson.Result) bool {
				switch mk.String() {
				case openAICodexInstallationIDHeader:
					installIDCount++
					if installIDCount > 1 {
						dupErr = ErrDuplicateCodexInstallationMetadata
						return false
					}
				case openAICodexTurnMetadataHeader:
					turnMetaCount++
					if turnMetaCount > 1 {
						dupErr = ErrDuplicateCodexInstallationMetadata
						return false
					}
					if mv.Type == gjson.String {
						if n, ok := countJSONObjectKeyString(mv.String(), "installation_id"); ok && n > 1 {
							dupErr = ErrDuplicateCodexInstallationMetadata
							return false
						}
					}
				}
				return true
			})
			if dupErr != nil {
				return false
			}
		}
		return true
	})
	return dupErr
}

func (s *OpenAIGatewayService) prepareOpenAICodexInstallationIDHeadersOnly(
	account *Account,
	headers http.Header,
) (string, error) {
	if len(headers) == 0 || account == nil || !account.IsOpenAIOAuth() || account.IsOpenAICodexNativeRelay() {
		return "", nil
	}
	if account.GetOpenAICodexInstallationIDMode() == OpenAICodexInstallationIDModePassthrough {
		return "", nil
	}
	if err := validateNoDuplicateCodexInstallationMetadata(headers, nil); err != nil {
		return "", err
	}
	rawID := extractRawCodexInstallationIDFromHeaders(headers)
	if rawID == "" {
		return "", nil
	}
	targetID, ok := resolveTargetCodexInstallationID(
		s.openAICodexInstallationIDSecret(),
		account,
		headerValueFold(headers, "user-agent"),
		rawID,
	)
	if !ok {
		return "", nil
	}
	return targetID, nil
}

func (s *OpenAIGatewayService) prepareOpenAICodexInstallationIDHTTPWithHeaders(
	account *Account,
	headers http.Header,
	body []byte,
	cachedDecoded []byte,
) ([]byte, string, error) {
	if headers == nil || account == nil || !account.IsOpenAIOAuth() || account.IsOpenAICodexNativeRelay() {
		return body, "", nil
	}
	if account.GetOpenAICodexInstallationIDMode() == OpenAICodexInstallationIDModePassthrough {
		return body, "", nil
	}

	isZstd := strings.EqualFold(strings.TrimSpace(headerValueFold(headers, "content-encoding")), "zstd")
	plainBody := body
	if isZstd {
		if len(cachedDecoded) > 0 {
			plainBody = cachedDecoded
		} else {
			decoded, err := decodeCodexRequestZstdBounded(body, openAICodexInstallationIDMaxDecodeBytes)
			if err != nil {
				return nil, "", err
			}
			plainBody = decoded
		}
	}

	if err := validateNoDuplicateCodexInstallationMetadata(headers, plainBody); err != nil {
		return nil, "", err
	}

	rawID := extractRawCodexInstallationID(headers, plainBody)
	if rawID == "" {
		return body, "", nil
	}
	targetID, ok := resolveTargetCodexInstallationID(s.openAICodexInstallationIDSecret(), account, headerValueFold(headers, "user-agent"), rawID)
	if !ok || targetID == "" {
		return body, "", nil
	}

	rewrittenPlain, changed := rewriteOpenAICodexInstallationIDBody(plainBody, targetID)
	if !changed {
		return body, targetID, nil
	}
	if isZstd {
		encoded, err := openai.EncodeCodexRequestZstd(rewrittenPlain)
		if err != nil {
			return nil, "", fmt.Errorf("re-encode zstd request body: %w", err)
		}
		return encoded, targetID, nil
	}
	return rewrittenPlain, targetID, nil
}

func cachedOpenAIDecodedRequestBody(c *gin.Context) []byte {
	if c == nil {
		return nil
	}
	if cached, ok := c.Get(OpenAIDecodedRequestBodyKey); ok {
		if b, ok := cached.([]byte); ok && len(b) > 0 {
			return b
		}
	}
	return nil
}

func (s *OpenAIGatewayService) prepareOpenAICodexInstallationIDImageRequest(
	account *Account,
	headers http.Header,
	body []byte,
	cachedDecoded []byte,
) ([]byte, string, error) {
	if headers == nil || account == nil || !account.IsOpenAIOAuth() || account.IsOpenAICodexNativeRelay() {
		return body, "", nil
	}
	if account.GetOpenAICodexInstallationIDMode() == OpenAICodexInstallationIDModePassthrough {
		return body, "", nil
	}
	contentType := strings.ToLower(headerValueFold(headers, "content-type"))
	if strings.Contains(contentType, "application/json") {
		return s.prepareOpenAICodexInstallationIDHTTPWithHeaders(account, headers, body, cachedDecoded)
	}
	targetID, err := s.prepareOpenAICodexInstallationIDHeadersOnly(account, headers)
	if err != nil {
		return nil, "", err
	}
	return body, targetID, nil
}

func (s *OpenAIGatewayService) prepareOpenAICodexInstallationIDHTTP(
	c *gin.Context,
	account *Account,
	body []byte,
) ([]byte, string, error) {
	if c == nil || c.Request == nil {
		return body, "", nil
	}
	return s.prepareOpenAICodexInstallationIDHTTPWithHeaders(account, c.Request.Header, body, cachedOpenAIDecodedRequestBody(c))
}

type openAICodexInstallationIDWSRewriter struct {
	secret            string
	accountID         int64
	fixedTargetID     string
	useDeviceMode     bool
	fallbackRawID     string
	handshakeTargetID string
}

func (s *OpenAIGatewayService) newOpenAICodexInstallationIDWSRewriter(
	account *Account,
	headers http.Header,
	fallbackHeaders http.Header,
	firstClientMessage []byte,
) (*openAICodexInstallationIDWSRewriter, error) {
	if account == nil || !account.IsOpenAIOAuth() || account.IsOpenAICodexNativeRelay() {
		return nil, nil
	}
	mode := account.GetOpenAICodexInstallationIDMode()
	if mode == OpenAICodexInstallationIDModePassthrough {
		return nil, nil
	}
	if err := validateNoDuplicateCodexInstallationMetadata(headers, firstClientMessage); err != nil {
		return nil, err
	}
	if err := validateNoDuplicateCodexInstallationMetadata(fallbackHeaders, nil); err != nil {
		return nil, err
	}
	secret := s.openAICodexInstallationIDSecret()
	userAgent := headerValueFold(headers, "user-agent")
	if userAgent == "" {
		userAgent = headerValueFold(fallbackHeaders, "user-agent")
	}
	rawID := extractRawCodexInstallationIDFromHeaders(headers)
	if rawID == "" {
		rawID = extractRawCodexInstallationIDFromHeaders(fallbackHeaders)
	}
	if rawID == "" {
		rawID = extractRawCodexInstallationIDFromBody(firstClientMessage)
	}

	rw := &openAICodexInstallationIDWSRewriter{
		secret:    secret,
		accountID: account.ID,
	}
	if mode == OpenAICodexInstallationIDModePlatform {
		effectiveUA := NormalizeOpenAICodexUserAgentForAccount(account, userAgent)
		if bucket, ok := ParseOpenAICodexPlatformBucket(effectiveUA); ok {
			target := deriveOpenAICodexInstallationUUID(secret, openAICodexInstallationIDPlatformCtx, account.ID, bucket)
			rw.fixedTargetID = target
			rw.handshakeTargetID = target
			return rw, nil
		}
		codexInstallationIDFallback.note(account.ID)
	}

	rw.useDeviceMode = true
	rw.fallbackRawID = strings.TrimSpace(rawID)
	if rw.fallbackRawID != "" {
		rw.handshakeTargetID = deriveOpenAICodexInstallationUUID(secret, openAICodexInstallationIDDeviceCtx, account.ID, rw.fallbackRawID)
	}
	return rw, nil
}

func (r *openAICodexInstallationIDWSRewriter) rewriteHandshakeHeaders(headers http.Header) bool {
	if r == nil || r.handshakeTargetID == "" {
		return false
	}
	return rewriteOpenAICodexInstallationIDHeaders(headers, r.handshakeTargetID)
}

func (r *openAICodexInstallationIDWSRewriter) rewriteFrame(payload []byte) ([]byte, bool, error) {
	if r == nil || len(payload) == 0 {
		return payload, false, nil
	}
	if err := validateNoDuplicateCodexInstallationMetadata(nil, payload); err != nil {
		return nil, false, err
	}
	if r.fixedTargetID != "" {
		out, changed := rewriteOpenAICodexInstallationIDBody(payload, r.fixedTargetID)
		return out, changed, nil
	}
	if !r.useDeviceMode {
		return payload, false, nil
	}
	frameRawID := extractRawCodexInstallationIDFromBody(payload)
	if frameRawID == "" {
		frameRawID = r.fallbackRawID
	}
	if frameRawID == "" {
		return payload, false, nil
	}
	targetID := r.handshakeTargetID
	if frameRawID != r.fallbackRawID || targetID == "" {
		targetID = deriveOpenAICodexInstallationUUID(r.secret, openAICodexInstallationIDDeviceCtx, r.accountID, frameRawID)
	}
	out, changed := rewriteOpenAICodexInstallationIDBody(payload, targetID)
	return out, changed, nil
}
