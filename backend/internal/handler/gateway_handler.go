package handler

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	pkgerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/geminicli"
	pkghttputil "github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

const gatewayCompatibilityMetricsLogInterval = 1024

// claudeCodeNativeInstallCommand is pinned to the official native installer
// syntax verified by the SAIAI compatibility probe. The version argument is
// supplied only after the admin setting has passed semver validation.
const claudeCodeNativeInstallCommand = "curl -fsSL https://claude.ai/install.sh | bash -s %s"

func claudeCodeNativeVersionInstruction(version string) string {
	return fmt.Sprintf(claudeCodeNativeInstallCommand, version) + " && export DISABLE_AUTOUPDATER=1"
}

var gatewayCompatibilityMetricsLogCounter atomic.Uint64

// GatewayHandler handles API gateway requests
type GatewayHandler struct {
	gatewayService            *service.GatewayService
	geminiCompatService       *service.GeminiMessagesCompatService
	antigravityGatewayService *service.AntigravityGatewayService
	userService               *service.UserService
	billingCacheService       *service.BillingCacheService
	usageService              *service.UsageService
	apiKeyService             *service.APIKeyService
	usageRecordWorkerPool     *service.UsageRecordWorkerPool
	inputModerationService    *service.InputModerationService
	claudeDeviceService       *service.ClaudeDeviceService
	claudeEntrypointObserver  *service.ClaudeEntrypointObservationService
	errorPassthroughService   *service.ErrorPassthroughService
	opsService                *service.OpsService
	concurrencyHelper         *ConcurrencyHelper
	userMsgQueueHelper        *UserMsgQueueHelper
	maxAccountSwitches        int
	maxAccountSwitchesGemini  int
	cfg                       *config.Config
	settingService            *service.SettingService
}

// NewGatewayHandler creates a new GatewayHandler
func NewGatewayHandler(
	gatewayService *service.GatewayService,
	geminiCompatService *service.GeminiMessagesCompatService,
	antigravityGatewayService *service.AntigravityGatewayService,
	userService *service.UserService,
	concurrencyService *service.ConcurrencyService,
	billingCacheService *service.BillingCacheService,
	usageService *service.UsageService,
	apiKeyService *service.APIKeyService,
	usageRecordWorkerPool *service.UsageRecordWorkerPool,
	inputModerationService *service.InputModerationService,
	claudeDeviceService *service.ClaudeDeviceService,
	claudeEntrypointObserver *service.ClaudeEntrypointObservationService,
	errorPassthroughService *service.ErrorPassthroughService,
	opsService *service.OpsService,
	userMsgQueueService *service.UserMessageQueueService,
	cfg *config.Config,
	settingService *service.SettingService,
) *GatewayHandler {
	pingInterval := time.Duration(0)
	maxAccountSwitches := 10
	maxAccountSwitchesGemini := 3
	if cfg != nil {
		pingInterval = time.Duration(cfg.Concurrency.PingInterval) * time.Second
		if cfg.Gateway.MaxAccountSwitches > 0 {
			maxAccountSwitches = cfg.Gateway.MaxAccountSwitches
		}
		if cfg.Gateway.MaxAccountSwitchesGemini > 0 {
			maxAccountSwitchesGemini = cfg.Gateway.MaxAccountSwitchesGemini
		}
	}

	// 初始化用户消息串行队列 helper
	var umqHelper *UserMsgQueueHelper
	if userMsgQueueService != nil && cfg != nil {
		umqHelper = NewUserMsgQueueHelper(userMsgQueueService, SSEPingFormatClaude, pingInterval)
	}

	return &GatewayHandler{
		gatewayService:            gatewayService,
		geminiCompatService:       geminiCompatService,
		antigravityGatewayService: antigravityGatewayService,
		userService:               userService,
		billingCacheService:       billingCacheService,
		usageService:              usageService,
		apiKeyService:             apiKeyService,
		usageRecordWorkerPool:     usageRecordWorkerPool,
		inputModerationService:    inputModerationService,
		claudeDeviceService:       claudeDeviceService,
		claudeEntrypointObserver:  claudeEntrypointObserver,
		errorPassthroughService:   errorPassthroughService,
		opsService:                opsService,
		concurrencyHelper:         NewConcurrencyHelper(concurrencyService, SSEPingFormatClaude, pingInterval),
		userMsgQueueHelper:        umqHelper,
		maxAccountSwitches:        maxAccountSwitches,
		maxAccountSwitchesGemini:  maxAccountSwitchesGemini,
		cfg:                       cfg,
		settingService:            settingService,
	}
}

func (h *GatewayHandler) captureSuccessfulRequestBody(
	c *gin.Context,
	body []byte,
	result *service.ForwardResult,
	apiKey *service.APIKey,
	account *service.Account,
	sessionID *string,
	inboundEndpoint string,
	upstreamEndpoint string,
	requestPayloadHash string,
) {
	if h == nil || h.opsService == nil || c == nil || apiKey == nil || apiKey.ID <= 0 || len(body) == 0 {
		return
	}
	opts, ok := service.GetOpsRequestBodyCaptureOptions(c)
	if !ok {
		return
	}
	if status := c.Writer.Status(); status >= 400 {
		return
	}
	requestBodyJSON, truncated, requestBodyBytes := service.PrepareOpsRequestBodyForCaptureWithLimit(body, opts.MaxBytes)
	if requestBodyJSON == nil || strings.TrimSpace(*requestBodyJSON) == "" {
		return
	}

	requestID := ""
	model := ""
	stream := false
	inputTokens := 0
	outputTokens := 0
	cacheCreationTokens := 0
	cacheReadTokens := 0
	durationMs := int64(0)
	if result != nil {
		requestID = strings.TrimSpace(result.RequestID)
		model = strings.TrimSpace(result.Model)
		stream = result.Stream
		inputTokens = result.Usage.InputTokens
		outputTokens = result.Usage.OutputTokens
		cacheCreationTokens = result.Usage.CacheCreationInputTokens
		cacheReadTokens = result.Usage.CacheReadInputTokens
		durationMs = result.Duration.Milliseconds()
	}
	accountID := int64(0)
	accountName := ""
	platform := ""
	if account != nil {
		accountID = account.ID
		accountName = account.Name
		platform = account.Platform
	}
	apiKeyID := int64(0)
	apiKeyName := ""
	if apiKey != nil {
		apiKeyID = apiKey.ID
		apiKeyName = apiKey.Name
	}
	session := ""
	if sessionID != nil {
		session = strings.TrimSpace(*sessionID)
	}
	bytesLen := 0
	if requestBodyBytes != nil {
		bytesLen = *requestBodyBytes
	}

	fields := []zap.Field{
		zap.String("component", "audit.request_body_capture"),
		zap.String("request_id", requestID),
		zap.Int64("api_key_id", apiKeyID),
		zap.String("api_key_name", apiKeyName),
		zap.Int64("account_id", accountID),
		zap.String("account_name", accountName),
		zap.String("platform", platform),
		zap.String("model", model),
		zap.Bool("stream", stream),
		zap.String("session_id", session),
		zap.String("inbound_endpoint", strings.TrimSpace(inboundEndpoint)),
		zap.String("upstream_endpoint", strings.TrimSpace(upstreamEndpoint)),
		zap.String("request_payload_hash", strings.TrimSpace(requestPayloadHash)),
		zap.Any("inbound_request_headers", service.CaptureOpsRequestHeaders(c.Request)),
		zap.Int("request_body_bytes", bytesLen),
		zap.Bool("request_body_truncated", truncated),
		zap.String("request_body", *requestBodyJSON),
		zap.Int("input_tokens", inputTokens),
		zap.Int("output_tokens", outputTokens),
		zap.Int("cache_creation_tokens", cacheCreationTokens),
		zap.Int("cache_read_tokens", cacheReadTokens),
		zap.Int64("duration_ms", durationMs),
	}

	if opts.CaptureUpstream {
		if snapshot, ok := service.GetOpsUpstreamForwardRequestSnapshot(c); ok && snapshot != nil {
			fields = append(fields,
				zap.String("upstream_request_method", snapshot.Method),
				zap.String("upstream_request_url", snapshot.URL),
				zap.Any("upstream_request_headers", snapshot.Headers),
			)
			upstreamBodyJSON, upstreamTruncated, upstreamBodyBytes := service.PrepareOpsRequestBodyForCaptureWithLimit(snapshot.Body, opts.MaxBytes)
			if upstreamBodyJSON != nil && strings.TrimSpace(*upstreamBodyJSON) != "" {
				upstreamBytesLen := 0
				if upstreamBodyBytes != nil {
					upstreamBytesLen = *upstreamBodyBytes
				}
				fields = append(fields,
					zap.Int("upstream_request_body_bytes", upstreamBytesLen),
					zap.Bool("upstream_request_body_truncated", upstreamTruncated),
					zap.String("upstream_request_body", *upstreamBodyJSON),
				)
			}
		} else {
			fields = append(fields, zap.Bool("upstream_request_snapshot_missing", true))
		}
	}

	capture := &service.OpsInsertRequestCaptureInput{
		Outcome:            "success",
		RequestID:          firstNonEmpty(requestID, c.Writer.Header().Get("x-request-id"), c.Writer.Header().Get("X-Request-Id")),
		ClientRequestID:    gatewayClientRequestID(c),
		Platform:           platform,
		Model:              model,
		RequestPath:        requestPath(c),
		InboundEndpoint:    strings.TrimSpace(inboundEndpoint),
		UpstreamEndpoint:   strings.TrimSpace(upstreamEndpoint),
		Stream:             stream,
		SessionID:          session,
		RequestPayloadHash: strings.TrimSpace(requestPayloadHash),
		UserAgent:          c.GetHeader("User-Agent"),

		InboundRequestHeadersJSON: marshalOpsCapturedHeaders(service.CaptureOpsRequestHeaders(c.Request)),
		InboundRequestBody:        requestBodyJSON,
		InboundRequestTruncated:   truncated,
		InboundRequestBytes:       requestBodyBytes,

		InputTokens:         intPtrOrNil(inputTokens),
		OutputTokens:        intPtrOrNil(outputTokens),
		CacheCreationTokens: intPtrOrNil(cacheCreationTokens),
		CacheReadTokens:     intPtrOrNil(cacheReadTokens),
		DurationMs:          int64PtrOrNil(durationMs),
		CreatedAt:           time.Now(),
	}
	statusCode := c.Writer.Status()
	if statusCode <= 0 {
		statusCode = http.StatusOK
	}
	capture.StatusCode = &statusCode
	capture.UpstreamStatusCode = &statusCode
	if result != nil && result.FirstTokenMs != nil {
		firstTokenMs := int64(*result.FirstTokenMs)
		capture.FirstTokenMs = &firstTokenMs
	}
	if apiKey != nil && apiKey.ID > 0 {
		capture.APIKeyID = &apiKey.ID
		if apiKey.User != nil {
			capture.UserID = &apiKey.User.ID
		}
		if apiKey.GroupID != nil {
			capture.GroupID = apiKey.GroupID
		}
	}
	if account != nil && account.ID > 0 {
		capture.AccountID = &account.ID
	}
	if clientIP := strings.TrimSpace(ip.GetClientIP(c)); clientIP != "" {
		capture.ClientIP = &clientIP
	}
	if opts.CaptureUpstream {
		if snapshot, ok := service.GetOpsUpstreamForwardRequestSnapshot(c); ok && snapshot != nil {
			capture.UpstreamRequestMethod = snapshot.Method
			capture.UpstreamRequestURL = snapshot.URL
			capture.UpstreamRequestHeadersJSON = marshalOpsCapturedHeaders(snapshot.Headers)
			upstreamBodyJSON, upstreamTruncated, upstreamBodyBytes := service.PrepareOpsRequestBodyForCaptureWithLimit(snapshot.Body, opts.MaxBytes)
			capture.UpstreamRequestBody = upstreamBodyJSON
			capture.UpstreamRequestTruncated = upstreamTruncated
			capture.UpstreamRequestBytes = upstreamBodyBytes
		}
		if responseSnapshot, ok := service.GetOpsUpstreamForwardResponseSnapshot(c); ok && responseSnapshot != nil {
			if responseSnapshot.StatusCode > 0 {
				capture.UpstreamStatusCode = &responseSnapshot.StatusCode
			}
			capture.RequestID = firstNonEmpty(capture.RequestID, opsCapturedHeaderValue(responseSnapshot.Headers, "x-request-id", "request-id", "anthropic-request-id"))
			capture.UpstreamResponseHeadersJSON = marshalOpsCapturedHeaders(responseSnapshot.Headers)
			responseBodyJSON, responseTruncated, responseBodyBytes := service.PrepareOpsRequestBodyForCaptureWithLimit(responseSnapshot.Body, opts.MaxBytes)
			capture.UpstreamResponseBody = responseBodyJSON
			capture.UpstreamResponseTruncated = responseTruncated
			capture.UpstreamResponseBytes = responseBodyBytes
		}
	}
	h.recordRequestCaptureAsync(capture)

	logger.L().Info("gateway successful request body captured", fields...)
}

func (h *GatewayHandler) prepareSuccessfulRequestBodyCapture(c *gin.Context, apiKey *service.APIKey) {
	service.ClearOpsRequestBodyCaptureOptions(c)
	if h == nil || h.opsService == nil || c == nil || apiKey == nil || apiKey.ID <= 0 {
		return
	}
	opts, ok := h.opsService.SuccessRequestBodyCaptureOptions(c.Request.Context(), apiKey.ID)
	if !ok {
		return
	}
	service.SetOpsRequestBodyCaptureOptions(c, opts)
}

func (h *GatewayHandler) recordRequestCaptureAsync(input *service.OpsInsertRequestCaptureInput) {
	if h == nil || h.opsService == nil || input == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = h.opsService.RecordRequestCapture(ctx, input)
	}()
}

func marshalOpsCapturedHeaders(headers []service.OpsCapturedHeaderLine) *string {
	if len(headers) == 0 {
		return nil
	}
	raw, err := json.Marshal(headers)
	if err != nil || len(raw) == 0 {
		return nil
	}
	s := string(raw)
	return &s
}

func opsCapturedHeaderValue(headers []service.OpsCapturedHeaderLine, names ...string) string {
	if len(headers) == 0 || len(names) == 0 {
		return ""
	}
	for _, name := range names {
		name = strings.ToLower(strings.TrimSpace(name))
		if name == "" {
			continue
		}
		for _, header := range headers {
			if strings.EqualFold(header.Name, name) {
				return strings.TrimSpace(header.Value)
			}
		}
	}
	return ""
}

func gatewayClientRequestID(c *gin.Context) string {
	if c == nil {
		return ""
	}
	if c.Request != nil {
		if v, ok := c.Request.Context().Value(ctxkey.ClientRequestID).(string); ok {
			if trimmed := strings.TrimSpace(v); trimmed != "" {
				return trimmed
			}
		}
	}
	return strings.TrimSpace(c.GetHeader("x-client-request-id"))
}

func requestPath(c *gin.Context) string {
	if c == nil || c.Request == nil || c.Request.URL == nil {
		return ""
	}
	return c.Request.URL.Path
}

func intPtrOrNil(v int) *int {
	if v == 0 {
		return nil
	}
	return &v
}

func int64PtrOrNil(v int64) *int64 {
	if v == 0 {
		return nil
	}
	return &v
}

func oauthSelectionSource(accountID, sessionBoundAccountID int64, stickyBindingSource string, failover bool) string {
	if failover {
		return "failover"
	}
	if accountID > 0 && accountID == sessionBoundAccountID {
		switch stickyBindingSource {
		case service.StickySessionBindingSourceConfirmed:
			return "sticky_confirmed"
		case service.StickySessionBindingSourcePending:
			return "sticky_pending"
		default:
			return "sticky"
		}
	}
	return "scheduler"
}

func useSuccessOnlySticky(isClaudeCodeClient bool, account *service.Account) bool {
	if account == nil {
		return false
	}
	if account.IsAnthropicOAuthOrSetupToken() {
		return true
	}
	return isClaudeCodeClient && account.Platform == service.PlatformAnthropic
}

// bindSuccessOnlyStickyOnSuccess returns false only when a newer request has
// already migrated the session away from this account.
func (h *GatewayHandler) bindSuccessOnlyStickyOnSuccess(ctx context.Context, groupID *int64, sessionKey string, account *service.Account, isClaudeCodeClient bool, log *zap.Logger) bool {
	if h == nil || h.gatewayService == nil || !useSuccessOnlySticky(isClaudeCodeClient, account) || sessionKey == "" {
		return true
	}
	owned, err := h.gatewayService.ConfirmStickySessionForAccount(ctx, groupID, sessionKey, account)
	if err != nil && log != nil {
		log.Warn("gateway.bind_success_only_sticky_session_failed", zap.Int64("account_id", account.ID), zap.Error(err))
	}
	return owned
}

func (h *GatewayHandler) clearSuccessOnlyStickyOnFailure(ctx context.Context, groupID *int64, sessionKey string, account *service.Account, isClaudeCodeClient bool, log *zap.Logger) {
	if h == nil || h.gatewayService == nil || !useSuccessOnlySticky(isClaudeCodeClient, account) || sessionKey == "" {
		return
	}
	if err := h.gatewayService.ClearStickySessionForAccount(ctx, groupID, sessionKey, account); err != nil {
		if log != nil {
			log.Warn("gateway.clear_success_only_sticky_session_failed", zap.Int64("account_id", account.ID), zap.Error(err))
		}
	}
}

// rejectByInputPrefilter runs the local synchronous jailbreak prefilter before
// the request is forwarded. It returns true when the response was written.
// Any internal failure lets the request through.
func (h *GatewayHandler) rejectByInputPrefilter(c *gin.Context, apiKey *service.APIKey, parsed *service.ParsedRequest, streamStarted bool) bool {
	if h == nil || h.inputModerationService == nil || c == nil || c.Request == nil ||
		apiKey == nil || apiKey.User == nil || apiKey.Group == nil || apiKey.GroupID == nil ||
		!service.PrefilterEnabledForGroup(apiKey.Group) || apiKey.User.IsAdmin() || apiKey.User.IsTrusted {
		// Independent of input_moderation_enabled (see PrefilterEnabledForGroup).
		// Exempt per the auth snapshot: skip extraction (the service re-reads
		// the user before any rejection anyway).
		return false
	}
	text, _ := service.ExtractAnthropicModerationInput(parsed)
	requestID, _ := c.Request.Context().Value(ctxkey.RequestID).(string)
	deviceRef := ""
	if parsed != nil {
		if identity := service.ParseMetadataUserID(strings.TrimSpace(parsed.MetadataUserID)); identity != nil {
			deviceRef = service.ClaudeDeviceLogRef(identity.DeviceID)
		}
	}
	decision := h.inputModerationService.EvaluatePrefilter(c.Request.Context(), service.InputModerationTask{
		RequestID: strings.TrimSpace(requestID),
		UserID:    apiKey.UserID,
		Username:  strings.TrimSpace(apiKey.User.Username),
		DeviceRef: deviceRef,
		APIKeyID:  apiKey.ID,
		GroupID:   *apiKey.GroupID,
		Text:      text,
	}, apiKey.Group, apiKey.User)
	if !decision.Reject {
		return false
	}
	markInputPrefilterRejection(c, streamStarted)
	h.handleStreamingAwareError(c, userScopedRejectStatus(c), "permission_error", service.InputPrefilterRefusalMessage, streamStarted)
	return true
}

// markInputPrefilterRejection prepares a prefilter rejection: the same
// request is rejected again on retry, and Ops records the rejection as the
// user's own business limit (P3), not a service fault.
func markInputPrefilterRejection(c *gin.Context, streamStarted bool) {
	if !streamStarted && !c.Writer.Written() {
		c.Header("x-should-retry", "false")
	}
	service.MarkOpsUserLimit(c)
}

func (h *GatewayHandler) submitInputModeration(c *gin.Context, apiKey *service.APIKey, parsed *service.ParsedRequest) {
	if h == nil || h.inputModerationService == nil || c == nil || c.Request == nil ||
		apiKey == nil || apiKey.User == nil || apiKey.Group == nil || apiKey.GroupID == nil ||
		!h.inputModerationService.EnabledForGroup(apiKey.Group) {
		return
	}
	text, instructions := service.ExtractAnthropicModerationInput(parsed)
	requestID, _ := c.Request.Context().Value(ctxkey.RequestID).(string)
	deviceRef := ""
	if parsed != nil {
		if identity := service.ParseMetadataUserID(strings.TrimSpace(parsed.MetadataUserID)); identity != nil {
			deviceRef = service.ClaudeDeviceLogRef(identity.DeviceID)
		}
	}
	h.inputModerationService.Submit(service.InputModerationTask{
		RequestID:    strings.TrimSpace(requestID),
		UserID:       apiKey.UserID,
		Username:     strings.TrimSpace(apiKey.User.Username),
		DeviceRef:    deviceRef,
		APIKeyID:     apiKey.ID,
		GroupID:      *apiKey.GroupID,
		Text:         text,
		Instructions: service.ScopedModerationInstructions(apiKey.Group, instructions),
	})
}

// userScopedRejectStatus is the HTTP status for rejections that concern only
// this request or its end user: the user's device limit, an input prefilter
// refusal and a model the group blocks. Branded sites answer 400: a downstream
// gateway relaying many end users through one key (official sub2api with
// passthrough) disables its whole upstream API-key account on a 403, cutting
// off every other end user, while a 400 is handed to the client with our
// message and leaves the account schedulable. Unbranded sites keep 403.
func userScopedRejectStatus(c *gin.Context) int {
	if service.ClientBrandFromGin(c).Customized() {
		return http.StatusBadRequest
	}
	return http.StatusForbidden
}

func (h *GatewayHandler) checkClaudeDeviceLimit(c *gin.Context, apiKey *service.APIKey, parsed *service.ParsedRequest, streamStarted bool) bool {
	if h == nil || h.claudeDeviceService == nil || !service.IsClaudeCodeClient(c.Request.Context()) {
		return true
	}
	if strings.HasSuffix(c.Request.URL.Path, "/count_tokens") && (parsed == nil || strings.TrimSpace(parsed.MetadataUserID) == "") {
		return true
	}
	err := h.claudeDeviceService.CheckAndRegister(c.Request.Context(), apiKey, parsed, service.ExtractClientHints(c.Request.Header))
	if err == nil {
		return true
	}
	var limitErr *service.ClaudeDeviceLimitError
	if errors.As(err, &limitErr) {
		// Retrying the same request cannot free a device slot: tell
		// clients (and relaying SAIAI sites in pool mode) not to retry.
		// Only while headers are still writable (no SSE ping flushed yet).
		if !streamStarted && !c.Writer.Written() {
			c.Header("x-should-retry", "false")
		}
		// The user's own device limit (a business limit for Ops).
		service.MarkOpsUserLimit(c)
		h.handleStreamingAwareError(c, userScopedRejectStatus(c), "permission_error", service.ClientBrandFromGin(c).ClaudeDeviceLimitMessage(), streamStarted)
		return false
	}
	h.handleStreamingAwareError(c, http.StatusServiceUnavailable, "api_error", "Unable to validate Claude Code device", streamStarted)
	return false
}

// rebindSmartSwitchGroupState rebuilds the group-bound request state after a
// pre-upstream smart switch. Device capacity, the sticky session hash and the
// Claude OAuth group context all belong to a group; reusing the previous
// group's state would write pinned bindings under the group without accounts.
// It writes the error response and returns false when the request must stop.
func (h *GatewayHandler) rebindSmartSwitchGroupState(c *gin.Context, key *service.APIKey, platform string, parsed *service.ParsedRequest, streamStarted bool) (string, int64, string, bool) {
	if !h.checkClaudeDeviceLimit(c, key, parsed, streamStarted) {
		return "", 0, "", false
	}
	sessionKey, mode, err := h.gatewayService.GenerateStickySessionHashForRequest(c.Request.Context(), key.GroupID, platform, parsed)
	if err != nil {
		h.handleStreamingAwareError(c, http.StatusServiceUnavailable, "api_error", service.ClientBrandFromGin(c).NoAvailableAccountsMessage(err), streamStarted)
		return "", 0, "", false
	}
	if key.GroupID != nil && platform == service.PlatformAnthropic {
		c.Request = c.Request.WithContext(service.WithClaudeOAuthGroupMode(c.Request.Context(), *key.GroupID, mode))
	}
	var boundAccountID int64
	var source string
	if sessionKey != "" {
		boundAccountID, source, _ = h.gatewayService.GetCachedSessionAccountIDWithSource(c.Request.Context(), key.GroupID, sessionKey)
	}
	return sessionKey, boundAccountID, source, true
}

// Messages handles Claude API compatible messages endpoint
// POST /v1/messages
func (h *GatewayHandler) Messages(c *gin.Context) {
	// 从context获取apiKey和user（ApiKeyAuth中间件已设置）
	apiKey, ok := middleware2.GetAPIKeyFromContext(c)
	if !ok {
		h.errorResponse(c, http.StatusUnauthorized, "authentication_error", "Invalid API key")
		return
	}

	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		h.errorResponse(c, http.StatusInternalServerError, "api_error", "User context not found")
		return
	}
	reqLog := requestLogger(
		c,
		"handler.gateway.messages",
		zap.Int64("user_id", subject.UserID),
		zap.Int64("api_key_id", apiKey.ID),
		zap.Any("group_id", apiKey.GroupID),
	)
	defer h.maybeLogCompatibilityFallbackMetrics(reqLog)

	// 读取请求体
	body, err := pkghttputil.ReadRequestBodyWithPrealloc(c.Request)
	if err != nil {
		if maxErr, ok := extractMaxBytesError(err); ok {
			h.errorResponse(c, http.StatusRequestEntityTooLarge, "invalid_request_error", buildBodyTooLargeMessage(maxErr.Limit))
			return
		}
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "Failed to read request body")
		return
	}
	// Freeze the inbound payload size now, before any later rewrite of body.
	requestBodyBytes := service.RequestBodyBytesOf(body)

	if len(body) == 0 {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "Request body is empty")
		return
	}

	setOpsRequestContext(c, "", false, body)

	parsedReq, err := service.ParseGatewayRequest(body, domain.PlatformAnthropic)
	if err != nil {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "Failed to parse request body")
		return
	}
	// The inbound device (public availability statistics): frozen now from
	// the client's own metadata.user_id, before any rewrite; the usage tasks
	// copy it before the enqueue and the Ops logger reads it from c.
	deviceHash := service.StatusDeviceHash(parsedReq.MetadataUserID)
	service.SetOpsDeviceHash(c, deviceHash)
	reqModel := parsedReq.Model
	reqStream := parsedReq.Stream
	reqLog = reqLog.With(zap.String("model", reqModel), zap.Bool("stream", reqStream))
	usageSessionID := service.ResolveClaudeUsageSessionID(parsedReq.MetadataUserID, c.GetHeader("X-Claude-Code-Session-Id"))

	// 设置 max_tokens=1 + haiku 探测请求标识到 context 中
	// 必须在 SetClaudeCodeClientContext 之前设置，因为 ClaudeCodeValidator 需要读取此标识进行绕过判断
	if isMaxTokensOneHaikuRequest(reqModel, parsedReq.MaxTokens, reqStream) {
		ctx := service.WithIsMaxTokensOneHaikuRequest(c.Request.Context(), true, h.metadataBridgeEnabled())
		c.Request = c.Request.WithContext(ctx)
	}

	// 检查是否为 Claude Code 客户端，设置到 context 中（复用已解析请求，避免二次反序列化）。
	SetClaudeCodeClientContext(c, body, parsedReq)
	isClaudeCodeClient := service.IsClaudeCodeClient(c.Request.Context())

	// Claude entrypoint allowlist: checked for every group this request can be
	// sent through. The initial check runs before the version gate so that
	// version-rejected clients are observed too.
	entrypointPolicy := newClaudeEntrypointPolicyState(c, body, parsedReq, subject.UserID, apiKey.ID)
	if !h.applyClaudeEntrypointPolicyForKey(c, entrypointPolicy, apiKey, false) {
		return
	}

	// 版本检查：仅对 Claude Code 客户端，拒绝低于最低版本的请求
	if !h.checkClaudeCodeVersion(c) {
		return
	}

	// 在请求上下文中记录 thinking 状态，供 Antigravity 最终模型 key 推导/模型维度限流使用
	c.Request = c.Request.WithContext(service.WithThinkingEnabled(c.Request.Context(), parsedReq.ThinkingEnabled, h.metadataBridgeEnabled()))

	setOpsRequestContext(c, reqModel, reqStream, body)

	// 验证 model 必填
	if reqModel == "" {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "model is required")
		return
	}
	if apiKey.Group != nil && apiKey.Group.IsModelBlocked(reqModel) {
		h.errorResponse(c, userScopedRejectStatus(c), "permission_error", service.ClientBrandFromGin(c).ModelNotAllowedMessage(reqModel))
		return
	}

	// Track if we've started streaming (for error handling)
	streamStarted := false

	// 获取平台：优先使用强制平台（/antigravity 路由，中间件已设置 request.Context），否则使用分组平台。
	platform := ""
	if forcePlatform, ok := middleware2.GetForcePlatformFromContext(c); ok {
		platform = forcePlatform
	} else if apiKey.Group != nil {
		platform = apiKey.Group.Platform
	}

	if err := h.gatewayService.ValidateClaudeOAuthRequestShapeForGroup(c.Request.Context(), c, apiKey.GroupID, platform, parsedReq, body, false); err != nil {
		var clientReqErr *service.ClientRequestError
		if errors.As(err, &clientReqErr) {
			h.handleClientRequestError(c, clientReqErr, streamStarted)
			return
		}
		h.handleStreamingAwareError(c, http.StatusBadRequest, "invalid_request_error", err.Error(), streamStarted)
		return
	}
	if h.rejectByInputPrefilter(c, apiKey, parsedReq, streamStarted) {
		return
	}
	h.submitInputModeration(c, apiKey, parsedReq)

	// 绑定错误透传服务，允许 service 层在非 failover 错误场景复用规则。
	if h.errorPassthroughService != nil {
		service.BindErrorPassthroughService(c, h.errorPassthroughService)
	}

	// 获取订阅信息（可能为nil）- 提前获取用于后续检查
	subscription, _ := middleware2.GetSubscriptionFromContext(c)

	// Owner's hosted Key whose accounts are all shared: answer 403 before
	// any wait can flush an SSE ping (the database is read only when the
	// last registry poll saw the whole group listed by this user).
	if h.writeHostedAccountShared(c, apiKey, streamStarted, false) {
		return
	}
	// Free pricing: a key on an ask tier without a cap is refused before any
	// wait can flush an SSE ping (403 MARKET_CAP_REQUIRED).
	if h.writeMarketCapRequired(c, apiKey, streamStarted) {
		return
	}

	// 0. 检查wait队列是否已满
	maxWait := service.CalculateMaxWait(subject.Concurrency)
	canWait, err := h.concurrencyHelper.IncrementWaitCount(c.Request.Context(), subject.UserID, maxWait)
	waitCounted := false
	if err != nil {
		reqLog.Warn("gateway.user_wait_counter_increment_failed", zap.Error(err))
		// On error, allow request to proceed
	} else if !canWait {
		reqLog.Info("gateway.user_wait_queue_full", zap.Int("max_wait", maxWait))
		// The user's own wait queue (a business limit for Ops).
		h.writeUserWaitQueueFull(c)
		return
	}
	if err == nil && canWait {
		waitCounted = true
	}
	// Ensure we decrement if we exit before acquiring the user slot.
	defer func() {
		if waitCounted {
			h.concurrencyHelper.DecrementWaitCount(c.Request.Context(), subject.UserID)
		}
	}()

	// 1. 首先获取用户并发槽位
	userReleaseFunc, err := h.concurrencyHelper.AcquireUserSlotWithWait(c, userSlotOf(subject), reqStream, &streamStarted)
	if err != nil {
		reqLog.Warn("gateway.user_slot_acquire_failed", zap.Error(err))
		h.handleConcurrencyError(c, err, "user", streamStarted)
		return
	}
	// User slot acquired: no longer waiting in the queue.
	if waitCounted {
		h.concurrencyHelper.DecrementWaitCount(c.Request.Context(), subject.UserID)
		waitCounted = false
	}
	// 在请求结束或 Context 取消时确保释放槽位，避免客户端断开造成泄漏
	userReleaseFunc = wrapReleaseOnDone(c.Request.Context(), userReleaseFunc)
	if userReleaseFunc != nil {
		defer userReleaseFunc()
	}

	// 2. 【新增】Wait后二次检查余额/订阅
	if err := h.billingCacheService.CheckBillingEligibility(c.Request.Context(), apiKey.User, apiKey, apiKey.Group, subscription); err != nil {
		reqLog.Info("gateway.billing_eligibility_check_failed", zap.Error(err))
		status, code, message := billingErrorResponse(c, err)
		h.handleStreamingAwareError(c, status, code, message, streamStarted)
		return
	}
	if !h.checkClaudeDeviceLimit(c, apiKey, parsedReq, streamStarted) {
		return
	}

	// 计算粘性会话hash
	parsedReq.SessionContext = &service.SessionContext{
		ClientIP:  ip.GetClientIP(c),
		UserAgent: c.GetHeader("User-Agent"),
		APIKeyID:  apiKey.ID,
	}
	sessionHash, claudeOAuthMode, sessionErr := h.gatewayService.GenerateStickySessionHashForRequest(c.Request.Context(), apiKey.GroupID, platform, parsedReq)
	if sessionErr != nil {
		h.handleStreamingAwareError(c, http.StatusServiceUnavailable, "api_error", service.ClientBrandFromGin(c).NoAvailableAccountsMessage(sessionErr), streamStarted)
		return
	}
	if apiKey.GroupID != nil && platform == service.PlatformAnthropic {
		c.Request = c.Request.WithContext(service.WithClaudeOAuthGroupMode(c.Request.Context(), *apiKey.GroupID, claudeOAuthMode))
	}
	sessionKey := sessionHash
	if platform == service.PlatformGemini && sessionHash != "" {
		sessionKey = "gemini:" + sessionHash
	}

	// A user-level pointer lets the conversation keep its account (and prompt
	// cache) when the Key's group changes, e.g. smart switching.
	c.Request = c.Request.WithContext(service.WithUserSessionPointer(c.Request.Context(), apiKey.UserID, platform, parsedReq.MetadataUserID))

	// 查询粘性会话绑定的账号 ID
	var sessionBoundAccountID int64
	var stickyBindingSource string
	if sessionKey != "" {
		sessionBoundAccountID, stickyBindingSource, _ = h.gatewayService.GetCachedSessionAccountIDWithSource(c.Request.Context(), apiKey.GroupID, sessionKey)
		if sessionBoundAccountID > 0 {
			prefetchedGroupID := int64(0)
			if apiKey.GroupID != nil {
				prefetchedGroupID = *apiKey.GroupID
			}
			ctx := service.WithPrefetchedStickySession(c.Request.Context(), sessionBoundAccountID, prefetchedGroupID, h.metadataBridgeEnabled())
			c.Request = c.Request.WithContext(ctx)
		}
	}
	// 判断是否真的绑定了粘性会话：有 sessionKey 且已经绑定到某个账号
	hasBoundSession := sessionKey != "" && sessionBoundAccountID > 0

	if platform == service.PlatformGemini {
		fs := NewFailoverState(h.maxAccountSwitchesGemini, hasBoundSession)

		// 单账号分组提前设置 SingleAccountRetry 标记，让 Service 层首次 503 就不设模型限流标记。
		// 避免单账号分组收到 503 (MODEL_CAPACITY_EXHAUSTED) 时设 29s 限流，导致后续请求连续快速失败。
		if h.gatewayService.IsSingleAntigravityAccountGroup(c.Request.Context(), apiKey.GroupID) {
			ctx := service.WithSingleAccountRetry(c.Request.Context(), true, h.metadataBridgeEnabled())
			c.Request = c.Request.WithContext(ctx)
		}

		for {
			selection, err := h.gatewayService.SelectAccountWithLoadAwareness(c.Request.Context(), apiKey.GroupID, sessionKey, reqModel, fs.FailedAccountIDs, "") // Gemini 不使用会话限制
			if err != nil {
				if len(fs.FailedAccountIDs) == 0 {
					h.handleStreamingAwareError(c, http.StatusServiceUnavailable, "api_error", service.ClientBrandFromGin(c).NoAvailableAccountsMessage(err), streamStarted)
					return
				}
				action := fs.HandleSelectionExhausted(c.Request.Context())
				switch action {
				case FailoverContinue:
					ctx := service.WithSingleAccountRetry(c.Request.Context(), true, h.metadataBridgeEnabled())
					c.Request = c.Request.WithContext(ctx)
					continue
				case FailoverCanceled:
					return
				default: // FailoverExhausted
					if fs.LastFailoverErr != nil {
						h.handleFailoverExhausted(c, fs.LastFailoverErr, service.PlatformGemini, streamStarted)
					} else {
						h.handleFailoverExhaustedSimple(c, 502, streamStarted)
					}
					return
				}
			}
			account := selection.Account
			setOpsSelectedAccount(c, account.ID, account.Platform)

			// 检查请求拦截（预热请求、SUGGESTION MODE等）
			if account.IsInterceptWarmupEnabled() {
				interceptType := detectInterceptType(body, reqModel, parsedReq.MaxTokens, reqStream, isClaudeCodeClient)
				if interceptType != InterceptTypeNone {
					if selection.Acquired && selection.ReleaseFunc != nil {
						selection.ReleaseFunc()
					}
					if reqStream {
						sendMockInterceptStream(c, reqModel, interceptType)
					} else {
						sendMockInterceptResponse(c, reqModel, interceptType)
					}
					return
				}
			}

			// 3. 获取账号并发槽位
			accountReleaseFunc := selection.ReleaseFunc
			if !selection.Acquired {
				if selection.WaitPlan == nil {
					h.handleStreamingAwareError(c, http.StatusServiceUnavailable, "api_error", service.ClientBrandFromGin(c).NoAvailableAccountsBareMessage(), streamStarted)
					return
				}
				accountWaitCounted := false
				canWait, err := h.concurrencyHelper.IncrementAccountWaitCount(c.Request.Context(), account.ID, selection.WaitPlan.MaxWaiting)
				if err != nil {
					reqLog.Warn("gateway.account_wait_counter_increment_failed", zap.Int64("account_id", account.ID), zap.Error(err))
				} else if !canWait {
					reqLog.Info("gateway.account_wait_queue_full",
						zap.Int64("account_id", account.ID),
						zap.Int("max_waiting", selection.WaitPlan.MaxWaiting),
					)
					h.handleStreamingAwareError(c, http.StatusTooManyRequests, "rate_limit_error", "Too many pending requests, please retry later", streamStarted)
					return
				}
				if err == nil && canWait {
					accountWaitCounted = true
				}
				releaseWait := func() {
					if accountWaitCounted {
						h.concurrencyHelper.DecrementAccountWaitCount(c.Request.Context(), account.ID)
						accountWaitCounted = false
					}
				}

				accountReleaseFunc, err = h.concurrencyHelper.AcquireAccountSlotForWaitPlan(
					c,
					selection.WaitPlan,
					reqStream,
					&streamStarted,
				)
				if err != nil {
					reqLog.Warn("gateway.account_slot_acquire_failed", zap.Int64("account_id", account.ID), zap.Error(err))
					releaseWait()
					h.handleConcurrencyError(c, err, "account", streamStarted)
					return
				}
				// Slot acquired: no longer waiting in queue.
				releaseWait()
				if !useSuccessOnlySticky(isClaudeCodeClient, account) {
					if err := h.gatewayService.BindStickySession(c.Request.Context(), apiKey.GroupID, sessionKey, account.ID); err != nil {
						reqLog.Warn("gateway.bind_sticky_session_failed", zap.Int64("account_id", account.ID), zap.Error(err))
					}
				}
			}
			// 账号槽位/等待计数需要在超时或断开时安全回收
			accountReleaseFunc = wrapReleaseOnDone(c.Request.Context(), accountReleaseFunc)

			// 转发请求 - 根据账号平台分流
			var result *service.ForwardResult
			requestCtx := c.Request.Context()
			if fs.SwitchCount > 0 {
				requestCtx = service.WithAccountSwitchCount(requestCtx, fs.SwitchCount, h.metadataBridgeEnabled())
			}
			// 记录 Forward 前已写入字节数，Forward 后若增加则说明 SSE 内容已发，禁止 failover
			writerSizeBeforeForward := c.Writer.Size()
			h.prepareSuccessfulRequestBodyCapture(c, apiKey)
			if account.Platform == service.PlatformAntigravity {
				result, err = h.antigravityGatewayService.ForwardGemini(requestCtx, c, account, reqModel, "generateContent", reqStream, body, hasBoundSession)
			} else {
				result, err = h.geminiCompatService.Forward(requestCtx, c, account, body)
			}
			if accountReleaseFunc != nil {
				accountReleaseFunc()
			}
			if err != nil {
				var clientRetryErr *service.ClientRetryableUpstreamError
				if errors.As(err, &clientRetryErr) {
					return
				}
				h.clearSuccessOnlyStickyOnFailure(c.Request.Context(), apiKey.GroupID, sessionKey, account, isClaudeCodeClient, reqLog)
				var clientReqErr *service.ClientRequestError
				if errors.As(err, &clientReqErr) {
					h.handleClientRequestError(c, clientReqErr, streamStarted)
					return
				}

				var failoverErr *service.UpstreamFailoverError
				if errors.As(err, &failoverErr) {
					// 流式内容已写入客户端，无法撤销，禁止 failover 以防止流拼接腐化
					if c.Writer.Size() != writerSizeBeforeForward {
						h.handleFailoverExhausted(c, failoverErr, service.PlatformGemini, true)
						return
					}
					action := fs.HandleFailoverError(c.Request.Context(), h.gatewayService, account.ID, account.Platform, failoverErr)
					switch action {
					case FailoverContinue:
						continue
					case FailoverExhausted:
						h.handleFailoverExhausted(c, fs.LastFailoverErr, service.PlatformGemini, streamStarted)
						return
					case FailoverCanceled:
						return
					}
				}
				wroteFallback := h.ensureForwardErrorResponse(c, streamStarted)
				reqLog.Error("gateway.forward_failed",
					zap.Int64("account_id", account.ID),
					zap.Bool("fallback_error_response_written", wroteFallback),
					zap.Error(err),
				)
				return
			}

			h.bindSuccessOnlyStickyOnSuccess(c.Request.Context(), apiKey.GroupID, sessionKey, account, isClaudeCodeClient, reqLog)

			// RPM 计数递增（Forward 成功后）
			// 注意：TOCTOU 竞态是已知且可接受的设计权衡，与 WindowCost 一致的 soft-limit 模式。
			// 在高并发下可能短暂超出 RPM 限制，但不会导致请求失败。
			if account.IsAnthropicOAuthOrSetupToken() && account.GetBaseRPM() > 0 {
				if err := h.gatewayService.IncrementAccountRPM(c.Request.Context(), account.ID); err != nil {
					reqLog.Warn("gateway.rpm_increment_failed", zap.Int64("account_id", account.ID), zap.Error(err))
				}
			}

			// 捕获请求信息（用于异步记录，避免在 goroutine 中访问 gin.Context）
			userAgent := c.GetHeader("User-Agent")
			clientIP := ip.GetClientIP(c)
			requestPayloadHash := service.HashUsageRequestPayload(body)
			inboundEndpoint := GetInboundEndpoint(c)
			upstreamEndpoint := GetUpstreamEndpoint(c, account.Platform)

			if result.ReasoningEffort == nil {
				result.ReasoningEffort = service.NormalizeClaudeOutputEffort(parsedReq.OutputEffort)
			}
			h.captureSuccessfulRequestBody(c, body, result, apiKey, account, usageSessionID, inboundEndpoint, upstreamEndpoint, requestPayloadHash)
			moderationRef := service.CaptureInputModerationUsageRef(c.Request.Context(), apiKey, service.InputModerationSourceAnthropicMessages, 0)

			// Diagnostic only: raw upstream usage, before async billing conversions.
			service.LogZeroOutputUsage(c.Request.Context(), account, result)

			clientAttestation := middleware2.GetClientAttestation(c)
			clientEntrypoint := entrypointPolicy.clientEntrypointFlag()
			// 使用量记录通过有界 worker 池提交，避免请求热路径创建无界 goroutine。
			h.submitUsageRecordTask(func(ctx context.Context) {
				if err := h.gatewayService.RecordUsage(ctx, &service.RecordUsageInput{
					ClientAttestation:  clientAttestation,
					ClientEntrypoint:   clientEntrypoint,
					ModerationRef:      moderationRef,
					Result:             result,
					APIKey:             apiKey,
					User:               apiKey.User,
					Account:            account,
					Subscription:       subscription,
					SessionID:          usageSessionID,
					InboundEndpoint:    inboundEndpoint,
					UpstreamEndpoint:   upstreamEndpoint,
					UserAgent:          userAgent,
					IPAddress:          clientIP,
					RequestPayloadHash: requestPayloadHash,
					RequestBodyBytes:   requestBodyBytes,
					DeviceHash:         deviceHash,
					ForceCacheBilling:  fs.ForceCacheBilling,
					APIKeyService:      h.apiKeyService,
				}); err != nil {
					logger.L().With(
						zap.String("component", "handler.gateway.messages"),
						zap.Int64("user_id", subject.UserID),
						zap.Int64("api_key_id", apiKey.ID),
						zap.Any("group_id", apiKey.GroupID),
						zap.String("model", reqModel),
						zap.Int64("account_id", account.ID),
					).Error("gateway.record_usage_failed", zap.Error(err))
				}
			})
			return
		}
	}

	smartSwitchExcluded := make(map[int64]bool)
	currentAPIKey := apiKey
	currentSubscription := subscription
	var fallbackGroupID *int64
	if apiKey.Group != nil {
		fallbackGroupID = apiKey.Group.FallbackGroupIDOnInvalidRequest
	}
	fallbackUsed := false
	var sessionInitialSerialDeadline time.Time

	// 单账号分组提前设置 SingleAccountRetry 标记，让 Service 层首次 503 就不设模型限流标记。
	// 避免单账号分组收到 503 (MODEL_CAPACITY_EXHAUSTED) 时设 29s 限流，导致后续请求连续快速失败。
	if h.gatewayService.IsSingleAntigravityAccountGroup(c.Request.Context(), currentAPIKey.GroupID) {
		ctx := service.WithSingleAccountRetry(c.Request.Context(), true, h.metadataBridgeEnabled())
		c.Request = c.Request.WithContext(ctx)
	}

	for {
		fs := NewFailoverState(h.maxAccountSwitches, hasBoundSession)
		retryWithFallback := false

		for {
			// 选择支持该模型的账号
			// Market dispatch: this path runs the final admission, so market
			// buyer candidates may be selected for the Key as billed now.
			c.Request = c.Request.WithContext(service.WithMarketDispatch(c.Request.Context(), currentAPIKey))
			selection, err := h.gatewayService.SelectAccountWithLoadAwareness(c.Request.Context(), currentAPIKey.GroupID, sessionKey, reqModel, fs.FailedAccountIDs, parsedReq.MetadataUserID)
			if err != nil {
				// Free pricing tier outcomes with their own contract (cap
				// required, no seller ≤ cap, queues full, gate reasons).
				if h.writeMarketAskSelectionError(c, err, fs, streamStarted) {
					return
				}
				if len(fs.FailedAccountIDs) == 0 && errors.Is(err, service.ErrNoAvailableAccounts) && advanceSmartSwitch(c, &currentAPIKey, &currentSubscription, smartSwitchExcluded, h.billingCacheService) {
					if shapeErr := h.gatewayService.ValidateClaudeOAuthRequestShapeForGroup(c.Request.Context(), c, currentAPIKey.GroupID, platform, parsedReq, body, false); shapeErr != nil {
						h.handleStreamingAwareError(c, http.StatusBadRequest, "invalid_request_error", shapeErr.Error(), streamStarted)
						return
					}
					if !h.applyClaudeEntrypointPolicyForKey(c, entrypointPolicy, currentAPIKey, streamStarted) {
						return
					}
					var rebound bool
					sessionKey, sessionBoundAccountID, stickyBindingSource, rebound = h.rebindSmartSwitchGroupState(c, currentAPIKey, platform, parsedReq, streamStarted)
					if !rebound {
						return
					}
					hasBoundSession = sessionKey != "" && sessionBoundAccountID > 0
					fs = NewFailoverState(h.maxAccountSwitches, hasBoundSession)
					continue
				}
				if len(fs.FailedAccountIDs) == 0 {
					// Exhausted because a candidate is being shared (pending
					// listing seen in this request), and no other failure:
					// confirm all-shared in the database.
					if errors.Is(err, service.ErrNoAvailableAccounts) && (fs.LastFailoverErr == nil || fs.OnlyMarketInvalidated()) &&
						service.MarketSharedEvidence(c.Request.Context()) && h.writeHostedAccountShared(c, currentAPIKey, streamStarted, true) {
						return
					}
					// No upstream attempt yet (a reselect after a cleared
					// exclusion set still has LastFailoverErr), no fallback
					// group, and no smart switch policy spanning groups.
					if platform == service.PlatformAnthropic && !fallbackUsed && fs.LastFailoverErr == nil &&
						errors.Is(err, service.ErrNoAvailableAccounts) && !smartSwitchSpansGroups(currentAPIKey) &&
						h.writeAllAccountsRateLimited(c, currentAPIKey, reqModel, streamStarted) {
						return
					}
					h.handleStreamingAwareError(c, http.StatusServiceUnavailable, "api_error", service.ClientBrandFromGin(c).NoAvailableAccountsMessage(err), streamStarted)
					return
				}
				action := fs.HandleSelectionExhausted(c.Request.Context())
				switch action {
				case FailoverContinue:
					ctx := service.WithSingleAccountRetry(c.Request.Context(), true, h.metadataBridgeEnabled())
					c.Request = c.Request.WithContext(ctx)
					continue
				case FailoverCanceled:
					return
				default: // FailoverExhausted
					// Only after this owner request saw a candidate refused as
					// shared (or a listing in progress), with no other failure.
					if fs.OnlyMarketInvalidated() && service.MarketSharedEvidence(c.Request.Context()) &&
						errors.Is(err, service.ErrNoAvailableAccounts) && h.writeHostedAccountShared(c, currentAPIKey, streamStarted, true) {
						return
					}
					if fs.LastFailoverErr != nil {
						h.handleFailoverExhaustedAfterSelection(c, fs.LastFailoverErr, err, platform, streamStarted)
					} else {
						h.handleFailoverExhaustedSimple(c, 502, streamStarted)
					}
					return
				}
			}
			c.Request = c.Request.WithContext(service.WithStickyOwnership(c.Request.Context(), selection.StickyOwnership))
			defer h.gatewayService.KeepStickyOwnership(c.Request.Context(), currentAPIKey.GroupID, sessionKey, selection.StickyOwnership)()
			account := selection.Account
			setOpsSelectedAccount(c, account.ID, account.Platform)
			service.SetOpsClaudeOAuthSelectionAttribution(c, account, oauthSelectionSource(account.ID, sessionBoundAccountID, stickyBindingSource, len(fs.FailedAccountIDs) > 0 || fallbackUsed), "messages")

			// 检查请求拦截（预热请求、SUGGESTION MODE等）
			if account.IsInterceptWarmupEnabled() {
				interceptType := detectInterceptType(body, reqModel, parsedReq.MaxTokens, reqStream, isClaudeCodeClient)
				if interceptType != InterceptTypeNone {
					if selection.Acquired && selection.ReleaseFunc != nil {
						selection.ReleaseFunc()
					}
					if reqStream {
						sendMockInterceptStream(c, reqModel, interceptType)
					} else {
						sendMockInterceptResponse(c, reqModel, interceptType)
					}
					return
				}
			}

			var sessionSerialPermit *sessionInitialSerialPermit
			sessionSerialWaited := false
			if h.useSessionInitialSerial(isClaudeCodeClient, sessionKey, account, parsedReq) {
				if sessionInitialSerialDeadline.IsZero() {
					sessionInitialSerialDeadline = time.Now().Add(h.cfg.Gateway.ClaudeSessionInitialSerial.WaitTimeout())
				}
				groupID := int64(0)
				if currentAPIKey.GroupID != nil {
					groupID = *currentAPIKey.GroupID
				}
				var serialErr error
				sessionSerialPermit, serialErr = acquireSessionInitialSerial(
					c, h.gatewayService, groupID, sessionKey, account.ID, sessionInitialSerialDeadline,
					reqStream, &streamStarted, h.concurrencyHelper.pingInterval,
					func() {
						sessionSerialWaited = true
						h.releaseSelectedSlotForSessionWait(selection)
					}, reqLog,
				)
				var clientWriteErr *sessionInitialSerialClientWriteError
				if c.Request.Context().Err() != nil || errors.As(serialErr, &clientWriteErr) {
					sessionSerialPermit.Release()
					if selection.Acquired && selection.ReleaseFunc != nil {
						selection.ReleaseFunc()
					}
					return
				}
				var staleSerial *sessionInitialSerialStaleError
				if errors.As(serialErr, &staleSerial) {
					// An old account generation must reselect, never reopen its gate.
					if selection.Acquired && selection.ReleaseFunc != nil {
						selection.ReleaseFunc()
					}
					// The original per-request sticky prefetch may still point to
					// the old account. Prefer the new generation's account through
					// normal scheduling validation without confirming sticky early.
					c.Request = c.Request.WithContext(service.WithPrefetchedStickySession(c.Request.Context(), staleSerial.accountID, groupID, h.metadataBridgeEnabled()))
					continue
				}
				if serialErr != nil {
					// This is a bounded cost optimization, not an availability gate.
					reqLog.Warn("gateway.session_initial_serial_bypassed", zap.Int64("account_id", account.ID), zap.Error(serialErr))
				}
				if sessionSerialPermit != nil {
					defer sessionSerialPermit.Release()
				}
			}
			if sessionSerialWaited {
				if err := h.billingCacheService.CheckBillingEligibility(c.Request.Context(), currentAPIKey.User, currentAPIKey, currentAPIKey.Group, currentSubscription); err != nil {
					status, code, message := billingErrorResponse(c, err)
					h.handleStreamingAwareError(c, status, code, message, streamStarted)
					return
				}
			}

			// 3. 获取账号并发槽位
			accountReleaseFunc := selection.ReleaseFunc
			if !selection.Acquired {
				if selection.WaitPlan == nil {
					h.handleStreamingAwareError(c, http.StatusServiceUnavailable, "api_error", service.ClientBrandFromGin(c).NoAvailableAccountsBareMessage(), streamStarted)
					return
				}
				accountWaitCounted := false
				canWait, err := h.concurrencyHelper.IncrementAccountWaitCount(c.Request.Context(), account.ID, selection.WaitPlan.MaxWaiting)
				if err != nil {
					reqLog.Warn("gateway.account_wait_counter_increment_failed", zap.Int64("account_id", account.ID), zap.Error(err))
				} else if !canWait {
					if service.MarkMarketAskWaitRace(c.Request.Context(), selection) {
						// Free pricing: the queue filled after the selection read
						// it; reselect (another seller ≤ cap may have room) instead
						// of answering 429.
						reqLog.Info("gateway.market_ask_wait_race", zap.Int64("account_id", account.ID))
						sessionSerialPermit.Release()
						continue
					}
					reqLog.Info("gateway.account_wait_queue_full",
						zap.Int64("account_id", account.ID),
						zap.Int("max_waiting", selection.WaitPlan.MaxWaiting),
					)
					h.handleStreamingAwareError(c, http.StatusTooManyRequests, "rate_limit_error", "Too many pending requests, please retry later", streamStarted)
					return
				}
				if err == nil && canWait {
					accountWaitCounted = true
				}
				releaseWait := func() {
					if accountWaitCounted {
						h.concurrencyHelper.DecrementAccountWaitCount(c.Request.Context(), account.ID)
						accountWaitCounted = false
					}
				}

				accountReleaseFunc, err = h.concurrencyHelper.AcquireAccountSlotForWaitPlan(
					c,
					selection.WaitPlan,
					reqStream,
					&streamStarted,
				)
				if err != nil {
					reqLog.Warn("gateway.account_slot_acquire_failed", zap.Int64("account_id", account.ID), zap.Error(err))
					releaseWait()
					h.handleConcurrencyError(c, err, "account", streamStarted)
					return
				}
				// Slot acquired: no longer waiting in queue.
				releaseWait()
				// Free pricing: after the wait the seller must still be a buyer
				// of the same listing version and ask, at or below the latest
				// cap; otherwise release the lease and reselect (never send
				// above the cap).
				if recheckErr := h.gatewayService.MarketAskRevalidateAfterWait(c.Request.Context(), selection); recheckErr != nil {
					if accountReleaseFunc != nil {
						accountReleaseFunc()
					}
					sessionSerialPermit.Release()
					if h.writeMarketAskTerminal(c, recheckErr, streamStarted) {
						return
					}
					var recheckFailover *service.UpstreamFailoverError
					if errors.As(recheckErr, &recheckFailover) {
						if fs.HandleFailoverError(c.Request.Context(), h.gatewayService, account.ID, account.Platform, recheckFailover) == FailoverCanceled {
							return
						}
						continue
					}
					h.handleStreamingAwareError(c, http.StatusServiceUnavailable, "api_error", service.ClientBrandFromGin(c).NoAvailableAccountsBareMessage(), streamStarted)
					return
				}
				if !useSuccessOnlySticky(isClaudeCodeClient, account) {
					if err := h.gatewayService.BindStickySession(c.Request.Context(), currentAPIKey.GroupID, sessionKey, account.ID); err != nil {
						reqLog.Warn("gateway.bind_sticky_session_failed", zap.Int64("account_id", account.ID), zap.Error(err))
					}
				}
			}
			// 账号槽位/等待计数需要在超时或断开时安全回收
			accountReleaseFunc = wrapReleaseOnDone(c.Request.Context(), accountReleaseFunc)

			// ===== 用户消息串行队列 START =====
			var queueRelease func()
			umqMode := h.getUserMsgQueueMode(account, parsedReq)

			switch umqMode {
			case config.UMQModeSerialize:
				// 串行模式：获取锁 + RPM 延迟 + 释放（当前行为不变）
				baseRPM := account.GetBaseRPM()
				release, qErr := h.userMsgQueueHelper.AcquireWithWait(
					c, account.ID, baseRPM, reqStream, &streamStarted,
					h.cfg.Gateway.UserMessageQueue.WaitTimeout(),
					reqLog,
				)
				if qErr != nil {
					// fail-open: 记录 warn，不阻止请求
					reqLog.Warn("gateway.umq_acquire_failed",
						zap.Int64("account_id", account.ID),
						zap.Error(qErr),
					)
				} else {
					queueRelease = release
				}

			case config.UMQModeThrottle:
				// 软性限速：仅施加 RPM 自适应延迟，不阻塞并发
				baseRPM := account.GetBaseRPM()
				if tErr := h.userMsgQueueHelper.ThrottleWithPing(
					c, account.ID, baseRPM, reqStream, &streamStarted,
					h.cfg.Gateway.UserMessageQueue.WaitTimeout(),
					reqLog,
				); tErr != nil {
					reqLog.Warn("gateway.umq_throttle_failed",
						zap.Int64("account_id", account.ID),
						zap.Error(tErr),
					)
				}

			default:
				if umqMode != "" {
					reqLog.Warn("gateway.umq_unknown_mode",
						zap.String("mode", umqMode),
						zap.Int64("account_id", account.ID),
					)
				}
			}

			// 用 wrapReleaseOnDone 确保 context 取消时自动释放（仅 serialize 模式有 queueRelease）
			queueRelease = wrapReleaseOnDone(c.Request.Context(), queueRelease)
			// Waiting may span a migration. Never start another upstream request
			// with a stale reservation; already dispatched requests can finish.
			ownershipCurrent, ownershipErr := h.gatewayService.StickyOwnershipCurrent(c.Request.Context(), currentAPIKey.GroupID, sessionKey, selection.StickyOwnership)
			if ownershipErr != nil || !ownershipCurrent {
				if queueRelease != nil {
					queueRelease()
				}
				if accountReleaseFunc != nil {
					accountReleaseFunc()
				}
				sessionSerialPermit.Release()
				reqLog.Warn("gateway.session_ownership_changed_before_forward", zap.Int64("account_id", account.ID), zap.Error(ownershipErr))
				h.handleStreamingAwareError(c, http.StatusServiceUnavailable, "api_error", "Session account changed while waiting, please retry", streamStarted)
				return
			}
			// 注入回调到 ParsedRequest：使用外层 wrapper 以便提前清理 AfterFunc
			parsedReq.OnUpstreamAccepted = queueRelease
			parsedReq.OnUpstreamMessageStart = sessionSerialPermit.Release
			// ===== 用户消息串行队列 END =====

			// 转发请求 - 根据账号平台分流
			var result *service.ForwardResult
			requestCtx := c.Request.Context()
			if fs.SwitchCount > 0 {
				requestCtx = service.WithAccountSwitchCount(requestCtx, fs.SwitchCount, h.metadataBridgeEnabled())
			}
			// 记录 Forward 前已写入字节数，Forward 后若增加则说明 SSE 内容已发，禁止 failover
			writerSizeBeforeForward := c.Writer.Size()
			h.prepareSuccessfulRequestBodyCapture(c, currentAPIKey)
			sessionSerialPermit.MarkForwarded()
			// One market attempt per candidate: only the served attempt's
			// admission proof reaches RecordUsage.
			requestCtx, marketAttempt := service.WithMarketAttempt(requestCtx, selection.Market)
			if account.Platform == service.PlatformAntigravity && account.Type != service.AccountTypeAPIKey {
				result, err = h.antigravityGatewayService.Forward(requestCtx, c, account, body, hasBoundSession)
			} else {
				result, err = h.gatewayService.Forward(requestCtx, c, account, parsedReq)
			}

			// 兜底释放串行锁（正常情况已通过回调提前释放）
			if queueRelease != nil {
				queueRelease()
			}
			// 清理回调引用，防止 failover 重试时旧回调被错误调用
			parsedReq.OnUpstreamAccepted = nil
			sessionSerialPermit.Release()
			parsedReq.OnUpstreamMessageStart = nil

			if accountReleaseFunc != nil {
				accountReleaseFunc()
			}
			if err != nil {
				var clientRetryErr *service.ClientRetryableUpstreamError
				if errors.As(err, &clientRetryErr) {
					return
				}
				h.clearSuccessOnlyStickyOnFailure(c.Request.Context(), currentAPIKey.GroupID, sessionKey, account, isClaudeCodeClient, reqLog)
				// Free pricing: a terminal refusal of the final admission
				// (nothing was sent; no other seller can help).
				if h.writeMarketAskTerminal(c, err, streamStarted) {
					return
				}
				var clientReqErr *service.ClientRequestError
				if errors.As(err, &clientReqErr) {
					h.handleClientRequestError(c, clientReqErr, streamStarted)
					return
				}

				// Beta policy block: return 400 immediately, no failover
				var betaBlockedErr *service.BetaBlockedError
				if errors.As(err, &betaBlockedErr) {
					h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", betaBlockedErr.Message)
					return
				}

				var promptTooLongErr *service.PromptTooLongError
				if errors.As(err, &promptTooLongErr) {
					reqLog.Warn("gateway.prompt_too_long_from_antigravity",
						zap.Any("current_group_id", currentAPIKey.GroupID),
						zap.Any("fallback_group_id", fallbackGroupID),
						zap.Bool("fallback_used", fallbackUsed),
					)
					if !fallbackUsed && fallbackGroupID != nil && *fallbackGroupID > 0 {
						fallbackGroup, err := h.gatewayService.ResolveGroupByID(c.Request.Context(), *fallbackGroupID)
						if err != nil {
							if errors.Is(err, service.ErrGroupNotActive) {
								h.errorResponse(c, http.StatusForbidden, "permission_error", "Fallback group is inactive")
								return
							}
							reqLog.Warn("gateway.resolve_fallback_group_failed", zap.Int64("fallback_group_id", *fallbackGroupID), zap.Error(err))
							_ = h.antigravityGatewayService.WriteMappedClaudeError(c, account, promptTooLongErr.StatusCode, promptTooLongErr.RequestID, promptTooLongErr.Body)
							return
						}
						if fallbackGroup.IsModelBlocked(reqModel) {
							h.errorResponse(c, http.StatusForbidden, "permission_error", fmt.Sprintf("Model %s is not allowed for the fallback group", reqModel))
							return
						}
						if fallbackGroup.Platform != service.PlatformAnthropic ||
							fallbackGroup.SubscriptionType == service.SubscriptionTypeSubscription ||
							fallbackGroup.FallbackGroupIDOnInvalidRequest != nil ||
							fallbackGroup.UsesHostedUsage() || apiKey.Group.UsesHostedUsage() ||
							fallbackGroup.MarketTier {
							reqLog.Warn("gateway.fallback_group_invalid",
								zap.Int64("fallback_group_id", fallbackGroup.ID),
								zap.String("fallback_platform", fallbackGroup.Platform),
								zap.String("fallback_subscription_type", fallbackGroup.SubscriptionType),
							)
							_ = h.antigravityGatewayService.WriteMappedClaudeError(c, account, promptTooLongErr.StatusCode, promptTooLongErr.RequestID, promptTooLongErr.Body)
							return
						}
						fallbackAPIKey := cloneAPIKeyWithGroup(apiKey, fallbackGroup)
						if err := h.billingCacheService.CheckBillingEligibility(c.Request.Context(), fallbackAPIKey.User, fallbackAPIKey, fallbackGroup, nil); err != nil {
							status, code, message := billingErrorResponse(c, err)
							h.handleStreamingAwareError(c, status, code, message, streamStarted)
							return
						}
						// 兜底重试按"直接请求兜底分组"处理：清除强制平台，允许按分组平台调度
						ctx := context.WithValue(c.Request.Context(), ctxkey.ForcePlatform, "")
						c.Request = c.Request.WithContext(ctx)
						if !h.applyClaudeEntrypointPolicyForKey(c, entrypointPolicy, fallbackAPIKey, streamStarted) {
							return
						}
						currentAPIKey = fallbackAPIKey
						currentSubscription = nil
						fallbackUsed = true
						retryWithFallback = true
						break
					}
					_ = h.antigravityGatewayService.WriteMappedClaudeError(c, account, promptTooLongErr.StatusCode, promptTooLongErr.RequestID, promptTooLongErr.Body)
					return
				}
				var failoverErr *service.UpstreamFailoverError
				if errors.As(err, &failoverErr) {
					// 流式内容已写入客户端，无法撤销，禁止 failover 以防止流拼接腐化
					if c.Writer.Size() != writerSizeBeforeForward {
						h.handleFailoverExhausted(c, failoverErr, account.Platform, true)
						return
					}
					action := fs.HandleFailoverError(c.Request.Context(), h.gatewayService, account.ID, account.Platform, failoverErr)
					switch action {
					case FailoverContinue:
						continue
					case FailoverExhausted:
						h.handleFailoverExhausted(c, fs.LastFailoverErr, account.Platform, streamStarted)
						return
					case FailoverCanceled:
						return
					}
				}
				wroteFallback := h.ensureForwardErrorResponse(c, streamStarted)
				reqLog.Error("gateway.forward_failed",
					zap.Int64("account_id", account.ID),
					zap.Bool("fallback_error_response_written", wroteFallback),
					zap.Error(err),
				)
				return
			}

			// A superseded owner must not point the conversation back at itself.
			if h.bindSuccessOnlyStickyOnSuccess(c.Request.Context(), currentAPIKey.GroupID, sessionKey, account, isClaudeCodeClient, reqLog) {
				h.gatewayService.RecordUserSessionPointer(c.Request.Context(), account)
			}

			// RPM 计数递增（Forward 成功后）
			// 注意：TOCTOU 竞态是已知且可接受的设计权衡，与 WindowCost 一致的 soft-limit 模式。
			// 在高并发下可能短暂超出 RPM 限制，但不会导致请求失败。
			if account.IsAnthropicOAuthOrSetupToken() && account.GetBaseRPM() > 0 {
				if err := h.gatewayService.IncrementAccountRPM(c.Request.Context(), account.ID); err != nil {
					reqLog.Warn("gateway.rpm_increment_failed", zap.Int64("account_id", account.ID), zap.Error(err))
				}
			}

			// 捕获请求信息（用于异步记录，避免在 goroutine 中访问 gin.Context）
			userAgent := c.GetHeader("User-Agent")
			clientIP := ip.GetClientIP(c)
			requestPayloadHash := service.HashUsageRequestPayload(body)
			inboundEndpoint := GetInboundEndpoint(c)
			upstreamEndpoint := GetUpstreamEndpoint(c, account.Platform)

			if result.ReasoningEffort == nil {
				result.ReasoningEffort = service.NormalizeClaudeOutputEffort(parsedReq.OutputEffort)
			}
			h.captureSuccessfulRequestBody(c, body, result, currentAPIKey, account, usageSessionID, inboundEndpoint, upstreamEndpoint, requestPayloadHash)
			moderationRef := service.CaptureInputModerationUsageRef(c.Request.Context(), currentAPIKey, service.InputModerationSourceAnthropicMessages, 0)

			// Diagnostic only: raw upstream usage, before async billing conversions.
			service.LogZeroOutputUsage(c.Request.Context(), account, result)

			clientAttestation := middleware2.GetClientAttestation(c)
			clientEntrypoint := entrypointPolicy.clientEntrypointFlag()
			marketPath, marketProof := marketAttempt.SettlementFields()
			marketPrice := marketAttempt.PriceSnapshot()
			// Free pricing: the locked quote of the served admission and the
			// session's baseline target, frozen now (the worker bills at the
			// quote and writes the baseline only after the charge commits).
			marketQuote := marketAttempt.FrozenQuote()
			var marketBaseline *service.MarketAskBaselineInput
			if marketQuote.IsAsk() && selection.Market != nil {
				marketBaseline = &service.MarketAskBaselineInput{GroupID: selection.Market.GroupID, SessionHash: sessionKey, OwnershipToken: selection.StickyOwnership}
			}
			var marketBillingRequestID string
			if marketPath {
				// Frozen now, from the original request (the worker's context
				// has no client request id).
				marketBillingRequestID = service.ResolveUsageBillingRequestID(c.Request.Context(), "")
			}
			// 使用量记录通过有界 worker 池提交，避免请求热路径创建无界 goroutine。
			submitMode := h.submitUsageRecordTask(func(ctx context.Context) {
				if err := h.gatewayService.RecordUsage(ctx, &service.RecordUsageInput{
					MarketPath:         marketPath,
					Market:             marketProof,
					MarketPrice:        marketPrice,
					MarketQuote:        marketQuote,
					MarketBaseline:     marketBaseline,
					BillingRequestID:   marketBillingRequestID,
					ClientAttestation:  clientAttestation,
					ClientEntrypoint:   clientEntrypoint,
					ModerationRef:      moderationRef,
					Result:             result,
					APIKey:             currentAPIKey,
					User:               currentAPIKey.User,
					Account:            account,
					Subscription:       currentSubscription,
					SessionID:          usageSessionID,
					InboundEndpoint:    inboundEndpoint,
					UpstreamEndpoint:   upstreamEndpoint,
					UserAgent:          userAgent,
					IPAddress:          clientIP,
					RequestPayloadHash: requestPayloadHash,
					RequestBodyBytes:   requestBodyBytes,
					DeviceHash:         deviceHash,
					ForceCacheBilling:  fs.ForceCacheBilling,
					APIKeyService:      h.apiKeyService,
				}); err != nil {
					logger.L().With(
						zap.String("component", "handler.gateway.messages"),
						zap.Int64("user_id", subject.UserID),
						zap.Int64("api_key_id", currentAPIKey.ID),
						zap.Any("group_id", currentAPIKey.GroupID),
						zap.String("model", reqModel),
						zap.Int64("account_id", account.ID),
					).Error("gateway.record_usage_failed", zap.Error(err))
				}
			})
			if marketPath {
				// A market sale whose usage task was not enqueued is never
				// billed: count and log it with its admission.
				var admissionID int64
				if marketProof != nil {
					admissionID = marketProof.AdmissionID
				}
				service.ObserveMarketUsageSubmit(submitMode, admissionID)
			}
			return
		}
		if !retryWithFallback {
			return
		}
	}
}

// Models handles listing available models
// GET /v1/models
// Returns models based on account configurations (model_mapping whitelist)
// Falls back to default models if no whitelist is configured
func (h *GatewayHandler) Models(c *gin.Context) {
	apiKey, _ := middleware2.GetAPIKeyFromContext(c)

	var groupID *int64
	var platform string

	if apiKey != nil && apiKey.Group != nil {
		groupID = &apiKey.Group.ID
		platform = apiKey.Group.Platform
	}
	if forcedPlatform, ok := middleware2.GetForcePlatformFromContext(c); ok && strings.TrimSpace(forcedPlatform) != "" {
		platform = forcedPlatform
	}

	if platform == service.PlatformSora {
		models := service.DefaultSoraModels(h.cfg)
		if apiKey != nil && apiKey.Group != nil {
			filtered := make([]openai.Model, 0, len(models))
			for _, model := range models {
				if !apiKey.Group.IsModelBlocked(model.ID) {
					filtered = append(filtered, model)
				}
			}
			models = filtered
		}
		c.JSON(http.StatusOK, gin.H{
			"object": "list",
			"data":   models,
		})
		return
	}

	// Anthropic groups serve the official upstream catalog; account model
	// mappings are not a whitelist for discovery.
	if platform == service.PlatformAnthropic {
		h.serveAnthropicModels(c, apiKey)
		return
	}

	// Get available models from account configurations (without platform filter)
	availableModels := h.gatewayService.GetAvailableModels(c.Request.Context(), groupID, "")

	if len(availableModels) > 0 {
		if apiKey != nil && apiKey.Group != nil {
			filtered := make([]string, 0, len(availableModels))
			for _, modelID := range availableModels {
				if !apiKey.Group.IsModelBlocked(modelID) {
					filtered = append(filtered, modelID)
				}
			}
			availableModels = filtered
		}
		// Build model list from whitelist
		models := make([]claude.Model, 0, len(availableModels))
		for _, modelID := range availableModels {
			models = append(models, claude.Model{
				ID:          modelID,
				Type:        "model",
				DisplayName: modelID,
				CreatedAt:   "2024-01-01T00:00:00Z",
			})
		}
		c.JSON(http.StatusOK, gin.H{
			"object": "list",
			"data":   models,
		})
		return
	}

	// Fallback to default models by platform. Model discovery is filtered for
	// convenience, but request-time policy remains authoritative.
	switch platform {
	case "openai":
		models := openai.DefaultModels
		if apiKey != nil && apiKey.Group != nil {
			filtered := make([]openai.Model, 0, len(models))
			for _, model := range models {
				if !apiKey.Group.IsModelBlocked(model.ID) {
					filtered = append(filtered, model)
				}
			}
			models = filtered
		}
		c.JSON(http.StatusOK, gin.H{
			"object": "list",
			"data":   models,
		})
	case service.PlatformGemini:
		models := geminicli.DefaultModels
		if apiKey != nil && apiKey.Group != nil {
			filtered := make([]geminicli.Model, 0, len(models))
			for _, model := range models {
				if !apiKey.Group.IsModelBlocked(model.ID) {
					filtered = append(filtered, model)
				}
			}
			models = filtered
		}
		c.JSON(http.StatusOK, gin.H{
			"object": "list",
			"data":   models,
		})
	case service.PlatformAntigravity:
		models := antigravity.DefaultModels()
		if apiKey != nil && apiKey.Group != nil {
			filtered := make([]antigravity.ClaudeModel, 0, len(models))
			for _, model := range models {
				if !apiKey.Group.IsModelBlocked(model.ID) {
					filtered = append(filtered, model)
				}
			}
			models = filtered
		}
		c.JSON(http.StatusOK, gin.H{"object": "list", "data": models})
	default:
		models := claude.DefaultModels
		if apiKey != nil && apiKey.Group != nil {
			filtered := make([]claude.Model, 0, len(models))
			for _, model := range models {
				if !apiKey.Group.IsModelBlocked(model.ID) {
					filtered = append(filtered, model)
				}
			}
			models = filtered
		}
		c.JSON(http.StatusOK, gin.H{
			"object": "list",
			"data":   models,
		})
	}
}

// AntigravityModels 返回 Antigravity 支持的全部模型
// GET /antigravity/models
func (h *GatewayHandler) AntigravityModels(c *gin.Context) {
	models := antigravity.DefaultModels()
	if apiKey, ok := middleware2.GetAPIKeyFromContext(c); ok && apiKey != nil && apiKey.Group != nil {
		filtered := make([]antigravity.ClaudeModel, 0, len(models))
		for _, model := range models {
			if !apiKey.Group.IsModelBlocked(model.ID) {
				filtered = append(filtered, model)
			}
		}
		models = filtered
	}
	c.JSON(http.StatusOK, gin.H{
		"object": "list",
		"data":   models,
	})
}

func cloneAPIKeyWithGroup(apiKey *service.APIKey, group *service.Group) *service.APIKey {
	if apiKey == nil || group == nil {
		return apiKey
	}
	cloned := *apiKey
	groupID := group.ID
	cloned.GroupID = &groupID
	cloned.Group = group
	return &cloned
}

// Usage handles getting account balance and usage statistics for CC Switch integration
// GET /v1/usage
//
// The legacy mode field describes Key-local spending limits only. Billing
// source is independent and is exposed through billing/billing_mode:
//   - quota_limited: API Key has a cumulative quota or spending-window limit.
//   - unrestricted:  API Key has no Key-local spending limit.
func (h *GatewayHandler) Usage(c *gin.Context) {
	// The response contains account billing data. Prevent browsers and reverse
	// proxies from retaining it, and make authorization-sensitive variants
	// explicit for intermediaries that honor Vary.
	c.Header("Cache-Control", "no-store")
	c.Header("Pragma", "no-cache")
	c.Writer.Header().Add("Vary", "Authorization")
	c.Writer.Header().Add("Vary", "X-API-Key")

	apiKey, ok := middleware2.GetAPIKeyFromContext(c)
	if !ok {
		h.errorResponse(c, http.StatusUnauthorized, "authentication_error", "Invalid API key")
		return
	}

	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		h.errorResponse(c, http.StatusUnauthorized, "authentication_error", "Invalid API key")
		return
	}

	// A resale key shows only buyer-facing amounts and must never fall back to
	// the owner-facing response. The resale mode is decided from the
	// authoritative store (not the possibly stale auth snapshot): the key row is
	// read by primary key for every request, so the DB is the source of truth (a
	// key the snapshot missed as resale still gets the buyer view). Any failure
	// to confirm (no usage service, read error, missing row, or a snapshot that
	// says resale while the DB disagrees) fails closed with 503 rather than
	// leaking the owner's balance. A missing usage service is a misconfiguration
	// (never production), so it 503s for every key rather than guessing.
	if h.usageService == nil {
		h.errorResponse(c, http.StatusServiceUnavailable, "api_error", "usage data is unavailable")
		return
	}
	view, err := h.usageService.GetAPIKeyAuthoritativeUsage(c.Request.Context(), apiKey.ID)
	if err != nil || view == nil || !view.Found {
		h.errorResponse(c, http.StatusServiceUnavailable, "api_error", "usage data is unavailable")
		return
	}
	if view.ResaleRate != nil {
		h.resaleUsage(c, apiKey, subject, view)
		return
	}
	// The DB says ordinary. A snapshot that says resale is a contradiction;
	// never serve the owner view for it.
	if apiKey.ResaleRate != nil {
		h.errorResponse(c, http.StatusServiceUnavailable, "api_error", "usage data is unavailable")
		return
	}

	if h.usageView(c, apiKey, subject) {
		return
	}

	ctx := c.Request.Context()

	// 解析可选的日期范围参数（用于 model_stats 查询）
	startTime, endTime := h.parseUsageDateRange(c)

	// Best-effort: all usage data is scoped to the authenticated API Key.
	usageData := h.buildUsageData(ctx, apiKey.ID, startTime, endTime)
	if apiKey.Group.UsesHostedUsage() && h.usageService != nil && usageData != nil {
		if totals, err := h.usageService.GetBatchAPIKeyUsageStats(ctx, []int64{apiKey.ID}, startTime, endTime); err == nil {
			if stats := totals[apiKey.ID]; stats != nil {
				if summary, ok := usageData["range"].(gin.H); ok {
					summary["usage_cost"] = stats.TotalUsageCost
				}
				if summary, ok := usageData["today"].(gin.H); ok {
					summary["usage_cost"] = stats.TodayUsageCost
				}
			}
		}
	}

	// Best-effort: 获取模型统计
	var modelStats any
	if h.usageService != nil {
		if stats, err := h.usageService.GetAPIKeyModelStats(ctx, apiKey.ID, startTime, endTime); err == nil && len(stats) > 0 {
			modelStats = stats
		}
	}
	recentUsage := h.buildRecentKeyUsage(ctx, c, apiKey.ID, startTime, endTime)

	// 判断模式: key 有总额度或速率限制 → quota_limited，否则 → unrestricted
	isQuotaLimited := apiKey.Quota > 0 || apiKey.HasRateLimits()

	if isQuotaLimited {
		h.usageQuotaLimited(c, ctx, apiKey, subject, usageData, modelStats, recentUsage)
		return
	}

	h.usageUnrestricted(c, ctx, apiKey, subject, usageData, modelStats, recentUsage)
}

// parseUsageDateRange 解析 start_date / end_date query params，默认返回近 30 天范围
func (h *GatewayHandler) parseUsageDateRange(c *gin.Context) (time.Time, time.Time) {
	now := timezone.Now()
	endTime := now
	startTime := now.AddDate(0, 0, -30)

	if s := c.Query("start_date"); s != "" {
		if t, err := timezone.ParseInLocation("2006-01-02", s); err == nil {
			startTime = t
		}
	}
	if s := c.Query("end_date"); s != "" {
		if t, err := timezone.ParseInLocation("2006-01-02", s); err == nil {
			endTime = t.AddDate(0, 0, 1) // half-open range upper bound
		}
	}
	return startTime, endTime
}

// buildUsageData 构建 today/total 用量摘要
func (h *GatewayHandler) buildUsageData(ctx context.Context, apiKeyID int64, startTime, endTime time.Time) gin.H {
	if h.usageService == nil {
		return nil
	}
	data := gin.H{}
	if dashStats, err := h.usageService.GetAPIKeyDashboardStats(ctx, apiKeyID); err == nil && dashStats != nil {
		// Preserve the established fields for compatibility. The public page uses
		// range below so its date selector has one consistent meaning.
		data["today"] = gin.H{
			"requests":              dashStats.TodayRequests,
			"input_tokens":          dashStats.TodayInputTokens,
			"output_tokens":         dashStats.TodayOutputTokens,
			"cache_creation_tokens": dashStats.TodayCacheCreationTokens,
			"cache_read_tokens":     dashStats.TodayCacheReadTokens,
			"total_tokens":          dashStats.TodayTokens,
			"cost":                  dashStats.TodayCost,
			"actual_cost":           dashStats.TodayActualCost,
		}
		data["total"] = gin.H{
			"requests":              dashStats.TotalRequests,
			"input_tokens":          dashStats.TotalInputTokens,
			"output_tokens":         dashStats.TotalOutputTokens,
			"cache_creation_tokens": dashStats.TotalCacheCreationTokens,
			"cache_read_tokens":     dashStats.TotalCacheReadTokens,
			"total_tokens":          dashStats.TotalTokens,
			"cost":                  dashStats.TotalCost,
			"actual_cost":           dashStats.TotalActualCost,
		}
		data["average_duration_ms"] = dashStats.AverageDurationMs
		data["rpm"] = dashStats.Rpm
		data["tpm"] = dashStats.Tpm
	}
	if stats, err := h.usageService.GetStatsByAPIKey(ctx, apiKeyID, startTime, endTime); err == nil && stats != nil {
		data["range"] = gin.H{
			"requests":              stats.TotalRequests,
			"input_tokens":          stats.TotalInputTokens,
			"output_tokens":         stats.TotalOutputTokens,
			"cache_tokens":          stats.TotalCacheTokens,
			"cache_creation_tokens": stats.TotalCacheCreationTokens,
			"cache_read_tokens":     stats.TotalCacheReadTokens,
			"total_tokens":          stats.TotalTokens,
			"cost":                  stats.TotalCost,
			"actual_cost":           stats.TotalActualCost,
			"average_duration_ms":   stats.AverageDurationMs,
		}
	}
	if len(data) == 0 {
		return nil
	}
	return data
}

type publicKeyUsageRecord struct {
	MeteredCost            *float64  `json:"metered_cost,omitempty"`
	BillingUnit            string    `json:"billing_unit,omitempty"`
	TokenUsageSource       string    `json:"token_usage_source,omitempty"`
	NativeChatTurnCostUSD  *float64  `json:"native_chat_turn_cost_usd,omitempty"`
	NativeChatImageCostUSD *float64  `json:"native_chat_image_cost_usd,omitempty"`
	CreatedAt              time.Time `json:"created_at"`
	Model                  string    `json:"model"`
	InputTokens            int       `json:"input_tokens"`
	OutputTokens           int       `json:"output_tokens"`
	CacheCreationTokens    int       `json:"cache_creation_tokens"`
	CacheReadTokens        int       `json:"cache_read_tokens"`
	TotalTokens            int       `json:"total_tokens"`
	ActualCost             float64   `json:"actual_cost"`
	DurationMs             *int      `json:"duration_ms,omitempty"`
	RequestType            string    `json:"request_type"`
	ImageCount             int       `json:"image_count"`
	ImageSize              *string   `json:"image_size,omitempty"`
	MediaType              *string   `json:"media_type,omitempty"`
	// MarketPricingMode / RateMultiplier: only on a free pricing (ask) sale:
	// "ask" and the locked ask the request was billed at (no seller or cap
	// data). Every other row keeps the previous shape (both omitted).
	MarketPricingMode *string  `json:"market_pricing_mode,omitempty"`
	RateMultiplier    *float64 `json:"rate_multiplier,omitempty"`
}

func publicKeyUsageRecords(logs []service.UsageLog) []publicKeyUsageRecord {
	records := make([]publicKeyUsageRecord, 0, len(logs))
	for i := range logs {
		log := &logs[i]
		unit, source := "", ""
		turnCost, imageCost := log.NativeChatChargeCosts()
		if log.IsNativeChatTurn() {
			unit, source = "turn", "unknown"
		}
		records = append(records, publicKeyUsageRecord{
			BillingUnit: unit, TokenUsageSource: source,
			NativeChatTurnCostUSD: turnCost, NativeChatImageCostUSD: imageCost,
			CreatedAt:           log.CreatedAt,
			Model:               log.Model,
			InputTokens:         log.InputTokens,
			OutputTokens:        log.OutputTokens,
			CacheCreationTokens: log.CacheCreationTokens,
			CacheReadTokens:     log.CacheReadTokens,
			TotalTokens:         log.TotalTokens(),
			ActualCost:          log.ActualCost,
			MeteredCost:         log.MeteredCost,
			DurationMs:          log.DurationMs,
			RequestType:         log.EffectiveRequestType().String(),
			ImageCount:          log.ImageCount,
			ImageSize:           log.ImageSize,
			MediaType:           log.MediaType,
		})
		if log.MarketPricingMode != nil && *log.MarketPricingMode == service.MarketPricingAsk {
			mode, rate := service.MarketPricingAsk, log.RateMultiplier
			records[len(records)-1].MarketPricingMode, records[len(records)-1].RateMultiplier = &mode, &rate
		}
	}
	return records
}

func (h *GatewayHandler) buildRecentKeyUsage(ctx context.Context, c *gin.Context, apiKeyID int64, startTime, endTime time.Time) gin.H {
	if h.usageService == nil {
		return nil
	}
	page := positiveIntQuery(c, "records_page", 1, 1_000_000)
	pageSize := positiveIntQuery(c, "records_page_size", 10, 50)
	logs, result, err := h.usageService.ListWithFilters(ctx, pagination.PaginationParams{Page: page, PageSize: pageSize}, usagestats.UsageLogFilters{
		APIKeyID:   apiKeyID,
		StartTime:  &startTime,
		EndTime:    &endTime,
		ExactTotal: true,
	})
	if err != nil || result == nil {
		return nil
	}
	return gin.H{
		"records": publicKeyUsageRecords(logs),
		"pagination": gin.H{
			"total":     result.Total,
			"page":      result.Page,
			"page_size": result.PageSize,
			"pages":     result.Pages,
		},
	}
}

func positiveIntQuery(c *gin.Context, name string, fallback, maximum int) int {
	value, err := strconv.Atoi(strings.TrimSpace(c.Query(name)))
	if err != nil || value < 1 {
		return fallback
	}
	if value > maximum {
		return maximum
	}
	return value
}

// usageQuotaLimited 处理 quota_limited 模式的响应
func (h *GatewayHandler) usageQuotaLimited(c *gin.Context, ctx context.Context, apiKey *service.APIKey, subject middleware2.AuthSubject, usageData gin.H, modelStats any, recentUsage gin.H) {
	keyLimits := gin.H{"configured": true}
	resp := gin.H{
		"mode":       "quota_limited",
		"isValid":    apiKey.Status == service.StatusAPIKeyActive || apiKey.Status == service.StatusAPIKeyQuotaExhausted || apiKey.Status == service.StatusAPIKeyExpired,
		"status":     usageAPIKeyStatus(apiKey),
		"unit":       "USD",
		"key_limits": keyLimits,
	}

	// 总额度信息
	if apiKey.Quota > 0 {
		remaining := apiKey.GetQuotaRemaining()
		quota := gin.H{
			"limit":     apiKey.Quota,
			"used":      apiKey.QuotaUsed,
			"remaining": remaining,
			"unit":      "USD",
		}
		resp["quota"] = quota
		keyLimits["total"] = quota
		resp["remaining"] = remaining
	}

	// 速率限制信息（从 DB 获取实时用量）
	if apiKey.HasRateLimits() && h.apiKeyService != nil {
		rateLimitData, err := h.apiKeyService.GetRateLimitData(ctx, apiKey.ID)
		if err == nil && rateLimitData != nil {
			var rateLimits []gin.H
			if apiKey.RateLimit5h > 0 {
				used := rateLimitData.EffectiveUsage5h()
				entry := gin.H{
					"window":       "5h",
					"limit":        apiKey.RateLimit5h,
					"used":         used,
					"remaining":    max(0, apiKey.RateLimit5h-used),
					"window_start": rateLimitData.Window5hStart,
				}
				if rateLimitData.Window5hStart != nil && !service.IsWindowExpired(rateLimitData.Window5hStart, service.RateLimitWindow5h) {
					entry["reset_at"] = rateLimitData.Window5hStart.Add(service.RateLimitWindow5h)
				}
				rateLimits = append(rateLimits, entry)
			}
			if apiKey.RateLimit1d > 0 {
				used := rateLimitData.EffectiveUsage1d()
				entry := gin.H{
					"window":       "1d",
					"limit":        apiKey.RateLimit1d,
					"used":         used,
					"remaining":    max(0, apiKey.RateLimit1d-used),
					"window_start": rateLimitData.Window1dStart,
				}
				if rateLimitData.Window1dStart != nil && !service.IsWindowExpired(rateLimitData.Window1dStart, service.RateLimitWindow1d) {
					entry["reset_at"] = rateLimitData.Window1dStart.Add(service.RateLimitWindow1d)
				}
				rateLimits = append(rateLimits, entry)
			}
			if apiKey.RateLimit7d > 0 {
				used := rateLimitData.EffectiveUsage7d()
				entry := gin.H{
					"window":       "7d",
					"limit":        apiKey.RateLimit7d,
					"used":         used,
					"remaining":    max(0, apiKey.RateLimit7d-used),
					"window_start": rateLimitData.Window7dStart,
				}
				if rateLimitData.Window7dStart != nil && !service.IsWindowExpired(rateLimitData.Window7dStart, service.RateLimitWindow7d) {
					entry["reset_at"] = rateLimitData.Window7dStart.Add(service.RateLimitWindow7d)
				}
				rateLimits = append(rateLimits, entry)
			}
			if len(rateLimits) > 0 {
				resp["rate_limits"] = rateLimits
				keyLimits["windows"] = rateLimits
			}
		}
	}

	// 过期时间
	if apiKey.ExpiresAt != nil {
		resp["expires_at"] = apiKey.ExpiresAt
		resp["days_until_expiry"] = apiKey.GetDaysUntilExpiry()
	}

	// Key-level limits and billing source are independent. A subscription Key
	// may also carry its own quota/rate limits, so include both views instead of
	// hiding the subscription behind quota_limited mode.
	if err := h.attachUsageBillingDetails(c, ctx, resp, apiKey, subject, false); err != nil {
		h.errorResponse(c, http.StatusInternalServerError, "api_error", "Failed to get user info")
		return
	}

	if usageData != nil {
		resp["usage"] = usageData
	}
	if modelStats != nil {
		resp["model_stats"] = modelStats
	}
	if recentUsage != nil {
		resp["recent_usage"] = recentUsage
	}

	c.JSON(http.StatusOK, resp)
}

// usageUnrestricted 处理 unrestricted 模式的响应（向后兼容）
func (h *GatewayHandler) usageUnrestricted(c *gin.Context, ctx context.Context, apiKey *service.APIKey, subject middleware2.AuthSubject, usageData gin.H, modelStats any, recentUsage gin.H) {
	resp := gin.H{
		"mode":       "unrestricted",
		"isValid":    true,
		"status":     usageAPIKeyStatus(apiKey),
		"unit":       "USD",
		"key_limits": gin.H{"configured": false},
	}
	if apiKey.ExpiresAt != nil {
		resp["expires_at"] = apiKey.ExpiresAt
		resp["days_until_expiry"] = apiKey.GetDaysUntilExpiry()
	}

	if err := h.attachUsageBillingDetails(c, ctx, resp, apiKey, subject, true); err != nil {
		h.errorResponse(c, http.StatusInternalServerError, "api_error", "Failed to get user info")
		return
	}
	if usageData != nil {
		resp["usage"] = usageData
	}
	if modelStats != nil {
		resp["model_stats"] = modelStats
	}
	if recentUsage != nil {
		resp["recent_usage"] = recentUsage
	}
	c.JSON(http.StatusOK, resp)
}

// attachUsageBillingDetails adds the billing source independently from any
// Key-level quota. keepTopLevelRemainingForBilling preserves the legacy
// unrestricted response while avoiding ambiguity when a Key quota already
// owns the top-level remaining field.
func (h *GatewayHandler) attachUsageBillingDetails(
	c *gin.Context,
	ctx context.Context,
	resp gin.H,
	apiKey *service.APIKey,
	subject middleware2.AuthSubject,
	keepTopLevelRemainingForBilling bool,
) error {
	if apiKey.Group != nil && apiKey.Group.IsSubscriptionType() {
		resp["billing_mode"] = "subscription"
		resp["planName"] = apiKey.Group.Name
		billing := gin.H{
			"type":      "subscription",
			"plan_name": apiKey.Group.Name,
			"shared":    true,
		}
		resp["billing"] = billing

		// /v1/usage skips billing enforcement, but standard mode still loads an
		// active subscription into context. Missing subscription data is stated
		// explicitly rather than falling back to the user's wallet.
		subscription, ok := middleware2.GetSubscriptionFromContext(c)
		if !ok {
			resp["subscription_status"] = "not_found"
			billing["status"] = "not_found"
			billing["available"] = false
			return nil
		}

		details := buildSubscriptionUsageDetails(apiKey.Group, subscription)
		resp["subscription_status"] = subscription.Status
		resp["subscription"] = details
		billing["status"] = subscription.Status
		billing["available"] = subscription.IsActive()
		billing["subscription"] = details
		if keepTopLevelRemainingForBilling {
			resp["remaining"] = details["remaining"]
		}
		return nil
	}

	if apiKey.Group.HostedChargeFree() {
		// Keep the legacy mode while explicitly describing the exemption. A
		// hosted Key never exposes an unrelated platform wallet amount.
		resp["billing_mode"] = "balance"
		resp["planName"] = "自有账号托管"
		resp["usage_basis"] = "standard_reference"
		resp["billing"] = gin.H{"type": "wallet", "available": true, "balance_visible": false, "charge_exempt": true}
		return nil
	}

	resp["billing_mode"] = "balance"
	resp["planName"] = "钱包余额"
	if apiKey.Group.UsesHostedUsage() {
		// A hosted group with a service fee charges the wallet like any
		// balance group; Key usage still counts at the standard price.
		resp["planName"] = "自有账号托管"
		resp["usage_basis"] = "standard_reference"
		resp["hosted_fee_rate"] = apiKey.Group.HostedFeeRate()
	}

	latestUser := apiKey.User
	if h.userService != nil {
		user, err := h.userService.GetByID(ctx, subject.UserID)
		if err != nil {
			return err
		}
		latestUser = user
	}
	if latestUser == nil {
		return errors.New("API key user is unavailable")
	}

	billing := gin.H{
		"type":            "wallet",
		"available":       latestUser.Balance > 0,
		"balance_visible": keepTopLevelRemainingForBilling,
	}
	resp["billing"] = billing
	if keepTopLevelRemainingForBilling {
		billing["balance"] = latestUser.Balance
		resp["balance"] = latestUser.Balance
		resp["remaining"] = latestUser.Balance
	}
	return nil
}

func usageAPIKeyStatus(apiKey *service.APIKey) string {
	if apiKey.IsExpired() {
		return service.StatusAPIKeyExpired
	}
	if apiKey.IsQuotaExhausted() {
		return service.StatusAPIKeyQuotaExhausted
	}
	return apiKey.Status
}

// buildSubscriptionUsageDetails returns an effective read-only snapshot. An
// expired rolling window is reported with zero usage and no reset time; the
// normal request path remains responsible for asynchronously persisting the
// reset/activation state.
func buildSubscriptionUsageDetails(group *service.Group, subscription *service.UserSubscription) gin.H {
	effective := effectiveSubscriptionUsageSnapshot(subscription)
	details := gin.H{
		"status":              effective.Status,
		"shared":              true,
		"remaining":           calculateSubscriptionRemaining(group, effective),
		"five_hour_usage_usd": effective.FiveHourUsageUSD,
		"daily_usage_usd":     effective.DailyUsageUSD,
		"weekly_usage_usd":    effective.WeeklyUsageUSD,
		"monthly_usage_usd":   effective.MonthlyUsageUSD,
		"five_hour_limit_usd": group.FiveHourLimitUSD,
		"daily_limit_usd":     group.DailyLimitUSD,
		"weekly_limit_usd":    group.WeeklyLimitUSD,
		"monthly_limit_usd":   group.MonthlyLimitUSD,
		"expires_at":          effective.ExpiresAt,
		"days_remaining":      effective.DaysRemaining(),
	}
	addSubscriptionResetTime(details, "five_hour_reset_at", effective, effective.FiveHourWindowStart, service.RateLimitWindow5h)
	addSubscriptionResetTime(details, "daily_reset_at", effective, effective.DailyWindowStart, service.RateLimitWindow1d)
	addSubscriptionResetTime(details, "weekly_reset_at", effective, effective.WeeklyWindowStart, service.RateLimitWindow7d)
	addSubscriptionResetTime(details, "monthly_reset_at", effective, effective.MonthlyWindowStart, 30*24*time.Hour)
	return details
}

func effectiveSubscriptionUsageSnapshot(subscription *service.UserSubscription) *service.UserSubscription {
	effective := *subscription
	if service.IsWindowExpired(effective.FiveHourWindowStart, service.RateLimitWindow5h) {
		effective.FiveHourUsageUSD = 0
		effective.FiveHourWindowStart = nil
	}
	if service.IsWindowExpired(effective.DailyWindowStart, service.RateLimitWindow1d) {
		effective.DailyUsageUSD = 0
		effective.DailyWindowStart = nil
	}
	if service.IsWindowExpired(effective.WeeklyWindowStart, service.RateLimitWindow7d) {
		effective.WeeklyUsageUSD = 0
		effective.WeeklyWindowStart = nil
	}
	if service.IsWindowExpired(effective.MonthlyWindowStart, 30*24*time.Hour) {
		effective.MonthlyUsageUSD = 0
		effective.MonthlyWindowStart = nil
	}
	return &effective
}

// addSubscriptionResetTime reports when an active window resets, capped at
// the subscription expiry (a window ending with the subscription never resets).
func addSubscriptionResetTime(details gin.H, field string, sub *service.UserSubscription, windowStart *time.Time, duration time.Duration) {
	if windowStart == nil || service.IsWindowExpired(windowStart, duration) {
		return
	}
	details[field] = sub.EffectiveResetTime(*windowStart, duration)
}

// calculateSubscriptionRemaining 计算订阅剩余可用额度
// 逻辑：
// 1. 如果日/周/月任一限额达到100%，返回0
// 2. 否则返回所有已配置周期中剩余额度的最小值
func calculateSubscriptionRemaining(group *service.Group, sub *service.UserSubscription) float64 {
	var remainingValues []float64

	// 检查5小时限额
	if group.HasFiveHourLimit() {
		remaining := *group.FiveHourLimitUSD - sub.FiveHourUsageUSD
		if remaining <= 0 {
			return 0
		}
		remainingValues = append(remainingValues, remaining)
	}

	// 检查日限额
	if group.HasDailyLimit() {
		remaining := *group.DailyLimitUSD - sub.DailyUsageUSD
		if remaining <= 0 {
			return 0
		}
		remainingValues = append(remainingValues, remaining)
	}

	// 检查周限额
	if group.HasWeeklyLimit() {
		remaining := *group.WeeklyLimitUSD - sub.WeeklyUsageUSD
		if remaining <= 0 {
			return 0
		}
		remainingValues = append(remainingValues, remaining)
	}

	// 检查月限额
	if group.HasMonthlyLimit() {
		remaining := *group.MonthlyLimitUSD - sub.MonthlyUsageUSD
		if remaining <= 0 {
			return 0
		}
		remainingValues = append(remainingValues, remaining)
	}

	// 如果没有配置任何限额，返回-1表示无限制
	if len(remainingValues) == 0 {
		return -1
	}

	// 返回最小值
	min := remainingValues[0]
	for _, v := range remainingValues[1:] {
		if v < min {
			min = v
		}
	}
	return min
}

// handleConcurrencyError handles concurrency-related errors with proper 429 response
func (h *GatewayHandler) handleConcurrencyError(c *gin.Context, err error, slotType string, streamStarted bool) {
	markOpsUserConcurrency(c, err, slotType)
	markOpsConcurrencyDependencyFailure(c, err)
	if retryAfter := concurrencyLimitRetryAfter(err, slotType); retryAfter > 0 && !streamStarted && !c.Writer.Written() {
		c.Header("Retry-After", strconv.Itoa(retryAfter))
	}
	h.handleStreamingAwareError(c, http.StatusTooManyRequests, "rate_limit_error",
		fmt.Sprintf("Concurrency limit exceeded for %s, please retry later", concurrencyLimitSlotType(err, slotType)), streamStarted)
}

// writeUserWaitQueueFull answers a request refused before any wait because
// the user's own wait queue is full: a business limit for Ops, with the same
// short Retry-After as a full user / API key slot.
func (h *GatewayHandler) writeUserWaitQueueFull(c *gin.Context) {
	service.MarkOpsUserLimit(c)
	c.Header("Retry-After", strconv.Itoa(concurrencyLimitRetryAfterSeconds))
	h.errorResponse(c, http.StatusTooManyRequests, "rate_limit_error", "Too many pending requests, please retry later")
}

// allAccountsRateLimitedNoRetryWait is the wait beyond which the "all
// accounts rate limited" 429 also tells SDK clients not to retry. Shorter
// waits keep the client's normal retries, which Claude Code spaces by
// Retry-After.
const allAccountsRateLimitedNoRetryWait = 5 * time.Minute

// smartSwitchSpansGroups reports whether key has a smart switch policy over
// more than one group. Such a request may have been kept off another group
// for a reason that ends sooner, or by a failed read of it
// (advanceSmartSwitch returns false either way), so a reset computed for the
// current group alone is not the Key's recovery time: those keep the 503.
func smartSwitchSpansGroups(key *service.APIKey) bool {
	if key == nil || key.SmartSwitch == nil || !key.SmartSwitch.Enabled {
		return false
	}
	ids := make(map[int64]struct{}, len(key.SmartSwitch.GroupIDs)+2)
	for _, id := range key.SmartSwitch.GroupIDs {
		ids[id] = struct{}{}
	}
	for _, id := range []*int64{key.GroupID, key.SmartSwitchOriginalGroupID} {
		if id != nil {
			ids[*id] = struct{}{}
		}
	}
	return len(ids) > 1
}

// writeAllAccountsRateLimited answers a failed first selection with a 429
// when every candidate account of the group is blocked only by time-bound
// limits with a known end (service.AllAccountsRateLimitedUntil). Clients
// learn when the group recovers (Retry-After) and, for long waits, not to
// retry (x-should-retry: false), instead of retrying a 503 and re-uploading
// the request body each time. It writes nothing and returns false when the
// reset is unknown or the response can no longer carry headers (a wait ping
// was already flushed); the caller then keeps the generic 503.
func (h *GatewayHandler) writeAllAccountsRateLimited(c *gin.Context, apiKey *service.APIKey, model string, streamStarted bool) bool {
	if h == nil || h.gatewayService == nil || apiKey == nil || streamStarted || c.Writer.Written() {
		return false
	}
	resetAt, ok := h.gatewayService.AllAccountsRateLimitedUntil(c.Request.Context(), apiKey.ID, apiKey.GroupID, model)
	now := time.Now()
	if !ok || !now.Before(resetAt) {
		// A reset already passed is no answer: keep the 503.
		return false
	}
	retryAfter, shouldRetry := allAccountsRateLimitedRetryHeaders(resetAt, now)
	c.Header("Retry-After", strconv.FormatInt(retryAfter, 10))
	if !shouldRetry {
		c.Header("x-should-retry", "false")
	}
	service.MarkOpsRoutingRateLimited(c)
	h.handleStreamingAwareError(c, http.StatusTooManyRequests, "rate_limit_error", service.AllAccountsRateLimitedMessage(resetAt), false)
	return true
}

// writeHostedAccountShared answers 403 HOSTED_ACCOUNT_SHARED once the
// service confirmed (database read) that every account of the owner's
// hosted Key is shared: x-should-retry: false, no Retry-After (the account
// does not come back by itself; the owner must switch to 自用). Normally
// called before the request waits for anything (nothing flushed yet); the
// exhaustion-time calls cover races. Logged by Ops as a client-side business
// limit. False (nothing written) on any doubt: the caller keeps its path.
func (h *GatewayHandler) writeHostedAccountShared(c *gin.Context, apiKey *service.APIKey, streamStarted, evidence bool) bool {
	if h == nil || h.gatewayService == nil || apiKey == nil || (!streamStarted && c.Writer.Written()) {
		return false
	}
	if !h.gatewayService.HostedAccountSharedBlocked(c.Request.Context(), apiKey, evidence) {
		return false
	}
	if !streamStarted {
		c.Writer.Header().Del("Retry-After")
		c.Header("x-should-retry", "false")
	}
	service.MarkOpsUserLimit(c)
	h.handleStreamingAwareError(c, http.StatusForbidden, service.HostedAccountSharedErrorType, service.ClientBrandFromGin(c).HostedAccountSharedMessage(), streamStarted)
	return true
}

// allAccountsRateLimitedRetryHeaders returns the Retry-After seconds until
// resetAt (rounded up, at least 1) and whether the client may keep retrying.
func allAccountsRateLimitedRetryHeaders(resetAt, now time.Time) (retryAfterSeconds int64, shouldRetry bool) {
	wait := resetAt.Sub(now)
	retryAfterSeconds = int64((wait + time.Second - 1) / time.Second)
	if retryAfterSeconds < 1 {
		retryAfterSeconds = 1
	}
	return retryAfterSeconds, wait <= allAccountsRateLimitedNoRetryWait
}

// handleFailoverExhaustedAfterSelection is handleFailoverExhausted for the
// point where the final reselection found no account. When the last failure
// was a full carpool device registry but other accounts were skipped for the
// requested model's own usage limit, the generic "no free device slots"
// message hides the real constraint, so name the model limit as well.
func (h *GatewayHandler) handleFailoverExhaustedAfterSelection(c *gin.Context, failoverErr *service.UpstreamFailoverError, selectionErr error, platform string, streamStarted bool) {
	var selection *service.SelectionFailureError
	if errors.Is(failoverErr, service.ErrClaudeOAuthCarpoolDevicesFull) &&
		errors.As(selectionErr, &selection) && selection.ModelRateLimited > 0 {
		h.handleStreamingAwareError(c, http.StatusTooManyRequests, "rate_limit_error",
			service.ClaudeOAuthCarpoolDevicesFullModelLimitedMessage(selection.RequestedModel, selection.ModelRateLimitMinRemaining), streamStarted)
		return
	}
	h.handleFailoverExhausted(c, failoverErr, platform, streamStarted)
}

// requestKeyOnAskTier reports whether the request's API key is on a free
// pricing (ask) tier, where a higher max price reaches more sellers.
func requestKeyOnAskTier(c *gin.Context) bool {
	apiKey, ok := middleware2.GetAPIKeyFromContext(c)
	return ok && apiKey != nil && apiKey.Group != nil && apiKey.Group.IsMarketAsk()
}

func (h *GatewayHandler) handleFailoverExhausted(c *gin.Context, failoverErr *service.UpstreamFailoverError, platform string, streamStarted bool) {
	if errors.Is(failoverErr, service.ErrClaudeOAuthCarpoolDevicesFull) {
		h.handleStreamingAwareError(c, http.StatusTooManyRequests, "rate_limit_error", service.ClientBrandFromGin(c).CarpoolDevicesFullMessage(requestKeyOnAskTier(c)), streamStarted)
		return
	}

	statusCode := failoverErr.StatusCode
	responseBody := failoverErr.ResponseBody
	if failoverErr.Kind == service.UpstreamFailureDeviceAuthorizationRevoked {
		upstreamMsg := service.ExtractUpstreamErrorMessage(responseBody)
		service.SetOpsUpstreamError(c, statusCode, upstreamMsg, "")
		h.handleStreamingAwareError(c, http.StatusBadGateway, "upstream_error", service.ClientBrandFromGin(c).DeviceAuthorizationUnavailableMessage(), streamStarted)
		return
	}

	// 先检查透传规则
	if h.errorPassthroughService != nil && len(responseBody) > 0 {
		if rule := h.errorPassthroughService.MatchRule(platform, statusCode, responseBody); rule != nil {
			// 确定响应状态码
			respCode := statusCode
			if !rule.PassthroughCode && rule.ResponseCode != nil {
				respCode = *rule.ResponseCode
			}

			// 确定响应消息
			msg := service.ExtractUpstreamErrorMessage(responseBody)
			if !rule.PassthroughBody && rule.CustomMessage != nil {
				msg = *rule.CustomMessage
			}

			if rule.SkipMonitoring {
				c.Set(service.OpsSkipPassthroughKey, true)
			}

			h.handleStreamingAwareError(c, respCode, "upstream_error", msg, streamStarted)
			return
		}
	}

	// 记录原始上游状态码，以便 ops 错误日志捕获真实的上游错误
	upstreamMsg := service.ExtractUpstreamErrorMessage(responseBody)
	service.SetOpsUpstreamError(c, statusCode, upstreamMsg, "")

	// 使用默认的错误映射
	status, errType, errMsg := h.mapUpstreamError(statusCode)
	h.handleStreamingAwareError(c, status, errType, errMsg, streamStarted)
}

// handleFailoverExhaustedSimple 简化版本，用于没有响应体的情况
func (h *GatewayHandler) handleFailoverExhaustedSimple(c *gin.Context, statusCode int, streamStarted bool) {
	status, errType, errMsg := h.mapUpstreamError(statusCode)
	service.SetOpsUpstreamError(c, statusCode, errMsg, "")
	h.handleStreamingAwareError(c, status, errType, errMsg, streamStarted)
}

func (h *GatewayHandler) mapUpstreamError(statusCode int) (int, string, string) {
	switch statusCode {
	case 401:
		return http.StatusBadGateway, "upstream_error", "Upstream authentication failed, please contact administrator"
	case 403:
		return http.StatusBadGateway, "upstream_error", "Upstream access forbidden, please contact administrator"
	case 429:
		return http.StatusTooManyRequests, "rate_limit_error", "Upstream rate limit exceeded, please retry later"
	case 529:
		return http.StatusServiceUnavailable, "overloaded_error", "Upstream service overloaded, please retry later"
	case 500, 502, 503, 504:
		return http.StatusBadGateway, "upstream_error", "Upstream service temporarily unavailable"
	default:
		return http.StatusBadGateway, "upstream_error", "Upstream request failed"
	}
}

// handleStreamingAwareError handles errors that may occur after streaming has started
func (h *GatewayHandler) handleStreamingAwareError(c *gin.Context, status int, errType, message string, streamStarted bool) {
	message = service.ClientSafeUpstreamErrorMessage(service.ClientBrandFromGin(c), message)
	if streamStarted {
		// Stream already started, send error as SSE event then close
		flusher, ok := c.Writer.(http.Flusher)
		if ok {
			// SSE 错误事件固定 schema，使用 Quote 直拼可避免额外 Marshal 分配。
			errorEvent := `data: {"type":"error","error":{"type":` + strconv.Quote(errType) + `,"message":` + strconv.Quote(message) + `}}` + "\n\n"
			if _, err := fmt.Fprint(c.Writer, errorEvent); err != nil {
				_ = c.Error(err)
			}
			flusher.Flush()
		}
		return
	}

	// Normal case: return JSON response with proper status code
	h.errorResponse(c, status, errType, message)
}

func (h *GatewayHandler) handleClientRequestError(c *gin.Context, err *service.ClientRequestError, streamStarted bool) {
	if err == nil {
		return
	}
	status := err.StatusCode
	if status == 0 {
		status = http.StatusBadRequest
	}
	errType := strings.TrimSpace(err.ErrorType)
	if errType == "" {
		errType = "invalid_request_error"
	}
	message := err.Message
	if strings.TrimSpace(message) == "" {
		message = "Invalid request"
	}
	h.handleStreamingAwareError(c, status, errType, message, streamStarted)
}

// ensureForwardErrorResponse 在 Forward 返回错误但尚未写响应时补写统一错误响应。
func (h *GatewayHandler) ensureForwardErrorResponse(c *gin.Context, streamStarted bool) bool {
	if c == nil || c.Writer == nil || c.Writer.Written() {
		return false
	}
	h.handleStreamingAwareError(c, http.StatusBadGateway, "upstream_error", "Upstream request failed", streamStarted)
	return true
}

// checkClaudeCodeVersion 检查 Claude Code 客户端版本是否满足版本要求
// 仅对已识别的 Claude Code 客户端执行，count_tokens 路径除外
func (h *GatewayHandler) checkClaudeCodeVersion(c *gin.Context) bool {
	ctx := c.Request.Context()
	if !service.IsClaudeCodeClient(ctx) {
		return true
	}

	// 排除 count_tokens 子路径
	if strings.HasSuffix(c.Request.URL.Path, "/count_tokens") {
		return true
	}

	minVersion, maxVersion := h.settingService.GetClaudeCodeVersionBounds(ctx)
	if minVersion == "" && maxVersion == "" {
		return true // 未设置，不检查
	}

	clientVersion := service.GetClaudeCodeVersion(ctx)
	if clientVersion == "" {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error",
			"Unable to determine Claude Code version. Please update Claude Code: npm update -g @anthropic-ai/claude-code")
		return false
	}

	if minVersion != "" && service.CompareVersions(clientVersion, minVersion) < 0 {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error",
			fmt.Sprintf("Your Claude Code version (%s) is below the minimum required version (%s). "+
				"For the native Linux client, update with: %s",
				clientVersion, minVersion, claudeCodeNativeVersionInstruction(minVersion)))
		return false
	}

	if maxVersion != "" && service.CompareVersions(clientVersion, maxVersion) > 0 {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error",
			fmt.Sprintf("Your Claude Code version (%s) exceeds the maximum allowed version (%s). "+
				"For the native Linux client, downgrade with: %s",
				clientVersion, maxVersion, claudeCodeNativeVersionInstruction(maxVersion)))
		return false
	}

	return true
}

// errorResponse 返回Claude API格式的错误响应
func (h *GatewayHandler) errorResponse(c *gin.Context, status int, errType, message string) {
	message = service.ClientSafeUpstreamErrorMessage(service.ClientBrandFromGin(c), message)
	c.JSON(status, gin.H{
		"type": "error",
		"error": gin.H{
			"type":    errType,
			"message": message,
		},
	})
}

// errorResponseCode is errorResponse plus a stable machine code the client can
// branch on (error.code), independent of the human message.
func (h *GatewayHandler) errorResponseCode(c *gin.Context, status int, errType, code, message string) {
	message = service.ClientSafeUpstreamErrorMessage(service.ClientBrandFromGin(c), message)
	c.JSON(status, gin.H{
		"type": "error",
		"error": gin.H{
			"type":    errType,
			"code":    code,
			"message": message,
		},
	})
}

// CountTokens handles token counting endpoint
// POST /v1/messages/count_tokens
// 特点：校验订阅/余额，但不计算并发、不记录使用量
func (h *GatewayHandler) CountTokens(c *gin.Context) {
	// 从context获取apiKey和user（ApiKeyAuth中间件已设置）
	apiKey, ok := middleware2.GetAPIKeyFromContext(c)
	if !ok {
		h.errorResponse(c, http.StatusUnauthorized, "authentication_error", "Invalid API key")
		return
	}

	_, ok = middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		h.errorResponse(c, http.StatusInternalServerError, "api_error", "User context not found")
		return
	}
	reqLog := requestLogger(
		c,
		"handler.gateway.count_tokens",
		zap.Int64("api_key_id", apiKey.ID),
		zap.Any("group_id", apiKey.GroupID),
	)
	defer h.maybeLogCompatibilityFallbackMetrics(reqLog)

	// 读取请求体
	body, err := pkghttputil.ReadRequestBodyWithPrealloc(c.Request)
	if err != nil {
		if maxErr, ok := extractMaxBytesError(err); ok {
			h.errorResponse(c, http.StatusRequestEntityTooLarge, "invalid_request_error", buildBodyTooLargeMessage(maxErr.Limit))
			return
		}
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "Failed to read request body")
		return
	}

	if len(body) == 0 {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "Request body is empty")
		return
	}

	setOpsRequestContext(c, "", false, body)

	parsedReq, err := service.ParseGatewayRequest(body, domain.PlatformAnthropic)
	if err != nil {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "Failed to parse request body")
		return
	}
	// count_tokens 走 messages 严格校验时，复用已解析请求，避免二次反序列化。
	SetClaudeCodeClientContext(c, body, parsedReq)
	reqLog = reqLog.With(zap.String("model", parsedReq.Model), zap.Bool("stream", parsedReq.Stream))
	// 在请求上下文中记录 thinking 状态，供 Antigravity 最终模型 key 推导/模型维度限流使用
	c.Request = c.Request.WithContext(service.WithThinkingEnabled(c.Request.Context(), parsedReq.ThinkingEnabled, h.metadataBridgeEnabled()))

	// 验证 model 必填
	if parsedReq.Model == "" {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "model is required")
		return
	}
	// A free pricing tier has no platform accounts and (before BE2) no
	// buyer path: 404 before the model block, the request shape, billing
	// and device checks.
	if apiKey.Group != nil && apiKey.Group.MarketTier && apiKey.Group.IsMarketAsk() {
		h.errorResponse(c, http.StatusNotFound, "not_found_error", "count_tokens endpoint is not supported for this group")
		return
	}
	if apiKey.Group != nil && apiKey.Group.IsModelBlocked(parsedReq.Model) {
		h.errorResponse(c, userScopedRejectStatus(c), "permission_error", service.ClientBrandFromGin(c).ModelNotAllowedMessage(parsedReq.Model))
		return
	}

	setOpsRequestContext(c, parsedReq.Model, parsedReq.Stream, body)

	platform := ""
	if forcePlatform, ok := middleware2.GetForcePlatformFromContext(c); ok {
		platform = forcePlatform
	} else if apiKey.Group != nil {
		platform = apiKey.Group.Platform
	}
	if err := h.gatewayService.ValidateClaudeOAuthRequestShapeForGroup(c.Request.Context(), c, apiKey.GroupID, platform, parsedReq, body, true); err != nil {
		var clientReqErr *service.ClientRequestError
		if errors.As(err, &clientReqErr) {
			h.handleClientRequestError(c, clientReqErr, false)
			return
		}
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}
	if h.rejectByInputPrefilter(c, apiKey, parsedReq, false) {
		return
	}
	h.submitInputModeration(c, apiKey, parsedReq)

	// 获取订阅信息（可能为nil）
	subscription, _ := middleware2.GetSubscriptionFromContext(c)

	// 校验 billing eligibility（订阅/余额）
	// 【注意】不计算并发，但需要校验订阅/余额
	if err := h.billingCacheService.CheckBillingEligibility(c.Request.Context(), apiKey.User, apiKey, apiKey.Group, subscription); err != nil {
		status, code, message := billingErrorResponse(c, err)
		h.errorResponse(c, status, code, message)
		return
	}
	if !h.checkClaudeDeviceLimit(c, apiKey, parsedReq, false) {
		return
	}

	// 计算粘性会话 hash
	parsedReq.SessionContext = &service.SessionContext{
		ClientIP:  ip.GetClientIP(c),
		UserAgent: c.GetHeader("User-Agent"),
		APIKeyID:  apiKey.ID,
	}
	sessionHash := h.gatewayService.GenerateSessionHash(parsedReq)
	var sessionBoundAccountID int64
	var stickyBindingSource string

	// 选择支持该模型的账号
	var account *service.Account
	if apiKey.Group != nil && apiKey.Group.MarketTier {
		// Market tier: platform accounts only, never the Messages sticky
		// binding, never another tier. A free pricing tier has neither
		// platform accounts nor (before BE2) a buyer path: 404 at once.
		if apiKey.Group.IsMarketAsk() {
			err = service.ErrMarketCountTokensUnsupported
		} else {
			account, err = h.gatewayService.SelectMarketTierCountTokensAccount(c.Request.Context(), apiKey.GroupID, parsedReq.Model)
		}
		if errors.Is(err, service.ErrMarketCountTokensUnsupported) {
			h.errorResponse(c, http.StatusNotFound, "not_found_error", "count_tokens endpoint is not supported for this group")
			return
		}
	} else {
		sessionBoundAccountID, stickyBindingSource, _ = h.gatewayService.GetCachedSessionAccountIDWithSource(c.Request.Context(), apiKey.GroupID, sessionHash)
		account, err = h.gatewayService.SelectAccountForModel(c.Request.Context(), apiKey.GroupID, sessionHash, parsedReq.Model)
	}
	if err != nil {
		reqLog.Warn("gateway.count_tokens_select_account_failed", zap.Error(err))
		h.errorResponse(c, http.StatusServiceUnavailable, "api_error", service.ClientBrandFromGin(c).CountTokensUnavailableMessage())
		return
	}
	setOpsSelectedAccount(c, account.ID, account.Platform)
	service.SetOpsClaudeOAuthSelectionAttribution(c, account, oauthSelectionSource(account.ID, sessionBoundAccountID, stickyBindingSource, false), "count_tokens")

	// 转发请求（不记录使用量）
	forwardStart := time.Now()
	h.prepareSuccessfulRequestBodyCapture(c, apiKey)
	if err := h.gatewayService.ForwardCountTokens(c.Request.Context(), c, account, parsedReq); err != nil {
		var clientReqErr *service.ClientRequestError
		if errors.As(err, &clientReqErr) {
			h.handleClientRequestError(c, clientReqErr, false)
			return
		}
		reqLog.Error("gateway.count_tokens_forward_failed", zap.Int64("account_id", account.ID), zap.Error(err))
		// 错误响应已在 ForwardCountTokens 中处理
		return
	}
	if status := c.Writer.Status(); status < 200 || status >= 300 {
		// ForwardCountTokens answered an expected non-2xx without an error
		// (e.g. upstream does not support count_tokens): not a success.
		return
	}
	usageSessionID := service.ResolveClaudeUsageSessionID(parsedReq.MetadataUserID, c.GetHeader("X-Claude-Code-Session-Id"))
	result := &service.ForwardResult{
		Model:    parsedReq.Model,
		Stream:   false,
		Duration: time.Since(forwardStart),
	}
	h.captureSuccessfulRequestBody(c, body, result, apiKey, account, usageSessionID, GetInboundEndpoint(c), GetUpstreamEndpoint(c, account.Platform), service.HashUsageRequestPayload(body))
}

// InterceptType 表示请求拦截类型
type InterceptType int

const (
	InterceptTypeNone              InterceptType = iota
	InterceptTypeWarmup                          // 预热请求（返回 "New Conversation"）
	InterceptTypeSuggestionMode                  // SUGGESTION MODE（返回空字符串）
	InterceptTypeMaxTokensOneHaiku               // max_tokens=1 + haiku 探测请求（返回 "#"）
)

// isHaikuModel 检查模型名称是否包含 "haiku"（大小写不敏感）
func isHaikuModel(model string) bool {
	return strings.Contains(strings.ToLower(model), "haiku")
}

// isMaxTokensOneHaikuRequest 检查是否为 max_tokens=1 + haiku 模型的探测请求
// 这类请求用于 Claude Code 验证 API 连通性
// 条件：max_tokens == 1 且 model 包含 "haiku" 且非流式请求
func isMaxTokensOneHaikuRequest(model string, maxTokens int, isStream bool) bool {
	return maxTokens == 1 && isHaikuModel(model) && !isStream
}

// detectInterceptType 检测请求是否需要拦截，返回拦截类型
// 参数说明：
//   - body: 请求体字节
//   - model: 请求的模型名称
//   - maxTokens: max_tokens 值
//   - isStream: 是否为流式请求
//   - isClaudeCodeClient: 是否已通过 Claude Code 客户端校验
func detectInterceptType(body []byte, model string, maxTokens int, isStream bool, isClaudeCodeClient bool) InterceptType {
	// 优先检查 max_tokens=1 + haiku 探测请求（仅非流式）
	if isClaudeCodeClient && isMaxTokensOneHaikuRequest(model, maxTokens, isStream) {
		return InterceptTypeMaxTokensOneHaiku
	}

	// 快速检查：如果不包含任何关键字，直接返回
	bodyStr := string(body)
	hasSuggestionMode := strings.Contains(bodyStr, "[SUGGESTION MODE:")
	hasWarmupKeyword := strings.Contains(bodyStr, "title") || strings.Contains(bodyStr, "Warmup")

	if !hasSuggestionMode && !hasWarmupKeyword {
		return InterceptTypeNone
	}

	// 解析请求（只解析一次）
	var req struct {
		Messages []struct {
			Role    string `json:"role"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"messages"`
		System []struct {
			Text string `json:"text"`
		} `json:"system"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return InterceptTypeNone
	}

	// 检查 SUGGESTION MODE（最后一条 user 消息）
	if hasSuggestionMode && len(req.Messages) > 0 {
		lastMsg := req.Messages[len(req.Messages)-1]
		if lastMsg.Role == "user" && len(lastMsg.Content) > 0 &&
			lastMsg.Content[0].Type == "text" &&
			strings.HasPrefix(lastMsg.Content[0].Text, "[SUGGESTION MODE:") {
			return InterceptTypeSuggestionMode
		}
	}

	// 检查 Warmup 请求
	if hasWarmupKeyword {
		// 检查 messages 中的标题提示模式
		for _, msg := range req.Messages {
			for _, content := range msg.Content {
				if content.Type == "text" {
					if strings.Contains(content.Text, "Please write a 5-10 word title for the following conversation:") ||
						content.Text == "Warmup" {
						return InterceptTypeWarmup
					}
				}
			}
		}
		// 检查 system 中的标题提取模式
		for _, sys := range req.System {
			if strings.Contains(sys.Text, "nalyze if this message indicates a new conversation topic. If it does, extract a 2-3 word title") {
				return InterceptTypeWarmup
			}
		}
	}

	return InterceptTypeNone
}

// sendMockInterceptStream 发送流式 mock 响应（用于请求拦截）
func sendMockInterceptStream(c *gin.Context, model string, interceptType InterceptType) {
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")

	// 根据拦截类型决定响应内容
	var msgID string
	var outputTokens int
	var textDeltas []string

	switch interceptType {
	case InterceptTypeSuggestionMode:
		msgID = "msg_mock_suggestion"
		outputTokens = 1
		textDeltas = []string{""} // 空内容
	default: // InterceptTypeWarmup
		msgID = "msg_mock_warmup"
		outputTokens = 2
		textDeltas = []string{"New", " Conversation"}
	}

	// Build message_start event with fixed schema.
	messageStartJSON := `{"type":"message_start","message":{"id":` + strconv.Quote(msgID) + `,"type":"message","role":"assistant","model":` + strconv.Quote(model) + `,"content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":10,"output_tokens":0}}}`

	// Build events
	events := []string{
		`event: message_start` + "\n" + `data: ` + string(messageStartJSON),
		`event: content_block_start` + "\n" + `data: {"content_block":{"text":"","type":"text"},"index":0,"type":"content_block_start"}`,
	}

	// Add text deltas
	for _, text := range textDeltas {
		deltaJSON := `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":` + strconv.Quote(text) + `}}`
		events = append(events, `event: content_block_delta`+"\n"+`data: `+string(deltaJSON))
	}

	// Add final events
	messageDeltaJSON := `{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"input_tokens":10,"output_tokens":` + strconv.Itoa(outputTokens) + `}}`

	events = append(events,
		`event: content_block_stop`+"\n"+`data: {"index":0,"type":"content_block_stop"}`,
		`event: message_delta`+"\n"+`data: `+string(messageDeltaJSON),
		`event: message_stop`+"\n"+`data: {"type":"message_stop"}`,
	)

	for _, event := range events {
		_, _ = c.Writer.WriteString(event + "\n\n")
		c.Writer.Flush()
		time.Sleep(20 * time.Millisecond)
	}
}

// generateRealisticMsgID 生成仿真的消息 ID（msg_bdrk_XXXXXXX 格式）
// 格式与 Claude API 真实响应一致，24 位随机字母数字
func generateRealisticMsgID() string {
	const charset = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	const idLen = 24
	randomBytes := make([]byte, idLen)
	if _, err := rand.Read(randomBytes); err != nil {
		return fmt.Sprintf("msg_bdrk_%d", time.Now().UnixNano())
	}
	b := make([]byte, idLen)
	for i := range b {
		b[i] = charset[int(randomBytes[i])%len(charset)]
	}
	return "msg_bdrk_" + string(b)
}

// sendMockInterceptResponse 发送非流式 mock 响应（用于请求拦截）
func sendMockInterceptResponse(c *gin.Context, model string, interceptType InterceptType) {
	var msgID, text, stopReason string
	var outputTokens int

	switch interceptType {
	case InterceptTypeSuggestionMode:
		msgID = "msg_mock_suggestion"
		text = ""
		outputTokens = 1
		stopReason = "end_turn"
	case InterceptTypeMaxTokensOneHaiku:
		msgID = generateRealisticMsgID()
		text = "#"
		outputTokens = 1
		stopReason = "max_tokens" // max_tokens=1 探测请求的 stop_reason 应为 max_tokens
	default: // InterceptTypeWarmup
		msgID = "msg_mock_warmup"
		text = "New Conversation"
		outputTokens = 2
		stopReason = "end_turn"
	}

	// 构建完整的响应格式（与 Claude API 响应格式一致）
	response := gin.H{
		"model":         model,
		"id":            msgID,
		"type":          "message",
		"role":          "assistant",
		"content":       []gin.H{{"type": "text", "text": text}},
		"stop_reason":   stopReason,
		"stop_sequence": nil,
		"usage": gin.H{
			"input_tokens":                10,
			"cache_creation_input_tokens": 0,
			"cache_read_input_tokens":     0,
			"cache_creation": gin.H{
				"ephemeral_5m_input_tokens": 0,
				"ephemeral_1h_input_tokens": 0,
			},
			"output_tokens": outputTokens,
			"total_tokens":  10 + outputTokens,
		},
	}

	c.JSON(http.StatusOK, response)
}

// billingErrorResponse is billingErrorDetails for a response about to be
// written on c. Its 429s (the API Key's own limits) and the balance and
// subscription 403s do not recover within a client's retry backoff, so it
// tells SDK clients (Claude Code, OpenAI SDKs) not to retry; the header only
// reaches the client when nothing was flushed yet (no wait ping, no
// WebSocket). Other 403s (e.g. a database error in the fallback branch) keep
// the default. The API Key limits are marked as the user's own limit for Ops.
func billingErrorResponse(c *gin.Context, err error) (status int, code, message string) {
	status, code, message = billingErrorDetails(err)
	if c == nil {
		return status, code, message
	}
	var subscriptionLimitErr *service.SubscriptionLimitError
	switch {
	case code == "rate_limit_exceeded":
		// API Key 5h/1d/7d caps: English with what to do on a customized site.
		message = service.ClientBrandFromGin(c).LimitErrorMessage(err)
	case status != http.StatusForbidden || code != "billing_error":
		// Only the classified 403 billing_error below; never a 503 that
		// wraps one of these causes.
	case errors.As(err, &subscriptionLimitErr):
		// Subscription limits: the reset time in UTC on a customized site.
		message = service.ClientBrandFromGin(c).LimitErrorMessage(err)
	case errors.Is(err, service.ErrInsufficientBalance):
		message = service.ClientBrandFromGin(c).InsufficientAccountBalanceMessage(message)
	}
	if status == http.StatusTooManyRequests {
		service.MarkOpsUserLimit(c)
		c.Header("x-should-retry", "false")
	} else if status == http.StatusForbidden && isBillingBusinessRejection(err) {
		c.Header("x-should-retry", "false")
	} else if status == http.StatusForbidden && isBillingDependencyFailure(err) &&
		!errors.Is(err, context.Canceled) && (c.Request == nil || c.Request.Context().Err() == nil) {
		// A raw (non-application) or 5xx error reached the generic 403:
		// an internal failure for Ops and the public availability.
		service.MarkOpsDependencyFailure(c)
	}
	return status, code, message
}

// isBillingDependencyFailure reports whether a billing check error that
// billingErrorDetails maps to the generic 403 billing_error is an
// infrastructure failure rather than a rejection: an error that is not an
// application error (a database or cache error passed through), or an
// application error with a 5xx code.
func isBillingDependencyFailure(err error) bool {
	if err == nil || isBillingBusinessRejection(err) {
		return false
	}
	var appErr *pkgerrors.ApplicationError
	if !errors.As(err, &appErr) {
		return true
	}
	return appErr.Code >= http.StatusInternalServerError
}

func isBillingBusinessRejection(err error) bool {
	var limitErr *service.SubscriptionLimitError
	return errors.As(err, &limitErr) ||
		errors.Is(err, service.ErrInsufficientBalance) ||
		errors.Is(err, service.ErrSubscriptionInvalid) ||
		errors.Is(err, service.ErrSubscriptionNotFound) ||
		errors.Is(err, service.ErrSubscriptionExpired) ||
		errors.Is(err, service.ErrSubscriptionSuspended)
}

func billingErrorDetails(err error) (status int, code, message string) {
	if errors.Is(err, service.ErrBillingServiceUnavailable) {
		msg := pkgerrors.Message(err)
		if msg == "" {
			msg = "Billing service temporarily unavailable. Please retry later."
		}
		return http.StatusServiceUnavailable, "billing_service_error", msg
	}
	if errors.Is(err, service.ErrAPIKeyRateLimit5hExceeded) ||
		errors.Is(err, service.ErrAPIKeyRateLimit1dExceeded) ||
		errors.Is(err, service.ErrAPIKeyRateLimit7dExceeded) {
		return http.StatusTooManyRequests, "rate_limit_exceeded", service.LimitErrorMessage(err)
	}
	var limitErr *service.SubscriptionLimitError
	if errors.As(err, &limitErr) {
		return http.StatusForbidden, "billing_error", limitErr.Message()
	}
	msg := pkgerrors.Message(err)
	if msg == "" {
		logger.L().With(
			zap.String("component", "handler.gateway.billing"),
			zap.Error(err),
		).Warn("gateway.billing_error_missing_message")
		msg = "Billing error"
	}
	return http.StatusForbidden, "billing_error", msg
}

func (h *GatewayHandler) metadataBridgeEnabled() bool {
	if h == nil || h.cfg == nil {
		return true
	}
	return h.cfg.Gateway.OpenAIWS.MetadataBridgeEnabled
}

func (h *GatewayHandler) maybeLogCompatibilityFallbackMetrics(reqLog *zap.Logger) {
	if reqLog == nil {
		return
	}
	if gatewayCompatibilityMetricsLogCounter.Add(1)%gatewayCompatibilityMetricsLogInterval != 0 {
		return
	}
	metrics := service.SnapshotOpenAICompatibilityFallbackMetrics()
	reqLog.Info("gateway.compatibility_fallback_metrics",
		zap.Int64("session_hash_legacy_read_fallback_total", metrics.SessionHashLegacyReadFallbackTotal),
		zap.Int64("session_hash_legacy_read_fallback_hit", metrics.SessionHashLegacyReadFallbackHit),
		zap.Int64("session_hash_legacy_dual_write_total", metrics.SessionHashLegacyDualWriteTotal),
		zap.Float64("session_hash_legacy_read_hit_rate", metrics.SessionHashLegacyReadHitRate),
		zap.Int64("metadata_legacy_fallback_total", metrics.MetadataLegacyFallbackTotal),
	)
}

// submitUsageRecordTask returns the submit mode so a market sale can count a
// task that was not enqueued (service.ObserveMarketUsageSubmit).
func (h *GatewayHandler) submitUsageRecordTask(task service.UsageRecordTask) service.UsageRecordSubmitMode {
	if task == nil {
		return service.UsageRecordSubmitModeDropped
	}
	if h.usageRecordWorkerPool != nil {
		return h.usageRecordWorkerPool.Submit(task)
	}
	// 回退路径：worker 池未注入时同步执行，避免退回到无界 goroutine 模式。
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	defer func() {
		if recovered := recover(); recovered != nil {
			logger.L().With(
				zap.String("component", "handler.gateway.messages"),
				zap.Any("panic", recovered),
			).Error("gateway.usage_record_task_panic_recovered")
		}
	}()
	task(ctx)
	return service.UsageRecordSubmitModeSync
}

// getUserMsgQueueMode 获取当前请求的 UMQ 模式
// 返回 "serialize" | "throttle" | ""
func (h *GatewayHandler) getUserMsgQueueMode(account *service.Account, parsed *service.ParsedRequest) string {
	if h.userMsgQueueHelper == nil {
		return ""
	}
	// 仅适用于 Anthropic OAuth/SetupToken 账号
	if !account.IsAnthropicOAuthOrSetupToken() {
		return ""
	}
	if !service.IsRealUserMessage(parsed) {
		return ""
	}
	// 账号级模式优先，fallback 到全局配置
	mode := account.GetUserMsgQueueMode()
	if mode == "" {
		mode = h.cfg.Gateway.UserMessageQueue.GetEffectiveMode()
	}
	return mode
}
