//go:build unit

package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestGetPublicSettings_Analytics(t *testing.T) {
	gin.SetMode(gin.TestMode)
	// An obviously fake beacon token (built, so secret scanners do not read it as a credential).
	cf := strings.Repeat("0123456789abcdef", 2)
	cases := []struct{ rawGA, rawCF, wantGA, wantCF string }{
		{"", "", "", ""},
		{"G-TEST1234", cf, "G-TEST1234", cf},
		// Written outside the admin API: never served.
		{`G-abc"><script>alert(1)</script>`, cf + "'><x", "", ""},
	}
	for _, c := range cases {
		repo := communityPublicSettingsRepo{values: map[string]string{}}
		if c.rawGA != "" {
			repo.values[service.SettingKeyAnalyticsGAMeasurementID] = c.rawGA
		}
		if c.rawCF != "" {
			repo.values[service.SettingKeyAnalyticsCFBeaconToken] = c.rawCF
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
		v, present := got.Data["analytics_ga_measurement_id"]
		require.True(t, present, "analytics_ga_measurement_id is always serialized")
		require.Equal(t, c.wantGA, v, "%q", c.rawGA)
		v, present = got.Data["analytics_cf_beacon_token"]
		require.True(t, present, "analytics_cf_beacon_token is always serialized")
		require.Equal(t, c.wantCF, v, "%q", c.rawCF)
	}
}
