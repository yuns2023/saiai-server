-- Store encrypted, truncated request/response audit excerpts only when an
-- Anthropic upstream returns stop_reason = 'refusal'. Kept in a separate
-- table so usage_logs stays untouched (zero lock risk). No foreign key to
-- usage_logs(id) so UsageCleanupService batch deletes never contend on FK
-- locks; rows expire independently via expires_at.

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

CREATE TABLE IF NOT EXISTS usage_refusal_audits (
    id BIGSERIAL PRIMARY KEY,
    usage_log_id BIGINT NOT NULL UNIQUE,
    user_id BIGINT NOT NULL,
    api_key_id BIGINT NOT NULL,
    account_id BIGINT NOT NULL,
    request_id VARCHAR(128) NOT NULL DEFAULT '',
    session_id VARCHAR(128) NOT NULL DEFAULT '',
    model VARCHAR(128) NOT NULL DEFAULT '',
    stop_reason VARCHAR(32) NOT NULL DEFAULT 'refusal',
    refusal_category VARCHAR(64) NOT NULL DEFAULT '',
    request_input_bytes INTEGER NOT NULL DEFAULT 0,
    request_truncated BOOLEAN NOT NULL DEFAULT FALSE,
    response_bytes INTEGER NOT NULL DEFAULT 0,
    response_truncated BOOLEAN NOT NULL DEFAULT FALSE,
    key_id VARCHAR(32) NOT NULL,
    aad JSONB NOT NULL,
    ciphertext TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    expires_at TIMESTAMPTZ NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_usage_refusal_audits_expires_at
    ON usage_refusal_audits (expires_at);

CREATE INDEX IF NOT EXISTS idx_usage_refusal_audits_user_id
    ON usage_refusal_audits (user_id);
