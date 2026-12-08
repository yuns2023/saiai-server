-- Hosted accounts: the owner-declared real plan kind (a label only) and the
-- automatic approval of self-onboard applications that carry the user's own
-- proxy.
--
-- hosted_account_applications.plan_kind: what the applicant declared when
-- submitting (pro | team_standard | max | team_premium | ultra). A setup-token
-- has inference scope only, so the kind cannot be verified: it is shown to
-- the owner and to administrators, never to buyers, and never changes
-- selling or routing. NULL on applications submitted before this migration.
--
-- hosted_account_applications.auto_approved: the approval was made by the
-- system right after submission (no administrator). Only an approved row
-- with a review time and no reviewer can carry it (CHECK).
--
-- accounts.claude_plan_kind: the account's kind (same values). Written by the
-- approval (copied from the application) and by the administrator's "set
-- account type" (a field-level conditional update); the generic whole-row
-- account update never writes it. NULL = not labelled.
--
-- hosted_self_onboard_auto_approve_enabled: the switch of the automatic
-- approval; inserted as 'false' only when absent.
--
-- New nullable / constant-default columns: catalog-only changes, no table
-- rewrite and no backfill. The CHECKs scan the (small) tables once while the
-- ACCESS EXCLUSIVE locks are held; lock_timeout bounds the wait behind
-- in-flight writes.

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

ALTER TABLE hosted_account_applications ADD COLUMN IF NOT EXISTS plan_kind VARCHAR(32);
ALTER TABLE hosted_account_applications ADD COLUMN IF NOT EXISTS auto_approved BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE accounts ADD COLUMN IF NOT EXISTS claude_plan_kind VARCHAR(32);

ALTER TABLE hosted_account_applications DROP CONSTRAINT IF EXISTS hosted_account_applications_plan_kind_check;
ALTER TABLE hosted_account_applications ADD CONSTRAINT hosted_account_applications_plan_kind_check
    CHECK (plan_kind IS NULL OR plan_kind IN ('pro', 'team_standard', 'max', 'team_premium', 'ultra'));

ALTER TABLE hosted_account_applications DROP CONSTRAINT IF EXISTS hosted_account_applications_auto_approved_check;
ALTER TABLE hosted_account_applications ADD CONSTRAINT hosted_account_applications_auto_approved_check
    CHECK (NOT auto_approved OR (status = 'approved' AND reviewed_at IS NOT NULL AND reviewed_by IS NULL));

ALTER TABLE accounts DROP CONSTRAINT IF EXISTS accounts_claude_plan_kind_check;
ALTER TABLE accounts ADD CONSTRAINT accounts_claude_plan_kind_check
    CHECK (claude_plan_kind IS NULL OR claude_plan_kind IN ('pro', 'team_standard', 'max', 'team_premium', 'ultra'));

INSERT INTO settings (key, value, updated_at)
VALUES ('hosted_self_onboard_auto_approve_enabled', 'false', NOW())
ON CONFLICT (key) DO NOTHING;
