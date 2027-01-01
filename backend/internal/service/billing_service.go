package service

import (
	"context"
	"errors"
	"fmt"

	"log"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/config"
)

// ErrModelPricingUnavailable identifies a missing price independently from
// calculation/storage failures. Gateways may pass a new upstream model through
// while recording a zero-cost usage row for later reconciliation.
var ErrModelPricingUnavailable = errors.New("pricing not found for model")

// APIKeyRateLimitCacheData holds rate limit usage data cached in Redis.
type APIKeyRateLimitCacheData struct {
	Usage5h  float64 `json:"usage_5h"`
	Usage1d  float64 `json:"usage_1d"`
	Usage7d  float64 `json:"usage_7d"`
	Window5h int64   `json:"window_5h"` // unix timestamp, 0 = not started
	Window1d int64   `json:"window_1d"`
	Window7d int64   `json:"window_7d"`
}

// BillingCache defines cache operations for billing service
type BillingCache interface {
	// Balance operations
	GetUserBalance(ctx context.Context, userID int64) (float64, error)
	SetUserBalance(ctx context.Context, userID int64, balance float64) error
	DeductUserBalance(ctx context.Context, userID int64, amount float64) error
	InvalidateUserBalance(ctx context.Context, userID int64) error

	// Subscription operations
	GetSubscriptionCache(ctx context.Context, userID, groupID int64) (*SubscriptionCacheData, error)
	SetSubscriptionCache(ctx context.Context, userID, groupID int64, data *SubscriptionCacheData) error
	UpdateSubscriptionUsage(ctx context.Context, userID, groupID int64, cost float64) error
	InvalidateSubscriptionCache(ctx context.Context, userID, groupID int64) error

	// API Key rate limit operations
	GetAPIKeyRateLimit(ctx context.Context, keyID int64) (*APIKeyRateLimitCacheData, error)
	SetAPIKeyRateLimit(ctx context.Context, keyID int64, data *APIKeyRateLimitCacheData) error
	UpdateAPIKeyRateLimitUsage(ctx context.Context, keyID int64, cost float64) error
	InvalidateAPIKeyRateLimit(ctx context.Context, keyID int64) error
}

// ModelPricing 模型价格配置（per-token价格，与LiteLLM格式一致）
type ModelPricing struct {
	CacheCreation1hPricePerTokenPriority *float64         `json:"priority_cache_write_1h,omitempty"`
	PriorityOverrides                    map[string]bool  `json:"priority_overrides,omitempty"`
	Reference                            *ModelPricing    `json:"-"`
	Snapshot                             *PricingSnapshot `json:"-"`
	InputPricePerToken                   float64          `json:"input"`                               // 每token输入价格 (USD)
	InputPricePerTokenPriority           float64          `json:"priority_input"`                      // priority service tier 下每token输入价格 (USD)
	OutputPricePerToken                  float64          `json:"output"`                              // 每token输出价格 (USD)
	OutputPricePerTokenPriority          float64          `json:"priority_output"`                     // priority service tier 下每token输出价格 (USD)
	CacheCreationPricePerToken           float64          `json:"cache_write"`                         // 缓存创建每token价格 (USD)
	CacheCreationPricePerTokenPriority   float64          `json:"priority_cache_write"`                // priority service tier 下缓存创建每token价格 (USD)
	CacheReadPricePerToken               float64          `json:"cache_read"`                          // 缓存读取每token价格 (USD)
	CacheReadPricePerTokenPriority       float64          `json:"priority_cache_read"`                 // priority service tier 下缓存读取每token价格 (USD)
	CacheCreation5mPrice                 float64          `json:"cache_write_5m"`                      // 5分钟缓存创建每token价格 (USD)
	CacheCreation1hPrice                 float64          `json:"cache_write_1h"`                      // 1小时缓存创建每token价格 (USD)
	SupportsCacheBreakdown               bool             `json:"supports_cache_breakdown"`            // 是否支持详细的缓存分类
	LongContextInputThreshold            int              `json:"long_context_threshold"`              // 超过阈值后按整次会话提升输入价格
	LongContextInputMultiplier           float64          `json:"long_context_input_multiplier"`       // 长上下文整次会话输入倍率
	LongContextOutputMultiplier          float64          `json:"long_context_output_multiplier"`      // 长上下文整次会话输出倍率
	LongContextCacheCreationMultiplier   float64          `json:"long_context_cache_write_multiplier"` // 长上下文整次会话缓存写入价格倍率
	LongContextCacheReadMultiplier       float64          `json:"long_context_cache_read_multiplier"`  // 长上下文整次会话缓存读取价格倍率
	InputImagePricePerToken              float64          `json:"image_input"`                         // 图片输入每 token 价格 (USD)
	OutputImagePricePerToken             float64          `json:"image_output"`                        // 图片输出每 token 价格 (USD)

	// PrioritySynthesized marks Priority prices derived from a multiplier
	// model's reference prices; they are complete prices, including zero.
	PrioritySynthesized bool `json:"priority_synthesized,omitempty"`
	// NoPriorityTier marks models for which OpenAI publishes no Priority/Fast
	// tier: Priority requests bill at Standard unless an administrator set a
	// Priority price override.
	NoPriorityTier bool `json:"no_priority_tier,omitempty"`
}

const (
	openAIGPTLongContextInputThreshold          = 272000
	openAIGPTLongContextInputMultiplier         = 2.0
	openAIGPTLongContextOutputMultiplier        = 1.5
	openAIGPTLongContextCacheCreationMultiplier = 2.0
	openAIGPTLongContextCacheReadMultiplier     = 2.0
	openAIGPT55PriorityMultiplier               = 2.5
)

func normalizeBillingServiceTier(serviceTier string) string {
	return strings.ToLower(strings.TrimSpace(serviceTier))
}

func usePriorityServiceTierPricing(serviceTier string, pricing *ModelPricing) bool {
	if pricing == nil || normalizeBillingServiceTier(serviceTier) != "priority" {
		return false
	}
	return len(pricing.PriorityOverrides) > 0 || pricing.InputPricePerTokenPriority > 0 || pricing.OutputPricePerTokenPriority > 0 ||
		pricing.CacheCreationPricePerTokenPriority > 0 || pricing.CacheReadPricePerTokenPriority > 0
}

// billingServiceTier returns the tier whose prices apply. Priority on a model
// without an official Priority/Fast tier is processed (and billed) at Standard,
// unless an administrator explicitly priced Priority for it.
func billingServiceTier(serviceTier string, pricing *ModelPricing) string {
	tier := normalizeBillingServiceTier(serviceTier)
	if tier == "priority" && pricing != nil && pricing.NoPriorityTier && len(pricing.PriorityOverrides) == 0 {
		return "default"
	}
	return tier
}

func serviceTierCostMultiplier(serviceTier string) float64 {
	switch normalizeBillingServiceTier(serviceTier) {
	case "priority":
		return 2.0
	case "flex":
		return 0.5
	default:
		return 1.0
	}
}

// UsageTokens 使用的token数量
type UsageTokens struct {
	InputTokens           int `json:"input_tokens"`
	OutputTokens          int `json:"output_tokens"`
	CacheCreationTokens   int `json:"cache_creation_tokens"`
	CacheReadTokens       int `json:"cache_read_tokens"`
	CacheCreation5mTokens int `json:"cache_creation_5m_tokens"`
	CacheCreation1hTokens int `json:"cache_creation_1h_tokens"`
}

// ImageUsageTokens separates text and image token categories returned by the Image API.
type ImageUsageTokens struct {
	TextInputTokens   int
	ImageInputTokens  int
	ImageOutputTokens int
}

// CostBreakdown 费用明细
type CostBreakdown struct {
	PricingSnapshot     *PricingSnapshot `json:"pricing_snapshot,omitempty"`
	InputCost           float64          `json:"input_cost"`
	OutputCost          float64          `json:"output_cost"`
	CacheCreationCost   float64          `json:"cache_creation_cost"`
	CacheCreation5mCost float64          `json:"cache_creation_5m_cost"`
	CacheCreation1hCost float64          `json:"cache_creation_1h_cost"`
	CacheReadCost       float64          `json:"cache_read_cost"`
	TotalCost           float64          `json:"total_cost"`
	ActualCost          float64          `json:"actual_cost"` // 应用倍率后的实际费用
}

// BillingService 计费服务
type BillingService struct {
	cfg            *config.Config
	pricingService *PricingService
	fallbackPrices map[string]*ModelPricing // 硬编码回退价格
}

// NewBillingService 创建计费服务实例
func NewBillingService(cfg *config.Config, pricingService *PricingService) *BillingService {
	s := &BillingService{
		cfg:            cfg,
		pricingService: pricingService,
		fallbackPrices: make(map[string]*ModelPricing),
	}

	// 初始化硬编码回退价格（当动态价格不可用时使用）
	s.initFallbackPricing()

	return s
}

// initFallbackPricing 初始化硬编码回退价格（当动态价格不可用时使用）
// 价格单位：USD per token（与LiteLLM格式一致）
func (s *BillingService) initFallbackPricing() {
	// Claude Fable/Mythos 5
	s.fallbackPrices["claude-fable-5"] = &ModelPricing{
		InputPricePerToken:         10e-6,   // $10 per MTok
		OutputPricePerToken:        50e-6,   // $50 per MTok
		CacheCreationPricePerToken: 12.5e-6, // $12.50 per MTok
		CacheReadPricePerToken:     1e-6,    // $1 per MTok
		CacheCreation5mPrice:       12.5e-6, // $12.50 per MTok
		CacheCreation1hPrice:       20e-6,   // $20 per MTok
		SupportsCacheBreakdown:     true,
	}
	s.fallbackPrices["claude-mythos-5"] = s.fallbackPrices["claude-fable-5"]

	// Claude 4.5 Opus
	s.fallbackPrices["claude-opus-4.5"] = &ModelPricing{
		InputPricePerToken:         5e-6,    // $5 per MTok
		OutputPricePerToken:        25e-6,   // $25 per MTok
		CacheCreationPricePerToken: 6.25e-6, // $6.25 per MTok
		CacheReadPricePerToken:     0.5e-6,  // $0.50 per MTok
		SupportsCacheBreakdown:     false,
	}

	// Claude 4 Sonnet
	s.fallbackPrices["claude-sonnet-4"] = &ModelPricing{
		InputPricePerToken:         3e-6,    // $3 per MTok
		OutputPricePerToken:        15e-6,   // $15 per MTok
		CacheCreationPricePerToken: 3.75e-6, // $3.75 per MTok
		CacheReadPricePerToken:     0.3e-6,  // $0.30 per MTok
		SupportsCacheBreakdown:     false,
	}

	// Claude 3.5 Sonnet
	s.fallbackPrices["claude-3-5-sonnet"] = &ModelPricing{
		InputPricePerToken:         3e-6,    // $3 per MTok
		OutputPricePerToken:        15e-6,   // $15 per MTok
		CacheCreationPricePerToken: 3.75e-6, // $3.75 per MTok
		CacheReadPricePerToken:     0.3e-6,  // $0.30 per MTok
		SupportsCacheBreakdown:     false,
	}

	// Claude 3.5 Haiku
	s.fallbackPrices["claude-3-5-haiku"] = &ModelPricing{
		InputPricePerToken:         1e-6,    // $1 per MTok
		OutputPricePerToken:        5e-6,    // $5 per MTok
		CacheCreationPricePerToken: 1.25e-6, // $1.25 per MTok
		CacheReadPricePerToken:     0.1e-6,  // $0.10 per MTok
		SupportsCacheBreakdown:     false,
	}

	// Claude 3 Opus
	s.fallbackPrices["claude-3-opus"] = &ModelPricing{
		InputPricePerToken:         15e-6,    // $15 per MTok
		OutputPricePerToken:        75e-6,    // $75 per MTok
		CacheCreationPricePerToken: 18.75e-6, // $18.75 per MTok
		CacheReadPricePerToken:     1.5e-6,   // $1.50 per MTok
		SupportsCacheBreakdown:     false,
	}

	// Claude 3 Haiku
	s.fallbackPrices["claude-3-haiku"] = &ModelPricing{
		InputPricePerToken:         0.25e-6, // $0.25 per MTok
		OutputPricePerToken:        1.25e-6, // $1.25 per MTok
		CacheCreationPricePerToken: 0.3e-6,  // $0.30 per MTok
		CacheReadPricePerToken:     0.03e-6, // $0.03 per MTok
		SupportsCacheBreakdown:     false,
	}

	// Claude 4.6 Opus (与4.5同价)
	s.fallbackPrices["claude-opus-4.6"] = s.fallbackPrices["claude-opus-4.5"]

	// Gemini 3.1 Pro. Kept after the Gemini platform was retired: API-key
	// relays on supported platforms may still serve Gemini model IDs when
	// permitted by their model policies (group/account model rules,
	// model_mapping).
	s.fallbackPrices["gemini-3.1-pro"] = &ModelPricing{
		InputPricePerToken:         2e-6,   // $2 per MTok
		OutputPricePerToken:        12e-6,  // $12 per MTok
		CacheCreationPricePerToken: 2e-6,   // $2 per MTok
		CacheReadPricePerToken:     0.2e-6, // $0.20 per MTok
		SupportsCacheBreakdown:     false,
	}
}

// getFallbackPricing 根据模型系列获取回退价格。
// 这里仅保留 Anthropic/Gemini 等非 OpenAI 家族回退；
// OpenAI 必须依赖动态价格数据，避免近似计费。
func (s *BillingService) getFallbackPricing(model string) *ModelPricing {
	modelLower := strings.ToLower(model)

	// 按模型系列匹配
	if strings.Contains(modelLower, "fable") {
		return s.fallbackPrices["claude-fable-5"]
	}
	if strings.Contains(modelLower, "mythos") {
		return s.fallbackPrices["claude-mythos-5"]
	}
	if strings.Contains(modelLower, "opus") {
		if strings.Contains(modelLower, "4.6") || strings.Contains(modelLower, "4-6") {
			return s.fallbackPrices["claude-opus-4.6"]
		}
		if strings.Contains(modelLower, "4.5") || strings.Contains(modelLower, "4-5") {
			return s.fallbackPrices["claude-opus-4.5"]
		}
		return s.fallbackPrices["claude-3-opus"]
	}
	if strings.Contains(modelLower, "sonnet") {
		if strings.Contains(modelLower, "4") && !strings.Contains(modelLower, "3") {
			return s.fallbackPrices["claude-sonnet-4"]
		}
		return s.fallbackPrices["claude-3-5-sonnet"]
	}
	if strings.Contains(modelLower, "haiku") {
		if strings.Contains(modelLower, "3-5") || strings.Contains(modelLower, "3.5") {
			return s.fallbackPrices["claude-3-5-haiku"]
		}
		return s.fallbackPrices["claude-3-haiku"]
	}
	if strings.Contains(modelLower, "gemini-3.1-pro") || strings.Contains(modelLower, "gemini-3-1-pro") {
		return s.fallbackPrices["gemini-3.1-pro"]
	}

	return nil
}

// GetModelPricing 获取模型价格配置
func (s *BillingService) GetModelPricing(model string) (*ModelPricing, error) {
	// 标准化模型名称（转小写）
	model = strings.ToLower(strings.TrimSpace(model))
	r := pricingResolution{BilledModel: model, LookupModel: model, ResolvedModel: model, Source: "hardcoded_fallback", Version: "fallback-v1"}
	if s.pricingService != nil {
		r = s.pricingService.ResolvePricing(model)
	}

	// 1. 优先从动态价格服务获取
	if s.pricingService != nil {
		litellmPricing := r.Dynamic
		if litellmPricing != nil {
			if fallback := s.getFallbackPricing(r.LookupModel); fallback != nil && isInvalidDynamicPricing(litellmPricing) {
				log.Printf("[Billing] Ignoring invalid dynamic pricing for model: %s", model)
				r = s.fallbackPricingResolution(r, fallback)
				return s.finishModelPricing(fallback, r), nil
			}
			// 启用 5m/1h 分类计费的条件：
			// 1. 存在 1h 价格
			// 2. 1h 价格 > 5m 价格（防止 LiteLLM 数据错误导致少收费）
			price5m := litellmPricing.CacheCreationInputTokenCost
			price1h := litellmPricing.CacheCreationInputTokenCostAbove1hr
			enableBreakdown := price1h > 0 && price1h > price5m
			return s.finishModelPricing(&ModelPricing{
				InputPricePerToken:                 litellmPricing.InputCostPerToken,
				InputPricePerTokenPriority:         litellmPricing.InputCostPerTokenPriority,
				OutputPricePerToken:                litellmPricing.OutputCostPerToken,
				OutputPricePerTokenPriority:        litellmPricing.OutputCostPerTokenPriority,
				CacheCreationPricePerToken:         litellmPricing.CacheCreationInputTokenCost,
				CacheCreationPricePerTokenPriority: litellmPricing.CacheCreationInputTokenCostPriority,
				CacheReadPricePerToken:             litellmPricing.CacheReadInputTokenCost,
				CacheReadPricePerTokenPriority:     litellmPricing.CacheReadInputTokenCostPriority,
				CacheCreation5mPrice:               price5m,
				CacheCreation1hPrice:               price1h,
				SupportsCacheBreakdown:             enableBreakdown,
				NoPriorityTier:                     litellmPricing.NoPriorityTier,
				LongContextInputThreshold:          litellmPricing.LongContextInputTokenThreshold,
				LongContextInputMultiplier:         litellmPricing.LongContextInputCostMultiplier,
				LongContextOutputMultiplier:        litellmPricing.LongContextOutputCostMultiplier,
				LongContextCacheCreationMultiplier: litellmPricing.LongContextCacheCreationCostMultiplier,
				LongContextCacheReadMultiplier:     litellmPricing.LongContextCacheReadCostMultiplier,
				InputImagePricePerToken:            litellmPricing.InputCostPerImageToken,
				OutputImagePricePerToken:           litellmPricing.OutputCostPerImageToken,
			}, r), nil
		}
	}

	// 2. 使用硬编码回退价格（仅限非 OpenAI 家族）
	fallback := s.getFallbackPricing(r.LookupModel)
	if fallback != nil {
		log.Printf("[Billing] Using fallback pricing for model: %s", model)
		r = s.fallbackPricingResolution(r, fallback)
		return s.finishModelPricing(fallback, r), nil
	}

	return nil, fmt.Errorf("%w: %s", ErrModelPricingUnavailable, model)
}

func isInvalidDynamicPricing(pricing *LiteLLMModelPricing) bool {
	if pricing == nil {
		return true
	}
	return pricing.InputCostPerToken <= 0 || pricing.OutputCostPerToken <= 0
}

// HasModelPricing 检查模型是否有可用的定价数据
func (s *BillingService) HasModelPricing(model string) bool {
	pricing, err := s.GetModelPricing(model)
	return err == nil && pricing != nil
}

// CalculateCost 计算使用费用
func (s *BillingService) CalculateCost(model string, tokens UsageTokens, rateMultiplier float64) (*CostBreakdown, error) {
	return s.CalculateCostWithServiceTier(model, tokens, rateMultiplier, "")
}

// CalculateImageTokenCost bills the Image API's text-input, image-input, and
// image-output token categories without falling back to a guessed per-image price.
func (s *BillingService) CalculateImageTokenCost(model string, tokens ImageUsageTokens, rateMultiplier float64) (*CostBreakdown, error) {
	pricing, err := s.GetModelPricing(model)
	if err != nil {
		return nil, err
	}
	if pricing.InputPricePerToken <= 0 || pricing.InputImagePricePerToken <= 0 || pricing.OutputImagePricePerToken <= 0 {
		return nil, fmt.Errorf("%w: image token pricing incomplete for %s", ErrModelPricingUnavailable, model)
	}
	breakdown := &CostBreakdown{
		InputCost: float64(tokens.TextInputTokens)*pricing.InputPricePerToken +
			float64(tokens.ImageInputTokens)*pricing.InputImagePricePerToken,
		OutputCost: float64(tokens.ImageOutputTokens) * pricing.OutputImagePricePerToken,
	}
	breakdown.TotalCost = breakdown.InputCost + breakdown.OutputCost
	if rateMultiplier < 0 {
		rateMultiplier = 1
	}
	breakdown.ActualCost = breakdown.TotalCost * rateMultiplier
	return breakdown, nil
}

func (s *BillingService) CalculateCostWithServiceTier(model string, tokens UsageTokens, rateMultiplier float64, serviceTier string) (*CostBreakdown, error) {
	pricing, err := s.GetModelPricing(model)
	if err != nil {
		return nil, err
	}

	return s.calculateCostAndSnapshot(model, tokens, rateMultiplier, serviceTier, pricing), nil
}

// knownThinkingSuffixes lists the exact thinking-tier suffixes stripped at
// most once during strict Antigravity pricing lookup.
var knownThinkingSuffixes = []string{
	"-minimal",
	"-medium",
	"-xhigh",
	"-high",
	"-low",
}

func stripOneThinkingSuffix(model string) (string, bool) {
	for _, sfx := range knownThinkingSuffixes {
		if strings.HasSuffix(model, sfx) {
			base := strings.TrimSuffix(model, sfx)
			if base != "" {
				return base, true
			}
		}
	}
	return "", false
}

func mergeModelPriceOverride(high, low ModelPriceOverride) ModelPriceOverride {
	pick := func(a, b *float64) *float64 {
		if a != nil {
			v := *a
			return &v
		}
		if b != nil {
			v := *b
			return &v
		}
		return nil
	}
	return ModelPriceOverride{
		Input:              pick(high.Input, low.Input),
		Output:             pick(high.Output, low.Output),
		CacheRead:          pick(high.CacheRead, low.CacheRead),
		CacheWrite5m:       pick(high.CacheWrite5m, low.CacheWrite5m),
		CacheWrite1h:       pick(high.CacheWrite1h, low.CacheWrite1h),
		PriorityInput:      pick(high.PriorityInput, low.PriorityInput),
		PriorityOutput:     pick(high.PriorityOutput, low.PriorityOutput),
		PriorityCacheRead:  pick(high.PriorityCacheRead, low.PriorityCacheRead),
		PriorityCacheWrite: pick(high.PriorityCacheWrite, low.PriorityCacheWrite),
	}
}

func (s *BillingService) buildExactModelPricing(r pricingResolution) (*ModelPricing, bool) {
	if r.Dynamic != nil && !isInvalidDynamicPricing(r.Dynamic) {
		price5m := r.Dynamic.CacheCreationInputTokenCost
		price1h := r.Dynamic.CacheCreationInputTokenCostAbove1hr
		enableBreakdown := price1h > 0 && price1h > price5m
		return s.finishModelPricing(&ModelPricing{
			InputPricePerToken:                 r.Dynamic.InputCostPerToken,
			InputPricePerTokenPriority:         r.Dynamic.InputCostPerTokenPriority,
			OutputPricePerToken:                r.Dynamic.OutputCostPerToken,
			OutputPricePerTokenPriority:        r.Dynamic.OutputCostPerTokenPriority,
			CacheCreationPricePerToken:         r.Dynamic.CacheCreationInputTokenCost,
			CacheCreationPricePerTokenPriority: r.Dynamic.CacheCreationInputTokenCostPriority,
			CacheReadPricePerToken:             r.Dynamic.CacheReadInputTokenCost,
			CacheReadPricePerTokenPriority:     r.Dynamic.CacheReadInputTokenCostPriority,
			CacheCreation5mPrice:               price5m,
			CacheCreation1hPrice:               price1h,
			SupportsCacheBreakdown:             enableBreakdown,
			NoPriorityTier:                     r.Dynamic.NoPriorityTier,
			LongContextInputThreshold:          r.Dynamic.LongContextInputTokenThreshold,
			LongContextInputMultiplier:         r.Dynamic.LongContextInputCostMultiplier,
			LongContextOutputMultiplier:        r.Dynamic.LongContextOutputCostMultiplier,
			LongContextCacheCreationMultiplier: r.Dynamic.LongContextCacheCreationCostMultiplier,
			LongContextCacheReadMultiplier:     r.Dynamic.LongContextCacheReadCostMultiplier,
			InputImagePricePerToken:            r.Dynamic.InputCostPerImageToken,
			OutputImagePricePerToken:           r.Dynamic.OutputCostPerImageToken,
		}, r), true
	}
	// Without a valid base price, only an override that explicitly provides
	// both input and output unit prices (zero allowed) counts as priced.
	if r.Override.Input != nil && r.Override.Output != nil {
		r.Source = "override"
		return s.finishModelPricing(&ModelPricing{}, r), true
	}
	return nil, false
}

func (s *BillingService) resolveAntigravityExactPricingFrom(cand string, bare pricingResolution, higherOverride ModelPriceOverride) (*ModelPricing, bool, bool) {
	effOverride := mergeModelPriceOverride(higherOverride, bare.Override)
	if bare.Dynamic != nil && !isInvalidDynamicPricing(bare.Dynamic) {
		bare.Override = effOverride
		if pricing, ok := s.buildExactModelPricing(bare); ok {
			return pricing, true, false
		}
	}
	if bare.Override.Input != nil && bare.Override.Output != nil {
		bare.Override = effOverride
		bare.Dynamic = nil
		if pricing, ok := s.buildExactModelPricing(bare); ok {
			return pricing, true, false
		}
	}
	// An explicit dangling/invalid alias on cand must not be bypassed by
	// provider-prefix or thinking-suffix fallback.
	if bare.Alias != "" {
		return nil, false, true
	}
	if strings.HasPrefix(cand, "gemini-") && !strings.Contains(cand, "/") {
		var fallbackOverrideRes *pricingResolution
		for _, prefix := range []string{"gemini/", "vertex_ai/"} {
			pref := s.pricingService.ResolveExactPricing(prefix + cand)
			merged := mergeModelPriceOverride(effOverride, pref.Override)
			if pref.Dynamic != nil && !isInvalidDynamicPricing(pref.Dynamic) {
				pref.Override = merged
				if pricing, ok := s.buildExactModelPricing(pref); ok {
					return pricing, true, false
				}
			}
			// A complete admin override on the higher-priority prefix key
			// (e.g. gemini/<cand>) must win over a lower-priority provider's
			// dynamic price (e.g. vertex_ai/<cand>).
			if pref.Override.Input != nil && pref.Override.Output != nil {
				pref.Override = merged
				pref.Dynamic = nil
				if pricing, ok := s.buildExactModelPricing(pref); ok {
					return pricing, true, false
				}
			}
			// A dangling/invalid explicit alias on a provider-prefixed key
			// must block further provider-prefix and thinking-suffix fallback.
			if pref.Alias != "" {
				return nil, false, true
			}
			if fallbackOverrideRes == nil && !pref.Override.Empty() && merged.Input != nil && merged.Output != nil {
				pref.Override = merged
				pref.Dynamic = nil
				cp := pref
				fallbackOverrideRes = &cp
			}
		}
		if fallbackOverrideRes != nil {
			if pricing, ok := s.buildExactModelPricing(*fallbackOverrideRes); ok {
				return pricing, true, false
			}
		}
	}
	if effOverride.Input != nil && effOverride.Output != nil {
		bare.Override = effOverride
		bare.Dynamic = nil
		if pricing, ok := s.buildExactModelPricing(bare); ok {
			return pricing, true, false
		}
	}
	return nil, false, false
}

// CalculateExactCostWithThinkingSuffixFallback performs strict pricing for the
// Antigravity gateway:
//  1. Exact lookup on normalized requestedModel (bare key/alias/override first,
//     then gemini/<cand> and vertex_ai/<cand> for unprefixed gemini-* models).
//  2. At most one strip of a known thinking suffix (-minimal/-low/-medium/-high/-xhigh)
//     followed by the same exact lookup on the base model name. Double-suffixed
//     names (where the stripped base still ends in a known thinking suffix) are
//     rejected so intermediate keys such as gemini/gemini-helium-medium cannot
//     match gemini-helium-medium-low.
//  3. Explicit dangling/invalid aliases on bare or provider-prefixed candidates
//     block further prefix and suffix fallback.
//  4. Partial and explicit-zero admin overrides are merged field-by-field with
//     precedence: requestedModel > stripped base > matched provider-prefixed key.
//  5. If still unpriced, returns (&CostBreakdown{}, true, nil) without any
//     fuzzy/prefix match or hardcoded family fallback.
//
// GetAntigravityExactModelPricing resolves the exact model pricing used by
// Antigravity (exact match, with at most one thinking-suffix strip).
func (s *BillingService) GetAntigravityExactModelPricing(requestedModel string) (*ModelPricing, bool) {
	reqModel := strings.ToLower(strings.TrimSpace(requestedModel))
	if s == nil || s.pricingService == nil || reqModel == "" {
		return nil, false
	}
	reqRes := s.pricingService.ResolveExactPricing(reqModel)
	pricing, ok, blocked := s.resolveAntigravityExactPricingFrom(reqModel, reqRes, ModelPriceOverride{})
	if !ok && !blocked {
		if base, stripped := stripOneThinkingSuffix(reqModel); stripped {
			if _, doubleSuffix := stripOneThinkingSuffix(base); !doubleSuffix {
				baseRes := s.pricingService.ResolveExactPricing(base)
				pricing, ok, _ = s.resolveAntigravityExactPricingFrom(base, baseRes, reqRes.Override)
			}
		}
	}
	if !ok || pricing == nil {
		return nil, false
	}
	return pricing, true
}

func (s *BillingService) CalculateExactCostWithThinkingSuffixFallback(
	requestedModel string,
	tokens UsageTokens,
	multiplier float64,
) (*CostBreakdown, bool, error) {
	reqModel := strings.ToLower(strings.TrimSpace(requestedModel))
	pricing, ok := s.GetAntigravityExactModelPricing(reqModel)
	if !ok || pricing == nil {
		return &CostBreakdown{}, true, nil
	}
	if pricing.Snapshot != nil {
		pricing.Snapshot.BilledModel = reqModel
	}
	return s.calculateCostAndSnapshot(reqModel, tokens, multiplier, "", pricing), false, nil
}
func (s *BillingService) calculateCostAndSnapshot(model string, tokens UsageTokens, rateMultiplier float64, serviceTier string, pricing *ModelPricing) *CostBreakdown {
	cost := s.calculateTokenCost(tokens, rateMultiplier, serviceTier, pricing)
	if pricing.Snapshot != nil {
		snapshot := *pricing.Snapshot
		effective := *pricing
		effective.Reference = nil
		effective.Snapshot = nil
		snapshot.Effective = &effective
		snapshot.ServiceTier = normalizeBillingServiceTier(serviceTier)
		billedTier := billingServiceTier(serviceTier, pricing)
		snapshot.PriorityBilledAsStandard = snapshot.ServiceTier == "priority" && billedTier != "priority"
		snapshot.LongContext = &LongContextPricing{
			Applied: s.shouldApplySessionLongContextPricing(tokens, pricing),
			Mode:    "whole_request", Threshold: pricing.LongContextInputThreshold,
			TotalInputTokens: tokens.InputTokens + tokens.CacheCreationTokens + tokens.CacheReadTokens,
			InputMultiplier:  pricing.LongContextInputMultiplier, OutputMultiplier: pricing.LongContextOutputMultiplier,
			CacheReadMultiplier: pricing.LongContextCacheReadMultiplier, CacheWriteMultiplier: pricing.LongContextCacheCreationMultiplier,
		}
		snapshot.ReferenceTotalCost = s.calculateTokenCost(tokens, 1, serviceTier, pricing.Reference).TotalCost
		cost.PricingSnapshot = &snapshot
	}
	return cost
}
func (s *BillingService) calculateTokenCost(tokens UsageTokens, rateMultiplier float64, serviceTier string, pricing *ModelPricing) *CostBreakdown {
	breakdown := &CostBreakdown{}
	inputPricePerToken := pricing.InputPricePerToken
	outputPricePerToken := pricing.OutputPricePerToken
	cacheCreationPricePerToken := pricing.CacheCreationPricePerToken
	cacheCreation5mPrice := pricing.CacheCreation5mPrice
	cacheCreation1hPrice := pricing.CacheCreation1hPrice
	cacheReadPricePerToken := pricing.CacheReadPricePerToken
	serviceTier = billingServiceTier(serviceTier, pricing)
	tierMultiplier := 1.0
	// The whole-request long-context multipliers apply on top of every tier's
	// unit prices, Priority/Fast included (official Fast long-context prices
	// are the Fast prices times the same multipliers).
	longContextPricing := s.shouldApplySessionLongContextPricing(tokens, pricing)
	if usePriorityServiceTierPricing(serviceTier, pricing) || (normalizeBillingServiceTier(serviceTier) == "priority" && pricing.Snapshot != nil && pricing.Reference != nil && usePriorityServiceTierPricing(serviceTier, pricing.Reference)) {
		// A zero native price means "not published" and keeps the Standard
		// price; synthesized and administrator prices are complete.
		explicit := func(price float64, field string) bool {
			return price > 0 || pricing.PrioritySynthesized || pricing.PriorityOverrides[field]
		}
		if explicit(pricing.InputPricePerTokenPriority, "priority_input") {
			inputPricePerToken = pricing.InputPricePerTokenPriority
		}
		if explicit(pricing.OutputPricePerTokenPriority, "priority_output") {
			outputPricePerToken = pricing.OutputPricePerTokenPriority
		}
		if explicit(pricing.CacheCreationPricePerTokenPriority, "priority_cache_write") {
			cacheCreationPricePerToken = pricing.CacheCreationPricePerTokenPriority
			cacheCreation5mPrice = pricing.CacheCreationPricePerTokenPriority
		}
		if pricing.CacheCreation1hPricePerTokenPriority != nil {
			cacheCreation1hPrice = *pricing.CacheCreation1hPricePerTokenPriority
		}
		if explicit(pricing.CacheReadPricePerTokenPriority, "priority_cache_read") {
			cacheReadPricePerToken = pricing.CacheReadPricePerTokenPriority
		}
	} else {
		tierMultiplier = serviceTierCostMultiplier(serviceTier)
	}
	if longContextPricing {
		inputPricePerToken *= pricing.LongContextInputMultiplier
		outputPricePerToken *= pricing.LongContextOutputMultiplier
		cacheCreationPricePerToken *= pricing.LongContextCacheCreationMultiplier
		cacheCreation5mPrice *= pricing.LongContextCacheCreationMultiplier
		cacheCreation1hPrice *= pricing.LongContextCacheCreationMultiplier
		cacheReadPricePerToken *= pricing.LongContextCacheReadMultiplier
	}

	// 计算输入token费用（使用per-token价格）
	breakdown.InputCost = float64(tokens.InputTokens) * inputPricePerToken

	// 计算输出token费用
	breakdown.OutputCost = float64(tokens.OutputTokens) * outputPricePerToken

	// 计算缓存费用。保留 5m/1h 分项，供使用明细展示；CacheCreationCost
	// 仍是两项之和，保持现有扣费语义不变。
	if pricing.SupportsCacheBreakdown {
		// 支持详细缓存分类的模型（5分钟/1小时缓存，价格为 per-token）
		if tokens.CacheCreation5mTokens == 0 && tokens.CacheCreation1hTokens == 0 && tokens.CacheCreationTokens > 0 {
			// API 未返回 ephemeral 明细，回退到全部按 5m 单价计费
			breakdown.CacheCreation5mCost = float64(tokens.CacheCreationTokens) * cacheCreation5mPrice
		} else {
			breakdown.CacheCreation5mCost = float64(tokens.CacheCreation5mTokens) * cacheCreation5mPrice
			breakdown.CacheCreation1hCost = float64(tokens.CacheCreation1hTokens) * cacheCreation1hPrice
		}
	} else {
		// 标准缓存创建价格（per-token）
		breakdown.CacheCreation5mCost = float64(tokens.CacheCreation5mTokens) * cacheCreationPricePerToken
		breakdown.CacheCreation1hCost = float64(tokens.CacheCreation1hTokens) * cacheCreationPricePerToken
		if tokens.CacheCreation5mTokens == 0 && tokens.CacheCreation1hTokens == 0 {
			breakdown.CacheCreation5mCost = float64(tokens.CacheCreationTokens) * cacheCreationPricePerToken
		}
	}
	breakdown.CacheCreationCost = breakdown.CacheCreation5mCost + breakdown.CacheCreation1hCost

	breakdown.CacheReadCost = float64(tokens.CacheReadTokens) * cacheReadPricePerToken

	if tierMultiplier != 1.0 {
		breakdown.InputCost *= tierMultiplier
		breakdown.OutputCost *= tierMultiplier
		breakdown.CacheCreationCost *= tierMultiplier
		breakdown.CacheCreation5mCost *= tierMultiplier
		breakdown.CacheCreation1hCost *= tierMultiplier
		breakdown.CacheReadCost *= tierMultiplier
	}

	// 计算总费用
	breakdown.TotalCost = breakdown.InputCost + breakdown.OutputCost +
		breakdown.CacheCreationCost + breakdown.CacheReadCost

	// 应用倍率计算实际费用
	// 显式 0 倍率表示免费；仅负数沿用无效倍率的回退行为。
	if rateMultiplier < 0 {
		rateMultiplier = 1.0
	}
	breakdown.ActualCost = breakdown.TotalCost * rateMultiplier

	return breakdown
}

func (s *BillingService) applyModelSpecificPricingPolicy(model string, pricing *ModelPricing) *ModelPricing {
	if pricing == nil {
		return nil
	}
	isLongContextModel := isOpenAILongContextGPTModel(model)
	isGPT55 := isOpenAIGPT55Model(model)
	isGPT55Pro := isOpenAIGPT55ProModel(model)
	if !isLongContextModel && !isGPT55Pro {
		return pricing
	}
	cloned := *pricing
	changed := false
	if isGPT55 {
		// LiteLLM snapshots have lagged the official 2.5x GPT-5.5 Priority price.
		// Derive these fields from the standard prices so stale 2x data cannot underbill.
		if cloned.InputPricePerToken > 0 {
			cloned.InputPricePerTokenPriority = cloned.InputPricePerToken * openAIGPT55PriorityMultiplier
			changed = true
		}
		if cloned.OutputPricePerToken > 0 {
			cloned.OutputPricePerTokenPriority = cloned.OutputPricePerToken * openAIGPT55PriorityMultiplier
			changed = true
		}
		if cloned.CacheReadPricePerToken > 0 {
			cloned.CacheReadPricePerTokenPriority = cloned.CacheReadPricePerToken * openAIGPT55PriorityMultiplier
			changed = true
		}
	}
	if isGPT55Pro && cloned.InputPricePerToken > 0 && cloned.CacheReadPricePerToken != cloned.InputPricePerToken {
		// GPT-5.5 Pro has no cached-input discount; keep this official exception
		// independent from a community pricing feed's cache-read value.
		cloned.CacheReadPricePerToken = cloned.InputPricePerToken
		changed = true
	}
	if isLongContextModel {
		if cloned.LongContextInputThreshold <= 0 {
			cloned.LongContextInputThreshold = openAIGPTLongContextInputThreshold
			changed = true
		}
		if cloned.LongContextInputMultiplier <= 0 {
			cloned.LongContextInputMultiplier = openAIGPTLongContextInputMultiplier
			changed = true
		}
		if cloned.LongContextOutputMultiplier <= 0 {
			cloned.LongContextOutputMultiplier = openAIGPTLongContextOutputMultiplier
			changed = true
		}
		if cloned.LongContextCacheCreationMultiplier <= 0 {
			cloned.LongContextCacheCreationMultiplier = openAIGPTLongContextCacheCreationMultiplier
			changed = true
		}
		if cloned.LongContextCacheReadMultiplier <= 0 {
			cloned.LongContextCacheReadMultiplier = openAIGPTLongContextCacheReadMultiplier
			changed = true
		}
	}
	if !changed {
		return pricing
	}
	return &cloned
}

// fillMissingLongContextMultipliers sets a category without a long-context
// price (multiplier 0, after model-specific policies) to its short-context
// price (1) when the whole-request rule is active, so billing, snapshots and
// the pricing page agree and no category becomes free above the threshold.
func fillMissingLongContextMultipliers(p *ModelPricing) {
	if p == nil || p.LongContextInputThreshold <= 0 || (p.LongContextInputMultiplier <= 1 && p.LongContextOutputMultiplier <= 1 &&
		p.LongContextCacheCreationMultiplier <= 1 && p.LongContextCacheReadMultiplier <= 1) {
		return
	}
	for _, m := range []*float64{&p.LongContextInputMultiplier, &p.LongContextOutputMultiplier,
		&p.LongContextCacheCreationMultiplier, &p.LongContextCacheReadMultiplier} {
		if *m <= 0 {
			*m = 1
		}
	}
}

func (s *BillingService) shouldApplySessionLongContextPricing(tokens UsageTokens, pricing *ModelPricing) bool {
	if pricing == nil || pricing.LongContextInputThreshold <= 0 {
		return false
	}
	if pricing.LongContextInputMultiplier <= 1 && pricing.LongContextOutputMultiplier <= 1 &&
		pricing.LongContextCacheCreationMultiplier <= 1 && pricing.LongContextCacheReadMultiplier <= 1 {
		return false
	}
	totalInputTokens := tokens.InputTokens + tokens.CacheCreationTokens + tokens.CacheReadTokens
	return totalInputTokens > pricing.LongContextInputThreshold
}

func isOpenAILongContextGPTModel(model string) bool {
	normalized := normalizeOpenAIModelForBillingPolicy(model)
	switch normalized {
	case "gpt-5.4", "gpt-5.4-pro",
		"gpt-5.5", "gpt-5.5-pro",
		"gpt-5.6", "gpt-5.6-sol", "gpt-5.6-terra", "gpt-5.6-luna":
		return true
	default:
		return false
	}
}

func isOpenAIGPT55ProModel(model string) bool {
	return normalizeOpenAIModelForBillingPolicy(model) == "gpt-5.5-pro"
}

func isOpenAIGPT55Model(model string) bool {
	return normalizeOpenAIModelForBillingPolicy(model) == "gpt-5.5"
}

func normalizeOpenAIModelForBillingPolicy(model string) string {
	normalized := normalizeCodexModel(strings.TrimSpace(strings.ToLower(model)))
	return openAIModelDatePattern.ReplaceAllString(normalized, "")
}

// CalculateCostWithConfig 使用配置中的默认倍率计算费用
func (s *BillingService) CalculateCostWithConfig(model string, tokens UsageTokens) (*CostBreakdown, error) {
	multiplier := s.cfg.Default.RateMultiplier
	if multiplier <= 0 {
		multiplier = 1.0
	}
	return s.CalculateCost(model, tokens, multiplier)
}

// ListSupportedModels 列出所有支持的模型（现在总是返回true，因为有模糊匹配）
func (s *BillingService) ListSupportedModels() []string {
	models := make([]string, 0)
	// 返回回退价格支持的模型系列
	for model := range s.fallbackPrices {
		models = append(models, model)
	}
	return models
}

// IsModelSupported 检查模型是否支持（现在总是返回true，因为有模糊匹配回退）
func (s *BillingService) IsModelSupported(model string) bool {
	// 所有Claude模型都有回退价格支持
	modelLower := strings.ToLower(model)
	return strings.Contains(modelLower, "claude") ||
		strings.Contains(modelLower, "opus") ||
		strings.Contains(modelLower, "sonnet") ||
		strings.Contains(modelLower, "haiku")
}

// GetEstimatedCost 估算费用（用于前端展示）
func (s *BillingService) GetEstimatedCost(model string, estimatedInputTokens, estimatedOutputTokens int) (float64, error) {
	tokens := UsageTokens{
		InputTokens:  estimatedInputTokens,
		OutputTokens: estimatedOutputTokens,
	}

	breakdown, err := s.CalculateCostWithConfig(model, tokens)
	if err != nil {
		return 0, err
	}

	return breakdown.ActualCost, nil
}

// GetPricingServiceStatus 获取价格服务状态
func (s *BillingService) GetPricingServiceStatus() map[string]any {
	if s.pricingService != nil {
		return s.pricingService.GetStatus()
	}
	return map[string]any{
		"model_count":  len(s.fallbackPrices),
		"last_updated": "using fallback",
		"local_hash":   "N/A",
	}
}

// ForceUpdatePricing 强制更新价格数据
func (s *BillingService) ForceUpdatePricing() error {
	if s.pricingService != nil {
		return s.pricingService.ForceUpdate()
	}
	return fmt.Errorf("pricing service not initialized")
}

// ImagePriceConfig 图片计费配置
type ImagePriceConfig struct {
	Price1K *float64 // 1K 尺寸价格（nil 表示使用默认值）
	Price2K *float64 // 2K 尺寸价格（nil 表示使用默认值）
	Price4K *float64 // 4K 尺寸价格（nil 表示使用默认值）
}

// CalculateImageCost 计算图片生成费用
// model: 请求的模型名称（用于获取 LiteLLM 默认价格）
// imageSize: 图片尺寸 "1K", "2K", "4K"
// imageCount: 生成的图片数量
// groupConfig: 分组配置的价格（可能为 nil，表示使用默认值）
// rateMultiplier: 费率倍数
func (s *BillingService) CalculateImageCost(model string, imageSize string, imageCount int, groupConfig *ImagePriceConfig, rateMultiplier float64) *CostBreakdown {
	if imageCount <= 0 {
		return &CostBreakdown{}
	}

	// 获取单价
	unitPrice := s.getImageUnitPrice(model, imageSize, groupConfig)

	// 计算总费用
	totalCost := unitPrice * float64(imageCount)

	// 应用倍率
	if rateMultiplier < 0 {
		rateMultiplier = 1.0
	}
	actualCost := totalCost * rateMultiplier

	return &CostBreakdown{
		TotalCost:  totalCost,
		ActualCost: actualCost,
	}
}

// getImageUnitPrice 获取图片单价
func (s *BillingService) getImageUnitPrice(model string, imageSize string, groupConfig *ImagePriceConfig) float64 {
	// 优先使用分组配置的价格
	if groupConfig != nil {
		switch imageSize {
		case "1K":
			if groupConfig.Price1K != nil {
				return *groupConfig.Price1K
			}
		case "2K":
			if groupConfig.Price2K != nil {
				return *groupConfig.Price2K
			}
		case "4K":
			if groupConfig.Price4K != nil {
				return *groupConfig.Price4K
			}
		}
	}

	// 回退到 LiteLLM 默认价格
	return s.getDefaultImagePrice(model, imageSize)
}

// getDefaultImagePrice 获取 LiteLLM 默认图片价格
func (s *BillingService) getDefaultImagePrice(model string, imageSize string) float64 {
	basePrice := 0.0

	// 从 PricingService 获取 output_cost_per_image
	if s.pricingService != nil {
		pricing := s.pricingService.GetModelPricing(model)
		if pricing != nil && pricing.OutputCostPerImage > 0 {
			basePrice = pricing.OutputCostPerImage
		}
	}

	// 如果没有找到价格，使用硬编码默认值（$0.134，来自 gemini-3-pro-image-preview）
	if basePrice <= 0 {
		basePrice = 0.134
	}

	// 2K 尺寸 1.5 倍，4K 尺寸翻倍
	if imageSize == "2K" {
		return basePrice * 1.5
	}
	if imageSize == "4K" {
		return basePrice * 2
	}

	return basePrice
}
