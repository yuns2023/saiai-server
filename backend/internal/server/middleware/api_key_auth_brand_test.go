//go:build unit

package middleware

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
	"unicode"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// Original API key refusal texts of the Claude Code routes, copied
// independently: an unbranded site keeps them byte for byte.
const (
	baselineAuthAPIKeyExpired        = "API key 已过期"
	baselineAuthAPIKeyQuotaExhausted = "API key 额度已用完"
	baselineSmartSwitchAPIKeyExpired = "API key has expired"
)

// The API key expiry and spending-cap refusals change only their text on a
// customized site: status, code, body shape and retry headers stay.
func TestAPIKeyAuthExpiryAndQuotaFollowBrand(t *testing.T) {
	gin.SetMode(gin.TestMode)
	branded, err := service.NewClientBrand("CCYou.dev", "aitp init")
	require.NoError(t, err)
	past := time.Now().Add(-time.Hour)
	for _, state := range []struct {
		name        string
		status      string
		quota, used float64
		expiresAt   *time.Time
		wantStatus  int
		wantCode    string
		original    string
		noRetry     bool
		smart       bool
	}{
		{"expired persisted", service.StatusAPIKeyExpired, 0, 0, nil, http.StatusForbidden, "API_KEY_EXPIRED", baselineAuthAPIKeyExpired, false, false},
		{"expired runtime", service.StatusActive, 0, 0, &past, http.StatusForbidden, "API_KEY_EXPIRED", baselineAuthAPIKeyExpired, false, false},
		{"quota persisted", service.StatusAPIKeyQuotaExhausted, 0, 0, nil, http.StatusTooManyRequests, "API_KEY_QUOTA_EXHAUSTED", baselineAuthAPIKeyQuotaExhausted, true, false},
		{"quota runtime", service.StatusActive, 10, 10, nil, http.StatusTooManyRequests, "API_KEY_QUOTA_EXHAUSTED", baselineAuthAPIKeyQuotaExhausted, true, false},
		// A smart switching key is refused before the group selection.
		{"smart switch expired persisted", service.StatusAPIKeyExpired, 0, 0, nil, http.StatusForbidden, "API_KEY_EXPIRED", baselineSmartSwitchAPIKeyExpired, false, true},
		{"smart switch expired runtime", service.StatusActive, 0, 0, &past, http.StatusForbidden, "API_KEY_EXPIRED", baselineSmartSwitchAPIKeyExpired, false, true},
		{"smart switch quota", service.StatusAPIKeyQuotaExhausted, 0, 0, nil, http.StatusTooManyRequests, "API_KEY_QUOTA_EXHAUSTED", baselineAuthAPIKeyQuotaExhausted, true, true},
	} {
		for _, brand := range []struct {
			name  string
			brand service.ClientBrand
			want  string
		}{
			{"unbranded", service.ClientBrand{}, state.original},
			{"branded", branded, ""},
		} {
			t.Run(state.name+"/"+brand.name, func(t *testing.T) {
				user := &service.User{ID: 7, Status: service.StatusActive, Balance: 10}
				key := &service.APIKey{ID: 100, Key: "TEST_ONLY", UserID: user.ID, User: user,
					Status: state.status, Quota: state.quota, QuotaUsed: state.used, ExpiresAt: state.expiresAt}
				if state.smart {
					key.SmartSwitch = &domain.KeySmartSwitchPolicy{Enabled: true, GroupIDs: []int64{1, 2}, PaygConfirmed: true}
				}
				repo := &stubApiKeyRepo{getByKey: func(context.Context, string) (*service.APIKey, error) { return key, nil }}
				cfg := &config.Config{RunMode: config.RunModeStandard}
				auth := apiKeyAuthWithSubscription(service.NewAPIKeyService(repo, nil, nil, nil, nil, nil, cfg), nil, nil, cfg)
				router := gin.New()
				router.Use(func(c *gin.Context) {
					if brand.brand.Customized() {
						c.Request = c.Request.WithContext(service.WithClientBrand(c.Request.Context(), brand.brand))
					}
				})
				reached := false
				router.POST("/v1/messages", auth, func(c *gin.Context) { reached = true })
				w := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
				req.Header.Set("Authorization", "Bearer TEST_ONLY")
				router.ServeHTTP(w, req)

				require.False(t, reached)
				require.Equal(t, state.wantStatus, w.Code)
				require.Empty(t, w.Header().Get("Retry-After"))
				if state.noRetry {
					require.Equal(t, "false", w.Header().Get("x-should-retry"))
				} else {
					require.Empty(t, w.Header().Get("x-should-retry"))
				}
				var body map[string]any
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
				require.Len(t, body, 2, "body shape stays {code, message}")
				require.Equal(t, state.wantCode, body["code"])
				message, ok := body["message"].(string)
				require.True(t, ok)
				if brand.want != "" {
					require.Equal(t, brand.want, message)
					return
				}
				if state.wantCode == "API_KEY_EXPIRED" {
					require.Equal(t, branded.APIKeyExpiredMessage(state.original), message)
				} else {
					require.Equal(t, branded.APIKeyQuotaExhaustedMessage(state.original), message)
				}
				require.Contains(t, message, "API keys page")
				for _, r := range message {
					require.False(t, unicode.Is(unicode.Han, r), message)
				}
			})
		}
	}
}
