package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestLocalIPRateLimiterPerIPWindow(t *testing.T) {
	now := time.Date(2026, 12, 5, 7, 0, 0, 0, time.UTC)
	l := NewLocalIPRateLimiter(2, time.Minute)
	l.now = func() time.Time { return now }
	require.True(t, l.Allow("1.1.1.1"))
	require.True(t, l.Allow("1.1.1.1"))
	require.False(t, l.Allow("1.1.1.1"))
	require.True(t, l.Allow("2.2.2.2"), "per IP")
	now = now.Add(time.Minute)
	require.True(t, l.Allow("1.1.1.1"), "new window")
}

func TestLocalIPRateLimiterMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)
	l := NewLocalIPRateLimiter(1, time.Minute)
	r := gin.New()
	r.GET("/s", l.Middleware(), func(c *gin.Context) { c.Status(http.StatusOK) })
	do := func() int {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/s", nil)
		req.RemoteAddr = "9.9.9.9:1234"
		r.ServeHTTP(w, req)
		return w.Code
	}
	require.Equal(t, http.StatusOK, do())
	require.Equal(t, http.StatusTooManyRequests, do())
}
