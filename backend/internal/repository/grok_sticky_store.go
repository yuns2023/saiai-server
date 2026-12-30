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
	grokStickyConfirmedPrefix = "grok_sticky:confirmed:"
	grokStickyPendingPrefix   = "grok_sticky:pending:"
)

// grokStickyClaimPendingScript atomically returns an existing confirmed or
// pending binding, or sets a new pending lease (NX) with TTL.
//
// KEYS[1] = pending key
// KEYS[2] = confirmed key
// ARGV[1] = accountID
// ARGV[2] = ownerToken
// ARGV[3] = pending TTL ms
var grokStickyClaimPendingScript = redis.NewScript(`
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

// grokStickyConfirmIfOwnerScript promotes pending -> confirmed (or extends
// confirmed) ONLY if the current value equals "<accountID>:<ownerToken>".
//
// KEYS[1] = pending key
// KEYS[2] = confirmed key
// ARGV[1] = expected "<accountID>:<ownerToken>"
// ARGV[2] = confirmed TTL ms
var grokStickyConfirmIfOwnerScript = redis.NewScript(`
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

// grokStickyClearIfOwnerScript removes pending and/or confirmed ONLY when their
// value equals "<accountID>:<ownerToken>".
//
// KEYS[1] = pending key
// KEYS[2] = confirmed key
// ARGV[1] = expected "<accountID>:<ownerToken>"
var grokStickyClearIfOwnerScript = redis.NewScript(`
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

// grokStickyClearForAccountScript removes pending and/or confirmed ONLY when
// their account prefix matches ARGV[1], so a failure on account A can never
// erase another account B's confirmation.
//
// KEYS[1] = pending key
// KEYS[2] = confirmed key
// ARGV[1] = accountID
var grokStickyClearForAccountScript = redis.NewScript(`
local target = ARGV[1]
local function matchesAccount(val)
  if not val then
    return false
  end
  local sep = string.find(val, ':', 1, true)
  local aid = val
  if sep then
    aid = string.sub(val, 1, sep - 1)
  end
  return aid == target
end
local removed = 0
if matchesAccount(redis.call('GET', KEYS[1])) then
  redis.call('DEL', KEYS[1])
  removed = 1
end
if matchesAccount(redis.call('GET', KEYS[2])) then
  redis.call('DEL', KEYS[2])
  removed = 1
end
return removed
`)

// grokStickyReplaceStaleScript atomically deletes a stale confirmed binding
// (matching staleAccountID) and claims pending for newAccountID/newOwnerToken.
//
// KEYS[1] = pending key
// KEYS[2] = confirmed key
// ARGV[1] = staleAccountID
// ARGV[2] = newAccountID
// ARGV[3] = newOwnerToken
// ARGV[4] = pending TTL ms
var grokStickyReplaceStaleScript = redis.NewScript(`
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

type grokStickyStore struct {
	rdb *redis.Client
}

// NewGrokStickyStore constructs the dedicated Redis atomic sticky store for
// the Grok gateway.
func NewGrokStickyStore(rdb *redis.Client) service.GrokStickyStore {
	return &grokStickyStore{rdb: rdb}
}

func grokStickyHash(groupID int64, stickyKey string) string {
	sum := sha256.Sum256([]byte(strconv.FormatInt(groupID, 10) + ":" + stickyKey))
	return hex.EncodeToString(sum[:])
}

func grokStickyPendingKey(groupID int64, stickyKey string) string {
	return grokStickyPendingPrefix + strconv.FormatInt(groupID, 10) + ":" + grokStickyHash(groupID, stickyKey)
}

func grokStickyConfirmedKey(groupID int64, stickyKey string) string {
	return grokStickyConfirmedPrefix + strconv.FormatInt(groupID, 10) + ":" + grokStickyHash(groupID, stickyKey)
}

func parseGrokStickyValue(raw string) (accountID int64, ownerToken string) {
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

func formatGrokStickyValue(accountID int64, ownerToken string) string {
	return strconv.FormatInt(accountID, 10) + ":" + ownerToken
}

func (s *grokStickyStore) ClaimPendingNX(
	ctx context.Context,
	groupID int64,
	stickyKey string,
	accountID int64,
	ownerToken string,
	ttl time.Duration,
) (service.GrokStickyClaimResult, error) {
	if s == nil || s.rdb == nil {
		return service.GrokStickyClaimResult{}, errors.New("grok sticky store unavailable")
	}
	if ttl <= 0 || ttl > service.GrokStickyPendingTTL {
		ttl = service.GrokStickyPendingTTL
	}
	res, err := grokStickyClaimPendingScript.Run(
		ctx,
		s.rdb,
		[]string{
			grokStickyPendingKey(groupID, stickyKey),
			grokStickyConfirmedKey(groupID, stickyKey),
		},
		strconv.FormatInt(accountID, 10),
		ownerToken,
		ttl.Milliseconds(),
	).Slice()
	if err != nil {
		return service.GrokStickyClaimResult{}, err
	}
	if len(res) < 2 {
		return service.GrokStickyClaimResult{}, errors.New("invalid grok sticky claim response")
	}
	status, _ := res[0].(string)
	rawVal, _ := res[1].(string)
	aid, tok := parseGrokStickyValue(rawVal)
	return service.GrokStickyClaimResult{
		Status:     service.GrokStickyClaimStatus(status),
		AccountID:  aid,
		OwnerToken: tok,
	}, nil
}

func (s *grokStickyStore) ConfirmIfOwner(
	ctx context.Context,
	groupID int64,
	stickyKey string,
	accountID int64,
	ownerToken string,
	ttl time.Duration,
) (bool, error) {
	if s == nil || s.rdb == nil {
		return false, errors.New("grok sticky store unavailable")
	}
	if ttl <= 0 || ttl > service.GrokStickyConfirmedTTL {
		ttl = service.GrokStickyConfirmedTTL
	}
	confirmed, err := grokStickyConfirmIfOwnerScript.Run(
		ctx,
		s.rdb,
		[]string{
			grokStickyPendingKey(groupID, stickyKey),
			grokStickyConfirmedKey(groupID, stickyKey),
		},
		formatGrokStickyValue(accountID, ownerToken),
		ttl.Milliseconds(),
	).Int64()
	if err != nil {
		return false, err
	}
	return confirmed == 1, nil
}

func (s *grokStickyStore) ClearIfOwner(
	ctx context.Context,
	groupID int64,
	stickyKey string,
	accountID int64,
	ownerToken string,
) (bool, error) {
	if s == nil || s.rdb == nil {
		return false, errors.New("grok sticky store unavailable")
	}
	removed, err := grokStickyClearIfOwnerScript.Run(
		ctx,
		s.rdb,
		[]string{
			grokStickyPendingKey(groupID, stickyKey),
			grokStickyConfirmedKey(groupID, stickyKey),
		},
		formatGrokStickyValue(accountID, ownerToken),
	).Int64()
	if err != nil {
		return false, err
	}
	return removed > 0, nil
}

func (s *grokStickyStore) ClearForAccount(
	ctx context.Context,
	groupID int64,
	stickyKey string,
	accountID int64,
) (bool, error) {
	if s == nil || s.rdb == nil {
		return false, errors.New("grok sticky store unavailable")
	}
	removed, err := grokStickyClearForAccountScript.Run(
		ctx,
		s.rdb,
		[]string{
			grokStickyPendingKey(groupID, stickyKey),
			grokStickyConfirmedKey(groupID, stickyKey),
		},
		strconv.FormatInt(accountID, 10),
	).Int64()
	if err != nil {
		return false, err
	}
	return removed > 0, nil
}

func (s *grokStickyStore) ReplaceStaleConfirmedIfAccount(
	ctx context.Context,
	groupID int64,
	stickyKey string,
	staleAccountID, newAccountID int64,
	newOwnerToken string,
	pendingTTL time.Duration,
) (service.GrokStickyClaimResult, error) {
	if s == nil || s.rdb == nil {
		return service.GrokStickyClaimResult{}, errors.New("grok sticky store unavailable")
	}
	if pendingTTL <= 0 || pendingTTL > service.GrokStickyPendingTTL {
		pendingTTL = service.GrokStickyPendingTTL
	}
	res, err := grokStickyReplaceStaleScript.Run(
		ctx,
		s.rdb,
		[]string{
			grokStickyPendingKey(groupID, stickyKey),
			grokStickyConfirmedKey(groupID, stickyKey),
		},
		strconv.FormatInt(staleAccountID, 10),
		strconv.FormatInt(newAccountID, 10),
		newOwnerToken,
		pendingTTL.Milliseconds(),
	).Slice()
	if err != nil {
		return service.GrokStickyClaimResult{}, err
	}
	if len(res) < 2 {
		return service.GrokStickyClaimResult{}, errors.New("invalid grok sticky replace response")
	}
	status, _ := res[0].(string)
	rawVal, _ := res[1].(string)
	aid, tok := parseGrokStickyValue(rawVal)
	return service.GrokStickyClaimResult{
		Status:     service.GrokStickyClaimStatus(status),
		AccountID:  aid,
		OwnerToken: tok,
	}, nil
}
