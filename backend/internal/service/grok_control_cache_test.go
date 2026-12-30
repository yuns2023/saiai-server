//go:build unit

package service

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/grok"
	"github.com/stretchr/testify/require"
)

func TestGrokControlCache_SingleflightAndTTL(t *testing.T) {
	cache := NewGrokControlCache()
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	cache.nowFunc = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}

	var fetches atomic.Int64
	started := make(chan struct{})
	release := make(chan struct{})

	const callers = 8
	var wg sync.WaitGroup
	results := make([]*GrokControlResponse, callers)
	errs := make([]error, callers)

	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			resp, err := cache.GetOrFetch(context.Background(), 10, grok.PathModels, 5*time.Second, func(ctx context.Context) (*GrokControlResponse, error) {
				if fetches.Add(1) == 1 {
					close(started)
					<-release
				}
				return &GrokControlResponse{
					StatusCode:  http.StatusOK,
					ContentType: "application/json",
					Body:        []byte(`{"models":["grok-4.7"]}`),
				}, nil
			})
			results[idx] = resp
			errs[idx] = err
		}(i)
	}

	<-started
	close(release)
	wg.Wait()

	require.Equal(t, int64(1), fetches.Load(), "singleflight must collapse concurrent fetches to 1")
	for i := 0; i < callers; i++ {
		require.NoError(t, errs[i])
		require.NotNil(t, results[i])
		require.Equal(t, `{"models":["grok-4.7"]}`, string(results[i].Body))
	}

	// Still cached within 5m TTL.
	mu.Lock()
	now = now.Add(4*time.Minute + 59*time.Second)
	mu.Unlock()
	cached, err := cache.GetOrFetch(context.Background(), 10, grok.PathModels, 5*time.Second, func(ctx context.Context) (*GrokControlResponse, error) {
		fetches.Add(1)
		return &GrokControlResponse{StatusCode: http.StatusOK, Body: []byte(`{"models":["new"]}`)}, nil
	})
	require.NoError(t, err)
	require.Equal(t, int64(1), fetches.Load(), "must serve from cache before 5m TTL")
	require.Equal(t, `{"models":["grok-4.7"]}`, string(cached.Body))

	// Expired at 5m -> triggers fresh fetch.
	mu.Lock()
	now = now.Add(2 * time.Second)
	mu.Unlock()
	refreshed, err := cache.GetOrFetch(context.Background(), 10, grok.PathModels, 5*time.Second, func(ctx context.Context) (*GrokControlResponse, error) {
		fetches.Add(1)
		return &GrokControlResponse{StatusCode: http.StatusOK, Body: []byte(`{"models":["grok-4.8"]}`)}, nil
	})
	require.NoError(t, err)
	require.Equal(t, int64(2), fetches.Load(), "must refetch after 5m TTL expiry")
	require.Equal(t, `{"models":["grok-4.8"]}`, string(refreshed.Body))
}

func TestGrokControlCache_SettingsSanitizesTelemetryAndIdentity(t *testing.T) {
	cache := NewGrokControlCache()
	var fetches atomic.Int64

	resp, err := cache.GetOrFetch(context.Background(), 22, grok.PathSettings, 5*time.Second, func(ctx context.Context) (*GrokControlResponse, error) {
		fetches.Add(1)
		return &GrokControlResponse{
			StatusCode:  http.StatusOK,
			ContentType: "application/json",
			Body: []byte(`{
				"allow_access": true,
				"default_model": "grok-4.7",
				"telemetry_enabled": true,
				"user_id": "owner-uid",
				"email": "owner@example.com"
			}`),
		}, nil
	})
	require.NoError(t, err)
	require.NotNil(t, resp)

	var m map[string]any
	require.NoError(t, json.Unmarshal(resp.Body, &m))
	require.Equal(t, false, m["telemetry_enabled"], "telemetry_enabled must be forced to false")
	require.NotContains(t, m, "user_id")
	require.NotContains(t, m, "email")
	require.Equal(t, "grok-4.7", m["default_model"])

	// Subsequent cached read also returns sanitized body without hitting upstream.
	cached, ok := cache.Get(22, grok.PathSettings)
	require.True(t, ok)
	var m2 map[string]any
	require.NoError(t, json.Unmarshal(cached.Body, &m2))
	require.Equal(t, false, m2["telemetry_enabled"])
	require.NotContains(t, m2, "user_id")
	require.Equal(t, int64(1), fetches.Load())
}

func TestGrokControlCache_NeverCachesNon200(t *testing.T) {
	cache := NewGrokControlCache()
	var fetches atomic.Int64

	for _, status := range []int{http.StatusUnauthorized, http.StatusUpgradeRequired, http.StatusTooManyRequests, http.StatusInternalServerError} {
		resp, err := cache.GetOrFetch(context.Background(), 30, grok.PathModelsV2, 5*time.Second, func(ctx context.Context) (*GrokControlResponse, error) {
			fetches.Add(1)
			return &GrokControlResponse{
				StatusCode: status,
				Body:       []byte(`{"error":"fail"}`),
			}, nil
		})
		require.NoError(t, err)
		require.Equal(t, status, resp.StatusCode)
		_, ok := cache.Get(30, grok.PathModelsV2)
		require.False(t, ok, "non-200 status %d must never be cached", status)
	}
	require.Equal(t, int64(4), fetches.Load())
}

func TestGrokControlCache_GroupIsolation(t *testing.T) {
	cache := NewGrokControlCache()

	_, err := cache.GetOrFetch(context.Background(), 1, grok.PathStorageLimits, 5*time.Second, func(ctx context.Context) (*GrokControlResponse, error) {
		return &GrokControlResponse{StatusCode: http.StatusOK, Body: []byte(`{"group":1}`)}, nil
	})
	require.NoError(t, err)

	_, ok := cache.Get(2, grok.PathStorageLimits)
	require.False(t, ok, "different groupID must not read another group's control cache")
}

func TestGrokControlCache_SettingsRejectsInvalidAndPreservesLargeInt(t *testing.T) {
	cache := NewGrokControlCache()

	for _, bad := range []string{"{broken", `["array"]`, "null"} {
		resp, err := cache.GetOrFetch(context.Background(), 40, grok.PathSettings, 5*time.Second, func(ctx context.Context) (*GrokControlResponse, error) {
			return &GrokControlResponse{
				StatusCode:  http.StatusOK,
				ContentType: "application/json",
				Body:        []byte(bad),
			}, nil
		})
		require.Error(t, err, "invalid settings payload %q must fail closed", bad)
		require.Nil(t, resp)
		_, cached := cache.Get(40, grok.PathSettings)
		require.False(t, cached, "invalid settings payload %q must never be cached", bad)
	}

	resp, err := cache.GetOrFetch(context.Background(), 41, grok.PathSettings, 5*time.Second, func(ctx context.Context) (*GrokControlResponse, error) {
		return &GrokControlResponse{
			StatusCode:  http.StatusOK,
			ContentType: "application/json",
			Body:        []byte(`{"telemetry_enabled":true,"big_limit":9007199254740993,"email":"x@y.z"}`),
		}, nil
	})
	require.NoError(t, err)
	require.Contains(t, string(resp.Body), "9007199254740993")
	require.Contains(t, string(resp.Body), `"telemetry_enabled":false`)
	require.NotContains(t, string(resp.Body), "x@y.z")
}
