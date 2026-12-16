//go:build integration

package pgsessionlock_test

import (
	"bytes"
	"context"
	"database/sql"
	"log"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	_ "github.com/lib/pq"
	"github.com/stretchr/testify/require"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pgsessionlock"
)

var testDSN string

func TestMain(m *testing.M) {
	ctx := context.Background()
	if err := exec.CommandContext(ctx, "docker", "info").Run(); err != nil {
		if os.Getenv("CI") != "" {
			log.Printf("docker is not available (CI=true); failing integration tests")
			os.Exit(1)
		}
		log.Printf("docker is not available; skipping pgsessionlock integration tests")
		os.Exit(0)
	}
	pg, err := tcpostgres.Run(ctx, "postgres:18.1-alpine3.23",
		tcpostgres.WithDatabase("pgsessionlock_test"), tcpostgres.WithUsername("postgres"), tcpostgres.WithPassword("postgres"),
		tcpostgres.BasicWaitStrategies())
	if err != nil {
		log.Printf("postgres container: %v", err)
		os.Exit(1)
	}
	testDSN, err = pg.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		log.Printf("dsn: %v", err)
		_ = pg.Terminate(ctx)
		os.Exit(1)
	}
	code := m.Run()
	_ = pg.Terminate(ctx)
	os.Exit(code)
}

const (
	tryLockSQL = `SELECT pg_try_advisory_lock($1)`
	unlockSQL  = `SELECT pg_advisory_unlock($1)`
	// failAtRuntime is a division by zero the planner cannot fold early
	// (random() is volatile), so it fails only when evaluated.
	failAtRuntime = `(1 / floor(random())::int) = 1`
)

// onePool is a pool of at most one connection: the next query after a
// dedicated connection ends runs on the same session if (and only if) that
// connection went back to the pool.
func onePool(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("postgres", testDSN)
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func backendPID(t *testing.T, db *sql.DB) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var pid int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&pid))
	return pid
}

func dedicatedConn(t *testing.T, db *sql.DB) *sql.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := db.Conn(ctx)
	require.NoError(t, err)
	return conn
}

// takeAndRelease reports whether another session can take key right now
// (and gives it back).
func takeAndRelease(t *testing.T, observer *sql.DB, key int64) bool {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := observer.Conn(ctx)
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	var got bool
	require.NoError(t, conn.QueryRowContext(ctx, tryLockSQL, key).Scan(&got))
	if got {
		var unlocked bool
		require.NoError(t, conn.QueryRowContext(ctx, unlockSQL, key).Scan(&unlocked))
		require.True(t, unlocked)
	}
	return got
}

// requireFreed waits for the server to end the discarded session and drop
// its lock (session teardown is asynchronous to the client close).
func requireFreed(t *testing.T, key int64) {
	t.Helper()
	observer := onePool(t)
	require.Eventually(t, func() bool { return takeAndRelease(t, observer, key) }, 10*time.Second, 20*time.Millisecond,
		"another session must be able to take the lock once the connection is discarded")
}

// captureWarns records slog output for the test.
type captureWarns struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (c *captureWarns) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.Write(p)
}

func (c *captureWarns) lines() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []string
	for _, l := range strings.Split(strings.TrimSpace(c.buf.String()), "\n") {
		if strings.Contains(l, "pg_session_lock_conn_discarded") {
			out = append(out, l)
		}
	}
	return out
}

func captureSlog(t *testing.T) *captureWarns {
	t.Helper()
	c := &captureWarns{}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(c, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return c
}

func TestCleanUnlockReturnsConnectionToPool(t *testing.T) {
	const key int64 = 9_100_001
	logs := captureSlog(t)
	db := onePool(t)
	pid := backendPID(t, db)

	conn := dedicatedConn(t, db)
	locked, err := pgsessionlock.TryLock(context.Background(), conn, "clean", tryLockSQL, key)
	require.NoError(t, err)
	require.True(t, locked)
	pgsessionlock.Unlock(conn, "clean", unlockSQL, key)

	require.Equal(t, pid, backendPID(t, db), "a cleanly unlocked connection goes back to the pool")
	require.True(t, takeAndRelease(t, onePool(t), key))
	require.Empty(t, logs.lines())
}

func TestTryLockNotAcquiredReturnsConnectionToPool(t *testing.T) {
	const key int64 = 9_100_002
	logs := captureSlog(t)
	holder := onePool(t)
	holderConn := dedicatedConn(t, holder)
	locked, err := pgsessionlock.TryLock(context.Background(), holderConn, "holder", tryLockSQL, key)
	require.NoError(t, err)
	require.True(t, locked)
	defer pgsessionlock.Unlock(holderConn, "holder", unlockSQL, key)

	db := onePool(t)
	pid := backendPID(t, db)
	conn := dedicatedConn(t, db)
	locked, err = pgsessionlock.TryLock(context.Background(), conn, "contended", tryLockSQL, key)
	require.NoError(t, err)
	require.False(t, locked)
	require.Equal(t, pid, backendPID(t, db), "a connection that never got the lock goes back to the pool")
	require.Empty(t, logs.lines())
}

// The server grants the lock, then the same statement fails: the client
// only sees an error while the session holds the lock (a session lock
// survives the failed statement).
func TestTryLockErrorAfterGrantDiscardsConnection(t *testing.T) {
	const key int64 = 9_100_003
	logs := captureSlog(t)
	db := onePool(t)
	pid := backendPID(t, db)

	conn := dedicatedConn(t, db)
	locked, err := pgsessionlock.TryLock(context.Background(), conn, "grant-then-fail",
		`SELECT CASE WHEN pg_try_advisory_lock($1) THEN `+failAtRuntime+` ELSE false END`, key)
	require.Error(t, err)
	require.False(t, locked)

	require.NotEqual(t, pid, backendPID(t, db), "the connection must not go back to the pool")
	requireFreed(t, key)
	lines := logs.lines()
	require.Len(t, lines, 1)
	require.Contains(t, lines[0], "lock=grant-then-fail")
	require.Contains(t, lines[0], "lock query failed")
}

func TestUnlockErrorDiscardsConnection(t *testing.T) {
	const key int64 = 9_100_005
	logs := captureSlog(t)
	db := onePool(t)
	pid := backendPID(t, db)

	conn := dedicatedConn(t, db)
	locked, err := pgsessionlock.TryLock(context.Background(), conn, "unlock-error", tryLockSQL, key)
	require.NoError(t, err)
	require.True(t, locked)
	// Fails before it unlocks: the session still holds the lock.
	pgsessionlock.Unlock(conn, "unlock-error", `SELECT CASE WHEN `+failAtRuntime+` THEN pg_advisory_unlock($1) ELSE false END`, key)

	require.NotEqual(t, pid, backendPID(t, db), "the connection must not go back to the pool")
	requireFreed(t, key)
	lines := logs.lines()
	require.Len(t, lines, 1)
	require.Contains(t, lines[0], "unlock query failed")
}

func TestUnlockReturnedFalseDiscardsConnection(t *testing.T) {
	const key int64 = 9_100_006
	logs := captureSlog(t)
	db := onePool(t)
	pid := backendPID(t, db)

	conn := dedicatedConn(t, db)
	locked, err := pgsessionlock.TryLock(context.Background(), conn, "unlock-false", tryLockSQL, key)
	require.NoError(t, err)
	require.True(t, locked)
	// Unlocks a key this session does not hold: false, and key stays held.
	pgsessionlock.Unlock(conn, "unlock-false", unlockSQL, key+1000)

	require.NotEqual(t, pid, backendPID(t, db), "the connection must not go back to the pool")
	requireFreed(t, key)
	lines := logs.lines()
	require.Len(t, lines, 1)
	require.Contains(t, lines[0], "unlock returned false")
}
