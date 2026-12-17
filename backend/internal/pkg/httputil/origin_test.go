//go:build unit

package httputil

import (
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNormalizeHTTPSOrigin(t *testing.T) {
	for raw, want := range map[string]string{
		"https://saiai.top":       "https://saiai.top",
		" https://SAIAI.top/ ":    "https://saiai.top",
		"https://saiai.top:443":   "https://saiai.top",
		"https://saiai.top:0443":  "https://saiai.top",
		"https://saiai.top:8443":  "https://saiai.top:8443",
		"https://saiai.top:65535": "https://saiai.top:65535",
		"https://[::1]:8443":      "https://[::1]:8443",
		"https://[2001:db8::1]":   "https://[2001:db8::1]",
		"https://xn--fsq.example": "https://xn--fsq.example",
	} {
		got, err := NormalizeHTTPSOrigin(raw)
		require.NoError(t, err, raw)
		require.Equal(t, want, got, raw)
	}
	for _, raw := range []string{
		"http://saiai.top", "https://saiai.top/api", "https://u:p@saiai.top", "https://saiai.top?x=1",
		"https://saiai.top?", "https://saiai.top#", "https://saiai.top#x", "https://saiai.top/#",
		"https://saiai.top:", "https://saiai.top:0", "https://saiai.top:65536", "https://saiai.top:99999",
		"saiai.top", "", "https://",
	} {
		_, err := NormalizeHTTPSOrigin(raw)
		require.Error(t, err, raw)
	}
}

func TestHTTPSOriginOf(t *testing.T) {
	for raw, want := range map[string]string{
		"https://API.anthropic.com/v1/messages?beta=true": "https://api.anthropic.com",
		"https://api.anthropic.com:443/v1/messages":       "https://api.anthropic.com",
		"https://relay.example:8443/v1/messages":          "https://relay.example:8443",
	} {
		target, err := url.Parse(raw)
		require.NoError(t, err)
		got, ok := HTTPSOriginOf(target)
		require.True(t, ok, raw)
		require.Equal(t, want, got, raw)
	}
	for _, raw := range []string{
		"http://api.anthropic.com/v1/messages", "https://u@api.anthropic.com/v1/messages",
		"https://api.anthropic.com:/v1/messages", "https://api.anthropic.com:0/v1/messages",
		"https://api.anthropic.com:99999/v1/messages",
	} {
		target, err := url.Parse(raw)
		require.NoError(t, err, raw)
		_, ok := HTTPSOriginOf(target)
		require.False(t, ok, raw)
	}
	_, ok := HTTPSOriginOf(nil)
	require.False(t, ok)
}
