//go:build unit

package repository

import (
	"context"
	"testing"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestGroupRepositoryCreateGrokHoldsForShareLockInSameTx(t *testing.T) {
	t.Run("enabled setting holds FOR SHARE lock across group insert and commits", func(t *testing.T) {
		db, mock := newSQLMock(t)
		entClient := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
		repo := newGroupRepositoryWithSQL(entClient, db)

		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1 FOR SHARE`).
			WithArgs(service.SettingKeyGrokPlatformEnabled).
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow("true"))
		mock.ExpectQuery(`INSERT INTO "groups"`).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(42)))
		mock.ExpectCommit()
		mock.ExpectExec(`INSERT INTO scheduler_outbox`).
			WillReturnResult(sqlmock.NewResult(1, 1))

		g := &service.Group{
			Name:     "grok-pool",
			Platform: service.PlatformGrok,
			Status:   service.StatusActive,
		}
		err := repo.Create(context.Background(), g)
		require.NoError(t, err)
		require.Equal(t, int64(42), g.ID)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("disabled setting rolls back tx without inserting", func(t *testing.T) {
		db, mock := newSQLMock(t)
		entClient := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
		repo := newGroupRepositoryWithSQL(entClient, db)

		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1 FOR SHARE`).
			WithArgs(service.SettingKeyGrokPlatformEnabled).
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow("false"))
		mock.ExpectRollback()

		g := &service.Group{
			Name:     "grok-blocked",
			Platform: service.PlatformGrok,
			Status:   service.StatusActive,
		}
		err := repo.Create(context.Background(), g)
		require.ErrorIs(t, err, service.ErrPlatformUnsupported)
		require.Zero(t, g.ID)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
