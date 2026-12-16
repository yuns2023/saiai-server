//go:build unit

package service

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

// With sqlmock the driver connection's Close is an expectation: a discarded
// lock connection closes it at once; a pooled one only on db.Close.

func newLockMock(t *testing.T) (sqlmock.Sqlmock, *sql.DB) {
	t.Helper()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	return mock, db
}

func TestDBAdvisoryLockCleanUnlockPoolsConnection(t *testing.T) {
	mock, db := newLockMock(t)
	mock.ExpectQuery("SELECT pg_try_advisory_lock").WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"l"}).AddRow(true))
	mock.ExpectQuery("SELECT pg_advisory_unlock").WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"u"}).AddRow(true))
	mock.ExpectClose()

	release, ok := tryAcquireDBAdvisoryLock(context.Background(), db, "test", 7)
	require.True(t, ok)
	release()
	require.Error(t, mock.ExpectationsWereMet(), "a cleanly unlocked connection stays open in the pool")
	require.NoError(t, db.Close())
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDBAdvisoryLockNotAcquiredPoolsConnection(t *testing.T) {
	mock, db := newLockMock(t)
	mock.ExpectQuery("SELECT pg_try_advisory_lock").WillReturnRows(sqlmock.NewRows([]string{"l"}).AddRow(false))
	mock.ExpectClose()

	_, ok := tryAcquireDBAdvisoryLock(context.Background(), db, "test", 7)
	require.False(t, ok)
	require.Error(t, mock.ExpectationsWereMet(), "a connection that got no lock stays open in the pool")
	require.NoError(t, db.Close())
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDBAdvisoryLockDiscardsConnectionWhenLockStateUnknown(t *testing.T) {
	cases := map[string]func(sqlmock.Sqlmock){
		"lock query error": func(m sqlmock.Sqlmock) {
			m.ExpectQuery("SELECT pg_try_advisory_lock").WillReturnError(errors.New("canceling statement"))
		},
		"unlock query error": func(m sqlmock.Sqlmock) {
			m.ExpectQuery("SELECT pg_try_advisory_lock").WillReturnRows(sqlmock.NewRows([]string{"l"}).AddRow(true))
			m.ExpectQuery("SELECT pg_advisory_unlock").WillReturnError(errors.New("timeout"))
		},
		"unlock returned false": func(m sqlmock.Sqlmock) {
			m.ExpectQuery("SELECT pg_try_advisory_lock").WillReturnRows(sqlmock.NewRows([]string{"l"}).AddRow(true))
			m.ExpectQuery("SELECT pg_advisory_unlock").WillReturnRows(sqlmock.NewRows([]string{"u"}).AddRow(false))
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			mock, db := newLockMock(t)
			defer func() { _ = db.Close() }()
			setup(mock)
			mock.ExpectClose()
			if release, ok := tryAcquireDBAdvisoryLock(context.Background(), db, "test", 7); ok {
				release()
			}
			require.NoError(t, mock.ExpectationsWereMet(), "the physical connection must be closed, not pooled")
		})
	}
}

func TestModerationEvidenceCleanupDiscardsConnectionOnUnlockError(t *testing.T) {
	mock, db := newLockMock(t)
	defer func() { _ = db.Close() }()
	mock.ExpectQuery("SELECT pg_try_advisory_lock").WillReturnRows(sqlmock.NewRows([]string{"locked"}).AddRow(true))
	mock.ExpectExec("DELETE evidence").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("DELETE access").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery("SELECT pg_advisory_unlock").WillReturnError(errors.New("connection reset"))
	mock.ExpectClose()
	NewModerationEvidenceCleanupService(db, &connCheckingEvidenceRepo{}, time.Hour).runOnce()
	require.NoError(t, mock.ExpectationsWereMet(), "the physical connection must be closed, not pooled")
}
