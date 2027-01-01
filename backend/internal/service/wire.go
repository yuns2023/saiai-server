package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	"github.com/Wei-Shaw/sub2api/internal/pkg/grok"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/google/wire"
	"github.com/redis/go-redis/v9"
)

// ProvidePricingService creates and initializes PricingService
func ProvidePricingService(cfg *config.Config, remoteClient PricingRemoteClient, settingRepo SettingRepository) (*PricingService, error) {
	svc := NewPricingService(cfg, remoteClient)
	if settingRepo != nil {
		aliases, _ := svc.ModelPricingConfig()
		raw, err := settingRepo.GetValue(context.Background(), SettingKeyPricingModelAliases)
		if err == nil {
			aliases = parsePricingModelAliases(raw)
		} else if !errors.Is(err, ErrSettingNotFound) {
			return nil, err
		}
		if err = validatePricingModelAliases(aliases); err != nil {
			return nil, err
		}
		overrides := map[string]ModelPriceOverride{}
		body, err := settingRepo.GetValue(context.Background(), SettingKeyModelPriceOverrides)
		if err == nil {
			if err = json.Unmarshal([]byte(body), &overrides); err != nil {
				return nil, fmt.Errorf("invalid model price overrides: %w", err)
			}
			for _, o := range overrides {
				if err = o.Validate(); err != nil {
					return nil, err
				}
			}
		} else if !errors.Is(err, ErrSettingNotFound) {
			return nil, err
		}
		svc.SetModelPricingConfig(aliases, overrides)
	}

	if err := svc.Initialize(); err != nil {
		// Pricing service initialization failure should not block startup, use fallback prices
		println("[Service] Warning: Pricing service initialization failed:", err.Error())
	}
	return svc, nil
}

// ProvidePricingDriftService evaluates price-feed changes for recently billed
// models. Missing repository capabilities fail startup instead of silently
// falling back to an unsafe read-then-write.
func ProvidePricingDriftService(cfg *config.Config, pricing *PricingService, usageRepo UsageLogRepository, settingRepo SettingRepository) (*PricingDriftService, error) {
	billed, ok := usageRepo.(BilledPricingModelReader)
	if !ok {
		return nil, errors.New("usage log repository cannot list billed pricing models")
	}
	store, ok := settingRepo.(pricingDriftStore)
	if !ok {
		return nil, errors.New("setting repository cannot update values atomically")
	}
	drift := NewPricingDriftService(cfg, billed, store, pricing.Done())
	pricing.SetFeedChangeHandler(drift.Enqueue)
	return drift, nil
}

// ProvideSubscriptionService creates SubscriptionService and wires the
// repository that records admin adjust/revoke/reset operations.
func ProvideSubscriptionService(groupRepo GroupRepository, userSubRepo UserSubscriptionRepository, billingCacheService *BillingCacheService, entClient *dbent.Client, cfg *config.Config, redeemCodeRepo RedeemCodeRepository) *SubscriptionService {
	svc := NewSubscriptionService(groupRepo, userSubRepo, billingCacheService, entClient, cfg)
	svc.SetAdminRecordRepository(redeemCodeRepo)
	return svc
}

// ProvideEmailQueueService creates EmailQueueService with default worker count
func ProvideEmailQueueService(emailService *EmailService) *EmailQueueService {
	return NewEmailQueueService(emailService, 3)
}

// ProvideTokenRefreshService creates and starts TokenRefreshService
func ProvideTokenRefreshService(
	accountRepo AccountRepository,
	oauthService *OAuthService,
	openaiOAuthService *OpenAIOAuthService,
	antigravityOAuthService *AntigravityOAuthService,
	grokOAuthService *GrokOAuthService,
	cacheInvalidator TokenCacheInvalidator,
	schedulerCache SchedulerCache,
	cfg *config.Config,
	tempUnschedCache TempUnschedCache,
	privacyClientFactory PrivacyClientFactory,
	proxyRepo ProxyRepository,
	refreshAPI *OAuthRefreshAPI,
) *TokenRefreshService {
	svc := NewTokenRefreshService(accountRepo, oauthService, openaiOAuthService, cacheInvalidator, schedulerCache, cfg, tempUnschedCache)
	// Wire Antigravity and Grok OAuth refreshers/executors BEFORE Start().
	svc.SetAntigravityOAuthService(antigravityOAuthService)
	svc.SetGrokOAuthService(grokOAuthService)
	// 注入 OpenAI privacy opt-out 依赖
	svc.SetPrivacyDeps(privacyClientFactory, proxyRepo)
	// 注入统一 OAuth 刷新 API（消除 TokenRefreshService 与 TokenProvider 之间的竞争条件）
	svc.SetRefreshAPI(refreshAPI)
	// 调用侧显式注入后台刷新策略，避免策略漂移
	svc.SetRefreshPolicy(DefaultBackgroundRefreshPolicy())
	svc.Start()
	return svc
}

// ProvideClaudeTokenProvider creates ClaudeTokenProvider with OAuthRefreshAPI injection
func ProvideClaudeTokenProvider(
	accountRepo AccountRepository,
	tokenCache OAuthTokenCache,
	oauthService *OAuthService,
	refreshAPI *OAuthRefreshAPI,
) *ClaudeTokenProvider {
	p := NewClaudeTokenProvider(accountRepo, tokenCache, oauthService)
	executor := NewClaudeTokenRefresher(oauthService)
	p.SetRefreshAPI(refreshAPI, executor)
	p.SetRefreshPolicy(ClaudeProviderRefreshPolicy())
	return p
}

// ProvideOpenAITokenProvider creates OpenAITokenProvider with OAuthRefreshAPI injection
func ProvideOpenAITokenProvider(
	accountRepo AccountRepository,
	tokenCache OAuthTokenCache,
	openaiOAuthService *OpenAIOAuthService,
	refreshAPI *OAuthRefreshAPI,
) *OpenAITokenProvider {
	p := NewOpenAITokenProvider(accountRepo, tokenCache, openaiOAuthService)
	executor := NewOpenAITokenRefresher(openaiOAuthService)
	p.SetRefreshAPI(refreshAPI, executor)
	p.SetRefreshPolicy(OpenAIProviderRefreshPolicy())
	return p
}

// ProvideDashboardAggregationService 创建并启动仪表盘聚合服务
func ProvideDashboardAggregationService(repo DashboardAggregationRepository, timingWheel *TimingWheelService, cfg *config.Config) *DashboardAggregationService {
	svc := NewDashboardAggregationService(repo, timingWheel, cfg)
	svc.Start()
	return svc
}

// ProvideUsageCleanupService 创建并启动使用记录清理任务服务
func ProvideUsageCleanupService(repo UsageCleanupRepository, timingWheel *TimingWheelService, dashboardAgg *DashboardAggregationService, cfg *config.Config) *UsageCleanupService {
	svc := NewUsageCleanupService(repo, timingWheel, dashboardAgg, cfg)
	svc.Start()
	return svc
}

// ProvideAccountExpiryService creates and starts AccountExpiryService.
func ProvideAccountExpiryService(accountRepo AccountRepository) *AccountExpiryService {
	svc := NewAccountExpiryService(accountRepo, time.Minute)
	svc.Start()
	return svc
}

// ProvideAntigravitySwitchService creates and starts the antigravity switch
// refresher (all switches off until loaded; see antigravity_switch_service.go).
func ProvideAntigravitySwitchService(settingRepo SettingRepository) *AntigravitySwitchService {
	svc := NewAntigravitySwitchService(settingRepo, DefaultAntigravitySwitchRefreshInterval)
	svc.Start()
	return svc
}

// ProvideGrokSwitchService creates and starts the grok switch refresher
// (all switches off until loaded; see grok_switch_service.go).
func ProvideGrokSwitchService(settingRepo SettingRepository) *GrokSwitchService {
	svc := NewGrokSwitchService(settingRepo, DefaultGrokSwitchRefreshInterval)
	svc.Start()
	return svc
}

// ProvideSubscriptionExpiryService creates and starts SubscriptionExpiryService.
func ProvideSubscriptionExpiryService(userSubRepo UserSubscriptionRepository) *SubscriptionExpiryService {
	svc := NewSubscriptionExpiryService(userSubRepo, time.Minute)
	svc.Start()
	return svc
}

// ProvidePaymentExpiryService creates and starts the singleton-safe payment expiry worker.
func ProvidePaymentExpiryService(db *sql.DB, paymentService *PaymentService) *PaymentExpiryService {
	svc := NewPaymentExpiryService(db, paymentService, time.Minute)
	svc.Start()
	return svc
}

// ProvideInviteRewardService creates and starts the invite reward settlement
// job (every 5 minutes, one instance per pass via an advisory lock; a pass
// does nothing while the switch is off).
func ProvideInviteRewardService(db *sql.DB, entClient *dbent.Client, repo InviteRewardRepository, userRepo UserRepository,
	redeemCodeRepo RedeemCodeRepository, authCache APIKeyAuthCacheInvalidator, billingCache *BillingCacheService) *InviteRewardService {
	svc := NewInviteRewardService(db, entClient, repo, userRepo, redeemCodeRepo, authCache, billingCache)
	svc.Start()
	return svc
}

// ProvideCryptoPayChainDeps wires the chain package (see BuildCryptoPayChainDeps).
func ProvideCryptoPayChainDeps(cfg *config.Config) CryptoPayChainDeps {
	return BuildCryptoPayChainDeps(cfg.CryptoPay, nil)
}

// ProvideCryptoPayService creates the stablecoin top-up service.
func ProvideCryptoPayService(db *sql.DB, settingRepo SettingRepository, cfg *config.Config, deps CryptoPayChainDeps,
	billingCache *BillingCacheService, authCache APIKeyAuthCacheInvalidator) *CryptoPayService {
	var balanceCache cryptoPayBalanceCache
	if billingCache != nil {
		balanceCache = billingCache
	}
	return NewCryptoPayService(db, settingRepo, cfg.CryptoPay, deps, balanceCache, authCache)
}

// ProvideCryptoPayWorker creates and starts the crypto pay worker. It does not
// start at all unless crypto_pay.enabled and a network are configured.
func ProvideCryptoPayWorker(db *sql.DB, svc *CryptoPayService) *CryptoPayWorker {
	w := NewCryptoPayWorker(db, svc, svc.scanInterval)
	w.Start()
	return w
}

// ProvideModerationEvidenceCleanupService creates and starts the hourly
// evidence retention worker. It does not depend on ops feature flags.
func ProvideModerationEvidenceCleanupService(db *sql.DB, repo InputModerationEvidenceRepository) *ModerationEvidenceCleanupService {
	svc := NewModerationEvidenceCleanupService(db, repo, time.Hour)
	svc.Start()
	return svc
}

// ProvideUsageRefusalAuditCleanupService creates and starts the hourly refusal
// audit retention worker.
func ProvideUsageRefusalAuditCleanupService(db *sql.DB, repo UsageRefusalAuditRepository) *UsageRefusalAuditCleanupService {
	svc := NewUsageRefusalAuditCleanupService(db, repo, time.Hour)
	svc.Start()
	return svc
}

// ProvideTimingWheelService creates and starts TimingWheelService
func ProvideTimingWheelService() (*TimingWheelService, error) {
	svc, err := NewTimingWheelService()
	if err != nil {
		return nil, err
	}
	svc.Start()
	return svc, nil
}

// ProvideDeferredService creates and starts DeferredService
func ProvideDeferredService(accountRepo AccountRepository, timingWheel *TimingWheelService) *DeferredService {
	svc := NewDeferredService(accountRepo, timingWheel, 10*time.Second)
	svc.Start()
	return svc
}

// ProvideConcurrencyService creates ConcurrencyService and starts slot cleanup worker.
func ProvideConcurrencyService(cache ConcurrencyCache, accountRepo AccountRepository, cfg *config.Config) *ConcurrencyService {
	svc := NewConcurrencyService(cache)
	if err := svc.CleanupStaleProcessSlots(context.Background()); err != nil {
		logger.LegacyPrintf("service.concurrency", "Warning: startup cleanup stale process slots failed: %v", err)
	}
	if cfg != nil {
		svc.StartSlotCleanupWorker(accountRepo, cfg.Gateway.Scheduling.SlotCleanupInterval)
	}
	return svc
}

// ProvideUserMessageQueueService 创建用户消息串行队列服务并启动清理 worker
func ProvideUserMessageQueueService(cache UserMsgQueueCache, rpmCache RPMCache, cfg *config.Config) *UserMessageQueueService {
	svc := NewUserMessageQueueService(cache, rpmCache, &cfg.Gateway.UserMessageQueue)
	if cfg.Gateway.UserMessageQueue.CleanupIntervalSeconds > 0 {
		svc.StartCleanupWorker(time.Duration(cfg.Gateway.UserMessageQueue.CleanupIntervalSeconds) * time.Second)
	}
	return svc
}

// ProvideSchedulerSnapshotService creates and starts SchedulerSnapshotService.
// AntigravitySwitchService is injected so it finishes its initial load before
// registering the scheduling-enabled rebuild callback and starting workers (I21).
func ProvideSchedulerSnapshotService(
	cache SchedulerCache,
	outboxRepo SchedulerOutboxRepository,
	accountRepo AccountRepository,
	groupRepo GroupRepository,
	cfg *config.Config,
	antigravitySwitches *AntigravitySwitchService,
	grokSwitches *GrokSwitchService,
) *SchedulerSnapshotService {
	svc := NewSchedulerSnapshotService(cache, outboxRepo, accountRepo, groupRepo, cfg)
	if antigravitySwitches != nil {
		antigravitySwitches.SetOnSchedulingEnabled(func(ctx context.Context) {
			if err := svc.RebuildAntigravityBuckets(ctx, "switch_enabled"); err != nil {
				slog.Warn("scheduler_snapshot.antigravity_rebuild_failed", "reason", "switch_enabled", "error", err)
			}
		})
	}
	if grokSwitches != nil {
		grokSwitches.SetOnSchedulingEnabled(func(ctx context.Context) {
			if err := svc.RebuildGrokBuckets(ctx, "switch_enabled"); err != nil {
				slog.Warn("scheduler_snapshot.grok_rebuild_failed", "reason", "switch_enabled", "error", err)
			}
		})
	}
	svc.Start()
	return svc
}

// ProvideIdentityService keeps the instance secret tied to the loaded config
// instead of exposing a process-wide string provider to Wire.
func ProvideIdentityService(cache IdentityCache, cfg *config.Config) *IdentityService {
	return NewIdentityService(cache, cfg.JWT.Secret)
}

// ProvideCarpoolMaintenanceService creates and starts the daily carpool
// expansion/rotation worker.
func ProvideCarpoolMaintenanceService(accountRepo AccountRepository, cache IdentityCache, cfg *config.Config) *CarpoolMaintenanceService {
	svc := NewCarpoolMaintenanceService(accountRepo, cache, cfg)
	svc.Start()
	return svc
}

// ProvideRateLimitService creates RateLimitService with optional dependencies.
func ProvideRateLimitService(
	accountRepo AccountRepository,
	cfg *config.Config,
	tempUnschedCache TempUnschedCache,
	timeoutCounterCache TimeoutCounterCache,
	settingService *SettingService,
	tokenCacheInvalidator TokenCacheInvalidator,
) *RateLimitService {
	svc := NewRateLimitService(accountRepo, cfg, tempUnschedCache)
	svc.SetTimeoutCounterCache(timeoutCounterCache)
	svc.SetSettingService(settingService)
	svc.SetTokenCacheInvalidator(tokenCacheInvalidator)
	return svc
}

// ProvideMarketListingService wires the listing lifecycle to the dispatch
// registry (a listing is known locally before it commits).
func ProvideMarketListingService(repo MarketListingRepository, settingRepo SettingRepository, market *MarketRuntime) *MarketListingService {
	svc := NewMarketListingService(repo, settingRepo)
	svc.SetListingObserver(market)
	return svc
}

// ProvideGatewayService creates GatewayService with the market dispatch
// runtime (P3a part 2).
func ProvideGatewayService(
	accountRepo AccountRepository,
	groupRepo GroupRepository,
	usageLogRepo UsageLogRepository,
	usageBillingRepo UsageBillingRepository,
	userRepo UserRepository,
	userSubRepo UserSubscriptionRepository,
	userGroupRateRepo UserGroupRateRepository,
	cache GatewayCache,
	cfg *config.Config,
	schedulerSnapshot *SchedulerSnapshotService,
	concurrencyService *ConcurrencyService,
	billingService *BillingService,
	rateLimitService *RateLimitService,
	billingCacheService *BillingCacheService,
	identityService *IdentityService,
	httpUpstream HTTPUpstream,
	deferredService *DeferredService,
	claudeTokenProvider *ClaudeTokenProvider,
	sessionLimitCache SessionLimitCache,
	rpmCache RPMCache,
	digestStore *DigestSessionStore,
	settingService *SettingService,
	market *MarketRuntime,
	devicePlatform *ClaudeDevicePlatformService,
	refusalAudit *UsageRefusalAuditService,
	refusalGuard *RefusalGuardService,
	longSessionGuard *LongSessionGuardService,
) *GatewayService {
	svc := NewGatewayService(accountRepo, groupRepo, usageLogRepo, usageBillingRepo, userRepo, userSubRepo, userGroupRateRepo,
		cache, cfg, schedulerSnapshot, concurrencyService, billingService, rateLimitService, billingCacheService, identityService,
		httpUpstream, deferredService, claudeTokenProvider, sessionLimitCache, rpmCache, digestStore, settingService)
	svc.SetMarketRuntime(market)
	svc.SetClaudeDevicePlatformService(devicePlatform)
	svc.SetUsageRefusalAuditService(refusalAudit)
	svc.SetRefusalGuardService(refusalGuard)
	svc.SetLongSessionGuardService(longSessionGuard)
	return svc
}

// ProvideOpenAIGatewayService creates OpenAIGatewayService with the optional
// SessionLimitCache wired for OpenAI OAuth active-session admission.
func ProvideOpenAIGatewayService(
	accountRepo AccountRepository,
	groupRepo GroupRepository,
	usageLogRepo UsageLogRepository,
	usageBillingRepo UsageBillingRepository,
	userRepo UserRepository,
	userSubRepo UserSubscriptionRepository,
	userGroupRateRepo UserGroupRateRepository,
	cache GatewayCache,
	cfg *config.Config,
	schedulerSnapshot *SchedulerSnapshotService,
	concurrencyService *ConcurrencyService,
	billingService *BillingService,
	rateLimitService *RateLimitService,
	billingCacheService *BillingCacheService,
	httpUpstream HTTPUpstream,
	deferredService *DeferredService,
	openAITokenProvider *OpenAITokenProvider,
	sessionLimitCache SessionLimitCache,
	settingService *SettingService,
	market *MarketRuntime,
) *OpenAIGatewayService {
	svc := NewOpenAIGatewayService(accountRepo, usageLogRepo, usageBillingRepo, userRepo, userSubRepo, userGroupRateRepo,
		cache, cfg, schedulerSnapshot, concurrencyService, billingService, rateLimitService, billingCacheService,
		httpUpstream, deferredService, openAITokenProvider)
	svc.SetGroupRepo(groupRepo)
	svc.SetMarketRuntime(market)
	svc.SetSessionLimitCache(sessionLimitCache)
	svc.SetCodexFixedUAVersionProvider(settingService)
	return svc
}

// ProvideAntigravityGatewayService creates AntigravityGatewayService with
// MarketRuntime wired for multi-platform sharing market support.
func ProvideAntigravityGatewayService(
	accountRepo AccountRepository,
	groupRepo GroupRepository,
	proxyRepo ProxyRepository,
	usageLogRepo UsageLogRepository,
	usageBillingRepo UsageBillingRepository,
	userRepo UserRepository,
	userSubRepo UserSubscriptionRepository,
	userGroupRateRepo UserGroupRateRepository,
	schedulerSnapshot *SchedulerSnapshotService,
	concurrencyService *ConcurrencyService,
	billingService *BillingService,
	billingCacheService *BillingCacheService,
	deferredService *DeferredService,
	oauthService *AntigravityOAuthService,
	stickyStore AntigravityStickyStore,
	apiKeyService *APIKeyService,
	cfg *config.Config,
	market *MarketRuntime,
) *AntigravityGatewayService {
	svc := NewAntigravityGatewayService(accountRepo, groupRepo, proxyRepo, usageLogRepo, usageBillingRepo, userRepo,
		userSubRepo, userGroupRateRepo, schedulerSnapshot, concurrencyService, billingService, billingCacheService,
		deferredService, oauthService, stickyStore, apiKeyService, cfg)
	svc.SetMarketRuntime(market)
	return svc
}

// ProvideGrokGatewayService creates GrokGatewayService with MarketRuntime
// wired for multi-platform sharing market support.
func ProvideGrokGatewayService(
	accountRepo AccountRepository,
	groupRepo GroupRepository,
	proxyRepo ProxyRepository,
	usageLogRepo UsageLogRepository,
	usageBillingRepo UsageBillingRepository,
	userRepo UserRepository,
	userSubRepo UserSubscriptionRepository,
	userGroupRateRepo UserGroupRateRepository,
	schedulerSnapshot *SchedulerSnapshotService,
	concurrencyService *ConcurrencyService,
	billingService *BillingService,
	billingCacheService *BillingCacheService,
	deferredService *DeferredService,
	oauthService *GrokOAuthService,
	stickyStore GrokStickyStore,
	controlCache *GrokControlCache,
	apiKeyService *APIKeyService,
	cfg *config.Config,
	market *MarketRuntime,
) *GrokGatewayService {
	svc := NewGrokGatewayService(accountRepo, groupRepo, proxyRepo, usageLogRepo, usageBillingRepo, userRepo,
		userSubRepo, userGroupRateRepo, schedulerSnapshot, concurrencyService, billingService, billingCacheService,
		deferredService, oauthService, stickyStore, controlCache, apiKeyService, cfg)
	svc.SetMarketRuntime(market)
	return svc
}

// The providers below share RateLimitService's Codex usage write fence with
// every writer of Codex usage observations.

// ProvideAdminService creates AdminService with the Codex usage write fence.
func ProvideAdminService(
	userRepo UserRepository,
	groupRepo GroupRepository,
	accountRepo AccountRepository,
	proxyRepo ProxyRepository,
	apiKeyRepo APIKeyRepository,
	redeemCodeRepo RedeemCodeRepository,
	userGroupRateRepo UserGroupRateRepository,
	billingCacheService *BillingCacheService,
	proxyProber ProxyExitInfoProber,
	proxyLatencyCache ProxyLatencyCache,
	authCacheInvalidator APIKeyAuthCacheInvalidator,
	entClient *dbent.Client,
	settingService *SettingService,
	defaultSubAssigner DefaultSubscriptionAssigner,
	userSubRepo UserSubscriptionRepository,
	privacyClientFactory PrivacyClientFactory,
	inputRiskRepo InputModerationEventRepository,
	inputRiskCache InputModerationStateCache,
	accessLevelRepo AccessLevelRepository,
	rateLimits *RateLimitService,
) AdminService {
	svc := NewAdminService(userRepo, groupRepo, accountRepo, proxyRepo, apiKeyRepo, redeemCodeRepo, userGroupRateRepo,
		billingCacheService, proxyProber, proxyLatencyCache, authCacheInvalidator, entClient, settingService,
		defaultSubAssigner, userSubRepo, privacyClientFactory, inputRiskRepo, inputRiskCache, accessLevelRepo)
	if impl, ok := svc.(*adminServiceImpl); ok {
		impl.rateLimits = rateLimits
	}
	return svc
}

// ProvideAccountUsageService creates AccountUsageService with the Codex usage write fence.
func ProvideAccountUsageService(
	accountRepo AccountRepository,
	usageLogRepo UsageLogRepository,
	usageFetcher ClaudeUsageFetcher,
	cache *UsageCache,
	identityCache IdentityCache,
	rateLimits *RateLimitService,
	cfg *config.Config,
	httpUpstream HTTPUpstream,
	antigravityOAuthService *AntigravityOAuthService,
	grokOAuthService *GrokOAuthService,
) *AccountUsageService {
	svc := NewAccountUsageService(accountRepo, usageLogRepo, usageFetcher, cache, identityCache)
	svc.SetRateLimitService(rateLimits)
	svc.SetCodexTransport(cfg, httpUpstream)
	svc.SetAntigravityOAuthService(antigravityOAuthService)
	if antigravityOAuthService != nil {
		antigravityOAuthService.SetUsageCacheInvalidator(svc)
	}
	svc.SetGrokOAuthService(grokOAuthService)
	if grokOAuthService != nil {
		grokOAuthService.SetUsageCacheInvalidator(svc)
	}
	return svc
}

// ProvideOpenAIQuotaResetService wires the opt-in Codex TLS identity into the
// /wham quota reset control requests.
func ProvideOpenAIQuotaResetService(
	accounts AccountRepository,
	proxies ProxyRepository,
	tokens *OpenAITokenProvider,
	rateLimits *RateLimitService,
	cfg *config.Config,
	httpUpstream HTTPUpstream,
) *OpenAIQuotaResetService {
	svc := NewOpenAIQuotaResetService(accounts, proxies, tokens, rateLimits)
	svc.SetCodexTransport(cfg, httpUpstream)
	return svc
}

// ProvideAccountTestService creates AccountTestService with the Codex usage write fence.
func ProvideAccountTestService(
	accountRepo AccountRepository,
	httpUpstream HTTPUpstream,
	cfg *config.Config,
	rateLimits *RateLimitService,
	antigravityOAuthService *AntigravityOAuthService,
	grokOAuthService *GrokOAuthService,
) *AccountTestService {
	svc := NewAccountTestService(accountRepo, httpUpstream, cfg)
	svc.SetRateLimitService(rateLimits)
	svc.SetAntigravityOAuthService(antigravityOAuthService)
	svc.SetGrokOAuthService(grokOAuthService)
	return svc
}

// ProvideOpsMetricsCollector creates and starts OpsMetricsCollector.
func ProvideOpsMetricsCollector(
	opsRepo OpsRepository,
	settingRepo SettingRepository,
	accountRepo AccountRepository,
	concurrencyService *ConcurrencyService,
	db *sql.DB,
	redisClient *redis.Client,
	cfg *config.Config,
) *OpsMetricsCollector {
	collector := NewOpsMetricsCollector(opsRepo, settingRepo, accountRepo, concurrencyService, db, redisClient, cfg)
	collector.Start()
	return collector
}

// ProvideOpsAggregationService creates and starts OpsAggregationService (hourly/daily pre-aggregation).
func ProvideOpsAggregationService(
	opsRepo OpsRepository,
	settingRepo SettingRepository,
	db *sql.DB,
	redisClient *redis.Client,
	cfg *config.Config,
) *OpsAggregationService {
	svc := NewOpsAggregationService(opsRepo, settingRepo, db, redisClient, cfg)
	svc.Start()
	return svc
}

// ProvideOpsAlertEvaluatorService creates and starts OpsAlertEvaluatorService.
func ProvideOpsAlertEvaluatorService(
	opsService *OpsService,
	opsRepo OpsRepository,
	emailService *EmailService,
	redisClient *redis.Client,
	cfg *config.Config,
) *OpsAlertEvaluatorService {
	svc := NewOpsAlertEvaluatorService(opsService, opsRepo, emailService, redisClient, cfg)
	svc.Start()
	return svc
}

// ProvideOpsCleanupService creates and starts OpsCleanupService (cron scheduled).
func ProvideOpsCleanupService(
	opsRepo OpsRepository,
	db *sql.DB,
	redisClient *redis.Client,
	cfg *config.Config,
) *OpsCleanupService {
	svc := NewOpsCleanupService(opsRepo, db, redisClient, cfg)
	svc.Start()
	return svc
}

func ProvideOpsSystemLogSink(opsRepo OpsRepository) *OpsSystemLogSink {
	sink := NewOpsSystemLogSink(opsRepo)
	sink.Start()
	logger.SetSink(sink)
	return sink
}

func buildIdempotencyConfig(cfg *config.Config) IdempotencyConfig {
	idempotencyCfg := DefaultIdempotencyConfig()
	if cfg != nil {
		if cfg.Idempotency.DefaultTTLSeconds > 0 {
			idempotencyCfg.DefaultTTL = time.Duration(cfg.Idempotency.DefaultTTLSeconds) * time.Second
		}
		if cfg.Idempotency.SystemOperationTTLSeconds > 0 {
			idempotencyCfg.SystemOperationTTL = time.Duration(cfg.Idempotency.SystemOperationTTLSeconds) * time.Second
		}
		if cfg.Idempotency.ProcessingTimeoutSeconds > 0 {
			idempotencyCfg.ProcessingTimeout = time.Duration(cfg.Idempotency.ProcessingTimeoutSeconds) * time.Second
		}
		if cfg.Idempotency.FailedRetryBackoffSeconds > 0 {
			idempotencyCfg.FailedRetryBackoff = time.Duration(cfg.Idempotency.FailedRetryBackoffSeconds) * time.Second
		}
		if cfg.Idempotency.MaxStoredResponseLen > 0 {
			idempotencyCfg.MaxStoredResponseLen = cfg.Idempotency.MaxStoredResponseLen
		}
		idempotencyCfg.ObserveOnly = cfg.Idempotency.ObserveOnly
	}
	return idempotencyCfg
}

func ProvideIdempotencyCoordinator(repo IdempotencyRepository, cfg *config.Config) *IdempotencyCoordinator {
	coordinator := NewIdempotencyCoordinator(repo, buildIdempotencyConfig(cfg))
	SetDefaultIdempotencyCoordinator(coordinator)
	return coordinator
}

func ProvideIdempotencyCleanupService(repo IdempotencyRepository, cfg *config.Config) *IdempotencyCleanupService {
	svc := NewIdempotencyCleanupService(repo, cfg)
	svc.Start()
	return svc
}

// ProvideClaudeEntrypointObservationService creates and starts the Claude
// entrypoint observation recorder (flushed on shutdown by provideCleanup).
func ProvideClaudeEntrypointObservationService(repo ClaudeEntrypointObservationRepository) *ClaudeEntrypointObservationService {
	svc := NewClaudeEntrypointObservationService(repo)
	svc.Start()
	return svc
}

// ProvideScheduledTestService creates ScheduledTestService.
func ProvideScheduledTestService(
	planRepo ScheduledTestPlanRepository,
	resultRepo ScheduledTestResultRepository,
) *ScheduledTestService {
	return NewScheduledTestService(planRepo, resultRepo)
}

// ProvideScheduledTestRunnerService creates and starts ScheduledTestRunnerService.
func ProvideScheduledTestRunnerService(
	planRepo ScheduledTestPlanRepository,
	scheduledSvc *ScheduledTestService,
	accountTestSvc *AccountTestService,
	rateLimitSvc *RateLimitService,
	cfg *config.Config,
) *ScheduledTestRunnerService {
	svc := NewScheduledTestRunnerService(planRepo, scheduledSvc, accountTestSvc, rateLimitSvc, cfg)
	svc.Start()
	return svc
}

// ProvideOpsScheduledReportService creates and starts OpsScheduledReportService.
func ProvideOpsScheduledReportService(
	opsService *OpsService,
	userService *UserService,
	emailService *EmailService,
	redisClient *redis.Client,
	cfg *config.Config,
) *OpsScheduledReportService {
	svc := NewOpsScheduledReportService(opsService, userService, emailService, redisClient, cfg)
	svc.Start()
	return svc
}

// ProvideAPIKeyService wires the Redis rate-limit cache into the API Key
// service. Without it a manual usage reset only clears the database counters,
// and requests keep failing on the stale cached usage until the window ends.
func ProvideAPIKeyService(
	apiKeyRepo APIKeyRepository,
	userRepo UserRepository,
	groupRepo GroupRepository,
	userSubRepo UserSubscriptionRepository,
	userGroupRateRepo UserGroupRateRepository,
	cache APIKeyCache,
	billingCache BillingCache,
	settingRepo SettingRepository,
	cfg *config.Config,
) *APIKeyService {
	svc := NewAPIKeyService(apiKeyRepo, userRepo, groupRepo, userSubRepo, userGroupRateRepo, cache, cfg)
	if billingCache != nil {
		svc.SetRateLimitCacheInvalidator(billingCache)
	}
	if settingRepo != nil {
		svc.SetResaleSettingReader(settingRepo)
	}
	return svc
}

// ProvideAPIKeyAuthCacheInvalidator 提供 API Key 认证缓存失效能力
func ProvideAPIKeyAuthCacheInvalidator(apiKeyService *APIKeyService) APIKeyAuthCacheInvalidator {
	// Start Pub/Sub subscriber for L1 cache invalidation across instances
	apiKeyService.StartAuthCacheInvalidationSubscriber(context.Background())
	return apiKeyService
}

func ProvideUserService(
	userRepo UserRepository,
	authCacheInvalidator APIKeyAuthCacheInvalidator,
	billingCache BillingCache,
	inputRiskRepo InputModerationEventRepository,
	inputRiskCache InputModerationStateCache,
) *UserService {
	svc := NewUserService(userRepo, authCacheInvalidator, billingCache)
	svc.SetInputModerationState(inputRiskRepo, inputRiskCache)
	return svc
}

// ProvideBackupService creates and starts BackupService
func ProvideBackupService(
	settingRepo SettingRepository,
	cfg *config.Config,
	encryptor SecretEncryptor,
	storeFactory BackupObjectStoreFactory,
	dumper DBDumper,
) *BackupService {
	svc := NewBackupService(settingRepo, cfg, encryptor, storeFactory, dumper)
	svc.Start()
	return svc
}

// ProvideSettingService wires SettingService with group reader for default subscription validation.
func ProvideSettingService(settingRepo SettingRepository, groupRepo GroupRepository, cfg *config.Config) *SettingService {
	svc := NewSettingService(settingRepo, cfg)
	svc.SetDefaultSubscriptionGroupReader(groupRepo)
	return svc
}

// ProviderSet is the Wire provider set for all services
var ProviderSet = wire.NewSet(
	NewJevSettingsService,
	ProvideAntigravitySwitchService,
	ProvideGrokSwitchService,
	// Core services
	NewAuthService,
	ProvideUserService,
	ProvideAPIKeyService,
	ProvideAPIKeyAuthCacheInvalidator,
	NewGroupService,
	NewAccessLevelService,
	NewAccountService,
	NewProxyService,
	NewRedeemService,
	ProvideUserInviteService,
	ProvideInviteRewardService,
	NewRedeemPurchaseService,
	NewAITPInstallCodeService,
	NewStatusPageService,
	NewStatusAvailabilityService,
	ProvideStatusWindowStatsReader,
	NewPromoService,
	NewUsageService,
	NewDashboardService,
	ProvidePricingService,
	ProvidePricingDriftService,
	NewBillingService,
	NewBillingCacheService,
	NewAnnouncementService,
	ProvideAdminService,
	ProvideGatewayService,
	ProvideMarketRuntime,
	NewInputModerationService,
	NewClaudeDeviceService,
	NewClientDeviceService,
	ProvideOpenAIGatewayService,
	ProvideAntigravityGatewayService,
	NewGrokControlCache,
	ProvideGrokGatewayService,
	NewOAuthService,
	NewOpenAIOAuthService,
	NewAntigravityOAuthService,
	NewGrokOAuthService,
	NewCompositeTokenCacheInvalidator,
	wire.Bind(new(TokenCacheInvalidator), new(*CompositeTokenCacheInvalidator)),
	NewOAuthRefreshAPI,
	ProvideOpenAITokenProvider,
	ProvideClaudeTokenProvider,
	ProvideRateLimitService,
	ProvideAccountUsageService,
	ProvideOpenAIQuotaResetService,
	NewHostedAccountService,
	NewHostedOwnerService,
	ProvideHostedSelfOnboardService,
	ProvideMarketListingService,
	NewOwnerEarningService,
	NewOwnerPayoutService,
	ProvideHostedApplicationExpiryWorker,
	NewSettlementReconcileService,
	ProvideAccountTestService,
	ProvideSettingService,
	NewDataManagementService,
	ProvideBackupService,
	ProvideOpsSystemLogSink,
	NewOpsService,
	ProvideOpsMetricsCollector,
	ProvideOpsAggregationService,
	ProvideOpsAlertEvaluatorService,
	ProvideOpsCleanupService,
	ProvideOpsScheduledReportService,
	NewEmailService,
	ProvideEmailQueueService,
	NewTurnstileService,
	ProvideSubscriptionService,
	wire.Bind(new(DefaultSubscriptionAssigner), new(*SubscriptionService)),
	ProvideConcurrencyService,
	ProvideUserMessageQueueService,
	NewUsageRecordWorkerPool,
	ProvideSchedulerSnapshotService,
	ProvideIdentityService,
	ProvideCarpoolMaintenanceService,
	NewCRSSyncService,
	ProvideTokenRefreshService,
	ProvideAccountExpiryService,
	ProvideSubscriptionExpiryService,
	ProvideTimingWheelService,
	ProvideDashboardAggregationService,
	ProvideUsageCleanupService,
	ProvideDeferredService,
	NewUserAttributeService,
	NewUsageCache,
	NewTotpService,
	NewSocialOAuthService,
	NewErrorPassthroughService,
	NewDigestSessionStore,
	ProvideIdempotencyCoordinator,
	ProvideIdempotencyCleanupService,
	ProvideClaudeEntrypointObservationService,
	ProvideClaudeDevicePlatformService,
	ProvideScheduledTestService,
	ProvideScheduledTestRunnerService,
	NewGroupCapacityService,
	NewPaymentConfigService,
	NewPaymentService,
	ProvidePaymentExpiryService,
	ProvideCryptoPayChainDeps,
	ProvideCryptoPayService,
	ProvideCryptoPayWorker,
	ProvideModerationEvidenceCleanupService,
	NewInputModerationEvidenceService,
	ProvideUsageRefusalAuditCleanupService,
	NewUsageRefusalAuditService,
	NewRefusalGuardService,
	NewLongSessionGuardService,
)

// ProvideHostedSelfOnboardService wires the hosted self-onboarding service
// with Claude, OpenAI, Antigravity, and Grok OAuth clients; the admin service
// probes proxies created by an approval.
func ProvideHostedSelfOnboardService(
	repo HostedApplicationRepository,
	store HostedOnboardStore,
	settingRepo SettingRepository,
	proxyRepo ProxyRepository,
	oauthClient ClaudeOAuthClient,
	openaiOAuthClient OpenAIOAuthClient,
	cfg *config.Config,
	adminService AdminService,
	authCache APIKeyAuthCacheInvalidator,
) *HostedSelfOnboardService {
	svc := NewHostedSelfOnboardService(repo, store, settingRepo, proxyRepo, oauthClient, adminService, authCache)
	var agyCfg antigravity.ClientConfig
	if cfg != nil {
		agyCfg.ClientID = cfg.AntigravityOAuth.ClientID
		agyCfg.ClientSecret = cfg.AntigravityOAuth.ClientSecret
		agyCfg.UserAgent = cfg.AntigravityOAuth.UserAgent
	}
	svc.SetMultiPlatformOAuthClients(openaiOAuthClient, antigravity.NewClient(agyCfg), grok.NewClient(grok.ClientConfig{}))
	return svc
}

// ProvideStatusWindowStatsReader: the status page reads window usage through
// the usage log repository (read-only, no cache write-back).
func ProvideStatusWindowStatsReader(r UsageLogRepository) StatusWindowStatsReader {
	return r
}
