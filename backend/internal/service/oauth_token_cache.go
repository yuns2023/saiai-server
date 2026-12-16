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

	AcquireRefreshLock(ctx context.Context, cacheKey string, ttl time.Duration) (bool, error)
	ReleaseRefreshLock(ctx context.Context, cacheKey string) error
}
