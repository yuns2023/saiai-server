package tlsfingerprint

import (
	"regexp"
	"strconv"

	utls "github.com/refraction-networking/utls"
)

var claudeUserAgentVersion = regexp.MustCompile(`^claude-cli/([0-9]+)\.([0-9]+)\.([0-9]+)(?:$|[ (])`)

// claudeHelloVariant identifies a natively captured Claude Code model
// ClientHello. The zero value is the legacy (<= 2.1.301) shape.
type claudeHelloVariant uint8

const (
	claudeHelloLegacy claudeHelloVariant = iota
	claudeHello2302                      // 2.1.302+: adds 0x0807 and 0x0603
	claudeHello2347                      // 2.1.347+ (Bun 1.5.0): also advertises ML-DSA first
)

// ProfileForUserAgent selects the built-in model handshake without mutating the
// supplied profile. Only built-in profiles are used by the Gateway.
// Unknown/malformed user agents retain the legacy default. Later versions use
// the newest observed shape; the compatibility monitor must still detect drift.
func ProfileForUserAgent(profile *Profile, userAgent string) *Profile {
	if profile == nil {
		return profile
	}
	selected := *profile
	selected.claudeHello = claudeHelloLegacy
	match := claudeUserAgentVersion.FindStringSubmatch(userAgent)
	if match == nil {
		return &selected
	}
	var version [3]int
	for i := range version {
		n, err := strconv.Atoi(match[i+1])
		if err != nil {
			return &selected
		}
		version[i] = n
	}
	switch {
	case versionAtLeast(version, 2, 1, 347):
		selected.claudeHello = claudeHello2347
	case versionAtLeast(version, 2, 1, 302):
		selected.claudeHello = claudeHello2302
	}
	return &selected
}

func versionAtLeast(v [3]int, major, minor, patch int) bool {
	if v[0] != major {
		return v[0] > major
	}
	if v[1] != minor {
		return v[1] > minor
	}
	return v[2] >= patch
}

// TransportVariant keeps connections negotiated with different ClientHellos
// in different pools, including when an account alternates client versions.
func (p *Profile) TransportVariant() string {
	if p == nil {
		return ""
	}
	switch p.claudeHello {
	case claudeHello2302:
		return ":claude-2.1.302"
	case claudeHello2347:
		return ":claude-2.1.347"
	}
	return ""
}

func signatureAlgorithmsForProfile(profile *Profile) []utls.SignatureScheme {
	if profile == nil {
		return defaultSignatureAlgorithms
	}
	switch profile.claudeHello {
	case claudeHello2302:
		return []utls.SignatureScheme{
			0x0403, 0x0804, 0x0401, 0x0503, 0x0805, 0x0501,
			0x0806, 0x0601, 0x0807, 0x0603, 0x0201,
		}
	case claudeHello2347:
		return []utls.SignatureScheme{
			0x0905, 0x0906, 0x0904, // ML-DSA-65/87/44 (advertised only; uTLS cannot verify them; see docs/CLAUDE_TLS_FINGERPRINT.md)
			0x0403, 0x0804, 0x0401, 0x0503, 0x0805, 0x0501,
			0x0806, 0x0601, 0x0807, 0x0603, 0x0201,
		}
	}
	return defaultSignatureAlgorithms
}
