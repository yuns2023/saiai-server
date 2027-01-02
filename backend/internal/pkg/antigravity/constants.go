package antigravity

import "time"

const (
	// DefaultClientID is the default Antigravity OAuth client ID.
	DefaultClientID = "884354919052-36trc1jjb3tguiac32ov6cod268c5blh.apps.googleusercontent.com"

	// DefaultUserAgent is the default User-Agent sent to Cloud Code internal endpoints.
	DefaultUserAgent = "antigravity/cli/1.6.4 (aidev_client; os_type=linux; arch=amd64; cl=1051926885; auth_method=consumer)"

	// DefaultAccountTrack is the X-Aicode-Account-Track header sent to Cloud Code internal endpoints.
	DefaultAccountTrack = "consumer"

	// AuthorizeURL is the Google OAuth 2.0 authorization endpoint.
	AuthorizeURL = "https://accounts.google.com/o/oauth2/auth"

	// TokenURL is the Google OAuth 2.0 token endpoint.
	TokenURL = "https://oauth2.googleapis.com/token"

	// UserInfoURL is the Google OAuth 2.0 userinfo endpoint.
	UserInfoURL = "https://www.googleapis.com/oauth2/v2/userinfo"

	// CloudCodeBaseURL is the base URL for Cloud Code internal RPC endpoints.
	CloudCodeBaseURL = "https://daily-cloudcode-pa.googleapis.com"

	// DefaultRedirectURI is the fixed OAuth callback URI used by G2.
	DefaultRedirectURI = "https://antigravity.google/oauth-callback"

	// AuthorizeScope is requested when generating the authorization URL.
	AuthorizeScope = "https://www.googleapis.com/auth/flexible-api"

	// ExchangeScope is sent when exchanging an authorization code for a refresh token.
	ExchangeScope = "openid https://www.googleapis.com/auth/userinfo.email"

	// RefreshScopes is the full space-delimited scope list sent on token refresh.
	RefreshScopes = "https://www.googleapis.com/auth/cloud-platform https://www.googleapis.com/auth/userinfo.email https://www.googleapis.com/auth/userinfo.profile https://www.googleapis.com/auth/cclog https://www.googleapis.com/auth/experimentsandconfigs https://www.googleapis.com/auth/aicode"

	// LoadCodeAssistPath is the Cloud Code internal endpoint for checking account tier/project.
	LoadCodeAssistPath = "/v1internal:loadCodeAssist"

	// RetrieveUserQuotaSummaryPath is the Cloud Code internal endpoint for quota summary.
	RetrieveUserQuotaSummaryPath = "/v1internal:retrieveUserQuotaSummary"

	// DefaultRequestTimeout caps each individual upstream HTTP request.
	DefaultRequestTimeout = 10 * time.Second

	// MaxResponseBodyBytes caps upstream HTTP response bodies (1 MiB).
	MaxResponseBodyBytes = 1 << 20
)

// OAuth-owned Account.Extra metadata keys preserved across ordinary admin edits.
const (
	ExtraKeyGoogleID   = "antigravity_google_id"
	ExtraKeyEmail      = "antigravity_email"
	ExtraKeyProjectID  = "antigravity_project_id"
	ExtraKeyTierID     = "antigravity_tier_id"
	ExtraKeyTierName   = "antigravity_tier_name"
	ExtraKeyClientSeed = "antigravity_client_seed"
)

// OAuthOwnedExtraKeys lists every Extra key managed solely by Antigravity OAuth.
var OAuthOwnedExtraKeys = []string{
	ExtraKeyGoogleID,
	ExtraKeyEmail,
	ExtraKeyProjectID,
	ExtraKeyTierID,
	ExtraKeyTierName,
	ExtraKeyClientSeed,
}

// IsOAuthOwnedExtraKey reports whether key is managed exclusively by Antigravity OAuth.
func IsOAuthOwnedExtraKey(key string) bool {
	switch key {
	case ExtraKeyGoogleID, ExtraKeyEmail, ExtraKeyProjectID, ExtraKeyTierID, ExtraKeyTierName, ExtraKeyClientSeed:
		return true
	default:
		return false
	}
}
