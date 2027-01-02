package service

import (
	"context"
	"math"
	"regexp"
	"strconv"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/shopspring/decimal"
)

// Hosted sharing market, P3a (schema, listing lifecycle, contracts).
//
// An admin marks groups as sharing tiers (groups.market_tier) and gives each
// tier a plan (groups.market_plan, e.g. "max"). An owned account gets a plan
// once (self-onboard approval or the admin sharing settings,
// account_market_listings.plan); the tiers it may sell in are the live,
// active tiers of that plan (derived on every read and write, never stored
// as a permission). The owner toggles 共享 (shared: listed in one tier,
// buyers only) / 自用 (self-use: not on the market), at most once per
// market_mode_switch_cooldown_hours. Listing writes the account_groups row
// with source='market'. Every lifecycle write runs in one transaction with
// the account row locked and writes the scheduler outbox in that
// transaction. There are no owner reservations.
//
// Market memberships are dispatchable only through the admission
// classification of service/market_dispatch.go (buyer path of the listed
// tier; a listed account never serves its owner's hosted group).

const (
	AccountGroupSourceAdmin  = "admin"
	AccountGroupSourceMarket = "market"

	MarketListingStatusUnlisted = "unlisted"
	MarketListingStatusListed   = "listed"
	MarketListingStatusRevoked  = "revoked"
	// MarketListingStatusNotConfigured is a view-only status: no listing row.
	MarketListingStatusNotConfigured = "not_configured"

	MarketListingActorAdmin  = "admin"
	MarketListingActorOwner  = "owner"
	MarketListingActorSystem = "system"

	MarketListingActionAdminConfigure  = "admin_configure"
	MarketListingActionAdminRevoke     = "admin_revoke"
	MarketListingActionOwnerList       = "owner_list"
	MarketListingActionOwnerSwitch     = "owner_switch"
	MarketListingActionOwnerUnlist     = "owner_unlist"
	MarketListingActionOwnerPlanChange = "owner_plan_change"
	MarketListingActionOwnerCleared    = "owner_cleared"
	// MarketListingActionOwnerPaused is history only: since migration 138 a
	// pause keeps the listing (the paused account serves nobody).
	MarketListingActionOwnerPaused = "owner_paused"
	// MarketListingActionOwnerWithdraw: the automatic unlist of an account
	// withdrawal. actor_role is owner, but it is not an owner switch (the
	// cooldown filters by action, never by role).
	MarketListingActionOwnerWithdraw  = "owner_withdraw"
	MarketListingActionAccountDeleted = "account_deleted"
	MarketListingActionGroupDeleted   = "group_deleted"
	MarketListingActionGroupDemoted   = "group_demoted"
	// MarketListingActionGroupReplanned: the tier's plan changed and no
	// longer matches the listing's plan (same semantics as a demotion).
	MarketListingActionGroupReplanned = "group_replanned"

	// DefaultMarketModeSwitchCooldownHours / MaxMarketModeSwitchCooldownHours
	// bound market_mode_switch_cooldown_hours (0 = no cooldown).
	DefaultMarketModeSwitchCooldownHours = 24
	MaxMarketModeSwitchCooldownHours     = 168
	// DefaultMarketPlanChangeCooldownHours limits how often an owner may change
	// an account's plan in self-use (anti-arbitrage guardrail).
	DefaultMarketPlanChangeCooldownHours = 24
)

// MarketOwnerSwitchActions are the effective owner-initiated switches the
// cooldown counts (pause, withdrawal, admin and system changes never count).
var MarketOwnerSwitchActions = []string{MarketListingActionOwnerList, MarketListingActionOwnerUnlist, MarketListingActionOwnerSwitch}

// Owner view modes.
const (
	MarketModeSelfUse = "self_use"
	MarketModeShared  = "shared"
)

// Reasons an account cannot be listed now (owner/admin views and errors).
const (
	MarketReasonMarketDisabled      = "market_disabled"
	MarketReasonNotConfigured       = "not_configured"
	MarketReasonNoAllowedTier       = "no_allowed_tier"
	MarketReasonNoOwner             = "no_owner"
	MarketReasonNotAnthropic        = "platform_not_anthropic"
	MarketReasonNotSetupToken       = "not_setup_token"
	MarketReasonNotOAuth            = "not_oauth"
	MarketReasonMissingPlatformMark = "missing_platform_marker"
	MarketReasonNotCarpool          = "not_carpool"
	MarketReasonUnlimitedDevices    = "unlimited_devices"
	MarketReasonOwnerPaused         = "owner_paused"
	MarketReasonWithdrawRequested   = "withdraw_requested"
	MarketReasonAccountInactive     = "account_inactive"
	// MarketReasonProxyUnavailable: a self-onboarded account without a live
	// active proxy (it is not schedulable either).
	MarketReasonProxyUnavailable = "proxy_unavailable"
	MarketReasonMaxSessions      = "max_sessions_enabled"
	// MarketReasonRelayAskOnly: a platform relay can only be listed in a
	// free pricing (ask) tier.
	MarketReasonRelayAskOnly = "relay_ask_tier_only"
	// MarketReasonRelayModelMapping: a platform relay with an account-level
	// model mapping (a relay must send the requested model as is).
	MarketReasonRelayModelMapping = "relay_model_mapping"
	// MarketReasonProtectionInvalid: the account has no finite concurrency
	// (0 = unlimited slots), which a shared account needs.
	MarketReasonProtectionInvalid = "protection_invalid"
	// MarketReasonNoPlan: the listing exists but has no plan (an admin must
	// set one before the account can be shared).
	MarketReasonNoPlan = "no_plan"
	// MarketReasonSwitchCooldown: the last owner switch is younger than the
	// cooldown.
	MarketReasonSwitchCooldown = "switch_cooldown"
)

var (
	ErrMarketListingNotFound = infraerrors.NotFound("MARKET_LISTING_NOT_FOUND", "market listing not found")
	ErrMarketDisabled        = infraerrors.Conflict("MARKET_DISABLED", "the sharing market is not enabled")
	ErrMarketAccountNoOwner  = infraerrors.Conflict("MARKET_ACCOUNT_NO_OWNER", "only an account with an owner can be shared")
	ErrMarketGroupNotAllowed = infraerrors.BadRequest("MARKET_GROUP_NOT_ALLOWED", "the tier is not a live, active tier of the account's plan")
	// ErrMarketTierRequired: the owner omitted group_id while several tiers
	// match the plan.
	ErrMarketTierRequired = infraerrors.BadRequest("MARKET_TIER_REQUIRED", "several tiers match the account's plan; group_id is required")
	// ErrMarketPlanUnknown: a well-formed plan that no live, active market
	// tier has (approval and admin sharing settings).
	ErrMarketPlanUnknown = infraerrors.BadRequest("MARKET_PLAN_UNKNOWN", "no live, active market tier has this plan")
	// ErrMarketPlanInvalid: a plan that is not a slug (no trimming:
	// whitespace is invalid too).
	ErrMarketPlanInvalid = infraerrors.BadRequest("MARKET_PLAN_INVALID", "the plan must match ^[a-z0-9][a-z0-9_-]{0,31}$")
	// ErrMarketPlanRequiresTier: a plan on a group that is not a market tier.
	ErrMarketPlanRequiresTier = infraerrors.BadRequest("MARKET_PLAN_REQUIRES_TIER", "market_plan can only be set on a market tier")
	// ErrMarketAdminMembershipConflict: the owner tries to list into a tier
	// the account is already an admin member of (one row per pair).
	ErrMarketAdminMembershipConflict = infraerrors.Conflict("MARKET_ADMIN_MEMBERSHIP_CONFLICT", "the account is already an admin member of this tier")
	// ErrMarketMembershipConflict: an admin binding would replace a market
	// listing of the same (account, group) pair; revoke the listing first.
	ErrMarketMembershipConflict         = infraerrors.Conflict("MARKET_MEMBERSHIP_CONFLICT", "the account is listed in this group by its owner; revoke the market listing first")
	ErrMarketListingRevoked             = infraerrors.Conflict("MARKET_LISTING_REVOKED", "sharing was revoked by an administrator")
	ErrMarketPlanLocked                 = infraerrors.Forbidden("MARKET_PLAN_LOCKED", "the account plan is locked by an administrator")
	ErrMarketPlanChangeRequiresUnlisted = infraerrors.Conflict("MARKET_PLAN_CHANGE_REQUIRES_UNLISTED", "switch the account back to self-use before changing its plan")

	ErrMarketTierInvalid      = infraerrors.BadRequest("INVALID_MARKET_TIER", "Market tiers must be standard (balance) anthropic, openai, antigravity, or grok groups without hosted usage and with a rate multiplier > 0")
	ErrMarketTierFallback     = infraerrors.BadRequest("MARKET_TIER_FALLBACK", "Fallback chains may not enter or leave a market tier")
	ErrMarketTierRateOverride = infraerrors.BadRequest("MARKET_TIER_RATE_OVERRIDE", "User rate overrides on a market tier may not be negative")
	ErrMarketTierGuardMissing = infraerrors.ServiceUnavailable("MARKET_TIER_GUARD_UNAVAILABLE", "market tier checks are unavailable")
	// ErrMarketEarningRecordImmutable: market_earning history rows are never
	// deleted or expired.
	ErrMarketEarningRecordImmutable = infraerrors.BadRequest("MARKET_EARNING_RECORD_IMMUTABLE", "market earning records cannot be deleted or expired")
)

// NewMarketAccountNotEligibleError carries the reason code in metadata.
func NewMarketAccountNotEligibleError(reason string) error {
	return infraerrors.Conflict("MARKET_ACCOUNT_NOT_ELIGIBLE", "the account cannot be shared: "+reason).
		WithMetadata(map[string]string{"reason": reason})
}

// NewMarketSwitchCooldownError is the 429 of an owner switch inside the
// cooldown: metadata next_switch_at (RFC3339, database time) and
// retry_after_seconds (the handler copies it into Retry-After).
func NewMarketSwitchCooldownError(nextSwitchAt time.Time, retryAfterSeconds int64) error {
	if retryAfterSeconds < 1 {
		retryAfterSeconds = 1
	}
	at := ceilToSecond(nextSwitchAt).Format(time.RFC3339)
	return infraerrors.TooManyRequests("MARKET_SWITCH_COOLDOWN", "the sharing mode can be switched again at "+at).
		WithMetadata(map[string]string{
			"next_switch_at":      at,
			"retry_after_seconds": strconv.FormatInt(retryAfterSeconds, 10),
		})
}

// NewMarketPlanChangeCooldownError is the 429 of an owner plan change inside
// its anti-arbitrage cooldown: metadata next_plan_change_at (RFC3339, database
// time) and retry_after_seconds (copied into Retry-After by the handler).
func NewMarketPlanChangeCooldownError(nextPlanChangeAt time.Time, retryAfterSeconds int64) error {
	if retryAfterSeconds < 1 {
		retryAfterSeconds = 1
	}
	at := ceilToSecond(nextPlanChangeAt).Format(time.RFC3339)
	return infraerrors.TooManyRequests("MARKET_PLAN_CHANGE_COOLDOWN", "the account plan can be changed again at "+at).
		WithMetadata(map[string]string{
			"next_plan_change_at": at,
			"retry_after_seconds": strconv.FormatInt(retryAfterSeconds, 10),
		})
}

var marketPlanPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// ValidMarketPlan reports a plan slug (migration 138 CHECK).
func ValidMarketPlan(plan string) bool {
	return marketPlanPattern.MatchString(plan)
}

// MarketListing is one account_market_listings row. AllowedGroupIDs is not
// stored as a permission: views fill it with the tiers derived from Plan.
// The reserved_* columns are never read (reservations are always 0).
type MarketListing struct {
	AccountID       int64   `json:"account_id"`
	OwnerUserID     int64   `json:"owner_user_id"`
	Plan            *string `json:"plan"`
	AllowedGroupIDs []int64 `json:"allowed_group_ids"`
	SelectedGroupID *int64  `json:"selected_group_id"`
	Status          string  `json:"status"`
	Version         int64   `json:"version"`
	// AskRate: the seller's ask while listed in a free pricing tier (nil
	// otherwise).
	AskRate   *decimal.Decimal `json:"ask_rate"`
	ListedAt  *time.Time       `json:"listed_at"`
	CreatedAt time.Time        `json:"created_at"`
	UpdatedAt time.Time        `json:"updated_at"`
}

// MarketTierOption is a tier group as shown to admins and owners.
type MarketTierOption struct {
	GroupID        int64   `json:"group_id"`
	Name           string  `json:"name"`
	RateMultiplier float64 `json:"rate_multiplier"`
	// Plan: the tier's plan (the account's plan in per-account views).
	Plan *string `json:"plan"`
	// Available: still a live, active market tier.
	Available bool `json:"available"`
	// AdminMember: the account is already an admin member of this tier, so
	// it cannot be listed there (set in per-account views).
	AdminMember bool `json:"admin_member"`
	// Pricing: "fixed" | "ask"; AskMin/AskMax/AskStep: the ask range of an
	// ask tier as decimal strings (null for fixed tiers).
	Pricing string  `json:"pricing"`
	AskMin  *string `json:"ask_min"`
	AskMax  *string `json:"ask_max"`
	AskStep *string `json:"ask_step"`
}

// MarketAdminConfigureParams is the admin PUT (set or change the plan, and
// optionally lock/unlock owner self-service plan changes), applied under the
// account row lock.
type MarketAdminConfigureParams struct {
	AccountID   int64
	AdminUserID int64
	Plan        string
	// PlanLocked: nil leaves accounts.extra.market_plan_locked untouched;
	// non-nil sets or clears it atomically in the same transaction.
	PlanLocked *bool
	// Validate runs on the locked account.
	Validate func(account *Account) error
}

// OwnerPlanKindOption is one selectable subscription plan kind returned to the
// account owner for self-service plan changes.
type OwnerPlanKindOption struct {
	Kind       string `json:"kind"`
	MarketPlan string `json:"market_plan"`
}

// MarketOwnerPlanChangeParams is the owner PUT /hosted/owned-accounts/:id/market/plan,
// applied under the account row lock.
type MarketOwnerPlanChangeParams struct {
	OwnerUserID   int64
	AccountID     int64
	PlanKind      string
	CooldownHours int
}

// MarketOwnerSetParams is the owner PUT, applied under the account row lock.
type MarketOwnerSetParams struct {
	OwnerUserID int64
	AccountID   int64
	// GroupID 0 = the only live, active tier of the plan.
	GroupID int64
	Listed  bool
	// AskRate / AskSent / AskMalformed: the requested ask (free pricing
	// tiers). AskSent = ask_rate was sent non-empty; AskMalformed = not a
	// valid rate string (refused with the tier's range as MARKET_ASK_INVALID).
	AskRate      *decimal.Decimal
	AskSent      bool
	AskMalformed bool
	// Validate runs on the locked account before listing (not on unlist).
	// The cooldown setting is read inside the transaction, after the lock
	// and the idempotency check.
	Validate func(account *Account) error
	// BeforeListWrite runs once every check passed, right before the listing
	// writes; ListingRolledBack runs when the transaction is then rolled
	// back without reaching its commit (the dispatch registry marks / clears
	// the account locally).
	BeforeListWrite   func()
	ListingRolledBack func()
}

// MarketListingRepository: every write is one transaction that locks the
// account row (FOR NO KEY UPDATE, same lock as owner changes), writes the
// listing, its history row, the market account_groups rows and the scheduler
// outbox rows; an error rolls all of it back.
type MarketListingRepository interface {
	// GetListing returns nil, nil when the account has no listing row.
	GetListing(ctx context.Context, accountID int64) (*MarketListing, error)
	// GetAccountFacts reads a live account (ErrAccountNotFound otherwise).
	GetAccountFacts(ctx context.Context, accountID int64) (*Account, error)
	// GetOwnedAccountFacts reads a live account whose CURRENT owner is
	// ownerUserID (ErrMarketListingNotFound otherwise).
	GetOwnedAccountFacts(ctx context.Context, ownerUserID, accountID int64) (*Account, error)
	// ListPlanTierOptions: the live market tiers of the platform with the
	// plan (Available = also active), plus extraGroupID when it is a live
	// tier (the selected tier after a re-plan or deactivation).
	ListPlanTierOptions(ctx context.Context, plan, platform string, extraGroupID *int64) ([]MarketTierOption, error)
	// ListActiveMarketPlans returns distinct market_plan slugs that have at
	// least one live, active market tier on platform (restricted to ask tiers
	// when askOnly is true).
	ListActiveMarketPlans(ctx context.Context, platform string, askOnly bool) ([]string, error)
	// HasAdminMembership reports an admin account_groups row for the pair.
	HasAdminMembership(ctx context.Context, accountID, groupID int64) (bool, error)
	// ListAdminMemberGroupIDs: which of groupIDs the account is an admin
	// member of (those tiers cannot be listed into).
	ListAdminMemberGroupIDs(ctx context.Context, accountID int64, groupIDs []int64) ([]int64, error)
	// NextOwnerSwitchAt: when the owner may switch again (database time),
	// nil when allowed now (no owner switch, cooldown 0 or elapsed).
	NextOwnerSwitchAt(ctx context.Context, accountID int64, cooldownHours int) (*time.Time, error)
	// NextOwnerPlanChangeAt: when the owner may change the account's plan
	// again (database time), nil when allowed now.
	NextOwnerPlanChangeAt(ctx context.Context, accountID int64, cooldownHours int) (*time.Time, error)
	// NextAskChangeAt: when the listing's ask may change again (database
	// time; interval from the event that set the current ask), nil = now.
	NextAskChangeAt(ctx context.Context, accountID int64, intervalMinutes int) (*time.Time, error)
	// OwnerAskRank ranks the account by ask in its tier in one statement
	// (see MarketAskRank / OwnerMarketView.AskRank); nil when ownerUserID's
	// listing of the account is not a rank candidate.
	OwnerAskRank(ctx context.Context, ownerUserID, accountID int64) (*MarketAskRank, error)
	AdminConfigure(ctx context.Context, p MarketAdminConfigureParams) (*MarketListing, error)
	// AdminRevoke returns ErrMarketListingNotFound when there is no listing.
	AdminRevoke(ctx context.Context, accountID, adminUserID int64) (*MarketListing, error)
	// OwnerSet checks market_enabled inside the transaction when listing,
	// and the switch cooldown (except a take-back while the market is off).
	OwnerSet(ctx context.Context, p MarketOwnerSetParams) (*MarketListing, error)
	// OwnerChangePlan updates the account's plan_kind label and listing.plan
	// atomically while unlisted, unlocked, and outside cooldown.
	OwnerChangePlan(ctx context.Context, p MarketOwnerPlanChangeParams) (*MarketListing, error)
}

// MarketPlanLockedExtraKey marks an account whose sharing plan is locked by an
// administrator (accounts.extra, native bool; protected from stale account edits).
const MarketPlanLockedExtraKey = "market_plan_locked"

// IsMarketPlanLocked reports whether an administrator locked the account's
// sharing plan against owner self-service changes.
func (a *Account) IsMarketPlanLocked() bool {
	if a == nil || a.Extra == nil {
		return false
	}
	locked, ok := a.Extra[MarketPlanLockedExtraKey].(bool)
	return ok && locked
}

// MarketPlatformRelayExtraKey marks an Anthropic API-key account as a
// platform relay (accounts.extra, native bool; written by admins only).
const MarketPlatformRelayExtraKey = "market_platform_relay"

// ErrMarketPlatformRelayInvalid: the relay mark on anything but a
// non-passthrough Anthropic API-key account, or not a boolean.
var ErrMarketPlatformRelayInvalid = infraerrors.BadRequest("MARKET_PLATFORM_RELAY_INVALID",
	"market_platform_relay must be a boolean and can only be enabled on Anthropic API-key accounts without passthrough")

// IsMarketPlatformRelay reports a platform relay account: an Anthropic
// API-key account (credentials.base_url = another gateway) whose
// extra.market_platform_relay is the boolean true, without passthrough
// (passthrough admits before model mapping and has no per-send market
// boundary). It has no OAuth identity, carpool or device registry, and may
// be listed in free pricing (ask) tiers only. Any other type carrying the
// field is not a relay.
func (a *Account) IsMarketPlatformRelay() bool {
	if a == nil || a.Platform != PlatformAnthropic || a.Type != AccountTypeAPIKey || a.Extra == nil {
		return false
	}
	if on, ok := a.Extra[MarketPlatformRelayExtraKey].(bool); !ok || !on {
		return false
	}
	return !a.IsAnthropicAPIKeyPassthroughEnabled()
}

// ValidateMarketPlatformRelayExtra checks the relay mark of an account as it
// will be stored (admin create / update / bulk update, on the merged row):
// absent or false is always fine; true only on an Anthropic API-key account
// without passthrough; any non-boolean value (null included) is refused.
func ValidateMarketPlatformRelayExtra(platform, accountType string, extra map[string]any) error {
	raw, ok := extra[MarketPlatformRelayExtraKey]
	if !ok {
		return nil
	}
	on, isBool := raw.(bool)
	if !isBool {
		return ErrMarketPlatformRelayInvalid
	}
	if !on {
		return nil
	}
	probe := &Account{Platform: platform, Type: accountType, Extra: extra}
	if !probe.IsMarketPlatformRelay() {
		return ErrMarketPlatformRelayInvalid
	}
	return nil
}

// IsMarketSupportedPlatform reports whether platform supports the sharing market.
func IsMarketSupportedPlatform(platform string) bool {
	return platform == PlatformAnthropic ||
		platform == PlatformOpenAI ||
		platform == PlatformAntigravity ||
		platform == PlatformGrok
}

// IsMarketAccountSchedulable reports whether a market candidate account is
// currently schedulable on its own platform. Account.IsSchedulable() accepts
// only Anthropic/OpenAI, so market paths must always use this dispatcher.
func IsMarketAccountSchedulable(a *Account) bool {
	return isMarketAccountSchedulableAt(a, time.Now())
}

func isMarketAccountSchedulableAt(a *Account, now time.Time) bool {
	if a == nil {
		return false
	}
	switch a.Platform {
	case PlatformAnthropic, PlatformOpenAI:
		return a.IsSchedulable()
	case PlatformAntigravity:
		return a.isAntigravitySchedulableAt(now)
	case PlatformGrok:
		return a.isGrokSchedulableAt(now)
	default:
		return false
	}
}

// MarketAccountIneligibleReason returns "" when the account can be listed by
// configuration (platform, type, markers, and Anthropic carpool settings),
// else a MarketReason* code.
func MarketAccountIneligibleReason(a *Account) string {
	if a == nil || !IsMarketSupportedPlatform(a.Platform) {
		return MarketReasonNotAnthropic
	}
	switch a.Platform {
	case PlatformAnthropic:
		if a.IsMarketPlatformRelay() {
			// A relay sells the model the buyer asked for: an account-level
			// mapping would make the price judged at selection (shared by all
			// sellers of the tier) differ from the model sent and billed.
			if len(a.GetModelMapping()) > 0 {
				return MarketReasonRelayModelMapping
			}
			// The owner reservation covers concurrency slots, not sessions.
			if a.GetMaxSessions() > 0 {
				return MarketReasonMaxSessions
			}
			return ""
		}
		if a.Type != AccountTypeSetupToken {
			return MarketReasonNotSetupToken
		}
		if a.GetClaudeOAuthMode() != ClaudeOAuthModeCarpool {
			return MarketReasonNotCarpool
		}
		if a.IsClaudeOAuthCarpoolUnlimitedDevices() {
			return MarketReasonUnlimitedDevices
		}
		// The owner reservation covers concurrency slots, not sessions: a listed
		// account must not use the account-level session limit.
		if a.GetMaxSessions() > 0 {
			return MarketReasonMaxSessions
		}
		return ""
	case PlatformOpenAI:
		// OpenAI/Codex OAuth accounts may carry max_sessions (owner
		// reservations were removed in migration 138).
		if a.Type != AccountTypeOAuth {
			return MarketReasonNotOAuth
		}
		return ""
	case PlatformAntigravity:
		if a.Type != AccountTypeOAuth {
			return MarketReasonNotOAuth
		}
		if !HasAntigravityAccountMarker(a.Credentials) {
			return MarketReasonMissingPlatformMark
		}
		return ""
	case PlatformGrok:
		if a.Type != AccountTypeOAuth {
			return MarketReasonNotOAuth
		}
		if !HasGrokAccountMarker(a.Credentials) {
			return MarketReasonMissingPlatformMark
		}
		return ""
	default:
		return MarketReasonNotAnthropic
	}
}

// MarketTierAllowsAccount: a platform relay sells in free pricing (ask)
// tiers only; every other eligible account in any tier.
func MarketTierAllowsAccount(a *Account, askTier bool) bool {
	return askTier || !a.IsMarketPlatformRelay()
}

// marketListBlockedReason adds the runtime owner/account state that blocks a
// new listing (pause, withdraw, inactive).
func marketListBlockedReason(a *Account) string {
	if reason := MarketAccountIneligibleReason(a); reason != "" {
		return reason
	}
	if a.OwnerUserID == nil {
		return MarketReasonNoOwner
	}
	if a.OwnerPausedAt != nil {
		return MarketReasonOwnerPaused
	}
	if a.OwnerWithdrawRequestedAt != nil {
		return MarketReasonWithdrawRequested
	}
	if a.SelfOnboarded && !a.hasUsableProxy() {
		return MarketReasonProxyUnavailable
	}
	if a.Status != StatusActive || !a.Schedulable {
		return MarketReasonAccountInactive
	}
	return ""
}

// marketCapacityReason: a shared account needs a finite concurrency (0 =
// unlimited slots, which the buyer slot cap cannot express).
func marketCapacityReason(a *Account) string {
	if a == nil || a.Concurrency <= 0 {
		return MarketReasonProtectionInvalid
	}
	return ""
}

// ValidateMarketTier checks the group-level tier rules (also a DB CHECK) and
// that a tier never leaves through a fallback. A plan needs a tier; its
// format is checked here too.
func (g *Group) ValidateMarketTier() error {
	if g == nil {
		return nil
	}
	if err := g.validateAntigravitySelfUse(); err != nil {
		return err
	}
	// Free pricing first: an ask configuration error names the ask rules.
	if err := g.validateMarketPricing(); err != nil {
		return err
	}
	if g.MarketPlan != nil {
		if !ValidMarketPlan(*g.MarketPlan) {
			return ErrMarketPlanInvalid
		}
		if !g.MarketTier {
			return ErrMarketPlanRequiresTier
		}
	}
	if !g.MarketTier {
		return nil
	}
	if !IsMarketSupportedPlatform(g.Platform) || g.SubscriptionType != SubscriptionTypeStandard ||
		g.HostedUsageEnabled || !MarketTierRateStoredPositive(g.RateMultiplier) {
		return ErrMarketTierInvalid
	}
	if g.FallbackGroupID != nil {
		return ErrMarketTierFallback
	}
	return nil
}

// MarketTierRateStoredPositive reports a finite rate that stays > 0 after
// rounding to the DECIMAL(10,4) storage precision (0.00004 → 0.0000).
func MarketTierRateStoredPositive(rate float64) bool {
	if math.IsNaN(rate) || math.IsInf(rate, 0) {
		return false
	}
	return decimal.NewFromFloat(rate).Round(4).IsPositive()
}

// MarketTierOverrideStoredAllowed reports a finite user rate override that
// is >= 0 after rounding to the DECIMAL(10,4) storage precision. A zero
// override on a tier is allowed: the buyer path is then unpriced and never
// selects a listed account.
func MarketTierOverrideStoredAllowed(rate float64) bool {
	if math.IsNaN(rate) || math.IsInf(rate, 0) {
		return false
	}
	return !decimal.NewFromFloat(rate).Round(4).IsNegative()
}

// MarketTierGroupGuard is implemented by the group repository: live groups
// whose claude_code_only fallback or invalid-request fallback points at
// groupID (inbound references block promotion to a tier).
type MarketTierGroupGuard interface {
	ListFallbackReferrers(ctx context.Context, groupID int64) ([]int64, error)
}

// MarketTierLookup is implemented by the group repository: which of the
// given live groups are market tiers (one query, no edges loaded).
type MarketTierLookup interface {
	ListMarketTierIDs(ctx context.Context, groupIDs []int64) ([]int64, error)
}

// MarketTierRateGuard is implemented by the user-group rate repository:
// users whose stored override on groupID is negative (or NaN).
type MarketTierRateGuard interface {
	ListNegativeRateUsers(ctx context.Context, groupID int64) ([]int64, error)
}
