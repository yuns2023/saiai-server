package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

// statusNoticeSettingsRepo adds Set to the shared fake (the notice route
// writes one row).
type statusNoticeSettingsRepo struct {
	*modelPriceSettingsRepo
}

func (r statusNoticeSettingsRepo) Set(_ context.Context, key, value string) error {
	if r.writeErr != nil {
		return r.writeErr
	}
	r.values[key] = value
	return nil
}

func TestUpdateSettings_StatusPageEnabledRoundTrip(t *testing.T) {
	h, _, repo, router := modelPriceHandlerFixture(t)
	router.PUT("/settings", h.UpdateSettings)
	router.GET("/settings", h.GetSettings)

	readFlag := func(body []byte) bool {
		t.Helper()
		var got struct {
			Data struct {
				Enabled *bool `json:"status_page_enabled"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(body, &got))
		require.NotNil(t, got.Data.Enabled, "status_page_enabled must be serialized")
		return *got.Data.Enabled
	}

	w := priceHandlerRequest(router, http.MethodGet, "/settings", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.False(t, readFlag(w.Body.Bytes()), "default off")

	w = priceHandlerRequest(router, http.MethodPut, "/settings", map[string]any{"status_page_enabled": true})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, "true", repo.values[service.SettingKeyStatusPageEnabled])
	require.True(t, readFlag(w.Body.Bytes()))

	// Absent is not false: older admin pages and scripts keep the value.
	w = priceHandlerRequest(router, http.MethodPut, "/settings", map[string]any{"site_name": "CCYou.dev"})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, "true", repo.values[service.SettingKeyStatusPageEnabled])

	// Absent is not written at all: another replica's change made after
	// this save read the settings is never overwritten with the old value.
	repo.values[service.SettingKeyStatusPageEnabled] = "false" // written meanwhile by another admin
	w = priceHandlerRequest(router, http.MethodPut, "/settings", map[string]any{"site_name": "CCYou.dev"})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, "false", repo.values[service.SettingKeyStatusPageEnabled])
	delete(repo.values, service.SettingKeyStatusPageEnabled)
	w = priceHandlerRequest(router, http.MethodPut, "/settings", map[string]any{"site_name": "CCYou.dev"})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	_, written := repo.values[service.SettingKeyStatusPageEnabled]
	require.False(t, written, "an omitted switch is not in the update set")
	repo.values[service.SettingKeyStatusPageEnabled] = "true"

	w = priceHandlerRequest(router, http.MethodPut, "/settings", map[string]any{"status_page_enabled": false})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, "false", repo.values[service.SettingKeyStatusPageEnabled])
}

func TestDiffSettings_StatusPageEnabled(t *testing.T) {
	before := &service.SystemSettings{}
	after := &service.SystemSettings{StatusPageEnabled: true}
	require.Contains(t, diffSettings(before, after, UpdateSettingsRequest{}), "status_page_enabled")
	require.NotContains(t, diffSettings(after, after, UpdateSettingsRequest{}), "status_page_enabled")
}

func TestStatusNoticeAdminRoutes(t *testing.T) {
	full, _, repo, router := modelPriceHandlerFixture(t)
	settings := service.NewSettingService(statusNoticeSettingsRepo{repo}, &config.Config{})
	h := NewSettingHandler(settings, nil, nil, nil)
	router.GET("/notice", h.GetStatusNotice)
	router.PUT("/notice", h.UpdateStatusNotice)
	router.DELETE("/notice", h.DeleteStatusNotice)
	// The full settings save (same stored values).
	router.PUT("/settings", full.UpdateSettings)

	w := priceHandlerRequest(router, http.MethodGet, "/notice", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.JSONEq(t, `null`, statusNoticeData(t, w.Body.Bytes()))

	w = priceHandlerRequest(router, http.MethodPut, "/notice", map[string]any{
		"text": "  Planned maintenance  ", "starts_at": "2026-12-05T16:00:00+08:00", "ends_at": "2026-12-05T10:00:00Z",
	})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.JSONEq(t, `{"text":"Planned maintenance","starts_at":"2026-12-05T08:00:00Z","ends_at":"2026-12-05T10:00:00Z"}`, statusNoticeData(t, w.Body.Bytes()))
	stored := repo.values[service.SettingKeyStatusNotice]
	require.Contains(t, stored, "Planned maintenance")

	// An ordinary settings save does not touch the notice.
	w = priceHandlerRequest(router, http.MethodPut, "/settings", map[string]any{"site_name": "CCYou.dev"})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, stored, repo.values[service.SettingKeyStatusNotice])

	for name, bad := range map[string]map[string]any{
		"empty text":     {"text": "  "},
		"reversed":       {"text": "x", "starts_at": "2026-12-05T10:00:00Z", "ends_at": "2026-12-05T09:00:00Z"},
		"equal bounds":   {"text": "x", "starts_at": "2026-12-05T10:00:00Z", "ends_at": "2026-12-05T10:00:00Z"},
		"too long":       {"text": strings.Repeat("a", service.StatusNoticeMaxRunes+1)},
		"not a datetime": {"text": "x", "starts_at": "tomorrow"},
	} {
		w = priceHandlerRequest(router, http.MethodPut, "/notice", bad)
		require.Equal(t, http.StatusBadRequest, w.Code, "%s: %s", name, w.Body.String())
	}
	require.Equal(t, stored, repo.values[service.SettingKeyStatusNotice], "a refused save keeps the notice")

	// A stored notice that does not decode: reported (the page offers Remove).
	repo.values[service.SettingKeyStatusNotice] = "{oops"
	w = priceHandlerRequest(router, http.MethodGet, "/notice", nil)
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "STATUS_NOTICE_CORRUPT")

	w = priceHandlerRequest(router, http.MethodDelete, "/notice", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, "", repo.values[service.SettingKeyStatusNotice])
	w = priceHandlerRequest(router, http.MethodGet, "/notice", nil)
	require.JSONEq(t, `null`, statusNoticeData(t, w.Body.Bytes()))
}

func statusNoticeData(t *testing.T, body []byte) string {
	t.Helper()
	var env struct {
		Data json.RawMessage `json:"data"`
	}
	require.NoError(t, json.Unmarshal(body, &env))
	if len(env.Data) == 0 {
		return "null"
	}
	return string(env.Data)
}
