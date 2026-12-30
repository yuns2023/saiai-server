//go:build unit

package grok

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSSEParser_ResponsesProbe2ExactFixture(t *testing.T) {
	// Exact Phase 0.5 Probe 2 SSE stream shape:
	// input_tokens=1257 (includes cached_tokens=1152) -> uncached input=105
	// output_tokens=44 (includes reasoning_tokens=43)
	// cost_in_usd_ticks=10500000 ($0.001050)
	// response.model="grok-4.7-build"
	sse := "" +
		"event: response.created\n" +
		"data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_1\",\"model\":\"grok-4.7-build\",\"status\":\"in_progress\"}}\n\n" +
		"event: response.output_text.delta\n" +
		"data: {\"type\":\"response.output_text.delta\",\"delta\":\"pong\"}\n\n" +
		"event: response.completed\n" +
		"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_1\",\"model\":\"grok-4.7-build\",\"status\":\"completed\",\"usage\":{\"input_tokens\":1257,\"input_tokens_details\":{\"cached_tokens\":1152},\"output_tokens\":44,\"output_tokens_details\":{\"reasoning_tokens\":43},\"total_tokens\":1301,\"num_sources_used\":0,\"num_server_side_tools_used\":0,\"cost_in_usd_ticks\":10500000,\"context_details\":{\"input_tokens\":1257,\"output_tokens\":51}}}}\n\n"

	parser := NewSSEParser(EndpointResponses)
	// Feed in arbitrary small chunks to test incremental framing.
	raw := []byte(sse)
	sawFirst := false
	for i := 0; i < len(raw); i += 17 {
		end := min(i+17, len(raw))
		if parser.Feed(raw[i:end]) {
			sawFirst = true
		}
	}
	parser.Finish()

	require.True(t, sawFirst)
	require.True(t, parser.HasValidUsage())

	u := parser.Usage()
	require.Equal(t, 105, u.InputTokens)
	require.Equal(t, 1152, u.CacheReadTokens)
	require.Equal(t, 44, u.OutputTokens)
	require.Equal(t, 43, u.ReasoningTokens)
	require.Equal(t, int64(10500000), u.CostInUSDTicks)
	require.Equal(t, "grok-4.7-build", u.CompletedModel)
	require.False(t, u.CacheExceededInput)
	require.False(t, u.Overflow)
}

func TestSSEParser_ResponsesCacheExceedsInputClampsZero(t *testing.T) {
	sse := "data: {\"type\":\"response.completed\",\"response\":{\"model\":\"grok-4.7-build\",\"usage\":{\"input_tokens\":100,\"input_tokens_details\":{\"cached_tokens\":150},\"output_tokens\":10}}}\n\n"
	p := NewSSEParser(EndpointResponses)
	p.Feed([]byte(sse))
	p.Finish()

	require.True(t, p.HasValidUsage())
	require.Equal(t, 0, p.Usage().InputTokens)
	require.Equal(t, 150, p.Usage().CacheReadTokens)
	require.Equal(t, 10, p.Usage().OutputTokens)
	require.True(t, p.Usage().CacheExceededInput)
}

func TestSSEParser_ChatCompletions(t *testing.T) {
	sse := "" +
		"data: {\"id\":\"chatcmpl-1\",\"model\":\"grok-4.7-build\",\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n" +
		"data: {\"id\":\"chatcmpl-1\",\"model\":\"grok-4.7-build\",\"choices\":[],\"usage\":{\"prompt_tokens\":500,\"prompt_tokens_details\":{\"cached_tokens\":300},\"completion_tokens\":25,\"completion_tokens_details\":{\"reasoning_tokens\":10},\"cost_in_usd_ticks\":7000000}}\n\n" +
		"data: [DONE]\n\n"

	p := NewSSEParser(EndpointChatCompletions)
	p.Feed([]byte(sse))
	p.Finish()

	require.True(t, p.SawDone())
	require.True(t, p.HasValidUsage())
	u := p.Usage()
	require.Equal(t, "grok-4.7-build", u.CompletedModel)
	require.Equal(t, 200, u.InputTokens)
	require.Equal(t, 300, u.CacheReadTokens)
	require.Equal(t, 25, u.OutputTokens)
	require.Equal(t, 10, u.ReasoningTokens)
	require.Equal(t, int64(7000000), u.CostInUSDTicks)
}

func TestSSEParser_AnthropicMessages(t *testing.T) {
	sse := "" +
		"event: message_start\n" +
		"data: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"model\":\"grok-4.7-build\",\"usage\":{\"input_tokens\":120,\"cache_read_input_tokens\":800,\"cache_creation_input_tokens\":50,\"output_tokens\":1}}}\n\n" +
		"event: message_delta\n" +
		"data: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":60}}\n\n" +
		"event: message_stop\n" +
		"data: {\"type\":\"message_stop\"}\n\n"

	p := NewSSEParser(EndpointMessages)
	p.Feed([]byte(sse))
	p.Finish()

	require.True(t, p.HasValidUsage())
	u := p.Usage()
	require.Equal(t, "grok-4.7-build", u.CompletedModel)
	// Anthropic input_tokens is already uncached, must NOT subtract cache_read_input_tokens.
	require.Equal(t, 120, u.InputTokens)
	require.Equal(t, 800, u.CacheReadTokens)
	require.Equal(t, 50, u.CacheCreationTokens)
	require.Equal(t, 60, u.OutputTokens)
}

func TestParseNonStreamUsage(t *testing.T) {
	respJSON := []byte(`{
		"model": "grok-4.7-build",
		"usage": {
			"input_tokens": 1257,
			"input_tokens_details": {"cached_tokens": 1152},
			"output_tokens": 44,
			"output_tokens_details": {"reasoning_tokens": 43},
			"cost_in_usd_ticks": 10500000
		}
	}`)
	u := ParseNonStreamUsage(EndpointResponses, respJSON)
	require.True(t, u.HasUsage)
	require.Equal(t, "grok-4.7-build", u.CompletedModel)
	require.Equal(t, 105, u.InputTokens)
	require.Equal(t, 1152, u.CacheReadTokens)
	require.Equal(t, 44, u.OutputTokens)
	require.Equal(t, int64(10500000), u.CostInUSDTicks)

	chatJSON := []byte(`{
		"model": "grok-4.6",
		"usage": {
			"prompt_tokens": 200,
			"prompt_tokens_details": {"cached_tokens": 50},
			"completion_tokens": 30
		}
	}`)
	cu := ParseNonStreamUsage(EndpointChatCompletions, chatJSON)
	require.True(t, cu.HasUsage)
	require.Equal(t, "grok-4.6", cu.CompletedModel)
	require.Equal(t, 150, cu.InputTokens)
	require.Equal(t, 50, cu.CacheReadTokens)
	require.Equal(t, 30, cu.OutputTokens)

	msgJSON := []byte(`{
		"model": "grok-4.5",
		"usage": {
			"input_tokens": 80,
			"cache_read_input_tokens": 200,
			"cache_creation_input_tokens": 20,
			"output_tokens": 15
		}
	}`)
	mu := ParseNonStreamUsage(EndpointMessages, msgJSON)
	require.True(t, mu.HasUsage)
	require.Equal(t, "grok-4.5", mu.CompletedModel)
	require.Equal(t, 80, mu.InputTokens)
	require.Equal(t, 200, mu.CacheReadTokens)
	require.Equal(t, 20, mu.CacheCreationTokens)
	require.Equal(t, 15, mu.OutputTokens)
}

func TestExtractRequestMeta(t *testing.T) {
	m1 := ExtractRequestMeta([]byte(`{"model":"grok-4.7","stream":true,"reasoning":{"effort":"low"}}`))
	require.Equal(t, "grok-4.7", m1.Model)
	require.True(t, m1.Stream)
	require.Equal(t, "low", m1.ReasoningEffort)

	m2 := ExtractRequestMeta([]byte(`{"model":"grok-4.7-build-fast","stream":false,"reasoning_effort":"XHIGH"}`))
	require.Equal(t, "grok-4.7-build-fast", m2.Model)
	require.False(t, m2.Stream)
	require.Equal(t, "xhigh", m2.ReasoningEffort)
}
