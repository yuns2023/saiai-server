package service

import (
	"context"
	"database/sql"
	"log/slog"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pgsessionlock"
)

const (
	refusalAuditCleanupLockID   int64 = 731_902_608_114
	refusalAuditCleanupLockName       = "usage_refusal_audit_cleanup"
	refusalAuditCleanupBatch          = 500
	refusalAuditCleanupMaxBatch       = 200
)

// UsageRefusalAuditCleanupService deletes expired usage_refusal_audits rows
// every hour using a PostgreSQL session advisory lock on a single connection.
type UsageRefusalAuditCleanupService struct {
	db       *sql.DB
	repo     UsageRefusalAuditRepository
	interval time.Duration
	stopCh   chan struct{}
	stopOnce sync.Once
	wg       sync.WaitGroup
}

func NewUsageRefusalAuditCleanupService(db *sql.DB, repo UsageRefusalAuditRepository, interval time.Duration) *UsageRefusalAuditCleanupService {
	return &UsageRefusalAuditCleanupService{
		db:       db,
		repo:     repo,
		interval: interval,
		stopCh:   make(chan struct{}),
	}
}

func (s *UsageRefusalAuditCleanupService) Start() {
	if s == nil || s.db == nil || s.repo == nil || s.interval <= 0 {
		return
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		ticker := time.NewTicker(s.interval)
		defer ticker.Stop()
		s.runOnce()
		for {
			select {
			case <-ticker.C:
				s.runOnce()
			case <-s.stopCh:
				return
			}
		}
	}()
}

func (s *UsageRefusalAuditCleanupService) Stop() {
	if s == nil {
		return
	}
	s.stopOnce.Do(func() { close(s.stopCh) })
	s.wg.Wait()
}

func (s *UsageRefusalAuditCleanupService) runOnce() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	conn, err := s.db.Conn(ctx)
	if err != nil {
		slog.Warn("usage_refusal_audit_cleanup_conn_failed", "error", err)
		return
	}
	locked, err := pgsessionlock.TryLock(ctx, conn, refusalAuditCleanupLockName, "SELECT pg_try_advisory_lock($1)", refusalAuditCleanupLockID)
	if err != nil || !locked {
		return
	}
	defer pgsessionlock.Unlock(conn, refusalAuditCleanupLockName, "SELECT pg_advisory_unlock($1)", refusalAuditCleanupLockID)

	deleted, err := s.purge(ctx, func() (int64, error) {
		return s.repo.PurgeExpiredRefusalAudits(ctx, conn, refusalAuditCleanupBatch)
	})
	if err != nil {
		slog.Warn("usage_refusal_audit_cleanup_failed", "error", err)
	}
	if deleted > 0 {
		slog.Info("usage_refusal_audit_cleanup", "deleted", deleted)
	}
}

func (s *UsageRefusalAuditCleanupService) purge(ctx context.Context, batch func() (int64, error)) (int64, error) {
	var total int64
	for i := 0; i < refusalAuditCleanupMaxBatch; i++ {
		deleted, err := batch()
		total += deleted
		if err != nil || deleted < refusalAuditCleanupBatch || ctx.Err() != nil {
			return total, err
		}
	}
	return total, nil
}
