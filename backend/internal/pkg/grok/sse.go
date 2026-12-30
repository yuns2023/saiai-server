package grok

import (
	"bytes"
	"encoding/json"
	"math"
	"strings"
)

// EndpointKind identifies which Grok inference protocol an endpoint speaks.
type EndpointKind int

const (
	EndpointResponses EndpointKind = iota
	EndpointChatCompletions
	EndpointMessages
)

// RequestMeta captures lightweight metadata extracted from an inference request body.
type RequestMeta struct {
	Model           string
	Stream          bool
	ReasoningEffort string
}

// ExtractRequestMeta parses model, stream flag, and reasoning effort from a
// Grok inference request JSON body (Responses, Chat Completions, or Messages).
func ExtractRequestMeta(body []byte) RequestMeta {
	if len(body) == 0 {
		return RequestMeta{}
	}
	var payload struct {
		Model           string `json:"model"`
		Stream          bool   `json:"stream"`
		ReasoningEffort string `json:"reasoning_effort"`
		Reasoning       *struct {
			Effort string `json:"effort"`
		} `json:"reasoning"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return RequestMeta{}
	}
	effort := strings.ToLower(strings.TrimSpace(payload.ReasoningEffort))
	if effort == "" && payload.Reasoning != nil {
		effort = strings.ToLower(strings.TrimSpace(payload.Reasoning.Effort))
	}
	if HasControlChar(effort) {
		effort = ""
	}
	if len(effort) > 20 {
		effort = effort[:20]
	}
	return RequestMeta{
		Model:           strings.TrimSpace(payload.Model),
		Stream:          payload.Stream,
		ReasoningEffort: effort,
	}
}

// Usage holds normalized, billing-ready usage extracted from a Grok SSE stream
// or non-streaming JSON response.
//
// InputTokens is ALWAYS the uncached input token count:
//   - For OpenAI Responses & Chat Completions (where input_tokens / prompt_tokens
//     INCLUDES cached_tokens), InputTokens = max(0, total_input - cached_tokens).
//   - For Anthropic Messages (where input_tokens is already uncached),
//     InputTokens = input_tokens directly.
type Usage struct {
	InputTokens         int
	OutputTokens        int
	CacheReadTokens     int
	CacheCreationTokens int
	ReasoningTokens     int
	CostInUSDTicks      int64
	CompletedModel      string
	HasUsage            bool
	CacheExceededInput  bool
	Overflow            bool
}

// responsesUsagePayload mirrors OpenAI Responses usage JSON.
type responsesUsagePayload struct {
	InputTokens        *int64 `json:"input_tokens"`
	OutputTokens       *int64 `json:"output_tokens"`
	TotalTokens        *int64 `json:"total_tokens"`
	CostInUSDTicks     *int64 `json:"cost_in_usd_ticks"`
	InputTokensDetails *struct {
		CachedTokens *int64 `json:"cached_tokens"`
	} `json:"input_tokens_details"`
	OutputTokensDetails *struct {
		ReasoningTokens *int64 `json:"reasoning_tokens"`
	} `json:"output_tokens_details"`
}

// chatUsagePayload mirrors OpenAI Chat Completions usage JSON.
type chatUsagePayload struct {
	PromptTokens        *int64 `json:"prompt_tokens"`
	CompletionTokens    *int64 `json:"completion_tokens"`
	TotalTokens         *int64 `json:"total_tokens"`
	CostInUSDTicks      *int64 `json:"cost_in_usd_ticks"`
	PromptTokensDetails *struct {
		CachedTokens *int64 `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
	CompletionTokensDetails *struct {
		ReasoningTokens *int64 `json:"reasoning_tokens"`
	} `json:"completion_tokens_details"`
}

// messagesUsagePayload mirrors Anthropic Messages usage JSON.
type messagesUsagePayload struct {
	InputTokens              *int64 `json:"input_tokens"`
	OutputTokens             *int64 `json:"output_tokens"`
	CacheReadInputTokens     *int64 `json:"cache_read_input_tokens"`
	CacheCreationInputTokens *int64 `json:"cache_creation_input_tokens"`
	CostInUSDTicks           *int64 `json:"cost_in_usd_ticks"`
}

func computeOpenAIStyleUsage(totalIn, cached, out, reasoning, ticks *int64) (Usage, bool) {
	if totalIn == nil && cached == nil && out == nil {
		return Usage{}, false
	}
	for _, p := range []*int64{totalIn, cached, out, reasoning, ticks} {
		if p != nil && *p < 0 {
			return Usage{}, false
		}
	}
	var inVal, cachedVal, outVal, reasoningVal, ticksVal int64
	if totalIn != nil {
		inVal = *totalIn
	}
	if cached != nil {
		cachedVal = *cached
	}
	if out != nil {
		outVal = *out
	}
	if reasoning != nil {
		reasoningVal = *reasoning
	}
	if ticks != nil {
		ticksVal = *ticks
	}

	var u Usage
	var uncached int64
	if cachedVal > inVal {
		u.CacheExceededInput = true
		uncached = 0
	} else {
		uncached = inVal - cachedVal
	}
	if uncached > int64(math.MaxInt) || cachedVal > int64(math.MaxInt) || outVal > int64(math.MaxInt) || reasoningVal > int64(math.MaxInt) {
		u.Overflow = true
		return u, false
	}
	u.InputTokens = int(uncached)
	u.CacheReadTokens = int(cachedVal)
	u.OutputTokens = int(outVal)
	u.ReasoningTokens = int(reasoningVal)
	u.CostInUSDTicks = ticksVal
	u.HasUsage = true
	return u, true
}

func computeResponsesUsage(p *responsesUsagePayload) (Usage, bool) {
	if p == nil {
		return Usage{}, false
	}
	var cached, reasoning *int64
	if p.InputTokensDetails != nil {
		cached = p.InputTokensDetails.CachedTokens
	}
	if p.OutputTokensDetails != nil {
		reasoning = p.OutputTokensDetails.ReasoningTokens
	}
	return computeOpenAIStyleUsage(p.InputTokens, cached, p.OutputTokens, reasoning, p.CostInUSDTicks)
}

func computeChatUsage(p *chatUsagePayload) (Usage, bool) {
	if p == nil {
		return Usage{}, false
	}
	var cached, reasoning *int64
	if p.PromptTokensDetails != nil {
		cached = p.PromptTokensDetails.CachedTokens
	}
	if p.CompletionTokensDetails != nil {
		reasoning = p.CompletionTokensDetails.ReasoningTokens
	}
	return computeOpenAIStyleUsage(p.PromptTokens, cached, p.CompletionTokens, reasoning, p.CostInUSDTicks)
}

func mergeMessagesUsage(dst *Usage, p *messagesUsagePayload) bool {
	if dst == nil || p == nil {
		return false
	}
	if p.InputTokens == nil && p.OutputTokens == nil && p.CacheReadInputTokens == nil && p.CacheCreationInputTokens == nil {
		return false
	}
	for _, ptr := range []*int64{p.InputTokens, p.OutputTokens, p.CacheReadInputTokens, p.CacheCreationInputTokens, p.CostInUSDTicks} {
		if ptr != nil && *ptr < 0 {
			return false
		}
		if ptr != nil && *ptr > int64(math.MaxInt) {
			dst.Overflow = true
			return false
		}
	}
	if p.InputTokens != nil {
		dst.InputTokens = int(*p.InputTokens)
	}
	if p.OutputTokens != nil {
		dst.OutputTokens = int(*p.OutputTokens)
	}
	if p.CacheReadInputTokens != nil {
		dst.CacheReadTokens = int(*p.CacheReadInputTokens)
	}
	if p.CacheCreationInputTokens != nil {
		dst.CacheCreationTokens = int(*p.CacheCreationInputTokens)
	}
	if p.CostInUSDTicks != nil {
		dst.CostInUSDTicks = *p.CostInUSDTicks
	}
	dst.HasUsage = true
	return true
}

// ParseNonStreamUsage extracts Usage from a non-streaming JSON response body.
func ParseNonStreamUsage(endpoint EndpointKind, body []byte) Usage {
	if len(body) == 0 {
		return Usage{}
	}
	switch endpoint {
	case EndpointResponses:
		var env struct {
			Model string                 `json:"model"`
			Usage *responsesUsagePayload `json:"usage"`
		}
		if err := json.Unmarshal(body, &env); err != nil {
			return Usage{}
		}
		u, ok := computeResponsesUsage(env.Usage)
		if !ok {
			u.CompletedModel = strings.TrimSpace(env.Model)
			return u
		}
		u.CompletedModel = strings.TrimSpace(env.Model)
		return u

	case EndpointChatCompletions:
		var env struct {
			Model string            `json:"model"`
			Usage *chatUsagePayload `json:"usage"`
		}
		if err := json.Unmarshal(body, &env); err != nil {
			return Usage{}
		}
		u, ok := computeChatUsage(env.Usage)
		if !ok {
			u.CompletedModel = strings.TrimSpace(env.Model)
			return u
		}
		u.CompletedModel = strings.TrimSpace(env.Model)
		return u

	case EndpointMessages:
		var env struct {
			Model string                `json:"model"`
			Usage *messagesUsagePayload `json:"usage"`
		}
		if err := json.Unmarshal(body, &env); err != nil {
			return Usage{}
		}
		u := Usage{CompletedModel: strings.TrimSpace(env.Model)}
		mergeMessagesUsage(&u, env.Usage)
		return u

	default:
		return Usage{}
	}
}

// SSEParser incrementally parses Grok SSE streams for Responses, Chat Completions,
// and Anthropic Messages endpoints.
type SSEParser struct {
	endpoint      EndpointKind
	maxEventBytes int

	lineBuf       []byte
	lineOversized bool
	prevCR        bool

	eventName      string
	eventData      []byte
	hasEventData   bool
	eventOversized bool

	usage                   Usage
	sawCompletedUsage       bool
	sawDataEvent            bool
	sawDone                 bool
	usagePossiblyIncomplete bool
	oversizedEventCount     int
	malformedEventCount     int
}

// NewSSEParser constructs an SSEParser for the given Grok endpoint kind.
func NewSSEParser(endpoint EndpointKind) *SSEParser {
	return &SSEParser{
		endpoint:      endpoint,
		maxEventBytes: MaxSSEEventBytes,
	}
}

// NewSSEParserWithLimit constructs an SSEParser with a custom per-event byte cap.
func NewSSEParserWithLimit(endpoint EndpointKind, maxEventBytes int) *SSEParser {
	if maxEventBytes <= 0 {
		maxEventBytes = MaxSSEEventBytes
	}
	return &SSEParser{
		endpoint:      endpoint,
		maxEventBytes: maxEventBytes,
	}
}

// Feed consumes an arbitrary chunk of raw SSE bytes. Callers should feed each
// chunk BEFORE writing it to the downstream client so usage is preserved even
// if the downstream write fails. Returns true on the first non-empty data event.
func (p *SSEParser) Feed(chunk []byte) (sawFirstData bool) {
	if p == nil || len(chunk) == 0 {
		return false
	}
	hadData := p.sawDataEvent
	for _, b := range chunk {
		if p.prevCR {
			p.prevCR = false
			if b == '\n' {
				continue
			}
		}
		if b == '\r' {
			p.processLine()
			p.prevCR = true
			continue
		}
		if b == '\n' {
			p.processLine()
			continue
		}
		if p.lineOversized {
			continue
		}
		if len(p.lineBuf) >= p.maxEventBytes {
			p.lineOversized = true
			p.lineBuf = p.lineBuf[:0]
			p.markEventOversized()
			continue
		}
		p.lineBuf = append(p.lineBuf, b)
	}
	return !hadData && p.sawDataEvent
}

// Finish flushes any trailing line/event at EOF.
func (p *SSEParser) Finish() {
	if p == nil {
		return
	}
	if len(p.lineBuf) > 0 || p.lineOversized {
		p.processLine()
	}
	if p.hasEventData || p.eventOversized {
		p.dispatchEvent()
	}
	p.prevCR = false
}

func (p *SSEParser) markEventOversized() {
	if !p.eventOversized {
		p.oversizedEventCount++
	}
	p.eventOversized = true
	p.usagePossiblyIncomplete = true
	p.eventData = p.eventData[:0]
}

func (p *SSEParser) processLine() {
	oversizedLine := p.lineOversized
	p.lineOversized = false

	if oversizedLine {
		p.lineBuf = p.lineBuf[:0]
		p.markEventOversized()
		return
	}

	line := p.lineBuf
	p.lineBuf = p.lineBuf[:0]

	if len(line) == 0 {
		if p.hasEventData || p.eventOversized {
			p.dispatchEvent()
		} else {
			p.eventName = ""
		}
		return
	}

	if line[0] == ':' {
		return
	}

	field := line
	var value []byte
	if idx := bytes.IndexByte(line, ':'); idx >= 0 {
		field = line[:idx]
		value = line[idx+1:]
		if len(value) > 0 && value[0] == ' ' {
			value = value[1:]
		}
	}

	if bytes.Equal(field, []byte("event")) {
		p.eventName = strings.TrimSpace(string(value))
		return
	}
	if !bytes.Equal(field, []byte("data")) {
		return
	}

	p.hasEventData = true
	if p.eventOversized {
		return
	}
	sep := 0
	if len(p.eventData) > 0 {
		sep = 1
	}
	if len(p.eventData)+sep+len(value) > p.maxEventBytes {
		p.markEventOversized()
		return
	}
	if sep == 1 {
		p.eventData = append(p.eventData, '\n')
	}
	p.eventData = append(p.eventData, value...)
}

func (p *SSEParser) dispatchEvent() {
	oversized := p.eventOversized
	data := p.eventData
	evName := p.eventName
	p.eventOversized = false
	p.hasEventData = false
	p.eventName = ""
	defer func() {
		p.eventData = p.eventData[:0]
	}()

	if oversized {
		return
	}

	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return
	}
	if bytes.Equal(trimmed, []byte("[DONE]")) {
		p.sawDone = true
		return
	}

	p.sawDataEvent = true

	switch p.endpoint {
	case EndpointResponses:
		p.parseResponsesEvent(evName, trimmed)
	case EndpointChatCompletions:
		p.parseChatCompletionsEvent(trimmed)
	case EndpointMessages:
		p.parseMessagesEvent(evName, trimmed)
	}
}

func (p *SSEParser) parseResponsesEvent(evName string, data []byte) {
	var env struct {
		Type     string `json:"type"`
		Response *struct {
			Model string                 `json:"model"`
			Usage *responsesUsagePayload `json:"usage"`
		} `json:"response"`
	}
	if err := json.Unmarshal(data, &env); err != nil {
		p.malformedEventCount++
		return
	}
	if env.Response == nil {
		return
	}
	if m := strings.TrimSpace(env.Response.Model); m != "" {
		p.usage.CompletedModel = m
	}
	if env.Response.Usage == nil {
		return
	}
	eventType := env.Type
	if eventType == "" {
		eventType = evName
	}
	// Once response.completed usage has been recorded, ignore non-completed frames.
	if p.sawCompletedUsage && eventType != "response.completed" {
		return
	}
	computed, ok := computeResponsesUsage(env.Response.Usage)
	if !ok {
		p.usagePossiblyIncomplete = true
		return
	}
	if m := strings.TrimSpace(env.Response.Model); m != "" {
		computed.CompletedModel = m
	} else {
		computed.CompletedModel = p.usage.CompletedModel
	}
	p.usage = computed
	if eventType == "response.completed" {
		p.sawCompletedUsage = true
	}
}

func (p *SSEParser) parseChatCompletionsEvent(data []byte) {
	var env struct {
		Model string            `json:"model"`
		Usage *chatUsagePayload `json:"usage"`
	}
	if err := json.Unmarshal(data, &env); err != nil {
		p.malformedEventCount++
		return
	}
	if m := strings.TrimSpace(env.Model); m != "" {
		p.usage.CompletedModel = m
	}
	if env.Usage == nil {
		return
	}
	computed, ok := computeChatUsage(env.Usage)
	if !ok {
		p.usagePossiblyIncomplete = true
		return
	}
	if m := strings.TrimSpace(env.Model); m != "" {
		computed.CompletedModel = m
	} else {
		computed.CompletedModel = p.usage.CompletedModel
	}
	p.usage = computed
}

func (p *SSEParser) parseMessagesEvent(evName string, data []byte) {
	var env struct {
		Type    string `json:"type"`
		Message *struct {
			Model string                `json:"model"`
			Usage *messagesUsagePayload `json:"usage"`
		} `json:"message"`
		Usage *messagesUsagePayload `json:"usage"`
	}
	if err := json.Unmarshal(data, &env); err != nil {
		p.malformedEventCount++
		return
	}
	eventType := env.Type
	if eventType == "" {
		eventType = evName
	}
	switch eventType {
	case "message_start":
		if env.Message != nil {
			if m := strings.TrimSpace(env.Message.Model); m != "" {
				p.usage.CompletedModel = m
			}
			if env.Message.Usage != nil {
				if !mergeMessagesUsage(&p.usage, env.Message.Usage) {
					p.usagePossiblyIncomplete = true
				}
			}
		}
	case "message_delta":
		if env.Usage != nil {
			if !mergeMessagesUsage(&p.usage, env.Usage) {
				p.usagePossiblyIncomplete = true
			}
		}
	default:
		if env.Message != nil {
			if m := strings.TrimSpace(env.Message.Model); m != "" {
				p.usage.CompletedModel = m
			}
			if env.Message.Usage != nil {
				mergeMessagesUsage(&p.usage, env.Message.Usage)
			}
		}
		if env.Usage != nil {
			mergeMessagesUsage(&p.usage, env.Usage)
		}
	}
}

// HasValidUsage reports whether valid usage was parsed from the stream.
func (p *SSEParser) HasValidUsage() bool {
	return p != nil && p.usage.HasUsage
}

// Usage returns the parsed Usage snapshot.
func (p *SSEParser) Usage() Usage {
	if p == nil {
		return Usage{}
	}
	return p.usage
}

// SawDataEvent reports whether at least one non-empty non-[DONE] data event was observed.
func (p *SSEParser) SawDataEvent() bool {
	return p != nil && p.sawDataEvent
}

// SawDone reports whether [DONE] was observed.
func (p *SSEParser) SawDone() bool {
	return p != nil && p.sawDone
}

// UsagePossiblyIncomplete reports whether an oversized or invalid frame was seen.
func (p *SSEParser) UsagePossiblyIncomplete() bool {
	return p != nil && p.usagePossiblyIncomplete
}

// OversizedEventCount returns how many SSE events exceeded maxEventBytes.
func (p *SSEParser) OversizedEventCount() int {
	if p == nil {
		return 0
	}
	return p.oversizedEventCount
}
