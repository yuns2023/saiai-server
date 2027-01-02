//go:build unit

package admin

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestAdminAntigravityClientIdentityEndpoints(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() {
		domain.SetAntigravitySwitches(domain.AntigravitySwitches{})
		domain.SetAntigravityClientIdentity(domain.DefaultAntigravityClientIdentity())
	})

	repo := &memSwitchSettingRepo{
		values: map[string]string{
			service.SettingKeyAntigravityPlatformEnabled: "true",
		},
	}
	svc := service.NewAntigravitySwitchService(repo, 0)
	require.NoError(t, svc.Refresh(t.Context()))

	h := &SettingHandler{}
	h.SetAntigravitySwitchService(svc)

	r := gin.New()
	r.GET("/settings/antigravity/client-identity", h.GetAntigravityClientIdentity)
	r.PUT("/settings/antigravity/client-identity", h.UpdateAntigravityClientIdentity)

	// Default GET reports normalize_enabled=true and built-in version/cl.
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/settings/antigravity/client-identity", nil))
	require.Equal(t, http.StatusOK, w.Code)
	var getResp struct {
		Data service.AntigravityClientIdentity `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &getResp))
	require.True(t, getResp.Data.NormalizeEnabled)
	require.Equal(t, "1.6.4", getResp.Data.ClientVersion)
	require.Equal(t, "1051926885", getResp.Data.ClientCL)

	// Partial update bumps version and CL without affecting feature switches.
	w2 := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/settings/antigravity/client-identity", bytes.NewBufferString(`{"client_version":"1.8.2","client_cl":"1099000001"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w2, req)
	require.Equal(t, http.StatusOK, w2.Code)
	require.True(t, domain.AntigravityPlatformEnabled(), "updating client identity must not touch feature switches")
	require.Equal(t, "1.8.2", domain.CurrentAntigravityClientIdentity().ClientVersion)
	require.Equal(t, "1099000001", domain.CurrentAntigravityClientIdentity().ClientCL)
	require.True(t, domain.CurrentAntigravityClientIdentity().NormalizeEnabled)

	// Reject invalid version / unknown key / empty body.
	for _, body := range []string{
		`{}`,
		`{"client_version":"bad"}`,
		`{"client_cl":"not-digits"}`,
		`{"unknown":true}`,
		`{"normalize_enabled":"true"}`,
	} {
		wb := httptest.NewRecorder()
		rb := httptest.NewRequest(http.MethodPut, "/settings/antigravity/client-identity", bytes.NewBufferString(body))
		r.ServeHTTP(wb, rb)
		require.Equal(t, http.StatusBadRequest, wb.Code, "body=%s", body)
	}
}

func TestAdminGrokClientIdentityEndpoints(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() {
		domain.SetGrokSwitches(domain.GrokSwitches{})
		domain.SetGrokClientIdentity(domain.DefaultGrokClientIdentity())
	})

	repo := &fakeGrokSwitchesSettingRepo{
		values: map[string]string{
			service.SettingKeyGrokPlatformEnabled: "true",
		},
	}
	svc := service.NewGrokSwitchService(repo, 0)
	require.NoError(t, svc.Refresh(t.Context()))

	h := &SettingHandler{}
	h.SetGrokSwitchService(svc)

	r := gin.New()
	r.GET("/settings/grok/client-identity", h.GetGrokClientIdentity)
	r.PUT("/settings/grok/client-identity", h.UpdateGrokClientIdentity)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/settings/grok/client-identity", nil))
	require.Equal(t, http.StatusOK, w.Code)
	var getResp struct {
		Data service.GrokClientIdentity `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &getResp))
	require.True(t, getResp.Data.NormalizeEnabled)
	require.Equal(t, "grok-shell", getResp.Data.ClientIdentifier)
	require.Equal(t, "1.0.122", getResp.Data.ClientVersion)

	// Update version and toggle normalize_enabled off.
	w2 := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/settings/grok/client-identity", bytes.NewBufferString(`{"normalize_enabled":false,"client_version":"2.0.31"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w2, req)
	require.Equal(t, http.StatusOK, w2.Code)
	require.True(t, domain.GrokPlatformEnabled(), "updating client identity must not touch feature switches")
	require.False(t, domain.CurrentGrokClientIdentity().NormalizeEnabled)
	require.Equal(t, "2.0.31", domain.CurrentGrokClientIdentity().ClientVersion)

	// Reject malformed payloads.
	for _, body := range []string{
		`{}`,
		`{"client_version":"1.0"}`,
		`{"client_identifier":"bad space"}`,
		`{"extra":1}`,
	} {
		wb := httptest.NewRecorder()
		rb := httptest.NewRequest(http.MethodPut, "/settings/grok/client-identity", bytes.NewBufferString(body))
		r.ServeHTTP(wb, rb)
		require.Equal(t, http.StatusBadRequest, wb.Code, "body=%s", body)
	}
}
