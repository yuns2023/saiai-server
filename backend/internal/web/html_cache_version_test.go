//go:build embed

package web

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// A render from settings read before an admin save must not refill the cache
// the save invalidated (e.g. a removed analytics ID coming back).
func TestFrontendServer_AOGMode_HTMLCacheDropsRenderOlderThanInvalidate(t *testing.T) {
	c := NewHTMLCache()
	c.SetBaseHTML([]byte("<html></html>"))

	before := c.Version()
	c.Invalidate() // admin saved while the old render was in flight
	require.False(t, c.SetIfVersion([]byte("old"), []byte(`{"analytics_ga_measurement_id":"G-OLD1234"}`), before))
	require.Nil(t, c.Get(), "the stale render is not cached")

	now := c.Version()
	require.True(t, c.SetIfVersion([]byte("new"), []byte(`{}`), now))
	got := c.Get()
	require.NotNil(t, got)
	require.Equal(t, []byte("new"), got.Content)
	require.NotEmpty(t, got.ETag)
}
