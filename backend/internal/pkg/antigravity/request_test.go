//go:build unit

package antigravity

import (
	"bytes"
	"compress/gzip"
	"context"
	"net/http"
	"strings"
	"testing"

	pkghttputil "github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/stretchr/testify/require"
)

func gzipBytes(t *testing.T, in []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	_, err := gw.Write(in)
	require.NoError(t, err)
	require.NoError(t, gw.Close())
	return buf.Bytes()
}

func TestValidateAndParseRequestEncoding(t *testing.T) {
	// Absent / empty / identity / gzip allowed.
	for _, vals := range [][]string{nil, {""}, {"identity"}, {"IDENTITY"}, {"gzip"}, {" GZIP "}} {
		h := http.Header{}
		for _, v := range vals {
			h.Add("Content-Encoding", v)
		}
		enc, err := ValidateAndParseRequestEncoding(h)
		require.NoError(t, err)
		require.Contains(t, []string{pkghttputil.ContentEncodingIdentity, pkghttputil.ContentEncodingGzip}, enc)
	}

	// zstd, br, stacked, repeated headers rejected with ErrUnsupportedEncoding.
	for _, vals := range [][]string{{"zstd"}, {"br"}, {"gzip, gzip"}, {"gzip", "identity"}} {
		h := http.Header{}
		for _, v := range vals {
			h.Add("Content-Encoding", v)
		}
		_, err := ValidateAndParseRequestEncoding(h)
		require.ErrorIs(t, err, ErrUnsupportedEncoding)
	}

	// Connection: content-encoding alongside Content-Encoding rejected.
	h := http.Header{}
	h.Set("Content-Encoding", "gzip")
	h.Set("Connection", "keep-alive, Content-Encoding")
	_, err := ValidateAndParseRequestEncoding(h)
	require.ErrorIs(t, err, ErrConnectionContentEncoding)
}

func TestDecodeBodyBoundedIdentityAndGzip(t *testing.T) {
	ctx := context.Background()
	raw := []byte(`{"model":"gemini-2.5-pro"}`)

	out, err := DecodeBodyBounded(ctx, raw, pkghttputil.ContentEncodingIdentity, 100)
	require.NoError(t, err)
	require.Equal(t, raw, out)

	// Identity body above limit rejected.
	_, err = DecodeBodyBounded(ctx, bytes.Repeat([]byte("a"), 101), pkghttputil.ContentEncodingIdentity, 100)
	require.ErrorIs(t, err, pkghttputil.ErrDecodedRequestBodyTooLarge)

	// Valid gzip within limit succeeds.
	gz := gzipBytes(t, raw)
	out, err = DecodeBodyBounded(ctx, gz, pkghttputil.ContentEncodingGzip, 100)
	require.NoError(t, err)
	require.Equal(t, raw, out)

	// Gzip bomb exceeding limit rejected.
	gzBomb := gzipBytes(t, bytes.Repeat([]byte("x"), 200))
	_, err = DecodeBodyBounded(ctx, gzBomb, pkghttputil.ContentEncodingGzip, 100)
	require.ErrorIs(t, err, pkghttputil.ErrDecodedRequestBodyTooLarge)

	// Corrupt gzip rejected.
	_, err = DecodeBodyBounded(ctx, []byte("not-gzip"), pkghttputil.ContentEncodingGzip, 100)
	require.ErrorIs(t, err, pkghttputil.ErrCorruptRequestBody)
}

func TestExtractGenerateRequestMeta(t *testing.T) {
	// Session key priority: root_cascade_id > cascade_id > sessionId.
	meta, err := ExtractGenerateRequestMeta([]byte(`{
		"model":"gemini-2.5-pro",
		"request":{
			"sessionId":"sess-1",
			"labels":{"cascade_id":"cas-1","root_cascade_id":"root-1"},
			"contents":[{"parts":[{"text":"hello"}]}]
		}
	}`))
	require.NoError(t, err)
	require.Equal(t, "gemini-2.5-pro", meta.Model)
	require.Equal(t, "root-1", meta.SessionKey)

	// Fallback to cascade_id when root_cascade_id missing.
	meta, err = ExtractGenerateRequestMeta([]byte(`{
		"model":"gemini-2.5-pro",
		"request":{"sessionId":"sess-1","labels":{"cascade_id":"cas-1"}}
	}`))
	require.NoError(t, err)
	require.Equal(t, "cas-1", meta.SessionKey)

	// Fallback to sessionId, ignoring overlong root_cascade_id (>256B).
	longID := strings.Repeat("r", MaxSessionKeyBytes+1)
	meta, err = ExtractGenerateRequestMeta([]byte(`{
		"model":"gemini-2.5-pro",
		"request":{"sessionId":"sess-1","labels":{"root_cascade_id":"` + longID + `"}}
	}`))
	require.NoError(t, err)
	require.Equal(t, "sess-1", meta.SessionKey)

	// Reject duplicate model keys and case variants.
	for _, body := range []string{
		`{"model":"a","model":"b"}`,
		`{"model":"a","Model":"b"}`,
		`{"MODEL":"a"}`,
	} {
		_, err := ExtractGenerateRequestMeta([]byte(body))
		require.Error(t, err, body)
	}

	// Reject missing / empty / non-string / overlong model.
	for _, body := range []string{
		`{}`,
		`{"model":""}`,
		`{"model":123}`,
		`{"model":"` + strings.Repeat("m", MaxModelNameBytes+1) + `"}`,
	} {
		_, err := ExtractGenerateRequestMeta([]byte(body))
		require.ErrorIs(t, err, ErrInvalidModel, body)
	}

	// Reject invalid UTF-8, non-object root, trailing second object.
	for _, body := range [][]byte{
		{0xff, 0xfe},
		[]byte(`[]`),
		[]byte(`{"model":"a"}{"model":"b"}`),
	} {
		_, err := ExtractGenerateRequestMeta(body)
		require.ErrorIs(t, err, ErrInvalidRequestJSON)
	}
}

func TestExtractGenerateRequestMetaThinkingLevel(t *testing.T) {
	// Extracted alongside sessionId/labels regardless of field order.
	meta, err := ExtractGenerateRequestMeta([]byte(`{
		"request":{
			"generationConfig":{
				"temperature":0.2,
				"thinkingConfig":{"thinkingBudget":2048,"thinkingLevel":"  HIGH  ","includeThoughts":true}
			},
			"labels":{"root_cascade_id":"root-1"},
			"sessionId":"sess-1"
		},
		"model":"gemini-helium-medium"
	}`))
	require.NoError(t, err)
	require.Equal(t, "gemini-helium-medium", meta.Model)
	require.Equal(t, "root-1", meta.SessionKey)
	require.Equal(t, "HIGH", meta.ThinkingLevel)

	// Null / non-object / non-string / empty / overlong / control-char values are safely ignored.
	overlong := strings.Repeat("x", MaxThinkingLevelBytes+1)
	ignoredCases := []struct {
		name string
		body string
	}{
		{"null generationConfig", `{"model":"m","request":{"generationConfig":null}}`},
		{"array generationConfig", `{"model":"m","request":{"generationConfig":[{"thinkingConfig":{"thinkingLevel":"HIGH"}}]}}`},
		{"null thinkingConfig", `{"model":"m","request":{"generationConfig":{"thinkingConfig":null}}}`},
		{"array thinkingConfig", `{"model":"m","request":{"generationConfig":{"thinkingConfig":["HIGH"]}}}`},
		{"numeric thinkingLevel", `{"model":"m","request":{"generationConfig":{"thinkingConfig":{"thinkingLevel":123}}}}`},
		{"object thinkingLevel", `{"model":"m","request":{"generationConfig":{"thinkingConfig":{"thinkingLevel":{"level":"HIGH"}}}}}`},
		{"empty thinkingLevel", `{"model":"m","request":{"generationConfig":{"thinkingConfig":{"thinkingLevel":"   "}}}}`},
		{"overlong thinkingLevel", `{"model":"m","request":{"generationConfig":{"thinkingConfig":{"thinkingLevel":"` + overlong + `"}}}}`},
		{"control char thinkingLevel", `{"model":"m","request":{"generationConfig":{"thinkingConfig":{"thinkingLevel":"HIGH\nLOW"}}}}`},
	}
	for _, tc := range ignoredCases {
		t.Run(tc.name, func(t *testing.T) {
			m, err := ExtractGenerateRequestMeta([]byte(tc.body))
			require.NoError(t, err)
			require.Equal(t, "m", m.Model)
			require.Empty(t, m.ThinkingLevel)
		})
	}

	// Excessively nested value inside thinkingLevel / thinkingConfig still fails JSON validation.
	deepOpen := strings.Repeat("[", maxJSONSkipDepth+5)
	deepClose := strings.Repeat("]", maxJSONSkipDepth+5)
	for _, body := range []string{
		`{"model":"m","request":{"generationConfig":{"thinkingConfig":{"thinkingLevel":` + deepOpen + `1` + deepClose + `}}}}`,
		`{"model":"m","request":{"generationConfig":{"thinkingConfig":{"unknown":` + deepOpen + `1` + deepClose + `}}}}`,
		`{"model":"m","request":{"generationConfig":{"thinkingConfig":{"thinkingLevel":"HIGH"`,
	} {
		_, err := ExtractGenerateRequestMeta([]byte(body))
		require.ErrorIs(t, err, ErrInvalidRequestJSON, body)
	}

	// Duplicate keys follow JSON last-key-wins semantics so stale earlier values never linger.
	dupCases := []struct {
		name string
		body string
		want string
	}{
		{"duplicate thinkingLevel overridden by null", `{"model":"m","request":{"generationConfig":{"thinkingConfig":{"thinkingLevel":"HIGH","thinkingLevel":null}}}}`, ""},
		{"duplicate thinkingLevel overridden by invalid", `{"model":"m","request":{"generationConfig":{"thinkingConfig":{"thinkingLevel":"HIGH","thinkingLevel":"` + overlong + `"}}}}`, ""},
		{"duplicate thinkingLevel overridden by valid", `{"model":"m","request":{"generationConfig":{"thinkingConfig":{"thinkingLevel":"HIGH","thinkingLevel":"LOW"}}}}`, "LOW"},
		{"duplicate thinkingConfig without thinkingLevel clears prior", `{"model":"m","request":{"generationConfig":{"thinkingConfig":{"thinkingLevel":"HIGH"},"thinkingConfig":{"thinkingBudget":512}}}}`, ""},
		{"duplicate generationConfig without thinkingConfig clears prior", `{"model":"m","request":{"generationConfig":{"thinkingConfig":{"thinkingLevel":"HIGH"}},"generationConfig":{"temperature":0.5}}}`, ""},
		{"duplicate request without generationConfig clears prior", `{"model":"m","request":{"generationConfig":{"thinkingConfig":{"thinkingLevel":"HIGH"}}},"request":{"contents":[]}}`, ""},
	}
	for _, tc := range dupCases {
		t.Run(tc.name, func(t *testing.T) {
			m, err := ExtractGenerateRequestMeta([]byte(tc.body))
			require.NoError(t, err)
			require.Equal(t, tc.want, m.ThinkingLevel)
		})
	}
}
