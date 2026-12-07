-- Public availability statistics (status page, /api/v1/status/availability):
-- the device of each Messages request, so the success / capacity-rejected /
-- failure rates can be weighted per (device, UTC minute) instead of per
-- request (one device retrying in a loop must not decide a whole bucket).
--
-- usage_logs.device_hash / ops_error_logs.device_hash: lowercase hex
-- SHA-256 of the trimmed metadata.user_id device_id of the inbound request
-- (the same value as claude_user_devices.device_hash). NULL when the request
-- carried no device id, was rejected before its body was parsed, or was not
-- a Messages request. Never shown in any API response.
--
-- status_availability_since: the site's collection start (RFC 3339 UTC, the
-- time of this migration rounded up to the next second). Rows written before
-- it have no device column, so buckets that start before it are shown as
-- "not enough data". Inserted only when absent (a re-run keeps the original
-- start).
--
-- New nullable columns without defaults: catalog-only changes, no table
-- rewrite and no backfill. The ACCESS EXCLUSIVE locks of the two ALTERs are
-- held until this migration commits; lock_timeout bounds the wait behind
-- in-flight usage / error inserts.

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

ALTER TABLE usage_logs ADD COLUMN IF NOT EXISTS device_hash TEXT;
ALTER TABLE ops_error_logs ADD COLUMN IF NOT EXISTS device_hash TEXT;

INSERT INTO settings (key, value, updated_at)
VALUES ('status_availability_since',
    to_char(date_trunc('second', NOW() AT TIME ZONE 'UTC') + INTERVAL '1 second', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), NOW())
ON CONFLICT (key) DO NOTHING;
