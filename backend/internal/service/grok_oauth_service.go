package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/grok"
)

const (
	// GrokOAuthMaxSessionTTL bounds the Redis lifetime of a device code session.
	GrokOAuthMaxSessionTTL = 30 * time.Minute

	// GrokOAuthFlowTimeout bounds a single device-code poll + subscription verification call.
	GrokOAuthFlowTimeout = 30 * time.Second

	// GrokRefreshLockTTL is the distributed lock TTL shared by refresh and reauth.
	GrokRefreshLockTTL = 45 * time.Second

	// GrokRefreshLockBudget caps the locked critical section safely below GrokRefreshLockTTL.
	GrokRefreshLockBudget = 40 * time.Second

	// GrokMinRefreshGap prevents thrashing on abnormally short token lifetimes.
	GrokMinRefreshGap = 60 * time.Second

	// GrokMaxRefreshWindow refreshes Grok access tokens (6h TTL) within 30 minutes of expiry.
	GrokMaxRefreshWindow = 30 * time.Minute

	// GrokTempUnschedReasonPrefix marks temp_unsched set by Grok background refresh retries.
	GrokTempUnschedReasonPrefix = "grok_token_refresh_failed:"

	// GrokRevokedErrorPrefix marks status=error set by permanent OAuth revocation.
	GrokRevokedErrorPrefix = "grok_oauth_revoked:"

	grokAuthVersionCredentialKey = "_auth_version"
)

// Structured Grok OAuth domain/application errors.
var (
	ErrGrokOAuthSessionStoreUnavailable = infraerrors.ServiceUnavailable(
		"GROK_OAUTH_SESSION_STORE_UNAVAILABLE",
		"grok oauth session store is unavailable",
	)
	ErrGrokOAuthSessionInvalid = infraerrors.BadRequest(
		"GROK_OAUTH_SESSION_INVALID",
		"invalid or expired grok device code session",
	)
	ErrGrokAuthorizationPending = infraerrors.Conflict(
		"GROK_AUTHORIZATION_PENDING",
		"device authorization is still pending; please confirm in browser and retry",
	)
	ErrGrokSlowDown = infraerrors.Conflict(
		"GROK_SLOW_DOWN",
		"device authorization polling too fast; please wait a moment and retry",
	)
	ErrGrokDeviceCodeExpired = infraerrors.BadRequest(
		"GROK_DEVICE_CODE_EXPIRED",
		"device code expired; please generate a new device code",
	)
	ErrGrokAccessDenied = infraerrors.BadRequest(
		"GROK_ACCESS_DENIED",
		"device authorization was denied",
	)
	ErrGrokSubscriptionRequired = infraerrors.BadRequest(
		"GROK_SUBSCRIPTION_REQUIRED",
		"this xAI account does not have SuperGrok / Grok Code access",
	)
	ErrGrokAccountBlocked = infraerrors.BadRequest(
		"GROK_ACCOUNT_BLOCKED",
		"this xAI account is blocked from Grok Code access",
	)
	ErrGrokSubscriptionCheckFailed = infraerrors.New(
		502,
		"GROK_SUBSCRIPTION_CHECK_FAILED",
		"failed to verify Grok subscription status",
	)
	ErrGrokAccountNotManageable = infraerrors.BadRequest(
		"GROK_ACCOUNT_NOT_MANAGEABLE",
		"grok account is not manageable",
	)
	ErrGrokCredentialsManagedByOAuth = infraerrors.BadRequest(
		"GROK_CREDENTIALS_MANAGED_BY_OAUTH",
		"grok account credentials are managed exclusively by OAuth",
	)
	ErrGrokTypeImmutable = infraerrors.BadRequest(
		"GROK_ACCOUNT_TYPE_IMMUTABLE",
		"grok account type must remain oauth",
	)
	ErrGrokGroupInvalid = infraerrors.BadRequest(
		"GROK_GROUP_INVALID",
		"grok account can only be bound to non-market, non-hosted grok groups",
	)
	ErrGrokReauthIdentityMismatch = infraerrors.Conflict(
		"GROK_REAUTH_IDENTITY_MISMATCH",
		"re-authorized xAI account does not match the existing account identity",
	)
	ErrGrokAccountPersistFailed = infraerrors.InternalServer(
		"GROK_ACCOUNT_PERSIST_FAILED",
		"failed to persist grok account",
	)
	ErrGrokRefreshLockUnavailable = infraerrors.ServiceUnavailable(
		"GROK_REFRESH_LOCK_UNAVAILABLE",
		"grok refresh lock is unavailable",
	)
	ErrGrokRefreshInProgress = infraerrors.Conflict(
		"GROK_REFRESH_IN_PROGRESS",
		"grok account refresh is already in progress",
	)
	ErrGrokPersistFailed = infraerrors.InternalServer(
		"GROK_ACCOUNT_PERSIST_FAILED",
		"failed to persist refreshed grok credentials",
	)
	ErrGrokDBReadFailed = infraerrors.InternalServer(
		"GROK_DB_READ_FAILED",
		"failed to read grok account",
	)
	ErrGrokVersionConflict = errors.New("grok credential version conflict")
)

type grokOAuthCreateCtxKey struct{}

// WithGrokOAuthCreate marks ctx as coming from GrokOAuthService account
// creation so the repository platform guard permits inserting a marked grok_v1
// oauth row.
func WithGrokOAuthCreate(ctx context.Context) context.Context {
	return context.WithValue(ctx, grokOAuthCreateCtxKey{}, true)
}

// IsGrokOAuthCreateContext reports whether ctx authorizes inserting a marked
// Grok OAuth account.
func IsGrokOAuthCreateContext(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, ok := ctx.Value(grokOAuthCreateCtxKey{}).(bool)
	return ok && v
}

// GrokOAuthSession stores an active RFC 8628 device authorization session in Redis.
type GrokOAuthSession struct {
	DeviceCode              string    `json:"device_code"`
	UserCode                string    `json:"user_code"`
	VerificationURI         string    `json:"verification_uri,omitempty"`
	VerificationURIComplete string    `json:"verification_uri_complete,omitempty"`
	ProxyID                 *int64    `json:"proxy_id,omitempty"`
	ProxyURL                string    `json:"proxy_url,omitempty"`
	Interval                int64     `json:"interval"`
	NextPollAfter           time.Time `json:"next_poll_after,omitempty"`
	ExpiresAt               time.Time `json:"expires_at"`
	CreatedAt               time.Time `json:"created_at"`
}

// GrokOAuthSessionStore persists short-TTL Device Code sessions in shared Redis.
type GrokOAuthSessionStore interface {
	Save(ctx context.Context, sessionID string, session *GrokOAuthSession, ttl time.Duration) error
	Update(ctx context.Context, sessionID string, session *GrokOAuthSession, ttl time.Duration) error
	Get(ctx context.Context, sessionID string) (*GrokOAuthSession, error)
	Delete(ctx context.Context, sessionID string) error
}

// GrokDeviceCodeResult is returned to the admin UI when starting device auth.
// device_code is intentionally omitted.
type GrokDeviceCodeResult struct {
	SessionID               string    `json:"session_id"`
	UserCode                string    `json:"user_code"`
	VerificationURI         string    `json:"verification_uri"`
	VerificationURIComplete string    `json:"verification_uri_complete"`
	ExpiresIn               int64     `json:"expires_in"`
	Interval                int64     `json:"interval"`
	ExpiresAt               time.Time `json:"expires_at"`
}

// GrokCreateFromDeviceInput captures inputs for CreateAccountFromDevice.
type GrokCreateFromDeviceInput struct {
	SessionID        string
	ProxyID          *int64
	Name             string
	Notes            *string
	Concurrency      int
	Priority         int
	RateMultiplier   *float64
	GroupIDs         []int64
	CarpoolUsersOnly *bool
	CarpoolUserIDs   *[]int64
	CarpoolAPIKeyIDs *[]int64
}

// GrokReauthInput captures inputs for ReauthAccountFromDevice.
type GrokReauthInput struct {
	SessionID string
	ProxyID   *int64
}

// GrokRefreshSource identifies what triggered a token refresh.
type GrokRefreshSource string

const (
	GrokRefreshBackground GrokRefreshSource = "background"
	GrokRefreshManual     GrokRefreshSource = "manual"
)

// GrokRefreshOutcome classifies a RefreshAccount outcome.
type GrokRefreshOutcome string

const (
	GrokRefreshOutcomeRefreshed        GrokRefreshOutcome = "refreshed"
	GrokRefreshOutcomeAlreadyRefreshed GrokRefreshOutcome = "already_refreshed"
	GrokRefreshOutcomeLockHeld         GrokRefreshOutcome = "lock_held"
)

// GrokRefreshResult is returned by GrokOAuthService.RefreshAccount.
type GrokRefreshResult struct {
	Outcome         GrokRefreshOutcome
	Account         *Account
	RecoveryBasis   *Account
	TokenExpiresAt  *time.Time
	ObservedVersion int64
}

// GrokRefreshError wraps a RefreshAccount error with the _token_version read
// under the lock before calling upstream.
type GrokRefreshError struct {
	Err             error
	ObservedVersion int64
}

func (e *GrokRefreshError) Error() string {
	if e == nil || e.Err == nil {
		return "<nil>"
	}
	return e.Err.Error()
}

func (e *GrokRefreshError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// GrokAccountSummary is the safe admin DTO for Grok OAuth responses.
// It never exposes credentials or raw extra maps.
type GrokAccountSummary struct {
	ID             int64     `json:"id"`
	Name           string    `json:"name"`
	Notes          *string   `json:"notes,omitempty"`
	Platform       string    `json:"platform"`
	Type           string    `json:"type"`
	Status         string    `json:"status"`
	Schedulable    bool      `json:"schedulable"`
	ProxyID        *int64    `json:"proxy_id,omitempty"`
	Concurrency    int       `json:"concurrency"`
	Priority       int       `json:"priority"`
	RateMultiplier *float64  `json:"rate_multiplier,omitempty"`
	GroupIDs       []int64   `json:"group_ids"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// BuildGrokAccountSummary builds a safe summary DTO from an Account.
func BuildGrokAccountSummary(account *Account) *GrokAccountSummary {
	if account == nil {
		return nil
	}
	groupIDs := make([]int64, 0, len(account.GroupIDs))
	if len(account.GroupIDs) > 0 {
		groupIDs = append(groupIDs, account.GroupIDs...)
	}
	return &GrokAccountSummary{
		ID:             account.ID,
		Name:           account.Name,
		Notes:          account.Notes,
		Platform:       account.Platform,
		Type:           account.Type,
		Status:         account.Status,
		Schedulable:    account.Schedulable,
		ProxyID:        account.ProxyID,
		Concurrency:    account.Concurrency,
		Priority:       account.Priority,
		RateMultiplier: account.RateMultiplier,
		GroupIDs:       groupIDs,
		CreatedAt:      account.CreatedAt,
		UpdatedAt:      account.UpdatedAt,
	}
}

// GrokOAuthAccountResult is returned by CreateAccountFromDevice and ReauthAccountFromDevice.
type GrokOAuthAccountResult struct {
	Account          *GrokAccountSummary `json:"account"`
	TokenExpiresAt   *time.Time          `json:"token_expires_at,omitempty"`
	SubscriptionTier string              `json:"subscription_tier,omitempty"`
	XAIUserID        string              `json:"xai_user_id,omitempty"`
	Email            string              `json:"email,omitempty"`
}

// GrokOAuthClient defines the upstream calls used by GrokOAuthService.
type GrokOAuthClient interface {
	ClientID() string
	StartDeviceCode(ctx context.Context, proxyURL string) (*grok.DeviceCodeResponse, error)
	PollDeviceToken(ctx context.Context, deviceCode, proxyURL string) (*grok.TokenResponse, error)
	RefreshToken(ctx context.Context, refreshToken, proxyURL string) (*grok.TokenResponse, error)
	FetchUserSubscription(ctx context.Context, accessToken, proxyURL string) (*grok.UserSubscriptionResponse, error)
	FetchBilling(ctx context.Context, accessToken, proxyURL string) (*grok.BillingResponse, error)
}

type grokUsageCacheInvalidator interface {
	InvalidateGrokUsageCache(accountID int64)
}

// GrokOAuthService owns the entire Grok OAuth Device Code & refresh lifecycle.
type GrokOAuthService struct {
	accountRepo       AccountRepository
	groupRepo         GroupRepository
	proxyRepo         ProxyRepository
	apiKeyRepo        APIKeyRepository
	sessionStore      GrokOAuthSessionStore
	tokenCache        OAuthTokenCache
	cacheInvalidator  TokenCacheInvalidator
	tempUnschedCache  TempUnschedCache
	usageInvalidator  grokUsageCacheInvalidator
	client            GrokOAuthClient
	refreshWindowFunc func() time.Duration

	refreshFlight singleflight.Group
	nowFunc       func() time.Time
}

// SetUsageCacheInvalidator wires AccountUsageService so re-authorization
// clears cached Grok billing/quota snapshots.
func (s *GrokOAuthService) SetUsageCacheInvalidator(inv grokUsageCacheInvalidator) {
	if s != nil {
		s.usageInvalidator = inv
	}
}

// NewGrokOAuthService constructs GrokOAuthService.
func NewGrokOAuthService(
	accountRepo AccountRepository,
	groupRepo GroupRepository,
	proxyRepo ProxyRepository,
	apiKeyRepo APIKeyRepository,
	sessionStore GrokOAuthSessionStore,
	tokenCache OAuthTokenCache,
	cacheInvalidator TokenCacheInvalidator,
	tempUnschedCache TempUnschedCache,
	cfg *config.Config,
) *GrokOAuthService {
	var refreshHours float64
	if cfg != nil {
		refreshHours = cfg.TokenRefresh.RefreshBeforeExpiryHours
	}
	client := grok.NewClient(grok.ClientConfig{})
	return &GrokOAuthService{
		accountRepo:      accountRepo,
		groupRepo:        groupRepo,
		proxyRepo:        proxyRepo,
		apiKeyRepo:       apiKeyRepo,
		sessionStore:     sessionStore,
		tokenCache:       tokenCache,
		cacheInvalidator: cacheInvalidator,
		tempUnschedCache: tempUnschedCache,
		client:           client,
		refreshWindowFunc: func() time.Duration {
			if refreshHours <= 0 {
				return GrokMaxRefreshWindow
			}
			d := time.Duration(refreshHours * float64(time.Hour))
			if d > GrokMaxRefreshWindow {
				return GrokMaxRefreshWindow
			}
			return d
		},
		nowFunc: func() time.Time { return time.Now().UTC() },
	}
}

// SetClientForTest overrides the upstream client in unit tests.
func (s *GrokOAuthService) SetClientForTest(client GrokOAuthClient) {
	if s != nil {
		s.client = client
	}
}

func (s *GrokOAuthService) now() time.Time {
	if s != nil && s.nowFunc != nil {
		return s.nowFunc()
	}
	return time.Now().UTC()
}

func (s *GrokOAuthService) refreshWindow() time.Duration {
	if s != nil && s.refreshWindowFunc != nil {
		return s.refreshWindowFunc()
	}
	return GrokMaxRefreshWindow
}

func (s *GrokOAuthService) ensurePlatformEnabled() error {
	if !domain.GrokPlatformEnabled() {
		return ErrPlatformUnsupported
	}
	return nil
}

func (s *GrokOAuthService) resolveProxyURL(ctx context.Context, proxyID *int64) (string, error) {
	if proxyID == nil || *proxyID <= 0 {
		return "", nil
	}
	if s.proxyRepo == nil {
		return "", infraerrors.BadRequest("INVALID_PROXY", "proxy repository not configured")
	}
	p, err := s.proxyRepo.GetByID(ctx, *proxyID)
	if err != nil || p == nil {
		return "", infraerrors.BadRequest("INVALID_PROXY", "proxy not found")
	}
	return p.URL(), nil
}

func (s *GrokOAuthService) resolveAccountProxyURL(ctx context.Context, account *Account) (string, error) {
	if account == nil {
		return "", nil
	}
	if account.Proxy != nil {
		if account.SelfOnboarded && (!account.Proxy.IsActive() || strings.TrimSpace(account.Proxy.Host) == "") {
			return "", ErrAccountProxyRequired
		}
		return account.Proxy.URL(), nil
	}
	if account.ProxyID != nil && *account.ProxyID > 0 {
		if s.proxyRepo == nil {
			if account.SelfOnboarded {
				return "", ErrAccountProxyRequired
			}
			return "", infraerrors.BadRequest("INVALID_PROXY", "proxy repository not configured")
		}
		p, err := s.proxyRepo.GetByID(ctx, *account.ProxyID)
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return "", err
			}
			if account.SelfOnboarded {
				return "", ErrAccountProxyRequired
			}
			return "", infraerrors.BadRequest("INVALID_PROXY", "proxy not found")
		}
		if p == nil {
			if account.SelfOnboarded {
				return "", ErrAccountProxyRequired
			}
			return "", infraerrors.BadRequest("INVALID_PROXY", "proxy not found")
		}
		if account.SelfOnboarded && (!p.IsActive() || strings.TrimSpace(p.Host) == "") {
			return "", ErrAccountProxyRequired
		}
		return p.URL(), nil
	}
	if account.SelfOnboarded {
		return "", ErrAccountProxyRequired
	}
	return "", nil
}

// StartDeviceAuthorization starts an RFC 8628 device code flow and stores the
// short-TTL session in Redis.
func (s *GrokOAuthService) StartDeviceAuthorization(ctx context.Context, proxyID *int64) (*GrokDeviceCodeResult, error) {
	if err := s.ensurePlatformEnabled(); err != nil {
		return nil, err
	}
	if s.sessionStore == nil {
		return nil, ErrGrokOAuthSessionStoreUnavailable
	}
	proxyURL, err := s.resolveProxyURL(ctx, proxyID)
	if err != nil {
		return nil, err
	}

	flowCtx, cancel := context.WithTimeout(ctx, GrokOAuthFlowTimeout)
	defer cancel()

	dc, err := s.client.StartDeviceCode(flowCtx, proxyURL)
	if err != nil {
		return nil, mapGrokDeviceCodeStartError(err)
	}

	sessionID, err := grok.GenerateSessionID()
	if err != nil {
		return nil, infraerrors.InternalServer("GROK_OAUTH_SESSION_GEN_FAILED", "failed to generate grok device session")
	}

	ttl := time.Duration(dc.ExpiresIn) * time.Second
	if ttl <= 0 || ttl > GrokOAuthMaxSessionTTL {
		ttl = GrokOAuthMaxSessionTTL
	}
	now := s.now()
	expiresAt := now.Add(ttl)

	session := &GrokOAuthSession{
		DeviceCode:              dc.DeviceCode,
		UserCode:                dc.UserCode,
		VerificationURI:         dc.VerificationURI,
		VerificationURIComplete: dc.VerificationURIComplete,
		ProxyID:                 proxyID,
		ProxyURL:                proxyURL,
		Interval:                dc.Interval,
		ExpiresAt:               expiresAt,
		CreatedAt:               now,
	}
	if err := s.sessionStore.Save(ctx, sessionID, session, ttl); err != nil {
		return nil, err
	}

	return &GrokDeviceCodeResult{
		SessionID:               sessionID,
		UserCode:                dc.UserCode,
		VerificationURI:         dc.VerificationURI,
		VerificationURIComplete: dc.VerificationURIComplete,
		ExpiresIn:               int64(ttl.Seconds()),
		Interval:                dc.Interval,
		ExpiresAt:               expiresAt,
	}, nil
}

// CreateAccountFromDevice polls the device token, validates Grok Code
// subscription access, and atomically creates a marked grok_v1 oauth account.
// On authorization_pending / slow_down the session is NOT deleted so the admin
// UI can retry without restarting the device code flow.
func (s *GrokOAuthService) CreateAccountFromDevice(ctx context.Context, input GrokCreateFromDeviceInput) (*GrokOAuthAccountResult, error) {
	if err := s.ensurePlatformEnabled(); err != nil {
		return nil, err
	}
	if s.sessionStore == nil {
		return nil, ErrGrokOAuthSessionStoreUnavailable
	}
	sessionID := strings.TrimSpace(input.SessionID)
	if sessionID == "" {
		return nil, ErrGrokOAuthSessionInvalid
	}
	if input.RateMultiplier != nil && *input.RateMultiplier < 0 {
		return nil, infraerrors.BadRequest("INVALID_RATE_MULTIPLIER", "rate_multiplier must be >= 0")
	}
	proxyURLOverride, err := s.resolveProxyURL(ctx, input.ProxyID)
	if err != nil {
		return nil, err
	}
	groupIDs, err := dedupePositiveIDsStrict(input.GroupIDs)
	if err != nil {
		return nil, err
	}
	if err := validateGrokGroupIDs(ctx, s.groupRepo, groupIDs); err != nil {
		return nil, err
	}
	var carpoolUserIDs []int64
	if input.CarpoolUserIDs != nil {
		carpoolUserIDs, err = dedupePositiveIDsStrict(*input.CarpoolUserIDs)
		if err != nil {
			return nil, infraerrors.BadRequest("INVALID_CARPOOL_USER_IDS", "carpool_user_ids must contain positive user IDs")
		}
	}
	var carpoolAPIKeys []CarpoolAPIKeyRef
	if input.CarpoolAPIKeyIDs != nil {
		carpoolAPIKeys, err = resolveCarpoolAPIKeysWithRepo(ctx, s.apiKeyRepo, *input.CarpoolAPIKeyIDs)
		if err != nil {
			return nil, err
		}
	}
	creator, ok := s.accountRepo.(AccountGroupCreator)
	if !ok {
		return nil, ErrGrokAccountPersistFailed
	}

	session, err := s.loadValidSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}

	proxyID := session.ProxyID
	proxyURL := session.ProxyURL
	if input.ProxyID != nil {
		proxyID = input.ProxyID
		proxyURL = proxyURLOverride
	}

	flowCtx, cancel := context.WithTimeout(ctx, GrokOAuthFlowTimeout)
	defer cancel()

	tokResp, err := s.pollDeviceTokenHandlingSession(flowCtx, sessionID, session, proxyURL)
	if err != nil {
		return nil, err
	}

	sub, err := s.verifySubscription(flowCtx, tokResp.AccessToken, proxyURL)
	if err != nil {
		return nil, err
	}

	now := s.now()
	expiresAt := now.Add(time.Duration(tokResp.ExpiresIn) * time.Second).UTC()
	creds := buildGrokCredentials(nil, tokResp.AccessToken, tokResp.RefreshToken, tokResp.Scope, tokResp.TokenType, s.client.ClientID(), tokResp.ExpiresIn, expiresAt, now)
	creds[grokAuthVersionCredentialKey] = creds["_token_version"]

	extra := make(map[string]any)
	applyGrokSubscriptionExtra(extra, sub)
	if input.CarpoolUsersOnly != nil {
		extra["claude_oauth_carpool_users_only"] = *input.CarpoolUsersOnly
	}

	name := strings.TrimSpace(input.Name)
	if name == "" {
		if email := strings.TrimSpace(sub.Email); email != "" {
			name = email
		} else if uid := strings.TrimSpace(sub.UserID); uid != "" {
			name = "grok-" + uid
		} else {
			name = "grok-" + randomShortHex()
		}
	}
	concurrency := input.Concurrency
	if concurrency <= 0 {
		concurrency = 5
	}
	account := &Account{
		Name:           name,
		Notes:          normalizeAccountNotes(input.Notes),
		Platform:       PlatformGrok,
		Type:           AccountTypeOAuth,
		Credentials:    creds,
		Extra:          extra,
		ProxyID:        proxyID,
		Concurrency:    concurrency,
		Priority:       input.Priority,
		RateMultiplier: input.RateMultiplier,
		Status:         StatusActive,
		Schedulable:    true,
		GroupIDs:       groupIDs,
		CarpoolUserIDs: carpoolUserIDs,
		CarpoolAPIKeys: carpoolAPIKeys,
	}

	createCtx := WithGrokOAuthCreate(ctx)
	if err := creator.CreateWithGroups(createCtx, account, groupIDs); err != nil {
		if errors.Is(err, ErrPlatformUnsupported) || errors.Is(err, ErrGrokGroupInvalid) || errors.Is(err, ErrGrokAccountNotManageable) {
			return nil, err
		}
		slog.Error("grok_oauth.create_persist_failed", "error", err)
		return nil, ErrGrokAccountPersistFailed
	}

	return buildGrokOAuthAccountResult(account, &expiresAt), nil
}

// ReauthAccountFromDevice re-authorizes an existing manageable Grok OAuth account.
func (s *GrokOAuthService) ReauthAccountFromDevice(ctx context.Context, accountID int64, input GrokReauthInput) (*GrokOAuthAccountResult, error) {
	if err := s.ensurePlatformEnabled(); err != nil {
		return nil, err
	}
	if s.sessionStore == nil {
		return nil, ErrGrokOAuthSessionStoreUnavailable
	}
	sessionID := strings.TrimSpace(input.SessionID)
	if sessionID == "" {
		return nil, ErrGrokOAuthSessionInvalid
	}
	proxyURLOverride, err := s.resolveProxyURL(ctx, input.ProxyID)
	if err != nil {
		return nil, err
	}

	lockRelease, err := s.acquireAccountLock(ctx, accountID)
	if err != nil {
		return nil, err
	}
	defer lockRelease()

	lockDeadline := time.Now().Add(GrokRefreshLockBudget)
	lockCtx, lockCancel := context.WithDeadline(ctx, lockDeadline)
	defer lockCancel()

	existing, err := s.accountRepo.GetByID(lockCtx, accountID)
	if err != nil {
		return nil, err
	}
	if !IsGrokAccountManageable(existing.Platform, existing.Type, existing.Credentials) {
		return nil, ErrGrokAccountNotManageable
	}
	expectedVersion := existing.GetCredentialAsInt64("_token_version")
	expectedUserID := strings.TrimSpace(existing.GetExtraString(grok.ExtraKeyXAIUserID))

	session, err := s.loadValidSession(lockCtx, sessionID)
	if err != nil {
		return nil, err
	}
	proxyURL := session.ProxyURL
	if input.ProxyID != nil {
		proxyURL = proxyURLOverride
	} else if proxyURL == "" {
		accProxy, pErr := s.resolveAccountProxyURL(lockCtx, existing)
		if pErr != nil {
			return nil, pErr
		}
		proxyURL = accProxy
	}

	flowCtx, cancel := context.WithTimeout(lockCtx, GrokOAuthFlowTimeout)
	defer cancel()

	tokResp, err := s.pollDeviceTokenHandlingSession(flowCtx, sessionID, session, proxyURL)
	if err != nil {
		return nil, err
	}

	sub, err := s.verifySubscription(flowCtx, tokResp.AccessToken, proxyURL)
	if err != nil {
		return nil, err
	}
	if expectedUserID != "" {
		gotUserID := strings.TrimSpace(sub.UserID)
		if gotUserID == "" || gotUserID != expectedUserID {
			return nil, ErrGrokReauthIdentityMismatch
		}
	}

	now := s.now()
	expiresAt := now.Add(time.Duration(tokResp.ExpiresIn) * time.Second).UTC()

	// Once upstream token exchange succeeded, persist within the remaining lock
	// budget even if the caller disconnects or the runtime switch flips off
	// mid-flight so newly issued/rotated refresh tokens are never dropped.
	persistCtx, persistCancel := context.WithDeadline(context.WithoutCancel(ctx), lockDeadline)
	defer persistCancel()

	clearedTempUnsched := false
	committed, err := s.accountRepo.UpdateLocked(persistCtx, accountID, func(locked *Account) error {
		if !isGrokAccountRowStructurallyValid(locked) {
			return ErrGrokAccountNotManageable
		}
		if locked.GetCredentialAsInt64("_token_version") != expectedVersion {
			return ErrGrokVersionConflict
		}
		prevAuthVersion := locked.GetCredentialAsInt64(grokAuthVersionCredentialKey)
		locked.Credentials = buildGrokCredentials(
			locked.Credentials,
			tokResp.AccessToken,
			tokResp.RefreshToken,
			tokResp.Scope,
			tokResp.TokenType,
			s.client.ClientID(),
			tokResp.ExpiresIn,
			expiresAt,
			now,
		)
		nextAuthVersion := locked.GetCredentialAsInt64("_token_version")
		if nextAuthVersion <= prevAuthVersion {
			nextAuthVersion = prevAuthVersion + 1
		}
		locked.Credentials[grokAuthVersionCredentialKey] = nextAuthVersion

		extra := maps.Clone(locked.Extra)
		if extra == nil {
			extra = make(map[string]any)
		}
		applyGrokSubscriptionExtra(extra, sub)
		delete(extra, passiveUsageGrokQuotaKey)
		delete(extra, passiveUsageGrokSampledAtKey)
		delete(extra, passiveUsageGrokTokenVersionKey)
		delete(extra, passiveUsageGrokAuthVersionKey)
		locked.Extra = extra

		if locked.Status == StatusError {
			locked.Status = StatusActive
			locked.ErrorMessage = ""
		}
		if locked.TempUnschedulableUntil != nil &&
			now.Before(*locked.TempUnschedulableUntil) &&
			strings.HasPrefix(locked.TempUnschedulableReason, GrokTempUnschedReasonPrefix) {
			locked.TempUnschedulableUntil = nil
			locked.TempUnschedulableReason = ""
			clearedTempUnsched = true
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrGrokAccountNotManageable) {
			return nil, err
		}
		if errors.Is(err, ErrGrokVersionConflict) {
			return nil, ErrGrokRefreshInProgress
		}
		slog.Error("grok_oauth.reauth_persist_failed", "account_id", accountID, "error", err)
		return nil, ErrGrokPersistFailed
	}

	if clearedTempUnsched && s.tempUnschedCache != nil {
		if clearErr := s.tempUnschedCache.DeleteTempUnsched(persistCtx, committed.ID); clearErr != nil {
			slog.Warn("grok_oauth.clear_temp_unsched_cache_failed", "account_id", committed.ID, "error", clearErr)
		}
	}
	s.invalidateTokenCache(persistCtx, committed)
	if s.usageInvalidator != nil {
		s.usageInvalidator.InvalidateGrokUsageCache(accountID)
	}

	return buildGrokOAuthAccountResult(committed, &expiresAt), nil
}

// RefreshAccount performs a coordinated token refresh using in-process
// singleflight, distributed Redis account lock, and DB row-lock optimistic
// _token_version check (protecting against refresh_token rotation races).
func (s *GrokOAuthService) RefreshAccount(ctx context.Context, accountID int64, source GrokRefreshSource) (*GrokRefreshResult, error) {
	if source == GrokRefreshBackground {
		if !domain.GrokSchedulingEnabled() {
			return nil, ErrPlatformUnsupported
		}
	} else {
		if err := s.ensurePlatformEnabled(); err != nil {
			return nil, err
		}
	}

	flightKey := fmt.Sprintf("grok_refresh:%d:%s", accountID, source)
	val, err, _ := s.refreshFlight.Do(flightKey, func() (any, error) {
		return s.refreshAccountLocked(ctx, accountID, source)
	})
	if err != nil {
		return nil, err
	}
	res, _ := val.(*GrokRefreshResult)
	return res, nil
}

func (s *GrokOAuthService) refreshAccountLocked(ctx context.Context, accountID int64, source GrokRefreshSource) (*GrokRefreshResult, error) {
	if s.tokenCache == nil {
		return nil, ErrGrokRefreshLockUnavailable
	}
	cacheKey := grokAccountLockKey(accountID)
	lockToken, acquired, lockErr := s.tokenCache.AcquireRefreshLock(ctx, cacheKey, GrokRefreshLockTTL)
	if lockErr != nil {
		return nil, ErrGrokRefreshLockUnavailable.WithCause(lockErr)
	}
	if !acquired {
		return &GrokRefreshResult{Outcome: GrokRefreshOutcomeLockHeld}, nil
	}
	defer releaseRefreshLockDetached(ctx, s.tokenCache, cacheKey, lockToken)

	lockDeadline := time.Now().Add(GrokRefreshLockBudget)
	lockCtx, lockCancel := context.WithDeadline(ctx, lockDeadline)
	defer lockCancel()

	freshAccount, err := s.accountRepo.GetByID(lockCtx, accountID)
	if err != nil {
		return nil, ErrGrokDBReadFailed.WithCause(err)
	}
	if freshAccount == nil {
		return nil, ErrAccountNotFound
	}

	if source == GrokRefreshBackground {
		if freshAccount.Type != AccountTypeOAuth || !IsGrokAccountUsable(freshAccount.Platform, freshAccount.Credentials) {
			return nil, ErrGrokAccountNotManageable
		}
	} else {
		if !IsGrokAccountManageable(freshAccount.Platform, freshAccount.Type, freshAccount.Credentials) {
			return nil, ErrGrokAccountNotManageable
		}
	}

	if source == GrokRefreshBackground {
		refresher := NewGrokTokenRefresher(s)
		if !refresher.NeedsRefresh(freshAccount, s.refreshWindow()) {
			return &GrokRefreshResult{
				Outcome: GrokRefreshOutcomeAlreadyRefreshed,
				Account: freshAccount,
			}, nil
		}
	}

	expectedVersion := freshAccount.GetCredentialAsInt64("_token_version")
	startedWith := *freshAccount
	refreshToken := strings.TrimSpace(freshAccount.GetCredential("refresh_token"))
	if refreshToken == "" {
		revErr := &grok.OAuthError{
			Kind:        grok.ErrKindAccountAuthRevoked,
			SafeMessage: "missing refresh_token",
		}
		if source == GrokRefreshBackground {
			persistCtx, persistCancel := context.WithDeadline(context.WithoutCancel(ctx), lockDeadline)
			s.markRevokedIfVersion(persistCtx, accountID, expectedVersion, revErr.SafeMessage)
			persistCancel()
		}
		return nil, &GrokRefreshError{Err: revErr, ObservedVersion: expectedVersion}
	}

	proxyURL, err := s.resolveAccountProxyURL(lockCtx, freshAccount)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, &GrokRefreshError{Err: err, ObservedVersion: expectedVersion}
		}
		return nil, &GrokRefreshError{
			Err: &grok.OAuthError{
				Kind:        grok.ErrKindTransient,
				SafeMessage: "account proxy unavailable",
			},
			ObservedVersion: expectedVersion,
		}
	}

	rfResp, err := s.client.RefreshToken(lockCtx, refreshToken, proxyURL)
	if err != nil {
		if source == GrokRefreshBackground {
			if oauthErr, ok := grok.AsOAuthError(err); ok && oauthErr.Kind == grok.ErrKindAccountAuthRevoked {
				persistCtx, persistCancel := context.WithDeadline(context.WithoutCancel(ctx), lockDeadline)
				s.markRevokedIfVersion(persistCtx, accountID, expectedVersion, oauthErr.SafeMessage)
				persistCancel()
			}
		}
		return nil, &GrokRefreshError{Err: err, ObservedVersion: expectedVersion}
	}

	now := s.now()
	nextRefreshToken := strings.TrimSpace(rfResp.RefreshToken)
	if nextRefreshToken == "" {
		nextRefreshToken = refreshToken
	}
	expiresAt := now.Add(time.Duration(rfResp.ExpiresIn) * time.Second).UTC()

	// Once upstream RefreshToken succeeded, persist within the remaining lock
	// budget even if the caller disconnects or the runtime gate flips off
	// mid-flight, otherwise a rotated refresh_token would be permanently lost.
	persistCtx, persistCancel := context.WithDeadline(context.WithoutCancel(ctx), lockDeadline)
	defer persistCancel()

	clearedTempUnsched := false
	committed, err := s.accountRepo.UpdateLocked(persistCtx, accountID, func(locked *Account) error {
		if !isGrokAccountRowStructurallyValid(locked) {
			return ErrGrokAccountNotManageable
		}
		if locked.GetCredentialAsInt64("_token_version") != expectedVersion {
			return ErrGrokVersionConflict
		}
		// Preserve _auth_version across normal token refreshes.
		prevAuthVersion := locked.GetCredentialAsInt64(grokAuthVersionCredentialKey)
		locked.Credentials = buildGrokCredentials(
			locked.Credentials,
			rfResp.AccessToken,
			nextRefreshToken,
			rfResp.Scope,
			rfResp.TokenType,
			s.client.ClientID(),
			rfResp.ExpiresIn,
			expiresAt,
			now,
		)
		if prevAuthVersion > 0 {
			locked.Credentials[grokAuthVersionCredentialKey] = prevAuthVersion
		}
		if locked.TempUnschedulableUntil != nil &&
			now.Before(*locked.TempUnschedulableUntil) &&
			strings.HasPrefix(locked.TempUnschedulableReason, GrokTempUnschedReasonPrefix) {
			locked.TempUnschedulableUntil = nil
			locked.TempUnschedulableReason = ""
			clearedTempUnsched = true
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrGrokAccountNotManageable) {
			return nil, err
		}
		if errors.Is(err, ErrGrokVersionConflict) {
			return nil, ErrGrokRefreshInProgress
		}
		slog.Error("grok_oauth.refresh_persist_failed", "account_id", accountID, "error", err)
		return nil, ErrGrokPersistFailed
	}

	if clearedTempUnsched && s.tempUnschedCache != nil {
		if clearErr := s.tempUnschedCache.DeleteTempUnsched(persistCtx, committed.ID); clearErr != nil {
			slog.Warn("grok_oauth.clear_temp_unsched_cache_failed", "account_id", committed.ID, "error", clearErr)
		}
	}
	s.invalidateTokenCache(persistCtx, committed)

	return &GrokRefreshResult{
		Outcome:         GrokRefreshOutcomeRefreshed,
		Account:         committed,
		RecoveryBasis:   &startedWith,
		TokenExpiresAt:  &expiresAt,
		ObservedVersion: committed.GetCredentialAsInt64("_token_version"),
	}, nil
}

// TestAccountConnection performs a non-billable connectivity check calling
// GET /v1/user?include=subscription with the account's current access token.
// It NEVER sends a model request and NEVER mutates credentials.
func (s *GrokOAuthService) TestAccountConnection(ctx context.Context, account *Account) (*grok.UserSubscriptionResponse, error) {
	if account == nil || !IsGrokAccountManageable(account.Platform, account.Type, account.Credentials) {
		return nil, ErrGrokAccountNotManageable
	}
	accessToken := strings.TrimSpace(account.GetCredential("access_token"))
	if accessToken == "" {
		return nil, &grok.OAuthError{Kind: grok.ErrKindTransient, SafeMessage: "missing access_token"}
	}
	proxyURL, err := s.resolveAccountProxyURL(ctx, account)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		return nil, &grok.OAuthError{Kind: grok.ErrKindTransient, SafeMessage: "account proxy unavailable"}
	}
	return s.client.FetchUserSubscription(withGrokNormalizedIdentity(ctx), accessToken, proxyURL)
}

// RetrieveBillingForAccount performs a non-billable quota query calling
// GET /v1/billing?format=credits on cli-chat-proxy.grok.com.
// If the access token is expired/near-expiry or rejected with HTTP 401, it
// refreshes once through RefreshAccount before retrying.
func (s *GrokOAuthService) RetrieveBillingForAccount(ctx context.Context, account *Account) (*grok.BillingResponse, error) {
	if account == nil || !IsGrokAccountManageable(account.Platform, account.Type, account.Credentials) {
		return nil, ErrGrokAccountNotManageable
	}
	active := account
	refreshed := false

	accessToken := strings.TrimSpace(active.GetCredential("access_token"))
	needsRefresh := accessToken == ""
	if !needsRefresh {
		if expStr := strings.TrimSpace(active.GetCredential("expires_at")); expStr != "" {
			if exp, err := time.Parse(time.RFC3339, expStr); err == nil {
				if !exp.After(s.now().Add(2 * time.Minute)) {
					needsRefresh = true
				}
			}
		}
	}
	if needsRefresh && strings.TrimSpace(active.GetCredential("refresh_token")) != "" {
		if res, rErr := s.RefreshAccount(ctx, active.ID, GrokRefreshManual); rErr == nil && res != nil && res.Account != nil {
			active = res.Account
			accessToken = strings.TrimSpace(active.GetCredential("access_token"))
			refreshed = true
		} else if accessToken == "" && rErr != nil {
			return nil, rErr
		}
	}
	if accessToken == "" {
		return nil, &grok.OAuthError{Kind: grok.ErrKindTransient, SafeMessage: "missing access_token"}
	}
	proxyURL, err := s.resolveAccountProxyURL(ctx, active)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		return nil, &grok.OAuthError{Kind: grok.ErrKindTransient, SafeMessage: "account proxy unavailable"}
	}
	billingCtx := withGrokNormalizedIdentity(ctx)
	resp, err := s.client.FetchBilling(billingCtx, accessToken, proxyURL)
	if err == nil {
		return resp, nil
	}
	var oauthErr *grok.OAuthError
	if !refreshed && errors.As(err, &oauthErr) && oauthErr.HTTPStatus == http.StatusUnauthorized && strings.TrimSpace(active.GetCredential("refresh_token")) != "" {
		if res, rErr := s.RefreshAccount(ctx, active.ID, GrokRefreshManual); rErr == nil && res != nil && res.Account != nil {
			freshToken := strings.TrimSpace(res.Account.GetCredential("access_token"))
			if freshToken != "" && freshToken != accessToken {
				return s.client.FetchBilling(billingCtx, freshToken, proxyURL)
			}
		}
	}
	return nil, err
}

// isGrokAccountRowStructurallyValid checks the immutable row invariants for a
// Grok OAuth account independent of runtime feature switches.
func isGrokAccountRowStructurallyValid(locked *Account) bool {
	return locked != nil &&
		locked.Platform == PlatformGrok &&
		locked.Type == AccountTypeOAuth &&
		HasGrokAccountMarker(locked.Credentials)
}

func (s *GrokOAuthService) markRevokedIfVersion(ctx context.Context, accountID, expectedVersion int64, safeMsg string) {
	_, err := s.accountRepo.UpdateLocked(ctx, accountID, func(locked *Account) error {
		if !isGrokAccountRowStructurallyValid(locked) {
			return ErrGrokVersionConflict
		}
		if locked.GetCredentialAsInt64("_token_version") != expectedVersion {
			return ErrGrokVersionConflict
		}
		alreadyRevoked := locked.Status == StatusError && strings.HasPrefix(locked.ErrorMessage, GrokRevokedErrorPrefix)
		if locked.Status != StatusActive && !alreadyRevoked {
			return ErrGrokVersionConflict
		}
		locked.Status = StatusError
		locked.ErrorMessage = GrokRevokedErrorPrefix + safeMsg
		return nil
	})
	if err != nil && !errors.Is(err, ErrGrokVersionConflict) {
		slog.Error("grok_oauth.mark_revoked_failed", "account_id", accountID, "error", err)
	}
}

// MarkTempUnschedulableIfVersion sets temp_unschedulable ONLY if the locked row
// still matches expectedVersion, remains manageable and active, and does not
// have an active non-Grok-refresh temp_unschedulable reason.
func (s *GrokOAuthService) MarkTempUnschedulableIfVersion(ctx context.Context, accountID, expectedVersion int64, until time.Time, reason string) error {
	now := s.now()
	_, err := s.accountRepo.UpdateLocked(ctx, accountID, func(locked *Account) error {
		if !IsGrokAccountManageable(locked.Platform, locked.Type, locked.Credentials) {
			return ErrGrokVersionConflict
		}
		if locked.GetCredentialAsInt64("_token_version") != expectedVersion {
			return ErrGrokVersionConflict
		}
		if locked.Status != StatusActive {
			return ErrGrokVersionConflict
		}
		if locked.TempUnschedulableUntil != nil &&
			now.Before(*locked.TempUnschedulableUntil) &&
			!strings.HasPrefix(locked.TempUnschedulableReason, GrokTempUnschedReasonPrefix) {
			return ErrGrokVersionConflict
		}
		if locked.TempUnschedulableUntil != nil && !locked.TempUnschedulableUntil.Before(until) {
			return nil
		}
		t := until
		locked.TempUnschedulableUntil = &t
		locked.TempUnschedulableReason = reason
		return nil
	})
	if errors.Is(err, ErrGrokVersionConflict) {
		return nil
	}
	return err
}

func (s *GrokOAuthService) loadValidSession(ctx context.Context, sessionID string) (*GrokOAuthSession, error) {
	session, err := s.sessionStore.Get(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if session == nil || strings.TrimSpace(session.DeviceCode) == "" {
		return nil, ErrGrokOAuthSessionInvalid
	}
	if !session.ExpiresAt.IsZero() && !s.now().Before(session.ExpiresAt) {
		_ = s.sessionStore.Delete(ctx, sessionID)
		return nil, ErrGrokDeviceCodeExpired
	}
	return session, nil
}

func (s *GrokOAuthService) pollDeviceTokenHandlingSession(ctx context.Context, sessionID string, session *GrokOAuthSession, proxyURL string) (*grok.TokenResponse, error) {
	if !session.NextPollAfter.IsZero() && s.now().Before(session.NextPollAfter) {
		return nil, ErrGrokSlowDown
	}
	tokResp, err := s.client.PollDeviceToken(ctx, session.DeviceCode, proxyURL)
	if err != nil {
		if oauthErr, ok := grok.AsOAuthError(err); ok {
			switch oauthErr.Kind {
			case grok.ErrKindAuthorizationPending:
				now := s.now()
				intervalSec := session.Interval
				if intervalSec < 5 {
					intervalSec = 5
				}
				updated := *session
				updated.Interval = intervalSec
				updated.NextPollAfter = now.Add(time.Duration(intervalSec) * time.Second)
				s.persistSessionPollState(ctx, sessionID, &updated, now)
				return nil, ErrGrokAuthorizationPending
			case grok.ErrKindSlowDown:
				now := s.now()
				intervalSec := session.Interval
				if intervalSec < 5 {
					intervalSec = 5
				}
				// Per RFC 8628 Section 3.5, increase polling interval by 5 seconds.
				intervalSec += 5
				updated := *session
				updated.Interval = intervalSec
				updated.NextPollAfter = now.Add(time.Duration(intervalSec) * time.Second)
				s.persistSessionPollState(ctx, sessionID, &updated, now)
				return nil, ErrGrokSlowDown
			case grok.ErrKindExpiredToken:
				_ = s.sessionStore.Delete(context.WithoutCancel(ctx), sessionID)
				return nil, ErrGrokDeviceCodeExpired
			case grok.ErrKindAccessDenied:
				_ = s.sessionStore.Delete(context.WithoutCancel(ctx), sessionID)
				return nil, ErrGrokAccessDenied
			case grok.ErrKindAccountAuthRevoked:
				_ = s.sessionStore.Delete(context.WithoutCancel(ctx), sessionID)
				return nil, infraerrors.BadRequest("GROK_DEVICE_CODE_INVALID", "device authorization rejected by xAI")
			case grok.ErrKindRateLimited:
				return nil, infraerrors.New(502, "GROK_UPSTREAM_RATE_LIMITED", "xAI OAuth rate limited")
			}
		}
		return nil, infraerrors.New(502, "GROK_TOKEN_EXCHANGE_FAILED", "failed to poll xAI device token")
	}
	// Success: delete session immediately so it cannot be replayed.
	_ = s.sessionStore.Delete(context.WithoutCancel(ctx), sessionID)
	return tokResp, nil
}

func (s *GrokOAuthService) persistSessionPollState(ctx context.Context, sessionID string, updated *GrokOAuthSession, now time.Time) {
	if s.sessionStore == nil || updated == nil {
		return
	}
	remaining := updated.ExpiresAt.Sub(now)
	if remaining <= 0 {
		return
	}
	if remaining > GrokOAuthMaxSessionTTL {
		remaining = GrokOAuthMaxSessionTTL
	}
	if err := s.sessionStore.Update(context.WithoutCancel(ctx), sessionID, updated, remaining); err != nil {
		slog.Warn("grok_oauth.update_session_poll_state_failed", "error", err)
	}
}

func (s *GrokOAuthService) verifySubscription(ctx context.Context, accessToken, proxyURL string) (*grok.UserSubscriptionResponse, error) {
	sub, err := s.client.FetchUserSubscription(withGrokNormalizedIdentity(ctx), accessToken, proxyURL)
	if err != nil {
		slog.Warn("grok_oauth.subscription_check_failed", "error", err)
		return nil, ErrGrokSubscriptionCheckFailed
	}
	if sub == nil {
		return nil, ErrGrokSubscriptionCheckFailed
	}
	if strings.TrimSpace(sub.UserBlockedReason) != "" {
		return nil, ErrGrokAccountBlocked
	}
	if !sub.HasGrokCodeAccess {
		return nil, ErrGrokSubscriptionRequired
	}
	return sub, nil
}

func (s *GrokOAuthService) acquireAccountLock(ctx context.Context, accountID int64) (func(), error) {
	if s.tokenCache == nil {
		return nil, ErrGrokRefreshLockUnavailable
	}
	cacheKey := grokAccountLockKey(accountID)
	lockToken, acquired, lockErr := s.tokenCache.AcquireRefreshLock(ctx, cacheKey, GrokRefreshLockTTL)
	if lockErr != nil {
		return nil, ErrGrokRefreshLockUnavailable.WithCause(lockErr)
	}
	if !acquired {
		return nil, ErrGrokRefreshInProgress
	}
	return func() {
		releaseRefreshLockDetached(ctx, s.tokenCache, cacheKey, lockToken)
	}, nil
}

func (s *GrokOAuthService) invalidateTokenCache(ctx context.Context, account *Account) {
	if s.cacheInvalidator == nil || account == nil {
		return
	}
	if err := s.cacheInvalidator.InvalidateToken(ctx, account); err != nil {
		slog.Warn("grok_oauth.invalidate_token_cache_failed", "account_id", account.ID, "error", err)
	}
}

func mapGrokDeviceCodeStartError(err error) error {
	oauthErr, ok := grok.AsOAuthError(err)
	if !ok {
		return infraerrors.New(502, "GROK_DEVICE_CODE_FAILED", "failed to request xAI device code")
	}
	switch oauthErr.Kind {
	case grok.ErrKindClientConfig:
		return infraerrors.ServiceUnavailable("GROK_OAUTH_CLIENT_CONFIG_ERROR", "xAI oauth client configuration rejected")
	case grok.ErrKindRateLimited:
		return infraerrors.New(502, "GROK_UPSTREAM_RATE_LIMITED", "xAI OAuth rate limited")
	default:
		return infraerrors.New(502, "GROK_DEVICE_CODE_FAILED", "failed to request xAI device code")
	}
}

func mapGrokRefreshError(err error) error {
	oauthErr, ok := grok.AsOAuthError(err)
	if !ok {
		return infraerrors.New(502, "GROK_TOKEN_REFRESH_FAILED", "grok token refresh failed")
	}
	switch oauthErr.Kind {
	case grok.ErrKindAccountAuthRevoked:
		return infraerrors.BadRequest("GROK_OAUTH_AUTH_REVOKED", "xAI authorization was revoked; please re-authorize")
	case grok.ErrKindClientConfig:
		return infraerrors.ServiceUnavailable("GROK_OAUTH_CLIENT_CONFIG_ERROR", "xAI oauth client configuration rejected")
	case grok.ErrKindRateLimited:
		return infraerrors.New(502, "GROK_UPSTREAM_RATE_LIMITED", "xAI OAuth rate limited")
	default:
		return infraerrors.New(502, "GROK_TOKEN_REFRESH_FAILED", "grok token refresh failed")
	}
}

// MapGrokRefreshResultError maps an upstream *grok.OAuthError from RefreshAccount
// into a safe API error.
func MapGrokRefreshResultError(err error) error {
	if err == nil {
		return nil
	}
	if _, ok := grok.AsOAuthError(err); ok {
		return mapGrokRefreshError(err)
	}
	return err
}

func grokAccountLockKey(accountID int64) string {
	return "grok:account:" + strconv.FormatInt(accountID, 10)
}

func buildGrokCredentials(
	existing map[string]any,
	accessToken, refreshToken, scope, tokenType, clientID string,
	expiresIn int64,
	expiresAt, now time.Time,
) map[string]any {
	creds := maps.Clone(existing)
	if creds == nil {
		creds = make(map[string]any)
	}
	delete(creds, "id_token")

	var prevVersion int64
	if existing != nil {
		tmp := &Account{Credentials: existing}
		prevVersion = tmp.GetCredentialAsInt64("_token_version")
	}
	nextVersion := now.UnixMilli()
	if nextVersion <= prevVersion {
		nextVersion = prevVersion + 1
	}

	if strings.TrimSpace(tokenType) == "" {
		tokenType = "Bearer"
	}
	if strings.TrimSpace(scope) == "" {
		scope = grok.DefaultScopes
	}
	creds["access_token"] = strings.TrimSpace(accessToken)
	creds["refresh_token"] = strings.TrimSpace(refreshToken)
	creds["expires_at"] = expiresAt.UTC().Format(time.RFC3339)
	creds["expires_in"] = expiresIn
	creds["scope"] = scope
	creds["token_type"] = tokenType
	creds["client_id"] = clientID
	creds[GrokAccountMarkerKey] = true
	creds["_token_version"] = nextVersion
	creds["last_refreshed_at"] = now.UTC().Format(time.RFC3339Nano)
	return creds
}

func applyGrokSubscriptionExtra(extra map[string]any, sub *grok.UserSubscriptionResponse) {
	if extra == nil || sub == nil {
		return
	}
	if uid := strings.TrimSpace(sub.UserID); uid != "" {
		extra[grok.ExtraKeyXAIUserID] = uid
	}
	if email := strings.TrimSpace(sub.Email); email != "" {
		extra[grok.ExtraKeyEmail] = email
	}
	if tier := strings.TrimSpace(sub.SubscriptionTier); tier != "" {
		extra[grok.ExtraKeySubscriptionTier] = tier
	}
	extra[grok.ExtraKeyCodingDataRetentionOptOut] = sub.CodingDataRetentionOptOut
}

func buildGrokOAuthAccountResult(account *Account, expiresAt *time.Time) *GrokOAuthAccountResult {
	out := &GrokOAuthAccountResult{
		Account:        BuildGrokAccountSummary(account),
		TokenExpiresAt: expiresAt,
	}
	if account != nil {
		out.SubscriptionTier = account.GetExtraString(grok.ExtraKeySubscriptionTier)
		out.XAIUserID = account.GetExtraString(grok.ExtraKeyXAIUserID)
		out.Email = account.GetExtraString(grok.ExtraKeyEmail)
	}
	return out
}

func validateGrokGroupIDs(ctx context.Context, groupRepo GroupRepository, groupIDs []int64) error {
	if len(groupIDs) == 0 {
		return nil
	}
	if groupRepo == nil {
		return ErrGrokGroupInvalid
	}
	for _, gid := range groupIDs {
		if gid <= 0 {
			return ErrGroupNotFound
		}
		g, err := groupRepo.GetByID(ctx, gid)
		if err != nil {
			if errors.Is(err, ErrGroupNotFound) {
				return ErrGroupNotFound
			}
			return err
		}
		if g == nil {
			return ErrGroupNotFound
		}
		if g.Platform != PlatformGrok {
			return ErrGrokGroupInvalid
		}
		if g.IsMarketAsk() {
			return ErrMarketAskAdminMemberForbidden
		}
	}
	return nil
}

// preserveGrokOAuthOwnedExtra ensures ordinary admin edits cannot modify or
// remove Grok OAuth-owned identity/subscription metadata keys.
func preserveGrokOAuthOwnedExtra(dst, current map[string]any) map[string]any {
	if dst == nil {
		dst = make(map[string]any)
	}
	for _, key := range grok.OAuthOwnedExtraKeys {
		delete(dst, key)
		if current != nil {
			if v, ok := current[key]; ok {
				dst[key] = v
			}
		}
	}
	return dst
}

// stripGrokOAuthOwnedExtra removes Grok OAuth-owned keys from a bulk patch.
func stripGrokOAuthOwnedExtra(patch map[string]any) map[string]any {
	if patch == nil {
		return nil
	}
	cloned := maps.Clone(patch)
	for _, key := range grok.OAuthOwnedExtraKeys {
		delete(cloned, key)
	}
	return cloned
}

// GrokTokenRefresher implements TokenRefresher for marked (grok_v1) Grok OAuth
// accounts.
type GrokTokenRefresher struct {
	oauthService *GrokOAuthService
}

// NewGrokTokenRefresher constructs a GrokTokenRefresher.
func NewGrokTokenRefresher(oauthService *GrokOAuthService) *GrokTokenRefresher {
	return &GrokTokenRefresher{oauthService: oauthService}
}

// CacheKey returns the cache/lock key for the account.
func (r *GrokTokenRefresher) CacheKey(account *Account) string {
	return GrokTokenCacheKey(account)
}

// CanRefresh reports whether this refresher handles the account.
func (r *GrokTokenRefresher) CanRefresh(account *Account) bool {
	if account == nil {
		return false
	}
	return account.Type == AccountTypeOAuth && IsGrokAccountUsable(account.Platform, account.Credentials)
}

// NeedsRefresh refreshes Grok access tokens (6h TTL) within 30 minutes of
// expiry while respecting a 60s minimum refresh gap.
func (r *GrokTokenRefresher) NeedsRefresh(account *Account, globalWindow time.Duration) bool {
	if account == nil {
		return false
	}
	expiresAt := account.GetCredentialAsTime("expires_at")
	if expiresAt == nil {
		return false
	}
	now := time.Now().UTC()
	if r.oauthService != nil {
		now = r.oauthService.now()
	}
	if lastRefreshed := account.GetCredentialAsTime("last_refreshed_at"); lastRefreshed != nil {
		if now.Sub(*lastRefreshed) < GrokMinRefreshGap {
			return false
		}
	}
	effectiveWindow := globalWindow
	if effectiveWindow <= 0 || effectiveWindow > GrokMaxRefreshWindow {
		effectiveWindow = GrokMaxRefreshWindow
	}
	expiresIn := account.GetCredentialAsInt64("expires_in")
	if expiresIn > 0 && time.Duration(expiresIn)*time.Second < time.Hour {
		shortWindow := time.Duration(expiresIn) * time.Second / 3
		if shortWindow < time.Minute {
			shortWindow = time.Minute
		}
		if shortWindow < effectiveWindow {
			effectiveWindow = shortWindow
		}
	}
	return expiresAt.Sub(now) < effectiveWindow
}

// Refresh delegates to GrokOAuthService.RefreshAccount.
func (r *GrokTokenRefresher) Refresh(ctx context.Context, account *Account) (map[string]any, error) {
	if r.oauthService == nil {
		return nil, ErrGrokRefreshLockUnavailable
	}
	res, err := r.oauthService.RefreshAccount(ctx, account.ID, GrokRefreshBackground)
	if err != nil {
		return nil, err
	}
	if res.Account != nil {
		return res.Account.Credentials, nil
	}
	return nil, nil
}
