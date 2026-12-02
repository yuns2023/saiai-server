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

// claudeEnvironmentMessageEdit replaces one JSON string value of the body.
type claudeEnvironmentMessageEdit struct {
	path  string
	start int
	raw   string
	text  string
}

// applyClaudeEnvironmentModeInMessages transforms the first section of every
// text value of every role "system" message: a string content, or each
// {"type":"text"} block of an array content. Every other byte of the body
// (other blocks, cache_control, other fields and messages) is kept, and
// every history entry is transformed by the same pure function, so the
// shared prefix of turn N and turn N+1 stays byte-identical. remove mode
// never deletes a message or a block: when removing the section would leave
// a text value empty (rejected upstream), that value is rewritten instead.
func applyClaudeEnvironmentModeInMessages(body []byte, mode string) ([]byte, bool) {
	messages := gjson.GetBytes(body, "messages")
	if !messages.IsArray() {
		return body, false
	}
	var edits []claudeEnvironmentMessageEdit
	add := func(path string, value gjson.Result) {
		next, changed := transformClaudeEnvironmentMessageText(value.String(), mode)
		if changed {
			edits = append(edits, claudeEnvironmentMessageEdit{path: path, start: value.Index, raw: value.Raw, text: next})
		}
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
			add(fmt.Sprintf("messages.%d.content", messageIndex), content)
		case content.IsArray():
			blockIndex := 0
			content.ForEach(func(_, block gjson.Result) bool {
				defer func() { blockIndex++ }()
				kind := block.Get("type")
				text := block.Get("text")
				if kind.Type != gjson.String || kind.String() != "text" || text.Type != gjson.String {
					return true
				}
				add(fmt.Sprintf("messages.%d.content.%d.text", messageIndex, blockIndex), text)
				return true
			})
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
		next, err := sjson.SetBytes(out, edits[i].path, edits[i].text)
		if err != nil {
			return body, false
		}
		out = next
	}
	return out, true
}

// transformClaudeEnvironmentMessageText applies the mode to one message
// text value. remove falls back to rewrite when nothing would be left.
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

// spliceClaudeEnvironmentEdits replaces each edited JSON string in one pass
// (edits are in document order). Everything between edits is copied as is.
func spliceClaudeEnvironmentEdits(body []byte, edits []claudeEnvironmentMessageEdit) ([]byte, bool) {
	out := make([]byte, 0, len(body)+len(body)/16)
	cursor := 0
	for _, edit := range edits {
		end := edit.start + len(edit.raw)
		if edit.start < cursor || end > len(body) || string(body[edit.start:end]) != edit.raw {
			return nil, false
		}
		encoded, err := encodeClaudeEnvironmentJSONString(edit.text)
		if err != nil {
			return nil, false
		}
		out = append(out, body[cursor:edit.start]...)
		out = append(out, encoded...)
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
