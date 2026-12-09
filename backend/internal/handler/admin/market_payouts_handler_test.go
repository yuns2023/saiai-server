//go:build unit

package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type payoutSettingsRepo struct {
	service.OwnerPayoutRepository
	store *payoutSettingStore
}

func (r payoutSettingsRepo) UpdatePayoutSettings(ctx context.Context, values map[string]string) error {
	return r.store.SetMultiple(ctx, values)
}

type payoutSettingStore struct {
	service.SettingRepository
	values map[string]string
	writes int
}

func (s *payoutSettingStore) GetMultiple(context.Context, []string) (map[string]string, error) {
	return s.values, nil
}

func (s *payoutSettingStore) SetMultiple(_ context.Context, in map[string]string) error {
	s.writes++
	for k, v := range in {
		s.values[k] = v
	}
	return nil
}

func TestMarketPayoutsSettingsPutRequiresEveryField(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := &payoutSettingStore{values: map[string]string{service.SettingKeyOwnerPayoutEnabled: "true"}}
	h := NewMarketPayoutsHandler(service.NewOwnerPayoutService(payoutSettingsRepo{store: store}, store, nil, nil, nil, nil))
	r := gin.New()
	r.PUT("/s", h.PutSettings)
	put := func(body string) int {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/s", bytes.NewBufferString(body)))
		return w.Code
	}
	for _, body := range []string{
		`{"min_usd":"10","approval_threshold_usd":"200"}`,
		`{"enabled":null,"min_usd":"10","approval_threshold_usd":"200"}`,
		`{"enabled":true,"approval_threshold_usd":"200"}`,
		`{"enabled":true,"min_usd":"10"}`,
		`{"enabled":true,"min_usd":"1e1","approval_threshold_usd":"200"}`,
		`{"enabled":true,"min_usd":"10.001","approval_threshold_usd":"200"}`,
		`{"enabled":true,"min_usd":"300","approval_threshold_usd":"200"}`,
		`{"enabled":true,"min_usd":"10","approval_threshold_usd":"100000.01"}`,
		// The removed caps are refused clearly, never silently dropped.
		`{"enabled":true,"min_usd":"10","approval_threshold_usd":"200","max_usd":"200"}`,
		`{"enabled":true,"min_usd":"10","approval_threshold_usd":"200","daily_cap_usd":"300"}`,
		`{"enabled":true,"min_usd":"10","max_usd":"200","daily_cap_usd":"300"}`,
		`{"enabled":true,"min_usd":"10","approval_threshold_usd":"200"} {}`,
	} {
		require.Equal(t, http.StatusBadRequest, put(body), body)
	}
	require.Zero(t, store.writes)
	require.Equal(t, "true", store.values[service.SettingKeyOwnerPayoutEnabled], "a rejected PUT never pauses the payer")
	require.Equal(t, http.StatusOK, put(`{"enabled":false,"min_usd":"12.5","approval_threshold_usd":"12.5"}`))
	require.Equal(t, "false", store.values[service.SettingKeyOwnerPayoutEnabled])
	require.Equal(t, "12.5", store.values[service.SettingKeyOwnerPayoutMinUSD])
	require.Equal(t, "12.5", store.values[service.SettingKeyOwnerPayoutApprovalThreshold])
	require.NotContains(t, store.values, "owner_payout_max_usd")
	require.NotContains(t, store.values, "owner_payout_daily_cap_usd")

	r.GET("/s", h.GetSettings)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/s", nil))
	require.JSONEq(t, `{"code":0,"message":"success","data":{"enabled":false,"min_usd":"12.50","approval_threshold_usd":"12.50"}}`, w.Body.String())
}

type payoutDecisionRepo struct {
	service.OwnerPayoutRepository
	calls []service.OwnerPayoutDecisionInput
	err   error
}

func (r *payoutDecisionRepo) DecidePayoutRequest(_ context.Context, in service.OwnerPayoutDecisionInput) (*service.OwnerPayoutRequest, error) {
	r.calls = append(r.calls, in)
	if r.err != nil {
		return nil, r.err
	}
	return &service.OwnerPayoutRequest{ID: in.RequestID, Status: service.OwnerPayoutStatusQueued, ApprovalDecision: &in.Decision,
		DecidedByAdminID: &in.AdminUserID}, nil
}

// Approve / reject: the actor is the signed-in administrator (never the
// body), the body is empty or {"note"}, and the repository's 409s pass
// through.
func TestMarketPayoutsDecision(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &payoutDecisionRepo{}
	h := NewMarketPayoutsHandler(service.NewOwnerPayoutService(repo, nil, nil, nil, nil, nil))
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 3})
		c.Next()
	})
	r.POST("/p/:id/approve", h.Approve)
	r.POST("/p/:id/reject", h.Reject)
	post := func(path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body)))
		return w
	}
	w := post("/p/12/approve", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"approval_decision":"approved"`)
	w = post("/p/12/reject", `{"note":"  not this one  "}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Len(t, repo.calls, 2)
	require.Equal(t, service.OwnerPayoutDecisionInput{AdminUserID: 3, RequestID: 12, Decision: service.OwnerPayoutDecisionApproved}, repo.calls[0])
	require.Equal(t, "not this one", *repo.calls[1].Note)
	require.Equal(t, int64(3), repo.calls[1].AdminUserID)

	for _, c := range []struct{ path, body, code string }{
		{"/p/0/approve", "", "OWNER_PAYOUT_NOT_FOUND"},
		{"/p/abc/approve", "", "OWNER_PAYOUT_NOT_FOUND"},
		{"/p/12/approve", `{"note":1}`, "OWNER_PAYOUT_INVALID_DECISION"},
		{"/p/12/approve", `{"admin_id":9}`, "OWNER_PAYOUT_INVALID_DECISION"},
		{"/p/12/approve", `not json`, "OWNER_PAYOUT_INVALID_DECISION"},
		{"/p/12/approve", `null`, "OWNER_PAYOUT_INVALID_DECISION"},
		{"/p/12/approve", ` null `, "OWNER_PAYOUT_INVALID_DECISION"},
		{"/p/12/approve", `[]`, "OWNER_PAYOUT_INVALID_DECISION"},
		{"/p/12/approve", `"note"`, "OWNER_PAYOUT_INVALID_DECISION"},
		{"/p/12/reject", `{"note":["x"]}`, "OWNER_PAYOUT_INVALID_DECISION"},
		{"/p/12/reject", `{"note":"` + strings.Repeat("x", 501) + `"}`, "OWNER_PAYOUT_INVALID_DECISION"},
	} {
		w := post(c.path, c.body)
		require.Contains(t, w.Body.String(), c.code, c.path+" "+c.body)
	}
	require.Len(t, repo.calls, 2, "invalid input never reaches the repository")

	for _, e := range []error{service.ErrOwnerPayoutDecisionConflict, service.ErrOwnerPayoutNotPendingApproval} {
		repo.err = e
		w := post("/p/12/reject", "")
		require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	}

	// Without a signed-in administrator nothing is decided.
	anon := gin.New()
	anon.POST("/p/:id/approve", h.Approve)
	repo.err = nil
	w = httptest.NewRecorder()
	anon.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/p/12/approve", nil))
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Len(t, repo.calls, 4)
}

type payoutDestinationsRepo struct {
	service.OwnerPayoutRepository
	rows []service.OwnerPayoutDestination
}

func (r payoutDestinationsRepo) ListDestinationVersions(context.Context, service.OwnerPayoutDestinationQuery) ([]service.OwnerPayoutDestination, error) {
	return r.rows, nil
}

// The admin address list carries owner_email (omitted when empty, like the
// request list).
func TestMarketPayoutsDestinationsOwnerEmail(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := payoutDestinationsRepo{rows: []service.OwnerPayoutDestination{
		{ID: 2, UserID: 7, Network: "arbitrum-one", Asset: "USDC", Address: "0x5aAeb6053F3E94C9b9A09f33669435E7Ef1BeAed", OwnerEmail: "owner@example.com"},
		{ID: 1, UserID: 8, Network: "arbitrum-one", Asset: "USDT", Address: "0x5aAeb6053F3E94C9b9A09f33669435E7Ef1BeAed"},
	}}
	h := NewMarketPayoutsHandler(service.NewOwnerPayoutService(repo, nil, nil, nil, nil, nil))
	r := gin.New()
	r.GET("/d", h.Destinations)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/d", nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var body struct {
		Data struct {
			Items []map[string]any `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Len(t, body.Data.Items, 2)
	require.Equal(t, "owner@example.com", body.Data.Items[0]["owner_email"])
	require.NotContains(t, body.Data.Items[1], "owner_email")
}
