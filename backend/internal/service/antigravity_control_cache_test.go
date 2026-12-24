//go:build unit

package service

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	pkghttputil "github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/stretchr/testify/require"
)

func (c *antigravityControlCache) len() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

type countingConcurrencyCache struct {
	ConcurrencyCache
	acquireCalls atomic.Int64
	releaseCalls atomic.Int64
}

func (c *countingConcurrencyCache) AcquireAccountSlot(context.Context, int64, int, string) (bool, error) {
	c.acquireCalls.Add(1)
	return true, nil
}

func (c *countingConcurrencyCache) ReleaseAccountSlot(context.Context, int64, string) error {
	c.releaseCalls.Add(1)
	return nil
}

func (c *countingConcurrencyCache) GetAccountsLoadBatch(context.Context, []AccountWithConcurrency) (map[int64]*AccountLoadInfo, error) {
	return map[int64]*AccountLoadInfo{}, nil
}

type countingAffinityStickyStore struct {
	*g3StickyStore
	setCalls atomic.Int64
}

func (s *countingAffinityStickyStore) SetControlAffinity(ctx context.Context, groupID, keyID, accID int64, ttl time.Duration) error {
	s.setCalls.Add(1)
	return s.g3StickyStore.SetControlAffinity(ctx, groupID, keyID, accID, ttl)
}

func newControlCacheTestService(t *testing.T, upstreamURL string, accs ...*Account) (*AntigravityGatewayService, *g3AccountRepo, *countingConcurrencyCache, *countingAffinityStickyStore) {
	t.Helper()
	setAGYSwitchesForG3Test(t, domain.AntigravitySwitches{
		PlatformEnabled:   true,
		SchedulingEnabled: true,
		GatewayEnabled:    true,
	})
	repo := newG3AccountRepo(accs...)
	cc := &countingConcurrencyCache{}
	sticky := &countingAffinityStickyStore{g3StickyStore: newG3StickyStore()}
	cfg := &config.Config{
		Gateway: config.GatewayConfig{
			Scheduling: config.GatewaySchedulingConfig{DbFallbackEnabled: true},
		},
	}
	snap := NewSchedulerSnapshotService(newG3SchedulerCache(), nil, repo, &g3GroupRepo{}, cfg)
	svc := NewAntigravityGatewayService(
		repo, nil, nil, nil, nil, nil, nil, nil,
		snap, NewConcurrencyService(cc), nil, nil, nil, nil, sticky, nil, cfg,
	)
	if upstreamURL != "" {
		svc.SetCloudCodeBaseURLForTest(upstreamURL)
	}
	return svc, repo, cc, sticky
}

func TestAntigravityRetrieveUserQuotaSummaryLocalResponses(t *testing.T) {
	var upstreamCalls atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer upstream.Close()

	acc := makeMarkedAGYAccount(77, []int64{10}, 1, "tok-secret")
	acc.Extra = map[string]any{antigravity.ExtraKeyEmail: "pool-owner@example.com"}

	fixedNow := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	svc, _, cc, _ := newControlCacheTestService(t, upstream.URL, acc)
	svc.nowFunc = func() time.Time { return fixedNow }

	limit5h := 10.0
	limitDaily := 20.0
	limitWeekly := 50.0
	limitMonthly := 100.0
	start5hActive := fixedNow.Add(-2 * time.Hour)
	startDailyExpired := fixedNow.Add(-25 * time.Hour)
	startWeeklyActive := fixedNow.Add(-24 * time.Hour)
	subExpiresSoon := fixedNow.Add(12 * time.Hour)

	subGroup := &Group{
		ID:               10,
		Platform:         PlatformAntigravity,
		Status:           StatusActive,
		SubscriptionType: SubscriptionTypeSubscription,
		FiveHourLimitUSD: &limit5h,
		DailyLimitUSD:    &limitDaily,
		WeeklyLimitUSD:   &limitWeekly,
		MonthlyLimitUSD:  &limitMonthly,
		Hydrated:         true,
	}

	t.Run("subscription_active_expired_unstarted_and_key_quota", func(t *testing.T) {
		resp, err := svc.HandleControlRPC(context.Background(), &AntigravityControlRequest{
			InboundEndpoint: AntigravityEndpointRetrieveUserQuotaSummary,
			UpstreamPath:    AntigravityUpstreamRetrieveUserQuotaSummary,
			APIKey: &APIKey{
				ID:        9,
				Key:       "sk-user-secret-key",
				Quota:     40,
				QuotaUsed: 10,
				Group:     subGroup,
			},
			User: &User{
				ID:      100,
				Email:   "buyer@example.com",
				Balance: 123.45,
			},
			Subscription: &UserSubscription{
				ID:                  1,
				ExpiresAt:           subExpiresSoon,
				FiveHourWindowStart: &start5hActive,
				FiveHourUsageUSD:    2.5,
				DailyWindowStart:    &startDailyExpired,
				DailyUsageUSD:       19.0,
				WeeklyWindowStart:   &startWeeklyActive,
				WeeklyUsageUSD:      60.0, // over limit -> clamp to 0
				MonthlyWindowStart:  nil,  // unstarted -> 100%, empty resetTime
				MonthlyUsageUSD:     0,
			},
			GroupID: 10,
			RawBody: []byte(`{}`),
		})
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, resp.StatusCode)
		require.Equal(t, "application/json", resp.ContentType)

		raw := string(resp.Body)
		for _, forbidden := range []string{"pool-owner@example.com", "buyer@example.com", "sk-user-secret-key", "123.45", "tok-secret", "account_id", "\"77\""} {
			require.NotContains(t, raw, forbidden)
		}

		var out antigravity.QuotaSummaryResponse
		require.NoError(t, json.Unmarshal(resp.Body, &out))
		require.Equal(t, "SAIAI Gateway Quota", out.Description)
		require.Len(t, out.Groups, 1)
		require.Equal(t, "SAIAI Plan", out.Groups[0].DisplayName)
		require.Equal(t, "Managed by SAIAI Gateway", out.Groups[0].Description)

		byID := make(map[string]antigravity.QuotaBucket, len(out.Groups[0].Buckets))
		for _, b := range out.Groups[0].Buckets {
			byID[b.BucketID] = b
		}
		require.Len(t, byID, 5)

		require.Equal(t, "5h", byID["saiai-5h"].DisplayName)
		require.Equal(t, "5h", byID["saiai-5h"].Window)
		require.NotNil(t, byID["saiai-5h"].RemainingFraction)
		require.InDelta(t, 0.75, *byID["saiai-5h"].RemainingFraction, 1e-9)
		require.Equal(t, start5hActive.Add(5*time.Hour).Format(time.RFC3339), byID["saiai-5h"].ResetTime)

		// Expired daily window resets to 100% with empty resetTime.
		require.Equal(t, "Daily", byID["saiai-daily"].DisplayName)
		require.Equal(t, "24h", byID["saiai-daily"].Window)
		require.InDelta(t, 1.0, *byID["saiai-daily"].RemainingFraction, 1e-9)
		require.Equal(t, "", byID["saiai-daily"].ResetTime)

		// Over-limit active weekly window clamps to 0 and caps resetTime at subscription ExpiresAt.
		require.Equal(t, "Weekly", byID["saiai-weekly"].DisplayName)
		require.Equal(t, "7d", byID["saiai-weekly"].Window)
		require.InDelta(t, 0.0, *byID["saiai-weekly"].RemainingFraction, 1e-9)
		require.Equal(t, subExpiresSoon.Format(time.RFC3339), byID["saiai-weekly"].ResetTime)

		// Unstarted monthly window reports 100% and empty resetTime.
		require.Equal(t, "Monthly", byID["saiai-monthly"].DisplayName)
		require.Equal(t, "30d", byID["saiai-monthly"].Window)
		require.InDelta(t, 1.0, *byID["saiai-monthly"].RemainingFraction, 1e-9)
		require.Equal(t, "", byID["saiai-monthly"].ResetTime)

		// API key quota bucket.
		require.Equal(t, "API Key Quota", byID["saiai-key-quota"].DisplayName)
		require.Equal(t, "Quota", byID["saiai-key-quota"].Window)
		require.InDelta(t, 0.75, *byID["saiai-key-quota"].RemainingFraction, 1e-9)
		require.Equal(t, "", byID["saiai-key-quota"].ResetTime)
	})

	t.Run("api_key_quota_only", func(t *testing.T) {
		resp, err := svc.HandleRetrieveUserQuotaSummary(context.Background(), &AntigravityControlRequest{
			APIKey:  &APIKey{ID: 1, Quota: 20, QuotaUsed: 25},
			User:    &User{ID: 2, Balance: 50},
			GroupID: 10,
		})
		require.NoError(t, err)
		var out antigravity.QuotaSummaryResponse
		require.NoError(t, json.Unmarshal(resp.Body, &out))
		require.Len(t, out.Groups[0].Buckets, 1)
		b := out.Groups[0].Buckets[0]
		require.Equal(t, "saiai-key-quota", b.BucketID)
		require.NotNil(t, b.RemainingFraction)
		require.InDelta(t, 0.0, *b.RemainingFraction, 1e-9)
	})

	t.Run("payg_positive_balance", func(t *testing.T) {
		resp, err := svc.HandleRetrieveUserQuotaSummary(context.Background(), &AntigravityControlRequest{
			APIKey:  &APIKey{ID: 1},
			User:    &User{ID: 2, Balance: 0.01},
			GroupID: 10,
		})
		require.NoError(t, err)
		var out antigravity.QuotaSummaryResponse
		require.NoError(t, json.Unmarshal(resp.Body, &out))
		require.Len(t, out.Groups[0].Buckets, 1)
		b := out.Groups[0].Buckets[0]
		require.Equal(t, "saiai-balance", b.BucketID)
		require.Equal(t, "SAIAI Balance", b.DisplayName)
		require.Equal(t, "PAYG", b.Window)
		require.InDelta(t, 1.0, *b.RemainingFraction, 1e-9)
	})

	t.Run("payg_zero_balance", func(t *testing.T) {
		resp, err := svc.HandleRetrieveUserQuotaSummary(context.Background(), &AntigravityControlRequest{
			APIKey:  &APIKey{ID: 1},
			User:    &User{ID: 2, Balance: 0},
			GroupID: 10,
		})
		require.NoError(t, err)
		var out antigravity.QuotaSummaryResponse
		require.NoError(t, json.Unmarshal(resp.Body, &out))
		require.Len(t, out.Groups[0].Buckets, 1)
		require.InDelta(t, 0.0, *out.Groups[0].Buckets[0].RemainingFraction, 1e-9)
	})

	t.Run("simple_mode_zero_balance_returns_1", func(t *testing.T) {
		simpleSvc := NewAntigravityGatewayService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, &config.Config{RunMode: config.RunModeSimple})
		resp, err := simpleSvc.HandleRetrieveUserQuotaSummary(context.Background(), &AntigravityControlRequest{
			APIKey:  &APIKey{ID: 1},
			User:    &User{ID: 2, Balance: 0},
			GroupID: 10,
		})
		require.NoError(t, err)
		var out antigravity.QuotaSummaryResponse
		require.NoError(t, json.Unmarshal(resp.Body, &out))
		require.Len(t, out.Groups[0].Buckets, 1)
		require.Equal(t, "PAYG", out.Groups[0].Buckets[0].Window)
		require.InDelta(t, 1.0, *out.Groups[0].Buckets[0].RemainingFraction, 1e-9)
	})

	require.Zero(t, upstreamCalls.Load(), "retrieveUserQuotaSummary must never call upstream Google")
	require.Zero(t, cc.acquireCalls.Load(), "retrieveUserQuotaSummary must never acquire an account slot")
}

func TestAntigravityControlCacheHitIsolationTTLAndAffinity(t *testing.T) {
	var upstreamCalls atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := upstreamCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(w, `{"call":%d,"path":%q}`, n, r.URL.Path)
	}))
	defer upstream.Close()

	acc := makeMarkedAGYAccount(1, []int64{10}, 1, "tok-1")
	svc, _, cc, sticky := newControlCacheTestService(t, upstream.URL, acc)

	var clockMu sync.Mutex
	curNow := time.Now().UTC().Truncate(time.Second)
	svc.nowFunc = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return curNow
	}

	reqBody := []byte(`{"project":"aicode-consumers"}`)
	resp1, err := svc.HandleControlRPC(context.Background(), &AntigravityControlRequest{
		InboundEndpoint: AntigravityEndpointLoadCodeAssist,
		UpstreamPath:    AntigravityUpstreamLoadCodeAssist,
		APIKey:          &APIKey{ID: 11},
		GroupID:         10,
		RawBody:         reqBody,
		DecodedBody:     reqBody,
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp1.StatusCode)
	require.Equal(t, `{"call":1,"path":"/v1internal:loadCodeAssist"}`, string(resp1.Body))
	require.Equal(t, int64(1), upstreamCalls.Load())
	require.Equal(t, int64(1), cc.acquireCalls.Load())
	require.Equal(t, int64(1), sticky.setCalls.Load())

	// Mutate caller's returned slice; cache entry must stay untouched.
	resp1.Body[0] = 'X'

	// Second call with gzip encoding of the same decoded body shares the cache entry
	// without acquiring an account slot or hitting upstream, and still updates affinity.
	var gzBuf bytes.Buffer
	gw := gzip.NewWriter(&gzBuf)
	_, err = gw.Write(reqBody)
	require.NoError(t, err)
	require.NoError(t, gw.Close())

	resp2, err := svc.HandleControlRPC(context.Background(), &AntigravityControlRequest{
		InboundEndpoint: AntigravityEndpointLoadCodeAssist,
		UpstreamPath:    AntigravityUpstreamLoadCodeAssist,
		APIKey:          &APIKey{ID: 22},
		GroupID:         10,
		RawBody:         gzBuf.Bytes(),
		DecodedBody:     reqBody,
		ContentEncoding: pkghttputil.ContentEncodingGzip,
	})
	require.NoError(t, err)
	require.Equal(t, `{"call":1,"path":"/v1internal:loadCodeAssist"}`, string(resp2.Body))
	require.Equal(t, int64(1), upstreamCalls.Load(), "second identical call must hit cache")
	require.Equal(t, int64(1), cc.acquireCalls.Load(), "cache hit must not acquire account slot")
	require.Equal(t, int64(2), sticky.setCalls.Load(), "cache hit must still update control affinity")

	// Different request body on the same path uses a distinct cache key.
	otherBody := []byte(`{"metadata":{"ideType":"ANTIGRAVITY"}}`)
	resp3, err := svc.HandleControlRPC(context.Background(), &AntigravityControlRequest{
		InboundEndpoint: AntigravityEndpointLoadCodeAssist,
		UpstreamPath:    AntigravityUpstreamLoadCodeAssist,
		APIKey:          &APIKey{ID: 11},
		GroupID:         10,
		RawBody:         otherBody,
		DecodedBody:     otherBody,
	})
	require.NoError(t, err)
	require.Equal(t, `{"call":2,"path":"/v1internal:loadCodeAssist"}`, string(resp3.Body))
	require.Equal(t, int64(2), upstreamCalls.Load())

	// Advance mock clock past 5m TTL -> refetches from upstream.
	clockMu.Lock()
	curNow = curNow.Add(AntigravityControlCacheTTL + time.Second)
	clockMu.Unlock()

	resp4, err := svc.HandleControlRPC(context.Background(), &AntigravityControlRequest{
		InboundEndpoint: AntigravityEndpointLoadCodeAssist,
		UpstreamPath:    AntigravityUpstreamLoadCodeAssist,
		APIKey:          &APIKey{ID: 11},
		GroupID:         10,
		RawBody:         reqBody,
		DecodedBody:     reqBody,
	})
	require.NoError(t, err)
	require.Equal(t, `{"call":3,"path":"/v1internal:loadCodeAssist"}`, string(resp4.Body))
	require.Equal(t, int64(3), upstreamCalls.Load())
}

func TestAntigravityControlCacheDoesNotCacheNon200OrDisabledAccount(t *testing.T) {
	var nextStatus atomic.Int32
	var upstreamCalls atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := upstreamCalls.Add(1)
		status := int(nextStatus.Load())
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if status == http.StatusOK {
			_, _ = fmt.Fprintf(w, `{"ok":true,"n":%d}`, n)
			return
		}
		_, _ = fmt.Fprintf(w, `{"error":{"message":"err-%d"}}`, status)
	}))
	defer upstream.Close()

	acc := makeMarkedAGYAccount(1, []int64{10}, 1, "tok-1")
	svc, repo, _, _ := newControlCacheTestService(t, upstream.URL, acc)

	for _, status := range []int{http.StatusBadRequest, http.StatusForbidden, http.StatusTooManyRequests, http.StatusInternalServerError} {
		// Reset any rate-limit state set by 429 test case.
		nextStatus.Store(int32(status))
		callsBefore := upstreamCalls.Load()
		_, err := svc.HandleControlRPC(context.Background(), &AntigravityControlRequest{
			InboundEndpoint: AntigravityEndpointFetchAvailableModels,
			UpstreamPath:    AntigravityUpstreamFetchAvailableModels,
			APIKey:          &APIKey{ID: 1},
			GroupID:         10,
			RawBody:         []byte(`{}`),
		})
		require.Error(t, err)
		require.Equal(t, callsBefore+1, upstreamCalls.Load())
		require.Equal(t, 0, svc.controlCache.len(), "status %d must never populate cache", status)
	}

	// Populate cache with 200 OK.
	nextStatus.Store(http.StatusOK)
	resp, err := svc.HandleControlRPC(context.Background(), &AntigravityControlRequest{
		InboundEndpoint: AntigravityEndpointFetchAvailableModels,
		UpstreamPath:    AntigravityUpstreamFetchAvailableModels,
		APIKey:          &APIKey{ID: 1},
		GroupID:         10,
		RawBody:         []byte(`{}`),
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, 1, svc.controlCache.len())

	// I06: Disable account -> authoritative check MUST reject stale cache.
	repo.mu.Lock()
	repo.accounts[1].Status = StatusDisabled
	repo.accounts[1].Schedulable = false
	repo.mu.Unlock()

	_, err = svc.HandleControlRPC(context.Background(), &AntigravityControlRequest{
		InboundEndpoint: AntigravityEndpointFetchAvailableModels,
		UpstreamPath:    AntigravityUpstreamFetchAvailableModels,
		APIKey:          &APIKey{ID: 1},
		GroupID:         10,
		RawBody:         []byte(`{}`),
	})
	require.Error(t, err)
	var gwErr *AntigravityGatewayError
	require.ErrorAs(t, err, &gwErr)
	require.Equal(t, http.StatusServiceUnavailable, gwErr.Status)
}

func TestAntigravityControlSingleflightDedupAndWaiterCancelIsolation(t *testing.T) {
	var upstreamCalls atomic.Int64
	started := make(chan struct{}, 4)
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		started <- struct{}{}
		<-release
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"experiments":[1,2,3]}`))
	}))
	defer upstream.Close()

	acc := makeMarkedAGYAccount(1, []int64{10}, 1, "tok-1")
	svc, _, cc, _ := newControlCacheTestService(t, upstream.URL, acc)

	const waiters = 10
	type result struct {
		resp *AntigravityControlResponse
		err  error
	}
	results := make([]result, waiters)

	cancelCtx, cancelFirst := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	for i := 0; i < waiters; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			ctx := context.Background()
			if idx == 0 {
				ctx = cancelCtx
			}
			resp, err := svc.HandleControlRPC(ctx, &AntigravityControlRequest{
				InboundEndpoint: AntigravityEndpointListExperiments,
				UpstreamPath:    AntigravityUpstreamListExperiments,
				APIKey:          &APIKey{ID: int64(idx + 1)},
				GroupID:         10,
				RawBody:         []byte(`{"client":"agy"}`),
				DecodedBody:     []byte(`{"client":"agy"}`),
			})
			results[idx] = result{resp: resp, err: err}
		}(i)
	}

	// Wait until the single upstream request is in flight, then cancel waiter 0.
	<-started
	time.Sleep(30 * time.Millisecond)
	cancelFirst()
	time.Sleep(30 * time.Millisecond)
	close(release)
	wg.Wait()

	require.Equal(t, int64(1), upstreamCalls.Load(), "concurrent callers must collapse into 1 upstream call")
	require.Equal(t, int64(1), cc.acquireCalls.Load(), "singleflight must acquire only 1 account slot")

	require.Error(t, results[0].err)
	var gwErr *AntigravityGatewayError
	require.ErrorAs(t, results[0].err, &gwErr)
	require.Equal(t, http.StatusGatewayTimeout, gwErr.Status)

	for i := 1; i < waiters; i++ {
		require.NoError(t, results[i].err, "waiter %d must succeed despite waiter 0 cancellation", i)
		require.Equal(t, `{"experiments":[1,2,3]}`, string(results[i].resp.Body))
		// Mutate each waiter's slice to confirm independent copies.
		results[i].resp.Body[0] = byte('A' + i)
	}
	cached, ok := svc.controlCache.get(
		makeAntigravityControlCacheKey(1, AntigravityUpstreamListExperiments, &AntigravityControlRequest{DecodedBody: []byte(`{"client":"agy"}`)}),
		svc.now(),
	)
	require.True(t, ok)
	require.Equal(t, `{"experiments":[1,2,3]}`, string(cached.Body))
}

func TestAntigravityControlCacheEvictionAndSizeCap(t *testing.T) {
	var c antigravityControlCache
	base := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)

	makeKey := func(i int) antigravityControlCacheKey {
		return makeAntigravityControlCacheKey(int64(i), AntigravityUpstreamFetchAdminControls, &AntigravityControlRequest{
			DecodedBody: []byte(fmt.Sprintf(`{"i":%d}`, i)),
		})
	}

	// Refuse entries exceeding MaxControlDecodedBodyBytes.
	c.set(makeKey(999), "application/json", bytes.Repeat([]byte("a"), int(antigravity.MaxControlDecodedBodyBytes)+1), base.Add(time.Minute), base, 4)
	require.Equal(t, 0, c.len())

	// Fill with 1 already-expired entry and 3 live entries at different expiries.
	c.set(makeKey(1), "application/json", []byte("expired"), base.Add(-time.Second), base, 4)
	c.set(makeKey(2), "application/json", []byte("soon"), base.Add(10*time.Second), base, 4)
	c.set(makeKey(3), "application/json", []byte("mid"), base.Add(20*time.Second), base, 4)
	c.set(makeKey(4), "application/json", []byte("late"), base.Add(30*time.Second), base, 4)
	require.Equal(t, 4, c.len())

	// Adding key 5 must sweep expired key 1 first and retain keys 2, 3, 4.
	c.set(makeKey(5), "application/json", []byte("new1"), base.Add(40*time.Second), base, 4)
	require.Equal(t, 4, c.len())
	_, ok := c.get(makeKey(1), base)
	require.False(t, ok)
	_, ok = c.get(makeKey(2), base)
	require.True(t, ok)

	// Adding key 6 with no expired entries must evict earliest-expiring key 2.
	c.set(makeKey(6), "application/json", []byte("new2"), base.Add(50*time.Second), base, 4)
	require.Equal(t, 4, c.len())
	_, ok = c.get(makeKey(2), base)
	require.False(t, ok)
	for _, id := range []int{3, 4, 5, 6} {
		_, ok = c.get(makeKey(id), base)
		require.True(t, ok, "key %d should remain in cache", id)
	}
}
