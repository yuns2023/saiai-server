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

func TestGrokOAuthSessionStoreNilRedisFailsClosed(t *testing.T) {
	store := NewGrokOAuthSessionStore(nil)
	sess := &service.GrokOAuthSession{
		DeviceCode: "device-secret",
		UserCode:   "ABCD-1234",
		Interval:   5,
		CreatedAt:  time.Now().UTC(),
		ExpiresAt:  time.Now().UTC().Add(10 * time.Minute),
	}

	require.ErrorIs(t, store.Save(context.Background(), "raw-session-id", sess, time.Minute), service.ErrGrokOAuthSessionStoreUnavailable)
	require.ErrorIs(t, store.Update(context.Background(), "raw-session-id", sess, time.Minute), service.ErrGrokOAuthSessionStoreUnavailable)

	got, err := store.Get(context.Background(), "raw-session-id")
	require.Nil(t, got)
	require.ErrorIs(t, err, service.ErrGrokOAuthSessionStoreUnavailable)
}

func TestGrokOAuthSessionKeyIsHashed(t *testing.T) {
	raw := "super-secret-grok-session-id-98765"
	k := grokOAuthSessionKey(raw)
	require.True(t, strings.HasPrefix(k, grokOAuthSessionKeyPrefix))
	require.NotContains(t, k, raw)
}
