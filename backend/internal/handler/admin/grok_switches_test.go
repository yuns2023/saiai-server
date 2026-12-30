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

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type fakeGrokSwitchesSettingRepo struct {
	service.SettingRepository
	values map[string]string
}

func (r *fakeGrokSwitchesSettingRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if v, ok := r.values[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}

func (r *fakeGrokSwitchesSettingRepo) SetMultiple(_ context.Context, values map[string]string) error {
	if r.values == nil {
		r.values = map[string]string{}
	}
	for k, v := range values {
		r.values[k] = v
	}
	return nil
}

func TestGrokSwitchesHandler_GetAndPut(t *testing.T) {
	gin.SetMode(gin.TestMode)
	defer domain.SetGrokSwitches(domain.GrokSwitches{})
	domain.SetGrokSwitches(domain.GrokSwitches{})

	repo := &fakeGrokSwitchesSettingRepo{values: map[string]string{}}
	switchSvc := service.NewGrokSwitchService(repo, time.Hour)
	defer switchSvc.Stop()

	h := NewSettingHandler(nil, nil, nil, nil)
	h.SetGrokSwitchService(switchSvc)

	r := gin.New()
	r.GET("/admin/settings/grok-switches", h.GetGrokSwitches)
	r.PUT("/admin/settings/grok-switches", h.UpdateGrokSwitches)

	// Initial GET: all false.
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/admin/settings/grok-switches", nil))
	require.Equal(t, http.StatusOK, w.Code)
	var got struct {
		Data grokSwitchesResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	require.False(t, got.Data.Stored.PlatformEnabled)
	require.False(t, got.Data.Effective.PlatformEnabled)

	// PUT invalid payloads refused.
	for _, body := range []string{`{}`, `{"unknown":true}`, `{"platform_enabled":"true"}`, `{"platform_enabled":true,"platform_enabled":false}`} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/admin/settings/grok-switches", bytes.NewBufferString(body)))
		require.Equal(t, http.StatusBadRequest, w.Code, body)
	}

	// PUT valid partial update: gateway_enabled stored true, effective false while platform/scheduling off.
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/admin/settings/grok-switches", bytes.NewBufferString(`{"gateway_enabled":true}`)))
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	require.True(t, got.Data.Stored.GatewayEnabled)
	require.False(t, got.Data.Effective.GatewayEnabled)

	// Enable platform + scheduling -> gateway becomes effective.
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/admin/settings/grok-switches", bytes.NewBufferString(`{"platform_enabled":true,"scheduling_enabled":true}`)))
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	require.True(t, got.Data.Effective.PlatformEnabled)
	require.True(t, got.Data.Effective.SchedulingEnabled)
	require.True(t, got.Data.Effective.GatewayEnabled)
	require.True(t, domain.GrokGatewayEnabled())
}
