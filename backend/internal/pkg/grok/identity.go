package grok

import (
	"context"
	"net/http"
	"regexp"
	"strings"
)

var (
	grokClientVersionPattern    = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:[-+][0-9A-Za-z.-]+)?$`)
	grokClientIdentifierPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
)

// ValidateClientVersion reports whether v is a safe semver-like Grok CLI version.
func ValidateClientVersion(v string) bool {
	if HasControlChar(v) {
		return false
	}
	v = strings.TrimSpace(v)
	return v != "" && len(v) <= 64 && grokClientVersionPattern.MatchString(v)
}

// ValidateClientIdentifier reports whether id is a valid Grok client identifier
// (e.g. "grok-shell").
func ValidateClientIdentifier(id string) bool {
	if HasControlChar(id) {
		return false
	}
	id = strings.TrimSpace(id)
	return id != "" && len(id) <= 64 && grokClientIdentifierPattern.MatchString(id)
}

// FormatUserAgent formats the canonical Grok CLI User-Agent "<identifier>/<version>".
func FormatUserAgent(identifier, version string) string {
	ident := strings.TrimSpace(identifier)
	if !ValidateClientIdentifier(ident) {
		ident = DefaultClientIdentifier
	}
	ver := strings.TrimSpace(version)
	if !ValidateClientVersion(ver) {
		ver = DefaultClientVersion
	}
	return ident + "/" + ver
}

// IdentityOverride carries normalized Grok client headers applied across
// gateway inference, control-plane, and OAuth/billing control requests.
type IdentityOverride struct {
	ClientIdentifier string
	ClientVersion    string
	UserAgent        string
}

// NormalizedIdentity builds a sanitized IdentityOverride with safe defaults.
func NormalizedIdentity(identifier, version string) IdentityOverride {
	ident := strings.TrimSpace(identifier)
	if !ValidateClientIdentifier(ident) {
		ident = DefaultClientIdentifier
	}
	ver := strings.TrimSpace(version)
	if !ValidateClientVersion(ver) {
		ver = DefaultClientVersion
	}
	return IdentityOverride{
		ClientIdentifier: ident,
		ClientVersion:    ver,
		UserAgent:        ident + "/" + ver,
	}
}

// BuildUpstreamHeadersWithIdentity populates dst via BuildUpstreamHeaders and,
// when override is non-nil, forcibly normalizes User-Agent,
// x-grok-client-identifier, and x-grok-client-version to the configured values
// while keeping all protocol/session headers intact.
func BuildUpstreamHeadersWithIdentity(dst, src http.Header, accessToken string, isControl bool, override *IdentityOverride) {
	BuildUpstreamHeaders(dst, src, accessToken, isControl)
	if dst == nil || override == nil {
		return
	}
	norm := NormalizedIdentity(override.ClientIdentifier, override.ClientVersion)
	ua := sanitizeHeaderValue(override.UserAgent)
	if ua == "" {
		ua = norm.UserAgent
	}
	dst.Set("User-Agent", ua)
	dst.Set("x-grok-client-identifier", norm.ClientIdentifier)
	dst.Set("x-grok-client-version", norm.ClientVersion)
}

type requestIdentityCtxKey struct{}

// WithRequestIdentity attaches a normalized IdentityOverride to ctx for Grok
// Client control-plane calls (FetchUserSubscription / FetchBilling).
func WithRequestIdentity(ctx context.Context, override IdentityOverride) context.Context {
	norm := NormalizedIdentity(override.ClientIdentifier, override.ClientVersion)
	if ua := sanitizeHeaderValue(override.UserAgent); ua != "" {
		norm.UserAgent = ua
	}
	return context.WithValue(ctx, requestIdentityCtxKey{}, norm)
}

// RequestIdentityFromContext returns the per-request IdentityOverride attached
// via WithRequestIdentity, if any.
func RequestIdentityFromContext(ctx context.Context) (IdentityOverride, bool) {
	if ctx == nil {
		return IdentityOverride{}, false
	}
	id, ok := ctx.Value(requestIdentityCtxKey{}).(IdentityOverride)
	return id, ok
}
