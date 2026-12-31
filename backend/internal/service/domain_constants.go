package service

import (
	"github.com/Wei-Shaw/sub2api/internal/domain"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

var ErrPlatformRetired = domain.ErrPlatformRetired
var ErrPlatformUnsupported = domain.ErrPlatformUnsupported
var ErrAntigravityGroupPlatformChange = domain.ErrAntigravityGroupPlatformChange
var ErrGrokGroupPlatformChange = domain.ErrGrokGroupPlatformChange

// ErrGroupPlatformNotUserVisible refuses binding keys/users to a group whose
// platform is hidden from users (antigravity while its user-visible switch is
// off), on admin paths too.
var ErrGroupPlatformNotUserVisible = infraerrors.BadRequest(
	"GROUP_PLATFORM_NOT_AVAILABLE",
	"this group's platform is not available to users",
)

// ErrAntigravityGroupSelfUseOnly refuses market tiers and hosted metering on
// antigravity groups: they are owner self-use only (user decision 12-17).
var ErrAntigravityGroupSelfUseOnly = infraerrors.BadRequest(
	"ANTIGRAVITY_GROUP_SELF_USE_ONLY",
	"antigravity groups are owner self-use only: market tier and hosted usage cannot be enabled",
)

// validateAntigravitySelfUse runs first in ValidateHostedUsage and
// ValidateMarketTier, so every group write path (admin create/update and
// GroupService create/update) gets the dedicated error code instead of the
// generic hosted/market one.
func (g *Group) validateAntigravitySelfUse() error {
	if g != nil && g.Platform == PlatformAntigravity && (g.HostedUsageEnabled || g.MarketTier) {
		return ErrAntigravityGroupSelfUseOnly
	}
	return nil
}

// AntigravityAccountMarkerKey is the credentials key of accounts created by the
// new Antigravity OAuth flow (see domain.AntigravityAccountMarkerKey).
const AntigravityAccountMarkerKey = domain.AntigravityAccountMarkerKey

// GrokAccountMarkerKey is the credentials key of accounts created by the Grok
// OAuth Device Code flow (see domain.GrokAccountMarkerKey).
const GrokAccountMarkerKey = domain.GrokAccountMarkerKey

// Status constants
const (
	StatusActive   = domain.StatusActive
	StatusDisabled = domain.StatusDisabled
	StatusError    = domain.StatusError
	StatusUnused   = domain.StatusUnused
	StatusUsed     = domain.StatusUsed
	StatusExpired  = domain.StatusExpired
)

func IsRetiredPlatform(platform string) bool {
	return domain.IsRetiredPlatform(platform)
}

// IsSupportedPlatform reports whether platform may be written, scheduled,
// refreshed or tested (anthropic, openai).
func IsSupportedPlatform(platform string) bool {
	return domain.IsSupportedPlatform(platform)
}

// ValidateSupportedPlatform returns a 400 error for any platform outside the
// whitelist (see domain.ValidateSupportedPlatform).
func ValidateSupportedPlatform(platform string) error {
	return domain.ValidateSupportedPlatform(platform)
}

// IsGroupWritablePlatform reports whether a group may be created on (or keep)
// platform: anthropic/openai, or antigravity while its platform switch is on.
func IsGroupWritablePlatform(platform string) bool {
	return domain.IsGroupWritablePlatform(platform)
}

// ValidateGroupWritablePlatform is ValidateSupportedPlatform for group writes.
func ValidateGroupWritablePlatform(platform string) error {
	return domain.ValidateGroupWritablePlatform(platform)
}

// IsGroupPlatformUserVisible reports whether users may list or bind a group of
// platform (antigravity only while its user-visible switch is on).
func IsGroupPlatformUserVisible(platform string) bool {
	return domain.IsGroupPlatformUserVisible(platform)
}

// HasAntigravityAccountMarker reports whether credentials carry the agy_v2
// marker as a JSON boolean true.
func HasAntigravityAccountMarker(credentials map[string]any) bool {
	return domain.HasAntigravityAccountMarker(credentials)
}

// IsAntigravityAccountUsable reports whether an account may enter antigravity
// scheduling or refresh (switch on and agy_v2 marker present).
func IsAntigravityAccountUsable(platform string, credentials map[string]any) bool {
	return domain.IsAntigravityAccountUsable(platform, credentials)
}

// IsAntigravityAccountManageable reports whether an antigravity account may be
// managed by PR-G2 flows (PlatformEnabled on, type oauth, agy_v2 true).
func IsAntigravityAccountManageable(platform, accountType string, credentials map[string]any) bool {
	return domain.IsAntigravityAccountManageable(platform, accountType, credentials)
}

// AntigravityGatewayEnabled reports whether the dedicated Antigravity gateway
// endpoints may serve requests (requires SchedulingEnabled -> PlatformEnabled).
func AntigravityGatewayEnabled() bool {
	return domain.AntigravityGatewayEnabled()
}

// HasGrokAccountMarker reports whether credentials carry the grok_v1 marker as
// a JSON boolean true.
func HasGrokAccountMarker(credentials map[string]any) bool {
	return domain.HasGrokAccountMarker(credentials)
}

// IsGrokAccountUsable reports whether an account may enter grok scheduling or
// background token refresh (scheduling switch on and grok_v1 marker present).
func IsGrokAccountUsable(platform string, credentials map[string]any) bool {
	return domain.IsGrokAccountUsable(platform, credentials)
}

// IsGrokAccountManageable reports whether a grok account may be managed by
// admin OAuth flows (PlatformEnabled on, type oauth, grok_v1 true).
func IsGrokAccountManageable(platform, accountType string, credentials map[string]any) bool {
	return domain.IsGrokAccountManageable(platform, accountType, credentials)
}

// GrokGatewayEnabled reports whether the dedicated Grok gateway endpoints may
// serve requests (requires SchedulingEnabled -> PlatformEnabled).
func GrokGatewayEnabled() bool {
	return domain.GrokGatewayEnabled()
}

// Role constants
const (
	RoleAdmin = domain.RoleAdmin
	RoleUser  = domain.RoleUser
)

// Platform constants
const (
	PlatformAnthropic   = domain.PlatformAnthropic
	PlatformOpenAI      = domain.PlatformOpenAI
	PlatformGemini      = domain.PlatformGemini
	PlatformAntigravity = domain.PlatformAntigravity
	PlatformSora        = domain.PlatformSora
	PlatformGrok        = domain.PlatformGrok
)

// Account type constants
const (
	AccountTypeOAuth      = domain.AccountTypeOAuth      // OAuth类型账号（full scope: profile + inference）
	AccountTypeSetupToken = domain.AccountTypeSetupToken // Setup Token类型账号（inference only scope）
	AccountTypeAPIKey     = domain.AccountTypeAPIKey     // API Key类型账号
	AccountTypeUpstream   = domain.AccountTypeUpstream   // 上游透传类型账号（通过 Base URL + API Key 连接上游）
	AccountTypeBedrock    = domain.AccountTypeBedrock    // AWS Bedrock 类型账号（通过 SigV4 签名或 API Key 连接 Bedrock，由 credentials.auth_mode 区分）
)

// Redeem type constants
const (
	RedeemTypeBalance      = domain.RedeemTypeBalance
	RedeemTypeConcurrency  = domain.RedeemTypeConcurrency
	RedeemTypeSubscription = domain.RedeemTypeSubscription
	RedeemTypeInvitation   = domain.RedeemTypeInvitation
	RedeemTypeClaudeDevice = domain.RedeemTypeClaudeDevice
)

// PromoCode status constants
const (
	PromoCodeStatusActive   = domain.PromoCodeStatusActive
	PromoCodeStatusDisabled = domain.PromoCodeStatusDisabled
)

// Admin adjustment type constants
const (
	AdjustmentTypeAdminBalance     = domain.AdjustmentTypeAdminBalance     // 管理员调整余额
	AdjustmentTypeAdminConcurrency = domain.AdjustmentTypeAdminConcurrency // 管理员调整并发数
	AdjustmentTypeAdminSubAdjust   = domain.AdjustmentTypeAdminSubAdjust   // 管理员调整订阅时长
	AdjustmentTypeAdminSubRevoke   = domain.AdjustmentTypeAdminSubRevoke   // 管理员撤销订阅
	AdjustmentTypeAdminSubReset    = domain.AdjustmentTypeAdminSubReset    // 管理员重置订阅额度
)

// Subscription usage window bits of an admin_sub_reset record value.
const (
	SubscriptionResetFiveHour = domain.SubscriptionResetFiveHour
	SubscriptionResetDaily    = domain.SubscriptionResetDaily
	SubscriptionResetWeekly   = domain.SubscriptionResetWeekly
	SubscriptionResetMonthly  = domain.SubscriptionResetMonthly
)

// Group subscription type constants
const (
	SubscriptionTypeStandard     = domain.SubscriptionTypeStandard     // 标准计费模式（按余额扣费）
	SubscriptionTypeSubscription = domain.SubscriptionTypeSubscription // 订阅模式（按限额控制）
)

// Subscription status constants
const (
	SubscriptionStatusActive    = domain.SubscriptionStatusActive
	SubscriptionStatusExpired   = domain.SubscriptionStatusExpired
	SubscriptionStatusSuspended = domain.SubscriptionStatusSuspended
)

// LinuxDoConnectSyntheticEmailDomain 是 LinuxDo Connect 用户的合成邮箱后缀（RFC 保留域名）。
const LinuxDoConnectSyntheticEmailDomain = "@linuxdo-connect.invalid"

// GoogleOAuthSyntheticEmailDomain / GitHubOAuthSyntheticEmailDomain 是 Google / GitHub 登录用户的合成邮箱后缀（RFC 保留域名）。
// 账号只按 provider + subject 生成的合成邮箱匹配，第三方返回的真实邮箱从不用于查找或合并账号。
const (
	GoogleOAuthSyntheticEmailDomain = "@google-connect.invalid"
	GitHubOAuthSyntheticEmailDomain = "@github-connect.invalid"
)

// reservedOAuthEmailDomains 列出所有第三方登录合成邮箱后缀；普通注册与任何改邮箱路径都不得使用这些后缀。
var reservedOAuthEmailDomains = []string{
	LinuxDoConnectSyntheticEmailDomain,
	GoogleOAuthSyntheticEmailDomain,
	GitHubOAuthSyntheticEmailDomain,
}

// Setting keys
const (
	// 注册设置
	SettingKeyRegistrationEnabled              = "registration_enabled"                // 是否开放注册
	SettingKeyEmailVerifyEnabled               = "email_verify_enabled"                // 是否开启邮件验证
	SettingKeyRegistrationEmailSuffixWhitelist = "registration_email_suffix_whitelist" // 注册邮箱后缀白名单（JSON 数组）
	SettingKeyPromoCodeEnabled                 = "promo_code_enabled"                  // 是否启用优惠码功能
	SettingKeyPasswordResetEnabled             = "password_reset_enabled"              // 是否启用忘记密码功能（需要先开启邮件验证）
	SettingKeyFrontendURL                      = "frontend_url"                        // 前端基础URL，用于生成邮件中的重置密码链接
	SettingKeyInvitationCodeEnabled            = "invitation_code_enabled"             // 是否启用邀请码注册
	SettingKeyInvitationCodeHint               = "invitation_code_hint"                // 邀请码获取渠道说明（纯文本，前台把 URL 显示为链接）
	SettingKeyUserInviteEnabled                = "user_invite_enabled"                 // 是否允许用户自助生成邀请码
	SettingKeyUserInviteMaxUnused              = "user_invite_max_unused"              // 每个用户同时持有的未使用邀请码上限
	SettingKeyUserInviteMaxTotal               = "user_invite_max_total"               // 每个用户累计可邀请人数上限（0 = 不限）
	SettingKeyUserInviteMaxPerWeek             = "user_invite_max_per_week"            // 每个用户滚动 7 天内可生成的邀请码数（未被撤销的，0 = 不限）

	// 邮件服务设置
	SettingKeySMTPHost     = "smtp_host"      // SMTP服务器地址
	SettingKeySMTPPort     = "smtp_port"      // SMTP端口
	SettingKeySMTPUsername = "smtp_username"  // SMTP用户名
	SettingKeySMTPPassword = "smtp_password"  // SMTP密码（加密存储）
	SettingKeySMTPFrom     = "smtp_from"      // 发件人地址
	SettingKeySMTPFromName = "smtp_from_name" // 发件人名称
	SettingKeySMTPUseTLS   = "smtp_use_tls"   // 是否使用TLS

	// Cloudflare Turnstile 设置
	SettingKeyTurnstileEnabled   = "turnstile_enabled"    // 是否启用 Turnstile 验证
	SettingKeyTurnstileSiteKey   = "turnstile_site_key"   // Turnstile Site Key
	SettingKeyTurnstileSecretKey = "turnstile_secret_key" // Turnstile Secret Key

	// TOTP 双因素认证设置
	SettingKeyTotpEnabled = "totp_enabled" // 是否启用 TOTP 2FA 功能

	// LinuxDo Connect OAuth 登录设置
	SettingKeyLinuxDoConnectEnabled      = "linuxdo_connect_enabled"
	SettingKeyLinuxDoConnectClientID     = "linuxdo_connect_client_id"
	SettingKeyLinuxDoConnectClientSecret = "linuxdo_connect_client_secret"
	SettingKeyLinuxDoConnectRedirectURL  = "linuxdo_connect_redirect_url"

	// Google / GitHub 登录设置（默认关闭；回调地址由 frontend_url 推导）
	SettingKeyGoogleOAuthEnabled      = "google_oauth_enabled"
	SettingKeyGoogleOAuthClientID     = "google_oauth_client_id"
	SettingKeyGoogleOAuthClientSecret = "google_oauth_client_secret"
	SettingKeyGitHubOAuthEnabled      = "github_oauth_enabled"
	SettingKeyGitHubOAuthClientID     = "github_oauth_client_id"
	SettingKeyGitHubOAuthClientSecret = "github_oauth_client_secret"
	// Set to "true" the first time a provider is enabled; never cleared. Lets the admin
	// collision check distinguish our own synthetic accounts from pre-existing ones.
	SettingKeyGoogleOAuthEverEnabled = "google_oauth_ever_enabled"
	SettingKeyGitHubOAuthEverEnabled = "github_oauth_ever_enabled"

	// OEM设置
	SettingKeySiteName                    = "site_name"                     // 网站名称
	SettingKeySiteLogo                    = "site_logo"                     // 网站Logo (base64)
	SettingKeySiteSubtitle                = "site_subtitle"                 // 网站副标题
	SettingKeyAPIBaseURL                  = "api_base_url"                  // API端点地址（用于客户端配置和导入）
	SettingKeyAPIEndpoints                = "api_endpoints"                 // 可供用户选择的 API 线路（JSON 数组）
	SettingKeyContactInfo                 = "contact_info"                  // 客服联系方式
	SettingKeyDocURL                      = "doc_url"                       // 文档链接
	SettingKeyHomeContent                 = "home_content"                  // 首页内容（支持 Markdown/HTML，或 URL 作为 iframe src）
	SettingKeyHideCcsImportButton         = "hide_ccs_import_button"        // 是否隐藏 API Keys 页面的导入 CCS 按钮
	SettingKeyPurchaseSubscriptionEnabled = "purchase_subscription_enabled" // 是否展示"购买订阅"页面入口
	SettingKeyPurchaseSubscriptionURL     = "purchase_subscription_url"     // "购买订阅"页面 URL（作为 iframe src）
	SettingKeyCustomMenuItems             = "custom_menu_items"             // 自定义菜单项（JSON 数组）

	// 默认配置
	SettingKeyDefaultConcurrency            = "default_concurrency"   // 新用户默认并发量
	SettingKeyDefaultBalance                = "default_balance"       // 新用户默认余额
	SettingKeyDefaultSubscriptions          = "default_subscriptions" // 新用户默认订阅列表（JSON）
	SettingKeyPricingModelAliases           = "pricing_model_aliases" // 计费价格模型映射（JSON 对象）
	SettingKeyOpenAIChatSuccessTurnPriceUSD = "openai_chat_success_turn_price_usd"

	// 管理员 API Key
	SettingKeyAdminAPIKey = "admin_api_key" // 全局管理员 API Key（用于外部系统集成）

	// Model fallback settings
	SettingKeyEnableModelFallback    = "enable_model_fallback"
	SettingKeyFallbackModelAnthropic = "fallback_model_anthropic"
	SettingKeyFallbackModelOpenAI    = "fallback_model_openai"

	// =========================
	// Ops Monitoring (vNext)
	// =========================

	// SettingKeyOpsMonitoringEnabled is a DB-backed soft switch to enable/disable ops module at runtime.
	SettingKeyOpsMonitoringEnabled = "ops_monitoring_enabled"

	// SettingKeyOpsRealtimeMonitoringEnabled controls realtime features (e.g. WS/QPS push).
	SettingKeyOpsRealtimeMonitoringEnabled = "ops_realtime_monitoring_enabled"

	// SettingKeyOpsQueryModeDefault controls the default query mode for ops dashboard (auto/raw/preagg).
	SettingKeyOpsQueryModeDefault = "ops_query_mode_default"

	// SettingKeyOpsEmailNotificationConfig stores JSON config for ops email notifications.
	SettingKeyOpsEmailNotificationConfig = "ops_email_notification_config"

	// SettingKeyOpsAlertRuntimeSettings stores JSON config for ops alert evaluator runtime settings.
	SettingKeyOpsAlertRuntimeSettings = "ops_alert_runtime_settings"

	// SettingKeyOpsMetricsIntervalSeconds controls the ops metrics collector interval (>=60).
	SettingKeyOpsMetricsIntervalSeconds = "ops_metrics_interval_seconds"

	// SettingKeyOpsAdvancedSettings stores JSON config for ops advanced settings (data retention, aggregation).
	SettingKeyOpsAdvancedSettings = "ops_advanced_settings"

	// SettingKeyOpsRuntimeLogConfig stores JSON config for runtime log settings.
	SettingKeyOpsRuntimeLogConfig = "ops_runtime_log_config"

	// SettingKeyOpsFullRequestBodyLogging stores temporary per-API-key request
	// body capture settings for ops troubleshooting.
	SettingKeyOpsFullRequestBodyLogging = "ops_full_request_body_logging"

	// =========================
	// Overload Cooldown (529)
	// =========================

	// SettingKeyOverloadCooldownSettings stores JSON config for 529 overload cooldown handling.
	SettingKeyOverloadCooldownSettings = "overload_cooldown_settings"

	// =========================
	// Stream Timeout Handling
	// =========================

	// SettingKeyStreamTimeoutSettings stores JSON config for stream timeout handling.
	SettingKeyStreamTimeoutSettings = "stream_timeout_settings"

	// =========================
	// Request Rectifier (请求整流器)
	// =========================

	// SettingKeyRectifierSettings stores JSON config for rectifier settings (thinking signature + budget).
	SettingKeyRectifierSettings = "rectifier_settings"

	// =========================
	// Beta Policy Settings
	// =========================

	// SettingKeyBetaPolicySettings stores JSON config for beta policy rules.
	SettingKeyBetaPolicySettings = "beta_policy_settings"

	// =========================
	// Claude Code Version Check
	// =========================

	// SettingKeyMinClaudeCodeVersion 最低 Claude Code 版本号要求 (semver, 如 "2.1.0"，空值=不检查)
	SettingKeyMinClaudeCodeVersion = "min_claude_code_version"

	// SettingKeyMaxClaudeCodeVersion 最高 Claude Code 版本号限制 (semver, 如 "3.0.0"，空值=不检查)
	SettingKeyMaxClaudeCodeVersion = "max_claude_code_version"

	// =========================
	// Codex Version Gate
	// =========================

	// SettingKeyCodexVersionGateEnabled 是否启用官方 Codex 引擎版本范围检查（默认 false）
	SettingKeyCodexVersionGateEnabled = "codex_version_gate_enabled"

	// SettingKeyCodexMinVersion 最低 Codex 引擎版本 (SemVer，空值=不限)
	SettingKeyCodexMinVersion = "codex_min_version"

	// SettingKeyCodexMaxVersion 最高 Codex 引擎版本 (SemVer，空值=不限)
	SettingKeyCodexMaxVersion = "codex_max_version"

	// SettingKeyCodexFixedUAVersion 固定单一 Codex UA 预设使用的全局版本号 (SemVer，默认 DefaultCodexFixedUAVersion)
	SettingKeyCodexFixedUAVersion = "codex_fixed_ua_version"

	// DefaultCodexFixedUAVersion 固定单一 Codex UA 预设的默认版本号
	DefaultCodexFixedUAVersion = "0.180.0"

	// SettingKeyAllowUngroupedKeyScheduling 允许未分组 API Key 调度（默认 false：未分组 Key 返回 403）
	SettingKeyAllowUngroupedKeyScheduling = "allow_ungrouped_key_scheduling"

	// SettingKeyBackendModeEnabled Backend 模式：禁用用户注册和自助服务，仅管理员可登录
	SettingKeyBackendModeEnabled = "backend_mode_enabled"

	// Maintenance mode settings.
	SettingKeyMaintenanceModeEnabled = "maintenance_mode_enabled"
	SettingKeyMaintenanceMessage     = "maintenance_message"

	// Per-site client brand used in client-facing texts (see client_brand.go).
	// Both empty = the original SAIAI texts, byte for byte.
	SettingKeyClientBrandName    = "client_brand_name"
	SettingKeyClientSetupCommand = "client_setup_command"

	// One-time AITP install codes on the Key page (see aitp_install_code_service.go).
	// Default off: the Key page keeps the full install command.
	SettingKeyAITPInstallCodeEnabled = "aitp_install_code_enabled"

	// Public status page GET /api/v1/status (see status_page_service.go).
	// Default off: the route answers 404. The notice (JSON, StatusNotice) has
	// its own admin route so an ordinary settings save never writes it.
	SettingKeyStatusPageEnabled = "status_page_enabled"
	SettingKeyStatusNotice      = "status_notice"
	// Public availability section of the status page
	// GET /api/v1/status/availability (see status_availability_service.go).
	// Default off: the route answers 404 (also while status_page_enabled is
	// off).
	SettingKeyStatusAvailabilityEnabled = "status_availability_enabled"
	// SettingKeyStatusAvailabilitySince: the site's collection start of the
	// device-weighted availability (RFC 3339 UTC), written once by migration
	// 143 (the device_hash columns) and never moved (re-enabling Ops
	// monitoring keeps the history). Never written by a settings save;
	// buckets starting before it are shown as "not enough data".
	SettingKeyStatusAvailabilitySince = "status_availability_since"
	// Per-key resale price. Default off: creating a resale key is refused
	// (existing resale keys keep serving in resale mode).
	SettingKeyKeyResaleEnabled = "key_resale_enabled"

	// Community link (Telegram group) shown on ccyou where a buyer gets stuck
	// (see community_url.go). Default "" = shown nowhere.
	SettingKeyCommunityURL = "community_url"

	// Visitor analytics on the AOG user UI (see site_analytics.go). Default
	// "" = off; both may be on at once.
	SettingKeyAnalyticsGAMeasurementID = "analytics_ga_measurement_id" // Google Analytics 4 measurement ID (G-...)
	SettingKeyAnalyticsCFBeaconToken   = "analytics_cf_beacon_token"   // Cloudflare Web Analytics beacon token (32 hex)
)

// AdminAPIKeyPrefix is the prefix for admin API keys (distinct from user "sk-" keys).
const AdminAPIKeyPrefix = "admin-"
