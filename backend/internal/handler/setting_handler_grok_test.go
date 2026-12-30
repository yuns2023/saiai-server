//go:build unit

package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestGetPublicSettings_GrokUserVisible(t *testing.T) {
	gin.SetMode(gin.TestMode)
	prev := domain.CurrentGrokSwitches()
	t.Cleanup(func() { domain.SetGrokSwitches(prev) })

	repo := communityPublicSettingsRepo{values: map[string]string{
		service.SettingKeyGrokPlatformEnabled:    "true",
		service.SettingKeyGrokUserVisibleEnabled: "true",
	}}
	h := NewSettingHandler(service.NewSettingService(repo, &config.Config{}), "test")
	router := gin.New()
	router.GET("/settings/public", h.GetPublicSettings)

	cases := []struct {
		name string
		sw   domain.GrokSwitches
		want bool
	}{
		{"all_off", domain.GrokSwitches{}, false},
		{"platform_only", domain.GrokSwitches{PlatformEnabled: true}, false},
		{"user_visible_only", domain.GrokSwitches{UserVisibleEnabled: true}, false},
		{"platform_and_user_visible", domain.GrokSwitches{PlatformEnabled: true, UserVisibleEnabled: true}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			domain.SetGrokSwitches(tc.sw)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/settings/public", nil))
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			var got struct {
				Data map[string]any `json:"data"`
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
			val, present := got.Data["grok_user_visible_enabled"]
			require.True(t, present, "grok_user_visible_enabled must always be serialized")
			require.Equal(t, tc.want, val)
		})
	}
}
