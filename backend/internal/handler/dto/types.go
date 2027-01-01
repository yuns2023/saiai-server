package dto

import (
	"time"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

type User struct {
	ID             int64        `json:"id"`
	Email          string       `json:"email"`
	Username       string       `json:"username"`
	Role           string       `json:"role"`
	Balance        float64      `json:"balance"`
	Concurrency    int          `json:"concurrency"`
	Status         string       `json:"status"`
	AllowedGroups  []int64      `json:"allowed_groups"`
	CreatedAt      time.Time    `json:"created_at"`
	UpdatedAt      time.Time    `json:"updated_at"`
	EffectiveLevel *AccessLevel `json:"effective_level,omitempty"`

	APIKeys       []APIKey           `json:"api_keys,omitempty"`
	Subscriptions []UserSubscription `json:"subscriptions,omitempty"`
}

// AdminUser 是管理员接口使用的 user DTO（包含敏感/内部字段）。
// 注意：普通用户接口不得返回 notes 等管理员备注信息。
type AdminUser struct {
	InputRiskAlerts *service.InputRiskAlertSummary `json:"input_risk_alerts"`
	User
	IsTrusted             bool `json:"is_trusted"`
	ClaudeDeviceBaseLimit int  `json:"claude_device_base_limit"`

	Notes                           string       `json:"notes"`
	PaygDiscountMultiplier          float64      `json:"payg_discount_multiplier"`
	EffectivePaygDiscountMultiplier float64      `json:"effective_payg_discount_multiplier"`
	PaygDiscountOverrideEnabled     bool         `json:"payg_discount_override_enabled"`
	AutoLevel                       *AccessLevel `json:"auto_level,omitempty"`
	ManualLevel                     *AccessLevel `json:"manual_level,omitempty"`
	// GroupRates 用户专属分组倍率配置
	// map[groupID]rateMultiplier
	GroupRates map[int64]float64 `json:"group_rates,omitempty"`
	// InvitedByUserID is the owner of the invitation code used at sign-up (nil = admin code
	// or no code). InvitedBy carries the inviter's email where the handler resolved it.
	InvitedByUserID *int64          `json:"invited_by_user_id"`
	InvitedBy       *InviterSummary `json:"invited_by,omitempty"`
}

// InviterSummary names the user behind an invitation; Deleted marks soft-deleted accounts.
// RewardsGranted30d / RewardsGrantedTotal: invite rewards granted to this user (both
// sides paid) in the rolling 30 days / ever; omitted when unknown.
type InviterSummary struct {
	ID                  int64  `json:"id"`
	Email               string `json:"email"`
	Deleted             bool   `json:"deleted"`
	RewardsGranted30d   *int   `json:"rewards_granted_30d,omitempty"`
	RewardsGrantedTotal *int   `json:"rewards_granted_total,omitempty"`
}

type APIKey struct {
	SmartSwitchPaygUsed float64                      `json:"smart_switch_payg_used"`
	SmartSwitch         *domain.KeySmartSwitchPolicy `json:"smart_switch,omitempty"`
	ID                  int64                        `json:"id"`
	UserID              int64                        `json:"user_id"`
	Key                 string                       `json:"key"`
	Name                string                       `json:"name"`
	GroupID             *int64                       `json:"group_id"`
	// MarketMaxRate: the cap for a free pricing tier (decimal string, null = none).
	MarketMaxRate *string `json:"market_max_rate"`
	// ResaleRate: the per-key resale price (decimal string "0.3000", null =
	// ordinary key). Read-only; admin edits never write it.
	ResaleRate  *string    `json:"resale_rate"`
	Status      string     `json:"status"`
	IPWhitelist []string   `json:"ip_whitelist"`
	IPBlacklist []string   `json:"ip_blacklist"`
	LastUsedAt  *time.Time `json:"last_used_at"`
	Quota       float64    `json:"quota"`      // Quota limit in USD (0 = unlimited)
	QuotaUsed   float64    `json:"quota_used"` // Used quota amount in USD
	ExpiresAt   *time.Time `json:"expires_at"` // Expiration time (nil = never expires)
	// Expired: expires_at has passed by the server clock (APIKey.IsExpired).
	// Status keeps its stored value; the gateway rejects expired keys.
	Expired        bool      `json:"expired"`
	MaxConcurrency int       `json:"max_concurrency"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`

	// Rate limit fields
	RateLimit5h   float64    `json:"rate_limit_5h"`
	RateLimit1d   float64    `json:"rate_limit_1d"`
	RateLimit7d   float64    `json:"rate_limit_7d"`
	Usage5h       float64    `json:"usage_5h"`
	Usage1d       float64    `json:"usage_1d"`
	Usage7d       float64    `json:"usage_7d"`
	Window5hStart *time.Time `json:"window_5h_start"`
	Window1dStart *time.Time `json:"window_1d_start"`
	Window7dStart *time.Time `json:"window_7d_start"`
	Reset5hAt     *time.Time `json:"reset_5h_at,omitempty"`
	Reset1dAt     *time.Time `json:"reset_1d_at,omitempty"`
	Reset7dAt     *time.Time `json:"reset_7d_at,omitempty"`

	User  *User  `json:"user,omitempty"`
	Group *Group `json:"group,omitempty"`
}

type Group struct {
	ID                 int64   `json:"id"`
	Name               string  `json:"name"`
	Description        string  `json:"description"`
	Platform           string  `json:"platform"`
	RateMultiplier     float64 `json:"rate_multiplier"`
	IsExclusive        bool    `json:"is_exclusive"`
	ShowAccountQuota   bool    `json:"show_account_quota"`
	HostedUsageEnabled bool    `json:"hosted_usage_enabled"`
	MarketTier         bool    `json:"market_tier"`
	// MarketPricing: "fixed" | "ask" (free pricing tier); MarketAskMin/Max/
	// Step: the ask range as decimal strings (null on fixed groups).
	MarketPricing   string       `json:"market_pricing"`
	MarketAskMin    *string      `json:"market_ask_min"`
	MarketAskMax    *string      `json:"market_ask_max"`
	MarketAskStep   *string      `json:"market_ask_step"`
	Status          string       `json:"status"`
	RequiredLevelID *int64       `json:"required_level_id"`
	RequiredLevel   *AccessLevel `json:"required_level,omitempty"`

	// ModelRateMultipliers: per-model billing multiples applied after the
	// group/deal rate (e.g. {"claude-fable-*": 2.5}). Always an object ({}
	// when none) so buyers can tell "no multiples" from an older server.
	// Public views carry only multiples that can apply (none on hosted
	// groups, none for fully blocked models); AdminGroup overrides it with
	// the full configuration.
	ModelRateMultipliers map[string]float64 `json:"model_rate_multipliers"`

	SubscriptionType string   `json:"subscription_type"`
	FiveHourLimitUSD *float64 `json:"five_hour_limit_usd"`
	DailyLimitUSD    *float64 `json:"daily_limit_usd"`
	WeeklyLimitUSD   *float64 `json:"weekly_limit_usd"`
	MonthlyLimitUSD  *float64 `json:"monthly_limit_usd"`

	// Claude Code 客户端限制
	ClaudeCodeOnly                 bool   `json:"claude_code_only"`
	AllowClaudeContext1MBeta       bool   `json:"allow_claude_context_1m_beta"`
	ClaudeOAuthRequestGateDisabled bool   `json:"claude_oauth_request_gate_disabled"`
	DisableLongSessionFailover     bool   `json:"disable_long_session_failover"`
	ClaudeEnvironmentMode          string `json:"claude_environment_mode"`
	ClaudeEnvironmentRewrite       bool   `json:"claude_environment_rewrite"`
	FallbackGroupID                *int64 `json:"fallback_group_id"`
	// 无效请求兜底分组
	FallbackGroupIDOnInvalidRequest *int64 `json:"fallback_group_id_on_invalid_request"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type AccessLevel struct {
	ID                     int64     `json:"id"`
	Name                   string    `json:"name"`
	Rank                   int       `json:"rank"`
	BalanceThreshold       float64   `json:"balance_threshold"`
	PaygDiscountMultiplier float64   `json:"payg_discount_multiplier"`
	CreatedAt              time.Time `json:"created_at"`
	UpdatedAt              time.Time `json:"updated_at"`
}

// AdminGroup 是管理员接口使用的 group DTO（包含敏感/内部字段）。
// 注意：普通用户接口不得返回 model_routing/blocked_model_patterns/account_count/account_groups 等内部信息。
type AdminGroup struct {
	Group

	// 统计用订阅实收倍率（元/$1 订阅额度）；null=未配置。仅管理员可见。
	SubscriptionRevenueRate *float64 `json:"subscription_revenue_rate"`
	// MarketPlan: the plan (套餐) slug of a market tier (null = none).
	MarketPlan *string `json:"market_plan"`
	// HostedOwnerUserID / HostedOwnerEmail: the user whose hosted group this
	// is (hosted_owner_groups); null for other groups. HostedOwnerLoaded is
	// false when that lookup failed (null then means "unknown", not "none").
	// Set by the admin group handlers only, never part of the public Group.
	HostedOwnerUserID *int64  `json:"hosted_owner_user_id"`
	HostedOwnerEmail  *string `json:"hosted_owner_email"`
	HostedOwnerLoaded bool    `json:"hosted_owner_loaded"`

	InputModerationEnabled           bool                           `json:"input_moderation_enabled"`
	InputModerationAutoDisableUser   bool                           `json:"input_moderation_auto_disable_user"`
	InputModerationCategories        []string                       `json:"input_moderation_categories"`
	InputModerationActionMode        string                         `json:"input_moderation_action_mode"`
	InputModerationCooldownMinutes   int                            `json:"input_moderation_cooldown_minutes"`
	InputModerationDisableAfterHits  int                            `json:"input_moderation_disable_after_hits"`
	InputModerationStrikeWindowHours int                            `json:"input_moderation_strike_window_hours"`
	InputModerationDedupeMinutes     int                            `json:"input_moderation_dedupe_minutes"`
	InputModerationPolicy            *service.InputModerationPolicy `json:"input_moderation_policy,omitempty"`
	InputModerationMinConfidence     int                            `json:"input_moderation_min_confidence"`
	CodexClientPolicy                string                         `json:"codex_client_policy"`
	CodexCNTimezoneGuard             bool                           `json:"codex_cn_timezone_guard"`
	CodexTimezoneAction              string                         `json:"codex_timezone_action"`
	ClientAttestationPolicy          string                         `json:"client_attestation_policy"`
	ClaudeDeviceLimitMode            string                         `json:"claude_device_limit_mode"`
	ClaudeDeviceBaseLimit            int                            `json:"claude_device_base_limit"`
	ClaudeEntrypointPolicy           string                         `json:"claude_entrypoint_policy"`
	ClaudeEntrypointAllowlist        []string                       `json:"claude_entrypoint_allowlist"`

	// 模型路由配置（仅 anthropic 平台使用）
	ModelRouting        map[string][]int64 `json:"model_routing"`
	ModelRoutingEnabled bool               `json:"model_routing_enabled"`
	// 分组模型拒绝列表（仅管理员可见）
	BlockedModelPatterns []string `json:"blocked_model_patterns"`
	// model_rate_multipliers is serialized by the embedded public Group.
	AccountGroups           []AccountGroup `json:"account_groups,omitempty"`
	AccountCount            int64          `json:"account_count,omitempty"`
	ActiveAccountCount      int64          `json:"active_account_count,omitempty"`
	RateLimitedAccountCount int64          `json:"rate_limited_account_count,omitempty"`

	// 分组排序
	SortOrder int `json:"sort_order"`
}

type Account struct {
	CarpoolUserIDs []int64                    `json:"carpool_user_ids"`
	CarpoolAPIKeys []service.CarpoolAPIKeyRef `json:"carpool_api_keys"`
	ID             int64                      `json:"id"`
	Name           string                     `json:"name"`
	Notes          *string                    `json:"notes"`
	Platform       string                     `json:"platform"`
	Type           string                     `json:"type"`
	Credentials    map[string]any             `json:"credentials"`
	Extra          map[string]any             `json:"extra"`
	ProxyID        *int64                     `json:"proxy_id"`
	Concurrency    int                        `json:"concurrency"`
	LoadFactor     *int                       `json:"load_factor,omitempty"`
	// Hosted self-onboarding (admin views): owner pause / removal request,
	// created from a user application, and no known upstream identity
	// (duplicates of such an account cannot be detected).
	OwnerPausedAt            *time.Time `json:"owner_paused_at"`
	OwnerWithdrawRequestedAt *time.Time `json:"owner_withdraw_requested_at"`
	SelfOnboarded            bool       `json:"self_onboarded"`
	IdentityUnknown          bool       `json:"identity_unknown"`
	// ClaudePlanKind: the owner-declared real Claude plan (label only;
	// admin views). null = not labelled.
	ClaudePlanKind *string `json:"claude_plan_kind"`
	// HostedPlanKind: the owner-declared real plan across all hosted
	// platforms (Claude / Codex / Antigravity / Grok; label only).
	HostedPlanKind *string `json:"hosted_plan_kind"`

	// OwnerUserID / OwnerEmail: hosted owner (admin views only).
	OwnerUserID            *int64     `json:"owner_user_id"`
	OwnerEmail             *string    `json:"owner_email"`
	Priority               int        `json:"priority"`
	RateMultiplier         float64    `json:"rate_multiplier"`
	PaygDiscountMultiplier float64    `json:"payg_discount_multiplier"`
	Status                 string     `json:"status"`
	ErrorMessage           string     `json:"error_message"`
	ErrorAt                *time.Time `json:"error_at"`
	LastUsedAt             *time.Time `json:"last_used_at"`
	ExpiresAt              *int64     `json:"expires_at"`
	AutoPauseOnExpired     bool       `json:"auto_pause_on_expired"`
	CreatedAt              time.Time  `json:"created_at"`
	UpdatedAt              time.Time  `json:"updated_at"`

	Schedulable bool `json:"schedulable"`

	RateLimitedAt    *time.Time `json:"rate_limited_at"`
	RateLimitResetAt *time.Time `json:"rate_limit_reset_at"`
	OverloadUntil    *time.Time `json:"overload_until"`

	TempUnschedulableUntil  *time.Time `json:"temp_unschedulable_until"`
	TempUnschedulableReason string     `json:"temp_unschedulable_reason"`

	SessionWindowStart  *time.Time `json:"session_window_start"`
	SessionWindowEnd    *time.Time `json:"session_window_end"`
	SessionWindowStatus string     `json:"session_window_status"`

	// 5h窗口费用控制（仅 Anthropic OAuth/SetupToken 账号有效）
	// 从 extra 字段提取，方便前端显示和编辑
	WindowCostLimit         *float64 `json:"window_cost_limit,omitempty"`
	WindowCostStickyReserve *float64 `json:"window_cost_sticky_reserve,omitempty"`

	// 会话数量控制（仅 Anthropic OAuth/SetupToken 账号有效）
	// 从 extra 字段提取，方便前端显示和编辑
	MaxSessions           *int `json:"max_sessions,omitempty"`
	SessionIdleTimeoutMin *int `json:"session_idle_timeout_minutes,omitempty"`

	// RPM 限制（仅 Anthropic OAuth/SetupToken 账号有效）
	// 从 extra 字段提取，方便前端显示和编辑
	BaseRPM          *int    `json:"base_rpm,omitempty"`
	RPMStrategy      *string `json:"rpm_strategy,omitempty"`
	RPMStickyBuffer  *int    `json:"rpm_sticky_buffer,omitempty"`
	UserMsgQueueMode *string `json:"user_msg_queue_mode,omitempty"`

	// TLS指纹伪装（仅 Anthropic OAuth/SetupToken 账号有效）
	// 从 extra 字段提取，方便前端显示和编辑
	EnableTLSFingerprint *bool `json:"enable_tls_fingerprint,omitempty"`

	// 会话ID伪装（仅 Anthropic OAuth/SetupToken 账号有效）
	// 启用后将在15分钟内固定 metadata.user_id 中的 session ID
	// 从 extra 字段提取，方便前端显示和编辑
	EnableSessionIDMasking *bool `json:"session_id_masking_enabled,omitempty"`

	// 缓存 TTL 强制替换（仅 Anthropic OAuth/SetupToken 账号有效）
	// 启用后将所有 cache creation tokens 归入指定的 TTL 类型计费
	CacheTTLOverrideEnabled *bool   `json:"cache_ttl_override_enabled,omitempty"`
	CacheTTLOverrideTarget  *string `json:"cache_ttl_override_target,omitempty"`

	// Claude OAuth 模式配置（仅 Anthropic OAuth/SetupToken 账号有效）
	ClaudeOAuthMode                              *string  `json:"claude_oauth_mode,omitempty"`
	ClaudeOAuthCarpoolDeviceLimit                *int     `json:"claude_oauth_carpool_device_limit,omitempty"`
	ClaudeOAuthCarpoolUnlimitedDevices           *bool    `json:"claude_oauth_carpool_unlimited_devices,omitempty"`
	ClaudeOAuthCarpoolAutoExpand                 *bool    `json:"claude_oauth_carpool_auto_expand_enabled,omitempty"`
	ClaudeOAuthCarpoolGroupDeviceIDs             *bool    `json:"claude_oauth_carpool_group_device_ids,omitempty"`
	ClaudeOAuthSharedBucketCount                 *int     `json:"claude_oauth_shared_bucket_count,omitempty"`
	ClaudeOAuth5hRateLimitPercent                *float64 `json:"claude_oauth_5h_rate_limit_threshold_percent,omitempty"`
	ClaudeOAuth5hNewSessionGuardEnabled          *bool    `json:"claude_oauth_5h_new_session_guard_enabled,omitempty"`
	ClaudeOAuth5hNewSessionGuardThresholdPercent *float64 `json:"claude_oauth_5h_new_session_guard_threshold_percent,omitempty"`
	ClaudeOAuthFixedDeviceID                     *string  `json:"claude_oauth_fixed_device_id,omitempty"`
	ClaudeOAuthFixedHeadersText                  *string  `json:"claude_oauth_fixed_headers_text,omitempty"`
	ClaudeOAuthFixedHeadersEnabled               *bool    `json:"claude_oauth_fixed_headers_enabled,omitempty"`
	ClaudeOAuthSingleDeviceAdmissionEnabled      *bool    `json:"claude_oauth_single_device_admission_enabled,omitempty"`
	ClaudeOAuthSingleDeviceAdmissionLimit        *int     `json:"claude_oauth_single_device_admission_limit,omitempty"`
	ClaudeOAuthSingleDeviceAdmissionTarget       *int     `json:"claude_oauth_single_device_admission_target,omitempty"`
	ClaudeOAuthSingleDeviceAdmissionAutoExpand   *bool    `json:"claude_oauth_single_device_admission_auto_expand_enabled,omitempty"`

	// OpenAI OAuth Codex installation-id rewrite mode (passthrough/platform/device)
	OpenAICodexInstallationIDMode string `json:"openai_codex_installation_id_mode,omitempty"`
	// OpenAI OAuth Codex User-Agent policy (off/normalize/fixed) and fixed OS preset (linux/windows/macos)
	OpenAICodexUAMode        string `json:"openai_codex_ua_mode,omitempty"`
	OpenAICodexUAFixedPreset string `json:"openai_codex_ua_fixed_preset,omitempty"`

	// Client OS routing policy (Anthropic OAuth/setup-token and non-relay OpenAI OAuth)
	ClientOSRoutingMode    string   `json:"client_os_routing_mode,omitempty"`
	ClientOSRoutingTargets []string `json:"client_os_routing_targets,omitempty"`

	// API Key 账号配额限制
	QuotaLimit       *float64 `json:"quota_limit,omitempty"`
	QuotaUsed        *float64 `json:"quota_used,omitempty"`
	QuotaDailyLimit  *float64 `json:"quota_daily_limit,omitempty"`
	QuotaDailyUsed   *float64 `json:"quota_daily_used,omitempty"`
	QuotaWeeklyLimit *float64 `json:"quota_weekly_limit,omitempty"`
	QuotaWeeklyUsed  *float64 `json:"quota_weekly_used,omitempty"`

	// 配额固定时间重置配置
	QuotaDailyResetMode  *string `json:"quota_daily_reset_mode,omitempty"`
	QuotaDailyResetHour  *int    `json:"quota_daily_reset_hour,omitempty"`
	QuotaWeeklyResetMode *string `json:"quota_weekly_reset_mode,omitempty"`
	QuotaWeeklyResetDay  *int    `json:"quota_weekly_reset_day,omitempty"`
	QuotaWeeklyResetHour *int    `json:"quota_weekly_reset_hour,omitempty"`
	QuotaResetTimezone   *string `json:"quota_reset_timezone,omitempty"`
	QuotaDailyResetAt    *string `json:"quota_daily_reset_at,omitempty"`
	QuotaWeeklyResetAt   *string `json:"quota_weekly_reset_at,omitempty"`

	// MarketListing: the owner's listed market share (admin views only; null
	// when not listed). Read-only here: managed in 共享设置, never part of
	// group_ids/groups (those are the admin bindings).
	MarketListing *AccountMarketListing `json:"market_listing"`

	Proxy         *Proxy         `json:"proxy,omitempty"`
	AccountGroups []AccountGroup `json:"account_groups,omitempty"`

	GroupIDs []int64  `json:"group_ids,omitempty"`
	Groups   []*Group `json:"groups,omitempty"`
}

// AccountMarketListing is the admin read-only projection of a listed market
// share: status is always "listed"; ask_rate is null in fixed-price tiers.
// It deliberately omits the listing's owner and version.
type AccountMarketListing struct {
	GroupID int64   `json:"group_id"`
	Status  string  `json:"status"`
	AskRate *string `json:"ask_rate"`
}

type AccountGroup struct {
	AccountID int64     `json:"account_id"`
	GroupID   int64     `json:"group_id"`
	Priority  int       `json:"priority"`
	CreatedAt time.Time `json:"created_at"`

	Account *Account `json:"account,omitempty"`
	Group   *Group   `json:"group,omitempty"`
}

type Proxy struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	Protocol  string    `json:"protocol"`
	Host      string    `json:"host"`
	Port      int       `json:"port"`
	Username  string    `json:"username"`
	Password  string    `json:"-"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type ProxyWithAccountCount struct {
	Proxy
	AccountCount   int64  `json:"account_count"`
	LatencyMs      *int64 `json:"latency_ms,omitempty"`
	LatencyStatus  string `json:"latency_status,omitempty"`
	LatencyMessage string `json:"latency_message,omitempty"`
	IPAddress      string `json:"ip_address,omitempty"`
	Country        string `json:"country,omitempty"`
	CountryCode    string `json:"country_code,omitempty"`
	Region         string `json:"region,omitempty"`
	City           string `json:"city,omitempty"`
	QualityStatus  string `json:"quality_status,omitempty"`
	QualityScore   *int   `json:"quality_score,omitempty"`
	QualityGrade   string `json:"quality_grade,omitempty"`
	QualitySummary string `json:"quality_summary,omitempty"`
	QualityChecked *int64 `json:"quality_checked,omitempty"`
}

// AdminProxy 是管理员接口使用的 proxy DTO（包含密码等敏感字段）。
// 注意：普通接口不得使用此 DTO。
type AdminProxy struct {
	Proxy
	Password string `json:"password,omitempty"`
}

// AdminProxyWithAccountCount 是管理员接口使用的带账号统计的 proxy DTO。
type AdminProxyWithAccountCount struct {
	AdminProxy
	AccountCount   int64  `json:"account_count"`
	LatencyMs      *int64 `json:"latency_ms,omitempty"`
	LatencyStatus  string `json:"latency_status,omitempty"`
	LatencyMessage string `json:"latency_message,omitempty"`
	IPAddress      string `json:"ip_address,omitempty"`
	Country        string `json:"country,omitempty"`
	CountryCode    string `json:"country_code,omitempty"`
	Region         string `json:"region,omitempty"`
	City           string `json:"city,omitempty"`
	QualityStatus  string `json:"quality_status,omitempty"`
	QualityScore   *int   `json:"quality_score,omitempty"`
	QualityGrade   string `json:"quality_grade,omitempty"`
	QualitySummary string `json:"quality_summary,omitempty"`
	QualityChecked *int64 `json:"quality_checked,omitempty"`
}

type ProxyAccountSummary struct {
	ID       int64   `json:"id"`
	Name     string  `json:"name"`
	Platform string  `json:"platform"`
	Type     string  `json:"type"`
	Notes    *string `json:"notes,omitempty"`

	Status                 string         `json:"status"`
	Schedulable            bool           `json:"schedulable"`
	ErrorMessage           string         `json:"error_message"`
	ErrorAt                *time.Time     `json:"error_at"`
	RateLimitResetAt       *time.Time     `json:"rate_limit_reset_at"`
	OverloadUntil          *time.Time     `json:"overload_until"`
	TempUnschedulableUntil *time.Time     `json:"temp_unschedulable_until"`
	Extra                  map[string]any `json:"extra,omitempty"`
}

type RedeemCode struct {
	ID        int64      `json:"id"`
	Code      string     `json:"code"`
	Type      string     `json:"type"`
	Value     float64    `json:"value"`
	Status    string     `json:"status"`
	UsedBy    *int64     `json:"used_by"`
	UsedAt    *time.Time `json:"used_at"`
	CreatedAt time.Time  `json:"created_at"`

	GroupID      *int64 `json:"group_id"`
	ValidityDays int    `json:"validity_days"`

	// Notes is only populated for admin operation records (admin_balance,
	// admin_concurrency, admin_sub_*) so users can see why an admin changed
	// their account
	Notes *string `json:"notes,omitempty"`

	User  *User  `json:"user,omitempty"`
	Group *Group `json:"group,omitempty"`
}

// AdminRedeemCode 是管理员接口使用的 redeem code DTO（包含 notes 等字段）。
// 注意：普通用户接口不得返回 notes 等内部信息。
type AdminRedeemCode struct {
	RedeemCode

	Notes string `json:"notes"`
	// OwnerUserID is the user who generated an invitation code (nil = admin-generated).
	OwnerUserID *int64          `json:"owner_user_id"`
	Owner       *InviterSummary `json:"owner,omitempty"`
	// BatchID / OnePerUser: the "one per user" batch of the code (nil /
	// false for codes generated without the limit).
	BatchID    *string `json:"batch_id"`
	OnePerUser bool    `json:"one_per_user"`
}

// UsageLog 是普通用户接口使用的 usage log DTO（不包含管理员字段）。
type UsageLog struct {
	SmartSwitch            *domain.KeySmartSwitchTrace `json:"smart_switch,omitempty"`
	ID                     int64                       `json:"id"`
	UserID                 int64                       `json:"user_id"`
	APIKeyID               int64                       `json:"api_key_id"`
	RequestID              string                      `json:"request_id"`
	SessionID              *string                     `json:"session_id,omitempty"`
	Model                  string                      `json:"model"`
	BillingUnit            string                      `json:"billing_unit,omitempty"`
	TokenUsageSource       string                      `json:"token_usage_source,omitempty"`
	ChatTier               string                      `json:"chat_tier,omitempty"`
	NativeChatTurnCostUSD  *float64                    `json:"native_chat_turn_cost_usd,omitempty"`
	NativeChatImageCostUSD *float64                    `json:"native_chat_image_cost_usd,omitempty"`
	// ServiceTier records the OpenAI service tier used for billing, e.g. "priority" / "flex".
	ServiceTier *string `json:"service_tier,omitempty"`
	// ReasoningEffort is the request's reasoning effort level.
	ReasoningEffort *string `json:"reasoning_effort,omitempty"`
	// ReasoningEffortEffective is a display/query enrichment. It preserves
	// ReasoningEffort when present, or may inherit from a nearby primary request.
	ReasoningEffortEffective *string `json:"reasoning_effort_effective,omitempty"`
	ReasoningEffortInherited bool    `json:"reasoning_effort_inherited,omitempty"`
	// InboundEndpoint is the client-facing API endpoint path, e.g. /v1/chat/completions.
	InboundEndpoint *string `json:"inbound_endpoint,omitempty"`

	GroupID        *int64 `json:"group_id"`
	SubscriptionID *int64 `json:"subscription_id"`

	InputTokens         int `json:"input_tokens"`
	OutputTokens        int `json:"output_tokens"`
	CacheCreationTokens int `json:"cache_creation_tokens"`
	CacheReadTokens     int `json:"cache_read_tokens"`

	CacheCreation5mTokens int `json:"cache_creation_5m_tokens"`
	CacheCreation1hTokens int `json:"cache_creation_1h_tokens"`

	InputCost                     float64  `json:"input_cost"`
	OutputCost                    float64  `json:"output_cost"`
	CacheCreationCost             float64  `json:"cache_creation_cost"`
	CacheCreation5mCost           float64  `json:"cache_creation_5m_cost"`
	CacheCreation1hCost           float64  `json:"cache_creation_1h_cost"`
	CacheReadCost                 float64  `json:"cache_read_cost"`
	TotalCost                     float64  `json:"total_cost"`
	ActualCost                    float64  `json:"actual_cost"`
	MeteredCost                   *float64 `json:"metered_cost,omitempty"`
	RateMultiplier                float64  `json:"rate_multiplier"`
	ModelRateMultiplier           *float64 `json:"model_rate_multiplier,omitempty"`
	AccountPaygDiscountMultiplier *float64 `json:"account_payg_discount_multiplier,omitempty"`
	UserPaygDiscountMultiplier    *float64 `json:"user_payg_discount_multiplier,omitempty"`
	// MarketPricingMode: "ask" | "fixed" for a sale through the sharing
	// market, null otherwise. On an "ask" row rate_multiplier is the locked
	// ask (成交价).
	MarketPricingMode *string `json:"market_pricing_mode"`

	BillingType  int8   `json:"billing_type"`
	RequestType  string `json:"request_type"`
	Stream       bool   `json:"stream"`
	OpenAIWSMode bool   `json:"openai_ws_mode"`
	DurationMs   *int   `json:"duration_ms"`
	FirstTokenMs *int   `json:"first_token_ms"`

	// 图片生成字段
	ImageCount int     `json:"image_count"`
	ImageSize  *string `json:"image_size"`
	MediaType  *string `json:"media_type"`

	// User-Agent
	UserAgent *string `json:"user_agent"`

	// Cache TTL Override 标记
	CacheTTLOverridden bool `json:"cache_ttl_overridden"`

	CreatedAt time.Time `json:"created_at"`

	User         *User             `json:"user,omitempty"`
	APIKey       *APIKey           `json:"api_key,omitempty"`
	Group        *Group            `json:"group,omitempty"`
	Subscription *UserSubscription `json:"subscription,omitempty"`

	// PricingSnapshot is the trimmed user view. AdminUsageLog declares its own
	// full pricing_snapshot at a shallower depth, which wins in its JSON.
	PricingSnapshot *UserPricingSnapshot `json:"pricing_snapshot,omitempty"`
}

// UserPricingSnapshot is the user-visible part of a usage row's pricing
// snapshot: only the evidence needed to explain a long-context surcharge and
// the billed service tier. It deliberately omits reference/effective unit
// prices, model aliases/overrides, billed/resolved models and the price
// source, which stay admin-only on AdminUsageLog.PricingSnapshot.
type UserPricingSnapshot struct {
	ServiceTier                string                      `json:"service_tier,omitempty"`
	PriorityBilledAsStandard   bool                        `json:"priority_billed_as_standard,omitempty"`
	LongContext                *service.LongContextPricing `json:"long_context,omitempty"`
	LongContextThreshold       int                         `json:"long_context_threshold,omitempty"`
	LongContextExtraMultiplier float64                     `json:"long_context_extra_multiplier,omitempty"`
	Effective                  *UserLongContextPolicy      `json:"effective,omitempty"`
}

// UserLongContextPolicy is the long-context tier of the effective model price.
type UserLongContextPolicy struct {
	LongContextThreshold            int     `json:"long_context_threshold,omitempty"`
	LongContextInputMultiplier      float64 `json:"long_context_input_multiplier,omitempty"`
	LongContextOutputMultiplier     float64 `json:"long_context_output_multiplier,omitempty"`
	LongContextCacheReadMultiplier  float64 `json:"long_context_cache_read_multiplier,omitempty"`
	LongContextCacheWriteMultiplier float64 `json:"long_context_cache_write_multiplier,omitempty"`
}

// AdminUsageLog 是管理员接口使用的 usage log DTO（包含管理员字段）。
type AdminUsageLog struct {
	ModerationEvents      []service.UsageModerationEvent `json:"moderation_events,omitempty"`
	ModerationResult      *service.InputModerationResult `json:"moderation_result,omitempty"`
	ModerationUnavailable bool                           `json:"moderation_unavailable,omitempty"`
	UsageLog
	PricingSnapshot *service.PricingSnapshot `json:"pricing_snapshot,omitempty"`

	// AccountRateMultiplier 账号计费倍率快照（nil 表示按 1.0 处理）
	AccountRateMultiplier *float64 `json:"account_rate_multiplier"`

	// IPAddress 用户请求 IP（仅管理员可见）
	IPAddress *string `json:"ip_address,omitempty"`

	// StopReason 上游 Anthropic 原生 stop_reason（仅管理员可见；null 表示未记录/不适用）
	StopReason *string `json:"stop_reason"`

	// HasRefusalAudit 表示该条拒答记录存在尚未过期的加密审查摘要（仅管理员可见）
	HasRefusalAudit bool `json:"has_refusal_audit,omitempty"`

	// RequestBodyBytes 客户端入站请求体字节数（仅管理员可见；null 表示未知/旧记录）
	RequestBodyBytes *int64 `json:"request_body_bytes"`

	// RequestDecodedBodyBytes 解压后的请求体字节数（仅 Claude Messages；仅管理员可见；null 表示未记录）
	RequestDecodedBodyBytes *int64 `json:"request_decoded_body_bytes"`

	// ClientAttestation SAIAI 客户端校验状态（1 通过 … 8 未校验；null 表示未采集；仅管理员可见）
	ClientAttestation *int16 `json:"client_attestation"`

	// ClientEntrypoint Claude 入口告警（观察模式下不合规但已放行；null 表示无告警；仅管理员可见）
	ClientEntrypoint *service.ClientEntrypointFlag `json:"client_entrypoint"`

	// AccountID / UpstreamModel / UpstreamEndpoint describe upstream routing
	// (account, model after mapping, normalized upstream path); admin only.
	// UpstreamModel is omitted when no mapping was applied.
	AccountID        int64   `json:"account_id"`
	UpstreamModel    *string `json:"upstream_model,omitempty"`
	UpstreamEndpoint *string `json:"upstream_endpoint,omitempty"`

	// Account 最小账号信息（避免泄露敏感字段）
	Account *AccountSummary `json:"account,omitempty"`

	// SessionAccountCount / SessionAccounts expose whether the same session used
	// multiple upstream accounts in the current query window.
	SessionAccountCount int              `json:"session_account_count,omitempty"`
	SessionAccounts     []AccountSummary `json:"session_accounts,omitempty"`
	FailoverEvents      []FailoverEvent  `json:"failover_events,omitempty"`
}

type FailoverEvent struct {
	SourceAccount AccountSummary `json:"source_account"`
	StatusCode    int            `json:"status_code,omitempty"`
	ErrorType     string         `json:"error_type,omitempty"`
	ErrorSource   string         `json:"error_source,omitempty"`
	Message       string         `json:"message,omitempty"`
	Detail        string         `json:"detail,omitempty"`
	CreatedAt     time.Time      `json:"created_at"`
}

type UsageCleanupFilters struct {
	StartTime   time.Time `json:"start_time"`
	EndTime     time.Time `json:"end_time"`
	UserID      *int64    `json:"user_id,omitempty"`
	APIKeyID    *int64    `json:"api_key_id,omitempty"`
	AccountID   *int64    `json:"account_id,omitempty"`
	GroupID     *int64    `json:"group_id,omitempty"`
	Model       *string   `json:"model,omitempty"`
	RequestType *string   `json:"request_type,omitempty"`
	Stream      *bool     `json:"stream,omitempty"`
	BillingType *int8     `json:"billing_type,omitempty"`
}

type UsageCleanupTask struct {
	ID           int64               `json:"id"`
	Status       string              `json:"status"`
	Filters      UsageCleanupFilters `json:"filters"`
	CreatedBy    int64               `json:"created_by"`
	DeletedRows  int64               `json:"deleted_rows"`
	ErrorMessage *string             `json:"error_message,omitempty"`
	CanceledBy   *int64              `json:"canceled_by,omitempty"`
	CanceledAt   *time.Time          `json:"canceled_at,omitempty"`
	StartedAt    *time.Time          `json:"started_at,omitempty"`
	FinishedAt   *time.Time          `json:"finished_at,omitempty"`
	CreatedAt    time.Time           `json:"created_at"`
	UpdatedAt    time.Time           `json:"updated_at"`
}

// AccountSummary is a minimal account info for usage log display.
// It intentionally excludes sensitive fields like Credentials, Proxy, etc.
type AccountSummary struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type Setting struct {
	ID        int64     `json:"id"`
	Key       string    `json:"key"`
	Value     string    `json:"value"`
	UpdatedAt time.Time `json:"updated_at"`
}

type UserSubscription struct {
	ID      int64 `json:"id"`
	UserID  int64 `json:"user_id"`
	GroupID int64 `json:"group_id"`

	StartsAt  time.Time `json:"starts_at"`
	ExpiresAt time.Time `json:"expires_at"`
	Status    string    `json:"status"`

	DailyWindowStart    *time.Time `json:"daily_window_start"`
	WeeklyWindowStart   *time.Time `json:"weekly_window_start"`
	MonthlyWindowStart  *time.Time `json:"monthly_window_start"`
	FiveHourWindowStart *time.Time `json:"five_hour_window_start"`

	DailyUsageUSD    float64 `json:"daily_usage_usd"`
	WeeklyUsageUSD   float64 `json:"weekly_usage_usd"`
	MonthlyUsageUSD  float64 `json:"monthly_usage_usd"`
	FiveHourUsageUSD float64 `json:"five_hour_usage_usd"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`

	User  *User  `json:"user,omitempty"`
	Group *Group `json:"group,omitempty"`
}

// AdminUserSubscription 是管理员接口使用的订阅 DTO（包含分配信息/备注等字段）。
// 注意：普通用户接口不得返回 assigned_by/assigned_at/notes/assigned_by_user 等管理员字段。
type AdminUserSubscription struct {
	UserSubscription

	AssignedBy *int64    `json:"assigned_by"`
	AssignedAt time.Time `json:"assigned_at"`
	Notes      string    `json:"notes"`

	AssignedByUser *User `json:"assigned_by_user,omitempty"`
}

type BulkAssignResult struct {
	SuccessCount  int                     `json:"success_count"`
	CreatedCount  int                     `json:"created_count"`
	ReusedCount   int                     `json:"reused_count"`
	FailedCount   int                     `json:"failed_count"`
	Subscriptions []AdminUserSubscription `json:"subscriptions"`
	Errors        []string                `json:"errors"`
	Statuses      map[string]string       `json:"statuses,omitempty"`
}

// PromoCode 注册优惠码
type PromoCode struct {
	ID          int64      `json:"id"`
	Code        string     `json:"code"`
	BonusAmount float64    `json:"bonus_amount"`
	MaxUses     int        `json:"max_uses"`
	UsedCount   int        `json:"used_count"`
	Status      string     `json:"status"`
	ExpiresAt   *time.Time `json:"expires_at"`
	Notes       string     `json:"notes"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

// PromoCodeUsage 优惠码使用记录
type PromoCodeUsage struct {
	ID          int64     `json:"id"`
	PromoCodeID int64     `json:"promo_code_id"`
	UserID      int64     `json:"user_id"`
	BonusAmount float64   `json:"bonus_amount"`
	UsedAt      time.Time `json:"used_at"`

	User *User `json:"user,omitempty"`
}
