//go:build unit

package handler

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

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

func TestGrokGatewayHandler_MaxBytesErrorReturns413(t *testing.T) {
	gin.SetMode(gin.TestMode)
	setGrokSwitchesForHandlerTest(t, domain.GrokSwitches{
		PlatformEnabled:   true,
		SchedulingEnabled: true,
		GatewayEnabled:    true,
	})

	gid := int64(10)
	const limit = 64
	gwSvc := service.NewGrokGatewayService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, &config.Config{})
	h := NewGrokGatewayHandler(gwSvc, nil, nil, &config.Config{
		Gateway: config.GatewayConfig{MaxBodySize: limit},
	})

	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, limit)
		c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
			ID: 1, UserID: 7, User: &service.User{ID: 7, Status: service.StatusActive},
			GroupID: &gid,
			Group:   &service.Group{ID: gid, Platform: service.PlatformGrok, Status: service.StatusActive, Hydrated: true},
		})
		c.Next()
	})
	r.POST(grok.EndpointPathResponses, h.Responses)

	// Identity body hitting http.MaxBytesReader -> 413 (not 400).
	w1 := httptest.NewRecorder()
	req1 := httptest.NewRequest(http.MethodPost, grok.EndpointPathResponses, strings.NewReader(strings.Repeat("x", limit+10)))
	r.ServeHTTP(w1, req1)
	require.Equal(t, http.StatusRequestEntityTooLarge, w1.Code)
	require.Contains(t, w1.Body.String(), "request_too_large")

	// Gzipped body whose wire size exceeds http.MaxBytesReader -> 413 (not 400).
	var gzBuf bytes.Buffer
	gw := gzip.NewWriter(&gzBuf)
	_, err := gw.Write([]byte(`{"model":"grok-4.7","payload":"` + strings.Repeat("abcdefghij0123456789", 20) + `"}`))
	require.NoError(t, err)
	require.NoError(t, gw.Close())
	require.Greater(t, gzBuf.Len(), limit)

	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, grok.EndpointPathResponses, bytes.NewReader(gzBuf.Bytes()))
	req2.Header.Set("Content-Encoding", "gzip")
	r.ServeHTTP(w2, req2)
	require.Equal(t, http.StatusRequestEntityTooLarge, w2.Code)
	require.Contains(t, w2.Body.String(), "request_too_large")
}

func TestReadGrokRequestBody_ReturnsDistinctWireAndDecodedBytesForGzip(t *testing.T) {
	plain := []byte(`{"model":"grok-4.7","input":"` + strings.Repeat("hello world ", 30) + `"}`)
	var gzBuf bytes.Buffer
	gw := gzip.NewWriter(&gzBuf)
	_, err := gw.Write(plain)
	require.NoError(t, err)
	require.NoError(t, gw.Close())
	require.NotEqual(t, gzBuf.Len(), len(plain))

	req := httptest.NewRequest(http.MethodPost, grok.EndpointPathResponses, io.NopCloser(bytes.NewReader(gzBuf.Bytes())))
	req.Header.Set("Content-Encoding", "gzip")

	decoded, wireBytes, err := readGrokRequestBody(req, 1<<20)
	require.NoError(t, err)
	require.Equal(t, plain, decoded)
	require.Equal(t, int64(gzBuf.Len()), wireBytes)
	require.NotEqual(t, wireBytes, int64(len(decoded)))
}

type deadlineTrackingResponseWriter struct {
	*httptest.ResponseRecorder
	readDeadline  time.Time
	writeDeadline time.Time
	readCalled    bool
	writeCalled   bool
}

func (w *deadlineTrackingResponseWriter) SetReadDeadline(dl time.Time) error {
	w.readCalled = true
	w.readDeadline = dl
	return nil
}

func (w *deadlineTrackingResponseWriter) SetWriteDeadline(dl time.Time) error {
	w.writeCalled = true
	w.writeDeadline = dl
	return nil
}

func TestOpsCaptureWriter_UnwrapPropagatesResponseControllerDeadlines(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(OpsErrorLoggerMiddleware(nil))

	wantRead := time.Now().UTC().Add(5 * time.Second).Truncate(time.Second)
	wantWrite := time.Now().UTC().Add(10 * time.Second).Truncate(time.Second)

	var readErr, writeErr error
	r.POST(grok.EndpointPathResponses, func(c *gin.Context) {
		rc := http.NewResponseController(c.Writer)
		readErr = rc.SetReadDeadline(wantRead)
		writeErr = rc.SetWriteDeadline(wantWrite)
		c.Status(http.StatusOK)
	})

	dw := &deadlineTrackingResponseWriter{ResponseRecorder: httptest.NewRecorder()}
	r.ServeHTTP(dw, httptest.NewRequest(http.MethodPost, grok.EndpointPathResponses, nil))

	require.NoError(t, readErr, "SetReadDeadline must unwrap through opsCaptureWriter")
	require.NoError(t, writeErr, "SetWriteDeadline must unwrap through opsCaptureWriter")
	require.True(t, dw.readCalled)
	require.True(t, dw.writeCalled)
	require.Equal(t, wantRead, dw.readDeadline)
	require.Equal(t, wantWrite, dw.writeDeadline)
}
