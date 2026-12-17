//go:build unit

package smartswitchroutes_test

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/server/routes"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/require"
)

const claudeEncodingBodyLimit = 64 << 10

// newClaudeEncodingGateway serves /v1/messages for Anthropic groups through
// the real routes, auth/smart-switch middleware and Messages handler. Every
// input used with it is rejected before the handler needs a gateway service.
func newClaudeEncodingGateway(t *testing.T, lab *smartRoutesLab) *httptest.Server {
	t.Helper()
	cfg := &config.Config{RunMode: config.RunModeStandard}
	cfg.Default.RateMultiplier = 1
	cfg.Gateway.MaxBodySize = claudeEncodingBodyLimit
	keys := smartRoutesKeyRepo{lab: lab}
	users := smartRoutesUserRepo{lab: lab}
	subs := smartRoutesSubRepo{lab: lab}
	keyService := service.NewAPIKeyService(keys, users, smartRoutesGroupRepo{lab: lab}, subs, nil, nil, cfg)
	billingCache := service.NewBillingCacheService(nil, users, subs, keys, cfg)
	t.Cleanup(billingCache.Stop)
	subscriptions := service.NewSubscriptionService(smartRoutesGroupRepo{lab: lab}, subs, billingCache, nil, cfg)
	gatewayHandler := handler.NewGatewayHandler(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, cfg, nil)

	router := gin.New()
	routes.RegisterGatewayRoutes(router, &handler.Handlers{Gateway: gatewayHandler, OpenAIGateway: &handler.OpenAIGatewayHandler{}},
		middleware.NewAPIKeyAuthMiddleware(keyService, subscriptions, nil, cfg), keyService, nil, nil, nil, cfg)
	gateway := httptest.NewServer(router)
	t.Cleanup(gateway.Close)
	return gateway
}

type claudeEncodingReply struct {
	Status  int
	Type    string
	ErrType string
	Message string
}

func postClaudeEncoding(t *testing.T, gateway *httptest.Server, wire []byte, encodings []string) claudeEncodingReply {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, gateway.URL+"/v1/messages", bytes.NewReader(wire))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+smartTestKey)
	req.Header.Set("Content-Type", "application/json")
	for _, encoding := range encodings {
		req.Header.Add("Content-Encoding", encoding)
	}
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	var payload struct {
		Type  string `json:"type"`
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(data, &payload), string(data))
	return claudeEncodingReply{Status: resp.StatusCode, Type: payload.Type, ErrType: payload.Error.Type, Message: payload.Error.Message}
}

// Smart switching inspects the Claude body before the handler does. Every
// empty/encoding/size/JSON error must get the same Anthropic-format answer
// whether smart switching is on or off.
func TestClaudeMessagesBodyErrorsSameWithSmartSwitchOnAndOff(t *testing.T) {
	gz := func(payload []byte) []byte {
		var out bytes.Buffer
		w := gzip.NewWriter(&out)
		_, err := w.Write(payload)
		require.NoError(t, err)
		require.NoError(t, w.Close())
		return out.Bytes()
	}
	bigWindowZstd := func(payload []byte) []byte {
		var out bytes.Buffer
		w, err := zstd.NewWriter(&out, zstd.WithWindowSize(1<<20), zstd.WithSingleSegment(false))
		require.NoError(t, err)
		_, err = w.Write(payload)
		require.NoError(t, err)
		require.NoError(t, w.Flush())
		require.NoError(t, w.Close())
		return out.Bytes()
	}
	valid := []byte(`{"model":"claude-sonnet-4-5","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`)
	oversized := []byte(`{"model":"claude-sonnet-4-5","pad":"` + strings.Repeat("x", claudeEncodingBodyLimit) + `"}`)
	validGzip := gz(valid)

	cases := []struct {
		name      string
		wire      []byte
		encodings []string
		want      claudeEncodingReply // Message "" = not compared
	}{
		{"empty", nil, nil, claudeEncodingReply{400, "error", "invalid_request_error", "Request body is empty"}},
		{"empty gzip wire", nil, []string{"gzip"}, claudeEncodingReply{400, "error", "invalid_request_error", ""}},
		{"empty br wire", nil, []string{"br"}, claudeEncodingReply{415, "error", "invalid_request_error", ""}},
		{"duplicate gzip", validGzip, []string{"gzip", "gzip"}, claudeEncodingReply{415, "error", "invalid_request_error", ""}},
		{"gzip of empty", gz(nil), []string{"gzip"}, claudeEncodingReply{400, "error", "invalid_request_error", "Request body is empty"}},
		{"truncated gzip", validGzip[:len(validGzip)-6], []string{"gzip"}, claudeEncodingReply{400, "error", "invalid_request_error", ""}},
		{"gzip decoded over limit", gz(oversized), []string{"gzip"}, claudeEncodingReply{413, "error", "request_too_large", ""}},
		{"zstd window over limit", bigWindowZstd(valid), []string{"zstd"}, claudeEncodingReply{413, "error", "request_too_large", ""}},
		{"plain over limit", oversized, nil, claudeEncodingReply{413, "error", "request_too_large", ""}},
		{"gzip invalid json", gz([]byte(`{"model":`)), []string{"gzip"}, claudeEncodingReply{400, "error", "invalid_request_error", "Failed to parse request body"}},
		{"plain invalid json", []byte(`{"model":`), nil, claudeEncodingReply{400, "error", "invalid_request_error", "Failed to parse request body"}},
	}

	lab := newSmartRoutesLab("http://127.0.0.1:1")
	for _, group := range lab.groups {
		group.Platform = service.PlatformAnthropic
	}
	gateway := newClaudeEncodingGateway(t, lab)
	for _, tc := range cases {
		replies := map[bool]claudeEncodingReply{}
		for _, enabled := range []bool{true, false} {
			lab.mu.Lock()
			lab.key.SmartSwitch.Enabled = enabled
			lab.mu.Unlock()
			replies[enabled] = postClaudeEncoding(t, gateway, tc.wire, tc.encodings)
		}
		require.Equal(t, replies[false], replies[true], "%s: smart switch on vs off", tc.name)
		got := replies[true]
		if tc.want.Message == "" {
			got.Message = ""
		}
		require.Equal(t, tc.want, got, tc.name)
	}
	require.Zero(t, lab.calls("TEST_ONLY_UPSTREAM_SUB")+lab.calls("TEST_ONLY_UPSTREAM_PAYG"))
}
