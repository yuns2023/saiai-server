package handler

import (
	"errors"
	"net/http"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// Free pricing (B), BE2: the gateway answers of an ask tier.
//
//   - A key on an ask tier without a cap: 403 MARKET_CAP_REQUIRED with
//     x-should-retry: false, before any user / key queue can flush an SSE
//     ping (writeMarketCapRequired), and again if a later admission finds
//     the cap cleared.
//   - No seller with ask ≤ cap (confirmed by the ask selection after the
//     market, free pricing and price gates): 503 MARKET_NO_SELLER_UNDER_CAP
//     with x-should-retry: false and no Retry-After, at the first selection
//     and after a reselection whose failures were all market invalidations.
//   - Market off / free pricing off / a zero model rate / an inactive key:
//     503 with their own type (MARKET_DISABLED, …) and x-should-retry: false;
//     a moved key the same without the header; unconfirmed reasons (a switch
//     never read, a failed price lookup) the generic retryable 503. Sellers
//     ≤ cap whose queues are all full keep the existing 429; any real
//     upstream failure keeps its own error.
//
// After an SSE ping the status and headers are committed: the same error is
// an SSE error event.

// writeMarketCapRequired answers 403 MARKET_CAP_REQUIRED for a key bound to
// an ask tier without a cap (nothing written otherwise).
func (h *GatewayHandler) writeMarketCapRequired(c *gin.Context, apiKey *service.APIKey, streamStarted bool) bool {
	if !service.MarketAskKeyMissingCap(apiKey) {
		return false
	}
	h.writeMarketCapRequiredResponse(c, streamStarted)
	return true
}

func (h *GatewayHandler) writeMarketCapRequiredResponse(c *gin.Context, streamStarted bool) {
	if !streamStarted {
		c.Writer.Header().Del("Retry-After")
		c.Header("x-should-retry", "false")
	}
	service.MarkOpsUserLimit(c)
	h.handleStreamingAwareError(c, http.StatusForbidden, service.MarketCapRequiredType, service.MarketCapRequiredGatewayMessage, streamStarted)
}

func (h *GatewayHandler) writeMarketNoSellerUnderCap(c *gin.Context, streamStarted bool) {
	if !streamStarted {
		c.Writer.Header().Del("Retry-After")
		c.Header("x-should-retry", "false")
	}
	service.MarkOpsUserLimit(c)
	h.handleStreamingAwareError(c, http.StatusServiceUnavailable, service.MarketNoSellerUnderCapType, service.MarketNoSellerUnderCapMessage, streamStarted)
}

// writeMarketAskSelectionError answers an ask-tier selection failure that
// has its own contract; false = not one of them (the caller keeps its path).
// fs is the request's failover state: an earlier real failure keeps its own
// error (only market invalidations may precede NO_SELLER / queue-full).
func (h *GatewayHandler) writeMarketAskSelectionError(c *gin.Context, err error, fs *FailoverState, streamStarted bool) bool {
	if err == nil {
		return false
	}
	onlyMarket := fs == nil || fs.LastFailoverErr == nil || fs.OnlyMarketInvalidated()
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
		// Its own reason, never NO_SELLER_UNDER_CAP (raising the cap would
		// not help).
		h.writeMarketAskReason(c, unavailable.Reason, streamStarted)
		return true
	}
	return false
}

// writeMarketAskReason answers a free pricing refusal with its own
// machine-readable type; a confirmed, deterministic refusal (market or free
// pricing off, a zero model rate, an inactive key) also tells the client not
// to retry. Unconfirmed reasons (a switch never read, a price lookup that
// failed) and a moved key keep the client's retries.
func (h *GatewayHandler) writeMarketAskReason(c *gin.Context, reason string, streamStarted bool) {
	errType, message, noRetry := service.MarketAskReasonAnswer(reason)
	if noRetry && !streamStarted {
		c.Writer.Header().Del("Retry-After")
		c.Header("x-should-retry", "false")
	}
	if service.MarketAskReasonIsProductRefusal(reason) {
		// A confirmed product refusal, not a service failure (Ops business
		// limit; not counted by the public availability).
		service.MarkOpsUserLimit(c)
	}
	h.handleStreamingAwareError(c, http.StatusServiceUnavailable, errType, message, streamStarted)
}

// writeMarketAskTerminal answers a terminal refusal of an ask-tier final
// admission (nothing was sent): cap cleared → 403 MARKET_CAP_REQUIRED;
// key moved / inactive, market or free pricing off, unpriced model → the
// generic 503 with its reason.
func (h *GatewayHandler) writeMarketAskTerminal(c *gin.Context, err error, streamStarted bool) bool {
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
