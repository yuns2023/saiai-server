package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/shopspring/decimal"
)

type hostedOwnerRepository struct {
	db       *sql.DB
	accounts *accountRepository
}

// NewHostedOwnerRepository serves account ownership writes and owner-scoped
// usage queries. Owner attribution always comes from the database
// (accounts.owner_user_id / usage_logs.account_owner_user_id), never from
// cached account objects.
func NewHostedOwnerRepository(client *dbent.Client, sqlDB *sql.DB, schedulerCache service.SchedulerCache) service.HostedOwnerRepository {
	return &hostedOwnerRepository{
		db:       sqlDB,
		accounts: newAccountRepositoryWithSQL(client, sqlDB, schedulerCache),
	}
}

func (r *hostedOwnerRepository) SetAccountOwner(ctx context.Context, accountID int64, ownerUserID *int64, adminUserID int64) (bool, error) {
	if accountID <= 0 {
		return false, service.ErrAccountNotFound
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()

	changed, err := setAccountOwnerTx(ctx, tx, accountID, ownerUserID, adminUserID)
	if err != nil || !changed {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	// Best-effort refresh of the cached copy (informational only; nothing
	// attributes usage or authorizes from the cached owner).
	r.accounts.syncSchedulerAccountSnapshot(ctx, accountID)
	return true, nil
}

// SetAccountOwnerForHostedGroup sets the owner like SetAccountOwner, but only
// while the account's admin bindings map, through hosted_owner_groups, to
// exactly {(groupID, ownerUserID)} (ordinary groups may coexist). The check
// runs in the same transaction after the account row lock; a mismatch is
// ErrHostedGroupOwnerMismatch with nothing written.
func (r *hostedOwnerRepository) SetAccountOwnerForHostedGroup(ctx context.Context, accountID, ownerUserID, groupID, adminUserID int64) (bool, error) {
	if accountID <= 0 {
		return false, service.ErrAccountNotFound
	}
	if ownerUserID <= 0 || groupID <= 0 {
		return false, service.ErrHostedGroupOwnerMismatch
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()

	owner := ownerUserID
	changed, err := setAccountOwnerTxExpecting(ctx, tx, accountID, &owner, adminUserID, groupID)
	if err != nil || !changed {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	r.accounts.syncSchedulerAccountSnapshot(ctx, accountID)
	return true, nil
}

// setAccountOwnerTx applies the ownership state machine inside the caller's
// transaction (exec must be a transaction): lock the account row, no-op on
// the same value, reject a transfer to anyone but a previous owner, write the
// column and the history row. The caller commits and syncs caches.
func setAccountOwnerTx(ctx context.Context, exec sqlExecutor, accountID int64, ownerUserID *int64, adminUserID int64) (bool, error) {
	return setAccountOwnerTxExpecting(ctx, exec, accountID, ownerUserID, adminUserID, 0)
}

// setAccountOwnerTxExpecting is setAccountOwnerTx with an optional hosted
// group precondition (expectHostedGroupID > 0), checked right after the
// account row lock and before every other rule.
func setAccountOwnerTxExpecting(ctx context.Context, exec sqlExecutor, accountID int64, ownerUserID *int64, adminUserID, expectHostedGroupID int64) (bool, error) {
	// FOR NO KEY UPDATE serializes owner changes per account without
	// conflicting with the KEY SHARE locks taken by foreign-key checks of
	// concurrent inserts that reference this account.
	var current sql.NullInt64
	if err := scanSingleRow(ctx, exec,
		"SELECT owner_user_id FROM accounts WHERE id = $1 AND deleted_at IS NULL FOR NO KEY UPDATE",
		[]any{accountID}, &current,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, service.ErrAccountNotFound
		}
		return false, err
	}

	if expectHostedGroupID > 0 {
		if ownerUserID == nil {
			return false, service.ErrHostedGroupOwnerMismatch
		}
		if err := requireOnlyHostedGroupTx(ctx, exec, accountID, expectHostedGroupID, *ownerUserID); err != nil {
			return false, err
		}
	}

	if sameOwner(current, ownerUserID) {
		return false, nil
	}

	if ownerUserID != nil {
		target := *ownerUserID
		if current.Valid && current.Int64 != target {
			return false, service.ErrAccountOwnerTransferForbidden
		}
		var foreign bool
		if err := scanSingleRow(ctx, exec, `
			SELECT EXISTS (
				SELECT 1 FROM account_owner_events
				WHERE account_id = $1
				  AND ((old_owner_user_id IS NOT NULL AND old_owner_user_id <> $2)
				    OR (new_owner_user_id IS NOT NULL AND new_owner_user_id <> $2))
			)`, []any{accountID, target}, &foreign); err != nil {
			return false, err
		}
		if foreign {
			return false, service.ErrAccountOwnerTransferForbidden
		}
	}

	var newValue any
	if ownerUserID != nil {
		newValue = *ownerUserID
	}
	if _, err := exec.ExecContext(ctx,
		"UPDATE accounts SET owner_user_id = $2, updated_at = NOW() WHERE id = $1",
		accountID, newValue,
	); err != nil {
		return false, err
	}
	var oldValue any
	if current.Valid {
		oldValue = current.Int64
	}
	var adminValue any
	if adminUserID > 0 {
		adminValue = adminUserID
	}
	if _, err := exec.ExecContext(ctx,
		"INSERT INTO account_owner_events (account_id, old_owner_user_id, new_owner_user_id, admin_user_id) VALUES ($1, $2, $3, $4)",
		accountID, oldValue, newValue, adminValue,
	); err != nil {
		return false, err
	}
	// Clearing the owner stops sharing in the same transaction (market rows
	// and outbox included). Assigning an owner never lists the account.
	if ownerUserID == nil {
		if err := marketUnlistAccountTx(ctx, exec, accountID, service.MarketListingActionOwnerCleared, false, service.MarketListingActorAdmin, adminUserID); err != nil {
			return false, err
		}
	}
	return true, nil
}

// requireOnlyHostedGroupTx checks that the account's admin bindings that
// are hosted groups (hosted_owner_groups) are exactly {(groupID, ownerUserID)}.
// The caller holds the account row lock (FOR NO KEY UPDATE), and every writer
// that inserts admin bindings of an existing account takes that lock first
// (BindGroups, BindAccountsToGroup, AddToGroup), so no new hosted binding can
// appear before the commit. FOR SHARE on the binding, mapping and group rows
// read blocks a concurrent delete of a binding (BindGroups, group clear/delete),
// a change of the mapping (ensureHostedOwnerGroup's upsert) and a soft delete
// of the group until the commit; in-flight ones are waited for and their
// result is what this read sees.
func requireOnlyHostedGroupTx(ctx context.Context, exec sqlExecutor, accountID, groupID, ownerUserID int64) error {
	// Mapping rows, then group rows, then the bindings: the order approval
	// (ensureHostedOwnerGroup: mapping, then group) and DeleteCascade (group,
	// then bindings) imply, so no wait cycle forms with them.
	if _, err := exec.ExecContext(ctx, `
		SELECT 1 FROM hosted_owner_groups
		WHERE group_id IN (SELECT group_id FROM account_groups WHERE account_id = $1 AND source = $2)
		ORDER BY group_id
		FOR SHARE`, accountID, service.AccountGroupSourceAdmin); err != nil {
		return err
	}
	// The hosted groups' rows: a soft delete (an UPDATE of the row) in flight
	// is waited for, and one cannot start before the commit, so the liveness
	// read below holds until then.
	if _, err := exec.ExecContext(ctx, `
		SELECT 1 FROM groups
		WHERE id IN (
			SELECT ag.group_id FROM account_groups ag
			JOIN hosted_owner_groups hog ON hog.group_id = ag.group_id
			WHERE ag.account_id = $1 AND ag.source = $2)
		ORDER BY id
		FOR SHARE`, accountID, service.AccountGroupSourceAdmin); err != nil {
		return err
	}
	// Only live groups count: a binding left on a soft-deleted group (it schedules
	// nothing) neither matches the expected group nor blocks it.
	rows, err := exec.QueryContext(ctx, `
		SELECT ag.group_id, hog.user_id
		FROM account_groups ag
		JOIN hosted_owner_groups hog ON hog.group_id = ag.group_id
		JOIN groups g ON g.id = ag.group_id AND g.deleted_at IS NULL
		WHERE ag.account_id = $1 AND ag.source = $2
		FOR SHARE OF ag, hog, g`, accountID, service.AccountGroupSourceAdmin)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	matched, other := false, false
	for rows.Next() {
		var g, u int64
		if err := rows.Scan(&g, &u); err != nil {
			return err
		}
		if g == groupID && u == ownerUserID {
			matched = true
		} else {
			other = true
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if !matched || other {
		return service.ErrHostedGroupOwnerMismatch
	}
	return nil
}

func sameOwner(current sql.NullInt64, next *int64) bool {
	if !current.Valid {
		return next == nil
	}
	return next != nil && *next == current.Int64
}

func (r *hostedOwnerRepository) ListCurrentOwnedAccountIDs(ctx context.Context, ownerUserID int64, limit int) ([]int64, error) {
	if ownerUserID <= 0 || limit <= 0 {
		return []int64{}, nil
	}
	rows, err := r.db.QueryContext(ctx,
		"SELECT id FROM accounts WHERE owner_user_id = $1 AND deleted_at IS NULL ORDER BY id LIMIT $2",
		ownerUserID, limit,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	ids := make([]int64, 0)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// ListCurrentOwnedAccounts reads the live accounts owned now and their
// owner-visible labels in one statement, so an account is shown as current
// (and its upstream e-mail is shown at all) only on the owner column's
// current value:
//   - application_name: the owner's own approved application for the
//     account (latest review first); an application by anyone else is never
//     used. When the owner is an admin and has no such application, the
//     admin account name instead (an admin sees those names in the admin
//     pages anyway; accounts an admin created and owns have no application,
//     so they would read only 托管号 #id). Never for a non-admin owner;
//   - upstream_email: first non-blank string among extra.email_address
//     (Anthropic/OpenAI), extra.antigravity_email (Antigravity), and
//     extra.email (Grok/OpenAI), with no fallback to the application;
//   - market_status: the account's listing row when it is the owner's.
func (r *hostedOwnerRepository) ListCurrentOwnedAccounts(ctx context.Context, ownerUserID int64, limit int) ([]service.HostedOwnerCurrentAccount, error) {
	if ownerUserID <= 0 || limit <= 0 {
		return []service.HostedOwnerCurrentAccount{}, nil
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT a.id,
		       COALESCE(NULLIF(btrim(app.display_name), ''),
		                CASE WHEN me.is_admin AND app.found IS NULL THEN NULLIF(btrim(a.name), '') END),
		       COALESCE(
		           CASE WHEN jsonb_typeof(a.extra->'email_address') = 'string'
		                THEN NULLIF(btrim(a.extra->>'email_address'), '') END,
		           CASE WHEN jsonb_typeof(a.extra->'antigravity_email') = 'string'
		                THEN NULLIF(btrim(a.extra->>'antigravity_email'), '') END,
		           CASE WHEN jsonb_typeof(a.extra->'email') = 'string'
		                THEN NULLIF(btrim(a.extra->>'email'), '') END
		       ),
		       l.status, a.claude_plan_kind, COALESCE(a.hosted_plan_kind, a.claude_plan_kind), l.plan
		FROM accounts a
		CROSS JOIN (
			SELECT EXISTS (
				SELECT 1 FROM users u
				WHERE u.id = $1 AND u.role = 'admin' AND u.deleted_at IS NULL
			) AS is_admin
		) me
		LEFT JOIN LATERAL (
			SELECT h.display_name, TRUE AS found
			FROM hosted_account_applications h
			WHERE h.account_id = a.id AND h.user_id = $1 AND h.status = 'approved'
			ORDER BY h.reviewed_at DESC NULLS LAST, h.id DESC
			LIMIT 1
		) app ON TRUE
		LEFT JOIN account_market_listings l ON l.account_id = a.id AND l.owner_user_id = $1
		WHERE a.owner_user_id = $1 AND a.deleted_at IS NULL
		ORDER BY a.id
		LIMIT $2`, ownerUserID, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]service.HostedOwnerCurrentAccount, 0)
	for rows.Next() {
		var (
			item                             service.HostedOwnerCurrentAccount
			name, email, marketState         sql.NullString
			kind, hostedPlanKind, marketPlan sql.NullString
		)
		if err := rows.Scan(&item.AccountID, &name, &email, &marketState, &kind, &hostedPlanKind, &marketPlan); err != nil {
			return nil, err
		}
		item.ApplicationName = nullStringPtr(name)
		item.UpstreamEmail = nullStringPtr(email)
		item.MarketStatus = nullStringPtr(marketState)
		item.ClaudePlanKind = nullStringPtr(kind)
		item.HostedPlanKind = nullStringPtr(hostedPlanKind)
		item.MarketPlan = nullStringPtr(marketPlan)
		out = append(out, item)
	}
	return out, rows.Err()
}

// ownerCardEarningsSQL: $1 owner, $2 since7d, $3 until, $4 since24h. One
// scan of the 7-day window; the 24h sum is a FILTER of it.
const ownerCardEarningsSQL = `
		SELECT x.account_id,
		       COALESCE(SUM(x.amount) FILTER (WHERE x.created_at >= $4), 0)::text,
		       SUM(x.amount)::text
		FROM (` + ownerEarningAccountEntriesSQL + `) x
		GROUP BY x.account_id`

// SummarizeOwnedEarnings: see ownerEarningAccountEntriesSQL for which ledger
// rows count and how they map to an account.
func (r *hostedOwnerRepository) SummarizeOwnedEarnings(ctx context.Context, ownerUserID int64, since7d, since24h, until time.Time) (map[int64]service.HostedOwnerEarningTotals, error) {
	out := make(map[int64]service.HostedOwnerEarningTotals)
	if ownerUserID <= 0 || !since7d.Before(until) {
		return out, nil
	}
	err := queryOwnerEarnings(ctx, r.db, func(rows *sql.Rows) error {
		var (
			accountID int64
			day, week string
			totals    service.HostedOwnerEarningTotals
			err       error
		)
		if err := rows.Scan(&accountID, &day, &week); err != nil {
			return err
		}
		if totals.Last24h, err = decimal.NewFromString(day); err != nil {
			return fmt.Errorf("parse owner earning: %w", err)
		}
		if totals.Last7d, err = decimal.NewFromString(week); err != nil {
			return fmt.Errorf("parse owner earning: %w", err)
		}
		out[accountID] = totals
		return nil
	}, ownerCardEarningsSQL, ownerUserID, since7d, until, since24h)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (r *hostedOwnerRepository) ListEverOwnedAccounts(ctx context.Context, ownerUserID int64, limit int) ([]service.HostedOwnerHistoricalAccount, error) {
	if ownerUserID <= 0 || limit <= 0 {
		return []service.HostedOwnerHistoricalAccount{}, nil
	}
	// Ownership history plus the current column (covers rows assigned
	// outside the API). Deleted accounts stay listed; platform may be NULL.
	rows, err := r.db.QueryContext(ctx, `
		SELECT owned.account_id, a.platform
		FROM (
			SELECT account_id FROM account_owner_events WHERE new_owner_user_id = $1
			UNION
			SELECT id FROM accounts WHERE owner_user_id = $1
		) owned
		LEFT JOIN accounts a ON a.id = owned.account_id
		ORDER BY owned.account_id
		LIMIT $2`, ownerUserID, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]service.HostedOwnerHistoricalAccount, 0)
	for rows.Next() {
		var item service.HostedOwnerHistoricalAccount
		var platform sql.NullString
		if err := rows.Scan(&item.AccountID, &platform); err != nil {
			return nil, err
		}
		if platform.Valid {
			value := platform.String
			item.Platform = &value
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (r *hostedOwnerRepository) CanViewOwnedAccount(ctx context.Context, ownerUserID, accountID int64) (bool, error) {
	if ownerUserID <= 0 || accountID <= 0 {
		return false, nil
	}
	var allowed bool
	err := r.db.QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM accounts WHERE id = $2 AND owner_user_id = $1)
		    OR EXISTS (SELECT 1 FROM account_owner_events WHERE account_id = $2 AND new_owner_user_id = $1)`,
		ownerUserID, accountID).Scan(&allowed)
	return allowed, err
}

func (r *hostedOwnerRepository) SummarizeOwnedUsage(ctx context.Context, ownerUserID int64, accountIDs []int64, since7d, since24h, until time.Time) (map[int64]service.HostedOwnerUsageTotals, map[int64]service.HostedOwnerUsageTotals, error) {
	last24h := make(map[int64]service.HostedOwnerUsageTotals)
	last7d := make(map[int64]service.HostedOwnerUsageTotals)
	if ownerUserID <= 0 || len(accountIDs) == 0 {
		return last24h, last7d, nil
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT account_id,
		       user_id = $1 AS is_self,
		       COUNT(*) AS requests_7d,
		       COALESCE(SUM(total_cost), 0) AS cost_7d,
		       COUNT(*) FILTER (WHERE created_at >= $4) AS requests_24h,
		       COALESCE(SUM(total_cost) FILTER (WHERE created_at >= $4), 0) AS cost_24h,
		       COALESCE(SUM(actual_cost) FILTER (WHERE metered_cost IS NOT NULL), 0) AS fee_7d,
		       COALESCE(SUM(actual_cost) FILTER (WHERE metered_cost IS NOT NULL AND created_at >= $4), 0) AS fee_24h
		FROM usage_logs
		WHERE account_owner_user_id = $1
		  AND account_id = ANY($2)
		  AND created_at >= $3
		  AND created_at < $5
		GROUP BY account_id, is_self`,
		ownerUserID, pq.Array(accountIDs), since7d, since24h, until)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			accountID          int64
			isSelf             bool
			requests7d, req24h int64
			cost7d, cost24h    float64
			fee7d, fee24h      float64
		)
		if err := rows.Scan(&accountID, &isSelf, &requests7d, &cost7d, &req24h, &cost24h, &fee7d, &fee24h); err != nil {
			return nil, nil, err
		}
		week, day := last7d[accountID], last24h[accountID]
		if isSelf {
			week.SelfRequests, week.SelfStandardCost, week.SelfServiceFee = requests7d, cost7d, fee7d
			day.SelfRequests, day.SelfStandardCost, day.SelfServiceFee = req24h, cost24h, fee24h
		} else {
			week.OthersRequests, week.OthersStandardCost = requests7d, cost7d
			day.OthersRequests, day.OthersStandardCost = req24h, cost24h
		}
		last7d[accountID], last24h[accountID] = week, day
	}
	return last24h, last7d, rows.Err()
}

func (r *hostedOwnerRepository) ListOwnedUsage(ctx context.Context, q service.HostedOwnerUsageQuery) ([]service.HostedOwnerUsageRecord, error) {
	if q.OwnerUserID <= 0 || q.AccountID <= 0 || q.Limit <= 0 {
		return []service.HostedOwnerUsageRecord{}, nil
	}
	args := []any{q.OwnerUserID, q.AccountID, q.Start, q.End}
	keyset := ""
	if q.After != nil {
		args = append(args, q.After.CreatedAt, q.After.ID)
		keyset = fmt.Sprintf(" AND (ul.created_at, ul.id) < ($%d, $%d)", len(args)-1, len(args))
	}
	args = append(args, q.Limit)
	query := fmt.Sprintf(`
		SELECT ul.id,
		       ul.created_at,
		       ul.model,
		       ul.input_tokens,
		       ul.output_tokens,
		       ul.cache_creation_tokens,
		       ul.cache_read_tokens,
		       ul.total_cost,
		       ul.user_id = $1 AS is_self,
		       CASE WHEN ul.user_id = $1 THEN ul.actual_cost END AS charged,
		       CASE WHEN ul.user_id = $1 THEN k.name END AS key_name
		FROM usage_logs ul
		LEFT JOIN api_keys k ON k.id = ul.api_key_id AND k.user_id = $1
		WHERE ul.account_owner_user_id = $1
		  AND ul.account_id = $2
		  AND ul.created_at >= $3
		  AND ul.created_at < $4%s
		ORDER BY ul.created_at DESC, ul.id DESC
		LIMIT $%d`, keyset, len(args))
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]service.HostedOwnerUsageRecord, 0, q.Limit)
	for rows.Next() {
		var (
			record  service.HostedOwnerUsageRecord
			charged sql.NullFloat64
			keyName sql.NullString
		)
		if err := rows.Scan(
			&record.ID,
			&record.Row.CreatedAt,
			&record.Row.Model,
			&record.Row.InputTokens,
			&record.Row.OutputTokens,
			&record.Row.CacheCreationTokens,
			&record.Row.CacheReadTokens,
			&record.Row.StandardCost,
			&record.Row.IsSelf,
			&charged,
			&keyName,
		); err != nil {
			return nil, err
		}
		record.Row.CreatedAt = record.Row.CreatedAt.UTC()
		if record.Row.IsSelf {
			if charged.Valid {
				value := charged.Float64
				record.Row.Charged = &value
			}
			if keyName.Valid {
				value := keyName.String
				record.Row.APIKeyName = &value
			}
		}
		out = append(out, record)
	}
	return out, rows.Err()
}

func (r *hostedOwnerRepository) GetUserEmails(ctx context.Context, userIDs []int64) (map[int64]string, error) {
	out := make(map[int64]string, len(userIDs))
	if len(userIDs) == 0 {
		return out, nil
	}
	rows, err := r.db.QueryContext(ctx, "SELECT id, email FROM users WHERE id = ANY($1)", pq.Array(userIDs))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id int64
		var email string
		if err := rows.Scan(&id, &email); err != nil {
			return nil, err
		}
		out[id] = email
	}
	return out, rows.Err()
}

// ListHostedGroupOwners maps the given groups that are some user's hosted
// group (hosted_owner_groups) to that user and email (admin display only).
func (r *hostedOwnerRepository) ListHostedGroupOwners(ctx context.Context, groupIDs []int64) (map[int64]service.HostedGroupOwner, error) {
	out := make(map[int64]service.HostedGroupOwner, len(groupIDs))
	if len(groupIDs) == 0 {
		return out, nil
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT hog.group_id, hog.user_id, u.email
		FROM hosted_owner_groups hog
		JOIN users u ON u.id = hog.user_id
		WHERE hog.group_id = ANY($1)`, pq.Array(groupIDs))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var groupID int64
		var owner service.HostedGroupOwner
		if err := rows.Scan(&groupID, &owner.UserID, &owner.Email); err != nil {
			return nil, err
		}
		out[groupID] = owner
	}
	return out, rows.Err()
}

func (r *hostedOwnerRepository) UserExists(ctx context.Context, userID int64) (bool, error) {
	if userID <= 0 {
		return false, nil
	}
	var exists bool
	err := r.db.QueryRowContext(ctx,
		"SELECT EXISTS (SELECT 1 FROM users WHERE id = $1 AND deleted_at IS NULL)", userID).Scan(&exists)
	return exists, err
}
