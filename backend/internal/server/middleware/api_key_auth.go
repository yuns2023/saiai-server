package middleware

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

// NewAPIKeyAuthMiddleware 创建 API Key 认证中间件
func NewAPIKeyAuthMiddleware(apiKeyService *service.APIKeyService, subscriptionService *service.SubscriptionService, inputModeration *service.InputModerationService, cfg *config.Config) APIKeyAuthMiddleware {
	return APIKeyAuthMiddleware(apiKeyAuthWithSubscription(apiKeyService, subscriptionService, inputModeration, cfg))
}

// apiKeyAuthWithSubscription API Key认证中间件（支持订阅验证）
//
// 中间件职责分为两层：
//   - 鉴权（Authentication）：验证 Key 有效性、用户状态、IP 限制 —— 始终执行
//   - 计费执行（Billing Enforcement）：过期/配额/订阅/余额检查 —— skipBilling 时整块跳过
//
// /v1/usage 端点只需鉴权，不需要计费执行（允许过期/配额耗尽的 Key 查询自身用量）。
func apiKeyAuthWithSubscription(apiKeyService *service.APIKeyService, subscriptionService *service.SubscriptionService, inputModeration *service.InputModerationService, cfg *config.Config) gin.HandlerFunc {
	return func(c *gin.Context) {
		isUsageLookup := c.Request.URL.Path == "/v1/usage"
		if isUsageLookup {
			c.Header("Cache-Control", "no-store")
			c.Header("Pragma", "no-cache")
			c.Writer.Header().Add("Vary", "Authorization")
			c.Writer.Header().Add("Vary", "X-API-Key")
		}

		// ── 1. 提取 API Key ──────────────────────────────────────────

		queryKey := strings.TrimSpace(c.Query("key"))
		queryApiKey := strings.TrimSpace(c.Query("api_key"))
		if queryKey != "" || queryApiKey != "" {
			AbortWithError(c, 400, "api_key_in_query_deprecated", "API key in query parameter is deprecated. Please use Authorization header instead.")
			return
		}

		// 尝试从Authorization header中提取API key (Bearer scheme)
		authHeader := c.GetHeader("Authorization")
		var apiKeyString string

		if authHeader != "" {
			// 验证Bearer scheme
			parts := strings.SplitN(authHeader, " ", 2)
			if len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") {
				apiKeyString = strings.TrimSpace(parts[1])
			}
		}

		// 如果Authorization header中没有，尝试从x-api-key header中提取
		if apiKeyString == "" {
			apiKeyString = c.GetHeader("x-api-key")
		}

		// 如果x-api-key header中没有，尝试从x-goog-api-key header中提取（Gemini CLI兼容）
		if apiKeyString == "" {
			apiKeyString = c.GetHeader("x-goog-api-key")
		}

		// 如果所有header都没有API key
		if apiKeyString == "" {
			service.MarkOpsLocalAuthRejected(c, service.OpsLocalAuthAPIKeyRequired)
			markNoRetry(c)
			AbortWithError(c, 401, "API_KEY_REQUIRED", "API key is required in Authorization header (Bearer scheme), x-api-key header, or x-goog-api-key header")
			return
		}

		// ── 2. 验证 Key 存在 ─────────────────────────────────────────

		apiKey, err := apiKeyService.GetByKey(c.Request.Context(), apiKeyString)
		if err != nil {
			if errors.Is(err, service.ErrAPIKeyNotFound) {
				if !errors.Is(err, service.ErrAPIKeyAuthDataIncomplete) {
					service.MarkOpsLocalAuthRejected(c, service.OpsLocalAuthInvalidAPIKey)
					markNoRetry(c)
				}
				abortInvalidAPIKey(c)
				return
			}
			AbortWithError(c, 500, "INTERNAL_ERROR", "Failed to validate API key")
			return
		}

		// ── 3. 基础鉴权（始终执行） ─────────────────────────────────

		// disabled / 未知状态 → 无条件拦截（expired 和 quota_exhausted 留给计费阶段）
		if !apiKey.IsActive() &&
			apiKey.Status != service.StatusAPIKeyExpired &&
			apiKey.Status != service.StatusAPIKeyQuotaExhausted {
			markOpsDisabledAPIKey(c, apiKey)
			markNoRetry(c)
			AbortWithError(c, 401, "API_KEY_DISABLED", service.ClientBrandFromGin(c).APIKeyDisabledMessage(apiKey.Status))
			return
		}

		// 检查 IP 限制（白名单/黑名单）
		// 注意：错误信息故意模糊，避免暴露具体的 IP 限制机制
		if len(apiKey.IPWhitelist) > 0 || len(apiKey.IPBlacklist) > 0 {
			clientIP := ip.GetTrustedClientIP(c)
			allowed, _ := ip.CheckIPRestrictionWithCompiledRules(clientIP, apiKey.CompiledIPWhitelist, apiKey.CompiledIPBlacklist)
			if !allowed {
				AbortWithError(c, 403, "ACCESS_DENIED", "Access denied")
				return
			}
		}

		// 检查关联的用户
		if apiKey.User == nil {
			markNoRetry(c)
			AbortWithError(c, 401, "USER_NOT_FOUND", "User associated with API key not found")
			return
		}

		// 检查用户状态
		if !apiKey.User.IsActive() {
			// Preserve the already-validated identity for Ops attribution. The
			// request is still aborted and no downstream handler treats it as auth.
			c.Set(string(ContextKeyAPIKey), apiKey)
			c.Set(string(ContextKeyUser), AuthSubject{
				UserID:      apiKey.User.ID,
				Concurrency: apiKey.User.Concurrency,
			})
			c.Set(string(ContextKeyUserRole), apiKey.User.Role)
			if apiKey.User.ID > 0 && apiKey.User.ID == apiKey.UserID && apiKey.User.Status == service.StatusDisabled {
				service.MarkOpsLocalAuthRejected(c, service.OpsLocalAuthUserInactive)
			}
			markNoRetry(c)
			AbortWithError(c, 401, "USER_INACTIVE", "User account is not active")
			return
		}
		// Write identity before moderation enforcement so ops logs can attribute
		// cooldown rejections to the authenticated user and key.
		c.Set(string(ContextKeyAPIKey), apiKey)
		c.Set(string(ContextKeyUser), AuthSubject{
			UserID:            apiKey.User.ID,
			Concurrency:       apiKey.User.Concurrency,
			APIKeyID:          apiKey.ID,
			APIKeyConcurrency: apiKey.MaxConcurrency,
		})
		c.Set(string(ContextKeyUserRole), apiKey.User.Role)
		ctx := service.WithAccountUserID(service.WithTrustedUser(c.Request.Context(), apiKey.User.IsTrusted), apiKey.UserID)
		c.Request = c.Request.WithContext(service.WithAccountAPIKeyID(ctx, apiKey.ID))
		smartSwitch := smartSwitchRequest(c, apiKey) && cfg.RunMode != config.RunModeSimple
		setGroupContext(c, apiKey.Group)
		// Disabling a group must stop every API-key route for already-issued
		// keys as well as new key bindings. In particular, do not let usage or
		// bootstrap metadata remain available for a disabled group.
		if !smartSwitch && apiKey.GroupID != nil && (apiKey.Group == nil || !apiKey.Group.IsActive()) {
			AbortWithError(c, 403, "GROUP_INACTIVE", service.ClientBrandFromGin(c).APIKeyGroupInactiveMessage())
			return
		}
		if !smartSwitch && apiKey.Group != nil && !apiKey.User.MeetsRequiredLevel(apiKey.Group.RequiredLevel) {
			AbortWithError(c, 403, "USER_LEVEL_REQUIRED", "Your current access level does not permit this group")
			return
		}

		if inputModeration != nil && !apiKey.User.IsAdmin() {
			blockedUntil, riskErr := inputModeration.GetActiveCooldown(c.Request.Context(), apiKey.User.ID)
			if riskErr != nil {
				AbortWithError(c, 500, "INPUT_MODERATION_CHECK_FAILED", "Failed to validate user risk state")
				return
			}
			if blockedUntil != nil {
				retryAfter := int(time.Until(*blockedUntil).Seconds())
				if retryAfter < 1 {
					retryAfter = 1
				}
				c.Header("Retry-After", strconv.Itoa(retryAfter))
				// The user's own moderation cooldown (a business limit for Ops).
				service.MarkOpsUserLimit(c)
				AbortWithError(c, 429, "INPUT_MODERATION_COOLDOWN", "User access is temporarily suspended")
				return
			}
		}

		// 基础鉴权已通过 → 立即写入 identity context，让后续计费阶段任何 abort
		// 路径（INSUFFICIENT_BALANCE / API_KEY_EXPIRED / API_KEY_QUOTA_EXHAUSTED /
		// SUBSCRIPTION_* / USAGE_LIMIT_EXCEEDED）都能被 ops_error_logger 归因到具体用户。

		// ── 4. SimpleMode → early return ─────────────────────────────

		if cfg.RunMode == config.RunModeSimple && !isUsageLookup {
			_ = apiKeyService.TouchLastUsed(c.Request.Context(), apiKey.ID)
			c.Next()
			return
		}

		// ── 5. 加载订阅（订阅模式时始终加载） ───────────────────────

		// skipBilling: /v1/usage 只需鉴权，跳过所有计费执行
		skipBilling := isUsageLookup || isNativeChatDeliveryLookup(c, cfg)
		if !isUsageLookup && skipBilling && (apiKey.Status == service.StatusAPIKeyExpired || apiKey.IsExpired()) {
			AbortWithError(c, 403, "API_KEY_EXPIRED", "API key 已过期")
			return
		}

		if smartSwitch {
			selected, ok := applySmartSwitch(c, apiKey, apiKeyService, subscriptionService, cfg)
			if !ok {
				return
			}
			apiKey = selected
		}
		var subscription *service.UserSubscription
		isSubscriptionType := apiKey.Group != nil && apiKey.Group.IsSubscriptionType()

		if isSubscriptionType && subscriptionService != nil {
			sub, _ := GetSubscriptionFromContext(c)
			var subErr error
			if sub == nil {
				sub, subErr = subscriptionService.GetActiveSubscription(c.Request.Context(), apiKey.User.ID, apiKey.Group.ID)
			}
			if subErr != nil {
				if !skipBilling {
					AbortWithError(c, 403, "SUBSCRIPTION_NOT_FOUND", "No active subscription found for this group")
					return
				}
				// skipBilling: 订阅不存在也放行，handler 会返回可用的数据
			} else {
				subscription = sub
			}
		}

		// ── 6. 计费执行（skipBilling 时整块跳过） ────────────────────

		if !skipBilling {
			// Key 状态检查
			switch apiKey.Status {
			case service.StatusAPIKeyQuotaExhausted:
				abortAPIKeyQuotaExhausted(c)
				return
			case service.StatusAPIKeyExpired:
				AbortWithError(c, 403, "API_KEY_EXPIRED", service.ClientBrandFromGin(c).APIKeyExpiredMessage(apiKeyExpiredMessage))
				return
			}

			// 运行时过期/配额检查（即使状态是 active，也要检查时间和用量）
			if apiKey.IsExpired() {
				AbortWithError(c, 403, "API_KEY_EXPIRED", service.ClientBrandFromGin(c).APIKeyExpiredMessage(apiKeyExpiredMessage))
				return
			}
			if apiKey.IsQuotaExhausted() {
				abortAPIKeyQuotaExhausted(c)
				return
			}

			// 订阅模式：验证订阅限额
			if subscription != nil {
				needsMaintenance, validateErr := subscriptionService.ValidateAndCheckLimits(subscription, apiKey.Group)
				if validateErr != nil {
					code := "SUBSCRIPTION_INVALID"
					status := 403
					if errors.Is(validateErr, service.ErrFiveHourLimitExceeded) ||
						errors.Is(validateErr, service.ErrDailyLimitExceeded) ||
						errors.Is(validateErr, service.ErrWeeklyLimitExceeded) ||
						errors.Is(validateErr, service.ErrMonthlyLimitExceeded) {
						code = "USAGE_LIMIT_EXCEEDED"
						status = 429
					}
					markNoRetry(c)
					AbortWithError(c, status, code, service.ClientBrandFromGin(c).LimitErrorMessage(validateErr))
					return
				}

				// 窗口维护异步化（不阻塞请求）
				if needsMaintenance {
					maintenanceCopy := *subscription
					subscriptionService.DoWindowMaintenance(&maintenanceCopy)
				}
			} else {
				// 非订阅模式 或 订阅模式但 subscriptionService 未注入：回退到余额检查
				if apiKey.User.Balance <= 0 && !apiKey.Group.HostedChargeFree() {
					markNoRetry(c)
					AbortWithError(c, 403, "INSUFFICIENT_BALANCE", service.ClientBrandFromGin(c).InsufficientAccountBalanceMessage("Insufficient account balance"))
					return
				}
			}
		}

		// ── 7. 计费检查通过 → 写入 subscription context + TouchLastUsed → Next ─

		if subscription != nil {
			c.Set(string(ContextKeySubscription), subscription)
		}
		_ = apiKeyService.TouchLastUsed(c.Request.Context(), apiKey.ID)

		c.Next()
	}
}

// invalidCodexAPIKeyMessage is the original Responses-route text;
// invalidCodexAPIKeyMessageFor returns it when the site is unbranded.
const invalidCodexAPIKeyMessage = "API key 无效或已删除，请更新 SAIAI Key 后重新初始化 Codex。"

func invalidCodexAPIKeyMessageFor(brand service.ClientBrand) string {
	if !brand.Customized() {
		return invalidCodexAPIKeyMessage
	}
	key := "API Key"
	if brand.Name() != "" {
		key = brand.Name() + " Key"
	}
	step := "重新初始化 Codex"
	if brand.SetupCommand() != "" {
		step = "重新运行 " + brand.SetupCommand()
	}
	return "API key 无效或已删除，请更新 " + key + " 后" + step + "。"
}

func abortInvalidAPIKey(c *gin.Context) {
	path := c.Request.URL.Path
	if path == "/v1/responses" || strings.HasPrefix(path, "/v1/responses/") ||
		path == "/responses" || strings.HasPrefix(path, "/responses/") {
		message := invalidCodexAPIKeyMessageFor(service.ClientBrandFromGin(c))
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
			"code": "INVALID_API_KEY", "message": message,
			"error": gin.H{"code": "INVALID_API_KEY", "type": "authentication_error", "message": message},
		})
		return
	}
	AbortWithError(c, http.StatusUnauthorized, "INVALID_API_KEY", service.ClientBrandFromGin(c).InvalidAPIKeyMessage())
}

// Codex treats an unrecognized HTTP 429 as RetryLimit and discards its message.
// A spent local Key's total quota cannot recover through request retries. Use
// HTTP 403 and the OpenAI error envelope on Responses routes, including
// compaction and WebSocket handshakes. Keep the legacy fields for existing callers
// and Ops attribution, and leave other protocols' responses unchanged. Codex may
// still reconnect at the stream layer, but its final error retains this message.
func abortAPIKeyQuotaExhausted(c *gin.Context) {
	const code = "API_KEY_QUOTA_EXHAUSTED"
	const message = "API key 额度已用完，请联系管理员调整额度或更换 API key。"
	service.MarkOpsUserLimit(c)
	markNoRetry(c)
	path := c.Request.URL.Path
	if path == "/v1/responses" || strings.HasPrefix(path, "/v1/responses/") ||
		path == "/responses" || strings.HasPrefix(path, "/responses/") {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
			"code":    code,
			"message": message,
			"error": gin.H{
				"code":    code,
				"type":    "permission_error",
				"message": message,
			},
		})
		return
	}
	AbortWithError(c, http.StatusTooManyRequests, code, service.ClientBrandFromGin(c).APIKeyQuotaExhaustedMessage(apiKeyQuotaExhaustedMessage))
}

// The original API key texts of the generation routes; a customized site
// gets the ClientBrand replacements. The skipBilling expiry check and the
// Responses-route quota text (Codex only) keep their original wording.
const (
	apiKeyExpiredMessage        = "API key 已过期"
	apiKeyQuotaExhaustedMessage = "API key 额度已用完"
)

// Delivering an admitted turn must remain possible after its debit exhausts
// balance/quota. Normal authentication, user/IP checks and the handler's
// user/Key/group/owner checks still apply. Never exempt generation endpoints.
func isNativeChatDeliveryLookup(c *gin.Context, cfg *config.Config) bool {
	if cfg == nil || !cfg.Gateway.OpenAIChatEnabled || !cfg.Gateway.OpenAIChatUpdatesEnabled {
		return false
	}
	if c.Request.Method == http.MethodPost {
		return c.Request.URL.Path == "/chatgpt/backend-api/f/conversation/resume"
	}
	if c.Request.Method != http.MethodGet {
		return false
	}
	switch c.FullPath() {
	case "/chatgpt/backend-api/celsius/ws/user", "/chatgpt/backend-api/saiai/chat-updates",
		"/chatgpt/backend-api/conversation/:conversation_id", "/chatgpt/backend-api/conversations/:conversation_id",
		"/chatgpt/backend-api/conversations/search",
		"/chatgpt/backend-api/conversations/:conversation_id/messages", "/chatgpt/backend-api/files/download/:file_id",
		"/chatgpt/backend-api/estuary/content":
		return true
	}
	return false
}

// GetAPIKeyFromContext 从上下文中获取API key
func GetAPIKeyFromContext(c *gin.Context) (*service.APIKey, bool) {
	value, exists := c.Get(string(ContextKeyAPIKey))
	if !exists {
		return nil, false
	}
	apiKey, ok := value.(*service.APIKey)
	return apiKey, ok
}

// GetSubscriptionFromContext 从上下文中获取订阅信息
func GetSubscriptionFromContext(c *gin.Context) (*service.UserSubscription, bool) {
	value, exists := c.Get(string(ContextKeySubscription))
	if !exists {
		return nil, false
	}
	subscription, ok := value.(*service.UserSubscription)
	return subscription, ok
}

func setGroupContext(c *gin.Context, group *service.Group) {
	if !service.IsGroupContextValid(group) {
		return
	}
	if existing, ok := c.Request.Context().Value(ctxkey.Group).(*service.Group); ok && existing != nil && existing.ID == group.ID && service.IsGroupContextValid(existing) {
		return
	}
	ctx := context.WithValue(c.Request.Context(), ctxkey.Group, group)
	c.Request = c.Request.WithContext(ctx)
}

// markOpsDisabledAPIKey preserves attribution only for a known local disabled
// state with a consistent loaded identity. It grants no access: callers abort.
// The public Key API writes "inactive"; older/internal callers use "disabled".
func markOpsDisabledAPIKey(c *gin.Context, apiKey *service.APIKey) {
	if apiKey == nil || (apiKey.Status != "inactive" && apiKey.Status != service.StatusAPIKeyDisabled) ||
		apiKey.ID <= 0 || apiKey.User == nil || apiKey.User.ID <= 0 || apiKey.User.ID != apiKey.UserID {
		return
	}
	c.Set(string(ContextKeyAPIKey), apiKey)
	c.Set(string(ContextKeyUser), AuthSubject{UserID: apiKey.User.ID, Concurrency: apiKey.User.Concurrency})
	c.Set(string(ContextKeyUserRole), apiKey.User.Role)
	service.MarkOpsLocalAuthRejected(c, service.OpsLocalAuthAPIKeyDisabled)
}
