package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/eino/schema"

	"github.com/LLLin000/AsterCore/asterdoc"
	astercorehost "github.com/LLLin000/AsterNous/pkg/host/astercore"
	"github.com/LLLin000/AsterNous/pkg/source"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

func TestFormatHashlinesAndStripPrefixes(t *testing.T) {
	src := "---\nasterml: \"2.1\"\n---\n\n  replicates: 3\n"
	tag, numbered := FormatHashlines(src)
	if !strings.HasPrefix(tag, "#") || len(tag) != 5 {
		t.Fatalf("unexpected snapshot tag: %q", tag)
	}
	lines := strings.Split(numbered, "\n")
	if len(lines) != 5 {
		t.Fatalf("expected 5 numbered lines, got %d:\n%s", len(lines), numbered)
	}
	if !strings.Contains(numbered, "  replicates: 3") {
		t.Fatalf("numbered output did not preserve exact line text:\n%s", numbered)
	}
	if !strings.HasPrefix(lines[4], "5#"+LineHash("  replicates: 3")+"|   replicates: 3") {
		t.Fatalf("unexpected line 5 format: %q", lines[4])
	}

	// FormatHashlinesWithHeader + StripHashlinePrefixes round-trip preserves exact indentation.
	_, withHdr := FormatHashlinesWithHeader("protocol.asterml", src)
	if !strings.HasPrefix(withHdr, "[protocol.asterml"+tag+"]\n") {
		t.Fatalf("unexpected header:\n%s", withHdr)
	}
	stripped := StripHashlinePrefixes(withHdr)
	if stripped+"\n" != src {
		t.Fatalf("round-trip mismatch:\ngot:  %q\nwant: %q", stripped+"\n", src)
	}

	// Legacy tx.HashlineTag prefix also strips cleanly while keeping YAML indent.
	legacy := fmt.Sprintf("%s |     value: 3\n%s |     unit: wells", tx.HashlineTag(12, "    value: 3"), tx.HashlineTag(13, "    unit: wells"))
	if got := StripHashlinePrefixes(legacy); got != "    value: 3\n    unit: wells" {
		t.Fatalf("legacy strip mismatch: %q", got)
	}

	// Normal prose and numbered lists must NOT be stripped.
	normal := "1. First step\n2# not a hashline\n    value: 3"
	if got := StripHashlinePrefixes(normal); got != normal {
		t.Fatalf("normal text mutated by StripHashlinePrefixes: got %q want %q", got, normal)
	}
}

func TestApplyOMPEdits_ReplaceAppendFuzzyAndGuards(t *testing.T) {
	doc := `---
asterml: "2.1"
title: CCK-8 Assay
---

# Day 0
` + "```asterlab" + `
kind: param_table
id: assay_params
schema: 1
rows:
  - key: replicates
    label: Replicates
    value: 3
    unit: wells
` + "```" + `

# Day 1
Wash wells with PBS.
`

	// 1. Batch replace + append in ONE call (also stripping accidentally copied hashline prefixes).
	_, numbered := FormatHashlines(doc)
	var line14 string
	for _, ln := range strings.Split(numbered, "\n") {
		if strings.Contains(ln, "value: 3") {
			line14 = ln
			break
		}
	}
	next, err := ApplyOMPEdits(doc, []TextEdit{
		{OldText: line14, NewText: "    value: 4"},
		{OldText: "", NewText: "\n# Day 2 · 37°C 孵育\n置于 37°C 孵育 1 h。\n"},
	})
	if err != nil {
		t.Fatalf("ApplyOMPEdits batch failed: %v", err)
	}
	if !strings.Contains(next, "    value: 4\n") || !strings.Contains(next, "# Day 2 · 37°C 孵育") {
		t.Fatalf("unexpected batch output:\n%s", next)
	}

	// 2. Fuzzy indentation-normalized multi-line replace preserves target YAML indent.
	fuzzyOut, err := ApplyOMPEdits(doc, []TextEdit{
		{
			OldText: "label: Replicates\nvalue: 3",
			NewText: "label: BioReplicates\nvalue: 6",
		},
	})
	if err != nil {
		t.Fatalf("fuzzy indentation replace failed: %v", err)
	}
	if !strings.Contains(fuzzyOut, "    label: BioReplicates\n    value: 6\n") {
		t.Fatalf("fuzzy indentation not preserved:\n%s", fuzzyOut)
	}

	// 3. Fuzzy smart-quote & trailing-whitespace match.
	smartOut, err := ApplyOMPEdits(doc, []TextEdit{
		{OldText: "asterml: “2.1”   ", NewText: `asterml: "2.2"`},
	})
	if err != nil {
		t.Fatalf("fuzzy smart-quote replace failed: %v", err)
	}
	if !strings.Contains(smartOut, `asterml: "2.2"`) {
		t.Fatalf("smart-quote replacement failed:\n%s", smartOut)
	}

	// 4. Ambiguous match guard lists exact matching line numbers; all:true overrides.
	dupDoc := "step: alpha\nvalue: 1\nstep: beta\nvalue: 1\n"
	_, err = ApplyOMPEdits(dupDoc, []TextEdit{{OldText: "value: 1", NewText: "value: 2"}})
	if err == nil || !strings.Contains(err.Error(), "AMBIGUOUS_EDIT") || !strings.Contains(err.Error(), "2, 4") {
		t.Fatalf("expected AMBIGUOUS_EDIT listing lines 2, 4, got: %v", err)
	}
	allOut, err := ApplyOMPEdits(dupDoc, []TextEdit{{OldText: "value: 1", NewText: "value: 2", All: true}})
	if err != nil || strings.Count(allOut, "value: 2") != 2 {
		t.Fatalf("all:true replace failed: out=%q err=%v", allOut, err)
	}

	// 5. Missing text returns EDIT_NOT_FOUND with closest candidate line hint.
	_, err = ApplyOMPEdits(doc, []TextEdit{{OldText: "label: Replicatez_typo", NewText: "label: X"}})
	if err == nil || !strings.Contains(err.Error(), "EDIT_NOT_FOUND") || !strings.Contains(err.Error(), "closest match near line") {
		t.Fatalf("expected EDIT_NOT_FOUND with closest match hint, got: %v", err)
	}
}

func TestApplyHashlinePatch_AllOpsAndStaleGuards(t *testing.T) {
	src := "line1\nline2\nline3\nline4\nline5\nline6\n"
	tag := SnapshotTag(src)
	h2 := LineHash("line2")
	h4 := LineHash("line4")
	h5 := LineHash("line5")

	// Multi-op patch using original 1-indexed line numbers (never hunk-shifted):
	// - Insert at head (<1)
	// - Replace single line 2 with hash check
	// - Insert after line 3
	// - Cut lines 4..5 with hash checks
	// - Append at tail (>$)
	patch := fmt.Sprintf(`[notes.asterml%s]
PUT <1:
+header0
PUT 2#%s:
+line2_a
+line2_b
PUT >3:
+after3
CUT 4#%s.=5#%s
PUT >$:
+tail_end
`, tag, h2, h4, h5)

	got, err := ApplyHashlinePatch(src, patch)
	if err != nil {
		t.Fatalf("ApplyHashlinePatch failed: %v", err)
	}
	want := "header0\nline1\nline2_a\nline2_b\nline3\nafter3\nline6\ntail_end\n"
	if got != want {
		t.Fatalf("patch output mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}

	// Stale snapshot tag rejected with STALE_HASH.
	_, err = ApplyHashlinePatch(src, "[notes.asterml#0000]\nPUT 1:\n+x\n")
	if err == nil || !strings.Contains(err.Error(), "STALE_HASH") {
		t.Fatalf("expected STALE_HASH on bad snapshot tag, got: %v", err)
	}

	// Stale per-line hash rejected with STALE_HASH.
	badHash := "00"
	if badHash == h2 {
		badHash = "ff"
	}
	_, err = ApplyHashlinePatch(src, fmt.Sprintf("PUT 2#%s:\n+x\n", badHash))
	if err == nil || !strings.Contains(err.Error(), "STALE_HASH") {
		t.Fatalf("expected STALE_HASH on bad line hash, got: %v", err)
	}

	// Out-of-range line rejected with STALE_HASH.
	_, err = ApplyHashlinePatch(src, "PUT 99:\n+x\n")
	if err == nil || !strings.Contains(err.Error(), "STALE_HASH") {
		t.Fatalf("expected STALE_HASH on out-of-range line, got: %v", err)
	}

	// Overlapping PUT/CUT ranges rejected with INVALID_PATCH.
	_, err = ApplyHashlinePatch(src, "PUT 2.=4:\n+x\nCUT 3.=5\n")
	if err == nil || !strings.Contains(err.Error(), "INVALID_PATCH") {
		t.Fatalf("expected INVALID_PATCH on overlapping ranges, got: %v", err)
	}
}

func TestBuildUnifiedDiff_MultiHunk(t *testing.T) {
	var oldLines []string
	for i := 1; i <= 20; i++ {
		oldLines = append(oldLines, fmt.Sprintf("line %02d", i))
	}
	newLines := append([]string(nil), oldLines...)
	newLines[1] = "line 02 UPDATED"
	newLines = append(newLines, "line 21 APPENDED")

	diff := BuildUnifiedDiff(strings.Join(oldLines, "\n")+"\n", strings.Join(newLines, "\n")+"\n", "/tmp/protocol.asterml")
	if !strings.Contains(diff, "--- a/protocol.asterml\n+++ b/protocol.asterml\n") {
		t.Fatalf("missing unified diff header:\n%s", diff)
	}
	if strings.Count(diff, "@@ ") != 2 {
		t.Fatalf("expected 2 separate hunks for distant edits, got:\n%s", diff)
	}
	if !strings.Contains(diff, "-line 02\n+line 02 UPDATED\n") || !strings.Contains(diff, "+line 21 APPENDED\n") {
		t.Fatalf("missing expected diff lines:\n%s", diff)
	}
}

func TestUnifiedEditSchemaSlimAndHelpEdit(t *testing.T) {
	legacyInfo, _ := (&EditTool{}).Info(context.Background())
	unifiedInfo := unifiedEditToolInfo()

	legacyJS, _ := legacyInfo.ParamsOneOf.ToJSONSchema()
	unifiedJS, _ := unifiedInfo.ParamsOneOf.ToJSONSchema()
	legacyRaw, _ := json.Marshal(legacyJS)
	unifiedRaw, _ := json.Marshal(unifiedJS)

	t.Logf("edit schema bytes: legacy=%d unified_omp=%d", len(legacyRaw), len(unifiedRaw))
	if len(unifiedRaw) >= len(legacyRaw) {
		t.Errorf("unified OMP edit schema (%dB) should be smaller than legacy (%dB)", len(unifiedRaw), len(legacyRaw))
	}
	for _, want := range []string{`"uri"`, `"edits"`, `"old_text"`, `"new_text"`, `"patch"`, `"expected_hash"`, `"ops"`} {
		if !strings.Contains(string(unifiedRaw), want) {
			t.Errorf("unifiedEditToolInfo schema missing %s: %s", want, string(unifiedRaw))
		}
	}

	// read("help://edit") returns concise OMP guide and is indexed in help://.
	rt := &ReadTool{}
	top, err := rt.InvokableRun(context.Background(), `{"uri":"help://"}`)
	if err != nil || !strings.Contains(top, "help://edit") {
		t.Fatalf("help:// missing help://edit: out=%s err=%v", top, err)
	}
	guide, err := rt.InvokableRun(context.Background(), `{"uri":"help://edit"}`)
	if err != nil {
		t.Fatalf("read(help://edit) failed: %v", err)
	}
	if len(guide) > 1500 {
		t.Errorf("help://edit too verbose (%d bytes)", len(guide))
	}
	for _, needle := range []string{"old_text", "new_text", "PUT N.=M:", "CUT N.=M", "asterml://current/raw"} {
		if !strings.Contains(guide, needle) {
			t.Errorf("help://edit missing %q: %s", needle, guide)
		}
	}
}

func TestUnifiedOMPEdit_EndToEnd_TwoCallsReplacePatchCutAndGuards(t *testing.T) {
	ctx := context.Background()
	vault := t.TempDir()
	docPath := filepath.Join(vault, "protocol.asterml")
	initial := `---
asterml: "2.1"
kind: experiment
id: exp-omp-1
title: CCK-8 OMP Test
---

# Day 0 · 铺板
` + "```asterlab" + `
kind: param_table
id: assay_params
schema: 1
rows:
  - key: replicates
    label: Replicates
    value: 3
    unit: wells
` + "```" + `

# Day 1 · 染色
Old temporary line 1
Old temporary line 2
Keep final line
`
	if err := os.WriteFile(docPath, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}
	// Also create a secondary vault markdown file to test vault://<relpath> OMP editing.
	notePath := filepath.Join(vault, "notes.md")
	if err := os.WriteFile(notePath, []byte("# Lab Notes\nStatus: draft\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	doc, err := tx.OpenLiveDocument(docPath)
	if err != nil {
		t.Fatal(err)
	}
	gate := tx.NewHarnessGate(vault, func(string) bool { return true })
	router := source.NewRouter(source.RouterConfig{VaultRoot: vault})
	coreHost := astercorehost.NewHost(doc, gate)

	// 1. Two-call OMP flow: read("asterml://current/raw") -> edit(edits:[replace + append]) with ApprovalAskEveryTime.
	llm := &hookScriptModel{
		handler: func(step int, msgs []*schema.Message) *schema.Message {
			switch step {
			case 0:
				return schema.AssistantMessage("", []schema.ToolCall{
					{ID: "c1", Type: "function", Function: schema.FunctionCall{Name: "read", Arguments: `{"uri":"asterml://current/raw"}`}},
				})
			case 1:
				// Verify read("asterml://current/raw") returned OMP [protocol.asterml#TAG] + N#HH| lines!
				lastTool := msgs[len(msgs)-1].Content
				if !strings.HasPrefix(lastTool, "[protocol.asterml#") || !strings.Contains(lastTool, "|     value: 3") {
					t.Errorf("read(asterml://current/raw) did not return OMP hashline format:\n%s", lastTool)
				}
				return schema.AssistantMessage("", []schema.ToolCall{
					{
						ID:   "c2",
						Type: "function",
						Function: schema.FunctionCall{
							Name:      "edit",
							Arguments: `{"uri":"asterml://current","edits":[{"old_text":"    value: 3","new_text":"    value: 4"},{"old_text":"","new_text":"\n# Day 2 · 37°C 孵育 1 h\n37°C 孵育 60 min。\n"}]}`,
						},
					},
				})
			default:
				return schema.AssistantMessage("已通过 2 次调用完成修改。", nil)
			}
		},
	}

	h, err := NewScientificHarness(ctx, HarnessConfig{
		VaultRoot:     vault,
		SessionID:     "s-omp-2call",
		Model:         llm,
		Host:          coreHost,
		Doc:           doc,
		Gate:          gate,
		Router:        router,
		ApprovalMode:  ApprovalAskEveryTime,
		AlwaysAskEdit: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	out1, err := h.RunTurn(ctx, "t1", []*schema.Message{schema.UserMessage("update replicates to 4 and append 37°C step")}, time.Now())
	if err != nil {
		t.Fatalf("RunTurn failed: %v", err)
	}
	if out1.Checkpoint == nil || !strings.Contains(out1.Checkpoint.Pending.DiffPreview, "-    value: 3\n+    value: 4") {
		t.Fatalf("expected approval checkpoint with unified diff preview, got %+v", out1.Checkpoint)
	}
	if gate.DiskWrites != 0 {
		t.Fatalf("edit wrote before approval")
	}

	out2, err := h.ResumeTurn(ctx, "t1-resume", out1.Checkpoint, true, time.Now())
	if err != nil {
		t.Fatalf("ResumeTurn failed: %v", err)
	}
	if out2.Checkpoint != nil {
		t.Fatalf("unexpected second checkpoint")
	}
	if gate.DiskWrites != 1 {
		t.Fatalf("expected 1 WAL disk write, got %d", gate.DiskWrites)
	}
	afterRaw, _ := os.ReadFile(docPath)
	afterStr := string(afterRaw)
	if !strings.Contains(afterStr, "    value: 4\n") || !strings.Contains(afterStr, "# Day 2 · 37°C 孵育 1 h") {
		t.Fatalf("committed file missing expected OMP edits:\n%s", afterStr)
	}
	parsed, errs := asterdoc.ParseResilient(afterStr)
	if parsed == nil || len(errs) > 0 || len(parsed.BlockErrors) > 0 {
		t.Fatalf("committed file failed ParseResilient: errs=%+v blockErrs=%+v", errs, parsed.BlockErrors)
	}

	// 2. Hashline patch with CUT (net line deletion M < N) commits atomically via HarnessGate + WAL!
	toolMap := map[string]LoopTool{}
	for _, tl := range h.Tools {
		toolMap[tl.Name] = tl
	}
	editLoopTool := toolMap["edit"]

	tagNow := SnapshotTag(afterStr)
	curLines, _, _ := splitLogicalLines(afterStr)
	cutStart, cutEnd := 0, 0
	for i, ln := range curLines {
		if ln == "Old temporary line 1" {
			cutStart = i + 1
		}
		if ln == "Old temporary line 2" {
			cutEnd = i + 1
		}
	}
	if cutStart == 0 || cutEnd == 0 {
		t.Fatalf("could not locate lines to cut in:\n%s", afterStr)
	}
	cutArgs, _ := json.Marshal(map[string]any{
		"uri":   "asterml://current",
		"patch": fmt.Sprintf("[protocol.asterml%s]\nCUT %d#%s.=%d#%s\n", tagNow, cutStart, LineHash("Old temporary line 1"), cutEnd, LineHash("Old temporary line 2")),
	})
	pwCut, err := editLoopTool.PrepareWrite(ctx, "cut-1", string(cutArgs))
	if err != nil {
		t.Fatalf("PrepareWrite CUT failed: %v", err)
	}
	if !strings.Contains(pwCut.DiffPreview, "-Old temporary line 1\n-Old temporary line 2") {
		t.Fatalf("unexpected CUT diff preview:\n%s", pwCut.DiffPreview)
	}
	commitOut, err := editLoopTool.CommitWrite(ctx, pwCut)
	if err != nil {
		t.Fatalf("CommitWrite CUT failed: %v", err)
	}
	if !strings.Contains(commitOut, `"ok":true`) {
		t.Fatalf("unexpected CUT commit output: %s", commitOut)
	}
	if gate.DiskWrites != 2 {
		t.Fatalf("expected 2 WAL disk writes after CUT, got %d", gate.DiskWrites)
	}
	afterCut, _ := os.ReadFile(docPath)
	if strings.Contains(string(afterCut), "Old temporary line") || !strings.Contains(string(afterCut), "Keep final line") {
		t.Fatalf("CUT did not delete exact target lines:\n%s", string(afterCut))
	}

	// 3. Vault non-active file edit + vault read hashlines enrichment + path-traversal block.
	readOut, err := toolMap["read"].Run(ctx, "r-note", `{"uri":"vault://notes.md"}`)
	if err != nil {
		t.Fatalf("read(vault://notes.md) failed: %v", err)
	}
	if !strings.Contains(readOut, `"hashline_tag":"#`) || !strings.Contains(readOut, `"hashlines":"1#`) {
		t.Fatalf("vault://notes.md read missing hashline enrichment: %s", readOut)
	}
	pwNote, err := editLoopTool.PrepareWrite(ctx, "note-1", `{"uri":"vault://notes.md","old_text":"Status: draft","new_text":"Status: verified"}`)
	if err != nil {
		t.Fatalf("PrepareWrite vault://notes.md failed: %v", err)
	}
	if _, err := editLoopTool.CommitWrite(ctx, pwNote); err != nil {
		t.Fatalf("CommitWrite vault://notes.md failed: %v", err)
	}
	noteRaw, _ := os.ReadFile(notePath)
	if !strings.Contains(string(noteRaw), "Status: verified") {
		t.Fatalf("vault://notes.md not updated: %s", string(noteRaw))
	}
	if _, err := editLoopTool.PrepareWrite(ctx, "esc-1", `{"uri":"vault://../escape.md","old_text":"a","new_text":"b"}`); err == nil || !strings.Contains(err.Error(), "SECURITY_BLOCKED") {
		t.Fatalf("expected SECURITY_BLOCKED on vault path traversal, got: %v", err)
	}

	// 4. Validation guard: unbalanced fence and broken asterlab YAML must be rejected before disk write.
	badFenceArgs, _ := json.Marshal(map[string]any{"old_text": "", "new_text": "\n```asterlab\nkind: param_table\n"})
	if _, err := editLoopTool.PrepareWrite(ctx, "bad-fence", string(badFenceArgs)); err == nil || !strings.Contains(err.Error(), "INVALID_ASTERML") {
		t.Fatalf("expected INVALID_ASTERML on unbalanced fence, got: %v", err)
	}
	if _, err := editLoopTool.PrepareWrite(ctx, "bad-yaml", `{"old_text":"    value: 4","new_text":"    value: [unclosed"}`); err == nil || !strings.Contains(err.Error(), "INVALID_ASTERML") {
		t.Fatalf("expected INVALID_ASTERML on broken asterlab YAML, got: %v", err)
	}

	// 5. ModeLab shield blocks OMP edit.
	gate.ModeLab = true
	if _, err := editLoopTool.PrepareWrite(ctx, "lab-1", `{"old_text":"    value: 4","new_text":"    value: 5"}`); !errors.Is(err, tx.ErrModeLabShield) {
		t.Fatalf("expected ErrModeLabShield in ModeLab, got: %v", err)
	}
	gate.ModeLab = false
}

func TestTextEditAndOMPEditArgs_AliasesAndAppendShorthand(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want TextEdit
	}{
		{
			name: "canonical",
			raw:  `{"old_text":"a","new_text":"b","all":true}`,
			want: TextEdit{OldText: "a", NewText: "b", All: true},
		},
		{
			name: "camelCase_replaceAll",
			raw:  `{"oldText":"value: 3","newText":"value: 4","replaceAll":true}`,
			want: TextEdit{OldText: "value: 3", NewText: "value: 4", All: true},
		},
		{
			name: "search_replace_replace_all",
			raw:  `{"search":"foo","replace":"bar","replace_all":true}`,
			want: TextEdit{OldText: "foo", NewText: "bar", All: true},
		},
		{
			name: "find_replacement",
			raw:  `{"find":"alpha","replacement":"beta"}`,
			want: TextEdit{OldText: "alpha", NewText: "beta", All: false},
		},
		{
			name: "before_after",
			raw:  `{"before":"old line","after":"new line"}`,
			want: TextEdit{OldText: "old line", NewText: "new line", All: false},
		},
		{
			name: "append_shorthand",
			raw:  `{"append":"\n# Day 2 · 37°C 孵育\n37°C 孵育 1 h。\n"}`,
			want: TextEdit{OldText: "", NewText: "\n# Day 2 · 37°C 孵育\n37°C 孵育 1 h。\n", All: false},
		},
		{
			name: "append_with_empty_old_new",
			raw:  `{"old_text":"","new_text":"","append":"\n# Tail\n"}`,
			want: TextEdit{OldText: "", NewText: "\n# Tail\n", All: false},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got TextEdit
			if err := json.Unmarshal([]byte(tc.raw), &got); err != nil {
				t.Fatalf("json.Unmarshal(%s) failed: %v", tc.raw, err)
			}
			if got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}

	// Invalid TextEdit objects must fail unmarshaling explicitly rather than producing silent no-ops.
	for _, bad := range []string{
		`{}`,
		`{"target":"foo","content":"bar"}`,
		`{"old_text":"value: 3","append":"\n# Day 2"}`,
		`{"old_text":123,"new_text":"x"}`,
	} {
		var te TextEdit
		if err := json.Unmarshal([]byte(bad), &te); err == nil {
			t.Fatalf("expected error unmarshaling invalid TextEdit %s, got %+v", bad, te)
		}
	}

	// Top-level ompEditArgs aliases + append shorthand.
	topCases := []struct {
		name     string
		argsJSON string
		src      string
		want     string
	}{
		{
			name:     "top_camelCase_replaceAll",
			argsJSON: `{"uri":"asterml://current","oldText":"x: 1","newText":"x: 2","replaceAll":true}`,
			src:      "x: 1\ny: 0\nx: 1\n",
			want:     "x: 2\ny: 0\nx: 2\n",
		},
		{
			name:     "top_search_replace_replace_all",
			argsJSON: `{"search":"a","replace":"b","replace_all":true}`,
			src:      "a\na\n",
			want:     "b\nb\n",
		},
		{
			name:     "top_find_replacement",
			argsJSON: `{"find":"old","replacement":"new"}`,
			src:      "old line\n",
			want:     "new line\n",
		},
		{
			name:     "top_before_after",
			argsJSON: `{"before":"before_val","after":"after_val"}`,
			src:      "k: before_val\n",
			want:     "k: after_val\n",
		},
		{
			name:     "top_append_shorthand",
			argsJSON: `{"uri":"asterml://current","append":"# Day 2\nIncubate 1 h.\n"}`,
			src:      "# Day 1\nSeed cells.\n",
			want:     "# Day 1\nSeed cells.\n# Day 2\nIncubate 1 h.\n",
		},
	}
	for _, tc := range topCases {
		t.Run(tc.name, func(t *testing.T) {
			req, isOMP, err := isOMPEditRequest(tc.argsJSON)
			if err != nil || !isOMP {
				t.Fatalf("isOMPEditRequest(%s) = (isOMP=%v, err=%v), want (true, nil)", tc.argsJSON, isOMP, err)
			}
			got, err := applyOMPRequestToSource(tc.src, req)
			if err != nil {
				t.Fatalf("applyOMPRequestToSource failed: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}

	// Non-OMP legacy payloads must still return isOMP=false, err=nil.
	for _, legacy := range []string{
		`{"action":"insert","kind":"timer","title":"Incubation","props":{"mode":"countdown"}}`,
		`{"uri":"asterml://current","expected_hash":"abc","idempotency_key":"k1","ops":[{"TargetBlockID":"p1","Field":"value","Value":"4"}]}`,
	} {
		if _, isOMP, err := isOMPEditRequest(legacy); err != nil || isOMP {
			t.Fatalf("legacy payload %s misclassified: isOMP=%v err=%v", legacy, isOMP, err)
		}
	}
}

func TestUnifiedOMPEdit_BatchAliasesAppendAndExplicitInvalidArgs(t *testing.T) {
	ctx := context.Background()
	vault := t.TempDir()
	docPath := filepath.Join(vault, "protocol.asterml")
	initial := `---
asterml: "2.1"
kind: experiment
id: exp-omp-alias
title: Muse S7 Alias Batch Test
---

# Day 0 · 铺板
` + "```asterlab" + `
kind: param_table
id: assay_params
schema: 1
rows:
  - key: replicates
    label: Replicates
    value: 3
    unit: wells
` + "```" + `

# Day 1 · 给药
Add compound and incubate.
`
	if err := os.WriteFile(docPath, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := tx.OpenLiveDocument(docPath)
	if err != nil {
		t.Fatal(err)
	}
	gate := tx.NewHarnessGate(vault, func(string) bool { return true })
	router := source.NewRouter(source.RouterConfig{VaultRoot: vault})
	coreHost := astercorehost.NewHost(doc, gate)

	h, err := NewScientificHarness(ctx, HarnessConfig{
		VaultRoot:     vault,
		SessionID:     "s-omp-alias",
		Model:         &hookScriptModel{},
		Host:          coreHost,
		Doc:           doc,
		Gate:          gate,
		Router:        router,
		ApprovalMode:  ApprovalAskEveryTime,
		AlwaysAskEdit: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	var editLoopTool LoopTool
	for _, tl := range h.Tools {
		if tl.Name == "edit" {
			editLoopTool = tl
			break
		}
	}

	// 1. Multi-edit batch in 1 call: replicates 3->4 (camelCase oldText/newText) + append step ({append: "..."}).
	batchArgs := `{
		"uri": "asterml://current",
		"edits": [
			{"oldText": "    value: 3", "newText": "    value: 4"},
			{"append": "\n# Day 2 · 37°C 孵育 1 h\n置于 37°C 培养箱孵育 1 h 后检测。\n"}
		]
	}`
	pw, err := editLoopTool.PrepareWrite(ctx, "batch-1", batchArgs)
	if err != nil {
		t.Fatalf("PrepareWrite multi-edit alias batch failed: %v", err)
	}
	if !strings.Contains(pw.DiffPreview, "-    value: 3\n+    value: 4") || !strings.Contains(pw.DiffPreview, "+# Day 2 · 37°C 孵育 1 h") {
		t.Fatalf("unexpected batch diff preview:\n%s", pw.DiffPreview)
	}
	commitOut, err := editLoopTool.CommitWrite(ctx, pw)
	if err != nil {
		t.Fatalf("CommitWrite multi-edit alias batch failed: %v", err)
	}
	if !strings.Contains(commitOut, `"ok":true`) {
		t.Fatalf("unexpected commit output: %s", commitOut)
	}
	afterRaw, err := os.ReadFile(docPath)
	if err != nil {
		t.Fatal(err)
	}
	afterStr := string(afterRaw)
	if !strings.Contains(afterStr, "    value: 4\n") || !strings.Contains(afterStr, "# Day 2 · 37°C 孵育 1 h") {
		t.Fatalf("committed file missing batch alias+append edits:\n%s", afterStr)
	}
	parsed, errs := asterdoc.ParseResilient(afterStr)
	if parsed == nil || len(errs) > 0 || len(parsed.BlockErrors) > 0 {
		t.Fatalf("committed file failed ParseResilient: errs=%+v blockErrs=%+v", errs, parsed.BlockErrors)
	}

	// 2. Malformed OMP edit args must immediately return explicit INVALID_ARGS (not fall through to legacy prepareRawEdit).
	for _, badArgs := range []string{
		`{"uri":"asterml://current","edits":[{"unknown_key":"foo"}]}`,
		`{"uri":"asterml://current","edits":"not-an-array"}`,
		`{"uri":"asterml://current","old_text":"    value: 4","append":"\n# Extra"}`,
	} {
		_, err := editLoopTool.PrepareWrite(ctx, "bad-omp", badArgs)
		if err == nil {
			t.Fatalf("expected INVALID_ARGS error for %s, got nil", badArgs)
		}
		if !strings.Contains(err.Error(), "INVALID_ARGS") {
			t.Fatalf("expected INVALID_ARGS for %s, got: %v", badArgs, err)
		}
		if strings.Contains(err.Error(), "idempotency_key and non-empty ops") {
			t.Fatalf("bad OMP request %s fell through to legacy prepareRawEdit: %v", badArgs, err)
		}
	}
}

