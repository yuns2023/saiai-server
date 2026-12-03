package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/config"
)

const (
	countTokensGroupRefusal = `{"error":{"message":"count_tokens endpoint is not supported for this group","type":"not_found_error"},"type":"error"}`
	countTokensPathEcho404  = `{"error":{"message":"Cannot POST /wrong-prefix/v1/messages/count_tokens","type":"not_found_error"}}`
	countTokensGeneric404   = `{"error":{"message":"resource not found","type":"not_found_error"}}`
)

func TestIsCountTokensCapabilityRefusal404(t *testing.T) {
	require.True(t, isCountTokensCapabilityRefusal404(http.StatusNotFound, []byte(countTokensGroupRefusal)))
	require.True(t, isCountTokensCapabilityRefusal404(http.StatusNotFound,
		[]byte(`{"error":{"message":"count_tokens endpoint is not supported by upstream","type":"not_found_error"}}`)))
	require.False(t, isCountTokensCapabilityRefusal404(http.StatusNotFound, []byte(countTokensPathEcho404)))
	require.False(t, isCountTokensCapabilityRefusal404(http.StatusNotFound, []byte(countTokensGeneric404)))
	require.False(t, isCountTokensCapabilityRefusal404(http.StatusBadRequest, []byte(countTokensGroupRefusal)))
}

// An upstream gateway that explicitly refuses count_tokens answers 404
// "count_tokens endpoint is not supported ...". The client falls back to a
// local estimate by design, so on both API-key paths the gateway answers 404
// not_found_error, returns nil and skips the Ops error log. A 404 that only
// echoes the request path (misconfigured base_url) keeps Ops visibility.
func TestGatewayService_CountTokensCapabilityRefusalSkipsOps(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, passthrough := range []bool{false, true} {
		for _, tc := range []struct {
			name     string
			body     string
			wantNil  bool
			wantSkip bool
		}{
			{"capability refusal", countTokensGroupRefusal, true, true},
			// Passthrough already turned path-echo 404s into a client 404
			// (pre-existing); neither path may hide them from Ops.
			{"path echo 404", countTokensPathEcho404, passthrough, false},
			{"generic 404", countTokensGeneric404, false, false},
		} {
			name := tc.name
			if passthrough {
				name += " (passthrough)"
			}
			t.Run(name, func(t *testing.T) {
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages/count_tokens", nil)

				body := []byte(`{"model":"claude-sonnet-4-5-20250929","messages":[{"role":"user","content":"hi"}]}`)
				parsed := &ParsedRequest{Body: body, Model: "claude-sonnet-4-5-20250929"}

				upstream := &anthropicHTTPUpstreamRecorder{
					resp: &http.Response{
						StatusCode: http.StatusNotFound,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(tc.body)),
					},
				}
				cfg := &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}
				svc := &GatewayService{
					cfg:                  cfg,
					responseHeaderFilter: compileResponseHeaderFilter(cfg),
					httpUpstream:         upstream,
					rateLimitService:     &RateLimitService{},
				}
				extra := map[string]any{}
				if passthrough {
					extra["anthropic_passthrough"] = true
				}
				account := &Account{
					ID:          9001,
					Name:        "relay",
					Platform:    PlatformAnthropic,
					Type:        AccountTypeAPIKey,
					Concurrency: 1,
					Credentials: map[string]any{"api_key": "sk-relay", "base_url": "https://relay.example.com"},
					Extra:       extra,
					Status:      StatusActive,
					Schedulable: true,
				}

				err := svc.ForwardCountTokens(context.Background(), c, account, parsed)
				require.Equal(t, http.StatusNotFound, rec.Code)
				skip, _ := c.Get(OpsSkipPassthroughKey)

				if tc.wantNil {
					require.NoError(t, err)
					var resp map[string]any
					require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
					errObj, ok := resp["error"].(map[string]any)
					require.True(t, ok)
					require.Equal(t, "not_found_error", errObj["type"])
				} else {
					require.Error(t, err)
				}
				if tc.wantSkip {
					require.Equal(t, true, skip)
				} else {
					require.Nil(t, skip)
				}
			})
		}
	}
}
