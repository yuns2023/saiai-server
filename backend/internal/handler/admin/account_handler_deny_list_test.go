package admin

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func denyListRouter(adminSvc *stubAdminService) *gin.Engine {
	gin.SetMode(gin.TestMode)
	handler := NewAccountHandler(adminSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	router := gin.New()
	router.GET("/api/v1/admin/accounts", handler.List)
	router.GET("/api/v1/admin/accounts/:id", handler.GetByID)
	router.PUT("/api/v1/admin/accounts/:id", handler.Update)
	return router
}

func decodeData(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var envelope struct {
		Data map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(body, &envelope))
	return envelope.Data
}

func TestAccountHandlerGetByIDDenyLists(t *testing.T) {
	adminSvc := newStubAdminService()
	adminSvc.denyLists = &service.AccountDenyLists{UserIDs: []int64{4}, APIKeys: []service.CarpoolAPIKeyRef{{ID: 582, UserID: 1, Name: "relay"}}}
	router := denyListRouter(adminSvc)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts/307", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	data := decodeData(t, rec.Body.Bytes())
	require.Equal(t, []any{float64(4)}, data["denied_user_ids"])
	require.Equal(t, []any{map[string]any{"id": float64(582), "user_id": float64(1), "name": "relay"}}, data["denied_api_keys"])
	require.NotContains(t, rec.Body.String(), "sk-", "never a raw key")

	// Read failure: the fields are absent (unknown), never empty lists.
	adminSvc.denyListsErr = errors.New("db down")
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts/307", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	data = decodeData(t, rec.Body.Bytes())
	require.NotContains(t, data, "denied_user_ids")
	require.NotContains(t, data, "denied_api_keys")
}

func TestAccountHandlerUpdateDenyLists(t *testing.T) {
	adminSvc := newStubAdminService()
	adminSvc.updateResult = &service.UpdateAccountResult{CacheInvalidationIncomplete: true,
		DenyLists: &service.AccountDenyLists{UserIDs: []int64{}, APIKeys: []service.CarpoolAPIKeyRef{{ID: 2, UserID: 1, Name: "k"}}}}
	adminSvc.accounts = nil
	router := denyListRouter(adminSvc)

	put := func(body map[string]any) *httptest.ResponseRecorder {
		raw, err := json.Marshal(body)
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/accounts/16", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	rec := put(map[string]any{"name": "x", "denied_api_key_ids": []int64{2}, "denied_user_ids": []int64{}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	in := adminSvc.lastUpdateAccount
	require.NotNil(t, in.DeniedAPIKeyIDs)
	require.Equal(t, []int64{2}, *in.DeniedAPIKeyIDs)
	require.NotNil(t, in.DeniedUserIDs, "[] = clear")
	require.Empty(t, *in.DeniedUserIDs)
	data := decodeData(t, rec.Body.Bytes())
	require.Equal(t, true, data["cache_invalidation_incomplete"])
	require.Equal(t, float64(1), data["denied_api_key_count"])

	adminSvc.updateResult = nil
	rec = put(map[string]any{"name": "x"})
	require.Equal(t, http.StatusOK, rec.Code)
	require.Nil(t, adminSvc.lastUpdateAccount.DeniedUserIDs, "absent = unchanged")
	require.Nil(t, adminSvc.lastUpdateAccount.DeniedAPIKeyIDs)
	require.NotContains(t, decodeData(t, rec.Body.Bytes()), "cache_invalidation_incomplete")

	rec = put(map[string]any{"denied_user_ids": []int64{0}})
	require.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestAccountHandlerListDenyBadgeCounts(t *testing.T) {
	adminSvc := newStubAdminService()
	adminSvc.accounts = []service.Account{{ID: 16, Name: "a", Status: service.StatusActive}, {ID: 17, Name: "b", Status: service.StatusActive}}
	adminSvc.denyCounts = map[int64]service.AccountDenyListCounts{16: {Users: 0, APIKeys: 1}}
	router := denyListRouter(adminSvc)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	var envelope struct {
		Data struct {
			Items []map[string]any `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &envelope))
	require.Len(t, envelope.Data.Items, 2)
	require.Equal(t, float64(1), envelope.Data.Items[0]["denied_api_key_count"])
	require.NotContains(t, envelope.Data.Items[0], "denied_api_keys", "the list carries counts only")
	require.NotContains(t, envelope.Data.Items[1], "denied_api_key_count")
}
