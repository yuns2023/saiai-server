//go:build unit

package config

import (
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
)

func TestRefusalAuditConfigDefaultsAndValidate(t *testing.T) {
	resetViperWithJWTSecret(t)
	cfg, err := Load()
	require.NoError(t, err)
	require.True(t, cfg.Gateway.RefusalAudit.Enabled)
	require.Equal(t, 14, cfg.Gateway.RefusalAudit.RetentionDays)
	require.Equal(t, 16384, cfg.Gateway.RefusalAudit.MaxRequestBytes)
	require.Equal(t, 8192, cfg.Gateway.RefusalAudit.MaxResponseBytes)
	require.True(t, viper.GetBool("gateway.refusal_audit.enabled"))

	base := func() *Config {
		resetViperWithJWTSecret(t)
		loaded, loadErr := Load()
		require.NoError(t, loadErr)
		return loaded
	}

	c := base()
	c.Gateway.RefusalAudit.RetentionDays = 0
	require.NoError(t, c.Validate())

	c = base()
	c.Gateway.RefusalAudit.RetentionDays = -1
	require.ErrorContains(t, c.Validate(), "retention_days")

	c = base()
	c.Gateway.RefusalAudit.RetentionDays = 366
	require.ErrorContains(t, c.Validate(), "retention_days")

	c = base()
	c.Gateway.RefusalAudit.MaxRequestBytes = 512
	require.ErrorContains(t, c.Validate(), "max_request_bytes")

	c = base()
	c.Gateway.RefusalAudit.MaxRequestBytes = 300000
	require.ErrorContains(t, c.Validate(), "max_request_bytes")

	c = base()
	c.Gateway.RefusalAudit.MaxResponseBytes = 512
	require.ErrorContains(t, c.Validate(), "max_response_bytes")

	c = base()
	c.Gateway.RefusalAudit.MaxResponseBytes = 200000
	require.ErrorContains(t, c.Validate(), "max_response_bytes")
}
