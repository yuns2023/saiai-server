package repository

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

// 会话限制缓存常量定义
//
// 设计说明：
// 使用 Redis 有序集合（Sorted Set）跟踪每个账号的活跃会话：
// - Key: session_limit:account:{accountID}
// - Member: sessionUUID（从 metadata.user_id 中提取）
// - Score: Unix 时间戳（会话最后活跃时间）
//
// 通过 ZREMRANGEBYSCORE 自动清理过期会话，无需手动管理 TTL
const (
	// 会话限制键前缀
	// 格式: session_limit:account:{accountID}
	sessionLimitKeyPrefix = "session_limit:account:"

	// 窗口费用缓存键前缀
	// 格式: window_cost:account:{accountID}
	windowCostKeyPrefix = "window_cost:account:"

	// 窗口费用缓存 TTL（30秒）
	windowCostCacheTTL = 30 * time.Second
)

var (
	// registerSessionScript 注册会话活动
	// 使用 Redis TIME 命令获取服务器时间，避免多实例时钟不同步
	// KEYS[1] = session_limit:account:{accountID}
	// ARGV[1] = maxSessions
	// ARGV[2] = idleTimeout（秒）
	// ARGV[3] = sessionUUID
	// 返回: 1 = 允许, 0 = 拒绝
	registerSessionScript = redis.NewScript(`
		local key = KEYS[1]
		local maxSessions = tonumber(ARGV[1])
		local idleTimeout = tonumber(ARGV[2])
		local sessionUUID = ARGV[3]

		-- 使用 Redis 服务器时间，确保多实例时钟一致
		local timeResult = redis.call('TIME')
		local now = tonumber(timeResult[1])
		local expireBefore = now - idleTimeout

		-- 清理过期会话
		redis.call('ZREMRANGEBYSCORE', key, '-inf', expireBefore)

		-- 检查会话是否已存在（支持刷新时间戳）
		local exists = redis.call('ZSCORE', key, sessionUUID)
		if exists ~= false then
			-- 会话已存在，刷新时间戳
			redis.call('ZADD', key, now, sessionUUID)
			redis.call('EXPIRE', key, idleTimeout + 60)
			return 1
		end

		-- 检查是否达到会话数量上限
		local count = redis.call('ZCARD', key)
		if count < maxSessions then
			-- 未达上限，添加新会话
			redis.call('ZADD', key, now, sessionUUID)
			redis.call('EXPIRE', key, idleTimeout + 60)
			return 1
		end

		-- 达到上限，拒绝新会话
		return 0
	`)

	// refreshSessionScript 刷新会话时间戳
	// KEYS[1] = session_limit:account:{accountID}
	// ARGV[1] = idleTimeout（秒）
	// ARGV[2] = sessionUUID
	refreshSessionScript = redis.NewScript(`
		local key = KEYS[1]
		local idleTimeout = tonumber(ARGV[1])
		local sessionUUID = ARGV[2]

		local timeResult = redis.call('TIME')
		local now = tonumber(timeResult[1])

		-- 检查会话是否存在
		local exists = redis.call('ZSCORE', key, sessionUUID)
		if exists ~= false then
			redis.call('ZADD', key, now, sessionUUID)
			redis.call('EXPIRE', key, idleTimeout + 60)
		end
		return 1
	`)

	// touchSessionScript 清理过期成员后无条件写入/刷新会话时间戳并续期键 TTL
	// KEYS[1] = session_limit:account:{accountID}
	// ARGV[1] = idleTimeout（秒）
	// ARGV[2] = sessionUUID
	touchSessionScript = redis.NewScript(`
		local key = KEYS[1]
		local idleTimeout = tonumber(ARGV[1])
		local sessionUUID = ARGV[2]

		local timeResult = redis.call('TIME')
		local now = tonumber(timeResult[1])
		local expireBefore = now - idleTimeout

		redis.call('ZREMRANGEBYSCORE', key, '-inf', expireBefore)
		redis.call('ZADD', key, now, sessionUUID)
		redis.call('EXPIRE', key, idleTimeout + 60)
		return 1
	`)

	// getOldestSessionRetryAfterScript 清理过期会话后计算腾出新会话空位所需的剩余秒数
	// KEYS[1] = session_limit:account:{accountID}
	// ARGV[1] = idleTimeout（秒）
	// ARGV[2] = maxSessions（<= 0 时按 rank=0 计算）
	// 返回: 0 = 无活跃会话或未满额, >= 1 = 腾出空位剩余秒数
	getOldestSessionRetryAfterScript = redis.NewScript(`
		local key = KEYS[1]
		local idleTimeout = tonumber(ARGV[1])
		local maxSessions = tonumber(ARGV[2]) or 0

		local timeResult = redis.call('TIME')
		local now = tonumber(timeResult[1])
		local expireBefore = now - idleTimeout

		redis.call('ZREMRANGEBYSCORE', key, '-inf', expireBefore)
		local count = redis.call('ZCARD', key)
		if count == 0 then
			return 0
		end
		if maxSessions > 0 and count < maxSessions then
			return 0
		end

		local rank = 0
		if maxSessions > 0 and count > maxSessions then
			rank = count - maxSessions
		end

		local target = redis.call('ZRANGE', key, rank, rank, 'WITHSCORES')
		if #target < 2 then
			return 0
		end

		local targetScore = tonumber(target[2])
		local remaining = targetScore + idleTimeout - now
		if remaining < 1 then
			return 1
		end
		return math.ceil(remaining)
	`)

	// getAccountSessionStatusScript 原子清理过期会话后同时返回活跃总数与指定会话是否存在
	// KEYS[1] = session_limit:account:{accountID}
	// ARGV[1] = idleTimeout（秒）
	// ARGV[2] = sessionUUID（可为空）
	// 返回: {count, hasSession(0|1)}
	getAccountSessionStatusScript = redis.NewScript(`
		local key = KEYS[1]
		local idleTimeout = tonumber(ARGV[1])
		local sessionUUID = ARGV[2]

		local timeResult = redis.call('TIME')
		local now = tonumber(timeResult[1])
		local expireBefore = now - idleTimeout

		redis.call('ZREMRANGEBYSCORE', key, '-inf', expireBefore)
		local count = redis.call('ZCARD', key)
		local hasSession = 0
		if sessionUUID ~= '' then
			if redis.call('ZSCORE', key, sessionUUID) ~= false then
				hasSession = 1
			end
		end
		return {count, hasSession}
	`)

	// getActiveSessionCountScript 获取活跃会话数
	// KEYS[1] = session_limit:account:{accountID}
	// ARGV[1] = idleTimeout（秒）
	getActiveSessionCountScript = redis.NewScript(`
		local key = KEYS[1]
		local idleTimeout = tonumber(ARGV[1])

		local timeResult = redis.call('TIME')
		local now = tonumber(timeResult[1])
		local expireBefore = now - idleTimeout

		-- 清理过期会话
		redis.call('ZREMRANGEBYSCORE', key, '-inf', expireBefore)

		return redis.call('ZCARD', key)
	`)

	// isSessionActiveScript 检查会话是否活跃
	// KEYS[1] = session_limit:account:{accountID}
	// ARGV[1] = idleTimeout（秒）
	// ARGV[2] = sessionUUID
	isSessionActiveScript = redis.NewScript(`
		local key = KEYS[1]
		local idleTimeout = tonumber(ARGV[1])
		local sessionUUID = ARGV[2]

		local timeResult = redis.call('TIME')
		local now = tonumber(timeResult[1])
		local expireBefore = now - idleTimeout

		-- 获取会话的时间戳
		local score = redis.call('ZSCORE', key, sessionUUID)
		if score == false then
			return 0
		end

		-- 检查是否过期
		if tonumber(score) <= expireBefore then
			return 0
		end

		return 1
	`)
)

type sessionLimitCache struct {
	rdb                *redis.Client
	defaultIdleTimeout time.Duration // 默认空闲超时（用于 GetActiveSessionCount）
}

// NewSessionLimitCache 创建会话限制缓存
// defaultIdleTimeoutMinutes: 默认空闲超时时间（分钟），用于无参数查询
func NewSessionLimitCache(rdb *redis.Client, defaultIdleTimeoutMinutes int) service.SessionLimitCache {
	if defaultIdleTimeoutMinutes <= 0 {
		defaultIdleTimeoutMinutes = 5 // 默认 5 分钟
	}

	// 预加载 Lua 脚本到 Redis，避免 Pipeline 中出现 NOSCRIPT 错误
	ctx := context.Background()
	scripts := []*redis.Script{
		registerSessionScript,
		refreshSessionScript,
		touchSessionScript,
		getOldestSessionRetryAfterScript,
		getAccountSessionStatusScript,
		getActiveSessionCountScript,
		isSessionActiveScript,
	}
	for _, script := range scripts {
		if err := script.Load(ctx, rdb).Err(); err != nil {
			log.Printf("[SessionLimitCache] Failed to preload Lua script: %v", err)
		}
	}

	return &sessionLimitCache{
		rdb:                rdb,
		defaultIdleTimeout: time.Duration(defaultIdleTimeoutMinutes) * time.Minute,
	}
}

// sessionLimitKey 生成会话限制的 Redis 键
func sessionLimitKey(accountID int64) string {
	return fmt.Sprintf("%s%d", sessionLimitKeyPrefix, accountID)
}

// windowCostKey 生成窗口费用缓存的 Redis 键
func windowCostKey(accountID int64) string {
	return fmt.Sprintf("%s%d", windowCostKeyPrefix, accountID)
}

// RegisterSession 注册会话活动
func (c *sessionLimitCache) RegisterSession(ctx context.Context, accountID int64, sessionUUID string, maxSessions int, idleTimeout time.Duration) (bool, error) {
	if sessionUUID == "" || maxSessions <= 0 {
		return true, nil // 无效参数，默认允许
	}

	key := sessionLimitKey(accountID)
	idleTimeoutSeconds := int(idleTimeout.Seconds())
	if idleTimeoutSeconds <= 0 {
		idleTimeoutSeconds = int(c.defaultIdleTimeout.Seconds())
	}

	result, err := registerSessionScript.Run(ctx, c.rdb, []string{key}, maxSessions, idleTimeoutSeconds, sessionUUID).Int()
	if err != nil {
		return true, err // 失败开放：缓存错误时允许请求通过
	}
	return result == 1, nil
}

// RefreshSession 刷新会话时间戳
func (c *sessionLimitCache) RefreshSession(ctx context.Context, accountID int64, sessionUUID string, idleTimeout time.Duration) error {
	if sessionUUID == "" {
		return nil
	}

	key := sessionLimitKey(accountID)
	idleTimeoutSeconds := int(idleTimeout.Seconds())
	if idleTimeoutSeconds <= 0 {
		idleTimeoutSeconds = int(c.defaultIdleTimeout.Seconds())
	}

	_, err := refreshSessionScript.Run(ctx, c.rdb, []string{key}, idleTimeoutSeconds, sessionUUID).Result()
	return err
}

// TouchSession 清理过期会话后无条件写入/刷新会话时间戳并续期键 TTL
func (c *sessionLimitCache) TouchSession(ctx context.Context, accountID int64, sessionUUID string, idleTimeout time.Duration) error {
	if sessionUUID == "" {
		return nil
	}

	key := sessionLimitKey(accountID)
	idleTimeoutSeconds := int(idleTimeout.Seconds())
	if idleTimeoutSeconds <= 0 {
		idleTimeoutSeconds = int(c.defaultIdleTimeout.Seconds())
	}

	_, err := touchSessionScript.Run(ctx, c.rdb, []string{key}, idleTimeoutSeconds, sessionUUID).Result()
	return err
}

func isRedisNoScriptError(err error) bool {
	return err != nil && strings.Contains(strings.ToUpper(err.Error()), "NOSCRIPT")
}

func (c *sessionLimitCache) execScriptPipelineWithReload(
	ctx context.Context,
	script *redis.Script,
	build func(pipe redis.Pipeliner) map[int64]*redis.Cmd,
) (map[int64]*redis.Cmd, error) {
	runOnce := func() (map[int64]*redis.Cmd, error) {
		pipe := c.rdb.Pipeline()
		cmds := build(pipe)
		_, execErr := pipe.Exec(ctx)
		return cmds, execErr
	}

	cmds, execErr := runOnce()
	needReload := isRedisNoScriptError(execErr)
	if !needReload {
		for _, cmd := range cmds {
			if isRedisNoScriptError(cmd.Err()) {
				needReload = true
				break
			}
		}
	}
	if needReload && script != nil {
		if loadErr := script.Load(ctx, c.rdb).Err(); loadErr != nil {
			return cmds, loadErr
		}
		cmds, execErr = runOnce()
	}

	var firstErr error
	for _, cmd := range cmds {
		if err := cmd.Err(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if firstErr == nil && execErr != nil && execErr != redis.Nil {
		firstErr = execErr
	}
	return cmds, firstErr
}

// RemoveSession 从账号活跃会话集合中移除指定会话
func (c *sessionLimitCache) RemoveSession(ctx context.Context, accountID int64, sessionUUID string) error {
	if sessionUUID == "" {
		return nil
	}
	return c.rdb.ZRem(ctx, sessionLimitKey(accountID), sessionUUID).Err()
}

// GetOldestSessionRetryAfterBatch 批量计算各账号腾出新会话空位所需的剩余等待时间
func (c *sessionLimitCache) GetOldestSessionRetryAfterBatch(ctx context.Context, accountIDs []int64, idleTimeouts map[int64]time.Duration, maxSessions map[int64]int) (map[int64]time.Duration, error) {
	if len(accountIDs) == 0 {
		return make(map[int64]time.Duration), nil
	}

	results := make(map[int64]time.Duration, len(accountIDs))
	cmds, firstErr := c.execScriptPipelineWithReload(ctx, getOldestSessionRetryAfterScript, func(pipe redis.Pipeliner) map[int64]*redis.Cmd {
		m := make(map[int64]*redis.Cmd, len(accountIDs))
		for _, accountID := range accountIDs {
			key := sessionLimitKey(accountID)
			idleTimeout := c.defaultIdleTimeout
			if idleTimeouts != nil {
				if t, ok := idleTimeouts[accountID]; ok && t > 0 {
					idleTimeout = t
				}
			}
			maxSess := 0
			if maxSessions != nil {
				if v, ok := maxSessions[accountID]; ok && v > 0 {
					maxSess = v
				}
			}
			m[accountID] = getOldestSessionRetryAfterScript.Run(ctx, pipe, []string{key}, int(idleTimeout.Seconds()), maxSess)
		}
		return m
	})

	for accountID, cmd := range cmds {
		if seconds, err := cmd.Int64(); err == nil {
			if seconds > 0 {
				results[accountID] = time.Duration(seconds) * time.Second
			} else {
				results[accountID] = 0
			}
		}
	}

	return results, firstErr
}

// GetActiveSessionCount 获取活跃会话数
func (c *sessionLimitCache) GetActiveSessionCount(ctx context.Context, accountID int64) (int, error) {
	key := sessionLimitKey(accountID)
	idleTimeoutSeconds := int(c.defaultIdleTimeout.Seconds())

	result, err := getActiveSessionCountScript.Run(ctx, c.rdb, []string{key}, idleTimeoutSeconds).Int()
	if err != nil {
		return 0, err
	}
	return result, nil
}

// GetActiveSessionCountBatch 批量获取多个账号的活跃会话数
func (c *sessionLimitCache) GetActiveSessionCountBatch(ctx context.Context, accountIDs []int64, idleTimeouts map[int64]time.Duration) (map[int64]int, error) {
	if len(accountIDs) == 0 {
		return make(map[int64]int), nil
	}

	results := make(map[int64]int, len(accountIDs))
	cmds, firstErr := c.execScriptPipelineWithReload(ctx, getActiveSessionCountScript, func(pipe redis.Pipeliner) map[int64]*redis.Cmd {
		m := make(map[int64]*redis.Cmd, len(accountIDs))
		for _, accountID := range accountIDs {
			key := sessionLimitKey(accountID)
			idleTimeout := c.defaultIdleTimeout
			if idleTimeouts != nil {
				if t, ok := idleTimeouts[accountID]; ok && t > 0 {
					idleTimeout = t
				}
			}
			m[accountID] = getActiveSessionCountScript.Run(ctx, pipe, []string{key}, int(idleTimeout.Seconds()))
		}
		return m
	})

	for accountID, cmd := range cmds {
		if result, err := cmd.Int(); err == nil {
			results[accountID] = result
		}
	}

	return results, firstErr
}

// GetAccountSessionStatusBatch 原子批量获取每个账号的活跃会话数及指定 sessionUUID 是否已存在
func (c *sessionLimitCache) GetAccountSessionStatusBatch(ctx context.Context, accountIDs []int64, idleTimeouts map[int64]time.Duration, sessionUUID string) (map[int64]service.SessionAccountStatus, error) {
	if len(accountIDs) == 0 {
		return make(map[int64]service.SessionAccountStatus), nil
	}

	results := make(map[int64]service.SessionAccountStatus, len(accountIDs))
	cmds, firstErr := c.execScriptPipelineWithReload(ctx, getAccountSessionStatusScript, func(pipe redis.Pipeliner) map[int64]*redis.Cmd {
		m := make(map[int64]*redis.Cmd, len(accountIDs))
		for _, accountID := range accountIDs {
			key := sessionLimitKey(accountID)
			idleTimeout := c.defaultIdleTimeout
			if idleTimeouts != nil {
				if t, ok := idleTimeouts[accountID]; ok && t > 0 {
					idleTimeout = t
				}
			}
			m[accountID] = getAccountSessionStatusScript.Run(ctx, pipe, []string{key}, int(idleTimeout.Seconds()), sessionUUID)
		}
		return m
	})

	for accountID, cmd := range cmds {
		vals, err := cmd.Int64Slice()
		if err == nil && len(vals) >= 2 {
			results[accountID] = service.SessionAccountStatus{
				Count:      int(vals[0]),
				HasSession: vals[1] != 0,
			}
		}
	}

	return results, firstErr
}

// IsSessionActive 检查会话是否活跃
func (c *sessionLimitCache) IsSessionActive(ctx context.Context, accountID int64, sessionUUID string) (bool, error) {
	if sessionUUID == "" {
		return false, nil
	}

	key := sessionLimitKey(accountID)
	idleTimeoutSeconds := int(c.defaultIdleTimeout.Seconds())

	result, err := isSessionActiveScript.Run(ctx, c.rdb, []string{key}, idleTimeoutSeconds, sessionUUID).Int()
	if err != nil {
		return false, err
	}
	return result == 1, nil
}

// ========== 5h窗口费用缓存实现 ==========

// GetWindowCost 获取缓存的窗口费用
func (c *sessionLimitCache) GetWindowCost(ctx context.Context, accountID int64) (float64, bool, error) {
	key := windowCostKey(accountID)
	val, err := c.rdb.Get(ctx, key).Float64()
	if err == redis.Nil {
		return 0, false, nil // 缓存未命中
	}
	if err != nil {
		return 0, false, err
	}
	return val, true, nil
}

// SetWindowCost 设置窗口费用缓存
func (c *sessionLimitCache) SetWindowCost(ctx context.Context, accountID int64, cost float64) error {
	key := windowCostKey(accountID)
	return c.rdb.Set(ctx, key, cost, windowCostCacheTTL).Err()
}

// GetWindowCostBatch 批量获取窗口费用缓存
func (c *sessionLimitCache) GetWindowCostBatch(ctx context.Context, accountIDs []int64) (map[int64]float64, error) {
	if len(accountIDs) == 0 {
		return make(map[int64]float64), nil
	}

	// 构建批量查询的 keys
	keys := make([]string, len(accountIDs))
	for i, accountID := range accountIDs {
		keys[i] = windowCostKey(accountID)
	}

	// 使用 MGET 批量获取
	vals, err := c.rdb.MGet(ctx, keys...).Result()
	if err != nil {
		return nil, err
	}

	results := make(map[int64]float64, len(accountIDs))
	for i, val := range vals {
		if val == nil {
			continue // 缓存未命中
		}
		// 尝试解析为 float64
		switch v := val.(type) {
		case string:
			if cost, err := strconv.ParseFloat(v, 64); err == nil {
				results[accountIDs[i]] = cost
			}
		case float64:
			results[accountIDs[i]] = v
		}
	}

	return results, nil
}
