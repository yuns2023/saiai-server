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

// antigravitySwitchesResponse: stored is what the settings rows say (absent =
// false); effective applies the dependencies (every switch needs
// platform_enabled, gateway_enabled also needs scheduling_enabled).
type antigravitySwitchesResponse struct {
	Stored    service.AntigravitySwitches `json:"stored"`
	Effective service.AntigravitySwitches `json:"effective"`
}

const antigravitySwitchesBodyLimit = 4096

func (h *SettingHandler) SetAntigravitySwitchService(s *service.AntigravitySwitchService) {
	h.antigravitySwitches = s
}

// GetAntigravitySwitches reads the switches from the database. A failed read
// returns 500 and does not change the running switches.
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

// parseAntigravitySwitchesUpdate accepts exactly one JSON object whose keys
// are among the four switch names (exact spelling, no duplicates) and whose
// values are the literals true or false. Anything else (null, empty object,
// duplicate or escaped duplicate keys, other types, unknown or case-variant
// keys, trailing data) is refused.
func parseAntigravitySwitchesUpdate(raw []byte) (service.AntigravitySwitchesUpdate, bool) {
	var out service.AntigravitySwitchesUpdate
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

// UpdateAntigravitySwitches writes the switches present in the body and
// returns the stored state read back after the write.
func (h *SettingHandler) UpdateAntigravitySwitches(c *gin.Context) {
	if h.antigravitySwitches == nil {
		response.InternalError(c, "Antigravity switches unavailable")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, antigravitySwitchesBodyLimit+1))
	if err != nil || len(raw) > antigravitySwitchesBodyLimit {
		response.BadRequest(c, "Invalid antigravity switches")
		return
	}
	in, ok := parseAntigravitySwitchesUpdate(raw)
	if !ok {
		response.BadRequest(c, "Invalid antigravity switches: send a JSON object of platform_enabled / user_visible_enabled / scheduling_enabled / gateway_enabled set to true or false")
		return
	}
	ctx := c.Request.Context()
	before, beforeErr, sw, err := h.antigravitySwitches.UpdateWithBefore(ctx, in)

	subject, _ := middleware.GetAuthSubjectFromContext(c)
	role, _ := middleware.GetUserRoleFromContext(c)
	beforeText := "unknown"
	if beforeErr == nil {
		beforeText = formatAntigravitySwitches(before)
	}
	requested := formatAntigravitySwitchesUpdate(in)
	now := time.Now().UTC().Format(time.RFC3339)
	switch {
	case errors.Is(err, service.ErrAntigravitySwitchWriteFailed):
		log.Printf("AUDIT: antigravity switches update failed at=%s user_id=%d role=%s before=%s requested=%s outcome=unknown",
			now, subject.UserID, role, beforeText, requested)
		response.InternalError(c, "Antigravity switches: save failed, the stored state is unknown; reload to see it")
		return
	case errors.Is(err, service.ErrAntigravitySwitchReloadFailed):
		log.Printf("AUDIT: antigravity switches updated at=%s user_id=%d role=%s before=%s requested=%s after=unknown (reload failed; this replica runs all off until the next refresh)",
			now, subject.UserID, role, beforeText, requested)
		response.InternalError(c, "Antigravity switches saved, but reading them back failed; this replica runs with all switches off until its next refresh (within 10 s). Reload to see the stored state")
		return
	case err != nil:
		response.InternalError(c, "Antigravity switches update failed")
		return
	}
	log.Printf("AUDIT: antigravity switches updated at=%s user_id=%d role=%s before=%s requested=%s after=%s",
		now, subject.UserID, role, beforeText, requested, formatAntigravitySwitches(sw))
	response.Success(c, antigravitySwitchesResponse{Stored: sw, Effective: sw.Effective()})
}

func formatAntigravitySwitches(sw service.AntigravitySwitches) string {
	b, _ := json.Marshal(sw)
	return string(b)
}

func formatAntigravitySwitchesUpdate(in service.AntigravitySwitchesUpdate) string {
	b, _ := json.Marshal(in)
	return string(b)
}
