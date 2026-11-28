-- Sharing market, free pricing (B), schema of BE1. Trading in ask tiers stays
-- impossible until BE2: the setting market_free_pricing_enabled defaults to
-- false and the server's final admission refuses every admission into an
-- ask tier; the database blocks the rest (below).
--
-- groups.market_pricing: 'fixed' (the tier's rate, every existing group) or
-- 'ask' (sellers set their own ask inside [market_ask_min, market_ask_max],
-- on the grid market_ask_min + k * market_ask_step). Chosen on create only:
-- the trigger refuses any later change, the demotion of an ask tier and
-- model routing on it (the internal Claude environment marker key of
-- model_routing is not routing). The CHECK ties ask to a tier with a plan and
-- a complete, positive, non-NaN range; fixed groups have no range.
--
-- account_market_listings.ask_rate / account_market_listing_events.ask_rate:
-- the seller's ask while listed in an ask tier (NULL otherwise). Whether the
-- selected tier is an ask tier is cross-table, checked by the server under
-- the tier's share lock.
--
-- api_keys.market_max_rate: the buyer's cap. Only meaningful on ask tiers
-- (the server requires it there); NOT VALID: existing rows are all NULL, so
-- the large key tables are not scanned.
--
-- market_admissions.pricing_mode / ask_rate / cap_rate: the locked quote of
-- an ask-tier admission (written by BE2). The INSERT trigger refuses an
-- admission into an ask tier without a complete ask quote (a previous binary
-- inserts without these columns: pricing_mode defaults to 'fixed' and the
-- insert fails), and an ask quote into a fixed tier.
--
-- account_groups: an ask tier has no source='admin' members (the first
-- phase of free pricing sells owners' accounts only; also the platform
-- branch of a previous binary then finds nothing to serve there).
--
-- user_group_rate_multipliers: any override on an ask tier is refused (0
-- included), checked before the existing early return for non-negative
-- values (market_pricing is immutable, so the ask check takes no lock).
-- Deleting an override stays possible (the trigger is INSERT/UPDATE only).
--
-- usage_logs.market_pricing_mode: 'fixed' | 'ask' | NULL (written by BE2).
-- Catalog-only: nullable without a default, CHECK NOT VALID (usage_logs is
-- large on saiai.top; existing rows are NULL).
--
-- Sizes and locks: groups, account_market_listings, the listing events and
-- market_admissions hold tens to hundreds of rows (CHECK scans are trivial);
-- api_keys and usage_logs get catalog-only changes (brief ACCESS EXCLUSIVE
-- lock, no scan); account_groups only gets a trigger (SHARE ROW EXCLUSIVE,
-- created when missing, never dropped) and user_group_rate_multipliers only
-- new function bodies. The previous binary
-- works against this schema for fixed groups: it never reads the new
-- columns; it cannot create ask tiers (the column default is fixed).

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

ALTER TABLE groups
    ADD COLUMN IF NOT EXISTS market_pricing TEXT NOT NULL DEFAULT 'fixed',
    ADD COLUMN IF NOT EXISTS market_ask_min NUMERIC(10,4),
    ADD COLUMN IF NOT EXISTS market_ask_max NUMERIC(10,4),
    ADD COLUMN IF NOT EXISTS market_ask_step NUMERIC(10,4);

ALTER TABLE account_market_listings ADD COLUMN IF NOT EXISTS ask_rate NUMERIC(10,4);
ALTER TABLE account_market_listing_events ADD COLUMN IF NOT EXISTS ask_rate NUMERIC(10,4);

ALTER TABLE api_keys ADD COLUMN IF NOT EXISTS market_max_rate NUMERIC(10,4);

ALTER TABLE market_admissions
    ADD COLUMN IF NOT EXISTS pricing_mode TEXT NOT NULL DEFAULT 'fixed',
    ADD COLUMN IF NOT EXISTS ask_rate NUMERIC(10,4),
    ADD COLUMN IF NOT EXISTS cap_rate NUMERIC(10,4);

ALTER TABLE usage_logs ADD COLUMN IF NOT EXISTS market_pricing_mode TEXT;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint
                   WHERE conname = 'groups_market_pricing_check' AND conrelid = 'groups'::regclass) THEN
        ALTER TABLE groups ADD CONSTRAINT groups_market_pricing_check CHECK (
            (market_pricing = 'fixed'
                AND market_ask_min IS NULL AND market_ask_max IS NULL AND market_ask_step IS NULL)
            OR (market_pricing = 'ask'
                AND market_tier AND market_plan IS NOT NULL
                AND market_ask_min IS NOT NULL AND market_ask_max IS NOT NULL AND market_ask_step IS NOT NULL
                AND market_ask_min <> 'NaN' AND market_ask_max <> 'NaN' AND market_ask_step <> 'NaN'
                AND market_ask_min > 0 AND market_ask_step > 0 AND market_ask_min <= market_ask_max)
        );
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint
                   WHERE conname = 'account_market_listings_ask_rate_check'
                     AND conrelid = 'account_market_listings'::regclass) THEN
        ALTER TABLE account_market_listings ADD CONSTRAINT account_market_listings_ask_rate_check
            CHECK (ask_rate IS NULL OR (ask_rate > 0 AND ask_rate <> 'NaN'));
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint
                   WHERE conname = 'account_market_listing_events_ask_rate_check'
                     AND conrelid = 'account_market_listing_events'::regclass) THEN
        ALTER TABLE account_market_listing_events ADD CONSTRAINT account_market_listing_events_ask_rate_check
            CHECK (ask_rate IS NULL OR (ask_rate > 0 AND ask_rate <> 'NaN'));
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint
                   WHERE conname = 'api_keys_market_max_rate_check' AND conrelid = 'api_keys'::regclass) THEN
        ALTER TABLE api_keys ADD CONSTRAINT api_keys_market_max_rate_check
            CHECK (market_max_rate IS NULL OR (market_max_rate > 0 AND market_max_rate <> 'NaN')) NOT VALID;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint
                   WHERE conname = 'market_admissions_pricing_check' AND conrelid = 'market_admissions'::regclass) THEN
        ALTER TABLE market_admissions ADD CONSTRAINT market_admissions_pricing_check CHECK (
            (pricing_mode = 'fixed' AND ask_rate IS NULL AND cap_rate IS NULL)
            OR (pricing_mode = 'ask'
                AND ask_rate IS NOT NULL AND cap_rate IS NOT NULL
                AND ask_rate <> 'NaN' AND cap_rate <> 'NaN'
                AND ask_rate > 0 AND cap_rate > 0 AND ask_rate <= cap_rate)
        );
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint
                   WHERE conname = 'usage_logs_market_pricing_mode_check' AND conrelid = 'usage_logs'::regclass) THEN
        ALTER TABLE usage_logs ADD CONSTRAINT usage_logs_market_pricing_mode_check
            CHECK (market_pricing_mode IS NULL OR market_pricing_mode IN ('fixed', 'ask')) NOT VALID;
    END IF;
END $$;

-- groups: market_pricing is chosen on create; an ask tier stays a tier and
-- never gets model routing.
CREATE OR REPLACE FUNCTION market_pricing_group_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'UPDATE' AND NEW.market_pricing IS DISTINCT FROM OLD.market_pricing THEN
        RAISE EXCEPTION 'market_pricing of group % cannot change after creation', NEW.id
            USING ERRCODE = 'check_violation', CONSTRAINT = 'market_pricing_immutable';
    END IF;
    IF NEW.market_pricing = 'ask' THEN
        IF TG_OP = 'UPDATE' AND OLD.market_tier AND NOT NEW.market_tier THEN
            RAISE EXCEPTION 'ask tier % cannot be demoted', NEW.id
                USING ERRCODE = 'check_violation', CONSTRAINT = 'market_pricing_immutable';
        END IF;
        IF NEW.model_routing IS NOT NULL AND jsonb_typeof(NEW.model_routing) = 'object' AND EXISTS (
            SELECT 1 FROM jsonb_object_keys(NEW.model_routing) k
             WHERE k <> '__saiai_claude_environment_rewrite_v1__'
        ) THEN
            RAISE EXCEPTION 'ask tier % cannot use model routing', NEW.id
                USING ERRCODE = 'check_violation', CONSTRAINT = 'market_ask_routing';
        END IF;
    END IF;
    RETURN NEW;
END $$;

-- Created only when missing: no DROP TRIGGER (ACCESS EXCLUSIVE), CREATE
-- TRIGGER takes SHARE ROW EXCLUSIVE (reads continue).
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_trigger WHERE tgname = 'groups_market_pricing_guard' AND tgrelid = 'groups'::regclass) THEN
        CREATE TRIGGER groups_market_pricing_guard
            BEFORE INSERT OR UPDATE ON groups
            FOR EACH ROW EXECUTE FUNCTION market_pricing_group_guard();
    END IF;
END $$;

-- market_admissions: an ask tier needs a complete ask quote, a fixed group
-- never carries one (immutable pricing: no lock needed).
CREATE OR REPLACE FUNCTION market_admission_pricing_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    pricing TEXT;
BEGIN
    SELECT market_pricing INTO pricing FROM groups WHERE id = NEW.group_id;
    IF pricing = 'ask' AND (NEW.pricing_mode <> 'ask' OR NEW.ask_rate IS NULL OR NEW.cap_rate IS NULL) THEN
        RAISE EXCEPTION 'admission into ask tier % needs an ask quote', NEW.group_id
            USING ERRCODE = 'check_violation', CONSTRAINT = 'market_admissions_ask_quote';
    END IF;
    IF pricing IS DISTINCT FROM 'ask' AND NEW.pricing_mode = 'ask' THEN
        RAISE EXCEPTION 'group % is not an ask tier', NEW.group_id
            USING ERRCODE = 'check_violation', CONSTRAINT = 'market_admissions_ask_quote';
    END IF;
    RETURN NEW;
END $$;

-- Created only when missing: no DROP TRIGGER (ACCESS EXCLUSIVE), CREATE
-- TRIGGER takes SHARE ROW EXCLUSIVE (reads continue).
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_trigger WHERE tgname = 'market_admissions_pricing_guard' AND tgrelid = 'market_admissions'::regclass) THEN
        CREATE TRIGGER market_admissions_pricing_guard
            BEFORE INSERT ON market_admissions
            FOR EACH ROW EXECUTE FUNCTION market_admission_pricing_guard();
    END IF;
END $$;

-- account_groups: no admin member in an ask tier (insert, or a change of
-- source / group; a priority update reads nothing).
CREATE OR REPLACE FUNCTION market_ask_member_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    pricing TEXT;
BEGIN
    IF NEW.source <> 'admin' THEN
        RETURN NEW;
    END IF;
    IF TG_OP = 'UPDATE' AND NEW.source = OLD.source AND NEW.group_id = OLD.group_id THEN
        RETURN NEW;
    END IF;
    SELECT market_pricing INTO pricing FROM groups WHERE id = NEW.group_id;
    IF pricing = 'ask' THEN
        RAISE EXCEPTION 'ask tier % has no admin members', NEW.group_id
            USING ERRCODE = 'check_violation', CONSTRAINT = 'market_ask_admin_member';
    END IF;
    RETURN NEW;
END $$;

-- Created only when missing: no DROP TRIGGER (ACCESS EXCLUSIVE), CREATE
-- TRIGGER takes SHARE ROW EXCLUSIVE (reads continue).
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_trigger WHERE tgname = 'account_groups_market_ask_member_guard' AND tgrelid = 'account_groups'::regclass) THEN
        CREATE TRIGGER account_groups_market_ask_member_guard
            BEFORE INSERT OR UPDATE ON account_groups
            FOR EACH ROW EXECUTE FUNCTION market_ask_member_guard();
    END IF;
END $$;

-- Override guards of migration 136, extended. Same bodies except the ask
-- checks: in market_tier_rate_guard it runs before the early return for
-- non-negative finite values; in market_tier_group_guard the promotion
-- branch also refuses any stored override on an ask tier (an ask tier is
-- only ever promoted by its INSERT). Constraint names of 134/136 are kept.
CREATE OR REPLACE FUNCTION market_tier_group_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    target_tier BOOLEAN;
    is_insert BOOLEAN := (TG_OP = 'INSERT');
BEGIN
    IF NEW.deleted_at IS NOT NULL THEN
        RETURN NEW;
    END IF;
    -- Only changed values are checked (a whole-row save of an unrelated
    -- field takes no extra lock).
    IF NEW.fallback_group_id IS NOT NULL
       AND (is_insert OR NEW.fallback_group_id IS DISTINCT FROM OLD.fallback_group_id) THEN
        SELECT market_tier INTO target_tier FROM groups
         WHERE id = NEW.fallback_group_id AND id <> NEW.id FOR SHARE;
        IF COALESCE(target_tier, FALSE) THEN
            RAISE EXCEPTION 'fallback group % is a market tier', NEW.fallback_group_id
                USING ERRCODE = 'check_violation', CONSTRAINT = 'market_tier_fallback';
        END IF;
    END IF;
    IF NEW.fallback_group_id_on_invalid_request IS NOT NULL
       AND (is_insert OR NEW.fallback_group_id_on_invalid_request IS DISTINCT FROM OLD.fallback_group_id_on_invalid_request) THEN
        SELECT market_tier INTO target_tier FROM groups
         WHERE id = NEW.fallback_group_id_on_invalid_request AND id <> NEW.id FOR SHARE;
        IF COALESCE(target_tier, FALSE) THEN
            RAISE EXCEPTION 'invalid-request fallback group % is a market tier', NEW.fallback_group_id_on_invalid_request
                USING ERRCODE = 'check_violation', CONSTRAINT = 'market_tier_fallback';
        END IF;
    END IF;
    IF NEW.market_tier THEN
        -- No lock needed: a tier never has its own claude_code_only
        -- fallback or an invalid-request fallback to itself.
        IF NEW.fallback_group_id IS NOT NULL OR NEW.fallback_group_id_on_invalid_request = NEW.id THEN
            RAISE EXCEPTION 'market tier % is part of a fallback chain', NEW.id
                USING ERRCODE = 'check_violation', CONSTRAINT = 'market_tier_fallback';
        END IF;
        -- Promotion only: inbound references and stored overrides (writers
        -- of those share-lock this row, so they serialize with the UPDATE).
        IF is_insert OR NOT OLD.market_tier THEN
            IF EXISTS (
                SELECT 1 FROM groups g
                 WHERE g.deleted_at IS NULL AND g.id <> NEW.id
                   AND (g.fallback_group_id = NEW.id OR g.fallback_group_id_on_invalid_request = NEW.id)
            ) THEN
                RAISE EXCEPTION 'market tier % is part of a fallback chain', NEW.id
                    USING ERRCODE = 'check_violation', CONSTRAINT = 'market_tier_fallback';
            END IF;
            IF NEW.market_pricing = 'ask' AND EXISTS (
                SELECT 1 FROM user_group_rate_multipliers r WHERE r.group_id = NEW.id
            ) THEN
                RAISE EXCEPTION 'ask tier % has a user rate override', NEW.id
                    USING ERRCODE = 'check_violation', CONSTRAINT = 'market_ask_rate_override';
            END IF;
            IF EXISTS (
                SELECT 1 FROM user_group_rate_multipliers r
                 WHERE r.group_id = NEW.id AND (r.rate_multiplier < 0 OR r.rate_multiplier = 'NaN')
            ) THEN
                RAISE EXCEPTION 'market tier % has a negative user rate override', NEW.id
                    USING ERRCODE = 'check_violation', CONSTRAINT = 'market_tier_rate_override';
            END IF;
        END IF;
    END IF;
    RETURN NEW;
END $$;

CREATE OR REPLACE FUNCTION market_tier_rate_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    tier BOOLEAN;
    pricing TEXT;
BEGIN
    -- Any override on an ask tier is refused, 0 included (market_pricing
    -- is immutable: no lock). Runs before the early return below.
    SELECT market_pricing INTO pricing FROM groups WHERE id = NEW.group_id;
    IF pricing = 'ask' THEN
        RAISE EXCEPTION 'ask tier % does not take user rate overrides', NEW.group_id
            USING ERRCODE = 'check_violation', CONSTRAINT = 'market_ask_rate_override';
    END IF;
    -- A rate >= 0 is valid everywhere else (0 on a tier = free self-use): no lock taken.
    IF NEW.rate_multiplier >= 0 AND NEW.rate_multiplier <> 'NaN' THEN
        RETURN NEW;
    END IF;
    SELECT market_tier INTO tier FROM groups WHERE id = NEW.group_id FOR SHARE;
    IF COALESCE(tier, FALSE) AND NOT (NEW.rate_multiplier >= 0 AND NEW.rate_multiplier <> 'NaN') THEN
        RAISE EXCEPTION 'user rate override on market tier % must not be negative', NEW.group_id
            USING ERRCODE = 'check_violation', CONSTRAINT = 'market_tier_rate_override';
    END IF;
    RETURN NEW;
END $$;
