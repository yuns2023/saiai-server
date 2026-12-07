//go:build unit

package handler

import (
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestMarkInputPrefilterRejection(t *testing.T) {
	gin.SetMode(gin.TestMode)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	markInputPrefilterRejection(c, false)
	require.Equal(t, "false", c.Writer.Header().Get("x-should-retry"))
	require.True(t, service.IsOpsUserLimit(c), "Ops: the user's own request content")

	// Stream already started: headers are frozen, the Ops mark still applies.
	rec = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(rec)
	markInputPrefilterRejection(c, true)
	require.Empty(t, c.Writer.Header().Get("x-should-retry"))
	require.True(t, service.IsOpsUserLimit(c))
}
