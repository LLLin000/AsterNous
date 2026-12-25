package compaction

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"
)

func TestToolClearPreservesLatestAndCursorPrefixLock(t *testing.T) {
	longRead := strings.Repeat("reagent data row 1234567890\n", 40) // > 600 chars
	msgs := []*schema.Message{
		schema.UserMessage("read files"),
		{Role: schema.Tool, ToolCallID: "c1", ToolName: "read", Content: longRead},
		{Role: schema.Tool, ToolCallID: "c2", ToolName: "read", Content: "short ok"},
		{Role: schema.Tool, ToolCallID: "c3", ToolName: "read", Content: longRead},
		{Role: schema.Tool, ToolCallID: "c4", ToolName: "read", Content: longRead},
		{Role: schema.Tool, ToolCallID: "c5", ToolName: "read", Content: longRead},
		{Role: schema.Tool, ToolCallID: "c6", ToolName: "read", Content: longRead},
	}

	tmp := t.TempDir()
	res1, err := ClearOldToolOutputs(msgs, ToolClearConfig{
		KeepLatest:     3,
		MinChars:       600,
		ClearedThrough: -1,
		ArchiveFn:      FileToolArchiver(tmp, "sess-1"),
	})
	if err != nil {
		t.Fatalf("ClearOldToolOutputs pass 1 failed: %v", err)
	}
	// Latest 3 tool msgs are c4, c5, c6 (indices 4,5,6). Eligible are c1(1), c2(2), c3(3).
	// c2 is short -> skipped. c1 and c3 are cleared.
	if res1.ClearedCount != 2 {
		t.Fatalf("ClearedCount = %d, want 2", res1.ClearedCount)
	}
	if res1.NewClearedThrough != 3 {
		t.Fatalf("NewClearedThrough = %d, want 3", res1.NewClearedThrough)
	}
	if res1.SavedBytes <= 0 {
		t.Fatalf("expected positive SavedBytes, got %d", res1.SavedBytes)
	}
	if !strings.HasPrefix(res1.Messages[1].Content, archivedOutputPrefix) {
		t.Fatalf("expected c1 archived, got %q", res1.Messages[1].Content)
	}
	if res1.Messages[2].Content != "short ok" {
		t.Fatalf("short tool output should stay intact, got %q", res1.Messages[2].Content)
	}
	if res1.Messages[4].Content != longRead || res1.Messages[6].Content != longRead {
		t.Fatalf("latest 3 tool outputs must stay intact")
	}

	// Verify archive file actually exists on disk.
	archDir := filepath.Join(tmp, ".asterlab", "sessions", "sess-1.tool_archive")
	entries, err := os.ReadDir(archDir)
	if err != nil || len(entries) != 2 {
		t.Fatalf("expected 2 archived files in %s, got len=%d err=%v", archDir, len(entries), err)
	}

	// Pass 2: append one more tool call and mutate index 2 artificially to prove cursor lock
	// does NOT rewrite index <= ClearedThrough (KV-Cache prefix stability).
	pass2Msgs := append(append([]*schema.Message(nil), res1.Messages...), &schema.Message{
		Role: schema.Tool, ToolCallID: "c7", ToolName: "read", Content: longRead,
	})
	pass2Msgs[2] = &schema.Message{Role: schema.Tool, ToolCallID: "c2", ToolName: "read", Content: longRead}
	res2, err := ClearOldToolOutputs(pass2Msgs, ToolClearConfig{
		KeepLatest:     3,
		MinChars:       600,
		ClearedThrough: res1.NewClearedThrough,
		ArchiveFn:      FileToolArchiver(tmp, "sess-1"),
	})
	if err != nil {
		t.Fatalf("pass 2 failed: %v", err)
	}
	// Index 2 is <= ClearedThrough(3) so MUST NOT be touched; only index 4 (c4) should be cleared.
	if res2.ClearedCount != 1 || res2.NewClearedThrough != 4 {
		t.Fatalf("pass 2: ClearedCount=%d NewClearedThrough=%d, want 1 and 4", res2.ClearedCount, res2.NewClearedThrough)
	}
	if res2.Messages[2].Content != longRead {
		t.Fatalf("cursor lock violated: index 2 <= ClearedThrough was modified")
	}
}

func TestOutboundEstimatorAndHysteresisGate(t *testing.T) {
	est := NewOutboundEstimator()
	msgs := []*schema.Message{
		schema.UserMessage("请帮我设计一个96孔板CCK-8细胞活力实验，目标浓度 10 uM 和 50 ug/mL"),
		schema.AssistantMessage("好的，先检查现有实验笔记与试剂库存。", nil),
	}
	raw := EstimateRawTokens(msgs, "system prompt")
	if raw <= 10 {
		t.Fatalf("expected reasonable CJK token estimate, got %d", raw)
	}

	// Simulate provider reporting 1.4x actual tokens vs raw estimate.
	est.ObserveActual("claude-sonnet", 1000, 1400)
	if f := est.ScaleFactor("claude-sonnet"); f < 1.35 || f > 1.45 {
		t.Fatalf("expected calibrated scale ~1.4, got %f", f)
	}
	if est.Estimate("claude-sonnet", msgs, "system prompt") <= raw {
		t.Fatalf("calibrated estimate should reflect upward scale factor")
	}

	gate := NewCompactionGate()
	gate.RecordPromptUsage(82000)
	// Context window 100k, threshold 0.8 -> 80k. Even if heuristic says 60k, usage anchor 82k triggers.
	ok, reason := gate.ShouldCompact(60000, 100000, 0.8)
	if !ok || reason != "threshold_exceeded" {
		t.Fatalf("expected usage-anchored compaction trigger, got (%v, %s)", ok, reason)
	}

	// Record a low-yield compaction (82k -> 81.5k, saved 500 < 10%) -> pauses until +min(50k, 10% window) = +10k => 91.5k.
	lowYield := gate.RecordCompactionOutcome(82000, 81500, 100000)
	if !lowYield {
		t.Fatalf("expected lowYield=true")
	}
	ok, reason = gate.ShouldCompact(85000, 100000, 0.8)
	if ok || reason != "hysteresis_paused" {
		t.Fatalf("expected hysteresis pause at 85k, got (%v, %s)", ok, reason)
	}
	// Once context grows past 91.5k, gate re-arms.
	ok, reason = gate.ShouldCompact(92000, 100000, 0.8)
	if !ok || reason != "threshold_exceeded" {
		t.Fatalf("expected re-arm at 92k, got (%v, %s)", ok, reason)
	}
}

func TestScientificIdentifiersAndFourSectionHandoff(t *testing.T) {
	msgs := []*schema.Message{
		schema.UserMessage("Verify DOI 10.1038/s41586-024-07123-4 and PMID: 38491234 with Cat# A12345 at 25 uM on plate_main_1."),
		schema.AssistantMessage("Checked block blk_prep_01.", nil),
		schema.UserMessage("Keep n = 6 replicates."),
		schema.AssistantMessage("Noted.", nil),
		schema.UserMessage("Continue next step."),
		schema.AssistantMessage("Done.", nil),
	}
	invs := ExtractInvariants(msgs, []Invariant{
		{Kind: "rejected_option", Value: "1:50 antibody dilution", Source: "workspace"},
		{Kind: "user_constraint", Value: "Never use PBS edge wells as blanks", Source: "workspace"},
	})
	var kinds = map[string]bool{}
	for _, inv := range invs {
		kinds[inv.Kind] = true
	}
	for _, want := range []string{"doi", "pmid", "catalog_no", "block_id", "quantity", "sample_count", "rejected_option"} {
		if !kinds[want] {
			t.Errorf("missing extracted invariant kind %q in %+v", want, invs)
		}
	}

	c := NewCompactor(Config{MaxMessages: 4, KeepRecent: 2})
	res, err := c.Compact(context.Background(), msgs, invs)
	if err != nil {
		t.Fatalf("Compact failed: %v", err)
	}
	idReport := VerifyIdentifierFidelity(invs, res.Messages)
	if !idReport.Passed {
		t.Fatalf("identifier fidelity failed: %+v", idReport)
	}

	// Check 4-section headings in default summarizer output & reminder helper.
	digest, err := DefaultScientificSummarizer(context.Background(), msgs[:4])
	if err != nil {
		t.Fatalf("summarizer failed: %v", err)
	}
	for _, sec := range []string{"## Active work", "## Constraints", "## Decisions", "## Context"} {
		if !strings.Contains(digest, sec) {
			t.Errorf("digest missing section %q:\n%s", sec, digest)
		}
	}
	rem := PostCompactionReminder(res)
	if !strings.Contains(rem, "<system-reminder>") || !strings.Contains(rem, "✗ 勿重试") {
		t.Errorf("unexpected post-compaction reminder: %q", rem)
	}
}
