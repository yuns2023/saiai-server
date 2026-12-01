package admin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

// The admin account list (the real exit of the DTO, via AccountWithConcurrency
// and the paginated envelope) carries market_listing on every item: an object
// for a listed account, null otherwise; the listing never joins group_ids.
func TestAccountListCarriesMarketListing(t *testing.T) {
	gin.SetMode(gin.TestMode)
	adminSvc := newStubAdminService()
	ask := decimal.RequireFromString("0.04")
	adminSvc.accounts = []service.Account{
		{ID: 2, Name: "listed", Platform: service.PlatformAnthropic, Type: service.AccountTypeOAuth, Status: service.StatusActive,
			MarketGroupIDs: []int64{7}, MarketListing: &service.AccountMarketListing{GroupID: 7, OwnerUserID: 42, Version: 5, AskRate: &ask}},
		{ID: 3, Name: "admin-bound", Platform: service.PlatformAnthropic, Type: service.AccountTypeOAuth, Status: service.StatusActive,
			GroupIDs: []int64{9}, MarketGroupIDs: []int64{8}, MarketListing: &service.AccountMarketListing{GroupID: 8, OwnerUserID: 42, Version: 1}},
		{ID: 4, Name: "plain", Platform: service.PlatformAnthropic, Type: service.AccountTypeOAuth, Status: service.StatusActive},
	}
	handler := NewAccountHandler(adminSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	router := gin.New()
	router.GET("/api/v1/admin/accounts", handler.List)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts?page=1&page_size=20", nil))
	require.Equal(t, http.StatusOK, rec.Code)

	var body struct {
		Data struct {
			Items []map[string]json.RawMessage `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Len(t, body.Data.Items, 3)

	listing := func(i int) json.RawMessage {
		raw, ok := body.Data.Items[i]["market_listing"]
		require.True(t, ok, "item %d: market_listing key must be present", i)
		return raw
	}
	require.JSONEq(t, `{"group_id":7,"status":"listed","ask_rate":"0.04"}`, string(listing(0)))
	require.JSONEq(t, `{"group_id":8,"status":"listed","ask_rate":null}`, string(listing(1)))
	require.Equal(t, "null", string(listing(2)))

	_, hasGroupIDs := body.Data.Items[0]["group_ids"]
	require.False(t, hasGroupIDs, "a listing-only account has no admin group_ids")
	require.JSONEq(t, `[9]`, string(body.Data.Items[1]["group_ids"]))
}
