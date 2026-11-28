package service

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
	"github.com/shopspring/decimal"
)

const (
	maxBlockedModelPatterns      = 100
	maxBlockedModelPatternLength = 200
	maxModelRateMultipliers      = 100
)

const (
	claudeEnvironmentRewriteRoutingMarker = "__saiai_claude_environment_rewrite_v1__"

	ClaudeEnvironmentModeOff     = "off"
	ClaudeEnvironmentModeRewrite = "rewrite"
	ClaudeEnvironmentModeRemove  = "remove"
)

type Group struct {
	ID                 int64
	Name               string
	Description        string
	Platform           string
	RateMultiplier     float64
	IsExclusive        bool
	ShowAccountQuota   bool
	HostedUsageEnabled bool
	MarketTier         bool // admin-designated sharing tier (P3a), see ValidateMarketTier
	// MarketPlan: the plan (套餐) slug of a market tier; accounts of that plan
	// may sell in it (nil = not sellable by any account).
	MarketPlan *string
	// MarketPlanWrite (transient, never stored or serialized): Update writes
	// MarketPlan only when set, so a save that did not carry the plan never
	// writes back a value read before another admin changed it.
	MarketPlanWrite bool `json:"-"`
	// MarketPricing: "fixed" (default, the tier rate) or "ask" (free
	// pricing; set on create only). MarketAskMin/Max/Step: the ask range of
	// an ask tier (nil on fixed groups).
	MarketPricing string
	MarketAskMin  *decimal.Decimal
	MarketAskMax  *decimal.Decimal
	MarketAskStep *decimal.Decimal
	// MarketAskMinWrite / MaxWrite / StepWrite (transient): Update writes a
	// bound only when the save carried it, so a stale form never reverts
	// another admin's change of another bound (the CHECK validates the
	// combination on the locked row).
	MarketAskMinWrite  bool `json:"-"`
	MarketAskMaxWrite  bool `json:"-"`
	MarketAskStepWrite bool `json:"-"`
	Status             string
	Hydrated           bool // indicates the group was loaded from a trusted repository source
	RequiredLevelID    *int64
	RequiredLevel      *AccessLevel

	SubscriptionType    string
	FiveHourLimitUSD    *float64
	DailyLimitUSD       *float64
	WeeklyLimitUSD      *float64
	MonthlyLimitUSD     *float64
	DefaultValidityDays int
	// SubscriptionRevenueRate 统计用：每消耗 $1 订阅额度折合多少元；nil=未配置。不参与计费。
	SubscriptionRevenueRate *float64

	// 图片生成计费配置（antigravity 和 gemini 平台使用）
	ImagePrice1K *float64
	ImagePrice2K *float64
	ImagePrice4K *float64

	// Sora 按次计费配置（阶段 1）
	SoraImagePrice360          *float64
	SoraImagePrice540          *float64
	SoraVideoPricePerRequest   *float64
	SoraVideoPricePerRequestHD *float64

	// Sora 存储配额
	SoraStorageQuotaBytes int64

	// Claude Code 客户端限制
	ClaudeCodeOnly                 bool
	AllowClaudeContext1MBeta       bool
	ClaudeOAuthRequestGateDisabled bool
	ClaudeEnvironmentMode          string
	// ClaudeEnvironmentRewrite is retained for compatibility with cached
	// snapshots and older API clients. New code should use
	// EffectiveClaudeEnvironmentMode.
	ClaudeEnvironmentRewrite bool
	FallbackGroupID          *int64
	// 无效请求兜底分组（仅 anthropic 平台使用）
	FallbackGroupIDOnInvalidRequest *int64

	// 模型路由配置
	// key: 模型匹配模式（支持 * 通配符，如 "claude-opus-*"）
	// value: 优先账号 ID 列表
	ModelRouting        map[string][]int64
	ModelRoutingEnabled bool

	// 分组模型拒绝列表。规则支持 * 通配符，空列表表示不限制。
	BlockedModelPatterns []string
	// ModelRateMultipliers applies to the billed model ID. A trailing * matches
	// a model prefix; an exact key takes precedence over any prefix.
	ModelRateMultipliers map[string]float64

	// MCP XML 协议注入开关（仅 antigravity 平台使用）
	MCPXMLInject bool

	// 支持的模型系列（仅 antigravity 平台使用）
	// 可选值: claude, gemini_text, gemini_image
	SupportedModelScopes []string

	// 分组排序
	SortOrder int

	// 异步用户输入审核和客户端策略配置。
	InputModerationEnabled           bool
	InputModerationAutoDisableUser   bool
	InputModerationCategories        []string
	InputModerationActionMode        string
	InputModerationCooldownMinutes   int
	InputModerationDisableAfterHits  int
	InputModerationStrikeWindowHours int
	InputModerationDedupeMinutes     int
	InputModerationPolicy            *InputModerationPolicy
	InputModerationMinConfidence     int
	CodexClientPolicy                string
	CodexCNTimezoneGuard             bool
	CodexTimezoneAction              string
	ClientAttestationPolicy          string
	ClaudeDeviceLimitMode            string
	ClaudeDeviceBaseLimit            int
	// Claude entrypoint allowlist for /v1/messages (claude_entrypoint_policy.go).
	ClaudeEntrypointPolicy    string
	ClaudeEntrypointAllowlist []string

	CreatedAt time.Time
	UpdatedAt time.Time

	AccountGroups           []AccountGroup
	AccountCount            int64
	ActiveAccountCount      int64
	RateLimitedAccountCount int64
}

func NormalizeModelRateMultipliers(raw map[string]float64) (map[string]float64, error) {
	if len(raw) > maxModelRateMultipliers {
		return nil, fmt.Errorf("model_rate_multipliers cannot contain more than %d models", maxModelRateMultipliers)
	}
	out := make(map[string]float64, len(raw))
	for model, rate := range raw {
		name := strings.ToLower(strings.TrimSpace(model))
		star := strings.IndexByte(name, '*')
		if name == "" || len(name) > 100 || strings.ContainsAny(name, "?\r\n\t ") ||
			(star >= 0 && (star == 0 || star != len(name)-1)) {
			return nil, fmt.Errorf("model_rate_multipliers requires model IDs or nonempty prefixes ending in *")
		}
		if math.IsNaN(rate) || math.IsInf(rate, 0) || rate < 0 || rate > 100 || math.Abs(rate*10000-math.Round(rate*10000)) > 1e-7 {
			return nil, fmt.Errorf("model_rate_multipliers values must be between 0 and 100 with at most four decimals")
		}
		if _, exists := out[name]; exists {
			return nil, fmt.Errorf("duplicate model_rate_multipliers model %q", name)
		}
		out[name] = rate
	}
	return out, nil
}

func (g *Group) ModelRateFor(model string) float64 {
	if g == nil {
		return 1
	}
	name := strings.ToLower(strings.TrimSpace(model))
	if name == "" {
		return 1
	}
	if rate, ok := g.ModelRateMultipliers[name]; ok {
		if math.IsNaN(rate) || math.IsInf(rate, 0) || rate < 0 || rate > 100 {
			return 1
		}
		return rate
	}

	bestRate, bestPrefixLength := 1.0, 0
	for pattern, rate := range g.ModelRateMultipliers {
		if len(pattern) <= 1 || pattern[len(pattern)-1] != '*' ||
			strings.IndexByte(pattern, '*') != len(pattern)-1 ||
			math.IsNaN(rate) || math.IsInf(rate, 0) || rate < 0 || rate > 100 {
			continue
		}
		prefix := pattern[:len(pattern)-1]
		if len(prefix) > bestPrefixLength && strings.HasPrefix(name, prefix) {
			bestRate, bestPrefixLength = rate, len(prefix)
		}
	}
	return bestRate
}

// NormalizeBlockedModelPatterns trims, lower-cases and de-duplicates model
// denylist patterns. Empty entries are ignored so the admin UI can send
// a trailing blank line without changing the policy.
func NormalizeBlockedModelPatterns(patterns []string) ([]string, error) {
	if len(patterns) > maxBlockedModelPatterns {
		return nil, fmt.Errorf("blocked_model_patterns cannot contain more than %d patterns", maxBlockedModelPatterns)
	}

	result := make([]string, 0, len(patterns))
	seen := make(map[string]struct{}, len(patterns))
	for _, raw := range patterns {
		pattern := strings.ToLower(strings.TrimSpace(raw))
		if pattern == "" {
			continue
		}
		if len(pattern) > maxBlockedModelPatternLength {
			return nil, fmt.Errorf("blocked model pattern cannot exceed %d characters", maxBlockedModelPatternLength)
		}
		if strings.ContainsAny(pattern, "\r\n\t") {
			return nil, fmt.Errorf("blocked model pattern cannot contain control whitespace")
		}
		if _, ok := seen[pattern]; ok {
			continue
		}
		seen[pattern] = struct{}{}
		result = append(result, pattern)
	}
	return result, nil
}

// IsModelBlocked reports whether the requested model matches a group denylist
// pattern. Matching is case-insensitive and supports * at any position. For
// Claude aliases, both the inbound name and its normalized OAuth name are
// checked so aliases cannot bypass a canonical-model rule.
func (g *Group) IsModelBlocked(requestedModel string) bool {
	if g == nil || len(g.BlockedModelPatterns) == 0 {
		return false
	}
	return isModelBlockedByPatterns(g.BlockedModelPatterns, requestedModel)
}

func isModelBlockedByPatterns(patterns []string, requestedModel string) bool {
	model := strings.ToLower(strings.TrimSpace(requestedModel))
	if model == "" {
		return false
	}
	models := []string{model}
	if normalized := strings.ToLower(strings.TrimSpace(claude.NormalizeModelID(model))); normalized != "" && normalized != model {
		models = append(models, normalized)
	}
	if denormalized := strings.ToLower(strings.TrimSpace(claude.DenormalizeModelID(model))); denormalized != "" && denormalized != model {
		models = append(models, denormalized)
	}
	for _, rawPattern := range patterns {
		pattern := strings.ToLower(strings.TrimSpace(rawPattern))
		if pattern == "" {
			continue
		}
		for _, candidate := range models {
			if matchBlockedModelPattern(pattern, candidate) {
				return true
			}
		}
	}
	return false
}

// matchBlockedModelPattern implements a linear-time glob matcher with only
// '*' wildcard semantics. It deliberately does not interpret regex syntax.
func matchBlockedModelPattern(pattern, model string) bool {
	pattern = strings.ToLower(pattern)
	model = strings.ToLower(model)
	patternIndex, modelIndex := 0, 0
	starIndex, starMatchIndex := -1, 0
	for modelIndex < len(model) {
		if patternIndex < len(pattern) && pattern[patternIndex] == model[modelIndex] {
			patternIndex++
			modelIndex++
			continue
		}
		if patternIndex < len(pattern) && pattern[patternIndex] == '*' {
			starIndex = patternIndex
			starMatchIndex = modelIndex
			patternIndex++
			continue
		}
		if starIndex >= 0 {
			patternIndex = starIndex + 1
			starMatchIndex++
			modelIndex = starMatchIndex
			continue
		}
		return false
	}
	for patternIndex < len(pattern) && pattern[patternIndex] == '*' {
		patternIndex++
	}
	return patternIndex == len(pattern)
}

// DecodeGroupModelRouting separates SAIAI's group-scoped compatibility flags
// from the existing model_routing JSONB storage. Keeping the marker private to
// the repository boundary avoids a database migration and prevents it from
// being interpreted as a user-visible model rule.
func DecodeGroupModelRouting(stored map[string][]int64) (map[string][]int64, string) {
	if stored == nil {
		return nil, ClaudeEnvironmentModeOff
	}
	routing := make(map[string][]int64, len(stored))
	mode := ClaudeEnvironmentModeOff
	for pattern, accountIDs := range stored {
		if pattern == claudeEnvironmentRewriteRoutingMarker {
			if len(accountIDs) == 1 {
				switch accountIDs[0] {
				case 1:
					mode = ClaudeEnvironmentModeRewrite
				case 2:
					mode = ClaudeEnvironmentModeRemove
				}
			}
			continue
		}
		routing[pattern] = accountIDs
	}
	if len(routing) == 0 {
		routing = nil
	}
	return routing, mode
}

// EncodeGroupModelRouting persists the environment handling mode in the
// group's existing extensible JSONB field while preserving all model rules.
func EncodeGroupModelRouting(routing map[string][]int64, environmentMode string) map[string][]int64 {
	environmentMode = NormalizeClaudeEnvironmentMode(environmentMode, false)
	if routing == nil && environmentMode == ClaudeEnvironmentModeOff {
		return nil
	}
	stored := make(map[string][]int64, len(routing)+1)
	for pattern, accountIDs := range routing {
		if pattern == claudeEnvironmentRewriteRoutingMarker {
			continue
		}
		stored[pattern] = accountIDs
	}
	switch environmentMode {
	case ClaudeEnvironmentModeRewrite:
		stored[claudeEnvironmentRewriteRoutingMarker] = []int64{1}
	case ClaudeEnvironmentModeRemove:
		stored[claudeEnvironmentRewriteRoutingMarker] = []int64{2}
	}
	if len(stored) == 0 {
		return nil
	}
	return stored
}

// NormalizeClaudeEnvironmentMode resolves the new tri-state mode while
// accepting the former boolean switch as a rewrite-mode fallback.
func NormalizeClaudeEnvironmentMode(mode string, legacyRewrite bool) string {
	switch mode {
	case ClaudeEnvironmentModeOff, ClaudeEnvironmentModeRewrite, ClaudeEnvironmentModeRemove:
		return mode
	case "":
		if legacyRewrite {
			return ClaudeEnvironmentModeRewrite
		}
	}
	return ClaudeEnvironmentModeOff
}

func (g *Group) EffectiveClaudeEnvironmentMode() string {
	if g == nil {
		return ClaudeEnvironmentModeOff
	}
	return NormalizeClaudeEnvironmentMode(g.ClaudeEnvironmentMode, g.ClaudeEnvironmentRewrite)
}

func (g *Group) IsActive() bool {
	return g.Status == StatusActive
}

func (g *Group) IsSubscriptionType() bool {
	return g.SubscriptionType == SubscriptionTypeSubscription
}

func (g *Group) IsFreeSubscription() bool {
	return g.IsSubscriptionType() && g.RateMultiplier == 0
}

func (g *Group) HasFiveHourLimit() bool {
	return g.FiveHourLimitUSD != nil && *g.FiveHourLimitUSD > 0
}

func (g *Group) HasDailyLimit() bool {
	return g.DailyLimitUSD != nil && *g.DailyLimitUSD > 0
}

func (g *Group) HasWeeklyLimit() bool {
	return g.WeeklyLimitUSD != nil && *g.WeeklyLimitUSD > 0
}

func (g *Group) HasMonthlyLimit() bool {
	return g.MonthlyLimitUSD != nil && *g.MonthlyLimitUSD > 0
}

// GetImagePrice 根据 image_size 返回对应的图片生成价格
// 如果分组未配置价格，返回 nil（调用方应使用默认值）
func (g *Group) GetImagePrice(imageSize string) *float64 {
	switch imageSize {
	case "1K":
		return g.ImagePrice1K
	case "2K":
		return g.ImagePrice2K
	case "4K":
		return g.ImagePrice4K
	default:
		// 未知尺寸默认按 2K 计费
		return g.ImagePrice2K
	}
}

// GetSoraImagePrice 根据 Sora 图片尺寸返回价格（360/540）
func (g *Group) GetSoraImagePrice(imageSize string) *float64 {
	switch imageSize {
	case "360":
		return g.SoraImagePrice360
	case "540":
		return g.SoraImagePrice540
	default:
		return g.SoraImagePrice360
	}
}

// IsGroupContextValid reports whether a group from context has the fields required for routing decisions.
func IsGroupContextValid(group *Group) bool {
	if group == nil {
		return false
	}
	if group.ID <= 0 {
		return false
	}
	if !group.Hydrated {
		return false
	}
	if group.Platform == "" || group.Status == "" {
		return false
	}
	return true
}

// GetRoutingAccountIDs 根据请求模型获取路由账号 ID 列表
// 返回匹配的优先账号 ID 列表，如果没有匹配规则则返回 nil
func (g *Group) GetRoutingAccountIDs(requestedModel string) []int64 {
	if !g.ModelRoutingEnabled || len(g.ModelRouting) == 0 || requestedModel == "" {
		return nil
	}

	// 1. 精确匹配优先
	if accountIDs, ok := g.ModelRouting[requestedModel]; ok && len(accountIDs) > 0 {
		return accountIDs
	}

	// 2. 通配符匹配（前缀匹配）
	for pattern, accountIDs := range g.ModelRouting {
		if matchModelPattern(pattern, requestedModel) && len(accountIDs) > 0 {
			return accountIDs
		}
	}

	return nil
}

// matchModelPattern 检查模型是否匹配模式
// 支持 * 通配符，如 "claude-opus-*" 匹配 "claude-opus-4-20250514"
func matchModelPattern(pattern, model string) bool {
	if pattern == model {
		return true
	}

	// 处理 * 通配符（仅支持末尾通配符）
	if strings.HasSuffix(pattern, "*") {
		prefix := strings.TrimSuffix(pattern, "*")
		return strings.HasPrefix(model, prefix)
	}

	return false
}

// Codex timezone guard actions (groups.codex_timezone_action). They apply only
// while CodexCNTimezoneGuard is enabled.
const (
	CodexTimezoneActionReject  = "reject"
	CodexTimezoneActionRewrite = "rewrite"
)

// NormalizeCodexTimezoneAction returns rewrite for "rewrite" (any case or
// surrounding space) and reject for everything else, including empty.
func NormalizeCodexTimezoneAction(action string) string {
	if strings.EqualFold(strings.TrimSpace(action), CodexTimezoneActionRewrite) {
		return CodexTimezoneActionRewrite
	}
	return CodexTimezoneActionReject
}

// CodexTimezoneGuardAction returns the effective guard behavior: "" when the
// guard is off, otherwise reject or rewrite.
func (g *Group) CodexTimezoneGuardAction() string {
	if g == nil || !g.CodexCNTimezoneGuard {
		return ""
	}
	return NormalizeCodexTimezoneAction(g.CodexTimezoneAction)
}
