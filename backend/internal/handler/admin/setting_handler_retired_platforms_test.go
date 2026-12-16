package admin

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

// retiredSettingKeys are the Gemini/Sora/Antigravity settings removed from
// the API. Production still has some of these rows until a later migration
// deletes them.
var retiredSettingKeys = []string{
	"fallback_model_gemini",
	"fallback_model_antigravity",
	"enable_identity_patch",
	"identity_patch_prompt",
	"sora_client_enabled",
	"gemini_quota_policy",
	"sora_s3_profiles",
	"sora_s3_enabled",
	"sora_default_storage_quota_bytes",
}

func TestSettings_RetiredPlatformKeysIgnored(t *testing.T) {
	h, _, repo, router := modelPriceHandlerFixture(t)
	router.PUT("/settings", h.UpdateSettings)
	router.GET("/settings", h.GetSettings)

	// Leftover rows as they exist in production.
	repo.values["fallback_model_gemini"] = "gemini-2.5-pro"
	repo.values["fallback_model_antigravity"] = "gemini-2.5-pro"
	repo.values["sora_client_enabled"] = "false"

	requireNoRetiredKeys := func(body []byte) {
		t.Helper()
		var got struct {
			Data map[string]json.RawMessage `json:"data"`
		}
		require.NoError(t, json.Unmarshal(body, &got))
		require.NotEmpty(t, got.Data)
		for _, key := range retiredSettingKeys {
			require.NotContains(t, got.Data, key)
		}
	}

	w := priceHandlerRequest(router, http.MethodGet, "/settings", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	requireNoRetiredKeys(w.Body.Bytes())

	// An admin page from the previous release still posts the removed
	// fields in its full-object save: accepted, and the fields are ignored.
	w = priceHandlerRequest(router, http.MethodPut, "/settings", map[string]any{
		"site_name":                  "CCYou.dev",
		"fallback_model_gemini":      "gemini-3-pro",
		"fallback_model_antigravity": "claude-sonnet-4-5",
		"enable_identity_patch":      false,
		"identity_patch_prompt":      "custom",
		"sora_client_enabled":        true,
	})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	requireNoRetiredKeys(w.Body.Bytes())
	require.Equal(t, "CCYou.dev", repo.values["site_name"])

	// Leftover rows are neither rewritten nor resurrected.
	require.Equal(t, "gemini-2.5-pro", repo.values["fallback_model_gemini"])
	require.Equal(t, "gemini-2.5-pro", repo.values["fallback_model_antigravity"])
	require.Equal(t, "false", repo.values["sora_client_enabled"])
	for _, key := range []string{"enable_identity_patch", "identity_patch_prompt", "gemini_quota_policy", "sora_s3_profiles", "sora_s3_enabled", "sora_default_storage_quota_bytes"} {
		_, written := repo.values[key]
		require.False(t, written, "%s must not be written", key)
	}

	// With the leftover rows already deleted, a save does not create them.
	for _, key := range retiredSettingKeys {
		delete(repo.values, key)
	}
	w = priceHandlerRequest(router, http.MethodPut, "/settings", map[string]any{
		"site_name":             "CCYou.dev",
		"fallback_model_gemini": "gemini-3-pro",
		"sora_client_enabled":   true,
	})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	for _, key := range retiredSettingKeys {
		_, written := repo.values[key]
		require.False(t, written, "%s must not be written", key)
	}
}
