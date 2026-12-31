//go:build unit

package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/grok"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type stubGrokSessionStore struct {
	sessions map[string]*service.GrokOAuthSession
}

func (s *stubGrokSessionStore) Save(_ context.Context, id string, sess *service.GrokOAuthSession, _ time.Duration) error {
	if s.sessions == nil {
		s.sessions = map[string]*service.GrokOAuthSession{}
	}
	cp := *sess
	s.sessions[id] = &cp
	return nil
}

func (s *stubGrokSessionStore) Update(_ context.Context, id string, sess *service.GrokOAuthSession, _ time.Duration) error {
	if _, ok := s.sessions[id]; !ok {
		return nil
	}
	cp := *sess
	s.sessions[id] = &cp
	return nil
}

func (s *stubGrokSessionStore) Get(_ context.Context, id string) (*service.GrokOAuthSession, error) {
	v, ok := s.sessions[id]
	if !ok {
		return nil, nil
	}
	cp := *v
	return &cp, nil
}

func (s *stubGrokSessionStore) Delete(_ context.Context, id string) error {
	delete(s.sessions, id)
	return nil
}

type stubGrokClient struct {
	pollErr error
}

func (s *stubGrokClient) ClientID() string { return grok.DefaultClientID }
func (s *stubGrokClient) StartDeviceCode(context.Context, string) (*grok.DeviceCodeResponse, error) {
	return &grok.DeviceCodeResponse{
		DeviceCode:              "secret-device-code",
		UserCode:                "GROK-9999",
		VerificationURI:         "https://accounts.x.ai/oauth2/device",
		VerificationURIComplete: "https://accounts.x.ai/oauth2/device?user_code=GROK-9999",
		ExpiresIn:               1800,
		Interval:                5,
	}, nil
}
func (s *stubGrokClient) PollDeviceToken(context.Context, string, string) (*grok.TokenResponse, error) {
	if s.pollErr != nil {
		return nil, s.pollErr
	}
	return &grok.TokenResponse{
		AccessToken:  "secret-access-token",
		RefreshToken: "secret-refresh-token",
		ExpiresIn:    21600,
	}, nil
}
func (s *stubGrokClient) RefreshToken(context.Context, string, string) (*grok.TokenResponse, error) {
	return &grok.TokenResponse{AccessToken: "new-at", RefreshToken: "new-rt", ExpiresIn: 21600}, nil
}
func (s *stubGrokClient) FetchUserSubscription(context.Context, string, string) (*grok.UserSubscriptionResponse, error) {
	return &grok.UserSubscriptionResponse{
		UserID:            "xai_99",
		Email:             "grok@example.com",
		SubscriptionTier:  "GrokPro",
		HasGrokCodeAccess: true,
	}, nil
}
func (s *stubGrokClient) FetchBilling(context.Context, string, string) (*grok.BillingResponse, error) {
	return &grok.BillingResponse{Config: &grok.BillingConfig{}}, nil
}

type stubGrokAccountRepo struct {
	service.AccountRepository
}

func (r *stubGrokAccountRepo) CreateWithGroups(_ context.Context, account *service.Account, groupIDs []int64) error {
	account.ID = 42
	account.GroupIDs = groupIDs
	return nil
}

func TestGrokOAuthHandler_DeviceCodeAndCreate(t *testing.T) {
	gin.SetMode(gin.TestMode)
	defer domain.SetGrokSwitches(domain.GrokSwitches{})
	domain.SetGrokSwitches(domain.GrokSwitches{PlatformEnabled: true})

	store := &stubGrokSessionStore{}
	client := &stubGrokClient{
		pollErr: &grok.OAuthError{Kind: grok.ErrKindAuthorizationPending, OAuthCode: "authorization_pending"},
	}
	svc := service.NewGrokOAuthService(&stubGrokAccountRepo{}, nil, nil, nil, store, nil, nil, nil, &config.Config{})
	svc.SetClientForTest(client)
	h := NewGrokOAuthHandler(svc)

	r := gin.New()
	r.POST("/admin/grok/device-code", h.StartDeviceCode)
	r.POST("/admin/grok/create-from-device", h.CreateAccountFromDevice)

	// 1. Start device code: never leaks device_code.
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/admin/grok/device-code", bytes.NewBufferString(`{}`)))
	require.Equal(t, http.StatusOK, w.Code)
	require.NotContains(t, w.Body.String(), "secret-device-code")
	var dcResp struct {
		Data service.GrokDeviceCodeResult `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &dcResp))
	require.NotEmpty(t, dcResp.Data.SessionID)
	require.Equal(t, "GROK-9999", dcResp.Data.UserCode)

	// 2. Poll while pending -> 409 Conflict with GROK_AUTHORIZATION_PENDING, session preserved.
	createBody, _ := json.Marshal(map[string]any{"session_id": dcResp.Data.SessionID, "name": "Grok Account"})
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/admin/grok/create-from-device", bytes.NewReader(createBody)))
	require.Equal(t, http.StatusConflict, w.Code)
	require.Contains(t, w.Body.String(), "GROK_AUTHORIZATION_PENDING")

	// 2b. Immediate re-poll before NextPollAfter -> 409 GROK_SLOW_DOWN without hitting xAI.
	client.pollErr = nil
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/admin/grok/create-from-device", bytes.NewReader(createBody)))
	require.Equal(t, http.StatusConflict, w.Code)
	require.Contains(t, w.Body.String(), "GROK_SLOW_DOWN")

	// 3. Poll after interval elapses -> 200 OK, zero token leakage in JSON response.
	store.sessions[dcResp.Data.SessionID].NextPollAfter = time.Time{}
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/admin/grok/create-from-device", bytes.NewReader(createBody)))
	require.Equal(t, http.StatusOK, w.Code)
	require.NotContains(t, w.Body.String(), "secret-access-token")
	require.NotContains(t, w.Body.String(), "secret-refresh-token")
	require.Contains(t, w.Body.String(), `"subscription_tier":"GrokPro"`)
}
