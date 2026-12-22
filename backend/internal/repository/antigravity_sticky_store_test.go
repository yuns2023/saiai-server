//go:build unit

package repository

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestAntigravityStickyStoreNilRedisFailsClosed(t *testing.T) {
	store := NewAntigravityStickyStore(nil)
	ctx := context.Background()

	_, err := store.ClaimPendingNX(ctx, 1, 2, "sess", 3, "tok", time.Minute)
	require.Error(t, err)

	_, err = store.ConfirmIfOwner(ctx, 1, 2, "sess", 3, "tok", time.Hour)
	require.Error(t, err)

	_, err = store.ClearIfOwner(ctx, 1, 2, "sess", 3, "tok")
	require.Error(t, err)

	_, err = store.ReplaceStaleConfirmedIfAccount(ctx, 1, 2, "sess", 3, 4, "tok", time.Minute)
	require.Error(t, err)
}

func TestAntigravityStickyKeyIsolationAndFormat(t *testing.T) {
	p1 := antigravityStickyPendingKey(10, 100, "same-session")
	p2 := antigravityStickyPendingKey(10, 101, "same-session")
	p3 := antigravityStickyPendingKey(11, 100, "same-session")
	c1 := antigravityStickyConfirmedKey(10, 100, "same-session")

	require.True(t, strings.HasPrefix(p1, "antigravity_sticky:pending:10:"))
	require.True(t, strings.HasPrefix(c1, "antigravity_sticky:confirmed:10:"))
	require.NotContains(t, p1, "same-session")
	require.NotEqual(t, p1, p2, "different API keys must not share sticky bindings")
	require.NotEqual(t, p1, p3, "different groups must not share sticky bindings")
	require.NotEqual(t, p1, c1)

	ctrl1 := antigravityStickyCtrlKey(10, 100)
	require.Equal(t, "antigravity_sticky:ctrl:10:100", ctrl1)

	aid, tok := parseStickyValue(formatStickyValue(42, "owner-abc"))
	require.Equal(t, int64(42), aid)
	require.Equal(t, "owner-abc", tok)
}
