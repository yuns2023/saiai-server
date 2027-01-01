//go:build unit

package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/grok"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/stretchr/testify/require"
)

// ---- multi-platform OAuth fakes ----

type hostedFakeOpenAIOAuth struct {
	resp        *openai.TokenResponse
	err         error
	calls       int
	code        string
	verifier    string
	redirectURI string
	proxyURL    string
	clientID    string
}

func (f *hostedFakeOpenAIOAuth) ExchangeCode(_ context.Context, code, codeVerifier, redirectURI, proxyURL, clientID string) (*openai.TokenResponse, error) {
	f.calls++
	f.code = code
	f.verifier = codeVerifier
	f.redirectURI = redirectURI
	f.proxyURL = proxyURL
	f.clientID = clientID
	return f.resp, f.err
}

func (f *hostedFakeOpenAIOAuth) RefreshToken(context.Context, string, string) (*openai.TokenResponse, error) {
	return f.resp, f.err
}

func (f *hostedFakeOpenAIOAuth) RefreshTokenWithClientID(context.Context, string, string, string) (*openai.TokenResponse, error) {
	return f.resp, f.err
}

type hostedFakeAntigravityOAuth struct {
	clientID   string
	configured bool
	exResp     *antigravity.TokenResponse
	exErr      error
	rfResp     *antigravity.TokenResponse
	rfErr      error
	userInfo   *antigravity.UserInfo
	uiErr      error
	lcaResp    *antigravity.LoadCodeAssistResponse
	lcaErr     error
	exCalls    int
	lastProxy  string
	lastCode   string
}

func (f *hostedFakeAntigravityOAuth) ClientID() string {
	if f.clientID != "" {
		return f.clientID
	}
	return antigravity.DefaultClientID
}
func (f *hostedFakeAntigravityOAuth) IsConfigured() bool { return f.configured }
func (f *hostedFakeAntigravityOAuth) ExchangeCode(_ context.Context, code, _, proxyURL string) (*antigravity.TokenResponse, error) {
	f.exCalls++
	f.lastCode = code
	f.lastProxy = proxyURL
	return f.exResp, f.exErr
}
func (f *hostedFakeAntigravityOAuth) RefreshToken(_ context.Context, _, proxyURL string) (*antigravity.TokenResponse, error) {
	f.lastProxy = proxyURL
	return f.rfResp, f.rfErr
}
func (f *hostedFakeAntigravityOAuth) FetchUserInfo(_ context.Context, _, proxyURL string) (*antigravity.UserInfo, error) {
	f.lastProxy = proxyURL
	return f.userInfo, f.uiErr
}
func (f *hostedFakeAntigravityOAuth) LoadCodeAssist(_ context.Context, _, _ string) (*antigravity.LoadCodeAssistResponse, error) {
	return f.lcaResp, f.lcaErr
}
func (f *hostedFakeAntigravityOAuth) RetrieveUserQuotaSummary(context.Context, string, string, string) (*antigravity.QuotaSummaryResponse, error) {
	return nil, nil
}

type hostedFakeGrokOAuth struct {
	clientID     string
	startResp    *grok.DeviceCodeResponse
	startErr     error
	pollResp     *grok.TokenResponse
	pollErr      error
	pollErrQueue []error
	subResp      *grok.UserSubscriptionResponse
	subErr       error
	startCalls   int
	pollCalls    int
	lastProxy    string
	lastDevCode  string
	pollHook     func()
}

func (f *hostedFakeGrokOAuth) ClientID() string {
	if f.clientID != "" {
		return f.clientID
	}
	return grok.DefaultClientID
}
func (f *hostedFakeGrokOAuth) StartDeviceCode(_ context.Context, proxyURL string) (*grok.DeviceCodeResponse, error) {
	f.startCalls++
	f.lastProxy = proxyURL
	return f.startResp, f.startErr
}
func (f *hostedFakeGrokOAuth) PollDeviceToken(_ context.Context, deviceCode, proxyURL string) (*grok.TokenResponse, error) {
	f.pollCalls++
	f.lastDevCode = deviceCode
	f.lastProxy = proxyURL
	if f.pollHook != nil {
		f.pollHook()
	}
	if len(f.pollErrQueue) > 0 {
		err := f.pollErrQueue[0]
		f.pollErrQueue = f.pollErrQueue[1:]
		if err != nil {
			return nil, err
		}
	}
	if f.pollErr != nil {
		return nil, f.pollErr
	}
	return f.pollResp, nil
}
func (f *hostedFakeGrokOAuth) RefreshToken(context.Context, string, string) (*grok.TokenResponse, error) {
	return nil, nil
}
func (f *hostedFakeGrokOAuth) FetchUserSubscription(_ context.Context, _, proxyURL string) (*grok.UserSubscriptionResponse, error) {
	f.lastProxy = proxyURL
	return f.subResp, f.subErr
}
func (f *hostedFakeGrokOAuth) FetchBilling(context.Context, string, string) (*grok.BillingResponse, error) {
	return nil, errors.New("billing must never be required during self-onboard")
}

func makeFakeOpenAIIDToken(t *testing.T, email, chatgptAccountID, planType string, exp int64) string {
	t.Helper()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	claims := map[string]any{
		"sub":   "auth0|user123",
		"email": email,
		"exp":   exp,
		"https://api.openai.com/auth": map[string]any{
			"chatgpt_account_id": chatgptAccountID,
			"chatgpt_user_id":    "user-xyz",
			"chatgpt_plan_type":  planType,
			"organizations": []map[string]any{
				{"id": "org-oai-1", "is_default": true},
			},
		},
	}
	raw, err := json.Marshal(claims)
	require.NoError(t, err)
	payload := base64.RawURLEncoding.EncodeToString(raw)
	return header + "." + payload + ".fakesig"
}

type multiPlatformHostedHarness struct {
	*hostedHarness
	openai *hostedFakeOpenAIOAuth
	agy    *hostedFakeAntigravityOAuth
	grok   *hostedFakeGrokOAuth
}

func newMultiPlatformHostedHarness(t *testing.T) *multiPlatformHostedHarness {
	t.Helper()
	prevAgy := domain.CurrentAntigravitySwitches()
	prevGrok := domain.CurrentGrokSwitches()
	t.Cleanup(func() {
		domain.SetAntigravitySwitches(prevAgy)
		domain.SetGrokSwitches(prevGrok)
	})
	domain.SetAntigravitySwitches(domain.AntigravitySwitches{})
	domain.SetGrokSwitches(domain.GrokSwitches{})

	base := newHostedHarness(t)
	oai := &hostedFakeOpenAIOAuth{
		resp: &openai.TokenResponse{
			AccessToken:  "oai-access-secret-1",
			RefreshToken: "oai-refresh-secret-1",
			IDToken:      makeFakeOpenAIIDToken(t, "codex@example.com", "A1B2C3D4-1111-4222-8333-444455556666", "plus", time.Now().Add(time.Hour).Unix()),
			TokenType:    "Bearer",
			ExpiresIn:    3600,
		},
	}
	agy := &hostedFakeAntigravityOAuth{
		configured: true,
		exResp: &antigravity.TokenResponse{
			AccessToken:  "agy-ex-access",
			RefreshToken: "agy-refresh-secret-1",
			ExpiresIn:    3600,
			TokenType:    "Bearer",
		},
		rfResp: &antigravity.TokenResponse{
			AccessToken:  "agy-rf-access-secret-1",
			RefreshToken: "agy-refresh-secret-1",
			ExpiresIn:    3600,
			TokenType:    "Bearer",
			Scope:        antigravity.RefreshScopes,
		},
		userInfo: &antigravity.UserInfo{
			ID:    "109876543210987654321",
			Email: "agy@example.com",
		},
		lcaResp: &antigravity.LoadCodeAssistResponse{
			CloudAICompanionProject: "proj-agy-1",
			PaidTier:                &antigravity.TierInfo{ID: "pro", Name: "Pro"},
		},
	}
	grk := &hostedFakeGrokOAuth{
		startResp: &grok.DeviceCodeResponse{
			DeviceCode:              "grok-secret-device-code-NEVER-LEAK",
			UserCode:                "ABCD-1234",
			VerificationURI:         "https://accounts.x.ai/activate",
			VerificationURIComplete: "https://accounts.x.ai/activate?user_code=ABCD-1234",
			ExpiresIn:               900,
			Interval:                5,
		},
		pollResp: &grok.TokenResponse{
			AccessToken:  "grok-access-secret-1",
			RefreshToken: "grok-refresh-secret-1",
			ExpiresIn:    21600,
			TokenType:    "Bearer",
			Scope:        grok.DefaultScopes,
		},
		subResp: &grok.UserSubscriptionResponse{
			UserID:            "xai-user-998877",
			Email:             "grok@example.com",
			SubscriptionTier:  "supergrok_heavy",
			HasGrokCodeAccess: true,
		},
	}
	base.svc.SetMultiPlatformOAuthClients(oai, agy, grk)
	return &multiPlatformHostedHarness{
		hostedHarness: base,
		openai:        oai,
		agy:           agy,
		grok:          grk,
	}
}

// ---- tests ----

func TestHostedConfigMultiPlatformVisibilityAndFeeRates(t *testing.T) {
	h := newMultiPlatformHostedHarness(t)
	h.settings.values[SettingKeyHostedSelfFeeRate] = "0.02"
	h.repo.ownerFeesByPlatform = map[string]float64{
		PlatformAnthropic: 0.05,
		PlatformOpenAI:    0.03,
	}
	h.repo.ownerFee, h.repo.ownerFeeOK = 0.05, true

	// Default: AGY & Grok switches off -> only anthropic + openai visible.
	cfg, err := h.svc.Config(context.Background(), 5)
	require.NoError(t, err)
	require.Equal(t, []string{PlatformAnthropic, PlatformOpenAI}, cfg.Platforms)
	require.Equal(t, map[string]float64{PlatformAnthropic: 0.05, PlatformOpenAI: 0.03}, cfg.FeeRatesByPlatform)
	require.NotNil(t, cfg.FeeRate)
	require.Equal(t, 0.05, *cfg.FeeRate)

	// Turn AGY UserVisible on -> antigravity appears with site default rate.
	domain.SetAntigravitySwitches(domain.AntigravitySwitches{PlatformEnabled: true, UserVisibleEnabled: true})
	cfg, err = h.svc.Config(context.Background(), 5)
	require.NoError(t, err)
	require.Equal(t, []string{PlatformAnthropic, PlatformOpenAI, PlatformAntigravity}, cfg.Platforms)
	require.Equal(t, 0.02, cfg.FeeRatesByPlatform[PlatformAntigravity])

	// Turn Grok UserVisible on -> all 4 platforms visible.
	domain.SetGrokSwitches(domain.GrokSwitches{PlatformEnabled: true, UserVisibleEnabled: true})
	cfg, err = h.svc.Config(context.Background(), 5)
	require.NoError(t, err)
	require.Equal(t, []string{PlatformAnthropic, PlatformOpenAI, PlatformAntigravity, PlatformGrok}, cfg.Platforms)
	require.Equal(t, 0.02, cfg.FeeRatesByPlatform[PlatformGrok])

	// PlatformEnabled=false forces UserVisible off (effective gate).
	domain.SetAntigravitySwitches(domain.AntigravitySwitches{PlatformEnabled: false, UserVisibleEnabled: true})
	cfg, err = h.svc.Config(context.Background(), 5)
	require.NoError(t, err)
	require.Equal(t, []string{PlatformAnthropic, PlatformOpenAI, PlatformGrok}, cfg.Platforms)
}

func TestHostedOpenAIPKCEFlowAndApprove(t *testing.T) {
	h := newMultiPlatformHostedHarness(t)
	ctx := context.Background()

	authOut, err := h.svc.CreateAuthURLForPlatform(ctx, 5, HostedAuthURLInput{Platform: PlatformOpenAI})
	require.NoError(t, err)
	require.Equal(t, PlatformOpenAI, authOut.Platform)
	require.Equal(t, HostedAuthFlowPKCE, authOut.AuthFlow)
	require.Contains(t, authOut.AuthURL, openai.AuthorizeURL)
	require.Contains(t, authOut.AuthURL, "code_challenge_method=S256")
	sess := h.store.sessions[authOut.SessionID]
	require.NotNil(t, sess)

	// Cross-platform plan kind mismatch rejected before counting/consuming.
	_, err = h.svc.Submit(ctx, 5, HostedSubmitInput{
		Platform: PlatformOpenAI, SessionID: authOut.SessionID,
		Code: "http://localhost:1455/auth/callback?code=oai-code-1&state=" + sess.State, DisplayName: "codex-1", PlanKind: HostedPlanKindMax,
	})
	require.Equal(t, "SELF_ONBOARD_INVALID_INPUT", hostedReason(err))
	require.Zero(t, h.store.submit)
	require.NotNil(t, h.store.sessions[authOut.SessionID])

	// Wrong state in callback URL rejected without consuming session.
	_, err = h.svc.Submit(ctx, 5, HostedSubmitInput{
		Platform: PlatformOpenAI, SessionID: authOut.SessionID,
		Code: "http://localhost:1455/auth/callback?code=oai-code-1&state=wrong-state", DisplayName: "codex-1", PlanKind: HostedPlanKindCodexPlus,
	})
	require.Equal(t, "SELF_ONBOARD_SESSION_INVALID", hostedReason(err))
	require.NotNil(t, h.store.sessions[authOut.SessionID])

	// Valid full callback URL succeeds.
	app, err := h.svc.Submit(ctx, 5, HostedSubmitInput{
		Platform: PlatformOpenAI, SessionID: authOut.SessionID,
		Code: "http://localhost:1455/auth/callback?code=oai-code-1&state=" + sess.State, DisplayName: "my codex", PlanKind: HostedPlanKindCodexPlus,
	})
	require.NoError(t, err)
	require.Equal(t, PlatformOpenAI, app.Platform)
	require.Equal(t, HostedPlanKindCodexPlus, app.PlanKind)
	require.Equal(t, "oai-code-1", h.openai.code)
	require.Equal(t, "socks5h://203.0.113.9:1080", h.openai.proxyURL)
	require.Len(t, h.repo.created, 1)
	created := h.repo.created[0]
	require.Equal(t, "a1b2c3d4-1111-4222-8333-444455556666", created.UpstreamAccountIdentity)
	require.Equal(t, "a1b2c3d4-1111-4222-8333-444455556666", created.UpstreamAccountUUID)
	require.Equal(t, "codex@example.com", created.UpstreamEmail)
	require.Equal(t, true, created.CredentialsExtra["openai_oauth_responses_websockets_v2_enabled"])
	require.Equal(t, OpenAIWSIngressModePassthrough, created.CredentialsExtra["openai_oauth_responses_websockets_v2_mode"])
	require.Equal(t, "fixed", created.CredentialsExtra[OpenAICodexUAModeKey])
	require.Equal(t, "platform", created.CredentialsExtra[OpenAICodexInstallationIDModeKey])

	// Raw code (without callback URL/state) also works on a fresh session.
	authOut2, err := h.svc.CreateAuthURLForPlatform(ctx, 5, HostedAuthURLInput{Platform: PlatformOpenAI})
	require.NoError(t, err)
	_, err = h.svc.Submit(ctx, 5, HostedSubmitInput{
		Platform: PlatformOpenAI, SessionID: authOut2.SessionID,
		Code: "raw-oai-code-2", DisplayName: "codex raw", PlanKind: HostedPlanKindCodexPro,
	})
	require.NoError(t, err)
	require.Equal(t, "raw-oai-code-2", h.openai.code)

	// Approve spec builds clean OpenAI OAuth account + Codex owner group name.
	cfg := ParseHostedSelfOnboardSettings(nil)
	in := HostedApproveRequest{ProxyMode: HostedApproveProxyExisting, ProxyID: 7}.Resolve(cfg)
	spec, err := buildHostedApprovedAccount(&HostedApplicationSecrets{
		HostedApplication: HostedApplication{
			ID: 10, UserID: 5, UserEmail: "alice@example.com", Platform: PlatformOpenAI, DisplayName: "my codex",
			UpstreamAccountIdentity: created.UpstreamAccountIdentity, UpstreamEmail: created.UpstreamEmail,
		},
		Credentials:      created.Credentials,
		CredentialsExtra: created.CredentialsExtra,
	}, in, cfg, h.now)
	require.NoError(t, err)
	require.Equal(t, PlatformOpenAI, spec.Platform)
	require.Equal(t, AccountTypeOAuth, spec.AccountType)
	require.Equal(t, "托管 · Codex · alice@example.com", spec.GroupName)
	require.Equal(t, "托管 · Codex · alice@example.com #5", spec.GroupNameAlt)
	require.Equal(t, true, spec.Extra["openai_oauth_responses_websockets_v2_enabled"])
	require.Equal(t, int64(10), spec.Extra["hosted_application_id"])
}

func TestHostedOpenAIIdentityMissingAndDedupe(t *testing.T) {
	h := newMultiPlatformHostedHarness(t)
	ctx := context.Background()

	// Missing chatgpt_account_id -> SELF_ONBOARD_IDENTITY_MISSING.
	h.openai.resp.IDToken = makeFakeOpenAIIDToken(t, "codex@example.com", "", "plus", time.Now().Add(time.Hour).Unix())
	authOut, err := h.svc.CreateAuthURLForPlatform(ctx, 5, HostedAuthURLInput{Platform: PlatformOpenAI})
	require.NoError(t, err)
	_, err = h.svc.Submit(ctx, 5, HostedSubmitInput{
		Platform: PlatformOpenAI, SessionID: authOut.SessionID, Code: "raw-code", DisplayName: "c", PlanKind: HostedPlanKindCodexTeam,
	})
	require.Equal(t, "SELF_ONBOARD_IDENTITY_MISSING", hostedReason(err))
	require.Empty(t, h.repo.created)

	// Duplicate returns SELF_ONBOARD_ALREADY_HOSTED.
	h.openai.resp.IDToken = makeFakeOpenAIIDToken(t, "codex@example.com", "acct-dup-1", "plus", time.Now().Add(time.Hour).Unix())
	h.repo.createErr = ErrSelfOnboardAlreadyHosted
	authOut2, err := h.svc.CreateAuthURLForPlatform(ctx, 5, HostedAuthURLInput{Platform: PlatformOpenAI})
	require.NoError(t, err)
	_, err = h.svc.Submit(ctx, 5, HostedSubmitInput{
		Platform: PlatformOpenAI, SessionID: authOut2.SessionID, Code: "raw-code", DisplayName: "c", PlanKind: HostedPlanKindCodexTeam,
	})
	require.Equal(t, "SELF_ONBOARD_ALREADY_HOSTED", hostedReason(err))
}

func TestHostedAntigravityVisibilityGatingAndPKCEFlow(t *testing.T) {
	h := newMultiPlatformHostedHarness(t)
	ctx := context.Background()

	// Visibility switch OFF -> fail closed on both auth-url and submit.
	_, err := h.svc.CreateAuthURLForPlatform(ctx, 5, HostedAuthURLInput{Platform: PlatformAntigravity})
	require.Equal(t, "SELF_ONBOARD_DISABLED", hostedReason(err))
	_, err = h.svc.Submit(ctx, 5, HostedSubmitInput{
		Platform: PlatformAntigravity, SessionID: "sess123", Code: "abc", DisplayName: "a", PlanKind: HostedPlanKindAgyPro,
	})
	require.Equal(t, "SELF_ONBOARD_DISABLED", hostedReason(err))

	// Switch ON, client_secret missing -> fail closed ANTIGRAVITY_OAUTH_NOT_CONFIGURED.
	domain.SetAntigravitySwitches(domain.AntigravitySwitches{PlatformEnabled: true, UserVisibleEnabled: true})
	h.agy.configured = false
	_, err = h.svc.CreateAuthURLForPlatform(ctx, 5, HostedAuthURLInput{Platform: PlatformAntigravity})
	require.Equal(t, "ANTIGRAVITY_OAUTH_NOT_CONFIGURED", hostedReason(err))

	// Configured -> full happy path with non-UUID Google ID.
	h.agy.configured = true
	authOut, err := h.svc.CreateAuthURLForPlatform(ctx, 5, HostedAuthURLInput{Platform: PlatformAntigravity})
	require.NoError(t, err)
	require.Equal(t, PlatformAntigravity, authOut.Platform)
	require.Equal(t, HostedAuthFlowPKCE, authOut.AuthFlow)
	require.Contains(t, authOut.AuthURL, antigravity.AuthorizeURL)
	sess := h.store.sessions[authOut.SessionID]
	require.NotNil(t, sess)

	app, err := h.svc.Submit(ctx, 5, HostedSubmitInput{
		Platform: PlatformAntigravity, SessionID: authOut.SessionID,
		Code: "https://antigravity.google/oauth-callback?code=agy-code-1&state=" + sess.State, DisplayName: "my agy", PlanKind: HostedPlanKindAgyUltra,
	})
	require.NoError(t, err)
	require.Equal(t, PlatformAntigravity, app.Platform)
	require.Len(t, h.repo.created, 1)
	created := h.repo.created[0]
	require.Empty(t, created.UpstreamAccountUUID, "numeric Google ID is not a UUID")
	require.Equal(t, "109876543210987654321", created.UpstreamAccountIdentity)
	require.Equal(t, "agy@example.com", created.UpstreamEmail)
	require.Equal(t, true, created.Credentials[AntigravityAccountMarkerKey])
	require.NotNil(t, created.Credentials[antigravityAuthVersionCredentialKey])
	require.Equal(t, "109876543210987654321", created.CredentialsExtra[antigravity.ExtraKeyGoogleID])
	require.Equal(t, "agy@example.com", created.CredentialsExtra[antigravity.ExtraKeyEmail])
	require.Equal(t, "proj-agy-1", created.CredentialsExtra[antigravity.ExtraKeyProjectID])

	// Approve spec produces agy_v2 oauth account + Antigravity group name even though access token TTL is 1h (< 24h).
	cfg := ParseHostedSelfOnboardSettings(nil)
	in := HostedApproveRequest{ProxyMode: HostedApproveProxyExisting, ProxyID: 7}.Resolve(cfg)
	spec, err := buildHostedApprovedAccount(&HostedApplicationSecrets{
		HostedApplication: HostedApplication{
			ID: 11, UserID: 5, UserEmail: "alice@example.com", Platform: PlatformAntigravity, DisplayName: "my agy",
			UpstreamAccountIdentity: created.UpstreamAccountIdentity, UpstreamEmail: created.UpstreamEmail,
		},
		Credentials:      created.Credentials,
		CredentialsExtra: created.CredentialsExtra,
	}, in, cfg, h.now.Add(2*time.Hour))
	require.NoError(t, err)
	require.Equal(t, PlatformAntigravity, spec.Platform)
	require.Equal(t, AccountTypeOAuth, spec.AccountType)
	require.Equal(t, true, spec.Credentials[AntigravityAccountMarkerKey])
	require.Equal(t, "托管 · Antigravity · alice@example.com", spec.GroupName)
	require.Equal(t, "109876543210987654321", spec.Extra[antigravity.ExtraKeyGoogleID])
}

func TestHostedGrokDeviceCodeFlowPendingDoesNotBurnSessionOrQuota(t *testing.T) {
	h := newMultiPlatformHostedHarness(t)
	ctx := context.Background()

	// Visibility switch OFF -> fail closed.
	_, err := h.svc.CreateAuthURLForPlatform(ctx, 5, HostedAuthURLInput{Platform: PlatformGrok})
	require.Equal(t, "SELF_ONBOARD_DISABLED", hostedReason(err))

	// Switch ON -> StartDeviceCode through proxy; NEVER leak device_code!
	domain.SetGrokSwitches(domain.GrokSwitches{PlatformEnabled: true, UserVisibleEnabled: true})
	authOut, err := h.svc.CreateAuthURLForPlatform(ctx, 5, HostedAuthURLInput{Platform: PlatformGrok})
	require.NoError(t, err)
	require.Equal(t, PlatformGrok, authOut.Platform)
	require.Equal(t, HostedAuthFlowDeviceCode, authOut.AuthFlow)
	require.Equal(t, "ABCD-1234", authOut.UserCode)
	require.Equal(t, "https://accounts.x.ai/activate", authOut.VerificationURI)
	require.Equal(t, "https://accounts.x.ai/activate?user_code=ABCD-1234", authOut.VerificationURIComplete)
	require.Equal(t, int64(5), authOut.IntervalSeconds)
	rawAuth, err := json.Marshal(authOut)
	require.NoError(t, err)
	require.NotContains(t, string(rawAuth), "grok-secret-device-code-NEVER-LEAK")
	var rawAuthMap map[string]any
	require.NoError(t, json.Unmarshal(rawAuth, &rawAuthMap))
	require.NotContains(t, rawAuthMap, "device_code")
	require.Equal(t, "socks5h://203.0.113.9:1080", h.grok.lastProxy)

	// Cross-platform plan_kind mismatch rejected before polling.
	_, err = h.svc.Submit(ctx, 5, HostedSubmitInput{
		Platform: PlatformGrok, SessionID: authOut.SessionID, DisplayName: "my grok", PlanKind: HostedPlanKindMax,
	})
	require.Equal(t, "SELF_ONBOARD_INVALID_INPUT", hostedReason(err))
	require.Zero(t, h.grok.pollCalls)
	require.Zero(t, h.store.submit)

	// Queue authorization_pending -> slow_down -> authorization_pending -> success.
	h.grok.pollErrQueue = []error{
		&grok.OAuthError{Kind: grok.ErrKindAuthorizationPending},
		&grok.OAuthError{Kind: grok.ErrKindSlowDown},
		&grok.OAuthError{Kind: grok.ErrKindAuthorizationPending},
		nil,
	}

	// Poll 1 (t=0): authorization_pending -> 409 SELF_ONBOARD_AUTH_PENDING, session kept, submit quota NOT incremented!
	_, err = h.svc.Submit(ctx, 5, HostedSubmitInput{
		Platform: PlatformGrok, SessionID: authOut.SessionID, DisplayName: "my grok", PlanKind: HostedPlanKindGrokHeavy,
	})
	appErr := infraerrors.FromError(err)
	require.Equal(t, int32(409), appErr.Code)
	require.Equal(t, "SELF_ONBOARD_AUTH_PENDING", appErr.Reason)
	require.Equal(t, "5", appErr.Metadata["retry_after_seconds"])
	require.Equal(t, 1, h.grok.pollCalls)
	require.NotNil(t, h.store.sessions[authOut.SessionID], "session must stay intact on authorization_pending")
	require.Zero(t, h.store.submit, "24h submit limit must NOT increment on authorization_pending")

	// Rapid poll at t+2s -> blocked locally before calling upstream PollDeviceToken!
	h.now = h.now.Add(2 * time.Second)
	_, err = h.svc.Submit(ctx, 5, HostedSubmitInput{
		Platform: PlatformGrok, SessionID: authOut.SessionID, DisplayName: "my grok", PlanKind: HostedPlanKindGrokHeavy,
	})
	appErr = infraerrors.FromError(err)
	require.Equal(t, int32(409), appErr.Code)
	require.Equal(t, "SELF_ONBOARD_AUTH_PENDING", appErr.Reason)
	require.Equal(t, "3", appErr.Metadata["retry_after_seconds"])
	require.Equal(t, 1, h.grok.pollCalls, "rapid poll must NOT hit upstream")
	require.Zero(t, h.store.submit)

	// Poll 2 (t+5s): slow_down -> persists increased interval (10s) and next_poll_at!
	h.now = h.now.Add(3 * time.Second)
	_, err = h.svc.Submit(ctx, 5, HostedSubmitInput{
		Platform: PlatformGrok, SessionID: authOut.SessionID, DisplayName: "my grok", PlanKind: HostedPlanKindGrokHeavy,
	})
	appErr = infraerrors.FromError(err)
	require.Equal(t, int32(409), appErr.Code)
	require.Equal(t, "SELF_ONBOARD_AUTH_PENDING", appErr.Reason)
	require.Equal(t, "10", appErr.Metadata["retry_after_seconds"])
	require.Equal(t, 2, h.grok.pollCalls)
	require.Equal(t, int64(10), h.store.sessions[authOut.SessionID].IntervalSeconds, "slow_down interval persisted")
	require.Zero(t, h.store.submit, "24h submit limit must NOT increment on slow_down")

	// Rapid poll at t+11s (only 6s after slow_down) -> blocked locally with 4s remaining!
	h.now = h.now.Add(6 * time.Second)
	_, err = h.svc.Submit(ctx, 5, HostedSubmitInput{
		Platform: PlatformGrok, SessionID: authOut.SessionID, DisplayName: "my grok", PlanKind: HostedPlanKindGrokHeavy,
	})
	appErr = infraerrors.FromError(err)
	require.Equal(t, int32(409), appErr.Code)
	require.Equal(t, "SELF_ONBOARD_AUTH_PENDING", appErr.Reason)
	require.Equal(t, "4", appErr.Metadata["retry_after_seconds"])
	require.Equal(t, 2, h.grok.pollCalls, "rapid poll after slow_down must NOT hit upstream")

	// Poll 3 (t+15s): allowed after 10s backoff; subsequent authorization_pending reports persisted 10s interval!
	h.now = h.now.Add(4 * time.Second)
	_, err = h.svc.Submit(ctx, 5, HostedSubmitInput{
		Platform: PlatformGrok, SessionID: authOut.SessionID, DisplayName: "my grok", PlanKind: HostedPlanKindGrokHeavy,
	})
	appErr = infraerrors.FromError(err)
	require.Equal(t, int32(409), appErr.Code)
	require.Equal(t, "SELF_ONBOARD_AUTH_PENDING", appErr.Reason)
	require.Equal(t, "10", appErr.Metadata["retry_after_seconds"], "persisted backed-off interval reported")
	require.Equal(t, 3, h.grok.pollCalls)
	require.Zero(t, h.store.submit)

	// Poll 4 (t+25s): success -> session deleted, submit quota incremented ONCE, grok_v1 marker + extra saved!
	h.now = h.now.Add(10 * time.Second)
	app, err := h.svc.Submit(ctx, 5, HostedSubmitInput{
		Platform: PlatformGrok, SessionID: authOut.SessionID, DisplayName: "my grok", PlanKind: HostedPlanKindGrokHeavy,
	})
	require.NoError(t, err)
	require.Equal(t, PlatformGrok, app.Platform)
	require.Equal(t, HostedPlanKindGrokHeavy, app.PlanKind)
	require.Nil(t, h.store.sessions[authOut.SessionID], "session deleted on terminal success")
	require.Equal(t, int64(1), h.store.submit, "submit quota incremented once on terminal success")
	require.Len(t, h.repo.created, 1)
	created := h.repo.created[0]
	require.Equal(t, "xai-user-998877", created.UpstreamAccountIdentity)
	require.Empty(t, created.UpstreamAccountUUID)
	require.Equal(t, "grok@example.com", created.UpstreamEmail)
	require.Equal(t, true, created.Credentials[GrokAccountMarkerKey])
	require.NotNil(t, created.Credentials[grokAuthVersionCredentialKey])
	require.Equal(t, "xai-user-998877", created.CredentialsExtra[grok.ExtraKeyXAIUserID])
	require.Equal(t, "supergrok_heavy", created.CredentialsExtra[grok.ExtraKeySubscriptionTier])

	// Approve spec builds grok_v1 oauth account + Grok owner group name.
	cfg := ParseHostedSelfOnboardSettings(nil)
	in := HostedApproveRequest{ProxyMode: HostedApproveProxyExisting, ProxyID: 7}.Resolve(cfg)
	spec, err := buildHostedApprovedAccount(&HostedApplicationSecrets{
		HostedApplication: HostedApplication{
			ID: 12, UserID: 5, UserEmail: "alice@example.com", Platform: PlatformGrok, DisplayName: "my grok",
			UpstreamAccountIdentity: created.UpstreamAccountIdentity, UpstreamEmail: created.UpstreamEmail,
		},
		Credentials:      created.Credentials,
		CredentialsExtra: created.CredentialsExtra,
	}, in, cfg, h.now)
	require.NoError(t, err)
	require.Equal(t, PlatformGrok, spec.Platform)
	require.Equal(t, AccountTypeOAuth, spec.AccountType)
	require.Equal(t, true, spec.Credentials[GrokAccountMarkerKey])
	require.Equal(t, "托管 · Grok · alice@example.com", spec.GroupName)
}

func TestHostedGrokDeviceCodeExpiredDeletesSessionAndProxySSRFBlocked(t *testing.T) {
	h := newMultiPlatformHostedHarness(t)
	ctx := context.Background()
	domain.SetGrokSwitches(domain.GrokSwitches{PlatformEnabled: true, UserVisibleEnabled: true})

	// No exchange proxy and no user proxy -> SELF_ONBOARD_PROXY_REQUIRED.
	delete(h.settings.values, SettingKeyHostedSelfOnboardExchangeProxyID)
	_, err := h.svc.CreateAuthURLForPlatform(ctx, 5, HostedAuthURLInput{Platform: PlatformGrok})
	require.Equal(t, "SELF_ONBOARD_PROXY_REQUIRED", hostedReason(err))

	// Private user proxy -> SELF_ONBOARD_PROXY_UNAVAILABLE (SSRF check).
	_, err = h.svc.CreateAuthURLForPlatform(ctx, 5, HostedAuthURLInput{
		Platform: PlatformGrok,
		Proxy:    &HostedProxyInput{Protocol: "http", Host: "mixed.example.com", Port: 8080},
	})
	require.Equal(t, "SELF_ONBOARD_PROXY_UNAVAILABLE", hostedReason(err))
	require.Zero(t, h.grok.startCalls)

	// Public user proxy succeeds, then expired_token deletes session and returns SELF_ONBOARD_SESSION_INVALID.
	authOut, err := h.svc.CreateAuthURLForPlatform(ctx, 5, HostedAuthURLInput{
		Platform: PlatformGrok,
		Proxy:    &HostedProxyInput{Protocol: "socks5h", Host: "proxy.example.com", Port: 1080},
	})
	require.NoError(t, err)
	h.grok.pollErr = &grok.OAuthError{Kind: grok.ErrKindExpiredToken}
	_, err = h.svc.Submit(ctx, 5, HostedSubmitInput{
		Platform: PlatformGrok, SessionID: authOut.SessionID, DisplayName: "g", PlanKind: HostedPlanKindGrokPro,
		Proxy: &HostedProxyInput{Protocol: "socks5h", Host: "proxy.example.com", Port: 1080},
	})
	require.Equal(t, "SELF_ONBOARD_SESSION_INVALID", hostedReason(err))
	require.Nil(t, h.store.sessions[authOut.SessionID], "expired device code session deleted")
}

func TestHostedGrokRejectsWithoutCodeAccessAndBlocked(t *testing.T) {
	ctx := context.Background()

	t.Run("without HasGrokCodeAccess rejected", func(t *testing.T) {
		h := newMultiPlatformHostedHarness(t)
		domain.SetGrokSwitches(domain.GrokSwitches{PlatformEnabled: true, UserVisibleEnabled: true})
		h.grok.subResp.HasGrokCodeAccess = false

		authOut, err := h.svc.CreateAuthURLForPlatform(ctx, 5, HostedAuthURLInput{Platform: PlatformGrok})
		require.NoError(t, err)
		_, err = h.svc.Submit(ctx, 5, HostedSubmitInput{
			Platform: PlatformGrok, SessionID: authOut.SessionID, DisplayName: "free-grok", PlanKind: HostedPlanKindGrokPro,
		})
		require.Equal(t, "GROK_SUBSCRIPTION_REQUIRED", hostedReason(err))
		require.Empty(t, h.repo.created, "must not create application without Grok Code access")
	})

	t.Run("blocked account rejected", func(t *testing.T) {
		h := newMultiPlatformHostedHarness(t)
		domain.SetGrokSwitches(domain.GrokSwitches{PlatformEnabled: true, UserVisibleEnabled: true})
		h.grok.subResp.UserBlockedReason = "tos_violation"

		authOut, err := h.svc.CreateAuthURLForPlatform(ctx, 5, HostedAuthURLInput{Platform: PlatformGrok})
		require.NoError(t, err)
		_, err = h.svc.Submit(ctx, 5, HostedSubmitInput{
			Platform: PlatformGrok, SessionID: authOut.SessionID, DisplayName: "blocked-grok", PlanKind: HostedPlanKindGrokPro,
		})
		require.Equal(t, "GROK_ACCOUNT_BLOCKED", hostedReason(err))
		require.Empty(t, h.repo.created)
	})
}

func TestHostedGrokProxyHashMismatchRejectedWithoutConsumingSession(t *testing.T) {
	h := newMultiPlatformHostedHarness(t)
	ctx := context.Background()
	domain.SetGrokSwitches(domain.GrokSwitches{PlatformEnabled: true, UserVisibleEnabled: true})

	proxyA := &HostedProxyInput{Protocol: "socks5h", Host: "proxy.example.com", Port: 1080}
	proxyB := &HostedProxyInput{Protocol: "socks5h", Host: "93.184.216.34", Port: 1081}

	authOut, err := h.svc.CreateAuthURLForPlatform(ctx, 5, HostedAuthURLInput{
		Platform: PlatformGrok,
		Proxy:    proxyA,
	})
	require.NoError(t, err)

	// Submit with a different proxy -> rejected BEFORE polling, session intact, quota untouched.
	_, err = h.svc.Submit(ctx, 5, HostedSubmitInput{
		Platform: PlatformGrok, SessionID: authOut.SessionID, DisplayName: "g", PlanKind: HostedPlanKindGrokPro, Proxy: proxyB,
	})
	require.Equal(t, "SELF_ONBOARD_PROXY_INVALID", hostedReason(err))
	require.Zero(t, h.grok.pollCalls, "must not poll upstream on proxy mismatch")
	require.Zero(t, h.store.submit)
	require.NotNil(t, h.store.sessions[authOut.SessionID], "session must be preserved on proxy mismatch")

	// Retry with the original matching proxy -> succeeds.
	app, err := h.svc.Submit(ctx, 5, HostedSubmitInput{
		Platform: PlatformGrok, SessionID: authOut.SessionID, DisplayName: "g", PlanKind: HostedPlanKindGrokPro, Proxy: proxyA,
	})
	require.NoError(t, err)
	require.Equal(t, PlatformGrok, app.Platform)
	require.Equal(t, 1, h.grok.pollCalls)
}

func TestHostedGrokTerminalCountSubmitEnforcedFailClosed(t *testing.T) {
	ctx := context.Background()

	t.Run("concurrent at-limit terminal poll rejected with SELF_ONBOARD_RATE_LIMITED", func(t *testing.T) {
		h := newMultiPlatformHostedHarness(t)
		domain.SetGrokSwitches(domain.GrokSwitches{PlatformEnabled: true, UserVisibleEnabled: true})
		authOut, err := h.svc.CreateAuthURLForPlatform(ctx, 5, HostedAuthURLInput{Platform: PlatformGrok})
		require.NoError(t, err)

		// Peek sees 9 (< 10), but a concurrent request bumps CountSubmit to 11 (> 10).
		h.store.submit = hostedSelfOnboardSubmitLimit - 1
		h.store.countSubmitBump = 1
		_, err = h.svc.Submit(ctx, 5, HostedSubmitInput{
			Platform: PlatformGrok, SessionID: authOut.SessionID, DisplayName: "g", PlanKind: HostedPlanKindGrokPro,
		})
		require.Equal(t, "SELF_ONBOARD_RATE_LIMITED", hostedReason(err))
		require.Empty(t, h.repo.created, "must not create application when atomic CountSubmit exceeds limit")
	})

	t.Run("counter error fails closed with SELF_ONBOARD_UNAVAILABLE", func(t *testing.T) {
		h := newMultiPlatformHostedHarness(t)
		domain.SetGrokSwitches(domain.GrokSwitches{PlatformEnabled: true, UserVisibleEnabled: true})
		authOut, err := h.svc.CreateAuthURLForPlatform(ctx, 5, HostedAuthURLInput{Platform: PlatformGrok})
		require.NoError(t, err)

		h.store.countSubmitErr = errors.New("redis down")
		_, err = h.svc.Submit(ctx, 5, HostedSubmitInput{
			Platform: PlatformGrok, SessionID: authOut.SessionID, DisplayName: "g", PlanKind: HostedPlanKindGrokPro,
		})
		require.Equal(t, "SELF_ONBOARD_UNAVAILABLE", hostedReason(err))
		require.Empty(t, h.repo.created, "must fail closed on CountSubmit error")
	})
}

func TestHostedGrokInFlightLeasePreventsOverlappingSlowPolls(t *testing.T) {
	h := newMultiPlatformHostedHarness(t)
	ctx := context.Background()
	domain.SetGrokSwitches(domain.GrokSwitches{PlatformEnabled: true, UserVisibleEnabled: true})

	authOut, err := h.svc.CreateAuthURLForPlatform(ctx, 5, HostedAuthURLInput{Platform: PlatformGrok})
	require.NoError(t, err)
	h.grok.pollErr = &grok.OAuthError{Kind: grok.ErrKindAuthorizationPending}

	// Simulate an upstream PollDeviceToken taking 12s (> 5s interval). While it is
	// in flight at t+6s, a concurrent poll MUST be rejected by the 35s in-flight
	// lease without hitting upstream; once poll 1 returns authorization_pending,
	// RecordDevicePollBackoff releases the lease back to now+5s.
	inFlightChecked := false
	h.grok.pollHook = func() {
		if inFlightChecked {
			return
		}
		inFlightChecked = true
		h.now = h.now.Add(6 * time.Second)
		_, overlapErr := h.svc.Submit(ctx, 5, HostedSubmitInput{
			Platform: PlatformGrok, SessionID: authOut.SessionID, DisplayName: "g", PlanKind: HostedPlanKindGrokPro,
		})
		appErr := infraerrors.FromError(overlapErr)
		require.Equal(t, int32(409), appErr.Code)
		require.Equal(t, "SELF_ONBOARD_AUTH_PENDING", appErr.Reason)
		require.Equal(t, "29", appErr.Metadata["retry_after_seconds"], "35s lease minus 6s elapsed")
		require.Equal(t, 1, h.grok.pollCalls, "overlapping poll must not call upstream")
		// Finish upstream call 6s later (t+12s).
		h.now = h.now.Add(6 * time.Second)
	}

	_, err = h.svc.Submit(ctx, 5, HostedSubmitInput{
		Platform: PlatformGrok, SessionID: authOut.SessionID, DisplayName: "g", PlanKind: HostedPlanKindGrokPro,
	})
	require.True(t, inFlightChecked)
	appErr := infraerrors.FromError(err)
	require.Equal(t, "SELF_ONBOARD_AUTH_PENDING", appErr.Reason)
	require.Equal(t, "5", appErr.Metadata["retry_after_seconds"], "lease released back to exact 5s interval")

	// 5s after completion, the next poll is allowed (not blocked for 35s!).
	h.grok.pollHook = nil
	h.grok.pollErr = nil
	h.now = h.now.Add(5 * time.Second)
	app, err := h.svc.Submit(ctx, 5, HostedSubmitInput{
		Platform: PlatformGrok, SessionID: authOut.SessionID, DisplayName: "g", PlanKind: HostedPlanKindGrokPro,
	})
	require.NoError(t, err)
	require.Equal(t, PlatformGrok, app.Platform)
	require.Equal(t, 2, h.grok.pollCalls)
}

func TestHostedGrokBackoffPersistFailureFailsClosed(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"authorization_pending", &grok.OAuthError{Kind: grok.ErrKindAuthorizationPending}},
		{"slow_down", &grok.OAuthError{Kind: grok.ErrKindSlowDown}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newMultiPlatformHostedHarness(t)
			domain.SetGrokSwitches(domain.GrokSwitches{PlatformEnabled: true, UserVisibleEnabled: true})
			authOut, err := h.svc.CreateAuthURLForPlatform(ctx, 5, HostedAuthURLInput{Platform: PlatformGrok})
			require.NoError(t, err)
			h.grok.pollErr = tc.err
			h.store.backoffErr = errors.New("redis write failed")

			_, err = h.svc.Submit(ctx, 5, HostedSubmitInput{
				Platform: PlatformGrok, SessionID: authOut.SessionID, DisplayName: "g", PlanKind: HostedPlanKindGrokPro,
			})
			require.Equal(t, "SELF_ONBOARD_UNAVAILABLE", hostedReason(err))
		})
	}
}

func TestHostedGrokPreservesUpstreamIntervalAbove60s(t *testing.T) {
	h := newMultiPlatformHostedHarness(t)
	ctx := context.Background()
	domain.SetGrokSwitches(domain.GrokSwitches{PlatformEnabled: true, UserVisibleEnabled: true})
	h.grok.startResp.Interval = 90

	authOut, err := h.svc.CreateAuthURLForPlatform(ctx, 5, HostedAuthURLInput{Platform: PlatformGrok})
	require.NoError(t, err)
	require.Equal(t, int64(90), authOut.IntervalSeconds, "upstream interval > 60s must not be clamped down")

	h.grok.pollErrQueue = []error{
		&grok.OAuthError{Kind: grok.ErrKindAuthorizationPending},
		&grok.OAuthError{Kind: grok.ErrKindSlowDown},
	}

	_, err = h.svc.Submit(ctx, 5, HostedSubmitInput{
		Platform: PlatformGrok, SessionID: authOut.SessionID, DisplayName: "g", PlanKind: HostedPlanKindGrokPro,
	})
	require.Equal(t, "90", infraerrors.FromError(err).Metadata["retry_after_seconds"])

	h.now = h.now.Add(90 * time.Second)
	_, err = h.svc.Submit(ctx, 5, HostedSubmitInput{
		Platform: PlatformGrok, SessionID: authOut.SessionID, DisplayName: "g", PlanKind: HostedPlanKindGrokPro,
	})
	require.Equal(t, "95", infraerrors.FromError(err).Metadata["retry_after_seconds"])
	require.Equal(t, int64(95), h.store.sessions[authOut.SessionID].IntervalSeconds)
}

func TestHostedMultiPlatformSessionPlatformMismatchRejected(t *testing.T) {
	h := newMultiPlatformHostedHarness(t)
	ctx := context.Background()

	// Create Anthropic session, try submitting as OpenAI -> rejected, session untouched.
	sid, code := h.authorize(t, 5)
	_, err := h.svc.Submit(ctx, 5, HostedSubmitInput{
		Platform: PlatformOpenAI, SessionID: sid, Code: code, DisplayName: "mismatch", PlanKind: HostedPlanKindCodexPlus,
	})
	require.Equal(t, "SELF_ONBOARD_SESSION_INVALID", hostedReason(err))
	require.NotNil(t, h.store.sessions[sid])
	require.Zero(t, h.openai.calls)
}

func TestHostedOwnerGroupNamesForPlatformBounds(t *testing.T) {
	for _, platform := range []string{PlatformAnthropic, PlatformOpenAI, PlatformAntigravity, PlatformGrok} {
		for _, local := range []string{strings.Repeat("a", 64), strings.Repeat("名", 40)} {
			name, alt, desc := hostedOwnerGroupNamesForPlatform(platform, local+"@example.com", math.MaxInt64)
			require.True(t, utf8.ValidString(name) && utf8.ValidString(alt), platform)
			require.LessOrEqual(t, len(alt), 100, platform)
			require.LessOrEqual(t, len(name)+len("-")+19, 100, platform)
			require.NotEqual(t, name, alt, platform)
			require.NotEmpty(t, desc, platform)
		}
		fallback, alt, _ := hostedOwnerGroupNamesForPlatform(platform, "", 7)
		require.NotEmpty(t, fallback)
		require.Empty(t, alt)
	}
}

func TestMultiPlatformSelfOnboardedRefreshNeverDirect(t *testing.T) {
	proxies := &hostedFakeProxies{proxies: map[int64]*Proxy{
		8: {ID: 8, Protocol: "http", Host: "198.51.100.8", Port: 3128, Status: "disabled"},
	}}
	disabledID := int64(8)

	// OpenAI
	oaiSvc := NewOpenAIOAuthService(proxies, &hostedFakeOpenAIOAuth{})
	defer oaiSvc.Stop()
	oaiAcc := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth, SelfOnboarded: true, Credentials: map[string]any{"refresh_token": "rt"}}
	_, err := oaiSvc.RefreshAccountToken(context.Background(), oaiAcc)
	require.ErrorIs(t, err, ErrAccountProxyRequired)
	oaiAcc.ProxyID = &disabledID
	_, err = oaiSvc.RefreshAccountToken(context.Background(), oaiAcc)
	require.ErrorIs(t, err, ErrAccountProxyRequired)

	// Antigravity
	agySvc := &AntigravityOAuthService{proxyRepo: proxies}
	agyAcc := &Account{ID: 2, Platform: PlatformAntigravity, Type: AccountTypeOAuth, SelfOnboarded: true}
	_, err = agySvc.resolveAccountProxyURL(context.Background(), agyAcc)
	require.ErrorIs(t, err, ErrAccountProxyRequired)
	agyAcc.ProxyID = &disabledID
	_, err = agySvc.resolveAccountProxyURL(context.Background(), agyAcc)
	require.ErrorIs(t, err, ErrAccountProxyRequired)

	// Grok
	grokSvc := &GrokOAuthService{proxyRepo: proxies}
	grokAcc := &Account{ID: 3, Platform: PlatformGrok, Type: AccountTypeOAuth, SelfOnboarded: true}
	_, err = grokSvc.resolveAccountProxyURL(context.Background(), grokAcc)
	require.ErrorIs(t, err, ErrAccountProxyRequired)
	grokAcc.ProxyID = &disabledID
	_, err = grokSvc.resolveAccountProxyURL(context.Background(), grokAcc)
	require.ErrorIs(t, err, ErrAccountProxyRequired)
}
