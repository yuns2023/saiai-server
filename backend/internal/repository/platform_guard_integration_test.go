//go:build integration

package repository

import (
	"errors"

	dbaccount "github.com/Wei-Shaw/sub2api/ent/account"
	dbgroup "github.com/Wei-Shaw/sub2api/ent/group"
	"github.com/Wei-Shaw/sub2api/ent/schema/mixins"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func (s *AccountRepoSuite) TestPlatformGuard_CreateRejectsUnsupported() {
	for platform, want := range map[string]error{
		service.PlatformGemini:      service.ErrPlatformRetired,
		service.PlatformAntigravity: service.ErrPlatformRetired,
		service.PlatformSora:        service.ErrPlatformRetired,
		"bogus":                     service.ErrPlatformUnsupported,
		"":                          service.ErrPlatformUnsupported,
	} {
		err := s.repo.Create(s.ctx, &service.Account{Name: "guard-" + platform, Platform: platform, Type: service.AccountTypeAPIKey, Status: service.StatusActive, Credentials: map[string]any{}, Extra: map[string]any{}})
		s.Require().ErrorIs(err, want, platform)
	}
	count, err := s.client.Account.Query().Where(dbaccount.NameHasPrefix("guard-")).Count(mixins.SkipSoftDelete(s.ctx))
	s.Require().NoError(err)
	s.Require().Zero(count)

	ok := &service.Account{Name: "guard-ok", Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey, Status: service.StatusActive, Credentials: map[string]any{}, Extra: map[string]any{}}
	s.Require().NoError(s.repo.Create(s.ctx, ok))
}

func (s *AccountRepoSuite) TestPlatformGuard_UpdateKeepsLegacyRowsButNeverMovesOntoUnsupported() {
	// A legacy gemini row (written before the whitelist) still saves unrelated
	// fields while its platform is unchanged.
	legacy := mustCreateAccount(s.T(), s.client, &service.Account{Name: "legacy-gemini", Platform: service.PlatformGemini})
	got, err := s.repo.GetByID(s.ctx, legacy.ID)
	s.Require().NoError(err)
	got.Name = "legacy-gemini-renamed"
	s.Require().NoError(s.repo.Update(s.ctx, got))
	reloaded, err := s.repo.GetByID(s.ctx, legacy.ID)
	s.Require().NoError(err)
	s.Require().Equal("legacy-gemini-renamed", reloaded.Name)
	s.Require().Equal(service.PlatformGemini, reloaded.Platform)

	// ...but cannot be moved to another unsupported platform.
	got.Platform = service.PlatformSora
	s.Require().ErrorIs(s.repo.Update(s.ctx, got), service.ErrPlatformRetired)

	// A supported row cannot be moved onto an unsupported platform.
	acc := mustCreateAccount(s.T(), s.client, &service.Account{Name: "anthropic-acc", Platform: service.PlatformAnthropic})
	cur, err := s.repo.GetByID(s.ctx, acc.ID)
	s.Require().NoError(err)
	cur.Platform = service.PlatformGemini
	s.Require().ErrorIs(s.repo.Update(s.ctx, cur), service.ErrPlatformRetired)
	cur.Platform = "bogus"
	s.Require().ErrorIs(s.repo.Update(s.ctx, cur), service.ErrPlatformUnsupported)
	stored, err := s.client.Account.Get(s.ctx, acc.ID)
	s.Require().NoError(err)
	s.Require().Equal(service.PlatformAnthropic, stored.Platform)

	// A soft-deleted legacy row: the guard compares against the stored
	// platform including deleted rows, so it never reports a platform error
	// for an unchanged platform.
	deleted := mustCreateAccount(s.T(), s.client, &service.Account{Name: "deleted-gemini", Platform: service.PlatformGemini})
	snapshot, err := s.repo.GetByID(s.ctx, deleted.ID)
	s.Require().NoError(err)
	s.Require().NoError(s.client.Account.DeleteOneID(deleted.ID).Exec(s.ctx))
	err = s.repo.Update(s.ctx, snapshot)
	s.Require().False(errors.Is(err, service.ErrPlatformRetired), "unexpected platform error: %v", err)
}

func (s *GroupRepoSuite) TestPlatformGuard_GroupCreateAndUpdate() {
	for platform, want := range map[string]error{
		service.PlatformGemini: service.ErrPlatformRetired,
		service.PlatformSora:   service.ErrPlatformRetired,
		"bogus":                service.ErrPlatformUnsupported,
	} {
		err := s.repo.Create(s.ctx, &service.Group{Name: "guard-g-" + platform, Platform: platform, Status: service.StatusActive, SubscriptionType: service.SubscriptionTypeStandard, RateMultiplier: 1})
		s.Require().ErrorIs(err, want, platform)
	}

	// Empty platform keeps its create-time meaning: anthropic.
	g := &service.Group{Name: "guard-g-empty", Status: service.StatusActive, SubscriptionType: service.SubscriptionTypeStandard, RateMultiplier: 1}
	s.Require().NoError(s.repo.Create(s.ctx, g))
	stored, err := s.tx.Client().Group.Get(s.ctx, g.ID)
	s.Require().NoError(err)
	s.Require().Equal(service.PlatformAnthropic, stored.Platform)

	// Supported group cannot be moved onto gemini.
	cur, err := s.repo.GetByID(s.ctx, g.ID)
	s.Require().NoError(err)
	cur.Platform = service.PlatformGemini
	s.Require().ErrorIs(s.repo.Update(s.ctx, cur), service.ErrPlatformRetired)
	stored, err = s.tx.Client().Group.Get(s.ctx, g.ID)
	s.Require().NoError(err)
	s.Require().Equal(service.PlatformAnthropic, stored.Platform)

	// Legacy gemini group: unrelated fields still save.
	legacy := mustCreateGroup(s.T(), s.tx.Client(), &service.Group{Name: "legacy-gemini-group", Platform: service.PlatformGemini, RateMultiplier: 1})
	lg, err := s.repo.GetByID(s.ctx, legacy.ID)
	s.Require().NoError(err)
	lg.Description = "kept for history"
	s.Require().NoError(s.repo.Update(s.ctx, lg))
	exists, err := s.tx.Client().Group.Query().Where(dbgroup.IDEQ(legacy.ID), dbgroup.DescriptionEQ("kept for history"), dbgroup.PlatformEQ(service.PlatformGemini)).Exist(s.ctx)
	s.Require().NoError(err)
	s.Require().True(exists)
}
