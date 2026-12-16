package repository

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/redis/go-redis/v9"
)

const (
	oauthTokenKeyPrefix       = "oauth:token:"
	oauthRefreshLockKeyPrefix = "oauth:refresh_lock:"
)

type oauthTokenCache struct {
	rdb *redis.Client
}

func NewOAuthTokenCache(rdb *redis.Client) service.OAuthTokenCache {
	return &oauthTokenCache{rdb: rdb}
}

func (c *oauthTokenCache) GetAccessToken(ctx context.Context, cacheKey string) (string, error) {
	key := fmt.Sprintf("%s%s", oauthTokenKeyPrefix, cacheKey)
	return c.rdb.Get(ctx, key).Result()
}

func (c *oauthTokenCache) SetAccessToken(ctx context.Context, cacheKey string, token string, ttl time.Duration) error {
	key := fmt.Sprintf("%s%s", oauthTokenKeyPrefix, cacheKey)
	return c.rdb.Set(ctx, key, token, ttl).Err()
}

func (c *oauthTokenCache) DeleteAccessToken(ctx context.Context, cacheKey string) error {
	key := fmt.Sprintf("%s%s", oauthTokenKeyPrefix, cacheKey)
	return c.rdb.Del(ctx, key).Err()
}

// releaseRefreshLockScript 只在锁值等于本持有者的 token 时才删除（compare-and-delete）。
// 返回 1 表示删除成功，0 表示锁已不属于本持有者（已过期、或已被别人重新获取）。
var releaseRefreshLockScript = redis.NewScript(`
if redis.call('GET', KEYS[1]) == ARGV[1] then
	return redis.call('DEL', KEYS[1])
end
return 0
`)

// AcquireRefreshLock 用 SETNX 获取刷新锁，锁值是随机 token（crypto/rand）。
// 返回的 token 必须原样传给 ReleaseRefreshLock，只有持有者才能释放。
//
// 滚动发布兼容：旧版本写入值 "1"、无条件 DEL。新旧版本都对同一个键做 SETNX，
// 所以互斥照常成立；新版本不会删掉旧版本的锁（只等它过期），旧版本仍可能删掉新版本的锁
// （与修复前相同），旧副本下线后即不再出现。
func (c *oauthTokenCache) AcquireRefreshLock(ctx context.Context, cacheKey string, ttl time.Duration) (string, bool, error) {
	key := fmt.Sprintf("%s%s", oauthRefreshLockKeyPrefix, cacheKey)
	token, err := newRefreshLockToken()
	if err != nil {
		return "", false, err
	}
	ok, err := c.rdb.SetNX(ctx, key, token, ttl).Result()
	if err != nil || !ok {
		return "", false, err
	}
	return token, true, nil
}

// ReleaseRefreshLock 仅当锁值仍等于 token 时删除锁。
// 锁已过期并被其他持有者重新获取时，不会误删对方的锁。
// token 为空（未获取到锁）时不做任何操作。
func (c *oauthTokenCache) ReleaseRefreshLock(ctx context.Context, cacheKey string, token string) error {
	if token == "" {
		return nil
	}
	key := fmt.Sprintf("%s%s", oauthRefreshLockKeyPrefix, cacheKey)
	return releaseRefreshLockScript.Run(ctx, c.rdb, []string{key}, token).Err()
}

func newRefreshLockToken() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate refresh lock token: %w", err)
	}
	return hex.EncodeToString(buf), nil
}
