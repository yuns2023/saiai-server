//go:build integration

package repository

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// retiredPlatformColumns are the Gemini/Antigravity/Sora-only columns this
// binary no longer reads or writes (ent fields removed). Migration 149 drops
// them; until then they stay in the database.
var retiredPlatformColumns = map[string][]string{
	"groups": {
		"image_price_1k", "image_price_2k", "image_price_4k",
		"sora_image_price_360", "sora_image_price_540",
		"sora_video_price_per_request", "sora_video_price_per_request_hd",
		"sora_storage_quota_bytes", "mcp_xml_inject", "supported_model_scopes",
	},
	"users": {"sora_storage_quota_bytes", "sora_storage_used_bytes"},
}

// retiredPlatformTables have no ent schema and no reader in this binary.
var retiredPlatformTables = []string{"sora_generations", "sora_accounts"}

// retiredPlatformSettingKeys are the settings rows PR3 stopped reading.
// An older backend still running during a mixed-version window can recreate
// some of them on a full settings save, so 149 deletes them all.
var retiredPlatformSettingKeys = []string{
	"sora_client_enabled",
	"gemini_quota_policy",
	"fallback_model_gemini",
	"fallback_model_antigravity",
	"enable_identity_patch",
	"identity_patch_prompt",
	"sora_s3_enabled",
	"sora_s3_endpoint",
	"sora_s3_region",
	"sora_s3_bucket",
	"sora_s3_access_key_id",
	"sora_s3_secret_access_key",
	"sora_s3_prefix",
	"sora_s3_force_path_style",
	"sora_s3_cdn_url",
	"sora_s3_profiles",
	"sora_default_storage_quota_bytes",
}

// migration149DraftSQL is the draft of migration 149 (a later PR). It is kept
// here as the test fixture that simulates the post-149 schema; the real file
// adds lock_timeout / statement_timeout and runs in one transaction.
const migration149DraftSQL = `
ALTER TABLE groups
    DROP COLUMN IF EXISTS image_price_1k,
    DROP COLUMN IF EXISTS image_price_2k,
    DROP COLUMN IF EXISTS image_price_4k,
    DROP COLUMN IF EXISTS sora_image_price_360,
    DROP COLUMN IF EXISTS sora_image_price_540,
    DROP COLUMN IF EXISTS sora_video_price_per_request,
    DROP COLUMN IF EXISTS sora_video_price_per_request_hd,
    DROP COLUMN IF EXISTS sora_storage_quota_bytes,
    DROP COLUMN IF EXISTS mcp_xml_inject,
    DROP COLUMN IF EXISTS supported_model_scopes;

ALTER TABLE users
    DROP COLUMN IF EXISTS sora_storage_quota_bytes,
    DROP COLUMN IF EXISTS sora_storage_used_bytes;

DROP TABLE IF EXISTS sora_generations;
DROP TABLE IF EXISTS sora_accounts;

DELETE FROM settings WHERE key IN (
    'sora_client_enabled',
    'gemini_quota_policy',
    'fallback_model_gemini',
    'fallback_model_antigravity',
    'enable_identity_patch',
    'identity_patch_prompt',
    'sora_s3_enabled',
    'sora_s3_endpoint',
    'sora_s3_region',
    'sora_s3_bucket',
    'sora_s3_access_key_id',
    'sora_s3_secret_access_key',
    'sora_s3_prefix',
    'sora_s3_force_path_style',
    'sora_s3_cdn_url',
    'sora_s3_profiles',
    'sora_default_storage_quota_bytes'
);
`

// newScratchDatabase creates an empty database on the integration server and
// applies every embedded migration to it.
func newScratchDatabase(t *testing.T, prefix string) *sql.DB {
	t.Helper()
	ctx := context.Background()
	name := prefix + strings.ReplaceAll(uuid.NewString()[:8], "-", "")
	_, err := integrationDB.ExecContext(ctx, `CREATE DATABASE `+name)
	require.NoError(t, err)
	u, err := url.Parse(integrationPostgresDSN)
	require.NoError(t, err)
	u.Path = "/" + name
	db, err := sql.Open("postgres", u.String())
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = db.Close()
		_, _ = integrationDB.ExecContext(context.Background(), `DROP DATABASE IF EXISTS `+name+` WITH (FORCE)`)
	})
	require.NoError(t, ApplyMigrations(ctx, db))
	return db
}

// The same binary must work on today's schema (retired columns present) and
// on the schema after migration 149 (columns/tables dropped).
func TestRetiredPlatformColumnsDualSchema(t *testing.T) {
	ctx := context.Background()
	db := newScratchDatabase(t, "retired149_")

	// (a) Every removed column must accept an INSERT that omits it.
	for table, cols := range retiredPlatformColumns {
		for _, col := range cols {
			var nullable string
			var def sql.NullString
			require.NoError(t, db.QueryRowContext(ctx, `SELECT is_nullable, column_default FROM information_schema.columns
				WHERE table_schema = 'public' AND table_name = $1 AND column_name = $2`, table, col).Scan(&nullable, &def),
				"%s.%s must exist before 149", table, col)
			t.Logf("before 149: %s.%s is_nullable=%s default=%v", table, col, nullable, def.String)
			require.True(t, nullable == "YES" || def.Valid, "%s.%s is NOT NULL without default: inserts that omit it would fail", table, col)
		}
	}

	// Nothing but the column defaults and NOT NULL constraints (PostgreSQL 18
	// catalogs those) depends on the removed columns: no index, view, check,
	// foreign key or trigger; and no function body names them.
	for table, cols := range retiredPlatformColumns {
		rows, err := db.QueryContext(ctx, `SELECT a.attname, pg_describe_object(d.classid, d.objid, d.objsubid)
			FROM pg_depend d
			JOIN pg_attribute a ON a.attrelid = d.refobjid AND a.attnum = d.refobjsubid
			WHERE d.refobjid = $1::regclass AND a.attname = ANY($2)
			  AND d.classid <> 'pg_attrdef'::regclass
			  AND NOT (d.classid = 'pg_constraint'::regclass
			           AND EXISTS (SELECT 1 FROM pg_constraint c WHERE c.oid = d.objid AND c.contype = 'n'))`, table, pq.Array(cols))
		require.NoError(t, err)
		var deps []string
		for rows.Next() {
			var col, obj string
			require.NoError(t, rows.Scan(&col, &obj))
			deps = append(deps, col+" <- "+obj)
		}
		require.NoError(t, rows.Err())
		_ = rows.Close()
		require.Empty(t, deps, "objects depending on retired %s columns", table)
	}
	var fnNames []string
	rows, err := db.QueryContext(ctx, `SELECT p.proname FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
		WHERE n.nspname = 'public' AND p.prosrc ~* '(image_price_|sora_|mcp_xml_inject|supported_model_scopes)'`)
	require.NoError(t, err)
	for rows.Next() {
		var n string
		require.NoError(t, rows.Scan(&n))
		fnNames = append(fnNames, n)
	}
	require.NoError(t, rows.Err())
	_ = rows.Close()
	require.Empty(t, fnNames, "functions/triggers naming a retired column")

	// The two Sora tables are leaves: no foreign key from another table
	// points at them, so 149 can drop them without CASCADE.
	var inbound []string
	rows, err = db.QueryContext(ctx, `SELECT conname || ' on ' || conrelid::regclass::text FROM pg_constraint
		WHERE contype = 'f' AND confrelid = ANY(ARRAY['sora_accounts'::regclass, 'sora_generations'::regclass])
		  AND conrelid <> ALL(ARRAY['sora_accounts'::regclass, 'sora_generations'::regclass])`)
	require.NoError(t, err)
	for rows.Next() {
		var c string
		require.NoError(t, rows.Scan(&c))
		inbound = append(inbound, c)
	}
	require.NoError(t, rows.Err())
	_ = rows.Close()
	require.Empty(t, inbound, "foreign keys into the Sora tables")
	var views int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM pg_depend d JOIN pg_rewrite r ON r.oid = d.objid
		WHERE d.classid = 'pg_rewrite'::regclass AND d.refobjid = ANY(ARRAY['sora_accounts'::regclass, 'sora_generations'::regclass, 'groups'::regclass, 'users'::regclass])
		  AND r.ev_class <> d.refobjid`).Scan(&views))
	require.Zero(t, views, "views over groups/users/sora tables")

	before := exerciseSupportedRepositoryPaths(t, db, "before149")

	// Rows written by this binary on the old schema get the column defaults
	// (NOT NULL columns are filled, nullable prices stay NULL), so an older
	// replica can still read them safely in a mixed-version window. (An older
	// replica writes these columns from its own input, which may differ.)
	var mcp bool
	var scopes string
	var groupQuota int64
	require.NoError(t, db.QueryRowContext(ctx, `SELECT mcp_xml_inject, supported_model_scopes::text, sora_storage_quota_bytes
		FROM groups WHERE id = $1`, before.groupID).Scan(&mcp, &scopes, &groupQuota))
	require.True(t, mcp)
	require.JSONEq(t, `["claude", "gemini_text", "gemini_image"]`, scopes)
	require.Zero(t, groupQuota)
	var userQuota, userUsed int64
	require.NoError(t, db.QueryRowContext(ctx, `SELECT sora_storage_quota_bytes, sora_storage_used_bytes FROM users WHERE id = $1`,
		before.userID).Scan(&userQuota, &userUsed))
	require.Zero(t, userQuota)
	require.Zero(t, userUsed)

	// Settings rows left by older releases are deleted by 149.
	for _, key := range retiredPlatformSettingKeys {
		_, err := db.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES ($1, 'x') ON CONFLICT (key) DO NOTHING`, key)
		require.NoError(t, err)
	}
	_, err = db.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES ('fallback_model_anthropic', 'keep') ON CONFLICT (key) DO NOTHING`)
	require.NoError(t, err)

	// (b) Simulate migration 149.
	_, err = db.ExecContext(ctx, migration149DraftSQL)
	require.NoError(t, err, "draft migration 149")
	for table, cols := range retiredPlatformColumns {
		var n int
		require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM information_schema.columns
			WHERE table_schema = 'public' AND table_name = $1 AND column_name = ANY($2)`, table, pq.Array(cols)).Scan(&n))
		require.Zero(t, n, "%s retired columns dropped", table)
	}
	for _, table := range retiredPlatformTables {
		var reg sql.NullString
		require.NoError(t, db.QueryRowContext(ctx, `SELECT to_regclass($1)::text`, table).Scan(&reg))
		require.False(t, reg.Valid, "%s dropped", table)
	}
	var leftover int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM settings WHERE key = ANY($1)`, pq.Array(retiredPlatformSettingKeys)).Scan(&leftover))
	require.Zero(t, leftover)
	var kept string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = 'fallback_model_anthropic'`).Scan(&kept))
	require.Equal(t, "keep", kept)

	// Rows written before 149 are still readable, and every path works again.
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	g, err := newGroupRepositoryWithSQL(client, db).GetByID(ctx, before.groupID)
	require.NoError(t, err)
	require.Equal(t, before.groupName, g.Name)
	_, err = newUserRepositoryWithSQL(client, db).GetByID(ctx, before.userID)
	require.NoError(t, err)
	exerciseSupportedRepositoryPaths(t, db, "after149")
}

type exercisedRows struct {
	userID    int64
	groupID   int64
	groupName string
}

// exerciseSupportedRepositoryPaths runs the repository reads and writes that
// touch groups, users, API-key auth, usage logs and accounts.
func exerciseSupportedRepositoryPaths(t *testing.T, db *sql.DB, label string) exercisedRows {
	t.Helper()
	ctx := context.Background()
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	users := newUserRepositoryWithSQL(client, db)
	groups := newGroupRepositoryWithSQL(client, db)
	keys := newAPIKeyRepositoryWithSQL(client, db)
	usage := newUsageLogRepositoryWithSQL(client, db)
	accounts := newAccountRepositoryWithSQL(client, db, nil)
	page := pagination.PaginationParams{Page: 1, PageSize: 50}

	// Groups: create, update, get, list.
	g := &service.Group{
		Name: "retired-cols-" + label, Platform: service.PlatformAnthropic, RateMultiplier: 1,
		Status: service.StatusActive, SubscriptionType: service.SubscriptionTypeStandard,
		DefaultValidityDays: 30, InputModerationCategories: []string{}, ClaudeDeviceLimitMode: "off",
	}
	require.NoError(t, groups.Create(ctx, g), "%s: group create", label)
	g.Description = "updated " + label
	g.RateMultiplier = 1.5
	require.NoError(t, groups.Update(ctx, g), "%s: group update", label)
	gotGroup, err := groups.GetByID(ctx, g.ID)
	require.NoError(t, err, "%s: group get", label)
	require.Equal(t, "updated "+label, gotGroup.Description)
	listed, _, err := groups.ListWithFilters(ctx, page, service.PlatformAnthropic, "", "", nil)
	require.NoError(t, err, "%s: group list", label)
	require.NotEmpty(t, listed)
	_, err = groups.ListActive(ctx)
	require.NoError(t, err, "%s: group list active", label)

	// Users: create, update, get, list.
	u := &service.User{
		Email: fmt.Sprintf("retired-cols-%s-%s@example.com", label, uuid.NewString()[:8]), PasswordHash: "x",
		Role: service.RoleUser, Status: service.StatusActive, Concurrency: 5, Balance: 10,
	}
	require.NoError(t, users.Create(ctx, u), "%s: user create", label)
	u.Username = "renamed-" + label
	require.NoError(t, users.Update(ctx, u), "%s: user update", label)
	gotUser, err := users.GetByID(ctx, u.ID)
	require.NoError(t, err, "%s: user get", label)
	require.Equal(t, "renamed-"+label, gotUser.Username)
	_, _, err = users.ListWithFilters(ctx, page, service.UserListFilters{})
	require.NoError(t, err, "%s: user list", label)
	require.NoError(t, users.DeductBalance(ctx, u.ID, 1), "%s: deduct balance", label)

	// API key auth lookup (the projection cached in the auth snapshot).
	gid := g.ID
	key := &service.APIKey{UserID: u.ID, Key: "sk-retired-cols-" + label + "-" + uuid.NewString(), Name: "k", GroupID: &gid, Status: service.StatusActive}
	require.NoError(t, keys.Create(ctx, key), "%s: api key create", label)
	authKey, err := keys.GetByKeyForAuth(ctx, key.Key)
	require.NoError(t, err, "%s: api key auth lookup", label)
	require.NotNil(t, authKey.Group)
	require.Equal(t, g.ID, authKey.Group.ID)
	require.NotNil(t, authKey.User)
	_, err = keys.GetByID(ctx, key.ID)
	require.NoError(t, err, "%s: api key get", label)

	// Accounts: create, list.
	acc := mustCreateAccount(t, client, &service.Account{Name: "retired-cols-" + label})
	_, _, err = accounts.ListWithFilters(ctx, page, "", "", "", "", 0, service.AccountListSort{})
	require.NoError(t, err, "%s: account list", label)
	_, err = accounts.GetByID(ctx, acc.ID)
	require.NoError(t, err, "%s: account get", label)

	// Usage recording, including an OpenAI image row (image_count /
	// image_size / media_type are kept).
	size, media := "1K", "image"
	for _, l := range []*service.UsageLog{
		{UserID: u.ID, APIKeyID: key.ID, AccountID: acc.ID, GroupID: &gid, Model: "claude-sonnet-4", InputTokens: 10, OutputTokens: 20, TotalCost: 0.5, ActualCost: 0.4},
		{UserID: u.ID, APIKeyID: key.ID, AccountID: acc.ID, GroupID: &gid, Model: "gpt-image-1", ImageCount: 1, ImageSize: &size, MediaType: &media, TotalCost: 0.1, ActualCost: 0.1},
	} {
		inserted, err := usage.Create(ctx, l)
		require.NoError(t, err, "%s: usage create", label)
		require.True(t, inserted)
	}
	logs, _, err := usage.ListWithFilters(ctx, page, UsageLogFilters{UserID: u.ID})
	require.NoError(t, err, "%s: usage list", label)
	require.Len(t, logs, 2)

	// Group delete (soft delete + market cleanup) on a second group.
	g2 := &service.Group{
		Name: "retired-cols-del-" + label, Platform: service.PlatformOpenAI, RateMultiplier: 1,
		Status: service.StatusActive, SubscriptionType: service.SubscriptionTypeStandard,
		DefaultValidityDays: 30, InputModerationCategories: []string{}, ClaudeDeviceLimitMode: "off",
	}
	require.NoError(t, groups.Create(ctx, g2), "%s: group2 create", label)
	require.NoError(t, groups.Delete(ctx, g2.ID), "%s: group delete", label)

	return exercisedRows{userID: u.ID, groupID: g.ID, groupName: g.Name}
}
