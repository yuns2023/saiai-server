package admin

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

// retiredGroupFieldsJSON is what an admin page from an older release still
// sends in its group create/update payload (Gemini/Antigravity image prices,
// Sora prices and storage quota, the Antigravity MCP XML switch and model
// scopes). The fields no longer exist; the request must still succeed.
const retiredGroupFieldsJSON = `"image_price_1k":0.1,"image_price_2k":0.2,"image_price_4k":0.4,` +
	`"sora_image_price_360":0.01,"sora_image_price_540":0.02,` +
	`"sora_video_price_per_request":0.5,"sora_video_price_per_request_hd":1,` +
	`"sora_storage_quota_bytes":1048576,"mcp_xml_inject":false,` +
	`"supported_model_scopes":["claude","gemini_text","gemini_image"]`

var retiredFieldNames = []string{
	"image_price_1k", "image_price_2k", "image_price_4k",
	"sora_image_price_360", "sora_image_price_540",
	"sora_video_price_per_request", "sora_video_price_per_request_hd",
	"sora_storage_quota_bytes", "sora_storage_used_bytes",
	"mcp_xml_inject", "supported_model_scopes",
}

func TestGroupHandlerIgnoresRetiredPlatformFields(t *testing.T) {
	router, svc, _ := newEntrypointGroupRouter()

	rec := doJSON(router, http.MethodPost, "/groups", `{"name":"old-page","platform":"anthropic",`+retiredGroupFieldsJSON+`}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NotNil(t, svc.created)
	require.Equal(t, "old-page", svc.created.Name)
	for _, f := range retiredFieldNames {
		require.NotContains(t, rec.Body.String(), `"`+f+`"`)
	}

	rec = doJSON(router, http.MethodPut, "/groups/1", `{"name":"old-page",`+retiredGroupFieldsJSON+`}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NotNil(t, svc.updated)
	for _, f := range retiredFieldNames {
		require.NotContains(t, rec.Body.String(), `"`+f+`"`)
	}
}

// The handler's platform enum is a write validation: only anthropic/openai
// are accepted on create and update (the service refuses retired platforms
// as well). An absent platform still means "default"/"keep".
func TestGroupHandlerPlatformEnumOnlySupported(t *testing.T) {
	router, _, _ := newEntrypointGroupRouter()

	for _, p := range []string{"gemini", "antigravity", "sora", "other"} {
		rec := doJSON(router, http.MethodPost, "/groups", `{"name":"g","platform":"`+p+`"}`)
		require.Equal(t, http.StatusBadRequest, rec.Code, "create %s", p)
		rec = doJSON(router, http.MethodPut, "/groups/1", `{"platform":"`+p+`"}`)
		require.Equal(t, http.StatusBadRequest, rec.Code, "update %s", p)
	}
	for _, p := range []string{"anthropic", "openai"} {
		rec := doJSON(router, http.MethodPost, "/groups", `{"name":"g","platform":"`+p+`"}`)
		require.Equal(t, http.StatusOK, rec.Code, "create %s: %s", p, rec.Body.String())
		rec = doJSON(router, http.MethodPut, "/groups/1", `{"platform":"`+p+`"}`)
		require.Equal(t, http.StatusOK, rec.Code, "update %s: %s", p, rec.Body.String())
	}
	rec := doJSON(router, http.MethodPut, "/groups/1", `{"name":"no-platform"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

func TestUserHandlerIgnoresSoraStorageQuota(t *testing.T) {
	router, _ := setupAdminRouter()

	rec := doJSON(router, http.MethodPost, "/api/v1/admin/users",
		`{"email":"old-page@example.com","password":"password123","sora_storage_quota_bytes":1048576}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NotContains(t, rec.Body.String(), "sora_storage")

	rec = doJSON(router, http.MethodPut, "/api/v1/admin/users/1", `{"username":"x","sora_storage_quota_bytes":2048}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NotContains(t, rec.Body.String(), "sora_storage")
}
