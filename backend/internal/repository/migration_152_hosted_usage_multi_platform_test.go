package repository

import (
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/migrations"
	"github.com/stretchr/testify/require"
)

// Migration 152 must stay transactional and re-create the same-named check with
// the platform list widened to OpenAI, Anthropic, Antigravity, and Grok.
func TestMigration152HostedUsageMultiPlatformReplacesCheck(t *testing.T) {
	const name = "152_hosted_usage_multi_platform.sql"
	data, err := migrations.FS.ReadFile(name)
	require.NoError(t, err)
	sql := string(data)
	require.Contains(t, sql, "SET LOCAL lock_timeout = '5s';")
	require.Contains(t, sql, "SET LOCAL statement_timeout = '60s';")
	require.Contains(t, sql, "DROP CONSTRAINT IF EXISTS groups_hosted_usage_policy;")
	require.Contains(t, sql, "ADD CONSTRAINT groups_hosted_usage_policy CHECK (")
	require.Contains(t, sql, "platform IN ('openai', 'anthropic', 'antigravity', 'grok')")
	require.Contains(t, sql, "AND is_exclusive")
	require.Contains(t, sql, "AND subscription_type = 'standard'")
	require.Contains(t, sql, "AND rate_multiplier >= 0")
	require.False(t, strings.HasSuffix(name, "_notx.sql"))
	require.NotContains(t, strings.ToUpper(sql), "CONCURRENTLY")
}
