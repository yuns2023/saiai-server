//go:build unit

package handler

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

func TestAPIKeySearchTerm_CutsCharactersNotBytes(t *testing.T) {
	name := strings.Repeat("中", 34) // 102 bytes: a valid key name
	require.Equal(t, name, apiKeySearchTerm("  "+name+" "))
	full := strings.Repeat("中", 100)
	require.Equal(t, full, apiKeySearchTerm(full))
	cut := apiKeySearchTerm(full + "中文")
	require.Equal(t, full, cut)
	require.True(t, utf8.ValidString(apiKeySearchTerm(strings.Repeat("é", 150))))
	require.Equal(t, 100, utf8.RuneCountInString(apiKeySearchTerm(strings.Repeat("é", 150))))
	require.Equal(t, "", apiKeySearchTerm("   "))
}
