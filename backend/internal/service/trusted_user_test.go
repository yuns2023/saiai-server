//go:build unit

package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestTrustedUserAccountScope(t *testing.T) {
	for _, typ := range []string{AccountTypeOAuth, AccountTypeSetupToken, AccountTypeAPIKey} {
		for _, mode := range []string{"carpool", "shared", "pinned", "single_device"} {
			t.Run(typ+"/"+mode, func(t *testing.T) {
				a := &Account{Platform: PlatformAnthropic, Type: typ, Extra: map[string]any{"claude_oauth_mode": mode, "claude_oauth_carpool_trusted_only": true}}
				restricted := mode == "carpool" && typ != AccountTypeAPIKey
				require.Equal(t, restricted, a.IsTrustedUserOnly())
				require.Equal(t, !restricted, accountAllowsUser(context.Background(), a))
				require.True(t, accountAllowsUser(WithTrustedUser(context.Background(), true), a))
			})
		}
	}
	require.False(t, (*Account)(nil).IsTrustedUserOnly())
	require.False(t, (&Account{Platform: PlatformAnthropic, Type: AccountTypeOAuth}).IsTrustedUserOnly())
}

func TestTrustedUserSelection(t *testing.T) {
	// Exercise both selectors, native and mixed platform paths, model routes,
	// confirmed/pending/prefetched sticky, and removal of the only fallback.
	for _, load := range []bool{false, true} {
		for _, mixed := range []bool{false, true} {
			for _, route := range []bool{false, true} {
				for _, binding := range []string{"none", "confirmed", "pending", "prefetched"} {
					for _, trusted := range []bool{false, true} {
						for _, fallback := range []bool{false, true} {
							name := fmt.Sprintf("load=%v/mixed=%v/route=%v/binding=%s/trusted=%v/fallback=%v", load, mixed, route, binding, trusted, fallback)
							t.Run(name, func(t *testing.T) {
								groupID := int64(7)
								restricted := Account{ID: 1, Platform: PlatformAnthropic, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 5, Priority: 1, AccountGroups: []AccountGroup{{GroupID: groupID}}, Extra: map[string]any{"claude_oauth_mode": "carpool", "claude_oauth_carpool_trusted_only": true}}
								normal := restricted
								normal.ID = 2
								normal.Priority = 2
								normal.Extra = nil
								repo := &mockAccountRepoForPlatform{accounts: []Account{restricted}, accountsByID: map[int64]*Account{1: &restricted, 2: &normal}}
								if fallback {
									repo.accounts = append(repo.accounts, normal)
								}
								cache := &oauthStickyGatewayCacheStub{}
								session := ""
								if binding != "none" {
									session = "existing-session"
								}
								if binding == "confirmed" || binding == "prefetched" {
									cache.binding = 1
								}
								if binding == "pending" {
									cache.pendingBinding = 1
								}
								cfg := testConfig()
								cfg.Gateway.Scheduling.LoadBatchEnabled = load
								group := &Group{ID: groupID, Platform: PlatformAnthropic, Status: StatusActive, Hydrated: true, ModelRoutingEnabled: route, ModelRouting: map[string][]int64{"claude-test": {1}}}
								svc := &GatewayService{accountRepo: repo, cache: cache, cfg: cfg, groupRepo: &mockGroupRepoForGateway{groups: map[int64]*Group{groupID: group}}}
								if load {
									svc.concurrencyService = NewConcurrencyService(stubConcurrencyCache{})
								}
								ctx := WithTrustedUser(context.Background(), trusted)
								if !mixed {
									ctx = context.WithValue(ctx, ctxkey.ForcePlatform, PlatformAnthropic)
								}
								if binding == "prefetched" {
									ctx = WithPrefetchedStickySession(ctx, 1, groupID, false)
								}
								result, err := svc.SelectAccountWithLoadAwareness(ctx, &groupID, session, "claude-test", nil, "")
								if !trusted && !fallback {
									require.ErrorIs(t, err, ErrNoAvailableAccounts)
									require.Nil(t, result)
									return
								}
								require.NoError(t, err)
								expected := int64(2)
								if trusted {
									expected = 1
								}
								require.Equal(t, expected, result.Account.ID)
								if result.ReleaseFunc != nil {
									result.ReleaseFunc()
								}
								if !trusted {
									require.NotEqual(t, int64(1), cache.pendingSetAccount, "must never create a restricted pending binding")
								}
							})
						}
					}
				}
			}
		}
	}
}

func TestTrustedUserRevocationAndAccountToggle(t *testing.T) {
	account := Account{ID: 1, Platform: PlatformAnthropic, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 5, Extra: map[string]any{"claude_oauth_carpool_trusted_only": true}}
	repo := &mockAccountRepoForPlatform{accounts: []Account{account}, accountsByID: map[int64]*Account{1: &account}}
	cache := &oauthStickyGatewayCacheStub{binding: 1}
	svc := &GatewayService{accountRepo: repo, cache: cache, cfg: testConfig()}
	_, err := svc.SelectAccount(WithTrustedUser(context.Background(), true), nil, "session")
	require.NoError(t, err)
	_, err = svc.SelectAccount(context.Background(), nil, "session")
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	account.Extra["claude_oauth_carpool_trusted_only"] = false
	_, err = svc.SelectAccount(context.Background(), nil, "session")
	require.NoError(t, err)
	account.Extra["claude_oauth_carpool_trusted_only"] = true
	_, err = svc.SelectAccount(context.Background(), nil, "session")
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	stats := svc.collectSelectionFailureStats(context.Background(), repo.accounts, "", PlatformAnthropic, nil, true)
	require.Equal(t, 1, stats.TrustedUserRequired)
}

func TestTrustedUserForwardGuard(t *testing.T) {
	a := &Account{Platform: PlatformAnthropic, Type: AccountTypeOAuth, Extra: map[string]any{"claude_oauth_carpool_trusted_only": true}}
	svc := &GatewayService{}
	_, err := svc.Forward(context.Background(), nil, a, &ParsedRequest{})
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	err = svc.ForwardCountTokens(context.Background(), c, a, &ParsedRequest{})
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
}

func TestTrustedUserAuthSnapshot(t *testing.T) {
	svc := &APIKeyService{}
	for _, trusted := range []bool{false, true} {
		original := &APIKey{ID: 1, UserID: 7, User: &User{ID: 7, IsTrusted: trusted}}
		data, err := json.Marshal(svc.snapshotFromAPIKey(original))
		require.NoError(t, err)
		var snapshot APIKeyAuthSnapshot
		require.NoError(t, json.Unmarshal(data, &snapshot))
		require.Equal(t, trusted, svc.snapshotToAPIKey("test-key", &snapshot).User.IsTrusted)
	}
	var old APIKeyAuthSnapshot
	require.NoError(t, json.Unmarshal([]byte(`{"user":{"id":7}}`), &old))
	require.False(t, svc.snapshotToAPIKey("test-key", &old).User.IsTrusted)
}

func TestAdminService_UpdateUserTrustInvalidatesCache(t *testing.T) {
	repo := &balanceUserRepoStub{userRepoStub: &userRepoStub{user: &User{ID: 7, Status: StatusActive}}}
	invalidator := &authCacheInvalidatorStub{}
	svc := &adminServiceImpl{userRepo: repo, authCacheInvalidator: invalidator}
	for _, trusted := range []bool{true, false} {
		updated, err := svc.UpdateUser(context.Background(), 7, &UpdateUserInput{IsTrusted: &trusted})
		require.NoError(t, err)
		require.Equal(t, trusted, updated.IsTrusted)
	}
	require.Equal(t, []int64{7, 7}, invalidator.userIDs)
	_, err := svc.UpdateUser(context.Background(), 7, &UpdateUserInput{})
	require.NoError(t, err)
	require.Len(t, invalidator.userIDs, 2)
}

func TestSpecifiedUserSelection(t *testing.T) {
	// Exercise both selectors, native and mixed platform paths, model routes,
	// confirmed/pending/prefetched sticky, and removal of the only fallback.
	for _, load := range []bool{false, true} {
		for _, mixed := range []bool{false, true} {
			for _, route := range []bool{false, true} {
				for _, binding := range []string{"none", "confirmed", "pending", "prefetched"} {
					for _, trusted := range []bool{false, true} {
						for _, fallback := range []bool{false, true} {
							name := fmt.Sprintf("load=%v/mixed=%v/route=%v/binding=%s/trusted=%v/fallback=%v", load, mixed, route, binding, trusted, fallback)
							t.Run(name, func(t *testing.T) {
								groupID := int64(7)
								restricted := Account{ID: 1, Platform: PlatformAnthropic, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 5, Priority: 1, AccountGroups: []AccountGroup{{GroupID: groupID}}, Extra: map[string]any{"claude_oauth_mode": "carpool", "claude_oauth_carpool_users_only": true}}
								restricted.CarpoolUserIDs = []int64{7}
								normal := restricted
								normal.ID = 2
								normal.Priority = 2
								normal.Extra = nil
								repo := &mockAccountRepoForPlatform{accounts: []Account{restricted}, accountsByID: map[int64]*Account{1: &restricted, 2: &normal}}
								if fallback {
									repo.accounts = append(repo.accounts, normal)
								}
								cache := &oauthStickyGatewayCacheStub{}
								session := ""
								if binding != "none" {
									session = "existing-session"
								}
								if binding == "confirmed" || binding == "prefetched" {
									cache.binding = 1
								}
								if binding == "pending" {
									cache.pendingBinding = 1
								}
								cfg := testConfig()
								cfg.Gateway.Scheduling.LoadBatchEnabled = load
								group := &Group{ID: groupID, Platform: PlatformAnthropic, Status: StatusActive, Hydrated: true, ModelRoutingEnabled: route, ModelRouting: map[string][]int64{"claude-test": {1}}}
								svc := &GatewayService{accountRepo: repo, cache: cache, cfg: cfg, groupRepo: &mockGroupRepoForGateway{groups: map[int64]*Group{groupID: group}}}
								if load {
									svc.concurrencyService = NewConcurrencyService(stubConcurrencyCache{})
								}
								id := int64(8)
								if trusted {
									id = 7
								}
								ctx := WithAccountUserID(context.Background(), id)
								if !mixed {
									ctx = context.WithValue(ctx, ctxkey.ForcePlatform, PlatformAnthropic)
								}
								if binding == "prefetched" {
									ctx = WithPrefetchedStickySession(ctx, 1, groupID, false)
								}
								result, err := svc.SelectAccountWithLoadAwareness(ctx, &groupID, session, "claude-test", nil, "")
								if !trusted && !fallback {
									require.ErrorIs(t, err, ErrNoAvailableAccounts)
									require.Nil(t, result)
									return
								}
								require.NoError(t, err)
								expected := int64(2)
								if trusted {
									expected = 1
								}
								require.Equal(t, expected, result.Account.ID)
								if result.ReleaseFunc != nil {
									result.ReleaseFunc()
								}
								if !trusted {
									require.NotEqual(t, int64(1), cache.pendingSetAccount, "must never create a restricted pending binding")
								}
							})
						}
					}
				}
			}
		}
	}
}

func TestCarpoolUserConditionsIntersection(t *testing.T) {
	for _, trustSwitch := range []bool{false, true} {
		for _, listSwitch := range []bool{false, true} {
			for _, trusted := range []bool{false, true} {
				for _, member := range []bool{false, true} {
					a := &Account{Platform: PlatformAnthropic, Type: AccountTypeOAuth, CarpoolUserIDs: []int64{7}, Extra: map[string]any{"claude_oauth_mode": "carpool", "claude_oauth_carpool_trusted_only": trustSwitch, "claude_oauth_carpool_users_only": listSwitch}}
					id := int64(8)
					if member {
						id = 7
					}
					ctx := WithAccountUserID(WithTrustedUser(context.Background(), trusted), id)
					require.Equal(t, (!trustSwitch || trusted) && (!listSwitch || member), accountAllowsUser(ctx, a))
					if listSwitch {
						a.CarpoolUserIDs = nil
						require.False(t, accountAllowsUser(ctx, a))
						require.False(t, accountAllowsUser(context.Background(), a))
					}
				}
			}
		}
	}
}

func TestCarpoolKeyAllowlist(t *testing.T) {
	for _, trustSwitch := range []bool{false, true} {
		for _, trusted := range []bool{false, true} {
			for _, userMember := range []bool{false, true} {
				for _, keyMember := range []bool{false, true} {
					a := &Account{Platform: PlatformAnthropic, Type: AccountTypeOAuth, CarpoolUserIDs: []int64{7}, CarpoolAPIKeys: []CarpoolAPIKeyRef{{ID: 30, UserID: 8}}, Extra: map[string]any{"claude_oauth_mode": "carpool", "claude_oauth_carpool_trusted_only": trustSwitch, "claude_oauth_carpool_users_only": true}}
					userID, keyID := int64(8), int64(31)
					if userMember {
						userID = 7
					}
					if keyMember {
						keyID = 30
					}
					ctx := WithAccountAPIKeyID(WithAccountUserID(WithTrustedUser(context.Background(), trusted), userID), keyID)
					name := fmt.Sprintf("trustSwitch=%v/trusted=%v/user=%v/key=%v", trustSwitch, trusted, userMember, keyMember)
					require.Equal(t, (!trustSwitch || trusted) && (userMember || keyMember), accountAllowsUser(ctx, a), name)
				}
			}
		}
	}

	a := &Account{Platform: PlatformAnthropic, Type: AccountTypeOAuth, CarpoolAPIKeys: []CarpoolAPIKeyRef{{ID: 30}}, Extra: map[string]any{"claude_oauth_mode": "carpool", "claude_oauth_carpool_users_only": true}}
	require.False(t, accountAllowsUser(WithAccountUserID(context.Background(), 8), a), "missing key identity must not match")
	require.False(t, accountAllowsUser(WithAccountAPIKeyID(context.Background(), 30), a), "missing user identity must not match")
	a.Extra["claude_oauth_carpool_users_only"] = false
	require.True(t, accountAllowsUser(WithAccountUserID(context.Background(), 8), a), "key list is inert while the switch is off")
}

func TestCarpoolKeyAllowlistSelection(t *testing.T) {
	for _, load := range []bool{false, true} {
		for _, tc := range []struct{ member, restrictedExcluded bool }{{false, false}, {true, false}, {true, true}} {
			member := tc.member
			t.Run(fmt.Sprintf("load=%v/member=%v/excluded=%v", load, member, tc.restrictedExcluded), func(t *testing.T) {
				groupID := int64(7)
				restricted := Account{ID: 1, Platform: PlatformAnthropic, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 5, Priority: 1, AccountGroups: []AccountGroup{{GroupID: groupID}}, Extra: map[string]any{"claude_oauth_mode": "carpool", "claude_oauth_carpool_users_only": true}}
				restricted.CarpoolAPIKeys = []CarpoolAPIKeyRef{{ID: 30, UserID: 8}}
				normal := restricted
				normal.ID = 2
				normal.Priority = 2
				normal.Extra = nil
				repo := &mockAccountRepoForPlatform{accounts: []Account{restricted, normal}, accountsByID: map[int64]*Account{1: &restricted, 2: &normal}}
				cfg := testConfig()
				cfg.Gateway.Scheduling.LoadBatchEnabled = load
				group := &Group{ID: groupID, Platform: PlatformAnthropic, Status: StatusActive, Hydrated: true}
				svc := &GatewayService{accountRepo: repo, cache: &oauthStickyGatewayCacheStub{}, cfg: cfg, groupRepo: &mockGroupRepoForGateway{groups: map[int64]*Group{groupID: group}}}
				if load {
					svc.concurrencyService = NewConcurrencyService(stubConcurrencyCache{})
				}
				// Same owner, different keys: only the listed key reaches the restricted account.
				keyID := int64(31)
				if member {
					keyID = 30
				}
				ctx := context.WithValue(WithAccountAPIKeyID(WithAccountUserID(context.Background(), 8), keyID), ctxkey.ForcePlatform, PlatformAnthropic)
				// A listed key whose restricted account is unavailable falls back to the shared pool.
				var excluded map[int64]struct{}
				if tc.restrictedExcluded {
					excluded = map[int64]struct{}{1: {}}
				}
				result, err := svc.SelectAccountWithLoadAwareness(ctx, &groupID, "", "claude-test", excluded, "")
				require.NoError(t, err)
				expected := int64(2)
				if member && !tc.restrictedExcluded {
					expected = 1
				}
				require.Equal(t, expected, result.Account.ID)
				if result.ReleaseFunc != nil {
					result.ReleaseFunc()
				}
			})
		}
	}
}

type carpoolKeyRepoStub struct {
	apiKeyRepoStub
	keys    map[int64]*APIKey
	lookups []int64
}

func (s *carpoolKeyRepoStub) GetByID(_ context.Context, id int64) (*APIKey, error) {
	s.lookups = append(s.lookups, id)
	if key, ok := s.keys[id]; ok {
		return key, nil
	}
	return nil, ErrAPIKeyNotFound
}

func TestResolveCarpoolAPIKeys(t *testing.T) {
	repo := &carpoolKeyRepoStub{keys: map[int64]*APIKey{30: {ID: 30, UserID: 8, Name: "team-a"}, 31: {ID: 31, UserID: 9, Name: "team-b"}}}
	svc := &adminServiceImpl{apiKeyRepo: repo}

	refs, err := svc.resolveCarpoolAPIKeys(context.Background(), []int64{30, 31, 30})
	require.NoError(t, err)
	require.Equal(t, []CarpoolAPIKeyRef{{ID: 30, UserID: 8, Name: "team-a"}, {ID: 31, UserID: 9, Name: "team-b"}}, refs)
	require.Equal(t, []int64{30, 31}, repo.lookups, "duplicates are looked up once")

	refs, err = svc.resolveCarpoolAPIKeys(context.Background(), []int64{})
	require.NoError(t, err)
	require.Empty(t, refs)

	for name, ids := range map[string][]int64{"missing or deleted": {30, 99}, "non-positive": {0}} {
		_, err = svc.resolveCarpoolAPIKeys(context.Background(), ids)
		require.Error(t, err, name)
		require.Equal(t, http.StatusBadRequest, infraerrors.Code(err), name)
	}

	repo.lookups = nil
	tooMany := make([]int64, maxCarpoolAPIKeys+1)
	for i := range tooMany {
		tooMany[i] = 30
	}
	_, err = svc.resolveCarpoolAPIKeys(context.Background(), tooMany)
	require.Equal(t, http.StatusBadRequest, infraerrors.Code(err))
	require.Empty(t, repo.lookups, "oversized lists are rejected before any lookup, duplicates included")
}

func TestHostedDisclosureCountsCarpoolKeyOwners(t *testing.T) {
	a := &Account{GroupIDs: []int64{10}, CarpoolAPIKeys: []CarpoolAPIKeyRef{{ID: 30, UserID: 1}}}
	require.True(t, hostedAccountUsedOnlyBy(a, 10, 1))
	a.CarpoolAPIKeys = append(a.CarpoolAPIKeys, CarpoolAPIKeyRef{ID: 31, UserID: 2})
	require.False(t, hostedAccountUsedOnlyBy(a, 10, 1))
}

func TestAccountAllowlistAcrossAllPlatformsAndModes(t *testing.T) {
	cases := []struct {
		name     string
		platform string
		typ      string
		mode     string
	}{
		{"anthropic/carpool", PlatformAnthropic, AccountTypeOAuth, ClaudeOAuthModeCarpool},
		{"anthropic/single_device", PlatformAnthropic, AccountTypeOAuth, ClaudeOAuthModeSingleDevice},
		{"anthropic/shared", PlatformAnthropic, AccountTypeOAuth, ClaudeOAuthModeShared},
		{"anthropic/pinned", PlatformAnthropic, AccountTypeOAuth, ClaudeOAuthModePinned},
		{"anthropic/setup_single_device", PlatformAnthropic, AccountTypeSetupToken, ClaudeOAuthModeSingleDevice},
		{"anthropic/apikey", PlatformAnthropic, AccountTypeAPIKey, ""},
		{"anthropic/bedrock", PlatformAnthropic, AccountTypeBedrock, ""},
		{"openai/oauth", PlatformOpenAI, AccountTypeOAuth, ""},
		{"openai/apikey", PlatformOpenAI, AccountTypeAPIKey, ""},
		{"antigravity/oauth", PlatformAntigravity, AccountTypeOAuth, ""},
		{"gemini/oauth", PlatformGemini, AccountTypeOAuth, ""},
		{"gemini/apikey", PlatformGemini, AccountTypeAPIKey, ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			extra := map[string]any{"claude_oauth_carpool_users_only": true}
			if tc.mode != "" {
				extra["claude_oauth_mode"] = tc.mode
			}
			acc := &Account{
				ID:             42,
				Platform:       tc.platform,
				Type:           tc.typ,
				CarpoolUserIDs: []int64{7},
				CarpoolAPIKeys: []CarpoolAPIKeyRef{{ID: 30, UserID: 8}},
				Extra:          extra,
			}

			// Listed user's key is allowed; listed single key is allowed; same user's unlisted key is denied.
			require.True(t, accountAllowsUser(WithAccountAPIKeyID(WithAccountUserID(context.Background(), 7), 99), acc))
			require.True(t, accountAllowsUser(WithAccountAPIKeyID(WithAccountUserID(context.Background(), 8), 30), acc))
			require.False(t, accountAllowsUser(WithAccountAPIKeyID(WithAccountUserID(context.Background(), 8), 31), acc))
			require.False(t, accountAllowsUser(WithAccountAPIKeyID(WithAccountUserID(context.Background(), 9), 99), acc))
			require.False(t, accountAllowsUser(context.Background(), acc))

			// Admin deny list always overrides allowlist.
			deniedCtx := WithAccountDenySets(
				WithAccountAPIKeyID(WithAccountUserID(context.Background(), 8), 30),
				nil,
				[]int64{42},
			)
			require.False(t, accountAllowsUser(deniedCtx, acc))

			// Empty allowlists deny everyone when switch is on.
			emptyAcc := *acc
			emptyAcc.CarpoolUserIDs = nil
			emptyAcc.CarpoolAPIKeys = nil
			require.False(t, accountAllowsUser(WithAccountAPIKeyID(WithAccountUserID(context.Background(), 8), 30), &emptyAcc))

			// Switch off makes allowlist inert.
			offAcc := *acc
			offAcc.Extra = map[string]any{"claude_oauth_carpool_users_only": false}
			if tc.mode != "" {
				offAcc.Extra["claude_oauth_mode"] = tc.mode
			}
			require.True(t, accountAllowsUser(WithAccountAPIKeyID(WithAccountUserID(context.Background(), 9), 99), &offAcc))
		})
	}
}

func TestOpenAIAccountAllowlistEnforcement(t *testing.T) {
	groupID := int64(11)
	restricted := Account{
		ID:             1,
		Platform:       PlatformOpenAI,
		Type:           AccountTypeOAuth,
		Status:         StatusActive,
		Schedulable:    true,
		Concurrency:    5,
		Priority:       1,
		AccountGroups:  []AccountGroup{{GroupID: groupID}},
		CarpoolAPIKeys: []CarpoolAPIKeyRef{{ID: 30, UserID: 8}},
		Extra:          map[string]any{"claude_oauth_carpool_users_only": true},
	}
	shared := Account{
		ID:            2,
		Platform:      PlatformOpenAI,
		Type:          AccountTypeOAuth,
		Status:        StatusActive,
		Schedulable:   true,
		Concurrency:   5,
		Priority:      2,
		AccountGroups: []AccountGroup{{GroupID: groupID}},
	}
	repo := &mockAccountRepoForPlatform{
		accounts:     []Account{restricted, shared},
		accountsByID: map[int64]*Account{1: &restricted, 2: &shared},
	}
	svc := &OpenAIGatewayService{
		accountRepo: repo,
		cfg:         testConfig(),
	}

	allowedCtx := WithAuthenticatedAPIKey(context.Background(), &APIKey{ID: 30, UserID: 8})
	otherKeySameUserCtx := WithAuthenticatedAPIKey(context.Background(), &APIKey{ID: 31, UserID: 8})

	// listSchedulableAccounts includes restricted account only for allowed key.
	allowedList, err := svc.listSchedulableAccounts(allowedCtx, &groupID)
	require.NoError(t, err)
	require.Len(t, allowedList, 2)

	otherList, err := svc.listSchedulableAccounts(otherKeySameUserCtx, &groupID)
	require.NoError(t, err)
	require.Len(t, otherList, 1)
	require.Equal(t, int64(2), otherList[0].ID)

	// getSchedulableAccount rejects unlisted key with ErrAccountDeniedForRequest.
	acc, err := svc.getSchedulableAccount(allowedCtx, 1)
	require.NoError(t, err)
	require.Equal(t, int64(1), acc.ID)

	acc, err = svc.getSchedulableAccount(otherKeySameUserCtx, 1)
	require.ErrorIs(t, err, ErrAccountDeniedForRequest)
	require.Nil(t, acc)

	// IsAccountAllowedForRequest reflects allowlist changes for WS later-turn rechecks.
	require.True(t, svc.IsAccountAllowedForRequest(allowedCtx, 1))
	require.False(t, svc.IsAccountAllowedForRequest(otherKeySameUserCtx, 1))

	// GetChatGPTBoundAccount returns permanent denied error for unlisted key.
	bound, err := svc.GetChatGPTBoundAccount(otherKeySameUserCtx, &groupID, 1)
	require.Nil(t, bound)
	var unavail *ChatGPTBoundAccountUnavailableError
	require.ErrorAs(t, err, &unavail)
	require.Equal(t, ChatGPTBoundAccountPermanent, unavail.Kind)
	require.Equal(t, ChatGPTBoundReasonDenied, unavail.Reason)

	// rejectOpenAISelectionDeniedForRequest catches allowlist violations as last defense.
	released := false
	sel, err := rejectOpenAISelectionDeniedForRequest(otherKeySameUserCtx, &AccountSelectionResult{
		Account:     &restricted,
		ReleaseFunc: func() { released = true },
	}, nil)
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	require.Nil(t, sel)
	require.True(t, released)
}

func TestApplyUpdateAccountInput_CarpoolUsersOnlyPreservesUnrelatedExtra(t *testing.T) {
	defer domain.SetAntigravitySwitches(domain.AntigravitySwitches{})
	domain.SetAntigravitySwitches(domain.AntigravitySwitches{PlatformEnabled: true})

	acc := &Account{
		ID:       77,
		Platform: PlatformAntigravity,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			AntigravityAccountMarkerKey: true,
			"access_token":              "tok",
		},
		Extra: map[string]any{
			"google_id":       "gid-1",
			"unrelated_field": "keep-me",
		},
	}

	enable := true
	err := applyUpdateAccountInput(acc, &UpdateAccountInput{
		CarpoolUsersOnly: &enable,
		CarpoolUserIDs:   &[]int64{7},
		CarpoolAPIKeyIDs: &[]int64{30},
	}, []CarpoolAPIKeyRef{{ID: 30, UserID: 8, Name: "team-a"}}, time.Now())
	require.NoError(t, err)
	require.Equal(t, true, acc.Extra["claude_oauth_carpool_users_only"])
	require.Equal(t, "gid-1", acc.Extra["google_id"])
	require.Equal(t, "keep-me", acc.Extra["unrelated_field"])
	require.Equal(t, []int64{7}, acc.CarpoolUserIDs)
	require.Equal(t, []CarpoolAPIKeyRef{{ID: 30, UserID: 8, Name: "team-a"}}, acc.CarpoolAPIKeys)

	disable := false
	err = applyUpdateAccountInput(acc, &UpdateAccountInput{
		CarpoolUsersOnly: &disable,
	}, nil, time.Now())
	require.NoError(t, err)
	require.Equal(t, false, acc.Extra["claude_oauth_carpool_users_only"])
	require.Equal(t, "keep-me", acc.Extra["unrelated_field"])
}
