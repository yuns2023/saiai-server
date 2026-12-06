//go:build unit

package service

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// A pool-mode relay whose upstream (another SAIAI site) answers a 401/403
// with `x-should-retry: false` is not resent on the same account: neither by
// the inner HTTP retry loop nor by the handler's pool retry.

type noRetryHeaderCase struct {
	name    string
	value   *string
	noRetry bool
}

func noRetryHeaderCases() []noRetryHeaderCase {
	s := func(v string) *string { return &v }
	return []noRetryHeaderCase{
		{"false", s("false"), true},
		{"false padded mixed case", s("  FaLsE "), true},
		{"missing", nil, false},
		{"true", s("true"), false},
		{"garbage", s("no"), false},
	}
}

func poolNoRetryResponse(status int, value *string) func() *http.Response {
	return func() *http.Response {
		h := http.Header{"Content-Type": []string{"application/json"}}
		if value != nil {
			h.Set("x-should-retry", *value)
		}
		return &http.Response{
			StatusCode: status,
			Header:     h,
			Body:       io.NopCloser(strings.NewReader(`{"type":"error","error":{"type":"permission_error","message":"Claude Code device limit reached for your account"}}`)),
		}
	}
}

func poolNoRetryAccount(bedrock, innerRetry bool) *Account {
	account := gatewayHTTPRetryAccount()
	if bedrock {
		account.Type = AccountTypeBedrock
		account.Credentials = map[string]any{"auth_mode": "apikey"}
	}
	account.Credentials["pool_mode"] = true
	if innerRetry {
		// Custom error codes without 401/403: the inner HTTP retry loop
		// resends these statuses (shouldRetryUpstreamError).
		account.Credentials["custom_error_codes_enabled"] = true
		account.Credentials["custom_error_codes"] = []any{float64(http.StatusBadRequest)}
	}
	return account
}

type poolPath string

const (
	pathForward     poolPath = "forward"
	pathPassthrough poolPath = "passthrough"
	pathBedrock     poolPath = "bedrock"
)

func runPoolPath(t *testing.T, path poolPath, account *Account, upstream *scriptedGatewayHTTPUpstream) error {
	t.Helper()
	c, _, parsed := gatewayHTTPRetryRequest(t)
	svc := claudeCodeCacheSafeRetryService(upstream)
	switch path {
	case pathForward:
		_, err := svc.Forward(c.Request.Context(), c, account, parsed)
		return err
	case pathPassthrough:
		_, err := svc.forwardAnthropicAPIKeyPassthroughWithInput(c.Request.Context(), c, account, anthropicPassthroughForwardInput{
			Body: parsed.Body, RequestModel: parsed.Model, OriginalModel: parsed.Model, RequestStream: parsed.Stream, StartTime: time.Now(),
		})
		return err
	default:
		resp, err := svc.executeBedrockUpstream(c.Request.Context(), c, account, parsed.Body, "anthropic.claude-test-v1:0", "us-east-1", false, nil, "test-bedrock-key", "")
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		_, err = svc.handleBedrockUpstreamErrors(c.Request.Context(), resp, c, account)
		return err
	}
}

// Without an inner retry layer: the handler-level pool retry flag.
func TestPoolModeNoRetryHeader_HandlerRetryFlag(t *testing.T) {
	for _, path := range []poolPath{pathForward, pathPassthrough, pathBedrock} {
		for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
			for _, tc := range noRetryHeaderCases() {
				t.Run(string(path)+"/"+http.StatusText(status)+"/"+tc.name, func(t *testing.T) {
					upstream := &scriptedGatewayHTTPUpstream{results: []scriptedGatewayHTTPResult{{response: poolNoRetryResponse(status, tc.value)}}}
					err := runPoolPath(t, path, poolNoRetryAccount(path == pathBedrock, false), upstream)
					var failoverErr *UpstreamFailoverError
					require.ErrorAs(t, err, &failoverErr)
					require.Equal(t, status, failoverErr.StatusCode)
					require.Equal(t, !tc.noRetry, failoverErr.RetryableOnSameAccount)
					require.Equal(t, tc.noRetry, failoverErr.UpstreamRefusedRetry)
					require.Equal(t, 1, upstream.calls)
				})
			}
		}
	}
}

// With the inner retry layer (custom error codes without 401/403): `false`
// stops the resend at once; the failover to another account stays.
func TestPoolModeNoRetryHeader_InnerRetryLoop(t *testing.T) {
	for _, path := range []poolPath{pathForward, pathPassthrough, pathBedrock} {
		for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
			for _, tc := range noRetryHeaderCases() {
				t.Run(string(path)+"/"+http.StatusText(status)+"/"+tc.name, func(t *testing.T) {
					if !tc.noRetry && path != pathBedrock {
						// Existing behavior: up to maxRetryAttempts sends
						// with backoff (~4.5 s each); run concurrently.
						t.Parallel()
					}
					upstream := &scriptedGatewayHTTPUpstream{results: []scriptedGatewayHTTPResult{{response: poolNoRetryResponse(status, tc.value)}}}
					err := runPoolPath(t, path, poolNoRetryAccount(path == pathBedrock, true), upstream)
					var failoverErr *UpstreamFailoverError
					require.ErrorAs(t, err, &failoverErr, "cross-account failover kept")
					require.Equal(t, status, failoverErr.StatusCode)
					require.Equal(t, !tc.noRetry, failoverErr.RetryableOnSameAccount)
					require.Equal(t, tc.noRetry, failoverErr.UpstreamRefusedRetry)
					if tc.noRetry || path == pathBedrock {
						// Bedrock: custom error codes are API-key only, so
						// 401/403 never reach its inner retry layer (the
						// veto there only guards against that changing).
						require.Equal(t, 1, upstream.calls)
					} else {
						require.Equal(t, maxRetryAttempts, upstream.calls)
					}
				})
			}
		}
	}
}

// The veto is pool-mode only and only for 401/403.
func TestPoolModeNoRetryHeader_Scope(t *testing.T) {
	no := "false"
	nonPool := gatewayHTTPRetryAccount()
	require.False(t, poolModeUpstreamVetoesSameAccountRetry(nonPool, poolNoRetryResponse(http.StatusForbidden, &no)()))
	pool := poolNoRetryAccount(false, false)
	for _, status := range []int{http.StatusBadRequest, http.StatusTooManyRequests, http.StatusInternalServerError} {
		require.False(t, upstreamSaysNoRetry(poolNoRetryResponse(status, &no)()), status)
	}
	require.True(t, poolModeUpstreamVetoesSameAccountRetry(pool, poolNoRetryResponse(http.StatusUnauthorized, &no)()))
	require.False(t, upstreamSaysNoRetry(nil))
	// 429 stays a non-replayed status regardless of the header.
	require.False(t, gatewayPoolModeRetryableOnSameAccount(pool, poolNoRetryResponse(http.StatusTooManyRequests, nil)()))
	require.True(t, gatewayPoolModeRetryableOnSameAccount(pool, poolNoRetryResponse(http.StatusForbidden, nil)()))
}
