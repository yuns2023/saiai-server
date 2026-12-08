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
	expected, kind *string
	err            error
}

func (r *planKindRepo) SetAccountPlanKind(_ context.Context, _ int64, expected, kind *string) (*string, error) {
	r.expected, r.kind = expected, kind
	if r.err != nil {
		return nil, r.err
	}
	return kind, nil
}

func TestSetAccountPlanKindHandler(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &planKindRepo{}
	h := NewHostedApplicationHandler(service.NewHostedSelfOnboardService(repo, nil, nil, nil, nil, nil, nil))
	r := gin.New()
	r.PUT("/admin/accounts/:id/claude-plan-kind", h.SetAccountPlanKind)
	do := func(body string) (*httptest.ResponseRecorder, map[string]any) {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/admin/accounts/9/claude-plan-kind", strings.NewReader(body)))
		var out map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
		return w, out
	}

	w, out := do(`{"kind":"team_standard","expected":null}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	data, ok := out["data"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, map[string]any{"account_id": float64(9), "claude_plan_kind": "team_standard"}, data)
	require.Nil(t, repo.expected)
	require.Equal(t, "team_standard", *repo.kind)

	// Clearing (null) is allowed and passed through with the expected value.
	w, out = do(`{"kind":null,"expected":"max"}`)
	require.Equal(t, http.StatusOK, w.Code)
	data, ok = out["data"].(map[string]any)
	require.True(t, ok)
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
