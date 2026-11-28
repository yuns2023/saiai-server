package repository

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
	"github.com/shopspring/decimal"
)

func stickyOwnershipKey(group int64, session string) string {
	return fmt.Sprintf("sticky_owner:%d:%s", group, session)
}

func (c *gatewayCache) GetStickyOwnership(ctx context.Context, group int64, session string) (string, error) {
	value, err := c.rdb.Get(ctx, stickyOwnershipKey(group, session)).Result()
	if err == redis.Nil {
		return "", nil
	}
	return value, err
}

var claimStickyOwnershipScript = redis.NewScript(`
local current = redis.call('GET', KEYS[1]) or ''
if current ~= ARGV[1] then return 0 end
local ttl = tonumber(ARGV[4])
if current == ARGV[2] then
  ttl = math.max(ttl, redis.call('PTTL', KEYS[1]))
end
redis.call('SET', KEYS[1], ARGV[2], 'PX', ttl)
local confirmed = redis.call('GET', KEYS[2])
if confirmed ~= ARGV[3] then
  redis.call('DEL', KEYS[2])
  redis.call('SET', KEYS[3], ARGV[3], 'PX', ARGV[4])
end
return 1
`)

func (c *gatewayCache) ClaimStickyOwnership(ctx context.Context, group int64, session, previous, token string, account int64, ttl time.Duration) (bool, error) {
	value, err := claimStickyOwnershipScript.Run(ctx, c.rdb, []string{stickyOwnershipKey(group, session), buildSessionKey(group, session), buildPendingSessionKey(group, session)}, previous, token, account, ttl.Milliseconds()).Int()
	return value == 1, err
}

var confirmStickyOwnershipScript = redis.NewScript(`
if redis.call('GET', KEYS[1]) ~= ARGV[1] then return 0 end
redis.call('SET', KEYS[2], ARGV[2], 'PX', ARGV[3])
redis.call('PEXPIRE', KEYS[1], ARGV[3])
redis.call('DEL', KEYS[3])
return 1
`)

func (c *gatewayCache) ConfirmStickyOwnership(ctx context.Context, group int64, session, token string, account int64, ttl time.Duration) (bool, error) {
	value, err := confirmStickyOwnershipScript.Run(ctx, c.rdb, []string{stickyOwnershipKey(group, session), buildSessionKey(group, session), buildPendingSessionKey(group, session)}, token, account, ttl.Milliseconds()).Int()
	return value == 1, err
}

var renewStickyOwnershipScript = redis.NewScript(`
if redis.call('GET', KEYS[1]) ~= ARGV[1] then return 0 end
local ttl = math.max(tonumber(ARGV[2]), redis.call('PTTL', KEYS[1]))
redis.call('PEXPIRE', KEYS[1], ttl)
return 1
`)

func (c *gatewayCache) RenewStickyOwnership(ctx context.Context, group int64, session, token string, ttl time.Duration) (bool, error) {
	value, err := renewStickyOwnershipScript.Run(ctx, c.rdb, []string{stickyOwnershipKey(group, session)}, token, ttl.Milliseconds()).Int()
	return value == 1, err
}

// Free pricing (B): the sticky ask baseline of a session, per buyer key, in
// the same partition as the ownership and the confirmed binding.
func marketAskBaselineKey(group int64, session string, apiKeyID int64) string {
	return fmt.Sprintf("market_ask_baseline:%d:%s:%d", group, session, apiKeyID)
}

// writeMarketAskBaselineScript stores {account, token, admission, ask} only
// when the frozen ownership token is non-empty and still the owner, the
// confirmed binding points to the served account and has a positive PTTL
// (-1/-2 or a pending-only binding skip the write), and — only when the
// stored baseline has the same account and token (the buyer is in the key)
// — the admission id is newer. TTL = the confirmed binding's PTTL (Redis
// time only), so the baseline never outlives the binding it describes.
var writeMarketAskBaselineScript = redis.NewScript(`
if ARGV[1] == '' then return 0 end
if redis.call('GET', KEYS[1]) ~= ARGV[1] then return 0 end
if redis.call('GET', KEYS[2]) ~= ARGV[2] then return 0 end
local ttl = redis.call('PTTL', KEYS[2])
if ttl <= 0 then return 0 end
local stored = redis.call('HMGET', KEYS[3], 'account', 'token', 'admission')
if stored[1] == ARGV[2] and stored[2] == ARGV[1] and stored[3] then
  local prev = tonumber(stored[3])
  if prev and prev >= tonumber(ARGV[3]) then return 0 end
end
redis.call('DEL', KEYS[3])
redis.call('HSET', KEYS[3], 'account', ARGV[2], 'token', ARGV[1], 'admission', ARGV[3], 'ask', ARGV[4])
redis.call('PEXPIRE', KEYS[3], ttl)
return 1
`)

func (c *gatewayCache) WriteMarketAskBaseline(ctx context.Context, group int64, session string, apiKeyID int64, b service.MarketAskBaseline) (bool, error) {
	keys := []string{stickyOwnershipKey(group, session), buildSessionKey(group, session), marketAskBaselineKey(group, session, apiKeyID)}
	value, err := writeMarketAskBaselineScript.Run(ctx, c.rdb, keys,
		b.OwnershipToken, strconv.FormatInt(b.AccountID, 10), strconv.FormatInt(b.AdmissionID, 10), b.Ask.String()).Int()
	return value == 1, err
}

// GetMarketAskBaseline reads the baseline (nil, nil when absent or expired;
// a malformed value reads as absent: the selection prices like a new
// session).
func (c *gatewayCache) GetMarketAskBaseline(ctx context.Context, group int64, session string, apiKeyID int64) (*service.MarketAskBaseline, error) {
	values, err := c.rdb.HMGet(ctx, marketAskBaselineKey(group, session, apiKeyID), "account", "token", "admission", "ask").Result()
	if err != nil {
		return nil, err
	}
	if len(values) != 4 {
		return nil, nil
	}
	text := make([]string, 4)
	for i, v := range values {
		s, ok := v.(string)
		if !ok || s == "" {
			return nil, nil
		}
		text[i] = s
	}
	account, err1 := strconv.ParseInt(text[0], 10, 64)
	admission, err2 := strconv.ParseInt(text[2], 10, 64)
	ask, err3 := decimal.NewFromString(text[3])
	if err1 != nil || err2 != nil || err3 != nil {
		return nil, nil
	}
	return &service.MarketAskBaseline{AccountID: account, OwnershipToken: text[1], AdmissionID: admission, Ask: ask}, nil
}
