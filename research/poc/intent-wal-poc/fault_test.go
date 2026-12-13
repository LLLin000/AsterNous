package intentwal

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sampleDoc = `# 免疫荧光实验

Incubate primary antibody overnight at 4C.

` + "```calculator\nid: calc-1\nreplicates: 3\nvol_per_well: 100 uL\n```" + "\n"

func setupVault(t *testing.T) (string, string, *LiveDocument) {
	t.Helper()
	vault := t.TempDir()
	_ = os.MkdirAll(filepath.Join(vault, ".asterlab", "cache"), 0o755)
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

func TestHybridEdit_HashlineAndStableBlockID(t *testing.T) {
	_, _, doc := setupVault(t)
	lines := strings.Split(doc.Buffer, "\n")
	anchor := HashlineTag(3, lines[2])

	out, err := ApplyHybridEdit(doc.Buffer, []EditOp{
		{Anchor: anchor, Replacement: "Incubate primary antibody for 12h at 4C."},
		{TargetBlockID: "calc-1", Field: "replicates", Value: "4"},
	})
	if err != nil {
		t.Fatalf("ApplyHybridEdit: %v", err)
	}
	if !strings.Contains(out, "12h at 4C") || !strings.Contains(out, "replicates: 4") {
		t.Fatalf("unexpected edited output:\n%s", out)
	}

	// Wrong hashline anchor must fail fast.
	if _, err := ApplyHybridEdit(doc.Buffer, []EditOp{{Anchor: "3:0000", Replacement: "x"}}); err == nil {
		t.Fatal("expected hashline mismatch error")
	}
}

func TestFault1_CrashAfterAtomicWrite_ZeroDuplicateOnRecover(t *testing.T) {
	vault, docPath, doc := setupVault(t)
	g1 := NewHarnessGate(vault, func(string) bool { return true })
	g1.InjectCrashAfterWrite = true

	_, err := g1.ExecuteEdit(doc, doc.DiskHash, "idem-crash-1", []EditOp{
		{TargetBlockID: "calc-1", Field: "replicates", Value: "4"},
	})
	if !errors.Is(err, ErrSimulatedCrash) {
		t.Fatalf("expected ErrSimulatedCrash, got %v", err)
	}
	if g1.DiskWrites != 1 {
		t.Fatalf("expected 1 disk write before crash, got %d", g1.DiskWrites)
	}

	// Restart: fresh gate recovers PENDING intent against disk hash.
	g2 := NewHarnessGate(vault, func(string) bool { return true })
	reconciled, err := g2.Recover()
	if err != nil || reconciled != 1 {
		t.Fatalf("Recover: reconciled=%d err=%v", reconciled, err)
	}

	// Re-submitting same idempotency_key after recovery must deduplicate with 0 writes.
	doc2, _ := OpenLiveDocument(docPath)
	res, err := g2.ExecuteEdit(doc2, doc2.DiskHash, "idem-crash-1", []EditOp{
		{TargetBlockID: "calc-1", Field: "replicates", Value: "4"},
	})
	if err != nil {
		t.Fatalf("ExecuteEdit after recover: %v", err)
	}
	if !res.Deduplicated || g2.DiskWrites != 0 {
		t.Fatalf("expected deduplicated=true and 0 disk writes, got %+v writes=%d", res, g2.DiskWrites)
	}
}

func TestFault2_WipeCachePreservesWALIdempotency(t *testing.T) {
	vault, docPath, doc := setupVault(t)
	g := NewHarnessGate(vault, func(string) bool { return true })

	res1, err := g.ExecuteEdit(doc, doc.DiskHash, "idem-cache-1", []EditOp{
		{TargetBlockID: "calc-1", Field: "replicates", Value: "5"},
	})
	if err != nil || res1.WritesCount != 1 {
		t.Fatalf("initial commit failed: res=%+v err=%v", res1, err)
	}

	// Wipe .asterlab/cache completely!
	if err := os.RemoveAll(filepath.Join(vault, ".asterlab", "cache")); err != nil {
		t.Fatal(err)
	}

	doc2, _ := OpenLiveDocument(docPath)
	res2, err := g.ExecuteEdit(doc2, doc2.DiskHash, "idem-cache-1", []EditOp{
		{TargetBlockID: "calc-1", Field: "replicates", Value: "5"},
	})
	if err != nil || !res2.Deduplicated || res2.WritesCount != 0 {
		t.Fatalf("expected idempotency preserved after cache wipe, got res=%+v err=%v", res2, err)
	}
}

func TestFault3_ExternalConcurrentEditBlocked(t *testing.T) {
	vault, docPath, doc := setupVault(t)
	staleHash := doc.DiskHash
	// Out-of-band edit on disk.
	_ = os.WriteFile(docPath, []byte(strings.ReplaceAll(sampleDoc, "replicates: 3", "replicates: 6")), 0o644)

	g := NewHarnessGate(vault, func(string) bool { return true })
	_, err := g.ExecuteEdit(doc, staleHash, "idem-ext-1", []EditOp{
		{TargetBlockID: "calc-1", Field: "replicates", Value: "4"},
	})
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict, got %v", err)
	}
	if g.DiskWrites != 0 {
		t.Fatalf("silent overwrite occurred!")
	}
}

func TestFault4_DirtyLiveDocumentBlocked(t *testing.T) {
	vault, _, doc := setupVault(t)
	doc.EditUnsaved(sampleDoc + "\n# unsaved user note\n")

	notice, err := doc.RefreshContext()
	if err != nil || !notice.UnsavedDraft {
		t.Fatalf("expected UnsavedDraft notice, got %+v err=%v", notice, err)
	}

	g := NewHarnessGate(vault, func(string) bool { return true })
	_, err = g.ExecuteEdit(doc, doc.DiskHash, "idem-dirty-1", []EditOp{
		{TargetBlockID: "calc-1", Field: "replicates", Value: "4"},
	})
	if !errors.Is(err, ErrUnsavedDraft) {
		t.Fatalf("expected ErrUnsavedDraft, got %v", err)
	}
}

func TestFault5_UserUndoAwareness(t *testing.T) {
	vault, docPath, doc := setupVault(t)
	g := NewHarnessGate(vault, func(string) bool { return true })
	if _, err := g.ExecuteEdit(doc, doc.DiskHash, "idem-undo-1", []EditOp{
		{TargetBlockID: "calc-1", Field: "replicates", Value: "4"},
	}); err != nil {
		t.Fatal(err)
	}

	// User hits Undo externally, reverting file to original content.
	if err := os.WriteFile(docPath, []byte(sampleDoc), 0o644); err != nil {
		t.Fatal(err)
	}

	notice, err := doc.RefreshContext()
	if err != nil || !notice.UserUndidAI {
		t.Fatalf("expected UserUndidAI notice, got %+v err=%v", notice, err)
	}
	t.Logf("Undo detected: %s", notice.Message)
}
