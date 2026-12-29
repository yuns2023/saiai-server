//go:build unit

package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type tempUnschedStub struct {
	called int
}

func (s *tempUnschedStub) TempUnscheduleRetryableError(_ context.Context, _ int64, _ *service.UpstreamFailoverError) {
	s.called++
}

func TestFailoverStateDisableCrossAccountSwitch(t *testing.T) {
	ctx := context.Background()

	t.Run("allows same-account retries then stops without switching", func(t *testing.T) {
		fs := NewFailoverState(10, true)
		fs.DisableCrossAccountSwitch = true
		unsched := &tempUnschedStub{}
		err503 := &service.UpstreamFailoverError{StatusCode: http.StatusServiceUnavailable, RetryableOnSameAccount: true}

		for i := 0; i < maxSameAccountRetries; i++ {
			require.Equal(t, FailoverContinue, fs.HandleFailoverError(ctx, unsched, 1, service.PlatformAnthropic, err503))
		}
		require.Equal(t, 0, unsched.called)
		require.Equal(t, FailoverExhausted, fs.HandleFailoverError(ctx, unsched, 1, service.PlatformAnthropic, err503))
		require.Equal(t, 1, unsched.called)
		require.Equal(t, 0, fs.SwitchCount)
	})

	for _, tc := range []struct {
		name string
		err  *service.UpstreamFailoverError
	}{
		{"401", &service.UpstreamFailoverError{StatusCode: http.StatusUnauthorized}},
		{"403", &service.UpstreamFailoverError{StatusCode: http.StatusForbidden}},
		{"429", &service.UpstreamFailoverError{StatusCode: http.StatusTooManyRequests}},
		{"carpool full", &service.UpstreamFailoverError{StatusCode: http.StatusTooManyRequests, Cause: service.ErrClaudeOAuthCarpoolDevicesFull}},
		{"market invalidated", &service.UpstreamFailoverError{StatusCode: http.StatusConflict, MarketInvalidated: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fs := NewFailoverState(10, true)
			fs.DisableCrossAccountSwitch = true
			action := fs.HandleFailoverError(ctx, &tempUnschedStub{}, 1, service.PlatformAnthropic, tc.err)
			require.Equal(t, FailoverExhausted, action)
			require.Equal(t, 0, fs.SwitchCount)
		})
	}

	t.Run("HandleSelectionExhausted stops immediately", func(t *testing.T) {
		fs := NewFailoverState(10, true)
		fs.DisableCrossAccountSwitch = true
		fs.LastFailoverErr = &service.UpstreamFailoverError{StatusCode: http.StatusServiceUnavailable}
		require.Equal(t, FailoverExhausted, fs.HandleSelectionExhausted(ctx))
	})
}

func TestSetNoRetryHeaderIfUncommitted(t *testing.T) {
	gin.SetMode(gin.TestMode)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	setNoRetryHeaderIfUncommitted(c, false)
	require.Equal(t, "false", w.Header().Get("x-should-retry"))

	w2 := httptest.NewRecorder()
	c2, _ := gin.CreateTestContext(w2)
	setNoRetryHeaderIfUncommitted(c2, true)
	require.Empty(t, w2.Header().Get("x-should-retry"))
}

type handlerRefusalGuardCacheStub struct {
	count       int64
	cooldownSec int64
}

func (s *handlerRefusalGuardCacheStub) RecordRefusal(_ context.Context, _ int64, _ int64, _ time.Duration, _ string) (int64, error) {
	return s.count, nil
}
func (s *handlerRefusalGuardCacheStub) AcquireAlertDedupe(_ context.Context, _ int64, _ time.Duration) (bool, error) {
	return false, nil
}
func (s *handlerRefusalGuardCacheStub) SetCooldown(_ context.Context, _ int64, _ time.Duration) error {
	return nil
}
func (s *handlerRefusalGuardCacheStub) Evaluate(_ context.Context, _ int64, _ int64, _ time.Duration) (int64, int64, error) {
	return s.count, s.cooldownSec, nil
}

func TestEvaluateRefusalGuardAppliesToUnassignedGroupEmptyPlatform(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfg := &config.Config{}
	cfg.Gateway.RefusalGuard = config.GatewayRefusalGuardConfig{
		Enabled:                true,
		WindowMinutes:          10,
		AlertThreshold:         5,
		BlockFailoverThreshold: 5,
		CooldownThreshold:      15,
		CooldownMinutes:        10,
		AlertDedupeMinutes:     30,
	}
	guard := service.NewRefusalGuardService(&handlerRefusalGuardCacheStub{count: 15, cooldownSec: 45}, nil, cfg)
	h := &GatewayHandler{refusalGuardService: guard}

	require.True(t, shouldEvaluateRefusalGuard("", guard))
	require.True(t, shouldEvaluateRefusalGuard(service.PlatformAnthropic, guard))
	require.False(t, shouldEvaluateRefusalGuard(service.PlatformOpenAI, guard))

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

	blocked, blockFailover := h.evaluateRefusalGuard(c, &service.APIKey{ID: 88}, "", false, nil)
	require.True(t, blocked)
	require.True(t, blockFailover)
	require.Equal(t, http.StatusTooManyRequests, w.Code)
	require.Equal(t, "45", w.Header().Get("Retry-After"))
	require.Equal(t, "false", w.Header().Get("x-should-retry"))
}

type fallbackGroupRepoStub struct {
	service.GroupRepository
	groups map[int64]*service.Group
}

func (r *fallbackGroupRepoStub) GetByID(_ context.Context, id int64) (*service.Group, error) {
	g, ok := r.groups[id]
	if !ok {
		return nil, service.ErrGroupNotFound
	}
	return g, nil
}

func (r *fallbackGroupRepoStub) GetByIDLite(_ context.Context, id int64) (*service.Group, error) {
	return r.GetByID(context.Background(), id)
}

func TestResolveEffectiveSchedulingGroupUsesFallbackGroup(t *testing.T) {
	fallbackID := int64(20)
	primaryID := int64(10)
	primary := &service.Group{
		ID:                         primaryID,
		Platform:                   service.PlatformAnthropic,
		Status:                     service.StatusActive,
		Hydrated:                   true,
		ClaudeCodeOnly:             true,
		FallbackGroupID:            &fallbackID,
		DisableLongSessionFailover: false,
	}
	fallback := &service.Group{
		ID:                         fallbackID,
		Platform:                   service.PlatformAnthropic,
		Status:                     service.StatusActive,
		Hydrated:                   true,
		DisableLongSessionFailover: true,
	}
	gw := service.NewGatewayService(
		nil,
		&fallbackGroupRepoStub{groups: map[int64]*service.Group{primaryID: primary, fallbackID: fallback}},
		nil, nil, nil, nil, nil, nil, &config.Config{}, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil,
	)
	h := &GatewayHandler{gatewayService: gw}
	apiKey := &service.APIKey{ID: 1, GroupID: &primaryID, Group: primary}

	// Non-Claude-Code client should resolve to fallback group with DisableLongSessionFailover=true.
	effGroup, effID := h.resolveEffectiveSchedulingGroup(context.Background(), apiKey)
	require.NotNil(t, effGroup)
	require.NotNil(t, effID)
	require.Equal(t, fallbackID, effGroup.ID)
	require.Equal(t, fallbackID, *effID)
	require.True(t, effGroup.DisableLongSessionFailover)
}
