package admin

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

// payoutAmountRe: a plain decimal with at most 2 decimals.
var payoutAmountRe = regexp.MustCompile(`^[0-9]{1,6}(\.[0-9]{1,2})?$`)

// MarketPayoutsHandler serves /api/v1/admin/market/payouts: the lists of
// payout requests and address versions, the payout settings, and the
// approve / reject decision on a request waiting for approval. There is
// deliberately no endpoint that marks a request paid, refunds an in-flight
// request or otherwise changes its status.
type MarketPayoutsHandler struct {
	service *service.OwnerPayoutService
}

func NewMarketPayoutsHandler(s *service.OwnerPayoutService) *MarketPayoutsHandler {
	return &MarketPayoutsHandler{service: s}
}

// payoutListQuery reads ?owner_user_id=&cursor=&limit= (0 = absent).
func payoutListQuery(c *gin.Context) (owner, cursor int64, limit int, ok bool) {
	ownerPtr, ok := parseOptionalID(c.Query("owner_user_id"))
	if !ok {
		return 0, 0, 0, false
	}
	cursorPtr, ok := parseOptionalID(c.Query("cursor"))
	if !ok {
		return 0, 0, 0, false
	}
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 1 {
			return 0, 0, 0, false
		}
		limit = v
	}
	if ownerPtr != nil {
		owner = *ownerPtr
	}
	if cursorPtr != nil {
		cursor = *cursorPtr
	}
	return owner, cursor, limit, true
}

// Requests handles GET /api/v1/admin/market/payouts?owner_user_id=&status=&cursor=&limit=.
func (h *MarketPayoutsHandler) Requests(c *gin.Context) {
	owner, cursor, limit, ok := payoutListQuery(c)
	if !ok {
		response.ErrorFrom(c, service.ErrOwnerPayoutInvalidQuery)
		return
	}
	out, err := h.service.AdminRequests(c.Request.Context(), owner, strings.TrimSpace(c.Query("status")), cursor, limit)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, out)
}

// Destinations handles GET /api/v1/admin/market/payouts/destinations?owner_user_id=&cursor=&limit=.
func (h *MarketPayoutsHandler) Destinations(c *gin.Context) {
	owner, cursor, limit, ok := payoutListQuery(c)
	if !ok {
		response.ErrorFrom(c, service.ErrOwnerPayoutInvalidQuery)
		return
	}
	out, err := h.service.AdminDestinations(c.Request.Context(), owner, cursor, limit)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, out)
}

// payoutSettingsBody: amounts as decimal strings (≤ 2 decimals). There is
// no maximum and no daily cap any more (2026-12-09).
type payoutSettingsBody struct {
	Enabled              bool   `json:"enabled"`
	MinUSD               string `json:"min_usd"`
	ApprovalThresholdUSD string `json:"approval_threshold_usd"`
}

// payoutSettingsPut: exactly these fields, every one required (a missing
// enabled must not silently write false; a client still sending max_usd or
// daily_cap_usd is told clearly that they are gone).
type payoutSettingsPut struct {
	Enabled              *bool   `json:"enabled"`
	MinUSD               *string `json:"min_usd"`
	ApprovalThresholdUSD *string `json:"approval_threshold_usd"`
}

// payoutBodyMax bounds the settings and decision bodies.
const payoutBodyMax = 4 << 10

func payoutSettingsView(s service.OwnerPayoutSettings) payoutSettingsBody {
	return payoutSettingsBody{Enabled: s.Enabled, MinUSD: s.MinUSD.StringFixed(2), ApprovalThresholdUSD: s.ApprovalThresholdUSD.StringFixed(2)}
}

// GetSettings handles GET /api/v1/admin/market/payouts/settings.
func (h *MarketPayoutsHandler) GetSettings(c *gin.Context) {
	out, err := h.service.Settings(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, payoutSettingsView(out))
}

// decodeStrict reads one JSON object of at most payoutBodyMax bytes with no
// unknown field and nothing after it.
func decodeStrict(c *gin.Context, dst any) bool {
	raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, payoutBodyMax))
	if err != nil {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return false
	}
	var extra json.RawMessage
	return dec.Decode(&extra) == io.EOF
}

// PutSettings handles PUT /api/v1/admin/market/payouts/settings: exactly
// enabled, min_usd and approval_threshold_usd (unknown fields, such as the
// removed max_usd / daily_cap_usd, are refused).
func (h *MarketPayoutsHandler) PutSettings(c *gin.Context) {
	var body payoutSettingsPut
	if !decodeStrict(c, &body) || body.Enabled == nil {
		response.ErrorFrom(c, service.ErrOwnerPayoutInvalidSettings)
		return
	}
	var in service.OwnerPayoutSettings
	in.Enabled = *body.Enabled
	for _, f := range []struct {
		raw *string
		dst *decimal.Decimal
	}{{body.MinUSD, &in.MinUSD}, {body.ApprovalThresholdUSD, &in.ApprovalThresholdUSD}} {
		if f.raw == nil || !payoutAmountRe.MatchString(strings.TrimSpace(*f.raw)) {
			response.ErrorFrom(c, service.ErrOwnerPayoutInvalidSettings)
			return
		}
		v, err := decimal.NewFromString(strings.TrimSpace(*f.raw))
		if err != nil {
			response.ErrorFrom(c, service.ErrOwnerPayoutInvalidSettings)
			return
		}
		*f.dst = v
	}
	out, err := h.service.UpdateSettings(c.Request.Context(), in)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, payoutSettingsView(out))
}

// payoutDecisionBody: an optional note (administrators only).
type payoutDecisionBody struct {
	Note *string `json:"note"`
}

// Approve handles POST /api/v1/admin/market/payouts/:id/approve.
func (h *MarketPayoutsHandler) Approve(c *gin.Context) {
	h.decide(c, service.OwnerPayoutDecisionApproved)
}

// Reject handles POST /api/v1/admin/market/payouts/:id/reject (the amount
// returns to the owner's available earnings, as an owner cancel).
func (h *MarketPayoutsHandler) Reject(c *gin.Context) {
	h.decide(c, service.OwnerPayoutDecisionRejected)
}

// decide: the actor is the authenticated administrator; the body is empty
// or {"note": "..."}.
func (h *MarketPayoutsHandler) decide(c *gin.Context, decision string) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.ErrorFrom(c, service.ErrOwnerPayoutNotFound)
		return
	}
	var body payoutDecisionBody
	if c.Request.ContentLength != 0 && c.Request.Body != nil {
		raw, rerr := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, payoutBodyMax))
		if rerr != nil {
			response.ErrorFrom(c, service.ErrOwnerPayoutInvalidDecision)
			return
		}
		if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 {
			// A body, when present, is one JSON object (never null, an
			// array or a bare value).
			if trimmed[0] != '{' {
				response.ErrorFrom(c, service.ErrOwnerPayoutInvalidDecision)
				return
			}
			dec := json.NewDecoder(bytes.NewReader(trimmed))
			dec.DisallowUnknownFields()
			var extra json.RawMessage
			if dec.Decode(&body) != nil || dec.Decode(&extra) != io.EOF {
				response.ErrorFrom(c, service.ErrOwnerPayoutInvalidDecision)
				return
			}
		}
	}
	out, err := h.service.DecideRequest(c.Request.Context(), marketListingAdminID(c), id, decision, body.Note)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, out)
}
