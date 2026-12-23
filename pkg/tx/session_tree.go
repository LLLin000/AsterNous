package tx

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var validSessionKinds = map[string]bool{
	"user": true, "assistant": true, "tool": true, "compaction": true,
	"branch": true, "rewind": true, "doc_snapshot": true, "approval_decision": true,
}

// ToolCallRecord persists a tool call inside an assistant SessionEntry so
// reconstructing conversation history preserves full multi-step fidelity.
type ToolCallRecord struct {
	ID        string `json:"id"`
	Type      string `json:"type,omitempty"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type SessionEntry struct {
	ID         string           `json:"entry_id"`
	ParentID   string           `json:"parent_id,omitempty"`
	Kind       string           `json:"kind"`
	Role       string           `json:"role,omitempty"`
	Content    string           `json:"content,omitempty"`
	Reasoning  string           `json:"reasoning,omitempty"`
	ToolCalls  []ToolCallRecord `json:"tool_calls,omitempty"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
	ToolName   string           `json:"tool_name,omitempty"`
	Invariants []string         `json:"invariants,omitempty"`
	Approved   *bool            `json:"approved,omitempty"`
	DocHash    string           `json:"doc_hash,omitempty"`
	Label      string           `json:"label,omitempty"`
	Timestamp  string           `json:"timestamp,omitempty"`
}

// SessionTree is an append-only JSONL conversation tree.
// Rewind only moves ActiveLeaf; history is never erased.
type SessionTree struct {
	RootPath  string
	SessionID string
	Path      string

	mu         sync.Mutex
	entries    map[string]SessionEntry
	activeLeaf string
}

func OpenSessionTree(vaultRoot, sessionID string) (*SessionTree, error) {
	if strings.TrimSpace(vaultRoot) == "" {
		return nil, errors.New("vaultRoot required")
	}
	if strings.TrimSpace(sessionID) == "" {
		return nil, errors.New("sessionID required")
	}
	path := filepath.Join(vaultRoot, ".asterlab", "sessions", sessionID+".jsonl")
	t := &SessionTree{RootPath: vaultRoot, SessionID: sessionID, Path: path, entries: map[string]SessionEntry{}}

	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return t, nil
		}
		return nil, err
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 10*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var e SessionEntry
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			return nil, fmt.Errorf("replay %s: %w", path, err)
		}
		if e.ID == "" {
			return nil, fmt.Errorf("replay %s: entry without ID", path)
		}
		t.entries[e.ID] = e
		if e.Kind == "rewind" {
			t.activeLeaf = e.ParentID
		} else {
			t.activeLeaf = e.ID
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return t, nil
}

func (t *SessionTree) ActiveLeaf() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.activeLeaf
}

// appendLocked persists e and updates indexes. Caller holds t.mu.
func (t *SessionTree) appendLocked(e SessionEntry) (string, error) {
	if e.Kind != "" && !validSessionKinds[e.Kind] {
		return "", fmt.Errorf("invalid session entry kind %q", e.Kind)
	}
	if e.ID == "" {
		e.ID = newTxID()
	}
	if _, dup := t.entries[e.ID]; dup {
		return "", fmt.Errorf("duplicate session entry id %q", e.ID)
	}
	if e.Timestamp == "" {
		e.Timestamp = time.Now().UTC().Format(time.RFC3339Nano)
	}
	if err := os.MkdirAll(filepath.Dir(t.Path), 0o755); err != nil {
		return "", err
	}
	b, err := json.Marshal(e)
	if err != nil {
		return "", err
	}
	f, err := os.OpenFile(t.Path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return "", err
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		f.Close()
		return "", err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	t.entries[e.ID] = e
	if e.Kind == "rewind" {
		t.activeLeaf = e.ParentID
	} else {
		t.activeLeaf = e.ID
	}
	return e.ID, nil
}

func (t *SessionTree) Append(entry SessionEntry) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if entry.ParentID == "" {
		entry.ParentID = t.activeLeaf
	} else if _, ok := t.entries[entry.ParentID]; !ok {
		return "", fmt.Errorf("parent entry %q not found", entry.ParentID)
	}
	return t.appendLocked(entry)
}

func (t *SessionTree) Branch(fromEntryID, label string) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.entries[fromEntryID]; !ok {
		return "", fmt.Errorf("branch from entry %q not found", fromEntryID)
	}
	return t.appendLocked(SessionEntry{ParentID: fromEntryID, Kind: "branch", Label: label})
}

func (t *SessionTree) Rewind(toEntryID string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.entries[toEntryID]; !ok {
		return fmt.Errorf("rewind target %q not found", toEntryID)
	}
	_, err := t.appendLocked(SessionEntry{ParentID: toEntryID, Kind: "rewind"})
	return err
}

// Lineage returns root-to-leaf entries for leafID (empty = ActiveLeaf),
// skipping "rewind" control records. History reachable from other
// branches is untouched and remains walkable by its own leaf IDs.
func (t *SessionTree) Lineage(leafID string) ([]SessionEntry, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if leafID == "" {
		leafID = t.activeLeaf
	}
	if leafID == "" {
		return nil, nil
	}
	if _, ok := t.entries[leafID]; !ok {
		return nil, fmt.Errorf("entry %q not found", leafID)
	}
	var rev []SessionEntry
	seen := map[string]bool{}
	cur := leafID
	for cur != "" {
		if seen[cur] {
			return nil, fmt.Errorf("cycle in session tree at %q", cur)
		}
		seen[cur] = true
		e, ok := t.entries[cur]
		if !ok {
			return nil, fmt.Errorf("parent entry %q not found", cur)
		}
		if e.Kind != "rewind" {
			rev = append(rev, e)
		}
		cur = e.ParentID
	}
	out := make([]SessionEntry, len(rev))
	for i, e := range rev {
		out[len(rev)-1-i] = e
	}
	return out, nil
}
