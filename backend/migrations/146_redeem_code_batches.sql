-- Redeem codes: "one per user per batch" for campaign codes (user request
-- 2026-12-12).
--
-- redeem_codes.batch_id: shared by every code of one admin generate request
-- that asked for the limit (a random UUID string). NULL on every other row
-- (older codes, codes generated without the limit, records, invitations).
--
-- redeem_codes.one_per_user: the limit is on for this code. A user who
-- already redeemed a code of the batch cannot redeem a second one.
-- Only a row with a batch can carry it (CHECK).
--
-- redeem_codes_batch_claim_once: the claim record. At most one row per
-- (batch, user) among limited codes that have a user; the redeem
-- transaction writes used_by before granting the benefit, so two different
-- codes of one batch redeemed at the same time by the same user cannot both
-- commit. Status is not in the predicate: an expired code keeps its claim.
-- The admin delete refuses a limited code that has a user, and the admin
-- expire updates the status only, so the claim row never loses its user.
--
-- New nullable / constant-default columns: catalog-only changes, no table
-- rewrite. The CHECK and the index scan the small table once.

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

ALTER TABLE redeem_codes ADD COLUMN IF NOT EXISTS batch_id VARCHAR(64);
ALTER TABLE redeem_codes ADD COLUMN IF NOT EXISTS one_per_user BOOLEAN NOT NULL DEFAULT FALSE;

ALTER TABLE redeem_codes DROP CONSTRAINT IF EXISTS redeem_codes_one_per_user_batch_check;
ALTER TABLE redeem_codes ADD CONSTRAINT redeem_codes_one_per_user_batch_check
    CHECK (NOT one_per_user OR (batch_id IS NOT NULL AND batch_id <> ''));

CREATE UNIQUE INDEX IF NOT EXISTS redeem_codes_batch_claim_once
    ON redeem_codes (batch_id, used_by)
    WHERE one_per_user AND used_by IS NOT NULL;

CREATE INDEX IF NOT EXISTS redeem_codes_batch_id_idx
    ON redeem_codes (batch_id)
    WHERE batch_id IS NOT NULL;
