package service

import (
	"context"
	"database/sql"
	"hash/fnv"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pgsessionlock"
)

func hashAdvisoryLockID(key string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(key))
	return int64(h.Sum64())
}

// tryAcquireDBAdvisoryLock takes a session advisory lock on a dedicated
// connection. The connection goes back to the pool only when it is known to
// hold no lock; otherwise it is discarded (see pgsessionlock). name only
// labels the WARN logged when that happens.
func tryAcquireDBAdvisoryLock(ctx context.Context, db *sql.DB, name string, lockID int64) (func(), bool) {
	if db == nil {
		return nil, false
	}
	if ctx == nil {
		ctx = context.Background()
	}

	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, false
	}

	acquired, err := pgsessionlock.TryLock(ctx, conn, name, "SELECT pg_try_advisory_lock($1)", lockID)
	if err != nil || !acquired {
		return nil, false
	}

	release := func() {
		pgsessionlock.Unlock(conn, name, "SELECT pg_advisory_unlock($1)", lockID)
	}
	return release, true
}
