package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode"

	"github.com/Wei-Shaw/sub2api/internal/pkg/claudebilling"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const (
	claudeEnvironmentHeading = "# Environment"
	claudeRuntimeHeading     = "# Runtime Context"
	claudeRuntimeIntro       = "This session is running with these runtime details"
)

var claudeEnvironmentFieldTemplates = map[string]string{
	"Primary working directory": "Active working folder is %s",
	"Is a git repository":       "Git repository status is %s",
	"Platform":                  "Runtime platform is %s",
	"Shell":                     "Command shell is %s",
	"OS Version":                "Operating system build is %s",
}

type claudeEnvironmentLine struct {
	body string
	eol  string
}

// rewriteClaudeEnvironmentBlock rewrites only the first # Environment section
// in one system text block. Values are preserved; only the heading and labels
// are changed.
func rewriteClaudeEnvironmentBlock(text string) (string, bool) {
	if !strings.Contains(text, claudeEnvironmentHeading) {
		return text, false
	}
	lines := splitClaudeEnvironmentLines(text)
	start, end := findClaudeEnvironmentSection(lines)
	if start < 0 {
		return text, false
	}

	changed := false
	lines[start].body = claudeRuntimeHeading
	changed = true

	for i := start + 1; i < end; i++ {
		next, ok := rewriteClaudeEnvironmentLine(lines[i].body)
		if ok && next != lines[i].body {
			lines[i].body = next
			changed = true
		}
	}

	if !changed {
		return text, false
	}
	return joinClaudeEnvironmentLines(lines), true
}

// removeClaudeEnvironmentBlock removes only the first # Environment section
// in one system text block, ending immediately before the next Markdown
// heading at the same level.
func removeClaudeEnvironmentBlock(text string) (string, bool) {
	if !strings.Contains(text, claudeEnvironmentHeading) {
		return text, false
	}
	lines := splitClaudeEnvironmentLines(text)
	start, end := findClaudeEnvironmentSection(lines)
	if start < 0 {
		return text, false
	}
	lines = append(lines[:start], lines[end:]...)
	return joinClaudeEnvironmentLines(lines), true
}

// findClaudeEnvironmentSection returns the line range of the first
// "# Environment" section: from its heading line up to (not including) the
// next Markdown heading line. The device platform reader
// (scanClaudeEnvironmentSection) uses the same boundaries.
func findClaudeEnvironmentSection(lines []claudeEnvironmentLine) (int, int) {
	start := -1
	for i := range lines {
		if isClaudeEnvironmentHeadingLine(lines[i].body) {
			start = i
			break
		}
	}
	if start < 0 {
		return -1, -1
	}

	end := len(lines)
	for i := start + 1; i < len(lines); i++ {
		if isClaudeEnvironmentSectionEnd(lines[i].body) {
			end = i
			break
		}
	}
	return start, end
}

// isClaudeEnvironmentHeadingLine reports the "# Environment" heading line
// (surrounding blanks allowed; over-long lines never match).
func isClaudeEnvironmentHeadingLine(line string) bool {
	return len(line) <= claudeDevicePlatformMaxLineBytes && strings.TrimSpace(line) == claudeEnvironmentHeading
}

// isClaudeEnvironmentSectionEnd reports a Markdown heading line (any level)
// that ends the environment section.
func isClaudeEnvironmentSectionEnd(line string) bool {
	// Same whitespace rule as the heading match (TrimSpace), so a heading
	// line always ends the previous section.
	return strings.HasPrefix(strings.TrimLeftFunc(line, unicode.IsSpace), "#")
}

// nextClaudeEnvironmentLine splits off the first line of text. Line
// terminators are "\r\n", "\n" and a lone "\r" (the same for the reader and
// the rewrite).
func nextClaudeEnvironmentLine(text string) (body, eol, rest string) {
	index := strings.IndexAny(text, "\r\n")
	if index < 0 {
		return text, "", ""
	}
	next := index + 1
	if text[index] == '\r' && next < len(text) && text[next] == '\n' {
		next++
	}
	return text[:index], text[index:next], text[next:]
}

type claudeEnvironmentSystemEdit struct {
	index  int
	text   string
	remove bool
}

// applyClaudeEnvironmentModeInBody transforms the environment section
// wherever Claude Code puts it: the top-level system field (older releases)
// and every role "system" entry of messages (current releases append one
// after each user turn).
func applyClaudeEnvironmentModeInBody(body []byte, mode string) ([]byte, bool) {
	if mode != ClaudeEnvironmentModeRemove && mode != ClaudeEnvironmentModeRewrite {
		return body, false
	}
	out, systemChanged := applyClaudeEnvironmentModeInSystem(body, mode)
	out, messagesChanged := applyClaudeEnvironmentModeInMessages(out, mode)
	return out, systemChanged || messagesChanged
}

// applyClaudeEnvironmentModeInSystem transforms the first section of every
// text value of the top-level system field (older Claude Code releases).
// It deliberately does not depend on a fixed block index because Claude
// Code may move the environment block between releases. remove mode may
// drop a system block that becomes empty (system blocks are not messages).
func applyClaudeEnvironmentModeInSystem(body []byte, mode string) ([]byte, bool) {
	transform := rewriteClaudeEnvironmentBlock
	if mode == ClaudeEnvironmentModeRemove {
		transform = removeClaudeEnvironmentBlock
	}

	system := gjson.GetBytes(body, "system")
	if !system.Exists() {
		return body, false
	}

	if system.Type == gjson.String {
		rewritten, changed := transform(system.String())
		if !changed {
			return body, false
		}
		next, err := sjson.SetBytes(body, "system", rewritten)
		if err != nil {
			return body, false
		}
		return next, true
	}

	if !system.IsArray() {
		return body, false
	}

	edits := make([]claudeEnvironmentSystemEdit, 0)
	index := 0
	system.ForEach(func(_, item gjson.Result) bool {
		text := item.Get("text")
		if text.Type == gjson.String {
			rewritten, textChanged := transform(text.String())
			if textChanged {
				edits = append(edits, claudeEnvironmentSystemEdit{
					index:  index,
					text:   rewritten,
					remove: mode == ClaudeEnvironmentModeRemove && strings.TrimSpace(rewritten) == "",
				})
			}
		}
		index++
		return true
	})

	if len(edits) == 0 {
		return body, false
	}

	out := body
	changed := false
	for i := len(edits) - 1; i >= 0; i-- {
		edit := edits[i]
		path := fmt.Sprintf("system.%d", edit.index)
		var (
			next []byte
			err  error
		)
		if edit.remove {
			next, err = sjson.DeleteBytes(out, path)
		} else {
			next, err = sjson.SetBytes(out, path+".text", edit.text)
		}
		if err == nil {
			out = next
			changed = true
		}
	}
	if !changed {
		return body, false
	}
	return out, true
}

// claudeEnvironmentMessageEdit replaces one JSON value of the body (a text
// string, or a whole content array when a block is dropped).
type claudeEnvironmentMessageEdit struct {
	path        string
	start       int
	raw         string
	replacement []byte
}

// claudeEnvironmentBlockEdit is the planned edit of one text block.
type claudeEnvironmentBlockEdit struct {
	block   gjson.Result
	text    gjson.Result
	next    string // transformed text
	drop    bool   // remove the whole block from the content array
	touched bool
}

// applyClaudeEnvironmentModeInMessages transforms the first section of every
// text value of every role "system" message: a string content, or each
// {"type":"text"} block of an array content. Every other byte of the body
// (other blocks, cache_control, other fields and messages) is kept, and
// every history entry is transformed by the same pure function, so the
// shared prefix of turn N and turn N+1 stays byte-identical.
//
// remove mode, decided per MESSAGE (never deletes a message, never drops
// cache_control or any other block field):
//   - the section is removed from every text value that has one;
//   - if the message would be left with no non-whitespace text at all, every
//     changed value of that message is rewritten instead (string content
//     included);
//   - otherwise a text block that becomes empty is dropped from the content
//     array when it has no fields besides "type" and "text", and is
//     rewritten (kept) when it has any other field (e.g. cache_control).
func applyClaudeEnvironmentModeInMessages(body []byte, mode string) ([]byte, bool) {
	messages := gjson.GetBytes(body, "messages")
	if !messages.IsArray() {
		return body, false
	}
	var edits []claudeEnvironmentMessageEdit
	addText := func(path string, value gjson.Result, next string) bool {
		encoded, err := encodeClaudeEnvironmentJSONString(next)
		if err != nil {
			return false
		}
		edits = append(edits, claudeEnvironmentMessageEdit{path: path, start: value.Index, raw: value.Raw, replacement: encoded})
		return true
	}
	messageIndex := 0
	messages.ForEach(func(_, message gjson.Result) bool {
		defer func() { messageIndex++ }()
		role := message.Get("role")
		if role.Type != gjson.String || role.String() != "system" {
			return true
		}
		content := message.Get("content")
		switch {
		case content.Type == gjson.String:
			if next, changed := transformClaudeEnvironmentMessageText(content.String(), mode); changed {
				addText(fmt.Sprintf("messages.%d.content", messageIndex), content, next)
			}
		case content.IsArray():
			planClaudeEnvironmentArrayEdits(content, mode, fmt.Sprintf("messages.%d.content", messageIndex), &edits)
		}
		return true
	})
	if len(edits) == 0 {
		return body, false
	}
	if out, ok := spliceClaudeEnvironmentEdits(body, edits); ok {
		return out, true
	}
	// Fallback (offsets did not match the body): path-based edits.
	out := body
	for i := len(edits) - 1; i >= 0; i-- {
		next, err := sjson.SetRawBytes(out, edits[i].path, edits[i].replacement)
		if err != nil {
			return body, false
		}
		out = next
	}
	return out, true
}

// planClaudeEnvironmentArrayEdits plans the edits of one array content (see
// applyClaudeEnvironmentModeInMessages for the remove rule).
func planClaudeEnvironmentArrayEdits(content gjson.Result, mode, path string, edits *[]claudeEnvironmentMessageEdit) {
	var blocks []claudeEnvironmentBlockEdit
	anyTouched := false
	remainingText := false
	content.ForEach(func(_, block gjson.Result) bool {
		item := claudeEnvironmentBlockEdit{block: block}
		kind := block.Get("type")
		text := block.Get("text")
		if kind.Type == gjson.String && kind.String() == "text" && text.Type == gjson.String {
			item.text = text
			if mode == ClaudeEnvironmentModeRemove {
				item.next, item.touched = removeClaudeEnvironmentBlock(text.String())
			} else {
				item.next, item.touched = rewriteClaudeEnvironmentBlock(text.String())
			}
			if strings.TrimSpace(item.next) != "" || (!item.touched && strings.TrimSpace(text.String()) != "") {
				remainingText = true
			}
			anyTouched = anyTouched || item.touched
		}
		blocks = append(blocks, item)
		return true
	})
	if !anyTouched {
		return
	}
	if mode == ClaudeEnvironmentModeRemove {
		for i := range blocks {
			item := &blocks[i]
			if !item.touched || strings.TrimSpace(item.next) != "" {
				continue
			}
			if remainingText && claudeEnvironmentBlockHasOnlyTypeAndText(item.block) {
				item.drop = true
				continue
			}
			// Message would be left without text, or the block carries
			// other fields: keep it, rewritten.
			item.next, item.touched = rewriteClaudeEnvironmentBlock(item.text.String())
		}
	}
	dropped := false
	for _, item := range blocks {
		dropped = dropped || item.drop
	}
	if !dropped {
		for i, item := range blocks {
			if !item.touched {
				continue
			}
			encoded, err := encodeClaudeEnvironmentJSONString(item.next)
			if err != nil {
				return
			}
			*edits = append(*edits, claudeEnvironmentMessageEdit{path: fmt.Sprintf("%s.%d.text", path, i), start: item.text.Index, raw: item.text.Raw, replacement: encoded})
		}
		return
	}
	// A block is dropped: rebuild the array from the kept blocks' raw bytes
	// (text values replaced in place, every other byte kept).
	var out bytes.Buffer
	_ = out.WriteByte('[')
	first := true
	for _, item := range blocks {
		if item.drop {
			continue
		}
		if !first {
			_ = out.WriteByte(',')
		}
		first = false
		raw := item.block.Raw
		if item.touched {
			offset := item.text.Index - item.block.Index
			if offset < 0 || offset+len(item.text.Raw) > len(raw) || raw[offset:offset+len(item.text.Raw)] != item.text.Raw {
				return
			}
			encoded, err := encodeClaudeEnvironmentJSONString(item.next)
			if err != nil {
				return
			}
			raw = raw[:offset] + string(encoded) + raw[offset+len(item.text.Raw):]
		}
		_, _ = out.WriteString(raw)
	}
	_ = out.WriteByte(']')
	*edits = append(*edits, claudeEnvironmentMessageEdit{path: path, start: content.Index, raw: content.Raw, replacement: out.Bytes()})
}

// claudeEnvironmentBlockHasOnlyTypeAndText reports a block with no fields
// besides "type" and "text" (dropping it loses nothing else).
func claudeEnvironmentBlockHasOnlyTypeAndText(block gjson.Result) bool {
	only := true
	block.ForEach(func(key, _ gjson.Result) bool {
		if key.String() != "type" && key.String() != "text" {
			only = false
			return false
		}
		return true
	})
	return only
}

// transformClaudeEnvironmentMessageText applies the mode to a string
// content (the message's only text): remove falls back to rewrite when
// nothing would be left.
func transformClaudeEnvironmentMessageText(text, mode string) (string, bool) {
	if mode == ClaudeEnvironmentModeRemove {
		next, changed := removeClaudeEnvironmentBlock(text)
		if !changed {
			return text, false
		}
		if strings.TrimSpace(next) != "" {
			return next, true
		}
	}
	return rewriteClaudeEnvironmentBlock(text)
}

// spliceClaudeEnvironmentEdits replaces each edited JSON value in one pass
// (edits are in document order). Everything between edits is copied as is.
func spliceClaudeEnvironmentEdits(body []byte, edits []claudeEnvironmentMessageEdit) ([]byte, bool) {
	out := make([]byte, 0, len(body)+len(body)/16)
	cursor := 0
	for _, edit := range edits {
		end := edit.start + len(edit.raw)
		if edit.start < cursor || end > len(body) || string(body[edit.start:end]) != edit.raw {
			return nil, false
		}
		out = append(out, body[cursor:edit.start]...)
		out = append(out, edit.replacement...)
		cursor = end
	}
	out = append(out, body[cursor:]...)
	return out, true
}

// encodeClaudeEnvironmentJSONString encodes a JSON string without HTML
// escaping (Claude Code sends JSON.stringify output).
func encodeClaudeEnvironmentJSONString(text string) ([]byte, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(text); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

func rewriteClaudeEnvironmentInBody(body []byte) ([]byte, bool) {
	return applyClaudeEnvironmentModeInBody(body, ClaudeEnvironmentModeRewrite)
}

// rewriteClaudeEnvironmentIfEnabled applies the selected group's environment
// mode and repairs a real non-placeholder CCH after changing the body. Missing
// CCH and cch=00000 retain their original compatibility shape.
func (s *GatewayService) rewriteClaudeEnvironmentIfEnabled(ctx context.Context, body []byte, oauthIdentity *oauthRequestIdentity) []byte {
	environmentMode := claudeEnvironmentModeFromContext(ctx)
	if environmentMode == ClaudeEnvironmentModeOff {
		return body
	}

	rewritten, changed := applyClaudeEnvironmentModeInBody(body, environmentMode)
	if !changed {
		return body
	}

	var seed uint64
	var mode claudebilling.CCHInputMode
	if oauthIdentity != nil {
		seed = oauthIdentity.BillingCCHSeed
		mode = oauthIdentity.BillingCCHMode
	}
	return rewriteClaudeBillingHeaderPreservingCCVersionWithMode(rewritten, seed, mode)
}

func claudeEnvironmentModeFromContext(ctx context.Context) string {
	if ctx == nil {
		return ClaudeEnvironmentModeOff
	}
	group, ok := ctx.Value(ctxkey.Group).(*Group)
	if !ok || !IsGroupContextValid(group) || group.Platform != PlatformAnthropic {
		return ClaudeEnvironmentModeOff
	}
	return group.EffectiveClaudeEnvironmentMode()
}

func rewriteClaudeEnvironmentLine(line string) (string, bool) {
	leadingLen := len(line) - len(strings.TrimLeft(line, " \t"))
	leading := line[:leadingLen]
	trimmed := line[leadingLen:]

	if trimmed == "You have been invoked in the following environment:" {
		return leading + claudeRuntimeIntro, true
	}
	if !strings.HasPrefix(trimmed, "- ") {
		return line, false
	}

	rest := trimmed[2:]
	if model, ok := parseClaudeEnvironmentModel(rest); ok {
		return leading + "- The active model is " + model + ".", true
	}

	colon := strings.Index(rest, ":")
	if colon < 0 {
		return line, false
	}
	name := strings.TrimSpace(rest[:colon])
	value := strings.TrimPrefix(rest[colon+1:], " ")

	template, ok := claudeEnvironmentFieldTemplates[name]
	if !ok {
		return line, false
	}
	return leading + "- " + fmt.Sprintf(template, value), true
}

func parseClaudeEnvironmentModel(rest string) (string, bool) {
	const prefix = "You are powered by the model "
	if !strings.HasPrefix(rest, prefix) || !strings.HasSuffix(rest, ".") {
		return "", false
	}
	model := strings.TrimSuffix(strings.TrimPrefix(rest, prefix), ".")
	if model == "" {
		return "", false
	}
	return model, true
}

func splitClaudeEnvironmentLines(text string) []claudeEnvironmentLine {
	if text == "" {
		return nil
	}
	var lines []claudeEnvironmentLine
	for len(text) > 0 {
		var body, eol string
		body, eol, text = nextClaudeEnvironmentLine(text)
		lines = append(lines, claudeEnvironmentLine{body: body, eol: eol})
	}
	return lines
}

func joinClaudeEnvironmentLines(lines []claudeEnvironmentLine) string {
	var builder strings.Builder
	for _, line := range lines {
		_, _ = builder.WriteString(line.body)
		_, _ = builder.WriteString(line.eol)
	}
	return builder.String()
}
