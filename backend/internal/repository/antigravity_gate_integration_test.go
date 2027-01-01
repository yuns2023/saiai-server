//go:build integration

package repository

import (
	"context"

	dbsetting "github.com/Wei-Shaw/sub2api/ent/setting"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// antigravityFixture creates, inside the suite transaction, one account of
// every shape the agy_v2 predicate must tell apart. Grouped ones are bound to
// group; ungrouped ones are not.
type antigravityFixture struct {
	anthropic, marked, markedDeleted                       int64
	unmarked, markerString, markerFalse                    int64
	ungroupedMarked, ungroupedUnmarked, ungroupedAnthropic int64
	group                                                  int64
}

func (s *AccountRepoSuite) createAntigravityFixture() antigravityFixture {
	t := s.T()
	g := mustCreateGroup(t, s.client, &service.Group{Name: "agy-g1-group", Platform: service.PlatformAntigravity, RateMultiplier: 1})
	mk := func(name, platform string, creds map[string]any, grouped bool) int64 {
		a := mustCreateAccount(t, s.client, &service.Account{Name: name, Platform: platform, Credentials: creds})
		if grouped {
			mustBindAccountToGroup(t, s.client, a.ID, g.ID, 1)
		}
		return a.ID
	}
	f := antigravityFixture{group: g.ID}
	f.anthropic = mk("agy-g1-anthropic", service.PlatformAnthropic, nil, true)
	f.marked = mk("agy-g1-marked", service.PlatformAntigravity, map[string]any{"agy_v2": true}, true)
	f.markedDeleted = mk("agy-g1-marked-deleted", service.PlatformAntigravity, map[string]any{"agy_v2": true}, true)
	f.unmarked = mk("agy-g1-legacy", service.PlatformAntigravity,
		map[string]any{"access_token": "old", "model_mapping": map[string]any{"claude-x": "gemini-y"}}, true)
	f.markerString = mk("agy-g1-marker-string", service.PlatformAntigravity, map[string]any{"agy_v2": "true"}, true)
	f.markerFalse = mk("agy-g1-marker-false", service.PlatformAntigravity, map[string]any{"agy_v2": false}, true)
	f.ungroupedMarked = mk("agy-g1-ungrouped-marked", service.PlatformAntigravity, map[string]any{"agy_v2": true}, false)
	f.ungroupedUnmarked = mk("agy-g1-ungrouped-legacy", service.PlatformAntigravity, nil, false)
	f.ungroupedAnthropic = mk("agy-g1-ungrouped-anthropic", service.PlatformAnthropic, nil, false)
	s.Require().NoError(s.client.Account.DeleteOneID(f.markedDeleted).Exec(s.ctx)) // soft delete
	return f
}

func fixtureIDs(f antigravityFixture) map[int64]bool {
	return map[int64]bool{
		f.anthropic: true, f.marked: true, f.markedDeleted: true, f.unmarked: true, f.markerString: true,
		f.markerFalse: true, f.ungroupedMarked: true, f.ungroupedUnmarked: true, f.ungroupedAnthropic: true,
	}
}

func onlyFixture(f antigravityFixture, accounts []service.Account) []int64 {
	ids := fixtureIDs(f)
	var out []int64
	for _, a := range accounts {
		if ids[a.ID] {
			out = append(out, a.ID)
		}
	}
	return out
}

// Historical (unmarked) antigravity rows, soft-deleted rows and markers that
// are not a JSON true never come back from the scheduling and token-refresh
// queries; anthropic rows are unaffected.
func (s *AccountRepoSuite) TestAntigravityMarker_ListQueries() {
	f := s.createAntigravityFixture()
	ctx := s.ctx

	active, err := s.repo.ListActive(ctx)
	s.Require().NoError(err)
	s.Require().ElementsMatch([]int64{f.anthropic, f.marked, f.ungroupedMarked, f.ungroupedAnthropic}, onlyFixture(f, active))

	byPlatform, err := s.repo.ListSchedulableByPlatform(ctx, service.PlatformAntigravity)
	s.Require().NoError(err)
	s.Require().ElementsMatch([]int64{f.marked, f.ungroupedMarked}, onlyFixture(f, byPlatform))

	byPlatforms, err := s.repo.ListSchedulableByPlatforms(ctx, []string{service.PlatformAntigravity, service.PlatformAnthropic})
	s.Require().NoError(err)
	s.Require().ElementsMatch([]int64{f.marked, f.ungroupedMarked, f.anthropic, f.ungroupedAnthropic}, onlyFixture(f, byPlatforms))

	ungrouped, err := s.repo.ListSchedulableUngroupedByPlatform(ctx, service.PlatformAntigravity)
	s.Require().NoError(err)
	s.Require().ElementsMatch([]int64{f.ungroupedMarked}, onlyFixture(f, ungrouped))

	ungroupedMulti, err := s.repo.ListSchedulableUngroupedByPlatforms(ctx, []string{service.PlatformAntigravity, service.PlatformAnthropic})
	s.Require().NoError(err)
	s.Require().ElementsMatch([]int64{f.ungroupedMarked, f.ungroupedAnthropic}, onlyFixture(f, ungroupedMulti))

	grouped, err := s.repo.ListSchedulableByGroupIDAndPlatform(ctx, f.group, service.PlatformAntigravity)
	s.Require().NoError(err)
	s.Require().ElementsMatch([]int64{f.marked}, onlyFixture(f, grouped))

	groupedMulti, err := s.repo.ListSchedulableByGroupIDAndPlatforms(ctx, f.group, []string{service.PlatformAntigravity, service.PlatformAnthropic})
	s.Require().NoError(err)
	s.Require().ElementsMatch([]int64{f.marked, f.anthropic}, onlyFixture(f, groupedMulti))

	// Anthropic-only queries are unchanged.
	anthropic, err := s.repo.ListSchedulableByPlatform(ctx, service.PlatformAnthropic)
	s.Require().NoError(err)
	s.Require().ElementsMatch([]int64{f.anthropic, f.ungroupedAnthropic}, onlyFixture(f, anthropic))

	// Admin listings (no platform filter, not scheduling) still show every
	// live row for inspection, historical ones included.
	listed, err := s.repo.ListByGroup(ctx, f.group)
	s.Require().NoError(err)
	s.Require().ElementsMatch([]int64{f.anthropic, f.marked, f.unmarked, f.markerString, f.markerFalse}, onlyFixture(f, listed))
}

// The account write guard keeps refusing antigravity even with every switch
// on (row and process): accounts arrive only with the OAuth flow of PR-G2.
func (s *AccountRepoSuite) TestAntigravityMarker_AccountCreateStaysRefused() {
	_, err := s.client.Setting.Create().SetKey(service.SettingKeyAntigravityPlatformEnabled).SetValue("true").Save(s.ctx)
	s.Require().NoError(err)
	domain.SetAntigravitySwitches(domain.AntigravitySwitches{PlatformEnabled: true, UserVisibleEnabled: true, SchedulingEnabled: true, GatewayEnabled: true})
	defer domain.SetAntigravitySwitches(domain.AntigravitySwitches{})
	err = s.repo.Create(s.ctx, &service.Account{Name: "agy-g1-create", Platform: service.PlatformAntigravity, Type: service.AccountTypeOAuth,
		Status: service.StatusActive, Credentials: map[string]any{"agy_v2": true}, Extra: map[string]any{}})
	s.Require().ErrorIs(err, service.ErrPlatformUnsupported)
}

func (s *GroupRepoSuite) setAntigravityPlatformRow(ctx context.Context, value string) {
	client := s.tx.Client()
	_, err := client.Setting.Delete().Where(dbsetting.KeyEQ(service.SettingKeyAntigravityPlatformEnabled)).Exec(ctx)
	s.Require().NoError(err)
	if value != "" {
		_, err = client.Setting.Create().SetKey(service.SettingKeyAntigravityPlatformEnabled).SetValue(value).Save(ctx)
		s.Require().NoError(err)
	}
}

// The repository group guard reads the switch row from the database right
// before the insert (not the process cache): only exactly "true" lets a new
// antigravity group in. No group is ever moved to or from antigravity.
func (s *GroupRepoSuite) TestAntigravityGroupCreateFollowsSwitchRow() {
	newGroup := func(name string) *service.Group {
		return &service.Group{Name: name, Platform: service.PlatformAntigravity, Status: service.StatusActive,
			SubscriptionType: service.SubscriptionTypeStandard, RateMultiplier: 1}
	}
	// The process gate does not matter here: only the row counts.
	domain.SetAntigravitySwitches(domain.AntigravitySwitches{PlatformEnabled: true})
	defer domain.SetAntigravitySwitches(domain.AntigravitySwitches{})
	for _, v := range []string{"", "false", "TRUE", "1", " true"} {
		s.setAntigravityPlatformRow(s.ctx, v)
		s.Require().ErrorIs(s.repo.Create(s.ctx, newGroup("agy-g1-off-"+v)), service.ErrPlatformRetired, "row %q", v)
	}

	s.setAntigravityPlatformRow(s.ctx, "true")
	g := newGroup("agy-g1-on")
	s.Require().NoError(s.repo.Create(s.ctx, g))
	stored, err := s.repo.GetByID(s.ctx, g.ID)
	s.Require().NoError(err)
	s.Require().Equal(service.PlatformAntigravity, stored.Platform)
	stored.Description = "owner self-use"
	s.Require().NoError(s.repo.Update(s.ctx, stored))

	claude := &service.Group{Name: "agy-g1-claude", Platform: service.PlatformAnthropic, Status: service.StatusActive,
		SubscriptionType: service.SubscriptionTypeStandard, RateMultiplier: 1}
	s.Require().NoError(s.repo.Create(s.ctx, claude))
	cur, err := s.repo.GetByID(s.ctx, claude.ID)
	s.Require().NoError(err)
	cur.Platform = service.PlatformAntigravity
	s.Require().ErrorIs(s.repo.Update(s.ctx, cur), service.ErrAntigravityGroupPlatformChange)
	reloaded, err := s.tx.Client().Group.Get(s.ctx, claude.ID)
	s.Require().NoError(err)
	s.Require().Equal(service.PlatformAnthropic, reloaded.Platform)

	// The other direction, even with the switch row off again.
	s.setAntigravityPlatformRow(s.ctx, "")
	for _, target := range []string{service.PlatformAnthropic, service.PlatformOpenAI} {
		agy, err := s.repo.GetByID(s.ctx, g.ID)
		s.Require().NoError(err)
		agy.Platform = target
		s.Require().ErrorIs(s.repo.Update(s.ctx, agy), service.ErrAntigravityGroupPlatformChange, target)
	}
	stillAgy, err := s.tx.Client().Group.Get(s.ctx, g.ID)
	s.Require().NoError(err)
	s.Require().Equal(service.PlatformAntigravity, stillAgy.Platform)
}

// The owner-facing (hosted) list excludes Antigravity and Grok accounts from
// mixed/other-platform groups (before counting and paginating) whenever their
// respective user-visible switch is off, includes them when on, and always
// requires a positive group ID. Admin listings are unchanged.
func (s *AccountRepoSuite) TestAntigravityHostedListFollowsPlatformVisibility() {
	t := s.T()
	t.Cleanup(func() {
		domain.SetAntigravitySwitches(domain.AntigravitySwitches{})
		domain.SetGrokSwitches(domain.GrokSwitches{})
	})

	g := mustCreateGroup(t, s.client, &service.Group{Name: "agy-g1-hosted-mixed", Platform: service.PlatformAnthropic, RateMultiplier: 1})
	var claudeIDs, agyIDs, grokIDs []int64
	for i, creds := range []map[string]any{{"agy_v2": true}, {"access_token": "old"}} {
		a := mustCreateAccount(t, s.client, &service.Account{Name: "agy-g1-hosted-agy-" + string(rune('a'+i)), Platform: service.PlatformAntigravity, Credentials: creds})
		mustBindAccountToGroup(t, s.client, a.ID, g.ID, 1)
		agyIDs = append(agyIDs, a.ID)
	}
	grokAcc := mustCreateAccount(t, s.client, &service.Account{Name: "agy-g1-hosted-grok-a", Platform: service.PlatformGrok, Credentials: map[string]any{"grok_v1": true}})
	mustBindAccountToGroup(t, s.client, grokAcc.ID, g.ID, 1)
	grokIDs = append(grokIDs, grokAcc.ID)
	for i := 0; i < 3; i++ {
		a := mustCreateAccount(t, s.client, &service.Account{Name: "agy-g1-hosted-claude-" + string(rune('a'+i)), Platform: service.PlatformAnthropic})
		mustBindAccountToGroup(t, s.client, a.ID, g.ID, 1)
		claudeIDs = append(claudeIDs, a.ID)
	}

	// Switches OFF: Antigravity and Grok rows are excluded before counting/paginating.
	domain.SetAntigravitySwitches(domain.AntigravitySwitches{})
	domain.SetGrokSwitches(domain.GrokSwitches{})
	page1, p1, err := s.repo.ListHostedGroupAccounts(s.ctx, pagination.PaginationParams{Page: 1, PageSize: 2}, g.ID)
	s.Require().NoError(err)
	s.Require().Equal(int64(3), p1.Total)
	s.Require().Equal(2, p1.Pages)
	page2, _, err := s.repo.ListHostedGroupAccounts(s.ctx, pagination.PaginationParams{Page: 2, PageSize: 2}, g.ID)
	s.Require().NoError(err)
	var got []int64
	for _, a := range append(page1, page2...) {
		s.Require().Equal(service.PlatformAnthropic, a.Platform)
		got = append(got, a.ID)
	}
	s.Require().ElementsMatch(claudeIDs, got)

	// Antigravity user-visible ON, Grok OFF: Antigravity included, Grok still excluded.
	domain.SetAntigravitySwitches(domain.AntigravitySwitches{PlatformEnabled: true, UserVisibleEnabled: true})
	allAgyVisible, pAgy, err := s.repo.ListHostedGroupAccounts(s.ctx, pagination.PaginationParams{Page: 1, PageSize: 20}, g.ID)
	s.Require().NoError(err)
	s.Require().Equal(int64(5), pAgy.Total)
	var gotAgyVisible []int64
	for _, a := range allAgyVisible {
		s.Require().NotEqual(service.PlatformGrok, a.Platform)
		gotAgyVisible = append(gotAgyVisible, a.ID)
	}
	s.Require().ElementsMatch(append(append([]int64{}, claudeIDs...), agyIDs...), gotAgyVisible)

	// Both user-visible ON: Antigravity and Grok both included.
	domain.SetGrokSwitches(domain.GrokSwitches{PlatformEnabled: true, UserVisibleEnabled: true})
	allVisible, pAll, err := s.repo.ListHostedGroupAccounts(s.ctx, pagination.PaginationParams{Page: 1, PageSize: 20}, g.ID)
	s.Require().NoError(err)
	s.Require().Equal(int64(6), pAll.Total)
	var gotAll []int64
	for _, a := range allVisible {
		gotAll = append(gotAll, a.ID)
	}
	expectedAll := append(append(append([]int64{}, claudeIDs...), agyIDs...), grokIDs...)
	s.Require().ElementsMatch(expectedAll, gotAll)

	// Unscoped groupID <= 0 is always refused.
	_, _, err = s.repo.ListHostedGroupAccounts(s.ctx, pagination.PaginationParams{Page: 1, PageSize: 20}, 0)
	s.Require().ErrorIs(err, service.ErrGroupNotFound, "never an unscoped list")

	// Admin list ignores user-visible switches.
	domain.SetAntigravitySwitches(domain.AntigravitySwitches{})
	domain.SetGrokSwitches(domain.GrokSwitches{})
	admin, ap, err := s.repo.ListWithFilters(s.ctx, pagination.PaginationParams{Page: 1, PageSize: 20}, "", "", "", "", g.ID, service.AccountListSort{})
	s.Require().NoError(err)
	s.Require().Equal(int64(6), ap.Total)
	s.Require().Len(admin, 6)
}
