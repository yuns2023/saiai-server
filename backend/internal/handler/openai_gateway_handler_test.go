package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	pkghttputil "github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func TestOpenAIHandleStreamingAwareError_JSONEscaping(t *testing.T) {
	tests := []struct {
		name    string
		errType string
		message string
	}{
		{
			name:    "包含双引号的消息",
			errType: "server_error",
			message: `upstream returned "invalid" response`,
		},
		{
			name:    "包含反斜杠的消息",
			errType: "server_error",
			message: `path C:\Users\test\file.txt not found`,
		},
		{
			name:    "包含双引号和反斜杠的消息",
			errType: "upstream_error",
			message: `error parsing "key\value": unexpected token`,
		},
		{
			name:    "包含换行符的消息",
			errType: "server_error",
			message: "line1\nline2\ttab",
		},
		{
			name:    "普通消息",
			errType: "upstream_error",
			message: "Upstream service temporarily unavailable",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodGet, "/", nil)

			h := &OpenAIGatewayHandler{}
			h.handleStreamingAwareError(c, http.StatusBadGateway, tt.errType, tt.message, true)

			body := w.Body.String()

			// 验证 SSE 格式：event: error\ndata: {JSON}\n\n
			assert.True(t, strings.HasPrefix(body, "event: error\n"), "应以 'event: error\\n' 开头")
			assert.True(t, strings.HasSuffix(body, "\n\n"), "应以 '\\n\\n' 结尾")

			// 提取 data 部分
			lines := strings.Split(strings.TrimSuffix(body, "\n\n"), "\n")
			require.Len(t, lines, 2, "应有 event 行和 data 行")
			dataLine := lines[1]
			require.True(t, strings.HasPrefix(dataLine, "data: "), "第二行应以 'data: ' 开头")
			jsonStr := strings.TrimPrefix(dataLine, "data: ")

			// 验证 JSON 合法性
			var parsed map[string]any
			err := json.Unmarshal([]byte(jsonStr), &parsed)
			require.NoError(t, err, "JSON 应能被成功解析，原始 JSON: %s", jsonStr)

			// 验证结构
			errorObj, ok := parsed["error"].(map[string]any)
			require.True(t, ok, "应包含 error 对象")
			assert.Equal(t, tt.errType, errorObj["type"])
			assert.Equal(t, tt.message, errorObj["message"])
		})
	}
}

func TestCodexClientPolicyMatched(t *testing.T) {
	tests := []struct {
		name, policy, ua, originator, accountID, version string
		want                                             bool
	}{
		{name: "off", policy: "off", ua: "curl/8", want: true},
		{name: "official vscode", policy: "official_clients", ua: "codex_vscode/1.0", want: true},
		{name: "official TUI", policy: "official_clients", ua: "codex-tui/0.160.0", originator: "codex-tui", want: true},
		{name: "official work desktop", policy: "official_clients", ua: "codex_work_desktop/0.159.0-alpha.12.1", originator: "codex_work_desktop", want: true},
		{name: "official sidepanel", policy: "official_clients", ua: "codex-chrome-extension-sidepanel/0.159.0", originator: "codex-chrome-extension-sidepanel", want: true},
		{name: "cli rejects sidepanel", policy: "cli_only", ua: "codex-chrome-extension-sidepanel/0.159.0", originator: "codex-chrome-extension-sidepanel", want: false},
		{name: "cli rejects sidepanel with CLI originator", policy: "cli_only", ua: "codex-chrome-extension-sidepanel/0.159.0", originator: "codex_cli_rs", want: false},
		{name: "local proxy accepts sidepanel", policy: "local_proxy_only", ua: "codex-chrome-extension-sidepanel/0.159.0", originator: "codex-chrome-extension-sidepanel", accountID: "TEST_ONLY_ACCOUNT", version: "0.159.0", want: true},
		{name: "local proxy rejects sidepanel missing account", policy: "local_proxy_only", ua: "codex-chrome-extension-sidepanel/0.159.0", originator: "codex-chrome-extension-sidepanel", version: "0.159.0", want: false},
		{name: "local proxy rejects sidepanel missing version", policy: "local_proxy_only", ua: "codex-chrome-extension-sidepanel/0.159.0", originator: "codex-chrome-extension-sidepanel", accountID: "TEST_ONLY_ACCOUNT", want: false},
		{name: "official rejects curl", policy: "official_clients", ua: "curl/8", want: false},
		{name: "cli accepts cli ua", policy: "cli_only", ua: "codex_cli_rs/1.0", want: true},
		{name: "cli accepts TUI ua", policy: "cli_only", ua: "codex-tui/0.154.0", originator: "codex-tui", want: true},
		{name: "cli rejects vscode with TUI originator", policy: "cli_only", ua: "codex_vscode/0.160.0", originator: "codex-tui", want: false},
		{name: "cli rejects vscode", policy: "cli_only", ua: "codex_vscode/1.0", want: false},
		{name: "cli rejects work desktop", policy: "cli_only", ua: "codex_work_desktop/0.159.0-alpha.12.1", originator: "codex_work_desktop", want: false},
		{name: "cli rejects originator without UA", policy: "cli_only", originator: "codex_cli_rs", want: false},
		{name: "cli rejects curl with exact originator", policy: "cli_only", ua: "curl/7.76.1", originator: "codex_exec", want: false},
		{name: "cli rejects vscode with terminal originator", policy: "cli_only", ua: "codex_vscode/0.159.2", originator: "codex_cli_rs", want: false},
		{name: "cli rejects embedded product", policy: "cli_only", ua: "curl/7.76.1 codex_cli_rs/0.159.2", want: false},
		{name: "official rejects curl with originator", policy: "official_clients", ua: "curl/7.76.1", originator: "codex_cli_rs", want: false},
		{name: "official rejects non-Codex originator", policy: "official_clients", ua: "codex_cli_rs/0.159.2", originator: "cherry_studio", want: false},
		{name: "local proxy rejects curl with all proxy headers", policy: "local_proxy_only", ua: "curl/7.76.1", originator: "codex_cli_rs", accountID: "acct", version: "0.159.2", want: false},
		{name: "local proxy rejects missing UA", policy: "local_proxy_only", originator: "codex_cli_rs", accountID: "acct", version: "0.159.2", want: false},
		{name: "local proxy rejects non-Codex originator", policy: "local_proxy_only", ua: "codex_cli_rs/0.159.2", originator: "cherry_studio", accountID: "acct", version: "0.159.2", want: false},
		{name: "local proxy accepts CLI without originator", policy: "local_proxy_only", ua: "codex_cli_rs/0.159.2", accountID: "acct", version: "0.159.2", want: true},
		{name: "local proxy accepts TUI bootstrap", policy: "local_proxy_only", ua: "codex-tui/0.154.0", originator: "codex_cli_rs", accountID: "acct", version: "0.154.0", want: true},
		{name: "local proxy accepts TUI 0.154", policy: "local_proxy_only", ua: "codex-tui/0.154.0", originator: "codex-tui", accountID: "acct", version: "0.154.0", want: true},
		{name: "local proxy accepts TUI 0.160", policy: "local_proxy_only", ua: "codex-tui/0.160.0", originator: "codex-tui", accountID: "acct", version: "0.160.0", want: true},
		{name: "local proxy rejects TUI missing version", policy: "local_proxy_only", ua: "codex-tui/0.160.0", originator: "codex-tui", accountID: "acct", want: false},
		{name: "local proxy rejects TUI missing account", policy: "local_proxy_only", ua: "codex-tui/0.160.0", originator: "codex-tui", version: "0.160.0", want: false},
		{name: "local proxy accepts vscode oauth shape", policy: "local_proxy_only", ua: "codex_vscode/0.153.4", accountID: "acct", version: "0.153.4", want: true},
		{name: "local proxy accepts desktop oauth shape", policy: "local_proxy_only", ua: "codex_chatgpt_desktop/0.153.4", originator: "codex_chatgpt_desktop", accountID: "acct", version: "0.153.4", want: true},
		{name: "local proxy accepts work desktop oauth shape", policy: "local_proxy_only", ua: "codex_work_desktop/0.159.0-alpha.12.1", originator: "codex_work_desktop", accountID: "acct", version: "0.159.0-alpha.12.1", want: true},
		{name: "local proxy rejects work desktop missing version", policy: "local_proxy_only", ua: "codex_work_desktop/0.159.0-alpha.12.1", originator: "codex_work_desktop", accountID: "acct", want: false},
		{name: "local proxy rejects work desktop missing account", policy: "local_proxy_only", ua: "codex_work_desktop/0.159.0-alpha.12.1", originator: "codex_work_desktop", version: "0.159.0-alpha.12.1", want: false},
		{name: "local proxy rejects work desktop versioned originator", policy: "local_proxy_only", ua: "codex_work_desktop/0.159.0-alpha.12.1", originator: "codex_work_desktop/0.159.0", accountID: "acct", version: "0.159.0-alpha.12.1", want: false},
		{name: "local proxy accepts browser-use oauth shape", policy: "local_proxy_only", ua: "codex-browser-use/0.163.0-alpha.10.2 (Windows 10.0.26200; x86_64) unknown (codex-browser-use; 0.1.0)", originator: "codex-browser-use", accountID: "acct", version: "0.163.0-alpha.10.2", want: true},
		{name: "local proxy rejects browser-use missing version", policy: "local_proxy_only", ua: "codex-browser-use/0.163.0", originator: "codex-browser-use", accountID: "acct", want: false},
		{name: "local proxy rejects browser-use blank account", policy: "local_proxy_only", ua: "codex-browser-use/0.163.0", originator: "codex-browser-use", accountID: "  ", version: "0.163.0", want: false},
		{name: "cli rejects browser-use", policy: "cli_only", ua: "codex-browser-use/0.163.0-alpha.10.2 (Windows 10.0.26200; x86_64) unknown (codex-browser-use; 0.1.0)", originator: "codex-browser-use", want: false},
		{name: "local proxy rejects base url oauth missing version", policy: "local_proxy_only", ua: "codex_exec/0.153.4", accountID: "acct", want: false},
		{name: "local proxy rejects api key shape", policy: "local_proxy_only", ua: "codex_exec/0.153.4", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			c.Request.Header.Set("User-Agent", tt.ua)
			c.Request.Header.Set("originator", tt.originator)
			c.Request.Header.Set("chatgpt-account-id", tt.accountID)
			c.Request.Header.Set("version", tt.version)
			require.Equal(t, tt.want, codexClientPolicyMatched(c, tt.policy))
		})
	}
}

func TestEnforceCodexContinuationAccountBoundary(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Request.Header.Set("User-Agent", "codex_exec/0.154.0")
	c.Request.Header.Set("originator", "codex_exec")
	c.Request.Header.Set("chatgpt-account-id", "account-shape")
	c.Request.Header.Set("version", "0.154.0")

	require.True(t, enforceCodexContinuationAccountBoundary(c, &service.Account{Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth}))
	require.False(t, enforceCodexContinuationAccountBoundary(c, &service.Account{Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey}))
	c.Request.Header.Del("version")
	require.False(t, enforceCodexContinuationAccountBoundary(c, &service.Account{Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth}))
}

func TestCodexDesktopDiscoveryShapeIsNotLocalProxyIngress(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/models?client_version=0.153.4", nil)
	c.Request.Header.Set("User-Agent", "codex_chatgpt_desktop/0.153.4")
	c.Request.Header.Set("originator", "codex_chatgpt_desktop")

	assert.False(t, codexLocalProxyRequestMatched(c, c.GetHeader("User-Agent"), c.GetHeader("originator")))
}

func TestCodexTUIContinuationAccountBoundary(t *testing.T) {
	for _, version := range []string{"0.154.0", "0.160.0"} {
		t.Run(version, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			context, _ := gin.CreateTestContext(recorder)
			context.Request = httptest.NewRequest(http.MethodGet, "/v1/models?client_version="+version, nil)
			context.Request.Header.Set("User-Agent", "codex-tui/"+version)
			context.Request.Header.Set("originator", "codex-tui")
			context.Request.Header.Set("chatgpt-account-id", "TEST_ONLY_ACCOUNT")
			account := &service.Account{Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth}
			require.False(t, enforceCodexContinuationAccountBoundary(context, account))
			context.Request.Header.Set("version", version)
			require.True(t, enforceCodexContinuationAccountBoundary(context, account))
			context.Request.Header.Del("chatgpt-account-id")
			require.False(t, enforceCodexContinuationAccountBoundary(context, account))
		})
	}
}

func TestOpenAIHandleStreamingAwareError_NonStreaming(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)

	h := &OpenAIGatewayHandler{}
	h.handleStreamingAwareError(c, http.StatusBadGateway, "upstream_error", "test error", false)

	// 非流式应返回 JSON 响应
	assert.Equal(t, http.StatusBadGateway, w.Code)

	var parsed map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &parsed)
	require.NoError(t, err)
	errorObj, ok := parsed["error"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "upstream_error", errorObj["type"])
	assert.Equal(t, "test error", errorObj["message"])
}

func TestReadRequestBodyWithPrealloc(t *testing.T) {
	payload := `{"model":"gpt-5","input":"hello"}`
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(payload))
	req.ContentLength = int64(len(payload))

	body, err := pkghttputil.ReadRequestBodyWithPrealloc(req)
	require.NoError(t, err)
	require.Equal(t, payload, string(body))
}

func TestReadRequestBodyWithPrealloc_MaxBytesError(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(strings.Repeat("x", 8)))
	req.Body = http.MaxBytesReader(rec, req.Body, 4)

	_, err := pkghttputil.ReadRequestBodyWithPrealloc(req)
	require.Error(t, err)
	var maxErr *http.MaxBytesError
	require.ErrorAs(t, err, &maxErr)
}

func TestDecodeOpenAIRequestBody_Zstd(t *testing.T) {
	payload := []byte(`{"model":"gpt-5.3-codex","stream":true,"input":"hello"}`)
	var compressed bytes.Buffer
	encoder, err := zstd.NewWriter(&compressed)
	require.NoError(t, err)
	_, err = encoder.Write(payload)
	require.NoError(t, err)
	require.NoError(t, encoder.Close())
	wireBody := append([]byte(nil), compressed.Bytes()...)

	decoded, encoded, err := decodeOpenAIRequestBody(wireBody, "zstd", 1<<20)
	require.NoError(t, err)
	require.True(t, encoded)
	require.Equal(t, payload, decoded)
	require.Equal(t, compressed.Bytes(), wireBody, "inspection decode must not mutate wire bytes")

	_, _, err = decodeOpenAIRequestBody(wireBody, "zstd", int64(len(payload)-1))
	require.ErrorContains(t, err, "decoded request body exceeds")

	_, _, err = decodeOpenAIRequestBody(payload, "br", 1<<20)
	require.ErrorContains(t, err, "unsupported request content encoding")
}

func TestShouldPreserveOpenAIEncodedWireBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Request.Header.Set("User-Agent", "codex_cli_rs/0.153.4")
	c.Request.Header.Set("originator", "codex_cli_rs")

	relay := &service.Account{
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeAPIKey,
		Extra: map[string]any{
			"openai_upstream_protocol": service.OpenAIUpstreamProtocolCodexNativeRelayV1,
		},
	}
	require.True(t, shouldPreserveOpenAIEncodedWireBody(c, relay))
	require.True(t, shouldPreserveOpenAIEncodedWireBody(c, &service.Account{Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth}))
	require.False(t, shouldPreserveOpenAIEncodedWireBody(c, &service.Account{Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey}))

	c.Request.Header.Set("User-Agent", "curl/8.0")
	c.Request.Header.Del("originator")
	require.False(t, shouldPreserveOpenAIEncodedWireBody(c, relay))
}

func TestOpenAIEnsureForwardErrorResponse_WritesFallbackWhenNotWritten(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)

	h := &OpenAIGatewayHandler{}
	wrote := h.ensureForwardErrorResponse(c, false)

	require.True(t, wrote)
	require.Equal(t, http.StatusBadGateway, w.Code)

	var parsed map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &parsed)
	require.NoError(t, err)
	errorObj, ok := parsed["error"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "upstream_error", errorObj["type"])
	assert.Equal(t, "Upstream request failed", errorObj["message"])
}

func TestOpenAIEnsureForwardErrorResponse_DoesNotOverrideWrittenResponse(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
	c.String(http.StatusTeapot, "already written")

	h := &OpenAIGatewayHandler{}
	wrote := h.ensureForwardErrorResponse(c, false)

	require.False(t, wrote)
	require.Equal(t, http.StatusTeapot, w.Code)
	assert.Equal(t, "already written", w.Body.String())
}

func TestShouldLogOpenAIForwardFailureAsWarn(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("fallback_written_should_not_downgrade", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
		require.False(t, shouldLogOpenAIForwardFailureAsWarn(c, true))
	})

	t.Run("context_nil_should_not_downgrade", func(t *testing.T) {
		require.False(t, shouldLogOpenAIForwardFailureAsWarn(nil, false))
	})

	t.Run("response_not_written_should_not_downgrade", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
		require.False(t, shouldLogOpenAIForwardFailureAsWarn(c, false))
	})

	t.Run("response_already_written_should_downgrade", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
		c.String(http.StatusForbidden, "already written")
		require.True(t, shouldLogOpenAIForwardFailureAsWarn(c, false))
	})
}

func TestOpenAIRecoverResponsesPanic_WritesFallbackResponse(t *testing.T) {
	gin.SetMode(gin.TestMode)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	h := &OpenAIGatewayHandler{}
	streamStarted := false
	require.NotPanics(t, func() {
		func() {
			defer h.recoverResponsesPanic(c, &streamStarted)
			panic("test panic")
		}()
	})

	require.Equal(t, http.StatusBadGateway, w.Code)

	var parsed map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &parsed)
	require.NoError(t, err)

	errorObj, ok := parsed["error"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "upstream_error", errorObj["type"])
	assert.Equal(t, "Upstream request failed", errorObj["message"])
}

func TestOpenAIRecoverResponsesPanic_NoPanicNoWrite(t *testing.T) {
	gin.SetMode(gin.TestMode)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	h := &OpenAIGatewayHandler{}
	streamStarted := false
	require.NotPanics(t, func() {
		func() {
			defer h.recoverResponsesPanic(c, &streamStarted)
		}()
	})

	require.False(t, c.Writer.Written())
	assert.Equal(t, "", w.Body.String())
}

func TestOpenAIRecoverResponsesPanic_DoesNotOverrideWrittenResponse(t *testing.T) {
	gin.SetMode(gin.TestMode)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.String(http.StatusTeapot, "already written")

	h := &OpenAIGatewayHandler{}
	streamStarted := false
	require.NotPanics(t, func() {
		func() {
			defer h.recoverResponsesPanic(c, &streamStarted)
			panic("test panic")
		}()
	})

	require.Equal(t, http.StatusTeapot, w.Code)
	assert.Equal(t, "already written", w.Body.String())
}

func TestOpenAIMissingResponsesDependencies(t *testing.T) {
	t.Run("nil_handler", func(t *testing.T) {
		var h *OpenAIGatewayHandler
		require.Equal(t, []string{"handler"}, h.missingResponsesDependencies())
	})

	t.Run("all_dependencies_missing", func(t *testing.T) {
		h := &OpenAIGatewayHandler{}
		require.Equal(t,
			[]string{"gatewayService", "billingCacheService", "apiKeyService", "concurrencyHelper"},
			h.missingResponsesDependencies(),
		)
	})

	t.Run("all_dependencies_present", func(t *testing.T) {
		h := &OpenAIGatewayHandler{
			gatewayService:      &service.OpenAIGatewayService{},
			billingCacheService: &service.BillingCacheService{},
			apiKeyService:       &service.APIKeyService{},
			concurrencyHelper: &ConcurrencyHelper{
				concurrencyService: &service.ConcurrencyService{},
			},
		}
		require.Empty(t, h.missingResponsesDependencies())
	})
}

func TestOpenAIEnsureResponsesDependencies(t *testing.T) {
	t.Run("missing_dependencies_returns_503", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

		h := &OpenAIGatewayHandler{}
		ok := h.ensureResponsesDependencies(c, nil)

		require.False(t, ok)
		require.Equal(t, http.StatusServiceUnavailable, w.Code)
		var parsed map[string]any
		err := json.Unmarshal(w.Body.Bytes(), &parsed)
		require.NoError(t, err)
		errorObj, exists := parsed["error"].(map[string]any)
		require.True(t, exists)
		assert.Equal(t, "gateway_error", errorObj["type"])
		assert.Equal(t, "gateway_dependencies_missing", errorObj["code"])
		assert.Equal(t, "Service temporarily unavailable", errorObj["message"])
	})

	t.Run("already_written_response_not_overridden", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		c.String(http.StatusTeapot, "already written")

		h := &OpenAIGatewayHandler{}
		ok := h.ensureResponsesDependencies(c, nil)

		require.False(t, ok)
		require.Equal(t, http.StatusTeapot, w.Code)
		assert.Equal(t, "already written", w.Body.String())
	})

	t.Run("dependencies_ready_returns_true_and_no_write", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

		h := &OpenAIGatewayHandler{
			gatewayService:      &service.OpenAIGatewayService{},
			billingCacheService: &service.BillingCacheService{},
			apiKeyService:       &service.APIKeyService{},
			concurrencyHelper: &ConcurrencyHelper{
				concurrencyService: &service.ConcurrencyService{},
			},
		}
		ok := h.ensureResponsesDependencies(c, nil)

		require.True(t, ok)
		require.False(t, c.Writer.Written())
		assert.Equal(t, "", w.Body.String())
	})
}

func TestOpenAIResponses_MissingDependencies_ReturnsServiceUnavailable(t *testing.T) {
	gin.SetMode(gin.TestMode)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"gpt-5","stream":false}`))
	c.Request.Header.Set("Content-Type", "application/json")

	groupID := int64(2)
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
		ID:      10,
		GroupID: &groupID,
	})
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{
		UserID:      1,
		Concurrency: 1,
	})

	// 故意使用未初始化依赖，验证快速失败而不是崩溃。
	h := &OpenAIGatewayHandler{}
	require.NotPanics(t, func() {
		h.Responses(c)
	})

	require.Equal(t, http.StatusServiceUnavailable, w.Code)

	var parsed map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &parsed)
	require.NoError(t, err)

	errorObj, ok := parsed["error"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "gateway_error", errorObj["type"])
	assert.Equal(t, "gateway_dependencies_missing", errorObj["code"])
	assert.Equal(t, "Service temporarily unavailable", errorObj["message"])
}

func TestOpenAIResponses_SetsClientTransportHTTP(t *testing.T) {
	gin.SetMode(gin.TestMode)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses", strings.NewReader(`{"model":"gpt-5"}`))
	c.Request.Header.Set("Content-Type", "application/json")

	h := &OpenAIGatewayHandler{}
	h.Responses(c)

	require.Equal(t, http.StatusUnauthorized, w.Code)
	require.Equal(t, service.OpenAIClientTransportHTTP, service.GetOpenAIClientTransport(c))
}

func TestOpenAIResponses_RejectsMessageIDAsPreviousResponseID(t *testing.T) {
	gin.SetMode(gin.TestMode)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses", strings.NewReader(
		`{"model":"gpt-5.1","stream":false,"previous_response_id":"msg_123456","input":[{"type":"input_text","text":"hello"}]}`,
	))
	c.Request.Header.Set("Content-Type", "application/json")

	groupID := int64(2)
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
		ID:      101,
		GroupID: &groupID,
		User:    &service.User{ID: 1},
	})
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{
		UserID:      1,
		Concurrency: 1,
	})

	h := newOpenAIHandlerForPreviousResponseIDValidation(t, nil)
	h.Responses(c)

	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), "previous_response_id must be a response.id")
}

func TestOpenAIResponsesWebSocket_SetsClientTransportWSWhenUpgradeValid(t *testing.T) {
	gin.SetMode(gin.TestMode)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/openai/v1/responses", nil)
	c.Request.Header.Set("Upgrade", "websocket")
	c.Request.Header.Set("Connection", "Upgrade")

	h := &OpenAIGatewayHandler{}
	h.ResponsesWebSocket(c)

	require.Equal(t, http.StatusUnauthorized, w.Code)
	require.Equal(t, service.OpenAIClientTransportWS, service.GetOpenAIClientTransport(c))
}

func TestOpenAIResponsesWebSocket_InvalidUpgradeDoesNotSetTransport(t *testing.T) {
	gin.SetMode(gin.TestMode)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/openai/v1/responses", nil)

	h := &OpenAIGatewayHandler{}
	h.ResponsesWebSocket(c)

	require.Equal(t, http.StatusUpgradeRequired, w.Code)
	require.Equal(t, service.OpenAIClientTransportUnknown, service.GetOpenAIClientTransport(c))
}

func TestOpenAIResponsesWebSocket_RejectsMessageIDAsPreviousResponseID(t *testing.T) {
	gin.SetMode(gin.TestMode)

	h := newOpenAIHandlerForPreviousResponseIDValidation(t, nil)
	wsServer := newOpenAIWSHandlerTestServer(t, h, middleware.AuthSubject{UserID: 1, Concurrency: 1})
	defer wsServer.Close()

	dialCtx, cancelDial := context.WithTimeout(context.Background(), 3*time.Second)
	clientConn, _, err := coderws.Dial(dialCtx, "ws"+strings.TrimPrefix(wsServer.URL, "http")+"/openai/v1/responses", nil)
	cancelDial()
	require.NoError(t, err)
	defer func() {
		_ = clientConn.CloseNow()
	}()

	writeCtx, cancelWrite := context.WithTimeout(context.Background(), 3*time.Second)
	err = clientConn.Write(writeCtx, coderws.MessageText, []byte(
		`{"type":"response.create","model":"gpt-5.1","stream":false,"previous_response_id":"msg_abc123"}`,
	))
	cancelWrite()
	require.NoError(t, err)

	readCtx, cancelRead := context.WithTimeout(context.Background(), 3*time.Second)
	_, _, err = clientConn.Read(readCtx)
	cancelRead()
	require.Error(t, err)
	var closeErr coderws.CloseError
	require.ErrorAs(t, err, &closeErr)
	require.Equal(t, coderws.StatusPolicyViolation, closeErr.Code)
	require.Contains(t, strings.ToLower(closeErr.Reason), "previous_response_id")
}

func TestOpenAIResponsesWebSocket_PreviousResponseIDKindLoggedBeforeAcquireFailure(t *testing.T) {
	gin.SetMode(gin.TestMode)

	cache := &concurrencyCacheMock{
		acquireUserSlotFn: func(ctx context.Context, userID int64, maxConcurrency int, requestID string) (bool, error) {
			return false, errors.New("user slot unavailable")
		},
	}
	h := newOpenAIHandlerForPreviousResponseIDValidation(t, cache)
	wsServer := newOpenAIWSHandlerTestServer(t, h, middleware.AuthSubject{UserID: 1, Concurrency: 1})
	defer wsServer.Close()

	dialCtx, cancelDial := context.WithTimeout(context.Background(), 3*time.Second)
	clientConn, _, err := coderws.Dial(dialCtx, "ws"+strings.TrimPrefix(wsServer.URL, "http")+"/openai/v1/responses", nil)
	cancelDial()
	require.NoError(t, err)
	defer func() {
		_ = clientConn.CloseNow()
	}()

	writeCtx, cancelWrite := context.WithTimeout(context.Background(), 3*time.Second)
	err = clientConn.Write(writeCtx, coderws.MessageText, []byte(
		`{"type":"response.create","model":"gpt-5.1","stream":false,"previous_response_id":"resp_prev_123"}`,
	))
	cancelWrite()
	require.NoError(t, err)

	readCtx, cancelRead := context.WithTimeout(context.Background(), 3*time.Second)
	_, _, err = clientConn.Read(readCtx)
	cancelRead()
	require.Error(t, err)
	var closeErr coderws.CloseError
	require.ErrorAs(t, err, &closeErr)
	require.Equal(t, coderws.StatusInternalError, closeErr.Code)
	require.Contains(t, strings.ToLower(closeErr.Reason), "failed to acquire user concurrency slot")
}

func TestSetOpenAIClientTransportHTTP(t *testing.T) {
	gin.SetMode(gin.TestMode)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)

	setOpenAIClientTransportHTTP(c)
	require.Equal(t, service.OpenAIClientTransportHTTP, service.GetOpenAIClientTransport(c))
}

func TestSetOpenAIClientTransportWS(t *testing.T) {
	gin.SetMode(gin.TestMode)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)

	setOpenAIClientTransportWS(c)
	require.Equal(t, service.OpenAIClientTransportWS, service.GetOpenAIClientTransport(c))
}

// TestOpenAIHandler_GjsonExtraction 验证 gjson 从请求体中提取 model/stream 的正确性
func TestOpenAIHandler_GjsonExtraction(t *testing.T) {
	tests := []struct {
		name       string
		body       string
		wantModel  string
		wantStream bool
	}{
		{"正常提取", `{"model":"gpt-4","stream":true,"input":"hello"}`, "gpt-4", true},
		{"stream false", `{"model":"gpt-4","stream":false}`, "gpt-4", false},
		{"无 stream 字段", `{"model":"gpt-4"}`, "gpt-4", false},
		{"model 缺失", `{"stream":true}`, "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := []byte(tt.body)
			modelResult := gjson.GetBytes(body, "model")
			model := ""
			if modelResult.Type == gjson.String {
				model = modelResult.String()
			}
			stream := gjson.GetBytes(body, "stream").Bool()
			require.Equal(t, tt.wantModel, model)
			require.Equal(t, tt.wantStream, stream)
		})
	}
}

// TestOpenAIHandler_GjsonValidation 验证修复后的 JSON 合法性和类型校验
func TestOpenAIHandler_GjsonValidation(t *testing.T) {
	// 非法 JSON 被 gjson.ValidBytes 拦截
	require.False(t, gjson.ValidBytes([]byte(`{invalid json`)))

	// model 为数字 → 类型不是 gjson.String，应被拒绝
	body := []byte(`{"model":123}`)
	modelResult := gjson.GetBytes(body, "model")
	require.True(t, modelResult.Exists())
	require.NotEqual(t, gjson.String, modelResult.Type)

	// model 为 null → 类型不是 gjson.String，应被拒绝
	body2 := []byte(`{"model":null}`)
	modelResult2 := gjson.GetBytes(body2, "model")
	require.True(t, modelResult2.Exists())
	require.NotEqual(t, gjson.String, modelResult2.Type)

	// stream 为 string → 类型既不是 True 也不是 False，应被拒绝
	body3 := []byte(`{"model":"gpt-4","stream":"true"}`)
	streamResult := gjson.GetBytes(body3, "stream")
	require.True(t, streamResult.Exists())
	require.NotEqual(t, gjson.True, streamResult.Type)
	require.NotEqual(t, gjson.False, streamResult.Type)

	// stream 为 int → 同上
	body4 := []byte(`{"model":"gpt-4","stream":1}`)
	streamResult2 := gjson.GetBytes(body4, "stream")
	require.True(t, streamResult2.Exists())
	require.NotEqual(t, gjson.True, streamResult2.Type)
	require.NotEqual(t, gjson.False, streamResult2.Type)
}

// TestOpenAIHandler_InstructionsInjection 验证 instructions 的 gjson/sjson 注入逻辑
func TestOpenAIHandler_InstructionsInjection(t *testing.T) {
	// 测试 1：无 instructions → 注入
	body := []byte(`{"model":"gpt-4"}`)
	existing := gjson.GetBytes(body, "instructions").String()
	require.Empty(t, existing)
	newBody, err := sjson.SetBytes(body, "instructions", "test instruction")
	require.NoError(t, err)
	require.Equal(t, "test instruction", gjson.GetBytes(newBody, "instructions").String())

	// 测试 2：已有 instructions → 不覆盖
	body2 := []byte(`{"model":"gpt-4","instructions":"existing"}`)
	existing2 := gjson.GetBytes(body2, "instructions").String()
	require.Equal(t, "existing", existing2)

	// 测试 3：空白 instructions → 注入
	body3 := []byte(`{"model":"gpt-4","instructions":"   "}`)
	existing3 := strings.TrimSpace(gjson.GetBytes(body3, "instructions").String())
	require.Empty(t, existing3)

	// 测试 4：sjson.SetBytes 返回错误时不应 panic
	// 正常 JSON 不会产生 sjson 错误，验证返回值被正确处理
	validBody := []byte(`{"model":"gpt-4"}`)
	result, setErr := sjson.SetBytes(validBody, "instructions", "hello")
	require.NoError(t, setErr)
	require.True(t, gjson.ValidBytes(result))
}

func newOpenAIHandlerForPreviousResponseIDValidation(t *testing.T, cache *concurrencyCacheMock) *OpenAIGatewayHandler {
	t.Helper()
	if cache == nil {
		cache = &concurrencyCacheMock{
			acquireUserSlotFn: func(ctx context.Context, userID int64, maxConcurrency int, requestID string) (bool, error) {
				return true, nil
			},
			acquireAccountSlotFn: func(ctx context.Context, accountID int64, maxConcurrency int, requestID string) (bool, error) {
				return true, nil
			},
		}
	}
	return &OpenAIGatewayHandler{
		gatewayService:      &service.OpenAIGatewayService{},
		billingCacheService: &service.BillingCacheService{},
		apiKeyService:       &service.APIKeyService{},
		concurrencyHelper:   NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatNone, time.Second),
	}
}

func newOpenAIWSHandlerTestServer(t *testing.T, h *OpenAIGatewayHandler, subject middleware.AuthSubject) *httptest.Server {
	t.Helper()
	groupID := int64(2)
	apiKey := &service.APIKey{
		ID:      101,
		GroupID: &groupID,
		User:    &service.User{ID: subject.UserID},
	}
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyAPIKey), apiKey)
		c.Set(string(middleware.ContextKeyUser), subject)
		c.Next()
	})
	router.GET("/openai/v1/responses", h.ResponsesWebSocket)
	return httptest.NewServer(router)
}

type openAIInputModerationClientStub struct {
	texts chan string
}

func (s *openAIInputModerationClientStub) Classify(_ context.Context, text string) (*service.InputModerationClassification, error) {
	s.texts <- text
	return &service.InputModerationClassification{Safety: service.InputModerationSafetySafe}, nil
}

type openAIInputModerationUserRepoStub struct {
	service.UserRepository
}

func (s *openAIInputModerationUserRepoStub) GetByID(_ context.Context, id int64) (*service.User, error) {
	return &service.User{ID: id, Status: service.StatusActive}, nil
}

type openAIInputModerationGroupRepoStub struct {
	service.GroupRepository
	group *service.Group
}

type openAIWSRevalidationAPIKeyRepoStub struct {
	service.APIKeyRepository
	apiKey *service.APIKey
}

type openAIWSInputRiskRepoStub struct {
	service.InputModerationEventRepository
	state *service.UserInputRiskState
}

func (s *openAIWSInputRiskRepoStub) GetUserInputRiskState(context.Context, int64) (*service.UserInputRiskState, error) {
	return s.state, nil
}

func (s *openAIWSRevalidationAPIKeyRepoStub) GetByKeyForAuth(ctx context.Context, key string) (*service.APIKey, error) {
	// The real repository always loads the account deny sets.
	k, err := s.getByKeyForAuthStub(ctx, key)
	if k != nil {
		k.AccountDenyLoaded = true
	}
	return k, err
}

func (s *openAIWSRevalidationAPIKeyRepoStub) getByKeyForAuthStub(_ context.Context, _ string) (*service.APIKey, error) {
	copy := *s.apiKey
	if s.apiKey.User != nil {
		userCopy := *s.apiKey.User
		copy.User = &userCopy
	}
	return &copy, nil
}

func (s *openAIInputModerationGroupRepoStub) GetByIDLite(context.Context, int64) (*service.Group, error) {
	return s.group, nil
}

func TestOpenAIGatewayHandlerSubmitInputModerationExtractsNativeResponsesText(t *testing.T) {
	groupID := int64(7)
	group := &service.Group{
		ID:                     groupID,
		InputModerationEnabled: true,
		UpdatedAt:              time.Now(),
	}
	client := &openAIInputModerationClientStub{texts: make(chan string, 1)}
	cfg := &config.Config{}
	cfg.Gateway.InputModeration.APIKey = "synthetic-test-key"
	cfg.Gateway.InputModeration.WorkerCount = 1
	cfg.Gateway.InputModeration.QueueSize = 4
	cfg.Gateway.InputModeration.RequestTimeoutSeconds = 1
	cfg.Gateway.InputModeration.MaxInputChars = 1024
	moderation := service.NewInputModerationService(
		client,
		nil,
		nil,
		nil,
		nil,
		&openAIInputModerationGroupRepoStub{group: group},
		service.NewUserService(&openAIInputModerationUserRepoStub{}, nil, nil),
		cfg,
	)
	defer moderation.Stop()
	h := &OpenAIGatewayHandler{inputModerationService: moderation}
	apiKey := &service.APIKey{
		ID: 3, UserID: 2, GroupID: &groupID,
		User:  &service.User{ID: 2, Status: service.StatusActive},
		Group: group,
	}

	h.submitOpenAIInputModeration(
		apiKey,
		"req-native",
		[]byte(`{"model":"gpt-5","input":[{"role":"user","content":[{"type":"input_text","text":"review this code"}]}]}`),
		service.InputModerationSourceOpenAIResponsesHTTP,
		1,
	)

	select {
	case text := <-client.texts:
		require.Equal(t, "review this code", text)
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for asynchronous moderation")
	}
}

func TestOpenAIGatewayHandlerRevalidatesUserBeforeLaterWSTurn(t *testing.T) {
	repo := &openAIWSRevalidationAPIKeyRepoStub{apiKey: &service.APIKey{
		ID: 3, Key: "sk-test", Status: service.StatusAPIKeyActive,
		User: &service.User{ID: 2, Status: service.StatusActive},
	}}
	h := &OpenAIGatewayHandler{
		apiKeyService: service.NewAPIKeyService(repo, nil, nil, nil, nil, nil, &config.Config{}),
	}
	original := &service.APIKey{Key: "sk-test"}

	require.NoError(t, h.revalidateOpenAIWSTurn(context.Background(), original, 1))
	require.NoError(t, h.revalidateOpenAIWSTurn(context.Background(), original, 2))

	repo.apiKey.User.Status = service.StatusDisabled
	err := h.revalidateOpenAIWSTurn(context.Background(), original, 3)
	var closeErr *service.OpenAIWSClientCloseError
	require.ErrorAs(t, err, &closeErr)
	require.Equal(t, coderws.StatusPolicyViolation, closeErr.StatusCode())
	require.Equal(t, "user account is not active", closeErr.Reason())
}

func TestOpenAIGatewayHandlerRejectsLaterWSTurnDuringCooldown(t *testing.T) {
	user := &service.User{ID: 2, Status: service.StatusActive}
	repo := &openAIWSRevalidationAPIKeyRepoStub{apiKey: &service.APIKey{
		ID: 3, Key: "sk-test", Status: service.StatusAPIKeyActive, User: user,
	}}
	cfg := &config.Config{}
	cfg.Gateway.InputModeration.WorkerCount = 1
	cfg.Gateway.InputModeration.QueueSize = 1
	blockedUntil := time.Now().Add(30 * time.Minute)
	moderation := service.NewInputModerationService(
		nil,
		&openAIWSInputRiskRepoStub{state: &service.UserInputRiskState{UserID: user.ID, BlockedUntil: &blockedUntil}},
		nil, nil, nil, nil, nil, cfg,
	)
	defer moderation.Stop()
	h := &OpenAIGatewayHandler{
		apiKeyService:          service.NewAPIKeyService(repo, nil, nil, nil, nil, nil, cfg),
		inputModerationService: moderation,
	}

	err := h.revalidateOpenAIWSTurn(context.Background(), &service.APIKey{Key: "sk-test"}, 2)
	var closeErr *service.OpenAIWSClientCloseError
	require.ErrorAs(t, err, &closeErr)
	require.Equal(t, coderws.StatusTryAgainLater, closeErr.StatusCode())
	require.Equal(t, "user access is temporarily suspended", closeErr.Reason())
}

// --- error envelope contract tests ---
//
// These lock the wire format of writeError so monitoring, runbooks, and client
// SDKs can rely on the type/code split and Retry-After hint.

func TestWriteError_NonStreamingEmitsCodeAndRetryAfter(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	h := &OpenAIGatewayHandler{}
	h.writeError(c, errEnvelopeUpstreamUnreachable, false)

	require.Equal(t, http.StatusBadGateway, w.Code)
	require.Equal(t, "30", w.Header().Get("Retry-After"))

	var parsed map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &parsed))
	errorObj, ok := parsed["error"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "upstream_unreachable", errorObj["type"])
	assert.Equal(t, "upstream_request_failed", errorObj["code"])
	assert.Equal(t, "Upstream request failed", errorObj["message"])
}

func TestWriteError_OmitsCodeWhenEnvelopeHasNone(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	h := &OpenAIGatewayHandler{}
	h.writeError(c, gatewayErrorEnvelope{
		Status:  http.StatusInternalServerError,
		Type:    "api_error",
		Message: "boom",
	}, false)

	var parsed map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &parsed))
	errorObj, ok := parsed["error"].(map[string]any)
	require.True(t, ok)
	_, hasCode := errorObj["code"]
	assert.False(t, hasCode, "code field must be omitted when envelope.Code is empty")
	assert.Empty(t, w.Header().Get("Retry-After"))
}

func TestWriteError_StreamingEmitsSSEWithoutHeaderMutation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	h := &OpenAIGatewayHandler{}
	h.writeError(c, errEnvelopeUpstreamUnreachable, true)

	// Headers cannot be set after stream starts; Retry-After must be suppressed.
	assert.Empty(t, w.Header().Get("Retry-After"))

	body := w.Body.String()
	assert.Contains(t, body, "event: error\n")
	assert.Contains(t, body, `"type":"upstream_unreachable"`)
	assert.Contains(t, body, `"code":"upstream_request_failed"`)
	assert.Contains(t, body, `"message":"Upstream request failed"`)
}
