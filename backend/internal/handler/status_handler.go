package handler

import (
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

// StatusHandler serves the public status page GET /api/v1/status (no auth;
// query parameters are ignored).
type StatusHandler struct {
	status *service.StatusPageService
}

func NewStatusHandler(status *service.StatusPageService) *StatusHandler {
	return &StatusHandler{status: status}
}

// StatusResponse is the contract of GET /api/v1/status: public tier names
// and states only (no counts, reasons, prices, reset times or account ids).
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
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	State string `json:"state"`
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
		out.Tiers = append(out.Tiers, StatusTierView{ID: t.ID, Name: t.Name, State: t.State})
	}
	response.Success(c, out)
}
