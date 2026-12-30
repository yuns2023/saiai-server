package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"go.uber.org/zap"
)

const (
	// DefaultLongSessionTaintTTL keeps tainted sessions blocked across days so a
	// conversation that triggered a ban or cyber/burst refusal cannot migrate to
	// healthy accounts after the 1-hour sticky TTL expires.
	DefaultLongSessionTaintTTL = 14 * 24 * time.Hour

	// DefaultLongSessionOriginTTL remembers the last account that successfully
	// served a Claude conversation so next-day continuations can soft-prefer the
	// origin account or block migration if that origin account was later banned.
	DefaultLongSessionOriginTTL = 7 * 24 * time.Hour

	// DefaultLongSessionTaintAlertDedupeTTL limits ops_alert_events noise to at
	// most one alert per tainted session per day.
	DefaultLongSessionTaintAlertDedupeTTL = 24 * time.Hour

	// Ops error types persisted to ops_error_logs for filterable visibility.
	OpsErrorTypeLongSessionFailoverBlocked   = "long_session_failover_blocked"
	OpsErrorTypeLongSessionTaintedBlocked    = "long_session_tainted_blocked"
	OpsErrorTypeLongSessionDeadOriginBlocked = "long_session_dead_origin_blocked"

	// Stat metric fields tracked in Redis hourly (24h) and daily (7d) buckets.
	LongSessionStatHotBlocked        = "hot_blocked"
	LongSessionStatTaintBlocked      = "taint_blocked"
	LongSessionStatDeadOriginBlocked = "dead_origin_blocked"
	LongSessionStatSoftOriginHit     = "soft_origin_hit"

	// Taint reasons.
	LongSessionTaintReasonUpstream403         = "upstream_403"
	LongSessionTaintReasonUpstreamOrgDisabled = "upstream_org_disabled"
	LongSessionTaintReasonUpstream401Error    = "upstream_401_error"
	LongSessionTaintReasonCyberRefusal        = "cyber_refusal"
	LongSessionTaintReasonRefusalBurst        = "refusal_burst"
)

// LongSessionTaintRecord describes why a conversation was marked tainted.
type LongSessionTaintRecord struct {
	Reason    string `json:"reason"`
	AccountID int64  `json:"account_id,omitempty"`
	APIKeyID  int64  `json:"api_key_id,omitempty"`
	UserID    int64  `json:"user_id,omitempty"`
	MarkedAt  int64  `json:"marked_at"`
}

// LongSessionGuardWindowStats aggregates guard activity over one window.
type LongSessionGuardWindowStats struct {
	HotBlocked        int64 `json:"hot_blocked"`
	TaintBlocked      int64 `json:"taint_blocked"`
	DeadOriginBlocked int64 `json:"dead_origin_blocked"`
	SoftOriginHit     int64 `json:"soft_origin_hit"`
}

// LongSessionGuardStatsResponse is returned by the Ops dashboard endpoint.
type LongSessionGuardStatsResponse struct {
	GroupID   *int64                      `json:"group_id,omitempty"`
	Window24h LongSessionGuardWindowStats `json:"window_24h"`
	Window7d  LongSessionGuardWindowStats `json:"window_7d"`
}

// LongSessionGuardCache backs Scheme A taint markers, Scheme B 7-day origins,
// alert deduplication, and lightweight Ops dashboard counters.
type LongSessionGuardCache interface {
	GetTaint(ctx context.Context, groupID int64, sessionHash string) (*LongSessionTaintRecord, error)
	SetTaint(ctx context.Context, groupID int64, sessionHash string, rec LongSessionTaintRecord, ttl time.Duration) error
	AcquireTaintAlertDedupe(ctx context.Context, groupID int64, sessionHash string, ttl time.Duration) (bool, error)
	GetOriginAccountID(ctx context.Context, groupID int64, sessionHash string) (int64, error)
	SetOriginAccountID(ctx context.Context, groupID int64, sessionHash string, accountID int64, ttl time.Duration) error
	IncrementStat(ctx context.Context, groupID int64, metric string, now time.Time) error
	GetStats(ctx context.Context, groupID int64, now time.Time) (LongSessionGuardWindowStats, LongSessionGuardWindowStats, error)
}

type softOriginAccountContextKey struct{}

// LongSessionGuardKey derives an authenticated-user- and conversation-scoped
// key for persistent Scheme A (14d taint) and Scheme B (7d origin) records.
// It returns "" when metadata does not carry an explicit conversation
// session_id so unrelated users sharing an ephemeral prompt hash can never
// collide or taint each other.
func LongSessionGuardKey(userID int64, metadataUserID string) string {
	if userID <= 0 {
		return ""
	}
	parsed := ParseMetadataUserID(strings.TrimSpace(metadataUserID))
	if parsed == nil {
		return ""
	}
	sessionID := strings.TrimSpace(parsed.SessionID)
	if sessionID == "" || len(sessionID) > maxUserSessionPointerSessionIDLen {
		return ""
	}
	deviceID := strings.TrimSpace(parsed.DeviceID)
	if len(deviceID) > maxUserSessionPointerSessionIDLen {
		deviceID = deviceID[:maxUserSessionPointerSessionIDLen]
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("u:%d|d:%d:%s|s:%d:%s", userID, len(deviceID), deviceID, len(sessionID), sessionID)))
	return hex.EncodeToString(sum[:])
}

// WithSoftOriginAccount attaches a 7-day origin account hint to ctx. Unlike a
// hot sticky binding, a soft origin never fails closed under no-rebind policy:
// if the origin account is rate-limited, disabled for maintenance, or filtered
// out by OS/schedulability rules, selection falls through to normal scheduling.
func WithSoftOriginAccount(ctx context.Context, accountID int64) context.Context {
	if ctx == nil || accountID <= 0 {
		return ctx
	}
	return context.WithValue(ctx, softOriginAccountContextKey{}, accountID)
}

func softOriginAccountFromContext(ctx context.Context) int64 {
	if ctx == nil {
		return 0
	}
	id, _ := ctx.Value(softOriginAccountContextKey{}).(int64)
	if id <= 0 {
		return 0
	}
	return id
}

// LongSessionGuardService coordinates cross-day anti-cascade protection
// (Scheme A taint markers + Scheme B 7-day origin tracking) and lightweight
// Ops observability for Anthropic groups with disable_long_session_failover.
// All cache/lookup errors fail open with WARN logs so normal traffic and
// billing are never disrupted.
type LongSessionGuardService struct {
	cache       LongSessionGuardCache
	accountRepo AccountRepository
	opsRepo     OpsRepository
	nowFn       func() time.Time
}

// NewLongSessionGuardService creates a LongSessionGuardService instance.
func NewLongSessionGuardService(cache LongSessionGuardCache, accountRepo AccountRepository, opsRepo OpsRepository) *LongSessionGuardService {
	return &LongSessionGuardService{
		cache:       cache,
		accountRepo: accountRepo,
		opsRepo:     opsRepo,
		nowFn:       time.Now,
	}
}

func (s *LongSessionGuardService) now() time.Time {
	if s != nil && s.nowFn != nil {
		return s.nowFn()
	}
	return time.Now()
}

// CheckTaint checks whether the conversation carries a Scheme A taint marker.
// Cache errors fail open.
func (s *LongSessionGuardService) CheckTaint(ctx context.Context, groupID *int64, sessionHash string) *LongSessionTaintRecord {
	if s == nil || s.cache == nil {
		return nil
	}
	sessionHash = strings.TrimSpace(sessionHash)
	if sessionHash == "" {
		return nil
	}
	gid := derefGroupID(groupID)
	rec, err := s.cache.GetTaint(ctx, gid, sessionHash)
	if err != nil {
		logger.L().Warn("gateway.long_session_guard_check_taint_failed",
			zap.Int64("group_id", gid),
			zap.String("session", shortSessionHash(sessionHash)),
			zap.Error(err),
		)
		return nil
	}
	return rec
}

// MarkTainted writes a Scheme A taint marker and emits a deduplicated Ops alert
// event so administrators can see newly tainted sessions in the Ops panel.
func (s *LongSessionGuardService) MarkTainted(ctx context.Context, groupID *int64, sessionHash string, rec LongSessionTaintRecord) {
	if s == nil || s.cache == nil {
		return
	}
	sessionHash = strings.TrimSpace(sessionHash)
	if sessionHash == "" {
		return
	}
	gid := derefGroupID(groupID)
	now := s.now()
	if rec.MarkedAt <= 0 {
		rec.MarkedAt = now.Unix()
	}
	if rec.Reason == "" {
		rec.Reason = "unknown"
	}
	if err := s.cache.SetTaint(ctx, gid, sessionHash, rec, DefaultLongSessionTaintTTL); err != nil {
		logger.L().Warn("gateway.long_session_guard_set_taint_failed",
			zap.Int64("group_id", gid),
			zap.String("session", shortSessionHash(sessionHash)),
			zap.String("reason", rec.Reason),
			zap.Error(err),
		)
		return
	}

	acquired, err := s.cache.AcquireTaintAlertDedupe(ctx, gid, sessionHash, DefaultLongSessionTaintAlertDedupeTTL)
	if err != nil {
		logger.L().Warn("gateway.long_session_guard_alert_dedupe_failed",
			zap.Int64("group_id", gid),
			zap.String("session", shortSessionHash(sessionHash)),
			zap.Error(err),
		)
		return
	}
	if !acquired {
		return
	}

	logger.L().Warn("gateway.long_session_tainted",
		zap.Int64("group_id", gid),
		zap.Int64("account_id", rec.AccountID),
		zap.Int64("api_key_id", rec.APIKeyID),
		zap.Int64("user_id", rec.UserID),
		zap.String("reason", rec.Reason),
		zap.String("session", shortSessionHash(sessionHash)),
	)
	s.emitTaintAlertEvent(ctx, now, gid, sessionHash, rec)
}

func (s *LongSessionGuardService) emitTaintAlertEvent(
	ctx context.Context,
	now time.Time,
	groupID int64,
	sessionHash string,
	rec LongSessionTaintRecord,
) {
	if s.opsRepo == nil {
		return
	}
	shortHash := shortSessionHash(sessionHash)
	_, err := s.opsRepo.CreateAlertEvent(ctx, &OpsAlertEvent{
		// RuleID stays 0 so opsNullInt64 stores NULL (ops_alert_events has no FK).
		Severity:    "warning",
		Status:      "firing",
		Title:       fmt.Sprintf("Claude long session tainted (%s, account_id=%d)", rec.Reason, rec.AccountID),
		Description: fmt.Sprintf("Session %s in group %d was tainted (reason=%s, account_id=%d, api_key_id=%d) and will be blocked from migrating to other accounts for 14 days.", shortHash, groupID, rec.Reason, rec.AccountID, rec.APIKeyID),
		Dimensions: map[string]any{
			"source":       "long_session_guard",
			"reason":       rec.Reason,
			"platform":     PlatformAnthropic,
			"group_id":     groupID,
			"account_id":   rec.AccountID,
			"api_key_id":   rec.APIKeyID,
			"user_id":      rec.UserID,
			"session_hash": shortHash,
		},
		FiredAt: now.UTC(),
	})
	if err != nil {
		logger.L().Warn("gateway.long_session_guard_alert_event_failed",
			zap.Int64("group_id", groupID),
			zap.String("session", shortHash),
			zap.Error(err),
		)
	}
}

// RecordOrigin stores the 7-day Scheme B origin account after a successful
// Anthropic forward.
func (s *LongSessionGuardService) RecordOrigin(ctx context.Context, groupID *int64, sessionHash string, accountID int64) {
	if s == nil || s.cache == nil || accountID <= 0 {
		return
	}
	sessionHash = strings.TrimSpace(sessionHash)
	if sessionHash == "" {
		return
	}
	gid := derefGroupID(groupID)
	if err := s.cache.SetOriginAccountID(ctx, gid, sessionHash, accountID, DefaultLongSessionOriginTTL); err != nil {
		logger.L().Warn("gateway.long_session_guard_set_origin_failed",
			zap.Int64("group_id", gid),
			zap.Int64("account_id", accountID),
			zap.String("session", shortSessionHash(sessionHash)),
			zap.Error(err),
		)
	}
}

// ResolveOrigin looks up the 7-day origin account and reports whether that
// origin account is currently in StatusError (banned / permanent auth failure).
// Normal 5h/7d rate limits and manual StatusDisabled maintenance return
// deadOrigin=false so healthy users are not falsely blocked.
func (s *LongSessionGuardService) ResolveOrigin(ctx context.Context, groupID *int64, sessionHash string) (originAccountID int64, deadOrigin bool) {
	if s == nil || s.cache == nil {
		return 0, false
	}
	sessionHash = strings.TrimSpace(sessionHash)
	if sessionHash == "" {
		return 0, false
	}
	gid := derefGroupID(groupID)
	accountID, err := s.cache.GetOriginAccountID(ctx, gid, sessionHash)
	if err != nil {
		logger.L().Warn("gateway.long_session_guard_get_origin_failed",
			zap.Int64("group_id", gid),
			zap.String("session", shortSessionHash(sessionHash)),
			zap.Error(err),
		)
		return 0, false
	}
	if accountID <= 0 {
		return 0, false
	}
	if s.accountRepo == nil {
		return accountID, false
	}
	account, err := s.accountRepo.GetByID(ctx, accountID)
	if err != nil {
		if !errors.Is(err, ErrAccountNotFound) {
			logger.L().Warn("gateway.long_session_guard_lookup_origin_account_failed",
				zap.Int64("group_id", gid),
				zap.Int64("account_id", accountID),
				zap.Error(err),
			)
		}
		return 0, false
	}
	if account == nil {
		return 0, false
	}
	if account.Status == StatusError {
		return accountID, true
	}
	return accountID, false
}

// RecordStat increments the 24h/7d Ops counter for the given metric.
func (s *LongSessionGuardService) RecordStat(ctx context.Context, groupID *int64, metric string) {
	if s == nil || s.cache == nil || strings.TrimSpace(metric) == "" {
		return
	}
	gid := derefGroupID(groupID)
	if err := s.cache.IncrementStat(ctx, gid, metric, s.now()); err != nil {
		logger.L().Warn("gateway.long_session_guard_record_stat_failed",
			zap.Int64("group_id", gid),
			zap.String("metric", metric),
			zap.Error(err),
		)
	}
}

// GetStats returns 24h and 7d guard activity counters for global (groupID nil/0)
// or a specific group.
func (s *LongSessionGuardService) GetStats(ctx context.Context, groupID *int64) (*LongSessionGuardStatsResponse, error) {
	resp := &LongSessionGuardStatsResponse{}
	var gid int64
	if groupID != nil && *groupID > 0 {
		id := *groupID
		gid = id
		resp.GroupID = &id
	}
	if s == nil || s.cache == nil {
		return resp, nil
	}
	w24h, w7d, err := s.cache.GetStats(ctx, gid, s.now())
	if err != nil {
		return nil, err
	}
	resp.Window24h = w24h
	resp.Window7d = w7d
	return resp, nil
}

// ClassifyAnthropicSessionTaint returns a non-empty taint reason when an
// upstream error indicates an Anthropic account ban or permanent auth failure.
// Transient 429/529/5xx errors and first-time OAuth 401 refresh windows return
// false so healthy sessions are never falsely tainted.
func (s *LongSessionGuardService) ClassifyAnthropicSessionTaint(
	ctx context.Context,
	account *Account,
	statusCode int,
	responseBody []byte,
) (string, bool) {
	if account == nil || account.Platform != PlatformAnthropic {
		return "", false
	}
	switch statusCode {
	case http.StatusForbidden:
		return LongSessionTaintReasonUpstream403, true
	case http.StatusBadRequest:
		msg := strings.ToLower(extractUpstreamErrorMessage(responseBody))
		if strings.Contains(msg, "organization has been disabled") {
			return LongSessionTaintReasonUpstreamOrgDisabled, true
		}
		return "", false
	case http.StatusUnauthorized:
		if account.Type != AccountTypeOAuth {
			return LongSessionTaintReasonUpstream401Error, true
		}
		// OAuth 401 sets temp-unschedulable on first hit for token refresh and
		// escalates to StatusError only on repeated/revoked auth failure.
		if s != nil && s.accountRepo != nil && account.ID > 0 {
			fresh, err := s.accountRepo.GetByID(ctx, account.ID)
			if err == nil && fresh != nil && fresh.Status == StatusError {
				return LongSessionTaintReasonUpstream401Error, true
			}
		}
		return "", false
	default:
		return "", false
	}
}
