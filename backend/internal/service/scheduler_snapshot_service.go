package service

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
)

var (
	ErrSchedulerCacheNotReady   = errors.New("scheduler cache not ready")
	ErrSchedulerFallbackLimited = errors.New("scheduler db fallback limited")
)

const outboxEventTimeout = 2 * time.Minute

type SchedulerSnapshotService struct {
	cache         SchedulerCache
	outboxRepo    SchedulerOutboxRepository
	accountRepo   AccountRepository
	groupRepo     GroupRepository
	cfg           *config.Config
	stopCh        chan struct{}
	stopOnce      sync.Once
	wg            sync.WaitGroup
	fallbackLimit *fallbackLimiter
	lagMu         sync.Mutex
	lagFailures   int
	// pendingBuckets: rebuilds that met the bucket lock or failed to publish
	// (see rebuildBucket).
	pendingMu      sync.Mutex
	pendingBuckets map[string]SchedulerBucket
}

func NewSchedulerSnapshotService(
	cache SchedulerCache,
	outboxRepo SchedulerOutboxRepository,
	accountRepo AccountRepository,
	groupRepo GroupRepository,
	cfg *config.Config,
) *SchedulerSnapshotService {
	maxQPS := 0
	if cfg != nil {
		maxQPS = cfg.Gateway.Scheduling.DbFallbackMaxQPS
	}
	return &SchedulerSnapshotService{
		cache:         cache,
		outboxRepo:    outboxRepo,
		accountRepo:   accountRepo,
		groupRepo:     groupRepo,
		cfg:           cfg,
		stopCh:        make(chan struct{}),
		fallbackLimit: newFallbackLimiter(maxQPS),
	}
}

func (s *SchedulerSnapshotService) Start() {
	if s == nil || s.cache == nil {
		return
	}

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.runInitialRebuild()
	}()

	interval := s.outboxPollInterval()
	if s.outboxRepo != nil && interval > 0 {
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.runOutboxWorker(interval)
		}()
	}

	fullInterval := s.fullRebuildInterval()
	if fullInterval > 0 {
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.runFullRebuildWorker(fullInterval)
		}()
	}
}

func (s *SchedulerSnapshotService) Stop() {
	if s == nil {
		return
	}
	s.stopOnce.Do(func() {
		close(s.stopCh)
	})
	s.wg.Wait()
}

func (s *SchedulerSnapshotService) ListSchedulableAccounts(ctx context.Context, groupID *int64, platform string, hasForcePlatform bool) ([]Account, bool, error) {
	useMixed := platform == PlatformAnthropic && !hasForcePlatform
	// A retired or unknown platform has no bucket: an old Redis bucket of a
	// retired platform (written before the platform was removed, or by an
	// older replica) is never read. Antigravity has buckets only while its
	// scheduling switch is on.
	if err := validateSnapshotPlatform(platform); err != nil {
		return nil, useMixed, err
	}
	mode := s.resolveMode(platform, hasForcePlatform)
	bucket := s.bucketFor(groupID, platform, mode)

	if s.cache != nil {
		cached, hit, err := s.cache.GetSnapshot(ctx, bucket)
		if err != nil {
			logger.LegacyPrintf("service.scheduler_snapshot", "[Scheduler] cache read failed: bucket=%s err=%v", bucket.String(), err)
		} else if hit {
			// A bucket written by an older replica may still hold accounts
			// of a retired platform (e.g. mixed-scheduled antigravity
			// accounts in an Anthropic bucket): they are dropped. A bucket
			// that held only such accounts is treated as a miss, so the
			// database fallback below rebuilds it instead of reporting
			// "no accounts".
			accounts, dropped := derefSupportedAccounts(cached, platform)
			if dropped == 0 || len(accounts) > 0 {
				if s.isRunModeSimple() {
					// A stale global bucket may still hold self-onboarded accounts.
					accounts = withoutSelfOnboarded(accounts)
				}
				return accounts, useMixed, nil
			}
			logger.LegacyPrintf("service.scheduler_snapshot", "[Scheduler] cached bucket held only retired-platform accounts, treating as miss: bucket=%s dropped=%d", bucket.String(), dropped)
		}
	}

	if err := s.guardFallback(ctx); err != nil {
		return nil, useMixed, err
	}

	fallbackCtx, cancel := s.withFallbackTimeout(ctx)
	defer cancel()

	accounts, err := s.loadAccountsFromDB(fallbackCtx, bucket, useMixed)
	if err != nil {
		return nil, useMixed, err
	}

	if s.cache != nil {
		if err := s.cache.SetSnapshot(fallbackCtx, bucket, accounts); err != nil {
			logger.LegacyPrintf("service.scheduler_snapshot", "[Scheduler] cache write failed: bucket=%s err=%v", bucket.String(), err)
		}
	}

	return accounts, useMixed, nil
}

func (s *SchedulerSnapshotService) GetAccount(ctx context.Context, accountID int64) (*Account, error) {
	if accountID <= 0 {
		return nil, nil
	}
	if s.cache != nil {
		account, err := s.cache.GetAccount(ctx, accountID)
		if err != nil {
			logger.LegacyPrintf("service.scheduler_snapshot", "[Scheduler] account cache read failed: id=%d err=%v", accountID, err)
		} else if account != nil {
			return refuseUnsupportedPlatformAccount(account)
		}
	}

	if err := s.guardFallback(ctx); err != nil {
		return nil, err
	}
	fallbackCtx, cancel := s.withFallbackTimeout(ctx)
	defer cancel()
	account, err := s.accountRepo.GetByID(fallbackCtx, accountID)
	if err != nil || account == nil {
		return account, err
	}
	return refuseUnsupportedPlatformAccount(account)
}

// GetAntigravityAccount fetches an account by ID for the dedicated Antigravity
// gateway (cache-first with DB fallback). It enforces Type == oauth and
// snapshotAccountAllowed(PlatformAntigravity, account) and never widens
// GetAccount(), which stays Claude/OpenAI only.
func (s *SchedulerSnapshotService) GetAntigravityAccount(ctx context.Context, accountID int64) (*Account, error) {
	if accountID <= 0 {
		return nil, nil
	}
	if !domain.AntigravitySchedulingEnabled() {
		return nil, ErrPlatformRetired
	}
	if s.cache != nil {
		account, err := s.cache.GetAccount(ctx, accountID)
		if err != nil {
			logger.LegacyPrintf("service.scheduler_snapshot", "[Scheduler] antigravity account cache read failed: id=%d err=%v", accountID, err)
		} else if account != nil {
			return refuseInvalidAntigravitySnapshotAccount(account)
		}
	}

	if err := s.guardFallback(ctx); err != nil {
		return nil, err
	}
	fallbackCtx, cancel := s.withFallbackTimeout(ctx)
	defer cancel()
	account, err := s.accountRepo.GetByID(fallbackCtx, accountID)
	if err != nil || account == nil {
		return account, err
	}
	return refuseInvalidAntigravitySnapshotAccount(account)
}

func refuseInvalidAntigravitySnapshotAccount(account *Account) (*Account, error) {
	if account == nil || account.Type != AccountTypeOAuth || !snapshotAccountAllowed(PlatformAntigravity, account) {
		return nil, ErrAntigravityAccountNotManageable
	}
	return account, nil
}

// GetGrokAccount fetches an account by ID for the dedicated Grok gateway
// (cache-first with DB fallback). It enforces Type == oauth and
// snapshotAccountAllowed(PlatformGrok, account) and never widens GetAccount().
func (s *SchedulerSnapshotService) GetGrokAccount(ctx context.Context, accountID int64) (*Account, error) {
	if accountID <= 0 {
		return nil, nil
	}
	if !domain.GrokSchedulingEnabled() {
		return nil, ErrPlatformUnsupported
	}
	if s.cache != nil {
		account, err := s.cache.GetAccount(ctx, accountID)
		if err != nil {
			logger.LegacyPrintf("service.scheduler_snapshot", "[Scheduler] grok account cache read failed: id=%d err=%v", accountID, err)
		} else if account != nil {
			return refuseInvalidGrokSnapshotAccount(account)
		}
	}

	if err := s.guardFallback(ctx); err != nil {
		return nil, err
	}
	fallbackCtx, cancel := s.withFallbackTimeout(ctx)
	defer cancel()
	account, err := s.accountRepo.GetByID(fallbackCtx, accountID)
	if err != nil || account == nil {
		return account, err
	}
	return refuseInvalidGrokSnapshotAccount(account)
}

func refuseInvalidGrokSnapshotAccount(account *Account) (*Account, error) {
	if account == nil || account.Type != AccountTypeOAuth || !snapshotAccountAllowed(PlatformGrok, account) {
		return nil, ErrGrokAccountNotManageable
	}
	return account, nil
}

// refuseUnsupportedPlatformAccount refuses an account (cached or read from
// the database, e.g. a sticky session binding) whose platform is retired or
// unknown, so it is never scheduled. Antigravity accounts are refused here
// too, marked or not and whatever the switches say: every caller of
// GetAccount is a Claude/OpenAI path. The Antigravity entry (PR-G3) gets its
// own getter using snapshotAccountAllowed.
func refuseUnsupportedPlatformAccount(account *Account) (*Account, error) {
	if err := ValidateSupportedPlatform(account.Platform); err != nil {
		return nil, err
	}
	return account, nil
}

// UpdateAccountInCache 立即更新 Redis 中单个账号的数据（用于模型限流后立即生效）
func (s *SchedulerSnapshotService) UpdateAccountInCache(ctx context.Context, account *Account) error {
	if s.cache == nil || account == nil {
		return nil
	}
	return s.cache.SetAccount(ctx, account)
}

func (s *SchedulerSnapshotService) runInitialRebuild() {
	if s.cache == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	buckets, err := s.cache.ListBuckets(ctx)
	if err != nil {
		logger.LegacyPrintf("service.scheduler_snapshot", "[Scheduler] list buckets failed: %v", err)
	}
	if len(buckets) == 0 {
		buckets, err = s.defaultBuckets(ctx)
		if err != nil {
			logger.LegacyPrintf("service.scheduler_snapshot", "[Scheduler] default buckets failed: %v", err)
			return
		}
	}
	buckets = s.mergeAntigravityBuckets(ctx, buckets)
	buckets = s.mergeGrokBuckets(ctx, buckets)
	if err := s.rebuildBuckets(ctx, buckets, "startup"); err != nil {
		logger.LegacyPrintf("service.scheduler_snapshot", "[Scheduler] rebuild startup failed: %v", err)
	}
}

func (s *SchedulerSnapshotService) runOutboxWorker(interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	s.pollOutbox()
	for {
		select {
		case <-ticker.C:
			s.pollOutbox()
			s.rebuildPendingBuckets()
		case <-s.stopCh:
			return
		}
	}
}

func (s *SchedulerSnapshotService) runFullRebuildWorker(interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			if err := s.triggerFullRebuild("interval"); err != nil {
				logger.LegacyPrintf("service.scheduler_snapshot", "[Scheduler] full rebuild failed: %v", err)
			}
		case <-s.stopCh:
			return
		}
	}
}

func (s *SchedulerSnapshotService) pollOutbox() {
	if s.outboxRepo == nil || s.cache == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	watermark, err := s.cache.GetOutboxWatermark(ctx)
	if err != nil {
		logger.LegacyPrintf("service.scheduler_snapshot", "[Scheduler] outbox watermark read failed: %v", err)
		return
	}

	events, err := s.outboxRepo.ListAfter(ctx, watermark, 200)
	if err != nil {
		logger.LegacyPrintf("service.scheduler_snapshot", "[Scheduler] outbox poll failed: %v", err)
		return
	}
	if len(events) == 0 {
		return
	}

	watermarkForCheck := watermark
	for _, event := range events {
		eventCtx, cancel := context.WithTimeout(context.Background(), outboxEventTimeout)
		err := s.handleOutboxEvent(eventCtx, event)
		cancel()
		if err != nil {
			logger.LegacyPrintf("service.scheduler_snapshot", "[Scheduler] outbox handle failed: id=%d type=%s err=%v", event.ID, event.EventType, err)
			return
		}
	}

	lastID := events[len(events)-1].ID
	if err := s.cache.SetOutboxWatermark(ctx, lastID); err != nil {
		logger.LegacyPrintf("service.scheduler_snapshot", "[Scheduler] outbox watermark write failed: %v", err)
	} else {
		watermarkForCheck = lastID
	}

	s.checkOutboxLag(ctx, events[0], watermarkForCheck)
}

func (s *SchedulerSnapshotService) markBucketPending(bucket SchedulerBucket) {
	s.pendingMu.Lock()
	defer s.pendingMu.Unlock()
	if s.pendingBuckets == nil {
		s.pendingBuckets = make(map[string]SchedulerBucket)
	}
	s.pendingBuckets[bucket.String()] = bucket
}

func (s *SchedulerSnapshotService) clearBucketPending(bucket SchedulerBucket) {
	s.pendingMu.Lock()
	defer s.pendingMu.Unlock()
	delete(s.pendingBuckets, bucket.String())
}

// rebuildPendingBuckets retries the buckets whose rebuild met the lock or
// failed to publish (one SETNX per pending bucket per poll; still busy =
// stays pending). In-memory only: a restart runs the startup rebuild instead.
func (s *SchedulerSnapshotService) rebuildPendingBuckets() {
	s.pendingMu.Lock()
	buckets := make([]SchedulerBucket, 0, len(s.pendingBuckets))
	for _, bucket := range s.pendingBuckets {
		buckets = append(buckets, bucket)
	}
	s.pendingMu.Unlock()
	if len(buckets) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), outboxEventTimeout)
	defer cancel()
	if err := s.rebuildBuckets(ctx, buckets, "pending"); err != nil {
		logger.LegacyPrintf("service.scheduler_snapshot", "[Scheduler] pending rebuild failed: %v", err)
	}
}

func (s *SchedulerSnapshotService) handleOutboxEvent(ctx context.Context, event SchedulerOutboxEvent) error {
	switch event.EventType {
	case SchedulerOutboxEventAccountLastUsed:
		return s.handleLastUsedEvent(ctx, event.Payload)
	case SchedulerOutboxEventAccountBulkChanged:
		return s.handleBulkAccountEvent(ctx, event.Payload)
	case SchedulerOutboxEventAccountGroupsChanged:
		return s.handleAccountEvent(ctx, event.AccountID, event.Payload)
	case SchedulerOutboxEventAccountChanged:
		return s.handleAccountEvent(ctx, event.AccountID, event.Payload)
	case SchedulerOutboxEventGroupChanged:
		return s.handleGroupEvent(ctx, event.GroupID)
	case SchedulerOutboxEventFullRebuild:
		return s.triggerFullRebuild("outbox")
	default:
		return nil
	}
}

func (s *SchedulerSnapshotService) handleLastUsedEvent(ctx context.Context, payload map[string]any) error {
	if s.cache == nil || payload == nil {
		return nil
	}
	raw, ok := payload["last_used"].(map[string]any)
	if !ok || len(raw) == 0 {
		return nil
	}
	updates := make(map[int64]time.Time, len(raw))
	for key, value := range raw {
		id, err := strconv.ParseInt(key, 10, 64)
		if err != nil || id <= 0 {
			continue
		}
		sec, ok := toInt64(value)
		if !ok || sec <= 0 {
			continue
		}
		updates[id] = time.Unix(sec, 0)
	}
	if len(updates) == 0 {
		return nil
	}
	return s.cache.UpdateLastUsed(ctx, updates)
}

func (s *SchedulerSnapshotService) handleBulkAccountEvent(ctx context.Context, payload map[string]any) error {
	if payload == nil {
		return nil
	}
	if s.accountRepo == nil {
		return nil
	}

	rawIDs := parseInt64Slice(payload["account_ids"])
	if len(rawIDs) == 0 {
		return nil
	}

	ids := make([]int64, 0, len(rawIDs))
	seen := make(map[int64]struct{}, len(rawIDs))
	for _, id := range rawIDs {
		if id <= 0 {
			continue
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return nil
	}

	preloadGroupIDs := parseInt64Slice(payload["group_ids"])
	accounts, err := s.accountRepo.GetByIDs(ctx, ids)
	if err != nil {
		return err
	}

	// The cached copies before this event: market tiers (and admin groups)
	// the accounts left must be rebuilt too.
	previous := make(map[int64]*Account, len(ids))
	for _, id := range ids {
		previous[id] = s.previousCachedAccount(ctx, id)
	}

	found := make(map[int64]struct{}, len(accounts))
	rebuildGroupIDs := append([]int64(nil), preloadGroupIDs...)

	for _, account := range accounts {
		if account == nil || account.ID <= 0 {
			continue
		}
		found[account.ID] = struct{}{}
		if s.cache != nil {
			if err := s.cache.SetAccount(ctx, account); err != nil {
				return err
			}
		}
		rebuildGroupIDs = append(rebuildGroupIDs, s.accountEventGroupIDs(nil, account, previous[account.ID])...)
	}

	if s.cache != nil {
		for _, id := range ids {
			if _, ok := found[id]; ok {
				continue
			}
			if err := s.cache.DeleteAccount(ctx, id); err != nil {
				return err
			}
			rebuildGroupIDs = append(rebuildGroupIDs, s.accountEventGroupIDs(nil, nil, previous[id])...)
		}
	}
	return s.rebuildByGroupIDs(ctx, rebuildGroupIDs, "account_bulk_change")
}

func (s *SchedulerSnapshotService) handleAccountEvent(ctx context.Context, accountID *int64, payload map[string]any) error {
	if accountID == nil || *accountID <= 0 {
		return nil
	}
	if s.accountRepo == nil {
		return nil
	}

	var groupIDs []int64
	if payload != nil {
		groupIDs = parseInt64Slice(payload["group_ids"])
	}

	account, err := s.accountRepo.GetByID(ctx, *accountID)
	if err != nil {
		if errors.Is(err, ErrAccountNotFound) {
			previous := s.previousCachedAccount(ctx, *accountID)
			if s.cache != nil {
				if err := s.cache.DeleteAccount(ctx, *accountID); err != nil {
					return err
				}
			}
			return s.rebuildByGroupIDs(ctx, s.accountEventGroupIDs(groupIDs, nil, previous), "account_miss")
		}
		return err
	}
	previous := s.previousCachedAccount(ctx, *accountID)
	if s.cache != nil {
		if err := s.cache.SetAccount(ctx, account); err != nil {
			return err
		}
	}
	return s.rebuildByAccount(ctx, account, s.accountEventGroupIDs(groupIDs, account, previous), "account_change")
}

// previousCachedAccount is the cached copy before an account event is
// applied (nil when absent or unreadable: the event then rebuilds the
// fresh copy's groups only, as before).
func (s *SchedulerSnapshotService) previousCachedAccount(ctx context.Context, accountID int64) *Account {
	if s.cache == nil || s.isRunModeSimple() {
		// Simple mode rebuilds its single global bucket only.
		return nil
	}
	account, err := s.cache.GetAccount(ctx, accountID)
	if err != nil {
		logger.LegacyPrintf("service.scheduler_snapshot", "[Scheduler] previous account read failed: id=%d err=%v", accountID, err)
		return nil
	}
	return account
}

// accountEventGroupIDs is the bucket group set an account event rebuilds.
// Admin part as before: the event's explicit group ids, else the account's
// admin groups (plus the previous cached copy's), else the ungrouped bucket
// 0. Market part, always: every market tier the account is listed in now or
// was listed in per the previous cached copy, so a listed account that turns
// (un)schedulable, changes or leaves a tier is reflected in the tier bucket
// without waiting for a full rebuild. Simple run mode keeps its single
// global bucket.
func (s *SchedulerSnapshotService) accountEventGroupIDs(explicit []int64, current, previous *Account) []int64 {
	if s.isRunModeSimple() {
		return []int64{0}
	}
	ids := append([]int64(nil), explicit...)
	if len(explicit) == 0 {
		if current == nil || len(current.GroupIDs) == 0 {
			ids = append(ids, 0)
		}
		if current != nil {
			ids = append(ids, current.GroupIDs...)
		}
		if previous != nil {
			ids = append(ids, previous.GroupIDs...)
		}
	}
	for _, account := range []*Account{current, previous} {
		if account != nil {
			ids = append(ids, account.MarketGroupIDs...)
		}
	}
	return ids
}

func (s *SchedulerSnapshotService) handleGroupEvent(ctx context.Context, groupID *int64) error {
	if groupID == nil || *groupID <= 0 {
		return nil
	}
	groupIDs := []int64{*groupID}
	return s.rebuildByGroupIDs(ctx, groupIDs, "group_change")
}

func (s *SchedulerSnapshotService) rebuildByAccount(ctx context.Context, account *Account, groupIDs []int64, reason string) error {
	if account == nil {
		return nil
	}
	if !isSnapshotPlatform(account.Platform) {
		return nil
	}
	groupIDs = s.normalizeGroupIDs(groupIDs)
	if len(groupIDs) == 0 {
		return nil
	}

	var firstErr error
	if err := s.rebuildBucketsForPlatform(ctx, account.Platform, groupIDs, reason); err != nil && firstErr == nil {
		firstErr = err
	}
	return firstErr
}

func (s *SchedulerSnapshotService) rebuildByGroupIDs(ctx context.Context, groupIDs []int64, reason string) error {
	groupIDs = s.normalizeGroupIDs(groupIDs)
	if len(groupIDs) == 0 {
		return nil
	}
	platforms := []string{PlatformAnthropic, PlatformOpenAI}
	if isSnapshotPlatform(PlatformAntigravity) {
		platforms = append(platforms, PlatformAntigravity)
	}
	if isSnapshotPlatform(PlatformGrok) {
		platforms = append(platforms, PlatformGrok)
	}
	var firstErr error
	for _, platform := range platforms {
		if err := s.rebuildBucketsForPlatform(ctx, platform, groupIDs, reason); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (s *SchedulerSnapshotService) rebuildBucketsForPlatform(ctx context.Context, platform string, groupIDs []int64, reason string) error {
	if !isSnapshotPlatform(platform) {
		return nil
	}
	var firstErr error
	for _, gid := range groupIDs {
		if err := s.rebuildBucket(ctx, SchedulerBucket{GroupID: gid, Platform: platform, Mode: SchedulerModeSingle}, reason); err != nil && firstErr == nil {
			firstErr = err
		}
		if err := s.rebuildBucket(ctx, SchedulerBucket{GroupID: gid, Platform: platform, Mode: SchedulerModeForced}, reason); err != nil && firstErr == nil {
			firstErr = err
		}
		if platform == PlatformAnthropic {
			if err := s.rebuildBucket(ctx, SchedulerBucket{GroupID: gid, Platform: platform, Mode: SchedulerModeMixed}, reason); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

func (s *SchedulerSnapshotService) rebuildBuckets(ctx context.Context, buckets []SchedulerBucket, reason string) error {
	var firstErr error
	for _, bucket := range buckets {
		if err := s.rebuildBucket(ctx, bucket, reason); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (s *SchedulerSnapshotService) rebuildBucket(ctx context.Context, bucket SchedulerBucket, reason string) error {
	if s.cache == nil {
		return ErrSchedulerCacheNotReady
	}
	if !isSnapshotPlatform(bucket.Platform) {
		// A bucket of a retired platform may still be registered in Redis
		// (sched:buckets, written before the platform was removed). It is
		// never read again, so it is not rebuilt either (antigravity: while
		// its scheduling switch is off).
		s.clearBucketPending(bucket)
		return nil
	}
	ok, err := s.cache.TryLockBucket(ctx, bucket, 30*time.Second)
	if err != nil {
		return err
	}
	if !ok {
		// The lock (30 s, never released early) throttles rebuilds. The
		// rebuild holding it may have read the database before the change
		// that asked for this one, so the bucket is remembered and rebuilt
		// once the lock is free (trailing rebuild) instead of being
		// dropped: a re-enabled account must not stay missing from it.
		s.markBucketPending(bucket)
		return nil
	}
	// Any pending request is satisfied: this rebuild reads the database now.
	s.clearBucketPending(bucket)

	rebuildCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	accounts, err := s.loadAccountsFromDB(rebuildCtx, bucket, bucket.Mode == SchedulerModeMixed)
	if err != nil {
		logger.LegacyPrintf("service.scheduler_snapshot", "[Scheduler] rebuild failed: bucket=%s reason=%s err=%v", bucket.String(), reason, err)
		// Not published: keep it pending (the request may have been the
		// trailing rebuild of an event whose watermark already advanced).
		s.markBucketPending(bucket)
		return err
	}
	if err := s.cache.SetSnapshot(rebuildCtx, bucket, accounts); err != nil {
		logger.LegacyPrintf("service.scheduler_snapshot", "[Scheduler] rebuild cache failed: bucket=%s reason=%s err=%v", bucket.String(), reason, err)
		s.markBucketPending(bucket)
		return err
	}
	slog.Debug("[Scheduler] rebuild ok", "bucket", bucket.String(), "reason", reason, "size", len(accounts))
	return nil
}

func (s *SchedulerSnapshotService) triggerFullRebuild(reason string) error {
	if s.cache == nil {
		return ErrSchedulerCacheNotReady
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	buckets, err := s.cache.ListBuckets(ctx)
	if err != nil {
		logger.LegacyPrintf("service.scheduler_snapshot", "[Scheduler] list buckets failed: %v", err)
		return err
	}
	if len(buckets) == 0 {
		buckets, err = s.defaultBuckets(ctx)
		if err != nil {
			logger.LegacyPrintf("service.scheduler_snapshot", "[Scheduler] default buckets failed: %v", err)
			return err
		}
	}
	buckets = s.mergeAntigravityBuckets(ctx, buckets)
	buckets = s.mergeGrokBuckets(ctx, buckets)
	return s.rebuildBuckets(ctx, buckets, reason)
}

// mergeAntigravityBuckets preserves existing Claude/OpenAI buckets untouched
// and appends missing Antigravity buckets only when SchedulingEnabled is on.
// In Simple mode, legacy non-zero Antigravity buckets are dropped and only
// gid = 0 is added.
func (s *SchedulerSnapshotService) mergeAntigravityBuckets(ctx context.Context, existing []SchedulerBucket) []SchedulerBucket {
	if !domain.AntigravitySchedulingEnabled() {
		return existing
	}
	out := make([]SchedulerBucket, 0, len(existing)+2)
	simple := s.isRunModeSimple()
	for _, b := range existing {
		if simple && b.Platform == PlatformAntigravity && b.GroupID != 0 {
			continue
		}
		out = append(out, b)
	}
	out = append(out,
		SchedulerBucket{GroupID: 0, Platform: PlatformAntigravity, Mode: SchedulerModeSingle},
		SchedulerBucket{GroupID: 0, Platform: PlatformAntigravity, Mode: SchedulerModeForced},
	)
	if !simple && s.groupRepo != nil {
		groups, err := s.groupRepo.ListActive(ctx)
		if err != nil {
			slog.Warn("scheduler_snapshot.antigravity_rebuild_failed", "reason", "list_active_groups", "error", err)
		} else {
			for _, g := range groups {
				if g.Platform != PlatformAntigravity || g.ID <= 0 {
					continue
				}
				out = append(out,
					SchedulerBucket{GroupID: g.ID, Platform: PlatformAntigravity, Mode: SchedulerModeSingle},
					SchedulerBucket{GroupID: g.ID, Platform: PlatformAntigravity, Mode: SchedulerModeForced},
				)
			}
		}
	}
	return dedupeBuckets(out)
}

// RebuildAntigravityBuckets rebuilds Antigravity scheduler buckets without
// touching Claude/OpenAI buckets. Simple mode rebuilds only gid = 0; standard
// mode rebuilds gid = 0 plus every active Antigravity group. Each bucket uses
// its own 30s lock/timeout inside rebuildBucket.
func (s *SchedulerSnapshotService) RebuildAntigravityBuckets(ctx context.Context, reason string) error {
	if s == nil || s.cache == nil {
		return ErrSchedulerCacheNotReady
	}
	if !domain.AntigravitySchedulingEnabled() {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	groupIDs := []int64{0}
	var firstErr error
	if !s.isRunModeSimple() && s.groupRepo != nil {
		groups, err := s.groupRepo.ListActive(ctx)
		if err != nil {
			slog.Warn("scheduler_snapshot.antigravity_rebuild_failed", "reason", reason, "error", err)
			firstErr = err
		} else {
			for _, g := range groups {
				if g.Platform == PlatformAntigravity && g.ID > 0 {
					groupIDs = append(groupIDs, g.ID)
				}
			}
		}
	}
	groupIDs = s.normalizeGroupIDs(groupIDs)
	for _, gid := range groupIDs {
		for _, mode := range []string{SchedulerModeSingle, SchedulerModeForced} {
			if err := ctx.Err(); err != nil {
				if firstErr == nil {
					firstErr = err
				}
				return firstErr
			}
			bucket := SchedulerBucket{GroupID: gid, Platform: PlatformAntigravity, Mode: mode}
			if err := s.rebuildBucket(ctx, bucket, reason); err != nil {
				slog.Warn("scheduler_snapshot.antigravity_rebuild_failed", "bucket", bucket.String(), "reason", reason, "error", err)
				if firstErr == nil {
					firstErr = err
				}
			}
		}
	}
	return firstErr
}

// mergeGrokBuckets preserves existing buckets untouched and appends missing
// Grok buckets only when GrokSchedulingEnabled is on.
func (s *SchedulerSnapshotService) mergeGrokBuckets(ctx context.Context, existing []SchedulerBucket) []SchedulerBucket {
	if !domain.GrokSchedulingEnabled() {
		return existing
	}
	out := make([]SchedulerBucket, 0, len(existing)+2)
	simple := s.isRunModeSimple()
	for _, b := range existing {
		if simple && b.Platform == PlatformGrok && b.GroupID != 0 {
			continue
		}
		out = append(out, b)
	}
	out = append(out,
		SchedulerBucket{GroupID: 0, Platform: PlatformGrok, Mode: SchedulerModeSingle},
		SchedulerBucket{GroupID: 0, Platform: PlatformGrok, Mode: SchedulerModeForced},
	)
	if !simple && s.groupRepo != nil {
		groups, err := s.groupRepo.ListActive(ctx)
		if err != nil {
			slog.Warn("scheduler_snapshot.grok_rebuild_failed", "reason", "list_active_groups", "error", err)
		} else {
			for _, g := range groups {
				if g.Platform != PlatformGrok || g.ID <= 0 {
					continue
				}
				out = append(out,
					SchedulerBucket{GroupID: g.ID, Platform: PlatformGrok, Mode: SchedulerModeSingle},
					SchedulerBucket{GroupID: g.ID, Platform: PlatformGrok, Mode: SchedulerModeForced},
				)
			}
		}
	}
	return dedupeBuckets(out)
}

// RebuildGrokBuckets rebuilds Grok scheduler buckets without touching
// Claude/OpenAI/Antigravity buckets.
func (s *SchedulerSnapshotService) RebuildGrokBuckets(ctx context.Context, reason string) error {
	if s == nil || s.cache == nil {
		return ErrSchedulerCacheNotReady
	}
	if !domain.GrokSchedulingEnabled() {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	groupIDs := []int64{0}
	var firstErr error
	if !s.isRunModeSimple() && s.groupRepo != nil {
		groups, err := s.groupRepo.ListActive(ctx)
		if err != nil {
			slog.Warn("scheduler_snapshot.grok_rebuild_failed", "reason", reason, "error", err)
			firstErr = err
		} else {
			for _, g := range groups {
				if g.Platform == PlatformGrok && g.ID > 0 {
					groupIDs = append(groupIDs, g.ID)
				}
			}
		}
	}
	groupIDs = s.normalizeGroupIDs(groupIDs)
	for _, gid := range groupIDs {
		for _, mode := range []string{SchedulerModeSingle, SchedulerModeForced} {
			if err := ctx.Err(); err != nil {
				if firstErr == nil {
					firstErr = err
				}
				return firstErr
			}
			bucket := SchedulerBucket{GroupID: gid, Platform: PlatformGrok, Mode: mode}
			if err := s.rebuildBucket(ctx, bucket, reason); err != nil {
				slog.Warn("scheduler_snapshot.grok_rebuild_failed", "bucket", bucket.String(), "reason", reason, "error", err)
				if firstErr == nil {
					firstErr = err
				}
			}
		}
	}
	return firstErr
}

func (s *SchedulerSnapshotService) checkOutboxLag(ctx context.Context, oldest SchedulerOutboxEvent, watermark int64) {
	if oldest.CreatedAt.IsZero() || s.cfg == nil {
		return
	}

	lag := time.Since(oldest.CreatedAt)
	if lagSeconds := int(lag.Seconds()); lagSeconds >= s.cfg.Gateway.Scheduling.OutboxLagWarnSeconds && s.cfg.Gateway.Scheduling.OutboxLagWarnSeconds > 0 {
		logger.LegacyPrintf("service.scheduler_snapshot", "[Scheduler] outbox lag warning: %ds", lagSeconds)
	}

	if s.cfg.Gateway.Scheduling.OutboxLagRebuildSeconds > 0 && int(lag.Seconds()) >= s.cfg.Gateway.Scheduling.OutboxLagRebuildSeconds {
		s.lagMu.Lock()
		s.lagFailures++
		failures := s.lagFailures
		s.lagMu.Unlock()

		if failures >= s.cfg.Gateway.Scheduling.OutboxLagRebuildFailures {
			logger.LegacyPrintf("service.scheduler_snapshot", "[Scheduler] outbox lag rebuild triggered: lag=%s failures=%d", lag, failures)
			s.lagMu.Lock()
			s.lagFailures = 0
			s.lagMu.Unlock()
			if err := s.triggerFullRebuild("outbox_lag"); err != nil {
				logger.LegacyPrintf("service.scheduler_snapshot", "[Scheduler] outbox lag rebuild failed: %v", err)
			}
		}
	} else {
		s.lagMu.Lock()
		s.lagFailures = 0
		s.lagMu.Unlock()
	}

	threshold := s.cfg.Gateway.Scheduling.OutboxBacklogRebuildRows
	if threshold <= 0 || s.outboxRepo == nil {
		return
	}
	maxID, err := s.outboxRepo.MaxID(ctx)
	if err != nil {
		return
	}
	if maxID-watermark >= int64(threshold) {
		logger.LegacyPrintf("service.scheduler_snapshot", "[Scheduler] outbox backlog rebuild triggered: backlog=%d", maxID-watermark)
		if err := s.triggerFullRebuild("outbox_backlog"); err != nil {
			logger.LegacyPrintf("service.scheduler_snapshot", "[Scheduler] outbox backlog rebuild failed: %v", err)
		}
	}
}

func (s *SchedulerSnapshotService) loadAccountsFromDB(ctx context.Context, bucket SchedulerBucket, useMixed bool) ([]Account, error) {
	accounts, err := s.loadAccountsFromDBUnfiltered(ctx, bucket, useMixed)
	if err != nil || (bucket.Platform != PlatformAntigravity && bucket.Platform != PlatformGrok) {
		return accounts, err
	}
	// The repository already drops unmarked rows; the switch and marker are
	// checked again here (same predicate as the cached path).
	filtered := make([]Account, 0, len(accounts))
	for i := range accounts {
		if snapshotAccountAllowed(bucket.Platform, &accounts[i]) {
			filtered = append(filtered, accounts[i])
		}
	}
	return filtered, nil
}

func (s *SchedulerSnapshotService) loadAccountsFromDBUnfiltered(ctx context.Context, bucket SchedulerBucket, useMixed bool) ([]Account, error) {
	if s.accountRepo == nil {
		return nil, ErrSchedulerCacheNotReady
	}
	groupID := bucket.GroupID
	if s.isRunModeSimple() {
		groupID = 0
	}

	if useMixed {
		platforms := []string{bucket.Platform}
		var accounts []Account
		var err error
		if groupID > 0 {
			accounts, err = s.accountRepo.ListSchedulableByGroupIDAndPlatforms(ctx, groupID, platforms)
		} else if s.isRunModeSimple() {
			accounts, err = s.accountRepo.ListSchedulableByPlatforms(ctx, platforms)
			accounts = withoutSelfOnboarded(accounts)
		} else {
			accounts, err = s.accountRepo.ListSchedulableUngroupedByPlatforms(ctx, platforms)
		}
		if err != nil {
			return nil, err
		}
		filtered := make([]Account, 0, len(accounts))
		for _, acc := range accounts {
			if !acc.IsSchedulable() {
				continue
			}
			filtered = append(filtered, acc)
		}
		return filtered, nil
	}

	if groupID > 0 {
		return s.accountRepo.ListSchedulableByGroupIDAndPlatform(ctx, groupID, bucket.Platform)
	}
	if s.isRunModeSimple() {
		accounts, err := s.accountRepo.ListSchedulableByPlatform(ctx, bucket.Platform)
		return withoutSelfOnboarded(accounts), err
	}
	return s.accountRepo.ListSchedulableUngroupedByPlatform(ctx, bucket.Platform)
}

func (s *SchedulerSnapshotService) bucketFor(groupID *int64, platform string, mode string) SchedulerBucket {
	return SchedulerBucket{
		GroupID:  s.normalizeGroupID(groupID),
		Platform: platform,
		Mode:     mode,
	}
}

func (s *SchedulerSnapshotService) normalizeGroupID(groupID *int64) int64 {
	if s.isRunModeSimple() {
		return 0
	}
	if groupID == nil || *groupID <= 0 {
		return 0
	}
	return *groupID
}

// normalizeGroupIDs de-duplicates bucket group ids; 0 (the ungrouped
// bucket) is kept when listed, and an empty set means the ungrouped bucket.
func (s *SchedulerSnapshotService) normalizeGroupIDs(groupIDs []int64) []int64 {
	if s.isRunModeSimple() {
		return []int64{0}
	}
	if len(groupIDs) == 0 {
		return []int64{0}
	}
	seen := make(map[int64]struct{}, len(groupIDs))
	out := make([]int64, 0, len(groupIDs))
	for _, id := range groupIDs {
		if id < 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	if len(out) == 0 {
		return []int64{0}
	}
	return out
}

func (s *SchedulerSnapshotService) resolveMode(platform string, hasForcePlatform bool) string {
	if hasForcePlatform {
		return SchedulerModeForced
	}
	if platform == PlatformAnthropic {
		return SchedulerModeMixed
	}
	return SchedulerModeSingle
}

func (s *SchedulerSnapshotService) guardFallback(ctx context.Context) error {
	if s.cfg == nil || s.cfg.Gateway.Scheduling.DbFallbackEnabled {
		if s.fallbackLimit == nil || s.fallbackLimit.Allow() {
			return nil
		}
		return ErrSchedulerFallbackLimited
	}
	return ErrSchedulerCacheNotReady
}

func (s *SchedulerSnapshotService) withFallbackTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if s.cfg == nil || s.cfg.Gateway.Scheduling.DbFallbackTimeoutSeconds <= 0 {
		return context.WithCancel(ctx)
	}
	timeout := time.Duration(s.cfg.Gateway.Scheduling.DbFallbackTimeoutSeconds) * time.Second
	if deadline, ok := ctx.Deadline(); ok {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return context.WithCancel(ctx)
		}
		if remaining < timeout {
			timeout = remaining
		}
	}
	return context.WithTimeout(ctx, timeout)
}

func (s *SchedulerSnapshotService) isRunModeSimple() bool {
	return s.cfg != nil && s.cfg.RunMode == config.RunModeSimple
}

func (s *SchedulerSnapshotService) outboxPollInterval() time.Duration {
	if s.cfg == nil {
		return time.Second
	}
	sec := s.cfg.Gateway.Scheduling.OutboxPollIntervalSeconds
	if sec <= 0 {
		return time.Second
	}
	return time.Duration(sec) * time.Second
}

func (s *SchedulerSnapshotService) fullRebuildInterval() time.Duration {
	if s.cfg == nil {
		return 0
	}
	sec := s.cfg.Gateway.Scheduling.FullRebuildIntervalSeconds
	if sec <= 0 {
		return 0
	}
	return time.Duration(sec) * time.Second
}

func (s *SchedulerSnapshotService) defaultBuckets(ctx context.Context) ([]SchedulerBucket, error) {
	buckets := make([]SchedulerBucket, 0)
	platforms := []string{PlatformAnthropic, PlatformOpenAI}
	if domain.AntigravitySchedulingEnabled() {
		platforms = append(platforms, PlatformAntigravity)
	}
	if domain.GrokSchedulingEnabled() {
		platforms = append(platforms, PlatformGrok)
	}
	for _, platform := range platforms {
		buckets = append(buckets, SchedulerBucket{GroupID: 0, Platform: platform, Mode: SchedulerModeSingle})
		buckets = append(buckets, SchedulerBucket{GroupID: 0, Platform: platform, Mode: SchedulerModeForced})
		if platform == PlatformAnthropic {
			buckets = append(buckets, SchedulerBucket{GroupID: 0, Platform: platform, Mode: SchedulerModeMixed})
		}
	}

	if s.isRunModeSimple() || s.groupRepo == nil {
		return dedupeBuckets(buckets), nil
	}

	groups, err := s.groupRepo.ListActive(ctx)
	if err != nil {
		return dedupeBuckets(buckets), nil
	}
	for _, group := range groups {
		if !isSnapshotPlatform(group.Platform) {
			// Retired-platform groups get no buckets (antigravity groups
			// only while its scheduling switch is on).
			continue
		}
		buckets = append(buckets, SchedulerBucket{GroupID: group.ID, Platform: group.Platform, Mode: SchedulerModeSingle})
		buckets = append(buckets, SchedulerBucket{GroupID: group.ID, Platform: group.Platform, Mode: SchedulerModeForced})
		if group.Platform == PlatformAnthropic {
			buckets = append(buckets, SchedulerBucket{GroupID: group.ID, Platform: group.Platform, Mode: SchedulerModeMixed})
		}
	}
	return dedupeBuckets(buckets), nil
}

func dedupeBuckets(in []SchedulerBucket) []SchedulerBucket {
	seen := make(map[string]struct{}, len(in))
	out := make([]SchedulerBucket, 0, len(in))
	for _, bucket := range in {
		key := bucket.String()
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, bucket)
	}
	return out
}

// derefSupportedAccounts copies the cached accounts of a bucket of
// bucketPlatform in one pass, dropping nil entries and accounts the bucket may
// not hold (snapshotAccountAllowed); dropped counts the latter.
func derefSupportedAccounts(accounts []*Account, bucketPlatform string) (out []Account, dropped int) {
	if len(accounts) == 0 {
		return []Account{}, 0
	}
	out = make([]Account, 0, len(accounts))
	for _, account := range accounts {
		if account == nil {
			continue
		}
		if !snapshotAccountAllowed(bucketPlatform, account) {
			dropped++
			continue
		}
		out = append(out, *account)
	}
	return out, dropped
}

func parseInt64Slice(value any) []int64 {
	raw, ok := value.([]any)
	if !ok {
		return nil
	}
	out := make([]int64, 0, len(raw))
	for _, item := range raw {
		if v, ok := toInt64(item); ok && v > 0 {
			out = append(out, v)
		}
	}
	return out
}

func toInt64(value any) (int64, bool) {
	switch v := value.(type) {
	case float64:
		return int64(v), true
	case int64:
		return v, true
	case int:
		return int64(v), true
	case json.Number:
		parsed, err := strconv.ParseInt(v.String(), 10, 64)
		return parsed, err == nil
	default:
		return 0, false
	}
}

type fallbackLimiter struct {
	maxQPS int
	mu     sync.Mutex
	window time.Time
	count  int
}

func newFallbackLimiter(maxQPS int) *fallbackLimiter {
	if maxQPS <= 0 {
		return nil
	}
	return &fallbackLimiter{
		maxQPS: maxQPS,
		window: time.Now(),
	}
}

func (l *fallbackLimiter) Allow() bool {
	if l == nil || l.maxQPS <= 0 {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	now := time.Now()
	if now.Sub(l.window) >= time.Second {
		l.window = now
		l.count = 0
	}
	if l.count >= l.maxQPS {
		return false
	}
	l.count++
	return true
}

// validateSnapshotPlatform: anthropic/openai always have buckets; antigravity
// and grok only while their respective scheduling switches are on; anything
// else is refused as before.
func validateSnapshotPlatform(platform string) error {
	if platform == PlatformAntigravity && domain.AntigravitySchedulingEnabled() {
		return nil
	}
	if platform == PlatformGrok && domain.GrokSchedulingEnabled() {
		return nil
	}
	return ValidateSupportedPlatform(platform)
}

func isSnapshotPlatform(platform string) bool {
	return validateSnapshotPlatform(platform) == nil
}

// snapshotAccountAllowed is the one account predicate of the snapshot: a
// bucket of anthropic/openai holds only anthropic/openai accounts; an
// antigravity bucket holds only usable agy_v2 accounts; a grok bucket holds
// only usable grok_v1 accounts.
func snapshotAccountAllowed(bucketPlatform string, account *Account) bool {
	if account == nil {
		return false
	}
	if bucketPlatform == PlatformAntigravity {
		return IsAntigravityAccountUsable(account.Platform, account.Credentials)
	}
	if bucketPlatform == PlatformGrok {
		return IsGrokAccountUsable(account.Platform, account.Credentials)
	}
	return IsSupportedPlatform(account.Platform)
}
