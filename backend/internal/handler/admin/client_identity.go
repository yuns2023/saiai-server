package admin

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	"github.com/Wei-Shaw/sub2api/internal/pkg/grok"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

const clientIdentityBodyLimit = 4096

// GetAntigravityClientIdentity reads the stored Antigravity outbound
// User-Agent normalization policy from the database.
func (h *SettingHandler) GetAntigravityClientIdentity(c *gin.Context) {
	if h.antigravitySwitches == nil {
		response.InternalError(c, "Antigravity client identity unavailable")
		return
	}
	id, err := h.antigravitySwitches.GetClientIdentity(c.Request.Context())
	if err != nil {
		response.InternalError(c, "Antigravity client identity unavailable")
		return
	}
	response.Success(c, id)
}

func parseAntigravityClientIdentityUpdate(raw []byte) (service.AntigravityClientIdentityUpdate, bool) {
	var out service.AntigravityClientIdentityUpdate
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil {
		return out, false
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return out, false
	}
	seen := make(map[string]struct{}, 3)
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return out, false
		}
		name, ok := keyTok.(string)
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
		switch name {
		case "normalize_enabled":
			v, ok := valTok.(bool)
			if !ok {
				return out, false
			}
			out.NormalizeEnabled = &v
		case "client_version":
			v, ok := valTok.(string)
			if !ok || !antigravity.ValidateClientVersion(v) {
				return out, false
			}
			out.ClientVersion = &v
		case "client_cl":
			v, ok := valTok.(string)
			if !ok || !antigravity.ValidateClientCL(v) {
				return out, false
			}
			out.ClientCL = &v
		default:
			return out, false
		}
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

// UpdateAntigravityClientIdentity updates the Antigravity outbound User-Agent
// normalization policy and republishes it immediately without touching
// feature-gate switches.
func (h *SettingHandler) UpdateAntigravityClientIdentity(c *gin.Context) {
	if h.antigravitySwitches == nil {
		response.InternalError(c, "Antigravity client identity unavailable")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, clientIdentityBodyLimit+1))
	if err != nil || len(raw) > clientIdentityBodyLimit {
		response.BadRequest(c, "Invalid antigravity client identity")
		return
	}
	in, ok := parseAntigravityClientIdentityUpdate(raw)
	if !ok {
		response.BadRequest(c, "Invalid antigravity client identity: send a JSON object of normalize_enabled (bool), client_version (semver), or client_cl (digits)")
		return
	}
	ctx := c.Request.Context()
	before, beforeErr, after, err := h.antigravitySwitches.UpdateClientIdentityWithBefore(ctx, in)

	subject, _ := middleware.GetAuthSubjectFromContext(c)
	role, _ := middleware.GetUserRoleFromContext(c)
	beforeText := "unknown"
	if beforeErr == nil {
		beforeText = marshalJSONCompact(before)
	}
	requested := marshalJSONCompact(in)
	now := time.Now().UTC().Format(time.RFC3339)

	switch {
	case errors.Is(err, service.ErrAntigravityClientIdentityInvalid):
		response.BadRequest(c, "Invalid antigravity client identity")
		return
	case errors.Is(err, service.ErrAntigravitySwitchWriteFailed):
		log.Printf("AUDIT: antigravity client identity update failed at=%s user_id=%d role=%s before=%s requested=%s outcome=unknown",
			now, subject.UserID, role, beforeText, requested)
		response.InternalError(c, "Antigravity client identity: save failed, stored state unknown")
		return
	case errors.Is(err, service.ErrAntigravitySwitchReloadFailed):
		log.Printf("AUDIT: antigravity client identity updated at=%s user_id=%d role=%s before=%s requested=%s after=unknown (reload failed)",
			now, subject.UserID, role, beforeText, requested)
		response.InternalError(c, "Antigravity client identity saved, but reload failed; this replica will refresh within 10 s")
		return
	case err != nil:
		response.InternalError(c, "Antigravity client identity update failed")
		return
	}
	log.Printf("AUDIT: antigravity client identity updated at=%s user_id=%d role=%s before=%s requested=%s after=%s",
		now, subject.UserID, role, beforeText, requested, marshalJSONCompact(after))
	response.Success(c, after)
}

// GetGrokClientIdentity reads the stored Grok outbound client identity policy
// from the database.
func (h *SettingHandler) GetGrokClientIdentity(c *gin.Context) {
	if h.grokSwitches == nil {
		response.InternalError(c, "Grok client identity unavailable")
		return
	}
	id, err := h.grokSwitches.GetClientIdentity(c.Request.Context())
	if err != nil {
		response.InternalError(c, "Grok client identity unavailable")
		return
	}
	response.Success(c, id)
}

func parseGrokClientIdentityUpdate(raw []byte) (service.GrokClientIdentityUpdate, bool) {
	var out service.GrokClientIdentityUpdate
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil {
		return out, false
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return out, false
	}
	seen := make(map[string]struct{}, 3)
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return out, false
		}
		name, ok := keyTok.(string)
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
		switch name {
		case "normalize_enabled":
			v, ok := valTok.(bool)
			if !ok {
				return out, false
			}
			out.NormalizeEnabled = &v
		case "client_identifier":
			v, ok := valTok.(string)
			if !ok || !grok.ValidateClientIdentifier(v) {
				return out, false
			}
			out.ClientIdentifier = &v
		case "client_version":
			v, ok := valTok.(string)
			if !ok || !grok.ValidateClientVersion(v) {
				return out, false
			}
			out.ClientVersion = &v
		default:
			return out, false
		}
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

// UpdateGrokClientIdentity updates the Grok outbound client identity policy
// and republishes it immediately without touching feature-gate switches.
func (h *SettingHandler) UpdateGrokClientIdentity(c *gin.Context) {
	if h.grokSwitches == nil {
		response.InternalError(c, "Grok client identity unavailable")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, clientIdentityBodyLimit+1))
	if err != nil || len(raw) > clientIdentityBodyLimit {
		response.BadRequest(c, "Invalid grok client identity")
		return
	}
	in, ok := parseGrokClientIdentityUpdate(raw)
	if !ok {
		response.BadRequest(c, "Invalid grok client identity: send a JSON object of normalize_enabled (bool), client_identifier, or client_version (semver)")
		return
	}
	ctx := c.Request.Context()
	before, beforeErr, after, err := h.grokSwitches.UpdateClientIdentityWithBefore(ctx, in)

	subject, _ := middleware.GetAuthSubjectFromContext(c)
	role, _ := middleware.GetUserRoleFromContext(c)
	beforeText := "unknown"
	if beforeErr == nil {
		beforeText = marshalJSONCompact(before)
	}
	requested := marshalJSONCompact(in)
	now := time.Now().UTC().Format(time.RFC3339)

	switch {
	case errors.Is(err, service.ErrGrokClientIdentityInvalid):
		response.BadRequest(c, "Invalid grok client identity")
		return
	case errors.Is(err, service.ErrGrokSwitchWriteFailed):
		log.Printf("AUDIT: grok client identity update failed at=%s user_id=%d role=%s before=%s requested=%s outcome=unknown",
			now, subject.UserID, role, beforeText, requested)
		response.InternalError(c, "Grok client identity: save failed, stored state unknown")
		return
	case errors.Is(err, service.ErrGrokSwitchReloadFailed):
		log.Printf("AUDIT: grok client identity updated at=%s user_id=%d role=%s before=%s requested=%s after=unknown (reload failed)",
			now, subject.UserID, role, beforeText, requested)
		response.InternalError(c, "Grok client identity saved, but reload failed; this replica will refresh within 10 s")
		return
	case err != nil:
		response.InternalError(c, "Grok client identity update failed")
		return
	}
	log.Printf("AUDIT: grok client identity updated at=%s user_id=%d role=%s before=%s requested=%s after=%s",
		now, subject.UserID, role, beforeText, requested, marshalJSONCompact(after))
	response.Success(c, after)
}

func marshalJSONCompact(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
