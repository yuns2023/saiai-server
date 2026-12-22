//go:build unit

package repository

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestAntigravityOAuthSessionStoreNilRedisFailsClosed(t *testing.T) {
	store := NewAntigravityOAuthSessionStore(nil)
	err := store.Save(context.Background(), "raw-session-secret", &service.AntigravityOAuthSession{
		State:        "state-1",
		CodeVerifier: "verifier-1",
		CreatedAt:    time.Now().UTC(),
	}, time.Minute)
	require.ErrorIs(t, err, service.ErrAntigravityOAuthSessionStoreUnavailable)

	session, res, err := store.ConsumeMatchingState(context.Background(), "raw-session-secret", "state-1")
	require.Nil(t, session)
	require.Equal(t, service.AntigravityConsumeNotFound, res)
	require.ErrorIs(t, err, service.ErrAntigravityOAuthSessionStoreUnavailable)
}

func TestAntigravityOAuthSessionKeyIsHashed(t *testing.T) {
	raw := "super-secret-session-id-12345"
	k := antigravityOAuthSessionKey(raw)
	ak := antigravityOAuthAttemptsKey(raw)
	require.True(t, strings.HasPrefix(k, antigravityOAuthSessionKeyPrefix))
	require.True(t, strings.HasPrefix(ak, antigravityOAuthAttemptsKeyPrefix))
	require.NotContains(t, k, raw)
	require.NotContains(t, ak, raw)
	require.NotEqual(t, k, ak)
}
