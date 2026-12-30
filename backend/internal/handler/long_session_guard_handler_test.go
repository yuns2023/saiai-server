//go:build unit

package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type handlerLongSessionGuardCacheStub struct {
	taint   *service.LongSessionTaintRecord
	origin  int64
	metrics []string
}

func (s *handlerLongSessionGuardCacheStub) GetTaint(_ context.Context, _ int64, _ string) (*service.LongSessionTaintRecord, error) {
	return s.taint, nil
}
func (s *handlerLongSessionGuardCacheStub) SetTaint(_ context.Context, _ int64, _ string, _ service.LongSessionTaintRecord, _ time.Duration) error {
	return nil
}
func (s *handlerLongSessionGuardCacheStub) AcquireTaintAlertDedupe(_ context.Context, _ int64, _ string, _ time.Duration) (bool, error) {
	return false, nil
}
func (s *handlerLongSessionGuardCacheStub) GetOriginAccountID(_ context.Context, _ int64, _ string) (int64, error) {
	return s.origin, nil
}
func (s *handlerLongSessionGuardCacheStub) SetOriginAccountID(_ context.Context, _ int64, _ string, _ int64, _ time.Duration) error {
	return nil
}
func (s *handlerLongSessionGuardCacheStub) IncrementStat(_ context.Context, _ int64, metric string, _ time.Time) error {
	s.metrics = append(s.metrics, metric)
	return nil
}
func (s *handlerLongSessionGuardCacheStub) GetStats(_ context.Context, _ int64, _ time.Time) (service.LongSessionGuardWindowStats, service.LongSessionGuardWindowStats, error) {
	return service.LongSessionGuardWindowStats{}, service.LongSessionGuardWindowStats{}, nil
}

type handlerLongSessionAccountRepoStub struct {
	service.AccountRepository
	acc *service.Account
}

func (r *handlerLongSessionAccountRepoStub) GetByID(_ context.Context, id int64) (*service.Account, error) {
	if r.acc != nil && r.acc.ID == id {
		return r.acc, nil
	}
	return nil, service.ErrAccountNotFound
}

func TestEvaluateLongSessionCrossDayGuard_TaintAndDeadOriginAndSoftOrigin(t *testing.T) {
	gin.SetMode(gin.TestMode)
	gid := int64(4)
	group := &service.Group{ID: gid, Platform: service.PlatformAnthropic, DisableLongSessionFailover: true}
	multiTurn := &service.ParsedRequest{
		Messages: []any{
			map[string]any{"role": "user", "content": "hi"},
			map[string]any{"role": "assistant", "content": "hello"},
			map[string]any{"role": "user", "content": "continue"},
		},
	}

	t.Run("Scheme A tainted session blocks with 503, no-retry, and Ops meta", func(t *testing.T) {
		cache := &handlerLongSessionGuardCacheStub{
			taint: &service.LongSessionTaintRecord{Reason: service.LongSessionTaintReasonCyberRefusal, AccountID: 77},
		}
		h := &GatewayHandler{}
		h.SetLongSessionGuardService(service.NewLongSessionGuardService(cache, nil, nil))

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

		blocked, softOrigin := h.evaluateLongSessionCrossDayGuard(c, group, &gid, multiTurn, "sesshash123456", 0, false, nil)
		require.True(t, blocked)
		require.Equal(t, int64(0), softOrigin)
		require.Equal(t, http.StatusServiceUnavailable, rec.Code)
		require.Equal(t, "false", rec.Header().Get("x-should-retry"))
		require.Contains(t, rec.Body.String(), "Please start a new session")
		require.NotContains(t, rec.Body.String(), "cyber_refusal")
		require.Equal(t, []string{service.LongSessionStatTaintBlocked}, cache.metrics)

		meta, ok := service.GetOpsRoutingBlockMeta(c)
		require.True(t, ok)
		require.Equal(t, service.OpsErrorTypeLongSessionTaintedBlocked, meta.ErrorType)
		require.Equal(t, int64(77), meta.AccountID)
		require.Contains(t, meta.InternalMessage, "cyber_refusal")
	})

	t.Run("Scheme B dead origin blocks next-day migration with 503 and Ops meta", func(t *testing.T) {
		cache := &handlerLongSessionGuardCacheStub{origin: 88}
		repo := &handlerLongSessionAccountRepoStub{
			acc: &service.Account{ID: 88, Platform: service.PlatformAnthropic, Status: service.StatusError},
		}
		h := &GatewayHandler{}
		h.SetLongSessionGuardService(service.NewLongSessionGuardService(cache, repo, nil))

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

		blocked, softOrigin := h.evaluateLongSessionCrossDayGuard(c, group, &gid, multiTurn, "sesshash123456", 0, false, nil)
		require.True(t, blocked)
		require.Equal(t, int64(0), softOrigin)
		require.Equal(t, http.StatusServiceUnavailable, rec.Code)
		require.Equal(t, "false", rec.Header().Get("x-should-retry"))
		require.Equal(t, []string{service.LongSessionStatDeadOriginBlocked}, cache.metrics)

		meta, ok := service.GetOpsRoutingBlockMeta(c)
		require.True(t, ok)
		require.Equal(t, service.OpsErrorTypeLongSessionDeadOriginBlocked, meta.ErrorType)
		require.Equal(t, int64(88), meta.AccountID)
	})

	t.Run("Scheme B healthy origin returns softOriginAccountID without blocking", func(t *testing.T) {
		cache := &handlerLongSessionGuardCacheStub{origin: 99}
		repo := &handlerLongSessionAccountRepoStub{
			acc: &service.Account{ID: 99, Platform: service.PlatformAnthropic, Status: service.StatusActive, Schedulable: true},
		}
		h := &GatewayHandler{}
		h.SetLongSessionGuardService(service.NewLongSessionGuardService(cache, repo, nil))

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

		blocked, softOrigin := h.evaluateLongSessionCrossDayGuard(c, group, &gid, multiTurn, "sesshash123456", 0, false, nil)
		require.False(t, blocked)
		require.Equal(t, int64(99), softOrigin)
	})
}

func TestOpsErrorLoggerRecordsLongSessionRoutingBlockMeta(t *testing.T) {
	gin.SetMode(gin.TestMode)
	queue := opsFailureTestQueue(t)
	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil)
	gid := int64(4)
	group := &service.Group{ID: gid, Platform: service.PlatformAnthropic, DisableLongSessionFailover: true}
	multiTurn := &service.ParsedRequest{
		Messages: []any{
			map[string]any{"role": "user", "content": "hi"},
			map[string]any{"role": "assistant", "content": "hello"},
		},
	}
	cache := &handlerLongSessionGuardCacheStub{
		taint: &service.LongSessionTaintRecord{Reason: service.LongSessionTaintReasonUpstream403, AccountID: 77},
	}
	h := &GatewayHandler{}
	h.SetLongSessionGuardService(service.NewLongSessionGuardService(cache, nil, nil))

	r := gin.New()
	r.POST("/v1/messages", OpsErrorLoggerMiddleware(ops), func(c *gin.Context) {
		blocked, _ := h.evaluateLongSessionCrossDayGuard(c, group, &gid, multiTurn, "sesshash123456", 0, false, nil)
		require.True(t, blocked)
	})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/messages", nil))
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
	require.Equal(t, "false", w.Header().Get("x-should-retry"))

	select {
	case job := <-queue:
		require.Equal(t, "routing", job.entry.ErrorPhase)
		require.Equal(t, service.OpsErrorTypeLongSessionTaintedBlocked, job.entry.ErrorType)
		require.Equal(t, "platform", job.entry.ErrorOwner)
		require.Equal(t, "gateway", job.entry.ErrorSource)
		require.False(t, job.entry.IsBusinessLimited)
		require.False(t, job.entry.IsRetryable)
		require.NotNil(t, job.entry.AccountID)
		require.Equal(t, int64(77), *job.entry.AccountID)
		require.Contains(t, job.entry.ErrorMessage, "upstream_403")
	default:
		t.Fatal("expected OpsErrorLoggerMiddleware to enqueue long-session block entry")
	}
}

func TestOpsErrorLoggerRecordsLongSessionRoutingBlockAfterSSECommitted(t *testing.T) {
	gin.SetMode(gin.TestMode)
	queue := opsFailureTestQueue(t)
	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil)
	gid := int64(4)
	group := &service.Group{ID: gid, Platform: service.PlatformAnthropic, DisableLongSessionFailover: true}
	multiTurn := &service.ParsedRequest{
		Messages: []any{
			map[string]any{"role": "user", "content": "hi"},
			map[string]any{"role": "assistant", "content": "hello"},
		},
	}
	cache := &handlerLongSessionGuardCacheStub{origin: 88}
	repo := &handlerLongSessionAccountRepoStub{
		acc: &service.Account{ID: 88, Platform: service.PlatformAnthropic, Status: service.StatusError},
	}
	h := &GatewayHandler{}
	h.SetLongSessionGuardService(service.NewLongSessionGuardService(cache, repo, nil))

	r := gin.New()
	r.POST("/v1/messages", OpsErrorLoggerMiddleware(ops), func(c *gin.Context) {
		// Simulate SSE keepalive ping already committed HTTP 200 before routing block.
		c.Status(http.StatusOK)
		c.Writer.WriteHeaderNow()
		blocked, _ := h.evaluateLongSessionCrossDayGuard(c, group, &gid, multiTurn, "guardkey123456", 0, true, nil)
		require.True(t, blocked)
	})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/messages", nil))
	require.Equal(t, http.StatusOK, w.Code)

	select {
	case job := <-queue:
		require.Equal(t, http.StatusServiceUnavailable, job.entry.StatusCode)
		require.Equal(t, "routing", job.entry.ErrorPhase)
		require.Equal(t, service.OpsErrorTypeLongSessionDeadOriginBlocked, job.entry.ErrorType)
		require.Equal(t, "platform", job.entry.ErrorOwner)
		require.Equal(t, "gateway", job.entry.ErrorSource)
		require.False(t, job.entry.IsBusinessLimited)
		require.False(t, job.entry.IsRetryable)
		require.NotNil(t, job.entry.AccountID)
		require.Equal(t, int64(88), *job.entry.AccountID)
	default:
		t.Fatal("expected OpsErrorLoggerMiddleware to enqueue post-SSE long-session block entry")
	}
}


