package service

import (
	"context"
	"fmt"
)

// InvalidateAuthCacheByKey 清除指定 API Key 的认证缓存
func (s *APIKeyService) InvalidateAuthCacheByKey(ctx context.Context, key string) {
	if key == "" {
		return
	}
	cacheKey := s.authCacheKey(key)
	s.deleteAuthCache(ctx, cacheKey)
}

// InvalidateAuthCacheByUserID 清除用户相关的 API Key 认证缓存
func (s *APIKeyService) InvalidateAuthCacheByUserID(ctx context.Context, userID int64) {
	if userID <= 0 {
		return
	}
	keys, err := s.apiKeyRepo.ListKeysByUserID(ctx, userID)
	if err != nil {
		return
	}
	s.deleteAuthCacheByKeys(ctx, keys)
}

// InvalidateAuthCacheByGroupID 清除分组相关的 API Key 认证缓存
func (s *APIKeyService) InvalidateAuthCacheByGroupID(ctx context.Context, groupID int64) {
	if groupID <= 0 {
		return
	}
	keys, err := s.apiKeyRepo.ListKeysByGroupID(ctx, groupID)
	if err != nil {
		return
	}
	s.deleteAuthCacheByKeys(ctx, keys)
}

func (s *APIKeyService) deleteAuthCacheByKeys(ctx context.Context, keys []string) {
	if len(keys) == 0 {
		return
	}
	for _, key := range keys {
		if key == "" {
			continue
		}
		s.deleteAuthCache(ctx, s.authCacheKey(key))
	}
}

// InvalidateAuthCacheByKeyReporting is InvalidateAuthCacheByKey that reports
// a failed L2 delete or publish (key is the raw API key; never logged).
func (s *APIKeyService) InvalidateAuthCacheByKeyReporting(ctx context.Context, key string) error {
	if key == "" {
		return nil
	}
	return s.deleteAuthCacheReporting(ctx, s.authCacheKey(key))
}

// InvalidateAuthCacheByUserIDReporting is InvalidateAuthCacheByUserID that
// reports a failed key enumeration, L2 delete or publish. Every key is still
// attempted; the first error is returned.
func (s *APIKeyService) InvalidateAuthCacheByUserIDReporting(ctx context.Context, userID int64) error {
	if userID <= 0 {
		return nil
	}
	keys, err := s.apiKeyRepo.ListKeysByUserID(ctx, userID)
	if err != nil {
		return fmt.Errorf("list keys of user: %w", err)
	}
	var first error
	for _, key := range keys {
		if key == "" {
			continue
		}
		if err := s.deleteAuthCacheReporting(ctx, s.authCacheKey(key)); err != nil && first == nil {
			first = err
		}
	}
	return first
}
