package handler

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"go.uber.org/zap"
)

// TempUnscheduler 用于 HandleFailoverError 中同账号重试耗尽后的临时封禁。
// GatewayService 隐式实现此接口。
type TempUnscheduler interface {
	TempUnscheduleRetryableError(ctx context.Context, accountID int64, failoverErr *service.UpstreamFailoverError)
}

// FailoverAction 表示 failover 错误处理后的下一步动作
type FailoverAction int

const (
	// FailoverContinue 继续循环（同账号重试或切换账号，调用方统一 continue）
	FailoverContinue FailoverAction = iota
	// FailoverExhausted 切换次数耗尽（调用方应返回错误响应）
	FailoverExhausted
	// FailoverCanceled context 已取消（调用方应直接 return）
	FailoverCanceled
)

const (
	// maxSameAccountRetries 同账号重试次数上限（针对 RetryableOnSameAccount 错误）
	maxSameAccountRetries = 3
	// sameAccountRetryDelay 同账号重试间隔
	sameAccountRetryDelay = 500 * time.Millisecond
	// singleAccountBackoffDelay 上游 503 后候选账号全部被排除时，
	// 清空排除列表、重新选号前的固定等待时间（每个请求最多一次退避）。
	singleAccountBackoffDelay = 2 * time.Second
)

// FailoverState 跨循环迭代共享的 failover 状态
type FailoverState struct {
	SwitchCount           int
	MaxSwitches           int
	FailedAccountIDs      map[int64]struct{}
	SameAccountRetryCount map[int64]int
	LastFailoverErr       *service.UpstreamFailoverError
	ForceCacheBilling     bool
	// MarketInvalidatedSeen: a candidate was refused because its sharing
	// mode or listing changed.
	MarketInvalidatedSeen bool
	// DisableCrossAccountSwitch permits same-account retries for transient
	// errors but forbids switching to a different account (returning
	// FailoverExhausted instead).
	DisableCrossAccountSwitch bool
	// keptExcluded: candidates excluded for the whole request, also across
	// the 503 backoff that clears FailedAccountIDs: market invalidations,
	// local carpool "devices full" refusals (nothing was sent to either, so
	// a backoff gives them nothing to recover from) and accounts whose
	// upstream refused a retry (UpstreamRefusedRetry).
	keptExcluded map[int64]struct{}
	// backedOff: a 503 backoff cleared the exclusion set and no candidate
	// was attempted since; a second exhaustion then ends the request (with
	// kept exclusions, the set is never empty again, so the "first
	// selection" exit would not stop it).
	backedOff       bool
	hasBoundSession bool
}

// OnlyMarketInvalidated: every failure of this request so far was a market
// invalidation (the HOSTED_ACCOUNT_SHARED check at exhaustion runs only
// then; any other failure keeps its own error).
func (s *FailoverState) OnlyMarketInvalidated() bool {
	return s.MarketInvalidatedSeen && (s.LastFailoverErr == nil || s.LastFailoverErr.MarketInvalidated)
}

// NewFailoverState 创建 failover 状态
func NewFailoverState(maxSwitches int, hasBoundSession bool) *FailoverState {
	return &FailoverState{
		MaxSwitches:           maxSwitches,
		FailedAccountIDs:      make(map[int64]struct{}),
		SameAccountRetryCount: make(map[int64]int),
		hasBoundSession:       hasBoundSession,
	}
}

// HandleFailoverError 处理 UpstreamFailoverError，返回下一步动作。
// 包含：缓存计费判断、同账号重试、临时封禁、切换计数。
func (s *FailoverState) HandleFailoverError(
	ctx context.Context,
	gatewayService TempUnscheduler,
	accountID int64,
	_ string, // platform: kept for callers; no per-platform switch behavior remains
	failoverErr *service.UpstreamFailoverError,
) FailoverAction {
	s.backedOff = false
	if failoverErr.MarketInvalidated {
		// The candidate's sharing mode or listing changed (nothing was
		// sent). Not an account failure: no cache-read billing (the cache is
		// rebuilt at the normal price), no switch counted (each account is
		// excluded for good, so this is bounded by the group size), and an
		// earlier real failure stays the error the client gets.
		s.MarketInvalidatedSeen = true
		if s.LastFailoverErr == nil {
			s.LastFailoverErr = failoverErr
		}
		s.excludeForRequest(accountID)
		logger.FromContext(ctx).Info("gateway.failover_market_invalidated", zap.Int64("account_id", accountID))
		if s.DisableCrossAccountSwitch {
			return FailoverExhausted
		}
		return FailoverContinue
	}
	s.LastFailoverErr = failoverErr

	// 缓存计费判断
	if needForceCacheBilling(s.hasBoundSession, failoverErr) {
		s.ForceCacheBilling = true
	}

	// Local carpool admission refusal (this account's device registry is
	// full; nothing was sent upstream). Matched only by the Go cause, never
	// by message text: a relayed upstream 403/429 with the same wording is a
	// real failure and keeps consuming the switch budget. Each such account
	// is excluded for the whole request, so this is bounded by the group
	// size and does not consume a switch, even once the budget is used up.
	if errors.Is(failoverErr, service.ErrClaudeOAuthCarpoolDevicesFull) {
		s.excludeForRequest(accountID)
		logger.FromContext(ctx).Info("gateway.failover_carpool_devices_full",
			zap.Int64("account_id", accountID),
			zap.Int("switch_count", s.SwitchCount),
			zap.Int("max_switches", s.MaxSwitches),
		)
		if s.DisableCrossAccountSwitch {
			return FailoverExhausted
		}
		return FailoverContinue
	}

	// 同账号重试：对 RetryableOnSameAccount 的临时性错误，先在同一账号上重试
	if failoverErr.RetryableOnSameAccount && s.SameAccountRetryCount[accountID] < maxSameAccountRetries {
		s.SameAccountRetryCount[accountID]++
		logger.FromContext(ctx).Warn("gateway.failover_same_account_retry",
			zap.Int64("account_id", accountID),
			zap.Int("upstream_status", failoverErr.StatusCode),
			zap.Int("same_account_retry_count", s.SameAccountRetryCount[accountID]),
			zap.Int("same_account_retry_max", maxSameAccountRetries),
		)
		if !sleepWithContext(ctx, sameAccountRetryDelay) {
			return FailoverCanceled
		}
		return FailoverContinue
	}

	// 同账号重试用尽，执行临时封禁
	if failoverErr.RetryableOnSameAccount {
		gatewayService.TempUnscheduleRetryableError(ctx, accountID, failoverErr)
	}

	// 加入失败列表
	s.FailedAccountIDs[accountID] = struct{}{}
	// The upstream refused any retry of this request: never resend it to
	// this account, also not after a 503 backoff.
	if failoverErr.UpstreamRefusedRetry {
		s.excludeForRequest(accountID)
	}

	// 检查是否禁止跨号切换或耗尽
	if s.DisableCrossAccountSwitch {
		logger.FromContext(ctx).Info("gateway.failover_cross_account_blocked",
			zap.Int64("account_id", accountID),
			zap.Int("upstream_status", failoverErr.StatusCode),
		)
		return FailoverExhausted
	}
	if s.SwitchCount >= s.MaxSwitches {
		return FailoverExhausted
	}

	// 递增切换计数
	s.SwitchCount++
	logger.FromContext(ctx).Warn("gateway.failover_switch_account",
		zap.Int64("account_id", accountID),
		zap.Int("upstream_status", failoverErr.StatusCode),
		zap.Int("switch_count", s.SwitchCount),
		zap.Int("max_switches", s.MaxSwitches),
	)

	return FailoverContinue
}

// HandleSelectionExhausted 处理选号失败（所有候选账号都在排除列表中）时的退避重试决策。
// 针对上游 503 后候选账号全部被排除的场景（如单账号分组）：
// 清除排除列表、等待退避后重新选号。
//
// 返回 FailoverContinue 时，调用方直接 continue 重新选号。
// 返回 FailoverExhausted 时，调用方应返回错误响应。
// 返回 FailoverCanceled 时，调用方应直接 return。
func (s *FailoverState) HandleSelectionExhausted(ctx context.Context) FailoverAction {
	if s.DisableCrossAccountSwitch {
		return FailoverExhausted
	}
	// A request whose failures were all market invalidations has nothing to
	// back off from; a second exhaustion right after a backoff (no new
	// attempt) ends with the last real error.
	if s.LastFailoverErr != nil && !s.LastFailoverErr.MarketInvalidated && !s.backedOff &&
		s.LastFailoverErr.StatusCode == http.StatusServiceUnavailable &&
		s.SwitchCount <= s.MaxSwitches {

		logger.FromContext(ctx).Warn("gateway.failover_single_account_backoff",
			zap.Duration("backoff_delay", singleAccountBackoffDelay),
			zap.Int("switch_count", s.SwitchCount),
			zap.Int("max_switches", s.MaxSwitches),
		)
		if !sleepWithContext(ctx, singleAccountBackoffDelay) {
			return FailoverCanceled
		}
		logger.FromContext(ctx).Warn("gateway.failover_single_account_retry",
			zap.Int("switch_count", s.SwitchCount),
			zap.Int("max_switches", s.MaxSwitches),
		)
		// Candidates refused for their sharing mode, a full carpool device
		// registry or an upstream "no retry" stay excluded.
		s.FailedAccountIDs = make(map[int64]struct{}, len(s.keptExcluded))
		for id := range s.keptExcluded {
			s.FailedAccountIDs[id] = struct{}{}
		}
		s.backedOff = len(s.keptExcluded) > 0
		return FailoverContinue
	}
	return FailoverExhausted
}

// excludeForRequest excludes the account for the rest of the request,
// including across a 503 backoff.
func (s *FailoverState) excludeForRequest(accountID int64) {
	if s.keptExcluded == nil {
		s.keptExcluded = make(map[int64]struct{})
	}
	s.keptExcluded[accountID] = struct{}{}
	s.FailedAccountIDs[accountID] = struct{}{}
}

// needForceCacheBilling 判断 failover 时是否需要强制缓存计费。
// 粘性会话切换账号、或上游明确标记时，将 input_tokens 转为 cache_read 计费。
func needForceCacheBilling(hasBoundSession bool, failoverErr *service.UpstreamFailoverError) bool {
	return hasBoundSession || (failoverErr != nil && failoverErr.ForceCacheBilling)
}

// sleepWithContext 等待指定时长，返回 false 表示 context 已取消。
func sleepWithContext(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return true
	}
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}
