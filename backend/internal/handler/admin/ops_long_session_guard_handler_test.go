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
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type adminLongSessionGuardCacheStub struct {
	w24h      service.LongSessionGuardWindowStats
	w7d       service.LongSessionGuardWindowStats
	lastGroup int64
}

func (s *adminLongSessionGuardCacheStub) GetTaint(context.Context, int64, string) (*service.LongSessionTaintRecord, error) {
	return nil, nil
}
func (s *adminLongSessionGuardCacheStub) SetTaint(context.Context, int64, string, service.LongSessionTaintRecord, time.Duration) error {
	return nil
}
func (s *adminLongSessionGuardCacheStub) AcquireTaintAlertDedupe(context.Context, int64, string, time.Duration) (bool, error) {
	return false, nil
}
func (s *adminLongSessionGuardCacheStub) GetOriginAccountID(context.Context, int64, string) (int64, error) {
	return 0, nil
}
func (s *adminLongSessionGuardCacheStub) SetOriginAccountID(context.Context, int64, string, int64, time.Duration) error {
	return nil
}
func (s *adminLongSessionGuardCacheStub) IncrementStat(context.Context, int64, string, time.Time) error {
	return nil
}
func (s *adminLongSessionGuardCacheStub) GetStats(_ context.Context, groupID int64, _ time.Time) (service.LongSessionGuardWindowStats, service.LongSessionGuardWindowStats, error) {
	s.lastGroup = groupID
	return s.w24h, s.w7d, nil
}

func TestOpsHandlerGetDashboardLongSessionGuardStats(t *testing.T) {
	gin.SetMode(gin.TestMode)
	opsSvc := newRuntimeOpsService(t)
	cache := &adminLongSessionGuardCacheStub{
		w24h: service.LongSessionGuardWindowStats{HotBlocked: 2, TaintBlocked: 1, DeadOriginBlocked: 3, SoftOriginHit: 8},
		w7d:  service.LongSessionGuardWindowStats{HotBlocked: 9, TaintBlocked: 4, DeadOriginBlocked: 6, SoftOriginHit: 40},
	}
	h := NewOpsHandler(opsSvc)
	h.SetLongSessionGuardService(service.NewLongSessionGuardService(cache, nil, nil))

	r := gin.New()
	r.GET("/api/v1/admin/ops/dashboard/long-session-guard-stats", h.GetDashboardLongSessionGuardStats)

	// Valid group_id query
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/ops/dashboard/long-session-guard-stats?group_id=15", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, int64(15), cache.lastGroup)

	var resp struct {
		Code int                                    `json:"code"`
		Data service.LongSessionGuardStatsResponse  `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, 0, resp.Code)
	require.NotNil(t, resp.Data.GroupID)
	require.Equal(t, int64(15), *resp.Data.GroupID)
	require.Equal(t, int64(8), resp.Data.Window24h.SoftOriginHit)
	require.Equal(t, int64(40), resp.Data.Window7d.SoftOriginHit)

	// Invalid group_id query -> 400
	recBad := httptest.NewRecorder()
	r.ServeHTTP(recBad, httptest.NewRequest(http.MethodGet, "/api/v1/admin/ops/dashboard/long-session-guard-stats?group_id=abc", nil))
	require.Equal(t, http.StatusBadRequest, recBad.Code)
}
