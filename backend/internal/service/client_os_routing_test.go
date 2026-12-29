//go:build unit

package service

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/stretchr/testify/require"
)

func TestClientOSFamilyExtractors(t *testing.T) {
	t.Run("claude headers", func(t *testing.T) {
		require.Equal(t, "", ExtractClaudeClientOSFamily(nil))
		require.Equal(t, "", ExtractClaudeClientOSFamily(http.Header{}))
		require.Equal(t, ClientOSFamilyWindows, ExtractClaudeClientOSFamily(http.Header{"X-Stainless-Os": []string{"Windows"}}))
		require.Equal(t, ClientOSFamilyMacOS, ExtractClaudeClientOSFamily(http.Header{"X-Stainless-Os": []string{"MacOS"}}))
		require.Equal(t, ClientOSFamilyLinux, ExtractClaudeClientOSFamily(http.Header{"X-Stainless-Os": []string{"Linux"}}))
		require.Equal(t, "", ExtractClaudeClientOSFamily(http.Header{"X-Stainless-Os": []string{"FreeBSD"}}))
		require.Equal(t, "", ExtractClaudeClientOSFamily(http.Header{"X-Stainless-Os": []string{"Windows123456789012345678901234567890"}}))
	})

	t.Run("openai user-agent", func(t *testing.T) {
		require.Equal(t, "", ExtractOpenAIClientOSFamily(""))
		require.Equal(t, ClientOSFamilyWindows, ExtractOpenAIClientOSFamily("Codex Desktop/0.180.0-alpha.5.1 (Windows 10.0.26300; x86_64) unknown (Codex Desktop; 26.1218.51550)"))
		require.Equal(t, ClientOSFamilyMacOS, ExtractOpenAIClientOSFamily("Codex Desktop/0.180.0-alpha.5.1 (Mac OS 27.3.0; arm64) Apple_Terminal/489.11 (Codex Desktop; 26.1218.51550)"))
		require.Equal(t, ClientOSFamilyLinux, ExtractOpenAIClientOSFamily("codex-tui/0.180.0 (Ubuntu 24.04; x86_64) xterm-256color (codex-tui; 0.180.0)"))
		require.Equal(t, ClientOSFamilyWindows, ExtractOpenAIClientOSFamily("mirasim/0.179.0 (Windows 10.0.26200; x86_64) unknown (mirasim; 0.0.914)"))
		require.Equal(t, "", ExtractOpenAIClientOSFamily("curl/8.7.1"))
	})

	t.Run("context round-trip", func(t *testing.T) {
		ctx := WithClientOSFamily(context.Background(), "MacOS")
		require.Equal(t, ClientOSFamilyMacOS, GetClientOSFamily(ctx))
		ctx = WithClientOSFamily(ctx, "bogus")
		require.Equal(t, "", GetClientOSFamily(ctx))
		require.Equal(t, "", GetClientOSFamily(nil))
	})
}

func TestClientOSRoutingValidationAndNormalization(t *testing.T) {
	require.NoError(t, ValidateClientOSRoutingExtra(nil))
	require.NoError(t, ValidateClientOSRoutingExtra(map[string]any{ClientOSRoutingModeKey: ""}))
	require.NoError(t, ValidateClientOSRoutingExtra(map[string]any{ClientOSRoutingModeKey: "off"}))
	require.NoError(t, ValidateClientOSRoutingExtra(map[string]any{
		ClientOSRoutingModeKey:    "PREFER",
		ClientOSRoutingTargetsKey: []any{"linux", "Windows", "windows"},
	}))
	require.NoError(t, ValidateClientOSRoutingExtra(map[string]any{
		ClientOSRoutingModeKey:    "strict",
		ClientOSRoutingTargetsKey: []string{"macos"},
	}))

	// Error cases
	require.ErrorIs(t, ValidateClientOSRoutingExtra(map[string]any{ClientOSRoutingModeKey: "bogus"}), ErrInvalidClientOSRoutingMode)
	require.ErrorIs(t, ValidateClientOSRoutingExtra(map[string]any{ClientOSRoutingModeKey: true}), ErrInvalidClientOSRoutingMode)
	require.ErrorIs(t, ValidateClientOSRoutingExtra(map[string]any{
		ClientOSRoutingTargetsKey: []string{"windows"},
	}), ErrInvalidClientOSRoutingMode)
	require.ErrorIs(t, ValidateClientOSRoutingExtra(map[string]any{
		ClientOSRoutingModeKey: "prefer",
	}), ErrInvalidClientOSRoutingTargets)
	require.ErrorIs(t, ValidateClientOSRoutingExtra(map[string]any{
		ClientOSRoutingModeKey:    "strict",
		ClientOSRoutingTargetsKey: []any{},
	}), ErrInvalidClientOSRoutingTargets)
	require.ErrorIs(t, ValidateClientOSRoutingExtra(map[string]any{
		ClientOSRoutingModeKey:    "prefer",
		ClientOSRoutingTargetsKey: []any{"freebsd"},
	}), ErrInvalidClientOSRoutingTargets)
	require.ErrorIs(t, ValidateClientOSRoutingExtra(map[string]any{
		ClientOSRoutingModeKey:    "prefer",
		ClientOSRoutingTargetsKey: []any{123},
	}), ErrInvalidClientOSRoutingTargets)
	require.ErrorIs(t, ValidateClientOSRoutingExtra(map[string]any{
		ClientOSRoutingModeKey:    "prefer",
		ClientOSRoutingTargetsKey: "windows",
	}), ErrInvalidClientOSRoutingTargets)

	// Normalization deduplicates and canonically orders targets
	extra := map[string]any{
		ClientOSRoutingModeKey:    " STRICT ",
		ClientOSRoutingTargetsKey: []any{"Linux", "windows", "LINUX"},
		"other":                   "keep",
	}
	require.NoError(t, NormalizeClientOSRoutingExtra(extra))
	require.Equal(t, ClientOSRoutingModeStrict, extra[ClientOSRoutingModeKey])
	require.Equal(t, []string{ClientOSFamilyWindows, ClientOSFamilyLinux}, extra[ClientOSRoutingTargetsKey])
	require.Equal(t, "keep", extra["other"])

	// Off deletes both keys
	offExtra := map[string]any{
		ClientOSRoutingModeKey:    "off",
		ClientOSRoutingTargetsKey: []string{"windows"},
		"other":                   "keep",
	}
	require.NoError(t, NormalizeClientOSRoutingExtra(offExtra))
	_, hasMode := offExtra[ClientOSRoutingModeKey]
	_, hasTargets := offExtra[ClientOSRoutingTargetsKey]
	require.False(t, hasMode)
	require.False(t, hasTargets)
	require.Equal(t, "keep", offExtra["other"])

	// Account support enforcement
	require.NoError(t, validateClientOSRoutingForAccount(&Account{
		Platform: PlatformAnthropic,
		Type:     AccountTypeOAuth,
		Extra:    map[string]any{ClientOSRoutingModeKey: "strict", ClientOSRoutingTargetsKey: []string{"windows"}},
	}))
	require.NoError(t, validateClientOSRoutingForAccount(&Account{
		Platform: PlatformAnthropic,
		Type:     AccountTypeSetupToken,
		Extra:    map[string]any{ClientOSRoutingModeKey: "prefer", ClientOSRoutingTargetsKey: []string{"macos"}},
	}))
	require.NoError(t, validateClientOSRoutingForAccount(&Account{
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Extra:    map[string]any{ClientOSRoutingModeKey: "prefer", ClientOSRoutingTargetsKey: []string{"linux"}},
	}))
	require.ErrorIs(t, validateClientOSRoutingForAccount(&Account{
		Platform: PlatformAnthropic,
		Type:     AccountTypeAPIKey,
		Extra:    map[string]any{ClientOSRoutingModeKey: "strict", ClientOSRoutingTargetsKey: []string{"windows"}},
	}), ErrUnsupportedClientOSRoutingAccount)
	require.ErrorIs(t, validateClientOSRoutingForAccount(&Account{
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Extra: map[string]any{
			"openai_upstream_protocol": OpenAIUpstreamProtocolCodexNativeRelayV1,
			ClientOSRoutingModeKey:     "strict",
			ClientOSRoutingTargetsKey:  []string{"windows"},
		},
	}), ErrUnsupportedClientOSRoutingAccount)
	require.ErrorIs(t, validateClientOSRoutingForAccount(&Account{
		Platform: PlatformAntigravity,
		Type:     AccountTypeOAuth,
		Extra:    map[string]any{ClientOSRoutingModeKey: "prefer", ClientOSRoutingTargetsKey: []string{"macos"}},
	}), ErrUnsupportedClientOSRoutingAccount)
}

func TestAccountClientOSAllowsAndAffinityTier(t *testing.T) {
	generic := &Account{ID: 1, Platform: PlatformAnthropic, Type: AccountTypeOAuth}
	preferWin := &Account{
		ID: 2, Platform: PlatformAnthropic, Type: AccountTypeOAuth,
		Extra: map[string]any{ClientOSRoutingModeKey: "prefer", ClientOSRoutingTargetsKey: []string{"windows"}},
	}
	strictMac := &Account{
		ID: 3, Platform: PlatformOpenAI, Type: AccountTypeOAuth,
		Extra: map[string]any{ClientOSRoutingModeKey: "strict", ClientOSRoutingTargetsKey: []string{"macos"}},
	}

	require.True(t, generic.AllowsClientOS("windows"))
	require.True(t, generic.AllowsClientOS(""))
	require.Equal(t, clientOSAffinityTierGeneric, generic.ClientOSAffinityTier("windows"))
	require.Equal(t, clientOSAffinityTierGeneric, generic.ClientOSAffinityTier(""))

	require.True(t, preferWin.AllowsClientOS("windows"))
	require.True(t, preferWin.AllowsClientOS("macos"))
	require.True(t, preferWin.AllowsClientOS(""))
	require.Equal(t, clientOSAffinityTierMatched, preferWin.ClientOSAffinityTier("windows"))
	require.Equal(t, clientOSAffinityTierFallback, preferWin.ClientOSAffinityTier("macos"))
	require.Equal(t, clientOSAffinityTierFallback, preferWin.ClientOSAffinityTier(""))

	require.True(t, strictMac.AllowsClientOS("macos"))
	require.False(t, strictMac.AllowsClientOS("windows"))
	require.False(t, strictMac.AllowsClientOS(""))
	require.Equal(t, clientOSAffinityTierMatched, strictMac.ClientOSAffinityTier("macos"))
	require.Equal(t, clientOSAffinityTierBlocked, strictMac.ClientOSAffinityTier("windows"))
	require.Equal(t, clientOSAffinityTierBlocked, strictMac.ClientOSAffinityTier(""))
}

type clientOSGroupRepoStub struct {
	GroupRepository
	group *Group
}

func (s *clientOSGroupRepoStub) GetByIDLite(_ context.Context, _ int64) (*Group, error) {
	return s.group, nil
}

type clientOSAccountRepoStub struct {
	stubOpenAIAccountRepo
}

func (s *clientOSAccountRepoStub) ListByGroup(_ context.Context, _ int64) ([]Account, error) {
	return s.accounts, nil
}

func (s *clientOSAccountRepoStub) ListSchedulableByGroupIDAndPlatforms(_ context.Context, _ int64, platforms []string) ([]Account, error) {
	if len(platforms) == 0 {
		return s.accounts, nil
	}
	allow := make(map[string]struct{}, len(platforms))
	for _, p := range platforms {
		allow[p] = struct{}{}
	}
	out := make([]Account, 0, len(s.accounts))
	for _, acc := range s.accounts {
		if _, ok := allow[acc.Platform]; ok {
			out = append(out, acc)
		}
	}
	return out, nil
}

func TestGatewayService_ClaudeClientOSRoutingSelection(t *testing.T) {
	groupID := int64(10)
	accWinHighPrio := Account{
		ID:          1,
		Name:        "win-prefer",
		Platform:    PlatformAnthropic,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Priority:    10,
		Concurrency: 5,
		Extra: map[string]any{
			ClientOSRoutingModeKey:    ClientOSRoutingModePrefer,
			ClientOSRoutingTargetsKey: []string{ClientOSFamilyWindows},
		},
	}
	accMacLowPrio := Account{
		ID:          2,
		Name:        "mac-prefer",
		Platform:    PlatformAnthropic,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Priority:    50,
		Concurrency: 5,
		Extra: map[string]any{
			ClientOSRoutingModeKey:    ClientOSRoutingModePrefer,
			ClientOSRoutingTargetsKey: []string{ClientOSFamilyMacOS},
		},
	}
	accStrictLinux := Account{
		ID:          3,
		Name:        "linux-strict",
		Platform:    PlatformAnthropic,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Priority:    1,
		Concurrency: 5,
		Extra: map[string]any{
			ClientOSRoutingModeKey:    ClientOSRoutingModeStrict,
			ClientOSRoutingTargetsKey: []string{ClientOSFamilyLinux},
		},
	}

	repo := &clientOSAccountRepoStub{
		stubOpenAIAccountRepo: stubOpenAIAccountRepo{
			accounts: []Account{accWinHighPrio, accMacLowPrio, accStrictLinux},
		},
	}
	cache := &stubGatewayCache{sessionBindings: map[string]int64{}}
	svc := &GatewayService{
		accountRepo:        repo,
		groupRepo:          &clientOSGroupRepoStub{group: &Group{ID: groupID, Name: "cc-test", Platform: PlatformAnthropic, Status: StatusActive}},
		cache:              cache,
		concurrencyService: NewConcurrencyService(stubConcurrencyCache{}),
		cfg:                &config.Config{},
	}

	// macOS request must pick accMacLowPrio even though accWinHighPrio has higher priority
	// and accStrictLinux has priority 1 (blocked by strict).
	baseCtx := context.WithValue(context.Background(), ctxkey.Group, &Group{ID: groupID, Name: "cc-test", Platform: PlatformAnthropic, Status: StatusActive})
	macCtx := WithClientOSFamily(baseCtx, ClientOSFamilyMacOS)
	selected, err := svc.SelectAccountForModel(macCtx, &groupID, "sess-mac", "claude-sonnet-4-5")
	require.NoError(t, err)
	require.Equal(t, int64(2), selected.ID)

	// Load-aware path also prefers accMacLowPrio over higher-priority prefer=windows.
	sel, err := svc.SelectAccountWithLoadAwareness(macCtx, &groupID, "sess-mac-la", "claude-sonnet-4-5", nil, "")
	require.NoError(t, err)
	require.Equal(t, int64(2), sel.Account.ID)
	if sel.ReleaseFunc != nil {
		sel.ReleaseFunc()
	}

	// Linux request hits accStrictLinux (tier 0, priority 1).
	linuxCtx := WithClientOSFamily(baseCtx, ClientOSFamilyLinux)
	selected, err = svc.SelectAccountForModel(linuxCtx, &groupID, "sess-linux", "claude-sonnet-4-5")
	require.NoError(t, err)
	require.Equal(t, int64(3), selected.ID)

	// If macOS account is excluded, macOS falls back to prefer=windows (tier 2) and never enters strict=linux.
	selected, err = svc.SelectAccountForModelWithExclusions(macCtx, &groupID, "sess-mac-fallback", "claude-sonnet-4-5", map[int64]struct{}{2: {}})
	require.NoError(t, err)
	require.Equal(t, int64(1), selected.ID)

	// If only strict=linux remains, Windows and unknown OS requests are rejected and diagnosed as client_os_filtered.
	winCtx := WithClientOSFamily(baseCtx, ClientOSFamilyWindows)
	_, err = svc.SelectAccountForModelWithExclusions(winCtx, &groupID, "sess-win-blocked", "claude-sonnet-4-5", map[int64]struct{}{1: {}, 2: {}})
	require.Error(t, err)
	stats := svc.collectSelectionFailureStats(winCtx, repo.accounts, "claude-sonnet-4-5", PlatformAnthropic, map[int64]struct{}{1: {}, 2: {}}, false)
	require.Equal(t, 1, stats.ClientOSFiltered)
	require.Equal(t, []int64{3}, stats.SampleClientOSIDs)

	unknownCtx := baseCtx
	_, err = svc.SelectAccountForModelWithExclusions(unknownCtx, &groupID, "sess-unknown-blocked", "claude-sonnet-4-5", map[int64]struct{}{1: {}, 2: {}})
	require.Error(t, err)

	// Pre-existing sticky binding pointing to strict=linux must be rejected for a Windows request.
	require.NoError(t, cache.SetSessionAccountID(context.Background(), groupID, "sess-stale-strict", 3, time.Hour))
	selected, err = svc.SelectAccountForModel(winCtx, &groupID, "sess-stale-strict", "claude-sonnet-4-5")
	require.NoError(t, err)
	require.Equal(t, int64(1), selected.ID)
}

func TestOpenAIAccountScheduler_ClientOSRoutingSelection(t *testing.T) {
	groupID := int64(20)
	accWinHighPrio := Account{
		ID:          11,
		Name:        "openai-win-prefer",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Priority:    10,
		Concurrency: 5,
		Extra: map[string]any{
			ClientOSRoutingModeKey:    ClientOSRoutingModePrefer,
			ClientOSRoutingTargetsKey: []string{ClientOSFamilyWindows},
		},
	}
	accMacLowPrio := Account{
		ID:          12,
		Name:        "openai-mac-prefer",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Priority:    50,
		Concurrency: 5,
		Extra: map[string]any{
			ClientOSRoutingModeKey:    ClientOSRoutingModePrefer,
			ClientOSRoutingTargetsKey: []string{ClientOSFamilyMacOS},
		},
	}
	accStrictLinux := Account{
		ID:          13,
		Name:        "openai-linux-strict",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Priority:    1,
		Concurrency: 5,
		Extra: map[string]any{
			ClientOSRoutingModeKey:    ClientOSRoutingModeStrict,
			ClientOSRoutingTargetsKey: []string{ClientOSFamilyLinux},
		},
	}

	repo := stubOpenAIAccountRepo{
		accounts: []Account{accWinHighPrio, accMacLowPrio, accStrictLinux},
	}
	cache := &stubGatewayCache{sessionBindings: map[string]int64{}}
	svc := &OpenAIGatewayService{
		accountRepo:        repo,
		cache:              cache,
		concurrencyService: NewConcurrencyService(stubConcurrencyCache{}),
		cfg:                &config.Config{},
	}

	// macOS prefers accMacLowPrio over higher-priority prefer=windows and strict=linux.
	macCtx := WithClientOSFamily(context.Background(), ClientOSFamilyMacOS)
	sel, _, err := svc.SelectAccountWithScheduler(macCtx, &groupID, "", "oa-sess-mac", "gpt-5.3-codex", nil, OpenAIUpstreamTransportHTTPSSE)
	require.NoError(t, err)
	require.Equal(t, int64(12), sel.Account.ID)
	if sel.ReleaseFunc != nil {
		sel.ReleaseFunc()
	}

	// macOS falls back to prefer=windows when mac account is excluded (never picks strict=linux).
	sel, _, err = svc.SelectAccountWithScheduler(macCtx, &groupID, "", "oa-sess-mac-fb", "gpt-5.3-codex", map[int64]struct{}{12: {}}, OpenAIUpstreamTransportHTTPSSE)
	require.NoError(t, err)
	require.Equal(t, int64(11), sel.Account.ID)
	if sel.ReleaseFunc != nil {
		sel.ReleaseFunc()
	}

	// Windows rejected when only strict=linux remains.
	winCtx := WithClientOSFamily(context.Background(), ClientOSFamilyWindows)
	_, _, err = svc.SelectAccountWithScheduler(winCtx, &groupID, "", "oa-sess-win-blocked", "gpt-5.3-codex", map[int64]struct{}{11: {}, 12: {}}, OpenAIUpstreamTransportHTTPSSE)
	require.Error(t, err)

	// Stale sticky binding to strict=linux is dropped and re-selected for Windows.
	require.NoError(t, cache.SetSessionAccountID(context.Background(), groupID, "openai:oa-sess-stale-strict", 13, time.Hour))
	sel, _, err = svc.SelectAccountWithScheduler(winCtx, &groupID, "", "oa-sess-stale-strict", "gpt-5.3-codex", nil, OpenAIUpstreamTransportHTTPSSE)
	require.NoError(t, err)
	require.Equal(t, int64(11), sel.Account.ID)
	if sel.ReleaseFunc != nil {
		sel.ReleaseFunc()
	}

	// Unknown OS skips strict=linux and fails when only strict=linux remains.
	unknownCtx := context.Background()
	_, _, err = svc.SelectAccountWithScheduler(unknownCtx, &groupID, "", "oa-sess-unknown-blocked", "gpt-5.3-codex", map[int64]struct{}{11: {}, 12: {}}, OpenAIUpstreamTransportHTTPSSE)
	require.Error(t, err)
}

func TestOpenAIGatewayService_GetChatGPTBoundAccount_RejectsIncompatibleStrictOS(t *testing.T) {
	groupID := int64(30)
	winStrict := Account{
		ID:          31,
		Name:        "chatgpt-win-strict",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 5,
		AccountGroups: []AccountGroup{
			{AccountID: 31, GroupID: groupID},
		},
		GroupIDs: []int64{groupID},
		Extra: map[string]any{
			ClientOSRoutingModeKey:    ClientOSRoutingModeStrict,
			ClientOSRoutingTargetsKey: []string{ClientOSFamilyWindows},
		},
	}
	svc := &OpenAIGatewayService{
		accountRepo: stubOpenAIAccountRepo{accounts: []Account{winStrict}},
		cfg:         &config.Config{},
	}

	// Same OS (Windows) succeeds.
	winCtx := WithClientOSFamily(context.Background(), ClientOSFamilyWindows)
	got, err := svc.GetChatGPTBoundAccount(winCtx, &groupID, winStrict.ID)
	require.NoError(t, err)
	require.Equal(t, winStrict.ID, got.ID)

	// Cross-OS continuation (macOS) is permanently denied without transferring ownership.
	macCtx := WithClientOSFamily(context.Background(), ClientOSFamilyMacOS)
	_, err = svc.GetChatGPTBoundAccount(macCtx, &groupID, winStrict.ID)
	var unavailable *ChatGPTBoundAccountUnavailableError
	require.ErrorAs(t, err, &unavailable)
	require.Equal(t, ChatGPTBoundAccountPermanent, unavailable.Kind)
	require.Equal(t, ChatGPTBoundReasonDenied, unavailable.Reason)
}

func TestOpenAIGatewayService_IsAccountAllowedForClientOS(t *testing.T) {
	macStrict := Account{
		ID:          41,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Extra: map[string]any{
			ClientOSRoutingModeKey:    ClientOSRoutingModeStrict,
			ClientOSRoutingTargetsKey: []string{ClientOSFamilyMacOS},
		},
	}
	svc := &OpenAIGatewayService{
		accountRepo: stubOpenAIAccountRepo{accounts: []Account{macStrict}},
		cfg:         &config.Config{},
	}

	require.True(t, svc.IsAccountAllowedForClientOS(WithClientOSFamily(context.Background(), ClientOSFamilyMacOS), macStrict.ID))
	require.False(t, svc.IsAccountAllowedForClientOS(WithClientOSFamily(context.Background(), ClientOSFamilyWindows), macStrict.ID))
	require.False(t, svc.IsAccountAllowedForClientOS(context.Background(), macStrict.ID))
}

type dummyIdentityCache struct {
	IdentityCache
}

func TestGatewayService_PrioritizeCarpoolRespectsClientOSAffinity(t *testing.T) {
	accWinHighPrio := &Account{
		ID:          51,
		Platform:    PlatformAnthropic,
		Type:        AccountTypeOAuth,
		Priority:    1,
		Status:      StatusActive,
		Schedulable: true,
		Extra: map[string]any{
			"claude_oauth_mode":       ClaudeOAuthModeCarpool,
			ClientOSRoutingModeKey:    ClientOSRoutingModePrefer,
			ClientOSRoutingTargetsKey: []string{ClientOSFamilyWindows},
		},
	}
	accMacLowPrio := &Account{
		ID:          52,
		Platform:    PlatformAnthropic,
		Type:        AccountTypeOAuth,
		Priority:    50,
		Status:      StatusActive,
		Schedulable: true,
		Extra: map[string]any{
			"claude_oauth_mode":       ClaudeOAuthModeCarpool,
			ClientOSRoutingModeKey:    ClientOSRoutingModePrefer,
			ClientOSRoutingTargetsKey: []string{ClientOSFamilyMacOS},
		},
	}

	// Pre-populate carpool membership so account 51 (priority 1, prefer=windows) is an
	// already-admitted carpool member while account 52 (priority 50, prefer=macos) is not.
	macCtx := WithClientOSFamily(context.Background(), ClientOSFamilyMacOS)
	macCtx = context.WithValue(macCtx, carpoolAffinityContextKey{}, &carpoolAffinity{
		deviceID:   "dev-mac-1",
		membership: map[int64]bool{51: true, 52: false},
	})
	svc := &GatewayService{
		identityService: &IdentityService{cache: &dummyIdentityCache{}},
	}

	// Verify both account-only and load-bearing carpool helpers keep OS affinity above priority/membership.
	plain := []*Account{accWinHighPrio, accMacLowPrio}
	sortAccountsByClientOSAffinityAndPriority(plain, ClientOSFamilyMacOS, false)
	svc.prioritizeCarpoolAccounts(macCtx, plain)
	require.Equal(t, int64(52), plain[0].ID)

	withLoad := []accountWithLoad{
		{account: accWinHighPrio, loadInfo: &AccountLoadInfo{AccountID: 51, LoadRate: 0}},
		{account: accMacLowPrio, loadInfo: &AccountLoadInfo{AccountID: 52, LoadRate: 10}},
	}
	sortAndShuffleAccountsWithLoadByClientOS(withLoad, ClientOSFamilyMacOS)
	svc.prioritizeCarpoolWithLoad(macCtx, withLoad)
	require.Equal(t, int64(52), withLoad[0].account.ID)
}
