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

	"github.com/LLLin000/AsterNous/pkg/control"
	"github.com/LLLin000/AsterNous/pkg/source"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

type spyWorkspaceReader struct {
	lastURI string
	files   map[string]string
}

func (s *spyWorkspaceReader) ReadWorkspace(uri, query string, offset, limit int) (string, error) {
	s.lastURI = uri
	if uri == "vault://files" || strings.HasPrefix(uri, "vault://files?") {
		b, _ := json.Marshal(map[string]any{
			"engine": "spy",
			"files":  []string{"exp1.asterml", "notes.md"},
			"query":  query,
		})
		return string(b), nil
	}
	if strings.HasPrefix(uri, "vault://file/") {
		rel := strings.TrimPrefix(uri, "vault://file/")
		content, ok := s.files[rel]
		if !ok {
			return "", fmt.Errorf("[NOT_FOUND] %s", rel)
		}
		b, _ := json.Marshal(map[string]any{
			"engine":   "spy",
			"rel_path": rel,
			"content":  content,
		})
		return string(b), nil
	}
	return "", fmt.Errorf("unexpected workspace uri %q", uri)
}

func TestClosedLoop_VaultFilesAndFileRoutingAnd64KBHashlines(t *testing.T) {
	vaultDir := t.TempDir()
	// Create a 20 KB (> 8 KB old cap, < 64 KB new cap) non-active vault file.
	var sb strings.Builder
	for i := 1; i <= 400; i++ {
		fmt.Fprintf(&sb, "line-%03d: concentration = %d uM reagent buffer sample\n", i, i)
	}
	bigContent := sb.String()
	if len(bigContent) <= 8192 || len(bigContent) >= 65536 {
		t.Fatalf("expected 8KB < len < 64KB, got %d", len(bigContent))
	}
	if err := os.WriteFile(filepath.Join(vaultDir, "large_notes.md"), []byte(bigContent), 0o644); err != nil {
		t.Fatal(err)
	}

	ws := &spyWorkspaceReader{
		files: map[string]string{
			"exp1.asterml": "---\nasterml: \"2.1\"\n---\n# Step 1\n",
		},
	}
	router := source.NewRouter(source.RouterConfig{VaultRoot: vaultDir})
	rt := &ReadTool{
		Router:    router,
		Workspace: ws,
	}

	// 1. vault://files and vault://files?q=... route to WorkspaceHost instead of source.Router.
	outFiles, err := rt.InvokableRun(context.Background(), `{"uri":"vault://files?q=exp"}`)
	if err != nil {
		t.Fatalf("read(vault://files?q=exp) failed: %v", err)
	}
	if ws.lastURI != "vault://files?q=exp" || !strings.Contains(outFiles, "exp1.asterml") {
		t.Fatalf("expected workspace routing for vault://files, got uri=%q out=%s", ws.lastURI, outFiles)
	}

	// 2. vault://file/<path> routes through WorkspaceHost and enriches editable text with Hashlines.
	outFile, err := rt.InvokableRun(context.Background(), `{"uri":"vault://file/exp1.asterml"}`)
	if err != nil {
		t.Fatalf("read(vault://file/exp1.asterml) failed: %v", err)
	}
	if !strings.Contains(outFile, `"hashline_tag"`) || !strings.Contains(outFile, `"hashlines"`) {
		t.Fatalf("expected enriched hashlines on vault://file/exp1.asterml, got: %s", outFile)
	}

	// 3. Direct vault://<relpath> > 8 KB still gets Hashlines under 64 KB cap.
	outLarge, err := rt.InvokableRun(context.Background(), `{"uri":"vault://large_notes.md"}`)
	if err != nil {
		t.Fatalf("read(vault://large_notes.md) failed: %v", err)
	}
	if !strings.Contains(outLarge, `"hashline_tag"`) || !strings.Contains(outLarge, `"hashlines"`) {
		t.Fatalf("expected hashlines for 20KB vault text file, got prefix: %.300s", outLarge)
	}
}

func TestClosedLoop_AsterMLCurrentRawPagingPreservesLineNumbers(t *testing.T) {
	docDir := t.TempDir()
	docPath := filepath.Join(docDir, "paged.asterml")
	src := "line1\nline2\nline3\nline4\nline5\n"
	if err := os.WriteFile(docPath, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	ld, err := tx.OpenLiveDocument(docPath)
	if err != nil {
		t.Fatal(err)
	}
	rt := &ReadTool{Doc: ld}

	out, err := rt.InvokableRun(context.Background(), `{"uri":"asterml://current/raw","offset":2,"limit":2}`)
	if err != nil {
		t.Fatalf("read asterml://current/raw paged failed: %v", err)
	}
	lines := strings.Split(out, "\n")
	if len(lines) != 3 {
		t.Fatalf("expected header + 2 lines, got %d lines:\n%s", len(lines), out)
	}
	expectedTag := SnapshotTag(src)
	if !strings.Contains(lines[0], expectedTag) {
		t.Fatalf("expected full-doc snapshot tag %s in header %q", expectedTag, lines[0])
	}
	if !strings.HasPrefix(lines[1], "3#") || !strings.Contains(lines[1], "line3") {
		t.Fatalf("expected 1-based line 3, got %q", lines[1])
	}
	if !strings.HasPrefix(lines[2], "4#") || !strings.Contains(lines[2], "line4") {
		t.Fatalf("expected 1-based line 4, got %q", lines[2])
	}
}

func TestClosedLoop_EvalTimeoutAndStdoutPreservation(t *testing.T) {
	// 1. Embedded JS timeout -> EVAL_TIMEOUT + timeout_sec hint + stdout preserved.
	resJSON, err := runEmbeddedJS(context.Background(), evalRequest{
		Code:       `console.log("before-hang"); while(true) {}`,
		Runtime:    "js",
		TimeoutSec: 1,
	}, t.TempDir(), EvalPolicy{MaxOutput: 4096}, false)
	if err == nil {
		t.Fatal("expected timeout error from infinite JS loop")
	}
	if !strings.Contains(err.Error(), "[EVAL_TIMEOUT]") || !strings.Contains(err.Error(), "timeout_sec") {
		t.Fatalf("expected [EVAL_TIMEOUT] with timeout_sec hint, got: %v", err)
	}
	if !strings.Contains(resJSON, "before-hang") {
		t.Fatalf("expected stdout preserved in JS EvalResult JSON, got: %s", resJSON)
	}

	// 2. Native shell timeout -> EVAL_TIMEOUT + timeout_sec hint.
	_, nativeTimeoutErr := runNativeEval(context.Background(), evalRequest{
		Code:       `echo "native-started"; sleep 3`,
		Runtime:    "shell",
		TimeoutSec: 1,
	}, "shell", t.TempDir(), EvalPolicy{MaxOutput: 4096})
	if nativeTimeoutErr == nil {
		t.Fatal("expected timeout error from native shell sleep")
	}
	if !strings.Contains(nativeTimeoutErr.Error(), "[EVAL_TIMEOUT]") || !strings.Contains(nativeTimeoutErr.Error(), "timeout_sec") {
		t.Fatalf("expected native [EVAL_TIMEOUT] with timeout_sec hint, got: %v", nativeTimeoutErr)
	}

	// 3. Loop recordToolOutcome preserves EvalResult.Stdout when eval fails.
	failEvalJSON, _ := json.Marshal(EvalResult{
		OK:       false,
		Runtime:  "python",
		ExitCode: 1,
		Stdout:   "step 1 ok: n=24 wells parsed",
		Stderr:   "ZeroDivisionError: division by zero",
	})
	txt, retErr := recordToolOutcome(LoopConfig{}, "eval", "c-eval-1", `{"runtime":"python"}`, time.Now(), string(failEvalJSON), false, codedErr("EVAL_FAILED", "ZeroDivisionError", "fix script"))
	if retErr == nil {
		t.Fatal("expected error from recordToolOutcome")
	}
	if !strings.Contains(txt, "[TOOL_ERROR]") || !strings.Contains(txt, "step 1 ok: n=24 wells parsed") {
		t.Fatalf("expected preserved eval stdout in [TOOL_ERROR] text, got:\n%s", txt)
	}
}

func TestClosedLoop_PromptAndDiscoveryHygieneAndErrorHints(t *testing.T) {
	// 1. evalToolInfo and static prefix explicitly warn against re-embedding artifacts[].
	evalInfo := evalToolInfo(EvalPolicy{})
	if !strings.Contains(evalInfo.Desc, "artifacts[]") || !strings.Contains(evalInfo.Desc, "![](...)") {
		t.Fatalf("evalToolInfo.Desc must explain artifacts[] auto-render and forbid ![](...), got: %s", evalInfo.Desc)
	}
	prefix := BuildStaticPrefixWithACI("")
	if !strings.Contains(prefix, `help://edit`) {
		t.Fatalf("BuildStaticPrefixWithACI must mention help://edit, got:\n%s", prefix)
	}
	if !strings.Contains(prefix, "artifacts[]") || !strings.Contains(prefix, "![](...)") {
		t.Fatalf("BuildStaticPrefixWithACI must instruct not to re-embed eval artifacts[], got:\n%s", prefix)
	}

	// 2. labguide:// removed from advertised schemes and tool descriptions.
	reg := NewDefaultSchemeRegistry()
	if _, ok := reg.Resolve("labguide://index"); ok {
		t.Fatal("unimplemented labguide:// must be removed from SchemeRegistry")
	}
	helpSpec, ok := reg.Resolve("help://edit")
	if !ok || !strings.Contains(helpSpec.Description, "help://edit") {
		t.Fatalf("SchemeRegistry help description must include help://edit, got %+v", helpSpec)
	}
	uRead := unifiedReadToolInfo(&ReadTool{})
	if strings.Contains(uRead.Desc, "labguide://") {
		t.Fatalf("unifiedReadToolInfo.Desc must not advertise labguide://, got: %s", uRead.Desc)
	}
	rtInfo, _ := (&ReadTool{}).Info(context.Background())
	if strings.Contains(rtInfo.Desc, "scene://") || strings.Contains(rtInfo.Desc, "viz://") {
		t.Fatalf("ReadTool.Info Desc must not advertise retired scene:///viz://, got: %s", rtInfo.Desc)
	}

	// 3. help_cards.go: ephemeral cards must not claim 插入笔记.
	for _, kind := range []string{"calendar_agenda", "antibody", "vivarium", "krt_table"} {
		out, err := RenderHelpCardDetail(kind)
		if err != nil {
			t.Fatalf("RenderHelpCardDetail(%q) failed: %v", kind, err)
		}
		if strings.Contains(out, "插入笔记") {
			t.Errorf("ephemeral card %q must not advertise 插入笔记, got: %s", kind, out)
		}
	}

	// 4. Unknown scheme error includes [UNKNOWN_SCHEME] and scheme://index hint.
	router := source.NewRouter(source.RouterConfig{VaultRoot: t.TempDir()})
	_, err := router.Read(context.Background(), "foobar://123", source.ReadOptions{})
	if err == nil || !strings.Contains(err.Error(), "[UNKNOWN_SCHEME]") || !strings.Contains(err.Error(), `read("scheme://index")`) {
		t.Fatalf("expected actionable unknown scheme error, got: %v", err)
	}

	// 5. ModeLab and UnsavedDraft errors in resolveOMPTarget include [CODE] + | hint: while preserving errors.Is.
	docDir := t.TempDir()
	docPath := filepath.Join(docDir, "exp.asterml")
	_ = os.WriteFile(docPath, []byte("# Title\n"), 0o644)
	ld, _ := tx.OpenLiveDocument(docPath)
	_, errMode := resolveOMPTarget(&EditTool{Doc: ld, Gate: &tx.HarnessGate{ModeLab: true}}, docDir, "asterml://current")
	if !errors.Is(errMode, tx.ErrModeLabShield) || !strings.Contains(errMode.Error(), "[MODE_LAB_WRITE_SHIELD]") || !strings.Contains(errMode.Error(), "| hint:") {
		t.Fatalf("expected actionable ModeLab error wrapping ErrModeLabShield, got: %v", errMode)
	}
	ld.Dirty = true
	_, errDirty := resolveOMPTarget(&EditTool{Doc: ld}, docDir, "asterml://current")
	if !errors.Is(errDirty, tx.ErrUnsavedDraft) || !strings.Contains(errDirty.Error(), "[UNSAVED_DRAFT]") || !strings.Contains(errDirty.Error(), "| hint:") {
		t.Fatalf("expected actionable UnsavedDraft error wrapping ErrUnsavedDraft, got: %v", errDirty)
	}

	// 6. edit DeclineWrite returns structured JSON.
	editTool := buildUnifiedEditTool(nil, nil, nil, HarnessConfig{})
	decOut, err := editTool.DeclineWrite(context.Background(), &PendingWrite{URI: "asterml://current"})
	if err != nil {
		t.Fatalf("DeclineWrite error: %v", err)
	}
	var decJSON map[string]any
	if err := json.Unmarshal([]byte(decOut), &decJSON); err != nil {
		t.Fatalf("expected structured JSON from edit DeclineWrite, got %q (%v)", decOut, err)
	}
	if decJSON["ok"] != false || decJSON["status"] != "blocked" {
		t.Fatalf("unexpected DeclineWrite JSON: %+v", decJSON)
	}

	// 7. ActionRegistry ParamsHint parity checks.
	actReg := DefaultActionRegistry()
	checks := map[string][]string{
		"run.check":             {"module_id", "item_id", "done"},
		"run.actual":            {"module_id", "key", "actual"},
		"run.exclude_wells":     {"plate_id", "excluded", "default true"},
		"timer.start":           {"steps", "hands_on", "incubation"},
		"calendar.create_event": {"start_time", "folder"},
		"gallery.update":        {"bucket", "experiment_id", "pick_status"},
		"vivarium.attrition":    {"count", "animal_ids"},
		"pantry.discard":        {"qty"},
		"krt.sync_pantry":       {"row_ids", "dry_run"},
		"krt.delete_row":        {"pantry_id"},
	}
	for actName, needles := range checks {
		sp, ok := actReg.Lookup(actName)
		if !ok {
			t.Fatalf("missing action %q", actName)
		}
		for _, n := range needles {
			if !strings.Contains(sp.ParamsHint, n) {
				t.Errorf("action %q ParamsHint=%q missing %q", actName, sp.ParamsHint, n)
			}
		}
	}

	// 8. recordToolOutcome emits DiffPreview on EventToolResult for committed edit.
	bus := control.NewEventBus()
	ch, unsub := bus.Subscribe(16)
	defer unsub()
	_, _ = recordToolOutcome(LoopConfig{Bus: bus, TurnID: "t-diff"}, "edit", "c-edit-1", `{}`, time.Now(), `{"ok":true}`, true, nil, "--- before\n+++ after\n-old\n+new")
	select {
	case ev := <-ch:
		if ev.Kind != control.EventToolResult || !ev.TxCommitted || !strings.Contains(ev.DiffPreview, "+new") {
			t.Fatalf("expected EventToolResult with DiffPreview, got %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for EventToolResult")
	}
}

func TestRunDelegateSubagent_EmptyOutputEmitsErrorProgress(t *testing.T) {
	emptyModel := &hookScriptModel{
		handler: func(_ int, _ []*schema.Message) *schema.Message {
			return schema.AssistantMessage("   ", nil)
		},
	}
	bus := control.NewEventBus()
	evCh, unsub := bus.Subscribe(32)
	defer unsub()

	_, err := RunDelegateSubagent(context.Background(), DelegateConfig{
		ParentSessionID: "s-empty-sub",
		ParentTurnID:    "turn-parent-empty",
		Model:           emptyModel,
		Bus:             bus,
		Query:           "audit empty output",
	})
	if err == nil || !strings.Contains(err.Error(), "empty output") {
		t.Fatalf("expected empty output error, got %v", err)
	}

	bus.Close()
	sawStart := false
	sawErrProgress := false
	for ev := range evCh {
		if ev.Kind != control.EventSubagentProgress || ev.ParentTurnID != "turn-parent-empty" {
			continue
		}
		if strings.Contains(ev.Text, "started") {
			sawStart = true
		}
		if ev.IsError && strings.Contains(ev.Error, "empty output") {
			sawErrProgress = true
		}
	}
	if !sawStart || !sawErrProgress {
		t.Fatalf("expected started + IsError EventSubagentProgress, got start=%v errProgress=%v", sawStart, sawErrProgress)
	}
}
