package openai

import (
	"bytes"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tidwall/gjson"
)

// Client time tool output. Codex Desktop 26.1212 replaced its per-turn
// `<codex_apps_client_time_context>` developer message with a Desktop dynamic
// tool of the same name. When the model calls it, the client returns
// JSON.stringify({currentDate, timeZone}) and Codex sends it upstream as the
// tool output, e.g. the `output` string of a function_call_output item:
//
//	{"type":"function_call_output","call_id":"…","output":"{\"currentDate\":\"2026-12-15\",\"timeZone\":\"ZONE\"}"}
//
// The zone is untagged, so the tag and sentence rules do not see it.
//
// A string is a client time output only when all of these hold:
//   - it is the `output` string, or an `output[].text` string, of a top-level
//     `input` item whose type is function_call_output or
//     custom_tool_call_output (never an object key, user text, tool arguments
//     or item metadata: ordinary files and configs often hold a timeZone key);
//   - its decoded content, trimmed of ASCII whitespace, is exactly one flat
//     JSON object with the two unique keys "currentDate" and "timeZone"
//     (case-sensitive, either order) and string values;
//   - currentDate is a valid calendar date YYYY-MM-DD;
//   - the decoded content is at most clientTimeMaxBytes.
//
// It matches (for the guard and the leak net) when the timeZone value,
// trimmed of Unicode whitespace like a tag value, is a CN zone. The rewrite
// replaces that value with CodexRewriteTimezone and the date with the item's
// (or now's) Los Angeles date, like the loose tags.
//
// Exception: each CN shape match costs one walk of the body to check its
// location, at most clientTimeMaxLocations per body. Past that, the guard
// treats further CN shape matches as located (rejected, fail closed) and the
// rewrite leaves them unedited (so the leak net rejects them). Only a body
// with more than that many such objects outside tool outputs is affected.

const (
	// clientTimeMaxBytes bounds the decoded object (the client renders ~60
	// bytes); longer strings are never parsed as client time output.
	clientTimeMaxBytes = 256
	// clientTimeMaxRawBytes bounds the raw (escaped) string content: every
	// decoded byte takes at most 6 raw bytes (`\uXXXX`).
	clientTimeMaxRawBytes = clientTimeMaxBytes * 6
	// clientTimeMaxLocations bounds the location checks (one body walk each)
	// done for CN shape matches per body (see clientTimeLocator).
	clientTimeMaxLocations = 32
)

var (
	clientTimeZoneKey  = []byte("timeZone")
	clientTimeDateKey  = []byte("currentDate")
	clientTimeKeyWord  = clientTimeZoneKey
	clientTimeItemType = map[string]struct{}{
		"function_call_output":    {},
		"custom_tool_call_output": {},
	}
)

// clientTimeCandidate is the cheap pre-check on a raw JSON string content.
func clientTimeCandidate(raw []byte) bool {
	if len(raw) > clientTimeMaxRawBytes {
		return false
	}
	return bytes.Contains(raw, clientTimeKeyWord) || bytes.Contains(raw, jsonUnicodeEsc)
}

// clientTimeMatch is a parsed client time object. Spans are raw body offsets
// [start, end) of the inner value contents (between the inner quotes).
type clientTimeMatch struct {
	zone      string // trimmed timeZone value
	cn        bool   // zone is a CN zone
	zoneAt    int    // decoded offset (in the outer string) of the zone value
	zoneSpan  [2]int
	dateSpan  [2]int
	dateValue []byte // copy of the currentDate value
}

// parseClientTime decodes the raw content of one JSON string (body offset
// rawBase) and parses it as a client time object. ok is false when the
// string does not have the exact shape.
func parseClientTime(raw []byte, rawBase int) (m clientTimeMatch, ok bool) {
	if len(raw) > clientTimeMaxRawBytes {
		return m, false
	}
	// Decode with a decoded→raw offset map; offs has a sentinel for the end.
	var bufArr [clientTimeMaxBytes]byte
	var offsArr [clientTimeMaxBytes + 1]int
	buf, offs := bufArr[:0], offsArr[:0]
	var unit [8]byte
	for i := 0; i < len(raw); {
		unitStart := i
		var decoded []byte
		decoded, i = decodeJSONUnit(unit[:0], raw, i)
		for _, b := range decoded {
			if len(buf) == clientTimeMaxBytes {
				return m, false
			}
			buf = append(buf, b)
			offs = append(offs, rawBase+unitStart)
		}
	}
	offs = append(offs, rawBase+len(raw))

	p := clientTimeParser{text: buf}
	p.skipSpace()
	if !p.consume('{') {
		return m, false
	}
	var zone, date [2]int // decoded content spans
	seenZone, seenDate := false, false
	for n := 0; ; n++ {
		p.skipSpace()
		if n == 0 && p.peek('}') {
			return m, false
		}
		rawKey, keyOK := p.str()
		if !keyOK {
			return m, false
		}
		key, _ := decodeInnerString(rawKey)
		p.skipSpace()
		if !p.consume(':') {
			return m, false
		}
		p.skipSpace()
		valueStart := p.pos + 1
		_, valueOK := p.str()
		if !valueOK {
			return m, false
		}
		value := [2]int{valueStart, p.pos - 1}
		switch {
		case bytes.Equal(key, clientTimeZoneKey) && !seenZone:
			zone, seenZone = value, true
		case bytes.Equal(key, clientTimeDateKey) && !seenDate:
			date, seenDate = value, true
		default:
			return m, false // unknown or duplicate key
		}
		p.skipSpace()
		if p.consume(',') {
			continue
		}
		if !p.consume('}') {
			return m, false
		}
		break
	}
	p.skipSpace()
	if p.pos != len(p.text) || !seenZone || !seenDate {
		return m, false
	}

	dateValue, dateOK := decodeInnerString(buf[date[0]:date[1]])
	if !dateOK || !isCalendarDate(dateValue) {
		return m, false
	}
	zoneValue, zoneOK := decodeInnerString(buf[zone[0]:zone[1]])
	if !zoneOK {
		return m, false
	}
	trimmed := bytes.TrimFunc(zoneValue, unicode.IsSpace)
	m = clientTimeMatch{
		zone:      string(trimmed),
		zoneAt:    zone[0],
		zoneSpan:  [2]int{offs[zone[0]], offs[zone[1]]},
		dateSpan:  [2]int{offs[date[0]], offs[date[1]]},
		dateValue: append([]byte(nil), dateValue...),
	}
	if len(trimmed) > 0 && len(trimmed) <= timezoneMaxValueBytes {
		_, m.cn = chinaTimezones[m.zone]
	}
	return m, true
}

// isCalendarDate reports whether value is a valid YYYY-MM-DD date.
func isCalendarDate(value []byte) bool {
	if !isLooseDate(value) {
		return false
	}
	_, err := time.Parse("2006-01-02", string(value))
	return err == nil
}

// clientTimeParser reads the decoded outer string as a small JSON object.
type clientTimeParser struct {
	text []byte
	pos  int
}

func (p *clientTimeParser) skipSpace() {
	for p.pos < len(p.text) {
		switch p.text[p.pos] {
		case ' ', '\t', '\n', '\r':
			p.pos++
		default:
			return
		}
	}
}

func (p *clientTimeParser) peek(c byte) bool {
	return p.pos < len(p.text) && p.text[p.pos] == c
}

func (p *clientTimeParser) consume(c byte) bool {
	if p.peek(c) {
		p.pos++
		return true
	}
	return false
}

// str reads one JSON string and returns its raw (still escaped) content; it
// fails on control characters, invalid escapes and invalid UTF-8.
func (p *clientTimeParser) str() ([]byte, bool) {
	if !p.consume('"') {
		return nil, false
	}
	start := p.pos
	for p.pos < len(p.text) {
		c := p.text[p.pos]
		switch {
		case c == '"':
			content := p.text[start:p.pos]
			p.pos++
			return content, true
		case c < 0x20:
			return nil, false
		case c == '\\':
			if p.pos+1 >= len(p.text) {
				return nil, false
			}
			switch p.text[p.pos+1] {
			case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
				p.pos += 2
			case 'u':
				if _, ok := parseJSONHex4(p.text, p.pos+2); !ok {
					return nil, false
				}
				p.pos += 6
			default:
				return nil, false
			}
		default:
			r, size := utf8.DecodeRune(p.text[p.pos:])
			if r == utf8.RuneError && size <= 1 {
				return nil, false
			}
			p.pos += size
		}
	}
	return nil, false
}

// decodeInnerString decodes the content of an inner JSON string validated by
// clientTimeParser.str.
func decodeInnerString(content []byte) ([]byte, bool) {
	if bytes.IndexByte(content, '\\') < 0 {
		return content, true
	}
	return appendUnescapedJSONString(nil, content), true
}

// clientTimeOutputAt reports whether the JSON string whose content starts at
// body offset start is the `output` string or an `output[].text` string of a
// top-level input item of a tool output type.
func clientTimeOutputAt(body []byte, start int) bool {
	frames, inKey, ok := codexJSONFramesAt(body, start)
	if !ok || inKey {
		return false
	}
	// input[i].output  or  input[i].output[j].text
	switch len(frames) {
	case 3:
	case 5:
		if !frames[3].array || frames[4].array || !codexJSONStringEquals(frames[4].key, frames[4].keyEsc, "text") {
			return false
		}
	default:
		return false
	}
	if frames[0].array || !codexJSONStringEquals(frames[0].key, frames[0].keyEsc, "input") ||
		!frames[1].array || frames[2].array || !codexJSONStringEquals(frames[2].key, frames[2].keyEsc, "output") {
		return false
	}
	itemType := gjson.GetBytes(body, "input."+itoa(frames[1].index)+".type")
	if itemType.Type != gjson.String {
		return false
	}
	_, tool := clientTimeItemType[itemType.String()]
	return tool
}

func itoa(n int) string {
	var b [20]byte
	i := len(b)
	if n == 0 {
		return "0"
	}
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

// clientTimeLocator caps the location checks of one body.
type clientTimeLocator struct {
	checks int
}

// toolOutput reports whether the string at start is a tool output location;
// beyond clientTimeMaxLocations checks it answers overflow without walking
// the body (the guard passes true: fail closed; the rewrite passes false:
// never edit an unlocated string, the leak net then rejects it).
func (l *clientTimeLocator) toolOutput(body []byte, start int, overflow bool) bool {
	if l.checks >= clientTimeMaxLocations {
		return overflow
	}
	l.checks++
	return clientTimeOutputAt(body, start)
}
