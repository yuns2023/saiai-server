package admin

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// HostedApplicationHandler serves the admin review of hosting applications.
// Explicit DTOs only: never credentials or the proxy password.
type HostedApplicationHandler struct {
	service *service.HostedSelfOnboardService
}

func NewHostedApplicationHandler(s *service.HostedSelfOnboardService) *HostedApplicationHandler {
	return &HostedApplicationHandler{service: s}
}

func adminSubjectID(c *gin.Context) int64 {
	if subject, ok := middleware.GetAuthSubjectFromContext(c); ok {
		return subject.UserID
	}
	return 0
}

func parseHostedApplicationID(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.ErrorFrom(c, service.ErrSelfOnboardNotFound)
		return 0, false
	}
	return id, true
}

// List handles GET /api/v1/admin/hosted-applications?status=&page=&page_size=.
func (h *HostedApplicationHandler) List(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	page, pageSize := response.ParsePagination(c)
	// Same clamps as the repository, so the response echoes the page and
	// page size that were actually queried.
	pageSize = min(pageSize, service.HostedApplicationListMaxPageSize)
	page = min(page, service.HostedApplicationListMaxPage)
	items, total, err := h.service.ListAdmin(c.Request.Context(), strings.TrimSpace(c.Query("status")), page, pageSize)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	out := make([]dto.AdminHostedApplication, 0, len(items))
	for i := range items {
		out = append(out, dto.AdminHostedApplicationFromService(&items[i]))
	}
	response.Paginated(c, out, total, page, pageSize)
}

type hostedApproveRequest struct {
	ProxyMode                 string `json:"proxy_mode"`
	ProxyID                   int64  `json:"proxy_id"`
	Concurrency               *int   `json:"concurrency"`
	Priority                  *int   `json:"priority"`
	CarpoolDeviceLimit        *int   `json:"carpool_device_limit"`
	CarpoolAdmissionsPerCycle *int   `json:"carpool_admissions_per_cycle"`
	CarpoolIntervalHours      *int   `json:"carpool_interval_hours"`
	// MarketPlan (optional): the account's sharing plan; the approval then
	// creates its listing in 自用 state.
	MarketPlan string `json:"market_plan"`
}

// Approve handles POST /api/v1/admin/hosted-applications/:id/approve.
// Replaying an approved application returns the stored result.
func (h *HostedApplicationHandler) Approve(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	id, ok := parseHostedApplicationID(c)
	if !ok {
		return
	}
	var req hostedApproveRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorFrom(c, service.ErrSelfOnboardInvalidInput)
		return
	}
	result, err := h.service.Approve(c.Request.Context(), adminSubjectID(c), id, service.HostedApproveRequest{
		ProxyMode:                 strings.TrimSpace(req.ProxyMode),
		ProxyID:                   req.ProxyID,
		Concurrency:               req.Concurrency,
		Priority:                  req.Priority,
		CarpoolDeviceLimit:        req.CarpoolDeviceLimit,
		CarpoolAdmissionsPerCycle: req.CarpoolAdmissionsPerCycle,
		CarpoolIntervalHours:      req.CarpoolIntervalHours,
		MarketPlan:                req.MarketPlan,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, dto.AdminHostedApproveResult{
		Application: dto.AdminHostedApplicationFromService(result.Application),
		AccountID:   result.AccountID,
		GroupID:     result.GroupID,
	})
}

// parseAccountPlanKindBody reads {"kind": <kind|null>, "expected": <kind|null>}:
// expected is the value the administrator saw. Both keys must be present (a
// missing key is never read as "clear" or "was unlabelled"); null is explicit.
func parseAccountPlanKindBody(c *gin.Context) (kind, expected *string, ok bool) {
	var raw map[string]json.RawMessage
	if err := c.ShouldBindJSON(&raw); err != nil {
		return nil, nil, false
	}
	read := func(key string) (*string, bool) {
		v, present := raw[key]
		if !present {
			return nil, false
		}
		var out *string
		if err := json.Unmarshal(v, &out); err != nil {
			return nil, false
		}
		return out, true
	}
	kind, okKind := read("kind")
	expected, okExpected := read("expected")
	return kind, expected, okKind && okExpected
}

// AccountPlanKindResult is PUT /admin/accounts/:id/plan-kind (and the legacy
// /admin/accounts/:id/claude-plan-kind alias).
type AccountPlanKindResult struct {
	AccountID      int64   `json:"account_id"`
	HostedPlanKind *string `json:"hosted_plan_kind"`
	ClaudePlanKind *string `json:"claude_plan_kind"`
}

// SetAccountPlanKind handles PUT /api/v1/admin/accounts/:id/plan-kind (and
// /claude-plan-kind): the account's owner-declared kind (label only),
// conditioned on the value the administrator saw (409 ACCOUNT_PLAN_KIND_CONFLICT
// when it changed).
func (h *HostedApplicationHandler) SetAccountPlanKind(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	accountID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || accountID <= 0 {
		response.ErrorFrom(c, service.ErrAccountNotFound)
		return
	}
	kind, expected, ok := parseAccountPlanKindBody(c)
	if !ok {
		response.ErrorFrom(c, service.ErrSelfOnboardInvalidInput)
		return
	}
	res, err := h.service.SetAccountPlanKind(c.Request.Context(), adminSubjectID(c), accountID, expected, kind)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	out := AccountPlanKindResult{AccountID: accountID}
	if res != nil {
		out.HostedPlanKind = res.PlanKind
		if res.Platform == service.PlatformAnthropic {
			out.ClaudePlanKind = res.PlanKind
		}
	}
	response.Success(c, out)
}

type hostedRejectRequest struct {
	Reason string `json:"reason"`
}

// Reject handles POST /api/v1/admin/hosted-applications/:id/reject.
func (h *HostedApplicationHandler) Reject(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	id, ok := parseHostedApplicationID(c)
	if !ok {
		return
	}
	var req hostedRejectRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorFrom(c, service.ErrSelfOnboardInvalidInput)
		return
	}
	app, err := h.service.Reject(c.Request.Context(), adminSubjectID(c), id, req.Reason)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, dto.AdminHostedApplicationFromService(app))
}
