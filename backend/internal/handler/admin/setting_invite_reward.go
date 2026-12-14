package admin

import (
	"fmt"
	"math"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/shopspring/decimal"
)

// inviteRewardSettingsRequest: nil = keep the stored value. invite_reward_since
// is read-only and not accepted.
type inviteRewardSettingsRequest struct {
	InviteRewardEnabled           *bool    `json:"invite_reward_enabled"`
	InviteRewardAmountUSD         *float64 `json:"invite_reward_amount_usd"`
	InviteRewardThresholdUSD      *float64 `json:"invite_reward_threshold_usd"`
	InviteRewardInviterMonthlyCap *int     `json:"invite_reward_inviter_monthly_cap"`
}

func (r *inviteRewardSettingsRequest) inviteRewardPresent() bool {
	return r.InviteRewardEnabled != nil || r.InviteRewardAmountUSD != nil ||
		r.InviteRewardThresholdUSD != nil || r.InviteRewardInviterMonthlyCap != nil
}

// resolveInviteRewardSettings merges the request into the stored values and
// validates the result. A non-empty string is the 400 message.
func resolveInviteRewardSettings(req *inviteRewardSettingsRequest, prev *service.SystemSettings) (service.InviteRewardSettings, string) {
	v := prev.InviteReward
	if req.InviteRewardEnabled != nil {
		v.Enabled = *req.InviteRewardEnabled
	}
	if req.InviteRewardAmountUSD != nil {
		a := *req.InviteRewardAmountUSD
		if math.IsNaN(a) || math.IsInf(a, 0) || !service.ValidInviteRewardAmountUSD(decimal.NewFromFloat(a)) {
			return v, fmt.Sprintf("invite_reward_amount_usd must be above 0 and at most %s with at most 2 decimal places", service.MaxInviteRewardAmountUSD.String())
		}
		v.AmountUSD = decimal.NewFromFloat(a)
	}
	if req.InviteRewardThresholdUSD != nil {
		a := *req.InviteRewardThresholdUSD
		if math.IsNaN(a) || math.IsInf(a, 0) || !service.ValidInviteRewardThresholdUSD(decimal.NewFromFloat(a)) {
			return v, fmt.Sprintf("invite_reward_threshold_usd must be between 0 and %s with at most 2 decimal places", service.MaxInviteRewardThresholdUSD.String())
		}
		v.ThresholdUSD = decimal.NewFromFloat(a)
	}
	if req.InviteRewardInviterMonthlyCap != nil {
		n := *req.InviteRewardInviterMonthlyCap
		if n < 1 || n > service.MaxInviteRewardInviterCap {
			return v, fmt.Sprintf("invite_reward_inviter_monthly_cap must be between 1 and %d", service.MaxInviteRewardInviterCap)
		}
		v.InviterCap = n
	}
	return v, ""
}

func diffInviteRewardSettings(before, after *service.SystemSettings) []string {
	b, a := before.InviteReward, after.InviteReward
	var changed []string
	if b.Enabled != a.Enabled {
		changed = append(changed, "invite_reward_enabled")
	}
	if !b.AmountUSD.Equal(a.AmountUSD) {
		changed = append(changed, "invite_reward_amount_usd")
	}
	if !b.ThresholdUSD.Equal(a.ThresholdUSD) {
		changed = append(changed, "invite_reward_threshold_usd")
	}
	if b.InviterCap != a.InviterCap {
		changed = append(changed, "invite_reward_inviter_monthly_cap")
	}
	return changed
}
