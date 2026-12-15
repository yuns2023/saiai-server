//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/stretchr/testify/require"
)

// denyCtx builds the request identity the auth middleware writes.
func denyCtx(userID, keyID int64, userDenied, keyDenied []int64) context.Context {
	key := &APIKey{ID: keyID, UserID: userID, User: &User{ID: userID},
		AccountDenyLoaded: true, UserDeniedAccountIDs: NormalizeAccountIDSet(userDenied), KeyDeniedAccountIDs: NormalizeAccountIDSet(keyDenied)}
	return WithAuthenticatedAPIKey(context.Background(), key)
}

func TestAccountAllowsUserDenyLists(t *testing.T) {
	plain := &Account{ID: 5, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	require.True(t, accountAllowsUser(context.Background(), plain), "no identity / deny sets: never denied")
	require.True(t, accountAllowsUser(denyCtx(8, 30, nil, nil), plain))
	require.True(t, accountAllowsUser(denyCtx(8, 30, []int64{6}, []int64{7}), plain), "other accounts denied only")

	require.False(t, accountAllowsUser(denyCtx(8, 30, nil, []int64{5}), plain), "by key")
	require.Equal(t, AccountDenyReasonAPIKey, AccountDenyReason(denyCtx(8, 30, nil, []int64{5}), 5))
	require.False(t, accountAllowsUser(denyCtx(8, 30, []int64{5}, nil), plain), "by user")
	require.Equal(t, AccountDenyReasonUser, AccountDenyReason(denyCtx(8, 30, []int64{5}, nil), 5))
	require.False(t, accountAllowsUser(denyCtx(8, 30, []int64{5}, []int64{5}), plain), "both")
	require.Equal(t, AccountDenyReasonAPIKey, AccountDenyReason(denyCtx(8, 30, []int64{5}, []int64{5}), 5))

	// Every platform/type, including ones the carpool rules never touch.
	for _, a := range []*Account{
		{ID: 5, Platform: PlatformAnthropic, Type: AccountTypeOAuth},
		{ID: 5, Platform: PlatformAnthropic, Type: AccountTypeSetupToken},
		{ID: 5, Platform: PlatformAnthropic, Type: AccountTypeAPIKey},
		{ID: 5, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
		{ID: 5, Platform: PlatformGemini, Type: AccountTypeOAuth},
		{ID: 5, Platform: PlatformAntigravity, Type: AccountTypeOAuth},
	} {
		require.False(t, accountAllowsUser(denyCtx(8, 30, nil, []int64{5}), a), a.Platform+"/"+a.Type)
	}

	// Deny beats the carpool allowlist and the trust flag.
	carpool := &Account{ID: 5, Platform: PlatformAnthropic, Type: AccountTypeOAuth, CarpoolUserIDs: []int64{8},
		CarpoolAPIKeys: []CarpoolAPIKeyRef{{ID: 30}},
		Extra:          map[string]any{"claude_oauth_mode": "carpool", "claude_oauth_carpool_users_only": true, "claude_oauth_carpool_trusted_only": true}}
	trustedKey := &APIKey{ID: 30, UserID: 8, User: &User{ID: 8, IsTrusted: true}, AccountDenyLoaded: true}
	require.True(t, accountAllowsUser(WithAuthenticatedAPIKey(context.Background(), trustedKey), carpool), "listed + trusted")
	trustedKey.KeyDeniedAccountIDs = []int64{5}
	require.False(t, accountAllowsUser(WithAuthenticatedAPIKey(context.Background(), trustedKey), carpool), "deny wins over allowlist and trust")
}

func TestAccountDenyFilterNeverMutatesSharedSlice(t *testing.T) {
	accounts := []Account{{ID: 1}, {ID: 2}, {ID: 3}}
	ctx := denyCtx(8, 30, nil, []int64{2})
	filtered := filterAccountsDeniedForRequest(ctx, accounts)
	require.Equal(t, []int64{1, 3}, []int64{filtered[0].ID, filtered[1].ID})
	require.Len(t, filtered, 2)
	require.Equal(t, int64(2), accounts[1].ID, "shared snapshot slice untouched")
	same := filterAccountsDeniedForRequest(denyCtx(8, 30, nil, []int64{9}), accounts)
	require.Equal(t, &accounts[0], &same[0], "nothing denied: the same slice is returned")
}

func TestAuthSnapshotV11CarriesDenySets(t *testing.T) {
	svc := &APIKeyService{}
	require.Equal(t, 11, apiKeyAuthSnapshotSchemaVersion)
	for _, tc := range []struct {
		name       string
		user, key  []int64
		wantUser   []int64
		wantKey    []int64
		jsonFields []string
	}{
		{name: "loaded empty", wantUser: []int64{}, wantKey: []int64{},
			jsonFields: []string{`"account_deny_loaded":true`, `"user_denied_account_ids":[]`, `"key_denied_account_ids":[]`}},
		{name: "loaded", user: []int64{9, 3, 9}, key: []int64{4}, wantUser: []int64{3, 9}, wantKey: []int64{4},
			jsonFields: []string{`"user_denied_account_ids":[3,9]`, `"key_denied_account_ids":[4]`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			key := &APIKey{ID: 1, UserID: 2, Key: "k", User: &User{ID: 2, Status: StatusActive}, AccountDenyLoaded: true,
				UserDeniedAccountIDs: tc.user, KeyDeniedAccountIDs: tc.key}
			raw, err := json.Marshal(&APIKeyAuthCacheEntry{Snapshot: svc.snapshotFromAPIKey(key)})
			require.NoError(t, err)
			for _, field := range tc.jsonFields {
				require.Contains(t, string(raw), field)
			}
			var decoded APIKeyAuthCacheEntry
			require.NoError(t, json.Unmarshal(raw, &decoded))
			require.True(t, cachedAuthEntryHasDenySets(&decoded))
			restored, ok, err := svc.applyAuthCacheEntry("k", &decoded)
			require.NoError(t, err)
			require.True(t, ok)
			require.True(t, restored.AccountDenyLoaded)
			require.Equal(t, tc.wantUser, restored.UserDeniedAccountIDs)
			require.Equal(t, tc.wantKey, restored.KeyDeniedAccountIDs)
		})
	}
	// A v10 snapshot (no deny sets) is never trusted.
	old := &APIKeyAuthCacheEntry{Snapshot: &APIKeyAuthSnapshot{SchemaVersion: 10, APIKeyID: 1, UserID: 2, User: APIKeyAuthUserSnapshot{ID: 2}}}
	_, ok, err := svc.applyAuthCacheEntry("k", old)
	require.NoError(t, err)
	require.False(t, ok)
	// A v11 snapshot without the loaded flag is not used from cache.
	require.False(t, cachedAuthEntryHasDenySets(&APIKeyAuthCacheEntry{Snapshot: &APIKeyAuthSnapshot{SchemaVersion: 11}}))
}

func TestGetByKeyCachedSnapshotWithoutDenySetsReloads(t *testing.T) {
	cache := &authCacheStub{}
	cache.getAuthCache = func(context.Context, string) (*APIKeyAuthCacheEntry, error) {
		return &APIKeyAuthCacheEntry{Snapshot: &APIKeyAuthSnapshot{SchemaVersion: apiKeyAuthSnapshotSchemaVersion, APIKeyID: 1, UserID: 2,
			Status: StatusActive, User: APIKeyAuthUserSnapshot{ID: 2, Status: StatusActive}}}, nil
	}
	repo := &authRepoStub{getByKeyForAuth: func(context.Context, string) (*APIKey, error) {
		return &APIKey{ID: 1, UserID: 2, Status: StatusActive, User: &User{ID: 2, Status: StatusActive},
			AccountDenyLoaded: true, KeyDeniedAccountIDs: []int64{5}, UserDeniedAccountIDs: []int64{}}, nil
	}}
	svc := NewAPIKeyService(repo, nil, nil, nil, nil, cache, &config.Config{APIKeyAuth: config.APIKeyAuthCacheConfig{L2TTLSeconds: 60}})
	key, err := svc.GetByKey(context.Background(), "k")
	require.NoError(t, err)
	require.Equal(t, []int64{5}, key.KeyDeniedAccountIDs, "reloaded from the database")
}

func TestDenyQueryErrorFailsAuthWithoutCaching(t *testing.T) {
	cache := &authCacheStub{}
	cache.getAuthCache = func(context.Context, string) (*APIKeyAuthCacheEntry, error) { return nil, errors.New("miss") }
	denyErr := errors.New("load account deny sets: connection reset")
	repo := &authRepoStub{getByKeyForAuth: func(context.Context, string) (*APIKey, error) { return nil, denyErr }}
	svc := NewAPIKeyService(repo, nil, nil, nil, nil, cache, &config.Config{APIKeyAuth: config.APIKeyAuthCacheConfig{
		L1Size: 100, L1TTLSeconds: 60, L2TTLSeconds: 60, NegativeTTLSeconds: 30}})
	_, err := svc.GetByKey(context.Background(), "k")
	require.ErrorIs(t, err, denyErr)
	require.False(t, errors.Is(err, ErrAPIKeyNotFound), "never a 401 / negative cache")
	require.Empty(t, cache.setAuthKeys, "nothing cached")
	if svc.authCacheL1 != nil {
		svc.authCacheL1.Wait()
		_, ok := svc.authCacheL1.Get(svc.authCacheKey("k"))
		require.False(t, ok)
	}
}

func TestSmartSwitchKeepsKeyIdentityAndDenySets(t *testing.T) {
	svc, key, _ := smartFixture()
	key.AccountDenyLoaded = true
	key.UserDeniedAccountIDs = []int64{3}
	key.KeyDeniedAccountIDs = []int64{4}
	result, err := svc.SelectSmartSwitchGroup(context.Background(), key, "claude-sonnet", nil, &SubscriptionService{})
	require.NoError(t, err)
	require.Equal(t, key.ID, result.Key.ID)
	require.True(t, result.Key.AccountDenyLoaded)
	require.Equal(t, []int64{3}, result.Key.UserDeniedAccountIDs)
	require.Equal(t, []int64{4}, result.Key.KeyDeniedAccountIDs)
}

func TestGatewaySelectionSkipsDeniedAccount(t *testing.T) {
	for _, load := range []bool{false, true} {
		for _, sticky := range []bool{false, true} {
			groupID := int64(7)
			denied := Account{ID: 1, Platform: PlatformAnthropic, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 5, Priority: 1, AccountGroups: []AccountGroup{{GroupID: groupID}}}
			other := denied
			other.ID = 2
			other.Priority = 2
			repo := &mockAccountRepoForPlatform{accounts: []Account{denied, other}, accountsByID: map[int64]*Account{1: &denied, 2: &other}}
			cache := &oauthStickyGatewayCacheStub{}
			session := ""
			if sticky {
				cache.binding = 1
				session = "existing-session"
			}
			cfg := testConfig()
			cfg.Gateway.Scheduling.LoadBatchEnabled = load
			group := &Group{ID: groupID, Platform: PlatformAnthropic, Status: StatusActive, Hydrated: true}
			svc := &GatewayService{accountRepo: repo, cache: cache, cfg: cfg, groupRepo: &mockGroupRepoForGateway{groups: map[int64]*Group{groupID: group}}}
			if load {
				svc.concurrencyService = NewConcurrencyService(stubConcurrencyCache{})
			}
			// Control: without deny sets the preferred (or sticky) account wins.
			result, err := svc.SelectAccountWithLoadAwareness(context.WithValue(context.Background(), ctxkey.ForcePlatform, PlatformAnthropic), &groupID, session, "claude-test", nil, "")
			require.NoError(t, err)
			require.Equal(t, int64(1), result.Account.ID, "control load=%v sticky=%v", load, sticky)
			if result.ReleaseFunc != nil {
				result.ReleaseFunc()
			}
			ctx := context.WithValue(denyCtx(8, 30, nil, []int64{1}), ctxkey.ForcePlatform, PlatformAnthropic)
			result, err = svc.SelectAccountWithLoadAwareness(ctx, &groupID, session, "claude-test", nil, "")
			require.NoError(t, err)
			require.Equal(t, int64(2), result.Account.ID, "load=%v sticky=%v", load, sticky)
			if result.ReleaseFunc != nil {
				result.ReleaseFunc()
			}
		}
	}
	// Only account denied → generic no-available error; diagnostics name the reason.
	groupID := int64(7)
	only := Account{ID: 1, Platform: PlatformAnthropic, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 5, AccountGroups: []AccountGroup{{GroupID: groupID}}}
	repo := &mockAccountRepoForPlatform{accounts: []Account{only}, accountsByID: map[int64]*Account{1: &only}}
	svc := &GatewayService{accountRepo: repo, cache: &oauthStickyGatewayCacheStub{}, cfg: testConfig(),
		groupRepo: &mockGroupRepoForGateway{groups: map[int64]*Group{groupID: {ID: groupID, Platform: PlatformAnthropic, Status: StatusActive, Hydrated: true}}}}
	_, err := svc.SelectAccountWithLoadAwareness(context.WithValue(denyCtx(8, 30, []int64{1}, nil), ctxkey.ForcePlatform, PlatformAnthropic), &groupID, "", "claude-test", nil, "")
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	stats := svc.collectSelectionFailureStats(denyCtx(8, 30, []int64{1}, nil), repo.accounts, "", PlatformAnthropic, nil, true)
	require.Equal(t, 1, stats.DeniedUser)
	stats = svc.collectSelectionFailureStats(denyCtx(8, 30, nil, []int64{1}), repo.accounts, "", PlatformAnthropic, nil, true)
	require.Equal(t, 1, stats.DeniedAPIKey)
	require.Zero(t, stats.TrustedUserRequired)
	// Forward guards.
	_, err = svc.Forward(denyCtx(8, 30, nil, []int64{1}), nil, &only, &ParsedRequest{})
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
}

func TestMarketAdmissionRefusesDeniedAccount(t *testing.T) {
	for _, class := range []string{MarketClassBuyer, MarketClassOwner, MarketClassPlatform} {
		acc := mktPlatformAccount(2, mktTier)
		f := &MarketAuthoritativeFacts{AccountFound: true, Account: &acc, AccountDenied: true}
		require.Equal(t, marketRefusalAccountDenied, EvaluateMarketAdmission(&MarketSelection{Class: class}, &MarketAdmissionRequest{}, f), class)
	}
}

func TestMarketPlatformCountTokensCarriesKeyAndHonoursDeny(t *testing.T) {
	platform := mktPlatformAccount(2, mktTier)
	env := newMarketEnv(t, []Account{platform})
	ctx := denyCtx(mktBuyer, mktKey, nil, nil)
	gid := mktTier
	require.True(t, env.svc.verifyMarketTierPlatform(ctx, &platform, &gid))
	require.Len(t, env.store.requests, 1)
	require.Equal(t, mktKey, env.store.requests[0].APIKeyID)
	require.Equal(t, mktBuyer, env.store.requests[0].AuthUserID)

	env.store.facts = func(req *MarketAdmissionRequest) *MarketAuthoritativeFacts {
		acc := mktPlatformAccount(req.AccountID, mktTier)
		return &MarketAuthoritativeFacts{AccountFound: true, Account: &acc, MembershipSource: AccountGroupSourceAdmin,
			GroupFound: true, GroupMarketTier: true, GroupActive: true, GroupPlatform: PlatformAnthropic, AccountDenied: true}
	}
	require.False(t, env.svc.verifyMarketTierPlatform(ctx, &platform, &gid), "denied in the authoritative snapshot")
	env.store.facts = nil
	require.False(t, env.svc.verifyMarketTierPlatform(denyCtx(mktBuyer, mktKey, nil, []int64{2}), &platform, &gid), "denied in ctx")
}

func TestMarketBuyerFinalAdmissionDenied(t *testing.T) {
	env, upstream, acc := marketForwardEnv(t)
	inner := env.store.facts
	env.store.facts = func(req *MarketAdmissionRequest) *MarketAuthoritativeFacts {
		var f *MarketAuthoritativeFacts
		if inner != nil {
			f = inner(req)
		}
		if f == nil {
			a := mktListedAccount(req.AccountID)
			f = &MarketAuthoritativeFacts{AccountFound: true, Account: &a}
		}
		f.AccountDenied = true
		return f
	}
	c, _, parsed := claudeCodeCacheSafeRetryContext(t)
	ctx, _ := buyerForwardCtx(t, WithAccountAPIKeyID(c.Request.Context(), mktKey))
	_, err := env.svc.Forward(ctx, c, acc, parsed)
	requireMarketFailover(t, err)
	var failover *UpstreamFailoverError
	require.ErrorAs(t, err, &failover)
	require.True(t, failover.MarketInvalidated, "excluded for the whole request, never re-admitted after a backoff")
	require.False(t, failover.ForceCacheBilling)
	require.Zero(t, upstream.calls)
	require.NotEmpty(t, env.store.requests)
	require.Equal(t, mktKey, env.store.requests[0].APIKeyID)
}

func TestMarketOwnerFinalAdmissionCarriesKeyAndDenied(t *testing.T) {
	env, upstream, acc, _ := ownerForwardEnv(t, true)
	c, _, parsed := claudeCodeCacheSafeRetryContext(t)
	ctx, _ := ownerForwardCtx(WithAccountAPIKeyID(c.Request.Context(), 6), ownerKey(mktOwner, mktHosted))
	_, err := env.svc.Forward(ctx, c, acc, parsed)
	require.NoError(t, err)
	require.Equal(t, 1, upstream.calls)
	for _, r := range env.store.requests {
		require.Equal(t, int64(6), r.APIKeyID, "owner class carries the key for the deny check")
	}

	env2, upstream2, acc2, _ := ownerForwardEnv(t, true)
	inner := env2.store.facts
	env2.store.facts = func(req *MarketAdmissionRequest) *MarketAuthoritativeFacts {
		f := inner(req)
		f.AccountDenied = true
		return f
	}
	c2, _, parsed2 := claudeCodeCacheSafeRetryContext(t)
	ctx2, _ := ownerForwardCtx(WithAccountAPIKeyID(c2.Request.Context(), 6), ownerKey(mktOwner, mktHosted))
	_, err = env2.svc.Forward(ctx2, c2, acc2, parsed2)
	require.Error(t, err)
	require.Zero(t, upstream2.calls)
}

func TestMarketAskRevalidateAfterWaitDenied(t *testing.T) {
	acc := mktListedAccount(1)
	env := newMarketEnv(t, []Account{acc})
	gid := mktTier
	env.store.askKey = &MarketAdmissionKey{Found: true, Active: true, UserID: mktBuyer, GroupID: &gid, Cap: fpDec("0.4")}
	sel := &AccountSelectionResult{Account: &acc, Market: &MarketSelection{Class: MarketClassBuyer, AccountID: 1, GroupID: mktTier, PricingMode: MarketPricingAsk}}
	ctx := WithAccountAPIKeyID(buyerCtx(mktTier), mktKey)
	ctx = WithAccountDenySets(ctx, nil, []int64{1})
	err := env.svc.MarketAskRevalidateAfterWait(ctx, sel)
	require.Error(t, err)
	var failover *UpstreamFailoverError
	require.True(t, errors.As(err, &failover))
}

// ---- OpenAI ----

func TestOpenAIDenyListAndStickyKeepsBinding(t *testing.T) {
	svc, cache, shared, preferred := newUserStickyFixture(t, userStickyNew)
	groupID := userStickyNew
	ctx := denyCtx(userStickyUserID, 30, nil, []int64{shared.ID})

	accounts, err := svc.listSchedulableAccounts(ctx, &groupID)
	require.NoError(t, err)
	require.Len(t, accounts, 1)
	require.Equal(t, preferred.ID, accounts[0].ID)
	_, err = svc.getSchedulableAccount(ctx, shared.ID)
	require.ErrorIs(t, err, ErrAccountDeniedForRequest)

	cache.bindings[groupStickyKey(groupID)] = shared.ID
	selection, _, err := svc.SelectAccountWithSchedulerForUser(ctx, &groupID, userStickyUserID, "", userStickyHash, "gpt-5.1", nil, OpenAIUpstreamTransportAny)
	require.NoError(t, err)
	require.Equal(t, preferred.ID, selection.Account.ID)
	if selection.ReleaseFunc != nil {
		selection.ReleaseFunc()
	}
	require.Zero(t, cache.deleted[groupStickyKey(groupID)], "a deny skips the sticky without deleting it")

	// Whole-group classification ignores the requester's deny list.
	require.Equal(t, CodexModelsManifestGroupCacheEligible, svc.CodexModelsManifestGroupCacheEligibility(denyCtx(1, 2, nil, []int64{shared.ID, preferred.ID}), &groupID))
}

type deniedPickScheduler struct {
	account  *Account
	released int
	err      error
}

func (s *deniedPickScheduler) Select(context.Context, OpenAIAccountScheduleRequest) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
	return &AccountSelectionResult{Account: s.account, Acquired: true, ReleaseFunc: func() { s.released++ }}, OpenAIAccountScheduleDecision{}, s.err
}
func (s *deniedPickScheduler) ReportSwitch() {}
func (s *deniedPickScheduler) SnapshotMetrics() OpenAIAccountSchedulerMetricsSnapshot {
	return OpenAIAccountSchedulerMetricsSnapshot{}
}

func TestOpenAISchedulerEntriesRejectDeniedSelection(t *testing.T) {
	acc := &Account{ID: 11, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1}
	sched := &deniedPickScheduler{account: acc}
	svc := &OpenAIGatewayService{openaiScheduler: sched}
	svc.openaiSchedulerOnce.Do(func() {})
	ctx := denyCtx(8, 30, nil, []int64{11})
	gid := int64(1)
	_, _, err := svc.SelectAccountWithSchedulerForUser(ctx, &gid, 8, "", "", "gpt-5.1", nil, OpenAIUpstreamTransportAny)
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	_, _, err = svc.SelectChatGPTOAuthAccount(ctx, &gid, "", "gpt-5.1")
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	_, _, err = svc.SelectCodexNativeImageAccount(ctx, &gid, "gpt-image-1", nil)
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	require.Equal(t, 3, sched.released, "every acquired slot is released")
	sel, _, err := svc.SelectAccountWithSchedulerForUser(context.Background(), &gid, 8, "", "", "gpt-5.1", nil, OpenAIUpstreamTransportAny)
	require.NoError(t, err)
	require.Equal(t, int64(11), sel.Account.ID)
}

func TestOpenAISchedulerEntriesReleaseSelectionReturnedWithError(t *testing.T) {
	acc := &Account{ID: 11, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1}
	boom := errors.New("scheduler failed late")
	gid := int64(1)
	for name, call := range map[string]func(*OpenAIGatewayService) (*AccountSelectionResult, error){
		"responses": func(svc *OpenAIGatewayService) (*AccountSelectionResult, error) {
			sel, _, err := svc.SelectAccountWithSchedulerForUser(context.Background(), &gid, 8, "", "", "gpt-5.1", nil, OpenAIUpstreamTransportAny)
			return sel, err
		},
		"chatgpt": func(svc *OpenAIGatewayService) (*AccountSelectionResult, error) {
			sel, _, err := svc.SelectChatGPTOAuthAccount(context.Background(), &gid, "", "gpt-5.1")
			return sel, err
		},
		"native-image": func(svc *OpenAIGatewayService) (*AccountSelectionResult, error) {
			sel, _, err := svc.SelectCodexNativeImageAccount(context.Background(), &gid, "gpt-image-1", nil)
			return sel, err
		},
	} {
		t.Run(name, func(t *testing.T) {
			sched := &deniedPickScheduler{account: acc, err: boom}
			svc := &OpenAIGatewayService{openaiScheduler: sched}
			svc.openaiSchedulerOnce.Do(func() {})
			sel, err := call(svc)
			require.ErrorIs(t, err, boom)
			require.Nil(t, sel, "a released selection is never handed back")
			require.Equal(t, 1, sched.released, "released exactly once")
		})
	}
}

func TestOpenAIPreviousResponseOwnerDeniedBlocksFallback(t *testing.T) {
	userID := int64(55)
	groupID := int64(18)
	accountA := Account{ID: 11, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Extra: map[string]any{"responses_websockets_v2_enabled": true}}
	accountB := Account{ID: 22, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Extra: map[string]any{"responses_websockets_v2_enabled": true}}
	store := NewOpenAIWSStateStore(nil)
	svc := &OpenAIGatewayService{
		accountRepo:        groupScopedOpenAIAccountRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{accountA, accountB}}, byGroup: map[int64][]Account{groupID: {accountA, accountB}}},
		cfg:                newOpenAIWSV2TestConfig(),
		concurrencyService: NewConcurrencyService(stubConcurrencyCache{}),
		openaiWSStateStore: store,
	}
	require.NoError(t, store.BindResponseAccountForUser(context.Background(), userID, "resp_a", accountA.ID, time.Hour))
	ctx := denyCtx(userID, 30, []int64{accountA.ID}, nil)
	selection, _, err := svc.SelectAccountWithSchedulerForUser(ctx, &groupID, userID, "resp_a", "", "gpt-5.1", nil, OpenAIUpstreamTransportAny)
	require.Nil(t, selection)
	require.True(t, IsOpenAITurnStateAccountMismatch(err), "cannot continue elsewhere: %v", err)
	owner, err := svc.OpenAIContinuationAccountID(context.Background(), userID, "resp_a")
	require.NoError(t, err)
	require.Equal(t, accountA.ID, owner, "ownership kept")

	// Denied wins even when the owner is also excluded or no longer in the
	// group: normal selection must not pick B for this continuation.
	selection, _, err = svc.SelectAccountWithSchedulerForUser(ctx, &groupID, userID, "resp_a", "", "gpt-5.1", map[int64]struct{}{accountA.ID: {}}, OpenAIUpstreamTransportAny)
	require.Nil(t, selection)
	require.True(t, IsOpenAITurnStateAccountMismatch(err), "excluded + denied: %v", err)
	outside := int64(19)
	svc.accountRepo = groupScopedOpenAIAccountRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{accountA, accountB}}, byGroup: map[int64][]Account{outside: {accountB}}}
	selection, _, err = svc.SelectAccountWithSchedulerForUser(ctx, &outside, userID, "resp_a", "", "gpt-5.1", nil, OpenAIUpstreamTransportAny)
	require.Nil(t, selection)
	require.True(t, IsOpenAITurnStateAccountMismatch(err), "outside group + denied: %v", err)
}

func TestChatGPTBoundAccountDeniedIsPermanent(t *testing.T) {
	gid := int64(3)
	acc := Account{ID: 11, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true}
	svc := &OpenAIGatewayService{accountRepo: stubOpenAIAccountRepo{accounts: []Account{acc}}}
	_, err := svc.GetChatGPTBoundAccount(denyCtx(8, 30, nil, []int64{11}), &gid, 11)
	unavailable, ok := AsChatGPTBoundAccountUnavailable(err)
	require.True(t, ok)
	require.Equal(t, ChatGPTBoundAccountPermanent, unavailable.Kind)
	require.Equal(t, ChatGPTBoundReasonDenied, unavailable.Reason)
	_, err = svc.SelectChatGPTBoundAccount(denyCtx(8, 30, []int64{11}, nil), &gid, 11)
	_, ok = AsChatGPTBoundAccountUnavailable(err)
	require.True(t, ok)
}

// ---- Gemini / Antigravity ----

func TestGeminiCompatSkipsDeniedAccount(t *testing.T) {
	repo := &mockAccountRepoForGemini{
		accounts: []Account{
			{ID: 1, Platform: PlatformGemini, Type: AccountTypeAPIKey, Priority: 1, Status: StatusActive, Schedulable: true},
			{ID: 2, Platform: PlatformGemini, Type: AccountTypeAPIKey, Priority: 2, Status: StatusActive, Schedulable: true},
		},
		accountsByID: map[int64]*Account{},
	}
	for i := range repo.accounts {
		repo.accountsByID[repo.accounts[i].ID] = &repo.accounts[i]
	}
	cache := &mockGatewayCacheForGemini{sessionBindings: map[string]int64{"gemini:sess": 1}}
	svc := &GeminiMessagesCompatService{accountRepo: repo, groupRepo: &mockGroupRepoForGemini{groups: map[int64]*Group{}}, cache: cache}
	ctx := denyCtx(8, 30, nil, []int64{1})

	acc, err := svc.SelectAccountForModelWithExclusions(ctx, nil, "sess", "gemini-2.5-flash", nil)
	require.NoError(t, err)
	require.Equal(t, int64(2), acc.ID)
	require.Zero(t, cache.deletedSessions["gemini:sess"], "deny does not drop the sticky")

	acc, err = svc.SelectAccountForAIStudioEndpoints(ctx, nil)
	require.NoError(t, err)
	require.Equal(t, int64(2), acc.ID)

	_, err = svc.SelectAccountForAIStudioEndpoints(denyCtx(8, 30, []int64{1, 2}, nil), nil)
	require.Error(t, err)

	_, err = svc.Forward(ctx, nil, &repo.accounts[0], []byte(`{"model":"gemini-2.5-flash"}`))
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	_, err = svc.ForwardNative(ctx, nil, &repo.accounts[0], "gemini-2.5-flash", "generateContent", false, []byte(`{}`))
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	_, err = svc.ForwardAIStudioGET(ctx, &repo.accounts[0], "/v1beta/models")
	require.ErrorIs(t, err, ErrNoAvailableAccounts)

	ag := &AntigravityGatewayService{}
	agAccount := &Account{ID: 1, Platform: PlatformAntigravity, Type: AccountTypeOAuth}
	_, err = ag.Forward(ctx, nil, agAccount, []byte(`{}`), false)
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	_, err = ag.ForwardGemini(ctx, nil, agAccount, "gemini-2.5-flash", "generateContent", false, []byte(`{}`), false)
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
}

// ---- admin write path ----

type denyListAccountRepo struct {
	staleThenLockedRepo
	denyCalls int
	lastDeny  AccountDenyListUpdate
	change    *AccountDenyListChange
	lists     *AccountDenyLists
	plain     int
}

func (r *denyListAccountRepo) UpdateLocked(ctx context.Context, id int64, apply func(*Account) error) (*Account, error) {
	r.plain++
	return r.staleThenLockedRepo.UpdateLocked(ctx, id, apply)
}

func (r *denyListAccountRepo) UpdateLockedWithDenyLists(ctx context.Context, id int64, apply func(*Account) error, deny AccountDenyListUpdate) (*Account, *AccountDenyListChange, error) {
	r.denyCalls++
	r.lastDeny = deny
	acc, err := r.staleThenLockedRepo.UpdateLocked(ctx, id, apply)
	return acc, r.change, err
}

func (r *denyListAccountRepo) GetAccountDenyLists(context.Context, int64) (*AccountDenyLists, error) {
	return r.lists, nil
}

func (r *denyListAccountRepo) CountAccountDenyLists(context.Context, []int64) (map[int64]AccountDenyListCounts, error) {
	return nil, nil
}

type reportingInvalidatorStub struct {
	authCacheInvalidatorStub
	failUser map[int64]bool
	failKey  map[string]bool
}

func (s *reportingInvalidatorStub) InvalidateAuthCacheByUserIDReporting(ctx context.Context, userID int64) error {
	s.userIDs = append(s.userIDs, userID)
	if s.failUser[userID] {
		return errors.New("redis down")
	}
	return nil
}

func (s *reportingInvalidatorStub) InvalidateAuthCacheByKeyReporting(ctx context.Context, key string) error {
	s.keys = append(s.keys, key)
	if s.failKey[key] {
		return errors.New("publish failed")
	}
	return nil
}

type denyKeyLookupRepo struct {
	apiKeyRepoStub
	keys map[int64]string
	err  map[int64]error
}

func (s *denyKeyLookupRepo) GetKeyAndOwnerID(_ context.Context, id int64) (string, int64, error) {
	if err := s.err[id]; err != nil {
		return "", 0, err
	}
	if k, ok := s.keys[id]; ok {
		return k, 1, nil
	}
	return "", 0, ErrAPIKeyNotFound
}

func newDenyAdminFixture() (*adminServiceImpl, *denyListAccountRepo, *reportingInvalidatorStub) {
	row := &Account{ID: 9, Platform: PlatformAnthropic, Type: AccountTypeAPIKey, Status: StatusActive, Name: "relay",
		Credentials: map[string]any{"api_key": "x"}, Extra: map[string]any{}}
	repo := &denyListAccountRepo{staleThenLockedRepo: staleThenLockedRepo{stale: row, current: row}}
	repo.lists = &AccountDenyLists{UserIDs: []int64{4}, APIKeys: []CarpoolAPIKeyRef{{ID: 582, UserID: 1, Name: "relay"}}}
	inv := &reportingInvalidatorStub{}
	svc := &adminServiceImpl{accountRepo: repo, authCacheInvalidator: inv,
		apiKeyRepo: &denyKeyLookupRepo{keys: map[int64]string{582: "raw-582", 583: "raw-583"}, err: map[int64]error{}}}
	return svc, repo, inv
}

func TestAdminUpdateAccountDenyListsInvalidateUnion(t *testing.T) {
	svc, repo, inv := newDenyAdminFixture()
	// Nil = unchanged: the generic UpdateLocked path, no deny write, no invalidation.
	_, err := svc.UpdateAccount(context.Background(), 9, &UpdateAccountInput{Name: "renamed", EditorSave: true})
	require.NoError(t, err)
	require.Equal(t, 1, repo.plain)
	require.Zero(t, repo.denyCalls)
	require.Empty(t, inv.userIDs)

	// Write: union of old and new is invalidated (deleted key 999 is skipped).
	repo.change = &AccountDenyListChange{UserIDs: []int64{3, 4}, APIKeyIDs: []int64{582, 583, 999}}
	users := []int64{4}
	keys := []int64{582}
	var result UpdateAccountResult
	_, err = svc.UpdateAccount(context.Background(), 9, &UpdateAccountInput{DeniedUserIDs: &users, DeniedAPIKeyIDs: &keys, EditorSave: true, Result: &result})
	require.NoError(t, err)
	require.Equal(t, 1, repo.denyCalls)
	require.Equal(t, &users, repo.lastDeny.UserIDs)
	require.Equal(t, []int64{3, 4}, inv.userIDs)
	require.Equal(t, []string{"raw-582", "raw-583"}, inv.keys)
	require.False(t, result.CacheInvalidationIncomplete)
	require.Equal(t, repo.lists, result.DenyLists)

	// Clear only the key list: users stay nil (unchanged).
	empty := []int64{}
	_, err = svc.UpdateAccount(context.Background(), 9, &UpdateAccountInput{DeniedAPIKeyIDs: &empty, EditorSave: true})
	require.NoError(t, err)
	require.Nil(t, repo.lastDeny.UserIDs)
	require.NotNil(t, repo.lastDeny.APIKeyIDs)
	require.Empty(t, *repo.lastDeny.APIKeyIDs)

	// Invalid input never reaches the store.
	bad := []int64{0}
	_, err = svc.UpdateAccount(context.Background(), 9, &UpdateAccountInput{DeniedUserIDs: &bad})
	require.ErrorIs(t, err, ErrInvalidAccountDeniedUsers)
	require.Equal(t, 2, repo.denyCalls)
}

func TestAdminUpdateAccountDenyListsReportsIncompleteInvalidation(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*adminServiceImpl, *reportingInvalidatorStub)
	}{
		{name: "user enumeration / redis", setup: func(_ *adminServiceImpl, inv *reportingInvalidatorStub) { inv.failUser = map[int64]bool{3: true} }},
		{name: "publish", setup: func(_ *adminServiceImpl, inv *reportingInvalidatorStub) {
			inv.failKey = map[string]bool{"raw-583": true}
		}},
		{name: "key lookup", setup: func(svc *adminServiceImpl, _ *reportingInvalidatorStub) {
			repo, ok := svc.apiKeyRepo.(*denyKeyLookupRepo)
			if !ok {
				panic("unexpected api key repo")
			}
			repo.err[583] = errors.New("db down")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, repo, inv := newDenyAdminFixture()
			tc.setup(svc, inv)
			repo.change = &AccountDenyListChange{UserIDs: []int64{3, 4}, APIKeyIDs: []int64{582, 583}}
			users := []int64{4}
			var result UpdateAccountResult
			_, err := svc.UpdateAccount(context.Background(), 9, &UpdateAccountInput{DeniedUserIDs: &users, Result: &result})
			require.NoError(t, err, "the save stays committed")
			require.True(t, result.CacheInvalidationIncomplete)
			require.Equal(t, []int64{3, 4}, inv.userIDs, "every identity is still attempted")
		})
	}
}

func TestAdminUpdateAccountDenyListsNonReportingInvalidatorIsIncomplete(t *testing.T) {
	svc, repo, _ := newDenyAdminFixture()
	plain := &authCacheInvalidatorStub{}
	svc.authCacheInvalidator = plain
	repo.change = &AccountDenyListChange{UserIDs: []int64{4}, APIKeyIDs: []int64{582}}
	users := []int64{4}
	var result UpdateAccountResult
	_, err := svc.UpdateAccount(context.Background(), 9, &UpdateAccountInput{DeniedUserIDs: &users, Result: &result})
	require.NoError(t, err)
	require.True(t, result.CacheInvalidationIncomplete)
	require.Equal(t, []int64{4}, plain.userIDs, "still invalidated")
	require.Equal(t, []string{"raw-582"}, plain.keys)
}

func TestAdminUpdateAccountDenyListsRequireStore(t *testing.T) {
	row := &Account{ID: 9, Platform: PlatformAnthropic, Type: AccountTypeAPIKey, Status: StatusActive}
	svc := &adminServiceImpl{accountRepo: &staleThenLockedRepo{stale: row, current: row}}
	users := []int64{4}
	_, err := svc.UpdateAccount(context.Background(), 9, &UpdateAccountInput{DeniedUserIDs: &users})
	require.Error(t, err)
}

type unloadedDenyRepo struct{ authRepoStub }

func (r *unloadedDenyRepo) GetByKeyForAuth(context.Context, string) (*APIKey, error) {
	return &APIKey{ID: 1, UserID: 2, Status: StatusActive, User: &User{ID: 2, Status: StatusActive}}, nil
}

// A DB-loaded auth result without the deny sets never authenticates and is
// never cached (singleflight, plain load and the direct fallback alike).
func TestAuthResultWithoutDenySetsIsInternalError(t *testing.T) {
	for _, singleflight := range []bool{false, true} {
		cache := &authCacheStub{}
		cache.getAuthCache = func(context.Context, string) (*APIKeyAuthCacheEntry, error) { return nil, errors.New("miss") }
		svc := NewAPIKeyService(&unloadedDenyRepo{}, nil, nil, nil, nil, cache, &config.Config{APIKeyAuth: config.APIKeyAuthCacheConfig{
			L1Size: 100, L1TTLSeconds: 60, L2TTLSeconds: 60, NegativeTTLSeconds: 30, Singleflight: singleflight}})
		_, err := svc.GetByKey(context.Background(), "k")
		require.ErrorIs(t, err, ErrAPIKeyAccountDenyNotLoaded)
		require.False(t, errors.Is(err, ErrAPIKeyNotFound))
		require.Empty(t, cache.setAuthKeys)
	}
	// Direct fallback (no cache configured at all).
	svc := NewAPIKeyService(&unloadedDenyRepo{}, nil, nil, nil, nil, nil, &config.Config{})
	_, err := svc.GetByKey(context.Background(), "k")
	require.ErrorIs(t, err, ErrAPIKeyAccountDenyNotLoaded)
	// A positive snapshot without the flag is never applied.
	_, used, err := svc.applyAuthCacheEntry("k", &APIKeyAuthCacheEntry{Snapshot: &APIKeyAuthSnapshot{SchemaVersion: apiKeyAuthSnapshotSchemaVersion}})
	require.NoError(t, err)
	require.False(t, used)
}
