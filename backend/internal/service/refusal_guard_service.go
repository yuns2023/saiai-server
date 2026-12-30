package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"go.uber.org/zap"
)

// RefusalGuardCache backs the sliding-window counter, alert deduplication, and
// short cooldown state for frequent Anthropic stop_reason="refusal" responses.
type RefusalGuardCache interface {
	RecordRefusal(ctx context.Context, apiKeyID int64, nowUnixMs int64, window time.Duration, member string) (int64, error)
	AcquireAlertDedupe(ctx context.Context, apiKeyID int64, ttl time.Duration) (bool, error)
	SetCooldown(ctx context.Context, apiKeyID int64, ttl time.Duration) error
	Evaluate(ctx context.Context, apiKeyID int64, nowUnixMs int64, window time.Duration) (count int64, cooldownRemainingSec int64, err error)
}

// RefusalGuardDecision describes the gateway action before selecting an account.
type RefusalGuardDecision struct {
	Blocked           bool
	RetryAfterSeconds int64
	BlockFailover     bool
	Count             int64
}

// RefusalGuardService tracks per-API-key Anthropic refusal bursts in Redis,
// emits deduplicated alert logs/events, blocks cross-account failover, and
// applies short cooldowns. Redis errors fail open with WARN logs so normal
// traffic and billing are never interrupted.
type RefusalGuardService struct {
	cache   RefusalGuardCache
	opsRepo OpsRepository
	cfg     *config.Config
	seq     atomic.Uint64
	nowFn   func() time.Time
}

// NewRefusalGuardService creates a RefusalGuardService instance.
func NewRefusalGuardService(cache RefusalGuardCache, opsRepo OpsRepository, cfg *config.Config) *RefusalGuardService {
	return &RefusalGuardService{
		cache:   cache,
		opsRepo: opsRepo,
		cfg:     cfg,
		nowFn:   time.Now,
	}
}

func (s *RefusalGuardService) guardConfig() (config.GatewayRefusalGuardConfig, bool) {
	if s == nil || s.cache == nil || s.cfg == nil {
		return config.GatewayRefusalGuardConfig{}, false
	}
	gc := s.cfg.Gateway.RefusalGuard
	if !gc.Enabled {
		return gc, false
	}
	if gc.WindowMinutes <= 0 {
		gc.WindowMinutes = 10
	}
	if gc.CooldownMinutes <= 0 {
		gc.CooldownMinutes = 10
	}
	if gc.AlertDedupeMinutes <= 0 {
		gc.AlertDedupeMinutes = 30
	}
	return gc, true
}

// Enabled reports whether refusal guard tracking and enforcement are active.
func (s *RefusalGuardService) Enabled() bool {
	_, ok := s.guardConfig()
	return ok
}

// Evaluate checks whether the given API key is currently in cooldown or above
// the cross-account failover block threshold. Redis errors fail open.
func (s *RefusalGuardService) Evaluate(ctx context.Context, apiKeyID int64) RefusalGuardDecision {
	gc, ok := s.guardConfig()
	if !ok || apiKeyID <= 0 {
		return RefusalGuardDecision{}
	}
	window := time.Duration(gc.WindowMinutes) * time.Minute
	nowMs := s.now().UnixMilli()
	count, cooldownSec, err := s.cache.Evaluate(ctx, apiKeyID, nowMs, window)
	if err != nil {
		logger.L().Warn("gateway.refusal_guard_evaluate_failed",
			zap.Int64("api_key_id", apiKeyID),
			zap.Error(err),
		)
		return RefusalGuardDecision{}
	}
	if cooldownSec > 0 {
		return RefusalGuardDecision{
			Blocked:           true,
			RetryAfterSeconds: cooldownSec,
			BlockFailover:     true,
			Count:             count,
		}
	}
	return RefusalGuardDecision{
		BlockFailover: gc.BlockFailoverThreshold > 0 && count >= int64(gc.BlockFailoverThreshold),
		Count:         count,
	}
}

// RefusalGuardRecordResult summarizes thresholds crossed by one refusal event.
type RefusalGuardRecordResult struct {
	Count            int64
	HitAlert         bool
	HitBlockFailover bool
	HitCooldown      bool
}

// RecordRefusal increments the API key's sliding-window refusal counter and
// triggers deduplicated alerts and/or cooldowns when thresholds are met.
// Errors are logged as WARN and never returned to avoid affecting billing.
func (s *RefusalGuardService) RecordRefusal(ctx context.Context, apiKeyID, userID, accountID int64, model, requestID string) RefusalGuardRecordResult {
	gc, ok := s.guardConfig()
	if !ok || apiKeyID <= 0 {
		return RefusalGuardRecordResult{}
	}
	now := s.now()
	nowMs := now.UnixMilli()
	window := time.Duration(gc.WindowMinutes) * time.Minute
	member := s.uniqueMember(nowMs)

	count, err := s.cache.RecordRefusal(ctx, apiKeyID, nowMs, window, member)
	if err != nil {
		logger.L().Warn("gateway.refusal_guard_record_failed",
			zap.Int64("api_key_id", apiKeyID),
			zap.Int64("user_id", userID),
			zap.Int64("account_id", accountID),
			zap.Error(err),
		)
		return RefusalGuardRecordResult{}
	}

	res := RefusalGuardRecordResult{
		Count:            count,
		HitAlert:         gc.AlertThreshold > 0 && count >= int64(gc.AlertThreshold),
		HitBlockFailover: gc.BlockFailoverThreshold > 0 && count >= int64(gc.BlockFailoverThreshold),
		HitCooldown:      gc.CooldownThreshold > 0 && count >= int64(gc.CooldownThreshold),
	}

	if res.HitAlert {
		dedupeTTL := time.Duration(gc.AlertDedupeMinutes) * time.Minute
		acquired, dedupeErr := s.cache.AcquireAlertDedupe(ctx, apiKeyID, dedupeTTL)
		if dedupeErr != nil {
			logger.L().Warn("gateway.refusal_guard_alert_dedupe_failed",
				zap.Int64("api_key_id", apiKeyID),
				zap.Error(dedupeErr),
			)
		} else if acquired {
			logger.L().Warn("gateway.refusal_guard_alert",
				zap.Int64("api_key_id", apiKeyID),
				zap.Int64("user_id", userID),
				zap.Int64("account_id", accountID),
				zap.Int64("count", count),
				zap.Int("window_minutes", gc.WindowMinutes),
				zap.String("model", model),
				zap.String("request_id", requestID),
			)
			s.emitAlertEvent(ctx, gc, now, apiKeyID, userID, accountID, count, model, requestID)
		}
	}

	if res.HitCooldown {
		cooldownTTL := time.Duration(gc.CooldownMinutes) * time.Minute
		if cdErr := s.cache.SetCooldown(ctx, apiKeyID, cooldownTTL); cdErr != nil {
			logger.L().Warn("gateway.refusal_guard_set_cooldown_failed",
				zap.Int64("api_key_id", apiKeyID),
				zap.Error(cdErr),
			)
			return res
		}
		logger.L().Warn("gateway.refusal_guard_cooldown_activated",
			zap.Int64("api_key_id", apiKeyID),
			zap.Int64("user_id", userID),
			zap.Int64("account_id", accountID),
			zap.Int64("count", count),
			zap.Int("window_minutes", gc.WindowMinutes),
			zap.Int("cooldown_minutes", gc.CooldownMinutes),
			zap.String("model", model),
			zap.String("request_id", requestID),
		)
	}
	return res
}

func (s *RefusalGuardService) emitAlertEvent(
	ctx context.Context,
	gc config.GatewayRefusalGuardConfig,
	now time.Time,
	apiKeyID, userID, accountID, count int64,
	model, requestID string,
) {
	if s.opsRepo == nil {
		return
	}
	metricVal := float64(count)
	thresholdVal := float64(gc.AlertThreshold)
	_, err := s.opsRepo.CreateAlertEvent(ctx, &OpsAlertEvent{
		// RuleID stays 0 so opsNullInt64 stores NULL (ops_alert_events has no FK).
		Severity:       "warning",
		Status:         "firing",
		Title:          fmt.Sprintf("High Anthropic refusal burst (api_key_id=%d)", apiKeyID),
		Description:    fmt.Sprintf("API key %d triggered %d refusal responses within %d minutes (threshold %d).", apiKeyID, count, gc.WindowMinutes, gc.AlertThreshold),
		MetricValue:    &metricVal,
		ThresholdValue: &thresholdVal,
		Dimensions: map[string]any{
			"source":         "refusal_guard",
			"api_key_id":     apiKeyID,
			"user_id":        userID,
			"account_id":     accountID,
			"model":          model,
			"request_id":     requestID,
			"window_minutes": gc.WindowMinutes,
		},
		FiredAt: now.UTC(),
	})
	if err != nil {
		logger.L().Warn("gateway.refusal_guard_alert_event_failed",
			zap.Int64("api_key_id", apiKeyID),
			zap.Error(err),
		)
	}
}

func (s *RefusalGuardService) now() time.Time {
	if s != nil && s.nowFn != nil {
		return s.nowFn()
	}
	return time.Now()
}

func (s *RefusalGuardService) uniqueMember(nowMs int64) string {
	var raw [4]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return fmt.Sprintf("%d-%d", nowMs, s.seq.Add(1))
	}
	return fmt.Sprintf("%d-%d-%s", nowMs, s.seq.Add(1), hex.EncodeToString(raw[:]))
}
