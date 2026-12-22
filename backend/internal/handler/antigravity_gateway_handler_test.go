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
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestAntigravityGatewayHandlerValidationErrors(t *testing.T) {
	prev := domain.CurrentAntigravitySwitches()
	domain.SetAntigravitySwitches(domain.AntigravitySwitches{
		PlatformEnabled:   true,
		SchedulingEnabled: true,
		GatewayEnabled:    true,
	})
	t.Cleanup(func() { domain.SetAntigravitySwitches(prev) })

	gin.SetMode(gin.TestMode)
	gid := int64(5)
	gwSvc := service.NewAntigravityGatewayService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, &config.Config{})
	h := NewAntigravityGatewayHandler(gwSvc, nil, nil, &config.Config{
		Gateway: config.GatewayConfig{MaxBodySize: 1024},
	})

	newRouter := func(fn gin.HandlerFunc) *gin.Engine {
		r := gin.New()
		r.Use(func(c *gin.Context) {
			c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
				ID: 1, User: &service.User{ID: 2}, GroupID: &gid,
				Group: &service.Group{ID: gid, Platform: service.PlatformAntigravity, Status: service.StatusActive, Hydrated: true},
			})
			c.Next()
		})
		r.POST("/test", fn)
		return r
	}

	r := newRouter(h.StreamGenerateContent)

	// Unsupported zstd encoding -> 415.
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/test", strings.NewReader(`{"model":"m"}`))
	req.Header.Set("Content-Encoding", "zstd")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusUnsupportedMediaType, w.Code)

	// Connection: content-encoding -> 400.
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/test", strings.NewReader(`{"model":"m"}`))
	req.Header.Set("Content-Encoding", "gzip")
	req.Header.Set("Connection", "content-encoding")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code)

	// Raw body > MaxBodySize -> 413.
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/test", strings.NewReader(strings.Repeat("a", 1025)))
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusRequestEntityTooLarge, w.Code)

	// Duplicate top-level model key -> 400.
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/test", strings.NewReader(`{"model":"a","Model":"b"}`))
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code)

	// Control plane rejects corrupt gzip with 400.
	rc := newRouter(h.LoadCodeAssist)
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/test", bytes.NewReader([]byte("bad-gzip")))
	req.Header.Set("Content-Encoding", "gzip")
	rc.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code)

	// Control plane accepts valid gzip within limit (reaches service, which returns 503 with nil schedulerSnapshot).
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	_, _ = gw.Write([]byte(`{}`))
	_ = gw.Close()
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/test", bytes.NewReader(buf.Bytes()))
	req.Header.Set("Content-Encoding", "gzip")
	rc.ServeHTTP(w, req)
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
}
