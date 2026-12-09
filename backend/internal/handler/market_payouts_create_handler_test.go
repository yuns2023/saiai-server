//go:build unit

package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

const payoutTestRequestID = "9f1c2b9e-6f00-4e43-9c5a-111111111111"

// offerArbitrumForTest offers Arbitrum One again for one test (the EVM
// path stays in the code; only the offer was dropped, 2026-12-06), so the
// service-level tests below need no Solana RPC.
func offerArbitrumForTest(t *testing.T) {
	t.Helper()
	prev := service.OwnerPayoutOfferedNetworks
	service.OwnerPayoutOfferedNetworks = []string{service.OwnerPayoutNetworkArbitrum, service.OwnerPayoutNetworkSolana}
	t.Cleanup(func() { service.OwnerPayoutOfferedNetworks = prev })
}

func validPayoutBody() map[string]any {
	return map[string]any{"request_id": payoutTestRequestID, "network": "arbitrum-one", "asset": "USDT", "amount": "12.50", "destination_id": 41}
}

func jsonBody(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return string(b)
}

// parsePayoutBody runs parseCreatePayoutRequest on a raw body.
func parsePayoutBody(body string) (service.OwnerPayoutCreateRequest, error) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/hosted/payouts", strings.NewReader(body))
	return parseCreatePayoutRequest(c)
}

func payoutErrCode(err error) string {
	var appErr *infraerrors.ApplicationError
	if errors.As(err, &appErr) {
		return appErr.Reason
	}
	return ""
}

func TestParseCreatePayoutRequest(t *testing.T) {
	offerArbitrumForTest(t)
	got, err := parsePayoutBody(jsonBody(t, validPayoutBody()))
	require.NoError(t, err)
	require.Equal(t, service.OwnerPayoutCreateRequest{RequestID: payoutTestRequestID, Network: "arbitrum-one", Asset: "USDT", Amount: "12.50",
		ExpectedDestinationID: 41}, got)

	upper := validPayoutBody()
	upper["request_id"] = strings.ToUpper(payoutTestRequestID)
	got, err = parsePayoutBody(jsonBody(t, upper))
	require.NoError(t, err)
	require.Equal(t, payoutTestRequestID, got.RequestID, "normalized")
	got, err = parsePayoutBody(" \n" + jsonBody(t, validPayoutBody()) + " \n")
	require.NoError(t, err, "surrounding whitespace is fine")
	require.Equal(t, int64(41), got.ExpectedDestinationID)

	with := func(key string, v any) string {
		b := validPayoutBody()
		b[key] = v
		return jsonBody(t, b)
	}
	without := func(key string) string {
		b := validPayoutBody()
		delete(b, key)
		return jsonBody(t, b)
	}
	cases := map[string]struct {
		body string
		code string
	}{
		"not json":                {`not json`, "OWNER_PAYOUT_INVALID_REQUEST"},
		"empty":                   {``, "OWNER_PAYOUT_INVALID_REQUEST"},
		"null":                    {`null`, "OWNER_PAYOUT_INVALID_REQUEST"},
		"array":                   {`[]`, "OWNER_PAYOUT_INVALID_REQUEST"},
		"trailing object":         {jsonBody(t, validPayoutBody()) + `{}`, "OWNER_PAYOUT_INVALID_REQUEST"},
		"trailing garbage":        {jsonBody(t, validPayoutBody()) + `x`, "OWNER_PAYOUT_INVALID_REQUEST"},
		"unterminated":            {strings.TrimSuffix(jsonBody(t, validPayoutBody()), `}`), "OWNER_PAYOUT_INVALID_REQUEST"},
		"duplicate amount":        {strings.TrimSuffix(jsonBody(t, validPayoutBody()), `}`) + `,"amount":"99"}`, "OWNER_PAYOUT_INVALID_REQUEST"},
		"duplicate destination":   {strings.TrimSuffix(jsonBody(t, validPayoutBody()), `}`) + `,"destination_id":42}`, "OWNER_PAYOUT_INVALID_REQUEST"},
		"duplicate request_id":    {strings.TrimSuffix(jsonBody(t, validPayoutBody()), `}`) + `,"request_id":"` + payoutTestRequestID + `"}`, "OWNER_PAYOUT_INVALID_REQUEST"},
		"unknown field":           {with("memo", "x"), "OWNER_PAYOUT_INVALID_REQUEST"},
		"case-folded field":       {strings.Replace(jsonBody(t, validPayoutBody()), `"amount"`, `"Amount"`, 1), "OWNER_PAYOUT_INVALID_REQUEST"},
		"missing request_id":      {without("request_id"), "OWNER_PAYOUT_INVALID_REQUEST"},
		"missing network":         {without("network"), "OWNER_PAYOUT_INVALID_REQUEST"},
		"missing asset":           {without("asset"), "OWNER_PAYOUT_INVALID_REQUEST"},
		"missing amount":          {without("amount"), "OWNER_PAYOUT_INVALID_REQUEST"},
		"missing destination_id":  {without("destination_id"), "OWNER_PAYOUT_INVALID_REQUEST"},
		"destination_id 0":        {with("destination_id", 0), "OWNER_PAYOUT_INVALID_REQUEST"},
		"destination_id negative": {with("destination_id", -4), "OWNER_PAYOUT_INVALID_REQUEST"},
		"destination_id string":   {with("destination_id", "41"), "OWNER_PAYOUT_INVALID_REQUEST"},
		"destination_id fraction": {with("destination_id", 41.5), "OWNER_PAYOUT_INVALID_REQUEST"},
		"destination_id null":     {with("destination_id", nil), "OWNER_PAYOUT_INVALID_REQUEST"},
		"destination_id overflow": {strings.Replace(jsonBody(t, validPayoutBody()), `41`, `92233720368547758070`, 1), "OWNER_PAYOUT_INVALID_REQUEST"},
		"amount number":           {with("amount", 12.5), "OWNER_PAYOUT_INVALID_REQUEST"},
		"amount null":             {with("amount", nil), "OWNER_PAYOUT_INVALID_REQUEST"},
		"request_id number":       {with("request_id", 7), "OWNER_PAYOUT_INVALID_REQUEST"},
		"network null":            {with("network", nil), "OWNER_PAYOUT_INVALID_REQUEST"},
		"too large":               {with("amount", strings.Repeat("1", payoutCreateMaxBody)), "OWNER_PAYOUT_INVALID_REQUEST"},
		"amount all":              {with("amount", "all"), "OWNER_PAYOUT_INVALID_AMOUNT"},
		"amount 3 decimals":       {with("amount", "9.999"), "OWNER_PAYOUT_INVALID_AMOUNT"},
		"amount padded":           {with("amount", " 10"), "OWNER_PAYOUT_INVALID_AMOUNT"},
		"amount exponent":         {with("amount", "1e3"), "OWNER_PAYOUT_INVALID_AMOUNT"},
		"amount negative":         {with("amount", "-1"), "OWNER_PAYOUT_INVALID_AMOUNT"},
		"amount zero":             {with("amount", "0.00"), "OWNER_PAYOUT_INVALID_AMOUNT"},
		"amount over 32 chars":    {with("amount", strings.Repeat("0", 30)+"1.5"), "OWNER_PAYOUT_INVALID_AMOUNT"},
		"amount above max cents":  {with("amount", "1000000.01"), "OWNER_PAYOUT_INVALID_AMOUNT"},
		"amount empty":            {with("amount", ""), "OWNER_PAYOUT_INVALID_AMOUNT"},
		"request_id not uuid":     {with("request_id", "nope"), "OWNER_PAYOUT_INVALID_REQUEST_ID"},
		"request_id nil uuid":     {with("request_id", "00000000-0000-0000-0000-000000000000"), "OWNER_PAYOUT_INVALID_REQUEST_ID"},
		"request_id braces":       {with("request_id", "{"+payoutTestRequestID+"}"), "OWNER_PAYOUT_INVALID_REQUEST_ID"},
		"request_id padded":       {with("request_id", " "+payoutTestRequestID), "OWNER_PAYOUT_INVALID_REQUEST_ID"},
		"network unknown":         {with("network", "ethereum"), "OWNER_PAYOUT_INVALID_ASSET"},
		"asset unknown":           {with("asset", "DAI"), "OWNER_PAYOUT_INVALID_ASSET"},
		"asset lower case":        {with("asset", "usdt"), "OWNER_PAYOUT_INVALID_ASSET"},
		"asset USDC not offered":  {with("asset", "USDC"), "OWNER_PAYOUT_INVALID_ASSET"},
		"solana USDC not offered": {strings.Replace(with("asset", "USDC"), `"arbitrum-one"`, `"solana-mainnet"`, 1), "OWNER_PAYOUT_INVALID_ASSET"},
	}
	for name, c := range cases {
		_, err := parsePayoutBody(c.body)
		require.Equal(t, c.code, payoutErrCode(err), name)
	}
	// The HTTP contract has no "all": its message does not offer it.
	_, err = parsePayoutBody(with("amount", "all"))
	var appErr *infraerrors.ApplicationError
	require.True(t, errors.As(err, &appErr))
	require.NotContains(t, appErr.Message, "all")
	_, err = parsePayoutBody(with("amount", "0"))
	require.True(t, errors.As(err, &appErr))
	require.NotContains(t, appErr.Message, "all")

	// Exactly 32 characters is accepted.
	_, err = parsePayoutBody(with("amount", strings.Repeat("0", 28)+"1.50"))
	require.NoError(t, err)
}

// createRepo records creates and serves stored rows for the gate-open
// handler tests.
type createRepo struct {
	service.OwnerPayoutRepository
	dest    *service.OwnerPayoutDestination
	creates []service.OwnerPayoutCreateInput
	stored  service.OwnerPayoutRequest
	revoked []int64
}

func (r *createRepo) GetPayoutRequestByKey(context.Context, int64, string) (*service.OwnerPayoutRequest, error) {
	return nil, service.ErrOwnerPayoutNotFound
}

func (r *createRepo) CurrentDestination(context.Context, int64, string, string) (*service.OwnerPayoutDestination, time.Time, error) {
	if r.dest == nil {
		return nil, time.Time{}, service.ErrOwnerPayoutNoDestination
	}
	return r.dest, time.Now(), nil
}

func (r *createRepo) CreatePayoutRequest(_ context.Context, in service.OwnerPayoutCreateInput) (*service.OwnerPayoutRequest, error) {
	r.creates = append(r.creates, in)
	rec := r.stored
	rec.RequestID = in.RequestID
	rec.Network, rec.Asset = in.Network, in.Asset
	return &rec, nil
}

func (r *createRepo) ListPayoutRequests(context.Context, service.OwnerPayoutRequestQuery) ([]service.OwnerPayoutRequest, error) {
	return []service.OwnerPayoutRequest{r.stored}, nil
}

func (r *createRepo) CancelPayoutRequest(context.Context, int64, int64) (*service.OwnerPayoutRequest, error) {
	rec := r.stored
	return &rec, nil
}

func (r *createRepo) RevokeDestination(_ context.Context, userID int64, network, asset string, expectedID int64) (*service.OwnerPayoutDestination, error) {
	r.revoked = append(r.revoked, expectedID)
	return &service.OwnerPayoutDestination{ID: expectedID, UserID: userID, Network: network, Asset: asset, Address: "0x5aAeb6053F3E94C9b9A09f33669435E7Ef1BeAed"}, nil
}

// newOpenPayoutsRouter: the admin switch owner_payout_enabled = open.
func newOpenPayoutsRouter(t *testing.T, repo *createRepo, open bool) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	svc := service.NewOwnerPayoutService(repo, payoutsSettings{off: !open}, nil, nil, nil, nil)
	h := NewMarketPayoutsHandler(svc)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 7})
		c.Next()
	})
	r.GET("/hosted/payouts/config", h.Config)
	r.GET("/hosted/payouts", h.List)
	r.POST("/hosted/payouts", h.Create)
	r.POST("/hosted/payouts/:id/cancel", h.Cancel)
	r.POST("/hosted/payouts/destinations/revoke", h.RevokeDestination)
	return r
}

func serve(r *gin.Engine, method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(method, path, bytes.NewBufferString(body)))
	return w
}

func storedPayout(status string) service.OwnerPayoutRequest {
	threshold, note, admin := "200.00", "checked", int64(3)
	r := service.OwnerPayoutRequest{ID: 5, OwnerUserID: 7, RequestID: payoutTestRequestID, Network: "arbitrum-one", Asset: "USDC",
		Address: "0x5aAeb6053F3E94C9b9A09f33669435E7Ef1BeAed", AmountCents: 25000, Status: status,
		DestinationID: 41, ApprovalThresholdAtCreate: &threshold}
	if status != service.OwnerPayoutStatusPendingApproval {
		approved := service.OwnerPayoutDecisionApproved
		r.ApprovalDecision, r.DecisionNote, r.DecidedByAdminID, r.DecidedByAdminEmail = &approved, &note, &admin, "admin@example.com"
	}
	return r
}

// requireOwnerView checks the raw JSON of one owner request view: the
// projected status, can_cancel, and nothing about quotas or the approval.
func requireOwnerView(t *testing.T, raw json.RawMessage, status string, canCancel bool) {
	t.Helper()
	var m map[string]any
	require.NoError(t, json.Unmarshal(raw, &m))
	require.Equal(t, status, m["status"])
	require.Equal(t, canCancel, m["can_cancel"])
	for k := range m {
		for _, leak := range []string{"quota", "threshold", "approv", "decision", "decided", "note", "admin"} {
			require.NotContains(t, k, leak)
		}
	}
	require.NotContains(t, string(raw), "200.00")
	require.NotContains(t, string(raw), "checked")
}

func TestMarketPayoutsCreateGateOpen(t *testing.T) {
	offerArbitrumForTest(t)
	repo := &createRepo{dest: &service.OwnerPayoutDestination{ID: 41, Network: "arbitrum-one", Asset: "USDT", Address: "0x5aAeb6053F3E94C9b9A09f33669435E7Ef1BeAed"},
		stored: storedPayout(service.OwnerPayoutStatusPendingApproval)}
	r := newOpenPayoutsRouter(t, repo, true)

	w := serve(r, http.MethodPost, "/hosted/payouts", jsonBody(t, validPayoutBody()))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Len(t, repo.creates, 1)
	require.Equal(t, int64(41), repo.creates[0].ExpectedDestinationID)
	require.Equal(t, int64(1250), repo.creates[0].Amount.Cents)
	var body struct {
		Data json.RawMessage `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	requireOwnerView(t, body.Data, service.OwnerPayoutViewStatusProcessing, true)
	var created map[string]any
	require.NoError(t, json.Unmarshal(body.Data, &created))
	require.Equal(t, "USDT", created["asset"])

	// A stale version is rejected before the repository write.
	stale := validPayoutBody()
	stale["destination_id"] = 40
	w = serve(r, http.MethodPost, "/hosted/payouts", jsonBody(t, stale))
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "OWNER_PAYOUT_DESTINATION_CHANGED")
	// An invalid body never reaches the service.
	w = serve(r, http.MethodPost, "/hosted/payouts", `{"request_id":"`+payoutTestRequestID+`","network":"arbitrum-one","asset":"USDT","amount":"10"}`)
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), "OWNER_PAYOUT_INVALID_REQUEST")
	require.Len(t, repo.creates, 1)

	// Config reports the same gate.
	w = serve(r, http.MethodGet, "/hosted/payouts/config", "")
	require.Contains(t, w.Body.String(), `"requests_open":true`)
	w = serve(newOpenPayoutsRouter(t, repo, false), http.MethodGet, "/hosted/payouts/config", "")
	require.Contains(t, w.Body.String(), `"requests_open":false`)
}

// Closed (admin switch off): even a perfect body is answered NOT_AVAILABLE
// and never parsed or passed on.
func TestMarketPayoutsCreateClosedBeforeBody(t *testing.T) {
	repo := &createRepo{dest: &service.OwnerPayoutDestination{ID: 41, Network: "arbitrum-one", Asset: "USDT"}, stored: storedPayout(service.OwnerPayoutStatusQueued)}
	r := newOpenPayoutsRouter(t, repo, false)
	for _, body := range []string{jsonBody(t, validPayoutBody()), `{"memo":1}`, ``} {
		w := serve(r, http.MethodPost, "/hosted/payouts", body)
		require.Equal(t, http.StatusForbidden, w.Code)
		require.Contains(t, w.Body.String(), "OWNER_PAYOUT_NOT_AVAILABLE")
	}
	require.Empty(t, repo.creates)

	// Without a signed-in user: 401 before the gate.
	gin.SetMode(gin.TestMode)
	h := NewMarketPayoutsHandler(service.NewOwnerPayoutService(repo, payoutsSettings{}, nil, nil, nil, nil)) // switch on
	anon := gin.New()
	anon.POST("/hosted/payouts", h.Create)
	w := serve(anon, http.MethodPost, "/hosted/payouts", jsonBody(t, validPayoutBody()))
	require.Equal(t, http.StatusUnauthorized, w.Code)
}

// Every handler that serializes the owner request view projects it the
// same way (pending approval = processing and cancellable) and carries no
// quota or approval field; the config carries the minimum only.
func TestMarketPayoutsRequestViewInJSON(t *testing.T) {
	for _, c := range []struct {
		stored    string
		status    string
		canCancel bool
	}{
		{service.OwnerPayoutStatusPendingApproval, service.OwnerPayoutViewStatusProcessing, true},
		{service.OwnerPayoutStatusQueued, service.OwnerPayoutStatusQueued, true},
		{service.OwnerPayoutStatusSigned, service.OwnerPayoutStatusSigned, false},
	} {
		repo := &createRepo{stored: storedPayout(c.stored)}
		r := newOpenPayoutsRouter(t, repo, false)

		w := serve(r, http.MethodGet, "/hosted/payouts", "")
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var page struct {
			Data struct {
				Items []json.RawMessage `json:"items"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page))
		require.Len(t, page.Data.Items, 1)
		requireOwnerView(t, page.Data.Items[0], c.status, c.canCancel)

		w = serve(r, http.MethodPost, "/hosted/payouts/5/cancel", "")
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var one struct {
			Data json.RawMessage `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &one))
		requireOwnerView(t, one.Data, c.status, c.canCancel)
	}
	w := serve(newOpenPayoutsRouter(t, &createRepo{}, true), http.MethodGet, "/hosted/payouts/config", "")
	require.Equal(t, http.StatusOK, w.Code)
	for _, gone := range []string{"max_usd", "daily_cap_usd", "threshold", "approval"} {
		require.NotContains(t, w.Body.String(), gone)
	}
	require.Contains(t, w.Body.String(), `"min_usd":"10.00"`)
}

func ptrStr(v string) *string { return &v }

func TestMarketPayoutsRevokeRequiresDestinationID(t *testing.T) {
	repo := &createRepo{}
	r := newOpenPayoutsRouter(t, repo, false)
	for _, body := range []string{
		`{"network":"arbitrum-one","asset":"USDC","password":"x"}`,
		`{"network":"arbitrum-one","asset":"USDC","destination_id":0,"password":"x"}`,
		`{"network":"arbitrum-one","asset":"USDC","destination_id":-1,"password":"x"}`,
		`{"network":"arbitrum-one","asset":"USDC","destination_id":"12","password":"x"}`,
		`not json`,
	} {
		w := serve(r, http.MethodPost, "/hosted/payouts/destinations/revoke", body)
		require.Equal(t, http.StatusBadRequest, w.Code, body)
		require.Contains(t, w.Body.String(), "OWNER_PAYOUT_INVALID_REQUEST", body)
	}
	require.Empty(t, repo.revoked)
}

// Solana USDT only (the real offer): an Arbitrum One body is refused at
// parse time with the asset code; a Solana USDT body parses.
func TestParseCreatePayoutRequestSolanaOnly(t *testing.T) {
	_, err := parsePayoutBody(jsonBody(t, validPayoutBody()))
	require.Equal(t, "OWNER_PAYOUT_INVALID_ASSET", payoutErrCode(err))
	sol := validPayoutBody()
	sol["network"] = "solana-mainnet"
	got, err := parsePayoutBody(jsonBody(t, sol))
	require.NoError(t, err)
	require.Equal(t, "solana-mainnet", got.Network)
	require.Equal(t, "USDT", got.Asset)
	sol["asset"] = "USDC"
	_, err = parsePayoutBody(jsonBody(t, sol))
	require.Equal(t, "OWNER_PAYOUT_INVALID_ASSET", payoutErrCode(err))
}
