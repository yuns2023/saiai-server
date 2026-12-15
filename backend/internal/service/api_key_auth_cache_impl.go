package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/dgraph-io/ristretto"
)

type apiKeyAuthCacheGuard struct {
	sync.Mutex
	version uint64
}

func (s *APIKeyService) authCacheGuard(cacheKey string) *apiKeyAuthCacheGuard {
	// cacheKey is a SHA-256 hex digest, never the API Key itself.
	var bucket byte
	for i := 0; i < len(cacheKey); i++ {
		bucket = bucket*31 + cacheKey[i]
	}
	return &s.authCacheGuards[bucket]
}

type apiKeyAuthCacheConfig struct {
	l1Size        int
	l1TTL         time.Duration
	l2TTL         time.Duration
	negativeTTL   time.Duration
	jitterPercent int
	singleflight  bool
}

func newAPIKeyAuthCacheConfig(cfg *config.Config) apiKeyAuthCacheConfig {
	if cfg == nil {
		return apiKeyAuthCacheConfig{}
	}
	auth := cfg.APIKeyAuth
	return apiKeyAuthCacheConfig{
		l1Size:        auth.L1Size,
		l1TTL:         time.Duration(auth.L1TTLSeconds) * time.Second,
		l2TTL:         time.Duration(auth.L2TTLSeconds) * time.Second,
		negativeTTL:   time.Duration(auth.NegativeTTLSeconds) * time.Second,
		jitterPercent: auth.JitterPercent,
		singleflight:  auth.Singleflight,
	}
}

func (c apiKeyAuthCacheConfig) l1Enabled() bool {
	return c.l1Size > 0 && c.l1TTL > 0
}

func (c apiKeyAuthCacheConfig) l2Enabled() bool {
	return c.l2TTL > 0
}

func (c apiKeyAuthCacheConfig) negativeEnabled() bool {
	return c.negativeTTL > 0
}

// jitterTTL 为缓存 TTL 添加抖动，避免多个请求在同一时刻同时过期触发集中回源。
// 这里直接使用 rand/v2 的顶层函数：并发安全，无需全局互斥锁。
func (c apiKeyAuthCacheConfig) jitterTTL(ttl time.Duration) time.Duration {
	if ttl <= 0 {
		return ttl
	}
	if c.jitterPercent <= 0 {
		return ttl
	}
	percent := c.jitterPercent
	if percent > 100 {
		percent = 100
	}
	delta := float64(percent) / 100
	randVal := rand.Float64()
	factor := 1 - delta + randVal*(2*delta)
	if factor <= 0 {
		return ttl
	}
	return time.Duration(float64(ttl) * factor)
}

func (s *APIKeyService) initAuthCache(cfg *config.Config) {
	s.authCfg = newAPIKeyAuthCacheConfig(cfg)
	if !s.authCfg.l1Enabled() {
		return
	}
	cache, err := ristretto.NewCache(&ristretto.Config{
		NumCounters: int64(s.authCfg.l1Size) * 10,
		MaxCost:     int64(s.authCfg.l1Size),
		BufferItems: 64,
	})
	if err != nil {
		return
	}
	s.authCacheL1 = cache
}

// StartAuthCacheInvalidationSubscriber starts the Pub/Sub subscriber for L1 cache invalidation.
// This should be called after the service is fully initialized.
func (s *APIKeyService) StartAuthCacheInvalidationSubscriber(ctx context.Context) {
	if s.cache == nil || s.authCacheL1 == nil {
		return
	}
	if err := s.cache.SubscribeAuthCacheInvalidation(ctx, func(cacheKey string) {
		guard := s.authCacheGuard(cacheKey)
		guard.Lock()
		defer guard.Unlock()
		guard.version++
		s.authGroup.Forget(cacheKey)
		s.authCacheL1.Del(cacheKey)
		s.authCacheL1.Wait()
	}); err != nil {
		// Log but don't fail - L1 cache will still work, just without cross-instance invalidation
		println("[Service] Warning: failed to start auth cache invalidation subscriber:", err.Error())
	}
}

func (s *APIKeyService) authCacheKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

func (s *APIKeyService) getAuthCacheEntry(ctx context.Context, cacheKey string) (*APIKeyAuthCacheEntry, bool) {
	guard := s.authCacheGuard(cacheKey)
	guard.Lock()
	version := guard.version
	guard.Unlock()
	if s.authCacheL1 != nil {
		if val, ok := s.authCacheL1.Get(cacheKey); ok {
			if entry, ok := val.(*APIKeyAuthCacheEntry); ok {
				return entry, true
			}
		}
	}
	if s.cache == nil || !s.authCfg.l2Enabled() {
		return nil, false
	}
	entry, err := s.cache.GetAuthCache(ctx, cacheKey)
	if err != nil {
		return nil, false
	}
	guard.Lock()
	defer guard.Unlock()
	if guard.version != version {
		return nil, false
	}
	s.setAuthCacheL1(cacheKey, entry)
	return entry, true
}

func (s *APIKeyService) setAuthCacheL1(cacheKey string, entry *APIKeyAuthCacheEntry) {
	if s.authCacheL1 == nil || entry == nil {
		return
	}
	ttl := s.authCfg.l1TTL
	if entry.NotFound && s.authCfg.negativeTTL > 0 && s.authCfg.negativeTTL < ttl {
		ttl = s.authCfg.negativeTTL
	}
	ttl = s.authCfg.jitterTTL(ttl)
	_ = s.authCacheL1.SetWithTTL(cacheKey, entry, 1, ttl)
}

func (s *APIKeyService) setAuthCacheEntry(ctx context.Context, cacheKey string, entry *APIKeyAuthCacheEntry, ttl time.Duration) {
	if entry == nil {
		return
	}
	s.setAuthCacheL1(cacheKey, entry)
	if s.cache == nil || !s.authCfg.l2Enabled() {
		return
	}
	_ = s.cache.SetAuthCache(ctx, cacheKey, entry, s.authCfg.jitterTTL(ttl))
}

func (s *APIKeyService) deleteAuthCache(ctx context.Context, cacheKey string) {
	_ = s.deleteAuthCacheReporting(ctx, cacheKey)
}

// deleteAuthCacheReporting is deleteAuthCache that reports a failed L2 delete
// or cross-instance publish (the local L1 entry is always dropped).
func (s *APIKeyService) deleteAuthCacheReporting(ctx context.Context, cacheKey string) error {
	guard := s.authCacheGuard(cacheKey)
	guard.Lock()
	defer guard.Unlock()
	guard.version++
	s.authGroup.Forget(cacheKey)
	if s.authCacheL1 != nil {
		s.authCacheL1.Del(cacheKey)
		// Ristretto applies write-side mutations asynchronously. Wait here so
		// admin-side key updates (for example binding a group) become visible to
		// the very next authenticated request on the same instance.
		s.authCacheL1.Wait()
	}
	if s.cache == nil {
		return nil
	}
	deleteErr := s.cache.DeleteAuthCache(ctx, cacheKey)
	// Publish invalidation message to other instances
	publishErr := s.cache.PublishAuthCacheInvalidation(ctx, cacheKey)
	if deleteErr != nil {
		return fmt.Errorf("delete auth cache: %w", deleteErr)
	}
	if publishErr != nil {
		return fmt.Errorf("publish auth cache invalidation: %w", publishErr)
	}
	return nil
}

func (s *APIKeyService) loadAuthCacheEntry(ctx context.Context, key, cacheKey string) (*APIKeyAuthCacheEntry, error) {
	// Retry only an invalidated DB snapshot, never a model request. A bounded
	// budget fails closed under continuously changing authentication state.
	for attempt := 0; attempt < 3; attempt++ {
		entry, err := s.loadAuthCacheEntryOnce(ctx, key, cacheKey)
		if !errors.Is(err, errAuthCacheSnapshotInvalidated) {
			return entry, err
		}
	}
	return nil, errAuthCacheSnapshotInvalidated
}

var errAuthCacheSnapshotInvalidated = errors.New("authentication snapshot invalidated during load")

func (s *APIKeyService) loadAuthCacheEntryOnce(ctx context.Context, key, cacheKey string) (*APIKeyAuthCacheEntry, error) {
	guard := s.authCacheGuard(cacheKey)
	guard.Lock()
	localVersion := guard.version
	guard.Unlock()
	fence, fenced := s.cache.(APIKeyAuthCacheFence)
	var cacheVersion string
	var versionErr error
	if fenced && s.authCfg.l2Enabled() {
		cacheVersion, versionErr = fence.GetAuthCacheVersion(ctx, cacheKey)
	}
	publish := func(entry *APIKeyAuthCacheEntry, ttl time.Duration) error {
		guard.Lock()
		defer guard.Unlock()
		if guard.version != localVersion {
			return errAuthCacheSnapshotInvalidated
		}
		if fenced && s.authCfg.l2Enabled() {
			// Redis outages must not turn a fresh DB result into a cached stale
			// snapshot. Return the DB result without populating either cache.
			if versionErr != nil {
				return nil
			}
			accepted, err := fence.SetAuthCacheIfVersion(ctx, cacheKey, entry, s.authCfg.jitterTTL(ttl), cacheVersion)
			if err != nil {
				return nil
			}
			if !accepted {
				return errAuthCacheSnapshotInvalidated
			}
			s.setAuthCacheL1(cacheKey, entry)
			return nil
		}
		s.setAuthCacheEntry(ctx, cacheKey, entry, ttl)
		return nil
	}
	apiKey, err := s.apiKeyRepo.GetByKeyForAuth(ctx, key)
	if err != nil {
		if errors.Is(err, ErrAPIKeyNotFound) {
			entry := &APIKeyAuthCacheEntry{NotFound: true}
			if s.authCfg.negativeEnabled() {
				if err := publish(entry, s.authCfg.negativeTTL); err != nil {
					return nil, err
				}
			}
			return entry, nil
		}
		return nil, fmt.Errorf("get api key: %w", err)
	}
	if !apiKey.AccountDenyLoaded {
		// Never authenticate (or cache) without the account deny sets.
		return nil, fmt.Errorf("get api key: %w", ErrAPIKeyAccountDenyNotLoaded)
	}
	apiKey.Key = key
	snapshot := s.snapshotFromAPIKey(apiKey)
	if snapshot == nil {
		return nil, fmt.Errorf("get api key: %w: %w", ErrAPIKeyNotFound, ErrAPIKeyAuthDataIncomplete)
	}
	entry := &APIKeyAuthCacheEntry{Snapshot: snapshot}
	if err := publish(entry, s.authCfg.l2TTL); err != nil {
		return nil, err
	}
	return entry, nil
}

// ErrAPIKeyAccountDenyNotLoaded: an authentication result without the
// account deny sets. Internal (500), never a 401 and never cached.
var ErrAPIKeyAccountDenyNotLoaded = errors.New("api key auth result has no account deny sets")

// cachedAuthEntryHasDenySets rejects a cached positive snapshot whose account
// deny sets were not loaded, so a request never runs without them.
func cachedAuthEntryHasDenySets(entry *APIKeyAuthCacheEntry) bool {
	if entry == nil || entry.NotFound || entry.Snapshot == nil {
		return true
	}
	return entry.Snapshot.AccountDenyLoaded
}

func (s *APIKeyService) applyAuthCacheEntry(key string, entry *APIKeyAuthCacheEntry) (*APIKey, bool, error) {
	if entry == nil {
		return nil, false, nil
	}
	if entry.NotFound {
		return nil, true, ErrAPIKeyNotFound
	}
	if entry.Snapshot == nil || entry.Snapshot.SchemaVersion != apiKeyAuthSnapshotSchemaVersion || !entry.Snapshot.AccountDenyLoaded {
		return nil, false, nil
	}
	return s.snapshotToAPIKey(key, entry.Snapshot), true, nil
}

func (s *APIKeyService) snapshotFromAPIKey(apiKey *APIKey) *APIKeyAuthSnapshot {
	if apiKey == nil || apiKey.User == nil {
		return nil
	}
	snapshot := &APIKeyAuthSnapshot{
		SchemaVersion:        apiKeyAuthSnapshotSchemaVersion,
		APIKeyID:             apiKey.ID,
		Name:                 apiKey.Name,
		UserID:               apiKey.UserID,
		GroupID:              apiKey.GroupID,
		Status:               apiKey.Status,
		IPWhitelist:          apiKey.IPWhitelist,
		IPBlacklist:          apiKey.IPBlacklist,
		Quota:                apiKey.Quota,
		QuotaUsed:            apiKey.QuotaUsed,
		ExpiresAt:            apiKey.ExpiresAt,
		RateLimit5h:          apiKey.RateLimit5h,
		RateLimit1d:          apiKey.RateLimit1d,
		RateLimit7d:          apiKey.RateLimit7d,
		MaxConcurrency:       apiKey.MaxConcurrency,
		MarketMaxRate:        apiKey.MarketMaxRate,
		ResaleRate:           apiKey.ResaleRate,
		SmartSwitch:          apiKey.SmartSwitch.Clone(),
		SmartSwitchVersion:   apiKey.SmartSwitchVersion,
		AccountDenyLoaded:    apiKey.AccountDenyLoaded,
		UserDeniedAccountIDs: NormalizeAccountIDSet(apiKey.UserDeniedAccountIDs),
		KeyDeniedAccountIDs:  NormalizeAccountIDSet(apiKey.KeyDeniedAccountIDs),
		User: APIKeyAuthUserSnapshot{
			ID:                          apiKey.User.ID,
			Username:                    apiKey.User.Username,
			Email:                       apiKey.User.Email,
			Status:                      apiKey.User.Status,
			Role:                        apiKey.User.Role,
			Balance:                     apiKey.User.Balance,
			PaygDiscountMultiplier:      apiKey.User.PaygDiscountMultiplier,
			PaygDiscountOverrideEnabled: apiKey.User.PaygDiscountOverrideEnabled,
			IsTrusted:                   apiKey.User.IsTrusted,
			ClaudeDeviceBaseLimit:       apiKey.User.ClaudeDeviceBaseCapacity(),
			EffectiveLevel:              apiKey.User.EffectiveAccessLevel(),
			Concurrency:                 apiKey.User.Concurrency,
		},
	}
	if apiKey.Group != nil {
		snapshot.Group = &APIKeyAuthGroupSnapshot{
			ID:                               apiKey.Group.ID,
			Name:                             apiKey.Group.Name,
			Platform:                         apiKey.Group.Platform,
			Status:                           apiKey.Group.Status,
			SubscriptionType:                 apiKey.Group.SubscriptionType,
			HostedUsageEnabled:               apiKey.Group.HostedUsageEnabled,
			MarketTier:                       apiKey.Group.MarketTier,
			MarketPricing:                    apiKey.Group.MarketPricing,
			MarketAskMin:                     apiKey.Group.MarketAskMin,
			MarketAskMax:                     apiKey.Group.MarketAskMax,
			MarketAskStep:                    apiKey.Group.MarketAskStep,
			IsExclusive:                      apiKey.Group.IsExclusive,
			RateMultiplier:                   apiKey.Group.RateMultiplier,
			RequiredLevel:                    apiKey.Group.RequiredLevel,
			ModelRateMultipliers:             apiKey.Group.ModelRateMultipliers,
			FiveHourLimitUSD:                 apiKey.Group.FiveHourLimitUSD,
			DailyLimitUSD:                    apiKey.Group.DailyLimitUSD,
			WeeklyLimitUSD:                   apiKey.Group.WeeklyLimitUSD,
			MonthlyLimitUSD:                  apiKey.Group.MonthlyLimitUSD,
			ImagePrice1K:                     apiKey.Group.ImagePrice1K,
			ImagePrice2K:                     apiKey.Group.ImagePrice2K,
			ImagePrice4K:                     apiKey.Group.ImagePrice4K,
			SoraImagePrice360:                apiKey.Group.SoraImagePrice360,
			SoraImagePrice540:                apiKey.Group.SoraImagePrice540,
			SoraVideoPricePerRequest:         apiKey.Group.SoraVideoPricePerRequest,
			SoraVideoPricePerRequestHD:       apiKey.Group.SoraVideoPricePerRequestHD,
			ClaudeCodeOnly:                   apiKey.Group.ClaudeCodeOnly,
			AllowClaudeContext1MBeta:         apiKey.Group.AllowClaudeContext1MBeta,
			ClaudeOAuthRequestGateDisabled:   apiKey.Group.ClaudeOAuthRequestGateDisabled,
			ClaudeEnvironmentMode:            apiKey.Group.EffectiveClaudeEnvironmentMode(),
			ClaudeEnvironmentRewrite:         apiKey.Group.EffectiveClaudeEnvironmentMode() == ClaudeEnvironmentModeRewrite,
			FallbackGroupID:                  apiKey.Group.FallbackGroupID,
			FallbackGroupIDOnInvalidRequest:  apiKey.Group.FallbackGroupIDOnInvalidRequest,
			ModelRouting:                     apiKey.Group.ModelRouting,
			ModelRoutingEnabled:              apiKey.Group.ModelRoutingEnabled,
			BlockedModelPatterns:             apiKey.Group.BlockedModelPatterns,
			MCPXMLInject:                     apiKey.Group.MCPXMLInject,
			SupportedModelScopes:             apiKey.Group.SupportedModelScopes,
			InputModerationEnabled:           apiKey.Group.InputModerationEnabled,
			InputModerationAutoDisableUser:   apiKey.Group.InputModerationAutoDisableUser,
			InputModerationCategories:        apiKey.Group.InputModerationCategories,
			InputModerationActionMode:        apiKey.Group.InputModerationActionMode,
			InputModerationCooldownMinutes:   apiKey.Group.InputModerationCooldownMinutes,
			InputModerationDisableAfterHits:  apiKey.Group.InputModerationDisableAfterHits,
			InputModerationStrikeWindowHours: apiKey.Group.InputModerationStrikeWindowHours,
			InputModerationDedupeMinutes:     apiKey.Group.InputModerationDedupeMinutes,
			InputModerationPolicy:            apiKey.Group.InputModerationPolicy,
			InputModerationMinConfidence:     apiKey.Group.InputModerationMinConfidence,
			CodexClientPolicy:                apiKey.Group.CodexClientPolicy,
			CodexCNTimezoneGuard:             apiKey.Group.CodexCNTimezoneGuard,
			CodexTimezoneAction:              apiKey.Group.CodexTimezoneAction,
			ClientAttestationPolicy:          apiKey.Group.ClientAttestationPolicy,
			ClaudeDeviceLimitMode:            apiKey.Group.ClaudeDeviceLimitMode,
			ClaudeDeviceBaseLimit:            apiKey.Group.ClaudeDeviceBaseLimit,
			ClaudeEntrypointPolicy:           apiKey.Group.ClaudeEntrypointPolicy,
			ClaudeEntrypointAllowlist:        apiKey.Group.ClaudeEntrypointAllowlist,
		}
	}
	return snapshot
}

func (s *APIKeyService) snapshotToAPIKey(key string, snapshot *APIKeyAuthSnapshot) *APIKey {
	if snapshot == nil {
		return nil
	}
	apiKey := &APIKey{
		ID:                 snapshot.APIKeyID,
		Name:               snapshot.Name,
		UserID:             snapshot.UserID,
		GroupID:            snapshot.GroupID,
		Key:                key,
		Status:             snapshot.Status,
		IPWhitelist:        snapshot.IPWhitelist,
		IPBlacklist:        snapshot.IPBlacklist,
		Quota:              snapshot.Quota,
		QuotaUsed:          snapshot.QuotaUsed,
		ExpiresAt:          snapshot.ExpiresAt,
		RateLimit5h:        snapshot.RateLimit5h,
		RateLimit1d:        snapshot.RateLimit1d,
		RateLimit7d:        snapshot.RateLimit7d,
		MaxConcurrency:     snapshot.MaxConcurrency,
		MarketMaxRate:      snapshot.MarketMaxRate,
		ResaleRate:         snapshot.ResaleRate,
		SmartSwitch:        snapshot.SmartSwitch.Clone(),
		SmartSwitchVersion: snapshot.SmartSwitchVersion,
		// Shared read-only with the cached snapshot (sorted at snapshot build).
		AccountDenyLoaded:    snapshot.AccountDenyLoaded,
		UserDeniedAccountIDs: snapshot.UserDeniedAccountIDs,
		KeyDeniedAccountIDs:  snapshot.KeyDeniedAccountIDs,
		User: &User{
			ID:                          snapshot.User.ID,
			Username:                    snapshot.User.Username,
			Email:                       snapshot.User.Email,
			Status:                      snapshot.User.Status,
			Role:                        snapshot.User.Role,
			Balance:                     snapshot.User.Balance,
			PaygDiscountMultiplier:      snapshot.User.PaygDiscountMultiplier,
			PaygDiscountOverrideEnabled: snapshot.User.PaygDiscountOverrideEnabled,
			IsTrusted:                   snapshot.User.IsTrusted,
			ClaudeDeviceBaseLimit:       snapshot.User.ClaudeDeviceBaseLimit,
			AutoLevel:                   snapshot.User.EffectiveLevel,
			Concurrency:                 snapshot.User.Concurrency,
		},
	}
	if snapshot.Group != nil {
		apiKey.Group = &Group{
			ID:                               snapshot.Group.ID,
			Name:                             snapshot.Group.Name,
			Platform:                         snapshot.Group.Platform,
			Status:                           snapshot.Group.Status,
			Hydrated:                         true,
			SubscriptionType:                 snapshot.Group.SubscriptionType,
			HostedUsageEnabled:               snapshot.Group.HostedUsageEnabled,
			MarketTier:                       snapshot.Group.MarketTier,
			MarketPricing:                    snapshot.Group.MarketPricing,
			MarketAskMin:                     snapshot.Group.MarketAskMin,
			MarketAskMax:                     snapshot.Group.MarketAskMax,
			MarketAskStep:                    snapshot.Group.MarketAskStep,
			IsExclusive:                      snapshot.Group.IsExclusive,
			RateMultiplier:                   snapshot.Group.RateMultiplier,
			RequiredLevel:                    snapshot.Group.RequiredLevel,
			ModelRateMultipliers:             snapshot.Group.ModelRateMultipliers,
			FiveHourLimitUSD:                 snapshot.Group.FiveHourLimitUSD,
			DailyLimitUSD:                    snapshot.Group.DailyLimitUSD,
			WeeklyLimitUSD:                   snapshot.Group.WeeklyLimitUSD,
			MonthlyLimitUSD:                  snapshot.Group.MonthlyLimitUSD,
			ImagePrice1K:                     snapshot.Group.ImagePrice1K,
			ImagePrice2K:                     snapshot.Group.ImagePrice2K,
			ImagePrice4K:                     snapshot.Group.ImagePrice4K,
			SoraImagePrice360:                snapshot.Group.SoraImagePrice360,
			SoraImagePrice540:                snapshot.Group.SoraImagePrice540,
			SoraVideoPricePerRequest:         snapshot.Group.SoraVideoPricePerRequest,
			SoraVideoPricePerRequestHD:       snapshot.Group.SoraVideoPricePerRequestHD,
			ClaudeCodeOnly:                   snapshot.Group.ClaudeCodeOnly,
			AllowClaudeContext1MBeta:         snapshot.Group.AllowClaudeContext1MBeta,
			ClaudeOAuthRequestGateDisabled:   snapshot.Group.ClaudeOAuthRequestGateDisabled,
			ClaudeEnvironmentMode:            NormalizeClaudeEnvironmentMode(snapshot.Group.ClaudeEnvironmentMode, snapshot.Group.ClaudeEnvironmentRewrite),
			ClaudeEnvironmentRewrite:         snapshot.Group.ClaudeEnvironmentRewrite,
			FallbackGroupID:                  snapshot.Group.FallbackGroupID,
			FallbackGroupIDOnInvalidRequest:  snapshot.Group.FallbackGroupIDOnInvalidRequest,
			ModelRouting:                     snapshot.Group.ModelRouting,
			ModelRoutingEnabled:              snapshot.Group.ModelRoutingEnabled,
			BlockedModelPatterns:             snapshot.Group.BlockedModelPatterns,
			MCPXMLInject:                     snapshot.Group.MCPXMLInject,
			SupportedModelScopes:             snapshot.Group.SupportedModelScopes,
			InputModerationEnabled:           snapshot.Group.InputModerationEnabled,
			InputModerationAutoDisableUser:   snapshot.Group.InputModerationAutoDisableUser,
			InputModerationCategories:        snapshot.Group.InputModerationCategories,
			InputModerationActionMode:        snapshot.Group.InputModerationActionMode,
			InputModerationCooldownMinutes:   snapshot.Group.InputModerationCooldownMinutes,
			InputModerationDisableAfterHits:  snapshot.Group.InputModerationDisableAfterHits,
			InputModerationStrikeWindowHours: snapshot.Group.InputModerationStrikeWindowHours,
			InputModerationDedupeMinutes:     snapshot.Group.InputModerationDedupeMinutes,
			InputModerationPolicy:            snapshot.Group.InputModerationPolicy,
			InputModerationMinConfidence:     snapshot.Group.InputModerationMinConfidence,
			CodexClientPolicy:                snapshot.Group.CodexClientPolicy,
			CodexCNTimezoneGuard:             snapshot.Group.CodexCNTimezoneGuard,
			CodexTimezoneAction:              snapshot.Group.CodexTimezoneAction,
			ClientAttestationPolicy:          snapshot.Group.ClientAttestationPolicy,
			ClaudeDeviceLimitMode:            snapshot.Group.ClaudeDeviceLimitMode,
			ClaudeDeviceBaseLimit:            snapshot.Group.ClaudeDeviceBaseLimit,
			ClaudeEntrypointPolicy:           snapshot.Group.ClaudeEntrypointPolicy,
			ClaudeEntrypointAllowlist:        snapshot.Group.ClaudeEntrypointAllowlist,
		}
	}
	s.compileAPIKeyIPRules(apiKey)
	return apiKey
}
