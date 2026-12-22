//go:build unit

package antigravity

import (
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSSEParserLineEndingsMultilineAndEOF(t *testing.T) {
	p := NewSSEParser()
	// Mix CRLF, split CR across chunks, LF, comment, multi-line data:, [DONE], and EOF event.
	p.Feed([]byte(": keepalive\r\n"))
	p.Feed([]byte("event: message\r"))
	p.Feed([]byte("\ndata: {\"response\":{\"modelVersion\":\"gemini-2.5-pro-001\",\n"))
	p.Feed([]byte("data:\"usageMetadata\":{\"promptTokenCount\":100,\"cachedContentTokenCount\":40,\"candidatesTokenCount\":20,\"thoughtsTokenCount\":5}}}\r\n\r\n"))
	p.Feed([]byte("data: [DONE]\n\n"))
	p.Finish()

	require.True(t, p.SawDataEvent())
	require.True(t, p.SawDone())
	require.True(t, p.HasValidUsage())
	require.Equal(t, "gemini-2.5-pro-001", p.LastModelVersion())
	require.Equal(t, ComputedStreamUsage{
		InputTokens:     60, // 100 - 40
		OutputTokens:    25, // 20 + 5
		CacheReadTokens: 40,
	}, p.Usage())
	require.False(t, p.UsagePossiblyIncomplete())

	// EOF-terminated trailing event without blank line.
	p2 := NewSSEParser()
	p2.Feed([]byte(`data: {"response":{"usageMetadata":{"promptTokenCount":12,"candidatesTokenCount":3}}}`))
	p2.Finish()
	require.True(t, p2.HasValidUsage())
	require.Equal(t, 12, p2.Usage().InputTokens)
	require.Equal(t, 3, p2.Usage().OutputTokens)
}

func TestSSEParserDoesNotOverwriteValidUsageWithInvalidFrames(t *testing.T) {
	p := NewSSEParser()
	p.Feed([]byte("data: {\"response\":{\"usageMetadata\":{\"promptTokenCount\":50,\"cachedContentTokenCount\":10,\"candidatesTokenCount\":8,\"thoughtsTokenCount\":2}}}\n\n"))
	// Null, empty object, unknown fields only, totalTokenCount only (V2-B03), malformed JSON, negative, overflow.
	p.Feed([]byte("data: {\"response\":{\"usageMetadata\":null}}\n\n"))
	p.Feed([]byte("data: {\"response\":{\"usageMetadata\":{}}}\n\n"))
	p.Feed([]byte("data: {\"response\":{\"usageMetadata\":{\"unknownField\":999}}}\n\n"))
	p.Feed([]byte("data: {\"response\":{\"usageMetadata\":{\"totalTokenCount\":999}}}\n\n"))
	p.Feed([]byte("data: {not-valid-json\n\n"))
	p.Feed([]byte("data: {\"response\":{\"usageMetadata\":{\"promptTokenCount\":-1,\"candidatesTokenCount\":5}}}\n\n"))
	p.Feed([]byte(fmt.Sprintf("data: {\"response\":{\"usageMetadata\":{\"candidatesTokenCount\":%d,\"thoughtsTokenCount\":10}}}\n\n", int64(math.MaxInt64))))
	p.Finish()

	require.True(t, p.HasValidUsage())
	require.Equal(t, ComputedStreamUsage{
		InputTokens:     40,
		OutputTokens:    10,
		CacheReadTokens: 10,
	}, p.Usage())
	require.True(t, p.UsagePossiblyIncomplete())
	require.Equal(t, 1, p.NegativeUsageCount())
	require.Equal(t, 1, p.OverflowUsageCount())
}

func TestSSEParserExplicitZeroAndCacheExceededPrompt(t *testing.T) {
	// Explicit zero billable fields count as valid usage.
	p := NewSSEParser()
	p.Feed([]byte("data: {\"response\":{\"usageMetadata\":{\"promptTokenCount\":0,\"cachedContentTokenCount\":0,\"candidatesTokenCount\":0}}}\n\n"))
	p.Finish()
	require.True(t, p.HasValidUsage())
	require.Equal(t, ComputedStreamUsage{}, p.Usage())

	// cached > prompt clamps input to 0 and flags CacheExceededPrompt.
	p2 := NewSSEParser()
	p2.Feed([]byte("data: {\"response\":{\"usageMetadata\":{\"promptTokenCount\":10,\"cachedContentTokenCount\":25,\"candidatesTokenCount\":4}}}\n\n"))
	p2.Finish()
	require.True(t, p2.HasValidUsage())
	require.True(t, p2.CacheExceededPrompt())
	require.Equal(t, 0, p2.Usage().InputTokens)
	require.Equal(t, 25, p2.Usage().CacheReadTokens)
	require.Equal(t, 4, p2.Usage().OutputTokens)
}

func TestSSEParserOversizedEventNeverUsesTailSearch(t *testing.T) {
	p := NewSSEParserWithLimit(256)
	// First valid event must be retained.
	p.Feed([]byte("data: {\"response\":{\"usageMetadata\":{\"promptTokenCount\":20,\"candidatesTokenCount\":5}}}\n\n"))
	// Oversized event carries fake/trailing usageMetadata at the end; V2-B03 forbids tail search.
	huge := `data: {"response":{"text":"` + strings.Repeat("a", 512) + `","usageMetadata":{"promptTokenCount":99999,"candidatesTokenCount":99999}}}` + "\n\n"
	p.Feed([]byte(huge))
	p.Finish()

	require.True(t, p.HasValidUsage())
	require.True(t, p.UsagePossiblyIncomplete())
	require.Equal(t, 1, p.OversizedEventCount())
	require.Equal(t, 20, p.Usage().InputTokens)
	require.Equal(t, 5, p.Usage().OutputTokens)

	// Subsequent normal events are still parsed cleanly.
	p.Feed([]byte("data: {\"response\":{\"usageMetadata\":{\"promptTokenCount\":30,\"candidatesTokenCount\":7}}}\n\n"))
	p.Finish()
	require.Equal(t, 30, p.Usage().InputTokens)
	require.Equal(t, 7, p.Usage().OutputTokens)
}

func TestSSEParserDetectsErrorEventAndFirstDataEvent(t *testing.T) {
	p := NewSSEParser()
	require.False(t, p.Feed([]byte(": comment\n\n")))
	require.True(t, p.Feed([]byte("data: {\"error\":{\"code\":500,\"message\":\"boom\"}}\n\n")))
	require.False(t, p.Feed([]byte("data: {\"response\":{\"modelVersion\":\"m1\"}}\n\n")))
	p.Finish()

	require.True(t, p.SawErrorEvent())
	require.Equal(t, "m1", p.LastModelVersion())
	require.False(t, p.HasValidUsage())
}
