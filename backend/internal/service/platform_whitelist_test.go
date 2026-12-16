//go:build unit

package service

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// Platforms outside the whitelist, with the error each write entry returns.
var unsupportedPlatformCases = map[string]error{
	PlatformGemini:      ErrPlatformRetired,
	PlatformAntigravity: ErrPlatformRetired,
	PlatformSora:        ErrPlatformRetired,
	"bogus":             ErrPlatformUnsupported,
}

func TestIsSupportedPlatformWhitelist(t *testing.T) {
	require.True(t, IsSupportedPlatform(PlatformAnthropic))
	require.True(t, IsSupportedPlatform(PlatformOpenAI))
	for platform, want := range unsupportedPlatformCases {
		require.False(t, IsSupportedPlatform(platform), platform)
		require.ErrorIs(t, ValidateSupportedPlatform(platform), want, platform)
	}
	require.False(t, IsSupportedPlatform(""))
	require.ErrorIs(t, ValidateSupportedPlatform(""), ErrPlatformUnsupported)
	require.True(t, IsRetiredPlatform(PlatformGemini))
}

func TestUnsupportedPlatformAccountsAreNeverSchedulable(t *testing.T) {
	for platform := range unsupportedPlatformCases {
		account := &Account{Platform: platform, Status: StatusActive, Schedulable: true}
		require.False(t, account.IsSchedulable(), platform)
		require.False(t, account.IsSchedulableForModelWithContext(context.Background(), "any"), platform)
	}
	supported := &Account{Platform: PlatformAnthropic, Status: StatusActive, Schedulable: true}
	require.True(t, supported.IsSchedulable())
}

func TestWriteEntriesRejectUnsupportedPlatforms(t *testing.T) {
	ctx := context.Background()
	for platform, want := range unsupportedPlatformCases {
		svc := &adminServiceImpl{}
		_, err := svc.CreateAccount(ctx, &CreateAccountInput{Platform: platform})
		require.ErrorIs(t, err, want, "admin CreateAccount %s", platform)

		_, err = svc.CreateGroup(ctx, &CreateGroupInput{Name: "g", Platform: platform})
		require.ErrorIs(t, err, want, "CreateGroup %s", platform)

		_, err = NewAccountService(nil, nil).Create(ctx, CreateAccountRequest{Name: "a", Platform: platform})
		require.ErrorIs(t, err, want, "AccountService.Create %s", platform)

		// Moving a supported group onto an unsupported platform.
		groupRepo := &groupRepoStubForAdmin{getByID: &Group{ID: 1, Platform: PlatformAnthropic, Status: StatusActive, RateMultiplier: 1}}
		_, err = (&adminServiceImpl{groupRepo: groupRepo}).UpdateGroup(ctx, 1, &UpdateGroupInput{Platform: platform})
		require.ErrorIs(t, err, want, "UpdateGroup -> %s", platform)
		require.Nil(t, groupRepo.updated)

		// A legacy row on an unsupported platform cannot be edited.
		groupRepo = &groupRepoStubForAdmin{getByID: &Group{ID: 1, Platform: platform, Status: StatusActive, RateMultiplier: 1}}
		_, err = (&adminServiceImpl{groupRepo: groupRepo}).UpdateGroup(ctx, 1, &UpdateGroupInput{Name: "x"})
		require.ErrorIs(t, err, want, "UpdateGroup legacy %s", platform)

		accountRepo := &mockAccountRepoForGemini{accountsByID: map[int64]*Account{7: {ID: 7, Platform: platform, Status: StatusActive}}}
		adminSvc := &adminServiceImpl{accountRepo: accountRepo}
		_, err = adminSvc.UpdateAccount(ctx, 7, &UpdateAccountInput{Name: "x"})
		require.ErrorIs(t, err, want, "UpdateAccount %s", platform)
		_, err = adminSvc.BulkUpdateAccounts(ctx, &BulkUpdateAccountsInput{AccountIDs: []int64{7}, Name: "x"})
		require.ErrorIs(t, err, want, "BulkUpdateAccounts %s", platform)
		_, err = adminSvc.SetAccountSchedulable(ctx, 7, true)
		require.ErrorIs(t, err, want, "SetAccountSchedulable %s", platform)
		_, err = adminSvc.RefreshAccountCredentials(ctx, 7)
		require.ErrorIs(t, err, want, "RefreshAccountCredentials %s", platform)
	}
}

// B4: empty-field semantics are unchanged.
func TestPlatformEmptyFieldSemantics(t *testing.T) {
	ctx := context.Background()

	// Create with an empty platform still defaults to anthropic.
	groupRepo := &groupRepoStubForAdmin{}
	_, err := (&adminServiceImpl{groupRepo: groupRepo}).CreateGroup(ctx, &CreateGroupInput{Name: "g"})
	require.NoError(t, err)
	require.NotNil(t, groupRepo.created)
	require.Equal(t, PlatformAnthropic, groupRepo.created.Platform)

	// Update with an empty platform leaves it unchanged.
	for _, platform := range []string{PlatformAnthropic, PlatformOpenAI} {
		groupRepo = &groupRepoStubForAdmin{getByID: &Group{ID: 1, Platform: platform, Status: StatusActive, RateMultiplier: 1}}
		_, err = (&adminServiceImpl{groupRepo: groupRepo}).UpdateGroup(ctx, 1, &UpdateGroupInput{Name: "renamed"})
		require.NoError(t, err)
		require.Equal(t, platform, groupRepo.updated.Platform)
	}

	// Ungrouped selection keeps the anthropic default.
	repo := &mockAccountRepoForPlatform{
		accounts:     []Account{{ID: 1, Platform: PlatformAnthropic, Priority: 1, Status: StatusActive, Schedulable: true}},
		accountsByID: map[int64]*Account{},
	}
	for i := range repo.accounts {
		repo.accountsByID[repo.accounts[i].ID] = &repo.accounts[i]
	}
	svc := &GatewayService{accountRepo: repo, groupRepo: &mockGroupRepoForGateway{groups: map[int64]*Group{}}, cache: &mockGatewayCacheForPlatform{}, cfg: testConfig()}
	acc, err := svc.SelectAccountForModelWithExclusions(ctx, nil, "", "", nil)
	require.NoError(t, err)
	require.Equal(t, int64(1), acc.ID)
}

// A group on an unsupported platform is refused explicitly by the gateway;
// it never falls into the Claude path, even when Claude accounts exist.
func TestGatewaySelectionRefusesUnsupportedGroupPlatform(t *testing.T) {
	ctx := context.Background()
	for platform, want := range unsupportedPlatformCases {
		groupID := int64(9)
		repo := &mockAccountRepoForPlatform{
			accounts: []Account{
				{ID: 1, Platform: PlatformAnthropic, Priority: 1, Status: StatusActive, Schedulable: true},
				{ID: 2, Platform: platform, Priority: 1, Status: StatusActive, Schedulable: true},
			},
			accountsByID: map[int64]*Account{},
		}
		for i := range repo.accounts {
			repo.accountsByID[repo.accounts[i].ID] = &repo.accounts[i]
		}
		groupRepo := &mockGroupRepoForGateway{groups: map[int64]*Group{
			groupID: {ID: groupID, Platform: platform, Status: StatusActive, Hydrated: true},
		}}
		svc := &GatewayService{accountRepo: repo, groupRepo: groupRepo, cache: &mockGatewayCacheForPlatform{}, cfg: testConfig()}

		acc, err := svc.SelectAccountForModelWithExclusions(ctx, &groupID, "", "", nil)
		require.ErrorIs(t, err, want, platform)
		require.Nil(t, acc)

		res, err := svc.SelectAccountWithLoadAwareness(ctx, &groupID, "", "", nil, "")
		require.ErrorIs(t, err, want, platform)
		require.Nil(t, res)
	}
}

// An anthropic group never picks an account whose platform is unsupported.
func TestGatewaySelectionSkipsUnsupportedAccounts(t *testing.T) {
	ctx := context.Background()
	for platform := range unsupportedPlatformCases {
		acc := &Account{ID: 2, Platform: platform, Priority: 1, Status: StatusActive, Schedulable: true}
		svc := &GatewayService{cfg: testConfig()}
		require.False(t, svc.isAccountSchedulableForSelection(ctx, acc), platform)
		require.False(t, svc.isAccountSchedulableForModelSelection(ctx, acc, ""), platform)
	}
}

func TestOAuthRefreshRefusesUnsupportedPlatforms(t *testing.T) {
	for platform, want := range unsupportedPlatformCases {
		account := &Account{ID: 4, Platform: platform, Type: AccountTypeOAuth}
		repo := &refreshAPIAccountRepo{account: account}
		executor := &refreshAPIExecutorStub{needsRefresh: true, credentials: map[string]any{"access_token": "x"}}
		_, err := NewOAuthRefreshAPI(repo, nil).RefreshIfNeeded(context.Background(), account, executor, time.Minute)
		require.ErrorIs(t, err, want, platform)
		require.Zero(t, executor.refreshCalls, platform)
		require.Zero(t, repo.updateCalls, platform)
	}
}

func TestAccountTestRefusesUnsupportedPlatforms(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for platform, want := range unsupportedPlatformCases {
		repo := &mockAccountRepoForGemini{accountsByID: map[int64]*Account{5: {ID: 5, Platform: platform, Type: AccountTypeAPIKey, Status: StatusActive}}}
		svc := &AccountTestService{accountRepo: repo}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("POST", "/test", nil)
		err := svc.TestAccountConnection(c, 5, "", "")
		require.Error(t, err, platform)
		require.Contains(t, err.Error(), want.Error(), platform)
		require.Contains(t, w.Body.String(), `"type":"error"`, platform)
	}
}

func TestGetFallbackModelRetiredPlatforms(t *testing.T) {
	svc := &SettingService{settingRepo: newRuntimeSettingRepoStub()}
	ctx := context.Background()
	require.Equal(t, "claude-3-5-sonnet-20241022", svc.GetFallbackModel(ctx, PlatformAnthropic))
	require.Equal(t, "gpt-4o", svc.GetFallbackModel(ctx, PlatformOpenAI))
	for platform := range unsupportedPlatformCases {
		require.Empty(t, svc.GetFallbackModel(ctx, platform), platform)
	}
}

func TestOpsRetryRefusesRetiredPlatformsAndV1Beta(t *testing.T) {
	for _, tc := range []struct {
		name, path, platform string
	}{
		{"v1beta path", "/v1beta/models/gemini-2.5-pro:generateContent", ""},
		{"v1beta bare", "/v1beta", PlatformAnthropic},
		{"gemini platform on messages path", "/v1/messages", PlatformGemini},
		{"antigravity platform", "/antigravity/v1/messages", PlatformAntigravity},
		{"bogus platform", "/v1/messages", "bogus"},
	} {
		errorLog := &OpsErrorLogDetail{OpsErrorLog: OpsErrorLog{RequestPath: tc.path, Platform: tc.platform}, RequestBody: `{"model":"x"}`}
		err := opsRetryPlatformRefusal(errorLog)
		require.Error(t, err, tc.name)
		require.Contains(t, err.Error(), "OPS_RETRY_PLATFORM_RETIRED", tc.name)

		// The executor refuses too, before choosing any (default Messages) path.
		exec := (&OpsService{}).executeRetry(context.Background(), errorLog, OpsRetryModeClient, nil)
		require.Equal(t, opsRetryStatusFailed, exec.status, tc.name)
		require.Contains(t, exec.errorMessage, "can no longer be retried", tc.name)
	}
	for _, tc := range []struct{ path, platform string }{
		{"/v1/messages", PlatformAnthropic},
		{"/v1/messages", ""},
		{"/v1/responses", PlatformOpenAI},
	} {
		require.NoError(t, opsRetryPlatformRefusal(&OpsErrorLogDetail{OpsErrorLog: OpsErrorLog{RequestPath: tc.path, Platform: tc.platform}}), tc.path)
	}
}
