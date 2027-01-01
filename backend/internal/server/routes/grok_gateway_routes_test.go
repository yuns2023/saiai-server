//go:build unit

package routes

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/pkg/grok"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func setGrokSwitchesForRouteTest(t *testing.T, sw domain.GrokSwitches) {
	t.Helper()
	prev := domain.CurrentGrokSwitches()
	domain.SetGrokSwitches(sw)
	t.Cleanup(func() { domain.SetGrokSwitches(prev) })
}

func newGrokTestRouter(
	t *testing.T,
	apiKey *service.APIKey,
	sub *service.UserSubscription,
	authCalls *int,
	seenInbound *string,
) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	grokHandler := handler.NewGrokGatewayHandler(nil, nil, nil, &config.Config{})
	h := &handler.Handlers{
		Admin:         &handler.AdminHandlers{},
		Gateway:       &handler.GatewayHandler{},
		OpenAIGateway: &handler.OpenAIGatewayHandler{},
		GrokGateway:   grokHandler,
	}
	authMW := servermiddleware.APIKeyAuthMiddleware(func(c *gin.Context) {
		if authCalls != nil {
			*authCalls++
		}
		if seenInbound != nil {
			*seenInbound = handler.GetInboundEndpoint(c)
		}
		if apiKey != nil {
			c.Set(string(servermiddleware.ContextKeyAPIKey), apiKey)
		}
		if sub != nil {
			c.Set(string(servermiddleware.ContextKeySubscription), sub)
		}
		c.Next()
	})
	RegisterGatewayRoutes(r, h, authMW, nil, nil, nil, nil, &config.Config{})
	return r
}

func TestGrokRoutesDisabledReturns404BeforeAuth(t *testing.T) {
	setGrokSwitchesForRouteTest(t, domain.GrokSwitches{
		PlatformEnabled:   true,
		SchedulingEnabled: true,
		GatewayEnabled:    false,
	})
	authCalls := 0
	r := newGrokTestRouter(t, nil, nil, &authCalls, nil)

	endpoints := []struct {
		method string
		path   string
	}{
		{http.MethodPost, grok.EndpointPathResponses},
		{http.MethodPost, grok.EndpointPathChatCompletions},
		{http.MethodPost, grok.EndpointPathMessages},
		{http.MethodGet, grok.EndpointPathSettings},
		{http.MethodGet, grok.EndpointPathModels},
		{http.MethodGet, grok.EndpointPathModelsV2},
		{http.MethodGet, grok.EndpointPathStorageLimits},
	}

	for _, ep := range endpoints {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(ep.method, ep.path, strings.NewReader(`{}`))
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusNotFound, w.Code, "%s %s", ep.method, ep.path)
		require.Equal(t, 0, authCalls, "auth must not run when Grok gateway switch is off: %s %s", ep.method, ep.path)
		require.Contains(t, w.Body.String(), "Grok gateway is disabled")
	}
}

func TestGrokRoutesWrongGroupPlatformReturns400(t *testing.T) {
	setGrokSwitchesForRouteTest(t, domain.GrokSwitches{
		PlatformEnabled:   true,
		SchedulingEnabled: true,
		GatewayEnabled:    true,
	})
	gid := int64(10)
	user := &service.User{ID: 7}

	wrongKeys := []struct {
		name string
		key  *service.APIKey
	}{
		{"ungrouped", &service.APIKey{ID: 1, User: user}},
		{"anthropic group", &service.APIKey{ID: 1, User: user, GroupID: &gid, Group: &service.Group{ID: gid, Platform: service.PlatformAnthropic, Status: service.StatusActive, Hydrated: true}}},
		{"openai group", &service.APIKey{ID: 1, User: user, GroupID: &gid, Group: &service.Group{ID: gid, Platform: service.PlatformOpenAI, Status: service.StatusActive, Hydrated: true}}},
		{"antigravity group", &service.APIKey{ID: 1, User: user, GroupID: &gid, Group: &service.Group{ID: gid, Platform: service.PlatformAntigravity, Status: service.StatusActive, Hydrated: true}}},
	}

	for _, tc := range wrongKeys {
		t.Run(tc.name, func(t *testing.T) {
			r := newGrokTestRouter(t, tc.key, nil, nil, nil)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, grok.EndpointPathResponses, strings.NewReader(`{}`)))
			require.Equal(t, http.StatusBadRequest, w.Code)
			require.Contains(t, w.Body.String(), "This API key group does not belong to the grok platform")
		})
	}
}

func TestGrokRoutesEligibleGroupAndInboundEndpointPreserved(t *testing.T) {
	setGrokSwitchesForRouteTest(t, domain.GrokSwitches{
		PlatformEnabled:   true,
		SchedulingEnabled: true,
		GatewayEnabled:    true,
	})
	gid := int64(10)
	user := &service.User{ID: 7}

	// Inactive / missing subscription grok groups -> 403.
	forbidden := []struct {
		name string
		key  *service.APIKey
		sub  *service.UserSubscription
	}{
		{"inactive group", &service.APIKey{ID: 1, User: user, GroupID: &gid, Group: &service.Group{ID: gid, Platform: service.PlatformGrok, Status: service.StatusDisabled, Hydrated: true}}, nil},
		{"subscription missing", &service.APIKey{ID: 1, User: user, GroupID: &gid, Group: &service.Group{ID: gid, Platform: service.PlatformGrok, Status: service.StatusActive, SubscriptionType: service.SubscriptionTypeSubscription, Hydrated: true}}, nil},
	}
	for _, tc := range forbidden {
		t.Run(tc.name, func(t *testing.T) {
			r := newGrokTestRouter(t, tc.key, tc.sub, nil, nil)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, grok.EndpointPathResponses, strings.NewReader(`{}`)))
			require.Equal(t, http.StatusForbidden, w.Code)
		})
	}

	// Valid standard and hosted grok groups pass requireGrokGroup and preserve /grok/v1/responses inbound endpoint.
	for _, tc := range []struct {
		name string
		key  *service.APIKey
	}{
		{
			"standard group",
			&service.APIKey{
				ID: 1, User: user, GroupID: &gid,
				Group: &service.Group{ID: gid, Platform: service.PlatformGrok, Status: service.StatusActive, Hydrated: true},
			},
		},
		{
			"hosted usage group",
			&service.APIKey{
				ID: 1, User: user, GroupID: &gid,
				Group: &service.Group{ID: gid, Platform: service.PlatformGrok, Status: service.StatusActive, IsExclusive: true, SubscriptionType: service.SubscriptionTypeStandard, HostedUsageEnabled: true, Hydrated: true},
			},
		},
		{
			"market tier group",
			&service.APIKey{
				ID: 1, User: user, GroupID: &gid,
				Group: &service.Group{ID: gid, Platform: service.PlatformGrok, Status: service.StatusActive, SubscriptionType: service.SubscriptionTypeStandard, MarketTier: true, RateMultiplier: 1, Hydrated: true},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var seenInbound string
			r := newGrokTestRouter(t, tc.key, nil, nil, &seenInbound)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, grok.EndpointPathResponses, strings.NewReader(`{}`)))
			require.Equal(t, grok.EndpointPathResponses, seenInbound)
			// Handler has nil gatewayService in route test -> returns 404 after full middleware chain passed.
			require.Equal(t, http.StatusNotFound, w.Code)
		})
	}
}

func TestGrokGroupHittingV1RoutesStillReturns400PlatformUnsupported(t *testing.T) {
	setGrokSwitchesForRouteTest(t, domain.GrokSwitches{
		PlatformEnabled:   true,
		SchedulingEnabled: true,
		GatewayEnabled:    true,
	})
	gid := int64(10)
	grokKey := &service.APIKey{
		ID: 1, User: &service.User{ID: 7}, GroupID: &gid,
		Group: &service.Group{ID: gid, Platform: service.PlatformGrok, Status: service.StatusActive, Hydrated: true},
	}
	r := newGrokTestRouter(t, grokKey, nil, nil, nil)

	for _, path := range []string{"/v1/messages", "/v1/responses"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{}`)))
		require.Equal(t, http.StatusBadRequest, w.Code, path)
		require.Contains(t, w.Body.String(), "platform_unsupported", path)
	}
}
