package service

import (
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

// Invite reward settings (migration 147). Default: switch off.
//
// invite_reward_since is not an admin setting: the database stamps it the
// first time invite_reward_enabled is stored as 'true' (trigger in migration
// 147) and nothing else ever writes it. The bulk settings save leaves it alone.
const (
	SettingKeyInviteRewardEnabled           = "invite_reward_enabled"
	SettingKeyInviteRewardAmountUSD         = "invite_reward_amount_usd"
	SettingKeyInviteRewardThresholdUSD      = "invite_reward_threshold_usd"
	SettingKeyInviteRewardInviterMonthlyCap = "invite_reward_inviter_monthly_cap"
	SettingKeyInviteRewardSince             = "invite_reward_since"
)

const (
	DefaultInviteRewardInviterCap = 10
	MaxInviteRewardInviterCap     = 1000
	// InviteRewardWindow is the rolling window of the inviter cap.
	InviteRewardWindow     = 30 * 24 * time.Hour
	InviteRewardWindowDays = 30
)

var (
	DefaultInviteRewardAmountUSD    = decimal.NewFromInt(1)
	DefaultInviteRewardThresholdUSD = decimal.New(5, -1)
	MaxInviteRewardAmountUSD        = decimal.NewFromInt(100)
	MaxInviteRewardThresholdUSD     = decimal.NewFromInt(1000)
)

// InviteRewardSettings is the parsed settings block. A missing or invalid
// stored value means its default; Since is nil until the switch was first
// turned on.
type InviteRewardSettings struct {
	Enabled      bool
	AmountUSD    decimal.Decimal
	ThresholdUSD decimal.Decimal
	InviterCap   int
	Since        *time.Time
}

// InviteRewardSettingKeys are the settings rows the feature reads (since included).
func InviteRewardSettingKeys() []string {
	return []string{
		SettingKeyInviteRewardEnabled,
		SettingKeyInviteRewardAmountUSD,
		SettingKeyInviteRewardThresholdUSD,
		SettingKeyInviteRewardInviterMonthlyCap,
		SettingKeyInviteRewardSince,
	}
}

// ParseInviteRewardSettings turns stored values into settings.
func ParseInviteRewardSettings(values map[string]string) InviteRewardSettings {
	out := InviteRewardSettings{
		Enabled:      values[SettingKeyInviteRewardEnabled] == "true",
		AmountUSD:    parseInviteRewardDecimal(values[SettingKeyInviteRewardAmountUSD], ValidInviteRewardAmountUSD, DefaultInviteRewardAmountUSD),
		ThresholdUSD: parseInviteRewardDecimal(values[SettingKeyInviteRewardThresholdUSD], ValidInviteRewardThresholdUSD, DefaultInviteRewardThresholdUSD),
		InviterCap:   parseBoundedIntSetting(values[SettingKeyInviteRewardInviterMonthlyCap], 1, MaxInviteRewardInviterCap, DefaultInviteRewardInviterCap),
	}
	if raw := strings.TrimSpace(values[SettingKeyInviteRewardSince]); raw != "" {
		if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
			t = t.UTC()
			out.Since = &t
		}
	}
	return out
}

// ValidInviteRewardAmountUSD: 0 < v ≤ MaxInviteRewardAmountUSD, at most two decimals.
func ValidInviteRewardAmountUSD(v decimal.Decimal) bool {
	return v.IsPositive() && !v.GreaterThan(MaxInviteRewardAmountUSD) && v.Equal(v.Truncate(2))
}

// ValidInviteRewardThresholdUSD: 0 ≤ v ≤ MaxInviteRewardThresholdUSD, at most two decimals.
func ValidInviteRewardThresholdUSD(v decimal.Decimal) bool {
	return !v.IsNegative() && !v.GreaterThan(MaxInviteRewardThresholdUSD) && v.Equal(v.Truncate(2))
}

func parseInviteRewardDecimal(raw string, valid func(decimal.Decimal) bool, def decimal.Decimal) decimal.Decimal {
	v, err := decimal.NewFromString(strings.TrimSpace(raw))
	if err != nil || !valid(v) {
		return def
	}
	return v
}

func applyInviteRewardSystemSettings(out *SystemSettings, values map[string]string) {
	out.InviteReward = ParseInviteRewardSettings(values)
}

// inviteRewardSettingUpdates writes the four admin values back, re-validated,
// only when the request carried one of them (a save of other settings from a
// stale page can then never flip the switch). Since is never written here.
func inviteRewardSettingUpdates(settings *SystemSettings, updates map[string]string) {
	if !settings.InviteRewardWrite {
		return
	}
	in := settings.InviteReward
	parsed := ParseInviteRewardSettings(map[string]string{
		SettingKeyInviteRewardEnabled:           strconv.FormatBool(in.Enabled),
		SettingKeyInviteRewardAmountUSD:         in.AmountUSD.String(),
		SettingKeyInviteRewardThresholdUSD:      in.ThresholdUSD.String(),
		SettingKeyInviteRewardInviterMonthlyCap: strconv.Itoa(in.InviterCap),
	})
	updates[SettingKeyInviteRewardEnabled] = strconv.FormatBool(parsed.Enabled)
	updates[SettingKeyInviteRewardAmountUSD] = parsed.AmountUSD.String()
	updates[SettingKeyInviteRewardThresholdUSD] = parsed.ThresholdUSD.String()
	updates[SettingKeyInviteRewardInviterMonthlyCap] = strconv.Itoa(parsed.InviterCap)
}
