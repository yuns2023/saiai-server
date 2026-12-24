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
	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type agyHandlerSessionStore struct {
	sessions map[string]*service.AntigravityOAuthSession
}

func (s *agyHandlerSessionStore) Save(_ context.Context, id string, sess *service.AntigravityOAuthSession, _ time.Duration) error {
	cp := *sess
	s.sessions[id] = &cp
	return nil
}

func (s *agyHandlerSessionStore) ConsumeMatchingState(_ context.Context, id, state string) (*service.AntigravityOAuthSession, service.AntigravityOAuthConsumeResult, error) {
	sess, ok := s.sessions[id]
	if !ok {
		return nil, service.AntigravityConsumeNotFound, nil
	}
	if sess.State != state {
		return nil, service.AntigravityConsumeStateMismatch, nil
	}
	delete(s.sessions, id)
	cp := *sess
	return &cp, service.AntigravityConsumeOK, nil
}

type agyHandlerTokenCache struct {
	locked bool
}

func (c *agyHandlerTokenCache) GetAccessToken(context.Context, string) (string, error) {
	return "", nil
}
func (c *agyHandlerTokenCache) SetAccessToken(context.Context, string, string, time.Duration) error {
	return nil
}
func (c *agyHandlerTokenCache) DeleteAccessToken(context.Context, string) error { return nil }
func (c *agyHandlerTokenCache) AcquireRefreshLock(context.Context, string, time.Duration) (string, bool, error) {
	if c.locked {
		return "", false, nil
	}
	return "tok", true, nil
}
func (c *agyHandlerTokenCache) ReleaseRefreshLock(context.Context, string, string) error { return nil }

type agyHandlerAccountRepo struct {
	service.AccountRepository
	accounts map[int64]*service.Account
	nextID   int64
}

func (r *agyHandlerAccountRepo) CreateWithGroups(ctx context.Context, a *service.Account, gids []int64) error {
	if !service.IsAntigravityOAuthCreateContext(ctx) {
		return service.ErrPlatformUnsupported
	}
	r.nextID++
	a.ID = r.nextID
	a.CreatedAt = time.Now().UTC()
	a.UpdatedAt = a.CreatedAt
	a.GroupIDs = gids
	cp := *a
	r.accounts[a.ID] = &cp
	return nil
}

func (r *agyHandlerAccountRepo) GetByID(_ context.Context, id int64) (*service.Account, error) {
	a, ok := r.accounts[id]
	if !ok {
		return nil, service.ErrAccountNotFound
	}
	cp := *a
	return &cp, nil
}

func (r *agyHandlerAccountRepo) UpdateLocked(_ context.Context, id int64, apply func(*service.Account) error) (*service.Account, error) {
	a, ok := r.accounts[id]
	if !ok {
		return nil, service.ErrAccountNotFound
	}
	cp := *a
	if err := apply(&cp); err != nil {
		return nil, err
	}
	cp.UpdatedAt = time.Now().UTC()
	r.accounts[id] = &cp
	return &cp, nil
}

type agyHandlerClient struct{}

func (agyHandlerClient) ClientID() string   { return "cid" }
func (agyHandlerClient) IsConfigured() bool { return true }
func (agyHandlerClient) ExchangeCode(context.Context, string, string, string) (*antigravity.TokenResponse, error) {
	return &antigravity.TokenResponse{RefreshToken: "secret-rt-never-expose"}, nil
}
func (agyHandlerClient) RefreshToken(context.Context, string, string) (*antigravity.TokenResponse, error) {
	return &antigravity.TokenResponse{AccessToken: "secret-at-never-expose", ExpiresIn: 3600}, nil
}
func (agyHandlerClient) FetchUserInfo(context.Context, string, string) (*antigravity.UserInfo, error) {
	return &antigravity.UserInfo{ID: "gid-1", Email: "owner@example.com"}, nil
}
func (agyHandlerClient) LoadCodeAssist(context.Context, string, string) (*antigravity.LoadCodeAssistResponse, error) {
	return &antigravity.LoadCodeAssistResponse{CloudAICompanionProject: "proj-1", PaidTier: &antigravity.TierInfo{ID: "pro", Name: "Pro"}}, nil
}
func (agyHandlerClient) RetrieveUserQuotaSummary(context.Context, string, string, string) (*antigravity.QuotaSummaryResponse, error) {
	return &antigravity.QuotaSummaryResponse{}, nil
}

func TestAntigravityOAuthHandlersAndSafeDTO(t *testing.T) {
	defer domain.SetAntigravitySwitches(domain.AntigravitySwitches{})
	domain.SetAntigravitySwitches(domain.AntigravitySwitches{PlatformEnabled: true})
	gin.SetMode(gin.TestMode)

	store := &agyHandlerSessionStore{sessions: map[string]*service.AntigravityOAuthSession{}}
	repo := &agyHandlerAccountRepo{accounts: map[int64]*service.Account{}}
	lockCache := &agyHandlerTokenCache{}
	oauthSvc := service.NewAntigravityOAuthService(repo, nil, nil, store, lockCache, nil, nil, &config.Config{})
	oauthSvc.SetClientForTest(agyHandlerClient{})
	h := NewAntigravityOAuthHandler(oauthSvc)

	r := gin.New()
	r.POST("/api/v1/admin/antigravity/generate-auth-url", h.GenerateAuthURL)
	r.POST("/api/v1/admin/antigravity/create-from-oauth", h.CreateAccountFromOAuth)
	r.POST("/api/v1/admin/antigravity/accounts/:id/reauth", h.ReauthAccount)
	r.POST("/api/v1/admin/antigravity/accounts/:id/refresh", h.RefreshAccount)

	// 1. generate-auth-url (malformed JSON must return 400 per N1).
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/antigravity/generate-auth-url", bytes.NewBufferString(`{not-json`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code)

	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/admin/antigravity/generate-auth-url", bytes.NewBufferString(`{}`))
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	var genEnv struct {
		Data struct {
			AuthURL   string `json:"auth_url"`
			SessionID string `json:"session_id"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &genEnv))
	require.NotEmpty(t, genEnv.Data.SessionID)
	st := store.sessions[genEnv.Data.SessionID].State

	// 2. create-from-oauth — verify safe DTO excludes credentials & extra (R3 / I18).
	body, _ := json.Marshal(map[string]any{
		"session_id": genEnv.Data.SessionID,
		"code":       "code-1",
		"state":      st,
	})
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/admin/antigravity/create-from-oauth", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	raw := w.Body.String()
	require.NotContains(t, raw, "secret-at-never-expose")
	require.NotContains(t, raw, "secret-rt-never-expose")
	require.NotContains(t, raw, `"credentials"`)
	require.NotContains(t, raw, `"extra"`)
	require.Contains(t, raw, `"project_id":"proj-1"`)

	// 3. refresh — lock held returns 409; free returns 200 safe DTO.
	lockCache.locked = true
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/admin/antigravity/accounts/1/refresh", nil)
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusConflict, w.Code)

	lockCache.locked = false
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/admin/antigravity/accounts/1/refresh", nil)
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	require.NotContains(t, w.Body.String(), `"credentials"`)
	require.NotContains(t, w.Body.String(), `"extra"`)
	require.Contains(t, w.Body.String(), `"outcome":"refreshed"`)
}
