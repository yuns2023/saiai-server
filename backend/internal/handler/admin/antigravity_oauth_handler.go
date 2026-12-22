package admin

import (
	"errors"
	"io"
	"strconv"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// AntigravityOAuthHandler serves the PR-G2 Antigravity OAuth admin endpoints.
type AntigravityOAuthHandler struct {
	oauthService *service.AntigravityOAuthService
}

// NewAntigravityOAuthHandler creates a new AntigravityOAuthHandler.
func NewAntigravityOAuthHandler(oauthService *service.AntigravityOAuthService) *AntigravityOAuthHandler {
	return &AntigravityOAuthHandler{oauthService: oauthService}
}

// AntigravityGenerateAuthURLRequest is the payload for generate-auth-url.
// Redirect URI is fixed server-side and intentionally not accepted here.
type AntigravityGenerateAuthURLRequest struct {
	ProxyID *int64 `json:"proxy_id"`
}

// AntigravityCreateFromOAuthRequest is the payload for create-from-oauth.
type AntigravityCreateFromOAuthRequest struct {
	SessionID   string  `json:"session_id" binding:"required"`
	Code        string  `json:"code" binding:"required"`
	State       string  `json:"state" binding:"required"`
	ProxyID     *int64  `json:"proxy_id"`
	Name        string  `json:"name"`
	Notes       *string `json:"notes"`
	Concurrency int     `json:"concurrency"`
	Priority    int     `json:"priority"`
	GroupIDs    []int64 `json:"group_ids"`
}

// AntigravityReauthRequest is the payload for accounts/:id/reauth.
type AntigravityReauthRequest struct {
	SessionID string `json:"session_id" binding:"required"`
	Code      string `json:"code" binding:"required"`
	State     string `json:"state" binding:"required"`
	ProxyID   *int64 `json:"proxy_id"`
}

// AntigravityOAuthAccountResponse is the dedicated safe admin response DTO (R3).
// It embeds only AntigravityAccountSummary and never exposes credentials or extra.
type AntigravityOAuthAccountResponse struct {
	Account        *service.AntigravityAccountSummary `json:"account"`
	TokenExpiresAt *time.Time                         `json:"token_expires_at,omitempty"`
	ProjectID      string                             `json:"project_id,omitempty"`
	TierID         string                             `json:"tier_id,omitempty"`
	TierName       string                             `json:"tier_name,omitempty"`
	Email          string                             `json:"email,omitempty"`
	Warnings       []string                           `json:"warnings,omitempty"`
}

// AntigravityRefreshResponse is the dedicated safe response DTO for manual refresh (R3).
type AntigravityRefreshResponse struct {
	Account        *service.AntigravityAccountSummary `json:"account"`
	Outcome        service.AntigravityRefreshOutcome  `json:"outcome"`
	TokenExpiresAt *time.Time                         `json:"token_expires_at,omitempty"`
}

func toAntigravityOAuthAccountResponse(res *service.AntigravityOAuthAccountResult) AntigravityOAuthAccountResponse {
	if res == nil {
		return AntigravityOAuthAccountResponse{}
	}
	return AntigravityOAuthAccountResponse{
		Account:        res.Account,
		TokenExpiresAt: res.TokenExpiresAt,
		ProjectID:      res.ProjectID,
		TierID:         res.TierID,
		TierName:       res.TierName,
		Email:          res.Email,
		Warnings:       res.Warnings,
	}
}

// GenerateAuthURL generates a PKCE S256 Google OAuth authorization URL.
// POST /api/v1/admin/antigravity/generate-auth-url
func (h *AntigravityOAuthHandler) GenerateAuthURL(c *gin.Context) {
	var req AntigravityGenerateAuthURLRequest
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	res, err := h.oauthService.GenerateAuthURL(c.Request.Context(), req.ProxyID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, res)
}

// CreateAccountFromOAuth completes the 4-step OAuth onboarding flow and creates
// a marked (agy_v2) oauth account atomically with its validated groups.
// POST /api/v1/admin/antigravity/create-from-oauth
func (h *AntigravityOAuthHandler) CreateAccountFromOAuth(c *gin.Context) {
	var req AntigravityCreateFromOAuthRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	res, err := h.oauthService.CreateAccountFromOAuth(c.Request.Context(), service.AntigravityCreateFromOAuthInput{
		SessionID:   req.SessionID,
		Code:        req.Code,
		State:       req.State,
		ProxyID:     req.ProxyID,
		Name:        req.Name,
		Notes:       req.Notes,
		Concurrency: req.Concurrency,
		Priority:    req.Priority,
		GroupIDs:    req.GroupIDs,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, toAntigravityOAuthAccountResponse(res))
}

// ReauthAccount re-authorizes an existing manageable Antigravity OAuth account.
// POST /api/v1/admin/antigravity/accounts/:id/reauth
func (h *AntigravityOAuthHandler) ReauthAccount(c *gin.Context) {
	accountID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || accountID <= 0 {
		response.BadRequest(c, "Invalid account ID")
		return
	}
	var req AntigravityReauthRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	res, err := h.oauthService.ReauthAccount(c.Request.Context(), accountID, service.AntigravityReauthInput{
		SessionID: req.SessionID,
		Code:      req.Code,
		State:     req.State,
		ProxyID:   req.ProxyID,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, toAntigravityOAuthAccountResponse(res))
}

// RefreshAccount triggers a coordinated manual token refresh for an Antigravity account.
// POST /api/v1/admin/antigravity/accounts/:id/refresh
func (h *AntigravityOAuthHandler) RefreshAccount(c *gin.Context) {
	accountID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || accountID <= 0 {
		response.BadRequest(c, "Invalid account ID")
		return
	}
	res, err := h.oauthService.RefreshAccount(c.Request.Context(), accountID, service.AntigravityRefreshManual)
	if err != nil {
		response.ErrorFrom(c, service.MapAntigravityRefreshResultError(err))
		return
	}
	if res.Outcome == service.AntigravityRefreshOutcomeLockHeld {
		response.ErrorFrom(c, service.ErrAntigravityRefreshInProgress)
		return
	}
	response.Success(c, AntigravityRefreshResponse{
		Account:        service.BuildAntigravityAccountSummary(res.Account),
		Outcome:        res.Outcome,
		TokenExpiresAt: res.TokenExpiresAt,
	})
}
