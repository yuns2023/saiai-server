package repository

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

const (
	antigravityStickyConfirmedPrefix = "antigravity_sticky:confirmed:"
	antigravityStickyPendingPrefix   = "antigravity_sticky:pending:"
	antigravityStickyCtrlPrefix      = "antigravity_sticky:ctrl:"
)

// antigravityStickyClaimPendingScript atomically returns an existing confirmed
// or pending binding, or sets a new pending binding (NX) with TTL.
//
// KEYS[1] = pending key
// KEYS[2] = confirmed key
// ARGV[1] = accountID
// ARGV[2] = ownerToken
// ARGV[3] = pending TTL ms
var antigravityStickyClaimPendingScript = redis.NewScript(`
local confirmed = redis.call('GET', KEYS[2])
if confirmed then
  return {'confirmed', confirmed}
end
local pending = redis.call('GET', KEYS[1])
if pending then
  return {'pending', pending}
end
local val = ARGV[1] .. ':' .. ARGV[2]
redis.call('SET', KEYS[1], val, 'PX', tonumber(ARGV[3]))
return {'claimed', val}
`)

// antigravityStickyConfirmIfOwnerScript promotes pending -> confirmed (or
// extends confirmed) ONLY if the current value equals "<accountID>:<ownerToken>".
//
// KEYS[1] = pending key
// KEYS[2] = confirmed key
// ARGV[1] = expected "<accountID>:<ownerToken>"
// ARGV[2] = confirmed TTL ms
var antigravityStickyConfirmIfOwnerScript = redis.NewScript(`
local expected = ARGV[1]
local pending = redis.call('GET', KEYS[1])
local confirmed = redis.call('GET', KEYS[2])
if pending == expected or confirmed == expected then
  redis.call('SET', KEYS[2], expected, 'PX', tonumber(ARGV[2]))
  if pending == expected then
    redis.call('DEL', KEYS[1])
  end
  return 1
end
return 0
`)

// antigravityStickyClearIfOwnerScript removes pending and/or confirmed ONLY
// when their value equals "<accountID>:<ownerToken>".
//
// KEYS[1] = pending key
// KEYS[2] = confirmed key
// ARGV[1] = expected "<accountID>:<ownerToken>"
var antigravityStickyClearIfOwnerScript = redis.NewScript(`
local expected = ARGV[1]
local removed = 0
if redis.call('GET', KEYS[1]) == expected then
  redis.call('DEL', KEYS[1])
  removed = 1
end
if redis.call('GET', KEYS[2]) == expected then
  redis.call('DEL', KEYS[2])
  removed = 1
end
return removed
`)

// antigravityStickyReplaceStaleScript atomically deletes a stale confirmed
// binding (matching staleAccountID) and claims pending for newAccountID/newOwnerToken.
//
// KEYS[1] = pending key
// KEYS[2] = confirmed key
// ARGV[1] = staleAccountID
// ARGV[2] = newAccountID
// ARGV[3] = newOwnerToken
// ARGV[4] = pending TTL ms
var antigravityStickyReplaceStaleScript = redis.NewScript(`
local confirmed = redis.call('GET', KEYS[2])
if confirmed then
  local sep = string.find(confirmed, ':', 1, true)
  local aid = confirmed
  if sep then
    aid = string.sub(confirmed, 1, sep - 1)
  end
  if aid == ARGV[1] then
    redis.call('DEL', KEYS[2])
    local val = ARGV[2] .. ':' .. ARGV[3]
    redis.call('SET', KEYS[1], val, 'PX', tonumber(ARGV[4]))
    return {'claimed', val}
  end
  return {'confirmed', confirmed}
end
local pending = redis.call('GET', KEYS[1])
if pending then
  return {'pending', pending}
end
local val = ARGV[2] .. ':' .. ARGV[3]
redis.call('SET', KEYS[1], val, 'PX', tonumber(ARGV[4]))
return {'claimed', val}
`)

type antigravityStickyStore struct {
	rdb *redis.Client
}

// NewAntigravityStickyStore constructs the dedicated Redis atomic sticky store
// for the Antigravity gateway.
func NewAntigravityStickyStore(rdb *redis.Client) service.AntigravityStickyStore {
	return &antigravityStickyStore{rdb: rdb}
}

func antigravityStickySessionHash(apiKeyID int64, sessionKey string) string {
	sum := sha256.Sum256([]byte(strconv.FormatInt(apiKeyID, 10) + ":" + sessionKey))
	return hex.EncodeToString(sum[:])
}

func antigravityStickyPendingKey(groupID, apiKeyID int64, sessionKey string) string {
	return antigravityStickyPendingPrefix + strconv.FormatInt(groupID, 10) + ":" + antigravityStickySessionHash(apiKeyID, sessionKey)
}

func antigravityStickyConfirmedKey(groupID, apiKeyID int64, sessionKey string) string {
	return antigravityStickyConfirmedPrefix + strconv.FormatInt(groupID, 10) + ":" + antigravityStickySessionHash(apiKeyID, sessionKey)
}

func antigravityStickyCtrlKey(groupID, apiKeyID int64) string {
	return antigravityStickyCtrlPrefix + strconv.FormatInt(groupID, 10) + ":" + strconv.FormatInt(apiKeyID, 10)
}

func parseStickyValue(raw string) (accountID int64, ownerToken string) {
	if raw == "" {
		return 0, ""
	}
	if idx := strings.IndexByte(raw, ':'); idx >= 0 {
		id, _ := strconv.ParseInt(raw[:idx], 10, 64)
		return id, raw[idx+1:]
	}
	id, _ := strconv.ParseInt(raw, 10, 64)
	return id, ""
}

func formatStickyValue(accountID int64, ownerToken string) string {
	return strconv.FormatInt(accountID, 10) + ":" + ownerToken
}

func (s *antigravityStickyStore) ClaimPendingNX(
	ctx context.Context,
	groupID, apiKeyID int64,
	sessionKey string,
	accountID int64,
	ownerToken string,
	ttl time.Duration,
) (service.AntigravityStickyClaimResult, error) {
	if s == nil || s.rdb == nil {
		return service.AntigravityStickyClaimResult{}, errors.New("antigravity sticky store unavailable")
	}
	if ttl <= 0 {
		ttl = service.AntigravityStickyPendingTTL
	}
	res, err := antigravityStickyClaimPendingScript.Run(
		ctx,
		s.rdb,
		[]string{
			antigravityStickyPendingKey(groupID, apiKeyID, sessionKey),
			antigravityStickyConfirmedKey(groupID, apiKeyID, sessionKey),
		},
		strconv.FormatInt(accountID, 10),
		ownerToken,
		ttl.Milliseconds(),
	).Slice()
	if err != nil {
		return service.AntigravityStickyClaimResult{}, err
	}
	if len(res) < 2 {
		return service.AntigravityStickyClaimResult{}, errors.New("invalid sticky claim response")
	}
	status, _ := res[0].(string)
	rawVal, _ := res[1].(string)
	aid, tok := parseStickyValue(rawVal)
	return service.AntigravityStickyClaimResult{
		Status:     service.AntigravityStickyClaimStatus(status),
		AccountID:  aid,
		OwnerToken: tok,
	}, nil
}

func (s *antigravityStickyStore) ConfirmIfOwner(
	ctx context.Context,
	groupID, apiKeyID int64,
	sessionKey string,
	accountID int64,
	ownerToken string,
	ttl time.Duration,
) (bool, error) {
	if s == nil || s.rdb == nil {
		return false, errors.New("antigravity sticky store unavailable")
	}
	if ttl <= 0 {
		ttl = service.AntigravityStickyConfirmedTTL
	}
	confirmed, err := antigravityStickyConfirmIfOwnerScript.Run(
		ctx,
		s.rdb,
		[]string{
			antigravityStickyPendingKey(groupID, apiKeyID, sessionKey),
			antigravityStickyConfirmedKey(groupID, apiKeyID, sessionKey),
		},
		formatStickyValue(accountID, ownerToken),
		ttl.Milliseconds(),
	).Int64()
	if err != nil {
		return false, err
	}
	return confirmed == 1, nil
}

func (s *antigravityStickyStore) ClearIfOwner(
	ctx context.Context,
	groupID, apiKeyID int64,
	sessionKey string,
	accountID int64,
	ownerToken string,
) (bool, error) {
	if s == nil || s.rdb == nil {
		return false, errors.New("antigravity sticky store unavailable")
	}
	removed, err := antigravityStickyClearIfOwnerScript.Run(
		ctx,
		s.rdb,
		[]string{
			antigravityStickyPendingKey(groupID, apiKeyID, sessionKey),
			antigravityStickyConfirmedKey(groupID, apiKeyID, sessionKey),
		},
		formatStickyValue(accountID, ownerToken),
	).Int64()
	if err != nil {
		return false, err
	}
	return removed > 0, nil
}

func (s *antigravityStickyStore) ReplaceStaleConfirmedIfAccount(
	ctx context.Context,
	groupID, apiKeyID int64,
	sessionKey string,
	staleAccountID, newAccountID int64,
	newOwnerToken string,
	pendingTTL time.Duration,
) (service.AntigravityStickyClaimResult, error) {
	if s == nil || s.rdb == nil {
		return service.AntigravityStickyClaimResult{}, errors.New("antigravity sticky store unavailable")
	}
	if pendingTTL <= 0 {
		pendingTTL = service.AntigravityStickyPendingTTL
	}
	res, err := antigravityStickyReplaceStaleScript.Run(
		ctx,
		s.rdb,
		[]string{
			antigravityStickyPendingKey(groupID, apiKeyID, sessionKey),
			antigravityStickyConfirmedKey(groupID, apiKeyID, sessionKey),
		},
		strconv.FormatInt(staleAccountID, 10),
		strconv.FormatInt(newAccountID, 10),
		newOwnerToken,
		pendingTTL.Milliseconds(),
	).Slice()
	if err != nil {
		return service.AntigravityStickyClaimResult{}, err
	}
	if len(res) < 2 {
		return service.AntigravityStickyClaimResult{}, errors.New("invalid sticky replace response")
	}
	status, _ := res[0].(string)
	rawVal, _ := res[1].(string)
	aid, tok := parseStickyValue(rawVal)
	return service.AntigravityStickyClaimResult{
		Status:     service.AntigravityStickyClaimStatus(status),
		AccountID:  aid,
		OwnerToken: tok,
	}, nil
}

func (s *antigravityStickyStore) GetControlAffinity(ctx context.Context, groupID, apiKeyID int64) (int64, bool, error) {
	if s == nil || s.rdb == nil {
		return 0, false, nil
	}
	raw, err := s.rdb.Get(ctx, antigravityStickyCtrlKey(groupID, apiKeyID)).Result()
	if errors.Is(err, redis.Nil) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	aid, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || aid <= 0 {
		return 0, false, nil
	}
	return aid, true, nil
}

func (s *antigravityStickyStore) SetControlAffinity(ctx context.Context, groupID, apiKeyID, accountID int64, ttl time.Duration) error {
	if s == nil || s.rdb == nil || accountID <= 0 {
		return nil
	}
	if ttl <= 0 {
		ttl = service.AntigravityControlAffinityTTL
	}
	return s.rdb.Set(ctx, antigravityStickyCtrlKey(groupID, apiKeyID), strconv.FormatInt(accountID, 10), ttl).Err()
}
