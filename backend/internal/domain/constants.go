package domain

import infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"

// ErrPlatformRetired is returned when a caller attempts to create, modify, or
// route traffic through a provider that is retained only for historical data.
var ErrPlatformRetired = infraerrors.BadRequest(
	"PLATFORM_RETIRED",
	"this platform has been retired and is no longer available",
)

// ErrPlatformUnsupported is returned when a caller names a platform that is
// neither supported nor a known retired platform (typos, arbitrary strings).
var ErrPlatformUnsupported = infraerrors.BadRequest(
	"PLATFORM_UNSUPPORTED",
	"unsupported platform: only anthropic and openai are supported",
)

// Status constants
const (
	StatusActive   = "active"
	StatusDisabled = "disabled"
	StatusError    = "error"
	StatusUnused   = "unused"
	StatusUsed     = "used"
	StatusExpired  = "expired"
)

// Role constants
const (
	RoleAdmin = "admin"
	RoleUser  = "user"
)

// Platform constants
const (
	PlatformAnthropic   = "anthropic"
	PlatformOpenAI      = "openai"
	PlatformGemini      = "gemini"
	PlatformAntigravity = "antigravity"
	PlatformSora        = "sora"
	PlatformGrok        = "grok"
)

// IsRetiredPlatform reports whether platform is retained only for historical
// database compatibility. Retired platforms must never receive new traffic or
// be accepted by mutating APIs.
//
// Antigravity is retired only while its platform switch is off (see
// antigravity_gate.go). With the switch on it is no longer reported as
// retired, but it is still not a supported platform: every check that uses
// IsSupportedPlatform keeps refusing it (PLATFORM_UNSUPPORTED instead of
// PLATFORM_RETIRED).
func IsRetiredPlatform(platform string) bool {
	switch platform {
	case PlatformGemini, PlatformSora:
		return true
	case PlatformAntigravity:
		return !AntigravityPlatformEnabled()
	default:
		return false
	}
}

// IsSupportedPlatform is the platform whitelist: only these platforms can be
// newly written, scheduled, refreshed or tested. Everything else (retired
// platforms, empty strings, arbitrary values) is not supported. Callers that
// give an empty field a default or "unchanged" meaning must apply that meaning
// before asking.
func IsSupportedPlatform(platform string) bool {
	switch platform {
	case PlatformAnthropic, PlatformOpenAI:
		return true
	default:
		return false
	}
}

// ValidateSupportedPlatform returns nil for a supported platform,
// ErrPlatformRetired for a known retired one and ErrPlatformUnsupported for
// anything else (including "").
func ValidateSupportedPlatform(platform string) error {
	if IsSupportedPlatform(platform) {
		return nil
	}
	if IsRetiredPlatform(platform) {
		return ErrPlatformRetired
	}
	return ErrPlatformUnsupported
}

// Account type constants
const (
	AccountTypeOAuth      = "oauth"       // OAuth类型账号（full scope: profile + inference）
	AccountTypeSetupToken = "setup-token" // Setup Token类型账号（inference only scope）
	AccountTypeAPIKey     = "apikey"      // API Key类型账号
	AccountTypeUpstream   = "upstream"    // 上游透传类型账号（通过 Base URL + API Key 连接上游）
	AccountTypeBedrock    = "bedrock"     // AWS Bedrock 类型账号（通过 SigV4 签名或 API Key 连接 Bedrock，由 credentials.auth_mode 区分）
)

// Redeem type constants
const (
	RedeemTypeBalance      = "balance"
	RedeemTypeConcurrency  = "concurrency"
	RedeemTypeSubscription = "subscription"
	RedeemTypeInvitation   = "invitation"
	RedeemTypeClaudeDevice = "claude_device"
)

// PromoCode status constants
const (
	PromoCodeStatusActive   = "active"
	PromoCodeStatusDisabled = "disabled"
)

// Admin adjustment type constants
const (
	AdjustmentTypeAdminBalance     = "admin_balance"     // 管理员调整余额
	AdjustmentTypeAdminConcurrency = "admin_concurrency" // 管理员调整并发数
	// Admin subscription operations, recorded in redeem_codes like the two above.
	AdjustmentTypeAdminSubAdjust = "admin_sub_adjust" // 管理员调整订阅时长：value = 天数（正延长，负缩短）
	AdjustmentTypeAdminSubRevoke = "admin_sub_revoke" // 管理员撤销订阅：value = -撤销时剩余天数
	AdjustmentTypeAdminSubReset  = "admin_sub_reset"  // 管理员重置订阅额度：value = 重置档位位掩码（1=5小时 2=日 4=周 8=月）
)

// User redeem-code purchase records in redeem_codes (migration 132). Like the
// admin types above they are history rows, never redeemable codes: status is
// used, used_by is the buyer.
const (
	RedeemTypePurchaseDebit  = "purchase_debit"  // 用户购买兑换码扣款：value = -金额
	RedeemTypePurchaseRefund = "purchase_refund" // 用户撤回已购兑换码退款：value = +金额
)

// Sharing-market earnings converted to balance (migration 134), a history
// row like the purchase records above: status used, used_by the owner.
const RedeemTypeMarketEarning = "market_earning" // 号主收益转入余额：value = +金额

// Invite reward paid to an invitee or its inviter (migration 147), a history
// row like the ones above: status used, used_by the user who got it.
const RedeemTypeInviteReward = "invite_reward" // 邀请奖励：value = +金额

// Subscription usage windows reset by an admin, as bits of an admin_sub_reset record value.
const (
	SubscriptionResetFiveHour = 1
	SubscriptionResetDaily    = 2
	SubscriptionResetWeekly   = 4
	SubscriptionResetMonthly  = 8
)

// Group subscription type constants
const (
	SubscriptionTypeStandard     = "standard"     // 标准计费模式（按余额扣费）
	SubscriptionTypeSubscription = "subscription" // 订阅模式（按限额控制）
)

// Subscription status constants
const (
	SubscriptionStatusActive    = "active"
	SubscriptionStatusExpired   = "expired"
	SubscriptionStatusSuspended = "suspended"
)

// DefaultBedrockModelMapping 是 AWS Bedrock 平台的默认模型映射
// 将 Anthropic 标准模型名映射到 Bedrock 模型 ID
// 注意：此处的 "us." 前缀仅为默认值，ResolveBedrockModelID 会根据账号配置的
// aws_region 自动调整为匹配的区域前缀（如 eu.、apac.、jp. 等）
var DefaultBedrockModelMapping = map[string]string{
	// Claude Opus
	"claude-opus-4-6-thinking": "us.anthropic.claude-opus-4-6-v1",
	"claude-opus-4-6":          "us.anthropic.claude-opus-4-6-v1",
	"claude-opus-4-5-thinking": "us.anthropic.claude-opus-4-5-20251101-v1:0",
	"claude-opus-4-5-20251101": "us.anthropic.claude-opus-4-5-20251101-v1:0",
	"claude-opus-4-1":          "us.anthropic.claude-opus-4-1-20250805-v1:0",
	"claude-opus-4-20250514":   "us.anthropic.claude-opus-4-20250514-v1:0",
	// Claude Sonnet
	"claude-sonnet-4-6-thinking": "us.anthropic.claude-sonnet-4-6",
	"claude-sonnet-4-6":          "us.anthropic.claude-sonnet-4-6",
	"claude-sonnet-4-5":          "us.anthropic.claude-sonnet-4-5-20250929-v1:0",
	"claude-sonnet-4-5-thinking": "us.anthropic.claude-sonnet-4-5-20250929-v1:0",
	"claude-sonnet-4-5-20250929": "us.anthropic.claude-sonnet-4-5-20250929-v1:0",
	"claude-sonnet-4-20250514":   "us.anthropic.claude-sonnet-4-20250514-v1:0",
	// Claude Haiku
	"claude-haiku-4-5":          "us.anthropic.claude-haiku-4-5-20251001-v1:0",
	"claude-haiku-4-5-20251001": "us.anthropic.claude-haiku-4-5-20251001-v1:0",
}
