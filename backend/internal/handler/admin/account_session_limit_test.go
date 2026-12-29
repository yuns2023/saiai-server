//go:build unit

package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/testutil"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type stubSessionLimitCacheForAdmin struct {
	testutil.StubSessionLimitCache
	counts map[int64]int
}

func (s *stubSessionLimitCacheForAdmin) GetActiveSessionCountBatch(_ context.Context, accountIDs []int64, _ map[int64]time.Duration) (map[int64]int, error) {
	out := make(map[int64]int, len(accountIDs))
	for _, id := range accountIDs {
		if v, ok := s.counts[id]; ok {
			out[id] = v
		}
	}
	return out, nil
}

type sessionLimitAdminService struct {
	*stubAdminService
	accounts []service.Account
}

func (s *sessionLimitAdminService) GetAccount(_ context.Context, id int64) (*service.Account, error) {
	for i := range s.accounts {
		if s.accounts[i].ID == id {
			acc := s.accounts[i]
			return &acc, nil
		}
	}
	return nil, service.ErrAccountNotFound
}

func (s *sessionLimitAdminService) ListAccounts(_ context.Context, _, _ int, _, _, _, _ string, _ int64, _ service.AccountListSort) ([]service.Account, int64, error) {
	out := make([]service.Account, len(s.accounts))
	copy(out, s.accounts)
	return out, int64(len(out)), nil
}

func TestAdminAccountHandler_ReturnsActiveSessionsForOpenAIOAuth(t *testing.T) {
	gin.SetMode(gin.TestMode)
	adminSvc := &sessionLimitAdminService{
		stubAdminService: newStubAdminService(),
		accounts: []service.Account{
			{
				ID:       101,
				Name:     "openai-oauth-limited",
				Platform: service.PlatformOpenAI,
				Type:     service.AccountTypeOAuth,
				Status:   service.StatusActive,
				Extra:    map[string]any{"max_sessions": 10},
			},
			{
				ID:       102,
				Name:     "openai-apikey-ignored",
				Platform: service.PlatformOpenAI,
				Type:     service.AccountTypeAPIKey,
				Status:   service.StatusActive,
				Extra:    map[string]any{"max_sessions": 10},
			},
		},
	}
	cache := &stubSessionLimitCacheForAdmin{counts: map[int64]int{101: 4, 102: 7}}
	h := NewAccountHandler(adminSvc, nil, nil, nil, nil, nil, nil, nil, cache, nil, nil, nil)

	router := gin.New()
	router.GET("/api/v1/admin/accounts/:id", h.GetByID)
	router.GET("/api/v1/admin/accounts", h.List)

	// GetByID returns active_sessions=4, max_sessions=10, idle=15 for OpenAI OAuth.
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts/101", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	var getResp struct {
		Data struct {
			MaxSessions           *int `json:"max_sessions"`
			SessionIdleTimeoutMin *int `json:"session_idle_timeout_minutes"`
			ActiveSessions        *int `json:"active_sessions"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &getResp))
	require.NotNil(t, getResp.Data.MaxSessions)
	require.Equal(t, 10, *getResp.Data.MaxSessions)
	require.NotNil(t, getResp.Data.SessionIdleTimeoutMin)
	require.Equal(t, 15, *getResp.Data.SessionIdleTimeoutMin)
	require.NotNil(t, getResp.Data.ActiveSessions)
	require.Equal(t, 4, *getResp.Data.ActiveSessions)

	// List returns active_sessions for OpenAI OAuth and omits for OpenAI API Key.
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts?page=1&page_size=20", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	var listResp struct {
		Data struct {
			Items []struct {
				ID             int64 `json:"id"`
				MaxSessions    *int  `json:"max_sessions"`
				ActiveSessions *int  `json:"active_sessions"`
			} `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &listResp))
	require.Len(t, listResp.Data.Items, 2)
	for _, item := range listResp.Data.Items {
		if item.ID == 101 {
			require.NotNil(t, item.MaxSessions)
			require.Equal(t, 10, *item.MaxSessions)
			require.NotNil(t, item.ActiveSessions)
			require.Equal(t, 4, *item.ActiveSessions)
		} else if item.ID == 102 {
			require.Nil(t, item.MaxSessions)
			require.Nil(t, item.ActiveSessions)
		}
	}
}
