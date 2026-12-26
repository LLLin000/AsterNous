package runtime

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/LLLin000/AsterNous/pkg/tx"
)

// SubagentTraceEvent is a single persisted JSONL record inside
// <sessionsDir>/<sessionID>.subagents/<agentID>.jsonl.
type SubagentTraceEvent struct {
	Seq           int    `json:"seq"`
	Timestamp     string `json:"timestamp"`
	Kind          string `json:"kind"` // started | thinking | text | tool_started | tool_result | completed | cancelled | error
	AgentID       string `json:"agent_id"`
	ParentTurnID  string `json:"parent_turn_id,omitempty"`
	TaskTitle     string `json:"task_title,omitempty"`
	StepLabel     string `json:"step_label,omitempty"`
	ToolName      string `json:"tool_name,omitempty"`
	ToolArgsJSON  string `json:"tool_args_json,omitempty"`
	ToolOutput    string `json:"tool_output,omitempty"`
	ToolStepsUsed int    `json:"tool_steps_used,omitempty"`
	Text          string `json:"text,omitempty"`
	Reasoning     string `json:"reasoning,omitempty"`
	InputTokens   int    `json:"input_tokens,omitempty"`
	OutputTokens  int    `json:"output_tokens,omitempty"`
	ElapsedMs     int64  `json:"elapsed_ms,omitempty"`
	IsError       bool   `json:"is_error,omitempty"`
	Error         string `json:"error,omitempty"`
	Done          bool   `json:"done,omitempty"`
	Cancelled     bool   `json:"cancelled,omitempty"`
}

// SubagentSummary summarizes a persisted subagent run for UI drill-down on reload.
type SubagentSummary struct {
	AgentID       string    `json:"agent_id"`
	ParentTurnID  string    `json:"parent_turn_id,omitempty"`
	TaskTitle     string    `json:"task_title,omitempty"`
	Status        string    `json:"status"` // running | completed | cancelled | error
	Summary       string    `json:"summary,omitempty"`
	ToolStepsUsed int       `json:"tool_steps_used,omitempty"`
	InputTokens   int       `json:"input_tokens,omitempty"`
	OutputTokens  int       `json:"output_tokens,omitempty"`
	ElapsedMs     int64     `json:"elapsed_ms,omitempty"`
	StartedAt     time.Time `json:"started_at"`
	UpdatedAt     time.Time `json:"updated_at"`
	Done          bool      `json:"done"`
	Cancelled     bool      `json:"cancelled,omitempty"`
	IsError       bool      `json:"is_error,omitempty"`
	Error         string    `json:"error,omitempty"`
}

type subagentCancelRegistry struct {
	mu      sync.Mutex
	cancels map[string]context.CancelFunc
}

func newSubagentCancelRegistry() *subagentCancelRegistry {
	return &subagentCancelRegistry{cancels: make(map[string]context.CancelFunc)}
}

func (r *subagentCancelRegistry) Register(agentID string, cancel context.CancelFunc) func() {
	if r == nil || strings.TrimSpace(agentID) == "" || cancel == nil {
		return func() {}
	}
	r.mu.Lock()
	if r.cancels == nil {
		r.cancels = make(map[string]context.CancelFunc)
	}
	r.cancels[agentID] = cancel
	r.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			r.mu.Lock()
			delete(r.cancels, agentID)
			r.mu.Unlock()
		})
	}
}

func (r *subagentCancelRegistry) Cancel(agentID string) bool {
	if r == nil || strings.TrimSpace(agentID) == "" {
		return false
	}
	r.mu.Lock()
	fn, ok := r.cancels[agentID]
	r.mu.Unlock()
	if !ok || fn == nil {
		return false
	}
	fn()
	return true
}

func (r *subagentCancelRegistry) CancelAll() {
	if r == nil {
		return
	}
	r.mu.Lock()
	fns := make([]context.CancelFunc, 0, len(r.cancels))
	for _, fn := range r.cancels {
		if fn != nil {
			fns = append(fns, fn)
		}
	}
	r.mu.Unlock()
	for _, fn := range fns {
		fn()
	}
}

type subagentTranscriptWriter struct {
	mu   sync.Mutex
	path string
	seq  int
	f    *os.File
}

func newSubagentTranscriptWriter(sessionsDir, sessionID, agentID string) *subagentTranscriptWriter {
	if strings.TrimSpace(sessionsDir) == "" || strings.TrimSpace(sessionID) == "" || strings.TrimSpace(agentID) == "" {
		return nil
	}
	if tx.ValidateSessionID(sessionID) != nil || tx.ValidateSessionID(agentID) != nil {
		return nil
	}
	dir := tx.ResolveSessionsDir(sessionsDir)
	if dir == "" {
		return nil
	}
	subDir := filepath.Join(dir, sessionID+".subagents")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		return nil
	}
	p := filepath.Join(subDir, agentID+".jsonl")
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return nil
	}
	return &subagentTranscriptWriter{path: p, f: f}
}

func (w *subagentTranscriptWriter) Write(ev SubagentTraceEvent) {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return
	}
	w.seq++
	ev.Seq = w.seq
	if ev.Timestamp == "" {
		ev.Timestamp = time.Now().UTC().Format(time.RFC3339Nano)
	}
	b, err := json.Marshal(ev)
	if err != nil {
		return
	}
	_, _ = w.f.Write(append(b, '\n'))
}

func (w *subagentTranscriptWriter) Close() {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f != nil {
		_ = w.f.Sync()
		_ = w.f.Close()
		w.f = nil
	}
}

// ReadSubagentTranscript reads the persisted JSONL trace events for a subagent
// run from <sessionsDir>/<sessionID>.subagents/<agentID>.jsonl.
func ReadSubagentTranscript(sessionsDir, sessionID, agentID string) ([]SubagentTraceEvent, error) {
	if err := tx.ValidateSessionID(sessionID); err != nil {
		return nil, err
	}
	if err := tx.ValidateSessionID(agentID); err != nil {
		return nil, fmt.Errorf("invalid agentID %q", agentID)
	}
	dir := tx.ResolveSessionsDir(sessionsDir)
	if dir == "" {
		return nil, errors.New("sessionsDir required")
	}
	p := filepath.Join(dir, sessionID+".subagents", agentID+".jsonl")
	f, err := os.Open(p)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()

	var events []SubagentTraceEvent
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 10*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var ev SubagentTraceEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			continue
		}
		events = append(events, ev)
	}
	return events, sc.Err()
}

// ListSubagentsForSession lists all persisted subagent runs under
// <sessionsDir>/<sessionID>.subagents/*.jsonl sorted newest UpdatedAt first.
func ListSubagentsForSession(sessionsDir, sessionID string) ([]SubagentSummary, error) {
	if err := tx.ValidateSessionID(sessionID); err != nil {
		return nil, err
	}
	dir := tx.ResolveSessionsDir(sessionsDir)
	if dir == "" {
		return nil, errors.New("sessionsDir required")
	}
	subDir := filepath.Join(dir, sessionID+".subagents")
	entries, err := os.ReadDir(subDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	var out []SubagentSummary
	for _, de := range entries {
		if de.IsDir() || !strings.HasSuffix(de.Name(), ".jsonl") {
			continue
		}
		agentID := strings.TrimSuffix(de.Name(), ".jsonl")
		evs, rerr := ReadSubagentTranscript(dir, sessionID, agentID)
		if rerr != nil || len(evs) == 0 {
			continue
		}
		sum := SubagentSummary{
			AgentID: agentID,
			Status:  "running",
		}
		var textAccum strings.Builder
		for _, ev := range evs {
			if ev.ParentTurnID != "" && sum.ParentTurnID == "" {
				sum.ParentTurnID = ev.ParentTurnID
			}
			if ev.TaskTitle != "" && sum.TaskTitle == "" {
				sum.TaskTitle = ev.TaskTitle
			}
			if ev.ToolStepsUsed > sum.ToolStepsUsed {
				sum.ToolStepsUsed = ev.ToolStepsUsed
			}
			if ev.InputTokens > sum.InputTokens {
				sum.InputTokens = ev.InputTokens
			}
			if ev.OutputTokens > sum.OutputTokens {
				sum.OutputTokens = ev.OutputTokens
			}
			if ev.ElapsedMs > sum.ElapsedMs {
				sum.ElapsedMs = ev.ElapsedMs
			}
			if ev.Timestamp != "" {
				if ts, terr := time.Parse(time.RFC3339Nano, ev.Timestamp); terr == nil {
					ts = ts.UTC()
					if sum.StartedAt.IsZero() || ts.Before(sum.StartedAt) {
						sum.StartedAt = ts
					}
					if ts.After(sum.UpdatedAt) {
						sum.UpdatedAt = ts
					}
				}
			}
			switch ev.Kind {
			case "text":
				textAccum.WriteString(ev.Text)
			case "completed":
				sum.Done = true
				sum.Status = "completed"
				if strings.TrimSpace(ev.Text) != "" {
					sum.Summary = strings.TrimSpace(ev.Text)
				}
			case "cancelled":
				sum.Done = true
				sum.Cancelled = true
				sum.Status = "cancelled"
				sum.Error = ev.Error
			case "error":
				sum.Done = true
				sum.IsError = true
				sum.Status = "error"
				sum.Error = ev.Error
			}
		}
		if sum.Summary == "" {
			sum.Summary = strings.TrimSpace(textAccum.String())
		}
		if sum.UpdatedAt.IsZero() {
			if info, ierr := de.Info(); ierr == nil {
				sum.UpdatedAt = info.ModTime().UTC()
			}
		}
		out = append(out, sum)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].UpdatedAt.After(out[j].UpdatedAt)
		}
		return out[i].AgentID < out[j].AgentID
	})
	return out, nil
}
