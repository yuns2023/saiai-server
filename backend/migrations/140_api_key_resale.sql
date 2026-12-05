-- Per-key resale price (转卖倍率). A key owner hands/sells a key to a buyer;
-- the buyer checks usage with the key (/v1/usage). The owner sets a resale
-- rate as a multiple of the site standard price. The buyer-facing amount per
-- request = TotalCost (site standard price) × group model rate for the billed
-- model × resale rate frozen at admission. The platform never settles between
-- the two parties; the owner's real cost and wallet balance never reach the
-- buyer.
--
-- api_keys.resale_rate (NUMERIC(10,4)): NULL = ordinary key (byte-for-byte the
-- same behavior as before); non-NULL = resale key. Range 0.0001–10. The CHECK
-- is NOT VALID: every existing row is NULL, so the large api_keys table is not
-- scanned on add.
--
-- usage_logs.resale_rate (NUMERIC(10,4)): the frozen resale rate of the key at
-- the moment the request was admitted (NULL = the row was not produced in
-- resale mode). It marks which rows the buyer may see; the buyer-facing
-- summaries are computed from buyer_cost, not recomputed from this column.
--
-- usage_logs.buyer_cost (NUMERIC(20,8)): the pre-computed buyer-facing amount
-- round(TotalCost × group model rate × resale_rate, 8). NULL = the amount was
-- unavailable (missing price / non-finite / out of range); the row still
-- counts requests and tokens for the buyer but shows no cost.
--
-- Adding nullable columns without a default is a catalog-only change in
-- PostgreSQL (a brief ACCESS EXCLUSIVE lock, no table rewrite). usage_logs is
-- large; the CHECK on api_keys is NOT VALID for the same reason.
--
-- Precheck on production (read-only), confirming metadata-only behavior:
--   SELECT relname, reltuples::bigint FROM pg_class
--    WHERE relname IN ('api_keys','usage_logs');
--   -- adding NULLable columns with no default and a NOT VALID CHECK rewrites
--   -- neither table.

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

ALTER TABLE api_keys ADD COLUMN IF NOT EXISTS resale_rate NUMERIC(10,4);

ALTER TABLE usage_logs ADD COLUMN IF NOT EXISTS resale_rate NUMERIC(10,4);
ALTER TABLE usage_logs ADD COLUMN IF NOT EXISTS buyer_cost NUMERIC(20,8);

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint
                   WHERE conname = 'api_keys_resale_rate_check' AND conrelid = 'api_keys'::regclass) THEN
        ALTER TABLE api_keys ADD CONSTRAINT api_keys_resale_rate_check
            CHECK (resale_rate IS NULL OR (resale_rate <> 'NaN' AND resale_rate BETWEEN 0.0001 AND 10)) NOT VALID;
    END IF;
END $$;
