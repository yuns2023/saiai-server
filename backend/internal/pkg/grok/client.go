package grok

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/httpclient"
)

// ClientConfig configures the Grok OAuth and control-plane HTTP client.
type ClientConfig struct {
	ClientID         string
	ClientIdentifier string
	ClientVersion    string
	UserAgent        string

	// Optional endpoint overrides for unit tests only. Production always uses
	// the fixed official xAI endpoints to prevent SSRF.
	DeviceCodeURL    string
	TokenURL         string
	ChatProxyBaseURL string

	// Optional per-request timeout cap (defaults to DefaultRequestTimeout).
	RequestTimeout time.Duration
}

// Client talks to auth.x.ai (RFC 8628 Device Code & token refresh) and
// cli-chat-proxy.grok.com/v1 (user subscription status).
type Client struct {
	clientID         string
	clientIdentifier string
	clientVersion    string
	userAgent        string
	deviceCodeURL    string
	tokenURL         string
	chatProxyBaseURL string
	requestTimeout   time.Duration
}

// NewClient constructs a Client using production defaults for empty fields.
func NewClient(cfg ClientConfig) *Client {
	clientID := strings.TrimSpace(cfg.ClientID)
	if clientID == "" {
		clientID = DefaultClientID
	}
	clientIdentifier := strings.TrimSpace(cfg.ClientIdentifier)
	if clientIdentifier == "" {
		clientIdentifier = DefaultClientIdentifier
	}
	clientVersion := strings.TrimSpace(cfg.ClientVersion)
	if clientVersion == "" {
		clientVersion = DefaultClientVersion
	}
	userAgent := strings.TrimSpace(cfg.UserAgent)
	if userAgent == "" {
		userAgent = DefaultUserAgent
	}
	deviceCodeURL := strings.TrimSpace(cfg.DeviceCodeURL)
	if deviceCodeURL == "" {
		deviceCodeURL = DeviceCodeURL
	}
	tokenURL := strings.TrimSpace(cfg.TokenURL)
	if tokenURL == "" {
		tokenURL = TokenURL
	}
	chatProxyBaseURL := strings.TrimRight(strings.TrimSpace(cfg.ChatProxyBaseURL), "/")
	if chatProxyBaseURL == "" {
		chatProxyBaseURL = ChatProxyBaseURL
	}
	timeout := cfg.RequestTimeout
	if timeout <= 0 {
		timeout = DefaultRequestTimeout
	}
	return &Client{
		clientID:         clientID,
		clientIdentifier: clientIdentifier,
		clientVersion:    clientVersion,
		userAgent:        userAgent,
		deviceCodeURL:    deviceCodeURL,
		tokenURL:         tokenURL,
		chatProxyBaseURL: chatProxyBaseURL,
		requestTimeout:   timeout,
	}
}

// ClientID returns the configured OAuth client ID.
func (c *Client) ClientID() string {
	if c == nil {
		return DefaultClientID
	}
	return c.clientID
}

// DeviceCodeResponse represents an RFC 8628 device authorization response.
type DeviceCodeResponse struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int64  `json:"expires_in"`
	Interval                int64  `json:"interval"`
}

// TokenResponse represents an OAuth 2.1 token response from auth.x.ai.
// id_token is intentionally neither parsed nor retained.
type TokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int64  `json:"expires_in"`
	Scope        string `json:"scope"`
	TokenType    string `json:"token_type"`
}

// UserSubscriptionResponse represents GET /v1/user?include=subscription.
type UserSubscriptionResponse struct {
	UserID                    string `json:"userId"`
	Email                     string `json:"email"`
	SubscriptionTier          string `json:"subscriptionTier"`
	HasGrokCodeAccess         bool   `json:"hasGrokCodeAccess"`
	UserBlockedReason         string `json:"userBlockedReason"`
	CodingDataRetentionOptOut bool   `json:"codingDataRetentionOptOut"`
}

// BillingPeriod represents the current billing window in GET /v1/billing?format=credits.
type BillingPeriod struct {
	Type  string `json:"type"`
	Start string `json:"start"`
	End   string `json:"end"`
}

// BillingProductUsage represents per-product percentage breakdown inside billing config.
type BillingProductUsage struct {
	Product      string  `json:"product"`
	UsagePercent float64 `json:"usagePercent"`
}

// BillingConfig represents the sanitized usage fields in GET /v1/billing?format=credits.
type BillingConfig struct {
	CurrentPeriod        *BillingPeriod        `json:"currentPeriod,omitempty"`
	CreditUsagePercent   *float64              `json:"creditUsagePercent,omitempty"`
	ProductUsage         []BillingProductUsage `json:"productUsage,omitempty"`
	IsUnifiedBillingUser bool                  `json:"isUnifiedBillingUser"`
	BillingPeriodStart   string                `json:"billingPeriodStart,omitempty"`
	BillingPeriodEnd     string                `json:"billingPeriodEnd,omitempty"`
}

// BillingResponse represents GET /v1/billing?format=credits.
type BillingResponse struct {
	Config *BillingConfig `json:"config,omitempty"`
}

// GenerateSessionID produces a 32-byte (64 hex chars) cryptographically random session ID.
func GenerateSessionID() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func (c *Client) doRequest(ctx context.Context, req *http.Request, proxyURL string) (int, []byte, error) {
	reqCtx, cancel := context.WithTimeout(ctx, c.requestTimeout)
	defer cancel()
	req = req.WithContext(reqCtx)
	// Never send ambient cookies to auth.x.ai or Cloudflare-fronted proxy.
	req.Header.Del("Cookie")

	httpClient, err := httpclient.GetClient(httpclient.Options{
		ProxyURL:              strings.TrimSpace(proxyURL),
		Timeout:               c.requestTimeout,
		ResponseHeaderTimeout: c.requestTimeout,
	})
	if err != nil {
		return 0, nil, &OAuthError{
			Kind:        ErrKindTransient,
			SafeMessage: "failed to initialize upstream http client",
		}
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return 0, nil, classifyTransportError(err)
	}
	defer func() { _ = resp.Body.Close() }()

	limited := io.LimitReader(resp.Body, MaxResponseBodyBytes+1)
	body, err := io.ReadAll(limited)
	if err != nil {
		return resp.StatusCode, nil, classifyTransportError(err)
	}
	if int64(len(body)) > MaxResponseBodyBytes {
		return resp.StatusCode, nil, &OAuthError{
			Kind:        ErrKindTransient,
			HTTPStatus:  resp.StatusCode,
			SafeMessage: "upstream response exceeded size limit",
		}
	}
	return resp.StatusCode, body, nil
}

// StartDeviceCode initiates an RFC 8628 device authorization flow against auth.x.ai.
func (c *Client) StartDeviceCode(ctx context.Context, proxyURL string) (*DeviceCodeResponse, error) {
	form := url.Values{}
	form.Set("client_id", c.clientID)
	form.Set("scope", DefaultScopes)

	req, err := http.NewRequest(http.MethodPost, c.deviceCodeURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, &OAuthError{Kind: ErrKindTransient, SafeMessage: "failed to build device code request"}
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	status, body, err := c.doRequest(ctx, req, proxyURL)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, classifyHTTPError(status, body)
	}

	var out DeviceCodeResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, &OAuthError{
			Kind:        ErrKindTransient,
			HTTPStatus:  status,
			SafeMessage: "invalid device code response json",
		}
	}
	out.DeviceCode = strings.TrimSpace(out.DeviceCode)
	out.UserCode = strings.TrimSpace(out.UserCode)
	out.VerificationURI = strings.TrimSpace(out.VerificationURI)
	out.VerificationURIComplete = strings.TrimSpace(out.VerificationURIComplete)
	if out.DeviceCode == "" || out.UserCode == "" || (out.VerificationURIComplete == "" && out.VerificationURI == "") {
		return nil, &OAuthError{
			Kind:        ErrKindTransient,
			HTTPStatus:  status,
			SafeMessage: "device code response missing required fields",
		}
	}
	if out.ExpiresIn <= 0 {
		out.ExpiresIn = 1800
	}
	if out.Interval <= 0 {
		out.Interval = 5
	}
	return &out, nil
}

// PollDeviceToken exchanges an approved device_code for OAuth tokens.
// Pending/slow_down/expired_token/access_denied are returned as distinct ErrorKinds.
func (c *Client) PollDeviceToken(ctx context.Context, deviceCode, proxyURL string) (*TokenResponse, error) {
	form := url.Values{}
	form.Set("grant_type", DeviceCodeGrantType)
	form.Set("client_id", c.clientID)
	form.Set("device_code", strings.TrimSpace(deviceCode))

	req, err := http.NewRequest(http.MethodPost, c.tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, &OAuthError{Kind: ErrKindTransient, SafeMessage: "failed to build device token request"}
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	status, body, err := c.doRequest(ctx, req, proxyURL)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, classifyDeviceTokenHTTPError(status, body)
	}

	var out TokenResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, &OAuthError{
			Kind:        ErrKindTransient,
			HTTPStatus:  status,
			SafeMessage: "invalid device token response json",
		}
	}
	if strings.TrimSpace(out.AccessToken) == "" || strings.TrimSpace(out.RefreshToken) == "" || out.ExpiresIn <= 0 {
		return nil, &OAuthError{
			Kind:        ErrKindTransient,
			HTTPStatus:  status,
			SafeMessage: "device token response missing required fields",
		}
	}
	return &out, nil
}

// RefreshToken exchanges a refresh token for a fresh access token (and optional
// rotated refresh token). Requires non-empty access_token and expires_in > 0.
func (c *Client) RefreshToken(ctx context.Context, refreshToken, proxyURL string) (*TokenResponse, error) {
	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("client_id", c.clientID)
	form.Set("refresh_token", strings.TrimSpace(refreshToken))

	req, err := http.NewRequest(http.MethodPost, c.tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, &OAuthError{Kind: ErrKindTransient, SafeMessage: "failed to build token refresh request"}
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	status, body, err := c.doRequest(ctx, req, proxyURL)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, classifyHTTPError(status, body)
	}

	var out TokenResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, &OAuthError{
			Kind:        ErrKindTransient,
			HTTPStatus:  status,
			SafeMessage: "invalid token refresh response json",
		}
	}
	if strings.TrimSpace(out.AccessToken) == "" || out.ExpiresIn <= 0 {
		return nil, &OAuthError{
			Kind:        ErrKindTransient,
			HTTPStatus:  status,
			SafeMessage: "token refresh response missing access_token or expires_in",
		}
	}
	return &out, nil
}

// FetchUserSubscription calls GET /v1/user?include=subscription on the Grok
// subscription proxy (non-billable control-plane check).
func (c *Client) FetchUserSubscription(ctx context.Context, accessToken, proxyURL string) (*UserSubscriptionResponse, error) {
	req, err := http.NewRequest(http.MethodGet, c.chatProxyBaseURL+UserSubscriptionPath, nil)
	if err != nil {
		return nil, &OAuthError{Kind: ErrKindTransient, SafeMessage: "failed to build user subscription request"}
	}
	ident, ver, ua := c.clientIdentifier, c.clientVersion, c.userAgent
	if override, ok := RequestIdentityFromContext(ctx); ok {
		ident, ver, ua = override.ClientIdentifier, override.ClientVersion, override.UserAgent
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(accessToken))
	req.Header.Set(TokenAuthHeaderName, TokenAuthHeaderValue)
	req.Header.Set("x-grok-client-identifier", ident)
	req.Header.Set("x-grok-client-version", ver)
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept", "application/json")

	status, body, err := c.doRequest(ctx, req, proxyURL)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, classifyHTTPError(status, body)
	}

	var out UserSubscriptionResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, &OAuthError{
			Kind:        ErrKindTransient,
			HTTPStatus:  status,
			SafeMessage: "invalid user subscription response json",
		}
	}
	return &out, nil
}

// FetchBilling calls GET /v1/billing?format=credits on the Grok subscription
// proxy (non-billable control-plane quota query).
func (c *Client) FetchBilling(ctx context.Context, accessToken, proxyURL string) (*BillingResponse, error) {
	req, err := http.NewRequest(http.MethodGet, c.chatProxyBaseURL+BillingCreditsPath, nil)
	if err != nil {
		return nil, &OAuthError{Kind: ErrKindTransient, SafeMessage: "failed to build billing request"}
	}
	ident, ver, ua := c.clientIdentifier, c.clientVersion, c.userAgent
	if override, ok := RequestIdentityFromContext(ctx); ok {
		ident, ver, ua = override.ClientIdentifier, override.ClientVersion, override.UserAgent
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(accessToken))
	req.Header.Set(TokenAuthHeaderName, TokenAuthHeaderValue)
	req.Header.Set("x-grok-client-identifier", ident)
	req.Header.Set("x-grok-client-version", ver)
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept", "application/json")

	status, body, err := c.doRequest(ctx, req, proxyURL)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, classifyHTTPError(status, body)
	}

	var out BillingResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, &OAuthError{
			Kind:        ErrKindTransient,
			HTTPStatus:  status,
			SafeMessage: "invalid billing response json",
		}
	}
	if out.Config == nil || out.Config.CreditUsagePercent == nil {
		return nil, &OAuthError{
			Kind:        ErrKindTransient,
			HTTPStatus:  status,
			SafeMessage: "billing response missing config or creditUsagePercent",
		}
	}
	return &out, nil
}
