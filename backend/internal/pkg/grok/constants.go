package grok

import "time"

const (
	// Issuer is the xAI OIDC issuer for Grok Build / SuperGrok OAuth.
	Issuer = "https://auth.x.ai"

	// DefaultClientID is the official public OAuth2 client ID for Grok CLI.
	// Public client (auth method "none"): no client_secret is used.
	DefaultClientID = "b1a00492-073a-47ea-816f-4c329264a828"

	// DeviceCodeURL is the RFC 8628 device authorization endpoint.
	DeviceCodeURL = "https://auth.x.ai/oauth2/device/code"

	// TokenURL is the OAuth 2.1 token / refresh endpoint.
	TokenURL = "https://auth.x.ai/oauth2/token"

	// ChatProxyBaseURL is the subscription OAuth proxy base URL.
	ChatProxyBaseURL = "https://cli-chat-proxy.grok.com/v1"

	// UserSubscriptionPath is the non-billable user + subscription status path.
	UserSubscriptionPath = "/user?include=subscription"

	// BillingCreditsPath is the non-billable subscription billing/usage path.
	BillingCreditsPath = "/billing?format=credits"

	// DefaultScopes is the fixed space-joined OAuth scope set requested by Grok CLI.
	DefaultScopes = "openid profile email offline_access grok-cli:access api:access conversations:read conversations:write workspaces:read workspaces:write"

	// DeviceCodeGrantType is the RFC 8628 grant_type value.
	DeviceCodeGrantType = "urn:ietf:params:oauth:grant-type:device_code"

	// TokenAuthHeaderName and TokenAuthHeaderValue are mandatory subscription auth headers.
	TokenAuthHeaderName  = "X-XAI-Token-Auth"
	TokenAuthHeaderValue = "xai-grok-cli"

	// DefaultClientIdentifier / DefaultClientVersion / DefaultUserAgent identify
	// official Grok CLI control-plane calls (e.g. GET /user?include=subscription).
	DefaultClientIdentifier = "grok-shell"
	DefaultClientVersion    = "1.0.122"
	DefaultUserAgent        = "grok-shell/1.0.122"

	// DefaultRequestTimeout caps individual upstream HTTP calls.
	DefaultRequestTimeout = 15 * time.Second

	// MaxResponseBodyBytes caps upstream response reads to prevent OOM.
	MaxResponseBodyBytes = 1 << 20 // 1 MiB
)

// OAuth-owned non-sensitive Account.Extra keys for Grok accounts.
const (
	ExtraKeyXAIUserID                 = "xai_user_id"
	ExtraKeyEmail                     = "email"
	ExtraKeySubscriptionTier          = "subscription_tier"
	ExtraKeyCodingDataRetentionOptOut = "coding_data_retention_opt_out"
)

// OAuthOwnedExtraKeys lists Account.Extra keys managed exclusively by Grok
// OAuth onboarding and re-authorization. Ordinary admin edits must preserve
// these values from the locked DB row.
var OAuthOwnedExtraKeys = []string{
	ExtraKeyXAIUserID,
	ExtraKeyEmail,
	ExtraKeySubscriptionTier,
	ExtraKeyCodingDataRetentionOptOut,
}
