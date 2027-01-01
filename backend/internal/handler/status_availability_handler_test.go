//go:build unit

package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sort"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type availabilityHandlerReader struct {
	err error
}

// LoadStatusAvailability: three devices succeeding in each of the first 10
// minutes of the previous (closed) UTC hour of the real clock.
func (r *availabilityHandlerReader) LoadStatusAvailability(_ context.Context, q service.StatusAvailabilityQuery) (*service.StatusAvailabilityData, error) {
	if r.err != nil {
		return nil, r.err
	}
	data := &service.StatusAvailabilityData{Tiers: []service.StatusAvailabilityTierRef{{GroupID: 12, Name: "Max"}}}
	if q.CatalogOnly {
		return data, nil
	}
	prev := q.To.UTC().Truncate(time.Hour).Add(-time.Hour)
	for _, dev := range []string{"a", "b", "c"} {
		for i := 0; i < 10; i++ {
			data.Minutes = append(data.Minutes, service.StatusDeviceMinute{
				GroupID: 12, Device: dev, Hashed: true, Minute: prev.Add(time.Duration(i)*time.Minute).Unix() / 60, Success: 1,
			})
		}
	}
	data.Latency = []service.StatusLatencyBucket{{GroupID: 12, Hourly: true, Start: prev, Samples: 30, Devices: 3, P50: 900, P95: 3000}}
	return data, nil
}

func availabilityHandlerRouter(t *testing.T, values map[string]string, reader *availabilityHandlerReader) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	repo := &statusHandlerSettings{values: values}
	cfg := &config.Config{}
	cfg.Ops.Enabled = true
	svc := service.NewStatusAvailabilityService(repo, reader, cfg)
	r := gin.New()
	r.GET("/api/v1/status/availability", NewStatusHandler(nil, svc).Availability)
	return r
}

func availabilityHandlerOn() map[string]string {
	return map[string]string{
		service.SettingKeyStatusPageEnabled:         "true",
		service.SettingKeyStatusAvailabilityEnabled: "true",
		service.SettingKeyStatusAvailabilitySince:   "2026-01-01T00:00:00Z",
	}
}

func availabilityKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func TestStatusAvailabilityHandlerContract(t *testing.T) {
	r := availabilityHandlerRouter(t, availabilityHandlerOn(), &availabilityHandlerReader{})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/status/availability?nocache=1", nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))

	var env struct {
		Code int            `json:"code"`
		Data map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	require.Equal(t, []string{"coverage_start", "generated_at", "tiers"}, availabilityKeys(env.Data))
	require.Equal(t, "2026-01-01T00:00:00Z", env.Data["coverage_start"])
	_, err := time.Parse(time.RFC3339, env.Data["generated_at"].(string))
	require.NoError(t, err)

	tiers := env.Data["tiers"].([]any)
	require.Len(t, tiers, 1)
	tier := tiers[0].(map[string]any)
	require.Equal(t, []string{"days", "hours", "id", "name", "platform"}, availabilityKeys(tier))
	require.Equal(t, float64(12), tier["id"])
	require.Equal(t, "anthropic", tier["platform"])
	require.Equal(t, "Max", tier["name"])
	hours := tier["hours"].([]any)
	days := tier["days"].([]any)
	require.Len(t, hours, 24)
	require.Len(t, days, 30)

	bucketKeys := []string{"capacity_pct", "error_pct", "latency_p50_ms", "latency_p95_ms", "partial", "start", "state", "success_pct"}
	closed := hours[22].(map[string]any)
	require.Equal(t, bucketKeys, availabilityKeys(closed))
	require.Equal(t, "ok", closed["state"])
	require.Equal(t, false, closed["partial"])
	require.Equal(t, float64(100), closed["success_pct"])
	require.Equal(t, float64(0), closed["capacity_pct"])
	require.Equal(t, float64(0), closed["error_pct"])
	require.Equal(t, float64(900), closed["latency_p50_ms"])
	require.Equal(t, float64(3000), closed["latency_p95_ms"])
	_, err = time.Parse(time.RFC3339, closed["start"].(string))
	require.NoError(t, err)

	// The current hour: partial, the numbers are present as null.
	current := hours[23].(map[string]any)
	require.Equal(t, bucketKeys, availabilityKeys(current))
	require.Equal(t, true, current["partial"])
	for _, k := range []string{"success_pct", "capacity_pct", "error_pct", "latency_p50_ms", "latency_p95_ms"} {
		v, ok := current[k]
		require.True(t, ok, k)
		require.Nil(t, v, k)
	}
	empty := hours[0].(map[string]any)
	require.Equal(t, "no_data", empty["state"])
	require.Nil(t, empty["success_pct"])
}

func TestStatusAvailabilityHandlerErrors(t *testing.T) {
	// Off → 404 (either switch).
	for _, values := range []map[string]string{
		{service.SettingKeyStatusPageEnabled: "true"},
		{service.SettingKeyStatusAvailabilityEnabled: "true"},
	} {
		r := availabilityHandlerRouter(t, values, &availabilityHandlerReader{})
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/status/availability", nil))
		require.Equal(t, http.StatusNotFound, w.Code)
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	}
	// No trusted answer → 503 STATUS_UNAVAILABLE.
	r := availabilityHandlerRouter(t, availabilityHandlerOn(), &availabilityHandlerReader{err: errors.New("db down")})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/status/availability", nil))
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
	var env struct {
		Reason string `json:"reason"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	require.Equal(t, "STATUS_UNAVAILABLE", env.Reason)
	// Not wired → 404.
	gin.SetMode(gin.TestMode)
	r2 := gin.New()
	r2.GET("/api/v1/status/availability", NewStatusHandler(nil, nil).Availability)
	w = httptest.NewRecorder()
	r2.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/status/availability", nil))
	require.Equal(t, http.StatusNotFound, w.Code)
}
