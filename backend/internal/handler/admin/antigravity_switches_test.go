package admin

import (
	"context"
	"encoding/json"
	"errors"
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
	// failGetAfterSet makes every read fail once a write happened.
	failGetAfterSet bool
	setErr          error
	wrote           bool
}

func (r *memSwitchSettingRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	if r.failGetAfterSet && r.wrote {
		return nil, errors.New("db read failed")
	}
	out := map[string]string{}
	for _, k := range keys {
		if v, ok := r.values[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}

func (r *memSwitchSettingRepo) SetMultiple(_ context.Context, values map[string]string) error {
	if r.setErr != nil {
		return r.setErr
	}
	r.wrote = true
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
		``, `null`, `{}`, `[]`, `true`, `"true"`,
		`{"platform_enabled":null}`, `{"platform_enabled":false,"gateway_enabled":null}`,
		`{"platform_enabled":false}garbage`, `{"platform_enabled":false}}`, `{"platform_enabled":false} null`,
		`{"Platform_Enabled":false}`, `{"PLATFORM_ENABLED":false}`, `{"platform_enabled ":false}`,
		`{"platform_enabled":[false]}`, `{"platform_enabled":{"v":false}}`,
	} {
		rec = doJSON(router, http.MethodPut, "/settings/antigravity", body)
		require.Equal(t, http.StatusBadRequest, rec.Code, body)
	}
	require.True(t, domain.AntigravityPlatformEnabled(), "rejected bodies change nothing")
	// Duplicate keys (including JSON escape variants) must be rejected before writing.
	dupRepo := &memSwitchSettingRepo{values: map[string]string{}}
	dupRouter := newAntigravitySwitchRouter(dupRepo)
	domain.SetAntigravitySwitches(domain.AntigravitySwitches{})
	for _, body := range []string{
		`{"platform_enabled":null,"platform_enabled":true}`,
		`{"platform_enabled":"false","platform_enabled":true}`,
		`{"platform_enabled":false,"platform_enabled":true}`,
		`{"platform_enabled":false,"platform_\u0065nabled":true}`,
	} {
		rec = doJSON(dupRouter, http.MethodPut, "/settings/antigravity", body)
		require.Equal(t, http.StatusBadRequest, rec.Code, body)
		require.False(t, dupRepo.wrote, "duplicate key must not write: %s", body)
		require.Equal(t, domain.AntigravitySwitches{}, domain.CurrentAntigravitySwitches(), "duplicate key must not change runtime state: %s", body)
	}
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

func TestAntigravitySwitchesUpdateAcceptsWhitespaceAndMultipleKeys(t *testing.T) {
	t.Cleanup(func() { domain.SetAntigravitySwitches(domain.AntigravitySwitches{}) })
	repo := &memSwitchSettingRepo{values: map[string]string{}}
	router := newAntigravitySwitchRouter(repo)
	rec := doJSON(router, http.MethodPut, "/settings/antigravity", " {\n \"platform_enabled\" : true ,\"user_visible_enabled\":false } \n")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, "true", repo.values[service.SettingKeyAntigravityPlatformEnabled])
	require.Equal(t, "false", repo.values[service.SettingKeyAntigravityUserVisibleEnabled])
	_, ok := repo.values[service.SettingKeyAntigravitySchedulingEnabled]
	require.False(t, ok, "absent keys are not written")
}

// Write succeeded, reading it back failed: a clear 500, the replica runs all
// off (fail closed), and the stored rows keep the write.
func TestAntigravitySwitchesUpdateReloadFailure(t *testing.T) {
	t.Cleanup(func() { domain.SetAntigravitySwitches(domain.AntigravitySwitches{}) })
	repo := &memSwitchSettingRepo{values: map[string]string{}, failGetAfterSet: true}
	router := newAntigravitySwitchRouter(repo)
	domain.SetAntigravitySwitches(domain.AntigravitySwitches{PlatformEnabled: true})
	rec := doJSON(router, http.MethodPut, "/settings/antigravity", `{"platform_enabled":true}`)
	require.Equal(t, http.StatusInternalServerError, rec.Code)
	require.Contains(t, rec.Body.String(), "reading them back failed")
	require.Equal(t, "true", repo.values[service.SettingKeyAntigravityPlatformEnabled])
	require.Equal(t, domain.AntigravitySwitches{}, domain.CurrentAntigravitySwitches())

	// Write failed: outcome unknown, reported as such.
	repo2 := &memSwitchSettingRepo{values: map[string]string{}, setErr: errors.New("db write failed")}
	rec = doJSON(newAntigravitySwitchRouter(repo2), http.MethodPut, "/settings/antigravity", `{"platform_enabled":true}`)
	require.Equal(t, http.StatusInternalServerError, rec.Code)
	require.Contains(t, rec.Body.String(), "stored state is unknown")
}

// A failed admin GET reports 500 and leaves the running switches unchanged.
func TestAntigravitySwitchesGetFailureKeepsRuntimeState(t *testing.T) {
	t.Cleanup(func() { domain.SetAntigravitySwitches(domain.AntigravitySwitches{}) })
	repo := &memSwitchSettingRepo{values: map[string]string{}, failGetAfterSet: true, wrote: true}
	domain.SetAntigravitySwitches(domain.AntigravitySwitches{PlatformEnabled: true})
	rec := doJSON(newAntigravitySwitchRouter(repo), http.MethodGet, "/settings/antigravity", "")
	require.Equal(t, http.StatusInternalServerError, rec.Code)
	require.True(t, domain.AntigravityPlatformEnabled())
}
