//go:build unit

package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

const availabilityTestDeviceID = "TEST_ONLY_DEVICE_0001"

func availabilityTestDeviceHash() string {
	sum := sha256.Sum256([]byte(availabilityTestDeviceID))
	return hex.EncodeToString(sum[:])
}

// entrypointBody plus an inbound metadata.user_id carrying a device id.
func availabilityBodyWithDevice() string {
	body := entrypointBody("cli")
	meta := `"metadata":{"user_id":"{\"device_id\":\"  ` + availabilityTestDeviceID + `  \",\"account_uuid\":\"\",\"session_id\":\"9f3c1c55-0000-4000-8000-000000000001\"}"},`
	return strings.Replace(body, `{"model":`, `{`+meta+`"model":`, 1)
}

// The served request's usage row carries the inbound device hash (copied
// before the enqueue); a request without a device id stores NULL.
func TestMessagesUsageCarriesDeviceHash(t *testing.T) {
	groups := map[int64]*service.Group{entrypointGroupA: anthropicGroup(entrypointGroupA, service.ClaudeEntrypointPolicyOff)}
	h := newEntrypointHarness(t, groups, entrypointGroupA)
	rec := h.serve(t, h.key(entrypointGroupA), entrypointT3CodeUA, availabilityBodyWithDevice(), nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = h.serve(t, h.key(entrypointGroupA), entrypointT3CodeUA, entrypointBody("cli"), nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	rows := h.usageRows()
	require.Len(t, rows, 2)
	require.NotNil(t, rows[0].DeviceHash)
	require.Equal(t, availabilityTestDeviceHash(), *rows[0].DeviceHash)
	require.Nil(t, rows[1].DeviceHash)
}

// A gateway rejection logged by Ops carries the same hash.
func TestMessagesOpsErrorCarriesDeviceHash(t *testing.T) {
	groups := map[int64]*service.Group{entrypointGroupA: anthropicGroup(entrypointGroupA, service.ClaudeEntrypointPolicyOff)}
	h := newEntrypointHarness(t, groups, entrypointGroupA)
	resetAt := time.Now().Add(time.Hour)
	h.lab.accounts[0].RateLimitResetAt = &resetAt

	prepareOpsLogFilterTestQueue(t)
	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	r := gin.New()
	apiKey := h.key(entrypointGroupA)
	r.POST("/v1/messages", OpsErrorLoggerMiddleware(ops), func(c *gin.Context) {
		c.Set(string(middleware2.ContextKeyAPIKey), apiKey)
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: h.user.ID, Concurrency: h.user.Concurrency})
		h.handler.Messages(c)
	})
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(availabilityBodyWithDevice()))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", entrypointT3CodeUA)
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusTooManyRequests, w.Code, w.Body.String())
	entry := (<-opsErrorLogQueue).entry
	require.NotNil(t, entry.DeviceHash)
	require.Equal(t, availabilityTestDeviceHash(), *entry.DeviceHash)
	// The whole tier rate limited: a capacity rejection (429, not
	// business-limited, not an internal phase).
	require.False(t, entry.IsBusinessLimited)
	require.Equal(t, "routing", entry.ErrorPhase)
}

// serveOpsMarked runs one gin handler through the Ops logger and returns
// the logged row.
func serveOpsMarked(t *testing.T, handle func(*gin.Context)) *service.OpsInsertErrorLogInput {
	t.Helper()
	gin.SetMode(gin.TestMode)
	prepareOpsLogFilterTestQueue(t)
	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	r := gin.New()
	r.POST("/v1/messages", OpsErrorLoggerMiddleware(ops), handle)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader("{}")))
	require.EqualValues(t, 1, OpsErrorLogEnqueuedTotal())
	return (<-opsErrorLogQueue).entry
}

// The 429 "concurrency limit" text has three sources: a full user / Key
// slot (business), a full account slot (capacity) and a failed slot store
// (failure).
func TestConcurrencyErrorClassification(t *testing.T) {
	h := &GatewayHandler{}
	for _, tc := range []struct {
		name     string
		err      error
		slot     string
		business bool
		phase    string
	}{
		{"user slot full", &ConcurrencyError{SlotType: "user", IsTimeout: true}, "user", true, "request"},
		{"api key slot full", &ConcurrencyError{SlotType: slotTypeAPIKey}, "user", true, "request"},
		{"account slot full", &ConcurrencyError{SlotType: "account", IsTimeout: true}, "account", false, "routing"},
		{"slot store failure (user)", &slotStoreError{err: errors.New("redis: connection refused")}, "user", false, "internal"},
		{"slot store failure (account)", &slotStoreError{err: errors.New("redis: i/o timeout")}, "account", false, "internal"},
		// Not a store failure: a ping write to a gone client is never a
		// dependency failure (stays an unmarked 429).
		{"ping write failure", errors.New("write: broken pipe"), "user", false, "request"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entry := serveOpsMarked(t, func(c *gin.Context) { h.handleConcurrencyError(c, tc.err, tc.slot, false) })
			require.Equal(t, http.StatusTooManyRequests, entry.StatusCode)
			require.Equal(t, tc.business, entry.IsBusinessLimited)
			require.Equal(t, tc.phase, entry.ErrorPhase)
			if tc.phase == "internal" {
				require.Equal(t, "platform", entry.ErrorOwner)
				require.Equal(t, "P1", entry.Severity)
				require.Equal(t, service.OpsErrorSourceGatewayDependency, entry.ErrorSource)
			} else {
				require.NotEqual(t, service.OpsErrorSourceGatewayDependency, entry.ErrorSource)
			}
		})
	}
}

// The dependency marker survives any body shape: a marked billing 403 with
// an unparseable body is still marked; an unmarked 429 with an empty or
// non-JSON body is never marked (the public availability counts it as a
// capacity rejection).
func TestDependencyMarkerIndependentOfBody(t *testing.T) {
	entry := serveOpsMarked(t, func(c *gin.Context) {
		service.MarkOpsDependencyFailure(c)
		c.Data(http.StatusForbidden, "text/plain", []byte("<html>billing down"))
	})
	require.Equal(t, http.StatusForbidden, entry.StatusCode)
	require.Equal(t, service.OpsErrorSourceGatewayDependency, entry.ErrorSource)
	require.False(t, entry.IsBusinessLimited)
	for _, body := range []string{"", "not json", `{"error":`} {
		entry = serveOpsMarked(t, func(c *gin.Context) {
			c.Data(http.StatusTooManyRequests, "text/plain", []byte(body))
		})
		require.Equal(t, http.StatusTooManyRequests, entry.StatusCode, body)
		require.NotEqual(t, service.OpsErrorSourceGatewayDependency, entry.ErrorSource, body)
	}
}

func TestBillingDependencyFailureMarked(t *testing.T) {
	h := &GatewayHandler{}
	for _, tc := range []struct {
		name   string
		err    error
		status int
		phase  string
	}{
		{"raw database error", errors.New("pq: canceling statement due to statement timeout"), http.StatusForbidden, "internal"},
		{"insufficient balance", service.ErrInsufficientBalance, http.StatusForbidden, "request"},
		{"client canceled the billing read", fmt.Errorf("read balance: %w", context.Canceled), http.StatusForbidden, "request"},
		{"billing service unavailable", service.ErrBillingServiceUnavailable, http.StatusServiceUnavailable, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entry := serveOpsMarked(t, func(c *gin.Context) {
				status, code, message := billingErrorResponse(c, tc.err)
				h.handleStreamingAwareError(c, status, code, message, false)
			})
			require.Equal(t, tc.status, entry.StatusCode)
			if tc.phase != "" {
				require.Equal(t, tc.phase, entry.ErrorPhase)
			}
			if tc.phase == "internal" {
				require.Equal(t, "platform", entry.ErrorOwner)
				require.Equal(t, "billing_error", entry.ErrorType)
				require.Equal(t, service.OpsErrorSourceGatewayDependency, entry.ErrorSource)
				require.False(t, entry.IsBusinessLimited)
			} else {
				require.NotEqual(t, service.OpsErrorSourceGatewayDependency, entry.ErrorSource)
			}
		})
	}
	require.True(t, isBillingDependencyFailure(errors.New("raw")))
	require.False(t, isBillingDependencyFailure(service.ErrInsufficientBalance))
	require.False(t, isBillingDependencyFailure(service.ErrSubscriptionNotFound))
	require.False(t, isBillingDependencyFailure(nil))
}

// Confirmed market product refusals are business-limited; unconfirmed
// reasons (a switch or a price that could not be read) stay failures.
func TestMarketAskReasonClassification(t *testing.T) {
	h := &GatewayHandler{}
	for reason, business := range map[string]bool{
		"market_disabled":       true,
		"free_pricing_disabled": true,
		"not_priced":            true,
		"key_inactive":          true,
		"key_moved":             true,
		"market_state_unknown":  false,
		"price_unavailable":     false,
		"something_else":        false,
	} {
		t.Run(reason, func(t *testing.T) {
			entry := serveOpsMarked(t, func(c *gin.Context) { h.writeMarketAskReason(c, reason, false) })
			require.Equal(t, http.StatusServiceUnavailable, entry.StatusCode)
			require.Equal(t, business, entry.IsBusinessLimited)
		})
	}
}

// The user's own wait queue and the user's device limit are business
// limits; a device validation failure is not.
func TestUserLimitMarkersAreBusiness(t *testing.T) {
	entry := serveOpsMarked(t, func(c *gin.Context) {
		service.MarkOpsUserLimit(c)
		(&GatewayHandler{}).errorResponse(c, http.StatusTooManyRequests, "rate_limit_error", "Too many pending requests, please retry later")
	})
	require.True(t, entry.IsBusinessLimited)
	// Without the marker the same text is a capacity rejection (an account
	// wait queue).
	entry = serveOpsMarked(t, func(c *gin.Context) {
		(&GatewayHandler{}).errorResponse(c, http.StatusTooManyRequests, "rate_limit_error", "Too many pending requests, please retry later")
	})
	require.False(t, entry.IsBusinessLimited)
	require.NotEqual(t, "internal", entry.ErrorPhase)
	require.Nil(t, entry.DeviceHash, "no parsed body, no device")
}

type failingSlotCache struct{ helperConcurrencyCacheStub }

func (f *failingSlotCache) AcquireAccountSlot(context.Context, int64, int, string) (bool, error) {
	return false, errors.New("redis: connection refused")
}

// A failing slot store reaches handleConcurrencyError as a slotStoreError
// (the reason is carried from the acquire call) and is marked.
func TestSlotStoreFailureCarriesReason(t *testing.T) {
	helper := NewConcurrencyHelper(service.NewConcurrencyService(&failingSlotCache{}), SSEPingFormatNone, time.Second)
	entry := serveOpsMarked(t, func(c *gin.Context) {
		streamStarted := false
		_, err := helper.AcquireAccountSlotWithWait(c, 1, 1, false, &streamStarted)
		var storeErr *slotStoreError
		require.ErrorAs(t, err, &storeErr)
		(&GatewayHandler{}).handleConcurrencyError(c, err, "account", false)
	})
	require.Equal(t, http.StatusTooManyRequests, entry.StatusCode)
	require.Equal(t, service.OpsErrorSourceGatewayDependency, entry.ErrorSource)
}

// A slot acquire that failed only because the client hung up (the slot
// store call returned "context canceled") is a client disconnect: never a
// P1, a capacity rejection or a dependency failure, on either gateway
// handler.
func TestConcurrencyErrorAfterClientCancel(t *testing.T) {
	gin.SetMode(gin.TestMode)
	claude := &GatewayHandler{}
	openai := &OpenAIGatewayHandler{}
	for _, tc := range []struct {
		name string
		err  error
		slot string
	}{
		{"user slot read canceled", context.Canceled, "user"},
		{"store call canceled", &slotStoreError{err: context.Canceled}, "user"},
		{"account slot read canceled", fmt.Errorf("acquire: %w", context.Canceled), "account"},
	} {
		for _, handler := range []struct {
			name   string
			handle func(*gin.Context, error, string)
		}{
			{"claude", func(c *gin.Context, err error, slot string) { claude.handleConcurrencyError(c, err, slot, false) }},
			{"openai", func(c *gin.Context, err error, slot string) { openai.handleConcurrencyError(c, err, slot, false) }},
		} {
			t.Run(handler.name+"/"+tc.name, func(t *testing.T) {
				prepareOpsLogFilterTestQueue(t)
				// Logged only with ignore_context_canceled off.
				repo := &opsLogFilterSettingsStub{values: map[string]string{
					service.SettingKeyOpsAdvancedSettings: `{"ignore_context_canceled":false}`,
				}}
				ops := service.NewOpsService(nil, repo, nil, nil, nil, nil, nil, nil, nil, nil, nil)
				r := gin.New()
				r.POST("/v1/messages", OpsErrorLoggerMiddleware(ops), func(c *gin.Context) {
					handler.handle(c, tc.err, tc.slot)
				})
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader("{}")).WithContext(ctx))
				require.EqualValues(t, 1, OpsErrorLogEnqueuedTotal())
				entry := (<-opsErrorLogQueue).entry
				require.Equal(t, http.StatusTooManyRequests, entry.StatusCode)
				require.True(t, entry.IsBusinessLimited)
				require.Equal(t, "request", entry.ErrorPhase)
				require.Equal(t, "P3", entry.Severity)
				require.NotEqual(t, service.OpsErrorSourceGatewayDependency, entry.ErrorSource)
			})
		}
	}
}

// Not client cancels although the client is gone by classification time:
// a slot store failure, a ping write error and a deadline keep the
// classification they had before (with the cancel filter on, the row stays).
func TestConcurrencyErrorClientGoneButOtherCause(t *testing.T) {
	gin.SetMode(gin.TestMode)
	claude := &GatewayHandler{}
	for _, tc := range []struct {
		name  string
		err   error
		slot  string
		phase string
	}{
		{"store refused", &slotStoreError{err: errors.New("redis: connection refused")}, "account", "routing"},
		{"ping write to gone client", errors.New("write: broken pipe"), "user", "request"},
		{"deadline", context.DeadlineExceeded, "user", "request"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prepareOpsLogFilterTestQueue(t)
			repo := &opsLogFilterSettingsStub{values: map[string]string{
				service.SettingKeyOpsAdvancedSettings: `{"ignore_context_canceled":true}`,
			}}
			ops := service.NewOpsService(nil, repo, nil, nil, nil, nil, nil, nil, nil, nil, nil)
			r := gin.New()
			r.POST("/v1/messages", OpsErrorLoggerMiddleware(ops), func(c *gin.Context) {
				claude.handleConcurrencyError(c, tc.err, tc.slot, false)
			})
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader("{}")).WithContext(ctx))
			require.EqualValues(t, 1, OpsErrorLogEnqueuedTotal())
			entry := (<-opsErrorLogQueue).entry
			require.False(t, entry.IsBusinessLimited)
			require.Equal(t, tc.phase, entry.ErrorPhase)
		})
	}
}

// A real upstream failure recorded before failover keeps the row even when
// the next account's slot acquire is then canceled by the client.
func TestConcurrencyClientCancelAfterUpstreamFailureKept(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &OpenAIGatewayHandler{}
	for _, message := range []string{"upstream overloaded", "proxy: context canceled"} {
		for _, ignore := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/ignore=%v", message, ignore), func(t *testing.T) {
				prepareOpsLogFilterTestQueue(t)
				repo := &opsLogFilterSettingsStub{values: map[string]string{
					service.SettingKeyOpsAdvancedSettings: fmt.Sprintf(`{"ignore_context_canceled":%v}`, ignore),
				}}
				ops := service.NewOpsService(nil, repo, nil, nil, nil, nil, nil, nil, nil, nil, nil)
				r := gin.New()
				r.POST("/v1/responses", OpsErrorLoggerMiddleware(ops), func(c *gin.Context) {
					c.Set(service.OpsUpstreamErrorsKey, []*service.OpsUpstreamErrorEvent{{Platform: "openai", AccountID: 7, UpstreamStatusCode: 503, Kind: "failover", Message: message}})
					h.handleConcurrencyError(c, context.Canceled, "account", false)
				})
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader("{}")).WithContext(ctx))
				require.EqualValues(t, 1, OpsErrorLogEnqueuedTotal())
				entry := (<-opsErrorLogQueue).entry
				require.False(t, entry.IsBusinessLimited)
			})
		}
	}
}

// With the request still live, a non-limit acquire error keeps its old
// classification: the marker needs the client to be gone.
func TestConcurrencyErrorLiveRequestNotClientCanceled(t *testing.T) {
	h := &OpenAIGatewayHandler{}
	entry := serveOpsMarked(t, func(c *gin.Context) { h.handleConcurrencyError(c, context.Canceled, "user", false) })
	require.False(t, entry.IsBusinessLimited)
}

// ignore_context_canceled on drops the row.
func TestConcurrencyErrorAfterClientCancelSkipped(t *testing.T) {
	gin.SetMode(gin.TestMode)
	prepareOpsLogFilterTestQueue(t)
	repo := &opsLogFilterSettingsStub{values: map[string]string{
		service.SettingKeyOpsAdvancedSettings: `{"ignore_context_canceled":true}`,
	}}
	ops := service.NewOpsService(nil, repo, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h := &OpenAIGatewayHandler{}
	r := gin.New()
	r.POST("/v1/responses", OpsErrorLoggerMiddleware(ops), func(c *gin.Context) {
		h.handleConcurrencyError(c, context.Canceled, "user", false)
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader("{}")).WithContext(ctx))
	require.EqualValues(t, 0, OpsErrorLogEnqueuedTotal())
}
