package routes

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// newFullRouteTreeForRetiredPaths registers the same route groups as
// server.registerRoutes. Every auth middleware aborts with 401 and counts its
// calls, so a retired path that still matched any route would show up as 401
// (or reach a handler) instead of the router's own 404.
func newFullRouteTreeForRetiredPaths(t *testing.T) (*gin.Engine, *int) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	authCalls := 0
	deny := func(c *gin.Context) {
		authCalls++
		c.AbortWithStatus(http.StatusUnauthorized)
	}
	h := &handler.Handlers{
		Admin:         &handler.AdminHandlers{},
		Gateway:       &handler.GatewayHandler{},
		OpenAIGateway: &handler.OpenAIGatewayHandler{},
	}

	RegisterCommonRoutes(router)
	RegisterAITPInstallCodeRoutes(router, h)
	v1 := router.Group("/api/v1")
	RegisterAuthRoutes(v1, h, servermiddleware.JWTAuthMiddleware(deny), nil, nil)
	RegisterClientRoutes(v1, h, servermiddleware.APIKeyAuthMiddleware(deny))
	RegisterUserRoutes(v1, h, servermiddleware.JWTAuthMiddleware(deny), nil)
	RegisterAdminRoutes(v1, h, servermiddleware.AdminAuthMiddleware(deny))
	RegisterPaymentRoutes(v1, h, servermiddleware.JWTAuthMiddleware(deny), servermiddleware.AdminAuthMiddleware(deny), nil)
	RegisterCryptoPayRoutes(v1, h, servermiddleware.JWTAuthMiddleware(deny), servermiddleware.AdminAuthMiddleware(deny), nil)
	RegisterGatewayRoutes(router, h, servermiddleware.APIKeyAuthMiddleware(deny), nil, nil, nil, nil, &config.Config{})
	return router, &authCalls
}

// TestRetiredPlatformPathsReturnRouter404 is the PR2b acceptance table: every
// Gemini/Sora/Antigravity entry point and the removed admin endpoints must be a
// plain router 404 — not 401 (auth ran), 410/500 (a handler ran) or the SPA.
func TestRetiredPlatformPathsReturnRouter404(t *testing.T) {
	router, authCalls := newFullRouteTreeForRetiredPaths(t)

	cases := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/v1beta"},
		{http.MethodPost, "/v1beta"},
		{http.MethodGet, "/v1beta/"},
		{http.MethodGet, "/v1beta/models"},
		{http.MethodPost, "/v1beta/models"},
		{http.MethodGet, "/v1beta/models/gemini-2.5-pro"},
		{http.MethodPost, "/v1beta/models/x:generateContent"},
		{http.MethodPost, "/v1beta/models/x:streamGenerateContent"},
		{http.MethodPost, "/v1beta/models/x:countTokens"},
		{http.MethodGet, "/sora"},
		{http.MethodGet, "/sora/"},
		{http.MethodPost, "/sora/v1/chat/completions"},
		{http.MethodGet, "/antigravity"},
		{http.MethodGet, "/antigravity/"},
		{http.MethodPost, "/antigravity/v1/messages"},
		{http.MethodGet, "/antigravity/models"},
		{http.MethodPost, "/antigravity/v1beta/models/x:generateContent"},
		{http.MethodGet, "/api/v1/admin/gemini/oauth/auth-url"},
		{http.MethodPost, "/api/v1/admin/gemini/oauth/auth-url"},
		{http.MethodPost, "/api/v1/admin/gemini/oauth/exchange-code"},
		{http.MethodGet, "/api/v1/admin/gemini/oauth/capabilities"},
		{http.MethodPost, "/api/v1/admin/accounts/1/refresh-tier"},
		{http.MethodPost, "/api/v1/admin/accounts/batch-refresh-tier"},
		{http.MethodPost, "/api/v1/admin/accounts/check-mixed-channel"},
		{http.MethodGet, "/api/v1/admin/antigravity/oauth/auth-url"},
		{http.MethodPost, "/api/v1/admin/sora/st2at"},
	}

	for _, tc := range cases {
		before := *authCalls
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{}`)))
		require.Equal(t, http.StatusNotFound, w.Code, "%s %s must be a router 404", tc.method, tc.path)
		require.Equal(t, before, *authCalls, "%s %s must not match an authenticated route", tc.method, tc.path)
		require.NotContains(t, strings.ToLower(w.Body.String()), "<html", "%s %s must not serve a page", tc.method, tc.path)
	}
}

// TestRetiredPathsTableStillHasLiveNeighbours guards the table above against
// passing for the wrong reason: sibling live routes in the same tree must still
// match (and therefore hit the denying auth middleware).
func TestRetiredPathsTableStillHasLiveNeighbours(t *testing.T) {
	router, authCalls := newFullRouteTreeForRetiredPaths(t)

	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/v1/messages"},
		{http.MethodGet, "/v1/models"},
		{http.MethodPost, "/api/v1/admin/accounts/1/refresh"},
		{http.MethodPost, "/api/v1/admin/accounts/batch-refresh"},
	} {
		before := *authCalls
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{}`)))
		require.Equal(t, http.StatusUnauthorized, w.Code, "%s %s should still be routed", tc.method, tc.path)
		require.Equal(t, before+1, *authCalls, "%s %s should run auth once", tc.method, tc.path)
	}
}

func newGatewayRouterForGroupPlatform(platform string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	groupID := int64(9)
	RegisterGatewayRoutes(
		router,
		&handler.Handlers{Gateway: &handler.GatewayHandler{}, OpenAIGateway: &handler.OpenAIGatewayHandler{}},
		servermiddleware.APIKeyAuthMiddleware(func(c *gin.Context) {
			c.Set(string(servermiddleware.ContextKeyAPIKey), &service.APIKey{
				GroupID: &groupID,
				Group:   &service.Group{ID: groupID, Platform: platform, Status: service.StatusActive, Hydrated: true},
			})
			c.Next()
		}),
		nil, nil, nil, nil, &config.Config{},
	)
	return router
}

// N1: a retired group platform answers 410 platform_retired; an unknown
// platform answers a distinct 400 platform_unsupported.
func TestGatewayGroupPlatformRetiredVersusUnsupported(t *testing.T) {
	for _, tc := range []struct {
		platform string
		status   int
		errType  string
	}{
		{service.PlatformGemini, http.StatusGone, "platform_retired"},
		{service.PlatformAntigravity, http.StatusGone, "platform_retired"},
		{service.PlatformSora, http.StatusGone, "platform_retired"},
		{"future-platform", http.StatusBadRequest, "platform_unsupported"},
	} {
		router := newGatewayRouterForGroupPlatform(tc.platform)
		for _, path := range []string{"/v1/messages", "/v1/responses", "/responses"} {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"model":"m"}`))
			req.Header.Set("Content-Type", "application/json")
			router.ServeHTTP(w, req)
			require.Equal(t, tc.status, w.Code, "%s %s", tc.platform, path)
			require.Contains(t, w.Body.String(), `"type":"`+tc.errType+`"`, "%s %s", tc.platform, path)
		}
	}
}
