-- Hosted groups may be created on OpenAI, Anthropic, Antigravity, or Grok.
-- Same exclusive standard + non-negative fee rate rule as migration 130.
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

ALTER TABLE groups DROP CONSTRAINT IF EXISTS groups_hosted_usage_policy;
ALTER TABLE groups ADD CONSTRAINT groups_hosted_usage_policy CHECK (
    NOT hosted_usage_enabled OR (
        platform IN ('openai', 'anthropic', 'antigravity', 'grok')
        AND is_exclusive
        AND subscription_type = 'standard'
        AND rate_multiplier >= 0
    )
);
