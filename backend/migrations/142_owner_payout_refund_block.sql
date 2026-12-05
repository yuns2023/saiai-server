-- Owner payouts BE-2: durable "no automatic refund" marker.
--
-- owner_payout_requests.auto_refund_blocked_at: set by the payer when the
-- chain evidence of an in-flight request contradicted itself (for example
-- a failed transaction that still moved tokens) or showed an anomalous
-- success. From then on the request is never refunded by software: the
-- marker only goes NULL → value (stamped with the database clock) on a
-- signed / confirming / review request, can never be changed or cleared,
-- and any move to 'refunded' while it is set is rejected. Resolving such a
-- request (paid or refunded) is a manual job for a person.
--
-- New nullable column without a default: no table rewrite; the ACCESS
-- EXCLUSIVE lock of the ALTER is held only until this migration commits
-- (owner_payout_requests is new and small). lock_timeout bounds the wait.

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

ALTER TABLE owner_payout_requests ADD COLUMN IF NOT EXISTS auto_refund_blocked_at TIMESTAMPTZ;

CREATE OR REPLACE FUNCTION owner_payout_refund_block_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        IF NEW.auto_refund_blocked_at IS NOT NULL THEN
            RAISE EXCEPTION 'a new payout request cannot carry an auto refund block' USING ERRCODE = 'check_violation';
        END IF;
        RETURN NEW;
    END IF;
    IF OLD.auto_refund_blocked_at IS NOT NULL
        AND NEW.auto_refund_blocked_at IS DISTINCT FROM OLD.auto_refund_blocked_at THEN
        RAISE EXCEPTION 'payout request %: the auto refund block is permanent', OLD.id USING ERRCODE = 'restrict_violation';
    END IF;
    IF OLD.auto_refund_blocked_at IS NULL AND NEW.auto_refund_blocked_at IS NOT NULL THEN
        IF OLD.status NOT IN ('signed', 'confirming', 'review') THEN
            RAISE EXCEPTION 'payout request %: only an in-flight request can be blocked from auto refund', OLD.id
                USING ERRCODE = 'check_violation';
        END IF;
        NEW.auto_refund_blocked_at := clock_timestamp();
    END IF;
    IF NEW.status = 'refunded' AND OLD.status IS DISTINCT FROM 'refunded' AND NEW.auto_refund_blocked_at IS NOT NULL THEN
        RAISE EXCEPTION 'payout request % is blocked from automatic refund; a person must resolve it', OLD.id
            USING ERRCODE = 'check_violation', CONSTRAINT = 'owner_payout_auto_refund_blocked';
    END IF;
    RETURN NEW;
END $$;

DROP TRIGGER IF EXISTS owner_payout_requests_refund_block ON owner_payout_requests;
CREATE TRIGGER owner_payout_requests_refund_block
    BEFORE INSERT OR UPDATE ON owner_payout_requests
    FOR EACH ROW EXECUTE FUNCTION owner_payout_refund_block_guard();
