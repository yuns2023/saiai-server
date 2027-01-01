package handler

import (
	"context"
	"errors"
	"net/http"

	"github.com/Wei-Shaw/sub2api/internal/service"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
)

// OpenAI/Codex HTTP and WebSocket sharing market response helpers.
// Reuses the exact HTTP status codes, error types, x-should-retry headers,
// and Ops user-limit markings as Claude (gateway_handler.go / gateway_market_ask.go).

func (h *OpenAIGatewayHandler) writeHostedAccountShared(c *gin.Context, apiKey *service.APIKey, streamStarted, evidence bool) bool {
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

func (h *OpenAIGatewayHandler) writeMarketCapRequired(c *gin.Context, apiKey *service.APIKey, streamStarted bool) bool {
	if !service.MarketAskKeyMissingCap(apiKey) {
		return false
	}
	h.writeMarketCapRequiredResponse(c, streamStarted)
	return true
}

func (h *OpenAIGatewayHandler) writeMarketCapRequiredResponse(c *gin.Context, streamStarted bool) {
	if !streamStarted {
		c.Writer.Header().Del("Retry-After")
		c.Header("x-should-retry", "false")
	}
	service.MarkOpsUserLimit(c)
	h.handleStreamingAwareError(c, http.StatusForbidden, service.MarketCapRequiredType, service.MarketCapRequiredGatewayMessage, streamStarted)
}

func (h *OpenAIGatewayHandler) writeMarketNoSellerUnderCap(c *gin.Context, streamStarted bool) {
	if !streamStarted {
		c.Writer.Header().Del("Retry-After")
		c.Header("x-should-retry", "false")
	}
	service.MarkOpsUserLimit(c)
	h.handleStreamingAwareError(c, http.StatusServiceUnavailable, service.MarketNoSellerUnderCapType, service.MarketNoSellerUnderCapMessage, streamStarted)
}

func (h *OpenAIGatewayHandler) writeMarketAskReason(c *gin.Context, reason string, streamStarted bool) {
	errType, message, noRetry := service.MarketAskReasonAnswer(reason)
	if noRetry && !streamStarted {
		c.Writer.Header().Del("Retry-After")
		c.Header("x-should-retry", "false")
	}
	if service.MarketAskReasonIsProductRefusal(reason) {
		service.MarkOpsUserLimit(c)
	}
	h.handleStreamingAwareError(c, http.StatusServiceUnavailable, errType, message, streamStarted)
}

func (h *OpenAIGatewayHandler) writeMarketAskSelectionError(c *gin.Context, err error, onlyMarket bool, streamStarted bool) bool {
	if err == nil {
		return false
	}
	var unavailable *service.MarketAskUnavailableError
	switch {
	case errors.Is(err, service.ErrMarketAskCapMissing):
		h.writeMarketCapRequiredResponse(c, streamStarted)
		return true
	case errors.Is(err, service.ErrMarketNoSellerUnderCap):
		if !onlyMarket {
			return false
		}
		h.writeMarketNoSellerUnderCap(c, streamStarted)
		return true
	case errors.Is(err, service.ErrMarketAskQueueFull):
		if !onlyMarket {
			return false
		}
		h.handleStreamingAwareError(c, http.StatusTooManyRequests, "rate_limit_error", "Too many pending requests, please retry later", streamStarted)
		return true
	case errors.As(err, &unavailable):
		if !onlyMarket {
			return false
		}
		h.writeMarketAskReason(c, unavailable.Reason, streamStarted)
		return true
	}
	return false
}

func (h *OpenAIGatewayHandler) writeMarketAskTerminal(c *gin.Context, err error, streamStarted bool) bool {
	var terminal *service.MarketAskTerminalError
	if !errors.As(err, &terminal) {
		return false
	}
	if terminal.CapRequired() {
		h.writeMarketCapRequiredResponse(c, streamStarted)
		return true
	}
	h.writeMarketAskReason(c, terminal.Reason, streamStarted)
	return true
}

func openAIWSMarketRejection(c *gin.Context, status int, errType, message string) *openAIWSSessionRejection {
	return &openAIWSSessionRejection{
		status:  status,
		errType: errType,
		code:    errType,
		message: message,
		reason:  message,
	}
}

func openAIWSMarketRejectionFromErr(c *gin.Context, err error) (*openAIWSSessionRejection, bool) {
	if err == nil {
		return nil, false
	}
	var terminal *service.MarketAskTerminalError
	var unavailable *service.MarketAskUnavailableError
	switch {
	case errors.Is(err, service.ErrMarketAskCapMissing):
		service.MarkOpsUserLimit(c)
		return openAIWSMarketRejection(c, http.StatusForbidden, service.MarketCapRequiredType, service.MarketCapRequiredGatewayMessage), true
	case errors.Is(err, service.ErrMarketNoSellerUnderCap):
		service.MarkOpsUserLimit(c)
		return openAIWSMarketRejection(c, http.StatusServiceUnavailable, service.MarketNoSellerUnderCapType, service.MarketNoSellerUnderCapMessage), true
	case errors.Is(err, service.ErrMarketAskQueueFull):
		return openAIWSMarketRejection(c, http.StatusTooManyRequests, "rate_limit_error", "Too many pending requests, please retry later"), true
	case errors.As(err, &terminal):
		if terminal.CapRequired() {
			service.MarkOpsUserLimit(c)
			return openAIWSMarketRejection(c, http.StatusForbidden, service.MarketCapRequiredType, service.MarketCapRequiredGatewayMessage), true
		}
		errType, msg, _ := service.MarketAskReasonAnswer(terminal.Reason)
		if service.MarketAskReasonIsProductRefusal(terminal.Reason) {
			service.MarkOpsUserLimit(c)
		}
		return openAIWSMarketRejection(c, http.StatusServiceUnavailable, errType, msg), true
	case errors.As(err, &unavailable):
		errType, msg, _ := service.MarketAskReasonAnswer(unavailable.Reason)
		if service.MarketAskReasonIsProductRefusal(unavailable.Reason) {
			service.MarkOpsUserLimit(c)
		}
		return openAIWSMarketRejection(c, http.StatusServiceUnavailable, errType, msg), true
	case errors.Is(err, service.ErrMarketListingInvalidated):
		return openAIWSMarketRejection(c, http.StatusServiceUnavailable, "MARKET_LISTING_CHANGED", "The upstream market listing is no longer available for this session; reconnect to continue."), true
	case errors.Is(err, service.ErrMarketAdmissionRejected):
		return openAIWSMarketRejection(c, http.StatusServiceUnavailable, "MARKET_ADMISSION_REJECTED", "Market admission rejected for this turn; reconnect to continue."), true
	}
	return nil, false
}

func rejectOpenAIWSMarketAndClose(ctx context.Context, c *gin.Context, conn *coderws.Conn, rejection *openAIWSSessionRejection) {
	if rejection == nil {
		return
	}
	closeStatus := coderws.StatusPolicyViolation
	if rejection.status == http.StatusServiceUnavailable || rejection.status == http.StatusTooManyRequests {
		closeStatus = coderws.StatusTryAgainLater
	}
	_ = rejectOpenAIWSSession(ctx, c, conn, rejection)
	recordAndCloseOpenAIClientWS(c, conn, closeStatus, opsLocalFailure{
		status:      rejection.status,
		errType:     rejection.errType,
		code:        rejection.code,
		message:     rejection.message,
		wsCloseCode: int(closeStatus),
	})
}

func (h *OpenAIGatewayHandler) tryAcquireOpenAIWSAccountSlot(
	ctx context.Context,
	account *service.Account,
	marketSel *service.MarketSelection,
	maxConcurrency int,
) (func(), bool, error) {
	if marketSel.IsBuyer() {
		if h == nil || h.concurrencyHelper == nil || h.concurrencyHelper.concurrencyService == nil {
			return func() {}, true, nil
		}
		res, err := h.concurrencyHelper.concurrencyService.AcquireAccountBuyerSlot(ctx, account.ID, marketSel.Concurrency, marketSel.BuyerMaxConcurrency)
		if err != nil {
			return nil, false, err
		}
		if res == nil || !res.Acquired {
			return nil, false, nil
		}
		marketSel.LeaseID = res.LeaseID
		return res.ReleaseFunc, true, nil
	}
	return h.concurrencyHelper.TryAcquireAccountSlot(ctx, account.ID, maxConcurrency)
}
