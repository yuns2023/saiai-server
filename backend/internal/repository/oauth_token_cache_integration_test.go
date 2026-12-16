//go:build integration

package repository

import (
	"errors"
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
		require.Greater(s.T(), ttl, time.Duration(0))
		require.LessOrEqual(s.T(), ttl, time.Minute)

		ok, err := s.cache.AcquireRefreshLock(s.ctx, cacheKey, 30*time.Second)
		require.NoError(s.T(), err)
		require.True(s.T(), ok)
		lockVal, err := s.rdb.Get(s.ctx, "oauth:refresh_lock:"+cacheKey).Result()
		require.NoError(s.T(), err)
		require.Equal(s.T(), "1", lockVal)
		lockTTL, err := s.rdb.TTL(s.ctx, "oauth:refresh_lock:"+cacheKey).Result()
		require.NoError(s.T(), err)
		require.Greater(s.T(), lockTTL, time.Duration(0))
		require.LessOrEqual(s.T(), lockTTL, 30*time.Second)

		// A second holder (e.g. another instance) must not get the lock.
		ok, err = s.cache.AcquireRefreshLock(s.ctx, cacheKey, 30*time.Second)
		require.NoError(s.T(), err)
		require.False(s.T(), ok)

		require.NoError(s.T(), s.cache.ReleaseRefreshLock(s.ctx, cacheKey))
		n, err := s.rdb.Exists(s.ctx, "oauth:refresh_lock:"+cacheKey).Result()
		require.NoError(s.T(), err)
		require.Zero(s.T(), n)

		require.NoError(s.T(), s.cache.DeleteAccessToken(s.ctx, cacheKey))
		n, err = s.rdb.Exists(s.ctx, "oauth:token:"+cacheKey).Result()
		require.NoError(s.T(), err)
		require.Zero(s.T(), n)
	}
}

func TestOAuthTokenCacheSuite(t *testing.T) {
	suite.Run(t, new(OAuthTokenCacheSuite))
}
