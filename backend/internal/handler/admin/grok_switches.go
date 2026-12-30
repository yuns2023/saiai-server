package admin

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type grokSwitchesResponse struct {
	Stored    service.GrokSwitches `json:"stored"`
	Effective service.GrokSwitches `json:"effective"`
}

const grokSwitchesBodyLimit = 4096

func (h *SettingHandler) SetGrokSwitchService(s *service.GrokSwitchService) {
	h.grokSwitches = s
}

// GetGrokSwitches reads the Grok switches from the database. A failed read
// returns 500 and does not change the running switches.
func (h *SettingHandler) GetGrokSwitches(c *gin.Context) {
	if h.grokSwitches == nil {
		response.InternalError(c, "Grok switches unavailable")
		return
	}
	sw, err := h.grokSwitches.Get(c.Request.Context())
	if err != nil {
		response.InternalError(c, "Grok switches unavailable")
		return
	}
	response.Success(c, grokSwitchesResponse{Stored: sw, Effective: sw.Effective()})
}

// parseGrokSwitchesUpdate accepts exactly one JSON object whose keys are among
// the four switch names (exact spelling, no duplicates) and whose values are
// the literals true or false.
func parseGrokSwitchesUpdate(raw []byte) (service.GrokSwitchesUpdate, bool) {
	var out service.GrokSwitchesUpdate
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil {
		return out, false
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		return out, false
	}
	targets := map[string]**bool{
		"platform_enabled":     &out.PlatformEnabled,
		"user_visible_enabled": &out.UserVisibleEnabled,
		"scheduling_enabled":   &out.SchedulingEnabled,
		"gateway_enabled":      &out.GatewayEnabled,
	}
	seen := make(map[string]struct{}, len(targets))
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return out, false
		}
		name, ok := keyTok.(string)
		if !ok {
			return out, false
		}
		target, ok := targets[name]
		if !ok {
			return out, false
		}
		if _, dup := seen[name]; dup {
			return out, false
		}
		seen[name] = struct{}{}

		valTok, err := dec.Token()
		if err != nil {
			return out, false
		}
		v, ok := valTok.(bool)
		if !ok {
			return out, false
		}
		*target = &v
	}
	if len(seen) == 0 {
		return out, false
	}
	endTok, err := dec.Token()
	if err != nil {
		return out, false
	}
	if endDelim, ok := endTok.(json.Delim); !ok || endDelim != '}' {
		return out, false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return out, false
	}
	return out, true
}

// UpdateGrokSwitches writes the switches present in the body and returns the
// stored state read back after the write.
func (h *SettingHandler) UpdateGrokSwitches(c *gin.Context) {
	if h.grokSwitches == nil {
		response.InternalError(c, "Grok switches unavailable")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, grokSwitchesBodyLimit+1))
	if err != nil || len(raw) > grokSwitchesBodyLimit {
		response.BadRequest(c, "Invalid grok switches")
		return
	}
	in, ok := parseGrokSwitchesUpdate(raw)
	if !ok {
		response.BadRequest(c, "Invalid grok switches: send a JSON object of platform_enabled / user_visible_enabled / scheduling_enabled / gateway_enabled set to true or false")
		return
	}
	ctx := c.Request.Context()
	before, beforeErr, sw, err := h.grokSwitches.UpdateWithBefore(ctx, in)

	subject, _ := middleware.GetAuthSubjectFromContext(c)
	role, _ := middleware.GetUserRoleFromContext(c)
	beforeText := "unknown"
	if beforeErr == nil {
		beforeText = formatGrokSwitches(before)
	}
	requested := formatGrokSwitchesUpdate(in)
	now := time.Now().UTC().Format(time.RFC3339)
	switch {
	case errors.Is(err, service.ErrGrokSwitchWriteFailed):
		log.Printf("AUDIT: grok switches update failed at=%s user_id=%d role=%s before=%s requested=%s outcome=unknown",
			now, subject.UserID, role, beforeText, requested)
		response.InternalError(c, "Grok switches: save failed, the stored state is unknown; reload to see it")
		return
	case errors.Is(err, service.ErrGrokSwitchReloadFailed):
		log.Printf("AUDIT: grok switches updated at=%s user_id=%d role=%s before=%s requested=%s after=unknown (reload failed; this replica runs all off until the next refresh)",
			now, subject.UserID, role, beforeText, requested)
		response.InternalError(c, "Grok switches saved, but reading them back failed; this replica runs with all switches off until its next refresh (within 10 s). Reload to see the stored state")
		return
	case err != nil:
		response.InternalError(c, "Grok switches update failed")
		return
	}
	log.Printf("AUDIT: grok switches updated at=%s user_id=%d role=%s before=%s requested=%s after=%s",
		now, subject.UserID, role, beforeText, requested, formatGrokSwitches(sw))
	response.Success(c, grokSwitchesResponse{Stored: sw, Effective: sw.Effective()})
}

func formatGrokSwitches(sw service.GrokSwitches) string {
	b, _ := json.Marshal(sw)
	return string(b)
}

func formatGrokSwitchesUpdate(in service.GrokSwitchesUpdate) string {
	b, _ := json.Marshal(in)
	return string(b)
}
