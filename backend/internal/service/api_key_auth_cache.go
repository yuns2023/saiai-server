package service

import (
	"time"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/shopspring/decimal"
)

// apiKeyAuthSnapshotSchemaVersion is bumped whenever a field that gates
// request handling is added, so snapshots written by older binaries (which
// lack the field and would decode it as its zero value) are not trusted.
// v2: groups.codex_cn_timezone_guard.
// v3: groups.codex_timezone_action.
// v4: groups.client_attestation_policy.
// v5: groups.claude_entrypoint_policy / claude_entrypoint_allowlist.
// v6: api_keys.max_concurrency.
// v7: groups.market_tier (market selection / fallback guards).
// v8: groups.market_tier is now loaded by GetByKeyForAuth; v7 snapshots
// were written with it always false (tier buyers got 503) and are rebuilt.
// v9: api_keys.market_max_rate and groups.market_pricing /
// market_ask_min/max/step (free pricing).
// v10: api_keys.resale_rate (per-key resale price). Older snapshots lack it and
// would decode a resale key as an ordinary one (showing the owner's balance),
// so they are rejected.
// v11: account deny sets (account_denied_users / account_denied_api_keys).
// Older snapshots lack them and would decode as "no deny", so they are rejected.
const apiKeyAuthSnapshotSchemaVersion = 11

// APIKeyAuthSnapshot API Key 认证缓存快照（仅包含认证所需字段）
type APIKeyAuthSnapshot struct {
	SchemaVersion      int                          `json:"schema_version"`
	SmartSwitchVersion int64                        `json:"smart_switch_version"`
	SmartSwitch        *domain.KeySmartSwitchPolicy `json:"smart_switch,omitempty"`
	Name               string                       `json:"name,omitempty"`
	APIKeyID           int64                        `json:"api_key_id"`
	UserID             int64                        `json:"user_id"`
	GroupID            *int64                       `json:"group_id,omitempty"`
	Status             string                       `json:"status"`
	IPWhitelist        []string                     `json:"ip_whitelist,omitempty"`
	IPBlacklist        []string                     `json:"ip_blacklist,omitempty"`
	User               APIKeyAuthUserSnapshot       `json:"user"`
	Group              *APIKeyAuthGroupSnapshot     `json:"group,omitempty"`

	// Quota fields for API Key independent quota feature
	Quota     float64 `json:"quota"`      // Quota limit in USD (0 = unlimited)
	QuotaUsed float64 `json:"quota_used"` // Used quota amount

	// Expiration field for API Key expiration feature
	ExpiresAt *time.Time `json:"expires_at,omitempty"` // Expiration time (nil = never expires)

	// Rate limit configuration (only limits, not usage - usage read from Redis at check time)
	RateLimit5h float64 `json:"rate_limit_5h"`
	RateLimit1d float64 `json:"rate_limit_1d"`
	RateLimit7d float64 `json:"rate_limit_7d"`

	MaxConcurrency int `json:"max_concurrency"`

	// MarketMaxRate: the key's cap for a free pricing tier (nil = none).
	MarketMaxRate *decimal.Decimal `json:"market_max_rate,omitempty"`
	// ResaleRate: the per-key resale price frozen at admission (nil = ordinary
	// key).
	ResaleRate *decimal.Decimal `json:"resale_rate,omitempty"`

	// Account deny sets. Non-omitempty so "loaded, empty" ([]) is distinct
	// from "not loaded"; AccountDenyLoaded must be true for a cached snapshot
	// to be used.
	AccountDenyLoaded    bool    `json:"account_deny_loaded"`
	UserDeniedAccountIDs []int64 `json:"user_denied_account_ids"`
	KeyDeniedAccountIDs  []int64 `json:"key_denied_account_ids"`
}

// APIKeyAuthUserSnapshot 用户快照
type APIKeyAuthUserSnapshot struct {
	ClaudeDeviceBaseLimit       int          `json:"claude_device_base_limit,omitempty"`
	IsTrusted                   bool         `json:"is_trusted,omitempty"`
	Email                       string       `json:"email,omitempty"`
	ID                          int64        `json:"id"`
	Username                    string       `json:"username,omitempty"`
	Status                      string       `json:"status"`
	Role                        string       `json:"role"`
	Balance                     float64      `json:"balance"`
	PaygDiscountMultiplier      *float64     `json:"payg_discount_multiplier,omitempty"`
	PaygDiscountOverrideEnabled bool         `json:"payg_discount_override_enabled,omitempty"`
	EffectiveLevel              *AccessLevel `json:"effective_level,omitempty"`
	Concurrency                 int          `json:"concurrency"`
}

// APIKeyAuthGroupSnapshot 分组快照
type APIKeyAuthGroupSnapshot struct {
	ID                              int64              `json:"id"`
	Name                            string             `json:"name"`
	Platform                        string             `json:"platform"`
	Status                          string             `json:"status"`
	SubscriptionType                string             `json:"subscription_type"`
	HostedUsageEnabled              bool               `json:"hosted_usage_enabled,omitempty"`
	MarketTier                      bool               `json:"market_tier,omitempty"`
	MarketPricing                   string             `json:"market_pricing,omitempty"`
	MarketAskMin                    *decimal.Decimal   `json:"market_ask_min,omitempty"`
	MarketAskMax                    *decimal.Decimal   `json:"market_ask_max,omitempty"`
	MarketAskStep                   *decimal.Decimal   `json:"market_ask_step,omitempty"`
	IsExclusive                     bool               `json:"is_exclusive,omitempty"`
	RateMultiplier                  float64            `json:"rate_multiplier"`
	RequiredLevel                   *AccessLevel       `json:"required_level,omitempty"`
	ModelRateMultipliers            map[string]float64 `json:"model_rate_multipliers,omitempty"`
	FiveHourLimitUSD                *float64           `json:"five_hour_limit_usd,omitempty"`
	DailyLimitUSD                   *float64           `json:"daily_limit_usd,omitempty"`
	WeeklyLimitUSD                  *float64           `json:"weekly_limit_usd,omitempty"`
	MonthlyLimitUSD                 *float64           `json:"monthly_limit_usd,omitempty"`
	ImagePrice1K                    *float64           `json:"image_price_1k,omitempty"`
	ImagePrice2K                    *float64           `json:"image_price_2k,omitempty"`
	ImagePrice4K                    *float64           `json:"image_price_4k,omitempty"`
	SoraImagePrice360               *float64           `json:"sora_image_price_360,omitempty"`
	SoraImagePrice540               *float64           `json:"sora_image_price_540,omitempty"`
	SoraVideoPricePerRequest        *float64           `json:"sora_video_price_per_request,omitempty"`
	SoraVideoPricePerRequestHD      *float64           `json:"sora_video_price_per_request_hd,omitempty"`
	ClaudeCodeOnly                  bool               `json:"claude_code_only"`
	AllowClaudeContext1MBeta        bool               `json:"allow_claude_context_1m_beta"`
	ClaudeOAuthRequestGateDisabled  bool               `json:"claude_oauth_request_gate_disabled"`
	ClaudeEnvironmentMode           string             `json:"claude_environment_mode,omitempty"`
	ClaudeEnvironmentRewrite        bool               `json:"claude_environment_rewrite"`
	FallbackGroupID                 *int64             `json:"fallback_group_id,omitempty"`
	FallbackGroupIDOnInvalidRequest *int64             `json:"fallback_group_id_on_invalid_request,omitempty"`

	// Model routing and denylist policy are used by gateway request admission/
	// account selection, so they must be part of the auth cache snapshot.
	ModelRouting         map[string][]int64 `json:"model_routing,omitempty"`
	ModelRoutingEnabled  bool               `json:"model_routing_enabled"`
	BlockedModelPatterns []string           `json:"blocked_model_patterns,omitempty"`
	MCPXMLInject         bool               `json:"mcp_xml_inject"`

	// 支持的模型系列（仅 antigravity 平台使用）
	SupportedModelScopes []string `json:"supported_model_scopes,omitempty"`

	InputModerationEnabled           bool                   `json:"input_moderation_enabled"`
	InputModerationAutoDisableUser   bool                   `json:"input_moderation_auto_disable_user"`
	InputModerationCategories        []string               `json:"input_moderation_categories,omitempty"`
	InputModerationActionMode        string                 `json:"input_moderation_action_mode"`
	InputModerationCooldownMinutes   int                    `json:"input_moderation_cooldown_minutes"`
	InputModerationDisableAfterHits  int                    `json:"input_moderation_disable_after_hits"`
	InputModerationStrikeWindowHours int                    `json:"input_moderation_strike_window_hours"`
	InputModerationDedupeMinutes     int                    `json:"input_moderation_dedupe_minutes"`
	InputModerationPolicy            *InputModerationPolicy `json:"input_moderation_policy,omitempty"`
	InputModerationMinConfidence     int                    `json:"input_moderation_min_confidence"`
	CodexClientPolicy                string                 `json:"codex_client_policy"`
	CodexCNTimezoneGuard             bool                   `json:"codex_cn_timezone_guard"`
	CodexTimezoneAction              string                 `json:"codex_timezone_action"`
	ClientAttestationPolicy          string                 `json:"client_attestation_policy"`
	ClaudeDeviceLimitMode            string                 `json:"claude_device_limit_mode"`
	ClaudeDeviceBaseLimit            int                    `json:"claude_device_base_limit"`
	ClaudeEntrypointPolicy           string                 `json:"claude_entrypoint_policy"`
	ClaudeEntrypointAllowlist        []string               `json:"claude_entrypoint_allowlist"`
}

// APIKeyAuthCacheEntry 缓存条目，支持负缓存
type APIKeyAuthCacheEntry struct {
	NotFound bool                `json:"not_found"`
	Snapshot *APIKeyAuthSnapshot `json:"snapshot,omitempty"`
}
