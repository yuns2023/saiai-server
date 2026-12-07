package admin

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestUpdateSettings_StatusAvailabilityEnabledRoundTrip(t *testing.T) {
	h, _, repo, router := modelPriceHandlerFixture(t)
	router.PUT("/settings", h.UpdateSettings)
	router.GET("/settings", h.GetSettings)

	readFlag := func(body []byte) bool {
		t.Helper()
		var got struct {
			Data struct {
				Enabled *bool `json:"status_availability_enabled"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(body, &got))
		require.NotNil(t, got.Data.Enabled, "status_availability_enabled must be serialized")
		return *got.Data.Enabled
	}
	w := priceHandlerRequest(router, http.MethodGet, "/settings", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.False(t, readFlag(w.Body.Bytes()), "default off")

	w = priceHandlerRequest(router, http.MethodPut, "/settings", map[string]any{"status_availability_enabled": true})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, "true", repo.values[service.SettingKeyStatusAvailabilityEnabled])
	require.True(t, readFlag(w.Body.Bytes()))

	// Omitted: never written (an old admin page cannot switch it back).
	repo.values[service.SettingKeyStatusAvailabilityEnabled] = "false"
	w = priceHandlerRequest(router, http.MethodPut, "/settings", map[string]any{"site_name": "CCYou.dev"})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, "false", repo.values[service.SettingKeyStatusAvailabilityEnabled])
	// An ordinary save never touches the collection start.
	_, written := repo.values[service.SettingKeyStatusAvailabilitySince]
	require.False(t, written)
}

// Switching Ops monitoring back on restarts the availability collection
// (the off period logged no errors); a save that keeps it on does not.
func TestUpdateSettings_OpsMonitoringReenableMovesAvailabilitySince(t *testing.T) {
	h, _, repo, router := modelPriceHandlerFixture(t)
	router.PUT("/settings", h.UpdateSettings)

	old := "2026-11-01T00:00:00Z"
	repo.values[service.SettingKeyStatusAvailabilitySince] = old
	w := priceHandlerRequest(router, http.MethodPut, "/settings", map[string]any{"ops_monitoring_enabled": true})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, old, repo.values[service.SettingKeyStatusAvailabilitySince], "already on: unchanged")

	repo.values[service.SettingKeyOpsMonitoringEnabled] = "false"
	before := time.Now().UTC().Truncate(time.Second)
	w = priceHandlerRequest(router, http.MethodPut, "/settings", map[string]any{"ops_monitoring_enabled": true})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	since, err := time.Parse(time.RFC3339, repo.values[service.SettingKeyStatusAvailabilitySince])
	require.NoError(t, err)
	require.False(t, since.Before(before))

	// Switching it off does not move the start.
	repo.values[service.SettingKeyStatusAvailabilitySince] = old
	w = priceHandlerRequest(router, http.MethodPut, "/settings", map[string]any{"ops_monitoring_enabled": false})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, old, repo.values[service.SettingKeyStatusAvailabilitySince])
}

func TestDiffSettings_StatusAvailabilityEnabled(t *testing.T) {
	changed := diffSettings(&service.SystemSettings{}, &service.SystemSettings{StatusAvailabilityEnabled: true}, UpdateSettingsRequest{})
	require.Contains(t, changed, "status_availability_enabled")
}
