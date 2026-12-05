//go:build unit

package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type payoutSettingsRepo struct {
	service.OwnerPayoutRepository
	store *payoutSettingStore
}

func (r payoutSettingsRepo) UpdatePayoutSettings(ctx context.Context, values map[string]string) error {
	return r.store.SetMultiple(ctx, values)
}

type payoutSettingStore struct {
	service.SettingRepository
	values map[string]string
	writes int
}

func (s *payoutSettingStore) GetMultiple(context.Context, []string) (map[string]string, error) {
	return s.values, nil
}

func (s *payoutSettingStore) SetMultiple(_ context.Context, in map[string]string) error {
	s.writes++
	for k, v := range in {
		s.values[k] = v
	}
	return nil
}

func TestMarketPayoutsSettingsPutRequiresEveryField(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := &payoutSettingStore{values: map[string]string{service.SettingKeyOwnerPayoutEnabled: "true"}}
	h := NewMarketPayoutsHandler(service.NewOwnerPayoutService(payoutSettingsRepo{store: store}, store, nil, nil, nil, nil))
	r := gin.New()
	r.PUT("/s", h.PutSettings)
	put := func(body string) int {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/s", bytes.NewBufferString(body)))
		return w.Code
	}
	for _, body := range []string{
		`{"min_usd":"10","max_usd":"200","daily_cap_usd":"300"}`,
		`{"enabled":null,"min_usd":"10","max_usd":"200","daily_cap_usd":"300"}`,
		`{"enabled":true,"max_usd":"200","daily_cap_usd":"300"}`,
		`{"enabled":true,"min_usd":"1e1","max_usd":"200","daily_cap_usd":"300"}`,
		`{"enabled":true,"min_usd":"10.001","max_usd":"200","daily_cap_usd":"300"}`,
		`{"enabled":true,"min_usd":"300","max_usd":"200","daily_cap_usd":"300"}`,
	} {
		require.Equal(t, http.StatusBadRequest, put(body), body)
	}
	require.Zero(t, store.writes)
	require.Equal(t, "true", store.values[service.SettingKeyOwnerPayoutEnabled], "a rejected PUT never pauses the payer")
	require.Equal(t, http.StatusOK, put(`{"enabled":false,"min_usd":"12.5","max_usd":"150","daily_cap_usd":"250"}`))
	require.Equal(t, "false", store.values[service.SettingKeyOwnerPayoutEnabled])
	require.Equal(t, "12.5", store.values[service.SettingKeyOwnerPayoutMinUSD])
}

type payoutDestinationsRepo struct {
	service.OwnerPayoutRepository
	rows []service.OwnerPayoutDestination
}

func (r payoutDestinationsRepo) ListDestinationVersions(context.Context, service.OwnerPayoutDestinationQuery) ([]service.OwnerPayoutDestination, error) {
	return r.rows, nil
}

// The admin address list carries owner_email (omitted when empty, like the
// request list).
func TestMarketPayoutsDestinationsOwnerEmail(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := payoutDestinationsRepo{rows: []service.OwnerPayoutDestination{
		{ID: 2, UserID: 7, Network: "arbitrum-one", Asset: "USDC", Address: "0x5aAeb6053F3E94C9b9A09f33669435E7Ef1BeAed", OwnerEmail: "owner@example.com"},
		{ID: 1, UserID: 8, Network: "arbitrum-one", Asset: "USDT", Address: "0x5aAeb6053F3E94C9b9A09f33669435E7Ef1BeAed"},
	}}
	h := NewMarketPayoutsHandler(service.NewOwnerPayoutService(repo, nil, nil, nil, nil, nil))
	r := gin.New()
	r.GET("/d", h.Destinations)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/d", nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var body struct {
		Data struct {
			Items []map[string]any `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Len(t, body.Data.Items, 2)
	require.Equal(t, "owner@example.com", body.Data.Items[0]["owner_email"])
	require.NotContains(t, body.Data.Items[1], "owner_email")
}
