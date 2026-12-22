package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

const (
	antigravityOAuthSessionKeyPrefix  = "antigravity_oauth:session:"
	antigravityOAuthAttemptsKeyPrefix = "antigravity_oauth:session_attempts:"
	antigravityOAuthMaxStateAttempts  = 5
)

// antigravityOAuthConsumeStateScript atomically verifies the OAuth state inside
// Redis and deletes the session ONLY when state matches. On mismatch it leaves
// the session intact until the attempt cap is exceeded, then deletes it (while
// keeping the attempt counter until TTL expires so concurrent guesses cannot
// restart the budget).
//
// KEYS[1] = session key
// KEYS[2] = attempt counter key
// ARGV[1] = expected state
// ARGV[2] = max attempts
// ARGV[3] = attempt counter TTL in milliseconds
//
// Return array: {status, payload}
//
//	status = "ok"          (payload = stored JSON)
//	status = "not_found"   (payload = "")
//	status = "mismatch"    (payload = "")
//	status = "exhausted"   (payload = "")
var antigravityOAuthConsumeStateScript = redis.NewScript(`
local raw = redis.call('GET', KEYS[1])
if not raw then
  return {'not_found', ''}
end
local ok, obj = pcall(cjson.decode, raw)
if not ok or type(obj) ~= 'table' or type(obj.state) ~= 'string' then
  redis.call('DEL', KEYS[1])
  return {'not_found', ''}
end
if obj.state == ARGV[1] then
  redis.call('DEL', KEYS[1])
  redis.call('DEL', KEYS[2])
  return {'ok', raw}
end
local attempts = redis.call('INCR', KEYS[2])
if attempts == 1 then
  local pttl = redis.call('PTTL', KEYS[1])
  if pttl > 0 then
    redis.call('PEXPIRE', KEYS[2], pttl)
  else
    redis.call('PEXPIRE', KEYS[2], tonumber(ARGV[3]))
  end
end
if attempts >= tonumber(ARGV[2]) then
  redis.call('DEL', KEYS[1])
  return {'exhausted', ''}
end
return {'mismatch', ''}
`)

func antigravityOAuthSessionKey(sessionID string) string {
	return hashedKey(antigravityOAuthSessionKeyPrefix, sessionID)
}

func antigravityOAuthAttemptsKey(sessionID string) string {
	return hashedKey(antigravityOAuthAttemptsKeyPrefix, sessionID)
}

type antigravityOAuthSessionStore struct {
	rdb *redis.Client
}

// NewAntigravityOAuthSessionStore creates a Redis-backed OAuth session store
// for Antigravity onboarding and re-authorization.
func NewAntigravityOAuthSessionStore(rdb *redis.Client) service.AntigravityOAuthSessionStore {
	return &antigravityOAuthSessionStore{rdb: rdb}
}

func (s *antigravityOAuthSessionStore) Save(ctx context.Context, sessionID string, session *service.AntigravityOAuthSession, ttl time.Duration) error {
	if s == nil || s.rdb == nil {
		return service.ErrAntigravityOAuthSessionStoreUnavailable
	}
	if session == nil || sessionID == "" {
		return errors.New("invalid antigravity oauth session")
	}
	if ttl <= 0 {
		ttl = service.AntigravityOAuthSessionTTL
	}
	data, err := json.Marshal(session)
	if err != nil {
		return fmt.Errorf("marshal antigravity oauth session: %w", err)
	}
	ok, err := s.rdb.SetNX(ctx, antigravityOAuthSessionKey(sessionID), data, ttl).Result()
	if err != nil {
		return service.ErrAntigravityOAuthSessionStoreUnavailable.WithCause(err)
	}
	if !ok {
		return errors.New("antigravity oauth session collision")
	}
	return nil
}

func (s *antigravityOAuthSessionStore) ConsumeMatchingState(
	ctx context.Context,
	sessionID, state string,
) (*service.AntigravityOAuthSession, service.AntigravityOAuthConsumeResult, error) {
	if s == nil || s.rdb == nil {
		return nil, service.AntigravityConsumeNotFound, service.ErrAntigravityOAuthSessionStoreUnavailable
	}
	if sessionID == "" {
		return nil, service.AntigravityConsumeNotFound, nil
	}
	res, err := antigravityOAuthConsumeStateScript.Run(
		ctx,
		s.rdb,
		[]string{antigravityOAuthSessionKey(sessionID), antigravityOAuthAttemptsKey(sessionID)},
		state,
		antigravityOAuthMaxStateAttempts,
		service.AntigravityOAuthSessionTTL.Milliseconds(),
	).Slice()
	if err != nil {
		return nil, service.AntigravityConsumeNotFound, service.ErrAntigravityOAuthSessionStoreUnavailable.WithCause(err)
	}
	if len(res) < 2 {
		return nil, service.AntigravityConsumeNotFound, service.ErrAntigravityOAuthSessionStoreUnavailable
	}
	status, _ := res[0].(string)
	payload, _ := res[1].(string)
	switch status {
	case "ok":
		var session service.AntigravityOAuthSession
		if err := json.Unmarshal([]byte(payload), &session); err != nil {
			return nil, service.AntigravityConsumeNotFound, fmt.Errorf("decode antigravity oauth session: %w", err)
		}
		return &session, service.AntigravityConsumeOK, nil
	case "mismatch", "exhausted":
		return nil, service.AntigravityConsumeStateMismatch, nil
	case "not_found":
		return nil, service.AntigravityConsumeNotFound, nil
	default:
		return nil, service.AntigravityConsumeNotFound, service.ErrAntigravityOAuthSessionStoreUnavailable
	}
}
