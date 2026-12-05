package service

import (
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"golang.org/x/net/idna"
)

// Community link (setting community_url): the Telegram group ccyou links to
// where a buyer gets stuck (register, top-up, FAQ, footer). Empty = the link
// is shown nowhere.

// CommunityURLMaxBytes caps the stored community link.
const CommunityURLMaxBytes = 512

// NormalizeCommunityURL validates an admin-entered community link. Invisible
// characters are refused anywhere in the raw input; then surrounding ASCII
// white space is trimmed; "" is allowed and clears the link. Anything else must be
// a link every browser can open as written, so the buyer UI (which checks it
// again with the same rules) never drops a saved link:
//   - at most CommunityURLMaxBytes bytes, valid UTF-8;
//   - no spaces, control or invisible characters (zero-width, bidi marks,
//     line/paragraph separators, BOM, soft hyphen) and no backslashes
//     (browsers read "\" as "/", Go does not);
//   - literal lowercase "https://", then a non-empty authority (up to the
//     first "/", "?" or "#") without "@" (no user name, not even empty);
//   - a host that converts with IDNA (lookup profile) to ASCII letters,
//     digits, "-" and "." (no IP-literal brackets, no full-width slash);
//   - not an IP address (nor a host a browser reads as one);
//   - a port, when given, of 1-65535.
func NormalizeCommunityURL(value string) (string, error) {
	bad := func(reason string) (string, error) {
		return "", infraerrors.BadRequest("INVALID_COMMUNITY_URL", "community_url "+reason)
	}
	// Invisible characters are refused anywhere in the raw input, before
	// trimming (a trim must never turn them into an accepted link).
	for _, r := range value {
		if communityURLInvisible(r) {
			return bad("must not contain spaces, control or invisible characters or backslashes")
		}
	}
	// Only ASCII white space is trimmed (the buyer UI trims the same set).
	value = strings.Trim(value, communityURLASCIISpace)
	if value == "" {
		return "", nil
	}
	if len(value) > CommunityURLMaxBytes {
		return bad("must be at most 512 bytes")
	}
	if !utf8.ValidString(value) {
		return bad("must be valid UTF-8")
	}
	for _, r := range value {
		if unicode.IsSpace(r) || !unicode.IsPrint(r) || r == '\\' || communityURLInvisible(r) {
			return bad("must not contain spaces, control or invisible characters or backslashes")
		}
	}
	// Lowercase "https://" literally: the buyer UI checks the same prefix.
	rest, ok := strings.CutPrefix(value, "https://")
	if !ok {
		return bad("must start with https://")
	}
	authority := rest
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		authority = rest[:i]
	}
	if authority == "" {
		return bad("must have a host")
	}
	if strings.Contains(authority, "@") {
		return bad("must not contain a user name or password")
	}
	u, err := url.Parse(value)
	if err != nil || u.Scheme != "https" || u.Opaque != "" || u.User != nil {
		return bad("must be an absolute https URL")
	}
	host := u.Hostname()
	if host == "" {
		return bad("must have a host")
	}
	ascii, err := idna.Lookup.ToASCII(host)
	if err != nil || ascii == "" || strings.Trim(ascii, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789.-") != "" {
		return bad("must have a valid host name")
	}
	if communityURLIPHost(ascii) {
		return bad("must use a host name, not an IP address")
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return bad("port must be between 1 and 65535")
		}
	}
	return value, nil
}

// communityURLASCIISpace is the white space NormalizeCommunityURL trims.
const communityURLASCIISpace = " \t\n\r\f\v"

// communityURLIPHost: the host is an IP address, or looks like one to a
// browser (WHATWG "ends in a number": the last label is decimal digits or
// 0x-hex), which browsers reject or rewrite. A community link names a host.
func communityURLIPHost(ascii string) bool {
	labels := strings.Split(strings.TrimSuffix(ascii, "."), ".")
	last := labels[len(labels)-1]
	if last == "" {
		return false
	}
	if strings.Trim(last, "0123456789") == "" {
		return true
	}
	lower := strings.ToLower(last)
	return strings.HasPrefix(lower, "0x") && strings.Trim(lower[2:], "0123456789abcdef") == ""
}

// communityURLInvisible: format characters a browser may drop or that hide
// what the link really says.
func communityURLInvisible(r rune) bool {
	return (r >= 0x200B && r <= 0x200F) || r == 0x2028 || r == 0x2029 || r == 0xFEFF || r == 0x00AD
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
