package service

import (
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

// Community link (setting community_url): the Telegram group ccyou links to
// where a buyer gets stuck (register, top-up, FAQ, footer). Empty = the link
// is shown nowhere.

// CommunityURLMaxBytes caps the stored community link.
const CommunityURLMaxBytes = 512

// NormalizeCommunityURL validates an admin-entered community link. Surrounding
// spaces are trimmed; "" is allowed and clears the link. Anything else must be
// an absolute https URL with a host, without userinfo, spaces, control
// characters or backslashes (browsers read "\" as "/", Go does not), and at
// most CommunityURLMaxBytes bytes long.
func NormalizeCommunityURL(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", nil
	}
	bad := func(reason string) (string, error) {
		return "", infraerrors.BadRequest("INVALID_COMMUNITY_URL", "community_url "+reason)
	}
	if len(value) > CommunityURLMaxBytes {
		return bad("must be at most 512 bytes")
	}
	if !utf8.ValidString(value) {
		return bad("must be valid UTF-8")
	}
	for _, r := range value {
		if unicode.IsSpace(r) || !unicode.IsPrint(r) || r == '\\' {
			return bad("must not contain spaces, control characters or backslashes")
		}
	}
	// Lowercase "https://" literally: the buyer UI checks the same prefix.
	if !strings.HasPrefix(value, "https://") {
		return bad("must start with https://")
	}
	u, err := url.Parse(value)
	if err != nil || u.Scheme != "https" || u.Opaque != "" {
		return bad("must be an absolute https URL")
	}
	if u.User != nil {
		return bad("must not contain a user name or password")
	}
	if u.Host == "" || u.Hostname() == "" {
		return bad("must have a host")
	}
	return value, nil
}

// communityURLFromStored returns the stored link only if it still passes the
// admin validation (a value written outside the admin API is never served).
func communityURLFromStored(raw string) string {
	v, err := NormalizeCommunityURL(raw)
	if err != nil {
		return ""
	}
	return v
}
