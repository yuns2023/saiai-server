//go:build unit

package middleware

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/require"
)

type smartAuthKeyRepo struct {
	service.APIKeyRepository
	key *service.APIKey
}

func (r smartAuthKeyRepo) GetByID(context.Context, int64) (*service.APIKey, error) { return r.key, nil }
func (r smartAuthKeyRepo) GetByKeyForAuth(ctx context.Context, key string) (*service.APIKey, error) {
	// The real repository always loads the account deny sets.
	k, err := r.getByKeyForAuthStub(ctx, key)
	if k != nil {
		k.AccountDenyLoaded = true
	}
	return k, err
}

func (r smartAuthKeyRepo) getByKeyForAuthStub(context.Context, string) (*service.APIKey, error) {
	return r.key, nil
}
func (r smartAuthKeyRepo) UpdateLastUsed(context.Context, int64, time.Time) error { return nil }

type smartAuthUserRepo struct {
	service.UserRepository
	user *service.User
}

func (r smartAuthUserRepo) GetByID(context.Context, int64) (*service.User, error) { return r.user, nil }

type smartAuthGroupRepo struct {
	service.GroupRepository
	groups map[int64]*service.Group
}

func (r smartAuthGroupRepo) GetByID(_ context.Context, id int64) (*service.Group, error) {
	return r.groups[id], nil
}

func (r smartAuthGroupRepo) GetByIDLite(ctx context.Context, id int64) (*service.Group, error) {
	return r.GetByID(ctx, id)
}

func TestSmartSwitchAuthUsesActualBillingContextAndPreservesWireBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, compressed := range []bool{false, true} {
		t.Run(map[bool]string{false: "json", true: "zstd"}[compressed], func(t *testing.T) {
			now := time.Now()
			limit := 1.0
			original := &service.Group{ID: 1, Platform: service.PlatformAnthropic, Status: service.StatusActive, Hydrated: true, SubscriptionType: service.SubscriptionTypeSubscription, DailyLimitUSD: &limit}
			paid := &service.Group{ID: 2, Platform: service.PlatformAnthropic, Status: service.StatusActive, Hydrated: true}
			user := &service.User{ID: 1, Status: service.StatusActive, Balance: 10}
			key := &service.APIKey{ID: 1, UserID: 1, Key: "TEST_ONLY", Status: service.StatusActive, User: user, Group: original, GroupID: &original.ID, SmartSwitch: &domain.KeySmartSwitchPolicy{Enabled: true, GroupIDs: []int64{1, 2}, PaygConfirmed: true}}
			sub := &service.UserSubscription{ID: 1, UserID: 1, GroupID: 1, Status: service.SubscriptionStatusActive, ExpiresAt: now.Add(time.Hour), DailyUsageUSD: 1, DailyWindowStart: &now, WeeklyWindowStart: &now, MonthlyWindowStart: &now, FiveHourWindowStart: &now}
			subs := &stubUserSubscriptionRepo{getActive: func(context.Context, int64, int64) (*service.UserSubscription, error) {
				copy := *sub
				return &copy, nil
			}}
			cfg := &config.Config{RunMode: config.RunModeStandard}
			cfg.Gateway.MaxBodySize = 1 << 20
			keys := service.NewAPIKeyService(smartAuthKeyRepo{key: key}, smartAuthUserRepo{user: user}, smartAuthGroupRepo{groups: map[int64]*service.Group{1: original, 2: paid}}, subs, nil, nil, cfg)
			subsvc := service.NewSubscriptionService(nil, subs, nil, nil, cfg)
			t.Cleanup(subsvc.Stop)
			wire := []byte(`{"model":"claude-sonnet","messages":[]}`)
			if compressed {
				encoder, err := zstd.NewWriter(nil)
				require.NoError(t, err)
				wire = encoder.EncodeAll(wire, nil)
				encoder.Close()
			}
			router := gin.New()
			router.POST("/v1/messages", apiKeyAuthWithSubscription(keys, subsvc, nil, cfg), func(c *gin.Context) {
				effective, ok := GetAPIKeyFromContext(c)
				require.True(t, ok)
				require.Equal(t, int64(2), *effective.GroupID)
				_, hasSubscription := GetSubscriptionFromContext(c)
				require.False(t, hasSubscription)
				require.Equal(t, int64(2), c.Request.Context().Value(ctxkey.Group).(*service.Group).ID)
				actual, err := io.ReadAll(c.Request.Body)
				require.NoError(t, err)
				require.Equal(t, wire, actual)
				c.Status(http.StatusOK)
			})
			request := httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(wire))
			request.Header.Set("x-api-key", "TEST_ONLY")
			if compressed {
				request.Header.Set("Content-Encoding", "zstd")
			}
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			require.Equal(t, int64(1), *key.GroupID)
		})
	}
}

func TestSmartSwitchRejectsUnsafeBodyBeforeSelection(t *testing.T) {
	for _, body := range []string{`{`, `{}`, `{"model":"gpt","previous_response_id":"resp_example"}`, `{"model":"gpt","background":true}`} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewBufferString(body))
		_, ok := applySmartSwitch(c, &service.APIKey{}, nil, nil, &config.Config{})
		require.False(t, ok)
		require.True(t, c.IsAborted())
	}
}

func TestSmartSwitchDecodedBodyLimitMatchesRequestBodyLimit(t *testing.T) {
	encoder, err := zstd.NewWriter(nil)
	require.NoError(t, err)
	// Decodes past gateway.max_body_size but stays within server.max_request_body_size.
	wire := encoder.EncodeAll([]byte(`{"pad":"`+strings.Repeat("x", 4096)+`"}`), nil)
	encoder.Close()
	for _, tc := range []struct {
		serverLimit int64
		want        string
	}{{1 << 20, "model is required"}, {2048, "oversized compressed body"}} {
		cfg := &config.Config{}
		cfg.Gateway.MaxBodySize = 1024
		cfg.Server.MaxRequestBodySize = tc.serverLimit
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(wire))
		c.Request.Header.Set("Content-Encoding", "zstd")
		_, ok := applySmartSwitch(c, &service.APIKey{}, nil, nil, cfg)
		require.False(t, ok)
		require.Contains(t, recorder.Body.String(), tc.want)
	}
}

func TestSmartSwitchExhaustedUsesBusinessCodes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		reasons []string
		status  int
		code    string
	}{
		{[]string{"subscription_limit_or_expiry", "insufficient_balance"}, http.StatusForbidden, "INSUFFICIENT_BALANCE"},
		{[]string{"subscription_limit_or_expiry", "payg_budget_exhausted"}, http.StatusTooManyRequests, "USAGE_LIMIT_EXCEEDED"},
		{[]string{"subscription_unavailable", "payg_budget_exhausted"}, http.StatusForbidden, "USAGE_LIMIT_EXCEEDED"},
		{[]string{"group_unavailable", "insufficient_balance"}, http.StatusServiceUnavailable, "SMART_SWITCH_UNAVAILABLE"},
	} {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		abortSmartSwitchExhausted(c, &service.SmartSwitchExhaustedError{Reasons: tc.reasons})
		require.True(t, c.IsAborted())
		require.Equal(t, tc.status, recorder.Code, tc.reasons)
		require.Contains(t, recorder.Body.String(), `"code":"`+tc.code+`"`)
		require.Contains(t, recorder.Body.String(), strings.Join(tc.reasons, ", "))
		if tc.status == http.StatusServiceUnavailable {
			require.Empty(t, recorder.Header().Get("x-should-retry"), tc.reasons)
		} else {
			require.Equal(t, "false", recorder.Header().Get("x-should-retry"), tc.reasons)
		}
	}
	// Limit details are kept whichever branch wins (here insufficient balance).
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	abortSmartSwitchExhausted(c, &service.SmartSwitchExhaustedError{Reasons: []string{"subscription_limit_or_expiry", "insufficient_balance"}, LimitDetails: []string{"weekly usage limit exceeded"}})
	require.Equal(t, http.StatusForbidden, recorder.Code)
	require.Contains(t, recorder.Body.String(), "(subscription_limit_or_expiry, insufficient_balance): weekly usage limit exceeded")

	recorder = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(recorder)
	abortSmartSwitchExhausted(c, &service.SmartSwitchExhaustedError{Reasons: []string{"subscription_unavailable", "payg_budget_exhausted", "subscription_unavailable"}})
	var body ErrorResponse
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
	require.Equal(t, smartSwitchLimitedMessage+" (subscription_unavailable, payg_budget_exhausted)", body.Message)
}

// Production case: subscription window spent and no balance for the PAYG group.
func TestSmartSwitchAuthReportsInsufficientBalance(t *testing.T) {
	gin.SetMode(gin.TestMode)
	now := time.Now()
	limit := 1.0
	original := &service.Group{ID: 1, Platform: service.PlatformAnthropic, Status: service.StatusActive, Hydrated: true, SubscriptionType: service.SubscriptionTypeSubscription, WeeklyLimitUSD: &limit}
	paid := &service.Group{ID: 2, Platform: service.PlatformAnthropic, Status: service.StatusActive, Hydrated: true}
	user := &service.User{ID: 1, Status: service.StatusActive, Balance: 0}
	key := &service.APIKey{ID: 1, UserID: 1, Key: "TEST_ONLY", Status: service.StatusActive, User: user, Group: paid, GroupID: &paid.ID, SmartSwitch: &domain.KeySmartSwitchPolicy{Enabled: true, GroupIDs: []int64{2, 1}, PaygConfirmed: true}}
	sub := &service.UserSubscription{ID: 1, UserID: 1, GroupID: 1, Status: service.SubscriptionStatusActive, ExpiresAt: now.Add(time.Hour), WeeklyUsageUSD: 1, DailyWindowStart: &now, WeeklyWindowStart: &now, MonthlyWindowStart: &now, FiveHourWindowStart: &now}
	subs := &stubUserSubscriptionRepo{getActive: func(context.Context, int64, int64) (*service.UserSubscription, error) {
		copy := *sub
		return &copy, nil
	}}
	cfg := &config.Config{RunMode: config.RunModeStandard}
	cfg.Gateway.MaxBodySize = 1 << 20
	keys := service.NewAPIKeyService(smartAuthKeyRepo{key: key}, smartAuthUserRepo{user: user}, smartAuthGroupRepo{groups: map[int64]*service.Group{1: original, 2: paid}}, subs, nil, nil, cfg)
	subsvc := service.NewSubscriptionService(nil, subs, nil, nil, cfg)
	t.Cleanup(subsvc.Stop)
	router := gin.New()
	router.POST("/v1/messages", apiKeyAuthWithSubscription(keys, subsvc, nil, cfg), func(c *gin.Context) {
		t.Error("request without balance or subscription quota reached the handler")
	})
	request := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"claude-sonnet","messages":[]}`))
	request.Header.Set("x-api-key", "TEST_ONLY")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	require.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
	require.Contains(t, response.Body.String(), `"code":"INSUFFICIENT_BALANCE"`)
	require.Contains(t, response.Body.String(), "insufficient_balance, subscription_limit_or_expiry")
}

// Production case (#227384): the only policy group is a subscription whose
// weekly window is spent; the message names the limit, group and reset time.
func TestSmartSwitchAuthReportsSubscriptionLimitReset(t *testing.T) {
	gin.SetMode(gin.TestMode)
	now := time.Now()
	weekStart := now.Add(-48 * time.Hour)
	limit := 1.0
	original := &service.Group{ID: 1, Name: "CC3000", Platform: service.PlatformAnthropic, Status: service.StatusActive, Hydrated: true, SubscriptionType: service.SubscriptionTypeSubscription, WeeklyLimitUSD: &limit}
	paid := &service.Group{ID: 2, Platform: service.PlatformAnthropic, Status: service.StatusActive, Hydrated: true}
	user := &service.User{ID: 1, Status: service.StatusActive, Balance: 0}
	key := &service.APIKey{ID: 1, UserID: 1, Key: "TEST_ONLY", Status: service.StatusActive, User: user, Group: paid, GroupID: &paid.ID, SmartSwitch: &domain.KeySmartSwitchPolicy{Enabled: true, GroupIDs: []int64{1}, PaygConfirmed: true}}
	sub := &service.UserSubscription{ID: 1, UserID: 1, GroupID: 1, Status: service.SubscriptionStatusActive, ExpiresAt: now.Add(240 * time.Hour), WeeklyUsageUSD: 1.2, DailyWindowStart: &now, WeeklyWindowStart: &weekStart, MonthlyWindowStart: &weekStart, FiveHourWindowStart: &now}
	subs := &stubUserSubscriptionRepo{getActive: func(context.Context, int64, int64) (*service.UserSubscription, error) {
		copy := *sub
		return &copy, nil
	}}
	cfg := &config.Config{RunMode: config.RunModeStandard}
	cfg.Gateway.MaxBodySize = 1 << 20
	keys := service.NewAPIKeyService(smartAuthKeyRepo{key: key}, smartAuthUserRepo{user: user}, smartAuthGroupRepo{groups: map[int64]*service.Group{1: original, 2: paid}}, subs, nil, nil, cfg)
	subsvc := service.NewSubscriptionService(nil, subs, nil, nil, cfg)
	t.Cleanup(subsvc.Stop)
	router := gin.New()
	router.POST("/v1/messages", apiKeyAuthWithSubscription(keys, subsvc, nil, cfg), func(c *gin.Context) {
		t.Error("request over the weekly limit reached the handler")
	})
	request := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"claude-sonnet","messages":[]}`))
	request.Header.Set("x-api-key", "TEST_ONLY")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	require.Equal(t, http.StatusTooManyRequests, response.Code, response.Body.String())
	// Claude Code and the OpenAI SDKs stop retrying a limit that will not recover soon.
	require.Equal(t, "false", response.Header().Get("x-should-retry"))
	var body ErrorResponse
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &body))
	require.Equal(t, "USAGE_LIMIT_EXCEEDED", body.Code)
	reset := weekStart.Add(7 * 24 * time.Hour).Add(time.Minute - time.Nanosecond).Truncate(time.Minute).In(timezone.Location()).Format("2006-01-02 15:04 -07:00")
	require.Equal(t, smartSwitchLimitedMessage+` (subscription_limit_or_expiry): weekly usage limit exceeded (subscription group "CC3000"), resets at `+reset, body.Message)
}
