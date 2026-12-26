package tx

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

var validSessionKinds = map[string]bool{
	"user": true, "assistant": true, "tool": true, "compaction": true,
	"branch": true, "rewind": true, "doc_snapshot": true, "approval_decision": true,
	"confirmed_decision": true, "session_meta": true,
}

// ToolCallRecord persists a tool call inside an assistant SessionEntry so
// reconstructing conversation history preserves full multi-step fidelity.
type ToolCallRecord struct {
	ID        string `json:"id"`
	Type      string `json:"type,omitempty"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// TurnUsageRecord persists token, cache, latency, cost, active context occupancy,
// and model telemetry alongside assistant SessionEntry records for reload fidelity.
type TurnUsageRecord struct {
	InputTokens      int     `json:"input_tokens,omitempty"`
	OutputTokens     int     `json:"output_tokens,omitempty"`
	CacheReadTokens  int     `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens int     `json:"cache_write_tokens,omitempty"`
	ContextTokens    int     `json:"context_tokens,omitempty"`
	CostUSD          float64 `json:"cost_usd,omitempty"`
	FirstTokenMs     int64   `json:"first_token_ms,omitempty"`
	DurationMs       int64   `json:"duration_ms,omitempty"`
	ModelID          string  `json:"model_id,omitempty"`
}

type SessionEntry struct {
	ID          string           `json:"entry_id"`
	ParentID    string           `json:"parent_id,omitempty"`
	Kind        string           `json:"kind"`
	Role        string           `json:"role,omitempty"`
	Content     string           `json:"content,omitempty"`
	DisplayText string           `json:"display_text,omitempty"`
	DiffPreview string           `json:"diff_preview,omitempty"`
	TitleSource string           `json:"title_source,omitempty"`
	DocID       string           `json:"doc_id,omitempty"`
	Cancelled   bool             `json:"cancelled,omitempty"`
	Usage       *TurnUsageRecord `json:"usage,omitempty"`
	Reasoning   string           `json:"reasoning,omitempty"`
	ToolCalls   []ToolCallRecord `json:"tool_calls,omitempty"`
	ToolCallID  string           `json:"tool_call_id,omitempty"`
	ToolName    string           `json:"tool_name,omitempty"`
	Question    string           `json:"question,omitempty"`
	Answer      string           `json:"answer,omitempty"`
	Invariants  []string         `json:"invariants,omitempty"`
	Approved    *bool            `json:"approved,omitempty"`
	DocHash     string           `json:"doc_hash,omitempty"`
	Label       string           `json:"label,omitempty"`
	Timestamp   string           `json:"timestamp,omitempty"`
}

// BranchLeaf describes a reachable leaf tip in a SessionTree so UI pickers can
// switch cleanly between sibling branches.
type BranchLeaf struct {
	EntryID      string    `json:"entry_id"`
	Label        string    `json:"label,omitempty"`
	UpdatedAt    time.Time `json:"updated_at"`
	Preview      string    `json:"preview,omitempty"`
	Active       bool      `json:"active,omitempty"`
	MessageCount int       `json:"message_count,omitempty"`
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

var sessionFileMu sync.Mutex

func OpenSessionTree(vaultRoot, sessionID string) (*SessionTree, error) {
	if strings.TrimSpace(vaultRoot) == "" {
		return nil, errors.New("vaultRoot required")
	}
	if strings.TrimSpace(sessionID) == "" || strings.Contains(sessionID, "..") {
		return nil, fmt.Errorf("invalid sessionID %q", sessionID)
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
		switch e.Kind {
		case "rewind":
			t.activeLeaf = e.ParentID
		case "session_meta":
			// Metadata entries never alter the conversation tree's ActiveLeaf.
		default:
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
	sessionFileMu.Lock()
	f, err := os.OpenFile(t.Path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		sessionFileMu.Unlock()
		return "", err
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		f.Close()
		sessionFileMu.Unlock()
		return "", err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		sessionFileMu.Unlock()
		return "", err
	}
	if err := f.Close(); err != nil {
		sessionFileMu.Unlock()
		return "", err
	}
	sessionFileMu.Unlock()

	t.entries[e.ID] = e
	switch e.Kind {
	case "rewind":
		t.activeLeaf = e.ParentID
	case "session_meta":
		// Metadata entries never alter ActiveLeaf.
	default:
		t.activeLeaf = e.ID
	}
	return e.ID, nil
}

func (t *SessionTree) Append(entry SessionEntry) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if entry.Kind != "session_meta" {
		if entry.ParentID == "" {
			entry.ParentID = t.activeLeaf
		} else if _, ok := t.entries[entry.ParentID]; !ok {
			return "", fmt.Errorf("parent entry %q not found", entry.ParentID)
		}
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

// ResetRoot starts a brand-new root branch (ParentID == "") so /clear yields
// an empty LLM history while preserving all prior branches in the JSONL tree.
func (t *SessionTree) ResetRoot(label string) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if strings.TrimSpace(label) == "" {
		label = "clear"
	}
	return t.appendLocked(SessionEntry{ParentID: "", Kind: "branch", Label: label})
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
// skipping "rewind" and "session_meta" control records. History reachable from
// other branches is untouched and remains walkable by its own leaf IDs.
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
	return t.lineageLocked(leafID)
}

func (t *SessionTree) lineageLocked(leafID string) ([]SessionEntry, error) {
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
		if e.Kind != "rewind" && e.Kind != "session_meta" {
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

// ListLeaves returns every leaf tip in the SessionTree with its branch label,
// last updated timestamp, preview snippet, and active marker so UI can switch
// cleanly between sibling branches.
func (t *SessionTree) ListLeaves() []BranchLeaf {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.entries) == 0 {
		return nil
	}
	hasChild := make(map[string]bool, len(t.entries))
	for _, e := range t.entries {
		if e.Kind == "rewind" || e.Kind == "session_meta" {
			continue
		}
		if e.ParentID != "" {
			hasChild[e.ParentID] = true
		}
	}
	var leaves []BranchLeaf
	for id, e := range t.entries {
		if e.Kind == "rewind" || e.Kind == "session_meta" {
			continue
		}
		if hasChild[id] {
			continue
		}
		lin, err := t.lineageLocked(id)
		if err != nil {
			continue
		}
		leaf := BranchLeaf{
			EntryID: id,
			Active:  id == t.activeLeaf,
		}
		var latestTS time.Time
		for _, item := range lin {
			if item.Kind == "branch" {
				if lbl := strings.TrimSpace(item.Label); lbl != "" {
					leaf.Label = lbl
				} else if leaf.Label == "" {
					leaf.Label = "分支"
				}
			}
			if item.Kind == "user" || item.Kind == "assistant" {
				leaf.MessageCount++
				prevSrc := strings.TrimSpace(item.DisplayText)
				if prevSrc == "" {
					prevSrc = strings.TrimSpace(StripSystemReminders(item.Content))
				}
				if prevSrc != "" {
					leaf.Preview = truncateRunesTx(strings.ReplaceAll(prevSrc, "\n", " "), 64)
				}
			}
			if item.Timestamp != "" {
				if ts, terr := time.Parse(time.RFC3339Nano, item.Timestamp); terr == nil && ts.After(latestTS) {
					latestTS = ts.UTC()
				}
			}
		}
		if leaf.Label == "" {
			leaf.Label = "主分支"
		}
		leaf.UpdatedAt = latestTS
		leaves = append(leaves, leaf)
	}
	sort.Slice(leaves, func(i, j int) bool {
		if !leaves[i].UpdatedAt.Equal(leaves[j].UpdatedAt) {
			return leaves[i].UpdatedAt.After(leaves[j].UpdatedAt)
		}
		return leaves[i].EntryID < leaves[j].EntryID
	})
	return leaves
}

// ValidateSessionID ensures sessionID is non-empty and free of path traversal.
func ValidateSessionID(sessionID string) error {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return errors.New("sessionID required")
	}
	if strings.Contains(sid, "..") || strings.ContainsAny(sid, `/\`) || sid == "." {
		return fmt.Errorf("invalid sessionID %q", sessionID)
	}
	return nil
}

// ResolveSessionsDir accepts either a direct sessions directory (e.g.
// "<vault>/.asterlab/sessions" or a test temp dir) or a vault root containing
// ".asterlab" and resolves the concrete sessions directory path.
func ResolveSessionsDir(sessionsDirOrVault string) string {
	p := strings.TrimSpace(sessionsDirOrVault)
	if p == "" {
		return ""
	}
	p = filepath.Clean(p)
	if filepath.Base(p) == "sessions" {
		return p
	}
	nested := filepath.Join(p, ".asterlab", "sessions")
	if info, err := os.Stat(nested); err == nil && info.IsDir() {
		return nested
	}
	dotAsterlab := filepath.Join(p, ".asterlab")
	if info, err := os.Stat(dotAsterlab); err == nil && info.IsDir() {
		return nested
	}
	return p
}

// ReadSessionMeta scans <sessionsDir>/<sessionID>.jsonl for the latest
// effective session title, title source ("user"|"auto"), and doc ID.
func ReadSessionMeta(sessionsDir, sessionID string) (title, titleSource, docID string, err error) {
	if err := ValidateSessionID(sessionID); err != nil {
		return "", "", "", err
	}
	dir := ResolveSessionsDir(sessionsDir)
	if dir == "" {
		return "", "", "", errors.New("sessionsDir required")
	}
	path := filepath.Join(dir, sessionID+".jsonl")
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", "", "", nil
		}
		return "", "", "", err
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
		if json.Unmarshal([]byte(line), &e) != nil {
			continue
		}
		if e.DocID != "" {
			docID = e.DocID
		}
		if e.Kind == "session_meta" {
			if lbl := strings.TrimSpace(e.Label); lbl != "" {
				src := strings.TrimSpace(e.TitleSource)
				if src == "" {
					src = "user"
				}
				if titleSource == "user" && src == "auto" {
					continue
				}
				title = lbl
				titleSource = src
			}
		}
	}
	return title, titleSource, docID, sc.Err()
}

// RenameSession persists a lightweight "session_meta" JSONL entry updating the
// session title. When titleSource == "auto", an existing "user" title is NEVER
// overwritten.
func RenameSession(sessionsDir, sessionID, title, titleSource string) error {
	if err := ValidateSessionID(sessionID); err != nil {
		return err
	}
	cleanTitle := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(title, "\r", " "), "\n", " "))
	if cleanTitle == "" {
		return errors.New("title required")
	}
	src := strings.ToLower(strings.TrimSpace(titleSource))
	if src == "" {
		src = "user"
	}
	if src != "user" && src != "auto" {
		return fmt.Errorf("invalid titleSource %q (want \"user\" or \"auto\")", titleSource)
	}
	dir := ResolveSessionsDir(sessionsDir)
	if dir == "" {
		return errors.New("sessionsDir required")
	}

	sessionFileMu.Lock()
	defer sessionFileMu.Unlock()

	path := filepath.Join(dir, sessionID+".jsonl")
	existingSource := ""
	existingDocID := ""
	if f, err := os.Open(path); err == nil {
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 0, 64*1024), 10*1024*1024)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" {
				continue
			}
			var e SessionEntry
			if json.Unmarshal([]byte(line), &e) != nil {
				continue
			}
			if e.DocID != "" {
				existingDocID = e.DocID
			}
			if e.Kind == "session_meta" && strings.TrimSpace(e.Label) != "" {
				es := strings.TrimSpace(e.TitleSource)
				if es == "" {
					es = "user"
				}
				if existingSource == "user" && es == "auto" {
					continue
				}
				existingSource = es
			}
		}
		_ = f.Close()
	}

	if src == "auto" && existingSource == "user" {
		return nil
	}

	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	entry := SessionEntry{
		ID:          newTxID(),
		Kind:        "session_meta",
		Label:       cleanTitle,
		TitleSource: src,
		DocID:       existingDocID,
		Timestamp:   time.Now().UTC().Format(time.RFC3339Nano),
	}
	b, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// DeleteSession safely removes <sessionID>.jsonl, its sibling
// <sessionID>.subagents/ directory, and any session sidecar files.
func DeleteSession(sessionsDir, sessionID string) error {
	if err := ValidateSessionID(sessionID); err != nil {
		return err
	}
	dir := ResolveSessionsDir(sessionsDir)
	if dir == "" {
		return errors.New("sessionsDir required")
	}
	sessionFileMu.Lock()
	defer sessionFileMu.Unlock()

	files := []string{
		filepath.Join(dir, sessionID+".jsonl"),
		filepath.Join(dir, sessionID+".pending.json"),
		filepath.Join(dir, sessionID+".scenes.json"),
	}
	for _, p := range files {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	subDir := filepath.Join(dir, sessionID+".subagents")
	if err := os.RemoveAll(subDir); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// StripSystemReminders strips injected harness envelope blocks:
// <system-reminder>...</system-reminder>, <semantic-assist...>...</semantic-assist>,
// and <referenced_objects...>...</referenced_objects>, returning clean user display text.
func StripSystemReminders(s string) string {
	out := s
	for _, tag := range []string{"system-reminder", "semantic-assist", "referenced_objects"} {
		out = stripXMLTagBlock(out, tag)
	}
	return strings.TrimSpace(out)
}

func stripXMLTagBlock(s, tag string) string {
	openPrefix := "<" + tag
	closeTag := "</" + tag + ">"
	if !strings.Contains(s, openPrefix) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	rest := s
	for {
		idx := strings.Index(rest, openPrefix)
		if idx < 0 {
			b.WriteString(rest)
			break
		}
		afterName := idx + len(openPrefix)
		// Ensure tag name boundary: must be followed by '>', whitespace, or '/'.
		if afterName < len(rest) {
			nextCh := rest[afterName]
			if nextCh != '>' && nextCh != ' ' && nextCh != '\t' && nextCh != '\n' && nextCh != '\r' && nextCh != '/' {
				b.WriteString(rest[:afterName])
				rest = rest[afterName:]
				continue
			}
		}
		gt := strings.IndexByte(rest[afterName:], '>')
		if gt < 0 {
			b.WriteString(rest[:idx])
			break
		}
		b.WriteString(rest[:idx])
		afterOpen := rest[afterName+gt+1:]
		end := strings.Index(afterOpen, closeTag)
		if end < 0 {
			break
		}
		rest = afterOpen[end+len(closeTag):]
	}
	return b.String()
}

func truncateRunesTx(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	if maxRunes <= 1 {
		return string(r[:maxRunes])
	}
	return string(r[:maxRunes-1]) + "…"
}
