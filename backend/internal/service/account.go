// Package service provides business logic and domain services for the application.
package service

import (
	"encoding/json"
	"errors"
	"hash/fnv"
	"math"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
)

type Account struct {
	CarpoolUserIDs []int64            `json:"carpool_user_ids"`
	CarpoolAPIKeys []CarpoolAPIKeyRef `json:"carpool_api_keys"`
	ID             int64
	Name           string
	Notes          *string
	Platform       string
	Type           string
	Credentials    map[string]any
	Extra          map[string]any
	ProxyID        *int64
	Concurrency    int
	Priority       int
	// RateMultiplier 账号计费倍率（>=0，允许 0 表示该账号计费为 0）。
	// 使用指针用于兼容旧版本调度缓存（Redis）中缺字段的情况：nil 表示按 1.0 处理。
	RateMultiplier *float64
	// PaygDiscountMultiplier is a legacy field retained for rollback and
	// historical export compatibility. New billing uses the owning user's factor.
	PaygDiscountMultiplier *float64
	LoadFactor             *int // 调度负载因子；nil 表示使用 Concurrency
	// OwnerUserID is the hosted owner (platform user who brought the account).
	// Informational for admin views only: copies held in the scheduler cache
	// can be stale (whole-object cache write-backs), so never use this field
	// for authorization or usage attribution — usage rows snapshot the owner
	// from the database inside the INSERT.
	OwnerUserID        *int64
	Status             string
	ErrorMessage       string
	ErrorAt            *time.Time // 进入 error 状态的时间，由数据库触发器维护
	LastUsedAt         *time.Time
	ExpiresAt          *time.Time
	AutoPauseOnExpired bool
	CreatedAt          time.Time
	UpdatedAt          time.Time

	// UpstreamAccountUUID is the normalized upstream identity (Anthropic
	// account.uuid); nil = identity unknown. Unique among live accounts of a
	// platform (database index).
	UpstreamAccountUUID *string
	// SelfOnboarded accounts came from a user hosting application and must
	// never be used without a working proxy (see EgressProxyURL).
	SelfOnboarded bool
	// OwnerPausedAt / OwnerWithdrawRequestedAt: the hosted owner stopped new
	// scheduling. Same effect as an admin turning schedulable off: queued or
	// in-flight requests are not interrupted.
	OwnerPausedAt            *time.Time
	OwnerWithdrawRequestedAt *time.Time
	// ClaudePlanKind is the owner-declared real Claude plan (a label, see
	// HostedPlanKind*); nil = not labelled. Never written by the generic
	// whole-row Update.
	ClaudePlanKind *string
	// HostedPlanKind is the owner-declared real plan across all supported
	// hosted platforms (Claude / Codex / Antigravity / Grok; coalesces
	// hosted_plan_kind and claude_plan_kind on read). Label only; never
	// written by the generic whole-row Update.
	HostedPlanKind *string

	Schedulable bool

	RateLimitedAt    *time.Time
	RateLimitResetAt *time.Time
	OverloadUntil    *time.Time

	TempUnschedulableUntil  *time.Time
	TempUnschedulableReason string

	SessionWindowStart  *time.Time
	SessionWindowEnd    *time.Time
	SessionWindowStatus string

	Proxy *Proxy
	// AccountGroups / GroupIDs / Groups are the admin memberships.
	// MarketGroupIDs are the owner's market listings (account_groups.source
	// = 'market'): dispatchable only on the market buyer path of that tier
	// (see market_dispatch.go); an account with one is not "ungrouped".
	// MarketListing is the listing snapshot of a listed account.
	AccountGroups  []AccountGroup
	GroupIDs       []int64
	Groups         []*Group
	MarketGroupIDs []int64               `json:"market_group_ids,omitempty"`
	MarketListing  *AccountMarketListing `json:"market_listing,omitempty"`

	// model_mapping 热路径缓存（非持久化字段）
	modelMappingCache               map[string]string
	modelMappingCacheReady          bool
	modelMappingCacheCredentialsPtr uintptr
	modelMappingCacheRawPtr         uintptr
	modelMappingCacheRawLen         int
	modelMappingCacheRawSig         uint64
}

type TempUnschedulableRule struct {
	ErrorCode       int      `json:"error_code"`
	Keywords        []string `json:"keywords"`
	DurationMinutes int      `json:"duration_minutes"`
	Description     string   `json:"description"`
}

func (a *Account) IsActive() bool {
	return a.Status == StatusActive
}

// BillingRateMultiplier 返回账号计费倍率。
// - nil 表示未配置/旧缓存缺字段，按 1.0 处理
// - 允许 0，表示该账号计费为 0
// - 负数属于非法数据，出于安全考虑按 1.0 处理
func (a *Account) BillingRateMultiplier() float64 {
	if a == nil || a.RateMultiplier == nil {
		return 1.0
	}
	if *a.RateMultiplier < 0 {
		return 1.0
	}
	return *a.RateMultiplier
}

func (a *Account) PaygDiscountRate() float64 {
	if a == nil || a.PaygDiscountMultiplier == nil || *a.PaygDiscountMultiplier < 0 || *a.PaygDiscountMultiplier > 1 {
		return 1
	}
	return *a.PaygDiscountMultiplier
}

func validatePaygDiscountMultiplier(rate *float64) error {
	if rate != nil && (math.IsNaN(*rate) || math.IsInf(*rate, 0) || *rate < 0 || *rate > 1 || math.Abs(*rate*10000-math.Round(*rate*10000)) > 1e-7) {
		return errors.New("payg_discount_multiplier must be between 0 and 1 with at most four decimals")
	}
	return nil
}

func (a *Account) EffectiveLoadFactor() int {
	if a == nil {
		return 1
	}
	if a.LoadFactor != nil && *a.LoadFactor > 0 {
		return *a.LoadFactor
	}
	if a.Concurrency > 0 {
		return a.Concurrency
	}
	return 1
}

func (a *Account) IsSchedulable() bool {
	if a == nil || !domain.IsSupportedPlatform(a.Platform) {
		return false
	}
	if !a.IsActive() || !a.Schedulable {
		return false
	}
	now := time.Now()
	if a.AutoPauseOnExpired && a.ExpiresAt != nil && !now.Before(*a.ExpiresAt) {
		return false
	}
	if a.OverloadUntil != nil && now.Before(*a.OverloadUntil) {
		return false
	}
	if a.RateLimitResetAt != nil && now.Before(*a.RateLimitResetAt) {
		return false
	}
	if a.TempUnschedulableUntil != nil && now.Before(*a.TempUnschedulableUntil) {
		return false
	}
	if a.IsClaudeOAuthTokenSchedulingDisabled(now) {
		return false
	}
	if a.IsOwnerOrProxyBlocked() {
		return false
	}
	return true
}

// IsAntigravitySchedulable reports whether a marked (agy_v2) Antigravity OAuth
// account may be scheduled by the dedicated Antigravity gateway. It never
// widens Account.IsSchedulable(), which stays Claude/OpenAI only.
func (a *Account) IsAntigravitySchedulable() bool {
	return a.isAntigravitySchedulableAt(time.Now())
}

func (a *Account) isAntigravitySchedulableAt(now time.Time) bool {
	if a == nil || a.Type != AccountTypeOAuth || !domain.IsAntigravityAccountUsable(a.Platform, a.Credentials) {
		return false
	}
	if !a.IsActive() || !a.Schedulable {
		return false
	}
	if a.IsOwnerOrProxyBlocked() {
		return false
	}
	if a.AutoPauseOnExpired && a.ExpiresAt != nil && !now.Before(*a.ExpiresAt) {
		return false
	}
	if a.OverloadUntil != nil && now.Before(*a.OverloadUntil) {
		return false
	}
	if a.RateLimitResetAt != nil && now.Before(*a.RateLimitResetAt) {
		return false
	}
	if a.TempUnschedulableUntil != nil && now.Before(*a.TempUnschedulableUntil) {
		return false
	}
	return true
}

// IsGrokSchedulable reports whether a marked (grok_v1) Grok OAuth account may
// be scheduled by the dedicated Grok gateway. It never widens
// Account.IsSchedulable(), which stays Claude/OpenAI only.
func (a *Account) IsGrokSchedulable() bool {
	return a.isGrokSchedulableAt(time.Now())
}

func (a *Account) isGrokSchedulableAt(now time.Time) bool {
	if a == nil || a.Type != AccountTypeOAuth || !domain.IsGrokAccountUsable(a.Platform, a.Credentials) {
		return false
	}
	if !a.IsActive() || !a.Schedulable {
		return false
	}
	if a.IsOwnerOrProxyBlocked() {
		return false
	}
	if a.AutoPauseOnExpired && a.ExpiresAt != nil && !now.Before(*a.ExpiresAt) {
		return false
	}
	if a.OverloadUntil != nil && now.Before(*a.OverloadUntil) {
		return false
	}
	if a.RateLimitResetAt != nil && now.Before(*a.RateLimitResetAt) {
		return false
	}
	if a.TempUnschedulableUntil != nil && now.Before(*a.TempUnschedulableUntil) {
		return false
	}
	return true
}

// IsOwnerOrProxyBlocked reports conditions that stop new scheduling on top of
// the admin switches: the hosted owner paused the account or asked for its
// removal, or a self-onboarded account has no usable proxy.
func (a *Account) IsOwnerOrProxyBlocked() bool {
	if a == nil {
		return false
	}
	if a.OwnerPausedAt != nil || a.OwnerWithdrawRequestedAt != nil {
		return true
	}
	return a.SelfOnboarded && !a.hasUsableProxy()
}

func (a *Account) hasUsableProxy() bool {
	return a.ProxyID != nil && a.Proxy != nil && a.Proxy.IsActive() && strings.TrimSpace(a.Proxy.Host) != ""
}

// ErrAccountProxyRequired: a self-onboarded account would otherwise be sent
// directly from the server.
var ErrAccountProxyRequired = errors.New("account requires a proxy but none is usable")

// EgressProxyURL is the proxy URL for upstream requests of this account.
// "" means direct egress, which self-onboarded accounts never get: for them a
// missing, deleted or disabled proxy is an error.
func (a *Account) EgressProxyURL() (string, error) {
	if a == nil {
		return "", nil
	}
	if a.SelfOnboarded {
		if !a.hasUsableProxy() {
			return "", ErrAccountProxyRequired
		}
		return a.Proxy.URL(), nil
	}
	if a.ProxyID != nil && a.Proxy != nil {
		return a.Proxy.URL(), nil
	}
	return "", nil
}

func (a *Account) IsRateLimited() bool {
	if a.RateLimitResetAt == nil {
		return false
	}
	return time.Now().Before(*a.RateLimitResetAt)
}

func (a *Account) IsOverloaded() bool {
	if a.OverloadUntil == nil {
		return false
	}
	return time.Now().Before(*a.OverloadUntil)
}

func (a *Account) IsOAuth() bool {
	return a.Type == AccountTypeOAuth || a.Type == AccountTypeSetupToken
}

func (a *Account) CanGetUsage() bool {
	return a.Type == AccountTypeOAuth
}

func (a *Account) GetCredential(key string) string {
	if a.Credentials == nil {
		return ""
	}
	v, ok := a.Credentials[key]
	if !ok || v == nil {
		return ""
	}

	// 支持多种类型（兼容历史数据中 expires_at 等字段可能是数字或字符串）
	switch val := v.(type) {
	case string:
		return val
	case json.Number:
		// GORM datatypes.JSONMap 使用 UseNumber() 解析，数字类型为 json.Number
		return val.String()
	case float64:
		// JSON 解析后数字默认为 float64
		return strconv.FormatInt(int64(val), 10)
	case int64:
		return strconv.FormatInt(val, 10)
	case int:
		return strconv.Itoa(val)
	default:
		return ""
	}
}

// GetCredentialAsTime 解析凭证中的时间戳字段，支持多种格式
// 兼容以下格式：
//   - RFC3339 字符串: "2025-01-01T00:00:00Z"
//   - Unix 时间戳字符串: "1735689600"
//   - Unix 时间戳数字: 1735689600 (float64/int64/json.Number)
func (a *Account) GetCredentialAsTime(key string) *time.Time {
	s := a.GetCredential(key)
	if s == "" {
		return nil
	}
	// 尝试 RFC3339 格式
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return &t
	}
	// 尝试 Unix 时间戳（纯数字字符串）
	if ts, err := strconv.ParseInt(s, 10, 64); err == nil {
		t := time.Unix(ts, 0)
		return &t
	}
	return nil
}

// GetCredentialAsInt64 解析凭证中的 int64 字段
// 用于读取 _token_version 等内部字段
func (a *Account) GetCredentialAsInt64(key string) int64 {
	if a == nil || a.Credentials == nil {
		return 0
	}
	val, ok := a.Credentials[key]
	if !ok || val == nil {
		return 0
	}
	switch v := val.(type) {
	case int64:
		return v
	case float64:
		return int64(v)
	case int:
		return int64(v)
	case json.Number:
		if i, err := v.Int64(); err == nil {
			return i
		}
	case string:
		if i, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
			return i
		}
	}
	return 0
}

func (a *Account) IsTempUnschedulableEnabled() bool {
	if a.Credentials == nil {
		return false
	}
	raw, ok := a.Credentials["temp_unschedulable_enabled"]
	if !ok || raw == nil {
		return false
	}
	enabled, ok := raw.(bool)
	return ok && enabled
}

func (a *Account) GetTempUnschedulableRules() []TempUnschedulableRule {
	if a.Credentials == nil {
		return nil
	}
	raw, ok := a.Credentials["temp_unschedulable_rules"]
	if !ok || raw == nil {
		return nil
	}

	arr, ok := raw.([]any)
	if !ok {
		return nil
	}

	rules := make([]TempUnschedulableRule, 0, len(arr))
	for _, item := range arr {
		entry, ok := item.(map[string]any)
		if !ok || entry == nil {
			continue
		}

		rule := TempUnschedulableRule{
			ErrorCode:       parseTempUnschedInt(entry["error_code"]),
			Keywords:        parseTempUnschedStrings(entry["keywords"]),
			DurationMinutes: parseTempUnschedInt(entry["duration_minutes"]),
			Description:     parseTempUnschedString(entry["description"]),
		}

		if rule.ErrorCode <= 0 || rule.DurationMinutes <= 0 || len(rule.Keywords) == 0 {
			continue
		}

		rules = append(rules, rule)
	}

	return rules
}

func parseTempUnschedString(value any) string {
	s, ok := value.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(s)
}

func parseTempUnschedStrings(value any) []string {
	if value == nil {
		return nil
	}

	var raw []string
	switch v := value.(type) {
	case []string:
		raw = v
	case []any:
		raw = make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok {
				raw = append(raw, s)
			}
		}
	default:
		return nil
	}

	out := make([]string, 0, len(raw))
	for _, item := range raw {
		s := strings.TrimSpace(item)
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func normalizeAccountNotes(value *string) *string {
	if value == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*value)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

func parseTempUnschedInt(value any) int {
	switch v := value.(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	case json.Number:
		if i, err := v.Int64(); err == nil {
			return int(i)
		}
	case string:
		if i, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			return i
		}
	}
	return 0
}

func (a *Account) GetModelMapping() map[string]string {
	credentialsPtr := mapPtr(a.Credentials)
	rawMapping, _ := a.Credentials["model_mapping"].(map[string]any)
	rawPtr := mapPtr(rawMapping)
	rawLen := len(rawMapping)
	rawSig := uint64(0)
	rawSigReady := false

	if a.modelMappingCacheReady &&
		a.modelMappingCacheCredentialsPtr == credentialsPtr &&
		a.modelMappingCacheRawPtr == rawPtr &&
		a.modelMappingCacheRawLen == rawLen {
		rawSig = modelMappingSignature(rawMapping)
		rawSigReady = true
		if a.modelMappingCacheRawSig == rawSig {
			return a.modelMappingCache
		}
	}

	mapping := a.resolveModelMapping(rawMapping)
	if !rawSigReady {
		rawSig = modelMappingSignature(rawMapping)
	}

	a.modelMappingCache = mapping
	a.modelMappingCacheReady = true
	a.modelMappingCacheCredentialsPtr = credentialsPtr
	a.modelMappingCacheRawPtr = rawPtr
	a.modelMappingCacheRawLen = rawLen
	a.modelMappingCacheRawSig = rawSig
	return mapping
}

func (a *Account) resolveModelMapping(rawMapping map[string]any) map[string]string {
	if a.Credentials == nil {
		// Bedrock 默认映射由 forwardBedrock 统一处理（需配合 region prefix 调整）
		return nil
	}
	if len(rawMapping) == 0 {
		return nil
	}

	result := make(map[string]string)
	for k, v := range rawMapping {
		if s, ok := v.(string); ok {
			result[k] = s
		}
	}
	if len(result) > 0 {
		return result
	}
	return nil
}

func mapPtr(m map[string]any) uintptr {
	if m == nil {
		return 0
	}
	return reflect.ValueOf(m).Pointer()
}

func modelMappingSignature(rawMapping map[string]any) uint64 {
	if len(rawMapping) == 0 {
		return 0
	}
	keys := make([]string, 0, len(rawMapping))
	for k := range rawMapping {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	h := fnv.New64a()
	for _, k := range keys {
		_, _ = h.Write([]byte(k))
		_, _ = h.Write([]byte{0})
		if v, ok := rawMapping[k].(string); ok {
			_, _ = h.Write([]byte(v))
		} else {
			_, _ = h.Write([]byte{1})
		}
		_, _ = h.Write([]byte{0xff})
	}
	return h.Sum64()
}

// IsModelSupported 检查模型是否在 model_mapping 中（支持通配符）
// 如果未配置 mapping，返回 true（允许所有模型）
func (a *Account) IsModelSupported(requestedModel string) bool {
	if a.IsModelBlocked(requestedModel) {
		return false
	}
	mapping := a.GetModelMapping()
	if len(mapping) == 0 {
		return true // 无映射 = 允许所有
	}
	// 精确匹配
	if _, exists := mapping[requestedModel]; exists {
		return true
	}
	// 通配符匹配
	for pattern := range mapping {
		if matchWildcard(pattern, requestedModel) {
			return true
		}
	}
	return false
}

// GetMappedModel 获取映射后的模型名（支持通配符，最长优先匹配）
// 如果未配置 mapping，返回原始模型名
func (a *Account) GetMappedModel(requestedModel string) string {
	mappedModel, _ := a.ResolveMappedModel(requestedModel)
	return mappedModel
}

// ResolveMappedModel 获取映射后的模型名，并返回是否命中了账号级映射。
// matched=true 表示命中了精确映射或通配符映射，即使映射结果与原模型名相同。
func (a *Account) ResolveMappedModel(requestedModel string) (mappedModel string, matched bool) {
	mapping := a.GetModelMapping()
	if len(mapping) == 0 {
		return requestedModel, false
	}
	// 精确匹配优先
	if mappedModel, exists := mapping[requestedModel]; exists {
		return mappedModel, true
	}
	// 通配符匹配（最长优先）
	return matchWildcardMappingResult(mapping, requestedModel)
}

func (a *Account) GetBaseURL() string {
	if a.Type != AccountTypeAPIKey {
		return ""
	}
	baseURL := a.GetCredential("base_url")
	if baseURL == "" {
		return "https://api.anthropic.com"
	}
	return baseURL
}

func (a *Account) GetExtraString(key string) string {
	if a.Extra == nil {
		return ""
	}
	if v, ok := a.Extra[key]; ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

func (a *Account) GetClaudeUserID() string {
	if v := strings.TrimSpace(a.GetExtraString("claude_user_id")); v != "" {
		return v
	}
	if v := strings.TrimSpace(a.GetExtraString("anthropic_user_id")); v != "" {
		return v
	}
	if v := strings.TrimSpace(a.GetCredential("claude_user_id")); v != "" {
		return v
	}
	if v := strings.TrimSpace(a.GetCredential("anthropic_user_id")); v != "" {
		return v
	}
	return ""
}

// matchWildcard 通配符匹配（仅支持末尾 *），用于 model_mapping。
func matchWildcard(pattern, str string) bool {
	if strings.HasSuffix(pattern, "*") {
		prefix := pattern[:len(pattern)-1]
		return strings.HasPrefix(str, prefix)
	}
	return pattern == str
}

func matchWildcardMappingResult(mapping map[string]string, requestedModel string) (string, bool) {
	// 收集所有匹配的 pattern，按长度降序排序（最长优先）
	type patternMatch struct {
		pattern string
		target  string
	}
	var matches []patternMatch

	for pattern, target := range mapping {
		if matchWildcard(pattern, requestedModel) {
			matches = append(matches, patternMatch{pattern, target})
		}
	}

	if len(matches) == 0 {
		return requestedModel, false // 无匹配，返回原始模型名
	}

	// 按 pattern 长度降序排序
	sort.Slice(matches, func(i, j int) bool {
		if len(matches[i].pattern) != len(matches[j].pattern) {
			return len(matches[i].pattern) > len(matches[j].pattern)
		}
		return matches[i].pattern < matches[j].pattern
	})

	return matches[0].target, true
}

func (a *Account) IsCustomErrorCodesEnabled() bool {
	if a.Type != AccountTypeAPIKey || a.Credentials == nil {
		return false
	}
	if v, ok := a.Credentials["custom_error_codes_enabled"]; ok {
		if enabled, ok := v.(bool); ok {
			return enabled
		}
	}
	return false
}

// IsPoolMode 检查 API Key 账号是否启用池模式。
// 池模式下，上游错误不标记本地账号状态，而是在同一账号上重试。
func (a *Account) IsPoolMode() bool {
	if !a.IsAPIKeyOrBedrock() || a.Credentials == nil {
		return false
	}
	if v, ok := a.Credentials["pool_mode"]; ok {
		if enabled, ok := v.(bool); ok {
			return enabled
		}
	}
	return false
}

const (
	defaultPoolModeRetryCount = 3
	maxPoolModeRetryCount     = 10
)

// GetPoolModeRetryCount 返回池模式同账号重试次数。
// 未配置或配置非法时回退为默认值 3；小于 0 按 0 处理；过大则截断到 10。
func (a *Account) GetPoolModeRetryCount() int {
	if a == nil || !a.IsPoolMode() || a.Credentials == nil {
		return defaultPoolModeRetryCount
	}
	raw, ok := a.Credentials["pool_mode_retry_count"]
	if !ok || raw == nil {
		return defaultPoolModeRetryCount
	}
	count := parsePoolModeRetryCount(raw)
	if count < 0 {
		return 0
	}
	if count > maxPoolModeRetryCount {
		return maxPoolModeRetryCount
	}
	return count
}

func parsePoolModeRetryCount(value any) int {
	switch v := value.(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	case json.Number:
		if i, err := v.Int64(); err == nil {
			return int(i)
		}
	case string:
		if i, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			return i
		}
	}
	return defaultPoolModeRetryCount
}

// isPoolModeRetryableStatus 池模式下应触发同账号重试的状态码
func isPoolModeRetryableStatus(statusCode int) bool {
	switch statusCode {
	case 401, 403, 429:
		return true
	default:
		return false
	}
}

func (a *Account) GetCustomErrorCodes() []int {
	if a.Credentials == nil {
		return nil
	}
	raw, ok := a.Credentials["custom_error_codes"]
	if !ok || raw == nil {
		return nil
	}
	if arr, ok := raw.([]any); ok {
		result := make([]int, 0, len(arr))
		for _, v := range arr {
			if f, ok := v.(float64); ok {
				result = append(result, int(f))
			}
		}
		return result
	}
	return nil
}

func (a *Account) ShouldHandleErrorCode(statusCode int) bool {
	if !a.IsCustomErrorCodesEnabled() {
		return true
	}
	codes := a.GetCustomErrorCodes()
	if len(codes) == 0 {
		return true
	}
	for _, code := range codes {
		if code == statusCode {
			return true
		}
	}
	return false
}

func (a *Account) IsInterceptWarmupEnabled() bool {
	if a.Credentials == nil {
		return false
	}
	if v, ok := a.Credentials["intercept_warmup_requests"]; ok {
		if enabled, ok := v.(bool); ok {
			return enabled
		}
	}
	return false
}

func (a *Account) IsBedrock() bool {
	return a.Platform == PlatformAnthropic && a.Type == AccountTypeBedrock
}

func (a *Account) IsBedrockAPIKey() bool {
	return a.IsBedrock() && a.GetCredential("auth_mode") == "apikey"
}

// IsAPIKeyOrBedrock 返回账号类型是否支持配额和池模式等特性
func (a *Account) IsAPIKeyOrBedrock() bool {
	return a.Type == AccountTypeAPIKey || a.Type == AccountTypeBedrock
}

func (a *Account) IsOpenAI() bool {
	return a.Platform == PlatformOpenAI
}

func (a *Account) IsAnthropic() bool {
	return a.Platform == PlatformAnthropic
}

func (a *Account) IsOpenAIOAuth() bool {
	return a.IsOpenAI() && a.Type == AccountTypeOAuth
}

// SupportsSessionLimit reports whether the account supports per-account active
// session limits (max_sessions / session_idle_timeout_minutes).
func (a *Account) SupportsSessionLimit() bool {
	return a != nil && (a.IsAnthropicOAuthOrSetupToken() || a.IsOpenAIOAuth())
}

func (a *Account) IsOpenAIApiKey() bool {
	return a.IsOpenAI() && a.Type == AccountTypeAPIKey
}

const (
	// OpenAIUpstreamProtocolPlatformCompat keeps the existing OpenAI-compatible
	// API Key behavior. Missing values intentionally resolve to this mode.
	OpenAIUpstreamProtocolPlatformCompat = "platform_compat"
	// OpenAIUpstreamProtocolCodexNativeRelayV1 forwards the official Codex
	// Responses HTTP request shape to another Gateway using per-hop API-key auth.
	OpenAIUpstreamProtocolCodexNativeRelayV1 = "codex_native_relay_v1"
)

// GetOpenAIUpstreamProtocol returns the versioned protocol selected for an
// OpenAI API Key account. Unknown values fail closed to the legacy platform
// compatibility path so a typo cannot silently enable transparent relaying.
func (a *Account) GetOpenAIUpstreamProtocol() string {
	if a == nil || !a.IsOpenAIApiKey() || a.Extra == nil {
		return OpenAIUpstreamProtocolPlatformCompat
	}
	protocol, _ := a.Extra["openai_upstream_protocol"].(string)
	switch strings.ToLower(strings.TrimSpace(protocol)) {
	case OpenAIUpstreamProtocolCodexNativeRelayV1:
		return OpenAIUpstreamProtocolCodexNativeRelayV1
	default:
		return OpenAIUpstreamProtocolPlatformCompat
	}
}

func (a *Account) IsOpenAICodexNativeRelay() bool {
	return a.GetOpenAIUpstreamProtocol() == OpenAIUpstreamProtocolCodexNativeRelayV1
}

// GetOpenAICodexInstallationIDMode returns the configured installation-id rewrite
// mode for non-relay OpenAI OAuth accounts; all other accounts return passthrough.
func (a *Account) GetOpenAICodexInstallationIDMode() string {
	if a == nil || !a.IsOpenAIOAuth() || a.IsOpenAICodexNativeRelay() || a.Extra == nil {
		return OpenAICodexInstallationIDModePassthrough
	}
	raw, _ := a.Extra[OpenAICodexInstallationIDModeKey].(string)
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case OpenAICodexInstallationIDModePlatform:
		return OpenAICodexInstallationIDModePlatform
	case OpenAICodexInstallationIDModeDevice:
		return OpenAICodexInstallationIDModeDevice
	default:
		return OpenAICodexInstallationIDModePassthrough
	}
}

// GetOpenAICodexUAMode returns the Codex User-Agent policy mode for a
// non-relay OpenAI OAuth account ("off", "normalize", or "fixed").
// Supports backward-compatible reads of legacy openai_codex_ua_normalize_enabled.
// If mode is "fixed" without a valid preset, it fails open to "off".
func (a *Account) GetOpenAICodexUAMode() string {
	if a == nil || !a.IsOpenAIOAuth() || a.IsOpenAICodexNativeRelay() || a.Extra == nil {
		return OpenAICodexUAModeOff
	}
	mode, preset, err := resolveOpenAICodexUAPolicyFromExtra(a.Extra)
	if err != nil {
		return OpenAICodexUAModeOff
	}
	if mode == OpenAICodexUAModeFixed && preset == "" {
		return OpenAICodexUAModeOff
	}
	return mode
}

// GetOpenAICodexUAFixedPreset returns the fixed single-UA preset ("linux",
// "windows", or "macos") when openai_codex_ua_mode is "fixed", else "".
func (a *Account) GetOpenAICodexUAFixedPreset() string {
	if a == nil || !a.IsOpenAIOAuth() || a.IsOpenAICodexNativeRelay() || a.Extra == nil {
		return ""
	}
	mode, preset, err := resolveOpenAICodexUAPolicyFromExtra(a.Extra)
	if err != nil || mode != OpenAICodexUAModeFixed {
		return ""
	}
	return preset
}

// IsOpenAICodexUANormalizeEnabled reports whether same-OS Codex User-Agent
// normalization is active for this non-relay OpenAI OAuth account.
func (a *Account) IsOpenAICodexUANormalizeEnabled() bool {
	return a.GetOpenAICodexUAMode() == OpenAICodexUAModeNormalize
}

// SupportsClientOSRouting reports whether the account supports client OS routing
// (Anthropic OAuth/setup-token and non-relay OpenAI OAuth accounts).
func (a *Account) SupportsClientOSRouting() bool {
	if a == nil {
		return false
	}
	return a.IsAnthropicOAuthOrSetupToken() || (a.IsOpenAIOAuth() && !a.IsOpenAICodexNativeRelay())
}

// GetClientOSRoutingTargets returns the normalized target OS families configured
// on this account, or nil when disabled / unsupported / invalid.
func (a *Account) GetClientOSRoutingTargets() []string {
	if a == nil || !a.SupportsClientOSRouting() || a.Extra == nil {
		return nil
	}
	mode, err := parseClientOSRoutingModeValue(a.Extra[ClientOSRoutingModeKey])
	if err != nil || mode == ClientOSRoutingModeOff {
		return nil
	}
	targets, err := parseClientOSRoutingTargetsValue(a.Extra[ClientOSRoutingTargetsKey])
	if err != nil || len(targets) == 0 {
		return nil
	}
	return targets
}

// GetClientOSRoutingMode returns the active client OS routing mode ("off", "prefer", "strict").
// Unsupported accounts or accounts with empty/invalid targets degrade safely to "off".
func (a *Account) GetClientOSRoutingMode() string {
	if a == nil || !a.SupportsClientOSRouting() || a.Extra == nil {
		return ClientOSRoutingModeOff
	}
	mode, err := parseClientOSRoutingModeValue(a.Extra[ClientOSRoutingModeKey])
	if err != nil || mode == ClientOSRoutingModeOff {
		return ClientOSRoutingModeOff
	}
	targets, err := parseClientOSRoutingTargetsValue(a.Extra[ClientOSRoutingTargetsKey])
	if err != nil || len(targets) == 0 {
		return ClientOSRoutingModeOff
	}
	return mode
}

// AllowsClientOS reports whether this account is allowed to serve a request
// with the given normalized client OS family ("" means unknown).
func (a *Account) AllowsClientOS(clientOS string) bool {
	if a == nil || a.GetClientOSRoutingMode() != ClientOSRoutingModeStrict {
		return true
	}
	norm := NormalizeClientOSFamily(clientOS)
	if norm == "" {
		return false
	}
	for _, target := range a.GetClientOSRoutingTargets() {
		if target == norm {
			return true
		}
	}
	return false
}

// ClientOSAffinityTier returns the scheduling preference tier for clientOS
// (lower is preferred): 0=matched, 1=generic(off), 2=mismatched prefer, 3=strict mismatch.
func (a *Account) ClientOSAffinityTier(clientOS string) int {
	mode := a.GetClientOSRoutingMode()
	if mode == ClientOSRoutingModeOff {
		return clientOSAffinityTierGeneric
	}
	norm := NormalizeClientOSFamily(clientOS)
	if norm == "" {
		if mode == ClientOSRoutingModeStrict {
			return clientOSAffinityTierBlocked
		}
		return clientOSAffinityTierFallback
	}
	for _, target := range a.GetClientOSRoutingTargets() {
		if target == norm {
			return clientOSAffinityTierMatched
		}
	}
	if mode == ClientOSRoutingModeStrict {
		return clientOSAffinityTierBlocked
	}
	return clientOSAffinityTierFallback
}

// IsOpenAICodexNativeImageCapable reports whether the account can serve the
// native Codex image endpoints: directly (OAuth) or through a native relay.
func (a *Account) IsOpenAICodexNativeImageCapable() bool {
	return a != nil && (a.IsOpenAIOAuth() || a.IsOpenAICodexNativeRelay())
}

func (a *Account) GetOpenAIBaseURL() string {
	if !a.IsOpenAI() {
		return ""
	}
	if a.Type == AccountTypeAPIKey {
		baseURL := a.GetCredential("base_url")
		if baseURL != "" {
			return baseURL
		}
	}
	return "https://api.openai.com"
}

func (a *Account) GetOpenAIAccessToken() string {
	if !a.IsOpenAI() {
		return ""
	}
	return a.GetCredential("access_token")
}

func (a *Account) GetOpenAIRefreshToken() string {
	if !a.IsOpenAIOAuth() {
		return ""
	}
	return a.GetCredential("refresh_token")
}

func (a *Account) GetOpenAIIDToken() string {
	if !a.IsOpenAIOAuth() {
		return ""
	}
	return a.GetCredential("id_token")
}

func (a *Account) GetOpenAIApiKey() string {
	if !a.IsOpenAIApiKey() {
		return ""
	}
	return a.GetCredential("api_key")
}

func (a *Account) GetOpenAIUserAgent() string {
	if !a.IsOpenAI() {
		return ""
	}
	return a.GetCredential("user_agent")
}

func (a *Account) GetChatGPTAccountID() string {
	if !a.IsOpenAIOAuth() {
		return ""
	}
	return a.GetCredential("chatgpt_account_id")
}

func (a *Account) GetChatGPTUserID() string {
	if !a.IsOpenAIOAuth() {
		return ""
	}
	return a.GetCredential("chatgpt_user_id")
}

func (a *Account) GetOpenAIOrganizationID() string {
	if !a.IsOpenAIOAuth() {
		return ""
	}
	return a.GetCredential("organization_id")
}

func (a *Account) GetOpenAITokenExpiresAt() *time.Time {
	if !a.IsOpenAIOAuth() {
		return nil
	}
	return a.GetCredentialAsTime("expires_at")
}

func (a *Account) IsOpenAITokenExpired() bool {
	expiresAt := a.GetOpenAITokenExpiresAt()
	if expiresAt == nil {
		return false
	}
	return time.Now().Add(60 * time.Second).After(*expiresAt)
}

// IsOpenAIResponsesWebSocketV2Enabled 返回 OpenAI 账号是否开启 Responses WebSocket v2。
//
// 分类型新字段：
// - OAuth 账号：accounts.extra.openai_oauth_responses_websockets_v2_enabled
// - API Key 账号：accounts.extra.openai_apikey_responses_websockets_v2_enabled
//
// 兼容字段：
// - accounts.extra.responses_websockets_v2_enabled
// - accounts.extra.openai_ws_enabled（历史开关）
//
// 优先级：
// 1. 按账号类型读取分类型字段
// 2. 分类型字段缺失时，回退兼容字段
func (a *Account) IsOpenAIResponsesWebSocketV2Enabled() bool {
	if a == nil || !a.IsOpenAI() || a.Extra == nil {
		return false
	}
	// The native relay protocol owns a dedicated one-to-one WebSocket path.
	// Do not require a second account flag that can silently disable part of
	// the selected upstream protocol.
	if a.IsOpenAICodexNativeRelay() {
		return true
	}
	if a.IsOpenAIOAuth() {
		if enabled, ok := a.Extra["openai_oauth_responses_websockets_v2_enabled"].(bool); ok {
			return enabled
		}
	}
	if a.IsOpenAIApiKey() {
		if enabled, ok := a.Extra["openai_apikey_responses_websockets_v2_enabled"].(bool); ok {
			return enabled
		}
	}
	if enabled, ok := a.Extra["responses_websockets_v2_enabled"].(bool); ok {
		return enabled
	}
	if enabled, ok := a.Extra["openai_ws_enabled"].(bool); ok {
		return enabled
	}
	return false
}

const (
	OpenAIWSIngressModeOff         = "off"
	OpenAIWSIngressModeShared      = "shared"
	OpenAIWSIngressModeDedicated   = "dedicated"
	OpenAIWSIngressModeCtxPool     = "ctx_pool"
	OpenAIWSIngressModePassthrough = "passthrough"
)

func normalizeOpenAIWSIngressMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case OpenAIWSIngressModeOff:
		return OpenAIWSIngressModeOff
	case OpenAIWSIngressModeCtxPool:
		return OpenAIWSIngressModeCtxPool
	case OpenAIWSIngressModePassthrough:
		return OpenAIWSIngressModePassthrough
	case OpenAIWSIngressModeShared:
		return OpenAIWSIngressModeShared
	case OpenAIWSIngressModeDedicated:
		return OpenAIWSIngressModeDedicated
	default:
		return ""
	}
}

func normalizeOpenAIWSIngressDefaultMode(mode string) string {
	if normalized := normalizeOpenAIWSIngressMode(mode); normalized != "" {
		if normalized == OpenAIWSIngressModeShared || normalized == OpenAIWSIngressModeDedicated {
			return OpenAIWSIngressModeCtxPool
		}
		return normalized
	}
	return OpenAIWSIngressModeCtxPool
}

// ResolveOpenAIResponsesWebSocketV2Mode 返回账号在 WSv2 ingress 下的有效模式（off/ctx_pool/passthrough）。
//
// 优先级：
// 1. 分类型 mode 新字段（string）
// 2. 分类型 enabled 旧字段（bool）
// 3. 兼容 enabled 旧字段（bool）
// 4. defaultMode（非法时回退 ctx_pool）
func (a *Account) ResolveOpenAIResponsesWebSocketV2Mode(defaultMode string) string {
	resolvedDefault := normalizeOpenAIWSIngressDefaultMode(defaultMode)
	if a == nil || !a.IsOpenAI() {
		return OpenAIWSIngressModeOff
	}
	// Native relay WebSockets must never enter the shared connection pool or
	// the frame-rewriting compatibility path. One downstream connection owns
	// exactly one upstream connection.
	if a.IsOpenAICodexNativeRelay() {
		return OpenAIWSIngressModePassthrough
	}
	if a.Extra == nil {
		return resolvedDefault
	}

	resolveModeString := func(key string) (string, bool) {
		raw, ok := a.Extra[key]
		if !ok {
			return "", false
		}
		mode, ok := raw.(string)
		if !ok {
			return "", false
		}
		normalized := normalizeOpenAIWSIngressMode(mode)
		if normalized == "" {
			return "", false
		}
		return normalized, true
	}
	resolveBoolMode := func(key string) (string, bool) {
		raw, ok := a.Extra[key]
		if !ok {
			return "", false
		}
		enabled, ok := raw.(bool)
		if !ok {
			return "", false
		}
		if enabled {
			return OpenAIWSIngressModeCtxPool, true
		}
		return OpenAIWSIngressModeOff, true
	}

	if a.IsOpenAIOAuth() {
		if mode, ok := resolveModeString("openai_oauth_responses_websockets_v2_mode"); ok {
			return mode
		}
		if mode, ok := resolveBoolMode("openai_oauth_responses_websockets_v2_enabled"); ok {
			return mode
		}
	}
	if a.IsOpenAIApiKey() {
		if mode, ok := resolveModeString("openai_apikey_responses_websockets_v2_mode"); ok {
			return mode
		}
		if mode, ok := resolveBoolMode("openai_apikey_responses_websockets_v2_enabled"); ok {
			return mode
		}
	}
	if mode, ok := resolveBoolMode("responses_websockets_v2_enabled"); ok {
		return mode
	}
	if mode, ok := resolveBoolMode("openai_ws_enabled"); ok {
		return mode
	}
	// 兼容旧值：shared/dedicated 语义都归并到 ctx_pool。
	if resolvedDefault == OpenAIWSIngressModeShared || resolvedDefault == OpenAIWSIngressModeDedicated {
		return OpenAIWSIngressModeCtxPool
	}
	return resolvedDefault
}

// IsOpenAIWSForceHTTPEnabled 返回账号级“强制 HTTP”开关。
// 字段：accounts.extra.openai_ws_force_http。
func (a *Account) IsOpenAIWSForceHTTPEnabled() bool {
	if a == nil || !a.IsOpenAI() || a.Extra == nil {
		return false
	}
	enabled, ok := a.Extra["openai_ws_force_http"].(bool)
	return ok && enabled
}

// IsOpenAIWSAllowStoreRecoveryEnabled 返回账号级 store 恢复开关。
// 字段：accounts.extra.openai_ws_allow_store_recovery。
func (a *Account) IsOpenAIWSAllowStoreRecoveryEnabled() bool {
	if a == nil || !a.IsOpenAI() || a.Extra == nil {
		return false
	}
	enabled, ok := a.Extra["openai_ws_allow_store_recovery"].(bool)
	return ok && enabled
}

// IsAnthropicAPIKeyPassthroughEnabled 返回 Anthropic API Key 账号是否启用“自动透传（仅替换认证）”。
// 字段：accounts.extra.anthropic_passthrough。
// 字段缺失或类型不正确时，按 false（关闭）处理。
func (a *Account) IsAnthropicAPIKeyPassthroughEnabled() bool {
	if a == nil || a.Platform != PlatformAnthropic || a.Type != AccountTypeAPIKey || a.Extra == nil {
		return false
	}
	enabled, ok := a.Extra["anthropic_passthrough"].(bool)
	return ok && enabled
}

// IsCodexCLIOnlyEnabled 返回 OpenAI OAuth 账号是否启用“仅允许 Codex 官方客户端”。
// 字段：accounts.extra.codex_cli_only。
// 字段缺失或类型不正确时，按 false（关闭）处理。
func (a *Account) IsCodexCLIOnlyEnabled() bool {
	if a == nil || !a.IsOpenAIOAuth() || a.Extra == nil {
		return false
	}
	enabled, ok := a.Extra["codex_cli_only"].(bool)
	return ok && enabled
}

// WindowCostSchedulability 窗口费用调度状态
type WindowCostSchedulability int

const (
	// WindowCostSchedulable 可正常调度
	WindowCostSchedulable WindowCostSchedulability = iota
	// WindowCostStickyOnly 仅允许粘性会话
	WindowCostStickyOnly
	// WindowCostNotSchedulable 完全不可调度
	WindowCostNotSchedulable
)

// IsAnthropicOAuthOrSetupToken 判断是否为 Anthropic OAuth 或 SetupToken 类型账号
// 仅这两类账号支持 5h 窗口额度控制和会话数量控制
func (a *Account) IsAnthropicOAuthOrSetupToken() bool {
	return a.Platform == PlatformAnthropic && (a.Type == AccountTypeOAuth || a.Type == AccountTypeSetupToken)
}

const (
	ClaudeOAuthModeCarpool                            = "carpool"
	ClaudeOAuthModeShared                             = "shared"
	ClaudeOAuthModePinned                             = "pinned"
	ClaudeOAuthModeSingleDevice                       = "single_device"
	DefaultClaudeOAuthCarpoolDeviceLimit              = 5
	DefaultClaudeOAuthSingleDeviceAdmissionTarget     = 16
	DefaultClaudeOAuthSharedBucketCount               = 5
	DefaultClaudeOAuthTokenDisableBeforeExpiryMinutes = 3
	maxClaudeOAuthSharedBucketCount                   = 32
	maxClaudeOAuthCarpoolDeviceLimit                  = 32
)

// GetClaudeOAuthMode returns the Claude OAuth traffic mode for Anthropic OAuth/SetupToken accounts.
// Defaults to carpool when unset or invalid.
func (a *Account) GetClaudeOAuthMode() string {
	if !a.IsAnthropicOAuthOrSetupToken() {
		return ""
	}
	switch strings.TrimSpace(strings.ToLower(a.getExtraString("claude_oauth_mode"))) {
	case ClaudeOAuthModeShared:
		return ClaudeOAuthModeShared
	case ClaudeOAuthModePinned:
		return ClaudeOAuthModePinned
	case ClaudeOAuthModeSingleDevice:
		return ClaudeOAuthModeSingleDevice
	default:
		return ClaudeOAuthModeCarpool
	}
}

// IsClaudeOAuthTokenRefreshDisabled 返回 Claude OAuth 账号是否禁用 token 自动刷新。
// single_device 模式默认禁用；显式配置 false 时可覆盖默认值。
func (a *Account) IsClaudeOAuthTokenRefreshDisabled() bool {
	if a == nil || !a.IsAnthropicOAuthOrSetupToken() {
		return false
	}
	if a.Extra != nil {
		if raw, ok := a.Extra["claude_oauth_disable_token_refresh"]; ok {
			if enabled, ok := raw.(bool); ok {
				return enabled
			}
		}
	}
	return a.GetClaudeOAuthMode() == ClaudeOAuthModeSingleDevice
}

// GetClaudeOAuthTokenDisableBeforeExpiryDuration 返回 token 临近过期时禁止调度的阈值。
// single_device 模式默认 3 分钟；<=0 视为关闭此保护。
func (a *Account) GetClaudeOAuthTokenDisableBeforeExpiryDuration() time.Duration {
	if a == nil || !a.IsAnthropicOAuthOrSetupToken() {
		return 0
	}
	if a.Extra != nil {
		if raw, ok := a.Extra["claude_oauth_token_disable_before_expiry_minutes"]; ok && raw != nil {
			minutes := parseExtraInt(raw)
			if minutes <= 0 {
				return 0
			}
			return time.Duration(minutes) * time.Minute
		}
	}
	if a.GetClaudeOAuthMode() == ClaudeOAuthModeSingleDevice {
		return time.Duration(DefaultClaudeOAuthTokenDisableBeforeExpiryMinutes) * time.Minute
	}
	return 0
}

// IsClaudeOAuthTokenSchedulingDisabled 返回 Claude OAuth 账号是否因 token 临近过期而禁止调度。
// 仅当“禁用自动刷新”开启时生效。
func (a *Account) IsClaudeOAuthTokenSchedulingDisabled(now time.Time) bool {
	if a == nil || !a.IsAnthropicOAuthOrSetupToken() {
		return false
	}
	if !a.IsClaudeOAuthTokenRefreshDisabled() {
		return false
	}
	threshold := a.GetClaudeOAuthTokenDisableBeforeExpiryDuration()
	if threshold <= 0 {
		return false
	}
	expiresAt := a.GetCredentialAsTime("expires_at")
	if expiresAt == nil {
		return false
	}
	return !now.Add(threshold).Before(*expiresAt)
}

// GetClaudeOAuth5hRateLimitThresholdPercent 返回 Claude OAuth/SetupToken 账号 5h 用量临时限流阈值（百分比）。
// <=0 视为关闭。触发后账号只会被标记到 5h reset 时间，不会被永久禁用。
func (a *Account) GetClaudeOAuth5hRateLimitThresholdPercent() float64 {
	if a == nil || !a.IsAnthropicOAuthOrSetupToken() {
		return 0
	}
	if a.Extra == nil {
		return 0
	}
	raw, ok := a.Extra["claude_oauth_5h_rate_limit_threshold_percent"]
	if !ok || raw == nil {
		return 0
	}
	return parseExtraFloat64(raw)
}

// ShouldRateLimitForClaudeOAuth5hUsage 返回当前 5h utilization 是否达到临时限流阈值。
func (a *Account) ShouldRateLimitForClaudeOAuth5hUsage(utilizationPercent float64) bool {
	threshold := a.GetClaudeOAuth5hRateLimitThresholdPercent()
	if threshold <= 0 {
		return false
	}
	return utilizationPercent >= threshold
}

const (
	// ClaudeOAuth5hNewSessionGuardEnabledKey controls whether an Anthropic
	// OAuth/SetupToken account stops accepting new sessions above its 5h threshold.
	ClaudeOAuth5hNewSessionGuardEnabledKey = "claude_oauth_5h_new_session_guard_enabled"
	// ClaudeOAuth5hNewSessionGuardThresholdPercentKey configures the per-account
	// 5h utilization threshold (%) for rejecting new sessions (range [1, 100]).
	ClaudeOAuth5hNewSessionGuardThresholdPercentKey = "claude_oauth_5h_new_session_guard_threshold_percent"
	// DefaultClaudeOAuth5hNewSessionGuardThresholdPercent is the default threshold
	// applied when unset, nil, or out of range.
	DefaultClaudeOAuth5hNewSessionGuardThresholdPercent = 80.0
)

// IsClaudeOAuth5hNewSessionGuardEnabled 返回 Claude OAuth/SetupToken 账号是否开启
// 「5h 用量超阈值禁止分配新会话」保护。非 Anthropic OAuth/SetupToken 返回 false；
// 缺省、nil 或非 bool 值默认返回 true。
func (a *Account) IsClaudeOAuth5hNewSessionGuardEnabled() bool {
	if a == nil || !a.IsAnthropicOAuthOrSetupToken() {
		return false
	}
	if a.Extra != nil {
		if raw, ok := a.Extra[ClaudeOAuth5hNewSessionGuardEnabledKey]; ok && raw != nil {
			if enabled, ok := raw.(bool); ok {
				return enabled
			}
		}
	}
	return true
}

// GetClaudeOAuth5hNewSessionGuardThresholdPercent 返回 Claude OAuth/SetupToken 账号
// 5h 新会话准入保护阈值（百分比）。非 Anthropic OAuth/SetupToken 返回 0；
// 缺省、nil、非法或超出 [1, 100] 返回默认 80。
func (a *Account) GetClaudeOAuth5hNewSessionGuardThresholdPercent() float64 {
	if a == nil || !a.IsAnthropicOAuthOrSetupToken() {
		return 0
	}
	if a.Extra != nil {
		if raw, ok := a.Extra[ClaudeOAuth5hNewSessionGuardThresholdPercentKey]; ok && raw != nil {
			if v, ok := extraNumber(a.Extra, ClaudeOAuth5hNewSessionGuardThresholdPercentKey); ok &&
				!math.IsNaN(v) && !math.IsInf(v, 0) && v >= 1 && v <= 100 {
				return v
			}
		}
	}
	return DefaultClaudeOAuth5hNewSessionGuardThresholdPercent
}

// ClaudeOAuth5hNewSessionGuardPolicy 返回该账号生效的 5h 新会话准入保护策略。
func (a *Account) ClaudeOAuth5hNewSessionGuardPolicy() NewSessionQuotaGuardPolicy {
	return NewSessionQuotaGuardPolicy{
		Enabled:          a.IsClaudeOAuth5hNewSessionGuardEnabled(),
		ThresholdPercent: a.GetClaudeOAuth5hNewSessionGuardThresholdPercent(),
	}
}

// GetClaudeOAuthQuotaDisableThresholdPercent 返回旧版 Claude OAuth single_device 自动禁用阈值（百分比）。
// 该保护已废弃，默认关闭；保留解析函数仅兼容历史 extra 字段。
func (a *Account) GetClaudeOAuthQuotaDisableThresholdPercent() float64 {
	if a == nil || !a.IsAnthropicOAuthOrSetupToken() {
		return 0
	}
	if a.Extra != nil {
		if raw, ok := a.Extra["claude_oauth_quota_disable_threshold_percent"]; ok && raw != nil {
			return parseExtraFloat64(raw)
		}
	}
	return 0
}

func normalizeUtilizationPercent(raw any) float64 {
	value := parseExtraFloat64(raw)
	switch {
	case value <= 0:
		return 0
	case value <= 1:
		return value * 100
	default:
		return value
	}
}

func (a *Account) getClaudeOAuthUsageUtilizationPercent(key string) float64 {
	if a == nil || a.Extra == nil {
		return 0
	}
	raw, ok := a.Extra[key]
	if !ok || raw == nil {
		return 0
	}
	return normalizeUtilizationPercent(raw)
}

// GetClaudeOAuthObservedMaxUtilizationPercent 返回当前已缓存的最大额度使用率（百分比）。
func (a *Account) GetClaudeOAuthObservedMaxUtilizationPercent() float64 {
	if a == nil || !a.IsAnthropicOAuthOrSetupToken() {
		return 0
	}
	maxUtil := a.getClaudeOAuthUsageUtilizationPercent("session_window_utilization")
	if v := a.getClaudeOAuthUsageUtilizationPercent("passive_usage_7d_utilization"); v > maxUtil {
		maxUtil = v
	}
	if v := a.getClaudeOAuthUsageUtilizationPercent("passive_usage_7d_sonnet_utilization"); v > maxUtil {
		maxUtil = v
	}
	return maxUtil
}

// ShouldAutoDisableForClaudeOAuthQuota 返回是否应因额度达到阈值而自动禁用账号。
func (a *Account) ShouldAutoDisableForClaudeOAuthQuota() bool {
	threshold := a.GetClaudeOAuthQuotaDisableThresholdPercent()
	if threshold <= 0 {
		return false
	}
	return a.GetClaudeOAuthObservedMaxUtilizationPercent() >= threshold
}

// GetClaudeOAuthCarpoolDeviceLimit returns the configured carpool device limit for Anthropic OAuth accounts.
func (a *Account) GetClaudeOAuthCarpoolDeviceLimit() int {
	if !a.IsAnthropicOAuthOrSetupToken() {
		return 0
	}
	limit := a.getExtraInt("claude_oauth_carpool_device_limit")
	if limit <= 0 {
		limit = DefaultClaudeOAuthCarpoolDeviceLimit
	}
	if limit > maxClaudeOAuthCarpoolDeviceLimit {
		return maxClaudeOAuthCarpoolDeviceLimit
	}
	return limit
}

// IsClaudeOAuthCarpoolUnlimitedDevices reports whether the local carpool
// device admission limit is disabled for this account. The explicit boolean
// keeps an absent or malformed value backward-compatible with the existing
// bounded behavior.
func (a *Account) IsClaudeOAuthCarpoolUnlimitedDevices() bool {
	if a == nil || !a.IsAnthropicOAuthOrSetupToken() || a.GetClaudeOAuthMode() != ClaudeOAuthModeCarpool || a.Extra == nil {
		return false
	}
	enabled, ok := a.Extra["claude_oauth_carpool_unlimited_devices"].(bool)
	return ok && enabled
}

// IsClaudeOAuthCarpoolGroupDeviceIDsEnabled reports whether the carpool
// account sends upstream one device id per platform group instead of one
// per real device. Effective only in carpool mode with a finite device
// limit (the platform state lives in the bounded device registry); absent
// or malformed = off.
func (a *Account) IsClaudeOAuthCarpoolGroupDeviceIDsEnabled() bool {
	if a == nil || !a.IsAnthropicOAuthOrSetupToken() || a.GetClaudeOAuthMode() != ClaudeOAuthModeCarpool || a.IsClaudeOAuthCarpoolUnlimitedDevices() || a.Extra == nil {
		return false
	}
	enabled, ok := a.Extra[ClaudeOAuthCarpoolGroupDeviceIDsKey].(bool)
	return ok && enabled
}

// IsClaudeOAuthCarpoolAutoExpandEnabled uses the legacy wire flag for periodic
// admission budgets. It no longer enables capacity expansion.
func (a *Account) IsClaudeOAuthCarpoolAutoExpandEnabled() bool {
	if a == nil || !a.IsAnthropicOAuthOrSetupToken() || a.GetClaudeOAuthMode() != ClaudeOAuthModeCarpool || a.IsClaudeOAuthCarpoolUnlimitedDevices() || a.Extra == nil {
		return false
	}
	enabled, ok := a.Extra["claude_oauth_carpool_auto_expand_enabled"].(bool)
	return ok && enabled
}

// GetClaudeOAuthSharedBucketCount returns the configured shared bucket count for Anthropic OAuth accounts.
func (a *Account) GetClaudeOAuthSharedBucketCount() int {
	if !a.IsAnthropicOAuthOrSetupToken() {
		return 0
	}
	limit := a.getExtraInt("claude_oauth_shared_bucket_count")
	if limit <= 0 {
		limit = DefaultClaudeOAuthSharedBucketCount
	}
	if limit > maxClaudeOAuthSharedBucketCount {
		return maxClaudeOAuthSharedBucketCount
	}
	return limit
}

func (a *Account) GetClaudeOAuthFixedDeviceID() string {
	if !a.IsAnthropicOAuthOrSetupToken() {
		return ""
	}
	return strings.TrimSpace(a.getExtraString("claude_oauth_fixed_device_id"))
}

func (a *Account) GetClaudeOAuthFixedHeadersText() string {
	if !a.IsAnthropicOAuthOrSetupToken() {
		return ""
	}
	return strings.TrimSpace(a.getExtraString("claude_oauth_fixed_headers_text"))
}

// GetClaudeOAuthFixedHeadersTextForEdit also returns text parked while the
// switch is off. Only the active key is read by the upstream request path.
func (a *Account) GetClaudeOAuthFixedHeadersTextForEdit() string {
	if a == nil || !a.IsAnthropicOAuthOrSetupToken() {
		return ""
	}
	if text := a.GetClaudeOAuthFixedHeadersText(); text != "" {
		return text
	}
	return strings.TrimSpace(a.getExtraString("claude_oauth_fixed_headers_saved_text"))
}

// IsClaudeOAuthFixedHeadersEnabled gates administrator supplied outbound headers.
// The migration explicitly enables legacy accounts with configured headers.
// Missing or malformed flags are disabled for newly created accounts.
func (a *Account) IsClaudeOAuthFixedHeadersEnabled() bool {
	if a == nil || a.GetClaudeOAuthMode() != ClaudeOAuthModeSingleDevice || a.Extra == nil {
		return false
	}
	if enabled, ok := a.Extra["claude_oauth_fixed_headers_enabled"].(bool); ok {
		return enabled
	}
	return false
}

// Single-device admission counts incoming device IDs, independent of UA slots
// and the fixed upstream device identity. Existing accounts remain unbounded.
func (a *Account) IsClaudeOAuthSingleDeviceAdmissionEnabled() bool {
	if a == nil || a.GetClaudeOAuthMode() != ClaudeOAuthModeSingleDevice || a.Extra == nil {
		return false
	}
	enabled, ok := a.Extra["claude_oauth_single_device_admission_enabled"].(bool)
	return ok && enabled
}

func (a *Account) GetClaudeOAuthSingleDeviceAdmissionLimit() int {
	if a == nil || !a.IsAnthropicOAuthOrSetupToken() {
		return 0
	}
	limit := a.getExtraInt("claude_oauth_single_device_admission_limit")
	if limit <= 0 {
		limit = DefaultClaudeOAuthCarpoolDeviceLimit
	}
	return min(limit, maxClaudeOAuthCarpoolDeviceLimit)
}

func (a *Account) GetClaudeOAuthSingleDeviceAdmissionTarget() int {
	if a == nil || !a.IsAnthropicOAuthOrSetupToken() {
		return 0
	}
	target := a.getExtraInt("claude_oauth_single_device_admission_target")
	if target <= 0 {
		target = DefaultClaudeOAuthSingleDeviceAdmissionTarget
	}
	return min(target, maxClaudeOAuthCarpoolDeviceLimit)
}

func (a *Account) IsClaudeOAuthSingleDeviceAdmissionAutoExpandEnabled() bool {
	if !a.IsClaudeOAuthSingleDeviceAdmissionEnabled() {
		return false
	}
	enabled, ok := a.Extra["claude_oauth_single_device_admission_auto_expand_enabled"].(bool)
	return ok && enabled
}

func (a *Account) GetClaudeOAuthSingleDeviceAdmissionLastMaintenanceDay() string {
	if a == nil {
		return ""
	}
	return strings.TrimSpace(a.getExtraString("claude_oauth_single_device_admission_last_maintenance_day"))
}

// IsTLSFingerprintEnabled 检查是否启用 TLS 指纹伪装
// 仅适用于 Anthropic OAuth/SetupToken 类型账号
// 启用后将模拟 Claude Code (Bun/BoringSSL) 客户端的 TLS 握手特征
// OAuth 账号默认启用，除非显式设置 enable_tls_fingerprint: false
func (a *Account) IsTLSFingerprintEnabled() bool {
	// 仅支持 Anthropic OAuth/SetupToken 账号
	if !a.IsAnthropicOAuthOrSetupToken() {
		return false
	}
	if a.Extra != nil {
		if v, ok := a.Extra["enable_tls_fingerprint"]; ok {
			if enabled, ok := v.(bool); ok {
				return enabled
			}
		}
	}
	// OAuth 账号默认启用 TLS 指纹
	return true
}

// IsCodexTLSFingerprintEnabled reports whether this OpenAI OAuth account opted
// in to Codex TLS fingerprint simulation. Unlike Anthropic accounts the
// default is OFF: only an explicit extra.enable_tls_fingerprint=true enables
// it. API-key and Codex native-relay accounts never use it.
func (a *Account) IsCodexTLSFingerprintEnabled() bool {
	if a == nil || !a.IsOpenAIOAuth() || a.IsOpenAICodexNativeRelay() || a.Extra == nil {
		return false
	}
	enabled, ok := a.Extra["enable_tls_fingerprint"].(bool)
	return ok && enabled
}

// GetUserMsgQueueMode 获取用户消息队列模式
// "serialize" = 串行队列, "throttle" = 软性限速, "" = 未设置（使用全局配置）
func (a *Account) GetUserMsgQueueMode() string {
	if a.Extra == nil {
		return ""
	}
	// 优先读取新字段 user_msg_queue_mode（白名单校验，非法值视为未设置）
	if mode, ok := a.Extra["user_msg_queue_mode"].(string); ok && mode != "" {
		if mode == config.UMQModeSerialize || mode == config.UMQModeThrottle {
			return mode
		}
		return "" // 非法值 fallback 到全局配置
	}
	// 向后兼容: user_msg_queue_enabled: true → "serialize"
	if enabled, ok := a.Extra["user_msg_queue_enabled"].(bool); ok && enabled {
		return config.UMQModeSerialize
	}
	return ""
}

// IsSessionIDMaskingEnabled 检查是否启用会话ID伪装
// 仅适用于 Anthropic OAuth/SetupToken 类型账号
// 启用后将在一段时间内（15分钟）固定 metadata.user_id 中的 session ID，
// 使上游认为请求来自同一个会话
func (a *Account) IsSessionIDMaskingEnabled() bool {
	if !a.IsAnthropicOAuthOrSetupToken() {
		return false
	}
	if a.Extra == nil {
		return false
	}
	if v, ok := a.Extra["session_id_masking_enabled"]; ok {
		if enabled, ok := v.(bool); ok {
			return enabled
		}
	}
	return false
}

// IsCacheTTLOverrideEnabled 检查是否启用缓存 TTL 强制替换
// 仅适用于 Anthropic OAuth/SetupToken 类型账号
// 启用后将所有 cache creation tokens 归入指定的 TTL 类型（5m 或 1h）
func (a *Account) IsCacheTTLOverrideEnabled() bool {
	if !a.IsAnthropicOAuthOrSetupToken() {
		return false
	}
	if a.Extra == nil {
		return false
	}
	if v, ok := a.Extra["cache_ttl_override_enabled"]; ok {
		if enabled, ok := v.(bool); ok {
			return enabled
		}
	}
	return false
}

// GetCacheTTLOverrideTarget 获取缓存 TTL 强制替换的目标类型
// 返回 "5m" 或 "1h"，默认 "5m"
func (a *Account) GetCacheTTLOverrideTarget() string {
	if a.Extra == nil {
		return "5m"
	}
	if v, ok := a.Extra["cache_ttl_override_target"]; ok {
		if target, ok := v.(string); ok && (target == "5m" || target == "1h") {
			return target
		}
	}
	return "5m"
}

// GetQuotaLimit 获取 API Key 账号的配额限制（美元）
// 返回 0 表示未启用
func (a *Account) GetQuotaLimit() float64 {
	return a.getExtraFloat64("quota_limit")
}

// GetQuotaUsed 获取 API Key 账号的已用配额（美元）
func (a *Account) GetQuotaUsed() float64 {
	return a.getExtraFloat64("quota_used")
}

// GetQuotaDailyLimit 获取日额度限制（美元），0 表示未启用
func (a *Account) GetQuotaDailyLimit() float64 {
	return a.getExtraFloat64("quota_daily_limit")
}

// GetQuotaDailyUsed 获取当日已用额度（美元）
func (a *Account) GetQuotaDailyUsed() float64 {
	return a.getExtraFloat64("quota_daily_used")
}

// GetQuotaWeeklyLimit 获取周额度限制（美元），0 表示未启用
func (a *Account) GetQuotaWeeklyLimit() float64 {
	return a.getExtraFloat64("quota_weekly_limit")
}

// GetQuotaWeeklyUsed 获取本周已用额度（美元）
func (a *Account) GetQuotaWeeklyUsed() float64 {
	return a.getExtraFloat64("quota_weekly_used")
}

// getExtraFloat64 从 Extra 中读取指定 key 的 float64 值
func (a *Account) getExtraFloat64(key string) float64 {
	if a.Extra == nil {
		return 0
	}
	if v, ok := a.Extra[key]; ok {
		return parseExtraFloat64(v)
	}
	return 0
}

// getExtraTime 从 Extra 中读取 RFC3339 时间戳
func (a *Account) getExtraTime(key string) time.Time {
	if a.Extra == nil {
		return time.Time{}
	}
	if v, ok := a.Extra[key]; ok {
		if s, ok := v.(string); ok {
			if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
				return t
			}
			if t, err := time.Parse(time.RFC3339, s); err == nil {
				return t
			}
		}
	}
	return time.Time{}
}

// getExtraString 从 Extra 中读取指定 key 的字符串值
func (a *Account) getExtraString(key string) string {
	if a.Extra == nil {
		return ""
	}
	if v, ok := a.Extra[key]; ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

// getExtraInt 从 Extra 中读取指定 key 的 int 值
func (a *Account) getExtraInt(key string) int {
	if a.Extra == nil {
		return 0
	}
	if v, ok := a.Extra[key]; ok {
		return int(parseExtraFloat64(v))
	}
	return 0
}

// GetQuotaDailyResetMode 获取日额度重置模式："rolling"（默认）或 "fixed"
func (a *Account) GetQuotaDailyResetMode() string {
	if m := a.getExtraString("quota_daily_reset_mode"); m == "fixed" {
		return "fixed"
	}
	return "rolling"
}

// GetQuotaDailyResetHour 获取固定重置的小时（0-23），默认 0
func (a *Account) GetQuotaDailyResetHour() int {
	return a.getExtraInt("quota_daily_reset_hour")
}

// GetQuotaWeeklyResetMode 获取周额度重置模式："rolling"（默认）或 "fixed"
func (a *Account) GetQuotaWeeklyResetMode() string {
	if m := a.getExtraString("quota_weekly_reset_mode"); m == "fixed" {
		return "fixed"
	}
	return "rolling"
}

// GetQuotaWeeklyResetDay 获取固定重置的星期几（0=周日, 1=周一, ..., 6=周六），默认 1（周一）
func (a *Account) GetQuotaWeeklyResetDay() int {
	if a.Extra == nil {
		return 1
	}
	if _, ok := a.Extra["quota_weekly_reset_day"]; !ok {
		return 1
	}
	return a.getExtraInt("quota_weekly_reset_day")
}

// GetQuotaWeeklyResetHour 获取周配额固定重置的小时（0-23），默认 0
func (a *Account) GetQuotaWeeklyResetHour() int {
	return a.getExtraInt("quota_weekly_reset_hour")
}

// GetQuotaResetTimezone 获取固定重置的时区名（IANA），默认 "UTC"
func (a *Account) GetQuotaResetTimezone() string {
	if tz := a.getExtraString("quota_reset_timezone"); tz != "" {
		return tz
	}
	return "UTC"
}

// nextFixedDailyReset 计算在 after 之后的下一个每日固定重置时间点
func nextFixedDailyReset(hour int, tz *time.Location, after time.Time) time.Time {
	t := after.In(tz)
	today := time.Date(t.Year(), t.Month(), t.Day(), hour, 0, 0, 0, tz)
	if !after.Before(today) {
		return today.AddDate(0, 0, 1)
	}
	return today
}

// lastFixedDailyReset 计算 now 之前最近一次的每日固定重置时间点
func lastFixedDailyReset(hour int, tz *time.Location, now time.Time) time.Time {
	t := now.In(tz)
	today := time.Date(t.Year(), t.Month(), t.Day(), hour, 0, 0, 0, tz)
	if now.Before(today) {
		return today.AddDate(0, 0, -1)
	}
	return today
}

// nextFixedWeeklyReset 计算在 after 之后的下一个每周固定重置时间点
// day: 0=Sunday, 1=Monday, ..., 6=Saturday
func nextFixedWeeklyReset(day, hour int, tz *time.Location, after time.Time) time.Time {
	t := after.In(tz)
	todayReset := time.Date(t.Year(), t.Month(), t.Day(), hour, 0, 0, 0, tz)
	currentDay := int(todayReset.Weekday())

	daysForward := (day - currentDay + 7) % 7
	if daysForward == 0 && !after.Before(todayReset) {
		daysForward = 7
	}
	return todayReset.AddDate(0, 0, daysForward)
}

// lastFixedWeeklyReset 计算 now 之前最近一次的每周固定重置时间点
func lastFixedWeeklyReset(day, hour int, tz *time.Location, now time.Time) time.Time {
	t := now.In(tz)
	todayReset := time.Date(t.Year(), t.Month(), t.Day(), hour, 0, 0, 0, tz)
	currentDay := int(todayReset.Weekday())

	daysBack := (currentDay - day + 7) % 7
	if daysBack == 0 && now.Before(todayReset) {
		daysBack = 7
	}
	return todayReset.AddDate(0, 0, -daysBack)
}

// isFixedDailyPeriodExpired 检查日配额是否在固定时间模式下已过期
func (a *Account) isFixedDailyPeriodExpired(periodStart time.Time) bool {
	if periodStart.IsZero() {
		return true
	}
	tz, err := time.LoadLocation(a.GetQuotaResetTimezone())
	if err != nil {
		tz = time.UTC
	}
	lastReset := lastFixedDailyReset(a.GetQuotaDailyResetHour(), tz, time.Now())
	return periodStart.Before(lastReset)
}

// isFixedWeeklyPeriodExpired 检查周配额是否在固定时间模式下已过期
func (a *Account) isFixedWeeklyPeriodExpired(periodStart time.Time) bool {
	if periodStart.IsZero() {
		return true
	}
	tz, err := time.LoadLocation(a.GetQuotaResetTimezone())
	if err != nil {
		tz = time.UTC
	}
	lastReset := lastFixedWeeklyReset(a.GetQuotaWeeklyResetDay(), a.GetQuotaWeeklyResetHour(), tz, time.Now())
	return periodStart.Before(lastReset)
}

// ComputeQuotaResetAt 根据当前配置计算并填充 extra 中的 quota_daily_reset_at / quota_weekly_reset_at
// 在保存账号配置时调用
func ComputeQuotaResetAt(extra map[string]any) {
	now := time.Now()
	tzName, _ := extra["quota_reset_timezone"].(string)
	if tzName == "" {
		tzName = "UTC"
	}
	tz, err := time.LoadLocation(tzName)
	if err != nil {
		tz = time.UTC
	}

	// 日配额固定重置时间
	if mode, _ := extra["quota_daily_reset_mode"].(string); mode == "fixed" {
		hour := int(parseExtraFloat64(extra["quota_daily_reset_hour"]))
		if hour < 0 || hour > 23 {
			hour = 0
		}
		resetAt := nextFixedDailyReset(hour, tz, now)
		extra["quota_daily_reset_at"] = resetAt.UTC().Format(time.RFC3339)
	} else {
		delete(extra, "quota_daily_reset_at")
	}

	// 周配额固定重置时间
	if mode, _ := extra["quota_weekly_reset_mode"].(string); mode == "fixed" {
		day := 1 // 默认周一
		if d, ok := extra["quota_weekly_reset_day"]; ok {
			day = int(parseExtraFloat64(d))
		}
		if day < 0 || day > 6 {
			day = 1
		}
		hour := int(parseExtraFloat64(extra["quota_weekly_reset_hour"]))
		if hour < 0 || hour > 23 {
			hour = 0
		}
		resetAt := nextFixedWeeklyReset(day, hour, tz, now)
		extra["quota_weekly_reset_at"] = resetAt.UTC().Format(time.RFC3339)
	} else {
		delete(extra, "quota_weekly_reset_at")
	}
}

// ValidateQuotaResetConfig 校验配额固定重置时间配置的合法性
func ValidateQuotaResetConfig(extra map[string]any) error {
	if extra == nil {
		return nil
	}
	// 校验时区
	if tz, ok := extra["quota_reset_timezone"].(string); ok && tz != "" {
		if _, err := time.LoadLocation(tz); err != nil {
			return errors.New("invalid quota_reset_timezone: must be a valid IANA timezone name")
		}
	}
	// 日配额重置模式
	if mode, ok := extra["quota_daily_reset_mode"].(string); ok {
		if mode != "rolling" && mode != "fixed" {
			return errors.New("quota_daily_reset_mode must be 'rolling' or 'fixed'")
		}
	}
	// 日配额重置小时
	if v, ok := extra["quota_daily_reset_hour"]; ok {
		hour := int(parseExtraFloat64(v))
		if hour < 0 || hour > 23 {
			return errors.New("quota_daily_reset_hour must be between 0 and 23")
		}
	}
	// 周配额重置模式
	if mode, ok := extra["quota_weekly_reset_mode"].(string); ok {
		if mode != "rolling" && mode != "fixed" {
			return errors.New("quota_weekly_reset_mode must be 'rolling' or 'fixed'")
		}
	}
	// 周配额重置星期几
	if v, ok := extra["quota_weekly_reset_day"]; ok {
		day := int(parseExtraFloat64(v))
		if day < 0 || day > 6 {
			return errors.New("quota_weekly_reset_day must be between 0 (Sunday) and 6 (Saturday)")
		}
	}
	// 周配额重置小时
	if v, ok := extra["quota_weekly_reset_hour"]; ok {
		hour := int(parseExtraFloat64(v))
		if hour < 0 || hour > 23 {
			return errors.New("quota_weekly_reset_hour must be between 0 and 23")
		}
	}
	return nil
}

// HasAnyQuotaLimit 检查是否配置了任一维度的配额限制
func (a *Account) HasAnyQuotaLimit() bool {
	return a.GetQuotaLimit() > 0 || a.GetQuotaDailyLimit() > 0 || a.GetQuotaWeeklyLimit() > 0
}

// isPeriodExpired 检查指定周期（自 periodStart 起经过 dur）是否已过期
func isPeriodExpired(periodStart time.Time, dur time.Duration) bool {
	if periodStart.IsZero() {
		return true // 从未使用过，视为过期（下次 increment 会初始化）
	}
	return time.Since(periodStart) >= dur
}

// IsDailyQuotaPeriodExpired 检查日配额周期是否已过期（用于显示层判断是否需要将 used 归零）
func (a *Account) IsDailyQuotaPeriodExpired() bool {
	start := a.getExtraTime("quota_daily_start")
	if a.GetQuotaDailyResetMode() == "fixed" {
		return a.isFixedDailyPeriodExpired(start)
	}
	return isPeriodExpired(start, 24*time.Hour)
}

// IsWeeklyQuotaPeriodExpired 检查周配额周期是否已过期（用于显示层判断是否需要将 used 归零）
func (a *Account) IsWeeklyQuotaPeriodExpired() bool {
	start := a.getExtraTime("quota_weekly_start")
	if a.GetQuotaWeeklyResetMode() == "fixed" {
		return a.isFixedWeeklyPeriodExpired(start)
	}
	return isPeriodExpired(start, 7*24*time.Hour)
}

// IsQuotaExceeded 检查 API Key 账号配额是否已超限（任一维度超限即返回 true）
func (a *Account) IsQuotaExceeded() bool {
	// 总额度
	if limit := a.GetQuotaLimit(); limit > 0 && a.GetQuotaUsed() >= limit {
		return true
	}
	// 日额度（周期过期视为未超限，下次 increment 会重置）
	if limit := a.GetQuotaDailyLimit(); limit > 0 {
		start := a.getExtraTime("quota_daily_start")
		var expired bool
		if a.GetQuotaDailyResetMode() == "fixed" {
			expired = a.isFixedDailyPeriodExpired(start)
		} else {
			expired = isPeriodExpired(start, 24*time.Hour)
		}
		if !expired && a.GetQuotaDailyUsed() >= limit {
			return true
		}
	}
	// 周额度
	if limit := a.GetQuotaWeeklyLimit(); limit > 0 {
		start := a.getExtraTime("quota_weekly_start")
		var expired bool
		if a.GetQuotaWeeklyResetMode() == "fixed" {
			expired = a.isFixedWeeklyPeriodExpired(start)
		} else {
			expired = isPeriodExpired(start, 7*24*time.Hour)
		}
		if !expired && a.GetQuotaWeeklyUsed() >= limit {
			return true
		}
	}
	return false
}

// GetWindowCostLimit 获取 5h 窗口费用阈值（美元）
// 返回 0 表示未启用
func (a *Account) GetWindowCostLimit() float64 {
	if a.Extra == nil {
		return 0
	}
	if v, ok := a.Extra["window_cost_limit"]; ok {
		return parseExtraFloat64(v)
	}
	return 0
}

// GetWindowCostStickyReserve 获取粘性会话预留额度（美元）
// 默认值为 10
func (a *Account) GetWindowCostStickyReserve() float64 {
	if a.Extra == nil {
		return 10.0
	}
	if v, ok := a.Extra["window_cost_sticky_reserve"]; ok {
		val := parseExtraFloat64(v)
		if val > 0 {
			return val
		}
	}
	return 10.0
}

// GetMaxSessions 获取最大并发会话数
// 返回 0 表示未启用（负数视为无效配置，按 0 处理）
func (a *Account) GetMaxSessions() int {
	if a == nil || a.Extra == nil {
		return 0
	}
	if v, ok := a.Extra["max_sessions"]; ok {
		val := parseExtraInt(v)
		if val > 0 {
			return val
		}
	}
	return 0
}

// GetSessionIdleTimeoutMinutes 获取会话空闲超时分钟数
// OpenAI OAuth 默认 15 分钟，Anthropic OAuth/SetupToken 及其他平台默认 5 分钟
func (a *Account) GetSessionIdleTimeoutMinutes() int {
	defaultMinutes := 5
	if a != nil && a.IsOpenAIOAuth() {
		defaultMinutes = 15
	}
	if a == nil || a.Extra == nil {
		return defaultMinutes
	}
	if v, ok := a.Extra["session_idle_timeout_minutes"]; ok {
		val := parseExtraInt(v)
		if val > 0 {
			return val
		}
	}
	return defaultMinutes
}

// GetBaseRPM 获取基础 RPM 限制
// 返回 0 表示未启用（负数视为无效配置，按 0 处理）
func (a *Account) GetBaseRPM() int {
	if a.Extra == nil {
		return 0
	}
	if v, ok := a.Extra["base_rpm"]; ok {
		val := parseExtraInt(v)
		if val > 0 {
			return val
		}
	}
	return 0
}

// GetRPMStrategy 获取 RPM 策略
// "tiered" = 三区模型（默认）, "sticky_exempt" = 粘性豁免
func (a *Account) GetRPMStrategy() string {
	if a.Extra == nil {
		return "tiered"
	}
	if v, ok := a.Extra["rpm_strategy"]; ok {
		if s, ok := v.(string); ok && s == "sticky_exempt" {
			return "sticky_exempt"
		}
	}
	return "tiered"
}

// GetRPMStickyBuffer 获取 RPM 粘性缓冲数量
// tiered 模式下的黄区大小，默认为 base_rpm 的 20%（至少 1）
func (a *Account) GetRPMStickyBuffer() int {
	if a.Extra == nil {
		return 0
	}
	if v, ok := a.Extra["rpm_sticky_buffer"]; ok {
		val := parseExtraInt(v)
		if val > 0 {
			return val
		}
	}
	base := a.GetBaseRPM()
	buffer := base / 5
	if buffer < 1 && base > 0 {
		buffer = 1
	}
	return buffer
}

// CheckRPMSchedulability 根据当前 RPM 计数检查调度状态
// 复用 WindowCostSchedulability 三态：Schedulable / StickyOnly / NotSchedulable
func (a *Account) CheckRPMSchedulability(currentRPM int) WindowCostSchedulability {
	baseRPM := a.GetBaseRPM()
	if baseRPM <= 0 {
		return WindowCostSchedulable
	}

	if currentRPM < baseRPM {
		return WindowCostSchedulable
	}

	strategy := a.GetRPMStrategy()
	if strategy == "sticky_exempt" {
		return WindowCostStickyOnly // 粘性豁免无红区
	}

	// tiered: 黄区 + 红区
	buffer := a.GetRPMStickyBuffer()
	if currentRPM < baseRPM+buffer {
		return WindowCostStickyOnly
	}
	return WindowCostNotSchedulable
}

// CheckWindowCostSchedulability 根据当前窗口费用检查调度状态
// - 费用 < 阈值: WindowCostSchedulable（可正常调度）
// - 费用 >= 阈值 且 < 阈值+预留: WindowCostStickyOnly（仅粘性会话）
// - 费用 >= 阈值+预留: WindowCostNotSchedulable（不可调度）
func (a *Account) CheckWindowCostSchedulability(currentWindowCost float64) WindowCostSchedulability {
	limit := a.GetWindowCostLimit()
	if limit <= 0 {
		return WindowCostSchedulable
	}

	if currentWindowCost < limit {
		return WindowCostSchedulable
	}

	stickyReserve := a.GetWindowCostStickyReserve()
	if currentWindowCost < limit+stickyReserve {
		return WindowCostStickyOnly
	}

	return WindowCostNotSchedulable
}

// GetCurrentWindowStartTime 获取当前有效的窗口开始时间
// 逻辑：
// 1. 如果窗口未过期（SessionWindowEnd 存在且在当前时间之后），使用记录的 SessionWindowStart
// 2. 否则（窗口过期或未设置），使用新的预测窗口开始时间（从当前整点开始）
func (a *Account) GetCurrentWindowStartTime() time.Time {
	now := time.Now()

	// 窗口未过期，使用记录的窗口开始时间
	if a.SessionWindowStart != nil && a.SessionWindowEnd != nil && now.Before(*a.SessionWindowEnd) {
		return *a.SessionWindowStart
	}

	// 窗口已过期或未设置，预测新的窗口开始时间（从当前整点开始）
	// 与 ratelimit_service.go 中 UpdateSessionWindow 的预测逻辑保持一致
	return time.Date(now.Year(), now.Month(), now.Day(), now.Hour(), 0, 0, 0, now.Location())
}

// parseExtraFloat64 从 extra 字段解析 float64 值
func parseExtraFloat64(value any) float64 {
	switch v := value.(type) {
	case float64:
		return v
	case float32:
		return float64(v)
	case int:
		return float64(v)
	case int64:
		return float64(v)
	case json.Number:
		if f, err := v.Float64(); err == nil {
			return f
		}
	case string:
		if f, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
			return f
		}
	}
	return 0
}

// parseExtraInt 从 extra 字段解析 int 值
// ParseExtraInt 从 extra 字段的 any 值解析为 int。
// 支持 int, int64, float64, json.Number, string 类型，无法解析时返回 0。
func ParseExtraInt(value any) int {
	return parseExtraInt(value)
}

func parseExtraInt(value any) int {
	switch v := value.(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	case json.Number:
		if i, err := v.Int64(); err == nil {
			return int(i)
		}
	case string:
		if i, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			return i
		}
	}
	return 0
}
