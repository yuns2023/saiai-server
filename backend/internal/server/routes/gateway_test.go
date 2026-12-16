package routes

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func newGatewayRoutesTestRouter() *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()

	RegisterGatewayRoutes(
		router,
		&handler.Handlers{
			Gateway:       &handler.GatewayHandler{},
			OpenAIGateway: &handler.OpenAIGatewayHandler{},
		},
		servermiddleware.APIKeyAuthMiddleware(func(c *gin.Context) {
			c.Next()
		}),
		nil,
		nil,
		nil,
		nil,
		&config.Config{},
	)

	return router
}

func TestGatewayRoutesRejectClaudeMessagesForOpenAIGroup(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	groupID := int64(7)
	RegisterGatewayRoutes(
		router,
		&handler.Handlers{
			Gateway:       &handler.GatewayHandler{},
			OpenAIGateway: &handler.OpenAIGatewayHandler{},
		},
		servermiddleware.APIKeyAuthMiddleware(func(c *gin.Context) {
			c.Set(string(servermiddleware.ContextKeyAPIKey), &service.APIKey{
				GroupID: &groupID,
				Group: &service.Group{
					ID:       groupID,
					Platform: service.PlatformOpenAI,
					Status:   service.StatusActive,
					Hydrated: true,
				},
			})
			c.Next()
		}),
		nil,
		nil,
		nil,
		nil,
		&config.Config{},
	)

	req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"claude"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	require.Equal(t, http.StatusNotFound, w.Code)
	require.JSONEq(t, `{"type":"error","error":{"type":"not_found_error","message":"Messages API is not supported for this platform"}}`, w.Body.String())
}

func TestRetiredProviderRoutesAreNotRegistered(t *testing.T) {
	router := newGatewayRoutesTestRouter()

	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/antigravity/models"},
		{http.MethodPost, "/antigravity/v1/messages"},
		{http.MethodPost, "/antigravity/v1beta/models/gemini:generateContent"},
		{http.MethodPost, "/sora/v1/chat/completions"},
		{http.MethodGet, "/sora/media/example.mp4"},
		{http.MethodGet, "/sora/media-signed/example.mp4"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		require.Equal(t, http.StatusNotFound, w.Code, "retired route must be absent: %s %s", tc.method, tc.path)
	}
}

func TestChatGPTConversationRouteIsRegisteredButDisabledByDefault(t *testing.T) {
	router := newGatewayRoutesTestRouter()
	attestation := httptest.NewRecorder()
	router.ServeHTTP(attestation, httptest.NewRequest(http.MethodGet, "/chatgpt/backend-api/ios/attestation_challenge", nil))
	require.Equal(t, http.StatusNotFound, attestation.Code)
	require.Contains(t, attestation.Body.String(), "Native ChatGPT Chat is disabled")
	for _, path := range []string{"/chatgpt/backend-api/files", "/chatgpt/backend-api/files/process_upload_stream", "/chatgpt/backend-api/estuary/upload_content_bytes", "/chatgpt/api/estuary/upload_content_bytes"} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"file_size":16}`)))
		require.Equal(t, http.StatusNotImplemented, w.Code)
		require.Contains(t, w.Body.String(), "native_chat_updates_unsupported")
	}
	modelW := httptest.NewRecorder()
	router.ServeHTTP(modelW, httptest.NewRequest(http.MethodGet, "/chatgpt/backend-api/models?language=en", nil))
	require.Equal(t, http.StatusNotFound, modelW.Code)
	require.Contains(t, modelW.Body.String(), "Native ChatGPT Chat is disabled")
	req := httptest.NewRequest(
		http.MethodPost,
		"/chatgpt/backend-api/f/conversation",
		strings.NewReader(`{"model":"auto"}`),
	)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	require.Equal(t, http.StatusNotFound, w.Code)
	require.Contains(t, w.Body.String(), "Native ChatGPT Chat is disabled")

	fileReq := httptest.NewRequest(
		http.MethodGet,
		"/chatgpt/backend-api/files/download/file_fixture",
		nil,
	)
	fileW := httptest.NewRecorder()
	router.ServeHTTP(fileW, fileReq)
	require.Equal(t, http.StatusNotFound, fileW.Code)
	require.Contains(t, fileW.Body.String(), "Native ChatGPT Chat is disabled")

	assetReq := httptest.NewRequest(
		http.MethodGet,
		"/chatgpt/backend-api/estuary/content?id=file_fixture",
		nil,
	)
	assetW := httptest.NewRecorder()
	router.ServeHTTP(assetW, assetReq)
	require.Equal(t, http.StatusNotFound, assetW.Code)
	require.Contains(t, assetW.Body.String(), "Native ChatGPT Chat is disabled")
}

func TestGatewayRoutesOpenAIResponsesCompactPathIsRegistered(t *testing.T) {
	router := newGatewayRoutesTestRouter()

	for _, path := range []string{"/v1/responses/compact", "/responses/compact"} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"model":"gpt-5"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		router.ServeHTTP(w, req)
		require.NotEqual(t, http.StatusNotFound, w.Code, "path=%s should hit OpenAI responses handler", path)
	}
}

// Group platforms outside the whitelist are refused before any handler (so
// they never reach a handler's default Claude branch); ungrouped keys and
// supported platforms pass.
func TestRejectRetiredGroupPlatformWhitelist(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for platform, wantStatus := range map[string]int{
		service.PlatformGemini:      http.StatusGone,
		service.PlatformAntigravity: http.StatusGone,
		service.PlatformSora:        http.StatusGone,
		"bogus":                     http.StatusBadRequest, // unknown, not retired (N1)
		service.PlatformAnthropic:   http.StatusOK,
		service.PlatformOpenAI:      http.StatusOK,
		"":                          http.StatusOK, // ungrouped key
	} {
		router := gin.New()
		router.GET("/x", func(c *gin.Context) {
			key := &service.APIKey{}
			if platform != "" {
				groupID := int64(3)
				key.GroupID = &groupID
				key.Group = &service.Group{ID: groupID, Platform: platform, Status: service.StatusActive, Hydrated: true}
			}
			c.Set(string(servermiddleware.ContextKeyAPIKey), key)
			c.Next()
		}, rejectRetiredGroupPlatform, func(c *gin.Context) { c.Status(http.StatusOK) })
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/x", nil))
		require.Equal(t, wantStatus, w.Code, "platform %q", platform)
	}
}

// Antigravity groups never reach a Claude/OpenAI handler: 410 while the
// platform is retired (switches off, unchanged), an explicit 400 once the
// platform switch is on - even with every switch on, since PR-G1 adds no
// Antigravity entry.
func TestRejectRetiredGroupPlatformAntigravitySwitches(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { domain.SetAntigravitySwitches(domain.AntigravitySwitches{}) })
	for _, tc := range []struct {
		sw   domain.AntigravitySwitches
		want int
	}{
		{domain.AntigravitySwitches{}, http.StatusGone},
		{domain.AntigravitySwitches{UserVisibleEnabled: true, SchedulingEnabled: true, GatewayEnabled: true}, http.StatusGone},
		{domain.AntigravitySwitches{PlatformEnabled: true}, http.StatusBadRequest},
		{domain.AntigravitySwitches{PlatformEnabled: true, UserVisibleEnabled: true, SchedulingEnabled: true, GatewayEnabled: true}, http.StatusBadRequest},
	} {
		domain.SetAntigravitySwitches(tc.sw)
		reached := false
		router := gin.New()
		router.GET("/x", func(c *gin.Context) {
			groupID := int64(3)
			c.Set(string(servermiddleware.ContextKeyAPIKey), &service.APIKey{GroupID: &groupID,
				Group: &service.Group{ID: groupID, Platform: service.PlatformAntigravity, Status: service.StatusActive, Hydrated: true}})
			c.Next()
		}, rejectRetiredGroupPlatform, func(c *gin.Context) { reached = true; c.Status(http.StatusOK) })
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/x", nil))
		require.Equal(t, tc.want, w.Code, "%+v", tc.sw)
		require.False(t, reached, "%+v", tc.sw)
	}

	// The real gateway routes, all switches on: /v1/messages and /responses
	// with an antigravity group are refused before any handler.
	domain.SetAntigravitySwitches(domain.AntigravitySwitches{PlatformEnabled: true, UserVisibleEnabled: true, SchedulingEnabled: true, GatewayEnabled: true})
	router := gin.New()
	RegisterGatewayRoutes(router, &handler.Handlers{Gateway: &handler.GatewayHandler{}, OpenAIGateway: &handler.OpenAIGatewayHandler{}},
		servermiddleware.APIKeyAuthMiddleware(func(c *gin.Context) {
			groupID := int64(3)
			c.Set(string(servermiddleware.ContextKeyAPIKey), &service.APIKey{GroupID: &groupID,
				Group: &service.Group{ID: groupID, Platform: service.PlatformAntigravity, Status: service.StatusActive, Hydrated: true}})
			c.Next()
		}), nil, nil, nil, nil, &config.Config{})
	for _, path := range []string{"/v1/messages", "/v1/responses", "/responses"} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{}`)))
		require.Equal(t, http.StatusBadRequest, w.Code, path)
		require.Contains(t, w.Body.String(), "platform_unsupported", path)
	}
	// The retired dedicated entry stays unregistered.
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/antigravity/v1/messages", strings.NewReader(`{}`)))
	require.Equal(t, http.StatusNotFound, w.Code)
}
