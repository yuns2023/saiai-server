package admin

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestUpdateSettings_CommunityURL(t *testing.T) {
	h, _, repo, router := modelPriceHandlerFixture(t)
	router.PUT("/settings", h.UpdateSettings)
	router.GET("/settings", h.GetSettings)

	readURL := func(body []byte) string {
		t.Helper()
		var got struct {
			Data struct {
				URL *string `json:"community_url"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(body, &got))
		require.NotNil(t, got.Data.URL, "community_url must be serialized")
		return *got.Data.URL
	}

	w := priceHandlerRequest(router, http.MethodGet, "/settings", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, "", readURL(w.Body.Bytes()), "default empty")

	w = priceHandlerRequest(router, http.MethodPut, "/settings", map[string]any{"community_url": "  https://t.me/ccyou_dev  "})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, "https://t.me/ccyou_dev", repo.values[service.SettingKeyCommunityURL], "trimmed")
	require.Equal(t, "https://t.me/ccyou_dev", readURL(w.Body.Bytes()))

	// Refused values: 400 with the reason, nothing written.
	repo.values["site_name"] = "preserved"
	for _, bad := range []string{
		"http://t.me/ccyou",
		"javascript:alert(1)",
		"data:text/html,x",
		"mailto:a@b.c",
		"https://user@t.me/ccyou",
		"https:///ccyou",
		"https://t.me/cc you",
		"https://" + strings.Repeat("a", 512),
	} {
		w = priceHandlerRequest(router, http.MethodPut, "/settings", map[string]any{"community_url": bad, "site_name": "changed"})
		require.Equal(t, http.StatusBadRequest, w.Code, "%q: %s", bad, w.Body.String())
		require.Contains(t, w.Body.String(), "community_url", "%q", bad)
		require.Equal(t, "https://t.me/ccyou_dev", repo.values[service.SettingKeyCommunityURL], "%q", bad)
		require.Equal(t, "preserved", repo.values["site_name"], "a refused save writes nothing (%q)", bad)
	}

	// Omitted keeps the stored value and is not written at all (another
	// admin's change made after this save read the settings survives).
	w = priceHandlerRequest(router, http.MethodPut, "/settings", map[string]any{"site_name": "CCYou.dev"})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, "https://t.me/ccyou_dev", repo.values[service.SettingKeyCommunityURL])
	require.Equal(t, "https://t.me/ccyou_dev", readURL(w.Body.Bytes()))
	repo.values[service.SettingKeyCommunityURL] = "https://t.me/other" // written meanwhile elsewhere
	w = priceHandlerRequest(router, http.MethodPut, "/settings", map[string]any{"site_name": "CCYou.dev"})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, "https://t.me/other", repo.values[service.SettingKeyCommunityURL])
	delete(repo.values, service.SettingKeyCommunityURL)
	w = priceHandlerRequest(router, http.MethodPut, "/settings", map[string]any{"site_name": "CCYou.dev"})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	_, written := repo.values[service.SettingKeyCommunityURL]
	require.False(t, written, "an omitted link is not in the update set")
	repo.values[service.SettingKeyCommunityURL] = "https://t.me/ccyou_dev"

	// Explicit "" (or spaces) clears it.
	w = priceHandlerRequest(router, http.MethodPut, "/settings", map[string]any{"community_url": "   "})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	v, ok := repo.values[service.SettingKeyCommunityURL]
	require.True(t, ok)
	require.Equal(t, "", v)
	require.Equal(t, "", readURL(w.Body.Bytes()))
}

func TestDiffSettings_CommunityURL(t *testing.T) {
	before := &service.SystemSettings{}
	after := &service.SystemSettings{CommunityURL: "https://t.me/ccyou"}
	require.Contains(t, diffSettings(before, after, UpdateSettingsRequest{}), "community_url")
	require.NotContains(t, diffSettings(after, after, UpdateSettingsRequest{}), "community_url")
}
