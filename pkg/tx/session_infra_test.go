package tx

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSessionEntryExtendedFieldsAndLegacyCompatibility(t *testing.T) {
	vault := t.TempDir()
	tree, err := OpenSessionTree(vault, "ext-1")
	if err != nil {
		t.Fatal(err)
	}
	uID, err := tree.Append(SessionEntry{
		Kind:        "user",
		Role:        "user",
		Content:     "Check @PBS\n<referenced_objects>raw</referenced_objects>\n<system-reminder>L1</system-reminder>",
		DisplayText: "Check @PBS",
		DocID:       "doc-qpcr-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tree.Append(SessionEntry{
		Kind:        "tool",
		Role:        "tool",
		ToolCallID:  "tc-1",
		ToolName:    "edit",
		Content:     `{"ok":true}`,
		DiffPreview: "@@ -1 +1 @@\n-old\n+new",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tree.Append(SessionEntry{
		Kind:      "assistant",
		Role:      "assistant",
		Content:   "Partial output",
		Reasoning: "Thinking...",
		Cancelled: true,
		Usage: &TurnUsageRecord{
			InputTokens:      1200,
			OutputTokens:     350,
			CacheReadTokens:  800,
			CacheWriteTokens: 200,
			CostUSD:          0.0123,
			FirstTokenMs:     140,
			DurationMs:       980,
			ModelID:          "claude-sonnet-4-6",
		},
	}); err != nil {
		t.Fatal(err)
	}

	reopened, err := OpenSessionTree(vault, "ext-1")
	if err != nil {
		t.Fatal(err)
	}
	lin, err := reopened.Lineage("")
	if err != nil {
		t.Fatal(err)
	}
	if len(lin) != 3 {
		t.Fatalf("len(lin) = %d, want 3", len(lin))
	}
	if lin[0].ID != uID || lin[0].DisplayText != "Check @PBS" || lin[0].DocID != "doc-qpcr-1" {
		t.Fatalf("user entry mismatch: %+v", lin[0])
	}
	if lin[1].DiffPreview != "@@ -1 +1 @@\n-old\n+new" {
		t.Fatalf("tool diff_preview mismatch: %+v", lin[1])
	}
	if !lin[2].Cancelled || lin[2].Usage == nil || lin[2].Usage.ModelID != "claude-sonnet-4-6" || lin[2].Usage.CacheWriteTokens != 200 {
		t.Fatalf("assistant entry mismatch: %+v", lin[2])
	}

	// Legacy JSONL without any new optional fields must still load 100% cleanly.
	legacyPath := filepath.Join(vault, ".asterlab", "sessions", "legacy-1.jsonl")
	legacyLine := `{"entry_id":"e1","kind":"user","role":"user","content":"legacy hello","timestamp":"2026-01-01T00:00:00Z"}` + "\n"
	if err := os.WriteFile(legacyPath, []byte(legacyLine), 0o644); err != nil {
		t.Fatal(err)
	}
	legacyTree, err := OpenSessionTree(vault, "legacy-1")
	if err != nil {
		t.Fatalf("legacy OpenSessionTree failed: %v", err)
	}
	legacyLin, err := legacyTree.Lineage("")
	if err != nil || len(legacyLin) != 1 || legacyLin[0].Content != "legacy hello" {
		t.Fatalf("legacy lineage mismatch: %+v err=%v", legacyLin, err)
	}
}

func TestRenameSessionRespectsUserOverAutoAndPreservesActiveLeaf(t *testing.T) {
	vault := t.TempDir()
	tree, err := OpenSessionTree(vault, "ren-1")
	if err != nil {
		t.Fatal(err)
	}
	leaf1, err := tree.Append(SessionEntry{Kind: "user", Role: "user", Content: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	sessDir := filepath.Join(vault, ".asterlab", "sessions")

	if err := RenameSession(sessDir, "ren-1", "Auto Title 1", "auto"); err != nil {
		t.Fatal(err)
	}
	title, src, _, err := ReadSessionMeta(sessDir, "ren-1")
	if err != nil || title != "Auto Title 1" || src != "auto" {
		t.Fatalf("after auto rename: title=%q src=%q err=%v", title, src, err)
	}

	if err := RenameSession(sessDir, "ren-1", "User Custom Title", "user"); err != nil {
		t.Fatal(err)
	}
	title, src, _, err = ReadSessionMeta(sessDir, "ren-1")
	if err != nil || title != "User Custom Title" || src != "user" {
		t.Fatalf("after user rename: title=%q src=%q err=%v", title, src, err)
	}

	// Auto rename MUST NOT overwrite an existing "user" title!
	if err := RenameSession(sessDir, "ren-1", "Auto Overwrite Attempt", "auto"); err != nil {
		t.Fatal(err)
	}
	title, src, _, err = ReadSessionMeta(sessDir, "ren-1")
	if err != nil || title != "User Custom Title" || src != "user" {
		t.Fatalf("auto overwrote user title! title=%q src=%q err=%v", title, src, err)
	}

	// Reopening tree must keep ActiveLeaf pointing to the conversation entry, NOT session_meta.
	reopened, err := OpenSessionTree(vault, "ren-1")
	if err != nil {
		t.Fatal(err)
	}
	if reopened.ActiveLeaf() != leaf1 {
		t.Fatalf("ActiveLeaf = %q, want %q", reopened.ActiveLeaf(), leaf1)
	}
}

func TestDeleteSessionRemovesJSONLAndSubagents(t *testing.T) {
	sessDir := t.TempDir()
	jsonl := filepath.Join(sessDir, "del-1.jsonl")
	subDir := filepath.Join(sessDir, "del-1.subagents")
	subFile := filepath.Join(subDir, "sub-1.jsonl")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(jsonl, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(subFile, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := DeleteSession(sessDir, "../escape"); err == nil {
		t.Fatal("expected error for path traversal sessionID")
	}
	if err := DeleteSession(sessDir, "del-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(jsonl); !os.IsNotExist(err) {
		t.Fatalf("expected %s deleted", jsonl)
	}
	if _, err := os.Stat(subDir); !os.IsNotExist(err) {
		t.Fatalf("expected %s deleted", subDir)
	}
}

func TestListLeavesAndResetRoot(t *testing.T) {
	vault := t.TempDir()
	tree, err := OpenSessionTree(vault, "leaves-1")
	if err != nil {
		t.Fatal(err)
	}
	rootID, _ := tree.Append(SessionEntry{Kind: "user", Role: "user", Content: "root prompt", DisplayText: "root prompt"})
	leafA, _ := tree.Append(SessionEntry{Kind: "assistant", Role: "assistant", Content: "Answer A"})

	if _, err := tree.Branch(rootID, "方案 B"); err != nil {
		t.Fatal(err)
	}
	leafB, _ := tree.Append(SessionEntry{Kind: "assistant", Role: "assistant", Content: "Answer B"})

	leaves := tree.ListLeaves()
	if len(leaves) != 2 {
		t.Fatalf("expected 2 leaves, got %d: %+v", len(leaves), leaves)
	}
	foundA, foundB := false, false
	for _, lf := range leaves {
		if lf.EntryID == leafA {
			foundA = true
			if lf.Active || lf.Label != "主分支" || lf.Preview != "Answer A" {
				t.Fatalf("unexpected leafA: %+v", lf)
			}
		}
		if lf.EntryID == leafB {
			foundB = true
			if !lf.Active || lf.Label != "方案 B" || lf.Preview != "Answer B" {
				t.Fatalf("unexpected leafB: %+v", lf)
			}
		}
	}
	if !foundA || !foundB {
		t.Fatalf("missing leaves: foundA=%v foundB=%v", foundA, foundB)
	}

	// ResetRoot creates a new root branch with empty conversation history while preserving A and B.
	clearID, err := tree.ResetRoot("clear")
	if err != nil {
		t.Fatal(err)
	}
	if tree.ActiveLeaf() != clearID {
		t.Fatalf("ActiveLeaf after ResetRoot = %q, want %q", tree.ActiveLeaf(), clearID)
	}
	lin, err := tree.Lineage("")
	if err != nil || len(lin) != 1 || lin[0].Kind != "branch" {
		t.Fatalf("expected fresh single branch lineage after ResetRoot, got %+v err=%v", lin, err)
	}
	if len(tree.ListLeaves()) != 3 {
		t.Fatalf("expected 3 leaves after ResetRoot, got %d", len(tree.ListLeaves()))
	}
}

func TestStripSystemReminders(t *testing.T) {
	raw := "请帮我检查 @PBS 配方\n" +
		"<referenced_objects>\n[1] @PBS (pantry://item/pbs)\n1x PBS\n</referenced_objects>\n" +
		"<system-reminder>\n## L1 · Workspace\n</system-reminder>\n" +
		"<semantic-assist advisor=\"keyword\">\nADVISORY ONLY\n</semantic-assist>"
	got := StripSystemReminders(raw)
	if got != "请帮我检查 @PBS 配方" {
		t.Fatalf("StripSystemReminders = %q", got)
	}
	if strings.Contains(got, "<system-reminder>") || strings.Contains(got, "<semantic-assist") || strings.Contains(got, "<referenced_objects>") {
		t.Fatalf("tags leaked into stripped text: %q", got)
	}
}
