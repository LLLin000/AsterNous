package tx

import (
	"math"
	"path/filepath"
	"strings"
	"testing"
)

func contents(entries []SessionEntry) []string {
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.Content
		if e.Kind == "branch" {
			out[i] = "branch:" + e.Label
		}
	}
	return out
}

func TestSessionTreeBranchRewindReopen(t *testing.T) {
	vault := t.TempDir()
	tree, err := OpenSessionTree(vault, "s1")
	if err != nil {
		t.Fatal(err)
	}
	wantPath := filepath.Join(vault, ".asterlab", "sessions", "s1.jsonl")
	if tree.Path != wantPath {
		t.Fatalf("path = %q, want %q", tree.Path, wantPath)
	}

	rootID, err := tree.Append(SessionEntry{Kind: "user", Role: "user", Content: "root"})
	if err != nil {
		t.Fatal(err)
	}
	planAID, err := tree.Append(SessionEntry{Kind: "assistant", Role: "assistant", Content: "Plan A"})
	if err != nil {
		t.Fatal(err)
	}
	branchID, err := tree.Branch(rootID, "Plan B")
	if err != nil {
		t.Fatal(err)
	}
	if e, _ := tree.Lineage(branchID); len(e) == 0 || e[len(e)-1].Kind != "branch" || e[len(e)-1].ParentID != rootID {
		t.Fatalf("branch lineage = %+v", e)
	}
	planBID, err := tree.Append(SessionEntry{Kind: "assistant", Role: "assistant", Content: "Plan B"})
	if err != nil {
		t.Fatal(err)
	}

	// Plan B lineage: root -> branch -> Plan B (Plan A untouched).
	lin, err := tree.Lineage(planBID)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(contents(lin), "|"); got != "root|branch:Plan B|Plan B" {
		t.Fatalf("Plan B lineage = %q", got)
	}

	if err := tree.Rewind(planAID); err != nil {
		t.Fatal(err)
	}
	if tree.ActiveLeaf() != planAID {
		t.Fatalf("ActiveLeaf after rewind = %q, want %q", tree.ActiveLeaf(), planAID)
	}
	if err := tree.Rewind("does-not-exist"); err == nil {
		t.Fatal("expected rewind error for missing entry")
	}
	if _, err := tree.Branch("does-not-exist", "x"); err == nil {
		t.Fatal("expected branch error for missing entry")
	}

	// Reopen from disk: active leaf replays to Plan A, no history lost.
	tree2, err := OpenSessionTree(vault, "s1")
	if err != nil {
		t.Fatal(err)
	}
	if tree2.ActiveLeaf() != planAID {
		t.Fatalf("reopened ActiveLeaf = %q, want %q", tree2.ActiveLeaf(), planAID)
	}
	lin, err = tree2.Lineage("")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(contents(lin), "|"); got != "root|Plan A" {
		t.Fatalf("reopened active lineage = %q, want root|Plan A", got)
	}
	lin, err = tree2.Lineage(planBID)
	if err != nil {
		t.Fatalf("Plan B history lost after reopen/rewind: %v", err)
	}
	if got := strings.Join(contents(lin), "|"); got != "root|branch:Plan B|Plan B" {
		t.Fatalf("reopened Plan B lineage = %q", got)
	}

	// Append after rewind continues from Plan A, not Plan B.
	nextID, err := tree2.Append(SessionEntry{Kind: "assistant", Content: "after rewind"})
	if err != nil {
		t.Fatal(err)
	}
	lin, err = tree2.Lineage(nextID)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(contents(lin), "|"); got != "root|Plan A|after rewind" {
		t.Fatalf("post-rewind lineage = %q", got)
	}
}

func TestTraceLoggerRecordReadAllSummarize(t *testing.T) {
	vault := t.TempDir()
	log := NewTraceLogger(vault, "s1")
	wantPath := filepath.Join(vault, ".asterlab", "traces", "s1.jsonl")
	if log.Path != wantPath {
		t.Fatalf("path = %q, want %q", log.Path, wantPath)
	}
	events := []TraceEvent{
		{TurnID: "t1", Kind: "llm", DurationMs: 200, InputTokens: 100, CachedTokens: 80, OutputTokens: 10},
		{TurnID: "t1", Kind: "tool", ToolName: "read", DurationMs: 50},
		{TurnID: "t2", Kind: "tool", ToolName: "read", DurationMs: 150, IsError: true, ErrorCode: "HASH_MISMATCH"},
		{TurnID: "t2", Kind: "compact", DurationMs: 30},
	}
	for _, ev := range events {
		if err := log.Record(ev); err != nil {
			t.Fatal(err)
		}
	}

	got, err := log.ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(events) {
		t.Fatalf("ReadAll len = %d, want %d", len(got), len(events))
	}
	if got[0].SessionID != "s1" || got[0].Timestamp == "" {
		t.Fatalf("Record did not fill session/timestamp: %+v", got[0])
	}

	s, err := log.Summarize()
	if err != nil {
		t.Fatal(err)
	}
	if s.TotalEvents != 4 || s.TotalTurns != 2 || s.ToolCalls != 2 || s.ToolErrors != 1 {
		t.Fatalf("summary counts = %+v", s)
	}
	if s.AvgToolMs != 100 {
		t.Fatalf("AvgToolMs = %v, want 100", s.AvgToolMs)
	}
	if s.TotalInputTokens != 100 || s.TotalCachedTokens != 80 {
		t.Fatalf("tokens = %+v", s)
	}
	if math.Abs(s.CacheHitRate-0.8) > 1e-9 {
		t.Fatalf("CacheHitRate = %v, want 0.8 (80/100)", s.CacheHitRate)
	}

	// Empty logger: zero summary, no divide-by-zero.
	empty := NewTraceLogger(t.TempDir(), "none")
	s, err = empty.Summarize()
	if err != nil {
		t.Fatal(err)
	}
	if s.TotalEvents != 0 || s.CacheHitRate != 0 || s.AvgToolMs != 0 {
		t.Fatalf("empty summary = %+v", s)
	}
}
