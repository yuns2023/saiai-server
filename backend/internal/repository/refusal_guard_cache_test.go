//go:build unit

package repository

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRefusalGuardCacheNilClientAndKeys(t *testing.T) {
	require.Equal(t, "saiai:refusal_guard:key:42", refusalGuardZSetKey(42))
	require.Equal(t, "saiai:refusal_guard:alerted:42", refusalGuardAlertedKey(42))
	require.Equal(t, "saiai:refusal_guard:cooldown:42", refusalGuardCooldownKey(42))

	c := &refusalGuardCache{}
	ctx := context.Background()
	count, err := c.RecordRefusal(ctx, 1, 1000, time.Minute, "1000-1")
	require.NoError(t, err)
	require.Zero(t, count)

	acquired, err := c.AcquireAlertDedupe(ctx, 1, time.Minute)
	require.NoError(t, err)
	require.False(t, acquired)

	require.NoError(t, c.SetCooldown(ctx, 1, time.Minute))

	evalCount, cdSec, err := c.Evaluate(ctx, 1, 1000, time.Minute)
	require.NoError(t, err)
	require.Zero(t, evalCount)
	require.Zero(t, cdSec)
}
