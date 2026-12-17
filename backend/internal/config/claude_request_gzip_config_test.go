package config

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLoadClaudeRequestGzipUpstreamConfig(t *testing.T) {
	t.Run("defaults", func(t *testing.T) {
		resetViperWithJWTSecret(t)
		cfg, err := Load()
		require.NoError(t, err)
		require.True(t, cfg.Gateway.ClaudeRequestGzipUpstream)
		require.Empty(t, cfg.Gateway.ClaudeRequestGzipUpstreamHosts)
	})

	t.Run("emergency off and extra origins", func(t *testing.T) {
		resetViperWithJWTSecret(t)
		t.Setenv("GATEWAY_CLAUDE_REQUEST_GZIP_UPSTREAM", "false")
		t.Setenv("GATEWAY_CLAUDE_REQUEST_GZIP_UPSTREAM_HOSTS", "https://saiai.top,https://relay.example:8443/")
		cfg, err := Load()
		require.NoError(t, err)
		require.False(t, cfg.Gateway.ClaudeRequestGzipUpstream)
		require.Equal(t, []string{"https://saiai.top", "https://relay.example:8443/"}, cfg.Gateway.ClaudeRequestGzipUpstreamHosts)
	})

	for _, invalid := range []string{"http://saiai.top", "https://saiai.top/v1", "saiai.top", "https://u:p@saiai.top", "https://saiai.top?x=1", "https://saiai.top:", "https://saiai.top:99999", "https://saiai.top#"} {
		t.Run("invalid "+invalid, func(t *testing.T) {
			resetViperWithJWTSecret(t)
			t.Setenv("GATEWAY_CLAUDE_REQUEST_GZIP_UPSTREAM_HOSTS", invalid)
			_, err := Load()
			require.ErrorContains(t, err, "gateway.claude_request_gzip_upstream_hosts")
		})
	}
}
