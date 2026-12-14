//go:build unit

package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

type inviteRewardHandlerRepo struct {
	service.InviteRewardRepository
	settings map[string]string
	fail     bool
}

func (r *inviteRewardHandlerRepo) LoadSettings(context.Context) (map[string]string, error) {
	if r.fail {
		return nil, errors.New("db down")
	}
	return r.settings, nil
}
func (r *inviteRewardHandlerRepo) InviterCounts(context.Context, []int64) (map[int64]service.InviteRewardInviterCounts, error) {
	return map[int64]service.InviteRewardInviterCounts{7: {SlotsUsed: 2, GrantedRecent: 1, GrantedTotal: 4}}, nil
}
func (r *inviteRewardHandlerRepo) RewardsByInvitees(context.Context, []int64) (map[int64]service.InviteReward, error) {
	return map[int64]service.InviteReward{20: {InviteeUserID: 20, InviterStatus: service.InviteRewardStatusCapped}}, nil
}
func (r *inviteRewardHandlerRepo) InviteeInfo(context.Context, int64) (*service.InviteRewardInviteeInfo, error) {
	return &service.InviteRewardInviteeInfo{CreatedAt: time.Now(), Status: service.StatusActive}, nil
}
func (r *inviteRewardHandlerRepo) WalletSpend(context.Context, int64) (decimal.Decimal, error) {
	return decimal.Zero, nil
}

type inviteRewardCodesRepo struct{ inviteHandlerRepo }

func (r *inviteRewardCodesRepo) ListByOwner(_ context.Context, _ int64, p pagination.PaginationParams) ([]service.UserInviteCode, *pagination.PaginationResult, error) {
	return []service.UserInviteCode{
		{Code: "c1", Status: service.StatusUsed, InviteeUserID: 20, InviteeEmail: "ab@example.com"},
		{Code: "c2", Status: service.StatusUnused},
	}, &pagination.PaginationResult{Page: p.Page, PageSize: p.PageSize, Pages: 1, Total: 2}, nil
}

func TestUserInviteHandler_OverviewSerializesReward(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rewardRepo := &inviteRewardHandlerRepo{settings: map[string]string{
		service.SettingKeyInviteRewardEnabled:   "true",
		service.SettingKeyInviteRewardSince:     "2020-01-01T00:00:00Z",
		service.SettingKeyInviteRewardAmountUSD: "1",
	}}
	rewards := service.NewInviteRewardService(nil, nil, rewardRepo, nil, nil, nil, nil)
	svc := service.ProvideUserInviteService(&inviteRewardCodesRepo{}, service.NewSettingService(inviteHandlerSettingRepo{values: map[string]string{}}, &config.Config{}), rewards)
	h := NewUserInviteHandler(svc)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 7})
		c.Next()
	})
	r.GET("/invites", h.Overview)

	get := func() map[string]any {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/invites", nil))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.NotContains(t, w.Body.String(), "invitee_user_id", "the invitee id never leaves the server")
		var body struct {
			Data map[string]any `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		return body.Data
	}

	data := get()
	reward, ok := data["reward"].(map[string]any)
	require.True(t, ok, "reward block present")
	require.Equal(t, true, reward["enabled"])
	require.EqualValues(t, 1, reward["amount_usd"])
	require.EqualValues(t, 0.5, reward["threshold_usd"])
	require.EqualValues(t, 10, reward["inviter_cap"])
	require.EqualValues(t, 30, reward["window_days"])
	require.EqualValues(t, 2, reward["slots_used"])
	require.EqualValues(t, 4, reward["granted_total"])
	require.Equal(t, "none", reward["mine"])
	codes := data["codes"].([]any)
	require.Equal(t, "capped", codes[0].(map[string]any)["reward_status"])
	_, has := codes[1].(map[string]any)["reward_status"]
	require.False(t, has, "unused codes carry no reward status")

	// A failed reward read: the page still loads, the block and the per-code states are absent (unknown).
	rewardRepo.fail = true
	data = get()
	_, has = data["reward"]
	require.False(t, has)
	codes = data["codes"].([]any)
	_, has = codes[0].(map[string]any)["reward_status"]
	require.False(t, has)
}
