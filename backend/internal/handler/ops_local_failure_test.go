package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	middleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func opsFailureTestQueue(t *testing.T) chan opsErrorLogJob {
	t.Helper()
	resetOpsErrorLoggerStateForTest(t)
	t.Cleanup(func() { resetOpsErrorLoggerStateForTest(t) })
	opsErrorLogOnce.Do(func() {})
	queue := make(chan opsErrorLogJob, 10)
	opsErrorLogMu.Lock()
	opsErrorLogQueue = queue
	opsErrorLogMu.Unlock()
	return queue
}

func TestOpsErrorLoggerRecordsLocalFailureAfterTransportStarts(t *testing.T) {
	queue := opsFailureTestQueue(t)
	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil)
	for _, tc := range []struct {
		name       string
		wireStatus int
		fail       func(*gin.Context)
		wantStatus int
		wantPhase  string
	}{
		{"ws_account_busy", http.StatusSwitchingProtocols, func(c *gin.Context) {
			closeOpenAIClientWSWithOps(c, nil, coderws.StatusTryAgainLater, "account is busy, please retry later")
		}, http.StatusTooManyRequests, "routing"},
		{"ws_no_account", http.StatusSwitchingProtocols, func(c *gin.Context) {
			closeOpenAIClientWSWithOps(c, nil, coderws.StatusTryAgainLater, "no available account")
		}, http.StatusServiceUnavailable, "routing"},
		{"sse_account_wait_timeout", http.StatusOK, func(c *gin.Context) {
			(&OpenAIGatewayHandler{}).handleConcurrencyError(c, context.DeadlineExceeded, "account", true)
		}, http.StatusTooManyRequests, "routing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := gin.New()
			r.GET("/v1/responses", OpsErrorLoggerMiddleware(ops), func(c *gin.Context) {
				setOpsRequestContext(c, "mock-codex-model", true, []byte(`{"model":"mock-codex-model","private_input":"must-not-be-logged"}`))
				setOpsSelectedAccount(c, 18, service.PlatformOpenAI)
				c.Status(tc.wireStatus)
				c.Writer.WriteHeaderNow()
				tc.fail(c)
			})
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/responses", nil))
			require.Equal(t, tc.wireStatus, w.Code, "monitoring must not rewrite the transport status")
			select {
			case job := <-queue:
				require.Equal(t, tc.wantStatus, job.entry.StatusCode)
				require.Equal(t, "mock-codex-model", job.entry.Model)
				require.Equal(t, int64(18), *job.entry.AccountID)
				require.Equal(t, tc.wantPhase, job.entry.ErrorPhase)
				require.Equal(t, "gateway", job.entry.ErrorSource)
				require.Equal(t, "platform", job.entry.ErrorOwner)
				require.Nil(t, job.entry.UpstreamStatusCode, "a local rejection is not an upstream HTTP failure")
				require.NotContains(t, job.entry.ErrorBody, "must-not-be-logged")
				if tc.wireStatus == http.StatusSwitchingProtocols {
					require.Contains(t, job.entry.ErrorBody, `"transport_status_code":101`)
					require.Contains(t, job.entry.ErrorBody, `"websocket_close_code":1013`)
				}
			default:
				t.Fatal("terminal local failure was not queued")
			}
		})
	}
	require.Empty(t, queue)
}

func TestOpsErrorLoggerKeepsSuccessfulUpgradeAndUpstreamErrorsSeparate(t *testing.T) {
	queue := opsFailureTestQueue(t)
	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil)
	r := gin.New()
	r.GET("/v1/responses", OpsErrorLoggerMiddleware(ops), func(c *gin.Context) { c.Status(http.StatusSwitchingProtocols) })
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/responses", nil))
	require.Empty(t, queue, "a successful HTTP 101 alone is not an error")

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	setOpsLocalFailure(c, opsLocalFailure{status: 429, errType: "rate_limit_error", message: "local busy"})
	status, body, local := opsFailureResponse(c, 503, []byte(`{"error":{"message":"upstream original"}}`))
	require.Equal(t, 503, status)
	require.Equal(t, `{"error":{"message":"upstream original"}}`, string(body))
	require.False(t, local, "an existing error response retains its original body")
}

func TestOpenAIWSLocalBusyPreservesCloseFrameAndLogsRequestedModel(t *testing.T) {
	queue := opsFailureTestQueue(t)
	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h := newOpenAIHandlerForPreviousResponseIDValidation(t, &concurrencyCacheMock{
		acquireUserSlotFn: func(context.Context, int64, int, string) (bool, error) { return false, nil },
	})
	r := gin.New()
	r.Use(OpsErrorLoggerMiddleware(ops), func(c *gin.Context) {
		groupID := int64(2)
		c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{ID: 101, GroupID: &groupID, User: &service.User{ID: 1}})
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})
		c.Next()
	})
	r.GET("/openai/v1/responses", h.ResponsesWebSocket)
	server := httptest.NewServer(r)
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, _, err := coderws.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/openai/v1/responses", nil)
	require.NoError(t, err)
	defer func() { _ = conn.CloseNow() }()
	require.NoError(t, conn.Write(ctx, coderws.MessageText, []byte(`{"type":"response.create","model":"mock-requested","tools":[{"type":"image_generation"}]} `)))
	_, _, err = conn.Read(ctx)
	var closeErr coderws.CloseError
	require.ErrorAs(t, err, &closeErr)
	require.Equal(t, coderws.StatusTryAgainLater, closeErr.Code)
	require.Equal(t, "too many concurrent requests, please retry later", closeErr.Reason)
	select {
	case job := <-queue:
		require.Equal(t, "mock-requested", job.entry.Model)
		require.Equal(t, http.StatusTooManyRequests, job.entry.StatusCode)
		require.Equal(t, "request", job.entry.ErrorPhase)
		require.Nil(t, job.entry.AccountID)
		require.Nil(t, job.entry.UpstreamStatusCode)
	case <-ctx.Done():
		t.Fatal("local WebSocket rejection missing from Ops")
	}
}

func TestOpsPhaseRecognizesNativeOAuthNoAccount(t *testing.T) {
	require.Equal(t, "routing", classifyOpsPhase(normalizeOpsErrorType("service_unavailable", ""), "No available OpenAI OAuth account", ""))
}

func TestOpenAIWSFirstReadFailureReason(t *testing.T) {
	deadline := fmt.Errorf("failed to read frame header: %w", context.DeadlineExceeded)
	require.Equal(t, openAIWSFirstMessageClientClosed, openAIWSFirstReadFailureReason(fmt.Errorf("failed to get reader: failed to read frame header: %w", io.EOF), false))
	require.Equal(t, openAIWSFirstMessageClientClosed, openAIWSFirstReadFailureReason(fmt.Errorf("failed to read frame payload: %w", io.ErrUnexpectedEOF), false))
	require.Equal(t, openAIWSFirstMessageClientClosed, openAIWSFirstReadFailureReason(coderws.CloseError{Code: coderws.StatusGoingAway}, false))
	require.Equal(t, openAIWSFirstMessageClientClosed, openAIWSFirstReadFailureReason(&net.OpError{Op: "read", Err: os.NewSyscallError("read", syscall.ECONNRESET)}, false))
	require.Equal(t, openAIWSFirstMessageTimedOut, openAIWSFirstReadFailureReason(deadline, true))
	// The library's own control-frame timeout or a parent deadline is not the first-message wait.
	require.Equal(t, openAIWSFirstMessageMissing, openAIWSFirstReadFailureReason(deadline, false))
	require.Equal(t, openAIWSFirstMessageClientClosed, openAIWSFirstReadFailureReason(fmt.Errorf("failed to get reader: %w", context.Canceled), false))
	require.Equal(t, openAIWSFirstMessageMissing, openAIWSFirstReadFailureReason(errors.New("unexpected protocol error"), false))
	require.Equal(t, openAIWSFirstMessageTooBig, openAIWSFirstReadFailureReason(fmt.Errorf("%w: read limited at 16777217 bytes", coderws.ErrMessageTooBig), false))
	require.Equal(t, openAIWSFirstMessageTooBig, openAIWSFirstReadFailureReason(coderws.CloseError{Code: coderws.StatusMessageTooBig, Reason: "message too big"}, false))
	require.Equal(t, openAIWSFirstMessageTooBig, openAIWSFirstReadFailureReason(fmt.Errorf("%w: read limited at 16777217 bytes", coderws.ErrMessageTooBig), true),
		"a deadline that expired while the 1009 close was sent is not the root cause")
	require.Contains(t, openAIWSFirstMessageTooBig, fmt.Sprintf("%d MiB", openAIWSClientMessageReadLimit>>20))
}

func TestOpenAIWSFirstReadFailureNamesClientCloseAndTimeout(t *testing.T) {
	original := openAIWSFirstMessageTimeout
	t.Cleanup(func() { openAIWSFirstMessageTimeout = original })

	queue := opsFailureTestQueue(t)
	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h := newOpenAIHandlerForPreviousResponseIDValidation(t, &concurrencyCacheMock{})
	r := gin.New()
	r.Use(OpsErrorLoggerMiddleware(ops), func(c *gin.Context) {
		groupID := int64(2)
		c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{ID: 101, GroupID: &groupID, User: &service.User{ID: 1}})
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})
		c.Next()
	})
	r.GET("/openai/v1/responses", h.ResponsesWebSocket)
	server := httptest.NewServer(r)
	defer server.Close()
	url := "ws" + strings.TrimPrefix(server.URL, "http") + "/openai/v1/responses"

	for _, tc := range []struct {
		name    string
		timeout time.Duration
		client  func(*testing.T, *coderws.Conn)
		message string
	}{
		{"tcp_close_without_frame", 10 * time.Second, func(_ *testing.T, conn *coderws.Conn) { _ = conn.CloseNow() }, openAIWSFirstMessageClientClosed},
		{"close_frame", 10 * time.Second, func(_ *testing.T, conn *coderws.Conn) { _ = conn.Close(coderws.StatusGoingAway, "bye") }, openAIWSFirstMessageClientClosed},
		{"proxy_rejects_oversized_frame", 10 * time.Second, func(_ *testing.T, conn *coderws.Conn) { _ = conn.Close(coderws.StatusMessageTooBig, "message too big") }, openAIWSFirstMessageTooBig},
		{"over_gateway_read_limit", 10 * time.Second, func(_ *testing.T, conn *coderws.Conn) {
			ioCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			// The Gateway's 1009 is best effort: it closes without draining the
			// oversized frame, so the client may see a reset instead.
			done := make(chan struct{})
			go func() { _, _, _ = conn.Read(ioCtx); close(done) }()
			payload := `{"type":"response.create","input":"` + strings.Repeat("x", openAIWSClientMessageReadLimit) + `"}`
			_ = conn.Write(ioCtx, coderws.MessageText, []byte(payload))
			<-done
		}, openAIWSFirstMessageTooBig},
		{"silent_client", 200 * time.Millisecond, func(_ *testing.T, conn *coderws.Conn) {
			readCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, _, _ = conn.Read(readCtx)
		}, openAIWSFirstMessageTimedOut},
	} {
		t.Run(tc.name, func(t *testing.T) {
			openAIWSFirstMessageTimeout = tc.timeout
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			conn, resp, err := coderws.Dial(ctx, url, nil)
			require.NoError(t, err)
			defer func() { _ = conn.CloseNow() }()
			require.Equal(t, strconv.Itoa(openAIWSClientMessageReadLimit), resp.Header.Get(openAIWSMaxMessageBytesHeader))
			tc.client(t, conn)
			select {
			case job := <-queue:
				require.Equal(t, tc.message, job.entry.ErrorMessage)
				require.Equal(t, http.StatusBadRequest, job.entry.StatusCode)
				require.Equal(t, "request", job.entry.ErrorPhase)
				require.Equal(t, "client", job.entry.ErrorOwner)
				require.Contains(t, job.entry.ErrorBody, `"transport_status_code":101`)
				require.Equal(t, "P3", job.entry.Severity)
				require.False(t, job.entry.IsBusinessLimited)
				var body struct {
					WaitMS *int64 `json:"websocket_first_frame_wait_ms"`
				}
				require.NoError(t, json.Unmarshal([]byte(job.entry.ErrorBody), &body))
				require.NotNil(t, body.WaitMS)
				require.GreaterOrEqual(t, *body.WaitMS, int64(0))
				require.Less(t, *body.WaitMS, (tc.timeout + 2*time.Second).Milliseconds())
				wantClose := coderws.StatusPolicyViolation
				if tc.message == openAIWSFirstMessageTooBig {
					wantClose = coderws.StatusMessageTooBig
				}
				require.Contains(t, job.entry.ErrorBody, fmt.Sprintf(`"websocket_close_code":%d`, int(wantClose)))
			case <-ctx.Done():
				t.Fatal("first-frame failure missing from Ops")
			}
		})
	}
}

// Codex refuses only messages longer than the advertised value, so a first
// message of exactly that many bytes must pass the Gateway's read limit.
func TestOpenAIWSAdvertisedMaxMessageBytesIsAccepted(t *testing.T) {
	queue := opsFailureTestQueue(t)
	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h := newOpenAIHandlerForPreviousResponseIDValidation(t, &concurrencyCacheMock{})
	r := gin.New()
	r.Use(OpsErrorLoggerMiddleware(ops), func(c *gin.Context) {
		groupID := int64(2)
		c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{ID: 101, GroupID: &groupID, User: &service.User{ID: 1}})
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})
		c.Next()
	})
	r.GET("/openai/v1/responses", h.ResponsesWebSocket)
	server := httptest.NewServer(r)
	defer server.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, resp, err := coderws.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/openai/v1/responses", nil)
	require.NoError(t, err)
	defer func() { _ = conn.CloseNow() }()
	// The literal name Codex reads (codex-api responses_websocket.rs).
	limit, err := strconv.Atoi(resp.Header.Get("x-codex-websocket-max-message-bytes"))
	require.NoError(t, err)
	require.Equal(t, openAIWSClientMessageReadLimit, limit)

	prefix, suffix := `{"type":"response.create","input":"`, `"}`
	payload := prefix + strings.Repeat("x", limit-len(prefix)-len(suffix)) + suffix
	require.Len(t, payload, limit)
	done := make(chan struct{})
	go func() { _, _, _ = conn.Read(ctx); close(done) }()
	require.NoError(t, conn.Write(ctx, coderws.MessageText, []byte(payload)))
	<-done

	select {
	case job := <-queue:
		// Past the read limit: the frame was read whole and rejected by the
		// next check (no model), not as an oversized message.
		require.Equal(t, "model is required in first response.create payload", job.entry.ErrorMessage)
	case <-ctx.Done():
		t.Fatal("first-message rejection missing from Ops")
	}
}

func TestOpenAIWSUpstreamCloseIsLoggedAsProviderFailure(t *testing.T) {
	_, ok := openAIWSUpstreamCloseFailure(-1)
	require.False(t, ok, "no upstream close frame keeps the generic proxy failure")

	queue := opsFailureTestQueue(t)
	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil)
	for _, tc := range []struct {
		upstream   coderws.StatusCode
		wantClient int
	}{
		{coderws.StatusServiceRestart, 1012},
		{coderws.StatusTryAgainLater, 1013},
		{coderws.StatusPolicyViolation, 1011},
	} {
		failure, ok := openAIWSUpstreamCloseFailure(tc.upstream)
		require.True(t, ok)
		require.Equal(t, tc.wantClient, failure.wsCloseCode)
		r := gin.New()
		r.GET("/v1/responses", OpsErrorLoggerMiddleware(ops), func(c *gin.Context) {
			setOpsRequestContext(c, "mock-codex-model", true, nil)
			setOpsSelectedAccount(c, 18, service.PlatformOpenAI)
			c.Status(http.StatusSwitchingProtocols)
			c.Writer.WriteHeaderNow()
			recordAndCloseOpenAIClientWS(c, nil, coderws.StatusCode(failure.wsCloseCode), failure)
		})
		r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/v1/responses", nil))
		job := <-queue
		require.Equal(t, http.StatusBadGateway, job.entry.StatusCode)
		require.Equal(t, "upstream", job.entry.ErrorPhase)
		require.Equal(t, "provider", job.entry.ErrorOwner)
		require.Contains(t, job.entry.ErrorMessage, fmt.Sprintf("upstream websocket closed with %d", int(tc.upstream)))
		require.Contains(t, job.entry.ErrorBody, fmt.Sprintf(`"websocket_close_code":%d`, tc.wantClient))
	}
	require.Empty(t, queue)
}

func TestOpenAIWSBillingRejectionCarriesHTTPReason(t *testing.T) {
	for _, tc := range []struct {
		name        string
		err         error
		status      int
		code        string
		message     string
		closeStatus coderws.StatusCode
	}{
		{"key window", service.ErrAPIKeyRateLimit5hExceeded, http.StatusTooManyRequests, "rate_limit_exceeded", "api key 5小时限额已用完", coderws.StatusPolicyViolation},
		{"balance", service.ErrInsufficientBalance, http.StatusForbidden, "billing_error", "insufficient balance", coderws.StatusPolicyViolation},
		{"billing unavailable", service.ErrBillingServiceUnavailable, http.StatusServiceUnavailable, "billing_service_error", "Billing service temporarily unavailable. Please retry later.", coderws.StatusTryAgainLater},
	} {
		t.Run(tc.name, func(t *testing.T) {
			queue := opsFailureTestQueue(t)
			ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil)
			r := gin.New()
			r.Use(OpsErrorLoggerMiddleware(ops))
			r.GET("/ws", func(c *gin.Context) {
				conn, err := coderws.Accept(c.Writer, c.Request, nil)
				require.NoError(t, err)
				rejectOpenAIWSBilling(c.Request.Context(), c, conn, tc.err)
			})
			server := httptest.NewServer(r)
			defer server.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			conn, _, err := coderws.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/ws", nil)
			require.NoError(t, err)
			defer func() { _ = conn.CloseNow() }()

			_, frame, err := conn.Read(ctx)
			require.NoError(t, err)
			var got struct {
				Type   string `json:"type"`
				Status int    `json:"status"`
				Error  struct{ Type, Code, Message string }
			}
			require.NoError(t, json.Unmarshal(frame, &got))
			require.Equal(t, "error", got.Type)
			require.Equal(t, tc.status, got.Status)
			require.Equal(t, tc.code, got.Error.Code)
			require.Equal(t, tc.code, got.Error.Type, "type mirrors the HTTP error envelope")
			require.Equal(t, tc.message, got.Error.Message)
			_, _, err = conn.Read(ctx)
			var closeErr coderws.CloseError
			require.ErrorAs(t, err, &closeErr)
			require.Equal(t, tc.closeStatus, closeErr.Code)
			require.Equal(t, got.Error.Message, closeErr.Reason)
			select {
			case job := <-queue:
				require.Equal(t, tc.status, job.entry.StatusCode)
				require.Equal(t, got.Error.Message, job.entry.ErrorMessage)
			case <-ctx.Done():
				t.Fatal("billing rejection missing from Ops")
			}
		})
	}
}

func TestCloseOpenAIClientWSCutsReasonOnRuneBoundary(t *testing.T) {
	reason := "a" + strings.Repeat("限", 60) // byte 120 falls inside a rune
	r := gin.New()
	r.GET("/ws", func(c *gin.Context) {
		conn, err := coderws.Accept(c.Writer, c.Request, nil)
		require.NoError(t, err)
		closeOpenAIClientWS(conn, coderws.StatusPolicyViolation, reason)
	})
	server := httptest.NewServer(r)
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, _, err := coderws.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/ws", nil)
	require.NoError(t, err)
	defer func() { _ = conn.CloseNow() }()
	_, _, err = conn.Read(ctx)
	var closeErr coderws.CloseError
	require.ErrorAs(t, err, &closeErr)
	require.Equal(t, coderws.StatusPolicyViolation, closeErr.Code)
	require.Equal(t, "a"+strings.Repeat("限", 39), closeErr.Reason)
}
