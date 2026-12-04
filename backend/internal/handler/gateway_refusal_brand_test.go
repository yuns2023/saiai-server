package handler

import (
	"net/http"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestHandleFailoverExhaustedCarpoolFullFollowsBrandAndTier(t *testing.T) {
	full := &service.UpstreamFailoverError{StatusCode: http.StatusTooManyRequests, Cause: service.ErrClaudeOAuthCarpoolDevicesFull}
	branded := handlerTestBrand(t, "CCYou.dev", "aitp init")
	askKey := &service.APIKey{ID: 1, Group: &service.Group{MarketPricing: service.MarketPricingAsk}}
	fixedKey := &service.APIKey{ID: 2, Group: &service.Group{MarketPricing: service.MarketPricingFixed}}
	for _, tc := range []struct {
		name  string
		brand service.ClientBrand
		key   *service.APIKey
		want  string
	}{
		{"unbranded ask key keeps original", service.ClientBrand{}, askKey, service.ClaudeOAuthCarpoolDevicesFullAllAccountsMessage},
		{"branded ask key names max price", branded, askKey, branded.CarpoolDevicesFullMessage(true)},
		{"branded fixed key no max price hint", branded, fixedKey, branded.CarpoolDevicesFullMessage(false)},
		{"branded without key no max price hint", branded, nil, branded.CarpoolDevicesFullMessage(false)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, recorder := brandedTestContext(t, http.MethodPost, "/v1/messages", tc.brand)
			if tc.key != nil {
				c.Set(string(middleware.ContextKeyAPIKey), tc.key)
			}
			(&GatewayHandler{}).handleFailoverExhausted(c, full, service.PlatformAnthropic, false)
			require.Equal(t, http.StatusTooManyRequests, recorder.Code)
			require.Equal(t, "rate_limit_error", gjson.Get(recorder.Body.String(), "error.type").String())
			require.Equal(t, tc.want, gjson.Get(recorder.Body.String(), "error.message").String())
		})
	}
	require.Contains(t, branded.CarpoolDevicesFullMessage(true), "max price")
	require.NotContains(t, branded.CarpoolDevicesFullMessage(false), "max price")
}
