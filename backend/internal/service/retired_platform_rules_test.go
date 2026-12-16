//go:build unit

package service

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/model"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

// ---- error passthrough rules (B3) ----

func passthroughRule(id int64, platforms []string) *model.ErrorPassthroughRule {
	return &model.ErrorPassthroughRule{
		ID: id, Name: "r", Enabled: true, Priority: int(id), ErrorCodes: []int{422},
		MatchMode: model.MatchModeAny, Platforms: platforms, PassthroughCode: true, PassthroughBody: true,
	}
}

func TestErrorPassthroughRetiredOnlyRuleNeverMatches(t *testing.T) {
	svc := newTestService([]*model.ErrorPassthroughRule{passthroughRule(1, []string{"gemini"})})
	for _, platform := range []string{PlatformAnthropic, PlatformOpenAI, PlatformGemini, ""} {
		require.Nil(t, svc.MatchRule(platform, 422, []byte("x")), "a [gemini] rule must never match %q (never treated as [])", platform)
	}
	svc = newTestService([]*model.ErrorPassthroughRule{passthroughRule(1, []string{"GEMINI", "bogus"})})
	require.Nil(t, svc.MatchRule(PlatformAnthropic, 422, []byte("x")))
}

func TestErrorPassthroughMixedRuleKeepsSupportedPlatform(t *testing.T) {
	svc := newTestService([]*model.ErrorPassthroughRule{passthroughRule(1, []string{"anthropic", "gemini"})})
	require.NotNil(t, svc.MatchRule(PlatformAnthropic, 422, []byte("x")))
	require.Nil(t, svc.MatchRule(PlatformOpenAI, 422, []byte("x")))

	// Control: an explicit [] still means every platform.
	svc = newTestService([]*model.ErrorPassthroughRule{passthroughRule(1, []string{})})
	require.NotNil(t, svc.MatchRule(PlatformOpenAI, 422, []byte("x")))
}

func TestErrorPassthroughWriteValidation(t *testing.T) {
	ctx := context.Background()
	isValidation := func(err error) bool {
		_, ok := err.(*model.ValidationError)
		return ok
	}

	svc := newTestService(nil)
	for _, platforms := range [][]string{{"gemini"}, {"anthropic", "antigravity"}, {"bogus"}, {"sora"}} {
		_, err := svc.Create(ctx, passthroughRule(0, platforms))
		require.Error(t, err, platforms)
		require.True(t, isValidation(err), "create %v must be a 400 validation error", platforms)
	}
	_, err := svc.Create(ctx, passthroughRule(0, []string{"anthropic", "openai"}))
	require.NoError(t, err)
	_, err = svc.Create(ctx, passthroughRule(0, []string{}))
	require.NoError(t, err)

	// Existing rule that still has a retired value.
	svc = newTestService([]*model.ErrorPassthroughRule{passthroughRule(1, []string{"gemini"}), passthroughRule(2, []string{"anthropic", "gemini"}), passthroughRule(3, []string{"anthropic"})})

	// Saved unchanged (e.g. only renamed): accepted, still never matches.
	renamed := passthroughRule(1, []string{"gemini"})
	renamed.Name = "renamed"
	_, err = svc.Update(ctx, renamed)
	require.NoError(t, err)
	stored, err := svc.repo.List(ctx)
	require.NoError(t, err)
	svc.setLocalCache(stored)
	for _, platform := range []string{PlatformAnthropic, PlatformOpenAI} {
		if matched := svc.MatchRule(platform, 422, []byte("x")); matched != nil {
			require.NotEqual(t, int64(1), matched.ID, "the saved [gemini] rule must stay inert for %s", platform)
		}
	}

	// Cleared to [] would widen to every platform: rejected.
	_, err = svc.Update(ctx, passthroughRule(1, []string{}))
	require.True(t, isValidation(err), "clearing a retired-only list must be rejected, got %v", err)
	_, err = svc.Update(ctx, passthroughRule(2, nil))
	require.True(t, isValidation(err), "clearing a mixed list with a retired value must be rejected, got %v", err)

	// Dropping the retired value narrows: accepted.
	_, err = svc.Update(ctx, passthroughRule(2, []string{"anthropic"}))
	require.NoError(t, err)

	// Adding a retired value is rejected.
	_, err = svc.Update(ctx, passthroughRule(3, []string{"anthropic", "gemini"}))
	require.True(t, isValidation(err), "adding gemini must be rejected, got %v", err)
	// Swapping one retired value for another is adding: rejected.
	_, err = svc.Update(ctx, passthroughRule(1, []string{"antigravity"}))
	require.True(t, isValidation(err), "swapping retired values must be rejected, got %v", err)
}

// ---- ops log filter rules (B3) ----

func TestOpsLogFiltersHistoricalRetiredRuleDoesNotBreakTheSet(t *testing.T) {
	ctx := context.Background()
	geminiRule := OpsLogFilterRule{ID: "old-gemini", Name: "Gemini overload", Enabled: true, Source: "upstream", Platform: PlatformGemini, StatusCodes: []int{503}, Keywords: []string{"overloaded"}, MatchMode: "all"}
	soraRule := OpsLogFilterRule{ID: "old-sora", Name: "Sora", Enabled: true, Source: "upstream", Platform: PlatformSora, StatusCodes: []int{503}, Keywords: []string{"overloaded"}, MatchMode: "all"}
	anthropicRule := opsLogFilterUpstreamRule()
	anthropicRule.Platform = PlatformAnthropic
	raw, err := json.Marshal([]OpsLogFilterRule{geminiRule, soraRule, anthropicRule})
	require.NoError(t, err)

	repo := newRuntimeSettingRepoStub()
	repo.values[SettingKeyOpsLogFilters] = string(raw)
	svc := &OpsService{settingRepo: repo}

	config, err := svc.GetOpsLogFilters(ctx)
	require.NoError(t, err, "a stored retired-platform rule must not make the set fail to load")
	require.Len(t, config.Rules, 3)

	// The supported rule still applies.
	require.True(t, svc.FilterOpsLogEvents(ctx, []OpsLogFilterEvent{{Source: "upstream", Platform: PlatformAnthropic, StatusCode: 503, Message: "overloaded"}}))
	// The retired rules never match (logs are kept, never hidden).
	require.False(t, svc.FilterOpsLogEvents(ctx, []OpsLogFilterEvent{{Source: "upstream", Platform: PlatformGemini, StatusCode: 503, Message: "overloaded"}}))
	require.False(t, svc.FilterOpsLogEvents(ctx, []OpsLogFilterEvent{{Source: "upstream", Platform: PlatformSora, StatusCode: 503, Message: "overloaded"}}))

	// Saving the set back unchanged (admin edited something else) is accepted.
	edited := []OpsLogFilterRule{geminiRule, soraRule, anthropicRule}
	edited[2].Name = "renamed"
	updated, err := svc.UpdateOpsLogFilters(ctx, &OpsLogFilterUpdate{Rules: edited, Revision: config.Revision})
	require.NoError(t, err)

	// A new rule on a retired platform is rejected.
	added := append(append([]OpsLogFilterRule{}, edited...), OpsLogFilterRule{ID: "new-gemini", Name: "n", Enabled: true, Source: "upstream", Platform: PlatformGemini, StatusCodes: []int{503}, Keywords: []string{"x"}, MatchMode: "all"})
	_, err = svc.UpdateOpsLogFilters(ctx, &OpsLogFilterUpdate{Rules: added, Revision: updated.Revision})
	require.Equal(t, "OPS_LOG_FILTER_INVALID", infraerrors.Reason(err))

	// Moving an existing rule onto a retired platform is rejected.
	moved := append([]OpsLogFilterRule{}, edited...)
	moved[2].Platform = PlatformGemini
	_, err = svc.UpdateOpsLogFilters(ctx, &OpsLogFilterUpdate{Rules: moved, Revision: updated.Revision})
	require.Equal(t, "OPS_LOG_FILTER_INVALID", infraerrors.Reason(err))

	// Arbitrary strings are rejected too.
	bogus := append([]OpsLogFilterRule{}, edited...)
	bogus[2].Platform = "bogus"
	_, err = svc.UpdateOpsLogFilters(ctx, &OpsLogFilterUpdate{Rules: bogus, Revision: updated.Revision})
	require.Equal(t, "OPS_LOG_FILTER_INVALID", infraerrors.Reason(err))
}

// ---- alert rules (B3) ----

func TestOpsAlertRulePlatformWriteValidation(t *testing.T) {
	scoped := func(platform string) map[string]any {
		if platform == "" {
			return map[string]any{}
		}
		return map[string]any{"platform": platform}
	}
	// Create.
	require.NoError(t, validateOpsAlertRulePlatformForWrite(scoped(""), nil))
	require.NoError(t, validateOpsAlertRulePlatformForWrite(scoped(PlatformAnthropic), nil))
	require.NoError(t, validateOpsAlertRulePlatformForWrite(scoped(PlatformOpenAI), nil))
	for _, p := range []string{PlatformGemini, PlatformAntigravity, PlatformSora, "bogus"} {
		require.Error(t, validateOpsAlertRulePlatformForWrite(scoped(p), nil), p)
	}
	// Update of a historical gemini rule.
	require.NoError(t, validateOpsAlertRulePlatformForWrite(scoped(PlatformGemini), scoped(PlatformGemini)), "unchanged is accepted")
	err := validateOpsAlertRulePlatformForWrite(scoped(""), scoped(PlatformGemini))
	require.Equal(t, "OPS_ALERT_RULE_PLATFORM_RETIRED", infraerrors.Reason(err), "clearing would widen to all platforms")
	require.NoError(t, validateOpsAlertRulePlatformForWrite(scoped(PlatformAnthropic), scoped(PlatformGemini)), "re-scoping to a supported platform is fine")
	require.Error(t, validateOpsAlertRulePlatformForWrite(scoped(PlatformSora), scoped(PlatformGemini)))
	// Update of a normal rule.
	require.Error(t, validateOpsAlertRulePlatformForWrite(scoped(PlatformGemini), scoped(PlatformAnthropic)))
	require.NoError(t, validateOpsAlertRulePlatformForWrite(scoped(""), scoped(PlatformAnthropic)))
}

type retiredAlertOpsRepo struct {
	OpsRepository
	mu      sync.Mutex
	rules   []*OpsAlertRule
	created []int64
	looked  []int64
}

func (r *retiredAlertOpsRepo) ListAlertRules(context.Context) ([]*OpsAlertRule, error) {
	return r.rules, nil
}

func (r *retiredAlertOpsRepo) GetLatestSystemMetrics(context.Context, int) (*OpsSystemMetricsSnapshot, error) {
	cpu := 99.0
	return &OpsSystemMetricsSnapshot{CPUUsagePercent: &cpu}, nil
}

func (r *retiredAlertOpsRepo) GetActiveAlertEvent(_ context.Context, ruleID int64) (*OpsAlertEvent, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.looked = append(r.looked, ruleID)
	return nil, nil
}

func (r *retiredAlertOpsRepo) GetLatestAlertEvent(context.Context, int64) (*OpsAlertEvent, error) {
	return nil, nil
}

func (r *retiredAlertOpsRepo) CreateAlertEvent(_ context.Context, event *OpsAlertEvent) (*OpsAlertEvent, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.created = append(r.created, event.RuleID)
	event.ID = int64(len(r.created))
	return event, nil
}

func (r *retiredAlertOpsRepo) UpsertJobHeartbeat(context.Context, *OpsUpsertJobHeartbeatInput) error {
	return nil
}

func TestOpsAlertEvaluatorSkipsRetiredPlatformRules(t *testing.T) {
	rule := func(id int64, platform string) *OpsAlertRule {
		return &OpsAlertRule{ID: id, Name: "cpu", Enabled: true, MetricType: "cpu_usage_percent", Operator: ">", Threshold: 50,
			WindowMinutes: 1, SustainedMinutes: 1, Severity: "P2", Filters: map[string]any{"platform": platform}}
	}
	repo := &retiredAlertOpsRepo{rules: []*OpsAlertRule{rule(1, PlatformGemini), rule(2, "bogus"), rule(3, PlatformAnthropic)}}
	svc := NewOpsAlertEvaluatorService(nil, repo, nil, nil, nil)
	svc.evaluateOnce(time.Minute)

	require.Equal(t, []int64{3}, repo.looked, "retired-platform rules are never evaluated")
	require.Equal(t, []int64{3}, repo.created, "only the supported-platform rule fires")
}

// ---- ops retry: upstream events and retired paths (B1/B2) ----

type retryErrorLogRepo struct {
	OpsRepository
	detail *OpsErrorLogDetail
}

func (r *retryErrorLogRepo) GetErrorLogByID(context.Context, int64) (*OpsErrorLogDetail, error) {
	return r.detail, nil
}

func TestRetryUpstreamEventChecksParentAndEventPlatforms(t *testing.T) {
	events := func(platform string) string {
		raw, err := json.Marshal([]map[string]any{{"platform": platform, "account_id": 7, "upstream_request_body": `{"model":"x"}`}})
		require.NoError(t, err)
		return string(raw)
	}
	for _, tc := range []struct {
		name, parentPlatform, parentPath, eventPlatform string
	}{
		{"parent supported, event retired", PlatformAnthropic, "/v1/messages", PlatformGemini},
		{"parent supported, event bogus", PlatformOpenAI, "/v1/responses", "bogus"},
		{"parent retired, event supported", PlatformGemini, "/v1/messages", PlatformAnthropic},
		{"parent path retired, event supported", "", "/v1beta/models/x:generateContent", PlatformAnthropic},
	} {
		repo := &retryErrorLogRepo{detail: &OpsErrorLogDetail{
			OpsErrorLog: OpsErrorLog{ID: 1, Platform: tc.parentPlatform, RequestPath: tc.parentPath},
			RequestBody: `{"model":"x"}`, UpstreamErrors: events(tc.eventPlatform),
		}}
		// Only GetErrorLogByID is implemented: any later repository call
		// (retry attempt insert) would panic, so the refusal comes first.
		svc := &OpsService{opsRepo: repo}
		_, err := svc.RetryUpstreamEvent(context.Background(), 1, 1, 0)
		require.Equal(t, "OPS_RETRY_PLATFORM_RETIRED", infraerrors.Reason(err), tc.name)
	}
}

func TestOpsRetryRetiredPathCheckedBeforeClassification(t *testing.T) {
	for _, tc := range []struct{ path, platform string }{
		{"/v1beta/models/responses:generateContent", ""},
		{"/v1beta/models/responses:generateContent", PlatformAnthropic},
		{"/antigravity/v1/messages", ""},
		{"/antigravity", ""},
		{"/sora/v1/chat/completions", ""},
		{"/V1BETA/models/x?alt=sse", PlatformOpenAI},
	} {
		errorLog := &OpsErrorLogDetail{OpsErrorLog: OpsErrorLog{RequestPath: tc.path, Platform: tc.platform}, RequestBody: `{"model":"x"}`}
		require.Equal(t, "OPS_RETRY_PLATFORM_RETIRED", infraerrors.Reason(opsRetryPlatformRefusal(errorLog)), tc.path)
		exec := (&OpsService{}).executeRetry(context.Background(), errorLog, OpsRetryModeClient, nil)
		require.Equal(t, opsRetryStatusFailed, exec.status, tc.path)
		require.Contains(t, exec.errorMessage, "can no longer be retried", tc.path)
	}
	for _, path := range []string{"/v1/messages", "/v1/responses", "/responses", "/v1/soraish", "/x/antigravity-notes"} {
		require.NoError(t, opsRetryPlatformRefusal(&OpsErrorLogDetail{OpsErrorLog: OpsErrorLog{RequestPath: path, Platform: PlatformAnthropic}}), path)
	}
}

// ---- ops log filters: clearing a retired scope (B3) ----

func TestOpsLogFiltersRetiredRuleCannotBeClearedToAllPlatforms(t *testing.T) {
	ctx := context.Background()
	geminiRule := OpsLogFilterRule{ID: "old-gemini", Name: "Gemini overload", Enabled: true, Source: "upstream", Platform: PlatformGemini, StatusCodes: []int{503}, Keywords: []string{"overloaded"}, MatchMode: "all"}
	other := opsLogFilterLocalRule()
	raw, err := json.Marshal([]OpsLogFilterRule{geminiRule, other})
	require.NoError(t, err)
	repo := newRuntimeSettingRepoStub()
	repo.values[SettingKeyOpsLogFilters] = string(raw)
	svc := &OpsService{settingRepo: repo}
	config, err := svc.GetOpsLogFilters(ctx)
	require.NoError(t, err)

	cleared := geminiRule
	cleared.Platform = ""
	_, err = svc.UpdateOpsLogFilters(ctx, &OpsLogFilterUpdate{Rules: []OpsLogFilterRule{cleared, other}, Revision: config.Revision})
	require.Equal(t, "OPS_LOG_FILTER_INVALID", infraerrors.Reason(err), "clearing would match every platform")
	require.Equal(t, string(raw), repo.values[SettingKeyOpsLogFilters])

	// Re-scoping to a supported platform is allowed.
	rescoped := geminiRule
	rescoped.Platform = PlatformOpenAI
	updated, err := svc.UpdateOpsLogFilters(ctx, &OpsLogFilterUpdate{Rules: []OpsLogFilterRule{rescoped, other}, Revision: config.Revision})
	require.NoError(t, err)

	// Deleting a (restored) retired rule is allowed.
	repo.values[SettingKeyOpsLogFilters] = string(raw)
	config, err = svc.GetOpsLogFilters(ctx)
	require.NoError(t, err)
	require.NotEqual(t, updated.Revision, config.Revision)
	_, err = svc.UpdateOpsLogFilters(ctx, &OpsLogFilterUpdate{Rules: []OpsLogFilterRule{other}, Revision: config.Revision})
	require.NoError(t, err)
}

// ---- error passthrough: only supported platforms in the match set (S2/N2) ----

func TestErrorPassthroughMatchSetHoldsOnlySupportedPlatforms(t *testing.T) {
	svc := newTestService([]*model.ErrorPassthroughRule{passthroughRule(1, []string{"anthropic", "gemini"})})
	require.Nil(t, svc.MatchRule(PlatformGemini, 422, []byte("x")), "mixed list must not match gemini")
	require.NotNil(t, svc.MatchRule(PlatformAnthropic, 422, []byte("x")))

	svc = newTestService([]*model.ErrorPassthroughRule{passthroughRule(1, []string{"anthropic", "   "})})
	require.Nil(t, svc.MatchRule("", 422, []byte("x")), "a blank entry must not match an empty platform")
	require.NotNil(t, svc.MatchRule(PlatformAnthropic, 422, []byte("x")))

	svc = newTestService([]*model.ErrorPassthroughRule{passthroughRule(1, []string{"   "})})
	require.Nil(t, svc.MatchRule("", 422, []byte("x")))
	require.Nil(t, svc.MatchRule(PlatformAnthropic, 422, []byte("x")), "a blank-only list never becomes every platform")

	// The stored list itself is not rewritten.
	rule := passthroughRule(1, []string{"anthropic", "gemini"})
	svc = newTestService([]*model.ErrorPassthroughRule{rule})
	require.Equal(t, []string{"anthropic", "gemini"}, rule.Platforms)
}

func TestErrorPassthroughUpdateMissingRuleIsNotFound(t *testing.T) {
	svc := newTestService(nil)
	_, err := svc.Update(context.Background(), passthroughRule(99, []string{"anthropic"}))
	require.Equal(t, "ERROR_PASSTHROUGH_RULE_NOT_FOUND", infraerrors.Reason(err))
}
