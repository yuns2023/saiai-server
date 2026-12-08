//go:build unit

package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type login2FASessionCacheStub struct {
	service.TotpCache
	session *service.TotpLoginSession
	err     error
}

func (s *login2FASessionCacheStub) GetLoginSession(context.Context, string) (*service.TotpLoginSession, error) {
	return s.session, s.err
}

func (s *login2FASessionCacheStub) SetLoginSession(context.Context, string, *service.TotpLoginSession, time.Duration) error {
	return nil
}

func runLogin2FA(t *testing.T, cache service.TotpCache) (int, map[string]any) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	h := &AuthHandler{totpService: service.NewTotpService(nil, nil, cache, nil, nil, nil)}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/auth/login/2fa",
		bytes.NewBufferString(`{"temp_token":"tmp-token-123456","totp_code":"123456"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	h.Login2FA(c)
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body), w.Body.String())
	return w.Code, body
}

// A missing/expired session is a stable 400 the user acts on (sign in again);
// a session store failure is a 5xx without that reason (try again later).
func TestLogin2FA_SessionInvalidVsStoreFailure(t *testing.T) {
	status, body := runLogin2FA(t, &login2FASessionCacheStub{})
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, "TOTP_LOGIN_SESSION_INVALID", body["reason"])

	status, body = runLogin2FA(t, &login2FASessionCacheStub{err: errors.New("redis down")})
	require.Equal(t, http.StatusInternalServerError, status)
	require.NotContains(t, body, "reason", "store failure must not claim the session is invalid")
}
