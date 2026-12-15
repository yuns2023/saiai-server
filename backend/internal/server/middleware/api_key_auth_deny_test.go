package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// Both auth middlewares must write the account-admission identity (trust,
// user, Key, account deny sets) before any early return, so every gateway
// path enforces the admin account deny lists.
func TestAPIKeyAuthMiddlewaresInjectAccountDenyIdentity(t *testing.T) {
	gin.SetMode(gin.TestMode)
	user := &service.User{ID: 31, Role: service.RoleUser, Status: service.StatusActive, Balance: 10, Concurrency: 3, IsTrusted: true}
	apiKey := &service.APIKey{ID: 301, UserID: user.ID, Key: "deny-identity", Status: service.StatusActive, User: user,
		AccountDenyLoaded: true, UserDeniedAccountIDs: []int64{7}, KeyDeniedAccountIDs: []int64{5}}
	repo := fakeAPIKeyRepo{
		getByKey: func(ctx context.Context, key string) (*service.APIKey, error) {
			if key != apiKey.Key {
				return nil, service.ErrAPIKeyNotFound
			}
			clone := *apiKey
			return &clone, nil
		},
		updateLastUsed: func(context.Context, int64, time.Time) error { return nil },
	}
	cfg := &config.Config{RunMode: config.RunModeSimple}
	for name, mw := range map[string]gin.HandlerFunc{
		"google":   APIKeyAuthWithSubscriptionGoogle(newTestAPIKeyService(repo), nil, cfg),
		"standard": apiKeyAuthWithSubscription(newTestAPIKeyService(repo), nil, nil, cfg),
	} {
		t.Run(name, func(t *testing.T) {
			var seen context.Context
			r := gin.New()
			r.Use(mw)
			r.GET("/v1beta/test", func(c *gin.Context) {
				seen = c.Request.Context()
				c.Status(http.StatusOK)
			})
			req := httptest.NewRequest(http.MethodGet, "/v1beta/test", nil)
			req.Header.Set("x-goog-api-key", apiKey.Key)
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			require.Equal(t, http.StatusOK, rec.Code)
			require.NotNil(t, seen)
			require.True(t, service.IsTrustedUser(seen))
			require.Equal(t, service.AccountDenyReasonAPIKey, service.AccountDenyReason(seen, 5))
			require.Equal(t, service.AccountDenyReasonUser, service.AccountDenyReason(seen, 7))
			require.False(t, service.AccountDeniedForRequest(seen, 6))
		})
	}
}
