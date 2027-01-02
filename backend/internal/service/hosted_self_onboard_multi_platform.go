package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"net/mail"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"go.uber.org/zap"

	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/grok"
	"github.com/Wei-Shaw/sub2api/internal/pkg/oauth"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
)

// SetMultiPlatformOAuthClients wires the OpenAI, Antigravity and Grok OAuth
// clients used by multi-platform self-onboarding.
func (s *HostedSelfOnboardService) SetMultiPlatformOAuthClients(
	openaiClient OpenAIOAuthClient,
	antigravityClient AntigravityOAuthClient,
	grokClient GrokOAuthClient,
) {
	if s == nil {
		return
	}
	s.openaiOAuthClient = openaiClient
	s.antigravityOAuthClient = antigravityClient
	s.grokOAuthClient = grokClient
}

func isSelfOnboardSupportedPlatform(platform string) bool {
	switch platform {
	case PlatformAnthropic, PlatformOpenAI, PlatformAntigravity, PlatformGrok:
		return true
	default:
		return false
	}
}

func normalizeSelfOnboardPlatform(raw string) (string, bool) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return PlatformAnthropic, true
	}
	if !isSelfOnboardSupportedPlatform(p) {
		return "", false
	}
	return p, true
}

func isSelfOnboardPlatformVisible(platform string) bool {
	switch platform {
	case PlatformAnthropic, PlatformOpenAI:
		return true
	case PlatformAntigravity, PlatformGrok:
		return IsGroupPlatformUserVisible(platform)
	default:
		return false
	}
}

func hostedSelfOnboardVisiblePlatforms() []string {
	platforms := []string{PlatformAnthropic, PlatformOpenAI}
	if IsGroupPlatformUserVisible(PlatformAntigravity) {
		platforms = append(platforms, PlatformAntigravity)
	}
	if IsGroupPlatformUserVisible(PlatformGrok) {
		platforms = append(platforms, PlatformGrok)
	}
	return platforms
}

func (s *HostedSelfOnboardService) ownerFeeRatesByPlatform(ctx context.Context, userID int64, siteRate float64, platforms []string) map[string]float64 {
	if userID <= 0 || s.repo == nil {
		return nil
	}
	existing, err := s.repo.OwnerGroupFeeRatesByPlatform(ctx, userID)
	if err != nil {
		s.log(ctx).Warn("hosted.self_onboard.fee_rates_by_platform_read_failed", zap.Int64("user_id", userID), zap.Error(err))
		return nil
	}
	out := make(map[string]float64, len(platforms))
	siteValid := ValidHostedSelfFeeRate(siteRate)
	for _, p := range platforms {
		if rate, ok := existing[p]; ok {
			if validHostedFeeRate(rate) {
				out[p] = rate
			}
			continue
		}
		if siteValid {
			out[p] = siteRate
		}
	}
	return out
}

func newSelfOnboardAuthPendingError(retryAfterSeconds int64) error {
	if retryAfterSeconds < 1 {
		retryAfterSeconds = 5
	}
	return ErrSelfOnboardAuthPending.WithMetadata(map[string]string{
		"retry_after_seconds": strconv.FormatInt(retryAfterSeconds, 10),
	})
}

func (s *HostedSelfOnboardService) resolveExchangeProxyURL(ctx context.Context, proxyInput *HostedProxyInput, cfg HostedSelfOnboardSettings) (string, error) {
	var proxyURL string
	var err error
	if proxyInput != nil {
		if err := s.checkProxyResolvesPublic(ctx, proxyInput.Host); err != nil {
			return "", err
		}
		proxyURL = hostedProxyURL(proxyInput)
	} else {
		if cfg.ExchangeProxyID <= 0 {
			return "", ErrSelfOnboardProxyRequired
		}
		proxyURL, err = s.platformExchangeProxyURL(ctx, cfg.ExchangeProxyID)
		if err != nil {
			return "", err
		}
	}
	if strings.TrimSpace(proxyURL) == "" {
		return "", ErrSelfOnboardProxyRequired
	}
	return proxyURL, nil
}

// CreateAuthURLForPlatform starts an authorization session (PKCE for Anthropic,
// OpenAI, Antigravity; Device Code for Grok) bound to the user.
func (s *HostedSelfOnboardService) CreateAuthURLForPlatform(ctx context.Context, userID int64, in HostedAuthURLInput) (*HostedAuthURL, error) {
	if userID <= 0 {
		return nil, ErrSelfOnboardNotFound
	}
	cfg, err := s.Settings(ctx)
	if err != nil {
		return nil, ErrSelfOnboardUnavailable.WithCause(err)
	}
	if !cfg.Enabled {
		return nil, ErrSelfOnboardDisabled
	}

	platform, ok := normalizeSelfOnboardPlatform(in.Platform)
	if !ok {
		return nil, ErrSelfOnboardInvalidInput
	}
	if !isSelfOnboardPlatformVisible(platform) {
		return nil, ErrSelfOnboardDisabled
	}

	// Platform client / pre-check validation before burning the rate-limit slot.
	var proxyInput *HostedProxyInput
	if in.Proxy != nil {
		proxyInput, err = NormalizeHostedProxyInput(in.Proxy)
		if err != nil {
			return nil, err
		}
	}
	switch platform {
	case PlatformOpenAI:
		if s.openaiOAuthClient == nil {
			return nil, ErrSelfOnboardUnavailable
		}
	case PlatformAntigravity:
		if s.antigravityOAuthClient == nil || !s.antigravityOAuthClient.IsConfigured() {
			return nil, ErrAntigravityOAuthNotConfigured
		}
	case PlatformGrok:
		if s.grokOAuthClient == nil {
			return nil, ErrSelfOnboardUnavailable
		}
		if proxyInput == nil && cfg.ExchangeProxyID <= 0 {
			return nil, ErrSelfOnboardProxyRequired
		}
	}

	n, err := s.store.CountAuthURL(ctx, userID, hostedSelfOnboardAuthURLWindow)
	if err != nil {
		return nil, ErrSelfOnboardUnavailable.WithCause(err)
	}
	if n > hostedSelfOnboardAuthURLLimit {
		return nil, ErrSelfOnboardRateLimited
	}

	sessionID, err := s.newSessionID()
	if err != nil {
		return nil, ErrSelfOnboardUnavailable.WithCause(err)
	}

	switch platform {
	case PlatformAnthropic:
		state, err := oauth.GenerateState()
		if err != nil {
			return nil, ErrSelfOnboardUnavailable.WithCause(err)
		}
		verifier, err := oauth.GenerateCodeVerifier()
		if err != nil {
			return nil, ErrSelfOnboardUnavailable.WithCause(err)
		}
		expiresAt := s.now().UTC().Add(hostedSelfOnboardSessionTTL).Truncate(time.Second)
		if err := s.store.SaveSession(ctx, sessionID, &HostedOnboardSession{
			UserID:       userID,
			Platform:     PlatformAnthropic,
			Purpose:      hostedSelfOnboardSessionPurpose,
			State:        state,
			CodeVerifier: verifier,
			ExpiresAt:    expiresAt,
		}, hostedSelfOnboardSessionTTL); err != nil {
			return nil, ErrSelfOnboardUnavailable.WithCause(err)
		}
		return &HostedAuthURL{
			SessionID: sessionID,
			AuthURL:   oauth.BuildAuthorizationURL(state, oauth.GenerateCodeChallenge(verifier), oauth.ScopeInference),
			ExpiresAt: expiresAt,
			Platform:  PlatformAnthropic,
			AuthFlow:  HostedAuthFlowPKCE,
		}, nil

	case PlatformOpenAI:
		state, err := openai.GenerateState()
		if err != nil {
			return nil, ErrSelfOnboardUnavailable.WithCause(err)
		}
		verifier, err := openai.GenerateCodeVerifier()
		if err != nil {
			return nil, ErrSelfOnboardUnavailable.WithCause(err)
		}
		redirectURI := openai.DefaultRedirectURI
		expiresAt := s.now().UTC().Add(hostedSelfOnboardSessionTTL).Truncate(time.Second)
		if err := s.store.SaveSession(ctx, sessionID, &HostedOnboardSession{
			UserID:       userID,
			Platform:     PlatformOpenAI,
			Purpose:      hostedSelfOnboardPurposeOpenAI,
			State:        state,
			CodeVerifier: verifier,
			RedirectURI:  redirectURI,
			ExpiresAt:    expiresAt,
		}, hostedSelfOnboardSessionTTL); err != nil {
			return nil, ErrSelfOnboardUnavailable.WithCause(err)
		}
		return &HostedAuthURL{
			SessionID: sessionID,
			AuthURL:   openai.BuildAuthorizationURL(state, openai.GenerateCodeChallenge(verifier), redirectURI),
			ExpiresAt: expiresAt,
			Platform:  PlatformOpenAI,
			AuthFlow:  HostedAuthFlowPKCE,
		}, nil

	case PlatformAntigravity:
		state, err := antigravity.GenerateState()
		if err != nil {
			return nil, ErrSelfOnboardUnavailable.WithCause(err)
		}
		verifier, err := antigravity.GenerateCodeVerifier()
		if err != nil {
			return nil, ErrSelfOnboardUnavailable.WithCause(err)
		}
		expiresAt := s.now().UTC().Add(hostedSelfOnboardSessionTTL).Truncate(time.Second)
		if err := s.store.SaveSession(ctx, sessionID, &HostedOnboardSession{
			UserID:       userID,
			Platform:     PlatformAntigravity,
			Purpose:      hostedSelfOnboardPurposeAntigravity,
			State:        state,
			CodeVerifier: verifier,
			ExpiresAt:    expiresAt,
		}, hostedSelfOnboardSessionTTL); err != nil {
			return nil, ErrSelfOnboardUnavailable.WithCause(err)
		}
		return &HostedAuthURL{
			SessionID: sessionID,
			AuthURL:   antigravity.BuildAuthorizationURL("", s.antigravityOAuthClient.ClientID(), state, antigravity.GenerateCodeChallenge(verifier)),
			ExpiresAt: expiresAt,
			Platform:  PlatformAntigravity,
			AuthFlow:  HostedAuthFlowPKCE,
		}, nil

	case PlatformGrok:
		proxyURL, err := s.resolveExchangeProxyURL(ctx, proxyInput, cfg)
		if err != nil {
			return nil, err
		}
		correlationID := newHostedCorrelationID()
		dcCtx, cancel := context.WithTimeout(ctx, hostedSelfOnboardExchangeDeadline)
		dc, err := s.grokOAuthClient.StartDeviceCode(dcCtx, proxyURL)
		cancel()
		if err != nil {
			s.log(ctx).Warn("hosted self-onboard grok device code failed",
				zap.String("stage", "device_code_start"),
				zap.Int64("user_id", userID),
				zap.Bool("user_proxy", proxyInput != nil),
				zap.String("correlation_id", correlationID))
			return nil, ErrSelfOnboardExchangeFailed.WithMetadata(map[string]string{"correlation_id": correlationID})
		}
		if dc == nil || strings.TrimSpace(dc.DeviceCode) == "" || strings.TrimSpace(dc.UserCode) == "" {
			return nil, ErrSelfOnboardExchangeFailed.WithMetadata(map[string]string{"correlation_id": correlationID})
		}
		ttl := time.Duration(dc.ExpiresIn) * time.Second
		if ttl <= 0 {
			ttl = hostedSelfOnboardSessionTTL
		} else if ttl > GrokOAuthMaxSessionTTL {
			ttl = GrokOAuthMaxSessionTTL
		}
		interval := dc.Interval
		if interval < hostedSelfOnboardMinPollIntervalSec {
			interval = hostedSelfOnboardMinPollIntervalSec
		} else if interval > hostedSelfOnboardMaxPollIntervalSec {
			interval = hostedSelfOnboardMaxPollIntervalSec
		}
		expiresAt := s.now().UTC().Add(ttl).Truncate(time.Second)
		proxyHash := sha256Hex(proxyURL)
		if err := s.store.SaveSession(ctx, sessionID, &HostedOnboardSession{
			UserID:            userID,
			Platform:          PlatformGrok,
			Purpose:           hostedSelfOnboardPurposeGrok,
			DeviceCode:        strings.TrimSpace(dc.DeviceCode),
			IntervalSeconds:   interval,
			ProxySnapshotHash: proxyHash,
			ExpiresAt:         expiresAt,
		}, ttl); err != nil {
			return nil, ErrSelfOnboardUnavailable.WithCause(err)
		}
		return &HostedAuthURL{
			SessionID:               sessionID,
			ExpiresAt:               expiresAt,
			Platform:                PlatformGrok,
			AuthFlow:                HostedAuthFlowDeviceCode,
			VerificationURI:         strings.TrimSpace(dc.VerificationURI),
			VerificationURIComplete: strings.TrimSpace(dc.VerificationURIComplete),
			UserCode:                strings.TrimSpace(dc.UserCode),
			IntervalSeconds:         interval,
		}, nil

	default:
		return nil, ErrSelfOnboardInvalidInput
	}
}

func sha256Hex(v string) string {
	sum := sha256.Sum256([]byte(v))
	return hex.EncodeToString(sum[:])
}

// parseHostedOAuthCodeOrCallback parses either a pasted local callback URL
// (e.g. http://localhost:1455/auth/callback?code=...&state=... or
// https://antigravity.google/oauth-callback?code=...&state=...), a "code#state"
// pair, or a raw authorization code. When state is present, it is returned for
// verification against the stored session state.
func parseHostedOAuthCodeOrCallback(raw string) (code, state string, ok bool) {
	raw = strings.TrimSpace(raw)
	if len(raw) == 0 || len(raw) > 4096 || hasControlChars(raw, false) {
		return "", "", false
	}
	if strings.Contains(raw, "://") || strings.HasPrefix(raw, "?") || strings.Contains(raw, "?code=") || strings.Contains(raw, "&code=") {
		var query url.Values
		if strings.HasPrefix(raw, "?") {
			q, err := url.ParseQuery(raw[1:])
			if err != nil {
				return "", "", false
			}
			query = q
		} else {
			parsed, err := url.Parse(raw)
			if err != nil {
				return "", "", false
			}
			query = parsed.Query()
		}
		code = strings.TrimSpace(query.Get("code"))
		state = strings.TrimSpace(query.Get("state"))
		if !hostedOAuthCodeChars(code) {
			return "", "", false
		}
		if state != "" && (len(state) > 512 || !hostedTokenChars(state)) {
			return "", "", false
		}
		return code, state, true
	}
	if idx := strings.IndexByte(raw, '#'); idx >= 0 {
		return parseHostedAuthCode(raw)
	}
	if !hostedOAuthCodeChars(raw) {
		return "", "", false
	}
	return raw, "", true
}

func hostedOAuthCodeChars(v string) bool {
	if v == "" || len(v) > 2048 {
		return false
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		if c <= 0x20 || c >= 0x7f || c == '#' || c == '?' || c == '&' {
			return false
		}
	}
	return true
}

func (s *HostedSelfOnboardService) submitMultiPlatform(
	ctx context.Context,
	userID int64,
	platform, displayName string,
	in HostedSubmitInput,
	proxyInput *HostedProxyInput,
	cfg HostedSelfOnboardSettings,
) (*HostedApplication, error) {
	switch platform {
	case PlatformOpenAI:
		return s.submitOpenAI(ctx, userID, displayName, in, proxyInput, cfg)
	case PlatformAntigravity:
		return s.submitAntigravity(ctx, userID, displayName, in, proxyInput, cfg)
	case PlatformGrok:
		return s.submitGrok(ctx, userID, displayName, in, proxyInput, cfg)
	default:
		return nil, ErrSelfOnboardInvalidInput
	}
}

func (s *HostedSelfOnboardService) submitOpenAI(
	ctx context.Context,
	userID int64,
	displayName string,
	in HostedSubmitInput,
	proxyInput *HostedProxyInput,
	cfg HostedSelfOnboardSettings,
) (*HostedApplication, error) {
	if s.openaiOAuthClient == nil {
		return nil, ErrSelfOnboardUnavailable
	}
	authCode, state, ok := parseHostedOAuthCodeOrCallback(in.Code)
	if !ok {
		return nil, ErrSelfOnboardSessionInvalid
	}

	n, err := s.store.CountSubmit(ctx, userID, hostedSelfOnboardSubmitWindow)
	if err != nil {
		return nil, ErrSelfOnboardUnavailable.WithCause(err)
	}
	if n > hostedSelfOnboardSubmitLimit {
		return nil, ErrSelfOnboardRateLimited
	}

	pending, err := s.repo.CountPending(ctx, userID)
	if err != nil {
		return nil, ErrSelfOnboardUnavailable.WithCause(err)
	}
	if pending >= HostedSelfOnboardMaxPending {
		return nil, ErrSelfOnboardPendingLimit
	}

	proxyURL, err := s.resolveExchangeProxyURL(ctx, proxyInput, cfg)
	if err != nil {
		return nil, err
	}

	session, err := s.store.ConsumeSession(ctx, in.SessionID, userID, hostedSelfOnboardPurposeOpenAI, state, s.now())
	if err != nil {
		return nil, ErrSelfOnboardUnavailable.WithCause(err)
	}
	if session == nil {
		return nil, ErrSelfOnboardSessionInvalid
	}
	redirectURI := strings.TrimSpace(session.RedirectURI)
	if redirectURI == "" {
		redirectURI = openai.DefaultRedirectURI
	}

	correlationID := newHostedCorrelationID()
	exchangeCtx, cancel := context.WithTimeout(ctx, hostedSelfOnboardExchangeDeadline)
	tokenResp, err := s.openaiOAuthClient.ExchangeCode(exchangeCtx, authCode, session.CodeVerifier, redirectURI, proxyURL, openai.ClientID)
	cancel()
	if err != nil {
		s.log(ctx).Warn("hosted self-onboard openai exchange failed",
			zap.String("stage", "exchange"),
			zap.String("platform", PlatformOpenAI),
			zap.Int64("user_id", userID),
			zap.Bool("user_proxy", proxyInput != nil),
			zap.String("correlation_id", correlationID))
		return nil, ErrSelfOnboardExchangeFailed.WithMetadata(map[string]string{"correlation_id": correlationID})
	}

	createIn, err := validateHostedOpenAIToken(tokenResp, s.now())
	if err != nil {
		s.log(ctx).Warn("hosted self-onboard openai token rejected",
			zap.String("stage", "validate_token"),
			zap.String("platform", PlatformOpenAI),
			zap.Int64("user_id", userID),
			zap.String("reason", hostedTokenRejectReason(err)),
			zap.String("correlation_id", correlationID))
		if errors.Is(err, ErrSelfOnboardIdentityMissing) {
			return nil, ErrSelfOnboardIdentityMissing.WithMetadata(map[string]string{"correlation_id": correlationID})
		}
		return nil, ErrSelfOnboardExchangeFailed.WithMetadata(map[string]string{"correlation_id": correlationID})
	}
	createIn.UserID = userID
	createIn.DisplayName = displayName
	createIn.Platform = PlatformOpenAI
	createIn.Proxy = proxyInput
	createIn.PlanKind = in.PlanKind
	createIn.MaxPending = HostedSelfOnboardMaxPending

	return s.finalizeSubmit(ctx, userID, createIn, proxyInput, cfg, correlationID)
}

func validateHostedOpenAIToken(resp *openai.TokenResponse, now time.Time) (*HostedApplicationCreate, error) {
	if resp == nil || strings.TrimSpace(resp.AccessToken) == "" || strings.TrimSpace(resp.RefreshToken) == "" {
		return nil, errHostedTokenMissingAccess
	}
	if resp.ExpiresIn <= 0 {
		return nil, errHostedTokenExpiry
	}
	var userInfo *openai.UserInfo
	if strings.TrimSpace(resp.IDToken) != "" {
		claims, err := openai.ParseIDToken(resp.IDToken)
		if err == nil && claims != nil {
			userInfo = claims.GetUserInfo()
		}
	}
	if userInfo == nil || strings.TrimSpace(userInfo.ChatGPTAccountID) == "" {
		return nil, ErrSelfOnboardIdentityMissing
	}
	accountID := strings.TrimSpace(userInfo.ChatGPTAccountID)
	normalizedIdentity := strings.ToLower(accountID)
	var upstreamUUID string
	if canonical, ok := NormalizeUpstreamAccountUUID(accountID); ok {
		upstreamUUID = canonical
		normalizedIdentity = canonical
	}
	email := truncateRunes(strings.TrimSpace(userInfo.Email), 320)
	expiresAt := now.UTC().Add(time.Duration(resp.ExpiresIn) * time.Second)
	tokenType := strings.TrimSpace(resp.TokenType)
	if tokenType == "" {
		tokenType = "Bearer"
	}

	creds := map[string]any{
		"access_token":       strings.TrimSpace(resp.AccessToken),
		"refresh_token":      strings.TrimSpace(resp.RefreshToken),
		"expires_at":         expiresAt.Format(time.RFC3339),
		"expires_in":         resp.ExpiresIn,
		"token_type":         tokenType,
		"client_id":          openai.ClientID,
		"chatgpt_account_id": accountID,
	}
	if resp.IDToken != "" {
		creds["id_token"] = resp.IDToken
	}
	if email != "" {
		creds["email"] = email
	}
	if userInfo.ChatGPTUserID != "" {
		creds["chatgpt_user_id"] = userInfo.ChatGPTUserID
	}
	if userInfo.OrganizationID != "" {
		creds["organization_id"] = userInfo.OrganizationID
	}
	if userInfo.PlanType != "" {
		creds["plan_type"] = userInfo.PlanType
	}

	extra := map[string]any{
		"chatgpt_account_id":                           accountID,
		"openai_oauth_responses_websockets_v2_enabled": true,
		"openai_oauth_responses_websockets_v2_mode":    OpenAIWSIngressModePassthrough,
		OpenAICodexUAModeKey:                           "fixed",
		OpenAICodexInstallationIDModeKey:               "platform",
	}
	if email != "" {
		extra["email"] = email
	}

	return &HostedApplicationCreate{
		UpstreamAccountUUID:     upstreamUUID,
		UpstreamAccountIdentity: normalizedIdentity,
		UpstreamOrgUUID:         truncateRunes(strings.TrimSpace(userInfo.OrganizationID), 100),
		UpstreamEmail:           email,
		Credentials:             creds,
		CredentialsExtra:        extra,
	}, nil
}

func (s *HostedSelfOnboardService) submitAntigravity(
	ctx context.Context,
	userID int64,
	displayName string,
	in HostedSubmitInput,
	proxyInput *HostedProxyInput,
	cfg HostedSelfOnboardSettings,
) (*HostedApplication, error) {
	if s.antigravityOAuthClient == nil || !s.antigravityOAuthClient.IsConfigured() {
		return nil, ErrAntigravityOAuthNotConfigured
	}
	authCode, state, ok := parseHostedOAuthCodeOrCallback(in.Code)
	if !ok {
		return nil, ErrSelfOnboardSessionInvalid
	}

	n, err := s.store.CountSubmit(ctx, userID, hostedSelfOnboardSubmitWindow)
	if err != nil {
		return nil, ErrSelfOnboardUnavailable.WithCause(err)
	}
	if n > hostedSelfOnboardSubmitLimit {
		return nil, ErrSelfOnboardRateLimited
	}

	pending, err := s.repo.CountPending(ctx, userID)
	if err != nil {
		return nil, ErrSelfOnboardUnavailable.WithCause(err)
	}
	if pending >= HostedSelfOnboardMaxPending {
		return nil, ErrSelfOnboardPendingLimit
	}

	proxyURL, err := s.resolveExchangeProxyURL(ctx, proxyInput, cfg)
	if err != nil {
		return nil, err
	}

	session, err := s.store.ConsumeSession(ctx, in.SessionID, userID, hostedSelfOnboardPurposeAntigravity, state, s.now())
	if err != nil {
		return nil, ErrSelfOnboardUnavailable.WithCause(err)
	}
	if session == nil {
		return nil, ErrSelfOnboardSessionInvalid
	}

	correlationID := newHostedCorrelationID()
	exchangeCtx, cancel := context.WithTimeout(ctx, AntigravityOAuthFlowTimeout)
	defer cancel()

	exResp, err := s.antigravityOAuthClient.ExchangeCode(exchangeCtx, authCode, session.CodeVerifier, proxyURL)
	if err != nil || exResp == nil || strings.TrimSpace(exResp.RefreshToken) == "" {
		s.log(ctx).Warn("hosted self-onboard antigravity exchange failed",
			zap.String("stage", "exchange"),
			zap.String("platform", PlatformAntigravity),
			zap.Int64("user_id", userID),
			zap.Bool("user_proxy", proxyInput != nil),
			zap.String("correlation_id", correlationID))
		return nil, ErrSelfOnboardExchangeFailed.WithMetadata(map[string]string{"correlation_id": correlationID})
	}
	rfResp, err := s.antigravityOAuthClient.RefreshToken(exchangeCtx, exResp.RefreshToken, proxyURL)
	if err != nil || rfResp == nil || strings.TrimSpace(rfResp.AccessToken) == "" || rfResp.ExpiresIn <= 0 {
		s.log(ctx).Warn("hosted self-onboard antigravity refresh failed",
			zap.String("stage", "refresh"),
			zap.String("platform", PlatformAntigravity),
			zap.Int64("user_id", userID),
			zap.String("correlation_id", correlationID))
		return nil, ErrSelfOnboardExchangeFailed.WithMetadata(map[string]string{"correlation_id": correlationID})
	}
	userInfo, uiErr := s.antigravityOAuthClient.FetchUserInfo(exchangeCtx, rfResp.AccessToken, proxyURL)
	if uiErr != nil || userInfo == nil || strings.TrimSpace(userInfo.ID) == "" {
		s.log(ctx).Warn("hosted self-onboard antigravity identity missing",
			zap.String("stage", "userinfo"),
			zap.String("platform", PlatformAntigravity),
			zap.Int64("user_id", userID),
			zap.String("correlation_id", correlationID))
		return nil, ErrSelfOnboardIdentityMissing.WithMetadata(map[string]string{"correlation_id": correlationID})
	}

	now := s.now().UTC()
	refreshToken := strings.TrimSpace(rfResp.RefreshToken)
	if refreshToken == "" {
		refreshToken = strings.TrimSpace(exResp.RefreshToken)
	}
	expiresAt := now.Add(time.Duration(rfResp.ExpiresIn) * time.Second).UTC()
	creds := buildAntigravityCredentials(nil, rfResp.AccessToken, refreshToken, rfResp.Scope, rfResp.TokenType, s.antigravityOAuthClient.ClientID(), rfResp.ExpiresIn, expiresAt, now)
	creds[antigravityAuthVersionCredentialKey] = creds["_token_version"]

	googleID := strings.TrimSpace(userInfo.ID)
	email := truncateRunes(strings.TrimSpace(userInfo.Email), 320)
	extra := map[string]any{
		antigravity.ExtraKeyGoogleID: googleID,
	}
	if email != "" {
		extra[antigravity.ExtraKeyEmail] = email
	}
	// Best-effort LoadCodeAssist metadata enrichment (never blocks onboarding).
	lcaCtx := withAntigravityIdentityUserAgent(exchangeCtx, googleID, 0)
	if lca, lcaErr := s.antigravityOAuthClient.LoadCodeAssist(lcaCtx, rfResp.AccessToken, proxyURL); lcaErr == nil && lca != nil {
		applyLoadCodeAssistExtra(extra, lca)
	}

	return s.finalizeSubmit(ctx, userID, &HostedApplicationCreate{
		UserID:                  userID,
		DisplayName:             displayName,
		Platform:                PlatformAntigravity,
		UpstreamAccountUUID:     "",
		UpstreamAccountIdentity: googleID,
		UpstreamEmail:           email,
		Credentials:             creds,
		CredentialsExtra:        extra,
		Proxy:                   proxyInput,
		PlanKind:                in.PlanKind,
		MaxPending:              HostedSelfOnboardMaxPending,
	}, proxyInput, cfg, correlationID)
}

func (s *HostedSelfOnboardService) submitGrok(
	ctx context.Context,
	userID int64,
	displayName string,
	in HostedSubmitInput,
	proxyInput *HostedProxyInput,
	cfg HostedSelfOnboardSettings,
) (*HostedApplication, error) {
	if s.grokOAuthClient == nil {
		return nil, ErrSelfOnboardUnavailable
	}

	// Check submit rate limit WITHOUT incrementing: pending polls must not
	// burn the user's 24h submission quota.
	currentCount, err := s.store.PeekSubmitCount(ctx, userID, hostedSelfOnboardSubmitWindow)
	if err != nil {
		return nil, ErrSelfOnboardUnavailable.WithCause(err)
	}
	if currentCount >= hostedSelfOnboardSubmitLimit {
		return nil, ErrSelfOnboardRateLimited
	}

	pending, err := s.repo.CountPending(ctx, userID)
	if err != nil {
		return nil, ErrSelfOnboardUnavailable.WithCause(err)
	}
	if pending >= HostedSelfOnboardMaxPending {
		return nil, ErrSelfOnboardPendingLimit
	}

	proxyURL, err := s.resolveExchangeProxyURL(ctx, proxyInput, cfg)
	if err != nil {
		return nil, err
	}

	// Atomically verify session owner/purpose/expiry, proxy hash binding, and
	// polling interval (next_poll_at) while reserving a bounded in-flight lease
	// longer than GrokOAuthFlowTimeout so slow upstream calls cannot overlap.
	proxyHash := sha256Hex(proxyURL)
	claim, err := s.store.ClaimDevicePoll(ctx, in.SessionID, userID, hostedSelfOnboardPurposeGrok, proxyHash, hostedSelfOnboardPollLeaseSec, s.now())
	if err != nil {
		return nil, ErrSelfOnboardUnavailable.WithCause(err)
	}
	if claim == nil {
		return nil, ErrSelfOnboardSessionInvalid
	}
	switch claim.Status {
	case HostedDevicePollWait:
		return nil, newSelfOnboardAuthPendingError(claim.RetryAfterSeconds)
	case HostedDevicePollProxyMismatch:
		return nil, ErrSelfOnboardProxyInvalid
	case HostedDevicePollOK:
	default:
		return nil, ErrSelfOnboardSessionInvalid
	}
	session := claim.Session
	if session == nil || strings.TrimSpace(session.DeviceCode) == "" {
		return nil, ErrSelfOnboardSessionInvalid
	}

	correlationID := newHostedCorrelationID()
	pollCtx, cancel := context.WithTimeout(ctx, GrokOAuthFlowTimeout)
	defer cancel()

	tokResp, err := s.grokOAuthClient.PollDeviceToken(pollCtx, session.DeviceCode, proxyURL)
	if err != nil {
		if grok.IsOAuthErrorKind(err, grok.ErrKindAuthorizationPending) {
			updatedInterval, bErr := s.store.RecordDevicePollBackoff(
				context.WithoutCancel(ctx), in.SessionID, userID, hostedSelfOnboardPurposeGrok,
				0, hostedSelfOnboardMaxPollIntervalSec, s.now(),
			)
			if bErr != nil {
				return nil, ErrSelfOnboardUnavailable.WithCause(bErr)
			}
			if updatedInterval <= 0 {
				return nil, ErrSelfOnboardSessionInvalid
			}
			return nil, newSelfOnboardAuthPendingError(updatedInterval)
		}
		if grok.IsOAuthErrorKind(err, grok.ErrKindSlowDown) {
			updatedInterval, bErr := s.store.RecordDevicePollBackoff(
				context.WithoutCancel(ctx), in.SessionID, userID, hostedSelfOnboardPurposeGrok,
				hostedSelfOnboardSlowDownStepSec, hostedSelfOnboardMaxPollIntervalSec, s.now(),
			)
			if bErr != nil {
				return nil, ErrSelfOnboardUnavailable.WithCause(bErr)
			}
			if updatedInterval <= 0 {
				return nil, ErrSelfOnboardSessionInvalid
			}
			return nil, newSelfOnboardAuthPendingError(updatedInterval)
		}
		if grok.IsOAuthErrorKind(err, grok.ErrKindExpiredToken) || grok.IsOAuthErrorKind(err, grok.ErrKindAccessDenied) {
			_ = s.store.DeleteSession(context.WithoutCancel(ctx), in.SessionID, userID, hostedSelfOnboardPurposeGrok)
			_, _ = s.store.CountSubmit(context.WithoutCancel(ctx), userID, hostedSelfOnboardSubmitWindow)
			return nil, ErrSelfOnboardSessionInvalid
		}
		if grok.IsOAuthErrorKind(err, grok.ErrKindAccountAuthRevoked) || grok.IsOAuthErrorKind(err, grok.ErrKindClientConfig) {
			_ = s.store.DeleteSession(context.WithoutCancel(ctx), in.SessionID, userID, hostedSelfOnboardPurposeGrok)
			_, _ = s.store.CountSubmit(context.WithoutCancel(ctx), userID, hostedSelfOnboardSubmitWindow)
		} else {
			// Release the in-flight lease back to the normal interval on transient failures.
			_, _ = s.store.RecordDevicePollBackoff(
				context.WithoutCancel(ctx), in.SessionID, userID, hostedSelfOnboardPurposeGrok,
				0, hostedSelfOnboardMaxPollIntervalSec, s.now(),
			)
		}
		s.log(ctx).Warn("hosted self-onboard grok poll failed",
			zap.String("stage", "device_poll"),
			zap.String("platform", PlatformGrok),
			zap.Int64("user_id", userID),
			zap.Bool("user_proxy", proxyInput != nil),
			zap.String("correlation_id", correlationID))
		return nil, ErrSelfOnboardExchangeFailed.WithMetadata(map[string]string{"correlation_id": correlationID})
	}

	// Token issued by upstream: session is now terminal — delete it and
	// atomically enforce the 24h submission rate limit (fail closed).
	_ = s.store.DeleteSession(context.WithoutCancel(ctx), in.SessionID, userID, hostedSelfOnboardPurposeGrok)
	submitCount, countErr := s.store.CountSubmit(ctx, userID, hostedSelfOnboardSubmitWindow)
	if countErr != nil {
		return nil, ErrSelfOnboardUnavailable.WithCause(countErr)
	}
	if submitCount > hostedSelfOnboardSubmitLimit {
		return nil, ErrSelfOnboardRateLimited
	}

	if tokResp == nil || strings.TrimSpace(tokResp.AccessToken) == "" || strings.TrimSpace(tokResp.RefreshToken) == "" || tokResp.ExpiresIn <= 0 {
		s.log(ctx).Warn("hosted self-onboard grok token invalid",
			zap.String("stage", "validate_token"),
			zap.String("platform", PlatformGrok),
			zap.Int64("user_id", userID),
			zap.String("correlation_id", correlationID))
		return nil, ErrSelfOnboardExchangeFailed.WithMetadata(map[string]string{"correlation_id": correlationID})
	}

	sub, subErr := s.grokOAuthClient.FetchUserSubscription(withGrokNormalizedIdentity(pollCtx), tokResp.AccessToken, proxyURL)
	if subErr != nil || sub == nil || strings.TrimSpace(sub.UserID) == "" {
		s.log(ctx).Warn("hosted self-onboard grok identity missing",
			zap.String("stage", "userinfo"),
			zap.String("platform", PlatformGrok),
			zap.Int64("user_id", userID),
			zap.String("correlation_id", correlationID))
		return nil, ErrSelfOnboardIdentityMissing.WithMetadata(map[string]string{"correlation_id": correlationID})
	}
	if strings.TrimSpace(sub.UserBlockedReason) != "" {
		s.log(ctx).Warn("hosted self-onboard grok account blocked",
			zap.String("stage", "validate_account"),
			zap.String("platform", PlatformGrok),
			zap.Int64("user_id", userID),
			zap.String("correlation_id", correlationID))
		return nil, ErrGrokAccountBlocked.WithMetadata(map[string]string{"correlation_id": correlationID})
	}
	if !sub.HasGrokCodeAccess {
		s.log(ctx).Warn("hosted self-onboard grok subscription missing",
			zap.String("stage", "validate_account"),
			zap.String("platform", PlatformGrok),
			zap.Int64("user_id", userID),
			zap.String("correlation_id", correlationID))
		return nil, ErrGrokSubscriptionRequired.WithMetadata(map[string]string{"correlation_id": correlationID})
	}

	now := s.now().UTC()
	expiresAt := now.Add(time.Duration(tokResp.ExpiresIn) * time.Second).UTC()
	creds := buildGrokCredentials(nil, tokResp.AccessToken, tokResp.RefreshToken, tokResp.Scope, tokResp.TokenType, s.grokOAuthClient.ClientID(), tokResp.ExpiresIn, expiresAt, now)
	creds[grokAuthVersionCredentialKey] = creds["_token_version"]

	extra := make(map[string]any)
	applyGrokSubscriptionExtra(extra, sub)

	rawUID := strings.TrimSpace(sub.UserID)
	normalizedIdentity := rawUID
	var upstreamUUID string
	if canonical, ok := NormalizeUpstreamAccountUUID(rawUID); ok {
		upstreamUUID = canonical
		normalizedIdentity = canonical
	}
	email := truncateRunes(strings.TrimSpace(sub.Email), 320)

	return s.finalizeSubmit(ctx, userID, &HostedApplicationCreate{
		UserID:                  userID,
		DisplayName:             displayName,
		Platform:                PlatformGrok,
		UpstreamAccountUUID:     upstreamUUID,
		UpstreamAccountIdentity: normalizedIdentity,
		UpstreamEmail:           email,
		Credentials:             creds,
		CredentialsExtra:        extra,
		Proxy:                   proxyInput,
		PlanKind:                in.PlanKind,
		MaxPending:              HostedSelfOnboardMaxPending,
	}, proxyInput, cfg, correlationID)
}

func (s *HostedSelfOnboardService) finalizeSubmit(
	ctx context.Context,
	userID int64,
	createIn *HostedApplicationCreate,
	proxyInput *HostedProxyInput,
	cfg HostedSelfOnboardSettings,
	correlationID string,
) (*HostedApplication, error) {
	app, err := s.repo.CreatePending(ctx, createIn)
	if err != nil {
		if infraerrors.FromError(err).Reason != infraerrors.UnknownReason {
			return nil, err
		}
		s.log(ctx).Error("hosted self-onboard insert failed",
			zap.String("stage", "insert"),
			zap.String("platform", createIn.Platform),
			zap.Int64("user_id", userID),
			zap.String("correlation_id", correlationID))
		return nil, ErrSelfOnboardUnavailable
	}
	s.log(ctx).Info("hosted self-onboard application submitted",
		zap.String("stage", "submitted"),
		zap.String("platform", createIn.Platform),
		zap.Int64("user_id", userID),
		zap.Int64("application_id", app.ID),
		zap.String("correlation_id", correlationID))

	// Automatic approval: only with the user's own proxy and the switch on.
	if proxyInput != nil {
		if s.autoApproveOn(ctx, cfg) {
			return s.autoApprove(ctx, app, correlationID), nil
		}
		if cfg.AutoApproveEnabled {
			return s.readBackApplication(ctx, app, correlationID), nil
		}
	}
	return app, nil
}

func buildMultiPlatformHostedApprovedAccount(
	app *HostedApplicationSecrets,
	platform string,
	in HostedApproveInput,
	cfg HostedSelfOnboardSettings,
) (*HostedApprovedAccountSpec, error) {
	if !isSelfOnboardSupportedPlatform(platform) {
		return nil, ErrSelfOnboardInvalidState
	}
	refreshToken, _ := app.Credentials["refresh_token"].(string)
	if strings.TrimSpace(refreshToken) == "" {
		return nil, ErrSelfOnboardInvalidState
	}
	if _, ok := hostedCredentialExpiry(app.Credentials["expires_at"]); !ok {
		return nil, ErrSelfOnboardInvalidState
	}

	credentials := maps.Clone(app.Credentials)
	extra := maps.Clone(app.CredentialsExtra)
	if extra == nil {
		extra = make(map[string]any)
	}
	extra["hosted_application_id"] = app.ID

	switch platform {
	case PlatformOpenAI:
		if _, ok := extra["openai_oauth_responses_websockets_v2_enabled"]; !ok {
			extra["openai_oauth_responses_websockets_v2_enabled"] = true
		}
		if _, ok := extra["openai_oauth_responses_websockets_v2_mode"]; !ok {
			extra["openai_oauth_responses_websockets_v2_mode"] = OpenAIWSIngressModePassthrough
		}
		if _, ok := extra[OpenAICodexUAModeKey]; !ok {
			extra[OpenAICodexUAModeKey] = "fixed"
		}
		if _, ok := extra[OpenAICodexInstallationIDModeKey]; !ok {
			extra[OpenAICodexInstallationIDModeKey] = "platform"
		}
		if _, ok := extra["chatgpt_account_id"]; !ok && strings.TrimSpace(app.UpstreamAccountIdentity) != "" {
			extra["chatgpt_account_id"] = strings.TrimSpace(app.UpstreamAccountIdentity)
		}
		if _, ok := extra["email"]; !ok && strings.TrimSpace(app.UpstreamEmail) != "" {
			extra["email"] = strings.TrimSpace(app.UpstreamEmail)
		}
	case PlatformAntigravity:
		if !HasAntigravityAccountMarker(credentials) {
			return nil, ErrSelfOnboardInvalidState
		}
		if _, ok := extra[antigravity.ExtraKeyGoogleID]; !ok && strings.TrimSpace(app.UpstreamAccountIdentity) != "" {
			extra[antigravity.ExtraKeyGoogleID] = strings.TrimSpace(app.UpstreamAccountIdentity)
		}
		if _, ok := extra[antigravity.ExtraKeyEmail]; !ok && strings.TrimSpace(app.UpstreamEmail) != "" {
			extra[antigravity.ExtraKeyEmail] = strings.TrimSpace(app.UpstreamEmail)
		}
	case PlatformGrok:
		if !HasGrokAccountMarker(credentials) {
			return nil, ErrSelfOnboardInvalidState
		}
		if _, ok := extra[grok.ExtraKeyXAIUserID]; !ok && strings.TrimSpace(app.UpstreamAccountIdentity) != "" {
			extra[grok.ExtraKeyXAIUserID] = strings.TrimSpace(app.UpstreamAccountIdentity)
		}
		if _, ok := extra[grok.ExtraKeyEmail]; !ok && strings.TrimSpace(app.UpstreamEmail) != "" {
			extra[grok.ExtraKeyEmail] = strings.TrimSpace(app.UpstreamEmail)
		}
	default:
		return nil, ErrSelfOnboardInvalidState
	}

	name := fmt.Sprintf("自助托管 #%d %s", app.ID, app.DisplayName)
	groupName, groupNameAlt, groupDesc := hostedOwnerGroupNamesForPlatform(platform, app.UserEmail, app.UserID)
	return &HostedApprovedAccountSpec{
		Name:             truncateUTF8Bytes(name, 100),
		Platform:         platform,
		AccountType:      AccountTypeOAuth,
		Credentials:      credentials,
		Extra:            extra,
		Concurrency:      in.Concurrency,
		Priority:         in.Priority,
		GroupName:        groupName,
		GroupNameAlt:     groupNameAlt,
		GroupDescription: groupDesc,
		FeeRate:          cfg.FeeRate,
	}, nil
}

func hostedCredentialExpiry(v any) (time.Time, bool) {
	if unix, ok := hostedCredentialUnix(v); ok && unix > 0 {
		return time.Unix(unix, 0).UTC(), true
	}
	if s, ok := v.(string); ok {
		s = strings.TrimSpace(s)
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			return t.UTC(), true
		}
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}

const hostedOwnerGroupNameMultiPlatformEmailMaxBytes = 52

func hostedOwnerGroupPlatformLabel(platform string) string {
	switch platform {
	case PlatformOpenAI:
		return "Codex"
	case PlatformAntigravity:
		return "Antigravity"
	case PlatformGrok:
		return "Grok"
	default:
		return ""
	}
}

func hostedOwnerGroupNamesForPlatform(platform, email string, userID int64) (name, alt, description string) {
	if platform == "" || platform == PlatformAnthropic {
		return hostedOwnerGroupNames(email, userID)
	}
	label := hostedOwnerGroupPlatformLabel(platform)
	if label == "" {
		return hostedOwnerGroupNames(email, userID)
	}
	email = strings.TrimSpace(email)
	if addr, err := mail.ParseAddress(email); err != nil || addr.Address != email || strings.Count(email, "@") != 1 ||
		!utf8.ValidString(email) || hasControlChars(email, false) {
		return fmt.Sprintf("托管-%s-%d", label, userID), "", fmt.Sprintf("自助托管：用户 #%d 的 %s 专属托管组", userID, label)
	}
	shown := truncateUTF8Bytes(email, hostedOwnerGroupNameMultiPlatformEmailMaxBytes)
	prefix := "托管 · " + label + " · "
	return prefix + shown, fmt.Sprintf("%s%s #%d", prefix, shown, userID),
		fmt.Sprintf("自助托管：%s（用户 #%d）的 %s 专属托管组", email, userID, label)
}
