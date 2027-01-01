package repository

import (
	"context"
	"database/sql"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
)

// Status page availability read (service/status_availability_service.go):
// the public tier catalog (the same predicate and order as the supply read,
// status_supply_repo.go), the Messages outcomes per (group, device, UTC
// minute) of usage_logs and ops_error_logs, and the first-event latency
// percentiles per UTC hour and day, in one read-only REPEATABLE READ snapshot
// with a fixed number of statements. Nothing is locked or written.
//
// Device key: COALESCE(device_hash, 'k:' || api_key_id); rows with neither
// are not counted. Minutes, hours and days are computed from the epoch
// (UTC, independent of the session time zone).

type statusAvailabilityRepository struct {
	db *sql.DB
}

// NewStatusAvailabilityReader serves the availability section of the public
// status page.
func NewStatusAvailabilityReader(sqlDB *sql.DB) service.StatusAvailabilityReader {
	return &statusAvailabilityRepository{db: sqlDB}
}

// Final outcome classes of an ops_error_logs row (only the final status of
// the request; a Recovered row has a final status < 400 and matches none).
// Business-limited rows (the user's own limits, confirmed product refusals)
// are never counted. Only the explicit marker moves a 429 / 403 into
// failure (error_source = service.OpsErrorSourceGatewayDependency, written
// by the Ops logger when MarkOpsDependencyFailure fired); nothing derived
// from the response body (phase, type) is read.
//
//   - capacity: every other non-business final 429 (no free device slot,
//     seller / account queue full, the whole tier rate limited, upstream
//     rate limits relayed to the client);
//   - failure: any 5xx, and a marked 429 (failed slot store) or 403 (failed
//     billing read);
//   - other 4xx: not counted.
const (
	statusAvailabilityMarkerSQL   = `e.error_source = '` + service.OpsErrorSourceGatewayDependency + `'`
	statusAvailabilityCapacitySQL = `(e.status_code = 429 AND e.error_source IS DISTINCT FROM '` + service.OpsErrorSourceGatewayDependency + `')`
	statusAvailabilityFailureSQL  = `(e.status_code BETWEEN 500 AND 599
		OR (e.status_code IN (403, 429) AND ` + statusAvailabilityMarkerSQL + `))`
	// Per-platform primary model generation endpoints (excludes count_tokens,
	// control-plane endpoints such as loadCodeAssist/models, and /compact).
	// OpenAI /responses alias is left un-prefixed by NormalizeInboundEndpoint,
	// while /v1/responses/compact normalizes inbound_endpoint to /v1/responses
	// and preserves the suffix in upstream_endpoint.
	statusAvailabilityUsageEndpointSQL = `(
		(g.platform = 'anthropic' AND u.inbound_endpoint = '/v1/messages')
		OR (g.platform = 'openai' AND u.inbound_endpoint IN ('/v1/responses', '/responses') AND u.upstream_endpoint IS DISTINCT FROM '/v1/responses/compact')
		OR (g.platform = 'antigravity' AND u.inbound_endpoint = '/antigravity/v1internal:streamGenerateContent')
		OR (g.platform = 'grok' AND u.inbound_endpoint IN ('/grok/v1/responses', '/grok/v1/chat/completions', '/grok/v1/messages'))
	)`
	statusAvailabilityOpsEndpointSQL = `(
		(g.platform = 'anthropic' AND e.request_path = '/v1/messages')
		OR (g.platform = 'openai' AND e.request_path IN ('/v1/responses', '/openai/v1/responses', '/responses'))
		OR (g.platform = 'antigravity' AND e.request_path = '/antigravity/v1internal:streamGenerateContent')
		OR (g.platform = 'grok' AND e.request_path IN ('/grok/v1/responses', '/grok/v1/chat/completions', '/grok/v1/messages'))
	)`
	// Participant key and disclosure-counting predicate:
	// - anthropic & openai collect real client device hashes (device_hash);
	//   API-key fallbacks do not count toward the >=3 disclosure threshold.
	// - antigravity & grok protocols carry no persistent device UUID, so their
	//   disclosure key falls back to authenticated user_id ('u:<id>'), which
	//   still requires >=3 distinct buyer accounts and cannot be gamed by
	//   multiple conversations or API keys of one user.
	statusAvailabilityUsageDeviceSQL = `COALESCE(u.device_hash,
		CASE WHEN g.platform IN ('antigravity', 'grok') AND u.user_id IS NOT NULL THEN 'u:' || u.user_id::text
		ELSE 'k:' || u.api_key_id::text END)`
	statusAvailabilityUsageHashedSQL = `(u.device_hash IS NOT NULL OR (g.platform IN ('antigravity', 'grok') AND u.user_id IS NOT NULL))`
	statusAvailabilityOpsDeviceSQL   = `COALESCE(e.device_hash,
		CASE WHEN g.platform IN ('antigravity', 'grok') AND e.user_id IS NOT NULL THEN 'u:' || e.user_id::text
		ELSE 'k:' || e.api_key_id::text END)`
	statusAvailabilityOpsHashedSQL     = `(e.device_hash IS NOT NULL OR (g.platform IN ('antigravity', 'grok') AND e.user_id IS NOT NULL))`
	statusAvailabilityLatencyEntitySQL = `CASE WHEN g.platform IN ('antigravity', 'grok')
		THEN COALESCE(u.device_hash, CASE WHEN u.user_id IS NOT NULL THEN 'u:' || u.user_id::text END)
		ELSE u.device_hash END`
)

func (r *statusAvailabilityRepository) LoadStatusAvailability(ctx context.Context, q service.StatusAvailabilityQuery) (*service.StatusAvailabilityData, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	out := &service.StatusAvailabilityData{}
	rows, err := tx.QueryContext(ctx, `
		SELECT g.id, g.platform, g.name
		FROM groups g
		WHERE `+statusTierPredicate+`
		ORDER BY `+statusTierOrder)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var t service.StatusAvailabilityTierRef
		if err := rows.Scan(&t.GroupID, &t.Platform, &t.Name); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if !service.IsGroupPlatformUserVisible(t.Platform) {
			continue
		}
		out.Tiers = append(out.Tiers, t)
	}
	if err := closeRows(rows); err != nil {
		return nil, err
	}
	if q.CatalogOnly || len(out.Tiers) == 0 || !q.From.Before(q.To) {
		return out, nil
	}
	groupIDs := make([]int64, 0, len(out.Tiers))
	for _, t := range out.Tiers {
		groupIDs = append(groupIDs, t.GroupID)
	}

	// Successes: one usage row per served model request.
	if err := scanStatusDeviceMinutes(ctx, tx, &out.Minutes, `
		SELECT u.group_id, `+statusAvailabilityUsageDeviceSQL+`, `+statusAvailabilityUsageHashedSQL+`,
			floor(extract(epoch FROM u.created_at) / 60)::bigint,
			count(*), 0, 0
		FROM usage_logs u
		JOIN groups g ON g.id = u.group_id
		WHERE u.created_at >= $1 AND u.created_at < $2
			AND u.group_id = ANY($3)
			AND `+statusAvailabilityUsageEndpointSQL+`
		GROUP BY 1, 2, 3, 4`,
		q.From, q.To, pq.Array(groupIDs)); err != nil {
		return nil, err
	}
	// Capacity rejections and failures.
	if err := scanStatusDeviceMinutes(ctx, tx, &out.Minutes, `
		SELECT e.group_id, `+statusAvailabilityOpsDeviceSQL+`, `+statusAvailabilityOpsHashedSQL+`,
			floor(extract(epoch FROM e.created_at) / 60)::bigint,
			0,
			count(*) FILTER (WHERE `+statusAvailabilityCapacitySQL+`),
			count(*) FILTER (WHERE `+statusAvailabilityFailureSQL+`)
		FROM ops_error_logs e
		JOIN groups g ON g.id = e.group_id
		WHERE e.created_at >= $1 AND e.created_at < $2
			AND NOT e.is_count_tokens
			AND NOT e.is_business_limited
			AND e.group_id = ANY($3)
			AND `+statusAvailabilityOpsEndpointSQL+`
			AND (e.device_hash IS NOT NULL OR e.api_key_id IS NOT NULL OR (g.platform IN ('antigravity', 'grok') AND e.user_id IS NOT NULL))
			AND (`+statusAvailabilityCapacitySQL+` OR `+statusAvailabilityFailureSQL+`)
		GROUP BY 1, 2, 3, 4`,
		q.From, q.To, pq.Array(groupIDs)); err != nil {
		return nil, err
	}
	// First-event latency of the successes (raw samples; per hour in the
	// hourly window, per day in the daily window). Devices = distinct
	// disclosure entities among the samples.
	latRows, err := tx.QueryContext(ctx, `
		SELECT u.group_id, true, (floor(extract(epoch FROM u.created_at) / 3600) * 3600)::bigint,
			count(*), count(DISTINCT `+statusAvailabilityLatencyEntitySQL+`),
			percentile_cont(0.5) WITHIN GROUP (ORDER BY u.first_token_ms),
			percentile_cont(0.95) WITHIN GROUP (ORDER BY u.first_token_ms)
		FROM usage_logs u
		JOIN groups g ON g.id = u.group_id
		WHERE u.created_at >= $1 AND u.created_at < $3
			AND u.group_id = ANY($4) AND u.first_token_ms IS NOT NULL
			AND `+statusAvailabilityUsageEndpointSQL+`
		GROUP BY 1, 3
		UNION ALL
		SELECT u.group_id, false, (floor(extract(epoch FROM u.created_at) / 86400) * 86400)::bigint,
			count(*), count(DISTINCT `+statusAvailabilityLatencyEntitySQL+`),
			percentile_cont(0.5) WITHIN GROUP (ORDER BY u.first_token_ms),
			percentile_cont(0.95) WITHIN GROUP (ORDER BY u.first_token_ms)
		FROM usage_logs u
		JOIN groups g ON g.id = u.group_id
		WHERE u.created_at >= $2 AND u.created_at < $3
			AND u.group_id = ANY($4) AND u.first_token_ms IS NOT NULL
			AND `+statusAvailabilityUsageEndpointSQL+`
		GROUP BY 1, 3`,
		q.HourFrom, q.From, q.To, pq.Array(groupIDs))
	if err != nil {
		return nil, err
	}
	for latRows.Next() {
		var (
			l     service.StatusLatencyBucket
			start int64
		)
		if err := latRows.Scan(&l.GroupID, &l.Hourly, &start, &l.Samples, &l.Devices, &l.P50, &l.P95); err != nil {
			_ = latRows.Close()
			return nil, err
		}
		l.Start = time.Unix(start, 0).UTC()
		out.Latency = append(out.Latency, l)
	}
	if err := closeRows(latRows); err != nil {
		return nil, err
	}
	return out, nil
}

func scanStatusDeviceMinutes(ctx context.Context, tx *sql.Tx, dst *[]service.StatusDeviceMinute, query string, args ...any) error {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	for rows.Next() {
		var m service.StatusDeviceMinute
		if err := rows.Scan(&m.GroupID, &m.Device, &m.Hashed, &m.Minute, &m.Success, &m.Capacity, &m.Failure); err != nil {
			_ = rows.Close()
			return err
		}
		*dst = append(*dst, m)
	}
	return closeRows(rows)
}

func closeRows(rows *sql.Rows) error {
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	return rows.Close()
}
