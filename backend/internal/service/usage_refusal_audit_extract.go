package service

import (
	"encoding/json"
	"strings"
	"unicode/utf8"
)

const (
	defaultRefusalAuditMaxRequestBytes  = 16384
	defaultRefusalAuditMaxResponseBytes = 8192
)

// truncateUTF8Bytes returns a prefix of s of at most maxBytes bytes without
// splitting a multi-byte UTF-8 rune. truncated is true when bytes were dropped.
func truncateRefusalUTF8(s string, maxBytes int) (string, bool) {
	if maxBytes <= 0 {
		return "", len(s) > 0
	}
	if len(s) <= maxBytes {
		return strings.Clone(s), false
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	for cut > 0 && !utf8.ValidString(s[:cut]) {
		cut--
	}
	return strings.Clone(s[:cut]), true
}

// extractRefusalAuditRequest extracts a bounded, human-readable summary of the
// current user turn from a decoded Anthropic /v1/messages JSON body.
//
// Rules:
//   - Locate the last role == "user" message, plus any trailing role == "system"
//     mid-turn user messages (recognized via parseMidTurnFrame).
//   - Keep text blocks and text inside tool_result / tool_use_result blocks.
//   - Replace binary/base64 media blocks (image, document, etc.) with compact
//     placeholders like "[image omitted]".
//   - If the current turn contains only tool_result blocks with no natural
//     user text, prepend the most recent earlier user message that contains
//     natural user text so reviewers have context.
//   - Truncate safely at a UTF-8 rune boundary to maxBytes.
func extractRefusalAuditRequest(body []byte, maxBytes int) (excerpt string, inputBytes int, truncated bool) {
	if maxBytes <= 0 {
		maxBytes = defaultRefusalAuditMaxRequestBytes
	}
	if len(body) == 0 {
		return "", 0, false
	}
	var payload struct {
		Messages []map[string]any `json:"messages"`
	}
	if err := json.Unmarshal(body, &payload); err != nil || len(payload.Messages) == 0 {
		return "", 0, false
	}

	lastUserIdx := -1
	for i := len(payload.Messages) - 1; i >= 0; i-- {
		if role, _ := payload.Messages[i]["role"].(string); role == "user" {
			lastUserIdx = i
			break
		}
	}
	if lastUserIdx < 0 {
		return "", 0, false
	}

	currentParts, hasUserText, hasToolResult := extractRefusalMessageParts(payload.Messages[lastUserIdx]["content"], false)

	// Include trailing role == "system" mid-turn messages injected by Claude Code.
	for i := lastUserIdx + 1; i < len(payload.Messages); i++ {
		if role, _ := payload.Messages[i]["role"].(string); role != "system" {
			continue
		}
		for _, text := range messageTextBlocks(payload.Messages[i]["content"]) {
			if words, _, ok := parseMidTurnFrame(text); ok && words != "" {
				currentParts = append(currentParts, "[mid-turn user]\n"+words)
				hasUserText = true
			}
		}
	}

	if hasToolResult && !hasUserText {
		if prev := findPreviousNaturalUserMessage(payload.Messages[:lastUserIdx]); prev != "" {
			curr := strings.TrimSpace(strings.Join(currentParts, "\n\n"))
			return formatRefusalTurnWithPrevious(prev, curr, maxBytes)
		}
	}
	raw := strings.TrimSpace(strings.Join(currentParts, "\n\n"))
	inputBytes = len(raw)
	excerpt, truncated = truncateRefusalUTF8(raw, maxBytes)
	return excerpt, inputBytes, truncated
}

// formatRefusalTurnWithPrevious combines a backtracked previous natural user
// message with the current tool_result turn while reserving independent byte
// budgets so a large previous message can never crowd out the current turn.
// When both exceed their share, previous is capped at 1/3 and current gets at
// least 2/3 of the available bytes after section headers. Unused space from
// either side overflows to the other. Total returned bytes are always <= maxBytes.
func formatRefusalTurnWithPrevious(prev, curr string, maxBytes int) (excerpt string, inputBytes int, truncated bool) {
	const (
		prevHeader = "[previous user message]\n"
		currHeader = "[current turn]\n"
		sep        = "\n\n"
	)
	if curr == "" {
		raw := strings.TrimSpace(prevHeader + prev)
		out, trunc := truncateRefusalUTF8(raw, maxBytes)
		return out, len(raw), trunc
	}
	full := prevHeader + prev + sep + currHeader + curr
	inputBytes = len(full)
	if inputBytes <= maxBytes {
		return strings.Clone(full), inputBytes, false
	}

	overhead := len(prevHeader) + len(sep) + len(currHeader)
	avail := maxBytes - overhead
	if avail <= 0 {
		out, _ := truncateRefusalUTF8(curr, maxBytes)
		return out, inputBytes, true
	}

	currShare := avail * 2 / 3
	prevShare := avail - currShare
	var prevBudget, currBudget int
	switch {
	case len(prev) < prevShare:
		prevBudget = len(prev)
		currBudget = avail - prevBudget
	case len(curr) < currShare:
		currBudget = len(curr)
		prevBudget = avail - currBudget
	default:
		prevBudget = prevShare
		currBudget = currShare
	}

	prevPart, _ := truncateRefusalUTF8(prev, prevBudget)
	currPart, _ := truncateRefusalUTF8(curr, currBudget)
	excerpt = prevHeader + prevPart + sep + currHeader + currPart
	if len(excerpt) > maxBytes {
		excerpt, _ = truncateRefusalUTF8(excerpt, maxBytes)
	}
	return excerpt, inputBytes, true
}

func findPreviousNaturalUserMessage(messages []map[string]any) string {
	for i := len(messages) - 1; i >= 0; i-- {
		if role, _ := messages[i]["role"].(string); role != "user" {
			continue
		}
		parts, hasUserText, _ := extractRefusalMessageParts(messages[i]["content"], true)
		if hasUserText && len(parts) > 0 {
			return strings.Join(parts, "\n\n")
		}
	}
	return ""
}

// extractRefusalMessageParts converts a message's content field into readable
// text snippets. When naturalOnly is true, tool_result blocks are omitted so
// caller gets only the user's natural-language text (plus media placeholders).
func extractRefusalMessageParts(content any, naturalOnly bool) (parts []string, hasUserText bool, hasToolResult bool) {
	switch value := content.(type) {
	case string:
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			return nil, false, false
		}
		if words, _, ok := parseMidTurnFrame(trimmed); ok {
			if naturalOnly {
				words = plainUserText(words)
			}
			if words != "" {
				return []string{words}, true, false
			}
			return nil, false, false
		}
		if naturalOnly {
			plain := plainUserText(trimmed)
			if plain == "" {
				return nil, false, false
			}
			return []string{plain}, true, false
		}
		return []string{trimmed}, true, false
	case []any:
		for _, item := range value {
			block, ok := item.(map[string]any)
			if !ok {
				continue
			}
			blockType, _ := block["type"].(string)
			switch blockType {
			case "", "text":
				text, _ := block["text"].(string)
				trimmed := strings.TrimSpace(text)
				if trimmed == "" {
					continue
				}
				if words, _, framed := parseMidTurnFrame(trimmed); framed {
					if naturalOnly {
						words = plainUserText(words)
					}
					if words != "" {
						parts = append(parts, words)
						hasUserText = true
					}
					continue
				}
				plain := plainUserText(trimmed)
				if naturalOnly {
					if plain == "" {
						continue
					}
					parts = append(parts, plain)
					hasUserText = true
					continue
				}
				parts = append(parts, trimmed)
				if plain != "" {
					hasUserText = true
				}
			case "tool_result", "tool_use_result":
				hasToolResult = true
				if naturalOnly {
					continue
				}
				label := "[tool_result]"
				if isErr, _ := block["is_error"].(bool); isErr {
					label = "[tool_result error]"
				}
				inner := extractToolResultSummary(block["content"])
				if inner != "" {
					parts = append(parts, label+"\n"+inner)
				} else {
					parts = append(parts, label)
				}
			case "image":
				parts = append(parts, "[image omitted]")
			case "document":
				parts = append(parts, "[document omitted]")
			default:
				if _, hasSource := block["source"]; hasSource {
					parts = append(parts, "["+blockType+" omitted]")
				}
			}
		}
	}
	return parts, hasUserText, hasToolResult
}

func extractToolResultSummary(content any) string {
	switch value := content.(type) {
	case string:
		return strings.TrimSpace(value)
	case []any:
		var out []string
		for _, item := range value {
			block, ok := item.(map[string]any)
			if !ok {
				continue
			}
			blockType, _ := block["type"].(string)
			switch blockType {
			case "", "text":
				if text, _ := block["text"].(string); strings.TrimSpace(text) != "" {
					out = append(out, strings.TrimSpace(text))
				}
			case "image":
				out = append(out, "[image omitted]")
			case "document":
				out = append(out, "[document omitted]")
			default:
				if _, hasSource := block["source"]; hasSource {
					out = append(out, "["+blockType+" omitted]")
				}
			}
		}
		return strings.Join(out, "\n")
	}
	return ""
}
