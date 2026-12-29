//go:build unit

package repository

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestUsageRefusalAuditRepository(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := NewUsageRefusalAuditRepository(db)

	now := time.Now().UTC().Truncate(time.Second)
	exp := now.Add(14 * 24 * time.Hour)
	aad := service.UsageRefusalAuditAAD{UsageLogID: 10, UserID: 2, APIKeyID: 3, AccountID: 4, StopReason: "refusal"}

	mock.ExpectBegin()
	mock.ExpectQuery("SELECT deleted_at IS NOT NULL FROM users WHERE id = \\$1 FOR NO KEY UPDATE").
		WithArgs(int64(2)).
		WillReturnRows(sqlmock.NewRows([]string{"deleted"}).AddRow(false))
	mock.ExpectExec("INSERT INTO usage_refusal_audits").
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	err = repo.InsertRefusalAudit(context.Background(), &service.UsageRefusalAuditRecord{
		UsageLogID: 10, UserID: 2, APIKeyID: 3, AccountID: 4,
		StopReason: "refusal", RefusalCategory: "cyber",
		KeyID: "abc", AAD: aad, Ciphertext: "ct",
		CreatedAt: now, ExpiresAt: exp,
	})
	require.NoError(t, err)

	// Deleted user must skip INSERT and roll back cleanly.
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT deleted_at IS NOT NULL FROM users WHERE id = \\$1 FOR NO KEY UPDATE").
		WithArgs(int64(9)).
		WillReturnRows(sqlmock.NewRows([]string{"deleted"}).AddRow(true))
	mock.ExpectRollback()
	err = repo.InsertRefusalAudit(context.Background(), &service.UsageRefusalAuditRecord{
		UsageLogID: 12, UserID: 9, APIKeyID: 3, AccountID: 4,
		StopReason: "refusal", KeyID: "abc", AAD: aad, Ciphertext: "ct",
		CreatedAt: now, ExpiresAt: exp,
	})
	require.NoError(t, err)

	mock.ExpectQuery("SELECT usage_log_id FROM usage_refusal_audits WHERE usage_log_id = ANY\\(\\$1\\) AND expires_at > NOW\\(\\) AND EXISTS \\(SELECT 1 FROM users u WHERE u\\.id = usage_refusal_audits\\.user_id AND u\\.deleted_at IS NULL\\)").
		WillReturnRows(sqlmock.NewRows([]string{"usage_log_id"}).AddRow(int64(10)))
	ids, err := repo.FindActiveRefusalAuditLogIDs(context.Background(), []int64{10, 11})
	require.NoError(t, err)
	require.True(t, ids[10])
	require.False(t, ids[11])

	mock.ExpectQuery("FROM usage_refusal_audits WHERE usage_log_id = \\$1 AND expires_at > NOW\\(\\) AND EXISTS \\(SELECT 1 FROM users u WHERE u\\.id = usage_refusal_audits\\.user_id AND u\\.deleted_at IS NULL\\)").
		WithArgs(int64(10)).
		WillReturnRows(sqlmock.NewRows([]string{
			"usage_log_id", "user_id", "api_key_id", "account_id",
			"request_id", "session_id", "model", "stop_reason", "refusal_category",
			"request_input_bytes", "request_truncated", "response_bytes", "response_truncated",
			"key_id", "aad", "ciphertext", "created_at", "expires_at",
		}).AddRow(
			int64(10), int64(2), int64(3), int64(4),
			"req_1", "sess_1", "claude-sonnet-4-6", "refusal", "cyber",
			12, false, 8, false,
			"abc", `{"usage_log_id":10,"user_id":2,"api_key_id":3,"account_id":4,"stop_reason":"refusal"}`, "ct", now, exp,
		))
	rec, err := repo.LoadActiveRefusalAudit(context.Background(), 10)
	require.NoError(t, err)
	require.NotNil(t, rec)
	require.Equal(t, int64(10), rec.AAD.UsageLogID)

	mock.ExpectExec("DELETE FROM usage_refusal_audits .*\\(expires_at <= NOW\\(\\) OR NOT EXISTS").
		WithArgs(500).
		WillReturnResult(sqlmock.NewResult(0, 3))
	deleted, err := repo.PurgeExpiredRefusalAudits(context.Background(), db, 500)
	require.NoError(t, err)
	require.Equal(t, int64(3), deleted)

	mock.ExpectExec("DELETE FROM usage_refusal_audits WHERE user_id = \\$1").
		WithArgs(int64(9)).
		WillReturnResult(sqlmock.NewResult(0, 2))
	require.NoError(t, deleteUserRefusalAudits(context.Background(), db, 9))

	require.NoError(t, mock.ExpectationsWereMet())
}
