//go:build unit

package repository

import (
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/migrations"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

// Migration 154 must stay transactional, preserve pre-existing non-Anthropic
// accounts without risky backfill, widen hosted_owner_groups to (user_id, platform),
// add upstream_account_identity / hosted_plan_kind / credentials_extra, and keep
// every terminal application state wiped of all secrets.
func TestMigration154HostedSelfOnboardMultiPlatform(t *testing.T) {
	const name = "154_hosted_self_onboard_multi_platform.sql"
	data, err := migrations.FS.ReadFile(name)
	require.NoError(t, err)
	sql := string(data)

	require.Contains(t, sql, "SET LOCAL lock_timeout = '5s';")
	require.Contains(t, sql, "SET LOCAL statement_timeout = '60s';")
	require.False(t, strings.HasSuffix(name, "_notx.sql"))
	require.NotContains(t, strings.ToUpper(sql), "CONCURRENTLY")

	// hosted_owner_groups: per-(user_id, platform) PK + platform check.
	require.Contains(t, sql, "ALTER TABLE hosted_owner_groups")
	require.Contains(t, sql, "ADD COLUMN IF NOT EXISTS platform VARCHAR(32) NOT NULL DEFAULT 'anthropic';")
	require.Contains(t, sql, "UPDATE hosted_owner_groups hog")
	require.Contains(t, sql, "PRIMARY KEY (user_id, platform);")
	require.Contains(t, sql, "hosted_owner_groups_platform_check")

	// accounts: upstream_account_identity + hosted_plan_kind, Anthropic-only backfill.
	require.Contains(t, sql, "ALTER TABLE accounts ADD COLUMN IF NOT EXISTS upstream_account_identity TEXT;")
	require.Contains(t, sql, "ALTER TABLE accounts ADD COLUMN IF NOT EXISTS hosted_plan_kind VARCHAR(32);")
	require.Contains(t, sql, "WHERE platform = 'anthropic'")
	require.Contains(t, sql, "accounts_platform_upstream_account_identity_live_key")
	require.Contains(t, sql, "accounts_hosted_plan_kind_check")

	// hosted_account_applications: nullable UUID, identity check, credentials_extra, terminal wipe.
	require.Contains(t, sql, "ALTER COLUMN upstream_account_uuid DROP NOT NULL;")
	require.Contains(t, sql, "ALTER TABLE hosted_account_applications ADD COLUMN IF NOT EXISTS upstream_account_identity TEXT;")
	require.Contains(t, sql, "ALTER TABLE hosted_account_applications ADD COLUMN IF NOT EXISTS credentials_extra JSONB;")
	require.Contains(t, sql, "hosted_account_applications_identity_check")
	require.Contains(t, sql, "CHECK (upstream_account_uuid IS NOT NULL OR NULLIF(btrim(upstream_account_identity), '') IS NOT NULL);")
	require.Contains(t, sql, "hosted_account_applications_terminal_wiped")
	require.Contains(t, sql, "CHECK (status = 'pending' OR (credentials IS NULL AND credentials_extra IS NULL AND proxy_password IS NULL));")
	require.Contains(t, sql, "hosted_account_applications_platform_check")
	require.Contains(t, sql, "hosted_account_applications_plan_kind_check")
	require.Contains(t, sql, "hosted_account_applications_pending_identity_key")

	// All 13 plan kinds present across checks.
	for _, kind := range []string{
		"'pro'", "'team_standard'", "'max'", "'team_premium'", "'ultra'",
		"'codex_plus'", "'codex_pro'", "'codex_team'",
		"'agy_standard'", "'agy_pro'", "'agy_ultra'",
		"'grok_pro'", "'grok_heavy'",
	} {
		require.Contains(t, sql, kind)
	}
}

func TestIsUpstreamIdentityConflictMatchesBothIndexes(t *testing.T) {
	require.True(t, isUpstreamIdentityConflict(&pq.Error{Code: "23505", Constraint: "accounts_platform_upstream_account_uuid_live_key"}))
	require.True(t, isUpstreamIdentityConflict(&pq.Error{Code: "23505", Constraint: "accounts_platform_upstream_account_identity_live_key"}))
	require.False(t, isUpstreamIdentityConflict(&pq.Error{Code: "23505", Constraint: "other_index"}))
	require.False(t, isUpstreamIdentityConflict(&pq.Error{Code: "23503", Constraint: "accounts_platform_upstream_account_identity_live_key"}))
}
