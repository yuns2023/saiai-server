package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
)

const (
	// AntigravityControlCacheTTL is the short in-memory cache TTL for cacheable
	// Antigravity control-plane RPC 200 OK responses.
	AntigravityControlCacheTTL = 5 * time.Minute

	// AntigravityControlCacheMaxEntries bounds the in-memory control cache entry count.
	AntigravityControlCacheMaxEntries = 256

	// AntigravityControlCacheMaxTotalBytes bounds the total cached body bytes (64 MiB).
	AntigravityControlCacheMaxTotalBytes int64 = 64 << 20
)

func isCacheableAntigravityControlPath(upstreamPath string) bool {
	switch upstreamPath {
	case AntigravityUpstreamLoadCodeAssist,
		AntigravityUpstreamFetchAvailableModels,
		AntigravityUpstreamFetchAdminControls,
		AntigravityUpstreamListExperiments:
		return true
	default:
		return false
	}
}

type antigravityControlCacheKey struct {
	accountID    int64
	upstreamPath string
	bodySHA256   [sha256.Size]byte
}

func makeAntigravityControlCacheKey(accountID int64, upstreamPath string, req *AntigravityControlRequest) antigravityControlCacheKey {
	var body []byte
	if req != nil {
		body = req.DecodedBody
		if body == nil {
			body = req.RawBody
		}
	}
	return antigravityControlCacheKey{
		accountID:    accountID,
		upstreamPath: upstreamPath,
		bodySHA256:   sha256.Sum256(body),
	}
}

func (k antigravityControlCacheKey) flightKey() string {
	return strconv.FormatInt(k.accountID, 10) + "\x00" + k.upstreamPath + "\x00" + hex.EncodeToString(k.bodySHA256[:])
}

type antigravityControlCacheEntry struct {
	contentType string
	body        []byte
	expiresAt   time.Time
	seq         uint64
}

type antigravityControlCache struct {
	mu         sync.Mutex
	entries    map[antigravityControlCacheKey]antigravityControlCacheEntry
	totalBytes int64
	nextSeq    uint64
}

func (c *antigravityControlCache) get(key antigravityControlCacheKey, now time.Time) (*AntigravityControlResponse, bool) {
	if c == nil {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		return nil, false
	}
	entry, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	if !now.Before(entry.expiresAt) {
		c.totalBytes -= int64(len(entry.body))
		delete(c.entries, key)
		return nil, false
	}
	return &AntigravityControlResponse{
		StatusCode:  http.StatusOK,
		ContentType: entry.contentType,
		Body:        bytes.Clone(entry.body),
	}, true
}

func (c *antigravityControlCache) set(key antigravityControlCacheKey, contentType string, body []byte, expiresAt, now time.Time, maxEntries int, maxTotalBytes int64) {
	if c == nil || maxEntries <= 0 || maxTotalBytes <= 0 {
		return
	}
	entrySize := int64(len(body))
	if entrySize > antigravity.MaxControlDecodedBodyBytes || entrySize > maxTotalBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[antigravityControlCacheKey]antigravityControlCacheEntry)
	}
	old, exists := c.entries[key]
	if exists {
		c.totalBytes -= int64(len(old.body))
		delete(c.entries, key)
	}
	if len(c.entries) >= maxEntries || c.totalBytes+entrySize > maxTotalBytes {
		// Pass 1: sweep all expired entries first.
		for k, e := range c.entries {
			if !now.Before(e.expiresAt) {
				c.totalBytes -= int64(len(e.body))
				delete(c.entries, k)
			}
		}
		// Pass 2: evict earliest-expiring (oldest on tie) entries until both caps hold.
		for len(c.entries) >= maxEntries || c.totalBytes+entrySize > maxTotalBytes {
			var (
				victimKey antigravityControlCacheKey
				victim    antigravityControlCacheEntry
				hasVictim bool
			)
			for k, e := range c.entries {
				if !hasVictim || e.expiresAt.Before(victim.expiresAt) || (e.expiresAt.Equal(victim.expiresAt) && e.seq < victim.seq) {
					victimKey = k
					victim = e
					hasVictim = true
				}
			}
			if !hasVictim {
				break
			}
			c.totalBytes -= int64(len(victim.body))
			delete(c.entries, victimKey)
		}
	}
	c.nextSeq++
	c.entries[key] = antigravityControlCacheEntry{
		contentType: contentType,
		body:        bytes.Clone(body),
		expiresAt:   expiresAt,
		seq:         c.nextSeq,
	}
	c.totalBytes += entrySize
}

type antigravityControlFlightResult struct {
	resp     *AntigravityControlResponse
	stop     bool
	err      error
	attempts int
}

// HandleRetrieveUserQuotaSummary serves POST /antigravity/v1internal:retrieveUserQuotaSummary
// locally from the authenticated user's SAIAI quota without selecting an upstream account
// or forwarding to Google.
func (s *AntigravityGatewayService) HandleRetrieveUserQuotaSummary(ctx context.Context, req *AntigravityControlRequest) (*AntigravityControlResponse, error) {
	if err := s.checkGatewayStillEnabled(); err != nil {
		return nil, err
	}
	if req == nil || req.APIKey == nil {
		return nil, newAntigravityGatewayError(http.StatusInternalServerError, "api_error", "Invalid control request state")
	}

	branding := ClientBrandFromContext(ctx).AntigravityQuotaBranding()
	now := s.now()
	buckets := make([]antigravity.QuotaBucket, 0, 5)
	isSubscription := req.Subscription != nil && req.APIKey.Group != nil && req.APIKey.Group.IsSubscriptionType()

	if isSubscription {
		sub := req.Subscription
		grp := req.APIKey.Group
		windows := []struct {
			bucketID    string
			displayName string
			window      string
			period      time.Duration
			limitUSD    *float64
			windowStart *time.Time
			usageUSD    float64
		}{
			{branding.BucketPrefix + "5h", "5h", "5h", 5 * time.Hour, grp.FiveHourLimitUSD, sub.FiveHourWindowStart, sub.FiveHourUsageUSD},
			{branding.BucketPrefix + "daily", "Daily", "24h", 24 * time.Hour, grp.DailyLimitUSD, sub.DailyWindowStart, sub.DailyUsageUSD},
			{branding.BucketPrefix + "weekly", "Weekly", "7d", 7 * 24 * time.Hour, grp.WeeklyLimitUSD, sub.WeeklyWindowStart, sub.WeeklyUsageUSD},
			{branding.BucketPrefix + "monthly", "Monthly", "30d", 30 * 24 * time.Hour, grp.MonthlyLimitUSD, sub.MonthlyWindowStart, sub.MonthlyUsageUSD},
		}
		for _, w := range windows {
			if w.limitUSD == nil || !isPositiveFinite(*w.limitUSD) {
				continue
			}
			effectiveUsed := w.usageUSD
			resetTime := ""
			if w.windowStart == nil || now.Sub(*w.windowStart) >= w.period {
				effectiveUsed = 0
			} else {
				resetTime = sub.EffectiveResetTime(*w.windowStart, w.period).UTC().Format(time.RFC3339)
			}
			frac := clampQuotaFraction((*w.limitUSD - effectiveUsed) / *w.limitUSD)
			buckets = append(buckets, antigravity.QuotaBucket{
				BucketID:          w.bucketID,
				DisplayName:       w.displayName,
				Window:            w.window,
				ResetTime:         resetTime,
				RemainingFraction: &frac,
			})
		}
	}

	if isPositiveFinite(req.APIKey.Quota) {
		frac := clampQuotaFraction((req.APIKey.Quota - req.APIKey.QuotaUsed) / req.APIKey.Quota)
		buckets = append(buckets, antigravity.QuotaBucket{
			BucketID:          branding.BucketPrefix + "key-quota",
			DisplayName:       "API Key Quota",
			Window:            "Quota",
			ResetTime:         "",
			RemainingFraction: &frac,
		})
	}

	if len(buckets) == 0 {
		if isSubscription {
			frac := 1.0
			resetTime := ""
			if !req.Subscription.ExpiresAt.IsZero() {
				resetTime = req.Subscription.ExpiresAt.UTC().Format(time.RFC3339)
			}
			buckets = append(buckets, antigravity.QuotaBucket{
				BucketID:          branding.BucketPrefix + "subscription",
				DisplayName:       "Subscription",
				Window:            "Subscription",
				ResetTime:         resetTime,
				RemainingFraction: &frac,
			})
		} else {
			user := req.User
			if user == nil {
				user = req.APIKey.User
			}
			frac := 0.0
			if (s.cfg != nil && s.cfg.RunMode == config.RunModeSimple) || (user != nil && isPositiveFinite(user.Balance)) {
				frac = 1.0
			}
			buckets = append(buckets, antigravity.QuotaBucket{
				BucketID:          branding.BucketPrefix + "balance",
				DisplayName:       branding.BalanceDisplayName,
				Window:            "PAYG",
				ResetTime:         "",
				RemainingFraction: &frac,
			})
		}
	}

	summary := antigravity.QuotaSummaryResponse{
		Description: branding.SummaryDescription,
		Groups: []antigravity.QuotaGroup{
			{
				DisplayName: branding.GroupDisplayName,
				Description: branding.GroupDescription,
				Buckets:     buckets,
			},
		},
	}
	body, err := json.Marshal(summary)
	if err != nil {
		return nil, newAntigravityGatewayError(http.StatusInternalServerError, "api_error", "Failed to encode quota summary")
	}
	return &AntigravityControlResponse{
		StatusCode:  http.StatusOK,
		ContentType: "application/json",
		Body:        body,
	}, nil
}

func isPositiveFinite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v > 0
}

func clampQuotaFraction(v float64) float64 {
	if math.IsNaN(v) || v <= 0 {
		return 0
	}
	if math.IsInf(v, 1) || v >= 1 {
		return 1
	}
	return v
}
