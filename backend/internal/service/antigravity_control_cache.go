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
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
)

const (
	// AntigravityControlCacheTTL is the short in-memory cache TTL for cacheable
	// Antigravity control-plane RPC 200 OK responses.
	AntigravityControlCacheTTL = 5 * time.Minute

	// AntigravityControlCacheMaxEntries bounds the in-memory control cache size.
	AntigravityControlCacheMaxEntries = 256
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
	var b strings.Builder
	b.Grow(24 + len(k.upstreamPath) + 2 + sha256.Size*2)
	b.WriteString(strconv.FormatInt(k.accountID, 10))
	b.WriteByte(0)
	b.WriteString(k.upstreamPath)
	b.WriteByte(0)
	b.WriteString(hex.EncodeToString(k.bodySHA256[:]))
	return b.String()
}

type antigravityControlCacheEntry struct {
	contentType string
	body        []byte
	expiresAt   time.Time
	seq         uint64
}

type antigravityControlCache struct {
	mu      sync.Mutex
	entries map[antigravityControlCacheKey]antigravityControlCacheEntry
	nextSeq uint64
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
		delete(c.entries, key)
		return nil, false
	}
	return &AntigravityControlResponse{
		StatusCode:  http.StatusOK,
		ContentType: entry.contentType,
		Body:        bytes.Clone(entry.body),
	}, true
}

func (c *antigravityControlCache) set(key antigravityControlCacheKey, contentType string, body []byte, expiresAt, now time.Time, maxEntries int) {
	if c == nil || maxEntries <= 0 {
		return
	}
	if int64(len(body)) > antigravity.MaxControlDecodedBodyBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[antigravityControlCacheKey]antigravityControlCacheEntry)
	}
	if _, exists := c.entries[key]; !exists && len(c.entries) >= maxEntries {
		// Pass 1: sweep all expired entries first.
		for k, e := range c.entries {
			if !now.Before(e.expiresAt) {
				delete(c.entries, k)
			}
		}
		// Pass 2: evict earliest-expiring (oldest on tie) entries until space frees.
		for len(c.entries) >= maxEntries {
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
}

func (c *antigravityControlCache) len() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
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
func (s *AntigravityGatewayService) HandleRetrieveUserQuotaSummary(_ context.Context, req *AntigravityControlRequest) (*AntigravityControlResponse, error) {
	if err := s.checkGatewayStillEnabled(); err != nil {
		return nil, err
	}
	if req == nil || req.APIKey == nil {
		return nil, newAntigravityGatewayError(http.StatusInternalServerError, "api_error", "Invalid control request state")
	}

	now := s.now()
	buckets := make([]antigravity.QuotaBucket, 0, 5)

	if req.Subscription != nil && req.APIKey.Group != nil && req.APIKey.Group.IsSubscriptionType() {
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
			{"saiai-5h", "5h", "5h", 5 * time.Hour, grp.FiveHourLimitUSD, sub.FiveHourWindowStart, sub.FiveHourUsageUSD},
			{"saiai-daily", "Daily", "24h", 24 * time.Hour, grp.DailyLimitUSD, sub.DailyWindowStart, sub.DailyUsageUSD},
			{"saiai-weekly", "Weekly", "7d", 7 * 24 * time.Hour, grp.WeeklyLimitUSD, sub.WeeklyWindowStart, sub.WeeklyUsageUSD},
			{"saiai-monthly", "Monthly", "30d", 30 * 24 * time.Hour, grp.MonthlyLimitUSD, sub.MonthlyWindowStart, sub.MonthlyUsageUSD},
		}
		for _, w := range windows {
			if w.limitUSD == nil || *w.limitUSD <= 0 {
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

	if req.APIKey.Quota > 0 {
		frac := clampQuotaFraction((req.APIKey.Quota - req.APIKey.QuotaUsed) / req.APIKey.Quota)
		buckets = append(buckets, antigravity.QuotaBucket{
			BucketID:          "saiai-key-quota",
			DisplayName:       "API Key Quota",
			Window:            "Quota",
			ResetTime:         "",
			RemainingFraction: &frac,
		})
	}

	if len(buckets) == 0 {
		user := req.User
		if user == nil {
			user = req.APIKey.User
		}
		frac := 0.0
		if (s.cfg != nil && s.cfg.RunMode == config.RunModeSimple) || (user != nil && user.Balance > 0) {
			frac = 1.0
		}
		buckets = append(buckets, antigravity.QuotaBucket{
			BucketID:          "saiai-balance",
			DisplayName:       "SAIAI Balance",
			Window:            "PAYG",
			ResetTime:         "",
			RemainingFraction: &frac,
		})
	}

	summary := antigravity.QuotaSummaryResponse{
		Description: "SAIAI Gateway Quota",
		Groups: []antigravity.QuotaGroup{
			{
				DisplayName: "SAIAI Plan",
				Description: "Managed by SAIAI Gateway",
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

func clampQuotaFraction(v float64) float64 {
	if math.IsNaN(v) || v <= 0 {
		return 0
	}
	if math.IsInf(v, 1) || v >= 1 {
		return 1
	}
	return v
}
