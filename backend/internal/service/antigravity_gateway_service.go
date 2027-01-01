package service

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"mime"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	"github.com/Wei-Shaw/sub2api/internal/pkg/httpclient"
	pkghttputil "github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"golang.org/x/sync/singleflight"
)

// Exact public inbound paths served by the Antigravity gateway.
const (
	AntigravityEndpointStreamGenerateContent    = "/antigravity/v1internal:streamGenerateContent"
	AntigravityEndpointLoadCodeAssist           = "/antigravity/v1internal:loadCodeAssist"
	AntigravityEndpointFetchAvailableModels     = "/antigravity/v1internal:fetchAvailableModels"
	AntigravityEndpointFetchAdminControls       = "/antigravity/v1internal:fetchAdminControls"
	AntigravityEndpointListExperiments          = "/antigravity/v1internal:listExperiments"
	AntigravityEndpointRetrieveUserQuotaSummary = "/antigravity/v1internal:retrieveUserQuotaSummary"
)

// Upstream Cloud Code RPC paths.
const (
	AntigravityUpstreamStreamGenerateContent    = "/v1internal:streamGenerateContent"
	AntigravityUpstreamLoadCodeAssist           = "/v1internal:loadCodeAssist"
	AntigravityUpstreamFetchAvailableModels     = "/v1internal:fetchAvailableModels"
	AntigravityUpstreamFetchAdminControls       = "/v1internal:fetchAdminControls"
	AntigravityUpstreamListExperiments          = "/v1internal:listExperiments"
	AntigravityUpstreamRetrieveUserQuotaSummary = "/v1internal:retrieveUserQuotaSummary"
)

// Sticky TTLs, retry limits, and streaming/drain bounds (I12, I17, I18, S03, V2-B04).
const (
	AntigravityStickyPendingTTL       = 120 * time.Second
	AntigravityStickyConfirmedTTL     = 3600 * time.Second
	AntigravityControlAffinityTTL     = 300 * time.Second
	AntigravityMaxCandidateAccounts   = 3
	AntigravityMaxHTTPAttempts        = 4
	AntigravityMaxUpstreamLifetime    = 20 * time.Minute
	AntigravityStreamIdleTimeout      = 180 * time.Second
	AntigravityResponseHeaderTimeout  = 60 * time.Second
	AntigravityControlTimeout         = 30 * time.Second
	AntigravityDrainMaxDuration       = 30 * time.Second
	AntigravityDrainIdleTimeout       = 10 * time.Second
	AntigravityDrainMaxBytes          = 16 << 20 // 16 MiB
	AntigravityDownstreamWriteTimeout = 30 * time.Second
	AntigravityDefaultRateLimitWait   = 60 * time.Second
	AntigravityMaxRateLimitWait       = time.Hour
	AntigravityTOSViolationCooldown   = 10 * time.Minute
	AntigravityLockHeldRetryDelay     = 200 * time.Millisecond
	AntigravityDefaultSlotTTL         = 15 * time.Minute
	AntigravityMinRequestBudget       = 30 * time.Second
)

// AntigravityStickyClaimStatus reports the atomic outcome of a sticky claim.
type AntigravityStickyClaimStatus string

const (
	AntigravityStickyClaimConfirmed AntigravityStickyClaimStatus = "confirmed"
	AntigravityStickyClaimPending   AntigravityStickyClaimStatus = "pending"
	AntigravityStickyClaimClaimed   AntigravityStickyClaimStatus = "claimed"
)

// AntigravityStickyClaimResult is returned by ClaimPendingNX and ReplaceStaleConfirmedIfAccount.
type AntigravityStickyClaimResult struct {
	Status     AntigravityStickyClaimStatus
	AccountID  int64
	OwnerToken string
}

// AntigravityStickyStore is the dedicated Redis atomic sticky store for Antigravity.
type AntigravityStickyStore interface {
	ClaimPendingNX(ctx context.Context, groupID, apiKeyID int64, sessionKey string, accountID int64, ownerToken string, ttl time.Duration) (AntigravityStickyClaimResult, error)
	ConfirmIfOwner(ctx context.Context, groupID, apiKeyID int64, sessionKey string, accountID int64, ownerToken string, ttl time.Duration) (bool, error)
	ClearIfOwner(ctx context.Context, groupID, apiKeyID int64, sessionKey string, accountID int64, ownerToken string) (bool, error)
	ReplaceStaleConfirmedIfAccount(ctx context.Context, groupID, apiKeyID int64, sessionKey string, staleAccountID, newAccountID int64, newOwnerToken string, pendingTTL time.Duration) (AntigravityStickyClaimResult, error)
	GetControlAffinity(ctx context.Context, groupID, apiKeyID int64) (int64, bool, error)
	SetControlAffinity(ctx context.Context, groupID, apiKeyID, accountID int64, ttl time.Duration) error
}

// AntigravityGatewayError carries an HTTP status, error type, and safe message
// suitable for returning directly to clients (never raw upstream errors or secrets).
type AntigravityGatewayError struct {
	Status    int
	Type      string
	Message   string
	NoRetry   bool
	UserLimit bool
}

func (e *AntigravityGatewayError) Error() string {
	if e == nil {
		return "<nil>"
	}
	return fmt.Sprintf("antigravity gateway %d %s: %s", e.Status, e.Type, e.Message)
}

func newAntigravityGatewayError(status int, errType, msg string) *AntigravityGatewayError {
	return &AntigravityGatewayError{Status: status, Type: errType, Message: msg}
}

// AntigravityStreamRequest contains all validated inputs for streamGenerateContent.
type AntigravityStreamRequest struct {
	APIKey            *APIKey
	User              *User
	Subscription      *UserSubscription
	GroupID           int64
	RawBody           []byte
	DecodedBodyBytes  int64
	ContentEncoding   string
	ContentType       string
	UserAgent         string
	AccountTrack      string
	IPAddress         string
	ClientAttestation *int16
	RequestedModel    string
	ThinkingLevel     string
	SessionKey        string
	RequestID         string
	PayloadHash       string
	RequestDeadline   time.Time
	StartTime         time.Time
	// Writer writes downstream SSE bytes; SetWriteDeadline sets per-write deadline.
	Writer           http.ResponseWriter
	SetWriteDeadline func(deadline time.Time)
	Flush            func()
	// ReleaseUserSlot releases the user/API-key concurrency slot right after
	// upstream drain finishes and before detached billing writes begin.
	ReleaseUserSlot func()
}

// AntigravityControlRequest contains all validated inputs for the 5 control RPCs.
type AntigravityControlRequest struct {
	InboundEndpoint  string
	UpstreamPath     string
	APIKey           *APIKey
	User             *User
	Subscription     *UserSubscription
	GroupID          int64
	RawBody          []byte
	DecodedBody      []byte
	DecodedBodyBytes int64
	ContentEncoding  string
	ContentType      string
	UserAgent        string
	AccountTrack     string
	RequestID        string
	RequestDeadline  time.Time
}

// AntigravityControlResponse is the verified, plaintext JSON response for a control RPC.
type AntigravityControlResponse struct {
	StatusCode  int
	ContentType string
	Body        []byte
}

// AntigravityGatewayService executes native Cloud Code RPC passthrough,
// scheduling, version-guarded refresh/cooldown, SSE parsing, bounded drain,
// and strict pricing settlement.
type AntigravityGatewayService struct {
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
	oauthService          *AntigravityOAuthService
	stickyStore           AntigravityStickyStore
	apiKeyService         *APIKeyService
	cfg                   *config.Config
	userGroupRateResolver *userGroupRateResolver
	market                *MarketRuntime

	cloudCodeBaseURL          string
	nowFunc                   func() time.Time
	streamIdleTimeout         time.Duration
	drainMaxDuration          time.Duration
	drainIdleTimeout          time.Duration
	controlCacheTTL           time.Duration
	controlCacheMaxEntries    int
	controlCacheMaxTotalBytes int64
	controlCache              antigravityControlCache
	controlSF                 singleflight.Group
}

// NewAntigravityGatewayService constructs AntigravityGatewayService.
func NewAntigravityGatewayService(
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
	oauthService *AntigravityOAuthService,
	stickyStore AntigravityStickyStore,
	apiKeyService *APIKeyService,
	cfg *config.Config,
) *AntigravityGatewayService {
	var rateResolver *userGroupRateResolver
	if userGroupRateRepo != nil {
		rateResolver = newUserGroupRateResolver(userGroupRateRepo, nil, defaultUserGroupRateCacheTTL, nil, "service.antigravity_gateway")
	}
	return &AntigravityGatewayService{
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
		apiKeyService:         apiKeyService,
		cfg:                   cfg,
		userGroupRateResolver: rateResolver,
		cloudCodeBaseURL:      antigravity.CloudCodeBaseURL,
		nowFunc:               func() time.Time { return time.Now().UTC() },
	}
}

// SetMarketRuntime wires the process-wide sharing market runtime.
func (s *AntigravityGatewayService) SetMarketRuntime(rt *MarketRuntime) {
	if s != nil {
		s.market = rt
	}
}

// HostedAccountSharedBlocked reports whether every live account of the owner's
// exclusive hosted group is authoritatively confirmed as currently shared.
func (s *AntigravityGatewayService) HostedAccountSharedBlocked(ctx context.Context, apiKey *APIKey, evidence bool) bool {
	if s == nil {
		return false
	}
	return s.market.HostedAccountSharedBlocked(ctx, apiKey, evidence)
}

func (s *AntigravityGatewayService) isRunModeSimple() bool {
	return s != nil && s.cfg != nil && s.cfg.RunMode == config.RunModeSimple
}

func (s *AntigravityGatewayService) marketUserGroupRate(ctx context.Context, userID, groupID int64, groupDefault float64) float64 {
	if s != nil && s.userGroupRateResolver != nil {
		return s.userGroupRateResolver.Resolve(ctx, userID, groupID, groupDefault)
	}
	return groupDefault
}

func antigravityMarketAskGatewayError(err error) *AntigravityGatewayError {
	var unavailable *MarketAskUnavailableError
	var terminal *MarketAskTerminalError
	switch {
	case errors.Is(err, ErrMarketAskCapMissing):
		return &AntigravityGatewayError{
			Status:    http.StatusForbidden,
			Type:      MarketCapRequiredType,
			Message:   MarketCapRequiredGatewayMessage,
			NoRetry:   true,
			UserLimit: true,
		}
	case errors.Is(err, ErrMarketNoSellerUnderCap):
		return &AntigravityGatewayError{
			Status:    http.StatusServiceUnavailable,
			Type:      MarketNoSellerUnderCapType,
			Message:   MarketNoSellerUnderCapMessage,
			NoRetry:   true,
			UserLimit: true,
		}
	case errors.Is(err, ErrMarketAskQueueFull):
		return newAntigravityGatewayError(http.StatusTooManyRequests, "rate_limit_error", "Too many pending requests, please retry later")
	case errors.As(err, &terminal):
		if terminal.CapRequired() {
			return &AntigravityGatewayError{
				Status:    http.StatusForbidden,
				Type:      MarketCapRequiredType,
				Message:   MarketCapRequiredGatewayMessage,
				NoRetry:   true,
				UserLimit: true,
			}
		}
		errType, msg, noRetry := MarketAskReasonAnswer(terminal.Reason)
		return &AntigravityGatewayError{
			Status:    http.StatusServiceUnavailable,
			Type:      errType,
			Message:   msg,
			NoRetry:   noRetry,
			UserLimit: MarketAskReasonIsProductRefusal(terminal.Reason),
		}
	case errors.As(err, &unavailable):
		errType, msg, noRetry := MarketAskReasonAnswer(unavailable.Reason)
		return &AntigravityGatewayError{
			Status:    http.StatusServiceUnavailable,
			Type:      errType,
			Message:   msg,
			NoRetry:   noRetry,
			UserLimit: MarketAskReasonIsProductRefusal(unavailable.Reason),
		}
	default:
		return newAntigravityGatewayError(http.StatusServiceUnavailable, "api_error", "No available Antigravity accounts")
	}
}

// SetCloudCodeBaseURLForTest overrides the upstream Cloud Code base URL for mock tests.
func (s *AntigravityGatewayService) SetCloudCodeBaseURLForTest(baseURL string) {
	if s != nil && strings.TrimSpace(baseURL) != "" {
		s.cloudCodeBaseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	}
}

func (s *AntigravityGatewayService) now() time.Time {
	if s != nil && s.nowFunc != nil {
		return s.nowFunc()
	}
	return time.Now().UTC()
}

func (s *AntigravityGatewayService) baseURL() string {
	if s != nil && s.cloudCodeBaseURL != "" {
		return s.cloudCodeBaseURL
	}
	return antigravity.CloudCodeBaseURL
}

func (s *AntigravityGatewayService) defaultUserAgent() string {
	if s != nil && s.cfg != nil {
		if ua := strings.TrimSpace(s.cfg.AntigravityOAuth.UserAgent); ua != "" {
			return ua
		}
	}
	return antigravity.DefaultUserAgent
}

func (s *AntigravityGatewayService) refreshWindow() time.Duration {
	if s != nil && s.oauthService != nil {
		return s.oauthService.refreshWindow()
	}
	return AntigravityMaxRefreshWindow
}

func (s *AntigravityGatewayService) streamIdleDur() time.Duration {
	if s != nil && s.streamIdleTimeout > 0 {
		return s.streamIdleTimeout
	}
	return AntigravityStreamIdleTimeout
}

func (s *AntigravityGatewayService) drainMaxDur() time.Duration {
	if s != nil && s.drainMaxDuration > 0 {
		return s.drainMaxDuration
	}
	return AntigravityDrainMaxDuration
}

func (s *AntigravityGatewayService) drainIdleDur() time.Duration {
	if s != nil && s.drainIdleTimeout > 0 {
		return s.drainIdleTimeout
	}
	return AntigravityDrainIdleTimeout
}

func (s *AntigravityGatewayService) controlCacheTTLDuration() time.Duration {
	if s != nil && s.controlCacheTTL > 0 {
		return s.controlCacheTTL
	}
	return AntigravityControlCacheTTL
}

func (s *AntigravityGatewayService) controlCacheMaxSize() int {
	if s != nil && s.controlCacheMaxEntries > 0 {
		return s.controlCacheMaxEntries
	}
	return AntigravityControlCacheMaxEntries
}

func (s *AntigravityGatewayService) controlCacheMaxBytes() int64 {
	if s != nil && s.controlCacheMaxTotalBytes > 0 {
		return s.controlCacheMaxTotalBytes
	}
	return AntigravityControlCacheMaxTotalBytes
}

// antigravityForbidRedirects blocks all 3xx redirects so bearer tokens are never
// leaked to another host or unexpected endpoint (I08).
func antigravityForbidRedirects(_ *http.Request, _ []*http.Request) error {
	return http.ErrUseLastResponse
}

// newUpstreamHTTPClient borrows a shared Transport from httpclient.GetClient
// using a FIXED ResponseHeaderTimeout so the unbounded process-wide pool cache
// never fragments on per-request remaining deadlines (B1). Per-request deadlines
// are enforced strictly via request context.
func (s *AntigravityGatewayService) newUpstreamHTTPClient(proxyURL string, fixedResponseHeaderTimeout time.Duration) (*http.Client, error) {
	if fixedResponseHeaderTimeout <= 0 {
		fixedResponseHeaderTimeout = AntigravityResponseHeaderTimeout
	}
	base, err := httpclient.GetClient(httpclient.Options{
		ProxyURL:              strings.TrimSpace(proxyURL),
		Timeout:               0,
		ResponseHeaderTimeout: fixedResponseHeaderTimeout,
	})
	if err != nil {
		return nil, err
	}
	// Lightweight per-request client reusing the shared Transport without mutating it (I08).
	return &http.Client{
		Transport:     base.Transport,
		CheckRedirect: antigravityForbidRedirects,
	}, nil
}

func (s *AntigravityGatewayService) resolveStrictAccountProxyURL(ctx context.Context, account *Account) (string, error) {
	if account == nil {
		return "", newAntigravityGatewayError(http.StatusServiceUnavailable, "api_error", "Upstream account unavailable")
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

// accountBelongsToAdminGroup checks ONLY ordinary admin GroupIDs (never
// MarketGroupIDs or cross-group fallback) so Simple mode stays strictly
// same-group authorized (I07).
func accountBelongsToAdminGroup(account *Account, groupID int64) bool {
	if account == nil || groupID <= 0 {
		return false
	}
	for _, gid := range account.GroupIDs {
		if gid == groupID {
			return true
		}
	}
	return false
}

func (s *AntigravityGatewayService) buildUpstreamRequest(
	ctx context.Context,
	upstreamPath string,
	rawQuery string,
	rawBody []byte,
	contentEncoding string,
	contentType string,
	userAgent string,
	accountTrack string,
	accessToken string,
) (*http.Request, error) {
	target := s.baseURL() + upstreamPath
	if rawQuery != "" {
		target += "?" + rawQuery
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(rawBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(accessToken))

	ct := "application/json"
	if trimmedCT := strings.TrimSpace(contentType); trimmedCT != "" {
		if mediaType, _, parseErr := mime.ParseMediaType(trimmedCT); parseErr == nil && strings.EqualFold(mediaType, "application/json") {
			ct = trimmedCT
		}
	}
	req.Header.Set("Content-Type", ct)

	ua := s.defaultUserAgent()
	if trimmedUA := strings.TrimSpace(userAgent); trimmedUA != "" && len(trimmedUA) <= antigravity.MaxClientUserAgentBytes && !antigravity.HasControlChar(trimmedUA) {
		ua = trimmedUA
	}
	req.Header.Set("User-Agent", ua)

	if contentEncoding == pkghttputil.ContentEncodingGzip {
		req.Header.Set("Content-Encoding", pkghttputil.ContentEncodingGzip)
	}
	if track := strings.TrimSpace(accountTrack); track != "" && len(track) <= antigravity.MaxAccountTrackBytes && !antigravity.HasControlChar(track) {
		req.Header.Set("X-Aicode-Account-Track", track)
	}
	return req, nil
}

func (s *AntigravityGatewayService) listRawSchedulableAccounts(ctx context.Context, groupID int64) ([]Account, error) {
	if s.schedulerSnapshot != nil {
		gid := groupID
		raw, _, err := s.schedulerSnapshot.ListSchedulableAccounts(ctx, &gid, PlatformAntigravity, true)
		return raw, err
	}
	if s.accountRepo != nil {
		return s.accountRepo.ListSchedulableByGroupIDAndPlatform(ctx, groupID, PlatformAntigravity)
	}
	return nil, newAntigravityGatewayError(http.StatusServiceUnavailable, "api_error", "Scheduler unavailable")
}

func (s *AntigravityGatewayService) listEligibleCandidates(ctx context.Context, groupID int64, excluded map[int64]struct{}) ([]Account, error) {
	raw, err := s.listRawSchedulableAccounts(ctx, groupID)
	if err != nil {
		return nil, err
	}
	candidates := make([]Account, 0, len(raw))
	for i := range raw {
		acc := raw[i]
		if _, skip := excluded[acc.ID]; skip {
			continue
		}
		if !acc.IsAntigravitySchedulable() {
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

func (s *AntigravityGatewayService) listMarketStreamCandidates(
	ctx context.Context,
	req *AntigravityStreamRequest,
	excluded map[int64]struct{},
) ([]Account, map[int64]*MarketSelection, error) {
	group := req.APIKey.Group
	if group == nil || (!group.MarketTier && s.market == nil) {
		cands, err := s.listEligibleCandidates(ctx, req.GroupID, excluded)
		return cands, nil, err
	}

	dispatch := marketDispatchFromContext(ctx)
	pricingFn := AntigravityMarketModelPricingFunc(s.billingService)
	priceCheck := func() bool {
		_, ok := CachedMultiPlatformMarketPrice(ctx, dispatch, group, req.RequestedModel, pricingFn, s.marketUserGroupRate)
		return ok
	}
	modelRateZero := func() bool {
		return MultiPlatformAskModelRateZero(dispatch, group, req.RequestedModel)
	}

	if group.IsMarketAsk() {
		if s.isRunModeSimple() {
			return nil, nil, newAntigravityGatewayError(http.StatusServiceUnavailable, "api_error", "No available Antigravity accounts")
		}
		capRate, err := s.market.CheckMultiPlatformAskGates(ctx, group, req.RequestedModel, priceCheck, modelRateZero)
		if err != nil {
			return nil, nil, antigravityMarketAskGatewayError(err)
		}
		raw, err := s.listRawSchedulableAccounts(ctx, req.GroupID)
		if err != nil {
			return nil, nil, newAntigravityGatewayError(http.StatusServiceUnavailable, "api_error", "Failed to list available accounts")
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
			if !acc.isAntigravitySchedulableAt(now) || !accountAllowsUser(ctx, acc) {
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
				return nil, nil, antigravityMarketAskGatewayError(ErrMarketNoSellerUnderCap)
			}
			return nil, nil, newAntigravityGatewayError(http.StatusServiceUnavailable, "api_error", "No available Antigravity accounts")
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
		return nil, nil, newAntigravityGatewayError(http.StatusServiceUnavailable, "api_error", "Failed to list available accounts")
	}
	now := s.now()
	candidates := make([]Account, 0, len(raw))
	selections := make(map[int64]*MarketSelection, len(raw))
	for i := range raw {
		acc := raw[i]
		if _, skip := excluded[acc.ID]; skip {
			continue
		}
		if !acc.isAntigravitySchedulableAt(now) {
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

func (s *AntigravityGatewayService) listControlCandidates(ctx context.Context, group *Group, groupID int64, excluded map[int64]struct{}) ([]Account, error) {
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
		if !acc.isAntigravitySchedulableAt(now) {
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

func (s *AntigravityGatewayService) sortCandidatesByLoadForGroup(ctx context.Context, group *Group, candidates []Account) {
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

func (s *AntigravityGatewayService) sortCandidatesByLoad(ctx context.Context, candidates []Account) {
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
	// Shuffle first so ties at equal load rate are randomized (S02), then stable sort (N3).
	for i := len(candidates) - 1; i > 0; i-- {
		j := cryptoRandIntn(i + 1)
		candidates[i], candidates[j] = candidates[j], candidates[i]
	}
	slices.SortStableFunc(candidates, func(a, b Account) int {
		return cmp.Compare(loadByID[a.ID], loadByID[b.ID])
	})
}

func accountBelongsToMarketGroup(account *Account, groupID int64) bool {
	return account != nil && groupID > 0 && slices.Contains(account.MarketGroupIDs, groupID)
}

func (s *AntigravityGatewayService) verifyAuthoritativeAccount(ctx context.Context, accountID, groupID int64) (*Account, string, error) {
	return s.verifyAuthoritativeAccountForMode(ctx, accountID, groupID, false, false)
}

func (s *AntigravityGatewayService) verifyAuthoritativeAccountForMode(ctx context.Context, accountID, groupID int64, allowMarket, controlPath bool) (*Account, string, error) {
	if s.accountRepo == nil {
		return nil, "", ErrAccountNotFound
	}
	fresh, err := s.accountRepo.GetByID(ctx, accountID)
	if err != nil {
		return nil, "", err
	}
	if fresh == nil || fresh.Type != AccountTypeOAuth || !IsAntigravityAccountUsable(fresh.Platform, fresh.Credentials) {
		return nil, "", ErrAntigravityAccountNotManageable
	}
	if !fresh.IsAntigravitySchedulable() {
		return nil, "", ErrAntigravityAccountNotManageable
	}
	inGroup := accountBelongsToAdminGroup(fresh, groupID)
	if allowMarket {
		inGroup = inGroup || accountBelongsToMarketGroup(fresh, groupID)
	}
	if !inGroup {
		return nil, "", ErrAntigravityAccountNotManageable
	}
	if controlPath && !allowMarket && s.market != nil && s.market.marketAccountListed(fresh) {
		return nil, "", ErrAntigravityAccountNotManageable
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

func (s *AntigravityGatewayService) acquireAccountSlot(ctx context.Context, acc *Account) (*AcquireResult, error) {
	if s.concurrencyService == nil {
		return &AcquireResult{Acquired: true, ReleaseFunc: func() {}}, nil
	}
	return s.concurrencyService.AcquireAccountSlot(ctx, acc.ID, acc.Concurrency)
}

type preRefreshOutcome int

const (
	preRefreshOK preRefreshOutcome = iota
	preRefreshSkipCandidate
)

// revalidateRefreshedAccount verifies group membership, schedulability, deny
// list, and strict proxy eligibility on a refreshed/re-read Account (S2).
func (s *AntigravityGatewayService) revalidateRefreshedAccount(ctx context.Context, acc *Account, groupID int64) (string, bool) {
	return s.revalidateRefreshedAccountForMode(ctx, acc, groupID, false)
}

func (s *AntigravityGatewayService) revalidateRefreshedAccountForMode(ctx context.Context, acc *Account, groupID int64, allowMarket bool) (string, bool) {
	if acc == nil || acc.Type != AccountTypeOAuth || !IsAntigravityAccountUsable(acc.Platform, acc.Credentials) {
		return "", false
	}
	if !acc.IsAntigravitySchedulable() {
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

func isPermanentRefreshError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrAntigravityAccountNotManageable) || errors.Is(err, ErrAccountNotFound) {
		return true
	}
	if oauthErr, ok := antigravity.AsOAuthError(err); ok {
		return oauthErr.Kind == antigravity.ErrKindAccountAuthRevoked
	}
	return false
}

func (s *AntigravityGatewayService) maybePreRefresh(ctx context.Context, fresh *Account, proxyURL string, groupID int64, deadline time.Time) (*Account, string, preRefreshOutcome) {
	return s.maybePreRefreshForMode(ctx, fresh, proxyURL, groupID, deadline, false)
}

func (s *AntigravityGatewayService) maybePreRefreshForMode(ctx context.Context, fresh *Account, proxyURL string, groupID int64, deadline time.Time, allowMarket bool) (*Account, string, preRefreshOutcome) {
	accessToken := strings.TrimSpace(fresh.GetCredential("access_token"))
	needRefresh := accessToken == ""
	if !needRefresh && s.oauthService != nil {
		refresher := NewAntigravityTokenRefresher(s.oauthService)
		needRefresh = refresher.NeedsRefresh(fresh, s.refreshWindow())
	}
	if !needRefresh {
		return fresh, proxyURL, preRefreshOK
	}
	if s.oauthService == nil {
		if accessToken == "" || isTokenExpired(fresh, s.now()) {
			return nil, "", preRefreshSkipCandidate
		}
		return fresh, proxyURL, preRefreshOK
	}

	version := fresh.GetCredentialAsInt64("_token_version")
	res, err := s.oauthService.RefreshForGateway(ctx, fresh.ID, version, accessToken == "")
	if err != nil {
		// S2: never fall back to an old token on revocation or non-manageable errors.
		if isPermanentRefreshError(err) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, "", preRefreshSkipCandidate
		}
		if accessToken != "" && !isTokenExpired(fresh, s.now()) {
			return fresh, proxyURL, preRefreshOK
		}
		return nil, "", preRefreshSkipCandidate
	}
	if res == nil {
		return fresh, proxyURL, preRefreshOK
	}
	switch res.Outcome {
	case AntigravityRefreshOutcomeRefreshed, AntigravityRefreshOutcomeAlreadyRefreshed:
		if res.Account != nil {
			if newProxy, ok := s.revalidateRefreshedAccountForMode(ctx, res.Account, groupID, allowMarket); ok {
				return res.Account, newProxy, preRefreshOK
			}
			// Refreshed account became unusable/moved/denied/proxy-broken: skip candidate.
			return nil, "", preRefreshSkipCandidate
		}
		if accessToken != "" && !isTokenExpired(fresh, s.now()) {
			return fresh, proxyURL, preRefreshOK
		}
		return nil, "", preRefreshSkipCandidate
	case AntigravityRefreshOutcomeLockHeld:
		wait := AntigravityLockHeldRetryDelay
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
		reread, rErr := s.accountRepo.GetByID(ctx, fresh.ID)
		if rErr == nil && reread != nil {
			if newProxy, ok := s.revalidateRefreshedAccountForMode(ctx, reread, groupID, allowMarket); ok &&
				strings.TrimSpace(reread.GetCredential("access_token")) != "" && !isTokenExpired(reread, s.now()) {
				return reread, newProxy, preRefreshOK
			}
			// If reread explicitly showed account became invalid, skip instead of falling back.
			if _, ok := s.revalidateRefreshedAccountForMode(ctx, reread, groupID, allowMarket); !ok {
				return nil, "", preRefreshSkipCandidate
			}
		}
		if accessToken != "" && !isTokenExpired(fresh, s.now()) {
			return fresh, proxyURL, preRefreshOK
		}
		return nil, "", preRefreshSkipCandidate
	default:
		return fresh, proxyURL, preRefreshOK
	}
}

func isTokenExpired(account *Account, now time.Time) bool {
	if account == nil {
		return true
	}
	exp := account.GetCredentialAsTime("expires_at")
	if exp == nil {
		return false
	}
	return !now.Before(*exp)
}

func (s *AntigravityGatewayService) checkGatewayStillEnabled() error {
	if !domain.AntigravityGatewayEnabled() {
		return newAntigravityGatewayError(http.StatusNotFound, "not_found_error", "Antigravity gateway is disabled")
	}
	return nil
}

// HandleStreamGenerateContent handles POST /antigravity/v1internal:streamGenerateContent.
func (s *AntigravityGatewayService) HandleStreamGenerateContent(ctx context.Context, req *AntigravityStreamRequest) error {
	if err := s.checkGatewayStillEnabled(); err != nil {
		return err
	}
	if req == nil || req.APIKey == nil || req.User == nil || req.Writer == nil {
		return newAntigravityGatewayError(http.StatusInternalServerError, "api_error", "Invalid stream request state")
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
		deadline = s.now().Add(AntigravityMaxUpstreamLifetime)
	}
	// B3: enforce unified budgetCtx across selection, Redis, DB, proxy, refresh, and upstream.
	budgetCtx, cancelBudget := context.WithDeadline(ctx, deadline)
	defer cancelBudget()
	budgetCtx = WithMarketDispatch(budgetCtx, req.APIKey)

	if s.HostedAccountSharedBlocked(budgetCtx, req.APIKey, false) {
		return &AntigravityGatewayError{
			Status:    http.StatusForbidden,
			Type:      HostedAccountSharedErrorType,
			Message:   HostedAccountSharedMessage,
			NoRetry:   true,
			UserLimit: true,
		}
	}
	if MarketAskKeyMissingCap(req.APIKey) {
		return antigravityMarketAskGatewayError(ErrMarketAskCapMissing)
	}

	startTime := req.StartTime
	if startTime.IsZero() {
		startTime = s.now()
	}

	// Build candidate list and honor Redis sticky binding when sessionKey is present.
	excluded := make(map[int64]struct{})
	ownerToken := randomOwnerToken()
	stickyAccountID := int64(0)
	stickyClaimedOwner := ""
	stickyIsConfirmed := false
	stickyActive := false

	candidates, marketSelections, err := s.listMarketStreamCandidates(budgetCtx, req, excluded)
	if err != nil {
		var gwErr *AntigravityGatewayError
		if errors.As(err, &gwErr) {
			return gwErr
		}
		return newAntigravityGatewayError(http.StatusServiceUnavailable, "api_error", "Failed to list available accounts")
	}
	if len(candidates) == 0 {
		if MarketSharedEvidence(budgetCtx) && s.HostedAccountSharedBlocked(budgetCtx, req.APIKey, true) {
			return &AntigravityGatewayError{
				Status:    http.StatusForbidden,
				Type:      HostedAccountSharedErrorType,
				Message:   HostedAccountSharedMessage,
				NoRetry:   true,
				UserLimit: true,
			}
		}
		return newAntigravityGatewayError(http.StatusServiceUnavailable, "api_error", "No available Antigravity accounts")
	}

	if req.SessionKey != "" && s.stickyStore != nil {
		firstCandidateID := candidates[0].ID
		claim, cErr := s.stickyStore.ClaimPendingNX(budgetCtx, req.GroupID, req.APIKey.ID, req.SessionKey, firstCandidateID, ownerToken, AntigravityStickyPendingTTL)
		if cErr != nil {
			slog.Warn("antigravity_gateway.sticky_claim_failed", "request_id", req.RequestID, "error", cErr)
		} else if claim.AccountID > 0 {
			stickyActive = true
			switch claim.Status {
			case AntigravityStickyClaimClaimed:
				stickyAccountID = claim.AccountID
				stickyClaimedOwner = ownerToken
			case AntigravityStickyClaimConfirmed:
				// Check whether the confirmed account is still eligible.
				if containsAccountID(candidates, claim.AccountID) {
					stickyAccountID = claim.AccountID
					stickyClaimedOwner = claim.OwnerToken
					stickyIsConfirmed = true
				} else {
					// B10: atomically replace stale confirmed binding with new pending.
					rep, rErr := s.stickyStore.ReplaceStaleConfirmedIfAccount(budgetCtx, req.GroupID, req.APIKey.ID, req.SessionKey, claim.AccountID, firstCandidateID, ownerToken, AntigravityStickyPendingTTL)
					if rErr == nil && rep.Status == AntigravityStickyClaimClaimed {
						stickyAccountID = rep.AccountID
						stickyClaimedOwner = ownerToken
					} else if rErr == nil && rep.AccountID > 0 {
						stickyAccountID = rep.AccountID
						stickyClaimedOwner = rep.OwnerToken
						stickyIsConfirmed = rep.Status == AntigravityStickyClaimConfirmed
					}
				}
			default:
				// pending owned by another in-flight request
				stickyAccountID = claim.AccountID
				stickyClaimedOwner = claim.OwnerToken
			}
			// Move sticky candidate to front if present. On ask tiers, only
			// promote sticky if it matches the cheapest available ask so a
			// raised ask never bypasses cheaper sellers.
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
			_, _ = s.stickyStore.ClearIfOwner(clearCtx, req.GroupID, req.APIKey.ID, req.SessionKey, stickyAccountID, ownerToken)
		}
	}()

	for idx := 0; idx < len(candidates) && distinctTried < AntigravityMaxCandidateAccounts && totalAttempts < AntigravityMaxHTTPAttempts; idx++ {
		if err := s.checkGatewayStillEnabled(); err != nil {
			return err
		}
		if !s.now().Before(deadline) {
			if lastErr != nil {
				return lastErr
			}
			return newAntigravityGatewayError(http.StatusGatewayTimeout, "timeout_error", "Request deadline exceeded")
		}
		cand := candidates[idx]
		if _, skip := excluded[cand.ID]; skip {
			continue
		}
		excluded[cand.ID] = struct{}{}
		distinctTried++

		// Execute each attempt in its own function so defer closes resp.Body
		// BEFORE releasing the account slot, with zero defer pile-up across retries.
		outcome := s.attemptStream(budgetCtx, req, cand, marketSelections[cand.ID], deadline, startTime, &totalAttempts, func(accountID int64) {
			committed = true
			if req.SessionKey != "" && s.stickyStore != nil {
				confCtx, confCancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer confCancel()
				if stickyActive && accountID == stickyAccountID && stickyClaimedOwner == ownerToken {
					_, _ = s.stickyStore.ConfirmIfOwner(confCtx, req.GroupID, req.APIKey.ID, req.SessionKey, accountID, ownerToken, AntigravityStickyConfirmedTTL)
				} else if stickyActive && stickyClaimedOwner == ownerToken && stickyAccountID > 0 {
					// S1: Failover committed on B — clear our own stale pending A and attempt to bind/confirm B.
					_, _ = s.stickyStore.ClearIfOwner(confCtx, req.GroupID, req.APIKey.ID, req.SessionKey, stickyAccountID, ownerToken)
					newTok := randomOwnerToken()
					if cRes, cErr := s.stickyStore.ClaimPendingNX(confCtx, req.GroupID, req.APIKey.ID, req.SessionKey, accountID, newTok, AntigravityStickyPendingTTL); cErr == nil && cRes.Status == AntigravityStickyClaimClaimed {
						_, _ = s.stickyStore.ConfirmIfOwner(confCtx, req.GroupID, req.APIKey.ID, req.SessionKey, accountID, newTok, AntigravityStickyConfirmedTTL)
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
		// S1: if a confirmed sticky account failed authoritative DB validation
		// (not transient slot capacity), migrate sticky atomically before trying next candidate.
		if outcome.staleAccount && stickyActive && stickyIsConfirmed && cand.ID == stickyAccountID && req.SessionKey != "" && s.stickyStore != nil {
			if nextIdx := idx + 1; nextIdx < len(candidates) {
				nextID := candidates[nextIdx].ID
				rep, rErr := s.stickyStore.ReplaceStaleConfirmedIfAccount(budgetCtx, req.GroupID, req.APIKey.ID, req.SessionKey, cand.ID, nextID, ownerToken, AntigravityStickyPendingTTL)
				if rErr == nil && rep.Status == AntigravityStickyClaimClaimed {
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
		return &AntigravityGatewayError{
			Status:    http.StatusForbidden,
			Type:      HostedAccountSharedErrorType,
			Message:   HostedAccountSharedMessage,
			NoRetry:   true,
			UserLimit: true,
		}
	}
	if !hadRealFailure && req.APIKey.Group != nil && req.APIKey.Group.IsMarketAsk() {
		if capRate := marketAskCap(budgetCtx); capRate != nil && s.market.ConfirmMultiPlatformNoSellerUnderCap(budgetCtx, req.APIKey.Group, *capRate, false) {
			return antigravityMarketAskGatewayError(ErrMarketNoSellerUnderCap)
		}
	}
	if lastErr != nil {
		return lastErr
	}
	return newAntigravityGatewayError(http.StatusServiceUnavailable, "api_error", "No available Antigravity accounts")
}

type streamAttemptOutcome struct {
	committed         bool
	stopRetry         bool
	staleAccount      bool
	marketInvalidated bool
	err               error
}

func (s *AntigravityGatewayService) attemptStream(
	reqCtx context.Context,
	req *AntigravityStreamRequest,
	candidate Account,
	marketSel *MarketSelection,
	deadline time.Time,
	startTime time.Time,
	totalAttempts *int,
	onCommit func(accountID int64),
	releaseUserSlot func(),
) streamAttemptOutcome {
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
		return streamAttemptOutcome{
			stopRetry: true,
			err:       newAntigravityGatewayError(http.StatusServiceUnavailable, "api_error", "Concurrency control unavailable"),
		}
	}
	if !slotRes.Acquired {
		return streamAttemptOutcome{
			err: newAntigravityGatewayError(http.StatusTooManyRequests, "rate_limit_error", "All available accounts are busy"),
		}
	}
	releaseAccountSlotOnce := sync.Once{}
	releaseAccountSlot := func() {
		releaseAccountSlotOnce.Do(slotRes.ReleaseFunc)
	}
	defer releaseAccountSlot()

	allowMarket := marketSel.IsBuyer()
	// Step 2: Authoritative DB re-read + proxy validation (I06, fail-closed).
	fresh, proxyURL, err := s.verifyAuthoritativeAccountForMode(reqCtx, candidate.ID, req.GroupID, allowMarket, false)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return streamAttemptOutcome{stopRetry: true, err: newAntigravityGatewayError(http.StatusGatewayTimeout, "timeout_error", "Request canceled")}
		}
		return streamAttemptOutcome{staleAccount: true}
	}

	// Step 3: On-demand pre-refresh (S2: re-validates refreshed account and proxy URL).
	fresh, proxyURL, pr := s.maybePreRefreshForMode(reqCtx, fresh, proxyURL, req.GroupID, deadline, allowMarket)
	if pr == preRefreshSkipCandidate || fresh == nil {
		return streamAttemptOutcome{staleAccount: true}
	}

	// Step 3.5: Authoritative pre-send market admission / hosted owner exclusivity check.
	var marketAttempt *MarketAttempt
	group := req.APIKey.Group
	if marketSel != nil {
		marketAttempt = &MarketAttempt{Selection: marketSel}
		dispatch := marketDispatchFromContext(reqCtx)
		pricingFn := AntigravityMarketModelPricingFunc(s.billingService)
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
				return streamAttemptOutcome{stopRetry: true, err: antigravityMarketAskGatewayError(terminal)}
			}
			if errors.Is(admitErr, context.Canceled) || errors.Is(admitErr, context.DeadlineExceeded) {
				return streamAttemptOutcome{stopRetry: true, err: newAntigravityGatewayError(http.StatusGatewayTimeout, "timeout_error", "Request canceled")}
			}
			return streamAttemptOutcome{
				staleAccount:      true,
				marketInvalidated: errors.Is(admitErr, ErrMarketListingInvalidated),
			}
		}
	} else if s.market != nil && group != nil && group.UsesHostedUsage() && group.IsExclusive && fresh.OwnerUserID != nil {
		if ownerErr := s.market.VerifyHostedOwnerNotListed(reqCtx, fresh, group, s.isRunModeSimple()); ownerErr != nil {
			if errors.Is(ownerErr, context.Canceled) || errors.Is(ownerErr, context.DeadlineExceeded) {
				return streamAttemptOutcome{stopRetry: true, err: newAntigravityGatewayError(http.StatusGatewayTimeout, "timeout_error", "Request canceled")}
			}
			return streamAttemptOutcome{
				staleAccount:      true,
				marketInvalidated: errors.Is(ownerErr, ErrMarketListingInvalidated),
			}
		}
	}

	// Step 4: Send upstream request (at most 1 force-refresh retry on 401 within this slot).
	forceRefreshed := false
	for {
		if *totalAttempts >= AntigravityMaxHTTPAttempts {
			return streamAttemptOutcome{err: newAntigravityGatewayError(http.StatusBadGateway, "upstream_error", "Upstream retry budget exhausted")}
		}
		if err := s.checkGatewayStillEnabled(); err != nil {
			return streamAttemptOutcome{stopRetry: true, err: err}
		}
		if err := reqCtx.Err(); err != nil {
			return streamAttemptOutcome{stopRetry: true, err: newAntigravityGatewayError(http.StatusGatewayTimeout, "timeout_error", "Request canceled")}
		}
		if !s.now().Before(deadline) {
			return streamAttemptOutcome{stopRetry: true, err: newAntigravityGatewayError(http.StatusGatewayTimeout, "timeout_error", "Request deadline exceeded")}
		}

		// B1: fixed ResponseHeaderTimeout keeps shared Transport cache bounded.
		httpClient, err := s.newUpstreamHTTPClient(proxyURL, AntigravityResponseHeaderTimeout)
		if err != nil {
			return streamAttemptOutcome{staleAccount: true}
		}

		usedVersion := fresh.GetCredentialAsInt64("_token_version")
		accessToken := strings.TrimSpace(fresh.GetCredential("access_token"))
		if accessToken == "" {
			return streamAttemptOutcome{staleAccount: true}
		}

		// upstreamCtx survives client disconnect after streaming starts so bounded drain can complete (I17).
		upstreamCtx, cancelUpstream := context.WithDeadline(context.WithoutCancel(reqCtx), deadline)
		httpReq, err := s.buildUpstreamRequest(
			upstreamCtx,
			AntigravityUpstreamStreamGenerateContent,
			"alt=sse",
			req.RawBody,
			req.ContentEncoding,
			req.ContentType,
			req.UserAgent,
			req.AccountTrack,
			accessToken,
		)
		if err != nil {
			cancelUpstream()
			return streamAttemptOutcome{stopRetry: true, err: newAntigravityGatewayError(http.StatusInternalServerError, "api_error", "Failed to build upstream request")}
		}

		// B2: cancel header wait promptly if client disconnects before response starts.
		// Hand stopHeaderCancel directly to streamOKResponse (or keep active while
		// reading non-200 error bodies) so there is zero disconnect-watch gap.
		stopHeaderCancel := context.AfterFunc(reqCtx, cancelUpstream)
		*totalAttempts++
		resp, err := httpClient.Do(httpReq)
		if err != nil {
			stopHeaderCancel()
			cancelUpstream()
			if reqCtx.Err() != nil {
				return streamAttemptOutcome{stopRetry: true, err: newAntigravityGatewayError(http.StatusGatewayTimeout, "timeout_error", "Request canceled")}
			}
			if isPreConnectTransportError(err) {
				return streamAttemptOutcome{err: newAntigravityGatewayError(http.StatusBadGateway, "upstream_error", "Upstream connection failed")}
			}
			// S04: body may already have been sent and header read timed out; do not replay.
			slog.Warn("antigravity_gateway.header_timeout_no_replay", "request_id", req.RequestID, "account_id", fresh.ID)
			return streamAttemptOutcome{
				stopRetry: true,
				err:       newAntigravityGatewayError(http.StatusGatewayTimeout, "timeout_error", "Upstream response timed out"),
			}
		}

		if resp.StatusCode == http.StatusOK {
			return s.streamOKResponse(reqCtx, req, fresh, marketAttempt, resp, stopHeaderCancel, cancelUpstream, deadline, startTime, onCommit, releaseAccountSlot, releaseUserSlot)
		}

		// Non-200 error handling: read bounded error body (64 KiB + 1) while
		// stopHeaderCancel stays active, then stop and close immediately.
		errBody, _ := readLimited(resp.Body, antigravity.MaxErrorBodyBytes)
		_ = resp.Body.Close()
		stopHeaderCancel()
		cancelUpstream()

		switch resp.StatusCode {
		case http.StatusUnauthorized:
			if !forceRefreshed && s.oauthService != nil && *totalAttempts < AntigravityMaxHTTPAttempts {
				if err := s.checkGatewayStillEnabled(); err != nil {
					return streamAttemptOutcome{stopRetry: true, err: err}
				}
				forceRefreshed = true
				refRes, refErr := s.oauthService.RefreshForGateway(reqCtx, fresh.ID, usedVersion, true)
				if refErr == nil && refRes != nil && refRes.Account != nil &&
					(refRes.Outcome == AntigravityRefreshOutcomeRefreshed || refRes.Outcome == AntigravityRefreshOutcomeAlreadyRefreshed) {
					// S2: re-validate group, schedulability, deny list, and fresh proxy URL after refresh.
					if newProxy, ok := s.revalidateRefreshedAccountForMode(reqCtx, refRes.Account, req.GroupID, allowMarket); ok {
						fresh = refRes.Account
						proxyURL = newProxy
						continue
					}
					return streamAttemptOutcome{staleAccount: true, err: newAntigravityGatewayError(http.StatusBadGateway, "upstream_error", "Upstream account unavailable")}
				}
			}
			return streamAttemptOutcome{err: newAntigravityGatewayError(http.StatusBadGateway, "upstream_error", "Upstream authentication failed")}

		case http.StatusTooManyRequests:
			cooldown := parseAntigravityRetryCooldown(resp.Header.Get("Retry-After"), errBody, s.now())
			if s.oauthService != nil {
				markCtx, markCancel := context.WithTimeout(context.Background(), 5*time.Second)
				_ = s.oauthService.MarkRateLimitedIfVersion(markCtx, fresh.ID, usedVersion, s.now().Add(cooldown))
				markCancel()
			}
			return streamAttemptOutcome{err: newAntigravityGatewayError(http.StatusTooManyRequests, "rate_limit_error", "Upstream rate limited")}

		case http.StatusForbidden:
			if isAntigravityTOSViolation(errBody) {
				slog.Warn("antigravity_gateway.tos_violation", "request_id", req.RequestID, "account_id", fresh.ID)
				if s.oauthService != nil {
					markCtx, markCancel := context.WithTimeout(context.Background(), 5*time.Second)
					_ = s.oauthService.MarkTOSViolationIfVersion(markCtx, fresh.ID, usedVersion, s.now().Add(AntigravityTOSViolationCooldown), AntigravityTOSViolationReasonPrefix+"tos_violation")
					markCancel()
				}
				return streamAttemptOutcome{err: newAntigravityGatewayError(http.StatusForbidden, "permission_error", "Upstream account unavailable")}
			}
			return streamAttemptOutcome{
				stopRetry: true,
				err:       sanitizeUpstreamErrorResponse(resp.StatusCode, errBody),
			}

		case http.StatusBadRequest, http.StatusNotFound, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity:
			return streamAttemptOutcome{
				stopRetry: true,
				err:       sanitizeUpstreamErrorResponse(resp.StatusCode, errBody),
			}

		default:
			if resp.StatusCode >= 500 {
				return streamAttemptOutcome{err: sanitizeUpstreamErrorResponse(resp.StatusCode, errBody)}
			}
			return streamAttemptOutcome{
				stopRetry: true,
				err:       sanitizeUpstreamErrorResponse(resp.StatusCode, errBody),
			}
		}
	}
}

func (s *AntigravityGatewayService) streamOKResponse(
	reqCtx context.Context,
	req *AntigravityStreamRequest,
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
) streamAttemptOutcome {
	// B2: register drain timers & AfterFunc BEFORE stopping stopHeaderCancel,
	// BEFORE gzip.NewReader, WriteHeader(200), Flush(), or onCommit so there is
	// zero disconnect-watch gap between httpClient.Do returning and drain starting.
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

	// Validate Content-Type and Content-Encoding BEFORE committing 200.
	ct := resp.Header.Get("Content-Type")
	mediaType, _, ctErr := mime.ParseMediaType(ct)
	if ctErr != nil || !strings.EqualFold(mediaType, "text/event-stream") {
		_ = resp.Body.Close()
		cancelUpstream()
		return streamAttemptOutcome{err: newAntigravityGatewayError(http.StatusBadGateway, "upstream_error", "Upstream did not return an event stream")}
	}
	reader, closeReader, encErr := openPlaintextResponseReader(resp.Body, resp.Header.Values("Content-Encoding"))
	if encErr != nil {
		_ = resp.Body.Close()
		cancelUpstream()
		return streamAttemptOutcome{err: newAntigravityGatewayError(http.StatusBadGateway, "upstream_error", "Unsupported upstream content encoding")}
	}

	// Commit 200 plaintext SSE headers only when client has not already disconnected.
	if !isDraining() {
		hdr := req.Writer.Header()
		hdr.Set("Content-Type", "text/event-stream")
		hdr.Set("Cache-Control", "no-cache")
		hdr.Set("X-Accel-Buffering", "no")
		hdr.Del("Content-Encoding")
		hdr.Del("Content-Length")
		hdr.Del("Transfer-Encoding")
		hdr.Del("Connection")
		// S3: apply write deadline before initial WriteHeader(200) + Flush().
		if req.SetWriteDeadline != nil {
			req.SetWriteDeadline(earlierTime(s.now().Add(AntigravityDownstreamWriteTimeout), deadline))
		}
		req.Writer.WriteHeader(http.StatusOK)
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

	parser := antigravity.NewSSEParser()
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
			// V2-B03: feed SSE parser BEFORE writing downstream so write errors
			// never lose final usage carried in this chunk.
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
						req.SetWriteDeadline(earlierTime(s.now().Add(AntigravityDownstreamWriteTimeout), deadline))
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
				if drainBytes >= AntigravityDrainMaxBytes {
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

	// S3: clear write deadline on clean non-disconnect exit.
	if !clientGone && req.SetWriteDeadline != nil {
		req.SetWriteDeadline(time.Time{})
	}

	parser.Finish()
	closeReader()
	_ = resp.Body.Close()
	cancelUpstream()

	// Release account slot AND user/API-key slot before entering detached billing (§5.1, I18).
	releaseAccountSlot()
	if releaseUserSlot != nil {
		releaseUserSlot()
	}

	if drainIncomplete {
		slog.Warn("antigravity_gateway.drain_incomplete",
			"request_id", req.RequestID,
			"account_id", account.ID,
			"model", req.RequestedModel,
			"drain_bytes", drainBytes,
		)
	}
	if parser.OversizedEventCount() > 0 {
		slog.Warn("antigravity_gateway.sse_event_oversized",
			"request_id", req.RequestID,
			"account_id", account.ID,
			"model", req.RequestedModel,
			"oversized_count", parser.OversizedEventCount(),
		)
	}
	if parser.NegativeUsageCount() > 0 || parser.OverflowUsageCount() > 0 {
		slog.Warn("antigravity_gateway.sse_invalid_usage_frame",
			"request_id", req.RequestID,
			"account_id", account.ID,
			"model", req.RequestedModel,
			"negative_count", parser.NegativeUsageCount(),
			"overflow_count", parser.OverflowUsageCount(),
		)
	}
	if parser.CacheExceededPrompt() {
		slog.Warn("antigravity_gateway.cache_exceeded_prompt",
			"request_id", req.RequestID,
			"account_id", account.ID,
			"model", req.RequestedModel,
		)
	}

	s.settleStreamUsage(reqCtx, req, account, marketAttempt, parser, startTime, firstTokenMs)
	return streamAttemptOutcome{committed: true}
}

func (s *AntigravityGatewayService) settleStreamUsage(
	reqCtx context.Context,
	req *AntigravityStreamRequest,
	account *Account,
	marketAttempt *MarketAttempt,
	parser *antigravity.SSEParser,
	startTime time.Time,
	firstTokenMs *int,
) {
	usage := parser.Usage()
	if !parser.HasValidUsage() || (usage.InputTokens == 0 && usage.OutputTokens == 0 && usage.CacheReadTokens == 0) {
		slog.Warn("antigravity_gateway.stream_missing_usage",
			"request_id", req.RequestID,
			"account_id", account.ID,
			"model", req.RequestedModel,
			"usage_incomplete", parser.UsagePossiblyIncomplete(),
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
				slog.Error("antigravity_gateway.market_group_reload_failed", "request_id", req.RequestID, "account_id", account.ID, "error", err)
				return
			}
			copied := *billingAPIKey
			gid := marketProof.GroupID
			copied.GroupID, copied.Group = &gid, group
			billingAPIKey = &copied
		}
		quote, err := s.market.ResolveUsageQuote(billingCtx, marketProof, marketQuote, billingAPIKey.Group)
		if err != nil {
			slog.Error("antigravity_gateway.market_quote_recovery_failed", "request_id", req.RequestID, "account_id", account.ID, "error", err)
			return
		}
		marketQuote = quote
	}

	// Step 1: Resolve group/user rate multiplier.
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

	// Step 2: Strict exact pricing with at most one thinking suffix strip (I16, V2-B02).
	tokens := UsageTokens{
		InputTokens:     usage.InputTokens,
		OutputTokens:    usage.OutputTokens,
		CacheReadTokens: usage.CacheReadTokens,
	}
	cost := &CostBreakdown{}
	priceMissing := true
	if s.billingService != nil {
		computed, missing, err := s.billingService.CalculateExactCostWithThinkingSuffixFallback(req.RequestedModel, tokens, multiplier)
		if err != nil {
			slog.Error("antigravity_gateway.calculate_cost_failed", "request_id", req.RequestID, "model", req.RequestedModel, "error", err)
		} else {
			cost = computed
			priceMissing = missing
		}
	}
	if priceMissing {
		slog.Warn("antigravity_gateway.unpriced_model", "request_id", req.RequestID, "account_id", account.ID, "model", req.RequestedModel)
	}

	// Step 3: Billing type and user billing factors (V2-B02).
	isSubscriptionBilling := req.Subscription != nil && billingAPIKey.Group != nil && billingAPIKey.Group.IsSubscriptionType()
	billingType := BillingTypeBalance
	if isSubscriptionBilling {
		billingType = BillingTypeSubscription
	}
	modelRate, userDiscount := applyUserBillingFactors(cost, billingAPIKey.Group, req.User, req.RequestedModel)
	accountRateMultiplier := account.BillingRateMultiplier()
	meteredCost := applyHostedUsage(billingAPIKey.Group, cost, &accountRateMultiplier)

	billingRequestID := req.RequestID
	if marketPath && marketProof != nil {
		billingRequestID = MarketBillingRequestID(marketProof.RequestRef)
	}

	durationMs := int(s.now().Sub(startTime).Milliseconds())
	rawBytes := int64(len(req.RawBody))
	decodedBytes := req.DecodedBodyBytes
	if decodedBytes <= 0 {
		decodedBytes = rawBytes
	}
	var sessionIDPtr *string
	if req.SessionKey != "" {
		sk := req.SessionKey
		sessionIDPtr = &sk
	}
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

	usageLog := &UsageLog{
		UserID:                     req.User.ID,
		APIKeyID:                   billingAPIKey.ID,
		AccountID:                  account.ID,
		GroupID:                    groupIDPtr,
		SubscriptionID:             subIDPtr,
		BillingType:                billingType,
		RequestID:                  billingRequestID,
		SessionID:                  sessionIDPtr,
		Model:                      req.RequestedModel,
		UpstreamModel:              optionalNonEqualStringPtr(parser.LastModelVersion(), req.RequestedModel),
		ReasoningEffort:            extractAntigravityReasoningEffort(req.ThinkingLevel, req.RequestedModel),
		InboundEndpoint:            optionalTrimmedStringPtr(AntigravityEndpointStreamGenerateContent),
		UpstreamEndpoint:           optionalTrimmedStringPtr(AntigravityUpstreamStreamGenerateContent),
		InputTokens:                usage.InputTokens,
		OutputTokens:               usage.OutputTokens,
		CacheReadTokens:            usage.CacheReadTokens,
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
		Stream:                     true,
		DurationMs:                 &durationMs,
		FirstTokenMs:               firstTokenMs,
		RequestBodyBytes:           &rawBytes,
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

	// Step 4: Simple vs Standard settlement contract (I20, V2-B02).
	if s.cfg != nil && s.cfg.RunMode == config.RunModeSimple {
		if marketPath {
			slog.Error("antigravity_gateway.market_usage_simple_mode_refused", "request_id", billingRequestID, "account_id", account.ID, "error", ErrMarketSettlementRequiresLedger)
			return
		}
		freezeResaleLog(usageLog, billingAPIKey, cost, req.RequestedModel, priceMissing)
		writeUsageLogBestEffort(billingCtx, s.usageLogRepo, usageLog, "service.antigravity_gateway")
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
		BillingModel:          req.RequestedModel,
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
		// V2-B02: on billing failure log ERROR with request_id and DO NOT write ordinary usage_logs.
		slog.Error("antigravity_gateway.usage_billing_failed", "request_id", billingRequestID, "account_id", account.ID, "error", billingErr)
		return
	}
	writeUsageLogBestEffort(billingCtx, s.usageLogRepo, usageLog, "service.antigravity_gateway")
}

// HandleControlRPC handles the 5 non-billed Antigravity control-plane endpoints.
func (s *AntigravityGatewayService) HandleControlRPC(ctx context.Context, req *AntigravityControlRequest) (*AntigravityControlResponse, error) {
	if err := s.checkGatewayStillEnabled(); err != nil {
		return nil, err
	}
	if req == nil || req.APIKey == nil {
		return nil, newAntigravityGatewayError(http.StatusInternalServerError, "api_error", "Invalid control request state")
	}

	if req.UpstreamPath == AntigravityUpstreamRetrieveUserQuotaSummary || req.InboundEndpoint == AntigravityEndpointRetrieveUserQuotaSummary {
		return s.HandleRetrieveUserQuotaSummary(ctx, req)
	}

	deadline := s.now().Add(AntigravityControlTimeout)
	if !req.RequestDeadline.IsZero() && req.RequestDeadline.Before(deadline) {
		deadline = req.RequestDeadline
	}
	// B3: enforce unified budgetCtx across control-plane selection, affinity, DB, proxy, refresh, and upstream.
	budgetCtx, cancelBudget := context.WithDeadline(ctx, deadline)
	defer cancelBudget()

	excluded := make(map[int64]struct{})
	candidates, err := s.listControlCandidates(budgetCtx, req.APIKey.Group, req.GroupID, excluded)
	if err != nil {
		return nil, newAntigravityGatewayError(http.StatusServiceUnavailable, "api_error", "Failed to list available accounts")
	}
	if len(candidates) == 0 {
		return nil, newAntigravityGatewayError(http.StatusServiceUnavailable, "api_error", "No available Antigravity accounts")
	}

	// Control-plane affinity (S09): prefer the account recently used by this API key.
	if s.stickyStore != nil {
		if affID, ok, err := s.stickyStore.GetControlAffinity(budgetCtx, req.GroupID, req.APIKey.ID); err == nil && ok {
			moveCandidateToFront(candidates, affID)
		}
	}

	var lastErr error
	distinctTried := 0
	totalAttempts := 0

	for idx := 0; idx < len(candidates) && distinctTried < AntigravityMaxCandidateAccounts && totalAttempts < AntigravityMaxHTTPAttempts; idx++ {
		if err := s.checkGatewayStillEnabled(); err != nil {
			return nil, err
		}
		if !s.now().Before(deadline) {
			if lastErr != nil {
				return nil, lastErr
			}
			return nil, newAntigravityGatewayError(http.StatusGatewayTimeout, "timeout_error", "Request deadline exceeded")
		}
		cand := candidates[idx]
		if _, skip := excluded[cand.ID]; skip {
			continue
		}
		excluded[cand.ID] = struct{}{}
		distinctTried++

		resp, stop, attemptErr := s.attemptControl(budgetCtx, req, cand, deadline, &totalAttempts)
		if resp != nil {
			// B3: control affinity write stays strictly bounded by budgetCtx (never exceeds 30s budget).
			if s.stickyStore != nil && budgetCtx.Err() == nil {
				affCtx, affCancel := context.WithTimeout(budgetCtx, 3*time.Second)
				_ = s.stickyStore.SetControlAffinity(affCtx, req.GroupID, req.APIKey.ID, cand.ID, AntigravityControlAffinityTTL)
				affCancel()
			}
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
	return nil, newAntigravityGatewayError(http.StatusServiceUnavailable, "api_error", "No available Antigravity accounts")
}

func (s *AntigravityGatewayService) attemptControl(
	reqCtx context.Context,
	req *AntigravityControlRequest,
	candidate Account,
	deadline time.Time,
	totalAttempts *int,
) (*AntigravityControlResponse, bool, error) {
	if isCacheableAntigravityControlPath(req.UpstreamPath) {
		return s.attemptCachedControl(reqCtx, req, candidate, totalAttempts)
	}
	return s.attemptUncachedControl(reqCtx, req, candidate, deadline, totalAttempts)
}

func (s *AntigravityGatewayService) attemptCachedControl(
	reqCtx context.Context,
	req *AntigravityControlRequest,
	candidate Account,
	totalAttempts *int,
) (*AntigravityControlResponse, bool, error) {
	allowMarket := req.APIKey != nil && req.APIKey.Group != nil && req.APIKey.Group.MarketTier
	// I06: Always re-verify authoritative account state BEFORE reading cache.
	fresh, proxyURL, err := s.verifyAuthoritativeAccountForMode(reqCtx, candidate.ID, req.GroupID, allowMarket, true)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, true, newAntigravityGatewayError(http.StatusGatewayTimeout, "timeout_error", "Request canceled")
		}
		return nil, false, nil
	}

	cacheKey := makeAntigravityControlCacheKey(fresh.ID, req.UpstreamPath, req)
	if cached, ok := s.controlCache.get(cacheKey, s.now()); ok {
		return cached, false, nil
	}

	rem := AntigravityMaxHTTPAttempts - *totalAttempts
	if rem <= 0 {
		return nil, false, newAntigravityGatewayError(http.StatusBadGateway, "upstream_error", "Upstream retry budget exhausted")
	}
	leaderMaxAttempts := min(rem, 2)

	ch := s.controlSF.DoChan(cacheKey.flightKey(), func() (val any, err error) {
		defer func() {
			if r := recover(); r != nil {
				slog.Error("antigravity_gateway.control_singleflight_panic",
					"account_id", fresh.ID,
					"upstream_path", req.UpstreamPath,
					"panic_type", fmt.Sprintf("%T", r),
				)
				val = antigravityControlFlightResult{
					stop: true,
					err:  newAntigravityGatewayError(http.StatusInternalServerError, "api_error", "Internal error"),
				}
				err = nil
			}
		}()

		if cached, ok := s.controlCache.get(cacheKey, s.now()); ok {
			return antigravityControlFlightResult{resp: cached}, nil
		}
		if gwErr := s.checkGatewayStillEnabled(); gwErr != nil {
			return antigravityControlFlightResult{stop: true, err: gwErr}, nil
		}
		// Decouple leader context from any single waiter so one client disconnect
		// does not abort concurrent waiters sharing the same upstream call.
		leaderDeadline := time.Now().UTC().Add(AntigravityControlTimeout)
		leaderCtx, cancelLeader := context.WithDeadline(context.Background(), leaderDeadline)
		defer cancelLeader()

		slotRes, slotErr := s.acquireAccountSlot(leaderCtx, fresh)
		if slotErr != nil {
			return antigravityControlFlightResult{
				stop: true,
				err:  newAntigravityGatewayError(http.StatusServiceUnavailable, "api_error", "Concurrency control unavailable"),
			}, nil
		}
		if !slotRes.Acquired {
			return antigravityControlFlightResult{
				err: newAntigravityGatewayError(http.StatusTooManyRequests, "rate_limit_error", "All available accounts are busy"),
			}, nil
		}
		defer slotRes.ReleaseFunc()

		leaderFresh, leaderProxy, pr := s.maybePreRefreshForMode(leaderCtx, fresh, proxyURL, req.GroupID, leaderDeadline, allowMarket)
		if pr == preRefreshSkipCandidate || leaderFresh == nil {
			return antigravityControlFlightResult{}, nil
		}

		leaderAttempts := 0
		resp, stop, attemptErr := s.executeControlUpstream(
			leaderCtx,
			req,
			leaderFresh,
			leaderProxy,
			leaderDeadline,
			func() time.Time { return time.Now().UTC() },
			&leaderAttempts,
			leaderMaxAttempts,
		)
		if resp != nil && resp.StatusCode == http.StatusOK {
			cacheNow := s.now()
			s.controlCache.set(
				cacheKey,
				resp.ContentType,
				resp.Body,
				cacheNow.Add(s.controlCacheTTLDuration()),
				cacheNow,
				s.controlCacheMaxSize(),
				s.controlCacheMaxBytes(),
			)
		}
		return antigravityControlFlightResult{
			resp:     resp,
			stop:     stop,
			err:      attemptErr,
			attempts: leaderAttempts,
		}, nil
	})

	select {
	case <-reqCtx.Done():
		return nil, true, newAntigravityGatewayError(http.StatusGatewayTimeout, "timeout_error", "Request canceled")
	case sfRes := <-ch:
		res, _ := sfRes.Val.(antigravityControlFlightResult)
		if res.attempts > 0 {
			*totalAttempts += res.attempts
		}
		if res.resp != nil {
			return &AntigravityControlResponse{
				StatusCode:  res.resp.StatusCode,
				ContentType: res.resp.ContentType,
				Body:        bytes.Clone(res.resp.Body),
			}, false, nil
		}
		return nil, res.stop, res.err
	}
}

func (s *AntigravityGatewayService) attemptUncachedControl(
	reqCtx context.Context,
	req *AntigravityControlRequest,
	candidate Account,
	deadline time.Time,
	totalAttempts *int,
) (*AntigravityControlResponse, bool, error) {
	slotRes, err := s.acquireAccountSlot(reqCtx, &candidate)
	if err != nil {
		return nil, true, newAntigravityGatewayError(http.StatusServiceUnavailable, "api_error", "Concurrency control unavailable")
	}
	if !slotRes.Acquired {
		return nil, false, newAntigravityGatewayError(http.StatusTooManyRequests, "rate_limit_error", "All available accounts are busy")
	}
	defer slotRes.ReleaseFunc()

	allowMarket := req.APIKey != nil && req.APIKey.Group != nil && req.APIKey.Group.MarketTier
	fresh, proxyURL, err := s.verifyAuthoritativeAccountForMode(reqCtx, candidate.ID, req.GroupID, allowMarket, true)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, true, newAntigravityGatewayError(http.StatusGatewayTimeout, "timeout_error", "Request canceled")
		}
		return nil, false, nil
	}

	fresh, proxyURL, pr := s.maybePreRefreshForMode(reqCtx, fresh, proxyURL, req.GroupID, deadline, allowMarket)
	if pr == preRefreshSkipCandidate || fresh == nil {
		return nil, false, nil
	}

	return s.executeControlUpstream(reqCtx, req, fresh, proxyURL, deadline, s.now, totalAttempts, AntigravityMaxHTTPAttempts)
}

func (s *AntigravityGatewayService) executeControlUpstream(
	reqCtx context.Context,
	req *AntigravityControlRequest,
	fresh *Account,
	proxyURL string,
	deadline time.Time,
	deadlineNow func() time.Time,
	totalAttempts *int,
	maxAttempts int,
) (*AntigravityControlResponse, bool, error) {
	forceRefreshed := false
	for {
		if *totalAttempts >= maxAttempts {
			return nil, false, newAntigravityGatewayError(http.StatusBadGateway, "upstream_error", "Upstream retry budget exhausted")
		}
		if err := s.checkGatewayStillEnabled(); err != nil {
			return nil, true, err
		}
		if err := reqCtx.Err(); err != nil {
			return nil, true, newAntigravityGatewayError(http.StatusGatewayTimeout, "timeout_error", "Request canceled")
		}
		if !deadlineNow().Before(deadline) {
			return nil, true, newAntigravityGatewayError(http.StatusGatewayTimeout, "timeout_error", "Request deadline exceeded")
		}
		// B1: fixed ResponseHeaderTimeout keeps shared Transport cache bounded.
		httpClient, err := s.newUpstreamHTTPClient(proxyURL, AntigravityControlTimeout)
		if err != nil {
			return nil, false, nil
		}

		usedVersion := fresh.GetCredentialAsInt64("_token_version")
		accessToken := strings.TrimSpace(fresh.GetCredential("access_token"))
		if accessToken == "" {
			return nil, false, nil
		}

		attemptCtx, cancel := context.WithDeadline(reqCtx, deadline)
		httpReq, err := s.buildUpstreamRequest(
			attemptCtx,
			req.UpstreamPath,
			"",
			req.RawBody,
			req.ContentEncoding,
			req.ContentType,
			req.UserAgent,
			req.AccountTrack,
			accessToken,
		)
		if err != nil {
			cancel()
			return nil, true, newAntigravityGatewayError(http.StatusInternalServerError, "api_error", "Failed to build upstream request")
		}

		*totalAttempts++
		resp, err := httpClient.Do(httpReq)
		if err != nil {
			cancel()
			if errors.Is(err, context.Canceled) {
				return nil, true, newAntigravityGatewayError(http.StatusGatewayTimeout, "timeout_error", "Request canceled")
			}
			return nil, false, newAntigravityGatewayError(http.StatusBadGateway, "upstream_error", "Upstream connection failed")
		}

		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			plainReader, closeReader, encErr := openPlaintextResponseReader(resp.Body, resp.Header.Values("Content-Encoding"))
			if encErr != nil {
				_ = resp.Body.Close()
				cancel()
				return nil, false, newAntigravityGatewayError(http.StatusBadGateway, "upstream_error", "Unsupported upstream content encoding")
			}
			body, readErr := readLimited(plainReader, antigravity.MaxControlDecodedBodyBytes)
			closeReader()
			_ = resp.Body.Close()
			cancel()
			if readErr != nil {
				return nil, false, newAntigravityGatewayError(http.StatusBadGateway, "upstream_error", "Upstream response invalid or exceeded size limit")
			}
			ct := strings.TrimSpace(resp.Header.Get("Content-Type"))
			if ct == "" {
				ct = "application/json"
			}
			return &AntigravityControlResponse{
				StatusCode:  resp.StatusCode,
				ContentType: ct,
				Body:        body,
			}, false, nil
		}

		errBody, _ := readLimited(resp.Body, antigravity.MaxErrorBodyBytes)
		_ = resp.Body.Close()
		cancel()

		switch resp.StatusCode {
		case http.StatusUnauthorized:
			if !forceRefreshed && s.oauthService != nil && *totalAttempts < maxAttempts {
				if err := s.checkGatewayStillEnabled(); err != nil {
					return nil, true, err
				}
				forceRefreshed = true
				refRes, refErr := s.oauthService.RefreshForGateway(reqCtx, fresh.ID, usedVersion, true)
				if refErr == nil && refRes != nil && refRes.Account != nil &&
					(refRes.Outcome == AntigravityRefreshOutcomeRefreshed || refRes.Outcome == AntigravityRefreshOutcomeAlreadyRefreshed) {
					allowMarket := req.APIKey != nil && req.APIKey.Group != nil && req.APIKey.Group.MarketTier
					// S2: re-validate group, schedulability, deny list, and fresh proxy URL after refresh.
					if newProxy, ok := s.revalidateRefreshedAccountForMode(reqCtx, refRes.Account, req.GroupID, allowMarket); ok {
						fresh = refRes.Account
						proxyURL = newProxy
						continue
					}
					return nil, false, newAntigravityGatewayError(http.StatusBadGateway, "upstream_error", "Upstream account unavailable")
				}
			}
			return nil, false, newAntigravityGatewayError(http.StatusBadGateway, "upstream_error", "Upstream authentication failed")

		case http.StatusTooManyRequests:
			cooldown := parseAntigravityRetryCooldown(resp.Header.Get("Retry-After"), errBody, s.now())
			if s.oauthService != nil {
				markCtx, markCancel := context.WithTimeout(context.Background(), 5*time.Second)
				_ = s.oauthService.MarkRateLimitedIfVersion(markCtx, fresh.ID, usedVersion, s.now().Add(cooldown))
				markCancel()
			}
			return nil, false, newAntigravityGatewayError(http.StatusTooManyRequests, "rate_limit_error", "Upstream rate limited")

		case http.StatusForbidden:
			if isAntigravityTOSViolation(errBody) {
				slog.Warn("antigravity_gateway.tos_violation", "request_id", req.RequestID, "account_id", fresh.ID)
				if s.oauthService != nil {
					markCtx, markCancel := context.WithTimeout(context.Background(), 5*time.Second)
					_ = s.oauthService.MarkTOSViolationIfVersion(markCtx, fresh.ID, usedVersion, s.now().Add(AntigravityTOSViolationCooldown), AntigravityTOSViolationReasonPrefix+"tos_violation")
					markCancel()
				}
				return nil, false, newAntigravityGatewayError(http.StatusForbidden, "permission_error", "Upstream account unavailable")
			}
			return nil, true, sanitizeUpstreamErrorResponse(resp.StatusCode, errBody)

		case http.StatusBadRequest, http.StatusNotFound, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity:
			return nil, true, sanitizeUpstreamErrorResponse(resp.StatusCode, errBody)

		default:
			if resp.StatusCode >= 500 {
				return nil, false, sanitizeUpstreamErrorResponse(resp.StatusCode, errBody)
			}
			return nil, true, sanitizeUpstreamErrorResponse(resp.StatusCode, errBody)
		}
	}
}

// ComputeAntigravityRequestDeadline computes the unique absolute deadline bound
// to the actual concurrency slot TTL (V2-B04). Returns false if the effective
// budget is below AntigravityMinRequestBudget (30s).
func ComputeAntigravityRequestDeadline(slotAcquiredAt time.Time, cfg *config.Config) (time.Time, bool) {
	slotTTL := AntigravityDefaultSlotTTL
	if cfg != nil && cfg.Gateway.ConcurrencySlotTTLMinutes > 0 {
		slotTTL = time.Duration(cfg.Gateway.ConcurrencySlotTTLMinutes) * time.Minute
	}
	safetyMargin := 2 * time.Minute
	if third := slotTTL / 3; third < safetyMargin {
		safetyMargin = third
	}
	budget := slotTTL - safetyMargin
	if budget < AntigravityMinRequestBudget {
		return time.Time{}, false
	}
	if budget > AntigravityMaxUpstreamLifetime {
		budget = AntigravityMaxUpstreamLifetime
	}
	return slotAcquiredAt.Add(budget), true
}

func openPlaintextResponseReader(body io.Reader, contentEncodingValues []string) (io.Reader, func(), error) {
	noop := func() {}
	if len(contentEncodingValues) == 0 {
		return body, noop, nil
	}
	if len(contentEncodingValues) > 1 {
		return nil, noop, errors.New("multiple content-encoding headers")
	}
	enc := strings.ToLower(strings.TrimSpace(contentEncodingValues[0]))
	if strings.Contains(enc, ",") {
		return nil, noop, errors.New("stacked content-encoding")
	}
	switch enc {
	case "", "identity":
		return body, noop, nil
	case "gzip":
		gr, err := gzip.NewReader(body)
		if err != nil {
			return nil, noop, err
		}
		return gr, func() { _ = gr.Close() }, nil
	default:
		return nil, noop, fmt.Errorf("unsupported response content-encoding: %s", enc)
	}
}

var errBodyExceedsLimit = errors.New("body exceeds limit")

func readLimited(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if int64(len(data)) > limit {
		return nil, errBodyExceedsLimit
	}
	if err != nil {
		return nil, err
	}
	return data, nil
}

func isPreConnectTransportError(err error) bool {
	if err == nil {
		return false
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr.Op == "dial" {
		return true
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "connection refused") ||
		strings.Contains(msg, "no such host") ||
		strings.Contains(msg, "network is unreachable") ||
		strings.Contains(msg, "proxyconnect")
}

func parseAntigravityRetryCooldown(retryAfterHeader string, body []byte, now time.Time) time.Duration {
	if raw := strings.TrimSpace(retryAfterHeader); raw != "" {
		if secs, err := strconv.Atoi(raw); err == nil && secs > 0 {
			return clampCooldown(time.Duration(secs) * time.Second)
		}
		if t, err := http.ParseTime(raw); err == nil && t.After(now) {
			return clampCooldown(t.Sub(now))
		}
	}
	if len(body) > 0 {
		var payload struct {
			Error struct {
				Details []struct {
					RetryDelay string `json:"retryDelay"`
				} `json:"details"`
			} `json:"error"`
		}
		if err := json.Unmarshal(body, &payload); err == nil {
			for _, d := range payload.Error.Details {
				if delay := strings.TrimSpace(d.RetryDelay); delay != "" {
					if dur, err := time.ParseDuration(delay); err == nil && dur > 0 {
						return clampCooldown(dur)
					}
				}
			}
		}
	}
	return AntigravityDefaultRateLimitWait
}

func clampCooldown(d time.Duration) time.Duration {
	if d <= 0 {
		return AntigravityDefaultRateLimitWait
	}
	if d > AntigravityMaxRateLimitWait {
		return AntigravityMaxRateLimitWait
	}
	return d
}

func isAntigravityTOSViolation(body []byte) bool {
	if len(body) == 0 {
		return false
	}
	var payload struct {
		Error struct {
			Message string `json:"message"`
			Status  string `json:"status"`
			Details []struct {
				Reason string `json:"reason"`
			} `json:"details"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return false
	}
	for _, d := range payload.Error.Details {
		if strings.EqualFold(strings.TrimSpace(d.Reason), "TOS_VIOLATION") {
			return true
		}
	}
	return strings.Contains(strings.ToUpper(payload.Error.Message), "TOS_VIOLATION")
}

func sanitizeUpstreamErrorResponse(status int, body []byte) *AntigravityGatewayError {
	errType := "upstream_error"
	defaultMsg := "Upstream request failed"
	switch status {
	case http.StatusBadRequest:
		errType = "invalid_request_error"
		defaultMsg = "Invalid request"
	case http.StatusForbidden:
		errType = "permission_error"
		defaultMsg = "Upstream permission denied"
	case http.StatusNotFound:
		errType = "not_found_error"
		defaultMsg = "Resource not found"
	case http.StatusRequestEntityTooLarge:
		errType = "request_too_large"
		defaultMsg = "Request body too large"
	case http.StatusUnprocessableEntity:
		errType = "invalid_request_error"
		defaultMsg = "Unprocessable request"
	case http.StatusTooManyRequests:
		errType = "rate_limit_error"
		defaultMsg = "Rate limited"
	}

	if len(body) > 0 {
		var payload struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(body, &payload); err == nil {
			msg := strings.TrimSpace(payload.Error.Message)
			if msg != "" && len(msg) <= 512 && !looksSensitiveErrorMessage(msg) {
				cleaned := sanitizeUpstreamErrorMessage(msg)
				if cleaned != "" && !looksSensitiveErrorMessage(cleaned) {
					return newAntigravityGatewayError(status, errType, cleaned)
				}
			}
		}
	}
	return newAntigravityGatewayError(status, errType, defaultMsg)
}

func looksSensitiveErrorMessage(msg string) bool {
	lower := strings.ToLower(msg)
	for _, needle := range []string{
		"bearer ", "ya29.", "aiza", "sk-", "refresh_token", "access_token",
		"client_secret", "password", "socks5://", "http://", "https://",
		"proxy", "authorization:",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

func containsAccountID(accounts []Account, id int64) bool {
	for i := range accounts {
		if accounts[i].ID == id {
			return true
		}
	}
	return false
}

func moveCandidateToFront(candidates []Account, targetID int64) {
	for i := range candidates {
		if candidates[i].ID == targetID {
			if i == 0 {
				return
			}
			target := candidates[i]
			copy(candidates[1:i+1], candidates[0:i])
			candidates[0] = target
			return
		}
	}
}

func randomOwnerToken() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	return hex.EncodeToString(b)
}

func cryptoRandIntn(n int) int {
	if n <= 1 {
		return 0
	}
	v, err := rand.Int(rand.Reader, big.NewInt(int64(n)))
	if err != nil {
		return 0
	}
	return int(v.Int64())
}

func earlierTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// ComputePayloadHash returns the lowercase hex SHA-256 of rawBody.
func ComputePayloadHash(rawBody []byte) string {
	sum := sha256.Sum256(rawBody)
	return hex.EncodeToString(sum[:])
}

var antigravityReasoningSuffixes = []struct {
	suffix string
	effort string
}{
	{"-minimal", "minimal"},
	{"-medium", "medium"},
	{"-xhigh", "xhigh"},
	{"-high", "high"},
	{"-low", "low"},
	{"-max", "max"},
}

func extractAntigravityReasoningEffort(thinkingLevel, requestedModel string) *string {
	if normalized := normalizeAntigravityThinkingLevel(thinkingLevel); normalized != "" {
		return &normalized
	}
	if derived := deriveAntigravityReasoningEffortFromModel(requestedModel); derived != "" {
		return &derived
	}
	return nil
}

func normalizeAntigravityThinkingLevel(raw string) string {
	value := strings.ToLower(strings.TrimSpace(raw))
	if value == "" || antigravity.HasControlChar(value) {
		return ""
	}
	if strings.HasPrefix(value, "thinking_level_") {
		value = strings.TrimPrefix(value, "thinking_level_")
	} else if strings.HasPrefix(value, "thinking-level-") {
		value = strings.TrimPrefix(value, "thinking-level-")
	} else if strings.HasPrefix(value, "thinking level ") {
		value = strings.TrimPrefix(value, "thinking level ")
	}
	value = strings.TrimSpace(value)
	compact := strings.NewReplacer("-", "", "_", "", " ", "").Replace(value)
	switch compact {
	case "", "unspecified":
		return ""
	case "xhigh", "extrahigh":
		return "xhigh"
	case "minimal", "low", "medium", "high", "max", "none":
		return compact
	default:
		return truncateString(value, 20)
	}
}

func stripOneAntigravityReasoningSuffix(model string) (base, effort string, ok bool) {
	for _, entry := range antigravityReasoningSuffixes {
		if strings.HasSuffix(model, entry.suffix) {
			base = strings.TrimSuffix(model, entry.suffix)
			if base != "" {
				return base, entry.effort, true
			}
		}
	}
	return "", "", false
}

func deriveAntigravityReasoningEffortFromModel(requestedModel string) string {
	model := strings.ToLower(strings.TrimSpace(requestedModel))
	if model == "" {
		return ""
	}
	base, effort, ok := stripOneAntigravityReasoningSuffix(model)
	if !ok {
		return ""
	}
	trimmedBase := strings.TrimSpace(base)
	if trimmedBase == "" || trimmedBase != base || strings.HasPrefix(base, "-") || strings.HasSuffix(base, "-") {
		return ""
	}
	// Reject double-suffixed names (e.g. gemini-helium-medium-low) to avoid mis-extraction.
	if _, _, doubleSuffix := stripOneAntigravityReasoningSuffix(trimmedBase); doubleSuffix {
		return ""
	}
	return effort
}
