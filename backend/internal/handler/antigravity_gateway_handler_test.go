//go:build unit

package handler

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestAntigravityGatewayHandlerValidationErrors(t *testing.T) {
	prev := domain.CurrentAntigravitySwitches()
	domain.SetAntigravitySwitches(domain.AntigravitySwitches{
		PlatformEnabled:   true,
		SchedulingEnabled: true,
		GatewayEnabled:    true,
	})
	t.Cleanup(func() { domain.SetAntigravitySwitches(prev) })

	gin.SetMode(gin.TestMode)
	gid := int64(5)
	gwSvc := service.NewAntigravityGatewayService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, &config.Config{})
	h := NewAntigravityGatewayHandler(gwSvc, nil, nil, &config.Config{
		Gateway: config.GatewayConfig{MaxBodySize: 1024},
	})

	newRouter := func(fn gin.HandlerFunc) *gin.Engine {
		r := gin.New()
		r.Use(func(c *gin.Context) {
			c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
				ID: 1, User: &service.User{ID: 2}, GroupID: &gid,
				Group: &service.Group{ID: gid, Platform: service.PlatformAntigravity, Status: service.StatusActive, Hydrated: true},
			})
			c.Next()
		})
		r.POST("/test", fn)
		return r
	}

	r := newRouter(h.StreamGenerateContent)

	// Unsupported zstd encoding -> 415.
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/test", strings.NewReader(`{"model":"m"}`))
	req.Header.Set("Content-Encoding", "zstd")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusUnsupportedMediaType, w.Code)

	// Connection: content-encoding -> 400.
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/test", strings.NewReader(`{"model":"m"}`))
	req.Header.Set("Content-Encoding", "gzip")
	req.Header.Set("Connection", "content-encoding")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code)

	// Raw body > MaxBodySize -> 413.
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/test", strings.NewReader(strings.Repeat("a", 1025)))
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusRequestEntityTooLarge, w.Code)

	// Duplicate top-level model key -> 400.
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/test", strings.NewReader(`{"model":"a","Model":"b"}`))
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code)

	// Control plane rejects corrupt gzip with 400.
	rc := newRouter(h.LoadCodeAssist)
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/test", bytes.NewReader([]byte("bad-gzip")))
	req.Header.Set("Content-Encoding", "gzip")
	rc.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code)

	// Control plane accepts valid gzip within limit (reaches service, which returns 503 with nil schedulerSnapshot).
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	_, _ = gw.Write([]byte(`{}`))
	_ = gw.Close()
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/test", bytes.NewReader(buf.Bytes()))
	req.Header.Set("Content-Encoding", "gzip")
	rc.ServeHTTP(w, req)
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
}

type agyHandlerTestAccountRepo struct {
	service.AccountRepository
	acc *service.Account
}

func (r *agyHandlerTestAccountRepo) GetByID(context.Context, int64) (*service.Account, error) {
	return r.acc, nil
}

func (r *agyHandlerTestAccountRepo) ListSchedulableByGroupIDAndPlatform(_ context.Context, groupID int64, platform string) ([]service.Account, error) {
	if r.acc != nil && r.acc.Platform == platform {
		for _, gid := range r.acc.GroupIDs {
			if gid == groupID {
				return []service.Account{*r.acc}, nil
			}
		}
	}
	return nil, nil
}

func (r *agyHandlerTestAccountRepo) ListSchedulableByPlatform(_ context.Context, platform string) ([]service.Account, error) {
	if r.acc != nil && r.acc.Platform == platform {
		return []service.Account{*r.acc}, nil
	}
	return nil, nil
}

func (r *agyHandlerTestAccountRepo) ListSchedulableUngroupedByPlatform(context.Context, string) ([]service.Account, error) {
	return nil, nil
}

type agyHandlerTestSchedulerCache struct{}

func (c *agyHandlerTestSchedulerCache) GetSnapshot(context.Context, service.SchedulerBucket) ([]*service.Account, bool, error) {
	return nil, false, nil
}
func (c *agyHandlerTestSchedulerCache) SetSnapshot(context.Context, service.SchedulerBucket, []service.Account) error {
	return nil
}
func (c *agyHandlerTestSchedulerCache) GetAccount(context.Context, int64) (*service.Account, error) {
	return nil, nil
}
func (c *agyHandlerTestSchedulerCache) SetAccount(context.Context, *service.Account) error {
	return nil
}
func (c *agyHandlerTestSchedulerCache) DeleteAccount(context.Context, int64) error { return nil }
func (c *agyHandlerTestSchedulerCache) UpdateLastUsed(context.Context, map[int64]time.Time) error {
	return nil
}
func (c *agyHandlerTestSchedulerCache) TryLockBucket(context.Context, service.SchedulerBucket, time.Duration) (bool, error) {
	return true, nil
}
func (c *agyHandlerTestSchedulerCache) ListBuckets(context.Context) ([]service.SchedulerBucket, error) {
	return nil, nil
}
func (c *agyHandlerTestSchedulerCache) GetOutboxWatermark(context.Context) (int64, error) {
	return 0, nil
}
func (c *agyHandlerTestSchedulerCache) SetOutboxWatermark(context.Context, int64) error { return nil }

type agyHandlerTestUsageLogRepo struct {
	service.UsageLogRepository
	mu   sync.Mutex
	logs []*service.UsageLog
}

func (r *agyHandlerTestUsageLogRepo) Create(_ context.Context, log *service.UsageLog) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *log
	r.logs = append(r.logs, &cp)
	return true, nil
}

func TestAntigravityGatewayHandlerForwardsRawBodyAndThinkingLevel(t *testing.T) {
	prev := domain.CurrentAntigravitySwitches()
	domain.SetAntigravitySwitches(domain.AntigravitySwitches{
		PlatformEnabled:   true,
		SchedulingEnabled: true,
		GatewayEnabled:    true,
	})
	t.Cleanup(func() { domain.SetAntigravitySwitches(prev) })

	rawReq := []byte(`{"model":"gemini-helium-medium","request":{  "generationConfig":{"thinkingConfig":{"thinkingLevel":"THINKING_LEVEL_HIGH"}},"contents":[{"parts":[{"text":"hi"}]}]  }}`)
	var gotUpstreamBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var err error
		gotUpstreamBody, err = io.ReadAll(r.Body)
		require.NoError(t, err)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: {\"response\":{\"modelVersion\":\"gemini-helium\",\"usageMetadata\":{\"promptTokenCount\":9,\"candidatesTokenCount\":4}}}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()

	gid := int64(5)
	acc := &service.Account{
		ID:          1,
		Name:        "agy-test",
		Platform:    service.PlatformAntigravity,
		Type:        service.AccountTypeOAuth,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 5,
		GroupIDs:    []int64{gid},
		Credentials: map[string]any{
			service.AntigravityAccountMarkerKey: true,
			"access_token":                      "tok-test",
			"refresh_token":                     "rt-test",
			"_token_version":                    int64(1),
			"expires_at":                        time.Now().UTC().Add(time.Hour).Format(time.RFC3339),
		},
	}
	acctRepo := &agyHandlerTestAccountRepo{acc: acc}
	usageRepo := &agyHandlerTestUsageLogRepo{}
	cfg := &config.Config{
		RunMode: config.RunModeSimple,
		Gateway: config.GatewayConfig{
			MaxBodySize: 1 << 20,
			Scheduling:  config.GatewaySchedulingConfig{DbFallbackEnabled: true},
		},
	}
	snap := service.NewSchedulerSnapshotService(&agyHandlerTestSchedulerCache{}, nil, acctRepo, nil, cfg)
	gwSvc := service.NewAntigravityGatewayService(acctRepo, nil, nil, usageRepo, nil, nil, nil, nil, snap, nil, nil, nil, nil, nil, nil, nil, cfg)
	gwSvc.SetCloudCodeBaseURLForTest(srv.URL)
	h := NewAntigravityGatewayHandler(gwSvc, nil, nil, cfg)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
			ID: 1, User: &service.User{ID: 2}, GroupID: &gid,
			Group: &service.Group{ID: gid, Platform: service.PlatformAntigravity, Status: service.StatusActive, RateMultiplier: 1.0, Hydrated: true},
		})
		c.Next()
	})
	r.POST("/test", h.StreamGenerateContent)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/test", bytes.NewReader(rawReq))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, rawReq, gotUpstreamBody, "upstream raw body bytes must remain untouched")
	require.Len(t, usageRepo.logs, 1)
	require.Equal(t, "gemini-helium-medium", usageRepo.logs[0].Model)
	require.NotNil(t, usageRepo.logs[0].ReasoningEffort)
	require.Equal(t, "high", *usageRepo.logs[0].ReasoningEffort)
}

func TestAntigravityGatewayHandlerRetrieveUserQuotaSummaryLocal(t *testing.T) {
	prev := domain.CurrentAntigravitySwitches()
	domain.SetAntigravitySwitches(domain.AntigravitySwitches{
		PlatformEnabled:   true,
		SchedulingEnabled: true,
		GatewayEnabled:    true,
	})
	t.Cleanup(func() { domain.SetAntigravitySwitches(prev) })

	gin.SetMode(gin.TestMode)
	gid := int64(5)
	// nil schedulerSnapshot proves zero account selection or upstream call.
	gwSvc := service.NewAntigravityGatewayService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, &config.Config{})
	h := NewAntigravityGatewayHandler(gwSvc, nil, nil, &config.Config{})

	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
			ID:        1,
			Key:       "sk-secret-do-not-leak",
			Quota:     50,
			QuotaUsed: 12.5,
			User:      &service.User{ID: 2, Email: "user@example.com", Balance: 999},
			GroupID:   &gid,
			Group:     &service.Group{ID: gid, Platform: service.PlatformAntigravity, Status: service.StatusActive, Hydrated: true},
		})
		c.Next()
	})
	r.POST("/antigravity/v1internal:retrieveUserQuotaSummary", h.RetrieveUserQuotaSummary)

	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	_, _ = gw.Write([]byte(`{}`))
	_ = gw.Close()

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/antigravity/v1internal:retrieveUserQuotaSummary", bytes.NewReader(buf.Bytes()))
	req.Header.Set("Content-Encoding", "gzip")
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Header().Get("Content-Type"), "application/json")
	body := w.Body.String()
	require.Contains(t, body, `"saiai-key-quota"`)
	require.Contains(t, body, `"remainingFraction":0.75`)
	require.NotContains(t, body, "sk-secret-do-not-leak")
	require.NotContains(t, body, "user@example.com")
	require.NotContains(t, body, "999")

	// With a customized ClientBrand in request context, zero "saiai" appears anywhere.
	brand, err := service.NewClientBrand("CCYou.dev", "aitp init")
	require.NoError(t, err)
	var bufBranded bytes.Buffer
	gwBranded := gzip.NewWriter(&bufBranded)
	_, _ = gwBranded.Write([]byte(`{}`))
	_ = gwBranded.Close()

	wBranded := httptest.NewRecorder()
	reqBranded := httptest.NewRequest(http.MethodPost, "/antigravity/v1internal:retrieveUserQuotaSummary", bytes.NewReader(bufBranded.Bytes()))
	reqBranded.Header.Set("Content-Encoding", "gzip")
	reqBranded = reqBranded.WithContext(service.WithClientBrand(reqBranded.Context(), brand))
	r.ServeHTTP(wBranded, reqBranded)

	require.Equal(t, http.StatusOK, wBranded.Code)
	brandedBody := wBranded.Body.String()
	require.Contains(t, brandedBody, `"gateway-key-quota"`)
	require.Contains(t, brandedBody, `"CCYou.dev Gateway Quota"`)
	require.Contains(t, brandedBody, `"CCYou.dev Plan"`)
	require.Contains(t, brandedBody, `"Managed by CCYou.dev Gateway"`)
	require.NotContains(t, strings.ToLower(brandedBody), "saiai")
}
