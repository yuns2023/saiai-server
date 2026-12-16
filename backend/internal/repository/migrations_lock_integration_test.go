//go:build integration

package repository

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/require"
)

var migrationLockDatabaseSequence uint64

// openMigrationLockDatabase creates an isolated database (advisory locks are
// scoped per database, so this cannot interfere with other tests) and returns
// its DSN plus an observer pool used only to read pg_locks.
func openMigrationLockDatabase(t *testing.T) (string, *sql.DB) {
	t.Helper()
	sequence := atomic.AddUint64(&migrationLockDatabaseSequence, 1)
	name := fmt.Sprintf("migration_lock_%d_%d", time.Now().UnixNano(), sequence)
	_, err := integrationDB.ExecContext(context.Background(), `CREATE DATABASE "`+name+`"`)
	require.NoError(t, err)

	parsed, err := url.Parse(integrationPostgresDSN)
	require.NoError(t, err)
	parsed.Path = "/" + name
	dsn := parsed.String()

	observer, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	require.NoError(t, pingWithTimeout(context.Background(), observer, 10*time.Second))
	t.Cleanup(func() {
		_ = observer.Close()
		_, _ = integrationDB.ExecContext(context.Background(), `
			SELECT pg_terminate_backend(pid)
			FROM pg_stat_activity
			WHERE datname = $1 AND pid <> pg_backend_pid()
		`, name)
		_, _ = integrationDB.ExecContext(context.Background(), `DROP DATABASE IF EXISTS "`+name+`"`)
	})
	return dsn, observer
}

// openRecyclingPool opens a pool that recycles connections as aggressively as
// possible: no idle connections are kept and every connection expires almost
// immediately. Before the fix this released the session advisory lock right
// after pg_try_advisory_lock returned.
func openRecyclingPool(t *testing.T, dsn string) *sql.DB {
	t.Helper()
	db, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	db.SetMaxIdleConns(0)
	db.SetConnMaxLifetime(10 * time.Millisecond)
	db.SetConnMaxIdleTime(time.Millisecond)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// migrationLockHolders returns the backend pids holding the migrations
// advisory lock in the current database.
func migrationLockHolders(t *testing.T, observer *sql.DB) []int {
	t.Helper()
	rows, err := observer.QueryContext(context.Background(), `
		SELECT pid
		FROM pg_locks
		WHERE locktype = 'advisory'
		  AND granted
		  AND database = (SELECT oid FROM pg_database WHERE datname = current_database())
		  AND classid = (($1::bigint >> 32) & 4294967295)::oid
		  AND objid = ($1::bigint & 4294967295)::oid
		  AND objsubid = 1
	`, migrationsAdvisoryLockID)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var pids []int
	for rows.Next() {
		var pid int
		require.NoError(t, rows.Scan(&pid))
		pids = append(pids, pid)
	}
	require.NoError(t, rows.Err())
	return pids
}

func requireNoAdvisoryLocks(t *testing.T, observer *sql.DB) {
	t.Helper()
	var n int
	require.NoError(t, observer.QueryRowContext(context.Background(), `
		SELECT count(*)
		FROM pg_locks
		WHERE locktype = 'advisory'
		  AND database = (SELECT oid FROM pg_database WHERE datname = current_database())
	`).Scan(&n))
	require.Zero(t, n, "no advisory lock may be left behind")
}

const slowMigrationSQL = `
CREATE TABLE lock_events (
	event TEXT NOT NULL,
	pid INT NOT NULL,
	at TIMESTAMPTZ NOT NULL
);
INSERT INTO lock_events VALUES ('a_start', pg_backend_pid(), clock_timestamp());
SELECT pg_sleep(2);
INSERT INTO lock_events VALUES ('a_end', pg_backend_pid(), clock_timestamp());
`

// TestMigrationLock_HeldForWholeRunOnRecyclingPool runs two runners
// concurrently on pools that recycle connections aggressively. The lock must
// stay held by the migrating session for the whole run, the second runner must
// wait for the first, and nothing may be left in pg_locks afterwards.
func TestMigrationLock_HeldForWholeRunOnRecyclingPool(t *testing.T) {
	dsn, observer := openMigrationLockDatabase(t)
	dbA := openRecyclingPool(t, dsn)
	dbB := openRecyclingPool(t, dsn)

	fsA := fstest.MapFS{"001_slow.sql": &fstest.MapFile{Data: []byte(slowMigrationSQL)}}
	fsB := fstest.MapFS{
		"001_slow.sql": &fstest.MapFile{Data: []byte(slowMigrationSQL)},
		"002_b.sql": &fstest.MapFile{Data: []byte(
			`INSERT INTO lock_events VALUES ('b', pg_backend_pid(), clock_timestamp());`,
		)},
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	doneA := make(chan error, 1)
	go func() { doneA <- applyMigrationsFS(ctx, dbA, fsA) }()

	// Wait until runner A holds the lock before starting B.
	var holder int
	require.Eventually(t, func() bool {
		pids := migrationLockHolders(t, observer)
		if len(pids) == 1 {
			holder = pids[0]
			return true
		}
		return false
	}, 10*time.Second, 20*time.Millisecond)

	doneB := make(chan error, 1)
	go func() { doneB <- applyMigrationsFS(ctx, dbB, fsB) }()

	// Until A's transaction is visible as committed, the same session must
	// hold the lock and nothing of B may be visible. The verdict comes from
	// what the database shows (commit visibility, lock holders), not from the
	// order in which the runner goroutines report back. lock_events is
	// created inside A's transaction, so it exists only after A's commit.
	aCommitted := func() bool {
		var exists bool
		require.NoError(t, observer.QueryRowContext(ctx,
			`SELECT EXISTS (SELECT 1 FROM pg_tables WHERE tablename = 'lock_events')`).Scan(&exists))
		return exists
	}
	samples := 0
	for !aCommitted() {
		pids := migrationLockHolders(t, observer)
		if len(pids) != 1 || pids[0] != holder {
			// A may have committed and unlocked between the two reads.
			require.True(t, aCommitted(), "lock holders %v while A (pid %d) had not committed", pids, holder)
			break
		}
		var bApplied int
		require.NoError(t, observer.QueryRowContext(ctx,
			`SELECT count(*) FROM schema_migrations WHERE filename = '002_b.sql'`).Scan(&bApplied))
		require.Zero(t, bApplied, "B applied a migration before A committed")
		samples++
		require.NoError(t, ctx.Err(), "A did not commit in time")
		time.Sleep(100 * time.Millisecond)
	}
	require.GreaterOrEqual(t, samples, 5, "expected several samples during A's 2 s migration")

	for _, done := range []chan error{doneA, doneB} {
		select {
		case err := <-done:
			require.NoError(t, err)
		case <-ctx.Done():
			t.Fatal("runner did not finish")
		}
	}

	// A's migration ran on the lock-holding session; B ran strictly after A.
	var aPid int
	var aEnd, bAt time.Time
	require.NoError(t, observer.QueryRowContext(ctx,
		`SELECT pid, at FROM lock_events WHERE event = 'a_end'`).Scan(&aPid, &aEnd))
	require.NoError(t, observer.QueryRowContext(ctx,
		`SELECT at FROM lock_events WHERE event = 'b'`).Scan(&bAt))
	require.Equal(t, holder, aPid, "migrations run on the connection that holds the lock")
	require.True(t, bAt.After(aEnd), "B's migration must run after A's last statement (a_end=%s b=%s)", aEnd, bAt)

	var applied int
	require.NoError(t, observer.QueryRowContext(ctx, `SELECT count(*) FROM schema_migrations`).Scan(&applied))
	require.Equal(t, 2, applied)

	requireNoAdvisoryLocks(t, observer)
}

// TestMigrationLock_ReleasedAfterFailedMigration checks that a migration error
// leaves no lock behind and the pool is not handed a lock-holding connection.
func TestMigrationLock_ReleasedAfterFailedMigration(t *testing.T) {
	dsn, observer := openMigrationLockDatabase(t)
	db, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	fsys := fstest.MapFS{"001_broken.sql": &fstest.MapFile{Data: []byte(`SELECT * FROM no_such_table;`)}}
	err = applyMigrationsFS(context.Background(), db, fsys)
	require.Error(t, err)
	require.Contains(t, err.Error(), "apply migration 001_broken.sql")

	requireNoAdvisoryLocks(t, observer)

	// Every connection still in the pool must be lock-free: the next runner
	// gets the lock immediately.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	require.NoError(t, applyMigrationsFS(ctx, db, fstest.MapFS{}))
	requireNoAdvisoryLocks(t, observer)
}

// TestMigrationLock_CancelWhileWaitingLeavesNoLock: a runner whose ctx expires
// while another session holds the lock returns an error and leaves nothing.
func TestMigrationLock_CancelWhileWaitingLeavesNoLock(t *testing.T) {
	dsn, observer := openMigrationLockDatabase(t)

	holderDB, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = holderDB.Close() })
	holderConn, err := holderDB.Conn(context.Background())
	require.NoError(t, err)
	t.Cleanup(func() { _ = holderConn.Close() })

	var locked bool
	require.NoError(t, holderConn.QueryRowContext(context.Background(),
		"SELECT pg_try_advisory_lock($1)", migrationsAdvisoryLockID).Scan(&locked))
	require.True(t, locked)
	var holderPid int
	require.NoError(t, holderConn.QueryRowContext(context.Background(), "SELECT pg_backend_pid()").Scan(&holderPid))

	waiter := openRecyclingPool(t, dsn)
	ctx, cancel := context.WithTimeout(context.Background(), 3*migrationsLockRetryInterval)
	defer cancel()
	start := time.Now()
	err = applyMigrationsFS(ctx, waiter, fstest.MapFS{})
	require.Error(t, err)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Contains(t, err.Error(), "acquire migrations lock")
	require.GreaterOrEqual(t, time.Since(start), 2*migrationsLockRetryInterval)

	require.Equal(t, []int{holderPid}, migrationLockHolders(t, observer), "only the original holder may hold the lock")

	var unlocked bool
	require.NoError(t, holderConn.QueryRowContext(context.Background(),
		"SELECT pg_advisory_unlock($1)", migrationsAdvisoryLockID).Scan(&unlocked))
	require.True(t, unlocked)
	requireNoAdvisoryLocks(t, observer)
}

// TestMigrationLock_DiscardConnEndsSessionAndReleasesLock checks the fallback
// on its own: discarding the migration connection ends the backend session,
// so the server drops the session lock even without an explicit unlock, and
// the pool hands out a new session afterwards. A plain Close is the control:
// it returns the same session, still holding the lock, to the pool.
func TestMigrationLock_DiscardConnEndsSessionAndReleasesLock(t *testing.T) {
	dsn, observer := openMigrationLockDatabase(t)
	db, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()

	lockAndPid := func(conn *sql.Conn) int {
		var locked bool
		require.NoError(t, conn.QueryRowContext(ctx, "SELECT pg_try_advisory_lock($1)", migrationsAdvisoryLockID).Scan(&locked))
		require.True(t, locked)
		var pid int
		require.NoError(t, conn.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&pid))
		require.Equal(t, []int{pid}, migrationLockHolders(t, observer))
		return pid
	}
	sessionAlive := func(pid int) bool {
		var n int
		require.NoError(t, observer.QueryRowContext(ctx,
			`SELECT count(*) FROM pg_stat_activity WHERE pid = $1`, pid).Scan(&n))
		return n > 0
	}

	// Control: Close returns the session (and its lock) to the pool.
	conn, err := db.Conn(ctx)
	require.NoError(t, err)
	controlPid := lockAndPid(conn)
	require.NoError(t, conn.Close())
	conn, err = db.Conn(ctx)
	require.NoError(t, err)
	var reusedPid int
	require.NoError(t, conn.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&reusedPid))
	require.Equal(t, controlPid, reusedPid, "control: Close must hand back the same session")
	require.Equal(t, []int{controlPid}, migrationLockHolders(t, observer), "control: lock survives Close")

	// Discard without unlocking: the session must end and the lock vanish.
	pid := controlPid
	discardMigrationConn(conn)
	require.Eventually(t, func() bool { return !sessionAlive(pid) }, 10*time.Second, 20*time.Millisecond,
		"discarded session %d must exit", pid)
	require.Empty(t, migrationLockHolders(t, observer))
	requireNoAdvisoryLocks(t, observer)

	conn, err = db.Conn(ctx)
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	var newPid int
	require.NoError(t, conn.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&newPid))
	require.NotEqual(t, pid, newPid, "pool must open a new session after discard")
}
