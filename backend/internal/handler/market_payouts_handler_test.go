//go:build unit

package handler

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

// payoutsRepo fails the test on any write that would create a payout debit.
type payoutsRepo struct {
	service.OwnerPayoutRepository
	t       *testing.T
	cancels []int64
	listed  []int64
}

func (r *payoutsRepo) CreatePayoutRequest(context.Context, service.OwnerPayoutCreateInput) (*service.OwnerPayoutRequest, error) {
	r.t.Fatal("POST /hosted/payouts reached the repository in BE-1")
	return nil, nil
}

func (r *payoutsRepo) CancelPayoutRequest(_ context.Context, owner, id int64) (*service.OwnerPayoutRequest, error) {
	r.cancels = append(r.cancels, owner, id)
	return &service.OwnerPayoutRequest{ID: id, OwnerUserID: owner, Status: service.OwnerPayoutStatusCancelled, AmountCents: 1000}, nil
}

func (r *payoutsRepo) ListPayoutRequests(_ context.Context, q service.OwnerPayoutRequestQuery) ([]service.OwnerPayoutRequest, error) {
	r.listed = append(r.listed, q.OwnerUserID)
	return []service.OwnerPayoutRequest{}, nil
}

type payoutsSettings struct{ service.SettingRepository }

func (payoutsSettings) GetMultiple(context.Context, []string) (map[string]string, error) {
	// Even with the payer switch on, BE-1 keeps requests closed.
	return map[string]string{service.SettingKeyOwnerPayoutEnabled: "true"}, nil
}

func newPayoutsRouter(repo *payoutsRepo, userID int64) *gin.Engine {
	gin.SetMode(gin.TestMode)
	svc := service.NewOwnerPayoutService(repo, payoutsSettings{}, nil, nil, nil, nil)
	h := NewMarketPayoutsHandler(svc)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: userID})
		c.Next()
	})
	r.GET("/hosted/payouts/config", h.Config)
	r.GET("/hosted/payouts", h.List)
	r.POST("/hosted/payouts", h.Create)
	r.POST("/hosted/payouts/:id/cancel", h.Cancel)
	return r
}

func TestMarketPayoutsCreateIsClosedInBE1(t *testing.T) {
	require.False(t, payoutRequestsOpen, "BE-1 must not open payout requests")
	repo := &payoutsRepo{t: t}
	for _, body := range []string{
		`{"request_id":"9f1c2b9e-6f00-4e43-9c5a-111111111111","network":"arbitrum-one","asset":"USDC","amount":"10","destination_id":3}`,
		`{"request_id":"9f1c2b9e-6f00-4e43-9c5a-111111111111","network":"arbitrum-one","asset":"USDC","amount":"10"}`,
		`{"request_id":"9f1c2b9e-6f00-4e43-9c5a-111111111111","network":"solana-mainnet","asset":"USDT","amount":"all"}`,
		`not json`,
		strings.Repeat("x", 1<<20),
	} {
		w := httptest.NewRecorder()
		newPayoutsRouter(repo, 7).ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/hosted/payouts", bytes.NewBufferString(body)))
		require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
		require.Contains(t, w.Body.String(), "OWNER_PAYOUT_NOT_AVAILABLE")
	}

	w := httptest.NewRecorder()
	newPayoutsRouter(repo, 7).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/hosted/payouts/config", nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var body struct {
		Data service.OwnerPayoutConfigView `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.False(t, body.Data.RequestsOpen)
	require.Equal(t, "10.00", body.Data.MinUSD)
	require.Equal(t, "200.00", body.Data.MaxUSD)
	require.Equal(t, "300.00", body.Data.DailyCapUSD)
	require.Equal(t, []string{"arbitrum-one", "solana-mainnet"}, body.Data.Networks)
	require.Equal(t, []string{"USDT"}, body.Data.Assets, "USDT only on every payout network")

	// Cancel and list work on the caller's own rows.
	w = httptest.NewRecorder()
	newPayoutsRouter(repo, 8).ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/hosted/payouts/42/cancel", nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, []int64{8, 42}, repo.cancels)
	w = httptest.NewRecorder()
	newPayoutsRouter(repo, 8).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/hosted/payouts?owner_user_id=7", nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, []int64{8}, repo.listed)
	for _, path := range []string{"/hosted/payouts/0/cancel", "/hosted/payouts/x/cancel"} {
		w = httptest.NewRecorder()
		newPayoutsRouter(repo, 8).ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, nil))
		require.Equal(t, http.StatusNotFound, w.Code, path)
	}
}
