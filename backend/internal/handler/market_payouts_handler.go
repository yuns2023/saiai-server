package handler

import (
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// payoutRequestsOpen: whether POST /hosted/payouts may create a payout
// debit. BE-1 ships the data path but not the payer, so the entry point is
// closed by code, independent of the owner_payout_enabled setting; BE-2
// opens it together with the payer (and only after the new Convert formula
// is the only one running).
const payoutRequestsOpen = false

// MarketPayoutsHandler serves the signed-in owner's payouts:
// /api/v1/hosted/payouts[/config|/destinations|/destinations/revoke|/:id/cancel].
// Every endpoint works on the caller's own rows only.
type MarketPayoutsHandler struct {
	service *service.OwnerPayoutService
}

func NewMarketPayoutsHandler(s *service.OwnerPayoutService) *MarketPayoutsHandler {
	return &MarketPayoutsHandler{service: s}
}

type setPayoutDestinationRequest struct {
	Network  string `json:"network"`
	Asset    string `json:"asset"`
	Address  string `json:"address"`
	Password string `json:"password"`
	TOTPCode string `json:"totp_code"`
}

type revokePayoutDestinationRequest struct {
	Network  string `json:"network"`
	Asset    string `json:"asset"`
	Password string `json:"password"`
	TOTPCode string `json:"totp_code"`
}

// Config handles GET /api/v1/hosted/payouts/config.
func (h *MarketPayoutsHandler) Config(c *gin.Context) {
	if _, ok := earningsSubject(c); !ok {
		return
	}
	view, err := h.service.Config(c.Request.Context(), payoutRequestsOpen)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, view)
}

// Destinations handles GET /api/v1/hosted/payouts/destinations.
func (h *MarketPayoutsHandler) Destinations(c *gin.Context) {
	userID, ok := earningsSubject(c)
	if !ok {
		return
	}
	view, err := h.service.Destinations(c.Request.Context(), userID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, view)
}

// SetDestination handles PUT /api/v1/hosted/payouts/destinations
// {network, asset, address, password, totp_code}.
func (h *MarketPayoutsHandler) SetDestination(c *gin.Context) {
	userID, ok := earningsSubject(c)
	if !ok {
		return
	}
	var req setPayoutDestinationRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorFrom(c, service.ErrOwnerPayoutInvalidAddress)
		return
	}
	view, err := h.service.SetDestination(c.Request.Context(), userID, service.OwnerPayoutDestinationRequest{
		Network: req.Network, Asset: req.Asset, Address: req.Address,
		OwnerPayoutReauth: service.OwnerPayoutReauth{Password: req.Password, TOTPCode: req.TOTPCode},
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, view)
}

// RevokeDestination handles POST /api/v1/hosted/payouts/destinations/revoke
// {network, asset, password, totp_code}.
func (h *MarketPayoutsHandler) RevokeDestination(c *gin.Context) {
	userID, ok := earningsSubject(c)
	if !ok {
		return
	}
	var req revokePayoutDestinationRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorFrom(c, service.ErrOwnerPayoutInvalidAsset)
		return
	}
	out, err := h.service.RevokeDestination(c.Request.Context(), userID, req.Network, req.Asset,
		service.OwnerPayoutReauth{Password: req.Password, TOTPCode: req.TOTPCode})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, out)
}

// List handles GET /api/v1/hosted/payouts?cursor=&limit= (≤100).
func (h *MarketPayoutsHandler) List(c *gin.Context) {
	userID, ok := earningsSubject(c)
	if !ok {
		return
	}
	cursor, limit, ok := parseEarningsCursor(c)
	if !ok {
		response.ErrorFrom(c, service.ErrOwnerPayoutInvalidQuery)
		return
	}
	page, err := h.service.Requests(c.Request.Context(), userID, cursor, limit)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, page)
}

// Create handles POST /api/v1/hosted/payouts. Closed in BE-1 (see
// payoutRequestsOpen): it never reaches the service, so no payout debit can
// be created over HTTP.
func (h *MarketPayoutsHandler) Create(c *gin.Context) {
	if _, ok := earningsSubject(c); !ok {
		return
	}
	response.ErrorFrom(c, service.ErrOwnerPayoutNotAvailable)
}

// Cancel handles POST /api/v1/hosted/payouts/:id/cancel (queued only).
func (h *MarketPayoutsHandler) Cancel(c *gin.Context) {
	userID, ok := earningsSubject(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(strings.TrimSpace(c.Param("id")), 10, 64)
	if err != nil || id <= 0 {
		response.ErrorFrom(c, service.ErrOwnerPayoutNotFound)
		return
	}
	view, err := h.service.CancelRequest(c.Request.Context(), userID, id)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, view)
}
