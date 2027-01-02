package antigravity

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"regexp"
	"strings"
)

const (
	// DefaultClientVersion is the default Antigravity CLI version used when
	// normalizing outbound User-Agent headers.
	DefaultClientVersion = "1.6.4"

	// DefaultClientCL is the default Antigravity CLI changelist number paired
	// with DefaultClientVersion.
	DefaultClientCL = "1051926885"
)

// ClientOSArch represents a legitimate Antigravity CLI platform pair.
type ClientOSArch struct {
	OSType string
	Arch   string
}

// DefaultClientOSArchPool lists mainstream Antigravity CLI platform pairs used
// to assign each account a stable, deterministic OS/Arch fingerprint.
var DefaultClientOSArchPool = []ClientOSArch{
	{OSType: "darwin", Arch: "arm64"},
	{OSType: "windows", Arch: "amd64"},
	{OSType: "linux", Arch: "amd64"},
}

var (
	clientVersionPattern = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:[-+][0-9A-Za-z.-]+)?$`)
	clientCLPattern      = regexp.MustCompile(`^[0-9]{1,20}$`)
	uaVersionExtract     = regexp.MustCompile(`^antigravity/cli/([0-9]+\.[0-9]+\.[0-9]+(?:[-+][0-9A-Za-z.-]+)?)`)
	uaCLExtract          = regexp.MustCompile(`\bcl=([0-9]{1,20})\b`)
)

// ValidateClientVersion reports whether v is a safe semver-like CLI version.
func ValidateClientVersion(v string) bool {
	if HasControlChar(v) {
		return false
	}
	v = strings.TrimSpace(v)
	return v != "" && len(v) <= 64 && clientVersionPattern.MatchString(v)
}

// ValidateClientCL reports whether cl is a valid numeric changelist ID.
func ValidateClientCL(cl string) bool {
	if HasControlChar(cl) {
		return false
	}
	cl = strings.TrimSpace(cl)
	return cl != "" && len(cl) <= 20 && clientCLPattern.MatchString(cl)
}

// ParseVersionAndCLFromUserAgent extracts version and cl from a standard
// Antigravity CLI User-Agent string, falling back to built-in defaults.
func ParseVersionAndCLFromUserAgent(ua string) (version, cl string) {
	version = DefaultClientVersion
	cl = DefaultClientCL
	trimmed := strings.TrimSpace(ua)
	if trimmed == "" {
		return version, cl
	}
	if m := uaVersionExtract.FindStringSubmatch(trimmed); len(m) == 2 && ValidateClientVersion(m[1]) {
		version = m[1]
	}
	if m := uaCLExtract.FindStringSubmatch(trimmed); len(m) == 2 && ValidateClientCL(m[1]) {
		cl = m[1]
	}
	return version, cl
}

// SelectOSArchForAccount deterministically maps an Antigravity account to a
// single stable OS/Arch pair. googleID takes precedence so onboarding
// loadCodeAssist (before DB account ID assignment) matches all subsequent
// traffic for the lifetime of the account.
func SelectOSArchForAccount(googleID string, accountID int64) ClientOSArch {
	key := strings.TrimSpace(googleID)
	if key == "" {
		if accountID > 0 {
			key = fmt.Sprintf("account:%d", accountID)
		} else {
			return ClientOSArch{OSType: "linux", Arch: "amd64"}
		}
	}
	sum := sha256.Sum256([]byte("antigravity-client-os-arch:v1:" + key))
	idx := binary.BigEndian.Uint64(sum[:8]) % uint64(len(DefaultClientOSArchPool))
	return DefaultClientOSArchPool[idx]
}

// FormatUserAgent formats an official-shape Antigravity CLI User-Agent string.
func FormatUserAgent(version, cl, osType, arch string) string {
	v := strings.TrimSpace(version)
	if !ValidateClientVersion(v) {
		v = DefaultClientVersion
	}
	c := strings.TrimSpace(cl)
	if !ValidateClientCL(c) {
		c = DefaultClientCL
	}
	osName := strings.TrimSpace(osType)
	if osName == "" || HasControlChar(osName) {
		osName = "linux"
	}
	archName := strings.TrimSpace(arch)
	if archName == "" || HasControlChar(archName) {
		archName = "amd64"
	}
	return fmt.Sprintf(
		"antigravity/cli/%s (aidev_client; os_type=%s; arch=%s; cl=%s; auth_method=%s)",
		v, osName, archName, c, DefaultAccountTrack,
	)
}

// BuildNormalizedUserAgent builds the account-pinned Antigravity User-Agent
// using version/cl (falling back to defaults when invalid) and the account's
// deterministic OS/Arch pair.
func BuildNormalizedUserAgent(version, cl, googleID string, accountID int64) string {
	oa := SelectOSArchForAccount(googleID, accountID)
	return FormatUserAgent(version, cl, oa.OSType, oa.Arch)
}

type requestUserAgentCtxKey struct{}

// WithRequestUserAgent attaches an explicit outbound User-Agent to ctx for
// Antigravity Client Cloud Code calls (LoadCodeAssist / RetrieveUserQuotaSummary).
func WithRequestUserAgent(ctx context.Context, ua string) context.Context {
	if HasControlChar(ua) {
		return ctx
	}
	trimmed := strings.TrimSpace(ua)
	if trimmed == "" || len(trimmed) > MaxClientUserAgentBytes {
		return ctx
	}
	return context.WithValue(ctx, requestUserAgentCtxKey{}, trimmed)
}

// RequestUserAgentFromContext returns the per-request outbound User-Agent
// attached via WithRequestUserAgent, if any.
func RequestUserAgentFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if ua, ok := ctx.Value(requestUserAgentCtxKey{}).(string); ok {
		return ua
	}
	return ""
}
