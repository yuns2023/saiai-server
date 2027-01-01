//go:build unit

package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/oauth"
	"github.com/stretchr/testify/require"
)

func TestMarketPlanForKind(t *testing.T) {
	for kind, plan := range map[string]string{
		HostedPlanKindPro: "pro", HostedPlanKindTeamStandard: "pro",
		HostedPlanKindMax: "max", HostedPlanKindTeamPremium: "max",
		HostedPlanKindUltra: "ultra",
	} {
		require.Equal(t, plan, MarketPlanForKind(kind), kind)
		require.True(t, ValidHostedPlanKind(kind), kind)
	}
	for _, bad := range []string{"", "Pro", "team", "enterprise", " pro"} {
		require.Empty(t, MarketPlanForKind(bad), bad)
		require.False(t, ValidHostedPlanKind(bad), bad)
	}
}

// The kind is checked with the other formats: nothing is counted or
// consumed for a missing or unknown kind.
func TestHostedSubmitRequiresPlanKindBeforeCounting(t *testing.T) {
	h := newHostedHarness(t)
	sid, code := h.authorize(t, 5)
	for _, kind := range []string{"", "enterprise", "PRO"} {
		_, err := h.svc.Submit(context.Background(), 5, HostedSubmitInput{PlanKind: kind, SessionID: sid, Code: code, DisplayName: "n"})
		require.Equal(t, "SELF_ONBOARD_INVALID_INPUT", hostedReason(err), kind)
	}
	require.Zero(t, h.store.submit, "not counted")
	require.NotNil(t, h.store.sessions[sid], "session kept")
	require.Zero(t, h.oauth.calls)

	app, err := h.svc.Submit(context.Background(), 5, HostedSubmitInput{PlanKind: HostedPlanKindTeamPremium, SessionID: sid, Code: code, DisplayName: "n"})
	require.NoError(t, err)
	require.Equal(t, HostedPlanKindTeamPremium, h.repo.created[0].PlanKind)
	require.Equal(t, HostedApplicationStatusPending, app.Status)
	require.Empty(t, h.repo.approves, "no user proxy: never approved automatically")
}

func (h *hostedHarness) submitWithProxy(t *testing.T) (*HostedApplication, error) {
	t.Helper()
	sid, code := h.authorize(t, 5)
	return h.svc.Submit(context.Background(), 5, HostedSubmitInput{PlanKind: HostedPlanKindMax, SessionID: sid, Code: code, DisplayName: "n",
		Proxy: &HostedProxyInput{Protocol: "socks5h", Host: "proxy.example.com", Port: 1080}})
}

// pendingFromCreate makes Get answer the application CreatePending stored.
func (h *hostedHarness) pendingFromCreate(status func() string) {
	h.repo.getFn = func(_ context.Context, id int64) (*HostedApplication, error) {
		in := h.repo.created[len(h.repo.created)-1]
		return &HostedApplication{ID: id, UserID: in.UserID, Status: status(), PlanKind: in.PlanKind,
			ProxyProtocol: in.Proxy.Protocol, ProxyHost: in.Proxy.Host, ProxyPort: in.Proxy.Port}, nil
	}
}

func TestHostedSubmitAutoApprovesWithOwnProxy(t *testing.T) {
	h := newHostedHarness(t)
	h.settings.values[SettingKeyHostedSelfOnboardAutoApproveEnabled] = "true"
	h.pendingFromCreate(func() string { return HostedApplicationStatusPending })
	var deadline time.Time
	h.repo.approveFn = func(ctx context.Context, p HostedApproveParams) (*HostedApproveResult, error) {
		deadline, _ = ctx.Deadline()
		return &HostedApproveResult{Application: &HostedApplication{ID: p.ApplicationID, Status: HostedApplicationStatusApproved, AutoApproved: true}, AccountID: 9, GroupID: 3}, nil
	}
	app, err := h.submitWithProxy(t)
	require.NoError(t, err)
	require.Equal(t, HostedApplicationStatusApproved, app.Status)
	require.True(t, app.AutoApproved)
	require.False(t, app.ResultPending)
	require.Len(t, h.repo.approves, 1)
	p := h.repo.approves[0]
	require.Equal(t, HostedApproveSourceAuto, p.Source)
	require.Zero(t, p.AdminUserID)
	require.True(t, p.UseSubmitted)
	require.Empty(t, p.MarketPlan, "the plan comes from the locked row's kind")
	require.False(t, deadline.IsZero(), "bounded")
	require.LessOrEqual(t, time.Until(deadline), hostedAutoApproveTimeout)

	// The template is the site default.
	spec, err := p.Build(&HostedApplicationSecrets{
		HostedApplication: HostedApplication{ID: 1, UserID: 5, ProxyHost: "proxy.example.com", ProxyProtocol: "socks5h", ProxyPort: 1080, UpstreamAccountUUID: "0b6b8f86-0d9b-4f4e-9f55-6a1f5d7c0a11"},
		Credentials:       map[string]any{"access_token": hostedTestAccessToken, "expires_at": h.now.Add(300 * 24 * time.Hour).Unix()},
	})
	require.NoError(t, err)
	require.Equal(t, DefaultHostedSelfOnboardConcurrency, spec.Concurrency)
	require.Equal(t, DefaultHostedSelfOnboardPriority, spec.Priority)
}

func TestHostedSubmitAutoApproveOnlyWhenSwitchOnAndOwnProxy(t *testing.T) {
	// Switch off: pending, never tried.
	h := newHostedHarness(t)
	h.pendingFromCreate(func() string { return HostedApplicationStatusPending })
	app, err := h.submitWithProxy(t)
	require.NoError(t, err)
	require.Equal(t, HostedApplicationStatusPending, app.Status)
	require.Empty(t, h.repo.approves)

	// Switch on, platform exchange proxy (no own proxy): pending, never tried.
	h = newHostedHarness(t)
	h.settings.values[SettingKeyHostedSelfOnboardAutoApproveEnabled] = "true"
	sid, code := h.authorize(t, 5)
	app, err = h.svc.Submit(context.Background(), 5, HostedSubmitInput{PlanKind: HostedPlanKindPro, SessionID: sid, Code: code, DisplayName: "n"})
	require.NoError(t, err)
	require.Equal(t, HostedApplicationStatusPending, app.Status)
	require.Empty(t, h.repo.approves)
}

// A failed automatic approval returns the application as it really is.
func TestHostedAutoApproveFallbackReturnsRealStatus(t *testing.T) {
	for _, status := range []string{HostedApplicationStatusPending, HostedApplicationStatusRejected, HostedApplicationStatusCancelled, HostedApplicationStatusApproved} {
		h := newHostedHarness(t)
		h.settings.values[SettingKeyHostedSelfOnboardAutoApproveEnabled] = "true"
		current := HostedApplicationStatusPending
		h.pendingFromCreate(func() string { return current })
		h.repo.approveFn = func(context.Context, HostedApproveParams) (*HostedApproveResult, error) {
			current = status // someone else won meanwhile (or nobody: still pending)
			return nil, ErrSelfOnboardAutoApproveOff
		}
		app, err := h.submitWithProxy(t)
		require.NoError(t, err, status)
		require.Equal(t, status, app.Status)
		require.False(t, app.ResultPending, status)
	}
}

func TestHostedAutoApproveUnknownOutcome(t *testing.T) {
	h := newHostedHarness(t)
	h.settings.values[SettingKeyHostedSelfOnboardAutoApproveEnabled] = "true"
	gets := 0
	h.repo.getFn = func(_ context.Context, id int64) (*HostedApplication, error) {
		gets++
		if gets == 1 { // the pre-transaction read of the approval path
			in := h.repo.created[0]
			return &HostedApplication{ID: id, Status: HostedApplicationStatusPending, ProxyHost: in.Proxy.Host, ProxyProtocol: "socks5h", ProxyPort: 1080}, nil
		}
		return nil, errors.New("database unavailable")
	}
	h.repo.approveFn = func(context.Context, HostedApproveParams) (*HostedApproveResult, error) {
		return nil, context.DeadlineExceeded
	}
	app, err := h.submitWithProxy(t)
	require.NoError(t, err, "stored: the submission succeeded")
	require.True(t, app.ResultPending)
	require.Equal(t, int64(1), app.ID)
	require.Equal(t, HostedApplicationStatusPending, app.Status)
}

// The automatic approval does not die with the request: a client that hung
// up must not abort it half-way.
func TestHostedAutoApproveSurvivesRequestCancel(t *testing.T) {
	h := newHostedHarness(t)
	h.settings.values[SettingKeyHostedSelfOnboardAutoApproveEnabled] = "true"
	h.repo.getApp = &HostedApplication{ID: 4, Status: HostedApplicationStatusPending, ProxyHost: "proxy.example.com", ProxyProtocol: "socks5h", ProxyPort: 1080}
	var approveCtxErr error
	h.repo.approveFn = func(ctx context.Context, p HostedApproveParams) (*HostedApproveResult, error) {
		approveCtxErr = ctx.Err()
		return &HostedApproveResult{Application: &HostedApplication{ID: p.ApplicationID, Status: HostedApplicationStatusApproved}}, nil
	}
	reqCtx, cancel := context.WithCancel(context.Background())
	cancel()
	app := h.svc.autoApprove(reqCtx, &HostedApplication{ID: 4, UserID: 5, Status: HostedApplicationStatusPending}, "c1")
	require.NoError(t, approveCtxErr)
	require.Equal(t, HostedApplicationStatusApproved, app.Status)
}

func TestHostedConfigAutoApproveEnabled(t *testing.T) {
	h := newHostedHarness(t)
	cfg, err := h.svc.Config(context.Background(), 5)
	require.NoError(t, err)
	require.False(t, cfg.AutoApproveEnabled, "missing row = off")
	h.settings.values[SettingKeyHostedSelfOnboardAutoApproveEnabled] = "true"
	cfg, err = h.svc.Config(context.Background(), 5)
	require.NoError(t, err)
	require.True(t, cfg.AutoApproveEnabled)
	h.settings.values[SettingKeyHostedSelfOnboardEnabled] = "false"
	cfg, err = h.svc.Config(context.Background(), 5)
	require.NoError(t, err)
	require.False(t, cfg.AutoApproveEnabled, "nothing is approved while self-onboarding is closed")
}

func TestHostedAutoApproveSettingRoundTrip(t *testing.T) {
	require.False(t, ParseHostedSelfOnboardSettings(map[string]string{}).AutoApproveEnabled)
	require.True(t, ParseHostedSelfOnboardSettings(map[string]string{SettingKeyHostedSelfOnboardAutoApproveEnabled: "true"}).AutoApproveEnabled)
	// Written only when the request carried the switch: a save of other
	// settings from a stale read never writes it back.
	updates := map[string]string{}
	hostedSelfOnboardSettingUpdates(&SystemSettings{HostedSelfOnboard: HostedSelfOnboardSettings{AutoApproveEnabled: true}}, updates)
	require.NotContains(t, updates, SettingKeyHostedSelfOnboardAutoApproveEnabled)
	require.Contains(t, updates, SettingKeyHostedSelfOnboardEnabled)
	hostedSelfOnboardSettingUpdates(&SystemSettings{HostedSelfOnboard: HostedSelfOnboardSettings{AutoApproveEnabled: true}, HostedSelfOnboardAutoApproveWrite: true}, updates)
	require.Equal(t, "true", updates[SettingKeyHostedSelfOnboardAutoApproveEnabled])
	require.Contains(t, HostedSelfOnboardSettingKeys(), SettingKeyHostedSelfOnboardAutoApproveEnabled)
}

func TestHostedSetAccountPlanKindValidates(t *testing.T) {
	h := newHostedHarness(t)
	bad := "enterprise"
	good := HostedPlanKindUltra
	agyUltra := HostedPlanKindAgyUltra
	codexPro := HostedPlanKindCodexPro
	grokHeavy := HostedPlanKindGrokHeavy
	_, err := h.svc.SetAccountPlanKind(context.Background(), 1, 7, nil, &bad)
	require.Equal(t, "SELF_ONBOARD_INVALID_INPUT", hostedReason(err))
	_, err = h.svc.SetAccountPlanKind(context.Background(), 1, 7, &bad, &good)
	require.Equal(t, "SELF_ONBOARD_INVALID_INPUT", hostedReason(err))
	require.Empty(t, h.repo.kindSets)
	res, err := h.svc.SetAccountPlanKind(context.Background(), 1, 7, nil, &good)
	require.NoError(t, err)
	require.Equal(t, good, *res.PlanKind)
	for _, kind := range []string{codexPro, agyUltra, grokHeavy} {
		k := kind
		res, err = h.svc.SetAccountPlanKind(context.Background(), 1, 7, nil, &k)
		require.NoError(t, err, kind)
		require.Equal(t, kind, *res.PlanKind)
	}
	_, err = h.svc.SetAccountPlanKind(context.Background(), 1, 0, nil, &good)
	require.Error(t, err)
}

// exchangeHook runs a function during the code exchange.
type exchangeHook struct {
	*hostedFakeOAuth
	during func()
}

func (e *exchangeHook) ExchangeCodeForToken(ctx context.Context, code, verifier, state, proxyURL string, isSetupToken bool) (*oauth.TokenResponse, error) {
	e.during()
	return e.hostedFakeOAuth.ExchangeCodeForToken(ctx, code, verifier, state, proxyURL, isSetupToken)
}

// The switch turned on while the code was being exchanged: the stored
// application is still approved automatically (read again after storing).
func TestHostedAutoApproveSwitchReadAfterStoring(t *testing.T) {
	h := newHostedHarness(t)
	h.svc.oauthClient = &exchangeHook{hostedFakeOAuth: h.oauth, during: func() {
		h.settings.values[SettingKeyHostedSelfOnboardAutoApproveEnabled] = "true"
	}}
	h.pendingFromCreate(func() string { return HostedApplicationStatusPending })
	app, err := h.submitWithProxy(t)
	require.NoError(t, err)
	require.Len(t, h.repo.approves, 1)
	require.Equal(t, HostedApplicationStatusApproved, app.Status)
}

// The switch was on when the submission started and off once it was stored:
// no automatic approval, and the answer is the application as read back
// (unknown when that read fails).
func TestHostedAutoApproveSwitchOffAfterStoringReadsBack(t *testing.T) {
	for _, readFails := range []bool{false, true} {
		h := newHostedHarness(t)
		h.settings.values[SettingKeyHostedSelfOnboardAutoApproveEnabled] = "true"
		h.svc.oauthClient = &exchangeHook{hostedFakeOAuth: h.oauth, during: func() {
			h.settings.values[SettingKeyHostedSelfOnboardAutoApproveEnabled] = "false"
		}}
		h.repo.getFn = func(_ context.Context, id int64) (*HostedApplication, error) {
			if readFails {
				return nil, errors.New("database unavailable")
			}
			return &HostedApplication{ID: id, Status: HostedApplicationStatusRejected}, nil
		}
		app, err := h.submitWithProxy(t)
		require.NoError(t, err)
		require.Empty(t, h.repo.approves)
		if readFails {
			require.True(t, app.ResultPending)
			require.Equal(t, HostedApplicationStatusPending, app.Status)
		} else {
			require.False(t, app.ResultPending)
			require.Equal(t, HostedApplicationStatusRejected, app.Status, "read back, not the insert snapshot")
		}
	}
}
