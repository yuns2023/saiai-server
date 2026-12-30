package handler

import (
	"github.com/Wei-Shaw/sub2api/internal/handler/admin"
)

// AdminHandlers contains all admin-related HTTP handlers
type AdminHandlers struct {
	Dashboard        *admin.DashboardHandler
	User             *admin.UserHandler
	Group            *admin.GroupHandler
	AccessLevel      *admin.AccessLevelHandler
	Account          *admin.AccountHandler
	Announcement     *admin.AnnouncementHandler
	DataManagement   *admin.DataManagementHandler
	Backup           *admin.BackupHandler
	OAuth            *admin.OAuthHandler
	OpenAIOAuth      *admin.OpenAIOAuthHandler
	AntigravityOAuth *admin.AntigravityOAuthHandler
	GrokOAuth        *admin.GrokOAuthHandler
	Proxy            *admin.ProxyHandler
	Redeem           *admin.RedeemHandler
	Promo            *admin.PromoHandler
	Setting          *admin.SettingHandler
	Ops              *admin.OpsHandler
	Subscription     *admin.SubscriptionHandler
	Usage            *admin.UsageHandler
	Evidence         *admin.ModerationEvidenceHandler
	RefusalAudit     *admin.UsageRefusalAuditHandler
	UserAttribute    *admin.UserAttributeHandler
	ErrorPassthrough *admin.ErrorPassthroughHandler
	APIKey           *admin.AdminAPIKeyHandler
	Payment          *admin.PaymentHandler
	CryptoPay        *admin.CryptoPayHandler
	Settlement       *admin.SettlementHandler
	// HostedApplication reviews hosting applications (P2c).
	HostedApplication *admin.HostedApplicationHandler
	// MarketListing: per-account sharing permission (P3a).
	MarketListing *admin.MarketListingHandler
	// MarketEarnings: owner earnings overview, ledger and reverse (P3a).
	MarketEarnings *admin.MarketEarningsHandler
	// MarketPayouts: read-only payout requests / addresses + settings.
	MarketPayouts *admin.MarketPayoutsHandler
	// ClaudeDevicePlatform: read-only flagged Claude device list.
	ClaudeDevicePlatform *admin.ClaudeDevicePlatformHandler
}

// Handlers contains all HTTP handlers
type Handlers struct {
	Auth               *AuthHandler
	Client             *ClientHandler
	User               *UserHandler
	APIKey             *APIKeyHandler
	HostedAccount      *HostedAccountHandler
	HostedOwner        *HostedOwnerHandler
	Usage              *UsageHandler
	Redeem             *RedeemHandler
	UserInvite         *UserInviteHandler
	RedeemPurchase     *RedeemPurchaseHandler
	Subscription       *SubscriptionHandler
	Announcement       *AnnouncementHandler
	Admin              *AdminHandlers
	Gateway            *GatewayHandler
	OpenAIGateway      *OpenAIGatewayHandler
	AntigravityGateway *AntigravityGatewayHandler
	GrokGateway        *GrokGatewayHandler
	Setting            *SettingHandler
	Totp               *TotpHandler
	Payment            *PaymentHandler
	PaymentWebhook     *PaymentWebhookHandler
	CryptoPay          *CryptoPayHandler
	// AITPInstallCode serves one-time install codes (/api/v1/keys/:id/install-code, /i/:code).
	AITPInstallCode *AITPInstallCodeHandler
	// Status serves the public status page (/api/v1/status).
	Status *StatusHandler
	// HostedSelfOnboard: hosting applications and owner pause/withdraw (P2c).
	HostedSelfOnboard *HostedSelfOnboardHandler
	// MarketListing: owner side of the sharing market (P3a).
	MarketListing *MarketListingHandler
	// MarketEarnings: the owner's own earnings and conversion (P3a).
	MarketEarnings *MarketEarningsHandler
	// MarketPayouts: the owner's payout addresses and requests.
	MarketPayouts *MarketPayoutsHandler
}

// BuildInfo contains build-time information
type BuildInfo struct {
	Version string
}
