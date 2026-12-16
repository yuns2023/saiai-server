//go:build integration

package payout_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/payout"
)

// onePayerPool is a pool of at most one connection: the next query after a
// lock connection ends runs on the same session if (and only if) that
// connection went back to the pool.
func onePayerPool(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("postgres", testDSN)
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func poolPID(t *testing.T, db *sql.DB) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var pid int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&pid))
	return pid
}

// The lock is taken, then the backend pid query fails: the lock connection
// must not go back to the pool (it would keep the payer singleton held by
// an idle pooled session, and every later payer would fail as "held").
func TestSingletonPIDFailureDiscardsLockConnection(t *testing.T) {
	db := onePayerPool(t)
	pid := poolPID(t, db)
	store := payout.NewStore(db)
	// A server-side statement error leaves the session alive (unlike a
	// cancelled context or a broken socket, which lib/pq already marks bad).
	injected := errors.New("injected: backend pid query failed")
	payout.SetSingletonLockHook(store, func() error { return injected })
	_, err := store.AcquireSingleton(context.Background(), time.Hour)
	require.ErrorIs(t, err, injected)

	require.NotEqual(t, pid, poolPID(t, db), "the lock connection must be discarded, not pooled")
	other := payout.NewStore(testDB)
	var sg *payout.Singleton
	require.Eventually(t, func() bool {
		var err error
		sg, err = other.AcquireSingleton(context.Background(), time.Hour)
		return err == nil
	}, 10*time.Second, 20*time.Millisecond, "the payer singleton must be free once the session ends")
	sg.Release()
}

func TestSingletonReleaseReturnsCleanConnection(t *testing.T) {
	db := onePayerPool(t)
	pid := poolPID(t, db)
	sg, err := payout.NewStore(db).AcquireSingleton(context.Background(), time.Hour)
	require.NoError(t, err)
	require.Equal(t, pid, sg.PID())
	sg.Release()

	require.Equal(t, pid, poolPID(t, db), "a cleanly unlocked connection goes back to the pool")
	again, err := payout.NewStore(testDB).AcquireSingleton(context.Background(), time.Hour)
	require.NoError(t, err)
	again.Release()
}

func TestTryLockNetworkReleaseReturnsCleanConnection(t *testing.T) {
	db := onePayerPool(t)
	pid := poolPID(t, db)
	store := payout.NewStore(db)
	release, ok, err := store.TryLockNetwork(context.Background(), payout.NetworkSolana)
	require.NoError(t, err)
	require.True(t, ok)

	// Held: another process cannot take it, and its connection (which got
	// no lock) goes back to its pool.
	otherDB := onePayerPool(t)
	otherPID := poolPID(t, otherDB)
	_, ok, err = payout.NewStore(otherDB).TryLockNetwork(context.Background(), payout.NetworkSolana)
	require.NoError(t, err)
	require.False(t, ok)
	require.Equal(t, otherPID, poolPID(t, otherDB))

	release()
	require.Equal(t, pid, poolPID(t, db), "a cleanly unlocked connection goes back to the pool")
	again, ok, err := payout.NewStore(otherDB).TryLockNetwork(context.Background(), payout.NetworkSolana)
	require.NoError(t, err)
	require.True(t, ok)
	again()
}
