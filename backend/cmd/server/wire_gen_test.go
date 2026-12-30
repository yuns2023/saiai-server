package main

import (
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestProvideCleanup_WithMinimalDependencies_NoPanic(t *testing.T) {
	cfg := &config.Config{}

	oauthSvc := service.NewOAuthService(nil, nil)
	openAIOAuthSvc := service.NewOpenAIOAuthService(nil, nil)

	tokenRefreshSvc := service.NewTokenRefreshService(
		nil,
		oauthSvc,
		openAIOAuthSvc,
		nil,
		nil,
		cfg,
		nil,
	)
	accountExpirySvc := service.NewAccountExpiryService(nil, time.Second)
	subscriptionExpirySvc := service.NewSubscriptionExpiryService(nil, time.Second)
	pricingSvc := service.NewPricingService(cfg, nil)
	emailQueueSvc := service.NewEmailQueueService(nil, 1)
	billingCacheSvc := service.NewBillingCacheService(nil, nil, nil, nil, cfg)
	idempotencyCleanupSvc := service.NewIdempotencyCleanupService(nil, cfg)
	schedulerSnapshotSvc := service.NewSchedulerSnapshotService(nil, nil, nil, nil, cfg)
	opsSystemLogSinkSvc := service.NewOpsSystemLogSink(nil)

	cleanup := provideCleanup(
		nil, // entClient
		nil, // redis
		&service.OpsMetricsCollector{},
		&service.OpsAggregationService{},
		&service.OpsAlertEvaluatorService{},
		&service.OpsCleanupService{},
		&service.OpsScheduledReportService{},
		opsSystemLogSinkSvc,
		schedulerSnapshotSvc,
		tokenRefreshSvc,
		&service.CarpoolMaintenanceService{},
		accountExpirySvc,
		service.NewAntigravitySwitchService(nil, time.Hour), // never started: Stop must still return
		service.NewGrokSwitchService(nil, time.Hour),        // never started: Stop must still return
		subscriptionExpirySvc,
		nil, // paymentExpirySvc
		nil, // inviteReward (Stop is nil-safe)
		nil, // cryptoPayWorker (Stop is nil-safe)
		nil, // moderationEvidenceCleanup
		nil, // usageRefusalAuditCleanup (Stop is nil-safe)
		nil, // hostedApplicationExpiry (Stop is nil-safe)
		&service.UsageCleanupService{},
		idempotencyCleanupSvc,
		nil, // claudeEntrypointObservations (Stop is nil-safe)
		nil, // claudeDevicePlatform (Stop is nil-safe)
		pricingSvc,
		emailQueueSvc,
		billingCacheSvc,
		&service.UsageRecordWorkerPool{},
		nil, // inputModeration
		&service.SubscriptionService{},
		oauthSvc,
		openAIOAuthSvc,
		nil, // openAIGateway
		nil, // backupSvc
	)

	require.NotPanics(t, func() {
		cleanup()
	})
}
