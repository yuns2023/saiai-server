package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

// GroupHandler handles admin group management
type GroupHandler struct {
	adminService         service.AdminService
	dashboardService     *service.DashboardService
	groupCapacityService *service.GroupCapacityService
	entrypointObserver   *service.ClaudeEntrypointObservationService
	hostedOwnerService   *service.HostedOwnerService
}

// SetHostedOwnerService lets admin group responses carry the hosted group
// owner (hosted_owner_user_id / hosted_owner_email). Nil leaves them null.
func (h *GroupHandler) SetHostedOwnerService(s *service.HostedOwnerService) {
	h.hostedOwnerService = s
}

// adminGroups maps groups to the admin DTO with their hosted group owner.
// The owner lookup is best effort (display and the account dialogs' owner
// prompt; the guarded owner write re-checks the mapping): on failure the
// groups still load, with hosted_owner_loaded=false so the dialogs treat
// the owners as unknown (warning only), never as "no hosted group".
func (h *GroupHandler) adminGroups(ctx context.Context, groups []service.Group) []dto.AdminGroup {
	out := make([]dto.AdminGroup, 0, len(groups))
	ids := make([]int64, 0, len(groups))
	for i := range groups {
		out = append(out, *dto.GroupFromServiceAdmin(&groups[i]))
		ids = append(ids, groups[i].ID)
	}
	if h.hostedOwnerService == nil || len(ids) == 0 {
		return out
	}
	owners, err := h.hostedOwnerService.HostedGroupOwners(ctx, ids)
	if err != nil {
		logger.LegacyPrintf("handler.admin.group", "hosted group owner lookup failed: %v", err)
		return out
	}
	for i := range out {
		out[i].HostedOwnerLoaded = true
		if owner, ok := owners[out[i].ID]; ok {
			userID, email := owner.UserID, owner.Email
			out[i].HostedOwnerUserID = &userID
			out[i].HostedOwnerEmail = &email
		}
	}
	return out
}

func (h *GroupHandler) adminGroup(ctx context.Context, group *service.Group) *dto.AdminGroup {
	if group == nil {
		return nil
	}
	out := h.adminGroups(ctx, []service.Group{*group})
	return &out[0]
}

type optionalLimitField struct {
	set   bool
	value *float64
}

func (f *optionalLimitField) UnmarshalJSON(data []byte) error {
	f.set = true

	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		f.value = nil
		return nil
	}

	var number float64
	if err := json.Unmarshal(trimmed, &number); err == nil {
		f.value = &number
		return nil
	}

	var text string
	if err := json.Unmarshal(trimmed, &text); err == nil {
		text = strings.TrimSpace(text)
		if text == "" {
			f.value = nil
			return nil
		}
		number, err = strconv.ParseFloat(text, 64)
		if err != nil {
			return fmt.Errorf("invalid numeric limit value %q: %w", text, err)
		}
		f.value = &number
		return nil
	}

	return fmt.Errorf("invalid limit value: %s", string(trimmed))
}

// optionalPlanField is market_plan on a group update with presence
// semantics: absent = keep, null or "" = clear, any other string = set as
// sent (validated by the service; whitespace is invalid).
type optionalPlanField struct {
	set   bool
	value *string
}

func (f *optionalPlanField) UnmarshalJSON(data []byte) error {
	f.set = true
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		f.value = nil
		return nil
	}
	var text string
	if err := json.Unmarshal(trimmed, &text); err != nil {
		return fmt.Errorf("invalid market_plan value: %s", string(trimmed))
	}
	if text == "" {
		f.value = nil
		return nil
	}
	f.value = &text
	return nil
}

func (f optionalLimitField) ToServiceInput() *float64 {
	if !f.set {
		return nil
	}
	if f.value != nil {
		return f.value
	}
	zero := 0.0
	return &zero
}

// entrypointAllowlistField distinguishes an absent claude_entrypoint_allowlist
// (keep / default) from an explicit array; null and non-arrays are rejected.
type entrypointAllowlistField struct {
	set   bool
	items []string
}

func (f *entrypointAllowlistField) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return fmt.Errorf("claude_entrypoint_allowlist must be an array of strings")
	}
	var raw []json.RawMessage
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		return fmt.Errorf("claude_entrypoint_allowlist must be an array of strings")
	}
	items := make([]string, 0, len(raw))
	for _, element := range raw {
		var item string
		if element = bytes.TrimSpace(element); len(element) == 0 || element[0] != '"' || json.Unmarshal(element, &item) != nil {
			return fmt.Errorf("claude_entrypoint_allowlist must be an array of strings")
		}
		items = append(items, item)
	}
	f.set = true
	f.items = items
	return nil
}

// createValue returns nil (use the default) when the field was absent.
func (f entrypointAllowlistField) createValue() []string {
	if !f.set {
		return nil
	}
	return f.items
}

// updateValue returns nil (keep the stored list) when the field was absent.
func (f entrypointAllowlistField) updateValue() *[]string {
	if !f.set {
		return nil
	}
	items := f.items
	return &items
}

// NewGroupHandler creates a new admin group handler
func NewGroupHandler(adminService service.AdminService, dashboardService *service.DashboardService, groupCapacityService *service.GroupCapacityService, entrypointObserver *service.ClaudeEntrypointObservationService) *GroupHandler {
	return &GroupHandler{
		adminService:         adminService,
		dashboardService:     dashboardService,
		groupCapacityService: groupCapacityService,
		entrypointObserver:   entrypointObserver,
	}
}

// CreateGroupRequest represents create group request
type CreateGroupRequest struct {
	Name               string  `json:"name" binding:"required"`
	Description        string  `json:"description"`
	Platform           string  `json:"platform" binding:"omitempty,oneof=anthropic openai gemini antigravity sora"`
	RateMultiplier     float64 `json:"rate_multiplier"`
	IsExclusive        bool    `json:"is_exclusive"`
	ShowAccountQuota   bool    `json:"show_account_quota"`
	HostedUsageEnabled bool    `json:"hosted_usage_enabled"`
	MarketTier         bool    `json:"market_tier"`
	// MarketPlan: plan slug of a market tier (only with market_tier).
	MarketPlan *string `json:"market_plan"`
	// MarketPricing: "fixed" (default) or "ask" (free pricing; needs
	// market_tier, market_plan and the range). Set on create only.
	MarketPricing string `json:"market_pricing"`
	// MarketAskMin/Max/Step: decimal strings (≤ 4 decimals), ask tiers only.
	MarketAskMin     json.RawMessage    `json:"market_ask_min"`
	MarketAskMax     json.RawMessage    `json:"market_ask_max"`
	MarketAskStep    json.RawMessage    `json:"market_ask_step"`
	RequiredLevelID  *int64             `json:"required_level_id"`
	SubscriptionType string             `json:"subscription_type" binding:"omitempty,oneof=standard subscription"`
	FiveHourLimitUSD optionalLimitField `json:"five_hour_limit_usd"`
	DailyLimitUSD    optionalLimitField `json:"daily_limit_usd"`
	WeeklyLimitUSD   optionalLimitField `json:"weekly_limit_usd"`
	MonthlyLimitUSD  optionalLimitField `json:"monthly_limit_usd"`
	// 统计用订阅实收倍率（元/$1）；缺省=不变，null/""=清空。
	SubscriptionRevenueRate optionalLimitField `json:"subscription_revenue_rate"`
	// 图片生成计费配置（antigravity 和 gemini 平台使用，负数表示清除配置）
	ImagePrice1K                    *float64 `json:"image_price_1k"`
	ImagePrice2K                    *float64 `json:"image_price_2k"`
	ImagePrice4K                    *float64 `json:"image_price_4k"`
	SoraImagePrice360               *float64 `json:"sora_image_price_360"`
	SoraImagePrice540               *float64 `json:"sora_image_price_540"`
	SoraVideoPricePerRequest        *float64 `json:"sora_video_price_per_request"`
	SoraVideoPricePerRequestHD      *float64 `json:"sora_video_price_per_request_hd"`
	ClaudeCodeOnly                  bool     `json:"claude_code_only"`
	AllowClaudeContext1MBeta        bool     `json:"allow_claude_context_1m_beta"`
	ClaudeOAuthRequestGateDisabled  bool     `json:"claude_oauth_request_gate_disabled"`
	ClaudeEnvironmentMode           string   `json:"claude_environment_mode" binding:"omitempty,oneof=off rewrite remove"`
	ClaudeEnvironmentRewrite        bool     `json:"claude_environment_rewrite"`
	FallbackGroupID                 *int64   `json:"fallback_group_id"`
	FallbackGroupIDOnInvalidRequest *int64   `json:"fallback_group_id_on_invalid_request"`
	// 模型路由配置（仅 anthropic 平台使用）
	ModelRouting         map[string][]int64 `json:"model_routing"`
	ModelRoutingEnabled  bool               `json:"model_routing_enabled"`
	BlockedModelPatterns []string           `json:"blocked_model_patterns"`
	ModelRateMultipliers map[string]float64 `json:"model_rate_multipliers"`
	MCPXMLInject         *bool              `json:"mcp_xml_inject"`
	// 支持的模型系列（仅 antigravity 平台使用）
	SupportedModelScopes []string `json:"supported_model_scopes"`
	// Sora 存储配额
	SoraStorageQuotaBytes            int64                          `json:"sora_storage_quota_bytes"`
	InputModerationEnabled           bool                           `json:"input_moderation_enabled"`
	InputModerationAutoDisableUser   bool                           `json:"input_moderation_auto_disable_user"`
	InputModerationCategories        []string                       `json:"input_moderation_categories"`
	InputModerationActionMode        string                         `json:"input_moderation_action_mode" binding:"omitempty,oneof=cooldown_then_disable immediate_disable warn_then_cooldown warn_then_disable"`
	InputModerationCooldownMinutes   int                            `json:"input_moderation_cooldown_minutes"`
	InputModerationDisableAfterHits  int                            `json:"input_moderation_disable_after_hits"`
	InputModerationStrikeWindowHours int                            `json:"input_moderation_strike_window_hours"`
	InputModerationDedupeMinutes     int                            `json:"input_moderation_dedupe_minutes"`
	InputModerationPolicy            *service.InputModerationPolicy `json:"input_moderation_policy,omitempty"`
	InputModerationMinConfidence     int                            `json:"input_moderation_min_confidence"`
	CodexClientPolicy                string                         `json:"codex_client_policy" binding:"omitempty,oneof=off official_clients cli_only local_proxy_only"`
	CodexCNTimezoneGuard             bool                           `json:"codex_cn_timezone_guard"`
	CodexTimezoneAction              string                         `json:"codex_timezone_action" binding:"omitempty,oneof=reject rewrite"`
	ClientAttestationPolicy          string                         `json:"client_attestation_policy" binding:"omitempty,oneof=off observe"` // "enforce" is reserved, not selectable in v1
	ClaudeDeviceLimitMode            string                         `json:"claude_device_limit_mode" binding:"omitempty,oneof=off audit enforce"`
	ClaudeDeviceBaseLimit            int                            `json:"claude_device_base_limit"`
	ClaudeEntrypointPolicy           string                         `json:"claude_entrypoint_policy"`
	ClaudeEntrypointAllowlist        entrypointAllowlistField       `json:"claude_entrypoint_allowlist"`
	// 从指定分组复制账号（创建后自动绑定）
	CopyAccountsFromGroupIDs []int64 `json:"copy_accounts_from_group_ids"`
}

// UpdateGroupRequest represents update group request
type UpdateGroupRequest struct {
	Name               string   `json:"name"`
	Description        string   `json:"description"`
	Platform           string   `json:"platform" binding:"omitempty,oneof=anthropic openai gemini antigravity sora"`
	RateMultiplier     *float64 `json:"rate_multiplier"`
	IsExclusive        *bool    `json:"is_exclusive"`
	ShowAccountQuota   *bool    `json:"show_account_quota"`
	HostedUsageEnabled *bool    `json:"hosted_usage_enabled"`
	MarketTier         *bool    `json:"market_tier"`
	// MarketPlan: absent = keep, null/"" = clear, string = set.
	MarketPlan optionalPlanField `json:"market_plan"`
	// MarketPricing: immutable; a different value → MARKET_PRICING_IMMUTABLE.
	MarketPricing *string `json:"market_pricing"`
	// MarketAskMin/Max/Step: absent = keep; a sent bound replaces the stored
	// one (ask tiers only; listings whose ask leaves the new range or grid
	// are unlisted).
	MarketAskMin     json.RawMessage    `json:"market_ask_min"`
	MarketAskMax     json.RawMessage    `json:"market_ask_max"`
	MarketAskStep    json.RawMessage    `json:"market_ask_step"`
	RequiredLevelID  *int64             `json:"required_level_id"`
	Status           string             `json:"status" binding:"omitempty,oneof=active inactive"`
	SubscriptionType string             `json:"subscription_type" binding:"omitempty,oneof=standard subscription"`
	FiveHourLimitUSD optionalLimitField `json:"five_hour_limit_usd"`
	DailyLimitUSD    optionalLimitField `json:"daily_limit_usd"`
	WeeklyLimitUSD   optionalLimitField `json:"weekly_limit_usd"`
	MonthlyLimitUSD  optionalLimitField `json:"monthly_limit_usd"`
	// 统计用订阅实收倍率（元/$1）；缺省=不变，null/""=清空。
	SubscriptionRevenueRate optionalLimitField `json:"subscription_revenue_rate"`
	// 图片生成计费配置（antigravity 和 gemini 平台使用，负数表示清除配置）
	ImagePrice1K                    *float64 `json:"image_price_1k"`
	ImagePrice2K                    *float64 `json:"image_price_2k"`
	ImagePrice4K                    *float64 `json:"image_price_4k"`
	SoraImagePrice360               *float64 `json:"sora_image_price_360"`
	SoraImagePrice540               *float64 `json:"sora_image_price_540"`
	SoraVideoPricePerRequest        *float64 `json:"sora_video_price_per_request"`
	SoraVideoPricePerRequestHD      *float64 `json:"sora_video_price_per_request_hd"`
	ClaudeCodeOnly                  *bool    `json:"claude_code_only"`
	AllowClaudeContext1MBeta        *bool    `json:"allow_claude_context_1m_beta"`
	ClaudeOAuthRequestGateDisabled  *bool    `json:"claude_oauth_request_gate_disabled"`
	ClaudeEnvironmentMode           *string  `json:"claude_environment_mode" binding:"omitempty,oneof=off rewrite remove"`
	ClaudeEnvironmentRewrite        *bool    `json:"claude_environment_rewrite"`
	FallbackGroupID                 *int64   `json:"fallback_group_id"`
	FallbackGroupIDOnInvalidRequest *int64   `json:"fallback_group_id_on_invalid_request"`
	// 模型路由配置（仅 anthropic 平台使用）
	ModelRouting         map[string][]int64  `json:"model_routing"`
	ModelRoutingEnabled  *bool               `json:"model_routing_enabled"`
	BlockedModelPatterns *[]string           `json:"blocked_model_patterns"`
	ModelRateMultipliers *map[string]float64 `json:"model_rate_multipliers"`
	MCPXMLInject         *bool               `json:"mcp_xml_inject"`
	// 支持的模型系列（仅 antigravity 平台使用）
	SupportedModelScopes *[]string `json:"supported_model_scopes"`
	// Sora 存储配额
	SoraStorageQuotaBytes            *int64                         `json:"sora_storage_quota_bytes"`
	InputModerationEnabled           *bool                          `json:"input_moderation_enabled"`
	InputModerationAutoDisableUser   *bool                          `json:"input_moderation_auto_disable_user"`
	InputModerationCategories        *[]string                      `json:"input_moderation_categories"`
	InputModerationActionMode        *string                        `json:"input_moderation_action_mode" binding:"omitempty,oneof=cooldown_then_disable immediate_disable warn_then_cooldown warn_then_disable"`
	InputModerationCooldownMinutes   *int                           `json:"input_moderation_cooldown_minutes"`
	InputModerationDisableAfterHits  *int                           `json:"input_moderation_disable_after_hits"`
	InputModerationStrikeWindowHours *int                           `json:"input_moderation_strike_window_hours"`
	InputModerationDedupeMinutes     *int                           `json:"input_moderation_dedupe_minutes"`
	InputModerationPolicy            *service.InputModerationPolicy `json:"input_moderation_policy,omitempty"`
	InputModerationMinConfidence     *int                           `json:"input_moderation_min_confidence"`
	CodexClientPolicy                *string                        `json:"codex_client_policy" binding:"omitempty,oneof=off official_clients cli_only local_proxy_only"`
	CodexCNTimezoneGuard             *bool                          `json:"codex_cn_timezone_guard"`
	CodexTimezoneAction              *string                        `json:"codex_timezone_action" binding:"omitempty,oneof=reject rewrite"`
	ClientAttestationPolicy          *string                        `json:"client_attestation_policy" binding:"omitempty,oneof=off observe"`
	ClaudeDeviceLimitMode            *string                        `json:"claude_device_limit_mode" binding:"omitempty,oneof=off audit enforce"`
	ClaudeDeviceBaseLimit            *int                           `json:"claude_device_base_limit"`
	ClaudeEntrypointPolicy           *string                        `json:"claude_entrypoint_policy"`
	ClaudeEntrypointAllowlist        entrypointAllowlistField       `json:"claude_entrypoint_allowlist"`
	// 从指定分组复制账号（同步操作：先清空当前分组的账号绑定，再绑定源分组的账号）
	CopyAccountsFromGroupIDs []int64 `json:"copy_accounts_from_group_ids"`
}

// List handles listing all groups with pagination
// GET /api/v1/admin/groups
func (h *GroupHandler) List(c *gin.Context) {
	page, pageSize := response.ParsePagination(c)
	platform := c.Query("platform")
	status := c.Query("status")
	search := c.Query("search")
	// 标准化和验证 search 参数
	search = strings.TrimSpace(search)
	if len(search) > 100 {
		search = search[:100]
	}
	isExclusiveStr := c.Query("is_exclusive")

	var isExclusive *bool
	if isExclusiveStr != "" {
		val := isExclusiveStr == "true"
		isExclusive = &val
	}

	groups, total, err := h.adminService.ListGroups(c.Request.Context(), page, pageSize, platform, status, search, isExclusive)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Paginated(c, h.adminGroups(c.Request.Context(), groups), total, page, pageSize)
}

// GetAll handles getting all active groups without pagination
// GET /api/v1/admin/groups/all
func (h *GroupHandler) GetAll(c *gin.Context) {
	platform := c.Query("platform")

	var groups []service.Group
	var err error

	if platform != "" {
		groups, err = h.adminService.GetAllGroupsByPlatform(c.Request.Context(), platform)
	} else {
		groups, err = h.adminService.GetAllGroups(c.Request.Context())
	}

	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, h.adminGroups(c.Request.Context(), groups))
}

// GetByID handles getting a group by ID
// GET /api/v1/admin/groups/:id
func (h *GroupHandler) GetByID(c *gin.Context) {
	groupID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Invalid group ID")
		return
	}

	group, err := h.adminService.GetGroup(c.Request.Context(), groupID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, h.adminGroup(c.Request.Context(), group))
}

// Create handles creating a new group
// POST /api/v1/admin/groups
func (h *GroupHandler) Create(c *gin.Context) {
	var req CreateGroupRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	group, err := h.adminService.CreateGroup(c.Request.Context(), &service.CreateGroupInput{
		Name:                             req.Name,
		Description:                      req.Description,
		Platform:                         req.Platform,
		RateMultiplier:                   req.RateMultiplier,
		IsExclusive:                      req.IsExclusive,
		ShowAccountQuota:                 req.ShowAccountQuota,
		HostedUsageEnabled:               req.HostedUsageEnabled,
		MarketTier:                       req.MarketTier,
		MarketPlan:                       req.MarketPlan,
		MarketPricing:                    req.MarketPricing,
		MarketAskMin:                     service.MarketRateInputFromJSON(req.MarketAskMin),
		MarketAskMax:                     service.MarketRateInputFromJSON(req.MarketAskMax),
		MarketAskStep:                    service.MarketRateInputFromJSON(req.MarketAskStep),
		RequiredLevelID:                  req.RequiredLevelID,
		SubscriptionType:                 req.SubscriptionType,
		FiveHourLimitUSD:                 req.FiveHourLimitUSD.ToServiceInput(),
		DailyLimitUSD:                    req.DailyLimitUSD.ToServiceInput(),
		WeeklyLimitUSD:                   req.WeeklyLimitUSD.ToServiceInput(),
		MonthlyLimitUSD:                  req.MonthlyLimitUSD.ToServiceInput(),
		SubscriptionRevenueRate:          req.SubscriptionRevenueRate.value,
		SubscriptionRevenueRateSet:       req.SubscriptionRevenueRate.set,
		ImagePrice1K:                     req.ImagePrice1K,
		ImagePrice2K:                     req.ImagePrice2K,
		ImagePrice4K:                     req.ImagePrice4K,
		SoraImagePrice360:                req.SoraImagePrice360,
		SoraImagePrice540:                req.SoraImagePrice540,
		SoraVideoPricePerRequest:         req.SoraVideoPricePerRequest,
		SoraVideoPricePerRequestHD:       req.SoraVideoPricePerRequestHD,
		ClaudeCodeOnly:                   req.ClaudeCodeOnly,
		AllowClaudeContext1MBeta:         req.AllowClaudeContext1MBeta,
		ClaudeOAuthRequestGateDisabled:   req.ClaudeOAuthRequestGateDisabled,
		ClaudeEnvironmentMode:            req.ClaudeEnvironmentMode,
		ClaudeEnvironmentRewrite:         req.ClaudeEnvironmentRewrite,
		FallbackGroupID:                  req.FallbackGroupID,
		FallbackGroupIDOnInvalidRequest:  req.FallbackGroupIDOnInvalidRequest,
		ModelRouting:                     req.ModelRouting,
		ModelRoutingEnabled:              req.ModelRoutingEnabled,
		BlockedModelPatterns:             req.BlockedModelPatterns,
		ModelRateMultipliers:             req.ModelRateMultipliers,
		MCPXMLInject:                     req.MCPXMLInject,
		SupportedModelScopes:             req.SupportedModelScopes,
		SoraStorageQuotaBytes:            req.SoraStorageQuotaBytes,
		InputModerationEnabled:           req.InputModerationEnabled,
		InputModerationAutoDisableUser:   req.InputModerationAutoDisableUser,
		InputModerationCategories:        req.InputModerationCategories,
		InputModerationActionMode:        req.InputModerationActionMode,
		InputModerationCooldownMinutes:   req.InputModerationCooldownMinutes,
		InputModerationDisableAfterHits:  req.InputModerationDisableAfterHits,
		InputModerationStrikeWindowHours: req.InputModerationStrikeWindowHours,
		InputModerationDedupeMinutes:     req.InputModerationDedupeMinutes,
		InputModerationPolicy:            req.InputModerationPolicy,
		InputModerationMinConfidence:     req.InputModerationMinConfidence,
		CodexClientPolicy:                req.CodexClientPolicy,
		CodexCNTimezoneGuard:             req.CodexCNTimezoneGuard,
		CodexTimezoneAction:              req.CodexTimezoneAction,
		ClientAttestationPolicy:          req.ClientAttestationPolicy,
		ClaudeDeviceLimitMode:            req.ClaudeDeviceLimitMode,
		ClaudeDeviceBaseLimit:            req.ClaudeDeviceBaseLimit,
		ClaudeEntrypointPolicy:           req.ClaudeEntrypointPolicy,
		ClaudeEntrypointAllowlist:        req.ClaudeEntrypointAllowlist.createValue(),
		CopyAccountsFromGroupIDs:         req.CopyAccountsFromGroupIDs,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, h.adminGroup(c.Request.Context(), group))
}

// Update handles updating a group
// PUT /api/v1/admin/groups/:id
func (h *GroupHandler) Update(c *gin.Context) {
	groupID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Invalid group ID")
		return
	}

	var req UpdateGroupRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	group, err := h.adminService.UpdateGroup(c.Request.Context(), groupID, &service.UpdateGroupInput{
		Name:                             req.Name,
		Description:                      req.Description,
		Platform:                         req.Platform,
		RateMultiplier:                   req.RateMultiplier,
		IsExclusive:                      req.IsExclusive,
		ShowAccountQuota:                 req.ShowAccountQuota,
		HostedUsageEnabled:               req.HostedUsageEnabled,
		MarketTier:                       req.MarketTier,
		MarketPlan:                       req.MarketPlan.value,
		MarketPlanSet:                    req.MarketPlan.set,
		MarketPricing:                    req.MarketPricing,
		MarketAskMin:                     service.MarketRateInputFromJSON(req.MarketAskMin),
		MarketAskMax:                     service.MarketRateInputFromJSON(req.MarketAskMax),
		MarketAskStep:                    service.MarketRateInputFromJSON(req.MarketAskStep),
		RequiredLevelID:                  req.RequiredLevelID,
		Status:                           req.Status,
		SubscriptionType:                 req.SubscriptionType,
		FiveHourLimitUSD:                 req.FiveHourLimitUSD.ToServiceInput(),
		DailyLimitUSD:                    req.DailyLimitUSD.ToServiceInput(),
		WeeklyLimitUSD:                   req.WeeklyLimitUSD.ToServiceInput(),
		MonthlyLimitUSD:                  req.MonthlyLimitUSD.ToServiceInput(),
		SubscriptionRevenueRate:          req.SubscriptionRevenueRate.value,
		SubscriptionRevenueRateSet:       req.SubscriptionRevenueRate.set,
		ImagePrice1K:                     req.ImagePrice1K,
		ImagePrice2K:                     req.ImagePrice2K,
		ImagePrice4K:                     req.ImagePrice4K,
		SoraImagePrice360:                req.SoraImagePrice360,
		SoraImagePrice540:                req.SoraImagePrice540,
		SoraVideoPricePerRequest:         req.SoraVideoPricePerRequest,
		SoraVideoPricePerRequestHD:       req.SoraVideoPricePerRequestHD,
		ClaudeCodeOnly:                   req.ClaudeCodeOnly,
		AllowClaudeContext1MBeta:         req.AllowClaudeContext1MBeta,
		ClaudeOAuthRequestGateDisabled:   req.ClaudeOAuthRequestGateDisabled,
		ClaudeEnvironmentMode:            req.ClaudeEnvironmentMode,
		ClaudeEnvironmentRewrite:         req.ClaudeEnvironmentRewrite,
		FallbackGroupID:                  req.FallbackGroupID,
		FallbackGroupIDOnInvalidRequest:  req.FallbackGroupIDOnInvalidRequest,
		ModelRouting:                     req.ModelRouting,
		ModelRoutingEnabled:              req.ModelRoutingEnabled,
		BlockedModelPatterns:             req.BlockedModelPatterns,
		ModelRateMultipliers:             req.ModelRateMultipliers,
		MCPXMLInject:                     req.MCPXMLInject,
		SupportedModelScopes:             req.SupportedModelScopes,
		SoraStorageQuotaBytes:            req.SoraStorageQuotaBytes,
		InputModerationEnabled:           req.InputModerationEnabled,
		InputModerationAutoDisableUser:   req.InputModerationAutoDisableUser,
		InputModerationCategories:        req.InputModerationCategories,
		InputModerationActionMode:        req.InputModerationActionMode,
		InputModerationCooldownMinutes:   req.InputModerationCooldownMinutes,
		InputModerationDisableAfterHits:  req.InputModerationDisableAfterHits,
		InputModerationStrikeWindowHours: req.InputModerationStrikeWindowHours,
		InputModerationDedupeMinutes:     req.InputModerationDedupeMinutes,
		InputModerationPolicy:            req.InputModerationPolicy,
		InputModerationMinConfidence:     req.InputModerationMinConfidence,
		CodexClientPolicy:                req.CodexClientPolicy,
		CodexCNTimezoneGuard:             req.CodexCNTimezoneGuard,
		CodexTimezoneAction:              req.CodexTimezoneAction,
		ClientAttestationPolicy:          req.ClientAttestationPolicy,
		ClaudeDeviceLimitMode:            req.ClaudeDeviceLimitMode,
		ClaudeDeviceBaseLimit:            req.ClaudeDeviceBaseLimit,
		ClaudeEntrypointPolicy:           req.ClaudeEntrypointPolicy,
		ClaudeEntrypointAllowlist:        req.ClaudeEntrypointAllowlist.updateValue(),
		CopyAccountsFromGroupIDs:         req.CopyAccountsFromGroupIDs,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, h.adminGroup(c.Request.Context(), group))
}

// Delete handles deleting a group
// DELETE /api/v1/admin/groups/:id
func (h *GroupHandler) Delete(c *gin.Context) {
	groupID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Invalid group ID")
		return
	}

	err = h.adminService.DeleteGroup(c.Request.Context(), groupID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, gin.H{"message": "Group deleted successfully"})
}

// GetClaudeEntrypointObservations lists what Claude entrypoints requests to
// this group declared over the last `days` UTC days (1..90, default 7).
// Observations are flushed every 30 s, so the newest requests may be missing.
// GET /api/v1/admin/groups/:id/claude-entrypoint-observations?days=7
func (h *GroupHandler) GetClaudeEntrypointObservations(c *gin.Context) {
	groupID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || groupID <= 0 {
		response.BadRequest(c, "Invalid group ID")
		return
	}
	days := 7
	if raw := strings.TrimSpace(c.Query("days")); raw != "" {
		days, err = strconv.Atoi(raw)
		if err != nil || days < 1 || days > service.ClaudeEntrypointObservationMaxDays {
			response.BadRequest(c, fmt.Sprintf("days must be an integer between 1 and %d", service.ClaudeEntrypointObservationMaxDays))
			return
		}
	}
	rows, truncated, err := h.entrypointObserver.List(c.Request.Context(), groupID, days)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{
		"days":      days,
		"items":     rows,
		"truncated": truncated,
		"collector": h.entrypointObserver.CollectorStatus(),
	})
}

// GetStats handles getting group statistics
// GET /api/v1/admin/groups/:id/stats
func (h *GroupHandler) GetStats(c *gin.Context) {
	groupID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Invalid group ID")
		return
	}

	// Return mock data for now
	response.Success(c, gin.H{
		"total_api_keys":  0,
		"active_api_keys": 0,
		"total_requests":  0,
		"total_cost":      0.0,
	})
	_ = groupID // TODO: implement actual stats
}

// GetUsageSummary returns today's and cumulative cost for all groups.
// GET /api/v1/admin/groups/usage-summary?timezone=Asia/Shanghai
func (h *GroupHandler) GetUsageSummary(c *gin.Context) {
	userTZ := c.Query("timezone")
	now := timezone.NowInUserLocation(userTZ)
	todayStart := timezone.StartOfDayInUserLocation(now, userTZ)

	results, err := h.dashboardService.GetGroupUsageSummary(c.Request.Context(), todayStart)
	if err != nil {
		response.Error(c, 500, "Failed to get group usage summary")
		return
	}

	response.Success(c, results)
}

// GetCapacitySummary returns aggregated capacity (concurrency/sessions/RPM) for all active groups.
// GET /api/v1/admin/groups/capacity-summary
func (h *GroupHandler) GetCapacitySummary(c *gin.Context) {
	results, err := h.groupCapacityService.GetAllGroupCapacity(c.Request.Context())
	if err != nil {
		response.Error(c, 500, "Failed to get group capacity summary")
		return
	}
	response.Success(c, results)
}

// GetGroupAPIKeys handles getting API keys in a group
// GET /api/v1/admin/groups/:id/api-keys
func (h *GroupHandler) GetGroupAPIKeys(c *gin.Context) {
	groupID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Invalid group ID")
		return
	}

	page, pageSize := response.ParsePagination(c)

	keys, total, err := h.adminService.GetGroupAPIKeys(c.Request.Context(), groupID, page, pageSize)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	outKeys := make([]dto.APIKey, 0, len(keys))
	for i := range keys {
		outKeys = append(outKeys, *dto.APIKeyFromService(&keys[i]))
	}
	response.Paginated(c, outKeys, total, page, pageSize)
}

// GetGroupRateMultipliers handles getting rate multipliers for users in a group
// GET /api/v1/admin/groups/:id/rate-multipliers
func (h *GroupHandler) GetGroupRateMultipliers(c *gin.Context) {
	groupID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Invalid group ID")
		return
	}

	entries, err := h.adminService.GetGroupRateMultipliers(c.Request.Context(), groupID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	if entries == nil {
		entries = []service.UserGroupRateEntry{}
	}
	response.Success(c, entries)
}

// ClearGroupRateMultipliers handles clearing all rate multipliers for a group
// DELETE /api/v1/admin/groups/:id/rate-multipliers
func (h *GroupHandler) ClearGroupRateMultipliers(c *gin.Context) {
	groupID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Invalid group ID")
		return
	}

	if err := h.adminService.ClearGroupRateMultipliers(c.Request.Context(), groupID); err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, gin.H{"message": "Rate multipliers cleared successfully"})
}

// BatchSetGroupRateMultipliersRequest represents batch set rate multipliers request
type BatchSetGroupRateMultipliersRequest struct {
	Entries []batchGroupRateMultiplierEntry `json:"entries" binding:"required"`
}

// batchGroupRateMultiplierEntry: rate_multiplier is a pointer so a missing
// or null value is refused instead of silently becoming 0 (a zero override
// is a valid, free rate, also on a market tier).
type batchGroupRateMultiplierEntry struct {
	UserID         int64    `json:"user_id"`
	RateMultiplier *float64 `json:"rate_multiplier"`
}

// BatchSetGroupRateMultipliers handles batch setting rate multipliers for a group
// PUT /api/v1/admin/groups/:id/rate-multipliers
func (h *GroupHandler) BatchSetGroupRateMultipliers(c *gin.Context) {
	groupID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Invalid group ID")
		return
	}

	var req BatchSetGroupRateMultipliersRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	entries := make([]service.GroupRateMultiplierInput, 0, len(req.Entries))
	for i, e := range req.Entries {
		if e.RateMultiplier == nil {
			response.BadRequest(c, fmt.Sprintf("Invalid request: entries[%d].rate_multiplier is required", i))
			return
		}
		entries = append(entries, service.GroupRateMultiplierInput{UserID: e.UserID, RateMultiplier: *e.RateMultiplier})
	}

	if err := h.adminService.BatchSetGroupRateMultipliers(c.Request.Context(), groupID, entries); err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, gin.H{"message": "Rate multipliers updated successfully"})
}

// UpdateSortOrderRequest represents the request to update group sort orders
type UpdateSortOrderRequest struct {
	Updates []struct {
		ID        int64 `json:"id" binding:"required"`
		SortOrder int   `json:"sort_order"`
	} `json:"updates" binding:"required,min=1"`
}

// UpdateSortOrder handles updating group sort orders
// PUT /api/v1/admin/groups/sort-order
func (h *GroupHandler) UpdateSortOrder(c *gin.Context) {
	var req UpdateSortOrderRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	updates := make([]service.GroupSortOrderUpdate, 0, len(req.Updates))
	for _, u := range req.Updates {
		updates = append(updates, service.GroupSortOrderUpdate{
			ID:        u.ID,
			SortOrder: u.SortOrder,
		})
	}

	if err := h.adminService.UpdateGroupSortOrders(c.Request.Context(), updates); err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, gin.H{"message": "Sort order updated successfully"})
}
