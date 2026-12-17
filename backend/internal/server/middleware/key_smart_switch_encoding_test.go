//go:build unit

package middleware

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func smartSwitchGzip(t *testing.T, parts ...[]byte) []byte {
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

// A gzip /v1/messages body is inspected decoded (model read) and the original
// wire bytes are handed on unchanged for the handler to decode.
func TestSmartSwitchMessagesAcceptsGzipAndPreservesWireBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	now := time.Now()
	limit := 1.0
	original := &service.Group{ID: 1, Platform: service.PlatformAnthropic, Status: service.StatusActive, Hydrated: true, SubscriptionType: service.SubscriptionTypeSubscription, DailyLimitUSD: &limit}
	paid := &service.Group{ID: 2, Platform: service.PlatformAnthropic, Status: service.StatusActive, Hydrated: true}
	user := &service.User{ID: 1, Status: service.StatusActive, Balance: 10}
	key := &service.APIKey{ID: 1, UserID: 1, Key: "TEST_ONLY", Status: service.StatusActive, User: user, Group: original, GroupID: &original.ID, SmartSwitch: &domain.KeySmartSwitchPolicy{Enabled: true, GroupIDs: []int64{1, 2}, PaygConfirmed: true}}
	sub := &service.UserSubscription{ID: 1, UserID: 1, GroupID: 1, Status: service.SubscriptionStatusActive, ExpiresAt: now.Add(time.Hour), DailyUsageUSD: 1, DailyWindowStart: &now, WeeklyWindowStart: &now, MonthlyWindowStart: &now, FiveHourWindowStart: &now}
	subs := &stubUserSubscriptionRepo{getActive: func(context.Context, int64, int64) (*service.UserSubscription, error) {
		copy := *sub
		return &copy, nil
	}}
	cfg := &config.Config{RunMode: config.RunModeStandard}
	cfg.Gateway.MaxBodySize = 1 << 20
	keys := service.NewAPIKeyService(smartAuthKeyRepo{key: key}, smartAuthUserRepo{user: user}, smartAuthGroupRepo{groups: map[int64]*service.Group{1: original, 2: paid}}, subs, nil, nil, cfg)
	subsvc := service.NewSubscriptionService(nil, subs, nil, nil, cfg)
	t.Cleanup(subsvc.Stop)
	plain := []byte(`{"model":"claude-sonnet","messages":[]}`)
	wire := smartSwitchGzip(t, plain[:10], plain[10:])
	router := gin.New()
	router.POST("/v1/messages", apiKeyAuthWithSubscription(keys, subsvc, nil, cfg), func(c *gin.Context) {
		effective, ok := GetAPIKeyFromContext(c)
		require.True(t, ok)
		require.Equal(t, int64(2), *effective.GroupID)
		actual, err := io.ReadAll(c.Request.Body)
		require.NoError(t, err)
		require.Equal(t, wire, actual)
		require.Equal(t, "gzip", c.GetHeader("Content-Encoding"), "the handler decodes; the middleware does not normalize")
		c.Status(http.StatusOK)
	})
	request := httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(wire))
	request.Header.Set("x-api-key", "TEST_ONLY")
	request.Header.Set("Content-Encoding", "gzip")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
}

// /v1/messages body errors use the Messages handler's contract (same status,
// Anthropic error type and message), so enabling smart switching does not
// change what Claude Code sees.
func TestSmartSwitchMessagesBodyErrorContract(t *testing.T) {
	const limit = 64 << 10
	plain := []byte(`{"model":"claude-sonnet","messages":[]}`)
	valid := smartSwitchGzip(t, plain)
	truncated := valid[:len(valid)-6]
	tooLarge := smartSwitchGzip(t, []byte(`{"model":"m","pad":"`+strings.Repeat("x", limit)+`"}`))
	require.Less(t, len(tooLarge), limit)
	for _, tc := range []struct {
		name      string
		wire      []byte
		encodings []string
		maxBytes  bool
		status    int
		errType   string
		message   string
	}{
		{"stacked gzip", valid, []string{"gzip, gzip"}, false, 415, "invalid_request_error", ""},
		{"repeated header", valid, []string{"gzip", "gzip"}, false, 415, "invalid_request_error", ""},
		{"brotli", valid, []string{"br"}, false, 415, "invalid_request_error", ""},
		{"corrupt gzip", truncated, []string{"gzip"}, false, 400, "invalid_request_error", "Failed to decode request body"},
		{"decoded over limit", tooLarge, []string{"gzip"}, false, 413, "request_too_large", "Request body too large, limit is 65536B"},
		{"wire over limit", []byte(`{"model":"m","pad":"` + strings.Repeat("y", 2*limit) + `"}`), nil, true, 413, "request_too_large", "Request body too large, limit is 65536B"},
		{"wire over limit without MaxBytesReader", []byte(`{"model":"m","pad":"` + strings.Repeat("y", 2*limit) + `"}`), nil, false, 413, "request_too_large", "Request body too large, limit is 65536B"},
	} {
		cfg := &config.Config{}
		cfg.Gateway.MaxBodySize = limit
		cfg.Server.MaxRequestBodySize = 1 << 30 // the Anthropic route ignores it
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(tc.wire))
		for _, encoding := range tc.encodings {
			c.Request.Header.Add("Content-Encoding", encoding)
		}
		if tc.maxBytes {
			c.Request.Body = http.MaxBytesReader(recorder, c.Request.Body, limit)
		}
		_, ok := applySmartSwitch(c, &service.APIKey{}, nil, nil, cfg)
		require.False(t, ok, tc.name)
		require.True(t, c.IsAborted(), tc.name)
		require.Equal(t, tc.status, recorder.Code, tc.name)
		var payload struct {
			Type  string `json:"type"`
			Error struct {
				Type    string `json:"type"`
				Message string `json:"message"`
			} `json:"error"`
		}
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &payload), tc.name)
		require.Equal(t, "error", payload.Type, tc.name)
		require.Equal(t, tc.errType, payload.Error.Type, tc.name)
		if tc.message != "" {
			require.Equal(t, tc.message, payload.Error.Message, tc.name)
		}
	}
}

// The Responses routes (including wildcard subpaths that happen to end in
// "/messages") keep their zstd-only contract and error shape.
func TestSmartSwitchResponsesStillRejectsGzip(t *testing.T) {
	for _, path := range []string{"/v1/responses", "/v1/responses/messages", "/responses/x/messages"} {
		cfg := &config.Config{}
		cfg.Gateway.MaxBodySize = 1 << 20
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, path, bytes.NewReader(smartSwitchGzip(t, []byte(`{"model":"gpt"}`))))
		c.Request.Header.Set("Content-Encoding", "gzip")
		_, ok := applySmartSwitch(c, &service.APIKey{}, nil, nil, cfg)
		require.False(t, ok, path)
		require.Equal(t, http.StatusUnsupportedMediaType, recorder.Code, path)
		require.Contains(t, recorder.Body.String(), "Unsupported content encoding", path)
		require.NotContains(t, recorder.Body.String(), "invalid_request_error", path)
	}
}
