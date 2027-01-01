//go:build unit

package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// An admin page that predates the switch (no field in the body) keeps the
// stored value; only an explicit value changes it.
func TestResolveHostedAutoApproveKeepsAbsentField(t *testing.T) {
	prev := &service.SystemSettings{HostedSelfOnboard: service.HostedSelfOnboardSettings{
		Enabled: true, AutoApproveEnabled: true, DefaultConcurrency: 3, DefaultDeviceLimit: 5, DefaultAdmissionsPerCycle: 1, DefaultIntervalHours: 24,
	}}
	var old UpdateSettingsRequest
	require.NoError(t, json.Unmarshal([]byte(`{"hosted_self_onboard_enabled":true}`), &old))
	got, msg := resolveHostedSelfOnboardSettings(&old, prev)
	require.Empty(t, msg)
	require.True(t, got.AutoApproveEnabled, "absent → kept")

	var off UpdateSettingsRequest
	require.NoError(t, json.Unmarshal([]byte(`{"hosted_self_onboard_auto_approve_enabled":false}`), &off))
	got, msg = resolveHostedSelfOnboardSettings(&off, prev)
	require.Empty(t, msg)
	require.False(t, got.AutoApproveEnabled)
	after := &service.SystemSettings{HostedSelfOnboard: got}
	require.Contains(t, diffHostedSelfOnboardSettings(prev, after), "hosted_self_onboard_auto_approve_enabled")
}

type planKindRepo struct {
	service.HostedApplicationRepository
	platform       string
	expected, kind *string
	err            error
}

func (r *planKindRepo) SetAccountPlanKind(_ context.Context, _ int64, expected, kind *string) (*service.AccountPlanKindUpdate, error) {
	r.expected, r.kind = expected, kind
	if r.err != nil {
		return nil, r.err
	}
	p := r.platform
	if p == "" {
		p = service.PlatformAnthropic
	}
	return &service.AccountPlanKindUpdate{Platform: p, PlanKind: kind}, nil
}

func TestSetAccountPlanKindHandler(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &planKindRepo{}
	h := NewHostedApplicationHandler(service.NewHostedSelfOnboardService(repo, nil, nil, nil, nil, nil, nil))
	r := gin.New()
	r.PUT("/admin/accounts/:id/plan-kind", h.SetAccountPlanKind)
	r.PUT("/admin/accounts/:id/claude-plan-kind", h.SetAccountPlanKind)
	doPath := func(path, body string) (*httptest.ResponseRecorder, map[string]any) {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, path, strings.NewReader(body)))
		var out map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
		return w, out
	}
	do := func(body string) (*httptest.ResponseRecorder, map[string]any) {
		return doPath("/admin/accounts/9/claude-plan-kind", body)
	}

	w, out := do(`{"kind":"team_standard","expected":null}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	data, ok := out["data"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, map[string]any{
		"account_id":       float64(9),
		"hosted_plan_kind": "team_standard",
		"claude_plan_kind": "team_standard",
	}, data)
	require.Nil(t, repo.expected)
	require.Equal(t, "team_standard", *repo.kind)

	// Non-Anthropic platform via /plan-kind: hosted_plan_kind set, claude_plan_kind stays null.
	repo.platform = service.PlatformAntigravity
	w, out = doPath("/admin/accounts/21/plan-kind", `{"kind":"agy_ultra","expected":"agy_pro"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	data, ok = out["data"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, map[string]any{
		"account_id":       float64(21),
		"hosted_plan_kind": "agy_ultra",
		"claude_plan_kind": nil,
	}, data)
	require.Equal(t, "agy_pro", *repo.expected)
	require.Equal(t, "agy_ultra", *repo.kind)
	repo.platform = service.PlatformAnthropic

	// Clearing (null) is allowed and passed through with the expected value.
	w, out = do(`{"kind":null,"expected":"max"}`)
	require.Equal(t, http.StatusOK, w.Code)
	data, ok = out["data"].(map[string]any)
	require.True(t, ok)
	require.Nil(t, data["hosted_plan_kind"])
	require.Nil(t, data["claude_plan_kind"])
	require.Equal(t, "max", *repo.expected)

	// A missing key is never read as null (clear / was unlabelled).
	for _, body := range []string{`{"expected":"max"}`, `{"kind":"pro"}`, `{}`, `{"kind":1,"expected":null}`} {
		w, _ = do(body)
		require.Equal(t, http.StatusBadRequest, w.Code, body)
	}
	// Unknown kind → 400; conflict → 409 with its own reason.
	w, _ = do(`{"kind":"enterprise","expected":null}`)
	require.Equal(t, http.StatusBadRequest, w.Code)
	repo.err = service.ErrAccountPlanKindConflict
	w, out = do(`{"kind":"pro","expected":null}`)
	require.Equal(t, http.StatusConflict, w.Code)
	require.Equal(t, "ACCOUNT_PLAN_KIND_CONFLICT", out["reason"])
}
