//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestAdminService_InviteRewardRecordsCannotBeDeletedOrExpired(t *testing.T) {
	repo := &redeemRepoStub{codesByID: map[int64]*RedeemCode{
		1: {ID: 1, Type: RedeemTypeBalance, Status: StatusUnused},
		2: {ID: 2, Type: RedeemTypeInviteReward, Status: StatusUsed, Value: 1},
	}}
	svc := &adminServiceImpl{redeemCodeRepo: repo}

	require.ErrorIs(t, svc.DeleteRedeemCode(context.Background(), 2), ErrInviteRewardRecordImmutable)
	_, err := svc.ExpireRedeemCode(context.Background(), 2)
	require.ErrorIs(t, err, ErrInviteRewardRecordImmutable)
	deleted, err := svc.BatchDeleteRedeemCodes(context.Background(), []int64{1, 2})
	require.NoError(t, err)
	require.Equal(t, int64(1), deleted)
	require.Equal(t, []int64{1}, repo.deletedIDs, "the reward record is skipped")
	require.Empty(t, repo.updated)
}

func TestInviteRewardRecordType_NotAnAdminOperation(t *testing.T) {
	// Not an admin record: the user-facing history must not expose its notes as an admin note.
	require.False(t, IsAdminOperationRecordType(RedeemTypeInviteReward))
	require.False(t, IsRedeemPurchaseRecordType(RedeemTypeInviteReward))
	require.True(t, IsInviteRewardRecordType(RedeemTypeInviteReward))
}

func TestParseInviteRewardSettings(t *testing.T) {
	cfg := ParseInviteRewardSettings(map[string]string{})
	require.False(t, cfg.Enabled, "off by default")
	require.True(t, cfg.AmountUSD.Equal(decimal.NewFromInt(1)))
	require.True(t, cfg.ThresholdUSD.Equal(decimal.RequireFromString("0.5")))
	require.Equal(t, 10, cfg.InviterCap)
	require.Nil(t, cfg.Since)

	cfg = ParseInviteRewardSettings(map[string]string{
		SettingKeyInviteRewardEnabled:           "true",
		SettingKeyInviteRewardAmountUSD:         "0",     // not positive → default
		SettingKeyInviteRewardThresholdUSD:      "0.001", // finer than a cent → default
		SettingKeyInviteRewardInviterMonthlyCap: "0",     // below 1 → default
		SettingKeyInviteRewardSince:             "2026-12-13T08:00:00.123456Z",
	})
	require.True(t, cfg.Enabled)
	require.True(t, cfg.AmountUSD.Equal(decimal.NewFromInt(1)))
	require.True(t, cfg.ThresholdUSD.Equal(decimal.RequireFromString("0.5")))
	require.Equal(t, 10, cfg.InviterCap)
	require.NotNil(t, cfg.Since)
	require.True(t, cfg.Since.Equal(time.Date(2026, 12, 13, 8, 0, 0, 123456000, time.UTC)))

	require.Nil(t, ParseInviteRewardSettings(map[string]string{SettingKeyInviteRewardSince: "junk"}).Since)
}

func TestInviteRewardSettingUpdates_NeverWritesSince(t *testing.T) {
	settings := &SystemSettings{InviteReward: InviteRewardSettings{
		Enabled: true, AmountUSD: decimal.NewFromInt(2), ThresholdUSD: decimal.NewFromInt(1), InviterCap: 5,
		Since: func() *time.Time { v := time.Now(); return &v }(),
	}}
	updates := map[string]string{}
	inviteRewardSettingUpdates(settings, updates)
	require.Empty(t, updates, "a save without invite_reward_* fields writes none of them")

	settings.InviteRewardWrite = true
	inviteRewardSettingUpdates(settings, updates)
	require.Equal(t, map[string]string{
		SettingKeyInviteRewardEnabled:           "true",
		SettingKeyInviteRewardAmountUSD:         "2",
		SettingKeyInviteRewardThresholdUSD:      "1",
		SettingKeyInviteRewardInviterMonthlyCap: "5",
	}, updates)
	require.NotContains(t, updates, SettingKeyInviteRewardSince)
}

type inviteRewardRepoFake struct {
	InviteRewardRepository
	settings map[string]string
	rows     map[int64]InviteReward
	info     map[int64]*InviteRewardInviteeInfo
	spend    decimal.Decimal
	counts   map[int64]InviteRewardInviterCounts
}

func (f *inviteRewardRepoFake) LoadSettings(context.Context) (map[string]string, error) {
	return f.settings, nil
}

func (f *inviteRewardRepoFake) RewardsByInvitees(_ context.Context, ids []int64) (map[int64]InviteReward, error) {
	out := map[int64]InviteReward{}
	for _, id := range ids {
		if r, ok := f.rows[id]; ok {
			out[id] = r
		}
	}
	return out, nil
}

func (f *inviteRewardRepoFake) InviteeInfo(_ context.Context, id int64) (*InviteRewardInviteeInfo, error) {
	return f.info[id], nil
}

func (f *inviteRewardRepoFake) WalletSpend(context.Context, int64) (decimal.Decimal, error) {
	return f.spend, nil
}

func (f *inviteRewardRepoFake) InviterCounts(_ context.Context, ids []int64) (map[int64]InviteRewardInviterCounts, error) {
	out := map[int64]InviteRewardInviterCounts{}
	for _, id := range ids {
		if c, ok := f.counts[id]; ok {
			out[id] = c
		}
	}
	return out, nil
}

func TestInviteRewardOverview_States(t *testing.T) {
	since := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	before, after := since.Add(-time.Hour), since.Add(time.Hour)
	inviter := int64(1)
	fake := &inviteRewardRepoFake{
		settings: map[string]string{
			SettingKeyInviteRewardEnabled: "true",
			SettingKeyInviteRewardSince:   since.Format(time.RFC3339Nano),
		},
		rows: map[int64]InviteReward{
			10: {InviteeUserID: 10, InviterStatus: InviteRewardStatusGranted},
			11: {InviteeUserID: 11, InviterStatus: InviteRewardStatusCapped},
			12: {InviteeUserID: 12, InviterStatus: InviteRewardStatusInviterInactive},
		},
		info:   map[int64]*InviteRewardInviteeInfo{100: {InvitedByUserID: &inviter, CreatedAt: after, Status: StatusActive}},
		spend:  decimal.RequireFromString("0.499"),
		counts: map[int64]InviteRewardInviterCounts{100: {SlotsUsed: 10, GrantedRecent: 9, GrantedTotal: 12}},
	}
	svc := &InviteRewardService{repo: fake}
	codes := []UserInviteCode{
		{Code: "a", Status: StatusUsed, InviteeUserID: 10},
		{Code: "b", Status: StatusUsed, InviteeUserID: 11},
		{Code: "c", Status: StatusUsed, InviteeUserID: 12},
		{Code: "d", Status: StatusUsed, InviteeUserID: 13, InviteeCreatedAt: after},
		{Code: "e", Status: StatusUsed, InviteeUserID: 14, InviteeCreatedAt: before},
		{Code: "f", Status: StatusUsed, InviteeUserID: 15, InviteeCreatedAt: after, InviteeDeleted: true},
		{Code: "g", Status: StatusUnused},
	}
	out, err := svc.Overview(context.Background(), 100, codes)
	require.NoError(t, err)
	require.True(t, out.Enabled)
	require.Equal(t, 1.0, out.AmountUSD)
	require.Equal(t, 0.5, out.ThresholdUSD)
	require.Equal(t, 10, out.InviterCap)
	require.Equal(t, 30, out.WindowDays)
	require.Equal(t, 10, out.SlotsUsed, "slots: granted + inviter_inactive")
	require.Equal(t, 9, out.Granted30d, "rewards actually received")
	require.Equal(t, 12, out.GrantedTotal)
	require.Equal(t, InviteRewardViewPending, out.Mine)
	require.NotNil(t, out.MySpentUSD)
	require.Equal(t, 0.49, *out.MySpentUSD, "rounded down: $0.499 never shows as $0.50")
	var got []string
	for _, c := range codes {
		got = append(got, c.RewardStatus)
	}
	require.Equal(t, []string{"granted", "capped", "inviter_inactive", "pending", "not_applicable", "not_applicable", ""}, got)

	// Switched off: settled rows still show; a sign-up that still counts is
	// "paused" (not pending, not "never"); before the start stays "never".
	fake.settings[SettingKeyInviteRewardEnabled] = "false"
	for i := range codes {
		codes[i].RewardStatus = ""
	}
	out, err = svc.Overview(context.Background(), 100, codes)
	require.NoError(t, err)
	require.False(t, out.Enabled)
	require.Equal(t, InviteRewardViewPaused, out.Mine)
	require.NotNil(t, out.MySpentUSD)
	got = got[:0]
	for _, c := range codes {
		got = append(got, c.RewardStatus)
	}
	require.Equal(t, []string{"granted", "capped", "inviter_inactive", "paused", "not_applicable", "not_applicable", ""}, got)

	// No start stamped (never turned on): never counts, pending or paused.
	fake.settings = map[string]string{SettingKeyInviteRewardEnabled: "true"}
	codes = []UserInviteCode{{Code: "d", Status: StatusUsed, InviteeUserID: 13, InviteeCreatedAt: after}}
	out, err = svc.Overview(context.Background(), 100, codes)
	require.NoError(t, err)
	require.Equal(t, InviteRewardViewNone, out.Mine)
	require.Equal(t, "not_applicable", codes[0].RewardStatus)

	// The signed-in user's own settled row.
	fake.rows[100] = InviteReward{InviteeUserID: 100, InviterStatus: InviteRewardStatusCapped}
	out, err = svc.Overview(context.Background(), 100, nil)
	require.NoError(t, err)
	require.Equal(t, InviteRewardStatusCapped, out.Mine)
	fake.rows[100] = InviteReward{InviteeUserID: 100, InviterStatus: InviteRewardStatusInviterInactive}
	out, err = svc.Overview(context.Background(), 100, nil)
	require.NoError(t, err)
	require.Equal(t, InviteRewardViewPaid, out.Mine)
}
