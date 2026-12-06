package handler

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
	// requestsOpen is payoutRequestsOpen; unexported so that only this
	// package's tests can open the gate on a handler they build.
	requestsOpen bool
}

func NewMarketPayoutsHandler(s *service.OwnerPayoutService) *MarketPayoutsHandler {
	return &MarketPayoutsHandler{service: s, requestsOpen: payoutRequestsOpen}
}

type setPayoutDestinationRequest struct {
	Network  string `json:"network"`
	Asset    string `json:"asset"`
	Address  string `json:"address"`
	Password string `json:"password"`
	TOTPCode string `json:"totp_code"`
}

type revokePayoutDestinationRequest struct {
	Network string `json:"network"`
	Asset   string `json:"asset"`
	// DestinationID: the address version shown (required); another current
	// version is not revoked.
	DestinationID int64  `json:"destination_id"`
	Password      string `json:"password"`
	TOTPCode      string `json:"totp_code"`
}

// payoutCreateMaxBody bounds POST /hosted/payouts (the documented body is
// well under 300 bytes).
const payoutCreateMaxBody = 4 << 10

// payoutCreateAmountMaxChars / payoutCreateAmountRe: a plain decimal with at
// most 2 places, as long as the client form allows (service
// maxRedeemPurchaseAmountChars); "all" is not accepted over HTTP.
const payoutCreateAmountMaxChars = 32

var payoutCreateAmountRe = regexp.MustCompile(`^[0-9]+(\.[0-9]{1,2})?$`)

// payoutCreateFields are exactly the fields of POST /hosted/payouts, all
// required.
var payoutCreateFields = []string{"request_id", "network", "asset", "amount", "destination_id"}

// parseCreatePayoutRequest reads and validates POST /hosted/payouts:
// {request_id, network, asset, amount, destination_id}. Strict: one JSON
// object of at most payoutCreateMaxBody bytes, exactly these (case-exact)
// keys, strings for the first four and a positive integer for
// destination_id; request_id a UUID, network × asset a payout asset, amount
// a plain decimal with at most 2 places within the payout range. A
// malformed body or a bad destination_id is OWNER_PAYOUT_INVALID_REQUEST;
// a bad field value has that field's code.
func parseCreatePayoutRequest(c *gin.Context) (service.OwnerPayoutCreateRequest, error) {
	var out service.OwnerPayoutCreateRequest
	raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, payoutCreateMaxBody))
	if err != nil {
		return out, service.ErrOwnerPayoutInvalidRequest
	}
	fields, ok := strictJSONObject(raw)
	if !ok {
		return out, service.ErrOwnerPayoutInvalidRequest
	}
	if len(fields) != len(payoutCreateFields) {
		return out, service.ErrOwnerPayoutInvalidRequest
	}
	for _, k := range payoutCreateFields {
		if _, ok := fields[k]; !ok {
			return out, service.ErrOwnerPayoutInvalidRequest
		}
	}
	for _, f := range []struct {
		key string
		dst *string
	}{{"request_id", &out.RequestID}, {"network", &out.Network}, {"asset", &out.Asset}, {"amount", &out.Amount}} {
		if !jsonStringInto(fields[f.key], f.dst) {
			return out, service.ErrOwnerPayoutInvalidRequest
		}
	}
	if err := json.Unmarshal(fields["destination_id"], &out.ExpectedDestinationID); err != nil || out.ExpectedDestinationID <= 0 {
		return out, service.ErrOwnerPayoutInvalidRequest
	}
	asset, ok := service.OwnerPayoutOfferedAsset(out.Network, out.Asset)
	if !ok {
		return out, service.ErrOwnerPayoutInvalidAsset
	}
	out.Network, out.Asset = string(asset.Network), asset.Symbol
	if len(out.RequestID) != 36 {
		return out, service.ErrOwnerPayoutInvalidRequestID
	}
	id, err := service.NormalizeOwnerEarningRequestID(out.RequestID)
	if err != nil {
		return out, service.ErrOwnerPayoutInvalidRequestID
	}
	out.RequestID = id
	if len(out.Amount) > payoutCreateAmountMaxChars || !payoutCreateAmountRe.MatchString(out.Amount) {
		return out, service.ErrOwnerPayoutInvalidHTTPAmount
	}
	if _, err := service.ParseOwnerPayoutAmount(out.Amount); err != nil {
		return out, service.ErrOwnerPayoutInvalidHTTPAmount
	}
	return out, nil
}

// strictJSONObject reads exactly one JSON object and nothing after it; a
// repeated member name (which encoding/json would silently resolve to the
// last value) is refused.
func strictJSONObject(raw []byte) (map[string]json.RawMessage, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, false
	}
	fields := map[string]json.RawMessage{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, false
		}
		key, ok := tok.(string)
		if !ok {
			return nil, false
		}
		if _, dup := fields[key]; dup {
			return nil, false
		}
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, false
		}
		fields[key] = v
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return nil, false
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, false // trailing data
	}
	return fields, true
}

// jsonStringInto decodes a JSON string (null and other types are refused).
func jsonStringInto(raw json.RawMessage, dst *string) bool {
	if len(raw) == 0 || raw[0] != '"' {
		return false
	}
	return json.Unmarshal(raw, dst) == nil
}

// Config handles GET /api/v1/hosted/payouts/config.
func (h *MarketPayoutsHandler) Config(c *gin.Context) {
	if _, ok := earningsSubject(c); !ok {
		return
	}
	view, err := h.service.Config(c.Request.Context(), h.requestsOpen)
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
// {network, asset, destination_id, password, totp_code}: revokes the
// current version only if it is destination_id (else DESTINATION_CHANGED).
func (h *MarketPayoutsHandler) RevokeDestination(c *gin.Context) {
	userID, ok := earningsSubject(c)
	if !ok {
		return
	}
	var req revokePayoutDestinationRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorFrom(c, service.ErrOwnerPayoutInvalidRequest)
		return
	}
	if req.DestinationID <= 0 {
		response.ErrorFrom(c, service.ErrOwnerPayoutInvalidRequest)
		return
	}
	out, err := h.service.RevokeDestination(c.Request.Context(), userID, req.Network, req.Asset, req.DestinationID,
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

// Create handles POST /api/v1/hosted/payouts
// {request_id, network, asset, amount, destination_id}.
//
// Order: authentication → gate → body → service. The gate comes before the
// body on purpose: while payoutRequestsOpen is false every signed-in caller
// gets the same OWNER_PAYOUT_NOT_AVAILABLE whatever it sends, so neither
// the parser nor the service (and no payout debit) is reachable over HTTP,
// and the closed answer reveals nothing about the body rules.
func (h *MarketPayoutsHandler) Create(c *gin.Context) {
	userID, ok := earningsSubject(c)
	if !ok {
		return
	}
	if !h.requestsOpen {
		response.ErrorFrom(c, service.ErrOwnerPayoutNotAvailable)
		return
	}
	req, err := parseCreatePayoutRequest(c)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	view, err := h.service.CreateRequest(c.Request.Context(), userID, req)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, view)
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
