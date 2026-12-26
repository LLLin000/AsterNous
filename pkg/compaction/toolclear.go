package compaction

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/cloudwego/eino/schema"
)

const (
	archivedOutputPrefix = "[Archived tool output:"
	// DefaultToolInlineBytes is the default inline threshold (12 KB) for structured
	// read()/act() tool outputs before cursor-anchored archival offloads older outputs.
	DefaultToolInlineBytes = 12 * 1024
)

// ToolClearConfig controls cursor-anchored archival of old verbose tool outputs
// prior to full history summarization. Keeping ClearedThrough monotonically
// non-decreasing guarantees already-cleared prefix messages are never rewritten,
// preserving provider KV-Cache prefix hits on subsequent turns.
type ToolClearConfig struct {
	// KeepLatest is the number of most-recent tool messages kept verbatim (default 3).
	KeepLatest int
	// MinChars is the minimum byte/char length eligible for clearing (default 12 KB).
	MinChars int
	// ClearedThrough is the highest message index already processed in an earlier
	// clearing pass (-1 means none yet). Messages at index <= ClearedThrough are
	// never modified again.
	ClearedThrough int
	// ArchiveFn persists the raw tool output and returns a short handle/URI.
	// If nil, a deterministic inline digest handle is used without disk I/O.
	ArchiveFn func(callID, toolName, content string) (handle string, err error)
}

// ToolClearResult reports the outcome of a cursor-anchored tool clearing pass.
type ToolClearResult struct {
	Messages          []*schema.Message
	ClearedCount      int
	SavedBytes        int
	NewClearedThrough int
	ArchivedHandles   []string
}

// isClearableTool reports whether toolName's historical output should be archived
// when older than KeepLatest and larger than MinChars.
func isClearableTool(toolName string) bool {
	switch strings.ToLower(strings.TrimSpace(toolName)) {
	case "", "read", "act", "delegate", "eval", "compute":
		return true
	default:
		// Never strip concise edit/approval/ask_user responses unless explicitly huge.
		return false
	}
}

// isHelpToolMessage reports whether the tool result at messages[idx] is a
// progressive-disclosure help:// response, which must NEVER be archived/offloaded.
func isHelpToolMessage(messages []*schema.Message, idx int, m *schema.Message) bool {
	if m == nil {
		return false
	}
	// 1. Check matching preceding assistant tool call arguments for help:// URI.
	if m.ToolCallID != "" {
		for i := idx - 1; i >= 0; i-- {
			prev := messages[i]
			if prev == nil || prev.Role != schema.Assistant {
				continue
			}
			for _, tc := range prev.ToolCalls {
				if tc.ID != m.ToolCallID {
					continue
				}
				var args struct {
					URI string `json:"uri"`
				}
				if json.Unmarshal([]byte(tc.Function.Arguments), &args) == nil &&
					strings.HasPrefix(strings.ToLower(strings.TrimSpace(args.URI)), "help://") {
					return true
				}
				if strings.Contains(strings.ToLower(tc.Function.Arguments), "help://") {
					return true
				}
				break
			}
		}
	}
	// 2. Check structured JSON payload for top-level "uri": "help://...".
	trimmed := strings.TrimSpace(m.Content)
	if strings.HasPrefix(trimmed, "{") && strings.Contains(trimmed, "help://") {
		var probe struct {
			URI string `json:"uri"`
		}
		if json.Unmarshal([]byte(trimmed), &probe) == nil &&
			strings.HasPrefix(strings.ToLower(strings.TrimSpace(probe.URI)), "help://") {
			return true
		}
	}
	return false
}

// ClearOldToolOutputs archives verbose tool outputs outside the latest KeepLatest
// tool messages while strictly respecting the ClearedThrough cursor for KV-Cache
// prefix stability. It never mutates the caller's slice or Message structs.
func ClearOldToolOutputs(messages []*schema.Message, cfg ToolClearConfig) (*ToolClearResult, error) {
	if cfg.KeepLatest <= 0 {
		cfg.KeepLatest = 3
	}
	if cfg.MinChars <= 0 {
		cfg.MinChars = DefaultToolInlineBytes
	}
	if cfg.ClearedThrough < -1 {
		cfg.ClearedThrough = -1
	}

	out := make([]*schema.Message, len(messages))
	copy(out, messages)

	res := &ToolClearResult{
		Messages:          out,
		NewClearedThrough: cfg.ClearedThrough,
	}

	var toolIndices []int
	for i, m := range messages {
		if m != nil && m.Role == schema.Tool {
			toolIndices = append(toolIndices, i)
		}
	}
	if len(toolIndices) <= cfg.KeepLatest {
		return res, nil
	}

	eligible := toolIndices[:len(toolIndices)-cfg.KeepLatest]
	for _, idx := range eligible {
		// Cursor lock: never rewrite prefix indices already cleared or finalized.
		if idx <= cfg.ClearedThrough {
			continue
		}
		m := messages[idx]
		if m == nil {
			continue
		}
		// Never archive progressive-disclosure help:// responses.
		if isHelpToolMessage(messages, idx, m) {
			continue
		}
		content := m.Content
		if len(content) <= cfg.MinChars {
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(content), archivedOutputPrefix) {
			if idx > res.NewClearedThrough {
				res.NewClearedThrough = idx
			}
			continue
		}
		if !isClearableTool(m.ToolName) && len(content) <= cfg.MinChars*2 {
			continue
		}

		toolName := m.ToolName
		if toolName == "" {
			toolName = "read"
		}
		callID := m.ToolCallID
		if callID == "" {
			callID = fmt.Sprintf("idx-%d", idx)
		}

		handle := ""
		if cfg.ArchiveFn != nil {
			h, err := cfg.ArchiveFn(callID, toolName, content)
			if err != nil {
				return nil, err
			}
			handle = h
		} else {
			sum := sha256.Sum256([]byte(content))
			handle = "archive://" + hex.EncodeToString(sum[:6])
		}

		lines := strings.Count(content, "\n") + 1
		pointer := fmt.Sprintf(
			"%s tool=%s call=%s bytes=%d lines=%d ref=%s — call read(%q) only if verbatim raw output is required]",
			archivedOutputPrefix, toolName, callID, len(content), lines, handle, handle,
		)
		if len(pointer) >= len(content) {
			continue
		}

		cp := *m
		cp.Content = pointer
		out[idx] = &cp
		res.ClearedCount++
		res.SavedBytes += len(content) - len(pointer)
		res.ArchivedHandles = append(res.ArchivedHandles, handle)
		if idx > res.NewClearedThrough {
			res.NewClearedThrough = idx
		}
	}

	return res, nil
}

// FileToolArchiver returns an ArchiveFn that writes cleared tool outputs to
// <vaultRoot>/.asterlab/sessions/<sessionID>.tool_archive/<safeID>.txt and
// returns a readable vault:// URI pointer.
func FileToolArchiver(vaultRoot, sessionID string) func(callID, toolName, content string) (string, error) {
	return func(callID, toolName, content string) (string, error) {
		if strings.TrimSpace(vaultRoot) == "" {
			sum := sha256.Sum256([]byte(content))
			return "archive://" + hex.EncodeToString(sum[:6]), nil
		}
		if strings.TrimSpace(sessionID) == "" {
			sessionID = "default"
		}
		relDir := filepath.ToSlash(filepath.Join(".asterlab", "sessions", sessionID+".tool_archive"))
		absDir := filepath.Join(vaultRoot, filepath.FromSlash(relDir))
		if err := os.MkdirAll(absDir, 0o755); err != nil {
			return "", err
		}
		sum := sha256.Sum256([]byte(callID + "\x00" + content))
		safeName := fmt.Sprintf("%s-%s.txt", sanitizeFileToken(toolName), hex.EncodeToString(sum[:6]))
		absPath := filepath.Join(absDir, safeName)
		if err := os.WriteFile(absPath, []byte(content), 0o644); err != nil {
			return "", err
		}
		return "vault://" + relDir + "/" + safeName, nil
	}
}

func sanitizeFileToken(s string) string {
	s = strings.TrimSpace(strings.ToLower(s))
	if s == "" {
		return "tool"
	}
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "tool"
	}
	return b.String()
}
