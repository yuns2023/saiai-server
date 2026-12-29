package admin

import (
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// UsageRefusalAuditHandler serves decrypted refusal audit excerpts. Every
// request requires a personal administrator JWT; shared admin API keys are
// rejected.
type UsageRefusalAuditHandler struct {
	auditService *service.UsageRefusalAuditService
}

func NewUsageRefusalAuditHandler(auditService *service.UsageRefusalAuditService) *UsageRefusalAuditHandler {
	return &UsageRefusalAuditHandler{auditService: auditService}
}

// View GET /api/v1/admin/usage/:id/refusal-audit
func (h *UsageRefusalAuditHandler) View(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("Pragma", "no-cache")
	actor, ok := moderationEvidenceActor(c)
	if !ok {
		return
	}
	usageLogID, err := strconv.ParseInt(strings.TrimSpace(c.Param("id")), 10, 64)
	if err != nil || usageLogID <= 0 {
		response.BadRequest(c, "Invalid usage log id")
		return
	}
	view, err := h.auditService.View(c.Request.Context(), usageLogID, actor)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, view)
}
