//go:build unit

package admin

import (
	"bytes"
	"context"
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
