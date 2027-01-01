package repository

import (
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/migrations"
	"github.com/stretchr/testify/require"
)

// Migration 153 must stay transactional and re-create groups_market_tier_check
// with the platform list widened to Anthropic, OpenAI, Antigravity, and Grok.
func TestMigration153MarketMultiPlatformReplacesCheck(t *testing.T) {
	const name = "153_market_multi_platform.sql"
	data, err := migrations.FS.ReadFile(name)
	require.NoError(t, err)
	sql := string(data)
	require.Contains(t, sql, "SET LOCAL lock_timeout = '5s';")
	require.Contains(t, sql, "SET LOCAL statement_timeout = '60s';")
	require.Contains(t, sql, "DROP CONSTRAINT IF EXISTS groups_market_tier_check;")
	require.Contains(t, sql, "ADD CONSTRAINT groups_market_tier_check CHECK (")
	require.Contains(t, sql, "subscription_type = 'standard'")
	require.Contains(t, sql, "AND hosted_usage_enabled = FALSE")
	require.Contains(t, sql, "AND rate_multiplier > 0")
	require.Contains(t, sql, "AND rate_multiplier <> 'NaN'")
	require.Contains(t, sql, "AND platform IN ('anthropic', 'openai', 'antigravity', 'grok')")
	require.False(t, strings.HasSuffix(name, "_notx.sql"))
	require.NotContains(t, strings.ToUpper(sql), "CONCURRENTLY")
}
