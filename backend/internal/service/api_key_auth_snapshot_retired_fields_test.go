//go:build unit

package service

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// oldV11AuthSnapshotJSON is a schema-version-11 auth cache entry as written by
// the release before the retired-platform fields were removed: its group still
// carries image_price_*, sora_*, mcp_xml_inject and supported_model_scopes.
// Every retained field has a non-zero value so a lost field shows up.
const oldV11AuthSnapshotJSON = `{
  "not_found": false,
  "snapshot": {
    "schema_version": 11,
    "smart_switch_version": 7,
    "smart_switch": {"payg_budget_usd": 12.5, "enabled": true, "group_ids": [21, 22], "payg_confirmed": true, "version": 7},
    "name": "old key",
    "api_key_id": 501,
    "user_id": 42,
    "group_id": 9,
    "status": "active",
    "ip_whitelist": ["10.0.0.0/8"],
    "ip_blacklist": ["192.0.2.1"],
    "user": {
      "claude_device_base_limit": 3,
      "is_trusted": true,
      "email": "old@example.com",
      "id": 42,
      "username": "old-user",
      "status": "active",
      "role": "user",
      "balance": 88.25,
      "payg_discount_multiplier": 0.75,
      "payg_discount_override_enabled": true,
      "effective_level": {"id": 2, "name": "gold", "rank": 2, "balance_threshold": 100, "payg_discount_multiplier": 0.9, "created_at": "2026-01-02T03:04:05Z", "updated_at": "2026-01-03T03:04:05Z"},
      "concurrency": 6
    },
    "group": {
      "id": 9,
      "name": "claude max",
      "platform": "anthropic",
      "status": "active",
      "subscription_type": "subscription",
      "hosted_usage_enabled": true,
      "market_tier": true,
      "market_pricing": "ask",
      "market_ask_min": "0.5",
      "market_ask_max": "1.5",
      "market_ask_step": "0.25",
      "is_exclusive": true,
      "rate_multiplier": 1.25,
      "required_level": {"id": 3, "name": "pro", "rank": 3, "balance_threshold": 50, "payg_discount_multiplier": 0.8, "created_at": "2026-02-02T03:04:05Z", "updated_at": "2026-02-03T03:04:05Z"},
      "model_rate_multipliers": {"claude-fable-5": 0.5},
      "five_hour_limit_usd": 5,
      "daily_limit_usd": 20,
      "weekly_limit_usd": 100,
      "monthly_limit_usd": 300,
      "image_price_1k": 0.1,
      "image_price_2k": 0.2,
      "image_price_4k": 0.4,
      "sora_image_price_360": 0.01,
      "sora_image_price_540": 0.02,
      "sora_video_price_per_request": 0.5,
      "sora_video_price_per_request_hd": 1,
      "claude_code_only": true,
      "allow_claude_context_1m_beta": true,
      "claude_oauth_request_gate_disabled": true,
      "disable_long_session_failover": true,
      "claude_environment_mode": "rewrite",
      "claude_environment_rewrite": true,
      "fallback_group_id": 10,
      "fallback_group_id_on_invalid_request": 11,
      "model_routing": {"claude-opus-*": [101, 102]},
      "model_routing_enabled": true,
      "blocked_model_patterns": ["gpt-*"],
      "mcp_xml_inject": true,
      "supported_model_scopes": ["claude", "gemini_text", "gemini_image"],
      "input_moderation_enabled": true,
      "input_moderation_auto_disable_user": true,
      "input_moderation_categories": ["PII"],
      "input_moderation_action_mode": "warn_then_cooldown",
      "input_moderation_cooldown_minutes": 30,
      "input_moderation_disable_after_hits": 3,
      "input_moderation_strike_window_hours": 24,
      "input_moderation_dedupe_minutes": 5,
      "input_moderation_policy": {"rules_version": "v2", "audit_categories": ["PII"], "enforcement_categories": ["PII"], "thresholds": {"PII": 80}, "input_scope": "full", "prefilter_mode": "observe"},
      "input_moderation_min_confidence": 70,
      "codex_client_policy": "official_only",
      "codex_cn_timezone_guard": true,
      "codex_timezone_action": "block",
      "client_attestation_policy": "observe",
      "claude_device_limit_mode": "enforce",
      "claude_device_base_limit": 4,
      "claude_entrypoint_policy": "observe",
      "claude_entrypoint_allowlist": ["cli"]
    },
    "quota": 50,
    "quota_used": 12.5,
    "expires_at": "2027-01-02T03:04:05Z",
    "rate_limit_5h": 1.5,
    "rate_limit_1d": 10,
    "rate_limit_7d": 60,
    "max_concurrency": 4,
    "market_max_rate": "1.25",
    "resale_rate": "2.5",
    "account_deny_loaded": true,
    "user_denied_account_ids": [7, 8],
    "key_denied_account_ids": [9]
  }
}`

var removedAuthSnapshotGroupKeys = []string{
	"image_price_1k", "image_price_2k", "image_price_4k",
	"sora_image_price_360", "sora_image_price_540",
	"sora_video_price_per_request", "sora_video_price_per_request_hd",
	"mcp_xml_inject", "supported_model_scopes",
}

func decodeOldV11Fixture(t *testing.T) map[string]any {
	t.Helper()
	var raw map[string]any
	require.NoError(t, json.Unmarshal([]byte(oldV11AuthSnapshotJSON), &raw))
	return raw
}

// A v11 snapshot written by the previous release (with the retired fields)
// decodes in this binary with every retained field unchanged; only the
// removed keys disappear. The schema version is not bumped, so such entries
// stay usable during a mixed-version deploy.
func TestAuthSnapshotV11WithRetiredFieldsDecodesUnchanged(t *testing.T) {
	require.Equal(t, 11, apiKeyAuthSnapshotSchemaVersion, "removing retired fields must not bump the snapshot version")

	var entry APIKeyAuthCacheEntry
	require.NoError(t, json.Unmarshal([]byte(oldV11AuthSnapshotJSON), &entry))
	reencoded, err := json.Marshal(&entry)
	require.NoError(t, err)

	want := decodeOldV11Fixture(t)
	group := want["snapshot"].(map[string]any)["group"].(map[string]any)
	for _, k := range removedAuthSnapshotGroupKeys {
		_, ok := group[k]
		require.True(t, ok, "fixture carries removed key %s", k)
		delete(group, k)
	}
	wantJSON, err := json.Marshal(want)
	require.NoError(t, err)
	require.JSONEq(t, string(wantJSON), string(reencoded))
}

// The fixture covers every field the current snapshot structs serialize, so
// the round-trip above really compares all retained fields.
func TestAuthSnapshotV11FixtureCoversAllRetainedFields(t *testing.T) {
	raw := decodeOldV11Fixture(t)
	snap := raw["snapshot"].(map[string]any)
	for _, c := range []struct {
		typ  reflect.Type
		have map[string]any
	}{
		{reflect.TypeOf(APIKeyAuthSnapshot{}), snap},
		{reflect.TypeOf(APIKeyAuthUserSnapshot{}), snap["user"].(map[string]any)},
		{reflect.TypeOf(APIKeyAuthGroupSnapshot{}), snap["group"].(map[string]any)},
	} {
		for i := 0; i < c.typ.NumField(); i++ {
			name := strings.Split(c.typ.Field(i).Tag.Get("json"), ",")[0]
			if name == "" || name == "-" {
				continue
			}
			_, ok := c.have[name]
			require.True(t, ok, "%s.%s missing from the v11 fixture: add it (non-zero)", c.typ.Name(), name)
		}
	}
}

// The decoded snapshot is accepted from the cache and yields the same
// request-gating values as before.
func TestAuthSnapshotV11WithRetiredFieldsAppliesToAPIKey(t *testing.T) {
	var entry APIKeyAuthCacheEntry
	require.NoError(t, json.Unmarshal([]byte(oldV11AuthSnapshotJSON), &entry))
	svc := &APIKeyService{}
	key, used, err := svc.applyAuthCacheEntry("sk-old", &entry)
	require.NoError(t, err)
	require.True(t, used, "a v11 snapshot with retired fields is still a cache hit")
	require.NotNil(t, key)
	require.NotNil(t, key.Group)
	require.NotNil(t, key.User)

	require.Equal(t, int64(501), key.ID)
	require.Equal(t, "active", key.Status)
	require.Equal(t, []int64{7, 8}, key.UserDeniedAccountIDs)
	require.Equal(t, []int64{9}, key.KeyDeniedAccountIDs)
	require.Equal(t, 4, key.MaxConcurrency)
	require.Equal(t, 1.5, key.RateLimit5h)
	require.Equal(t, "1.25", key.MarketMaxRate.String())

	g := key.Group
	require.Equal(t, PlatformAnthropic, g.Platform)
	require.Equal(t, 1.25, g.RateMultiplier)
	require.Equal(t, map[string]float64{"claude-fable-5": 0.5}, g.ModelRateMultipliers)
	require.Equal(t, []string{"gpt-*"}, g.BlockedModelPatterns)
	require.Equal(t, map[string][]int64{"claude-opus-*": {101, 102}}, g.ModelRouting)
	require.True(t, g.ModelRoutingEnabled)
	require.Equal(t, SubscriptionTypeSubscription, g.SubscriptionType)
	require.Equal(t, 5.0, *g.FiveHourLimitUSD)
	require.Equal(t, 20.0, *g.DailyLimitUSD)
	require.Equal(t, 100.0, *g.WeeklyLimitUSD)
	require.Equal(t, 300.0, *g.MonthlyLimitUSD)
	require.True(t, g.ClaudeCodeOnly)
	require.True(t, g.DisableLongSessionFailover)
	require.Equal(t, int64(10), *g.FallbackGroupID)
	require.Equal(t, int64(11), *g.FallbackGroupIDOnInvalidRequest)
	require.True(t, g.MarketTier)
	require.Equal(t, MarketPricingAsk, g.MarketPricing)

	require.Equal(t, int64(42), key.User.ID)
	require.Equal(t, 88.25, key.User.Balance)
	require.Equal(t, 6, key.User.Concurrency)
}
