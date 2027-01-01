//go:build unit

package handler

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// A later turn re-reads the key; when its current deny sets contain the
// connection's upstream account the session is closed (policy violation)
// without revealing the deny list.
func TestOpenAIWSLaterTurnClosesOnDeniedAccount(t *testing.T) {
	gin.SetMode(gin.TestMode)
	group := &service.Group{ID: 7, Platform: service.PlatformOpenAI, Status: service.StatusActive}
	users := &wsTurnBillingUserRepoStub{}
	users.balance.Store(float64(10))
	h, key := newWSTurnBillingHandler(t, group, users, nil)
	connectKey := *key // connect-time snapshot: no deny
	key.AccountDenyLoaded = true
	key.KeyDeniedAccountIDs = []int64{55}
	c := wsTurnBillingTestContext()
	var sessionGroup atomic.Pointer[service.Group]
	sessionGroup.Store(group)

	_, err := h.admitOpenAIWSLaterTurnKey(c.Request.Context(), c, nil, &connectKey, &sessionGroup, nil, key.UserID, 2, []byte(wsTurnBillingPayload), 55)
	var closeErr *service.OpenAIWSClientCloseError
	require.ErrorAs(t, err, &closeErr)
	require.Equal(t, coderws.StatusPolicyViolation, closeErr.StatusCode())
	require.NotContains(t, closeErr.Reason(), "deny")

	_, err = h.admitOpenAIWSLaterTurnKey(c.Request.Context(), c, nil, &connectKey, &sessionGroup, nil, key.UserID, 2, []byte(wsTurnBillingPayload), 56)
	require.NoError(t, err)
	key.KeyDeniedAccountIDs = nil
	key.UserDeniedAccountIDs = []int64{56}
	_, err = h.admitOpenAIWSLaterTurnKey(c.Request.Context(), c, nil, &connectKey, &sessionGroup, nil, key.UserID, 3, []byte(wsTurnBillingPayload), 56)
	require.ErrorAs(t, err, &closeErr, "user deny closes too")
}

// Failover selects with the freshly loaded key's deny sets, replacing the
// connect-time ones.
func TestOpenAIWSFailoverSelectionUsesFreshDenySets(t *testing.T) {
	connectKey := &service.APIKey{ID: 3, UserID: 2, User: &service.User{ID: 2}, AccountDenyLoaded: true, KeyDeniedAccountIDs: []int64{11}}
	connectCtx := service.WithAuthenticatedAPIKey(context.Background(), connectKey)
	fresh := &service.APIKey{ID: 3, UserID: 2, User: &service.User{ID: 2}, AccountDenyLoaded: true, KeyDeniedAccountIDs: []int64{22}}
	ctx := openAIWSFailoverSelectionContext(connectCtx, fresh)
	require.True(t, service.AccountDeniedForRequest(ctx, 22))
	require.False(t, service.AccountDeniedForRequest(ctx, 11), "connect-time deny sets are replaced, not merged")
}
