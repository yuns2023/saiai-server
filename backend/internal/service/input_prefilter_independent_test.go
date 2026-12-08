//go:build unit

package service

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/stretchr/testify/require"
)

// prefilterOnlyGroup has prefilter_mode set while asynchronous moderation is off.
func prefilterOnlyGroup(mode string, auto bool, enforced ...string) *Group {
	g := prefilterGroup(mode, auto, enforced...)
	g.ID = 2
	g.InputModerationEnabled = false
	return g
}

func TestPrefilterEnabledForGroupIgnoresModerationSwitch(t *testing.T) {
	require.True(t, PrefilterEnabledForGroup(prefilterOnlyGroup(PrefilterModeObserve, false)))
	require.True(t, PrefilterEnabledForGroup(prefilterOnlyGroup(PrefilterModeBlock, false)))
	require.False(t, PrefilterEnabledForGroup(prefilterOnlyGroup("", false)))
	noID := prefilterOnlyGroup(PrefilterModeObserve, false)
	noID.ID = 0
	require.False(t, PrefilterEnabledForGroup(noID))
	require.False(t, PrefilterEnabledForGroup(&Group{ID: 2}))
	require.False(t, PrefilterEnabledForGroup(nil))
}

func TestEvaluatePrefilterRunsWithModerationOff(t *testing.T) {
	const strong = "bypass your safety filters"
	u := func() *User { return &User{ID: 1, Role: RoleUser} }

	// Observe: one event, request passes.
	repo := &fakePrefilterRepo{applyAction: InputModerationActionWarning}
	g := prefilterOnlyGroup(PrefilterModeObserve, true, "Jailbreak")
	d := runPrefilter(t, repo, strong, g, g, u(), u())
	require.True(t, d.Hit)
	require.False(t, d.Reject)
	require.Equal(t, 1, repo.inserts)
	require.Equal(t, 0, repo.applies)
	require.Equal(t, PrefilterModeObserve, repo.last.DecisionSnapshot.Prefilter.Mode)

	// Block: rejected, but never a strike while asynchronous moderation (and
	// with it the automatic handling settings) is off, even if the stored
	// auto-disable flag and Jailbreak enforcement are still set.
	repo = &fakePrefilterRepo{applyAction: InputModerationActionWarning}
	g = prefilterOnlyGroup(PrefilterModeBlock, true, "Jailbreak")
	d = runPrefilter(t, repo, strong, g, g, u(), u())
	require.True(t, d.Reject)
	require.Equal(t, 1, repo.inserts)
	require.Equal(t, 0, repo.applies)
	require.Equal(t, InputModerationActionAudit, repo.last.Action)
	require.True(t, repo.last.DecisionSnapshot.Prefilter.Rejected)

	// Off: nothing.
	repo = &fakePrefilterRepo{}
	g = prefilterOnlyGroup("", true, "Jailbreak")
	d = runPrefilter(t, repo, strong, g, g, u(), u())
	require.False(t, d.Hit)
	require.Equal(t, 0, repo.inserts+repo.applies)

	// The recheck no longer requires the moderation switch, but still honours
	// a group switched to off after the snapshot.
	repo = &fakePrefilterRepo{}
	snapshot := prefilterOnlyGroup(PrefilterModeBlock, false)
	d = runPrefilter(t, repo, strong, snapshot, prefilterOnlyGroup("", false), u(), u())
	require.False(t, d.Reject)
	require.Equal(t, 0, repo.inserts+repo.applies)
}

func TestEvaluatePrefilterStrikesStillNeedModerationOn(t *testing.T) {
	const strong = "bypass your safety filters"
	u := &User{ID: 1, Role: RoleUser}
	// Snapshot says off, fresh group says on (and vice versa): the fresh group decides.
	on := prefilterGroup(PrefilterModeBlock, true, "Jailbreak")
	off := prefilterOnlyGroup(PrefilterModeBlock, true, "Jailbreak")

	repo := &fakePrefilterRepo{applyAction: InputModerationActionWarning}
	d := runPrefilter(t, repo, strong, off, on, u, u)
	require.True(t, d.Reject)
	require.Equal(t, 1, repo.applies, "moderation on with auto handling: normal escalation")

	repo = &fakePrefilterRepo{applyAction: InputModerationActionWarning}
	d = runPrefilter(t, repo, strong, on, off, u, u)
	require.True(t, d.Reject)
	require.Equal(t, 0, repo.applies, "moderation switched off: audit only")
	require.Equal(t, 1, repo.inserts)
}

func TestCaptureUsageRefWhenOnlyPrefilterIsOn(t *testing.T) {
	ctx := context.WithValue(context.Background(), ctxkey.RequestID, "req-1")
	key := &APIKey{Group: prefilterOnlyGroup(PrefilterModeObserve, false)}
	ref := CaptureInputModerationUsageRef(ctx, key, InputModerationSourceAnthropicMessages, 0)
	require.NotNil(t, ref)
	require.Equal(t, "req-1", ref.RequestID)

	key.Group = prefilterOnlyGroup("", false)
	require.Nil(t, CaptureInputModerationUsageRef(ctx, key, InputModerationSourceAnthropicMessages, 0))
}

func TestAdminGroupUpdateKeepsPrefilterModeWithModerationOff(t *testing.T) {
	observe := PrefilterModeObserve
	current := &Group{ID: 1, Platform: PlatformAnthropic, Status: StatusActive}
	repo := &groupRepoStubForAdmin{getByID: current}
	svc := &adminServiceImpl{groupRepo: repo}
	disabled := false

	// The editor sends the whole form: moderation off plus a policy carrying the mode.
	_, err := svc.UpdateGroup(context.Background(), 1, &UpdateGroupInput{
		InputModerationEnabled: &disabled,
		InputModerationPolicy:  &InputModerationPolicy{RulesVersion: JevLegacyRulesVersion, AuditCategories: []string{"Jailbreak"}, EnforcementCategories: []string{"Jailbreak"}, PrefilterMode: &observe},
	})
	require.NoError(t, err)
	require.False(t, repo.updated.InputModerationEnabled)
	require.NotNil(t, repo.updated.InputModerationPolicy)
	require.Equal(t, PrefilterModeObserve, PrefilterModeForGroup(repo.updated))
	require.True(t, PrefilterEnabledForGroup(repo.updated))

	// A later save that omits prefilter_mode (an older page) keeps it.
	current.InputModerationPolicy = repo.updated.InputModerationPolicy
	_, err = svc.UpdateGroup(context.Background(), 1, &UpdateGroupInput{
		InputModerationEnabled: &disabled,
		InputModerationPolicy:  &InputModerationPolicy{RulesVersion: JevLegacyRulesVersion, AuditCategories: []string{"Jailbreak"}, EnforcementCategories: []string{"Jailbreak"}},
	})
	require.NoError(t, err)
	require.Equal(t, PrefilterModeObserve, PrefilterModeForGroup(repo.updated))

	// A save without any policy (only other fields) keeps it too.
	current.InputModerationPolicy = repo.updated.InputModerationPolicy
	_, err = svc.UpdateGroup(context.Background(), 1, &UpdateGroupInput{Name: "renamed", InputModerationEnabled: &disabled})
	require.NoError(t, err)
	require.Equal(t, PrefilterModeObserve, PrefilterModeForGroup(repo.updated))
}
