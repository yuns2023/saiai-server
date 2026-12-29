//go:build unit

package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/testutil"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type stubHandlerSessionLimitCache struct {
	testutil.StubSessionLimitCache
	retries     map[int64]time.Duration
	removeCalls []string
}

func (s *stubHandlerSessionLimitCache) RemoveSession(_ context.Context, _ int64, sessionUUID string) error {
	s.removeCalls = append(s.removeCalls, sessionUUID)
	return nil
}

func (s *stubHandlerSessionLimitCache) GetOldestSessionRetryAfterBatch(_ context.Context, ids []int64, _ map[int64]time.Duration, _ map[int64]int) (map[int64]time.Duration, error) {
	out := make(map[int64]time.Duration, len(ids))
	for _, id := range ids {
		if d, ok := s.retries[id]; ok {
			out[id] = d
		}
	}
	return out, nil
}

func TestWriteOpenAISelectionError_SessionLimitReached(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &OpenAIGatewayHandler{}

	t.Run("pure session limit", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

		h.writeOpenAISelectionError(c, &service.OpenAISessionLimitError{
			RetryAfter: 12500 * time.Millisecond,
		}, false)

		require.Equal(t, http.StatusServiceUnavailable, rec.Code)
		require.Equal(t, "13", rec.Header().Get("Retry-After"))
		var body struct {
			Error struct {
				Type    string `json:"type"`
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		require.Equal(t, "gateway_error", body.Error.Type)
		require.Equal(t, "session_limit_reached", body.Error.Code)
		require.Contains(t, body.Error.Message, "active session limit")
	})

	t.Run("mixed quota guard and session limit", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

		h.writeOpenAISelectionError(c, &service.OpenAISessionLimitError{
			RetryAfter:      30 * time.Second,
			MixedQuotaGuard: true,
		}, false)

		require.Equal(t, http.StatusServiceUnavailable, rec.Code)
		require.Equal(t, "30", rec.Header().Get("Retry-After"))
		var body struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		require.Equal(t, "session_limit_reached", body.Error.Code)
		require.Contains(t, body.Error.Message, "5-hour quota guard")
	})
}

func TestAccountDTO_MapsSessionLimitForOpenAIOAuth(t *testing.T) {
	openAIOAuth := &service.Account{
		ID:       1,
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeOAuth,
		Extra:    map[string]any{"max_sessions": 10},
	}
	mapped := dto.AccountFromService(openAIOAuth)
	require.NotNil(t, mapped)
	require.NotNil(t, mapped.MaxSessions)
	require.Equal(t, 10, *mapped.MaxSessions)
	require.NotNil(t, mapped.SessionIdleTimeoutMin)
	require.Equal(t, 15, *mapped.SessionIdleTimeoutMin)

	openAIAPIKey := &service.Account{
		ID:       2,
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeAPIKey,
		Extra:    map[string]any{"max_sessions": 10},
	}
	mappedKey := dto.AccountFromService(openAIAPIKey)
	require.NotNil(t, mappedKey)
	require.Nil(t, mappedKey.MaxSessions)
	require.Nil(t, mappedKey.SessionIdleTimeoutMin)
}

func TestMergeOpenAISessionLimitSelectionError(t *testing.T) {
	gw := &service.OpenAIGatewayService{}
	gw.SetSessionLimitCache(&stubHandlerSessionLimitCache{
		retries: map[int64]time.Duration{1: 20 * time.Second},
	})
	h := &OpenAIGatewayHandler{gatewayService: gw}
	prevAccs := []*service.Account{{
		ID:       1,
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeOAuth,
		Extra:    map[string]any{"max_sessions": 5},
	}}

	// SessionLimit + QuotaGuard -> MixedQuotaGuard=true with earliest positive RetryAfter.
	merged := h.mergeOpenAISessionLimitSelectionError(
		context.Background(),
		&service.OpenAINewSessionQuotaGuardError{RetryAfter: 50 * time.Second},
		prevAccs,
	)
	var limitErr *service.OpenAISessionLimitError
	require.ErrorAs(t, merged, &limitErr)
	require.True(t, limitErr.MixedQuotaGuard)
	require.Equal(t, 20*time.Second, limitErr.RetryAfter)

	// SessionLimit + SessionLimit -> takes smaller RetryAfter.
	merged = h.mergeOpenAISessionLimitSelectionError(
		context.Background(),
		&service.OpenAISessionLimitError{RetryAfter: 10 * time.Second},
		prevAccs,
	)
	require.ErrorAs(t, merged, &limitErr)
	require.False(t, limitErr.MixedQuotaGuard)
	require.Equal(t, 10*time.Second, limitErr.RetryAfter)

	// SessionLimit + ErrNoAvailableAccounts -> returns SessionLimitError with previous RetryAfter.
	merged = h.mergeOpenAISessionLimitSelectionError(
		context.Background(),
		service.ErrNoAvailableAccounts,
		prevAccs,
	)
	require.ErrorAs(t, merged, &limitErr)
	require.False(t, limitErr.MixedQuotaGuard)
	require.Equal(t, 20*time.Second, limitErr.RetryAfter)
}

func TestReleaseRejectedSelection_RollsBackOnlyNewlyRegisteredSession(t *testing.T) {
	cache := &stubHandlerSessionLimitCache{}
	gw := &service.OpenAIGatewayService{}
	gw.SetSessionLimitCache(cache)
	h := &OpenAIGatewayHandler{gatewayService: gw}
	acc := &service.Account{
		ID:       7,
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeOAuth,
		Extra:    map[string]any{"max_sessions": 3},
	}

	released := 0
	h.releaseRejectedSelection(context.Background(), &service.AccountSelectionResult{
		Account:                     acc,
		ReleaseFunc:                 func() { released++ },
		SessionLimitSessionHash:     "existing-sess",
		SessionLimitNewlyRegistered: false,
	})
	require.Equal(t, 1, released)
	require.Empty(t, cache.removeCalls, "existing session must not be removed")

	h.releaseRejectedSelection(context.Background(), &service.AccountSelectionResult{
		Account:                     acc,
		ReleaseFunc:                 func() { released++ },
		SessionLimitSessionHash:     "new-sess",
		SessionLimitNewlyRegistered: true,
	})
	require.Equal(t, 2, released)
	require.Equal(t, []string{"new-sess"}, cache.removeCalls)
}
