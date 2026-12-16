package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type retiredTierAdminService struct {
	*stubAdminService
	account service.Account
}

func (s *retiredTierAdminService) GetAccount(context.Context, int64) (*service.Account, error) {
	acc := s.account
	return &acc, nil
}

func googleOneGeminiAccount(id int64) service.Account {
	return service.Account{ID: id, Name: "g", Platform: service.PlatformGemini, Type: service.AccountTypeOAuth,
		Status: service.StatusActive, Credentials: map[string]any{"oauth_type": "google_one"}}
}

// The Gemini OAuth service is nil here: reaching the upstream would panic, so
// these tests also prove that no request is sent to Google.
func TestRefreshTierRefusesRetiredPlatformBeforeUpstream(t *testing.T) {
	gin.SetMode(gin.TestMode)
	adminSvc := &retiredTierAdminService{stubAdminService: newStubAdminService(), account: googleOneGeminiAccount(5)}
	h := NewAccountHandler(adminSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	router := gin.New()
	router.POST("/accounts/:id/refresh-tier", h.RefreshTier)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/accounts/5/refresh-tier", nil))
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, rec.Body.String(), "PLATFORM_RETIRED")
}

func TestBatchRefreshTierReportsRetiredAccountsAsFailed(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stub := newStubAdminService()
	stub.accounts = []service.Account{googleOneGeminiAccount(1), googleOneGeminiAccount(2)}
	h := NewAccountHandler(stub, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	router := gin.New()
	router.POST("/accounts/batch-refresh-tier", h.BatchRefreshTier)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/accounts/batch-refresh-tier", bytes.NewReader([]byte(`{}`)))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var resp struct {
		Data struct {
			Total   int              `json:"total"`
			Success int              `json:"success"`
			Failed  int              `json:"failed"`
			Errors  []map[string]any `json:"errors"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, 2, resp.Data.Total)
	require.Equal(t, 0, resp.Data.Success)
	require.Equal(t, 2, resp.Data.Failed)
	require.Len(t, resp.Data.Errors, 2)
	for _, e := range resp.Data.Errors {
		msg, ok := e["error"].(string)
		require.True(t, ok)
		require.Contains(t, msg, "retired")
	}
}
