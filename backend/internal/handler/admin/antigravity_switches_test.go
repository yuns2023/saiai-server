package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type memSwitchSettingRepo struct {
	service.SettingRepository
	values map[string]string
}

func (r *memSwitchSettingRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	out := map[string]string{}
	for _, k := range keys {
		if v, ok := r.values[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}

func (r *memSwitchSettingRepo) SetMultiple(_ context.Context, values map[string]string) error {
	for k, v := range values {
		r.values[k] = v
	}
	return nil
}

func newAntigravitySwitchRouter(repo *memSwitchSettingRepo) *gin.Engine {
	gin.SetMode(gin.TestMode)
	h := NewSettingHandler(nil, nil, nil, nil)
	h.SetAntigravitySwitchService(service.NewAntigravitySwitchService(repo, time.Hour))
	router := gin.New()
	router.GET("/settings/antigravity", h.GetAntigravitySwitches)
	router.PUT("/settings/antigravity", h.UpdateAntigravitySwitches)
	return router
}

type antigravitySwitchBody struct {
	Code int `json:"code"`
	Data struct {
		Stored    domain.AntigravitySwitches `json:"stored"`
		Effective domain.AntigravitySwitches `json:"effective"`
	} `json:"data"`
}

func decodeSwitchBody(t *testing.T, body string) antigravitySwitchBody {
	t.Helper()
	var out antigravitySwitchBody
	require.NoError(t, json.Unmarshal([]byte(body), &out), body)
	return out
}

func TestAntigravitySwitchesEndpoint(t *testing.T) {
	t.Cleanup(func() { domain.SetAntigravitySwitches(domain.AntigravitySwitches{}) })
	repo := &memSwitchSettingRepo{values: map[string]string{}}
	router := newAntigravitySwitchRouter(repo)

	// Absent rows: everything off.
	rec := doJSON(router, http.MethodGet, "/settings/antigravity", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	got := decodeSwitchBody(t, rec.Body.String())
	require.Equal(t, domain.AntigravitySwitches{}, got.Data.Stored)
	require.Equal(t, domain.AntigravitySwitches{}, got.Data.Effective)

	// Dependent switch without the platform switch: stored but not effective.
	rec = doJSON(router, http.MethodPut, "/settings/antigravity", `{"scheduling_enabled":true}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	got = decodeSwitchBody(t, rec.Body.String())
	require.True(t, got.Data.Stored.SchedulingEnabled)
	require.Equal(t, domain.AntigravitySwitches{}, got.Data.Effective)
	require.Equal(t, domain.AntigravitySwitches{}, domain.CurrentAntigravitySwitches())

	rec = doJSON(router, http.MethodPut, "/settings/antigravity", `{"platform_enabled":true}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	got = decodeSwitchBody(t, rec.Body.String())
	require.Equal(t, domain.AntigravitySwitches{PlatformEnabled: true, SchedulingEnabled: true}, got.Data.Effective)
	require.Equal(t, domain.AntigravitySwitches{PlatformEnabled: true, SchedulingEnabled: true}, domain.CurrentAntigravitySwitches(),
		"this process follows immediately")
	require.Equal(t, "true", repo.values[service.SettingKeyAntigravityPlatformEnabled])

	for _, body := range []string{
		`{"platform_enabled":"false"}`, `{"platform_enabled":1}`, `{"unknown":true}`, `not json`,
		`{"platform_enabled":false} {"platform_enabled":false}`, `{"x":"` + strings.Repeat("a", 5000) + `"}`,
	} {
		rec = doJSON(router, http.MethodPut, "/settings/antigravity", body)
		require.Equal(t, http.StatusBadRequest, rec.Code, body)
	}
	require.True(t, domain.AntigravityPlatformEnabled(), "rejected bodies change nothing")
}

// With the platform switch off the group handler refuses antigravity (400,
// as before); with it on the request reaches the service.
func TestGroupHandlerAntigravityFollowsPlatformSwitch(t *testing.T) {
	t.Cleanup(func() { domain.SetAntigravitySwitches(domain.AntigravitySwitches{}) })
	router, _, _ := newEntrypointGroupRouter()

	domain.SetAntigravitySwitches(domain.AntigravitySwitches{UserVisibleEnabled: true, SchedulingEnabled: true, GatewayEnabled: true})
	rec := doJSON(router, http.MethodPost, "/groups", `{"name":"g","platform":"antigravity"}`)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, rec.Body.String(), "PLATFORM_RETIRED")
	rec = doJSON(router, http.MethodPut, "/groups/1", `{"platform":"antigravity"}`)
	require.Equal(t, http.StatusBadRequest, rec.Code)

	domain.SetAntigravitySwitches(domain.AntigravitySwitches{PlatformEnabled: true})
	rec = doJSON(router, http.MethodPost, "/groups", `{"name":"g","platform":"antigravity"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	for _, p := range []string{"gemini", "sora", "other"} {
		rec = doJSON(router, http.MethodPost, "/groups", `{"name":"g","platform":"`+p+`"}`)
		require.Equal(t, http.StatusBadRequest, rec.Code, p)
	}
}
