//go:build unit

package repository

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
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

type fakeSyncIdentityExec struct {
	queries []string
	args    [][]any
	err     error
}

func (f *fakeSyncIdentityExec) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	f.queries = append(f.queries, query)
	f.args = append(f.args, args)
	return nil, f.err
}

func (f *fakeSyncIdentityExec) QueryContext(context.Context, string, ...any) (*sql.Rows, error) {
	return nil, nil
}

// Re-authorizing an Anthropic account from identity A to B must update BOTH
// upstream_account_uuid and upstream_account_identity in the same statement so
// identity A is released and can be onboarded again; clearing UUID clears both.
func TestSyncAnthropicUpstreamIdentityTx(t *testing.T) {
	ctx := context.Background()
	uuidA := "11111111-1111-4111-8111-111111111111"
	uuidB := "22222222-2222-4222-8222-222222222222"

	// 1. Reauth A -> B updates both columns.
	exec := &fakeSyncIdentityExec{}
	prev := uuidA
	acc := &service.Account{
		Platform:            service.PlatformAnthropic,
		UpstreamAccountUUID: &prev,
		Extra:               map[string]any{"account_uuid": strings.ToUpper(uuidB)},
	}
	require.NoError(t, syncAnthropicUpstreamIdentityTx(ctx, exec, 42, &prev, acc))
	require.Len(t, exec.queries, 1)
	require.Contains(t, exec.queries[0], "upstream_account_uuid = $2::uuid, upstream_account_identity = $3::text")
	require.Equal(t, []any{int64(42), uuidB, uuidB}, exec.args[0])
	require.NotNil(t, acc.UpstreamAccountUUID)
	require.Equal(t, uuidB, *acc.UpstreamAccountUUID)

	// 2. Explicit clear (prev non-nil, locked.UpstreamAccountUUID set nil, no extra UUID) clears both.
	exec = &fakeSyncIdentityExec{}
	accClear := &service.Account{
		Platform:            service.PlatformAnthropic,
		UpstreamAccountUUID: nil,
		Extra:               map[string]any{},
	}
	require.NoError(t, syncAnthropicUpstreamIdentityTx(ctx, exec, 42, &uuidB, accClear))
	require.Len(t, exec.queries, 1)
	require.Contains(t, exec.queries[0], "upstream_account_uuid = NULL, upstream_account_identity = NULL")
	require.Equal(t, []any{int64(42)}, exec.args[0])

	// 3. Absent extra.account_uuid with existing UpstreamAccountUUID keeps both unchanged.
	exec = &fakeSyncIdentityExec{}
	keep := uuidB
	accKeep := &service.Account{
		Platform:            service.PlatformAnthropic,
		UpstreamAccountUUID: &keep,
		Extra:               map[string]any{"account_uuid": ""},
	}
	require.NoError(t, syncAnthropicUpstreamIdentityTx(ctx, exec, 42, &keep, accKeep))
	require.Empty(t, exec.queries)

	// 4. Unique conflict on upstream_account_identity translates to ErrUpstreamAccountAlreadyExists.
	exec = &fakeSyncIdentityExec{err: &pq.Error{Code: "23505", Constraint: "accounts_platform_upstream_account_identity_live_key"}}
	accDup := &service.Account{
		Platform:            service.PlatformAnthropic,
		UpstreamAccountUUID: &uuidA,
		Extra:               map[string]any{"account_uuid": uuidB},
	}
	require.ErrorIs(t, syncAnthropicUpstreamIdentityTx(ctx, exec, 42, &uuidA, accDup), service.ErrUpstreamAccountAlreadyExists)
}
