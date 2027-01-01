package handler

import (
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

// StatusHandler serves the public status page GET /api/v1/status and its
// availability section GET /api/v1/status/availability (no auth; query
// parameters are ignored).
type StatusHandler struct {
	status       *service.StatusPageService
	availability *service.StatusAvailabilityService
}

func NewStatusHandler(status *service.StatusPageService, availability *service.StatusAvailabilityService) *StatusHandler {
	return &StatusHandler{status: status, availability: availability}
}

// StatusResponse is the contract of GET /api/v1/status: public tier names
// and states only (no counts, reasons, owner prices, reset times or account
// ids). A tier's price_steps are 最高价 caps from the tier's configuration
// (never owners' prices) with a state each; the field is absent when there
// is no ladder (maintenance, an older server, a tier without a valid range).
type StatusResponse struct {
	GeneratedAt string            `json:"generated_at"`
	Maintenance StatusMaintenance `json:"maintenance"`
	Notice      *StatusNoticeView `json:"notice"`
	Tiers       []StatusTierView  `json:"tiers"`
}

type StatusMaintenance struct {
	Active  bool   `json:"active"`
	Message string `json:"message"`
}

type StatusNoticeView struct {
	Text     string  `json:"text"`
	StartsAt *string `json:"starts_at"`
	EndsAt   *string `json:"ends_at"`
}

type StatusTierView struct {
	ID         int64                 `json:"id"`
	Platform   string                `json:"platform"`
	Name       string                `json:"name"`
	State      string                `json:"state"`
	PriceSteps []StatusPriceStepView `json:"price_steps,omitempty"`
}

// StatusPriceStepView is one ladder step: a cap ("0.1500", 4 decimals) and
// ample | tight | none | unknown.
type StatusPriceStepView struct {
	MaxRate string `json:"max_rate"`
	State   string `json:"state"`
}

func statusPriceSteps(in []service.StatusPriceStep) []StatusPriceStepView {
	if len(in) == 0 {
		return nil
	}
	out := make([]StatusPriceStepView, 0, len(in))
	for _, s := range in {
		out = append(out, StatusPriceStepView{MaxRate: s.MaxRate.StringFixed(4), State: s.State})
	}
	return out
}

func statusTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}

func statusTimePtr(t *time.Time) *string {
	if t == nil {
		return nil
	}
	v := statusTime(*t)
	return &v
}

// Get GET /api/v1/status
func (h *StatusHandler) Get(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	page, err := h.status.Get(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	out := StatusResponse{
		GeneratedAt: statusTime(page.GeneratedAt),
		Maintenance: StatusMaintenance{Active: page.Maintenance.Enabled},
		Tiers:       make([]StatusTierView, 0, len(page.Tiers)),
	}
	if page.Maintenance.Enabled {
		out.Maintenance.Message = page.Maintenance.Message
	}
	if page.Notice != nil {
		out.Notice = &StatusNoticeView{
			Text:     page.Notice.Text,
			StartsAt: statusTimePtr(page.Notice.StartsAt),
			EndsAt:   statusTimePtr(page.Notice.EndsAt),
		}
	}
	for _, t := range page.Tiers {
		platform := t.Platform
		if platform == "" {
			platform = service.PlatformAnthropic
		}
		out.Tiers = append(out.Tiers, StatusTierView{ID: t.ID, Platform: platform, Name: t.Name, State: t.State, PriceSteps: statusPriceSteps(t.PriceSteps)})
	}
	response.Success(c, out)
}

// StatusAvailabilityResponse is the contract of GET
// /api/v1/status/availability: per public tier, 24 hourly and 30 daily UTC
// buckets, oldest first. Numbers are null unless the bucket is closed and
// colored. No counts, device, user or key identifiers.
type StatusAvailabilityResponse struct {
	GeneratedAt   string                       `json:"generated_at"`
	CoverageStart *string                      `json:"coverage_start"`
	Tiers         []StatusAvailabilityTierView `json:"tiers"`
}

type StatusAvailabilityTierView struct {
	ID       int64                          `json:"id"`
	Platform string                         `json:"platform"`
	Name     string                         `json:"name"`
	Hours    []StatusAvailabilityBucketView `json:"hours"`
	Days     []StatusAvailabilityBucketView `json:"days"`
}

type StatusAvailabilityBucketView struct {
	Start        string   `json:"start"`
	Partial      bool     `json:"partial"`
	State        string   `json:"state"`
	SuccessPct   *float64 `json:"success_pct"`
	CapacityPct  *float64 `json:"capacity_pct"`
	ErrorPct     *float64 `json:"error_pct"`
	LatencyP50Ms *int64   `json:"latency_p50_ms"`
	LatencyP95Ms *int64   `json:"latency_p95_ms"`
}

func statusAvailabilityBuckets(in []service.StatusAvailabilityBucket) []StatusAvailabilityBucketView {
	out := make([]StatusAvailabilityBucketView, 0, len(in))
	for _, b := range in {
		out = append(out, StatusAvailabilityBucketView{
			Start: statusTime(b.Start), Partial: b.Partial, State: b.State,
			SuccessPct: b.SuccessPct, CapacityPct: b.CapacityPct, ErrorPct: b.ErrorPct,
			LatencyP50Ms: b.LatencyP50Ms, LatencyP95Ms: b.LatencyP95Ms,
		})
	}
	return out
}

// Availability GET /api/v1/status/availability (404 unless both
// status_page_enabled and status_availability_enabled are on).
func (h *StatusHandler) Availability(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if h.availability == nil {
		response.ErrorFrom(c, service.ErrStatusPageDisabled)
		return
	}
	a, err := h.availability.Get(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	out := StatusAvailabilityResponse{
		GeneratedAt:   statusTime(a.GeneratedAt),
		CoverageStart: statusTimePtr(a.CoverageStart),
		Tiers:         make([]StatusAvailabilityTierView, 0, len(a.Tiers)),
	}
	for _, t := range a.Tiers {
		platform := t.Platform
		if platform == "" {
			platform = service.PlatformAnthropic
		}
		out.Tiers = append(out.Tiers, StatusAvailabilityTierView{
			ID: t.ID, Platform: platform, Name: t.Name,
			Hours: statusAvailabilityBuckets(t.Hours),
			Days:  statusAvailabilityBuckets(t.Days),
		})
	}
	response.Success(c, out)
}
