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

// GrokOAuthHandler serves the Grok RFC 8628 Device Code OAuth admin endpoints.
type GrokOAuthHandler struct {
	oauthService *service.GrokOAuthService
}

// NewGrokOAuthHandler creates a new GrokOAuthHandler.
func NewGrokOAuthHandler(oauthService *service.GrokOAuthService) *GrokOAuthHandler {
	return &GrokOAuthHandler{oauthService: oauthService}
}

// GrokDeviceCodeRequest is the payload for POST /api/v1/admin/grok/device-code.
type GrokDeviceCodeRequest struct {
	ProxyID *int64 `json:"proxy_id"`
}

// GrokCreateFromDeviceRequest is the payload for POST /api/v1/admin/grok/create-from-device.
type GrokCreateFromDeviceRequest struct {
	SessionID        string   `json:"session_id" binding:"required"`
	ProxyID          *int64   `json:"proxy_id"`
	Name             string   `json:"name"`
	Notes            *string  `json:"notes"`
	Concurrency      int      `json:"concurrency"`
	Priority         int      `json:"priority"`
	RateMultiplier   *float64 `json:"rate_multiplier"`
	GroupIDs         []int64  `json:"group_ids"`
	CarpoolUsersOnly *bool    `json:"carpool_users_only,omitempty"`
	CarpoolUserIDs   *[]int64 `json:"carpool_user_ids" binding:"omitempty,max=1000,dive,gt=0"`
	CarpoolAPIKeyIDs *[]int64 `json:"carpool_api_key_ids" binding:"omitempty,max=200,dive,gt=0"`
}

// GrokReauthRequest is the payload for POST /api/v1/admin/grok/accounts/:id/reauth.
type GrokReauthRequest struct {
	SessionID string `json:"session_id" binding:"required"`
	ProxyID   *int64 `json:"proxy_id"`
}

// GrokOAuthAccountResponse is the dedicated safe admin response DTO.
// It embeds only GrokAccountSummary and never exposes credentials or raw extra.
type GrokOAuthAccountResponse struct {
	Account          *service.GrokAccountSummary `json:"account"`
	TokenExpiresAt   *time.Time                  `json:"token_expires_at,omitempty"`
	SubscriptionTier string                      `json:"subscription_tier,omitempty"`
	XAIUserID        string                      `json:"xai_user_id,omitempty"`
	Email            string                      `json:"email,omitempty"`
}

// GrokRefreshResponse is the dedicated safe response DTO for manual refresh.
type GrokRefreshResponse struct {
	Account        *service.GrokAccountSummary `json:"account"`
	Outcome        service.GrokRefreshOutcome  `json:"outcome"`
	TokenExpiresAt *time.Time                  `json:"token_expires_at,omitempty"`
}

func toGrokOAuthAccountResponse(res *service.GrokOAuthAccountResult) GrokOAuthAccountResponse {
	if res == nil {
		return GrokOAuthAccountResponse{}
	}
	return GrokOAuthAccountResponse{
		Account:          res.Account,
		TokenExpiresAt:   res.TokenExpiresAt,
		SubscriptionTier: res.SubscriptionTier,
		XAIUserID:        res.XAIUserID,
		Email:            res.Email,
	}
}

// StartDeviceCode initiates an RFC 8628 device authorization flow with xAI.
// POST /api/v1/admin/grok/device-code
func (h *GrokOAuthHandler) StartDeviceCode(c *gin.Context) {
	var req GrokDeviceCodeRequest
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	res, err := h.oauthService.StartDeviceAuthorization(c.Request.Context(), req.ProxyID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, res)
}

// CreateAccountFromDevice exchanges an approved device code session and creates
// a marked (grok_v1) oauth account atomically with its validated groups.
// POST /api/v1/admin/grok/create-from-device
func (h *GrokOAuthHandler) CreateAccountFromDevice(c *gin.Context) {
	var req GrokCreateFromDeviceRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	res, err := h.oauthService.CreateAccountFromDevice(c.Request.Context(), service.GrokCreateFromDeviceInput{
		SessionID:        req.SessionID,
		ProxyID:          req.ProxyID,
		Name:             req.Name,
		Notes:            req.Notes,
		Concurrency:      req.Concurrency,
		Priority:         req.Priority,
		RateMultiplier:   req.RateMultiplier,
		GroupIDs:         req.GroupIDs,
		CarpoolUsersOnly: req.CarpoolUsersOnly,
		CarpoolUserIDs:   req.CarpoolUserIDs,
		CarpoolAPIKeyIDs: req.CarpoolAPIKeyIDs,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, toGrokOAuthAccountResponse(res))
}

// ReauthAccount re-authorizes an existing manageable Grok OAuth account.
// POST /api/v1/admin/grok/accounts/:id/reauth
func (h *GrokOAuthHandler) ReauthAccount(c *gin.Context) {
	accountID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || accountID <= 0 {
		response.BadRequest(c, "Invalid account ID")
		return
	}
	var req GrokReauthRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	res, err := h.oauthService.ReauthAccountFromDevice(c.Request.Context(), accountID, service.GrokReauthInput{
		SessionID: req.SessionID,
		ProxyID:   req.ProxyID,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, toGrokOAuthAccountResponse(res))
}

// RefreshAccount triggers a coordinated manual token refresh for a Grok account.
// POST /api/v1/admin/grok/accounts/:id/refresh
func (h *GrokOAuthHandler) RefreshAccount(c *gin.Context) {
	accountID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || accountID <= 0 {
		response.BadRequest(c, "Invalid account ID")
		return
	}
	res, err := h.oauthService.RefreshAccount(c.Request.Context(), accountID, service.GrokRefreshManual)
	if err != nil {
		response.ErrorFrom(c, service.MapGrokRefreshResultError(err))
		return
	}
	if res.Outcome == service.GrokRefreshOutcomeLockHeld {
		response.ErrorFrom(c, service.ErrGrokRefreshInProgress)
		return
	}
	response.Success(c, GrokRefreshResponse{
		Account:        service.BuildGrokAccountSummary(res.Account),
		Outcome:        res.Outcome,
		TokenExpiresAt: res.TokenExpiresAt,
	})
}
