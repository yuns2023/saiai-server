package repository

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

const (
	// The session id itself never appears in a Redis key (sha256).
	hostedOnboardSessionKeyPrefix = "hosted_onboard:session:"
	hostedOnboardAuthURLKeyPrefix = "hosted_onboard:auth_url:"
	hostedOnboardSubmitKeyPrefix  = "hosted_onboard:submit:"
)

// hostedOnboardConsumeScript checks owner, purpose, optional state and expiry
// of the session hash and deletes it in one step. On any mismatch the session
// is kept and nil is returned. When ARGV[3] (state) is non-empty it must match
// the stored state; when ARGV[3] is empty (OpenAI/Antigravity raw code mode),
// state matching is skipped.
//
// KEYS[1] session key; ARGV: user_id, purpose, state, now_ms.
var hostedOnboardConsumeScript = redis.NewScript(`
local v = redis.call('HMGET', KEYS[1], 'user_id', 'purpose', 'state', 'expires_at_ms', 'verifier', 'redirect_uri', 'platform')
if not v[1] or not v[5] or v[5] == '' then
  return false
end
if v[1] ~= ARGV[1] or v[2] ~= ARGV[2] then
  return false
end
if ARGV[3] ~= '' and v[3] ~= ARGV[3] then
  return false
end
if tonumber(v[4]) == nil or tonumber(v[4]) <= tonumber(ARGV[4]) then
  redis.call('DEL', KEYS[1])
  return false
end
redis.call('DEL', KEYS[1])
return {v[5], v[6] or '', v[7] or '', v[3] or ''}
`)

// hostedOnboardGetScript checks owner, purpose and expiry without deleting
// the session (used by Device Code polling). Expired sessions are deleted.
//
// KEYS[1] session key; ARGV: user_id, purpose, now_ms.
var hostedOnboardGetScript = redis.NewScript(`
local v = redis.call('HMGET', KEYS[1], 'user_id', 'purpose', 'expires_at_ms', 'platform', 'state', 'verifier', 'redirect_uri', 'device_code', 'interval_seconds', 'proxy_hash')
if not v[1] then
  return false
end
if v[1] ~= ARGV[1] or v[2] ~= ARGV[2] then
  return false
end
if tonumber(v[3]) == nil or tonumber(v[3]) <= tonumber(ARGV[3]) then
  redis.call('DEL', KEYS[1])
  return false
end
return {v[4] or '', v[5] or '', v[6] or '', v[7] or '', v[8] or '', v[9] or '0', v[10] or '', v[3]}
`)

// hostedOnboardDeleteScript deletes a session only if owner and purpose match.
//
// KEYS[1] session key; ARGV: user_id, purpose.
var hostedOnboardDeleteScript = redis.NewScript(`
local v = redis.call('HMGET', KEYS[1], 'user_id', 'purpose')
if v[1] == ARGV[1] and v[2] == ARGV[2] then
  redis.call('DEL', KEYS[1])
  return 1
end
return 0
`)

type hostedOnboardStore struct {
	rdb *redis.Client
}

// NewHostedOnboardStore stores per-user self-onboarding sessions and rate
// counters in Redis.
func NewHostedOnboardStore(rdb *redis.Client) service.HostedOnboardStore {
	return &hostedOnboardStore{rdb: rdb}
}

func hostedOnboardSessionKey(sessionID string) string {
	return hashedKey(hostedOnboardSessionKeyPrefix, sessionID)
}

func (s *hostedOnboardStore) SaveSession(ctx context.Context, sessionID string, session *service.HostedOnboardSession, ttl time.Duration) error {
	if session == nil || sessionID == "" {
		return errors.New("invalid hosted onboard session")
	}
	key := hostedOnboardSessionKey(sessionID)
	ok, err := s.rdb.Exists(ctx, key).Result()
	if err != nil {
		return fmt.Errorf("check hosted onboard session: %w", err)
	}
	if ok != 0 {
		return errors.New("hosted onboard session collision")
	}
	pipe := s.rdb.TxPipeline()
	pipe.HSet(ctx, key,
		"user_id", strconv.FormatInt(session.UserID, 10),
		"platform", session.Platform,
		"purpose", session.Purpose,
		"state", session.State,
		"verifier", session.CodeVerifier,
		"redirect_uri", session.RedirectURI,
		"device_code", session.DeviceCode,
		"interval_seconds", strconv.FormatInt(session.IntervalSeconds, 10),
		"proxy_hash", session.ProxySnapshotHash,
		"expires_at_ms", strconv.FormatInt(session.ExpiresAt.UnixMilli(), 10),
	)
	pipe.PExpire(ctx, key, ttl)
	if _, err := pipe.Exec(ctx); err != nil {
		return fmt.Errorf("store hosted onboard session: %w", err)
	}
	return nil
}

func (s *hostedOnboardStore) ConsumeSession(ctx context.Context, sessionID string, userID int64, purpose, state string, now time.Time) (*service.HostedOnboardSession, error) {
	raw, err := hostedOnboardConsumeScript.Run(ctx, s.rdb, []string{hostedOnboardSessionKey(sessionID)},
		strconv.FormatInt(userID, 10), purpose, state, strconv.FormatInt(now.UnixMilli(), 10)).Result()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("consume hosted onboard session: %w", err)
	}
	vals, ok := raw.([]any)
	if !ok || len(vals) < 4 {
		return nil, nil
	}
	verifier, _ := vals[0].(string)
	if verifier == "" {
		return nil, nil
	}
	redirectURI, _ := vals[1].(string)
	platform, _ := vals[2].(string)
	storedState, _ := vals[3].(string)
	if storedState == "" {
		storedState = state
	}
	return &service.HostedOnboardSession{
		UserID:       userID,
		Platform:     platform,
		Purpose:      purpose,
		State:        storedState,
		CodeVerifier: verifier,
		RedirectURI:  redirectURI,
	}, nil
}

func (s *hostedOnboardStore) GetSession(ctx context.Context, sessionID string, userID int64, purpose string, now time.Time) (*service.HostedOnboardSession, error) {
	raw, err := hostedOnboardGetScript.Run(ctx, s.rdb, []string{hostedOnboardSessionKey(sessionID)},
		strconv.FormatInt(userID, 10), purpose, strconv.FormatInt(now.UnixMilli(), 10)).Result()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get hosted onboard session: %w", err)
	}
	vals, ok := raw.([]any)
	if !ok || len(vals) < 8 {
		return nil, nil
	}
	platform, _ := vals[0].(string)
	state, _ := vals[1].(string)
	verifier, _ := vals[2].(string)
	redirectURI, _ := vals[3].(string)
	deviceCode, _ := vals[4].(string)
	intervalStr, _ := vals[5].(string)
	proxyHash, _ := vals[6].(string)
	expiresMsStr, _ := vals[7].(string)
	interval, _ := strconv.ParseInt(intervalStr, 10, 64)
	expiresMs, _ := strconv.ParseInt(expiresMsStr, 10, 64)
	return &service.HostedOnboardSession{
		UserID:            userID,
		Platform:          platform,
		Purpose:           purpose,
		State:             state,
		CodeVerifier:      verifier,
		RedirectURI:       redirectURI,
		DeviceCode:        deviceCode,
		IntervalSeconds:   interval,
		ProxySnapshotHash: proxyHash,
		ExpiresAt:         time.UnixMilli(expiresMs).UTC(),
	}, nil
}

func (s *hostedOnboardStore) DeleteSession(ctx context.Context, sessionID string, userID int64, purpose string) error {
	_, err := hostedOnboardDeleteScript.Run(ctx, s.rdb, []string{hostedOnboardSessionKey(sessionID)},
		strconv.FormatInt(userID, 10), purpose).Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		return fmt.Errorf("delete hosted onboard session: %w", err)
	}
	return nil
}

func (s *hostedOnboardStore) CountAuthURL(ctx context.Context, userID int64, window time.Duration) (int64, error) {
	return s.count(ctx, hostedOnboardAuthURLKeyPrefix+strconv.FormatInt(userID, 10), window)
}

func (s *hostedOnboardStore) CountSubmit(ctx context.Context, userID int64, window time.Duration) (int64, error) {
	return s.count(ctx, hostedOnboardSubmitKeyPrefix+strconv.FormatInt(userID, 10), window)
}

func (s *hostedOnboardStore) PeekSubmitCount(ctx context.Context, userID int64, _ time.Duration) (int64, error) {
	n, err := s.rdb.Get(ctx, hostedOnboardSubmitKeyPrefix+strconv.FormatInt(userID, 10)).Int64()
	if errors.Is(err, redis.Nil) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("peek hosted onboard submit counter: %w", err)
	}
	return n, nil
}

func (s *hostedOnboardStore) count(ctx context.Context, key string, window time.Duration) (int64, error) {
	ms := window.Milliseconds()
	if ms < 1 {
		ms = 1
	}
	n, err := aitpInstallCounterScript.Run(ctx, s.rdb, []string{key}, ms).Int64()
	if err != nil {
		return 0, fmt.Errorf("hosted onboard counter: %w", err)
	}
	return n, nil
}
