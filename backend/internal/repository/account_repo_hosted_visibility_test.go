//go:build unit

package repository

import (
	"testing"

	"entgo.io/ent/dialect/sql"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestHostedGroupAccountVisibilityPredicatesFollowUserVisibleSwitches(t *testing.T) {
	t.Cleanup(func() {
		domain.SetAntigravitySwitches(domain.AntigravitySwitches{})
		domain.SetGrokSwitches(domain.GrokSwitches{})
	})

	renderWhere := func() (string, []any) {
		sel := sql.Select("*").From(sql.Table("accounts"))
		for _, pred := range hostedGroupAccountVisibilityPredicates() {
			pred(sel)
		}
		return sel.Query()
	}

	// Both switches off -> both Antigravity and Grok excluded in SQL.
	domain.SetAntigravitySwitches(domain.AntigravitySwitches{})
	domain.SetGrokSwitches(domain.GrokSwitches{})
	q, args := renderWhere()
	require.Contains(t, args, service.PlatformAntigravity)
	require.Contains(t, args, service.PlatformGrok)
	require.Contains(t, q, "<>")

	// PlatformEnabled alone without UserVisibleEnabled still excludes them.
	domain.SetAntigravitySwitches(domain.AntigravitySwitches{PlatformEnabled: true})
	domain.SetGrokSwitches(domain.GrokSwitches{PlatformEnabled: true})
	_, args = renderWhere()
	require.Contains(t, args, service.PlatformAntigravity)
	require.Contains(t, args, service.PlatformGrok)

	// Antigravity user-visible ON, Grok OFF -> only Grok excluded.
	domain.SetAntigravitySwitches(domain.AntigravitySwitches{PlatformEnabled: true, UserVisibleEnabled: true})
	domain.SetGrokSwitches(domain.GrokSwitches{})
	_, args = renderWhere()
	require.NotContains(t, args, service.PlatformAntigravity)
	require.Contains(t, args, service.PlatformGrok)

	// Grok user-visible ON, Antigravity OFF -> only Antigravity excluded.
	domain.SetAntigravitySwitches(domain.AntigravitySwitches{})
	domain.SetGrokSwitches(domain.GrokSwitches{PlatformEnabled: true, UserVisibleEnabled: true})
	_, args = renderWhere()
	require.Contains(t, args, service.PlatformAntigravity)
	require.NotContains(t, args, service.PlatformGrok)

	// Both user-visible ON -> neither excluded.
	domain.SetAntigravitySwitches(domain.AntigravitySwitches{PlatformEnabled: true, UserVisibleEnabled: true})
	domain.SetGrokSwitches(domain.GrokSwitches{PlatformEnabled: true, UserVisibleEnabled: true})
	require.Empty(t, hostedGroupAccountVisibilityPredicates())
}
