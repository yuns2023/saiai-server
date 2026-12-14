-- Invite rewards (邀请返利, user request 2026-12-13).
--
-- A user who signed up with another user's invitation code (users.invited_by_user_id)
-- and has used up invite_reward_threshold_usd of wallet usage gets
-- invite_reward_amount_usd of balance, and so does the inviter, at most
-- invite_reward_inviter_monthly_cap times per inviter in a rolling 30 days.
-- The settlement job (service/invite_reward_service.go) writes one row per
-- invitee, ever (primary key), in the same transaction as the balance changes
-- and their redeem_codes history rows (type invite_reward).
--
-- inviter_status:
--   granted           both got reward_usd.
--   inviter_inactive  the inviter was disabled, deleted or missing: only the
--                     invitee got reward_usd. Uses one of the inviter's slots.
--   capped            the inviter had used every slot of the window: nobody
--                     got anything, and nothing is paid later.
-- threshold_usd / reward_usd / inviter_cap are the settings at settlement
-- time; created_at is the database clock read after the row locks, the same
-- t the slot count used.
--
-- invite_reward_since: the first time invite_reward_enabled is stored as
-- 'true', the trigger below stamps the current UTC time into
-- invite_reward_since in the same transaction, unless it already holds a
-- value. Only invitees created at or after it are rewarded. The admin bulk
-- settings save never writes the key, so it is written exactly once.
--
-- A new table and a trigger on the small settings table: no rewrite of an
-- existing table.

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

CREATE TABLE IF NOT EXISTS invite_rewards (
    -- The invitee is the users row settled (and locked) by the job. No
    -- foreign key on the inviter: a missing inviter is settled as
    -- inviter_inactive (users.invited_by_user_id has none either).
    invitee_user_id        BIGINT PRIMARY KEY REFERENCES users(id),
    inviter_user_id        BIGINT NOT NULL,
    threshold_usd          NUMERIC(20, 8) NOT NULL,
    reward_usd             NUMERIC(20, 8) NOT NULL,
    inviter_cap            INTEGER NOT NULL,
    invitee_amount         NUMERIC(20, 8) NOT NULL,
    inviter_amount         NUMERIC(20, 8) NOT NULL,
    inviter_status         TEXT NOT NULL,
    invitee_spend_at_grant NUMERIC(20, 10) NOT NULL,
    created_at             TIMESTAMPTZ NOT NULL,
    CONSTRAINT invite_rewards_not_self CHECK (invitee_user_id <> inviter_user_id),
    CONSTRAINT invite_rewards_snapshot_check CHECK (
        reward_usd > 0 AND threshold_usd >= 0 AND inviter_cap >= 1
        AND invitee_spend_at_grant >= threshold_usd
    ),
    CONSTRAINT invite_rewards_status_check CHECK (
        (inviter_status = 'granted' AND invitee_amount = reward_usd AND inviter_amount = reward_usd)
        OR (inviter_status = 'inviter_inactive' AND invitee_amount = reward_usd AND inviter_amount = 0)
        OR (inviter_status = 'capped' AND invitee_amount = 0 AND inviter_amount = 0)
    )
);

CREATE INDEX IF NOT EXISTS invite_rewards_inviter_created_idx
    ON invite_rewards (inviter_user_id, created_at);

CREATE OR REPLACE FUNCTION invite_reward_stamp_since() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO settings (key, value, updated_at)
    VALUES (
        'invite_reward_since',
        to_char(clock_timestamp() AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"'),
        NOW()
    )
    ON CONFLICT (key) DO UPDATE
        SET value = EXCLUDED.value, updated_at = EXCLUDED.updated_at
        WHERE settings.value = '';
    RETURN NULL;
END;
$$;

DROP TRIGGER IF EXISTS invite_reward_stamp_since ON settings;
CREATE TRIGGER invite_reward_stamp_since
    AFTER INSERT OR UPDATE OF value ON settings
    FOR EACH ROW
    WHEN (NEW.key = 'invite_reward_enabled' AND NEW.value = 'true')
    EXECUTE FUNCTION invite_reward_stamp_since();
