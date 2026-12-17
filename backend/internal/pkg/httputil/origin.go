package httputil

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// HTTPSOriginOf returns the normalized origin "https://host[:port]" of an
// https URL without userinfo: host lowercased, default port 443 dropped. A
// present but empty port ("https://h:") or a port outside 1..65535 is not an
// origin.
func HTTPSOriginOf(target *url.URL) (string, bool) {
	if target == nil || target.Opaque != "" || target.User != nil || !strings.EqualFold(target.Scheme, "https") {
		return "", false
	}
	host := strings.ToLower(target.Hostname())
	if host == "" {
		return "", false
	}
	port := target.Port()
	if port == "" && strings.HasSuffix(target.Host, ":") {
		return "", false
	}
	if port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return "", false
		}
		port = strconv.Itoa(n) // "0443" and "443" are the same port
	}
	if port == "" || port == "443" {
		if strings.Contains(host, ":") {
			host = "[" + host + "]"
		}
		return "https://" + host, true
	}
	return "https://" + net.JoinHostPort(host, port), true
}

// NormalizeHTTPSOrigin validates a configured https origin
// (https://host[:port], a single trailing "/" allowed) and returns it
// normalized for matching. Userinfo, a path, a query or a fragment (even an
// empty "?" or "#"), an empty port and an out-of-range port are rejected.
func NormalizeHTTPSOrigin(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if strings.Contains(trimmed, "#") {
		return "", fmt.Errorf("origin %q must not have a fragment", raw)
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid origin %q: %w", raw, err)
	}
	if parsed.Path != "" && parsed.Path != "/" {
		return "", fmt.Errorf("origin %q must not have a path", raw)
	}
	if parsed.RawQuery != "" || parsed.ForceQuery {
		return "", fmt.Errorf("origin %q must not have a query", raw)
	}
	origin, ok := HTTPSOriginOf(parsed)
	if !ok {
		return "", fmt.Errorf("origin %q must be https://host[:port] (port 1-65535) without userinfo", raw)
	}
	return origin, nil
}
