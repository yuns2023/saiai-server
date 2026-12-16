//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Behavior regression for PR2b (IsSchedulableForModelWithContext lost its
// Antigravity overages branch): a Fable family 429 written under the shared
// Fable scope blocks every Fable model on that Anthropic account, other models
// stay schedulable, and an expired limit no longer blocks.
func TestIsSchedulableForModel_FableFamilyRateLimit(t *testing.T) {
	ctx := context.Background()
	future := time.Now().Add(30 * time.Minute).Format(time.RFC3339)
	past := time.Now().Add(-time.Minute).Format(time.RFC3339)
	limited := func(resetAt string) *Account {
		return &Account{ID: 1, Platform: PlatformAnthropic, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true,
			Extra: map[string]any{modelRateLimitsKey: map[string]any{AnthropicFableRateLimitKey: map[string]any{"rate_limit_reset_at": resetAt}}}}
	}

	active := limited(future)
	require.False(t, active.IsSchedulableForModelWithContext(ctx, "claude-fable-5"))
	require.False(t, active.IsSchedulableForModelWithContext(ctx, "claude-fable-5-20260101"))
	require.True(t, active.IsSchedulableForModelWithContext(ctx, "claude-sonnet-4-5"))
	require.Greater(t, active.GetModelRateLimitRemainingTimeWithContext(ctx, "claude-fable-5-20260101"), 25*time.Minute)

	expired := limited(past)
	require.True(t, expired.IsSchedulableForModelWithContext(ctx, "claude-fable-5-20260101"))
}
