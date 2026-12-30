//go:build unit

package handler

import (
	"bytes"
	"compress/gzip"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/grok"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func setGrokSwitchesForHandlerTest(t *testing.T, sw domain.GrokSwitches) {
	t.Helper()
	prev := domain.CurrentGrokSwitches()
	domain.SetGrokSwitches(sw)
	t.Cleanup(func() { domain.SetGrokSwitches(prev) })
}

func TestGrokGatewayHandler_DisabledReturns404(t *testing.T) {
	gin.SetMode(gin.TestMode)
	setGrokSwitchesForHandlerTest(t, domain.GrokSwitches{
		PlatformEnabled:   true,
		SchedulingEnabled: true,
		GatewayEnabled:    false,
	})

	h := NewGrokGatewayHandler(nil, nil, nil, &config.Config{})
	r := gin.New()
	r.POST(grok.EndpointPathResponses, h.Responses)
	r.GET(grok.EndpointPathSettings, h.Settings)

	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodPost, grok.EndpointPathResponses},
		{http.MethodGet, grok.EndpointPathSettings},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{}`)))
		require.Equal(t, http.StatusNotFound, w.Code)
		require.Contains(t, w.Body.String(), "Grok gateway is disabled")
	}
}

func TestGrokGatewayHandler_BodyLimitAndEncodingValidation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	setGrokSwitchesForHandlerTest(t, domain.GrokSwitches{
		PlatformEnabled:   true,
		SchedulingEnabled: true,
		GatewayEnabled:    true,
	})

	gid := int64(10)
	// Non-nil gatewayService so handler gets past gate into body parsing.
	gwSvc := service.NewGrokGatewayService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, &config.Config{})
	h := NewGrokGatewayHandler(gwSvc, nil, nil, &config.Config{
		Gateway: config.GatewayConfig{MaxBodySize: 64},
	})

	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
			ID: 1, UserID: 7, User: &service.User{ID: 7, Status: service.StatusActive},
			GroupID: &gid,
			Group:   &service.Group{ID: gid, Platform: service.PlatformGrok, Status: service.StatusActive, Hydrated: true},
		})
		c.Next()
	})
	r.POST(grok.EndpointPathResponses, h.Responses)

	// Oversized body -> 413.
	w1 := httptest.NewRecorder()
	r.ServeHTTP(w1, httptest.NewRequest(http.MethodPost, grok.EndpointPathResponses, strings.NewReader(`{"model":"grok-4.7","input":"this body definitely exceeds sixty-four bytes in total length"}`)))
	require.Equal(t, http.StatusRequestEntityTooLarge, w1.Code)

	// Unsupported Content-Encoding -> 415.
	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, grok.EndpointPathResponses, strings.NewReader(`{}`))
	req2.Header.Set("Content-Encoding", "br")
	r.ServeHTTP(w2, req2)
	require.Equal(t, http.StatusUnsupportedMediaType, w2.Code)

	// Valid small gzip body is decoded cleanly and proceeds to service (which returns 503 due to nil repos).
	var gzBuf bytes.Buffer
	gw := gzip.NewWriter(&gzBuf)
	_, err := gw.Write([]byte(`{"m":"1"}`))
	require.NoError(t, err)
	require.NoError(t, gw.Close())

	w3 := httptest.NewRecorder()
	req3 := httptest.NewRequest(http.MethodPost, grok.EndpointPathResponses, &gzBuf)
	req3.Header.Set("Content-Encoding", "gzip")
	r.ServeHTTP(w3, req3)
	require.Equal(t, http.StatusServiceUnavailable, w3.Code)
}

func TestGrokGatewayHandler_ControlRejectsInactiveUser(t *testing.T) {
	gin.SetMode(gin.TestMode)
	setGrokSwitchesForHandlerTest(t, domain.GrokSwitches{
		PlatformEnabled:   true,
		SchedulingEnabled: true,
		GatewayEnabled:    true,
	})

	gid := int64(10)
	gwSvc := service.NewGrokGatewayService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, &config.Config{})
	h := NewGrokGatewayHandler(gwSvc, nil, nil, &config.Config{})

	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
			ID: 1, UserID: 7, Status: service.StatusActive,
			User:    &service.User{ID: 7, Status: service.StatusDisabled},
			GroupID: &gid,
			Group:   &service.Group{ID: gid, Platform: service.PlatformGrok, Status: service.StatusActive, Hydrated: true},
		})
		c.Next()
	})
	r.GET(grok.EndpointPathModels, h.Models)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, grok.EndpointPathModels, nil))
	require.Equal(t, http.StatusForbidden, w.Code)
}
