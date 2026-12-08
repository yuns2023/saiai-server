// Package handler provides HTTP request handlers for the application.
package handler

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

// APIKeyHandler handles API key-related requests
type APIKeyHandler struct {
	apiKeyService *service.APIKeyService
}

// NewAPIKeyHandler creates a new APIKeyHandler
func NewAPIKeyHandler(apiKeyService *service.APIKeyService) *APIKeyHandler {
	return &APIKeyHandler{
		apiKeyService: apiKeyService,
	}
}

// CreateAPIKeyRequest represents the create API key request payload
type CreateAPIKeyRequest struct {
	SmartSwitch   *domain.KeySmartSwitchPolicy `json:"smart_switch,omitempty"`
	Name          string                       `json:"name" binding:"required"`
	GroupID       *int64                       `json:"group_id"`        // nullable
	CustomKey     *string                      `json:"custom_key"`      // 可选的自定义key
	IPWhitelist   []string                     `json:"ip_whitelist"`    // IP 白名单
	IPBlacklist   []string                     `json:"ip_blacklist"`    // IP 黑名单
	Quota         *float64                     `json:"quota"`           // 配额限制 (USD)
	ExpiresInDays *int                         `json:"expires_in_days"` // 过期天数

	// Rate limit fields (0 = unlimited)
	RateLimit5h *float64 `json:"rate_limit_5h"`
	RateLimit1d *float64 `json:"rate_limit_1d"`
	RateLimit7d *float64 `json:"rate_limit_7d"`

	MaxConcurrency *int `json:"max_concurrency"` // nil = default

	// MarketMaxRate: the cap for a free pricing tier, a decimal string with
	// at most 4 decimals (null = none; required on ask tiers).
	MarketMaxRate json.RawMessage `json:"market_max_rate"`

	// ResaleRate: the per-key resale price (decimal string or number in
	// (0, 10]; absent / null = ordinary key).
	ResaleRate json.RawMessage `json:"resale_rate"`
}

// UpdateAPIKeyRequest represents the update API key request payload
type UpdateAPIKeyRequest struct {
	SmartSwitch *domain.KeySmartSwitchPolicy `json:"smart_switch,omitempty"`
	Name        string                       `json:"name"`
	GroupID     *int64                       `json:"group_id"`
	Status      string                       `json:"status" binding:"omitempty,oneof=active inactive"`
	IPWhitelist []string                     `json:"ip_whitelist"` // IP 白名单；缺省/null 不修改，[] 清空
	IPBlacklist []string                     `json:"ip_blacklist"` // IP 黑名单；缺省/null 不修改，[] 清空
	Quota       *float64                     `json:"quota"`        // 配额限制 (USD), 0=无限制
	ExpiresAt   *string                      `json:"expires_at"`   // 过期时间 (ISO 8601)
	ResetQuota  *bool                        `json:"reset_quota"`  // 重置已用配额

	// Rate limit fields (nil = no change, 0 = unlimited)
	RateLimit5h         *float64 `json:"rate_limit_5h"`
	RateLimit1d         *float64 `json:"rate_limit_1d"`
	RateLimit7d         *float64 `json:"rate_limit_7d"`
	ResetRateLimitUsage *bool    `json:"reset_rate_limit_usage"` // 重置限速用量

	MaxConcurrency *int `json:"max_concurrency"` // nil = no change

	// MarketMaxRate: absent = keep, null or "" = clear, value = set.
	MarketMaxRate json.RawMessage `json:"market_max_rate"`

	// ResaleRate: absent = keep; the resale mode is immutable (a value on an
	// ordinary key or an explicit null on a resale key is a 400); a value on a
	// resale key changes its price.
	ResaleRate json.RawMessage `json:"resale_rate"`
}

// List handles listing user's API keys with pagination
// GET /api/v1/api-keys
func (h *APIKeyHandler) List(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}

	page, pageSize := response.ParsePagination(c)
	params := pagination.PaginationParams{Page: page, PageSize: pageSize}

	// Parse filter parameters
	var filters service.APIKeyListFilters
	if search := apiKeySearchTerm(c.Query("search")); search != "" {
		filters.Search = search
	}
	filters.Status = c.Query("status")
	if groupIDStr := c.Query("group_id"); groupIDStr != "" {
		gid, err := strconv.ParseInt(groupIDStr, 10, 64)
		if err == nil {
			filters.GroupID = &gid
		}
	}

	keys, result, err := h.apiKeyService.List(c.Request.Context(), subject.UserID, params, filters)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	out := make([]dto.APIKey, 0, len(keys))
	for i := range keys {
		out = append(out, *dto.APIKeyFromService(&keys[i]))
	}
	response.Paginated(c, out, result.Total, page, pageSize)
}

// apiKeySearchTerm trims the key list search and keeps at most 100
// characters (a name is up to 100 characters; cutting bytes could split a
// UTF-8 character and make a full CJK name unsearchable).
func apiKeySearchTerm(raw string) string {
	search := strings.TrimSpace(raw)
	if utf8.RuneCountInString(search) > service.MaxAPIKeyNameRunes {
		search = string([]rune(search)[:service.MaxAPIKeyNameRunes])
	}
	return search
}

// GetByID handles getting a single API key
// GET /api/v1/api-keys/:id
func (h *APIKeyHandler) GetByID(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}

	keyID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Invalid key ID")
		return
	}

	key, err := h.apiKeyService.GetByID(c.Request.Context(), keyID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	// 验证所有权
	if key.UserID != subject.UserID {
		response.Forbidden(c, "Not authorized to access this key")
		return
	}

	response.Success(c, dto.APIKeyFromService(key))
}

// Create handles creating a new API key
// POST /api/v1/api-keys
func (h *APIKeyHandler) Create(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}

	var req CreateAPIKeyRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	// Reject before the idempotency wrapper and ent: a stable 400 reason,
	// never a validator 500.
	if err := service.ValidateAPIKeyName(req.Name); err != nil {
		response.ErrorFrom(c, err)
		return
	}

	svcReq := service.CreateAPIKeyRequest{
		SmartSwitch:    req.SmartSwitch,
		Name:           req.Name,
		GroupID:        req.GroupID,
		CustomKey:      req.CustomKey,
		IPWhitelist:    req.IPWhitelist,
		IPBlacklist:    req.IPBlacklist,
		ExpiresInDays:  req.ExpiresInDays,
		MaxConcurrency: req.MaxConcurrency,
		MarketMaxRate:  service.MarketRateInputFromJSON(req.MarketMaxRate),
		ResaleRate:     service.ResaleRateInputFromJSON(req.ResaleRate),
	}
	if req.Quota != nil {
		svcReq.Quota = *req.Quota
	}
	if req.RateLimit5h != nil {
		svcReq.RateLimit5h = *req.RateLimit5h
	}
	if req.RateLimit1d != nil {
		svcReq.RateLimit1d = *req.RateLimit1d
	}
	if req.RateLimit7d != nil {
		svcReq.RateLimit7d = *req.RateLimit7d
	}

	executeUserIdempotentJSON(c, "user.api_keys.create", req, service.DefaultWriteIdempotencyTTL(), func(ctx context.Context) (any, error) {
		key, err := h.apiKeyService.Create(ctx, subject.UserID, svcReq)
		if err != nil {
			return nil, err
		}
		return dto.APIKeyFromService(key), nil
	})
}

// Update handles updating an API key
// PUT /api/v1/api-keys/:id
func (h *APIKeyHandler) Update(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}

	keyID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Invalid key ID")
		return
	}

	var req UpdateAPIKeyRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	if req.Name != "" {
		if err := service.ValidateAPIKeyName(req.Name); err != nil {
			response.ErrorFrom(c, err)
			return
		}
	}

	svcReq := service.UpdateAPIKeyRequest{
		SmartSwitch:         req.SmartSwitch,
		IPWhitelist:         req.IPWhitelist,
		IPBlacklist:         req.IPBlacklist,
		Quota:               req.Quota,
		ResetQuota:          req.ResetQuota,
		RateLimit5h:         req.RateLimit5h,
		RateLimit1d:         req.RateLimit1d,
		RateLimit7d:         req.RateLimit7d,
		ResetRateLimitUsage: req.ResetRateLimitUsage,
		MaxConcurrency:      req.MaxConcurrency,
		MarketMaxRate:       service.MarketRateInputFromJSON(req.MarketMaxRate),
		ResaleRate:          service.ResaleRateInputFromJSON(req.ResaleRate),
	}
	if req.Name != "" {
		svcReq.Name = &req.Name
	}
	svcReq.GroupID = req.GroupID
	if req.Status != "" {
		svcReq.Status = &req.Status
	}
	// Parse expires_at if provided
	if req.ExpiresAt != nil {
		if *req.ExpiresAt == "" {
			// Empty string means clear expiration
			svcReq.ExpiresAt = nil
			svcReq.ClearExpiration = true
		} else {
			t, err := time.Parse(time.RFC3339, *req.ExpiresAt)
			if err != nil {
				response.BadRequest(c, "Invalid expires_at format: "+err.Error())
				return
			}
			svcReq.ExpiresAt = &t
		}
	}

	key, err := h.apiKeyService.Update(c.Request.Context(), keyID, subject.UserID, svcReq)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, dto.APIKeyFromService(key))
}

// Delete handles deleting an API key
// DELETE /api/v1/api-keys/:id
func (h *APIKeyHandler) Delete(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}

	keyID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Invalid key ID")
		return
	}

	err = h.apiKeyService.Delete(c.Request.Context(), keyID, subject.UserID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, gin.H{"message": "API key deleted successfully"})
}

// GetAvailableGroups 获取用户可以绑定的分组列表
// GET /api/v1/groups/available
func (h *APIKeyHandler) GetAvailableGroups(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}

	groups, err := h.apiKeyService.GetAvailableGroups(c.Request.Context(), subject.UserID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	out := make([]dto.Group, 0, len(groups))
	for i := range groups {
		out = append(out, *dto.GroupFromService(&groups[i]))
	}
	response.Success(c, out)
}

// GetUserGroupRates 获取当前用户的专属分组倍率配置
// GET /api/v1/groups/rates
func (h *APIKeyHandler) GetUserGroupRates(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}

	rates, err := h.apiKeyService.GetUserGroupRates(c.Request.Context(), subject.UserID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, rates)
}
