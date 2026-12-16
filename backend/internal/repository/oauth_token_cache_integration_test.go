//go:build integration

package repository

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

type OAuthTokenCacheSuite struct {
	IntegrationRedisSuite
	cache service.OAuthTokenCache
}

func (s *OAuthTokenCacheSuite) SetupTest() {
	s.IntegrationRedisSuite.SetupTest()
	s.cache = NewOAuthTokenCache(s.rdb)
}

func (s *OAuthTokenCacheSuite) TestDeleteAccessToken() {
	cacheKey := "project-123"
	token := "token-value"
	require.NoError(s.T(), s.cache.SetAccessToken(s.ctx, cacheKey, token, time.Minute))

	got, err := s.cache.GetAccessToken(s.ctx, cacheKey)
	require.NoError(s.T(), err)
	require.Equal(s.T(), token, got)

	require.NoError(s.T(), s.cache.DeleteAccessToken(s.ctx, cacheKey))

	_, err = s.cache.GetAccessToken(s.ctx, cacheKey)
	require.True(s.T(), errors.Is(err, redis.Nil), "expected redis.Nil after delete")
}

func (s *OAuthTokenCacheSuite) TestDeleteAccessToken_MissingKey() {
	require.NoError(s.T(), s.cache.DeleteAccessToken(s.ctx, "missing-key"))
}

// TestFullRedisKeysUnchanged pins the exact Redis keys written for the
// Claude and OpenAI cache keys, so the rename cannot change what running
// instances read, write or lock.
func (s *OAuthTokenCacheSuite) TestFullRedisKeysUnchanged() {
	claudeKey := service.ClaudeTokenCacheKey(&service.Account{ID: 7})
	openaiKey := service.OpenAITokenCacheKey(&service.Account{ID: 9})
	require.Equal(s.T(), "claude:account:7", claudeKey)
	require.Equal(s.T(), "openai:account:9", openaiKey)

	for _, cacheKey := range []string{claudeKey, openaiKey} {
		require.NoError(s.T(), s.cache.SetAccessToken(s.ctx, cacheKey, "tok-"+cacheKey, time.Minute))
		got, err := s.rdb.Get(s.ctx, "oauth:token:"+cacheKey).Result()
		require.NoError(s.T(), err)
		require.Equal(s.T(), "tok-"+cacheKey, got)
		ttl, err := s.rdb.TTL(s.ctx, "oauth:token:"+cacheKey).Result()
		require.NoError(s.T(), err)
		require.Greater(s.T(), ttl, 50*time.Second)
		require.LessOrEqual(s.T(), ttl, time.Minute)

		lockToken, ok, err := s.cache.AcquireRefreshLock(s.ctx, cacheKey, 30*time.Second)
		require.NoError(s.T(), err)
		require.True(s.T(), ok)
		require.NotEmpty(s.T(), lockToken)
		lockVal, err := s.rdb.Get(s.ctx, "oauth:refresh_lock:"+cacheKey).Result()
		require.NoError(s.T(), err)
		require.Equal(s.T(), lockToken, lockVal, "lock value is the holder's random token")
		lockTTL, err := s.rdb.TTL(s.ctx, "oauth:refresh_lock:"+cacheKey).Result()
		require.NoError(s.T(), err)
		require.Greater(s.T(), lockTTL, 20*time.Second)
		require.LessOrEqual(s.T(), lockTTL, 30*time.Second)

		// A second holder (e.g. another instance) must not get the lock.
		otherToken, ok, err := s.cache.AcquireRefreshLock(s.ctx, cacheKey, 30*time.Second)
		require.NoError(s.T(), err)
		require.False(s.T(), ok)
		require.Empty(s.T(), otherToken)

		require.NoError(s.T(), s.cache.ReleaseRefreshLock(s.ctx, cacheKey, lockToken))
		n, err := s.rdb.Exists(s.ctx, "oauth:refresh_lock:"+cacheKey).Result()
		require.NoError(s.T(), err)
		require.Zero(s.T(), n)

		require.NoError(s.T(), s.cache.DeleteAccessToken(s.ctx, cacheKey))
		n, err = s.rdb.Exists(s.ctx, "oauth:token:"+cacheKey).Result()
		require.NoError(s.T(), err)
		require.Zero(s.T(), n)
	}
}

func (s *OAuthTokenCacheSuite) TestRefreshLock_TokensAreRandomPerAcquire() {
	cacheKey := "claude:account:101"
	first, ok, err := s.cache.AcquireRefreshLock(s.ctx, cacheKey, 30*time.Second)
	require.NoError(s.T(), err)
	require.True(s.T(), ok)
	require.NoError(s.T(), s.cache.ReleaseRefreshLock(s.ctx, cacheKey, first))

	second, ok, err := s.cache.AcquireRefreshLock(s.ctx, cacheKey, 30*time.Second)
	require.NoError(s.T(), err)
	require.True(s.T(), ok)
	require.NotEqual(s.T(), first, second)
	require.Len(s.T(), second, 32)
	require.NoError(s.T(), s.cache.ReleaseRefreshLock(s.ctx, cacheKey, second))
}

func (s *OAuthTokenCacheSuite) TestRefreshLock_ReleaseWithWrongTokenKeepsLock() {
	cacheKey := "claude:account:102"
	lockKey := "oauth:refresh_lock:" + cacheKey
	token, ok, err := s.cache.AcquireRefreshLock(s.ctx, cacheKey, 30*time.Second)
	require.NoError(s.T(), err)
	require.True(s.T(), ok)

	require.NoError(s.T(), s.cache.ReleaseRefreshLock(s.ctx, cacheKey, "not-the-owner"))
	require.NoError(s.T(), s.cache.ReleaseRefreshLock(s.ctx, cacheKey, ""))
	got, err := s.rdb.Get(s.ctx, lockKey).Result()
	require.NoError(s.T(), err)
	require.Equal(s.T(), token, got, "a non-owner release must not delete the lock")

	require.NoError(s.T(), s.cache.ReleaseRefreshLock(s.ctx, cacheKey, token))
	n, err := s.rdb.Exists(s.ctx, lockKey).Result()
	require.NoError(s.T(), err)
	require.Zero(s.T(), n)
}

// TestRefreshLock_ExpiredHolderDoesNotDeleteNewHolder reproduces the bug:
// holder A's refresh outlives the TTL, holder B (another replica) takes the
// lock, then A finishes and releases. B's lock must survive.
func (s *OAuthTokenCacheSuite) TestRefreshLock_ExpiredHolderDoesNotDeleteNewHolder() {
	cacheKey := "openai:account:103"
	lockKey := "oauth:refresh_lock:" + cacheKey
	tokenA, ok, err := s.cache.AcquireRefreshLock(s.ctx, cacheKey, 30*time.Second)
	require.NoError(s.T(), err)
	require.True(s.T(), ok)

	// Simulate TTL expiry deterministically instead of sleeping.
	require.NoError(s.T(), s.rdb.Del(s.ctx, lockKey).Err())

	tokenB, ok, err := s.cache.AcquireRefreshLock(s.ctx, cacheKey, 30*time.Second)
	require.NoError(s.T(), err)
	require.True(s.T(), ok)
	require.NotEqual(s.T(), tokenA, tokenB)

	require.NoError(s.T(), s.cache.ReleaseRefreshLock(s.ctx, cacheKey, tokenA))
	got, err := s.rdb.Get(s.ctx, lockKey).Result()
	require.NoError(s.T(), err)
	require.Equal(s.T(), tokenB, got, "A's late release must not delete B's lock")

	// A third holder still cannot get in while B holds it.
	_, ok, err = s.cache.AcquireRefreshLock(s.ctx, cacheKey, 30*time.Second)
	require.NoError(s.T(), err)
	require.False(s.T(), ok)
	require.NoError(s.T(), s.cache.ReleaseRefreshLock(s.ctx, cacheKey, tokenB))
}

// TestRefreshLock_RealTTLExpiry uses a short real TTL to make sure the
// compare-and-delete also holds against Redis' own expiry.
func (s *OAuthTokenCacheSuite) TestRefreshLock_RealTTLExpiry() {
	cacheKey := "openai:account:104"
	lockKey := "oauth:refresh_lock:" + cacheKey
	tokenA, ok, err := s.cache.AcquireRefreshLock(s.ctx, cacheKey, 200*time.Millisecond)
	require.NoError(s.T(), err)
	require.True(s.T(), ok)

	require.Eventually(s.T(), func() bool {
		n, existsErr := s.rdb.Exists(s.ctx, lockKey).Result()
		return existsErr == nil && n == 0
	}, 5*time.Second, 50*time.Millisecond)

	tokenB, ok, err := s.cache.AcquireRefreshLock(s.ctx, cacheKey, 30*time.Second)
	require.NoError(s.T(), err)
	require.True(s.T(), ok)
	require.NoError(s.T(), s.cache.ReleaseRefreshLock(s.ctx, cacheKey, tokenA))
	got, err := s.rdb.Get(s.ctx, lockKey).Result()
	require.NoError(s.T(), err)
	require.Equal(s.T(), tokenB, got)
	require.NoError(s.T(), s.cache.ReleaseRefreshLock(s.ctx, cacheKey, tokenB))
}

func (s *OAuthTokenCacheSuite) TestRefreshLock_ConcurrentAcquireOnlyOneWins() {
	cacheKey := "claude:account:105"
	const workers = 32
	var wg sync.WaitGroup
	var winners atomic.Int32
	errs := make(chan error, workers)
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, ok, err := s.cache.AcquireRefreshLock(s.ctx, cacheKey, 30*time.Second)
			if err != nil {
				errs <- err
				return
			}
			if ok {
				winners.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(s.T(), err)
	}
	require.Equal(s.T(), int32(1), winners.Load())
}

// TestRefreshLock_RollingReleaseWithLegacyHolder covers old and new binaries
// running together: an old replica writes "1" and releases with a plain DEL.
func (s *OAuthTokenCacheSuite) TestRefreshLock_RollingReleaseWithLegacyHolder() {
	cacheKey := "claude:account:106"
	lockKey := "oauth:refresh_lock:" + cacheKey

	// Old replica holds the lock: new replica is excluded and cannot delete it.
	ok, err := s.rdb.SetNX(s.ctx, lockKey, 1, 30*time.Second).Result()
	require.NoError(s.T(), err)
	require.True(s.T(), ok)
	_, ok, err = s.cache.AcquireRefreshLock(s.ctx, cacheKey, 30*time.Second)
	require.NoError(s.T(), err)
	require.False(s.T(), ok, "new replica must respect a lock held by an old replica")
	require.NoError(s.T(), s.cache.ReleaseRefreshLock(s.ctx, cacheKey, "some-new-replica-token"))
	got, err := s.rdb.Get(s.ctx, lockKey).Result()
	require.NoError(s.T(), err)
	require.Equal(s.T(), "1", got)
	ttl, err := s.rdb.TTL(s.ctx, lockKey).Result()
	require.NoError(s.T(), err)
	require.Greater(s.T(), ttl, 20*time.Second, "new replica must not touch the old lock's TTL")

	// Old replica releases (plain DEL); new replica holds next; old replica is excluded.
	require.NoError(s.T(), s.rdb.Del(s.ctx, lockKey).Err())
	token, ok, err := s.cache.AcquireRefreshLock(s.ctx, cacheKey, 30*time.Second)
	require.NoError(s.T(), err)
	require.True(s.T(), ok)
	ok, err = s.rdb.SetNX(s.ctx, lockKey, 1, 30*time.Second).Result()
	require.NoError(s.T(), err)
	require.False(s.T(), ok, "old replica's SETNX must fail while the new replica holds the lock")
	require.NoError(s.T(), s.cache.ReleaseRefreshLock(s.ctx, cacheKey, token))
}

func TestOAuthTokenCacheSuite(t *testing.T) {
	suite.Run(t, new(OAuthTokenCacheSuite))
}
