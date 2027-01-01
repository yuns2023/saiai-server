package service

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/grok"
	"github.com/Wei-Shaw/sub2api/internal/pkg/httpclient"
)

// Grok gateway sticky TTLs, retry limits, and streaming/drain bounds.
const (
	GrokStickyPendingTTL       = 120 * time.Second
	GrokStickyConfirmedTTL     = 3600 * time.Second // capped at 1h
	GrokMaxCandidateAccounts   = 3
	GrokMaxHTTPAttempts        = 4
	GrokMaxUpstreamLifetime    = 20 * time.Minute
	GrokStreamIdleTimeout      = 180 * time.Second
	GrokResponseHeaderTimeout  = 60 * time.Second
	GrokControlTimeout         = 30 * time.Second
	GrokDrainMaxDuration       = 30 * time.Second
	GrokDrainIdleTimeout       = 10 * time.Second
	GrokDrainMaxBytes          = 16 << 20 // 16 MiB
	GrokDownstreamWriteTimeout = 30 * time.Second
	GrokDefaultRateLimitWait   = 60 * time.Second
	GrokMaxRateLimitWait       = time.Hour
	GrokLockHeldRetryDelay     = 200 * time.Millisecond
	GrokDefaultSlotTTL         = 15 * time.Minute
	GrokMinRequestBudget       = 30 * time.Second
)

// GrokStickyClaimStatus reports the atomic outcome of a sticky claim.
type GrokStickyClaimStatus string

const (
	GrokStickyClaimConfirmed GrokStickyClaimStatus = "confirmed"
	GrokStickyClaimPending   GrokStickyClaimStatus = "pending"
	GrokStickyClaimClaimed   GrokStickyClaimStatus = "claimed"
)

// GrokStickyClaimResult is returned by ClaimPendingNX and ReplaceStaleConfirmedIfAccount.
type GrokStickyClaimResult struct {
	Status     GrokStickyClaimStatus
	AccountID  int64
	OwnerToken string
}

// GrokStickyStore is the dedicated Redis atomic sticky store for the Grok gateway.
type GrokStickyStore interface {
	ClaimPendingNX(ctx context.Context, groupID int64, stickyKey string, accountID int64, ownerToken string, ttl time.Duration) (GrokStickyClaimResult, error)
	ConfirmIfOwner(ctx context.Context, groupID int64, stickyKey string, accountID int64, ownerToken string, ttl time.Duration) (bool, error)
	ClearIfOwner(ctx context.Context, groupID int64, stickyKey string, accountID int64, ownerToken string) (bool, error)
	ClearForAccount(ctx context.Context, groupID int64, stickyKey string, accountID int64) (bool, error)
	ReplaceStaleConfirmedIfAccount(ctx context.Context, groupID int64, stickyKey string, staleAccountID, newAccountID int64, newOwnerToken string, pendingTTL time.Duration) (GrokStickyClaimResult, error)
}

// GrokGatewayError carries an HTTP status, error type, and safe message (or
// passthrough body/headers for protocol statuses like 426 Upgrade Required).
type GrokGatewayError struct {
	Status      int
	Type        string
	Message     string
	ContentType string
	RawBody     []byte
	Headers     http.Header
	NoRetry     bool
	UserLimit   bool
}

func (e *GrokGatewayError) Error() string {
	if e == nil {
		return "<nil>"
	}
	return fmt.Sprintf("grok gateway %d %s: %s", e.Status, e.Type, e.Message)
}

func newGrokGatewayError(status int, errType, msg string) *GrokGatewayError {
	return &GrokGatewayError{Status: status, Type: errType, Message: msg}
}

// GrokInferenceRequest contains all validated inputs for POST /grok/v1/{responses,chat/completions,messages}.
type GrokInferenceRequest struct {
	EndpointKind      grok.EndpointKind
	InboundEndpoint   string
	UpstreamPath      string
	APIKey            *APIKey
	User              *User
	Subscription      *UserSubscription
	GroupID           int64
	RawBody           []byte
	WireBodyBytes     int64
	DecodedBodyBytes  int64
	Headers           http.Header
	UserAgent         string
	IPAddress         string
	ClientAttestation *int16
	RequestedModel    string
	ReasoningEffort   string
	StickyKey         string
	RequestID         string
	PayloadHash       string
	RequestDeadline   time.Time
	StartTime         time.Time
	Writer            http.ResponseWriter
	SetWriteDeadline  func(deadline time.Time)
	Flush             func()
	ReleaseUserSlot   func()
}

// GrokControlRequest contains validated inputs for GET /grok/v1/{settings,models,models-v2,storage/limits}.
type GrokControlRequest struct {
	InboundEndpoint string
	UpstreamPath    string
	APIKey          *APIKey
	User            *User
	Subscription    *UserSubscription
	GroupID         int64
	Headers         http.Header
	RequestID       string
	RequestDeadline time.Time
}

// GrokGatewayService executes Grok subscription proxy inference and control-plane
// routing, multi-user header hygiene, sticky routing, token refresh retry, 429
// rate-limit failover, 426 passthrough, SSE/JSON usage extraction, and billing.
type GrokGatewayService struct {
	accountRepo           AccountRepository
	groupRepo             GroupRepository
	proxyRepo             ProxyRepository
	usageLogRepo          UsageLogRepository
	usageBillingRepo      UsageBillingRepository
	userRepo              UserRepository
	userSubRepo           UserSubscriptionRepository
	userGroupRateRepo     UserGroupRateRepository
	schedulerSnapshot     *SchedulerSnapshotService
	concurrencyService    *ConcurrencyService
	billingService        *BillingService
	billingCacheService   *BillingCacheService
	deferredService       *DeferredService
	oauthService          *GrokOAuthService
	stickyStore           GrokStickyStore
	controlCache          *GrokControlCache
	apiKeyService         *APIKeyService
	cfg                   *config.Config
	userGroupRateResolver *userGroupRateResolver
	market                *MarketRuntime

	chatProxyBaseURL  string
	nowFunc           func() time.Time
	streamIdleTimeout time.Duration
	drainMaxDuration  time.Duration
	drainIdleTimeout  time.Duration
}

// NewGrokGatewayService constructs GrokGatewayService.
func NewGrokGatewayService(
	accountRepo AccountRepository,
	groupRepo GroupRepository,
	proxyRepo ProxyRepository,
	usageLogRepo UsageLogRepository,
	usageBillingRepo UsageBillingRepository,
	userRepo UserRepository,
	userSubRepo UserSubscriptionRepository,
	userGroupRateRepo UserGroupRateRepository,
	schedulerSnapshot *SchedulerSnapshotService,
	concurrencyService *ConcurrencyService,
	billingService *BillingService,
	billingCacheService *BillingCacheService,
	deferredService *DeferredService,
	oauthService *GrokOAuthService,
	stickyStore GrokStickyStore,
	controlCache *GrokControlCache,
	apiKeyService *APIKeyService,
	cfg *config.Config,
) *GrokGatewayService {
	var rateResolver *userGroupRateResolver
	if userGroupRateRepo != nil {
		rateResolver = newUserGroupRateResolver(userGroupRateRepo, nil, defaultUserGroupRateCacheTTL, nil, "service.grok_gateway")
	}
	if controlCache == nil {
		controlCache = NewGrokControlCache()
	}
	return &GrokGatewayService{
		accountRepo:           accountRepo,
		groupRepo:             groupRepo,
		proxyRepo:             proxyRepo,
		usageLogRepo:          usageLogRepo,
		usageBillingRepo:      usageBillingRepo,
		userRepo:              userRepo,
		userSubRepo:           userSubRepo,
		userGroupRateRepo:     userGroupRateRepo,
		schedulerSnapshot:     schedulerSnapshot,
		concurrencyService:    concurrencyService,
		billingService:        billingService,
		billingCacheService:   billingCacheService,
		deferredService:       deferredService,
		oauthService:          oauthService,
		stickyStore:           stickyStore,
		controlCache:          controlCache,
		apiKeyService:         apiKeyService,
		cfg:                   cfg,
		userGroupRateResolver: rateResolver,
		chatProxyBaseURL:      grok.ChatProxyBaseURL,
		nowFunc:               func() time.Time { return time.Now().UTC() },
	}
}

// SetMarketRuntime wires the process-wide sharing market runtime.
func (s *GrokGatewayService) SetMarketRuntime(rt *MarketRuntime) {
	if s != nil {
		s.market = rt
	}
}

// HostedAccountSharedBlocked reports whether every live account of the owner's
// exclusive hosted group is authoritatively confirmed as currently shared.
func (s *GrokGatewayService) HostedAccountSharedBlocked(ctx context.Context, apiKey *APIKey, evidence bool) bool {
	if s == nil {
		return false
	}
	return s.market.HostedAccountSharedBlocked(ctx, apiKey, evidence)
}

func (s *GrokGatewayService) isRunModeSimple() bool {
	return s != nil && s.cfg != nil && s.cfg.RunMode == config.RunModeSimple
}

func (s *GrokGatewayService) marketUserGroupRate(ctx context.Context, userID, groupID int64, groupDefault float64) float64 {
	if s != nil && s.userGroupRateResolver != nil {
		return s.userGroupRateResolver.Resolve(ctx, userID, groupID, groupDefault)
	}
	return groupDefault
}

func grokMarketAskGatewayError(err error) *GrokGatewayError {
	var unavailable *MarketAskUnavailableError
	var terminal *MarketAskTerminalError
	switch {
	case errors.Is(err, ErrMarketAskCapMissing):
		return &GrokGatewayError{
			Status:    http.StatusForbidden,
			Type:      MarketCapRequiredType,
			Message:   MarketCapRequiredGatewayMessage,
			NoRetry:   true,
			UserLimit: true,
		}
	case errors.Is(err, ErrMarketNoSellerUnderCap):
		return &GrokGatewayError{
			Status:    http.StatusServiceUnavailable,
			Type:      MarketNoSellerUnderCapType,
			Message:   MarketNoSellerUnderCapMessage,
			NoRetry:   true,
			UserLimit: true,
		}
	case errors.Is(err, ErrMarketAskQueueFull):
		return newGrokGatewayError(http.StatusTooManyRequests, "rate_limit_error", "Too many pending requests, please retry later")
	case errors.As(err, &terminal):
		if terminal.CapRequired() {
			return &GrokGatewayError{
				Status:    http.StatusForbidden,
				Type:      MarketCapRequiredType,
				Message:   MarketCapRequiredGatewayMessage,
				NoRetry:   true,
				UserLimit: true,
			}
		}
		errType, msg, noRetry := MarketAskReasonAnswer(terminal.Reason)
		return &GrokGatewayError{
			Status:    http.StatusServiceUnavailable,
			Type:      errType,
			Message:   msg,
			NoRetry:   noRetry,
			UserLimit: MarketAskReasonIsProductRefusal(terminal.Reason),
		}
	case errors.As(err, &unavailable):
		errType, msg, noRetry := MarketAskReasonAnswer(unavailable.Reason)
		return &GrokGatewayError{
			Status:    http.StatusServiceUnavailable,
			Type:      errType,
			Message:   msg,
			NoRetry:   noRetry,
			UserLimit: MarketAskReasonIsProductRefusal(unavailable.Reason),
		}
	default:
		return newGrokGatewayError(http.StatusServiceUnavailable, "api_error", "No available Grok accounts")
	}
}

// SetChatProxyBaseURLForTest overrides the upstream Grok chat proxy base URL for mock tests.
func (s *GrokGatewayService) SetChatProxyBaseURLForTest(baseURL string) {
	if s != nil && strings.TrimSpace(baseURL) != "" {
		s.chatProxyBaseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	}
}

func (s *GrokGatewayService) now() time.Time {
	if s != nil && s.nowFunc != nil {
		return s.nowFunc()
	}
	return time.Now().UTC()
}

func (s *GrokGatewayService) baseURL() string {
	if s != nil && s.chatProxyBaseURL != "" {
		return s.chatProxyBaseURL
	}
	return grok.ChatProxyBaseURL
}

func (s *GrokGatewayService) refreshWindow() time.Duration {
	if s != nil && s.oauthService != nil {
		return s.oauthService.refreshWindow()
	}
	return GrokMaxRefreshWindow
}

func (s *GrokGatewayService) streamIdleDur() time.Duration {
	if s != nil && s.streamIdleTimeout > 0 {
		return s.streamIdleTimeout
	}
	return GrokStreamIdleTimeout
}

func (s *GrokGatewayService) drainMaxDur() time.Duration {
	if s != nil && s.drainMaxDuration > 0 {
		return s.drainMaxDuration
	}
	return GrokDrainMaxDuration
}

func (s *GrokGatewayService) drainIdleDur() time.Duration {
	if s != nil && s.drainIdleTimeout > 0 {
		return s.drainIdleTimeout
	}
	return GrokDrainIdleTimeout
}

func (s *GrokGatewayService) checkGatewayStillEnabled() error {
	if !domain.GrokGatewayEnabled() {
		return newGrokGatewayError(http.StatusNotFound, "not_found_error", "Grok gateway is disabled")
	}
	return nil
}

// ComputeGrokRequestDeadline computes the request deadline bound to the
// concurrency slot TTL.
func ComputeGrokRequestDeadline(slotAcquiredAt time.Time, cfg *config.Config) (time.Time, bool) {
	slotTTL := GrokDefaultSlotTTL
	if cfg != nil && cfg.Gateway.ConcurrencySlotTTLMinutes > 0 {
		slotTTL = time.Duration(cfg.Gateway.ConcurrencySlotTTLMinutes) * time.Minute
	}
	safetyMargin := 2 * time.Minute
	if third := slotTTL / 3; third < safetyMargin {
		safetyMargin = third
	}
	budget := slotTTL - safetyMargin
	if budget < GrokMinRequestBudget {
		return time.Time{}, false
	}
	if budget > GrokMaxUpstreamLifetime {
		budget = GrokMaxUpstreamLifetime
	}
	return slotAcquiredAt.Add(budget), true
}

func grokForbidRedirects(_ *http.Request, _ []*http.Request) error {
	return http.ErrUseLastResponse
}

func (s *GrokGatewayService) newUpstreamHTTPClient(proxyURL string, fixedResponseHeaderTimeout time.Duration) (*http.Client, error) {
	if fixedResponseHeaderTimeout <= 0 {
		fixedResponseHeaderTimeout = GrokResponseHeaderTimeout
	}
	base, err := httpclient.GetClient(httpclient.Options{
		ProxyURL:              strings.TrimSpace(proxyURL),
		Timeout:               0,
		ResponseHeaderTimeout: fixedResponseHeaderTimeout,
	})
	if err != nil {
		return nil, err
	}
	return &http.Client{
		Transport:     base.Transport,
		CheckRedirect: grokForbidRedirects,
	}, nil
}

func (s *GrokGatewayService) resolveStrictAccountProxyURL(ctx context.Context, account *Account) (string, error) {
	if account == nil {
		return "", newGrokGatewayError(http.StatusServiceUnavailable, "api_error", "Upstream account unavailable")
	}
	if account.ProxyID == nil || *account.ProxyID <= 0 {
		if account.SelfOnboarded {
			return "", ErrAccountProxyRequired
		}
		return "", nil
	}
	if s.proxyRepo == nil {
		return "", ErrAccountProxyRequired
	}
	p, err := s.proxyRepo.GetByID(ctx, *account.ProxyID)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return "", err
		}
		return "", ErrAccountProxyRequired
	}
	if p == nil || !p.IsActive() || strings.TrimSpace(p.Host) == "" {
		return "", ErrAccountProxyRequired
	}
	proxyURL := strings.TrimSpace(p.URL())
	if proxyURL == "" {
		return "", ErrAccountProxyRequired
	}
	return proxyURL, nil
}

func (s *GrokGatewayService) listRawSchedulableAccounts(ctx context.Context, groupID int64) ([]Account, error) {
	if s.schedulerSnapshot != nil {
		gid := groupID
		raw, _, err := s.schedulerSnapshot.ListSchedulableAccounts(ctx, &gid, PlatformGrok, true)
		return raw, err
	}
	if s.accountRepo != nil {
		return s.accountRepo.ListSchedulableByGroupIDAndPlatform(ctx, groupID, PlatformGrok)
	}
	return nil, newGrokGatewayError(http.StatusServiceUnavailable, "api_error", "Scheduler unavailable")
}

func (s *GrokGatewayService) listEligibleCandidates(ctx context.Context, groupID int64, excluded map[int64]struct{}) ([]Account, error) {
	raw, err := s.listRawSchedulableAccounts(ctx, groupID)
	if err != nil {
		return nil, err
	}

	now := s.now()
	candidates := make([]Account, 0, len(raw))
	for i := range raw {
		acc := raw[i]
		if _, skip := excluded[acc.ID]; skip {
			continue
		}
		if !acc.isGrokSchedulableAt(now) {
			continue
		}
		if !accountBelongsToAdminGroup(&acc, groupID) {
			continue
		}
		if !accountAllowsUser(ctx, &acc) {
			continue
		}
		candidates = append(candidates, acc)
	}
	if len(candidates) <= 1 {
		return candidates, nil
	}
	s.sortCandidatesByLoad(ctx, candidates)
	return candidates, nil
}

func (s *GrokGatewayService) listMarketInferenceCandidates(
	ctx context.Context,
	req *GrokInferenceRequest,
	excluded map[int64]struct{},
) ([]Account, map[int64]*MarketSelection, error) {
	group := req.APIKey.Group
	if group == nil || (!group.MarketTier && s.market == nil) {
		cands, err := s.listEligibleCandidates(ctx, req.GroupID, excluded)
		return cands, nil, err
	}

	dispatch := marketDispatchFromContext(ctx)
	pricingFn := StandardMarketModelPricingFunc(s.billingService)
	priceCheck := func() bool {
		_, ok := CachedMultiPlatformMarketPrice(ctx, dispatch, group, req.RequestedModel, pricingFn, s.marketUserGroupRate)
		return ok
	}
	modelRateZero := func() bool {
		return MultiPlatformAskModelRateZero(dispatch, group, req.RequestedModel)
	}

	if group.IsMarketAsk() {
		if s.isRunModeSimple() {
			return nil, nil, newGrokGatewayError(http.StatusServiceUnavailable, "api_error", "No available Grok accounts")
		}
		capRate, err := s.market.CheckMultiPlatformAskGates(ctx, group, req.RequestedModel, priceCheck, modelRateZero)
		if err != nil {
			return nil, nil, grokMarketAskGatewayError(err)
		}
		raw, err := s.listRawSchedulableAccounts(ctx, req.GroupID)
		if err != nil {
			return nil, nil, newGrokGatewayError(http.StatusServiceUnavailable, "api_error", "Failed to list available accounts")
		}
		now := s.now()
		underCap := false
		askCands := make([]*MultiPlatformAskCandidate, 0, len(raw))
		plainPtrs := make([]*Account, 0, len(raw))
		for i := range raw {
			acc := &raw[i]
			snapshotAsk, listedHere := marketAskSellerQuote(acc, group.ID)
			var listingOwner int64
			if acc.MarketListing != nil {
				listingOwner = acc.MarketListing.OwnerUserID
			}
			sellerActive := MarketAskSellerActive(acc, listingOwner, now) &&
				!marketAskSeenInactive(ctx, acc.ID) &&
				!s.market.isInactiveListed(acc.ID)
			if !sellerActive {
				continue
			}
			if listedHere || s.market.marketAccountListed(acc) {
				seen, seenOK := marketAskSeenAsk(ctx, acc.ID)
				switch {
				case seenOK:
					if !seen.GreaterThan(*capRate) {
						underCap = true
					}
				case !listedHere || snapshotAsk == nil:
					underCap = true
				case !snapshotAsk.GreaterThan(*capRate):
					underCap = true
				}
			}
			if _, skip := excluded[acc.ID]; skip {
				continue
			}
			if !acc.isGrokSchedulableAt(now) || !accountAllowsUser(ctx, acc) {
				continue
			}
			class, sel := s.market.ClassifyMultiPlatformCandidate(ctx, s.isRunModeSimple(), acc, group, true, priceCheck)
			if class != MarketClassBuyer || sel == nil || sel.Ask == nil || sel.Ask.GreaterThan(*capRate) {
				continue
			}
			if seen, ok := marketAskSeenAsk(ctx, acc.ID); ok && seen.GreaterThan(*capRate) {
				continue
			}
			askCands = append(askCands, &MultiPlatformAskCandidate{
				Account:   acc,
				Selection: sel,
				Ask:       *sel.Ask,
			})
			plainPtrs = append(plainPtrs, acc)
		}
		if len(askCands) == 0 {
			if s.market.ConfirmMultiPlatformNoSellerUnderCap(ctx, group, *capRate, underCap) {
				return nil, nil, grokMarketAskGatewayError(ErrMarketNoSellerUnderCap)
			}
			return nil, nil, newGrokGatewayError(http.StatusServiceUnavailable, "api_error", "No available Grok accounts")
		}
		if s.concurrencyService != nil {
			loadReq := make([]AccountWithConcurrency, len(askCands))
			for i, c := range askCands {
				loadReq[i] = AccountWithConcurrency{ID: c.Account.ID, MaxConcurrency: c.Account.EffectiveLoadFactor()}
			}
			if loadMap, lErr := s.concurrencyService.GetAccountsLoadBatch(ctx, loadReq); lErr == nil && loadMap != nil {
				s.market.AdjustMultiPlatformBuyerLoads(ctx, s.concurrencyService, group, plainPtrs, loadMap)
				for _, c := range askCands {
					if info := loadMap[c.Account.ID]; info != nil {
						c.LoadRate, c.Waiting, c.LoadKnown = info.LoadRate, info.WaitingCount, true
					}
				}
			}
		}
		RankMultiPlatformAskCandidates(askCands)
		ordered := make([]Account, len(askCands))
		selections := make(map[int64]*MarketSelection, len(askCands))
		for i, c := range askCands {
			ordered[i] = *c.Account
			selections[c.Account.ID] = c.Selection
		}
		return ordered, selections, nil
	}

	raw, err := s.listRawSchedulableAccounts(ctx, req.GroupID)
	if err != nil {
		return nil, nil, newGrokGatewayError(http.StatusServiceUnavailable, "api_error", "Failed to list available accounts")
	}
	now := s.now()
	candidates := make([]Account, 0, len(raw))
	selections := make(map[int64]*MarketSelection, len(raw))
	for i := range raw {
		acc := raw[i]
		if _, skip := excluded[acc.ID]; skip {
			continue
		}
		if !acc.isGrokSchedulableAt(now) {
			continue
		}
		if !accountAllowsUser(ctx, &acc) {
			continue
		}
		class, sel := s.market.ClassifyMultiPlatformCandidate(ctx, s.isRunModeSimple(), &acc, group, true, priceCheck)
		if class == MarketClassExcluded {
			continue
		}
		if class == MarketClassNone && !accountBelongsToAdminGroup(&acc, req.GroupID) {
			continue
		}
		candidates = append(candidates, acc)
		if sel != nil {
			selections[acc.ID] = sel
		}
	}
	if len(candidates) > 1 {
		s.sortCandidatesByLoadForGroup(ctx, group, candidates)
	}
	return candidates, selections, nil
}

func (s *GrokGatewayService) listControlCandidates(ctx context.Context, group *Group, groupID int64, excluded map[int64]struct{}) ([]Account, error) {
	if group == nil || (!group.MarketTier && s.market == nil) {
		return s.listEligibleCandidates(ctx, groupID, excluded)
	}
	raw, err := s.listRawSchedulableAccounts(ctx, groupID)
	if err != nil {
		return nil, err
	}
	now := s.now()
	candidates := make([]Account, 0, len(raw))
	for i := range raw {
		acc := raw[i]
		if _, skip := excluded[acc.ID]; skip {
			continue
		}
		if !acc.isGrokSchedulableAt(now) {
			continue
		}
		if !accountAllowsUser(ctx, &acc) {
			continue
		}
		if !s.market.IsMultiPlatformControlCandidate(&acc, group) {
			continue
		}
		candidates = append(candidates, acc)
	}
	if len(candidates) > 1 {
		s.sortCandidatesByLoadForGroup(ctx, group, candidates)
	}
	return candidates, nil
}

func (s *GrokGatewayService) sortCandidatesByLoadForGroup(ctx context.Context, group *Group, candidates []Account) {
	loadByID := make(map[int64]int, len(candidates))
	if s.concurrencyService != nil {
		req := make([]AccountWithConcurrency, len(candidates))
		ptrs := make([]*Account, len(candidates))
		for i := range candidates {
			req[i] = AccountWithConcurrency{ID: candidates[i].ID, MaxConcurrency: candidates[i].EffectiveLoadFactor()}
			ptrs[i] = &candidates[i]
		}
		if batch, err := s.concurrencyService.GetAccountsLoadBatch(ctx, req); err == nil {
			if group != nil && group.MarketTier && s.market != nil {
				s.market.AdjustMultiPlatformBuyerLoads(ctx, s.concurrencyService, group, ptrs, batch)
			}
			for id, info := range batch {
				if info != nil {
					loadByID[id] = info.LoadRate
				}
			}
		}
	}
	for i := len(candidates) - 1; i > 0; i-- {
		j := cryptoRandIntn(i + 1)
		candidates[i], candidates[j] = candidates[j], candidates[i]
	}
	slices.SortStableFunc(candidates, func(a, b Account) int {
		return cmp.Compare(loadByID[a.ID], loadByID[b.ID])
	})
}

func (s *GrokGatewayService) sortCandidatesByLoad(ctx context.Context, candidates []Account) {
	loadByID := make(map[int64]int, len(candidates))
	if s.concurrencyService != nil {
		req := make([]AccountWithConcurrency, len(candidates))
		for i, acc := range candidates {
			req[i] = AccountWithConcurrency{ID: acc.ID, MaxConcurrency: acc.EffectiveLoadFactor()}
		}
		if batch, err := s.concurrencyService.GetAccountsLoadBatch(ctx, req); err == nil {
			for id, info := range batch {
				if info != nil {
					loadByID[id] = info.LoadRate
				}
			}
		}
	}
	for i := len(candidates) - 1; i > 0; i-- {
		j := cryptoRandIntn(i + 1)
		candidates[i], candidates[j] = candidates[j], candidates[i]
	}
	slices.SortStableFunc(candidates, func(a, b Account) int {
		return cmp.Compare(loadByID[a.ID], loadByID[b.ID])
	})
}

func (s *GrokGatewayService) verifyAuthoritativeAccount(ctx context.Context, accountID, groupID int64) (*Account, string, error) {
	return s.verifyAuthoritativeAccountForMode(ctx, accountID, groupID, false, false)
}

func (s *GrokGatewayService) verifyAuthoritativeAccountForMode(ctx context.Context, accountID, groupID int64, allowMarket, controlPath bool) (*Account, string, error) {
	if s.accountRepo == nil {
		return nil, "", ErrAccountNotFound
	}
	fresh, err := s.accountRepo.GetByID(ctx, accountID)
	if err != nil {
		return nil, "", err
	}
	if fresh == nil || fresh.Type != AccountTypeOAuth || !IsGrokAccountUsable(fresh.Platform, fresh.Credentials) {
		return nil, "", ErrGrokAccountNotManageable
	}
	if !fresh.isGrokSchedulableAt(s.now()) {
		return nil, "", ErrGrokAccountNotManageable
	}
	inGroup := accountBelongsToAdminGroup(fresh, groupID)
	if allowMarket {
		inGroup = inGroup || accountBelongsToMarketGroup(fresh, groupID)
	}
	if !inGroup {
		return nil, "", ErrGrokAccountNotManageable
	}
	if controlPath && !allowMarket && s.market != nil && s.market.marketAccountListed(fresh) {
		return nil, "", ErrGrokAccountNotManageable
	}
	if !accountAllowsUser(ctx, fresh) {
		return nil, "", ErrAccountDeniedForRequest
	}
	proxyURL, err := s.resolveStrictAccountProxyURL(ctx, fresh)
	if err != nil {
		return nil, "", err
	}
	return fresh, proxyURL, nil
}

func (s *GrokGatewayService) revalidateRefreshedAccount(ctx context.Context, acc *Account, groupID int64) (string, bool) {
	return s.revalidateRefreshedAccountForMode(ctx, acc, groupID, false)
}

func (s *GrokGatewayService) revalidateRefreshedAccountForMode(ctx context.Context, acc *Account, groupID int64, allowMarket bool) (string, bool) {
	if acc == nil || acc.Type != AccountTypeOAuth || !IsGrokAccountUsable(acc.Platform, acc.Credentials) {
		return "", false
	}
	if !acc.isGrokSchedulableAt(s.now()) {
		return "", false
	}
	inGroup := accountBelongsToAdminGroup(acc, groupID)
	if allowMarket {
		inGroup = inGroup || accountBelongsToMarketGroup(acc, groupID)
	}
	if !inGroup {
		return "", false
	}
	if !accountAllowsUser(ctx, acc) {
		return "", false
	}
	proxyURL, err := s.resolveStrictAccountProxyURL(ctx, acc)
	if err != nil {
		return "", false
	}
	return proxyURL, true
}

func (s *GrokGatewayService) acquireAccountSlot(ctx context.Context, acc *Account) (*AcquireResult, error) {
	if s.concurrencyService == nil {
		return &AcquireResult{Acquired: true, ReleaseFunc: func() {}}, nil
	}
	return s.concurrencyService.AcquireAccountSlot(ctx, acc.ID, acc.Concurrency)
}

func isPermanentGrokRefreshError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrGrokAccountNotManageable) || errors.Is(err, ErrAccountNotFound) {
		return true
	}
	return grok.IsOAuthErrorKind(err, grok.ErrKindAccountAuthRevoked)
}

func (s *GrokGatewayService) maybePreRefresh(ctx context.Context, fresh *Account, proxyURL string, groupID int64, deadline time.Time) (*Account, string, preRefreshOutcome) {
	return s.maybePreRefreshForMode(ctx, fresh, proxyURL, groupID, deadline, false)
}

func (s *GrokGatewayService) maybePreRefreshForMode(ctx context.Context, fresh *Account, proxyURL string, groupID int64, deadline time.Time, allowMarket bool) (*Account, string, preRefreshOutcome) {
	accessToken := strings.TrimSpace(fresh.GetCredential("access_token"))
	expired := isTokenExpired(fresh, s.now())
	needRefresh := accessToken == "" || expired
	if !needRefresh && s.oauthService != nil {
		refresher := NewGrokTokenRefresher(s.oauthService)
		needRefresh = refresher.NeedsRefresh(fresh, s.refreshWindow())
	}
	if !needRefresh {
		return fresh, proxyURL, preRefreshOK
	}
	if s.oauthService == nil {
		if accessToken == "" || expired {
			return nil, "", preRefreshSkipCandidate
		}
		return fresh, proxyURL, preRefreshOK
	}

	source := GrokRefreshBackground
	if accessToken == "" || expired {
		source = GrokRefreshManual
	}
	usedVersion := fresh.GetCredentialAsInt64("_token_version")
	res, err := s.oauthService.RefreshAccount(ctx, fresh.ID, source)
	if err != nil {
		if oauthErr, ok := grok.AsOAuthError(err); ok && oauthErr.Kind == grok.ErrKindAccountAuthRevoked {
			markCtx, markCancel := context.WithTimeout(context.Background(), 5*time.Second)
			s.oauthService.markRevokedIfVersion(markCtx, fresh.ID, usedVersion, oauthErr.SafeMessage)
			markCancel()
		}
		if isPermanentGrokRefreshError(err) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, "", preRefreshSkipCandidate
		}
		if accessToken != "" && !expired {
			return fresh, proxyURL, preRefreshOK
		}
		return nil, "", preRefreshSkipCandidate
	}
	if res == nil {
		return fresh, proxyURL, preRefreshOK
	}
	switch res.Outcome {
	case GrokRefreshOutcomeRefreshed, GrokRefreshOutcomeAlreadyRefreshed:
		if res.Account != nil {
			if newProxy, ok := s.revalidateRefreshedAccountForMode(ctx, res.Account, groupID, allowMarket); ok {
				return res.Account, newProxy, preRefreshOK
			}
			return nil, "", preRefreshSkipCandidate
		}
		if accessToken != "" && !expired {
			return fresh, proxyURL, preRefreshOK
		}
		return nil, "", preRefreshSkipCandidate
	case GrokRefreshOutcomeLockHeld:
		wait := GrokLockHeldRetryDelay
		if rem := time.Until(deadline); rem < wait {
			wait = rem
		}
		if wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, "", preRefreshSkipCandidate
			case <-timer.C:
			}
		}
		if s.accountRepo != nil {
			if reread, rErr := s.accountRepo.GetByID(ctx, fresh.ID); rErr == nil && reread != nil {
				if newProxy, ok := s.revalidateRefreshedAccountForMode(ctx, reread, groupID, allowMarket); ok &&
					strings.TrimSpace(reread.GetCredential("access_token")) != "" && !isTokenExpired(reread, s.now()) {
					return reread, newProxy, preRefreshOK
				}
				if _, ok := s.revalidateRefreshedAccountForMode(ctx, reread, groupID, allowMarket); !ok {
					return nil, "", preRefreshSkipCandidate
				}
			}
		}
		if accessToken != "" && !expired {
			return fresh, proxyURL, preRefreshOK
		}
		return nil, "", preRefreshSkipCandidate
	default:
		return fresh, proxyURL, preRefreshOK
	}
}

// refreshAfter401 triggers ONE GrokRefreshManual refresh for accountID (or
// re-reads DB if another process holds the lock and already rotated the token).
func (s *GrokGatewayService) refreshAfter401(ctx context.Context, fresh *Account, usedVersion int64, groupID int64, deadline time.Time) (*Account, string, bool) {
	return s.refreshAfter401ForMode(ctx, fresh, usedVersion, groupID, deadline, false)
}

func (s *GrokGatewayService) refreshAfter401ForMode(ctx context.Context, fresh *Account, usedVersion int64, groupID int64, deadline time.Time, allowMarket bool) (*Account, string, bool) {
	if s.oauthService == nil || fresh == nil {
		return nil, "", false
	}
	res, err := s.oauthService.RefreshAccount(ctx, fresh.ID, GrokRefreshManual)
	if err != nil {
		if oauthErr, ok := grok.AsOAuthError(err); ok && oauthErr.Kind == grok.ErrKindAccountAuthRevoked {
			markCtx, markCancel := context.WithTimeout(context.Background(), 5*time.Second)
			s.oauthService.markRevokedIfVersion(markCtx, fresh.ID, usedVersion, oauthErr.SafeMessage)
			markCancel()
		}
		return nil, "", false
	}
	if res == nil {
		return nil, "", false
	}
	switch res.Outcome {
	case GrokRefreshOutcomeRefreshed, GrokRefreshOutcomeAlreadyRefreshed:
		if res.Account != nil {
			if newProxy, ok := s.revalidateRefreshedAccountForMode(ctx, res.Account, groupID, allowMarket); ok &&
				strings.TrimSpace(res.Account.GetCredential("access_token")) != "" {
				return res.Account, newProxy, true
			}
		}
		return nil, "", false
	case GrokRefreshOutcomeLockHeld:
		wait := GrokLockHeldRetryDelay
		if rem := time.Until(deadline); rem < wait {
			wait = rem
		}
		if wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, "", false
			case <-timer.C:
			}
		}
		if s.accountRepo != nil {
			if reread, rErr := s.accountRepo.GetByID(ctx, fresh.ID); rErr == nil && reread != nil {
				if reread.GetCredentialAsInt64("_token_version") > usedVersion {
					if newProxy, ok := s.revalidateRefreshedAccountForMode(ctx, reread, groupID, allowMarket); ok &&
						strings.TrimSpace(reread.GetCredential("access_token")) != "" {
						return reread, newProxy, true
					}
				}
			}
		}
		return nil, "", false
	default:
		return nil, "", false
	}
}

func (s *GrokGatewayService) clearStickyForAccount(groupID int64, stickyKey string, accountID int64) {
	if s.stickyStore == nil || stickyKey == "" || accountID <= 0 {
		return
	}
	clearCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = s.stickyStore.ClearForAccount(clearCtx, groupID, stickyKey, accountID)
}

func (s *GrokGatewayService) markAccountRateLimited(accountID int64, retryAfterHeader string, errBody []byte) time.Duration {
	cooldown := parseGrokRetryAfter(retryAfterHeader, errBody, s.now())
	if s.accountRepo != nil && accountID > 0 {
		markCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := s.accountRepo.SetRateLimited(markCtx, accountID, s.now().Add(cooldown)); err != nil {
			slog.Warn("grok_gateway.set_rate_limited_failed", "account_id", accountID, "error", err)
		}
	}
	return cooldown
}

// HandleInference handles POST /grok/v1/{responses,chat/completions,messages}.
func (s *GrokGatewayService) HandleInference(ctx context.Context, req *GrokInferenceRequest) error {
	if err := s.checkGatewayStillEnabled(); err != nil {
		return err
	}
	if req == nil || req.APIKey == nil || req.User == nil || req.Writer == nil {
		return newGrokGatewayError(http.StatusInternalServerError, "api_error", "Invalid inference request state")
	}

	releaseUserSlotOnce := sync.Once{}
	releaseUserSlot := func() {
		if req.ReleaseUserSlot != nil {
			releaseUserSlotOnce.Do(req.ReleaseUserSlot)
		}
	}
	defer releaseUserSlot()

	deadline := req.RequestDeadline
	if deadline.IsZero() {
		deadline = s.now().Add(GrokMaxUpstreamLifetime)
	}
	budgetCtx, cancelBudget := context.WithDeadline(ctx, deadline)
	defer cancelBudget()
	budgetCtx = WithMarketDispatch(budgetCtx, req.APIKey)

	if s.HostedAccountSharedBlocked(budgetCtx, req.APIKey, false) {
		return &GrokGatewayError{
			Status:    http.StatusForbidden,
			Type:      HostedAccountSharedErrorType,
			Message:   HostedAccountSharedMessage,
			NoRetry:   true,
			UserLimit: true,
		}
	}
	if MarketAskKeyMissingCap(req.APIKey) {
		return grokMarketAskGatewayError(ErrMarketAskCapMissing)
	}

	startTime := req.StartTime
	if startTime.IsZero() {
		startTime = s.now()
	}

	excluded := make(map[int64]struct{})
	candidates, marketSelections, err := s.listMarketInferenceCandidates(budgetCtx, req, excluded)
	if err != nil {
		var gwErr *GrokGatewayError
		if errors.As(err, &gwErr) {
			return gwErr
		}
		return newGrokGatewayError(http.StatusServiceUnavailable, "api_error", "Failed to list available accounts")
	}
	if len(candidates) == 0 {
		if MarketSharedEvidence(budgetCtx) && s.HostedAccountSharedBlocked(budgetCtx, req.APIKey, true) {
			return &GrokGatewayError{
				Status:    http.StatusForbidden,
				Type:      HostedAccountSharedErrorType,
				Message:   HostedAccountSharedMessage,
				NoRetry:   true,
				UserLimit: true,
			}
		}
		return newGrokGatewayError(http.StatusServiceUnavailable, "api_error", "No available Grok accounts")
	}

	ownerToken := randomOwnerToken()
	stickyAccountID := int64(0)
	stickyClaimedOwner := ""
	stickyIsConfirmed := false
	stickyActive := false

	if req.StickyKey != "" && s.stickyStore != nil {
		firstCandidateID := candidates[0].ID
		claim, cErr := s.stickyStore.ClaimPendingNX(budgetCtx, req.GroupID, req.StickyKey, firstCandidateID, ownerToken, GrokStickyPendingTTL)
		if cErr != nil {
			slog.Warn("grok_gateway.sticky_claim_failed", "request_id", req.RequestID, "error", cErr)
		} else if claim.AccountID > 0 {
			stickyActive = true
			switch claim.Status {
			case GrokStickyClaimClaimed:
				stickyAccountID = claim.AccountID
				stickyClaimedOwner = ownerToken
			case GrokStickyClaimConfirmed:
				if containsAccountID(candidates, claim.AccountID) {
					stickyAccountID = claim.AccountID
					stickyClaimedOwner = claim.OwnerToken
					stickyIsConfirmed = true
				} else {
					rep, rErr := s.stickyStore.ReplaceStaleConfirmedIfAccount(budgetCtx, req.GroupID, req.StickyKey, claim.AccountID, firstCandidateID, ownerToken, GrokStickyPendingTTL)
					if rErr == nil && rep.Status == GrokStickyClaimClaimed {
						stickyAccountID = rep.AccountID
						stickyClaimedOwner = ownerToken
					} else if rErr == nil && rep.AccountID > 0 {
						stickyAccountID = rep.AccountID
						stickyClaimedOwner = rep.OwnerToken
						stickyIsConfirmed = rep.Status == GrokStickyClaimConfirmed
					}
				}
			default:
				// pending owned by another concurrent request
				stickyAccountID = claim.AccountID
				stickyClaimedOwner = claim.OwnerToken
			}
			if stickyAccountID > 0 {
				promoteSticky := true
				if req.APIKey.Group != nil && req.APIKey.Group.IsMarketAsk() && len(candidates) > 0 {
					firstSel := marketSelections[candidates[0].ID]
					stickySel := marketSelections[stickyAccountID]
					if firstSel == nil || stickySel == nil || firstSel.Ask == nil || stickySel.Ask == nil || stickySel.Ask.GreaterThan(*firstSel.Ask) {
						promoteSticky = false
					}
				}
				if promoteSticky {
					moveCandidateToFront(candidates, stickyAccountID)
				}
			}
		}
	}

	var lastErr error
	distinctTried := 0
	totalAttempts := 0
	committed := false
	hadRealFailure := false

	defer func() {
		if !committed && stickyActive && stickyClaimedOwner == ownerToken && stickyAccountID > 0 && s.stickyStore != nil {
			clearCtx, clearCancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer clearCancel()
			_, _ = s.stickyStore.ClearIfOwner(clearCtx, req.GroupID, req.StickyKey, stickyAccountID, ownerToken)
		}
	}()

	for idx := 0; idx < len(candidates) && distinctTried < GrokMaxCandidateAccounts && totalAttempts < GrokMaxHTTPAttempts; idx++ {
		if err := s.checkGatewayStillEnabled(); err != nil {
			return err
		}
		if !s.now().Before(deadline) {
			if lastErr != nil {
				return lastErr
			}
			return newGrokGatewayError(http.StatusGatewayTimeout, "timeout_error", "Request deadline exceeded")
		}
		cand := candidates[idx]
		if _, skip := excluded[cand.ID]; skip {
			continue
		}
		excluded[cand.ID] = struct{}{}
		distinctTried++

		outcome := s.attemptInference(budgetCtx, req, cand, marketSelections[cand.ID], deadline, startTime, &totalAttempts, func(accountID int64) {
			committed = true
			if req.StickyKey != "" && s.stickyStore != nil {
				confCtx, confCancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer confCancel()
				if stickyActive && accountID == stickyAccountID && stickyClaimedOwner == ownerToken {
					_, _ = s.stickyStore.ConfirmIfOwner(confCtx, req.GroupID, req.StickyKey, accountID, ownerToken, GrokStickyConfirmedTTL)
				} else if stickyActive && stickyClaimedOwner == ownerToken && stickyAccountID > 0 {
					// Failover committed on B: clear our stale pending on A and bind/confirm B.
					_, _ = s.stickyStore.ClearIfOwner(confCtx, req.GroupID, req.StickyKey, stickyAccountID, ownerToken)
					newTok := randomOwnerToken()
					if cRes, cErr := s.stickyStore.ClaimPendingNX(confCtx, req.GroupID, req.StickyKey, accountID, newTok, GrokStickyPendingTTL); cErr == nil && cRes.Status == GrokStickyClaimClaimed {
						_, _ = s.stickyStore.ConfirmIfOwner(confCtx, req.GroupID, req.StickyKey, accountID, newTok, GrokStickyConfirmedTTL)
					}
				} else if !stickyActive || accountID != stickyAccountID {
					// Attempt to claim & confirm B when previous sticky was cleared by failover.
					newTok := randomOwnerToken()
					if cRes, cErr := s.stickyStore.ClaimPendingNX(confCtx, req.GroupID, req.StickyKey, accountID, newTok, GrokStickyPendingTTL); cErr == nil && cRes.Status == GrokStickyClaimClaimed {
						_, _ = s.stickyStore.ConfirmIfOwner(confCtx, req.GroupID, req.StickyKey, accountID, newTok, GrokStickyConfirmedTTL)
					}
				}
			}
		}, releaseUserSlot)

		if outcome.committed {
			return nil
		}
		if outcome.stopRetry {
			return outcome.err
		}
		if !outcome.marketInvalidated && outcome.err != nil {
			hadRealFailure = true
		}
		if outcome.staleAccount && stickyActive && stickyIsConfirmed && cand.ID == stickyAccountID && req.StickyKey != "" && s.stickyStore != nil {
			if nextIdx := idx + 1; nextIdx < len(candidates) {
				nextID := candidates[nextIdx].ID
				rep, rErr := s.stickyStore.ReplaceStaleConfirmedIfAccount(budgetCtx, req.GroupID, req.StickyKey, cand.ID, nextID, ownerToken, GrokStickyPendingTTL)
				if rErr == nil && rep.Status == GrokStickyClaimClaimed {
					stickyAccountID = rep.AccountID
					stickyClaimedOwner = ownerToken
					stickyIsConfirmed = false
				}
			}
		}
		if outcome.err != nil {
			lastErr = outcome.err
		}
	}

	if !hadRealFailure && MarketSharedEvidence(budgetCtx) && s.HostedAccountSharedBlocked(budgetCtx, req.APIKey, true) {
		return &GrokGatewayError{
			Status:    http.StatusForbidden,
			Type:      HostedAccountSharedErrorType,
			Message:   HostedAccountSharedMessage,
			NoRetry:   true,
			UserLimit: true,
		}
	}
	if !hadRealFailure && req.APIKey.Group != nil && req.APIKey.Group.IsMarketAsk() {
		if capRate := marketAskCap(budgetCtx); capRate != nil && s.market.ConfirmMultiPlatformNoSellerUnderCap(budgetCtx, req.APIKey.Group, *capRate, false) {
			return grokMarketAskGatewayError(ErrMarketNoSellerUnderCap)
		}
	}
	if lastErr != nil {
		return lastErr
	}
	return newGrokGatewayError(http.StatusServiceUnavailable, "api_error", "No available Grok accounts")
}

type grokAttemptOutcome struct {
	committed         bool
	stopRetry         bool
	staleAccount      bool
	marketInvalidated bool
	err               error
}

func (s *GrokGatewayService) attemptInference(
	reqCtx context.Context,
	req *GrokInferenceRequest,
	candidate Account,
	marketSel *MarketSelection,
	deadline time.Time,
	startTime time.Time,
	totalAttempts *int,
	onCommit func(accountID int64),
	releaseUserSlot func(),
) grokAttemptOutcome {
	// Step 1: Acquire account concurrency slot (dual buyer slot for buyer market candidates).
	var (
		slotRes *AcquireResult
		err     error
	)
	if marketSel.IsBuyer() && s.concurrencyService != nil {
		slotRes, err = s.concurrencyService.AcquireAccountBuyerSlot(reqCtx, candidate.ID, marketSel.Concurrency, marketSel.BuyerMaxConcurrency)
		if err == nil && slotRes != nil && slotRes.Acquired {
			marketSel.LeaseID = slotRes.LeaseID
		}
	} else {
		slotRes, err = s.acquireAccountSlot(reqCtx, &candidate)
	}
	if err != nil {
		return grokAttemptOutcome{
			stopRetry: true,
			err:       newGrokGatewayError(http.StatusServiceUnavailable, "api_error", "Concurrency control unavailable"),
		}
	}
	if !slotRes.Acquired {
		return grokAttemptOutcome{
			err: newGrokGatewayError(http.StatusTooManyRequests, "rate_limit_error", "All available accounts are busy"),
		}
	}
	releaseAccountSlotOnce := sync.Once{}
	releaseAccountSlot := func() {
		releaseAccountSlotOnce.Do(slotRes.ReleaseFunc)
	}
	defer releaseAccountSlot()

	allowMarket := marketSel.IsBuyer()
	// Step 2: Authoritative DB re-read + allowlist/denylist + proxy check.
	fresh, proxyURL, err := s.verifyAuthoritativeAccountForMode(reqCtx, candidate.ID, req.GroupID, allowMarket, false)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return grokAttemptOutcome{stopRetry: true, err: newGrokGatewayError(http.StatusGatewayTimeout, "timeout_error", "Request canceled")}
		}
		return grokAttemptOutcome{staleAccount: true}
	}

	// Step 3: On-demand pre-refresh if expired or within refresh window.
	fresh, proxyURL, pr := s.maybePreRefreshForMode(reqCtx, fresh, proxyURL, req.GroupID, deadline, allowMarket)
	if pr == preRefreshSkipCandidate || fresh == nil {
		return grokAttemptOutcome{staleAccount: true}
	}

	// Step 3.5: Authoritative pre-send market admission / hosted owner exclusivity check.
	var marketAttempt *MarketAttempt
	group := req.APIKey.Group
	if marketSel != nil {
		marketAttempt = &MarketAttempt{Selection: marketSel}
		dispatch := marketDispatchFromContext(reqCtx)
		pricingFn := StandardMarketModelPricingFunc(s.billingService)
		priceEval := func() (*MarketPriceSnapshot, bool) {
			return ComputeMultiPlatformMarketPrice(reqCtx, dispatch, group, req.RequestedModel, pricingFn, s.marketUserGroupRate)
		}
		modelRateZero := func() bool {
			return MultiPlatformAskModelRateZero(dispatch, group, req.RequestedModel)
		}
		admitErr := s.market.AdmitMultiPlatformAttempt(
			reqCtx,
			fresh,
			marketAttempt,
			group,
			req.RequestedModel,
			MarketBillingRequestRefFromID(req.RequestID),
			s.isRunModeSimple(),
			s.concurrencyService,
			priceEval,
			modelRateZero,
		)
		if admitErr != nil {
			var terminal *MarketAskTerminalError
			if errors.As(admitErr, &terminal) {
				return grokAttemptOutcome{stopRetry: true, err: grokMarketAskGatewayError(terminal)}
			}
			if errors.Is(admitErr, context.Canceled) || errors.Is(admitErr, context.DeadlineExceeded) {
				return grokAttemptOutcome{stopRetry: true, err: newGrokGatewayError(http.StatusGatewayTimeout, "timeout_error", "Request canceled")}
			}
			return grokAttemptOutcome{
				staleAccount:      true,
				marketInvalidated: errors.Is(admitErr, ErrMarketListingInvalidated),
			}
		}
	} else if s.market != nil && group != nil && group.UsesHostedUsage() && group.IsExclusive && fresh.OwnerUserID != nil {
		if ownerErr := s.market.VerifyHostedOwnerNotListed(reqCtx, fresh, group, s.isRunModeSimple()); ownerErr != nil {
			if errors.Is(ownerErr, context.Canceled) || errors.Is(ownerErr, context.DeadlineExceeded) {
				return grokAttemptOutcome{stopRetry: true, err: newGrokGatewayError(http.StatusGatewayTimeout, "timeout_error", "Request canceled")}
			}
			return grokAttemptOutcome{
				staleAccount:      true,
				marketInvalidated: errors.Is(ownerErr, ErrMarketListingInvalidated),
			}
		}
	}

	// Step 4: Send upstream request (with at most 1 refresh retry on 401).
	forceRefreshed := false
	for {
		if *totalAttempts >= GrokMaxHTTPAttempts {
			return grokAttemptOutcome{err: newGrokGatewayError(http.StatusBadGateway, "upstream_error", "Upstream retry budget exhausted")}
		}
		if err := s.checkGatewayStillEnabled(); err != nil {
			return grokAttemptOutcome{stopRetry: true, err: err}
		}
		if err := reqCtx.Err(); err != nil {
			return grokAttemptOutcome{stopRetry: true, err: newGrokGatewayError(http.StatusGatewayTimeout, "timeout_error", "Request canceled")}
		}
		if !s.now().Before(deadline) {
			return grokAttemptOutcome{stopRetry: true, err: newGrokGatewayError(http.StatusGatewayTimeout, "timeout_error", "Request deadline exceeded")}
		}

		httpClient, err := s.newUpstreamHTTPClient(proxyURL, GrokResponseHeaderTimeout)
		if err != nil {
			return grokAttemptOutcome{staleAccount: true}
		}

		usedVersion := fresh.GetCredentialAsInt64("_token_version")
		accessToken := strings.TrimSpace(fresh.GetCredential("access_token"))
		if accessToken == "" {
			return grokAttemptOutcome{staleAccount: true}
		}

		upstreamCtx, cancelUpstream := context.WithDeadline(context.WithoutCancel(reqCtx), deadline)
		httpReq, err := http.NewRequestWithContext(upstreamCtx, http.MethodPost, s.baseURL()+req.UpstreamPath, bytes.NewReader(req.RawBody))
		if err != nil {
			cancelUpstream()
			return grokAttemptOutcome{stopRetry: true, err: newGrokGatewayError(http.StatusInternalServerError, "api_error", "Failed to build upstream request")}
		}
		grok.BuildUpstreamHeaders(httpReq.Header, req.Headers, accessToken, false)

		stopHeaderCancel := context.AfterFunc(reqCtx, cancelUpstream)
		*totalAttempts++
		resp, err := httpClient.Do(httpReq)
		if err != nil {
			stopHeaderCancel()
			cancelUpstream()
			if reqCtx.Err() != nil {
				return grokAttemptOutcome{stopRetry: true, err: newGrokGatewayError(http.StatusGatewayTimeout, "timeout_error", "Request canceled")}
			}
			s.clearStickyForAccount(req.GroupID, req.StickyKey, fresh.ID)
			if isPreConnectTransportError(err) {
				return grokAttemptOutcome{err: newGrokGatewayError(http.StatusBadGateway, "upstream_error", "Upstream connection failed")}
			}
			slog.Warn("grok_gateway.transport_error_failover", "request_id", req.RequestID, "account_id", fresh.ID, "error", err)
			return grokAttemptOutcome{err: newGrokGatewayError(http.StatusBadGateway, "upstream_error", "Upstream request failed")}
		}

		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			ct := resp.Header.Get("Content-Type")
			mediaType, _, ctErr := mime.ParseMediaType(ct)
			if ctErr == nil && strings.EqualFold(mediaType, "text/event-stream") {
				return s.streamOKResponse(reqCtx, req, fresh, marketAttempt, resp, stopHeaderCancel, cancelUpstream, deadline, startTime, onCommit, releaseAccountSlot, releaseUserSlot)
			}
			return s.writeNonStreamOKResponse(reqCtx, req, fresh, marketAttempt, resp, stopHeaderCancel, cancelUpstream, startTime, onCommit, releaseAccountSlot, releaseUserSlot)
		}

		// Non-2xx response handling (response not yet written to downstream).
		// Decompress gzipped upstream error bodies before inspecting or forwarding
		// because CopySafeResponseHeaders strips Content-Encoding.
		errBody := readGrokErrorBody(resp, grok.MaxErrorBodyBytes)
		respHeaders := resp.Header.Clone()
		statusCode := resp.StatusCode
		_ = resp.Body.Close()
		stopHeaderCancel()
		cancelUpstream()

		switch statusCode {
		case http.StatusUpgradeRequired: // 426: version gate — pass straight through WITHOUT penalizing or switching account!
			return grokAttemptOutcome{
				stopRetry: true,
				err:       buildGrokPassthroughError(statusCode, "upgrade_required", "Grok CLI version is outdated; please upgrade", respHeaders, errBody),
			}

		case http.StatusUnauthorized: // 401: single RefreshAccount(GrokRefreshManual) retry, then failover
			if !forceRefreshed && s.oauthService != nil && *totalAttempts < GrokMaxHTTPAttempts {
				if err := s.checkGatewayStillEnabled(); err != nil {
					return grokAttemptOutcome{stopRetry: true, err: err}
				}
				forceRefreshed = true
				if refreshedAcc, newProxy, ok := s.refreshAfter401ForMode(reqCtx, fresh, usedVersion, req.GroupID, deadline, allowMarket); ok {
					fresh = refreshedAcc
					proxyURL = newProxy
					continue
				}
			}
			s.clearStickyForAccount(req.GroupID, req.StickyKey, fresh.ID)
			return grokAttemptOutcome{err: newGrokGatewayError(http.StatusBadGateway, "upstream_error", "Upstream authentication failed")}

		case http.StatusTooManyRequests: // 429: Retry-After -> SetRateLimited, clear sticky, failover
			s.markAccountRateLimited(fresh.ID, respHeaders.Get("Retry-After"), errBody)
			s.clearStickyForAccount(req.GroupID, req.StickyKey, fresh.ID)
			gwErr := newGrokGatewayError(http.StatusTooManyRequests, "rate_limit_error", "Upstream rate limited")
			gwErr.Headers = grok.ExtractSafeResponseHeaders(respHeaders, statusCode)
			return grokAttemptOutcome{err: gwErr}

		case http.StatusForbidden:
			if isGrokAccountBlockedError(errBody) {
				slog.Warn("grok_gateway.account_blocked_failover", "request_id", req.RequestID, "account_id", fresh.ID)
				s.clearStickyForAccount(req.GroupID, req.StickyKey, fresh.ID)
				return grokAttemptOutcome{err: newGrokGatewayError(http.StatusForbidden, "permission_error", "Upstream account unavailable")}
			}
			return grokAttemptOutcome{
				stopRetry: true,
				err:       buildGrokPassthroughError(statusCode, "permission_error", "Upstream permission denied", respHeaders, errBody),
			}

		default:
			if statusCode >= 500 {
				s.clearStickyForAccount(req.GroupID, req.StickyKey, fresh.ID)
				return grokAttemptOutcome{err: sanitizeGrokUpstreamError(statusCode, errBody)}
			}
			// Other 4xx (400/404/422/etc.): pass through without blaming account.
			return grokAttemptOutcome{
				stopRetry: true,
				err:       buildGrokPassthroughError(statusCode, defaultGrokErrorType(statusCode), defaultGrokErrorMessage(statusCode), respHeaders, errBody),
			}
		}
	}
}

func (s *GrokGatewayService) streamOKResponse(
	reqCtx context.Context,
	req *GrokInferenceRequest,
	account *Account,
	marketAttempt *MarketAttempt,
	resp *http.Response,
	stopHeaderCancel func() bool,
	cancelUpstream context.CancelFunc,
	deadline time.Time,
	startTime time.Time,
	onCommit func(accountID int64),
	releaseAccountSlot func(),
	releaseUserSlot func(),
) grokAttemptOutcome {
	var (
		drainMu         sync.Mutex
		inDrain         bool
		drainDeadline   time.Time
		drainTotalTimer *time.Timer
		drainHitLimit   bool
		streamIdleDur   = s.streamIdleDur()
		drainMaxDur     = s.drainMaxDur()
		drainIdleDur    = s.drainIdleDur()
	)
	idleTimer := time.AfterFunc(streamIdleDur, cancelUpstream)

	enterDrain := func(at time.Time) {
		drainMu.Lock()
		if inDrain {
			drainMu.Unlock()
			return
		}
		inDrain = true
		dl := earlierTime(at.Add(drainMaxDur), deadline)
		drainDeadline = dl
		rem := dl.Sub(at)
		if rem <= 0 {
			drainHitLimit = true
			drainMu.Unlock()
			cancelUpstream()
			return
		}
		idleNext := drainIdleDur
		if rem < idleNext {
			idleNext = rem
		}
		idleTimer.Reset(idleNext)
		drainTotalTimer = time.AfterFunc(rem, func() {
			drainMu.Lock()
			drainHitLimit = true
			drainMu.Unlock()
			cancelUpstream()
		})
		drainMu.Unlock()
	}

	stopAfter := context.AfterFunc(reqCtx, func() {
		enterDrain(s.now())
	})
	if stopHeaderCancel != nil {
		stopHeaderCancel()
	}
	if reqCtx.Err() != nil {
		enterDrain(s.now())
	}
	defer func() {
		stopAfter()
		drainMu.Lock()
		idleTimer.Stop()
		if drainTotalTimer != nil {
			drainTotalTimer.Stop()
		}
		drainMu.Unlock()
	}()

	isDraining := func() bool {
		drainMu.Lock()
		d := inDrain
		drainMu.Unlock()
		return d
	}

	reader, closeReader, encErr := openPlaintextResponseReader(resp.Body, resp.Header.Values("Content-Encoding"))
	if encErr != nil {
		_ = resp.Body.Close()
		cancelUpstream()
		return grokAttemptOutcome{err: newGrokGatewayError(http.StatusBadGateway, "upstream_error", "Unsupported upstream content encoding")}
	}

	if !isDraining() {
		hdr := req.Writer.Header()
		grok.CopySafeResponseHeaders(hdr, resp.Header, resp.StatusCode)
		hdr.Set("Content-Type", "text/event-stream")
		hdr.Set("Cache-Control", "no-cache")
		hdr.Set("X-Accel-Buffering", "no")
		if req.SetWriteDeadline != nil {
			req.SetWriteDeadline(earlierTime(s.now().Add(GrokDownstreamWriteTimeout), deadline))
		}
		req.Writer.WriteHeader(resp.StatusCode)
		if req.Flush != nil {
			req.Flush()
		}
		// Disarm write deadline while waiting for upstream SSE chunks so
		// permitted upstream pauses (>30s, <=180s) never reset HTTP/2 streams.
		if req.SetWriteDeadline != nil {
			req.SetWriteDeadline(time.Time{})
		}
	}
	if onCommit != nil {
		onCommit(account.ID)
	}

	parser := grok.NewSSEParser(req.EndpointKind)
	var firstTokenMs *int
	drainBytes := int64(0)
	drainIncomplete := false

	buf := make([]byte, 32*1024)
	for {
		if !s.now().Before(deadline) {
			if isDraining() {
				drainIncomplete = true
			}
			break
		}
		drainMu.Lock()
		drainingNow := inDrain
		dlNow := drainDeadline
		drainMu.Unlock()
		if drainingNow && !dlNow.IsZero() && !s.now().Before(dlNow) {
			drainIncomplete = true
			break
		}

		n, readErr := reader.Read(buf)
		if n > 0 {
			now := s.now()
			drainMu.Lock()
			drainingNow = inDrain
			if drainingNow {
				idleNext := drainIdleDur
				if rem := drainDeadline.Sub(now); rem < idleNext {
					idleNext = rem
				}
				if idleNext <= 0 {
					drainHitLimit = true
					drainMu.Unlock()
					cancelUpstream()
					drainIncomplete = true
					break
				}
				idleTimer.Reset(idleNext)
			} else {
				idleTimer.Reset(streamIdleDur)
			}
			drainMu.Unlock()

			chunk := buf[:n]
			// Feed SSE parser BEFORE writing downstream so downstream write errors
			// never lose final response.completed usage.
			if parser.Feed(chunk) && firstTokenMs == nil {
				ms := int(now.Sub(startTime).Milliseconds())
				firstTokenMs = &ms
			}

			if !drainingNow {
				if reqCtx.Err() != nil {
					enterDrain(s.now())
					drainingNow = true
				} else {
					if req.SetWriteDeadline != nil {
						req.SetWriteDeadline(earlierTime(s.now().Add(GrokDownstreamWriteTimeout), deadline))
					}
					if _, wErr := req.Writer.Write(chunk); wErr != nil {
						enterDrain(s.now())
						drainingNow = true
					} else {
						if req.Flush != nil {
							req.Flush()
						}
						if req.SetWriteDeadline != nil {
							req.SetWriteDeadline(time.Time{})
						}
					}
				}
			}

			if drainingNow {
				drainBytes += int64(n)
				if drainBytes >= GrokDrainMaxBytes {
					drainIncomplete = true
					break
				}
			}
		}
		if readErr != nil {
			if !errors.Is(readErr, io.EOF) && isDraining() {
				drainIncomplete = true
			}
			break
		}
	}

	stopAfter()
	drainMu.Lock()
	idleTimer.Stop()
	if drainTotalTimer != nil {
		drainTotalTimer.Stop()
	}
	clientGone := inDrain
	if drainHitLimit {
		drainIncomplete = true
	}
	drainMu.Unlock()

	if !clientGone && req.SetWriteDeadline != nil {
		req.SetWriteDeadline(time.Time{})
	}

	parser.Finish()
	closeReader()
	_ = resp.Body.Close()
	cancelUpstream()

	releaseAccountSlot()
	if releaseUserSlot != nil {
		releaseUserSlot()
	}

	if drainIncomplete {
		slog.Warn("grok_gateway.drain_incomplete",
			"request_id", req.RequestID,
			"account_id", account.ID,
			"model", req.RequestedModel,
			"drain_bytes", drainBytes,
		)
	}
	if parser.OversizedEventCount() > 0 {
		slog.Warn("grok_gateway.sse_event_oversized",
			"request_id", req.RequestID,
			"account_id", account.ID,
			"model", req.RequestedModel,
			"oversized_count", parser.OversizedEventCount(),
		)
	}

	s.settleInferenceUsage(reqCtx, req, account, marketAttempt, parser.Usage(), true, startTime, firstTokenMs)
	return grokAttemptOutcome{committed: true}
}

func (s *GrokGatewayService) writeNonStreamOKResponse(
	reqCtx context.Context,
	req *GrokInferenceRequest,
	account *Account,
	marketAttempt *MarketAttempt,
	resp *http.Response,
	stopHeaderCancel func() bool,
	cancelUpstream context.CancelFunc,
	startTime time.Time,
	onCommit func(accountID int64),
	releaseAccountSlot func(),
	releaseUserSlot func(),
) grokAttemptOutcome {
	reader, closeReader, encErr := openPlaintextResponseReader(resp.Body, resp.Header.Values("Content-Encoding"))
	if encErr != nil {
		_ = resp.Body.Close()
		if stopHeaderCancel != nil {
			stopHeaderCancel()
		}
		cancelUpstream()
		return grokAttemptOutcome{err: newGrokGatewayError(http.StatusBadGateway, "upstream_error", "Unsupported upstream content encoding")}
	}
	body, readErr := readLimited(reader, grok.MaxNonStreamResponseBytes)
	closeReader()
	_ = resp.Body.Close()
	if stopHeaderCancel != nil {
		stopHeaderCancel()
	}
	cancelUpstream()

	if readErr != nil {
		return grokAttemptOutcome{err: newGrokGatewayError(http.StatusBadGateway, "upstream_error", "Failed to read upstream response")}
	}

	if onCommit != nil {
		onCommit(account.ID)
	}

	hdr := req.Writer.Header()
	grok.CopySafeResponseHeaders(hdr, resp.Header, resp.StatusCode)
	if hdr.Get("Content-Type") == "" {
		hdr.Set("Content-Type", "application/json")
	}
	req.Writer.WriteHeader(resp.StatusCode)
	_, _ = req.Writer.Write(body)
	if req.Flush != nil {
		req.Flush()
	}

	releaseAccountSlot()
	if releaseUserSlot != nil {
		releaseUserSlot()
	}

	usage := grok.ParseNonStreamUsage(req.EndpointKind, body)
	s.settleInferenceUsage(reqCtx, req, account, marketAttempt, usage, false, startTime, nil)
	return grokAttemptOutcome{committed: true}
}

// calculateGrokCost implements User Decision A1 billing priority:
//  1. Look up PricingService via BillingService using completedModel first
//     (e.g. grok-4.7-build -> xai/grok-4.7, grok-4.7-build-fast -> xai/grok-4.7-build-fast),
//     falling back to requestedModel.
//  2. Fallback ONLY when pricing table has no entry for either model:
//     if cost_in_usd_ticks > 0, compute baseUSD = float64(ticks) / 1e10 and
//     apply multiplier cleanly.
func (s *GrokGatewayService) calculateGrokCost(
	completedModel string,
	requestedModel string,
	usage grok.Usage,
	multiplier float64,
) (cost *CostBreakdown, billedModel string, priceMissing bool) {
	tokens := UsageTokens{
		InputTokens:         usage.InputTokens,
		OutputTokens:        usage.OutputTokens,
		CacheReadTokens:     usage.CacheReadTokens,
		CacheCreationTokens: usage.CacheCreationTokens,
	}

	candidates := make([]string, 0, 2)
	if m := strings.TrimSpace(completedModel); m != "" {
		candidates = append(candidates, m)
	}
	if m := strings.TrimSpace(requestedModel); m != "" && !strings.EqualFold(m, strings.TrimSpace(completedModel)) {
		candidates = append(candidates, m)
	}

	if s.billingService != nil {
		for _, model := range candidates {
			computed, err := s.billingService.CalculateCost(model, tokens, multiplier)
			if err == nil && computed != nil {
				return computed, model, false
			}
			if err != nil && !errors.Is(err, ErrModelPricingUnavailable) {
				slog.Error("grok_gateway.calculate_cost_failed", "model", model, "error", err)
			}
		}
	}

	fallbackModel := strings.TrimSpace(completedModel)
	if fallbackModel == "" {
		fallbackModel = strings.TrimSpace(requestedModel)
	}

	// Fallback ONLY when pricing table has no entry: use cost_in_usd_ticks ($1 = 1e10 ticks).
	if usage.CostInUSDTicks > 0 {
		baseUSD := float64(usage.CostInUSDTicks) / float64(grok.USDTicksPerDollar)
		effMult := multiplier
		if effMult < 0 {
			effMult = 1.0
		}
		return &CostBreakdown{
			TotalCost:  baseUSD,
			ActualCost: baseUSD * effMult,
		}, fallbackModel, false
	}

	return &CostBreakdown{}, fallbackModel, true
}

func (s *GrokGatewayService) settleInferenceUsage(
	reqCtx context.Context,
	req *GrokInferenceRequest,
	account *Account,
	marketAttempt *MarketAttempt,
	usage grok.Usage,
	isStream bool,
	startTime time.Time,
	firstTokenMs *int,
) {
	if !usage.HasUsage || (usage.InputTokens == 0 && usage.OutputTokens == 0 && usage.CacheReadTokens == 0 && usage.CacheCreationTokens == 0 && usage.CostInUSDTicks == 0) {
		slog.Warn("grok_gateway.missing_usage",
			"request_id", req.RequestID,
			"account_id", account.ID,
			"model", req.RequestedModel,
		)
		return
	}

	billingCtx, cancel := detachedBillingContext(reqCtx)
	defer cancel()

	marketPath, marketProof := marketAttempt.SettlementFields()
	marketPrice := marketAttempt.PriceSnapshot()
	marketQuote := marketAttempt.FrozenQuote()
	billingAPIKey := req.APIKey
	if marketPath {
		if marketProof != nil && (billingAPIKey.Group == nil || billingAPIKey.Group.ID != marketProof.GroupID) {
			group, err := ReloadMarketPricedGroup(billingCtx, s.groupRepo, marketProof)
			if err != nil {
				slog.Error("grok_gateway.market_group_reload_failed", "request_id", req.RequestID, "account_id", account.ID, "error", err)
				return
			}
			copied := *billingAPIKey
			gid := marketProof.GroupID
			copied.GroupID, copied.Group = &gid, group
			billingAPIKey = &copied
		}
		quote, err := s.market.ResolveUsageQuote(billingCtx, marketProof, marketQuote, billingAPIKey.Group)
		if err != nil {
			slog.Error("grok_gateway.market_quote_recovery_failed", "request_id", req.RequestID, "account_id", account.ID, "error", err)
			return
		}
		marketQuote = quote
	}

	multiplier := 1.0
	if s.cfg != nil && s.cfg.Default.RateMultiplier > 0 {
		multiplier = s.cfg.Default.RateMultiplier
	}
	if billingAPIKey.Group != nil {
		if billingAPIKey.Group.UsesHostedUsage() {
			multiplier = billingAPIKey.Group.HostedFeeRate()
		} else {
			multiplier = billingAPIKey.Group.RateMultiplier
			if s.userGroupRateResolver != nil {
				multiplier = s.userGroupRateResolver.Resolve(billingCtx, req.User.ID, billingAPIKey.Group.ID, billingAPIKey.Group.RateMultiplier)
			}
		}
	}
	if factor, ok := marketQuote.GroupRateFactor(); ok {
		multiplier = factor
	}

	cost, billedModel, priceMissing := s.calculateGrokCost(usage.CompletedModel, req.RequestedModel, usage, multiplier)
	if priceMissing {
		slog.Warn("grok_gateway.unpriced_model",
			"request_id", req.RequestID,
			"account_id", account.ID,
			"requested_model", req.RequestedModel,
			"completed_model", usage.CompletedModel,
		)
	}

	isSubscriptionBilling := req.Subscription != nil && billingAPIKey.Group != nil && billingAPIKey.Group.IsSubscriptionType()
	billingType := BillingTypeBalance
	if isSubscriptionBilling {
		billingType = BillingTypeSubscription
	}

	logModel := strings.TrimSpace(req.RequestedModel)
	if logModel == "" {
		logModel = strings.TrimSpace(usage.CompletedModel)
	}
	if billedModel == "" {
		billedModel = logModel
	}

	modelRate, userDiscount := applyUserBillingFactors(cost, billingAPIKey.Group, req.User, billedModel)
	accountRateMultiplier := account.BillingRateMultiplier()
	meteredCost := applyHostedUsage(billingAPIKey.Group, cost, &accountRateMultiplier)

	billingRequestID := req.RequestID
	if marketPath && marketProof != nil {
		billingRequestID = MarketBillingRequestID(marketProof.RequestRef)
	}

	durationMs := int(s.now().Sub(startTime).Milliseconds())
	decodedBytes := req.DecodedBodyBytes
	if decodedBytes <= 0 {
		decodedBytes = int64(len(req.RawBody))
	}
	wireBytes := req.WireBodyBytes
	if wireBytes <= 0 {
		wireBytes = decodedBytes
	}

	sessionIDPtr := usageLogSessionID(req.StickyKey)
	var groupIDPtr *int64
	if req.GroupID > 0 {
		gid := req.GroupID
		groupIDPtr = &gid
	}
	var subIDPtr *int64
	if req.Subscription != nil {
		sid := req.Subscription.ID
		subIDPtr = &sid
	}
	var reasoningEffortPtr *string
	if eff := strings.TrimSpace(req.ReasoningEffort); eff != "" {
		reasoningEffortPtr = &eff
	}

	upstreamEndpoint := "/v1" + req.UpstreamPath
	usageLog := &UsageLog{
		UserID:                     req.User.ID,
		APIKeyID:                   billingAPIKey.ID,
		AccountID:                  account.ID,
		GroupID:                    groupIDPtr,
		SubscriptionID:             subIDPtr,
		BillingType:                billingType,
		RequestID:                  billingRequestID,
		SessionID:                  sessionIDPtr,
		Model:                      logModel,
		UpstreamModel:              optionalNonEqualStringPtr(usage.CompletedModel, logModel),
		ReasoningEffort:            reasoningEffortPtr,
		InboundEndpoint:            optionalTrimmedStringPtr(req.InboundEndpoint),
		UpstreamEndpoint:           optionalTrimmedStringPtr(upstreamEndpoint),
		InputTokens:                usage.InputTokens,
		OutputTokens:               usage.OutputTokens,
		CacheReadTokens:            usage.CacheReadTokens,
		CacheCreationTokens:        usage.CacheCreationTokens,
		InputCost:                  cost.InputCost,
		OutputCost:                 cost.OutputCost,
		CacheCreationCost:          cost.CacheCreationCost,
		CacheCreation5mCost:        cost.CacheCreation5mCost,
		CacheCreation1hCost:        cost.CacheCreation1hCost,
		CacheReadCost:              cost.CacheReadCost,
		PricingSnapshot:            cost.PricingSnapshot,
		TotalCost:                  cost.TotalCost,
		ActualCost:                 cost.ActualCost,
		MeteredCost:                meteredCost,
		RateMultiplier:             multiplier,
		ModelRateMultiplier:        &modelRate,
		UserPaygDiscountMultiplier: &userDiscount,
		AccountRateMultiplier:      &accountRateMultiplier,
		MarketPricingMode:          marketPricingModeForUsage(marketPath, marketQuote),
		Stream:                     isStream,
		DurationMs:                 &durationMs,
		FirstTokenMs:               firstTokenMs,
		RequestBodyBytes:           &wireBytes,
		RequestDecodedBodyBytes:    &decodedBytes,
		ClientAttestation:          ClientAttestationForUsage(req.ClientAttestation, billingAPIKey),
		CreatedAt:                  s.now(),
	}
	if ua := strings.TrimSpace(req.UserAgent); ua != "" {
		usageLog.UserAgent = &ua
	}
	if ip := strings.TrimSpace(req.IPAddress); ip != "" {
		usageLog.IPAddress = &ip
	}

	if s.cfg != nil && s.cfg.RunMode == config.RunModeSimple {
		if marketPath {
			slog.Error("grok_gateway.market_usage_simple_mode_refused", "request_id", billingRequestID, "account_id", account.ID, "error", ErrMarketSettlementRequiresLedger)
			return
		}
		freezeResaleLog(usageLog, billingAPIKey, cost, billedModel, priceMissing)
		writeUsageLogBestEffort(billingCtx, s.usageLogRepo, usageLog, "service.grok_gateway")
		if s.deferredService != nil {
			s.deferredService.ScheduleLastUsedUpdate(account.ID)
		}
		return
	}

	deps := &billingDeps{
		accountRepo:         s.accountRepo,
		userRepo:            s.userRepo,
		userSubRepo:         s.userSubRepo,
		billingCacheService: s.billingCacheService,
		deferredService:     s.deferredService,
	}
	var apiKeyUpdater APIKeyQuotaUpdater
	if s.apiKeyService != nil {
		apiKeyUpdater = s.apiKeyService
	}
	_, billingErr := applyUsageBilling(billingCtx, billingRequestID, usageLog, &postUsageBillingParams{
		Cost:                  cost,
		User:                  req.User,
		APIKey:                billingAPIKey,
		Account:               account,
		Subscription:          req.Subscription,
		BillingModel:          billedModel,
		RequestPayloadHash:    req.PayloadHash,
		IsSubscriptionBill:    isSubscriptionBilling,
		AccountRateMultiplier: accountRateMultiplier,
		MeteredCost:           meteredCost,
		APIKeyService:         apiKeyUpdater,
		PriceMissing:          priceMissing,
		MarketPath:            marketPath,
		Market:                marketProof,
		MarketPrice:           marketPrice,
		MarketQuote:           marketQuote,
	}, deps, s.usageBillingRepo)
	if billingErr != nil {
		slog.Error("grok_gateway.usage_billing_failed", "request_id", billingRequestID, "account_id", account.ID, "error", billingErr)
		return
	}
	writeUsageLogBestEffort(billingCtx, s.usageLogRepo, usageLog, "service.grok_gateway")
}

// HandleControl handles cached GET /grok/v1/{settings,models,models-v2,storage/limits}.
func (s *GrokGatewayService) HandleControl(ctx context.Context, req *GrokControlRequest) (*GrokControlResponse, error) {
	if err := s.checkGatewayStillEnabled(); err != nil {
		return nil, err
	}
	if req == nil || req.APIKey == nil || req.GroupID <= 0 {
		return nil, newGrokGatewayError(http.StatusInternalServerError, "api_error", "Invalid control request state")
	}
	if !IsCacheableGrokControlPath(req.UpstreamPath) {
		return nil, newGrokGatewayError(http.StatusNotFound, "not_found_error", "Unknown Grok control endpoint")
	}

	deadline := s.now().Add(GrokControlTimeout)
	if !req.RequestDeadline.IsZero() && req.RequestDeadline.Before(deadline) {
		deadline = req.RequestDeadline
	}
	budgetCtx, cancelBudget := context.WithDeadline(ctx, deadline)
	defer cancelBudget()

	return s.controlCache.GetOrFetch(budgetCtx, req.GroupID, req.UpstreamPath, GrokControlTimeout, func(leaderCtx context.Context) (*GrokControlResponse, error) {
		if err := s.checkGatewayStillEnabled(); err != nil {
			return nil, err
		}
		return s.fetchControlUpstream(leaderCtx, req)
	})
}

func (s *GrokGatewayService) fetchControlUpstream(ctx context.Context, req *GrokControlRequest) (*GrokControlResponse, error) {
	leaderDeadline := s.now().Add(GrokControlTimeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(leaderDeadline) {
		leaderDeadline = dl
	}

	excluded := make(map[int64]struct{})
	candidates, err := s.listControlCandidates(ctx, req.APIKey.Group, req.GroupID, excluded)
	if err != nil {
		return nil, newGrokGatewayError(http.StatusServiceUnavailable, "api_error", "Failed to list available accounts")
	}
	if len(candidates) == 0 {
		return nil, newGrokGatewayError(http.StatusServiceUnavailable, "api_error", "No available Grok accounts")
	}

	var lastErr error
	distinctTried := 0
	totalAttempts := 0

	for idx := 0; idx < len(candidates) && distinctTried < GrokMaxCandidateAccounts && totalAttempts < GrokMaxHTTPAttempts; idx++ {
		if err := s.checkGatewayStillEnabled(); err != nil {
			return nil, err
		}
		cand := candidates[idx]
		if _, skip := excluded[cand.ID]; skip {
			continue
		}
		excluded[cand.ID] = struct{}{}
		distinctTried++

		resp, stop, attemptErr := s.attemptControlAccount(ctx, req, cand, leaderDeadline, &totalAttempts)
		if resp != nil {
			return resp, nil
		}
		if stop {
			return nil, attemptErr
		}
		if attemptErr != nil {
			lastErr = attemptErr
		}
	}

	if lastErr != nil {
		return nil, lastErr
	}
	return nil, newGrokGatewayError(http.StatusServiceUnavailable, "api_error", "No available Grok accounts")
}

func (s *GrokGatewayService) attemptControlAccount(
	ctx context.Context,
	req *GrokControlRequest,
	candidate Account,
	deadline time.Time,
	totalAttempts *int,
) (*GrokControlResponse, bool, error) {
	slotRes, err := s.acquireAccountSlot(ctx, &candidate)
	if err != nil {
		return nil, true, newGrokGatewayError(http.StatusServiceUnavailable, "api_error", "Concurrency control unavailable")
	}
	if !slotRes.Acquired {
		return nil, false, newGrokGatewayError(http.StatusTooManyRequests, "rate_limit_error", "All available accounts are busy")
	}
	defer slotRes.ReleaseFunc()

	allowMarket := req.APIKey != nil && req.APIKey.Group != nil && req.APIKey.Group.MarketTier
	fresh, proxyURL, err := s.verifyAuthoritativeAccountForMode(ctx, candidate.ID, req.GroupID, allowMarket, true)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, true, newGrokGatewayError(http.StatusGatewayTimeout, "timeout_error", "Request canceled")
		}
		return nil, false, nil
	}

	fresh, proxyURL, pr := s.maybePreRefreshForMode(ctx, fresh, proxyURL, req.GroupID, deadline, allowMarket)
	if pr == preRefreshSkipCandidate || fresh == nil {
		return nil, false, nil
	}

	forceRefreshed := false
	for {
		if *totalAttempts >= GrokMaxHTTPAttempts {
			return nil, false, newGrokGatewayError(http.StatusBadGateway, "upstream_error", "Upstream retry budget exhausted")
		}
		if err := s.checkGatewayStillEnabled(); err != nil {
			return nil, true, err
		}
		if err := ctx.Err(); err != nil {
			return nil, true, newGrokGatewayError(http.StatusGatewayTimeout, "timeout_error", "Request canceled")
		}

		httpClient, err := s.newUpstreamHTTPClient(proxyURL, GrokControlTimeout)
		if err != nil {
			return nil, false, nil
		}

		usedVersion := fresh.GetCredentialAsInt64("_token_version")
		accessToken := strings.TrimSpace(fresh.GetCredential("access_token"))
		if accessToken == "" {
			return nil, false, nil
		}

		httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, s.baseURL()+req.UpstreamPath, nil)
		if err != nil {
			return nil, true, newGrokGatewayError(http.StatusInternalServerError, "api_error", "Failed to build upstream request")
		}
		grok.BuildUpstreamHeaders(httpReq.Header, req.Headers, accessToken, true)

		*totalAttempts++
		resp, err := httpClient.Do(httpReq)
		if err != nil {
			if errors.Is(err, context.Canceled) {
				return nil, true, newGrokGatewayError(http.StatusGatewayTimeout, "timeout_error", "Request canceled")
			}
			return nil, false, newGrokGatewayError(http.StatusBadGateway, "upstream_error", "Upstream connection failed")
		}

		if resp.StatusCode == http.StatusOK {
			plainReader, closeReader, encErr := openPlaintextResponseReader(resp.Body, resp.Header.Values("Content-Encoding"))
			if encErr != nil {
				_ = resp.Body.Close()
				return nil, false, newGrokGatewayError(http.StatusBadGateway, "upstream_error", "Unsupported upstream content encoding")
			}
			body, readErr := readLimited(plainReader, grok.MaxControlResponseBytes)
			closeReader()
			_ = resp.Body.Close()
			if readErr != nil {
				return nil, false, newGrokGatewayError(http.StatusBadGateway, "upstream_error", "Upstream response invalid or exceeded size limit")
			}
			if req.UpstreamPath == grok.PathSettings {
				sanitized, sErr := grok.SanitizeSettingsResponseBody(body)
				if sErr != nil {
					return nil, false, newGrokGatewayError(http.StatusBadGateway, "upstream_error", "Invalid upstream settings payload")
				}
				body = sanitized
			}
			ct := strings.TrimSpace(resp.Header.Get("Content-Type"))
			if ct == "" {
				ct = "application/json"
			}
			return &GrokControlResponse{
				StatusCode:  http.StatusOK,
				ContentType: ct,
				Headers:     grok.ExtractSafeResponseHeaders(resp.Header, http.StatusOK),
				Body:        body,
			}, false, nil
		}

		errBody := readGrokErrorBody(resp, grok.MaxErrorBodyBytes)
		respHeaders := resp.Header.Clone()
		statusCode := resp.StatusCode
		_ = resp.Body.Close()

		switch statusCode {
		case http.StatusUpgradeRequired:
			return nil, true, buildGrokPassthroughError(statusCode, "upgrade_required", "Grok CLI version is outdated; please upgrade", respHeaders, errBody)

		case http.StatusUnauthorized:
			if !forceRefreshed && s.oauthService != nil && *totalAttempts < GrokMaxHTTPAttempts {
				if err := s.checkGatewayStillEnabled(); err != nil {
					return nil, true, err
				}
				forceRefreshed = true
				if refreshedAcc, newProxy, ok := s.refreshAfter401ForMode(ctx, fresh, usedVersion, req.GroupID, deadline, allowMarket); ok {
					fresh = refreshedAcc
					proxyURL = newProxy
					continue
				}
			}
			return nil, false, newGrokGatewayError(http.StatusBadGateway, "upstream_error", "Upstream authentication failed")

		case http.StatusTooManyRequests:
			s.markAccountRateLimited(fresh.ID, respHeaders.Get("Retry-After"), errBody)
			gwErr := newGrokGatewayError(http.StatusTooManyRequests, "rate_limit_error", "Upstream rate limited")
			gwErr.Headers = grok.ExtractSafeResponseHeaders(respHeaders, statusCode)
			return nil, false, gwErr

		case http.StatusForbidden:
			if isGrokAccountBlockedError(errBody) {
				return nil, false, newGrokGatewayError(http.StatusForbidden, "permission_error", "Upstream account unavailable")
			}
			return nil, true, buildGrokPassthroughError(statusCode, "permission_error", "Upstream permission denied", respHeaders, errBody)

		default:
			if statusCode >= 500 {
				return nil, false, sanitizeGrokUpstreamError(statusCode, errBody)
			}
			return nil, true, buildGrokPassthroughError(statusCode, defaultGrokErrorType(statusCode), defaultGrokErrorMessage(statusCode), respHeaders, errBody)
		}
	}
}

func parseGrokRetryAfter(retryAfterHeader string, body []byte, now time.Time) time.Duration {
	if raw := strings.TrimSpace(retryAfterHeader); raw != "" {
		if secs, err := strconv.Atoi(raw); err == nil && secs > 0 {
			return clampGrokCooldown(time.Duration(secs) * time.Second)
		}
		if t, err := http.ParseTime(raw); err == nil && t.After(now) {
			return clampGrokCooldown(t.Sub(now))
		}
	}
	if len(body) > 0 {
		var payload struct {
			RetryAfter int `json:"retry_after"`
		}
		if err := json.Unmarshal(body, &payload); err == nil && payload.RetryAfter > 0 {
			return clampGrokCooldown(time.Duration(payload.RetryAfter) * time.Second)
		}
	}
	return GrokDefaultRateLimitWait
}

func clampGrokCooldown(d time.Duration) time.Duration {
	if d <= 0 {
		return GrokDefaultRateLimitWait
	}
	if d > GrokMaxRateLimitWait {
		return GrokMaxRateLimitWait
	}
	return d
}

func isGrokAccountBlockedError(body []byte) bool {
	if len(body) == 0 {
		return false
	}
	lower := strings.ToLower(string(body))
	return strings.Contains(lower, "userblockedreason") ||
		strings.Contains(lower, "account_blocked") ||
		strings.Contains(lower, "account_suspended") ||
		strings.Contains(lower, "user_blocked")
}

func defaultGrokErrorType(status int) string {
	switch status {
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		return "invalid_request_error"
	case http.StatusForbidden:
		return "permission_error"
	case http.StatusNotFound:
		return "not_found_error"
	case http.StatusRequestEntityTooLarge:
		return "request_too_large"
	case http.StatusUpgradeRequired:
		return "upgrade_required"
	case http.StatusTooManyRequests:
		return "rate_limit_error"
	default:
		return "upstream_error"
	}
}

func defaultGrokErrorMessage(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "Invalid request"
	case http.StatusForbidden:
		return "Upstream permission denied"
	case http.StatusNotFound:
		return "Resource not found"
	case http.StatusRequestEntityTooLarge:
		return "Request body too large"
	case http.StatusUnprocessableEntity:
		return "Unprocessable request"
	case http.StatusUpgradeRequired:
		return "Grok CLI version is outdated; please upgrade"
	case http.StatusTooManyRequests:
		return "Rate limited"
	default:
		return "Upstream request failed"
	}
}

func buildGrokPassthroughError(status int, errType, defaultMsg string, respHeaders http.Header, body []byte) *GrokGatewayError {
	gwErr := &GrokGatewayError{
		Status:  status,
		Type:    errType,
		Message: defaultMsg,
		Headers: grok.ExtractSafeResponseHeaders(respHeaders, status),
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) > 0 && !looksSensitiveErrorMessage(string(trimmed)) {
		ct := strings.TrimSpace(respHeaders.Get("Content-Type"))
		if ct == "" {
			ct = "application/json"
		}
		gwErr.ContentType = ct
		gwErr.RawBody = bytes.Clone(trimmed)
	}
	return gwErr
}

func sanitizeGrokUpstreamError(status int, body []byte) *GrokGatewayError {
	errType := defaultGrokErrorType(status)
	defaultMsg := defaultGrokErrorMessage(status)
	if len(body) > 0 {
		var payload struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
			Message string `json:"message"`
		}
		if err := json.Unmarshal(body, &payload); err == nil {
			msg := strings.TrimSpace(payload.Error.Message)
			if msg == "" {
				msg = strings.TrimSpace(payload.Message)
			}
			if msg != "" && len(msg) <= 512 && !looksSensitiveErrorMessage(msg) {
				cleaned := sanitizeUpstreamErrorMessage(msg)
				if cleaned != "" && !looksSensitiveErrorMessage(cleaned) {
					return newGrokGatewayError(status, errType, cleaned)
				}
			}
		}
	}
	return newGrokGatewayError(status, errType, defaultMsg)
}

const maxGrokUsageLogSessionIDLen = 255

// usageLogSessionID ensures usage_logs.session_id (VARCHAR(255)) never fails
// persistence when a client supplies a >255-byte sticky header (up to 512 bytes).
func usageLogSessionID(stickyKey string) *string {
	if stickyKey == "" {
		return nil
	}
	if len(stickyKey) <= maxGrokUsageLogSessionIDLen {
		sk := stickyKey
		return &sk
	}
	sum := sha256.Sum256([]byte(stickyKey))
	hashed := "sha256:" + hex.EncodeToString(sum[:])
	return &hashed
}

// readGrokErrorBody decodes optional gzip Content-Encoding on upstream error
// responses before bounded reading so classifiers and passthrough callers
// inspect and forward plaintext rather than compressed bytes.
func readGrokErrorBody(resp *http.Response, limit int64) []byte {
	if resp == nil || resp.Body == nil {
		return nil
	}
	reader, closeReader, err := openPlaintextResponseReader(resp.Body, resp.Header.Values("Content-Encoding"))
	if err != nil {
		return nil
	}
	defer closeReader()
	body, _ := readLimited(reader, limit)
	return body
}
