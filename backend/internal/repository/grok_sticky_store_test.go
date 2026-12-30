//go:build unit

package repository

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestGrokStickyStoreNilRedisFailsClosed(t *testing.T) {
	store := NewGrokStickyStore(nil)
	ctx := context.Background()

	_, err := store.ClaimPendingNX(ctx, 1, "conv-1", 3, "tok", time.Minute)
	require.Error(t, err)

	_, err = store.ConfirmIfOwner(ctx, 1, "conv-1", 3, "tok", time.Hour)
	require.Error(t, err)

	_, err = store.ClearIfOwner(ctx, 1, "conv-1", 3, "tok")
	require.Error(t, err)

	_, err = store.ClearForAccount(ctx, 1, "conv-1", 3)
	require.Error(t, err)

	_, err = store.ReplaceStaleConfirmedIfAccount(ctx, 1, "conv-1", 3, 4, "tok", time.Minute)
	require.Error(t, err)
}

func TestGrokStickyKeyIsolationAndFormat(t *testing.T) {
	p1 := grokStickyPendingKey(10, "conv-secret-uuid")
	p2 := grokStickyPendingKey(10, "conv-other-uuid")
	p3 := grokStickyPendingKey(11, "conv-secret-uuid")
	c1 := grokStickyConfirmedKey(10, "conv-secret-uuid")

	require.True(t, strings.HasPrefix(p1, "grok_sticky:pending:10:"))
	require.True(t, strings.HasPrefix(c1, "grok_sticky:confirmed:10:"))
	require.NotContains(t, p1, "conv-secret-uuid", "raw sticky key must be hashed")
	require.NotContains(t, c1, "conv-secret-uuid", "raw sticky key must be hashed")
	require.NotEqual(t, p1, p2, "different sticky keys must not collide")
	require.NotEqual(t, p1, p3, "different groups must not collide")
	require.NotEqual(t, p1, c1, "pending and confirmed keys must be distinct")

	aid, tok := parseGrokStickyValue(formatGrokStickyValue(42, "owner-xyz"))
	require.Equal(t, int64(42), aid)
	require.Equal(t, "owner-xyz", tok)

	aidNoTok, emptyTok := parseGrokStickyValue("99")
	require.Equal(t, int64(99), aidNoTok)
	require.Empty(t, emptyTok)
}
