package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	dbaccount "github.com/Wei-Shaw/sub2api/ent/account"
	dbapikey "github.com/Wei-Shaw/sub2api/ent/apikey"
	dbgroup "github.com/Wei-Shaw/sub2api/ent/group"
	dbuser "github.com/Wei-Shaw/sub2api/ent/user"
	dbusersub "github.com/Wei-Shaw/sub2api/ent/usersubscription"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	gocache "github.com/patrickmn/go-cache"
)

const usageLogSelectColumns = "id, user_id, api_key_id, account_id, request_id, session_id, model, upstream_model, group_id, subscription_id, input_tokens, output_tokens, cache_creation_tokens, cache_read_tokens, cache_creation_5m_tokens, cache_creation_1h_tokens, input_cost, output_cost, cache_creation_cost, cache_creation_5m_cost, cache_creation_1h_cost, cache_read_cost, total_cost, actual_cost, rate_multiplier, account_rate_multiplier, billing_type, request_type, stream, openai_ws_mode, duration_ms, first_token_ms, user_agent, ip_address, image_count, image_size, media_type, service_tier, reasoning_effort, inbound_endpoint, upstream_endpoint, cache_ttl_overridden, created_at, model_rate_multiplier, account_payg_discount_multiplier, user_payg_discount_multiplier, pricing_snapshot, metered_cost, smart_switch, stop_reason, client_attestation, client_entrypoint, request_body_bytes, account_owner_user_id, market_pricing_mode, resale_rate, buyer_cost"

const usageLogReasoningEffortInheritanceWindow = 15 * time.Minute

var usageLogInsertArgTypes = [...]string{
	"bigint",
	"bigint",
	"bigint",
	"text",
	"text",
	"text",
	"text",
	"bigint",
	"bigint",
	"integer",
	"integer",
	"integer",
	"integer",
	"integer",
	"integer",
	"numeric",
	"numeric",
	"numeric",
	"numeric",
	"numeric",
	"numeric",
	"numeric",
	"numeric",
	"numeric",
	"numeric",
	"smallint",
	"smallint",
	"boolean",
	"boolean",
	"integer",
	"integer",
	"text",
	"text",
	"integer",
	"text",
	"text",
	"text",
	"text",
	"text",
	"text",
	"boolean",
	"timestamptz",
	"numeric",
	"numeric",
	"numeric",
	"jsonb",
	"jsonb",
	"numeric",
	"jsonb",
	"text",
	"smallint",
	"jsonb",
	"bigint",
	"text",
	"numeric",
	"numeric",
	"text",
}

// dateFormatWhitelist 将 granularity 参数映射为 PostgreSQL TO_CHAR 格式字符串，防止外部输入直接拼入 SQL
var dateFormatWhitelist = map[string]string{
	"hour":  "YYYY-MM-DD HH24:00",
	"day":   "YYYY-MM-DD",
	"week":  "IYYY-IW",
	"month": "YYYY-MM",
}

// safeDateFormat 根据白名单获取 dateFormat，未匹配时返回默认值
func safeDateFormat(granularity string) string {
	if f, ok := dateFormatWhitelist[granularity]; ok {
		return f
	}
	return "YYYY-MM-DD"
}

// column is chosen internally, never from a request parameter.
func trendDateExpression(granularity, column string) string {
	if granularity == "15m" {
		return fmt.Sprintf("TO_CHAR(date_trunc('hour', %s) + floor(EXTRACT(MINUTE FROM %s) / 15) * INTERVAL '15 minutes', 'YYYY-MM-DD HH24:MI')", column, column)
	}
	return fmt.Sprintf("TO_CHAR(%s, '%s')", column, safeDateFormat(granularity))
}

type usageLogRepository struct {
	client *dbent.Client
	sql    sqlExecutor
	db     *sql.DB

	createBatchOnce     sync.Once
	createBatchCh       chan usageLogCreateRequest
	bestEffortBatchOnce sync.Once
	bestEffortBatchCh   chan usageLogBestEffortRequest
	bestEffortRecent    *gocache.Cache

	hostedHistory hostedHistoryCache
}

var _ service.APIKeyUsageBreakdownRepository = (*usageLogRepository)(nil)

const (
	usageLogCreateBatchMaxSize  = 64
	usageLogCreateBatchWindow   = 3 * time.Millisecond
	usageLogCreateBatchQueueCap = 4096
	usageLogCreateCancelWait    = 2 * time.Second

	usageLogBestEffortBatchMaxSize  = 256
	usageLogBestEffortBatchWindow   = 20 * time.Millisecond
	usageLogBestEffortBatchQueueCap = 32768
	usageLogBestEffortRecentTTL     = 30 * time.Second
)

type usageLogCreateRequest struct {
	log      *service.UsageLog
	prepared usageLogInsertPrepared
	shared   *usageLogCreateShared
	resultCh chan usageLogCreateResult
}

type usageLogCreateResult struct {
	inserted bool
	err      error
}

type usageLogBestEffortRequest struct {
	prepared usageLogInsertPrepared
	apiKeyID int64
	resultCh chan error
}

type usageLogInsertPrepared struct {
	createdAt      time.Time
	requestID      string
	rateMultiplier float64
	requestType    int16
	args           []any
}

type usageLogBatchState struct {
	ID        int64
	CreatedAt time.Time
}

type usageLogBatchRow struct {
	RequestID string    `json:"request_id"`
	APIKeyID  int64     `json:"api_key_id"`
	ID        int64     `json:"id"`
	CreatedAt time.Time `json:"created_at"`
	Inserted  bool      `json:"inserted"`
}

type usageLogCreateShared struct {
	state atomic.Int32
}

const (
	usageLogCreateStateQueued int32 = iota
	usageLogCreateStateProcessing
	usageLogCreateStateCompleted
	usageLogCreateStateCanceled
)

func NewUsageLogRepository(client *dbent.Client, sqlDB *sql.DB) service.UsageLogRepository {
	return newUsageLogRepositoryWithSQL(client, sqlDB)
}

func newUsageLogRepositoryWithSQL(client *dbent.Client, sqlq sqlExecutor) *usageLogRepository {
	// 使用 scanSingleRow 替代 QueryRowContext，保证 ent.Tx 作为 sqlExecutor 可用。
	repo := &usageLogRepository{client: client, sql: sqlq}
	if db, ok := sqlq.(*sql.DB); ok {
		repo.db = db
	}
	repo.bestEffortRecent = gocache.New(usageLogBestEffortRecentTTL, time.Minute)
	return repo
}

// getPerformanceStats 获取 RPM 和 TPM（近5分钟平均值，可选按用户过滤）
func (r *usageLogRepository) getPerformanceStats(ctx context.Context, userID int64) (rpm, tpm int64, err error) {
	fiveMinutesAgo := time.Now().Add(-5 * time.Minute)
	query := `
		SELECT
			COUNT(*) as request_count,
			COALESCE(SUM(input_tokens + output_tokens), 0) as token_count
		FROM usage_logs
		WHERE created_at >= $1`
	args := []any{fiveMinutesAgo}
	if userID > 0 {
		query += " AND user_id = $2"
		args = append(args, userID)
	}
	// RPM/TPM measure gateway load, so hosted traffic stays included.

	var requestCount int64
	var tokenCount int64
	if err := scanSingleRow(ctx, r.sql, query, args, &requestCount, &tokenCount); err != nil {
		return 0, 0, err
	}
	return requestCount / 5, tokenCount / 5, nil
}

func (r *usageLogRepository) Create(ctx context.Context, log *service.UsageLog) (bool, error) {
	if log == nil {
		return false, nil
	}

	if tx := dbent.TxFromContext(ctx); tx != nil {
		return r.createSingle(ctx, tx.Client(), log)
	}
	requestID := strings.TrimSpace(log.RequestID)
	if requestID == "" {
		return r.createSingle(ctx, r.sql, log)
	}
	log.RequestID = requestID
	return r.createBatched(ctx, log)
}

func (r *usageLogRepository) CreateBestEffort(ctx context.Context, log *service.UsageLog) error {
	if log == nil {
		return nil
	}

	if tx := dbent.TxFromContext(ctx); tx != nil {
		_, err := r.createSingle(ctx, tx.Client(), log)
		return err
	}
	if r.db == nil {
		_, err := r.createSingle(ctx, r.sql, log)
		return err
	}

	r.ensureBestEffortBatcher()
	if r.bestEffortBatchCh == nil {
		_, err := r.createSingle(ctx, r.sql, log)
		return err
	}

	req := usageLogBestEffortRequest{
		prepared: prepareUsageLogInsert(log),
		apiKeyID: log.APIKeyID,
		resultCh: make(chan error, 1),
	}
	if key, ok := r.bestEffortRecentKey(req.prepared.requestID, req.apiKeyID); ok {
		if _, exists := r.bestEffortRecent.Get(key); exists {
			return nil
		}
	}

	select {
	case r.bestEffortBatchCh <- req:
	case <-ctx.Done():
		return service.MarkUsageLogCreateDropped(ctx.Err())
	default:
		return service.MarkUsageLogCreateDropped(errors.New("usage log best-effort queue full"))
	}

	select {
	case err := <-req.resultCh:
		return err
	case <-ctx.Done():
		return service.MarkUsageLogCreateDropped(ctx.Err())
	}
}

func (r *usageLogRepository) createSingle(ctx context.Context, sqlq sqlExecutor, log *service.UsageLog) (bool, error) {
	prepared := prepareUsageLogInsert(log)
	if sqlq == nil {
		sqlq = r.sql
	}
	if ctx != nil && ctx.Err() != nil {
		return false, service.MarkUsageLogCreateNotPersisted(ctx.Err())
	}

	query := `
		INSERT INTO usage_logs (
			user_id,
			api_key_id,
			account_id,
			request_id,
			session_id,
			model,
			upstream_model,
			group_id,
			subscription_id,
			input_tokens,
			output_tokens,
			cache_creation_tokens,
			cache_read_tokens,
			cache_creation_5m_tokens,
			cache_creation_1h_tokens,
			input_cost,
			output_cost,
			cache_creation_cost,
			cache_creation_5m_cost,
			cache_creation_1h_cost,
			cache_read_cost,
			total_cost,
			actual_cost,
			rate_multiplier,
			account_rate_multiplier,
			billing_type,
			request_type,
			stream,
			openai_ws_mode,
			duration_ms,
			first_token_ms,
			user_agent,
			ip_address,
			image_count,
			image_size,
			media_type,
			service_tier,
			reasoning_effort,
			inbound_endpoint,
			upstream_endpoint,
			cache_ttl_overridden,
			created_at,
			model_rate_multiplier,
			account_payg_discount_multiplier,
			user_payg_discount_multiplier,
			pricing_snapshot,
			moderation_ref,
			metered_cost,
			smart_switch,
			stop_reason,
			client_attestation,
			client_entrypoint,
			request_body_bytes,
			market_pricing_mode,
			resale_rate,
			buyer_cost,
			device_hash,
			account_owner_user_id
		) VALUES (
			$1, $2, $3, $4, $5, $6,
			$7, $8, $9,
			$10, $11, $12, $13,
			$14, $15,
			$16, $17, $18, $19, $20, $21, $22, $23,
			$24, $25, $26, $27, $28, $29, $30, $31, $32, $33, $34, $35, $36, $37, $38, $39, $40, $41, $42, $43, $44, $45, $46, $47, $48, $49, $50, $51, $52, $53, $54, $55, $56, $57,
			(SELECT a.owner_user_id FROM accounts a WHERE a.id = $3)
		)
		ON CONFLICT (request_id, api_key_id) DO NOTHING
		RETURNING id, created_at
	`

	if err := scanSingleRow(ctx, sqlq, query, prepared.args, &log.ID, &log.CreatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) && prepared.requestID != "" {
			selectQuery := "SELECT id, created_at FROM usage_logs WHERE request_id = $1 AND api_key_id = $2"
			if err := scanSingleRow(ctx, sqlq, selectQuery, []any{prepared.requestID, log.APIKeyID}, &log.ID, &log.CreatedAt); err != nil {
				return false, err
			}
			log.RateMultiplier = prepared.rateMultiplier
			return false, nil
		} else {
			return false, err
		}
	}
	log.RateMultiplier = prepared.rateMultiplier
	return true, nil
}

func (r *usageLogRepository) createBatched(ctx context.Context, log *service.UsageLog) (bool, error) {
	if r.db == nil {
		return r.createSingle(ctx, r.sql, log)
	}
	r.ensureCreateBatcher()
	if r.createBatchCh == nil {
		return r.createSingle(ctx, r.sql, log)
	}

	req := usageLogCreateRequest{
		log:      log,
		prepared: prepareUsageLogInsert(log),
		shared:   &usageLogCreateShared{},
		resultCh: make(chan usageLogCreateResult, 1),
	}

	select {
	case r.createBatchCh <- req:
	case <-ctx.Done():
		return false, service.MarkUsageLogCreateNotPersisted(ctx.Err())
	default:
		return false, service.MarkUsageLogCreateNotPersisted(errors.New("usage log create batch queue full"))
	}

	select {
	case res := <-req.resultCh:
		return res.inserted, res.err
	case <-ctx.Done():
		if req.shared != nil && req.shared.state.CompareAndSwap(usageLogCreateStateQueued, usageLogCreateStateCanceled) {
			return false, service.MarkUsageLogCreateNotPersisted(ctx.Err())
		}
		timer := time.NewTimer(usageLogCreateCancelWait)
		defer timer.Stop()
		select {
		case res := <-req.resultCh:
			return res.inserted, res.err
		case <-timer.C:
			return false, ctx.Err()
		}
	}
}

func (r *usageLogRepository) ensureCreateBatcher() {
	if r == nil || r.db == nil || r.createBatchCh != nil {
		return
	}
	r.createBatchOnce.Do(func() {
		r.createBatchCh = make(chan usageLogCreateRequest, usageLogCreateBatchQueueCap)
		go r.runCreateBatcher(r.db)
	})
}

func (r *usageLogRepository) ensureBestEffortBatcher() {
	if r == nil || r.db == nil || r.bestEffortBatchCh != nil {
		return
	}
	r.bestEffortBatchOnce.Do(func() {
		r.bestEffortBatchCh = make(chan usageLogBestEffortRequest, usageLogBestEffortBatchQueueCap)
		go r.runBestEffortBatcher(r.db)
	})
}

func (r *usageLogRepository) runCreateBatcher(db *sql.DB) {
	for {
		first, ok := <-r.createBatchCh
		if !ok {
			return
		}

		batch := make([]usageLogCreateRequest, 0, usageLogCreateBatchMaxSize)
		batch = append(batch, first)

		timer := time.NewTimer(usageLogCreateBatchWindow)
	batchLoop:
		for len(batch) < usageLogCreateBatchMaxSize {
			select {
			case req, ok := <-r.createBatchCh:
				if !ok {
					break batchLoop
				}
				batch = append(batch, req)
			case <-timer.C:
				break batchLoop
			}
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}

		r.flushCreateBatch(db, batch)
	}
}

func (r *usageLogRepository) runBestEffortBatcher(db *sql.DB) {
	for {
		first, ok := <-r.bestEffortBatchCh
		if !ok {
			return
		}

		batch := make([]usageLogBestEffortRequest, 0, usageLogBestEffortBatchMaxSize)
		batch = append(batch, first)

		timer := time.NewTimer(usageLogBestEffortBatchWindow)
	bestEffortLoop:
		for len(batch) < usageLogBestEffortBatchMaxSize {
			select {
			case req, ok := <-r.bestEffortBatchCh:
				if !ok {
					break bestEffortLoop
				}
				batch = append(batch, req)
			case <-timer.C:
				break bestEffortLoop
			}
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}

		r.flushBestEffortBatch(db, batch)
	}
}

func (r *usageLogRepository) flushCreateBatch(db *sql.DB, batch []usageLogCreateRequest) {
	if len(batch) == 0 {
		return
	}

	uniqueOrder := make([]string, 0, len(batch))
	preparedByKey := make(map[string]usageLogInsertPrepared, len(batch))
	requestsByKey := make(map[string][]usageLogCreateRequest, len(batch))
	fallback := make([]usageLogCreateRequest, 0)

	for _, req := range batch {
		if req.log == nil {
			completeUsageLogCreateRequest(req, usageLogCreateResult{inserted: false, err: nil})
			continue
		}
		if req.shared != nil && !req.shared.state.CompareAndSwap(usageLogCreateStateQueued, usageLogCreateStateProcessing) {
			if req.shared.state.Load() == usageLogCreateStateCanceled {
				completeUsageLogCreateRequest(req, usageLogCreateResult{
					inserted: false,
					err:      service.MarkUsageLogCreateNotPersisted(context.Canceled),
				})
				continue
			}
		}
		prepared := req.prepared
		if prepared.requestID == "" {
			fallback = append(fallback, req)
			continue
		}
		key := usageLogBatchKey(prepared.requestID, req.log.APIKeyID)
		if _, exists := requestsByKey[key]; !exists {
			uniqueOrder = append(uniqueOrder, key)
			preparedByKey[key] = prepared
		}
		requestsByKey[key] = append(requestsByKey[key], req)
	}

	if len(uniqueOrder) > 0 {
		insertedMap, stateMap, safeFallback, err := r.batchInsertUsageLogs(db, uniqueOrder, preparedByKey)
		if err != nil {
			if safeFallback {
				for _, key := range uniqueOrder {
					fallback = append(fallback, requestsByKey[key]...)
				}
			} else {
				for _, key := range uniqueOrder {
					reqs := requestsByKey[key]
					state, hasState := stateMap[key]
					inserted := insertedMap[key]
					for idx, req := range reqs {
						req.log.RateMultiplier = preparedByKey[key].rateMultiplier
						if hasState {
							req.log.ID = state.ID
							req.log.CreatedAt = state.CreatedAt
						}
						switch {
						case inserted && idx == 0:
							completeUsageLogCreateRequest(req, usageLogCreateResult{inserted: true, err: nil})
						case inserted:
							completeUsageLogCreateRequest(req, usageLogCreateResult{inserted: false, err: nil})
						case hasState:
							completeUsageLogCreateRequest(req, usageLogCreateResult{inserted: false, err: nil})
						case idx == 0:
							completeUsageLogCreateRequest(req, usageLogCreateResult{inserted: false, err: err})
						default:
							completeUsageLogCreateRequest(req, usageLogCreateResult{inserted: false, err: nil})
						}
					}
				}
			}
		} else {
			for _, key := range uniqueOrder {
				reqs := requestsByKey[key]
				state, ok := stateMap[key]
				if !ok {
					for _, req := range reqs {
						completeUsageLogCreateRequest(req, usageLogCreateResult{
							inserted: false,
							err:      fmt.Errorf("usage log batch state missing for key=%s", key),
						})
					}
					continue
				}
				for idx, req := range reqs {
					req.log.ID = state.ID
					req.log.CreatedAt = state.CreatedAt
					req.log.RateMultiplier = preparedByKey[key].rateMultiplier
					completeUsageLogCreateRequest(req, usageLogCreateResult{
						inserted: idx == 0 && insertedMap[key],
						err:      nil,
					})
				}
			}
		}
	}

	if len(fallback) == 0 {
		return
	}

	for _, req := range fallback {
		fallbackCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		inserted, err := r.createSingle(fallbackCtx, db, req.log)
		cancel()
		completeUsageLogCreateRequest(req, usageLogCreateResult{inserted: inserted, err: err})
	}
}

func (r *usageLogRepository) flushBestEffortBatch(db *sql.DB, batch []usageLogBestEffortRequest) {
	if len(batch) == 0 {
		return
	}

	type bestEffortGroup struct {
		prepared usageLogInsertPrepared
		apiKeyID int64
		key      string
		reqs     []usageLogBestEffortRequest
	}

	groupsByKey := make(map[string]*bestEffortGroup, len(batch))
	groupOrder := make([]*bestEffortGroup, 0, len(batch))
	preparedList := make([]usageLogInsertPrepared, 0, len(batch))

	for idx, req := range batch {
		prepared := req.prepared
		key := fmt.Sprintf("__best_effort_%d", idx)
		if prepared.requestID != "" {
			key = usageLogBatchKey(prepared.requestID, req.apiKeyID)
		}
		group, exists := groupsByKey[key]
		if !exists {
			group = &bestEffortGroup{
				prepared: prepared,
				apiKeyID: req.apiKeyID,
				key:      key,
			}
			groupsByKey[key] = group
			groupOrder = append(groupOrder, group)
			preparedList = append(preparedList, prepared)
		}
		group.reqs = append(group.reqs, req)
	}

	if len(preparedList) == 0 {
		for _, req := range batch {
			sendUsageLogBestEffortResult(req.resultCh, nil)
		}
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	query, args := buildUsageLogBestEffortInsertQuery(preparedList)
	if _, err := db.ExecContext(ctx, query, args...); err != nil {
		logger.LegacyPrintf("repository.usage_log", "best-effort batch insert failed: %v", err)
		for _, group := range groupOrder {
			singleErr := execUsageLogInsertNoResult(ctx, db, group.prepared)
			if singleErr != nil {
				logger.LegacyPrintf("repository.usage_log", "best-effort single fallback insert failed: %v", singleErr)
			} else if group.prepared.requestID != "" && r != nil && r.bestEffortRecent != nil {
				r.bestEffortRecent.SetDefault(group.key, struct{}{})
			}
			for _, req := range group.reqs {
				sendUsageLogBestEffortResult(req.resultCh, singleErr)
			}
		}
		return
	}
	for _, group := range groupOrder {
		if group.prepared.requestID != "" && r != nil && r.bestEffortRecent != nil {
			r.bestEffortRecent.SetDefault(group.key, struct{}{})
		}
		for _, req := range group.reqs {
			sendUsageLogBestEffortResult(req.resultCh, nil)
		}
	}
}

func sendUsageLogBestEffortResult(ch chan error, err error) {
	if ch == nil {
		return
	}
	select {
	case ch <- err:
	default:
	}
}

func completeUsageLogCreateRequest(req usageLogCreateRequest, res usageLogCreateResult) {
	if req.shared != nil {
		req.shared.state.Store(usageLogCreateStateCompleted)
	}
	sendUsageLogCreateResult(req.resultCh, res)
}

func (r *usageLogRepository) batchInsertUsageLogs(db *sql.DB, keys []string, preparedByKey map[string]usageLogInsertPrepared) (map[string]bool, map[string]usageLogBatchState, bool, error) {
	if len(keys) == 0 {
		return map[string]bool{}, map[string]usageLogBatchState{}, false, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	query, args := buildUsageLogBatchInsertQuery(keys, preparedByKey)
	var payload []byte
	if err := db.QueryRowContext(ctx, query, args...).Scan(&payload); err != nil {
		return nil, nil, true, err
	}
	var rows []usageLogBatchRow
	if err := json.Unmarshal(payload, &rows); err != nil {
		return nil, nil, false, err
	}
	insertedMap := make(map[string]bool, len(keys))
	stateMap := make(map[string]usageLogBatchState, len(keys))
	for _, row := range rows {
		key := usageLogBatchKey(row.RequestID, row.APIKeyID)
		insertedMap[key] = row.Inserted
		stateMap[key] = usageLogBatchState{
			ID:        row.ID,
			CreatedAt: row.CreatedAt,
		}
	}
	if len(stateMap) != len(keys) {
		return insertedMap, stateMap, false, fmt.Errorf("usage log batch state count mismatch: got=%d want=%d", len(stateMap), len(keys))
	}
	return insertedMap, stateMap, false, nil
}

func buildUsageLogBatchInsertQuery(keys []string, preparedByKey map[string]usageLogInsertPrepared) (string, []any) {
	var query strings.Builder
	_, _ = query.WriteString(`
		WITH input (
			input_idx,
			user_id,
			api_key_id,
			account_id,
			request_id,
			session_id,
			model,
			upstream_model,
			group_id,
			subscription_id,
			input_tokens,
			output_tokens,
			cache_creation_tokens,
			cache_read_tokens,
			cache_creation_5m_tokens,
			cache_creation_1h_tokens,
			input_cost,
			output_cost,
			cache_creation_cost,
			cache_creation_5m_cost,
			cache_creation_1h_cost,
			cache_read_cost,
			total_cost,
			actual_cost,
			rate_multiplier,
			account_rate_multiplier,
			billing_type,
			request_type,
			stream,
			openai_ws_mode,
			duration_ms,
			first_token_ms,
			user_agent,
			ip_address,
			image_count,
			image_size,
			media_type,
			service_tier,
			reasoning_effort,
			inbound_endpoint,
			upstream_endpoint,
			cache_ttl_overridden,
			created_at,
			model_rate_multiplier,
			account_payg_discount_multiplier,
			user_payg_discount_multiplier,
			pricing_snapshot,
			moderation_ref,
			metered_cost,
			smart_switch,
			stop_reason,
			client_attestation,
			client_entrypoint,
			request_body_bytes,
			market_pricing_mode,
			resale_rate,
			buyer_cost,
			device_hash
		) AS (VALUES `)

	args := make([]any, 0, len(keys)*(len(usageLogInsertArgTypes)+1))
	argPos := 1
	for idx, key := range keys {
		if idx > 0 {
			_, _ = query.WriteString(",")
		}
		_, _ = query.WriteString("(")
		_, _ = query.WriteString("$")
		_, _ = query.WriteString(strconv.Itoa(argPos))
		args = append(args, idx)
		argPos++
		prepared := preparedByKey[key]
		for i := 0; i < len(prepared.args); i++ {
			_, _ = query.WriteString(",")
			_, _ = query.WriteString("$")
			_, _ = query.WriteString(strconv.Itoa(argPos))
			if i < len(usageLogInsertArgTypes) {
				_, _ = query.WriteString("::")
				_, _ = query.WriteString(usageLogInsertArgTypes[i])
			}
			argPos++
		}
		_, _ = query.WriteString(")")
		args = append(args, prepared.args...)
	}
	_, _ = query.WriteString(`
		),
		inserted AS (
			INSERT INTO usage_logs (
				user_id,
				api_key_id,
				account_id,
				request_id,
				session_id,
				model,
				upstream_model,
				group_id,
				subscription_id,
				input_tokens,
				output_tokens,
				cache_creation_tokens,
				cache_read_tokens,
				cache_creation_5m_tokens,
				cache_creation_1h_tokens,
				input_cost,
				output_cost,
				cache_creation_cost,
				cache_creation_5m_cost,
				cache_creation_1h_cost,
				cache_read_cost,
				total_cost,
				actual_cost,
				rate_multiplier,
				account_rate_multiplier,
				billing_type,
				request_type,
				stream,
				openai_ws_mode,
				duration_ms,
				first_token_ms,
				user_agent,
				ip_address,
				image_count,
				image_size,
				media_type,
				service_tier,
				reasoning_effort,
				inbound_endpoint,
				upstream_endpoint,
				cache_ttl_overridden,
				created_at,
				model_rate_multiplier,
				account_payg_discount_multiplier,
				user_payg_discount_multiplier,
				pricing_snapshot,
				moderation_ref,
				metered_cost,
				smart_switch,
				stop_reason,
				client_attestation,
				client_entrypoint,
				request_body_bytes,
				market_pricing_mode,
				resale_rate,
				buyer_cost,
				device_hash,
				account_owner_user_id
			)
			SELECT
				user_id,
				api_key_id,
				account_id,
				request_id,
				session_id,
				model,
				upstream_model,
				group_id,
				subscription_id,
				input_tokens,
				output_tokens,
				cache_creation_tokens,
				cache_read_tokens,
				cache_creation_5m_tokens,
				cache_creation_1h_tokens,
				input_cost,
				output_cost,
				cache_creation_cost,
				cache_creation_5m_cost,
				cache_creation_1h_cost,
				cache_read_cost,
				total_cost,
				actual_cost,
				rate_multiplier,
				account_rate_multiplier,
				billing_type,
				request_type,
				stream,
				openai_ws_mode,
				duration_ms,
				first_token_ms,
				user_agent,
				ip_address,
				image_count,
				image_size,
				media_type,
				service_tier,
				reasoning_effort,
				inbound_endpoint,
				upstream_endpoint,
				cache_ttl_overridden,
				created_at,
				model_rate_multiplier,
				account_payg_discount_multiplier,
				user_payg_discount_multiplier,
				pricing_snapshot,
				moderation_ref,
				metered_cost,
				smart_switch,
				stop_reason,
				client_attestation,
				client_entrypoint,
				request_body_bytes,
				market_pricing_mode,
				resale_rate,
				buyer_cost,
				device_hash,
				(SELECT a.owner_user_id FROM accounts a WHERE a.id = input.account_id)
			FROM input
			ON CONFLICT (request_id, api_key_id) DO NOTHING
			RETURNING request_id, api_key_id, id, created_at
		),
		resolved AS (
			SELECT
				input.input_idx,
				input.request_id,
				input.api_key_id,
				COALESCE(inserted.id, existing.id) AS id,
				COALESCE(inserted.created_at, existing.created_at) AS created_at,
				(inserted.id IS NOT NULL) AS inserted
			FROM input
			LEFT JOIN inserted
				ON inserted.request_id = input.request_id
				AND inserted.api_key_id = input.api_key_id
			LEFT JOIN usage_logs existing
				ON existing.request_id = input.request_id
				AND existing.api_key_id = input.api_key_id
		)
		SELECT COALESCE(
			json_agg(
				json_build_object(
					'request_id', resolved.request_id,
					'api_key_id', resolved.api_key_id,
					'id', resolved.id,
					'created_at', resolved.created_at,
					'inserted', resolved.inserted
				)
				ORDER BY resolved.input_idx
			),
			'[]'::json
		)
		FROM resolved
	`)
	return query.String(), args
}

func buildUsageLogBestEffortInsertQuery(preparedList []usageLogInsertPrepared) (string, []any) {
	var query strings.Builder
	_, _ = query.WriteString(`
		WITH input (
			user_id,
			api_key_id,
			account_id,
			request_id,
			session_id,
			model,
			upstream_model,
			group_id,
			subscription_id,
			input_tokens,
			output_tokens,
			cache_creation_tokens,
			cache_read_tokens,
			cache_creation_5m_tokens,
			cache_creation_1h_tokens,
			input_cost,
			output_cost,
			cache_creation_cost,
			cache_creation_5m_cost,
			cache_creation_1h_cost,
			cache_read_cost,
			total_cost,
			actual_cost,
			rate_multiplier,
			account_rate_multiplier,
			billing_type,
			request_type,
			stream,
			openai_ws_mode,
			duration_ms,
			first_token_ms,
			user_agent,
			ip_address,
			image_count,
			image_size,
			media_type,
			service_tier,
			reasoning_effort,
			inbound_endpoint,
			upstream_endpoint,
			cache_ttl_overridden,
			created_at,
			model_rate_multiplier,
			account_payg_discount_multiplier,
			user_payg_discount_multiplier,
			pricing_snapshot,
			moderation_ref,
			metered_cost,
			smart_switch,
			stop_reason,
			client_attestation,
			client_entrypoint,
			request_body_bytes,
			market_pricing_mode,
			resale_rate,
			buyer_cost,
			device_hash
		) AS (VALUES `)

	args := make([]any, 0, len(preparedList)*len(usageLogInsertArgTypes))
	argPos := 1
	for idx, prepared := range preparedList {
		if idx > 0 {
			_, _ = query.WriteString(",")
		}
		_, _ = query.WriteString("(")
		for i := 0; i < len(prepared.args); i++ {
			if i > 0 {
				_, _ = query.WriteString(",")
			}
			_, _ = query.WriteString("$")
			_, _ = query.WriteString(strconv.Itoa(argPos))
			if i < len(usageLogInsertArgTypes) {
				_, _ = query.WriteString("::")
				_, _ = query.WriteString(usageLogInsertArgTypes[i])
			}
			argPos++
		}
		_, _ = query.WriteString(")")
		args = append(args, prepared.args...)
	}

	_, _ = query.WriteString(`
		)
		INSERT INTO usage_logs (
			user_id,
			api_key_id,
			account_id,
			request_id,
			session_id,
			model,
			upstream_model,
			group_id,
			subscription_id,
			input_tokens,
			output_tokens,
			cache_creation_tokens,
			cache_read_tokens,
			cache_creation_5m_tokens,
			cache_creation_1h_tokens,
			input_cost,
			output_cost,
			cache_creation_cost,
			cache_creation_5m_cost,
			cache_creation_1h_cost,
			cache_read_cost,
			total_cost,
			actual_cost,
			rate_multiplier,
			account_rate_multiplier,
			billing_type,
			request_type,
			stream,
			openai_ws_mode,
			duration_ms,
			first_token_ms,
			user_agent,
			ip_address,
			image_count,
			image_size,
			media_type,
			service_tier,
			reasoning_effort,
			inbound_endpoint,
			upstream_endpoint,
			cache_ttl_overridden,
			created_at,
			model_rate_multiplier,
			account_payg_discount_multiplier,
			user_payg_discount_multiplier,
			pricing_snapshot,
			moderation_ref,
			metered_cost,
			smart_switch,
			stop_reason,
			client_attestation,
			client_entrypoint,
			request_body_bytes,
			market_pricing_mode,
			resale_rate,
			buyer_cost,
			device_hash,
			account_owner_user_id
		)
		SELECT
			user_id,
			api_key_id,
			account_id,
			request_id,
			session_id,
			model,
			upstream_model,
			group_id,
			subscription_id,
			input_tokens,
			output_tokens,
			cache_creation_tokens,
			cache_read_tokens,
			cache_creation_5m_tokens,
			cache_creation_1h_tokens,
			input_cost,
			output_cost,
			cache_creation_cost,
			cache_creation_5m_cost,
			cache_creation_1h_cost,
			cache_read_cost,
			total_cost,
			actual_cost,
			rate_multiplier,
			account_rate_multiplier,
			billing_type,
			request_type,
			stream,
			openai_ws_mode,
			duration_ms,
			first_token_ms,
			user_agent,
			ip_address,
			image_count,
			image_size,
			media_type,
			service_tier,
			reasoning_effort,
			inbound_endpoint,
			upstream_endpoint,
			cache_ttl_overridden,
			created_at,
			model_rate_multiplier,
			account_payg_discount_multiplier,
			user_payg_discount_multiplier,
			pricing_snapshot,
			moderation_ref,
			metered_cost,
			smart_switch,
			stop_reason,
			client_attestation,
			client_entrypoint,
			request_body_bytes,
			market_pricing_mode,
			resale_rate,
			buyer_cost,
			device_hash,
			(SELECT a.owner_user_id FROM accounts a WHERE a.id = input.account_id)
		FROM input
		ON CONFLICT (request_id, api_key_id) DO NOTHING
	`)

	return query.String(), args
}

func execUsageLogInsertNoResult(ctx context.Context, sqlq sqlExecutor, prepared usageLogInsertPrepared) error {
	_, err := sqlq.ExecContext(ctx, `
		INSERT INTO usage_logs (
			user_id,
			api_key_id,
			account_id,
			request_id,
			session_id,
			model,
			upstream_model,
			group_id,
			subscription_id,
			input_tokens,
			output_tokens,
			cache_creation_tokens,
			cache_read_tokens,
			cache_creation_5m_tokens,
			cache_creation_1h_tokens,
			input_cost,
			output_cost,
			cache_creation_cost,
			cache_creation_5m_cost,
			cache_creation_1h_cost,
			cache_read_cost,
			total_cost,
			actual_cost,
			rate_multiplier,
			account_rate_multiplier,
			billing_type,
			request_type,
			stream,
			openai_ws_mode,
			duration_ms,
			first_token_ms,
			user_agent,
			ip_address,
			image_count,
			image_size,
			media_type,
			service_tier,
			reasoning_effort,
			inbound_endpoint,
			upstream_endpoint,
			cache_ttl_overridden,
			created_at,
			model_rate_multiplier,
			account_payg_discount_multiplier,
			user_payg_discount_multiplier,
			pricing_snapshot,
			moderation_ref,
			metered_cost,
			smart_switch,
			stop_reason,
			client_attestation,
			client_entrypoint,
			request_body_bytes,
			market_pricing_mode,
			resale_rate,
			buyer_cost,
			device_hash,
			account_owner_user_id
		) VALUES (
			$1, $2, $3, $4, $5, $6,
			$7, $8, $9,
			$10, $11, $12, $13,
			$14, $15,
			$16, $17, $18, $19, $20, $21, $22, $23,
			$24, $25, $26, $27, $28, $29, $30, $31, $32, $33, $34, $35, $36, $37, $38, $39, $40, $41, $42, $43, $44, $45, $46, $47, $48, $49, $50, $51, $52, $53, $54, $55, $56, $57,
			(SELECT a.owner_user_id FROM accounts a WHERE a.id = $3)
		)
		ON CONFLICT (request_id, api_key_id) DO NOTHING
	`, prepared.args...)
	return err
}

func prepareUsageLogInsert(log *service.UsageLog) usageLogInsertPrepared {
	createdAt := log.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now()
	}

	requestID := strings.TrimSpace(log.RequestID)
	log.RequestID = requestID

	rateMultiplier := log.RateMultiplier
	log.SyncRequestTypeAndLegacyFields()
	requestType := int16(log.RequestType)

	groupID := nullInt64(log.GroupID)
	subscriptionID := nullInt64(log.SubscriptionID)
	duration := nullInt(log.DurationMs)
	firstToken := nullInt(log.FirstTokenMs)
	userAgent := nullString(log.UserAgent)
	ipAddress := nullString(log.IPAddress)
	imageSize := nullString(log.ImageSize)
	mediaType := nullString(log.MediaType)
	serviceTier := nullString(log.ServiceTier)
	reasoningEffort := nullString(log.ReasoningEffort)
	inboundEndpoint := nullString(log.InboundEndpoint)
	upstreamEndpoint := nullString(log.UpstreamEndpoint)
	upstreamModel := nullString(log.UpstreamModel)
	sessionID := nullString(log.SessionID)
	stopReason := nullString(log.StopReason)

	var requestIDArg any
	if requestID != "" {
		requestIDArg = requestID
	}

	return usageLogInsertPrepared{
		createdAt:      createdAt,
		requestID:      requestID,
		rateMultiplier: rateMultiplier,
		requestType:    requestType,
		args: []any{
			log.UserID,
			log.APIKeyID,
			log.AccountID,
			requestIDArg,
			sessionID,
			log.Model,
			upstreamModel,
			groupID,
			subscriptionID,
			log.InputTokens,
			log.OutputTokens,
			log.CacheCreationTokens,
			log.CacheReadTokens,
			log.CacheCreation5mTokens,
			log.CacheCreation1hTokens,
			log.InputCost,
			log.OutputCost,
			log.CacheCreationCost,
			log.CacheCreation5mCost,
			log.CacheCreation1hCost,
			log.CacheReadCost,
			log.TotalCost,
			log.ActualCost,
			rateMultiplier,
			log.AccountRateMultiplier,
			log.BillingType,
			requestType,
			log.Stream,
			log.OpenAIWSMode,
			duration,
			firstToken,
			userAgent,
			ipAddress,
			log.ImageCount,
			imageSize,
			mediaType,
			serviceTier,
			reasoningEffort,
			inboundEndpoint,
			upstreamEndpoint,
			log.CacheTTLOverridden,
			createdAt,
			usageLogFactorOrOne(log.ModelRateMultiplier),
			usageLogFactorOrOne(log.AccountPaygDiscountMultiplier),
			usageLogFactorOrOne(log.UserPaygDiscountMultiplier),
			pricingSnapshotJSON(log.PricingSnapshot),
			moderationRefJSON(log.ModerationRef),
			log.MeteredCost,
			smartSwitchTraceJSON(log.SmartSwitch),
			stopReason,
			nullInt16(log.ClientAttestation),
			clientEntrypointJSON(log.ClientEntrypoint),
			nullInt64(log.RequestBodyBytes),
			nullString(log.MarketPricingMode),
			log.ResaleRate,
			log.BuyerCost,
			usageLogDeviceHash(log.DeviceHash),
		},
	}
}

// usageLogDeviceHash: the request's device hash, SQL NULL (never "") when
// absent.
func usageLogDeviceHash(v *string) sql.NullString {
	if v == nil || strings.TrimSpace(*v) == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: strings.TrimSpace(*v), Valid: true}
}

func usageLogFactorOrOne(value *float64) float64 {
	if value == nil {
		return 1
	}
	return *value
}

func usageLogBatchKey(requestID string, apiKeyID int64) string {
	return requestID + "\x1f" + strconv.FormatInt(apiKeyID, 10)
}

func sendUsageLogCreateResult(ch chan usageLogCreateResult, res usageLogCreateResult) {
	if ch == nil {
		return
	}
	select {
	case ch <- res:
	default:
	}
}

func (r *usageLogRepository) bestEffortRecentKey(requestID string, apiKeyID int64) (string, bool) {
	requestID = strings.TrimSpace(requestID)
	if requestID == "" || r == nil || r.bestEffortRecent == nil {
		return "", false
	}
	return usageLogBatchKey(requestID, apiKeyID), true
}

func (r *usageLogRepository) GetByID(ctx context.Context, id int64) (log *service.UsageLog, err error) {
	query := "SELECT " + usageLogSelectColumns + " FROM usage_logs WHERE id = $1"
	rows, err := r.sql.QueryContext(ctx, query, id)
	if err != nil {
		return nil, err
	}
	defer func() {
		// 保持主错误优先；仅在无错误时回传 Close 失败。
		// 同时清空返回值，避免误用不完整结果。
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = closeErr
			log = nil
		}
	}()
	if !rows.Next() {
		if err = rows.Err(); err != nil {
			return nil, err
		}
		return nil, service.ErrUsageLogNotFound
	}
	log, err = scanUsageLog(rows)
	if err != nil {
		return nil, err
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return log, nil
}

func (r *usageLogRepository) ListByUser(ctx context.Context, userID int64, params pagination.PaginationParams) ([]service.UsageLog, *pagination.PaginationResult, error) {
	return r.listUsageLogsWithPagination(ctx, "WHERE user_id = $1", []any{userID}, params)
}

func (r *usageLogRepository) ListByAPIKey(ctx context.Context, apiKeyID int64, params pagination.PaginationParams) ([]service.UsageLog, *pagination.PaginationResult, error) {
	return r.listUsageLogsWithPagination(ctx, "WHERE api_key_id = $1", []any{apiKeyID}, params)
}

// UserStats 用户使用统计
type UserStats struct {
	TotalRequests   int64   `json:"total_requests"`
	TotalTokens     int64   `json:"total_tokens"`
	TotalCost       float64 `json:"total_cost"`
	InputTokens     int64   `json:"input_tokens"`
	OutputTokens    int64   `json:"output_tokens"`
	CacheReadTokens int64   `json:"cache_read_tokens"`
}

func (r *usageLogRepository) GetUserStats(ctx context.Context, userID int64, startTime, endTime time.Time) (*UserStats, error) {
	query := `
		SELECT
			COUNT(*) as total_requests,
			COALESCE(SUM(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens), 0) as total_tokens,
			COALESCE(SUM(actual_cost), 0) as total_cost,
			COALESCE(SUM(input_tokens), 0) as input_tokens,
			COALESCE(SUM(output_tokens), 0) as output_tokens,
			COALESCE(SUM(cache_read_tokens), 0) as cache_read_tokens
		FROM usage_logs
		WHERE user_id = $1 AND created_at >= $2 AND created_at < $3
	`

	stats := &UserStats{}
	if err := scanSingleRow(
		ctx,
		r.sql,
		query,
		[]any{userID, startTime, endTime},
		&stats.TotalRequests,
		&stats.TotalTokens,
		&stats.TotalCost,
		&stats.InputTokens,
		&stats.OutputTokens,
		&stats.CacheReadTokens,
	); err != nil {
		return nil, err
	}
	return stats, nil
}

// DashboardStats 仪表盘统计
type DashboardStats = usagestats.DashboardStats

func (r *usageLogRepository) GetDashboardStats(ctx context.Context) (*DashboardStats, error) {
	stats := &DashboardStats{}
	now := timezone.Now()
	todayStart := timezone.Today()

	if err := r.fillDashboardEntityStats(ctx, stats, todayStart, now); err != nil {
		return nil, err
	}
	// The pre-aggregated buckets are hosted-inclusive; the admin dashboard
	// shows platform figures, so hosted rows are subtracted on read. The
	// watermark is read before the buckets on purpose.
	watermark, err := r.dashboardAggregationWatermark(ctx)
	if err != nil {
		return nil, err
	}
	totalDurationMs, err := r.fillDashboardUsageStatsAggregated(ctx, stats, todayStart, now)
	if err != nil {
		return nil, err
	}
	if err := r.applyDashboardHostedStatsAggregated(ctx, stats, todayStart, watermark, totalDurationMs); err != nil {
		return nil, err
	}

	rpm, tpm, perfErr := r.getPerformanceStats(ctx, 0)
	if perfErr != nil {
		return nil, perfErr
	}
	stats.Rpm = rpm
	stats.Tpm = tpm

	return stats, nil
}

func (r *usageLogRepository) GetDashboardStatsWithRange(ctx context.Context, start, end time.Time) (*DashboardStats, error) {
	startUTC := start.UTC()
	endUTC := end.UTC()
	if !endUTC.After(startUTC) {
		return nil, errors.New("统计时间范围无效")
	}

	stats := &DashboardStats{}
	now := timezone.Now()
	todayStart := timezone.Today()

	if err := r.fillDashboardEntityStats(ctx, stats, todayStart, now); err != nil {
		return nil, err
	}
	if err := r.fillDashboardUsageStatsFromUsageLogs(ctx, stats, startUTC, endUTC, todayStart, now); err != nil {
		return nil, err
	}

	rpm, tpm, err := r.getPerformanceStats(ctx, 0)
	if err != nil {
		return nil, err
	}
	stats.Rpm = rpm
	stats.Tpm = tpm

	return stats, nil
}

func (r *usageLogRepository) fillDashboardEntityStats(ctx context.Context, stats *DashboardStats, todayUTC, now time.Time) error {
	userStatsQuery := `
		SELECT
			COUNT(*) as total_users,
			COUNT(CASE WHEN created_at >= $1 THEN 1 END) as today_new_users
		FROM users
		WHERE deleted_at IS NULL
	`
	if err := scanSingleRow(
		ctx,
		r.sql,
		userStatsQuery,
		[]any{todayUTC},
		&stats.TotalUsers,
		&stats.TodayNewUsers,
	); err != nil {
		return err
	}

	apiKeyStatsQuery := `
		SELECT
			COUNT(*) as total_api_keys,
			COUNT(CASE WHEN status = $1 THEN 1 END) as active_api_keys
		FROM api_keys
		WHERE deleted_at IS NULL
	`
	if err := scanSingleRow(
		ctx,
		r.sql,
		apiKeyStatsQuery,
		[]any{service.StatusActive},
		&stats.TotalAPIKeys,
		&stats.ActiveAPIKeys,
	); err != nil {
		return err
	}

	accountStatsQuery := `
		SELECT
			COUNT(*) as total_accounts,
			COUNT(CASE WHEN status = $1 AND schedulable = true THEN 1 END) as normal_accounts,
			COUNT(CASE WHEN status = $2 THEN 1 END) as error_accounts,
			COUNT(CASE WHEN rate_limited_at IS NOT NULL AND rate_limit_reset_at > $3 THEN 1 END) as ratelimit_accounts,
			COUNT(CASE WHEN overload_until IS NOT NULL AND overload_until > $4 THEN 1 END) as overload_accounts
		FROM accounts
		WHERE deleted_at IS NULL
	`
	if err := scanSingleRow(
		ctx,
		r.sql,
		accountStatsQuery,
		[]any{service.StatusActive, service.StatusError, now, now},
		&stats.TotalAccounts,
		&stats.NormalAccounts,
		&stats.ErrorAccounts,
		&stats.RateLimitAccounts,
		&stats.OverloadAccounts,
	); err != nil {
		return err
	}

	return nil
}

// fillDashboardUsageStatsAggregated reads the hosted-inclusive bucket totals
// and returns the total duration so the caller can derive the average after
// subtracting hosted rows.
func (r *usageLogRepository) fillDashboardUsageStatsAggregated(ctx context.Context, stats *DashboardStats, todayUTC, now time.Time) (int64, error) {
	totalStatsQuery := `
		SELECT
			COALESCE(SUM(total_requests), 0) as total_requests,
			COALESCE(SUM(input_tokens), 0) as total_input_tokens,
			COALESCE(SUM(output_tokens), 0) as total_output_tokens,
			COALESCE(SUM(cache_creation_tokens), 0) as total_cache_creation_tokens,
			COALESCE(SUM(cache_read_tokens), 0) as total_cache_read_tokens,
			COALESCE(SUM(total_cost), 0) as total_cost,
			COALESCE(SUM(actual_cost), 0) as total_actual_cost,
			COALESCE(SUM(total_duration_ms), 0) as total_duration_ms
		FROM usage_dashboard_daily
	`
	var totalDurationMs int64
	if err := scanSingleRow(
		ctx,
		r.sql,
		totalStatsQuery,
		nil,
		&stats.TotalRequests,
		&stats.TotalInputTokens,
		&stats.TotalOutputTokens,
		&stats.TotalCacheCreationTokens,
		&stats.TotalCacheReadTokens,
		&stats.TotalCost,
		&stats.TotalActualCost,
		&totalDurationMs,
	); err != nil {
		return 0, err
	}

	todayStatsQuery := `
		SELECT
			total_requests as today_requests,
			input_tokens as today_input_tokens,
			output_tokens as today_output_tokens,
			cache_creation_tokens as today_cache_creation_tokens,
			cache_read_tokens as today_cache_read_tokens,
			total_cost as today_cost,
			actual_cost as today_actual_cost,
			active_users as active_users
		FROM usage_dashboard_daily
		WHERE bucket_date = $1::date
	`
	if err := scanSingleRow(
		ctx,
		r.sql,
		todayStatsQuery,
		[]any{todayUTC},
		&stats.TodayRequests,
		&stats.TodayInputTokens,
		&stats.TodayOutputTokens,
		&stats.TodayCacheCreationTokens,
		&stats.TodayCacheReadTokens,
		&stats.TodayCost,
		&stats.TodayActualCost,
		&stats.ActiveUsers,
	); err != nil {
		if err != sql.ErrNoRows {
			return 0, err
		}
	}

	hourlyActiveQuery := `
		SELECT active_users
		FROM usage_dashboard_hourly
		WHERE bucket_start = $1
	`
	hourStart := now.In(timezone.Location()).Truncate(time.Hour)
	if err := scanSingleRow(ctx, r.sql, hourlyActiveQuery, []any{hourStart}, &stats.HourlyActiveUsers); err != nil {
		if err != sql.ErrNoRows {
			return 0, err
		}
	}

	return totalDurationMs, nil
}

// fillDashboardUsageStatsFromUsageLogs computes platform totals (hosted rows
// excluded) and the separate hosted line in a single scan of the range.
func (r *usageLogRepository) fillDashboardUsageStatsFromUsageLogs(ctx context.Context, stats *DashboardStats, startUTC, endUTC, todayUTC, now time.Time) error {
	todayEnd := todayUTC.Add(24 * time.Hour)
	combinedStatsQuery := `
		WITH scoped AS (
			SELECT
				created_at,
				input_tokens,
				output_tokens,
				cache_creation_tokens,
				cache_read_tokens,
				total_cost,
				actual_cost,
				metered_cost,
				COALESCE(duration_ms, 0) AS duration_ms
			FROM usage_logs
			WHERE created_at >= LEAST($1::timestamptz, $3::timestamptz)
				AND created_at < GREATEST($2::timestamptz, $4::timestamptz)
		)
		SELECT
			COUNT(*) FILTER (WHERE created_at >= $1::timestamptz AND created_at < $2::timestamptz AND metered_cost IS NULL) AS total_requests,
			COALESCE(SUM(input_tokens) FILTER (WHERE created_at >= $1::timestamptz AND created_at < $2::timestamptz AND metered_cost IS NULL), 0) AS total_input_tokens,
			COALESCE(SUM(output_tokens) FILTER (WHERE created_at >= $1::timestamptz AND created_at < $2::timestamptz AND metered_cost IS NULL), 0) AS total_output_tokens,
			COALESCE(SUM(cache_creation_tokens) FILTER (WHERE created_at >= $1::timestamptz AND created_at < $2::timestamptz AND metered_cost IS NULL), 0) AS total_cache_creation_tokens,
			COALESCE(SUM(cache_read_tokens) FILTER (WHERE created_at >= $1::timestamptz AND created_at < $2::timestamptz AND metered_cost IS NULL), 0) AS total_cache_read_tokens,
			COALESCE(SUM(total_cost) FILTER (WHERE created_at >= $1::timestamptz AND created_at < $2::timestamptz AND metered_cost IS NULL), 0) AS total_cost,
			COALESCE(SUM(actual_cost) FILTER (WHERE created_at >= $1::timestamptz AND created_at < $2::timestamptz AND metered_cost IS NULL), 0) AS total_actual_cost,
			COALESCE(SUM(duration_ms) FILTER (WHERE created_at >= $1::timestamptz AND created_at < $2::timestamptz AND metered_cost IS NULL), 0) AS total_duration_ms,
			COUNT(*) FILTER (WHERE created_at >= $3::timestamptz AND created_at < $4::timestamptz AND metered_cost IS NULL) AS today_requests,
			COALESCE(SUM(input_tokens) FILTER (WHERE created_at >= $3::timestamptz AND created_at < $4::timestamptz AND metered_cost IS NULL), 0) AS today_input_tokens,
			COALESCE(SUM(output_tokens) FILTER (WHERE created_at >= $3::timestamptz AND created_at < $4::timestamptz AND metered_cost IS NULL), 0) AS today_output_tokens,
			COALESCE(SUM(cache_creation_tokens) FILTER (WHERE created_at >= $3::timestamptz AND created_at < $4::timestamptz AND metered_cost IS NULL), 0) AS today_cache_creation_tokens,
			COALESCE(SUM(cache_read_tokens) FILTER (WHERE created_at >= $3::timestamptz AND created_at < $4::timestamptz AND metered_cost IS NULL), 0) AS today_cache_read_tokens,
			COALESCE(SUM(total_cost) FILTER (WHERE created_at >= $3::timestamptz AND created_at < $4::timestamptz AND metered_cost IS NULL), 0) AS today_cost,
			COALESCE(SUM(actual_cost) FILTER (WHERE created_at >= $3::timestamptz AND created_at < $4::timestamptz AND metered_cost IS NULL), 0) AS today_actual_cost,
			COUNT(*) FILTER (WHERE created_at >= $1::timestamptz AND created_at < $2::timestamptz AND metered_cost IS NOT NULL) AS hosted_total_requests,
			COALESCE(SUM(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens) FILTER (WHERE created_at >= $1::timestamptz AND created_at < $2::timestamptz AND metered_cost IS NOT NULL), 0) AS hosted_total_tokens,
			COALESCE(SUM(metered_cost) FILTER (WHERE created_at >= $1::timestamptz AND created_at < $2::timestamptz), 0) AS hosted_total_metered_cost,
			COUNT(*) FILTER (WHERE created_at >= $3::timestamptz AND created_at < $4::timestamptz AND metered_cost IS NOT NULL) AS hosted_today_requests,
			COALESCE(SUM(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens) FILTER (WHERE created_at >= $3::timestamptz AND created_at < $4::timestamptz AND metered_cost IS NOT NULL), 0) AS hosted_today_tokens,
			COALESCE(SUM(metered_cost) FILTER (WHERE created_at >= $3::timestamptz AND created_at < $4::timestamptz), 0) AS hosted_today_metered_cost,
			COALESCE(SUM(actual_cost) FILTER (WHERE created_at >= $1::timestamptz AND created_at < $2::timestamptz AND metered_cost IS NOT NULL), 0) AS hosted_total_service_fee,
			COALESCE(SUM(actual_cost) FILTER (WHERE created_at >= $3::timestamptz AND created_at < $4::timestamptz AND metered_cost IS NOT NULL), 0) AS hosted_today_service_fee
		FROM scoped
	`
	var totalDurationMs int64
	if err := scanSingleRow(
		ctx,
		r.sql,
		combinedStatsQuery,
		[]any{startUTC, endUTC, todayUTC, todayEnd},
		&stats.TotalRequests,
		&stats.TotalInputTokens,
		&stats.TotalOutputTokens,
		&stats.TotalCacheCreationTokens,
		&stats.TotalCacheReadTokens,
		&stats.TotalCost,
		&stats.TotalActualCost,
		&totalDurationMs,
		&stats.TodayRequests,
		&stats.TodayInputTokens,
		&stats.TodayOutputTokens,
		&stats.TodayCacheCreationTokens,
		&stats.TodayCacheReadTokens,
		&stats.TodayCost,
		&stats.TodayActualCost,
		&stats.HostedTotalRequests,
		&stats.HostedTotalTokens,
		&stats.HostedTotalMeteredCost,
		&stats.HostedTodayRequests,
		&stats.HostedTodayTokens,
		&stats.HostedTodayMeteredCost,
		&stats.HostedTotalServiceFee,
		&stats.HostedTodayServiceFee,
	); err != nil {
		return err
	}
	stats.TotalTokens = stats.TotalInputTokens + stats.TotalOutputTokens + stats.TotalCacheCreationTokens + stats.TotalCacheReadTokens
	if stats.TotalRequests > 0 {
		stats.AverageDurationMs = float64(totalDurationMs) / float64(stats.TotalRequests)
	}

	stats.TodayTokens = stats.TodayInputTokens + stats.TodayOutputTokens + stats.TodayCacheCreationTokens + stats.TodayCacheReadTokens

	hourStart := now.UTC().Truncate(time.Hour)
	hourEnd := hourStart.Add(time.Hour)
	activeUsersQuery := `
		WITH scoped AS (
			SELECT user_id, created_at
			FROM usage_logs
			WHERE created_at >= LEAST($1::timestamptz, $3::timestamptz)
				AND created_at < GREATEST($2::timestamptz, $4::timestamptz)
		)
		SELECT
			COUNT(DISTINCT CASE WHEN created_at >= $1::timestamptz AND created_at < $2::timestamptz THEN user_id END) AS active_users,
			COUNT(DISTINCT CASE WHEN created_at >= $3::timestamptz AND created_at < $4::timestamptz THEN user_id END) AS hourly_active_users
		FROM scoped
	`
	if err := scanSingleRow(ctx, r.sql, activeUsersQuery, []any{todayUTC, todayEnd, hourStart, hourEnd}, &stats.ActiveUsers, &stats.HourlyActiveUsers); err != nil {
		return err
	}

	return nil
}

func (r *usageLogRepository) ListByAccount(ctx context.Context, accountID int64, params pagination.PaginationParams) ([]service.UsageLog, *pagination.PaginationResult, error) {
	return r.listUsageLogsWithPagination(ctx, "WHERE account_id = $1", []any{accountID}, params)
}

func (r *usageLogRepository) ListByUserAndTimeRange(ctx context.Context, userID int64, startTime, endTime time.Time) ([]service.UsageLog, *pagination.PaginationResult, error) {
	query := "SELECT " + usageLogSelectColumns + " FROM usage_logs WHERE user_id = $1 AND created_at >= $2 AND created_at < $3 ORDER BY id DESC LIMIT 10000"
	logs, err := r.queryUsageLogs(ctx, query, userID, startTime, endTime)
	return logs, nil, err
}

// GetUserStatsAggregated returns aggregated usage statistics for a user using database-level aggregation
func (r *usageLogRepository) GetUserStatsAggregated(ctx context.Context, userID int64, startTime, endTime time.Time) (*usagestats.UsageStats, error) {
	return r.GetUserStatsAggregatedWithFilters(ctx, userID, 0, 0, startTime, endTime)
}

// GetUserStatsAggregatedWithFilters aggregates one user's usage, optionally
// narrowed to one of the user's API keys and/or one final (actual) group.
func (r *usageLogRepository) GetUserStatsAggregatedWithFilters(ctx context.Context, userID, apiKeyID, groupID int64, startTime, endTime time.Time) (*usagestats.UsageStats, error) {
	query := `
		SELECT
			COUNT(*) as total_requests,
			COALESCE(SUM(input_tokens), 0) as total_input_tokens,
			COALESCE(SUM(output_tokens), 0) as total_output_tokens,
			COALESCE(SUM(cache_creation_tokens), 0) as total_cache_creation_tokens,
			COALESCE(SUM(cache_read_tokens), 0) as total_cache_read_tokens,
			COALESCE(SUM(cache_creation_tokens + cache_read_tokens), 0) as total_cache_tokens,
			COALESCE(SUM(total_cost), 0) as total_cost,
			COALESCE(SUM(actual_cost), 0) as total_actual_cost,
			COALESCE(SUM(actual_cost) FILTER (WHERE billing_type = 0), 0) as total_balance_cost,
			COALESCE(SUM(actual_cost) FILTER (WHERE billing_type = 1), 0) as total_subscription_cost,
			COALESCE(SUM(actual_cost) FILTER (WHERE billing_type IS NULL OR billing_type NOT IN (0, 1)), 0) as total_unclassified_cost,
			COALESCE(AVG(COALESCE(duration_ms, 0)), 0) as avg_duration_ms,
			SUM(metered_cost) as total_metered_cost
		FROM usage_logs
		WHERE user_id = $1 AND created_at >= $2 AND created_at < $3`
	args := []any{userID, startTime, endTime}
	if apiKeyID > 0 {
		args = append(args, apiKeyID)
		query += fmt.Sprintf(" AND api_key_id = $%d", len(args))
	}
	if groupID > 0 {
		args = append(args, groupID)
		query += fmt.Sprintf(" AND group_id = $%d", len(args))
	}

	var stats usagestats.UsageStats
	var meteredCost sql.NullFloat64
	if err := scanSingleRow(
		ctx,
		r.sql,
		query,
		args,
		&stats.TotalRequests,
		&stats.TotalInputTokens,
		&stats.TotalOutputTokens,
		&stats.TotalCacheCreationTokens,
		&stats.TotalCacheReadTokens,
		&stats.TotalCacheTokens,
		&stats.TotalCost,
		&stats.TotalActualCost,
		&stats.TotalBalanceCost,
		&stats.TotalSubscriptionCost,
		&stats.TotalUnclassifiedCost,
		&stats.AverageDurationMs,
		&meteredCost,
	); err != nil {
		return nil, err
	}
	if meteredCost.Valid {
		stats.TotalMeteredCost = &meteredCost.Float64
	}
	stats.TotalTokens = stats.TotalInputTokens + stats.TotalOutputTokens + stats.TotalCacheTokens
	return &stats, nil
}

// GetAPIKeyStatsAggregated returns aggregated usage statistics for an API key using database-level aggregation
func (r *usageLogRepository) GetAPIKeyStatsAggregated(ctx context.Context, apiKeyID int64, startTime, endTime time.Time) (*usagestats.UsageStats, error) {
	query := `
		SELECT
			COUNT(*) as total_requests,
			COALESCE(SUM(input_tokens), 0) as total_input_tokens,
			COALESCE(SUM(output_tokens), 0) as total_output_tokens,
			COALESCE(SUM(cache_creation_tokens), 0) as total_cache_creation_tokens,
			COALESCE(SUM(cache_read_tokens), 0) as total_cache_read_tokens,
			COALESCE(SUM(cache_creation_tokens + cache_read_tokens), 0) as total_cache_tokens,
			COALESCE(SUM(total_cost), 0) as total_cost,
			COALESCE(SUM(actual_cost), 0) as total_actual_cost,
			COALESCE(SUM(actual_cost) FILTER (WHERE billing_type = 0), 0) as total_balance_cost,
			COALESCE(SUM(actual_cost) FILTER (WHERE billing_type = 1), 0) as total_subscription_cost,
			COALESCE(SUM(actual_cost) FILTER (WHERE billing_type IS NULL OR billing_type NOT IN (0, 1)), 0) as total_unclassified_cost,
			COALESCE(AVG(COALESCE(duration_ms, 0)), 0) as avg_duration_ms,
			SUM(metered_cost) as total_metered_cost
		FROM usage_logs
		WHERE api_key_id = $1 AND created_at >= $2 AND created_at < $3
	`

	var stats usagestats.UsageStats
	var meteredCost sql.NullFloat64
	if err := scanSingleRow(
		ctx,
		r.sql,
		query,
		[]any{apiKeyID, startTime, endTime},
		&stats.TotalRequests,
		&stats.TotalInputTokens,
		&stats.TotalOutputTokens,
		&stats.TotalCacheCreationTokens,
		&stats.TotalCacheReadTokens,
		&stats.TotalCacheTokens,
		&stats.TotalCost,
		&stats.TotalActualCost,
		&stats.TotalBalanceCost,
		&stats.TotalSubscriptionCost,
		&stats.TotalUnclassifiedCost,
		&stats.AverageDurationMs,
		&meteredCost,
	); err != nil {
		return nil, err
	}
	if meteredCost.Valid {
		stats.TotalMeteredCost = &meteredCost.Float64
	}
	stats.TotalTokens = stats.TotalInputTokens + stats.TotalOutputTokens + stats.TotalCacheTokens
	return &stats, nil
}

// GetAccountStatsAggregated 使用 SQL 聚合统计账号使用数据
//
// 性能优化说明：
// 原实现先查询所有日志记录，再在应用层循环计算统计值：
// 1. 需要传输大量数据到应用层
// 2. 应用层循环计算增加 CPU 和内存开销
//
// 新实现使用 SQL 聚合函数：
// 1. 在数据库层完成 COUNT/SUM/AVG 计算
// 2. 只返回单行聚合结果，大幅减少数据传输量
// 3. 利用数据库索引优化聚合查询性能
func (r *usageLogRepository) GetAccountStatsAggregated(ctx context.Context, accountID int64, startTime, endTime time.Time) (*usagestats.UsageStats, error) {
	query := `
		SELECT
			COUNT(*) as total_requests,
			COALESCE(SUM(input_tokens), 0) as total_input_tokens,
			COALESCE(SUM(output_tokens), 0) as total_output_tokens,
			COALESCE(SUM(cache_creation_tokens), 0) as total_cache_creation_tokens,
			COALESCE(SUM(cache_read_tokens), 0) as total_cache_read_tokens,
			COALESCE(SUM(cache_creation_tokens + cache_read_tokens), 0) as total_cache_tokens,
			COALESCE(SUM(total_cost), 0) as total_cost,
			COALESCE(SUM(actual_cost), 0) as total_actual_cost,
			COALESCE(SUM(actual_cost) FILTER (WHERE billing_type = 0), 0) as total_balance_cost,
			COALESCE(SUM(actual_cost) FILTER (WHERE billing_type = 1), 0) as total_subscription_cost,
			COALESCE(SUM(actual_cost) FILTER (WHERE billing_type IS NULL OR billing_type NOT IN (0, 1)), 0) as total_unclassified_cost,
			COALESCE(AVG(COALESCE(duration_ms, 0)), 0) as avg_duration_ms
		FROM usage_logs
		WHERE account_id = $1 AND created_at >= $2 AND created_at < $3
	`

	var stats usagestats.UsageStats
	if err := scanSingleRow(
		ctx,
		r.sql,
		query,
		[]any{accountID, startTime, endTime},
		&stats.TotalRequests,
		&stats.TotalInputTokens,
		&stats.TotalOutputTokens,
		&stats.TotalCacheCreationTokens,
		&stats.TotalCacheReadTokens,
		&stats.TotalCacheTokens,
		&stats.TotalCost,
		&stats.TotalActualCost,
		&stats.TotalBalanceCost,
		&stats.TotalSubscriptionCost,
		&stats.TotalUnclassifiedCost,
		&stats.AverageDurationMs,
	); err != nil {
		return nil, err
	}
	stats.TotalTokens = stats.TotalInputTokens + stats.TotalOutputTokens + stats.TotalCacheTokens
	return &stats, nil
}

// GetModelStatsAggregated 使用 SQL 聚合统计模型使用数据
// 性能优化：数据库层聚合计算，避免应用层循环统计
func (r *usageLogRepository) GetModelStatsAggregated(ctx context.Context, modelName string, startTime, endTime time.Time) (*usagestats.UsageStats, error) {
	query := `
		SELECT
			COUNT(*) as total_requests,
			COALESCE(SUM(input_tokens), 0) as total_input_tokens,
			COALESCE(SUM(output_tokens), 0) as total_output_tokens,
			COALESCE(SUM(cache_creation_tokens), 0) as total_cache_creation_tokens,
			COALESCE(SUM(cache_read_tokens), 0) as total_cache_read_tokens,
			COALESCE(SUM(cache_creation_tokens + cache_read_tokens), 0) as total_cache_tokens,
			COALESCE(SUM(total_cost), 0) as total_cost,
			COALESCE(SUM(actual_cost), 0) as total_actual_cost,
			COALESCE(SUM(actual_cost) FILTER (WHERE billing_type = 0), 0) as total_balance_cost,
			COALESCE(SUM(actual_cost) FILTER (WHERE billing_type = 1), 0) as total_subscription_cost,
			COALESCE(SUM(actual_cost) FILTER (WHERE billing_type IS NULL OR billing_type NOT IN (0, 1)), 0) as total_unclassified_cost,
			COALESCE(AVG(COALESCE(duration_ms, 0)), 0) as avg_duration_ms
		FROM usage_logs
		WHERE model = $1 AND created_at >= $2 AND created_at < $3
	`

	var stats usagestats.UsageStats
	if err := scanSingleRow(
		ctx,
		r.sql,
		query,
		[]any{modelName, startTime, endTime},
		&stats.TotalRequests,
		&stats.TotalInputTokens,
		&stats.TotalOutputTokens,
		&stats.TotalCacheCreationTokens,
		&stats.TotalCacheReadTokens,
		&stats.TotalCacheTokens,
		&stats.TotalCost,
		&stats.TotalActualCost,
		&stats.TotalBalanceCost,
		&stats.TotalSubscriptionCost,
		&stats.TotalUnclassifiedCost,
		&stats.AverageDurationMs,
	); err != nil {
		return nil, err
	}
	stats.TotalTokens = stats.TotalInputTokens + stats.TotalOutputTokens + stats.TotalCacheTokens
	return &stats, nil
}

// GetDailyStatsAggregated 使用 SQL 聚合统计用户的每日使用数据
// 性能优化：使用 GROUP BY 在数据库层按日期分组聚合，避免应用层循环分组统计
func (r *usageLogRepository) GetDailyStatsAggregated(ctx context.Context, userID int64, startTime, endTime time.Time) (result []map[string]any, err error) {
	tzName := resolveUsageStatsTimezone()
	query := `
		SELECT
			-- 使用应用时区分组，避免数据库会话时区导致日边界偏移。
			TO_CHAR(created_at AT TIME ZONE $4, 'YYYY-MM-DD') as date,
			COUNT(*) as total_requests,
			COALESCE(SUM(input_tokens), 0) as total_input_tokens,
			COALESCE(SUM(output_tokens), 0) as total_output_tokens,
			COALESCE(SUM(cache_creation_tokens + cache_read_tokens), 0) as total_cache_tokens,
			COALESCE(SUM(total_cost), 0) as total_cost,
			COALESCE(SUM(actual_cost), 0) as total_actual_cost,
			COALESCE(AVG(COALESCE(duration_ms, 0)), 0) as avg_duration_ms
		FROM usage_logs
		WHERE user_id = $1 AND created_at >= $2 AND created_at < $3
		GROUP BY 1
		ORDER BY 1
	`

	rows, err := r.sql.QueryContext(ctx, query, userID, startTime, endTime, tzName)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = closeErr
			result = nil
		}
	}()

	result = make([]map[string]any, 0)
	for rows.Next() {
		var (
			date              string
			totalRequests     int64
			totalInputTokens  int64
			totalOutputTokens int64
			totalCacheTokens  int64
			totalCost         float64
			totalActualCost   float64
			avgDurationMs     float64
		)
		if err = rows.Scan(
			&date,
			&totalRequests,
			&totalInputTokens,
			&totalOutputTokens,
			&totalCacheTokens,
			&totalCost,
			&totalActualCost,
			&avgDurationMs,
		); err != nil {
			return nil, err
		}
		result = append(result, map[string]any{
			"date":                date,
			"total_requests":      totalRequests,
			"total_input_tokens":  totalInputTokens,
			"total_output_tokens": totalOutputTokens,
			"total_cache_tokens":  totalCacheTokens,
			"total_tokens":        totalInputTokens + totalOutputTokens + totalCacheTokens,
			"total_cost":          totalCost,
			"total_actual_cost":   totalActualCost,
			"average_duration_ms": avgDurationMs,
		})
	}

	if err = rows.Err(); err != nil {
		return nil, err
	}

	return result, nil
}

// resolveUsageStatsTimezone 获取用于 SQL 分组的时区名称。
// 优先使用应用初始化的时区，其次尝试读取 TZ 环境变量，最后回落为 UTC。
func resolveUsageStatsTimezone() string {
	tzName := timezone.Name()
	if tzName != "" && tzName != "Local" {
		return tzName
	}
	if envTZ := strings.TrimSpace(os.Getenv("TZ")); envTZ != "" {
		return envTZ
	}
	return "UTC"
}

func (r *usageLogRepository) ListByAPIKeyAndTimeRange(ctx context.Context, apiKeyID int64, startTime, endTime time.Time) ([]service.UsageLog, *pagination.PaginationResult, error) {
	query := "SELECT " + usageLogSelectColumns + " FROM usage_logs WHERE api_key_id = $1 AND created_at >= $2 AND created_at < $3 ORDER BY id DESC LIMIT 10000"
	logs, err := r.queryUsageLogs(ctx, query, apiKeyID, startTime, endTime)
	return logs, nil, err
}

func (r *usageLogRepository) ListByAccountAndTimeRange(ctx context.Context, accountID int64, startTime, endTime time.Time) ([]service.UsageLog, *pagination.PaginationResult, error) {
	query := "SELECT " + usageLogSelectColumns + " FROM usage_logs WHERE account_id = $1 AND created_at >= $2 AND created_at < $3 ORDER BY id DESC LIMIT 10000"
	logs, err := r.queryUsageLogs(ctx, query, accountID, startTime, endTime)
	return logs, nil, err
}

func (r *usageLogRepository) ListByModelAndTimeRange(ctx context.Context, modelName string, startTime, endTime time.Time) ([]service.UsageLog, *pagination.PaginationResult, error) {
	query := "SELECT " + usageLogSelectColumns + " FROM usage_logs WHERE model = $1 AND created_at >= $2 AND created_at < $3 ORDER BY id DESC LIMIT 10000"
	logs, err := r.queryUsageLogs(ctx, query, modelName, startTime, endTime)
	return logs, nil, err
}

func (r *usageLogRepository) Delete(ctx context.Context, id int64) error {
	_, err := r.sql.ExecContext(ctx, "DELETE FROM usage_logs WHERE id = $1", id)
	return err
}

// accountStatsSQL aggregates account stats in two steps: rows are first
// grouped by (keyColumns, group_id) on usage_logs alone, then joined to groups
// so subscription consumption can be priced with each group's current
// statistics-only revenue rate. Only the per-group partials touch the join.
// Subscription rows are billing_type = 1 by history, regardless of the group's
// current type; hosted rows (metered_cost set) carry no subscription charge.
// Rows whose group has no rate (or no group at all) count as unpriced.
func accountStatsSQL(keyColumn, where string) string {
	outerKey, innerKey, groupBy := "", "", ""
	if keyColumn != "" {
		outerKey, innerKey = "s."+keyColumn+", ", keyColumn+", "
		groupBy = "GROUP BY s." + keyColumn
	}
	return `
		SELECT
			` + outerKey + `
			COALESCE(SUM(s.requests), 0)::bigint as requests,
			COALESCE(SUM(s.tokens), 0)::bigint as tokens,
			COALESCE(SUM(s.cost), 0) as cost,
			COALESCE(SUM(s.standard_cost), 0) as standard_cost,
			COALESCE(SUM(s.user_cost), 0) as user_cost,
			COALESCE(SUM(s.hosted_requests), 0)::bigint as hosted_requests,
			COALESCE(SUM(s.hosted_cost), 0) as hosted_cost,
			COALESCE(SUM(s.subscription_cost * g.subscription_revenue_rate), 0) as subscription_revenue,
			COALESCE(SUM(s.subscription_cost) FILTER (WHERE g.subscription_revenue_rate IS NULL), 0) as subscription_revenue_unpriced_cost,
			COALESCE(SUM(s.balance_cost), 0) as balance_cost,
			COALESCE(SUM(s.subscription_cost), 0) as subscription_cost,
			COALESCE(SUM(s.unclassified_cost), 0) as unclassified_cost
		FROM (
			SELECT
				` + innerKey + `group_id,
				COUNT(*) as requests,
				SUM(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens) as tokens,
				SUM(total_cost * COALESCE(account_rate_multiplier, 1)) as cost,
				SUM(total_cost) as standard_cost,
				SUM(actual_cost) as user_cost,
				COUNT(*) FILTER (WHERE metered_cost IS NOT NULL) as hosted_requests,
				SUM(metered_cost) as hosted_cost,
				SUM(actual_cost) FILTER (WHERE billing_type = 1 AND metered_cost IS NULL) as subscription_cost,
				SUM(actual_cost) FILTER (WHERE billing_type = 0) as balance_cost, -- includes hosted service fees (zero for free hosted groups)
				SUM(actual_cost) FILTER (WHERE (billing_type IS NULL OR billing_type NOT IN (0, 1)) AND metered_cost IS NULL) as unclassified_cost
			FROM usage_logs
			` + where + `
			GROUP BY ` + innerKey + `group_id
		) s
		LEFT JOIN groups g ON g.id = s.group_id
		` + groupBy
}

func accountStatsScanTargets(stats *usagestats.AccountStats) []any {
	return []any{
		&stats.Requests,
		&stats.Tokens,
		&stats.Cost,
		&stats.StandardCost,
		&stats.UserCost,
		&stats.HostedRequests,
		&stats.HostedCost,
		&stats.SubscriptionRevenue,
		&stats.SubscriptionRevenueUnpricedCost,
		&stats.BalanceCost,
		&stats.SubscriptionCost,
		&stats.UnclassifiedCost,
	}
}

// GetAccountTodayStats 获取账号今日统计
func (r *usageLogRepository) GetAccountTodayStats(ctx context.Context, accountID int64) (*usagestats.AccountStats, error) {
	return r.GetAccountWindowStats(ctx, accountID, timezone.Today())
}

// GetAccountWindowStats 获取账号时间窗口内的统计
func (r *usageLogRepository) GetAccountWindowStats(ctx context.Context, accountID int64, startTime time.Time) (*usagestats.AccountStats, error) {
	query := accountStatsSQL("", "WHERE account_id = $1 AND created_at >= $2")
	stats := &usagestats.AccountStats{}
	if err := scanSingleRow(ctx, r.sql, query, []any{accountID, startTime}, accountStatsScanTargets(stats)...); err != nil {
		return nil, err
	}
	return stats, nil
}

// GetAccountWindowStatsBatch 批量获取同一窗口起点下多个账号的统计数据。
// 返回 map[accountID]*AccountStats，未命中的账号会返回零值统计，便于上层直接复用。
func (r *usageLogRepository) GetAccountWindowStatsBatch(ctx context.Context, accountIDs []int64, startTime time.Time) (map[int64]*usagestats.AccountStats, error) {
	result := make(map[int64]*usagestats.AccountStats, len(accountIDs))
	if len(accountIDs) == 0 {
		return result, nil
	}

	query := accountStatsSQL("account_id", "WHERE account_id = ANY($1) AND created_at >= $2")
	rows, err := r.sql.QueryContext(ctx, query, pq.Array(accountIDs), startTime)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var accountID int64
		stats := &usagestats.AccountStats{}
		if err := rows.Scan(append([]any{&accountID}, accountStatsScanTargets(stats)...)...); err != nil {
			return nil, err
		}
		result[accountID] = stats
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	for _, accountID := range accountIDs {
		if _, ok := result[accountID]; !ok {
			result[accountID] = &usagestats.AccountStats{}
		}
	}
	return result, nil
}

// GetAccountWindowCosts sums usage_logs.total_cost (standard price, all users)
// for many (account, window) pairs in one statement. Each query yields the cost
// in [Start, End) and in [Start, SampleEnd); results keep the query order and
// windows without rows report zeros. The LATERAL subquery lets every pair use
// the (account_id, created_at) index.
func (r *usageLogRepository) GetAccountWindowCosts(ctx context.Context, queries []service.AccountWindowCostQuery) ([]service.AccountWindowCost, error) {
	result := make([]service.AccountWindowCost, len(queries))
	if len(queries) == 0 {
		return result, nil
	}
	accountIDs := make([]int64, len(queries))
	starts := make([]string, len(queries))
	sampleEnds := make([]string, len(queries))
	ends := make([]string, len(queries))
	for i, q := range queries {
		accountIDs[i] = q.AccountID
		starts[i] = q.Start.UTC().Format(time.RFC3339Nano)
		sampleEnds[i] = q.SampleEnd.UTC().Format(time.RFC3339Nano)
		ends[i] = q.End.UTC().Format(time.RFC3339Nano)
	}
	query := `
		SELECT q.ord, c.used_cost, c.sampled_cost
		FROM unnest($1::bigint[], $2::timestamptz[], $3::timestamptz[], $4::timestamptz[])
			WITH ORDINALITY AS q(account_id, start_at, sample_end, end_at, ord)
		CROSS JOIN LATERAL (
			SELECT
				COALESCE(SUM(ul.total_cost), 0) AS used_cost,
				COALESCE(SUM(ul.total_cost) FILTER (WHERE ul.created_at < q.sample_end), 0) AS sampled_cost
			FROM usage_logs ul
			WHERE ul.account_id = q.account_id
				AND ul.created_at >= q.start_at
				AND ul.created_at < q.end_at
		) c
		ORDER BY q.ord
	`
	rows, err := r.sql.QueryContext(ctx, query, pq.Array(accountIDs), pq.Array(starts), pq.Array(sampleEnds), pq.Array(ends))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var ord int64
		var cost service.AccountWindowCost
		if err := rows.Scan(&ord, &cost.UsedCost, &cost.SampledCost); err != nil {
			return nil, err
		}
		if ord < 1 || ord > int64(len(result)) {
			return nil, fmt.Errorf("account window cost: unexpected ordinal %d", ord)
		}
		result[ord-1] = cost
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

// GetGeminiUsageTotalsBatch 批量聚合 Gemini 账号在窗口内的 Pro/Flash 请求与用量。
// 模型分类规则与 service.geminiModelClassFromName 一致：model 包含 flash/lite 视为 flash，其余视为 pro。
func (r *usageLogRepository) GetGeminiUsageTotalsBatch(ctx context.Context, accountIDs []int64, startTime, endTime time.Time) (map[int64]service.GeminiUsageTotals, error) {
	result := make(map[int64]service.GeminiUsageTotals, len(accountIDs))
	if len(accountIDs) == 0 {
		return result, nil
	}

	query := `
		SELECT
			account_id,
			COALESCE(SUM(CASE WHEN LOWER(COALESCE(model, '')) LIKE '%flash%' OR LOWER(COALESCE(model, '')) LIKE '%lite%' THEN 1 ELSE 0 END), 0) AS flash_requests,
			COALESCE(SUM(CASE WHEN LOWER(COALESCE(model, '')) LIKE '%flash%' OR LOWER(COALESCE(model, '')) LIKE '%lite%' THEN 0 ELSE 1 END), 0) AS pro_requests,
			COALESCE(SUM(CASE WHEN LOWER(COALESCE(model, '')) LIKE '%flash%' OR LOWER(COALESCE(model, '')) LIKE '%lite%' THEN (input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens) ELSE 0 END), 0) AS flash_tokens,
			COALESCE(SUM(CASE WHEN LOWER(COALESCE(model, '')) LIKE '%flash%' OR LOWER(COALESCE(model, '')) LIKE '%lite%' THEN 0 ELSE (input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens) END), 0) AS pro_tokens,
			COALESCE(SUM(CASE WHEN LOWER(COALESCE(model, '')) LIKE '%flash%' OR LOWER(COALESCE(model, '')) LIKE '%lite%' THEN actual_cost ELSE 0 END), 0) AS flash_cost,
			COALESCE(SUM(CASE WHEN LOWER(COALESCE(model, '')) LIKE '%flash%' OR LOWER(COALESCE(model, '')) LIKE '%lite%' THEN 0 ELSE actual_cost END), 0) AS pro_cost
		FROM usage_logs
		WHERE account_id = ANY($1) AND created_at >= $2 AND created_at < $3
		GROUP BY account_id
	`
	rows, err := r.sql.QueryContext(ctx, query, pq.Array(accountIDs), startTime, endTime)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var accountID int64
		var totals service.GeminiUsageTotals
		if err := rows.Scan(
			&accountID,
			&totals.FlashRequests,
			&totals.ProRequests,
			&totals.FlashTokens,
			&totals.ProTokens,
			&totals.FlashCost,
			&totals.ProCost,
		); err != nil {
			return nil, err
		}
		result[accountID] = totals
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	for _, accountID := range accountIDs {
		if _, ok := result[accountID]; !ok {
			result[accountID] = service.GeminiUsageTotals{}
		}
	}
	return result, nil
}

// TrendDataPoint represents a single point in trend data
type TrendDataPoint = usagestats.TrendDataPoint

// ModelStat represents usage statistics for a single model
type ModelStat = usagestats.ModelStat

// UserUsageTrendPoint represents user usage trend data point
type UserUsageTrendPoint = usagestats.UserUsageTrendPoint

// UserSpendingRankingItem represents a user spending ranking row.
type UserSpendingRankingItem = usagestats.UserSpendingRankingItem
type UserSpendingRankingResponse = usagestats.UserSpendingRankingResponse

// APIKeyUsageTrendPoint represents API key usage trend data point
type APIKeyUsageTrendPoint = usagestats.APIKeyUsageTrendPoint

// GetAPIKeyUsageTrend returns usage trend data grouped by API key and date.
// Top-N by tokens includes hosted rows: tokens measure load, not platform spend.
func (r *usageLogRepository) GetAPIKeyUsageTrend(ctx context.Context, startTime, endTime time.Time, granularity string, limit int) (results []APIKeyUsageTrendPoint, err error) {
	dateFormat := trendDateExpression(granularity, "u.created_at")

	query := fmt.Sprintf(`
		WITH top_keys AS (
			SELECT api_key_id
			FROM usage_logs
			WHERE created_at >= $1 AND created_at < $2
			GROUP BY api_key_id
			ORDER BY SUM(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens) DESC
			LIMIT $3
		)
		SELECT
			%s as date,
			u.api_key_id,
			COALESCE(k.name, '') as key_name,
			COUNT(*) as requests,
			COALESCE(SUM(u.input_tokens + u.output_tokens + u.cache_creation_tokens + u.cache_read_tokens), 0) as tokens
		FROM usage_logs u
		LEFT JOIN api_keys k ON u.api_key_id = k.id
		WHERE u.api_key_id IN (SELECT api_key_id FROM top_keys)
		  AND u.created_at >= $4 AND u.created_at < $5
		GROUP BY date, u.api_key_id, k.name
		ORDER BY date ASC, tokens DESC
	`, dateFormat)

	rows, err := r.sql.QueryContext(ctx, query, startTime, endTime, limit, startTime, endTime)
	if err != nil {
		return nil, err
	}
	defer func() {
		// 保持主错误优先；仅在无错误时回传 Close 失败。
		// 同时清空返回值，避免误用不完整结果。
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = closeErr
			results = nil
		}
	}()

	results = make([]APIKeyUsageTrendPoint, 0)
	for rows.Next() {
		var row APIKeyUsageTrendPoint
		if err = rows.Scan(&row.Date, &row.APIKeyID, &row.KeyName, &row.Requests, &row.Tokens); err != nil {
			return nil, err
		}
		results = append(results, row)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}

	return results, nil
}

// GetUserUsageTrend returns usage trend data grouped by user and date.
// Top-N by tokens includes hosted rows: tokens measure load, not platform spend.
func (r *usageLogRepository) GetUserUsageTrend(ctx context.Context, startTime, endTime time.Time, granularity string, limit int) (results []UserUsageTrendPoint, err error) {
	dateFormat := trendDateExpression(granularity, "u.created_at")

	query := fmt.Sprintf(`
		WITH top_users AS (
			SELECT user_id
			FROM usage_logs
			WHERE created_at >= $1 AND created_at < $2
			GROUP BY user_id
			ORDER BY SUM(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens) DESC
			LIMIT $3
		)
		SELECT
			%s as date,
			u.user_id,
			COALESCE(us.email, '') as email,
			COALESCE(us.username, '') as username,
			COUNT(*) as requests,
			COALESCE(SUM(u.input_tokens + u.output_tokens + u.cache_creation_tokens + u.cache_read_tokens), 0) as tokens,
			COALESCE(SUM(u.total_cost), 0) as cost,
			COALESCE(SUM(u.actual_cost), 0) as actual_cost
		FROM usage_logs u
		LEFT JOIN users us ON u.user_id = us.id
		WHERE u.user_id IN (SELECT user_id FROM top_users)
		  AND u.created_at >= $4 AND u.created_at < $5
		GROUP BY date, u.user_id, us.email, us.username
		ORDER BY date ASC, tokens DESC
	`, dateFormat)

	rows, err := r.sql.QueryContext(ctx, query, startTime, endTime, limit, startTime, endTime)
	if err != nil {
		return nil, err
	}
	defer func() {
		// 保持主错误优先；仅在无错误时回传 Close 失败。
		// 同时清空返回值，避免误用不完整结果。
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = closeErr
			results = nil
		}
	}()

	results = make([]UserUsageTrendPoint, 0)
	for rows.Next() {
		var row UserUsageTrendPoint
		if err = rows.Scan(&row.Date, &row.UserID, &row.Email, &row.Username, &row.Requests, &row.Tokens, &row.Cost, &row.ActualCost); err != nil {
			return nil, err
		}
		results = append(results, row)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}

	return results, nil
}

// GetUserSpendingRanking returns user spending ranking aggregated within the time range.
// Users are ranked by standard total_cost so hosted usage (actual_cost is only the
// hosting service fee, 0 for free hosted groups; total_cost holds the standard
// price) ranks alongside billed usage.
func (r *usageLogRepository) GetUserSpendingRanking(ctx context.Context, startTime, endTime time.Time, limit int, sort usagestats.SpendingRankingSort) (result *UserSpendingRankingResponse, err error) {
	if limit <= 0 {
		limit = 12
	}
	if sort == usagestats.SpendingRankingSortCacheReadRate {
		return nil, fmt.Errorf("user ranking does not support sort %q", sort)
	}
	order, err := spendingRankingOrderBy(sort, usagestats.SpendingRankingOrderDesc, "", "user_id ASC")
	if err != nil {
		return nil, err
	}

	query := `
		WITH user_spend AS (
			SELECT
				u.user_id,
				COALESCE(us.email, '') as email,
				COALESCE(SUM(u.total_cost), 0) as cost,
				COALESCE(SUM(u.actual_cost), 0) as actual_cost,
				COUNT(*) as requests,
				COUNT(*) FILTER (WHERE u.metered_cost IS NOT NULL) as hosted_requests,
				COALESCE(SUM(u.input_tokens + u.output_tokens + u.cache_creation_tokens + u.cache_read_tokens), 0) as tokens,
				` + requestBodySizeAggregates + `,
				` + subscriptionRevenueAggregates + `
			FROM usage_logs u
			LEFT JOIN users us ON u.user_id = us.id
			LEFT JOIN groups g ON g.id = u.group_id
			WHERE u.created_at >= $1 AND u.created_at < $2
			GROUP BY u.user_id, us.email
		),
		ranked AS (
			SELECT
				user_id,
				email,
				cost,
				actual_cost,
				requests,
				hosted_requests,
				tokens,
				request_body_bytes_total,
				request_body_bytes_avg,
				request_body_bytes_max,
				request_body_bytes_known_count,
				subscription_revenue,
				subscription_revenue_unpriced_cost,
				COALESCE(SUM(cost) OVER (), 0) as total_cost,
				COALESCE(SUM(actual_cost) OVER (), 0) as total_actual_cost,
				COALESCE(SUM(requests) OVER (), 0) as total_requests,
				COALESCE(SUM(tokens) OVER (), 0) as total_tokens,
				COALESCE(SUM(subscription_revenue) OVER (), 0) as total_subscription_revenue,
				COALESCE(SUM(subscription_revenue_unpriced_cost) OVER (), 0) as total_subscription_revenue_unpriced_cost,
				balance_cost,
				subscription_cost,
				unclassified_cost,
				COALESCE(SUM(balance_cost) OVER (), 0) as total_balance_cost,
				COALESCE(SUM(subscription_cost) OVER (), 0) as total_subscription_cost,
				COALESCE(SUM(unclassified_cost) OVER (), 0) as total_unclassified_cost
			FROM user_spend
			ORDER BY ` + order + `
			LIMIT $3
		)
		SELECT
			user_id,
			email,
			cost,
			actual_cost,
			requests,
			hosted_requests,
			tokens,
			request_body_bytes_total,
			request_body_bytes_avg,
			request_body_bytes_max,
			request_body_bytes_known_count,
			subscription_revenue,
			subscription_revenue_unpriced_cost,
			total_cost,
			total_actual_cost,
			total_requests,
			total_tokens,
			total_subscription_revenue,
			total_subscription_revenue_unpriced_cost,
			balance_cost,
			subscription_cost,
			unclassified_cost,
			total_balance_cost,
			total_subscription_cost,
			total_unclassified_cost
		FROM ranked
		ORDER BY ` + order + `
	`

	rows, err := r.sql.QueryContext(ctx, query, startTime, endTime, limit)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = closeErr
			result = nil
		}
	}()

	ranking := make([]UserSpendingRankingItem, 0)
	totalCost := 0.0
	totalActualCost := 0.0
	totalRequests := int64(0)
	totalTokens := int64(0)
	totalRevenue, totalUnpriced := 0.0, 0.0
	totalBalance, totalSubscription, totalUnclassified := 0.0, 0.0, 0.0
	for rows.Next() {
		var row UserSpendingRankingItem
		var sizeAvg, sizeMax sql.NullInt64
		if err = rows.Scan(&row.UserID, &row.Email, &row.Cost, &row.ActualCost, &row.Requests, &row.HostedRequests, &row.Tokens,
			&row.RequestBodyBytesTotal, &sizeAvg, &sizeMax, &row.RequestBodyBytesKnownCount,
			&row.SubscriptionRevenue, &row.SubscriptionRevenueUnpricedCost,
			&totalCost, &totalActualCost, &totalRequests, &totalTokens, &totalRevenue, &totalUnpriced,
			&row.BalanceCost, &row.SubscriptionCost, &row.UnclassifiedCost,
			&totalBalance, &totalSubscription, &totalUnclassified); err != nil {
			return nil, err
		}
		row.RequestBodyBytesAvg, row.RequestBodyBytesMax = nullInt64Ptr(sizeAvg), nullInt64Ptr(sizeMax)
		ranking = append(ranking, row)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}

	return &UserSpendingRankingResponse{
		Ranking:         ranking,
		TotalCost:       totalCost,
		TotalActualCost: totalActualCost,
		TotalRequests:   totalRequests,
		TotalTokens:     totalTokens,

		TotalSubscriptionRevenueStats: usagestats.TotalSubscriptionRevenueStats{
			TotalSubscriptionRevenue:             totalRevenue,
			TotalSubscriptionRevenueUnpricedCost: totalUnpriced,
			TotalBalanceCost:                     totalBalance,
			TotalSubscriptionCost:                totalSubscription,
			TotalUnclassifiedCost:                totalUnclassified,
		},
	}, nil
}

// UserDashboardStats 用户仪表盘统计
type UserDashboardStats = usagestats.UserDashboardStats

// GetUserDashboardStats 获取用户专属的仪表盘统计
func (r *usageLogRepository) GetUserDashboardStats(ctx context.Context, userID int64) (*UserDashboardStats, error) {
	stats := &UserDashboardStats{}
	today := timezone.Today()

	// API Key 统计
	if err := scanSingleRow(
		ctx,
		r.sql,
		"SELECT COUNT(*) FROM api_keys WHERE user_id = $1 AND deleted_at IS NULL",
		[]any{userID},
		&stats.TotalAPIKeys,
	); err != nil {
		return nil, err
	}
	if err := scanSingleRow(
		ctx,
		r.sql,
		"SELECT COUNT(*) FROM api_keys WHERE user_id = $1 AND status = $2 AND deleted_at IS NULL",
		[]any{userID, service.StatusActive},
		&stats.ActiveAPIKeys,
	); err != nil {
		return nil, err
	}

	// 累计 Token 统计
	totalStatsQuery := `
		SELECT
			COUNT(*) as total_requests,
			COALESCE(SUM(input_tokens), 0) as total_input_tokens,
			COALESCE(SUM(output_tokens), 0) as total_output_tokens,
			COALESCE(SUM(cache_creation_tokens), 0) as total_cache_creation_tokens,
			COALESCE(SUM(cache_read_tokens), 0) as total_cache_read_tokens,
			COALESCE(SUM(total_cost), 0) as total_cost,
			COALESCE(SUM(actual_cost), 0) as total_actual_cost,
			COALESCE(AVG(duration_ms), 0) as avg_duration_ms
		FROM usage_logs
		WHERE user_id = $1
	`
	if err := scanSingleRow(
		ctx,
		r.sql,
		totalStatsQuery,
		[]any{userID},
		&stats.TotalRequests,
		&stats.TotalInputTokens,
		&stats.TotalOutputTokens,
		&stats.TotalCacheCreationTokens,
		&stats.TotalCacheReadTokens,
		&stats.TotalCost,
		&stats.TotalActualCost,
		&stats.AverageDurationMs,
	); err != nil {
		return nil, err
	}
	stats.TotalTokens = stats.TotalInputTokens + stats.TotalOutputTokens + stats.TotalCacheCreationTokens + stats.TotalCacheReadTokens

	// 今日 Token 统计
	todayStatsQuery := `
		SELECT
			COUNT(*) as today_requests,
			COALESCE(SUM(input_tokens), 0) as today_input_tokens,
			COALESCE(SUM(output_tokens), 0) as today_output_tokens,
			COALESCE(SUM(cache_creation_tokens), 0) as today_cache_creation_tokens,
			COALESCE(SUM(cache_read_tokens), 0) as today_cache_read_tokens,
			COALESCE(SUM(total_cost), 0) as today_cost,
			COALESCE(SUM(actual_cost), 0) as today_actual_cost
		FROM usage_logs
		WHERE user_id = $1 AND created_at >= $2
	`
	if err := scanSingleRow(
		ctx,
		r.sql,
		todayStatsQuery,
		[]any{userID, today},
		&stats.TodayRequests,
		&stats.TodayInputTokens,
		&stats.TodayOutputTokens,
		&stats.TodayCacheCreationTokens,
		&stats.TodayCacheReadTokens,
		&stats.TodayCost,
		&stats.TodayActualCost,
	); err != nil {
		return nil, err
	}
	stats.TodayTokens = stats.TodayInputTokens + stats.TodayOutputTokens + stats.TodayCacheCreationTokens + stats.TodayCacheReadTokens

	// 性能指标：RPM 和 TPM（最近1分钟，仅统计该用户的请求）
	rpm, tpm, err := r.getPerformanceStats(ctx, userID)
	if err != nil {
		return nil, err
	}
	stats.Rpm = rpm
	stats.Tpm = tpm

	return stats, nil
}

// getPerformanceStatsByAPIKey 获取指定 API Key 的 RPM 和 TPM（近5分钟平均值）
func (r *usageLogRepository) getPerformanceStatsByAPIKey(ctx context.Context, apiKeyID int64) (rpm, tpm int64, err error) {
	fiveMinutesAgo := time.Now().Add(-5 * time.Minute)
	query := `
		SELECT
			COUNT(*) as request_count,
			COALESCE(SUM(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens), 0) as token_count
		FROM usage_logs
		WHERE created_at >= $1 AND api_key_id = $2`
	args := []any{fiveMinutesAgo, apiKeyID}

	var requestCount int64
	var tokenCount int64
	if err := scanSingleRow(ctx, r.sql, query, args, &requestCount, &tokenCount); err != nil {
		return 0, 0, err
	}
	return requestCount / 5, tokenCount / 5, nil
}

// GetAPIKeyDashboardStats 获取指定 API Key 的仪表盘统计（按 api_key_id 过滤）
func (r *usageLogRepository) GetAPIKeyDashboardStats(ctx context.Context, apiKeyID int64) (*UserDashboardStats, error) {
	stats := &UserDashboardStats{}
	today := timezone.Today()

	// API Key 维度不需要统计 key 数量，设为 1
	stats.TotalAPIKeys = 1
	stats.ActiveAPIKeys = 1

	// 累计 Token 统计
	totalStatsQuery := `
		SELECT
			COUNT(*) as total_requests,
			COALESCE(SUM(input_tokens), 0) as total_input_tokens,
			COALESCE(SUM(output_tokens), 0) as total_output_tokens,
			COALESCE(SUM(cache_creation_tokens), 0) as total_cache_creation_tokens,
			COALESCE(SUM(cache_read_tokens), 0) as total_cache_read_tokens,
			COALESCE(SUM(total_cost), 0) as total_cost,
			COALESCE(SUM(actual_cost), 0) as total_actual_cost,
			COALESCE(AVG(duration_ms), 0) as avg_duration_ms
		FROM usage_logs
		WHERE api_key_id = $1
	`
	if err := scanSingleRow(
		ctx,
		r.sql,
		totalStatsQuery,
		[]any{apiKeyID},
		&stats.TotalRequests,
		&stats.TotalInputTokens,
		&stats.TotalOutputTokens,
		&stats.TotalCacheCreationTokens,
		&stats.TotalCacheReadTokens,
		&stats.TotalCost,
		&stats.TotalActualCost,
		&stats.AverageDurationMs,
	); err != nil {
		return nil, err
	}
	stats.TotalTokens = stats.TotalInputTokens + stats.TotalOutputTokens + stats.TotalCacheCreationTokens + stats.TotalCacheReadTokens

	// 今日 Token 统计
	todayStatsQuery := `
		SELECT
			COUNT(*) as today_requests,
			COALESCE(SUM(input_tokens), 0) as today_input_tokens,
			COALESCE(SUM(output_tokens), 0) as today_output_tokens,
			COALESCE(SUM(cache_creation_tokens), 0) as today_cache_creation_tokens,
			COALESCE(SUM(cache_read_tokens), 0) as today_cache_read_tokens,
			COALESCE(SUM(total_cost), 0) as today_cost,
			COALESCE(SUM(actual_cost), 0) as today_actual_cost
		FROM usage_logs
		WHERE api_key_id = $1 AND created_at >= $2
	`
	if err := scanSingleRow(
		ctx,
		r.sql,
		todayStatsQuery,
		[]any{apiKeyID, today},
		&stats.TodayRequests,
		&stats.TodayInputTokens,
		&stats.TodayOutputTokens,
		&stats.TodayCacheCreationTokens,
		&stats.TodayCacheReadTokens,
		&stats.TodayCost,
		&stats.TodayActualCost,
	); err != nil {
		return nil, err
	}
	stats.TodayTokens = stats.TodayInputTokens + stats.TodayOutputTokens + stats.TodayCacheCreationTokens + stats.TodayCacheReadTokens

	// 性能指标：RPM 和 TPM（最近5分钟，按 API Key 过滤）
	rpm, tpm, err := r.getPerformanceStatsByAPIKey(ctx, apiKeyID)
	if err != nil {
		return nil, err
	}
	stats.Rpm = rpm
	stats.Tpm = tpm

	return stats, nil
}

// GetUserDashboardStatsWithFilters returns one user's dashboard summary
// narrowed to an optional API key and/or final (actual) group. Key counts stay
// user-wide; callers that select a key overwrite them with that key's state.
func (r *usageLogRepository) GetUserDashboardStatsWithFilters(ctx context.Context, userID, apiKeyID, groupID int64) (*UserDashboardStats, error) {
	stats := &UserDashboardStats{}
	if err := scanSingleRow(
		ctx,
		r.sql,
		"SELECT COUNT(*), COUNT(*) FILTER (WHERE status = $2) FROM api_keys WHERE user_id = $1 AND deleted_at IS NULL",
		[]any{userID, service.StatusActive},
		&stats.TotalAPIKeys,
		&stats.ActiveAPIKeys,
	); err != nil {
		return nil, err
	}

	where := "user_id = $1"
	args := []any{userID}
	if apiKeyID > 0 {
		args = append(args, apiKeyID)
		where += fmt.Sprintf(" AND api_key_id = $%d", len(args))
	}
	if groupID > 0 {
		args = append(args, groupID)
		where += fmt.Sprintf(" AND group_id = $%d", len(args))
	}
	since := func(t time.Time) (string, []any) {
		return fmt.Sprintf("%s AND created_at >= $%d", where, len(args)+1), append(append([]any{}, args...), t)
	}

	if err := scanSingleRow(
		ctx,
		r.sql,
		`
		SELECT
			COUNT(*) as total_requests,
			COALESCE(SUM(input_tokens), 0) as total_input_tokens,
			COALESCE(SUM(output_tokens), 0) as total_output_tokens,
			COALESCE(SUM(cache_creation_tokens), 0) as total_cache_creation_tokens,
			COALESCE(SUM(cache_read_tokens), 0) as total_cache_read_tokens,
			COALESCE(SUM(total_cost), 0) as total_cost,
			COALESCE(SUM(actual_cost), 0) as total_actual_cost,
			COALESCE(AVG(duration_ms), 0) as avg_duration_ms
		FROM usage_logs
		WHERE `+where,
		args,
		&stats.TotalRequests,
		&stats.TotalInputTokens,
		&stats.TotalOutputTokens,
		&stats.TotalCacheCreationTokens,
		&stats.TotalCacheReadTokens,
		&stats.TotalCost,
		&stats.TotalActualCost,
		&stats.AverageDurationMs,
	); err != nil {
		return nil, err
	}
	stats.TotalTokens = stats.TotalInputTokens + stats.TotalOutputTokens + stats.TotalCacheCreationTokens + stats.TotalCacheReadTokens

	todayWhere, todayArgs := since(timezone.Today())
	if err := scanSingleRow(
		ctx,
		r.sql,
		`
		SELECT
			COUNT(*) as today_requests,
			COALESCE(SUM(input_tokens), 0) as today_input_tokens,
			COALESCE(SUM(output_tokens), 0) as today_output_tokens,
			COALESCE(SUM(cache_creation_tokens), 0) as today_cache_creation_tokens,
			COALESCE(SUM(cache_read_tokens), 0) as today_cache_read_tokens,
			COALESCE(SUM(total_cost), 0) as today_cost,
			COALESCE(SUM(actual_cost), 0) as today_actual_cost
		FROM usage_logs
		WHERE `+todayWhere,
		todayArgs,
		&stats.TodayRequests,
		&stats.TodayInputTokens,
		&stats.TodayOutputTokens,
		&stats.TodayCacheCreationTokens,
		&stats.TodayCacheReadTokens,
		&stats.TodayCost,
		&stats.TodayActualCost,
	); err != nil {
		return nil, err
	}
	stats.TodayTokens = stats.TodayInputTokens + stats.TodayOutputTokens + stats.TodayCacheCreationTokens + stats.TodayCacheReadTokens

	// Keep each unfiltered dashboard's TPM definition: the per-key view counts
	// cache tokens, the per-user view counts input and output only.
	tokenExpr := "input_tokens + output_tokens"
	if apiKeyID > 0 {
		tokenExpr = "input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens"
	}
	recentWhere, recentArgs := since(time.Now().Add(-5 * time.Minute))
	var requestCount, tokenCount int64
	if err := scanSingleRow(
		ctx,
		r.sql,
		fmt.Sprintf("SELECT COUNT(*), COALESCE(SUM(%s), 0) FROM usage_logs WHERE %s", tokenExpr, recentWhere),
		recentArgs,
		&requestCount,
		&tokenCount,
	); err != nil {
		return nil, err
	}
	stats.Rpm = requestCount / 5
	stats.Tpm = tokenCount / 5

	return stats, nil
}

func apiKeyUsageBreakdownOrderBy(sortValue string) string {
	switch sortValue {
	case "requests_desc":
		return "requests DESC, actual_cost DESC, api_key_id DESC"
	case "tokens_desc":
		return "total_tokens DESC, actual_cost DESC, api_key_id DESC"
	case "last_used_desc":
		return "last_used_at DESC NULLS LAST, api_key_id DESC"
	case "name_asc":
		return "LOWER(k.name) ASC, api_key_id ASC"
	default:
		return "actual_cost DESC, total_tokens DESC, api_key_id DESC"
	}
}

// GetUserAPIKeyUsageBreakdown aggregates usage for the current user's
// Key inventory over an explicit range. The query never selects raw key data.
func (r *usageLogRepository) GetUserAPIKeyUsageBreakdown(
	ctx context.Context,
	userID, groupID int64,
	startTime, endTime time.Time,
	params pagination.PaginationParams,
	sortValue string,
) (*usagestats.APIKeyUsageBreakdownResult, error) {
	result := &usagestats.APIKeyUsageBreakdownResult{
		Items: make([]usagestats.APIKeyUsageBreakdownItem, 0),
	}

	// A group narrows usage only; the Key inventory (and zero-usage rows) stays.
	usageWhere := "user_id = $1 AND created_at >= $2 AND created_at < $3"
	args := []any{userID, startTime, endTime}
	if groupID > 0 {
		args = append(args, groupID)
		usageWhere += fmt.Sprintf(" AND group_id = $%d", len(args))
	}

	summaryQuery := `
		WITH usage_by_key AS (
			SELECT
				api_key_id,
				COUNT(*) AS requests,
				COALESCE(SUM(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens), 0) AS total_tokens,
				COALESCE(SUM(total_cost), 0) AS total_cost,
				COALESCE(SUM(actual_cost), 0) AS actual_cost
			FROM usage_logs
			WHERE ` + usageWhere + `
			GROUP BY api_key_id
		)
		SELECT
			COUNT(k.id),
			COALESCE(SUM(u.requests), 0),
			COALESCE(SUM(u.total_tokens), 0),
			COALESCE(SUM(u.total_cost), 0),
			COALESCE(SUM(u.actual_cost), 0)
		FROM api_keys k
		LEFT JOIN usage_by_key u ON u.api_key_id = k.id
		WHERE k.user_id = $1 AND k.deleted_at IS NULL
	`
	if err := scanSingleRow(
		ctx,
		r.sql,
		summaryQuery,
		args,
		&result.Total,
		&result.Summary.Requests,
		&result.Summary.TotalTokens,
		&result.Summary.TotalCost,
		&result.Summary.ActualCost,
	); err != nil {
		return nil, err
	}

	if result.Total == 0 {
		return result, nil
	}

	pageSize := params.Limit()
	page := params.Page
	if page < 1 {
		page = 1
	}
	offset := (page - 1) * pageSize
	itemsQuery := fmt.Sprintf(`
		WITH usage_by_key AS (
			SELECT
				api_key_id,
				COUNT(*) AS requests,
				COALESCE(SUM(input_tokens), 0) AS input_tokens,
				COALESCE(SUM(output_tokens), 0) AS output_tokens,
				COALESCE(SUM(cache_creation_tokens), 0) AS cache_creation_tokens,
				COALESCE(SUM(cache_read_tokens), 0) AS cache_read_tokens,
				COALESCE(SUM(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens), 0) AS total_tokens,
				COALESCE(SUM(total_cost), 0) AS total_cost,
				COALESCE(SUM(actual_cost), 0) AS actual_cost
			FROM usage_logs
			WHERE %s
			GROUP BY api_key_id
		)
		SELECT
			k.id AS api_key_id,
			k.name AS key_name,
			k.status,
			k.last_used_at,
			COALESCE(u.requests, 0) AS requests,
			COALESCE(u.input_tokens, 0) AS input_tokens,
			COALESCE(u.output_tokens, 0) AS output_tokens,
			COALESCE(u.cache_creation_tokens, 0) AS cache_creation_tokens,
			COALESCE(u.cache_read_tokens, 0) AS cache_read_tokens,
			COALESCE(u.total_tokens, 0) AS total_tokens,
			COALESCE(u.total_cost, 0) AS total_cost,
			COALESCE(u.actual_cost, 0) AS actual_cost
		FROM api_keys k
		LEFT JOIN usage_by_key u ON u.api_key_id = k.id
		WHERE k.user_id = $1 AND k.deleted_at IS NULL
		ORDER BY %s
		LIMIT $%d OFFSET $%d
	`, usageWhere, apiKeyUsageBreakdownOrderBy(sortValue), len(args)+1, len(args)+2)

	rows, err := r.sql.QueryContext(ctx, itemsQuery, append(args, pageSize, offset)...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var item usagestats.APIKeyUsageBreakdownItem
		if err := rows.Scan(
			&item.APIKeyID,
			&item.KeyName,
			&item.Status,
			&item.LastUsedAt,
			&item.Requests,
			&item.InputTokens,
			&item.OutputTokens,
			&item.CacheCreationTokens,
			&item.CacheReadTokens,
			&item.TotalTokens,
			&item.TotalCost,
			&item.ActualCost,
		); err != nil {
			return nil, err
		}
		if result.Summary.ActualCost > 0 {
			item.ActualCostShare = item.ActualCost / result.Summary.ActualCost
		}
		result.Items = append(result.Items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	return result, nil
}

// GetUserUsageTrendByUserID 获取指定用户的使用趋势
func (r *usageLogRepository) GetUserUsageTrendByUserID(ctx context.Context, userID int64, startTime, endTime time.Time, granularity string) (results []TrendDataPoint, err error) {
	dateFormat := trendDateExpression(granularity, "created_at")

	query := fmt.Sprintf(`
		SELECT
			%s as date,
			COUNT(*) as requests,
			COALESCE(SUM(input_tokens), 0) as input_tokens,
			COALESCE(SUM(output_tokens), 0) as output_tokens,
			COALESCE(SUM(cache_creation_tokens), 0) as cache_creation_tokens,
			COALESCE(SUM(cache_read_tokens), 0) as cache_read_tokens,
			COALESCE(SUM(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens), 0) as total_tokens,
			COALESCE(SUM(total_cost), 0) as cost,
			COALESCE(SUM(actual_cost), 0) as actual_cost
		FROM usage_logs
		WHERE user_id = $1 AND created_at >= $2 AND created_at < $3
		GROUP BY date
		ORDER BY date ASC
	`, dateFormat)

	rows, err := r.sql.QueryContext(ctx, query, userID, startTime, endTime)
	if err != nil {
		return nil, err
	}
	defer func() {
		// 保持主错误优先；仅在无错误时回传 Close 失败。
		// 同时清空返回值，避免误用不完整结果。
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = closeErr
			results = nil
		}
	}()

	results, err = scanTrendRows(rows)
	if err != nil {
		return nil, err
	}
	return results, nil
}

// GetUserModelStats 获取指定用户的模型统计
func (r *usageLogRepository) GetUserModelStats(ctx context.Context, userID int64, startTime, endTime time.Time) (results []ModelStat, err error) {
	query := `
		SELECT
			model,
			COUNT(*) as requests,
			COALESCE(SUM(input_tokens), 0) as input_tokens,
			COALESCE(SUM(output_tokens), 0) as output_tokens,
			COALESCE(SUM(cache_creation_tokens), 0) as cache_creation_tokens,
			COALESCE(SUM(cache_read_tokens), 0) as cache_read_tokens,
			COALESCE(SUM(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens), 0) as total_tokens,
			COALESCE(SUM(total_cost), 0) as cost,
			COALESCE(SUM(actual_cost), 0) as actual_cost
		FROM usage_logs
		WHERE user_id = $1 AND created_at >= $2 AND created_at < $3
		GROUP BY model
		ORDER BY total_tokens DESC
	`

	rows, err := r.sql.QueryContext(ctx, query, userID, startTime, endTime)
	if err != nil {
		return nil, err
	}
	defer func() {
		// 保持主错误优先；仅在无错误时回传 Close 失败。
		// 同时清空返回值，避免误用不完整结果。
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = closeErr
			results = nil
		}
	}()

	results, err = scanModelStatsRows(rows)
	if err != nil {
		return nil, err
	}
	return results, nil
}

// UsageLogFilters represents filters for usage log queries
type UsageLogFilters = usagestats.UsageLogFilters

// ListWithFilters lists usage logs with optional filters (for admin)
func (r *usageLogRepository) ListWithFilters(ctx context.Context, params pagination.PaginationParams, filters UsageLogFilters) ([]service.UsageLog, *pagination.PaginationResult, error) {
	conditions := make([]string, 0, 8)
	args := make([]any, 0, 8)

	if filters.UserID > 0 {
		conditions = append(conditions, fmt.Sprintf("user_id = $%d", len(args)+1))
		args = append(args, filters.UserID)
	}
	if filters.APIKeyID > 0 {
		conditions = append(conditions, fmt.Sprintf("api_key_id = $%d", len(args)+1))
		args = append(args, filters.APIKeyID)
	}
	if filters.AccountID > 0 {
		conditions = append(conditions, fmt.Sprintf("account_id = $%d", len(args)+1))
		args = append(args, filters.AccountID)
	}
	if filters.GroupID > 0 {
		conditions = append(conditions, fmt.Sprintf("group_id = $%d", len(args)+1))
		args = append(args, filters.GroupID)
	}
	conditions, args = appendAccountPlatformWhereCondition(conditions, args, "account_id", filters.Platform)
	if filters.Model != "" {
		conditions = append(conditions, fmt.Sprintf("model = $%d", len(args)+1))
		args = append(args, filters.Model)
	}
	conditions, args = appendSessionIDWhereCondition(conditions, args, "session_id", filters.SessionID)
	conditions, args = appendRequestTypeOrStreamWhereCondition(conditions, args, filters.RequestType, filters.Stream)
	if filters.BillingType != nil {
		conditions = append(conditions, fmt.Sprintf("billing_type = $%d", len(args)+1))
		args = append(args, int16(*filters.BillingType))
	}
	if filters.TotalCostGT != nil {
		conditions = append(conditions, fmt.Sprintf("total_cost > $%d", len(args)+1))
		args = append(args, *filters.TotalCostGT)
	}
	if filters.StartTime != nil {
		conditions = append(conditions, fmt.Sprintf("created_at >= $%d", len(args)+1))
		args = append(args, *filters.StartTime)
	}
	if filters.EndTime != nil {
		conditions = append(conditions, fmt.Sprintf("created_at < $%d", len(args)+1))
		args = append(args, *filters.EndTime)
	}
	conditions, args = appendAccountSwitchWhereCondition(conditions, args, "usage_logs", filters)
	if filters.ModerationFlagged {
		conditions = append(conditions, flaggedUsagePredicate)
	}
	if filters.EntrypointFlagged {
		conditions = append(conditions, "client_entrypoint IS NOT NULL")
	}

	whereClause := buildWhere(conditions)
	var (
		logs []service.UsageLog
		page *pagination.PaginationResult
		err  error
	)
	if shouldUseFastUsageLogTotal(filters) {
		logs, page, err = r.listUsageLogsWithFastPagination(ctx, whereClause, args, params)
	} else {
		logs, page, err = r.listUsageLogsWithPagination(ctx, whereClause, args, params)
	}
	if err != nil {
		return nil, nil, err
	}

	if err := r.hydrateUsageLogAssociations(ctx, logs); err != nil {
		return nil, nil, err
	}
	if err := r.hydrateUsageLogSessionAccounts(ctx, logs, filters); err != nil {
		return nil, nil, err
	}
	r.enrichUsageLogModeration(ctx, logs)
	if err := r.hydrateUsageLogFailoverEvents(ctx, logs); err != nil {
		return nil, nil, err
	}
	return logs, page, nil
}

func shouldUseFastUsageLogTotal(filters UsageLogFilters) bool {
	if filters.ExactTotal {
		return false
	}
	// 强选择过滤下记录集通常较小，保留精确总数。
	return filters.UserID == 0 && filters.APIKeyID == 0 && filters.AccountID == 0 && filters.SessionID == ""
}

// UsageStats represents usage statistics
type UsageStats = usagestats.UsageStats

// BatchUserUsageStats represents usage stats for a single user
type BatchUserUsageStats = usagestats.BatchUserUsageStats

func normalizePositiveInt64IDs(ids []int64) []int64 {
	if len(ids) == 0 {
		return nil
	}
	seen := make(map[int64]struct{}, len(ids))
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

// GetBatchUserUsageStats gets today and total actual_cost for multiple users within a time range.
// If startTime is zero, defaults to 30 days ago.
func (r *usageLogRepository) GetBatchUserUsageStats(ctx context.Context, userIDs []int64, startTime, endTime time.Time) (map[int64]*BatchUserUsageStats, error) {
	result := make(map[int64]*BatchUserUsageStats)
	normalizedUserIDs := normalizePositiveInt64IDs(userIDs)
	if len(normalizedUserIDs) == 0 {
		return result, nil
	}

	// 默认最近 30 天
	if startTime.IsZero() {
		startTime = time.Now().AddDate(0, 0, -30)
	}
	if endTime.IsZero() {
		endTime = time.Now()
	}

	for _, id := range normalizedUserIDs {
		result[id] = &BatchUserUsageStats{UserID: id}
	}

	query := `
		SELECT
			user_id,
			COALESCE(SUM(actual_cost) FILTER (WHERE created_at >= $2 AND created_at < $3), 0) as total_cost,
			COALESCE(SUM(actual_cost) FILTER (WHERE created_at >= $4), 0) as today_cost
		FROM usage_logs
		WHERE user_id = ANY($1)
		  AND created_at >= LEAST($2, $4)
		GROUP BY user_id
	`
	today := timezone.Today()
	rows, err := r.sql.QueryContext(ctx, query, pq.Array(normalizedUserIDs), startTime, endTime, today)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var userID int64
		var total float64
		var todayTotal float64
		if err := rows.Scan(&userID, &total, &todayTotal); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if stats, ok := result[userID]; ok {
			stats.TotalActualCost = total
			stats.TodayActualCost = todayTotal
		}
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	return result, nil
}

// BatchAPIKeyUsageStats represents usage stats for a single API key
type BatchAPIKeyUsageStats = usagestats.BatchAPIKeyUsageStats

// GetBatchAPIKeyUsageStats returns unchanged charges and additive recorded Key usage totals.
// If startTime is zero, defaults to 30 days ago.
func (r *usageLogRepository) GetBatchAPIKeyUsageStats(ctx context.Context, apiKeyIDs []int64, startTime, endTime time.Time) (map[int64]*BatchAPIKeyUsageStats, error) {
	result := make(map[int64]*BatchAPIKeyUsageStats)
	normalizedAPIKeyIDs := normalizePositiveInt64IDs(apiKeyIDs)
	if len(normalizedAPIKeyIDs) == 0 {
		return result, nil
	}

	// 默认最近 30 天
	if startTime.IsZero() {
		startTime = time.Now().AddDate(0, 0, -30)
	}
	if endTime.IsZero() {
		endTime = time.Now()
	}

	for _, id := range normalizedAPIKeyIDs {
		result[id] = &BatchAPIKeyUsageStats{APIKeyID: id}
	}

	query := `
		SELECT
			api_key_id,
			COALESCE(SUM(actual_cost) FILTER (WHERE created_at >= $2 AND created_at < $3), 0) as total_cost,
			COALESCE(SUM(actual_cost) FILTER (WHERE created_at >= $4), 0) as today_cost,
			COALESCE(SUM(COALESCE(metered_cost, actual_cost)) FILTER (WHERE created_at >= $2 AND created_at < $3), 0) as usage_cost,
			COALESCE(SUM(COALESCE(metered_cost, actual_cost)) FILTER (WHERE created_at >= $4), 0) as today_usage_cost
		FROM usage_logs
		WHERE api_key_id = ANY($1)
		  AND created_at >= LEAST($2, $4)
		GROUP BY api_key_id
	`
	today := timezone.Today()
	rows, err := r.sql.QueryContext(ctx, query, pq.Array(normalizedAPIKeyIDs), startTime, endTime, today)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var apiKeyID int64
		var total float64
		var todayTotal, usageTotal, todayUsage float64
		if err := rows.Scan(&apiKeyID, &total, &todayTotal, &usageTotal, &todayUsage); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if stats, ok := result[apiKeyID]; ok {
			stats.TotalActualCost = total
			stats.TodayActualCost = todayTotal
			stats.TotalUsageCost = usageTotal
			stats.TodayUsageCost = todayUsage
		}
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	return result, nil
}

// GetUsageTrendWithFilters returns usage trend data with optional filters
// GetUsageTrendWithFilters returns the trend of all usage rows (hosted
// included); unfiltered day/hour ranges read the hosted-inclusive
// pre-aggregated buckets as-is.
func (r *usageLogRepository) GetUsageTrendWithFilters(ctx context.Context, startTime, endTime time.Time, granularity string, userID, apiKeyID, accountID, groupID int64, model string, requestType *int16, stream *bool, billingType *int8, sessionID, platform string) (results []TrendDataPoint, err error) {
	// The pre-aggregated buckets have no account dimension, so any filter
	// (including platform) falls back to raw usage_logs.
	if shouldUsePreaggregatedTrend(granularity, userID, apiKeyID, accountID, groupID, model, requestType, stream, billingType, sessionID, platform) {
		aggregated, aggregatedErr := r.getUsageTrendFromAggregates(ctx, startTime, endTime, granularity)
		if aggregatedErr == nil && len(aggregated) > 0 {
			return aggregated, nil
		}
	}
	return r.queryUsageTrendFromLogs(ctx, startTime, endTime, granularity, userID, apiKeyID, accountID, groupID, model, requestType, stream, billingType, sessionID, platform, hostedScopeAll)
}

func (r *usageLogRepository) queryUsageTrendFromLogs(ctx context.Context, startTime, endTime time.Time, granularity string, userID, apiKeyID, accountID, groupID int64, model string, requestType *int16, stream *bool, billingType *int8, sessionID, platform string, scope hostedScope) (results []TrendDataPoint, err error) {
	dateFormat := trendDateExpression(granularity, "created_at")

	query := fmt.Sprintf(`
		SELECT
			%s as date,
			COUNT(*) as requests,
			COALESCE(SUM(input_tokens), 0) as input_tokens,
			COALESCE(SUM(output_tokens), 0) as output_tokens,
			COALESCE(SUM(cache_creation_tokens), 0) as cache_creation_tokens,
			COALESCE(SUM(cache_read_tokens), 0) as cache_read_tokens,
			COALESCE(SUM(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens), 0) as total_tokens,
			COALESCE(SUM(total_cost), 0) as cost,
			COALESCE(SUM(actual_cost), 0) as actual_cost
		FROM usage_logs
		WHERE created_at >= $1 AND created_at < $2
	`, dateFormat)

	args := []any{startTime, endTime}
	if userID > 0 {
		query += fmt.Sprintf(" AND user_id = $%d", len(args)+1)
		args = append(args, userID)
	}
	if apiKeyID > 0 {
		query += fmt.Sprintf(" AND api_key_id = $%d", len(args)+1)
		args = append(args, apiKeyID)
	}
	if accountID > 0 {
		query += fmt.Sprintf(" AND account_id = $%d", len(args)+1)
		args = append(args, accountID)
	}
	if groupID > 0 {
		query += fmt.Sprintf(" AND group_id = $%d", len(args)+1)
		args = append(args, groupID)
	}
	query, args = appendAccountPlatformQueryFilter(query, args, "account_id", platform)
	if model != "" {
		query += fmt.Sprintf(" AND model = $%d", len(args)+1)
		args = append(args, model)
	}
	query, args = appendSessionIDQueryFilter(query, args, "session_id", sessionID)
	query, args = appendRequestTypeOrStreamQueryFilter(query, args, requestType, stream)
	if billingType != nil {
		query += fmt.Sprintf(" AND billing_type = $%d", len(args)+1)
		args = append(args, int16(*billingType))
	}
	query += scope.clause("metered_cost")
	query += " GROUP BY date ORDER BY date ASC"

	rows, err := r.sql.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		// 保持主错误优先；仅在无错误时回传 Close 失败。
		// 同时清空返回值，避免误用不完整结果。
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = closeErr
			results = nil
		}
	}()

	results, err = scanTrendRows(rows)
	if err != nil {
		return nil, err
	}
	return results, nil
}

func shouldUsePreaggregatedTrend(granularity string, userID, apiKeyID, accountID, groupID int64, model string, requestType *int16, stream *bool, billingType *int8, sessionID, platform string) bool {
	if granularity != "day" && granularity != "hour" {
		return false
	}
	return userID == 0 &&
		apiKeyID == 0 &&
		accountID == 0 &&
		groupID == 0 &&
		platform == "" &&
		model == "" &&
		strings.TrimSpace(sessionID) == "" &&
		requestType == nil &&
		stream == nil &&
		billingType == nil
}

func (r *usageLogRepository) getUsageTrendFromAggregates(ctx context.Context, startTime, endTime time.Time, granularity string) (results []TrendDataPoint, err error) {
	dateFormat := safeDateFormat(granularity)
	query := ""
	args := []any{startTime, endTime}

	switch granularity {
	case "hour":
		query = fmt.Sprintf(`
			SELECT
				TO_CHAR(bucket_start, '%s') as date,
				total_requests as requests,
				input_tokens,
				output_tokens,
				cache_creation_tokens,
				cache_read_tokens,
				(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens) as total_tokens,
				total_cost as cost,
				actual_cost
			FROM usage_dashboard_hourly
			WHERE bucket_start >= $1 AND bucket_start < $2
			ORDER BY bucket_start ASC
		`, dateFormat)
	case "day":
		query = fmt.Sprintf(`
			SELECT
				TO_CHAR(bucket_date::timestamp, '%s') as date,
				total_requests as requests,
				input_tokens,
				output_tokens,
				cache_creation_tokens,
				cache_read_tokens,
				(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens) as total_tokens,
				total_cost as cost,
				actual_cost
			FROM usage_dashboard_daily
			WHERE bucket_date >= $1::date AND bucket_date < $2::date
			ORDER BY bucket_date ASC
		`, dateFormat)
	default:
		return nil, nil
	}

	rows, err := r.sql.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = closeErr
			results = nil
		}
	}()

	results, err = scanTrendRows(rows)
	if err != nil {
		return nil, err
	}
	return results, nil
}

// GetModelStatsWithFilters returns model statistics with optional filters
func (r *usageLogRepository) GetModelStatsWithFilters(ctx context.Context, startTime, endTime time.Time, userID, apiKeyID, accountID, groupID int64, requestType *int16, stream *bool, billingType *int8, sessionID, platform string) (results []ModelStat, err error) {
	return r.getModelStatsWithFiltersBySource(ctx, startTime, endTime, userID, apiKeyID, accountID, groupID, requestType, stream, billingType, usagestats.ModelSourceRequested, sessionID, platform, hostedScopeAll)
}

// GetModelStatsWithFiltersBySource returns model statistics with optional filters and model source dimension.
// source: requested | upstream | mapping.
func (r *usageLogRepository) GetModelStatsWithFiltersBySource(ctx context.Context, startTime, endTime time.Time, userID, apiKeyID, accountID, groupID int64, requestType *int16, stream *bool, billingType *int8, source string, sessionID, platform string) (results []ModelStat, err error) {
	return r.getModelStatsWithFiltersBySource(ctx, startTime, endTime, userID, apiKeyID, accountID, groupID, requestType, stream, billingType, source, sessionID, platform, hostedScopeAll)
}

func (r *usageLogRepository) getModelStatsWithFiltersBySource(ctx context.Context, startTime, endTime time.Time, userID, apiKeyID, accountID, groupID int64, requestType *int16, stream *bool, billingType *int8, source string, sessionID, platform string, scope hostedScope) (results []ModelStat, err error) {
	actualCostExpr := "COALESCE(SUM(actual_cost), 0) as actual_cost"
	// 当仅按 account_id 聚合时，实际费用使用账号倍率（total_cost * account_rate_multiplier）。
	if accountID > 0 && userID == 0 && apiKeyID == 0 {
		actualCostExpr = "COALESCE(SUM(total_cost * COALESCE(account_rate_multiplier, 1)), 0) as actual_cost"
	}
	modelExpr := resolveModelDimensionExpression(source)

	query := fmt.Sprintf(`
		SELECT
			%s as model,
			COUNT(*) as requests,
			COALESCE(SUM(input_tokens), 0) as input_tokens,
			COALESCE(SUM(output_tokens), 0) as output_tokens,
			COALESCE(SUM(cache_creation_tokens), 0) as cache_creation_tokens,
			COALESCE(SUM(cache_read_tokens), 0) as cache_read_tokens,
			COALESCE(SUM(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens), 0) as total_tokens,
			COALESCE(SUM(total_cost), 0) as cost,
			%s
		FROM usage_logs
		WHERE created_at >= $1 AND created_at < $2
	`, modelExpr, actualCostExpr)

	args := []any{startTime, endTime}
	if userID > 0 {
		query += fmt.Sprintf(" AND user_id = $%d", len(args)+1)
		args = append(args, userID)
	}
	if apiKeyID > 0 {
		query += fmt.Sprintf(" AND api_key_id = $%d", len(args)+1)
		args = append(args, apiKeyID)
	}
	if accountID > 0 {
		query += fmt.Sprintf(" AND account_id = $%d", len(args)+1)
		args = append(args, accountID)
	}
	if groupID > 0 {
		query += fmt.Sprintf(" AND group_id = $%d", len(args)+1)
		args = append(args, groupID)
	}
	query, args = appendAccountPlatformQueryFilter(query, args, "account_id", platform)
	query, args = appendSessionIDQueryFilter(query, args, "session_id", sessionID)
	query, args = appendRequestTypeOrStreamQueryFilter(query, args, requestType, stream)
	if billingType != nil {
		query += fmt.Sprintf(" AND billing_type = $%d", len(args)+1)
		args = append(args, int16(*billingType))
	}
	query += scope.clause("metered_cost")
	query += fmt.Sprintf(" GROUP BY %s ORDER BY total_tokens DESC", modelExpr)

	rows, err := r.sql.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		// 保持主错误优先；仅在无错误时回传 Close 失败。
		// 同时清空返回值，避免误用不完整结果。
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = closeErr
			results = nil
		}
	}()

	results, err = scanModelStatsRows(rows)
	if err != nil {
		return nil, err
	}
	return results, nil
}

// GetGroupStatsWithFilters returns group usage statistics with optional filters
func (r *usageLogRepository) GetGroupStatsWithFilters(ctx context.Context, startTime, endTime time.Time, userID, apiKeyID, accountID, groupID int64, requestType *int16, stream *bool, billingType *int8, sessionID, platform string) (results []usagestats.GroupStat, err error) {
	query := `
		SELECT
			COALESCE(ul.group_id, 0) as group_id,
			COALESCE(g.name, '') as group_name,
			COUNT(*) as requests,
			COALESCE(SUM(ul.input_tokens + ul.output_tokens + ul.cache_creation_tokens + ul.cache_read_tokens), 0) as total_tokens,
			COALESCE(SUM(ul.total_cost), 0) as cost,
			COALESCE(SUM(ul.actual_cost), 0) as actual_cost
		FROM usage_logs ul
		LEFT JOIN groups g ON g.id = ul.group_id
		WHERE ul.created_at >= $1 AND ul.created_at < $2
	`

	args := []any{startTime, endTime}
	if userID > 0 {
		query += fmt.Sprintf(" AND ul.user_id = $%d", len(args)+1)
		args = append(args, userID)
	}
	if apiKeyID > 0 {
		query += fmt.Sprintf(" AND ul.api_key_id = $%d", len(args)+1)
		args = append(args, apiKeyID)
	}
	if accountID > 0 {
		query += fmt.Sprintf(" AND ul.account_id = $%d", len(args)+1)
		args = append(args, accountID)
	}
	if groupID > 0 {
		query += fmt.Sprintf(" AND ul.group_id = $%d", len(args)+1)
		args = append(args, groupID)
	}
	query, args = appendAccountPlatformQueryFilter(query, args, "ul.account_id", platform)
	query, args = appendSessionIDQueryFilter(query, args, "ul.session_id", sessionID)
	query, args = appendRequestTypeOrStreamQueryFilter(query, args, requestType, stream)
	if billingType != nil {
		query += fmt.Sprintf(" AND ul.billing_type = $%d", len(args)+1)
		args = append(args, int16(*billingType))
	}
	query += " GROUP BY ul.group_id, g.name ORDER BY total_tokens DESC"

	rows, err := r.sql.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = closeErr
			results = nil
		}
	}()

	results = make([]usagestats.GroupStat, 0)
	for rows.Next() {
		var row usagestats.GroupStat
		if err := rows.Scan(
			&row.GroupID,
			&row.GroupName,
			&row.Requests,
			&row.TotalTokens,
			&row.Cost,
			&row.ActualCost,
		); err != nil {
			return nil, err
		}
		results = append(results, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return results, nil
}

// GetUserBreakdownStats returns per-user usage breakdown within a specific dimension.
func (r *usageLogRepository) GetUserBreakdownStats(ctx context.Context, startTime, endTime time.Time, dim usagestats.UserBreakdownDimension, limit int) (results []usagestats.UserBreakdownItem, err error) {
	query := `
		SELECT
			COALESCE(ul.user_id, 0) as user_id,
			COALESCE(u.email, '') as email,
			COUNT(*) as requests,
			COALESCE(SUM(ul.input_tokens + ul.output_tokens + ul.cache_creation_tokens + ul.cache_read_tokens), 0) as total_tokens,
			COALESCE(SUM(ul.total_cost), 0) as cost,
			COALESCE(SUM(ul.actual_cost), 0) as actual_cost
		FROM usage_logs ul
		LEFT JOIN users u ON u.id = ul.user_id
		WHERE ul.created_at >= $1 AND ul.created_at < $2
	`
	args := []any{startTime, endTime}
	if dim.UserID > 0 {
		query += fmt.Sprintf(" AND ul.user_id = $%d", len(args)+1)
		args = append(args, dim.UserID)
	}
	if dim.APIKeyID > 0 {
		query += fmt.Sprintf(" AND ul.api_key_id = $%d", len(args)+1)
		args = append(args, dim.APIKeyID)
	}
	if dim.AccountID > 0 {
		query += fmt.Sprintf(" AND ul.account_id = $%d", len(args)+1)
		args = append(args, dim.AccountID)
	}

	if dim.GroupID > 0 {
		query += fmt.Sprintf(" AND ul.group_id = $%d", len(args)+1)
		args = append(args, dim.GroupID)
	}
	query, args = appendAccountPlatformQueryFilter(query, args, "ul.account_id", dim.Platform)
	if dim.Model != "" {
		query += fmt.Sprintf(" AND %s = $%d", resolveModelDimensionExpression(dim.ModelType), len(args)+1)
		args = append(args, dim.Model)
	}
	if dim.ModelFilter != "" {
		query += fmt.Sprintf(" AND ul.model = $%d", len(args)+1)
		args = append(args, dim.ModelFilter)
	}
	if dim.Endpoint != "" {
		col := resolveEndpointColumn(dim.EndpointType)
		query += fmt.Sprintf(" AND %s = $%d", col, len(args)+1)
		args = append(args, dim.Endpoint)
	}
	query, args = appendSessionIDQueryFilter(query, args, "ul.session_id", dim.SessionID)
	query, args = appendRequestTypeOrStreamQueryFilter(query, args, dim.RequestType, dim.Stream)
	if dim.BillingType != nil {
		query += fmt.Sprintf(" AND ul.billing_type = $%d", len(args)+1)
		args = append(args, int16(*dim.BillingType))
	}

	if dim.ExcludeHosted {
		query += hostedScopeExclude.clause("ul.metered_cost")
	}
	// Standard cost first: hosted rows' actual_cost is only the service fee (0 when free) but total_cost is the standard price.
	query += " GROUP BY ul.user_id, u.email ORDER BY cost DESC, actual_cost DESC, total_tokens DESC, user_id ASC"
	if limit > 0 {
		query += fmt.Sprintf(" LIMIT %d", limit)
	}

	rows, err := r.sql.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = closeErr
			results = nil
		}
	}()

	results = make([]usagestats.UserBreakdownItem, 0)
	for rows.Next() {
		var row usagestats.UserBreakdownItem
		if err := rows.Scan(
			&row.UserID,
			&row.Email,
			&row.Requests,
			&row.TotalTokens,
			&row.Cost,
			&row.ActualCost,
		); err != nil {
			return nil, err
		}
		results = append(results, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return results, nil
}

// GetAllGroupUsageSummary returns today's and cumulative actual_cost for every group.
// todayStart is the start-of-day in the caller's timezone (UTC-based).
// TODO(perf): This query scans ALL usage_logs rows for total_cost aggregation.
// When usage_logs exceeds ~1M rows, consider adding a short-lived cache (30s)
// or a materialized view / pre-aggregation table for cumulative costs.
func (r *usageLogRepository) GetAllGroupUsageSummary(ctx context.Context, todayStart time.Time) ([]usagestats.GroupUsageSummary, error) {
	query := `
		SELECT
			g.id AS group_id,
			COALESCE(SUM(ul.actual_cost), 0) AS total_cost,
			COALESCE(SUM(CASE WHEN ul.created_at >= $1 THEN ul.actual_cost ELSE 0 END), 0) AS today_cost
		FROM groups g
		LEFT JOIN usage_logs ul ON ul.group_id = g.id
		GROUP BY g.id
	`

	rows, err := r.sql.QueryContext(ctx, query, todayStart)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var results []usagestats.GroupUsageSummary
	for rows.Next() {
		var row usagestats.GroupUsageSummary
		if err := rows.Scan(&row.GroupID, &row.TotalCost, &row.TodayCost); err != nil {
			return nil, err
		}
		results = append(results, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return results, nil
}

// resolveModelDimensionExpression maps model source type to a safe SQL expression.
func resolveModelDimensionExpression(modelType string) string {
	switch usagestats.NormalizeModelSource(modelType) {
	case usagestats.ModelSourceUpstream:
		return "COALESCE(NULLIF(TRIM(upstream_model), ''), model)"
	case usagestats.ModelSourceMapping:
		return "(model || ' -> ' || COALESCE(NULLIF(TRIM(upstream_model), ''), model))"
	default:
		return "model"
	}
}

// resolveEndpointColumn maps endpoint type to the corresponding DB column name.
func resolveEndpointColumn(endpointType string) string {
	switch endpointType {
	case "upstream":
		return "ul.upstream_endpoint"
	case "path":
		return "ul.inbound_endpoint || ' -> ' || ul.upstream_endpoint"
	default:
		return "ul.inbound_endpoint"
	}
}

// GetGlobalStats gets usage statistics for all users within a time range
func (r *usageLogRepository) GetGlobalStats(ctx context.Context, startTime, endTime time.Time) (*UsageStats, error) {
	query := `
		SELECT
			COUNT(*) as total_requests,
			COALESCE(SUM(input_tokens), 0) as total_input_tokens,
			COALESCE(SUM(output_tokens), 0) as total_output_tokens,
			COALESCE(SUM(cache_creation_tokens + cache_read_tokens), 0) as total_cache_tokens,
			COALESCE(SUM(total_cost), 0) as total_cost,
			COALESCE(SUM(actual_cost), 0) as total_actual_cost,
			COALESCE(SUM(actual_cost) FILTER (WHERE billing_type = 0), 0) as total_balance_cost,
			COALESCE(SUM(actual_cost) FILTER (WHERE billing_type = 1), 0) as total_subscription_cost,
			COALESCE(SUM(actual_cost) FILTER (WHERE billing_type IS NULL OR billing_type NOT IN (0, 1)), 0) as total_unclassified_cost,
			COALESCE(AVG(duration_ms), 0) as avg_duration_ms
		FROM usage_logs
		WHERE created_at >= $1 AND created_at < $2
	`

	stats := &UsageStats{}
	if err := scanSingleRow(
		ctx,
		r.sql,
		query,
		[]any{startTime, endTime},
		&stats.TotalRequests,
		&stats.TotalInputTokens,
		&stats.TotalOutputTokens,
		&stats.TotalCacheTokens,
		&stats.TotalCost,
		&stats.TotalActualCost,
		&stats.TotalBalanceCost,
		&stats.TotalSubscriptionCost,
		&stats.TotalUnclassifiedCost,
		&stats.AverageDurationMs,
	); err != nil {
		return nil, err
	}
	stats.TotalTokens = stats.TotalInputTokens + stats.TotalOutputTokens + stats.TotalCacheTokens
	return stats, nil
}

// GetStatsWithFilters gets usage statistics with optional filters
func (r *usageLogRepository) GetStatsWithFilters(ctx context.Context, filters UsageLogFilters) (*UsageStats, error) {
	conditions := make([]string, 0, 9)
	args := make([]any, 0, 9)

	if filters.UserID > 0 {
		conditions = append(conditions, fmt.Sprintf("user_id = $%d", len(args)+1))
		args = append(args, filters.UserID)
	}
	if filters.APIKeyID > 0 {
		conditions = append(conditions, fmt.Sprintf("api_key_id = $%d", len(args)+1))
		args = append(args, filters.APIKeyID)
	}
	if filters.AccountID > 0 {
		conditions = append(conditions, fmt.Sprintf("account_id = $%d", len(args)+1))
		args = append(args, filters.AccountID)
	}
	if filters.GroupID > 0 {
		conditions = append(conditions, fmt.Sprintf("group_id = $%d", len(args)+1))
		args = append(args, filters.GroupID)
	}
	conditions, args = appendAccountPlatformWhereCondition(conditions, args, "account_id", filters.Platform)
	if filters.Model != "" {
		conditions = append(conditions, fmt.Sprintf("model = $%d", len(args)+1))
		args = append(args, filters.Model)
	}
	conditions, args = appendSessionIDWhereCondition(conditions, args, "session_id", filters.SessionID)
	conditions, args = appendRequestTypeOrStreamWhereCondition(conditions, args, filters.RequestType, filters.Stream)
	if filters.BillingType != nil {
		conditions = append(conditions, fmt.Sprintf("billing_type = $%d", len(args)+1))
		args = append(args, int16(*filters.BillingType))
	}
	if filters.StartTime != nil {
		conditions = append(conditions, fmt.Sprintf("created_at >= $%d", len(args)+1))
		args = append(args, *filters.StartTime)
	}
	if filters.EndTime != nil {
		conditions = append(conditions, fmt.Sprintf("created_at < $%d", len(args)+1))
		args = append(args, *filters.EndTime)
	}
	conditions, args = appendAccountSwitchWhereCondition(conditions, args, "usage_logs", filters)
	if filters.ModerationFlagged {
		conditions = append(conditions, flaggedUsagePredicate)
	}
	if filters.EntrypointFlagged {
		conditions = append(conditions, "client_entrypoint IS NOT NULL")
	}

	// Subscription revenue reuses every filter above, then prices each group's
	// subscription consumption (billing_type = 1 by history, hosted rows
	// excluded) with the group's current statistics-only rate. Groups without a
	// rate, and rows without a group, are reported as unpriced consumption.
	revenueConditions := append(append([]string{}, conditions...), "billing_type = 1", "metered_cost IS NULL")
	query := fmt.Sprintf(`
		WITH base AS (
			SELECT
				COUNT(*) as total_requests,
				COALESCE(SUM(input_tokens), 0) as total_input_tokens,
				COALESCE(SUM(output_tokens), 0) as total_output_tokens,
				COALESCE(SUM(cache_creation_tokens), 0) as total_cache_creation_tokens,
				COALESCE(SUM(cache_read_tokens), 0) as total_cache_read_tokens,
				COALESCE(SUM(cache_creation_tokens + cache_read_tokens), 0) as total_cache_tokens,
				COALESCE(SUM(total_cost), 0) as total_cost,
				COALESCE(SUM(actual_cost), 0) as total_actual_cost,
				COALESCE(SUM(actual_cost) FILTER (WHERE billing_type = 0), 0) as total_balance_cost,
				COALESCE(SUM(actual_cost) FILTER (WHERE billing_type = 1), 0) as total_subscription_cost,
				COALESCE(SUM(actual_cost) FILTER (WHERE billing_type IS NULL OR billing_type NOT IN (0, 1)), 0) as total_unclassified_cost,
				COALESCE(SUM(total_cost * COALESCE(account_rate_multiplier, 1)), 0) as total_account_cost,
				COALESCE(AVG(duration_ms), 0) as avg_duration_ms,
				SUM(metered_cost) as total_metered_cost
			FROM usage_logs
			%s
		),
		revenue AS (
			SELECT
				COALESCE(SUM(s.subscription_cost * g.subscription_revenue_rate), 0) as subscription_revenue,
				COALESCE(SUM(s.subscription_cost) FILTER (WHERE g.subscription_revenue_rate IS NULL), 0) as subscription_revenue_unpriced_cost
			FROM (
				SELECT group_id, SUM(actual_cost) as subscription_cost
				FROM usage_logs
				%s
				GROUP BY group_id
			) s
			LEFT JOIN groups g ON g.id = s.group_id
		)
		SELECT base.*, revenue.subscription_revenue, revenue.subscription_revenue_unpriced_cost
		FROM base CROSS JOIN revenue
	`, buildWhere(conditions), buildWhere(revenueConditions))

	stats := &UsageStats{}
	var totalAccountCost float64
	var meteredCost sql.NullFloat64
	var subscriptionRevenue, subscriptionRevenueUnpriced float64
	if err := scanSingleRow(
		ctx,
		r.sql,
		query,
		args,
		&stats.TotalRequests,
		&stats.TotalInputTokens,
		&stats.TotalOutputTokens,
		&stats.TotalCacheCreationTokens,
		&stats.TotalCacheReadTokens,
		&stats.TotalCacheTokens,
		&stats.TotalCost,
		&stats.TotalActualCost,
		&stats.TotalBalanceCost,
		&stats.TotalSubscriptionCost,
		&stats.TotalUnclassifiedCost,
		&totalAccountCost,
		&stats.AverageDurationMs,
		&meteredCost,
		&subscriptionRevenue,
		&subscriptionRevenueUnpriced,
	); err != nil {
		return nil, err
	}
	stats.TotalSubscriptionRevenue = &subscriptionRevenue
	stats.SubscriptionRevenueUnpricedCost = &subscriptionRevenueUnpriced
	// Admin-only query: account cost is always meaningful here. Hosted rows
	// carry account_rate_multiplier 0, so their reference usage is reported
	// separately as total_metered_cost (nil without hosted rows).
	stats.TotalAccountCost = &totalAccountCost
	if meteredCost.Valid {
		stats.TotalMeteredCost = &meteredCost.Float64
	}
	stats.TotalTokens = stats.TotalInputTokens + stats.TotalOutputTokens + stats.TotalCacheTokens

	// These distributions do not accept the moderation/entrypoint predicates.
	// Do not return unfiltered endpoint totals alongside a filtered summary.
	if filters.ModerationFlagged || filters.EntrypointFlagged {
		stats.Endpoints = []EndpointStat{}
		stats.UpstreamEndpoints = []EndpointStat{}
		stats.EndpointPaths = []EndpointStat{}
		return stats, nil
	}

	start := time.Unix(0, 0).UTC()
	if filters.StartTime != nil {
		start = *filters.StartTime
	}
	end := time.Now().UTC()
	if filters.EndTime != nil {
		end = *filters.EndTime
	}

	endpoints, endpointErr := r.GetEndpointStatsWithFilters(ctx, start, end, filters.UserID, filters.APIKeyID, filters.AccountID, filters.GroupID, filters.Model, filters.RequestType, filters.Stream, filters.BillingType, filters.SessionID, filters.Platform)
	if endpointErr != nil {
		logger.LegacyPrintf("repository.usage_log", "GetEndpointStatsWithFilters failed in GetStatsWithFilters: %v", endpointErr)
		endpoints = []EndpointStat{}
	}
	upstreamEndpoints, upstreamEndpointErr := r.GetUpstreamEndpointStatsWithFilters(ctx, start, end, filters.UserID, filters.APIKeyID, filters.AccountID, filters.GroupID, filters.Model, filters.RequestType, filters.Stream, filters.BillingType, filters.SessionID, filters.Platform)
	if upstreamEndpointErr != nil {
		logger.LegacyPrintf("repository.usage_log", "GetUpstreamEndpointStatsWithFilters failed in GetStatsWithFilters: %v", upstreamEndpointErr)
		upstreamEndpoints = []EndpointStat{}
	}
	endpointPaths, endpointPathErr := r.getEndpointPathStatsWithFilters(ctx, start, end, filters.UserID, filters.APIKeyID, filters.AccountID, filters.GroupID, filters.Model, filters.RequestType, filters.Stream, filters.BillingType, filters.SessionID, filters.Platform)
	if endpointPathErr != nil {
		logger.LegacyPrintf("repository.usage_log", "getEndpointPathStatsWithFilters failed in GetStatsWithFilters: %v", endpointPathErr)
		endpointPaths = []EndpointStat{}
	}
	stats.Endpoints = endpoints
	stats.UpstreamEndpoints = upstreamEndpoints
	stats.EndpointPaths = endpointPaths

	return stats, nil
}

// AccountUsageHistory represents daily usage history for an account
type AccountUsageHistory = usagestats.AccountUsageHistory

// AccountUsageSummary represents summary statistics for an account
type AccountUsageSummary = usagestats.AccountUsageSummary

// AccountUsageStatsResponse represents the full usage statistics response for an account
type AccountUsageStatsResponse = usagestats.AccountUsageStatsResponse

// EndpointStat represents endpoint usage statistics row.
type EndpointStat = usagestats.EndpointStat

func (r *usageLogRepository) getEndpointStatsByColumnWithFilters(ctx context.Context, endpointColumn string, startTime, endTime time.Time, userID, apiKeyID, accountID, groupID int64, model string, requestType *int16, stream *bool, billingType *int8, sessionID, platform string) (results []EndpointStat, err error) {
	actualCostExpr := "COALESCE(SUM(actual_cost), 0) as actual_cost"
	if accountID > 0 && userID == 0 && apiKeyID == 0 {
		actualCostExpr = "COALESCE(SUM(total_cost * COALESCE(account_rate_multiplier, 1)), 0) as actual_cost"
	}

	query := fmt.Sprintf(`
		SELECT
			COALESCE(NULLIF(TRIM(%s), ''), 'unknown') AS endpoint,
			COUNT(*) AS requests,
			COALESCE(SUM(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens), 0) AS total_tokens,
			COALESCE(SUM(total_cost), 0) as cost,
			%s
		FROM usage_logs
		WHERE created_at >= $1 AND created_at < $2
	`, endpointColumn, actualCostExpr)

	args := []any{startTime, endTime}
	if userID > 0 {
		query += fmt.Sprintf(" AND user_id = $%d", len(args)+1)
		args = append(args, userID)
	}
	if apiKeyID > 0 {
		query += fmt.Sprintf(" AND api_key_id = $%d", len(args)+1)
		args = append(args, apiKeyID)
	}
	if accountID > 0 {
		query += fmt.Sprintf(" AND account_id = $%d", len(args)+1)
		args = append(args, accountID)
	}
	if groupID > 0 {
		query += fmt.Sprintf(" AND group_id = $%d", len(args)+1)
		args = append(args, groupID)
	}
	query, args = appendAccountPlatformQueryFilter(query, args, "account_id", platform)
	if model != "" {
		query += fmt.Sprintf(" AND model = $%d", len(args)+1)
		args = append(args, model)
	}
	query, args = appendSessionIDQueryFilter(query, args, "session_id", sessionID)
	query, args = appendRequestTypeOrStreamQueryFilter(query, args, requestType, stream)
	if billingType != nil {
		query += fmt.Sprintf(" AND billing_type = $%d", len(args)+1)
		args = append(args, int16(*billingType))
	}
	query += " GROUP BY endpoint ORDER BY requests DESC"

	rows, err := r.sql.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = closeErr
			results = nil
		}
	}()

	results = make([]EndpointStat, 0)
	for rows.Next() {
		var row EndpointStat
		if err := rows.Scan(&row.Endpoint, &row.Requests, &row.TotalTokens, &row.Cost, &row.ActualCost); err != nil {
			return nil, err
		}
		results = append(results, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return results, nil
}

func (r *usageLogRepository) getEndpointPathStatsWithFilters(ctx context.Context, startTime, endTime time.Time, userID, apiKeyID, accountID, groupID int64, model string, requestType *int16, stream *bool, billingType *int8, sessionID, platform string) (results []EndpointStat, err error) {
	actualCostExpr := "COALESCE(SUM(actual_cost), 0) as actual_cost"
	if accountID > 0 && userID == 0 && apiKeyID == 0 {
		actualCostExpr = "COALESCE(SUM(total_cost * COALESCE(account_rate_multiplier, 1)), 0) as actual_cost"
	}

	query := fmt.Sprintf(`
		SELECT
			CONCAT(
				COALESCE(NULLIF(TRIM(inbound_endpoint), ''), 'unknown'),
				' -> ',
				COALESCE(NULLIF(TRIM(upstream_endpoint), ''), 'unknown')
			) AS endpoint,
			COUNT(*) AS requests,
			COALESCE(SUM(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens), 0) AS total_tokens,
			COALESCE(SUM(total_cost), 0) as cost,
			%s
		FROM usage_logs
		WHERE created_at >= $1 AND created_at < $2
	`, actualCostExpr)

	args := []any{startTime, endTime}
	if userID > 0 {
		query += fmt.Sprintf(" AND user_id = $%d", len(args)+1)
		args = append(args, userID)
	}
	if apiKeyID > 0 {
		query += fmt.Sprintf(" AND api_key_id = $%d", len(args)+1)
		args = append(args, apiKeyID)
	}
	if accountID > 0 {
		query += fmt.Sprintf(" AND account_id = $%d", len(args)+1)
		args = append(args, accountID)
	}
	if groupID > 0 {
		query += fmt.Sprintf(" AND group_id = $%d", len(args)+1)
		args = append(args, groupID)
	}
	query, args = appendAccountPlatformQueryFilter(query, args, "account_id", platform)
	if model != "" {
		query += fmt.Sprintf(" AND model = $%d", len(args)+1)
		args = append(args, model)
	}
	query, args = appendSessionIDQueryFilter(query, args, "session_id", sessionID)
	query, args = appendRequestTypeOrStreamQueryFilter(query, args, requestType, stream)
	if billingType != nil {
		query += fmt.Sprintf(" AND billing_type = $%d", len(args)+1)
		args = append(args, int16(*billingType))
	}
	query += " GROUP BY endpoint ORDER BY requests DESC"

	rows, err := r.sql.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = closeErr
			results = nil
		}
	}()

	results = make([]EndpointStat, 0)
	for rows.Next() {
		var row EndpointStat
		if err := rows.Scan(&row.Endpoint, &row.Requests, &row.TotalTokens, &row.Cost, &row.ActualCost); err != nil {
			return nil, err
		}
		results = append(results, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return results, nil
}

// GetEndpointStatsWithFilters returns inbound endpoint statistics with optional filters.
func (r *usageLogRepository) GetEndpointStatsWithFilters(ctx context.Context, startTime, endTime time.Time, userID, apiKeyID, accountID, groupID int64, model string, requestType *int16, stream *bool, billingType *int8, sessionID, platform string) ([]EndpointStat, error) {
	return r.getEndpointStatsByColumnWithFilters(ctx, "inbound_endpoint", startTime, endTime, userID, apiKeyID, accountID, groupID, model, requestType, stream, billingType, sessionID, platform)
}

// GetUpstreamEndpointStatsWithFilters returns upstream endpoint statistics with optional filters.
func (r *usageLogRepository) GetUpstreamEndpointStatsWithFilters(ctx context.Context, startTime, endTime time.Time, userID, apiKeyID, accountID, groupID int64, model string, requestType *int16, stream *bool, billingType *int8, sessionID, platform string) ([]EndpointStat, error) {
	return r.getEndpointStatsByColumnWithFilters(ctx, "upstream_endpoint", startTime, endTime, userID, apiKeyID, accountID, groupID, model, requestType, stream, billingType, sessionID, platform)
}

// GetAccountUsageStats returns comprehensive usage statistics for an account over a time range
func (r *usageLogRepository) GetAccountUsageStats(ctx context.Context, accountID int64, startTime, endTime time.Time) (resp *AccountUsageStatsResponse, err error) {
	// Count calendar days touched by [start, end), including partial days.
	daysCount := accountStatsCalendarDays(startTime, endTime)

	// Rows are pre-aggregated per (day, group) so the revenue parts can price
	// subscription usage with each group's current rate (same rules as
	// accountStatsSQL: hosted rows excluded, no rate / no group = unpriced).
	query := `
		WITH per_group AS (
			SELECT
				TO_CHAR(created_at AT TIME ZONE $4, 'YYYY-MM-DD') as date,
				group_id,
				COUNT(*) as requests,
				SUM(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens) as tokens,
				SUM(total_cost) as cost,
				SUM(total_cost * COALESCE(account_rate_multiplier, 1)) as actual_cost,
				SUM(actual_cost) as user_cost,
				COUNT(*) FILTER (WHERE metered_cost IS NOT NULL) as hosted_requests,
				SUM(metered_cost) as hosted_cost,
				SUM(actual_cost) FILTER (WHERE billing_type = 1 AND metered_cost IS NULL) as subscription_cost,
				SUM(actual_cost) FILTER (WHERE billing_type = 0) as balance_cost, -- includes hosted service fees (zero for free hosted groups)
				SUM(actual_cost) FILTER (WHERE (billing_type IS NULL OR billing_type NOT IN (0, 1)) AND metered_cost IS NULL) as unclassified_cost
			FROM usage_logs
			WHERE account_id = $1 AND created_at >= $2 AND created_at < $3
			GROUP BY date, group_id
		)
		SELECT
			p.date,
			COALESCE(SUM(p.requests), 0)::bigint as requests,
			COALESCE(SUM(p.tokens), 0)::bigint as tokens,
			COALESCE(SUM(p.cost), 0) as cost,
			COALESCE(SUM(p.actual_cost), 0) as actual_cost,
			COALESCE(SUM(p.user_cost), 0) as user_cost,
			COALESCE(SUM(p.hosted_requests), 0)::bigint as hosted_requests,
			COALESCE(SUM(p.hosted_cost), 0) as hosted_cost,
			COALESCE(SUM(p.subscription_cost * g.subscription_revenue_rate), 0) as subscription_revenue,
			COALESCE(SUM(p.subscription_cost) FILTER (WHERE g.subscription_revenue_rate IS NULL), 0) as subscription_revenue_unpriced_cost,
			COALESCE(SUM(p.balance_cost), 0) as balance_cost,
			COALESCE(SUM(p.subscription_cost), 0) as subscription_cost,
			COALESCE(SUM(p.unclassified_cost), 0) as unclassified_cost
		FROM per_group p
		LEFT JOIN groups g ON g.id = p.group_id
		GROUP BY p.date
		ORDER BY p.date ASC
	`

	rows, err := r.sql.QueryContext(ctx, query, accountID, startTime, endTime, startTime.Location().String())
	if err != nil {
		return nil, err
	}
	defer func() {
		// 保持主错误优先；仅在无错误时回传 Close 失败。
		// 同时清空返回值，避免误用不完整结果。
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = closeErr
			resp = nil
		}
	}()

	history := make([]AccountUsageHistory, 0)
	var totalHostedRequests int64
	var totalHostedCost float64
	for rows.Next() {
		var date string
		var requests int64
		var tokens int64
		var cost float64
		var actualCost float64
		var userCost float64
		var hostedRequests int64
		var hostedCost float64
		var revenue usagestats.SubscriptionRevenueStats
		if err = rows.Scan(&date, &requests, &tokens, &cost, &actualCost, &userCost, &hostedRequests, &hostedCost,
			&revenue.SubscriptionRevenue, &revenue.SubscriptionRevenueUnpricedCost,
			&revenue.BalanceCost, &revenue.SubscriptionCost, &revenue.UnclassifiedCost); err != nil {
			return nil, err
		}
		totalHostedRequests += hostedRequests
		totalHostedCost += hostedCost
		t, _ := time.Parse("2006-01-02", date)
		history = append(history, AccountUsageHistory{
			Date:       date,
			Label:      t.Format("01/02"),
			Requests:   requests,
			Tokens:     tokens,
			Cost:       cost,
			ActualCost: actualCost,
			UserCost:   userCost,
			Revenue:    revenue,
		})
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}

	var totalAccountCost, totalUserCost, totalStandardCost float64
	var totalRequests, totalTokens int64
	var totalRevenue usagestats.SubscriptionRevenueStats
	var highestCostDay, highestRequestDay *AccountUsageHistory

	for i := range history {
		h := &history[i]
		totalAccountCost += h.ActualCost
		totalUserCost += h.UserCost
		totalStandardCost += h.Cost
		totalRequests += h.Requests
		totalTokens += h.Tokens
		totalRevenue.Add(h.Revenue)

		if highestCostDay == nil || h.ActualCost > highestCostDay.ActualCost {
			highestCostDay = h
		}
		if highestRequestDay == nil || h.Requests > highestRequestDay.Requests {
			highestRequestDay = h
		}
	}

	actualDaysUsed := len(history)
	divisor := max(actualDaysUsed, 1)

	avgQuery := "SELECT COALESCE(AVG(duration_ms), 0) as avg_duration_ms FROM usage_logs WHERE account_id = $1 AND created_at >= $2 AND created_at < $3"
	var avgDuration float64
	if err := scanSingleRow(ctx, r.sql, avgQuery, []any{accountID, startTime, endTime}, &avgDuration); err != nil {
		return nil, err
	}

	summary := AccountUsageSummary{
		Days:              daysCount,
		ActualDaysUsed:    actualDaysUsed,
		TotalCost:         totalAccountCost,
		TotalUserCost:     totalUserCost,
		TotalStandardCost: totalStandardCost,
		TotalHostedReqs:   totalHostedRequests,
		TotalHostedCost:   totalHostedCost,
		TotalRequests:     totalRequests,
		TotalTokens:       totalTokens,
		AvgDailyCost:      totalAccountCost / float64(divisor),
		AvgDailyUserCost:  totalUserCost / float64(divisor),
		AvgDailyRequests:  float64(totalRequests) / float64(divisor),
		AvgDailyTokens:    float64(totalTokens) / float64(divisor),
		AvgDurationMs:     avgDuration,
		Revenue:           totalRevenue,
	}

	todayStr := time.Now().In(startTime.Location()).Format("2006-01-02")
	for i := range history {
		if history[i].Date == todayStr {
			summary.Today = &struct {
				Date     string                              `json:"date"`
				Cost     float64                             `json:"cost"`
				UserCost float64                             `json:"user_cost"`
				Requests int64                               `json:"requests"`
				Tokens   int64                               `json:"tokens"`
				Revenue  usagestats.SubscriptionRevenueStats `json:"revenue"`
			}{
				Date:     history[i].Date,
				Cost:     history[i].ActualCost,
				UserCost: history[i].UserCost,
				Requests: history[i].Requests,
				Tokens:   history[i].Tokens,
				Revenue:  history[i].Revenue,
			}
			break
		}
	}

	if highestCostDay != nil {
		summary.HighestCostDay = &struct {
			Date     string                              `json:"date"`
			Label    string                              `json:"label"`
			Cost     float64                             `json:"cost"`
			UserCost float64                             `json:"user_cost"`
			Requests int64                               `json:"requests"`
			Revenue  usagestats.SubscriptionRevenueStats `json:"revenue"`
		}{
			Date:     highestCostDay.Date,
			Label:    highestCostDay.Label,
			Cost:     highestCostDay.ActualCost,
			UserCost: highestCostDay.UserCost,
			Requests: highestCostDay.Requests,
			Revenue:  highestCostDay.Revenue,
		}
	}

	if highestRequestDay != nil {
		summary.HighestRequestDay = &struct {
			Date     string                              `json:"date"`
			Label    string                              `json:"label"`
			Requests int64                               `json:"requests"`
			Cost     float64                             `json:"cost"`
			UserCost float64                             `json:"user_cost"`
			Revenue  usagestats.SubscriptionRevenueStats `json:"revenue"`
		}{
			Date:     highestRequestDay.Date,
			Label:    highestRequestDay.Label,
			Requests: highestRequestDay.Requests,
			Cost:     highestRequestDay.ActualCost,
			UserCost: highestRequestDay.UserCost,
			Revenue:  highestRequestDay.Revenue,
		}
	}

	models, err := r.GetModelStatsWithFilters(ctx, startTime, endTime, 0, 0, accountID, 0, nil, nil, nil, "", "")
	if err != nil {
		models = []ModelStat{}
	}
	endpoints, endpointErr := r.GetEndpointStatsWithFilters(ctx, startTime, endTime, 0, 0, accountID, 0, "", nil, nil, nil, "", "")
	if endpointErr != nil {
		logger.LegacyPrintf("repository.usage_log", "GetEndpointStatsWithFilters failed in GetAccountUsageStats: %v", endpointErr)
		endpoints = []EndpointStat{}
	}
	upstreamEndpoints, upstreamEndpointErr := r.GetUpstreamEndpointStatsWithFilters(ctx, startTime, endTime, 0, 0, accountID, 0, "", nil, nil, nil, "", "")
	if upstreamEndpointErr != nil {
		logger.LegacyPrintf("repository.usage_log", "GetUpstreamEndpointStatsWithFilters failed in GetAccountUsageStats: %v", upstreamEndpointErr)
		upstreamEndpoints = []EndpointStat{}
	}

	resp = &AccountUsageStatsResponse{
		History:           history,
		Summary:           summary,
		Models:            models,
		Endpoints:         endpoints,
		UpstreamEndpoints: upstreamEndpoints,
	}
	return resp, nil
}

func (r *usageLogRepository) listUsageLogsWithPagination(ctx context.Context, whereClause string, args []any, params pagination.PaginationParams) ([]service.UsageLog, *pagination.PaginationResult, error) {
	countQuery := "SELECT COUNT(*) FROM usage_logs " + whereClause
	var total int64
	if err := scanSingleRow(ctx, r.sql, countQuery, args, &total); err != nil {
		return nil, nil, err
	}

	limitPos := len(args) + 1
	offsetPos := len(args) + 2
	listArgs := append(append([]any{}, args...), params.Limit(), params.Offset())
	query := fmt.Sprintf("SELECT %s FROM usage_logs %s ORDER BY id DESC LIMIT $%d OFFSET $%d", usageLogSelectColumns, whereClause, limitPos, offsetPos)
	logs, err := r.queryUsageLogsWithEffectiveReasoningEffort(ctx, query, listArgs...)
	if err != nil {
		return nil, nil, err
	}
	return logs, paginationResultFromTotal(total, params), nil
}

func (r *usageLogRepository) listUsageLogsWithFastPagination(ctx context.Context, whereClause string, args []any, params pagination.PaginationParams) ([]service.UsageLog, *pagination.PaginationResult, error) {
	limit := params.Limit()
	offset := params.Offset()

	limitPos := len(args) + 1
	offsetPos := len(args) + 2
	listArgs := append(append([]any{}, args...), limit+1, offset)
	query := fmt.Sprintf("SELECT %s FROM usage_logs %s ORDER BY id DESC LIMIT $%d OFFSET $%d", usageLogSelectColumns, whereClause, limitPos, offsetPos)

	logs, err := r.queryUsageLogsWithEffectiveReasoningEffort(ctx, query, listArgs...)
	if err != nil {
		return nil, nil, err
	}

	hasMore := false
	if len(logs) > limit {
		hasMore = true
		logs = logs[:limit]
	}

	total := int64(offset) + int64(len(logs))
	if hasMore {
		// 只保证“还有下一页”，避免对超大表做全量 COUNT(*)。
		total = int64(offset) + int64(limit) + 1
	}

	return logs, paginationResultFromTotal(total, params), nil
}

func (r *usageLogRepository) queryUsageLogs(ctx context.Context, query string, args ...any) (logs []service.UsageLog, err error) {
	rows, err := r.sql.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if rows == nil {
			return
		}
		// 保持主错误优先；仅在无错误时回传 Close 失败。
		// 同时清空返回值，避免误用不完整结果。
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = closeErr
			logs = nil
		}
	}()

	logs = make([]service.UsageLog, 0)
	for rows.Next() {
		var log *service.UsageLog
		log, err = scanUsageLog(rows)
		if err != nil {
			return nil, err
		}
		logs = append(logs, *log)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if closeErr := rows.Close(); closeErr != nil {
		return nil, closeErr
	}
	rows = nil
	return logs, nil
}

func (r *usageLogRepository) queryUsageLogsWithEffectiveReasoningEffort(ctx context.Context, query string, args ...any) ([]service.UsageLog, error) {
	logs, err := r.queryUsageLogs(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	if err := r.hydrateUsageLogEffectiveReasoningEffort(ctx, logs); err != nil {
		return nil, err
	}
	return logs, nil
}

type usageLogReasoningEffortTarget struct {
	index     int
	apiKeyID  int64
	sessionID string
	model     string
	createdAt time.Time
}

func (r *usageLogRepository) hydrateUsageLogEffectiveReasoningEffort(ctx context.Context, logs []service.UsageLog) error {
	if len(logs) == 0 {
		return nil
	}

	targets := make([]usageLogReasoningEffortTarget, 0)
	for i := range logs {
		if logs[i].ReasoningEffort != nil && strings.TrimSpace(*logs[i].ReasoningEffort) != "" {
			logs[i].ReasoningEffortEffective = logs[i].ReasoningEffort
			continue
		}
		if !shouldInheritUsageLogReasoningEffort(logs[i]) {
			continue
		}
		targets = append(targets, usageLogReasoningEffortTarget{
			index:     i,
			apiKeyID:  logs[i].APIKeyID,
			sessionID: strings.TrimSpace(*logs[i].SessionID),
			model:     strings.TrimSpace(logs[i].Model),
			createdAt: logs[i].CreatedAt,
		})
	}
	if len(targets) == 0 {
		return nil
	}

	var values strings.Builder
	args := make([]any, 0, len(targets)*5+3)
	for i, target := range targets {
		if i > 0 {
			_, _ = values.WriteString(", ")
		}
		base := len(args) + 1
		_, _ = values.WriteString(fmt.Sprintf("($%d::int, $%d::bigint, $%d::text, $%d::text, $%d::timestamptz)", base, base+1, base+2, base+3, base+4))
		args = append(args, target.index, target.apiKeyID, target.sessionID, target.model, target.createdAt)
	}

	streamTypeArg := len(args) + 1
	unknownTypeArg := len(args) + 2
	windowSecondsArg := len(args) + 3
	args = append(args,
		int16(service.RequestTypeStream),
		int16(service.RequestTypeUnknown),
		int64(usageLogReasoningEffortInheritanceWindow/time.Second),
	)

	query := fmt.Sprintf(`
WITH target(input_idx, api_key_id, session_id, model, created_at) AS (
  VALUES %s
)
SELECT target.input_idx, ref.reasoning_effort
FROM target
JOIN LATERAL (
  SELECT u.reasoning_effort
  FROM usage_logs u
  WHERE u.api_key_id = target.api_key_id
    AND u.session_id = target.session_id
    AND u.model = target.model
    AND u.inbound_endpoint = '/v1/messages'
    AND u.reasoning_effort IS NOT NULL
    AND btrim(u.reasoning_effort) <> ''
    AND (
      u.request_type = $%d
      OR (u.request_type = $%d AND u.stream = TRUE AND u.openai_ws_mode = FALSE)
    )
    AND u.created_at BETWEEN target.created_at - ($%d::bigint * INTERVAL '1 second')
                         AND target.created_at + ($%d::bigint * INTERVAL '1 second')
  ORDER BY ABS(EXTRACT(EPOCH FROM (u.created_at - target.created_at))), u.id DESC
  LIMIT 1
) ref ON TRUE
`, values.String(), streamTypeArg, unknownTypeArg, windowSecondsArg, windowSecondsArg)

	rows, err := r.sql.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var (
			inputIdx int
			effort   string
		)
		if err := rows.Scan(&inputIdx, &effort); err != nil {
			return err
		}
		if inputIdx < 0 || inputIdx >= len(logs) || strings.TrimSpace(effort) == "" {
			continue
		}
		value := effort
		logs[inputIdx].ReasoningEffortEffective = &value
		logs[inputIdx].ReasoningEffortInherited = true
	}
	return rows.Err()
}

func shouldInheritUsageLogReasoningEffort(log service.UsageLog) bool {
	if log.APIKeyID <= 0 || log.SessionID == nil || strings.TrimSpace(*log.SessionID) == "" {
		return false
	}
	if strings.TrimSpace(log.Model) == "" || log.CreatedAt.IsZero() {
		return false
	}
	if log.InboundEndpoint == nil || strings.TrimSpace(*log.InboundEndpoint) != "/v1/messages" {
		return false
	}
	return log.EffectiveRequestType() == service.RequestTypeSync
}

func (r *usageLogRepository) hydrateUsageLogAssociations(ctx context.Context, logs []service.UsageLog) error {
	// 关联数据使用 Ent 批量加载，避免把复杂 SQL 继续膨胀。
	if len(logs) == 0 {
		return nil
	}

	ids := collectUsageLogIDs(logs)
	users, err := r.loadUsers(ctx, ids.userIDs)
	if err != nil {
		return err
	}
	apiKeys, err := r.loadAPIKeys(ctx, ids.apiKeyIDs)
	if err != nil {
		return err
	}
	accounts, err := r.loadAccounts(ctx, ids.accountIDs)
	if err != nil {
		return err
	}
	groups, err := r.loadGroups(ctx, ids.groupIDs)
	if err != nil {
		return err
	}
	subs, err := r.loadSubscriptions(ctx, ids.subscriptionIDs)
	if err != nil {
		return err
	}

	for i := range logs {
		if user, ok := users[logs[i].UserID]; ok {
			logs[i].User = user
		}
		if key, ok := apiKeys[logs[i].APIKeyID]; ok {
			logs[i].APIKey = key
		}
		if acc, ok := accounts[logs[i].AccountID]; ok {
			logs[i].Account = acc
		}
		if logs[i].GroupID != nil {
			if group, ok := groups[*logs[i].GroupID]; ok {
				logs[i].Group = group
			}
		}
		if logs[i].SubscriptionID != nil {
			if sub, ok := subs[*logs[i].SubscriptionID]; ok {
				logs[i].Subscription = sub
			}
		}
	}
	return nil
}

type usageLogSessionKey struct {
	apiKeyID  int64
	groupID   int64
	sessionID string
}

func usageLogSessionKeyFromLog(log service.UsageLog) (usageLogSessionKey, bool) {
	if log.SessionID == nil {
		return usageLogSessionKey{}, false
	}
	sessionID := strings.TrimSpace(*log.SessionID)
	if sessionID == "" {
		return usageLogSessionKey{}, false
	}
	var groupID int64
	if log.GroupID != nil {
		groupID = *log.GroupID
	}
	return usageLogSessionKey{apiKeyID: log.APIKeyID, groupID: groupID, sessionID: sessionID}, true
}

func (r *usageLogRepository) hydrateUsageLogSessionAccounts(ctx context.Context, logs []service.UsageLog, filters UsageLogFilters) error {
	if len(logs) == 0 {
		return nil
	}

	sessionSet := make(map[string]struct{})
	apiKeySet := make(map[int64]struct{})
	hasSession := false
	for i := range logs {
		key, ok := usageLogSessionKeyFromLog(logs[i])
		if !ok {
			continue
		}
		hasSession = true
		sessionSet[key.sessionID] = struct{}{}
		apiKeySet[key.apiKeyID] = struct{}{}
	}
	if !hasSession {
		return nil
	}

	sessionIDs := make([]string, 0, len(sessionSet))
	for sessionID := range sessionSet {
		sessionIDs = append(sessionIDs, sessionID)
	}
	apiKeyIDs := setToSlice(apiKeySet)

	var startArg any
	var endArg any
	if filters.StartTime != nil {
		startArg = *filters.StartTime
	}
	if filters.EndTime != nil {
		endArg = *filters.EndTime
	}

	rows, err := r.sql.QueryContext(ctx, `
SELECT
  ul.api_key_id,
  COALESCE(ul.group_id, 0) AS group_key,
  ul.session_id,
  ul.account_id,
  COALESCE(a.name, '') AS account_name
FROM usage_logs ul
LEFT JOIN accounts a ON a.id = ul.account_id
WHERE ul.session_id = ANY($1)
  AND ul.api_key_id = ANY($2)
  AND ($3::timestamptz IS NULL OR ul.created_at >= $3)
  AND ($4::timestamptz IS NULL OR ul.created_at < $4)
GROUP BY ul.api_key_id, COALESCE(ul.group_id, 0), ul.session_id, ul.account_id, a.name
ORDER BY MIN(ul.created_at), ul.account_id
`, pq.Array(sessionIDs), pq.Array(apiKeyIDs), startArg, endArg)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()

	type accountContext struct {
		accounts []service.UsageLogSessionAccount
	}
	contexts := make(map[usageLogSessionKey]*accountContext)
	for rows.Next() {
		var (
			apiKeyID    int64
			groupID     int64
			sessionID   string
			accountID   int64
			accountName string
		)
		if err := rows.Scan(&apiKeyID, &groupID, &sessionID, &accountID, &accountName); err != nil {
			return err
		}
		key := usageLogSessionKey{apiKeyID: apiKeyID, groupID: groupID, sessionID: sessionID}
		ctx := contexts[key]
		if ctx == nil {
			ctx = &accountContext{}
			contexts[key] = ctx
		}
		ctx.accounts = append(ctx.accounts, service.UsageLogSessionAccount{
			ID:   accountID,
			Name: accountName,
		})
	}
	if err := rows.Err(); err != nil {
		return err
	}

	for i := range logs {
		key, ok := usageLogSessionKeyFromLog(logs[i])
		if !ok {
			continue
		}
		ctx := contexts[key]
		if ctx == nil {
			continue
		}
		logs[i].SessionAccountCount = len(ctx.accounts)
		logs[i].SessionAccounts = append([]service.UsageLogSessionAccount(nil), ctx.accounts...)
	}
	return nil
}

func (r *usageLogRepository) hydrateUsageLogFailoverEvents(ctx context.Context, logs []service.UsageLog) error {
	if len(logs) == 0 {
		return nil
	}

	requestIndex := make(map[string][]int)
	requestIDs := make([]string, 0, len(logs))
	for i := range logs {
		requestID := strings.TrimSpace(logs[i].RequestID)
		if requestID == "" {
			continue
		}
		if _, exists := requestIndex[requestID]; !exists {
			requestIDs = append(requestIDs, requestID)
		}
		requestIndex[requestID] = append(requestIndex[requestID], i)
	}
	if len(requestIDs) == 0 {
		return nil
	}

	rows, err := r.sql.QueryContext(ctx, `
SELECT
  oe.request_id,
  COALESCE(oe.account_id, 0) AS source_account_id,
  COALESCE(a.name, '') AS source_account_name,
  COALESCE(oe.upstream_status_code, 0) AS upstream_status_code,
  COALESCE(oe.error_type, '') AS error_type,
  COALESCE(oe.error_source, '') AS error_source,
  LEFT(COALESCE(oe.error_message, ''), 240) AS error_message,
  LEFT(COALESCE(NULLIF(oe.upstream_error_detail, ''), NULLIF(oe.upstream_error_message, ''), ''), 1000) AS upstream_detail,
  oe.created_at
FROM ops_error_logs oe
LEFT JOIN accounts a ON a.id = oe.account_id
WHERE oe.request_id = ANY($1)
  AND oe.status_code >= 200
  AND oe.status_code < 300
  AND oe.error_phase = 'upstream'
  AND oe.error_type = 'upstream_error'
  AND oe.error_message LIKE 'Recovered upstream error%'
ORDER BY oe.created_at, oe.id
`, pq.Array(requestIDs))
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var (
			requestID         string
			sourceAccountID   int64
			sourceAccountName string
			statusCode        int
			errorType         string
			errorSource       string
			message           string
			detail            string
			createdAt         time.Time
		)
		if err := rows.Scan(
			&requestID,
			&sourceAccountID,
			&sourceAccountName,
			&statusCode,
			&errorType,
			&errorSource,
			&message,
			&detail,
			&createdAt,
		); err != nil {
			return err
		}
		event := service.UsageLogFailoverEvent{
			SourceAccountID:   sourceAccountID,
			SourceAccountName: sourceAccountName,
			StatusCode:        statusCode,
			ErrorType:         errorType,
			ErrorSource:       errorSource,
			Message:           message,
			Detail:            detail,
			CreatedAt:         createdAt,
		}
		for _, idx := range requestIndex[requestID] {
			logs[idx].FailoverEvents = append(logs[idx].FailoverEvents, event)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return nil
}

type usageLogIDs struct {
	userIDs         []int64
	apiKeyIDs       []int64
	accountIDs      []int64
	groupIDs        []int64
	subscriptionIDs []int64
}

func collectUsageLogIDs(logs []service.UsageLog) usageLogIDs {
	idSet := func() map[int64]struct{} { return make(map[int64]struct{}) }

	userIDs := idSet()
	apiKeyIDs := idSet()
	accountIDs := idSet()
	groupIDs := idSet()
	subscriptionIDs := idSet()

	for i := range logs {
		userIDs[logs[i].UserID] = struct{}{}
		apiKeyIDs[logs[i].APIKeyID] = struct{}{}
		accountIDs[logs[i].AccountID] = struct{}{}
		if logs[i].GroupID != nil {
			groupIDs[*logs[i].GroupID] = struct{}{}
		}
		if logs[i].SubscriptionID != nil {
			subscriptionIDs[*logs[i].SubscriptionID] = struct{}{}
		}
	}

	return usageLogIDs{
		userIDs:         setToSlice(userIDs),
		apiKeyIDs:       setToSlice(apiKeyIDs),
		accountIDs:      setToSlice(accountIDs),
		groupIDs:        setToSlice(groupIDs),
		subscriptionIDs: setToSlice(subscriptionIDs),
	}
}

func (r *usageLogRepository) loadUsers(ctx context.Context, ids []int64) (map[int64]*service.User, error) {
	out := make(map[int64]*service.User)
	if len(ids) == 0 {
		return out, nil
	}
	models, err := r.client.User.Query().Where(dbuser.IDIn(ids...)).All(ctx)
	if err != nil {
		return nil, err
	}
	for _, m := range models {
		out[m.ID] = userEntityToService(m)
	}
	return out, nil
}

func (r *usageLogRepository) loadAPIKeys(ctx context.Context, ids []int64) (map[int64]*service.APIKey, error) {
	out := make(map[int64]*service.APIKey)
	if len(ids) == 0 {
		return out, nil
	}
	models, err := r.client.APIKey.Query().Where(dbapikey.IDIn(ids...)).All(ctx)
	if err != nil {
		return nil, err
	}
	for _, m := range models {
		out[m.ID] = apiKeyEntityToService(m)
	}
	return out, nil
}

func (r *usageLogRepository) loadAccounts(ctx context.Context, ids []int64) (map[int64]*service.Account, error) {
	out := make(map[int64]*service.Account)
	if len(ids) == 0 {
		return out, nil
	}
	models, err := r.client.Account.Query().Where(dbaccount.IDIn(ids...)).All(ctx)
	if err != nil {
		return nil, err
	}
	for _, m := range models {
		out[m.ID] = accountEntityToService(m)
	}
	return out, nil
}

func (r *usageLogRepository) loadGroups(ctx context.Context, ids []int64) (map[int64]*service.Group, error) {
	out := make(map[int64]*service.Group)
	if len(ids) == 0 {
		return out, nil
	}
	models, err := r.client.Group.Query().Where(dbgroup.IDIn(ids...)).All(ctx)
	if err != nil {
		return nil, err
	}
	for _, m := range models {
		out[m.ID] = groupEntityToService(m)
	}
	return out, nil
}

func (r *usageLogRepository) loadSubscriptions(ctx context.Context, ids []int64) (map[int64]*service.UserSubscription, error) {
	out := make(map[int64]*service.UserSubscription)
	if len(ids) == 0 {
		return out, nil
	}
	models, err := r.client.UserSubscription.Query().Where(dbusersub.IDIn(ids...)).All(ctx)
	if err != nil {
		return nil, err
	}
	for _, m := range models {
		out[m.ID] = userSubscriptionEntityToService(m)
	}
	return out, nil
}

func scanUsageLog(scanner interface{ Scan(...any) error }) (*service.UsageLog, error) {
	var (
		id                            int64
		userID                        int64
		apiKeyID                      int64
		accountID                     int64
		requestID                     sql.NullString
		sessionID                     sql.NullString
		model                         string
		upstreamModel                 sql.NullString
		groupID                       sql.NullInt64
		subscriptionID                sql.NullInt64
		inputTokens                   int
		outputTokens                  int
		cacheCreationTokens           int
		cacheReadTokens               int
		cacheCreation5m               int
		cacheCreation1h               int
		inputCost                     float64
		outputCost                    float64
		cacheCreationCost             float64
		cacheCreation5mCost           float64
		cacheCreation1hCost           float64
		cacheReadCost                 float64
		totalCost                     float64
		actualCost                    float64
		rateMultiplier                float64
		accountRateMultiplier         sql.NullFloat64
		billingType                   int16
		requestTypeRaw                int16
		stream                        bool
		openaiWSMode                  bool
		durationMs                    sql.NullInt64
		firstTokenMs                  sql.NullInt64
		userAgent                     sql.NullString
		ipAddress                     sql.NullString
		imageCount                    int
		imageSize                     sql.NullString
		mediaType                     sql.NullString
		serviceTier                   sql.NullString
		reasoningEffort               sql.NullString
		inboundEndpoint               sql.NullString
		upstreamEndpoint              sql.NullString
		cacheTTLOverridden            bool
		createdAt                     time.Time
		modelRateMultiplier           float64
		accountPaygDiscountMultiplier float64
		userPaygDiscountMultiplier    float64
		pricingSnapshot               []byte
		meteredCost                   sql.NullFloat64
		smartSwitch                   []byte
		stopReason                    sql.NullString
		clientAttestation             sql.NullInt16
		clientEntrypoint              []byte
		requestBodyBytes              sql.NullInt64
		accountOwnerUserID            sql.NullInt64
		marketPricingMode             sql.NullString
		resaleRate                    sql.NullFloat64
		buyerCost                     sql.NullFloat64
	)

	if err := scanner.Scan(
		&id,
		&userID,
		&apiKeyID,
		&accountID,
		&requestID,
		&sessionID,
		&model,
		&upstreamModel,
		&groupID,
		&subscriptionID,
		&inputTokens,
		&outputTokens,
		&cacheCreationTokens,
		&cacheReadTokens,
		&cacheCreation5m,
		&cacheCreation1h,
		&inputCost,
		&outputCost,
		&cacheCreationCost,
		&cacheCreation5mCost,
		&cacheCreation1hCost,
		&cacheReadCost,
		&totalCost,
		&actualCost,
		&rateMultiplier,
		&accountRateMultiplier,
		&billingType,
		&requestTypeRaw,
		&stream,
		&openaiWSMode,
		&durationMs,
		&firstTokenMs,
		&userAgent,
		&ipAddress,
		&imageCount,
		&imageSize,
		&mediaType,
		&serviceTier,
		&reasoningEffort,
		&inboundEndpoint,
		&upstreamEndpoint,
		&cacheTTLOverridden,
		&createdAt,
		&modelRateMultiplier,
		&accountPaygDiscountMultiplier,
		&userPaygDiscountMultiplier,
		&pricingSnapshot,
		&meteredCost,
		&smartSwitch,
		&stopReason,
		&clientAttestation,
		&clientEntrypoint,
		&requestBodyBytes,
		&accountOwnerUserID,
		&marketPricingMode,
		&resaleRate,
		&buyerCost,
	); err != nil {
		return nil, err
	}

	log := &service.UsageLog{
		ID:                            id,
		UserID:                        userID,
		APIKeyID:                      apiKeyID,
		AccountID:                     accountID,
		Model:                         model,
		InputTokens:                   inputTokens,
		OutputTokens:                  outputTokens,
		CacheCreationTokens:           cacheCreationTokens,
		CacheReadTokens:               cacheReadTokens,
		CacheCreation5mTokens:         cacheCreation5m,
		CacheCreation1hTokens:         cacheCreation1h,
		InputCost:                     inputCost,
		OutputCost:                    outputCost,
		CacheCreationCost:             cacheCreationCost,
		CacheCreation5mCost:           cacheCreation5mCost,
		CacheCreation1hCost:           cacheCreation1hCost,
		CacheReadCost:                 cacheReadCost,
		TotalCost:                     totalCost,
		ActualCost:                    actualCost,
		MeteredCost:                   nullFloat64Ptr(meteredCost),
		ResaleRate:                    nullFloat64Ptr(resaleRate),
		BuyerCost:                     nullFloat64Ptr(buyerCost),
		RateMultiplier:                rateMultiplier,
		ModelRateMultiplier:           &modelRateMultiplier,
		AccountPaygDiscountMultiplier: &accountPaygDiscountMultiplier,
		UserPaygDiscountMultiplier:    &userPaygDiscountMultiplier,
		AccountRateMultiplier:         nullFloat64Ptr(accountRateMultiplier),
		BillingType:                   int8(billingType),
		RequestType:                   service.RequestTypeFromInt16(requestTypeRaw),
		ImageCount:                    imageCount,
		CacheTTLOverridden:            cacheTTLOverridden,
		CreatedAt:                     createdAt,
	}
	if len(smartSwitch) > 0 {
		if err := json.Unmarshal(smartSwitch, &log.SmartSwitch); err != nil {
			return nil, err
		}
	}
	if len(pricingSnapshot) > 0 {
		if err := json.Unmarshal(pricingSnapshot, &log.PricingSnapshot); err != nil {
			return nil, fmt.Errorf("decode pricing snapshot: %w", err)
		}
	}
	// 先回填 legacy 字段，再基于 legacy + request_type 计算最终请求类型，保证历史数据兼容。
	log.Stream = stream
	log.OpenAIWSMode = openaiWSMode
	log.RequestType = log.EffectiveRequestType()
	log.Stream, log.OpenAIWSMode = service.ApplyLegacyRequestFields(log.RequestType, stream, openaiWSMode)

	if requestID.Valid {
		log.RequestID = requestID.String
	}
	if sessionID.Valid {
		log.SessionID = &sessionID.String
	}
	if groupID.Valid {
		value := groupID.Int64
		log.GroupID = &value
	}
	if subscriptionID.Valid {
		value := subscriptionID.Int64
		log.SubscriptionID = &value
	}
	if durationMs.Valid {
		value := int(durationMs.Int64)
		log.DurationMs = &value
	}
	if firstTokenMs.Valid {
		value := int(firstTokenMs.Int64)
		log.FirstTokenMs = &value
	}
	if userAgent.Valid {
		log.UserAgent = &userAgent.String
	}
	if ipAddress.Valid {
		log.IPAddress = &ipAddress.String
	}
	if imageSize.Valid {
		log.ImageSize = &imageSize.String
	}
	if mediaType.Valid {
		log.MediaType = &mediaType.String
	}
	if serviceTier.Valid {
		log.ServiceTier = &serviceTier.String
	}
	if reasoningEffort.Valid {
		log.ReasoningEffort = &reasoningEffort.String
	}
	if inboundEndpoint.Valid {
		log.InboundEndpoint = &inboundEndpoint.String
	}
	if upstreamEndpoint.Valid {
		log.UpstreamEndpoint = &upstreamEndpoint.String
	}
	if upstreamModel.Valid {
		log.UpstreamModel = &upstreamModel.String
	}
	if stopReason.Valid {
		log.StopReason = &stopReason.String
	}
	if clientAttestation.Valid {
		value := clientAttestation.Int16
		log.ClientAttestation = &value
	}
	if len(clientEntrypoint) > 0 {
		var flag service.ClientEntrypointFlag
		if err := json.Unmarshal(clientEntrypoint, &flag); err == nil {
			log.ClientEntrypoint = &flag
		}
	}
	if accountOwnerUserID.Valid {
		ownerID := accountOwnerUserID.Int64
		log.AccountOwnerUserID = &ownerID
	}
	if requestBodyBytes.Valid {
		value := requestBodyBytes.Int64
		log.RequestBodyBytes = &value
	}
	if marketPricingMode.Valid {
		value := marketPricingMode.String
		log.MarketPricingMode = &value
	}

	return log, nil
}

func scanTrendRows(rows *sql.Rows) ([]TrendDataPoint, error) {
	results := make([]TrendDataPoint, 0)
	for rows.Next() {
		var row TrendDataPoint
		if err := rows.Scan(
			&row.Date,
			&row.Requests,
			&row.InputTokens,
			&row.OutputTokens,
			&row.CacheCreationTokens,
			&row.CacheReadTokens,
			&row.TotalTokens,
			&row.Cost,
			&row.ActualCost,
		); err != nil {
			return nil, err
		}
		results = append(results, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return results, nil
}

func scanModelStatsRows(rows *sql.Rows) ([]ModelStat, error) {
	results := make([]ModelStat, 0)
	for rows.Next() {
		var row ModelStat
		if err := rows.Scan(
			&row.Model,
			&row.Requests,
			&row.InputTokens,
			&row.OutputTokens,
			&row.CacheCreationTokens,
			&row.CacheReadTokens,
			&row.TotalTokens,
			&row.Cost,
			&row.ActualCost,
		); err != nil {
			return nil, err
		}
		results = append(results, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return results, nil
}

func buildWhere(conditions []string) string {
	if len(conditions) == 0 {
		return ""
	}
	return "WHERE " + strings.Join(conditions, " AND ")
}

func appendRequestTypeOrStreamWhereCondition(conditions []string, args []any, requestType *int16, stream *bool) ([]string, []any) {
	if requestType != nil {
		condition, conditionArgs := buildRequestTypeFilterCondition(len(args)+1, *requestType)
		conditions = append(conditions, condition)
		args = append(args, conditionArgs...)
		return conditions, args
	}
	if stream != nil {
		conditions = append(conditions, fmt.Sprintf("stream = $%d", len(args)+1))
		args = append(args, *stream)
	}
	return conditions, args
}

func appendRequestTypeOrStreamQueryFilter(query string, args []any, requestType *int16, stream *bool) (string, []any) {
	if requestType != nil {
		condition, conditionArgs := buildRequestTypeFilterCondition(len(args)+1, *requestType)
		query += " AND " + condition
		args = append(args, conditionArgs...)
		return query, args
	}
	if stream != nil {
		query += fmt.Sprintf(" AND stream = $%d", len(args)+1)
		args = append(args, *stream)
	}
	return query, args
}

func appendSessionIDWhereCondition(conditions []string, args []any, column, sessionID string) ([]string, []any) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return conditions, args
	}
	condition, arg := buildSessionIDFilterCondition(column, len(args)+1, sessionID)
	conditions = append(conditions, condition)
	args = append(args, arg)
	return conditions, args
}

func appendAccountSwitchWhereCondition(conditions []string, args []any, table string, filters UsageLogFilters) ([]string, []any) {
	if !filters.AccountSwitch {
		return conditions, args
	}

	table = strings.TrimSpace(table)
	if table == "" {
		table = "usage_logs"
	}

	subConditions := []string{
		fmt.Sprintf("sw.session_id = %s.session_id", table),
		fmt.Sprintf("sw.api_key_id = %s.api_key_id", table),
		fmt.Sprintf("COALESCE(sw.group_id, 0) = COALESCE(%s.group_id, 0)", table),
	}
	if filters.StartTime != nil {
		subConditions = append(subConditions, fmt.Sprintf("sw.created_at >= $%d", len(args)+1))
		args = append(args, *filters.StartTime)
	}
	if filters.EndTime != nil {
		subConditions = append(subConditions, fmt.Sprintf("sw.created_at < $%d", len(args)+1))
		args = append(args, *filters.EndTime)
	}

	condition := fmt.Sprintf(`%[1]s.session_id IS NOT NULL AND %[1]s.session_id <> '' AND EXISTS (
  SELECT 1
  FROM usage_logs sw
  WHERE %[2]s
  GROUP BY sw.api_key_id, COALESCE(sw.group_id, 0), sw.session_id
  HAVING COUNT(DISTINCT sw.account_id) > 1
)`, table, strings.Join(subConditions, " AND "))
	conditions = append(conditions, condition)
	return conditions, args
}

// buildAccountPlatformCondition restricts usage rows to those served by an
// account of the given platform. Soft-deleted accounts are deliberately
// included so historical usage stays filterable after an account is removed.
func buildAccountPlatformCondition(column string, argIndex int) string {
	return fmt.Sprintf("%s IN (SELECT id FROM accounts WHERE platform = $%d)", column, argIndex)
}

func appendAccountPlatformWhereCondition(conditions []string, args []any, column, platform string) ([]string, []any) {
	if platform == "" {
		return conditions, args
	}
	conditions = append(conditions, buildAccountPlatformCondition(column, len(args)+1))
	args = append(args, platform)
	return conditions, args
}

func appendAccountPlatformQueryFilter(query string, args []any, column, platform string) (string, []any) {
	if platform == "" {
		return query, args
	}
	query += " AND " + buildAccountPlatformCondition(column, len(args)+1)
	args = append(args, platform)
	return query, args
}

func appendSessionIDQueryFilter(query string, args []any, column, sessionID string) (string, []any) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return query, args
	}
	condition, arg := buildSessionIDFilterCondition(column, len(args)+1, sessionID)
	query += " AND " + condition
	args = append(args, arg)
	return query, args
}

func buildSessionIDFilterCondition(column string, argIndex int, sessionID string) (string, any) {
	if isFullUUIDSessionID(sessionID) {
		return fmt.Sprintf("%s = $%d", column, argIndex), sessionID
	}
	return fmt.Sprintf(`%s LIKE $%d ESCAPE '\'`, column, argIndex), escapeSQLLikePrefix(sessionID) + "%"
}

func isFullUUIDSessionID(value string) bool {
	if len(value) != 36 {
		return false
	}
	for i, ch := range value {
		switch i {
		case 8, 13, 18, 23:
			if ch != '-' {
				return false
			}
		default:
			if !isHexRune(ch) {
				return false
			}
		}
	}
	return true
}

func isHexRune(ch rune) bool {
	return (ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F')
}

func escapeSQLLikePrefix(value string) string {
	value = strings.ReplaceAll(value, `\`, `\\`)
	value = strings.ReplaceAll(value, `%`, `\%`)
	value = strings.ReplaceAll(value, `_`, `\_`)
	return value
}

// buildRequestTypeFilterCondition 在 request_type 过滤时兼容 legacy 字段，避免历史数据漏查。
func buildRequestTypeFilterCondition(startArgIndex int, requestType int16) (string, []any) {
	normalized := service.RequestTypeFromInt16(requestType)
	requestTypeArg := int16(normalized)
	switch normalized {
	case service.RequestTypeSync:
		return fmt.Sprintf("(request_type = $%d OR (request_type = %d AND stream = FALSE AND openai_ws_mode = FALSE))", startArgIndex, int16(service.RequestTypeUnknown)), []any{requestTypeArg}
	case service.RequestTypeStream:
		return fmt.Sprintf("(request_type = $%d OR (request_type = %d AND stream = TRUE AND openai_ws_mode = FALSE))", startArgIndex, int16(service.RequestTypeUnknown)), []any{requestTypeArg}
	case service.RequestTypeWSV2:
		return fmt.Sprintf("(request_type = $%d OR (request_type = %d AND openai_ws_mode = TRUE))", startArgIndex, int16(service.RequestTypeUnknown)), []any{requestTypeArg}
	default:
		return fmt.Sprintf("request_type = $%d", startArgIndex), []any{requestTypeArg}
	}
}

func nullInt64(v *int64) sql.NullInt64 {
	if v == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: *v, Valid: true}
}

func nullInt(v *int) sql.NullInt64 {
	if v == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: int64(*v), Valid: true}
}

func nullFloat64Ptr(v sql.NullFloat64) *float64 {
	if !v.Valid {
		return nil
	}
	out := v.Float64
	return &out
}

func nullString(v *string) sql.NullString {
	if v == nil || *v == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: *v, Valid: true}
}

func setToSlice(set map[int64]struct{}) []int64 {
	out := make([]int64, 0, len(set))
	for id := range set {
		out = append(out, id)
	}
	return out
}

func pricingSnapshotJSON(snapshot *service.PricingSnapshot) any {
	if snapshot == nil {
		return nil
	}
	body, err := json.Marshal(snapshot)
	if err != nil {
		return nil
	}
	return string(body)
}

func (r *usageLogRepository) ListRecentPricingModels(ctx context.Context) ([]string, error) {
	rows, err := r.sql.QueryContext(ctx, `SELECT COALESCE(pricing_snapshot->>'billed_model',model) AS billed_model
 FROM usage_logs WHERE created_at >= NOW() - INTERVAL '24 hours'
 GROUP BY COALESCE(pricing_snapshot->>'billed_model',model) ORDER BY MAX(created_at) DESC LIMIT 100`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	models := []string{}
	for rows.Next() {
		var model string
		if err := rows.Scan(&model); err != nil {
			return nil, err
		}
		models = append(models, model)
	}
	return models, rows.Err()
}

// ListBilledPricingModels returns every model name billing priced since a
// time: the snapshot's billed model, or the request model for rows without
// one (per-image billing). Used when the price feed changes.
func (r *usageLogRepository) ListBilledPricingModels(ctx context.Context, since time.Time) ([]string, error) {
	rows, err := r.sql.QueryContext(ctx, `SELECT DISTINCT LOWER(TRIM(COALESCE(NULLIF(TRIM(pricing_snapshot->>'billed_model'), ''), model)))
 FROM usage_logs WHERE created_at >= $1`, since)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	models := []string{}
	for rows.Next() {
		var model string
		if err := rows.Scan(&model); err != nil {
			return nil, err
		}
		if model != "" {
			models = append(models, model)
		}
	}
	return models, rows.Err()
}

// accountStatsCalendarDays respects DST and the exclusive upper bound.
func accountStatsCalendarDays(start, end time.Time) int {
	if !start.Before(end) {
		return 0
	}
	loc := start.Location()
	day := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, loc)
	days := 0
	for day.Before(end) {
		days++
		day = day.AddDate(0, 0, 1)
	}
	return days
}

func smartSwitchTraceJSON(trace *domain.KeySmartSwitchTrace) any {
	if trace == nil {
		return nil
	}
	data, _ := json.Marshal(trace)
	return string(data)
}

func nullInt16(v *int16) sql.NullInt16 {
	if v == nil {
		return sql.NullInt16{}
	}
	return sql.NullInt16{Int16: *v, Valid: true}
}

// clientEntrypointJSON encodes usage_logs.client_entrypoint; nil stores NULL.
func clientEntrypointJSON(flag *service.ClientEntrypointFlag) any {
	if flag == nil {
		return nil
	}
	data, err := json.Marshal(flag)
	if err != nil {
		return nil
	}
	return string(data)
}
