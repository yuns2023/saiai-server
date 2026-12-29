//go:build unit

package repository

import (
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestBulkUpdatesTouchClientOSRouting(t *testing.T) {
	require.False(t, bulkUpdatesTouchClientOSRouting(service.AccountBulkUpdate{}))
	require.False(t, bulkUpdatesTouchClientOSRouting(service.AccountBulkUpdate{
		Extra:           map[string]any{"other_key": "val"},
		ExtraDeleteKeys: []string{"other_key"},
	}))
	require.True(t, bulkUpdatesTouchClientOSRouting(service.AccountBulkUpdate{
		Extra: map[string]any{service.ClientOSRoutingModeKey: service.ClientOSRoutingModeStrict},
	}))
	require.True(t, bulkUpdatesTouchClientOSRouting(service.AccountBulkUpdate{
		Extra: map[string]any{service.ClientOSRoutingTargetsKey: []string{service.ClientOSFamilyLinux}},
	}))
	require.True(t, bulkUpdatesTouchClientOSRouting(service.AccountBulkUpdate{
		ExtraDeleteKeys: []string{service.ClientOSRoutingModeKey, service.ClientOSRoutingTargetsKey},
	}))
}
