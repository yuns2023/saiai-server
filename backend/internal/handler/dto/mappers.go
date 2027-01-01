// Package dto provides data transfer objects for HTTP handlers.
package dto

import (
	"strconv"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

func UserFromServiceShallow(u *service.User) *User {
	if u == nil {
		return nil
	}
	return &User{
		ID:             u.ID,
		Email:          u.Email,
		Username:       u.Username,
		Role:           u.Role,
		Balance:        u.Balance,
		Concurrency:    u.Concurrency,
		Status:         u.Status,
		AllowedGroups:  u.AllowedGroups,
		CreatedAt:      u.CreatedAt,
		UpdatedAt:      u.UpdatedAt,
		EffectiveLevel: AccessLevelFromService(u.EffectiveAccessLevel()),
	}
}

func UserFromService(u *service.User) *User {
	if u == nil {
		return nil
	}
	out := UserFromServiceShallow(u)
	if len(u.APIKeys) > 0 {
		out.APIKeys = make([]APIKey, 0, len(u.APIKeys))
		for i := range u.APIKeys {
			k := u.APIKeys[i]
			out.APIKeys = append(out.APIKeys, *APIKeyFromService(&k))
		}
	}
	if len(u.Subscriptions) > 0 {
		out.Subscriptions = make([]UserSubscription, 0, len(u.Subscriptions))
		for i := range u.Subscriptions {
			s := u.Subscriptions[i]
			out.Subscriptions = append(out.Subscriptions, *UserSubscriptionFromService(&s))
		}
	}
	return out
}

// UserFromServiceAdmin converts a service User to DTO for admin users.
// It includes notes - user-facing endpoints must not use this.
func UserFromServiceAdmin(u *service.User) *AdminUser {
	if u == nil {
		return nil
	}
	base := UserFromService(u)
	if base == nil {
		return nil
	}
	return &AdminUser{
		User:                            *base,
		IsTrusted:                       u.IsTrusted,
		ClaudeDeviceBaseLimit:           u.ClaudeDeviceBaseCapacity(),
		InputRiskAlerts:                 u.InputRiskAlerts,
		Notes:                           u.Notes,
		PaygDiscountMultiplier:          u.PaygDiscountRate(),
		EffectivePaygDiscountMultiplier: u.PaygDiscountRate(),
		PaygDiscountOverrideEnabled:     u.PaygDiscountOverrideEnabled,
		AutoLevel:                       AccessLevelFromService(u.AutoLevel),
		ManualLevel:                     AccessLevelFromService(u.ManualLevel),
		GroupRates:                      u.GroupRates,
		InvitedByUserID:                 u.InvitedByUserID,
	}
}

func APIKeyFromService(k *service.APIKey) *APIKey {
	if k == nil {
		return nil
	}
	out := &APIKey{
		ID:                  k.ID,
		UserID:              k.UserID,
		Key:                 k.Key,
		Name:                k.Name,
		GroupID:             k.GroupID,
		MarketMaxRate:       service.MarketRateString(k.MarketMaxRate),
		ResaleRate:          service.ResaleRateString(k.ResaleRate),
		Status:              k.Status,
		IPWhitelist:         k.IPWhitelist,
		IPBlacklist:         k.IPBlacklist,
		LastUsedAt:          k.LastUsedAt,
		Quota:               k.Quota,
		QuotaUsed:           k.QuotaUsed,
		ExpiresAt:           k.ExpiresAt,
		Expired:             k.IsExpired(),
		MaxConcurrency:      k.MaxConcurrency,
		CreatedAt:           k.CreatedAt,
		UpdatedAt:           k.UpdatedAt,
		RateLimit5h:         k.RateLimit5h,
		RateLimit1d:         k.RateLimit1d,
		RateLimit7d:         k.RateLimit7d,
		SmartSwitch:         k.SmartSwitchPolicyForDisplay(),
		SmartSwitchPaygUsed: k.SmartSwitchPaygUsed,
		Usage5h:             k.EffectiveUsage5h(),
		Usage1d:             k.EffectiveUsage1d(),
		Usage7d:             k.EffectiveUsage7d(),
		Window5hStart:       k.Window5hStart,
		Window1dStart:       k.Window1dStart,
		Window7dStart:       k.Window7dStart,
		User:                UserFromServiceShallow(k.User),
		Group:               GroupFromServiceShallow(k.Group),
	}
	if k.Window5hStart != nil && !service.IsWindowExpired(k.Window5hStart, service.RateLimitWindow5h) {
		t := k.Window5hStart.Add(service.RateLimitWindow5h)
		out.Reset5hAt = &t
	}
	if k.Window1dStart != nil && !service.IsWindowExpired(k.Window1dStart, service.RateLimitWindow1d) {
		t := k.Window1dStart.Add(service.RateLimitWindow1d)
		out.Reset1dAt = &t
	}
	if k.Window7dStart != nil && !service.IsWindowExpired(k.Window7dStart, service.RateLimitWindow7d) {
		t := k.Window7dStart.Add(service.RateLimitWindow7d)
		out.Reset7dAt = &t
	}
	return out
}

func GroupFromServiceShallow(g *service.Group) *Group {
	if g == nil {
		return nil
	}
	out := groupFromServiceBase(g)
	return &out
}

func GroupFromService(g *service.Group) *Group {
	if g == nil {
		return nil
	}
	return GroupFromServiceShallow(g)
}

// GroupFromServiceAdmin converts a service Group to DTO for admin users.
// It includes internal fields like model_routing and account_count.
func GroupFromServiceAdmin(g *service.Group) *AdminGroup {
	if g == nil {
		return nil
	}
	out := &AdminGroup{
		Group:                            groupFromServiceBase(g),
		SubscriptionRevenueRate:          g.SubscriptionRevenueRate,
		MarketPlan:                       g.MarketPlan,
		InputModerationEnabled:           g.InputModerationEnabled,
		InputModerationAutoDisableUser:   g.InputModerationAutoDisableUser,
		InputModerationCategories:        g.InputModerationCategories,
		InputModerationActionMode:        g.InputModerationActionMode,
		InputModerationCooldownMinutes:   g.InputModerationCooldownMinutes,
		InputModerationDisableAfterHits:  g.InputModerationDisableAfterHits,
		InputModerationStrikeWindowHours: g.InputModerationStrikeWindowHours,
		InputModerationDedupeMinutes:     g.InputModerationDedupeMinutes,
		InputModerationPolicy:            g.InputModerationPolicy,
		InputModerationMinConfidence:     g.InputModerationMinConfidence,
		CodexClientPolicy:                g.CodexClientPolicy,
		CodexCNTimezoneGuard:             g.CodexCNTimezoneGuard,
		CodexTimezoneAction:              g.CodexTimezoneAction,
		ClientAttestationPolicy:          g.ClientAttestationPolicy,
		ClaudeDeviceLimitMode:            g.ClaudeDeviceLimitMode,
		ClaudeDeviceBaseLimit:            g.ClaudeDeviceBaseLimit,
		ClaudeEntrypointPolicy:           g.ClaudeEntrypointPolicyMode(),
		ClaudeEntrypointAllowlist:        g.EffectiveClaudeEntrypointAllowlist(),
		ModelRouting:                     g.ModelRouting,
		ModelRoutingEnabled:              g.ModelRoutingEnabled,
		BlockedModelPatterns:             g.BlockedModelPatterns,
		AccountCount:                     g.AccountCount,
		ActiveAccountCount:               g.ActiveAccountCount,
		RateLimitedAccountCount:          g.RateLimitedAccountCount,
		SortOrder:                        g.SortOrder,
	}
	// Admins edit the full configuration (the public Group carries only the
	// multiples a buyer can be charged); saving it back must not drop rules.
	out.ModelRateMultipliers = copyModelRateMultipliers(g.ModelRateMultipliers)
	if len(g.AccountGroups) > 0 {
		out.AccountGroups = make([]AccountGroup, 0, len(g.AccountGroups))
		for i := range g.AccountGroups {
			ag := g.AccountGroups[i]
			out.AccountGroups = append(out.AccountGroups, *AccountGroupFromService(&ag))
		}
	}
	return out
}

func groupFromServiceBase(g *service.Group) Group {
	return Group{
		ID:                              g.ID,
		Name:                            g.Name,
		Description:                     g.Description,
		Platform:                        g.Platform,
		RateMultiplier:                  g.RateMultiplier,
		IsExclusive:                     g.IsExclusive,
		ShowAccountQuota:                g.ShowAccountQuota,
		HostedUsageEnabled:              g.HostedUsageEnabled,
		MarketTier:                      g.MarketTier,
		MarketPricing:                   service.NormalizeMarketPricing(g.MarketPricing),
		MarketAskMin:                    service.MarketRateString(g.MarketAskMin),
		MarketAskMax:                    service.MarketRateString(g.MarketAskMax),
		MarketAskStep:                   service.MarketRateString(g.MarketAskStep),
		ModelRateMultipliers:            g.BuyerModelRateMultipliers(),
		Status:                          g.Status,
		RequiredLevelID:                 g.RequiredLevelID,
		RequiredLevel:                   AccessLevelFromService(g.RequiredLevel),
		SubscriptionType:                g.SubscriptionType,
		FiveHourLimitUSD:                g.FiveHourLimitUSD,
		DailyLimitUSD:                   g.DailyLimitUSD,
		WeeklyLimitUSD:                  g.WeeklyLimitUSD,
		MonthlyLimitUSD:                 g.MonthlyLimitUSD,
		ClaudeCodeOnly:                  g.ClaudeCodeOnly,
		AllowClaudeContext1MBeta:        g.AllowClaudeContext1MBeta,
		ClaudeOAuthRequestGateDisabled:  g.ClaudeOAuthRequestGateDisabled,
		DisableLongSessionFailover:      g.DisableLongSessionFailover,
		ClaudeEnvironmentMode:           g.EffectiveClaudeEnvironmentMode(),
		ClaudeEnvironmentRewrite:        g.EffectiveClaudeEnvironmentMode() == service.ClaudeEnvironmentModeRewrite,
		FallbackGroupID:                 g.FallbackGroupID,
		FallbackGroupIDOnInvalidRequest: g.FallbackGroupIDOnInvalidRequest,
		CreatedAt:                       g.CreatedAt,
		UpdatedAt:                       g.UpdatedAt,
	}
}

// copyModelRateMultipliers returns a copy of the group's model rates; nil or
// empty becomes {} so the JSON key is always an object.
func copyModelRateMultipliers(in map[string]float64) map[string]float64 {
	out := make(map[string]float64, len(in))
	for model, rate := range in {
		out[model] = rate
	}
	return out
}

func AccessLevelFromService(level *service.AccessLevel) *AccessLevel {
	if level == nil {
		return nil
	}
	return &AccessLevel{
		ID: level.ID, Name: level.Name, Rank: level.Rank,
		BalanceThreshold:       level.BalanceThreshold,
		PaygDiscountMultiplier: level.PaygDiscountMultiplier,
		CreatedAt:              level.CreatedAt, UpdatedAt: level.UpdatedAt,
	}
}

func AccountFromServiceShallow(a *service.Account) *Account {
	if a == nil {
		return nil
	}
	out := &Account{
		ID:                      a.ID,
		Name:                    a.Name,
		Notes:                   a.Notes,
		Platform:                a.Platform,
		Type:                    a.Type,
		Credentials:             a.Credentials,
		Extra:                   a.Extra,
		CarpoolUserIDs:          a.CarpoolUserIDs,
		CarpoolAPIKeys:          a.CarpoolAPIKeys,
		ProxyID:                 a.ProxyID,
		Concurrency:             a.Concurrency,
		LoadFactor:              a.LoadFactor,
		OwnerUserID:             copyInt64Pointer(a.OwnerUserID),
		Priority:                a.Priority,
		RateMultiplier:          a.BillingRateMultiplier(),
		PaygDiscountMultiplier:  a.PaygDiscountRate(),
		Status:                  a.Status,
		ErrorMessage:            a.ErrorMessage,
		ErrorAt:                 a.ErrorAt,
		LastUsedAt:              a.LastUsedAt,
		ExpiresAt:               timeToUnixSeconds(a.ExpiresAt),
		AutoPauseOnExpired:      a.AutoPauseOnExpired,
		CreatedAt:               a.CreatedAt,
		UpdatedAt:               a.UpdatedAt,
		Schedulable:             a.Schedulable,
		RateLimitedAt:           a.RateLimitedAt,
		RateLimitResetAt:        a.RateLimitResetAt,
		OverloadUntil:           a.OverloadUntil,
		TempUnschedulableUntil:  a.TempUnschedulableUntil,
		TempUnschedulableReason: a.TempUnschedulableReason,
		SessionWindowStart:      a.SessionWindowStart,
		SessionWindowEnd:        a.SessionWindowEnd,
		SessionWindowStatus:     a.SessionWindowStatus,
		GroupIDs:                a.GroupIDs,
	}
	out.OwnerPausedAt = a.OwnerPausedAt
	out.OwnerWithdrawRequestedAt = a.OwnerWithdrawRequestedAt
	out.SelfOnboarded = a.SelfOnboarded
	out.IdentityUnknown = service.AccountIdentityUnknown(a)
	out.ClaudePlanKind = a.ClaudePlanKind
	out.HostedPlanKind = a.HostedPlanKind
	if out.HostedPlanKind == nil && a.ClaudePlanKind != nil {
		out.HostedPlanKind = a.ClaudePlanKind
	}
	out.MarketListing = accountMarketListingFromService(a.MarketListing)

	// 会话数量控制配置（支持 Anthropic OAuth/SetupToken 与 OpenAI OAuth 账号）
	if a.SupportsSessionLimit() {
		if maxSessions := a.GetMaxSessions(); maxSessions > 0 {
			out.MaxSessions = &maxSessions
		}
		if idleTimeout := a.GetSessionIdleTimeoutMinutes(); idleTimeout > 0 {
			out.SessionIdleTimeoutMin = &idleTimeout
		}
	}

	// 提取 5h 窗口费用控制、RPM 和 Claude 专属配置（仅 Anthropic OAuth/SetupToken 账号有效）
	if a.IsAnthropicOAuthOrSetupToken() {
		if limit := a.GetWindowCostLimit(); limit > 0 {
			out.WindowCostLimit = &limit
		}
		if reserve := a.GetWindowCostStickyReserve(); reserve > 0 {
			out.WindowCostStickyReserve = &reserve
		}
		if rpm := a.GetBaseRPM(); rpm > 0 {
			out.BaseRPM = &rpm
			strategy := a.GetRPMStrategy()
			out.RPMStrategy = &strategy
			buffer := a.GetRPMStickyBuffer()
			out.RPMStickyBuffer = &buffer
		}
		// 用户消息队列模式
		if mode := a.GetUserMsgQueueMode(); mode != "" {
			out.UserMsgQueueMode = &mode
		}
		// 会话ID伪装开关
		if a.IsSessionIDMaskingEnabled() {
			enabled := true
			out.EnableSessionIDMasking = &enabled
		}
		// 缓存 TTL 强制替换
		if a.IsCacheTTLOverrideEnabled() {
			enabled := true
			out.CacheTTLOverrideEnabled = &enabled
			target := a.GetCacheTTLOverrideTarget()
			out.CacheTTLOverrideTarget = &target
		}
		mode := a.GetClaudeOAuthMode()
		out.ClaudeOAuthMode = &mode
		if threshold := a.GetClaudeOAuth5hRateLimitThresholdPercent(); threshold > 0 {
			out.ClaudeOAuth5hRateLimitPercent = &threshold
		}
		newSessionGuardPolicy := a.ClaudeOAuth5hNewSessionGuardPolicy()
		newSessionGuardEnabled := newSessionGuardPolicy.Enabled
		out.ClaudeOAuth5hNewSessionGuardEnabled = &newSessionGuardEnabled
		newSessionGuardThreshold := newSessionGuardPolicy.ThresholdPercent
		out.ClaudeOAuth5hNewSessionGuardThresholdPercent = &newSessionGuardThreshold
		if mode == service.ClaudeOAuthModeCarpool {
			carpoolLimit := a.GetClaudeOAuthCarpoolDeviceLimit()
			out.ClaudeOAuthCarpoolDeviceLimit = &carpoolLimit
			unlimitedDevices := a.IsClaudeOAuthCarpoolUnlimitedDevices()
			out.ClaudeOAuthCarpoolUnlimitedDevices = &unlimitedDevices
			autoExpand := a.IsClaudeOAuthCarpoolAutoExpandEnabled()
			out.ClaudeOAuthCarpoolAutoExpand = &autoExpand
			groupDeviceIDs := a.IsClaudeOAuthCarpoolGroupDeviceIDsEnabled()
			out.ClaudeOAuthCarpoolGroupDeviceIDs = &groupDeviceIDs
		}
		if mode == service.ClaudeOAuthModeShared {
			bucketCount := a.GetClaudeOAuthSharedBucketCount()
			out.ClaudeOAuthSharedBucketCount = &bucketCount
		}
		if mode == service.ClaudeOAuthModeSingleDevice {
			fixedHeadersEnabled := a.IsClaudeOAuthFixedHeadersEnabled()
			out.ClaudeOAuthFixedHeadersEnabled = &fixedHeadersEnabled
			admissionEnabled := a.IsClaudeOAuthSingleDeviceAdmissionEnabled()
			out.ClaudeOAuthSingleDeviceAdmissionEnabled = &admissionEnabled
			admissionLimit := a.GetClaudeOAuthSingleDeviceAdmissionLimit()
			out.ClaudeOAuthSingleDeviceAdmissionLimit = &admissionLimit
			admissionTarget := a.GetClaudeOAuthSingleDeviceAdmissionTarget()
			out.ClaudeOAuthSingleDeviceAdmissionTarget = &admissionTarget
			autoExpand := a.IsClaudeOAuthSingleDeviceAdmissionAutoExpandEnabled()
			out.ClaudeOAuthSingleDeviceAdmissionAutoExpand = &autoExpand
			if fixedDeviceID := a.GetClaudeOAuthFixedDeviceID(); fixedDeviceID != "" {
				out.ClaudeOAuthFixedDeviceID = &fixedDeviceID
			}
			if fixedHeadersText := a.GetClaudeOAuthFixedHeadersTextForEdit(); fixedHeadersText != "" {
				out.ClaudeOAuthFixedHeadersText = &fixedHeadersText
			}
		}
	}
	// TLS 指纹伪装开关：Anthropic OAuth/SetupToken 默认开启（显式 false 关闭）；
	// OpenAI OAuth 仅在显式 true 时开启（Codex 指纹）。其它类型账号不暴露该字段。
	if a.IsTLSFingerprintEnabled() || a.IsCodexTLSFingerprintEnabled() {
		enabled := true
		out.EnableTLSFingerprint = &enabled
	}
	if a.IsOpenAIOAuth() && !a.IsOpenAICodexNativeRelay() {
		if mode := a.GetOpenAICodexInstallationIDMode(); mode != service.OpenAICodexInstallationIDModePassthrough {
			out.OpenAICodexInstallationIDMode = mode
		}
		if mode := a.GetOpenAICodexUAMode(); mode != service.OpenAICodexUAModeOff {
			out.OpenAICodexUAMode = mode
			if mode == service.OpenAICodexUAModeFixed {
				out.OpenAICodexUAFixedPreset = a.GetOpenAICodexUAFixedPreset()
			}
		}
	}
	if a.SupportsClientOSRouting() {
		if mode := a.GetClientOSRoutingMode(); mode != service.ClientOSRoutingModeOff {
			out.ClientOSRoutingMode = mode
			out.ClientOSRoutingTargets = a.GetClientOSRoutingTargets()
		}
	}

	// 提取账号配额限制（apikey / bedrock 类型有效）
	if a.IsAPIKeyOrBedrock() {
		if limit := a.GetQuotaLimit(); limit > 0 {
			out.QuotaLimit = &limit
			used := a.GetQuotaUsed()
			out.QuotaUsed = &used
		}
		if limit := a.GetQuotaDailyLimit(); limit > 0 {
			out.QuotaDailyLimit = &limit
			used := a.GetQuotaDailyUsed()
			if a.IsDailyQuotaPeriodExpired() {
				used = 0
			}
			out.QuotaDailyUsed = &used
		}
		if limit := a.GetQuotaWeeklyLimit(); limit > 0 {
			out.QuotaWeeklyLimit = &limit
			used := a.GetQuotaWeeklyUsed()
			if a.IsWeeklyQuotaPeriodExpired() {
				used = 0
			}
			out.QuotaWeeklyUsed = &used
		}
		// 固定时间重置配置
		if mode := a.GetQuotaDailyResetMode(); mode == "fixed" {
			out.QuotaDailyResetMode = &mode
			hour := a.GetQuotaDailyResetHour()
			out.QuotaDailyResetHour = &hour
		}
		if mode := a.GetQuotaWeeklyResetMode(); mode == "fixed" {
			out.QuotaWeeklyResetMode = &mode
			day := a.GetQuotaWeeklyResetDay()
			out.QuotaWeeklyResetDay = &day
			hour := a.GetQuotaWeeklyResetHour()
			out.QuotaWeeklyResetHour = &hour
		}
		if a.GetQuotaDailyResetMode() == "fixed" || a.GetQuotaWeeklyResetMode() == "fixed" {
			tz := a.GetQuotaResetTimezone()
			out.QuotaResetTimezone = &tz
		}
		if a.Extra != nil {
			if v, ok := a.Extra["quota_daily_reset_at"].(string); ok && v != "" {
				out.QuotaDailyResetAt = &v
			}
			if v, ok := a.Extra["quota_weekly_reset_at"].(string); ok && v != "" {
				out.QuotaWeeklyResetAt = &v
			}
		}
	}

	return out
}

func AccountFromService(a *service.Account) *Account {
	if a == nil {
		return nil
	}
	out := AccountFromServiceShallow(a)
	out.Proxy = ProxyFromService(a.Proxy)
	if len(a.AccountGroups) > 0 {
		out.AccountGroups = make([]AccountGroup, 0, len(a.AccountGroups))
		for i := range a.AccountGroups {
			ag := a.AccountGroups[i]
			out.AccountGroups = append(out.AccountGroups, *AccountGroupFromService(&ag))
		}
	}
	if len(a.Groups) > 0 {
		out.Groups = make([]*Group, 0, len(a.Groups))
		for _, g := range a.Groups {
			out.Groups = append(out.Groups, GroupFromServiceShallow(g))
		}
	}
	return out
}

// accountMarketListingFromService projects the listed-row snapshot (the
// repository loads listed rows only) without its owner and version.
func accountMarketListingFromService(l *service.AccountMarketListing) *AccountMarketListing {
	if l == nil || l.GroupID <= 0 {
		return nil
	}
	return &AccountMarketListing{
		GroupID: l.GroupID,
		Status:  service.MarketListingStatusListed,
		AskRate: service.MarketRateString(l.AskRate),
	}
}

func timeToUnixSeconds(value *time.Time) *int64 {
	if value == nil {
		return nil
	}
	ts := value.Unix()
	return &ts
}

func AccountGroupFromService(ag *service.AccountGroup) *AccountGroup {
	if ag == nil {
		return nil
	}
	return &AccountGroup{
		AccountID: ag.AccountID,
		GroupID:   ag.GroupID,
		Priority:  ag.Priority,
		CreatedAt: ag.CreatedAt,
		Account:   AccountFromServiceShallow(ag.Account),
		Group:     GroupFromServiceShallow(ag.Group),
	}
}

func ProxyFromService(p *service.Proxy) *Proxy {
	if p == nil {
		return nil
	}
	return &Proxy{
		ID:        p.ID,
		Name:      p.Name,
		Protocol:  p.Protocol,
		Host:      p.Host,
		Port:      p.Port,
		Username:  p.Username,
		Status:    p.Status,
		CreatedAt: p.CreatedAt,
		UpdatedAt: p.UpdatedAt,
	}
}

func ProxyWithAccountCountFromService(p *service.ProxyWithAccountCount) *ProxyWithAccountCount {
	if p == nil {
		return nil
	}
	return &ProxyWithAccountCount{
		Proxy:          *ProxyFromService(&p.Proxy),
		AccountCount:   p.AccountCount,
		LatencyMs:      p.LatencyMs,
		LatencyStatus:  p.LatencyStatus,
		LatencyMessage: p.LatencyMessage,
		IPAddress:      p.IPAddress,
		Country:        p.Country,
		CountryCode:    p.CountryCode,
		Region:         p.Region,
		City:           p.City,
		QualityStatus:  p.QualityStatus,
		QualityScore:   p.QualityScore,
		QualityGrade:   p.QualityGrade,
		QualitySummary: p.QualitySummary,
		QualityChecked: p.QualityChecked,
	}
}

// ProxyFromServiceAdmin converts a service Proxy to AdminProxy DTO for admin users.
// It includes the password field - user-facing endpoints must not use this.
func ProxyFromServiceAdmin(p *service.Proxy) *AdminProxy {
	if p == nil {
		return nil
	}
	base := ProxyFromService(p)
	if base == nil {
		return nil
	}
	return &AdminProxy{
		Proxy:    *base,
		Password: p.Password,
	}
}

// ProxyWithAccountCountFromServiceAdmin converts a service ProxyWithAccountCount to AdminProxyWithAccountCount DTO.
// It includes the password field - user-facing endpoints must not use this.
func ProxyWithAccountCountFromServiceAdmin(p *service.ProxyWithAccountCount) *AdminProxyWithAccountCount {
	if p == nil {
		return nil
	}
	admin := ProxyFromServiceAdmin(&p.Proxy)
	if admin == nil {
		return nil
	}
	return &AdminProxyWithAccountCount{
		AdminProxy:     *admin,
		AccountCount:   p.AccountCount,
		LatencyMs:      p.LatencyMs,
		LatencyStatus:  p.LatencyStatus,
		LatencyMessage: p.LatencyMessage,
		IPAddress:      p.IPAddress,
		Country:        p.Country,
		CountryCode:    p.CountryCode,
		Region:         p.Region,
		City:           p.City,
		QualityStatus:  p.QualityStatus,
		QualityScore:   p.QualityScore,
		QualityGrade:   p.QualityGrade,
		QualitySummary: p.QualitySummary,
		QualityChecked: p.QualityChecked,
	}
}

func ProxyAccountSummaryFromService(a *service.ProxyAccountSummary) *ProxyAccountSummary {
	if a == nil {
		return nil
	}
	return &ProxyAccountSummary{
		ID:                     a.ID,
		Name:                   a.Name,
		Platform:               a.Platform,
		Type:                   a.Type,
		Notes:                  a.Notes,
		Status:                 a.Status,
		Schedulable:            a.Schedulable,
		ErrorMessage:           a.ErrorMessage,
		ErrorAt:                a.ErrorAt,
		RateLimitResetAt:       a.RateLimitResetAt,
		OverloadUntil:          a.OverloadUntil,
		TempUnschedulableUntil: a.TempUnschedulableUntil,
		Extra:                  a.Extra,
	}
}

func RedeemCodeFromService(rc *service.RedeemCode) *RedeemCode {
	if rc == nil {
		return nil
	}
	out := redeemCodeFromServiceBase(rc)
	return &out
}

// RedeemCodeFromServiceAdmin converts a service RedeemCode to DTO for admin users.
// It includes notes - user-facing endpoints must not use this.
func RedeemCodeFromServiceAdmin(rc *service.RedeemCode) *AdminRedeemCode {
	if rc == nil {
		return nil
	}
	return &AdminRedeemCode{
		RedeemCode:  redeemCodeFromServiceBase(rc),
		Notes:       rc.Notes,
		OwnerUserID: rc.OwnerUserID,
		BatchID:     rc.BatchID,
		OnePerUser:  rc.OnePerUser,
	}
}

func redeemCodeFromServiceBase(rc *service.RedeemCode) RedeemCode {
	out := RedeemCode{
		ID:           rc.ID,
		Code:         rc.Code,
		Type:         rc.Type,
		Value:        rc.Value,
		Status:       rc.Status,
		UsedBy:       rc.UsedBy,
		UsedAt:       rc.UsedAt,
		CreatedAt:    rc.CreatedAt,
		GroupID:      rc.GroupID,
		ValidityDays: rc.ValidityDays,
		User:         UserFromServiceShallow(rc.User),
		Group:        GroupFromServiceShallow(rc.Group),
	}

	// For admin operation records (balance/concurrency/subscription), include
	// notes so users can see why an admin changed their account
	if service.IsAdminOperationRecordType(rc.Type) && rc.Notes != "" {
		out.Notes = &rc.Notes
	}

	return out
}

// AccountSummaryFromService returns a minimal AccountSummary for usage log display.
// Only includes ID and Name - no sensitive fields like Credentials, Proxy, etc.
func AccountSummaryFromService(a *service.Account) *AccountSummary {
	if a == nil {
		return nil
	}
	return &AccountSummary{
		ID:   a.ID,
		Name: a.Name,
	}
}

func usageLogFromServiceUser(l *service.UsageLog) UsageLog {
	// 普通用户 DTO：严禁包含管理员字段（例如 account_rate_multiplier、ip_address、account、
	// account_id、upstream_model、upstream_endpoint 等上游路由信息）。
	requestType := l.EffectiveRequestType()
	stream, openAIWSMode := service.ApplyLegacyRequestFields(requestType, l.Stream, l.OpenAIWSMode)
	billingUnit, tokenUsageSource, chatTier := "", "", ""
	turnCost, imageCost := l.NativeChatChargeCosts()
	if l.IsNativeChatTurn() {
		billingUnit, tokenUsageSource = "turn", "unknown"
		effort := ""
		if l.ReasoningEffort != nil {
			effort = *l.ReasoningEffort
		}
		chatTier = service.ChatGPTBillingTier(l.Model, effort)
	}
	return UsageLog{
		ID:                            l.ID,
		UserID:                        l.UserID,
		APIKeyID:                      l.APIKeyID,
		RequestID:                     l.RequestID,
		SessionID:                     l.SessionID,
		Model:                         l.Model,
		BillingUnit:                   billingUnit,
		TokenUsageSource:              tokenUsageSource,
		ChatTier:                      chatTier,
		NativeChatTurnCostUSD:         turnCost,
		NativeChatImageCostUSD:        imageCost,
		ServiceTier:                   l.ServiceTier,
		ReasoningEffort:               l.ReasoningEffort,
		ReasoningEffortEffective:      l.ReasoningEffortEffective,
		ReasoningEffortInherited:      l.ReasoningEffortInherited,
		InboundEndpoint:               l.InboundEndpoint,
		GroupID:                       l.GroupID,
		SmartSwitch:                   l.SmartSwitch,
		SubscriptionID:                l.SubscriptionID,
		InputTokens:                   l.InputTokens,
		OutputTokens:                  l.OutputTokens,
		CacheCreationTokens:           l.CacheCreationTokens,
		CacheReadTokens:               l.CacheReadTokens,
		CacheCreation5mTokens:         l.CacheCreation5mTokens,
		CacheCreation1hTokens:         l.CacheCreation1hTokens,
		InputCost:                     l.InputCost,
		OutputCost:                    l.OutputCost,
		CacheCreationCost:             l.CacheCreationCost,
		CacheCreation5mCost:           l.CacheCreation5mCost,
		CacheCreation1hCost:           l.CacheCreation1hCost,
		CacheReadCost:                 l.CacheReadCost,
		TotalCost:                     l.TotalCost,
		ActualCost:                    l.ActualCost,
		MeteredCost:                   l.MeteredCost,
		RateMultiplier:                l.RateMultiplier,
		ModelRateMultiplier:           l.ModelRateMultiplier,
		AccountPaygDiscountMultiplier: l.AccountPaygDiscountMultiplier,
		UserPaygDiscountMultiplier:    l.UserPaygDiscountMultiplier,
		MarketPricingMode:             marketPricingModeDTO(l.MarketPricingMode),
		BillingType:                   l.BillingType,
		RequestType:                   requestType.String(),
		Stream:                        stream,
		OpenAIWSMode:                  openAIWSMode,
		DurationMs:                    l.DurationMs,
		FirstTokenMs:                  l.FirstTokenMs,
		ImageCount:                    l.ImageCount,
		ImageSize:                     l.ImageSize,
		MediaType:                     l.MediaType,
		UserAgent:                     l.UserAgent,
		CacheTTLOverridden:            l.CacheTTLOverridden,
		CreatedAt:                     l.CreatedAt,
		User:                          UserFromServiceShallow(l.User),
		APIKey:                        APIKeyFromService(l.APIKey),
		Group:                         GroupFromServiceShallow(l.Group),
		Subscription:                  UserSubscriptionFromService(l.Subscription),
		PricingSnapshot:               userPricingSnapshotFromService(l.PricingSnapshot),
	}
}

// userPricingSnapshotFromService copies the long-context evidence of a pricing
// snapshot into a fresh user DTO. A present snapshot always yields a non-nil
// result (even when empty), because the frontend treats "snapshot present"
// as proof that no inferred long-context hint applies.
func userPricingSnapshotFromService(s *service.PricingSnapshot) *UserPricingSnapshot {
	if s == nil {
		return nil
	}
	out := &UserPricingSnapshot{
		ServiceTier:                s.ServiceTier,
		PriorityBilledAsStandard:   s.PriorityBilledAsStandard,
		LongContextThreshold:       s.LongContextThreshold,
		LongContextExtraMultiplier: s.LongContextExtraMultiplier,
	}
	if s.LongContext != nil {
		lc := *s.LongContext
		out.LongContext = &lc
	}
	if e := s.Effective; e != nil {
		out.Effective = &UserLongContextPolicy{
			LongContextThreshold:            e.LongContextInputThreshold,
			LongContextInputMultiplier:      e.LongContextInputMultiplier,
			LongContextOutputMultiplier:     e.LongContextOutputMultiplier,
			LongContextCacheReadMultiplier:  e.LongContextCacheReadMultiplier,
			LongContextCacheWriteMultiplier: e.LongContextCacheCreationMultiplier,
		}
	}
	return out
}

// marketPricingModeDTO copies usage_logs.market_pricing_mode ("ask" /
// "fixed"; anything else, including NULL, is null).
func marketPricingModeDTO(mode *string) *string {
	if mode == nil || (*mode != service.MarketPricingAsk && *mode != service.MarketPricingFixed) {
		return nil
	}
	v := *mode
	return &v
}

// UsageLogFromService converts a service UsageLog to DTO for regular users.
// It excludes Account details and IP address - users should not see these.
func UsageLogFromService(l *service.UsageLog) *UsageLog {
	if l == nil {
		return nil
	}
	u := usageLogFromServiceUser(l)
	return &u
}

// UsageLogFromServiceAdmin converts a service UsageLog to DTO for admin users.
// It includes minimal Account info (ID, Name only) and IP address.
func UsageLogFromServiceAdmin(l *service.UsageLog) *AdminUsageLog {
	if l == nil {
		return nil
	}
	return &AdminUsageLog{
		UsageLog:                usageLogFromServiceUser(l),
		AccountID:               l.AccountID,
		UpstreamModel:           l.UpstreamModel,
		UpstreamEndpoint:        l.UpstreamEndpoint,
		PricingSnapshot:         l.PricingSnapshot,
		AccountRateMultiplier:   l.AccountRateMultiplier,
		IPAddress:               l.IPAddress,
		StopReason:              l.StopReason,
		RequestBodyBytes:        l.RequestBodyBytes,
		RequestDecodedBodyBytes: l.RequestDecodedBodyBytes,
		ClientAttestation:       l.ClientAttestation,
		ClientEntrypoint:        l.ClientEntrypoint,
		Account:                 AccountSummaryFromService(l.Account),
		SessionAccountCount:     l.SessionAccountCount,
		SessionAccounts:         SessionAccountSummariesFromService(l.SessionAccounts),
		FailoverEvents:          FailoverEventsFromService(l.FailoverEvents),
		ModerationEvents:        l.ModerationEvents,
		ModerationUnavailable:   l.ModerationUnavailable,
		ModerationResult:        l.ModerationResult,
	}
}

func SessionAccountSummariesFromService(accounts []service.UsageLogSessionAccount) []AccountSummary {
	if len(accounts) == 0 {
		return nil
	}
	out := make([]AccountSummary, 0, len(accounts))
	for _, account := range accounts {
		out = append(out, AccountSummary{
			ID:   account.ID,
			Name: account.Name,
		})
	}
	return out
}

func FailoverEventsFromService(events []service.UsageLogFailoverEvent) []FailoverEvent {
	if len(events) == 0 {
		return nil
	}
	out := make([]FailoverEvent, 0, len(events))
	for _, event := range events {
		out = append(out, FailoverEvent{
			SourceAccount: AccountSummary{
				ID:   event.SourceAccountID,
				Name: event.SourceAccountName,
			},
			StatusCode:  event.StatusCode,
			ErrorType:   event.ErrorType,
			ErrorSource: event.ErrorSource,
			Message:     event.Message,
			Detail:      event.Detail,
			CreatedAt:   event.CreatedAt,
		})
	}
	return out
}

func UsageCleanupTaskFromService(task *service.UsageCleanupTask) *UsageCleanupTask {
	if task == nil {
		return nil
	}
	return &UsageCleanupTask{
		ID:     task.ID,
		Status: task.Status,
		Filters: UsageCleanupFilters{
			StartTime:   task.Filters.StartTime,
			EndTime:     task.Filters.EndTime,
			UserID:      task.Filters.UserID,
			APIKeyID:    task.Filters.APIKeyID,
			AccountID:   task.Filters.AccountID,
			GroupID:     task.Filters.GroupID,
			Model:       task.Filters.Model,
			RequestType: requestTypeStringPtr(task.Filters.RequestType),
			Stream:      task.Filters.Stream,
			BillingType: task.Filters.BillingType,
		},
		CreatedBy:    task.CreatedBy,
		DeletedRows:  task.DeletedRows,
		ErrorMessage: task.ErrorMsg,
		CanceledBy:   task.CanceledBy,
		CanceledAt:   task.CanceledAt,
		StartedAt:    task.StartedAt,
		FinishedAt:   task.FinishedAt,
		CreatedAt:    task.CreatedAt,
		UpdatedAt:    task.UpdatedAt,
	}
}

func requestTypeStringPtr(requestType *int16) *string {
	if requestType == nil {
		return nil
	}
	value := service.RequestTypeFromInt16(*requestType).String()
	return &value
}

func SettingFromService(s *service.Setting) *Setting {
	if s == nil {
		return nil
	}
	return &Setting{
		ID:        s.ID,
		Key:       s.Key,
		Value:     s.Value,
		UpdatedAt: s.UpdatedAt,
	}
}

func UserSubscriptionFromService(sub *service.UserSubscription) *UserSubscription {
	if sub == nil {
		return nil
	}
	out := userSubscriptionFromServiceBase(sub)
	return &out
}

// UserSubscriptionFromServiceAdmin converts a service UserSubscription to DTO for admin users.
// It includes assignment metadata and notes.
func UserSubscriptionFromServiceAdmin(sub *service.UserSubscription) *AdminUserSubscription {
	if sub == nil {
		return nil
	}
	return &AdminUserSubscription{
		UserSubscription: userSubscriptionFromServiceBase(sub),
		AssignedBy:       sub.AssignedBy,
		AssignedAt:       sub.AssignedAt,
		Notes:            sub.Notes,
		AssignedByUser:   UserFromServiceShallow(sub.AssignedByUser),
	}
}

func userSubscriptionFromServiceBase(sub *service.UserSubscription) UserSubscription {
	return UserSubscription{
		ID:                  sub.ID,
		UserID:              sub.UserID,
		GroupID:             sub.GroupID,
		StartsAt:            sub.StartsAt,
		ExpiresAt:           sub.ExpiresAt,
		Status:              sub.Status,
		DailyWindowStart:    sub.DailyWindowStart,
		WeeklyWindowStart:   sub.WeeklyWindowStart,
		MonthlyWindowStart:  sub.MonthlyWindowStart,
		FiveHourWindowStart: sub.FiveHourWindowStart,
		DailyUsageUSD:       sub.DailyUsageUSD,
		WeeklyUsageUSD:      sub.WeeklyUsageUSD,
		MonthlyUsageUSD:     sub.MonthlyUsageUSD,
		FiveHourUsageUSD:    sub.FiveHourUsageUSD,
		CreatedAt:           sub.CreatedAt,
		UpdatedAt:           sub.UpdatedAt,
		User:                UserFromServiceShallow(sub.User),
		Group:               GroupFromServiceShallow(sub.Group),
	}
}

func BulkAssignResultFromService(r *service.BulkAssignResult) *BulkAssignResult {
	if r == nil {
		return nil
	}
	subs := make([]AdminUserSubscription, 0, len(r.Subscriptions))
	for i := range r.Subscriptions {
		subs = append(subs, *UserSubscriptionFromServiceAdmin(&r.Subscriptions[i]))
	}
	statuses := make(map[string]string, len(r.Statuses))
	for userID, status := range r.Statuses {
		statuses[strconv.FormatInt(userID, 10)] = status
	}
	return &BulkAssignResult{
		SuccessCount:  r.SuccessCount,
		CreatedCount:  r.CreatedCount,
		ReusedCount:   r.ReusedCount,
		FailedCount:   r.FailedCount,
		Subscriptions: subs,
		Errors:        r.Errors,
		Statuses:      statuses,
	}
}

func PromoCodeFromService(pc *service.PromoCode) *PromoCode {
	if pc == nil {
		return nil
	}
	return &PromoCode{
		ID:          pc.ID,
		Code:        pc.Code,
		BonusAmount: pc.BonusAmount,
		MaxUses:     pc.MaxUses,
		UsedCount:   pc.UsedCount,
		Status:      pc.Status,
		ExpiresAt:   pc.ExpiresAt,
		Notes:       pc.Notes,
		CreatedAt:   pc.CreatedAt,
		UpdatedAt:   pc.UpdatedAt,
	}
}

func PromoCodeUsageFromService(u *service.PromoCodeUsage) *PromoCodeUsage {
	if u == nil {
		return nil
	}
	return &PromoCodeUsage{
		ID:          u.ID,
		PromoCodeID: u.PromoCodeID,
		UserID:      u.UserID,
		BonusAmount: u.BonusAmount,
		UsedAt:      u.UsedAt,
		User:        UserFromServiceShallow(u.User),
	}
}

func copyInt64Pointer(v *int64) *int64 {
	if v == nil {
		return nil
	}
	out := *v
	return &out
}
