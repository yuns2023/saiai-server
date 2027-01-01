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

// hostedOnboardClaimPollScript atomically checks owner, purpose, expiry,
// proxy snapshot hash binding, and next_poll_at_ms for a Device Code session.
// On success it reserves an in-flight lease of max(interval_seconds, lease_sec)
// without deleting the session so concurrent/overlapping polls are blocked
// while an upstream PollDeviceToken call is in flight.
//
// KEYS[1] session key; ARGV: user_id, purpose, expected_proxy_hash, now_ms, lease_sec.
var hostedOnboardClaimPollScript = redis.NewScript(`
local v = redis.call('HMGET', KEYS[1], 'user_id', 'purpose', 'expires_at_ms', 'platform', 'device_code', 'interval_seconds', 'proxy_hash', 'next_poll_at_ms')
if not v[1] or not v[5] or v[5] == '' then
  return {'invalid'}
end
if v[1] ~= ARGV[1] or v[2] ~= ARGV[2] then
  return {'invalid'}
end
local now_ms = tonumber(ARGV[4])
local exp_ms = tonumber(v[3])
if exp_ms == nil or now_ms == nil or exp_ms <= now_ms then
  redis.call('DEL', KEYS[1])
  return {'invalid'}
end
local stored_proxy_hash = v[7] or ''
if stored_proxy_hash ~= '' and ARGV[3] ~= stored_proxy_hash then
  return {'proxy_mismatch'}
end
local next_poll_ms = tonumber(v[8]) or 0
if next_poll_ms > now_ms then
  local wait_sec = math.ceil((next_poll_ms - now_ms) / 1000)
  if wait_sec < 1 then wait_sec = 1 end
  return {'wait', tostring(wait_sec)}
end
local interval = tonumber(v[6]) or 5
if interval < 5 then interval = 5 end
local lease = tonumber(ARGV[5]) or interval
if lease < interval then lease = interval end
local new_next_ms = now_ms + lease * 1000
redis.call('HSET', KEYS[1], 'interval_seconds', tostring(interval), 'next_poll_at_ms', tostring(new_next_ms))
return {'ok', v[4] or '', v[5], tostring(interval), stored_proxy_hash, v[3], tostring(new_next_ms)}
`)

// hostedOnboardPollBackoffScript atomically updates interval_seconds (+delta,
// capped at max(current_interval, max_interval) so an upstream-supplied
// interval above max_interval is never shortened) and releases the in-flight
// lease by setting next_poll_at_ms = now_ms + interval * 1000.
//
// KEYS[1] session key; ARGV: user_id, purpose, delta_sec, max_interval_sec, now_ms.
var hostedOnboardPollBackoffScript = redis.NewScript(`
local v = redis.call('HMGET', KEYS[1], 'user_id', 'purpose', 'interval_seconds')
if not v[1] or v[1] ~= ARGV[1] or v[2] ~= ARGV[2] then
  return 0
end
local interval = tonumber(v[3]) or 5
if interval < 5 then interval = 5 end
local delta = tonumber(ARGV[3]) or 0
local max_iv = tonumber(ARGV[4]) or 300
if delta > 0 then
  local cap = interval
  if max_iv > cap then
    cap = max_iv
  end
  interval = math.min(cap, interval + delta)
end
local now_ms = tonumber(ARGV[5]) or 0
local new_next_ms = now_ms + interval * 1000
redis.call('HSET', KEYS[1], 'interval_seconds', tostring(interval), 'next_poll_at_ms', tostring(new_next_ms))
return interval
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
	nextPollMs := int64(0)
	if !session.NextPollAt.IsZero() {
		nextPollMs = session.NextPollAt.UnixMilli()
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
		"next_poll_at_ms", strconv.FormatInt(nextPollMs, 10),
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

func (s *hostedOnboardStore) ClaimDevicePoll(ctx context.Context, sessionID string, userID int64, purpose, expectedProxyHash string, leaseSeconds int64, now time.Time) (*service.HostedDevicePollClaim, error) {
	raw, err := hostedOnboardClaimPollScript.Run(ctx, s.rdb, []string{hostedOnboardSessionKey(sessionID)},
		strconv.FormatInt(userID, 10), purpose, expectedProxyHash, strconv.FormatInt(now.UnixMilli(), 10), strconv.FormatInt(leaseSeconds, 10)).Result()
	if errors.Is(err, redis.Nil) {
		return &service.HostedDevicePollClaim{Status: service.HostedDevicePollInvalid}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("claim hosted onboard device poll: %w", err)
	}
	vals, ok := raw.([]any)
	if !ok || len(vals) == 0 {
		return &service.HostedDevicePollClaim{Status: service.HostedDevicePollInvalid}, nil
	}
	status, _ := vals[0].(string)
	switch status {
	case "wait":
		var waitSec int64 = 5
		if len(vals) >= 2 {
			if s, ok := vals[1].(string); ok {
				if parsed, pErr := strconv.ParseInt(s, 10, 64); pErr == nil && parsed > 0 {
					waitSec = parsed
				}
			}
		}
		return &service.HostedDevicePollClaim{Status: service.HostedDevicePollWait, RetryAfterSeconds: waitSec}, nil
	case "proxy_mismatch":
		return &service.HostedDevicePollClaim{Status: service.HostedDevicePollProxyMismatch}, nil
	case "ok":
		if len(vals) < 7 {
			return &service.HostedDevicePollClaim{Status: service.HostedDevicePollInvalid}, nil
		}
		platform, _ := vals[1].(string)
		deviceCode, _ := vals[2].(string)
		intervalStr, _ := vals[3].(string)
		proxyHash, _ := vals[4].(string)
		expiresMsStr, _ := vals[5].(string)
		nextPollMsStr, _ := vals[6].(string)
		interval, _ := strconv.ParseInt(intervalStr, 10, 64)
		expiresMs, _ := strconv.ParseInt(expiresMsStr, 10, 64)
		nextPollMs, _ := strconv.ParseInt(nextPollMsStr, 10, 64)
		return &service.HostedDevicePollClaim{
			Status: service.HostedDevicePollOK,
			Session: &service.HostedOnboardSession{
				UserID:            userID,
				Platform:          platform,
				Purpose:           purpose,
				DeviceCode:        deviceCode,
				IntervalSeconds:   interval,
				NextPollAt:        time.UnixMilli(nextPollMs).UTC(),
				ProxySnapshotHash: proxyHash,
				ExpiresAt:         time.UnixMilli(expiresMs).UTC(),
			},
		}, nil
	default:
		return &service.HostedDevicePollClaim{Status: service.HostedDevicePollInvalid}, nil
	}
}

func (s *hostedOnboardStore) RecordDevicePollBackoff(ctx context.Context, sessionID string, userID int64, purpose string, deltaSeconds, maxIntervalSeconds int64, now time.Time) (int64, error) {
	n, err := hostedOnboardPollBackoffScript.Run(ctx, s.rdb, []string{hostedOnboardSessionKey(sessionID)},
		strconv.FormatInt(userID, 10), purpose,
		strconv.FormatInt(deltaSeconds, 10),
		strconv.FormatInt(maxIntervalSeconds, 10),
		strconv.FormatInt(now.UnixMilli(), 10),
	).Int64()
	if errors.Is(err, redis.Nil) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("record hosted onboard device poll backoff: %w", err)
	}
	return n, nil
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
