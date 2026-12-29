//go:build unit

package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type stubRefusalAuditRepo struct {
	stored map[int64]*service.UsageRefusalAuditRecord
	calls  int
}

func (s *stubRefusalAuditRepo) InsertRefusalAudit(_ context.Context, row *service.UsageRefusalAuditRecord) error {
	if s.stored == nil {
		s.stored = map[int64]*service.UsageRefusalAuditRecord{}
	}
	s.stored[row.UsageLogID] = row
	return nil
}

func (s *stubRefusalAuditRepo) FindActiveRefusalAuditLogIDs(_ context.Context, ids []int64) (map[int64]bool, error) {
	s.calls++
	out := map[int64]bool{}
	for _, id := range ids {
		if r, ok := s.stored[id]; ok && r.ExpiresAt.After(time.Now()) {
			out[id] = true
		}
	}
	return out, nil
}

func (s *stubRefusalAuditRepo) LoadActiveRefusalAudit(_ context.Context, id int64) (*service.UsageRefusalAuditRecord, error) {
	if r, ok := s.stored[id]; ok && r.ExpiresAt.After(time.Now()) {
		return r, nil
	}
	return nil, nil
}

func (s *stubRefusalAuditRepo) PurgeExpiredRefusalAudits(_ context.Context, _ service.SQLExecer, _ int) (int64, error) {
	return 0, nil
}

type stubUsageLogRepoForRefusal struct {
	service.UsageLogRepository
	lastFilters usagestats.UsageLogFilters
	rows        []service.UsageLog
}

func (s *stubUsageLogRepoForRefusal) ListWithFilters(_ context.Context, params pagination.PaginationParams, filters usagestats.UsageLogFilters) ([]service.UsageLog, *pagination.PaginationResult, error) {
	s.lastFilters = filters
	return s.rows, &pagination.PaginationResult{Total: int64(len(s.rows)), Page: params.Page, PageSize: params.PageSize}, nil
}

func TestUsageRefusalAuditHandler(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfg := &config.Config{}
	cfg.Totp.EncryptionKey = strings.Repeat("a", 64)
	cfg.Totp.EncryptionKeyConfigured = true
	cfg.Gateway.RefusalAudit = config.GatewayRefusalAuditConfig{
		Enabled: true, RetentionDays: 14, MaxRequestBytes: 16384, MaxResponseBytes: 8192,
	}
	repo := &stubRefusalAuditRepo{}
	auditSvc := service.NewUsageRefusalAuditService(repo, cfg)
	reason := "refusal"
	auditSvc.Save(context.Background(), &service.UsageLog{
		ID: 55, UserID: 2, APIKeyID: 3, AccountID: 4, Model: "claude-sonnet-4-6", StopReason: &reason,
	}, &service.RefusalAuditCapture{
		RequestExcerpt: "prompt", ResponseText: "denied", RefusalCategory: "cyber",
	})

	h := NewUsageRefusalAuditHandler(auditSvc)
	newRouter := func(userID int64, authMethod string) *gin.Engine {
		r := gin.New()
		r.Use(func(c *gin.Context) {
			if userID > 0 {
				c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: userID})
			}
			if authMethod != "" {
				c.Set("auth_method", authMethod)
			}
			c.Next()
		})
		r.GET("/api/v1/admin/usage/:id/refusal-audit", h.View)
		return r
	}

	// Admin API Key rejected with 403 and no-store header.
	w := httptest.NewRecorder()
	newRouter(1, "admin_api_key").ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/usage/55/refusal-audit", nil))
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	require.Equal(t, "no-cache", w.Header().Get("Pragma"))

	// Unauthenticated rejected with 401.
	w = httptest.NewRecorder()
	newRouter(0, "").ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/usage/55/refusal-audit", nil))
	require.Equal(t, http.StatusUnauthorized, w.Code)

	// Invalid ID rejected with 400.
	w = httptest.NewRecorder()
	newRouter(1, service.ModerationEvidenceAuthJWT).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/usage/abc/refusal-audit", nil))
	require.Equal(t, http.StatusBadRequest, w.Code)

	// Missing/expired returns 404.
	w = httptest.NewRecorder()
	newRouter(1, service.ModerationEvidenceAuthJWT).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/usage/99/refusal-audit", nil))
	require.Equal(t, http.StatusNotFound, w.Code)

	// Personal JWT succeeds.
	w = httptest.NewRecorder()
	newRouter(1, service.ModerationEvidenceAuthJWT).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/usage/55/refusal-audit", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	require.Contains(t, w.Body.String(), `"request_excerpt":"prompt"`)
	require.Contains(t, w.Body.String(), `"refusal_category":"cyber"`)
}

func TestUsageHandlerStopReasonFilterAndHasRefusalAudit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	refusal := "refusal"
	endTurn := "end_turn"
	logRepo := &stubUsageLogRepoForRefusal{
		rows: []service.UsageLog{
			{ID: 1, StopReason: &refusal},
			{ID: 2, StopReason: &refusal},
			{ID: 3, StopReason: &endTurn},
		},
	}
	usageSvc := service.NewUsageService(logRepo, nil, nil, nil)
	auditRepo := &stubRefusalAuditRepo{
		stored: map[int64]*service.UsageRefusalAuditRecord{
			1: {UsageLogID: 1, ExpiresAt: time.Now().Add(time.Hour)},
			2: {UsageLogID: 2, ExpiresAt: time.Now().Add(-time.Hour)}, // expired
		},
	}
	auditSvc := service.NewUsageRefusalAuditService(auditRepo, &config.Config{})
	h := NewUsageHandler(usageSvc, nil, nil, nil)
	h.SetUsageRefusalAuditService(auditSvc)

	r := gin.New()
	r.GET("/api/v1/admin/usage", h.List)

	// Invalid stop_reason returns 400.
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/usage?stop_reason=BAD!", nil))
	require.Equal(t, http.StatusBadRequest, w.Code)

	// Valid stop_reason filters and batch-enriches has_refusal_audit.
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/usage?stop_reason=refusal", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "refusal", logRepo.lastFilters.StopReason)
	require.Equal(t, 1, auditRepo.calls)

	var resp struct {
		Data struct {
			Items []dto.AdminUsageLog `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Len(t, resp.Data.Items, 3)
	require.True(t, resp.Data.Items[0].HasRefusalAudit)
	require.False(t, resp.Data.Items[1].HasRefusalAudit)
	require.False(t, resp.Data.Items[2].HasRefusalAudit)

	// Normal user DTO never exposes has_refusal_audit.
	userJSON, err := json.Marshal(dto.UsageLog{ID: 1})
	require.NoError(t, err)
	require.NotContains(t, string(userJSON), "has_refusal_audit")
}
