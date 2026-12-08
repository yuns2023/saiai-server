//go:build embed

package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	classicIndexFixture = `<!doctype html><html><head><title>classic</title></head><body>CLASSIC</body></html>`
	aogIndexFixture     = `<!doctype html><html><head><title>aog</title></head><body>AOG</body></html>`
)

type aogTestSettings struct {
	err   error
	calls int
}

func (p *aogTestSettings) GetPublicSettingsForInjection(context.Context) (any, error) {
	p.calls++
	if p.err != nil {
		return nil, p.err
	}
	return map[string]string{"site_name": "AOGCode"}, nil
}

func aogTestFS() (fstest.MapFS, fstest.MapFS) {
	classic := fstest.MapFS{
		"index.html":          {Data: []byte(classicIndexFixture)},
		"assets/index-abc.js": {Data: []byte("classic-js")},
		"logo.png":            {Data: []byte("classic-logo")},
	}
	aog := fstest.MapFS{
		"index.html":       {Data: []byte(aogIndexFixture)},
		"_aog/app-123.js":  {Data: []byte("aog-js")},
		"_aog/favicon.svg": {Data: []byte("<svg/>")},
	}
	return classic, aog
}

func newAOGTestRouter(t *testing.T, provider PublicSettingsProvider) (*gin.Engine, *FrontendServer) {
	t.Helper()
	classic, aog := aogTestFS()
	server, err := newFrontendServer(provider, classic, aog, FrontendOptions{UserUI: UserUIAOG})
	require.NoError(t, err)
	router := gin.New()
	router.Use(server.Middleware())
	router.NoRoute(func(c *gin.Context) { c.String(http.StatusTeapot, "api") })
	return router, server
}

func doGet(router http.Handler, target string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, target, nil))
	return w
}

func TestFrontendServer_AOGMode_Routing(t *testing.T) {
	router, _ := newAOGTestRouter(t, &aogTestSettings{})

	for _, p := range []string{"/", "/dashboard", "/login?redirect=%2Fadmin%2Fusers", "/purchase?out_trade_no=1", "/no/such"} {
		w := doGet(router, p)
		assert.Equal(t, http.StatusOK, w.Code, p)
		assert.Contains(t, w.Body.String(), "AOG", p)
		assert.Contains(t, w.Body.String(), `window.__SAIAI_USER_UI__="aog";`, p)
		assert.Contains(t, w.Body.String(), `"site_name":"AOGCode"`, p)
	}
	for _, p := range []string{"/admin", "/admin/", "/admin/users?page=2", "/setup"} {
		w := doGet(router, p)
		assert.Equal(t, http.StatusOK, w.Code, p)
		assert.Contains(t, w.Body.String(), "CLASSIC", p)
		assert.Contains(t, w.Body.String(), `window.__SAIAI_USER_UI__="aog";`, p)
	}

	assert.Equal(t, "aog-js", doGet(router, "/_aog/app-123.js").Body.String())
	assert.Equal(t, "classic-js", doGet(router, "/assets/index-abc.js").Body.String())
	assert.Equal(t, "classic-logo", doGet(router, "/logo.png").Body.String())
	for _, p := range []string{"/_aog/missing.js", "/_aog/", "/assets/missing.js", "/assets/"} {
		assert.Equal(t, http.StatusNotFound, doGet(router, p).Code, p)
	}

	// API and setup API paths still bypass the frontend.
	for _, p := range []string{"/api/v1/settings/public", "/v1/messages", "/setup/status", "/health", "/i/0123456789AB"} {
		assert.Equal(t, http.StatusTeapot, doGet(router, p).Code, p)
	}
}

func TestFrontendServer_AOGMode_SeparateCachesInvalidateTogether(t *testing.T) {
	provider := &aogTestSettings{}
	router, server := newAOGTestRouter(t, provider)

	aogFirst := doGet(router, "/dashboard")
	classicFirst := doGet(router, "/admin")
	require.NotEqual(t, aogFirst.Header().Get("ETag"), classicFirst.Header().Get("ETag"))
	assert.Equal(t, 2, provider.calls)

	// Cached: no further settings reads, each UI keeps its own HTML.
	assert.Contains(t, doGet(router, "/keys").Body.String(), "AOG")
	assert.Contains(t, doGet(router, "/admin/users").Body.String(), "CLASSIC")
	assert.Equal(t, 2, provider.calls)

	server.InvalidateCache()
	doGet(router, "/keys")
	doGet(router, "/admin/users")
	assert.Equal(t, 4, provider.calls)
}

func TestFrontendServer_AOGMode_NeverRevalidatesNonceHTML(t *testing.T) {
	router, _ := newAOGTestRouter(t, &aogTestSettings{})

	for _, p := range []string{"/dashboard", "/admin"} {
		first := doGet(router, p)
		etag := first.Header().Get("ETag")
		require.NotEmpty(t, etag, p)

		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, p, nil)
		req.Header.Set("If-None-Match", etag)
		router.ServeHTTP(w, req)
		assert.Equal(t, http.StatusOK, w.Code, p)
		assert.Contains(t, w.Body.String(), `window.__SAIAI_USER_UI__="aog";`, p)
	}
}

func TestFrontendServer_AOGMode_SettingsFailureKeepsMarker(t *testing.T) {
	router, _ := newAOGTestRouter(t, &aogTestSettings{err: errors.New("db down")})

	admin := doGet(router, "/admin")
	assert.Equal(t, http.StatusOK, admin.Code)
	assert.Contains(t, admin.Body.String(), "CLASSIC")
	assert.Contains(t, admin.Body.String(), `window.__SAIAI_USER_UI__="aog";`)
	assert.NotContains(t, admin.Body.String(), NonceHTMLPlaceholder)
}

func TestFrontendServer_AOGMode_RequiresAOGBuild(t *testing.T) {
	classic, _ := aogTestFS()
	_, err := newFrontendServer(&aogTestSettings{}, classic, nil, FrontendOptions{UserUI: UserUIAOG})
	assert.Error(t, err)

	_, err = newFrontendServer(&aogTestSettings{}, classic, fstest.MapFS{}, FrontendOptions{UserUI: UserUIAOG})
	assert.Error(t, err)

	_, err = newFrontendServer(&aogTestSettings{}, classic, nil, FrontendOptions{UserUI: "bogus"})
	assert.Error(t, err)
}

func TestFrontendServer_ClassicMode_NoUserUIMarker(t *testing.T) {
	classic, aog := aogTestFS()
	server, err := newFrontendServer(&aogTestSettings{}, classic, aog, FrontendOptions{})
	require.NoError(t, err)
	router := gin.New()
	router.Use(server.Middleware())

	for _, p := range []string{"/", "/dashboard", "/admin"} {
		body := doGet(router, p).Body.String()
		assert.Contains(t, body, "CLASSIC", p)
		assert.False(t, strings.Contains(body, "__SAIAI_USER_UI__"), p)
	}
	// Classic mode never serves the AOG namespace.
	assert.Contains(t, doGet(router, "/_aog/app-123.js").Body.String(), "CLASSIC")
}

func TestFrontendServer_AOGMode_HashedAssetCacheHeaders(t *testing.T) {
	classic, aog := aogTestFS()
	aog["_aog/index-BxMCnAmB.js"] = &fstest.MapFile{Data: []byte("hashed-js")}
	aog["_aog/index-D_9x-Qa1.css"] = &fstest.MapFile{Data: []byte("hashed-css")}
	server, err := newFrontendServer(&aogTestSettings{}, classic, aog, FrontendOptions{UserUI: UserUIAOG})
	require.NoError(t, err)
	router := gin.New()
	router.Use(server.Middleware())
	router.NoRoute(func(c *gin.Context) { c.String(http.StatusTeapot, "api") })

	do := func(method, target string, header map[string]string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, target, nil)
		for k, v := range header {
			req.Header.Set(k, v)
		}
		router.ServeHTTP(w, req)
		return w
	}

	// Hashed build files: long-lived, GET and HEAD.
	for _, p := range []string{"/_aog/index-BxMCnAmB.js", "/_aog/index-D_9x-Qa1.css"} {
		for _, m := range []string{http.MethodGet, http.MethodHead} {
			w := do(m, p, nil)
			assert.Equal(t, http.StatusOK, w.Code, m+" "+p)
			assert.Equal(t, aogImmutableCacheControl, w.Result().Header.Get("Cache-Control"), m+" "+p)
		}
	}
	assert.Equal(t, "hashed-js", do(http.MethodGet, "/_aog/index-BxMCnAmB.js", nil).Body.String())

	// Other methods and partial responses never get the long-lived header.
	assert.Empty(t, do(http.MethodPost, "/_aog/index-BxMCnAmB.js", nil).Result().Header.Get("Cache-Control"))
	ranged := do(http.MethodGet, "/_aog/index-BxMCnAmB.js", map[string]string{"Range": "bytes=0-1"})
	assert.Equal(t, http.StatusPartialContent, ranged.Code)
	assert.Empty(t, ranged.Result().Header.Get("Cache-Control"))
	unsatisfiable := do(http.MethodGet, "/_aog/index-BxMCnAmB.js", map[string]string{"Range": "bytes=100-200"})
	assert.Equal(t, http.StatusRequestedRangeNotSatisfiable, unsatisfiable.Code)
	assert.Empty(t, unsatisfiable.Result().Header.Get("Cache-Control"))

	// Conditional requests: a 304 keeps the header; an If-Range mismatch falls
	// back to the full 200, which gets it too.
	notModified := do(http.MethodGet, "/_aog/index-BxMCnAmB.js", map[string]string{"If-None-Match": "*"})
	assert.Equal(t, http.StatusNotModified, notModified.Code)
	assert.Equal(t, aogImmutableCacheControl, notModified.Result().Header.Get("Cache-Control"))
	ifRange := do(http.MethodGet, "/_aog/index-BxMCnAmB.js", map[string]string{"Range": "bytes=0-1", "If-Range": `"other"`})
	assert.Equal(t, http.StatusOK, ifRange.Code)
	assert.Equal(t, aogImmutableCacheControl, ifRange.Result().Header.Get("Cache-Control"))

	// Fixed-name public files and non-hashed names keep the default (no header).
	for _, p := range []string{"/_aog/favicon.svg", "/_aog/app-123.js"} {
		w := do(http.MethodGet, p, nil)
		assert.Equal(t, http.StatusOK, w.Code, p)
		assert.Empty(t, w.Result().Header.Get("Cache-Control"), p)
	}

	// Classic files are untouched in aog mode.
	assert.Empty(t, do(http.MethodGet, "/assets/index-abc.js", nil).Result().Header.Get("Cache-Control"))

	// A missing asset (e.g. an old tab asking for a chunk the deploy removed)
	// is a 404 that nothing may cache.
	for _, p := range []string{"/_aog/index-Zz000000.js", "/_aog/missing.js", "/assets/missing.js"} {
		w := do(http.MethodGet, p, nil)
		assert.Equal(t, http.StatusNotFound, w.Code, p)
		assert.Equal(t, "no-store", w.Result().Header.Get("Cache-Control"), p)
	}

	// HTML stays revalidated on every load.
	assert.Equal(t, "no-cache", do(http.MethodGet, "/dashboard", nil).Result().Header.Get("Cache-Control"))
}
