package admin

import (
	"bytes"
	"encoding/json"
	"io"
	"log"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// antigravitySwitchesResponse: stored is what the settings rows say (absent =
// false); effective applies the dependencies (every switch needs
// platform_enabled, gateway_enabled also needs scheduling_enabled).
type antigravitySwitchesResponse struct {
	Stored    service.AntigravitySwitches `json:"stored"`
	Effective service.AntigravitySwitches `json:"effective"`
}

func (h *SettingHandler) SetAntigravitySwitchService(s *service.AntigravitySwitchService) {
	h.antigravitySwitches = s
}

// GetAntigravitySwitches reads the switches from the database.
func (h *SettingHandler) GetAntigravitySwitches(c *gin.Context) {
	if h.antigravitySwitches == nil {
		response.InternalError(c, "Antigravity switches unavailable")
		return
	}
	sw, err := h.antigravitySwitches.Get(c.Request.Context())
	if err != nil {
		response.InternalError(c, "Antigravity switches unavailable")
		return
	}
	response.Success(c, antigravitySwitchesResponse{Stored: sw, Effective: sw.Effective()})
}

// UpdateAntigravitySwitches writes the switches present in the body (JSON
// booleans only; unknown fields are rejected) and returns the stored state.
func (h *SettingHandler) UpdateAntigravitySwitches(c *gin.Context) {
	if h.antigravitySwitches == nil {
		response.InternalError(c, "Antigravity switches unavailable")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, 4097))
	if err != nil || len(raw) > 4096 {
		response.BadRequest(c, "Invalid antigravity switches")
		return
	}
	var in service.AntigravitySwitchesUpdate
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil || dec.More() {
		response.BadRequest(c, "Invalid antigravity switches")
		return
	}
	before, beforeErr := h.antigravitySwitches.Get(c.Request.Context())
	sw, err := h.antigravitySwitches.Update(c.Request.Context(), in)
	if err != nil {
		response.InternalError(c, "Antigravity switches update failed; reload to see the stored state")
		return
	}
	subject, _ := middleware.GetAuthSubjectFromContext(c)
	role, _ := middleware.GetUserRoleFromContext(c)
	if beforeErr != nil {
		log.Printf("AUDIT: antigravity switches updated at=%s user_id=%d role=%s before=unknown after=%+v",
			time.Now().UTC().Format(time.RFC3339), subject.UserID, role, sw)
	} else {
		log.Printf("AUDIT: antigravity switches updated at=%s user_id=%d role=%s before=%+v after=%+v",
			time.Now().UTC().Format(time.RFC3339), subject.UserID, role, before, sw)
	}
	response.Success(c, antigravitySwitchesResponse{Stored: sw, Effective: sw.Effective()})
}
