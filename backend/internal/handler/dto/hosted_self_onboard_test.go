//go:build unit

package dto

import (
	"encoding/json"
	"sort"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func hostedJSONKeys(t *testing.T, v any) []string {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	var m map[string]any
	require.NoError(t, json.Unmarshal(raw, &m))
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Explicit allowlists: the user and admin application DTOs never carry the
// upstream token, proxy credentials or the upstream identity.
func TestHostedApplicationDTOAllowlists(t *testing.T) {
	accountID := int64(9)
	reviewed := time.Now()
	app := &service.HostedApplication{ID: 1, UserID: 2, UserEmail: "u@example.com", Status: "approved", DisplayName: "n", Platform: service.PlatformAnthropic,
		UpstreamAccountUUID: "0b6b8f86-0d9b-4f4e-9f55-6a1f5d7c0a11", UpstreamAccountIdentity: "google-id-secret-123", UpstreamOrgUUID: "org", UpstreamEmail: "o@example.com",
		ProxyProtocol: "socks5h", ProxyHost: "proxy.example.com", ProxyPort: 1080, HasProxyAuth: true,
		AccountID: &accountID, ReviewedAt: &reviewed, CreatedAt: reviewed, PlanKind: service.HostedPlanKindTeamPremium, AutoApproved: true}

	user := HostedApplicationFromService(app)
	require.Equal(t, []string{"account_id", "created_at", "display_name", "id", "plan_kind", "platform", "proxy_display", "reject_reason", "reviewed_at", "status", "upstream_email"},
		hostedJSONKeys(t, user))
	require.Equal(t, service.HostedPlanKindTeamPremium, *user.PlanKind)
	require.Equal(t, service.PlatformAnthropic, user.Platform)
	require.Equal(t, "socks5h://proxy.example.com:1080", user.ProxyDisplay)

	admin := AdminHostedApplicationFromService(app)
	require.Equal(t, []string{"account_id", "auto_approved", "created_at", "display_name", "has_proxy_auth", "id", "plan_kind", "platform", "proxy_display", "proxy_host", "proxy_port",
		"proxy_protocol", "reject_reason", "reviewed_at", "status", "upstream_email", "user_email", "user_id"}, hostedJSONKeys(t, admin))
	require.True(t, admin.AutoApproved)

	// An application from before kinds: plan_kind is null (never ""), and the
	// submit answer says when its automatic approval outcome is unknown.
	old := *app
	old.PlanKind, old.ResultPending = "", true
	raw, err := json.Marshal(HostedApplicationFromService(&old))
	require.NoError(t, err)
	require.Contains(t, string(raw), `"plan_kind":null`)
	require.Contains(t, string(raw), `"result_pending":true`)

	for _, v := range []any{user, admin, HostedApplicationListFromService([]service.HostedApplication{*app})} {
		raw, err := json.Marshal(v)
		require.NoError(t, err)
		require.NotContains(t, string(raw), "access_token")
		require.NotContains(t, string(raw), "password")
		require.NotContains(t, string(raw), app.UpstreamAccountUUID)
		require.NotContains(t, string(raw), app.UpstreamAccountIdentity)
	}
	// Empty list is [] (not null) for the frontend.
	raw, err = json.Marshal(HostedApplicationListFromService(nil))
	require.NoError(t, err)
	require.JSONEq(t, `{"items":[]}`, string(raw))
}
