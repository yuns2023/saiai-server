package antigravity

import (
	"bytes"
	"encoding/json"
	"math"
	"strings"
)

// MaxSSEEventBytes caps the buffered payload size of a single SSE event.
// Events larger than this limit are still passed through to the client,
// while parsing marks usagePossiblyIncomplete and drops the oversized buffer
// without doing any unstructured tail search (V2-B03).
const MaxSSEEventBytes = 4 << 20 // 4 MiB

// StreamUsageMetadata mirrors Cloud Code response.usageMetadata using
// *int64 pointers so absent fields are distinguishable from explicit zeros.
type StreamUsageMetadata struct {
	PromptTokenCount        *int64 `json:"promptTokenCount"`
	CandidatesTokenCount    *int64 `json:"candidatesTokenCount"`
	TotalTokenCount         *int64 `json:"totalTokenCount"`
	CachedContentTokenCount *int64 `json:"cachedContentTokenCount"`
	ThoughtsTokenCount      *int64 `json:"thoughtsTokenCount"`
}

// ComputedStreamUsage holds sanitized billing token counts derived from the
// last valid StreamUsageMetadata observed on an SSE stream.
type ComputedStreamUsage struct {
	InputTokens         int
	OutputTokens        int
	CacheReadTokens     int
	CacheExceededPrompt bool
	Overflow            bool
}

// HasBillableField reports whether at least one billable token field is
// present (TotalTokenCount alone is NOT sufficient per V2-B03).
func (m *StreamUsageMetadata) HasBillableField() bool {
	if m == nil {
		return false
	}
	return m.PromptTokenCount != nil ||
		m.CachedContentTokenCount != nil ||
		m.CandidatesTokenCount != nil ||
		m.ThoughtsTokenCount != nil
}

// HasNegative reports whether any known token counter is negative.
func (m *StreamUsageMetadata) HasNegative() bool {
	if m == nil {
		return false
	}
	for _, p := range []*int64{
		m.PromptTokenCount,
		m.CachedContentTokenCount,
		m.CandidatesTokenCount,
		m.ThoughtsTokenCount,
		m.TotalTokenCount,
	} {
		if p != nil && *p < 0 {
			return true
		}
	}
	return false
}

// ComputeStreamUsage applies I15 formulas with int64 overflow checks:
//
//	cached = max(0, cachedContentTokenCount)
//	input  = 0 if cached > prompt else prompt - cached
//	output = max(0, candidatesTokenCount) + max(0, thoughtsTokenCount)
func ComputeStreamUsage(m *StreamUsageMetadata) ComputedStreamUsage {
	if m == nil {
		return ComputedStreamUsage{}
	}
	var prompt, cached, candidates, thoughts int64
	if m.PromptTokenCount != nil && *m.PromptTokenCount > 0 {
		prompt = *m.PromptTokenCount
	}
	if m.CachedContentTokenCount != nil && *m.CachedContentTokenCount > 0 {
		cached = *m.CachedContentTokenCount
	}
	if m.CandidatesTokenCount != nil && *m.CandidatesTokenCount > 0 {
		candidates = *m.CandidatesTokenCount
	}
	if m.ThoughtsTokenCount != nil && *m.ThoughtsTokenCount > 0 {
		thoughts = *m.ThoughtsTokenCount
	}

	var out ComputedStreamUsage
	var input int64
	if cached > prompt {
		out.CacheExceededPrompt = true
		input = 0
	} else {
		input = prompt - cached
	}
	if thoughts > math.MaxInt64-candidates {
		out.Overflow = true
		return out
	}
	output := candidates + thoughts
	if input > int64(math.MaxInt) || output > int64(math.MaxInt) || cached > int64(math.MaxInt) {
		out.Overflow = true
		return out
	}
	out.InputTokens = int(input)
	out.OutputTokens = int(output)
	out.CacheReadTokens = int(cached)
	return out
}

type sseEnvelope struct {
	Response *struct {
		UsageMetadata *StreamUsageMetadata `json:"usageMetadata"`
		ModelVersion  string               `json:"modelVersion"`
	} `json:"response"`
	Error json.RawMessage `json:"error"`
}

// SSEParser incrementally parses SSE byte chunks (supporting LF, CRLF, CR,
// multi-line data:, comments, [DONE], and EOF-terminated trailing events).
type SSEParser struct {
	maxEventBytes int

	lineBuf       []byte
	lineOversized bool
	prevCR        bool

	eventData      []byte
	hasEventData   bool
	eventOversized bool

	lastUsage               *StreamUsageMetadata
	lastComputed            ComputedStreamUsage
	lastModelVersion        string
	sawDataEvent            bool
	sawErrorEvent           bool
	sawDone                 bool
	usagePossiblyIncomplete bool
	oversizedEventCount     int
	negativeUsageCount      int
	overflowUsageCount      int
	malformedEventCount     int
	cacheExceededPrompt     bool
}

// NewSSEParser constructs a parser with the default 4 MiB per-event cap.
func NewSSEParser() *SSEParser {
	return &SSEParser{maxEventBytes: MaxSSEEventBytes}
}

// NewSSEParserWithLimit constructs a parser with a custom per-event byte cap
// (primarily for unit tests).
func NewSSEParserWithLimit(maxEventBytes int) *SSEParser {
	if maxEventBytes <= 0 {
		maxEventBytes = MaxSSEEventBytes
	}
	return &SSEParser{maxEventBytes: maxEventBytes}
}

// Feed consumes an arbitrary chunk of raw SSE bytes. Callers should feed
// each chunk to the parser BEFORE writing it to the downstream client so
// final usage is preserved even if the downstream write fails (V2-B03).
// Returns true if this call observed the first SSE data event.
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

	// Blank line terminates the current SSE event.
	if len(line) == 0 {
		if p.hasEventData || p.eventOversized {
			p.dispatchEvent()
		}
		return
	}

	// Comment line (starts with ':').
	if line[0] == ':' {
		return
	}

	// Split field:value on first ':'.
	field := line
	var value []byte
	if idx := bytes.IndexByte(line, ':'); idx >= 0 {
		field = line[:idx]
		value = line[idx+1:]
		if len(value) > 0 && value[0] == ' ' {
			value = value[1:]
		}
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
	p.eventOversized = false
	p.hasEventData = false
	defer func() {
		p.eventData = p.eventData[:0]
	}()

	if oversized {
		// V2-B03: strictly forbid unstructured tail search for billing.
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

	var env sseEnvelope
	if err := json.Unmarshal(trimmed, &env); err != nil {
		p.malformedEventCount++
		return
	}

	if len(env.Error) > 0 && !bytes.Equal(bytes.TrimSpace(env.Error), []byte("null")) {
		p.sawErrorEvent = true
	}

	if env.Response == nil {
		return
	}
	if mv := strings.TrimSpace(env.Response.ModelVersion); mv != "" {
		p.lastModelVersion = mv
	}
	meta := env.Response.UsageMetadata
	if meta == nil {
		return
	}
	if meta.HasNegative() {
		p.negativeUsageCount++
		p.usagePossiblyIncomplete = true
		return
	}
	if !meta.HasBillableField() {
		return
	}
	computed := ComputeStreamUsage(meta)
	if computed.Overflow {
		p.overflowUsageCount++
		p.usagePossiblyIncomplete = true
		return
	}
	if computed.CacheExceededPrompt {
		p.cacheExceededPrompt = true
	}
	cloned := *meta
	p.lastUsage = &cloned
	p.lastComputed = computed
}

// HasValidUsage reports whether at least one valid billable usageMetadata was observed.
func (p *SSEParser) HasValidUsage() bool {
	return p != nil && p.lastUsage != nil
}

// Usage returns the computed billing token counts from the last valid usageMetadata.
func (p *SSEParser) Usage() ComputedStreamUsage {
	if p == nil {
		return ComputedStreamUsage{}
	}
	return p.lastComputed
}

// LastUsageMetadata returns a copy of the last valid StreamUsageMetadata (or nil).
func (p *SSEParser) LastUsageMetadata() *StreamUsageMetadata {
	if p == nil || p.lastUsage == nil {
		return nil
	}
	cp := *p.lastUsage
	return &cp
}

// LastModelVersion returns the latest non-empty response.modelVersion seen.
func (p *SSEParser) LastModelVersion() string {
	if p == nil {
		return ""
	}
	return p.lastModelVersion
}

// SawDataEvent reports whether at least one non-empty non-[DONE] data event was seen.
func (p *SSEParser) SawDataEvent() bool {
	return p != nil && p.sawDataEvent
}

// SawErrorEvent reports whether an SSE frame carried a non-null error field.
func (p *SSEParser) SawErrorEvent() bool {
	return p != nil && p.sawErrorEvent
}

// SawDone reports whether a [DONE] sentinel event was observed.
func (p *SSEParser) SawDone() bool {
	return p != nil && p.sawDone
}

// UsagePossiblyIncomplete reports whether an oversized, negative, or overflowing
// frame may have caused usage to be incomplete.
func (p *SSEParser) UsagePossiblyIncomplete() bool {
	return p != nil && p.usagePossiblyIncomplete
}

// CacheExceededPrompt reports whether any valid frame had cachedContentTokenCount > promptTokenCount.
func (p *SSEParser) CacheExceededPrompt() bool {
	return p != nil && p.cacheExceededPrompt
}

// OversizedEventCount returns the number of events dropped for exceeding the buffer cap.
func (p *SSEParser) OversizedEventCount() int {
	if p == nil {
		return 0
	}
	return p.oversizedEventCount
}

// NegativeUsageCount returns the number of usage frames rejected for negative counters.
func (p *SSEParser) NegativeUsageCount() int {
	if p == nil {
		return 0
	}
	return p.negativeUsageCount
}

// OverflowUsageCount returns the number of usage frames rejected for integer overflow.
func (p *SSEParser) OverflowUsageCount() int {
	if p == nil {
		return 0
	}
	return p.overflowUsageCount
}
