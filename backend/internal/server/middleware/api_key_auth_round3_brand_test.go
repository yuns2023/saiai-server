//go:build unit

package middleware

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"unicode"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// Round-3 API key middleware refusals, copied independently: an unbranded
// site keeps them byte for byte.
const (
	baselineAuthInvalidAPIKey       = "Invalid API key"
	baselineAuthAPIKeyDisabled      = "API key is disabled"
	baselineAuthGroupInactive       = "API key group is not active"
	baselineAuthInsufficientBalance = "Insufficient account balance"
)

// Invalid / disabled key, inactive group and an empty balance change only
// their text on a customized site: status, code, body shape and retry
// headers stay.
func TestAPIKeyAuthRound3RefusalsFollowBrand(t *testing.T) {
	gin.SetMode(gin.TestMode)
	branded, err := service.NewClientBrand("CCYou.dev", "aitp init")
	require.NoError(t, err)
	for _, state := range []struct {
		name       string
		notFound   bool
		keyStatus  string
		group      *service.Group
		balance    float64
		wantStatus int
		wantCode   string
		original   string
		branded    string
		noRetry    bool
	}{
		{"invalid key", true, service.StatusActive, nil, 10, http.StatusUnauthorized, "INVALID_API_KEY", baselineAuthInvalidAPIKey, branded.InvalidAPIKeyMessage(), true},
		{"disabled key (user Disable)", false, "inactive", nil, 10, http.StatusUnauthorized, "API_KEY_DISABLED", baselineAuthAPIKeyDisabled, branded.APIKeyDisabledMessage("inactive"), true},
		{"disabled key (internal)", false, service.StatusAPIKeyDisabled, nil, 10, http.StatusUnauthorized, "API_KEY_DISABLED", baselineAuthAPIKeyDisabled, branded.APIKeyDisabledMessage(service.StatusAPIKeyDisabled), true},
		{"inactive group", false, service.StatusActive, &service.Group{ID: 3, Status: service.StatusDisabled}, 10, http.StatusForbidden, "GROUP_INACTIVE", baselineAuthGroupInactive, branded.APIKeyGroupInactiveMessage(), false},
		{"empty balance", false, service.StatusActive, &service.Group{ID: 3, Status: service.StatusActive, Platform: service.PlatformAnthropic}, 0, http.StatusForbidden, "INSUFFICIENT_BALANCE", baselineAuthInsufficientBalance, branded.InsufficientAccountBalanceMessage(baselineAuthInsufficientBalance), true},
	} {
		for _, brand := range []struct {
			name  string
			brand service.ClientBrand
			want  string
		}{
			{"unbranded", service.ClientBrand{}, state.original},
			{"branded", branded, state.branded},
		} {
			t.Run(state.name+"/"+brand.name, func(t *testing.T) {
				user := &service.User{ID: 7, Status: service.StatusActive, Balance: state.balance}
				key := &service.APIKey{ID: 100, Key: "TEST_ONLY", UserID: user.ID, User: user, Status: state.keyStatus, Group: state.group}
				if state.group != nil {
					key.GroupID = &state.group.ID
				}
				repo := &stubApiKeyRepo{getByKey: func(context.Context, string) (*service.APIKey, error) {
					if state.notFound {
						return nil, service.ErrAPIKeyNotFound
					}
					return key, nil
				}}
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
				require.Equal(t, state.wantStatus, w.Code, w.Body.String())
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
				require.Equal(t, brand.want, message)
				if brand.brand.Customized() {
					require.NotEqual(t, state.original, message)
					for _, r := range message {
						require.False(t, unicode.Is(unicode.Han, r), message)
					}
				}
			})
		}
	}
	require.Contains(t, branded.InvalidAPIKeyMessage(), "run `aitp init`")
	require.Contains(t, branded.APIKeyDisabledMessage("inactive"), "Enable it")
	require.NotContains(t, branded.APIKeyDisabledMessage(service.StatusAPIKeyDisabled), "Enable")
	require.Contains(t, branded.InsufficientAccountBalanceMessage(baselineAuthInsufficientBalance), "Top up page")
}
