//go:build unit

package service

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	"github.com/stretchr/testify/require"
)

func setAGYSwitchesForG3Test(t *testing.T, sw domain.AntigravitySwitches) {
	t.Helper()
	prev := domain.CurrentAntigravitySwitches()
	domain.SetAntigravitySwitches(sw)
	t.Cleanup(func() { domain.SetAntigravitySwitches(prev) })
}

func makeMarkedAGYAccount(id int64, groupIDs []int64, ver int64, token string) *Account {
	return &Account{
		ID:          id,
		Name:        "agy-acct",
		Platform:    PlatformAntigravity,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 5,
		GroupIDs:    groupIDs,
		Credentials: map[string]any{
			AntigravityAccountMarkerKey: true,
			"access_token":              token,
			"refresh_token":             "rt-fake-value",
			"_token_version":            ver,
			"expires_at":                time.Now().UTC().Add(time.Hour).Format(time.RFC3339),
			"expires_in":                int64(3600),
		},
	}
}

type g3AccountRepo struct {
	*mockAccountRepoBasic
	mu            sync.Mutex
	accounts      map[int64]*Account
	updateCommits int
}

func newG3AccountRepo(accs ...*Account) *g3AccountRepo {
	m := make(map[int64]*Account, len(accs))
	for _, a := range accs {
		m[a.ID] = cloneG3Account(a)
	}
	return &g3AccountRepo{mockAccountRepoBasic: &mockAccountRepoBasic{}, accounts: m}
}

func cloneG3Account(a *Account) *Account {
	if a == nil {
		return nil
	}
	cp := *a
	if a.Credentials != nil {
		cp.Credentials = make(map[string]any, len(a.Credentials))
		for k, v := range a.Credentials {
			cp.Credentials[k] = v
		}
	}
	if a.GroupIDs != nil {
		cp.GroupIDs = append([]int64(nil), a.GroupIDs...)
	}
	if a.RateLimitedAt != nil {
		t := *a.RateLimitedAt
		cp.RateLimitedAt = &t
	}
	if a.RateLimitResetAt != nil {
		t := *a.RateLimitResetAt
		cp.RateLimitResetAt = &t
	}
	if a.TempUnschedulableUntil != nil {
		t := *a.TempUnschedulableUntil
		cp.TempUnschedulableUntil = &t
	}
	return &cp
}

func (r *g3AccountRepo) GetByID(_ context.Context, id int64) (*Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.accounts[id]
	if !ok {
		return nil, ErrAccountNotFound
	}
	return cloneG3Account(a), nil
}

func (r *g3AccountRepo) UpdateLocked(_ context.Context, id int64, fn func(*Account) error) (*Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.accounts[id]
	if !ok {
		return nil, ErrAccountNotFound
	}
	cp := cloneG3Account(a)
	if err := fn(cp); err != nil {
		return nil, err
	}
	r.accounts[id] = cloneG3Account(cp)
	r.updateCommits++
	return cloneG3Account(cp), nil
}

func (r *g3AccountRepo) ListSchedulableByGroupIDAndPlatform(_ context.Context, groupID int64, platform string) ([]Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Account
	for _, a := range r.accounts {
		if a.Platform != platform {
			continue
		}
		for _, g := range a.GroupIDs {
			if g == groupID {
				out = append(out, *cloneG3Account(a))
				break
			}
		}
	}
	return out, nil
}

func (r *g3AccountRepo) ListSchedulableByPlatform(_ context.Context, platform string) ([]Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Account
	for _, a := range r.accounts {
		if a.Platform == platform {
			out = append(out, *cloneG3Account(a))
		}
	}
	return out, nil
}

func (r *g3AccountRepo) ListSchedulableUngroupedByPlatform(_ context.Context, platform string) ([]Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Account
	for _, a := range r.accounts {
		if a.Platform == platform && len(a.GroupIDs) == 0 {
			out = append(out, *cloneG3Account(a))
		}
	}
	return out, nil
}

type g3ProxyRepo struct {
	ProxyRepository
	proxies map[int64]*Proxy
}

func (r *g3ProxyRepo) GetByID(_ context.Context, id int64) (*Proxy, error) {
	if p, ok := r.proxies[id]; ok {
		return p, nil
	}
	return nil, errors.New("proxy not found")
}

type g3GroupRepo struct {
	GroupRepository
	groups []Group
}

func (r *g3GroupRepo) ListActive(context.Context) ([]Group, error) {
	return r.groups, nil
}

type g3SchedulerCache struct {
	mu       sync.Mutex
	buckets  []SchedulerBucket
	snaps    map[string][]*Account
	accounts map[int64]*Account
}

func newG3SchedulerCache() *g3SchedulerCache {
	return &g3SchedulerCache{
		snaps:    make(map[string][]*Account),
		accounts: make(map[int64]*Account),
	}
}

func (c *g3SchedulerCache) GetSnapshot(_ context.Context, b SchedulerBucket) ([]*Account, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	accs, ok := c.snaps[b.String()]
	return accs, ok, nil
}
func (c *g3SchedulerCache) SetSnapshot(_ context.Context, b SchedulerBucket, accs []Account) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	cp := make([]*Account, len(accs))
	for i := range accs {
		cp[i] = cloneG3Account(&accs[i])
	}
	c.snaps[b.String()] = cp
	return nil
}
func (c *g3SchedulerCache) GetAccount(_ context.Context, id int64) (*Account, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return cloneG3Account(c.accounts[id]), nil
}
func (c *g3SchedulerCache) SetAccount(_ context.Context, a *Account) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.accounts[a.ID] = cloneG3Account(a)
	return nil
}
func (c *g3SchedulerCache) DeleteAccount(_ context.Context, id int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.accounts, id)
	return nil
}
func (c *g3SchedulerCache) UpdateLastUsed(context.Context, map[int64]time.Time) error { return nil }
func (c *g3SchedulerCache) TryLockBucket(context.Context, SchedulerBucket, time.Duration) (bool, error) {
	return true, nil
}
func (c *g3SchedulerCache) ListBuckets(context.Context) ([]SchedulerBucket, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]SchedulerBucket(nil), c.buckets...), nil
}
func (c *g3SchedulerCache) GetOutboxWatermark(context.Context) (int64, error) { return 0, nil }
func (c *g3SchedulerCache) SetOutboxWatermark(context.Context, int64) error   { return nil }

type g3UsageLogRepo struct {
	UsageLogRepository
	mu   sync.Mutex
	logs []*UsageLog
}

func (r *g3UsageLogRepo) Create(_ context.Context, log *UsageLog) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *log
	r.logs = append(r.logs, &cp)
	return true, nil
}

type g3UsageBillingRepo struct {
	mu       sync.Mutex
	commands []*UsageBillingCommand
	applyErr error
}

func (r *g3UsageBillingRepo) Apply(_ context.Context, cmd *UsageBillingCommand) (*UsageBillingApplyResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.applyErr != nil {
		return nil, r.applyErr
	}
	cp := *cmd
	r.commands = append(r.commands, &cp)
	return &UsageBillingApplyResult{Applied: true}, nil
}

type g3StickyStore struct {
	mu         sync.Mutex
	pending    map[string]string
	confirmed  map[string]string
	ctrl       map[int64]int64
	claimCalls int
	confCalls  int
	clearCalls int
}

func newG3StickyStore() *g3StickyStore {
	return &g3StickyStore{
		pending:   make(map[string]string),
		confirmed: make(map[string]string),
		ctrl:      make(map[int64]int64),
	}
}

func (s *g3StickyStore) ClaimPendingNX(_ context.Context, _, _ int64, sess string, accID int64, owner string, _ time.Duration) (AntigravityStickyClaimResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.claimCalls++
	if v, ok := s.confirmed[sess]; ok {
		return AntigravityStickyClaimResult{Status: AntigravityStickyClaimConfirmed, AccountID: parseTestAID(v), OwnerToken: parseTestTok(v)}, nil
	}
	if v, ok := s.pending[sess]; ok {
		return AntigravityStickyClaimResult{Status: AntigravityStickyClaimPending, AccountID: parseTestAID(v), OwnerToken: parseTestTok(v)}, nil
	}
	s.pending[sess] = formatTestVal(accID, owner)
	return AntigravityStickyClaimResult{Status: AntigravityStickyClaimClaimed, AccountID: accID, OwnerToken: owner}, nil
}

func (s *g3StickyStore) ConfirmIfOwner(_ context.Context, _, _ int64, sess string, accID int64, owner string, _ time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	exp := formatTestVal(accID, owner)
	if s.pending[sess] == exp || s.confirmed[sess] == exp {
		s.confirmed[sess] = exp
		delete(s.pending, sess)
		s.confCalls++
		return true, nil
	}
	return false, nil
}

func (s *g3StickyStore) ClearIfOwner(_ context.Context, _, _ int64, sess string, accID int64, owner string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	exp := formatTestVal(accID, owner)
	s.clearCalls++
	if s.pending[sess] == exp {
		delete(s.pending, sess)
		return true, nil
	}
	if s.confirmed[sess] == exp {
		delete(s.confirmed, sess)
		return true, nil
	}
	return false, nil
}

func (s *g3StickyStore) ReplaceStaleConfirmedIfAccount(_ context.Context, _, _ int64, sess string, staleID, newID int64, newOwner string, _ time.Duration) (AntigravityStickyClaimResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if v, ok := s.confirmed[sess]; ok && parseTestAID(v) == staleID {
		delete(s.confirmed, sess)
		s.pending[sess] = formatTestVal(newID, newOwner)
		return AntigravityStickyClaimResult{Status: AntigravityStickyClaimClaimed, AccountID: newID, OwnerToken: newOwner}, nil
	}
	return AntigravityStickyClaimResult{Status: AntigravityStickyClaimConfirmed, AccountID: staleID}, nil
}

func (s *g3StickyStore) GetControlAffinity(_ context.Context, _, keyID int64) (int64, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, ok := s.ctrl[keyID]
	return id, ok, nil
}

func (s *g3StickyStore) SetControlAffinity(_ context.Context, _, keyID, accID int64, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ctrl[keyID] = accID
	return nil
}

func formatTestVal(id int64, tok string) string {
	return string(rune(id+'0')) + ":" + tok
}
func parseTestAID(v string) int64 {
	if len(v) == 0 {
		return 0
	}
	return int64(v[0] - '0')
}
func parseTestTok(v string) string {
	for i := 0; i < len(v); i++ {
		if v[i] == ':' {
			return v[i+1:]
		}
	}
	return ""
}

type g3ResponseWriter struct {
	header      http.Header
	status      int
	buf         bytes.Buffer
	writeErr    error
	failAfterN  int
	writesCount int
	deadlines   []time.Time
}

func newG3ResponseWriter() *g3ResponseWriter {
	return &g3ResponseWriter{header: make(http.Header)}
}
func (w *g3ResponseWriter) Header() http.Header { return w.header }
func (w *g3ResponseWriter) WriteHeader(code int) {
	w.status = code
}
func (w *g3ResponseWriter) Write(p []byte) (int, error) {
	w.writesCount++
	if w.writeErr != nil && w.writesCount > w.failAfterN {
		return 0, w.writeErr
	}
	return w.buf.Write(p)
}

type g3SettingRepo struct {
	SettingRepository
	mu     sync.Mutex
	values map[string]string
	err    error
}

func (r *g3SettingRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return nil, r.err
	}
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if v, ok := r.values[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}

func TestAntigravityDomainGateAndIsSchedulable(t *testing.T) {
	// Effective dependency: gateway requires scheduling -> platform; user_visible is independent.
	eff := (domain.AntigravitySwitches{PlatformEnabled: true, SchedulingEnabled: false, GatewayEnabled: true}).Effective()
	require.False(t, eff.GatewayEnabled)

	eff = (domain.AntigravitySwitches{PlatformEnabled: true, UserVisibleEnabled: false, SchedulingEnabled: true, GatewayEnabled: true}).Effective()
	require.True(t, eff.GatewayEnabled)

	setAGYSwitchesForG3Test(t, eff)
	require.True(t, AntigravityGatewayEnabled())

	acc := makeMarkedAGYAccount(1, []int64{10}, 1, "tok")
	// Account.IsSchedulable() MUST remain false for Antigravity (I04).
	require.False(t, acc.IsSchedulable())
	require.True(t, acc.IsAntigravitySchedulable())

	// Owner paused / non-oauth / unmarked / rate-limited all rejected.
	paused := cloneG3Account(acc)
	now := time.Now().UTC()
	paused.OwnerPausedAt = &now
	require.False(t, paused.IsAntigravitySchedulable())

	nonOAuth := cloneG3Account(acc)
	nonOAuth.Type = AccountTypeAPIKey
	require.False(t, nonOAuth.IsAntigravitySchedulable())

	unmarked := cloneG3Account(acc)
	delete(unmarked.Credentials, AntigravityAccountMarkerKey)
	require.False(t, unmarked.IsAntigravitySchedulable())

	future := now.Add(time.Minute)
	rl := cloneG3Account(acc)
	rl.RateLimitResetAt = &future
	require.False(t, rl.IsAntigravitySchedulable())
}

func TestSchedulerSnapshotAntigravityIsolationAndMerge(t *testing.T) {
	setAGYSwitchesForG3Test(t, domain.AntigravitySwitches{
		PlatformEnabled:   true,
		SchedulingEnabled: true,
		GatewayEnabled:    true,
	})
	agyAcc := makeMarkedAGYAccount(5, []int64{10}, 1, "tok")
	cache := newG3SchedulerCache()
	cache.accounts[5] = agyAcc
	cache.buckets = []SchedulerBucket{{GroupID: 1, Platform: PlatformAnthropic, Mode: SchedulerModeSingle}}
	groupRepo := &g3GroupRepo{groups: []Group{{ID: 10, Platform: PlatformAntigravity, Status: StatusActive}}}
	acctRepo := newG3AccountRepo(agyAcc)

	svc := NewSchedulerSnapshotService(cache, nil, acctRepo, groupRepo, &config.Config{})

	// GetAccount stays Claude/OpenAI only (refuses Antigravity).
	_, err := svc.GetAccount(context.Background(), 5)
	require.Error(t, err)

	// GetAntigravityAccount returns the marked OAuth account.
	got, err := svc.GetAntigravityAccount(context.Background(), 5)
	require.NoError(t, err)
	require.Equal(t, int64(5), got.ID)

	// B11: mergeAntigravityBuckets keeps existing Claude/OpenAI bucket untouched and appends AGY buckets.
	merged := svc.mergeAntigravityBuckets(context.Background(), cache.buckets)
	require.Contains(t, merged, SchedulerBucket{GroupID: 1, Platform: PlatformAnthropic, Mode: SchedulerModeSingle})
	require.Contains(t, merged, SchedulerBucket{GroupID: 0, Platform: PlatformAntigravity, Mode: SchedulerModeSingle})
	require.Contains(t, merged, SchedulerBucket{GroupID: 10, Platform: PlatformAntigravity, Mode: SchedulerModeForced})

	// Simple mode drops legacy non-zero AGY buckets and builds only gid = 0.
	simpleSvc := NewSchedulerSnapshotService(cache, nil, acctRepo, groupRepo, &config.Config{RunMode: config.RunModeSimple})
	simpleMerged := simpleSvc.mergeAntigravityBuckets(context.Background(), []SchedulerBucket{
		{GroupID: 10, Platform: PlatformAntigravity, Mode: SchedulerModeSingle},
		{GroupID: 0, Platform: PlatformOpenAI, Mode: SchedulerModeSingle},
	})
	require.NotContains(t, simpleMerged, SchedulerBucket{GroupID: 10, Platform: PlatformAntigravity, Mode: SchedulerModeSingle})
	require.Contains(t, simpleMerged, SchedulerBucket{GroupID: 0, Platform: PlatformAntigravity, Mode: SchedulerModeSingle})
	require.Contains(t, simpleMerged, SchedulerBucket{GroupID: 0, Platform: PlatformOpenAI, Mode: SchedulerModeSingle})
}

func TestAntigravitySwitchServiceAsyncRebuildCallback(t *testing.T) {
	setAGYSwitchesForG3Test(t, domain.AntigravitySwitches{})
	repo := &g3SettingRepo{values: map[string]string{
		SettingKeyAntigravityPlatformEnabled:   "true",
		SettingKeyAntigravitySchedulingEnabled: "true",
		SettingKeyAntigravityGatewayEnabled:    "true",
	}}
	svc := NewAntigravitySwitchService(repo, time.Hour)
	defer svc.Stop()

	notified := make(chan struct{}, 4)
	svc.SetOnSchedulingEnabled(func(context.Context) {
		notified <- struct{}{}
	})

	// false -> true fires callback outside locks.
	require.NoError(t, svc.Refresh(context.Background()))
	select {
	case <-notified:
	case <-time.After(2 * time.Second):
		t.Fatal("expected async scheduling-enabled callback")
	}

	// Registering when already enabled fires immediately once.
	immediate := make(chan struct{}, 2)
	svc.SetOnSchedulingEnabled(func(context.Context) {
		immediate <- struct{}{}
	})
	select {
	case <-immediate:
	case <-time.After(2 * time.Second):
		t.Fatal("expected immediate callback when already enabled")
	}
}

func TestStrictExactPricingAndThinkingSuffixFallback(t *testing.T) {
	ps := &PricingService{
		pricingData: map[string]*LiteLLMModelPricing{
			"gemini-2.5-pro": {
				InputCostPerToken:           2e-6,
				OutputCostPerToken:          10e-6,
				CacheReadInputTokenCost:     0.5e-6,
				CacheCreationInputTokenCost: 2e-6,
			},
			"alias-target": {
				InputCostPerToken:  1e-6,
				OutputCostPerToken: 4e-6,
			},
		},
		modelAliases: map[string]string{
			"my-custom-alias": "alias-target",
		},
		modelOverrides: map[string]ModelPriceOverride{
			"override-only-both": {Input: g3FloatPtr(3), Output: g3FloatPtr(12)},
			"override-only-one":  {Input: g3FloatPtr(3)},
			"zero-override":      {Input: g3FloatPtr(0), Output: g3FloatPtr(0)},
		},
	}
	bs := NewBillingService(&config.Config{}, ps)
	tokens := UsageTokens{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 200}

	// 1. Exact hit.
	cost, missing, err := bs.CalculateExactCostWithThinkingSuffixFallback("gemini-2.5-pro", tokens, 2.0)
	require.NoError(t, err)
	require.False(t, missing)
	require.InDelta(t, 0.0071, cost.TotalCost, 1e-9)
	require.InDelta(t, 0.0142, cost.ActualCost, 1e-9)

	// 2. Single thinking suffix strip (-high -> base).
	cost, missing, err = bs.CalculateExactCostWithThinkingSuffixFallback("gemini-2.5-pro-high", tokens, 1.0)
	require.NoError(t, err)
	require.False(t, missing)
	require.Equal(t, "gemini-2.5-pro-high", cost.PricingSnapshot.BilledModel)
	require.Equal(t, "gemini-2.5-pro", cost.PricingSnapshot.ResolvedModel)

	// 3. Double suffix is NOT stripped twice -> unpriced!
	cost, missing, err = bs.CalculateExactCostWithThinkingSuffixFallback("gemini-2.5-pro-high-low", tokens, 1.0)
	require.NoError(t, err)
	require.True(t, missing)
	require.Equal(t, 0.0, cost.TotalCost)

	// 4. Hardcoded family fallback (gemini-3.1-pro) MUST NOT trigger!
	cost, missing, err = bs.CalculateExactCostWithThinkingSuffixFallback("gemini-3.1-pro-preview", tokens, 1.0)
	require.NoError(t, err)
	require.True(t, missing)
	require.Equal(t, 0.0, cost.TotalCost)

	// 5. Explicit alias exact hit.
	cost, missing, err = bs.CalculateExactCostWithThinkingSuffixFallback("my-custom-alias", tokens, 1.0)
	require.NoError(t, err)
	require.False(t, missing)
	require.InDelta(t, 0.003, cost.TotalCost, 1e-9)

	// 6. Override-only requires BOTH input and output (zero allowed).
	_, missing, err = bs.CalculateExactCostWithThinkingSuffixFallback("override-only-both", tokens, 1.0)
	require.NoError(t, err)
	require.False(t, missing)

	_, missing, err = bs.CalculateExactCostWithThinkingSuffixFallback("override-only-one", tokens, 1.0)
	require.NoError(t, err)
	require.True(t, missing)

	cost, missing, err = bs.CalculateExactCostWithThinkingSuffixFallback("zero-override", tokens, 1.0)
	require.NoError(t, err)
	require.False(t, missing)
	require.Equal(t, 0.0, cost.TotalCost)

	// B4: Alias priority matches PricingService (alias target wins over raw key,
	// multi-hop works, missing alias target does NOT fall back to raw key,
	// override keyed on requested model overlays alias target).
	aliasPS := &PricingService{
		pricingData: map[string]*LiteLLMModelPricing{
			"model-a": {InputCostPerToken: 2e-6, OutputCostPerToken: 2e-6},
			"model-b": {InputCostPerToken: 5e-6, OutputCostPerToken: 5e-6},
			"model-c": {InputCostPerToken: 9e-6, OutputCostPerToken: 9e-6},
		},
		modelAliases: map[string]string{
			"model-a":        "model-b",
			"hop-a":          "hop-b",
			"hop-b":          "model-c",
			"dangling-alias": "nonexistent-target",
			"ov-alias":       "model-b",
		},
		modelOverrides: map[string]ModelPriceOverride{
			"ov-alias": {Input: g3FloatPtr(10)},
		},
	}
	aliasBS := NewBillingService(&config.Config{}, aliasPS)
	t1000 := UsageTokens{InputTokens: 1000, OutputTokens: 1000}

	// model-a ($2) -> model-b ($5) must bill at $5 (0.010 total).
	cost, missing, err = aliasBS.CalculateExactCostWithThinkingSuffixFallback("model-a", t1000, 1.0)
	require.NoError(t, err)
	require.False(t, missing)
	require.InDelta(t, 0.010, cost.TotalCost, 1e-9)
	require.Equal(t, "model-b", cost.PricingSnapshot.ResolvedModel)

	// Multi-hop hop-a -> hop-b -> model-c ($9) must bill at $9 (0.018 total).
	cost, missing, err = aliasBS.CalculateExactCostWithThinkingSuffixFallback("hop-a", t1000, 1.0)
	require.NoError(t, err)
	require.False(t, missing)
	require.InDelta(t, 0.018, cost.TotalCost, 1e-9)

	// Alias whose target is missing MUST be unpriced (never fall back to raw key).
	aliasPS.mu.Lock()
	aliasPS.pricingData["dangling-alias"] = &LiteLLMModelPricing{InputCostPerToken: 1e-6, OutputCostPerToken: 1e-6}
	aliasPS.mu.Unlock()
	cost, missing, err = aliasBS.CalculateExactCostWithThinkingSuffixFallback("dangling-alias", t1000, 1.0)
	require.NoError(t, err)
	require.True(t, missing)
	require.Equal(t, 0.0, cost.TotalCost)

	// Alias + override on requested model: input=10 (override), output=5 (inherited from model-b).
	cost, missing, err = aliasBS.CalculateExactCostWithThinkingSuffixFallback("ov-alias", t1000, 1.0)
	require.NoError(t, err)
	require.False(t, missing)
	require.InDelta(t, 0.015, cost.TotalCost, 1e-9)
}

func TestAntigravityGeminiProviderPrefixExactPricing(t *testing.T) {
	tokens := UsageTokens{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 200}

	t.Run("gemini prefix after single thinking suffix strip", func(t *testing.T) {
		ps := &PricingService{
			pricingData: map[string]*LiteLLMModelPricing{
				"gemini/gemini-helium": {
					InputCostPerToken:       2e-6,
					OutputCostPerToken:      10e-6,
					CacheReadInputTokenCost: 0.5e-6,
				},
			},
		}
		bs := NewBillingService(&config.Config{}, ps)

		cost, missing, err := bs.CalculateExactCostWithThinkingSuffixFallback("gemini-helium-medium", tokens, 1.5)
		require.NoError(t, err)
		require.False(t, missing)
		require.NotNil(t, cost.PricingSnapshot)
		require.Equal(t, "gemini-helium-medium", cost.PricingSnapshot.BilledModel)
		require.Equal(t, "gemini/gemini-helium", cost.PricingSnapshot.ResolvedModel)
		// 1000*2e-6 + 500*10e-6 + 200*0.5e-6 = 0.002 + 0.005 + 0.0001 = 0.0071
		require.InDelta(t, 0.0071, cost.TotalCost, 1e-9)
		require.InDelta(t, 0.01065, cost.ActualCost, 1e-9)
		require.InDelta(t, 0.0001, cost.CacheReadCost, 1e-9)

		// Bare requested name without thinking suffix also keeps BilledModel normalized.
		cost, missing, err = bs.CalculateExactCostWithThinkingSuffixFallback("GEMINI-HELIUM", tokens, 1.0)
		require.NoError(t, err)
		require.False(t, missing)
		require.Equal(t, "gemini-helium", cost.PricingSnapshot.BilledModel)
		require.Equal(t, "gemini/gemini-helium", cost.PricingSnapshot.ResolvedModel)
		require.InDelta(t, 0.0071, cost.TotalCost, 1e-9)
	})

	t.Run("vertex_ai fallback when gemini prefix absent", func(t *testing.T) {
		ps := &PricingService{
			pricingData: map[string]*LiteLLMModelPricing{
				"vertex_ai/gemini-4-neon": {
					InputCostPerToken:       3e-6,
					OutputCostPerToken:      12e-6,
					CacheReadInputTokenCost: 1e-6,
				},
			},
		}
		bs := NewBillingService(&config.Config{}, ps)

		cost, missing, err := bs.CalculateExactCostWithThinkingSuffixFallback("gemini-4-neon-high", tokens, 1.0)
		require.NoError(t, err)
		require.False(t, missing)
		require.Equal(t, "gemini-4-neon-high", cost.PricingSnapshot.BilledModel)
		require.Equal(t, "vertex_ai/gemini-4-neon", cost.PricingSnapshot.ResolvedModel)
		// 1000*3e-6 + 500*12e-6 + 200*1e-6 = 0.003 + 0.006 + 0.0002 = 0.0092
		require.InDelta(t, 0.0092, cost.TotalCost, 1e-9)
	})

	t.Run("invalid gemini prefix falls through to valid vertex_ai or returns missing", func(t *testing.T) {
		ps := &PricingService{
			pricingData: map[string]*LiteLLMModelPricing{
				"gemini/gemini-4-helium": {
					InputCostPerToken:  0,
					OutputCostPerToken: 0,
				},
				"vertex_ai/gemini-4-helium": {
					InputCostPerToken:  4e-6,
					OutputCostPerToken: 16e-6,
				},
			},
		}
		bs := NewBillingService(&config.Config{}, ps)

		cost, missing, err := bs.CalculateExactCostWithThinkingSuffixFallback("gemini-4-helium-medium", tokens, 1.0)
		require.NoError(t, err)
		require.False(t, missing)
		require.Equal(t, "gemini-4-helium-medium", cost.PricingSnapshot.BilledModel)
		require.Equal(t, "vertex_ai/gemini-4-helium", cost.PricingSnapshot.ResolvedModel)
		require.InDelta(t, 0.012, cost.TotalCost, 1e-9)

		// When neither gemini/ nor vertex_ai/ has valid pricing, return missing = true.
		psInvalid := &PricingService{
			pricingData: map[string]*LiteLLMModelPricing{
				"gemini/gemini-4-helium": {
					InputCostPerToken:  0,
					OutputCostPerToken: 0,
				},
				"vertex_ai/gemini-4-helium": {
					InputCostPerToken:  1e-6,
					OutputCostPerToken: 0,
				},
			},
		}
		bsInvalid := NewBillingService(&config.Config{}, psInvalid)

		cost, missing, err = bsInvalid.CalculateExactCostWithThinkingSuffixFallback("gemini-4-helium-medium", tokens, 1.0)
		require.NoError(t, err)
		require.True(t, missing)
		require.Equal(t, 0.0, cost.TotalCost)
	})

	t.Run("bare key and admin override beat provider prefix", func(t *testing.T) {
		psBare := &PricingService{
			pricingData: map[string]*LiteLLMModelPricing{
				"gemini-helium": {
					InputCostPerToken:  1e-6,
					OutputCostPerToken: 2e-6,
				},
				"gemini/gemini-helium": {
					InputCostPerToken:  9e-6,
					OutputCostPerToken: 9e-6,
				},
			},
		}
		bsBare := NewBillingService(&config.Config{}, psBare)

		cost, missing, err := bsBare.CalculateExactCostWithThinkingSuffixFallback("gemini-helium-medium", tokens, 1.0)
		require.NoError(t, err)
		require.False(t, missing)
		require.Equal(t, "gemini-helium-medium", cost.PricingSnapshot.BilledModel)
		require.Equal(t, "gemini-helium", cost.PricingSnapshot.ResolvedModel)
		require.InDelta(t, 0.002, cost.TotalCost, 1e-9)

		psOverrideBase := &PricingService{
			pricingData: map[string]*LiteLLMModelPricing{
				"gemini/gemini-helium": {
					InputCostPerToken:  9e-6,
					OutputCostPerToken: 9e-6,
				},
			},
			modelOverrides: map[string]ModelPriceOverride{
				"gemini-helium": {Input: g3FloatPtr(3), Output: g3FloatPtr(6)},
			},
		}
		bsOverrideBase := NewBillingService(&config.Config{}, psOverrideBase)

		cost, missing, err = bsOverrideBase.CalculateExactCostWithThinkingSuffixFallback("gemini-helium-medium", tokens, 1.0)
		require.NoError(t, err)
		require.False(t, missing)
		require.Equal(t, "gemini-helium-medium", cost.PricingSnapshot.BilledModel)
		require.Equal(t, "gemini-helium", cost.PricingSnapshot.ResolvedModel)
		require.InDelta(t, 0.006, cost.TotalCost, 1e-9)

		psOverrideReq := &PricingService{
			pricingData: map[string]*LiteLLMModelPricing{
				"gemini/gemini-helium": {
					InputCostPerToken:  9e-6,
					OutputCostPerToken: 9e-6,
				},
			},
			modelOverrides: map[string]ModelPriceOverride{
				"gemini-helium-medium": {Input: g3FloatPtr(5), Output: g3FloatPtr(10)},
			},
		}
		bsOverrideReq := NewBillingService(&config.Config{}, psOverrideReq)

		cost, missing, err = bsOverrideReq.CalculateExactCostWithThinkingSuffixFallback("gemini-helium-medium", tokens, 1.0)
		require.NoError(t, err)
		require.False(t, missing)
		require.Equal(t, "gemini-helium-medium", cost.PricingSnapshot.BilledModel)
		require.Equal(t, "gemini-helium-medium", cost.PricingSnapshot.ResolvedModel)
		require.InDelta(t, 0.010, cost.TotalCost, 1e-9)
	})

	t.Run("double suffix and non-gemini prefix lookup rejected", func(t *testing.T) {
		ps := &PricingService{
			pricingData: map[string]*LiteLLMModelPricing{
				"gemini/gemini-helium": {
					InputCostPerToken:  2e-6,
					OutputCostPerToken: 10e-6,
				},
				"gemini/gemini-helium-medium": {
					InputCostPerToken:  3e-6,
					OutputCostPerToken: 12e-6,
				},
				"gemini/claude-unknown": {
					InputCostPerToken:  2e-6,
					OutputCostPerToken: 10e-6,
				},
				"vertex_ai/claude-unknown": {
					InputCostPerToken:  2e-6,
					OutputCostPerToken: 10e-6,
				},
			},
		}
		bs := NewBillingService(&config.Config{}, ps)

		// Double-suffixed model must be rejected even when an intermediate
		// prefixed key (gemini/gemini-helium-medium) exists.
		cost, missing, err := bs.CalculateExactCostWithThinkingSuffixFallback("gemini-helium-medium-low", tokens, 1.0)
		require.NoError(t, err)
		require.True(t, missing)
		require.Equal(t, 0.0, cost.TotalCost)

		cost, missing, err = bs.CalculateExactCostWithThinkingSuffixFallback("claude-unknown-high", tokens, 1.0)
		require.NoError(t, err)
		require.True(t, missing)
		require.Equal(t, 0.0, cost.TotalCost)
	})

	t.Run("nil dynamic gemini prefix falls through to vertex_ai", func(t *testing.T) {
		ps := &PricingService{
			pricingData: map[string]*LiteLLMModelPricing{
				"gemini/gemini-helium": nil,
				"vertex_ai/gemini-helium": {
					InputCostPerToken:  4e-6,
					OutputCostPerToken: 16e-6,
				},
			},
		}
		bs := NewBillingService(&config.Config{}, ps)

		cost, missing, err := bs.CalculateExactCostWithThinkingSuffixFallback("gemini-helium-medium", tokens, 1.0)
		require.NoError(t, err)
		require.False(t, missing)
		require.Equal(t, "gemini-helium-medium", cost.PricingSnapshot.BilledModel)
		require.Equal(t, "vertex_ai/gemini-helium", cost.PricingSnapshot.ResolvedModel)
		require.InDelta(t, 0.012, cost.TotalCost, 1e-9)
	})

	t.Run("partial and explicit-zero admin overrides survive prefix and suffix fallback", func(t *testing.T) {
		basePricing := map[string]*LiteLLMModelPricing{
			"gemini/gemini-helium": {
				InputCostPerToken:       2e-6,
				OutputCostPerToken:      10e-6,
				CacheReadInputTokenCost: 0.5e-6,
			},
		}

		// 1. Base partial override: Input = $3 only; Output & CacheRead inherit from gemini/gemini-helium.
		bsBaseInput := NewBillingService(&config.Config{}, &PricingService{
			pricingData: basePricing,
			modelOverrides: map[string]ModelPriceOverride{
				"gemini-helium": {Input: g3FloatPtr(3)},
			},
		})
		cost, missing, err := bsBaseInput.CalculateExactCostWithThinkingSuffixFallback("gemini-helium-medium", tokens, 1.0)
		require.NoError(t, err)
		require.False(t, missing)
		require.Equal(t, "gemini-helium-medium", cost.PricingSnapshot.BilledModel)
		require.Equal(t, "gemini/gemini-helium", cost.PricingSnapshot.ResolvedModel)
		require.NotNil(t, cost.PricingSnapshot.Override.Input)
		require.Equal(t, 3.0, *cost.PricingSnapshot.Override.Input)
		require.Nil(t, cost.PricingSnapshot.Override.Output)
		// 1000*3e-6 + 500*10e-6 + 200*0.5e-6 = 0.0081
		require.InDelta(t, 0.0081, cost.TotalCost, 1e-9)

		// 2. Requested-model partial override beats base override on overlapping field,
		//    inherits non-overlapping field from base and prefix overrides, and dynamic fields.
		bsLayered := NewBillingService(&config.Config{}, &PricingService{
			pricingData: basePricing,
			modelOverrides: map[string]ModelPriceOverride{
				"gemini-helium-medium": {Input: g3FloatPtr(5)},
				"gemini-helium":        {Input: g3FloatPtr(3), CacheRead: g3FloatPtr(1)},
				"gemini/gemini-helium": {Output: g3FloatPtr(12), CacheRead: g3FloatPtr(2)},
			},
		})
		cost, missing, err = bsLayered.CalculateExactCostWithThinkingSuffixFallback("gemini-helium-medium", tokens, 1.0)
		require.NoError(t, err)
		require.False(t, missing)
		require.Equal(t, "gemini-helium-medium", cost.PricingSnapshot.BilledModel)
		require.Equal(t, "gemini/gemini-helium", cost.PricingSnapshot.ResolvedModel)
		require.NotNil(t, cost.PricingSnapshot.Override.Input)
		require.NotNil(t, cost.PricingSnapshot.Override.Output)
		require.NotNil(t, cost.PricingSnapshot.Override.CacheRead)
		require.Equal(t, 5.0, *cost.PricingSnapshot.Override.Input)
		require.Equal(t, 12.0, *cost.PricingSnapshot.Override.Output)
		require.Equal(t, 1.0, *cost.PricingSnapshot.Override.CacheRead)
		// 1000*5e-6 + 500*12e-6 + 200*1e-6 = 0.0112
		require.InDelta(t, 0.0112, cost.TotalCost, 1e-9)

		// 3. Explicit zero Input override on base is preserved as free (never treated as missing).
		bsZeroInput := NewBillingService(&config.Config{}, &PricingService{
			pricingData: basePricing,
			modelOverrides: map[string]ModelPriceOverride{
				"gemini-helium": {Input: g3FloatPtr(0)},
			},
		})
		cost, missing, err = bsZeroInput.CalculateExactCostWithThinkingSuffixFallback("gemini-helium-medium", tokens, 1.0)
		require.NoError(t, err)
		require.False(t, missing)
		require.Equal(t, "gemini/gemini-helium", cost.PricingSnapshot.ResolvedModel)
		require.NotNil(t, cost.PricingSnapshot.Override.Input)
		require.Equal(t, 0.0, *cost.PricingSnapshot.Override.Input)
		// 1000*0 + 500*10e-6 + 200*0.5e-6 = 0.0051
		require.InDelta(t, 0.0, cost.InputCost, 1e-9)
		require.InDelta(t, 0.0051, cost.TotalCost, 1e-9)

		// 4. Cache-only override on base applies over gemini/gemini-helium.
		bsCacheOnly := NewBillingService(&config.Config{}, &PricingService{
			pricingData: basePricing,
			modelOverrides: map[string]ModelPriceOverride{
				"gemini-helium": {CacheRead: g3FloatPtr(0.25)},
			},
		})
		cost, missing, err = bsCacheOnly.CalculateExactCostWithThinkingSuffixFallback("gemini-helium-medium", tokens, 1.0)
		require.NoError(t, err)
		require.False(t, missing)
		require.Equal(t, "gemini/gemini-helium", cost.PricingSnapshot.ResolvedModel)
		require.NotNil(t, cost.PricingSnapshot.Override.CacheRead)
		require.Equal(t, 0.25, *cost.PricingSnapshot.Override.CacheRead)
		// 1000*2e-6 + 500*10e-6 + 200*0.25e-6 = 0.00705
		require.InDelta(t, 0.00705, cost.TotalCost, 1e-9)

		// 5. Partial override on req + partial override on base combine cleanly over dynamic entry
		//    without dropping inherited CacheRead.
		bsSplitReqBase := NewBillingService(&config.Config{}, &PricingService{
			pricingData: basePricing,
			modelOverrides: map[string]ModelPriceOverride{
				"gemini-helium-medium": {Input: g3FloatPtr(5)},
				"gemini-helium":        {Output: g3FloatPtr(6)},
			},
		})
		cost, missing, err = bsSplitReqBase.CalculateExactCostWithThinkingSuffixFallback("gemini-helium-medium", tokens, 1.0)
		require.NoError(t, err)
		require.False(t, missing)
		require.Equal(t, "gemini/gemini-helium", cost.PricingSnapshot.ResolvedModel)
		require.Equal(t, 5.0, *cost.PricingSnapshot.Override.Input)
		require.Equal(t, 6.0, *cost.PricingSnapshot.Override.Output)
		// 1000*5e-6 + 500*6e-6 + 200*0.5e-6 = 0.0081
		require.InDelta(t, 0.0081, cost.TotalCost, 1e-9)
	})

	t.Run("candidate precedence: gemini/<req> beats bare <base>, gemini/ beats vertex_ai/", func(t *testing.T) {
		psReqPref := &PricingService{
			pricingData: map[string]*LiteLLMModelPricing{
				"gemini/gemini-helium-medium": {
					InputCostPerToken:  7e-6,
					OutputCostPerToken: 14e-6,
				},
				"gemini-helium": {
					InputCostPerToken:  1e-6,
					OutputCostPerToken: 2e-6,
				},
			},
		}
		bsReqPref := NewBillingService(&config.Config{}, psReqPref)

		cost, missing, err := bsReqPref.CalculateExactCostWithThinkingSuffixFallback("gemini-helium-medium", tokens, 1.0)
		require.NoError(t, err)
		require.False(t, missing)
		require.Equal(t, "gemini-helium-medium", cost.PricingSnapshot.BilledModel)
		require.Equal(t, "gemini/gemini-helium-medium", cost.PricingSnapshot.ResolvedModel)
		// 1000*7e-6 + 500*14e-6 = 0.014
		require.InDelta(t, 0.014, cost.TotalCost, 1e-9)

		psPrefOrder := &PricingService{
			pricingData: map[string]*LiteLLMModelPricing{
				"gemini/gemini-helium": {
					InputCostPerToken:  2e-6,
					OutputCostPerToken: 10e-6,
				},
				"vertex_ai/gemini-helium": {
					InputCostPerToken:  9e-6,
					OutputCostPerToken: 20e-6,
				},
			},
		}
		bsPrefOrder := NewBillingService(&config.Config{}, psPrefOrder)

		cost, missing, err = bsPrefOrder.CalculateExactCostWithThinkingSuffixFallback("gemini-helium-medium", tokens, 1.0)
		require.NoError(t, err)
		require.False(t, missing)
		require.Equal(t, "gemini-helium-medium", cost.PricingSnapshot.BilledModel)
		require.Equal(t, "gemini/gemini-helium", cost.PricingSnapshot.ResolvedModel)
		require.InDelta(t, 0.007, cost.TotalCost, 1e-9)
	})

	t.Run("explicit alias blocks prefix fallback when dangling and wins when valid", func(t *testing.T) {
		// 1. Dangling alias on gemini-helium blocks gemini/gemini-helium.
		bsDanglingBase := NewBillingService(&config.Config{}, &PricingService{
			pricingData: map[string]*LiteLLMModelPricing{
				"gemini/gemini-helium": {
					InputCostPerToken:  2e-6,
					OutputCostPerToken: 10e-6,
				},
			},
			modelAliases: map[string]string{
				"gemini-helium": "nonexistent-target",
			},
		})
		cost, missing, err := bsDanglingBase.CalculateExactCostWithThinkingSuffixFallback("gemini-helium", tokens, 1.0)
		require.NoError(t, err)
		require.True(t, missing)
		require.Equal(t, 0.0, cost.TotalCost)

		cost, missing, err = bsDanglingBase.CalculateExactCostWithThinkingSuffixFallback("gemini-helium-medium", tokens, 1.0)
		require.NoError(t, err)
		require.True(t, missing)
		require.Equal(t, 0.0, cost.TotalCost)

		// 2. Dangling alias on requested model blocks prefix AND suffix fallback.
		bsDanglingReq := NewBillingService(&config.Config{}, &PricingService{
			pricingData: map[string]*LiteLLMModelPricing{
				"gemini/gemini-helium-medium": {
					InputCostPerToken:  2e-6,
					OutputCostPerToken: 10e-6,
				},
				"gemini-helium": {
					InputCostPerToken:  2e-6,
					OutputCostPerToken: 10e-6,
				},
			},
			modelAliases: map[string]string{
				"gemini-helium-medium": "nonexistent-target",
			},
		})
		cost, missing, err = bsDanglingReq.CalculateExactCostWithThinkingSuffixFallback("gemini-helium-medium", tokens, 1.0)
		require.NoError(t, err)
		require.True(t, missing)
		require.Equal(t, 0.0, cost.TotalCost)

		// 3. Valid alias on gemini-helium wins over gemini/gemini-helium.
		bsValidAlias := NewBillingService(&config.Config{}, &PricingService{
			pricingData: map[string]*LiteLLMModelPricing{
				"gemini/gemini-helium": {
					InputCostPerToken:  2e-6,
					OutputCostPerToken: 10e-6,
				},
				"other-priced-model": {
					InputCostPerToken:  6e-6,
					OutputCostPerToken: 12e-6,
				},
			},
			modelAliases: map[string]string{
				"gemini-helium": "other-priced-model",
			},
		})
		cost, missing, err = bsValidAlias.CalculateExactCostWithThinkingSuffixFallback("gemini-helium", tokens, 1.0)
		require.NoError(t, err)
		require.False(t, missing)
		require.Equal(t, "gemini-helium", cost.PricingSnapshot.BilledModel)
		require.Equal(t, "other-priced-model", cost.PricingSnapshot.ResolvedModel)
		// 1000*6e-6 + 500*12e-6 = 0.012
		require.InDelta(t, 0.012, cost.TotalCost, 1e-9)

		cost, missing, err = bsValidAlias.CalculateExactCostWithThinkingSuffixFallback("gemini-helium-medium", tokens, 1.0)
		require.NoError(t, err)
		require.False(t, missing)
		require.Equal(t, "gemini-helium-medium", cost.PricingSnapshot.BilledModel)
		require.Equal(t, "other-priced-model", cost.PricingSnapshot.ResolvedModel)
		require.InDelta(t, 0.012, cost.TotalCost, 1e-9)

		// 4. Dangling alias on provider-prefixed key (gemini/gemini-helium-medium)
		//    blocks both lower-priority prefix (vertex_ai/) and stripped base.
		bsDanglingPref := NewBillingService(&config.Config{}, &PricingService{
			pricingData: map[string]*LiteLLMModelPricing{
				"vertex_ai/gemini-helium-medium": {
					InputCostPerToken:  4e-6,
					OutputCostPerToken: 16e-6,
				},
				"gemini/gemini-helium": {
					InputCostPerToken:  2e-6,
					OutputCostPerToken: 10e-6,
				},
			},
			modelAliases: map[string]string{
				"gemini/gemini-helium-medium": "nonexistent-target",
			},
		})
		cost, missing, err = bsDanglingPref.CalculateExactCostWithThinkingSuffixFallback("gemini-helium-medium", tokens, 1.0)
		require.NoError(t, err)
		require.True(t, missing)
		require.Equal(t, 0.0, cost.TotalCost)

		// 5. Valid alias pointing to a prefixed key does not inherit target's override.
		bsAliasTargetIso := NewBillingService(&config.Config{}, &PricingService{
			pricingData: map[string]*LiteLLMModelPricing{
				"vertex_ai/gemini-helium": {
					InputCostPerToken:  4e-6,
					OutputCostPerToken: 16e-6,
				},
			},
			modelAliases: map[string]string{
				"gemini-helium": "vertex_ai/gemini-helium",
			},
			modelOverrides: map[string]ModelPriceOverride{
				"vertex_ai/gemini-helium": {Input: g3FloatPtr(99), Output: g3FloatPtr(99)},
			},
		})
		cost, missing, err = bsAliasTargetIso.CalculateExactCostWithThinkingSuffixFallback("gemini-helium", tokens, 1.0)
		require.NoError(t, err)
		require.False(t, missing)
		require.Equal(t, "gemini-helium", cost.PricingSnapshot.BilledModel)
		require.Equal(t, "vertex_ai/gemini-helium", cost.PricingSnapshot.ResolvedModel)
		require.Equal(t, "vertex_ai/gemini-helium", cost.PricingSnapshot.Alias)
		require.True(t, cost.PricingSnapshot.Override.Empty())
		// 1000*4e-6 + 500*16e-6 = 0.012 (target override must not leak)
		require.InDelta(t, 0.012, cost.TotalCost, 1e-9)
	})

	t.Run("complete gemini/ zero override beats vertex_ai/ dynamic price", func(t *testing.T) {
		bs := NewBillingService(&config.Config{}, &PricingService{
			pricingData: map[string]*LiteLLMModelPricing{
				"vertex_ai/gemini-helium": {
					InputCostPerToken:  4e-6,
					OutputCostPerToken: 16e-6,
				},
			},
			modelOverrides: map[string]ModelPriceOverride{
				"gemini/gemini-helium": {Input: g3FloatPtr(0), Output: g3FloatPtr(0)},
			},
		})
		cost, missing, err := bs.CalculateExactCostWithThinkingSuffixFallback("gemini-helium-medium", tokens, 1.0)
		require.NoError(t, err)
		require.False(t, missing)
		require.Equal(t, "gemini-helium-medium", cost.PricingSnapshot.BilledModel)
		require.Equal(t, "gemini/gemini-helium", cost.PricingSnapshot.ResolvedModel)
		require.NotNil(t, cost.PricingSnapshot.Override.Input)
		require.NotNil(t, cost.PricingSnapshot.Override.Output)
		require.Equal(t, 0.0, *cost.PricingSnapshot.Override.Input)
		require.Equal(t, 0.0, *cost.PricingSnapshot.Override.Output)
		require.Equal(t, 0.0, cost.TotalCost)
	})

	t.Run("split req and base overrides attribute ResolvedModel to bare base without prefix override", func(t *testing.T) {
		bs := NewBillingService(&config.Config{}, &PricingService{
			pricingData: map[string]*LiteLLMModelPricing{},
			modelOverrides: map[string]ModelPriceOverride{
				"gemini-helium-medium": {Input: g3FloatPtr(5)},
				"gemini-helium":        {Output: g3FloatPtr(8)},
			},
		})
		cost, missing, err := bs.CalculateExactCostWithThinkingSuffixFallback("gemini-helium-medium", tokens, 1.0)
		require.NoError(t, err)
		require.False(t, missing)
		require.Equal(t, "gemini-helium-medium", cost.PricingSnapshot.BilledModel)
		require.Equal(t, "gemini-helium", cost.PricingSnapshot.ResolvedModel)
		require.Equal(t, "override", cost.PricingSnapshot.Source)
		require.NotNil(t, cost.PricingSnapshot.Override.Input)
		require.NotNil(t, cost.PricingSnapshot.Override.Output)
		require.Equal(t, 5.0, *cost.PricingSnapshot.Override.Input)
		require.Equal(t, 8.0, *cost.PricingSnapshot.Override.Output)
		// 1000*5e-6 + 500*8e-6 = 0.009
		require.InDelta(t, 0.009, cost.TotalCost, 1e-9)
	})

	t.Run("snapshot override pointer mutation does not affect subsequent calls", func(t *testing.T) {
		bs := NewBillingService(&config.Config{}, &PricingService{
			pricingData: map[string]*LiteLLMModelPricing{
				"gemini/gemini-helium": {
					InputCostPerToken:  2e-6,
					OutputCostPerToken: 10e-6,
				},
			},
			modelOverrides: map[string]ModelPriceOverride{
				"gemini-helium": {Input: g3FloatPtr(3)},
			},
		})
		cost1, missing, err := bs.CalculateExactCostWithThinkingSuffixFallback("gemini-helium-medium", tokens, 1.0)
		require.NoError(t, err)
		require.False(t, missing)
		require.NotNil(t, cost1.PricingSnapshot.Override.Input)
		require.Equal(t, 3.0, *cost1.PricingSnapshot.Override.Input)
		*cost1.PricingSnapshot.Override.Input = 999.0

		cost2, missing, err := bs.CalculateExactCostWithThinkingSuffixFallback("gemini-helium-medium", tokens, 1.0)
		require.NoError(t, err)
		require.False(t, missing)
		require.NotNil(t, cost2.PricingSnapshot.Override.Input)
		require.Equal(t, 3.0, *cost2.PricingSnapshot.Override.Input)
		// 1000*3e-6 + 500*10e-6 = 0.008
		require.InDelta(t, 0.008, cost2.TotalCost, 1e-9)
	})
}

func TestAntigravityOAuthVersionGuardedGatewayMethods(t *testing.T) {
	setAGYSwitchesForG3Test(t, domain.AntigravitySwitches{
		PlatformEnabled:   true,
		SchedulingEnabled: true,
		GatewayEnabled:    true,
	})
	now := time.Now().UTC()
	acc := makeMarkedAGYAccount(1, []int64{10}, 100, "old-tok")
	acc.Credentials["last_refreshed_at"] = now.Format(time.RFC3339Nano) // within 60s gap
	repo := newG3AccountRepo(acc)
	tc := newAgyFakeTokenCache()
	var refreshCalls int32
	fakeClient := &agyFakeClient{
		clientID:   "cid",
		configured: true,
		refreshFn: func(ctx context.Context, rt, proxy string) (*antigravity.TokenResponse, error) {
			atomic.AddInt32(&refreshCalls, 1)
			return &antigravity.TokenResponse{AccessToken: "new-tok", RefreshToken: "rt-new", ExpiresIn: 3600}, nil
		},
	}
	oauthSvc := NewAntigravityOAuthService(repo, nil, nil, nil, tc, nil, nil, &config.Config{})
	oauthSvc.SetClientForTest(fakeClient)
	oauthSvc.nowFunc = func() time.Time { return now }

	// 1. Stale failedTokenVersion (< current 100) returns AlreadyRefreshed without calling upstream.
	res, err := oauthSvc.RefreshForGateway(context.Background(), 1, 50, true)
	require.NoError(t, err)
	require.Equal(t, AntigravityRefreshOutcomeAlreadyRefreshed, res.Outcome)
	require.Equal(t, int32(0), atomic.LoadInt32(&refreshCalls))

	// 2. force=true with matching version bypasses 60s gap and refreshes once.
	res, err = oauthSvc.RefreshForGateway(context.Background(), 1, 100, true)
	require.NoError(t, err)
	require.Equal(t, AntigravityRefreshOutcomeRefreshed, res.Outcome)
	require.Equal(t, int32(1), atomic.LoadInt32(&refreshCalls))
	newVer := res.ObservedVersion
	require.Greater(t, newVer, int64(100))

	// 3. MarkRateLimitedIfVersion ignores stale version and only extends cooldown.
	t1 := now.Add(5 * time.Minute)
	tShort := now.Add(1 * time.Minute)
	require.NoError(t, oauthSvc.MarkRateLimitedIfVersion(context.Background(), 1, 100, t1))
	got, _ := repo.GetByID(context.Background(), 1)
	require.Nil(t, got.RateLimitResetAt)

	require.NoError(t, oauthSvc.MarkRateLimitedIfVersion(context.Background(), 1, newVer, t1))
	repo.mu.Lock()
	commitsAfterExtend := repo.updateCommits
	repo.mu.Unlock()
	// S5: shorter cooldown must be a true no-op (no DB commit).
	require.NoError(t, oauthSvc.MarkRateLimitedIfVersion(context.Background(), 1, newVer, tShort))
	repo.mu.Lock()
	require.Equal(t, commitsAfterExtend, repo.updateCommits, "shorter rate limit must not write DB")
	repo.mu.Unlock()
	got, _ = repo.GetByID(context.Background(), 1)
	require.Equal(t, t1.Truncate(time.Second), got.RateLimitResetAt.Truncate(time.Second))

	// 4. MarkTOSViolationIfVersion never overwrites unexpired admin or G2 refresh reason.
	adminUntil := now.Add(time.Hour)
	_, err = repo.UpdateLocked(context.Background(), 1, func(a *Account) error {
		a.TempUnschedulableUntil = &adminUntil
		a.TempUnschedulableReason = AntigravityTempUnschedReasonPrefix + "network"
		return nil
	})
	require.NoError(t, err)
	require.NoError(t, oauthSvc.MarkTOSViolationIfVersion(context.Background(), 1, newVer, now.Add(2*time.Hour), "tos_violation"))
	got, _ = repo.GetByID(context.Background(), 1)
	require.Equal(t, AntigravityTempUnschedReasonPrefix+"network", got.TempUnschedulableReason)

	// S5: shorter same-prefix TOS cooldown must be a true no-op (no DB commit).
	tosLong := now.Add(3 * time.Hour)
	_, err = repo.UpdateLocked(context.Background(), 1, func(a *Account) error {
		a.TempUnschedulableUntil = &tosLong
		a.TempUnschedulableReason = AntigravityTOSViolationReasonPrefix + "tos_violation"
		return nil
	})
	require.NoError(t, err)
	repo.mu.Lock()
	commitsBeforeTOSNoop := repo.updateCommits
	repo.mu.Unlock()
	require.NoError(t, oauthSvc.MarkTOSViolationIfVersion(context.Background(), 1, newVer, now.Add(time.Hour), "tos_violation"))
	repo.mu.Lock()
	require.Equal(t, commitsBeforeTOSNoop, repo.updateCommits, "shorter TOS cooldown must not write DB")
	repo.mu.Unlock()
}

func TestAntigravityGatewayStreamPassthroughDrainAndBilling(t *testing.T) {
	setAGYSwitchesForG3Test(t, domain.AntigravitySwitches{
		PlatformEnabled:   true,
		SchedulingEnabled: true,
		GatewayEnabled:    true,
	})

	// Mock upstream returns gzip SSE and asserts allowlisted headers + no redirect following.
	var capturedHdr http.Header
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedHdr = r.Header.Clone()
		require.Equal(t, "/v1internal:streamGenerateContent", r.URL.Path)
		require.Equal(t, "alt=sse", r.URL.RawQuery)
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.Header().Set("Content-Encoding", "gzip")
		w.WriteHeader(http.StatusOK)
		gw := gzip.NewWriter(w)
		_, _ = gw.Write([]byte("data: {\"response\":{\"modelVersion\":\"gemini-2.5-pro-002\",\"candidates\":[{\"text\":\"hi\"}]}}\n\n"))
		_, _ = gw.Write([]byte("data: {\"response\":{\"usageMetadata\":{\"promptTokenCount\":100,\"cachedContentTokenCount\":20,\"candidatesTokenCount\":10,\"thoughtsTokenCount\":5}}}\n\n"))
		_, _ = gw.Write([]byte("data: [DONE]\n\n"))
		_ = gw.Close()
	}))
	defer upstream.Close()

	acc := makeMarkedAGYAccount(1, []int64{10}, 1, "secret-upstream-tok")
	acctRepo := newG3AccountRepo(acc)
	cache := newG3SchedulerCache()
	snapCfg := &config.Config{Gateway: config.GatewayConfig{Scheduling: config.GatewaySchedulingConfig{DbFallbackEnabled: true}}}
	snap := NewSchedulerSnapshotService(cache, nil, acctRepo, &g3GroupRepo{}, snapCfg)
	usageLogs := &g3UsageLogRepo{}
	billingRepo := &g3UsageBillingRepo{}
	sticky := newG3StickyStore()
	ps := &PricingService{
		pricingData: map[string]*LiteLLMModelPricing{
			"gemini-2.5-pro": {InputCostPerToken: 2e-6, OutputCostPerToken: 10e-6, CacheReadInputTokenCost: 0.5e-6},
		},
	}
	bs := NewBillingService(&config.Config{}, ps)

	svc := NewAntigravityGatewayService(acctRepo, nil, nil, usageLogs, billingRepo, nil, nil, nil, snap, nil, bs, &BillingCacheService{}, &DeferredService{}, nil, sticky, &APIKeyService{}, &config.Config{})
	svc.SetCloudCodeBaseURLForTest(upstream.URL)

	// Simulate downstream write failure after first chunk -> bounded drain still captures final usage!
	w := newG3ResponseWriter()
	w.writeErr = errors.New("broken pipe")
	w.failAfterN = 0

	slotReleased := false
	gid := int64(10)
	err := svc.HandleStreamGenerateContent(context.Background(), &AntigravityStreamRequest{
		APIKey:           &APIKey{ID: 7, Quota: 10, GroupID: &gid, Group: &Group{ID: gid, Platform: PlatformAntigravity, RateMultiplier: 1.5, Hydrated: true}},
		User:             &User{ID: 9},
		GroupID:          gid,
		RawBody:          []byte(`{"model":"gemini-2.5-pro"}`),
		DecodedBodyBytes: 26,
		ContentEncoding:  "identity",
		ContentType:      "application/json",
		UserAgent:        "custom-agy/1.0",
		AccountTrack:     "trk-1",
		RequestedModel:   "gemini-2.5-pro",
		SessionKey:       "sess-1",
		RequestID:        "client:req-123",
		PayloadHash:      ComputePayloadHash([]byte(`{"model":"gemini-2.5-pro"}`)),
		RequestDeadline:  time.Now().UTC().Add(time.Minute),
		Writer:           w,
		ReleaseUserSlot:  func() { slotReleased = true },
	})
	require.NoError(t, err)
	require.True(t, slotReleased)

	// Plaintext SSE headers set, no Content-Encoding / Connection: keep-alive leaked.
	require.Equal(t, "text/event-stream", w.Header().Get("Content-Type"))
	require.Empty(t, w.Header().Get("Content-Encoding"))
	require.Empty(t, w.Header().Get("Connection"))

	// Request header allowlist + default account-pinned identity normalization enforced.
	require.Equal(t, "Bearer secret-upstream-tok", capturedHdr.Get("Authorization"))
	require.Equal(t, antigravity.BuildNormalizedUserAgent(antigravity.DefaultClientVersion, antigravity.DefaultClientCL, "", acc.ID), capturedHdr.Get("User-Agent"))
	require.Equal(t, antigravity.DefaultAccountTrack, capturedHdr.Get("X-Aicode-Account-Track"))

	// Disabling normalization restores inbound User-Agent / X-Aicode-Account-Track passthrough.
	domain.SetAntigravityClientIdentity(domain.AntigravityClientIdentity{
		NormalizeEnabled: false,
		ClientVersion:    antigravity.DefaultClientVersion,
		ClientCL:         antigravity.DefaultClientCL,
	})
	t.Cleanup(func() {
		domain.SetAntigravityClientIdentity(domain.DefaultAntigravityClientIdentity())
	})
	wPass := newG3ResponseWriter()
	err = svc.HandleStreamGenerateContent(context.Background(), &AntigravityStreamRequest{
		APIKey:           &APIKey{ID: 7, Quota: 10, GroupID: &gid, Group: &Group{ID: gid, Platform: PlatformAntigravity, RateMultiplier: 1.5, Hydrated: true}},
		User:             &User{ID: 9},
		GroupID:          gid,
		RawBody:          []byte(`{"model":"gemini-2.5-pro"}`),
		DecodedBodyBytes: 26,
		ContentEncoding:  "identity",
		ContentType:      "application/json",
		UserAgent:        "custom-agy/1.0",
		AccountTrack:     "trk-1",
		RequestedModel:   "gemini-2.5-pro",
		SessionKey:       "sess-1",
		RequestID:        "client:req-123-pass",
		PayloadHash:      ComputePayloadHash([]byte(`{"model":"gemini-2.5-pro"}`)),
		RequestDeadline:  time.Now().UTC().Add(time.Minute),
		Writer:           wPass,
	})
	require.NoError(t, err)
	require.Equal(t, "custom-agy/1.0", capturedHdr.Get("User-Agent"))
	require.Equal(t, "trk-1", capturedHdr.Get("X-Aicode-Account-Track"))

	// Sticky promoted on commit.
	require.Equal(t, 1, sticky.confCalls)

	// S6: exact financial assertions on usage log & billing command.
	// 80 input * 2e-6 = 0.000160
	// 15 output * 10e-6 = 0.000150
	// 20 cache_read * 0.5e-6 = 0.000010
	// TotalCost = 0.000320, RateMultiplier = 1.5 => ActualCost = 0.000480
	expectedPayloadHash := ComputePayloadHash([]byte(`{"model":"gemini-2.5-pro"}`))
	require.Len(t, billingRepo.commands, 2)
	require.Equal(t, expectedPayloadHash, billingRepo.commands[0].RequestPayloadHash)
	require.InDelta(t, 0.000480, billingRepo.commands[0].BalanceCost, 1e-10)
	require.InDelta(t, 0.000480, billingRepo.commands[0].APIKeyQuotaCost, 1e-10)

	require.Len(t, usageLogs.logs, 2)
	ul := usageLogs.logs[0]
	require.Equal(t, "client:req-123", ul.RequestID)
	require.Equal(t, 80, ul.InputTokens)     // 100 - 20
	require.Equal(t, 15, ul.OutputTokens)    // 10 + 5
	require.Equal(t, 20, ul.CacheReadTokens) // 20
	require.InDelta(t, 0.000320, ul.TotalCost, 1e-10)
	require.InDelta(t, 0.000480, ul.ActualCost, 1e-10)
	require.InDelta(t, 1.5, ul.RateMultiplier, 1e-10)
	require.NotNil(t, ul.ModelRateMultiplier)
	require.InDelta(t, 1.0, *ul.ModelRateMultiplier, 1e-10)
	require.NotNil(t, ul.UserPaygDiscountMultiplier)
	require.InDelta(t, 1.0, *ul.UserPaygDiscountMultiplier, 1e-10)
	require.NotNil(t, ul.AccountRateMultiplier)
	require.InDelta(t, 1.0, *ul.AccountRateMultiplier, 1e-10)
	require.Equal(t, AntigravityEndpointStreamGenerateContent, *ul.InboundEndpoint)
	require.Equal(t, AntigravityUpstreamStreamGenerateContent, *ul.UpstreamEndpoint)
	require.NotNil(t, ul.UpstreamModel)
	require.Equal(t, "gemini-2.5-pro-002", *ul.UpstreamModel)

	// V2-B02: Standard mode billing failure writes NO ordinary usage_logs.
	billingRepo.applyErr = errors.New("db down")
	usageLogs.logs = nil
	err = svc.HandleStreamGenerateContent(context.Background(), &AntigravityStreamRequest{
		APIKey:          &APIKey{ID: 7, GroupID: &gid, Group: &Group{ID: gid, Platform: PlatformAntigravity, RateMultiplier: 1.0, Hydrated: true}},
		User:            &User{ID: 9},
		GroupID:         gid,
		RawBody:         []byte(`{"model":"gemini-2.5-pro"}`),
		RequestedModel:  "gemini-2.5-pro",
		RequestID:       "client:req-fail",
		RequestDeadline: time.Now().UTC().Add(time.Minute),
		Writer:          newG3ResponseWriter(),
	})
	require.NoError(t, err)
	require.Empty(t, usageLogs.logs, "billing failure must not write ordinary usage_logs")
}

func TestAntigravityGatewayFailover401_429_TOS_AndProxyFailClosed(t *testing.T) {
	setAGYSwitchesForG3Test(t, domain.AntigravitySwitches{
		PlatformEnabled:   true,
		SchedulingEnabled: true,
		GatewayEnabled:    true,
	})

	// Account 1: 429; Account 2: 403 TOS_VIOLATION; Account 3: 401 -> refresh -> 200.
	var acc3Calls int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("Authorization") {
		case "Bearer tok-1":
			w.Header().Set("Retry-After", "90")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"message":"rate limited"}}`))
		case "Bearer tok-2":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"message":"blocked","details":[{"reason":"TOS_VIOLATION"}]}}`))
		case "Bearer tok-3":
			atomic.AddInt32(&acc3Calls, 1)
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"message":"expired"}}`))
		case "Bearer tok-3-refreshed":
			atomic.AddInt32(&acc3Calls, 1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			w.WriteHeader(http.StatusBadGateway)
		}
	}))
	defer upstream.Close()

	acc1 := makeMarkedAGYAccount(1, []int64{10}, 1, "tok-1")
	acc2 := makeMarkedAGYAccount(2, []int64{10}, 1, "tok-2")
	acc3 := makeMarkedAGYAccount(3, []int64{10}, 1, "tok-3")
	// Account 4 has a missing proxy -> must fail-closed (never dial direct).
	badProxyID := int64(999)
	acc4 := makeMarkedAGYAccount(4, []int64{10}, 1, "tok-4")
	acc4.ProxyID = &badProxyID

	acctRepo := newG3AccountRepo(acc1, acc2, acc3)
	tc := newAgyFakeTokenCache()
	fakeClient := &agyFakeClient{
		clientID:   "cid",
		configured: true,
		refreshFn: func(ctx context.Context, rt, proxy string) (*antigravity.TokenResponse, error) {
			return &antigravity.TokenResponse{AccessToken: "tok-3-refreshed", RefreshToken: rt, ExpiresIn: 3600}, nil
		},
	}
	oauthSvc := NewAntigravityOAuthService(acctRepo, nil, &g3ProxyRepo{}, nil, tc, nil, nil, &config.Config{})
	oauthSvc.SetClientForTest(fakeClient)

	snap := NewSchedulerSnapshotService(newG3SchedulerCache(), nil, acctRepo, &g3GroupRepo{}, &config.Config{Gateway: config.GatewayConfig{Scheduling: config.GatewaySchedulingConfig{DbFallbackEnabled: true}}})
	usageLogs := &g3UsageLogRepo{}
	svc := NewAntigravityGatewayService(acctRepo, nil, &g3ProxyRepo{}, usageLogs, nil, nil, nil, nil, snap, nil, nil, nil, nil, oauthSvc, newG3StickyStore(), nil, &config.Config{})
	svc.SetCloudCodeBaseURLForTest(upstream.URL)

	// Verify proxy fail-closed directly.
	_, _, err := svc.verifyAuthoritativeAccountForMode(context.Background(), 4, 10, false, false)
	require.Error(t, err)
	acctRepo.mu.Lock()
	acctRepo.accounts[4] = acc4
	acctRepo.mu.Unlock()
	_, _, err = svc.verifyAuthoritativeAccountForMode(context.Background(), 4, 10, false, false)
	require.ErrorIs(t, err, ErrAccountProxyRequired)

	// Run control RPC across accounts 1, 2, 3 (deterministic single-account checks).
	for _, tcCase := range []struct {
		name  string
		accID int64
	}{
		{"429", 1}, {"tos", 2}, {"401_refresh", 3},
	} {
		t.Run(tcCase.name, func(t *testing.T) {
			singleRepo := newG3AccountRepo(acctRepo.accounts[tcCase.accID])
			singleOAuth := NewAntigravityOAuthService(singleRepo, nil, &g3ProxyRepo{}, nil, newAgyFakeTokenCache(), nil, nil, &config.Config{})
			singleOAuth.SetClientForTest(fakeClient)
			singleSvc := NewAntigravityGatewayService(singleRepo, nil, &g3ProxyRepo{}, usageLogs, nil, nil, nil, nil,
				NewSchedulerSnapshotService(newG3SchedulerCache(), nil, singleRepo, &g3GroupRepo{}, &config.Config{Gateway: config.GatewayConfig{Scheduling: config.GatewaySchedulingConfig{DbFallbackEnabled: true}}}),
				nil, nil, nil, nil, singleOAuth, newG3StickyStore(), nil, &config.Config{})
			singleSvc.SetCloudCodeBaseURLForTest(upstream.URL)

			resp, rErr := singleSvc.HandleControlRPC(context.Background(), &AntigravityControlRequest{
				InboundEndpoint: AntigravityEndpointLoadCodeAssist,
				UpstreamPath:    AntigravityUpstreamLoadCodeAssist,
				APIKey:          &APIKey{ID: 1},
				GroupID:         10,
				RawBody:         []byte(`{}`),
				RequestDeadline: time.Now().UTC().Add(time.Minute),
			})
			switch tcCase.name {
			case "429":
				require.Error(t, rErr)
				a, _ := singleRepo.GetByID(context.Background(), 1)
				require.NotNil(t, a.RateLimitResetAt)
			case "tos":
				require.Error(t, rErr)
				a, _ := singleRepo.GetByID(context.Background(), 2)
				require.NotNil(t, a.TempUnschedulableUntil)
				require.Contains(t, a.TempUnschedulableReason, AntigravityTOSViolationReasonPrefix)
			case "401_refresh":
				require.NoError(t, rErr)
				require.Equal(t, http.StatusOK, resp.StatusCode)
				require.Equal(t, `{"ok":true}`, string(resp.Body))
			}
		})
	}
	// Control plane never writes usage_logs (I19).
	require.Empty(t, usageLogs.logs)
}

func TestAntigravityGatewaySimpleModeStaysSameGroupAnd3xxForbidden(t *testing.T) {
	setAGYSwitchesForG3Test(t, domain.AntigravitySwitches{
		PlatformEnabled:   true,
		SchedulingEnabled: true,
		GatewayEnabled:    true,
	})
	otherGroupAcc := makeMarkedAGYAccount(1, []int64{99}, 1, "tok-other")
	acctRepo := newG3AccountRepo(otherGroupAcc)
	snap := NewSchedulerSnapshotService(newG3SchedulerCache(), nil, acctRepo, &g3GroupRepo{}, &config.Config{RunMode: config.RunModeSimple, Gateway: config.GatewayConfig{Scheduling: config.GatewaySchedulingConfig{DbFallbackEnabled: true}}})
	svc := NewAntigravityGatewayService(acctRepo, nil, nil, nil, nil, nil, nil, nil, snap, nil, nil, nil, nil, nil, nil, nil, &config.Config{RunMode: config.RunModeSimple})

	// Simple mode MUST NOT pick account belonging to group 99 for group 10 request (I07).
	cands, err := svc.listEligibleCandidates(context.Background(), 10, nil)
	require.NoError(t, err)
	require.Empty(t, cands)

	// Redirects are forbidden (I08).
	require.ErrorIs(t, antigravityForbidRedirects(nil, nil), http.ErrUseLastResponse)

	// Deadline bound to actual slot TTL (V2-B04).
	now := time.Now().UTC()
	dl, ok := ComputeAntigravityRequestDeadline(now, &config.Config{Gateway: config.GatewayConfig{ConcurrencySlotTTLMinutes: 10}})
	require.True(t, ok)
	require.Equal(t, 8*time.Minute, dl.Sub(now))

	dl, ok = ComputeAntigravityRequestDeadline(now, &config.Config{Gateway: config.GatewayConfig{ConcurrencySlotTTLMinutes: 30}})
	require.True(t, ok)
	require.Equal(t, 20*time.Minute, dl.Sub(now))

	// Control response > 4 MiB fails with 502.
	bigSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.Copy(w, bytes.NewReader(bytes.Repeat([]byte("a"), int(antigravity.MaxControlDecodedBodyBytes)+10)))
	}))
	defer bigSrv.Close()

	sameGroupAcc := makeMarkedAGYAccount(2, []int64{10}, 1, "tok-2")
	repo2 := newG3AccountRepo(sameGroupAcc)
	svc2 := NewAntigravityGatewayService(repo2, nil, nil, nil, nil, nil, nil, nil,
		NewSchedulerSnapshotService(newG3SchedulerCache(), nil, repo2, &g3GroupRepo{}, &config.Config{Gateway: config.GatewayConfig{Scheduling: config.GatewaySchedulingConfig{DbFallbackEnabled: true}}}),
		nil, nil, nil, nil, nil, nil, nil, &config.Config{})
	svc2.SetCloudCodeBaseURLForTest(bigSrv.URL)
	_, err = svc2.HandleControlRPC(context.Background(), &AntigravityControlRequest{
		InboundEndpoint: AntigravityEndpointFetchAvailableModels,
		UpstreamPath:    AntigravityUpstreamFetchAvailableModels,
		APIKey:          &APIKey{ID: 1},
		GroupID:         10,
		RawBody:         []byte(`{}`),
		RequestDeadline: time.Now().UTC().Add(time.Minute),
	})
	var gwErr *AntigravityGatewayError
	require.ErrorAs(t, err, &gwErr)
	require.Equal(t, http.StatusBadGateway, gwErr.Status)
}

func g3FloatPtr(v float64) *float64 { return &v }

func TestAntigravityB1FixedTransportReuse(t *testing.T) {
	svc := NewAntigravityGatewayService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, &config.Config{})
	c1, err := svc.newUpstreamHTTPClient("", AntigravityControlTimeout)
	require.NoError(t, err)
	c2, err := svc.newUpstreamHTTPClient("", AntigravityControlTimeout)
	require.NoError(t, err)
	require.Same(t, c1.Transport, c2.Transport, "fixed ResponseHeaderTimeout must reuse shared Transport")
	require.NotSame(t, c1, c2, "each call must return an independent http.Client wrapper")
	require.ErrorIs(t, c1.CheckRedirect(nil, nil), http.ErrUseLastResponse)
}

func TestAntigravityB2DrainInterruptsBlockedAndSlowUpstream(t *testing.T) {
	setAGYSwitchesForG3Test(t, domain.AntigravitySwitches{
		PlatformEnabled:   true,
		SchedulingEnabled: true,
		GatewayEnabled:    true,
	})

	// Case 1: Upstream blocks silently after first chunk -> client disconnects -> drainIdleTimeout fires promptly.
	blockCh := make(chan struct{})
	silentSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: {\"response\":{\"usageMetadata\":{\"promptTokenCount\":10,\"candidatesTokenCount\":5}}}\n\n"))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		select {
		case <-blockCh:
		case <-r.Context().Done():
		}
	}))
	defer silentSrv.Close()
	defer close(blockCh)

	acc := makeMarkedAGYAccount(1, []int64{10}, 1, "tok")
	repo := newG3AccountRepo(acc)
	usageLogs := &g3UsageLogRepo{}
	billingRepo := &g3UsageBillingRepo{}
	ps := &PricingService{pricingData: map[string]*LiteLLMModelPricing{"gemini-2.5-pro": {InputCostPerToken: 1e-6, OutputCostPerToken: 1e-6}}}
	bs := NewBillingService(&config.Config{}, ps)

	svc := NewAntigravityGatewayService(repo, nil, nil, usageLogs, billingRepo, nil, nil, nil,
		NewSchedulerSnapshotService(newG3SchedulerCache(), nil, repo, &g3GroupRepo{}, &config.Config{Gateway: config.GatewayConfig{Scheduling: config.GatewaySchedulingConfig{DbFallbackEnabled: true}}}),
		nil, bs, &BillingCacheService{}, &DeferredService{}, nil, newG3StickyStore(), nil, &config.Config{})
	svc.SetCloudCodeBaseURLForTest(silentSrv.URL)
	svc.streamIdleTimeout = 5 * time.Second
	svc.drainIdleTimeout = 80 * time.Millisecond
	svc.drainMaxDuration = 2 * time.Second

	reqCtx, cancelReq := context.WithCancel(context.Background())
	slotReleased := atomic.Bool{}
	gid := int64(10)
	go func() {
		time.Sleep(40 * time.Millisecond)
		cancelReq()
	}()
	start := time.Now()
	err := svc.HandleStreamGenerateContent(reqCtx, &AntigravityStreamRequest{
		APIKey:          &APIKey{ID: 1, GroupID: &gid, Group: &Group{ID: gid, Platform: PlatformAntigravity, RateMultiplier: 1.0, Hydrated: true}},
		User:            &User{ID: 1},
		GroupID:         gid,
		RawBody:         []byte(`{"model":"gemini-2.5-pro"}`),
		RequestedModel:  "gemini-2.5-pro",
		RequestID:       "req-b2-idle",
		RequestDeadline: time.Now().UTC().Add(5 * time.Second),
		Writer:          newG3ResponseWriter(),
		ReleaseUserSlot: func() { slotReleased.Store(true) },
	})
	elapsed := time.Since(start)
	require.NoError(t, err)
	require.True(t, slotReleased.Load())
	require.Less(t, elapsed, time.Second, "blocked Read must be interrupted by drainIdleTimeout, not wait 5s streamIdleTimeout")
	require.Len(t, usageLogs.logs, 1)

	// Case 2: Upstream continuously slow-drips SSE chunks -> client disconnects -> drainMaxDuration interrupts cleanly.
	slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		f, _ := w.(http.Flusher)
		for i := 0; i < 100; i++ {
			select {
			case <-r.Context().Done():
				return
			default:
			}
			_, _ = w.Write([]byte("data: {\"response\":{\"usageMetadata\":{\"promptTokenCount\":20,\"candidatesTokenCount\":8}}}\n\n"))
			if f != nil {
				f.Flush()
			}
			time.Sleep(25 * time.Millisecond)
		}
	}))
	defer slowSrv.Close()

	svc.SetCloudCodeBaseURLForTest(slowSrv.URL)
	svc.drainIdleTimeout = 500 * time.Millisecond
	svc.drainMaxDuration = 120 * time.Millisecond
	usageLogs.logs = nil

	reqCtx2, cancelReq2 := context.WithCancel(context.Background())
	slotReleased2 := atomic.Bool{}
	go func() {
		time.Sleep(35 * time.Millisecond)
		cancelReq2()
	}()
	start2 := time.Now()
	err = svc.HandleStreamGenerateContent(reqCtx2, &AntigravityStreamRequest{
		APIKey:          &APIKey{ID: 1, GroupID: &gid, Group: &Group{ID: gid, Platform: PlatformAntigravity, RateMultiplier: 1.0, Hydrated: true}},
		User:            &User{ID: 1},
		GroupID:         gid,
		RawBody:         []byte(`{"model":"gemini-2.5-pro"}`),
		RequestedModel:  "gemini-2.5-pro",
		RequestID:       "req-b2-total",
		RequestDeadline: time.Now().UTC().Add(5 * time.Second),
		Writer:          newG3ResponseWriter(),
		ReleaseUserSlot: func() { slotReleased2.Store(true) },
	})
	elapsed2 := time.Since(start2)
	require.NoError(t, err)
	require.True(t, slotReleased2.Load())
	require.Less(t, elapsed2, time.Second, "slow-dripping upstream must be interrupted by drainMaxDuration")
	require.Len(t, usageLogs.logs, 1)
	require.Equal(t, 20, usageLogs.logs[0].InputTokens)
}

func TestAntigravityB3DeadlineAndS1S2Hardening(t *testing.T) {
	setAGYSwitchesForG3Test(t, domain.AntigravitySwitches{
		PlatformEnabled:   true,
		SchedulingEnabled: true,
		GatewayEnabled:    true,
	})

	// B3: Slow upstream is aborted accurately by tight RequestDeadline.
	slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(3 * time.Second):
		case <-r.Context().Done():
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer slowSrv.Close()

	acc := makeMarkedAGYAccount(1, []int64{10}, 1, "tok-1")
	repo := newG3AccountRepo(acc)
	svc := NewAntigravityGatewayService(repo, nil, nil, &g3UsageLogRepo{}, nil, nil, nil, nil,
		NewSchedulerSnapshotService(newG3SchedulerCache(), nil, repo, &g3GroupRepo{}, &config.Config{Gateway: config.GatewayConfig{Scheduling: config.GatewaySchedulingConfig{DbFallbackEnabled: true}}}),
		nil, nil, nil, nil, nil, newG3StickyStore(), nil, &config.Config{})
	svc.SetCloudCodeBaseURLForTest(slowSrv.URL)

	start := time.Now()
	_, err := svc.HandleControlRPC(context.Background(), &AntigravityControlRequest{
		InboundEndpoint: AntigravityEndpointLoadCodeAssist,
		UpstreamPath:    AntigravityUpstreamLoadCodeAssist,
		APIKey:          &APIKey{ID: 1},
		GroupID:         10,
		RawBody:         []byte(`{}`),
		RequestDeadline: time.Now().UTC().Add(150 * time.Millisecond),
	})
	require.Error(t, err)
	require.Less(t, time.Since(start), time.Second, "control RPC must abort at RequestDeadline")

	// S2: Permanent refresh error (revoked) never falls back to old non-expired access token.
	expSoon := makeMarkedAGYAccount(2, []int64{10}, 1, "old-unexpired-tok")
	expSoon.Credentials["expires_at"] = time.Now().UTC().Add(2 * time.Minute).Format(time.RFC3339)
	expSoon.Credentials["last_refreshed_at"] = time.Now().UTC().Add(-5 * time.Minute).Format(time.RFC3339)
	s2Repo := newG3AccountRepo(expSoon)
	s2OAuth := NewAntigravityOAuthService(s2Repo, nil, nil, nil, newAgyFakeTokenCache(), nil, nil, &config.Config{})
	s2OAuth.SetClientForTest(&agyFakeClient{
		clientID:   "cid",
		configured: true,
		refreshFn: func(context.Context, string, string) (*antigravity.TokenResponse, error) {
			return nil, &antigravity.OAuthError{Kind: antigravity.ErrKindAccountAuthRevoked, SafeMessage: "revoked"}
		},
	})
	svc2 := NewAntigravityGatewayService(s2Repo, nil, nil, nil, nil, nil, nil, nil,
		NewSchedulerSnapshotService(newG3SchedulerCache(), nil, s2Repo, &g3GroupRepo{}, &config.Config{}),
		nil, nil, nil, nil, s2OAuth, nil, nil, &config.Config{})
	_, _, pr := svc2.maybePreRefreshForMode(context.Background(), expSoon, "", 10, time.Now().UTC().Add(time.Minute), false)
	require.Equal(t, preRefreshSkipCandidate, pr, "revoked refresh must never fall back to old token")

	// S1: Confirmed sticky account rejected by authoritative DB validation migrates to B.
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer okSrv.Close()

	accA := makeMarkedAGYAccount(1, []int64{10}, 1, "tok-a")
	accB := makeMarkedAGYAccount(2, []int64{10}, 1, "tok-b")
	snapCache := newG3SchedulerCache()
	gid := int64(10)
	_ = snapCache.SetSnapshot(context.Background(), SchedulerBucket{GroupID: gid, Platform: PlatformAntigravity, Mode: SchedulerModeForced}, []Account{*accA, *accB})
	// Disable accA in DB (stale snapshot still lists it).
	accADisabled := cloneG3Account(accA)
	accADisabled.Status = StatusDisabled
	s1Repo := newG3AccountRepo(accADisabled, accB)
	sticky := newG3StickyStore()
	sticky.confirmed["sess-mig"] = formatTestVal(1, "old-owner")

	svc3 := NewAntigravityGatewayService(s1Repo, nil, nil, &g3UsageLogRepo{}, nil, nil, nil, nil,
		NewSchedulerSnapshotService(snapCache, nil, s1Repo, &g3GroupRepo{}, &config.Config{Gateway: config.GatewayConfig{Scheduling: config.GatewaySchedulingConfig{DbFallbackEnabled: true}}}),
		nil, nil, nil, nil, nil, sticky, nil, &config.Config{})
	svc3.SetCloudCodeBaseURLForTest(okSrv.URL)

	err = svc3.HandleStreamGenerateContent(context.Background(), &AntigravityStreamRequest{
		APIKey:          &APIKey{ID: 1, GroupID: &gid, Group: &Group{ID: gid, Platform: PlatformAntigravity, RateMultiplier: 1.0, Hydrated: true}},
		User:            &User{ID: 1},
		GroupID:         gid,
		RawBody:         []byte(`{"model":"gemini-2.5-pro"}`),
		RequestedModel:  "gemini-2.5-pro",
		SessionKey:      "sess-mig",
		RequestID:       "req-s1",
		RequestDeadline: time.Now().UTC().Add(time.Minute),
		Writer:          newG3ResponseWriter(),
	})
	require.NoError(t, err)
	require.Contains(t, sticky.confirmed["sess-mig"], "2:", "confirmed sticky must migrate from stale account 1 to healthy account 2")
}

type g3SlowAffinityStickyStore struct {
	*g3StickyStore
	errOut error
}

func (s *g3SlowAffinityStickyStore) SetControlAffinity(ctx context.Context, _, _, _ int64, _ time.Duration) error {
	<-ctx.Done()
	s.errOut = ctx.Err()
	return ctx.Err()
}

func TestAntigravityB2HandoffGapAndB3AffinityBudget(t *testing.T) {
	setAGYSwitchesForG3Test(t, domain.AntigravitySwitches{
		PlatformEnabled:   true,
		SchedulingEnabled: true,
		GatewayEnabled:    true,
	})

	// B2 closing: client disconnects during Flush/onCommit right after 200 headers arrive;
	// drain timers are already active (zero gap) and interrupt a silent body promptly.
	blockCh := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		select {
		case <-blockCh:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(blockCh)

	acc := makeMarkedAGYAccount(1, []int64{10}, 1, "tok")
	repo := newG3AccountRepo(acc)
	svc := NewAntigravityGatewayService(repo, nil, nil, &g3UsageLogRepo{}, nil, nil, nil, nil,
		NewSchedulerSnapshotService(newG3SchedulerCache(), nil, repo, &g3GroupRepo{}, &config.Config{Gateway: config.GatewayConfig{Scheduling: config.GatewaySchedulingConfig{DbFallbackEnabled: true}}}),
		nil, nil, nil, nil, nil, newG3StickyStore(), nil, &config.Config{})
	svc.SetCloudCodeBaseURLForTest(srv.URL)
	svc.streamIdleTimeout = 5 * time.Second
	svc.drainIdleTimeout = 80 * time.Millisecond
	svc.drainMaxDuration = 200 * time.Millisecond

	reqCtx, cancelReq := context.WithCancel(context.Background())
	gid := int64(10)
	start := time.Now()
	err := svc.HandleStreamGenerateContent(reqCtx, &AntigravityStreamRequest{
		APIKey:          &APIKey{ID: 1, GroupID: &gid, Group: &Group{ID: gid, Platform: PlatformAntigravity, RateMultiplier: 1.0, Hydrated: true}},
		User:            &User{ID: 1},
		GroupID:         gid,
		RawBody:         []byte(`{"model":"gemini-2.5-pro"}`),
		RequestedModel:  "gemini-2.5-pro",
		RequestID:       "req-b2-handoff",
		RequestDeadline: time.Now().UTC().Add(5 * time.Second),
		Writer:          newG3ResponseWriter(),
		Flush:           cancelReq, // simulate client disconnect right during Flush
	})
	require.NoError(t, err)
	require.Less(t, time.Since(start), time.Second, "disconnect during Flush must trigger drain timer immediately")

	// B3 closing: slow SetControlAffinity must be canceled by budgetCtx instead of adding 3s past budget.
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(60 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer okSrv.Close()

	slowSticky := &g3SlowAffinityStickyStore{g3StickyStore: newG3StickyStore()}
	svc2 := NewAntigravityGatewayService(repo, nil, nil, &g3UsageLogRepo{}, nil, nil, nil, nil,
		NewSchedulerSnapshotService(newG3SchedulerCache(), nil, repo, &g3GroupRepo{}, &config.Config{Gateway: config.GatewayConfig{Scheduling: config.GatewaySchedulingConfig{DbFallbackEnabled: true}}}),
		nil, nil, nil, nil, nil, slowSticky, nil, &config.Config{})
	svc2.SetCloudCodeBaseURLForTest(okSrv.URL)

	start2 := time.Now()
	resp, err := svc2.HandleControlRPC(context.Background(), &AntigravityControlRequest{
		InboundEndpoint: AntigravityEndpointLoadCodeAssist,
		UpstreamPath:    AntigravityUpstreamLoadCodeAssist,
		APIKey:          &APIKey{ID: 1},
		GroupID:         10,
		RawBody:         []byte(`{}`),
		RequestDeadline: time.Now().UTC().Add(180 * time.Millisecond),
	})
	elapsed2 := time.Since(start2)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.ErrorIs(t, slowSticky.errOut, context.DeadlineExceeded)
	require.Less(t, elapsed2, time.Second, "slow SetControlAffinity must be clamped by budgetCtx")
}

func TestAntigravityExtractReasoningEffort(t *testing.T) {
	cases := []struct {
		name           string
		thinkingLevel  string
		requestedModel string
		want           string
		wantNil        bool
	}{
		{"body thinkingLevel overrides model suffix", "HIGH", "gemini-helium-medium", "high", false},
		{"protobuf enum THINKING_LEVEL_MEDIUM", "THINKING_LEVEL_MEDIUM", "gemini-4-neon-high", "medium", false},
		{"protobuf enum THINKING_LEVEL_HIGH", "THINKING_LEVEL_HIGH", "gemini-3.5-flash-lite", "high", false},
		{"protobuf enum THINKING_LEVEL_UNSPECIFIED falls back to model", "THINKING_LEVEL_UNSPECIFIED", "gemini-4-neon-high", "high", false},
		{"protobuf enum THINKING_LEVEL_UNSPECIFIED without suffix is nil", "THINKING_LEVEL_UNSPECIFIED", "gemini-3.5-flash-lite", "", true},
		{"unspecified falls back to model", "UNSPECIFIED", "claude-sonnet-5-5-low", "low", false},
		{"extra_high normalizes to xhigh", "EXTRA_HIGH", "gemini-3.5-flash-lite", "xhigh", false},
		{"x-high normalizes to xhigh", "x-high", "gemini-3.5-flash-lite", "xhigh", false},
		{"minimal level", "MINIMAL", "gemini-3.5-flash-lite", "minimal", false},
		{"none level", "none", "gemini-4-neon-high", "none", false},
		{"max level", "MAX", "gemini-3.5-flash-lite", "max", false},
		{"custom non-empty level truncated to 20", "custom_thinking_tier_extra_value", "gemini-4-neon-high", "custom_thinking_tier", false},
		{"multibyte utf8 custom level truncated on rune boundary", "思考强度自定义一二三", "gemini-4-neon-high", "思考强度自定", false},
		{"mixed-case prefix Thinking-Level-High", "Thinking-Level-High", "gemini-3.5-flash-lite", "high", false},
		{"space prefix thinking level xhigh", "thinking level xhigh", "gemini-3.5-flash-lite", "xhigh", false},
		{"prefix only falls back to model suffix", "thinking_level_", "gemini-helium-medium", "medium", false},
		{"prefix only without model suffix is nil", "thinking_level_", "gemini-3.5-flash-lite", "", true},
		{"model suffix medium", "", "gemini-helium-medium", "medium", false},
		{"model suffix high uppercase", "", "GEMINI-4-NEON-HIGH", "high", false},
		{"model suffix low", "", "claude-sonnet-5-5-low", "low", false},
		{"model suffix minimal", "", "gemini-helium-minimal", "minimal", false},
		{"model suffix xhigh", "", "gemini-helium-xhigh", "xhigh", false},
		{"model suffix max", "", "gemini-helium-max", "max", false},
		{"double suffix rejected", "", "gemini-helium-medium-low", "", true},
		{"leading hyphen double suffix rejected", "", "-high-low", "", true},
		{"whitespace before suffix rejected", "", "gemini-high -low", "", true},
		{"trailing hyphen base rejected", "", "gemini--low", "", true},
		{"suffix only rejected", "", "-high", "", true},
		{"no suffix returns nil", "", "gemini-3.5-flash-lite", "", true},
		{"control char in thinkingLevel falls back to model", "HIGH\x00", "gemini-helium-medium", "medium", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := extractAntigravityReasoningEffort(tc.thinkingLevel, tc.requestedModel)
			if tc.wantNil {
				require.Nil(t, got)
				return
			}
			require.NotNil(t, got)
			require.True(t, utf8.ValidString(*got))
			require.LessOrEqual(t, len(*got), 20)
			require.Equal(t, tc.want, *got)
		})
	}
}

func TestAntigravityStreamPersistsReasoningEffort(t *testing.T) {
	setAGYSwitchesForG3Test(t, domain.AntigravitySwitches{
		PlatformEnabled:   true,
		SchedulingEnabled: true,
		GatewayEnabled:    true,
	})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: {\"response\":{\"modelVersion\":\"gemini-helium\",\"usageMetadata\":{\"promptTokenCount\":12,\"candidatesTokenCount\":6}}}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()

	acc := makeMarkedAGYAccount(1, []int64{10}, 1, "tok")
	repo := newG3AccountRepo(acc)
	ps := &PricingService{pricingData: map[string]*LiteLLMModelPricing{
		"gemini-helium": {InputCostPerToken: 1e-6, OutputCostPerToken: 2e-6},
	}}
	bs := NewBillingService(&config.Config{}, ps)
	gid := int64(10)

	t.Run("simple mode from model suffix", func(t *testing.T) {
		usageLogs := &g3UsageLogRepo{}
		svc := NewAntigravityGatewayService(repo, nil, nil, usageLogs, nil, nil, nil, nil,
			NewSchedulerSnapshotService(newG3SchedulerCache(), nil, repo, &g3GroupRepo{}, &config.Config{Gateway: config.GatewayConfig{Scheduling: config.GatewaySchedulingConfig{DbFallbackEnabled: true}}}),
			nil, bs, &BillingCacheService{}, &DeferredService{}, nil, newG3StickyStore(), nil, &config.Config{RunMode: config.RunModeSimple})
		svc.SetCloudCodeBaseURLForTest(srv.URL)

		err := svc.HandleStreamGenerateContent(context.Background(), &AntigravityStreamRequest{
			APIKey:          &APIKey{ID: 1, GroupID: &gid, Group: &Group{ID: gid, Platform: PlatformAntigravity, RateMultiplier: 1.0, Hydrated: true}},
			User:            &User{ID: 1},
			GroupID:         gid,
			RawBody:         []byte(`{"model":"gemini-helium-medium"}`),
			RequestedModel:  "gemini-helium-medium",
			RequestID:       "req-reason-simple",
			RequestDeadline: time.Now().UTC().Add(5 * time.Second),
			Writer:          newG3ResponseWriter(),
		})
		require.NoError(t, err)
		require.Len(t, usageLogs.logs, 1)
		require.Equal(t, "gemini-helium-medium", usageLogs.logs[0].Model)
		require.NotNil(t, usageLogs.logs[0].UpstreamModel)
		require.Equal(t, "gemini-helium", *usageLogs.logs[0].UpstreamModel)
		require.NotNil(t, usageLogs.logs[0].ReasoningEffort)
		require.Equal(t, "medium", *usageLogs.logs[0].ReasoningEffort)
	})

	t.Run("standard mode thinkingLevel overrides suffix and reaches billing command", func(t *testing.T) {
		usageLogs := &g3UsageLogRepo{}
		billingRepo := &g3UsageBillingRepo{}
		svc := NewAntigravityGatewayService(repo, nil, nil, usageLogs, billingRepo, nil, nil, nil,
			NewSchedulerSnapshotService(newG3SchedulerCache(), nil, repo, &g3GroupRepo{}, &config.Config{Gateway: config.GatewayConfig{Scheduling: config.GatewaySchedulingConfig{DbFallbackEnabled: true}}}),
			nil, bs, &BillingCacheService{}, &DeferredService{}, nil, newG3StickyStore(), nil, &config.Config{})
		svc.SetCloudCodeBaseURLForTest(srv.URL)

		err := svc.HandleStreamGenerateContent(context.Background(), &AntigravityStreamRequest{
			APIKey:          &APIKey{ID: 1, GroupID: &gid, Group: &Group{ID: gid, Platform: PlatformAntigravity, RateMultiplier: 1.0, Hydrated: true}},
			User:            &User{ID: 1},
			GroupID:         gid,
			RawBody:         []byte(`{"model":"gemini-helium-medium","request":{"generationConfig":{"thinkingConfig":{"thinkingLevel":"THINKING_LEVEL_HIGH"}}}}`),
			RequestedModel:  "gemini-helium-medium",
			ThinkingLevel:   "THINKING_LEVEL_HIGH",
			RequestID:       "req-reason-standard",
			RequestDeadline: time.Now().UTC().Add(5 * time.Second),
			Writer:          newG3ResponseWriter(),
		})
		require.NoError(t, err)
		require.Len(t, usageLogs.logs, 1)
		require.Equal(t, "gemini-helium-medium", usageLogs.logs[0].Model)
		require.NotNil(t, usageLogs.logs[0].UpstreamModel)
		require.Equal(t, "gemini-helium", *usageLogs.logs[0].UpstreamModel)
		require.NotNil(t, usageLogs.logs[0].ReasoningEffort)
		require.Equal(t, "high", *usageLogs.logs[0].ReasoningEffort)
		require.Len(t, billingRepo.commands, 1)
		require.Equal(t, "high", billingRepo.commands[0].ReasoningEffort)
	})
}

func TestAntigravityGatewayHostedUsageMetering(t *testing.T) {
	setAGYSwitchesForG3Test(t, domain.AntigravitySwitches{
		PlatformEnabled:   true,
		SchedulingEnabled: true,
		GatewayEnabled:    true,
	})

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "data: {\"response\":{\"modelVersion\":\"gemini-2.5-pro-002\",\"usageMetadata\":{\"promptTokenCount\":100,\"cachedContentTokenCount\":20,\"candidatesTokenCount\":10,\"thoughtsTokenCount\":5}}}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()

	ps := &PricingService{
		pricingData: map[string]*LiteLLMModelPricing{
			"gemini-2.5-pro": {InputCostPerToken: 2e-6, OutputCostPerToken: 10e-6, CacheReadInputTokenCost: 0.5e-6},
		},
	}
	bs := NewBillingService(&config.Config{}, ps)

	// 80 input * 2e-6 + 15 output * 10e-6 + 20 cache_read * 0.5e-6 = 0.000320
	const wantTotal = 0.000320

	for _, tc := range []struct {
		name    string
		feeRate float64
		runMode string
		wantFee float64
	}{
		{name: "free_hosted_standard_mode", feeRate: 0, runMode: config.RunModeStandard, wantFee: 0},
		{name: "fee_hosted_standard_mode", feeRate: 0.1, runMode: config.RunModeStandard, wantFee: wantTotal * 0.1},
		{name: "free_hosted_simple_mode", feeRate: 0, runMode: config.RunModeSimple, wantFee: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			accRate := 1.0
			acc := makeMarkedAGYAccount(1, []int64{10}, 1, "tok")
			acc.RateMultiplier = &accRate
			acctRepo := newG3AccountRepo(acc)
			snapCfg := &config.Config{Gateway: config.GatewayConfig{Scheduling: config.GatewaySchedulingConfig{DbFallbackEnabled: true}}}
			snap := NewSchedulerSnapshotService(newG3SchedulerCache(), nil, acctRepo, &g3GroupRepo{}, snapCfg)
			usageLogs := &g3UsageLogRepo{}
			billingRepo := &g3UsageBillingRepo{}
			overrideRate := 2.5
			cfg := &config.Config{RunMode: tc.runMode}

			svc := NewAntigravityGatewayService(
				acctRepo, nil, nil, usageLogs, billingRepo, nil, nil,
				&openAIUserGroupRateRepoStub{rate: &overrideRate},
				snap, nil, bs, &BillingCacheService{}, &DeferredService{}, nil, newG3StickyStore(), &APIKeyService{}, cfg,
			)
			svc.SetCloudCodeBaseURLForTest(upstream.URL)

			gid := int64(10)
			discount := 0.5
			g := &Group{
				ID:                   gid,
				Platform:             PlatformAntigravity,
				Status:               StatusActive,
				IsExclusive:          true,
				SubscriptionType:     SubscriptionTypeStandard,
				HostedUsageEnabled:   true,
				RateMultiplier:       tc.feeRate,
				ModelRateMultipliers: map[string]float64{"gemini-2.5-pro": 3.0},
				Hydrated:             true,
			}
			err := svc.HandleStreamGenerateContent(context.Background(), &AntigravityStreamRequest{
				APIKey:          &APIKey{ID: 7, Quota: 100, RateLimit5h: 100, GroupID: &gid, Group: g},
				User:            &User{ID: 9, PaygDiscountMultiplier: &discount},
				GroupID:         gid,
				RawBody:         []byte(`{"model":"gemini-2.5-pro"}`),
				RequestedModel:  "gemini-2.5-pro",
				RequestID:       "req-hosted-" + tc.name,
				PayloadHash:     ComputePayloadHash([]byte(`{"model":"gemini-2.5-pro"}`)),
				RequestDeadline: time.Now().UTC().Add(time.Minute),
				Writer:          newG3ResponseWriter(),
			})
			require.NoError(t, err)
			require.Len(t, usageLogs.logs, 1)
			ul := usageLogs.logs[0]
			require.InDelta(t, wantTotal, ul.TotalCost, 1e-10)
			require.InDelta(t, tc.wantFee, ul.ActualCost, 1e-10)
			require.InDelta(t, tc.feeRate, ul.RateMultiplier, 1e-10)
			require.NotNil(t, ul.MeteredCost)
			require.InDelta(t, wantTotal, *ul.MeteredCost, 1e-10)
			require.NotNil(t, ul.AccountRateMultiplier)
			require.Zero(t, *ul.AccountRateMultiplier)
			require.NotNil(t, ul.ModelRateMultiplier)
			require.Equal(t, 1.0, *ul.ModelRateMultiplier)
			require.NotNil(t, ul.UserPaygDiscountMultiplier)
			require.Equal(t, 1.0, *ul.UserPaygDiscountMultiplier)
			// Original account rate multiplier must never be mutated.
			require.Equal(t, 1.0, *acc.RateMultiplier)

			if tc.runMode == config.RunModeStandard {
				require.Len(t, billingRepo.commands, 1)
				cmd := billingRepo.commands[0]
				require.InDelta(t, tc.wantFee, cmd.BalanceCost, 1e-10)
				require.InDelta(t, wantTotal, cmd.APIKeyQuotaCost, 1e-10)
				require.InDelta(t, wantTotal, cmd.APIKeyRateLimitCost, 1e-10)
				require.NotNil(t, cmd.Settlement)
				require.True(t, cmd.Settlement.Hosted)
				require.False(t, cmd.Settlement.HostedNotMetered)
			}
		})
	}
}
