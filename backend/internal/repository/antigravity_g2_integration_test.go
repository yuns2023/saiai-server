//go:build integration

package repository

import (
	"context"
	"testing"
	"time"

	dbaccount "github.com/Wei-Shaw/sub2api/ent/account"
	dbsetting "github.com/Wei-Shaw/sub2api/ent/setting"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

func (s *AccountRepoSuite) TestAntigravityG2_GuardRules() {
	ctx := s.ctx
	baseClient := s.client

	_, err := baseClient.Setting.Create().
		SetKey(service.SettingKeyAntigravityPlatformEnabled).
		SetValue("true").
		Save(ctx)
	s.Require().NoError(err)

	// Direct Create without context marker stays refused even when switch row is "true".
	err = s.repo.Create(ctx, &service.Account{
		Name:        "agy-g2-no-ctx",
		Platform:    service.PlatformAntigravity,
		Type:        service.AccountTypeOAuth,
		Status:      service.StatusActive,
		Credentials: map[string]any{service.AntigravityAccountMarkerKey: true},
	})
	s.Require().ErrorIs(err, service.ErrPlatformUnsupported)

	// Guard on Update: historical unmarked row cannot gain agy_v2:true.
	legacy := mustCreateAccount(s.T(), baseClient, &service.Account{
		Name:        "agy-g2-legacy",
		Platform:    service.PlatformAntigravity,
		Type:        service.AccountTypeOAuth,
		Credentials: map[string]any{"access_token": "old"},
	})
	legacy.Credentials = map[string]any{service.AntigravityAccountMarkerKey: true}
	err = s.repo.Update(ctx, legacy)
	s.Require().ErrorIs(err, service.ErrAntigravityAccountNotManageable)

	// Guard on Update: marked row cannot change type or strip agy_v2:true.
	marked := mustCreateAccount(s.T(), baseClient, &service.Account{
		Name:        "agy-g2-marked",
		Platform:    service.PlatformAntigravity,
		Type:        service.AccountTypeOAuth,
		Credentials: map[string]any{service.AntigravityAccountMarkerKey: true, "access_token": "ok"},
	})
	marked.Type = service.AccountTypeAPIKey
	err = s.repo.Update(ctx, marked)
	s.Require().ErrorIs(err, service.ErrAntigravityAccountNotManageable)

	marked.Type = service.AccountTypeOAuth
	marked.Credentials = map[string]any{"access_token": "stripped"}
	err = s.repo.Update(ctx, marked)
	s.Require().ErrorIs(err, service.ErrAntigravityAccountNotManageable)

	// Guard on Update: bidirectional platform move forbidden.
	marked.Credentials = map[string]any{service.AntigravityAccountMarkerKey: true}
	marked.Platform = service.PlatformAnthropic
	err = s.repo.Update(ctx, marked)
	s.Require().ErrorIs(err, service.ErrPlatformUnsupported)

	claude := mustCreateAccount(s.T(), baseClient, &service.Account{
		Name:     "agy-g2-claude",
		Platform: service.PlatformAnthropic,
		Type:     service.AccountTypeOAuth,
	})
	claude.Platform = service.PlatformAntigravity
	err = s.repo.Update(ctx, claude)
	s.Require().ErrorIs(err, service.ErrPlatformUnsupported)
}

func TestAntigravityG2_CreateWithGroupsTransactional(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	repo := newAccountRepositoryWithSQL(client, integrationDB, nil)

	// Ensure switch row is set to "true" for the test and restored afterwards.
	prevRows, _ := client.Setting.Query().Where(dbsetting.KeyEQ(service.SettingKeyAntigravityPlatformEnabled)).All(ctx)
	_, _ = client.Setting.Delete().Where(dbsetting.KeyEQ(service.SettingKeyAntigravityPlatformEnabled)).Exec(ctx)
	_, err := client.Setting.Create().SetKey(service.SettingKeyAntigravityPlatformEnabled).SetValue("true").Save(ctx)
	require.NoError(t, err)

	// Register cleanup BEFORE creating any fixture rows so failures never leak.
	t.Cleanup(func() {
		_, _ = integrationDB.ExecContext(ctx, "DELETE FROM account_groups WHERE account_id IN (SELECT id FROM accounts WHERE name LIKE 'agy-g2-%')")
		_, _ = integrationDB.ExecContext(ctx, "DELETE FROM accounts WHERE name LIKE 'agy-g2-%'")
		_, _ = integrationDB.ExecContext(ctx, "DELETE FROM groups WHERE name LIKE 'agy-g2-tx-%'")
		_, _ = client.Setting.Delete().Where(dbsetting.KeyEQ(service.SettingKeyAntigravityPlatformEnabled)).Exec(ctx)
		for _, r := range prevRows {
			_, _ = client.Setting.Create().SetKey(r.Key).SetValue(r.Value).Save(ctx)
		}
	})

	agyGroup := mustCreateGroup(t, client, &service.Group{Name: "agy-g2-tx-ok", Platform: service.PlatformAntigravity, RateMultiplier: 1})
	claudeGroup := mustCreateGroup(t, client, &service.Group{Name: "agy-g2-tx-claude", Platform: service.PlatformAnthropic, RateMultiplier: 1})

	newAcc := func(name string) *service.Account {
		return &service.Account{
			Name:        name,
			Platform:    service.PlatformAntigravity,
			Type:        service.AccountTypeOAuth,
			Status:      service.StatusActive,
			Schedulable: true,
			Credentials: map[string]any{service.AntigravityAccountMarkerKey: true, "access_token": "ok"},
			Extra:       map[string]any{},
		}
	}

	authCtx := service.WithAntigravityOAuthCreate(ctx)

	// Cross-platform and missing groups roll back and leave NO orphan account rows.
	// Note: market_tier and hosted_usage_enabled on antigravity groups are also
	// rejected directly by PostgreSQL CHECK constraints (migrations 130/134).
	require.ErrorIs(t, repo.CreateWithGroups(authCtx, newAcc("agy-g2-fail-cross"), []int64{claudeGroup.ID}), service.ErrAntigravityGroupInvalid)
	require.ErrorIs(t, repo.CreateWithGroups(authCtx, newAcc("agy-g2-fail-missing"), []int64{99999999}), service.ErrGroupNotFound)
	orphans, err := client.Account.Query().Where(dbaccount.NameHasPrefix("agy-g2-fail-")).Count(ctx)
	require.NoError(t, err)
	require.Equal(t, 0, orphans)

	// Empty group_ids creates an ungrouped account (I08).
	ungrouped := newAcc("agy-g2-ok-ungrouped")
	require.NoError(t, repo.CreateWithGroups(authCtx, ungrouped, nil))
	got, err := repo.GetByID(ctx, ungrouped.ID)
	require.NoError(t, err)
	require.Empty(t, got.GroupIDs)

	// Valid antigravity self-use group commits account + binding atomically.
	grouped := newAcc("agy-g2-ok-grouped")
	require.NoError(t, repo.CreateWithGroups(authCtx, grouped, []int64{agyGroup.ID}))
	got, err = repo.GetByID(ctx, grouped.ID)
	require.NoError(t, err)
	require.Equal(t, []int64{agyGroup.ID}, got.GroupIDs)

	// B3: BindGroups locks and rejects cross-platform / missing / soft-deleted groups for antigravity.
	require.ErrorIs(t, repo.BindGroups(ctx, grouped.ID, []int64{claudeGroup.ID}), service.ErrAntigravityGroupInvalid)
	require.ErrorIs(t, repo.BindGroups(ctx, grouped.ID, []int64{99999999}), service.ErrGroupNotFound)
	softDelGroup := mustCreateGroup(t, client, &service.Group{Name: "agy-g2-tx-softdel", Platform: service.PlatformAntigravity, RateMultiplier: 1})
	require.NoError(t, client.Group.DeleteOneID(softDelGroup.ID).Exec(ctx))
	require.ErrorIs(t, repo.BindGroups(ctx, grouped.ID, []int64{softDelGroup.ID}), service.ErrGroupNotFound)
	got, err = repo.GetByID(ctx, grouped.ID)
	require.NoError(t, err)
	require.Equal(t, []int64{agyGroup.ID}, got.GroupIDs)

	// B2: UpdateLocked atomically clears temp_unschedulable_until and reason.
	until := time.Now().Add(10 * time.Minute).UTC()
	require.NoError(t, repo.SetTempUnschedulable(ctx, grouped.ID, until, service.AntigravityTempUnschedReasonPrefix+"transient"))
	_, err = repo.UpdateLocked(ctx, grouped.ID, func(locked *service.Account) error {
		locked.TempUnschedulableUntil = nil
		locked.TempUnschedulableReason = ""
		return nil
	})
	require.NoError(t, err)
	got, err = repo.GetByID(ctx, grouped.ID)
	require.NoError(t, err)
	require.Nil(t, got.TempUnschedulableUntil)
	require.Empty(t, got.TempUnschedulableReason)

	// Switch row turned off inside DB rejects CreateWithGroups with ErrPlatformRetired.
	_, err = client.Setting.Delete().Where(dbsetting.KeyEQ(service.SettingKeyAntigravityPlatformEnabled)).Exec(ctx)
	require.NoError(t, err)
	require.ErrorIs(t, repo.CreateWithGroups(authCtx, newAcc("agy-g2-fail-switchoff"), nil), service.ErrPlatformRetired)
	orphans, err = client.Account.Query().Where(dbaccount.NameHasPrefix("agy-g2-fail-")).Count(ctx)
	require.NoError(t, err)
	require.Equal(t, 0, orphans)
}

type AntigravityOAuthSessionStoreSuite struct {
	IntegrationRedisSuite
	store service.AntigravityOAuthSessionStore
}

func (s *AntigravityOAuthSessionStoreSuite) SetupTest() {
	s.IntegrationRedisSuite.SetupTest()
	s.store = NewAntigravityOAuthSessionStore(s.rdb)
}

func (s *AntigravityOAuthSessionStoreSuite) TestAtomicConsumeAndAttemptCap() {
	sid := "sess-id-integration-1"
	sess := &service.AntigravityOAuthSession{
		State:        "expected-state",
		CodeVerifier: "verifier-1",
		CreatedAt:    time.Now().UTC(),
	}
	require.NoError(s.T(), s.store.Save(s.ctx, sid, sess, time.Minute))

	// First 4 mismatches do not delete the session; matching state still succeeds.
	for i := 0; i < 4; i++ {
		got, res, err := s.store.ConsumeMatchingState(s.ctx, sid, "wrong")
		require.NoError(s.T(), err)
		require.Nil(s.T(), got)
		require.Equal(s.T(), service.AntigravityConsumeStateMismatch, res)
	}
	got, res, err := s.store.ConsumeMatchingState(s.ctx, sid, "expected-state")
	require.NoError(s.T(), err)
	require.Equal(s.T(), service.AntigravityConsumeOK, res)
	require.Equal(s.T(), "verifier-1", got.CodeVerifier)

	// Re-consuming returns not_found.
	got, res, err = s.store.ConsumeMatchingState(s.ctx, sid, "expected-state")
	require.NoError(s.T(), err)
	require.Nil(s.T(), got)
	require.Equal(s.T(), service.AntigravityConsumeNotFound, res)

	// 5 mismatches exhaust and delete the session.
	sid2 := "sess-id-integration-2"
	require.NoError(s.T(), s.store.Save(s.ctx, sid2, sess, time.Minute))
	for i := 0; i < antigravityOAuthMaxStateAttempts; i++ {
		_, res, err := s.store.ConsumeMatchingState(s.ctx, sid2, "wrong")
		require.NoError(s.T(), err)
		require.Equal(s.T(), service.AntigravityConsumeStateMismatch, res)
	}
	_, res, err = s.store.ConsumeMatchingState(s.ctx, sid2, "expected-state")
	require.NoError(s.T(), err)
	require.Equal(s.T(), service.AntigravityConsumeNotFound, res)
}

func TestAntigravityOAuthSessionStoreSuite(t *testing.T) {
	suite.Run(t, new(AntigravityOAuthSessionStoreSuite))
}
