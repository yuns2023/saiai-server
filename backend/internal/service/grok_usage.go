package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/grok"
)

const (
	passiveUsageGrokQuotaKey        = "passive_usage_grok_quota"
	passiveUsageGrokSampledAtKey    = "passive_usage_grok_sampled_at"
	passiveUsageGrokTokenVersionKey = "passive_usage_grok_token_version"
	passiveUsageGrokAuthVersionKey  = "passive_usage_grok_auth_version"
)

// GrokProductUsage represents a single product slice inside a Grok billing period.
type GrokProductUsage struct {
	Product      string  `json:"product"`
	UsagePercent float64 `json:"usage_percent"`
}

// GrokQuotaInfo carries sanitized subscription billing usage for a Grok OAuth account.
type GrokQuotaInfo struct {
	PeriodType       string             `json:"period_type"`
	Utilization      float64            `json:"utilization"`
	PeriodStart      *time.Time         `json:"period_start,omitempty"`
	ResetsAt         *time.Time         `json:"resets_at,omitempty"`
	RemainingSeconds *int               `json:"remaining_seconds,omitempty"`
	ProductUsage     []GrokProductUsage `json:"product_usage,omitempty"`
	UnifiedBilling   bool               `json:"unified_billing"`
	WindowStats      *WindowStats       `json:"window_stats,omitempty"`
}

type grokUsageCache struct {
	info      *GrokQuotaInfo
	errCode   string
	timestamp time.Time
}

type grokUsageFlightResult struct {
	info       *GrokQuotaInfo
	errCode    string
	observedAt time.Time
}

// InvalidateGrokUsageCache bumps the account's epoch and removes all cached
// Grok billing/quota entries for that account.
func (c *UsageCache) InvalidateGrokUsageCache(accountID int64) {
	if c == nil {
		return
	}
	var next uint64 = 1
	if cur, ok := c.grokEpoch.Load(accountID); ok {
		if v, ok := cur.(uint64); ok {
			next = v + 1
		}
	}
	c.grokEpoch.Store(accountID, next)
	prefix := fmt.Sprintf("%d:", accountID)
	c.grokCache.Range(func(k, _ any) bool {
		if ks, ok := k.(string); ok && strings.HasPrefix(ks, prefix) {
			c.grokCache.Delete(k)
		}
		return true
	})
}

const grokMaxCacheEntries = 1024

func (c *UsageCache) storeGrokCacheEntry(accountID int64, cacheKey string, entry *grokUsageCache, now time.Time) {
	if c == nil || entry == nil {
		return
	}
	prefix := fmt.Sprintf("%d:", accountID)
	count := 0
	c.grokCache.Range(func(k, v any) bool {
		ks, ok := k.(string)
		if !ok {
			return true
		}
		if strings.HasPrefix(ks, prefix) && ks != cacheKey {
			c.grokCache.Delete(k)
			return true
		}
		count++
		return true
	})
	if count >= grokMaxCacheEntries {
		c.grokCache.Range(func(k, v any) bool {
			e, ok := v.(*grokUsageCache)
			if !ok {
				c.grokCache.Delete(k)
				return true
			}
			age := now.Sub(e.timestamp)
			if (e.errCode != "" && age >= apiErrorCacheTTL) || (e.info != nil && age >= apiCacheTTL) {
				c.grokCache.Delete(k)
			}
			return true
		})
	}
	c.grokCache.Store(cacheKey, entry)
}

func (c *UsageCache) grokAccountEpoch(accountID int64) uint64 {
	if c == nil {
		return 0
	}
	if cur, ok := c.grokEpoch.Load(accountID); ok {
		if v, ok := cur.(uint64); ok {
			return v
		}
	}
	return 0
}

// SetGrokOAuthService wires the Grok OAuth service for active billing/quota queries.
func (s *AccountUsageService) SetGrokOAuthService(svc *GrokOAuthService) {
	if s != nil {
		s.grokOAuthService = svc
	}
}

// InvalidateGrokUsageCache clears cached Grok quota entries for accountID.
func (s *AccountUsageService) InvalidateGrokUsageCache(accountID int64) {
	if s != nil && s.cache != nil {
		s.cache.InvalidateGrokUsageCache(accountID)
	}
}

func (s *AccountUsageService) getGrokUsagePassive(ctx context.Context, account *Account) (*UsageInfo, error) {
	if !domain.GrokPlatformEnabled() {
		return nil, ErrPlatformRetired
	}
	if !IsGrokAccountManageable(account.Platform, account.Type, account.Credentials) {
		return nil, ErrGrokAccountNotManageable
	}
	authVersion := account.GetCredentialAsInt64(grokAuthVersionCredentialKey)
	info, sampledAt := parsePassiveGrokQuota(account.Extra, authVersion, time.Now())
	if info == nil {
		return &UsageInfo{Source: "passive"}, nil
	}
	s.attachGrokWindowStats(ctx, account.ID, info)
	return &UsageInfo{
		Source:    "passive",
		UpdatedAt: sampledAt,
		Grok:      info,
	}, nil
}

func (s *AccountUsageService) getGrokUsage(ctx context.Context, account *Account) (*UsageInfo, error) {
	if !domain.GrokPlatformEnabled() {
		return nil, ErrPlatformRetired
	}
	if !IsGrokAccountManageable(account.Platform, account.Type, account.Credentials) {
		return nil, ErrGrokAccountNotManageable
	}
	if s.grokOAuthService == nil {
		return nil, ErrGrokAccountNotManageable
	}
	tokenVersion := account.GetCredentialAsInt64("_token_version")
	authVersion := account.GetCredentialAsInt64(grokAuthVersionCredentialKey)
	cacheKey := fmt.Sprintf("%d:%d", account.ID, tokenVersion)
	flightKey := fmt.Sprintf("grok_usage:%d:%d", account.ID, tokenVersion)

	if s.cache != nil {
		if raw, ok := s.cache.grokCache.Load(cacheKey); ok {
			if entry, ok := raw.(*grokUsageCache); ok {
				age := time.Since(entry.timestamp)
				if entry.errCode != "" && age < apiErrorCacheTTL {
					obs := entry.timestamp
					return &UsageInfo{Source: "active", UpdatedAt: &obs, Error: entry.errCode}, nil
				}
				if entry.info != nil && age < apiCacheTTL {
					obs := entry.timestamp
					cloned := cloneGrokQuotaInfo(entry.info, time.Now())
					s.attachGrokWindowStats(ctx, account.ID, cloned)
					return &UsageInfo{
						Source:    "active",
						UpdatedAt: &obs,
						Grok:      cloned,
					}, nil
				}
			}
		}
	}

	fetch := func() (any, error) {
		startEpoch := s.cache.grokAccountEpoch(account.ID)
		if s.cache != nil {
			if raw, ok := s.cache.grokCache.Load(cacheKey); ok {
				if entry, ok := raw.(*grokUsageCache); ok {
					age := time.Since(entry.timestamp)
					if entry.errCode != "" && age < apiErrorCacheTTL {
						return grokUsageFlightResult{errCode: entry.errCode, observedAt: entry.timestamp}, nil
					}
					if entry.info != nil && age < apiCacheTTL {
						return grokUsageFlightResult{info: entry.info, observedAt: entry.timestamp}, nil
					}
				}
			}
		}

		resp, err := s.grokOAuthService.RetrieveBillingForAccount(ctx, account)
		observedAt := time.Now()
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || grok.IsOAuthErrorKind(err, grok.ErrKindCanceled) {
				return nil, err
			}
			if errors.Is(err, ErrGrokAccountNotManageable) {
				return nil, err
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			errCode := "grok_quota_unavailable"
			if oauthErr, ok := grok.AsOAuthError(err); ok {
				errCode = "grok_quota_" + string(oauthErr.Kind)
			}
			slog.Warn("grok_quota.fetch_failed", "account_id", account.ID, "err_code", errCode, "error", err)
			if s.cache != nil && s.cache.grokAccountEpoch(account.ID) == startEpoch {
				s.cache.storeGrokCacheEntry(account.ID, cacheKey, &grokUsageCache{
					errCode:   errCode,
					timestamp: observedAt,
				}, observedAt)
			}
			return grokUsageFlightResult{errCode: errCode, observedAt: observedAt}, nil
		}

		info := convertGrokBillingResponse(resp)
		if s.cache == nil || s.cache.grokAccountEpoch(account.ID) == startEpoch {
			if s.cache != nil {
				s.cache.storeGrokCacheEntry(account.ID, cacheKey, &grokUsageCache{
					info:      info,
					timestamp: observedAt,
				}, observedAt)
			}
			s.persistPassiveGrokQuota(ctx, account.ID, info, observedAt, tokenVersion, authVersion)
		}
		return grokUsageFlightResult{info: info, observedAt: observedAt}, nil
	}

	var result any
	var err error
	if s.cache != nil {
		result, err, _ = s.cache.grokFlight.Do(flightKey, fetch)
	} else {
		result, err = fetch()
	}
	if err != nil {
		return nil, err
	}
	flight, ok := result.(grokUsageFlightResult)
	if !ok {
		return nil, errors.New("unexpected grok usage flight result type")
	}
	obs := flight.observedAt
	if flight.errCode != "" {
		return &UsageInfo{
			Source:    "active",
			UpdatedAt: &obs,
			Error:     flight.errCode,
		}, nil
	}
	cloned := cloneGrokQuotaInfo(flight.info, time.Now())
	s.attachGrokWindowStats(ctx, account.ID, cloned)
	return &UsageInfo{
		Source:    "active",
		UpdatedAt: &obs,
		Grok:      cloned,
	}, nil
}

func normalizeGrokPeriodType(raw string) string {
	upper := strings.ToUpper(strings.TrimSpace(raw))
	switch {
	case strings.Contains(upper, "WEEKLY"):
		return "weekly"
	case strings.Contains(upper, "MONTHLY"):
		return "monthly"
	case strings.Contains(upper, "DAILY"):
		return "daily"
	default:
		return strings.ToLower(strings.TrimSpace(raw))
	}
}

func clampGrokPercent(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

func parseGrokRFC3339(raw string) *time.Time {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		utc := t.UTC()
		return &utc
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		utc := t.UTC()
		return &utc
	}
	return nil
}

func convertGrokBillingResponse(resp *grok.BillingResponse) *GrokQuotaInfo {
	if resp == nil || resp.Config == nil {
		return &GrokQuotaInfo{}
	}
	cfg := resp.Config
	info := &GrokQuotaInfo{
		UnifiedBilling: cfg.IsUnifiedBillingUser,
	}
	if cfg.CreditUsagePercent != nil {
		info.Utilization = clampGrokPercent(*cfg.CreditUsagePercent)
	}
	if cfg.CurrentPeriod != nil {
		info.PeriodType = normalizeGrokPeriodType(cfg.CurrentPeriod.Type)
		info.PeriodStart = parseGrokRFC3339(cfg.CurrentPeriod.Start)
		info.ResetsAt = parseGrokRFC3339(cfg.CurrentPeriod.End)
	}
	if info.PeriodStart == nil {
		info.PeriodStart = parseGrokRFC3339(cfg.BillingPeriodStart)
	}
	if info.ResetsAt == nil {
		info.ResetsAt = parseGrokRFC3339(cfg.BillingPeriodEnd)
	}
	if len(cfg.ProductUsage) > 0 {
		info.ProductUsage = make([]GrokProductUsage, 0, len(cfg.ProductUsage))
		for _, item := range cfg.ProductUsage {
			prod := strings.TrimSpace(item.Product)
			if prod == "" {
				continue
			}
			info.ProductUsage = append(info.ProductUsage, GrokProductUsage{
				Product:      prod,
				UsagePercent: clampGrokPercent(item.UsagePercent),
			})
		}
	}
	return info
}

func cloneGrokQuotaInfo(src *GrokQuotaInfo, now time.Time) *GrokQuotaInfo {
	if src == nil {
		return nil
	}
	cp := &GrokQuotaInfo{
		PeriodType:     src.PeriodType,
		Utilization:    clampGrokPercent(src.Utilization),
		UnifiedBilling: src.UnifiedBilling,
	}
	if src.PeriodStart != nil {
		t := src.PeriodStart.UTC()
		cp.PeriodStart = &t
	}
	if src.ResetsAt != nil {
		rt := src.ResetsAt.UTC()
		cp.ResetsAt = &rt
		rem := int(rt.Sub(now).Seconds())
		if rem < 0 {
			rem = 0
		}
		cp.RemainingSeconds = &rem
	}
	if len(src.ProductUsage) > 0 {
		cp.ProductUsage = make([]GrokProductUsage, len(src.ProductUsage))
		copy(cp.ProductUsage, src.ProductUsage)
	}
	return cp
}

func sanitizeGrokQuotaForExtra(info *GrokQuotaInfo) (map[string]any, error) {
	if info == nil {
		return nil, nil
	}
	sanitized := GrokQuotaInfo{
		PeriodType:     info.PeriodType,
		Utilization:    clampGrokPercent(info.Utilization),
		UnifiedBilling: info.UnifiedBilling,
	}
	if info.PeriodStart != nil {
		t := info.PeriodStart.UTC()
		sanitized.PeriodStart = &t
	}
	if info.ResetsAt != nil {
		t := info.ResetsAt.UTC()
		sanitized.ResetsAt = &t
	}
	if len(info.ProductUsage) > 0 {
		sanitized.ProductUsage = make([]GrokProductUsage, 0, len(info.ProductUsage))
		for _, item := range info.ProductUsage {
			prod := strings.TrimSpace(item.Product)
			if prod == "" {
				continue
			}
			sanitized.ProductUsage = append(sanitized.ProductUsage, GrokProductUsage{
				Product:      prod,
				UsagePercent: clampGrokPercent(item.UsagePercent),
			})
		}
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

func (s *AccountUsageService) persistPassiveGrokQuota(ctx context.Context, accountID int64, info *GrokQuotaInfo, sampledAt time.Time, tokenVersion, authVersion int64) {
	if s == nil || s.accountRepo == nil || info == nil || accountID <= 0 {
		return
	}
	quotaMap, err := sanitizeGrokQuotaForExtra(info)
	if err != nil || quotaMap == nil {
		slog.Warn("grok_quota.sanitize_passive_failed", "account_id", accountID, "error", err)
		return
	}
	updates := map[string]any{
		passiveUsageGrokQuotaKey:        quotaMap,
		passiveUsageGrokSampledAtKey:    sampledAt.UTC().Format(time.RFC3339),
		passiveUsageGrokTokenVersionKey: tokenVersion,
		passiveUsageGrokAuthVersionKey:  authVersion,
	}
	if err := s.accountRepo.UpdateExtra(ctx, accountID, updates); err != nil {
		slog.Warn("grok_quota.persist_passive_failed", "account_id", accountID, "error", err)
	}
}

func parsePassiveGrokQuota(extra map[string]any, currentAuthVersion int64, now time.Time) (*GrokQuotaInfo, *time.Time) {
	if len(extra) == 0 {
		return nil, nil
	}
	if currentAuthVersion > 0 {
		rawAuthVersion, hasAuthVersion := extra[passiveUsageGrokAuthVersionKey]
		if !hasAuthVersion {
			return nil, nil
		}
		storedAuthVersion, ok := parseExtraInt64Strict(rawAuthVersion)
		if !ok || storedAuthVersion != currentAuthVersion {
			return nil, nil
		}
	}
	rawQuota, hasQuota := extra[passiveUsageGrokQuotaKey]
	if !hasQuota || rawQuota == nil {
		return nil, nil
	}
	encoded, err := json.Marshal(rawQuota)
	if err != nil {
		return nil, nil
	}
	var parsed GrokQuotaInfo
	if err := json.Unmarshal(encoded, &parsed); err != nil {
		return nil, nil
	}
	var sampledAt *time.Time
	if rawTS, ok := extra[passiveUsageGrokSampledAtKey].(string); ok {
		if t, err := time.Parse(time.RFC3339, strings.TrimSpace(rawTS)); err == nil {
			utc := t.UTC()
			sampledAt = &utc
		}
	}
	return cloneGrokQuotaInfo(&parsed, now), sampledAt
}

func (s *AccountUsageService) attachGrokWindowStats(ctx context.Context, accountID int64, info *GrokQuotaInfo) {
	if s == nil || s.usageLogRepo == nil || info == nil || info.PeriodStart == nil || accountID <= 0 {
		return
	}
	// Do not attach open-ended stats (`created_at >= PeriodStart`) to an expired
	// billing period snapshot, which would mix subsequent-period spend into old utilization.
	if info.ResetsAt != nil && !info.ResetsAt.After(time.Now()) {
		return
	}
	stats, err := s.usageLogRepo.GetAccountWindowStats(ctx, accountID, *info.PeriodStart)
	if err != nil || stats == nil {
		return
	}
	info.WindowStats = &WindowStats{
		Requests:                        stats.Requests,
		Tokens:                          stats.Tokens,
		Cost:                            stats.Cost,
		StandardCost:                    stats.StandardCost,
		UserCost:                        stats.UserCost,
		HostedRequests:                  stats.HostedRequests,
		HostedCost:                      stats.HostedCost,
		SubscriptionRevenue:             stats.SubscriptionRevenue,
		SubscriptionRevenueUnpricedCost: stats.SubscriptionRevenueUnpricedCost,
		BalanceCost:                     stats.BalanceCost,
		SubscriptionCost:                stats.SubscriptionCost,
		UnclassifiedCost:                stats.UnclassifiedCost,
	}
}
