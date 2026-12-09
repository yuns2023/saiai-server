-- Owner payouts: administrator approval above a threshold, and no principal
-- caps (user decision 2026-12-09). The hot wallet balance is the risk
-- ceiling; the administrator tops it up.
--
-- New status pending_approval. A request whose amount is strictly greater
-- than the approval threshold in force when it was created starts there
-- (the threshold is snapshotted in approval_threshold_cents_at_create, an
-- immutable column; a later threshold change never re-routes a row). Any
-- other request starts queued as before. The amount is debited at create
-- in both cases.
--   pending_approval → queued     the administrator approved it; the payer
--                                 pays it as any queued request.
--   pending_approval → cancelled  the administrator rejected it, or the
--                                 owner cancelled it; one payout_refund
--                                 entry in the same transaction (exactly
--                                 the owner-cancel refund).
-- pending_approval holds the owner's single open slot
-- (owner_payout_requests_open_key) but is not in flight: it takes no
-- network slot, has no claim, no intent and no attempt, and the payer only
-- ever claims queued rows.
--
-- Audit: approval_decision ('approved' | 'rejected'), decided_by_admin_id
-- and decided_at (stamped with the database clock) are written once,
-- together, with the transition out of pending_approval, and never change
-- afterwards; decision_note is optional (administrators only, ≤ 500
-- characters). A row above its snapshot can be queued or later only with
-- an approval (CHECK). The refund block and manual refund columns of
-- migration 142 belong to on-chain review only; a decision never writes
-- them, and the 'review' status stays the on-chain anomaly state.
--
-- notified_at: set once by the payer after the "new payout request"
-- Telegram message of the request was delivered, whatever its status by
-- then (a request may already be approved, cancelled or paid when the
-- message goes out; the message says so). Delivery is at least once: the
-- payer re-sends every request from this migration on (snapshot NOT NULL)
-- whose marker is still NULL, so neither a payer restart, a failed send nor
-- an out-of-order commit loses one. Setting it is the only change allowed
-- on a final row. Older rows (snapshot NULL) are never announced.
--
-- Daily quota retired: requests created from now on have no quota day or
-- state (NULL, no default) and owner_payout_daily_quota is no longer read
-- or written (kept, with its rows, for the record). The quota columns of
-- older rows are frozen as they are; their CHECK keeps only the shape and
-- no longer ties them to the status. Every row inserted from now on must
-- carry the threshold snapshot (the guard rejects one without it).
--
-- Rows created before this migration (threshold snapshot NULL) are never
-- routed to approval and keep their status.
--
-- Replaces: the status CHECK, the quota CHECK, the open-slot index, the
-- request guard trigger function and the request commit check. Adds the
-- columns and the approval CHECK. The CHECKs are validated and the index
-- rebuilt over the whole request table (plan the window by its size); the
-- ACCESS EXCLUSIVE lock of the ALTERs is held until this migration commits,
-- lock_timeout bounds the wait.
--
-- ROLLBACK: once this migration has committed, deploying the previous
-- server / payer image alone does NOT restore the previous payout service:
-- the schema stays 145 (an old server would insert rows without the
-- snapshot, which the guard refuses; an old payer cannot scan rows without
-- a quota day and its quota writes are refused). Two cases:
--   * no request was created since 145: a schema revert is possible (a new
--     migration that restores the 141 status / quota CHECKs, open-key index,
--     guard and commit-check functions and drops the 145 columns), then the
--     old images;
--   * requests exist since 145 (pending_approval or without a quota day):
--     do not go back. Fix forward; if payouts must stop, turn the admin
--     switch off (no new request, no signing) and stop the payer.

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

ALTER TABLE owner_payout_requests
    ADD COLUMN IF NOT EXISTS approval_threshold_cents_at_create BIGINT,
    ADD COLUMN IF NOT EXISTS approval_decision TEXT,
    ADD COLUMN IF NOT EXISTS decided_by_admin_id BIGINT,
    ADD COLUMN IF NOT EXISTS decided_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS decision_note TEXT,
    ADD COLUMN IF NOT EXISTS notified_at TIMESTAMPTZ,
    ALTER COLUMN quota_day DROP NOT NULL,
    ALTER COLUMN quota_state DROP NOT NULL,
    ALTER COLUMN quota_state DROP DEFAULT;

ALTER TABLE owner_payout_requests
    DROP CONSTRAINT IF EXISTS owner_payout_requests_status_check,
    DROP CONSTRAINT IF EXISTS owner_payout_requests_quota_check,
    DROP CONSTRAINT IF EXISTS owner_payout_requests_approval_check,
    ADD CONSTRAINT owner_payout_requests_status_check CHECK (
        status IN ('pending_approval', 'queued', 'reserved', 'signed', 'confirming', 'review', 'paid', 'refunded', 'cancelled')
    ),
    -- Retired quota: none (rows from migration 145 on), or the frozen shape
    -- of an older row.
    ADD CONSTRAINT owner_payout_requests_quota_check CHECK (
        (quota_day IS NULL AND quota_state IS NULL AND claimed_quota_day IS NULL)
        OR (quota_day IS NOT NULL AND quota_state IS NOT NULL
            AND quota_day = (created_at AT TIME ZONE 'UTC')::date
            AND quota_state IN ('reserved', 'claimed', 'released')
            AND (quota_state <> 'claimed' OR claimed_quota_day IS NOT NULL)
            AND (quota_state <> 'reserved' OR claimed_quota_day IS NULL))
    ),
    -- Every comparison below runs only on non-NULL operands (each branch
    -- tests IS NOT NULL first), so no clause can pass by evaluating to NULL.
    ADD CONSTRAINT owner_payout_requests_approval_check CHECK (
        (approval_threshold_cents_at_create IS NULL OR approval_threshold_cents_at_create > 0)
        AND (decided_by_admin_id IS NULL OR decided_by_admin_id > 0)
        -- The audit set is all-or-nothing (the note is optional) and only on a
        -- row above its snapshot.
        AND ((approval_decision IS NULL AND decided_by_admin_id IS NULL AND decided_at IS NULL AND decision_note IS NULL)
            OR (approval_decision IS NOT NULL AND approval_decision IN ('approved', 'rejected')
                AND decided_by_admin_id IS NOT NULL AND decided_at IS NOT NULL
                AND (decision_note IS NULL OR (length(btrim(decision_note)) > 0 AND length(decision_note) <= 500))
                AND approval_threshold_cents_at_create IS NOT NULL
                AND amount_cents > approval_threshold_cents_at_create))
        -- pending_approval: above the snapshot, undecided.
        AND (status <> 'pending_approval'
            OR (approval_threshold_cents_at_create IS NOT NULL AND amount_cents > approval_threshold_cents_at_create
                AND approval_decision IS NULL))
        -- A rejection ends the request (cancelled, refunded to the owner).
        AND (approval_decision IS NULL OR approval_decision <> 'rejected' OR status = 'cancelled')
        -- Above the snapshot, queued or later needs the approval (cancelled
        -- without one = the owner cancelled while it waited).
        AND (status IN ('pending_approval', 'cancelled') OR approval_threshold_cents_at_create IS NULL
            OR amount_cents <= approval_threshold_cents_at_create OR approval_decision IS NOT DISTINCT FROM 'approved')
        AND (notified_at IS NULL OR approval_threshold_cents_at_create IS NOT NULL)
        -- Exactly two row shapes: an older row (quota, no snapshot) or a row
        -- from this migration on (snapshot, no quota).
        AND ((approval_threshold_cents_at_create IS NULL) = (quota_day IS NOT NULL))
    );

-- One open request per owner: pending_approval holds the slot too.
DROP INDEX IF EXISTS owner_payout_requests_open_key;
CREATE UNIQUE INDEX owner_payout_requests_open_key
    ON owner_payout_requests (owner_user_id)
    WHERE status IN ('pending_approval', 'queued', 'reserved', 'signed', 'confirming', 'review');

-- The request guard of migration 141 with: inserts start queued or
-- pending_approval (routed by the snapshot, strict >), carry the snapshot
-- and no quota; pending_approval → queued (approval) | cancelled (reject or
-- owner cancel); the decision columns and the notification marker are
-- written once; the snapshot, the threshold snapshot and the frozen quota
-- columns are immutable. Everything else is unchanged.
CREATE OR REPLACE FUNCTION owner_payout_request_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    entry owner_earning_entries%ROWTYPE;
    dest  owner_payout_destinations%ROWTYPE;
    chain owner_payout_chain_state%ROWTYPE;
    marked owner_payout_requests%ROWTYPE;
BEGIN
    IF TG_OP = 'DELETE' THEN
        RAISE EXCEPTION 'owner_payout_requests rows are never deleted' USING ERRCODE = 'restrict_violation';
    END IF;

    IF TG_OP = 'INSERT' THEN
        IF NEW.status IS NULL OR NEW.status NOT IN ('queued', 'pending_approval')
            OR NEW.approval_threshold_cents_at_create IS NULL
            OR NEW.quota_day IS NOT NULL OR NEW.quota_state IS NOT NULL OR NEW.claimed_quota_day IS NOT NULL
            OR NEW.approval_decision IS NOT NULL OR NEW.decided_by_admin_id IS NOT NULL OR NEW.decided_at IS NOT NULL
            OR NEW.decision_note IS NOT NULL OR NEW.notified_at IS NOT NULL
            OR NEW.refund_entry_id IS NOT NULL OR NEW.intent_version <> 0 OR NEW.claim_version <> 0
            OR NEW.payer_address IS NOT NULL OR NEW.key_version IS NOT NULL
            OR NEW.final_tx_id IS NOT NULL OR NEW.final_evidence IS NOT NULL
            OR NEW.fee_native_units IS NOT NULL OR NEW.fee_asset IS NOT NULL OR NEW.fee_usd IS NOT NULL
            OR num_nonnulls(NEW.reserved_at, NEW.signed_at, NEW.confirming_at, NEW.review_at,
                            NEW.paid_at, NEW.refunded_at, NEW.cancelled_at) <> 0 THEN
            RAISE EXCEPTION 'a payout request starts queued or pending approval with only its snapshot and its approval threshold'
                USING ERRCODE = 'check_violation';
        END IF;
        IF (NEW.status = 'pending_approval') <> (NEW.amount_cents > NEW.approval_threshold_cents_at_create) THEN
            RAISE EXCEPTION 'a payout request above its approval threshold starts pending approval, any other starts queued'
                USING ERRCODE = 'check_violation', CONSTRAINT = 'owner_payout_approval_routing';
        END IF;
        -- created_at is the database time of this transaction (read after
        -- the wallet lock), never a client value.
        IF NEW.created_at < now() OR NEW.created_at > clock_timestamp() THEN
            RAISE EXCEPTION 'payout request created_at must be the database time of its transaction' USING ERRCODE = 'check_violation';
        END IF;
        NEW.updated_at := NEW.created_at;
        SELECT * INTO entry FROM owner_earning_entries WHERE id = NEW.payout_entry_id;
        IF NOT FOUND OR entry.kind <> 'payout' OR entry.owner_user_id <> NEW.owner_user_id OR entry.amount <> -NEW.amount THEN
            RAISE EXCEPTION 'payout request must own a payout entry of the same owner and amount' USING ERRCODE = 'check_violation';
        END IF;
        -- FOR SHARE conflicts with a concurrent revocation (UPDATE).
        SELECT * INTO dest FROM owner_payout_destinations WHERE id = NEW.destination_id FOR SHARE;
        IF NOT FOUND OR dest.revoked_at IS NOT NULL OR dest.usable_at > NEW.created_at
            OR dest.token_account IS DISTINCT FROM NEW.token_account THEN
            RAISE EXCEPTION 'payout destination version is not usable' USING ERRCODE = 'check_violation';
        END IF;
        IF owner_payout_is_payer_key(NEW.network, NEW.address) THEN
            RAISE EXCEPTION 'a payer key cannot be a payout address' USING ERRCODE = 'check_violation';
        END IF;
        RETURN NEW;
    END IF;

    -- UPDATE (holds this request row)
    -- The notification marker: set once (stamped with the database clock),
    -- in any status, final included, and only on its own.
    IF OLD.notified_at IS NOT NULL AND NEW.notified_at IS DISTINCT FROM OLD.notified_at THEN
        RAISE EXCEPTION 'payout request %: the notification marker is permanent', OLD.id USING ERRCODE = 'restrict_violation';
    END IF;
    IF OLD.notified_at IS NULL AND NEW.notified_at IS NOT NULL THEN
        marked := NEW;
        marked.notified_at := NULL;
        IF marked IS DISTINCT FROM OLD THEN
            RAISE EXCEPTION 'payout request %: the notification marker is set on its own', OLD.id USING ERRCODE = 'check_violation';
        END IF;
        NEW.notified_at := clock_timestamp();
        RETURN NEW;
    END IF;
    IF OLD.status IN ('paid', 'refunded', 'cancelled') THEN
        RAISE EXCEPTION 'payout request % is final (%)', OLD.id, OLD.status USING ERRCODE = 'restrict_violation';
    END IF;
    IF (NEW.id, NEW.owner_user_id, NEW.request_id, NEW.requested_amount, NEW.destination_id, NEW.network, NEW.asset,
        NEW.asset_contract, NEW.address, NEW.token_account, NEW.amount_cents, NEW.amount_units, NEW.amount,
        NEW.quota_day, NEW.quota_state, NEW.claimed_quota_day, NEW.payout_entry_id, NEW.created_at,
        NEW.approval_threshold_cents_at_create)
        IS DISTINCT FROM
       (OLD.id, OLD.owner_user_id, OLD.request_id, OLD.requested_amount, OLD.destination_id, OLD.network, OLD.asset,
        OLD.asset_contract, OLD.address, OLD.token_account, OLD.amount_cents, OLD.amount_units, OLD.amount,
        OLD.quota_day, OLD.quota_state, OLD.claimed_quota_day, OLD.payout_entry_id, OLD.created_at,
        OLD.approval_threshold_cents_at_create) THEN
        RAISE EXCEPTION 'payout request snapshot is immutable (the daily quota is retired)' USING ERRCODE = 'restrict_violation';
    END IF;
    IF NEW.claim_version < OLD.claim_version OR NEW.intent_version < OLD.intent_version THEN
        RAISE EXCEPTION 'payout request versions only increase' USING ERRCODE = 'check_violation';
    END IF;
    IF NEW.status IS DISTINCT FROM OLD.status AND NOT (
        (OLD.status = 'pending_approval' AND NEW.status IN ('queued', 'cancelled'))
        OR (OLD.status = 'queued' AND NEW.status IN ('reserved', 'cancelled'))
        OR (OLD.status = 'reserved' AND NEW.status IN ('queued', 'signed'))
        OR (OLD.status IN ('signed', 'confirming', 'review') AND NEW.status IN ('confirming', 'review', 'paid', 'refunded'))
    ) THEN
        RAISE EXCEPTION 'payout request cannot move from % to %', OLD.status, NEW.status USING ERRCODE = 'check_violation';
    END IF;
    -- Approval decision: written once, complete, with its own transition
    -- (approved: pending_approval → queued; rejected: pending_approval →
    -- cancelled), never changed afterwards. decided_at is the database time.
    IF OLD.approval_decision IS NOT NULL THEN
        IF (NEW.approval_decision, NEW.decided_by_admin_id, NEW.decided_at, NEW.decision_note)
            IS DISTINCT FROM (OLD.approval_decision, OLD.decided_by_admin_id, OLD.decided_at, OLD.decision_note) THEN
            RAISE EXCEPTION 'payout request %: the approval decision is permanent', OLD.id USING ERRCODE = 'restrict_violation';
        END IF;
    ELSIF NEW.approval_decision IS NOT NULL OR NEW.decided_by_admin_id IS NOT NULL OR NEW.decided_at IS NOT NULL
        OR NEW.decision_note IS NOT NULL THEN
        IF NEW.approval_decision IS NULL OR NEW.decided_by_admin_id IS NULL OR OLD.status IS DISTINCT FROM 'pending_approval'
            OR NOT ((NEW.approval_decision = 'approved' AND NEW.status = 'queued')
                OR (NEW.approval_decision = 'rejected' AND NEW.status = 'cancelled')) THEN
            RAISE EXCEPTION 'payout request %: an approval decision is written once, complete, with its move out of pending_approval', OLD.id
                USING ERRCODE = 'check_violation';
        END IF;
        NEW.decided_at := clock_timestamp();
    END IF;
    IF OLD.status = 'pending_approval' AND NEW.status = 'queued' AND NEW.approval_decision IS DISTINCT FROM 'approved' THEN
        RAISE EXCEPTION 'payout request % is queued only by an approval', OLD.id USING ERRCODE = 'check_violation';
    END IF;
    -- A claim is a new claim (both versions advance) by an active payer key
    -- on an unpaused, unfrozen network; the chain state row is shared-locked
    -- so a pause (UPDATE of that row) serializes with claims.
    IF OLD.status = 'queued' AND NEW.status = 'reserved' THEN
        IF NEW.claim_version <= OLD.claim_version OR NEW.intent_version <= OLD.intent_version THEN
            RAISE EXCEPTION 'a claim advances claim_version and intent_version' USING ERRCODE = 'check_violation';
        END IF;
        SELECT * INTO chain FROM owner_payout_chain_state WHERE network = NEW.network FOR SHARE;
        IF NOT FOUND OR NOT chain.payouts_enabled OR chain.signing_paused OR chain.frozen_at IS NOT NULL THEN
            RAISE EXCEPTION 'payouts on % are disabled, paused or frozen', NEW.network USING ERRCODE = 'check_violation';
        END IF;
        IF NOT EXISTS (SELECT 1 FROM owner_payout_payer_keys
            WHERE network = NEW.network AND key_version = NEW.key_version AND public_key = NEW.payer_address AND retired_at IS NULL) THEN
            RAISE EXCEPTION 'payout claim needs the active payer key' USING ERRCODE = 'check_violation';
        END IF;
        IF owner_payout_is_payer_key(NEW.network, NEW.address) THEN
            RAISE EXCEPTION 'payout address is a payer key' USING ERRCODE = 'check_violation';
        END IF;
    END IF;
    -- Nothing is claimed before it is queued: a pending approval keeps its
    -- claim identity empty.
    IF OLD.status = 'pending_approval'
        AND (NEW.payer_address, NEW.key_version, NEW.claim_version, NEW.intent_version)
            IS DISTINCT FROM (OLD.payer_address, OLD.key_version, OLD.claim_version, OLD.intent_version) THEN
        RAISE EXCEPTION 'payout request % is not claimable while it waits for approval', OLD.id USING ERRCODE = 'check_violation';
    END IF;
    -- While reserved, the claim identity is fixed (void back to queued and
    -- claim again to change it); from signed on, the payer is part of what
    -- may be on chain.
    IF OLD.status IN ('reserved', 'signed', 'confirming', 'review') AND NEW.status <> 'queued'
        AND (NEW.payer_address, NEW.key_version, NEW.claim_version, NEW.intent_version)
            IS DISTINCT FROM (OLD.payer_address, OLD.key_version, OLD.claim_version, OLD.intent_version) THEN
        RAISE EXCEPTION 'payout request claim identity is fixed while claimed' USING ERRCODE = 'restrict_violation';
    END IF;
    -- Back to queued only before anything was signed: no attempt ever, and
    -- the claim's intent voided first.
    IF OLD.status = 'reserved' AND NEW.status = 'queued' AND EXISTS (
        SELECT 1 FROM owner_payout_intents i
        WHERE i.request_id = NEW.id AND (i.state = 'active'
            OR EXISTS (SELECT 1 FROM owner_payout_attempts a WHERE a.intent_id = i.id))) THEN
        RAISE EXCEPTION 'payout request % has an active intent or a signed attempt; it cannot return to queued', NEW.id
            USING ERRCODE = 'check_violation';
    END IF;
    -- Signed means the signed bytes of the current claim are persisted.
    IF OLD.status = 'reserved' AND NEW.status = 'signed' AND NOT EXISTS (
        SELECT 1 FROM owner_payout_intents i JOIN owner_payout_attempts a ON a.intent_id = i.id
        WHERE i.request_id = NEW.id AND i.state = 'active' AND i.intent_version = NEW.intent_version
            AND i.claim_version = NEW.claim_version) THEN
        RAISE EXCEPTION 'payout request % is signed only with a persisted attempt of its claim', NEW.id USING ERRCODE = 'check_violation';
    END IF;
    IF OLD.status = 'reserved' AND NEW.status = 'signed' THEN
        SELECT * INTO chain FROM owner_payout_chain_state WHERE network = NEW.network FOR SHARE;
        IF NOT FOUND OR NOT chain.payouts_enabled OR chain.signing_paused OR chain.frozen_at IS NOT NULL
            OR NOT EXISTS (SELECT 1 FROM owner_payout_intents i
                WHERE i.request_id = NEW.id AND i.state = 'active' AND i.chain_state_version = chain.state_version)
            OR NOT EXISTS (SELECT 1 FROM owner_payout_payer_keys
                WHERE network = NEW.network AND key_version = NEW.key_version AND public_key = NEW.payer_address AND retired_at IS NULL) THEN
            RAISE EXCEPTION 'payouts on % are paused, frozen, re-keyed or changed since the claim', NEW.network
                USING ERRCODE = 'check_violation';
        END IF;
    END IF;
    -- No money returns to the ledger (owner cancel, rejection or payer
    -- refund) while the network is frozen: after a database restore a
    -- request that looks queued may already have been paid on chain. The
    -- chain state row is shared-locked so a freeze serializes with the
    -- refund. (No row = never frozen.)
    IF NEW.status IN ('cancelled', 'refunded') AND NEW.status IS DISTINCT FROM OLD.status THEN
        SELECT * INTO chain FROM owner_payout_chain_state WHERE network = NEW.network FOR SHARE;
        IF FOUND AND chain.frozen_at IS NOT NULL THEN
            RAISE EXCEPTION 'payouts on % are frozen; no cancel or refund until reconciled', NEW.network
                USING ERRCODE = 'check_violation', CONSTRAINT = 'owner_payout_network_frozen';
        END IF;
    END IF;
    IF NEW.status = 'cancelled' AND EXISTS (
        SELECT 1 FROM owner_payout_intents i JOIN owner_payout_attempts a ON a.intent_id = i.id WHERE i.request_id = NEW.id) THEN
        RAISE EXCEPTION 'payout request % has a signed attempt; it cannot be cancelled', NEW.id USING ERRCODE = 'check_violation';
    END IF;
    IF NEW.refund_entry_id IS NOT NULL THEN
        SELECT * INTO entry FROM owner_earning_entries WHERE id = NEW.refund_entry_id;
        IF NOT FOUND OR entry.kind <> 'payout_refund' OR entry.reverses_entry_id <> NEW.payout_entry_id THEN
            RAISE EXCEPTION 'payout request refund must be the payout_refund of its payout entry' USING ERRCODE = 'check_violation';
        END IF;
    END IF;
    IF NEW.status = 'refunded' AND (
        NOT EXISTS (SELECT 1 FROM owner_payout_attempts a JOIN owner_payout_intents i ON i.id = a.intent_id WHERE i.request_id = NEW.id)
        OR EXISTS (SELECT 1 FROM owner_payout_attempts a JOIN owner_payout_intents i ON i.id = a.intent_id
            WHERE i.request_id = NEW.id AND a.state NOT IN ('failed', 'absent_proven'))) THEN
        RAISE EXCEPTION 'payout request % is refunded only when every attempt failed or is proven absent', NEW.id USING ERRCODE = 'check_violation';
    END IF;
    IF NEW.status = 'paid' AND NOT EXISTS (
        SELECT 1 FROM owner_payout_attempts a JOIN owner_payout_intents i ON i.id = a.intent_id
        WHERE i.request_id = NEW.id AND a.tx_id = NEW.final_tx_id AND a.state = 'succeeded') THEN
        RAISE EXCEPTION 'payout request % is paid only by a succeeded attempt with its final tx id', NEW.id USING ERRCODE = 'check_violation';
    END IF;
    NEW.updated_at := clock_timestamp();
    RETURN NEW;
END $$;

-- The commit check of migration 141; a pending approval has no attempt
-- either.
CREATE OR REPLACE FUNCTION owner_payout_request_commit_check() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    cur owner_payout_requests%ROWTYPE;
BEGIN
    SELECT * INTO cur FROM owner_payout_requests WHERE id = NEW.id;
    IF cur.status IN ('pending_approval', 'queued', 'reserved', 'cancelled') AND EXISTS (
        SELECT 1 FROM owner_payout_intents i JOIN owner_payout_attempts a ON a.intent_id = i.id WHERE i.request_id = cur.id) THEN
        RAISE EXCEPTION 'payout request % is % but has a signed attempt', cur.id, cur.status USING ERRCODE = 'check_violation';
    END IF;
    IF cur.status IN ('paid', 'refunded', 'cancelled') AND EXISTS (
        SELECT 1 FROM owner_payout_intents WHERE request_id = cur.id AND state = 'active') THEN
        RAISE EXCEPTION 'payout request % is % but still has an active intent', cur.id, cur.status USING ERRCODE = 'check_violation';
    END IF;
    RETURN NULL;
END $$;

-- The intent guard needs no change: an intent needs a reserved request,
-- which only a claim of a queued request produces.
