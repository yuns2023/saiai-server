package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	openaiwsv2 "github.com/Wei-Shaw/sub2api/internal/service/openai_ws_v2"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

type openAIWSClientFrameConn struct {
	conn *coderws.Conn
}

type openAIWSResumableClientFrame struct {
	messageType coderws.MessageType
	payload     []byte
	err         error
}

// openAIWSResumableClientFrameConn owns the single physical downstream reader
// for the lifetime of the ingress connection. Per-upstream relay cancellation
// only cancels a channel wait; it never cancels coder/websocket.Read and thus
// cannot accidentally close the downstream connection during account failover.
type openAIWSResumableClientFrameConn struct {
	conn    *coderws.Conn
	ctx     context.Context
	cancel  context.CancelFunc
	frames  chan openAIWSResumableClientFrame
	writeMu sync.Mutex
}

const openaiWSV2PassthroughModeFields = "ws_mode=passthrough ws_router=v2"

var _ openaiwsv2.FrameConn = (*openAIWSClientFrameConn)(nil)
var _ openaiwsv2.FrameConn = (*openAIWSResumableClientFrameConn)(nil)

func newOpenAIWSResumableClientFrameConn(ctx context.Context, conn *coderws.Conn) *openAIWSResumableClientFrameConn {
	readCtx, cancel := context.WithCancel(ctx)
	result := &openAIWSResumableClientFrameConn{
		conn:   conn,
		ctx:    readCtx,
		cancel: cancel,
		frames: make(chan openAIWSResumableClientFrame, 4),
	}
	go result.readLoop(readCtx)
	return result
}

func (c *openAIWSResumableClientFrameConn) readLoop(ctx context.Context) {
	defer close(c.frames)
	for {
		messageType, payload, err := c.conn.Read(ctx)
		frame := openAIWSResumableClientFrame{
			messageType: messageType,
			payload:     cloneOpenAIWSPayloadBytes(payload),
			err:         err,
		}
		select {
		case c.frames <- frame:
		case <-ctx.Done():
			return
		}
		if err != nil {
			return
		}
	}
}

func (c *openAIWSResumableClientFrameConn) ReadFrame(ctx context.Context) (coderws.MessageType, []byte, error) {
	if c == nil || c.conn == nil {
		return coderws.MessageText, nil, errOpenAIWSConnClosed
	}
	select {
	case <-ctx.Done():
		return coderws.MessageText, nil, ctx.Err()
	case frame, ok := <-c.frames:
		if !ok {
			return coderws.MessageText, nil, errOpenAIWSConnClosed
		}
		return frame.messageType, frame.payload, frame.err
	}
}

func (c *openAIWSResumableClientFrameConn) WriteFrame(ctx context.Context, msgType coderws.MessageType, payload []byte) error {
	if c == nil || c.conn == nil {
		return errOpenAIWSConnClosed
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	writeCtx := c.ctx
	if deadline, ok := ctx.Deadline(); ok {
		var cancel context.CancelFunc
		writeCtx, cancel = context.WithDeadline(writeCtx, deadline)
		defer cancel()
	}
	return c.conn.Write(writeCtx, msgType, payload)
}

// Close is intentionally a no-op. The ingress handler owns the downstream
// socket; an individual upstream relay must not close it while failover is in
// progress.
func (c *openAIWSResumableClientFrameConn) Close() error {
	return nil
}

func (c *openAIWSResumableClientFrameConn) Stop() {
	if c != nil && c.cancel != nil {
		c.cancel()
	}
}

func openAIWSOptionalString(value string) *string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

func (c *openAIWSClientFrameConn) ReadFrame(ctx context.Context) (coderws.MessageType, []byte, error) {
	if c == nil || c.conn == nil {
		return coderws.MessageText, nil, errOpenAIWSConnClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return c.conn.Read(ctx)
}

func (c *openAIWSClientFrameConn) WriteFrame(ctx context.Context, msgType coderws.MessageType, payload []byte) error {
	if c == nil || c.conn == nil {
		return errOpenAIWSConnClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return c.conn.Write(ctx, msgType, payload)
}

func (c *openAIWSClientFrameConn) Close() error {
	if c == nil || c.conn == nil {
		return nil
	}
	_ = c.conn.Close(coderws.StatusNormalClosure, "")
	_ = c.conn.CloseNow()
	return nil
}

func (s *OpenAIGatewayService) proxyResponsesWebSocketV2Passthrough(
	ctx context.Context,
	c *gin.Context,
	clientConn *coderws.Conn,
	account *Account,
	token string,
	firstClientMessageType coderws.MessageType,
	firstClientMessage []byte,
	hooks *OpenAIWSIngressHooks,
	wsDecision OpenAIWSProtocolDecision,
	resumableClient *openAIWSResumableClientFrameConn,
) error {
	if s == nil {
		return errors.New("service is nil")
	}
	if clientConn == nil {
		return errors.New("client websocket is nil")
	}
	if account == nil {
		return errors.New("account is nil")
	}
	if strings.TrimSpace(token) == "" {
		return errors.New("token is empty")
	}
	requestModel := strings.TrimSpace(gjson.GetBytes(firstClientMessage, "model").String())
	requestPreviousResponseID := strings.TrimSpace(gjson.GetBytes(firstClientMessage, "previous_response_id").String())
	// One brand snapshot for the whole session; per-frame code never reads settings.
	clientBrand := ClientBrandFromGin(c)
	// firstClientMessage may be a migrated or replayed payload; its logical
	// turn's client size comes from the caller and is never re-measured.
	var firstTurnRequestBodyBytes *int64
	if hooks != nil {
		firstTurnRequestBodyBytes = cloneInt64Ptr(hooks.FirstTurnRequestBodyBytes)
	}
	firstFrameIsTurn := strings.TrimSpace(gjson.GetBytes(firstClientMessage, "type").String()) == "response.create"
	clientTurnRequestBodyBytes := func(turn int, payload []byte) *int64 {
		if turn == 1 && firstFrameIsTurn {
			return firstTurnRequestBodyBytes
		}
		// Later turns are relayed as read from the client.
		return RequestBodyBytesOf(payload)
	}
	stateStore := s.getOpenAIWSStateStore()
	userID := getOpenAIUserIDFromContext(c)
	var replayTracker *openAIWSPassthroughReplayTracker
	if resumableClient != nil && account.Type == AccountTypeOAuth && !account.IsOpenAICodexNativeRelay() && (c == nil || c.Request == nil || len(c.Request.Header.Values(openAIWSTurnStateHeader)) == 0) && hooks != nil && hooks.OnAccountExhausted != nil {
		replayTracker = newOpenAIWSPassthroughReplayTracker(stateStore, userID)
	}
	var exhaustedUntil atomic.Int64
	logOpenAIWSV2Passthrough(
		"relay_start account_id=%d model=%s previous_response_id=%s first_message_type=%s first_message_bytes=%d",
		account.ID,
		truncateOpenAIWSLogValue(requestModel, openAIWSLogValueMaxLen),
		truncateOpenAIWSLogValue(requestPreviousResponseID, openAIWSIDValueMaxLen),
		openaiwsv2RelayMessageTypeName(firstClientMessageType),
		len(firstClientMessage),
	)

	wsURL, err := s.buildOpenAIResponsesWSURL(account)
	if err != nil {
		return fmt.Errorf("build ws url: %w", err)
	}
	if (account.IsOpenAICodexNativeRelay() || account.Type == AccountTypeOAuth) && c != nil && c.Request != nil && c.Request.URL != nil && c.Request.URL.RawQuery != "" {
		parsedWSURL, parseErr := url.Parse(wsURL)
		if parseErr != nil {
			return fmt.Errorf("parse native relay ws url: %w", parseErr)
		}
		if parsedWSURL.RawQuery == "" {
			parsedWSURL.RawQuery = c.Request.URL.RawQuery
		} else {
			parsedWSURL.RawQuery += "&" + c.Request.URL.RawQuery
		}
		wsURL = parsedWSURL.String()
	}
	wsHost := "-"
	wsPath := "-"
	if parsedURL, parseErr := url.Parse(wsURL); parseErr == nil && parsedURL != nil {
		wsHost = normalizeOpenAIWSLogValue(parsedURL.Host)
		wsPath = normalizeOpenAIWSLogValue(parsedURL.Path)
	}
	logOpenAIWSV2Passthrough(
		"relay_dial_start account_id=%d ws_host=%s ws_path=%s proxy_enabled=%v",
		account.ID,
		wsHost,
		wsPath,
		account.ProxyID != nil && account.Proxy != nil,
	)

	var headers http.Header
	var installationIDRewriter *openAICodexInstallationIDWSRewriter
	if account.IsOpenAICodexNativeRelay() {
		headers = s.buildOpenAINativeRelayWSHeaders(c, token)
	} else {
		isCodexCLI := false
		if c != nil {
			isCodexCLI = openai.IsCodexOfficialClientByHeaders(c.GetHeader("User-Agent"), c.GetHeader("originator"))
		}
		if account.Type == AccountTypeOAuth && c != nil && c.Request != nil {
			promptCacheKey := gjson.GetBytes(firstClientMessage, "prompt_cache_key").String()
			sessionHash := s.openAISessionHashForTurnState(c, promptCacheKey)
			if err := s.validateOpenAINativeTurnState(c.Request.Context(), account, userID, sessionHash, c.Request.Header); err != nil {
				return NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, err.Error(), err)
			}
			if err := s.validateOpenAINativeFrameTurnState(c, account, firstClientMessage); err != nil {
				return NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, err.Error(), err)
			}
		}
		headers, _ = s.buildOpenAIWSHeaders(c, account, token, wsDecision, isCodexCLI, "", "", "")
		var fallbackHeaders http.Header
		if c != nil && c.Request != nil {
			fallbackHeaders = c.Request.Header
		}
		var rwErr error
		installationIDRewriter, rwErr = s.newOpenAICodexInstallationIDWSRewriter(account, headers, fallbackHeaders, firstClientMessage)
		if rwErr != nil {
			return NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, rwErr.Error(), rwErr)
		}
		installationIDRewriter.rewriteHandshakeHeaders(headers)
	}
	proxyURL := ""
	if account.ProxyID != nil && account.Proxy != nil {
		proxyURL = account.Proxy.URL()
	}

	dialer := s.getOpenAIWSPassthroughDialer()
	if dialer == nil {
		return errors.New("openai ws passthrough dialer is nil")
	}

	dialCtx, cancelDial := context.WithTimeout(ctx, s.openAIWSDialTimeout())
	defer cancelDial()
	if account.IsOpenAIOAuth() || account.IsOpenAICodexNativeRelay() {
		dialCtx = WithNativeCodexRedirectPolicy(dialCtx)
	}
	// Native relay accounts never get a policy (codexTransportPolicyFor
	// returns the zero policy for them).
	upstreamConn, statusCode, handshakeHeaders, err := dialOpenAIWS(dialCtx, dialer, wsURL, headers, proxyURL,
		s.currentCodexWSTransportPolicy(dialCtx, account, headers.Get("User-Agent")))
	if err != nil {
		logOpenAIWSV2Passthrough(
			"relay_dial_failed account_id=%d status_code=%d err=%s",
			account.ID,
			statusCode,
			truncateOpenAIWSLogValue(err.Error(), openAIWSLogValueMaxLen),
		)
		if statusCode == http.StatusTooManyRequests && !account.IsOpenAICodexNativeRelay() {
			if s.rateLimitService != nil {
				s.rateLimitService.HandleUpstreamError(withOpenAIWSHandshakeObservedAt(ctx, err), account, statusCode, handshakeHeaders, nil)
			}
			if replayTracker != nil {
				if hooks.BeforeTurn != nil {
					if validationErr := hooks.BeforeTurn(1); validationErr != nil {
						return validationErr
					}
				}
				if hooks.OnClientTurn != nil {
					if validationErr := hooks.OnClientTurn(1, firstClientMessage); validationErr != nil {
						return validationErr
					}
				}
				replayTracker.RegisterTurnWithRequestBodyBytes(1, firstClientMessageType, firstClientMessage, firstTurnRequestBodyBytes)
				if failure, ready := replayTracker.BuildFailoverError(account.ID, err); ready {
					return failure
				}
			}
		}
		return s.mapOpenAIWSPassthroughDialError(err, statusCode, handshakeHeaders)
	}
	defer func() {
		_ = upstreamConn.Close()
	}()
	s.observeOpenAICodexQuotaHeaders(ctx, account, handshakeHeaders)
	if account.Type == AccountTypeOAuth {
		sessionHash := s.openAISessionHashForTurnState(c, gjson.GetBytes(firstClientMessage, "prompt_cache_key").String())
		if state := handshakeHeaders.Get(openAIWSTurnStateHeader); state != "" && sessionHash != "" {
			s.bindOpenAINativeTurnState(account, userID, sessionHash, state)
		}
	}
	logOpenAIWSV2Passthrough(
		"relay_dial_ok account_id=%d status_code=%d upstream_request_id=%s",
		account.ID,
		statusCode,
		openAIWSHeaderValueForLog(handshakeHeaders, "x-request-id"),
	)

	upstreamFrameConn, ok := upstreamConn.(openaiwsv2.FrameConn)
	if !ok {
		return errors.New("openai ws passthrough upstream connection does not support frame relay")
	}
	upstreamFrameConn = &openAIProviderBudgetFrameConn{FrameConn: upstreamFrameConn, budgetContext: ctx}
	turnResponseHeaders := func() http.Header {
		return openAIWSTurnResponseHeaders(account, handshakeHeaders)
	}

	var turnStateMu sync.Mutex
	turnStateKeys := make(map[int][]string)
	completedTurns := atomic.Int32{}
	var relayClient openaiwsv2.FrameConn = &openAIWSClientFrameConn{conn: clientConn}
	if resumableClient != nil {
		relayClient = resumableClient
	}
	relayResult, relayExit := openaiwsv2.RunEntry(openaiwsv2.EntryInput{
		Ctx:                ctx,
		ClientConn:         relayClient,
		UpstreamConn:       upstreamFrameConn,
		FirstClientMessage: firstClientMessage,
		Options: openaiwsv2.RelayOptions{
			WriteTimeout: s.openAIWSWriteTimeout(),
			IdleTimeout:  s.openAIWSPassthroughIdleTimeout(),
			// After a client disconnect or rejected frame, keep reading until
			// every forwarded turn reports usage, bounded by the WS read timeout
			// (gateway.openai_ws.read_timeout_seconds, default 15m).
			OutstandingTurnDrainTimeout: s.openAIWSReadTimeout(),
			FirstMessageType:            firstClientMessageType,
			FirstClientMessageBytes:     firstTurnRequestBodyBytes,
			BufferResponseStart:         replayTracker != nil,
			ValidateClientFrame:         validateOpenAIWSV2ClientFrame,
			// The final upstream send point for passthrough: the first frame
			// (including an early-429 replay, which becomes the next attempt's
			// first frame) and every later frame.
			TransformClientFrame: func(turn int, _ coderws.MessageType, payload []byte) ([]byte, error) {
				out := payload
				if hooks != nil && hooks.TransformUpstreamPayload != nil {
					transformed, err := hooks.TransformUpstreamPayload(turn, out)
					if err != nil {
						return nil, err
					}
					out = transformed
				}
				rewritten, changed, rwErr := installationIDRewriter.rewriteFrame(out)
				if rwErr != nil {
					return nil, NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, rwErr.Error(), rwErr)
				}
				if changed {
					out = rewritten
				}
				return out, nil
			},
			FilterUpstreamFrame: func(frame openaiwsv2.RelayUpstreamFrame) bool {
				return !hideOpenAICodexQuota(account) || !isOpenAICodexQuotaEvent(frame.Payload)
			},
			TransformUpstreamFrame: func(payload []byte) []byte {
				return normalizeOpenAICodexCapacityError(clientBrand, account, payload)
			},
			OnClientTurn: func(turn int, messageType coderws.MessageType, payload []byte) error {
				if account.IsOpenAIOAuth() {
					if err := s.validateOpenAINativeFrameTurnState(c, account, payload); err != nil {
						return NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, err.Error(), err)
					}
				}
				if hooks != nil && hooks.BeforeTurn != nil {
					if err := hooks.BeforeTurn(turn); err != nil {
						return err
					}
				}
				if hooks != nil && hooks.OnClientTurn != nil {
					if err := hooks.OnClientTurn(turn, payload); err != nil {
						return err
					}
				}
				if account.IsOpenAIOAuth() {
					turnSessionHash := OpenAIAdmittedSessionHash(c)
					if turnSessionHash == "" {
						turnSessionHash = s.GenerateSessionHash(c, payload)
					}
					s.touchOpenAISessionThrottled(ctx, account, turnSessionHash)
				}
				if account.IsOpenAIOAuth() {
					// Handshake state remains bound to this upstream connection;
					// frame metadata belongs only to its own correlated turn.
					keys := openAINativeTurnStateKeys(userID, c.Request.Header, payload)
					turnStateMu.Lock()
					// A pathological number of unfinished turns cannot grow
					// renewal bookkeeping without bound. Relay policy is unchanged.
					if len(turnStateKeys) < 64 && len(keys) > 0 {
						turnStateKeys[turn] = keys
					}
					turnStateMu.Unlock()
				}
				replayTracker.RegisterTurnWithRequestBodyBytes(turn, messageType, payload, clientTurnRequestBodyBytes(turn, payload))
				if exhaustedUntil.Load() > time.Now().Unix() {
					if failure, ready := replayTracker.BuildFailoverError(account.ID, errors.New("observed Codex quota exhausted")); ready {
						return failure
					}
				}
				return nil
			},
			BeforeUpstreamFrame: func(frame openaiwsv2.RelayUpstreamFrame) error {
				s.observeOpenAINativeMetadataTurnState(c, account, s.openAISessionHashForTurnState(c, gjson.GetBytes(firstClientMessage, "prompt_cache_key").String()), frame.Payload)
				eventType := strings.TrimSpace(gjson.GetBytes(frame.Payload, "type").String())
				if eventType == "codex.rate_limits" && account.Type == AccountTypeOAuth && !account.IsOpenAICodexNativeRelay() {
					if snapshot := parseOpenAIWSCodexRateLimitEvent(frame.Payload, time.Now()); snapshot != nil {
						s.updateCodexUsageSnapshot(ctx, account.ID, snapshot)
						if resetAt := codexRateLimitResetAtFromSnapshot(snapshot, time.Now()); resetAt != nil && resetAt.After(time.Now()) {
							exhaustedUntil.Store(resetAt.Unix())
						}
					}
				}
				if frame.MessageType != coderws.MessageText {
					return nil
				}
				if quotaPayload := openAIWSQuotaErrorPayload(frame.Payload); len(quotaPayload) > 0 {
					errCodeRaw, errTypeRaw, errMsgRaw := parseOpenAIWSErrorEventFields(quotaPayload)
					quotaHeaders := openAIWSQuotaErrorHeaders(handshakeHeaders, frame.Payload)
					s.persistOpenAIWSRateLimitSignal(ctx, account, quotaHeaders, quotaPayload, errCodeRaw, errTypeRaw, errMsgRaw)
					if isOpenAIWSRateLimitError(errCodeRaw, errTypeRaw, errMsgRaw) &&
						!frame.WroteCurrentTurn &&
						isOpenAIWSQuotaReplaySafe(frame.Payload) &&
						hooks != nil && hooks.OnAccountExhausted != nil &&
						account.Type == AccountTypeOAuth && !account.IsOpenAICodexNativeRelay() {
						errMessage := strings.TrimSpace(errMsgRaw)
						if errMessage == "" {
							errMessage = "upstream account quota exhausted"
						}
						if failoverErr, ok := replayTracker.BuildFailoverError(account.ID, errors.New(errMessage)); ok {
							logOpenAIWSV2Passthrough(
								"relay_account_failover account_id=%d turn=%d action=suppress_quota_error_and_replay",
								account.ID,
								failoverErr.Turn(),
							)
							return failoverErr
						}
					}
				}
				replayTracker.ObserveUpstreamFrame(frame.Payload)
				return nil
			},
			TurnMetadata: func(turn int, payload []byte) openaiwsv2.RelayTurnMetadata {
				metadata := openaiwsv2.RelayTurnMetadata{
					Turn:               turn,
					RequestModel:       strings.TrimSpace(gjson.GetBytes(payload, "model").String()),
					RequestPayloadHash: HashUsageRequestPayload(payload),
				}
				if effort := extractOpenAIReasoningEffortFromBody(payload, metadata.RequestModel); effort != nil {
					metadata.ReasoningEffort = *effort
				}
				if serviceTier := extractOpenAIServiceTierFromBody(payload); serviceTier != nil {
					metadata.RequestServiceTier = *serviceTier
				}
				return metadata
			},
			OnUsageParseFailure: func(eventType string, usageRaw string) {
				logOpenAIWSV2Passthrough(
					"usage_parse_failed event_type=%s usage_raw=%s",
					truncateOpenAIWSLogValue(eventType, openAIWSLogValueMaxLen),
					truncateOpenAIWSLogValue(usageRaw, openAIWSLogValueMaxLen),
				)
			},
			OnTurnComplete: func(turn openaiwsv2.RelayTurnResult) {
				turnStateMu.Lock()
				keys := turnStateKeys[turn.Turn]
				delete(turnStateKeys, turn.Turn)
				turnStateMu.Unlock()
				// A client-interrupted response keeps its completed items and can be
				// continued, so it renews and binds like a completed one.
				settled := turn.Failure == nil && (turn.TerminalEventType == "response.completed" ||
					turn.TerminalEventType == "response.done" || turn.ClientInterrupted)
				if settled {
					s.renewOpenAINativeTurnStateAfterSuccess(ctx, account, userID, keys)
				}
				if turn.ClientInterrupted {
					// The replay tracker only settles completed/done; drop this turn
					// so it can neither block nor be replayed by a later failover.
					replayTracker.CompleteResponse(turn.RequestID)
				}
				if turn.Failure != nil {
					// Error metadata is persisted from the original provider
					// frame. Remove the selected credential even when it is opaque
					// and would not match the general log redactor's patterns.
					redactCredential := func(value string) string {
						return strings.ReplaceAll(value, token, "[REDACTED]")
					}
					failure := &OpenAIWSUpstreamFailure{
						Turn: turn.Turn, AccountID: account.ID, Model: turn.RequestModel,
						ResponseID: redactCredential(turn.RequestID), EventType: turn.TerminalEventType,
						Status: turn.Failure.Status, ErrorType: redactCredential(turn.Failure.ErrorType),
						Code: redactCredential(turn.Failure.Code), Message: ClientSafeUpstreamErrorMessage(ClientBrand{}, redactCredential(turn.Failure.Message)),
						IncompleteReason:   redactCredential(turn.Failure.IncompleteReason),
						RequestPayloadHash: turn.RequestPayloadHash,
						UpstreamRequestID:  redactCredential(handshakeHeaders.Get("x-request-id")),
						UpstreamCFRay:      openAIWSCFRay(handshakeHeaders),
						RelayDiagnostics:   turn.Diagnostics,
					}
					if hooks != nil && hooks.OnUpstreamError != nil {
						hooks.OnUpstreamError(failure)
					}
					if hooks != nil && hooks.AfterTurn != nil {
						hooks.AfterTurn(turn.Turn, nil, failure)
					}
					return
				}
				completionNo := int(completedTurns.Add(1))
				turnNo := turn.Turn
				if turnNo <= 0 {
					turnNo = completionNo
				}
				requestServiceTier := normalizeOpenAIServiceTier(turn.RequestServiceTier)
				turnResult := &OpenAIForwardResult{
					RequestID: turn.RequestID,
					Usage: OpenAIUsage{
						InputTokens:              turn.Usage.InputTokens,
						OutputTokens:             turn.Usage.OutputTokens,
						CacheCreationInputTokens: turn.Usage.CacheCreationInputTokens,
						CacheReadInputTokens:     turn.Usage.CacheReadInputTokens,
						ReportedServiceTier:      normalizeOpenAIReportedServiceTier(turn.Usage.ServiceTier),
					},
					Model:              turn.RequestModel,
					ReasoningEffort:    openAIWSOptionalString(turn.ReasoningEffort),
					RequestPayloadHash: turn.RequestPayloadHash,
					// Matched turn only; an unmatched terminal stays nil.
					RequestBodyBytes: cloneInt64Ptr(turn.RequestBodyBytes),
					ServiceTier: resolveOpenAIServiceTier(
						normalizeOpenAIReportedServiceTier(turn.Usage.ServiceTier),
						requestServiceTier,
					),
					Stream:          true,
					OpenAIWSMode:    true,
					ResponseHeaders: turnResponseHeaders(),
					Duration:        turn.Duration,
					FirstTokenMs:    turn.FirstTokenMs,
				}
				turnResult.Usage.UnrecognizedReportedServiceTier = unrecognizedOpenAIReportedServiceTier(turn.Usage.ServiceTier)
				logOpenAIWSV2Passthrough(
					"relay_turn_completed account_id=%d turn=%d request_id=%s terminal_event=%s duration_ms=%d first_token_ms=%d input_tokens=%d output_tokens=%d cache_read_tokens=%d",
					account.ID,
					turnNo,
					truncateOpenAIWSLogValue(turnResult.RequestID, openAIWSIDValueMaxLen),
					truncateOpenAIWSLogValue(turn.TerminalEventType, openAIWSLogValueMaxLen),
					turnResult.Duration.Milliseconds(),
					openAIWSFirstTokenMsForLog(turnResult.FirstTokenMs),
					turnResult.Usage.InputTokens,
					turnResult.Usage.OutputTokens,
					turnResult.Usage.CacheReadInputTokens,
				)
				if stateStore != nil && turnResult.RequestID != "" && settled {
					logOpenAIWSBindResponseAccountWarn(
						getOpenAIGroupIDFromContext(c),
						account.ID,
						turnResult.RequestID,
						stateStore.BindResponseAccountForUser(ctx, userID, turnResult.RequestID, account.ID, s.openAIWSResponseStickyTTL()),
					)
				}
				if hooks != nil && hooks.AfterTurn != nil {
					hooks.AfterTurn(turnNo, turnResult, nil)
				}
			},
			OnTrace: func(event openaiwsv2.RelayTraceEvent) {
				logOpenAIWSV2Passthrough(
					"relay_trace account_id=%d stage=%s direction=%s msg_type=%s bytes=%d graceful=%v wrote_downstream=%v err=%s",
					account.ID,
					truncateOpenAIWSLogValue(event.Stage, openAIWSLogValueMaxLen),
					truncateOpenAIWSLogValue(event.Direction, openAIWSLogValueMaxLen),
					truncateOpenAIWSLogValue(event.MessageType, openAIWSLogValueMaxLen),
					event.PayloadBytes,
					event.Graceful,
					event.WroteDownstream,
					truncateOpenAIWSLogValue(event.Error, openAIWSLogValueMaxLen),
				)
			},
		},
	})

	logOpenAIWSV2UnbilledTurns(ctx, account, relayResult)
	result := &OpenAIForwardResult{
		RequestID: relayResult.RequestID,
		Usage: OpenAIUsage{
			InputTokens:              relayResult.Usage.InputTokens,
			OutputTokens:             relayResult.Usage.OutputTokens,
			CacheCreationInputTokens: relayResult.Usage.CacheCreationInputTokens,
			CacheReadInputTokens:     relayResult.Usage.CacheReadInputTokens,
			ReportedServiceTier:      normalizeOpenAIReportedServiceTier(relayResult.Usage.ServiceTier),
		},
		Model:              relayResult.RequestModel,
		ReasoningEffort:    openAIWSOptionalString(relayResult.ReasoningEffort),
		RequestPayloadHash: relayResult.RequestPayloadHash,
		ServiceTier: resolveOpenAIServiceTier(
			normalizeOpenAIReportedServiceTier(relayResult.Usage.ServiceTier),
			normalizeOpenAIServiceTier(relayResult.RequestServiceTier),
		),
		Stream:          true,
		OpenAIWSMode:    true,
		ResponseHeaders: turnResponseHeaders(),
		Duration:        relayResult.Duration,
		FirstTokenMs:    relayResult.FirstTokenMs,
	}
	result.Usage.UnrecognizedReportedServiceTier = unrecognizedOpenAIReportedServiceTier(relayResult.Usage.ServiceTier)

	turnCount := int(completedTurns.Load())
	if relayExit == nil {
		logOpenAIWSV2Passthrough(
			"relay_completed account_id=%d request_id=%s terminal_event=%s duration_ms=%d c2u_frames=%d u2c_frames=%d dropped_frames=%d turns=%d",
			account.ID,
			truncateOpenAIWSLogValue(result.RequestID, openAIWSIDValueMaxLen),
			truncateOpenAIWSLogValue(relayResult.TerminalEventType, openAIWSLogValueMaxLen),
			result.Duration.Milliseconds(),
			relayResult.ClientToUpstreamFrames,
			relayResult.UpstreamToClientFrames,
			relayResult.DroppedDownstreamFrames,
			turnCount,
		)
		// Only observed successful terminal events may produce usage. An error
		// frame or an empty/gracefully closed connection is not a model success.
		return nil
	}
	logOpenAIWSV2Passthrough(
		"relay_failed account_id=%d stage=%s wrote_downstream=%v err=%s duration_ms=%d c2u_frames=%d u2c_frames=%d dropped_frames=%d turns=%d",
		account.ID,
		truncateOpenAIWSLogValue(relayExit.Stage, openAIWSLogValueMaxLen),
		relayExit.WroteDownstream,
		truncateOpenAIWSLogValue(relayErrorText(relayExit.Err), openAIWSLogValueMaxLen),
		result.Duration.Milliseconds(),
		relayResult.ClientToUpstreamFrames,
		relayResult.UpstreamToClientFrames,
		relayResult.DroppedDownstreamFrames,
		turnCount,
	)

	relayErr := relayExit.Err
	if relayExit.Stage == "idle_timeout" {
		relayErr = NewOpenAIWSClientCloseError(
			coderws.StatusPolicyViolation,
			"client websocket idle timeout",
			relayErr,
		)
	}
	turnErr := wrapOpenAIWSIngressTurnError(
		relayExit.Stage,
		relayErr,
		relayExit.WroteDownstream,
	)
	if hooks != nil && hooks.AfterTurn != nil {
		hooks.AfterTurn(turnCount+1, nil, turnErr)
	}
	return turnErr
}

// buildOpenAINativeRelayWSHeaders preserves application-level Codex handshake
// metadata while leaving WebSocket transport headers to coder/websocket. Only
// per-hop authentication and the internal relay chain are replaced.
func (s *OpenAIGatewayService) buildOpenAINativeRelayWSHeaders(c *gin.Context, token string) http.Header {
	headers := make(http.Header)
	if c != nil && c.Request != nil {
		hop := openAIConnectionHeaders(c.Request.Header)
		for key, values := range c.Request.Header {
			if !shouldCopyOpenAINativeRelayWSHeader(key) || hop[strings.ToLower(key)] {
				continue
			}
			for _, value := range values {
				headers.Add(key, value)
			}
		}
		if accountID := strings.TrimSpace(c.GetHeader("chatgpt-account-id")); accountID != "" {
			headers.Set("chatgpt-account-id", accountID)
		}
		headers.Set(
			openAINativeRelayChainHeader,
			appendOpenAINativeRelayChain(c.GetHeader(openAINativeRelayChainHeader), s.openAINativeRelayID()),
		)
	}
	headers.Set("authorization", "Bearer "+token)
	return headers
}

func shouldCopyOpenAINativeRelayWSHeader(key string) bool {
	if !shouldCopyOpenAIRequestHeader(key) {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "sec-websocket-key", "sec-websocket-version", "sec-websocket-extensions", "sec-websocket-accept":
		return false
	default:
		return true
	}
}

func (s *OpenAIGatewayService) mapOpenAIWSPassthroughDialError(
	err error,
	statusCode int,
	handshakeHeaders http.Header,
) error {
	if err == nil {
		return nil
	}
	wrappedErr := err
	var dialErr *openAIWSDialError
	if !errors.As(err, &dialErr) {
		wrappedErr = &openAIWSDialError{
			StatusCode:      statusCode,
			ResponseHeaders: cloneHeader(handshakeHeaders),
			Err:             err,
		}
	}

	if errors.Is(err, context.Canceled) {
		return err
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return NewOpenAIWSClientCloseError(
			coderws.StatusTryAgainLater,
			"upstream websocket connect timeout",
			wrappedErr,
		)
	}
	if statusCode == http.StatusTooManyRequests {
		return NewOpenAIWSClientCloseError(
			coderws.StatusTryAgainLater,
			"upstream websocket is busy, please retry later",
			wrappedErr,
		)
	}
	if statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden {
		return NewOpenAIWSClientCloseError(
			coderws.StatusPolicyViolation,
			"upstream websocket authentication failed",
			wrappedErr,
		)
	}
	if statusCode >= http.StatusBadRequest && statusCode < http.StatusInternalServerError {
		return NewOpenAIWSClientCloseError(
			coderws.StatusPolicyViolation,
			"upstream websocket handshake rejected",
			wrappedErr,
		)
	}
	return fmt.Errorf("openai ws passthrough dial: %w", wrappedErr)
}

func openaiwsv2RelayMessageTypeName(msgType coderws.MessageType) string {
	switch msgType {
	case coderws.MessageText:
		return "text"
	case coderws.MessageBinary:
		return "binary"
	default:
		return fmt.Sprintf("unknown(%d)", msgType)
	}
}

func relayErrorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func openAIWSFirstTokenMsForLog(firstTokenMs *int) int {
	if firstTokenMs == nil {
		return -1
	}
	return *firstTokenMs
}

func logOpenAIWSV2Passthrough(format string, args ...any) {
	logger.LegacyPrintf(
		"service.openai_ws_v2",
		"[OpenAI WS v2 passthrough] %s "+format,
		append([]any{openaiWSV2PassthroughModeFields}, args...)...,
	)
}

// openAIWSCFRayPattern matches a Cloudflare ray id with an optional colo.
var openAIWSCFRayPattern = regexp.MustCompile(`^[0-9a-f]{16}(-[A-Z]{3})?$`)

// openAIWSCFRay returns the handshake's Cloudflare ray id. It identifies the
// upstream connection (not a single turn) when x-request-id is absent.
func openAIWSCFRay(headers http.Header) string {
	if ray := strings.TrimSpace(headers.Get("cf-ray")); openAIWSCFRayPattern.MatchString(ray) {
		return ray
	}
	return ""
}
