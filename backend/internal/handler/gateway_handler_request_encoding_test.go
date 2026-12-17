//go:build unit

package handler

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/require"
)

type encodingUpstreamHit struct {
	key      string
	path     string
	encoding []string
	wire     []byte
}

type encodingHarness struct {
	t        *testing.T
	lab      *stopReasonLab
	h        *GatewayHandler
	apiKey   *service.APIKey
	user     *service.User
	mu       sync.Mutex
	hits     []encodingUpstreamHit
	respond  func(w http.ResponseWriter, r *http.Request, key string)
	plainURL string
	tlsURL   string
	cache    *encodingStickyCache
	headers  map[string]string
}

// encodingStickyCache reports bound as the sticky account of every session
// and counts deletes.
type encodingStickyCache struct {
	stopReasonGatewayCache
	mu      sync.Mutex
	bound   int64
	deletes int
}

func (c *encodingStickyCache) GetSessionAccountID(context.Context, int64, string) (int64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.bound, nil
}

func (c *encodingStickyCache) DeleteSessionAccountID(context.Context, int64, string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.deletes++
	c.bound = 0
	return nil
}

func (c *encodingStickyCache) deleteCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.deletes
}

// newEncodingHarness wires a real GatewayHandler/GatewayService with two
// Anthropic API-key accounts: A (priority 1) on a plain-http upstream and B
// (priority 50) on an https upstream. gzipHosts is
// gateway.claude_request_gzip_upstream_hosts ("tls" is replaced by B's origin).
func newEncodingHarness(t *testing.T, maxBody int64, gzipHosts ...string) *encodingHarness {
	t.Helper()
	gin.SetMode(gin.TestMode)
	hx := &encodingHarness{t: t, lab: &stopReasonLab{calls: map[string]int{}}, cache: &encodingStickyCache{}}
	handlerFunc := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		key := r.Header.Get("x-api-key")
		hx.mu.Lock()
		hx.hits = append(hx.hits, encodingUpstreamHit{key: key, path: r.URL.Path, encoding: r.Header.Values("Content-Encoding"), wire: raw})
		respond := hx.respond
		hx.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if respond != nil {
			respond(w, r, key)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/count_tokens") {
			_, _ = w.Write([]byte(`{"input_tokens":7}`))
			return
		}
		w.Header().Set("request-id", "req_upstream_ok")
		_, _ = w.Write([]byte(`{"id":"msg_ok","type":"message","role":"assistant","model":"` + stopReasonModel + `","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","stop_sequence":null,"usage":{"input_tokens":3,"output_tokens":2}}`))
	})
	plain := httptest.NewServer(handlerFunc)
	t.Cleanup(plain.Close)
	secure := httptest.NewTLSServer(handlerFunc)
	t.Cleanup(secure.Close)
	hx.plainURL, hx.tlsURL = plain.URL, secure.URL

	account := func(id int64, priority int, key, baseURL string) service.Account {
		return service.Account{ID: id, Name: key, Platform: service.PlatformAnthropic, Type: service.AccountTypeAPIKey,
			Status: service.StatusActive, Schedulable: true, Concurrency: 5, Priority: priority, GroupIDs: []int64{stopReasonGroupID},
			Credentials: map[string]any{"api_key": key, "base_url": baseURL}}
	}
	hx.lab.accounts = []service.Account{
		account(stopReasonAccountA, 1, "TEST_ONLY_UPSTREAM_A", plain.URL),
		account(stopReasonAccountB, 50, "TEST_ONLY_UPSTREAM_B", secure.URL),
	}

	cfg := &config.Config{RunMode: config.RunModeStandard}
	cfg.Default.RateMultiplier = 1
	cfg.Gateway.MaxBodySize = maxBody
	cfg.Gateway.MaxAccountSwitches = 3
	cfg.Gateway.ClaudeRequestGzipUpstream = true
	for _, host := range gzipHosts {
		if host == "tls" {
			host = secure.URL
		}
		cfg.Gateway.ClaudeRequestGzipUpstreamHosts = append(cfg.Gateway.ClaudeRequestGzipUpstreamHosts, host)
	}
	cfg.Security.URLAllowlist.AllowPrivateHosts = true
	cfg.Security.URLAllowlist.AllowInsecureHTTP = true
	cfg.Pricing.DataDir, cfg.Pricing.UpdateIntervalHours = t.TempDir(), 24
	require.NoError(t, os.WriteFile(filepath.Join(cfg.Pricing.DataDir, "model_pricing.json"),
		[]byte(`{"`+stopReasonModel+`":{"input_cost_per_token":0.000003,"output_cost_per_token":0.000015,"cache_creation_input_token_cost":0.00000375,"cache_read_input_token_cost":0.0000003}}`), 0o600))
	pricing := service.NewPricingService(cfg, nil)
	require.NoError(t, pricing.Initialize())
	t.Cleanup(pricing.Stop)

	hx.user = &service.User{ID: 701, Status: service.StatusActive, Role: service.RoleUser, Balance: 100, Concurrency: 5}
	users := stopReasonUserRepo{user: hx.user}
	groupID := stopReasonGroupID
	group := &service.Group{ID: groupID, Platform: service.PlatformAnthropic, Status: service.StatusActive, Hydrated: true,
		RateMultiplier: 1, SubscriptionType: service.SubscriptionTypeStandard}
	accounts := stopReasonAccountRepo{lab: hx.lab}
	concurrency := service.NewConcurrencyService(stopReasonConcurrency{})
	billingCache := service.NewBillingCacheService(nil, users, nil, nil, cfg)
	t.Cleanup(billingCache.Stop)
	rateLimit := service.NewRateLimitService(accounts, cfg, nil)
	gateway := service.NewGatewayService(accounts, stopReasonGroupRepo{group: group}, stopReasonUsageRepo{lab: hx.lab}, stopReasonBillingRepo{}, users, nil, nil, hx.cache, cfg,
		nil, concurrency, service.NewBillingService(cfg, pricing), rateLimit, billingCache, nil, &chatGPTLocalNetwork{client: secure.Client()},
		&service.DeferredService{}, nil, nil, nil, nil, nil)
	hx.h = NewGatewayHandler(gateway, nil, concurrency, billingCache, nil, nil, nil, nil, nil, nil, nil, nil, nil, cfg,
		service.NewSettingService(entrypointSettingRepo{}, cfg))
	hx.apiKey = &service.APIKey{ID: 801, UserID: hx.user.ID, Key: "TEST_ONLY_KEY", Status: service.StatusActive, GroupID: &groupID, User: hx.user, Group: group}
	return hx
}

// serve runs Messages or CountTokens with the given wire body and inbound
// Content-Encoding header values. bodyLimit > 0 wraps the body in
// http.MaxBytesReader like the gateway route's RequestBodyLimit middleware.
func (hx *encodingHarness) serve(path string, wire []byte, encodings []string, bodyLimit int64) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(wire))
	req.Header.Set("Content-Type", "application/json")
	for name, value := range hx.headers {
		req.Header.Set(name, value)
	}
	for _, encoding := range encodings {
		req.Header.Add("Content-Encoding", encoding)
	}
	if bodyLimit > 0 {
		req.Body = http.MaxBytesReader(rec, req.Body, bodyLimit)
	}
	c.Request = req.WithContext(context.WithValue(req.Context(), ctxkey.RequestID, "local-req-encoding"))
	c.Set(string(middleware2.ContextKeyAPIKey), hx.apiKey)
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: hx.user.ID, Concurrency: hx.user.Concurrency})
	if strings.HasSuffix(path, "/count_tokens") {
		hx.h.CountTokens(c)
	} else {
		hx.h.Messages(c)
	}
	return rec
}

func (hx *encodingHarness) upstreamHits() []encodingUpstreamHit {
	hx.mu.Lock()
	defer hx.mu.Unlock()
	return append([]encodingUpstreamHit(nil), hx.hits...)
}

func encodingTestBody() []byte {
	return []byte(`{"model":"` + stopReasonModel + `","max_tokens":64,"messages":[{"role":"user","content":"` + strings.Repeat("hello gzip ", 300) + `"}]}`)
}

func gzipMembers(t *testing.T, parts ...[]byte) []byte {
	t.Helper()
	var out bytes.Buffer
	for _, part := range parts {
		w := gzip.NewWriter(&out)
		_, err := w.Write(part)
		require.NoError(t, err)
		require.NoError(t, w.Close())
	}
	return out.Bytes()
}

func gunzipHit(t *testing.T, hit encodingUpstreamHit) []byte {
	t.Helper()
	require.Equal(t, []string{"gzip"}, hit.encoding)
	r, err := gzip.NewReader(bytes.NewReader(hit.wire))
	require.NoError(t, err)
	plain, err := io.ReadAll(r)
	require.NoError(t, err)
	return plain
}

func requireAnthropicEncodingError(t *testing.T, rec *httptest.ResponseRecorder, status int, errType, message string) {
	t.Helper()
	require.Equal(t, status, rec.Code, rec.Body.String())
	var payload struct {
		Type  string `json:"type"`
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &payload), rec.Body.String())
	require.Equal(t, "error", payload.Type)
	require.Equal(t, errType, payload.Error.Type)
	if message != "" {
		require.Equal(t, message, payload.Error.Message)
	}
}

// Multi-member gzip inbound: the handler sees plain JSON; account A (plain
// http, not listed) fails with 403 and gets a plain body, the failover to B
// (listed https origin) re-decides and sends gzip; usage keeps wire vs
// decoded sizes.
func TestMessagesGzipInboundDecodedAndFailoverRedecidesEncoding(t *testing.T) {
	hx := newEncodingHarness(t, 1<<20, "tls")
	hx.respond = func(w http.ResponseWriter, r *http.Request, key string) {
		if key == "TEST_ONLY_UPSTREAM_A" {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"permission_error","message":"mock failure"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"msg_B","type":"message","role":"assistant","model":"` + stopReasonModel + `","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","stop_sequence":null,"usage":{"input_tokens":3,"output_tokens":2}}`))
	}
	plain := encodingTestBody()
	wire := gzipMembers(t, plain[:100], plain[100:])
	rec := hx.serve("/v1/messages", wire, []string{"GZIP"}, 0)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	hits := hx.upstreamHits()
	require.Len(t, hits, 2)
	require.Equal(t, "TEST_ONLY_UPSTREAM_A", hits[0].key)
	require.Empty(t, hits[0].encoding, "plain toward an unlisted target")
	require.True(t, json.Valid(hits[0].wire))
	require.Equal(t, "TEST_ONLY_UPSTREAM_B", hits[1].key)
	require.Equal(t, hits[0].wire, gunzipHit(t, hits[1]), "same final body, gzip only toward the listed origin")
	require.Contains(t, string(hits[0].wire), "hello gzip")

	hx.lab.mu.Lock()
	usage := append([]service.UsageLog(nil), hx.lab.usage...)
	hx.lab.mu.Unlock()
	require.Len(t, usage, 1)
	require.NotNil(t, usage[0].RequestBodyBytes)
	require.Equal(t, int64(len(wire)), *usage[0].RequestBodyBytes, "request_body_bytes is the wire size")
	require.NotNil(t, usage[0].RequestDecodedBodyBytes)
	require.Equal(t, int64(len(plain)), *usage[0].RequestDecodedBodyBytes)
}

func TestMessagesAndCountTokensDecodeZstdAndSendPlain(t *testing.T) {
	encoder, err := zstd.NewWriter(nil)
	require.NoError(t, err)
	plain := encodingTestBody()
	wire := encoder.EncodeAll(plain, nil)
	require.NoError(t, encoder.Close())
	for _, path := range []string{"/v1/messages", "/v1/messages/count_tokens"} {
		hx := newEncodingHarness(t, 1<<20, "tls")
		hx.lab.accounts = hx.lab.accounts[1:] // only B (listed https origin)
		rec := hx.serve(path, wire, []string{"zstd"}, 0)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		hits := hx.upstreamHits()
		require.Len(t, hits, 1)
		require.Empty(t, hits[0].encoding, "zstd inbound is never re-encoded")
		require.Contains(t, string(hits[0].wire), "hello gzip")
		require.True(t, json.Valid(hits[0].wire))
	}
}

func TestCountTokensGzipInboundToListedOriginIsGzip(t *testing.T) {
	hx := newEncodingHarness(t, 1<<20, "tls")
	hx.lab.accounts = hx.lab.accounts[1:]
	plain := encodingTestBody()
	rec := hx.serve("/v1/messages/count_tokens", gzipMembers(t, plain), []string{"gzip"}, 0)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	hits := hx.upstreamHits()
	require.Len(t, hits, 1)
	require.Equal(t, "/v1/messages/count_tokens", hits[0].path)
	require.Contains(t, string(gunzipHit(t, hits[0])), "hello gzip")
}

func TestClaudeRequestDecodeErrorContract(t *testing.T) {
	const limit = 64 << 10
	plain := encodingTestBody()
	valid := gzipMembers(t, plain)
	truncated := valid[:len(valid)-6]
	crc := append([]byte(nil), valid...)
	crc[len(crc)-8] ^= 0xff
	trailing := append(append([]byte(nil), valid...), []byte("trailing")...)
	tooLarge := gzipMembers(t, []byte(`{"model":"`+stopReasonModel+`","pad":"`+strings.Repeat("x", limit)+`"}`))
	require.Less(t, len(tooLarge), limit, "wire under the limit, decoded over it")

	for _, path := range []string{"/v1/messages", "/v1/messages/count_tokens"} {
		for _, tc := range []struct {
			name      string
			wire      []byte
			encodings []string
			bodyLimit int64
			status    int
			errType   string
			message   string
		}{
			{"stacked gzip", valid, []string{"gzip, gzip"}, 0, 415, "invalid_request_error", ""},
			{"repeated header", valid, []string{"gzip", "gzip"}, 0, 415, "invalid_request_error", ""},
			{"brotli", valid, []string{"br"}, 0, 415, "invalid_request_error", ""},
			{"truncated", truncated, []string{"gzip"}, 0, 400, "invalid_request_error", "Failed to decode request body"},
			{"crc", crc, []string{"gzip"}, 0, 400, "invalid_request_error", "Failed to decode request body"},
			{"trailing garbage", trailing, []string{"gzip"}, 0, 400, "invalid_request_error", "Failed to decode request body"},
			{"decoded over limit", tooLarge, []string{"gzip"}, 0, 413, "request_too_large", "Request body too large, limit is 65536B"},
			{"wire over limit", []byte(`{"model":"m","pad":"` + strings.Repeat("y", 2*limit) + `"}`), nil, limit, 413, "request_too_large", "Request body too large, limit is 65536B"},
			// The coding is checked before emptiness (same as smart switching).
			{"empty", nil, nil, 0, 400, "invalid_request_error", "Request body is empty"},
			{"empty gzip wire", nil, []string{"gzip"}, 0, 400, "invalid_request_error", "Failed to decode request body"},
			{"empty brotli wire", nil, []string{"br"}, 0, 415, "invalid_request_error", ""},
			{"gzip of empty", gzipMembers(t, nil), []string{"gzip"}, 0, 400, "invalid_request_error", "Request body is empty"},
			{"gzip trailing zero bytes", append(append([]byte(nil), valid...), 0, 0, 0, 0), []string{"gzip"}, 0, 400, "invalid_request_error", "Failed to decode request body"},
		} {
			hx := newEncodingHarness(t, limit)
			rec := hx.serve(path, tc.wire, tc.encodings, tc.bodyLimit)
			requireAnthropicEncodingError(t, rec, tc.status, tc.errType, tc.message)
			require.Empty(t, hx.upstreamHits(), "%s %s", path, tc.name)
		}
	}
}

// An upstream 413 reaches the client as 413 request_too_large: never replayed
// on the same API-key account, no failover, no account error. Custom error
// codes without 413 used to make the account retry it; with 413 listed they
// used to mark the account and fail over.
func TestUpstream413ReachesClientAsRequestTooLarge(t *testing.T) {
	for _, customCodes := range [][]any{nil, {float64(429)}, {float64(413)}} {
		for _, path := range []string{"/v1/messages", "/v1/messages/count_tokens"} {
			upstream413(t, path, customCodes)
		}
	}
}

func upstream413(t *testing.T, path string, customCodes []any) {
	t.Helper()
	hx := newEncodingHarness(t, 1<<20)
	if customCodes != nil {
		hx.lab.accounts[0].Credentials["custom_error_codes_enabled"] = true
		hx.lab.accounts[0].Credentials["custom_error_codes"] = customCodes
	}
	hx.respond = func(w http.ResponseWriter, r *http.Request, key string) {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		_, _ = w.Write([]byte(`{"type":"error","error":{"type":"request_too_large","message":"Request exceeds the maximum allowed number of bytes."}}`))
	}
	rec := hx.serve(path, encodingTestBody(), nil, 0)
	requireAnthropicEncodingError(t, rec, http.StatusRequestEntityTooLarge, "request_too_large", "")
	hits := hx.upstreamHits()
	require.Len(t, hits, 1, "%s %v: no same-account retry and no failover", path, customCodes)
	require.Equal(t, "TEST_ONLY_UPSTREAM_A", hits[0].key)
}

// count_tokens: an upstream 413 whose error body cannot be read (over the
// 8 MiB response read limit) is still 413 request_too_large, not 502.
func TestCountTokensUpstream413UnreadableBodyStays413(t *testing.T) {
	hx := newEncodingHarness(t, 1<<20)
	hx.respond = func(w http.ResponseWriter, r *http.Request, key string) {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		_, _ = w.Write(bytes.Repeat([]byte("x"), 9<<20))
	}
	rec := hx.serve("/v1/messages/count_tokens", encodingTestBody(), nil, 0)
	requireAnthropicEncodingError(t, rec, http.StatusRequestEntityTooLarge, "request_too_large", "")
	require.Len(t, hx.upstreamHits(), 1)
}

// A Claude Code session bound (success-only sticky) to account A keeps that
// binding when A answers 413: the client retries a smaller body on the same
// account and prompt cache. Any other upstream failure still clears it.
func TestMessagesUpstream413KeepsStickyBinding(t *testing.T) {
	for _, tc := range []struct {
		status      int
		wantDeletes int
	}{
		{status: http.StatusRequestEntityTooLarge, wantDeletes: 0},
		{status: http.StatusBadGateway, wantDeletes: 1},
	} {
		hx := newEncodingHarness(t, 1<<20)
		hx.cache.bound = stopReasonAccountA
		hx.headers = map[string]string{
			"User-Agent":        "claude-cli/2.1.316 (external, cli)",
			"X-App":             "cli",
			"anthropic-beta":    "claude-code-20250219",
			"anthropic-version": "2023-06-01",
		}
		status := tc.status
		hx.respond = func(w http.ResponseWriter, r *http.Request, key string) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"request_too_large","message":"upstream failure"}}`))
		}
		body := []byte(`{"model":"` + stopReasonModel + `","max_tokens":64,` +
			`"system":[{"type":"text","text":"You are Claude Code, Anthropic's official CLI for Claude."}],` +
			`"metadata":{"user_id":"{\"device_id\":\"TEST_ONLY_DEVICE\",\"account_uuid\":\"\",\"session_id\":\"TEST_ONLY_SESSION\"}"},` +
			`"messages":[{"role":"user","content":"hi"}]}`)
		rec := hx.serve("/v1/messages", body, nil, 0)
		require.NotEqual(t, http.StatusOK, rec.Code, rec.Body.String())
		hits := hx.upstreamHits()
		require.NotEmpty(t, hits)
		require.Equal(t, "TEST_ONLY_UPSTREAM_A", hits[0].key, "the bound account serves the request")
		require.Equal(t, tc.wantDeletes, hx.cache.deleteCount(), "status %d: %s", tc.status, rec.Body.String())
	}
}

// Inbound Content-Length / Content-Encoding are removed for every coding,
// identity included; c.Request.ContentLength stays the wire size.
func TestDecodeClaudeRequestBodyAlwaysDropsLengthAndCodingHeaders(t *testing.T) {
	plain := encodingTestBody()
	for name, tc := range map[string]struct {
		wire      []byte
		encodings []string
	}{
		"identity": {plain, nil},
		"gzip":     {gzipMembers(t, plain), []string{"gzip"}},
	} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(tc.wire))
		c.Request.Header.Set("Content-Length", strconv.Itoa(len(tc.wire)))
		for _, encoding := range tc.encodings {
			c.Request.Header.Add("Content-Encoding", encoding)
		}
		body, ok := (&GatewayHandler{}).decodeClaudeRequestBody(c, tc.wire)
		require.True(t, ok, name)
		require.Equal(t, plain, body, name)
		require.Empty(t, c.Request.Header.Values("Content-Length"), name)
		require.Empty(t, c.Request.Header.Values("Content-Encoding"), name)
		require.Equal(t, int64(len(tc.wire)), c.Request.ContentLength, name)
	}
}
