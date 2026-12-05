package admin

import (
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

// MarketPayoutsHandler serves /api/v1/admin/market/payouts: a read-only list
// of payout requests and address versions, and the payout settings. There
// is deliberately no endpoint that marks a request paid, refunds it or
// changes its status.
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

// payoutSettingsBody: amounts as decimal strings (≤ 2 decimals).
type payoutSettingsBody struct {
	Enabled     bool   `json:"enabled"`
	MinUSD      string `json:"min_usd"`
	MaxUSD      string `json:"max_usd"`
	DailyCapUSD string `json:"daily_cap_usd"`
}

// payoutSettingsPut: every field is required (a missing enabled must not
// silently write false).
type payoutSettingsPut struct {
	Enabled     *bool   `json:"enabled"`
	MinUSD      *string `json:"min_usd"`
	MaxUSD      *string `json:"max_usd"`
	DailyCapUSD *string `json:"daily_cap_usd"`
}

func payoutSettingsView(s service.OwnerPayoutSettings) payoutSettingsBody {
	return payoutSettingsBody{Enabled: s.Enabled, MinUSD: s.MinUSD.StringFixed(2), MaxUSD: s.MaxUSD.StringFixed(2), DailyCapUSD: s.DailyCapUSD.StringFixed(2)}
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

// PutSettings handles PUT /api/v1/admin/market/payouts/settings (every
// field required). enabled is the payer master switch used by BE-2; it
// does not open payout requests in BE-1.
func (h *MarketPayoutsHandler) PutSettings(c *gin.Context) {
	var body payoutSettingsPut
	if err := c.ShouldBindJSON(&body); err != nil || body.Enabled == nil {
		response.ErrorFrom(c, service.ErrOwnerPayoutInvalidSettings)
		return
	}
	var in service.OwnerPayoutSettings
	in.Enabled = *body.Enabled
	for _, f := range []struct {
		raw *string
		dst *decimal.Decimal
	}{{body.MinUSD, &in.MinUSD}, {body.MaxUSD, &in.MaxUSD}, {body.DailyCapUSD, &in.DailyCapUSD}} {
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
