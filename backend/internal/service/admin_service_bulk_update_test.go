//go:build unit

package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type accountRepoStubForBulkUpdate struct {
	accountRepoStub
	bulkUpdateErr    error
	bulkUpdateIDs    []int64
	bindGroupErrByID map[int64]error
	bindGroupsCalls  []int64
	getByIDsAccounts []*Account
	getByIDsErr      error
	getByIDsCalled   bool
	getByIDsIDs      []int64
	getByIDAccounts  map[int64]*Account
	getByIDErrByID   map[int64]error
	getByIDCalled    []int64
	listByGroupData  map[int64][]Account
	listByGroupErr   map[int64]error
}

func (s *accountRepoStubForBulkUpdate) BulkUpdate(_ context.Context, ids []int64, _ AccountBulkUpdate) (int64, error) {
	s.bulkUpdateIDs = append([]int64{}, ids...)
	if s.bulkUpdateErr != nil {
		return 0, s.bulkUpdateErr
	}
	return int64(len(ids)), nil
}

func (s *accountRepoStubForBulkUpdate) BindGroups(_ context.Context, accountID int64, _ []int64) error {
	s.bindGroupsCalls = append(s.bindGroupsCalls, accountID)
	if err, ok := s.bindGroupErrByID[accountID]; ok {
		return err
	}
	return nil
}

func (s *accountRepoStubForBulkUpdate) GetByIDs(_ context.Context, ids []int64) ([]*Account, error) {
	s.getByIDsCalled = true
	s.getByIDsIDs = append([]int64{}, ids...)
	if s.getByIDsErr != nil {
		return nil, s.getByIDsErr
	}
	return s.getByIDsAccounts, nil
}

func (s *accountRepoStubForBulkUpdate) GetByID(_ context.Context, id int64) (*Account, error) {
	s.getByIDCalled = append(s.getByIDCalled, id)
	if err, ok := s.getByIDErrByID[id]; ok {
		return nil, err
	}
	if account, ok := s.getByIDAccounts[id]; ok {
		return account, nil
	}
	return nil, errors.New("account not found")
}

func (s *accountRepoStubForBulkUpdate) ListByGroup(_ context.Context, groupID int64) ([]Account, error) {
	if err, ok := s.listByGroupErr[groupID]; ok {
		return nil, err
	}
	if rows, ok := s.listByGroupData[groupID]; ok {
		return rows, nil
	}
	return nil, nil
}

// TestAdminService_BulkUpdateAccounts_AllSuccessIDs 验证批量更新成功时返回 success_ids/failed_ids。
func TestAdminService_BulkUpdateAccounts_AllSuccessIDs(t *testing.T) {
	repo := &accountRepoStubForBulkUpdate{}
	svc := &adminServiceImpl{accountRepo: repo}

	schedulable := true
	input := &BulkUpdateAccountsInput{
		AccountIDs:  []int64{1, 2, 3},
		Schedulable: &schedulable,
	}

	result, err := svc.BulkUpdateAccounts(context.Background(), input)
	require.NoError(t, err)
	require.Equal(t, 3, result.Success)
	require.Equal(t, 0, result.Failed)
	require.ElementsMatch(t, []int64{1, 2, 3}, result.SuccessIDs)
	require.Empty(t, result.FailedIDs)
	require.Len(t, result.Results, 3)
}

// TestAdminService_BulkUpdateAccounts_PartialFailureIDs 验证部分失败时 success_ids/failed_ids 正确。
func TestAdminService_BulkUpdateAccounts_PartialFailureIDs(t *testing.T) {
	repo := &accountRepoStubForBulkUpdate{
		bindGroupErrByID: map[int64]error{
			2: errors.New("bind failed"),
		},
	}
	svc := &adminServiceImpl{
		accountRepo: repo,
		groupRepo:   &groupRepoStubForAdmin{getByID: &Group{ID: 10, Name: "g10"}},
	}

	groupIDs := []int64{10}
	schedulable := false
	input := &BulkUpdateAccountsInput{
		AccountIDs:  []int64{1, 2, 3},
		GroupIDs:    &groupIDs,
		Schedulable: &schedulable,
	}

	result, err := svc.BulkUpdateAccounts(context.Background(), input)
	require.NoError(t, err)
	require.Equal(t, 2, result.Success)
	require.Equal(t, 1, result.Failed)
	require.ElementsMatch(t, []int64{1, 3}, result.SuccessIDs)
	require.ElementsMatch(t, []int64{2}, result.FailedIDs)
	require.Len(t, result.Results, 3)
}

func TestAdminService_BulkUpdateAccounts_NilGroupRepoReturnsError(t *testing.T) {
	repo := &accountRepoStubForBulkUpdate{}
	svc := &adminServiceImpl{accountRepo: repo}

	groupIDs := []int64{10}
	input := &BulkUpdateAccountsInput{
		AccountIDs: []int64{1},
		GroupIDs:   &groupIDs,
	}

	result, err := svc.BulkUpdateAccounts(context.Background(), input)
	require.Nil(t, result)
	require.Error(t, err)
	require.Contains(t, err.Error(), "group repository not configured")
}

// TestAdminService_BulkUpdateAccounts_AllowsMixedClaudeOAuthModesInSameGroup verifies that
// Claude OAuth accounts with different modes can share a group.
func TestAdminService_BulkUpdateAccounts_AllowsMixedClaudeOAuthModesInSameGroup(t *testing.T) {
	repo := &accountRepoStubForBulkUpdate{
		getByIDsAccounts: []*Account{
			{
				ID:       1,
				Platform: PlatformAnthropic,
				Type:     AccountTypeOAuth,
				Extra: map[string]any{
					"claude_oauth_mode": "carpool",
					"account_uuid":      "11111111-2222-4333-8444-555555555555",
				},
			},
		},
		listByGroupData: map[int64][]Account{
			10: {
				{
					ID:       9,
					Platform: PlatformAnthropic,
					Type:     AccountTypeOAuth,
					Extra: map[string]any{
						"claude_oauth_mode": "shared",
						"account_uuid":      "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee",
					},
				},
			},
		},
	}
	svc := &adminServiceImpl{
		accountRepo: repo,
		groupRepo:   &groupRepoStubForAdmin{getByID: &Group{ID: 10, Name: "g10"}},
	}

	groupIDs := []int64{10}
	input := &BulkUpdateAccountsInput{
		AccountIDs: []int64{1},
		GroupIDs:   &groupIDs,
	}

	result, err := svc.BulkUpdateAccounts(context.Background(), input)
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, 1, result.Success)
	require.Equal(t, 0, result.Failed)
	require.Equal(t, []int64{1}, repo.bindGroupsCalls)
}

func TestAdminService_CheckClaudeOAuthModeConsistency_AllowsMixedModes(t *testing.T) {
	repo := &accountRepoStubForBulkUpdate{
		listByGroupData: map[int64][]Account{
			10: {
				{
					ID:       9,
					Platform: PlatformAnthropic,
					Type:     AccountTypeOAuth,
					Extra: map[string]any{
						"claude_oauth_mode": "pinned",
						"account_uuid":      "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee",
					},
				},
			},
		},
	}
	svc := &adminServiceImpl{
		accountRepo: repo,
		groupRepo:   &groupRepoStubForAdmin{getByID: &Group{ID: 10, Name: "default"}},
	}

	err := svc.checkClaudeOAuthModeConsistency(context.Background(), 0, PlatformAnthropic, AccountTypeOAuth, map[string]any{
		"claude_oauth_mode": "single_device",
		"account_uuid":      "11111111-2222-4333-8444-555555555555",
	}, []int64{10})
	require.NoError(t, err)
}

type carpoolBulkScheduleRepo struct {
	accountRepoStubForBulkUpdate
	changes map[int64]map[string]any
}

func (s *carpoolBulkScheduleRepo) UpdateExtra(_ context.Context, id int64, extra map[string]any) error {
	s.changes[id] = extra
	return nil
}
func TestAdminService_BulkUpdateAccountsCarpoolSchedules(t *testing.T) {
	a, b := newAutoCarpoolAccount(1, 10), newAutoCarpoolAccount(2, 10)
	a.Extra["claude_oauth_carpool_auto_expand_enabled"] = false
	b.Extra["claude_oauth_carpool_auto_expand_enabled"] = false
	a.Extra["claude_oauth_carpool_maintenance_interval_hours"] = 6
	b.Extra["claude_oauth_carpool_maintenance_interval_hours"] = 12
	repo := &carpoolBulkScheduleRepo{accountRepoStubForBulkUpdate: accountRepoStubForBulkUpdate{getByIDsAccounts: []*Account{a, b}}, changes: map[int64]map[string]any{}}
	svc := &adminServiceImpl{accountRepo: repo}
	input := &BulkUpdateAccountsInput{AccountIDs: []int64{1, 2}, Extra: map[string]any{"claude_oauth_carpool_auto_expand_enabled": true, CarpoolNextMaintenanceKey: "forged", CarpoolInitialMaintenanceKey: "forged", CarpoolPauseWindowsKey: []CarpoolPauseWindow{{Start: 1, End: 999}}}}
	result, err := svc.BulkUpdateAccounts(context.Background(), input)
	require.NoError(t, err)
	require.Equal(t, 2, result.Success)
	require.NotContains(t, input.Extra, CarpoolNextMaintenanceKey)
	require.NotContains(t, input.Extra, CarpoolPauseWindowsKey)
	require.NotContains(t, repo.changes[1], CarpoolPauseWindowsKey)
	require.NotContains(t, repo.changes[2], CarpoolPauseWindowsKey)
	first, err := time.Parse(time.RFC3339, repo.changes[1][CarpoolNextMaintenanceKey].(string))
	require.NoError(t, err)
	second, err := time.Parse(time.RFC3339, repo.changes[2][CarpoolNextMaintenanceKey].(string))
	require.NoError(t, err)
	require.WithinDuration(t, time.Now(), first, 2*time.Second)
	require.WithinDuration(t, first, second, time.Second)
	require.NotContains(t, input.Extra, CarpoolInitialMaintenanceKey)
	for _, id := range []int64{1, 2} {
		require.Equal(t, repo.changes[id][CarpoolNextMaintenanceKey], repo.changes[id][CarpoolInitialMaintenanceKey])
	}
}

func TestAdminService_BulkUpdateAccounts_Claude5hNewSessionGuardValidation(t *testing.T) {
	claude := &Account{ID: 1, Platform: PlatformAnthropic, Type: AccountTypeOAuth, Status: StatusActive, Extra: map[string]any{}}
	openai := &Account{ID: 2, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Extra: map[string]any{}}
	repo := &accountRepoStubForBulkUpdate{getByIDsAccounts: []*Account{claude, openai}}
	svc := &adminServiceImpl{accountRepo: repo}

	_, err := svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{
		AccountIDs: []int64{1, 2},
		Extra:      map[string]any{ClaudeOAuth5hNewSessionGuardThresholdPercentKey: 101.0},
	})
	require.ErrorIs(t, err, ErrInvalidClaudeOAuth5hNewSessionGuardThreshold)
	require.Empty(t, repo.bulkUpdateIDs, "invalid bulk patch must not write")

	_, err = svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{
		AccountIDs: []int64{1, 2},
		Extra:      map[string]any{ClaudeOAuth5hNewSessionGuardEnabledKey: "yes"},
	})
	require.ErrorIs(t, err, ErrInvalidClaudeOAuth5hNewSessionGuardEnabled)
	require.Empty(t, repo.bulkUpdateIDs, "invalid bulk patch must not write")

	res, err := svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{
		AccountIDs: []int64{1, 2},
		Extra: map[string]any{
			ClaudeOAuth5hNewSessionGuardEnabledKey:          false,
			ClaudeOAuth5hNewSessionGuardThresholdPercentKey: 88.0,
		},
	})
	require.NoError(t, err)
	require.Equal(t, 2, res.Success)
	require.ElementsMatch(t, []int64{1, 2}, repo.bulkUpdateIDs)
}

func TestAdminService_CreateAndUpdateAccount_Claude5hNewSessionGuardValidation(t *testing.T) {
	repo := &accountRepoStubForBulkUpdate{
		getByIDAccounts: map[int64]*Account{
			1: {ID: 1, Platform: PlatformAnthropic, Type: AccountTypeOAuth, Status: StatusActive, Extra: map[string]any{}},
		},
	}
	svc := &adminServiceImpl{accountRepo: repo}

	_, err := svc.CreateAccount(context.Background(), &CreateAccountInput{
		Name:                 "bad-guard",
		Platform:             PlatformAnthropic,
		Type:                 AccountTypeOAuth,
		SkipDefaultGroupBind: true,
		Extra:                map[string]any{ClaudeOAuth5hNewSessionGuardThresholdPercentKey: 0},
	})
	require.ErrorIs(t, err, ErrInvalidClaudeOAuth5hNewSessionGuardThreshold)

	_, err = svc.UpdateAccount(context.Background(), 1, &UpdateAccountInput{
		Extra: map[string]any{ClaudeOAuth5hNewSessionGuardEnabledKey: 123},
	})
	require.ErrorIs(t, err, ErrInvalidClaudeOAuth5hNewSessionGuardEnabled)
}
