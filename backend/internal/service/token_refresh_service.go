package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	"github.com/Wei-Shaw/sub2api/internal/pkg/grok"
)

const (
	// tokenRefreshTempUnschedDuration token 刷新重试耗尽后临时不可调度的持续时间
	tokenRefreshTempUnschedDuration = 10 * time.Minute
	// tokenRefreshRetryExhaustedReasonPrefix 标记由后台刷新重试耗尽写入的临时不可调度原因
	tokenRefreshRetryExhaustedReasonPrefix = "token refresh retry exhausted:"
	// defaultTokenRefreshConcurrency 后台单轮刷新的默认最大并发 worker 数，避免单个超时代理阻塞全站刷新
	defaultTokenRefreshConcurrency = 4
)

type tokenRefreshTask struct {
	account   *Account
	refresher TokenRefresher
	executor  OAuthRefreshExecutor
}

// TokenRefreshService OAuth token自动刷新服务
// 定期检查并刷新即将过期的token
type TokenRefreshService struct {
	accountRepo      AccountRepository
	refreshers       []TokenRefresher
	executors        []OAuthRefreshExecutor // 与 refreshers 一一对应的 executor（带 CacheKey）
	refreshPolicy    BackgroundRefreshPolicy
	cfg              *config.TokenRefreshConfig
	cacheInvalidator TokenCacheInvalidator
	schedulerCache   SchedulerCache   // 用于同步更新调度器缓存，解决 token 刷新后缓存不一致问题
	tempUnschedCache TempUnschedCache // 用于清除 Redis 中的临时不可调度缓存
	refreshAPI       *OAuthRefreshAPI // 统一刷新 API

	// OpenAI privacy: 刷新成功后检查并设置 training opt-out
	privacyClientFactory PrivacyClientFactory
	proxyRepo            ProxyRepository

	// Antigravity OAuth: dedicated lock-coordinated refresh path
	antigravityOAuthService *AntigravityOAuthService
	// Grok OAuth: dedicated lock-coordinated refresh path
	grokOAuthService *GrokOAuthService

	// maxConcurrency 后台刷新并发上限；<=0 时使用 defaultTokenRefreshConcurrency
	maxConcurrency int

	stopCh chan struct{}
	wg     sync.WaitGroup
}

// NewTokenRefreshService 创建token刷新服务
func NewTokenRefreshService(
	accountRepo AccountRepository,
	oauthService *OAuthService,
	openaiOAuthService *OpenAIOAuthService,
	cacheInvalidator TokenCacheInvalidator,
	schedulerCache SchedulerCache,
	cfg *config.Config,
	tempUnschedCache TempUnschedCache,
) *TokenRefreshService {
	s := &TokenRefreshService{
		accountRepo:      accountRepo,
		refreshPolicy:    DefaultBackgroundRefreshPolicy(),
		cfg:              &cfg.TokenRefresh,
		cacheInvalidator: cacheInvalidator,
		schedulerCache:   schedulerCache,
		tempUnschedCache: tempUnschedCache,
		stopCh:           make(chan struct{}),
	}

	openAIRefresher := NewOpenAITokenRefresher(openaiOAuthService)

	claudeRefresher := NewClaudeTokenRefresher(oauthService)

	// 注册平台特定的刷新器（TokenRefresher 接口）
	s.refreshers = []TokenRefresher{
		claudeRefresher,
		openAIRefresher,
	}

	// 注册对应的 OAuthRefreshExecutor（带 CacheKey 方法）
	s.executors = []OAuthRefreshExecutor{
		claudeRefresher,
		openAIRefresher,
	}

	return s
}

// SetPrivacyDeps 注入 OpenAI privacy opt-out 所需依赖
func (s *TokenRefreshService) SetPrivacyDeps(factory PrivacyClientFactory, proxyRepo ProxyRepository) {
	s.privacyClientFactory = factory
	s.proxyRepo = proxyRepo
}

// SetRefreshAPI 注入统一的 OAuth 刷新 API
func (s *TokenRefreshService) SetRefreshAPI(api *OAuthRefreshAPI) {
	s.refreshAPI = api
}

// SetRefreshPolicy 注入后台刷新调用侧策略（用于显式化平台/场景差异行为）。
func (s *TokenRefreshService) SetRefreshPolicy(policy BackgroundRefreshPolicy) {
	s.refreshPolicy = policy
}

// SetAntigravityOAuthService wires the dedicated Antigravity OAuth service and
// registers its refresher and executor in lockstep before Start().
func (s *TokenRefreshService) SetAntigravityOAuthService(svc *AntigravityOAuthService) {
	s.antigravityOAuthService = svc
	if svc == nil {
		return
	}
	for _, r := range s.refreshers {
		if _, ok := r.(*AntigravityTokenRefresher); ok {
			return
		}
	}
	agyRefresher := NewAntigravityTokenRefresher(svc)
	s.refreshers = append(s.refreshers, agyRefresher)
	s.executors = append(s.executors, agyRefresher)
}

// SetGrokOAuthService wires the dedicated Grok OAuth service and registers its
// refresher and executor in lockstep before Start().
func (s *TokenRefreshService) SetGrokOAuthService(svc *GrokOAuthService) {
	s.grokOAuthService = svc
	if svc == nil {
		return
	}
	for _, r := range s.refreshers {
		if _, ok := r.(*GrokTokenRefresher); ok {
			return
		}
	}
	grokRefresher := NewGrokTokenRefresher(svc)
	s.refreshers = append(s.refreshers, grokRefresher)
	s.executors = append(s.executors, grokRefresher)
}

// Start 启动后台刷新服务
func (s *TokenRefreshService) Start() {
	if !s.cfg.Enabled {
		slog.Info("token_refresh.service_disabled")
		return
	}

	s.wg.Add(1)
	go s.refreshLoop()

	slog.Info("token_refresh.service_started",
		"check_interval_minutes", s.cfg.CheckIntervalMinutes,
		"refresh_before_expiry_hours", s.cfg.RefreshBeforeExpiryHours,
	)
}

// Stop 停止刷新服务
func (s *TokenRefreshService) Stop() {
	close(s.stopCh)
	s.wg.Wait()
	slog.Info("token_refresh.service_stopped")
}

// refreshLoop 刷新循环
func (s *TokenRefreshService) refreshLoop() {
	defer s.wg.Done()

	// 计算检查间隔
	checkInterval := time.Duration(s.cfg.CheckIntervalMinutes) * time.Minute
	if checkInterval < time.Minute {
		checkInterval = 5 * time.Minute
	}

	ticker := time.NewTicker(checkInterval)
	defer ticker.Stop()

	// 启动时立即执行一次检查
	s.processRefresh()

	for {
		select {
		case <-ticker.C:
			s.processRefresh()
		case <-s.stopCh:
			return
		}
	}
}

// effectiveConcurrency 返回本次刷新循环使用的最大并发数。
func (s *TokenRefreshService) effectiveConcurrency() int {
	if s.maxConcurrency > 0 {
		return s.maxConcurrency
	}
	return defaultTokenRefreshConcurrency
}

// cycleContext 返回与服务 stopCh 绑定的上下文，确保 Stop() 能中断正在进行的刷新与退避。
func (s *TokenRefreshService) cycleContext() (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	if s.stopCh == nil {
		return ctx, cancel
	}
	select {
	case <-s.stopCh:
		cancel()
		return ctx, cancel
	default:
	}
	go func() {
		select {
		case <-s.stopCh:
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, cancel
}

// isTokenRefreshRetryCooldownReason 判断临时不可调度原因是否由后台刷新重试耗尽产生。
// OAuth 401 冷却（如 "OAuth 401: ..."）不匹配，以便后台刷新能够提前恢复账号。
func isTokenRefreshRetryCooldownReason(reason string) bool {
	return strings.HasPrefix(reason, tokenRefreshRetryExhaustedReasonPrefix) ||
		strings.HasPrefix(reason, AntigravityTempUnschedReasonPrefix) ||
		strings.HasPrefix(reason, GrokTempUnschedReasonPrefix)
}

func shouldSkipRefreshDuringRetryCooldown(account *Account, now time.Time) bool {
	if account == nil || account.TempUnschedulableUntil == nil {
		return false
	}
	if !now.Before(*account.TempUnschedulableUntil) {
		return false
	}
	return isTokenRefreshRetryCooldownReason(account.TempUnschedulableReason)
}

// processRefresh 执行一次刷新检查
func (s *TokenRefreshService) processRefresh() {
	ctx, cancel := s.cycleContext()
	defer cancel()

	// 计算刷新窗口
	refreshWindow := time.Duration(s.cfg.RefreshBeforeExpiryHours * float64(time.Hour))

	// 获取所有active状态的账号
	accounts, err := s.listActiveAccounts(ctx)
	if err != nil {
		slog.Error("token_refresh.list_accounts_failed", "error", err)
		return
	}

	now := time.Now()
	totalAccounts := len(accounts)
	oauthAccounts := 0 // 可刷新的OAuth账号数
	needsRefresh := 0  // 需要刷新的账号数
	preSkipped := 0
	tasks := make([]tokenRefreshTask, 0)

	for i := range accounts {
		account := &accounts[i]
		// anthropic/openai, or a marked (agy_v2) antigravity / (grok_v1) grok
		// account while its scheduling switch is on; unmarked rows never.
		if !IsSupportedPlatform(account.Platform) &&
			!IsAntigravityAccountUsable(account.Platform, account.Credentials) &&
			!IsGrokAccountUsable(account.Platform, account.Credentials) {
			preSkipped++
			continue
		}

		// 遍历所有刷新器，找到能处理此账号的
		for idx, refresher := range s.refreshers {
			if !refresher.CanRefresh(account) {
				continue
			}

			oauthAccounts++

			// 检查是否需要刷新
			if !refresher.NeedsRefresh(account, refreshWindow) {
				break // 不需要刷新，跳过
			}

			// 刚因后台刷新重试耗尽进入冷却的账号，在冷却期内跳过重复刷新，避免死代理持续阻塞刷新周期
			if shouldSkipRefreshDuringRetryCooldown(account, now) {
				slog.Debug("token_refresh.skipped_retry_cooldown",
					"account_id", account.ID,
					"platform", account.Platform,
					"until", account.TempUnschedulableUntil.Format(time.RFC3339),
				)
				preSkipped++
				break
			}

			needsRefresh++

			// 获取对应的 executor
			var executor OAuthRefreshExecutor
			if idx < len(s.executors) {
				executor = s.executors[idx]
			}

			tasks = append(tasks, tokenRefreshTask{
				account:   account,
				refresher: refresher,
				executor:  executor,
			})

			// 每个账号只由一个refresher处理
			break
		}
	}

	var refreshedCount, failedCount, skippedCount atomic.Int64
	skippedCount.Store(int64(preSkipped))

	runTask := func(task tokenRefreshTask) {
		if ctx.Err() != nil {
			skippedCount.Add(1)
			return
		}
		if err := s.refreshWithRetry(ctx, task.account, task.refresher, task.executor, refreshWindow); err != nil {
			if errors.Is(err, errRefreshSkipped) || ctx.Err() != nil {
				skippedCount.Add(1)
			} else {
				slog.Warn("token_refresh.account_refresh_failed",
					"account_id", task.account.ID,
					"account_name", task.account.Name,
					"error", err,
				)
				failedCount.Add(1)
			}
			return
		}
		slog.Info("token_refresh.account_refreshed",
			"account_id", task.account.ID,
			"account_name", task.account.Name,
		)
		refreshedCount.Add(1)
	}

	if len(tasks) > 0 {
		workers := s.effectiveConcurrency()
		if workers > len(tasks) {
			workers = len(tasks)
		}
		if workers <= 1 {
			for _, task := range tasks {
				runTask(task)
			}
		} else {
			taskCh := make(chan tokenRefreshTask, len(tasks))
			for _, task := range tasks {
				taskCh <- task
			}
			close(taskCh)

			var wg sync.WaitGroup
			wg.Add(workers)
			for i := 0; i < workers; i++ {
				go func() {
					defer wg.Done()
					for task := range taskCh {
						runTask(task)
					}
				}()
			}
			wg.Wait()
		}
	}

	refreshed := int(refreshedCount.Load())
	failed := int(failedCount.Load())
	skipped := int(skippedCount.Load())

	// 无刷新活动时降级为 Debug，有实际刷新活动时保持 Info
	if needsRefresh == 0 && failed == 0 {
		slog.Debug("token_refresh.cycle_completed",
			"total", totalAccounts, "oauth", oauthAccounts,
			"needs_refresh", needsRefresh, "refreshed", refreshed, "skipped", skipped, "failed", failed)
	} else {
		slog.Info("token_refresh.cycle_completed",
			"total", totalAccounts,
			"oauth", oauthAccounts,
			"needs_refresh", needsRefresh,
			"refreshed", refreshed,
			"skipped", skipped,
			"failed", failed,
		)
	}
}

// listActiveAccounts 获取所有active状态的账号
// 使用ListActive确保刷新所有活跃账号的token（包括临时禁用的）
func (s *TokenRefreshService) listActiveAccounts(ctx context.Context) ([]Account, error) {
	return s.accountRepo.ListActive(ctx)
}

// refreshWithRetry 带重试的刷新
func (s *TokenRefreshService) refreshWithRetry(ctx context.Context, account *Account, refresher TokenRefresher, executor OAuthRefreshExecutor, refreshWindow time.Duration) error {
	if account != nil && account.Platform == PlatformAntigravity && s.antigravityOAuthService != nil {
		return s.refreshAntigravityWithRetry(ctx, account)
	}
	if account != nil && account.Platform == PlatformGrok && s.grokOAuthService != nil {
		return s.refreshGrokWithRetry(ctx, account)
	}
	var lastErr error
	// Recovery decisions (clear a 401 cooldown) are made from the account as
	// this refresh found it before the upstream call; the row re-read after
	// the write may carry a cooldown or error set by another request
	// meanwhile, which this refresh must not clear. The unified API supplies its lock-time read; the fallback path
	// uses a copy of the caller's object.
	startedWith := *account
	maxRetries := s.cfg.MaxRetries
	if maxRetries < 1 {
		maxRetries = 1
	}

	for attempt := 1; attempt <= maxRetries; attempt++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// Keep an in-flight token exchange and its credential write detached
		// from shutdown cancellation so a rotated refresh_token is never lost
		// between upstream exchange and DB persistence.
		attemptCtx := context.WithoutCancel(ctx)
		var newCredentials map[string]any
		var err error

		// 优先使用统一 API（带分布式锁 + DB 重读保护）
		if s.refreshAPI != nil && executor != nil {
			result, refreshErr := s.refreshAPI.RefreshIfNeeded(attemptCtx, account, executor, refreshWindow)
			if refreshErr != nil {
				err = refreshErr
			} else if result.LockHeld {
				// 锁被其他 worker 持有，由调用侧策略决定如何计数
				return s.refreshPolicy.handleLockHeld()
			} else if !result.Refreshed {
				// 已被其他路径刷新，由调用侧策略决定如何计数
				return s.refreshPolicy.handleAlreadyRefreshed()
			} else {
				account = result.Account
				if result.RecoveryBasis != nil {
					startedWith = *result.RecoveryBasis
				}
				_ = result.NewCredentials // 统一 API 已设置 _token_version 并更新 DB，无需重复操作
			}
		} else {
			// 降级：直接调用 refresher（兼容旧路径）
			newCredentials, err = refresher.Refresh(attemptCtx, account)
			if newCredentials != nil {
				newCredentials["_token_version"] = time.Now().UnixMilli()
				account.Credentials = newCredentials // callers read the new token from their object
				if saveErr := s.accountRepo.UpdateCredentials(attemptCtx, account.ID, newCredentials); saveErr != nil {
					return fmt.Errorf("failed to save credentials: %w", saveErr)
				}
				account = rereadAfterCredentialsWrite(attemptCtx, s.accountRepo, account, newCredentials)
			}
		}

		if err == nil {
			s.postRefreshActions(attemptCtx, &startedWith, account)
			return nil
		}

		// 服务停止取消 context 时不重试也不标记临时不可调度
		if ctx.Err() != nil {
			return ctx.Err()
		}

		// 不可重试错误（invalid_grant/invalid_client 等）直接标记 error 状态并返回
		if isNonRetryableRefreshError(err) {
			errorMsg := fmt.Sprintf("Token refresh failed (non-retryable): %v", err)
			if setErr := s.accountRepo.SetError(ctx, account.ID, errorMsg); setErr != nil {
				slog.Error("token_refresh.set_error_status_failed",
					"account_id", account.ID,
					"error", setErr,
				)
			}
			return err
		}

		lastErr = err
		slog.Warn("token_refresh.retry_attempt_failed",
			"account_id", account.ID,
			"attempt", attempt,
			"max_retries", maxRetries,
			"error", err,
		)

		// 如果还有重试机会，等待后重试
		if attempt < maxRetries {
			// 指数退避：2^(attempt-1) * baseSeconds
			backoff := time.Duration(s.cfg.RetryBackoffSeconds) * time.Second * time.Duration(1<<(attempt-1))
			if err := sleepWithContext(ctx, backoff); err != nil {
				return err
			}
		}
	}

	// 可重试错误耗尽：临时标记账号不可调度，避免请求路径反复命中已知失败的账号
	slog.Warn("token_refresh.retry_exhausted",
		"account_id", account.ID,
		"platform", account.Platform,
		"max_retries", maxRetries,
		"error", lastErr,
	)

	// 设置临时不可调度 10 分钟（不标记 error，保持 status=active 让冷却结束后的刷新周期能继续尝试）
	until := time.Now().Add(tokenRefreshTempUnschedDuration)
	reason := fmt.Sprintf("%s %v", tokenRefreshRetryExhaustedReasonPrefix, lastErr)
	if setErr := s.accountRepo.SetTempUnschedulable(ctx, account.ID, until, reason); setErr != nil {
		slog.Warn("token_refresh.set_temp_unschedulable_failed",
			"account_id", account.ID,
			"error", setErr,
		)
	} else {
		slog.Info("token_refresh.temp_unschedulable_set",
			"account_id", account.ID,
			"until", until.Format(time.RFC3339),
		)
	}

	return lastErr
}

// postRefreshActions 刷新成功后的后续动作（清除错误状态、缓存失效、调度器同步等）
//
// startedWith decides which recovery to apply; account is the refreshed one
// (new credentials) used for cache invalidation and follow-up calls.
func (s *TokenRefreshService) postRefreshActions(ctx context.Context, startedWith, account *Account) {
	// 刷新成功后清除临时不可调度状态（处理 OAuth 401 恢复场景）
	if startedWith.TempUnschedulableUntil != nil && time.Now().Before(*startedWith.TempUnschedulableUntil) {
		if clearErr := s.accountRepo.ClearTempUnschedulable(ctx, account.ID); clearErr != nil {
			slog.Warn("token_refresh.clear_temp_unschedulable_failed",
				"account_id", account.ID,
				"error", clearErr,
			)
		} else {
			slog.Info("token_refresh.cleared_temp_unschedulable", "account_id", account.ID)
		}
		// 同步清除 Redis 缓存，避免调度器读到过期的临时不可调度状态
		if s.tempUnschedCache != nil {
			if clearErr := s.tempUnschedCache.DeleteTempUnsched(ctx, account.ID); clearErr != nil {
				slog.Warn("token_refresh.clear_temp_unsched_cache_failed",
					"account_id", account.ID,
					"error", clearErr,
				)
			}
		}
	}
	// 对所有 OAuth 账号调用缓存失效（InvalidateToken 内部根据平台判断是否需要处理）
	if s.cacheInvalidator != nil && account.Type == AccountTypeOAuth {
		if err := s.cacheInvalidator.InvalidateToken(ctx, account); err != nil {
			slog.Warn("token_refresh.invalidate_token_cache_failed",
				"account_id", account.ID,
				"error", err,
			)
		} else {
			slog.Debug("token_refresh.token_cache_invalidated", "account_id", account.ID)
		}
	}
	// 同步更新调度器缓存，确保调度获取的 Account 对象包含最新的 credentials
	// Publish the committed row, not an in-memory object: a rate limit,
	// disable or the clears above may have changed it since it was read, and
	// writing an older object back would undo that for the scheduler.
	if s.schedulerCache != nil {
		committed, readErr := s.accountRepo.GetByID(ctx, account.ID)
		if readErr != nil {
			slog.Warn("token_refresh.sync_scheduler_cache_read_failed",
				"account_id", account.ID,
				"error", readErr,
			)
		} else if err := s.schedulerCache.SetAccount(ctx, committed); err != nil {
			slog.Warn("token_refresh.sync_scheduler_cache_failed",
				"account_id", account.ID,
				"error", err,
			)
		} else {
			slog.Debug("token_refresh.scheduler_cache_synced", "account_id", account.ID)
		}
	}
	// OpenAI OAuth: 刷新成功后，检查是否已设置 privacy_mode，未设置则尝试关闭训练数据共享
	s.ensureOpenAIPrivacy(ctx, account)
}

// refreshAntigravityWithRetry runs background refresh exclusively through
// AntigravityOAuthService.RefreshAccount, strictly enforcing the B7 error
// classification matrix and R2 recovery prefixes.
func (s *TokenRefreshService) refreshAntigravityWithRetry(ctx context.Context, account *Account) error {
	if s.antigravityOAuthService == nil {
		return errRefreshSkipped
	}
	maxRetries := s.cfg.MaxRetries
	if maxRetries < 1 {
		maxRetries = 1
	}
	var lastErr error
	var observedVersion int64
	hasObservedVersion := false
	for attempt := 1; attempt <= maxRetries; attempt++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		attemptCtx := context.WithoutCancel(ctx)
		res, err := s.antigravityOAuthService.RefreshAccount(attemptCtx, account.ID, AntigravityRefreshBackground)
		if err == nil {
			if res.Outcome == AntigravityRefreshOutcomeLockHeld {
				return s.refreshPolicy.handleLockHeld()
			}
			if res.Outcome != AntigravityRefreshOutcomeRefreshed {
				return s.refreshPolicy.handleAlreadyRefreshed()
			}
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}

		var refreshErr *AntigravityRefreshError
		if errors.As(err, &refreshErr) {
			observedVersion = refreshErr.ObservedVersion
			hasObservedVersion = true
		}

		// Local missing secret: rate-limited WARN inside service, skip without error/temp_unsched.
		if errors.Is(err, ErrAntigravityOAuthNotConfigured) || antigravity.IsOAuthErrorKind(err, antigravity.ErrKindNotConfigured) {
			return errRefreshSkipped
		}
		// Switch off or row no longer eligible: silent skip.
		if errors.Is(err, ErrPlatformRetired) || errors.Is(err, ErrAntigravityAccountNotManageable) {
			return errRefreshSkipped
		}
		// Lock unavailable / DB read/persist failure / conflict / canceled: never mark error or temp_unsched (S4).
		if errors.Is(err, ErrAntigravityRefreshLockUnavailable) ||
			errors.Is(err, ErrAntigravityDBReadFailed) ||
			errors.Is(err, ErrAntigravityPersistFailed) ||
			errors.Is(err, ErrAntigravityRefreshInProgress) ||
			antigravity.IsOAuthErrorKind(err, antigravity.ErrKindCanceled) ||
			errors.Is(err, context.Canceled) ||
			errors.Is(err, context.DeadlineExceeded) {
			slog.Warn("token_refresh.antigravity_skipped_non_account_error",
				"account_id", account.ID,
				"error", err,
			)
			return err
		}

		oauthErr, ok := antigravity.AsOAuthError(err)
		if !ok {
			// Only explicitly classified RateLimited / Transient errors enter retry/temp_unsched (S4).
			slog.Warn("token_refresh.antigravity_skipped_unclassified_error",
				"account_id", account.ID,
				"error", err,
			)
			return err
		}

		switch oauthErr.Kind {
		case antigravity.ErrKindAccountAuthRevoked:
			// Permanent revocation was already persisted atomically inside RefreshAccount
			// under lock + _token_version check (B1). Never write SetError unconditionally here.
			return err
		case antigravity.ErrKindClientConfig:
			// Client config error: never mark account error or temp_unsched, no retry.
			slog.Warn("token_refresh.antigravity_client_config_error",
				"account_id", account.ID,
				"oauth_code", oauthErr.OAuthCode,
			)
			return err
		case antigravity.ErrKindRateLimited, antigravity.ErrKindTransient:
			// Retryable upstream failures continue below.
		default:
			return err
		}

		// RateLimited / Transient: retry with backoff, then version-guarded temp_unsched (B1).
		lastErr = err
		slog.Warn("token_refresh.retry_attempt_failed",
			"account_id", account.ID,
			"platform", account.Platform,
			"attempt", attempt,
			"max_retries", maxRetries,
			"error", err,
		)
		if attempt < maxRetries {
			backoff := time.Duration(s.cfg.RetryBackoffSeconds) * time.Second * time.Duration(1<<(attempt-1))
			if err := sleepWithContext(ctx, backoff); err != nil {
				return err
			}
		}
	}

	if hasObservedVersion {
		until := time.Now().Add(tokenRefreshTempUnschedDuration)
		reason := AntigravityTempUnschedReasonPrefix + "retry_exhausted"
		if lastErr != nil {
			if oauthErr, ok := antigravity.AsOAuthError(lastErr); ok {
				reason = AntigravityTempUnschedReasonPrefix + string(oauthErr.Kind)
			}
		}
		if setErr := s.antigravityOAuthService.MarkTempUnschedulableIfVersion(ctx, account.ID, observedVersion, until, reason); setErr != nil {
			slog.Warn("token_refresh.set_temp_unschedulable_failed", "account_id", account.ID, "error", setErr)
		}
	}
	return lastErr
}

// refreshGrokWithRetry runs background refresh exclusively through
// GrokOAuthService.RefreshAccount, preserving rotation safety and error
// classification.
func (s *TokenRefreshService) refreshGrokWithRetry(ctx context.Context, account *Account) error {
	if s.grokOAuthService == nil {
		return errRefreshSkipped
	}
	maxRetries := s.cfg.MaxRetries
	if maxRetries < 1 {
		maxRetries = 1
	}
	var lastErr error
	var observedVersion int64
	hasObservedVersion := false
	for attempt := 1; attempt <= maxRetries; attempt++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		attemptCtx := context.WithoutCancel(ctx)
		res, err := s.grokOAuthService.RefreshAccount(attemptCtx, account.ID, GrokRefreshBackground)
		if err == nil {
			if res.Outcome == GrokRefreshOutcomeLockHeld {
				return s.refreshPolicy.handleLockHeld()
			}
			if res.Outcome != GrokRefreshOutcomeRefreshed {
				return s.refreshPolicy.handleAlreadyRefreshed()
			}
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}

		var refreshErr *GrokRefreshError
		if errors.As(err, &refreshErr) {
			observedVersion = refreshErr.ObservedVersion
			hasObservedVersion = true
		}

		if errors.Is(err, ErrPlatformUnsupported) || errors.Is(err, ErrGrokAccountNotManageable) {
			return errRefreshSkipped
		}
		if errors.Is(err, ErrGrokRefreshLockUnavailable) ||
			errors.Is(err, ErrGrokDBReadFailed) ||
			errors.Is(err, ErrGrokPersistFailed) ||
			errors.Is(err, ErrGrokRefreshInProgress) ||
			grok.IsOAuthErrorKind(err, grok.ErrKindCanceled) ||
			errors.Is(err, context.Canceled) ||
			errors.Is(err, context.DeadlineExceeded) {
			slog.Warn("token_refresh.grok_skipped_non_account_error",
				"account_id", account.ID,
				"error", err,
			)
			return err
		}

		oauthErr, ok := grok.AsOAuthError(err)
		if !ok {
			slog.Warn("token_refresh.grok_skipped_unclassified_error",
				"account_id", account.ID,
				"error", err,
			)
			return err
		}

		switch oauthErr.Kind {
		case grok.ErrKindAccountAuthRevoked:
			// Permanent revocation was already persisted atomically inside RefreshAccount.
			return err
		case grok.ErrKindClientConfig:
			slog.Warn("token_refresh.grok_client_config_error",
				"account_id", account.ID,
				"oauth_code", oauthErr.OAuthCode,
			)
			return err
		case grok.ErrKindRateLimited, grok.ErrKindTransient:
			// Retryable upstream failures continue below.
		default:
			return err
		}

		lastErr = err
		slog.Warn("token_refresh.retry_attempt_failed",
			"account_id", account.ID,
			"platform", account.Platform,
			"attempt", attempt,
			"max_retries", maxRetries,
			"error", err,
		)
		if attempt < maxRetries {
			backoff := time.Duration(s.cfg.RetryBackoffSeconds) * time.Second * time.Duration(1<<(attempt-1))
			if err := sleepWithContext(ctx, backoff); err != nil {
				return err
			}
		}
	}

	if hasObservedVersion {
		until := time.Now().Add(tokenRefreshTempUnschedDuration)
		reason := GrokTempUnschedReasonPrefix + "retry_exhausted"
		if lastErr != nil {
			if oauthErr, ok := grok.AsOAuthError(lastErr); ok {
				reason = GrokTempUnschedReasonPrefix + string(oauthErr.Kind)
			}
		}
		if setErr := s.grokOAuthService.MarkTempUnschedulableIfVersion(ctx, account.ID, observedVersion, until, reason); setErr != nil {
			slog.Warn("token_refresh.set_temp_unschedulable_failed", "account_id", account.ID, "error", setErr)
		}
	}
	return lastErr
}

// errRefreshSkipped 表示刷新被跳过（锁竞争或已被其他路径刷新），不计入 failed 或 refreshed
var errRefreshSkipped = fmt.Errorf("refresh skipped")

// isNonRetryableRefreshError 判断是否为不可重试的刷新错误
// 这些错误通常表示凭证已失效或配置确实缺失，需要用户重新授权
func isNonRetryableRefreshError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	nonRetryable := []string{
		"invalid_grant",         // refresh_token 已失效
		"invalid_refresh_token", // OpenAI refresh_token 已失效
		"invalid_client",        // 客户端配置错误
		"unauthorized_client",   // 客户端未授权
		"access_denied",         // 访问被拒绝
	}
	for _, needle := range nonRetryable {
		if strings.Contains(msg, needle) {
			return true
		}
	}
	return false
}

// ensureOpenAIPrivacy 检查 OpenAI OAuth 账号是否已设置 privacy_mode，
// 未设置则调用 disableOpenAITraining 并持久化结果到 Extra。
func (s *TokenRefreshService) ensureOpenAIPrivacy(ctx context.Context, account *Account) {
	if account.Platform != PlatformOpenAI || account.Type != AccountTypeOAuth {
		return
	}
	if s.privacyClientFactory == nil {
		return
	}
	// 已设置过则跳过
	if account.Extra != nil {
		if _, ok := account.Extra["privacy_mode"]; ok {
			return
		}
	}

	token, _ := account.Credentials["access_token"].(string)
	if token == "" {
		return
	}

	var proxyURL string
	if account.ProxyID != nil && s.proxyRepo != nil {
		if p, err := s.proxyRepo.GetByID(ctx, *account.ProxyID); err == nil && p != nil {
			proxyURL = p.URL()
		}
	}

	mode := disableOpenAITraining(ctx, s.privacyClientFactory, token, proxyURL)
	if mode == "" {
		return
	}

	if err := s.accountRepo.UpdateExtra(ctx, account.ID, map[string]any{"privacy_mode": mode}); err != nil {
		slog.Warn("token_refresh.update_privacy_mode_failed",
			"account_id", account.ID,
			"error", err,
		)
	} else {
		slog.Info("token_refresh.privacy_mode_set",
			"account_id", account.ID,
			"privacy_mode", mode,
		)
	}
}
