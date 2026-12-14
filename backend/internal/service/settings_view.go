package service

type SystemSettings struct {
	RegistrationEnabled              bool
	EmailVerifyEnabled               bool
	RegistrationEmailSuffixWhitelist []string
	PromoCodeEnabled                 bool
	PasswordResetEnabled             bool
	FrontendURL                      string
	InvitationCodeEnabled            bool
	InvitationCodeHint               string
	UserInviteEnabled                bool
	UserInviteMaxUnused              int
	UserInviteMaxTotal               int
	UserInviteMaxPerWeek             int
	TotpEnabled                      bool // TOTP 双因素认证

	// User-bought balance redeem codes (setting_redeem_purchase.go).
	RedeemPurchaseEnabled         bool
	RedeemPurchaseMinAmount       float64
	RedeemPurchaseMaxAmount       float64
	RedeemPurchaseWindowMaxAmount float64
	RedeemPurchaseWindowMaxCount  int

	// Hosted self-onboarding (setting_hosted_self_onboard.go).
	HostedSelfOnboard HostedSelfOnboardSettings
	// HostedSelfOnboardAutoApproveWrite: the request carried
	// hosted_self_onboard_auto_approve_enabled. Only then is the switch
	// written, so a concurrent save of other settings (stale read) can never
	// turn it back on (or off).
	HostedSelfOnboardAutoApproveWrite bool

	// Invite rewards (invite_reward_settings.go). InviteRewardWrite: the
	// request carried an invite_reward_* field; only then are the four admin
	// values written (Since never is).
	InviteReward      InviteRewardSettings
	InviteRewardWrite bool

	// Sharing market (setting_market.go). nil = not loaded; UpdateSettings
	// then leaves the stored values alone.
	Market *MarketSettings
	// MarketFields: the market setting keys to write (nil = all of them).
	MarketFields []string

	SMTPHost               string
	SMTPPort               int
	SMTPUsername           string
	SMTPPassword           string
	SMTPPasswordConfigured bool
	SMTPFrom               string
	SMTPFromName           string
	SMTPUseTLS             bool

	TurnstileEnabled             bool
	TurnstileSiteKey             string
	TurnstileSecretKey           string
	TurnstileSecretKeyConfigured bool

	// LinuxDo Connect OAuth 登录
	LinuxDoConnectEnabled                bool
	LinuxDoConnectClientID               string
	LinuxDoConnectClientSecret           string
	LinuxDoConnectClientSecretConfigured bool
	LinuxDoConnectRedirectURL            string

	// Google / GitHub 登录（回调地址由 FrontendURL 推导）
	GoogleOAuthEnabled                bool
	GoogleOAuthClientID               string
	GoogleOAuthClientSecret           string
	GoogleOAuthClientSecretConfigured bool
	GitHubOAuthEnabled                bool
	GitHubOAuthClientID               string
	GitHubOAuthClientSecret           string
	GitHubOAuthClientSecretConfigured bool
	GoogleOAuthEverEnabled            bool
	GitHubOAuthEverEnabled            bool

	SiteName                    string
	SiteLogo                    string
	SiteSubtitle                string
	APIBaseURL                  string
	APIEndpoints                []APIEndpoint
	ContactInfo                 string
	DocURL                      string
	HomeContent                 string
	HideCcsImportButton         bool
	PurchaseSubscriptionEnabled bool
	PurchaseSubscriptionURL     string
	SoraClientEnabled           bool
	CustomMenuItems             string // JSON array of custom menu items

	DefaultConcurrency   int
	DefaultBalance       float64
	DefaultSubscriptions []DefaultSubscriptionSetting
	PricingModelAliases  map[string]string

	// Model fallback configuration
	EnableModelFallback      bool   `json:"enable_model_fallback"`
	FallbackModelAnthropic   string `json:"fallback_model_anthropic"`
	FallbackModelOpenAI      string `json:"fallback_model_openai"`
	FallbackModelGemini      string `json:"fallback_model_gemini"`
	FallbackModelAntigravity string `json:"fallback_model_antigravity"`

	// Identity patch configuration (Claude -> Gemini)
	EnableIdentityPatch bool   `json:"enable_identity_patch"`
	IdentityPatchPrompt string `json:"identity_patch_prompt"`

	// Ops monitoring (vNext)
	OpsMonitoringEnabled         bool
	OpsRealtimeMonitoringEnabled bool
	OpsQueryModeDefault          string
	OpsMetricsIntervalSeconds    int

	// Claude Code version check
	MinClaudeCodeVersion string
	MaxClaudeCodeVersion string

	// Codex engine version gate (official Codex clients only)
	CodexVersionGateEnabled bool
	CodexMinVersion         string
	CodexMaxVersion         string

	// 分组隔离：允许未分组 Key 调度（默认 false → 403）
	AllowUngroupedKeyScheduling bool

	// Backend 模式：禁用用户注册和自助服务，仅管理员可登录
	BackendModeEnabled bool

	// Maintenance mode: reject new business requests while keeping recovery routes available.
	MaintenanceModeEnabled bool
	MaintenanceMessage     string

	// Client brand used in client-facing texts; both empty = original SAIAI texts.
	ClientBrandName    string
	ClientSetupCommand string

	// The Key page offers one-time AITP install codes (default off).
	AITPInstallCodeEnabled bool
	// The public status page /api/v1/status is served (default off = 404).
	StatusPageEnabled bool
	// StatusPageEnabledWrite (transient): UpdateSettings writes the switch
	// only when the save carried it, so a save that omitted it never writes
	// back a value read before another admin changed it.
	StatusPageEnabledWrite bool `json:"-"`
	// The availability section of the status page
	// (/api/v1/status/availability) is served (default off = 404).
	StatusAvailabilityEnabled bool
	// StatusAvailabilityEnabledWrite (transient): UpdateSettings writes the
	// switch only when the save carried it (same reason as
	// StatusPageEnabledWrite).
	StatusAvailabilityEnabledWrite bool `json:"-"`
	// Community link (https only, "" = hidden; see community_url.go).
	CommunityURL string
	// CommunityURLWrite (transient): UpdateSettings writes the link only when
	// the save carried it (same reason as StatusPageEnabledWrite).
	CommunityURLWrite bool `json:"-"`
	// Visitor analytics on the AOG user UI ("" = off; see site_analytics.go).
	AnalyticsGAMeasurementID string
	// AnalyticsGAMeasurementIDWrite (transient): UpdateSettings writes the ID
	// only when the save carried it (same reason as StatusPageEnabledWrite).
	AnalyticsGAMeasurementIDWrite bool `json:"-"`
	AnalyticsCFBeaconToken        string
	// AnalyticsCFBeaconTokenWrite (transient): same as
	// AnalyticsGAMeasurementIDWrite.
	AnalyticsCFBeaconTokenWrite bool `json:"-"`
	// Per-key resale price (default off; creating a resale key is refused
	// while off, existing resale keys keep serving).
	KeyResaleEnabled bool
	// KeyResaleEnabledWrite (transient): UpdateSettings writes the switch only
	// when the save carried it (same reason as StatusPageEnabledWrite).
	KeyResaleEnabledWrite bool `json:"-"`
}

type DefaultSubscriptionSetting struct {
	GroupID      int64 `json:"group_id"`
	ValidityDays int   `json:"validity_days"`
}

type PublicSettings struct {
	RegistrationEnabled              bool
	EmailVerifyEnabled               bool
	RegistrationEmailSuffixWhitelist []string
	PromoCodeEnabled                 bool
	PasswordResetEnabled             bool
	InvitationCodeEnabled            bool
	InvitationCodeHint               string
	UserInviteEnabled                bool
	InviteRewardEnabled              bool
	TotpEnabled                      bool // TOTP 双因素认证
	TurnstileEnabled                 bool
	TurnstileSiteKey                 string
	SiteName                         string
	SiteLogo                         string
	SiteSubtitle                     string
	APIBaseURL                       string
	APIEndpoints                     []APIEndpoint
	ContactInfo                      string
	DocURL                           string
	HomeContent                      string
	HideCcsImportButton              bool

	PurchaseSubscriptionEnabled bool
	PurchaseSubscriptionURL     string
	SoraClientEnabled           bool
	CustomMenuItems             string // JSON array of custom menu items

	LinuxDoOAuthEnabled    bool
	GoogleOAuthEnabled     bool
	GitHubOAuthEnabled     bool
	BackendModeEnabled     bool
	MaintenanceModeEnabled bool
	MaintenanceMessage     string
	AITPInstallCodeEnabled bool
	StatusPageEnabled      bool
	// StatusAvailabilityEnabled: the status page shows its availability
	// section (/api/v1/status/availability).
	StatusAvailabilityEnabled bool
	CommunityURL              string
	// Visitor analytics on the AOG user UI ("" = off; only valid values).
	AnalyticsGAMeasurementID string
	AnalyticsCFBeaconToken   string
	KeyResaleEnabled         bool
	Version                  string
}

// APIEndpoint is a trusted, administrator-configured public gateway entrypoint
// offered to users when generating client setup commands.
type APIEndpoint struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	URL     string `json:"url"`
	Enabled bool   `json:"enabled"`
}

// SoraS3Settings Sora S3 存储配置
type SoraS3Settings struct {
	Enabled                   bool   `json:"enabled"`
	Endpoint                  string `json:"endpoint"`
	Region                    string `json:"region"`
	Bucket                    string `json:"bucket"`
	AccessKeyID               string `json:"access_key_id"`
	SecretAccessKey           string `json:"secret_access_key"`            // 仅内部使用，不直接返回前端
	SecretAccessKeyConfigured bool   `json:"secret_access_key_configured"` // 前端展示用
	Prefix                    string `json:"prefix"`
	ForcePathStyle            bool   `json:"force_path_style"`
	CDNURL                    string `json:"cdn_url"`
	DefaultStorageQuotaBytes  int64  `json:"default_storage_quota_bytes"`
}

// SoraS3Profile Sora S3 多配置项（服务内部模型）
type SoraS3Profile struct {
	ProfileID                 string `json:"profile_id"`
	Name                      string `json:"name"`
	IsActive                  bool   `json:"is_active"`
	Enabled                   bool   `json:"enabled"`
	Endpoint                  string `json:"endpoint"`
	Region                    string `json:"region"`
	Bucket                    string `json:"bucket"`
	AccessKeyID               string `json:"access_key_id"`
	SecretAccessKey           string `json:"-"`                            // 仅内部使用，不直接返回前端
	SecretAccessKeyConfigured bool   `json:"secret_access_key_configured"` // 前端展示用
	Prefix                    string `json:"prefix"`
	ForcePathStyle            bool   `json:"force_path_style"`
	CDNURL                    string `json:"cdn_url"`
	DefaultStorageQuotaBytes  int64  `json:"default_storage_quota_bytes"`
	UpdatedAt                 string `json:"updated_at"`
}

// SoraS3ProfileList Sora S3 多配置列表
type SoraS3ProfileList struct {
	ActiveProfileID string          `json:"active_profile_id"`
	Items           []SoraS3Profile `json:"items"`
}

// StreamTimeoutSettings 流超时处理配置（仅控制超时后的处理方式，超时判定由网关配置控制）
type StreamTimeoutSettings struct {
	// Enabled 是否启用流超时处理
	Enabled bool `json:"enabled"`
	// Action 超时后的处理方式: "temp_unsched" | "error" | "none"
	Action string `json:"action"`
	// TempUnschedMinutes 临时不可调度持续时间（分钟）
	TempUnschedMinutes int `json:"temp_unsched_minutes"`
	// ThresholdCount 触发阈值次数（累计多少次超时才触发）
	ThresholdCount int `json:"threshold_count"`
	// ThresholdWindowMinutes 阈值窗口时间（分钟）
	ThresholdWindowMinutes int `json:"threshold_window_minutes"`
}

// StreamTimeoutAction 流超时处理方式常量
const (
	StreamTimeoutActionTempUnsched = "temp_unsched" // 临时不可调度
	StreamTimeoutActionError       = "error"        // 标记为错误状态
	StreamTimeoutActionNone        = "none"         // 不处理
)

// DefaultStreamTimeoutSettings 返回默认的流超时配置
func DefaultStreamTimeoutSettings() *StreamTimeoutSettings {
	return &StreamTimeoutSettings{
		Enabled:                false,
		Action:                 StreamTimeoutActionTempUnsched,
		TempUnschedMinutes:     5,
		ThresholdCount:         3,
		ThresholdWindowMinutes: 10,
	}
}

// RectifierSettings 请求整流器配置
type RectifierSettings struct {
	Enabled                  bool `json:"enabled"`                    // 总开关
	ThinkingSignatureEnabled bool `json:"thinking_signature_enabled"` // Thinking 签名整流
	ThinkingBudgetEnabled    bool `json:"thinking_budget_enabled"`    // Thinking Budget 整流
}

// DefaultRectifierSettings 返回默认的整流器配置（全部启用）
func DefaultRectifierSettings() *RectifierSettings {
	return &RectifierSettings{
		Enabled:                  true,
		ThinkingSignatureEnabled: true,
		ThinkingBudgetEnabled:    true,
	}
}

// Beta Policy 策略常量
const (
	BetaPolicyActionPass   = "pass"   // 透传，不做任何处理
	BetaPolicyActionFilter = "filter" // 过滤，从 beta header 中移除该 token
	BetaPolicyActionBlock  = "block"  // 拦截，直接返回错误

	BetaPolicyScopeAll     = "all"     // 所有账号类型
	BetaPolicyScopeOAuth   = "oauth"   // 仅 OAuth 账号
	BetaPolicyScopeAPIKey  = "apikey"  // 仅 API Key 账号
	BetaPolicyScopeBedrock = "bedrock" // 仅 AWS Bedrock 账号
)

// BetaPolicyRule 单条 Beta 策略规则
type BetaPolicyRule struct {
	BetaToken    string `json:"beta_token"`              // beta token 值
	Action       string `json:"action"`                  // "pass" | "filter" | "block"
	Scope        string `json:"scope"`                   // "all" | "oauth" | "apikey" | "bedrock"
	ErrorMessage string `json:"error_message,omitempty"` // 自定义错误消息 (action=block 时生效)
}

// BetaPolicySettings Beta 策略配置
type BetaPolicySettings struct {
	Rules []BetaPolicyRule `json:"rules"`
}

// OverloadCooldownSettings 529过载冷却配置
type OverloadCooldownSettings struct {
	// Enabled 是否在收到529时暂停账号调度
	Enabled bool `json:"enabled"`
	// CooldownMinutes 冷却时长（分钟）
	CooldownMinutes int `json:"cooldown_minutes"`
}

// DefaultOverloadCooldownSettings 返回默认的过载冷却配置（启用，10分钟）
func DefaultOverloadCooldownSettings() *OverloadCooldownSettings {
	return &OverloadCooldownSettings{
		Enabled:         true,
		CooldownMinutes: 10,
	}
}

// DefaultBetaPolicySettings 返回默认的 Beta 策略配置
func DefaultBetaPolicySettings() *BetaPolicySettings {
	return &BetaPolicySettings{
		Rules: []BetaPolicyRule{
			{
				BetaToken: "fast-mode-2026-02-01",
				Action:    BetaPolicyActionFilter,
				Scope:     BetaPolicyScopeAll,
			},
			{
				BetaToken: "context-1m-2025-08-07",
				Action:    BetaPolicyActionFilter,
				Scope:     BetaPolicyScopeAll,
			},
		},
	}
}
