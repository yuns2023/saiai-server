package admin

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func setupAccountUpdateRouter(adminSvc *stubAdminService) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	accountHandler := NewAccountHandler(adminSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	router.POST("/api/v1/admin/accounts", accountHandler.Create)
	router.PUT("/api/v1/admin/accounts/:id", accountHandler.Update)
	router.POST("/api/v1/admin/accounts/bulk-update", accountHandler.BulkUpdate)
	return router
}

// The edit endpoint's payload is a page snapshot; the handler (not the body)
// marks it so stale tokens and runtime extra keys are not written back.
func TestAccountHandlerUpdateMarksEditorSave(t *testing.T) {
	adminSvc := newStubAdminService()
	router := setupAccountUpdateRouter(adminSvc)

	body, _ := json.Marshal(map[string]any{
		"name":        "edited",
		"credentials": map[string]any{"refresh_token": "page-load"},
		"editor_save": false,
		"EditorSave":  false,
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/accounts/3", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.NotNil(t, adminSvc.lastUpdateAccount)
	require.True(t, adminSvc.lastUpdateAccount.EditorSave)
}

// The re-authorize dialog saves through the same endpoint; its flag lets the
// fresh tokens through (only together with credentials).
func TestAccountHandlerUpdatePassesReauthorize(t *testing.T) {
	for _, tc := range []struct {
		name string
		body map[string]any
		want bool
	}{
		{"reauthorize with credentials", map[string]any{"credentials": map[string]any{"refresh_token": "fresh"}, "reauthorize": true}, true},
		{"reauthorize without credentials", map[string]any{"name": "x", "reauthorize": true}, false},
		{"plain editor save", map[string]any{"credentials": map[string]any{"refresh_token": "page-load"}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			adminSvc := newStubAdminService()
			router := setupAccountUpdateRouter(adminSvc)
			body, _ := json.Marshal(tc.body)
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/accounts/3", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			router.ServeHTTP(rec, req)

			require.Equal(t, http.StatusOK, rec.Code)
			require.NotNil(t, adminSvc.lastUpdateAccount)
			require.True(t, adminSvc.lastUpdateAccount.EditorSave)
			require.Equal(t, tc.want, adminSvc.lastUpdateAccount.Reauthorize)
		})
	}
}

func TestAccountHandler_Claude5hNewSessionGuardValidationReturns400(t *testing.T) {
	t.Run("update", func(t *testing.T) {
		adminSvc := newStubAdminService()
		adminSvc.updateAccountErr = service.ErrInvalidClaudeOAuth5hNewSessionGuardThreshold
		router := setupAccountUpdateRouter(adminSvc)
		body, _ := json.Marshal(map[string]any{
			"extra": map[string]any{service.ClaudeOAuth5hNewSessionGuardThresholdPercentKey: 0},
		})
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/accounts/3", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusBadRequest, rec.Code)
	})

	t.Run("bulk-update", func(t *testing.T) {
		adminSvc := newStubAdminService()
		adminSvc.bulkUpdateAccountErr = service.ErrInvalidClaudeOAuth5hNewSessionGuardEnabled
		router := setupAccountUpdateRouter(adminSvc)
		body, _ := json.Marshal(map[string]any{
			"account_ids": []int64{1, 2},
			"extra":       map[string]any{service.ClaudeOAuth5hNewSessionGuardEnabledKey: "no"},
		})
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/bulk-update", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusBadRequest, rec.Code)
	})
}
