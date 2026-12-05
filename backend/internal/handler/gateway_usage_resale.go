package handler

import (
	"context"
	"net/http"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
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

// errResaleViewNotAvailable is the message of the 400 returned when a resale
// key requests the analytics view or the records view with group_id/billing_type.
const errResaleViewNotAvailable = "NOT_AVAILABLE_FOR_RESALE_KEY"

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
func (h *GatewayHandler) resaleUsage(c *gin.Context, apiKey *service.APIKey, subject middleware2.AuthSubject) {
	if h.usageService == nil {
		h.errorResponse(c, http.StatusServiceUnavailable, "api_error", "usage data is unavailable")
		return
	}
	views := c.Request.URL.Query()["view"]
	if len(views) > 1 {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "parameter view must not be repeated")
		return
	}
	view := ""
	if len(views) == 1 {
		view = views[0]
	}
	switch view {
	case "":
		h.resaleUsageDefault(c, apiKey, subject)
	case usageViewRecords:
		h.usageRecordsView(c, apiKey, subject, true)
	case usageViewAnalytics:
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", errResaleViewNotAvailable)
	default:
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "invalid view, use records")
	}
}

// resaleUsageDefault builds the buyer default view: key limits in buyer dollars,
// buyer-facing today/total/range summaries, per-model buyer stats and recent
// buyer rows. The owner's balance, billing mode and plan are never attached.
func (h *GatewayHandler) resaleUsageDefault(c *gin.Context, apiKey *service.APIKey, subject middleware2.AuthSubject) {
	ctx := c.Request.Context()
	startTime, endTime := h.parseUsageDateRange(c)

	usage, err := h.usageService.GetAPIKeyResaleUsage(ctx, apiKey.ID, startTime, endTime)
	if err != nil {
		h.errorResponse(c, http.StatusInternalServerError, "api_error", "failed to query usage")
		return
	}

	keyLimits := gin.H{"configured": apiKey.Quota > 0 || apiKey.HasRateLimits()}
	resp := gin.H{
		"usage_view": "resale",
		"isValid": apiKey.Status == service.StatusAPIKeyActive ||
			apiKey.Status == service.StatusAPIKeyQuotaExhausted ||
			apiKey.Status == service.StatusAPIKeyExpired,
		"status":     usageAPIKeyStatus(apiKey),
		"unit":       "USD",
		"key_limits": keyLimits,
	}

	// Key limits are already stored in buyer dollars (the key counters
	// increment by buyer_cost), so they are shown as-is.
	if apiKey.Quota > 0 {
		remaining := apiKey.GetQuotaRemaining()
		total := gin.H{
			"limit":     apiKey.Quota,
			"used":      apiKey.QuotaUsed,
			"remaining": remaining,
		}
		keyLimits["total"] = total
		resp["quota"] = total // compatibility alias
		resp["remaining"] = remaining
	}
	if windows := h.resaleWindows(ctx, apiKey); len(windows) > 0 {
		keyLimits["windows"] = windows
	}

	if apiKey.ExpiresAt != nil {
		resp["expires_at"] = apiKey.ExpiresAt
		resp["days_until_expiry"] = apiKey.GetDaysUntilExpiry()
	}

	resp["usage"] = gin.H{
		"today": resaleSummaryGin(usage.Today),
		"total": resaleSummaryGin(usage.Total),
		"range": resaleSummaryGin(usage.Range),
	}
	resp["model_stats"] = resaleModelStatsGin(usage.ModelStats)
	if recent := h.resaleRecentUsage(ctx, c, apiKey.ID, startTime, endTime); recent != nil {
		resp["recent_usage"] = recent
	}

	c.JSON(http.StatusOK, resp)
}

// resaleWindows builds the buyer-facing rate-limit windows (buyer dollars). It
// mirrors the quota_limited windows but is emitted only under key_limits.
func (h *GatewayHandler) resaleWindows(ctx context.Context, apiKey *service.APIKey) []gin.H {
	if !apiKey.HasRateLimits() || h.apiKeyService == nil {
		return nil
	}
	data, err := h.apiKeyService.GetRateLimitData(ctx, apiKey.ID)
	if err != nil || data == nil {
		return nil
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
	add("5h", apiKey.RateLimit5h, data.EffectiveUsage5h(), data.Window5hStart, service.RateLimitWindow5h)
	add("1d", apiKey.RateLimit1d, data.EffectiveUsage1d(), data.Window1dStart, service.RateLimitWindow1d)
	add("7d", apiKey.RateLimit7d, data.EffectiveUsage7d(), data.Window7dStart, service.RateLimitWindow7d)
	return windows
}

// resaleRecentUsage lists the buyer rows of the default view (resale rows only,
// buyer_cost as actual_cost).
func (h *GatewayHandler) resaleRecentUsage(ctx context.Context, c *gin.Context, apiKeyID int64, startTime, endTime time.Time) gin.H {
	page := positiveIntQuery(c, "records_page", 1, 1_000_000)
	pageSize := positiveIntQuery(c, "records_page_size", 10, 50)
	logs, result, err := h.usageService.ListWithFilters(ctx, pagination.PaginationParams{Page: page, PageSize: pageSize}, usagestats.UsageLogFilters{
		APIKeyID:   apiKeyID,
		StartTime:  &startTime,
		EndTime:    &endTime,
		ExactTotal: true,
		ResaleOnly: true,
	})
	if err != nil || result == nil {
		return nil
	}
	return gin.H{
		"records": resaleBuyerRecords(logs),
		"pagination": gin.H{
			"total":     result.Total,
			"page":      result.Page,
			"page_size": result.PageSize,
			"pages":     result.Pages,
		},
	}
}
