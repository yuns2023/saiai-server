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

const grokOAuthSessionKeyPrefix = "grok_oauth:device_session:"

func grokOAuthSessionKey(sessionID string) string {
	return hashedKey(grokOAuthSessionKeyPrefix, sessionID)
}

type grokOAuthSessionStore struct {
	rdb *redis.Client
}

// NewGrokOAuthSessionStore creates a Redis-backed session store for Grok
// RFC 8628 Device Code onboarding and re-authorization.
func NewGrokOAuthSessionStore(rdb *redis.Client) service.GrokOAuthSessionStore {
	return &grokOAuthSessionStore{rdb: rdb}
}

func (s *grokOAuthSessionStore) Save(ctx context.Context, sessionID string, session *service.GrokOAuthSession, ttl time.Duration) error {
	if s == nil || s.rdb == nil {
		return service.ErrGrokOAuthSessionStoreUnavailable
	}
	if session == nil || sessionID == "" {
		return errors.New("invalid grok oauth session")
	}
	if ttl <= 0 || ttl > service.GrokOAuthMaxSessionTTL {
		ttl = service.GrokOAuthMaxSessionTTL
	}
	data, err := json.Marshal(session)
	if err != nil {
		return fmt.Errorf("marshal grok oauth session: %w", err)
	}
	ok, err := s.rdb.SetNX(ctx, grokOAuthSessionKey(sessionID), data, ttl).Result()
	if err != nil {
		return service.ErrGrokOAuthSessionStoreUnavailable.WithCause(err)
	}
	if !ok {
		return errors.New("grok oauth session collision")
	}
	return nil
}

func (s *grokOAuthSessionStore) Update(ctx context.Context, sessionID string, session *service.GrokOAuthSession, ttl time.Duration) error {
	if s == nil || s.rdb == nil {
		return service.ErrGrokOAuthSessionStoreUnavailable
	}
	if session == nil || sessionID == "" {
		return errors.New("invalid grok oauth session")
	}
	if ttl <= 0 {
		return nil
	}
	if ttl > service.GrokOAuthMaxSessionTTL {
		ttl = service.GrokOAuthMaxSessionTTL
	}
	data, err := json.Marshal(session)
	if err != nil {
		return fmt.Errorf("marshal grok oauth session: %w", err)
	}
	// SetXX updates the session only if it still exists so a concurrent delete
	// after completion/expiry can never be resurrected.
	if _, err := s.rdb.SetXX(ctx, grokOAuthSessionKey(sessionID), data, ttl).Result(); err != nil {
		return service.ErrGrokOAuthSessionStoreUnavailable.WithCause(err)
	}
	return nil
}

func (s *grokOAuthSessionStore) Get(ctx context.Context, sessionID string) (*service.GrokOAuthSession, error) {
	if s == nil || s.rdb == nil {
		return nil, service.ErrGrokOAuthSessionStoreUnavailable
	}
	if sessionID == "" {
		return nil, nil
	}
	raw, err := s.rdb.Get(ctx, grokOAuthSessionKey(sessionID)).Bytes()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return nil, nil
		}
		return nil, service.ErrGrokOAuthSessionStoreUnavailable.WithCause(err)
	}
	var session service.GrokOAuthSession
	if err := json.Unmarshal(raw, &session); err != nil {
		_ = s.rdb.Del(ctx, grokOAuthSessionKey(sessionID)).Err()
		return nil, nil
	}
	return &session, nil
}

func (s *grokOAuthSessionStore) Delete(ctx context.Context, sessionID string) error {
	if s == nil || s.rdb == nil || sessionID == "" {
		return nil
	}
	if err := s.rdb.Del(ctx, grokOAuthSessionKey(sessionID)).Err(); err != nil {
		return service.ErrGrokOAuthSessionStoreUnavailable.WithCause(err)
	}
	return nil
}
