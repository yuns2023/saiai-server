-- Record the decoded (plain JSON) inbound request body size of Claude
-- Messages requests next to request_body_bytes (the wire size). Clients may
-- send the body with Content-Encoding gzip/zstd; the gateway decodes it, so
-- wire vs decoded shows how much compression saves. Equal to
-- request_body_bytes for an uncompressed body. Admin diagnostics only:
-- billing, fingerprints and idempotency do not use this column.
--
-- NULL means not recorded (rows written before this migration, or routes
-- other than /v1/messages).
--
-- Nullable, no default, no backfill, no index: adding the column is a
-- metadata-only change in PostgreSQL, but it still takes an ACCESS EXCLUSIVE
-- lock briefly. lock_timeout makes the migration fail fast instead of queueing
-- behind long-running usage_logs queries.

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

ALTER TABLE usage_logs ADD COLUMN IF NOT EXISTS request_decoded_body_bytes BIGINT;
