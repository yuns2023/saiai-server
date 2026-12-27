package service

import (
	"encoding/json"
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestShouldRejectNewSessionForHighFiveHourUsage(t *testing.T) {
	now := time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC)
	future := now.Add(2 * time.Hour)
	expired := now.Add(-time.Second)

	tests := []struct {
		name    string
		account *Account
		want    bool
	}{
		{
			name: "anthropic oauth above threshold",
			account: &Account{
				Platform:         PlatformAnthropic,
				Type:             AccountTypeOAuth,
				SessionWindowEnd: &future,
				Extra:            map[string]any{"session_window_utilization": 0.800001},
			},
			want: true,
		},
		{
			name: "anthropic setup token above threshold",
			account: &Account{
				Platform:         PlatformAnthropic,
				Type:             AccountTypeSetupToken,
				SessionWindowEnd: &future,
				Extra:            map[string]any{"session_window_utilization": json.Number("0.81")},
			},
			want: true,
		},
		{
			name: "anthropic exactly eighty percent is accepted",
			account: &Account{
				Platform:         PlatformAnthropic,
				Type:             AccountTypeOAuth,
				SessionWindowEnd: &future,
				Extra:            map[string]any{"session_window_utilization": 0.80},
			},
		},
		{
			name: "anthropic expired window is recovered",
			account: &Account{
				Platform:         PlatformAnthropic,
				Type:             AccountTypeOAuth,
				SessionWindowEnd: &expired,
				Extra:            map[string]any{"session_window_utilization": 0.99},
			},
		},
		{
			name: "anthropic missing reset fails open",
			account: &Account{
				Platform: PlatformAnthropic,
				Type:     AccountTypeOAuth,
				Extra:    map[string]any{"session_window_utilization": 0.99},
			},
		},
		{
			name: "anthropic missing utilization fails open",
			account: &Account{
				Platform:         PlatformAnthropic,
				Type:             AccountTypeOAuth,
				SessionWindowEnd: &future,
			},
		},
		{
			name: "anthropic out of range utilization fails open",
			account: &Account{
				Platform:         PlatformAnthropic,
				Type:             AccountTypeOAuth,
				SessionWindowEnd: &future,
				Extra:            map[string]any{"session_window_utilization": 81.0},
			},
		},
		{
			name: "anthropic non finite utilization fails open",
			account: &Account{
				Platform:         PlatformAnthropic,
				Type:             AccountTypeOAuth,
				SessionWindowEnd: &future,
				Extra:            map[string]any{"session_window_utilization": math.NaN()},
			},
		},
		{
			name: "openai oauth above threshold with absolute reset",
			account: &Account{
				Platform: PlatformOpenAI,
				Type:     AccountTypeOAuth,
				Extra: map[string]any{
					"codex_5h_used_percent": 80.0001,
					"codex_5h_reset_at":     future.Format(time.RFC3339),
				},
			},
			want: true,
		},
		{
			name: "openai exactly eighty percent is accepted",
			account: &Account{
				Platform: PlatformOpenAI,
				Type:     AccountTypeOAuth,
				Extra: map[string]any{
					"codex_5h_used_percent": "80",
					"codex_5h_reset_at":     future.Unix(),
				},
			},
		},
		{
			name: "openai expired absolute reset is recovered",
			account: &Account{
				Platform: PlatformOpenAI,
				Type:     AccountTypeOAuth,
				Extra: map[string]any{
					"codex_5h_used_percent": 95.0,
					"codex_5h_reset_at":     expired.Format(time.RFC3339),
				},
			},
		},
		{
			name: "openai missing utilization fails open",
			account: &Account{
				Platform: PlatformOpenAI,
				Type:     AccountTypeOAuth,
				Extra:    map[string]any{"codex_5h_reset_at": future.Format(time.RFC3339)},
			},
		},
		{
			name: "openai relative reset is anchored to usage update",
			account: &Account{
				Platform: PlatformOpenAI,
				Type:     AccountTypeOAuth,
				Extra: map[string]any{
					"codex_5h_used_percent":        95.0,
					"codex_5h_reset_after_seconds": 3600,
					"codex_usage_updated_at":       now.Add(-30 * time.Minute).Format(time.RFC3339),
				},
			},
			want: true,
		},
		{
			name: "openai expired relative reset is recovered",
			account: &Account{
				Platform: PlatformOpenAI,
				Type:     AccountTypeOAuth,
				Extra: map[string]any{
					"codex_5h_used_percent":        95.0,
					"codex_5h_reset_after_seconds": 60,
					"codex_usage_updated_at":       now.Add(-2 * time.Hour),
				},
			},
		},
		{
			name: "openai missing update for relative reset fails open",
			account: &Account{
				Platform: PlatformOpenAI,
				Type:     AccountTypeOAuth,
				Extra: map[string]any{
					"codex_5h_used_percent":        95.0,
					"codex_5h_reset_after_seconds": 3600,
				},
			},
		},
		{
			name: "openai malformed reset fails open",
			account: &Account{
				Platform: PlatformOpenAI,
				Type:     AccountTypeOAuth,
				Extra: map[string]any{
					"codex_5h_used_percent": 95.0,
					"codex_5h_reset_at":     "not-a-time",
				},
			},
		},
		{
			name: "openai out of range utilization fails open",
			account: &Account{
				Platform: PlatformOpenAI,
				Type:     AccountTypeOAuth,
				Extra: map[string]any{
					"codex_5h_used_percent": 100.01,
					"codex_5h_reset_at":     future.Format(time.RFC3339),
				},
			},
		},
		{
			name: "openai api key is not gated",
			account: &Account{
				Platform: PlatformOpenAI,
				Type:     AccountTypeAPIKey,
				Extra: map[string]any{
					"codex_5h_used_percent": 99.0,
					"codex_5h_reset_at":     future.Format(time.RFC3339),
				},
			},
		},
		{
			name: "nil account is accepted",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, shouldRejectNewSessionForHighFiveHourUsage(tt.account, now))
		})
	}
}

func TestShouldRejectNewSessionForHighFiveHourUsageWithPolicy(t *testing.T) {
	now := time.Date(2026, 9, 23, 0, 0, 0, 0, time.UTC)
	account := &Account{
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Extra: map[string]any{
			"codex_5h_used_percent": 94.0,
			"codex_5h_reset_at":     now.Add(time.Hour).Format(time.RFC3339),
		},
	}
	require.True(t, shouldRejectNewSessionForHighFiveHourUsageWithPolicy(account, now, NewSessionQuotaGuardPolicy{Enabled: true, ThresholdPercent: 80}))
	require.False(t, shouldRejectNewSessionForHighFiveHourUsageWithPolicy(account, now, NewSessionQuotaGuardPolicy{Enabled: false, ThresholdPercent: 80}))
	require.False(t, shouldRejectNewSessionForHighFiveHourUsageWithPolicy(account, now, NewSessionQuotaGuardPolicy{Enabled: true, ThresholdPercent: 95}))
	require.Equal(t, time.Hour, openAINewSessionQuotaGuardRetryAfter(account, now, NewSessionQuotaGuardPolicy{Enabled: true, ThresholdPercent: 80}))
}

func TestAccount_ClaudeOAuth5hNewSessionGuardPolicyDefaultsAndOverrides(t *testing.T) {
	var nilAcc *Account
	require.False(t, nilAcc.IsClaudeOAuth5hNewSessionGuardEnabled())
	require.Equal(t, 0.0, nilAcc.GetClaudeOAuth5hNewSessionGuardThresholdPercent())

	openAI := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	require.False(t, openAI.IsClaudeOAuth5hNewSessionGuardEnabled())
	require.Equal(t, 0.0, openAI.GetClaudeOAuth5hNewSessionGuardThresholdPercent())

	apiKey := &Account{Platform: PlatformAnthropic, Type: AccountTypeAPIKey}
	require.False(t, apiKey.IsClaudeOAuth5hNewSessionGuardEnabled())
	require.Equal(t, 0.0, apiKey.GetClaudeOAuth5hNewSessionGuardThresholdPercent())

	defaultClaude := &Account{Platform: PlatformAnthropic, Type: AccountTypeOAuth}
	require.Equal(t, NewSessionQuotaGuardPolicy{Enabled: true, ThresholdPercent: 80}, defaultClaude.ClaudeOAuth5hNewSessionGuardPolicy())

	nilValues := &Account{
		Platform: PlatformAnthropic,
		Type:     AccountTypeSetupToken,
		Extra: map[string]any{
			ClaudeOAuth5hNewSessionGuardEnabledKey:          nil,
			ClaudeOAuth5hNewSessionGuardThresholdPercentKey: nil,
		},
	}
	require.Equal(t, NewSessionQuotaGuardPolicy{Enabled: true, ThresholdPercent: 80}, nilValues.ClaudeOAuth5hNewSessionGuardPolicy())

	disabledCustom := &Account{
		Platform: PlatformAnthropic,
		Type:     AccountTypeOAuth,
		Extra: map[string]any{
			ClaudeOAuth5hNewSessionGuardEnabledKey:          false,
			ClaudeOAuth5hNewSessionGuardThresholdPercentKey: 65.5,
		},
	}
	require.Equal(t, NewSessionQuotaGuardPolicy{Enabled: false, ThresholdPercent: 65.5}, disabledCustom.ClaudeOAuth5hNewSessionGuardPolicy())

	outOfRange := &Account{
		Platform: PlatformAnthropic,
		Type:     AccountTypeOAuth,
		Extra: map[string]any{
			ClaudeOAuth5hNewSessionGuardEnabledKey:          "false",
			ClaudeOAuth5hNewSessionGuardThresholdPercentKey: 120.0,
		},
	}
	require.Equal(t, NewSessionQuotaGuardPolicy{Enabled: true, ThresholdPercent: 80}, outOfRange.ClaudeOAuth5hNewSessionGuardPolicy())

	for _, boundary := range []float64{1, 100} {
		acc := &Account{
			Platform: PlatformAnthropic,
			Type:     AccountTypeOAuth,
			Extra:    map[string]any{ClaudeOAuth5hNewSessionGuardThresholdPercentKey: boundary},
		}
		require.Equal(t, boundary, acc.GetClaudeOAuth5hNewSessionGuardThresholdPercent())
	}
}

func TestShouldRejectNewSessionForHighFiveHourUsage_ClaudePerAccountPolicy(t *testing.T) {
	now := time.Date(2026, 9, 23, 0, 0, 0, 0, time.UTC)
	future := now.Add(time.Hour)
	makeClaude := func(accountType string, util float64, extra map[string]any) *Account {
		m := map[string]any{"session_window_utilization": util}
		for k, v := range extra {
			m[k] = v
		}
		return &Account{
			Platform:         PlatformAnthropic,
			Type:             accountType,
			SessionWindowEnd: &future,
			Extra:            m,
		}
	}

	require.False(t, shouldRejectNewSessionForHighFiveHourUsage(makeClaude(AccountTypeOAuth, 0.80, nil), now))
	require.True(t, shouldRejectNewSessionForHighFiveHourUsage(makeClaude(AccountTypeOAuth, 0.801, nil), now))
	require.False(t, shouldRejectNewSessionForHighFiveHourUsage(makeClaude(AccountTypeOAuth, 0.95, map[string]any{
		ClaudeOAuth5hNewSessionGuardEnabledKey: false,
	}), now))
	require.True(t, shouldRejectNewSessionForHighFiveHourUsage(makeClaude(AccountTypeSetupToken, 0.61, map[string]any{
		ClaudeOAuth5hNewSessionGuardEnabledKey:          true,
		ClaudeOAuth5hNewSessionGuardThresholdPercentKey: 60.0,
	}), now))
	require.False(t, shouldRejectNewSessionForHighFiveHourUsage(makeClaude(AccountTypeSetupToken, 0.60, map[string]any{
		ClaudeOAuth5hNewSessionGuardEnabledKey:          true,
		ClaudeOAuth5hNewSessionGuardThresholdPercentKey: 60.0,
	}), now))
	require.False(t, shouldRejectNewSessionForHighFiveHourUsage(makeClaude(AccountTypeOAuth, 0.99, map[string]any{
		anthropicFiveHourAbsentExtraKey:                 true,
		ClaudeOAuth5hNewSessionGuardThresholdPercentKey: 50.0,
	}), now))
}

func TestValidateClaudeOAuth5hNewSessionGuardExtra(t *testing.T) {
	require.NoError(t, ValidateClaudeOAuth5hNewSessionGuardExtra(nil))
	require.NoError(t, ValidateClaudeOAuth5hNewSessionGuardExtra(map[string]any{}))
	require.NoError(t, ValidateClaudeOAuth5hNewSessionGuardExtra(map[string]any{
		ClaudeOAuth5hNewSessionGuardEnabledKey:          nil,
		ClaudeOAuth5hNewSessionGuardThresholdPercentKey: nil,
	}))
	require.NoError(t, ValidateClaudeOAuth5hNewSessionGuardExtra(map[string]any{
		ClaudeOAuth5hNewSessionGuardEnabledKey:          false,
		ClaudeOAuth5hNewSessionGuardThresholdPercentKey: 1,
	}))
	require.NoError(t, ValidateClaudeOAuth5hNewSessionGuardExtra(map[string]any{
		ClaudeOAuth5hNewSessionGuardEnabledKey:          true,
		ClaudeOAuth5hNewSessionGuardThresholdPercentKey: 100.0,
	}))
	require.NoError(t, ValidateClaudeOAuth5hNewSessionGuardExtra(map[string]any{
		ClaudeOAuth5hNewSessionGuardThresholdPercentKey: json.Number("82.5"),
	}))

	for _, bad := range []map[string]any{
		{ClaudeOAuth5hNewSessionGuardEnabledKey: "false"},
		{ClaudeOAuth5hNewSessionGuardEnabledKey: 0},
		{ClaudeOAuth5hNewSessionGuardThresholdPercentKey: 0},
		{ClaudeOAuth5hNewSessionGuardThresholdPercentKey: -10},
		{ClaudeOAuth5hNewSessionGuardThresholdPercentKey: 100.01},
		{ClaudeOAuth5hNewSessionGuardThresholdPercentKey: math.NaN()},
		{ClaudeOAuth5hNewSessionGuardThresholdPercentKey: math.Inf(1)},
		{ClaudeOAuth5hNewSessionGuardThresholdPercentKey: "not-a-number"},
		{ClaudeOAuth5hNewSessionGuardThresholdPercentKey: ""},
		{ClaudeOAuth5hNewSessionGuardThresholdPercentKey: true},
	} {
		require.Error(t, ValidateClaudeOAuth5hNewSessionGuardExtra(bad))
	}
}
