//go:build unit

package service

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/stretchr/testify/require"
)

// setAntigravitySwitchesForTest publishes switches for one test and turns
// everything off again afterwards. Tests using it must not call t.Parallel.
func setAntigravitySwitchesForTest(t *testing.T, sw AntigravitySwitches) {
	t.Helper()
	domain.SetAntigravitySwitches(sw)
	t.Cleanup(func() { domain.SetAntigravitySwitches(AntigravitySwitches{}) })
}

var allAntigravitySwitchesOn = AntigravitySwitches{
	PlatformEnabled: true, UserVisibleEnabled: true, SchedulingEnabled: true, GatewayEnabled: true,
}

func markedAntigravityAccount(id int64) *Account {
	return &Account{ID: id, Platform: PlatformAntigravity, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true,
		Credentials: map[string]any{"agy_v2": true, "access_token": "x"}}
}

// Historical shapes: no marker, a string "true", false, and an old row that
// still carries a model_mapping.
func unmarkedAntigravityAccounts() []*Account {
	return []*Account{
		{ID: 101, Platform: PlatformAntigravity, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true,
			Credentials: map[string]any{"access_token": "old", "model_mapping": map[string]any{"claude-x": "gemini-y"}}},
		{ID: 102, Platform: PlatformAntigravity, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true,
			Credentials: map[string]any{"agy_v2": "true"}},
		{ID: 103, Platform: PlatformAntigravity, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true,
			Credentials: map[string]any{"agy_v2": false}},
		{ID: 104, Platform: PlatformAntigravity, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true},
	}
}

// --- switches off: exactly the retired behavior --------------------------------

func TestAntigravitySwitchesOffKeepRetiredBehavior(t *testing.T) {
	setAntigravitySwitchesForTest(t, AntigravitySwitches{})
	require.True(t, IsRetiredPlatform(PlatformAntigravity))
	require.ErrorIs(t, ValidateSupportedPlatform(PlatformAntigravity), ErrPlatformRetired)
	require.ErrorIs(t, ValidateGroupWritablePlatform(PlatformAntigravity), ErrPlatformRetired)
	require.False(t, IsGroupPlatformUserVisible(PlatformAntigravity))
	require.False(t, IsAntigravityAccountUsable(PlatformAntigravity, markedAntigravityAccount(1).Credentials))

	svc := &adminServiceImpl{groupRepo: &groupRepoStubForAdmin{}}
	_, err := svc.CreateGroup(context.Background(), &CreateGroupInput{Name: "agy", Platform: PlatformAntigravity})
	require.ErrorIs(t, err, ErrPlatformRetired)
}

// Stored switches that depend on the platform switch do nothing without it.
func TestAntigravitySwitchDependencies(t *testing.T) {
	setAntigravitySwitchesForTest(t, AntigravitySwitches{UserVisibleEnabled: true, SchedulingEnabled: true, GatewayEnabled: true})
	require.Equal(t, AntigravitySwitches{}, domain.CurrentAntigravitySwitches())
	require.True(t, IsRetiredPlatform(PlatformAntigravity))
	require.False(t, IsAntigravityAccountUsable(PlatformAntigravity, markedAntigravityAccount(1).Credentials))

	domain.SetAntigravitySwitches(AntigravitySwitches{PlatformEnabled: true, GatewayEnabled: true})
	require.Equal(t, AntigravitySwitches{PlatformEnabled: true}, domain.CurrentAntigravitySwitches(), "gateway needs scheduling")
}

// --- platform switch on -------------------------------------------------------

func TestAntigravityPlatformOnStillUnsupportedForEveryExistingCheck(t *testing.T) {
	setAntigravitySwitchesForTest(t, allAntigravitySwitchesOn)
	require.False(t, IsRetiredPlatform(PlatformAntigravity))
	require.False(t, IsSupportedPlatform(PlatformAntigravity))
	require.ErrorIs(t, ValidateSupportedPlatform(PlatformAntigravity), ErrPlatformUnsupported)
	require.NoError(t, ValidateGroupWritablePlatform(PlatformAntigravity))
	// gemini/sora unaffected
	require.ErrorIs(t, ValidateGroupWritablePlatform(PlatformGemini), ErrPlatformRetired)
	require.ErrorIs(t, ValidateGroupWritablePlatform(PlatformSora), ErrPlatformRetired)

	// A marked account is still never schedulable on the existing paths.
	require.False(t, markedAntigravityAccount(1).IsSchedulable())

	// Accounts stay closed: no antigravity account can be created or edited
	// through the existing admin paths (PR-G2 adds the OAuth flow).
	svc := &adminServiceImpl{}
	_, err := svc.CreateAccount(context.Background(), &CreateAccountInput{Platform: PlatformAntigravity,
		Credentials: map[string]any{"agy_v2": true}})
	require.ErrorIs(t, err, ErrPlatformUnsupported)
}

func TestAntigravityGroupWritesFollowPlatformSwitch(t *testing.T) {
	setAntigravitySwitchesForTest(t, AntigravitySwitches{PlatformEnabled: true})
	repo := &groupRepoStubForAdmin{}
	svc := &adminServiceImpl{groupRepo: repo}
	g, err := svc.CreateGroup(context.Background(), &CreateGroupInput{Name: "agy", Platform: PlatformAntigravity, SubscriptionType: SubscriptionTypeStandard})
	require.NoError(t, err)
	require.Equal(t, PlatformAntigravity, g.Platform)
	require.NotNil(t, repo.created)

	// Editing an antigravity group keeps working.
	repo.getByID = &Group{ID: 7, Name: "agy", Platform: PlatformAntigravity, Status: StatusActive}
	_, err = svc.UpdateGroup(context.Background(), 7, &UpdateGroupInput{Description: "self use"})
	require.NoError(t, err)
	_, err = svc.UpdateGroup(context.Background(), 7, &UpdateGroupInput{Platform: PlatformAntigravity})
	require.NoError(t, err)

	// An existing group is never moved onto antigravity.
	repo.getByID = &Group{ID: 8, Name: "claude", Platform: PlatformAnthropic, Status: StatusActive}
	repo.updated = nil
	_, err = svc.UpdateGroup(context.Background(), 8, &UpdateGroupInput{Platform: PlatformAntigravity})
	require.ErrorIs(t, err, ErrAntigravityGroupPlatformChange)
	require.Nil(t, repo.updated)

	// ...and an antigravity group is never moved to another platform.
	for _, target := range []string{PlatformAnthropic, PlatformOpenAI} {
		repo.getByID = &Group{ID: 7, Name: "agy", Platform: PlatformAntigravity, Status: StatusActive}
		_, err = svc.UpdateGroup(context.Background(), 7, &UpdateGroupInput{Platform: target})
		require.ErrorIs(t, err, ErrAntigravityGroupPlatformChange, target)
		require.Nil(t, repo.updated)
	}

	// Switch off again: the stored antigravity group is read-only, as before.
	domain.SetAntigravitySwitches(AntigravitySwitches{})
	repo.getByID = &Group{ID: 7, Name: "agy", Platform: PlatformAntigravity, Status: StatusActive}
	_, err = svc.UpdateGroup(context.Background(), 7, &UpdateGroupInput{Description: "x"})
	require.ErrorIs(t, err, ErrPlatformRetired)
}

// Antigravity, OpenAI, Grok, and Anthropic groups all allow both market tiers
// and exclusive standard hosted usage (PR-B: multi-platform sharing market).
// Unsupported platforms (e.g. Gemini) still refuse market tiers.
func TestAntigravityGroupAllowsMarketTierAndHostedUsage(t *testing.T) {
	setAntigravitySwitchesForTest(t, allAntigravitySwitchesOn)
	ctx := context.Background()
	repo := &groupRepoStubForAdmin{}
	svc := &adminServiceImpl{groupRepo: repo}
	yes := true

	// Market tier is allowed on Antigravity create and update.
	repo.created = nil
	_, err := svc.CreateGroup(ctx, &CreateGroupInput{
		Name: "agy-market", Platform: PlatformAntigravity, SubscriptionType: SubscriptionTypeStandard,
		RateMultiplier: 1, MarketTier: true,
	})
	require.NoError(t, err)
	require.NotNil(t, repo.created)
	require.True(t, repo.created.MarketTier)

	// Promoting an existing Antigravity group to a market tier runs the standard
	// market-tier promotion guards and succeeds when guards pass.
	tierGroups, tierRates := newMarketTierRepos()
	tierGroups.groups[7] = &Group{ID: 7, Name: "agy", Platform: PlatformAntigravity, Status: StatusActive,
		SubscriptionType: SubscriptionTypeStandard, RateMultiplier: 1}
	promoteSvc := &adminServiceImpl{groupRepo: tierGroups, userGroupRateRepo: tierRates}
	_, err = promoteSvc.UpdateGroup(ctx, 7, &UpdateGroupInput{MarketTier: &yes})
	require.NoError(t, err)
	require.NotNil(t, tierGroups.updated)
	require.True(t, tierGroups.updated.MarketTier)

	// Exclusive standard hosted usage is allowed on Antigravity (create & update).
	repo.created = nil
	_, err = svc.CreateGroup(ctx, &CreateGroupInput{
		Name: "agy-hosted", Platform: PlatformAntigravity, SubscriptionType: SubscriptionTypeStandard,
		IsExclusive: true, RateMultiplier: 0.1, HostedUsageEnabled: true,
	})
	require.NoError(t, err)
	require.NotNil(t, repo.created)
	require.True(t, repo.created.UsesHostedUsage())

	repo.getByID = &Group{ID: 7, Name: "agy", Platform: PlatformAntigravity, Status: StatusActive,
		SubscriptionType: SubscriptionTypeStandard, RateMultiplier: 0}
	repo.updated = nil
	_, err = svc.UpdateGroup(ctx, 7, &UpdateGroupInput{HostedUsageEnabled: &yes, IsExclusive: &yes})
	require.NoError(t, err)
	require.NotNil(t, repo.updated)
	require.True(t, repo.updated.UsesHostedUsage())

	// The other group service (GroupService.Update) allows exclusive standard hosted usage too.
	repo.getByID = &Group{ID: 7, Name: "agy", Platform: PlatformAntigravity, Status: StatusActive,
		SubscriptionType: SubscriptionTypeStandard, IsExclusive: true, RateMultiplier: 1}
	repo.updated = nil
	_, err = NewGroupService(repo, nil).Update(ctx, 7, UpdateGroupRequest{HostedUsageEnabled: &yes})
	require.NoError(t, err)
	require.NotNil(t, repo.updated)
	require.True(t, repo.updated.UsesHostedUsage())

	// Non-exclusive hosted usage on Antigravity is still refused by ValidateHostedUsage.
	repo.created = nil
	_, err = svc.CreateGroup(ctx, &CreateGroupInput{
		Name: "agy-hosted-pub", Platform: PlatformAntigravity, SubscriptionType: SubscriptionTypeStandard,
		IsExclusive: false, RateMultiplier: 0.1, HostedUsageEnabled: true,
	})
	require.Error(t, err)
	require.Nil(t, repo.created)

	// A plain antigravity group still saves.
	repo.getByID = &Group{ID: 7, Name: "agy", Platform: PlatformAntigravity, Status: StatusActive,
		SubscriptionType: SubscriptionTypeStandard, IsExclusive: true, RateMultiplier: 1}
	_, err = NewGroupService(repo, nil).Update(ctx, 7, UpdateGroupRequest{Description: ptrString("self use")})
	require.NoError(t, err)

	// Anthropic/OpenAI/Grok hosted groups and market tiers are all allowed, with every switch on.
	setGrokSwitchesForGatewayTest(t, domain.GrokSwitches{PlatformEnabled: true, UserVisibleEnabled: true, SchedulingEnabled: true, GatewayEnabled: true})
	for _, platform := range []string{PlatformAnthropic, PlatformOpenAI, PlatformGrok} {
		repo.created = nil
		_, err := svc.CreateGroup(ctx, &CreateGroupInput{Name: "hosted-" + platform, Platform: platform,
			SubscriptionType: SubscriptionTypeStandard, IsExclusive: true, RateMultiplier: 0.1, HostedUsageEnabled: true})
		require.NoError(t, err, platform)
		require.NotNil(t, repo.created, platform)
		require.True(t, repo.created.UsesHostedUsage(), platform)

		repo.created = nil
		_, err = svc.CreateGroup(ctx, &CreateGroupInput{Name: "tier-" + platform, Platform: platform,
			SubscriptionType: SubscriptionTypeStandard, RateMultiplier: 1, MarketTier: true})
		require.NoError(t, err, platform)
		require.NotNil(t, repo.created, platform)
		require.True(t, repo.created.MarketTier, platform)
	}
	// Supported platforms pass ValidateMarketTier; hosted+market combined is still rejected;
	// unsupported platforms (Gemini) are still rejected with ErrMarketTierInvalid.
	agyTier := &Group{Platform: PlatformAntigravity, SubscriptionType: SubscriptionTypeStandard, RateMultiplier: 1, MarketTier: true}
	require.NoError(t, agyTier.ValidateMarketTier())
	require.NoError(t, agyTier.ValidateHostedUsage())
	agyBoth := &Group{Platform: PlatformAntigravity, SubscriptionType: SubscriptionTypeStandard, IsExclusive: true, RateMultiplier: 1, MarketTier: true, HostedUsageEnabled: true}
	require.ErrorIs(t, agyBoth.ValidateMarketTier(), ErrMarketTierInvalid)
	err = (&Group{Platform: PlatformGemini, SubscriptionType: SubscriptionTypeStandard, RateMultiplier: 1, MarketTier: true}).ValidateMarketTier()
	require.ErrorIs(t, err, ErrMarketTierInvalid)
}

// --- user visibility ------------------------------------------------------------

func TestAntigravityGroupUserVisibility(t *testing.T) {
	user := &User{ID: 1, Status: StatusActive}
	agy := &Group{ID: 5, Platform: PlatformAntigravity, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard}
	claude := &Group{ID: 6, Platform: PlatformAnthropic, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard}
	svc := &APIKeyService{}

	for _, sw := range []AntigravitySwitches{{}, {PlatformEnabled: true}, {UserVisibleEnabled: true}, {PlatformEnabled: true, SchedulingEnabled: true, GatewayEnabled: true}} {
		setAntigravitySwitchesForTest(t, sw)
		require.False(t, svc.canUserBindGroupInternal(user, agy, nil), "%+v", sw)
		require.False(t, svc.canUserBindGroup(context.Background(), user, agy), "%+v", sw)
		require.True(t, svc.canUserBindGroupInternal(user, claude, nil), "%+v", sw)
	}
	setAntigravitySwitchesForTest(t, AntigravitySwitches{PlatformEnabled: true, UserVisibleEnabled: true})
	require.True(t, svc.canUserBindGroupInternal(user, agy, nil))
	require.True(t, svc.canUserBindGroup(context.Background(), user, agy))
}

// --- scheduler snapshot -----------------------------------------------------------

func TestAntigravitySnapshotRefusedUntilSchedulingSwitch(t *testing.T) {
	cache := &staleBucketCache{snapshots: map[string][]*Account{
		"0:antigravity:single": {markedAntigravityAccount(1)},
	}}
	svc := NewSchedulerSnapshotService(cache, nil, &retiredPlatformAccountRepo{}, nil, &config.Config{})

	setAntigravitySwitchesForTest(t, AntigravitySwitches{})
	_, _, err := svc.ListSchedulableAccounts(context.Background(), nil, PlatformAntigravity, false)
	require.ErrorIs(t, err, ErrPlatformRetired)

	domain.SetAntigravitySwitches(AntigravitySwitches{PlatformEnabled: true, UserVisibleEnabled: true, GatewayEnabled: true})
	_, _, err = svc.ListSchedulableAccounts(context.Background(), nil, PlatformAntigravity, false)
	require.ErrorIs(t, err, ErrPlatformUnsupported)
	require.Empty(t, cache.reads)
}

func TestAntigravitySnapshotOnlyMarkedAccounts(t *testing.T) {
	setAntigravitySwitchesForTest(t, allAntigravitySwitchesOn)
	stale := append(unmarkedAntigravityAccounts(), markedAntigravityAccount(1),
		&Account{ID: 2, Platform: PlatformAnthropic, Status: StatusActive, Schedulable: true})
	cache := &staleBucketCache{snapshots: map[string][]*Account{"0:antigravity:single": stale}}
	svc := NewSchedulerSnapshotService(cache, nil, &retiredPlatformAccountRepo{}, nil, &config.Config{})

	accounts, useMixed, err := svc.ListSchedulableAccounts(context.Background(), nil, PlatformAntigravity, false)
	require.NoError(t, err)
	require.False(t, useMixed)
	require.Len(t, accounts, 1)
	require.Equal(t, int64(1), accounts[0].ID)
	require.Equal(t, []string{"0:antigravity:single"}, cache.reads)
}

// A cached antigravity bucket holding only historical rows is a miss; the
// database fallback returns only marked accounts even if the repository
// returned unmarked ones.
func TestAntigravitySnapshotFallbackFiltersUnmarked(t *testing.T) {
	setAntigravitySwitchesForTest(t, allAntigravitySwitchesOn)
	repoAccounts := map[int64]*Account{1: markedAntigravityAccount(1)}
	for _, a := range unmarkedAntigravityAccounts() {
		repoAccounts[a.ID] = a
	}
	cache := &staleBucketCache{snapshots: map[string][]*Account{"0:antigravity:single": unmarkedAntigravityAccounts()}}
	cfg := &config.Config{}
	cfg.Gateway.Scheduling.DbFallbackEnabled = true
	svc := NewSchedulerSnapshotService(cache, nil, &retiredPlatformAccountRepo{accounts: repoAccounts}, nil, cfg)

	accounts, _, err := svc.ListSchedulableAccounts(context.Background(), nil, PlatformAntigravity, false)
	require.NoError(t, err)
	require.Len(t, accounts, 1)
	require.Equal(t, int64(1), accounts[0].ID)
	require.Equal(t, []string{"0:antigravity:single"}, cache.published)
}

// Claude/OpenAI buckets and the single-account getter (sticky sessions) never
// hand out an antigravity account, marked or not, whatever the switches say.
func TestAntigravityAccountsNeverReachClaudeOrOpenAIPaths(t *testing.T) {
	setAntigravitySwitchesForTest(t, allAntigravitySwitchesOn)
	cache := &staleBucketCache{
		snapshots: map[string][]*Account{
			"0:anthropic:mixed": {markedAntigravityAccount(1), {ID: 2, Platform: PlatformAnthropic, Status: StatusActive, Schedulable: true}},
			"0:openai:single":   {markedAntigravityAccount(3), {ID: 4, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true}},
		},
		accounts: map[int64]*Account{1: markedAntigravityAccount(1)},
	}
	cfg := &config.Config{}
	cfg.Gateway.Scheduling.DbFallbackEnabled = true
	repo := &retiredPlatformAccountRepo{accounts: map[int64]*Account{5: markedAntigravityAccount(5)}}
	svc := NewSchedulerSnapshotService(cache, nil, repo, nil, cfg)

	accounts, _, err := svc.ListSchedulableAccounts(context.Background(), nil, PlatformAnthropic, false)
	require.NoError(t, err)
	require.Len(t, accounts, 1)
	require.Equal(t, int64(2), accounts[0].ID)
	accounts, _, err = svc.ListSchedulableAccounts(context.Background(), nil, PlatformOpenAI, false)
	require.NoError(t, err)
	require.Len(t, accounts, 1)
	require.Equal(t, int64(4), accounts[0].ID)

	acc, err := svc.GetAccount(context.Background(), 1) // cached
	require.ErrorIs(t, err, ErrPlatformUnsupported)
	require.Nil(t, acc)
	acc, err = svc.GetAccount(context.Background(), 5) // database
	require.ErrorIs(t, err, ErrPlatformUnsupported)
	require.Nil(t, acc)
}

func TestAntigravityRebuildFollowsSchedulingSwitch(t *testing.T) {
	registry := []SchedulerBucket{
		{GroupID: 0, Platform: PlatformAntigravity, Mode: SchedulerModeSingle},
		{GroupID: 0, Platform: PlatformAnthropic, Mode: SchedulerModeMixed},
	}
	setAntigravitySwitchesForTest(t, AntigravitySwitches{PlatformEnabled: true})
	cache := &staleBucketCache{registry: registry}
	svc := NewSchedulerSnapshotService(cache, nil, &retiredPlatformAccountRepo{accounts: map[int64]*Account{}}, nil, &config.Config{})
	require.NoError(t, svc.rebuildBuckets(context.Background(), registry, "test"))
	require.Equal(t, []string{"0:anthropic:mixed"}, cache.published)

	domain.SetAntigravitySwitches(allAntigravitySwitchesOn)
	cache2 := &staleBucketCache{registry: registry}
	svc2 := NewSchedulerSnapshotService(cache2, nil, &retiredPlatformAccountRepo{accounts: map[int64]*Account{}}, nil, &config.Config{})
	require.NoError(t, svc2.rebuildBuckets(context.Background(), registry, "test"))
	require.ElementsMatch(t, []string{"0:antigravity:single", "0:anthropic:mixed"}, cache2.published)
}

// --- background token refresh ---------------------------------------------------

type listActiveAccountRepo struct {
	mockAccountRepoBasic
	accounts []Account
}

func (r *listActiveAccountRepo) ListActive(context.Context) ([]Account, error) {
	return r.accounts, nil
}

type recordingRefresher struct{ seen []int64 }

func (r *recordingRefresher) CanRefresh(a *Account) bool {
	r.seen = append(r.seen, a.ID)
	return false
}
func (r *recordingRefresher) NeedsRefresh(*Account, time.Duration) bool { return false }
func (r *recordingRefresher) Refresh(context.Context, *Account) (map[string]any, error) {
	return nil, errors.New("unexpected refresh")
}

func TestAntigravityTokenRefreshOnlyMarkedAccounts(t *testing.T) {
	accounts := []Account{*markedAntigravityAccount(1), {ID: 2, Platform: PlatformAnthropic, Type: AccountTypeOAuth, Status: StatusActive}}
	for _, a := range unmarkedAntigravityAccounts() {
		accounts = append(accounts, *a)
	}
	run := func() []int64 {
		rec := &recordingRefresher{}
		svc := &TokenRefreshService{
			accountRepo: &listActiveAccountRepo{accounts: accounts},
			refreshers:  []TokenRefresher{rec},
			cfg:         &config.TokenRefreshConfig{RefreshBeforeExpiryHours: 1},
		}
		svc.processRefresh()
		return rec.seen
	}

	setAntigravitySwitchesForTest(t, AntigravitySwitches{})
	require.Equal(t, []int64{2}, run())
	domain.SetAntigravitySwitches(AntigravitySwitches{PlatformEnabled: true, UserVisibleEnabled: true, GatewayEnabled: true})
	require.Equal(t, []int64{2}, run(), "scheduling switch off")
	domain.SetAntigravitySwitches(allAntigravitySwitchesOn)
	require.Equal(t, []int64{1, 2}, run(), "only the marked antigravity account")
}

// --- switch service -----------------------------------------------------------------

type switchSettingRepo struct {
	SettingRepository
	values map[string]string
	getErr error
	setErr error
	reads  int
}

func (r *switchSettingRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	r.reads++
	if r.getErr != nil {
		return nil, r.getErr
	}
	out := map[string]string{}
	for _, k := range keys {
		if v, ok := r.values[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}

func (r *switchSettingRepo) SetMultiple(_ context.Context, values map[string]string) error {
	if r.setErr != nil {
		return r.setErr
	}
	for k, v := range values {
		r.values[k] = v
	}
	return nil
}

func TestAntigravitySwitchServiceParsesStrictlyAndFailsClosed(t *testing.T) {
	setAntigravitySwitchesForTest(t, AntigravitySwitches{})
	repo := &switchSettingRepo{values: map[string]string{
		SettingKeyAntigravityPlatformEnabled:    "true",
		SettingKeyAntigravityUserVisibleEnabled: "TRUE",
		SettingKeyAntigravitySchedulingEnabled:  "1",
		SettingKeyAntigravityGatewayEnabled:     " true",
	}}
	svc := NewAntigravitySwitchService(repo, time.Hour)
	require.NoError(t, svc.Refresh(context.Background()))
	require.Equal(t, AntigravitySwitches{PlatformEnabled: true}, domain.CurrentAntigravitySwitches())

	repo.getErr = errors.New("db down")
	require.Error(t, svc.Refresh(context.Background()))
	require.Equal(t, AntigravitySwitches{}, domain.CurrentAntigravitySwitches(), "a failed read is all off")

	repo.getErr = nil
	on := true
	repo.reads = 0
	got, err := svc.Update(context.Background(), AntigravitySwitchesUpdate{SchedulingEnabled: &on})
	require.NoError(t, err)
	require.Equal(t, 1, repo.reads, "Update returns the state its refresh read")
	require.Equal(t, AntigravitySwitches{PlatformEnabled: true, SchedulingEnabled: true}, got)
	require.Equal(t, "true", repo.values[SettingKeyAntigravitySchedulingEnabled])
	require.Equal(t, "TRUE", repo.values[SettingKeyAntigravityUserVisibleEnabled], "absent fields are not written")
	require.Equal(t, AntigravitySwitches{PlatformEnabled: true, SchedulingEnabled: true}, domain.CurrentAntigravitySwitches())

	off := false
	_, err = svc.Update(context.Background(), AntigravitySwitchesUpdate{PlatformEnabled: &off})
	require.NoError(t, err)
	require.Equal(t, AntigravitySwitches{}, domain.CurrentAntigravitySwitches(), "platform off turns every dependent switch off")

	// Write failed / reload failed are told apart.
	repo.setErr = errors.New("write")
	_, err = svc.Update(context.Background(), AntigravitySwitchesUpdate{PlatformEnabled: &on})
	require.ErrorIs(t, err, ErrAntigravitySwitchWriteFailed)
	repo.setErr = nil

	// Missing rows (fresh install) are off.
	empty := NewAntigravitySwitchService(&switchSettingRepo{values: map[string]string{}}, time.Hour)
	require.NoError(t, empty.Refresh(context.Background()))
	require.Equal(t, AntigravitySwitches{}, domain.CurrentAntigravitySwitches())
}

func TestAntigravitySwitchServiceStartStop(t *testing.T) {
	setAntigravitySwitchesForTest(t, AntigravitySwitches{})
	repo := &switchSettingRepo{values: map[string]string{SettingKeyAntigravityPlatformEnabled: "true"}}
	svc := NewAntigravitySwitchService(repo, time.Hour)
	svc.Start()
	require.True(t, domain.AntigravityPlatformEnabled(), "Start loads synchronously")
	svc.Stop()
	svc.Stop()
}

type syncSwitchSettingRepo struct {
	SettingRepository
	mu     sync.Mutex
	values map[string]string
}

func (r *syncSwitchSettingRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string]string{}
	for _, k := range keys {
		if v, ok := r.values[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}

func (r *syncSwitchSettingRepo) SetMultiple(_ context.Context, values map[string]string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for k, v := range values {
		r.values[k] = v
	}
	return nil
}

func TestAntigravitySwitchServiceUpdateWithBeforeConcurrent(t *testing.T) {
	setAntigravitySwitchesForTest(t, AntigravitySwitches{})
	repo := &syncSwitchSettingRepo{values: map[string]string{}}
	svc := NewAntigravitySwitchService(repo, time.Hour)

	on := true
	updates := []AntigravitySwitchesUpdate{
		{PlatformEnabled: &on},
		{UserVisibleEnabled: &on},
		{SchedulingEnabled: &on},
		{GatewayEnabled: &on},
	}

	type result struct {
		before AntigravitySwitches
		after  AntigravitySwitches
		err    error
		bErr   error
	}
	results := make([]result, len(updates))
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i, in := range updates {
		wg.Add(1)
		go func(idx int, upd AntigravitySwitchesUpdate) {
			defer wg.Done()
			<-start
			before, bErr, after, err := svc.UpdateWithBefore(context.Background(), upd)
			results[idx] = result{before: before, after: after, err: err, bErr: bErr}
		}(i, in)
	}
	close(start)
	wg.Wait()

	countOn := func(sw AntigravitySwitches) int {
		n := 0
		if sw.PlatformEnabled {
			n++
		}
		if sw.UserVisibleEnabled {
			n++
		}
		if sw.SchedulingEnabled {
			n++
		}
		if sw.GatewayEnabled {
			n++
		}
		return n
	}

	seenBefore := make([]bool, len(updates))
	for _, r := range results {
		require.NoError(t, r.bErr)
		require.NoError(t, r.err)
		bc := countOn(r.before)
		ac := countOn(r.after)
		require.Equal(t, bc+1, ac, "each serialized update must advance exactly one switch")
		require.False(t, seenBefore[bc], "before counts must be strictly distinct under writeMu serialization")
		seenBefore[bc] = true
	}
	wantAll := AntigravitySwitches{PlatformEnabled: true, UserVisibleEnabled: true, SchedulingEnabled: true, GatewayEnabled: true}
	require.Equal(t, wantAll, domain.CurrentAntigravitySwitches())
}

func TestAntigravitySwitchServiceConcurrentStartStop(t *testing.T) {
	setAntigravitySwitchesForTest(t, AntigravitySwitches{})
	repo := &syncSwitchSettingRepo{values: map[string]string{SettingKeyAntigravityPlatformEnabled: "true"}}
	for i := 0; i < 50; i++ {
		svc := NewAntigravitySwitchService(repo, 5*time.Millisecond)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			svc.Start()
		}()
		go func() {
			defer wg.Done()
			svc.Stop()
		}()
		wg.Wait()
		svc.Stop()
	}
}

// --- hosted (owner-facing) account lists -------------------------------------------

// An antigravity group is invisible on both hosted endpoints unless the
// user-visible switch is on; a direct group-id query gets the same
// ErrGroupNotFound as any hidden group, before any account query.
func TestAntigravityHostedGroupHiddenOnBothEndpoints(t *testing.T) {
	user := &User{ID: 1, Status: StatusActive, AllowedGroups: []int64{10}}
	agy := Group{ID: 10, Name: "agy", Platform: PlatformAntigravity, Status: StatusActive, IsExclusive: true, ShowAccountQuota: true}
	accounts := &hostedAccountsStub{rows: []Account{{ID: 2, Platform: PlatformAnthropic, Status: StatusActive}}}
	svc := NewHostedAccountService(&hostedUsersStub{user: user}, &hostedGroupsStub{group: &agy, groups: []Group{agy}}, accounts, nil)
	params := pagination.PaginationParams{Page: 1, PageSize: 20}

	for _, sw := range []AntigravitySwitches{{}, {PlatformEnabled: true, SchedulingEnabled: true, GatewayEnabled: true}, {UserVisibleEnabled: true}} {
		setAntigravitySwitchesForTest(t, sw)
		groups, err := svc.ListGroups(context.Background(), 1)
		require.NoError(t, err)
		require.Empty(t, groups, "%+v", sw)
		accounts.groupID = 0
		_, _, err = svc.ListAccounts(context.Background(), 1, 10, params)
		require.ErrorIs(t, err, ErrGroupNotFound, "%+v", sw)
		require.Zero(t, accounts.groupID, "no account query for a hidden group")
	}
	setAntigravitySwitchesForTest(t, AntigravitySwitches{PlatformEnabled: true, UserVisibleEnabled: true})
	groups, err := svc.ListGroups(context.Background(), 1)
	require.NoError(t, err)
	require.Len(t, groups, 1)
	_, _, err = svc.ListAccounts(context.Background(), 1, 10, params)
	require.NoError(t, err)
	require.Equal(t, int64(10), accounts.groupID)
}

// Without the dedicated (antigravity-excluding) list the hosted list fails
// closed instead of falling back to the admin list.
func TestHostedAccountListFailsClosedWithoutDedicatedLister(t *testing.T) {
	user := &User{ID: 1, Status: StatusActive, AllowedGroups: []int64{10}}
	group := &Group{ID: 10, Platform: PlatformAnthropic, Status: StatusActive, IsExclusive: true, ShowAccountQuota: true}
	svc := NewHostedAccountService(&hostedUsersStub{user: user}, &hostedGroupsStub{group: group}, &mockAccountRepoBasic{}, nil)
	_, _, err := svc.ListAccounts(context.Background(), 1, 10, pagination.PaginationParams{Page: 1, PageSize: 20})
	require.ErrorIs(t, err, errHostedAccountListerMissing)
}

// --- admin binding paths ---------------------------------------------------------------

// Admin key re-binding and bulk group replacement refuse an antigravity target
// unless the user-visible switch is on (the same rule as a user binding).
func TestAntigravityAdminBindingFollowsUserVisibleSwitch(t *testing.T) {
	agy := &Group{ID: 9, Name: "agy", Platform: PlatformAntigravity, Status: StatusActive, IsExclusive: true, SubscriptionType: SubscriptionTypeStandard}
	for _, sw := range []AntigravitySwitches{{}, {PlatformEnabled: true, SchedulingEnabled: true, GatewayEnabled: true}} {
		setAntigravitySwitchesForTest(t, sw)
		keys := &apiKeyRepoStubForGroupUpdate{key: &APIKey{ID: 1, UserID: 3, Key: "sk-test"}}
		svc := &adminServiceImpl{apiKeyRepo: keys, groupRepo: &groupRepoStubForGroupUpdate{group: agy}}
		_, err := svc.AdminUpdateAPIKeyGroupID(context.Background(), 1, int64Ptr(9))
		require.ErrorIs(t, err, ErrGroupPlatformNotUserVisible, "%+v", sw)
		require.Nil(t, keys.updated)

		_, err = svc.ReplaceUserGroup(context.Background(), 3, 4, 9)
		require.ErrorIs(t, err, ErrGroupPlatformNotUserVisible, "%+v", sw)
	}

	// Visible: both paths get past the platform check (the stubs stop them later).
	setAntigravitySwitchesForTest(t, AntigravitySwitches{PlatformEnabled: true, UserVisibleEnabled: true})
	svc := &adminServiceImpl{groupRepo: &groupRepoStubForGroupUpdate{group: agy}}
	_, err := svc.ReplaceUserGroup(context.Background(), 3, 4, 9)
	require.ErrorContains(t, err, "entClient is nil")
}

type failingWriteAfterMutateRepo struct {
	SettingRepository
	mu     sync.Mutex
	values map[string]string
	setErr error
	getErr error
	mutate map[string]string
}

func (r *failingWriteAfterMutateRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.getErr != nil {
		return nil, r.getErr
	}
	out := map[string]string{}
	for _, k := range keys {
		if v, ok := r.values[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}

func (r *failingWriteAfterMutateRepo) SetMultiple(_ context.Context, values map[string]string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for k, v := range r.mutate {
		r.values[k] = v
	}
	if r.setErr != nil {
		return r.setErr
	}
	for k, v := range values {
		r.values[k] = v
	}
	return nil
}

func TestAntigravitySwitchServiceOnUserVisibleChanged(t *testing.T) {
	setAntigravitySwitchesForTest(t, AntigravitySwitches{})
	repo := &failingWriteAfterMutateRepo{values: map[string]string{}}
	svc := NewAntigravitySwitchService(repo, time.Hour)

	var mu sync.Mutex
	var events []bool
	var locksFree []bool
	svc.SetOnUserVisibleChanged(func() {
		muLockOK := svc.mu.TryLock()
		if muLockOK {
			svc.mu.Unlock()
		}
		writeLockOK := svc.writeMu.TryLock()
		if writeLockOK {
			svc.writeMu.Unlock()
		}
		mu.Lock()
		events = append(events, domain.AntigravityUserVisible())
		locksFree = append(locksFree, muLockOK && writeLockOK)
		mu.Unlock()
	})

	on, off := true, false

	// Platform alone does not change effective UserVisibleEnabled.
	_, err := svc.Update(context.Background(), AntigravitySwitchesUpdate{PlatformEnabled: &on})
	require.NoError(t, err)
	require.Empty(t, events)

	// Scheduling / Gateway changes do not trigger HTML invalidation.
	_, err = svc.Update(context.Background(), AntigravitySwitchesUpdate{SchedulingEnabled: &on, GatewayEnabled: &on})
	require.NoError(t, err)
	require.Empty(t, events)

	// false -> true notifies outside both locks.
	_, err = svc.Update(context.Background(), AntigravitySwitchesUpdate{UserVisibleEnabled: &on})
	require.NoError(t, err)
	require.Equal(t, []bool{true}, events)
	require.Equal(t, []bool{true}, locksFree)

	// No-op update does not notify.
	_, err = svc.Update(context.Background(), AntigravitySwitchesUpdate{UserVisibleEnabled: &on})
	require.NoError(t, err)
	require.Len(t, events, 1)

	// Failed reload fails closed (true -> false) and notifies outside locks.
	repo.getErr = errors.New("read failed")
	_, _, _, err = svc.UpdateWithBefore(context.Background(), AntigravitySwitchesUpdate{GatewayEnabled: &off})
	require.ErrorIs(t, err, ErrAntigravitySwitchReloadFailed)
	require.False(t, domain.AntigravityUserVisible())
	require.Equal(t, []bool{true, false}, events)
	require.Equal(t, []bool{true, true}, locksFree)

	// Recovery (false -> true) notifies.
	repo.getErr = nil
	require.NoError(t, svc.Refresh(context.Background()))
	require.Equal(t, []bool{true, false, true}, events)
	require.Equal(t, []bool{true, true, true}, locksFree)

	// Failed write where DB actually flipped before returning error reconciles and notifies.
	repo.mutate = map[string]string{SettingKeyAntigravityUserVisibleEnabled: "false"}
	repo.setErr = errors.New("write uncertain")
	_, err = svc.Update(context.Background(), AntigravitySwitchesUpdate{UserVisibleEnabled: &off})
	require.ErrorIs(t, err, ErrAntigravitySwitchWriteFailed)
	require.False(t, domain.AntigravityUserVisible())
	require.Equal(t, []bool{true, false, true, false}, events)
	require.Equal(t, []bool{true, true, true, true}, locksFree)
	repo.mutate = nil
	repo.setErr = nil

	// Concurrent callback registration + alternating visibility transitions stay race-free and fire callbacks.
	repo.mu.Lock()
	repo.values[SettingKeyAntigravityPlatformEnabled] = "true"
	repo.values[SettingKeyAntigravityUserVisibleEnabled] = "false"
	repo.mu.Unlock()
	var concurrentCalls atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				svc.SetOnUserVisibleChanged(func() {
					concurrentCalls.Add(1)
					_ = domain.AntigravityUserVisible()
				})
			}
		}()
		go func(worker int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				next := "false"
				if (j+worker)%2 == 0 {
					next = "true"
				}
				repo.mu.Lock()
				repo.values[SettingKeyAntigravityUserVisibleEnabled] = next
				repo.mu.Unlock()
				_ = svc.Refresh(context.Background())
			}
		}(i)
	}
	wg.Wait()
	require.Greater(t, concurrentCalls.Load(), int64(0), "concurrent visibility transitions must invoke registered callbacks")
}
