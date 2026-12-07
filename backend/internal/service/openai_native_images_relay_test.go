//go:build unit

package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

const nativeImageRelayTestKey = "TEST_ONLY_RELAY_" + "KEY"

func nativeImageRelayTestAccount(baseURL string) *Account {
	return &Account{ID: 15, Name: "MOCK_RELAY", Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Concurrency: 1,
		Credentials: map[string]any{"api_key": nativeImageRelayTestKey, "base_url": baseURL},
		Extra:       map[string]any{"openai_upstream_protocol": OpenAIUpstreamProtocolCodexNativeRelayV1}}
}

func nativeImageRelayTestResponse(status int, header http.Header, body string) *http.Response {
	if header == nil {
		header = http.Header{}
	}
	return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader(body))}
}

func TestNativeCodexImageAccountCapability(t *testing.T) {
	require.True(t, auditOAuthPolicyAccount().IsOpenAICodexNativeImageCapable())
	require.True(t, nativeImageRelayTestAccount("https://gw.example.test").IsOpenAICodexNativeImageCapable())
	compat := nativeImageRelayTestAccount("https://gw.example.test")
	compat.Extra = map[string]any{"openai_upstream_protocol": OpenAIUpstreamProtocolPlatformCompat}
	require.False(t, compat.IsOpenAICodexNativeImageCapable())
	unknown := nativeImageRelayTestAccount("https://gw.example.test")
	unknown.Extra = map[string]any{"openai_upstream_protocol": "codex_native_relay_v2"}
	require.False(t, unknown.IsOpenAICodexNativeImageCapable())
	require.False(t, (&Account{Platform: PlatformAnthropic, Type: AccountTypeOAuth}).IsOpenAICodexNativeImageCapable())
	var nilAccount *Account
	require.False(t, nilAccount.IsOpenAICodexNativeImageCapable())

	req := OpenAIAccountScheduleRequest{RequireCodexNativeImage: true}
	require.True(t, accountMatchesRequiredCapability(auditOAuthPolicyAccount(), req))
	require.True(t, accountMatchesRequiredCapability(nativeImageRelayTestAccount("https://gw.example.test"), req))
	require.False(t, accountMatchesRequiredCapability(compat, req))
	// The OAuth-only filter used by native Chat keeps rejecting relay keys.
	require.False(t, accountMatchesRequiredCapability(nativeImageRelayTestAccount("https://gw.example.test"), OpenAIAccountScheduleRequest{RequiredAccountType: AccountTypeOAuth}))
}

func TestBuildOpenAINativeImageRelayURL(t *testing.T) {
	for base, want := range map[string]string{
		"https://gw.example.test":            "https://gw.example.test/v1/codex/images/generations",
		"https://gw.example.test/":           "https://gw.example.test/v1/codex/images/generations",
		"https://gw.example.test/v1":         "https://gw.example.test/v1/codex/images/generations",
		"https://gw.example.test/v1/":        "https://gw.example.test/v1/codex/images/generations",
		"https://gw.example.test/prefix":     "https://gw.example.test/prefix/v1/codex/images/generations",
		"https://gw.example.test/prefix/v1/": "https://gw.example.test/prefix/v1/codex/images/generations",
	} {
		got, err := buildOpenAINativeImageRelayURL(base, OpenAIImageEndpointGenerations)
		require.NoError(t, err, base)
		require.Equal(t, want, got.String(), base)
	}
	for _, base := range []string{"https://gw.example.test/v1/responses", "https://gw.example.test?x=1", "https://gw.example.test?", "https://gw.example.test#f", "/relative", ""} {
		_, err := buildOpenAINativeImageRelayURL(base, OpenAIImageEndpointGenerations)
		require.Error(t, err, base)
	}
}

func TestNativeCodexImageRelayForwardsVerbatim(t *testing.T) {
	for _, endpoint := range []string{OpenAIImageEndpointGenerations, OpenAIImageEndpointEdits} {
		t.Run(endpoint, func(t *testing.T) {
			svc, _ := attemptBudgetTestService(5)
			c, recorder := auditOAuthPolicyContext("/v1/codex/images/" + endpoint + "?opaque=a%2Fb&opaque=%2B")
			c.Set("api_key", &APIKey{ID: 8})
			c.Request.Header.Set("Content-Type", "application/json")
			c.Request.Header.Set("Content-Encoding", "zstd")
			c.Request.Header.Set("X-Api-Key", "MOCK_INBOUND_API_KEY")
			c.Request.Header.Set(openAIWSTurnStateHeader, "MOCK_TURN_STATE")
			c.Request.Header.Set(openAINativeRelayChainHeader, "previous-hop")
			body := []byte("MOCK_COMPRESSED_WIRE_BYTES")
			responseBody := `{"created":1,"data":[{"b64_json":"TEST_ONLY"}],"usage":{"input_tokens":13,"input_tokens_details":{"text_tokens":5,"image_tokens":8},"output_tokens":21}}`
			upstream := &httpUpstreamSequenceRecorder{responses: []*http.Response{nativeImageRelayTestResponse(200,
				http.Header{"Content-Type": {"application/json"}, "X-Request-Id": {"MOCK_PRIMARY_REQUEST"}, "Set-Cookie": {"MOCK_COOKIE"}}, responseBody)}}
			svc.httpUpstream = upstream
			result, err := svc.ForwardNativeCodexImage(context.Background(), c, nativeImageRelayTestAccount("https://gw.example.test/"), endpoint, body, "gpt-image-2", "auto")
			require.NoError(t, err)
			require.Len(t, upstream.reqs, 1)
			sent := upstream.reqs[0]
			require.Equal(t, "https://gw.example.test/v1/codex/images/"+endpoint, sent.URL.Scheme+"://"+sent.URL.Host+sent.URL.Path)
			require.Equal(t, "opaque=a%2Fb&opaque=%2B", sent.URL.RawQuery)
			require.Equal(t, body, upstream.bodies[0])
			require.Equal(t, "zstd", sent.Header.Get("Content-Encoding"))
			require.Equal(t, "Bearer "+nativeImageRelayTestKey, sent.Header.Get("Authorization"))
			require.Empty(t, sent.Header.Get("Cookie"))
			require.Empty(t, sent.Header.Get("X-Api-Key"))
			require.Empty(t, sent.Header.Get("X-Forwarded-For"))
			require.Equal(t, "MOCK_TURN_STATE", sent.Header.Get(openAIWSTurnStateHeader))
			require.Equal(t, "MOCK_INBOUND_ACCOUNT", sent.Header.Get("chatgpt-account-id"))
			require.Equal(t, []string{"MOCK_A", "MOCK_B"}, sent.Header.Values("X-Codex-Future-Control"))
			require.Equal(t, "previous-hop, "+svc.openAINativeRelayID(), sent.Header.Get(openAINativeRelayChainHeader))
			require.Equal(t, "gw.example.test", sent.Host)
			require.Nil(t, sent.GetBody)
			require.True(t, NativeCodexRejectsRedirects(sent.Context()))
			require.Equal(t, http.StatusOK, recorder.Code)
			require.Equal(t, responseBody, recorder.Body.String())
			require.Empty(t, recorder.Header().Get("Set-Cookie"))
			require.Equal(t, "/v1/codex/images/"+endpoint, result.UpstreamEndpoint)
			require.Equal(t, "MOCK_PRIMARY_REQUEST", result.RequestID)
			require.Equal(t, 1, result.ImageCount)
			require.Equal(t, 5, result.TextInputTokens)
			require.Equal(t, 8, result.ImageInputTokens)
			require.Equal(t, 21, result.ImageOutputTokens)
		})
	}
}

func TestNativeCodexImageRelayRefusesBeforeNetwork(t *testing.T) {
	for _, tc := range []struct {
		name, baseURL, chain string
		status               int
	}{
		{"empty_base", "", "", http.StatusBadRequest},
		{"official_platform", "https://API.openai.com./v1", "", http.StatusBadRequest},
		{"responses_url", "https://gw.example.test/v1/responses", "", http.StatusBadRequest},
		{"base_with_query", "https://gw.example.test/?x=1", "", http.StatusBadRequest},
		{"loop", "https://gw.example.test", "self", http.StatusLoopDetected},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, cache := attemptBudgetTestService(5)
			c, recorder := auditOAuthPolicyContext("/v1/codex/images/generations")
			c.Set("api_key", &APIKey{ID: 7})
			if tc.chain == "self" {
				c.Request.Header.Set(openAINativeRelayChainHeader, "other, "+svc.openAINativeRelayID())
			}
			upstream := &httpUpstreamSequenceRecorder{}
			svc.httpUpstream = upstream
			_, err := svc.ForwardNativeCodexImage(context.Background(), c, nativeImageRelayTestAccount(tc.baseURL), OpenAIImageEndpointGenerations, []byte(`{}`), "gpt-image-2", "auto")
			require.Error(t, err)
			require.Equal(t, tc.status, recorder.Code)
			require.Equal(t, 0, upstream.callCount)
			require.Equal(t, int64(0), cache.used)
			require.NotContains(t, recorder.Body.String(), nativeImageRelayTestKey)
		})
	}
}

func TestNativeCodexImageRelayErrorsAreTerminalAndRedacted(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		header http.Header
		body   string
	}{
		{"redirect_302", http.StatusFound, http.Header{"Location": {"https://other.example.test/"}}, "moved " + nativeImageRelayTestKey},
		{"redirect_307", http.StatusTemporaryRedirect, http.Header{"Location": {"https://other.example.test/"}}, ""},
		{"primary_429", http.StatusTooManyRequests, http.Header{"Content-Type": {"application/json"}},
			`{"error":{"type":"rate_limit_error","message":"Concurrency limit exceeded for api key ` + nativeImageRelayTestKey + `"}}`},
		{"primary_503", http.StatusServiceUnavailable, http.Header{"Content-Type": {"application/json"}},
			`{"error":{"type":"service_unavailable","message":"No available OpenAI OAuth account"}}`},
		{"provider_500", http.StatusInternalServerError, nil, `{"error":{"code":"TEST_ONLY_failure"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, _ := attemptBudgetTestService(5)
			c, recorder := auditOAuthPolicyContext("/v1/codex/images/generations")
			c.Set("api_key", &APIKey{ID: 8})
			c.Request.Header.Set("Idempotency-Key", "MOCK_IDEMPOTENCY")
			upstream := &httpUpstreamSequenceRecorder{responses: []*http.Response{nativeImageRelayTestResponse(tc.status, tc.header, tc.body)}}
			svc.httpUpstream = upstream
			result, err := svc.ForwardNativeCodexImage(context.Background(), c, nativeImageRelayTestAccount("https://gw.example.test"), OpenAIImageEndpointGenerations, []byte(`{}`), "gpt-image-2", "auto")
			require.Error(t, err)
			require.Nil(t, result)
			var failover *UpstreamFailoverError
			require.NotErrorAs(t, err, &failover)
			require.Equal(t, 1, upstream.callCount)
			require.Equal(t, tc.status, recorder.Code)
			require.NotContains(t, recorder.Body.String(), nativeImageRelayTestKey)
			if tc.status >= http.StatusBadRequest {
				events, ok := c.Get(OpsUpstreamErrorsKey)
				require.True(t, ok)
				list := events.([]*OpsUpstreamErrorEvent)
				require.Len(t, list, 1)
				require.Equal(t, "relay_http_error", list[0].Kind)
				require.Equal(t, tc.status, list[0].UpstreamStatusCode)
				require.NotContains(t, list[0].Message, nativeImageRelayTestKey)
			}
		})
	}
}

func TestNativeCodexImageRelayDoesNotRenewLocalTurnState(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc, _ := attemptBudgetTestService(5)
	c, _ := auditOAuthPolicyContext("/v1/codex/images/generations")
	c.Set("api_key", &APIKey{ID: 8})
	// A turn state this Gateway never issued is not validated locally: the
	// next Gateway owns it.
	c.Request.Header.Set(openAIWSTurnStateHeader, "MOCK_UNKNOWN_TURN_STATE")
	upstream := &httpUpstreamSequenceRecorder{responses: []*http.Response{nativeImageRelayTestResponse(200,
		http.Header{"Content-Type": {"application/json"}}, `{"data":[{"b64_json":"TEST_ONLY"}],"usage":{"input_tokens":1,"output_tokens":2}}`)}}
	svc.httpUpstream = upstream
	_, err := svc.ForwardNativeCodexImage(context.Background(), c, nativeImageRelayTestAccount("https://gw.example.test"), OpenAIImageEndpointGenerations, []byte(`{}`), "gpt-image-2", "auto")
	require.NoError(t, err)
	require.Equal(t, 1, upstream.callCount)
}

func TestNativeCodexImageRelayHonoursAttemptBudgetRefusal(t *testing.T) {
	// The acceptance budget only meters direct OpenAI accounts; a budgeted
	// key is refused locally rather than relayed.
	svc, cache := attemptBudgetTestService(5)
	c, _ := auditOAuthPolicyContext("/v1/codex/images/generations")
	c.Set("api_key", &APIKey{ID: 7})
	upstream := &httpUpstreamSequenceRecorder{}
	svc.httpUpstream = upstream
	_, err := svc.ForwardNativeCodexImage(context.Background(), c, nativeImageRelayTestAccount("https://gw.example.test"), OpenAIImageEndpointGenerations, []byte(`{}`), "gpt-image-2", "auto")
	require.Error(t, err)
	require.Equal(t, 0, upstream.callCount)
	require.Equal(t, int64(0), cache.used)
}

type nativeImageRelayFailingBody struct{ sent bool }

func (b *nativeImageRelayFailingBody) Read(p []byte) (int, error) {
	if !b.sent {
		b.sent = true
		return copy(p, `{"error":{"message":"partial`), nil
	}
	return 0, errors.New("MOCK connection reset")
}

func (b *nativeImageRelayFailingBody) Close() error { return nil }

func TestNativeCodexImageRelayRedactsHeadersAndRequestID(t *testing.T) {
	for _, status := range []int{http.StatusFound, http.StatusTooManyRequests, http.StatusOK} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			svc, _ := attemptBudgetTestService(5)
			c, recorder := auditOAuthPolicyContext("/v1/codex/images/generations")
			c.Set("api_key", &APIKey{ID: 8})
			header := http.Header{
				"Content-Type": {"application/json"},
				"Location":     {"https://other.example.test/?k=" + nativeImageRelayTestKey},
				"X-Request-Id": {"req-" + nativeImageRelayTestKey},
				"X-Codex-Diag": {"one", "echo " + nativeImageRelayTestKey},
			}
			body := `{"error":{"type":"rate_limit_error","message":"busy"}}`
			if status == http.StatusOK {
				body = `{"data":[{"b64_json":"TEST_ONLY"}],"diag":"` + nativeImageRelayTestKey + `","usage":{"input_tokens":1,"output_tokens":2}}`
			}
			svc.httpUpstream = &httpUpstreamSequenceRecorder{responses: []*http.Response{nativeImageRelayTestResponse(status, header, body)}}
			result, _ := svc.ForwardNativeCodexImage(context.Background(), c, nativeImageRelayTestAccount("https://gw.example.test"), OpenAIImageEndpointGenerations, []byte(`{}`), "gpt-image-2", "auto")
			for name, values := range recorder.Header() {
				for _, value := range values {
					require.NotContains(t, value, nativeImageRelayTestKey, name)
				}
			}
			require.Equal(t, []string{"one", "echo [REDACTED]"}, recorder.Header().Values("X-Codex-Diag"))
			require.NotContains(t, recorder.Body.String(), nativeImageRelayTestKey)
			if status == http.StatusOK {
				require.NotNil(t, result)
				require.NotContains(t, result.RequestID, nativeImageRelayTestKey)
				require.NotContains(t, result.ResponseHeaders.Get("X-Request-Id"), nativeImageRelayTestKey)
			}
			if events, ok := c.Get(OpsUpstreamErrorsKey); ok {
				for _, event := range events.([]*OpsUpstreamErrorEvent) {
					require.NotContains(t, event.UpstreamRequestID, nativeImageRelayTestKey)
					require.NotContains(t, event.Message, nativeImageRelayTestKey)
				}
			}
		})
	}
}

func TestNativeCodexImageRelayKeepsStatusWhenErrorBodyFails(t *testing.T) {
	svc, _ := attemptBudgetTestService(5)
	c, recorder := auditOAuthPolicyContext("/v1/codex/images/generations")
	c.Set("api_key", &APIKey{ID: 8})
	svc.httpUpstream = &httpUpstreamSequenceRecorder{responses: []*http.Response{{StatusCode: http.StatusBadGateway,
		Header: http.Header{"Content-Type": {"application/json"}}, Body: &nativeImageRelayFailingBody{}}}}
	result, err := svc.ForwardNativeCodexImage(context.Background(), c, nativeImageRelayTestAccount("https://gw.example.test"), OpenAIImageEndpointGenerations, []byte(`{}`), "gpt-image-2", "auto")
	require.Error(t, err)
	require.Nil(t, result)
	require.Equal(t, http.StatusBadGateway, recorder.Code)
	events, ok := c.Get(OpsUpstreamErrorsKey)
	require.True(t, ok)
	list := events.([]*OpsUpstreamErrorEvent)
	require.Len(t, list, 1)
	require.Equal(t, "relay_http_error", list[0].Kind)
	require.Equal(t, http.StatusBadGateway, list[0].UpstreamStatusCode)
}

func TestNativeCodexImageRelayMapsQuotaExhaustion(t *testing.T) {
	svc, _ := attemptBudgetTestService(5)
	c, recorder := auditOAuthPolicyContext("/v1/codex/images/generations")
	c.Set("api_key", &APIKey{ID: 8})
	body := `{"error":{"type":"usage_limit_reached","message":"The usage limit has been reached"}}`
	svc.httpUpstream = &httpUpstreamSequenceRecorder{responses: []*http.Response{nativeImageRelayTestResponse(http.StatusTooManyRequests,
		http.Header{"Content-Type": {"application/json"}}, body)}}
	_, err := svc.ForwardNativeCodexImage(context.Background(), c, nativeImageRelayTestAccount("https://gw.example.test"), OpenAIImageEndpointGenerations, []byte(`{}`), "gpt-image-2", "auto")
	require.Error(t, err)
	require.Equal(t, http.StatusServiceUnavailable, recorder.Code)
	require.Contains(t, recorder.Body.String(), "saiai_upstream_capacity_unavailable")
	events, _ := c.Get(OpsUpstreamErrorsKey)
	require.Equal(t, http.StatusTooManyRequests, events.([]*OpsUpstreamErrorEvent)[0].UpstreamStatusCode)
}

func TestNativeCodexImageRelayRedactsTransportErrors(t *testing.T) {
	svc, _ := attemptBudgetTestService(5)
	c, _ := auditOAuthPolicyContext("/v1/codex/images/generations")
	c.Set("api_key", &APIKey{ID: 8})
	cause := errors.New("MOCK transport failure echoing " + nativeImageRelayTestKey)
	svc.httpUpstream = &httpUpstreamSequenceRecorder{errs: []error{cause}}
	_, err := svc.ForwardNativeCodexImage(context.Background(), c, nativeImageRelayTestAccount("https://gw.example.test"), OpenAIImageEndpointGenerations, []byte(`{}`), "gpt-image-2", "auto")
	require.Error(t, err)
	require.NotContains(t, err.Error(), nativeImageRelayTestKey)
	require.ErrorIs(t, err, cause)
	events, ok := c.Get(OpsUpstreamErrorsKey)
	require.True(t, ok)
	for _, event := range events.([]*OpsUpstreamErrorEvent) {
		require.NotContains(t, event.Message, nativeImageRelayTestKey)
	}
}

func TestNativeCodexImageRelayBudgetRefusalIsNotAnUpstreamFailure(t *testing.T) {
	svc, _ := attemptBudgetTestService(5)
	c, _ := auditOAuthPolicyContext("/v1/codex/images/generations")
	c.Set("api_key", &APIKey{ID: 7})
	svc.httpUpstream = &httpUpstreamSequenceRecorder{}
	_, err := svc.ForwardNativeCodexImage(context.Background(), c, nativeImageRelayTestAccount("https://gw.example.test"), OpenAIImageEndpointGenerations, []byte(`{}`), "gpt-image-2", "auto")
	require.ErrorIs(t, err, ErrOpenAIProviderAttemptBudgetAccountUnsupported)
	_, ok := c.Get(OpsUpstreamErrorsKey)
	require.False(t, ok)
}
