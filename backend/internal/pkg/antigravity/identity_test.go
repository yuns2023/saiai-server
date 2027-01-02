//go:build unit

package antigravity

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidateClientVersionAndCL(t *testing.T) {
	require.True(t, ValidateClientVersion("1.6.4"))
	require.True(t, ValidateClientVersion("2.0.1-rc.1"))
	require.False(t, ValidateClientVersion(""))
	require.False(t, ValidateClientVersion("1.6"))
	require.False(t, ValidateClientVersion("1.6.4 (extra)"))
	require.False(t, ValidateClientVersion("1.6.4\r\nX-Inject: 1"))

	require.True(t, ValidateClientCL("1051926885"))
	require.False(t, ValidateClientCL(""))
	require.False(t, ValidateClientCL("abc"))
	require.False(t, ValidateClientCL("123456789012345678901"))
}

func TestParseVersionAndCLFromUserAgent(t *testing.T) {
	v, cl := ParseVersionAndCLFromUserAgent("antigravity/cli/1.9.2 (aidev_client; os_type=darwin; arch=arm64; cl=2000123456; auth_method=consumer)")
	require.Equal(t, "1.9.2", v)
	require.Equal(t, "2000123456", cl)

	v2, cl2 := ParseVersionAndCLFromUserAgent("custom-ua")
	require.Equal(t, DefaultClientVersion, v2)
	require.Equal(t, DefaultClientCL, cl2)
}

func TestSelectOSArchForAccountDeterministicAndDistributed(t *testing.T) {
	// googleID takes precedence over accountID so pre-save onboarding matches post-save traffic.
	a1 := SelectOSArchForAccount("google-uid-42", 0)
	a2 := SelectOSArchForAccount("google-uid-42", 999)
	require.Equal(t, a1, a2)

	// Missing googleID falls back deterministically to accountID.
	b1 := SelectOSArchForAccount("", 101)
	b2 := SelectOSArchForAccount("", 101)
	require.Equal(t, b1, b2)

	// Empty identity falls back to linux/amd64 matching DefaultUserAgent.
	require.Equal(t, ClientOSArch{OSType: "linux", Arch: "amd64"}, SelectOSArchForAccount("", 0))

	// Across a sample of accounts, all pool entries are exercised.
	seen := map[ClientOSArch]bool{}
	for i := 1; i <= 50; i++ {
		seen[SelectOSArchForAccount("", int64(i))] = true
	}
	require.Len(t, seen, len(DefaultClientOSArchPool))
}

func TestBuildNormalizedUserAgent(t *testing.T) {
	ua := BuildNormalizedUserAgent("1.7.0", "1099999999", "google-uid-42", 12)
	oa := SelectOSArchForAccount("google-uid-42", 0)
	require.Equal(t, FormatUserAgent("1.7.0", "1099999999", oa.OSType, oa.Arch), ua)
	require.Contains(t, ua, "antigravity/cli/1.7.0 (aidev_client; os_type="+oa.OSType+"; arch="+oa.Arch+"; cl=1099999999; auth_method=consumer)")

	// Invalid version/cl fall back cleanly without breaking UA shape.
	uaFallback := BuildNormalizedUserAgent("bad", "bad", "", 0)
	require.Equal(t, DefaultUserAgent, uaFallback)
}

func TestClientUsesContextUserAgentOverride(t *testing.T) {
	var seenUAs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenUAs = append(seenUAs, r.Header.Get("User-Agent"))
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case LoadCodeAssistPath:
			_, _ = w.Write([]byte(`{"cloudaicompanionProject":"proj-1"}`))
		case RetrieveUserQuotaSummaryPath:
			_, _ = w.Write([]byte(`{"quotaWindows":[]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := NewClient(ClientConfig{
		ClientID:         "cid",
		ClientSecret:     "sec",
		CloudCodeBaseURL: srv.URL,
	})
	overrideUA := BuildNormalizedUserAgent("1.8.0", "1088888888", "google-user-1", 5)
	ctx := WithRequestUserAgent(context.Background(), overrideUA)

	_, err := c.LoadCodeAssist(ctx, "tok-1", "")
	require.NoError(t, err)
	_, err = c.RetrieveUserQuotaSummary(ctx, "tok-1", "proj-1", "")
	require.NoError(t, err)
	require.Equal(t, []string{overrideUA, overrideUA}, seenUAs)

	// Invalid control-char UA is ignored and falls back to client default.
	badCtx := WithRequestUserAgent(context.Background(), "bad\r\nua")
	require.Empty(t, RequestUserAgentFromContext(badCtx))
}
