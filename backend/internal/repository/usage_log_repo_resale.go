package repository

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// GetAPIKeyAuthoritativeUsage reads an API key's resale mode and limit fields
// authoritatively by primary key. Found=false means the key row is missing
// (soft-deleted or gone). It uses the shared executor (not r.db) so a
// transactional or alternative executor cannot nil-panic; the caller fails
// closed (503) on any error.
func (r *usageLogRepository) GetAPIKeyAuthoritativeUsage(ctx context.Context, apiKeyID int64) (*usagestats.APIKeyAuthoritativeUsage, error) {
	var (
		rate             sql.NullFloat64
		quota, quotaUsed float64
		r5h, r1d, r7d    float64
		status           string
		expires          sql.NullTime
	)
	err := scanSingleRow(ctx, r.sql,
		`SELECT resale_rate, quota, quota_used, rate_limit_5h, rate_limit_1d, rate_limit_7d, status, expires_at
			FROM api_keys WHERE id = $1 AND deleted_at IS NULL`,
		[]any{apiKeyID}, &rate, &quota, &quotaUsed, &r5h, &r1d, &r7d, &status, &expires)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return &usagestats.APIKeyAuthoritativeUsage{Found: false}, nil
		}
		return nil, err
	}
	out := &usagestats.APIKeyAuthoritativeUsage{
		Found: true, Quota: quota, QuotaUsed: quotaUsed,
		RateLimit5h: r5h, RateLimit1d: r1d, RateLimit7d: r7d, Status: status,
	}
	if rate.Valid {
		v := rate.Float64
		out.ResaleRate = &v
	}
	if expires.Valid {
		t := expires.Time
		out.ExpiresAt = &t
	}
	return out, nil
}

// resaleSummaryColumns are the buyer-facing aggregates every resale summary
// query selects: request count, token sums, the sum of buyer_cost, and a flag
// that any counted row had a null buyer_cost (its amount is unknown).
const resaleSummaryColumns = `
	COUNT(*),
	COALESCE(SUM(input_tokens), 0),
	COALESCE(SUM(output_tokens), 0),
	COALESCE(SUM(cache_creation_tokens), 0),
	COALESCE(SUM(cache_read_tokens), 0),
	COALESCE(SUM(buyer_cost), 0),
	COUNT(*) FILTER (WHERE buyer_cost IS NULL) > 0`

func (r *usageLogRepository) resaleSummary(ctx context.Context, query string, args []any) (usagestats.ResaleBuyerSummary, error) {
	var s usagestats.ResaleBuyerSummary
	if err := scanSingleRow(ctx, r.sql, query, args,
		&s.Requests,
		&s.InputTokens,
		&s.OutputTokens,
		&s.CacheCreationTokens,
		&s.CacheReadTokens,
		&s.ActualCost,
		&s.Partial,
	); err != nil {
		return s, err
	}
	s.TotalTokens = s.InputTokens + s.OutputTokens + s.CacheCreationTokens + s.CacheReadTokens
	return s, nil
}

// GetAPIKeyResaleUsage returns a resale key's buyer-facing today / total /
// range summaries and per-model stats, all over rows with a non-null
// resale_rate and summing buyer_cost. No owner cost ever appears.
func (r *usageLogRepository) GetAPIKeyResaleUsage(ctx context.Context, apiKeyID int64, startTime, endTime time.Time) (*usagestats.ResaleBuyerUsage, error) {
	out := &usagestats.ResaleBuyerUsage{}
	base := "FROM usage_logs WHERE api_key_id = $1 AND resale_rate IS NOT NULL"

	total, err := r.resaleSummary(ctx, "SELECT "+resaleSummaryColumns+" "+base, []any{apiKeyID})
	if err != nil {
		return nil, err
	}
	out.Total = total

	today, err := r.resaleSummary(ctx, "SELECT "+resaleSummaryColumns+" "+base+" AND created_at >= $2", []any{apiKeyID, timezone.Today()})
	if err != nil {
		return nil, err
	}
	out.Today = today

	rng, err := r.resaleSummary(ctx, "SELECT "+resaleSummaryColumns+" "+base+" AND created_at >= $2 AND created_at < $3", []any{apiKeyID, startTime, endTime})
	if err != nil {
		return nil, err
	}
	out.Range = rng

	rows, err := r.sql.QueryContext(ctx,
		"SELECT model, "+resaleSummaryColumns+" "+base+
			" AND created_at >= $2 AND created_at < $3 GROUP BY model ORDER BY SUM(buyer_cost) DESC NULLS LAST, COUNT(*) DESC",
		apiKeyID, startTime, endTime)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var m usagestats.ResaleBuyerModelStat
		var partial bool
		if err := rows.Scan(
			&m.Model,
			&m.Requests,
			&m.InputTokens,
			&m.OutputTokens,
			&m.CacheCreationTokens,
			&m.CacheReadTokens,
			&m.ActualCost,
			&partial,
		); err != nil {
			return nil, err
		}
		m.TotalTokens = m.InputTokens + m.OutputTokens + m.CacheCreationTokens + m.CacheReadTokens
		out.ModelStats = append(out.ModelStats, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// ListAPIKeyResaleRecords returns one page of a resale key's buyer-visible rows
// (resale_rate IS NOT NULL) in the range, newest first, plus the total count.
// The buyer default view uses this dedicated query rather than the generic
// listing, so no shared filter half-applies a resale restriction.
func (r *usageLogRepository) ListAPIKeyResaleRecords(ctx context.Context, apiKeyID int64, startTime, endTime time.Time, limit, offset int) ([]service.UsageLog, int64, error) {
	if limit < 1 {
		limit = 1
	}
	if offset < 0 {
		offset = 0
	}
	var total int64
	if err := scanSingleRow(ctx, r.sql,
		"SELECT COUNT(*) FROM usage_logs WHERE api_key_id = $1 AND resale_rate IS NOT NULL AND created_at >= $2 AND created_at < $3",
		[]any{apiKeyID, startTime, endTime}, &total); err != nil {
		return nil, 0, err
	}
	rows, err := r.sql.QueryContext(ctx,
		"SELECT "+usageLogSelectColumns+
			" FROM usage_logs WHERE api_key_id = $1 AND resale_rate IS NOT NULL AND created_at >= $2 AND created_at < $3"+
			" ORDER BY id DESC LIMIT $4 OFFSET $5",
		apiKeyID, startTime, endTime, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()
	logs := make([]service.UsageLog, 0, limit)
	for rows.Next() {
		log, err := scanUsageLog(rows)
		if err != nil {
			return nil, 0, err
		}
		logs = append(logs, *log)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return logs, total, nil
}
