//go:build unit

package handler

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// Only the user's own limit (a full user or API key slot) carries
// Retry-After; a full account slot, a slot store failure and a ping write
// error keep the bare 429, and nothing is added once a stream has started.
func TestConcurrencyErrorRetryAfter(t *testing.T) {
	gin.SetMode(gin.TestMode)
	// The measured, chosen value (see concurrencyLimitRetryAfterSeconds).
	const want = "30"
	cases := []struct {
		name string
		err  error
		slot string
		want string
	}{
		{"user slot full", &ConcurrencyError{SlotType: "user", IsTimeout: true}, "user", want},
		{"api key slot full", &ConcurrencyError{SlotType: slotTypeAPIKey, IsTimeout: true}, "user", want},
		{"account slot full", &ConcurrencyError{SlotType: "account", IsTimeout: true}, "account", ""},
		{"slot store failure", &slotStoreError{err: errors.New("redis: connection refused")}, "user", ""},
		{"ping write failure", errors.New("write: broken pipe"), "user", ""},
	}
	handlers := map[string]func(c *gin.Context, err error, slot string, streamStarted bool){
		"claude": (&GatewayHandler{}).handleConcurrencyError,
		"openai": (&OpenAIGatewayHandler{}).handleConcurrencyError,
	}
	for name, handle := range handlers {
		for _, tc := range cases {
			t.Run(name+"/"+tc.name, func(t *testing.T) {
				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
				handle(c, tc.err, tc.slot, false)
				require.Equal(t, http.StatusTooManyRequests, w.Code)
				require.Equal(t, tc.want, w.Header().Get("Retry-After"))
				require.Empty(t, w.Header().Get("x-should-retry"))
			})
			t.Run(name+"/"+tc.name+"/stream started", func(t *testing.T) {
				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
				c.Header("Content-Type", "text/event-stream")
				c.Writer.WriteHeaderNow()
				handle(c, tc.err, tc.slot, true)
				require.Equal(t, http.StatusOK, w.Code)
				require.Empty(t, w.Header().Get("Retry-After"))
				require.Contains(t, w.Body.String(), "rate_limit_error")
			})
		}
	}
}

// A full user wait queue (refused before any wait) carries the same
// Retry-After on both entry points.
func TestUserWaitQueueFullRetryAfter(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for name, write := range map[string]func(c *gin.Context){
		"claude": (&GatewayHandler{}).writeUserWaitQueueFull,
		"openai": (&OpenAIGatewayHandler{}).writeUserWaitQueueFull,
	} {
		t.Run(name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			write(c)
			require.Equal(t, http.StatusTooManyRequests, w.Code)
			require.Equal(t, "30", w.Header().Get("Retry-After"))
			require.Empty(t, w.Header().Get("x-should-retry"))
			require.Contains(t, w.Body.String(), "Too many pending requests")
		})
	}
}

// The value must stay short: Claude Code gives up after one try when
// Retry-After is long, and honours a short one as its retry interval.
func TestConcurrencyLimitRetryAfterIsShort(t *testing.T) {
	require.Greater(t, concurrencyLimitRetryAfterSeconds, 0)
	require.LessOrEqual(t, concurrencyLimitRetryAfterSeconds, 60)
}
