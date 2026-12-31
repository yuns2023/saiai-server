package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	"github.com/Wei-Shaw/sub2api/internal/pkg/httpclient"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/singleflight"
)

type UsageLogRepository interface {
	// Create creates a usage log and returns whether it was actually inserted.
	// inserted is false when the insert was skipped due to conflict (idempotent retries).
	Create(ctx context.Context, log *UsageLog) (inserted bool, err error)
	GetByID(ctx context.Context, id int64) (*UsageLog, error)
	Delete(ctx context.Context, id int64) error

	ListByUser(ctx context.Context, userID int64, params pagination.PaginationParams) ([]UsageLog, *pagination.PaginationResult, error)
	ListByAPIKey(ctx context.Context, apiKeyID int64, params pagination.PaginationParams) ([]UsageLog, *pagination.PaginationResult, error)
	ListByAccount(ctx context.Context, accountID int64, params pagination.PaginationParams) ([]UsageLog, *pagination.PaginationResult, error)

	ListByUserAndTimeRange(ctx context.Context, userID int64, startTime, endTime time.Time) ([]UsageLog, *pagination.PaginationResult, error)
	ListByAPIKeyAndTimeRange(ctx context.Context, apiKeyID int64, startTime, endTime time.Time) ([]UsageLog, *pagination.PaginationResult, error)
	ListByAccountAndTimeRange(ctx context.Context, accountID int64, startTime, endTime time.Time) ([]UsageLog, *pagination.PaginationResult, error)
	ListByModelAndTimeRange(ctx context.Context, modelName string, startTime, endTime time.Time) ([]UsageLog, *pagination.PaginationResult, error)

	GetAccountWindowStats(ctx context.Context, accountID int64, startTime time.Time) (*usagestats.AccountStats, error)
	GetAccountTodayStats(ctx context.Context, accountID int64) (*usagestats.AccountStats, error)

	// Admin dashboard stats
	GetDashboardStats(ctx context.Context) (*usagestats.DashboardStats, error)
	GetUsageTrendWithFilters(ctx context.Context, startTime, endTime time.Time, granularity string, userID, apiKeyID, accountID, groupID int64, model string, requestType *int16, stream *bool, billingType *int8, sessionID, platform string) ([]usagestats.TrendDataPoint, error)
	GetModelStatsWithFilters(ctx context.Context, startTime, endTime time.Time, userID, apiKeyID, accountID, groupID int64, requestType *int16, stream *bool, billingType *int8, sessionID, platform string) ([]usagestats.ModelStat, error)
	GetEndpointStatsWithFilters(ctx context.Context, startTime, endTime time.Time, userID, apiKeyID, accountID, groupID int64, model string, requestType *int16, stream *bool, billingType *int8, sessionID, platform string) ([]usagestats.EndpointStat, error)
	GetUpstreamEndpointStatsWithFilters(ctx context.Context, startTime, endTime time.Time, userID, apiKeyID, accountID, groupID int64, model string, requestType *int16, stream *bool, billingType *int8, sessionID, platform string) ([]usagestats.EndpointStat, error)
	GetGroupStatsWithFilters(ctx context.Context, startTime, endTime time.Time, userID, apiKeyID, accountID, groupID int64, requestType *int16, stream *bool, billingType *int8, sessionID, platform string) ([]usagestats.GroupStat, error)
	GetUserBreakdownStats(ctx context.Context, startTime, endTime time.Time, dim usagestats.UserBreakdownDimension, limit int) ([]usagestats.UserBreakdownItem, error)
	GetAllGroupUsageSummary(ctx context.Context, todayStart time.Time) ([]usagestats.GroupUsageSummary, error)
	GetAPIKeyUsageTrend(ctx context.Context, startTime, endTime time.Time, granularity string, limit int) ([]usagestats.APIKeyUsageTrendPoint, error)
	GetUserUsageTrend(ctx context.Context, startTime, endTime time.Time, granularity string, limit int) ([]usagestats.UserUsageTrendPoint, error)
	GetUserSpendingRanking(ctx context.Context, startTime, endTime time.Time, limit int, sort usagestats.SpendingRankingSort) (*usagestats.UserSpendingRankingResponse, error)
	GetBatchUserUsageStats(ctx context.Context, userIDs []int64, startTime, endTime time.Time) (map[int64]*usagestats.BatchUserUsageStats, error)
	GetBatchAPIKeyUsageStats(ctx context.Context, apiKeyIDs []int64, startTime, endTime time.Time) (map[int64]*usagestats.BatchAPIKeyUsageStats, error)

	// User dashboard stats
	GetUserDashboardStats(ctx context.Context, userID int64) (*usagestats.UserDashboardStats, error)
	GetAPIKeyDashboardStats(ctx context.Context, apiKeyID int64) (*usagestats.UserDashboardStats, error)
	// GetAPIKeyAuthoritativeUsage reads an API key's resale mode and limit
	// fields authoritatively by primary key (found=false when the row is
	// missing). A resale key has a non-nil ResaleRate.
	GetAPIKeyAuthoritativeUsage(ctx context.Context, apiKeyID int64) (*usagestats.APIKeyAuthoritativeUsage, error)
	// GetAPIKeyResaleUsage returns a resale key's buyer-facing summaries and
	// per-model stats (computed from usage_logs.buyer_cost over rows with a
	// non-null resale_rate).
	GetAPIKeyResaleUsage(ctx context.Context, apiKeyID int64, startTime, endTime time.Time) (*usagestats.ResaleBuyerUsage, error)
	// ListAPIKeyResaleRecords returns one page of a resale key's buyer-visible
	// rows (resale_rate IS NOT NULL) plus the total count.
	ListAPIKeyResaleRecords(ctx context.Context, apiKeyID int64, startTime, endTime time.Time, limit, offset int) ([]UsageLog, int64, error)
	GetUserUsageTrendByUserID(ctx context.Context, userID int64, startTime, endTime time.Time, granularity string) ([]usagestats.TrendDataPoint, error)
	GetUserModelStats(ctx context.Context, userID int64, startTime, endTime time.Time) ([]usagestats.ModelStat, error)
	GetUserDashboardStatsWithFilters(ctx context.Context, userID, apiKeyID, groupID int64) (*usagestats.UserDashboardStats, error)

	// Admin usage listing/stats
	ListWithFilters(ctx context.Context, params pagination.PaginationParams, filters usagestats.UsageLogFilters) ([]UsageLog, *pagination.PaginationResult, error)
	GetGlobalStats(ctx context.Context, startTime, endTime time.Time) (*usagestats.UsageStats, error)
	GetStatsWithFilters(ctx context.Context, filters usagestats.UsageLogFilters) (*usagestats.UsageStats, error)

	// Account stats
	GetAccountUsageStats(ctx context.Context, accountID int64, startTime, endTime time.Time) (*usagestats.AccountUsageStatsResponse, error)

	// Aggregated stats (optimized)
	GetUserStatsAggregated(ctx context.Context, userID int64, startTime, endTime time.Time) (*usagestats.UsageStats, error)
	GetUserStatsAggregatedWithFilters(ctx context.Context, userID, apiKeyID, groupID int64, startTime, endTime time.Time) (*usagestats.UsageStats, error)
	GetAPIKeyStatsAggregated(ctx context.Context, apiKeyID int64, startTime, endTime time.Time) (*usagestats.UsageStats, error)
	GetAccountStatsAggregated(ctx context.Context, accountID int64, startTime, endTime time.Time) (*usagestats.UsageStats, error)
	GetModelStatsAggregated(ctx context.Context, modelName string, startTime, endTime time.Time) (*usagestats.UsageStats, error)
	GetDailyStatsAggregated(ctx context.Context, userID int64, startTime, endTime time.Time) ([]map[string]any, error)
}

type accountWindowStatsBatchReader interface {
	GetAccountWindowStatsBatch(ctx context.Context, accountIDs []int64, startTime time.Time) (map[int64]*usagestats.AccountStats, error)
}

// apiUsageCache 缓存从 Anthropic API 获取的使用率数据（utilization, resets_at）
// 同时支持缓存错误响应（负缓存），防止 429 等错误导致的重试风暴
type apiUsageCache struct {
	response  *ClaudeUsageResponse
	err       error // 非 nil 表示缓存的错误（负缓存）
	timestamp time.Time
}

// windowStatsCache 缓存从本地数据库查询的窗口统计（requests, tokens, cost）
type windowStatsCache struct {
	stats     *WindowStats
	timestamp time.Time
}

const (
	apiCacheTTL             = 3 * time.Minute
	apiErrorCacheTTL        = 1 * time.Minute        // 负缓存 TTL：429 等错误缓存 1 分钟
	apiQueryMaxJitter       = 800 * time.Millisecond // 用量查询最大随机延迟
	windowStatsCacheTTL     = 1 * time.Minute
	openAIProbeCacheTTL     = 10 * time.Minute
	openAICodexProbeVersion = "0.104.0"
	// codexWhamUsageURL is Codex's control-plane usage endpoint.
	codexWhamUsageURL = "https://chatgpt.com/backend-api/wham/usage"

	passiveUsageAntigravityQuotaKey        = "passive_usage_antigravity_quota"
	passiveUsageAntigravitySampledAtKey    = "passive_usage_antigravity_sampled_at"
	passiveUsageAntigravityTokenVersionKey = "passive_usage_antigravity_token_version"
	passiveUsageAntigravityAuthVersionKey  = "passive_usage_antigravity_auth_version"
	antigravityAuthVersionCredentialKey    = "_auth_version"
)

// antigravityUsageCache caches Antigravity active quota responses (or safe error codes).
type antigravityUsageCache struct {
	info      *AntigravityQuotaInfo
	errCode   string
	timestamp time.Time
}

// UsageCache 封装账户使用量相关的缓存
type UsageCache struct {
	apiCache          sync.Map           // accountID -> *apiUsageCache
	windowStatsCache  sync.Map           // accountID -> *windowStatsCache
	apiFlight         singleflight.Group // 防止同一账号的并发请求击穿缓存（Anthropic）
	openAIProbeCache  sync.Map           // accountID -> time.Time
	antigravityCache  sync.Map           // "accountID:tokenVersion" -> *antigravityUsageCache
	antigravityEpoch  sync.Map           // accountID -> uint64 (bumped on reauth)
	antigravityFlight singleflight.Group // namespace: "antigravity_usage:<accountID>:<tokenVersion>"
	grokCache         sync.Map           // "accountID:tokenVersion" -> *grokUsageCache
	grokEpoch         sync.Map           // accountID -> uint64 (bumped on reauth)
	grokFlight        singleflight.Group // namespace: "grok_usage:<accountID>:<tokenVersion>"
}

// InvalidateAntigravityUsageCache bumps the account's epoch and removes all
// cached quota entries for that account (I16 / S6).
func (c *UsageCache) InvalidateAntigravityUsageCache(accountID int64) {
	if c == nil {
		return
	}
	var next uint64 = 1
	if cur, ok := c.antigravityEpoch.Load(accountID); ok {
		if v, ok := cur.(uint64); ok {
			next = v + 1
		}
	}
	c.antigravityEpoch.Store(accountID, next)
	prefix := fmt.Sprintf("%d:", accountID)
	c.antigravityCache.Range(func(k, _ any) bool {
		if ks, ok := k.(string); ok && strings.HasPrefix(ks, prefix) {
			c.antigravityCache.Delete(k)
		}
		return true
	})
}

const antigravityMaxCacheEntries = 1024

func (c *UsageCache) storeAntigravityCacheEntry(accountID int64, cacheKey string, entry *antigravityUsageCache, now time.Time) {
	if c == nil || entry == nil {
		return
	}
	prefix := fmt.Sprintf("%d:", accountID)
	count := 0
	c.antigravityCache.Range(func(k, v any) bool {
		ks, ok := k.(string)
		if !ok {
			return true
		}
		if strings.HasPrefix(ks, prefix) && ks != cacheKey {
			c.antigravityCache.Delete(k)
			return true
		}
		count++
		return true
	})
	if count >= antigravityMaxCacheEntries {
		c.antigravityCache.Range(func(k, v any) bool {
			e, ok := v.(*antigravityUsageCache)
			if !ok {
				c.antigravityCache.Delete(k)
				return true
			}
			age := now.Sub(e.timestamp)
			if (e.errCode != "" && age >= apiErrorCacheTTL) || (e.info != nil && age >= apiCacheTTL) {
				c.antigravityCache.Delete(k)
			}
			return true
		})
	}
	c.antigravityCache.Store(cacheKey, entry)
}

func (c *UsageCache) antigravityAccountEpoch(accountID int64) uint64 {
	if c == nil {
		return 0
	}
	if cur, ok := c.antigravityEpoch.Load(accountID); ok {
		if v, ok := cur.(uint64); ok {
			return v
		}
	}
	return 0
}

// NewUsageCache 创建 UsageCache 实例
func NewUsageCache() *UsageCache {
	return &UsageCache{}
}

// WindowStats 窗口期统计
//
// cost: 账号口径费用（total_cost * account_rate_multiplier）
// standard_cost: 标准费用（total_cost，不含倍率）
// user_cost: 用户/API Key 口径费用（actual_cost，受分组倍率影响）
type WindowStats struct {
	Requests     int64   `json:"requests"`
	Tokens       int64   `json:"tokens"`
	Cost         float64 `json:"cost"`
	StandardCost float64 `json:"standard_cost"`
	UserCost     float64 `json:"user_cost"`

	// 托管分组（metered_cost 非空）的请求数与折算用量；托管行账号成本为 0，用户实扣为托管服务费（免费托管为 0）。
	HostedRequests int64   `json:"hosted_requests"`
	HostedCost     float64 `json:"hosted_cost"`

	// 订阅折算收入（元，按分组当前统计倍率）与未配置倍率的订阅消耗（$）。仅管理员账号视图使用。
	SubscriptionRevenue             float64 `json:"subscription_revenue"`
	SubscriptionRevenueUnpricedCost float64 `json:"subscription_revenue_unpriced_cost"`

	// 实收拆分（$，不含托管行）：管理员“实收” = BalanceCost + SubscriptionRevenue。
	BalanceCost      float64 `json:"balance_cost"`
	SubscriptionCost float64 `json:"subscription_cost"`
	UnclassifiedCost float64 `json:"unclassified_cost"`
}

// UsageProgress 使用量进度
type UsageProgress struct {
	Utilization      float64      `json:"utilization"`            // 使用率百分比 (0-100+，100表示100%)
	ResetsAt         *time.Time   `json:"resets_at"`              // 重置时间
	RemainingSeconds int          `json:"remaining_seconds"`      // 距重置剩余秒数
	WindowStats      *WindowStats `json:"window_stats,omitempty"` // 窗口期统计（从窗口开始到当前的使用量）
	// WindowStatsRolling 表示上游重置时间缺失，WindowStats 退回到滚动窗口（now-5h / now-7d）。
	WindowStatsRolling bool `json:"window_stats_rolling,omitempty"`
	// StandardCostUSD 本窗口 [reset-窗口长度, now) 的平台用量（标准价，所有用户）；窗口无效时为空。
	StandardCostUSD *float64 `json:"standard_cost_usd,omitempty"`
	// EstimatedCapacityUSD 按标准价折算的整窗口额度估算（平台外使用会使其偏低）；未知时为空。
	EstimatedCapacityUSD *float64 `json:"estimated_capacity_usd,omitempty"`
	// EstimateSampledAt 估算所用用量采样的时间（可能早于当前，账号空闲时不再更新）。
	EstimateSampledAt *time.Time `json:"estimate_sampled_at,omitempty"`
	// WindowRestart 本窗口统计的重新计数点（上游中途清零但重置时间未变；自动识别或管理员手动）。
	// 存在时 WindowStats / StandardCostUSD / 估算都从该时间起算。仅管理员视图使用。
	WindowRestart *QuotaWindowRestartInfo `json:"window_restart,omitempty"`
}

// AntigravityQuotaBucket represents a single Antigravity quota bucket.
// Pointer fields distinguish unknown (nil) from a real 0 (I17).
type AntigravityQuotaBucket struct {
	BucketID          string     `json:"bucket_id"`
	DisplayName       string     `json:"display_name"`
	Window            string     `json:"window"`
	RemainingFraction *float64   `json:"remaining_fraction,omitempty"`
	Utilization       *float64   `json:"utilization,omitempty"`
	ResetsAt          *time.Time `json:"resets_at,omitempty"`
	RemainingSeconds  *int       `json:"remaining_seconds,omitempty"`
}

// AntigravityQuotaGroup groups Antigravity quota buckets preserving upstream order.
type AntigravityQuotaGroup struct {
	DisplayName string                   `json:"display_name"`
	Description string                   `json:"description,omitempty"`
	Buckets     []AntigravityQuotaBucket `json:"buckets"`
}

// AntigravityQuotaInfo carries structured Antigravity quota summary data.
type AntigravityQuotaInfo struct {
	Description string                  `json:"description,omitempty"`
	Groups      []AntigravityQuotaGroup `json:"groups"`
}

// UsageInfo 账号使用量信息
type UsageInfo struct {
	Source         string                `json:"source,omitempty"`           // "passive" or "active"
	UpdatedAt      *time.Time            `json:"updated_at,omitempty"`       // 更新时间
	FiveHour       *UsageProgress        `json:"five_hour"`                  // 5小时窗口
	SevenDay       *UsageProgress        `json:"seven_day,omitempty"`        // 7天窗口
	SevenDaySonnet *UsageProgress        `json:"seven_day_sonnet,omitempty"` // 7天Sonnet窗口
	SevenDayFable  *UsageProgress        `json:"seven_day_fable,omitempty"`  // 7天Fable窗口
	Antigravity    *AntigravityQuotaInfo `json:"antigravity,omitempty"`
	Grok           *GrokQuotaInfo        `json:"grok,omitempty"`

	// 获取 usage 时的错误信息（降级返回，而非 500）
	Error string `json:"error,omitempty"`
}

// ClaudeUsageWindow is a single utilization window returned by the Anthropic
// OAuth usage endpoint. Utilization is expressed as a percentage (0-100).
type ClaudeUsageWindow struct {
	Utilization float64 `json:"utilization"`
	ResetsAt    string  `json:"resets_at"`
}

// ClaudeUsageLimit is the generalized limit shape used by newer Anthropic
// OAuth usage responses. Model-scoped windows such as Fable are no longer
// guaranteed to have a dedicated top-level field.
type ClaudeUsageLimit struct {
	Kind     string   `json:"kind"`
	Percent  *float64 `json:"percent"`
	ResetsAt string   `json:"resets_at"`
	IsActive *bool    `json:"is_active"`
	Scope    struct {
		Model struct {
			ID          *string `json:"id"`
			DisplayName string  `json:"display_name"`
		} `json:"model"`
	} `json:"scope"`
}

// ClaudeUsageResponse Anthropic API返回的usage结构
type ClaudeUsageResponse struct {
	FiveHour                ClaudeUsageWindow  `json:"five_hour"`
	SevenDay                ClaudeUsageWindow  `json:"seven_day"`
	SevenDaySonnet          ClaudeUsageWindow  `json:"seven_day_sonnet"`
	SevenDayOverageIncluded *ClaudeUsageWindow `json:"seven_day_overage_included"`
	Limits                  []ClaudeUsageLimit `json:"limits"`
}

// ClaudeUsageFetchOptions 包含获取 Claude 用量数据所需的所有选项
type ClaudeUsageFetchOptions struct {
	AccessToken          string       // OAuth access token
	ProxyURL             string       // 代理 URL（可选）
	AccountID            int64        // 账号 ID（用于 TLS 指纹选择）
	EnableTLSFingerprint bool         // 是否启用 TLS 指纹伪装
	Fingerprint          *Fingerprint // 缓存的指纹信息（User-Agent 等）
}

// ClaudeUsageFetcher fetches usage data from Anthropic OAuth API
type ClaudeUsageFetcher interface {
	FetchUsage(ctx context.Context, accessToken, proxyURL string) (*ClaudeUsageResponse, error)
	// FetchUsageWithOptions 使用完整选项获取用量数据，支持 TLS 指纹和自定义 User-Agent
	FetchUsageWithOptions(ctx context.Context, opts *ClaudeUsageFetchOptions) (*ClaudeUsageResponse, error)
}

// AccountUsageService 账号使用量查询服务
type AccountUsageService struct {
	accountRepo             AccountRepository
	usageLogRepo            UsageLogRepository
	usageFetcher            ClaudeUsageFetcher
	cache                   *UsageCache
	identityCache           IdentityCache
	rateLimits              *RateLimitService
	codexTransport          codexControlTransport
	antigravityOAuthService *AntigravityOAuthService
	grokOAuthService        *GrokOAuthService
	// whamUsageURL overrides codexWhamUsageURL in tests.
	whamUsageURL string
}

// SetAntigravityOAuthService wires the Antigravity OAuth service for active
// quota queries (read-only, never refreshes credentials).
func (s *AccountUsageService) SetAntigravityOAuthService(svc *AntigravityOAuthService) {
	if s != nil {
		s.antigravityOAuthService = svc
	}
}

// InvalidateAntigravityUsageCache clears cached Antigravity quota entries for accountID.
func (s *AccountUsageService) InvalidateAntigravityUsageCache(accountID int64) {
	if s != nil && s.cache != nil {
		s.cache.InvalidateAntigravityUsageCache(accountID)
	}
}

// SetCodexTransport enables the opt-in Codex TLS identity for the Codex usage
// refresh (a GET /backend-api/wham/usage control-plane request).
func (s *AccountUsageService) SetCodexTransport(cfg *config.Config, upstream HTTPUpstream) {
	if s != nil {
		s.codexTransport = codexControlTransport{cfg: cfg, upstream: upstream}
	}
}

// SetRateLimitService shares the Codex usage write fence with reset
// reconciliation.
func (s *AccountUsageService) SetRateLimitService(rateLimits *RateLimitService) {
	if s != nil {
		s.rateLimits = rateLimits
	}
}

// NewAccountUsageService 创建AccountUsageService实例
func NewAccountUsageService(
	accountRepo AccountRepository,
	usageLogRepo UsageLogRepository,
	usageFetcher ClaudeUsageFetcher,
	cache *UsageCache,
	identityCache IdentityCache,
) *AccountUsageService {
	return &AccountUsageService{
		accountRepo:   accountRepo,
		usageLogRepo:  usageLogRepo,
		usageFetcher:  usageFetcher,
		cache:         cache,
		identityCache: identityCache,
	}
}

// GetUsage 获取账号使用量
// OAuth账号: 调用Anthropic API获取真实数据（需要profile scope），API响应缓存10分钟，窗口统计缓存1分钟
// Setup Token账号: 根据session_window推算5h窗口，7d数据不可用（没有profile scope）
// API Key账号: 不支持usage查询
func (s *AccountUsageService) GetUsage(ctx context.Context, accountID int64) (*UsageInfo, error) {
	account, err := s.accountRepo.GetByID(ctx, accountID)
	if err != nil {
		return nil, fmt.Errorf("get account failed: %w", err)
	}
	if account.Platform == PlatformAntigravity {
		return s.getAntigravityUsage(ctx, account)
	}
	if account.Platform == PlatformGrok {
		return s.getGrokUsage(ctx, account)
	}
	if platformErr := ValidateSupportedPlatform(account.Platform); platformErr != nil {
		return nil, platformErr
	}

	if account.Platform == PlatformOpenAI && account.Type == AccountTypeOAuth {
		return s.getOpenAIUsage(ctx, account)
	}

	// 只有oauth类型账号可以通过API获取usage（有profile scope）
	if account.CanGetUsage() {
		var apiResp *ClaudeUsageResponse
		// fresh 表示本次（可能与并发请求共享的）flight 真的请求了上游并成功；缓存命中可能早于账号出错，不算恢复证据
		fresh := false
		// observedAt 是这份 usage 实际从上游取到的时间（缓存命中时早于现在）
		var observedAt time.Time

		// 1. 检查缓存（成功响应 3 分钟 / 错误响应 1 分钟）
		if cached, ok := s.cache.apiCache.Load(accountID); ok {
			if cache, ok := cached.(*apiUsageCache); ok {
				age := time.Since(cache.timestamp)
				if cache.err != nil && age < apiErrorCacheTTL {
					// 负缓存命中：返回缓存的错误，避免重试风暴
					return nil, cache.err
				}
				if cache.response != nil && age < apiCacheTTL {
					apiResp, observedAt = cache.response, cache.timestamp
				}
			}
		}

		// 2. 如果没有有效缓存，通过 singleflight 从 API 获取（防止并发击穿）
		if apiResp == nil {
			// 随机延迟：打散多账号并发请求，避免同一时刻大量相同 TLS 指纹请求
			// 触发上游反滥用检测。延迟范围 0~800ms，仅在缓存未命中时生效。
			jitter := time.Duration(rand.Int64N(int64(apiQueryMaxJitter)))
			select {
			case <-time.After(jitter):
			case <-ctx.Done():
				return nil, ctx.Err()
			}

			flightKey := fmt.Sprintf("usage:%d", accountID)
			result, flightErr, _ := s.cache.apiFlight.Do(flightKey, func() (any, error) {
				// 再次检查缓存（可能在等待 singleflight 期间被其他请求填充）
				if cached, ok := s.cache.apiCache.Load(accountID); ok {
					if cache, ok := cached.(*apiUsageCache); ok {
						age := time.Since(cache.timestamp)
						if cache.err != nil && age < apiErrorCacheTTL {
							return nil, cache.err
						}
						if cache.response != nil && age < apiCacheTTL {
							return oauthUsageFlightResult{resp: cache.response, observedAt: cache.timestamp}, nil
						}
					}
				}
				resp, fetchErr := s.fetchOAuthUsageRaw(ctx, account)
				if fetchErr != nil {
					// 负缓存：缓存错误响应，防止后续请求重复触发 429
					s.cache.apiCache.Store(accountID, &apiUsageCache{
						err:       fetchErr,
						timestamp: time.Now(),
					})
					return nil, fetchErr
				}
				// 缓存成功响应
				fetchedAt := time.Now()
				s.cache.apiCache.Store(accountID, &apiUsageCache{
					response:  resp,
					timestamp: fetchedAt,
				})
				return oauthUsageFlightResult{resp: resp, fresh: true, observedAt: fetchedAt}, nil
			})
			if flightErr != nil {
				return nil, flightErr
			}
			flight, _ := result.(oauthUsageFlightResult)
			apiResp, fresh, observedAt = flight.resp, flight.fresh, flight.observedAt
		}

		// 3. 构建 UsageInfo（每次都重新计算 RemainingSeconds）
		now := time.Now()
		usage := s.buildUsageInfo(apiResp, &now)

		// 4. 将主动查询结果同步到被动缓存（并评估 5h 阈值），下次 passive 加载即为最新值。
		// 必须在补入旧被动周窗口之前同步，避免旧周窗口被当作新样本写回。
		// 缓存命中的结果若早于之后的被动采样则不回写：否则旧百分比会配上更新的采样时间，额度估算偏高。
		if fresh || !passiveUsageSampledAfter(account.Extra, observedAt) {
			mergeAccountExtra(account, s.syncActiveToPassive(ctx, account, usage, fresh))
		}
		applyPassiveAnthropicWeeklyUsage(usage, account.Extra, now)

		// 5. 添加窗口统计（有独立缓存，1 分钟）
		s.addWindowStats(ctx, account, usage)

		if fresh {
			s.tryClearRecoverableAccountError(ctx, account)
		}
		return usage, nil
	}

	// Setup Token账号：根据session_window推算（没有profile scope，无法调用usage API）
	if account.Type == AccountTypeSetupToken {
		usage := s.estimateSetupTokenUsage(account)
		applyPassiveAnthropicWeeklyUsage(usage, account.Extra, time.Now())
		// 添加窗口统计
		s.addWindowStats(ctx, account, usage)
		return usage, nil
	}

	// API Key账号不支持usage查询
	return nil, fmt.Errorf("account type %s does not support usage query", account.Type)
}

// GetPassiveUsage 从 Account.Extra 中的被动采样/快照数据构建 UsageInfo，不调用任何外部上游 API。
// 支持 Anthropic OAuth/SetupToken、OpenAI OAuth 和 Antigravity OAuth 账号。
func (s *AccountUsageService) GetPassiveUsage(ctx context.Context, accountID int64) (*UsageInfo, error) {
	account, err := s.accountRepo.GetByID(ctx, accountID)
	if err != nil {
		return nil, fmt.Errorf("get account failed: %w", err)
	}
	if account.Platform == PlatformAntigravity {
		return s.getAntigravityUsagePassive(account)
	}
	if account.Platform == PlatformGrok {
		return s.getGrokUsagePassive(ctx, account)
	}
	if account.Platform == PlatformOpenAI && account.Type == AccountTypeOAuth {
		return s.getOpenAIUsagePassive(ctx, account)
	}

	if !account.IsAnthropicOAuthOrSetupToken() {
		return nil, fmt.Errorf("passive usage only supported for Anthropic OAuth/SetupToken accounts")
	}

	// 复用 estimateSetupTokenUsage 构建 5h 窗口（OAuth 和 SetupToken 逻辑一致）
	now := time.Now()
	info := s.estimateSetupTokenUsageAt(account, now)
	info.Source = "passive"

	// 设置采样时间
	if raw, ok := account.Extra["passive_usage_sampled_at"]; ok {
		if str, ok := raw.(string); ok {
			if t, err := time.Parse(time.RFC3339, str); err == nil {
				info.UpdatedAt = &t
			}
		}
	}

	applyPassiveAnthropicWeeklyUsage(info, account.Extra, now)

	// 添加窗口统计
	s.addWindowStats(ctx, account, info)

	return info, nil
}

// getAntigravityUsagePassive reads the last sanitized Antigravity quota snapshot
// from Account.Extra without issuing any upstream Google request. Routine OAuth
// access-token refreshes bump _token_version without changing _auth_version, so
// the persisted snapshot survives routine refreshes while reauthorization bumps
// _auth_version (and clears the keys) to block any stale cross-instance write.
func (s *AccountUsageService) getAntigravityUsagePassive(account *Account) (*UsageInfo, error) {
	if !domain.AntigravityPlatformEnabled() {
		return nil, ErrPlatformRetired
	}
	if !IsAntigravityAccountManageable(account.Platform, account.Type, account.Credentials) {
		return nil, ErrAntigravityAccountNotManageable
	}
	authVersion := account.GetCredentialAsInt64(antigravityAuthVersionCredentialKey)
	info, sampledAt := parsePassiveAntigravityQuota(account.Extra, authVersion, time.Now())
	if info == nil {
		return &UsageInfo{Source: "passive"}, nil
	}
	return &UsageInfo{
		Source:      "passive",
		UpdatedAt:   sampledAt,
		Antigravity: info,
	}, nil
}

type antigravityUsageFlightResult struct {
	info       *AntigravityQuotaInfo
	errCode    string
	observedAt time.Time
}

// getAntigravityUsage fetches Antigravity active quota using a _token_version
// scoped cache and singleflight namespace (I16/I17/S6). Upstream errors degrade
// to UsageInfo.Error; context cancellations are never negative-cached.
func (s *AccountUsageService) getAntigravityUsage(ctx context.Context, account *Account) (*UsageInfo, error) {
	if !domain.AntigravityPlatformEnabled() {
		return nil, ErrPlatformRetired
	}
	if !IsAntigravityAccountManageable(account.Platform, account.Type, account.Credentials) {
		return nil, ErrAntigravityAccountNotManageable
	}
	if s.antigravityOAuthService == nil {
		return nil, ErrAntigravityOAuthNotConfigured
	}
	tokenVersion := account.GetCredentialAsInt64("_token_version")
	authVersion := account.GetCredentialAsInt64(antigravityAuthVersionCredentialKey)
	cacheKey := fmt.Sprintf("%d:%d", account.ID, tokenVersion)
	flightKey := fmt.Sprintf("antigravity_usage:%d:%d", account.ID, tokenVersion)

	if s.cache != nil {
		if raw, ok := s.cache.antigravityCache.Load(cacheKey); ok {
			if entry, ok := raw.(*antigravityUsageCache); ok {
				age := time.Since(entry.timestamp)
				if entry.errCode != "" && age < apiErrorCacheTTL {
					obs := entry.timestamp
					return &UsageInfo{Source: "active", UpdatedAt: &obs, Error: entry.errCode}, nil
				}
				if entry.info != nil && age < apiCacheTTL {
					obs := entry.timestamp
					return &UsageInfo{
						Source:      "active",
						UpdatedAt:   &obs,
						Antigravity: cloneAntigravityQuotaInfo(entry.info, time.Now()),
					}, nil
				}
			}
		}
	}

	fetch := func() (any, error) {
		startEpoch := s.cache.antigravityAccountEpoch(account.ID)
		if s.cache != nil {
			if raw, ok := s.cache.antigravityCache.Load(cacheKey); ok {
				if entry, ok := raw.(*antigravityUsageCache); ok {
					age := time.Since(entry.timestamp)
					if entry.errCode != "" && age < apiErrorCacheTTL {
						return antigravityUsageFlightResult{errCode: entry.errCode, observedAt: entry.timestamp}, nil
					}
					if entry.info != nil && age < apiCacheTTL {
						return antigravityUsageFlightResult{info: entry.info, observedAt: entry.timestamp}, nil
					}
				}
			}
		}

		resp, err := s.antigravityOAuthService.RetrieveQuotaForAccount(ctx, account)
		observedAt := time.Now()
		if err != nil {
			// Context cancellation/deadline must never poison the negative cache.
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || antigravity.IsOAuthErrorKind(err, antigravity.ErrKindCanceled) {
				return nil, err
			}
			// Local authorization/qualification errors remain real errors, not degraded UsageInfo.
			if errors.Is(err, ErrAntigravityAccountNotManageable) || errors.Is(err, ErrAntigravityOAuthNotConfigured) {
				return nil, err
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			errCode := "antigravity_quota_unavailable"
			if oauthErr, ok := antigravity.AsOAuthError(err); ok {
				errCode = "antigravity_quota_" + string(oauthErr.Kind)
			}
			slog.Warn("antigravity_quota.fetch_failed", "account_id", account.ID, "err_code", errCode, "error", err)
			if s.cache != nil && s.cache.antigravityAccountEpoch(account.ID) == startEpoch {
				s.cache.storeAntigravityCacheEntry(account.ID, cacheKey, &antigravityUsageCache{
					errCode:   errCode,
					timestamp: observedAt,
				}, observedAt)
			}
			return antigravityUsageFlightResult{errCode: errCode, observedAt: observedAt}, nil
		}

		info := convertAntigravityQuotaSummary(resp)
		if s.cache == nil || s.cache.antigravityAccountEpoch(account.ID) == startEpoch {
			if s.cache != nil {
				s.cache.storeAntigravityCacheEntry(account.ID, cacheKey, &antigravityUsageCache{
					info:      info,
					timestamp: observedAt,
				}, observedAt)
			}
			s.persistPassiveAntigravityQuota(ctx, account.ID, info, observedAt, tokenVersion, authVersion)
		}
		return antigravityUsageFlightResult{info: info, observedAt: observedAt}, nil
	}

	var result any
	var err error
	if s.cache != nil {
		result, err, _ = s.cache.antigravityFlight.Do(flightKey, fetch)
	} else {
		result, err = fetch()
	}
	if err != nil {
		return nil, err
	}
	flight, ok := result.(antigravityUsageFlightResult)
	if !ok {
		return nil, errors.New("unexpected antigravity usage flight result type")
	}
	obs := flight.observedAt
	if flight.errCode != "" {
		return &UsageInfo{
			Source:    "active",
			UpdatedAt: &obs,
			Error:     flight.errCode,
		}, nil
	}
	return &UsageInfo{
		Source:      "active",
		UpdatedAt:   &obs,
		Antigravity: cloneAntigravityQuotaInfo(flight.info, time.Now()),
	}, nil
}

func convertAntigravityQuotaSummary(resp *antigravity.QuotaSummaryResponse) *AntigravityQuotaInfo {
	if resp == nil {
		return &AntigravityQuotaInfo{Groups: []AntigravityQuotaGroup{}}
	}
	groups := make([]AntigravityQuotaGroup, 0, len(resp.Groups))
	for _, g := range resp.Groups {
		buckets := make([]AntigravityQuotaBucket, 0, len(g.Buckets))
		for _, b := range g.Buckets {
			bucket := AntigravityQuotaBucket{
				BucketID:    b.BucketID,
				DisplayName: b.DisplayName,
				Window:      b.Window,
			}
			if b.RemainingFraction != nil {
				rf := *b.RemainingFraction
				if rf < 0 {
					rf = 0
				} else if rf > 1 {
					rf = 1
				}
				util := (1.0 - rf) * 100.0
				bucket.RemainingFraction = &rf
				bucket.Utilization = &util
			}
			if rawReset := strings.TrimSpace(b.ResetTime); rawReset != "" {
				if parsed, err := time.Parse(time.RFC3339, rawReset); err == nil {
					t := parsed.UTC()
					bucket.ResetsAt = &t
				}
			}
			buckets = append(buckets, bucket)
		}
		groups = append(groups, AntigravityQuotaGroup{
			DisplayName: g.DisplayName,
			Description: g.Description,
			Buckets:     buckets,
		})
	}
	return &AntigravityQuotaInfo{
		Description: resp.Description,
		Groups:      groups,
	}
}

func cloneAntigravityQuotaInfo(src *AntigravityQuotaInfo, now time.Time) *AntigravityQuotaInfo {
	if src == nil {
		return nil
	}
	groups := make([]AntigravityQuotaGroup, 0, len(src.Groups))
	for _, g := range src.Groups {
		buckets := make([]AntigravityQuotaBucket, 0, len(g.Buckets))
		for _, b := range g.Buckets {
			cp := AntigravityQuotaBucket{
				BucketID:    b.BucketID,
				DisplayName: b.DisplayName,
				Window:      b.Window,
			}
			if b.RemainingFraction != nil {
				rf := *b.RemainingFraction
				cp.RemainingFraction = &rf
			}
			if b.Utilization != nil {
				u := *b.Utilization
				cp.Utilization = &u
			}
			if b.ResetsAt != nil {
				rt := *b.ResetsAt
				cp.ResetsAt = &rt
				rem := int(rt.Sub(now).Seconds())
				if rem < 0 {
					rem = 0
				}
				cp.RemainingSeconds = &rem
			}
			buckets = append(buckets, cp)
		}
		groups = append(groups, AntigravityQuotaGroup{
			DisplayName: g.DisplayName,
			Description: g.Description,
			Buckets:     buckets,
		})
	}
	return &AntigravityQuotaInfo{
		Description: src.Description,
		Groups:      groups,
	}
}

// sanitizeAntigravityQuotaForExtra builds a minimal, sanitized JSON map for
// Account.Extra containing only description and group/bucket display metadata,
// window, resets_at and utilization (never tokens, secrets, or emails).
func sanitizeAntigravityQuotaForExtra(info *AntigravityQuotaInfo) (map[string]any, error) {
	if info == nil {
		return nil, nil
	}
	sanitized := AntigravityQuotaInfo{
		Description: info.Description,
		Groups:      make([]AntigravityQuotaGroup, 0, len(info.Groups)),
	}
	for _, g := range info.Groups {
		buckets := make([]AntigravityQuotaBucket, 0, len(g.Buckets))
		for _, b := range g.Buckets {
			sb := AntigravityQuotaBucket{
				BucketID:    b.BucketID,
				DisplayName: b.DisplayName,
				Window:      b.Window,
			}
			if b.Utilization != nil {
				u := *b.Utilization
				sb.Utilization = &u
			}
			if b.ResetsAt != nil {
				rt := b.ResetsAt.UTC()
				sb.ResetsAt = &rt
			}
			buckets = append(buckets, sb)
		}
		sanitized.Groups = append(sanitized.Groups, AntigravityQuotaGroup{
			DisplayName: g.DisplayName,
			Description: g.Description,
			Buckets:     buckets,
		})
	}
	raw, err := json.Marshal(sanitized)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *AccountUsageService) persistPassiveAntigravityQuota(ctx context.Context, accountID int64, info *AntigravityQuotaInfo, sampledAt time.Time, tokenVersion, authVersion int64) {
	if s == nil || s.accountRepo == nil || info == nil || accountID <= 0 {
		return
	}
	quotaMap, err := sanitizeAntigravityQuotaForExtra(info)
	if err != nil || quotaMap == nil {
		slog.Warn("antigravity_quota.sanitize_passive_failed", "account_id", accountID, "error", err)
		return
	}
	updates := map[string]any{
		passiveUsageAntigravityQuotaKey:        quotaMap,
		passiveUsageAntigravitySampledAtKey:    sampledAt.UTC().Format(time.RFC3339),
		passiveUsageAntigravityTokenVersionKey: tokenVersion,
		passiveUsageAntigravityAuthVersionKey:  authVersion,
	}
	if err := s.accountRepo.UpdateExtra(ctx, accountID, updates); err != nil {
		slog.Warn("antigravity_quota.persist_passive_failed", "account_id", accountID, "error", err)
	}
}

func parseExtraInt64Strict(raw any) (int64, bool) {
	switch v := raw.(type) {
	case int64:
		return v, true
	case int:
		return int64(v), true
	case int32:
		return int64(v), true
	case uint:
		return int64(v), true
	case uint64:
		if v > uint64(^uint64(0)>>1) {
			return 0, false
		}
		return int64(v), true
	case float64:
		if v != float64(int64(v)) {
			return 0, false
		}
		return int64(v), true
	case json.Number:
		n, err := v.Int64()
		if err != nil {
			return 0, false
		}
		return n, true
	default:
		return 0, false
	}
}

func parsePassiveAntigravityQuota(extra map[string]any, currentAuthVersion int64, now time.Time) (*AntigravityQuotaInfo, *time.Time) {
	if len(extra) == 0 {
		return nil, nil
	}
	if currentAuthVersion > 0 {
		rawAuthVersion, hasAuthVersion := extra[passiveUsageAntigravityAuthVersionKey]
		if !hasAuthVersion {
			return nil, nil
		}
		storedAuthVersion, ok := parseExtraInt64Strict(rawAuthVersion)
		if !ok || storedAuthVersion != currentAuthVersion {
			return nil, nil
		}
	}
	rawQuota, hasQuota := extra[passiveUsageAntigravityQuotaKey]
	if !hasQuota || rawQuota == nil {
		return nil, nil
	}
	encoded, err := json.Marshal(rawQuota)
	if err != nil {
		return nil, nil
	}
	var parsed AntigravityQuotaInfo
	if err := json.Unmarshal(encoded, &parsed); err != nil {
		return nil, nil
	}
	var sampledAt *time.Time
	if rawTS, ok := extra[passiveUsageAntigravitySampledAtKey].(string); ok {
		if t, err := time.Parse(time.RFC3339, strings.TrimSpace(rawTS)); err == nil {
			utc := t.UTC()
			sampledAt = &utc
		}
	}
	return cloneAntigravityQuotaInfo(&parsed, now), sampledAt
}

func applyPassiveAnthropicWeeklyUsage(info *UsageInfo, extra map[string]any, now time.Time) {
	if info == nil {
		return
	}
	if info.SevenDay == nil {
		info.SevenDay = buildPassiveUsageWindow(extra, "passive_usage_7d_utilization", "passive_usage_7d_reset", now)
	}
	if info.SevenDaySonnet == nil {
		info.SevenDaySonnet = buildPassiveUsageWindow(extra, "passive_usage_7d_sonnet_utilization", "passive_usage_7d_sonnet_reset", now)
	}
	if info.SevenDayFable == nil {
		info.SevenDayFable = buildPassiveUsageWindow(extra, "passive_usage_7d_oi_utilization", "passive_usage_7d_oi_reset", now)
	}
}

func buildPassiveUsageWindow(extra map[string]any, utilizationKey, resetKey string, now time.Time) *UsageProgress {
	utilization := parseExtraFloat64(extra[utilizationKey])
	resetRaw := parseExtraFloat64(extra[resetKey])
	if utilization <= 0 && resetRaw <= 0 {
		return nil
	}

	progress := &UsageProgress{Utilization: utilization * 100}
	if resetRaw > 0 {
		resetAt := time.Unix(int64(resetRaw), 0)
		progress.ResetsAt = &resetAt
		progress.RemainingSeconds = int(resetAt.Sub(now).Seconds())
		if progress.RemainingSeconds < 0 {
			progress.RemainingSeconds = 0
		}
	}
	normalizeExpiredUsageProgress(progress, now)
	return progress
}

// syncActiveToPassive 将主动查询的最新数据回写到 Extra 被动缓存，
// 这样下次被动加载时能看到最新值。
// 返回成功写入的字段（写入失败或无数据时返回 nil）。
func (s *AccountUsageService) syncActiveToPassive(ctx context.Context, account *Account, usage *UsageInfo, fresh bool) map[string]any {
	accountID := account.ID
	extraUpdates := make(map[string]any, 4)

	if usage.FiveHour != nil {
		extraUpdates["session_window_utilization"] = usage.FiveHour.Utilization / 100
	}
	if usage.SevenDay != nil {
		extraUpdates["passive_usage_7d_utilization"] = usage.SevenDay.Utilization / 100
		if usage.SevenDay.ResetsAt != nil {
			extraUpdates["passive_usage_7d_reset"] = usage.SevenDay.ResetsAt.Unix()
		}
	}
	if usage.SevenDaySonnet != nil {
		extraUpdates["passive_usage_7d_sonnet_utilization"] = usage.SevenDaySonnet.Utilization / 100
		if usage.SevenDaySonnet.ResetsAt != nil {
			extraUpdates["passive_usage_7d_sonnet_reset"] = usage.SevenDaySonnet.ResetsAt.Unix()
		}
	}
	if usage.SevenDayFable != nil {
		extraUpdates["passive_usage_7d_oi_utilization"] = usage.SevenDayFable.Utilization / 100
		if usage.SevenDayFable.ResetsAt != nil {
			extraUpdates["passive_usage_7d_oi_reset"] = usage.SevenDayFable.ResetsAt.Unix()
		}
	}

	if len(extraUpdates) > 0 {
		// passive_usage_sampled_at 是 5h 与周窗口共用的采样时间：主动结果缺周窗口时不推进，
		// 否则保留的旧周百分比会被当成新样本。代价：只有 5h 的结果更新了 5h 百分比但不推进时间，
		// 5h 估算会用旧采样时间配新百分比（偏低）。已观测到的省略周重置时间的情形是周窗口尚未开始，
		// 此时 5h 用量几乎为 0、低于估算门槛（11-04 两站 5h≥10% 的账号均带周数据）。缓存命中（fresh=false）仍写回并评估阈值，但数据最多已
		// 3 分钟，不能把它标成刚采样，否则估算会用新成本除旧百分比。
		if fresh && usage.SevenDay != nil {
			extraUpdates["passive_usage_sampled_at"] = time.Now().UTC().Format(time.RFC3339)
		}
		var err error
		if fresh {
			// 只有刚从上游拉到的结果才参与中途重置识别；缓存写回（最多 3 分钟前）不能当新观测。
			err = updateExtraDetectingWeeklyRestart(ctx, s.accountRepo, account, extraUpdates, time.Now())
		} else {
			err = s.accountRepo.UpdateExtra(ctx, accountID, extraUpdates)
		}
		if err != nil {
			slog.Warn("sync_active_to_passive_failed", "account_id", accountID, "error", err)
		} else {
			evalAccount, err := s.accountRepo.GetByID(ctx, accountID)
			if err != nil {
				slog.Warn("sync_active_to_passive_get_account_failed", "account_id", accountID, "error", err)
				return extraUpdates
			}
			if evalAccount != nil {
				mergeAccountExtra(evalAccount, extraUpdates)
				if usage.FiveHour != nil {
					setClaudeOAuth5hThresholdRateLimit(ctx, s.accountRepo, evalAccount, usage.FiveHour.Utilization, usage.FiveHour.ResetsAt, "active_usage_sync")
				}
			}
			return extraUpdates
		}
	}
	return nil
}

// getOpenAIUsagePassive reads the stored Codex usage snapshot from Account.Extra
// and attaches local usage_logs window stats/estimates. It never calls wham or
// clears recoverable account errors.
func (s *AccountUsageService) getOpenAIUsagePassive(ctx context.Context, account *Account) (*UsageInfo, error) {
	now := time.Now()
	usage := &UsageInfo{Source: "passive", UpdatedAt: &now}
	if account == nil {
		return usage, nil
	}
	if raw, ok := account.Extra["codex_usage_updated_at"]; ok {
		if ts, err := parseTime(fmt.Sprint(raw)); err == nil {
			utc := ts.UTC()
			usage.UpdatedAt = &utc
		}
	}
	if progress := buildCodexUsageProgressFromExtra(account.Extra, "5h", now); progress != nil {
		usage.FiveHour = progress
	}
	if progress := buildCodexUsageProgressFromExtra(account.Extra, "7d", now); progress != nil {
		usage.SevenDay = progress
	}
	s.populateOpenAIWindowStats(ctx, account, usage, now)
	return usage, nil
}

// getOpenAIUsage is the explicit active usage path for OpenAI OAuth accounts.
// Passive/automatic callers (e.g. error/disabled accounts) must use GetPassiveUsage
// so they never trigger an upstream wham probe or clear account errors.
func (s *AccountUsageService) getOpenAIUsage(ctx context.Context, account *Account) (*UsageInfo, error) {
	now := time.Now()
	usage := &UsageInfo{UpdatedAt: &now}

	if account == nil {
		return usage, nil
	}
	syncOpenAICodexRateLimitFromExtra(s.rateLimits, s.accountRepo, account, now)

	if progress := buildCodexUsageProgressFromExtra(account.Extra, "5h", now); progress != nil {
		usage.FiveHour = progress
	}
	if progress := buildCodexUsageProgressFromExtra(account.Extra, "7d", now); progress != nil {
		usage.SevenDay = progress
	}

	if shouldRefreshOpenAICodexSnapshot(account, usage, now) && s.shouldProbeOpenAICodexSnapshot(account.ID, now) {
		if updates, resetAt, observedAt, err := s.fetchCodexUsageViaWham(ctx, account); err == nil && (len(updates) > 0 || resetAt != nil) {
			s.persistOpenAICodexProbeSnapshot(account.ID, observedAt, updates, resetAt)
			// 只有真实的上游探测成功才算恢复证据；仅读取 Extra 快照时不清除账号错误
			s.tryClearRecoverableAccountError(ctx, account)
			mergeAccountExtra(account, updates)
			if resetAt != nil {
				account.RateLimitResetAt = resetAt
			}
			// 探测可能跨秒：以探测完成后的时间评估新快照，避免把刚写入的样本当成未来样本。
			now = time.Now()
			usage.UpdatedAt = &now
			if progress := buildCodexUsageProgressFromExtra(account.Extra, "5h", now); progress != nil {
				usage.FiveHour = progress
			}
			if progress := buildCodexUsageProgressFromExtra(account.Extra, "7d", now); progress != nil {
				usage.SevenDay = progress
			}
		}
	}

	s.populateOpenAIWindowStats(ctx, account, usage, now)
	return usage, nil
}

func (s *AccountUsageService) populateOpenAIWindowStats(ctx context.Context, account *Account, usage *UsageInfo, now time.Time) {
	if s.usageLogRepo == nil || account == nil || usage == nil {
		return
	}

	restarts := parseQuotaWindowRestarts(account.Extra)
	for _, w := range []struct {
		key      string
		progress **UsageProgress
	}{{"five_hour", &usage.FiveHour}, {"seven_day", &usage.SevenDay}} {
		var reset *time.Time
		if *w.progress != nil {
			reset = (*w.progress).ResetsAt
		}
		// 优先使用上游重置时间推出的窗口起点；重置时间缺失时才退回滚动窗口并标记；
		// 重置时间存在但无效（已过、过远）时不给统计。
		start, rolling, restart, ok := codexWindowStatsStart(w.key, reset, restarts[w.key], now)
		if !ok {
			continue
		}
		if stats, err := s.usageLogRepo.GetAccountWindowStats(ctx, account.ID, start); err == nil {
			if *w.progress == nil {
				*w.progress = &UsageProgress{Utilization: 0}
			}
			(*w.progress).WindowStats = windowStatsFromAccountStats(stats)
			(*w.progress).WindowStatsRolling = rolling
			(*w.progress).WindowRestart = restart.info()
		}
	}
	s.attachQuotaWindowEstimates(ctx, account, usage, now)
}

// codexWindowStatsStart returns the admin window-stats start: reset minus the
// window length when the reset is valid, the legacy rolling start (rolling=true)
// when the reset is missing, and ok=false when a reset exists but is invalid.
// A recorded restart for the same window moves the start later (restart is
// returned when it applied).
func codexWindowStatsStart(key string, reset *time.Time, recorded *QuotaWindowRestart, now time.Time) (start time.Time, rolling bool, restart *QuotaWindowRestart, ok bool) {
	if window, valid := resolveQuotaCostWindow(key, reset, now); valid {
		window = window.withRestart(recorded, now)
		return window.Start, false, window.Restart, true
	}
	if reset != nil {
		return time.Time{}, false, nil, false
	}
	length, _ := quotaWindowLength(key)
	return now.Add(-length), true, nil, true
}

func shouldRefreshOpenAICodexSnapshot(account *Account, usage *UsageInfo, now time.Time) bool {
	if account == nil {
		return false
	}
	if usage == nil {
		return true
	}
	if usage.FiveHour == nil || usage.SevenDay == nil {
		return true
	}
	if account.IsRateLimited() {
		return true
	}
	return isOpenAICodexSnapshotStale(account, now)
}

func isOpenAICodexSnapshotStale(account *Account, now time.Time) bool {
	if account == nil || !account.IsOpenAIOAuth() || !account.IsOpenAIResponsesWebSocketV2Enabled() {
		return false
	}
	if account.Extra == nil {
		return true
	}
	raw, ok := account.Extra["codex_usage_updated_at"]
	if !ok {
		return true
	}
	ts, err := parseTime(fmt.Sprint(raw))
	if err != nil {
		return true
	}
	return now.Sub(ts) >= openAIProbeCacheTTL
}

func (s *AccountUsageService) shouldProbeOpenAICodexSnapshot(accountID int64, now time.Time) bool {
	if s == nil || s.cache == nil || accountID <= 0 {
		return true
	}
	if cached, ok := s.cache.openAIProbeCache.Load(accountID); ok {
		if ts, ok := cached.(time.Time); ok && now.Sub(ts) < openAIProbeCacheTTL {
			return false
		}
	}
	s.cache.openAIProbeCache.Store(accountID, now)
	return true
}

// fetchCodexUsageViaWham reads the account's Codex usage windows from the
// control-plane GET /wham/usage (never a model request) and converts them into
// the same (extra updates, resetAt) shape that response headers produce. It
// performs no write; observedAt is when the response arrived. Accounts that are
// not OpenAI OAuth with a ChatGPT account ID are skipped.
func (s *AccountUsageService) fetchCodexUsageViaWham(ctx context.Context, account *Account) (map[string]any, *time.Time, time.Time, error) {
	if account == nil || !account.IsOpenAIOAuth() {
		return nil, nil, time.Time{}, nil
	}
	chatgptAccountID := strings.TrimSpace(account.GetChatGPTAccountID())
	if chatgptAccountID == "" {
		return nil, nil, time.Time{}, nil
	}
	accessToken := account.GetOpenAIAccessToken()
	if accessToken == "" {
		return nil, nil, time.Time{}, fmt.Errorf("no access token available")
	}

	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	usageURL := s.whamUsageURL
	if usageURL == "" {
		usageURL = codexWhamUsageURL
	}
	req, err := http.NewRequestWithContext(WithNativeCodexRedirectPolicy(reqCtx), http.MethodGet, usageURL, nil)
	if err != nil {
		return nil, nil, time.Time{}, fmt.Errorf("create codex usage request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("ChatGPT-Account-Id", chatgptAccountID)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", codexCLIUserAgent)

	proxyURL := ""
	if account.ProxyID != nil && account.Proxy != nil {
		proxyURL = account.Proxy.URL()
	}
	var resp *http.Response
	if policy := s.codexTransport.policyFor(account, req); policy.Enabled() {
		resp, err = s.codexTransport.do(req, proxyURL, account, policy)
	} else {
		pooled, clientErr := httpclient.GetClient(httpclient.Options{ProxyURL: proxyURL, Timeout: 15 * time.Second, ResponseHeaderTimeout: 10 * time.Second})
		if clientErr != nil {
			return nil, nil, time.Time{}, fmt.Errorf("build codex usage client: %w", clientErr)
		}
		client := *pooled
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		resp, err = client.Do(req)
	}
	if err != nil {
		return nil, nil, time.Time{}, fmt.Errorf("codex usage request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	observedAt := time.Now()
	if resp.StatusCode != http.StatusOK {
		return nil, nil, time.Time{}, fmt.Errorf("codex usage returned status %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1024*1024+1))
	if err != nil || len(data) > 1024*1024 {
		return nil, nil, time.Time{}, fmt.Errorf("read codex usage response failed")
	}
	var usage codexWhamUsage
	if err := json.Unmarshal(data, &usage); err != nil {
		return nil, nil, time.Time{}, fmt.Errorf("decode codex usage response: %w", err)
	}
	now := observedAt.UTC()
	snapshot, _, err := codexWhamUsageSnapshot(&usage, now, false)
	if err != nil {
		return nil, nil, time.Time{}, err
	}
	return buildCodexUsageExtraUpdates(snapshot, now), codexRateLimitResetAtFromSnapshot(snapshot, now), observedAt, nil
}

// persistOpenAICodexProbeSnapshot writes the probe result in the background
// through the reset fence; observedAt is when the probe response arrived.
func (s *AccountUsageService) persistOpenAICodexProbeSnapshot(accountID int64, observedAt time.Time, updates map[string]any, resetAt *time.Time) {
	if s == nil || s.accountRepo == nil || accountID <= 0 {
		return
	}
	if len(updates) == 0 && resetAt == nil {
		return
	}

	s.rateLimits.writeCodexUsageInBackground(accountID, observedAt, func(ctx context.Context) error {
		if len(updates) > 0 {
			_ = s.accountRepo.UpdateExtra(ctx, accountID, updates)
		}
		if resetAt != nil {
			_ = s.accountRepo.SetRateLimited(ctx, accountID, *resetAt)
		}
		return nil
	}, func(err error) {
		slog.Warn("openai_codex_probe_snapshot_persist_failed", "account_id", accountID, "error", err)
	})
}

func extractOpenAICodexProbeSnapshot(resp *http.Response) (map[string]any, *time.Time, error) {
	if resp == nil {
		return nil, nil, nil
	}
	if snapshot := ParseCodexRateLimitHeaders(resp.Header); snapshot != nil {
		baseTime := time.Now()
		updates := buildCodexUsageExtraUpdates(snapshot, baseTime)
		resetAt := codexRateLimitResetAtFromSnapshot(snapshot, baseTime)
		if len(updates) > 0 {
			return updates, resetAt, nil
		}
		return nil, resetAt, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, nil, fmt.Errorf("openai codex probe returned status %d", resp.StatusCode)
	}
	return nil, nil, nil
}

func extractOpenAICodexProbeUpdates(resp *http.Response) (map[string]any, error) {
	updates, _, err := extractOpenAICodexProbeSnapshot(resp)
	return updates, err
}

func mergeAccountExtra(account *Account, updates map[string]any) {
	if account == nil || len(updates) == 0 {
		return
	}
	if account.Extra == nil {
		account.Extra = make(map[string]any, len(updates))
	}
	for k, v := range updates {
		account.Extra[k] = v
	}
}

// addWindowStats 为 usage 数据添加窗口期统计
// 使用独立缓存（1 分钟），与 API 缓存分离
func (s *AccountUsageService) addWindowStats(ctx context.Context, account *Account, usage *UsageInfo) {
	// 修复：即使 FiveHour 为 nil，也要尝试获取统计数据
	// 因为 SevenDay/SevenDaySonnet 可能需要
	if usage.FiveHour == nil && usage.SevenDay == nil && usage.SevenDaySonnet == nil {
		return
	}

	// 检查窗口统计缓存（1 分钟）
	var windowStats *WindowStats
	if cached, ok := s.cache.windowStatsCache.Load(account.ID); ok {
		if cache, ok := cached.(*windowStatsCache); ok && time.Since(cache.timestamp) < windowStatsCacheTTL {
			windowStats = cache.stats
		}
	}

	// 如果没有缓存，从数据库查询
	if windowStats == nil {
		// 使用统一的窗口开始时间计算逻辑（考虑窗口过期情况）
		startTime := account.GetCurrentWindowStartTime()

		stats, err := s.usageLogRepo.GetAccountWindowStats(ctx, account.ID, startTime)
		if err != nil {
			log.Printf("Failed to get window stats for account %d: %v", account.ID, err)
			return
		}

		windowStats = windowStatsFromAccountStats(stats)

		// 缓存窗口统计（1 分钟）
		s.cache.windowStatsCache.Store(account.ID, &windowStatsCache{
			stats:     windowStats,
			timestamp: time.Now(),
		})
	}

	// 为 FiveHour 添加 WindowStats（5h 窗口统计）
	if usage.FiveHour != nil {
		usage.FiveHour.WindowStats = windowStats
	}

	// 周窗口：起点由上游重置时间倒推（不改动调度依赖的 GetCurrentWindowStartTime）；
	// 重置时间无效时不给统计，避免把滚动窗口当成本窗口。
	now := time.Now()
	if usage.SevenDay != nil {
		if window, ok := resolveQuotaCostWindow("seven_day", usage.SevenDay.ResetsAt, now); ok {
			window = window.withRestart(parseQuotaWindowRestarts(account.Extra)["seven_day"], now)
			if stats, err := s.usageLogRepo.GetAccountWindowStats(ctx, account.ID, window.Start); err == nil {
				usage.SevenDay.WindowStats = windowStatsFromAccountStats(stats)
				usage.SevenDay.WindowRestart = window.Restart.info()
			} else {
				log.Printf("Failed to get 7d window stats for account %d: %v", account.ID, err)
			}
		}
	}
	s.attachQuotaWindowEstimates(ctx, account, usage, now)
}

// sameQuotaWindowRestart reports whether two windows use the same restart
// (both none, or both starting at the same time).
func sameQuotaWindowRestart(a, b *QuotaWindowRestart) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Start.Equal(b.Start)
}

// attachQuotaWindowEstimates sets the admin standard-price window cost and the
// capacity estimate for five_hour/seven_day. Both use the window
// [reset - length, now) derived from the displayed reset; the estimate also
// needs a sampled snapshot window with the same reset (±1 minute), computed by
// the same helper as the hosted page. Invalid windows stay unknown.
func (s *AccountUsageService) attachQuotaWindowEstimates(ctx context.Context, account *Account, usage *UsageInfo, now time.Time) {
	reader, ok := s.usageLogRepo.(AccountWindowCostReader)
	if !ok || account == nil || usage == nil {
		return
	}
	restarts := parseQuotaWindowRestarts(account.Extra)
	sampled := make(map[string]quotaCostWindow, 2)
	for _, w := range quotaCostWindows(hostedAccountSnapshot(account, now), restarts, now) {
		sampled[w.Key] = w
	}
	targets := make([]*UsageProgress, 0, 2)
	windows := make([]quotaCostWindow, 0, 2)
	queries := make([]AccountWindowCostQuery, 0, 2)
	for _, item := range []struct {
		key      string
		progress *UsageProgress
	}{{"five_hour", usage.FiveHour}, {"seven_day", usage.SevenDay}} {
		if item.progress == nil {
			continue
		}
		window, valid := resolveQuotaCostWindow(item.key, item.progress.ResetsAt, now)
		if !valid {
			continue
		}
		window = window.withRestart(restarts[item.key], now)
		// 只用与展示进度同一窗口的样本估算（主动查询结果可能与被动快照不一致）。
		// 重新计数后，样本必须与展示窗口用同一个起点（同一个 restart）。
		if snap, found := sampled[item.key]; found && snap.SampledAt != nil &&
			absDuration(window.Reset.Sub(snap.Reset)) <= quotaResetMatchTolerance && sameQuotaWindowRestart(snap.Restart, window.Restart) {
			window = window.withSample(snap.Utilization, snap.SampledAt, now)
		}
		targets = append(targets, item.progress)
		windows = append(windows, window)
		queries = append(queries, window.query(account.ID, now))
	}
	if len(queries) == 0 {
		return
	}
	costs, err := reader.GetAccountWindowCosts(ctx, queries)
	if err != nil || len(costs) != len(queries) {
		log.Printf("Failed to get window costs for account %d: %v", account.ID, err)
		return
	}
	for i, progress := range targets {
		used := costs[i].UsedCost
		progress.StandardCostUSD = &used
		progress.EstimatedCapacityUSD = windows[i].estimate(costs[i].SampledCost)
		if progress.EstimatedCapacityUSD != nil {
			progress.EstimateSampledAt = windows[i].SampledAt
		}
		if windows[i].Restart != nil {
			progress.WindowRestart = windows[i].Restart.info()
		}
	}
}

// GetTodayStats 获取账号今日统计
func (s *AccountUsageService) GetTodayStats(ctx context.Context, accountID int64) (*WindowStats, error) {
	stats, err := s.usageLogRepo.GetAccountTodayStats(ctx, accountID)
	if err != nil {
		return nil, fmt.Errorf("get today stats failed: %w", err)
	}

	return windowStatsFromAccountStats(stats), nil
}

// GetTodayStatsBatch 批量获取账号今日统计，优先走批量 SQL，失败时回退单账号查询。
func (s *AccountUsageService) GetTodayStatsBatch(ctx context.Context, accountIDs []int64) (map[int64]*WindowStats, error) {
	uniqueIDs := make([]int64, 0, len(accountIDs))
	seen := make(map[int64]struct{}, len(accountIDs))
	for _, accountID := range accountIDs {
		if accountID <= 0 {
			continue
		}
		if _, exists := seen[accountID]; exists {
			continue
		}
		seen[accountID] = struct{}{}
		uniqueIDs = append(uniqueIDs, accountID)
	}

	result := make(map[int64]*WindowStats, len(uniqueIDs))
	if len(uniqueIDs) == 0 {
		return result, nil
	}

	startTime := timezone.Today()
	if batchReader, ok := s.usageLogRepo.(accountWindowStatsBatchReader); ok {
		statsByAccount, err := batchReader.GetAccountWindowStatsBatch(ctx, uniqueIDs, startTime)
		if err == nil {
			for _, accountID := range uniqueIDs {
				result[accountID] = windowStatsFromAccountStats(statsByAccount[accountID])
			}
			return result, nil
		}
	}

	var mu sync.Mutex
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(8)

	for _, accountID := range uniqueIDs {
		id := accountID
		g.Go(func() error {
			stats, err := s.usageLogRepo.GetAccountWindowStats(gctx, id, startTime)
			if err != nil {
				return nil
			}
			mu.Lock()
			result[id] = windowStatsFromAccountStats(stats)
			mu.Unlock()
			return nil
		})
	}

	_ = g.Wait()

	for _, accountID := range uniqueIDs {
		if _, ok := result[accountID]; !ok {
			result[accountID] = &WindowStats{}
		}
	}
	return result, nil
}

func windowStatsFromAccountStats(stats *usagestats.AccountStats) *WindowStats {
	if stats == nil {
		return &WindowStats{}
	}
	return &WindowStats{
		Requests:     stats.Requests,
		Tokens:       stats.Tokens,
		Cost:         stats.Cost,
		StandardCost: stats.StandardCost,
		UserCost:     stats.UserCost,

		HostedRequests: stats.HostedRequests,
		HostedCost:     stats.HostedCost,

		SubscriptionRevenue:             stats.SubscriptionRevenue,
		SubscriptionRevenueUnpricedCost: stats.SubscriptionRevenueUnpricedCost,

		BalanceCost:      stats.BalanceCost,
		SubscriptionCost: stats.SubscriptionCost,
		UnclassifiedCost: stats.UnclassifiedCost,
	}
}

func buildCodexUsageProgressFromExtra(extra map[string]any, window string, now time.Time) *UsageProgress {
	if len(extra) == 0 {
		return nil
	}

	var (
		usedPercentKey string
		resetAfterKey  string
		resetAtKey     string
	)

	switch window {
	case "5h":
		usedPercentKey = "codex_5h_used_percent"
		resetAfterKey = "codex_5h_reset_after_seconds"
		resetAtKey = "codex_5h_reset_at"
	case "7d":
		usedPercentKey = "codex_7d_used_percent"
		resetAfterKey = "codex_7d_reset_after_seconds"
		resetAtKey = "codex_7d_reset_at"
	default:
		return nil
	}

	usedRaw, ok := extra[usedPercentKey]
	if !ok {
		return nil
	}

	progress := &UsageProgress{Utilization: parseExtraFloat64(usedRaw)}
	if resetAtRaw, ok := extra[resetAtKey]; ok {
		if resetAt, err := parseTime(fmt.Sprint(resetAtRaw)); err == nil {
			progress.ResetsAt = &resetAt
			progress.RemainingSeconds = int(time.Until(resetAt).Seconds())
			if progress.RemainingSeconds < 0 {
				progress.RemainingSeconds = 0
			}
		}
	}
	if progress.ResetsAt == nil {
		if resetAfterSeconds := parseExtraInt(extra[resetAfterKey]); resetAfterSeconds > 0 {
			base := now
			if updatedAtRaw, ok := extra["codex_usage_updated_at"]; ok {
				if updatedAt, err := parseTime(fmt.Sprint(updatedAtRaw)); err == nil {
					base = updatedAt
				}
			}
			resetAt := base.Add(time.Duration(resetAfterSeconds) * time.Second)
			progress.ResetsAt = &resetAt
			progress.RemainingSeconds = int(time.Until(resetAt).Seconds())
			if progress.RemainingSeconds < 0 {
				progress.RemainingSeconds = 0
			}
		}
	}

	// 窗口已过期（resetAt 在 now 之前）→ 额度已重置，归零
	normalizeExpiredUsageProgress(progress, now)

	return progress
}

func normalizeExpiredUsageProgress(progress *UsageProgress, now time.Time) {
	if progress == nil {
		return
	}
	if progress.RemainingSeconds < 0 {
		progress.RemainingSeconds = 0
	}
	if progress.ResetsAt == nil {
		return
	}
	if !now.Before(*progress.ResetsAt) {
		progress.Utilization = 0
		progress.RemainingSeconds = 0
	}
}

func (s *AccountUsageService) GetAccountUsageStats(ctx context.Context, accountID int64, startTime, endTime time.Time) (*usagestats.AccountUsageStatsResponse, error) {
	stats, err := s.usageLogRepo.GetAccountUsageStats(ctx, accountID, startTime, endTime)
	if err != nil {
		return nil, fmt.Errorf("get account usage stats failed: %w", err)
	}
	return stats, nil
}

// fetchOAuthUsageRaw 从 Anthropic API 获取原始响应（不构建 UsageInfo）
// 如果账号开启了 TLS 指纹，则使用 TLS 指纹伪装
// 如果有缓存的 Fingerprint，则使用缓存的 User-Agent 等信息
func (s *AccountUsageService) fetchOAuthUsageRaw(ctx context.Context, account *Account) (*ClaudeUsageResponse, error) {
	accessToken := account.GetCredential("access_token")
	if accessToken == "" {
		return nil, fmt.Errorf("no access token available")
	}

	proxyURL, err := account.EgressProxyURL()
	if err != nil {
		return nil, err
	}

	// 构建完整的选项
	opts := &ClaudeUsageFetchOptions{
		AccessToken:          accessToken,
		ProxyURL:             proxyURL,
		AccountID:            account.ID,
		EnableTLSFingerprint: account.IsTLSFingerprintEnabled(),
	}

	// 尝试获取缓存的 Fingerprint（包含 User-Agent 等信息）
	if s.identityCache != nil {
		if fp, err := s.identityCache.GetFingerprint(ctx, account.ID); err == nil && fp != nil {
			opts.Fingerprint = fp
		}
	}

	return s.usageFetcher.FetchUsageWithOptions(ctx, opts)
}

// parseTime 尝试多种格式解析时间
func parseTime(s string) (time.Time, error) {
	formats := []string{
		time.RFC3339,
		time.RFC3339Nano,
		"2006-01-02T15:04:05Z",
		"2006-01-02T15:04:05.000Z",
	}
	for _, format := range formats {
		if t, err := time.Parse(format, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("unable to parse time: %s", s)
}

// oauthUsageFlightResult 是 Anthropic usage singleflight 的结果；fresh 表示本次 flight 真的请求了上游
type oauthUsageFlightResult struct {
	resp       *ClaudeUsageResponse
	fresh      bool
	observedAt time.Time
}

// passiveUsageSampledAfter 报告被动采样是否可能晚于 t（采样时间缺失或无法解析时为 false）。
// 采样时间只精确到秒，与 t 同一秒时无法判断先后，按“更新”保守处理。
// 只比较调用方读到的账号快照，不能防止之后并发写入的被动采样被覆盖。
func passiveUsageSampledAfter(extra map[string]any, t time.Time) bool {
	raw, _ := extra["passive_usage_sampled_at"].(string)
	sampledAt, err := time.Parse(time.RFC3339, raw)
	return err == nil && !sampledAt.Before(t.Truncate(time.Second))
}

// tryClearRecoverableAccountError 仅在调用方刚拿到上游成功响应时调用，否则会造成"假恢复"：
// 账号被置回 active 后很快再次出错，error_at 也被重置为新的时间。
func (s *AccountUsageService) tryClearRecoverableAccountError(ctx context.Context, account *Account) {
	if account == nil || account.Status != StatusError {
		return
	}

	msg := strings.ToLower(strings.TrimSpace(account.ErrorMessage))
	if msg == "" {
		return
	}

	// refresh token 失效（invalid_grant 等）只能靠重新授权恢复：旧 access token 查用量成功不代表能续期，
	// 清回 active 后下次刷新会再失败。
	if strings.Contains(msg, "token refresh failed") {
		return
	}

	if !strings.Contains(msg, "invalid_client") &&
		!strings.Contains(msg, "unauthenticated") {
		return
	}

	if err := s.accountRepo.ClearError(ctx, account.ID); err != nil {
		log.Printf("[usage] failed to clear recoverable account error for account %d: %v", account.ID, err)
		return
	}

	account.Status = StatusActive
	account.ErrorMessage = ""
}

// buildUsageInfo 构建UsageInfo
func (s *AccountUsageService) buildUsageInfo(resp *ClaudeUsageResponse, updatedAt *time.Time) *UsageInfo {
	now := time.Now()
	info := &UsageInfo{
		UpdatedAt: updatedAt,
	}

	// 5小时窗口 - 始终创建对象（即使 ResetsAt 为空）
	info.FiveHour = &UsageProgress{
		Utilization: resp.FiveHour.Utilization,
	}
	if resp.FiveHour.ResetsAt != "" {
		if fiveHourReset, err := parseTime(resp.FiveHour.ResetsAt); err == nil {
			info.FiveHour.ResetsAt = &fiveHourReset
			info.FiveHour.RemainingSeconds = int(time.Until(fiveHourReset).Seconds())
			normalizeExpiredUsageProgress(info.FiveHour, now)
		} else {
			log.Printf("Failed to parse FiveHour.ResetsAt: %s, error: %v", resp.FiveHour.ResetsAt, err)
		}
	}

	// 7天窗口
	if resp.SevenDay.ResetsAt != "" {
		if sevenDayReset, err := parseTime(resp.SevenDay.ResetsAt); err == nil {
			info.SevenDay = &UsageProgress{
				Utilization:      resp.SevenDay.Utilization,
				ResetsAt:         &sevenDayReset,
				RemainingSeconds: int(time.Until(sevenDayReset).Seconds()),
			}
			normalizeExpiredUsageProgress(info.SevenDay, now)
		} else {
			log.Printf("Failed to parse SevenDay.ResetsAt: %s, error: %v", resp.SevenDay.ResetsAt, err)
			info.SevenDay = &UsageProgress{
				Utilization: resp.SevenDay.Utilization,
			}
		}
	}

	// 7天Sonnet窗口
	if resp.SevenDaySonnet.ResetsAt != "" {
		if sonnetReset, err := parseTime(resp.SevenDaySonnet.ResetsAt); err == nil {
			info.SevenDaySonnet = &UsageProgress{
				Utilization:      resp.SevenDaySonnet.Utilization,
				ResetsAt:         &sonnetReset,
				RemainingSeconds: int(time.Until(sonnetReset).Seconds()),
			}
			normalizeExpiredUsageProgress(info.SevenDaySonnet, now)
		} else {
			log.Printf("Failed to parse SevenDaySonnet.ResetsAt: %s, error: %v", resp.SevenDaySonnet.ResetsAt, err)
			info.SevenDaySonnet = &UsageProgress{
				Utilization: resp.SevenDaySonnet.Utilization,
			}
		}
	}

	if fable := resp.fableWeeklyWindow(); fable != nil {
		info.SevenDayFable = buildClaudeUsageProgress(fable, now)
	}

	return info
}

func (resp *ClaudeUsageResponse) fableWeeklyWindow() *ClaudeUsageWindow {
	if resp == nil {
		return nil
	}
	var selected *ClaudeUsageLimit
	sawInactiveFable := false
	for i := range resp.Limits {
		limit := &resp.Limits[i]
		if !strings.EqualFold(strings.TrimSpace(limit.Kind), "weekly_scoped") {
			continue
		}
		modelID := ""
		if limit.Scope.Model.ID != nil {
			modelID = *limit.Scope.Model.ID
		}
		displayName := strings.ToLower(strings.TrimSpace(limit.Scope.Model.DisplayName))
		if !isAnthropicFableModel(modelID) && displayName != "fable" {
			continue
		}
		if limit.IsActive != nil && !*limit.IsActive {
			sawInactiveFable = true
			continue
		}
		if limit.Percent == nil || !(*limit.Percent >= 0 && *limit.Percent <= 100) {
			continue
		}
		if selected == nil || *limit.Percent > *selected.Percent {
			selected = limit
		}
	}
	if selected != nil {
		return &ClaudeUsageWindow{Utilization: *selected.Percent, ResetsAt: selected.ResetsAt}
	}
	if sawInactiveFable {
		return nil
	}
	return resp.SevenDayOverageIncluded
}

func buildClaudeUsageProgress(window *ClaudeUsageWindow, now time.Time) *UsageProgress {
	if window == nil {
		return nil
	}
	progress := &UsageProgress{Utilization: window.Utilization}
	if strings.TrimSpace(window.ResetsAt) == "" {
		return progress
	}
	resetAt, err := parseTime(window.ResetsAt)
	if err != nil {
		log.Printf("Failed to parse Claude usage reset time %s: %v", window.ResetsAt, err)
		return progress
	}
	progress.ResetsAt = &resetAt
	progress.RemainingSeconds = int(resetAt.Sub(now).Seconds())
	normalizeExpiredUsageProgress(progress, now)
	return progress
}

// estimateSetupTokenUsage 根据session_window推算Setup Token账号的使用量
func (s *AccountUsageService) estimateSetupTokenUsage(account *Account) *UsageInfo {
	return s.estimateSetupTokenUsageAt(account, time.Now())
}

func (s *AccountUsageService) estimateSetupTokenUsageAt(account *Account, now time.Time) *UsageInfo {
	info := &UsageInfo{}
	if account.IsAnthropicFiveHourWindowAbsent() {
		// 上游已不提供 5h 窗口（Claude Ultra），不展示残留或伪造的 5h 窗口。
		return info
	}

	// 如果有session_window信息
	if account.SessionWindowEnd != nil {
		remaining := int(account.SessionWindowEnd.Sub(now).Seconds())
		if remaining < 0 {
			remaining = 0
		}

		// 优先使用响应头中存储的真实 utilization 值（0-1 小数，转为 0-100 百分比）
		var utilization float64
		var found bool
		if stored, ok := account.Extra["session_window_utilization"]; ok {
			switch v := stored.(type) {
			case float64:
				utilization = v * 100
				found = true
			case json.Number:
				if f, err := v.Float64(); err == nil {
					utilization = f * 100
					found = true
				}
			}
		}

		// 如果没有存储的 utilization，回退到状态估算
		if !found {
			switch account.SessionWindowStatus {
			case "rejected":
				utilization = 100.0
			case "allowed_warning":
				utilization = 80.0
			}
		}

		info.FiveHour = &UsageProgress{
			Utilization:      utilization,
			ResetsAt:         account.SessionWindowEnd,
			RemainingSeconds: remaining,
		}
		normalizeExpiredUsageProgress(info.FiveHour, now)
	} else {
		// 没有窗口信息，返回空数据
		info.FiveHour = &UsageProgress{
			Utilization:      0,
			RemainingSeconds: 0,
		}
	}

	// 周窗口由调用方 applyPassiveAnthropicWeeklyUsage 从被动采样补齐
	return info
}

// GetAccountWindowStats 获取账号在指定时间窗口内的使用统计
// 用于账号列表页面显示当前窗口费用
func (s *AccountUsageService) GetAccountWindowStats(ctx context.Context, accountID int64, startTime time.Time) (*usagestats.AccountStats, error) {
	return s.usageLogRepo.GetAccountWindowStats(ctx, accountID, startTime)
}
