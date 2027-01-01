package handler

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/grok"
	pkghttputil "github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// GrokGatewayHandler handles the dedicated /grok/v1/* gateway endpoints.
type GrokGatewayHandler struct {
	gatewayService      *service.GrokGatewayService
	concurrencyService  *service.ConcurrencyService
	billingCacheService *service.BillingCacheService
	cfg                 *config.Config
}

// NewGrokGatewayHandler constructs GrokGatewayHandler.
func NewGrokGatewayHandler(
	gatewayService *service.GrokGatewayService,
	concurrencyService *service.ConcurrencyService,
	billingCacheService *service.BillingCacheService,
	cfg *config.Config,
) *GrokGatewayHandler {
	return &GrokGatewayHandler{
		gatewayService:      gatewayService,
		concurrencyService:  concurrencyService,
		billingCacheService: billingCacheService,
		cfg:                 cfg,
	}
}

func (h *GrokGatewayHandler) inferenceBodyLimit() int64 {
	limit := grok.MaxInferenceRawBodyBytes
	if h != nil && h.cfg != nil && h.cfg.Gateway.MaxBodySize > 0 && h.cfg.Gateway.MaxBodySize < limit {
		limit = h.cfg.Gateway.MaxBodySize
	}
	return limit
}

// Responses handles POST /grok/v1/responses.
func (h *GrokGatewayHandler) Responses(c *gin.Context) {
	h.handleInference(c, grok.EndpointResponses, grok.EndpointPathResponses, grok.PathResponses)
}

// ChatCompletions handles POST /grok/v1/chat/completions.
func (h *GrokGatewayHandler) ChatCompletions(c *gin.Context) {
	h.handleInference(c, grok.EndpointChatCompletions, grok.EndpointPathChatCompletions, grok.PathChatCompletions)
}

// Messages handles POST /grok/v1/messages.
func (h *GrokGatewayHandler) Messages(c *gin.Context) {
	h.handleInference(c, grok.EndpointMessages, grok.EndpointPathMessages, grok.PathMessages)
}

// Settings handles GET /grok/v1/settings.
func (h *GrokGatewayHandler) Settings(c *gin.Context) {
	h.handleControl(c, grok.EndpointPathSettings, grok.PathSettings)
}

// Models handles GET /grok/v1/models.
func (h *GrokGatewayHandler) Models(c *gin.Context) {
	h.handleControl(c, grok.EndpointPathModels, grok.PathModels)
}

// ModelsV2 handles GET /grok/v1/models-v2.
func (h *GrokGatewayHandler) ModelsV2(c *gin.Context) {
	h.handleControl(c, grok.EndpointPathModelsV2, grok.PathModelsV2)
}

// StorageLimits handles GET /grok/v1/storage/limits.
func (h *GrokGatewayHandler) StorageLimits(c *gin.Context) {
	h.handleControl(c, grok.EndpointPathStorageLimits, grok.PathStorageLimits)
}

func (h *GrokGatewayHandler) handleInference(c *gin.Context, kind grok.EndpointKind, inboundEndpoint, upstreamPath string) {
	if !service.GrokGatewayEnabled() || h == nil || h.gatewayService == nil {
		writeGrokError(c, http.StatusNotFound, "not_found_error", "Grok gateway is disabled")
		return
	}
	apiKey, ok := middleware2.GetAPIKeyFromContext(c)
	if !ok || apiKey == nil || apiKey.User == nil || apiKey.Group == nil {
		writeGrokError(c, http.StatusUnauthorized, "authentication_error", "Unauthorized")
		return
	}
	subscription, _ := middleware2.GetSubscriptionFromContext(c)

	// Market early checks before user slot acquisition or body read.
	if h.gatewayService.HostedAccountSharedBlocked(c.Request.Context(), apiKey, false) {
		c.Writer.Header().Del("Retry-After")
		c.Header("x-should-retry", "false")
		service.MarkOpsUserLimit(c)
		writeGrokError(c, http.StatusForbidden, service.HostedAccountSharedErrorType, service.ClientBrandFromGin(c).HostedAccountSharedMessage())
		return
	}
	if service.MarketAskKeyMissingCap(apiKey) {
		c.Writer.Header().Del("Retry-After")
		c.Header("x-should-retry", "false")
		service.MarkOpsUserLimit(c)
		writeGrokError(c, http.StatusForbidden, service.MarketCapRequiredType, service.MarketCapRequiredGatewayMessage)
		return
	}

	// Step 1: Acquire user/API-key concurrency slot BEFORE reading large request bodies.
	slotAcquiredAt := time.Now().UTC()
	deadline, budgetOK := service.ComputeGrokRequestDeadline(slotAcquiredAt, h.cfg)
	if !budgetOK {
		writeGrokError(c, http.StatusServiceUnavailable, "api_error", "Insufficient concurrency slot TTL budget")
		return
	}
	budgetCtx, cancelBudget := context.WithDeadline(c.Request.Context(), deadline)
	defer cancelBudget()

	releaseSlot, err := h.acquireUserAPIKeySlot(budgetCtx, apiKey)
	if err != nil {
		h.writeGatewayErr(c, err)
		return
	}
	released := false
	safeRelease := func() {
		if !released {
			released = true
			releaseSlot()
		}
	}
	defer safeRelease()

	// Step 2: Read bounded request body (supporting optional gzip decoding).
	rawLimit := h.inferenceBodyLimit()
	rc := http.NewResponseController(c.Writer)
	if setErr := rc.SetReadDeadline(deadline); setErr != nil && !errors.Is(setErr, http.ErrNotSupported) {
		_ = setErr
	}
	rawBody, wireBodyBytes, err := readGrokRequestBody(c.Request, rawLimit)
	_ = rc.SetReadDeadline(time.Time{})
	if err != nil {
		switch {
		case errors.Is(err, errGrokBodyTooLarge):
			writeGrokError(c, http.StatusRequestEntityTooLarge, "request_too_large", pkghttputil.BodyTooLargeMessage(rawLimit))
		case errors.Is(err, errGrokUnsupportedEncoding):
			writeGrokError(c, http.StatusUnsupportedMediaType, "invalid_request_error", "Unsupported Content-Encoding; only identity and gzip are allowed")
		default:
			writeGrokError(c, http.StatusBadRequest, "invalid_request_error", "Failed to read request body")
		}
		return
	}

	meta := grok.ExtractRequestMeta(rawBody)

	// Step 3: Billing eligibility check (balance / subscription / key quota).
	if h.billingCacheService != nil {
		if err := h.billingCacheService.CheckBillingEligibility(budgetCtx, apiKey.User, apiKey, apiKey.Group, subscription); err != nil {
			status, errType, msg := mapBillingEligibilityError(err)
			writeGrokError(c, status, errType, msg)
			return
		}
	}

	// Step 4: Freeze unique server RequestID and payloadHash.
	requestID := service.ResolveUsageBillingRequestID(budgetCtx, "")
	payloadHash := service.ComputePayloadHash(rawBody)

	flusher, _ := c.Writer.(http.Flusher)

	infErr := h.gatewayService.HandleInference(budgetCtx, &service.GrokInferenceRequest{
		EndpointKind:      kind,
		InboundEndpoint:   inboundEndpoint,
		UpstreamPath:      upstreamPath,
		APIKey:            apiKey,
		User:              apiKey.User,
		Subscription:      subscription,
		GroupID:           apiKey.Group.ID,
		RawBody:           rawBody,
		WireBodyBytes:     wireBodyBytes,
		DecodedBodyBytes:  int64(len(rawBody)),
		Headers:           c.Request.Header.Clone(),
		UserAgent:         c.GetHeader("User-Agent"),
		IPAddress:         ip.GetTrustedClientIP(c),
		ClientAttestation: middleware2.GetClientAttestation(c),
		RequestedModel:    meta.Model,
		ReasoningEffort:   meta.ReasoningEffort,
		StickyKey:         grok.StickyKeyFromHeaders(c.Request.Header),
		RequestID:         requestID,
		PayloadHash:       payloadHash,
		RequestDeadline:   deadline,
		StartTime:         slotAcquiredAt,
		Writer:            c.Writer,
		SetWriteDeadline: func(dl time.Time) {
			if err := rc.SetWriteDeadline(dl); err != nil && !errors.Is(err, http.ErrNotSupported) {
				_ = err
			}
		},
		Flush: func() {
			if flusher != nil {
				flusher.Flush()
			}
		},
		ReleaseUserSlot: safeRelease,
	})
	if infErr != nil && !c.Writer.Written() {
		h.writeGatewayErr(c, infErr)
	}
}

func (h *GrokGatewayHandler) handleControl(c *gin.Context, inboundEndpoint, upstreamPath string) {
	if !service.GrokGatewayEnabled() || h == nil || h.gatewayService == nil {
		writeGrokError(c, http.StatusNotFound, "not_found_error", "Grok gateway is disabled")
		return
	}
	apiKey, ok := middleware2.GetAPIKeyFromContext(c)
	if !ok || apiKey == nil || apiKey.User == nil || apiKey.Group == nil {
		writeGrokError(c, http.StatusUnauthorized, "authentication_error", "Unauthorized")
		return
	}
	if (apiKey.Status != "" && !apiKey.IsActive()) || (apiKey.User.Status != "" && !apiKey.User.IsActive()) {
		writeGrokError(c, http.StatusForbidden, "permission_error", "Account or API key is inactive")
		return
	}
	subscription, _ := middleware2.GetSubscriptionFromContext(c)

	slotAcquiredAt := time.Now().UTC()
	deadline, budgetOK := service.ComputeGrokRequestDeadline(slotAcquiredAt, h.cfg)
	if !budgetOK {
		writeGrokError(c, http.StatusServiceUnavailable, "api_error", "Insufficient concurrency slot TTL budget")
		return
	}
	if ctrlDeadline := slotAcquiredAt.Add(service.GrokControlTimeout); ctrlDeadline.Before(deadline) {
		deadline = ctrlDeadline
	}
	budgetCtx, cancelBudget := context.WithDeadline(c.Request.Context(), deadline)
	defer cancelBudget()

	releaseSlot, err := h.acquireUserAPIKeySlot(budgetCtx, apiKey)
	if err != nil {
		h.writeGatewayErr(c, err)
		return
	}
	defer releaseSlot()

	requestID := service.ResolveUsageBillingRequestID(budgetCtx, "")

	resp, err := h.gatewayService.HandleControl(budgetCtx, &service.GrokControlRequest{
		InboundEndpoint: inboundEndpoint,
		UpstreamPath:    upstreamPath,
		APIKey:          apiKey,
		User:            apiKey.User,
		Subscription:    subscription,
		GroupID:         apiKey.Group.ID,
		Headers:         c.Request.Header.Clone(),
		RequestID:       requestID,
		RequestDeadline: deadline,
	})
	if err != nil {
		h.writeGatewayErr(c, err)
		return
	}

	hdr := c.Writer.Header()
	grok.CopySafeResponseHeaders(hdr, resp.Headers, resp.StatusCode)
	ct := resp.ContentType
	if ct == "" {
		ct = "application/json"
	}
	c.Data(resp.StatusCode, ct, resp.Body)
}

func (h *GrokGatewayHandler) acquireUserAPIKeySlot(ctx context.Context, apiKey *service.APIKey) (func(), error) {
	if h.concurrencyService == nil {
		return func() {}, nil
	}
	res, err := h.concurrencyService.AcquireUserAPIKeySlot(
		ctx,
		apiKey.User.ID,
		apiKey.User.Concurrency,
		apiKey.ID,
		apiKey.MaxConcurrency,
	)
	if err != nil {
		return nil, &service.GrokGatewayError{
			Status:  http.StatusServiceUnavailable,
			Type:    "api_error",
			Message: "Concurrency control unavailable",
		}
	}
	if !res.Acquired {
		msg := "Too many concurrent requests"
		if res.APIKeyFull {
			msg = "API key concurrency limit exceeded"
		}
		return nil, &service.GrokGatewayError{
			Status:  http.StatusTooManyRequests,
			Type:    "rate_limit_error",
			Message: msg,
		}
	}
	return res.ReleaseFunc, nil
}

func (h *GrokGatewayHandler) writeGatewayErr(c *gin.Context, err error) {
	var gwErr *service.GrokGatewayError
	if errors.As(err, &gwErr) {
		if gwErr.NoRetry {
			c.Writer.Header().Del("Retry-After")
			c.Header("x-should-retry", "false")
		}
		if gwErr.UserLimit {
			service.MarkOpsUserLimit(c)
		}
		if gwErr.Headers != nil {
			grok.CopySafeResponseHeaders(c.Writer.Header(), gwErr.Headers, gwErr.Status)
		}
		if len(gwErr.RawBody) > 0 {
			ct := gwErr.ContentType
			if ct == "" {
				ct = "application/json"
			}
			c.Data(gwErr.Status, ct, gwErr.RawBody)
			c.Abort()
			return
		}
		msg := gwErr.Message
		if gwErr.Type == service.HostedAccountSharedErrorType {
			msg = service.ClientBrandFromGin(c).HostedAccountSharedMessage()
		}
		writeGrokError(c, gwErr.Status, gwErr.Type, msg)
		return
	}
	writeGrokError(c, http.StatusInternalServerError, "api_error", "Internal error")
}

var (
	errGrokBodyTooLarge        = errors.New("grok request body too large")
	errGrokUnsupportedEncoding = errors.New("grok unsupported content encoding")
)

func isGrokMaxBytesErr(err error) bool {
	var maxBytesErr *http.MaxBytesError
	return errors.As(err, &maxBytesErr)
}

func readGrokRequestBody(req *http.Request, limit int64) ([]byte, int64, error) {
	if req == nil || req.Body == nil {
		return []byte{}, 0, nil
	}
	defer func() { _ = req.Body.Close() }()

	encValues := req.Header.Values("Content-Encoding")
	if len(encValues) > 1 {
		return nil, 0, errGrokUnsupportedEncoding
	}
	enc := ""
	if len(encValues) == 1 {
		enc = strings.ToLower(strings.TrimSpace(encValues[0]))
	}

	switch enc {
	case "", "identity":
		data, err := io.ReadAll(io.LimitReader(req.Body, limit+1))
		if isGrokMaxBytesErr(err) || int64(len(data)) > limit {
			return nil, 0, errGrokBodyTooLarge
		}
		if err != nil {
			return nil, 0, err
		}
		return data, int64(len(data)), nil
	case "gzip":
		compressed, err := io.ReadAll(io.LimitReader(req.Body, limit+1))
		if isGrokMaxBytesErr(err) || int64(len(compressed)) > limit {
			return nil, 0, errGrokBodyTooLarge
		}
		if err != nil {
			return nil, 0, err
		}
		gr, err := gzip.NewReader(bytes.NewReader(compressed))
		if err != nil {
			return nil, 0, err
		}
		defer func() { _ = gr.Close() }()
		data, err := io.ReadAll(io.LimitReader(gr, limit+1))
		if isGrokMaxBytesErr(err) || int64(len(data)) > limit {
			return nil, 0, errGrokBodyTooLarge
		}
		if err != nil {
			return nil, 0, err
		}
		return data, int64(len(compressed)), nil
	default:
		return nil, 0, errGrokUnsupportedEncoding
	}
}

func writeGrokError(c *gin.Context, status int, errType, message string) {
	c.AbortWithStatusJSON(status, gin.H{
		"error": gin.H{
			"type":    errType,
			"message": message,
		},
	})
}
