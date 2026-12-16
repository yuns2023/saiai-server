//go:build unit

package middleware

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type opsAuthFilterObservation struct {
	reason           string
	apiKey           *service.APIKey
	subject          AuthSubject
	role             string
	aborted          bool
	observed         bool
	downstreamCalled bool
}

func opsAuthFilterTestKey(platform string) *service.APIKey {
	group := &service.Group{ID: 42, Name: "Test group", Platform: platform, Status: service.StatusActive, Hydrated: true, SubscriptionType: service.SubscriptionTypeStandard}
	user := &service.User{ID: 7, Role: service.RoleUser, Status: service.StatusActive, Concurrency: 3, Balance: 10}
	return &service.APIKey{ID: 100, Key: "test-key", UserID: user.ID, Status: service.StatusActive, User: user, GroupID: &group.ID, Group: group}
}

func serveOpsAuthFilterRequest(test *testing.T, apiKey *service.APIKey, repoError error, provideKey bool, query string) (*httptest.ResponseRecorder, opsAuthFilterObservation, int, int) {
	test.Helper()
	gin.SetMode(gin.TestMode)
	lookups := 0
	touches := 0
	repo := &stubApiKeyRepo{
		getByKey: func(requestContext context.Context, key string) (*service.APIKey, error) {
			lookups++
			require.Equal(test, "test-key", key)
			return apiKey, repoError
		},
		updateLastUsed: func(requestContext context.Context, keyID int64, usedAt time.Time) error {
			touches++
			return nil
		},
	}
	cfg := &config.Config{RunMode: config.RunModeStandard}
	apiKeyService := service.NewAPIKeyService(repo, nil, nil, nil, nil, nil, cfg)
	observation := opsAuthFilterObservation{}
	router := gin.New()
	router.Use(func(requestContext *gin.Context) {
		requestContext.Next()
		observation.reason = service.GetOpsLocalAuthRejectReason(requestContext)
		observation.apiKey, _ = GetAPIKeyFromContext(requestContext)
		observation.subject, _ = GetAuthSubjectFromContext(requestContext)
		observation.role, _ = GetUserRoleFromContext(requestContext)
		observation.aborted = requestContext.IsAborted()
		observation.observed = true
	})
	path := "/v1/messages"
	router.Use(apiKeyAuthWithSubscription(apiKeyService, nil, nil, cfg))
	router.GET(path, func(requestContext *gin.Context) {
		observation.downstreamCalled = true
		requestContext.Status(http.StatusNoContent)
	})
	request := httptest.NewRequest(http.MethodGet, path+query, nil)
	request.Header.Set("ops_local_auth_reject_reason", service.OpsLocalAuthUserInactive)
	if provideKey {
		request.Header.Set("x-api-key", "test-key")
	}
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	return recorder, observation, lookups, touches
}

func requireOpsAuthFilterEnvelope(test *testing.T, recorder *httptest.ResponseRecorder, status int, nativeCode string) {
	test.Helper()
	require.Equal(test, status, recorder.Code)
	require.NotContains(test, recorder.Body.String(), "gateway_auth_")
	require.NotContains(test, recorder.Body.String(), "ops_local_auth_reject_reason")
	var envelope ErrorResponse
	require.NoError(test, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	require.Equal(test, nativeCode, envelope.Code)
	require.NotEmpty(test, envelope.Message)
}

func TestAPIKeyAuthLogFilters_MarksOnlyKnownLocalRejections(test *testing.T) {
	for _, transport := range []struct {
		name     string
		platform string
	}{
		{name: "native", platform: service.PlatformAnthropic},
	} {
		test.Run(transport.name, func(test *testing.T) {
			for _, scenario := range []struct {
				name         string
				provideKey   bool
				repoError    error
				inactiveUser bool
				keyStatus    string
				reason       string
				nativeCode   string
			}{
				{name: "missing key", reason: service.OpsLocalAuthAPIKeyRequired, nativeCode: "API_KEY_REQUIRED"},
				{name: "invalid key", provideKey: true, repoError: service.ErrAPIKeyNotFound, reason: service.OpsLocalAuthInvalidAPIKey, nativeCode: "INVALID_API_KEY"},
				{name: "inactive key", provideKey: true, keyStatus: "inactive", reason: service.OpsLocalAuthAPIKeyDisabled, nativeCode: "API_KEY_DISABLED"},
				{name: "disabled key", provideKey: true, keyStatus: service.StatusAPIKeyDisabled, reason: service.OpsLocalAuthAPIKeyDisabled, nativeCode: "API_KEY_DISABLED"},
				{name: "disabled user", provideKey: true, inactiveUser: true, reason: service.OpsLocalAuthUserInactive, nativeCode: "USER_INACTIVE"},
			} {
				test.Run(scenario.name, func(test *testing.T) {
					apiKey := opsAuthFilterTestKey(transport.platform)
					if scenario.keyStatus != "" {
						apiKey.Status = scenario.keyStatus
					}
					if scenario.inactiveUser {
						apiKey.User.Status = service.StatusDisabled
					}
					recorder, observation, lookups, touches := serveOpsAuthFilterRequest(test, apiKey, scenario.repoError, scenario.provideKey, "")
					requireOpsAuthFilterEnvelope(test, recorder, http.StatusUnauthorized, scenario.nativeCode)
					require.True(test, observation.observed)
					require.True(test, observation.aborted)
					require.False(test, observation.downstreamCalled)
					require.Equal(test, scenario.reason, observation.reason)
					require.Zero(test, touches)
					if scenario.provideKey {
						require.Positive(test, lookups)
					} else {
						require.Zero(test, lookups)
					}
					if scenario.inactiveUser || scenario.keyStatus != "" {
						require.NotNil(test, observation.apiKey)
						require.Equal(test, apiKey.ID, observation.apiKey.ID)
						require.Equal(test, apiKey.GroupID, observation.apiKey.GroupID)
						require.NotNil(test, observation.apiKey.Group)
						require.Equal(test, apiKey.Group.ID, observation.apiKey.Group.ID)
						require.Equal(test, transport.platform, observation.apiKey.Group.Platform)
						require.Equal(test, AuthSubject{UserID: apiKey.User.ID, Concurrency: apiKey.User.Concurrency}, observation.subject)
						require.Equal(test, apiKey.User.Role, observation.role)
					} else {
						require.Nil(test, observation.apiKey)
						require.Zero(test, observation.subject.UserID)
					}
				})
			}
		})
	}
}

func TestAPIKeyAuthLogFilters_UnknownFailuresIgnoreSpoofedHeader(test *testing.T) {
	{
		for _, scenario := range []struct {
			name       string
			mutate     func(*service.APIKey)
			repoError  error
			query      string
			status     int
			nativeCode string
		}{
			{name: "repository failure", repoError: errors.New("mock database failure"), status: 500, nativeCode: "INTERNAL_ERROR"},
			{name: "disabled key with mismatched identity", mutate: func(apiKey *service.APIKey) { apiKey.Status = "inactive"; apiKey.User.ID = 999 }, status: 401, nativeCode: "API_KEY_DISABLED"},
			{name: "unknown key status", mutate: func(apiKey *service.APIKey) { apiKey.Status = "unknown" }, status: 401, nativeCode: "API_KEY_DISABLED"},
			{name: "unknown user status", mutate: func(apiKey *service.APIKey) { apiKey.User.Status = "unknown" }, status: 401, nativeCode: "USER_INACTIVE"},
			{name: "mismatched user identity", mutate: func(apiKey *service.APIKey) { apiKey.User.Status = service.StatusDisabled; apiKey.User.ID = 999 }, status: 401, nativeCode: "USER_INACTIVE"},
			{name: "inactive group", mutate: func(apiKey *service.APIKey) { apiKey.Group.Status = service.StatusDisabled }, status: 403, nativeCode: "GROUP_INACTIVE"},
			{name: "billing failure", mutate: func(apiKey *service.APIKey) { apiKey.User.Balance = 0 }, status: 403, nativeCode: "INSUFFICIENT_BALANCE"},
			{name: "deprecated query key", query: "?api_key=legacy", status: 400, nativeCode: "api_key_in_query_deprecated"},
		} {
			test.Run("native/"+scenario.name, func(test *testing.T) {
				apiKey := opsAuthFilterTestKey(service.PlatformAnthropic)
				if scenario.mutate != nil {
					scenario.mutate(apiKey)
				}
				recorder, observation, _, touches := serveOpsAuthFilterRequest(test, apiKey, scenario.repoError, true, scenario.query)
				requireOpsAuthFilterEnvelope(test, recorder, scenario.status, scenario.nativeCode)
				require.True(test, observation.observed)
				require.True(test, observation.aborted)
				require.False(test, observation.downstreamCalled)
				require.Empty(test, observation.reason)
				require.Zero(test, touches)
			})
		}
	}
}

func TestAPIKeyAuthLogFilters_MissingUserDoesNotMarkInvalidKey(test *testing.T) {
	{
		test.Run("native", func(test *testing.T) {
			apiKey := opsAuthFilterTestKey(service.PlatformAnthropic)
			apiKey.User = nil
			recorder, observation, _, touches := serveOpsAuthFilterRequest(test, apiKey, nil, true, "")
			require.Equal(test, http.StatusUnauthorized, recorder.Code)
			require.True(test, observation.observed)
			require.True(test, observation.aborted)
			require.False(test, observation.downstreamCalled)
			require.Empty(test, observation.reason)
			require.Zero(test, touches)
			requireOpsAuthFilterEnvelope(test, recorder, http.StatusUnauthorized, "INVALID_API_KEY")
		})
	}
}

func TestAPIKeyAuthLogFilters_SuccessDoesNotTrustInboundMarker(test *testing.T) {
	{
		test.Run("native", func(test *testing.T) {
			apiKey := opsAuthFilterTestKey(service.PlatformAnthropic)
			recorder, observation, _, touches := serveOpsAuthFilterRequest(test, apiKey, nil, true, "")
			require.Equal(test, http.StatusNoContent, recorder.Code)
			require.True(test, observation.observed)
			require.True(test, observation.downstreamCalled)
			require.False(test, observation.aborted)
			require.Empty(test, observation.reason)
			require.Equal(test, 1, touches)
		})
	}
}
