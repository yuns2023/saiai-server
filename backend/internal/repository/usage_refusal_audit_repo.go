package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
)

type usageRefusalAuditRepository struct {
	db *sql.DB
}

func NewUsageRefusalAuditRepository(db *sql.DB) service.UsageRefusalAuditRepository {
	return &usageRefusalAuditRepository{db: db}
}

const (
	refusalAuditUserAlive  = `EXISTS (SELECT 1 FROM users u WHERE u.id = usage_refusal_audits.user_id AND u.deleted_at IS NULL)`
	refusalAuditPurgeWhere = `(expires_at <= NOW() OR NOT EXISTS (SELECT 1 FROM users u WHERE u.id = usage_refusal_audits.user_id AND u.deleted_at IS NULL))`
)

func (r *usageRefusalAuditRepository) InsertRefusalAudit(ctx context.Context, row *service.UsageRefusalAuditRecord) error {
	if row == nil {
		return nil
	}
	aadJSON, err := json.Marshal(row.AAD)
	if err != nil {
		return fmt.Errorf("marshal refusal audit aad: %w", err)
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin refusal audit insert tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// Serialize with user soft delete (UPDATE users SET deleted_at = ...),
	// which removes refusal audits in its own transaction. FOR NO KEY UPDATE
	// blocks concurrently with that update so a late worker can never write
	// back data for a deleted user.
	var deleted bool
	err = tx.QueryRowContext(ctx, `SELECT deleted_at IS NOT NULL FROM users WHERE id = $1 FOR NO KEY UPDATE`, row.UserID).Scan(&deleted)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && deleted) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("lock refusal audit user: %w", err)
	}

	_, err = tx.ExecContext(ctx, `
		INSERT INTO usage_refusal_audits (
			usage_log_id, user_id, api_key_id, account_id,
			request_id, session_id, model, stop_reason, refusal_category,
			request_input_bytes, request_truncated,
			response_bytes, response_truncated,
			key_id, aad, ciphertext, created_at, expires_at
		) VALUES (
			$1, $2, $3, $4,
			$5, $6, $7, $8, $9,
			$10, $11,
			$12, $13,
			$14, $15::jsonb, $16, $17, $18
		)
		ON CONFLICT (usage_log_id) DO NOTHING`,
		row.UsageLogID, row.UserID, row.APIKeyID, row.AccountID,
		row.RequestID, row.SessionID, row.Model, row.StopReason, row.RefusalCategory,
		row.RequestInputBytes, row.RequestTruncated,
		row.ResponseBytes, row.ResponseTruncated,
		row.KeyID, string(aadJSON), row.Ciphertext, row.CreatedAt, row.ExpiresAt,
	)
	if err != nil {
		return fmt.Errorf("insert usage refusal audit: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit refusal audit insert tx: %w", err)
	}
	return nil
}

func (r *usageRefusalAuditRepository) FindActiveRefusalAuditLogIDs(ctx context.Context, usageLogIDs []int64) (map[int64]bool, error) {
	if len(usageLogIDs) == 0 {
		return nil, nil
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT usage_log_id
		FROM usage_refusal_audits
		WHERE usage_log_id = ANY($1) AND expires_at > NOW() AND `+refusalAuditUserAlive, pq.Array(usageLogIDs))
	if err != nil {
		return nil, fmt.Errorf("find active usage refusal audits: %w", err)
	}
	defer func() { _ = rows.Close() }()
	found := make(map[int64]bool)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		found[id] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return found, nil
}

func (r *usageRefusalAuditRepository) LoadActiveRefusalAudit(ctx context.Context, usageLogID int64) (*service.UsageRefusalAuditRecord, error) {
	var row service.UsageRefusalAuditRecord
	var aadJSON []byte
	err := r.db.QueryRowContext(ctx, `
		SELECT
			usage_log_id, user_id, api_key_id, account_id,
			request_id, session_id, model, stop_reason, refusal_category,
			request_input_bytes, request_truncated,
			response_bytes, response_truncated,
			key_id, aad, ciphertext, created_at, expires_at
		FROM usage_refusal_audits
		WHERE usage_log_id = $1 AND expires_at > NOW() AND `+refusalAuditUserAlive, usageLogID).Scan(
		&row.UsageLogID, &row.UserID, &row.APIKeyID, &row.AccountID,
		&row.RequestID, &row.SessionID, &row.Model, &row.StopReason, &row.RefusalCategory,
		&row.RequestInputBytes, &row.RequestTruncated,
		&row.ResponseBytes, &row.ResponseTruncated,
		&row.KeyID, &aadJSON, &row.Ciphertext, &row.CreatedAt, &row.ExpiresAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load usage refusal audit: %w", err)
	}
	if err := json.Unmarshal(aadJSON, &row.AAD); err != nil {
		return nil, fmt.Errorf("decode refusal audit aad: %w", err)
	}
	return &row, nil
}

func (r *usageRefusalAuditRepository) PurgeExpiredRefusalAudits(ctx context.Context, db service.SQLExecer, limit int) (int64, error) {
	result, err := db.ExecContext(ctx, `
		DELETE FROM usage_refusal_audits
		WHERE id IN (
			SELECT id FROM usage_refusal_audits
			WHERE `+refusalAuditPurgeWhere+`
			ORDER BY id LIMIT $1
			FOR UPDATE SKIP LOCKED
		)
		AND `+refusalAuditPurgeWhere, limit)
	if err != nil {
		return 0, fmt.Errorf("purge expired usage refusal audits: %w", err)
	}
	return result.RowsAffected()
}

// deleteUserRefusalAudits removes all refusal audit rows belonging to a
// deleted user. It runs inside the user soft-delete transaction.
func deleteUserRefusalAudits(ctx context.Context, db sqlExecutor, userID int64) error {
	if _, err := db.ExecContext(ctx, `DELETE FROM usage_refusal_audits WHERE user_id = $1`, userID); err != nil {
		return fmt.Errorf("delete user refusal audits: %w", err)
	}
	return nil
}
