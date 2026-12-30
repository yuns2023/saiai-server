package service

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/grok"
	"golang.org/x/sync/singleflight"
)

const (
	// GrokControlCacheTTL is the in-memory TTL for cacheable Grok control-plane
	// 200 OK responses (GET /settings, /models, /models-v2, /storage/limits).
	GrokControlCacheTTL = 5 * time.Minute

	// GrokControlCacheMaxEntries bounds the in-memory control cache entry count.
	GrokControlCacheMaxEntries = 256

	// GrokControlCacheMaxTotalBytes bounds the total cached body bytes (64 MiB).
	GrokControlCacheMaxTotalBytes int64 = 64 << 20
)

// IsCacheableGrokControlPath reports whether upstreamPath is one of the 4
// cacheable Grok control-plane GET endpoints.
func IsCacheableGrokControlPath(upstreamPath string) bool {
	switch upstreamPath {
	case grok.PathSettings,
		grok.PathModels,
		grok.PathModelsV2,
		grok.PathStorageLimits:
		return true
	default:
		return false
	}
}

// GrokControlResponse is a verified, plaintext control-plane response.
type GrokControlResponse struct {
	StatusCode  int
	ContentType string
	Headers     http.Header
	Body        []byte
}

func cloneGrokControlResponse(r *GrokControlResponse) *GrokControlResponse {
	if r == nil {
		return nil
	}
	var hdr http.Header
	if r.Headers != nil {
		hdr = r.Headers.Clone()
	}
	return &GrokControlResponse{
		StatusCode:  r.StatusCode,
		ContentType: r.ContentType,
		Headers:     hdr,
		Body:        bytes.Clone(r.Body),
	}
}

type grokControlCacheKey struct {
	groupID  int64
	endpoint string
}

func (k grokControlCacheKey) flightKey() string {
	return strconv.FormatInt(k.groupID, 10) + "\x00" + k.endpoint
}

type grokControlCacheEntry struct {
	contentType string
	headers     http.Header
	body        []byte
	expiresAt   time.Time
	seq         uint64
}

type grokControlFlightResult struct {
	resp *GrokControlResponse
	err  error
}

// GrokControlCache caches 200 OK control-plane responses per (groupID, endpoint)
// for 5 minutes with singleflight deduplication. Non-200 responses are never cached,
// and GET /settings bodies are forcibly sanitized (telemetry_enabled = false and
// identity keys stripped) before storing.
type GrokControlCache struct {
	mu            sync.Mutex
	entries       map[grokControlCacheKey]grokControlCacheEntry
	totalBytes    int64
	nextSeq       uint64
	sf            singleflight.Group
	ttl           time.Duration
	maxEntries    int
	maxTotalBytes int64
	nowFunc       func() time.Time
}

// NewGrokControlCache constructs a GrokControlCache with production defaults.
func NewGrokControlCache() *GrokControlCache {
	return &GrokControlCache{
		entries:       make(map[grokControlCacheKey]grokControlCacheEntry),
		ttl:           GrokControlCacheTTL,
		maxEntries:    GrokControlCacheMaxEntries,
		maxTotalBytes: GrokControlCacheMaxTotalBytes,
		nowFunc:       func() time.Time { return time.Now().UTC() },
	}
}

func (c *GrokControlCache) now() time.Time {
	if c != nil && c.nowFunc != nil {
		return c.nowFunc()
	}
	return time.Now().UTC()
}

func (c *GrokControlCache) ttlDuration() time.Duration {
	if c != nil && c.ttl > 0 {
		return c.ttl
	}
	return GrokControlCacheTTL
}

func (c *GrokControlCache) maxSize() int {
	if c != nil && c.maxEntries > 0 {
		return c.maxEntries
	}
	return GrokControlCacheMaxEntries
}

func (c *GrokControlCache) maxBytes() int64 {
	if c != nil && c.maxTotalBytes > 0 {
		return c.maxTotalBytes
	}
	return GrokControlCacheMaxTotalBytes
}

// Get retrieves a fresh cached entry for (groupID, endpoint) if present.
func (c *GrokControlCache) Get(groupID int64, endpoint string) (*GrokControlResponse, bool) {
	if c == nil || groupID <= 0 || !IsCacheableGrokControlPath(endpoint) {
		return nil, false
	}
	return c.getAt(grokControlCacheKey{groupID: groupID, endpoint: endpoint}, c.now())
}

func (c *GrokControlCache) getAt(key grokControlCacheKey, now time.Time) (*GrokControlResponse, bool) {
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
	var hdr http.Header
	if entry.headers != nil {
		hdr = entry.headers.Clone()
	}
	return &GrokControlResponse{
		StatusCode:  http.StatusOK,
		ContentType: entry.contentType,
		Headers:     hdr,
		Body:        bytes.Clone(entry.body),
	}, true
}

func (c *GrokControlCache) setAt(key grokControlCacheKey, resp *GrokControlResponse, expiresAt, now time.Time) {
	if c == nil || resp == nil || resp.StatusCode != http.StatusOK {
		return
	}
	maxEntries := c.maxSize()
	maxTotalBytes := c.maxBytes()
	if maxEntries <= 0 || maxTotalBytes <= 0 {
		return
	}
	body := resp.Body
	if key.endpoint == grok.PathSettings {
		sanitizedBody, err := grok.SanitizeSettingsResponseBody(body)
		if err != nil {
			return
		}
		body = sanitizedBody
	}
	entrySize := int64(len(body))
	if entrySize > grok.MaxControlResponseBytes || entrySize > maxTotalBytes {
		return
	}
	var hdr http.Header
	if resp.Headers != nil {
		hdr = resp.Headers.Clone()
	}
	ct := resp.ContentType
	if ct == "" {
		ct = "application/json"
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[grokControlCacheKey]grokControlCacheEntry)
	}
	if old, exists := c.entries[key]; exists {
		c.totalBytes -= int64(len(old.body))
		delete(c.entries, key)
	}
	if len(c.entries) >= maxEntries || c.totalBytes+entrySize > maxTotalBytes {
		for k, e := range c.entries {
			if !now.Before(e.expiresAt) {
				c.totalBytes -= int64(len(e.body))
				delete(c.entries, k)
			}
		}
		for len(c.entries) >= maxEntries || c.totalBytes+entrySize > maxTotalBytes {
			var (
				victimKey grokControlCacheKey
				victim    grokControlCacheEntry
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
	c.entries[key] = grokControlCacheEntry{
		contentType: ct,
		headers:     hdr,
		body:        bytes.Clone(body),
		expiresAt:   expiresAt,
		seq:         c.nextSeq,
	}
	c.totalBytes += entrySize
}

// GetOrFetch returns a cached control response for (groupID, endpoint) or
// deduplicates concurrent upstream fetches via singleflight. The fetch leader
// runs on a decoupled context with leaderTimeout so one caller disconnecting
// does not abort concurrent waiters.
//
// Only HTTP 200 OK responses are cached; GET /settings is always sanitized
// (telemetry_enabled = false and identity keys removed) before caching and returning.
func (c *GrokControlCache) GetOrFetch(
	ctx context.Context,
	groupID int64,
	endpoint string,
	leaderTimeout time.Duration,
	fetch func(leaderCtx context.Context) (*GrokControlResponse, error),
) (*GrokControlResponse, error) {
	if c == nil || groupID <= 0 || !IsCacheableGrokControlPath(endpoint) {
		resp, err := fetch(ctx)
		if resp != nil && endpoint == grok.PathSettings && resp.StatusCode == http.StatusOK {
			sanitizedBody, sErr := grok.SanitizeSettingsResponseBody(resp.Body)
			if sErr != nil {
				return nil, newGrokGatewayError(http.StatusBadGateway, "upstream_error", "Invalid upstream settings payload")
			}
			resp = cloneGrokControlResponse(resp)
			resp.Body = sanitizedBody
		}
		return resp, err
	}

	key := grokControlCacheKey{groupID: groupID, endpoint: endpoint}
	if cached, ok := c.getAt(key, c.now()); ok {
		return cached, nil
	}

	if leaderTimeout <= 0 {
		leaderTimeout = GrokControlTimeout
	}

	ch := c.sf.DoChan(key.flightKey(), func() (val any, err error) {
		defer func() {
			if r := recover(); r != nil {
				slog.Error("grok_control_cache.singleflight_panic",
					"group_id", groupID,
					"endpoint", endpoint,
					"panic_type", fmt.Sprintf("%T", r),
				)
				val = grokControlFlightResult{
					err: newGrokGatewayError(http.StatusInternalServerError, "api_error", "Internal error"),
				}
				err = nil
			}
		}()

		if cached, ok := c.getAt(key, c.now()); ok {
			return grokControlFlightResult{resp: cached}, nil
		}

		leaderCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), leaderTimeout)
		defer cancel()

		resp, fetchErr := fetch(leaderCtx)
		if fetchErr != nil || resp == nil {
			return grokControlFlightResult{resp: resp, err: fetchErr}, nil
		}

		sanitized := cloneGrokControlResponse(resp)
		if endpoint == grok.PathSettings && sanitized.StatusCode == http.StatusOK {
			sanitizedBody, sErr := grok.SanitizeSettingsResponseBody(sanitized.Body)
			if sErr != nil {
				return grokControlFlightResult{
					err: newGrokGatewayError(http.StatusBadGateway, "upstream_error", "Invalid upstream settings payload"),
				}, nil
			}
			sanitized.Body = sanitizedBody
		}
		if sanitized.StatusCode == http.StatusOK {
			now := c.now()
			c.setAt(key, sanitized, now.Add(c.ttlDuration()), now)
		}
		return grokControlFlightResult{resp: sanitized}, nil
	})

	select {
	case <-ctx.Done():
		return nil, newGrokGatewayError(http.StatusGatewayTimeout, "timeout_error", "Request canceled")
	case sfRes := <-ch:
		res, _ := sfRes.Val.(grokControlFlightResult)
		if res.resp != nil {
			return cloneGrokControlResponse(res.resp), res.err
		}
		return nil, res.err
	}
}
