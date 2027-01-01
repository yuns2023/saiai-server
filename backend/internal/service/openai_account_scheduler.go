package service

import (
	"context"
	"errors"
	"math"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"go.uber.org/zap"
)

const (
	openAIAccountScheduleLayerPreviousResponse = "previous_response_id"
	openAIAccountScheduleLayerSessionSticky    = "session_hash"
	openAIAccountScheduleLayerLoadBalance      = "load_balance"
)

type OpenAIAccountScheduleRequest struct {
	GroupID             *int64
	UserID              int64
	UseUserScope        bool
	SessionHash         string
	StickyAccountID     int64
	PreviousResponseID  string
	RequestedModel      string
	RequiredAccountType string
	// RequireCodexNativeImage admits only accounts that can serve native Codex
	// image requests: OpenAI OAuth or a Codex native relay API key.
	RequireCodexNativeImage bool
	RequiredTransport       OpenAIUpstreamTransport
	ClientOSFamily          string
	ExcludedIDs             map[int64]struct{}
}

type OpenAIAccountScheduleDecision struct {
	Layer             string
	StickyPreviousHit bool
	StickySessionHit  bool
	// StickyUserFallbackHit marks a session sticky served by the user-scoped
	// binding after the group binding was missing or ineligible.
	StickyUserFallbackHit bool
	CandidateCount        int
	// TopK is a legacy name: it now reports the number of eligible
	// candidates in the last load-balanced priority tier (no top-K cut).
	TopK                int
	LatencyMs           int64
	LoadSkew            float64
	SelectedAccountID   int64
	SelectedAccountType string
}

type OpenAIAccountSchedulerMetricsSnapshot struct {
	SelectTotal             int64
	StickyPreviousHitTotal  int64
	StickySessionHitTotal   int64
	StickyUserFallbackTotal int64
	LoadBalanceSelectTotal  int64
	AccountSwitchTotal      int64
	SchedulerLatencyMsTotal int64
	SchedulerLatencyMsAvg   float64
	StickyHitRatio          float64
	AccountSwitchRate       float64
	LoadSkewAvg             float64
}

type OpenAIAccountScheduler interface {
	Select(ctx context.Context, req OpenAIAccountScheduleRequest) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error)
	ReportSwitch()
	SnapshotMetrics() OpenAIAccountSchedulerMetricsSnapshot
}

type openAIAccountSchedulerMetrics struct {
	selectTotal            atomic.Int64
	stickyPreviousHitTotal atomic.Int64
	stickySessionHitTotal  atomic.Int64
	stickyUserFallbackHit  atomic.Int64
	loadBalanceSelectTotal atomic.Int64
	accountSwitchTotal     atomic.Int64
	latencyMsTotal         atomic.Int64
	loadSkewMilliTotal     atomic.Int64
}

func (m *openAIAccountSchedulerMetrics) recordSelect(decision OpenAIAccountScheduleDecision) {
	if m == nil {
		return
	}
	m.selectTotal.Add(1)
	m.latencyMsTotal.Add(decision.LatencyMs)
	m.loadSkewMilliTotal.Add(int64(math.Round(decision.LoadSkew * 1000)))
	if decision.StickyPreviousHit {
		m.stickyPreviousHitTotal.Add(1)
	}
	if decision.StickySessionHit {
		m.stickySessionHitTotal.Add(1)
	}
	if decision.StickyUserFallbackHit {
		m.stickyUserFallbackHit.Add(1)
	}
	if decision.Layer == openAIAccountScheduleLayerLoadBalance {
		m.loadBalanceSelectTotal.Add(1)
	}
}

func (m *openAIAccountSchedulerMetrics) recordSwitch() {
	if m == nil {
		return
	}
	m.accountSwitchTotal.Add(1)
}

type defaultOpenAIAccountScheduler struct {
	service *OpenAIGatewayService
	metrics openAIAccountSchedulerMetrics
}

func newDefaultOpenAIAccountScheduler(service *OpenAIGatewayService) OpenAIAccountScheduler {
	return &defaultOpenAIAccountScheduler{service: service}
}

func (s *defaultOpenAIAccountScheduler) Select(
	ctx context.Context,
	req OpenAIAccountScheduleRequest,
) (_ *AccountSelectionResult, decision OpenAIAccountScheduleDecision, _ error) {
	if req.ClientOSFamily == "" {
		req.ClientOSFamily = GetClientOSFamily(ctx)
	} else {
		req.ClientOSFamily = NormalizeClientOSFamily(req.ClientOSFamily)
	}
	start := time.Now()
	defer func() {
		decision.LatencyMs = time.Since(start).Milliseconds()
		s.metrics.recordSelect(decision)
	}()

	group := s.service.openAIMarketGroupFor(ctx, req.GroupID)
	if group != nil && group.IsMarketAsk() {
		return s.service.selectOpenAIMarketAskAccount(ctx, s, req, group)
	}

	previousResponseID := strings.TrimSpace(req.PreviousResponseID)
	if previousResponseID != "" {
		var selection *AccountSelectionResult
		var err error
		if req.UseUserScope {
			selection, err = s.service.SelectAccountByPreviousResponseIDForUser(
				ctx, req.GroupID, req.UserID, previousResponseID, req.RequestedModel, req.ExcludedIDs,
			)
		} else {
			selection, err = s.service.SelectAccountByPreviousResponseID(
				ctx, req.GroupID, previousResponseID, req.RequestedModel, req.ExcludedIDs,
			)
		}
		if err != nil {
			return nil, decision, err
		}
		if selection != nil && selection.Account != nil {
			if !s.isAccountRequestCompatible(selection.Account, req) {
				if selection.ReleaseFunc != nil {
					selection.ReleaseFunc()
				}
				selection = nil
			}
		}
		if selection != nil && selection.Account != nil {
			decision.Layer = openAIAccountScheduleLayerPreviousResponse
			decision.StickyPreviousHit = true
			decision.SelectedAccountID = selection.Account.ID
			decision.SelectedAccountType = selection.Account.Type
			if req.SessionHash != "" {
				_ = s.bindStickySession(ctx, req, selection.Account.ID)
				if selection.Acquired {
					s.service.TouchOpenAISession(ctx, selection.Account, req.SessionHash)
				} else if selection.WaitPlan != nil && selection.SessionLimitSessionHash == "" {
					selection.SessionLimitSessionHash = strings.TrimSpace(req.SessionHash)
				}
			}
			return selection, decision, nil
		}
	}

	selection, userFallback := s.selectBySessionHash(ctx, req)
	if selection != nil && selection.Account != nil {
		decision.Layer = openAIAccountScheduleLayerSessionSticky
		decision.StickySessionHit = true
		decision.StickyUserFallbackHit = userFallback
		decision.SelectedAccountID = selection.Account.ID
		decision.SelectedAccountType = selection.Account.Type
		return selection, decision, nil
	}

	selection, candidateCount, topK, loadSkew, err := s.selectByLoadBalance(ctx, req)
	decision.Layer = openAIAccountScheduleLayerLoadBalance
	decision.CandidateCount = candidateCount
	decision.TopK = topK
	decision.LoadSkew = loadSkew
	if err != nil {
		return nil, decision, err
	}
	if selection != nil && selection.Account != nil {
		decision.SelectedAccountID = selection.Account.ID
		decision.SelectedAccountType = selection.Account.Type
	}
	return selection, decision, nil
}

// selectBySessionHash tries the group binding first. When it is missing or no
// longer eligible, a Responses request (user scope) tries the account the
// user's session last used in any group: a Key moved to another group keeps its
// upstream account and prompt cache when that account is also in the new
// group. The second result reports a user-scoped hit.
func (s *defaultOpenAIAccountScheduler) selectBySessionHash(
	ctx context.Context,
	req OpenAIAccountScheduleRequest,
) (*AccountSelectionResult, bool) {
	sessionHash := strings.TrimSpace(req.SessionHash)
	if sessionHash == "" || s == nil || s.service == nil || s.service.cache == nil {
		return nil, false
	}

	accountID := req.StickyAccountID
	if accountID <= 0 {
		if id, err := s.service.getStickySessionAccountID(ctx, req.GroupID, sessionHash); err == nil && id > 0 {
			accountID = id
		}
	}
	if accountID > 0 {
		if selection := s.trySessionStickyAccount(ctx, req, sessionHash, accountID, false); selection != nil {
			return selection, false
		}
	}
	if !req.UseUserScope {
		return nil, false
	}
	userAccountID := s.service.getUserStickySessionAccountID(ctx, req.UserID, sessionHash)
	if userAccountID <= 0 || userAccountID == accountID {
		return nil, false
	}
	selection := s.trySessionStickyAccount(ctx, req, sessionHash, userAccountID, true)
	if selection != nil {
		logger.FromContext(ctx).Info("openai.sticky_user_fallback_hit",
			zap.Int64("group_id", derefGroupID(req.GroupID)),
			zap.Int64("account_id", userAccountID),
			zap.Int64("group_sticky_account_id", accountID),
			zap.Bool("acquired", selection.Acquired))
	}
	return selection, selection != nil
}

// trySessionStickyAccount applies the sticky eligibility checks to accountID.
// An ineligible group binding is deleted as before; the user-scoped binding is
// only skipped, since it may still be valid in the user's other group. Like a
// group sticky, a user-scoped hit is historical affinity for this session hash
// and skips the soft new-session 5h admission of load balancing; rate limits,
// status and every other check above still apply.
func (s *defaultOpenAIAccountScheduler) trySessionStickyAccount(
	ctx context.Context,
	req OpenAIAccountScheduleRequest,
	sessionHash string,
	accountID int64,
	userScoped bool,
) *AccountSelectionResult {
	drop := func() {
		if !userScoped {
			_ = s.service.deleteStickySessionAccountID(ctx, req.GroupID, sessionHash)
		}
	}
	if req.ExcludedIDs != nil {
		if _, excluded := req.ExcludedIDs[accountID]; excluded {
			return nil
		}
	}

	account, err := s.service.getSchedulableAccount(ctx, accountID)
	if errors.Is(err, ErrAccountDeniedForRequest) {
		// Denied for this key/user only: keep the binding, which may still be
		// valid for other keys sharing the session hash scope.
		return nil
	}
	if err != nil || account == nil {
		drop()
		return nil
	}
	if !s.service.isOpenAIAccountCurrentlyInGroup(ctx, accountID, req.GroupID) {
		drop()
		return nil
	}
	if !accountMatchesRequiredCapability(account, req) {
		// A sticky from a different protocol is not an eligible reservation.
		// Leave the other protocol's binding intact and continue selection.
		return nil
	}
	if shouldClearStickySession(account, req.RequestedModel) || !account.IsOpenAI() || !account.IsSchedulable() {
		drop()
		return nil
	}
	if !s.isAccountRequestCompatible(account, req) {
		drop()
		return nil
	}

	group := s.service.openAIMarketGroupFor(ctx, req.GroupID)
	class, marketSel := s.service.classifyOpenAIMarketCandidate(ctx, account, group, req.RequestedModel, true)
	if class == MarketClassExcluded {
		drop()
		return nil
	}

	result, acquireErr := s.service.tryAcquireOpenAIAccountSlot(ctx, account, marketSel)
	if acquireErr == nil && result.Acquired {
		if userScoped {
			_ = s.bindStickySession(ctx, req, accountID)
		} else {
			_ = s.service.refreshStickySessionTTL(ctx, req.GroupID, sessionHash, s.service.openAIWSSessionStickyTTL())
			if req.UseUserScope {
				_ = s.service.setUserStickySessionAccountID(ctx, req.UserID, sessionHash, accountID, s.service.openAIWSSessionStickyTTL())
			}
		}
		// 无条件刷新/补录老会话活跃时间戳，绝不因 max_sessions 已满而拦截老会话。
		s.service.TouchOpenAISession(ctx, account, sessionHash)
		return &AccountSelectionResult{
			Account:     account,
			Acquired:    true,
			ReleaseFunc: result.ReleaseFunc,
			Market:      marketSel,
		}
	}

	cfg := s.service.schedulingConfig()
	// WaitPlan.MaxConcurrency 使用 Concurrency（非 EffectiveLoadFactor），因为 WaitPlan 控制的是 Redis 实际并发槽位等待。
	if s.service.concurrencyService != nil {
		maxConc := account.Concurrency
		if marketSel != nil {
			maxConc = marketSel.Concurrency
		}
		return &AccountSelectionResult{
			Account:                 account,
			SessionLimitSessionHash: strings.TrimSpace(sessionHash),
			Market:                  marketSel,
			WaitPlan: &AccountWaitPlan{
				AccountID:      accountID,
				MaxConcurrency: maxConc,
				Timeout:        cfg.StickySessionWaitTimeout,
				MaxWaiting:     cfg.StickySessionMaxWaiting,
				Market:         marketSel,
			},
		}
	}
	return nil
}

// bindStickySession records the selected account for the group session and,
// for Responses requests, as the user's session preference.
func (s *defaultOpenAIAccountScheduler) bindStickySession(ctx context.Context, req OpenAIAccountScheduleRequest, accountID int64) error {
	if req.UseUserScope {
		return s.service.BindStickySessionForUser(ctx, req.GroupID, req.UserID, req.SessionHash, accountID)
	}
	return s.service.BindStickySession(ctx, req.GroupID, req.SessionHash, accountID)
}

func (s *defaultOpenAIAccountScheduler) selectByLoadBalance(
	ctx context.Context,
	req OpenAIAccountScheduleRequest,
) (*AccountSelectionResult, int, int, float64, error) {
	accounts, err := s.service.listSchedulableAccounts(ctx, req.GroupID)
	if err != nil {
		return nil, 0, 0, 0, err
	}
	if len(accounts) == 0 {
		return nil, 0, 0, 0, errNoAvailableOpenAIAccounts
	}

	group := s.service.openAIMarketGroupFor(ctx, req.GroupID)
	filtered := make([]*Account, 0, len(accounts))
	loadReq := make([]AccountWithConcurrency, 0, len(accounts))
	for i := range accounts {
		account := &accounts[i]
		if req.ExcludedIDs != nil {
			if _, excluded := req.ExcludedIDs[account.ID]; excluded {
				continue
			}
		}
		if !account.IsSchedulable() || !account.IsOpenAI() {
			continue
		}
		if !s.isAccountRequestCompatible(account, req) {
			continue
		}
		if class, _ := s.service.classifyOpenAIMarketCandidate(ctx, account, group, req.RequestedModel, true); class == MarketClassExcluded {
			continue
		}
		filtered = append(filtered, account)
		loadReq = append(loadReq, AccountWithConcurrency{
			ID:             account.ID,
			MaxConcurrency: account.EffectiveLoadFactor(),
		})
	}
	if len(filtered) == 0 {
		return nil, 0, 0, 0, errNoAvailableOpenAIAccounts
	}

	loadMap := s.loadOpenAIAccountLoadMap(ctx, loadReq)
	if group != nil && group.MarketTier && s.service.market != nil {
		s.service.market.AdjustMultiPlatformBuyerLoads(ctx, s.service.concurrencyService, group, filtered, loadMap)
	}
	sort.SliceStable(filtered, func(i, j int) bool {
		ti := filtered[i].ClientOSAffinityTier(req.ClientOSFamily)
		tj := filtered[j].ClientOSAffinityTier(req.ClientOSFamily)
		if ti != tj {
			return ti < tj
		}
		if filtered[i].Priority != filtered[j].Priority {
			return filtered[i].Priority < filtered[j].Priority
		}
		return filtered[i].ID < filtered[j].ID
	})

	candidateCount := len(filtered)
	var sessionStatuses map[int64]SessionAccountStatus
	if strings.TrimSpace(req.SessionHash) != "" {
		sessionStatuses = s.service.getOpenAISessionStatusBatch(ctx, filtered, req.SessionHash)
	}
	var sessionLimitedAccounts []*Account
	sessionLimitedIDs := make(map[int64]struct{})
	recordSessionLimited := func(acc *Account) {
		if acc == nil {
			return
		}
		if _, dup := sessionLimitedIDs[acc.ID]; !dup {
			sessionLimitedIDs[acc.ID] = struct{}{}
			sessionLimitedAccounts = append(sessionLimitedAccounts, acc)
		}
	}

	lastTopK := 0
	lastLoadSkew := 0.0
	hasUnblockedFresh := false
	for start := 0; start < len(filtered); {
		affinityTier := filtered[start].ClientOSAffinityTier(req.ClientOSFamily)
		priority := filtered[start].Priority
		end := start + 1
		for end < len(filtered) &&
			filtered[end].ClientOSAffinityTier(req.ClientOSFamily) == affinityTier &&
			filtered[end].Priority == priority {
			end++
		}
		selection, topK, loadSkew, hadFresh, err := s.selectByLoadBalancePriorityLayer(
			ctx, req, filtered[start:end], loadMap, sessionStatuses, recordSessionLimited, true,
		)
		lastTopK = topK
		lastLoadSkew = loadSkew
		if err != nil {
			return nil, candidateCount, topK, loadSkew, err
		}
		if selection != nil {
			return selection, candidateCount, topK, loadSkew, nil
		}
		if hadFresh {
			hasUnblockedFresh = true
			break
		}
		start = end
	}

	// Only scan the full pool for 5h quota-guard diagnostics on the failure
	// path so normal selections avoid N extra Redis account lookups.
	if !hasUnblockedFresh {
		policy := s.service.newSessionQuotaGuardPolicy()
		now := time.Now()
		allQuotaGuarded := true
		hasQuotaGuarded := false
		var earliestQuotaRetryAfter time.Duration
		for _, account := range filtered {
			fresh := s.service.resolveFreshSchedulableOpenAIAccount(ctx, account, req.RequestedModel)
			if fresh == nil || !s.service.shouldRejectNewSessionForHighFiveHourUsage(fresh, now) {
				allQuotaGuarded = false
				continue
			}
			hasQuotaGuarded = true
			if retryAfter := openAINewSessionQuotaGuardRetryAfter(fresh, now, policy); retryAfter > 0 &&
				(earliestQuotaRetryAfter == 0 || retryAfter < earliestQuotaRetryAfter) {
				earliestQuotaRetryAfter = retryAfter
			}
		}

		if allQuotaGuarded && len(sessionLimitedAccounts) == 0 {
			return nil, candidateCount, lastTopK, lastLoadSkew, &OpenAINewSessionQuotaGuardError{RetryAfter: earliestQuotaRetryAfter}
		}
		if len(sessionLimitedAccounts) > 0 {
			earliest := s.service.GetOpenAISessionLimitRetryAfter(ctx, sessionLimitedAccounts)
			if earliestQuotaRetryAfter > 0 && (earliest == 0 || earliestQuotaRetryAfter < earliest) {
				earliest = earliestQuotaRetryAfter
			}
			return nil, candidateCount, lastTopK, lastLoadSkew, &OpenAISessionLimitError{
				RetryAfter:      earliest,
				MixedQuotaGuard: hasQuotaGuarded,
			}
		}
	}
	return nil, candidateCount, lastTopK, lastLoadSkew, ErrNoAvailableAccounts
}

func (s *defaultOpenAIAccountScheduler) loadOpenAIAccountLoadMap(ctx context.Context, loadReq []AccountWithConcurrency) map[int64]*AccountLoadInfo {
	loadMap := map[int64]*AccountLoadInfo{}
	if s == nil || s.service == nil || s.service.concurrencyService == nil || len(loadReq) == 0 {
		return loadMap
	}
	if batchLoad, loadErr := s.service.concurrencyService.GetAccountsLoadBatch(ctx, loadReq); loadErr == nil {
		loadMap = batchLoad
	}
	return loadMap
}

// selectByLoadBalancePriorityLayer picks a new-session account inside one
// account-priority tier: lowest global load rate first, then lowest active
// session ratio (active/max; accounts without session limits count as 0.0),
// then uniformly random among ties. Every eligible candidate of the tier is
// tried before waiting. Accounts that reached max_sessions are skipped without
// latching hadFresh so lower-priority tiers can absorb overflow.
func (s *defaultOpenAIAccountScheduler) selectByLoadBalancePriorityLayer(
	ctx context.Context,
	req OpenAIAccountScheduleRequest,
	accounts []*Account,
	loadMap map[int64]*AccountLoadInfo,
	sessionStatuses map[int64]SessionAccountStatus,
	recordSessionLimited func(*Account),
	allowWaitPlan bool,
) (*AccountSelectionResult, int, float64, bool, error) {
	if len(accounts) == 0 {
		return nil, 0, 0, false, nil
	}

	loadRateSum := 0.0
	loadRateSumSquares := 0.0
	candidates := make([]accountWithLoad, 0, len(accounts))
	now := time.Now()
	for _, snapshotAccount := range accounts {
		account := s.service.resolveFreshSchedulableOpenAIAccount(ctx, snapshotAccount, req.RequestedModel)
		if account == nil || !s.isAccountRequestCompatible(account, req) {
			continue
		}
		if s.service.shouldRejectNewSessionForHighFiveHourUsage(account, now) {
			continue
		}
		if isOpenAISessionFullForSession(account, req.SessionHash, sessionStatuses) {
			if recordSessionLimited != nil {
				recordSessionLimited(account)
			}
			continue
		}
		loadInfo := loadMap[account.ID]
		if loadInfo == nil {
			loadInfo = &AccountLoadInfo{AccountID: account.ID}
		}
		loadRate := float64(loadInfo.LoadRate)
		loadRateSum += loadRate
		loadRateSumSquares += loadRate * loadRate
		candidates = append(candidates, accountWithLoad{account: account, loadInfo: loadInfo})
	}
	if len(candidates) == 0 {
		return nil, 0, 0, false, nil
	}
	loadSkew := calcLoadSkewByMoments(loadRateSum, loadRateSumSquares, len(candidates))

	// Unlike the Claude layer, accounts at LoadRate >= 100 stay candidates:
	// the rate counts waiting requests and may use LoadFactor, so the real
	// slot (Concurrency) can still be free. The slot acquisition decides.
	sortAndShuffleOpenAICandidates(candidates, sessionStatuses)

	// hadFresh latches once a candidate passed both quota guard and session
	// limit checks: a busy tier waits instead of falling through to a lower
	// priority, while a session-full tier lets lower-priority tiers serve.
	group := s.service.openAIMarketGroupFor(ctx, req.GroupID)
	hadFresh := false
	raceRejectedIDs := make(map[int64]struct{})
	for _, candidate := range candidates {
		fresh := s.service.resolveFreshSchedulableOpenAIAccount(ctx, candidate.account, req.RequestedModel)
		if fresh == nil ||
			s.service.shouldRejectNewSessionForHighFiveHourUsage(fresh, time.Now()) ||
			!s.isAccountRequestCompatible(fresh, req) {
			continue
		}
		class, marketSel := s.service.classifyOpenAIMarketCandidate(ctx, fresh, group, req.RequestedModel, true)
		if class == MarketClassExcluded {
			continue
		}
		result, acquireErr := s.service.tryAcquireOpenAIAccountSlot(ctx, fresh, marketSel)
		if acquireErr != nil {
			hadFresh = true
			return nil, len(candidates), loadSkew, hadFresh, acquireErr
		}
		if result != nil && result.Acquired {
			if !s.service.CheckAndRegisterOpenAISession(ctx, fresh, req.SessionHash) {
				if result.ReleaseFunc != nil {
					result.ReleaseFunc()
				}
				raceRejectedIDs[fresh.ID] = struct{}{}
				if recordSessionLimited != nil {
					recordSessionLimited(fresh)
				}
				continue
			}
			hadFresh = true
			if req.SessionHash != "" {
				_ = s.bindStickySession(ctx, req, fresh.ID)
			}
			_, statusKnown := sessionStatuses[fresh.ID]
			newlyRegistered := statusKnown && !sessionStatuses[fresh.ID].HasSession && isOpenAISessionLimitActive(fresh, req.SessionHash)
			return &AccountSelectionResult{
				Account:                     fresh,
				Acquired:                    true,
				ReleaseFunc:                 result.ReleaseFunc,
				SessionLimitSessionHash:     strings.TrimSpace(req.SessionHash),
				SessionLimitNewlyRegistered: newlyRegistered,
				Market:                      marketSel,
			}, len(candidates), loadSkew, hadFresh, nil
		}
		hadFresh = true
	}

	if !allowWaitPlan {
		return nil, len(candidates), loadSkew, hadFresh, nil
	}

	cfg := s.service.schedulingConfig()
	// WaitPlan.MaxConcurrency 使用 Concurrency（非 EffectiveLoadFactor），因为 WaitPlan 控制的是 Redis 实际并发槽位等待。
	for _, candidate := range candidates {
		fresh := s.service.resolveFreshSchedulableOpenAIAccount(ctx, candidate.account, req.RequestedModel)
		if fresh == nil ||
			s.service.shouldRejectNewSessionForHighFiveHourUsage(fresh, time.Now()) ||
			!s.isAccountRequestCompatible(fresh, req) {
			continue
		}
		if _, rejected := raceRejectedIDs[fresh.ID]; rejected {
			continue
		}
		if isOpenAISessionFullForSession(fresh, req.SessionHash, sessionStatuses) {
			if recordSessionLimited != nil {
				recordSessionLimited(fresh)
			}
			continue
		}
		class, marketSel := s.service.classifyOpenAIMarketCandidate(ctx, fresh, group, req.RequestedModel, true)
		if class == MarketClassExcluded {
			continue
		}
		hadFresh = true
		maxConc := fresh.Concurrency
		if marketSel != nil {
			maxConc = marketSel.Concurrency
		}
		return &AccountSelectionResult{
			Account:                   fresh,
			SessionLimitCheckRequired: isOpenAISessionLimitActive(fresh, req.SessionHash),
			SessionLimitSessionHash:   strings.TrimSpace(req.SessionHash),
			Market:                    marketSel,
			WaitPlan: &AccountWaitPlan{
				AccountID:      fresh.ID,
				MaxConcurrency: maxConc,
				Timeout:        cfg.FallbackWaitTimeout,
				MaxWaiting:     cfg.FallbackMaxWaiting,
				Market:         marketSel,
			},
		}, len(candidates), loadSkew, hadFresh, nil
	}

	return nil, len(candidates), loadSkew, hadFresh, nil
}

func (s *defaultOpenAIAccountScheduler) isAccountRequestCompatible(account *Account, req OpenAIAccountScheduleRequest) bool {
	if account == nil || !accountMatchesRequiredCapability(account, req) {
		return false
	}
	if !account.AllowsClientOS(req.ClientOSFamily) {
		return false
	}
	return s.isAccountTransportCompatible(account, req.RequiredTransport)
}

// accountMatchesRequiredCapability checks the account type and protocol
// constraints of a schedule request.
func accountMatchesRequiredCapability(account *Account, req OpenAIAccountScheduleRequest) bool {
	if req.RequiredAccountType != "" && account.Type != req.RequiredAccountType {
		return false
	}
	if req.RequireCodexNativeImage && !account.IsOpenAICodexNativeImageCapable() {
		return false
	}
	return true
}

func (s *defaultOpenAIAccountScheduler) isAccountTransportCompatible(account *Account, requiredTransport OpenAIUpstreamTransport) bool {
	// HTTP 入站可回退到 HTTP 线路，不需要在账号选择阶段做传输协议强过滤。
	if requiredTransport == OpenAIUpstreamTransportAny || requiredTransport == OpenAIUpstreamTransportHTTPSSE {
		return true
	}
	if s == nil || s.service == nil || account == nil {
		return false
	}
	return s.service.getOpenAIWSProtocolResolver().Resolve(account).Transport == requiredTransport
}

func (s *defaultOpenAIAccountScheduler) ReportSwitch() {
	if s == nil {
		return
	}
	s.metrics.recordSwitch()
}

func (s *defaultOpenAIAccountScheduler) SnapshotMetrics() OpenAIAccountSchedulerMetricsSnapshot {
	if s == nil {
		return OpenAIAccountSchedulerMetricsSnapshot{}
	}

	selectTotal := s.metrics.selectTotal.Load()
	prevHit := s.metrics.stickyPreviousHitTotal.Load()
	sessionHit := s.metrics.stickySessionHitTotal.Load()
	switchTotal := s.metrics.accountSwitchTotal.Load()
	latencyTotal := s.metrics.latencyMsTotal.Load()
	loadSkewTotal := s.metrics.loadSkewMilliTotal.Load()

	snapshot := OpenAIAccountSchedulerMetricsSnapshot{
		SelectTotal:             selectTotal,
		StickyPreviousHitTotal:  prevHit,
		StickySessionHitTotal:   sessionHit,
		StickyUserFallbackTotal: s.metrics.stickyUserFallbackHit.Load(),
		LoadBalanceSelectTotal:  s.metrics.loadBalanceSelectTotal.Load(),
		AccountSwitchTotal:      switchTotal,
		SchedulerLatencyMsTotal: latencyTotal,
	}
	if selectTotal > 0 {
		snapshot.SchedulerLatencyMsAvg = float64(latencyTotal) / float64(selectTotal)
		snapshot.StickyHitRatio = float64(prevHit+sessionHit) / float64(selectTotal)
		snapshot.AccountSwitchRate = float64(switchTotal) / float64(selectTotal)
		snapshot.LoadSkewAvg = float64(loadSkewTotal) / 1000 / float64(selectTotal)
	}
	return snapshot
}

func (s *OpenAIGatewayService) getOpenAIAccountScheduler() OpenAIAccountScheduler {
	if s == nil {
		return nil
	}
	s.openaiSchedulerOnce.Do(func() {
		if s.openaiScheduler == nil {
			s.openaiScheduler = newDefaultOpenAIAccountScheduler(s)
		}
	})
	return s.openaiScheduler
}

func (s *OpenAIGatewayService) SelectAccountWithScheduler(
	ctx context.Context,
	groupID *int64,
	previousResponseID string,
	sessionHash string,
	requestedModel string,
	excludedIDs map[int64]struct{},
	requiredTransport OpenAIUpstreamTransport,
) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
	return s.selectAccountWithScheduler(ctx, groupID, 0, false, previousResponseID, sessionHash, requestedModel, excludedIDs, requiredTransport)
}

// SelectChatGPTOAuthAccount filters native Chat account type before
// scheduling acquires a slot or confirms a sticky (native Codex Images use
// SelectCodexNativeImageAccount). Responses continues
// to use the generic selector and may use either OAuth or API-key accounts.
func (s *OpenAIGatewayService) SelectChatGPTOAuthAccount(
	ctx context.Context,
	groupID *int64,
	sessionHash string,
	requestedModel string,
) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
	scheduler := s.getOpenAIAccountScheduler()
	if scheduler == nil {
		return nil, OpenAIAccountScheduleDecision{}, ErrNoAvailableAccounts
	}
	selection, decision, err := scheduler.Select(ctx, OpenAIAccountScheduleRequest{
		GroupID: groupID, SessionHash: sessionHash, RequestedModel: requestedModel,
		RequiredAccountType: AccountTypeOAuth, RequiredTransport: OpenAIUpstreamTransportHTTPSSE,
	})
	selection, err = rejectOpenAISelectionDeniedForRequest(ctx, selection, err)
	if err != nil || selection == nil || selection.Account == nil || !selection.Account.IsOpenAIOAuth() {
		// Retain a defensive ownership boundary for custom schedulers and
		// selections returned alongside an error; rejected reservations are ours.
		if selection != nil && selection.ReleaseFunc != nil {
			selection.ReleaseFunc()
		}
		if err == nil {
			err = ErrNoAvailableAccounts
		}
		return nil, decision, err
	}
	return selection, decision, nil
}

// SelectCodexNativeImageAccount selects an account for native Codex image
// requests: an OpenAI OAuth account, or a Codex native relay API key that
// forwards the request to another Gateway. It calls the scheduler directly;
// the legacy load-aware fallback does not know this capability.
func (s *OpenAIGatewayService) SelectCodexNativeImageAccount(
	ctx context.Context,
	groupID *int64,
	requestedModel string,
	excludedIDs map[int64]struct{},
) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
	scheduler := s.getOpenAIAccountScheduler()
	if scheduler == nil {
		return nil, OpenAIAccountScheduleDecision{}, ErrNoAvailableAccounts
	}
	selection, decision, err := scheduler.Select(ctx, OpenAIAccountScheduleRequest{
		GroupID: groupID, RequestedModel: requestedModel,
		RequireCodexNativeImage: true, RequiredTransport: OpenAIUpstreamTransportHTTPSSE,
		ExcludedIDs: excludedIDs,
	})
	selection, err = rejectOpenAISelectionDeniedForRequest(ctx, selection, err)
	if err != nil || selection == nil || selection.Account == nil || !selection.Account.IsOpenAICodexNativeImageCapable() {
		if selection != nil && selection.ReleaseFunc != nil {
			selection.ReleaseFunc()
		}
		if err == nil {
			err = ErrNoAvailableAccounts
		}
		return nil, decision, err
	}
	return selection, decision, nil
}

func (s *OpenAIGatewayService) SelectAccountWithSchedulerForUser(
	ctx context.Context,
	groupID *int64,
	userID int64,
	previousResponseID string,
	sessionHash string,
	requestedModel string,
	excludedIDs map[int64]struct{},
	requiredTransport OpenAIUpstreamTransport,
) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
	return s.selectAccountWithScheduler(ctx, groupID, userID, true, previousResponseID, sessionHash, requestedModel, excludedIDs, requiredTransport)
}

func (s *OpenAIGatewayService) selectAccountWithScheduler(
	ctx context.Context,
	groupID *int64,
	userID int64,
	useUserScope bool,
	previousResponseID string,
	sessionHash string,
	requestedModel string,
	excludedIDs map[int64]struct{},
	requiredTransport OpenAIUpstreamTransport,
) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
	decision := OpenAIAccountScheduleDecision{}
	scheduler := s.getOpenAIAccountScheduler()
	if scheduler == nil {
		selection, err := s.SelectAccountWithLoadAwareness(ctx, groupID, sessionHash, requestedModel, excludedIDs)
		decision.Layer = openAIAccountScheduleLayerLoadBalance
		selection, err = rejectOpenAISelectionDeniedForRequest(ctx, selection, err)
		return selection, decision, err
	}

	var stickyAccountID int64
	if sessionHash != "" && s.cache != nil {
		if accountID, err := s.getStickySessionAccountID(ctx, groupID, sessionHash); err == nil && accountID > 0 {
			stickyAccountID = accountID
		}
	}

	selection, decision, err := scheduler.Select(ctx, OpenAIAccountScheduleRequest{
		GroupID:            groupID,
		UserID:             userID,
		UseUserScope:       useUserScope,
		SessionHash:        sessionHash,
		StickyAccountID:    stickyAccountID,
		PreviousResponseID: previousResponseID,
		RequestedModel:     requestedModel,
		RequiredTransport:  requiredTransport,
		ExcludedIDs:        excludedIDs,
	})
	selection, err = rejectOpenAISelectionDeniedForRequest(ctx, selection, err)
	return selection, decision, err
}

// rejectOpenAISelectionDeniedForRequest is the shared last line of defense for
// every scheduler entry (custom schedulers included): a selection of an
// account denied for this request is released and turned into the generic
// ErrNoAvailableAccounts, and a selection returned together with an error is
// released and dropped. The default scheduler already filters candidates.
func rejectOpenAISelectionDeniedForRequest(ctx context.Context, selection *AccountSelectionResult, err error) (*AccountSelectionResult, error) {
	if err != nil {
		// A selection returned alongside an error is never handed to the
		// caller: release its reservation here, exactly once.
		if selection != nil && selection.ReleaseFunc != nil {
			selection.ReleaseFunc()
		}
		return nil, err
	}
	if selection == nil || selection.Account == nil {
		return selection, nil
	}
	if accountAllowsUser(ctx, selection.Account) {
		return selection, nil
	}
	if selection.ReleaseFunc != nil {
		selection.ReleaseFunc()
	}
	denyReason := AccountDenyReason(ctx, selection.Account.ID)
	if denyReason == "" {
		denyReason = "allowlist_required"
	}
	logger.FromContext(ctx).Warn("openai.scheduler_selected_denied_account",
		zap.Int64("account_id", selection.Account.ID),
		zap.String("deny_reason", denyReason))
	return nil, ErrNoAvailableAccounts
}

func (s *OpenAIGatewayService) RecordOpenAIAccountSwitch() {
	scheduler := s.getOpenAIAccountScheduler()
	if scheduler == nil {
		return
	}
	scheduler.ReportSwitch()
}

func (s *OpenAIGatewayService) SnapshotOpenAIAccountSchedulerMetrics() OpenAIAccountSchedulerMetricsSnapshot {
	scheduler := s.getOpenAIAccountScheduler()
	if scheduler == nil {
		return OpenAIAccountSchedulerMetricsSnapshot{}
	}
	return scheduler.SnapshotMetrics()
}

func (s *OpenAIGatewayService) openAIWSSessionStickyTTL() time.Duration {
	if s != nil && s.cfg != nil && s.cfg.Gateway.OpenAIWS.StickySessionTTLSeconds > 0 {
		ttl := time.Duration(s.cfg.Gateway.OpenAIWS.StickySessionTTLSeconds) * time.Second
		if ttl > openaiStickySessionTTL {
			return openaiStickySessionTTL
		}
		return ttl
	}
	return openaiStickySessionTTL
}

func calcLoadSkewByMoments(sum float64, sumSquares float64, count int) float64 {
	if count <= 1 {
		return 0
	}
	mean := sum / float64(count)
	variance := sumSquares/float64(count) - mean*mean
	if variance < 0 {
		variance = 0
	}
	return math.Sqrt(variance)
}
