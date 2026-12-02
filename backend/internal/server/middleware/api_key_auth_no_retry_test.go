//go:build unit

package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// A 401 that cannot recover by retrying must tell SDK clients not to retry:
// Claude Code otherwise re-sends it ten times over about three minutes and
// uploads the whole request body each time.
func TestAPIKeyAuthPermanentRejectionsAreNotRetried(t *testing.T) {
	gin.SetMode(gin.TestMode)
	group := &service.Group{ID: 42, Platform: service.PlatformAnthropic, Status: service.StatusActive, Hydrated: true}
	activeUser := &service.User{ID: 7, Status: service.StatusActive, Balance: 10}
	disabledUser := &service.User{ID: 8, Status: service.StatusDisabled, Balance: 10}
	keys := map[string]*service.APIKey{
		"key-ok":            {ID: 1, UserID: 7, Key: "key-ok", Status: service.StatusActive, User: activeUser, GroupID: &group.ID, Group: group},
		"key-disabled":      {ID: 2, UserID: 7, Key: "key-disabled", Status: service.StatusDisabled, User: activeUser, GroupID: &group.ID, Group: group},
		"key-user-disabled": {ID: 3, UserID: 8, Key: "key-user-disabled", Status: service.StatusActive, User: disabledUser, GroupID: &group.ID, Group: group},
		"key-no-user":       {ID: 4, UserID: 9, Key: "key-no-user", Status: service.StatusActive, GroupID: &group.ID, Group: group},
	}
	repo := &stubApiKeyRepo{getByKey: func(_ context.Context, key string) (*service.APIKey, error) {
		if k, ok := keys[key]; ok {
			clone := *k
			return &clone, nil
		}
		return nil, service.ErrAPIKeyNotFound
	}}
	cfg := &config.Config{RunMode: config.RunModeSimple}
	keyService := service.NewAPIKeyService(repo, nil, nil, nil, nil, nil, cfg)
	router := gin.New()
	router.Use(gin.HandlerFunc(NewAPIKeyAuthMiddleware(keyService, nil, nil, cfg)))
	ok := func(c *gin.Context) { c.Status(http.StatusOK) }
	router.POST("/v1/messages", ok)
	router.POST("/v1/responses", ok)

	send := func(path, key string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, path, nil)
		if key != "" {
			req.Header.Set("x-api-key", key)
		}
		router.ServeHTTP(w, req)
		return w
	}

	for _, tc := range []struct {
		name, path, key, code string
	}{
		{"missing key", "/v1/messages", "", "API_KEY_REQUIRED"},
		{"unknown key", "/v1/messages", "key-unknown", "INVALID_API_KEY"},
		{"unknown key on responses", "/v1/responses", "key-unknown", "INVALID_API_KEY"},
		{"disabled key", "/v1/messages", "key-disabled", "API_KEY_DISABLED"},
		{"disabled user", "/v1/messages", "key-user-disabled", "USER_INACTIVE"},
	} {
		w := send(tc.path, tc.key)
		require.Equal(t, http.StatusUnauthorized, w.Code, tc.name)
		require.Contains(t, w.Body.String(), tc.code, tc.name)
		require.Equal(t, "false", w.Result().Header.Get("x-should-retry"), tc.name)
	}

	// A key whose owner cannot be loaded is reported as incomplete auth data,
	// not as a known-bad key; leave the client's retry policy alone.
	w := send("/v1/messages", "key-no-user")
	require.Equal(t, http.StatusUnauthorized, w.Code)
	require.Contains(t, w.Body.String(), "INVALID_API_KEY")
	require.Empty(t, w.Result().Header.Get("x-should-retry"))

	// Success and the unchanged 403 paths carry no retry hint.
	w = send("/v1/messages", "key-ok")
	require.Equal(t, http.StatusOK, w.Code)
	require.Empty(t, w.Result().Header.Get("x-should-retry"))
	group.Status = "inactive"
	w = send("/v1/messages", "key-ok")
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Contains(t, w.Body.String(), "GROUP_INACTIVE")
	require.Empty(t, w.Result().Header.Get("x-should-retry"))
}
