//go:build unit

package repository

import (
	"context"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestOAuthTokenCache_DeleteAccessToken_RedisError(t *testing.T) {
	rdb := redis.NewClient(&redis.Options{
		Addr:         "127.0.0.1:1",
		DialTimeout:  50 * time.Millisecond,
		ReadTimeout:  50 * time.Millisecond,
		WriteTimeout: 50 * time.Millisecond,
	})
	t.Cleanup(func() {
		_ = rdb.Close()
	})

	cache := NewOAuthTokenCache(rdb)
	err := cache.DeleteAccessToken(context.Background(), "broken")
	require.Error(t, err)
}

// The Redis key layout is shared by every OAuth platform and by already
// running instances (refresh locks are cross-instance); it must never change.
func TestOAuthTokenCache_KeyPrefixesUnchanged(t *testing.T) {
	require.Equal(t, "oauth:token:", oauthTokenKeyPrefix)
	require.Equal(t, "oauth:refresh_lock:", oauthRefreshLockKeyPrefix)
}
