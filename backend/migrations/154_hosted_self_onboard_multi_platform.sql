-- Multi-platform hosted self-onboarding (Stage 3): extends self-onboarding
-- beyond Anthropic setup-tokens to OpenAI/Codex (PKCE), Antigravity (Google
-- PKCE), and Grok (xAI Device Code), with per-platform owner groups and
-- platform-scoped upstream identities.
--
-- Safety & compatibility:
--   - hosted_owner_groups gains platform (default 'anthropic', backfilled
--     from groups.platform) and widens its primary key to (user_id, platform)
--     while keeping UNIQUE(group_id).
--   - accounts gains nullable upstream_account_identity and hosted_plan_kind.
--     ONLY live/existing Anthropic rows that already carry a canonical
--     upstream_account_uuid are backfilled; pre-existing non-Anthropic admin
--     accounts are intentionally left NULL so live sites with historical
--     duplicates upgrade cleanly.
--   - hosted_account_applications allows nullable upstream_account_uuid (for
--     non-UUID identities such as Antigravity numeric Google IDs), adds
--     upstream_account_identity + credentials_extra, enforces that every
--     terminal state wipes credentials, credentials_extra and proxy_password,
--     and enforces pending uniqueness by (platform, upstream_account_identity).

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

-- 1. hosted_owner_groups: per-(user, platform) exclusive hosted group.
ALTER TABLE hosted_owner_groups
    ADD COLUMN IF NOT EXISTS platform VARCHAR(32) NOT NULL DEFAULT 'anthropic';

UPDATE hosted_owner_groups hog
   SET platform = g.platform
  FROM groups g
 WHERE g.id = hog.group_id
   AND hog.platform IS DISTINCT FROM g.platform;

ALTER TABLE hosted_owner_groups DROP CONSTRAINT IF EXISTS hosted_owner_groups_pkey;
ALTER TABLE hosted_owner_groups ADD CONSTRAINT hosted_owner_groups_pkey
    PRIMARY KEY (user_id, platform);

ALTER TABLE hosted_owner_groups DROP CONSTRAINT IF EXISTS hosted_owner_groups_platform_check;
ALTER TABLE hosted_owner_groups ADD CONSTRAINT hosted_owner_groups_platform_check
    CHECK (platform IN ('anthropic', 'openai', 'antigravity', 'grok'));

-- 2. accounts: generic upstream identity + multi-platform hosted plan kind.
ALTER TABLE accounts ADD COLUMN IF NOT EXISTS upstream_account_identity TEXT;
ALTER TABLE accounts ADD COLUMN IF NOT EXISTS hosted_plan_kind VARCHAR(32);

-- Backfill ONLY Anthropic rows that already have a unique upstream_account_uuid.
-- Never backfill pre-existing non-Anthropic accounts (live sites may have
-- pre-existing duplicate admin accounts).
UPDATE accounts
   SET upstream_account_identity = upstream_account_uuid::text
 WHERE platform = 'anthropic'
   AND upstream_account_uuid IS NOT NULL
   AND upstream_account_identity IS NULL;

CREATE UNIQUE INDEX IF NOT EXISTS accounts_platform_upstream_account_identity_live_key
    ON accounts (platform, upstream_account_identity)
    WHERE deleted_at IS NULL AND upstream_account_identity IS NOT NULL;

ALTER TABLE accounts DROP CONSTRAINT IF EXISTS accounts_hosted_plan_kind_check;
ALTER TABLE accounts ADD CONSTRAINT accounts_hosted_plan_kind_check
    CHECK (hosted_plan_kind IS NULL OR hosted_plan_kind IN (
        'pro', 'team_standard', 'max', 'team_premium', 'ultra',
        'codex_plus', 'codex_pro', 'codex_team',
        'agy_standard', 'agy_pro', 'agy_ultra',
        'grok_pro', 'grok_heavy'
    ));

-- 3. hosted_account_applications: multi-platform identity, credentials_extra,
--    plan kinds, and terminal secret wiping.
ALTER TABLE hosted_account_applications
    ALTER COLUMN upstream_account_uuid DROP NOT NULL;

ALTER TABLE hosted_account_applications ADD COLUMN IF NOT EXISTS upstream_account_identity TEXT;
ALTER TABLE hosted_account_applications ADD COLUMN IF NOT EXISTS credentials_extra JSONB;

UPDATE hosted_account_applications
   SET upstream_account_identity = upstream_account_uuid::text
 WHERE upstream_account_uuid IS NOT NULL
   AND upstream_account_identity IS NULL;

ALTER TABLE hosted_account_applications DROP CONSTRAINT IF EXISTS hosted_account_applications_identity_check;
ALTER TABLE hosted_account_applications ADD CONSTRAINT hosted_account_applications_identity_check
    CHECK (upstream_account_uuid IS NOT NULL OR NULLIF(btrim(upstream_account_identity), '') IS NOT NULL);

ALTER TABLE hosted_account_applications DROP CONSTRAINT IF EXISTS hosted_account_applications_terminal_wiped;
ALTER TABLE hosted_account_applications ADD CONSTRAINT hosted_account_applications_terminal_wiped
    CHECK (status = 'pending' OR (credentials IS NULL AND credentials_extra IS NULL AND proxy_password IS NULL));

ALTER TABLE hosted_account_applications DROP CONSTRAINT IF EXISTS hosted_account_applications_platform_check;
ALTER TABLE hosted_account_applications ADD CONSTRAINT hosted_account_applications_platform_check
    CHECK (platform IN ('anthropic', 'openai', 'antigravity', 'grok'));

ALTER TABLE hosted_account_applications DROP CONSTRAINT IF EXISTS hosted_account_applications_plan_kind_check;
ALTER TABLE hosted_account_applications ADD CONSTRAINT hosted_account_applications_plan_kind_check
    CHECK (plan_kind IS NULL OR plan_kind IN (
        'pro', 'team_standard', 'max', 'team_premium', 'ultra',
        'codex_plus', 'codex_pro', 'codex_team',
        'agy_standard', 'agy_pro', 'agy_ultra',
        'grok_pro', 'grok_heavy'
    ));

CREATE UNIQUE INDEX IF NOT EXISTS hosted_account_applications_pending_identity_key
    ON hosted_account_applications (platform, upstream_account_identity)
    WHERE status = 'pending' AND upstream_account_identity IS NOT NULL;
