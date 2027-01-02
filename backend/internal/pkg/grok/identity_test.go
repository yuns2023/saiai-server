//go:build unit

package grok

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidateGrokIdentityFields(t *testing.T) {
	require.True(t, ValidateClientVersion("1.0.122"))
	require.True(t, ValidateClientVersion("2.0.31"))
	require.True(t, ValidateClientVersion("2.1.0-beta.1"))
	require.False(t, ValidateClientVersion(""))
	require.False(t, ValidateClientVersion("1.0"))
	require.False(t, ValidateClientVersion("1.0.122\r\n"))

	require.True(t, ValidateClientIdentifier("grok-shell"))
	require.True(t, ValidateClientIdentifier("grok_cli.v2"))
	require.False(t, ValidateClientIdentifier(""))
	require.False(t, ValidateClientIdentifier("-leading-dash"))
	require.False(t, ValidateClientIdentifier("grok shell"))
}

func TestBuildUpstreamHeadersWithIdentity(t *testing.T) {
	src := http.Header{}
	src.Set("User-Agent", "grok-shell/2.0.31 (windows/x86_64)")
	src.Set("x-grok-client-version", "2.0.31")
	src.Set("x-grok-client-identifier", "grok-pager")
	src.Set("x-grok-conv-id", "conv-1")
	src.Set("x-grok-session-id", "sess-1")
	src.Set("x-grok-req-id", "req-1")
	src.Set("x-userid", "leak-user")
	src.Set("Cookie", "sid=secret")

	t.Run("override_normalizes_identity_and_keeps_protocol_headers", func(t *testing.T) {
		override := NormalizedIdentity("grok-shell", "1.0.122")
		dst := http.Header{}
		BuildUpstreamHeadersWithIdentity(dst, src, "up-tok", false, &override)

		require.Equal(t, "Bearer up-tok", dst.Get("Authorization"))
		require.Equal(t, TokenAuthHeaderValue, dst.Get(TokenAuthHeaderName))
		require.Equal(t, "grok-shell/1.0.122", dst.Get("User-Agent"))
		require.Equal(t, "grok-shell", dst.Get("x-grok-client-identifier"))
		require.Equal(t, "1.0.122", dst.Get("x-grok-client-version"))
		require.Equal(t, "conv-1", dst.Get("x-grok-conv-id"))
		require.Equal(t, "sess-1", dst.Get("x-grok-session-id"))
		require.Equal(t, "req-1", dst.Get("x-grok-req-id"))
		require.Empty(t, dst.Get("x-userid"))
		require.Empty(t, dst.Get("Cookie"))
	})

	t.Run("nil_override_preserves_passthrough_mode", func(t *testing.T) {
		dst := http.Header{}
		BuildUpstreamHeadersWithIdentity(dst, src, "up-tok", false, nil)

		require.Equal(t, "grok-shell/2.0.31 (windows/x86_64)", dst.Get("User-Agent"))
		require.Equal(t, "grok-pager", dst.Get("x-grok-client-identifier"))
		require.Equal(t, "2.0.31", dst.Get("x-grok-client-version"))
	})
}

func TestClientUsesContextIdentityOverride(t *testing.T) {
	type seenHdr struct {
		ua    string
		ident string
		ver   string
	}
	var seen []seenHdr
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, seenHdr{
			ua:    r.Header.Get("User-Agent"),
			ident: r.Header.Get("x-grok-client-identifier"),
			ver:   r.Header.Get("x-grok-client-version"),
		})
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/user":
			_, _ = w.Write([]byte(`{"userId":"u1","hasGrokCodeAccess":true,"subscription":{"tier":"SuperGrokPro"}}`))
		case "/billing":
			_, _ = w.Write([]byte(`{"config":{"creditUsagePercent":12.5}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := NewClient(ClientConfig{ChatProxyBaseURL: srv.URL})
	ctx := WithRequestIdentity(context.Background(), NormalizedIdentity("grok-shell", "2.0.31"))

	_, err := c.FetchUserSubscription(ctx, "tok-1", "")
	require.NoError(t, err)
	_, err = c.FetchBilling(ctx, "tok-1", "")
	require.NoError(t, err)

	want := seenHdr{ua: "grok-shell/2.0.31", ident: "grok-shell", ver: "2.0.31"}
	require.Equal(t, []seenHdr{want, want}, seen)
}
