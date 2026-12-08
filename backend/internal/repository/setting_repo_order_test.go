//go:build unit

package repository

import (
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

// Batch settings writes go in ascending byte order of the key — the order the
// hosted approval locks the two switch rows in (COLLATE "C").
func TestSortedSettingKeys(t *testing.T) {
	keys := sortedSettingKeys(map[string]string{
		service.SettingKeyHostedSelfOnboardEnabled: "true",
		"a_first": "x",
		service.SettingKeyHostedSelfOnboardAutoApproveEnabled: "true",
		"Z_upper": "x",
	})
	require.Equal(t, []string{"Z_upper", "a_first", service.SettingKeyHostedSelfOnboardAutoApproveEnabled, service.SettingKeyHostedSelfOnboardEnabled}, keys)
}
