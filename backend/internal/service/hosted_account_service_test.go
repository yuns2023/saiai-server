//go:build unit

package service

import (
	"context"
	"encoding/json"
	"math"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/stretchr/testify/require"
)

// Unimplemented embedded methods panic: these tests also catch accidental writes
// and any attempt to invoke an account query before authorization succeeds.
type hostedUsersStub struct {
	UserRepository
	user *User
}

func (r *hostedUsersStub) GetByID(context.Context, int64) (*User, error) { return r.user, nil }

type hostedGroupsStub struct {
	GroupRepository
	group  *Group
	groups []Group
}

func (r *hostedGroupsStub) GetByIDLite(context.Context, int64) (*Group, error) { return r.group, nil }
func (r *hostedGroupsStub) ListActive(context.Context) ([]Group, error)        { return r.groups, nil }

type hostedAccountsStub struct {
	AccountRepository
	rows    []Account
	groupID int64
	params  pagination.PaginationParams
}

func (r *hostedAccountsStub) ListHostedGroupAccounts(_ context.Context, params pagination.PaginationParams, groupID int64) ([]Account, *pagination.PaginationResult, error) {
	r.groupID = groupID
	r.params = params
	return r.rows, &pagination.PaginationResult{Total: int64(len(r.rows)), Page: params.Page, PageSize: params.PageSize, Pages: 1}, nil
}

func TestHostedAccountPermissionsAndRevocation(t *testing.T) {
	user := &User{ID: 1, Status: StatusActive, AllowedGroups: []int64{10}}
	group := &Group{ID: 10, Status: StatusActive, IsExclusive: true, ShowAccountQuota: true}
	u := &hostedUsersStub{user: user}
	g := &hostedGroupsStub{group: group}
	a := &hostedAccountsStub{rows: []Account{{ID: 2, Name: "Hosted", Status: StatusActive, Schedulable: true}}}
	svc := NewHostedAccountService(u, g, a, nil)
	params := pagination.PaginationParams{Page: 2, PageSize: 20}
	rows, page, err := svc.ListAccounts(context.Background(), 1, 10, params)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, int64(10), a.groupID)
	require.Equal(t, params, a.params)
	require.Equal(t, 2, page.Page)
	for _, change := range []struct {
		name  string
		apply func()
	}{
		{"grant removed", func() { user.AllowedGroups = nil }},
		{"different user", func() { user.AllowedGroups = []int64{11} }},
		{"visibility disabled", func() { group.ShowAccountQuota = false }},
		{"public group", func() { group.IsExclusive = false }},
		{"inactive group", func() { group.Status = "inactive" }},
		{"inactive user", func() { user.Status = "inactive" }},
		{"required level not hydrated", func() { id := int64(1); group.RequiredLevelID = &id }},
		{"insufficient level", func() { group.RequiredLevel = &AccessLevel{Rank: 5} }},
	} {
		t.Run(change.name, func(t *testing.T) {
			*user = User{ID: 1, Status: StatusActive, AllowedGroups: []int64{10}}
			*group = Group{ID: 10, Status: StatusActive, IsExclusive: true, ShowAccountQuota: true}
			change.apply()
			a.groupID = 0
			_, _, err := svc.ListAccounts(context.Background(), 1, 10, params)
			require.ErrorIs(t, err, ErrGroupNotFound)
			require.Zero(t, a.groupID)
		})
	}
}

func TestHostedAccountGroupListFiltersVisibility(t *testing.T) {
	user := &User{Status: StatusActive, AllowedGroups: []int64{1, 2, 3, 4}}
	groups := &hostedGroupsStub{groups: []Group{
		{ID: 1, Name: "Visible", Platform: PlatformAnthropic, Status: StatusActive, IsExclusive: true, ShowAccountQuota: true},
		{ID: 2, Status: StatusActive, IsExclusive: true},
		{ID: 3, Status: StatusActive, ShowAccountQuota: true},
		{ID: 4, Status: "inactive", IsExclusive: true, ShowAccountQuota: true},
		{ID: 5, Status: StatusActive, IsExclusive: true, ShowAccountQuota: true},
	}}
	svc := NewHostedAccountService(&hostedUsersStub{user: user}, groups, nil, nil)
	result, err := svc.ListGroups(context.Background(), 1)
	require.NoError(t, err)
	require.Equal(t, []HostedGroup{{ID: 1, Name: "Visible", Platform: PlatformAnthropic}}, result)
	user.AllowedGroups = nil
	result, err = svc.ListGroups(context.Background(), 1)
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Empty(t, result)
}

func TestHostedAccountClaudeSnapshotPreservesZeroAndExpiredData(t *testing.T) {
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	reset := now.Add(time.Hour)
	a := &Account{ID: 1, Name: "Hosted Claude", Platform: PlatformAnthropic, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, SessionWindowEnd: &reset,
		Extra:       map[string]any{"session_window_utilization": 0.0, "passive_usage_7d_utilization": json.Number("0.42"), "passive_usage_7d_reset": now.Add(24 * time.Hour).Unix(), "passive_usage_sampled_at": now.Add(-time.Minute).Format(time.RFC3339)},
		Credentials: map[string]any{"access_token": "TEST_ONLY_CREDENTIAL"}, ErrorMessage: "TEST_ONLY_PRIVATE_ERROR"}
	row := hostedAccountSnapshot(a, now)
	require.False(t, row.Stale)
	require.Len(t, row.Windows, 2)
	require.Zero(t, row.Windows[0].Utilization)
	require.Equal(t, 42.0, row.Windows[1].Utilization)
	encoded, err := json.Marshal(row)
	require.NoError(t, err)
	require.NotContains(t, string(encoded), "TEST_ONLY_CREDENTIAL")
	require.NotContains(t, string(encoded), "TEST_ONLY_PRIVATE_ERROR")
	require.NotContains(t, string(encoded), "credentials")
	require.NotContains(t, string(encoded), "extra")
	a.Extra["session_window_utilization"] = 0.75
	row = hostedAccountSnapshot(a, now.Add(2*time.Hour))
	require.True(t, row.Stale)
	require.True(t, row.Windows[0].Expired)
	require.Equal(t, 75.0, row.Windows[0].Utilization)
	// The snapshot's timestamp, rather than response time, remains authoritative.
	require.Equal(t, now.Add(-time.Minute), *row.UpdatedAt)
}

func TestHostedAccountMissingAndInvalidQuotaIsUnknown(t *testing.T) {
	now := time.Now()
	for _, value := range []any{nil, "invalid", "NaN", math.Inf(1), -0.1, 1.1, true} {
		a := &Account{Platform: PlatformAnthropic, Type: AccountTypeSetupToken, Extra: map[string]any{"session_window_utilization": value, "passive_usage_sampled_at": now.Format(time.RFC3339)}}
		row := hostedAccountSnapshot(a, now)
		require.Empty(t, row.Windows)
		require.True(t, row.Stale)
	}
	a := &Account{Platform: PlatformAnthropic, Type: AccountTypeSetupToken, SessionWindowStatus: "allowed_warning"}
	require.Empty(t, hostedAccountSnapshot(a, now).Windows, "do not estimate usage from scheduling status")
	a.Platform = PlatformGemini
	a.Type = AccountTypeOAuth
	require.Empty(t, hostedAccountSnapshot(a, now).Windows)
}

func TestHostedAccountCodexSnapshotUsesActualSampleTime(t *testing.T) {
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	sampled := now.Add(-time.Minute)
	a := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Extra: map[string]any{
		"codex_usage_updated_at": sampled.Format(time.RFC3339), "codex_5h_used_percent": "35", "codex_5h_reset_after_seconds": 600,
		"codex_7d_used_percent": 0.0, "codex_7d_reset_at": now.Add(time.Hour).Format(time.RFC3339),
	}}
	row := hostedAccountSnapshot(a, now)
	require.Len(t, row.Windows, 2)
	require.False(t, row.Stale)
	require.Equal(t, sampled.Add(10*time.Minute), *row.Windows[0].ResetsAt)
	require.Zero(t, row.Windows[1].Utilization)
	delete(a.Extra, "codex_usage_updated_at")
	row = hostedAccountSnapshot(a, now)
	require.Nil(t, row.UpdatedAt)
	require.Nil(t, row.Windows[0].ResetsAt)
	require.True(t, row.Stale)
	a.Extra["codex_usage_updated_at"] = now.Add(time.Hour).Format(time.RFC3339)
	require.Nil(t, hostedAccountSnapshot(a, now).UpdatedAt)
	a.Extra["codex_usage_updated_at"] = now.Add(-hostedQuotaFreshness).Format(time.RFC3339)
	require.True(t, hostedAccountSnapshot(a, now).Stale)
}

func TestHostedAccountStatusDoesNotExposeRawErrors(t *testing.T) {
	now := time.Now()
	future := now.Add(time.Hour)
	for _, tc := range []struct {
		account Account
		want    string
	}{
		{Account{Status: StatusError, ErrorMessage: "private"}, "needs_attention"},
		{Account{Status: "inactive"}, "paused"},
		{Account{Status: StatusActive, Schedulable: true, RateLimitResetAt: &future}, "rate_limited"},
		{Account{Status: StatusActive, Schedulable: true, TempUnschedulableUntil: &future}, "temporarily_unavailable"},
		{Account{Status: StatusActive, Schedulable: true}, "available"},
	} {
		require.Equal(t, tc.want, hostedAccountSnapshot(&tc.account, now).Status)
	}
}

func TestHostedAccountExhaustedQuotaRequiresFreshGlobalWindow(t *testing.T) {
	now := time.Now().UTC()
	reset := now.Add(time.Hour)
	a := &Account{Platform: PlatformAnthropic, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, SessionWindowEnd: &reset, Extra: map[string]any{
		"session_window_utilization": 1.0, "passive_usage_sampled_at": now.Format(time.RFC3339),
	}}
	require.Equal(t, "quota_exhausted", hostedAccountSnapshot(a, now).Status)
	require.Equal(t, "available", hostedAccountSnapshot(a, now.Add(hostedQuotaFreshness)).Status)
	delete(a.Extra, "session_window_utilization")
	a.Extra["passive_usage_7d_sonnet_utilization"] = 1.0
	require.Equal(t, "available", hostedAccountSnapshot(a, now).Status, "a model-scoped window does not exhaust all models")
}

func TestHostedAccountAntigravitySnapshot(t *testing.T) {
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	sampled := now.Add(-2 * time.Minute)
	reset5h := now.Add(3 * time.Hour)
	resetWk := now.Add(5 * 24 * time.Hour)

	a := &Account{
		ID:          11,
		Platform:    PlatformAntigravity,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: map[string]any{"_auth_version": int64(2)},
		Extra: map[string]any{
			passiveUsageAntigravityAuthVersionKey: int64(2),
			passiveUsageAntigravitySampledAtKey:   sampled.Format(time.RFC3339),
			passiveUsageAntigravityQuotaKey: map[string]any{
				"groups": []any{
					map[string]any{
						"display_name": "Claude / GPT",
						"buckets": []any{
							map[string]any{"bucket_id": "3p-weekly", "window": "weekly", "utilization": 45.5, "resets_at": resetWk.Format(time.RFC3339)},
							map[string]any{"bucket_id": "3p-5h", "window": "5h", "utilization": 0.0, "resets_at": reset5h.Format(time.RFC3339)},
						},
					},
					map[string]any{
						"display_name": "Gemini",
						"buckets": []any{
							map[string]any{"bucket_id": "gemini-weekly", "window": "weekly", "utilization": 20, "resets_at": resetWk.Format(time.RFC3339)},
							map[string]any{"bucket_id": "gemini-5h", "window": "5h", "utilization": "12.5", "resets_at": reset5h.Format(time.RFC3339)},
							map[string]any{"bucket_id": "unknown-bucket", "window": "5h", "utilization": 50},
						},
					},
				},
			},
		},
	}

	row := hostedAccountSnapshot(a, now)
	require.False(t, row.Stale)
	require.Equal(t, "available", row.Status)
	require.NotNil(t, row.UpdatedAt)
	require.Equal(t, sampled, *row.UpdatedAt)
	require.Len(t, row.Windows, 4)
	// Deterministic order: gemini 5h, gemini weekly, 3p 5h, 3p weekly.
	require.Equal(t, []string{"agy_gemini_5h", "agy_gemini_weekly", "agy_3p_5h", "agy_3p_weekly"}, []string{
		row.Windows[0].Key, row.Windows[1].Key, row.Windows[2].Key, row.Windows[3].Key,
	})
	require.Equal(t, 12.5, row.Windows[0].Utilization)
	require.Equal(t, 20.0, row.Windows[1].Utilization)
	require.Equal(t, 0.0, row.Windows[2].Utilization)
	require.Equal(t, 45.5, row.Windows[3].Utilization)
	require.Equal(t, reset5h, *row.Windows[0].ResetsAt)
	require.Equal(t, resetWk, *row.Windows[3].ResetsAt)

	// Single family exhausted (Gemini 100%, 3P 45.5%) stays available.
	a.Extra[passiveUsageAntigravityQuotaKey].(map[string]any)["groups"].([]any)[1].(map[string]any)["buckets"].([]any)[1].(map[string]any)["utilization"] = 100.0
	require.Equal(t, "available", hostedAccountSnapshot(a, now).Status)

	// Both families exhausted -> quota_exhausted when fresh, available when stale.
	a.Extra[passiveUsageAntigravityQuotaKey].(map[string]any)["groups"].([]any)[0].(map[string]any)["buckets"].([]any)[0].(map[string]any)["utilization"] = 100.0
	require.Equal(t, "quota_exhausted", hostedAccountSnapshot(a, now).Status)
	require.Equal(t, "available", hostedAccountSnapshot(a, now.Add(hostedQuotaFreshness)).Status)

	// Partial sample (Gemini 100% with 3P family missing/unmeasured) must NOT mark whole account exhausted.
	partial := &Account{
		ID:          12,
		Platform:    PlatformAntigravity,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Extra: map[string]any{
			passiveUsageAntigravitySampledAtKey: sampled.Format(time.RFC3339),
			passiveUsageAntigravityQuotaKey: map[string]any{
				"groups": []any{
					map[string]any{
						"buckets": []any{
							map[string]any{"bucket_id": "gemini-5h", "utilization": 100.0, "resets_at": reset5h.Format(time.RFC3339)},
							map[string]any{"bucket_id": "gemini-weekly", "utilization": 100.0, "resets_at": resetWk.Format(time.RFC3339)},
						},
					},
				},
			},
		},
	}
	require.Equal(t, "available", hostedAccountSnapshot(partial, now).Status)

	// Auth version mismatch drops passive quota cleanly.
	a.Credentials["_auth_version"] = int64(3)
	mismatch := hostedAccountSnapshot(a, now)
	require.Empty(t, mismatch.Windows)
	require.Nil(t, mismatch.UpdatedAt)
	require.True(t, mismatch.Stale)

	// Out-of-range / invalid utilization values are ignored.
	a.Credentials["_auth_version"] = int64(2)
	for _, bad := range []any{nil, "bad", math.NaN(), math.Inf(1), -1.0, 100.5, true} {
		a.Extra[passiveUsageAntigravityQuotaKey] = map[string]any{
			"groups": []any{map[string]any{"buckets": []any{map[string]any{"bucket_id": "gemini-5h", "utilization": bad}}}},
		}
		badRow := hostedAccountSnapshot(a, now)
		require.Empty(t, badRow.Windows)
		require.True(t, badRow.Stale)
	}
}

func TestHostedAccountGrokSnapshot(t *testing.T) {
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	sampled := now.Add(-time.Minute)
	reset := now.Add(4 * 24 * time.Hour)

	a := &Account{
		ID:          22,
		Platform:    PlatformGrok,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: map[string]any{"_auth_version": int64(5)},
		Extra: map[string]any{
			passiveUsageGrokAuthVersionKey: int64(5),
			passiveUsageGrokSampledAtKey:   sampled.Format(time.RFC3339),
			passiveUsageGrokQuotaKey: map[string]any{
				"period_type": "weekly",
				"utilization": 37.5,
				"resets_at":   reset.Format(time.RFC3339),
			},
		},
	}

	row := hostedAccountSnapshot(a, now)
	require.False(t, row.Stale)
	require.Equal(t, "available", row.Status)
	require.NotNil(t, row.UpdatedAt)
	require.Equal(t, sampled, *row.UpdatedAt)
	require.Len(t, row.Windows, 1)
	require.Equal(t, "grok_weekly", row.Windows[0].Key)
	require.Equal(t, 37.5, row.Windows[0].Utilization)
	require.Equal(t, reset, *row.Windows[0].ResetsAt)
	require.False(t, row.Windows[0].Expired)

	// 100% utilization marks quota_exhausted while fresh, available when stale/expired.
	a.Extra[passiveUsageGrokQuotaKey].(map[string]any)["utilization"] = 100.0
	require.Equal(t, "quota_exhausted", hostedAccountSnapshot(a, now).Status)
	require.Equal(t, "available", hostedAccountSnapshot(a, now.Add(hostedQuotaFreshness)).Status)
	expiredRow := hostedAccountSnapshot(a, reset.Add(time.Minute))
	require.True(t, expiredRow.Windows[0].Expired)
	require.True(t, expiredRow.Stale)
	require.Equal(t, "available", expiredRow.Status)

	// Auth version mismatch drops passive quota cleanly.
	a.Credentials["_auth_version"] = int64(6)
	mismatch := hostedAccountSnapshot(a, now)
	require.Empty(t, mismatch.Windows)
	require.Nil(t, mismatch.UpdatedAt)
	require.True(t, mismatch.Stale)

	// Invalid utilization values are rejected.
	a.Credentials["_auth_version"] = int64(5)
	for _, bad := range []any{nil, "bad", math.NaN(), math.Inf(1), -0.1, 101.0, false} {
		a.Extra[passiveUsageGrokQuotaKey] = map[string]any{"utilization": bad}
		badRow := hostedAccountSnapshot(a, now)
		require.Empty(t, badRow.Windows)
		require.True(t, badRow.Stale)
	}

	// Period type maps accurately to grok_daily / grok_weekly / grok_monthly / grok_quota,
	// and each marks quota_exhausted at 100% when fresh.
	for _, tc := range []struct {
		name       string
		periodType any
		wantKey    string
	}{
		{name: "daily", periodType: "daily", wantKey: "grok_daily"},
		{name: "weekly", periodType: " Weekly ", wantKey: "grok_weekly"},
		{name: "monthly", periodType: "MONTHLY", wantKey: "grok_monthly"},
		{name: "unknown", periodType: "quarterly", wantKey: "grok_quota"},
		{name: "missing", periodType: nil, wantKey: "grok_quota"},
	} {
		t.Run("period_"+tc.name, func(t *testing.T) {
			q := map[string]any{
				"utilization": 100.0,
				"resets_at":   reset.Format(time.RFC3339),
			}
			if tc.periodType != nil {
				q["period_type"] = tc.periodType
			}
			ga := &Account{
				ID:          23,
				Platform:    PlatformGrok,
				Type:        AccountTypeOAuth,
				Status:      StatusActive,
				Schedulable: true,
				Extra: map[string]any{
					passiveUsageGrokSampledAtKey: sampled.Format(time.RFC3339),
					passiveUsageGrokQuotaKey:     q,
				},
			}
			snap := hostedAccountSnapshot(ga, now)
			require.Len(t, snap.Windows, 1)
			require.Equal(t, tc.wantKey, snap.Windows[0].Key)
			require.Equal(t, "quota_exhausted", snap.Status)
		})
	}
}
