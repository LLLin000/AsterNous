package model

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/cloudwego/eino/schema"
)

var (
	reTrailingComma = regexp.MustCompile(`,(\s*[}\]])`)
	reCodeFence     = regexp.MustCompile("(?s)^```(?:json|JSON)?\\s*(.*?)\\s*```$")
	reThinkBlock    = regexp.MustCompile(`(?is)<think>.*?</think>`)
)

// NormalizeReasoningEffort maps aliases and invalid values into one of:
// "", "off", "low", "medium", "high".
func NormalizeReasoningEffort(effort string) string {
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "":
		return ""
	case "off", "none", "disabled", "0":
		return "off"
	case "low", "minimal", "fast":
		return "low"
	case "medium", "balanced", "standard":
		return "medium"
	case "high", "deep", "max":
		return "high"
	default:
		return ""
	}
}

// StripThinkTags removes <think>...</think> blocks from content text.
func StripThinkTags(s string) string {
	return strings.TrimSpace(reThinkBlock.ReplaceAllString(s, ""))
}

// IsEmptyReasoningOnlyReply returns true when a model turn emitted reasoning
// (via ReasoningContent or <think> tags) with empty visible answer and no tool calls.
func IsEmptyReasoningOnlyReply(msg *schema.Message) bool {
	if msg == nil || len(msg.ToolCalls) > 0 {
		return false
	}
	visible := strings.TrimSpace(msg.Content)
	if visible == "" {
		return strings.TrimSpace(msg.ReasoningContent) != ""
	}
	// Model placed <think>...</think> directly inside Content with nothing outside.
	if strings.Contains(strings.ToLower(visible), "<think>") && StripThinkTags(visible) == "" {
		return true
	}
	return false
}

// RepairToolArgsJSON deterministically repairs common malformed JSON emitted by
// streaming tool calls (markdown fences, smart quotes, unquoted object keys,
// trailing commas, unclosed braces/brackets/strings).
// Returns (repaired, true) only if the result is valid JSON.
func RepairToolArgsJSON(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "{}", true
	}
	if json.Valid([]byte(s)) {
		return s, false
	}

	// 1. Strip surrounding markdown code fence.
	if m := reCodeFence.FindStringSubmatch(s); len(m) == 2 {
		s = strings.TrimSpace(m[1])
		if json.Valid([]byte(s)) {
			return s, true
		}
	}

	// 2. Replace smart quotes with ASCII double quotes.
	s = strings.NewReplacer(
		"\u201c", `"`, "\u201d", `"`,
		"\u2018", `'`, "\u2019", `'`,
	).Replace(s)

	// 3. Trim leading junk before the first '{' or '['.
	if idx := strings.IndexAny(s, "{["); idx > 0 {
		s = s[idx:]
	}

	// 4. Quote unquoted object keys (only outside string literals).
	s = quoteUnquotedKeys(s)

	// 5. Remove trailing commas before '}' or ']'.
	for {
		next := reTrailingComma.ReplaceAllString(s, "$1")
		if next == s {
			break
		}
		s = next
	}

	// 6. Close unclosed string literal and unclosed braces/brackets.
	s = closeUnclosedJSON(s)

	// 7. Clean any trailing comma that might appear right before newly closed braces.
	for {
		next := reTrailingComma.ReplaceAllString(s, "$1")
		if next == s {
			break
		}
		s = next
	}

	if json.Valid([]byte(s)) {
		return s, true
	}
	return raw, false
}

func quoteUnquotedKeys(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 16)
	inStr := false
	escaped := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if inStr {
			b.WriteByte(ch)
			if escaped {
				escaped = false
			} else if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inStr = false
			}
			continue
		}
		if ch == '"' {
			inStr = true
			b.WriteByte(ch)
			continue
		}
		if ch == '{' || ch == ',' {
			b.WriteByte(ch)
			j := i + 1
			for j < len(s) && (s[j] == ' ' || s[j] == '\t' || s[j] == '\n' || s[j] == '\r') {
				b.WriteByte(s[j])
				j++
			}
			start := j
			for j < len(s) && isIdentChar(s[j], j == start) {
				j++
			}
			end := j
			wsEnd := j
			for wsEnd < len(s) && (s[wsEnd] == ' ' || s[wsEnd] == '\t') {
				wsEnd++
			}
			if end > start && wsEnd < len(s) && s[wsEnd] == ':' {
				b.WriteByte('"')
				b.WriteString(s[start:end])
				b.WriteByte('"')
				b.WriteString(s[end:wsEnd])
				b.WriteByte(':')
				i = wsEnd
				continue
			}
			i = start - 1
			continue
		}
		b.WriteByte(ch)
	}
	return b.String()
}

func isIdentChar(c byte, first bool) bool {
	if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' {
		return true
	}
	return !first && (c >= '0' && c <= '9')
}

func closeUnclosedJSON(s string) string {
	var stack []byte
	inStr := false
	escaped := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if inStr {
			if escaped {
				escaped = false
			} else if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inStr = false
			}
			continue
		}
		switch ch {
		case '"':
			inStr = true
		case '{':
			stack = append(stack, '}')
		case '[':
			stack = append(stack, ']')
		case '}', ']':
			if len(stack) > 0 && stack[len(stack)-1] == ch {
				stack = stack[:len(stack)-1]
			}
		}
	}
	var b strings.Builder
	b.WriteString(strings.TrimRight(s, " \t\r\n"))
	if inStr {
		b.WriteByte('"')
	}
	for i := len(stack) - 1; i >= 0; i-- {
		b.WriteByte(stack[i])
	}
	return b.String()
}
