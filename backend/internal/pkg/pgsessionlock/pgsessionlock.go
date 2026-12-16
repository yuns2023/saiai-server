// Package pgsessionlock ends the dedicated connections that carry a
// PostgreSQL session-level advisory lock.
//
// A session advisory lock belongs to the server session, not to the Go
// value: (*sql.Conn).Close returns the session to the pool with every lock
// it still holds, and an idle pooled session can keep a lock for as long as
// the pool keeps it. The rule here: a dedicated connection goes back to the
// pool only when it is known to hold no lock — pg_try_advisory_lock returned
// false, or pg_advisory_unlock returned true. In every other case (lock query
// error, unlock error or timeout, unlock returned false, any failure after
// the lock was taken) the physical connection is discarded; ending the
// session releases its session locks on the server.
package pgsessionlock

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"log/slog"
	"time"
)

// UnlockTimeout bounds the unlock statement. A slow or failed unlock
// discards the connection, which releases the lock with the session.
const UnlockTimeout = 2 * time.Second

// TryLock runs query (a pg_try_advisory_lock call returning one boolean) on
// conn.
//
//   - true, nil: conn holds the lock; the caller keeps conn and ends it with
//     Unlock (or Discard).
//   - false, nil: the lock is taken elsewhere; conn holds no lock and has
//     been closed back to the pool.
//   - false, err: the lock state is unknown (the server may have granted it
//     after the client gave up), so conn has been discarded.
//
// In both false cases conn must not be used again.
func TryLock(ctx context.Context, conn *sql.Conn, lock, query string, args ...any) (bool, error) {
	var locked bool
	if err := conn.QueryRowContext(ctx, query, args...).Scan(&locked); err != nil {
		Discard(conn, lock, "lock query failed", err)
		return false, err
	}
	if !locked {
		_ = conn.Close()
		return false, nil
	}
	return true, nil
}

// Unlock runs query (a pg_advisory_unlock call returning one boolean) on
// conn with its own UnlockTimeout context, then ends conn: back to the pool
// only when the unlock returned true, otherwise discarded. conn must not be
// used again.
func Unlock(conn *sql.Conn, lock, query string, args ...any) {
	ctx, cancel := context.WithTimeout(context.Background(), UnlockTimeout)
	defer cancel()
	var unlocked bool
	if err := conn.QueryRowContext(ctx, query, args...).Scan(&unlocked); err != nil {
		Discard(conn, lock, "unlock query failed", err)
		return
	}
	if !unlocked {
		Discard(conn, lock, "unlock returned false", nil)
		return
	}
	_ = conn.Close()
}

// Discard discards the physical connection (see DiscardConn), then logs one
// WARN naming the lock and the reason. The connection is gone before the
// log call, so a slow or panicking log handler cannot keep a lock-holding
// session alive. conn must not be used again.
func Discard(conn *sql.Conn, lock, reason string, err error) {
	DiscardConn(conn)
	attrs := []any{"lock", lock, "reason", reason}
	if err != nil {
		attrs = append(attrs, "error", err.Error())
	}
	slog.Warn("pg_session_lock_conn_discarded", attrs...)
}

// DiscardConn makes database/sql close conn's physical connection instead
// of returning it to the pool: a Raw callback that returns
// driver.ErrBadConn marks the connection bad. Ending the session releases
// every session-level lock it holds. conn must not be used again.
func DiscardConn(conn *sql.Conn) {
	_ = conn.Raw(func(any) error { return driver.ErrBadConn })
	// Redundant safety call: after Raw the connection is already closed and
	// Close returns sql.ErrConnDone. Raw itself fails only when conn is
	// already done (closed or dropped as bad), so this does not rescue a
	// connection that Raw could not discard.
	_ = conn.Close()
}
