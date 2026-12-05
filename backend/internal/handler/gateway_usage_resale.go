package handler

import (
	"context"
	"net/http"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

// Per-key resale: the holder of a resale key (the buyer) sees only buyer-facing
// amounts (usage_logs.buyer_cost). The owner's cost, wallet balance, billing
// mode, hosting fee, subscription and the resale rate itself are never exposed.
// Every resale response goes through the builders below, which emit an explicit
// field whitelist; attachUsageBillingDetails (balance / planName / billing) is
// never called.

// resaleViewNotAvailableCode is the machine code (error.code) of the 400
// returned when a resale key requests the analytics view, or the records view
// with group_id/billing_type. resaleViewNotAvailableMsg is its human message.
const (
	resaleViewNotAvailableCode = "NOT_AVAILABLE_FOR_RESALE_KEY"
	resaleViewNotAvailableMsg  = "this view is not available for a resale key"
)

// resaleBuyerRecord is the one shared buyer row mapper used by both the default
// recent_usage list and the records view. actual_cost is buyer_cost (null when
// the buyer amount was unavailable); no owner cost, rate multiplier or market
// pricing mode is ever included.
type resaleBuyerRecord struct {
	CreatedAt           time.Time `json:"created_at"`
	Model               string    `json:"model"`
	InputTokens         int       `json:"input_tokens"`
	OutputTokens        int       `json:"output_tokens"`
	CacheCreationTokens int       `json:"cache_creation_tokens"`
	CacheReadTokens     int       `json:"cache_read_tokens"`
	TotalTokens         int       `json:"total_tokens"`
	ActualCost          *float64  `json:"actual_cost"`
	RequestType         string    `json:"request_type"`
	DurationMs          *int      `json:"duration_ms,omitempty"`
}

func resaleBuyerRecords(logs []service.UsageLog) []resaleBuyerRecord {
	out := make([]resaleBuyerRecord, 0, len(logs))
	for i := range logs {
		l := &logs[i]
		out = append(out, resaleBuyerRecord{
			CreatedAt:           l.CreatedAt,
			Model:               l.Model,
			InputTokens:         l.InputTokens,
			OutputTokens:        l.OutputTokens,
			CacheCreationTokens: l.CacheCreationTokens,
			CacheReadTokens:     l.CacheReadTokens,
			TotalTokens:         l.TotalTokens(),
			ActualCost:          l.BuyerCost,
			RequestType:         l.EffectiveRequestType().String(),
			DurationMs:          l.DurationMs,
		})
	}
	return out
}

func resaleSummaryGin(s usagestats.ResaleBuyerSummary) gin.H {
	return gin.H{
		"requests":              s.Requests,
		"input_tokens":          s.InputTokens,
		"output_tokens":         s.OutputTokens,
		"cache_creation_tokens": s.CacheCreationTokens,
		"cache_read_tokens":     s.CacheReadTokens,
		"total_tokens":          s.TotalTokens,
		"actual_cost":           s.ActualCost,
		"partial":               s.Partial,
	}
}

func resaleModelStatsGin(stats []usagestats.ResaleBuyerModelStat) []gin.H {
	out := make([]gin.H, 0, len(stats))
	for _, m := range stats {
		out = append(out, gin.H{
			"model":                 m.Model,
			"requests":              m.Requests,
			"input_tokens":          m.InputTokens,
			"output_tokens":         m.OutputTokens,
			"cache_creation_tokens": m.CacheCreationTokens,
			"cache_read_tokens":     m.CacheReadTokens,
			"total_tokens":          m.TotalTokens,
			"actual_cost":           m.ActualCost,
		})
	}
	return out
}

// resaleUsage dispatches the resale key's /v1/usage by view. Analytics is not
// available; records is served with the buyer whitelist; no view returns the
// buyer default view.
func (h *GatewayHandler) resaleUsage(c *gin.Context, apiKey *service.APIKey, subject middleware2.AuthSubject, view *usagestats.APIKeyAuthoritativeUsage) {
	if h.usageService == nil {
		h.errorResponse(c, http.StatusServiceUnavailable, "api_error", "usage data is unavailable")
		return
	}
	views := c.Request.URL.Query()["view"]
	if len(views) > 1 {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "parameter view must not be repeated")
		return
	}
	v := ""
	if len(views) == 1 {
		v = views[0]
	}
	switch v {
	case "":
		h.resaleUsageDefault(c, apiKey, subject, view)
	case usageViewRecords:
		h.usageRecordsView(c, apiKey, subject, true)
	case usageViewAnalytics:
		h.errorResponseCode(c, http.StatusBadRequest, "invalid_request_error", resaleViewNotAvailableCode, resaleViewNotAvailableMsg)
	default:
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "invalid view, use records")
	}
}

// resaleUsageDefault builds the buyer default view: key limits in buyer dollars,
// buyer-facing today/total/range summaries, per-model buyer stats and recent
// buyer rows. The owner's balance, billing mode and plan are never attached.
func (h *GatewayHandler) resaleUsageDefault(c *gin.Context, apiKey *service.APIKey, subject middleware2.AuthSubject, view *usagestats.APIKeyAuthoritativeUsage) {
	ctx := c.Request.Context()
	startTime, endTime := h.parseUsageDateRange(c)

	usage, err := h.usageService.GetAPIKeyResaleUsage(ctx, apiKey.ID, startTime, endTime)
	if err != nil {
		h.errorResponse(c, http.StatusInternalServerError, "api_error", "failed to query usage")
		return
	}

	hasRateLimit := view.RateLimit5h > 0 || view.RateLimit1d > 0 || view.RateLimit7d > 0
	keyLimits := gin.H{"configured": view.Quota > 0 || hasRateLimit}
	// status, isValid, expiry and the limits all come from the same
	// authoritative row (not the auth snapshot), so they never disagree.
	// isValid mirrors the owner path (usageQuotaLimited): it is based on the
	// stored status, so a non-active admin status (e.g. disabled) is invalid
	// even when the key is also expired or over quota.
	resp := gin.H{
		"usage_view": "resale",
		"isValid": view.Status == service.StatusAPIKeyActive ||
			view.Status == service.StatusAPIKeyQuotaExhausted ||
			view.Status == service.StatusAPIKeyExpired,
		"status":     resaleStatus(view),
		"unit":       "USD",
		"key_limits": keyLimits,
	}

	// Key limits come from the authoritative DB read and are already in buyer
	// dollars (the key counters increment by buyer_cost).
	if view.Quota > 0 {
		remaining := view.Quota - view.QuotaUsed
		if remaining < 0 {
			remaining = 0
		}
		total := gin.H{
			"limit":     view.Quota,
			"used":      view.QuotaUsed,
			"remaining": remaining,
		}
		keyLimits["total"] = total
		resp["quota"] = total // compatibility alias
		resp["remaining"] = remaining
	}
	windows, ok := h.resaleWindows(ctx, apiKey.ID, view)
	if !ok {
		// A failed window read must not silently drop part of the response.
		h.errorResponse(c, http.StatusServiceUnavailable, "api_error", "usage data is unavailable")
		return
	}
	if len(windows) > 0 {
		keyLimits["windows"] = windows
	}

	// expires_at / days_until_expiry are always present (null when unset) so the
	// buyer UI never confuses "no expiry" with a missing field.
	if view.ExpiresAt != nil {
		resp["expires_at"] = view.ExpiresAt
		resp["days_until_expiry"] = daysUntil(*view.ExpiresAt)
	} else {
		resp["expires_at"] = nil
		resp["days_until_expiry"] = nil
	}

	resp["usage"] = gin.H{
		"today": resaleSummaryGin(usage.Today),
		"total": resaleSummaryGin(usage.Total),
		"range": resaleSummaryGin(usage.Range),
	}
	resp["model_stats"] = resaleModelStatsGin(usage.ModelStats)
	recent, ok := h.resaleRecentUsage(ctx, c, apiKey.ID, startTime, endTime)
	if !ok {
		h.errorResponse(c, http.StatusServiceUnavailable, "api_error", "usage data is unavailable")
		return
	}
	resp["recent_usage"] = recent

	c.JSON(http.StatusOK, resp)
}

// resaleStatus derives the buyer-facing key status from the authoritative row.
// A non-active admin status (e.g. disabled, inactive) takes precedence and is
// shown as-is; otherwise expiry, then quota (in buyer dollars), then the stored
// status, matching the owner path's usageAPIKeyStatus for active keys.
func resaleStatus(view *usagestats.APIKeyAuthoritativeUsage) string {
	switch view.Status {
	case service.StatusAPIKeyActive, service.StatusAPIKeyQuotaExhausted, service.StatusAPIKeyExpired:
		// fall through to the time/quota-derived status below
	default:
		return view.Status
	}
	if view.ExpiresAt != nil && time.Now().After(*view.ExpiresAt) {
		return service.StatusAPIKeyExpired
	}
	if view.Quota > 0 && view.QuotaUsed >= view.Quota {
		return service.StatusAPIKeyQuotaExhausted
	}
	return view.Status
}

// daysUntil returns whole days until t (never negative), matching the owner
// view's days_until_expiry.
func daysUntil(t time.Time) int {
	d := int(time.Until(t).Hours() / 24)
	if d < 0 {
		return 0
	}
	return d
}

// resaleWindows builds the buyer-facing rate-limit windows (buyer dollars). The
// limits come from the authoritative DB read; the window usage/start come from
// the rate-limit store. ok=false means the usage read failed (the caller 503s
// rather than drop part of the response).
func (h *GatewayHandler) resaleWindows(ctx context.Context, apiKeyID int64, view *usagestats.APIKeyAuthoritativeUsage) ([]gin.H, bool) {
	if view.RateLimit5h <= 0 && view.RateLimit1d <= 0 && view.RateLimit7d <= 0 {
		return nil, true
	}
	if h.apiKeyService == nil {
		return nil, false
	}
	data, err := h.apiKeyService.GetRateLimitData(ctx, apiKeyID)
	if err != nil || data == nil {
		return nil, false
	}
	var windows []gin.H
	add := func(window string, limit, used float64, start *time.Time, dur time.Duration) {
		if limit <= 0 {
			return
		}
		entry := gin.H{
			"window":       window,
			"limit":        limit,
			"used":         used,
			"remaining":    max(0, limit-used),
			"window_start": start,
		}
		if start != nil && !service.IsWindowExpired(start, dur) {
			entry["reset_at"] = start.Add(dur)
		}
		windows = append(windows, entry)
	}
	add("5h", view.RateLimit5h, data.EffectiveUsage5h(), data.Window5hStart, service.RateLimitWindow5h)
	add("1d", view.RateLimit1d, data.EffectiveUsage1d(), data.Window1dStart, service.RateLimitWindow1d)
	add("7d", view.RateLimit7d, data.EffectiveUsage7d(), data.Window7dStart, service.RateLimitWindow7d)
	return windows, true
}

// resaleRecentUsage lists the buyer rows of the default view (resale rows only,
// buyer_cost as actual_cost) through the dedicated resale query. ok=false means
// the read failed (the caller 503s).
func (h *GatewayHandler) resaleRecentUsage(ctx context.Context, c *gin.Context, apiKeyID int64, startTime, endTime time.Time) (gin.H, bool) {
	page := positiveIntQuery(c, "records_page", 1, 1_000_000)
	pageSize := positiveIntQuery(c, "records_page_size", 10, 50)
	logs, total, err := h.usageService.ListAPIKeyResaleRecords(ctx, apiKeyID, startTime, endTime, pageSize, (page-1)*pageSize)
	if err != nil {
		return nil, false
	}
	pages := int((total + int64(pageSize) - 1) / int64(pageSize))
	return gin.H{
		"records": resaleBuyerRecords(logs),
		"pagination": gin.H{
			"total":     total,
			"page":      page,
			"page_size": pageSize,
			"pages":     pages,
		},
	}, true
}
