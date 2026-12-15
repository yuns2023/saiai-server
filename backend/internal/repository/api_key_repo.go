package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/apikey"
	"github.com/Wei-Shaw/sub2api/ent/group"
	"github.com/Wei-Shaw/sub2api/ent/schema/mixins"
	"github.com/Wei-Shaw/sub2api/ent/user"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
)

type apiKeyRepository struct {
	client *dbent.Client
	sql    sqlExecutor
}

func NewAPIKeyRepository(client *dbent.Client, sqlDB *sql.DB) service.APIKeyRepository {
	return newAPIKeyRepositoryWithSQL(client, sqlDB)
}

func newAPIKeyRepositoryWithSQL(client *dbent.Client, sqlq sqlExecutor) *apiKeyRepository {
	return &apiKeyRepository{client: client, sql: sqlq}
}

func (r *apiKeyRepository) activeQuery() *dbent.APIKeyQuery {
	// 默认过滤已软删除记录，避免删除后仍被查询到。
	return r.client.APIKey.Query().Where(apikey.DeletedAtIsNil())
}

func (r *apiKeyRepository) Create(ctx context.Context, key *service.APIKey) error {
	builder := r.client.APIKey.Create().
		SetUserID(key.UserID).
		SetKey(key.Key).
		SetName(key.Name).
		SetStatus(key.Status).
		SetNillableGroupID(key.GroupID).
		SetNillableLastUsedAt(key.LastUsedAt).
		SetQuota(key.Quota).
		SetQuotaUsed(key.QuotaUsed).
		SetNillableExpiresAt(key.ExpiresAt).
		SetRateLimit5h(key.RateLimit5h).
		SetRateLimit1d(key.RateLimit1d).
		SetRateLimit7d(key.RateLimit7d).
		SetSmartSwitch(key.SmartSwitch).
		SetSmartSwitchVersion(key.SmartSwitchVersion).
		SetNillableMarketMaxRate(service.MarketRateString(key.MarketMaxRate)).
		SetNillableResaleRate(service.ResaleRateString(key.ResaleRate))
	if key.MaxConcurrency > 0 {
		builder.SetMaxConcurrency(key.MaxConcurrency)
	}

	if len(key.IPWhitelist) > 0 {
		builder.SetIPWhitelist(key.IPWhitelist)
	}
	if len(key.IPBlacklist) > 0 {
		builder.SetIPBlacklist(key.IPBlacklist)
	}

	created, err := builder.Save(ctx)
	if err == nil {
		key.ID = created.ID
		key.LastUsedAt = created.LastUsedAt
		key.CreatedAt = created.CreatedAt
		key.UpdatedAt = created.UpdatedAt
	}
	return translatePersistenceError(err, nil, service.ErrAPIKeyExists)
}

func (r *apiKeyRepository) GetByID(ctx context.Context, id int64) (*service.APIKey, error) {
	m, err := r.activeQuery().
		Where(apikey.IDEQ(id)).
		WithUser(func(q *dbent.UserQuery) { q.WithAutoLevel().WithManualLevel() }).
		WithGroup(func(q *dbent.GroupQuery) { q.WithRequiredLevel() }).
		Only(ctx)
	if err != nil {
		if dbent.IsNotFound(err) {
			return nil, service.ErrAPIKeyNotFound
		}
		return nil, err
	}
	return apiKeyEntityToService(m), nil
}

// GetKeyAndOwnerID 根据 API Key ID 获取其 key 与所有者（用户）ID。
// 相比 GetByID，此方法性能更优，因为：
//   - 使用 Select() 只查询必要字段，减少数据传输量
//   - 不加载完整的 API Key 实体及其关联数据（User、Group 等）
//   - 适用于删除等只需 key 与用户 ID 的场景
func (r *apiKeyRepository) GetKeyAndOwnerID(ctx context.Context, id int64) (string, int64, error) {
	m, err := r.activeQuery().
		Where(apikey.IDEQ(id)).
		Select(apikey.FieldKey, apikey.FieldUserID).
		Only(ctx)
	if err != nil {
		if dbent.IsNotFound(err) {
			return "", 0, service.ErrAPIKeyNotFound
		}
		return "", 0, err
	}
	return m.Key, m.UserID, nil
}

func (r *apiKeyRepository) GetByKey(ctx context.Context, key string) (*service.APIKey, error) {
	m, err := r.activeQuery().
		Where(apikey.KeyEQ(key)).
		WithUser(func(q *dbent.UserQuery) { q.WithAutoLevel().WithManualLevel() }).
		WithGroup(func(q *dbent.GroupQuery) { q.WithRequiredLevel() }).
		Only(ctx)
	if err != nil {
		if dbent.IsNotFound(err) {
			return nil, service.ErrAPIKeyNotFound
		}
		return nil, err
	}
	return apiKeyEntityToService(m), nil
}

func (r *apiKeyRepository) GetByKeyForAuth(ctx context.Context, key string) (*service.APIKey, error) {
	m, err := r.activeQuery().
		Where(apikey.KeyEQ(key)).
		Select(
			apikey.FieldID,
			apikey.FieldName,
			apikey.FieldUserID,
			apikey.FieldGroupID,
			apikey.FieldStatus,
			apikey.FieldIPWhitelist,
			apikey.FieldIPBlacklist,
			apikey.FieldQuota,
			apikey.FieldQuotaUsed,
			apikey.FieldExpiresAt,
			apikey.FieldRateLimit5h,
			apikey.FieldRateLimit1d,
			apikey.FieldRateLimit7d,
			apikey.FieldMaxConcurrency,
			apikey.FieldMarketMaxRate,
			apikey.FieldResaleRate,
			apikey.FieldSmartSwitch,
			apikey.FieldSmartSwitchVersion,
		).
		WithUser(func(q *dbent.UserQuery) {
			q.Select(
				user.FieldID,
				user.FieldUsername,
				user.FieldStatus,
				user.FieldRole,
				user.FieldBalance,
				user.FieldPaygDiscountMultiplier,
				user.FieldPaygDiscountOverrideEnabled,
				user.FieldIsTrusted,
				user.FieldClaudeDeviceBaseLimit,
				user.FieldAutoLevelID,
				user.FieldManualLevelID,
				user.FieldConcurrency,
			)
			q.WithAutoLevel()
			q.WithManualLevel()
		}).
		WithGroup(func(q *dbent.GroupQuery) {
			q.Select(
				group.FieldID,
				group.FieldName,
				group.FieldPlatform,
				group.FieldStatus,
				group.FieldSubscriptionType,
				group.FieldRateMultiplier,
				group.FieldHostedUsageEnabled,
				group.FieldMarketTier,
				group.FieldMarketPricing,
				group.FieldMarketAskMin,
				group.FieldMarketAskMax,
				group.FieldMarketAskStep,
				group.FieldIsExclusive,
				group.FieldRequiredLevelID,
				group.FieldModelRateMultipliers,
				group.FieldFiveHourLimitUsd,
				group.FieldDailyLimitUsd,
				group.FieldWeeklyLimitUsd,
				group.FieldMonthlyLimitUsd,
				group.FieldImagePrice1k,
				group.FieldImagePrice2k,
				group.FieldImagePrice4k,
				group.FieldSoraImagePrice360,
				group.FieldSoraImagePrice540,
				group.FieldSoraVideoPricePerRequest,
				group.FieldSoraVideoPricePerRequestHd,
				group.FieldClaudeCodeOnly,
				group.FieldAllowClaudeContext1mBeta,
				group.FieldClaudeOauthRequestGateDisabled,
				group.FieldFallbackGroupID,
				group.FieldFallbackGroupIDOnInvalidRequest,
				group.FieldModelRoutingEnabled,
				group.FieldModelRouting,
				group.FieldBlockedModelPatterns,
				group.FieldMcpXMLInject,
				group.FieldSupportedModelScopes,
				group.FieldInputModerationEnabled,
				group.FieldInputModerationAutoDisableUser,
				group.FieldInputModerationCategories,
				group.FieldInputModerationActionMode,
				group.FieldInputModerationCooldownMinutes,
				group.FieldInputModerationDisableAfterHits,
				group.FieldInputModerationStrikeWindowHours,
				group.FieldInputModerationDedupeMinutes,
				group.FieldInputModerationMinConfidence,
				group.FieldInputModerationPolicy,
				group.FieldCodexClientPolicy,
				group.FieldCodexCnTimezoneGuard,
				group.FieldCodexTimezoneAction,
				group.FieldClientAttestationPolicy,
				group.FieldClaudeDeviceLimitMode,
				group.FieldClaudeEntrypointPolicy,
				group.FieldClaudeEntrypointAllowlist,
				group.FieldClaudeDeviceBaseLimit,
			)
			q.WithRequiredLevel()
		}).
		Only(ctx)
	if err != nil {
		if dbent.IsNotFound(err) {
			return nil, service.ErrAPIKeyNotFound
		}
		return nil, err
	}
	out := apiKeyEntityToService(m)
	// A failed deny lookup fails the whole authentication (never degrade to an
	// empty deny set, never cache a result).
	userDenied, keyDenied, err := r.loadAccountDenySets(ctx, out.UserID, out.ID)
	if err != nil {
		return nil, fmt.Errorf("load account deny sets: %w", err)
	}
	out.AccountDenyLoaded = true
	out.UserDeniedAccountIDs = userDenied
	out.KeyDeniedAccountIDs = keyDenied
	return out, nil
}

// loadAccountDenySets returns the accounts that deny the Key owner and the
// accounts that deny this Key, each sorted and deduplicated (never nil).
func (r *apiKeyRepository) loadAccountDenySets(ctx context.Context, userID, apiKeyID int64) ([]int64, []int64, error) {
	rows, err := r.client.QueryContext(ctx, `
		SELECT account_id, 'u' FROM account_denied_users WHERE user_id = $1
		UNION ALL
		SELECT account_id, 'k' FROM account_denied_api_keys WHERE api_key_id = $2`,
		userID, apiKeyID)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()
	var userDenied, keyDenied []int64
	for rows.Next() {
		var accountID int64
		var kind string
		if err := rows.Scan(&accountID, &kind); err != nil {
			return nil, nil, err
		}
		if kind == "k" {
			keyDenied = append(keyDenied, accountID)
		} else {
			userDenied = append(userDenied, accountID)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	return service.NormalizeAccountIDSet(userDenied), service.NormalizeAccountIDSet(keyDenied), nil
}

func (r *apiKeyRepository) Update(ctx context.Context, key *service.APIKey) error {
	// 使用原子操作：将软删除检查与更新合并到同一语句，避免竞态条件。
	// 之前的实现先检查 Exist 再 UpdateOneID，若在两步之间发生软删除，
	// 则会更新已删除的记录。
	// 这里选择 Update().Where()，确保只有未软删除记录能被更新。
	// 同时显式设置 updated_at，避免二次查询带来的并发可见性问题。
	client := clientFromContext(ctx, r.client)
	now := time.Now()
	policy := key.SmartSwitch.Clone()
	if policy != nil {
		policy.Version = key.SmartSwitchVersion + 1
	}
	builder := client.APIKey.Update().
		Where(apikey.IDEQ(key.ID), apikey.DeletedAtIsNil(), apikey.SmartSwitchVersionEQ(key.SmartSwitchVersion)).
		SetName(key.Name).
		SetStatus(key.Status).
		SetQuota(key.Quota).
		SetRateLimit5h(key.RateLimit5h).
		SetRateLimit1d(key.RateLimit1d).
		SetRateLimit7d(key.RateLimit7d).
		SetUpdatedAt(now).
		SetSmartSwitch(policy).
		AddSmartSwitchVersion(1)
	if key.MaxConcurrency > 0 {
		builder.SetMaxConcurrency(key.MaxConcurrency)
	}
	if key.GroupID != nil {
		builder.SetGroupID(*key.GroupID)
	} else {
		builder.ClearGroupID()
	}
	// The cap is part of the version-guarded save (a stale form fails).
	if rate := service.MarketRateString(key.MarketMaxRate); rate != nil {
		builder.SetMarketMaxRate(*rate)
	} else {
		builder.ClearMarketMaxRate()
	}
	// The resale mode is immutable: the column is written only when the price
	// of an existing resale key changes, so an ordinary save never writes it
	// back (a concurrent old-client save cannot resurrect a stale rate).
	if key.ResaleRateChangedOnSave {
		if rate := service.ResaleRateString(key.ResaleRate); rate != nil {
			builder.SetResaleRate(*rate)
		} else {
			builder.ClearResaleRate()
		}
	}

	// Expiration time
	if key.ExpiresAt != nil {
		builder.SetExpiresAt(*key.ExpiresAt)
	} else {
		builder.ClearExpiresAt()
	}

	// Billing increments quota_used and the rate-limit counters concurrently.
	// Write them only for an explicit reset, in this same version-guarded
	// statement, so an ordinary save cannot overwrite newer usage.
	if key.ResetQuotaUsedOnSave {
		builder.SetQuotaUsed(0)
	}
	if key.ResetRateLimitUsageOnSave {
		builder.SetUsage5h(0).SetUsage1d(0).SetUsage7d(0).
			ClearWindow5hStart().ClearWindow1dStart().ClearWindow7dStart()
	}

	// IP 限制字段
	if len(key.IPWhitelist) > 0 {
		builder.SetIPWhitelist(key.IPWhitelist)
	} else {
		builder.ClearIPWhitelist()
	}
	if len(key.IPBlacklist) > 0 {
		builder.SetIPBlacklist(key.IPBlacklist)
	} else {
		builder.ClearIPBlacklist()
	}

	affected, err := builder.Save(ctx)
	if err != nil {
		return err
	}
	if affected == 0 {
		// A stale settings revision must not overwrite another editor.
		return service.ErrSmartSwitchConflict
	}

	// 使用同一时间戳回填，避免并发删除导致二次查询失败。
	key.UpdatedAt = now
	key.SmartSwitchVersion++
	key.SmartSwitch = policy
	// The resets are done; a later save of this object must not repeat them.
	key.ResetQuotaUsedOnSave = false
	key.ResetRateLimitUsageOnSave = false
	return nil
}

func (r *apiKeyRepository) Delete(ctx context.Context, id int64) error {
	// 显式软删除：避免依赖 Hook 行为，确保 deleted_at 一定被设置。
	affected, err := r.client.APIKey.Update().
		Where(apikey.IDEQ(id), apikey.DeletedAtIsNil()).
		SetDeletedAt(time.Now()).
		Save(ctx)
	if err != nil {
		if dbent.IsNotFound(err) {
			return service.ErrAPIKeyNotFound
		}
		return err
	}
	if affected == 0 {
		exists, err := r.client.APIKey.Query().
			Where(apikey.IDEQ(id)).
			Exist(mixins.SkipSoftDelete(ctx))
		if err != nil {
			return err
		}
		if exists {
			return nil
		}
		return service.ErrAPIKeyNotFound
	}
	return nil
}

func (r *apiKeyRepository) ListByUserID(ctx context.Context, userID int64, params pagination.PaginationParams, filters service.APIKeyListFilters) ([]service.APIKey, *pagination.PaginationResult, error) {
	q := r.activeQuery().Where(apikey.UserIDEQ(userID))

	// Apply filters
	if filters.Search != "" {
		q = q.Where(apikey.Or(
			apikey.NameContainsFold(filters.Search),
			apikey.KeyContainsFold(filters.Search),
		))
	}
	if filters.Status != "" {
		q = q.Where(apikey.StatusEQ(filters.Status))
	}
	if filters.GroupID != nil {
		if *filters.GroupID == 0 {
			q = q.Where(apikey.GroupIDIsNil())
		} else {
			q = q.Where(apikey.GroupIDEQ(*filters.GroupID))
		}
	}

	total, err := q.Count(ctx)
	if err != nil {
		return nil, nil, err
	}

	keys, err := q.
		WithGroup().
		Offset(params.Offset()).
		Limit(params.Limit()).
		Order(dbent.Desc(apikey.FieldID)).
		All(ctx)
	if err != nil {
		return nil, nil, err
	}

	outKeys := make([]service.APIKey, 0, len(keys))
	for i := range keys {
		outKeys = append(outKeys, *apiKeyEntityToService(keys[i]))
	}

	return outKeys, paginationResultFromTotal(int64(total), params), nil
}

func (r *apiKeyRepository) VerifyOwnership(ctx context.Context, userID int64, apiKeyIDs []int64) ([]int64, error) {
	if len(apiKeyIDs) == 0 {
		return []int64{}, nil
	}

	ids, err := r.client.APIKey.Query().
		Where(apikey.UserIDEQ(userID), apikey.IDIn(apiKeyIDs...), apikey.DeletedAtIsNil()).
		IDs(ctx)
	if err != nil {
		return nil, err
	}
	return ids, nil
}

func (r *apiKeyRepository) CountByUserID(ctx context.Context, userID int64) (int64, error) {
	count, err := r.activeQuery().Where(apikey.UserIDEQ(userID)).Count(ctx)
	return int64(count), err
}

func (r *apiKeyRepository) ExistsByKey(ctx context.Context, key string) (bool, error) {
	count, err := r.activeQuery().Where(apikey.KeyEQ(key)).Count(ctx)
	return count > 0, err
}

func (r *apiKeyRepository) ListByGroupID(ctx context.Context, groupID int64, params pagination.PaginationParams) ([]service.APIKey, *pagination.PaginationResult, error) {
	q := r.activeQuery().Where(apikey.GroupIDEQ(groupID))

	total, err := q.Count(ctx)
	if err != nil {
		return nil, nil, err
	}

	keys, err := q.
		WithUser().
		Offset(params.Offset()).
		Limit(params.Limit()).
		Order(dbent.Desc(apikey.FieldID)).
		All(ctx)
	if err != nil {
		return nil, nil, err
	}

	outKeys := make([]service.APIKey, 0, len(keys))
	for i := range keys {
		outKeys = append(outKeys, *apiKeyEntityToService(keys[i]))
	}

	return outKeys, paginationResultFromTotal(int64(total), params), nil
}

// SearchAPIKeys searches API keys by user ID and/or keyword (name)
func (r *apiKeyRepository) SearchAPIKeys(ctx context.Context, userID int64, keyword string, limit int) ([]service.APIKey, error) {
	q := r.activeQuery()
	if userID > 0 {
		q = q.Where(apikey.UserIDEQ(userID))
	}

	if keyword != "" {
		q = q.Where(apikey.NameContainsFold(keyword))
	}

	keys, err := q.Limit(limit).Order(dbent.Desc(apikey.FieldID)).All(ctx)
	if err != nil {
		return nil, err
	}

	outKeys := make([]service.APIKey, 0, len(keys))
	for i := range keys {
		outKeys = append(outKeys, *apiKeyEntityToService(keys[i]))
	}
	return outKeys, nil
}

// ClearGroupIDByGroupID 将指定分组的所有 API Key 的 group_id 设为 nil
func (r *apiKeyRepository) ClearGroupIDByGroupID(ctx context.Context, groupID int64) (int64, error) {
	n, err := r.client.APIKey.Update().
		Where(apikey.GroupIDEQ(groupID), apikey.DeletedAtIsNil()).
		ClearGroupID().
		Save(ctx)
	return int64(n), err
}

// UpdateGroupIDByUserAndGroup 将用户下绑定 oldGroupID 的所有 Key 迁移到 newGroupID.
// In the caller's transaction (context) it locks exactly the keys to move,
// passes them to validate with the target group's pricing read under its
// share lock (cap and smart switching policy; an error aborts before any
// write), moves exactly that set and bumps
// each moved key's smart_switch_version (a save from an older form then
// conflicts instead of writing the old group back).
func (r *apiKeyRepository) UpdateGroupIDByUserAndGroup(ctx context.Context, userID, oldGroupID, newGroupID int64, validate func(target *service.Group, keys []service.APIKey) error) (int64, error) {
	client := clientFromContext(ctx, r.client)
	// The target's pricing and ask range, share-locked (lock order: group
	// row, then key rows), so a concurrent range change cannot slip between
	// the check and the move.
	var (
		pricing           string
		subscriptionType  string
		minV, maxV, stepV sql.NullString
	)
	if err := scanSingleRow(ctx, client, `SELECT market_pricing, subscription_type, market_ask_min::text, market_ask_max::text, market_ask_step::text
		FROM groups WHERE id = $1 AND deleted_at IS NULL FOR SHARE`, []any{newGroupID}, &pricing, &subscriptionType, &minV, &maxV, &stepV); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, service.ErrGroupNotFound
		}
		return 0, err
	}
	target := &service.Group{ID: newGroupID, MarketPricing: service.NormalizeMarketPricing(pricing),
		SubscriptionType: subscriptionType,
		MarketAskMin:     marketRateFromNull(minV), MarketAskMax: marketRateFromNull(maxV), MarketAskStep: marketRateFromNull(stepV)}
	// resale_rate is loaded under the same key-row locks so the caller can
	// refuse moving a resale key into a subscription group.
	rows, err := client.QueryContext(ctx, `
		SELECT id, market_max_rate::text, resale_rate::text, smart_switch, smart_switch_version
		FROM api_keys
		WHERE user_id = $1 AND group_id = $2 AND deleted_at IS NULL
		ORDER BY id FOR UPDATE`, userID, oldGroupID)
	if err != nil {
		return 0, err
	}
	var (
		keys []service.APIKey
		ids  []int64
	)
	for rows.Next() {
		var (
			k          service.APIKey
			rate       sql.NullString
			resaleRate sql.NullString
			policy     []byte
		)
		if err := rows.Scan(&k.ID, &rate, &resaleRate, &policy, &k.SmartSwitchVersion); err != nil {
			_ = rows.Close()
			return 0, err
		}
		k.UserID = userID
		gid := oldGroupID
		k.GroupID = &gid
		k.MarketMaxRate = marketRateFromNull(rate)
		if resaleRate.Valid {
			k.ResaleRate = service.ParseStoredResaleRate(&resaleRate.String)
		}
		if len(policy) > 0 && string(policy) != "null" {
			var p domain.KeySmartSwitchPolicy
			if err := json.Unmarshal(policy, &p); err != nil {
				_ = rows.Close()
				return 0, fmt.Errorf("decode smart_switch of api key %d: %w", k.ID, err)
			}
			k.SmartSwitch = &p
		}
		keys = append(keys, k)
		ids = append(ids, k.ID)
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if validate != nil {
		if err := validate(target, keys); err != nil {
			return 0, err
		}
	}
	if len(ids) == 0 {
		return 0, nil
	}
	res, err := client.ExecContext(ctx, `
		UPDATE api_keys SET group_id = $1, smart_switch_version = smart_switch_version + 1, updated_at = NOW()
		WHERE id = ANY($2)`, newGroupID, pq.Array(ids))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// CountByGroupID 获取分组的 API Key 数量
func (r *apiKeyRepository) CountByGroupID(ctx context.Context, groupID int64) (int64, error) {
	count, err := r.activeQuery().Where(apikey.GroupIDEQ(groupID)).Count(ctx)
	return int64(count), err
}

func (r *apiKeyRepository) ListKeysByUserID(ctx context.Context, userID int64) ([]string, error) {
	keys, err := r.activeQuery().
		Where(apikey.UserIDEQ(userID)).
		Select(apikey.FieldKey).
		Strings(ctx)
	if err != nil {
		return nil, err
	}
	return keys, nil
}

func (r *apiKeyRepository) ListKeysByGroupID(ctx context.Context, groupID int64) ([]string, error) {
	keys, err := r.activeQuery().
		Where(apikey.GroupIDEQ(groupID)).
		Select(apikey.FieldKey).
		Strings(ctx)
	if err != nil {
		return nil, err
	}
	return keys, nil
}

// IncrementQuotaUsed 使用 Ent 原子递增 quota_used 字段并返回新值
func (r *apiKeyRepository) IncrementQuotaUsed(ctx context.Context, id int64, amount float64) (float64, error) {
	updated, err := r.client.APIKey.UpdateOneID(id).
		Where(apikey.DeletedAtIsNil()).
		AddQuotaUsed(amount).
		Save(ctx)
	if err != nil {
		if dbent.IsNotFound(err) {
			return 0, service.ErrAPIKeyNotFound
		}
		return 0, err
	}
	return updated.QuotaUsed, nil
}

// IncrementQuotaUsedAndGetState atomically increments quota_used, conditionally marks the key
// as quota_exhausted, and returns the latest quota state in one round trip.
func (r *apiKeyRepository) IncrementQuotaUsedAndGetState(ctx context.Context, id int64, amount float64) (*service.APIKeyQuotaUsageState, error) {
	query := `
		UPDATE api_keys
		SET
			quota_used = quota_used + $1,
			status = CASE
				WHEN quota > 0 AND quota_used + $1 >= quota THEN $2
				ELSE status
			END,
			updated_at = NOW()
		WHERE id = $3 AND deleted_at IS NULL
		RETURNING quota_used, quota, key, status
	`

	state := &service.APIKeyQuotaUsageState{}
	if err := scanSingleRow(ctx, r.sql, query, []any{amount, service.StatusAPIKeyQuotaExhausted, id}, &state.QuotaUsed, &state.Quota, &state.Key, &state.Status); err != nil {
		if err == sql.ErrNoRows {
			return nil, service.ErrAPIKeyNotFound
		}
		return nil, err
	}
	return state, nil
}

func (r *apiKeyRepository) UpdateLastUsed(ctx context.Context, id int64, usedAt time.Time) error {
	affected, err := r.client.APIKey.Update().
		Where(apikey.IDEQ(id), apikey.DeletedAtIsNil()).
		SetLastUsedAt(usedAt).
		SetUpdatedAt(usedAt).
		Save(ctx)
	if err != nil {
		return err
	}
	if affected == 0 {
		return service.ErrAPIKeyNotFound
	}
	return nil
}

// IncrementRateLimitUsage atomically increments all rate limit usage counters and initializes
// window start times via COALESCE if not already set.
func (r *apiKeyRepository) IncrementRateLimitUsage(ctx context.Context, id int64, cost float64) error {
	_, err := r.sql.ExecContext(ctx, `
		UPDATE api_keys SET
			usage_5h = CASE WHEN window_5h_start IS NULL OR window_5h_start + INTERVAL '5 hours' <= NOW() THEN $1 ELSE usage_5h + $1 END,
			usage_1d = CASE WHEN window_1d_start IS NULL OR window_1d_start + INTERVAL '24 hours' <= NOW() THEN $1 ELSE usage_1d + $1 END,
			usage_7d = CASE WHEN window_7d_start IS NULL OR window_7d_start + INTERVAL '7 days' <= NOW() THEN $1 ELSE usage_7d + $1 END,
			window_5h_start = CASE WHEN window_5h_start IS NULL OR window_5h_start + INTERVAL '5 hours' <= NOW() THEN NOW() ELSE window_5h_start END,
			window_1d_start = CASE WHEN window_1d_start IS NULL OR window_1d_start + INTERVAL '24 hours' <= NOW() THEN date_trunc('day', NOW()) ELSE window_1d_start END,
			window_7d_start = CASE WHEN window_7d_start IS NULL OR window_7d_start + INTERVAL '7 days' <= NOW() THEN date_trunc('day', NOW()) ELSE window_7d_start END,
			updated_at = NOW()
		WHERE id = $2 AND deleted_at IS NULL`,
		cost, id)
	return err
}

// ResetRateLimitWindows resets expired rate limit windows atomically.
func (r *apiKeyRepository) ResetRateLimitWindows(ctx context.Context, id int64) error {
	_, err := r.sql.ExecContext(ctx, `
		UPDATE api_keys SET
			usage_5h = CASE WHEN window_5h_start IS NOT NULL AND window_5h_start + INTERVAL '5 hours' <= NOW() THEN 0 ELSE usage_5h END,
			window_5h_start = CASE WHEN window_5h_start IS NOT NULL AND window_5h_start + INTERVAL '5 hours' <= NOW() THEN NOW() ELSE window_5h_start END,
			usage_1d = CASE WHEN window_1d_start IS NOT NULL AND window_1d_start + INTERVAL '24 hours' <= NOW() THEN 0 ELSE usage_1d END,
			window_1d_start = CASE WHEN window_1d_start IS NOT NULL AND window_1d_start + INTERVAL '24 hours' <= NOW() THEN date_trunc('day', NOW()) ELSE window_1d_start END,
			usage_7d = CASE WHEN window_7d_start IS NOT NULL AND window_7d_start + INTERVAL '7 days' <= NOW() THEN 0 ELSE usage_7d END,
			window_7d_start = CASE WHEN window_7d_start IS NOT NULL AND window_7d_start + INTERVAL '7 days' <= NOW() THEN date_trunc('day', NOW()) ELSE window_7d_start END,
			updated_at = NOW()
		WHERE id = $1 AND deleted_at IS NULL`,
		id)
	return err
}

// GetRateLimitData returns the current rate limit usage and window start times for an API key.
func (r *apiKeyRepository) GetRateLimitData(ctx context.Context, id int64) (result *service.APIKeyRateLimitData, err error) {
	rows, err := r.sql.QueryContext(ctx, `
		SELECT usage_5h, usage_1d, usage_7d, window_5h_start, window_1d_start, window_7d_start
		FROM api_keys
		WHERE id = $1 AND deleted_at IS NULL`,
		id)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = closeErr
		}
	}()
	if !rows.Next() {
		return nil, service.ErrAPIKeyNotFound
	}
	data := &service.APIKeyRateLimitData{}
	if err := rows.Scan(&data.Usage5h, &data.Usage1d, &data.Usage7d, &data.Window5hStart, &data.Window1dStart, &data.Window7dStart); err != nil {
		return nil, err
	}
	return data, rows.Err()
}

func apiKeyEntityToService(m *dbent.APIKey) *service.APIKey {
	if m == nil {
		return nil
	}
	out := &service.APIKey{
		ID:                  m.ID,
		UserID:              m.UserID,
		Key:                 m.Key,
		Name:                m.Name,
		Status:              m.Status,
		IPWhitelist:         m.IPWhitelist,
		IPBlacklist:         m.IPBlacklist,
		LastUsedAt:          m.LastUsedAt,
		CreatedAt:           m.CreatedAt,
		UpdatedAt:           m.UpdatedAt,
		GroupID:             m.GroupID,
		MarketMaxRate:       service.ParseStoredMarketRate(m.MarketMaxRate),
		ResaleRate:          service.ParseStoredResaleRate(m.ResaleRate),
		Quota:               m.Quota,
		QuotaUsed:           m.QuotaUsed,
		ExpiresAt:           m.ExpiresAt,
		RateLimit5h:         m.RateLimit5h,
		RateLimit1d:         m.RateLimit1d,
		RateLimit7d:         m.RateLimit7d,
		MaxConcurrency:      m.MaxConcurrency,
		SmartSwitch:         m.SmartSwitch.Clone(),
		SmartSwitchVersion:  m.SmartSwitchVersion,
		SmartSwitchPaygUsed: m.SmartSwitchPaygUsed,
		Usage5h:             m.Usage5h,
		Usage1d:             m.Usage1d,
		Usage7d:             m.Usage7d,
		Window5hStart:       m.Window5hStart,
		Window1dStart:       m.Window1dStart,
		Window7dStart:       m.Window7dStart,
	}
	if m.Edges.User != nil {
		out.User = userEntityToService(m.Edges.User)
	}
	if m.Edges.Group != nil {
		out.Group = groupEntityToService(m.Edges.Group)
	}
	return out
}

func userEntityToService(u *dbent.User) *service.User {
	if u == nil {
		return nil
	}
	paygDiscountMultiplier := u.PaygDiscountMultiplier
	return &service.User{
		ID:                          u.ID,
		Email:                       u.Email,
		Username:                    u.Username,
		Notes:                       u.Notes,
		PasswordHash:                u.PasswordHash,
		Role:                        u.Role,
		Balance:                     u.Balance,
		PaygDiscountMultiplier:      &paygDiscountMultiplier,
		PaygDiscountOverrideEnabled: u.PaygDiscountOverrideEnabled,
		IsTrusted:                   u.IsTrusted,
		ClaudeDeviceBaseLimit:       u.ClaudeDeviceBaseLimit,
		AutoLevelID:                 u.AutoLevelID,
		ManualLevelID:               u.ManualLevelID,
		Concurrency:                 u.Concurrency,
		Status:                      u.Status,
		TokenVersion:                u.TokenVersion,
		InvitedByUserID:             u.InvitedByUserID,
		SoraStorageQuotaBytes:       u.SoraStorageQuotaBytes,
		SoraStorageUsedBytes:        u.SoraStorageUsedBytes,
		TotpSecretEncrypted:         u.TotpSecretEncrypted,
		TotpEnabled:                 u.TotpEnabled,
		TotpEnabledAt:               u.TotpEnabledAt,
		CreatedAt:                   u.CreatedAt,
		UpdatedAt:                   u.UpdatedAt,
		AutoLevel:                   accessLevelEntityToService(u.Edges.AutoLevel),
		ManualLevel:                 accessLevelEntityToService(u.Edges.ManualLevel),
	}
}

func groupEntityToService(g *dbent.Group) *service.Group {
	if g == nil {
		return nil
	}
	modelRouting, claudeEnvironmentMode := service.DecodeGroupModelRouting(g.ModelRouting)
	return &service.Group{
		ID:                               g.ID,
		Name:                             g.Name,
		Description:                      derefString(g.Description),
		Platform:                         g.Platform,
		RateMultiplier:                   g.RateMultiplier,
		ModelRateMultipliers:             g.ModelRateMultipliers,
		IsExclusive:                      g.IsExclusive,
		ShowAccountQuota:                 g.ShowAccountQuota,
		HostedUsageEnabled:               g.HostedUsageEnabled,
		MarketTier:                       g.MarketTier,
		MarketPlan:                       g.MarketPlan,
		MarketPricing:                    service.NormalizeMarketPricing(g.MarketPricing),
		MarketAskMin:                     service.ParseStoredMarketRate(g.MarketAskMin),
		MarketAskMax:                     service.ParseStoredMarketRate(g.MarketAskMax),
		MarketAskStep:                    service.ParseStoredMarketRate(g.MarketAskStep),
		Status:                           g.Status,
		Hydrated:                         true,
		RequiredLevelID:                  g.RequiredLevelID,
		RequiredLevel:                    accessLevelEntityToService(g.Edges.RequiredLevel),
		SubscriptionType:                 g.SubscriptionType,
		FiveHourLimitUSD:                 g.FiveHourLimitUsd,
		DailyLimitUSD:                    g.DailyLimitUsd,
		WeeklyLimitUSD:                   g.WeeklyLimitUsd,
		MonthlyLimitUSD:                  g.MonthlyLimitUsd,
		SubscriptionRevenueRate:          g.SubscriptionRevenueRate,
		ImagePrice1K:                     g.ImagePrice1k,
		ImagePrice2K:                     g.ImagePrice2k,
		ImagePrice4K:                     g.ImagePrice4k,
		SoraImagePrice360:                g.SoraImagePrice360,
		SoraImagePrice540:                g.SoraImagePrice540,
		SoraVideoPricePerRequest:         g.SoraVideoPricePerRequest,
		SoraVideoPricePerRequestHD:       g.SoraVideoPricePerRequestHd,
		SoraStorageQuotaBytes:            g.SoraStorageQuotaBytes,
		DefaultValidityDays:              g.DefaultValidityDays,
		ClaudeCodeOnly:                   g.ClaudeCodeOnly,
		AllowClaudeContext1MBeta:         g.AllowClaudeContext1mBeta,
		ClaudeOAuthRequestGateDisabled:   g.ClaudeOauthRequestGateDisabled,
		ClaudeEnvironmentMode:            claudeEnvironmentMode,
		ClaudeEnvironmentRewrite:         claudeEnvironmentMode == service.ClaudeEnvironmentModeRewrite,
		FallbackGroupID:                  g.FallbackGroupID,
		FallbackGroupIDOnInvalidRequest:  g.FallbackGroupIDOnInvalidRequest,
		ModelRouting:                     modelRouting,
		ModelRoutingEnabled:              g.ModelRoutingEnabled,
		BlockedModelPatterns:             g.BlockedModelPatterns,
		MCPXMLInject:                     g.McpXMLInject,
		SupportedModelScopes:             g.SupportedModelScopes,
		SortOrder:                        g.SortOrder,
		InputModerationEnabled:           g.InputModerationEnabled,
		InputModerationAutoDisableUser:   g.InputModerationAutoDisableUser,
		InputModerationCategories:        g.InputModerationCategories,
		InputModerationActionMode:        g.InputModerationActionMode,
		InputModerationCooldownMinutes:   g.InputModerationCooldownMinutes,
		InputModerationDisableAfterHits:  g.InputModerationDisableAfterHits,
		InputModerationStrikeWindowHours: g.InputModerationStrikeWindowHours,
		InputModerationDedupeMinutes:     g.InputModerationDedupeMinutes,
		InputModerationPolicy:            g.InputModerationPolicy,
		InputModerationMinConfidence:     g.InputModerationMinConfidence,
		CodexClientPolicy:                g.CodexClientPolicy,
		CodexCNTimezoneGuard:             g.CodexCnTimezoneGuard,
		CodexTimezoneAction:              g.CodexTimezoneAction,
		ClientAttestationPolicy:          g.ClientAttestationPolicy,
		ClaudeDeviceLimitMode:            g.ClaudeDeviceLimitMode,
		ClaudeEntrypointPolicy:           g.ClaudeEntrypointPolicy,
		ClaudeEntrypointAllowlist:        g.ClaudeEntrypointAllowlist,
		ClaudeDeviceBaseLimit:            g.ClaudeDeviceBaseLimit,
		CreatedAt:                        g.CreatedAt,
		UpdatedAt:                        g.UpdatedAt,
	}
}

func derefString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
