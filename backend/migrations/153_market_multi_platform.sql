-- Market tiers may be created on Anthropic, OpenAI, Antigravity, or Grok.
-- Same standard non-hosted positive-rate rule as migration 134.
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

ALTER TABLE groups DROP CONSTRAINT IF EXISTS groups_market_tier_check;
ALTER TABLE groups ADD CONSTRAINT groups_market_tier_check CHECK (
    NOT market_tier OR (
        subscription_type = 'standard'
        AND hosted_usage_enabled = FALSE
        AND rate_multiplier > 0
        AND rate_multiplier <> 'NaN'
        AND platform IN ('anthropic', 'openai', 'antigravity', 'grok')
    )
);
