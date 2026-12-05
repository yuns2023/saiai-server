//go:build unit

package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type communityPublicSettingsRepo struct {
	service.SettingRepository
	values map[string]string
}

func (r communityPublicSettingsRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	out := map[string]string{}
	for _, k := range keys {
		if v, ok := r.values[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}

func TestGetPublicSettings_CommunityURL(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for raw, want := range map[string]string{
		"":                       "",
		"https://t.me/ccyou_dev": "https://t.me/ccyou_dev",
		"javascript:alert(1)":    "",
	} {
		repo := communityPublicSettingsRepo{values: map[string]string{}}
		if raw != "" {
			repo.values[service.SettingKeyCommunityURL] = raw
		}
		h := NewSettingHandler(service.NewSettingService(repo, &config.Config{}), "test")
		router := gin.New()
		router.GET("/settings/public", h.GetPublicSettings)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/settings/public", nil))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var got struct {
			Data map[string]any `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
		v, present := got.Data["community_url"]
		require.True(t, present, "community_url is always serialized (%q)", raw)
		require.Equal(t, want, v, "%q", raw)
	}
}
