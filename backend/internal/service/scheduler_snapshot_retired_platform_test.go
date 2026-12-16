//go:build unit

package service

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

// staleBucketCache serves pre-populated snapshots, as an old replica would
// have left them in Redis, and records every bucket read or rebuilt.
type staleBucketCache struct {
	SchedulerCache
	mu        sync.Mutex
	snapshots map[string][]*Account
	accounts  map[int64]*Account
	registry  []SchedulerBucket
	reads     []string
	locked    []string
	published []string
}

func (c *staleBucketCache) GetSnapshot(_ context.Context, b SchedulerBucket) ([]*Account, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.reads = append(c.reads, b.String())
	snap, ok := c.snapshots[b.String()]
	return snap, ok, nil
}

func (c *staleBucketCache) SetSnapshot(_ context.Context, b SchedulerBucket, _ []Account) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.published = append(c.published, b.String())
	return nil
}

func (c *staleBucketCache) GetAccount(_ context.Context, id int64) (*Account, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if a, ok := c.accounts[id]; ok {
		cp := *a
		return &cp, nil
	}
	return nil, nil
}

func (c *staleBucketCache) TryLockBucket(_ context.Context, b SchedulerBucket, _ time.Duration) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.locked = append(c.locked, b.String())
	return true, nil
}

func (c *staleBucketCache) ListBuckets(context.Context) ([]SchedulerBucket, error) {
	return c.registry, nil
}

type retiredPlatformAccountRepo struct {
	AccountRepository
	accounts map[int64]*Account
}

func (r *retiredPlatformAccountRepo) GetByID(_ context.Context, id int64) (*Account, error) {
	if a, ok := r.accounts[id]; ok {
		cp := *a
		return &cp, nil
	}
	return nil, ErrAccountNotFound
}

func (r *retiredPlatformAccountRepo) ListSchedulableUngroupedByPlatforms(_ context.Context, platforms []string) ([]Account, error) {
	var out []Account
	for _, a := range r.accounts {
		for _, p := range platforms {
			if a.Platform == p {
				out = append(out, *a)
			}
		}
	}
	return out, nil
}

func (r *retiredPlatformAccountRepo) ListSchedulableUngroupedByPlatform(ctx context.Context, platform string) ([]Account, error) {
	return r.ListSchedulableUngroupedByPlatforms(ctx, []string{platform})
}

// S3: a retired platform is refused before any bucket is read, and an old
// Redis bucket of a retired platform is never consulted.
func TestSchedulerSnapshotListRefusesRetiredAndUnknownPlatforms(t *testing.T) {
	cache := &staleBucketCache{snapshots: map[string][]*Account{
		"0:gemini:mixed":       {{ID: 1, Platform: PlatformGemini, Status: StatusActive, Schedulable: true}},
		"0:antigravity:single": {{ID: 2, Platform: PlatformAntigravity, Status: StatusActive, Schedulable: true}},
		"0:sora:single":        {{ID: 3, Platform: PlatformSora, Status: StatusActive, Schedulable: true}},
	}}
	svc := NewSchedulerSnapshotService(cache, nil, &retiredPlatformAccountRepo{}, nil, &config.Config{})

	for _, platform := range []string{PlatformGemini, PlatformAntigravity, PlatformSora} {
		for _, force := range []bool{false, true} {
			accounts, _, err := svc.ListSchedulableAccounts(context.Background(), nil, platform, force)
			require.True(t, errors.Is(err, ErrPlatformRetired), "%s force=%v: %v", platform, force, err)
			require.Empty(t, accounts)
		}
	}
	_, _, err := svc.ListSchedulableAccounts(context.Background(), nil, "future-platform", false)
	require.True(t, errors.Is(err, ErrPlatformUnsupported), "%v", err)
	require.Empty(t, cache.reads, "no bucket may be read for a retired/unknown platform")
}

// S3: an Anthropic mixed bucket written by an older replica may still hold
// mixed-scheduled antigravity accounts; they are dropped on read.
func TestSchedulerSnapshotListDropsRetiredAccountsFromCachedBucket(t *testing.T) {
	cache := &staleBucketCache{snapshots: map[string][]*Account{
		"0:anthropic:mixed": {
			{ID: 10, Platform: PlatformAnthropic, Status: StatusActive, Schedulable: true},
			{ID: 11, Platform: PlatformAntigravity, Status: StatusActive, Schedulable: true},
			{ID: 12, Platform: PlatformGemini, Status: StatusActive, Schedulable: true},
		},
	}}
	svc := NewSchedulerSnapshotService(cache, nil, &retiredPlatformAccountRepo{}, nil, &config.Config{})

	accounts, useMixed, err := svc.ListSchedulableAccounts(context.Background(), nil, PlatformAnthropic, false)
	require.NoError(t, err)
	require.True(t, useMixed)
	require.Len(t, accounts, 1)
	require.Equal(t, int64(10), accounts[0].ID)
	require.Equal(t, []string{"0:anthropic:mixed"}, cache.reads)
}

// S3: GetAccount refuses a retired-platform account from the cache and from
// the database fallback (e.g. an old sticky-session binding).
func TestSchedulerSnapshotGetAccountRefusesRetiredPlatform(t *testing.T) {
	cache := &staleBucketCache{accounts: map[int64]*Account{
		1: {ID: 1, Platform: PlatformAntigravity},
		2: {ID: 2, Platform: PlatformAnthropic},
	}}
	repo := &retiredPlatformAccountRepo{accounts: map[int64]*Account{
		3: {ID: 3, Platform: PlatformGemini},
		4: {ID: 4, Platform: PlatformOpenAI},
		5: {ID: 5, Platform: "future-platform"},
	}}
	cfg := &config.Config{}
	cfg.Gateway.Scheduling.DbFallbackEnabled = true
	svc := NewSchedulerSnapshotService(cache, nil, repo, nil, cfg)
	ctx := context.Background()

	acc, err := svc.GetAccount(ctx, 1)
	require.True(t, errors.Is(err, ErrPlatformRetired), "cached retired: %v", err)
	require.Nil(t, acc)

	acc, err = svc.GetAccount(ctx, 2)
	require.NoError(t, err)
	require.Equal(t, int64(2), acc.ID)

	acc, err = svc.GetAccount(ctx, 3)
	require.True(t, errors.Is(err, ErrPlatformRetired), "db retired: %v", err)
	require.Nil(t, acc)

	acc, err = svc.GetAccount(ctx, 4)
	require.NoError(t, err)
	require.Equal(t, int64(4), acc.ID)

	acc, err = svc.GetAccount(ctx, 5)
	require.True(t, errors.Is(err, ErrPlatformUnsupported), "db unknown: %v", err)
	require.Nil(t, acc)
}

// S3: full rebuilds neither generate nor rebuild retired buckets, even when
// an old replica left them registered in Redis.
func TestSchedulerSnapshotFullRebuildSkipsRetiredBuckets(t *testing.T) {
	cache := &staleBucketCache{registry: []SchedulerBucket{
		{GroupID: 0, Platform: PlatformGemini, Mode: SchedulerModeMixed},
		{GroupID: 0, Platform: PlatformAntigravity, Mode: SchedulerModeSingle},
		{GroupID: 0, Platform: PlatformAnthropic, Mode: SchedulerModeMixed},
		{GroupID: 0, Platform: PlatformOpenAI, Mode: SchedulerModeSingle},
	}}
	svc := NewSchedulerSnapshotService(cache, nil, &retiredPlatformAccountRepo{accounts: map[int64]*Account{}}, nil, &config.Config{})

	require.NoError(t, svc.rebuildBuckets(context.Background(), cache.registry, "test"))
	require.ElementsMatch(t, []string{"0:anthropic:mixed", "0:openai:single"}, cache.locked)
	require.ElementsMatch(t, []string{"0:anthropic:mixed", "0:openai:single"}, cache.published)

	defaults, err := svc.defaultBuckets(context.Background())
	require.NoError(t, err)
	var keys []string
	for _, b := range defaults {
		keys = append(keys, b.String())
	}
	require.ElementsMatch(t, []string{
		"0:anthropic:single", "0:anthropic:forced", "0:anthropic:mixed",
		"0:openai:single", "0:openai:forced",
	}, keys)
}

// Claude mixed scheduling keeps the exact same bucket key strings as before
// the retirement (a changed key would orphan every live Redis snapshot).
func TestSchedulerSnapshotAnthropicBucketKeysUnchanged(t *testing.T) {
	svc := NewSchedulerSnapshotService(nil, nil, nil, nil, &config.Config{})
	gid := int64(42)

	require.Equal(t, SchedulerModeMixed, svc.resolveMode(PlatformAnthropic, false))
	require.Equal(t, SchedulerModeForced, svc.resolveMode(PlatformAnthropic, true))
	require.Equal(t, SchedulerModeSingle, svc.resolveMode(PlatformOpenAI, false))
	require.Equal(t, SchedulerModeForced, svc.resolveMode(PlatformOpenAI, true))

	require.Equal(t, "42:anthropic:mixed", svc.bucketFor(&gid, PlatformAnthropic, svc.resolveMode(PlatformAnthropic, false)).String())
	require.Equal(t, "42:anthropic:forced", svc.bucketFor(&gid, PlatformAnthropic, svc.resolveMode(PlatformAnthropic, true)).String())
	require.Equal(t, "0:anthropic:mixed", svc.bucketFor(nil, PlatformAnthropic, SchedulerModeMixed).String())
	require.Equal(t, "42:openai:single", svc.bucketFor(&gid, PlatformOpenAI, svc.resolveMode(PlatformOpenAI, false)).String())

	parsed, ok := ParseSchedulerBucket("42:anthropic:mixed")
	require.True(t, ok)
	require.Equal(t, SchedulerBucket{GroupID: 42, Platform: PlatformAnthropic, Mode: SchedulerModeMixed}, parsed)
}

// A cached bucket that held only retired-platform accounts is a miss: the
// database fallback finds the live Anthropic account and the bucket is
// re-published, instead of answering "no accounts".
func TestSchedulerSnapshotListFallsBackWhenCachedBucketHeldOnlyRetiredAccounts(t *testing.T) {
	cache := &staleBucketCache{snapshots: map[string][]*Account{
		"0:anthropic:mixed": {
			{ID: 11, Platform: PlatformAntigravity, Status: StatusActive, Schedulable: true},
			{ID: 12, Platform: PlatformGemini, Status: StatusActive, Schedulable: true},
		},
	}}
	repo := &retiredPlatformAccountRepo{accounts: map[int64]*Account{
		20: {ID: 20, Platform: PlatformAnthropic, Status: StatusActive, Schedulable: true},
	}}
	cfg := &config.Config{}
	cfg.Gateway.Scheduling.DbFallbackEnabled = true
	svc := NewSchedulerSnapshotService(cache, nil, repo, nil, cfg)

	accounts, useMixed, err := svc.ListSchedulableAccounts(context.Background(), nil, PlatformAnthropic, false)
	require.NoError(t, err)
	require.True(t, useMixed)
	require.Len(t, accounts, 1)
	require.Equal(t, int64(20), accounts[0].ID)
	require.Equal(t, []string{"0:anthropic:mixed"}, cache.reads)
	require.Equal(t, []string{"0:anthropic:mixed"}, cache.published, "the stale bucket is back-filled from the database")

	// Fallback disabled: the miss surfaces as the usual cache-not-ready error.
	noFallback := NewSchedulerSnapshotService(&staleBucketCache{snapshots: cache.snapshots}, nil, repo, nil, &config.Config{})
	_, _, err = noFallback.ListSchedulableAccounts(context.Background(), nil, PlatformAnthropic, false)
	require.ErrorIs(t, err, ErrSchedulerCacheNotReady)
}
