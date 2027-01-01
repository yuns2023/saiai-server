package handler

import (
	"context"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	pkghttputil "github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// AntigravityGatewayHandler handles the 6 exact Antigravity Cloud Code RPC endpoints.
type AntigravityGatewayHandler struct {
	gatewayService      *service.AntigravityGatewayService
	concurrencyService  *service.ConcurrencyService
	billingCacheService *service.BillingCacheService
	cfg                 *config.Config
}

// NewAntigravityGatewayHandler creates an AntigravityGatewayHandler.
func NewAntigravityGatewayHandler(
	gatewayService *service.AntigravityGatewayService,
	concurrencyService *service.ConcurrencyService,
	billingCacheService *service.BillingCacheService,
	cfg *config.Config,
) *AntigravityGatewayHandler {
	return &AntigravityGatewayHandler{
		gatewayService:      gatewayService,
		concurrencyService:  concurrencyService,
		billingCacheService: billingCacheService,
		cfg:                 cfg,
	}
}

func (h *AntigravityGatewayHandler) generateRawLimit() int64 {
	limit := antigravity.MaxGenerateRawBodyBytes
	if h != nil && h.cfg != nil && h.cfg.Gateway.MaxBodySize > 0 && h.cfg.Gateway.MaxBodySize < limit {
		limit = h.cfg.Gateway.MaxBodySize
	}
	return limit
}

// StreamGenerateContent handles POST /antigravity/v1internal:streamGenerateContent.
func (h *AntigravityGatewayHandler) StreamGenerateContent(c *gin.Context) {
	if !service.AntigravityGatewayEnabled() || h == nil || h.gatewayService == nil {
		writeAntigravityError(c, http.StatusNotFound, "not_found_error", "Antigravity gateway is disabled")
		return
	}
	apiKey, ok := middleware2.GetAPIKeyFromContext(c)
	if !ok || apiKey == nil || apiKey.User == nil || apiKey.Group == nil {
		writeAntigravityError(c, http.StatusUnauthorized, "authentication_error", "Unauthorized")
		return
	}
	subscription, _ := middleware2.GetSubscriptionFromContext(c)

	// Market early checks before user slot acquisition or body read.
	if h.gatewayService.HostedAccountSharedBlocked(c.Request.Context(), apiKey, false) {
		c.Writer.Header().Del("Retry-After")
		c.Header("x-should-retry", "false")
		service.MarkOpsUserLimit(c)
		writeAntigravityError(c, http.StatusForbidden, service.HostedAccountSharedErrorType, service.ClientBrandFromGin(c).HostedAccountSharedMessage())
		return
	}
	if service.MarketAskKeyMissingCap(apiKey) {
		c.Writer.Header().Del("Retry-After")
		c.Header("x-should-retry", "false")
		service.MarkOpsUserLimit(c)
		writeAntigravityError(c, http.StatusForbidden, service.MarketCapRequiredType, service.MarketCapRequiredGatewayMessage)
		return
	}

	// Step 1: Acquire user/API-key concurrency slot BEFORE reading/decoding large bodies (§3, I18).
	slotAcquiredAt := time.Now().UTC()
	deadline, budgetOK := service.ComputeAntigravityRequestDeadline(slotAcquiredAt, h.cfg)
	if !budgetOK {
		writeAntigravityError(c, http.StatusServiceUnavailable, "api_error", "Insufficient concurrency slot TTL budget")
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

	// Step 2: Validate Content-Encoding allowlist & read bounded raw body under deadline (B3).
	encoding, err := antigravity.ValidateAndParseRequestEncoding(c.Request.Header)
	if err != nil {
		if errors.Is(err, antigravity.ErrConnectionContentEncoding) {
			writeAntigravityError(c, http.StatusBadRequest, "invalid_request_error", err.Error())
		} else {
			writeAntigravityError(c, http.StatusUnsupportedMediaType, "invalid_request_error", err.Error())
		}
		return
	}

	rc := http.NewResponseController(c.Writer)
	if setErr := rc.SetReadDeadline(deadline); setErr != nil && !errors.Is(setErr, http.ErrNotSupported) {
		_ = setErr
	}
	rawLimit := h.generateRawLimit()
	rawBody, err := readRequestBodyBounded(c.Request.Body, rawLimit)
	_ = rc.SetReadDeadline(time.Time{})
	if err != nil {
		if errors.Is(err, errAntigravityBodyTooLarge) {
			writeAntigravityError(c, http.StatusRequestEntityTooLarge, "request_too_large", pkghttputil.BodyTooLargeMessage(rawLimit))
		} else {
			writeAntigravityError(c, http.StatusBadRequest, "invalid_request_error", "Failed to read request body")
		}
		return
	}

	decodedBody, err := antigravity.DecodeBodyBounded(budgetCtx, rawBody, encoding, antigravity.MaxGenerateDecodedBodyBytes)
	if err != nil {
		writeDecodeError(c, err, antigravity.MaxGenerateDecodedBodyBytes)
		return
	}
	decodedLen := int64(len(decodedBody))

	meta, err := antigravity.ExtractGenerateRequestMeta(decodedBody)
	if err != nil {
		writeAntigravityError(c, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}

	// Step 3: Billing eligibility check (balance / subscription / key quota).
	if h.billingCacheService != nil {
		if err := h.billingCacheService.CheckBillingEligibility(budgetCtx, apiKey.User, apiKey, apiKey.Group, subscription); err != nil {
			status, errType, msg := mapBillingEligibilityError(err)
			writeAntigravityError(c, status, errType, msg)
			return
		}
	}

	// Step 4: Freeze unique server RequestID and payloadHash (I13).
	requestID := service.ResolveUsageBillingRequestID(budgetCtx, "")
	payloadHash := service.ComputePayloadHash(rawBody)

	flusher, _ := c.Writer.(http.Flusher)

	streamErr := h.gatewayService.HandleStreamGenerateContent(budgetCtx, &service.AntigravityStreamRequest{
		APIKey:            apiKey,
		User:              apiKey.User,
		Subscription:      subscription,
		GroupID:           apiKey.Group.ID,
		RawBody:           rawBody,
		DecodedBodyBytes:  decodedLen,
		ContentEncoding:   encoding,
		ContentType:       c.GetHeader("Content-Type"),
		UserAgent:         c.GetHeader("User-Agent"),
		AccountTrack:      c.GetHeader("X-Aicode-Account-Track"),
		IPAddress:         ip.GetTrustedClientIP(c),
		ClientAttestation: middleware2.GetClientAttestation(c),
		RequestedModel:    meta.Model,
		ThinkingLevel:     meta.ThinkingLevel,
		SessionKey:        meta.SessionKey,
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
	if streamErr != nil && !c.Writer.Written() {
		h.writeGatewayErr(c, streamErr)
	}
}

// LoadCodeAssist handles POST /antigravity/v1internal:loadCodeAssist.
func (h *AntigravityGatewayHandler) LoadCodeAssist(c *gin.Context) {
	h.handleControlRPC(c, service.AntigravityEndpointLoadCodeAssist, service.AntigravityUpstreamLoadCodeAssist)
}

// FetchAvailableModels handles POST /antigravity/v1internal:fetchAvailableModels.
func (h *AntigravityGatewayHandler) FetchAvailableModels(c *gin.Context) {
	h.handleControlRPC(c, service.AntigravityEndpointFetchAvailableModels, service.AntigravityUpstreamFetchAvailableModels)
}

// FetchAdminControls handles POST /antigravity/v1internal:fetchAdminControls.
func (h *AntigravityGatewayHandler) FetchAdminControls(c *gin.Context) {
	h.handleControlRPC(c, service.AntigravityEndpointFetchAdminControls, service.AntigravityUpstreamFetchAdminControls)
}

// ListExperiments handles POST /antigravity/v1internal:listExperiments.
func (h *AntigravityGatewayHandler) ListExperiments(c *gin.Context) {
	h.handleControlRPC(c, service.AntigravityEndpointListExperiments, service.AntigravityUpstreamListExperiments)
}

// RetrieveUserQuotaSummary handles POST /antigravity/v1internal:retrieveUserQuotaSummary.
func (h *AntigravityGatewayHandler) RetrieveUserQuotaSummary(c *gin.Context) {
	h.handleControlRPC(c, service.AntigravityEndpointRetrieveUserQuotaSummary, service.AntigravityUpstreamRetrieveUserQuotaSummary)
}

func (h *AntigravityGatewayHandler) handleControlRPC(c *gin.Context, inboundEndpoint, upstreamPath string) {
	if !service.AntigravityGatewayEnabled() || h == nil || h.gatewayService == nil {
		writeAntigravityError(c, http.StatusNotFound, "not_found_error", "Antigravity gateway is disabled")
		return
	}
	apiKey, ok := middleware2.GetAPIKeyFromContext(c)
	if !ok || apiKey == nil || apiKey.User == nil || apiKey.Group == nil {
		writeAntigravityError(c, http.StatusUnauthorized, "authentication_error", "Unauthorized")
		return
	}
	subscription, _ := middleware2.GetSubscriptionFromContext(c)

	slotAcquiredAt := time.Now().UTC()
	deadline, budgetOK := service.ComputeAntigravityRequestDeadline(slotAcquiredAt, h.cfg)
	if !budgetOK {
		writeAntigravityError(c, http.StatusServiceUnavailable, "api_error", "Insufficient concurrency slot TTL budget")
		return
	}
	// B3: control plane budget is strictly capped at 30s from slot acquisition.
	if ctrlDeadline := slotAcquiredAt.Add(service.AntigravityControlTimeout); ctrlDeadline.Before(deadline) {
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

	encoding, err := antigravity.ValidateAndParseRequestEncoding(c.Request.Header)
	if err != nil {
		if errors.Is(err, antigravity.ErrConnectionContentEncoding) {
			writeAntigravityError(c, http.StatusBadRequest, "invalid_request_error", err.Error())
		} else {
			writeAntigravityError(c, http.StatusUnsupportedMediaType, "invalid_request_error", err.Error())
		}
		return
	}

	rc := http.NewResponseController(c.Writer)
	if setErr := rc.SetReadDeadline(deadline); setErr != nil && !errors.Is(setErr, http.ErrNotSupported) {
		_ = setErr
	}
	rawBody, err := readRequestBodyBounded(c.Request.Body, antigravity.MaxControlRawBodyBytes)
	_ = rc.SetReadDeadline(time.Time{})
	if err != nil {
		if errors.Is(err, errAntigravityBodyTooLarge) {
			writeAntigravityError(c, http.StatusRequestEntityTooLarge, "request_too_large", pkghttputil.BodyTooLargeMessage(antigravity.MaxControlRawBodyBytes))
		} else {
			writeAntigravityError(c, http.StatusBadRequest, "invalid_request_error", "Failed to read request body")
		}
		return
	}

	// Validate bounded gzip decompression (4 MiB) before forwarding original raw bytes.
	decodedBody, err := antigravity.DecodeBodyBounded(budgetCtx, rawBody, encoding, antigravity.MaxControlDecodedBodyBytes)
	if err != nil {
		writeDecodeError(c, err, antigravity.MaxControlDecodedBodyBytes)
		return
	}
	decodedLen := int64(len(decodedBody))

	requestID := service.ResolveUsageBillingRequestID(budgetCtx, "")

	resp, err := h.gatewayService.HandleControlRPC(budgetCtx, &service.AntigravityControlRequest{
		InboundEndpoint:  inboundEndpoint,
		UpstreamPath:     upstreamPath,
		APIKey:           apiKey,
		User:             apiKey.User,
		Subscription:     subscription,
		GroupID:          apiKey.Group.ID,
		RawBody:          rawBody,
		DecodedBody:      decodedBody,
		DecodedBodyBytes: decodedLen,
		ContentEncoding:  encoding,
		ContentType:      c.GetHeader("Content-Type"),
		UserAgent:        c.GetHeader("User-Agent"),
		AccountTrack:     c.GetHeader("X-Aicode-Account-Track"),
		RequestID:        requestID,
		RequestDeadline:  deadline,
	})
	if err != nil {
		h.writeGatewayErr(c, err)
		return
	}

	// Return plaintext JSON with safe headers only (I19).
	hdr := c.Writer.Header()
	hdr.Del("Content-Encoding")
	hdr.Del("Content-Length")
	hdr.Del("Set-Cookie")
	hdr.Del("Location")
	c.Data(resp.StatusCode, resp.ContentType, resp.Body)
}

func (h *AntigravityGatewayHandler) acquireUserAPIKeySlot(ctx context.Context, apiKey *service.APIKey) (func(), error) {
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
		return nil, &service.AntigravityGatewayError{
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
		return nil, &service.AntigravityGatewayError{
			Status:  http.StatusTooManyRequests,
			Type:    "rate_limit_error",
			Message: msg,
		}
	}
	return res.ReleaseFunc, nil
}

func (h *AntigravityGatewayHandler) writeGatewayErr(c *gin.Context, err error) {
	var gwErr *service.AntigravityGatewayError
	if errors.As(err, &gwErr) {
		if gwErr.NoRetry {
			c.Writer.Header().Del("Retry-After")
			c.Header("x-should-retry", "false")
		}
		if gwErr.UserLimit {
			service.MarkOpsUserLimit(c)
		}
		msg := gwErr.Message
		if gwErr.Type == service.HostedAccountSharedErrorType {
			msg = service.ClientBrandFromGin(c).HostedAccountSharedMessage()
		}
		writeAntigravityError(c, gwErr.Status, gwErr.Type, msg)
		return
	}
	writeAntigravityError(c, http.StatusInternalServerError, "api_error", "Internal error")
}

func writeDecodeError(c *gin.Context, err error, limit int64) {
	switch {
	case errors.Is(err, antigravity.ErrUnsupportedEncoding), errors.Is(err, pkghttputil.ErrUnsupportedContentEncoding):
		writeAntigravityError(c, http.StatusUnsupportedMediaType, "invalid_request_error", "Unsupported Content-Encoding; only identity and gzip are allowed")
	case errors.Is(err, pkghttputil.ErrDecodedRequestBodyTooLarge):
		writeAntigravityError(c, http.StatusRequestEntityTooLarge, "request_too_large", pkghttputil.BodyTooLargeMessage(limit))
	default:
		writeAntigravityError(c, http.StatusBadRequest, "invalid_request_error", "Failed to decode request body")
	}
}

func mapBillingEligibilityError(err error) (int, string, string) {
	switch {
	case errors.Is(err, service.ErrInsufficientBalance):
		return http.StatusForbidden, "billing_error", "Insufficient balance"
	case errors.Is(err, service.ErrSubscriptionNotFound):
		return http.StatusForbidden, "subscription_error", "Active subscription required"
	case errors.Is(err, service.ErrFiveHourLimitExceeded), errors.Is(err, service.ErrDailyLimitExceeded), errors.Is(err, service.ErrWeeklyLimitExceeded), errors.Is(err, service.ErrMonthlyLimitExceeded):
		return http.StatusTooManyRequests, "rate_limit_error", "Usage limit exceeded"
	default:
		return http.StatusForbidden, "billing_error", "Billing eligibility check failed"
	}
}

var errAntigravityBodyTooLarge = errors.New("request body too large")

func readRequestBodyBounded(body io.ReadCloser, limit int64) ([]byte, error) {
	if body == nil {
		return []byte{}, nil
	}
	defer func() { _ = body.Close() }()
	data, err := io.ReadAll(io.LimitReader(body, limit+1))
	if int64(len(data)) > limit {
		return nil, errAntigravityBodyTooLarge
	}
	if err != nil {
		return nil, err
	}
	return data, nil
}

func writeAntigravityError(c *gin.Context, status int, errType, message string) {
	c.AbortWithStatusJSON(status, gin.H{
		"error": gin.H{
			"type":    errType,
			"message": message,
		},
	})
}
