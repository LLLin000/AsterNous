package lifecyclepoc

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// thinEvent demonstrates the minimal stdlib baseline for append-only session +
// approval state. Measuring its LoC clarifies how much general runtime machinery
// (streaming tool-call assembly, multi-provider quirks, compaction, steering,
// tool-result spillover, and gate host) would still have to be built by hand.
type thinEvent struct {
	Type    string `json:"type"` // "pending_edit" | "approved" | "committed"
	DocPath string `json:"doc_path"`
	Content string `json:"content"`
}

type thinHarness struct {
	logPath string
}

func (h *thinHarness) append(ev thinEvent) error {
	f, err := os.OpenFile(h.logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	b, _ := json.Marshal(ev)
	_, err = f.Write(append(b, '\n'))
	return err
}

func (h *thinHarness) recoverPending() (*thinEvent, error) {
	f, err := os.Open(h.logPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var pending *thinEvent
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var ev thinEvent
		if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
			return nil, err
		}
		switch ev.Type {
		case "pending_edit":
			cp := ev
			pending = &cp
		case "committed":
			pending = nil
		}
	}
	return pending, sc.Err()
}

func TestThinBaseline_PauseResumeAndCrashRecovery(t *testing.T) {
	dir := t.TempDir()
	docPath := filepath.Join(dir, "exp.asterml")
	_ = os.WriteFile(docPath, []byte("replicates: 3\n"), 0o644)

	h1 := &thinHarness{logPath: filepath.Join(dir, "session.jsonl")}
	if err := h1.append(thinEvent{Type: "pending_edit", DocPath: docPath, Content: "replicates: 4\n"}); err != nil {
		t.Fatal(err)
	}

	// Simulated crash & restart with fresh instance.
	h2 := &thinHarness{logPath: filepath.Join(dir, "session.jsonl")}
	pending, err := h2.recoverPending()
	if err != nil || pending == nil {
		t.Fatalf("recoverPending failed: pending=%+v err=%v", pending, err)
	}
	if err := os.WriteFile(pending.DocPath, []byte(pending.Content), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := h2.append(thinEvent{Type: "committed", DocPath: pending.DocPath}); err != nil {
		t.Fatal(err)
	}

	after, err := h2.recoverPending()
	if err != nil || after != nil {
		t.Fatalf("expected no pending edit after commit, got %+v err=%v", after, err)
	}
	got, _ := os.ReadFile(docPath)
	if string(got) != "replicates: 4\n" {
		t.Fatalf("unexpected file content: %q", string(got))
	}
}
