package tx

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var validTraceKinds = map[string]bool{
	"llm": true, "tool": true, "compact": true, "approval": true,
}

type TraceEvent struct {
	SessionID    string `json:"session_id,omitempty"`
	TurnID       string `json:"turn_id,omitempty"`
	Kind         string `json:"kind"`
	ToolName     string `json:"tool_name,omitempty"`
	DurationMs   int64  `json:"duration_ms,omitempty"`
	InputTokens  int    `json:"input_tokens,omitempty"`
	CachedTokens int    `json:"cached_tokens,omitempty"`
	OutputTokens int    `json:"output_tokens,omitempty"`
	IsError      bool   `json:"is_error,omitempty"`
	ErrorCode    string `json:"error_code,omitempty"`
	Timestamp    string `json:"timestamp,omitempty"`
}

type TraceSummary struct {
	TotalEvents       int
	TotalTurns        int
	ToolCalls         int
	ToolErrors        int
	AvgToolMs         float64
	TotalInputTokens  int
	TotalCachedTokens int
	CacheHitRate      float64
}

// TraceLogger appends structured trace events as JSONL.
type TraceLogger struct {
	RootPath  string
	SessionID string
	Path      string
}

func NewTraceLogger(vaultRoot, sessionID string) *TraceLogger {
	return &TraceLogger{
		RootPath:  vaultRoot,
		SessionID: sessionID,
		Path:      filepath.Join(vaultRoot, ".asterlab", "traces", sessionID+".jsonl"),
	}
}

func (l *TraceLogger) Record(ev TraceEvent) error {
	if strings.TrimSpace(l.RootPath) == "" || strings.TrimSpace(l.SessionID) == "" {
		return errors.New("vaultRoot and sessionID required")
	}
	if ev.Kind != "" && !validTraceKinds[ev.Kind] {
		return fmt.Errorf("invalid trace kind %q", ev.Kind)
	}
	if ev.SessionID == "" {
		ev.SessionID = l.SessionID
	}
	if ev.Timestamp == "" {
		ev.Timestamp = time.Now().UTC().Format(time.RFC3339Nano)
	}
	if err := os.MkdirAll(filepath.Dir(l.Path), 0o755); err != nil {
		return err
	}
	b, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(l.Path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func (l *TraceLogger) ReadAll() ([]TraceEvent, error) {
	f, err := os.Open(l.Path)
	if err != nil {
		if os.IsNotExist(err) {
			return []TraceEvent{}, nil
		}
		return nil, err
	}
	defer f.Close()
	var out []TraceEvent
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 10*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var ev TraceEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			return nil, fmt.Errorf("parse %s: %w", l.Path, err)
		}
		out = append(out, ev)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (l *TraceLogger) Summarize() (TraceSummary, error) {
	events, err := l.ReadAll()
	if err != nil {
		return TraceSummary{}, err
	}
	var s TraceSummary
	turns := map[string]bool{}
	var toolMs int64
	for _, ev := range events {
		s.TotalEvents++
		if ev.TurnID != "" {
			turns[ev.TurnID] = true
		}
		s.TotalInputTokens += ev.InputTokens
		s.TotalCachedTokens += ev.CachedTokens
		if ev.Kind == "tool" {
			s.ToolCalls++
			toolMs += ev.DurationMs
			if ev.IsError {
				s.ToolErrors++
			}
		}
	}
	s.TotalTurns = len(turns)
	if s.ToolCalls > 0 {
		s.AvgToolMs = float64(toolMs) / float64(s.ToolCalls)
	}
	if s.TotalInputTokens > 0 {
		s.CacheHitRate = float64(s.TotalCachedTokens) / float64(s.TotalInputTokens)
	}
	return s, nil
}
