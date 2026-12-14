package dto

import (
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// InviteRewardSettings are the admin settings, embedded (flattened) into
// SystemSettings. InviteRewardSince is read-only: the database stamps it the
// first time the switch is turned on (null until then).
type InviteRewardSettings struct {
	InviteRewardEnabled           bool       `json:"invite_reward_enabled"`
	InviteRewardAmountUSD         float64    `json:"invite_reward_amount_usd"`
	InviteRewardThresholdUSD      float64    `json:"invite_reward_threshold_usd"`
	InviteRewardInviterMonthlyCap int        `json:"invite_reward_inviter_monthly_cap"`
	InviteRewardSince             *time.Time `json:"invite_reward_since"`
}

// Amounts have at most two decimals, so float64 carries them exactly in
// their shortest form.
func InviteRewardSettingsFromService(s *service.SystemSettings) InviteRewardSettings {
	in := s.InviteReward
	return InviteRewardSettings{
		InviteRewardEnabled:           in.Enabled,
		InviteRewardAmountUSD:         in.AmountUSD.InexactFloat64(),
		InviteRewardThresholdUSD:      in.ThresholdUSD.InexactFloat64(),
		InviteRewardInviterMonthlyCap: in.InviterCap,
		InviteRewardSince:             in.Since,
	}
}
