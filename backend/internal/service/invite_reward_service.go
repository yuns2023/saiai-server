package service

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/shopspring/decimal"
)

// Invite rewards (邀请返利).
//
// A user who signed up with another user's invitation code
// (users.invited_by_user_id) and whose wallet usage reaches the threshold
// gets the reward amount, and so does the inviter. Per inviter, at most cap
// settlements that count a slot (granted or inviter_inactive) fall into any
// rolling 30 days; past that the settlement is "capped": nobody gets anything
// and nothing is paid later. An inactive / deleted / missing inviter gets
// nothing; the invitee is still paid (inviter_inactive).
//
// Wallet usage = SUM(actual_cost) of the invitee's usage_logs with
// billing_type 0 (balance). It is the visible-log approximation: a charge
// whose log row was lost, or logs past their retention, are not counted, so
// a reward may come later or never. The billing hot path is untouched.
//
// Only invitees created at or after invite_reward_since (stamped by the
// database when the switch is first turned on) are rewarded. Turning the
// switch off pauses settlement; the switch is read again in every
// settlement transaction after the row locks, so at most a transaction
// already past that read completes after the switch is turned off.
//
// One settlement = one READ COMMITTED transaction: per-inviter advisory
// lock → users rows of invitee and inviter (soft-deleted included) locked in
// id order → t = clock_timestamp() → settings, eligibility, spend and slot
// count read again → the invite_rewards row (primary key = invitee, so each
// invitee is settled once, ever) → balances (UserRepository.UpdateBalance,
// a plain increment: a negative balance stays negative minus the reward) and
// their redeem_codes history rows. Caches are invalidated after commit.

const (
	// RedeemTypeInviteReward is the history type of a paid invite reward
	// (status used, used_by the user who got it, value = +amount).
	RedeemTypeInviteReward = domain.RedeemTypeInviteReward

	InviteRewardStatusGranted         = "granted"
	InviteRewardStatusCapped          = "capped"
	InviteRewardStatusInviterInactive = "inviter_inactive"

	inviteRewardAdvisoryLockID int64 = 731_902_608_147
	inviteRewardInterval             = 5 * time.Minute
	inviteRewardBatchLimit           = 200
	inviteRewardRunTimeout           = 2 * time.Minute
	inviteRewardHistoryNote          = "invite reward"
	inviteRewardCacheTimeout         = 5 * time.Second
)

// ErrInviteRewardRecordImmutable: invite_reward history rows are never deleted or expired.
var ErrInviteRewardRecordImmutable = infraerrors.BadRequest("INVITE_REWARD_RECORD_IMMUTABLE", "invite reward records cannot be deleted or expired")

// IsInviteRewardRecordType reports the invite_reward history type.
func IsInviteRewardRecordType(codeType string) bool {
	return codeType == RedeemTypeInviteReward
}

// InviteReward is one invite_rewards row.
type InviteReward struct {
	InviteeUserID       int64
	InviterUserID       int64
	ThresholdUSD        decimal.Decimal
	RewardUSD           decimal.Decimal
	InviterCap          int
	InviteeAmount       decimal.Decimal
	InviterAmount       decimal.Decimal
	InviterStatus       string
	InviteeSpendAtGrant decimal.Decimal
	CreatedAt           time.Time
}

// InviteRewardParty is a users row as read under the settlement lock.
type InviteRewardParty struct {
	ID              int64
	Deleted         bool
	Status          string
	InvitedByUserID *int64
	CreatedAt       time.Time
}

// InviteRewardLock is what LockPair returns. Invitee is nil when the user
// does not exist; Inviter is nil when the inviter row does not exist.
type InviteRewardLock struct {
	InviterUserID int64
	Invitee       *InviteRewardParty
	Inviter       *InviteRewardParty
	Now           time.Time
}

// InviteRewardInviteeInfo is the signed-in user as an invitee.
type InviteRewardInviteeInfo struct {
	InvitedByUserID *int64
	CreatedAt       time.Time
	Status          string
}

// InviteRewardInviterCounts are one inviter's settlements: SlotsUsed counts
// granted + inviter_inactive in the rolling window (what the cap counts);
// Granted* count only granted.
type InviteRewardInviterCounts struct {
	SlotsUsed     int
	GrantedRecent int
	GrantedTotal  int
}

type InviteRewardRepository interface {
	// ListDue returns invitees that may be due, oldest sign-up first, at
	// most limit: invited by a user, active, not deleted, created at or after
	// since, without a reward row, wallet usage ≥ threshold.
	ListDue(ctx context.Context, since time.Time, threshold decimal.Decimal, limit int) ([]int64, error)
	// LockPair runs in the caller's transaction (ctx): per-inviter advisory
	// lock, then the users rows of the invitee and its inviter (soft-deleted
	// included) FOR UPDATE in id order, then the database clock. A user that
	// was not invited by anyone comes back with InviterUserID 0 and no locks.
	LockPair(ctx context.Context, inviteeID int64) (*InviteRewardLock, error)
	// LoadSettings reads the feature's settings rows (in the caller's transaction, if any).
	LoadSettings(ctx context.Context) (map[string]string, error)
	// WalletSpend sums the user's billing_type=0 usage_logs actual_cost.
	WalletSpend(ctx context.Context, userID int64) (decimal.Decimal, error)
	// CountInviterSlots counts the inviter's granted + inviter_inactive rows in (t-30d, t].
	CountInviterSlots(ctx context.Context, inviterID int64, t time.Time) (int, error)
	// InsertReward inserts the row unless the invitee already has one (false).
	InsertReward(ctx context.Context, row *InviteReward) (bool, error)

	// RewardsByInvitees returns the rows of the given invitees.
	RewardsByInvitees(ctx context.Context, inviteeIDs []int64) (map[int64]InviteReward, error)
	// InviteeInfo reads the user's inviter, sign-up time and status.
	InviteeInfo(ctx context.Context, userID int64) (*InviteRewardInviteeInfo, error)
	// InviterCounts reads the inviters' counts at the database clock (inviters
	// without any row are absent).
	InviterCounts(ctx context.Context, inviterIDs []int64) (map[int64]InviteRewardInviterCounts, error)
}

// InviteRewardResult is the outcome of one settlement attempt.
type InviteRewardResult struct {
	// Settled: this call wrote the reward row (and paid what Status says).
	Settled bool
	// Skip: why nothing was written (empty when Settled).
	Skip   string
	Reward *InviteReward
}

type InviteRewardService struct {
	db             *sql.DB
	entClient      *dbent.Client
	repo           InviteRewardRepository
	userRepo       UserRepository
	redeemCodeRepo RedeemCodeRepository
	authCache      APIKeyAuthCacheInvalidator
	billingCache   *BillingCacheService

	interval time.Duration
	stopCh   chan struct{}
	stopOnce sync.Once
	wg       sync.WaitGroup
}

func NewInviteRewardService(db *sql.DB, entClient *dbent.Client, repo InviteRewardRepository, userRepo UserRepository,
	redeemCodeRepo RedeemCodeRepository, authCache APIKeyAuthCacheInvalidator, billingCache *BillingCacheService) *InviteRewardService {
	return &InviteRewardService{
		db: db, entClient: entClient, repo: repo, userRepo: userRepo, redeemCodeRepo: redeemCodeRepo,
		authCache: authCache, billingCache: billingCache,
		interval: inviteRewardInterval, stopCh: make(chan struct{}),
	}
}

// Start runs a pass every interval (the first right away).
func (s *InviteRewardService) Start() {
	if s == nil || s.db == nil || s.repo == nil || s.interval <= 0 {
		return
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		ticker := time.NewTicker(s.interval)
		defer ticker.Stop()
		s.runOnce()
		for {
			select {
			case <-ticker.C:
				s.runOnce()
			case <-s.stopCh:
				return
			}
		}
	}()
}

func (s *InviteRewardService) Stop() {
	if s == nil {
		return
	}
	s.stopOnce.Do(func() { close(s.stopCh) })
	s.wg.Wait()
}

func (s *InviteRewardService) runOnce() {
	ctx, cancel := context.WithTimeout(context.Background(), inviteRewardRunTimeout)
	defer cancel()
	// One instance per pass; a pass that cannot get the lock is skipped.
	release, ok := tryAcquireDBAdvisoryLock(ctx, s.db, "invite_reward", inviteRewardAdvisoryLockID)
	if !ok {
		return
	}
	defer release()
	settled, err := s.RunPass(ctx)
	if err != nil {
		logger.LegacyPrintf("service.invite_reward", "[InviteReward] pass failed: %v", err)
	}
	if settled > 0 {
		logger.LegacyPrintf("service.invite_reward", "[InviteReward] settled %d invitees", settled)
	}
}

// RunPass settles up to inviteRewardBatchLimit due invitees. A failure on
// one invitee is logged and the pass goes on.
func (s *InviteRewardService) RunPass(ctx context.Context) (int, error) {
	values, err := s.repo.LoadSettings(ctx)
	if err != nil {
		return 0, err
	}
	cfg := ParseInviteRewardSettings(values)
	if !cfg.Enabled || cfg.Since == nil {
		return 0, nil
	}
	ids, err := s.repo.ListDue(ctx, *cfg.Since, cfg.ThresholdUSD, inviteRewardBatchLimit)
	if err != nil {
		return 0, err
	}
	settled := 0
	for _, id := range ids {
		if ctx.Err() != nil {
			return settled, ctx.Err()
		}
		res, err := s.Settle(ctx, id)
		if err != nil {
			logger.LegacyPrintf("service.invite_reward", "[InviteReward] settle failed: invitee=%d err=%v", id, err)
			continue
		}
		if res.Settled {
			settled++
		}
	}
	return settled, nil
}

// Settle settles one invitee if it is due (see the package comment for the
// order of the steps). Safe to call concurrently and repeatedly.
func (s *InviteRewardService) Settle(ctx context.Context, inviteeID int64) (*InviteRewardResult, error) {
	tx, err := s.entClient.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, fmt.Errorf("begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	txCtx := dbent.NewTxContext(ctx, tx)

	lock, err := s.repo.LockPair(txCtx, inviteeID)
	if err != nil {
		return nil, fmt.Errorf("lock users: invitee=%d: %w", inviteeID, err)
	}
	skip := func(reason string) (*InviteRewardResult, error) { return &InviteRewardResult{Skip: reason}, nil }
	if lock.InviterUserID == 0 || lock.Invitee == nil {
		return skip("not_invited")
	}
	invitee := lock.Invitee
	if lock.InviterUserID == inviteeID || invitee.InvitedByUserID == nil || *invitee.InvitedByUserID != lock.InviterUserID {
		return skip("not_invited")
	}
	values, err := s.repo.LoadSettings(txCtx)
	if err != nil {
		return nil, fmt.Errorf("load settings: %w", err)
	}
	cfg := ParseInviteRewardSettings(values)
	if !cfg.Enabled || cfg.Since == nil {
		return skip("disabled")
	}
	if invitee.CreatedAt.Before(*cfg.Since) {
		return skip("before_since")
	}
	// An inactive invitee is not settled now (no row): it is looked at again
	// once it is active.
	if invitee.Deleted || invitee.Status != StatusActive {
		return skip("invitee_inactive")
	}
	spend, err := s.repo.WalletSpend(txCtx, inviteeID)
	if err != nil {
		return nil, fmt.Errorf("wallet spend: %w", err)
	}
	if spend.LessThan(cfg.ThresholdUSD) {
		return skip("below_threshold")
	}
	slots, err := s.repo.CountInviterSlots(txCtx, lock.InviterUserID, lock.Now)
	if err != nil {
		return nil, fmt.Errorf("count inviter slots: %w", err)
	}

	row := &InviteReward{
		InviteeUserID:       inviteeID,
		InviterUserID:       lock.InviterUserID,
		ThresholdUSD:        cfg.ThresholdUSD,
		RewardUSD:           cfg.AmountUSD,
		InviterCap:          cfg.InviterCap,
		InviteeSpendAtGrant: spend,
		CreatedAt:           lock.Now,
		InviteeAmount:       decimal.Zero,
		InviterAmount:       decimal.Zero,
	}
	inviter := lock.Inviter
	switch {
	// The cap first: a full window means nobody is paid, whatever the inviter's state.
	case slots >= cfg.InviterCap:
		row.InviterStatus = InviteRewardStatusCapped
	case inviter == nil || inviter.Deleted || inviter.Status != StatusActive:
		row.InviterStatus = InviteRewardStatusInviterInactive
		row.InviteeAmount = cfg.AmountUSD
	default:
		row.InviterStatus = InviteRewardStatusGranted
		row.InviteeAmount = cfg.AmountUSD
		row.InviterAmount = cfg.AmountUSD
	}

	inserted, err := s.repo.InsertReward(txCtx, row)
	if err != nil {
		return nil, fmt.Errorf("insert reward: %w", err)
	}
	if !inserted {
		return skip("already_settled")
	}
	var paid []int64
	for _, p := range []struct {
		userID int64
		amount decimal.Decimal
	}{{inviteeID, row.InviteeAmount}, {lock.InviterUserID, row.InviterAmount}} {
		if !p.amount.IsPositive() {
			continue
		}
		if err := s.credit(txCtx, p.userID, p.amount, lock.Now); err != nil {
			return nil, err
		}
		paid = append(paid, p.userID)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit: %w", err)
	}
	for _, id := range paid {
		s.invalidate(ctx, id)
	}
	return &InviteRewardResult{Settled: true, Reward: row}, nil
}

// credit adds the amount to the balance and writes its history row, both in
// the caller's transaction.
func (s *InviteRewardService) credit(txCtx context.Context, userID int64, amount decimal.Decimal, at time.Time) error {
	value := amount.InexactFloat64()
	if err := s.userRepo.UpdateBalance(txCtx, userID, value); err != nil {
		return fmt.Errorf("add balance: user=%d: %w", userID, err)
	}
	code, err := GenerateRedeemCode()
	if err != nil {
		return fmt.Errorf("generate history code: %w", err)
	}
	usedAt := at
	if err := s.redeemCodeRepo.Create(txCtx, &RedeemCode{
		Code:   code,
		Type:   RedeemTypeInviteReward,
		Value:  value,
		Status: StatusUsed,
		UsedBy: &userID,
		UsedAt: &usedAt,
		// Never the other party's id: the history is shown to the user.
		Notes: inviteRewardHistoryNote,
	}); err != nil {
		return fmt.Errorf("insert history: user=%d: %w", userID, err)
	}
	return nil
}

// invalidate drops the cached balance after commit; a failure is only logged
// (the cache expires on its own).
func (s *InviteRewardService) invalidate(ctx context.Context, userID int64) {
	// After the commit: a cancelled round must not skip it, so each call has
	// its own deadline instead of the round's cancellation.
	if s.authCache != nil {
		authCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), inviteRewardCacheTimeout)
		s.authCache.InvalidateAuthCacheByUserID(authCtx, userID)
		cancel()
	}
	if s.billingCache != nil {
		cacheCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), inviteRewardCacheTimeout)
		defer cancel()
		if err := s.billingCache.InvalidateUserBalance(cacheCtx, userID); err != nil {
			logger.LegacyPrintf("service.invite_reward", "[InviteReward] invalidate balance cache failed: user=%d err=%v", userID, err)
		}
	}
}

// Reward states shown to users. Per invitation code (the inviter's view):
// pending (counted, switch on) / paused (would count, switch off for now) /
// granted / capped / inviter_inactive / not_applicable (never counts: signed
// up before the start, the switch was never on, or the account is gone).
// The signed-in user as an invitee: none / pending / paused / paid / capped.
const (
	InviteRewardViewPending       = "pending"
	InviteRewardViewPaused        = "paused"
	InviteRewardViewNotApplicable = "not_applicable"
	InviteRewardViewNone          = "none"
	InviteRewardViewPaid          = "paid"
)

// InviteRewardOverview is the reward block of GET /invites. Amounts have at
// most two decimals, so float64 carries them exactly.
type InviteRewardOverview struct {
	Enabled      bool    `json:"enabled"`
	AmountUSD    float64 `json:"amount_usd"`
	ThresholdUSD float64 `json:"threshold_usd"`
	InviterCap   int     `json:"inviter_cap"`
	WindowDays   int     `json:"window_days"`
	// SlotsUsed: the signed-in user's settlements as an inviter that count
	// against the cap in the rolling window (granted + inviter_inactive);
	// Granted30d / GrantedTotal: rewards the user actually received as an
	// inviter in the window / ever.
	SlotsUsed    int `json:"slots_used"`
	Granted30d   int `json:"granted_30d"`
	GrantedTotal int `json:"granted_total"`
	// Mine: the signed-in user as an invitee (none | pending | paused | paid | capped).
	Mine string `json:"mine"`
	// MySpentUSD: wallet usage counted so far, rounded down to the cent
	// ($0.499 is $0.49, never $0.50), only while Mine is pending or paused.
	MySpentUSD *float64 `json:"my_spent_usd,omitempty"`
}

// Overview builds the reward block for the signed-in user and sets the
// RewardStatus of each listed code.
func (s *InviteRewardService) Overview(ctx context.Context, userID int64, codes []UserInviteCode) (*InviteRewardOverview, error) {
	values, err := s.repo.LoadSettings(ctx)
	if err != nil {
		return nil, err
	}
	cfg := ParseInviteRewardSettings(values)
	// Counts at all: signed up at or after the start (no start = never turned
	// on, so whoever exists now signed up before any start). Pending only while
	// the switch is on; switched off, the same sign-up is "paused".
	counts := func(createdAt time.Time) bool { return cfg.Since != nil && !createdAt.Before(*cfg.Since) }
	waiting := func(createdAt time.Time) string {
		if !counts(createdAt) {
			return ""
		}
		if cfg.Enabled {
			return InviteRewardViewPending
		}
		return InviteRewardViewPaused
	}

	out := &InviteRewardOverview{
		Enabled:      cfg.Enabled,
		AmountUSD:    cfg.AmountUSD.InexactFloat64(),
		ThresholdUSD: cfg.ThresholdUSD.InexactFloat64(),
		InviterCap:   cfg.InviterCap,
		WindowDays:   InviteRewardWindowDays,
		Mine:         InviteRewardViewNone,
	}
	inviter, err := s.repo.InviterCounts(ctx, []int64{userID})
	if err != nil {
		return nil, err
	}
	out.SlotsUsed, out.Granted30d, out.GrantedTotal = inviter[userID].SlotsUsed, inviter[userID].GrantedRecent, inviter[userID].GrantedTotal

	ids := []int64{userID}
	for i := range codes {
		if codes[i].InviteeUserID > 0 {
			ids = append(ids, codes[i].InviteeUserID)
		}
	}
	rows, err := s.repo.RewardsByInvitees(ctx, ids)
	if err != nil {
		return nil, err
	}

	if mine, ok := rows[userID]; ok {
		if mine.InviterStatus == InviteRewardStatusCapped {
			out.Mine = InviteRewardStatusCapped
		} else {
			out.Mine = InviteRewardViewPaid
		}
	} else {
		info, err := s.repo.InviteeInfo(ctx, userID)
		if err != nil {
			return nil, err
		}
		if info != nil && info.InvitedByUserID != nil && info.Status == StatusActive {
			if state := waiting(info.CreatedAt); state != "" {
				out.Mine = state
				spend, err := s.repo.WalletSpend(ctx, userID)
				if err != nil {
					return nil, err
				}
				v := spend.Truncate(2).InexactFloat64()
				out.MySpentUSD = &v
			}
		}
	}

	for i := range codes {
		c := &codes[i]
		if c.Status != StatusUsed || c.InviteeUserID == 0 {
			continue
		}
		if row, ok := rows[c.InviteeUserID]; ok {
			c.RewardStatus = row.InviterStatus
			continue
		}
		c.RewardStatus = InviteRewardViewNotApplicable
		if !c.InviteeDeleted {
			if state := waiting(c.InviteeCreatedAt); state != "" {
				c.RewardStatus = state
			}
		}
	}
	return out, nil
}

// InviterCounts is used by admin views ("rewards granted in 30 days / in total").
func (s *InviteRewardService) InviterCounts(ctx context.Context, inviterIDs []int64) (map[int64]InviteRewardInviterCounts, error) {
	if len(inviterIDs) == 0 {
		return map[int64]InviteRewardInviterCounts{}, nil
	}
	return s.repo.InviterCounts(ctx, inviterIDs)
}
