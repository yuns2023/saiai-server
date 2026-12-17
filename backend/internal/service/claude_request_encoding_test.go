//go:build unit

package service

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

const gzipTestBillingBody = `{"model":"claude-sonnet-4-6","system":[{"type":"text","text":"x-anthropic-billing-header: cc_version=2.1.100.f22; cc_entrypoint=sdk-cli; cch=abcde;"}],"messages":[{"role":"user","content":[{"type":"text","text":"ping ping ping ping ping"}]}]}`

func gzipTestService(enabled bool, hosts ...string) *GatewayService {
	cfg := &config.Config{}
	cfg.Gateway.ClaudeRequestGzipUpstream = enabled
	cfg.Gateway.ClaudeRequestGzipUpstreamHosts = hosts
	cfg.Security.URLAllowlist.Enabled = false
	cfg.Security.URLAllowlist.AllowInsecureHTTP = true
	return &GatewayService{cfg: cfg}
}

// gzipTestContext simulates an inbound request whose body arrived with the
// given coding. The inbound Content-Encoding header is deliberately left in
// place (the handler removes it) so the builders' own backstops are tested.
func gzipTestContext(encoding string) *gin.Context {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages?beta=true", nil)
	c.Request.Header.Set("Content-Type", "application/json")
	c.Request.Header.Set("anthropic-version", "2023-06-01")
	if encoding != "" {
		c.Request.Header.Set("Content-Encoding", encoding)
		c.Request.Header.Set("Content-Length", "123")
		SetClaudeInboundRequestBody(c, ClaudeInboundRequestBody{Encoding: encoding, WireBytes: 10, DecodedBytes: 20})
	}
	return c
}

// requireUpstreamBody reads the built request body and returns the plain body
// it carries, asserting the encoding headers and length are consistent.
func requireUpstreamBody(t *testing.T, req *http.Request, wantGzip bool) []byte {
	t.Helper()
	wire, err := io.ReadAll(req.Body)
	require.NoError(t, err)
	require.Equal(t, int64(len(wire)), req.ContentLength)
	require.Empty(t, req.Header.Values("Content-Length"))
	if !wantGzip {
		require.Empty(t, req.Header.Values("Content-Encoding"))
		return wire
	}
	require.Equal(t, []string{"gzip"}, req.Header.Values("Content-Encoding"))
	reader, err := gzip.NewReader(bytes.NewReader(wire))
	require.NoError(t, err)
	plain, err := io.ReadAll(reader)
	require.NoError(t, err)
	return plain
}

func apiKeyAccount(baseURL string) *Account {
	credentials := map[string]any{"api_key": "TEST_ONLY_KEY"}
	if baseURL != "" {
		credentials["base_url"] = baseURL
	}
	return &Account{ID: 7, Platform: PlatformAnthropic, Type: AccountTypeAPIKey, Credentials: credentials}
}

func TestClaudeUpstreamGzip_OfficialOAuthSendsGzipOfFinalBillingRewrittenBody(t *testing.T) {
	svc := gzipTestService(true)
	identity := &oauthRequestIdentity{Mode: ClaudeOAuthModePinned, NativeBillingStyle: true, BillingUserAgent: "claude-cli/2.1.100 (external, sdk-cli)"}
	body := []byte(gzipTestBillingBody)
	want := svc.rewriteClaudeOAuthBillingHeader(body, identity)
	require.NotEqual(t, string(body), string(want), "the billing rewrite must change this body")

	for _, build := range []func(*gin.Context) (*http.Request, error){
		func(c *gin.Context) (*http.Request, error) {
			return svc.buildUpstreamRequest(context.Background(), c, &Account{ID: 1, Platform: PlatformAnthropic, Type: AccountTypeOAuth}, body, "TEST_ONLY_TOKEN", "oauth", "claude-sonnet-4-6", false, identity)
		},
		func(c *gin.Context) (*http.Request, error) {
			return svc.buildCountTokensRequest(context.Background(), c, &Account{ID: 1, Platform: PlatformAnthropic, Type: AccountTypeOAuth}, body, "TEST_ONLY_TOKEN", "oauth", "claude-sonnet-4-6", identity)
		},
	} {
		req, err := build(gzipTestContext("gzip"))
		require.NoError(t, err)
		require.Equal(t, "api.anthropic.com", req.URL.Host)
		require.Equal(t, string(want), string(requireUpstreamBody(t, req, true)))
	}
}

func TestClaudeUpstreamGzip_OfficialAPIKeyTargetsSendGzip(t *testing.T) {
	svc := gzipTestService(true)
	body := []byte(`{"model":"claude-sonnet-4-6","messages":[{"role":"user","content":"hello"}]}`)
	for _, baseURL := range []string{"", "https://api.anthropic.com", "https://API.Anthropic.com:443"} {
		account := apiKeyAccount(baseURL)
		builds := map[string]func(*gin.Context) (*http.Request, error){
			"messages": func(c *gin.Context) (*http.Request, error) {
				return svc.buildUpstreamRequest(context.Background(), c, account, body, "TEST_ONLY_KEY", "apikey", "claude-sonnet-4-6", false, nil)
			},
			"passthrough": func(c *gin.Context) (*http.Request, error) {
				return svc.buildUpstreamRequestAnthropicAPIKeyPassthrough(context.Background(), c, account, body, "TEST_ONLY_KEY")
			},
			"count_tokens": func(c *gin.Context) (*http.Request, error) {
				return svc.buildCountTokensRequest(context.Background(), c, account, body, "TEST_ONLY_KEY", "apikey", "claude-sonnet-4-6", nil)
			},
			"count_tokens_passthrough": func(c *gin.Context) (*http.Request, error) {
				return svc.buildCountTokensRequestAnthropicAPIKeyPassthrough(context.Background(), c, account, body, "TEST_ONLY_KEY")
			},
		}
		for name, build := range builds {
			req, err := build(gzipTestContext("gzip"))
			require.NoError(t, err, name)
			require.Equal(t, string(body), string(requireUpstreamBody(t, req, true)), "%s %s", baseURL, name)
		}
	}
}

func TestClaudeUpstreamGzip_PlainUnlessAllConditionsHold(t *testing.T) {
	body := []byte(`{"model":"claude-sonnet-4-6","messages":[{"role":"user","content":"hello"}]}`)
	for _, tc := range []struct {
		name     string
		svc      *GatewayService
		baseURL  string
		encoding string
		wantGzip bool
	}{
		{"third-party relay", gzipTestService(true), "https://relay.example.com", "gzip", false},
		{"own site not listed", gzipTestService(true), "https://saiai.top", "gzip", false},
		{"own site listed", gzipTestService(true, "https://SAIAI.top/"), "https://saiai.top", "gzip", true},
		{"own site listed with path prefix in base_url", gzipTestService(true, "https://saiai.top"), "https://saiai.top/api", "gzip", true},
		{"listed origin other port", gzipTestService(true, "https://saiai.top:8443"), "https://saiai.top", "gzip", false},
		{"listed host but http", gzipTestService(true, "https://saiai.top"), "http://saiai.top", "gzip", false},
		{"official but switch off", gzipTestService(false), "", "gzip", false},
		{"official plain inbound", gzipTestService(true), "", "", false},
		{"official identity inbound", gzipTestService(true), "", "identity", false},
		{"official zstd inbound", gzipTestService(true), "", "zstd", false},
		{"official over http", gzipTestService(true), "http://api.anthropic.com", "gzip", false},
		{"official on other port", gzipTestService(true), "https://api.anthropic.com:8443", "gzip", false},
	} {
		account := apiKeyAccount(tc.baseURL)
		for name, build := range map[string]func(*gin.Context) (*http.Request, error){
			"messages": func(c *gin.Context) (*http.Request, error) {
				return tc.svc.buildUpstreamRequest(context.Background(), c, account, body, "TEST_ONLY_KEY", "apikey", "claude-sonnet-4-6", false, nil)
			},
			"passthrough": func(c *gin.Context) (*http.Request, error) {
				return tc.svc.buildUpstreamRequestAnthropicAPIKeyPassthrough(context.Background(), c, account, body, "TEST_ONLY_KEY")
			},
			"count_tokens": func(c *gin.Context) (*http.Request, error) {
				return tc.svc.buildCountTokensRequest(context.Background(), c, account, body, "TEST_ONLY_KEY", "apikey", "claude-sonnet-4-6", nil)
			},
			"count_tokens_passthrough": func(c *gin.Context) (*http.Request, error) {
				return tc.svc.buildCountTokensRequestAnthropicAPIKeyPassthrough(context.Background(), c, account, body, "TEST_ONLY_KEY")
			},
		} {
			// The inbound Content-Encoding header is still present on c: no
			// builder (allowlist or passthrough copy) may leak it.
			req, err := build(gzipTestContext(tc.encoding))
			require.NoError(t, err, "%s %s", tc.name, name)
			require.Equal(t, string(body), string(requireUpstreamBody(t, req, tc.wantGzip)), "%s %s", tc.name, name)
		}
	}
}

func TestClaudeUpstreamGzip_OAuthDoesNotCopyInboundEncodingHeader(t *testing.T) {
	svc := gzipTestService(true, "https://saiai.top")
	body := []byte(`{"model":"claude-sonnet-4-6","messages":[{"role":"user","content":"hello"}]}`)
	// zstd inbound toward the official target: plain, and the inbound
	// "Content-Encoding: zstd" header must not be copied by the OAuth path.
	req, err := svc.buildUpstreamRequest(context.Background(), gzipTestContext("zstd"), &Account{ID: 1, Platform: PlatformAnthropic, Type: AccountTypeOAuth}, body, "TEST_ONLY_TOKEN", "oauth", "claude-sonnet-4-6", false, nil)
	require.NoError(t, err)
	require.Equal(t, string(body), string(requireUpstreamBody(t, req, false)))
	require.True(t, isDeniedClaudeOAuthHeader("content-encoding"))

	// An admin fixed header cannot force a coding either.
	identity := &oauthRequestIdentity{Mode: ClaudeOAuthModeShared, FixedHeaders: map[string]string{"Content-Encoding": "br"}}
	req, err = svc.buildUpstreamRequest(context.Background(), gzipTestContext(""), &Account{ID: 1, Platform: PlatformAnthropic, Type: AccountTypeOAuth}, body, "TEST_ONLY_TOKEN", "oauth", "claude-sonnet-4-6", false, identity)
	require.NoError(t, err)
	requireUpstreamBody(t, req, false)
}

func TestClaudeUpstreamGzip_NoContextOrFactsIsPlain(t *testing.T) {
	svc := gzipTestService(true)
	body := []byte(`{"model":"m"}`)
	wire, encoding := svc.claudeUpstreamWireBody(context.Background(), nil, claudeAPIURL, body)
	require.Equal(t, body, wire)
	require.Empty(t, encoding)
	c := gzipTestContext("")
	c.Request.Header.Set("Content-Encoding", "gzip") // header alone is not a fact
	wire, encoding = svc.claudeUpstreamWireBody(context.Background(), c, claudeAPIURL, body)
	require.Equal(t, body, wire)
	require.Empty(t, encoding)
	wire, encoding = (&GatewayService{}).claudeUpstreamWireBody(context.Background(), gzipTestContext("gzip"), claudeAPIURL, body)
	require.Equal(t, body, wire, "nil config: plain")
	require.Empty(t, encoding)
}

// Each attempt decides from its own target: the same request (same gin
// context) goes gzip to the official API and plain to a relay, in either order.
func TestClaudeUpstreamGzip_EachAttemptDecidesPerTarget(t *testing.T) {
	svc := gzipTestService(true)
	body := []byte(`{"model":"claude-sonnet-4-6","messages":[]}`)
	c := gzipTestContext("gzip")
	official, relay := apiKeyAccount(""), apiKeyAccount("https://relay.example.com")
	for _, step := range []struct {
		account  *Account
		wantGzip bool
	}{{relay, false}, {official, true}, {relay, false}, {official, true}} {
		req, err := svc.buildUpstreamRequest(context.Background(), c, step.account, body, "TEST_ONLY_KEY", "apikey", "claude-sonnet-4-6", false, nil)
		require.NoError(t, err)
		require.Equal(t, string(body), string(requireUpstreamBody(t, req, step.wantGzip)))
	}
}

func TestClaudeUpstreamGzip_BedrockBuildersStayPlain(t *testing.T) {
	svc := gzipTestService(true)
	body := []byte(`{"messages":[]}`)
	req, err := svc.buildUpstreamRequestBedrockAPIKey(context.Background(), body, "anthropic.claude-x", "us-east-1", false, "TEST_ONLY_KEY")
	require.NoError(t, err)
	require.Empty(t, req.Header.Values("Content-Encoding"))
	wire, err := io.ReadAll(req.Body)
	require.NoError(t, err)
	require.Equal(t, body, wire)
}

func TestIsOfficialAnthropicMessagesTarget(t *testing.T) {
	for raw, want := range map[string]bool{
		"https://api.anthropic.com/v1/messages?beta=true":              true,
		"https://api.anthropic.com/v1/messages/count_tokens?beta=true": true,
		"https://API.ANTHROPIC.COM:443/v1/messages":                    true,
		"HTTPS://api.anthropic.com/v1/messages":                        true,
		"http://api.anthropic.com/v1/messages":                         false,
		"https://api.anthropic.com:8443/v1/messages":                   false,
		"https://user:pw@api.anthropic.com/v1/messages":                false,
		"https://api.anthropic.com/v1/messages/":                       false,
		"https://api.anthropic.com/proxy/v1/messages":                  false,
		"https://api.anthropic.com/v1/complete":                        false,
		"https://api.anthropic.com/v1/%6Dessages":                      false,
		"https://api.anthropic.com.evil.example/v1/messages":           false,
		"https://evil.example/v1/messages?host=api.anthropic.com":      false,
	} {
		parsed, err := url.Parse(raw)
		require.NoError(t, err)
		require.Equal(t, want, isOfficialAnthropicMessagesTarget(parsed), raw)
	}
}

func TestNormalizeClaudeGzipUpstreamOrigin(t *testing.T) {
	for raw, want := range map[string]string{
		"https://saiai.top":       "https://saiai.top",
		" https://SAIAI.top/ ":    "https://saiai.top",
		"https://saiai.top:443":   "https://saiai.top",
		"https://saiai.top:8443":  "https://saiai.top:8443",
		"https://[::1]:8443":      "https://[::1]:8443",
		"https://[2001:db8::1]":   "https://[2001:db8::1]",
		"https://xn--fsq.example": "https://xn--fsq.example",
	} {
		got, err := NormalizeClaudeGzipUpstreamOrigin(raw)
		require.NoError(t, err, raw)
		require.Equal(t, want, got, raw)
	}
	for _, raw := range []string{"http://saiai.top", "https://saiai.top/api", "https://u:p@saiai.top", "https://saiai.top?x=1", "saiai.top", "", "https://"} {
		_, err := NormalizeClaudeGzipUpstreamOrigin(raw)
		require.Error(t, err, raw)
	}
}
