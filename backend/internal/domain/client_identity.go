package domain

import (
	"strings"
	"sync/atomic"

	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	"github.com/Wei-Shaw/sub2api/internal/pkg/grok"
)

// AntigravityClientIdentity controls outbound User-Agent normalization for
// Antigravity gateway, control-plane, and OAuth/quota requests.
//
// Unlike the four feature-gate booleans in AntigravitySwitches (which fail
// closed to false), NormalizeEnabled defaults to true so accounts are protected
// out of the box unless explicitly switched to passthrough ("false").
type AntigravityClientIdentity struct {
	NormalizeEnabled bool   `json:"normalize_enabled"`
	ClientVersion    string `json:"client_version"`
	ClientCL         string `json:"client_cl"`
}

// DefaultAntigravityClientIdentity returns the built-in normalized defaults.
func DefaultAntigravityClientIdentity() AntigravityClientIdentity {
	return AntigravityClientIdentity{
		NormalizeEnabled: true,
		ClientVersion:    antigravity.DefaultClientVersion,
		ClientCL:         antigravity.DefaultClientCL,
	}
}

// Normalized fills invalid or empty version/cl fields with built-in defaults.
func (c AntigravityClientIdentity) Normalized() AntigravityClientIdentity {
	out := AntigravityClientIdentity{
		NormalizeEnabled: c.NormalizeEnabled,
		ClientVersion:    strings.TrimSpace(c.ClientVersion),
		ClientCL:         strings.TrimSpace(c.ClientCL),
	}
	if !antigravity.ValidateClientVersion(out.ClientVersion) {
		out.ClientVersion = antigravity.DefaultClientVersion
	}
	if !antigravity.ValidateClientCL(out.ClientCL) {
		out.ClientCL = antigravity.DefaultClientCL
	}
	return out
}

var antigravityClientIdentity atomic.Pointer[AntigravityClientIdentity]

// SetAntigravityClientIdentity publishes the process-wide Antigravity client
// identity policy (normalized).
func SetAntigravityClientIdentity(c AntigravityClientIdentity) {
	norm := c.Normalized()
	antigravityClientIdentity.Store(&norm)
}

// CurrentAntigravityClientIdentity returns the active process-wide Antigravity
// client identity policy (defaults when not yet loaded).
func CurrentAntigravityClientIdentity() AntigravityClientIdentity {
	if p := antigravityClientIdentity.Load(); p != nil {
		return *p
	}
	return DefaultAntigravityClientIdentity()
}

// GrokClientIdentity controls outbound User-Agent / x-grok-client-version /
// x-grok-client-identifier normalization across Grok gateway inference,
// control-plane, and OAuth/billing requests.
//
// NormalizeEnabled defaults to true so shared accounts emit a uniform client
// identity unless explicitly switched to passthrough ("false").
type GrokClientIdentity struct {
	NormalizeEnabled bool   `json:"normalize_enabled"`
	ClientIdentifier string `json:"client_identifier"`
	ClientVersion    string `json:"client_version"`
}

// DefaultGrokClientIdentity returns the built-in normalized defaults.
func DefaultGrokClientIdentity() GrokClientIdentity {
	return GrokClientIdentity{
		NormalizeEnabled: true,
		ClientIdentifier: grok.DefaultClientIdentifier,
		ClientVersion:    grok.DefaultClientVersion,
	}
}

// Normalized fills invalid or empty identifier/version fields with defaults.
func (c GrokClientIdentity) Normalized() GrokClientIdentity {
	out := GrokClientIdentity{
		NormalizeEnabled: c.NormalizeEnabled,
		ClientIdentifier: strings.TrimSpace(c.ClientIdentifier),
		ClientVersion:    strings.TrimSpace(c.ClientVersion),
	}
	if !grok.ValidateClientIdentifier(out.ClientIdentifier) {
		out.ClientIdentifier = grok.DefaultClientIdentifier
	}
	if !grok.ValidateClientVersion(out.ClientVersion) {
		out.ClientVersion = grok.DefaultClientVersion
	}
	return out
}

// UserAgent returns the canonical formatted User-Agent for this policy.
func (c GrokClientIdentity) UserAgent() string {
	norm := c.Normalized()
	return grok.FormatUserAgent(norm.ClientIdentifier, norm.ClientVersion)
}

var grokClientIdentity atomic.Pointer[GrokClientIdentity]

// SetGrokClientIdentity publishes the process-wide Grok client identity policy.
func SetGrokClientIdentity(c GrokClientIdentity) {
	norm := c.Normalized()
	grokClientIdentity.Store(&norm)
}

// CurrentGrokClientIdentity returns the active process-wide Grok client
// identity policy (defaults when not yet loaded).
func CurrentGrokClientIdentity() GrokClientIdentity {
	if p := grokClientIdentity.Load(); p != nil {
		return *p
	}
	return DefaultGrokClientIdentity()
}
