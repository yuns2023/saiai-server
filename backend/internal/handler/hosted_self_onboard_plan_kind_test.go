//go:build unit

package handler

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

// The submit body carries the declared kind as plan_kind.
func TestHostedSubmitRequestPlanKindField(t *testing.T) {
	var req hostedSubmitRequest
	require.NoError(t, json.Unmarshal([]byte(`{"session_id":"s","code":"c#s","display_name":"n","plan_kind":"team_premium","proxy":{"protocol":"socks5h","host":"h","port":1}}`), &req))
	require.Equal(t, "team_premium", req.PlanKind)
	require.NotNil(t, req.Proxy)
}
