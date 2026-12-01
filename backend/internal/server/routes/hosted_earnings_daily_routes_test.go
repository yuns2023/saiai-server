package routes

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/handler"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// The daily owner earnings endpoint is a JWT user route next to the other
// /hosted/earnings routes.
func TestHostedEarningsDailyRouteUsesUserAuth(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	denied := 0
	RegisterUserRoutes(router.Group("/api/v1"), &handler.Handlers{}, servermiddleware.JWTAuthMiddleware(func(c *gin.Context) {
		denied++
		c.AbortWithStatus(http.StatusUnauthorized)
	}), nil)

	handlers := map[string]string{}
	for _, r := range router.Routes() {
		handlers[r.Method+" "+r.Path] = r.Handler
	}
	require.True(t, strings.Contains(handlers["GET /api/v1/hosted/earnings/daily"], "MarketEarningsHandler).Daily"), handlers["GET /api/v1/hosted/earnings/daily"])

	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/hosted/earnings/daily?days=7", nil))
	require.Equal(t, http.StatusUnauthorized, w.Code)
	require.Equal(t, 1, denied)
}
