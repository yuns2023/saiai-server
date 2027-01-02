package antigravity

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/httpclient"
)

// ClientConfig configures the Antigravity OAuth / Cloud Code HTTP client.
type ClientConfig struct {
	ClientID     string
	ClientSecret string
	UserAgent    string

	// Optional endpoint overrides for unit tests only. Production always uses
	// the fixed official Google endpoints to prevent SSRF.
	TokenURL         string
	UserInfoURL      string
	CloudCodeBaseURL string

	// Optional per-request timeout cap (defaults to DefaultRequestTimeout).
	RequestTimeout time.Duration
}

// Client talks to Google OAuth and Cloud Code internal endpoints.
type Client struct {
	clientID         string
	clientSecret     string
	userAgent        string
	tokenURL         string
	userInfoURL      string
	cloudCodeBaseURL string
	requestTimeout   time.Duration
}

// NewClient constructs a Client using production defaults for empty URLs/IDs.
func NewClient(cfg ClientConfig) *Client {
	clientID := strings.TrimSpace(cfg.ClientID)
	if clientID == "" {
		clientID = DefaultClientID
	}
	userAgent := strings.TrimSpace(cfg.UserAgent)
	if userAgent == "" {
		userAgent = DefaultUserAgent
	}
	tokenURL := strings.TrimSpace(cfg.TokenURL)
	if tokenURL == "" {
		tokenURL = TokenURL
	}
	userInfoURL := strings.TrimSpace(cfg.UserInfoURL)
	if userInfoURL == "" {
		userInfoURL = UserInfoURL
	}
	cloudCodeBaseURL := strings.TrimRight(strings.TrimSpace(cfg.CloudCodeBaseURL), "/")
	if cloudCodeBaseURL == "" {
		cloudCodeBaseURL = CloudCodeBaseURL
	}
	timeout := cfg.RequestTimeout
	if timeout <= 0 {
		timeout = DefaultRequestTimeout
	}
	return &Client{
		clientID:         clientID,
		clientSecret:     strings.TrimSpace(cfg.ClientSecret),
		userAgent:        userAgent,
		tokenURL:         tokenURL,
		userInfoURL:      userInfoURL,
		cloudCodeBaseURL: cloudCodeBaseURL,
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

// IsConfigured reports whether client_secret is present.
func (c *Client) IsConfigured() bool {
	return c != nil && c.clientSecret != ""
}

// TokenResponse represents a Google OAuth 2.0 token response.
// id_token is intentionally not parsed or retained.
type TokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int64  `json:"expires_in"`
	Scope        string `json:"scope"`
	TokenType    string `json:"token_type"`
}

// UserInfo represents the Google userinfo response.
type UserInfo struct {
	ID            string `json:"id"`
	Email         string `json:"email"`
	VerifiedEmail bool   `json:"verified_email"`
	Name          string `json:"name"`
}

// TierInfo represents a Cloud Code tier entry.
type TierInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// IneligibleTier represents an ineligible Cloud Code tier entry (safe fields only).
type IneligibleTier struct {
	ReasonCode string `json:"reasonCode"`
	TierID     string `json:"tierId"`
}

// LoadCodeAssistResponse represents the v1internal:loadCodeAssist response.
type LoadCodeAssistResponse struct {
	CloudAICompanionProject string           `json:"cloudaicompanionProject"`
	CurrentTier             *TierInfo        `json:"currentTier"`
	PaidTier                *TierInfo        `json:"paidTier"`
	AllowedTiers            []TierInfo       `json:"allowedTiers"`
	IneligibleTiers         []IneligibleTier `json:"ineligibleTiers"`
}

// EffectiveTier returns PaidTier if populated with an ID/Name, else CurrentTier.
func (r *LoadCodeAssistResponse) EffectiveTier() *TierInfo {
	if r == nil {
		return nil
	}
	if r.PaidTier != nil && (r.PaidTier.ID != "" || r.PaidTier.Name != "") {
		return r.PaidTier
	}
	return r.CurrentTier
}

// QuotaBucket represents one bucket in retrieveUserQuotaSummary.
// RemainingFraction is a pointer so missing (nil) is distinct from real 0.
type QuotaBucket struct {
	BucketID          string   `json:"bucketId"`
	DisplayName       string   `json:"displayName"`
	Window            string   `json:"window"`
	ResetTime         string   `json:"resetTime"`
	RemainingFraction *float64 `json:"remainingFraction"`
}

// QuotaGroup represents a group of quota buckets in retrieveUserQuotaSummary.
type QuotaGroup struct {
	DisplayName string        `json:"displayName"`
	Description string        `json:"description"`
	Buckets     []QuotaBucket `json:"buckets"`
}

// QuotaSummaryResponse represents the v1internal:retrieveUserQuotaSummary response.
type QuotaSummaryResponse struct {
	Description string       `json:"description"`
	Groups      []QuotaGroup `json:"groups"`
}

func (c *Client) ensureConfigured() error {
	if c == nil || c.clientSecret == "" {
		return &OAuthError{
			Kind:        ErrKindNotConfigured,
			SafeMessage: "antigravity oauth client_secret is not configured",
		}
	}
	return nil
}

func (c *Client) doRequest(ctx context.Context, req *http.Request, proxyURL string) (int, []byte, error) {
	reqCtx, cancel := context.WithTimeout(ctx, c.requestTimeout)
	defer cancel()
	req = req.WithContext(reqCtx)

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

// ExchangeCode exchanges an authorization code and PKCE verifier for tokens.
// Requires a non-empty refresh_token in the response.
func (c *Client) ExchangeCode(ctx context.Context, code, codeVerifier, proxyURL string) (*TokenResponse, error) {
	if err := c.ensureConfigured(); err != nil {
		return nil, err
	}
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("client_id", c.clientID)
	form.Set("client_secret", c.clientSecret)
	form.Set("code", strings.TrimSpace(code))
	form.Set("code_verifier", strings.TrimSpace(codeVerifier))
	form.Set("redirect_uri", DefaultRedirectURI)
	form.Set("scope", ExchangeScope)

	req, err := http.NewRequest(http.MethodPost, c.tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, &OAuthError{Kind: ErrKindTransient, SafeMessage: "failed to build token exchange request"}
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
			SafeMessage: "invalid token exchange response json",
		}
	}
	if strings.TrimSpace(out.RefreshToken) == "" {
		return nil, &OAuthError{
			Kind:        ErrKindTransient,
			HTTPStatus:  status,
			SafeMessage: "token exchange response missing refresh_token",
		}
	}
	return &out, nil
}

// RefreshToken exchanges a refresh token for a fresh access token using all 6
// RefreshScopes. Requires non-empty access_token and expires_in > 0.
func (c *Client) RefreshToken(ctx context.Context, refreshToken, proxyURL string) (*TokenResponse, error) {
	if err := c.ensureConfigured(); err != nil {
		return nil, err
	}
	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("client_id", c.clientID)
	form.Set("client_secret", c.clientSecret)
	form.Set("refresh_token", strings.TrimSpace(refreshToken))
	form.Set("scope", RefreshScopes)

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

// FetchUserInfo retrieves basic Google profile metadata for the access token.
func (c *Client) FetchUserInfo(ctx context.Context, accessToken, proxyURL string) (*UserInfo, error) {
	req, err := http.NewRequest(http.MethodGet, c.userInfoURL, nil)
	if err != nil {
		return nil, &OAuthError{Kind: ErrKindTransient, SafeMessage: "failed to build userinfo request"}
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(accessToken))
	req.Header.Set("Accept", "application/json")

	status, body, err := c.doRequest(ctx, req, proxyURL)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, classifyHTTPError(status, body)
	}

	var out UserInfo
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, &OAuthError{
			Kind:        ErrKindTransient,
			HTTPStatus:  status,
			SafeMessage: "invalid userinfo response json",
		}
	}
	return &out, nil
}

// LoadCodeAssist calls /v1internal:loadCodeAssist with ANTIGRAVITY IDE metadata.
func (c *Client) LoadCodeAssist(ctx context.Context, accessToken, proxyURL string) (*LoadCodeAssistResponse, error) {
	payload := []byte(`{"metadata":{"ideType":"ANTIGRAVITY"}}`)
	req, err := http.NewRequest(http.MethodPost, c.cloudCodeBaseURL+LoadCodeAssistPath, bytes.NewReader(payload))
	if err != nil {
		return nil, &OAuthError{Kind: ErrKindTransient, SafeMessage: "failed to build loadCodeAssist request"}
	}
	ua := RequestUserAgentFromContext(ctx)
	if ua == "" {
		ua = c.userAgent
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(accessToken))
	req.Header.Set("User-Agent", ua)
	req.Header.Set("X-Aicode-Account-Track", DefaultAccountTrack)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	status, body, err := c.doRequest(ctx, req, proxyURL)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, classifyHTTPError(status, body)
	}

	var out LoadCodeAssistResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, &OAuthError{
			Kind:        ErrKindTransient,
			HTTPStatus:  status,
			SafeMessage: "invalid loadCodeAssist response json",
		}
	}
	return &out, nil
}

// RetrieveUserQuotaSummary calls /v1internal:retrieveUserQuotaSummary.
func (c *Client) RetrieveUserQuotaSummary(ctx context.Context, accessToken, projectID, proxyURL string) (*QuotaSummaryResponse, error) {
	payload, err := json.Marshal(struct {
		Project string `json:"project,omitempty"`
	}{
		Project: strings.TrimSpace(projectID),
	})
	if err != nil {
		return nil, &OAuthError{Kind: ErrKindTransient, SafeMessage: "failed to encode quota summary request"}
	}
	req, err := http.NewRequest(http.MethodPost, c.cloudCodeBaseURL+RetrieveUserQuotaSummaryPath, bytes.NewReader(payload))
	if err != nil {
		return nil, &OAuthError{Kind: ErrKindTransient, SafeMessage: "failed to build quota summary request"}
	}
	ua := RequestUserAgentFromContext(ctx)
	if ua == "" {
		ua = c.userAgent
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(accessToken))
	req.Header.Set("User-Agent", ua)
	req.Header.Set("X-Aicode-Account-Track", DefaultAccountTrack)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	status, body, err := c.doRequest(ctx, req, proxyURL)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, classifyHTTPError(status, body)
	}

	var out QuotaSummaryResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, &OAuthError{
			Kind:        ErrKindTransient,
			HTTPStatus:  status,
			SafeMessage: "invalid quota summary response json",
		}
	}
	return &out, nil
}
