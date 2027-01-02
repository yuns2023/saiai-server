package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const (
	// AntigravityOAuthSessionTTL is the lifetime of a one-time OAuth session in Redis.
	AntigravityOAuthSessionTTL = 15 * time.Minute

	// AntigravityOAuthFlowTimeout bounds the full 4-step OAuth onboarding / reauth flow.
	AntigravityOAuthFlowTimeout = 30 * time.Second

	// AntigravityRefreshLockTTL is the distributed lock TTL shared by refresh and reauth.
	AntigravityRefreshLockTTL = 45 * time.Second

	// AntigravityRefreshLockBudget caps the full locked critical section
	// (reread + upstream + DB commit) safely below AntigravityRefreshLockTTL (S5).
	AntigravityRefreshLockBudget = 40 * time.Second

	// AntigravityMinRefreshGap prevents thrashing on abnormally short token lifetimes.
	AntigravityMinRefreshGap = 60 * time.Second

	// AntigravityMaxRefreshWindow caps the proactive refresh window.
	AntigravityMaxRefreshWindow = 10 * time.Minute

	// AntigravityTempUnschedReasonPrefix marks temp_unsched set by Antigravity
	// background refresh retries so recovery clears only its own marker (R2).
	AntigravityTempUnschedReasonPrefix = "antigravity_token_refresh_failed:"

	// AntigravityTOSViolationReasonPrefix marks temp_unsched set by Antigravity
	// gateway TOS_VIOLATION responses so it never overwrites admin or G2 refresh reasons.
	AntigravityTOSViolationReasonPrefix = "antigravity_gateway_tos:"

	// AntigravityRevokedErrorPrefix marks status=error set by permanent OAuth
	// revocation so re-authorization restores only its own marker (R2).
	AntigravityRevokedErrorPrefix = "antigravity_oauth_revoked:"

	antigravityMissingSecretWarnInterval = time.Hour
)

// Fixed warning codes returned by onboarding / reauth flows (never raw bodies).
const (
	AntigravityWarningUserInfoUnavailable       = "userinfo_unavailable"
	AntigravityWarningLoadCodeAssistUnavailable = "load_code_assist_unavailable"
)

// Structured PR-G2 domain/application errors.
var (
	ErrAntigravityOAuthNotConfigured = infraerrors.ServiceUnavailable(
		"ANTIGRAVITY_OAUTH_NOT_CONFIGURED",
		"antigravity oauth client_secret is not configured",
	)
	ErrAntigravityOAuthSessionStoreUnavailable = infraerrors.ServiceUnavailable(
		"ANTIGRAVITY_OAUTH_SESSION_STORE_UNAVAILABLE",
		"antigravity oauth session store is unavailable",
	)
	ErrAntigravityOAuthSessionInvalid = infraerrors.BadRequest(
		"ANTIGRAVITY_OAUTH_SESSION_INVALID",
		"invalid or expired antigravity oauth session",
	)
	ErrAntigravityOAuthStateMismatch = infraerrors.BadRequest(
		"ANTIGRAVITY_OAUTH_STATE_MISMATCH",
		"antigravity oauth state mismatch",
	)
	ErrAntigravityAccountNotManageable = infraerrors.BadRequest(
		"ANTIGRAVITY_ACCOUNT_NOT_MANAGEABLE",
		"antigravity account is not manageable",
	)
	ErrAntigravityCredentialsManagedByOAuth = infraerrors.BadRequest(
		"ANTIGRAVITY_CREDENTIALS_MANAGED_BY_OAUTH",
		"antigravity account credentials are managed exclusively by OAuth",
	)
	ErrAntigravityTypeImmutable = infraerrors.BadRequest(
		"ANTIGRAVITY_ACCOUNT_TYPE_IMMUTABLE",
		"antigravity account type must remain oauth",
	)
	ErrAntigravityGroupInvalid = infraerrors.BadRequest(
		"ANTIGRAVITY_GROUP_INVALID",
		"antigravity account can only be bound to non-market, non-hosted antigravity groups",
	)
	ErrAntigravityReauthIdentityMismatch = infraerrors.Conflict(
		"ANTIGRAVITY_REAUTH_IDENTITY_MISMATCH",
		"re-authorized Google account does not match the existing account identity",
	)
	ErrAntigravityUserInfoUnavailable = infraerrors.New(
		502,
		"ANTIGRAVITY_USERINFO_UNAVAILABLE",
		"failed to verify Google account identity",
	)
	ErrAntigravityAccountPersistFailed = infraerrors.InternalServer(
		"ANTIGRAVITY_ACCOUNT_PERSIST_FAILED",
		"failed to persist antigravity account",
	)
	ErrAntigravityRefreshLockUnavailable = infraerrors.ServiceUnavailable(
		"ANTIGRAVITY_REFRESH_LOCK_UNAVAILABLE",
		"antigravity refresh lock is unavailable",
	)
	ErrAntigravityRefreshInProgress = infraerrors.Conflict(
		"ANTIGRAVITY_REFRESH_IN_PROGRESS",
		"antigravity account refresh is already in progress",
	)
	ErrAntigravityPersistFailed = infraerrors.InternalServer(
		"ANTIGRAVITY_ACCOUNT_PERSIST_FAILED",
		"failed to persist refreshed antigravity credentials",
	)
	ErrAntigravityDBReadFailed = infraerrors.InternalServer(
		"ANTIGRAVITY_DB_READ_FAILED",
		"failed to read antigravity account",
	)
	ErrAntigravityPassiveUsageUnsupported = infraerrors.BadRequest(
		"ANTIGRAVITY_PASSIVE_USAGE_UNSUPPORTED",
		"passive usage is not supported for antigravity accounts",
	)
	ErrAntigravityVersionConflict = errors.New("antigravity credential version conflict")
)

type antigravityOAuthCreateCtxKey struct{}

// WithAntigravityOAuthCreate marks ctx as coming from AntigravityOAuthService
// account creation so the repository platform guard permits inserting a marked
// agy_v2 oauth row.
func WithAntigravityOAuthCreate(ctx context.Context) context.Context {
	return context.WithValue(ctx, antigravityOAuthCreateCtxKey{}, true)
}

// IsAntigravityOAuthCreateContext reports whether ctx authorizes inserting a
// marked Antigravity OAuth account.
func IsAntigravityOAuthCreateContext(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, ok := ctx.Value(antigravityOAuthCreateCtxKey{}).(bool)
	return ok && v
}

// AccountGroupCreator is an optional AccountRepository capability for creating
// an account and binding its initial groups inside a single database transaction.
type AccountGroupCreator interface {
	CreateWithGroups(ctx context.Context, account *Account, groupIDs []int64) error
}

// AntigravityOAuthSession stores one-time OAuth PKCE/state data in Redis.
type AntigravityOAuthSession struct {
	State        string    `json:"state"`
	CodeVerifier string    `json:"code_verifier"`
	ProxyID      *int64    `json:"proxy_id,omitempty"`
	ProxyURL     string    `json:"proxy_url,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}

// AntigravityOAuthConsumeResult describes the atomic outcome of consuming a session.
type AntigravityOAuthConsumeResult string

const (
	AntigravityConsumeOK            AntigravityOAuthConsumeResult = "ok"
	AntigravityConsumeNotFound      AntigravityOAuthConsumeResult = "not_found"
	AntigravityConsumeStateMismatch AntigravityOAuthConsumeResult = "state_mismatch"
)

// AntigravityOAuthSessionStore persists one-time OAuth sessions in shared Redis.
type AntigravityOAuthSessionStore interface {
	Save(ctx context.Context, sessionID string, session *AntigravityOAuthSession, ttl time.Duration) error
	ConsumeMatchingState(ctx context.Context, sessionID, state string) (*AntigravityOAuthSession, AntigravityOAuthConsumeResult, error)
}

// AntigravityUsageCacheInvalidator clears cached quota data after re-authorization.
type AntigravityUsageCacheInvalidator interface {
	InvalidateAntigravityUsageCache(accountID int64)
}

// AntigravityRefreshSource identifies what triggered a token refresh.
type AntigravityRefreshSource string

const (
	AntigravityRefreshBackground AntigravityRefreshSource = "background"
	AntigravityRefreshManual     AntigravityRefreshSource = "manual"
)

// AntigravityRefreshOutcome classifies a RefreshAccount outcome.
type AntigravityRefreshOutcome string

const (
	AntigravityRefreshOutcomeRefreshed        AntigravityRefreshOutcome = "refreshed"
	AntigravityRefreshOutcomeAlreadyRefreshed AntigravityRefreshOutcome = "already_refreshed"
	AntigravityRefreshOutcomeLockHeld         AntigravityRefreshOutcome = "lock_held"
)

// AntigravityRefreshResult is returned by AntigravityOAuthService.RefreshAccount.
type AntigravityRefreshResult struct {
	Outcome         AntigravityRefreshOutcome
	Account         *Account
	RecoveryBasis   *Account
	TokenExpiresAt  *time.Time
	ObservedVersion int64
}

// AntigravityRefreshError wraps a RefreshAccount error with the _token_version
// that was read under the lock before calling upstream (B1).
type AntigravityRefreshError struct {
	Err             error
	ObservedVersion int64
}

func (e *AntigravityRefreshError) Error() string {
	if e == nil || e.Err == nil {
		return "<nil>"
	}
	return e.Err.Error()
}

func (e *AntigravityRefreshError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// AntigravityOAuthAuthURLResult is returned by GenerateAuthURL.
type AntigravityOAuthAuthURLResult struct {
	AuthURL   string    `json:"auth_url"`
	SessionID string    `json:"session_id"`
	ExpiresAt time.Time `json:"expires_at"`
}

// AntigravityCreateFromOAuthInput captures inputs for CreateAccountFromOAuth.
type AntigravityCreateFromOAuthInput struct {
	SessionID   string
	Code        string
	State       string
	ProxyID     *int64
	Name        string
	Notes       *string
	Concurrency int
	Priority    int
	GroupIDs    []int64
}

// AntigravityReauthInput captures inputs for ReauthAccount.
type AntigravityReauthInput struct {
	SessionID string
	Code      string
	State     string
	ProxyID   *int64
}

// AntigravityAccountSummary is the safe admin DTO for Antigravity OAuth
// responses (R3): it never carries credentials or raw extra maps.
type AntigravityAccountSummary struct {
	ID          int64     `json:"id"`
	Name        string    `json:"name"`
	Notes       *string   `json:"notes,omitempty"`
	Platform    string    `json:"platform"`
	Type        string    `json:"type"`
	Status      string    `json:"status"`
	Schedulable bool      `json:"schedulable"`
	ProxyID     *int64    `json:"proxy_id,omitempty"`
	Concurrency int       `json:"concurrency"`
	Priority    int       `json:"priority"`
	GroupIDs    []int64   `json:"group_ids"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// BuildAntigravityAccountSummary builds a safe summary DTO from an Account.
func BuildAntigravityAccountSummary(account *Account) *AntigravityAccountSummary {
	if account == nil {
		return nil
	}
	groupIDs := make([]int64, 0, len(account.GroupIDs))
	if len(account.GroupIDs) > 0 {
		groupIDs = append(groupIDs, account.GroupIDs...)
	}
	return &AntigravityAccountSummary{
		ID:          account.ID,
		Name:        account.Name,
		Notes:       account.Notes,
		Platform:    account.Platform,
		Type:        account.Type,
		Status:      account.Status,
		Schedulable: account.Schedulable,
		ProxyID:     account.ProxyID,
		Concurrency: account.Concurrency,
		Priority:    account.Priority,
		GroupIDs:    groupIDs,
		CreatedAt:   account.CreatedAt,
		UpdatedAt:   account.UpdatedAt,
	}
}

// AntigravityOAuthAccountResult is returned by CreateAccountFromOAuth and ReauthAccount.
type AntigravityOAuthAccountResult struct {
	Account        *AntigravityAccountSummary `json:"account"`
	TokenExpiresAt *time.Time                 `json:"token_expires_at,omitempty"`
	ProjectID      string                     `json:"project_id,omitempty"`
	TierID         string                     `json:"tier_id,omitempty"`
	TierName       string                     `json:"tier_name,omitempty"`
	Email          string                     `json:"email,omitempty"`
	Warnings       []string                   `json:"warnings,omitempty"`
}

// AntigravityOAuthClient defines the upstream calls used by AntigravityOAuthService.
type AntigravityOAuthClient interface {
	ClientID() string
	IsConfigured() bool
	ExchangeCode(ctx context.Context, code, codeVerifier, proxyURL string) (*antigravity.TokenResponse, error)
	RefreshToken(ctx context.Context, refreshToken, proxyURL string) (*antigravity.TokenResponse, error)
	FetchUserInfo(ctx context.Context, accessToken, proxyURL string) (*antigravity.UserInfo, error)
	LoadCodeAssist(ctx context.Context, accessToken, proxyURL string) (*antigravity.LoadCodeAssistResponse, error)
	RetrieveUserQuotaSummary(ctx context.Context, accessToken, projectID, proxyURL string) (*antigravity.QuotaSummaryResponse, error)
}

// AntigravityOAuthService owns the entire Antigravity OAuth credential lifecycle.
type AntigravityOAuthService struct {
	accountRepo       AccountRepository
	groupRepo         GroupRepository
	proxyRepo         ProxyRepository
	sessionStore      AntigravityOAuthSessionStore
	tokenCache        OAuthTokenCache
	cacheInvalidator  TokenCacheInvalidator
	tempUnschedCache  TempUnschedCache
	usageInvalidator  AntigravityUsageCacheInvalidator
	client            AntigravityOAuthClient
	refreshWindowFunc func() time.Duration

	lastMissingSecretWarnUnix atomic.Int64
	nowFunc                   func() time.Time
}

// NewAntigravityOAuthService constructs AntigravityOAuthService using config.
func NewAntigravityOAuthService(
	accountRepo AccountRepository,
	groupRepo GroupRepository,
	proxyRepo ProxyRepository,
	sessionStore AntigravityOAuthSessionStore,
	tokenCache OAuthTokenCache,
	cacheInvalidator TokenCacheInvalidator,
	tempUnschedCache TempUnschedCache,
	cfg *config.Config,
) *AntigravityOAuthService {
	var oauthCfg antigravity.ClientConfig
	var refreshHours float64
	if cfg != nil {
		oauthCfg.ClientID = cfg.AntigravityOAuth.ClientID
		oauthCfg.ClientSecret = cfg.AntigravityOAuth.ClientSecret
		oauthCfg.UserAgent = cfg.AntigravityOAuth.UserAgent
		refreshHours = cfg.TokenRefresh.RefreshBeforeExpiryHours
	}
	client := antigravity.NewClient(oauthCfg)
	return &AntigravityOAuthService{
		accountRepo:      accountRepo,
		groupRepo:        groupRepo,
		proxyRepo:        proxyRepo,
		sessionStore:     sessionStore,
		tokenCache:       tokenCache,
		cacheInvalidator: cacheInvalidator,
		tempUnschedCache: tempUnschedCache,
		client:           client,
		refreshWindowFunc: func() time.Duration {
			if refreshHours <= 0 {
				return AntigravityMaxRefreshWindow
			}
			return time.Duration(refreshHours * float64(time.Hour))
		},
		nowFunc: func() time.Time { return time.Now().UTC() },
	}
}

// SetUsageCacheInvalidator wires quota cache invalidation on re-authorization.
func (s *AntigravityOAuthService) SetUsageCacheInvalidator(inv AntigravityUsageCacheInvalidator) {
	if s != nil {
		s.usageInvalidator = inv
	}
}

// SetClientForTest overrides the upstream client in unit tests.
func (s *AntigravityOAuthService) SetClientForTest(client AntigravityOAuthClient) {
	if s != nil {
		s.client = client
	}
}

func (s *AntigravityOAuthService) now() time.Time {
	if s != nil && s.nowFunc != nil {
		return s.nowFunc()
	}
	return time.Now().UTC()
}

func (s *AntigravityOAuthService) refreshWindow() time.Duration {
	if s != nil && s.refreshWindowFunc != nil {
		return s.refreshWindowFunc()
	}
	return AntigravityMaxRefreshWindow
}

// WarnMissingClientSecret emits at most one WARN per hour per process when
// client_secret is absent and an eligible account needs refreshing.
func (s *AntigravityOAuthService) WarnMissingClientSecret(accountID int64) {
	nowUnix := s.now().Unix()
	last := s.lastMissingSecretWarnUnix.Load()
	if last > 0 && nowUnix-last < int64(antigravityMissingSecretWarnInterval.Seconds()) {
		return
	}
	if s.lastMissingSecretWarnUnix.CompareAndSwap(last, nowUnix) {
		slog.Warn("antigravity_oauth.client_secret_missing", "account_id", accountID)
	}
}

func (s *AntigravityOAuthService) ensurePlatformEnabled() error {
	if !domain.AntigravityPlatformEnabled() {
		return ErrPlatformRetired
	}
	return nil
}

func (s *AntigravityOAuthService) ensureConfigured() error {
	if s == nil || s.client == nil || !s.client.IsConfigured() {
		return ErrAntigravityOAuthNotConfigured
	}
	return nil
}

func (s *AntigravityOAuthService) resolveProxyURL(ctx context.Context, proxyID *int64) (string, error) {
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

func (s *AntigravityOAuthService) resolveAccountProxyURL(ctx context.Context, account *Account) (string, error) {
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

// GenerateAuthURL creates a PKCE S256 session in Redis and returns the Google
// authorization URL with the fixed redirect URI and authorize scope.
func (s *AntigravityOAuthService) GenerateAuthURL(ctx context.Context, proxyID *int64) (*AntigravityOAuthAuthURLResult, error) {
	if err := s.ensurePlatformEnabled(); err != nil {
		return nil, err
	}
	if err := s.ensureConfigured(); err != nil {
		return nil, err
	}
	if s.sessionStore == nil {
		return nil, ErrAntigravityOAuthSessionStoreUnavailable
	}
	proxyURL, err := s.resolveProxyURL(ctx, proxyID)
	if err != nil {
		return nil, err
	}
	state, err := antigravity.GenerateState()
	if err != nil {
		return nil, infraerrors.InternalServer("ANTIGRAVITY_OAUTH_STATE_GEN_FAILED", "failed to generate oauth state")
	}
	sessionID, err := antigravity.GenerateSessionID()
	if err != nil {
		return nil, infraerrors.InternalServer("ANTIGRAVITY_OAUTH_SESSION_GEN_FAILED", "failed to generate oauth session")
	}
	verifier, err := antigravity.GenerateCodeVerifier()
	if err != nil {
		return nil, infraerrors.InternalServer("ANTIGRAVITY_OAUTH_PKCE_GEN_FAILED", "failed to generate pkce verifier")
	}
	challenge := antigravity.GenerateCodeChallenge(verifier)
	now := s.now()
	session := &AntigravityOAuthSession{
		State:        state,
		CodeVerifier: verifier,
		ProxyID:      proxyID,
		ProxyURL:     proxyURL,
		CreatedAt:    now,
	}
	if err := s.sessionStore.Save(ctx, sessionID, session, AntigravityOAuthSessionTTL); err != nil {
		return nil, err
	}
	authURL := antigravity.BuildAuthorizationURL("", s.client.ClientID(), state, challenge)
	return &AntigravityOAuthAuthURLResult{
		AuthURL:   authURL,
		SessionID: sessionID,
		ExpiresAt: now.Add(AntigravityOAuthSessionTTL),
	}, nil
}

// CreateAccountFromOAuth completes the full 4-step OAuth onboarding flow and
// atomically inserts the marked agy_v2 oauth account with its validated groups.
func (s *AntigravityOAuthService) CreateAccountFromOAuth(ctx context.Context, input AntigravityCreateFromOAuthInput) (*AntigravityOAuthAccountResult, error) {
	// Pre-checks BEFORE consuming the one-time Redis session.
	if err := s.ensurePlatformEnabled(); err != nil {
		return nil, err
	}
	if err := s.ensureConfigured(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(input.SessionID) == "" || strings.TrimSpace(input.Code) == "" || strings.TrimSpace(input.State) == "" {
		return nil, ErrAntigravityOAuthSessionInvalid
	}
	proxyURLOverride, err := s.resolveProxyURL(ctx, input.ProxyID)
	if err != nil {
		return nil, err
	}
	groupIDs, err := dedupePositiveIDsStrict(input.GroupIDs)
	if err != nil {
		return nil, err
	}
	if err := validateAntigravityGroupIDs(ctx, s.groupRepo, groupIDs); err != nil {
		return nil, err
	}
	creator, ok := s.accountRepo.(AccountGroupCreator)
	if !ok {
		return nil, ErrAntigravityAccountPersistFailed
	}

	// Atomically verify state and consume session.
	session, err := s.consumeSession(ctx, input.SessionID, input.State)
	if err != nil {
		return nil, err
	}
	proxyID := session.ProxyID
	proxyURL := session.ProxyURL
	if input.ProxyID != nil {
		proxyID = input.ProxyID
		proxyURL = proxyURLOverride
	}

	flowCtx, cancel := context.WithTimeout(ctx, AntigravityOAuthFlowTimeout)
	defer cancel()

	// Step 1 + Step 2 (both mandatory).
	exResp, rfResp, err := s.exchangeAndRefresh(flowCtx, input.Code, session.CodeVerifier, proxyURL)
	if err != nil {
		return nil, err
	}

	now := s.now()
	refreshToken := strings.TrimSpace(rfResp.RefreshToken)
	if refreshToken == "" {
		refreshToken = strings.TrimSpace(exResp.RefreshToken)
	}
	expiresAt := now.Add(time.Duration(rfResp.ExpiresIn) * time.Second).UTC()
	creds := buildAntigravityCredentials(nil, rfResp.AccessToken, refreshToken, rfResp.Scope, rfResp.TokenType, s.client.ClientID(), rfResp.ExpiresIn, expiresAt, now)
	creds[antigravityAuthVersionCredentialKey] = creds["_token_version"]

	extra := make(map[string]any)
	var warnings []string

	// Step 3: FetchUserInfo (degradable on create).
	userInfo, uiErr := s.client.FetchUserInfo(flowCtx, rfResp.AccessToken, proxyURL)
	if uiErr != nil {
		slog.Warn("antigravity_oauth.create_userinfo_failed", "error", uiErr)
		warnings = append(warnings, AntigravityWarningUserInfoUnavailable)
	} else if userInfo != nil {
		if id := strings.TrimSpace(userInfo.ID); id != "" {
			extra[antigravity.ExtraKeyGoogleID] = id
		}
		if email := strings.TrimSpace(userInfo.Email); email != "" {
			extra[antigravity.ExtraKeyEmail] = email
		}
	}

	// Step 4: LoadCodeAssist (degradable on create).
	// When FetchUserInfo fails or omits Google ID, persist a stable client seed
	// so onboarding LoadCodeAssist and all post-save traffic share one OS/Arch.
	identitySeed, _ := extra[antigravity.ExtraKeyGoogleID].(string)
	identitySeed = strings.TrimSpace(identitySeed)
	if identitySeed == "" {
		identitySeed = "seed-" + randomShortHex()
		extra[antigravity.ExtraKeyClientSeed] = identitySeed
	}
	lcaCtx := withAntigravityIdentityUserAgent(flowCtx, identitySeed, 0)
	lca, lcaErr := s.client.LoadCodeAssist(lcaCtx, rfResp.AccessToken, proxyURL)
	if lcaErr != nil {
		slog.Warn("antigravity_oauth.create_load_code_assist_failed", "error", lcaErr)
		warnings = append(warnings, AntigravityWarningLoadCodeAssistUnavailable)
	} else {
		applyLoadCodeAssistExtra(extra, lca)
		if lca != nil && strings.TrimSpace(lca.CloudAICompanionProject) == "" {
			slog.Warn("antigravity_oauth.load_code_assist_no_project",
				"has_current_tier", lca.CurrentTier != nil,
				"has_paid_tier", lca.PaidTier != nil,
				"allowed_tiers_count", len(lca.AllowedTiers),
				"ineligible_tiers_count", len(lca.IneligibleTiers),
				"ineligible_reasons", collectSafeIneligibleReasons(lca.IneligibleTiers),
			)
		}
	}

	name := strings.TrimSpace(input.Name)
	if name == "" {
		if email, _ := extra[antigravity.ExtraKeyEmail].(string); email != "" {
			name = email
		} else {
			name = "antigravity-" + randomShortHex()
		}
	}
	concurrency := input.Concurrency
	if concurrency <= 0 {
		concurrency = 5
	}
	account := &Account{
		Name:        name,
		Notes:       normalizeAccountNotes(input.Notes),
		Platform:    PlatformAntigravity,
		Type:        AccountTypeOAuth,
		Credentials: creds,
		Extra:       extra,
		ProxyID:     proxyID,
		Concurrency: concurrency,
		Priority:    input.Priority,
		Status:      StatusActive,
		Schedulable: true,
		GroupIDs:    groupIDs,
	}

	createCtx := WithAntigravityOAuthCreate(ctx)
	if err := creator.CreateWithGroups(createCtx, account, groupIDs); err != nil {
		if errors.Is(err, ErrPlatformRetired) || errors.Is(err, ErrAntigravityGroupInvalid) || errors.Is(err, ErrAntigravityGroupSelfUseOnly) {
			return nil, err
		}
		slog.Error("antigravity_oauth.create_persist_failed", "error", err)
		return nil, ErrAntigravityAccountPersistFailed
	}

	return buildOAuthAccountResult(account, &expiresAt, warnings), nil
}

// ReauthAccount re-authorizes an existing manageable Antigravity OAuth account.
func (s *AntigravityOAuthService) ReauthAccount(ctx context.Context, accountID int64, input AntigravityReauthInput) (*AntigravityOAuthAccountResult, error) {
	// Pre-checks BEFORE consuming the one-time Redis session.
	if err := s.ensurePlatformEnabled(); err != nil {
		return nil, err
	}
	if err := s.ensureConfigured(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(input.SessionID) == "" || strings.TrimSpace(input.Code) == "" || strings.TrimSpace(input.State) == "" {
		return nil, ErrAntigravityOAuthSessionInvalid
	}
	proxyURLOverride, err := s.resolveProxyURL(ctx, input.ProxyID)
	if err != nil {
		return nil, err
	}

	// Acquire account-level distributed lock (fail-closed).
	lockRelease, err := s.acquireAccountLock(ctx, accountID)
	if err != nil {
		return nil, err
	}
	defer lockRelease()

	// Cap the entire locked critical section safely below the 45s Redis lock TTL (S5).
	lockCtx, lockCancel := context.WithTimeout(ctx, AntigravityRefreshLockBudget)
	defer lockCancel()

	existing, err := s.accountRepo.GetByID(lockCtx, accountID)
	if err != nil {
		return nil, err
	}
	if !IsAntigravityAccountManageable(existing.Platform, existing.Type, existing.Credentials) {
		return nil, ErrAntigravityAccountNotManageable
	}
	expectedVersion := existing.GetCredentialAsInt64("_token_version")
	expectedGoogleID := strings.TrimSpace(existing.GetExtraString(antigravity.ExtraKeyGoogleID))

	// Atomically verify state and consume session.
	session, err := s.consumeSession(lockCtx, input.SessionID, input.State)
	if err != nil {
		return nil, err
	}
	proxyURL := session.ProxyURL
	if input.ProxyID != nil {
		proxyURL = proxyURLOverride
	} else if proxyURL == "" {
		accProxy, pErr := s.resolveAccountProxyURL(lockCtx, existing)
		if pErr != nil && (errors.Is(pErr, context.Canceled) || errors.Is(pErr, context.DeadlineExceeded)) {
			return nil, pErr
		}
		if pErr == nil {
			proxyURL = accProxy
		}
	}

	flowCtx, cancel := context.WithTimeout(lockCtx, AntigravityOAuthFlowTimeout)
	defer cancel()

	// Step 1 + Step 2 (both mandatory).
	exResp, rfResp, err := s.exchangeAndRefresh(flowCtx, input.Code, session.CodeVerifier, proxyURL)
	if err != nil {
		return nil, err
	}

	var warnings []string
	var fetchedUserInfo *antigravity.UserInfo
	// Step 3: FetchUserInfo — strict identity check when account already has google_id.
	userInfo, uiErr := s.client.FetchUserInfo(flowCtx, rfResp.AccessToken, proxyURL)
	if uiErr != nil {
		if expectedGoogleID != "" {
			slog.Warn("antigravity_oauth.reauth_userinfo_failed", "account_id", accountID, "error", uiErr)
			return nil, ErrAntigravityUserInfoUnavailable
		}
		slog.Warn("antigravity_oauth.reauth_userinfo_failed", "account_id", accountID, "error", uiErr)
		warnings = append(warnings, AntigravityWarningUserInfoUnavailable)
	} else if userInfo != nil {
		gotGoogleID := strings.TrimSpace(userInfo.ID)
		if expectedGoogleID != "" && gotGoogleID != expectedGoogleID {
			return nil, ErrAntigravityReauthIdentityMismatch
		}
		fetchedUserInfo = userInfo
	} else if expectedGoogleID != "" {
		return nil, ErrAntigravityUserInfoUnavailable
	}

	// Step 4: LoadCodeAssist (degradable).
	reauthSeed := strings.TrimSpace(existing.GetExtraString(antigravity.ExtraKeyClientSeed))
	if reauthSeed == "" {
		reauthSeed = expectedGoogleID
	}
	if reauthSeed == "" && fetchedUserInfo != nil {
		reauthSeed = strings.TrimSpace(fetchedUserInfo.ID)
	}
	lcaCtx := withAntigravityIdentityUserAgent(flowCtx, reauthSeed, accountID)
	lca, lcaErr := s.client.LoadCodeAssist(lcaCtx, rfResp.AccessToken, proxyURL)
	if lcaErr != nil {
		slog.Warn("antigravity_oauth.reauth_load_code_assist_failed", "account_id", accountID, "error", lcaErr)
		warnings = append(warnings, AntigravityWarningLoadCodeAssistUnavailable)
	} else if lca != nil && strings.TrimSpace(lca.CloudAICompanionProject) == "" {
		slog.Warn("antigravity_oauth.load_code_assist_no_project",
			"has_current_tier", lca.CurrentTier != nil,
			"has_paid_tier", lca.PaidTier != nil,
			"allowed_tiers_count", len(lca.AllowedTiers),
			"ineligible_tiers_count", len(lca.IneligibleTiers),
			"ineligible_reasons", collectSafeIneligibleReasons(lca.IneligibleTiers),
		)
	}

	now := s.now()
	refreshToken := strings.TrimSpace(rfResp.RefreshToken)
	if refreshToken == "" {
		refreshToken = strings.TrimSpace(exResp.RefreshToken)
	}
	expiresAt := now.Add(time.Duration(rfResp.ExpiresIn) * time.Second).UTC()

	committed, err := s.accountRepo.UpdateLocked(lockCtx, accountID, func(locked *Account) error {
		if !IsAntigravityAccountManageable(locked.Platform, locked.Type, locked.Credentials) {
			return ErrAntigravityAccountNotManageable
		}
		if locked.GetCredentialAsInt64("_token_version") != expectedVersion {
			return ErrAntigravityVersionConflict
		}
		prevAuthVersion := locked.GetCredentialAsInt64(antigravityAuthVersionCredentialKey)
		locked.Credentials = buildAntigravityCredentials(
			locked.Credentials,
			rfResp.AccessToken,
			refreshToken,
			rfResp.Scope,
			rfResp.TokenType,
			s.client.ClientID(),
			rfResp.ExpiresIn,
			expiresAt,
			now,
		)
		nextAuthVersion := locked.GetCredentialAsInt64("_token_version")
		if nextAuthVersion <= prevAuthVersion {
			nextAuthVersion = prevAuthVersion + 1
		}
		locked.Credentials[antigravityAuthVersionCredentialKey] = nextAuthVersion
		extra := maps.Clone(locked.Extra)
		if extra == nil {
			extra = make(map[string]any)
		}
		if fetchedUserInfo != nil {
			if id := strings.TrimSpace(fetchedUserInfo.ID); id != "" {
				extra[antigravity.ExtraKeyGoogleID] = id
			}
			if email := strings.TrimSpace(fetchedUserInfo.Email); email != "" {
				extra[antigravity.ExtraKeyEmail] = email
			}
		}
		if lca != nil {
			applyLoadCodeAssistExtra(extra, lca)
		}
		// Drop cached passive quota snapshot belonging to the previous authorization.
		delete(extra, passiveUsageAntigravityQuotaKey)
		delete(extra, passiveUsageAntigravitySampledAtKey)
		delete(extra, passiveUsageAntigravityTokenVersionKey)
		delete(extra, passiveUsageAntigravityAuthVersionKey)
		locked.Extra = extra
		// R2: restore error status only when set by permanent OAuth revocation.
		if locked.Status == StatusError && strings.HasPrefix(locked.ErrorMessage, AntigravityRevokedErrorPrefix) {
			locked.Status = StatusActive
			locked.ErrorMessage = ""
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrAntigravityAccountNotManageable) {
			return nil, err
		}
		if errors.Is(err, ErrAntigravityVersionConflict) {
			return nil, ErrAntigravityRefreshInProgress
		}
		slog.Error("antigravity_oauth.reauth_persist_failed", "account_id", accountID, "error", err)
		return nil, ErrAntigravityPersistFailed
	}

	s.invalidateTokenCache(ctx, committed)
	if s.usageInvalidator != nil {
		s.usageInvalidator.InvalidateAntigravityUsageCache(accountID)
	}

	return buildOAuthAccountResult(committed, &expiresAt, warnings), nil
}

// RefreshAccount performs a coordinated token refresh under the shared Redis
// account lock and DB row-lock version check.
func (s *AntigravityOAuthService) RefreshAccount(ctx context.Context, accountID int64, source AntigravityRefreshSource) (*AntigravityRefreshResult, error) {
	// Step 1: Switch + secret checks.
	if source == AntigravityRefreshBackground {
		if !domain.AntigravitySchedulingEnabled() {
			return nil, ErrPlatformRetired
		}
	} else {
		if err := s.ensurePlatformEnabled(); err != nil {
			return nil, err
		}
	}
	if err := s.ensureConfigured(); err != nil {
		if source == AntigravityRefreshBackground {
			s.WarnMissingClientSecret(accountID)
		}
		return nil, err
	}

	// Step 2: Fail-closed Redis lock (45s TTL).
	if s.tokenCache == nil {
		return nil, ErrAntigravityRefreshLockUnavailable
	}
	cacheKey := antigravityAccountLockKey(accountID)
	lockToken, acquired, lockErr := s.tokenCache.AcquireRefreshLock(ctx, cacheKey, AntigravityRefreshLockTTL)
	if lockErr != nil {
		return nil, ErrAntigravityRefreshLockUnavailable.WithCause(lockErr)
	}
	if !acquired {
		return &AntigravityRefreshResult{Outcome: AntigravityRefreshOutcomeLockHeld}, nil
	}
	defer releaseRefreshLockDetached(ctx, s.tokenCache, cacheKey, lockToken)

	// Cap the entire locked critical section safely below the 45s lock TTL (S5).
	lockCtx, lockCancel := context.WithTimeout(ctx, AntigravityRefreshLockBudget)
	defer lockCancel()

	// Step 3: Re-read fresh account under the lock; abort on any DB error (S4).
	freshAccount, err := s.accountRepo.GetByID(lockCtx, accountID)
	if err != nil {
		return nil, ErrAntigravityDBReadFailed.WithCause(err)
	}
	if freshAccount == nil {
		return nil, ErrAccountNotFound
	}

	// Step 4: Re-check eligibility according to source.
	if source == AntigravityRefreshBackground {
		if freshAccount.Type != AccountTypeOAuth || !IsAntigravityAccountUsable(freshAccount.Platform, freshAccount.Credentials) {
			return nil, ErrAntigravityAccountNotManageable
		}
	} else {
		if !IsAntigravityAccountManageable(freshAccount.Platform, freshAccount.Type, freshAccount.Credentials) {
			return nil, ErrAntigravityAccountNotManageable
		}
	}

	// Step 5: Re-check NeedsRefresh for background refreshes.
	if source == AntigravityRefreshBackground {
		refresher := NewAntigravityTokenRefresher(s)
		if !refresher.NeedsRefresh(freshAccount, s.refreshWindow()) {
			return &AntigravityRefreshResult{
				Outcome: AntigravityRefreshOutcomeAlreadyRefreshed,
				Account: freshAccount,
			}, nil
		}
	}

	// Step 6: Record version and recovery basis, then call upstream.
	expectedVersion := freshAccount.GetCredentialAsInt64("_token_version")
	startedWith := *freshAccount
	refreshToken := strings.TrimSpace(freshAccount.GetCredential("refresh_token"))
	if refreshToken == "" {
		revErr := &antigravity.OAuthError{
			Kind:        antigravity.ErrKindAccountAuthRevoked,
			SafeMessage: "missing refresh_token",
		}
		if source == AntigravityRefreshBackground {
			s.markRevokedIfVersion(lockCtx, accountID, expectedVersion, revErr.SafeMessage)
		}
		return nil, &AntigravityRefreshError{Err: revErr, ObservedVersion: expectedVersion}
	}
	proxyURL, err := s.resolveAccountProxyURL(lockCtx, freshAccount)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, &AntigravityRefreshError{Err: err, ObservedVersion: expectedVersion}
		}
		return nil, &AntigravityRefreshError{
			Err: &antigravity.OAuthError{
				Kind:        antigravity.ErrKindTransient,
				SafeMessage: "account proxy unavailable",
			},
			ObservedVersion: expectedVersion,
		}
	}

	rfResp, err := s.client.RefreshToken(lockCtx, refreshToken, proxyURL)
	if err != nil {
		if source == AntigravityRefreshBackground {
			if oauthErr, ok := antigravity.AsOAuthError(err); ok && oauthErr.Kind == antigravity.ErrKindAccountAuthRevoked {
				s.markRevokedIfVersion(lockCtx, accountID, expectedVersion, oauthErr.SafeMessage)
			}
		}
		return nil, &AntigravityRefreshError{Err: err, ObservedVersion: expectedVersion}
	}

	now := s.now()
	nextRefreshToken := strings.TrimSpace(rfResp.RefreshToken)
	if nextRefreshToken == "" {
		nextRefreshToken = refreshToken
	}
	expiresAt := now.Add(time.Duration(rfResp.ExpiresIn) * time.Second).UTC()

	// Step 7: Commit under DB row lock with monotonic _token_version check AND
	// inline R2 temp_unsched recovery against the locked latest row (B2).
	clearedTempUnsched := false
	committed, err := s.accountRepo.UpdateLocked(lockCtx, accountID, func(locked *Account) error {
		if source == AntigravityRefreshBackground {
			if locked.Type != AccountTypeOAuth || !IsAntigravityAccountUsable(locked.Platform, locked.Credentials) {
				return ErrAntigravityAccountNotManageable
			}
		} else {
			if !IsAntigravityAccountManageable(locked.Platform, locked.Type, locked.Credentials) {
				return ErrAntigravityAccountNotManageable
			}
		}
		if locked.GetCredentialAsInt64("_token_version") != expectedVersion {
			return ErrAntigravityVersionConflict
		}
		locked.Credentials = buildAntigravityCredentials(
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
		if locked.TempUnschedulableUntil != nil &&
			now.Before(*locked.TempUnschedulableUntil) &&
			strings.HasPrefix(locked.TempUnschedulableReason, AntigravityTempUnschedReasonPrefix) {
			locked.TempUnschedulableUntil = nil
			locked.TempUnschedulableReason = ""
			clearedTempUnsched = true
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrAntigravityAccountNotManageable) {
			return nil, err
		}
		if errors.Is(err, ErrAntigravityVersionConflict) {
			return nil, ErrAntigravityRefreshInProgress
		}
		slog.Error("antigravity_oauth.refresh_persist_failed", "account_id", accountID, "error", err)
		return nil, ErrAntigravityPersistFailed
	}

	// Step 8: Post-commit Redis cleanup only when DB commit actually cleared our marker (B2).
	if clearedTempUnsched && s.tempUnschedCache != nil {
		if clearErr := s.tempUnschedCache.DeleteTempUnsched(lockCtx, committed.ID); clearErr != nil {
			slog.Warn("antigravity_oauth.clear_temp_unsched_cache_failed", "account_id", committed.ID, "error", clearErr)
		}
	}
	s.invalidateTokenCache(lockCtx, committed)

	return &AntigravityRefreshResult{
		Outcome:         AntigravityRefreshOutcomeRefreshed,
		Account:         committed,
		RecoveryBasis:   &startedWith,
		TokenExpiresAt:  &expiresAt,
		ObservedVersion: committed.GetCredentialAsInt64("_token_version"),
	}, nil
}

// markRevokedIfVersion marks an account as revoked ONLY if its locked row
// still matches expectedVersion, remains manageable, and is either active or
// already marked with the OAuth revocation error prefix (B1).
func (s *AntigravityOAuthService) markRevokedIfVersion(ctx context.Context, accountID, expectedVersion int64, safeMsg string) {
	_, err := s.accountRepo.UpdateLocked(ctx, accountID, func(locked *Account) error {
		if !IsAntigravityAccountManageable(locked.Platform, locked.Type, locked.Credentials) {
			return ErrAntigravityVersionConflict
		}
		if locked.GetCredentialAsInt64("_token_version") != expectedVersion {
			return ErrAntigravityVersionConflict
		}
		alreadyRevoked := locked.Status == StatusError && strings.HasPrefix(locked.ErrorMessage, AntigravityRevokedErrorPrefix)
		if locked.Status != StatusActive && !alreadyRevoked {
			return ErrAntigravityVersionConflict
		}
		locked.Status = StatusError
		locked.ErrorMessage = AntigravityRevokedErrorPrefix + safeMsg
		return nil
	})
	if err != nil && !errors.Is(err, ErrAntigravityVersionConflict) {
		slog.Error("antigravity_oauth.mark_revoked_failed", "account_id", accountID, "error", err)
	}
}

// MarkTempUnschedulableIfVersion sets temp_unschedulable ONLY if the locked row
// still matches expectedVersion, remains manageable and active, and does not
// have an active non-OAuth temp_unschedulable reason (B1/B2).
func (s *AntigravityOAuthService) MarkTempUnschedulableIfVersion(ctx context.Context, accountID, expectedVersion int64, until time.Time, reason string) error {
	now := s.now()
	_, err := s.accountRepo.UpdateLocked(ctx, accountID, func(locked *Account) error {
		if !IsAntigravityAccountManageable(locked.Platform, locked.Type, locked.Credentials) {
			return ErrAntigravityVersionConflict
		}
		if locked.GetCredentialAsInt64("_token_version") != expectedVersion {
			return ErrAntigravityVersionConflict
		}
		if locked.Status != StatusActive {
			return ErrAntigravityVersionConflict
		}
		if locked.TempUnschedulableUntil != nil &&
			now.Before(*locked.TempUnschedulableUntil) &&
			!strings.HasPrefix(locked.TempUnschedulableReason, AntigravityTempUnschedReasonPrefix) {
			return ErrAntigravityVersionConflict
		}
		if locked.TempUnschedulableUntil != nil && !locked.TempUnschedulableUntil.Before(until) {
			return nil
		}
		t := until
		locked.TempUnschedulableUntil = &t
		locked.TempUnschedulableReason = reason
		return nil
	})
	if errors.Is(err, ErrAntigravityVersionConflict) {
		return nil
	}
	return err
}

// RefreshForGateway performs a version-guarded token refresh on behalf of the
// Antigravity gateway (on-demand pre-refresh or single 401 forced refresh).
// It reuses the shared 45s Redis lock and 40s lock budget. When failedTokenVersion
// is behind the current DB _token_version, it returns AlreadyRefreshed without
// calling upstream. When force is true, it bypasses the 60s min-refresh gap and
// proactive window to refresh once.
func (s *AntigravityOAuthService) RefreshForGateway(
	ctx context.Context,
	accountID int64,
	failedTokenVersion int64,
	force bool,
) (*AntigravityRefreshResult, error) {
	if !domain.AntigravityGatewayEnabled() {
		return nil, ErrPlatformRetired
	}
	if err := s.ensureConfigured(); err != nil {
		s.WarnMissingClientSecret(accountID)
		return nil, err
	}
	if s.tokenCache == nil {
		return nil, ErrAntigravityRefreshLockUnavailable
	}
	cacheKey := antigravityAccountLockKey(accountID)
	lockToken, acquired, lockErr := s.tokenCache.AcquireRefreshLock(ctx, cacheKey, AntigravityRefreshLockTTL)
	if lockErr != nil {
		return nil, ErrAntigravityRefreshLockUnavailable.WithCause(lockErr)
	}
	if !acquired {
		return &AntigravityRefreshResult{Outcome: AntigravityRefreshOutcomeLockHeld}, nil
	}
	defer releaseRefreshLockDetached(ctx, s.tokenCache, cacheKey, lockToken)

	lockCtx, lockCancel := context.WithTimeout(ctx, AntigravityRefreshLockBudget)
	defer lockCancel()

	freshAccount, err := s.accountRepo.GetByID(lockCtx, accountID)
	if err != nil {
		return nil, ErrAntigravityDBReadFailed.WithCause(err)
	}
	if freshAccount == nil {
		return nil, ErrAccountNotFound
	}
	if freshAccount.Type != AccountTypeOAuth ||
		!IsAntigravityAccountUsable(freshAccount.Platform, freshAccount.Credentials) ||
		freshAccount.Status != StatusActive {
		return nil, ErrAntigravityAccountNotManageable
	}

	currentVersion := freshAccount.GetCredentialAsInt64("_token_version")
	if failedTokenVersion > 0 && currentVersion > failedTokenVersion {
		return &AntigravityRefreshResult{
			Outcome:         AntigravityRefreshOutcomeAlreadyRefreshed,
			Account:         freshAccount,
			ObservedVersion: currentVersion,
		}, nil
	}

	accessToken := strings.TrimSpace(freshAccount.GetCredential("access_token"))
	if !force && accessToken != "" {
		refresher := NewAntigravityTokenRefresher(s)
		if !refresher.NeedsRefresh(freshAccount, s.refreshWindow()) {
			return &AntigravityRefreshResult{
				Outcome:         AntigravityRefreshOutcomeAlreadyRefreshed,
				Account:         freshAccount,
				ObservedVersion: currentVersion,
			}, nil
		}
	}

	startedWith := *freshAccount
	refreshToken := strings.TrimSpace(freshAccount.GetCredential("refresh_token"))
	if refreshToken == "" {
		revErr := &antigravity.OAuthError{
			Kind:        antigravity.ErrKindAccountAuthRevoked,
			SafeMessage: "missing refresh_token",
		}
		s.markRevokedIfVersion(lockCtx, accountID, currentVersion, revErr.SafeMessage)
		return nil, &AntigravityRefreshError{Err: revErr, ObservedVersion: currentVersion}
	}

	proxyURL, err := s.resolveStrictAccountProxyURL(lockCtx, freshAccount)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, &AntigravityRefreshError{Err: err, ObservedVersion: currentVersion}
		}
		return nil, &AntigravityRefreshError{
			Err: &antigravity.OAuthError{
				Kind:        antigravity.ErrKindTransient,
				SafeMessage: "account proxy unavailable",
			},
			ObservedVersion: currentVersion,
		}
	}

	rfResp, err := s.client.RefreshToken(lockCtx, refreshToken, proxyURL)
	if err != nil {
		if oauthErr, ok := antigravity.AsOAuthError(err); ok && oauthErr.Kind == antigravity.ErrKindAccountAuthRevoked {
			s.markRevokedIfVersion(lockCtx, accountID, currentVersion, oauthErr.SafeMessage)
		}
		return nil, &AntigravityRefreshError{Err: err, ObservedVersion: currentVersion}
	}

	now := s.now()
	nextRefreshToken := strings.TrimSpace(rfResp.RefreshToken)
	if nextRefreshToken == "" {
		nextRefreshToken = refreshToken
	}
	expiresAt := now.Add(time.Duration(rfResp.ExpiresIn) * time.Second).UTC()

	clearedTempUnsched := false
	committed, err := s.accountRepo.UpdateLocked(lockCtx, accountID, func(locked *Account) error {
		if locked.Type != AccountTypeOAuth ||
			!IsAntigravityAccountUsable(locked.Platform, locked.Credentials) ||
			locked.Status != StatusActive {
			return ErrAntigravityAccountNotManageable
		}
		if locked.GetCredentialAsInt64("_token_version") != currentVersion {
			return ErrAntigravityVersionConflict
		}
		locked.Credentials = buildAntigravityCredentials(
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
		if locked.TempUnschedulableUntil != nil &&
			now.Before(*locked.TempUnschedulableUntil) &&
			strings.HasPrefix(locked.TempUnschedulableReason, AntigravityTempUnschedReasonPrefix) {
			locked.TempUnschedulableUntil = nil
			locked.TempUnschedulableReason = ""
			clearedTempUnsched = true
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrAntigravityAccountNotManageable) {
			return nil, err
		}
		if errors.Is(err, ErrAntigravityVersionConflict) {
			return nil, ErrAntigravityRefreshInProgress
		}
		slog.Error("antigravity_oauth.gateway_refresh_persist_failed", "account_id", accountID, "error", err)
		return nil, ErrAntigravityPersistFailed
	}

	if clearedTempUnsched && s.tempUnschedCache != nil {
		if clearErr := s.tempUnschedCache.DeleteTempUnsched(lockCtx, committed.ID); clearErr != nil {
			slog.Warn("antigravity_oauth.clear_temp_unsched_cache_failed", "account_id", committed.ID, "error", clearErr)
		}
	}
	s.invalidateTokenCache(lockCtx, committed)

	return &AntigravityRefreshResult{
		Outcome:         AntigravityRefreshOutcomeRefreshed,
		Account:         committed,
		RecoveryBasis:   &startedWith,
		TokenExpiresAt:  &expiresAt,
		ObservedVersion: committed.GetCredentialAsInt64("_token_version"),
	}, nil
}

// resolveStrictAccountProxyURL resolves an account's proxy URL fail-closed:
// when ProxyID is set, the proxy must exist, be active, and have a non-empty host.
func (s *AntigravityOAuthService) resolveStrictAccountProxyURL(ctx context.Context, account *Account) (string, error) {
	if account == nil || account.ProxyID == nil || *account.ProxyID <= 0 {
		return "", nil
	}
	if s.proxyRepo == nil {
		return "", infraerrors.BadRequest("INVALID_PROXY", "proxy repository not configured")
	}
	p, err := s.proxyRepo.GetByID(ctx, *account.ProxyID)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return "", err
		}
		return "", infraerrors.BadRequest("INVALID_PROXY", "proxy not found")
	}
	if p == nil || !p.IsActive() || strings.TrimSpace(p.Host) == "" {
		return "", infraerrors.BadRequest("INVALID_PROXY", "proxy unavailable")
	}
	proxyURL := strings.TrimSpace(p.URL())
	if proxyURL == "" {
		return "", infraerrors.BadRequest("INVALID_PROXY", "proxy url empty")
	}
	return proxyURL, nil
}

// errAntigravityNoOp aborts UpdateLocked without persisting a redundant DB
// write / outbox event when the locked row already satisfies the desired cooldown.
var errAntigravityNoOp = errors.New("antigravity noop update")

// MarkRateLimitedIfVersion extends RateLimitResetAt under a DB row lock ONLY
// when the account remains manageable, active, and at expectedVersion. It never
// shortens an existing cooldown and avoids writing when no extension is needed.
func (s *AntigravityOAuthService) MarkRateLimitedIfVersion(ctx context.Context, accountID, expectedVersion int64, resetAt time.Time) error {
	now := s.now()
	target := resetAt.UTC()
	_, err := s.accountRepo.UpdateLocked(ctx, accountID, func(locked *Account) error {
		if !IsAntigravityAccountManageable(locked.Platform, locked.Type, locked.Credentials) {
			return ErrAntigravityVersionConflict
		}
		if locked.Status != StatusActive {
			return ErrAntigravityVersionConflict
		}
		if locked.GetCredentialAsInt64("_token_version") != expectedVersion {
			return ErrAntigravityVersionConflict
		}
		if locked.RateLimitResetAt != nil && !locked.RateLimitResetAt.Before(target) {
			return errAntigravityNoOp
		}
		locked.RateLimitedAt = &now
		locked.RateLimitResetAt = &target
		return nil
	})
	if errors.Is(err, ErrAntigravityVersionConflict) || errors.Is(err, errAntigravityNoOp) {
		return nil
	}
	return err
}

// MarkTOSViolationIfVersion sets a temp_unsched cooldown with the dedicated
// antigravity_gateway_tos: prefix under a DB row lock ONLY when the account
// remains manageable, active, and at expectedVersion. It never overwrites an
// unexpired admin or G2 antigravity_token_refresh_failed: reason, only extends
// (never shortens) an existing cooldown of the same class, and avoids writing
// when no extension is needed.
func (s *AntigravityOAuthService) MarkTOSViolationIfVersion(ctx context.Context, accountID, expectedVersion int64, until time.Time, reason string) error {
	if !strings.HasPrefix(reason, AntigravityTOSViolationReasonPrefix) {
		reason = AntigravityTOSViolationReasonPrefix + reason
	}
	now := s.now()
	target := until.UTC()
	_, err := s.accountRepo.UpdateLocked(ctx, accountID, func(locked *Account) error {
		if !IsAntigravityAccountManageable(locked.Platform, locked.Type, locked.Credentials) {
			return ErrAntigravityVersionConflict
		}
		if locked.Status != StatusActive {
			return ErrAntigravityVersionConflict
		}
		if locked.GetCredentialAsInt64("_token_version") != expectedVersion {
			return ErrAntigravityVersionConflict
		}
		if locked.TempUnschedulableUntil != nil &&
			now.Before(*locked.TempUnschedulableUntil) &&
			!strings.HasPrefix(locked.TempUnschedulableReason, AntigravityTOSViolationReasonPrefix) {
			return ErrAntigravityVersionConflict
		}
		if locked.TempUnschedulableUntil != nil && !locked.TempUnschedulableUntil.Before(target) {
			return errAntigravityNoOp
		}
		locked.TempUnschedulableUntil = &target
		locked.TempUnschedulableReason = reason
		return nil
	})
	if errors.Is(err, ErrAntigravityVersionConflict) || errors.Is(err, errAntigravityNoOp) {
		return nil
	}
	return err
}

// LoadCodeAssistForAccount probes Cloud Code using the account's current access
// token without mutating or refreshing credentials (I15).
func (s *AntigravityOAuthService) LoadCodeAssistForAccount(ctx context.Context, account *Account) (*antigravity.LoadCodeAssistResponse, error) {
	if account == nil || !IsAntigravityAccountManageable(account.Platform, account.Type, account.Credentials) {
		return nil, ErrAntigravityAccountNotManageable
	}
	accessToken := strings.TrimSpace(account.GetCredential("access_token"))
	if accessToken == "" {
		return nil, &antigravity.OAuthError{Kind: antigravity.ErrKindTransient, SafeMessage: "missing access_token"}
	}
	proxyURL, err := s.resolveAccountProxyURL(ctx, account)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		return nil, &antigravity.OAuthError{Kind: antigravity.ErrKindTransient, SafeMessage: "account proxy unavailable"}
	}
	return s.client.LoadCodeAssist(withAntigravityAccountUserAgent(ctx, account), accessToken, proxyURL)
}

// RetrieveQuotaForAccount fetches Cloud Code quota summary using the account's
// current access token without mutating or refreshing credentials (I15).
func (s *AntigravityOAuthService) RetrieveQuotaForAccount(ctx context.Context, account *Account) (*antigravity.QuotaSummaryResponse, error) {
	if account == nil || !IsAntigravityAccountManageable(account.Platform, account.Type, account.Credentials) {
		return nil, ErrAntigravityAccountNotManageable
	}
	accessToken := strings.TrimSpace(account.GetCredential("access_token"))
	if accessToken == "" {
		return nil, &antigravity.OAuthError{Kind: antigravity.ErrKindTransient, SafeMessage: "missing access_token"}
	}
	proxyURL, err := s.resolveAccountProxyURL(ctx, account)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		return nil, &antigravity.OAuthError{Kind: antigravity.ErrKindTransient, SafeMessage: "account proxy unavailable"}
	}
	callCtx := withAntigravityAccountUserAgent(ctx, account)
	projectID := strings.TrimSpace(account.GetExtraString(antigravity.ExtraKeyProjectID))
	if projectID == "" {
		lca, lcaErr := s.client.LoadCodeAssist(callCtx, accessToken, proxyURL)
		if lcaErr != nil {
			return nil, lcaErr
		}
		if lca != nil {
			projectID = strings.TrimSpace(lca.CloudAICompanionProject)
		}
		if projectID == "" {
			hasCurrentTier := lca != nil && lca.CurrentTier != nil
			hasPaidTier := lca != nil && lca.PaidTier != nil
			allowedCount := 0
			ineligibleCount := 0
			var ineligibleReasons []string
			if lca != nil {
				allowedCount = len(lca.AllowedTiers)
				ineligibleCount = len(lca.IneligibleTiers)
				ineligibleReasons = collectSafeIneligibleReasons(lca.IneligibleTiers)
			}
			slog.Warn("antigravity_quota.missing_project_id",
				"account_id", account.ID,
				"has_current_tier", hasCurrentTier,
				"has_paid_tier", hasPaidTier,
				"allowed_tiers_count", allowedCount,
				"ineligible_tiers_count", ineligibleCount,
				"ineligible_reasons", ineligibleReasons,
			)
			return nil, &antigravity.OAuthError{Kind: antigravity.ErrKindTransient, SafeMessage: "antigravity project_id unavailable from loadCodeAssist"}
		}
	}
	return s.client.RetrieveUserQuotaSummary(callCtx, accessToken, projectID, proxyURL)
}

func (s *AntigravityOAuthService) consumeSession(ctx context.Context, sessionID, state string) (*AntigravityOAuthSession, error) {
	if s.sessionStore == nil {
		return nil, ErrAntigravityOAuthSessionStoreUnavailable
	}
	session, res, err := s.sessionStore.ConsumeMatchingState(ctx, sessionID, state)
	if err != nil {
		return nil, err
	}
	switch res {
	case AntigravityConsumeOK:
		return session, nil
	case AntigravityConsumeStateMismatch:
		return nil, ErrAntigravityOAuthStateMismatch
	default:
		return nil, ErrAntigravityOAuthSessionInvalid
	}
}

func (s *AntigravityOAuthService) acquireAccountLock(ctx context.Context, accountID int64) (func(), error) {
	if s.tokenCache == nil {
		return nil, ErrAntigravityRefreshLockUnavailable
	}
	cacheKey := antigravityAccountLockKey(accountID)
	lockToken, acquired, lockErr := s.tokenCache.AcquireRefreshLock(ctx, cacheKey, AntigravityRefreshLockTTL)
	if lockErr != nil {
		return nil, ErrAntigravityRefreshLockUnavailable.WithCause(lockErr)
	}
	if !acquired {
		return nil, ErrAntigravityRefreshInProgress
	}
	return func() {
		releaseRefreshLockDetached(ctx, s.tokenCache, cacheKey, lockToken)
	}, nil
}

func (s *AntigravityOAuthService) exchangeAndRefresh(ctx context.Context, code, codeVerifier, proxyURL string) (*antigravity.TokenResponse, *antigravity.TokenResponse, error) {
	exResp, err := s.client.ExchangeCode(ctx, code, codeVerifier, proxyURL)
	if err != nil {
		return nil, nil, mapAntigravityExchangeError(err)
	}
	rfResp, err := s.client.RefreshToken(ctx, exResp.RefreshToken, proxyURL)
	if err != nil {
		return nil, nil, mapAntigravityRefreshError(err)
	}
	return exResp, rfResp, nil
}

func (s *AntigravityOAuthService) invalidateTokenCache(ctx context.Context, account *Account) {
	if s.cacheInvalidator == nil || account == nil {
		return
	}
	if err := s.cacheInvalidator.InvalidateToken(ctx, account); err != nil {
		slog.Warn("antigravity_oauth.invalidate_token_cache_failed", "account_id", account.ID, "error", err)
	}
}

func mapAntigravityExchangeError(err error) error {
	oauthErr, ok := antigravity.AsOAuthError(err)
	if !ok {
		return infraerrors.New(502, "ANTIGRAVITY_TOKEN_EXCHANGE_FAILED", "token exchange failed")
	}
	switch oauthErr.Kind {
	case antigravity.ErrKindNotConfigured:
		return ErrAntigravityOAuthNotConfigured
	case antigravity.ErrKindAccountAuthRevoked:
		return infraerrors.BadRequest("ANTIGRAVITY_AUTH_CODE_INVALID", "authorization code rejected by Google")
	case antigravity.ErrKindClientConfig:
		return infraerrors.ServiceUnavailable("ANTIGRAVITY_OAUTH_CLIENT_CONFIG_ERROR", "oauth client configuration rejected by Google")
	case antigravity.ErrKindRateLimited:
		return infraerrors.New(502, "ANTIGRAVITY_UPSTREAM_RATE_LIMITED", "Google OAuth rate limited")
	default:
		return infraerrors.New(502, "ANTIGRAVITY_TOKEN_EXCHANGE_FAILED", "token exchange failed")
	}
}

func mapAntigravityRefreshError(err error) error {
	oauthErr, ok := antigravity.AsOAuthError(err)
	if !ok {
		return infraerrors.New(502, "ANTIGRAVITY_TOKEN_REFRESH_FAILED", "token refresh failed")
	}
	switch oauthErr.Kind {
	case antigravity.ErrKindNotConfigured:
		return ErrAntigravityOAuthNotConfigured
	case antigravity.ErrKindAccountAuthRevoked:
		return infraerrors.BadRequest("ANTIGRAVITY_OAUTH_AUTH_REVOKED", "Google authorization was revoked; please re-authorize")
	case antigravity.ErrKindClientConfig:
		return infraerrors.ServiceUnavailable("ANTIGRAVITY_OAUTH_CLIENT_CONFIG_ERROR", "oauth client configuration rejected by Google")
	case antigravity.ErrKindRateLimited:
		return infraerrors.New(502, "ANTIGRAVITY_UPSTREAM_RATE_LIMITED", "Google OAuth rate limited")
	default:
		return infraerrors.New(502, "ANTIGRAVITY_TOKEN_REFRESH_FAILED", "token refresh failed")
	}
}

func MapAntigravityRefreshResultError(err error) error {
	if err == nil {
		return nil
	}
	if _, ok := antigravity.AsOAuthError(err); ok {
		return mapAntigravityRefreshError(err)
	}
	return err
}

func antigravityAccountLockKey(accountID int64) string {
	return "antigravity:account:" + strconv.FormatInt(accountID, 10)
}

func buildAntigravityCredentials(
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
		scope = antigravity.RefreshScopes
	}
	creds["access_token"] = strings.TrimSpace(accessToken)
	creds["refresh_token"] = strings.TrimSpace(refreshToken)
	creds["expires_at"] = expiresAt.UTC().Format(time.RFC3339)
	creds["expires_in"] = expiresIn
	creds["scope"] = scope
	creds["token_type"] = tokenType
	creds["client_id"] = clientID
	creds[AntigravityAccountMarkerKey] = true
	creds["_token_version"] = nextVersion
	creds["last_refreshed_at"] = now.UTC().Format(time.RFC3339Nano)
	return creds
}

const maxSafeIneligibleReasons = 10

func collectSafeIneligibleReasons(tiers []antigravity.IneligibleTier) []string {
	if len(tiers) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(tiers))
	out := make([]string, 0, min(len(tiers), maxSafeIneligibleReasons))
	for _, tier := range tiers {
		code := strings.ToUpper(strings.TrimSpace(tier.ReasonCode))
		switch code {
		case "UNKNOWN",
			"INELIGIBLE_ACCOUNT",
			"UNKNOWN_LOCATION",
			"UNSUPPORTED_LOCATION",
			"RESTRICTED_NETWORK",
			"RESTRICTED_AGE",
			"NON_USER_ACCOUNT",
			"DASHER_USER",
			"BYOID_USER",
			"RESTRICTED_DASHER_USER",
			"VALIDATION_REQUIRED",
			"GOOGLE_TOS_NOT_SUPPORTED_BY_CLIENT",
			"UNSUPPORTED_CLIENT":
		default:
			continue
		}
		if _, exists := seen[code]; exists {
			continue
		}
		seen[code] = struct{}{}
		out = append(out, code)
		if len(out) >= maxSafeIneligibleReasons {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func applyLoadCodeAssistExtra(extra map[string]any, lca *antigravity.LoadCodeAssistResponse) {
	if extra == nil || lca == nil {
		return
	}
	if proj := strings.TrimSpace(lca.CloudAICompanionProject); proj != "" {
		extra[antigravity.ExtraKeyProjectID] = proj
	}
	if tier := lca.EffectiveTier(); tier != nil {
		if id := strings.TrimSpace(tier.ID); id != "" {
			extra[antigravity.ExtraKeyTierID] = id
		}
		if name := strings.TrimSpace(tier.Name); name != "" {
			extra[antigravity.ExtraKeyTierName] = name
		}
	}
}

func buildOAuthAccountResult(account *Account, expiresAt *time.Time, warnings []string) *AntigravityOAuthAccountResult {
	out := &AntigravityOAuthAccountResult{
		Account:        BuildAntigravityAccountSummary(account),
		TokenExpiresAt: expiresAt,
		Warnings:       warnings,
	}
	if account != nil {
		out.ProjectID = account.GetExtraString(antigravity.ExtraKeyProjectID)
		out.TierID = account.GetExtraString(antigravity.ExtraKeyTierID)
		out.TierName = account.GetExtraString(antigravity.ExtraKeyTierName)
		out.Email = account.GetExtraString(antigravity.ExtraKeyEmail)
	}
	return out
}

func dedupePositiveIDsStrict(ids []int64) ([]int64, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	out := make([]int64, 0, len(ids))
	seen := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		if id <= 0 {
			return nil, ErrGroupNotFound
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out, nil
}

func validateAntigravityGroupIDs(ctx context.Context, groupRepo GroupRepository, groupIDs []int64) error {
	if len(groupIDs) == 0 {
		return nil
	}
	if groupRepo == nil {
		return ErrAntigravityGroupInvalid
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
		if g.Platform != PlatformAntigravity {
			return ErrAntigravityGroupInvalid
		}
		if g.IsMarketAsk() {
			return ErrMarketAskAdminMemberForbidden
		}
	}
	return nil
}

// preserveAntigravityOAuthOwnedExtra ensures ordinary admin edits cannot modify
// or remove OAuth-owned identity metadata keys (R1).
func preserveAntigravityOAuthOwnedExtra(dst, current map[string]any) map[string]any {
	if dst == nil {
		dst = make(map[string]any)
	}
	for _, key := range antigravity.OAuthOwnedExtraKeys {
		delete(dst, key)
		if current != nil {
			if v, ok := current[key]; ok {
				dst[key] = v
			}
		}
	}
	return dst
}

// stripAntigravityOAuthOwnedExtra removes OAuth-owned keys from a bulk patch
// so BulkUpdate never overwrites or erases identity metadata (R1).
func stripAntigravityOAuthOwnedExtra(patch map[string]any) map[string]any {
	if patch == nil {
		return nil
	}
	cloned := maps.Clone(patch)
	for _, key := range antigravity.OAuthOwnedExtraKeys {
		delete(cloned, key)
	}
	return cloned
}

func randomShortHex() string {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", time.Now().Unix())
	}
	return hex.EncodeToString(b)
}

// AntigravityTokenRefresher implements TokenRefresher and OAuthRefreshExecutor
// for marked (agy_v2) Antigravity OAuth accounts.
type AntigravityTokenRefresher struct {
	oauthService *AntigravityOAuthService
}

// NewAntigravityTokenRefresher constructs an AntigravityTokenRefresher.
func NewAntigravityTokenRefresher(oauthService *AntigravityOAuthService) *AntigravityTokenRefresher {
	return &AntigravityTokenRefresher{oauthService: oauthService}
}

// CacheKey returns the cache/lock key for the account.
func (r *AntigravityTokenRefresher) CacheKey(account *Account) string {
	return AntigravityTokenCacheKey(account)
}

// CanRefresh reports whether this refresher handles the account.
func (r *AntigravityTokenRefresher) CanRefresh(account *Account) bool {
	if account == nil {
		return false
	}
	return account.Type == AccountTypeOAuth && IsAntigravityAccountUsable(account.Platform, account.Credentials)
}

// NeedsRefresh applies minRefreshGap=60s and a capped, short-TTL-aware window (S1).
func (r *AntigravityTokenRefresher) NeedsRefresh(account *Account, globalWindow time.Duration) bool {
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
		if now.Sub(*lastRefreshed) < AntigravityMinRefreshGap {
			return false
		}
	}
	effectiveWindow := globalWindow
	if effectiveWindow <= 0 || effectiveWindow > AntigravityMaxRefreshWindow {
		effectiveWindow = AntigravityMaxRefreshWindow
	}
	expiresIn := account.GetCredentialAsInt64("expires_in")
	if expiresIn > 0 && time.Duration(expiresIn)*time.Second < 20*time.Minute {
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

// Refresh delegates to AntigravityOAuthService.RefreshAccount (actual background
// execution in TokenRefreshService routes directly to RefreshAccount).
func (r *AntigravityTokenRefresher) Refresh(ctx context.Context, account *Account) (map[string]any, error) {
	if r.oauthService == nil {
		return nil, ErrAntigravityOAuthNotConfigured
	}
	res, err := r.oauthService.RefreshAccount(ctx, account.ID, AntigravityRefreshBackground)
	if err != nil {
		return nil, err
	}
	if res.Account != nil {
		return res.Account.Credentials, nil
	}
	return nil, nil
}
