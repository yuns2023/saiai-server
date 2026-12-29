package service

import (
	"context"
	"math/rand"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

const (
	openAISessionTouchMinInterval    = 30 * time.Second
	openAISessionTouchThrottleMaxLen = 4096
	openAIAdmittedSessionHashKey     = "openai_admitted_session_hash"
)

// SetOpenAIAdmittedSessionHash pins the session hash used when admitting a
// WebSocket connection so later turns always renew the admitted session entry
// (never recomputing a different hash from client frames or dropping fallback
// session IDs).
func SetOpenAIAdmittedSessionHash(c *gin.Context, sessionHash string) {
	if c == nil {
		return
	}
	c.Set(openAIAdmittedSessionHashKey, strings.TrimSpace(sessionHash))
}

// OpenAIAdmittedSessionHash returns the session hash pinned at WebSocket
// admission, or "" when unset.
func OpenAIAdmittedSessionHash(c *gin.Context) string {
	if c == nil {
		return ""
	}
	v, ok := c.Get(openAIAdmittedSessionHashKey)
	if !ok {
		return ""
	}
	s, _ := v.(string)
	return strings.TrimSpace(s)
}

type openAISessionTouchKey struct {
	accountID   int64
	sessionHash string
}

// openAISessionTouchThrottle rate-limits per-(account, session) TouchSession
// writes on long-lived WebSocket connections so active multi-turn streams do
// not hit Redis on every single turn while still staying well inside the
// idle timeout window.
type openAISessionTouchThrottle struct {
	mu       sync.Mutex
	interval time.Duration
	maxLen   int
	nowFn    func() time.Time
	last     map[openAISessionTouchKey]time.Time
}

func newOpenAISessionTouchThrottle(interval time.Duration) *openAISessionTouchThrottle {
	if interval <= 0 {
		interval = openAISessionTouchMinInterval
	}
	return &openAISessionTouchThrottle{
		interval: interval,
		maxLen:   openAISessionTouchThrottleMaxLen,
		nowFn:    time.Now,
		last:     make(map[openAISessionTouchKey]time.Time),
	}
}

func (t *openAISessionTouchThrottle) allow(accountID int64, sessionHash string) bool {
	if t == nil || accountID <= 0 || sessionHash == "" {
		return false
	}
	now := t.nowFn()
	if now.IsZero() {
		now = time.Now()
	}
	key := openAISessionTouchKey{accountID: accountID, sessionHash: sessionHash}

	t.mu.Lock()
	defer t.mu.Unlock()

	if prev, ok := t.last[key]; ok && now.Sub(prev) < t.interval {
		return false
	}
	if len(t.last) >= t.maxLen {
		cutoff := now.Add(-t.interval)
		for k, v := range t.last {
			if !v.After(cutoff) {
				delete(t.last, k)
			}
		}
		if len(t.last) >= t.maxLen {
			clear(t.last)
		}
	}
	t.last[key] = now
	return true
}

// SetSessionLimitCache attaches the optional Redis session-limit cache used
// for OpenAI OAuth active-session admission and WS keep-alive. Nil disables
// session limits (fail-open).
func (s *OpenAIGatewayService) SetSessionLimitCache(cache SessionLimitCache) {
	if s == nil {
		return
	}
	s.sessionLimitCache = cache
}

func (s *OpenAIGatewayService) getSessionTouchThrottle() *openAISessionTouchThrottle {
	if s != nil && s.sessionTouchThrottle != nil {
		return s.sessionTouchThrottle
	}
	return nil
}

func isOpenAISessionLimitActive(account *Account, sessionHash string) bool {
	return account != nil &&
		account.IsOpenAIOAuth() &&
		account.GetMaxSessions() > 0 &&
		strings.TrimSpace(sessionHash) != ""
}

// CheckAndRegisterOpenAISession atomically registers or refreshes sessionHash
// on account when OpenAI OAuth session limiting is enabled. Fail-open on nil
// cache or Redis errors so normal traffic is never disrupted.
func (s *OpenAIGatewayService) CheckAndRegisterOpenAISession(ctx context.Context, account *Account, sessionHash string) bool {
	sessionHash = strings.TrimSpace(sessionHash)
	if s == nil || s.sessionLimitCache == nil || !isOpenAISessionLimitActive(account, sessionHash) {
		return true
	}
	maxSessions := account.GetMaxSessions()
	idleTimeout := time.Duration(account.GetSessionIdleTimeoutMinutes()) * time.Minute
	allowed, err := s.sessionLimitCache.RegisterSession(ctx, account.ID, sessionHash, maxSessions, idleTimeout)
	if err != nil {
		logger.FromContext(ctx).Warn("openai.session_limit_register_failed",
			zap.Int64("account_id", account.ID),
			zap.Int("max_sessions", maxSessions),
			zap.Error(err))
		return true
	}
	return allowed
}

// TouchOpenAISession unconditionally refreshes (or re-adds after idle expiry)
// an existing session on account without ever blocking it. Used when a sticky
// / previous_response_id / turn_state route hits or a WS turn completes wait.
func (s *OpenAIGatewayService) TouchOpenAISession(ctx context.Context, account *Account, sessionHash string) {
	sessionHash = strings.TrimSpace(sessionHash)
	if s == nil || s.sessionLimitCache == nil || !isOpenAISessionLimitActive(account, sessionHash) {
		return
	}
	idleTimeout := time.Duration(account.GetSessionIdleTimeoutMinutes()) * time.Minute
	if err := s.sessionLimitCache.TouchSession(ctx, account.ID, sessionHash, idleTimeout); err != nil {
		logger.FromContext(ctx).Warn("openai.session_limit_touch_failed",
			zap.Int64("account_id", account.ID),
			zap.Error(err))
	}
}

// touchOpenAISessionThrottled refreshes an active session at most once per
// throttle interval per (accountID, sessionHash) pair. Designed for per-turn
// WebSocket keep-alive.
func (s *OpenAIGatewayService) touchOpenAISessionThrottled(ctx context.Context, account *Account, sessionHash string) {
	sessionHash = strings.TrimSpace(sessionHash)
	if s == nil || s.sessionLimitCache == nil || !isOpenAISessionLimitActive(account, sessionHash) {
		return
	}
	throttle := s.getSessionTouchThrottle()
	if throttle != nil && !throttle.allow(account.ID, sessionHash) {
		return
	}
	idleTimeout := time.Duration(account.GetSessionIdleTimeoutMinutes()) * time.Minute
	if err := s.sessionLimitCache.TouchSession(ctx, account.ID, sessionHash, idleTimeout); err != nil {
		logger.FromContext(ctx).Warn("openai.session_limit_ws_touch_failed",
			zap.Int64("account_id", account.ID),
			zap.Error(err))
	}
}

func (s *OpenAIGatewayService) getOpenAISessionStatusBatch(ctx context.Context, accounts []*Account, sessionHash string) map[int64]SessionAccountStatus {
	if s == nil || s.sessionLimitCache == nil || len(accounts) == 0 {
		return nil
	}
	accountIDs := make([]int64, 0, len(accounts))
	idleTimeouts := make(map[int64]time.Duration, len(accounts))
	for _, acc := range accounts {
		if acc == nil || !acc.IsOpenAIOAuth() || acc.GetMaxSessions() <= 0 {
			continue
		}
		accountIDs = append(accountIDs, acc.ID)
		idleTimeouts[acc.ID] = time.Duration(acc.GetSessionIdleTimeoutMinutes()) * time.Minute
	}
	if len(accountIDs) == 0 {
		return nil
	}
	statuses, err := s.sessionLimitCache.GetAccountSessionStatusBatch(ctx, accountIDs, idleTimeouts, strings.TrimSpace(sessionHash))
	if err != nil {
		logger.FromContext(ctx).Warn("openai.session_limit_batch_status_failed", zap.Error(err))
		if len(statuses) == 0 {
			return nil
		}
	}
	return statuses
}

// isOpenAISessionFullForSession returns true only when account has reached
// max_sessions AND sessionHash is NOT already registered in the active set.
// Returning sessions whose sticky binding expired before a longer idleTimeout
// remain eligible and must not be filtered out.
func isOpenAISessionFullForSession(account *Account, sessionHash string, statuses map[int64]SessionAccountStatus) bool {
	if !isOpenAISessionLimitActive(account, sessionHash) || statuses == nil {
		return false
	}
	status, ok := statuses[account.ID]
	if !ok {
		return false
	}
	if status.HasSession {
		return false
	}
	return status.Count >= account.GetMaxSessions()
}

// ReleaseNewlyRegisteredOpenAISession rolls back a session that Layer 3 just
// registered when a preflight check (e.g. continuation boundary) rejects the
// request before forwarding. Callers must only invoke this when
// AccountSelectionResult.SessionLimitNewlyRegistered is true.
func (s *OpenAIGatewayService) ReleaseNewlyRegisteredOpenAISession(ctx context.Context, account *Account, sessionHash string) {
	sessionHash = strings.TrimSpace(sessionHash)
	if s == nil || s.sessionLimitCache == nil || !isOpenAISessionLimitActive(account, sessionHash) {
		return
	}
	if err := s.sessionLimitCache.RemoveSession(ctx, account.ID, sessionHash); err != nil {
		logger.FromContext(ctx).Warn("openai.session_limit_remove_failed",
			zap.Int64("account_id", account.ID),
			zap.Error(err))
	}
}

// GetOpenAISessionLimitRetryAfter returns the shortest positive wait time
// until a new session slot frees up on any of the given session-limited accounts.
func (s *OpenAIGatewayService) GetOpenAISessionLimitRetryAfter(ctx context.Context, accounts []*Account) time.Duration {
	if s == nil || s.sessionLimitCache == nil || len(accounts) == 0 {
		return 0
	}
	seen := make(map[int64]struct{}, len(accounts))
	accountIDs := make([]int64, 0, len(accounts))
	idleTimeouts := make(map[int64]time.Duration, len(accounts))
	maxSessionsMap := make(map[int64]int, len(accounts))
	for _, acc := range accounts {
		if acc == nil || !acc.IsOpenAIOAuth() || acc.GetMaxSessions() <= 0 {
			continue
		}
		if _, dup := seen[acc.ID]; dup {
			continue
		}
		seen[acc.ID] = struct{}{}
		accountIDs = append(accountIDs, acc.ID)
		idleTimeouts[acc.ID] = time.Duration(acc.GetSessionIdleTimeoutMinutes()) * time.Minute
		maxSessionsMap[acc.ID] = acc.GetMaxSessions()
	}
	if len(accountIDs) == 0 {
		return 0
	}
	retries, err := s.sessionLimitCache.GetOldestSessionRetryAfterBatch(ctx, accountIDs, idleTimeouts, maxSessionsMap)
	if err != nil {
		logger.FromContext(ctx).Warn("openai.session_limit_retry_after_failed", zap.Error(err))
		return 0
	}
	var earliest time.Duration
	for _, d := range retries {
		if d > 0 && (earliest == 0 || d < earliest) {
			earliest = d
		}
	}
	return earliest
}

// compareOpenAISessionRatio compares two accounts' active/max session ratios
// without floating-point rounding. Accounts without max_sessions enabled are
// treated as ratio 0.0 so existing random ordering is preserved when session
// limits are disabled.
func compareOpenAISessionRatio(a, b *Account, statuses map[int64]SessionAccountStatus) int {
	aMax := 0
	if a != nil && a.IsOpenAIOAuth() {
		aMax = a.GetMaxSessions()
	}
	bMax := 0
	if b != nil && b.IsOpenAIOAuth() {
		bMax = b.GetMaxSessions()
	}
	aActive := 0
	if aMax > 0 && statuses != nil {
		aActive = statuses[a.ID].Count
	}
	bActive := 0
	if bMax > 0 && statuses != nil {
		bActive = statuses[b.ID].Count
	}

	if aMax <= 0 && bMax <= 0 {
		return 0
	}
	if aMax <= 0 {
		if bActive == 0 {
			return 0
		}
		return -1
	}
	if bMax <= 0 {
		if aActive == 0 {
			return 0
		}
		return 1
	}

	lhs := int64(aActive) * int64(bMax)
	rhs := int64(bActive) * int64(aMax)
	switch {
	case lhs < rhs:
		return -1
	case lhs > rhs:
		return 1
	default:
		return 0
	}
}

func sortAndShuffleOpenAICandidates(candidates []accountWithLoad, statuses map[int64]SessionAccountStatus) {
	sortAndShuffleOpenAICandidatesWithClientOS(candidates, statuses, "")
}

func sortAndShuffleOpenAICandidatesWithClientOS(candidates []accountWithLoad, statuses map[int64]SessionAccountStatus, clientOS string) {
	if len(candidates) <= 1 {
		return
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		ti := candidates[i].account.ClientOSAffinityTier(clientOS)
		tj := candidates[j].account.ClientOSAffinityTier(clientOS)
		if ti != tj {
			return ti < tj
		}
		if candidates[i].account.Priority != candidates[j].account.Priority {
			return candidates[i].account.Priority < candidates[j].account.Priority
		}
		if candidates[i].loadInfo.LoadRate != candidates[j].loadInfo.LoadRate {
			return candidates[i].loadInfo.LoadRate < candidates[j].loadInfo.LoadRate
		}
		return compareOpenAISessionRatio(candidates[i].account, candidates[j].account, statuses) < 0
	})
	for start := 0; start < len(candidates); {
		end := start + 1
		tier := candidates[start].account.ClientOSAffinityTier(clientOS)
		for end < len(candidates) &&
			candidates[end].account.ClientOSAffinityTier(clientOS) == tier &&
			candidates[end].account.Priority == candidates[start].account.Priority &&
			candidates[end].loadInfo.LoadRate == candidates[start].loadInfo.LoadRate &&
			compareOpenAISessionRatio(candidates[end].account, candidates[start].account, statuses) == 0 {
			end++
		}
		if end-start > 1 {
			group := candidates[start:end]
			rand.Shuffle(len(group), func(i, j int) {
				group[i], group[j] = group[j], group[i]
			})
		}
		start = end
	}
}
