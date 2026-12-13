package tx

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sampleDoc = "# Experiment\n\nIncubate overnight at 4C.\n\n```calculator\nid: calc-1\nreplicates: 3\nvol_per_well: 100 uL\n```\n"

func setupVault(t *testing.T) (string, string, *LiveDocument) {
	t.Helper()
	vault := t.TempDir()
	if err := os.MkdirAll(filepath.Join(vault, ".asterlab", "cache"), 0o755); err != nil {
		t.Fatal(err)
	}
	docPath := filepath.Join(vault, "exp.asterml")
	if err := os.WriteFile(docPath, []byte(sampleDoc), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := OpenLiveDocument(docPath)
	if err != nil {
		t.Fatal(err)
	}
	return vault, docPath, doc
}

func TestHybridEditHashlineAndStableBlockID(t *testing.T) {
	_, _, doc := setupVault(t)
	lines := strings.Split(doc.Buffer, "\n")
	out, err := ApplyHybridEdit(doc.Buffer, []EditOp{
		{Anchor: HashlineTag(3, lines[2]), Replacement: "Incubate for 12h at 4C."},
		{TargetBlockID: "calc-1", Field: "replicates", Value: "4"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "12h at 4C") || !strings.Contains(out, "replicates: 4") {
		t.Fatalf("unexpected edit:\n%s", out)
	}
	if _, err := ApplyHybridEdit(doc.Buffer, []EditOp{{Anchor: "3:0000", Replacement: "x"}}); err == nil {
		t.Fatal("expected hashline mismatch")
	}
	if _, err := ApplyHybridEdit(sampleDoc[:strings.Index(sampleDoc, "```calculator")], nil); err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyHybridEdit("```x\na: 1\n", nil); err == nil {
		t.Fatal("expected unbalanced fence error")
	}
	diff := UnifiedDiff("one\ntwo\n", "one\nchanged\n", "doc.md")
	if !strings.Contains(diff, "--- a/doc.md") || !strings.Contains(diff, "+++ b/doc.md") || !strings.Contains(diff, "-two") || !strings.Contains(diff, "+changed") {
		t.Fatalf("bad unified diff:\n%s", diff)
	}
}

func TestCrashAfterAtomicWriteRecoverDeduplicates(t *testing.T) {
	vault, docPath, doc := setupVault(t)
	g := NewHarnessGate(vault, func(string) bool { return true })
	g.InjectCrashAfterWrite = true
	_, err := g.ExecuteEdit(doc, doc.DiskHash, "crash-key", []EditOp{{TargetBlockID: "calc-1", Field: "replicates", Value: "4"}})
	if !errors.Is(err, ErrSimulatedCrash) || g.DiskWrites != 1 {
		t.Fatalf("crash=%v writes=%d", err, g.DiskWrites)
	}
	g2 := NewHarnessGate(vault, nil)
	n, err := g2.Recover()
	if err != nil || n != 1 {
		t.Fatalf("Recover=%d, %v", n, err)
	}
	doc2, err := OpenLiveDocument(docPath)
	if err != nil {
		t.Fatal(err)
	}
	result, err := g2.ExecuteEdit(doc2, doc2.DiskHash, "crash-key", []EditOp{{TargetBlockID: "calc-1", Field: "replicates", Value: "4"}})
	if err != nil || !result.Deduplicated || g2.DiskWrites != 0 {
		t.Fatalf("result=%+v writes=%d err=%v", result, g2.DiskWrites, err)
	}
}

func TestCacheWipePreservesWALIdempotency(t *testing.T) {
	vault, docPath, doc := setupVault(t)
	g := NewHarnessGate(vault, func(string) bool { return true })
	if _, err := g.ExecuteEdit(doc, doc.DiskHash, "cache-key", []EditOp{{TargetBlockID: "calc-1", Field: "replicates", Value: "5"}}); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(vault, ".asterlab", "cache")); err != nil {
		t.Fatal(err)
	}
	if g.WALPath != filepath.Join(vault, ".asterlab", "tx", "wal.jsonl") {
		t.Fatalf("wrong WAL path: %s", g.WALPath)
	}
	doc2, err := OpenLiveDocument(docPath)
	if err != nil {
		t.Fatal(err)
	}
	result, err := g.ExecuteEdit(doc2, doc2.DiskHash, "cache-key", nil)
	if err != nil || !result.Deduplicated || result.WritesCount != 0 {
		t.Fatalf("result=%+v err=%v", result, err)
	}
}

func TestExternalEditConflictAndDirtyDraft(t *testing.T) {
	vault, path, doc := setupVault(t)
	staleHash := doc.DiskHash
	changed := strings.ReplaceAll(sampleDoc, "replicates: 3", "replicates: 6")
	if err := os.WriteFile(path, []byte(changed), 0o644); err != nil {
		t.Fatal(err)
	}
	g := NewHarnessGate(vault, func(string) bool { return true })
	_, err := g.ExecuteEdit(doc, staleHash, "external-key", []EditOp{{TargetBlockID: "calc-1", Field: "replicates", Value: "4"}})
	if !errors.Is(err, ErrConflict) || g.DiskWrites != 0 {
		t.Fatalf("err=%v writes=%d", err, g.DiskWrites)
	}
	doc.EditUnsaved(sampleDoc + "unsaved\n")
	notice, err := doc.RefreshContext()
	if err != nil || !notice.UnsavedDraft {
		t.Fatalf("notice=%+v err=%v", notice, err)
	}
	_, err = g.ExecuteEdit(doc, doc.DiskHash, "dirty-key", nil)
	if !errors.Is(err, ErrUnsavedDraft) {
		t.Fatalf("expected ErrUnsavedDraft, got %v", err)
	}
}

func TestUserUndoNoticeAndModeLabShield(t *testing.T) {
	vault, path, doc := setupVault(t)
	g := NewHarnessGate(vault, func(string) bool { return true })
	if _, err := g.ExecuteEdit(doc, doc.DiskHash, "undo-key", []EditOp{{TargetBlockID: "calc-1", Field: "replicates", Value: "4"}}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(sampleDoc), 0o644); err != nil {
		t.Fatal(err)
	}
	notice, err := doc.RefreshContext()
	if err != nil || !notice.UserUndidAI {
		t.Fatalf("notice=%+v err=%v", notice, err)
	}
	g.ModeLab = true
	_, err = g.ExecuteEdit(doc, doc.DiskHash, "shield-key", nil)
	if !errors.Is(err, ErrModeLabShield) {
		t.Fatalf("expected shield, got %v", err)
	}
}

func TestDiskCheckPointStoreRoundTrip(t *testing.T) {
	store := NewDiskCheckPointStore(t.TempDir())
	ctx := context.Background()
	if _, found, err := store.Get(ctx, "state"); err != nil || found {
		t.Fatalf("missing Get: found=%v err=%v", found, err)
	}
	want := []byte("checkpoint bytes")
	if err := store.Set(ctx, "state", want); err != nil {
		t.Fatal(err)
	}
	got, found, err := store.Get(ctx, "state")
	if err != nil || !found || string(got) != string(want) {
		t.Fatalf("Get=%q found=%v err=%v", got, found, err)
	}
	if err := store.Delete(ctx, "state"); err != nil {
		t.Fatal(err)
	}
	if _, found, err := store.Get(ctx, "state"); err != nil || found {
		t.Fatalf("after Delete found=%v err=%v", found, err)
	}
	if err := store.Set(ctx, "../escape", want); err == nil {
		t.Fatal("expected invalid checkpoint ID")
	}
}
