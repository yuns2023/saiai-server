-- Add per-group switch (anthropic only) to refuse cross-account failover and
-- sticky rebinding for multi-turn requests containing assistant history.

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

ALTER TABLE groups
    ADD COLUMN IF NOT EXISTS disable_long_session_failover BOOLEAN NOT NULL DEFAULT FALSE;

COMMENT ON COLUMN groups.disable_long_session_failover IS 'When true (anthropic only), refuse cross-account failover and sticky rebinding for multi-turn requests containing assistant history.';
