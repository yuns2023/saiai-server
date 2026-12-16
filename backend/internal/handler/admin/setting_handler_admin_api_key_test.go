package admin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// adminKeyRepo is a plain key/value store; with locked=true it also offers the row-locked
// UpdateSettingValue the database repository has.
type adminKeyRepo struct {
	service.SettingRepository
	values  map[string]string
	readErr error
}

func (r *adminKeyRepo) GetValue(_ context.Context, key string) (string, error) {
	if r.readErr != nil {
		return "", r.readErr
	}
	v, ok := r.values[key]
	if !ok {
		return "", service.ErrSettingNotFound
	}
	return v, nil
}

func (r *adminKeyRepo) Set(_ context.Context, key, value string) error {
	r.values[key] = value
	return nil
}

type lockedAdminKeyRepo struct{ *adminKeyRepo }

func (r lockedAdminKeyRepo) UpdateSettingValue(_ context.Context, key string, update func(string) (string, error)) error {
	next, err := update(r.values[key])
	if err != nil {
		return err
	}
	r.values[key] = next
	return nil
}

func adminKeyRouter(repo service.SettingRepository) *gin.Engine {
	gin.SetMode(gin.TestMode)
	h := NewSettingHandler(service.NewSettingService(repo, &config.Config{}), nil, nil, nil)
	router := gin.New()
	router.POST("/admin-api-key", h.CreateAdminAPIKey)
	router.POST("/admin-api-key/regenerate", h.RegenerateAdminAPIKey)
	return router
}

func adminKeyFrom(t *testing.T, body []byte) string {
	t.Helper()
	var got struct {
		Data struct {
			Key string `json:"key"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(body, &got))
	return got.Data.Key
}

func TestCreateAdminAPIKey_RefusesToReplaceAStoredKey(t *testing.T) {
	for _, locked := range []bool{false, true} {
		base := &adminKeyRepo{values: map[string]string{service.SettingKeyAdminAPIKey: "admin-existing"}}
		var repo service.SettingRepository = base
		if locked {
			repo = lockedAdminKeyRepo{base}
		}
		router := adminKeyRouter(repo)

		w := priceHandlerRequest(router, http.MethodPost, "/admin-api-key", nil)
		require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
		require.Contains(t, w.Body.String(), "ADMIN_API_KEY_EXISTS")
		require.Equal(t, "admin-existing", base.values[service.SettingKeyAdminAPIKey], "create must never replace a key")

		// Regenerate (the confirmed action) still replaces it.
		w = priceHandlerRequest(router, http.MethodPost, "/admin-api-key/regenerate", nil)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		key := adminKeyFrom(t, w.Body.Bytes())
		require.True(t, strings.HasPrefix(key, service.AdminAPIKeyPrefix))
		require.Equal(t, key, base.values[service.SettingKeyAdminAPIKey])
	}
}

func TestCreateAdminAPIKey_CreatesWhenNoneOrEmpty(t *testing.T) {
	for _, locked := range []bool{false, true} {
		for _, start := range []map[string]string{{}, {service.SettingKeyAdminAPIKey: ""}} {
			base := &adminKeyRepo{values: start}
			var repo service.SettingRepository = base
			if locked {
				repo = lockedAdminKeyRepo{base}
			}
			w := priceHandlerRequest(adminKeyRouter(repo), http.MethodPost, "/admin-api-key", nil)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			key := adminKeyFrom(t, w.Body.Bytes())
			require.True(t, strings.HasPrefix(key, service.AdminAPIKeyPrefix))
			require.Equal(t, key, base.values[service.SettingKeyAdminAPIKey])
		}
	}
}

func TestCreateAdminAPIKey_ReadFailureWritesNothing(t *testing.T) {
	base := &adminKeyRepo{values: map[string]string{}, readErr: errors.New("db down")}
	w := priceHandlerRequest(adminKeyRouter(base), http.MethodPost, "/admin-api-key", nil)
	require.Equal(t, http.StatusInternalServerError, w.Code, w.Body.String())
	_, stored := base.values[service.SettingKeyAdminAPIKey]
	require.False(t, stored)
}

// The PUT answer is the same payload as GET: it once lacked the maintenance fields, so the page showed
// maintenance as off after every save and the next save switched it off.
func TestUpdateSettings_ResponseMatchesGet(t *testing.T) {
	h, _, repo, router := modelPriceHandlerFixture(t)
	router.PUT("/settings", h.UpdateSettings)
	router.GET("/settings", h.GetSettings)
	repo.values[service.SettingKeyMaintenanceModeEnabled] = "true"
	repo.values[service.SettingKeyMaintenanceMessage] = "upgrading"

	get := priceHandlerRequest(router, http.MethodGet, "/settings", nil)
	require.Equal(t, http.StatusOK, get.Code, get.Body.String())
	put := priceHandlerRequest(router, http.MethodPut, "/settings", map[string]any{"site_name": "CCYou.dev"})
	require.Equal(t, http.StatusOK, put.Code, put.Body.String())

	var g, p struct {
		Data map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(get.Body.Bytes(), &g))
	require.NoError(t, json.Unmarshal(put.Body.Bytes(), &p))
	require.Equal(t, true, p.Data["maintenance_mode_enabled"])
	require.Equal(t, "upgrading", p.Data["maintenance_message"])
	gotKeys := func(m map[string]any) []string {
		out := make([]string, 0, len(m))
		for k := range m {
			out = append(out, k)
		}
		return out
	}
	require.ElementsMatch(t, gotKeys(g.Data), gotKeys(p.Data))
}
