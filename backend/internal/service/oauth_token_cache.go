package service

import (
	"context"
	"time"
)

// OAuthTokenCache stores short-lived access tokens and coordinates refresh to avoid stampedes.
type OAuthTokenCache interface {
	// cacheKey should be stable for the token scope (see token_cache_key.go), e.g. "claude:account:<id>".
	// Shared by all OAuth platforms; Redis keys are "oauth:token:<cacheKey>" and "oauth:refresh_lock:<cacheKey>".
	GetAccessToken(ctx context.Context, cacheKey string) (string, error)
	SetAccessToken(ctx context.Context, cacheKey string, token string, ttl time.Duration) error
	DeleteAccessToken(ctx context.Context, cacheKey string) error

	// AcquireRefreshLock 获取刷新锁。acquired=true 时返回本次持有者的随机 token，
	// 释放时必须原样传回；只有锁值仍等于该 token 才会删除，避免锁过期后误删
	// 其他副本重新获取的锁。
	AcquireRefreshLock(ctx context.Context, cacheKey string, ttl time.Duration) (token string, acquired bool, err error)
	ReleaseRefreshLock(ctx context.Context, cacheKey string, token string) error
}
