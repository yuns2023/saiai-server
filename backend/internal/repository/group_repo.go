package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/apikey"
	"github.com/Wei-Shaw/sub2api/ent/group"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/shopspring/decimal"
)

type sqlExecutor interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

type groupRepository struct {
	client *dbent.Client
	sql    sqlExecutor
}

func NewGroupRepository(client *dbent.Client, sqlDB *sql.DB) service.GroupRepository {
	return newGroupRepositoryWithSQL(client, sqlDB)
}

func newGroupRepositoryWithSQL(client *dbent.Client, sqlq sqlExecutor) *groupRepository {
	return &groupRepository{client: client, sql: sqlq}
}

func (r *groupRepository) Create(ctx context.Context, groupIn *service.Group) error {
	// Empty platform keeps its create-time meaning (the schema default).
	if groupIn.Platform == "" {
		groupIn.Platform = service.PlatformAnthropic
	}
	if err := guardPlatformCreate(groupIn.Platform); err != nil {
		return err
	}
	blockedModelPatterns := groupIn.BlockedModelPatterns
	if blockedModelPatterns == nil {
		blockedModelPatterns = []string{}
	}
	modelRates := groupIn.ModelRateMultipliers
	if modelRates == nil {
		modelRates = map[string]float64{}
	}
	if groupIn.InputModerationCategories == nil {
		groupIn.InputModerationCategories = []string{"Jailbreak", "PII", "Non-violent Illegal Acts", "Unethical Acts"}
	}
	if strings.TrimSpace(groupIn.InputModerationActionMode) == "" {
		groupIn.InputModerationActionMode = service.InputModerationActionModeWarnThenCooldown
	}
	if groupIn.InputModerationCooldownMinutes <= 0 {
		groupIn.InputModerationCooldownMinutes = 30
	}
	if groupIn.InputModerationDisableAfterHits <= 0 {
		groupIn.InputModerationDisableAfterHits = 3
	}
	if groupIn.InputModerationStrikeWindowHours <= 0 {
		groupIn.InputModerationStrikeWindowHours = 24
	}
	if groupIn.InputModerationMinConfidence < 1 || groupIn.InputModerationMinConfidence > 100 {
		groupIn.InputModerationMinConfidence = 90
	}
	if groupIn.InputModerationDedupeMinutes <= 0 {
		groupIn.InputModerationDedupeMinutes = 5
	}
	if strings.TrimSpace(groupIn.CodexClientPolicy) == "" {
		groupIn.CodexClientPolicy = "off"
	}
	groupIn.CodexTimezoneAction = service.NormalizeCodexTimezoneAction(groupIn.CodexTimezoneAction)
	groupIn.ClientAttestationPolicy = service.NormalizeClientAttestationPolicy(groupIn.ClientAttestationPolicy)
	if strings.TrimSpace(groupIn.ClaudeDeviceLimitMode) == "" {
		groupIn.ClaudeDeviceLimitMode = "off"
	}
	if groupIn.ClaudeDeviceBaseLimit <= 0 {
		groupIn.ClaudeDeviceBaseLimit = 1
	}
	groupIn.ClaudeEntrypointPolicy = service.NormalizeClaudeEntrypointPolicy(groupIn.ClaudeEntrypointPolicy)
	if groupIn.ClaudeEntrypointAllowlist == nil {
		groupIn.ClaudeEntrypointAllowlist = service.DefaultClaudeEntrypointAllowlist()
	}
	builder := r.client.Group.Create().
		SetName(groupIn.Name).
		SetDescription(groupIn.Description).
		SetPlatform(groupIn.Platform).
		SetRateMultiplier(groupIn.RateMultiplier).
		SetIsExclusive(groupIn.IsExclusive).
		SetShowAccountQuota(groupIn.ShowAccountQuota).
		SetHostedUsageEnabled(groupIn.HostedUsageEnabled).
		SetMarketTier(groupIn.MarketTier).
		SetNillableMarketPlan(groupIn.MarketPlan).
		SetMarketPricing(service.NormalizeMarketPricing(groupIn.MarketPricing)).
		SetNillableMarketAskMin(service.MarketRateString(groupIn.MarketAskMin)).
		SetNillableMarketAskMax(service.MarketRateString(groupIn.MarketAskMax)).
		SetNillableMarketAskStep(service.MarketRateString(groupIn.MarketAskStep)).
		SetNillableRequiredLevelID(groupIn.RequiredLevelID).
		SetStatus(groupIn.Status).
		SetSubscriptionType(groupIn.SubscriptionType).
		SetNillableFiveHourLimitUsd(groupIn.FiveHourLimitUSD).
		SetNillableDailyLimitUsd(groupIn.DailyLimitUSD).
		SetNillableWeeklyLimitUsd(groupIn.WeeklyLimitUSD).
		SetNillableMonthlyLimitUsd(groupIn.MonthlyLimitUSD).
		SetNillableSubscriptionRevenueRate(groupIn.SubscriptionRevenueRate).
		SetNillableImagePrice1k(groupIn.ImagePrice1K).
		SetNillableImagePrice2k(groupIn.ImagePrice2K).
		SetNillableImagePrice4k(groupIn.ImagePrice4K).
		SetNillableSoraImagePrice360(groupIn.SoraImagePrice360).
		SetNillableSoraImagePrice540(groupIn.SoraImagePrice540).
		SetNillableSoraVideoPricePerRequest(groupIn.SoraVideoPricePerRequest).
		SetNillableSoraVideoPricePerRequestHd(groupIn.SoraVideoPricePerRequestHD).
		SetDefaultValidityDays(groupIn.DefaultValidityDays).
		SetClaudeCodeOnly(groupIn.ClaudeCodeOnly).
		SetAllowClaudeContext1mBeta(groupIn.AllowClaudeContext1MBeta).
		SetClaudeOauthRequestGateDisabled(groupIn.ClaudeOAuthRequestGateDisabled).
		SetNillableFallbackGroupID(groupIn.FallbackGroupID).
		SetNillableFallbackGroupIDOnInvalidRequest(groupIn.FallbackGroupIDOnInvalidRequest).
		SetModelRoutingEnabled(groupIn.ModelRoutingEnabled).
		SetMcpXMLInject(groupIn.MCPXMLInject).
		SetSoraStorageQuotaBytes(groupIn.SoraStorageQuotaBytes).
		SetInputModerationEnabled(groupIn.InputModerationEnabled).
		SetInputModerationAutoDisableUser(groupIn.InputModerationAutoDisableUser).
		SetInputModerationActionMode(groupIn.InputModerationActionMode).
		SetInputModerationCooldownMinutes(groupIn.InputModerationCooldownMinutes).
		SetInputModerationDisableAfterHits(groupIn.InputModerationDisableAfterHits).
		SetInputModerationStrikeWindowHours(groupIn.InputModerationStrikeWindowHours).
		SetInputModerationDedupeMinutes(groupIn.InputModerationDedupeMinutes).
		SetInputModerationMinConfidence(groupIn.InputModerationMinConfidence).
		SetInputModerationPolicy(groupIn.InputModerationPolicy).
		SetCodexClientPolicy(groupIn.CodexClientPolicy).
		SetCodexCnTimezoneGuard(groupIn.CodexCNTimezoneGuard).
		SetCodexTimezoneAction(groupIn.CodexTimezoneAction).
		SetClientAttestationPolicy(groupIn.ClientAttestationPolicy).
		SetClaudeDeviceLimitMode(groupIn.ClaudeDeviceLimitMode).
		SetClaudeDeviceBaseLimit(groupIn.ClaudeDeviceBaseLimit).
		SetClaudeEntrypointPolicy(groupIn.ClaudeEntrypointPolicy).
		SetClaudeEntrypointAllowlist(groupIn.ClaudeEntrypointAllowlist)

	// 模型路由 JSONB 也承载无需迁移的分组兼容开关。
	if storedRouting := service.EncodeGroupModelRouting(groupIn.ModelRouting, groupIn.EffectiveClaudeEnvironmentMode()); storedRouting != nil {
		builder = builder.SetModelRouting(storedRouting)
	}

	// 设置支持的模型系列（始终设置，空数组表示不限制）
	builder = builder.SetSupportedModelScopes(groupIn.SupportedModelScopes)
	builder = builder.SetBlockedModelPatterns(blockedModelPatterns)
	builder = builder.SetModelRateMultipliers(modelRates)
	builder = builder.SetInputModerationCategories(groupIn.InputModerationCategories)

	created, err := builder.Save(ctx)
	err = translateMarketTierGuardError(err)
	if err == nil {
		groupIn.ID = created.ID
		groupIn.CreatedAt = created.CreatedAt
		groupIn.UpdatedAt = created.UpdatedAt
		if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventGroupChanged, nil, &groupIn.ID, nil); err != nil {
			logger.LegacyPrintf("repository.group", "[SchedulerOutbox] enqueue group create failed: group=%d err=%v", groupIn.ID, err)
		}
	}
	return translatePersistenceError(err, nil, service.ErrGroupExists)
}

func (r *groupRepository) GetByID(ctx context.Context, id int64) (*service.Group, error) {
	out, err := r.GetByIDLite(ctx, id)
	if err != nil {
		return nil, err
	}
	total, active, _ := r.GetAccountCount(ctx, out.ID)
	out.AccountCount = total
	out.ActiveAccountCount = active
	return out, nil
}

func (r *groupRepository) GetByIDLite(ctx context.Context, id int64) (*service.Group, error) {
	// AccountCount is intentionally not loaded here; use GetByID when needed.
	m, err := r.client.Group.Query().
		Where(group.IDEQ(id)).
		WithRequiredLevel().
		Only(ctx)
	if err != nil {
		return nil, translatePersistenceError(err, service.ErrGroupNotFound, nil)
	}
	return groupEntityToService(m), nil
}

// Update saves the group in one transaction. A deadlock (40P01; e.g. the
// fallback-target share lock of the market tier trigger against a concurrent
// sort-order update) reruns the whole transaction once.
func (r *groupRepository) Update(ctx context.Context, groupIn *service.Group) error {
	ownTx, err := r.updateOnce(ctx, groupIn)
	if ownTx && isPostgresDeadlock(err) {
		_, err = r.updateOnce(ctx, groupIn)
	}
	return err
}

// isPostgresDeadlock reports SQLSTATE 40P01 anywhere in the error chain.
func isPostgresDeadlock(err error) bool {
	var pqErr *pq.Error
	return errors.As(err, &pqErr) && pqErr.Code == "40P01"
}

func (r *groupRepository) updateOnce(ctx context.Context, groupIn *service.Group) (ownTx bool, retErr error) {
	blockedModelPatterns := groupIn.BlockedModelPatterns
	if blockedModelPatterns == nil {
		blockedModelPatterns = []string{}
	}
	modelRates := groupIn.ModelRateMultipliers
	if modelRates == nil {
		modelRates = map[string]float64{}
	}
	// One transaction with the group row locked: a tier that stops being a
	// market tier leaves every listing in the same transaction (lock order:
	// group row, then listing rows).
	tx, err := r.client.Tx(ctx)
	if err != nil && !errors.Is(err, dbent.ErrTxStarted) {
		return false, err
	}
	ownTx = err == nil
	client := r.client
	if err == nil {
		defer func() { _ = tx.Rollback() }()
		client = tx.Client()
	}
	var (
		wasMarketTier                bool
		oldPlan                      sql.NullString
		oldPricing                   string
		oldAskMin, oldAskMax, oldAsk sql.NullString
	)
	if err := scanSingleRow(ctx, client, `SELECT market_tier, market_plan, market_pricing,
			market_ask_min::text, market_ask_max::text, market_ask_step::text
		FROM groups WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`,
		[]any{groupIn.ID}, &wasMarketTier, &oldPlan, &oldPricing, &oldAskMin, &oldAskMax, &oldAsk); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ownTx, service.ErrGroupNotFound
		}
		return ownTx, err
	}
	if err := guardGroupPlatformUpdate(ctx, client, groupIn.ID, groupIn.Platform); err != nil {
		return ownTx, err
	}
	builder := client.Group.UpdateOneID(groupIn.ID).
		SetName(groupIn.Name).
		SetDescription(groupIn.Description).
		SetPlatform(groupIn.Platform).
		SetRateMultiplier(groupIn.RateMultiplier).
		SetIsExclusive(groupIn.IsExclusive).
		SetShowAccountQuota(groupIn.ShowAccountQuota).
		SetHostedUsageEnabled(groupIn.HostedUsageEnabled).
		SetMarketTier(groupIn.MarketTier).
		SetStatus(groupIn.Status).
		SetSubscriptionType(groupIn.SubscriptionType).
		SetNillableFiveHourLimitUsd(groupIn.FiveHourLimitUSD).
		SetNillableDailyLimitUsd(groupIn.DailyLimitUSD).
		SetNillableWeeklyLimitUsd(groupIn.WeeklyLimitUSD).
		SetNillableMonthlyLimitUsd(groupIn.MonthlyLimitUSD).
		SetNillableSubscriptionRevenueRate(groupIn.SubscriptionRevenueRate).
		SetNillableImagePrice1k(groupIn.ImagePrice1K).
		SetNillableImagePrice2k(groupIn.ImagePrice2K).
		SetNillableImagePrice4k(groupIn.ImagePrice4K).
		SetNillableSoraImagePrice360(groupIn.SoraImagePrice360).
		SetNillableSoraImagePrice540(groupIn.SoraImagePrice540).
		SetNillableSoraVideoPricePerRequest(groupIn.SoraVideoPricePerRequest).
		SetNillableSoraVideoPricePerRequestHd(groupIn.SoraVideoPricePerRequestHD).
		SetDefaultValidityDays(groupIn.DefaultValidityDays).
		SetClaudeCodeOnly(groupIn.ClaudeCodeOnly).
		SetAllowClaudeContext1mBeta(groupIn.AllowClaudeContext1MBeta).
		SetClaudeOauthRequestGateDisabled(groupIn.ClaudeOAuthRequestGateDisabled).
		SetModelRoutingEnabled(groupIn.ModelRoutingEnabled).
		SetMcpXMLInject(groupIn.MCPXMLInject).
		SetSoraStorageQuotaBytes(groupIn.SoraStorageQuotaBytes).
		SetInputModerationEnabled(groupIn.InputModerationEnabled).
		SetInputModerationAutoDisableUser(groupIn.InputModerationAutoDisableUser).
		SetInputModerationActionMode(groupIn.InputModerationActionMode).
		SetInputModerationCooldownMinutes(groupIn.InputModerationCooldownMinutes).
		SetInputModerationDisableAfterHits(groupIn.InputModerationDisableAfterHits).
		SetInputModerationStrikeWindowHours(groupIn.InputModerationStrikeWindowHours).
		SetInputModerationDedupeMinutes(groupIn.InputModerationDedupeMinutes).
		SetInputModerationMinConfidence(groupIn.InputModerationMinConfidence).
		SetInputModerationPolicy(groupIn.InputModerationPolicy).
		SetCodexClientPolicy(groupIn.CodexClientPolicy).
		SetCodexCnTimezoneGuard(groupIn.CodexCNTimezoneGuard).
		SetCodexTimezoneAction(service.NormalizeCodexTimezoneAction(groupIn.CodexTimezoneAction)).
		SetClientAttestationPolicy(service.NormalizeClientAttestationPolicy(groupIn.ClientAttestationPolicy)).
		SetClaudeDeviceLimitMode(groupIn.ClaudeDeviceLimitMode).
		SetClaudeDeviceBaseLimit(groupIn.ClaudeDeviceBaseLimit).
		SetClaudeEntrypointPolicy(service.NormalizeClaudeEntrypointPolicy(groupIn.ClaudeEntrypointPolicy)).
		SetClaudeEntrypointAllowlist(groupIn.EffectiveClaudeEntrypointAllowlist())
	if groupIn.RequiredLevelID != nil {
		builder = builder.SetRequiredLevelID(*groupIn.RequiredLevelID)
	} else {
		builder = builder.ClearRequiredLevelID()
	}

	// 显式处理可空字段：nil 需要 clear，非 nil 需要 set。
	if groupIn.FiveHourLimitUSD != nil {
		builder = builder.SetFiveHourLimitUsd(*groupIn.FiveHourLimitUSD)
	} else {
		builder = builder.ClearFiveHourLimitUsd()
	}
	if groupIn.DailyLimitUSD != nil {
		builder = builder.SetDailyLimitUsd(*groupIn.DailyLimitUSD)
	} else {
		builder = builder.ClearDailyLimitUsd()
	}
	if groupIn.WeeklyLimitUSD != nil {
		builder = builder.SetWeeklyLimitUsd(*groupIn.WeeklyLimitUSD)
	} else {
		builder = builder.ClearWeeklyLimitUsd()
	}
	if groupIn.MonthlyLimitUSD != nil {
		builder = builder.SetMonthlyLimitUsd(*groupIn.MonthlyLimitUSD)
	} else {
		builder = builder.ClearMonthlyLimitUsd()
	}
	if groupIn.SubscriptionRevenueRate != nil {
		builder = builder.SetSubscriptionRevenueRate(*groupIn.SubscriptionRevenueRate)
	} else {
		builder = builder.ClearSubscriptionRevenueRate()
	}
	if groupIn.ImagePrice1K != nil {
		builder = builder.SetImagePrice1k(*groupIn.ImagePrice1K)
	} else {
		builder = builder.ClearImagePrice1k()
	}
	if groupIn.ImagePrice2K != nil {
		builder = builder.SetImagePrice2k(*groupIn.ImagePrice2K)
	} else {
		builder = builder.ClearImagePrice2k()
	}
	if groupIn.ImagePrice4K != nil {
		builder = builder.SetImagePrice4k(*groupIn.ImagePrice4K)
	} else {
		builder = builder.ClearImagePrice4k()
	}

	// The plan is written only when the save carried it (or a demotion
	// cleared it): the rest of groupIn may come from a read before another
	// admin changed the plan.
	newPlan := nullStringPtr(oldPlan)
	switch {
	case wasMarketTier && !groupIn.MarketTier:
		// This update demotes the tier (decided on the locked row): the plan
		// goes with it, also one another admin set after this save read the
		// group.
		newPlan = nil
		builder = builder.ClearMarketPlan()
	case groupIn.MarketPlanWrite:
		newPlan = groupIn.MarketPlan
		if newPlan != nil {
			builder = builder.SetMarketPlan(*newPlan)
		} else {
			builder = builder.ClearMarketPlan()
		}
	}

	// Free pricing: market_pricing is never written by an update (migration
	// 139 trigger); each ask bound only when the save carried it. The final
	// range is the locked row's other bounds plus these (CHECK validated).
	if oldPricing == service.MarketPricingAsk {
		for _, f := range []struct {
			write bool
			v     *decimal.Decimal
			set   func(string) *dbent.GroupUpdateOne
		}{
			{groupIn.MarketAskMinWrite, groupIn.MarketAskMin, builder.SetMarketAskMin},
			{groupIn.MarketAskMaxWrite, groupIn.MarketAskMax, builder.SetMarketAskMax},
			{groupIn.MarketAskStepWrite, groupIn.MarketAskStep, builder.SetMarketAskStep},
		} {
			if f.write && f.v != nil {
				builder = f.set(f.v.String())
			}
		}
	}

	// 处理 FallbackGroupID：nil 时清除，否则设置
	if groupIn.FallbackGroupID != nil {
		builder = builder.SetFallbackGroupID(*groupIn.FallbackGroupID)
	} else {
		builder = builder.ClearFallbackGroupID()
	}
	// 处理 FallbackGroupIDOnInvalidRequest：nil 时清除，否则设置
	if groupIn.FallbackGroupIDOnInvalidRequest != nil {
		builder = builder.SetFallbackGroupIDOnInvalidRequest(*groupIn.FallbackGroupIDOnInvalidRequest)
	} else {
		builder = builder.ClearFallbackGroupIDOnInvalidRequest()
	}

	// 处理 ModelRouting 及其中的内部兼容开关：nil 时清除，否则设置。
	if storedRouting := service.EncodeGroupModelRouting(groupIn.ModelRouting, groupIn.EffectiveClaudeEnvironmentMode()); storedRouting != nil {
		builder = builder.SetModelRouting(storedRouting)
	} else {
		builder = builder.ClearModelRouting()
	}

	// 处理 SupportedModelScopes（始终设置，空数组表示不限制）
	builder = builder.SetSupportedModelScopes(groupIn.SupportedModelScopes)
	builder = builder.SetBlockedModelPatterns(blockedModelPatterns)
	builder = builder.SetModelRateMultipliers(modelRates)
	builder = builder.SetInputModerationCategories(groupIn.InputModerationCategories)

	updated, err := builder.Save(ctx)
	if err != nil {
		if mapped := translateMarketTierGuardError(err); mapped != err {
			return ownTx, mapped
		}
		return ownTx, translatePersistenceError(err, service.ErrGroupNotFound, service.ErrGroupExists)
	}
	switch {
	case wasMarketTier && !groupIn.MarketTier:
		if err := marketRemoveGroupTx(ctx, client, groupIn.ID, service.MarketListingActionGroupDemoted); err != nil {
			return ownTx, err
		}
	case groupIn.MarketTier && !equalNullableString(oldPlan, newPlan):
		// Re-classified: listings selected here whose plan no longer matches
		// are unlisted like a demotion (same transaction, group row locked).
		if err := marketReplanGroupTx(ctx, client, groupIn.ID, newPlan); err != nil {
			return ownTx, err
		}
	}
	groupIn.MarketPlan = newPlan
	groupIn.MarketPricing = service.NormalizeMarketPricing(updated.MarketPricing)
	groupIn.MarketAskMin = service.ParseStoredMarketRate(updated.MarketAskMin)
	groupIn.MarketAskMax = service.ParseStoredMarketRate(updated.MarketAskMax)
	groupIn.MarketAskStep = service.ParseStoredMarketRate(updated.MarketAskStep)
	if oldPricing == service.MarketPricingAsk && groupIn.MarketTier {
		// A changed range unlists exactly the listings of this tier whose
		// ask is no longer allowed (range and grid), with the group row
		// still locked (lock order group → listings).
		changed := !equalStoredRate(oldAskMin, groupIn.MarketAskMin) || !equalStoredRate(oldAskMax, groupIn.MarketAskMax) ||
			!equalStoredRate(oldAsk, groupIn.MarketAskStep)
		if r := groupIn.AskRange(); changed && r != nil {
			if err := marketRerangeGroupTx(ctx, client, groupIn.ID, r); err != nil {
				return ownTx, err
			}
		}
	}
	if tx != nil {
		if err := tx.Commit(); err != nil {
			return ownTx, err
		}
	}
	groupIn.UpdatedAt = updated.UpdatedAt
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventGroupChanged, nil, &groupIn.ID, nil); err != nil {
		logger.LegacyPrintf("repository.group", "[SchedulerOutbox] enqueue group update failed: group=%d err=%v", groupIn.ID, err)
	}
	return ownTx, nil
}

func (r *groupRepository) Delete(ctx context.Context, id int64) error {
	tx, err := r.client.Tx(ctx)
	if err != nil && !errors.Is(err, dbent.ErrTxStarted) {
		return err
	}
	client := r.client
	if err == nil {
		defer func() { _ = tx.Rollback() }()
		client = tx.Client()
	}
	if _, err := client.Group.Delete().Where(group.IDEQ(id)).Exec(ctx); err != nil {
		return translatePersistenceError(err, service.ErrGroupNotFound, nil)
	}
	// Market listings drop the deleted group in the same transaction (the
	// soft delete above holds the group row lock).
	if err := marketRemoveGroupTx(ctx, client, id, service.MarketListingActionGroupDeleted); err != nil {
		return err
	}
	if tx != nil {
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventGroupChanged, nil, &id, nil); err != nil {
		logger.LegacyPrintf("repository.group", "[SchedulerOutbox] enqueue group delete failed: group=%d err=%v", id, err)
	}
	return nil
}

func (r *groupRepository) List(ctx context.Context, params pagination.PaginationParams) ([]service.Group, *pagination.PaginationResult, error) {
	return r.ListWithFilters(ctx, params, "", "", "", nil)
}

func (r *groupRepository) ListWithFilters(ctx context.Context, params pagination.PaginationParams, platform, status, search string, isExclusive *bool) ([]service.Group, *pagination.PaginationResult, error) {
	q := r.client.Group.Query()

	if platform != "" {
		q = q.Where(group.PlatformEQ(platform))
	}
	if status != "" {
		q = q.Where(group.StatusEQ(status))
	}
	if search != "" {
		q = q.Where(group.Or(
			group.NameContainsFold(search),
			group.DescriptionContainsFold(search),
		))
	}
	if isExclusive != nil {
		q = q.Where(group.IsExclusiveEQ(*isExclusive))
	}

	total, err := q.Clone().Count(ctx)
	if err != nil {
		return nil, nil, err
	}

	groups, err := q.
		WithRequiredLevel().
		Offset(params.Offset()).
		Limit(params.Limit()).
		Order(dbent.Asc(group.FieldSortOrder), dbent.Asc(group.FieldID)).
		All(ctx)
	if err != nil {
		return nil, nil, err
	}

	groupIDs := make([]int64, 0, len(groups))
	outGroups := make([]service.Group, 0, len(groups))
	for i := range groups {
		g := groupEntityToService(groups[i])
		outGroups = append(outGroups, *g)
		groupIDs = append(groupIDs, g.ID)
	}

	counts, err := r.loadAccountCounts(ctx, groupIDs)
	if err == nil {
		for i := range outGroups {
			c := counts[outGroups[i].ID]
			outGroups[i].AccountCount = c.Total
			outGroups[i].ActiveAccountCount = c.Active
			outGroups[i].RateLimitedAccountCount = c.RateLimited
		}
	}

	return outGroups, paginationResultFromTotal(int64(total), params), nil
}

func (r *groupRepository) ListActive(ctx context.Context) ([]service.Group, error) {
	groups, err := r.client.Group.Query().
		Where(group.StatusEQ(service.StatusActive)).
		WithRequiredLevel().
		Order(dbent.Asc(group.FieldSortOrder), dbent.Asc(group.FieldID)).
		All(ctx)
	if err != nil {
		return nil, err
	}

	groupIDs := make([]int64, 0, len(groups))
	outGroups := make([]service.Group, 0, len(groups))
	for i := range groups {
		g := groupEntityToService(groups[i])
		outGroups = append(outGroups, *g)
		groupIDs = append(groupIDs, g.ID)
	}

	counts, err := r.loadAccountCounts(ctx, groupIDs)
	if err == nil {
		for i := range outGroups {
			c := counts[outGroups[i].ID]
			outGroups[i].AccountCount = c.Total
			outGroups[i].ActiveAccountCount = c.Active
			outGroups[i].RateLimitedAccountCount = c.RateLimited
		}
	}

	return outGroups, nil
}

func (r *groupRepository) ListActiveByPlatform(ctx context.Context, platform string) ([]service.Group, error) {
	groups, err := r.client.Group.Query().
		Where(group.StatusEQ(service.StatusActive), group.PlatformEQ(platform)).
		WithRequiredLevel().
		Order(dbent.Asc(group.FieldSortOrder), dbent.Asc(group.FieldID)).
		All(ctx)
	if err != nil {
		return nil, err
	}

	groupIDs := make([]int64, 0, len(groups))
	outGroups := make([]service.Group, 0, len(groups))
	for i := range groups {
		g := groupEntityToService(groups[i])
		outGroups = append(outGroups, *g)
		groupIDs = append(groupIDs, g.ID)
	}

	counts, err := r.loadAccountCounts(ctx, groupIDs)
	if err == nil {
		for i := range outGroups {
			c := counts[outGroups[i].ID]
			outGroups[i].AccountCount = c.Total
			outGroups[i].ActiveAccountCount = c.Active
			outGroups[i].RateLimitedAccountCount = c.RateLimited
		}
	}

	return outGroups, nil
}

func (r *groupRepository) ExistsByName(ctx context.Context, name string) (bool, error) {
	return r.client.Group.Query().Where(group.NameEQ(name)).Exist(ctx)
}

// ExistsByIDs 批量检查分组是否存在（仅检查未软删除记录）。
// 返回结构：map[groupID]exists。
func (r *groupRepository) ExistsByIDs(ctx context.Context, ids []int64) (map[int64]bool, error) {
	result := make(map[int64]bool, len(ids))
	if len(ids) == 0 {
		return result, nil
	}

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
		result[id] = false
	}
	if len(uniqueIDs) == 0 {
		return result, nil
	}

	rows, err := r.sql.QueryContext(ctx, `
		SELECT id
		FROM groups
		WHERE id = ANY($1) AND deleted_at IS NULL
	`, pq.Array(uniqueIDs))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		result[id] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

// GetAccountCount counts every member of the group (admin bindings and
// market listings), like the admin account list filtered by group.
func (r *groupRepository) GetAccountCount(ctx context.Context, groupID int64) (total int64, active int64, err error) {
	var rateLimited int64
	err = scanSingleRow(ctx, r.sql,
		`SELECT COUNT(*),
			COUNT(*) FILTER (WHERE a.status = 'active' AND a.schedulable = true),
			COUNT(*) FILTER (WHERE a.status = 'active' AND (
				a.rate_limit_reset_at > NOW() OR
				a.overload_until > NOW() OR
				a.temp_unschedulable_until > NOW()
			))
		FROM account_groups ag JOIN accounts a ON a.id = ag.account_id
		WHERE ag.group_id = $1`,
		[]any{groupID}, &total, &active, &rateLimited)
	return
}

// DeleteAccountGroupsByGroupID clears the group's admin bindings (the
// group-side replace); market listings stay.
func (r *groupRepository) DeleteAccountGroupsByGroupID(ctx context.Context, groupID int64) (int64, error) {
	res, err := r.sql.ExecContext(ctx, "DELETE FROM account_groups WHERE group_id = $1 AND source = 'admin'", groupID)
	if err != nil {
		return 0, err
	}
	affected, _ := res.RowsAffected()
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventGroupChanged, nil, &groupID, nil); err != nil {
		logger.LegacyPrintf("repository.group", "[SchedulerOutbox] enqueue group account clear failed: group=%d err=%v", groupID, err)
	}
	return affected, nil
}

func (r *groupRepository) DeleteCascade(ctx context.Context, id int64) ([]int64, error) {
	g, err := r.client.Group.Query().Where(group.IDEQ(id)).Only(ctx)
	if err != nil {
		return nil, translatePersistenceError(err, service.ErrGroupNotFound, nil)
	}
	groupSvc := groupEntityToService(g)

	// 使用 ent 事务统一包裹：避免手工基于 *sql.Tx 构造 ent client 带来的驱动断言问题，
	// 同时保证级联删除的原子性。
	tx, err := r.client.Tx(ctx)
	if err != nil && !errors.Is(err, dbent.ErrTxStarted) {
		return nil, err
	}
	exec := r.client
	txClient := r.client
	if err == nil {
		defer func() { _ = tx.Rollback() }()
		exec = tx.Client()
		txClient = exec
	}
	// err 为 dbent.ErrTxStarted 时，复用当前 client 参与同一事务。

	// Lock the group row to avoid concurrent writes while we cascade.
	// 这里使用 exec.QueryContext 手动扫描，确保同一事务内加锁并能区分"未找到"与其他错误。
	rows, err := exec.QueryContext(ctx, "SELECT id FROM groups WHERE id = $1 AND deleted_at IS NULL FOR UPDATE", id)
	if err != nil {
		return nil, err
	}
	var lockedID int64
	if rows.Next() {
		if err := rows.Scan(&lockedID); err != nil {
			_ = rows.Close()
			return nil, err
		}
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if lockedID == 0 {
		return nil, service.ErrGroupNotFound
	}

	var affectedUserIDs []int64
	if groupSvc.IsSubscriptionType() {
		// 只查询未软删除的订阅，避免通知已取消订阅的用户
		rows, err := exec.QueryContext(ctx, "SELECT user_id FROM user_subscriptions WHERE group_id = $1 AND deleted_at IS NULL", id)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var userID int64
			if scanErr := rows.Scan(&userID); scanErr != nil {
				_ = rows.Close()
				return nil, scanErr
			}
			affectedUserIDs = append(affectedUserIDs, userID)
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}

		// 软删除订阅：设置 deleted_at 而非硬删除
		if _, err := exec.ExecContext(ctx, "UPDATE user_subscriptions SET deleted_at = NOW() WHERE group_id = $1 AND deleted_at IS NULL", id); err != nil {
			return nil, err
		}
	}

	// 2. Clear group_id for api keys bound to this group.
	// 仅更新未软删除的记录，避免修改已删除数据，保证审计与历史回溯一致性。
	// 与 APIKeyRepository 的软删除语义保持一致，减少跨模块行为差异。
	if _, err := txClient.APIKey.Update().
		Where(apikey.GroupIDEQ(id), apikey.DeletedAtIsNil()).
		ClearGroupID().
		Save(ctx); err != nil {
		return nil, err
	}

	// 3. Remove the group id from user_allowed_groups join table.
	// Legacy users.allowed_groups 列已弃用，不再同步。
	if _, err := exec.ExecContext(ctx, "DELETE FROM user_allowed_groups WHERE group_id = $1", id); err != nil {
		return nil, err
	}

	// 4. Market listings drop the group (unlist if it was selected, history
	// kept), then every account_groups join row goes.
	if err := marketRemoveGroupTx(ctx, exec, id, service.MarketListingActionGroupDeleted); err != nil {
		return nil, err
	}
	if _, err := exec.ExecContext(ctx, "DELETE FROM account_groups WHERE group_id = $1", id); err != nil {
		return nil, err
	}

	// 5. Soft-delete group itself.
	if _, err := txClient.Group.Delete().Where(group.IDEQ(id)).Exec(ctx); err != nil {
		return nil, err
	}

	if tx != nil {
		if err := tx.Commit(); err != nil {
			return nil, err
		}
	}
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventGroupChanged, nil, &id, nil); err != nil {
		logger.LegacyPrintf("repository.group", "[SchedulerOutbox] enqueue group cascade delete failed: group=%d err=%v", id, err)
	}

	return affectedUserIDs, nil
}

type groupAccountCounts struct {
	Total       int64
	Active      int64
	RateLimited int64
}

func (r *groupRepository) loadAccountCounts(ctx context.Context, groupIDs []int64) (counts map[int64]groupAccountCounts, err error) {
	counts = make(map[int64]groupAccountCounts, len(groupIDs))
	if len(groupIDs) == 0 {
		return counts, nil
	}

	rows, err := r.sql.QueryContext(
		ctx,
		`SELECT ag.group_id,
			COUNT(*) AS total,
			COUNT(*) FILTER (WHERE a.status = 'active' AND a.schedulable = true) AS active,
			COUNT(*) FILTER (WHERE a.status = 'active' AND (
				a.rate_limit_reset_at > NOW() OR
				a.overload_until > NOW() OR
				a.temp_unschedulable_until > NOW()
			)) AS rate_limited
		FROM account_groups ag
		JOIN accounts a ON a.id = ag.account_id
		WHERE ag.group_id = ANY($1)
		GROUP BY ag.group_id`,
		pq.Array(groupIDs),
	)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = closeErr
			counts = nil
		}
	}()

	for rows.Next() {
		var groupID int64
		var c groupAccountCounts
		if err = rows.Scan(&groupID, &c.Total, &c.Active, &c.RateLimited); err != nil {
			return nil, err
		}
		counts[groupID] = c
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}

	return counts, nil
}

// GetAccountIDsByGroupIDs 获取多个分组的所有账号 ID（去重）
func (r *groupRepository) GetAccountIDsByGroupIDs(ctx context.Context, groupIDs []int64) ([]int64, error) {
	if len(groupIDs) == 0 {
		return nil, nil
	}

	rows, err := r.sql.QueryContext(
		ctx,
		// Copy admin bindings only: market listings are never copied.
		"SELECT DISTINCT account_id FROM account_groups WHERE group_id = ANY($1) AND source = 'admin' ORDER BY account_id",
		pq.Array(groupIDs),
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var accountIDs []int64
	for rows.Next() {
		var accountID int64
		if err := rows.Scan(&accountID); err != nil {
			return nil, err
		}
		accountIDs = append(accountIDs, accountID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	return accountIDs, nil
}

// BindAccountsToGroup 将多个账号绑定到指定分组（批量插入，忽略已存在的绑定）
func (r *groupRepository) BindAccountsToGroup(ctx context.Context, groupID int64, accountIDs []int64) error {
	if len(accountIDs) == 0 {
		return nil
	}

	// 使用 INSERT ... ON CONFLICT DO NOTHING 忽略已存在的绑定（含号主上架的
	// market 行：保持为 market，不改写为 admin）
	// Like BindGroups, the account rows are locked first (FOR NO KEY UPDATE,
	// in id order, held by the statement's transaction): a guarded owner
	// assignment (requireOnlyHostedGroupTx) then never misses a hosted binding
	// added concurrently. The uncorrelated COUNT runs once, before the first
	// row is inserted, and reads every locked row. The insert itself is
	// unchanged (an id with no account row still fails the foreign key).
	_, err := r.sql.ExecContext(
		ctx,
		`WITH locked AS (
		     SELECT id FROM accounts WHERE id = ANY($1::bigint[]) ORDER BY id FOR NO KEY UPDATE
		 )
		 INSERT INTO account_groups (account_id, group_id, priority, created_at)
		 SELECT unnest($1::bigint[]), $2, 50, NOW()
		 WHERE (SELECT COUNT(*) FROM locked) IS NOT NULL
		 ON CONFLICT (account_id, group_id) DO NOTHING`,
		pq.Array(accountIDs),
		groupID,
	)
	if err != nil {
		// An ask tier refuses admin members (migration 139 trigger).
		return translateMarketTierGuardError(err)
	}

	// 发送调度器事件
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventGroupChanged, nil, &groupID, nil); err != nil {
		logger.LegacyPrintf("repository.group", "[SchedulerOutbox] enqueue bind accounts to group failed: group=%d err=%v", groupID, err)
	}

	return nil
}

// UpdateSortOrders 批量更新分组排序
func (r *groupRepository) UpdateSortOrders(ctx context.Context, updates []service.GroupSortOrderUpdate) error {
	if len(updates) == 0 {
		return nil
	}

	// 去重后保留最后一次排序值，避免重复 ID 造成 CASE 分支冲突。
	sortOrderByID := make(map[int64]int, len(updates))
	groupIDs := make([]int64, 0, len(updates))
	for _, u := range updates {
		if u.ID <= 0 {
			continue
		}
		if _, exists := sortOrderByID[u.ID]; !exists {
			groupIDs = append(groupIDs, u.ID)
		}
		sortOrderByID[u.ID] = u.SortOrder
	}
	if len(groupIDs) == 0 {
		return nil
	}

	// 与旧实现保持一致：任何不存在/已删除的分组都返回 not found，且不执行更新。
	var existingCount int
	if err := scanSingleRow(
		ctx,
		r.sql,
		`SELECT COUNT(*) FROM groups WHERE deleted_at IS NULL AND id = ANY($1)`,
		[]any{pq.Array(groupIDs)},
		&existingCount,
	); err != nil {
		return err
	}
	if existingCount != len(groupIDs) {
		return service.ErrGroupNotFound
	}

	args := make([]any, 0, len(groupIDs)*2+1)
	caseClauses := make([]string, 0, len(groupIDs))
	placeholder := 1
	for _, id := range groupIDs {
		caseClauses = append(caseClauses, fmt.Sprintf("WHEN $%d THEN $%d", placeholder, placeholder+1))
		args = append(args, id, sortOrderByID[id])
		placeholder += 2
	}
	args = append(args, pq.Array(groupIDs))

	query := fmt.Sprintf(`
		UPDATE groups
		SET sort_order = CASE id
			%s
			ELSE sort_order
		END
		WHERE deleted_at IS NULL AND id = ANY($%d)
	`, strings.Join(caseClauses, "\n\t\t\t"), placeholder)

	// One transaction that locks the rows in id order, rerun once on a
	// deadlock (40P01) against a concurrent group save (whose market tier
	// trigger share-locks a fallback target after locking its own row).
	// Only a transaction this method opened is rerun: on a caller's
	// transaction the deadlock is returned as is (the transaction is aborted).
	err := r.updateSortOrdersOnce(ctx, groupIDs, query, args)
	if _, ownTx := r.sql.(*sql.DB); ownTx && isPostgresDeadlock(err) {
		err = r.updateSortOrdersOnce(ctx, groupIDs, query, args)
	}
	if err != nil {
		return err
	}

	for _, id := range groupIDs {
		if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventGroupChanged, nil, &id, nil); err != nil {
			logger.LegacyPrintf("repository.group", "[SchedulerOutbox] enqueue group sort update failed: group=%d err=%v", id, err)
		}
	}
	return nil
}

// ListFallbackReferrers lists live groups whose claude_code_only fallback or
// invalid-request fallback points at groupID (a market tier may not be
// entered through a fallback chain).
func (r *groupRepository) ListFallbackReferrers(ctx context.Context, groupID int64) ([]int64, error) {
	rows, err := r.sql.QueryContext(ctx, `
		SELECT id FROM groups
		WHERE deleted_at IS NULL AND id <> $1
		  AND (fallback_group_id = $1 OR fallback_group_id_on_invalid_request = $1)
		ORDER BY id`, groupID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (r *groupRepository) updateSortOrdersOnce(ctx context.Context, groupIDs []int64, query string, args []any) error {
	exec := r.sql
	var tx *sql.Tx
	if db, ok := r.sql.(*sql.DB); ok {
		var err error
		if tx, err = db.BeginTx(ctx, nil); err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		exec = tx
		if _, err := tx.ExecContext(ctx,
			"SELECT id FROM groups WHERE deleted_at IS NULL AND id = ANY($1) ORDER BY id FOR UPDATE",
			pq.Array(groupIDs)); err != nil {
			return err
		}
	}
	result, err := exec.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected != int64(len(groupIDs)) {
		return service.ErrGroupNotFound
	}
	if tx != nil {
		return tx.Commit()
	}
	return nil
}

// ListMarketTierIDs returns which of the given live groups are market tiers.
func (r *groupRepository) ListMarketTierIDs(ctx context.Context, groupIDs []int64) ([]int64, error) {
	if len(groupIDs) == 0 {
		return nil, nil
	}
	rows, err := r.sql.QueryContext(ctx,
		"SELECT id FROM groups WHERE id = ANY($1) AND deleted_at IS NULL AND market_tier ORDER BY id", pq.Array(groupIDs))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// equalStoredRate compares a NUMERIC column read as text with a decimal.
func equalStoredRate(stored sql.NullString, v *decimal.Decimal) bool {
	old := marketRateFromNull(stored)
	if old == nil || v == nil {
		return old == nil && v == nil
	}
	return old.Equal(*v)
}

// ListMarketAskTierIDs: which of groupIDs are ask tiers (deleted groups
// included: market_pricing never changes).
func (r *groupRepository) ListMarketAskTierIDs(ctx context.Context, groupIDs []int64) ([]int64, error) {
	if len(groupIDs) == 0 {
		return nil, nil
	}
	rows, err := r.sql.QueryContext(ctx,
		"SELECT id FROM groups WHERE id = ANY($1) AND market_pricing = 'ask' ORDER BY id", pq.Array(groupIDs))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
