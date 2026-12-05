-- Owner payouts BE-2: durable "no automatic refund" marker, and the
-- manual authorization a person needs to refund such a request.
--
-- owner_payout_requests.auto_refund_blocked_at: set by the payer when the
-- chain evidence of an in-flight request contradicted itself (for example
-- a failed transaction that still moved tokens) or showed an anomalous
-- success. It only goes NULL → value (stamped with the database clock) on
-- a signed / confirming / review request and can never be changed or
-- cleared. Software never refunds such a request.
--
-- manual_refund_authorized_at / manual_refund_note: a person's explicit
-- authorization to refund a blocked request after checking the chain. Both
-- are set once together (NULL → value; the time is stamped with the
-- database clock; the note must be non-empty), only on a blocked in-flight
-- request, and never changed or cleared. The payer never writes them.
--
-- A move to 'refunded' while the block is set is accepted only when the
-- manual authorization is present. Every condition of migration 141 still
-- applies (its guard trigger, owner_payout_requests_guard, runs first:
-- every attempt failed or absent_proven with evidence, network not frozen,
-- exactly one payout_refund entry, ...).
--
-- owner_payout_chain_state.frozen_codes: the machine-readable freeze
-- causes (exact codes such as 'database_regressed', deduplicated), kept
-- apart from the free-text, truncatable frozen_reason. The payer appends a
-- new code (and bumps state_version) when it freezes; unfreeze clears both.
--
-- The payer has never run anywhere before this migration: no request or
-- chain state row can need a backfilled marker or code.
--
-- New nullable columns without defaults, and one NOT NULL column with a
-- constant default: no table rewrite; the ACCESS EXCLUSIVE locks of the
-- ALTERs are held only until this migration commits (both tables are new
-- and small). lock_timeout bounds the wait.

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

ALTER TABLE owner_payout_requests
    ADD COLUMN IF NOT EXISTS auto_refund_blocked_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS manual_refund_authorized_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS manual_refund_note TEXT;

ALTER TABLE owner_payout_chain_state
    ADD COLUMN IF NOT EXISTS frozen_codes TEXT[] NOT NULL DEFAULT '{}';

ALTER TABLE owner_payout_requests DROP CONSTRAINT IF EXISTS owner_payout_requests_manual_refund_check;
ALTER TABLE owner_payout_requests ADD CONSTRAINT owner_payout_requests_manual_refund_check CHECK (
    (manual_refund_authorized_at IS NULL) = (manual_refund_note IS NULL)
    AND (manual_refund_note IS NULL OR (length(btrim(manual_refund_note)) > 0 AND length(manual_refund_note) <= 1000))
    AND (manual_refund_authorized_at IS NULL OR auto_refund_blocked_at IS NOT NULL)
);

CREATE OR REPLACE FUNCTION owner_payout_refund_block_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        IF NEW.auto_refund_blocked_at IS NOT NULL OR NEW.manual_refund_authorized_at IS NOT NULL
            OR NEW.manual_refund_note IS NOT NULL THEN
            RAISE EXCEPTION 'a new payout request cannot carry a refund block or authorization' USING ERRCODE = 'check_violation';
        END IF;
        RETURN NEW;
    END IF;
    -- Set once, never changed or cleared.
    IF (OLD.auto_refund_blocked_at IS NOT NULL AND NEW.auto_refund_blocked_at IS DISTINCT FROM OLD.auto_refund_blocked_at)
        OR (OLD.manual_refund_authorized_at IS NOT NULL
            AND NEW.manual_refund_authorized_at IS DISTINCT FROM OLD.manual_refund_authorized_at)
        OR (OLD.manual_refund_note IS NOT NULL AND NEW.manual_refund_note IS DISTINCT FROM OLD.manual_refund_note) THEN
        RAISE EXCEPTION 'payout request %: the refund block and the manual refund authorization are permanent', OLD.id
            USING ERRCODE = 'restrict_violation';
    END IF;
    IF OLD.auto_refund_blocked_at IS NULL AND NEW.auto_refund_blocked_at IS NOT NULL THEN
        IF OLD.status NOT IN ('signed', 'confirming', 'review') THEN
            RAISE EXCEPTION 'payout request %: only an in-flight request can be blocked from auto refund', OLD.id
                USING ERRCODE = 'check_violation';
        END IF;
        NEW.auto_refund_blocked_at := clock_timestamp();
    END IF;
    IF OLD.manual_refund_authorized_at IS NULL AND NEW.manual_refund_authorized_at IS NOT NULL THEN
        IF OLD.auto_refund_blocked_at IS NULL OR OLD.status NOT IN ('signed', 'confirming', 'review') THEN
            RAISE EXCEPTION 'payout request %: a manual refund is authorized only on a blocked in-flight request', OLD.id
                USING ERRCODE = 'check_violation';
        END IF;
        NEW.manual_refund_authorized_at := clock_timestamp();
    END IF;
    IF NEW.status = 'refunded' AND OLD.status IS DISTINCT FROM 'refunded' AND NEW.auto_refund_blocked_at IS NOT NULL
        AND (NEW.manual_refund_authorized_at IS NULL OR NEW.manual_refund_note IS NULL
            OR length(btrim(NEW.manual_refund_note)) = 0) THEN
        RAISE EXCEPTION 'payout request % is blocked from automatic refund; a person must authorize it', OLD.id
            USING ERRCODE = 'check_violation', CONSTRAINT = 'owner_payout_auto_refund_blocked';
    END IF;
    RETURN NEW;
END $$;

DROP TRIGGER IF EXISTS owner_payout_requests_refund_block ON owner_payout_requests;
CREATE TRIGGER owner_payout_requests_refund_block
    BEFORE INSERT OR UPDATE ON owner_payout_requests
    FOR EACH ROW EXECUTE FUNCTION owner_payout_refund_block_guard();
