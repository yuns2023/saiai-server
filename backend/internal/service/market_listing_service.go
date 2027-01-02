package service

import (
	"context"
	"slices"
	"time"

	"github.com/shopspring/decimal"
)

// MarketListingService serves the admin and owner listing endpoints. The
// lifecycle writes are atomic in the repository; this layer reads settings,
// shapes views and supplies the account checks run under the row lock.
type MarketListingService struct {
	repo        MarketListingRepository
	settingRepo SettingRepository
	// listings is told about a listing before its transaction starts, so
	// this process treats the account as listed even before the registry
	// poll (or a stale cached copy) catches up.
	listings MarketListingObserver
	now      func() time.Time
}

// MarketListingObserver is implemented by MarketRuntime.
type MarketListingObserver interface {
	// BeginListing returns a token that finalizes exactly this listing.
	BeginListing(accountID int64) uint64
	// AbortListing: this listing's transaction rolled back before its commit.
	AbortListing(accountID int64, token uint64)
	// EndListing: this listing's transaction ended (committed or unknown).
	EndListing(accountID int64, token uint64)
}

// SetListingObserver wires the dispatch registry (P3a part 2).
func (s *MarketListingService) SetListingObserver(o MarketListingObserver) {
	if s != nil {
		s.listings = o
	}
}

func NewMarketListingService(repo MarketListingRepository, settingRepo SettingRepository) *MarketListingService {
	return &MarketListingService{repo: repo, settingRepo: settingRepo, now: time.Now}
}

// AdminMarketListingView is the body of GET/PUT/DELETE
// /api/v1/admin/accounts/:id/market-listing.
type AdminMarketListingView struct {
	AccountID   int64  `json:"account_id"`
	OwnerUserID *int64 `json:"owner_user_id"`
	// Listing is null when the account was never configured; listing.plan
	// is the account's plan (null = none).
	Listing *MarketListing `json:"listing"`
	// AllowedTiers: the tiers derived from the plan.
	AllowedTiers []MarketTierOption `json:"allowed_tiers"`
	// IneligibleReason: why the account type/config cannot be listed ("" = ok).
	IneligibleReason string `json:"ineligible_reason"`
	MarketEnabled    bool   `json:"market_enabled"`
	// PlanLocked: administrator locked the account's plan against owner
	// self-service changes.
	PlanLocked bool `json:"plan_locked"`
}

// OwnerMarketView is the body of GET/PUT /api/v1/hosted/owned-accounts/:id/market.
type OwnerMarketView struct {
	AccountID     int64 `json:"account_id"`
	MarketEnabled bool  `json:"market_enabled"`
	// Status: not_configured | unlisted | listed | revoked.
	Status string `json:"status"`
	// Mode: shared ⇔ status listed, else self_use.
	Mode string `json:"mode"`
	// Plan: the account's plan (null = none).
	Plan            *string            `json:"plan"`
	SelectedGroupID *int64             `json:"selected_group_id"`
	Version         int64              `json:"version"`
	AllowedTiers    []MarketTierOption `json:"allowed_tiers"`
	// CooldownHours: market_mode_switch_cooldown_hours (0 = no cooldown).
	CooldownHours int `json:"cooldown_hours"`
	// NextSwitchAt: when the owner may switch again (database time, rounded
	// up to the second); null = may switch now.
	NextSwitchAt *time.Time `json:"next_switch_at"`
	// UpstreamWindows: the account's upstream 5h / 7d usage windows, the
	// same objects as the owned-accounts list (empty without a sample).
	UpstreamWindows []HostedQuotaWindow `json:"upstream_windows"`
	// UnavailableReasons: why switching to 共享 is not possible now (empty =
	// can list).
	UnavailableReasons []string `json:"unavailable_reasons"`
	// CanList: may switch to 共享 (or another tier) now.
	CanList bool `json:"can_list"`
	// CanUnlist: may switch back to 自用 now.
	CanUnlist bool `json:"can_unlist"`
	// AskRate: the current ask while listed in a free pricing tier (decimal
	// string; null otherwise).
	AskRate *string `json:"ask_rate"`
	// NextAskChangeAt: when the ask may change again (database time, rounded
	// up to the second); null = now, or not listed in a free pricing tier.
	NextAskChangeAt *time.Time `json:"next_ask_change_at"`
	// FreePricingEnabled: market_free_pricing_enabled (ask tiers are listed
	// in allowed_tiers but not listable while it is off).
	FreePricingEnabled bool `json:"free_pricing_enabled"`
	// OwnerShareRate: 1 − market_platform_cut_rate at the current setting,
	// 4 decimals ("0.8000"). Display only (预计): a sale is split with the
	// rate read when it settles.
	OwnerShareRate string `json:"owner_share_rate"`
	// AskRank / AskRankTotal: the account's place by ask in its tier (同档
	// 报价排名; 1 = lowest ask, equal asks share a place) among the
	// candidates of that tier, itself included. Both set only while this
	// owner's listing is listed with an ask on a live, active, schedulable,
	// unpaused account; both null otherwise. Never any other seller's price,
	// account or owner, and not a promise of dispatch order.
	AskRank      *int64 `json:"ask_rank"`
	AskRankTotal *int64 `json:"ask_rank_total"`
	// PlanLocked: administrator locked the account's plan against owner
	// self-service changes.
	PlanLocked bool `json:"plan_locked"`
	// PlanChangeCooldownHours: anti-arbitrage cooldown between owner plan changes.
	PlanChangeCooldownHours int `json:"plan_change_cooldown_hours"`
	// NextPlanChangeAt: when the owner may change the plan again (database time,
	// rounded up to the second); null = allowed now.
	NextPlanChangeAt *time.Time `json:"next_plan_change_at"`
	// CanChangePlan: true when the owner may change the account's plan now
	// (unlisted, unlocked, market open, platform visible, not withdrawing,
	// outside cooldown, and at least one selectable plan kind exists).
	CanChangePlan bool `json:"can_change_plan"`
	// AvailablePlanKinds: plan kinds on this platform that currently have at
	// least one active compatible market tier.
	AvailablePlanKinds []OwnerPlanKindOption `json:"available_plan_kinds"`
}

// MarketAskRank is an ask rank and the candidate count of the tier;
// Version is the listing version the rank was computed for.
type MarketAskRank struct {
	Rank    int64
	Total   int64
	Version int64
}

func (s *MarketListingService) settings(ctx context.Context) (MarketSettings, error) {
	values, err := s.settingRepo.GetMultiple(ctx, MarketSettingKeys())
	if err != nil {
		return MarketSettings{}, err
	}
	return ParseMarketSettings(values), nil
}

// AdminGet returns the listing state of a live account.
func (s *MarketListingService) AdminGet(ctx context.Context, accountID int64) (*AdminMarketListingView, error) {
	account, err := s.repo.GetAccountFacts(ctx, accountID)
	if err != nil {
		return nil, err
	}
	listing, err := s.repo.GetListing(ctx, accountID)
	if err != nil {
		return nil, err
	}
	return s.adminView(ctx, account, listing)
}

func (s *MarketListingService) adminView(ctx context.Context, account *Account, listing *MarketListing) (*AdminMarketListingView, error) {
	cfg, err := s.settings(ctx)
	if err != nil {
		return nil, err
	}
	view := &AdminMarketListingView{
		AccountID:        account.ID,
		OwnerUserID:      account.OwnerUserID,
		Listing:          listing,
		AllowedTiers:     []MarketTierOption{},
		IneligibleReason: MarketAccountIneligibleReason(account),
		MarketEnabled:    cfg.Enabled,
		PlanLocked:       account.IsMarketPlanLocked(),
	}
	if listing != nil {
		tiers, err := s.planTierOptions(ctx, account, listing, false)
		if err != nil {
			return nil, err
		}
		view.AllowedTiers = tiers
	}
	return view, nil
}

// planTierOptions: the tiers derived from the listing's plan (plus its
// selected tier when that no longer matches), with the admin-member marks.
// Also fills listing.AllowedGroupIDs with the available ones.
func (s *MarketListingService) planTierOptions(ctx context.Context, account *Account, listing *MarketListing, ownerFacing bool) ([]MarketTierOption, error) {
	listing.AllowedGroupIDs = []int64{}
	if ownerFacing && !IsGroupPlatformUserVisible(account.Platform) {
		return []MarketTierOption{}, nil
	}
	plan := ""
	if listing.Plan != nil {
		plan = *listing.Plan
	}
	if plan == "" && listing.SelectedGroupID == nil {
		return []MarketTierOption{}, nil
	}
	tiers, err := s.repo.ListPlanTierOptions(ctx, plan, account.Platform, listing.SelectedGroupID)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(tiers))
	for _, tier := range tiers {
		ids = append(ids, tier.GroupID)
	}
	members, err := s.repo.ListAdminMemberGroupIDs(ctx, account.ID, ids)
	if err != nil {
		return nil, err
	}
	for i := range tiers {
		tiers[i].Pricing = NormalizeMarketPricing(tiers[i].Pricing)
		tiers[i].AdminMember = slices.Contains(members, tiers[i].GroupID)
		if !MarketTierAllowsAccount(account, tiers[i].Pricing == MarketPricingAsk) {
			// A platform relay cannot be listed in a fixed tier.
			tiers[i].Available = false
		}
		if tiers[i].Available {
			listing.AllowedGroupIDs = append(listing.AllowedGroupIDs, tiers[i].GroupID)
		}
	}
	return tiers, nil
}

// AdminConfigure creates the listing (自用) or changes its plan. A revoked
// listing is re-granted. If the selected tier no longer matches the plan,
// the account is unlisted like a deleted tier, in the same transaction.
func (s *MarketListingService) AdminConfigure(ctx context.Context, adminUserID, accountID int64, plan string) (*AdminMarketListingView, error) {
	return s.AdminConfigureWithLock(ctx, adminUserID, accountID, plan, nil)
}

// AdminConfigureWithLock is AdminConfigure with an optional plan-lock override
// (nil keeps the existing lock state).
func (s *MarketListingService) AdminConfigureWithLock(ctx context.Context, adminUserID, accountID int64, plan string, planLocked *bool) (*AdminMarketListingView, error) {
	if !ValidMarketPlan(plan) {
		return nil, ErrMarketPlanInvalid
	}
	listing, err := s.repo.AdminConfigure(ctx, MarketAdminConfigureParams{
		AccountID:   accountID,
		AdminUserID: adminUserID,
		Plan:        plan,
		PlanLocked:  planLocked,
		Validate: func(account *Account) error {
			if account.OwnerUserID == nil {
				return ErrMarketAccountNoOwner
			}
			if reason := MarketAccountIneligibleReason(account); reason != "" {
				return NewMarketAccountNotEligibleError(reason)
			}
			return nil
		},
	})
	if err != nil {
		return nil, err
	}
	account, err := s.repo.GetAccountFacts(ctx, accountID)
	if err != nil {
		return nil, err
	}
	return s.adminView(ctx, account, listing)
}

// AdminRevoke withdraws the sharing permission (removes the market
// membership and the plan); the history stays.
func (s *MarketListingService) AdminRevoke(ctx context.Context, adminUserID, accountID int64) (*AdminMarketListingView, error) {
	listing, err := s.repo.AdminRevoke(ctx, accountID, adminUserID)
	if err != nil {
		return nil, err
	}
	account, err := s.repo.GetAccountFacts(ctx, accountID)
	if err != nil {
		return nil, err
	}
	return s.adminView(ctx, account, listing)
}

// OwnerGet: only the current owner of a live account (else 404).
func (s *MarketListingService) OwnerGet(ctx context.Context, ownerUserID, accountID int64) (*OwnerMarketView, error) {
	account, err := s.repo.GetOwnedAccountFacts(ctx, ownerUserID, accountID)
	if err != nil {
		return nil, err
	}
	return s.ownerView(ctx, ownerUserID, account)
}

// OwnerSet switches the account to 共享 (listed=true, requires
// market_enabled; groupID 0 = the plan's only tier) or back to 自用
// (listed=false). At most one effective switch per cooldown; a take-back
// while the market is off is always allowed; a request for the current
// state is an idempotent no-op.
func (s *MarketListingService) OwnerSet(ctx context.Context, ownerUserID, accountID, groupID int64, listed bool) (*OwnerMarketView, error) {
	return s.OwnerSetWithAsk(ctx, ownerUserID, accountID, groupID, listed, MarketRateInput{})
}

// OwnerSetWithAsk is OwnerSet with the ask of a free pricing tier: listing
// into an ask tier needs a valid ask (range and grid); the same tier with a
// different ask is an ask change (own interval, no switch cooldown); the
// same tier and ask (or no ask) is idempotent.
func (s *MarketListingService) OwnerSetWithAsk(ctx context.Context, ownerUserID, accountID, groupID int64, listed bool, ask MarketRateInput) (*OwnerMarketView, error) {
	askRate, askOK := ask.parse()
	var beforeWrite, rolledBack, ended func()
	if listed && s.listings != nil {
		// Marked locally only once every check passed (inside the locked
		// transaction, right before the writes); cleared at once on a
		// rollback; otherwise kept until a registry poll that started after
		// the transaction ended.
		var (
			token            uint64
			marked, finished bool
		)
		beforeWrite = func() { token, marked = s.listings.BeginListing(accountID), true }
		rolledBack = func() {
			if marked && !finished {
				finished = true
				s.listings.AbortListing(accountID, token)
			}
		}
		ended = func() {
			if marked && !finished {
				finished = true
				s.listings.EndListing(accountID, token)
			}
		}
		defer ended()
	}
	_, err := s.repo.OwnerSet(ctx, MarketOwnerSetParams{
		BeforeListWrite:   beforeWrite,
		ListingRolledBack: rolledBack,
		OwnerUserID:       ownerUserID,
		AccountID:         accountID,
		GroupID:           groupID,
		Listed:            listed,
		AskRate:           askRate,
		AskSent:           listed && ask.sentValue(),
		AskMalformed:      listed && !askOK,
		Validate: func(account *Account) error {
			if !listed {
				return nil
			}
			if !IsGroupPlatformUserVisible(account.Platform) {
				return ErrGroupPlatformNotUserVisible
			}
			if reason := marketListBlockedReason(account); reason != "" {
				return NewMarketAccountNotEligibleError(reason)
			}
			if reason := marketCapacityReason(account); reason != "" {
				return NewMarketAccountNotEligibleError(reason)
			}
			return nil
		},
	})
	if ended != nil {
		// The transaction is over: from now on the owner path's database
		// check decides (no avoidance while the view is read back).
		ended()
	}
	if err != nil {
		return nil, err
	}
	return s.OwnerGet(ctx, ownerUserID, accountID)
}

// OwnerChangePlan lets the current owner change an unlisted account's declared
// plan kind and derived market plan (subject to platform scope, admin lock, and
// a 24h anti-arbitrage cooldown).
func (s *MarketListingService) OwnerChangePlan(ctx context.Context, ownerUserID, accountID int64, planKind string) (*OwnerMarketView, error) {
	if ownerUserID <= 0 || accountID <= 0 {
		return nil, ErrHostedOwnedAccountNotFound
	}
	if !ValidAnyHostedPlanKind(planKind) {
		return nil, ErrSelfOnboardInvalidInput
	}
	if _, err := s.repo.OwnerChangePlan(ctx, MarketOwnerPlanChangeParams{
		OwnerUserID:   ownerUserID,
		AccountID:     accountID,
		PlanKind:      planKind,
		CooldownHours: DefaultMarketPlanChangeCooldownHours,
	}); err != nil {
		return nil, err
	}
	return s.OwnerGet(ctx, ownerUserID, accountID)
}

func (s *MarketListingService) ownerView(ctx context.Context, ownerUserID int64, account *Account) (*OwnerMarketView, error) {
	cfg, err := s.settings(ctx)
	if err != nil {
		return nil, err
	}
	listing, err := s.repo.GetListing(ctx, account.ID)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	if s.now != nil {
		now = s.now()
	}
	windows := hostedAccountSnapshot(account, now).Windows
	if windows == nil {
		windows = []HostedQuotaWindow{}
	}
	view := &OwnerMarketView{
		AccountID:               account.ID,
		MarketEnabled:           cfg.Enabled,
		Status:                  MarketListingStatusNotConfigured,
		Mode:                    MarketModeSelfUse,
		AllowedTiers:            []MarketTierOption{},
		CooldownHours:           cfg.ModeSwitchCooldownHours,
		UpstreamWindows:         windows,
		UnavailableReasons:      []string{},
		FreePricingEnabled:      cfg.FreePricingEnabled,
		OwnerShareRate:          decimal.NewFromInt(1).Sub(cfg.PlatformCutRate).StringFixed(4),
		PlanLocked:              account.IsMarketPlanLocked(),
		PlanChangeCooldownHours: DefaultMarketPlanChangeCooldownHours,
		AvailablePlanKinds:      []OwnerPlanKindOption{},
	}
	listedInAsk := false
	if listing != nil {
		view.Status = listing.Status
		view.Plan = listing.Plan
		view.SelectedGroupID = listing.SelectedGroupID
		view.Version = listing.Version
		if listing.Status == MarketListingStatusListed {
			view.Mode = MarketModeShared
			if listing.AskRate != nil {
				listedInAsk = true
				view.AskRate = MarketRateString(listing.AskRate)
			}
		}
		if listing.Status != MarketListingStatusRevoked {
			tiers, err := s.planTierOptions(ctx, account, listing, true)
			if err != nil {
				return nil, err
			}
			view.AllowedTiers = tiers
			if listing.Plan != nil && *listing.Plan != "" && IsGroupPlatformUserVisible(account.Platform) && SupportsHostedPlanKindPlatform(account.Platform) {
				activePlans, err := s.repo.ListActiveMarketPlans(ctx, account.Platform, account.IsMarketPlatformRelay())
				if err != nil {
					return nil, err
				}
				activeSet := make(map[string]struct{}, len(activePlans))
				for _, mp := range activePlans {
					activeSet[mp] = struct{}{}
				}
				for _, kind := range HostedPlanKindsForPlatform(account.Platform) {
					mp := MarketPlanForKind(kind)
					if _, ok := activeSet[mp]; ok {
						view.AvailablePlanKinds = append(view.AvailablePlanKinds, OwnerPlanKindOption{
							Kind:       kind,
							MarketPlan: mp,
						})
					}
				}
			}
			nextPlan, err := s.repo.NextOwnerPlanChangeAt(ctx, account.ID, DefaultMarketPlanChangeCooldownHours)
			if err != nil {
				return nil, err
			}
			if nextPlan != nil {
				at := ceilToSecond(*nextPlan)
				view.NextPlanChangeAt = &at
			}
		}
		next, err := s.repo.NextOwnerSwitchAt(ctx, account.ID, cfg.ModeSwitchCooldownHours)
		if err != nil {
			return nil, err
		}
		// With the market off or platform hidden, a shared account can be
		// taken back now: one decision, no cooldown shown.
		platformVisible := IsGroupPlatformUserVisible(account.Platform)
		if next != nil && (listing.Status != MarketListingStatusListed || (cfg.Enabled && platformVisible)) {
			at := ceilToSecond(*next)
			view.NextSwitchAt = &at
		}
		if listedInAsk {
			nextAsk, err := s.repo.NextAskChangeAt(ctx, account.ID, cfg.AskChangeMinIntervalMinutes)
			if err != nil {
				return nil, err
			}
			if nextAsk != nil {
				at := ceilToSecond(*nextAsk)
				view.NextAskChangeAt = &at
			}
			// The statement re-checks the listing itself (owner, status,
			// ask, account state); nil = not a candidate now. A rank of
			// another listing version (changed between the two reads) is
			// not shown next to this view's ask.
			rank, err := s.repo.OwnerAskRank(ctx, ownerUserID, account.ID)
			if err != nil {
				return nil, err
			}
			if rank != nil && rank.Version == listing.Version {
				position, total := rank.Rank, rank.Total
				view.AskRank, view.AskRankTotal = &position, &total
			}
		}
	}
	reasons := view.UnavailableReasons
	if !cfg.Enabled {
		reasons = append(reasons, MarketReasonMarketDisabled)
	}
	switch {
	case listing == nil, listing.Status == MarketListingStatusRevoked:
		reasons = append(reasons, MarketReasonNotConfigured)
	case listing.Plan == nil:
		reasons = append(reasons, MarketReasonNoPlan)
	default:
		available := false
		for _, tier := range view.AllowedTiers {
			// Ask tiers stay visible but are not listable while free
			// pricing is off.
			// A platform relay lists in ask tiers only.
			if tier.Available && !tier.AdminMember && (tier.Pricing != MarketPricingAsk || cfg.FreePricingEnabled) &&
				MarketTierAllowsAccount(account, tier.Pricing == MarketPricingAsk) {
				available = true
				break
			}
		}
		if !available {
			reasons = append(reasons, MarketReasonNoAllowedTier)
		}
	}
	if view.NextSwitchAt != nil {
		reasons = append(reasons, MarketReasonSwitchCooldown)
	}
	if reason := marketListBlockedReason(account); reason != "" {
		reasons = append(reasons, reason)
	}
	if reason := marketCapacityReason(account); reason != "" {
		reasons = append(reasons, reason)
	}
	view.UnavailableReasons = reasons
	view.CanList = len(reasons) == 0
	// A take-back is free while the market is off, the platform is hidden, or
	// from a free pricing tier while free pricing is off.
	view.CanUnlist = view.Mode == MarketModeShared &&
		(view.NextSwitchAt == nil || !cfg.Enabled || !IsGroupPlatformUserVisible(account.Platform) || (listedInAsk && !cfg.FreePricingEnabled))
	view.CanChangePlan = cfg.Enabled &&
		IsGroupPlatformUserVisible(account.Platform) &&
		SupportsHostedPlanKindPlatform(account.Platform) &&
		MarketAccountIneligibleReason(account) == "" &&
		listing != nil &&
		listing.Status == MarketListingStatusUnlisted &&
		listing.Plan != nil && *listing.Plan != "" &&
		!view.PlanLocked &&
		account.OwnerWithdrawRequestedAt == nil &&
		view.NextPlanChangeAt == nil &&
		len(view.AvailablePlanKinds) > 0
	return view, nil
}

// ceilToSecond rounds up to a whole second, so a client that waits until
// the reported time is never refused for a sub-second remainder.
func ceilToSecond(t time.Time) time.Time {
	if r := t.Truncate(time.Second); !r.Equal(t) {
		return r.Add(time.Second).UTC()
	}
	return t.UTC()
}
