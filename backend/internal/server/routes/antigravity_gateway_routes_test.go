//go:build unit

package routes

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/pkg/clientproof"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func setAGYSwitchesForRouteTest(t *testing.T, sw domain.AntigravitySwitches) {
	t.Helper()
	prev := domain.CurrentAntigravitySwitches()
	domain.SetAntigravitySwitches(sw)
	t.Cleanup(func() { domain.SetAntigravitySwitches(prev) })
}

func newAntigravityTestRouter(
	t *testing.T,
	apiKey *service.APIKey,
	sub *service.UserSubscription,
	authCalls *int,
) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	agHandler := handler.NewAntigravityGatewayHandler(nil, nil, nil, &config.Config{})
	h := &handler.Handlers{
		Admin:              &handler.AdminHandlers{},
		Gateway:            &handler.GatewayHandler{},
		OpenAIGateway:      &handler.OpenAIGatewayHandler{},
		AntigravityGateway: agHandler,
	}
	authMW := servermiddleware.APIKeyAuthMiddleware(func(c *gin.Context) {
		if authCalls != nil {
			*authCalls++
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

func TestAntigravityRoutesDisabledReturns404ZeroAuth(t *testing.T) {
	setAGYSwitchesForRouteTest(t, domain.AntigravitySwitches{
		PlatformEnabled:   true,
		SchedulingEnabled: true,
		GatewayEnabled:    false,
	})
	authCalls := 0
	r := newAntigravityTestRouter(t, nil, nil, &authCalls)

	for path := range antigravityEndpointSpecs {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{}`))
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusNotFound, w.Code, path)
		require.Equal(t, 0, authCalls, "auth must not run when gateway switch is off: %s", path)
		require.Contains(t, w.Body.String(), "Antigravity gateway is disabled")
	}
}

func TestAntigravityRoutesExactMatchAndInternalPathsStay404(t *testing.T) {
	setAGYSwitchesForRouteTest(t, domain.AntigravitySwitches{
		PlatformEnabled:   true,
		SchedulingEnabled: true,
		GatewayEnabled:    true,
	})
	authCalls := 0
	r := newAntigravityTestRouter(t, nil, nil, &authCalls)

	nonMatching := []struct {
		method string
		path   string
	}{
		// Internal colon-free sub-engine paths must never be reachable directly.
		{http.MethodPost, "/stream-generate-content"},
		{http.MethodPost, "/load-code-assist"},
		{http.MethodPost, "/fetch-available-models"},
		{http.MethodPost, "/fetch-admin-controls"},
		{http.MethodPost, "/list-experiments"},
		{http.MethodPost, "/retrieve-user-quota-summary"},
		// Non-POST, trailing slash, case mismatch, encoded colon, unknown actions, legacy paths.
		{http.MethodGet, service.AntigravityEndpointStreamGenerateContent},
		{http.MethodPost, service.AntigravityEndpointStreamGenerateContent + "/"},
		{http.MethodPost, "/antigravity/v1internal:StreamGenerateContent"},
		{http.MethodPost, "/antigravity/v1internal%3AstreamGenerateContent"},
		{http.MethodPost, "/antigravity/v1internal:fetchUserInfo"},
		{http.MethodPost, "/antigravity/v1internal:writeTrajectoryAcls"},
		{http.MethodGet, "/antigravity"},
		{http.MethodPost, "/antigravity/v1/messages"},
	}

	for _, tc := range nonMatching {
		before := authCalls
		w := httptest.NewRecorder()
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{}`))
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusNotFound, w.Code, "%s %s", tc.method, tc.path)
		require.Equal(t, before, authCalls, "auth must not run for %s %s", tc.method, tc.path)
		require.NotContains(t, w.Body.String(), "Antigravity gateway is disabled", "must be native router 404: %s %s", tc.method, tc.path)
	}
}

func TestAntigravityRoutesQueryWhitelist(t *testing.T) {
	setAGYSwitchesForRouteTest(t, domain.AntigravitySwitches{
		PlatformEnabled:   true,
		SchedulingEnabled: true,
		GatewayEnabled:    true,
	})
	authCalls := 0
	r := newAntigravityTestRouter(t, nil, nil, &authCalls)

	// Invalid queries rejected with 400 before auth.
	bad := []string{
		service.AntigravityEndpointStreamGenerateContent + "?alt=json",
		service.AntigravityEndpointStreamGenerateContent + "?alt=sse&alt=sse",
		service.AntigravityEndpointStreamGenerateContent + "?alt=sse&foo=bar",
		service.AntigravityEndpointStreamGenerateContent + "?foo=bar",
		service.AntigravityEndpointLoadCodeAssist + "?alt=sse",
		service.AntigravityEndpointFetchAvailableModels + "?x=1",
	}
	for _, target := range bad {
		before := authCalls
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, target, strings.NewReader(`{}`)))
		require.Equal(t, http.StatusBadRequest, w.Code, target)
		require.Equal(t, before, authCalls, "query rejection must happen before auth: %s", target)
	}

	// Valid queries pass through to sub-engine auth chain.
	good := []string{
		service.AntigravityEndpointStreamGenerateContent,
		service.AntigravityEndpointStreamGenerateContent + "?alt=sse",
		service.AntigravityEndpointLoadCodeAssist,
		service.AntigravityEndpointRetrieveUserQuotaSummary,
	}
	for _, target := range good {
		before := authCalls
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, target, strings.NewReader(`{}`)))
		require.Equal(t, before+1, authCalls, "valid route must enter sub-engine auth chain: %s", target)
	}
}

func TestAntigravityRequireGroupEnforcesSelfUseAndSubscription(t *testing.T) {
	setAGYSwitchesForRouteTest(t, domain.AntigravitySwitches{
		PlatformEnabled:   true,
		SchedulingEnabled: true,
		GatewayEnabled:    true,
	})
	gid := int64(5)
	origGID := int64(99)
	user := &service.User{ID: 7}

	// Non-antigravity, inactive, smart-switched, missing-sub all get 403.
	rejected := []struct {
		name string
		key  *service.APIKey
		sub  *service.UserSubscription
	}{
		{"anthropic group", &service.APIKey{ID: 1, User: user, GroupID: &gid, Group: &service.Group{ID: gid, Platform: service.PlatformAnthropic, Status: service.StatusActive, Hydrated: true}}, nil},
		{"ungrouped key", &service.APIKey{ID: 1, User: user}, nil},
		{"inactive group", &service.APIKey{ID: 1, User: user, GroupID: &gid, Group: &service.Group{ID: gid, Platform: service.PlatformAntigravity, Status: service.StatusDisabled, Hydrated: true}}, nil},
		{"smart switched", &service.APIKey{ID: 1, User: user, GroupID: &gid, SmartSwitchOriginalGroupID: &origGID, Group: &service.Group{ID: gid, Platform: service.PlatformAntigravity, Status: service.StatusActive, Hydrated: true}}, nil},
		{"subscription missing", &service.APIKey{ID: 1, User: user, GroupID: &gid, Group: &service.Group{ID: gid, Platform: service.PlatformAntigravity, Status: service.StatusActive, SubscriptionType: service.SubscriptionTypeSubscription, Hydrated: true}}, nil},
		{"subscription mismatch", &service.APIKey{ID: 1, User: user, GroupID: &gid, Group: &service.Group{ID: gid, Platform: service.PlatformAntigravity, Status: service.StatusActive, SubscriptionType: service.SubscriptionTypeSubscription, Hydrated: true}}, &service.UserSubscription{ID: 1, UserID: 999, GroupID: gid}},
	}
	for _, tc := range rejected {
		t.Run(tc.name, func(t *testing.T) {
			r := newAntigravityTestRouter(t, tc.key, tc.sub, nil)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, service.AntigravityEndpointLoadCodeAssist, strings.NewReader(`{}`)))
			require.Equal(t, http.StatusForbidden, w.Code)
		})
	}

	// Valid self-use and hosted Antigravity groups pass requireAntigravityGroup and reach handler
	// (which reports 404 "Antigravity gateway is disabled" only because nil gatewayService is passed here).
	validSub := &service.UserSubscription{ID: 3, UserID: user.ID, GroupID: gid}
	for _, tc := range []struct {
		name string
		key  *service.APIKey
		sub  *service.UserSubscription
	}{
		{
			"subscription group",
			&service.APIKey{
				ID: 1, User: user, GroupID: &gid,
				Group: &service.Group{ID: gid, Platform: service.PlatformAntigravity, Status: service.StatusActive, SubscriptionType: service.SubscriptionTypeSubscription, Hydrated: true},
			},
			validSub,
		},
		{
			"hosted usage group",
			&service.APIKey{
				ID: 1, User: user, GroupID: &gid,
				Group: &service.Group{ID: gid, Platform: service.PlatformAntigravity, Status: service.StatusActive, IsExclusive: true, SubscriptionType: service.SubscriptionTypeStandard, HostedUsageEnabled: true, Hydrated: true},
			},
			nil,
		},
		{
			"market tier group",
			&service.APIKey{
				ID: 1, User: user, GroupID: &gid,
				Group: &service.Group{ID: gid, Platform: service.PlatformAntigravity, Status: service.StatusActive, SubscriptionType: service.SubscriptionTypeStandard, MarketTier: true, RateMultiplier: 1, Hydrated: true},
			},
			nil,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newAntigravityTestRouter(t, tc.key, tc.sub, nil)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, service.AntigravityEndpointLoadCodeAssist, strings.NewReader(`{}`)))
			require.NotEqual(t, http.StatusForbidden, w.Code)
			require.NotEqual(t, http.StatusUnauthorized, w.Code)
		})
	}
}

func TestInboundEndpointMiddlewarePreservesExternalAntigravityPath(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	var captured string
	r.Use(handler.InboundEndpointMiddleware())
	r.POST("/stream-generate-content", func(c *gin.Context) {
		captured = handler.GetInboundEndpoint(c)
		c.Status(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodPost, "/stream-generate-content", nil)
	req = req.WithContext(handler.WithRawInboundEndpoint(req.Context(), service.AntigravityEndpointStreamGenerateContent))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, service.AntigravityEndpointStreamGenerateContent, captured)
}

func TestAntigravitySimpleModeSubscriptionGroupReturns403(t *testing.T) {
	setAGYSwitchesForRouteTest(t, domain.AntigravitySwitches{
		PlatformEnabled:   true,
		SchedulingEnabled: true,
		GatewayEnabled:    true,
	})
	gin.SetMode(gin.TestMode)
	gid := int64(5)
	user := &service.User{ID: 7}
	r := gin.New()
	agHandler := handler.NewAntigravityGatewayHandler(nil, nil, nil, &config.Config{RunMode: config.RunModeSimple})
	h := &handler.Handlers{
		Admin:              &handler.AdminHandlers{},
		Gateway:            &handler.GatewayHandler{},
		OpenAIGateway:      &handler.OpenAIGatewayHandler{},
		AntigravityGateway: agHandler,
	}
	authMW := servermiddleware.APIKeyAuthMiddleware(func(c *gin.Context) {
		c.Set(string(servermiddleware.ContextKeyAPIKey), &service.APIKey{
			ID: 1, User: user, GroupID: &gid,
			Group: &service.Group{
				ID: gid, Platform: service.PlatformAntigravity,
				Status:           service.StatusActive,
				SubscriptionType: service.SubscriptionTypeSubscription,
				Hydrated:         true,
			},
		})
		c.Next()
	})
	RegisterGatewayRoutes(r, h, authMW, nil, nil, nil, nil, &config.Config{RunMode: config.RunModeSimple})

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, service.AntigravityEndpointLoadCodeAssist, strings.NewReader(`{}`)))
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Contains(t, w.Body.String(), "subscription_error")
}

func TestAntigravityEndToEndMainAndSubEngineStream(t *testing.T) {
	setAGYSwitchesForRouteTest(t, domain.AntigravitySwitches{
		PlatformEnabled:   true,
		SchedulingEnabled: true,
		GatewayEnabled:    true,
	})
	gin.SetMode(gin.TestMode)
	gid := int64(5)
	user := &service.User{ID: 7}
	agHandler := handler.NewAntigravityGatewayHandler(nil, nil, nil, &config.Config{})
	h := &handler.Handlers{
		Admin:              &handler.AdminHandlers{},
		Gateway:            &handler.GatewayHandler{},
		OpenAIGateway:      &handler.OpenAIGatewayHandler{},
		AntigravityGateway: agHandler,
	}
	r := gin.New()
	var seenInbound string
	authMW := servermiddleware.APIKeyAuthMiddleware(func(c *gin.Context) {
		seenInbound = handler.GetInboundEndpoint(c)
		c.Set(string(servermiddleware.ContextKeyAPIKey), &service.APIKey{
			ID: 1, User: user, GroupID: &gid,
			Group: &service.Group{ID: gid, Platform: service.PlatformAntigravity, Status: service.StatusActive, Hydrated: true},
		})
		c.Next()
	})
	RegisterGatewayRoutes(r, h, authMW, nil, nil, nil, nil, &config.Config{})
	srv := httptest.NewServer(r)
	defer srv.Close()

	resp, err := http.Post(srv.URL+service.AntigravityEndpointStreamGenerateContent+"?alt=sse", "application/json", strings.NewReader(`{"model":"gemini-2.5-pro"}`))
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, service.AntigravityEndpointStreamGenerateContent, seenInbound)
	// GatewayService is nil in route test, so handler returns 404 after full middleware chain ran.
	require.Equal(t, http.StatusNotFound, resp.StatusCode)
}

type clientProofVerifierSpy struct {
	called bool
	req    service.ClientProofRequest
}

func (s *clientProofVerifierSpy) VerifyProof(_ context.Context, req service.ClientProofRequest) clientproof.Status {
	s.called = true
	s.req = req
	return clientproof.StatusValid
}

func TestAntigravityRoutesClientProofTargetAndHeaderStrip(t *testing.T) {
	setAGYSwitchesForRouteTest(t, domain.AntigravitySwitches{
		PlatformEnabled:   true,
		SchedulingEnabled: true,
		GatewayEnabled:    true,
	})
	gin.SetMode(gin.TestMode)
	gid := int64(5)
	user := &service.User{ID: 7}
	spy := &clientProofVerifierSpy{}
	agHandler := handler.NewAntigravityGatewayHandler(nil, nil, nil, &config.Config{})

	var proofHeaderAtHandler []string
	var internalPathAtHandler string
	var inboundEndpointAtHandler string

	authMW := servermiddleware.APIKeyAuthMiddleware(func(c *gin.Context) {
		c.Set(string(servermiddleware.ContextKeyAPIKey), &service.APIKey{
			ID: 1, UserID: user.ID, User: user, GroupID: &gid,
			Group: &service.Group{ID: gid, Platform: service.PlatformAntigravity, Status: service.StatusActive, Hydrated: true},
		})
		c.Next()
	})
	inspectMW := func(c *gin.Context) {
		proofHeaderAtHandler = append([]string(nil), c.Request.Header.Values(clientproof.HeaderName)...)
		internalPathAtHandler = c.Request.URL.Path
		inboundEndpointAtHandler = handler.GetInboundEndpoint(c)
		c.Next()
	}

	sub := buildAntigravitySubEngine(
		agHandler,
		servermiddleware.ClientRequestID(),
		func(c *gin.Context) { c.Next() },
		handler.InboundEndpointMiddleware(),
		authMW,
		servermiddleware.ClientProof(spy),
	)
	r := gin.New()
	r.Use(antigravityExactDispatchMiddleware(agHandler, sub))

	target := service.AntigravityEndpointStreamGenerateContent + "?alt=sse"
	req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(`{"model":"gemini-2.5-pro"}`))
	req.Header.Set("Authorization", "Bearer TEST_ONLY_AGY_KEY")
	req.Header.Set(clientproof.HeaderName, "v1.MOCK_PROOF")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.True(t, spy.called, "ClientProof verifier must be called on /antigravity/* route")
	require.Equal(t, http.MethodPost, spy.req.Method)
	require.Equal(t, target, spy.req.Target, "must verify exact external target, not rewritten internal path")
	require.Equal(t, "TEST_ONLY_AGY_KEY", spy.req.APIKey)
	require.Equal(t, "v1.MOCK_PROOF", spy.req.Header)
	require.Equal(t, "", spy.req.Surface, "private rewritten path yields empty surface")
	require.Equal(t, user.ID, spy.req.UserID)

	// Also confirm ClientProof strips X-Saiai-Client-Proof before the handler runs.
	spy2 := &clientProofVerifierSpy{}
	probeSub := gin.New()
	probeSub.Use(servermiddleware.ClientRequestID())
	probeSub.Use(handler.InboundEndpointMiddleware())
	probeSub.Use(gin.HandlerFunc(authMW))
	probeSub.Use(servermiddleware.ClientProof(spy2))
	probeSub.Use(requireAntigravityGroup)
	probeSub.Use(inspectMW)
	probeSub.POST("/stream-generate-content", agHandler.StreamGenerateContent)
	r2 := gin.New()
	r2.Use(antigravityExactDispatchMiddleware(agHandler, probeSub))
	req2 := httptest.NewRequest(http.MethodPost, target, strings.NewReader(`{"model":"gemini-2.5-pro"}`))
	req2.Header.Set("Authorization", "Bearer TEST_ONLY_AGY_KEY")
	req2.Header.Set(clientproof.HeaderName, "v1.MOCK_PROOF")
	w2 := httptest.NewRecorder()
	r2.ServeHTTP(w2, req2)

	require.True(t, spy2.called)
	require.Empty(t, proofHeaderAtHandler, "X-Saiai-Client-Proof must be stripped before reaching handler")
	require.Equal(t, "/stream-generate-content", internalPathAtHandler)
	require.Equal(t, service.AntigravityEndpointStreamGenerateContent, inboundEndpointAtHandler)
}
