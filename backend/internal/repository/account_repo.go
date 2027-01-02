// Package repository 实现数据访问层（Repository Pattern）。
//
// 该包提供了与数据库交互的所有操作，包括 CRUD、复杂查询和批量操作。
// 采用 Repository 模式将数据访问逻辑与业务逻辑分离，便于测试和维护。
//
// 主要特性：
//   - 使用 Ent ORM 进行类型安全的数据库操作
//   - 对于复杂查询（如批量更新、聚合统计）使用原生 SQL
//   - 提供统一的错误翻译机制，将数据库错误转换为业务错误
//   - 支持软删除，所有查询自动过滤已删除记录
package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	dbaccount "github.com/Wei-Shaw/sub2api/ent/account"
	dbaccountgroup "github.com/Wei-Shaw/sub2api/ent/accountgroup"
	"github.com/Wei-Shaw/sub2api/ent/apikey"
	dbgroup "github.com/Wei-Shaw/sub2api/ent/group"
	dbpredicate "github.com/Wei-Shaw/sub2api/ent/predicate"
	dbproxy "github.com/Wei-Shaw/sub2api/ent/proxy"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"

	entsql "entgo.io/ent/dialect/sql"
	"entgo.io/ent/dialect/sql/sqljson"
)

// accountRepository 实现 service.AccountRepository 接口。
// 提供 AI API 账户的完整数据访问功能。
//
// 设计说明：
//   - client: Ent 客户端，用于类型安全的 ORM 操作
//   - sql: 原生 SQL 执行器，用于复杂查询和批量操作
//   - schedulerCache: 调度器缓存，用于在账号状态变更时同步快照
type accountRepository struct {
	client *dbent.Client // Ent ORM 客户端
	sql    sqlExecutor   // 原生 SQL 执行接口
	// schedulerCache 用于在账号状态变更时主动同步快照到缓存，
	// 确保粘性会话能及时感知账号不可用状态。
	// Used to proactively sync account snapshot to cache when status changes,
	// ensuring sticky sessions can promptly detect unavailable accounts.
	schedulerCache service.SchedulerCache
}

var schedulerNeutralExtraKeyPrefixes = []string{
	"codex_primary_",
	"codex_secondary_",
	"codex_5h_",
	"codex_7d_",
	"passive_usage_",
}

var schedulerNeutralExtraKeys = map[string]struct{}{
	"codex_usage_updated_at":                    {},
	"session_window_utilization":                {},
	"claude_oauth_carpool_last_maintenance_day": {},
	service.QuotaWindowRestartsExtraKey:         {},
	service.MarketPlanLockedExtraKey:            {},
}

// NewAccountRepository 创建账户仓储实例。
// 这是对外暴露的构造函数，返回接口类型以便于依赖注入。
func NewAccountRepository(client *dbent.Client, sqlDB *sql.DB, schedulerCache service.SchedulerCache) service.AccountRepository {
	return newAccountRepositoryWithSQL(client, sqlDB, schedulerCache)
}

// newAccountRepositoryWithSQL 是内部构造函数，支持依赖注入 SQL 执行器。
// 这种设计便于单元测试时注入 mock 对象。
func newAccountRepositoryWithSQL(client *dbent.Client, sqlq sqlExecutor, schedulerCache service.SchedulerCache) *accountRepository {
	return &accountRepository{client: client, sql: sqlq, schedulerCache: schedulerCache}
}

func (r *accountRepository) Create(ctx context.Context, account *service.Account) error {
	if account == nil {
		return service.ErrAccountNilInput
	}
	tx, err := r.client.Tx(ctx)
	if err != nil && !errors.Is(err, dbent.ErrTxStarted) {
		return err
	}
	var txClient *dbent.Client
	if err == nil {
		defer func() { _ = tx.Rollback() }()
		txClient = tx.Client()
	} else {
		// Caller already holds an open ent transaction; reuse it.
		txClient = r.client
	}
	if err := guardAccountPlatformCreate(ctx, txClient, account); err != nil {
		return err
	}
	txRepo := &accountRepository{client: txClient, sql: txClient}
	if err := txRepo.saveNewAccount(ctx, account); err != nil {
		return err
	}
	if tx != nil {
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountChanged, &account.ID, nil, buildSchedulerGroupPayload(account.GroupIDs)); err != nil {
		logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue account create failed: account=%d err=%v", account.ID, err)
	}
	return nil
}

// CreateWithGroups atomically validates target groups, inserts the account,
// binds the groups, and enqueues the scheduler outbox event in one transaction.
func (r *accountRepository) CreateWithGroups(ctx context.Context, account *service.Account, groupIDs []int64) error {
	if account == nil {
		return service.ErrAccountNilInput
	}
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	txClient := tx.Client()

	if err := guardAccountPlatformCreate(ctx, txClient, account); err != nil {
		return err
	}

	uniqueGroupIDs := make([]int64, 0, len(groupIDs))
	seen := make(map[int64]struct{}, len(groupIDs))
	for _, gid := range groupIDs {
		if gid <= 0 {
			return service.ErrGroupNotFound
		}
		if _, ok := seen[gid]; ok {
			continue
		}
		seen[gid] = struct{}{}
		uniqueGroupIDs = append(uniqueGroupIDs, gid)
	}

	if len(uniqueGroupIDs) > 0 {
		if err := lockAndValidateGroupsForAccountTx(ctx, txClient, account.Platform, uniqueGroupIDs); err != nil {
			return err
		}
	}

	txRepo := &accountRepository{client: txClient, sql: txClient}
	if err := txRepo.saveNewAccount(ctx, account); err != nil {
		return err
	}

	if len(uniqueGroupIDs) > 0 {
		builders := make([]*dbent.AccountGroupCreate, 0, len(uniqueGroupIDs))
		for i, gid := range uniqueGroupIDs {
			builders = append(builders, txClient.AccountGroup.Create().
				SetAccountID(account.ID).
				SetGroupID(gid).
				SetPriority(i+1),
			)
		}
		if _, err := txClient.AccountGroup.CreateBulk(builders...).Save(ctx); err != nil {
			return translateMarketTierGuardError(err)
		}
	}

	if err := enqueueSchedulerOutbox(ctx, txClient, service.SchedulerOutboxEventAccountChanged, &account.ID, nil, buildSchedulerGroupPayload(uniqueGroupIDs)); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	account.GroupIDs = uniqueGroupIDs
	r.syncSchedulerAccountSnapshot(ctx, account.ID)
	return nil
}

// lockAndValidateGroupsForAccountTx deduplicates, sorts ascending (deadlock-free),
// locks live target groups with FOR SHARE, and validates platform and self-use rules.
func lockAndValidateGroupsForAccountTx(ctx context.Context, txClient *dbent.Client, accountPlatform string, groupIDs []int64) error {
	if len(groupIDs) == 0 {
		return nil
	}
	sorted := make([]int64, 0, len(groupIDs))
	seen := make(map[int64]struct{}, len(groupIDs))
	for _, gid := range groupIDs {
		if gid <= 0 {
			return service.ErrGroupNotFound
		}
		if _, ok := seen[gid]; ok {
			continue
		}
		seen[gid] = struct{}{}
		sorted = append(sorted, gid)
	}
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })

	rows, err := txClient.QueryContext(ctx,
		`SELECT id, platform, market_tier
		 FROM groups
		 WHERE id = ANY($1) AND deleted_at IS NULL
		 ORDER BY id
		 FOR SHARE`,
		pq.Array(sorted),
	)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()

	found := 0
	for rows.Next() {
		var id int64
		var platform string
		var marketTier bool
		if err := rows.Scan(&id, &platform, &marketTier); err != nil {
			return err
		}
		found++
		if platform != accountPlatform {
			if accountPlatform == service.PlatformGrok {
				return service.ErrGrokGroupInvalid
			}
			return service.ErrAntigravityGroupInvalid
		}
		_ = marketTier
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if found != len(sorted) {
		return service.ErrGroupNotFound
	}
	return nil
}

func (r *accountRepository) saveNewAccount(ctx context.Context, account *service.Account) error {
	builder := r.client.Account.Create().
		SetName(account.Name).
		SetNillableNotes(account.Notes).
		SetPlatform(account.Platform).
		SetType(account.Type).
		SetCredentials(normalizeJSONMap(account.Credentials)).
		SetExtra(normalizeJSONMap(account.Extra)).
		SetConcurrency(account.Concurrency).
		SetPriority(account.Priority).
		SetStatus(account.Status).
		SetErrorMessage(account.ErrorMessage).
		SetSchedulable(account.Schedulable).
		SetAutoPauseOnExpired(account.AutoPauseOnExpired)

	builder.AddCarpoolUserIDs(account.CarpoolUserIDs...).AddCarpoolAPIKeyIDs(carpoolAPIKeyIDs(account.CarpoolAPIKeys)...)

	if account.RateMultiplier != nil {
		builder.SetRateMultiplier(*account.RateMultiplier)
	}
	if account.PaygDiscountMultiplier != nil {
		builder.SetPaygDiscountMultiplier(*account.PaygDiscountMultiplier)
	}
	if account.LoadFactor != nil {
		builder.SetLoadFactor(*account.LoadFactor)
	}

	if account.ProxyID != nil {
		builder.SetProxyID(*account.ProxyID)
	}
	// Known upstream identity: the explicit value, else (Anthropic) the
	// canonical extra.account_uuid. A live duplicate violates the unique index.
	upstreamUUID := service.AccountUpstreamUUIDForCreate(account)
	if upstreamUUID != nil {
		builder.SetUpstreamAccountUUID(*upstreamUUID)
		account.UpstreamAccountUUID = upstreamUUID
	}
	if account.LastUsedAt != nil {
		builder.SetLastUsedAt(*account.LastUsedAt)
	}
	if account.ExpiresAt != nil {
		builder.SetExpiresAt(*account.ExpiresAt)
	}
	if account.RateLimitedAt != nil {
		builder.SetRateLimitedAt(*account.RateLimitedAt)
	}
	if account.RateLimitResetAt != nil {
		builder.SetRateLimitResetAt(*account.RateLimitResetAt)
	}
	if account.OverloadUntil != nil {
		builder.SetOverloadUntil(*account.OverloadUntil)
	}
	if account.SessionWindowStart != nil {
		builder.SetSessionWindowStart(*account.SessionWindowStart)
	}
	if account.SessionWindowEnd != nil {
		builder.SetSessionWindowEnd(*account.SessionWindowEnd)
	}
	if account.SessionWindowStatus != "" {
		builder.SetSessionWindowStatus(account.SessionWindowStatus)
	}

	created, err := builder.Save(ctx)
	if err != nil {
		if isUpstreamIdentityConflict(err) {
			return service.ErrUpstreamAccountAlreadyExists
		}
		return translatePersistenceError(err, service.ErrAccountNotFound, nil)
	}
	if upstreamUUID != nil && account.Platform == service.PlatformAnthropic && r.sql != nil {
		if _, err := r.sql.ExecContext(ctx,
			"UPDATE accounts SET upstream_account_identity = $2::text WHERE id = $1",
			created.ID, *upstreamUUID); err != nil {
			if isUpstreamIdentityConflict(err) {
				return service.ErrUpstreamAccountAlreadyExists
			}
			return err
		}
	}

	account.ID = created.ID
	account.CreatedAt = created.CreatedAt
	account.UpdatedAt = created.UpdatedAt
	return nil
}

func (r *accountRepository) GetByID(ctx context.Context, id int64) (*service.Account, error) {
	m, err := r.client.Account.Query().Where(dbaccount.IDEQ(id)).Only(ctx)
	if err != nil {
		return nil, translatePersistenceError(err, service.ErrAccountNotFound, nil)
	}

	accounts, err := r.accountsToService(ctx, []*dbent.Account{m})
	if err != nil {
		return nil, err
	}
	if len(accounts) == 0 {
		return nil, service.ErrAccountNotFound
	}
	return &accounts[0], nil
}

func (r *accountRepository) GetByIDs(ctx context.Context, ids []int64) ([]*service.Account, error) {
	if len(ids) == 0 {
		return []*service.Account{}, nil
	}

	// De-duplicate while preserving order of first occurrence.
	uniqueIDs := make([]int64, 0, len(ids))
	seen := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		uniqueIDs = append(uniqueIDs, id)
	}
	if len(uniqueIDs) == 0 {
		return []*service.Account{}, nil
	}

	entAccounts, err := r.client.Account.
		Query().
		Where(dbaccount.IDIn(uniqueIDs...)).
		WithProxy().
		All(ctx)
	if err != nil {
		return nil, err
	}
	if len(entAccounts) == 0 {
		return []*service.Account{}, nil
	}

	accountIDs := make([]int64, 0, len(entAccounts))
	entByID := make(map[int64]*dbent.Account, len(entAccounts))
	for _, acc := range entAccounts {
		entByID[acc.ID] = acc
		accountIDs = append(accountIDs, acc.ID)
	}

	carpoolUsers, err := r.loadCarpoolUsers(ctx, accountIDs)
	if err != nil {
		return nil, err
	}
	carpoolAPIKeys, err := r.loadCarpoolAPIKeys(ctx, accountIDs)
	if err != nil {
		return nil, err
	}
	groupsByAccount, groupIDsByAccount, accountGroupsByAccount, marketGroupIDsByAccount, err := r.loadAccountGroupsWithMarket(ctx, accountIDs)
	if err != nil {
		return nil, err
	}
	marketListings, err := r.loadMarketListingSnapshots(ctx, marketGroupIDsByAccount)
	if err != nil {
		return nil, err
	}

	outByID := make(map[int64]*service.Account, len(entAccounts))
	for _, entAcc := range entAccounts {
		out := accountEntityToService(entAcc)
		if out == nil {
			continue
		}
		out.CarpoolUserIDs = carpoolUsers[entAcc.ID]
		out.CarpoolAPIKeys = carpoolAPIKeys[entAcc.ID]

		// Prefer the preloaded proxy edge when available.
		if entAcc.Edges.Proxy != nil {
			out.Proxy = proxyEntityToService(entAcc.Edges.Proxy)
		}

		if groups, ok := groupsByAccount[entAcc.ID]; ok {
			out.Groups = groups
		}
		if groupIDs, ok := groupIDsByAccount[entAcc.ID]; ok {
			out.GroupIDs = groupIDs
		}
		if ags, ok := accountGroupsByAccount[entAcc.ID]; ok {
			out.AccountGroups = ags
		}
		out.MarketGroupIDs = marketGroupIDsByAccount[entAcc.ID]
		out.MarketListing = marketListings[entAcc.ID]
		outByID[entAcc.ID] = out
	}

	// Preserve input order (first occurrence), and ignore missing IDs.
	out := make([]*service.Account, 0, len(uniqueIDs))
	for _, id := range uniqueIDs {
		if _, ok := entByID[id]; !ok {
			continue
		}
		if acc, ok := outByID[id]; ok && acc != nil {
			out = append(out, acc)
		}
	}

	return out, nil
}

// ExistsByID 检查指定 ID 的账号是否存在。
// 相比 GetByID，此方法性能更优，因为：
//   - 使用 Exist() 方法生成 SELECT EXISTS 查询，只返回布尔值
//   - 不加载完整的账号实体及其关联数据（Groups、Proxy 等）
//   - 适用于删除前的存在性检查等只需判断有无的场景
func (r *accountRepository) ExistsByID(ctx context.Context, id int64) (bool, error) {
	exists, err := r.client.Account.Query().Where(dbaccount.IDEQ(id)).Exist(ctx)
	if err != nil {
		return false, err
	}
	return exists, nil
}

func (r *accountRepository) GetByCRSAccountID(ctx context.Context, crsAccountID string) (*service.Account, error) {
	if crsAccountID == "" {
		return nil, nil
	}

	// 使用 sqljson.ValueEQ 生成 JSON 路径过滤，避免手写 SQL 片段导致语法兼容问题。
	m, err := r.client.Account.Query().
		Where(func(s *entsql.Selector) {
			s.Where(sqljson.ValueEQ(dbaccount.FieldExtra, crsAccountID, sqljson.Path("crs_account_id")))
		}).
		Only(ctx)
	if err != nil {
		if dbent.IsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}

	accounts, err := r.accountsToService(ctx, []*dbent.Account{m})
	if err != nil {
		return nil, err
	}
	if len(accounts) == 0 {
		return nil, nil
	}
	return &accounts[0], nil
}

func (r *accountRepository) ListCRSAccountIDs(ctx context.Context) (map[string]int64, error) {
	rows, err := r.sql.QueryContext(ctx, `
		SELECT id, extra->>'crs_account_id'
		FROM accounts
		WHERE deleted_at IS NULL
			AND extra->>'crs_account_id' IS NOT NULL
			AND extra->>'crs_account_id' != ''
	`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	result := make(map[string]int64)
	for rows.Next() {
		var id int64
		var crsID string
		if err := rows.Scan(&id, &crsID); err != nil {
			return nil, err
		}
		result[crsID] = id
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

// preserveDBOwnedExtraKeys copies extra and replaces DB-owned admin flags
// (currently market_plan_locked) with the locked row's stored value so a stale
// whole-row Update never removes a newly set lock or restores an unlocked one.
func preserveDBOwnedExtraKeys(ctx context.Context, q sqlQueryer, accountID int64, extra map[string]any) (map[string]any, error) {
	out := make(map[string]any, len(extra)+1)
	for k, v := range extra {
		out[k] = v
	}
	var lockedRaw []byte
	err := scanSingleRow(ctx, q,
		"SELECT extra->'market_plan_locked' FROM accounts WHERE id = $1 AND deleted_at IS NULL FOR NO KEY UPDATE",
		[]any{accountID}, &lockedRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	var locked bool
	if len(lockedRaw) > 0 && json.Unmarshal(lockedRaw, &locked) == nil && locked {
		out[service.MarketPlanLockedExtraKey] = true
	} else {
		delete(out, service.MarketPlanLockedExtraKey)
	}
	return out, nil
}

func (r *accountRepository) Update(ctx context.Context, account *service.Account) error {
	if account == nil {
		return nil
	}

	var (
		client      = r.client
		outboxExec  = r.sql
		localTx     *dbent.Tx
		commitLocal bool
	)
	if dbent.TxFromContext(ctx) == nil {
		tx, err := r.client.Tx(ctx)
		if err == nil {
			localTx = tx
			commitLocal = true
			defer func() { _ = localTx.Rollback() }()
			client = localTx.Client()
			outboxExec = client
		} else if !errors.Is(err, dbent.ErrTxStarted) {
			return err
		}
	}

	if err := guardAccountPlatformUpdate(ctx, client, account.ID, account.Platform, account.Type, account.Credentials); err != nil {
		return err
	}

	mergedExtra, err := preserveDBOwnedExtraKeys(ctx, client, account.ID, normalizeJSONMap(account.Extra))
	if err != nil {
		return err
	}

	builder := client.Account.UpdateOneID(account.ID).
		SetName(account.Name).
		SetNillableNotes(account.Notes).
		SetPlatform(account.Platform).
		SetType(account.Type).
		SetCredentials(normalizeJSONMap(account.Credentials)).
		SetExtra(mergedExtra).
		SetConcurrency(account.Concurrency).
		SetPriority(account.Priority).
		SetStatus(account.Status).
		SetErrorMessage(account.ErrorMessage).
		SetSchedulable(account.Schedulable).
		SetAutoPauseOnExpired(account.AutoPauseOnExpired)

	builder.ClearCarpoolUsers().AddCarpoolUserIDs(account.CarpoolUserIDs...)
	builder.ClearCarpoolAPIKeys().AddCarpoolAPIKeyIDs(carpoolAPIKeyIDs(account.CarpoolAPIKeys)...)

	if account.RateMultiplier != nil {
		builder.SetRateMultiplier(*account.RateMultiplier)
	}
	if account.PaygDiscountMultiplier != nil {
		builder.SetPaygDiscountMultiplier(*account.PaygDiscountMultiplier)
	}
	if account.LoadFactor != nil {
		builder.SetLoadFactor(*account.LoadFactor)
	} else {
		builder.ClearLoadFactor()
	}

	if account.ProxyID != nil {
		builder.SetProxyID(*account.ProxyID)
	} else {
		builder.ClearProxyID()
	}
	if account.LastUsedAt != nil {
		builder.SetLastUsedAt(*account.LastUsedAt)
	} else {
		builder.ClearLastUsedAt()
	}
	if account.ExpiresAt != nil {
		builder.SetExpiresAt(*account.ExpiresAt)
	} else {
		builder.ClearExpiresAt()
	}
	if account.RateLimitedAt != nil {
		builder.SetRateLimitedAt(*account.RateLimitedAt)
	} else {
		builder.ClearRateLimitedAt()
	}
	if account.RateLimitResetAt != nil {
		builder.SetRateLimitResetAt(*account.RateLimitResetAt)
	} else {
		builder.ClearRateLimitResetAt()
	}
	if account.OverloadUntil != nil {
		builder.SetOverloadUntil(*account.OverloadUntil)
	} else {
		builder.ClearOverloadUntil()
	}
	if account.SessionWindowStart != nil {
		builder.SetSessionWindowStart(*account.SessionWindowStart)
	} else {
		builder.ClearSessionWindowStart()
	}
	if account.SessionWindowEnd != nil {
		builder.SetSessionWindowEnd(*account.SessionWindowEnd)
	} else {
		builder.ClearSessionWindowEnd()
	}
	if account.SessionWindowStatus != "" {
		builder.SetSessionWindowStatus(account.SessionWindowStatus)
	} else {
		builder.ClearSessionWindowStatus()
	}
	if account.Notes == nil {
		builder.ClearNotes()
	}

	updated, err := builder.Save(ctx)
	if err != nil {
		return translatePersistenceError(err, service.ErrAccountNotFound, nil)
	}
	account.UpdatedAt = updated.UpdatedAt
	if err := enqueueSchedulerOutbox(ctx, outboxExec, service.SchedulerOutboxEventAccountChanged, &account.ID, nil, buildSchedulerGroupPayload(account.GroupIDs)); err != nil {
		logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue account update failed: account=%d err=%v", account.ID, err)
	}
	if commitLocal {
		if err := localTx.Commit(); err != nil {
			return err
		}
	}
	// 普通账号编辑（如 model_mapping / credentials）也需要立即刷新单账号快照，
	// 否则网关在 outbox worker 延迟或异常时仍可能读到旧配置。
	r.syncSchedulerAccountSnapshot(ctx, account.ID)
	return nil
}

// UpdateLocked applies a change to the account's current row under a row lock
// and writes it back in the same transaction. Unlike reading early and calling
// Update, changes committed by other writers before the lock (billing, rate
// limits, usage samples, token refresh) are part of what apply sees, and later
// ones wait for the commit. apply must not do network I/O: it runs while the
// row is locked.
//
// It always runs its own transaction: the snapshot sync after commit and the
// lock's scope would be wrong inside a caller's transaction, so that case is
// rejected.
func (r *accountRepository) UpdateLocked(ctx context.Context, id int64, apply func(*service.Account) error) (*service.Account, error) {
	account, _, err := r.updateLocked(ctx, id, apply, nil)
	return account, err
}

// UpdateLockedWithDenyLists is UpdateLocked plus the admin account deny-list
// writes in the same transaction. Only the non-nil lists of deny are written.
func (r *accountRepository) UpdateLockedWithDenyLists(ctx context.Context, id int64, apply func(*service.Account) error, deny service.AccountDenyListUpdate) (*service.Account, *service.AccountDenyListChange, error) {
	return r.updateLocked(ctx, id, apply, &deny)
}

func (r *accountRepository) updateLocked(ctx context.Context, id int64, apply func(*service.Account) error, deny *service.AccountDenyListUpdate) (*service.Account, *service.AccountDenyListChange, error) {
	if dbent.TxFromContext(ctx) != nil {
		return nil, nil, errors.New("account UpdateLocked must not run inside a caller transaction")
	}
	tx, err := r.client.Tx(ctx)
	if err != nil {
		if errors.Is(err, dbent.ErrTxStarted) {
			return nil, nil, errors.New("account UpdateLocked must not run on a transactional client")
		}
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback() }()
	txClient := tx.Client()

	var lockedID int64
	if err := scanSingleRow(ctx, txClient,
		"SELECT id FROM accounts WHERE id = $1 AND deleted_at IS NULL FOR UPDATE", []any{id}, &lockedID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil, service.ErrAccountNotFound
		}
		return nil, nil, err
	}
	// Reads and writes inside go through the transaction; the snapshot is
	// synced after commit (no scheduler cache on the tx repository).
	txRepo := &accountRepository{client: txClient, sql: txClient}
	locked, err := txRepo.GetByID(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	var prevTempUntil *time.Time
	if locked.TempUnschedulableUntil != nil {
		t := *locked.TempUnschedulableUntil
		prevTempUntil = &t
	}
	prevTempReason := locked.TempUnschedulableReason
	var prevUpstreamUUID *string
	if locked.UpstreamAccountUUID != nil {
		u := *locked.UpstreamAccountUUID
		prevUpstreamUUID = &u
	}
	if err := apply(locked); err != nil {
		return nil, nil, err
	}
	// The outbox event is written in this transaction; a failed insert aborts
	// it and the save fails at commit (previously it was only logged).
	if err := txRepo.Update(ctx, locked); err != nil {
		return nil, nil, err
	}
	// Keep temp_unschedulable_* synchronized when apply modifies them inside
	// the row lock (Update() intentionally does not overwrite these columns).
	tempUntilChanged := (prevTempUntil == nil) != (locked.TempUnschedulableUntil == nil) ||
		(prevTempUntil != nil && locked.TempUnschedulableUntil != nil && !prevTempUntil.Equal(*locked.TempUnschedulableUntil))
	if tempUntilChanged || prevTempReason != locked.TempUnschedulableReason {
		if locked.TempUnschedulableUntil == nil {
			if _, err := txClient.ExecContext(ctx,
				"UPDATE accounts SET temp_unschedulable_until = NULL, temp_unschedulable_reason = NULL WHERE id = $1", id); err != nil {
				return nil, nil, err
			}
			locked.TempUnschedulableReason = ""
		} else {
			var reasonVal any
			if locked.TempUnschedulableReason != "" {
				reasonVal = locked.TempUnschedulableReason
			}
			if _, err := txClient.ExecContext(ctx,
				"UPDATE accounts SET temp_unschedulable_until = $2, temp_unschedulable_reason = $3 WHERE id = $1",
				id, *locked.TempUnschedulableUntil, reasonVal); err != nil {
				return nil, nil, err
			}
		}
	}
	// A re-authorization that switched the upstream account carries the new
	// extra.account_uuid: keep both upstream_account_uuid and
	// upstream_account_identity in step (same lock, same transaction) so the
	// old identity is no longer reserved. An absent or invalid extra value
	// leaves the columns unchanged unless apply explicitly cleared
	// locked.UpstreamAccountUUID.
	if err := syncAnthropicUpstreamIdentityTx(ctx, txClient, id, prevUpstreamUUID, locked); err != nil {
		return nil, nil, err
	}
	var change *service.AccountDenyListChange
	if deny != nil && !deny.IsEmpty() {
		if change, err = replaceAccountDenyListsTx(ctx, txClient, id, *deny); err != nil {
			return nil, nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, err
	}
	r.syncSchedulerAccountSnapshot(ctx, id)
	return locked, change, nil
}

// syncAnthropicUpstreamIdentityTx keeps accounts.upstream_account_uuid and
// accounts.upstream_account_identity synchronized inside an UpdateLocked
// transaction whenever an Anthropic account's upstream UUID changes or is
// explicitly cleared, so a replaced upstream identity is immediately released.
func syncAnthropicUpstreamIdentityTx(ctx context.Context, exec sqlExecutor, id int64, prevUUID *string, locked *service.Account) error {
	if locked == nil {
		return nil
	}
	if newUUID, ok := service.AccountUpstreamUUIDFromExtra(locked); ok &&
		(locked.UpstreamAccountUUID == nil || *locked.UpstreamAccountUUID != newUUID) {
		if _, err := exec.ExecContext(ctx,
			"UPDATE accounts SET upstream_account_uuid = $2::uuid, upstream_account_identity = $3::text WHERE id = $1",
			id, newUUID, newUUID); err != nil {
			if isUpstreamIdentityConflict(err) {
				return service.ErrUpstreamAccountAlreadyExists
			}
			return err
		}
		locked.UpstreamAccountUUID = &newUUID
		return nil
	}
	if locked.Platform == service.PlatformAnthropic && prevUUID != nil && locked.UpstreamAccountUUID == nil {
		if _, err := exec.ExecContext(ctx,
			"UPDATE accounts SET upstream_account_uuid = NULL, upstream_account_identity = NULL WHERE id = $1",
			id); err != nil {
			return err
		}
	}
	return nil
}

// isUpstreamIdentityConflict reports a violation of the live upstream
// identity index (migrations 133 and 154).
func isUpstreamIdentityConflict(err error) bool {
	var pqErr *pq.Error
	if errors.As(err, &pqErr) {
		return pqErr.Code == "23505" && (pqErr.Constraint == "accounts_platform_upstream_account_uuid_live_key" ||
			pqErr.Constraint == "accounts_platform_upstream_account_identity_live_key")
	}
	return false
}

func (r *accountRepository) Delete(ctx context.Context, id int64) error {
	groupIDs, err := r.loadAccountGroupIDs(ctx, id)
	if err != nil {
		return err
	}
	// 使用事务保证账号与关联分组的删除原子性
	tx, err := r.client.Tx(ctx)
	if err != nil && !errors.Is(err, dbent.ErrTxStarted) {
		return err
	}

	var txClient *dbent.Client
	if err == nil {
		defer func() { _ = tx.Rollback() }()
		txClient = tx.Client()
	} else {
		// 已处于外部事务中（ErrTxStarted），复用当前 client
		txClient = r.client
	}

	// Lock the account row first (same order as every listing writer:
	// account, then listing), then revoke its market listing (history kept)
	// and remove the market memberships with their outbox rows.
	if _, err := txClient.ExecContext(ctx, "SELECT 1 FROM accounts WHERE id = $1 AND deleted_at IS NULL FOR NO KEY UPDATE", id); err != nil {
		return err
	}
	if err := marketUnlistAccountTx(ctx, txClient, id, service.MarketListingActionAccountDeleted, true, service.MarketListingActorSystem, 0); err != nil {
		return err
	}
	if _, err := txClient.AccountGroup.Delete().Where(dbaccountgroup.AccountIDEQ(id)).Exec(ctx); err != nil {
		return err
	}
	if _, err := txClient.Account.Delete().Where(dbaccount.IDEQ(id)).Exec(ctx); err != nil {
		return err
	}

	if tx != nil {
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountChanged, &id, nil, buildSchedulerGroupPayload(groupIDs)); err != nil {
		logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue account delete failed: account=%d err=%v", id, err)
	}
	return nil
}

func (r *accountRepository) List(ctx context.Context, params pagination.PaginationParams) ([]service.Account, *pagination.PaginationResult, error) {
	return r.ListWithFilters(ctx, params, "", "", "", "", 0, service.AccountListSort{})
}

func (r *accountRepository) ListWithFilters(ctx context.Context, params pagination.PaginationParams, platform, accountType, status, search string, groupID int64, sort service.AccountListSort) ([]service.Account, *pagination.PaginationResult, error) {
	return r.listWithFilters(ctx, params, platform, accountType, status, search, groupID, sort)
}

// hostedGroupAccountVisibilityPredicates builds the platform visibility
// predicates for owner-facing hosted account lists so hidden platforms are
// excluded before counting and paginating (even in mixed groups).
func hostedGroupAccountVisibilityPredicates() []dbpredicate.Account {
	var extra []dbpredicate.Account
	if !service.IsGroupPlatformUserVisible(service.PlatformAntigravity) {
		extra = append(extra, dbaccount.PlatformNEQ(service.PlatformAntigravity))
	}
	if !service.IsGroupPlatformUserVisible(service.PlatformGrok) {
		extra = append(extra, dbaccount.PlatformNEQ(service.PlatformGrok))
	}
	return extra
}

// ListHostedGroupAccounts is the owner-facing (hosted) account list of one
// group. Hidden platforms (Antigravity / Grok while their user-visible switch
// is off) are excluded in the query before counting and paginating; groupID <= 0
// is rejected so the list is always scoped to one group. Admin listings use
// ListWithFilters unchanged.
func (r *accountRepository) ListHostedGroupAccounts(ctx context.Context, params pagination.PaginationParams, groupID int64) ([]service.Account, *pagination.PaginationResult, error) {
	if groupID <= 0 {
		return nil, nil, service.ErrGroupNotFound
	}
	return r.listWithFilters(ctx, params, "", "", "", "", groupID, service.AccountListSort{}, hostedGroupAccountVisibilityPredicates()...)
}

func (r *accountRepository) listWithFilters(ctx context.Context, params pagination.PaginationParams, platform, accountType, status, search string, groupID int64, sort service.AccountListSort, extra ...dbpredicate.Account) ([]service.Account, *pagination.PaginationResult, error) {
	q := r.client.Account.Query()
	if len(extra) > 0 {
		q = q.Where(extra...)
	}

	if platform != "" {
		q = q.Where(dbaccount.PlatformEQ(platform))
	}
	if accountType != "" {
		q = q.Where(dbaccount.TypeEQ(accountType))
	}
	if status != "" {
		switch status {
		case "rate_limited":
			q = q.Where(dbaccount.RateLimitResetAtGT(time.Now()))
		case "temp_unschedulable":
			q = q.Where(dbpredicate.Account(func(s *entsql.Selector) {
				col := s.C("temp_unschedulable_until")
				s.Where(entsql.And(
					entsql.Not(entsql.IsNull(col)),
					entsql.GT(col, entsql.Expr("NOW()")),
				))
			}))
		default:
			q = q.Where(dbaccount.StatusEQ(status))
		}
	}
	if search != "" {
		q = q.Where(dbaccount.NameContainsFold(search))
	}
	if groupID == service.AccountListGroupUngrouped {
		q = q.Where(dbaccount.Not(dbaccount.HasAccountGroups()))
	} else if groupID > 0 {
		// Admin list: every member of the group, admin bindings and market
		// listings alike (scheduling reads use the dispatchable predicate).
		q = q.Where(dbaccount.HasAccountGroupsWith(dbaccountgroup.GroupIDEQ(groupID)))
	}

	total, err := q.Count(ctx)
	if err != nil {
		return nil, nil, err
	}

	accounts, err := q.
		Offset(params.Offset()).
		Limit(params.Limit()).
		Order(accountListOrder(sort)...).
		All(ctx)
	if err != nil {
		return nil, nil, err
	}

	outAccounts, err := r.accountsToService(ctx, accounts)
	if err != nil {
		return nil, nil, err
	}
	return outAccounts, paginationResultFromTotal(int64(total), params), nil
}

// accountListOrder maps a whitelisted admin sort onto ent order terms. Column
// names come only from ent constants, never from request input. Every order
// ends with id in the same direction so pages are deterministic, and nullable
// timestamps sort NULLs last in both directions.
func accountListOrder(sort service.AccountListSort) []dbaccount.OrderOption {
	if sort.IsDefault() {
		return []dbaccount.OrderOption{dbaccount.ByID(entsql.OrderDesc())}
	}
	dir := entsql.OrderAsc()
	if sort.Desc {
		dir = entsql.OrderDesc()
	}
	var primary dbaccount.OrderOption
	switch sort.By {
	case service.AccountSortByID:
		return []dbaccount.OrderOption{dbaccount.ByID(dir)}
	case service.AccountSortByName:
		primary = func(s *entsql.Selector) {
			s.OrderExprFunc(func(b *entsql.Builder) {
				b.WriteString("LOWER(").WriteString(s.C(dbaccount.FieldName)).WriteString(")")
				if sort.Desc {
					b.WriteString(" DESC")
				}
			})
		}
	case service.AccountSortByStatus:
		primary = dbaccount.ByStatus(dir)
	case service.AccountSortBySchedulable:
		primary = dbaccount.BySchedulable(dir)
	case service.AccountSortByPriority:
		primary = dbaccount.ByPriority(dir)
	case service.AccountSortByRateMultiplier:
		primary = dbaccount.ByRateMultiplier(dir)
	case service.AccountSortByLastUsedAt:
		primary = dbaccount.ByLastUsedAt(dir, entsql.OrderNullsLast())
	case service.AccountSortByExpiresAt:
		primary = dbaccount.ByExpiresAt(dir, entsql.OrderNullsLast())
	default:
		return []dbaccount.OrderOption{dbaccount.ByID(entsql.OrderDesc())}
	}
	return []dbaccount.OrderOption{primary, dbaccount.ByID(dir)}
}

func (r *accountRepository) ListByGroup(ctx context.Context, groupID int64) ([]service.Account, error) {
	accounts, err := r.queryAccountsByGroup(ctx, groupID, accountGroupQueryOptions{
		status: service.StatusActive,
	})
	if err != nil {
		return nil, err
	}
	return accounts, nil
}

func (r *accountRepository) ListActive(ctx context.Context) ([]service.Account, error) {
	accounts, err := r.client.Account.Query().
		Where(dbaccount.StatusEQ(service.StatusActive), unmarkedAntigravityExcludedPredicate(), unmarkedGrokExcludedPredicate()).
		Order(dbent.Asc(dbaccount.FieldPriority)).
		All(ctx)
	if err != nil {
		return nil, err
	}
	return r.accountsToService(ctx, accounts)
}

func (r *accountRepository) ListByPlatform(ctx context.Context, platform string) ([]service.Account, error) {
	accounts, err := r.client.Account.Query().
		Where(
			dbaccount.PlatformEQ(platform),
			dbaccount.StatusEQ(service.StatusActive),
		).
		Order(dbent.Asc(dbaccount.FieldPriority)).
		All(ctx)
	if err != nil {
		return nil, err
	}
	return r.accountsToService(ctx, accounts)
}

func (r *accountRepository) UpdateLastUsed(ctx context.Context, id int64) error {
	now := time.Now()
	_, err := r.client.Account.Update().
		Where(dbaccount.IDEQ(id)).
		SetLastUsedAt(now).
		Save(ctx)
	if err != nil {
		return err
	}
	payload := map[string]any{
		"last_used": map[string]int64{
			strconv.FormatInt(id, 10): now.Unix(),
		},
	}
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountLastUsed, &id, nil, payload); err != nil {
		logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue last used failed: account=%d err=%v", id, err)
	}
	return nil
}

func (r *accountRepository) BatchUpdateLastUsed(ctx context.Context, updates map[int64]time.Time) error {
	if len(updates) == 0 {
		return nil
	}

	ids := make([]int64, 0, len(updates))
	args := make([]any, 0, len(updates)*2+1)
	caseSQL := "UPDATE accounts SET last_used_at = CASE id"

	idx := 1
	for id, ts := range updates {
		caseSQL += " WHEN $" + itoa(idx) + " THEN $" + itoa(idx+1) + "::timestamptz"
		args = append(args, id, ts)
		ids = append(ids, id)
		idx += 2
	}

	caseSQL += " END, updated_at = NOW() WHERE id = ANY($" + itoa(idx) + ") AND deleted_at IS NULL"
	args = append(args, pq.Array(ids))

	_, err := r.sql.ExecContext(ctx, caseSQL, args...)
	if err != nil {
		return err
	}
	lastUsedPayload := make(map[string]int64, len(updates))
	for id, ts := range updates {
		lastUsedPayload[strconv.FormatInt(id, 10)] = ts.Unix()
	}
	payload := map[string]any{"last_used": lastUsedPayload}
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountLastUsed, nil, nil, payload); err != nil {
		logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue batch last used failed: err=%v", err)
	}
	return nil
}

func (r *accountRepository) SetError(ctx context.Context, id int64, errorMsg string) error {
	_, err := r.client.Account.Update().
		Where(dbaccount.IDEQ(id)).
		SetStatus(service.StatusError).
		SetErrorMessage(errorMsg).
		Save(ctx)
	if err != nil {
		return err
	}
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountChanged, &id, nil, nil); err != nil {
		logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue set error failed: account=%d err=%v", id, err)
	}
	r.syncSchedulerAccountSnapshot(ctx, id)
	return nil
}

// UpdateCredentials replaces only the credentials column. Token refresh used
// Update, which rewrote the whole row from the object read before the
// upstream call and so undid a rate limit, disable or usage sample written
// during that call.
func (r *accountRepository) UpdateCredentials(ctx context.Context, id int64, credentials map[string]any) error {
	payload, err := json.Marshal(normalizeJSONMap(credentials))
	if err != nil {
		return err
	}
	client := clientFromContext(ctx, r.client)
	result, err := client.ExecContext(ctx,
		"UPDATE accounts SET credentials = $1::jsonb, updated_at = NOW() WHERE id = $2 AND deleted_at IS NULL",
		string(payload), id)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return service.ErrAccountNotFound
	}
	r.afterCredentialsWrite(ctx, id)
	return nil
}

// MergeCredentials merges patch into the stored credentials (JSONB ||) when
// guard holds, in one statement.
func (r *accountRepository) MergeCredentials(ctx context.Context, id int64, patch map[string]any, guard service.CredentialsGuard) (bool, error) {
	if len(patch) == 0 {
		return false, nil
	}
	payload, err := json.Marshal(patch)
	if err != nil {
		return false, err
	}
	conds := []string{"id = $2", "deleted_at IS NULL"}
	args := []any{string(payload), id}
	if guard.AccessToken != "" {
		args = append(args, guard.AccessToken)
		conds = append(conds, "credentials->>'access_token' = $"+strconv.Itoa(len(args)))
	}
	for _, key := range guard.EmptyKeys {
		args = append(args, key)
		// [[:space:]] covers space, tab, newline, CR, VT, FF (ASCII
		// whitespace, as the providers' blank checks see project_id).
		conds = append(conds, "COALESCE(credentials->>$"+strconv.Itoa(len(args))+", '') ~ '^[[:space:]]*$'")
	}
	client := clientFromContext(ctx, r.client)
	result, err := client.ExecContext(ctx,
		"UPDATE accounts SET credentials = COALESCE(credentials, '{}'::jsonb) || $1::jsonb, updated_at = NOW() WHERE "+strings.Join(conds, " AND "),
		args...)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if affected == 0 {
		exists, existsErr := client.Account.Query().Where(dbaccount.IDEQ(id)).Exist(ctx)
		if existsErr != nil {
			return false, existsErr
		}
		if !exists {
			return false, service.ErrAccountNotFound
		}
		return false, nil
	}
	r.afterCredentialsWrite(ctx, id)
	return true, nil
}

// afterCredentialsWrite keeps Update's propagation: an outbox event and an
// immediate snapshot re-read from the database (never from a caller object).
func (r *accountRepository) afterCredentialsWrite(ctx context.Context, id int64) {
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountChanged, &id, nil, nil); err != nil {
		logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue credentials update failed: account=%d err=%v", id, err)
	}
	r.syncSchedulerAccountSnapshot(ctx, id)
}

// syncSchedulerAccountSnapshot 在账号状态变更时主动同步快照到调度器缓存。
// 当账号被设置为错误、禁用、不可调度或临时不可调度时调用，
// 确保调度器和粘性会话逻辑能及时感知账号的最新状态，避免继续使用不可用账号。
//
// syncSchedulerAccountSnapshot proactively syncs account snapshot to scheduler cache
// when account status changes. Called when account is set to error, disabled,
// unschedulable, or temporarily unschedulable, ensuring scheduler and sticky session
// logic can promptly detect the latest account state and avoid using unavailable accounts.
func (r *accountRepository) syncSchedulerAccountSnapshot(ctx context.Context, accountID int64) {
	if r == nil || r.schedulerCache == nil || accountID <= 0 {
		return
	}
	account, err := r.GetByID(ctx, accountID)
	if err != nil {
		logger.LegacyPrintf("repository.account", "[Scheduler] sync account snapshot read failed: id=%d err=%v", accountID, err)
		return
	}
	if err := r.schedulerCache.SetAccount(ctx, account); err != nil {
		logger.LegacyPrintf("repository.account", "[Scheduler] sync account snapshot write failed: id=%d err=%v", accountID, err)
	}
}

// SyncSchedulerAccountSnapshots re-reads the accounts from the database and
// rewrites their single-account scheduler cache keys (best effort).
func (r *accountRepository) SyncSchedulerAccountSnapshots(ctx context.Context, accountIDs []int64) {
	r.syncSchedulerAccountSnapshots(ctx, accountIDs)
}

func (r *accountRepository) syncSchedulerAccountSnapshots(ctx context.Context, accountIDs []int64) {
	if r == nil || r.schedulerCache == nil || len(accountIDs) == 0 {
		return
	}

	uniqueIDs := make([]int64, 0, len(accountIDs))
	seen := make(map[int64]struct{}, len(accountIDs))
	for _, id := range accountIDs {
		if id <= 0 {
			continue
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		uniqueIDs = append(uniqueIDs, id)
	}
	if len(uniqueIDs) == 0 {
		return
	}

	accounts, err := r.GetByIDs(ctx, uniqueIDs)
	if err != nil {
		logger.LegacyPrintf("repository.account", "[Scheduler] batch sync account snapshot read failed: count=%d err=%v", len(uniqueIDs), err)
		return
	}

	for _, account := range accounts {
		if account == nil {
			continue
		}
		if err := r.schedulerCache.SetAccount(ctx, account); err != nil {
			logger.LegacyPrintf("repository.account", "[Scheduler] batch sync account snapshot write failed: id=%d err=%v", account.ID, err)
		}
	}
}

func (r *accountRepository) ClearError(ctx context.Context, id int64) error {
	_, err := r.client.Account.Update().
		Where(dbaccount.IDEQ(id)).
		SetStatus(service.StatusActive).
		SetErrorMessage("").
		Save(ctx)
	if err != nil {
		return err
	}
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountChanged, &id, nil, nil); err != nil {
		logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue clear error failed: account=%d err=%v", id, err)
	}
	r.syncSchedulerAccountSnapshot(ctx, id)
	return nil
}

func (r *accountRepository) AddToGroup(ctx context.Context, accountID, groupID int64, priority int) error {
	err := r.addToGroupLocked(ctx, accountID, groupID, priority)
	if err != nil {
		// The pair exists: only a market listing of it maps to the market
		// conflict; a duplicate admin binding keeps its original error.
		if isUniqueConstraintViolation(err) {
			if market, qerr := r.client.AccountGroup.Query().
				Where(dbaccountgroup.AccountIDEQ(accountID), dbaccountgroup.GroupIDEQ(groupID),
					dbaccountgroup.SourceEQ(service.AccountGroupSourceMarket)).
				Exist(ctx); qerr == nil && market {
				return service.ErrMarketMembershipConflict
			}
		}
		// An ask tier refuses admin members (migration 139 trigger).
		return translateMarketTierGuardError(err)
	}
	payload := buildSchedulerGroupPayload([]int64{groupID})
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountGroupsChanged, &accountID, nil, payload); err != nil {
		logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue add to group failed: account=%d group=%d err=%v", accountID, groupID, err)
	}
	return nil
}

// addToGroupLocked inserts the admin binding after locking the account row
// (like BindGroups), so a guarded owner assignment (requireOnlyHostedGroupTx)
// never misses it.
func (r *accountRepository) addToGroupLocked(ctx context.Context, accountID, groupID int64, priority int) error {
	tx, err := r.client.Tx(ctx)
	if err != nil && !errors.Is(err, dbent.ErrTxStarted) {
		return err
	}
	txClient := r.client
	if err == nil {
		defer func() { _ = tx.Rollback() }()
		txClient = tx.Client()
	}
	if _, err := txClient.ExecContext(ctx, "SELECT 1 FROM accounts WHERE id = $1 FOR NO KEY UPDATE", accountID); err != nil {
		return err
	}
	if _, err := txClient.AccountGroup.Create().
		SetAccountID(accountID).
		SetGroupID(groupID).
		SetPriority(priority).
		Save(ctx); err != nil {
		return err
	}
	if tx != nil {
		return tx.Commit()
	}
	return nil
}

func (r *accountRepository) RemoveFromGroup(ctx context.Context, accountID, groupID int64) error {
	// Admin bindings only: a market listing is removed through its lifecycle.
	_, err := r.client.AccountGroup.Delete().
		Where(
			dbaccountgroup.AccountIDEQ(accountID),
			dbaccountgroup.GroupIDEQ(groupID),
			dbaccountgroup.SourceEQ(service.AccountGroupSourceAdmin),
		).
		Exec(ctx)
	if err != nil {
		return err
	}
	payload := buildSchedulerGroupPayload([]int64{groupID})
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountGroupsChanged, &accountID, nil, payload); err != nil {
		logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue remove from group failed: account=%d group=%d err=%v", accountID, groupID, err)
	}
	return nil
}

// GetGroups returns every group the account belongs to, from all
// membership sources (admin bindings and market listings); it is not a
// scheduling read.
func (r *accountRepository) GetGroups(ctx context.Context, accountID int64) ([]service.Group, error) {
	groups, err := r.client.Group.Query().
		Where(
			dbgroup.HasAccountsWith(dbaccount.IDEQ(accountID)),
		).
		All(ctx)
	if err != nil {
		return nil, err
	}

	outGroups := make([]service.Group, 0, len(groups))
	for i := range groups {
		outGroups = append(outGroups, *groupEntityToService(groups[i]))
	}
	return outGroups, nil
}

func (r *accountRepository) BindGroups(ctx context.Context, accountID int64, groupIDs []int64) error {
	existingGroupIDs, err := r.loadAccountGroupIDs(ctx, accountID)
	if err != nil {
		return err
	}
	// 使用事务保证删除旧绑定与创建新绑定的原子性
	tx, err := r.client.Tx(ctx)
	if err != nil && !errors.Is(err, dbent.ErrTxStarted) {
		return err
	}

	var txClient *dbent.Client
	if err == nil {
		defer func() { _ = tx.Rollback() }()
		txClient = tx.Client()
	} else {
		// 已处于外部事务中（ErrTxStarted），复用当前 client
		txClient = r.client
	}

	// Admin bindings only (market rows belong to the listing lifecycle). The
	// account row lock serializes this with listing writes, so the conflict
	// check below cannot race an owner listing the same pair.
	var accountPlatform string
	if err := scanSingleRow(ctx, txClient, "SELECT platform FROM accounts WHERE id = $1 AND deleted_at IS NULL FOR NO KEY UPDATE",
		[]any{accountID}, &accountPlatform); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return service.ErrAccountNotFound
		}
		return err
	}
	if (accountPlatform == service.PlatformAntigravity || accountPlatform == service.PlatformGrok) && len(groupIDs) > 0 {
		if err := lockAndValidateGroupsForAccountTx(ctx, txClient, accountPlatform, groupIDs); err != nil {
			return err
		}
	}
	if len(groupIDs) > 0 {
		conflict, err := txClient.AccountGroup.Query().
			Where(dbaccountgroup.AccountIDEQ(accountID), dbaccountgroup.GroupIDIn(groupIDs...),
				dbaccountgroup.SourceEQ(service.AccountGroupSourceMarket)).
			Exist(ctx)
		if err != nil {
			return err
		}
		if conflict {
			return service.ErrMarketMembershipConflict
		}
	}
	if _, err := txClient.AccountGroup.Delete().Where(
		dbaccountgroup.AccountIDEQ(accountID),
		dbaccountgroup.SourceEQ(service.AccountGroupSourceAdmin),
	).Exec(ctx); err != nil {
		return err
	}

	if len(groupIDs) > 0 {
		builders := make([]*dbent.AccountGroupCreate, 0, len(groupIDs))
		for i, groupID := range groupIDs {
			builders = append(builders, txClient.AccountGroup.Create().
				SetAccountID(accountID).
				SetGroupID(groupID).
				SetPriority(i+1),
			)
		}
		if _, err := txClient.AccountGroup.CreateBulk(builders...).Save(ctx); err != nil {
			// An ask tier refuses admin members (migration 139 trigger).
			return translateMarketTierGuardError(err)
		}
	}

	if tx != nil {
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	// Also when the new list is empty (the old groups' buckets must drop the
	// account); with no admin group left, a second event without a group
	// list rebuilds the account's ungrouped bucket.
	payload := buildSchedulerGroupPayload(mergeGroupIDs(existingGroupIDs, groupIDs))
	if payload != nil {
		if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountGroupsChanged, &accountID, nil, payload); err != nil {
			logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue bind groups failed: account=%d err=%v", accountID, err)
		}
	}
	if len(groupIDs) == 0 {
		if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountGroupsChanged, &accountID, nil, nil); err != nil {
			logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue bind groups (ungrouped) failed: account=%d err=%v", accountID, err)
		}
	}
	return nil
}

func (r *accountRepository) ListSchedulable(ctx context.Context) ([]service.Account, error) {
	now := time.Now()
	accounts, err := r.client.Account.Query().
		Where(
			dbaccount.StatusEQ(service.StatusActive),
			dbaccount.SchedulableEQ(true),
			tempUnschedulablePredicate(),
			ownerProxySchedulablePredicate(),
			notExpiredPredicate(now),
			dbaccount.Or(dbaccount.OverloadUntilIsNil(), dbaccount.OverloadUntilLTE(now)),
			dbaccount.Or(dbaccount.RateLimitResetAtIsNil(), dbaccount.RateLimitResetAtLTE(now)),
		).
		Order(dbent.Asc(dbaccount.FieldPriority)).
		All(ctx)
	if err != nil {
		return nil, err
	}
	return r.accountsToService(ctx, accounts)
}

func (r *accountRepository) ListSchedulableByGroupID(ctx context.Context, groupID int64) ([]service.Account, error) {
	return r.queryAccountsByGroup(ctx, groupID, accountGroupQueryOptions{
		status:      service.StatusActive,
		schedulable: true,
	})
}

func (r *accountRepository) ListSchedulableByPlatform(ctx context.Context, platform string) ([]service.Account, error) {
	now := time.Now()
	accounts, err := r.client.Account.Query().
		Where(
			dbaccount.PlatformEQ(platform),
			dbaccount.StatusEQ(service.StatusActive),
			dbaccount.SchedulableEQ(true),
			unmarkedAntigravityExcludedPredicate(),
			unmarkedGrokExcludedPredicate(),
			tempUnschedulablePredicate(),
			ownerProxySchedulablePredicate(),
			notExpiredPredicate(now),
			dbaccount.Or(dbaccount.OverloadUntilIsNil(), dbaccount.OverloadUntilLTE(now)),
			dbaccount.Or(dbaccount.RateLimitResetAtIsNil(), dbaccount.RateLimitResetAtLTE(now)),
		).
		Order(dbent.Asc(dbaccount.FieldPriority)).
		All(ctx)
	if err != nil {
		return nil, err
	}
	return r.accountsToService(ctx, accounts)
}

func (r *accountRepository) ListSchedulableByGroupIDAndPlatform(ctx context.Context, groupID int64, platform string) ([]service.Account, error) {
	// 单平台查询复用多平台逻辑，保持过滤条件与排序策略一致。
	return r.queryAccountsByGroup(ctx, groupID, accountGroupQueryOptions{
		status:      service.StatusActive,
		schedulable: true,
		platforms:   []string{platform},
	})
}

func (r *accountRepository) ListSchedulableByPlatforms(ctx context.Context, platforms []string) ([]service.Account, error) {
	if len(platforms) == 0 {
		return nil, nil
	}
	// 仅返回可调度的活跃账号，并过滤处于过载/限流窗口的账号。
	// 代理与分组信息统一在 accountsToService 中批量加载，避免 N+1 查询。
	now := time.Now()
	accounts, err := r.client.Account.Query().
		Where(
			dbaccount.PlatformIn(platforms...),
			dbaccount.StatusEQ(service.StatusActive),
			dbaccount.SchedulableEQ(true),
			unmarkedAntigravityExcludedPredicate(),
			unmarkedGrokExcludedPredicate(),
			tempUnschedulablePredicate(),
			ownerProxySchedulablePredicate(),
			notExpiredPredicate(now),
			dbaccount.Or(dbaccount.OverloadUntilIsNil(), dbaccount.OverloadUntilLTE(now)),
			dbaccount.Or(dbaccount.RateLimitResetAtIsNil(), dbaccount.RateLimitResetAtLTE(now)),
		).
		Order(dbent.Asc(dbaccount.FieldPriority)).
		All(ctx)
	if err != nil {
		return nil, err
	}
	return r.accountsToService(ctx, accounts)
}

func (r *accountRepository) ListSchedulableUngroupedByPlatform(ctx context.Context, platform string) ([]service.Account, error) {
	now := time.Now()
	accounts, err := r.client.Account.Query().
		Where(
			dbaccount.PlatformEQ(platform),
			dbaccount.StatusEQ(service.StatusActive),
			dbaccount.SchedulableEQ(true),
			unmarkedAntigravityExcludedPredicate(),
			unmarkedGrokExcludedPredicate(),
			dbaccount.Not(dbaccount.HasAccountGroups()),
			// Self-onboarded accounts never join the ungrouped pool (e.g.
			// after their owner group was deleted).
			dbaccount.SelfOnboardedEQ(false),
			tempUnschedulablePredicate(),
			ownerProxySchedulablePredicate(),
			notExpiredPredicate(now),
			dbaccount.Or(dbaccount.OverloadUntilIsNil(), dbaccount.OverloadUntilLTE(now)),
			dbaccount.Or(dbaccount.RateLimitResetAtIsNil(), dbaccount.RateLimitResetAtLTE(now)),
		).
		Order(dbent.Asc(dbaccount.FieldPriority)).
		All(ctx)
	if err != nil {
		return nil, err
	}
	return r.accountsToService(ctx, accounts)
}

func (r *accountRepository) ListSchedulableUngroupedByPlatforms(ctx context.Context, platforms []string) ([]service.Account, error) {
	if len(platforms) == 0 {
		return nil, nil
	}
	now := time.Now()
	accounts, err := r.client.Account.Query().
		Where(
			dbaccount.PlatformIn(platforms...),
			dbaccount.StatusEQ(service.StatusActive),
			dbaccount.SchedulableEQ(true),
			unmarkedAntigravityExcludedPredicate(),
			unmarkedGrokExcludedPredicate(),
			dbaccount.Not(dbaccount.HasAccountGroups()),
			// Self-onboarded accounts never join the ungrouped pool (e.g.
			// after their owner group was deleted).
			dbaccount.SelfOnboardedEQ(false),
			tempUnschedulablePredicate(),
			ownerProxySchedulablePredicate(),
			notExpiredPredicate(now),
			dbaccount.Or(dbaccount.OverloadUntilIsNil(), dbaccount.OverloadUntilLTE(now)),
			dbaccount.Or(dbaccount.RateLimitResetAtIsNil(), dbaccount.RateLimitResetAtLTE(now)),
		).
		Order(dbent.Asc(dbaccount.FieldPriority)).
		All(ctx)
	if err != nil {
		return nil, err
	}
	return r.accountsToService(ctx, accounts)
}

func (r *accountRepository) ListSchedulableByGroupIDAndPlatforms(ctx context.Context, groupID int64, platforms []string) ([]service.Account, error) {
	if len(platforms) == 0 {
		return nil, nil
	}
	// 复用按分组查询逻辑，保证分组优先级 + 账号优先级的排序与筛选一致。
	return r.queryAccountsByGroup(ctx, groupID, accountGroupQueryOptions{
		status:      service.StatusActive,
		schedulable: true,
		platforms:   platforms,
	})
}

func (r *accountRepository) SetRateLimited(ctx context.Context, id int64, resetAt time.Time) error {
	now := time.Now()
	if err := r.recordActiveRateLimitPauseWindow(ctx, id, now); err != nil {
		logger.LegacyPrintf("repository.account", "[CarpoolPause] record prior rate limit window failed: account=%d err=%v", id, err)
	}
	_, err := r.client.Account.Update().
		Where(dbaccount.IDEQ(id)).
		SetRateLimitedAt(now).
		SetRateLimitResetAt(resetAt).
		Save(ctx)
	if err != nil {
		return err
	}
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountChanged, &id, nil, nil); err != nil {
		logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue rate limit failed: account=%d err=%v", id, err)
	}
	r.syncSchedulerAccountSnapshot(ctx, id)
	return nil
}

func (r *accountRepository) SetModelRateLimit(ctx context.Context, id int64, scope string, resetAt time.Time) error {
	if scope == "" {
		return nil
	}
	now := time.Now().UTC()
	payload := map[string]string{
		"rate_limited_at":     now.Format(time.RFC3339),
		"rate_limit_reset_at": resetAt.UTC().Format(time.RFC3339),
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	client := clientFromContext(ctx, r.client)
	result, err := client.ExecContext(
		ctx,
		`UPDATE accounts SET
			extra = jsonb_set(
				jsonb_set(COALESCE(extra, '{}'::jsonb), '{model_rate_limits}'::text[], COALESCE(extra->'model_rate_limits', '{}'::jsonb), true),
				ARRAY['model_rate_limits', $1]::text[],
				$2::jsonb,
				true
			),
			updated_at = NOW()
		WHERE id = $3 AND deleted_at IS NULL`,
		scope,
		raw,
		id,
	)
	if err != nil {
		return err
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return service.ErrAccountNotFound
	}
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountChanged, &id, nil, nil); err != nil {
		logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue model rate limit failed: account=%d err=%v", id, err)
	}
	return nil
}

func (r *accountRepository) SetOverloaded(ctx context.Context, id int64, until time.Time) error {
	_, err := r.client.Account.Update().
		Where(dbaccount.IDEQ(id)).
		SetOverloadUntil(until).
		Save(ctx)
	if err != nil {
		return err
	}
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountChanged, &id, nil, nil); err != nil {
		logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue overload failed: account=%d err=%v", id, err)
	}
	return nil
}

func (r *accountRepository) SetTempUnschedulable(ctx context.Context, id int64, until time.Time, reason string) error {
	_, err := r.sql.ExecContext(ctx, `
		UPDATE accounts
		SET temp_unschedulable_until = $1,
			temp_unschedulable_reason = $2,
			updated_at = NOW()
		WHERE id = $3
			AND deleted_at IS NULL
			AND (temp_unschedulable_until IS NULL OR temp_unschedulable_until < $1)
	`, until, reason, id)
	if err != nil {
		return err
	}
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountChanged, &id, nil, nil); err != nil {
		logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue temp unschedulable failed: account=%d err=%v", id, err)
	}
	r.syncSchedulerAccountSnapshot(ctx, id)
	return nil
}

func (r *accountRepository) ClearTempUnschedulable(ctx context.Context, id int64) error {
	_, err := r.sql.ExecContext(ctx, `
		UPDATE accounts
		SET temp_unschedulable_until = NULL,
			temp_unschedulable_reason = NULL,
			updated_at = NOW()
		WHERE id = $1
			AND deleted_at IS NULL
	`, id)
	if err != nil {
		return err
	}
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountChanged, &id, nil, nil); err != nil {
		logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue clear temp unschedulable failed: account=%d err=%v", id, err)
	}
	return nil
}

func (r *accountRepository) ClearRateLimit(ctx context.Context, id int64) error {
	if err := r.recordActiveRateLimitPauseWindow(ctx, id, time.Now()); err != nil {
		logger.LegacyPrintf("repository.account", "[CarpoolPause] record rate limit window before clear failed: account=%d err=%v", id, err)
	}
	_, err := r.client.Account.Update().
		Where(dbaccount.IDEQ(id)).
		ClearRateLimitedAt().
		ClearRateLimitResetAt().
		ClearOverloadUntil().
		Save(ctx)
	if err != nil {
		return err
	}
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountChanged, &id, nil, nil); err != nil {
		logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue clear rate limit failed: account=%d err=%v", id, err)
	}
	r.syncSchedulerAccountSnapshot(ctx, id)
	return nil
}

// ClearQuotaSnapshot removes only locally observed provider quota-window state.
// It deliberately preserves credentials, account configuration, error state,
// overload state, temporary scheduling rules, and unrelated extra fields. The
// only model-level cooldown it drops is the Anthropic Fable one: it is written
// solely by the Fable 5h/7d_oi quota 429 handlers, so it is quota state too.
func (r *accountRepository) ClearQuotaSnapshot(ctx context.Context, id int64) error {
	result, err := r.sql.ExecContext(ctx, `
		UPDATE accounts
		SET extra = (COALESCE(extra, '{}'::jsonb)
				- 'session_window_utilization'
				- 'passive_usage_7d_utilization'
				- 'passive_usage_7d_reset'
				- 'passive_usage_7d_sonnet_utilization'
				- 'passive_usage_7d_sonnet_reset'
				- 'passive_usage_7d_oi_utilization'
				- 'passive_usage_7d_oi_reset'
				- 'passive_usage_sampled_at'
				- 'passive_usage_antigravity_quota'
				- 'passive_usage_antigravity_sampled_at'
				- 'passive_usage_antigravity_token_version'
				- 'passive_usage_antigravity_auth_version'
				- 'passive_usage_grok_quota'
				- 'passive_usage_grok_sampled_at'
				- 'passive_usage_grok_token_version'
				- 'passive_usage_grok_auth_version'
				- 'codex_primary_used_percent'
				- 'codex_primary_reset_after_seconds'
				- 'codex_primary_window_minutes'
				- 'codex_secondary_used_percent'
				- 'codex_secondary_reset_after_seconds'
				- 'codex_secondary_window_minutes'
				- 'codex_primary_over_secondary_percent'
				- 'codex_usage_updated_at'
				- 'codex_5h_used_percent'
				- 'codex_5h_reset_after_seconds'
				- 'codex_5h_window_minutes'
				- 'codex_5h_reset_at'
				- 'codex_7d_used_percent'
				- 'codex_7d_reset_after_seconds'
				- 'codex_7d_window_minutes'
				- 'codex_7d_reset_at')
				#- ARRAY['model_rate_limits', $2]::text[],
			session_window_start = NULL,
			session_window_end = NULL,
			session_window_status = NULL,
			rate_limited_at = NULL,
			rate_limit_reset_at = NULL,
			updated_at = NOW()
		WHERE id = $1 AND deleted_at IS NULL
	`, id, service.AnthropicFableRateLimitKey)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return service.ErrAccountNotFound
	}
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountChanged, &id, nil, nil); err != nil {
		logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue quota snapshot clear failed: account=%d err=%v", id, err)
	}
	r.syncSchedulerAccountSnapshot(ctx, id)
	return nil
}

func (r *accountRepository) ClearModelRateLimits(ctx context.Context, id int64) error {
	client := clientFromContext(ctx, r.client)
	result, err := client.ExecContext(
		ctx,
		"UPDATE accounts SET extra = COALESCE(extra, '{}'::jsonb) - 'model_rate_limits', updated_at = NOW() WHERE id = $1 AND deleted_at IS NULL",
		id,
	)
	if err != nil {
		return err
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return service.ErrAccountNotFound
	}
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountChanged, &id, nil, nil); err != nil {
		logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue clear model rate limit failed: account=%d err=%v", id, err)
	}
	return nil
}

func (r *accountRepository) UpdateSessionWindow(ctx context.Context, id int64, start, end *time.Time, status string) error {
	builder := r.client.Account.Update().
		Where(dbaccount.IDEQ(id)).
		SetSessionWindowStatus(status)
	if start != nil {
		builder.SetSessionWindowStart(*start)
	}
	if end != nil {
		builder.SetSessionWindowEnd(*end)
	}
	_, err := builder.Save(ctx)
	if err != nil {
		return err
	}
	// 触发调度器缓存更新（仅当窗口时间有变化时）
	if start != nil || end != nil {
		if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountChanged, &id, nil, nil); err != nil {
			logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue session window update failed: account=%d err=%v", id, err)
		}
	}
	return nil
}

func (r *accountRepository) SetSchedulable(ctx context.Context, id int64, schedulable bool) error {
	_, err := r.client.Account.Update().
		Where(dbaccount.IDEQ(id)).
		SetSchedulable(schedulable).
		Save(ctx)
	if err != nil {
		return err
	}
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountChanged, &id, nil, nil); err != nil {
		logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue schedulable change failed: account=%d err=%v", id, err)
	}
	if !schedulable {
		r.syncSchedulerAccountSnapshot(ctx, id)
	}
	return nil
}

func (r *accountRepository) AutoPauseExpiredAccounts(ctx context.Context, now time.Time) (int64, error) {
	result, err := r.sql.ExecContext(ctx, `
		UPDATE accounts
		SET schedulable = FALSE,
			updated_at = NOW()
		WHERE deleted_at IS NULL
			AND schedulable = TRUE
			AND auto_pause_on_expired = TRUE
			AND expires_at IS NOT NULL
			AND expires_at <= $1
	`, now)
	if err != nil {
		return 0, err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	if rows > 0 {
		if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventFullRebuild, nil, nil, nil); err != nil {
			logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue auto pause rebuild failed: err=%v", err)
		}
	}
	return rows, nil
}

func (r *accountRepository) UpdateExtra(ctx context.Context, id int64, updates map[string]any) error {
	if len(updates) == 0 {
		return nil
	}

	// 使用 JSONB 合并操作实现原子更新，避免读-改-写的并发丢失更新问题
	payload, err := json.Marshal(updates)
	if err != nil {
		return err
	}

	client := clientFromContext(ctx, r.client)
	result, err := client.ExecContext(
		ctx,
		"UPDATE accounts SET extra = COALESCE(extra, '{}'::jsonb) || $1::jsonb, updated_at = NOW() WHERE id = $2 AND deleted_at IS NULL",
		string(payload), id,
	)

	if err != nil {
		return err
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return service.ErrAccountNotFound
	}
	r.afterExtraUpdate(ctx, id, updates)
	return nil
}

// afterExtraUpdate refreshes the scheduler view after an extra merge: a
// bucket rebuild for scheduling keys, otherwise only the account snapshot.
func (r *accountRepository) afterExtraUpdate(ctx context.Context, id int64, updates map[string]any) {
	if shouldEnqueueSchedulerOutboxForExtraUpdates(updates) {
		if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountChanged, &id, nil, nil); err != nil {
			logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue extra update failed: account=%d err=%v", id, err)
		}
	} else {
		// 观测型 extra 字段不需要触发 bucket 重建，但仍同步单账号快照，
		// 让 sticky session / GetAccount 命中缓存时也能读到最新数据，
		// 同时避免缓存局部 patch 覆盖掉并发写入的其它账号字段。
		r.syncSchedulerAccountSnapshot(ctx, id)
	}
}

// quotaWindowRestartDropEpsilon absorbs float error in "stored - new >= drop".
const quotaWindowRestartDropEpsilon = 1e-9

// UpdateExtraDetectingWeeklyRestart merges updates and, against the locked
// stored values, records an automatic seven_day restart when the stored shared
// 7d sample has the same reset (within the match tolerance) and a utilization
// at least the minimum drop above obs. A manual restart for the same reset is
// kept. The sample itself is always merged.
func (r *accountRepository) UpdateExtraDetectingWeeklyRestart(ctx context.Context, id int64, updates map[string]any, obs service.WeeklyRestartObservation) (*service.QuotaWindowRestart, error) {
	if len(updates) == 0 {
		return nil, nil
	}
	payload, err := json.Marshal(updates)
	if err != nil {
		return nil, err
	}
	baseline := obs.Utilization
	restart := &service.QuotaWindowRestart{
		Start:               obs.ObservedAt.Truncate(time.Second),
		Reset:               obs.Reset,
		Source:              service.QuotaWindowRestartSourceAuto,
		BaselineUtilization: &baseline,
	}
	restartPayload, err := json.Marshal(map[string]any{
		"start":                restart.Start.Unix(),
		"reset":                restart.Reset.Unix(),
		"source":               restart.Source,
		"baseline_utilization": baseline,
	})
	if err != nil {
		return nil, err
	}
	client := clientFromContext(ctx, r.client)
	rows, err := client.QueryContext(ctx, `
		WITH cur AS (
			SELECT id, COALESCE(extra, '{}'::jsonb) AS extra
			FROM accounts
			WHERE id = $1 AND deleted_at IS NULL
			FOR UPDATE
		),
		d AS (
			SELECT id, extra,
				-- CASE (not AND) guards every cast: AND has no evaluation order in
				-- PostgreSQL, and a failed cast would drop the sample. numeric
				-- (not double precision) cannot overflow on odd stored values.
				CASE WHEN jsonb_typeof(extra->'passive_usage_7d_reset') = 'number'
						AND jsonb_typeof(extra->'passive_usage_7d_utilization') = 'number'
					THEN abs((extra->>'passive_usage_7d_reset')::numeric - $3::numeric) <= $4::numeric
						AND (extra->>'passive_usage_7d_utilization')::numeric - $5::numeric >= $6::numeric
						AND NOT CASE WHEN jsonb_typeof(extra->'quota_window_restarts'->'seven_day') = 'object'
								AND extra->'quota_window_restarts'->'seven_day'->>'source' = 'manual'
								AND jsonb_typeof(extra->'quota_window_restarts'->'seven_day'->'reset') = 'number'
							THEN abs((extra->'quota_window_restarts'->'seven_day'->>'reset')::numeric - $3::numeric) <= $4::numeric
							ELSE false END
					ELSE false END AS restarted
			FROM cur
		)
		UPDATE accounts a
		SET extra = CASE WHEN d.restarted THEN
				(d.extra || $2::jsonb) || jsonb_build_object('quota_window_restarts',
					(CASE WHEN jsonb_typeof(d.extra->'quota_window_restarts') = 'object'
						THEN d.extra->'quota_window_restarts' ELSE '{}'::jsonb END)
					|| jsonb_build_object('seven_day', $7::jsonb))
			ELSE d.extra || $2::jsonb END,
			updated_at = NOW()
		FROM d
		WHERE a.id = d.id
		RETURNING d.restarted`,
		id, string(payload), obs.Reset.Unix(), int64(quotaWindowRestartMatchToleranceSeconds),
		obs.Utilization, service.QuotaWindowRestartMinDrop-quotaWindowRestartDropEpsilon, string(restartPayload),
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, service.ErrAccountNotFound
	}
	var restarted bool
	if err := rows.Scan(&restarted); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	written := map[string]any{}
	for k, v := range updates {
		written[k] = v
	}
	if restarted {
		written[service.QuotaWindowRestartsExtraKey] = true
		logger.LegacyPrintf("repository.account", "[QuotaWindowRestart] auto seven_day restart: account=%d start=%d reset=%d utilization=%.4f",
			id, restart.Start.Unix(), restart.Reset.Unix(), obs.Utilization)
	}
	r.afterExtraUpdate(ctx, id, written)
	if !restarted {
		return nil, nil
	}
	return restart, nil
}

// quotaWindowRestartMatchToleranceSeconds mirrors the service's reset match tolerance.
const quotaWindowRestartMatchToleranceSeconds = 60

// SetQuotaWindowRestart stores or (restart == nil) removes one window's
// restart, leaving every other extra key untouched.
func (r *accountRepository) SetQuotaWindowRestart(ctx context.Context, id int64, window string, restart *service.QuotaWindowRestart) error {
	client := clientFromContext(ctx, r.client)
	var (
		result sql.Result
		err    error
	)
	if restart == nil {
		result, err = client.ExecContext(ctx, `
			UPDATE accounts
			SET extra = CASE WHEN jsonb_typeof(extra->'quota_window_restarts') = 'object'
					THEN jsonb_set(extra, '{quota_window_restarts}', (extra->'quota_window_restarts') - $2::text)
					ELSE COALESCE(extra, '{}'::jsonb) END,
				updated_at = NOW()
			WHERE id = $1 AND deleted_at IS NULL`, id, window)
	} else {
		value := map[string]any{
			"start":  restart.Start.Unix(),
			"reset":  restart.Reset.Unix(),
			"source": restart.Source,
		}
		if restart.BaselineUtilization != nil {
			value["baseline_utilization"] = *restart.BaselineUtilization
		}
		payload, marshalErr := json.Marshal(value)
		if marshalErr != nil {
			return marshalErr
		}
		result, err = client.ExecContext(ctx, `
			UPDATE accounts
			SET extra = COALESCE(extra, '{}'::jsonb) || jsonb_build_object('quota_window_restarts',
					(CASE WHEN jsonb_typeof(extra->'quota_window_restarts') = 'object'
						THEN extra->'quota_window_restarts' ELSE '{}'::jsonb END)
					|| jsonb_build_object($2::text, $3::jsonb)),
				updated_at = NOW()
			WHERE id = $1 AND deleted_at IS NULL`, id, window, string(payload))
	}
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return service.ErrAccountNotFound
	}
	r.afterExtraUpdate(ctx, id, map[string]any{service.QuotaWindowRestartsExtraKey: true})
	return nil
}

func shouldEnqueueSchedulerOutboxForExtraUpdates(updates map[string]any) bool {
	if len(updates) == 0 {
		return false
	}
	for key := range updates {
		if isSchedulerNeutralExtraKey(key) {
			continue
		}
		return true
	}
	return false
}

func isSchedulerNeutralExtraKey(key string) bool {
	key = strings.TrimSpace(key)
	if key == "" {
		return false
	}
	if _, ok := schedulerNeutralExtraKeys[key]; ok {
		return true
	}
	for _, prefix := range schedulerNeutralExtraKeyPrefixes {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return false
}

func (r *accountRepository) BulkUpdate(ctx context.Context, ids []int64, updates service.AccountBulkUpdate) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}

	setClauses := make([]string, 0, 8)
	args := make([]any, 0, 8)

	idx := 1
	if updates.Name != nil {
		setClauses = append(setClauses, "name = $"+itoa(idx))
		args = append(args, *updates.Name)
		idx++
	}
	if updates.ProxyID != nil {
		// 0 表示清除代理（前端发送 0 而不是 null 来表达清除意图）
		if *updates.ProxyID == 0 {
			setClauses = append(setClauses, "proxy_id = NULL")
		} else {
			setClauses = append(setClauses, "proxy_id = $"+itoa(idx))
			args = append(args, *updates.ProxyID)
			idx++
		}
	}
	if updates.Concurrency != nil {
		setClauses = append(setClauses, "concurrency = $"+itoa(idx))
		args = append(args, *updates.Concurrency)
		idx++
	}
	if updates.Priority != nil {
		setClauses = append(setClauses, "priority = $"+itoa(idx))
		args = append(args, *updates.Priority)
		idx++
	}
	if updates.RateMultiplier != nil {
		setClauses = append(setClauses, "rate_multiplier = $"+itoa(idx))
		args = append(args, *updates.RateMultiplier)
		idx++
	}
	if updates.PaygDiscountMultiplier != nil {
		setClauses = append(setClauses, "payg_discount_multiplier = $"+itoa(idx))
		args = append(args, *updates.PaygDiscountMultiplier)
		idx++
	}
	if updates.LoadFactor != nil {
		if *updates.LoadFactor <= 0 {
			setClauses = append(setClauses, "load_factor = NULL")
		} else {
			setClauses = append(setClauses, "load_factor = $"+itoa(idx))
			args = append(args, *updates.LoadFactor)
			idx++
		}
	}
	if updates.Status != nil {
		setClauses = append(setClauses, "status = $"+itoa(idx))
		args = append(args, *updates.Status)
		idx++
	}
	if updates.Schedulable != nil {
		setClauses = append(setClauses, "schedulable = $"+itoa(idx))
		args = append(args, *updates.Schedulable)
		idx++
	}
	// JSONB 需要合并而非覆盖，使用 raw SQL 保持旧行为。
	if len(updates.Credentials) > 0 {
		payload, err := json.Marshal(updates.Credentials)
		if err != nil {
			return 0, err
		}
		setClauses = append(setClauses, "credentials = COALESCE(credentials, '{}'::jsonb) || $"+itoa(idx)+"::jsonb")
		args = append(args, payload)
		idx++
	}
	if len(updates.Extra) > 0 || len(updates.ExtraDefaults) > 0 || len(updates.ExtraDeleteKeys) > 0 {
		patch := updates.Extra
		if patch == nil {
			patch = map[string]any{}
		}
		payload, err := json.Marshal(patch)
		if err != nil {
			return 0, err
		}
		merged := "(COALESCE(extra, '{}'::jsonb) || $" + itoa(idx) + "::jsonb)"
		args = append(args, payload)
		idx++
		if len(updates.ExtraDefaults) > 0 {
			defaults, err := json.Marshal(updates.ExtraDefaults)
			if err != nil {
				return 0, err
			}
			// Defaults fill only keys that are missing or JSON null in this
			// row's merged extra, evaluated per row inside this statement.
			merged = merged + " || ($" + itoa(idx) + "::jsonb - ARRAY(SELECT e.key FROM jsonb_each(" + merged + ") AS e WHERE e.value <> 'null'::jsonb))"
			args = append(args, defaults)
			idx++
		}
		if len(updates.ExtraDeleteKeys) > 0 {
			merged = "(" + merged + " - $" + itoa(idx) + "::text[])"
			args = append(args, pq.Array(updates.ExtraDeleteKeys))
			idx++
		}
		setClauses = append(setClauses, "extra = "+merged)
	}

	if len(setClauses) == 0 {
		return 0, nil
	}

	setClauses = append(setClauses, "updated_at = NOW()")

	query := "UPDATE accounts SET " + joinClauses(setClauses, ", ") + " WHERE id = ANY($" + itoa(idx) + ") AND deleted_at IS NULL"
	args = append(args, pq.Array(ids))

	result, err := r.sql.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	if rows > 0 {
		payload := map[string]any{"account_ids": ids}
		if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountBulkChanged, nil, nil, payload); err != nil {
			logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue bulk update failed: err=%v", err)
		}
		shouldSync := false
		if updates.Status != nil && (*updates.Status == service.StatusError || *updates.Status == service.StatusDisabled) {
			shouldSync = true
		}
		if updates.Schedulable != nil && !*updates.Schedulable {
			shouldSync = true
		}
		if updates.PaygDiscountMultiplier != nil {
			shouldSync = true
		}
		if bulkUpdatesTouchClientOSRouting(updates) {
			shouldSync = true
		}
		if shouldSync {
			r.syncSchedulerAccountSnapshots(ctx, ids)
		}
	}
	return rows, nil
}

func bulkUpdatesTouchClientOSRouting(updates service.AccountBulkUpdate) bool {
	if updates.Extra != nil {
		if _, ok := updates.Extra[service.ClientOSRoutingModeKey]; ok {
			return true
		}
		if _, ok := updates.Extra[service.ClientOSRoutingTargetsKey]; ok {
			return true
		}
	}
	for _, key := range updates.ExtraDeleteKeys {
		if key == service.ClientOSRoutingModeKey || key == service.ClientOSRoutingTargetsKey {
			return true
		}
	}
	return false
}

type accountGroupQueryOptions struct {
	status      string
	schedulable bool
	platforms   []string // 允许的多个平台，空切片表示不进行平台过滤
}

func (r *accountRepository) queryAccountsByGroup(ctx context.Context, groupID int64, opts accountGroupQueryOptions) ([]service.Account, error) {
	q := r.client.AccountGroup.Query().Where(dbaccountgroup.GroupIDEQ(groupID))
	if !opts.schedulable {
		// Admin listings (ListByGroup): admin rows only.
		q = q.Where(dispatchableAccountGroupPredicate())
	}
	// Scheduling reads return market members too (they exist only in market
	// tiers); the gateway's market classification decides per request.

	// 通过 account_groups 中间表查询账号，并按需叠加状态/平台/调度能力过滤。
	preds := make([]dbpredicate.Account, 0, 6)
	preds = append(preds, dbaccount.DeletedAtIsNil())
	if opts.status != "" {
		preds = append(preds, dbaccount.StatusEQ(opts.status))
	}
	if len(opts.platforms) > 0 {
		preds = append(preds, dbaccount.PlatformIn(opts.platforms...))
	}
	if opts.schedulable && len(opts.platforms) > 0 {
		preds = append(preds, unmarkedAntigravityExcludedPredicate(), unmarkedGrokExcludedPredicate())
	}
	if opts.schedulable {
		now := time.Now()
		preds = append(preds,
			dbaccount.SchedulableEQ(true),
			tempUnschedulablePredicate(),
			ownerProxySchedulablePredicate(),
			notExpiredPredicate(now),
			dbaccount.Or(dbaccount.OverloadUntilIsNil(), dbaccount.OverloadUntilLTE(now)),
			dbaccount.Or(dbaccount.RateLimitResetAtIsNil(), dbaccount.RateLimitResetAtLTE(now)),
		)
	}

	if len(preds) > 0 {
		q = q.Where(dbaccountgroup.HasAccountWith(preds...))
	}

	groups, err := q.
		Order(
			dbaccountgroup.ByPriority(),
			dbaccountgroup.ByAccountField(dbaccount.FieldPriority),
		).
		WithAccount().
		All(ctx)
	if err != nil {
		return nil, err
	}

	orderedIDs := make([]int64, 0, len(groups))
	accountMap := make(map[int64]*dbent.Account, len(groups))
	for _, ag := range groups {
		if ag.Edges.Account == nil {
			continue
		}
		if _, exists := accountMap[ag.AccountID]; exists {
			continue
		}
		accountMap[ag.AccountID] = ag.Edges.Account
		orderedIDs = append(orderedIDs, ag.AccountID)
	}

	accounts := make([]*dbent.Account, 0, len(orderedIDs))
	for _, id := range orderedIDs {
		if acc, ok := accountMap[id]; ok {
			accounts = append(accounts, acc)
		}
	}

	return r.accountsToService(ctx, accounts)
}

func (r *accountRepository) accountsToService(ctx context.Context, accounts []*dbent.Account) ([]service.Account, error) {
	if len(accounts) == 0 {
		return []service.Account{}, nil
	}

	accountIDs := make([]int64, 0, len(accounts))
	proxyIDs := make([]int64, 0, len(accounts))
	for _, acc := range accounts {
		accountIDs = append(accountIDs, acc.ID)
		if acc.ProxyID != nil {
			proxyIDs = append(proxyIDs, *acc.ProxyID)
		}
	}

	proxyMap, err := r.loadProxies(ctx, proxyIDs)
	if err != nil {
		return nil, err
	}
	carpoolUsers, err := r.loadCarpoolUsers(ctx, accountIDs)
	if err != nil {
		return nil, err
	}
	carpoolAPIKeys, err := r.loadCarpoolAPIKeys(ctx, accountIDs)
	if err != nil {
		return nil, err
	}
	groupsByAccount, groupIDsByAccount, accountGroupsByAccount, marketGroupIDsByAccount, err := r.loadAccountGroupsWithMarket(ctx, accountIDs)
	if err != nil {
		return nil, err
	}
	marketListings, err := r.loadMarketListingSnapshots(ctx, marketGroupIDsByAccount)
	if err != nil {
		return nil, err
	}

	outAccounts := make([]service.Account, 0, len(accounts))
	for _, acc := range accounts {
		out := accountEntityToService(acc)
		if out == nil {
			continue
		}
		out.CarpoolUserIDs = carpoolUsers[acc.ID]
		out.CarpoolAPIKeys = carpoolAPIKeys[acc.ID]
		if acc.ProxyID != nil {
			if proxy, ok := proxyMap[*acc.ProxyID]; ok {
				out.Proxy = proxy
			}
		}
		if groups, ok := groupsByAccount[acc.ID]; ok {
			out.Groups = groups
		}
		if groupIDs, ok := groupIDsByAccount[acc.ID]; ok {
			out.GroupIDs = groupIDs
		}
		if ags, ok := accountGroupsByAccount[acc.ID]; ok {
			out.AccountGroups = ags
		}
		out.MarketGroupIDs = marketGroupIDsByAccount[acc.ID]
		out.MarketListing = marketListings[acc.ID]
		outAccounts = append(outAccounts, *out)
	}

	return outAccounts, nil
}

// unmarkedAntigravityExcludedPredicate drops antigravity rows without the
// agy_v2 marker (credentials @> {"agy_v2": true}, a JSON boolean): historical
// antigravity accounts are archived and never listed for scheduling or token
// refresh. Rows of other platforms are unaffected. The antigravity switches
// are checked by the service layer, not here.
func unmarkedAntigravityExcludedPredicate() dbpredicate.Account {
	return dbpredicate.Account(func(s *entsql.Selector) {
		s.Where(entsql.Or(
			entsql.NEQ(s.C(dbaccount.FieldPlatform), service.PlatformAntigravity),
			entsql.ExprP(s.C(dbaccount.FieldCredentials)+` @> '{"`+service.AntigravityAccountMarkerKey+`": true}'::jsonb`),
		))
	})
}

// unmarkedGrokExcludedPredicate drops grok rows without the grok_v1 marker
// (credentials @> {"grok_v1": true}, a JSON boolean). Rows of other platforms
// are unaffected.
func unmarkedGrokExcludedPredicate() dbpredicate.Account {
	return dbpredicate.Account(func(s *entsql.Selector) {
		s.Where(entsql.Or(
			entsql.NEQ(s.C(dbaccount.FieldPlatform), service.PlatformGrok),
			entsql.ExprP(s.C(dbaccount.FieldCredentials)+` @> '{"`+service.GrokAccountMarkerKey+`": true}'::jsonb`),
		))
	})
}

func tempUnschedulablePredicate() dbpredicate.Account {
	return dbpredicate.Account(func(s *entsql.Selector) {
		col := s.C("temp_unschedulable_until")
		s.Where(entsql.Or(
			entsql.IsNull(col),
			entsql.LTE(col, entsql.Expr("NOW()")),
		))
	})
}

// ownerProxySchedulablePredicate mirrors Account.IsOwnerOrProxyBlocked: no
// owner pause or withdraw request, and a self-onboarded account only with a
// live, active proxy.
func ownerProxySchedulablePredicate() dbpredicate.Account {
	return dbaccount.And(
		dbaccount.OwnerPausedAtIsNil(),
		dbaccount.OwnerWithdrawRequestedAtIsNil(),
		dbaccount.Or(
			dbaccount.SelfOnboardedEQ(false),
			dbaccount.HasProxyWith(
				dbproxy.DeletedAtIsNil(),
				dbproxy.StatusEQ(service.StatusActive),
				dbproxy.HostNEQ(""),
			),
		),
	)
}

func notExpiredPredicate(now time.Time) dbpredicate.Account {
	return dbaccount.Or(
		dbaccount.ExpiresAtIsNil(),
		dbaccount.ExpiresAtGT(now),
		dbaccount.AutoPauseOnExpiredEQ(false),
	)
}

func (r *accountRepository) loadProxies(ctx context.Context, proxyIDs []int64) (map[int64]*service.Proxy, error) {
	proxyMap := make(map[int64]*service.Proxy)
	if len(proxyIDs) == 0 {
		return proxyMap, nil
	}

	proxies, err := r.client.Proxy.Query().Where(dbproxy.IDIn(proxyIDs...)).All(ctx)
	if err != nil {
		return nil, err
	}

	for _, p := range proxies {
		proxyMap[p.ID] = proxyEntityToService(p)
	}
	return proxyMap, nil
}

// loadMarketListingSnapshots loads the listed-row snapshot of the accounts
// that have a market membership (no query when none has one).
func (r *accountRepository) loadMarketListingSnapshots(ctx context.Context, marketGroupIDsByAccount map[int64][]int64) (map[int64]*service.AccountMarketListing, error) {
	out := make(map[int64]*service.AccountMarketListing)
	if len(marketGroupIDsByAccount) == 0 || r.sql == nil {
		return out, nil
	}
	ids := make([]int64, 0, len(marketGroupIDsByAccount))
	for id := range marketGroupIDsByAccount {
		ids = append(ids, id)
	}
	rows, err := r.sql.QueryContext(ctx, `
		SELECT account_id, owner_user_id, selected_group_id, version, ask_rate::text
		FROM account_market_listings
		WHERE account_id = ANY($1) AND status = 'listed' AND selected_group_id IS NOT NULL`, pq.Array(ids))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			accountID int64
			l         service.AccountMarketListing
			ask       sql.NullString
		)
		// reserved_* are never read (no reservations).
		if err := rows.Scan(&accountID, &l.OwnerUserID, &l.GroupID, &l.Version, &ask); err != nil {
			return nil, err
		}
		// Free pricing: the ask is part of the listing snapshot (an ask
		// change bumps the version and rewrites the snapshot).
		l.AskRate = marketRateFromNull(ask)
		out[accountID] = &l
	}
	return out, rows.Err()
}

// loadAccountGroupsWithMarket splits memberships: dispatchable (admin) rows
// fill the first three maps, market rows only the last one.
func (r *accountRepository) loadAccountGroupsWithMarket(ctx context.Context, accountIDs []int64) (map[int64][]*service.Group, map[int64][]int64, map[int64][]service.AccountGroup, map[int64][]int64, error) {
	groupsByAccount := make(map[int64][]*service.Group)
	groupIDsByAccount := make(map[int64][]int64)
	accountGroupsByAccount := make(map[int64][]service.AccountGroup)
	marketGroupIDsByAccount := make(map[int64][]int64)

	if len(accountIDs) == 0 {
		return groupsByAccount, groupIDsByAccount, accountGroupsByAccount, marketGroupIDsByAccount, nil
	}

	entries, err := r.client.AccountGroup.Query().
		Where(dbaccountgroup.AccountIDIn(accountIDs...)).
		WithGroup().
		Order(dbaccountgroup.ByAccountID(), dbaccountgroup.ByPriority()).
		All(ctx)
	if err != nil {
		return nil, nil, nil, nil, err
	}

	for _, ag := range entries {
		if !isDispatchableAccountGroupSource(ag.Source) {
			marketGroupIDsByAccount[ag.AccountID] = append(marketGroupIDsByAccount[ag.AccountID], ag.GroupID)
			continue
		}
		groupSvc := groupEntityToService(ag.Edges.Group)
		agSvc := service.AccountGroup{
			AccountID: ag.AccountID,
			GroupID:   ag.GroupID,
			Priority:  ag.Priority,
			CreatedAt: ag.CreatedAt,
			Group:     groupSvc,
		}
		accountGroupsByAccount[ag.AccountID] = append(accountGroupsByAccount[ag.AccountID], agSvc)
		groupIDsByAccount[ag.AccountID] = append(groupIDsByAccount[ag.AccountID], ag.GroupID)
		if groupSvc != nil {
			groupsByAccount[ag.AccountID] = append(groupsByAccount[ag.AccountID], groupSvc)
		}
	}

	return groupsByAccount, groupIDsByAccount, accountGroupsByAccount, marketGroupIDsByAccount, nil
}

func (r *accountRepository) loadAccountGroupIDs(ctx context.Context, accountID int64) ([]int64, error) {
	entries, err := r.client.AccountGroup.
		Query().
		Where(dbaccountgroup.AccountIDEQ(accountID)).
		All(ctx)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(entries))
	for _, entry := range entries {
		ids = append(ids, entry.GroupID)
	}
	return ids, nil
}

func mergeGroupIDs(a []int64, b []int64) []int64 {
	seen := make(map[int64]struct{}, len(a)+len(b))
	out := make([]int64, 0, len(a)+len(b))
	for _, id := range a {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	for _, id := range b {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func buildSchedulerGroupPayload(groupIDs []int64) map[string]any {
	if len(groupIDs) == 0 {
		return nil
	}
	return map[string]any{"group_ids": groupIDs}
}

func accountEntityToService(m *dbent.Account) *service.Account {
	if m == nil {
		return nil
	}

	rateMultiplier := m.RateMultiplier
	paygDiscountMultiplier := m.PaygDiscountMultiplier

	return &service.Account{
		ID:                       m.ID,
		Name:                     m.Name,
		Notes:                    m.Notes,
		Platform:                 m.Platform,
		Type:                     m.Type,
		Credentials:              copyJSONMap(m.Credentials),
		Extra:                    copyJSONMap(m.Extra),
		ProxyID:                  m.ProxyID,
		Concurrency:              m.Concurrency,
		Priority:                 m.Priority,
		RateMultiplier:           &rateMultiplier,
		PaygDiscountMultiplier:   &paygDiscountMultiplier,
		LoadFactor:               m.LoadFactor,
		OwnerUserID:              copyInt64Ptr(m.OwnerUserID),
		UpstreamAccountUUID:      copyStringPtr(m.UpstreamAccountUUID),
		SelfOnboarded:            m.SelfOnboarded,
		OwnerPausedAt:            m.OwnerPausedAt,
		OwnerWithdrawRequestedAt: m.OwnerWithdrawRequestedAt,
		ClaudePlanKind:           copyStringPtr(m.ClaudePlanKind),
		HostedPlanKind:           coalesceStringPtr(m.HostedPlanKind, m.ClaudePlanKind),
		Status:                   m.Status,
		ErrorMessage:             derefString(m.ErrorMessage),
		ErrorAt:                  m.ErrorAt,
		LastUsedAt:               m.LastUsedAt,
		ExpiresAt:                m.ExpiresAt,
		AutoPauseOnExpired:       m.AutoPauseOnExpired,
		CreatedAt:                m.CreatedAt,
		UpdatedAt:                m.UpdatedAt,
		Schedulable:              m.Schedulable,
		RateLimitedAt:            m.RateLimitedAt,
		RateLimitResetAt:         m.RateLimitResetAt,
		OverloadUntil:            m.OverloadUntil,
		TempUnschedulableUntil:   m.TempUnschedulableUntil,
		TempUnschedulableReason:  derefString(m.TempUnschedulableReason),
		SessionWindowStart:       m.SessionWindowStart,
		SessionWindowEnd:         m.SessionWindowEnd,
		SessionWindowStatus:      derefString(m.SessionWindowStatus),
	}
}

func normalizeJSONMap(in map[string]any) map[string]any {
	if in == nil {
		return map[string]any{}
	}
	return in
}

func copyJSONMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func joinClauses(clauses []string, sep string) string {
	if len(clauses) == 0 {
		return ""
	}
	out := clauses[0]
	for i := 1; i < len(clauses); i++ {
		out += sep + clauses[i]
	}
	return out
}

func itoa(v int) string {
	return strconv.Itoa(v)
}

// nowUTC is a SQL expression to generate a UTC RFC3339 timestamp string.
const nowUTC = `to_char(NOW() AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"')`

// dailyExpiredExpr is a SQL expression that evaluates to TRUE when daily quota period has expired.
// Supports both rolling (24h from start) and fixed (pre-computed reset_at) modes.
const dailyExpiredExpr = `(
	CASE WHEN COALESCE(extra->>'quota_daily_reset_mode', 'rolling') = 'fixed'
	THEN NOW() >= COALESCE((extra->>'quota_daily_reset_at')::timestamptz, '1970-01-01'::timestamptz)
	ELSE COALESCE((extra->>'quota_daily_start')::timestamptz, '1970-01-01'::timestamptz)
		+ '24 hours'::interval <= NOW()
	END
)`

// weeklyExpiredExpr is a SQL expression that evaluates to TRUE when weekly quota period has expired.
const weeklyExpiredExpr = `(
	CASE WHEN COALESCE(extra->>'quota_weekly_reset_mode', 'rolling') = 'fixed'
	THEN NOW() >= COALESCE((extra->>'quota_weekly_reset_at')::timestamptz, '1970-01-01'::timestamptz)
	ELSE COALESCE((extra->>'quota_weekly_start')::timestamptz, '1970-01-01'::timestamptz)
		+ '168 hours'::interval <= NOW()
	END
)`

// nextDailyResetAtExpr is a SQL expression to compute the next daily reset_at when a reset occurs.
// For fixed mode: computes the next future reset time based on NOW(), timezone, and configured hour.
// This correctly handles long-inactive accounts by jumping directly to the next valid reset point.
const nextDailyResetAtExpr = `(
	CASE WHEN COALESCE(extra->>'quota_daily_reset_mode', 'rolling') = 'fixed'
	THEN to_char((
		-- Compute today's reset point in the configured timezone, then pick next future one
		CASE WHEN NOW() >= (
			date_trunc('day', NOW() AT TIME ZONE COALESCE(extra->>'quota_reset_timezone', 'UTC'))
			+ (COALESCE((extra->>'quota_daily_reset_hour')::int, 0) || ' hours')::interval
		) AT TIME ZONE COALESCE(extra->>'quota_reset_timezone', 'UTC')
		-- NOW() is at or past today's reset point → next reset is tomorrow
		THEN (
			date_trunc('day', NOW() AT TIME ZONE COALESCE(extra->>'quota_reset_timezone', 'UTC'))
			+ (COALESCE((extra->>'quota_daily_reset_hour')::int, 0) || ' hours')::interval
			+ '1 day'::interval
		) AT TIME ZONE COALESCE(extra->>'quota_reset_timezone', 'UTC')
		-- NOW() is before today's reset point → next reset is today
		ELSE (
			date_trunc('day', NOW() AT TIME ZONE COALESCE(extra->>'quota_reset_timezone', 'UTC'))
			+ (COALESCE((extra->>'quota_daily_reset_hour')::int, 0) || ' hours')::interval
		) AT TIME ZONE COALESCE(extra->>'quota_reset_timezone', 'UTC')
		END
	) AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')
	ELSE NULL END
)`

// nextWeeklyResetAtExpr is a SQL expression to compute the next weekly reset_at when a reset occurs.
// For fixed mode: computes the next future reset time based on NOW(), timezone, configured day and hour.
// This correctly handles long-inactive accounts by jumping directly to the next valid reset point.
const nextWeeklyResetAtExpr = `(
	CASE WHEN COALESCE(extra->>'quota_weekly_reset_mode', 'rolling') = 'fixed'
	THEN to_char((
		-- Compute this week's reset point in the configured timezone
		-- Step 1: get today's date at reset hour in configured tz
		-- Step 2: compute days forward to target weekday
		-- Step 3: if same day but past reset hour, advance 7 days
		CASE
		WHEN (
			-- days_forward = (target_day - current_day + 7) % 7
			(COALESCE((extra->>'quota_weekly_reset_day')::int, 1)
			 - EXTRACT(DOW FROM NOW() AT TIME ZONE COALESCE(extra->>'quota_reset_timezone', 'UTC'))::int
			 + 7) % 7
		) = 0 AND NOW() >= (
			date_trunc('day', NOW() AT TIME ZONE COALESCE(extra->>'quota_reset_timezone', 'UTC'))
			+ (COALESCE((extra->>'quota_weekly_reset_hour')::int, 0) || ' hours')::interval
		) AT TIME ZONE COALESCE(extra->>'quota_reset_timezone', 'UTC')
		-- Same weekday and past reset hour → next week
		THEN (
			date_trunc('day', NOW() AT TIME ZONE COALESCE(extra->>'quota_reset_timezone', 'UTC'))
			+ (COALESCE((extra->>'quota_weekly_reset_hour')::int, 0) || ' hours')::interval
			+ '7 days'::interval
		) AT TIME ZONE COALESCE(extra->>'quota_reset_timezone', 'UTC')
		ELSE (
			-- Advance to target weekday this week (or next if days_forward > 0)
			date_trunc('day', NOW() AT TIME ZONE COALESCE(extra->>'quota_reset_timezone', 'UTC'))
			+ (COALESCE((extra->>'quota_weekly_reset_hour')::int, 0) || ' hours')::interval
			+ ((
				(COALESCE((extra->>'quota_weekly_reset_day')::int, 1)
				 - EXTRACT(DOW FROM NOW() AT TIME ZONE COALESCE(extra->>'quota_reset_timezone', 'UTC'))::int
				 + 7) % 7
			) || ' days')::interval
		) AT TIME ZONE COALESCE(extra->>'quota_reset_timezone', 'UTC')
		END
	) AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')
	ELSE NULL END
)`

// IncrementQuotaUsed 原子递增账号的配额用量（总/日/周三个维度）
// 日/周额度在周期过期时自动重置为 0 再递增。
// 支持滚动窗口（rolling）和固定时间（fixed）两种重置模式。
func (r *accountRepository) IncrementQuotaUsed(ctx context.Context, id int64, amount float64) error {
	rows, err := r.sql.QueryContext(ctx,
		`UPDATE accounts SET extra = (
			COALESCE(extra, '{}'::jsonb)
			-- 总额度：始终递增
			|| jsonb_build_object('quota_used', COALESCE((extra->>'quota_used')::numeric, 0) + $1)
			-- 日额度：仅在 quota_daily_limit > 0 时处理
			|| CASE WHEN COALESCE((extra->>'quota_daily_limit')::numeric, 0) > 0 THEN
				jsonb_build_object(
					'quota_daily_used',
					CASE WHEN `+dailyExpiredExpr+`
					THEN $1
					ELSE COALESCE((extra->>'quota_daily_used')::numeric, 0) + $1 END,
					'quota_daily_start',
					CASE WHEN `+dailyExpiredExpr+`
					THEN `+nowUTC+`
					ELSE COALESCE(extra->>'quota_daily_start', `+nowUTC+`) END
				)
				-- 固定模式重置时更新下次重置时间
				|| CASE WHEN `+dailyExpiredExpr+` AND `+nextDailyResetAtExpr+` IS NOT NULL
				   THEN jsonb_build_object('quota_daily_reset_at', `+nextDailyResetAtExpr+`)
				   ELSE '{}'::jsonb END
			ELSE '{}'::jsonb END
			-- 周额度：仅在 quota_weekly_limit > 0 时处理
			|| CASE WHEN COALESCE((extra->>'quota_weekly_limit')::numeric, 0) > 0 THEN
				jsonb_build_object(
					'quota_weekly_used',
					CASE WHEN `+weeklyExpiredExpr+`
					THEN $1
					ELSE COALESCE((extra->>'quota_weekly_used')::numeric, 0) + $1 END,
					'quota_weekly_start',
					CASE WHEN `+weeklyExpiredExpr+`
					THEN `+nowUTC+`
					ELSE COALESCE(extra->>'quota_weekly_start', `+nowUTC+`) END
				)
				-- 固定模式重置时更新下次重置时间
				|| CASE WHEN `+weeklyExpiredExpr+` AND `+nextWeeklyResetAtExpr+` IS NOT NULL
				   THEN jsonb_build_object('quota_weekly_reset_at', `+nextWeeklyResetAtExpr+`)
				   ELSE '{}'::jsonb END
			ELSE '{}'::jsonb END
		), updated_at = NOW()
		WHERE id = $2 AND deleted_at IS NULL
		RETURNING
			COALESCE((extra->>'quota_used')::numeric, 0),
			COALESCE((extra->>'quota_limit')::numeric, 0)`,
		amount, id)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()

	var newUsed, limit float64
	if rows.Next() {
		if err := rows.Scan(&newUsed, &limit); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}

	// 任一维度配额刚超限时触发调度快照刷新
	if limit > 0 && newUsed >= limit && (newUsed-amount) < limit {
		if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountChanged, &id, nil, nil); err != nil {
			logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue quota exceeded failed: account=%d err=%v", id, err)
		}
	}
	return nil
}

// ResetQuotaUsed 重置账号所有维度的配额用量为 0
// 保留固定重置模式的配置字段（quota_daily_reset_mode 等），仅清零用量和窗口起始时间
func (r *accountRepository) ResetQuotaUsed(ctx context.Context, id int64) error {
	_, err := r.sql.ExecContext(ctx,
		`UPDATE accounts SET extra = (
			COALESCE(extra, '{}'::jsonb)
			|| '{"quota_used": 0, "quota_daily_used": 0, "quota_weekly_used": 0}'::jsonb
		) - 'quota_daily_start' - 'quota_weekly_start' - 'quota_daily_reset_at' - 'quota_weekly_reset_at', updated_at = NOW()
		WHERE id = $1 AND deleted_at IS NULL`,
		id)
	if err != nil {
		return err
	}
	// 重置配额后触发调度快照刷新，使账号重新参与调度
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountChanged, &id, nil, nil); err != nil {
		logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue quota reset failed: account=%d err=%v", id, err)
	}
	return nil
}

func (r *accountRepository) loadCarpoolUsers(ctx context.Context, ids []int64) (map[int64][]int64, error) {
	out := make(map[int64][]int64)
	accounts, err := r.client.Account.Query().Where(dbaccount.IDIn(ids...)).Select(dbaccount.FieldID).WithCarpoolUsers(func(q *dbent.UserQuery) { q.Select("id") }).All(ctx)
	if err != nil {
		return nil, err
	}
	for _, a := range accounts {
		for _, u := range a.Edges.CarpoolUsers {
			out[a.ID] = append(out[a.ID], u.ID)
		}
	}
	return out, nil
}

// loadCarpoolAPIKeys skips soft-deleted keys: deletion does not fire the
// join-table cascade, but such keys can no longer authenticate.
func (r *accountRepository) loadCarpoolAPIKeys(ctx context.Context, ids []int64) (map[int64][]service.CarpoolAPIKeyRef, error) {
	out := make(map[int64][]service.CarpoolAPIKeyRef)
	accounts, err := r.client.Account.Query().Where(dbaccount.IDIn(ids...)).Select(dbaccount.FieldID).WithCarpoolAPIKeys(func(q *dbent.APIKeyQuery) {
		q.Where(apikey.DeletedAtIsNil()).Select(apikey.FieldID, apikey.FieldUserID, apikey.FieldName)
	}).All(ctx)
	if err != nil {
		return nil, err
	}
	for _, a := range accounts {
		for _, k := range a.Edges.CarpoolAPIKeys {
			out[a.ID] = append(out[a.ID], service.CarpoolAPIKeyRef{ID: k.ID, UserID: k.UserID, Name: k.Name})
		}
	}
	return out, nil
}

func carpoolAPIKeyIDs(refs []service.CarpoolAPIKeyRef) []int64 {
	ids := make([]int64, len(refs))
	for i, ref := range refs {
		ids[i] = ref.ID
	}
	return ids
}

// AdvanceCarpoolMaintenance does not overwrite a concurrently edited schedule.
func (r *accountRepository) AdvanceCarpoolMaintenance(ctx context.Context, id int64, expected, next string) error {
	payload, err := json.Marshal(map[string]any{service.CarpoolNextMaintenanceKey: next})
	if err != nil {
		return err
	}
	_, err = clientFromContext(ctx, r.client).ExecContext(ctx,
		`UPDATE accounts SET extra = COALESCE(extra, '{}'::jsonb) || $1::jsonb
   WHERE id = $2 AND deleted_at IS NULL AND COALESCE(extra->>'claude_oauth_carpool_next_maintenance_at', '') = $3`, string(payload), id, expected)
	return err
}

// recordActiveRateLimitPauseWindow persists the elapsed portion of the
// account's currently stored rate limit interval into extra before it is
// replaced or cleared.
func (r *accountRepository) recordActiveRateLimitPauseWindow(ctx context.Context, id int64, now time.Time) error {
	if r == nil || r.client == nil || id <= 0 {
		return nil
	}
	row, err := r.client.Account.Query().
		Where(dbaccount.IDEQ(id)).
		Select(dbaccount.FieldRateLimitedAt, dbaccount.FieldRateLimitResetAt).
		Only(ctx)
	if err != nil {
		if dbent.IsNotFound(err) {
			return nil
		}
		return err
	}
	if row.RateLimitedAt == nil || row.RateLimitResetAt == nil {
		return nil
	}
	startUnix := row.RateLimitedAt.Unix()
	endUnix := min(now.Unix(), row.RateLimitResetAt.Unix())
	if endUnix <= startUnix {
		return nil
	}
	return r.RecordCarpoolPauseWindow(ctx, id, startUnix, endUnix)
}

// RecordCarpoolPauseWindow atomically merges [startUnix, endUnix] into
// accounts.extra.claude_oauth_carpool_pause_windows without overwriting
// unrelated extra fields.
func (r *accountRepository) RecordCarpoolPauseWindow(ctx context.Context, id int64, startUnix, endUnix int64) error {
	if r == nil || r.client == nil || id <= 0 || endUnix <= startUnix {
		return nil
	}
	nowUnix := time.Now().Unix()
	updateWithClient := func(exec interface {
		QueryContext(context.Context, string, ...any) (*sql.Rows, error)
		ExecContext(context.Context, string, ...any) (sql.Result, error)
	}) error {
		rows, err := exec.QueryContext(ctx,
			`SELECT COALESCE(extra->'claude_oauth_carpool_pause_windows', '[]'::jsonb)
			 FROM accounts WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`, id)
		if err != nil {
			return err
		}
		var raw []byte
		found := rows.Next()
		if found {
			err = rows.Scan(&raw)
		}
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = closeErr
		}
		if err != nil || !found {
			return err
		}
		var existing []service.CarpoolPauseWindow
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &existing)
		}
		merged := service.MergeCarpoolPauseWindow(existing, startUnix, endUnix, nowUnix)
		if len(merged) == 0 {
			return nil
		}
		payload, err := json.Marshal(merged)
		if err != nil {
			return err
		}
		_, err = exec.ExecContext(ctx,
			`UPDATE accounts
			 SET extra = jsonb_set(COALESCE(extra, '{}'::jsonb), '{claude_oauth_carpool_pause_windows}', $1::jsonb, true)
			 WHERE id = $2 AND deleted_at IS NULL`, string(payload), id)
		return err
	}
	if tx := dbent.TxFromContext(ctx); tx != nil {
		return updateWithClient(tx.Client())
	}
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return err
	}
	if err := updateWithClient(tx.Client()); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

func copyInt64Ptr(v *int64) *int64 {
	if v == nil {
		return nil
	}
	out := *v
	return &out
}

func copyStringPtr(v *string) *string {
	if v == nil {
		return nil
	}
	out := *v
	return &out
}

func coalesceStringPtr(primary, fallback *string) *string {
	if primary != nil {
		return copyStringPtr(primary)
	}
	return copyStringPtr(fallback)
}
