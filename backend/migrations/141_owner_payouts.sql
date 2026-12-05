-- Owner payouts (号主提现) BE-1: the whole persistence contract of the payout
-- flow. BE-1 writes only destinations, queued requests (+ their payout entry
-- and daily quota reservation) and owner cancellations; the payer (BE-2)
-- uses the intent / attempt / payer key / chain state tables below without a
-- further schema change.
--
-- Ledger (owner_earning_entries, insert-only):
--   payout        amount < 0, exactly 2 decimals, no references; owned by
--                 exactly one owner_payout_requests row (payout_entry_id,
--                 checked at commit by a deferred constraint trigger).
--   payout_refund amount > 0, reverses_entry_id = a payout entry of the same
--                 owner with the opposite amount (BEFORE INSERT trigger), at
--                 most one per payout (unique index), and at commit the
--                 request of that payout names this refund and is cancelled
--                 or refunded (deferred constraint trigger).
--   reverse       may only reference an accrue (new BEFORE INSERT check; the
--                 guarded insert already guaranteed it, so no existing row
--                 can violate it).
--   available = matured accrue/reverse + convert + payout + payout_refund.
--
-- Destinations: immutable address versions per (user, network, asset). The
-- trigger stamps created_at with the database clock and usable_at =
-- created_at + 24h; the only change allowed is revoking (once). At most one
-- unrevoked version per (user, network, asset).
--
-- Requests: an immutable snapshot (destination version, network, asset,
-- token contract, address, Solana token account, integer cents and token
-- units, ledger amount) plus the payer's state machine:
--   queued → reserved | cancelled
--   reserved → queued (claim voided before signing) | signed
--   signed | confirming | review → confirming | review | paid | refunded
--   paid, refunded, cancelled: terminal, frozen.
-- cancelled = the owner cancelled a queued request; refunded = the payer
-- proved that every attempt had no payment effect (all attempts failed or
-- absent_proven; never merely expired). Both carry exactly one payout_refund entry written in the same
-- transaction. paid requires a succeeded attempt with the final tx id.
-- At most one non-terminal (queued … review) request per owner and at most
-- one in-flight (reserved … review) request per network.
--
-- Intents: one per claim (request_id, intent_version), bound to the payer
-- key and claim version. At most one active intent per network.
--
-- EVM nonce ownership: a nonce whose intent never had an attempt (nothing
-- was ever signed, nothing left the database) is released when that intent
-- is voided, so the sender never gets an unfillable nonce hole. Once any
-- attempt exists the nonce belongs to that intent forever: the intent can
-- no longer be voided (trigger) and an attempt can only be added to an
-- active intent, so every voided intent is attempt-less; the unique index
-- (chain_id, sender, evm_nonce) WHERE state <> 'voided' therefore covers
-- every intent that ever had an attempt, in any state, terminal included.
--
-- Attempts: the full signed transaction bytes, persisted before broadcast;
-- (network, tx_id) unique; Solana attempts carry blockhash +
-- lastValidBlockHeight + context slot. Bytes and identity are immutable.
--
-- Daily quota: committed cents per UTC day (site-wide cap, all networks and
-- assets). A request reserves its amount on the UTC day of its creation;
-- a cancellation releases it in the same transaction. Invariant (payer
-- obligation, checkable by reconciliation): for every day d,
--   committed_cents(d) = Σ amount_cents of requests with quota_state <>
--   'released' and COALESCE(claimed_quota_day, quota_day) = d.
-- A claim on a later UTC day moves the amount between the two day rows
-- (locked in date order) in the claim transaction.
--
-- Payer preconditions enforced here: a claim, an intent, an attempt and
-- reserved → signed each need the owner_payout_chain_state row with
-- payouts_enabled, unpaused and unfrozen (locked FOR SHARE, so a pause or
-- the admin switch serializes with them) and the active payer key. An
-- intent records the chain state_version of its claim; reserved → signed
-- (the first attempt) requires that version unchanged. Every attempt
-- carries authorized_state_version = the version the signer read, and its
-- insert requires it to equal the current version: a signer that read v
-- before a pause / resume / key change is rejected (v is stale), while a
-- legitimate later attempt after a resume (e.g. a Solana re-sign once the
-- earlier one failed or is absent_proven) signs with the new version. An
-- intent needs an allocated, unfrozen EVM nonce; a request is signed only
-- with a persisted attempt of its current claim and never returns to
-- queued / cancelled once any attempt exists; a refund or a Solana re-sign
-- needs every earlier attempt failed or absent_proven (never merely
-- expired).
--
-- Admin switch: owner_payout_enabled (settings) is mirrored into every
-- owner_payout_chain_state.payouts_enabled in the same transaction that
-- changes it (the settings row is created with the code default 'false'
-- and locked first), and every state_version is bumped when the value
-- changes. A chain state row created later starts with payouts_enabled
-- false; the payer copies the setting into it under the settings row lock.
--
-- absent_proven: the database enforces order and shape only — the
-- evidence names an observed finalized block height strictly above the
-- attempt's lastValidBlockHeight, the finalized slot at which that height
-- was read (observed_finalized_slot), a proof_window that covers every
-- slot from the attempt's context slot through observed_finalized_slot
-- (from_slot ≤ context slot, to_slot ≥ observed_finalized_slot, so no
-- slot in between is left unchecked) and a non-empty list of non-empty
-- source names. Whether that evidence is true is the payer's verifier's
-- responsibility (BE-2), including that observed_finalized_slot really is
-- the finalized slot of observed_finalized_block_height on chain.
--
-- Payout addresses are never a payer key: a destination version and a
-- request are rejected when the address equals any payer public key of the
-- network (EVM case-insensitively, Solana base58 exactly), retired keys
-- included; the claim re-checks (a key installed after a request was
-- created). Payer key rows are permanent: no delete, no change of network,
-- version or public key; retirement is a one-way state change.
--
-- Consistency at commit (deferred constraint triggers): an attempt's
-- request is signed / confirming / review / paid / refunded; a paid,
-- refunded or cancelled request has no active intent left.
--
-- Lock order (every writer): owner_earning_wallets row → request row →
-- intent row → owner_payout_chain_state row → owner_payout_evm_senders row
-- → owner_payout_daily_quota rows (ascending date). A path that updates an
-- intent locks its request first (SELECT ... FOR UPDATE); the guard
-- triggers re-lock the request as a backstop. A pause / resume / key change
-- updates only the chain state row.
--
-- Gas budget (payer obligation): the per-network budget reservation is
-- derived, under the chain state row lock, from max_fee_native_units of
-- the attempts not known to be final (signed, broadcast, expired); an
-- attempt whose outcome is unknown keeps its reservation; the actual fee
-- (fee_native_units) replaces it once final. max_fee_native_units is
-- derived by the payer from the actual signed bytes (EVM gasLimit ×
-- maxFeePerGas; Solana signatures × base fee + compute limit × price).
-- The database keeps the true on-chain fee and never rejects it; a final
-- attempt whose fee exceeds max_fee_native_units makes the payer freeze
-- that chain and alert.
--
-- Database restore (operations rule): after any database restore, freeze
-- every chain state row (create it frozen if missing) before starting the
-- gateway or the payer; unfreeze only after reconciliation matches the
-- chain. While a network is frozen the guard rejects every cancel and
-- refund on it (OWNER_PAYOUT_NETWORK_FROZEN), besides claims and signing.
--
-- Settings rows are not seeded: defaults live in code
-- (service.ParseOwnerPayoutSettings).
--
-- ROLLBACK CONSTRAINT: once a payout row exists, never roll the server back
-- below this version (an old binary computes available without payouts and
-- would let the owner convert the money a second time).
--
-- Locks: owner_earning_entries gets its three CHECKs replaced in one ALTER
-- (one validation scan of a small table) and one partial unique index. The
-- ACCESS EXCLUSIVE lock is held until this migration commits (the rest is
-- new tables / functions, sub-second); while it waits for the lock (≤ 5 s,
-- then the migration fails and the new instance does not start), billing
-- inserts queue behind it. Run it when no long transaction holds the
-- table.
--
-- Precheck on production (read-only):
--   SELECT count(*), count(*) FILTER (WHERE kind NOT IN ('accrue','reverse','convert'))
--     FROM owner_earning_entries;          -- small; second count = 0
--   SELECT count(*) FROM owner_earning_entries r JOIN owner_earning_entries a
--     ON a.id = r.reverses_entry_id WHERE r.kind = 'reverse' AND a.kind <> 'accrue';  -- 0

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

-- ---------------------------------------------------------------- ledger --

ALTER TABLE owner_earning_entries
    DROP CONSTRAINT IF EXISTS owner_earning_entries_kind_check,
    DROP CONSTRAINT IF EXISTS owner_earning_entries_sign_check,
    DROP CONSTRAINT IF EXISTS owner_earning_entries_shape_check,
    ADD CONSTRAINT owner_earning_entries_kind_check
        CHECK (kind IN ('accrue', 'reverse', 'convert', 'payout', 'payout_refund')),
    ADD CONSTRAINT owner_earning_entries_sign_check CHECK (
        amount <> 'NaN'
        AND ((kind IN ('accrue', 'payout_refund') AND amount > 0)
            OR (kind IN ('reverse', 'convert', 'payout') AND amount < 0))
    ),
    ADD CONSTRAINT owner_earning_entries_shape_check CHECK (
        (kind = 'accrue' AND settlement_event_id IS NOT NULL AND reverses_entry_id IS NULL
            AND available_at IS NOT NULL AND convert_request_id IS NULL)
        OR (kind = 'reverse' AND reverses_entry_id IS NOT NULL
            AND available_at IS NOT NULL AND convert_request_id IS NULL)
        OR (kind = 'convert' AND convert_request_id IS NOT NULL AND settlement_event_id IS NULL
            AND reverses_entry_id IS NULL AND available_at IS NULL)
        OR (kind = 'payout' AND settlement_event_id IS NULL AND reverses_entry_id IS NULL
            AND available_at IS NULL AND convert_request_id IS NULL AND amount = round(amount, 2))
        OR (kind = 'payout_refund' AND reverses_entry_id IS NOT NULL AND settlement_event_id IS NULL
            AND available_at IS NULL AND convert_request_id IS NULL AND amount = round(amount, 2))
    );

CREATE UNIQUE INDEX IF NOT EXISTS owner_earning_entries_payout_refund_key
    ON owner_earning_entries (reverses_entry_id) WHERE kind = 'payout_refund';

-- --------------------------------------------------------- destinations --

CREATE TABLE IF NOT EXISTS owner_payout_destinations (
    id            BIGSERIAL PRIMARY KEY,
    user_id       BIGINT NOT NULL,
    network       TEXT NOT NULL,
    asset         TEXT NOT NULL,
    address       TEXT NOT NULL,
    -- Solana: the canonical associated token account (owner + mint +
    -- classic Token Program) verified when the version was created.
    token_account TEXT,
    created_at    TIMESTAMPTZ NOT NULL,
    usable_at     TIMESTAMPTZ NOT NULL,
    revoked_at    TIMESTAMPTZ,
    CONSTRAINT owner_payout_destinations_asset_check
        CHECK (network IN ('arbitrum-one', 'solana-mainnet') AND asset IN ('USDC', 'USDT')),
    CONSTRAINT owner_payout_destinations_address_check CHECK (
        (network = 'arbitrum-one' AND address ~ '^0x[0-9a-fA-F]{40}$' AND token_account IS NULL)
        OR (network = 'solana-mainnet' AND address ~ '^[1-9A-HJ-NP-Za-km-z]{32,44}$'
            AND token_account IS NOT NULL AND token_account ~ '^[1-9A-HJ-NP-Za-km-z]{32,44}$')
    ),
    CONSTRAINT owner_payout_destinations_cooldown_check CHECK (usable_at = created_at + INTERVAL '24 hours'),
    CONSTRAINT owner_payout_destinations_revoked_check CHECK (revoked_at IS NULL OR revoked_at >= created_at),
    CONSTRAINT owner_payout_destinations_snapshot_key UNIQUE (id, user_id, network, asset, address)
);

CREATE UNIQUE INDEX IF NOT EXISTS owner_payout_destinations_current_key
    ON owner_payout_destinations (user_id, network, asset) WHERE revoked_at IS NULL;
CREATE INDEX IF NOT EXISTS owner_payout_destinations_user_idx
    ON owner_payout_destinations (user_id, id);

CREATE OR REPLACE FUNCTION owner_payout_destination_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        RAISE EXCEPTION 'owner_payout_destinations rows are never deleted' USING ERRCODE = 'restrict_violation';
    END IF;
    IF TG_OP = 'INSERT' THEN
        IF NEW.revoked_at IS NOT NULL THEN
            RAISE EXCEPTION 'a new destination version cannot be revoked' USING ERRCODE = 'check_violation';
        END IF;
        IF owner_payout_is_payer_key(NEW.network, NEW.address) THEN
            RAISE EXCEPTION 'a payer key cannot be a payout address' USING ERRCODE = 'check_violation';
        END IF;
        NEW.created_at := clock_timestamp();
        NEW.usable_at := NEW.created_at + INTERVAL '24 hours';
        RETURN NEW;
    END IF;
    -- UPDATE: only revoking, once.
    IF OLD.revoked_at IS NOT NULL OR NEW.revoked_at IS NULL
        OR (NEW.id, NEW.user_id, NEW.network, NEW.asset, NEW.address, NEW.token_account, NEW.created_at, NEW.usable_at)
            IS DISTINCT FROM
           (OLD.id, OLD.user_id, OLD.network, OLD.asset, OLD.address, OLD.token_account, OLD.created_at, OLD.usable_at) THEN
        RAISE EXCEPTION 'owner_payout_destinations rows are immutable except a single revocation' USING ERRCODE = 'restrict_violation';
    END IF;
    NEW.revoked_at := clock_timestamp();
    RETURN NEW;
END $$;

DROP TRIGGER IF EXISTS owner_payout_destinations_guard ON owner_payout_destinations;
CREATE TRIGGER owner_payout_destinations_guard
    BEFORE INSERT OR UPDATE OR DELETE ON owner_payout_destinations
    FOR EACH ROW EXECUTE FUNCTION owner_payout_destination_guard();

-- ------------------------------------------------- payer keys / chains --

-- Payer (hot wallet) public keys, one row per (network, key version);
-- written by BE-2 when a key is installed or rotated. Never a private key.
CREATE TABLE IF NOT EXISTS owner_payout_payer_keys (
    network     TEXT NOT NULL,
    key_version INTEGER NOT NULL,
    public_key  TEXT NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    retired_at  TIMESTAMPTZ,
    PRIMARY KEY (network, key_version),
    CONSTRAINT owner_payout_payer_keys_check CHECK (
        key_version > 0
        AND ((network = 'arbitrum-one' AND public_key ~ '^0x[0-9a-f]{40}$')
            OR (network = 'solana-mainnet' AND public_key ~ '^[1-9A-HJ-NP-Za-km-z]{32,44}$'))
    ),
    CONSTRAINT owner_payout_payer_keys_snapshot_key UNIQUE (network, key_version, public_key)
);
CREATE UNIQUE INDEX IF NOT EXISTS owner_payout_payer_keys_active_key
    ON owner_payout_payer_keys (network) WHERE retired_at IS NULL;

-- An address is a payer key of the network: EVM hex case-insensitively,
-- Solana base58 exactly. Retired keys included.
CREATE OR REPLACE FUNCTION owner_payout_is_payer_key(p_network TEXT, p_address TEXT) RETURNS boolean
LANGUAGE sql STABLE AS $$
    SELECT EXISTS (SELECT 1 FROM owner_payout_payer_keys k
        WHERE k.network = p_network
          AND CASE WHEN p_network = 'arbitrum-one' THEN lower(k.public_key) = lower(p_address)
                   ELSE k.public_key = p_address END)
$$;

CREATE OR REPLACE FUNCTION owner_payout_payer_key_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        RAISE EXCEPTION 'owner_payout_payer_keys rows are permanent' USING ERRCODE = 'restrict_violation';
    END IF;
    IF (NEW.network, NEW.key_version, NEW.public_key, NEW.created_at)
            IS DISTINCT FROM (OLD.network, OLD.key_version, OLD.public_key, OLD.created_at)
        OR (OLD.retired_at IS NOT NULL AND NEW.retired_at IS DISTINCT FROM OLD.retired_at) THEN
        RAISE EXCEPTION 'a payer key only changes by being retired, once' USING ERRCODE = 'restrict_violation';
    END IF;
    RETURN NEW;
END $$;

DROP TRIGGER IF EXISTS owner_payout_payer_keys_guard ON owner_payout_payer_keys;
CREATE TRIGGER owner_payout_payer_keys_guard
    BEFORE UPDATE OR DELETE ON owner_payout_payer_keys
    FOR EACH ROW EXECUTE FUNCTION owner_payout_payer_key_guard();

-- Per-network payer control: pause and recovery freeze, serialized by
-- state_version (BE-2 bumps it on every pause / resume / key change and
-- checks it before signing and before broadcasting). No row = paused.
CREATE TABLE IF NOT EXISTS owner_payout_chain_state (
    network        TEXT PRIMARY KEY,
    signing_paused BOOLEAN NOT NULL DEFAULT TRUE,
    -- Mirror of the owner_payout_enabled setting (see the header).
    payouts_enabled BOOLEAN NOT NULL DEFAULT FALSE,
    state_version  BIGINT NOT NULL DEFAULT 0,
    frozen_at      TIMESTAMPTZ,
    frozen_reason  TEXT,
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    CONSTRAINT owner_payout_chain_state_check CHECK (
        network IN ('arbitrum-one', 'solana-mainnet') AND state_version >= 0
        AND (frozen_reason IS NULL OR length(frozen_reason) <= 500)
    )
);

-- EVM nonce allocation, serialized per (chain_id, sender) on this row.
-- frozen_at: a nonce was consumed by a transaction this ledger does not
-- know; the payer stops for this sender until a human resolves it.
CREATE TABLE IF NOT EXISTS owner_payout_evm_senders (
    chain_id      BIGINT NOT NULL,
    sender        TEXT NOT NULL,
    next_nonce    BIGINT NOT NULL,
    frozen_at     TIMESTAMPTZ,
    frozen_reason TEXT,
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (chain_id, sender),
    CONSTRAINT owner_payout_evm_senders_check CHECK (
        chain_id = 42161 AND sender ~ '^0x[0-9a-f]{40}$' AND next_nonce >= 0
        AND (frozen_reason IS NULL OR length(frozen_reason) <= 500)
    )
);

-- ------------------------------------------------------------- quota --

CREATE TABLE IF NOT EXISTS owner_payout_daily_quota (
    day             DATE PRIMARY KEY,
    committed_cents BIGINT NOT NULL DEFAULT 0,
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    CONSTRAINT owner_payout_daily_quota_check CHECK (committed_cents >= 0)
);

-- ---------------------------------------------------------- requests --

CREATE TABLE IF NOT EXISTS owner_payout_requests (
    id                BIGSERIAL PRIMARY KEY,
    owner_user_id     BIGINT NOT NULL,
    -- Idempotency: (owner, request_id) + the normalized payload (network,
    -- asset, requested_amount = 'all' or the typed cents).
    request_id        TEXT NOT NULL,
    requested_amount  TEXT NOT NULL,
    destination_id    BIGINT NOT NULL,
    network           TEXT NOT NULL,
    asset             TEXT NOT NULL,
    asset_contract    TEXT NOT NULL,
    address           TEXT NOT NULL,
    token_account     TEXT,
    amount_cents      BIGINT NOT NULL,
    amount_units      BIGINT NOT NULL,
    amount            NUMERIC(20,10) NOT NULL,
    status            TEXT NOT NULL DEFAULT 'queued',
    intent_version    INTEGER NOT NULL DEFAULT 0,
    claim_version     BIGINT NOT NULL DEFAULT 0,
    payer_address     TEXT,
    key_version       INTEGER,
    quota_day         DATE NOT NULL,
    quota_state       TEXT NOT NULL DEFAULT 'reserved',
    claimed_quota_day DATE,
    payout_entry_id   BIGINT NOT NULL REFERENCES owner_earning_entries(id),
    refund_entry_id   BIGINT REFERENCES owner_earning_entries(id),
    final_tx_id       TEXT,
    final_evidence    JSONB,
    fee_native_units  NUMERIC(78,0),
    fee_asset         TEXT,
    fee_usd           NUMERIC(20,10),
    status_reason     TEXT,
    created_at        TIMESTAMPTZ NOT NULL,
    updated_at        TIMESTAMPTZ NOT NULL,
    reserved_at       TIMESTAMPTZ,
    signed_at         TIMESTAMPTZ,
    confirming_at     TIMESTAMPTZ,
    review_at         TIMESTAMPTZ,
    paid_at           TIMESTAMPTZ,
    refunded_at       TIMESTAMPTZ,
    cancelled_at      TIMESTAMPTZ,
    CONSTRAINT owner_payout_requests_request_key UNIQUE (owner_user_id, request_id),
    CONSTRAINT owner_payout_requests_payout_entry_key UNIQUE (payout_entry_id),
    CONSTRAINT owner_payout_requests_refund_entry_key UNIQUE (refund_entry_id),
    CONSTRAINT owner_payout_requests_network_key UNIQUE (id, network),
    CONSTRAINT owner_payout_requests_destination_fk FOREIGN KEY (destination_id, owner_user_id, network, asset, address)
        REFERENCES owner_payout_destinations (id, user_id, network, asset, address),
    CONSTRAINT owner_payout_requests_payer_fk FOREIGN KEY (network, key_version, payer_address)
        REFERENCES owner_payout_payer_keys (network, key_version, public_key),
    CONSTRAINT owner_payout_requests_request_id_check
        CHECK (request_id ~ '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$'),
    CONSTRAINT owner_payout_requests_requested_amount_check
        CHECK (requested_amount = 'all' OR requested_amount = amount_cents::text),
    CONSTRAINT owner_payout_requests_asset_check CHECK (
        (network = 'arbitrum-one' AND asset = 'USDC' AND asset_contract = '0xaf88d065e77c8cc2239327c5edb3a432268e5831' AND token_account IS NULL)
        OR (network = 'arbitrum-one' AND asset = 'USDT' AND asset_contract = '0xfd086bc7cd5c481dcc9c85ebe478a1c0b69fcbb9' AND token_account IS NULL)
        OR (network = 'solana-mainnet' AND asset = 'USDC' AND asset_contract = 'EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v' AND token_account IS NOT NULL)
        OR (network = 'solana-mainnet' AND asset = 'USDT' AND asset_contract = 'Es9vMFrzaCERmJfrF4H2FYD4KCoNkY11McCe8BenwNYB' AND token_account IS NOT NULL)
    ),
    CONSTRAINT owner_payout_requests_amount_check CHECK (
        amount_cents > 0 AND amount_cents <= 100000000
        AND amount_units = amount_cents * 10000
        AND amount * 100 = amount_cents
    ),
    CONSTRAINT owner_payout_requests_status_check CHECK (
        status IN ('queued', 'reserved', 'signed', 'confirming', 'review', 'paid', 'refunded', 'cancelled')
    ),
    CONSTRAINT owner_payout_requests_version_check CHECK (
        intent_version >= 0 AND claim_version >= 0 AND (key_version IS NULL OR key_version > 0)
    ),
    CONSTRAINT owner_payout_requests_quota_check CHECK (
        quota_day = (created_at AT TIME ZONE 'UTC')::date
        AND quota_state IN ('reserved', 'claimed', 'released')
        AND (quota_state <> 'claimed' OR claimed_quota_day IS NOT NULL)
        AND (quota_state <> 'reserved' OR claimed_quota_day IS NULL)
        AND (status NOT IN ('queued', 'reserved') OR quota_state IN ('reserved', 'claimed'))
        AND (status NOT IN ('signed', 'confirming', 'review', 'paid') OR quota_state = 'claimed')
        AND (status NOT IN ('cancelled', 'refunded') OR quota_state = 'released')
    ),
    CONSTRAINT owner_payout_requests_refund_check CHECK ((status IN ('cancelled', 'refunded')) = (refund_entry_id IS NOT NULL)),
    CONSTRAINT owner_payout_requests_payer_check CHECK (
        (payer_address IS NULL) = (key_version IS NULL)
        AND (status NOT IN ('reserved', 'signed', 'confirming', 'review', 'paid') OR payer_address IS NOT NULL)
    ),
    CONSTRAINT owner_payout_requests_terminal_check CHECK (
        (status <> 'paid' OR (final_tx_id IS NOT NULL AND final_evidence IS NOT NULL AND paid_at IS NOT NULL
            AND fee_native_units IS NOT NULL AND fee_asset IS NOT NULL))
        AND (final_evidence IS NULL OR jsonb_typeof(final_evidence) = 'object')
        AND (status <> 'cancelled' OR cancelled_at IS NOT NULL)
        AND (status <> 'refunded' OR refunded_at IS NOT NULL)
    ),
    CONSTRAINT owner_payout_requests_fee_check CHECK (
        (fee_native_units IS NULL OR (fee_native_units <> 'NaN' AND fee_native_units >= 0))
        AND (fee_usd IS NULL OR (fee_usd <> 'NaN' AND fee_usd >= 0))
        AND (fee_asset IS NULL OR fee_asset IN ('ETH', 'SOL'))
    ),
    CONSTRAINT owner_payout_requests_reason_check CHECK (status_reason IS NULL OR length(status_reason) <= 500)
);

CREATE UNIQUE INDEX IF NOT EXISTS owner_payout_requests_open_key
    ON owner_payout_requests (owner_user_id) WHERE status IN ('queued', 'reserved', 'signed', 'confirming', 'review');
CREATE UNIQUE INDEX IF NOT EXISTS owner_payout_requests_inflight_key
    ON owner_payout_requests (network) WHERE status IN ('reserved', 'signed', 'confirming', 'review');
CREATE INDEX IF NOT EXISTS owner_payout_requests_owner_idx ON owner_payout_requests (owner_user_id, id);
CREATE INDEX IF NOT EXISTS owner_payout_requests_status_idx ON owner_payout_requests (status, id);

-- --------------------------------------------------- intents / attempts --

CREATE TABLE IF NOT EXISTS owner_payout_intents (
    id             BIGSERIAL PRIMARY KEY,
    request_id     BIGINT NOT NULL,
    network        TEXT NOT NULL,
    intent_version INTEGER NOT NULL,
    claim_version  BIGINT NOT NULL,
    sender         TEXT NOT NULL,
    key_version    INTEGER NOT NULL,
    chain_id       BIGINT,
    evm_nonce      BIGINT,
    -- owner_payout_chain_state.state_version observed (under FOR SHARE)
    -- when the intent was created; pause / resume / key changes bump it.
    chain_state_version BIGINT NOT NULL,
    state          TEXT NOT NULL DEFAULT 'active',
    created_at     TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    closed_at      TIMESTAMPTZ,
    CONSTRAINT owner_payout_intents_request_fk FOREIGN KEY (request_id, network)
        REFERENCES owner_payout_requests (id, network),
    CONSTRAINT owner_payout_intents_payer_fk FOREIGN KEY (network, key_version, sender)
        REFERENCES owner_payout_payer_keys (network, key_version, public_key),
    CONSTRAINT owner_payout_intents_network_key UNIQUE (id, network),
    CONSTRAINT owner_payout_intents_version_key UNIQUE (request_id, intent_version),
    CONSTRAINT owner_payout_intents_state_check CHECK (
        state IN ('active', 'voided', 'closed') AND (state = 'active') = (closed_at IS NULL)
    ),
    CONSTRAINT owner_payout_intents_shape_check CHECK (
        intent_version > 0 AND claim_version >= 0 AND key_version > 0
        AND ((network = 'arbitrum-one' AND chain_id IS NOT NULL AND chain_id = 42161
                AND evm_nonce IS NOT NULL AND evm_nonce >= 0)
            OR (network = 'solana-mainnet' AND chain_id IS NULL AND evm_nonce IS NULL))
    )
);

CREATE UNIQUE INDEX IF NOT EXISTS owner_payout_intents_evm_nonce_key
    ON owner_payout_intents (chain_id, sender, evm_nonce) WHERE evm_nonce IS NOT NULL AND state <> 'voided';
CREATE UNIQUE INDEX IF NOT EXISTS owner_payout_intents_active_network_key
    ON owner_payout_intents (network) WHERE state = 'active';
CREATE UNIQUE INDEX IF NOT EXISTS owner_payout_intents_active_request_key
    ON owner_payout_intents (request_id) WHERE state = 'active';

-- Shape and order of absent_proven evidence (truth is the payer's
-- verifier's job): observed_finalized_block_height > lastValidBlockHeight;
-- observed_finalized_slot (the finalized slot that height was read at) ≥
-- context slot; proof_window covers [context slot, observed_finalized_slot]
-- (from_slot ≤ context slot, to_slot ≥ observed_finalized_slot); sources a
-- non-empty array of non-empty strings. Checks run in order so a bad value
-- is a false, never a cast error.
CREATE OR REPLACE FUNCTION owner_payout_absent_evidence_ok(ev JSONB, last_valid BIGINT, context_slot BIGINT) RETURNS boolean
LANGUAGE plpgsql IMMUTABLE AS $$
DECLARE
    obs  TEXT;
    oslt TEXT;
    frm  TEXT;
    til  TEXT;
    src  JSONB;
    el   JSONB;
BEGIN
    -- Every test below is written so that a missing key (SQL NULL) fails:
    -- IS NULL first, then COALESCE'd comparisons.
    IF ev IS NULL OR last_valid IS NULL OR context_slot IS NULL OR jsonb_typeof(ev) IS DISTINCT FROM 'object' THEN
        RETURN FALSE;
    END IF;
    IF COALESCE(jsonb_typeof(ev -> 'observed_finalized_block_height'), '') NOT IN ('number', 'string') THEN
        RETURN FALSE;
    END IF;
    obs := ev ->> 'observed_finalized_block_height';
    IF obs IS NULL OR obs !~ '^[0-9]{1,18}$' OR obs::numeric <= last_valid THEN
        RETURN FALSE;
    END IF;
    IF COALESCE(jsonb_typeof(ev -> 'observed_finalized_slot'), '') NOT IN ('number', 'string') THEN
        RETURN FALSE;
    END IF;
    oslt := ev ->> 'observed_finalized_slot';
    IF oslt IS NULL OR oslt !~ '^[0-9]{1,18}$' OR oslt::numeric < context_slot THEN
        RETURN FALSE;
    END IF;
    IF jsonb_typeof(ev -> 'proof_window') IS DISTINCT FROM 'object'
        OR COALESCE(jsonb_typeof(ev -> 'proof_window' -> 'from_slot'), '') NOT IN ('number', 'string')
        OR COALESCE(jsonb_typeof(ev -> 'proof_window' -> 'to_slot'), '') NOT IN ('number', 'string') THEN
        RETURN FALSE;
    END IF;
    frm := ev -> 'proof_window' ->> 'from_slot';
    til := ev -> 'proof_window' ->> 'to_slot';
    IF frm IS NULL OR til IS NULL OR frm !~ '^[0-9]{1,18}$' OR til !~ '^[0-9]{1,18}$' THEN
        RETURN FALSE;
    END IF;
    -- The window covers every slot from the attempt's context slot through
    -- the slot the finalized height was observed at: no gap at either end.
    IF frm::numeric > til::numeric OR frm::numeric > context_slot OR til::numeric < oslt::numeric THEN
        RETURN FALSE;
    END IF;
    src := ev -> 'sources';
    IF jsonb_typeof(src) IS DISTINCT FROM 'array' OR jsonb_array_length(src) = 0 THEN
        RETURN FALSE;
    END IF;
    FOR el IN SELECT value FROM jsonb_array_elements(src) LOOP
        IF jsonb_typeof(el) IS DISTINCT FROM 'string' OR COALESCE(length(el #>> '{}'), 0) = 0 THEN
            RETURN FALSE;
        END IF;
    END LOOP;
    RETURN TRUE;
END $$;

CREATE TABLE IF NOT EXISTS owner_payout_attempts (
    id                             BIGSERIAL PRIMARY KEY,
    intent_id                      BIGINT NOT NULL,
    network                        TEXT NOT NULL,
    -- EVM: lowercase 0x tx hash; Solana: the first signature (base58).
    tx_id                          TEXT NOT NULL,
    signed_tx                      BYTEA NOT NULL,
    solana_blockhash               TEXT,
    solana_last_valid_block_height BIGINT,
    solana_context_slot            BIGINT,
    -- signed: persisted, may already be broadcast.
    -- broadcast: sent at least once.
    -- succeeded / failed: final on chain (failed = landed with an error, no
    --   transfer, fee paid).
    -- expired (Solana only, NOT final, unlocks nothing): finalized block
    --   height > lastValidBlockHeight and the signature is not found. That
    --   proves the transaction can no longer land; it does not prove it
    --   never landed. The request stays in review, the quota stays held, no
    --   refund and no new attempt. It may still become succeeded / failed /
    --   absent_proven.
    -- absent_proven (Solana only, final): positive evidence that the
    --   signature never landed (outcome_evidence carries
    --   observed_finalized_block_height / _slot, a proof_window covering
    --   the context slot through that slot, and sources; see the header).
    --   Only failed or absent_proven unlock a refund or a Solana re-sign.
    state                          TEXT NOT NULL DEFAULT 'signed',
    broadcast_count                INTEGER NOT NULL DEFAULT 0,
    first_broadcast_at             TIMESTAMPTZ,
    last_broadcast_at              TIMESTAMPTZ,
    outcome_evidence               JSONB,
    fee_native_units               NUMERIC(78,0),
    -- The most this transaction can cost in native units (EVM gasLimit ×
    -- maxFeePerGas; Solana base + priority fee), known when it is signed:
    -- the payer's gas budget reservation (see the header).
    max_fee_native_units           NUMERIC(78,0) NOT NULL,
    -- The chain state_version the signer read; must be current at insert.
    authorized_state_version       BIGINT NOT NULL,
    finalized_at                   TIMESTAMPTZ,
    created_at                     TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    updated_at                     TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    CONSTRAINT owner_payout_attempts_intent_fk FOREIGN KEY (intent_id, network)
        REFERENCES owner_payout_intents (id, network),
    CONSTRAINT owner_payout_attempts_tx_key UNIQUE (network, tx_id),
    CONSTRAINT owner_payout_attempts_state_check CHECK (
        state IN ('signed', 'broadcast', 'succeeded', 'failed', 'expired', 'absent_proven')
        AND (state IN ('succeeded', 'failed', 'expired', 'absent_proven')) = (finalized_at IS NOT NULL AND outcome_evidence IS NOT NULL)
        AND (outcome_evidence IS NULL OR jsonb_typeof(outcome_evidence) = 'object')
        AND (state <> 'absent_proven' OR owner_payout_absent_evidence_ok(outcome_evidence,
            solana_last_valid_block_height, solana_context_slot))
        AND max_fee_native_units <> 'NaN' AND max_fee_native_units >= 0
        -- A transaction that landed (succeeded or failed) paid a fee.
        AND (state NOT IN ('succeeded', 'failed') OR fee_native_units IS NOT NULL)
        AND broadcast_count >= 0
        AND (fee_native_units IS NULL OR (fee_native_units <> 'NaN' AND fee_native_units >= 0))
    ),
    CONSTRAINT owner_payout_attempts_shape_check CHECK (
        octet_length(signed_tx) BETWEEN 1 AND 65535
        AND ((network = 'arbitrum-one' AND tx_id ~ '^0x[0-9a-f]{64}$' AND state NOT IN ('expired', 'absent_proven')
                AND solana_blockhash IS NULL AND solana_last_valid_block_height IS NULL AND solana_context_slot IS NULL)
            OR (network = 'solana-mainnet' AND tx_id ~ '^[1-9A-HJ-NP-Za-km-z]{64,88}$'
                AND solana_blockhash IS NOT NULL AND solana_blockhash ~ '^[1-9A-HJ-NP-Za-km-z]{32,44}$'
                AND solana_last_valid_block_height IS NOT NULL AND solana_last_valid_block_height >= 0
                AND solana_context_slot IS NOT NULL AND solana_context_slot >= 0))
    )
);
CREATE INDEX IF NOT EXISTS owner_payout_attempts_intent_idx ON owner_payout_attempts (intent_id);

-- ------------------------------------------------------------ guards --
--
-- Serialization: every cross-table check of the payer state (attempt
-- insert, intent void / close / insert, request status change) runs while
-- holding the request row (FOR UPDATE, or the UPDATE's own row lock), so
-- two replicas can never both see "no attempt yet" / "intent still active"
-- and commit contradicting rows. Lock order: request row → intent row.

CREATE OR REPLACE FUNCTION owner_payout_request_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    entry owner_earning_entries%ROWTYPE;
    dest  owner_payout_destinations%ROWTYPE;
    chain owner_payout_chain_state%ROWTYPE;
BEGIN
    IF TG_OP = 'DELETE' THEN
        RAISE EXCEPTION 'owner_payout_requests rows are never deleted' USING ERRCODE = 'restrict_violation';
    END IF;

    IF TG_OP = 'INSERT' THEN
        IF NEW.status <> 'queued' OR NEW.quota_state <> 'reserved' OR NEW.claimed_quota_day IS NOT NULL
            OR NEW.refund_entry_id IS NOT NULL OR NEW.intent_version <> 0 OR NEW.claim_version <> 0
            OR NEW.payer_address IS NOT NULL OR NEW.key_version IS NOT NULL
            OR NEW.final_tx_id IS NOT NULL OR NEW.final_evidence IS NOT NULL
            OR NEW.fee_native_units IS NOT NULL OR NEW.fee_asset IS NOT NULL OR NEW.fee_usd IS NOT NULL
            OR num_nonnulls(NEW.reserved_at, NEW.signed_at, NEW.confirming_at, NEW.review_at,
                            NEW.paid_at, NEW.refunded_at, NEW.cancelled_at) <> 0 THEN
            RAISE EXCEPTION 'a payout request starts queued with only its snapshot' USING ERRCODE = 'check_violation';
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
    IF OLD.status IN ('paid', 'refunded', 'cancelled') THEN
        RAISE EXCEPTION 'payout request % is final (%)', OLD.id, OLD.status USING ERRCODE = 'restrict_violation';
    END IF;
    IF (NEW.id, NEW.owner_user_id, NEW.request_id, NEW.requested_amount, NEW.destination_id, NEW.network, NEW.asset,
        NEW.asset_contract, NEW.address, NEW.token_account, NEW.amount_cents, NEW.amount_units, NEW.amount,
        NEW.quota_day, NEW.payout_entry_id, NEW.created_at)
        IS DISTINCT FROM
       (OLD.id, OLD.owner_user_id, OLD.request_id, OLD.requested_amount, OLD.destination_id, OLD.network, OLD.asset,
        OLD.asset_contract, OLD.address, OLD.token_account, OLD.amount_cents, OLD.amount_units, OLD.amount,
        OLD.quota_day, OLD.payout_entry_id, OLD.created_at) THEN
        RAISE EXCEPTION 'payout request snapshot is immutable' USING ERRCODE = 'restrict_violation';
    END IF;
    IF NEW.claim_version < OLD.claim_version OR NEW.intent_version < OLD.intent_version THEN
        RAISE EXCEPTION 'payout request versions only increase' USING ERRCODE = 'check_violation';
    END IF;
    IF NEW.status IS DISTINCT FROM OLD.status AND NOT (
        (OLD.status = 'queued' AND NEW.status IN ('reserved', 'cancelled'))
        OR (OLD.status = 'reserved' AND NEW.status IN ('queued', 'signed'))
        OR (OLD.status IN ('signed', 'confirming', 'review') AND NEW.status IN ('confirming', 'review', 'paid', 'refunded'))
    ) THEN
        RAISE EXCEPTION 'payout request cannot move from % to %', OLD.status, NEW.status USING ERRCODE = 'check_violation';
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
    -- No money returns to the ledger (owner cancel or payer refund) while
    -- the network is frozen: after a database restore a request that looks
    -- queued may already have been paid on chain. The chain state row is
    -- shared-locked so a freeze serializes with the refund. (No row = never
    -- frozen; BE-1 creates none.)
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

DROP TRIGGER IF EXISTS owner_payout_requests_guard ON owner_payout_requests;
CREATE TRIGGER owner_payout_requests_guard
    BEFORE INSERT OR UPDATE OR DELETE ON owner_payout_requests
    FOR EACH ROW EXECUTE FUNCTION owner_payout_request_guard();

CREATE OR REPLACE FUNCTION owner_payout_intent_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    req   owner_payout_requests%ROWTYPE;
    chain owner_payout_chain_state%ROWTYPE;
BEGIN
    IF TG_OP = 'DELETE' THEN
        RAISE EXCEPTION 'owner_payout_intents rows are never deleted' USING ERRCODE = 'restrict_violation';
    END IF;
    IF TG_OP = 'INSERT' THEN
        SELECT * INTO req FROM owner_payout_requests WHERE id = NEW.request_id FOR UPDATE;
        IF NEW.state <> 'active' OR NOT FOUND OR req.status <> 'reserved'
            OR req.intent_version <> NEW.intent_version OR req.claim_version <> NEW.claim_version
            OR req.payer_address IS DISTINCT FROM NEW.sender OR req.key_version IS DISTINCT FROM NEW.key_version THEN
            RAISE EXCEPTION 'payout intent must match the reserved claim of its request' USING ERRCODE = 'check_violation';
        END IF;
        -- One intent with signed bytes per request: a new intent only
        -- follows voided intents (which never had an attempt).
        IF EXISTS (SELECT 1 FROM owner_payout_intents WHERE request_id = NEW.request_id AND state <> 'voided') THEN
            RAISE EXCEPTION 'payout request % already has a live intent', NEW.request_id USING ERRCODE = 'check_violation';
        END IF;
        SELECT * INTO chain FROM owner_payout_chain_state WHERE network = NEW.network FOR SHARE;
        IF NOT FOUND OR NOT chain.payouts_enabled OR chain.signing_paused OR chain.frozen_at IS NOT NULL
            OR chain.state_version <> NEW.chain_state_version THEN
            RAISE EXCEPTION 'payouts on % are paused, frozen or changed since the claim', NEW.network USING ERRCODE = 'check_violation';
        END IF;
        IF NEW.evm_nonce IS NOT NULL AND NOT EXISTS (SELECT 1 FROM owner_payout_evm_senders
            WHERE chain_id = NEW.chain_id AND sender = NEW.sender AND frozen_at IS NULL AND next_nonce > NEW.evm_nonce) THEN
            RAISE EXCEPTION 'EVM nonce % of % is not allocated or the sender is frozen', NEW.evm_nonce, NEW.sender
                USING ERRCODE = 'check_violation';
        END IF;
        RETURN NEW;
    END IF;
    IF OLD.state <> 'active' OR NEW.state = 'active'
        OR (NEW.id, NEW.request_id, NEW.network, NEW.intent_version, NEW.claim_version, NEW.sender, NEW.key_version,
            NEW.chain_id, NEW.evm_nonce, NEW.chain_state_version, NEW.created_at)
            IS DISTINCT FROM
           (OLD.id, OLD.request_id, OLD.network, OLD.intent_version, OLD.claim_version, OLD.sender, OLD.key_version,
            OLD.chain_id, OLD.evm_nonce, OLD.chain_state_version, OLD.created_at) THEN
        RAISE EXCEPTION 'payout intent only moves from active to voided or closed' USING ERRCODE = 'restrict_violation';
    END IF;
    SELECT * INTO req FROM owner_payout_requests WHERE id = OLD.request_id FOR UPDATE;
    IF NEW.state = 'voided' AND EXISTS (SELECT 1 FROM owner_payout_attempts WHERE intent_id = NEW.id) THEN
        RAISE EXCEPTION 'payout intent % has a signed attempt; it cannot be voided', NEW.id USING ERRCODE = 'check_violation';
    END IF;
    IF NEW.state = 'closed' AND req.status NOT IN ('paid', 'refunded') THEN
        RAISE EXCEPTION 'payout intent % closes only with a paid or refunded request', NEW.id USING ERRCODE = 'check_violation';
    END IF;
    NEW.closed_at := clock_timestamp();
    RETURN NEW;
END $$;

DROP TRIGGER IF EXISTS owner_payout_intents_guard ON owner_payout_intents;
CREATE TRIGGER owner_payout_intents_guard
    BEFORE INSERT OR UPDATE OR DELETE ON owner_payout_intents
    FOR EACH ROW EXECUTE FUNCTION owner_payout_intent_guard();

CREATE OR REPLACE FUNCTION owner_payout_attempt_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    req   owner_payout_requests%ROWTYPE;
    itn   owner_payout_intents%ROWTYPE;
    chain owner_payout_chain_state%ROWTYPE;
BEGIN
    IF TG_OP = 'DELETE' THEN
        RAISE EXCEPTION 'owner_payout_attempts rows are never deleted' USING ERRCODE = 'restrict_violation';
    END IF;
    IF TG_OP = 'INSERT' THEN
        SELECT r.* INTO req FROM owner_payout_requests r
            WHERE r.id = (SELECT request_id FROM owner_payout_intents WHERE id = NEW.intent_id) FOR UPDATE;
        SELECT * INTO itn FROM owner_payout_intents WHERE id = NEW.intent_id;
        IF NEW.state <> 'signed' OR NEW.broadcast_count <> 0 OR req.id IS NULL OR itn.state <> 'active'
            OR req.status NOT IN ('reserved', 'signed', 'confirming', 'review')
            OR itn.intent_version <> req.intent_version OR itn.claim_version <> req.claim_version
            OR itn.sender IS DISTINCT FROM req.payer_address OR itn.key_version IS DISTINCT FROM req.key_version THEN
            RAISE EXCEPTION 'payout attempt needs the active intent of the current claim of an in-flight request'
                USING ERRCODE = 'check_violation';
        END IF;
        -- Signing authority, serialized with pause / resume / key changes
        -- and the admin switch: enabled, unpaused, unfrozen, the signer's
        -- authorized_state_version still current, the active key. (The
        -- intent's claim-time version is checked once, at reserved →
        -- signed.)
        SELECT * INTO chain FROM owner_payout_chain_state WHERE network = NEW.network FOR SHARE;
        IF NOT FOUND OR NOT chain.payouts_enabled OR chain.signing_paused OR chain.frozen_at IS NOT NULL
            OR chain.state_version <> NEW.authorized_state_version
            OR NOT EXISTS (SELECT 1 FROM owner_payout_payer_keys
                WHERE network = itn.network AND key_version = itn.key_version AND public_key = itn.sender AND retired_at IS NULL) THEN
            RAISE EXCEPTION 'payouts on % are paused, frozen, re-keyed or changed since the intent', NEW.network
                USING ERRCODE = 'check_violation';
        END IF;
        -- Solana: a new signature (new blockhash) only after every earlier
        -- attempt is proven without effect (failed, or absent_proven; an
        -- expired attempt may already have landed), so two transfers can
        -- never both land. EVM attempts of one intent share its nonce
        -- (mutually exclusive on chain).
        IF NEW.network = 'solana-mainnet' AND EXISTS (
            SELECT 1 FROM owner_payout_attempts WHERE intent_id = NEW.intent_id AND state NOT IN ('failed', 'absent_proven')) THEN
            RAISE EXCEPTION 'a Solana payout attempt is re-signed only after the earlier ones failed or were proven absent'
                USING ERRCODE = 'check_violation';
        END IF;
        RETURN NEW;
    END IF;
    IF OLD.state IN ('succeeded', 'failed', 'absent_proven')
        OR (NEW.id, NEW.intent_id, NEW.network, NEW.tx_id, NEW.signed_tx, NEW.solana_blockhash,
            NEW.solana_last_valid_block_height, NEW.solana_context_slot, NEW.max_fee_native_units, NEW.authorized_state_version, NEW.created_at)
            IS DISTINCT FROM
           (OLD.id, OLD.intent_id, OLD.network, OLD.tx_id, OLD.signed_tx, OLD.solana_blockhash,
            OLD.solana_last_valid_block_height, OLD.solana_context_slot, OLD.max_fee_native_units, OLD.authorized_state_version, OLD.created_at)
        OR NEW.broadcast_count < OLD.broadcast_count
        OR (OLD.state = 'broadcast' AND NEW.state = 'signed')
        -- expired is not final, but it only moves to a final outcome.
        OR (OLD.state = 'expired' AND NEW.state NOT IN ('expired', 'succeeded', 'failed', 'absent_proven')) THEN
        RAISE EXCEPTION 'payout attempt bytes are immutable and final outcomes are frozen' USING ERRCODE = 'restrict_violation';
    END IF;
    NEW.updated_at := clock_timestamp();
    RETURN NEW;
END $$;

DROP TRIGGER IF EXISTS owner_payout_attempts_guard ON owner_payout_attempts;
CREATE TRIGGER owner_payout_attempts_guard
    BEFORE INSERT OR UPDATE OR DELETE ON owner_payout_attempts
    FOR EACH ROW EXECUTE FUNCTION owner_payout_attempt_guard();

-- Ledger references: a reverse names an accrue; a payout_refund names a
-- payout of the same owner with the opposite amount.
CREATE OR REPLACE FUNCTION owner_earning_entry_ref_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    ref owner_earning_entries%ROWTYPE;
BEGIN
    SELECT * INTO ref FROM owner_earning_entries WHERE id = NEW.reverses_entry_id;
    IF NEW.kind = 'reverse' AND (NOT FOUND OR ref.kind <> 'accrue') THEN
        RAISE EXCEPTION 'a reverse must reference an accrue entry' USING ERRCODE = 'check_violation';
    END IF;
    IF NEW.kind = 'payout_refund' AND (NOT FOUND OR ref.kind <> 'payout'
        OR ref.owner_user_id <> NEW.owner_user_id OR ref.amount <> -NEW.amount) THEN
        RAISE EXCEPTION 'a payout_refund must reverse a payout entry of the same owner with the opposite amount'
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END $$;

DROP TRIGGER IF EXISTS owner_earning_entries_ref_guard ON owner_earning_entries;
CREATE TRIGGER owner_earning_entries_ref_guard
    BEFORE INSERT ON owner_earning_entries
    FOR EACH ROW WHEN (NEW.kind IN ('reverse', 'payout_refund'))
    EXECUTE FUNCTION owner_earning_entry_ref_guard();

-- At commit: a payout entry is owned by exactly one request (the unique
-- payout_entry_id makes "at most one"); a payout_refund is the refund of
-- its payout's request, which is cancelled or refunded.
CREATE OR REPLACE FUNCTION owner_earning_payout_link_check() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.kind = 'payout' AND NOT EXISTS (
        SELECT 1 FROM owner_payout_requests WHERE payout_entry_id = NEW.id) THEN
        RAISE EXCEPTION 'payout entry % has no payout request', NEW.id USING ERRCODE = 'check_violation';
    END IF;
    IF NEW.kind = 'payout_refund' AND NOT EXISTS (
        SELECT 1 FROM owner_payout_requests
        WHERE payout_entry_id = NEW.reverses_entry_id AND refund_entry_id = NEW.id
            AND status IN ('cancelled', 'refunded')) THEN
        RAISE EXCEPTION 'payout_refund entry % is not the refund of a cancelled or refunded request', NEW.id
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN NULL;
END $$;

DROP TRIGGER IF EXISTS owner_earning_entries_payout_link ON owner_earning_entries;
CREATE CONSTRAINT TRIGGER owner_earning_entries_payout_link
    AFTER INSERT ON owner_earning_entries
    DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW WHEN (NEW.kind IN ('payout', 'payout_refund'))
    EXECUTE FUNCTION owner_earning_payout_link_check();

-- At commit: an attempt belongs to a request that is signed or later (the
-- attempt and reserved → signed go in one transaction); a request that is
-- queued / reserved / cancelled has no attempt, and a final request has no
-- active intent. Each check re-reads the committed-to-be row.
CREATE OR REPLACE FUNCTION owner_payout_attempt_commit_check() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM owner_payout_intents i JOIN owner_payout_requests r ON r.id = i.request_id
        WHERE i.id = NEW.intent_id AND r.status IN ('signed', 'confirming', 'review', 'paid', 'refunded')) THEN
        RAISE EXCEPTION 'payout attempt % committed without its request moving to signed', NEW.id
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN NULL;
END $$;

DROP TRIGGER IF EXISTS owner_payout_attempts_commit_check ON owner_payout_attempts;
CREATE CONSTRAINT TRIGGER owner_payout_attempts_commit_check
    AFTER INSERT ON owner_payout_attempts
    DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION owner_payout_attempt_commit_check();

CREATE OR REPLACE FUNCTION owner_payout_request_commit_check() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    cur owner_payout_requests%ROWTYPE;
BEGIN
    SELECT * INTO cur FROM owner_payout_requests WHERE id = NEW.id;
    IF cur.status IN ('queued', 'reserved', 'cancelled') AND EXISTS (
        SELECT 1 FROM owner_payout_intents i JOIN owner_payout_attempts a ON a.intent_id = i.id WHERE i.request_id = cur.id) THEN
        RAISE EXCEPTION 'payout request % is % but has a signed attempt', cur.id, cur.status USING ERRCODE = 'check_violation';
    END IF;
    IF cur.status IN ('paid', 'refunded', 'cancelled') AND EXISTS (
        SELECT 1 FROM owner_payout_intents WHERE request_id = cur.id AND state = 'active') THEN
        RAISE EXCEPTION 'payout request % is % but still has an active intent', cur.id, cur.status USING ERRCODE = 'check_violation';
    END IF;
    RETURN NULL;
END $$;

DROP TRIGGER IF EXISTS owner_payout_requests_commit_check ON owner_payout_requests;
CREATE CONSTRAINT TRIGGER owner_payout_requests_commit_check
    AFTER UPDATE ON owner_payout_requests
    DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION owner_payout_request_commit_check();

DROP TRIGGER IF EXISTS owner_payout_daily_quota_no_delete ON owner_payout_daily_quota;
CREATE TRIGGER owner_payout_daily_quota_no_delete
    BEFORE DELETE ON owner_payout_daily_quota
    FOR EACH ROW EXECUTE FUNCTION market_reject_change();
