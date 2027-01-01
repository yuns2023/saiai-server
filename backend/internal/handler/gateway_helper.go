package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"strings"
	"sync"
	"time"

	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

// claudeCodeValidator is a singleton validator for Claude Code client detection
var claudeCodeValidator = service.NewClaudeCodeValidator()

const claudeCodeParsedRequestContextKey = "claude_code_parsed_request"

// SetClaudeCodeClientContext 检查请求是否来自 Claude Code 客户端，并设置到 context 中
// 返回更新后的 context
func SetClaudeCodeClientContext(c *gin.Context, body []byte, parsedReq *service.ParsedRequest) {
	if c == nil || c.Request == nil {
		return
	}
	if parsedReq != nil {
		c.Set(claudeCodeParsedRequestContextKey, parsedReq)
	}

	ua := c.GetHeader("User-Agent")
	clientOS := service.ExtractClaudeClientOSFamily(c.Request.Header)
	// Fast path：非 Claude CLI UA 直接判定 false，避免热路径二次 JSON 反序列化。
	if !claudeCodeValidator.ValidateUserAgent(ua) {
		ctx := service.SetClaudeCodeClient(c.Request.Context(), false)
		if clientOS != "" {
			ctx = service.WithClientOSFamily(ctx, clientOS)
		}
		c.Request = c.Request.WithContext(ctx)
		return
	}

	isClaudeCode := false
	if !strings.Contains(c.Request.URL.Path, "messages") {
		// 与 Validate 行为一致：非 messages 路径 UA 命中即可视为 Claude Code 客户端。
		isClaudeCode = true
	} else {
		// 仅在确认为 Claude CLI 且 messages 路径时再做 body 解析。
		bodyMap := claudeCodeBodyMapFromParsedRequest(parsedReq)
		if bodyMap == nil {
			bodyMap = claudeCodeBodyMapFromContextCache(c)
		}
		if bodyMap == nil && len(body) > 0 {
			_ = json.Unmarshal(body, &bodyMap)
		}
		isClaudeCode = claudeCodeValidator.Validate(c.Request, bodyMap)
	}

	// 更新 request context
	ctx := service.SetClaudeCodeClient(c.Request.Context(), isClaudeCode)
	if clientOS != "" {
		ctx = service.WithClientOSFamily(ctx, clientOS)
	}

	// 仅在确认为 Claude Code 客户端时提取版本号写入 context
	if isClaudeCode {
		if version := claudeCodeValidator.ExtractVersion(ua); version != "" {
			ctx = service.SetClaudeCodeVersion(ctx, version)
		}
	}

	c.Request = c.Request.WithContext(ctx)
}

func claudeCodeBodyMapFromParsedRequest(parsedReq *service.ParsedRequest) map[string]any {
	if parsedReq == nil {
		return nil
	}
	bodyMap := map[string]any{
		"model": parsedReq.Model,
	}
	if parsedReq.System != nil || parsedReq.HasSystem {
		bodyMap["system"] = parsedReq.System
	}
	if parsedReq.MetadataUserID != "" {
		bodyMap["metadata"] = map[string]any{"user_id": parsedReq.MetadataUserID}
	}
	return bodyMap
}

func claudeCodeBodyMapFromContextCache(c *gin.Context) map[string]any {
	if c == nil {
		return nil
	}
	if cached, ok := c.Get(service.OpenAIParsedRequestBodyKey); ok {
		if bodyMap, ok := cached.(map[string]any); ok {
			return bodyMap
		}
	}
	if cached, ok := c.Get(claudeCodeParsedRequestContextKey); ok {
		switch v := cached.(type) {
		case *service.ParsedRequest:
			return claudeCodeBodyMapFromParsedRequest(v)
		case service.ParsedRequest:
			return claudeCodeBodyMapFromParsedRequest(&v)
		}
	}
	return nil
}

// 并发槽位等待相关常量
//
// 性能优化说明：
// 原实现使用固定间隔（100ms）轮询并发槽位，存在以下问题：
// 1. 高并发时频繁轮询增加 Redis 压力
// 2. 固定间隔可能导致多个请求同时重试（惊群效应）
//
// 新实现使用指数退避 + 抖动算法：
// 1. 初始退避 100ms，每次乘以 1.5，最大 2s
// 2. 添加 ±20% 的随机抖动，分散重试时间点
// 3. 减少 Redis 压力，避免惊群效应
const (
	// maxConcurrencyWait 等待并发槽位的最大时间
	maxConcurrencyWait = 30 * time.Second
	// defaultPingInterval 流式响应等待时发送 ping 的默认间隔
	defaultPingInterval = 10 * time.Second
	// initialBackoff 初始退避时间
	initialBackoff = 100 * time.Millisecond
	// backoffMultiplier 退避时间乘数（指数退避）
	backoffMultiplier = 1.5
	// maxBackoff 最大退避时间
	maxBackoff = 2 * time.Second
)

// SSEPingFormat defines the format of SSE ping events for different platforms
type SSEPingFormat string

const (
	// SSEPingFormatClaude is the Claude/Anthropic SSE ping format
	SSEPingFormatClaude SSEPingFormat = "data: {\"type\": \"ping\"}\n\n"
	// SSEPingFormatNone indicates no ping should be sent (e.g., OpenAI has no ping spec)
	SSEPingFormatNone SSEPingFormat = ""
	// SSEPingFormatComment is an SSE comment ping for OpenAI/Codex CLI clients
	SSEPingFormatComment SSEPingFormat = ":\n\n"
)

// slotTypeAPIKey is the ConcurrencyError.SlotType of a request that waited
// in vain because its API key, not its user, was at its concurrency limit.
const slotTypeAPIKey = "api key"

// ConcurrencyError represents a concurrency limit error with context
type ConcurrencyError struct {
	SlotType  string
	IsTimeout bool
}

// concurrencyLimitSlotType names the limit in a client-facing error: the
// SlotType of a ConcurrencyError when err is one, otherwise fallback.
func concurrencyLimitSlotType(err error, fallback string) string {
	var concurrencyErr *ConcurrencyError
	if errors.As(err, &concurrencyErr) && concurrencyErr.SlotType != "" {
		return concurrencyErr.SlotType
	}
	return fallback
}

// concurrencyLimitRetryAfterSeconds is the Retry-After sent with a 429 for
// the user's own concurrency limit (user or API key slot, or the user's wait
// queue). The gateway already waited up to maxConcurrencyWait for a slot, and
// Claude Code otherwise retries at once, re-uploading the whole request body
// about every 30 s; Retry-After 30 spaces those retries out (measured: Claude
// Code waits that long between tries and keeps retrying). It must stay short:
// a long Retry-After makes Claude Code give up after one try.
const concurrencyLimitRetryAfterSeconds = 30

// concurrencyLimitRetryAfter returns the Retry-After seconds for a
// concurrency error, or 0 for none: only a user or API key slot that was
// really full (ConcurrencyError) gets one. Account slots (another account may
// be free on the next try) and slot store failures (no limit was reached)
// keep the bare 429.
func concurrencyLimitRetryAfter(err error, slotType string) int {
	var concurrencyErr *ConcurrencyError
	if !errors.As(err, &concurrencyErr) {
		return 0
	}
	switch concurrencyLimitSlotType(err, slotType) {
	case "user", slotTypeAPIKey:
		return concurrencyLimitRetryAfterSeconds
	}
	return 0
}

// markOpsUserConcurrency marks a user or API Key slot that was really full
// (or its wait timed out) as the user's own limit for Ops. Slot store failures
// arrive here with the same client text and stay platform errors.
func markOpsUserConcurrency(c *gin.Context, err error, slotType string) {
	var concurrencyErr *ConcurrencyError
	if !errors.As(err, &concurrencyErr) {
		// The acquire call itself returned the cancellation of a request the
		// client hung up on: no limit was reached and the slot store did not
		// fail, so Ops records a client disconnect. A store failure (even one
		// that coincides with the hang-up), a ping write error or a deadline
		// keeps its classification.
		if errors.Is(err, context.Canceled) && c != nil && c.Request != nil && errors.Is(c.Request.Context().Err(), context.Canceled) {
			service.MarkOpsClientCanceled(c)
		}
		return
	}
	switch concurrencyLimitSlotType(err, slotType) {
	case "user", slotTypeAPIKey:
		service.MarkOpsUserLimit(c)
	}
}

// slotStoreError: the concurrency slot store failed while acquiring (its
// reason is carried from where the acquire call itself failed, never
// inferred from other errors such as a failed SSE ping write).
type slotStoreError struct{ err error }

func (e *slotStoreError) Error() string { return e.err.Error() }
func (e *slotStoreError) Unwrap() error { return e.err }

// markOpsConcurrencyDependencyFailure marks a slot acquire whose store call
// failed (slotStoreError) as an internal failure for Ops and the public
// availability: its client answer is the same 429 "concurrency limit" text,
// but no limit was reached. Any other error (a ping write to a gone client,
// a missing flusher) stays unmarked, and so does a request the client
// already abandoned.
func markOpsConcurrencyDependencyFailure(c *gin.Context, err error) {
	var storeErr *slotStoreError
	if err == nil || !errors.As(err, &storeErr) || errors.Is(err, context.Canceled) {
		return
	}
	if c != nil && c.Request != nil && c.Request.Context().Err() != nil {
		return
	}
	service.MarkOpsDependencyFailure(c)
}

func (e *ConcurrencyError) Error() string {
	if e.IsTimeout {
		return fmt.Sprintf("timeout waiting for %s concurrency slot", e.SlotType)
	}
	return fmt.Sprintf("%s concurrency limit reached", e.SlotType)
}

// ConcurrencyHelper provides common concurrency slot management for gateway handlers
type ConcurrencyHelper struct {
	concurrencyService *service.ConcurrencyService
	pingFormat         SSEPingFormat
	pingInterval       time.Duration
}

// NewConcurrencyHelper creates a new ConcurrencyHelper
func NewConcurrencyHelper(concurrencyService *service.ConcurrencyService, pingFormat SSEPingFormat, pingInterval time.Duration) *ConcurrencyHelper {
	if pingInterval <= 0 {
		pingInterval = defaultPingInterval
	}
	return &ConcurrencyHelper{
		concurrencyService: concurrencyService,
		pingFormat:         pingFormat,
		pingInterval:       pingInterval,
	}
}

// wrapReleaseOnDone ensures release runs at most once and still triggers on context cancellation.
// 用于避免客户端断开或上游超时导致的并发槽位泄漏。
// 优化：基于 context.AfterFunc 注册回调，避免每请求额外守护 goroutine。
func wrapReleaseOnDone(ctx context.Context, releaseFunc func()) func() {
	if releaseFunc == nil {
		return nil
	}
	var once sync.Once
	var stop func() bool

	release := func() {
		once.Do(func() {
			if stop != nil {
				_ = stop()
			}
			releaseFunc()
		})
	}

	stop = context.AfterFunc(ctx, release)

	return release
}

// IncrementWaitCount increments the wait count for a user
func (h *ConcurrencyHelper) IncrementWaitCount(ctx context.Context, userID int64, maxWait int) (bool, error) {
	return h.concurrencyService.IncrementWaitCount(ctx, userID, maxWait)
}

// DecrementWaitCount decrements the wait count for a user
func (h *ConcurrencyHelper) DecrementWaitCount(ctx context.Context, userID int64) {
	h.concurrencyService.DecrementWaitCount(ctx, userID)
}

// IncrementAccountWaitCount increments the wait count for an account
func (h *ConcurrencyHelper) IncrementAccountWaitCount(ctx context.Context, accountID int64, maxWait int) (bool, error) {
	return h.concurrencyService.IncrementAccountWaitCount(ctx, accountID, maxWait)
}

// DecrementAccountWaitCount decrements the wait count for an account
func (h *ConcurrencyHelper) DecrementAccountWaitCount(ctx context.Context, accountID int64) {
	h.concurrencyService.DecrementAccountWaitCount(ctx, accountID)
}

// UserSlot is the user, and for API-key requests the key, whose concurrency
// a request occupies. Every request holds one slot of each.
type UserSlot struct {
	UserID            int64
	Concurrency       int
	APIKeyID          int64 // 0 = no per-key slot
	APIKeyConcurrency int
}

func userSlotOf(subject middleware2.AuthSubject) UserSlot {
	return UserSlot{
		UserID:            subject.UserID,
		Concurrency:       subject.Concurrency,
		APIKeyID:          subject.APIKeyID,
		APIKeyConcurrency: subject.APIKeyConcurrency,
	}
}

func (h *ConcurrencyHelper) acquireUserSlot(ctx context.Context, slot UserSlot) (*service.AcquireResult, error) {
	return h.concurrencyService.AcquireUserAPIKeySlot(ctx, slot.UserID, slot.Concurrency, slot.APIKeyID, slot.APIKeyConcurrency)
}

// TryAcquireUserSlot 尝试立即获取用户（及 API Key）并发槽位。
// 返回值: (releaseFunc, acquired, error)；未获取时 apiKeyFull 表示是 key 已满。
func (h *ConcurrencyHelper) TryAcquireUserSlot(ctx context.Context, slot UserSlot) (release func(), acquired bool, apiKeyFull bool, err error) {
	result, err := h.acquireUserSlot(ctx, slot)
	if err != nil {
		return nil, false, false, err
	}
	if !result.Acquired {
		return nil, false, result.APIKeyFull, nil
	}
	return result.ReleaseFunc, true, false, nil
}

// TryAcquireAccountSlot 尝试立即获取账号并发槽位。
// 返回值: (releaseFunc, acquired, error)
func (h *ConcurrencyHelper) TryAcquireAccountSlot(ctx context.Context, accountID int64, maxConcurrency int) (func(), bool, error) {
	result, err := h.concurrencyService.AcquireAccountSlot(ctx, accountID, maxConcurrency)
	if err != nil {
		return nil, false, err
	}
	if !result.Acquired {
		return nil, false, nil
	}
	return result.ReleaseFunc, true, nil
}

// AcquireUserSlotWithWait acquires a user concurrency slot, waiting if necessary.
// For streaming requests, sends ping events during the wait.
// streamStarted is updated if streaming response has begun.
// A timeout returns a ConcurrencyError whose SlotType names the limit that
// blocked the last attempt ("user" or "api key").
func (h *ConcurrencyHelper) AcquireUserSlotWithWait(c *gin.Context, slot UserSlot, isStream bool, streamStarted *bool) (func(), error) {
	return h.waitForAcquire(c, "user", func(ctx context.Context) (*service.AcquireResult, error) {
		return h.acquireUserSlot(ctx, slot)
	}, maxConcurrencyWait, isStream, streamStarted, true)
}

// AcquireAccountSlotWithWait acquires an account concurrency slot, waiting if necessary.
// For streaming requests, sends ping events during the wait.
// streamStarted is updated if streaming response has begun.
func (h *ConcurrencyHelper) AcquireAccountSlotWithWait(c *gin.Context, accountID int64, maxConcurrency int, isStream bool, streamStarted *bool) (func(), error) {
	ctx := c.Request.Context()

	// Try to acquire immediately
	releaseFunc, acquired, err := h.TryAcquireAccountSlot(ctx, accountID, maxConcurrency)
	if err != nil {
		return nil, &slotStoreError{err: err}
	}

	if acquired {
		return releaseFunc, nil
	}

	// Need to wait - handle streaming ping if needed
	return h.waitForSlotWithPing(c, "account", accountID, maxConcurrency, isStream, streamStarted)
}

// waitForSlotWithPing waits for a concurrency slot, sending ping events for streaming requests.
// streamStarted pointer is updated when streaming begins (for proper error handling by caller).
func (h *ConcurrencyHelper) waitForSlotWithPing(c *gin.Context, slotType string, id int64, maxConcurrency int, isStream bool, streamStarted *bool) (func(), error) {
	return h.waitForSlotWithPingTimeout(c, slotType, id, maxConcurrency, maxConcurrencyWait, isStream, streamStarted, false)
}

// waitForSlotWithPingTimeout waits for a concurrency slot with a custom timeout.
func (h *ConcurrencyHelper) waitForSlotWithPingTimeout(c *gin.Context, slotType string, id int64, maxConcurrency int, timeout time.Duration, isStream bool, streamStarted *bool, tryImmediate bool) (func(), error) {
	return h.waitForAcquire(c, slotType, func(ctx context.Context) (*service.AcquireResult, error) {
		if slotType == "user" {
			return h.concurrencyService.AcquireUserSlot(ctx, id, maxConcurrency)
		}
		return h.concurrencyService.AcquireAccountSlot(ctx, id, maxConcurrency)
	}, timeout, isStream, streamStarted, tryImmediate)
}

// waitForAcquire retries acquire with backoff until it succeeds or timeout.
func (h *ConcurrencyHelper) waitForAcquire(c *gin.Context, slotType string, acquire func(context.Context) (*service.AcquireResult, error), timeout time.Duration, isStream bool, streamStarted *bool, tryImmediate bool) (func(), error) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), timeout)
	defer cancel()

	blockedBy := slotType
	acquireSlot := func() (*service.AcquireResult, error) {
		result, err := acquire(ctx)
		if err != nil {
			// The slot store itself failed (not a full slot).
			return result, &slotStoreError{err: err}
		}
		if !result.Acquired {
			blockedBy = slotType
			if result.APIKeyFull {
				blockedBy = slotTypeAPIKey
			}
		}
		return result, err
	}

	if tryImmediate {
		result, err := acquireSlot()
		if err != nil {
			return nil, err
		}
		if result.Acquired {
			return result.ReleaseFunc, nil
		}
	}

	// Determine if ping is needed (streaming + ping format defined)
	needPing := isStream && h.pingFormat != ""

	var flusher http.Flusher
	if needPing {
		var ok bool
		flusher, ok = c.Writer.(http.Flusher)
		if !ok {
			return nil, fmt.Errorf("streaming not supported")
		}
	}

	// Only create ping ticker if ping is needed
	var pingCh <-chan time.Time
	if needPing {
		pingTicker := time.NewTicker(h.pingInterval)
		defer pingTicker.Stop()
		pingCh = pingTicker.C
	}

	backoff := initialBackoff
	timer := time.NewTimer(backoff)
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil, &ConcurrencyError{
				SlotType:  blockedBy,
				IsTimeout: true,
			}

		case <-pingCh:
			// Send ping to keep connection alive
			if !*streamStarted {
				c.Header("Content-Type", "text/event-stream")
				c.Header("Cache-Control", "no-cache")
				c.Header("Connection", "keep-alive")
				c.Header("X-Accel-Buffering", "no")
				*streamStarted = true
			}
			if _, err := fmt.Fprint(c.Writer, string(h.pingFormat)); err != nil {
				return nil, err
			}
			flusher.Flush()

		case <-timer.C:
			// Try to acquire slot
			result, err := acquireSlot()
			if err != nil {
				// The wait ran out during this attempt: report it like the
				// ctx.Done branch so the blocking limit is not lost.
				if ctx.Err() != nil {
					return nil, &ConcurrencyError{SlotType: blockedBy, IsTimeout: true}
				}
				return nil, err
			}

			if result.Acquired {
				return result.ReleaseFunc, nil
			}
			backoff = nextBackoff(backoff)
			timer.Reset(backoff)
		}
	}
}

// AcquireAccountSlotForWaitPlan waits for the lease class of the plan: a
// market buyer plan re-acquires only a buyer lease (total < C and buyers <
// C - R); every other plan waits exactly like AcquireAccountSlotWithWaitTimeout.
func (h *ConcurrencyHelper) AcquireAccountSlotForWaitPlan(c *gin.Context, plan *service.AccountWaitPlan, isStream bool, streamStarted *bool) (func(), error) {
	if plan == nil {
		return nil, errors.New("missing wait plan")
	}
	if plan.AccountID <= 0 {
		return nil, errors.New("missing wait plan account id")
	}
	if !plan.Market.IsBuyer() {
		return h.AcquireAccountSlotWithWaitTimeout(c, plan.AccountID, plan.MaxConcurrency, plan.Timeout, isStream, streamStarted)
	}
	market := plan.Market
	return h.waitForAcquire(c, "account", func(ctx context.Context) (*service.AcquireResult, error) {
		res, err := h.concurrencyService.AcquireAccountBuyerSlot(ctx, plan.AccountID, market.Concurrency, market.BuyerMaxConcurrency)
		if err == nil && res != nil && res.Acquired {
			// The final admission checks this exact lease is still held.
			market.LeaseID = res.LeaseID
		}
		return res, err
	}, plan.Timeout, isStream, streamStarted, true)
}

// AcquireAccountSlotWithWaitTimeout acquires an account slot with a custom timeout (keeps SSE ping).
func (h *ConcurrencyHelper) AcquireAccountSlotWithWaitTimeout(c *gin.Context, accountID int64, maxConcurrency int, timeout time.Duration, isStream bool, streamStarted *bool) (func(), error) {
	return h.waitForSlotWithPingTimeout(c, "account", accountID, maxConcurrency, timeout, isStream, streamStarted, true)
}

// nextBackoff 计算下一次退避时间
// 性能优化：使用指数退避 + 随机抖动，避免惊群效应
// current: 当前退避时间
// 返回值：下一次退避时间（100ms ~ 2s 之间）
func nextBackoff(current time.Duration) time.Duration {
	// 指数退避：当前时间 * 1.5
	next := time.Duration(float64(current) * backoffMultiplier)
	if next > maxBackoff {
		next = maxBackoff
	}
	// 添加 ±20% 的随机抖动（jitter 范围 0.8 ~ 1.2）
	// 抖动可以分散多个请求的重试时间点，避免同时冲击 Redis
	jitter := 0.8 + rand.Float64()*0.4
	jittered := time.Duration(float64(next) * jitter)
	if jittered < initialBackoff {
		return initialBackoff
	}
	if jittered > maxBackoff {
		return maxBackoff
	}
	return jittered
}
