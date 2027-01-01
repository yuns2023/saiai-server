//go:build unit

package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/grok"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type handlerHostedSettings struct {
	service.SettingRepository
	values map[string]string
}

func (s *handlerHostedSettings) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if v, ok := s.values[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}

type handlerHostedProxies struct {
	service.ProxyRepository
	proxies map[int64]*service.Proxy
}

func (p *handlerHostedProxies) GetByID(_ context.Context, id int64) (*service.Proxy, error) {
	if pr, ok := p.proxies[id]; ok {
		return pr, nil
	}
	return nil, service.ErrProxyNotFound
}

type handlerHostedStore struct {
	sessions map[string]*service.HostedOnboardSession
	authCnt  int64
	subCnt   int64
}

func (s *handlerHostedStore) SaveSession(_ context.Context, id string, sess *service.HostedOnboardSession, _ time.Duration) error {
	cp := *sess
	s.sessions[id] = &cp
	return nil
}

func (s *handlerHostedStore) ConsumeSession(_ context.Context, id string, userID int64, purpose, state string, now time.Time) (*service.HostedOnboardSession, error) {
	sess, ok := s.sessions[id]
	if !ok || sess.UserID != userID || sess.Purpose != purpose {
		return nil, nil
	}
	if state != "" && sess.State != state {
		return nil, nil
	}
	delete(s.sessions, id)
	if !now.Before(sess.ExpiresAt) {
		return nil, nil
	}
	cp := *sess
	return &cp, nil
}

func (s *handlerHostedStore) ClaimDevicePoll(_ context.Context, id string, userID int64, purpose, expectedProxyHash string, leaseSeconds int64, now time.Time) (*service.HostedDevicePollClaim, error) {
	sess, ok := s.sessions[id]
	if !ok || sess.UserID != userID || sess.Purpose != purpose || !now.Before(sess.ExpiresAt) {
		return &service.HostedDevicePollClaim{Status: service.HostedDevicePollInvalid}, nil
	}
	if sess.ProxySnapshotHash != "" && expectedProxyHash != sess.ProxySnapshotHash {
		return &service.HostedDevicePollClaim{Status: service.HostedDevicePollProxyMismatch}, nil
	}
	if !sess.NextPollAt.IsZero() && now.Before(sess.NextPollAt) {
		waitSec := int64((sess.NextPollAt.Sub(now) + time.Second - 1) / time.Second)
		if waitSec < 1 {
			waitSec = 1
		}
		return &service.HostedDevicePollClaim{Status: service.HostedDevicePollWait, RetryAfterSeconds: waitSec}, nil
	}
	interval := sess.IntervalSeconds
	if interval < 5 {
		interval = 5
	}
	lease := leaseSeconds
	if lease < interval {
		lease = interval
	}
	sess.IntervalSeconds = interval
	sess.NextPollAt = now.Add(time.Duration(lease) * time.Second)
	cp := *sess
	return &service.HostedDevicePollClaim{Status: service.HostedDevicePollOK, Session: &cp}, nil
}

func (s *handlerHostedStore) RecordDevicePollBackoff(_ context.Context, id string, userID int64, purpose string, deltaSeconds, maxIntervalSeconds int64, now time.Time) (int64, error) {
	sess, ok := s.sessions[id]
	if !ok || sess.UserID != userID || sess.Purpose != purpose {
		return 0, nil
	}
	interval := sess.IntervalSeconds
	if interval < 5 {
		interval = 5
	}
	if deltaSeconds > 0 {
		interval += deltaSeconds
	}
	if maxIntervalSeconds > 0 && interval > maxIntervalSeconds {
		interval = maxIntervalSeconds
	}
	sess.IntervalSeconds = interval
	sess.NextPollAt = now.Add(time.Duration(interval) * time.Second)
	return interval, nil
}

func (s *handlerHostedStore) DeleteSession(_ context.Context, id string, userID int64, purpose string) error {
	if sess, ok := s.sessions[id]; ok && sess.UserID == userID && sess.Purpose == purpose {
		delete(s.sessions, id)
	}
	return nil
}

func (s *handlerHostedStore) CountAuthURL(context.Context, int64, time.Duration) (int64, error) {
	s.authCnt++
	return s.authCnt, nil
}

func (s *handlerHostedStore) CountSubmit(context.Context, int64, time.Duration) (int64, error) {
	s.subCnt++
	return s.subCnt, nil
}

func (s *handlerHostedStore) PeekSubmitCount(context.Context, int64, time.Duration) (int64, error) {
	return s.subCnt, nil
}

type handlerHostedRepo struct {
	service.HostedApplicationRepository
}

func (r *handlerHostedRepo) CountPending(context.Context, int64) (int, error) { return 0, nil }
func (r *handlerHostedRepo) OwnerGroupFeeRate(context.Context, int64) (float64, bool, error) {
	return 0, false, nil
}
func (r *handlerHostedRepo) OwnerGroupFeeRatesByPlatform(context.Context, int64) (map[string]float64, error) {
	return map[string]float64{}, nil
}
func (r *handlerHostedRepo) CreatePending(_ context.Context, in *service.HostedApplicationCreate) (*service.HostedApplication, error) {
	return &service.HostedApplication{
		ID: 42, UserID: in.UserID, Status: service.HostedApplicationStatusPending,
		DisplayName: in.DisplayName, Platform: in.Platform, PlanKind: in.PlanKind, UpstreamEmail: in.UpstreamEmail,
	}, nil
}

type handlerFakeOpenAI struct{}

func (f *handlerFakeOpenAI) ExchangeCode(context.Context, string, string, string, string, string) (*openai.TokenResponse, error) {
	return nil, nil
}
func (f *handlerFakeOpenAI) RefreshToken(context.Context, string, string) (*openai.TokenResponse, error) {
	return nil, nil
}
func (f *handlerFakeOpenAI) RefreshTokenWithClientID(context.Context, string, string, string) (*openai.TokenResponse, error) {
	return nil, nil
}

type handlerFakeGrok struct {
	pollErr error
}

func (f *handlerFakeGrok) ClientID() string { return grok.DefaultClientID }
func (f *handlerFakeGrok) StartDeviceCode(context.Context, string) (*grok.DeviceCodeResponse, error) {
	return &grok.DeviceCodeResponse{
		DeviceCode:              "grok-secret-dev-code",
		UserCode:                "WXYZ-5678",
		VerificationURI:         "https://accounts.x.ai/activate",
		VerificationURIComplete: "https://accounts.x.ai/activate?user_code=WXYZ-5678",
		ExpiresIn:               600,
		Interval:                5,
	}, nil
}
func (f *handlerFakeGrok) PollDeviceToken(context.Context, string, string) (*grok.TokenResponse, error) {
	if f.pollErr != nil {
		return nil, f.pollErr
	}
	return &grok.TokenResponse{AccessToken: "at", RefreshToken: "rt", ExpiresIn: 3600, TokenType: "Bearer"}, nil
}
func (f *handlerFakeGrok) RefreshToken(context.Context, string, string) (*grok.TokenResponse, error) {
	return nil, nil
}
func (f *handlerFakeGrok) FetchUserSubscription(context.Context, string, string) (*grok.UserSubscriptionResponse, error) {
	return &grok.UserSubscriptionResponse{UserID: "xai-u-1", Email: "g@example.com", SubscriptionTier: "supergrok", HasGrokCodeAccess: true}, nil
}
func (f *handlerFakeGrok) FetchBilling(context.Context, string, string) (*grok.BillingResponse, error) {
	return nil, nil
}

func TestHostedSelfOnboardHandlerMultiPlatformRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	prevAgy := domain.CurrentAntigravitySwitches()
	prevGrok := domain.CurrentGrokSwitches()
	t.Cleanup(func() {
		domain.SetAntigravitySwitches(prevAgy)
		domain.SetGrokSwitches(prevGrok)
	})
	domain.SetAntigravitySwitches(domain.AntigravitySwitches{})
	domain.SetGrokSwitches(domain.GrokSwitches{PlatformEnabled: true, UserVisibleEnabled: true})

	store := &handlerHostedStore{sessions: map[string]*service.HostedOnboardSession{}}
	settings := &handlerHostedSettings{values: map[string]string{
		service.SettingKeyHostedSelfOnboardEnabled:         "true",
		service.SettingKeyHostedSelfOnboardExchangeProxyID: "7",
	}}
	proxies := &handlerHostedProxies{proxies: map[int64]*service.Proxy{
		7: {ID: 7, Protocol: "socks5h", Host: "203.0.113.9", Port: 1080, Status: service.StatusActive},
	}}
	grokClient := &handlerFakeGrok{pollErr: &grok.OAuthError{Kind: grok.ErrKindAuthorizationPending}}

	svc := service.NewHostedSelfOnboardService(&handlerHostedRepo{}, store, settings, proxies, nil, nil, nil)
	svc.SetMultiPlatformOAuthClients(&handlerFakeOpenAI{}, nil, grokClient)
	h := NewHostedSelfOnboardHandler(svc)

	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 5})
		c.Next()
	})
	r.GET("/api/v1/hosted/self-onboard/config", h.Config)
	r.POST("/api/v1/hosted/self-onboard/auth-url", h.CreateAuthURL)
	r.POST("/api/v1/hosted/applications/auth-url", h.CreateAuthURL)
	r.POST("/api/v1/hosted/applications", h.Submit)

	// 1. Config lists visible platforms (anthropic, openai, grok; antigravity hidden).
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/hosted/self-onboard/config", nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var cfgResp struct {
		Data service.HostedSelfOnboardConfig `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &cfgResp))
	require.Equal(t, []string{service.PlatformAnthropic, service.PlatformOpenAI, service.PlatformGrok}, cfgResp.Data.Platforms)

	// 2. Empty body on legacy /applications/auth-url defaults to anthropic.
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/hosted/applications/auth-url", nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var authResp struct {
		Data service.HostedAuthURL `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &authResp))
	require.Equal(t, service.PlatformAnthropic, authResp.Data.Platform)
	require.Equal(t, service.HostedAuthFlowPKCE, authResp.Data.AuthFlow)

	// 3. Malformed JSON returns 400.
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/hosted/self-onboard/auth-url", strings.NewReader("{bad")))
	require.Equal(t, http.StatusBadRequest, w.Code)

	// 4. Grok device code auth-url returns user_code & verification_uri and NEVER leaks device_code.
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/hosted/self-onboard/auth-url", strings.NewReader(`{"platform":"grok"}`)))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NotContains(t, w.Body.String(), "grok-secret-dev-code")
	require.NotContains(t, w.Body.String(), `"device_code":`)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &authResp))
	require.Equal(t, service.PlatformGrok, authResp.Data.Platform)
	require.Equal(t, service.HostedAuthFlowDeviceCode, authResp.Data.AuthFlow)
	require.Equal(t, "WXYZ-5678", authResp.Data.UserCode)

	// 5. Grok pending submit returns 409 SELF_ONBOARD_AUTH_PENDING with retry_after_seconds.
	submitBody := `{"platform":"grok","session_id":"` + authResp.Data.SessionID + `","display_name":"grok-1","plan_kind":"grok_pro"}`
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/hosted/applications", strings.NewReader(submitBody)))
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	var errResp struct {
		Reason   string            `json:"reason"`
		Metadata map[string]string `json:"metadata"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &errResp))
	require.Equal(t, "SELF_ONBOARD_AUTH_PENDING", errResp.Reason)
	require.Equal(t, "5", errResp.Metadata["retry_after_seconds"])

	// 6. Grok approved submit succeeds once interval elapses and exposes platform & plan_kind in DTO.
	store.sessions[authResp.Data.SessionID].NextPollAt = time.Time{}
	grokClient.pollErr = nil
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/hosted/applications", strings.NewReader(submitBody)))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"platform":"grok"`)
	require.Contains(t, w.Body.String(), `"plan_kind":"grok_pro"`)
}
