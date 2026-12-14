package admin

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestUpdateSettings_InviteReward(t *testing.T) {
	h, _, repo, router := modelPriceHandlerFixture(t)
	router.PUT("/settings", h.UpdateSettings)
	router.GET("/settings", h.GetSettings)

	type rewardSettings struct {
		Enabled   bool    `json:"invite_reward_enabled"`
		Amount    float64 `json:"invite_reward_amount_usd"`
		Threshold float64 `json:"invite_reward_threshold_usd"`
		Cap       int     `json:"invite_reward_inviter_monthly_cap"`
		Since     *string `json:"invite_reward_since"`
	}
	var got struct {
		Data rewardSettings `json:"data"`
	}
	w := priceHandlerRequest(router, http.MethodGet, "/settings", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	require.Equal(t, rewardSettings{Enabled: false, Amount: 1, Threshold: 0.5, Cap: 10}, got.Data, "off by default, no start")
	require.Contains(t, w.Body.String(), `"invite_reward_since":null`, "the key is present (null), never missing")

	// A save without invite fields writes none of them.
	w = priceHandlerRequest(router, http.MethodPut, "/settings", map[string]any{"site_name": "x"})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	for _, k := range service.InviteRewardSettingKeys() {
		_, ok := repo.values[k]
		require.False(t, ok, k)
	}

	// The start is read-only: sent along, it is ignored.
	w = priceHandlerRequest(router, http.MethodPut, "/settings", map[string]any{
		"invite_reward_enabled": true, "invite_reward_amount_usd": 2.5, "invite_reward_threshold_usd": 0,
		"invite_reward_inviter_monthly_cap": 3, "invite_reward_since": "2000-01-01T00:00:00Z",
	})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, "true", repo.values[service.SettingKeyInviteRewardEnabled])
	require.Equal(t, "2.5", repo.values[service.SettingKeyInviteRewardAmountUSD])
	require.Equal(t, "0", repo.values[service.SettingKeyInviteRewardThresholdUSD])
	require.Equal(t, "3", repo.values[service.SettingKeyInviteRewardInviterMonthlyCap])
	_, wroteSince := repo.values[service.SettingKeyInviteRewardSince]
	require.False(t, wroteSince, "the bulk save never writes the start")
	got.Data = rewardSettings{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	require.Equal(t, rewardSettings{Enabled: true, Amount: 2.5, Threshold: 0, Cap: 3}, got.Data)

	// The stored start is shown.
	repo.values[service.SettingKeyInviteRewardSince] = "2026-12-13T08:00:00.5Z"
	w = priceHandlerRequest(router, http.MethodGet, "/settings", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	require.NotNil(t, got.Data.Since)
	require.Equal(t, "2026-12-13T08:00:00.5Z", *got.Data.Since)

	// Partial saves keep the other stored values.
	w = priceHandlerRequest(router, http.MethodPut, "/settings", map[string]any{"invite_reward_enabled": false})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, "false", repo.values[service.SettingKeyInviteRewardEnabled])
	require.Equal(t, "2.5", repo.values[service.SettingKeyInviteRewardAmountUSD])
	require.Equal(t, "3", repo.values[service.SettingKeyInviteRewardInviterMonthlyCap])
	require.Equal(t, "2026-12-13T08:00:00.5Z", repo.values[service.SettingKeyInviteRewardSince])

	for _, bad := range []map[string]any{
		{"invite_reward_amount_usd": 0},
		{"invite_reward_amount_usd": 1.005},
		{"invite_reward_amount_usd": 100.01},
		{"invite_reward_threshold_usd": -0.01},
		{"invite_reward_threshold_usd": 1000.01},
		{"invite_reward_inviter_monthly_cap": 0},
		{"invite_reward_inviter_monthly_cap": service.MaxInviteRewardInviterCap + 1},
	} {
		w = priceHandlerRequest(router, http.MethodPut, "/settings", bad)
		require.Equal(t, http.StatusBadRequest, w.Code, bad)
	}
	require.Equal(t, "2.5", repo.values[service.SettingKeyInviteRewardAmountUSD], "rejected requests change nothing")

	require.ElementsMatch(t,
		[]string{"invite_reward_enabled", "invite_reward_inviter_monthly_cap"},
		diffInviteRewardSettings(
			&service.SystemSettings{InviteReward: service.ParseInviteRewardSettings(map[string]string{})},
			&service.SystemSettings{InviteReward: service.ParseInviteRewardSettings(map[string]string{
				service.SettingKeyInviteRewardEnabled: "true", service.SettingKeyInviteRewardInviterMonthlyCap: "4",
				service.SettingKeyInviteRewardAmountUSD: "1.00",
			})},
		))
}
