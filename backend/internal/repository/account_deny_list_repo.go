package repository

import (
	"context"
	"database/sql"
	"slices"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
)

// Admin account deny lists (migration 148). Written only by
// UpdateLockedWithDenyLists (the admin edit path), never by the generic
// accountRepository.Update, so stale Account copies cannot drop them.

type denyListSQL interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// accountDenyListTable describes one deny list: its table, member column and
// the referenced (soft-deletable) table.
type accountDenyListTable struct {
	table, column, refTable string
	invalid                 error
}

var (
	accountDeniedUsersTable = accountDenyListTable{
		table: "account_denied_users", column: "user_id", refTable: "users",
		invalid: service.ErrInvalidAccountDeniedUsers,
	}
	accountDeniedAPIKeysTable = accountDenyListTable{
		table: "account_denied_api_keys", column: "api_key_id", refTable: "api_keys",
		invalid: service.ErrInvalidAccountDeniedAPIKeys,
	}
)

// replaceAccountDenyListsTx replaces the submitted lists inside the caller's
// transaction and returns, per written list, old ∪ new member IDs.
func replaceAccountDenyListsTx(ctx context.Context, q denyListSQL, accountID int64, deny service.AccountDenyListUpdate) (*service.AccountDenyListChange, error) {
	change := &service.AccountDenyListChange{}
	if deny.UserIDs != nil {
		ids, err := replaceAccountDenyListTx(ctx, q, accountDeniedUsersTable, accountID, *deny.UserIDs)
		if err != nil {
			return nil, err
		}
		change.UserIDs = ids
	}
	if deny.APIKeyIDs != nil {
		ids, err := replaceAccountDenyListTx(ctx, q, accountDeniedAPIKeysTable, accountID, *deny.APIKeyIDs)
		if err != nil {
			return nil, err
		}
		change.APIKeyIDs = ids
	}
	return change, nil
}

// replaceAccountDenyListTx makes the visible (non-soft-deleted) members of
// one list equal to submitted. Every submitted ID must reference a live row;
// rows of soft-deleted members are kept (hidden, harmless).
func replaceAccountDenyListTx(ctx context.Context, q denyListSQL, t accountDenyListTable, accountID int64, submitted []int64) ([]int64, error) {
	for _, id := range submitted {
		if id <= 0 {
			return nil, t.invalid
		}
	}
	next := service.NormalizeAccountIDSet(submitted)
	if len(next) > 0 {
		var live int
		if err := scanSingleRow(ctx, q,
			"SELECT count(*) FROM "+t.refTable+" WHERE id = ANY($1) AND deleted_at IS NULL",
			[]any{pq.Array(next)}, &live); err != nil {
			return nil, err
		}
		if live != len(next) {
			return nil, t.invalid
		}
	}
	previous, err := queryInt64s(ctx, q,
		"SELECT "+t.column+" FROM "+t.table+" WHERE account_id = $1", accountID)
	if err != nil {
		return nil, err
	}
	if _, err := q.ExecContext(ctx,
		"DELETE FROM "+t.table+" d USING "+t.refTable+" r WHERE d.account_id = $1 AND r.id = d."+t.column+
			" AND r.deleted_at IS NULL AND NOT (d."+t.column+" = ANY($2))",
		accountID, pq.Array(next)); err != nil {
		return nil, err
	}
	if len(next) > 0 {
		if _, err := q.ExecContext(ctx,
			"INSERT INTO "+t.table+" (account_id, "+t.column+") SELECT $1, unnest($2::bigint[]) ON CONFLICT DO NOTHING",
			accountID, pq.Array(next)); err != nil {
			return nil, err
		}
	}
	return service.NormalizeAccountIDSet(append(slices.Clone(previous), next...)), nil
}

func queryInt64s(ctx context.Context, q sqlQueryer, query string, args ...any) ([]int64, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// GetAccountDenyLists returns the visible deny lists (soft-deleted users and
// keys hidden), sorted by ID. Never returns nil slices.
func (r *accountRepository) GetAccountDenyLists(ctx context.Context, accountID int64) (*service.AccountDenyLists, error) {
	out := &service.AccountDenyLists{UserIDs: []int64{}, APIKeys: []service.CarpoolAPIKeyRef{}}
	userIDs, err := queryInt64s(ctx, r.sql, `SELECT d.user_id FROM account_denied_users d
		JOIN users u ON u.id = d.user_id AND u.deleted_at IS NULL
		WHERE d.account_id = $1 ORDER BY d.user_id`, accountID)
	if err != nil {
		return nil, err
	}
	if userIDs != nil {
		out.UserIDs = userIDs
	}
	rows, err := r.sql.QueryContext(ctx, `SELECT k.id, k.user_id, k.name FROM account_denied_api_keys d
		JOIN api_keys k ON k.id = d.api_key_id AND k.deleted_at IS NULL
		WHERE d.account_id = $1 ORDER BY k.id`, accountID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var ref service.CarpoolAPIKeyRef
		if err := rows.Scan(&ref.ID, &ref.UserID, &ref.Name); err != nil {
			return nil, err
		}
		out.APIKeys = append(out.APIKeys, ref)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// CountAccountDenyLists returns the visible list sizes of the given accounts
// (accounts with two empty lists are omitted).
func (r *accountRepository) CountAccountDenyLists(ctx context.Context, accountIDs []int64) (map[int64]service.AccountDenyListCounts, error) {
	out := map[int64]service.AccountDenyListCounts{}
	if len(accountIDs) == 0 {
		return out, nil
	}
	rows, err := r.sql.QueryContext(ctx, `SELECT a.id,
			(SELECT count(*) FROM account_denied_users d JOIN users u ON u.id = d.user_id AND u.deleted_at IS NULL
				WHERE d.account_id = a.id),
			(SELECT count(*) FROM account_denied_api_keys d JOIN api_keys k ON k.id = d.api_key_id AND k.deleted_at IS NULL
				WHERE d.account_id = a.id)
		FROM unnest($1::bigint[]) AS a(id)`, pq.Array(accountIDs))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id int64
		var c service.AccountDenyListCounts
		if err := rows.Scan(&id, &c.Users, &c.APIKeys); err != nil {
			return nil, err
		}
		if c.Users > 0 || c.APIKeys > 0 {
			out[id] = c
		}
	}
	return out, rows.Err()
}
