package runtime

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudwego/eino/schema"

	"github.com/LLLin000/AsterNous/pkg/control"
	"github.com/LLLin000/AsterNous/pkg/host"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

// TestZhouChen_EditInvalidArgsCircuitBreaker proves that repeated [INVALID_ARGS]
// schema typos on `edit` (such as new_textdict / new_text_text):
//  1. Inject a crystal-clear 1-line verbatim JSON example by attempt #2;
//  2. Trip the circuit breaker and force a clean wrap-up on attempt #3 instead
//     of looping 10x and burning hundreds of thousands of tokens.
func TestZhouChen_EditInvalidArgsCircuitBreaker(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	docPath := filepath.Join(tmp, "protocol.asterml")
	if err := os.WriteFile(docPath, []byte("# Protocol\nreplicates: 3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := tx.OpenLiveDocument(docPath)
	if err != nil {
		t.Fatal(err)
	}
	gate := tx.NewHarnessGate(tmp, nil)

	var (
		mu              sync.Mutex
		calls           int
		seenToolOutputs []string
	)
	typos := []string{
		`{"uri":"asterml://current","edits":[{"old_text":"replicates: 3","new_textdict":"replicates: 4"}]}`,
		`{"uri":"asterml://current","edits":[{"old_text":"replicates: 3","new_text_text":"replicates: 4"}]}`,
		`{"uri":"asterml://current","edits":[{"old_text":"replicates: 3","new_text_again":"replicates: 4"}]}`,
		`{"uri":"asterml://current","edits":[{"old_text":"replicates: 3","new_text_4":"replicates: 4"}]}`,
		`{"uri":"asterml://current","edits":[{"old_text":"replicates: 3","new_text_5":"replicates: 4"}]}`,
		`{"uri":"asterml://current","edits":[{"old_text":"replicates: 3","new_text_6":"replicates: 4"}]}`,
	}

	m := &hookScriptModel{
		handler: func(step int, msgs []*schema.Message) *schema.Message {
			mu.Lock()
			calls++
			curCall := calls
			for _, msg := range msgs {
				if msg != nil && msg.Role == schema.Tool {
					seenToolOutputs = append(seenToolOutputs, msg.Content)
				}
			}
			mu.Unlock()

			// Check whether the forced wrap-up reminder was injected.
			for _, msg := range msgs {
				if msg != nil && msg.Role == schema.User && strings.Contains(msg.Content, "Repeated [INVALID_ARGS] schema errors triggered the circuit breaker") {
					return schema.AssistantMessage("已停止重复尝试参数错误编辑，请检查字段后重试。", nil)
				}
			}
			if curCall <= len(typos) {
				return schema.AssistantMessage("", []schema.ToolCall{{
					ID:   "call-edit-typo-" + string(rune('0'+curCall)),
					Type: "function",
					Function: schema.FunctionCall{
						Name:      "edit",
						Arguments: typos[curCall-1],
					},
				}})
			}
			return schema.AssistantMessage("fallback", nil)
		},
	}

	sess, err := OpenSession(ctx, SessionConfig{
		VaultRoot:     tmp,
		SessionID:     "sess-invalid-args-cb",
		DocID:         "protocol",
		Model:         m,
		Doc:           doc,
		Gate:          gate,
		MaxIterations: 12,
		MaxToolSteps:  20,
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer sess.Close()

	res, err := sess.Send(ctx, "请把 replicates 改成 4", "")
	if err != nil {
		t.Fatalf("Send failed: %v", err)
	}
	mu.Lock()
	totalCalls := calls
	outputs := append([]string(nil), seenToolOutputs...)
	mu.Unlock()

	// Must stop by attempt #3 + 1 forced wrap-up = 4 LLM calls (NEVER 10x!).
	if totalCalls != 4 {
		t.Fatalf("expected exactly 4 LLM calls (3 INVALID_ARGS attempts + 1 clean wrap-up), got %d", totalCalls)
	}
	if !strings.Contains(res.Text, "已停止重复尝试") {
		t.Fatalf("expected clean forced wrap-up reply, got %q", res.Text)
	}

	wantExample := `example: {"uri":"asterml://current","edits":[{"old_text":"exact line","new_text":"replacement line"}]}`
	foundExample := false
	for _, out := range outputs {
		if strings.Contains(out, wantExample) {
			foundExample = true
			break
		}
	}
	if !foundExample {
		t.Fatalf("expected verbatim 1-line JSON example %q in tool error output, got %v", wantExample, outputs)
	}
}

// TestZhouChen_RespondApprovalClearsPendingAndEmitsResolved proves that:
//  1. RespondApprovalWithAnswer unconditionally clears s.pending and deletes .pending.json
//     on both approve and decline;
//  2. EventApprovalResolved is published on EventBus;
//  3. OpenSession refuses to restore a stale .pending.json whose interrupt_id
//     already has an approval_decision entry in SessionTree.
func TestZhouChen_RespondApprovalClearsPendingAndEmitsResolved(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	ws := &fakeActionWorkspaceHost{}

	var stepMu sync.Mutex
	step := 0
	m := &hookScriptModel{
		handler: func(_ int, _ []*schema.Message) *schema.Message {
			stepMu.Lock()
			step++
			cur := step
			stepMu.Unlock()
			if cur == 1 {
				return schema.AssistantMessage("", []schema.ToolCall{{
					ID:   "call-attr-1",
					Type: "function",
					Function: schema.FunctionCall{
						Name:      "act",
						Arguments: `{"action":"vivarium.attrition","target":"vivarium://cage/C-101","params":{"count":1,"reason":"IACUC endpoint"}}`,
					},
				}})
			}
			return schema.AssistantMessage("已完成减员登记。", nil)
		},
	}

	sess, err := OpenSession(ctx, SessionConfig{
		VaultRoot: tmp,
		SessionID: "sess-force-appr",
		DocID:     "exp-q3",
		Model:     m,
		Host:      &host.Host{Workspace: ws},
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer sess.Close()

	ch, unsub := sess.Harness.Bus.Subscribe(64)
	defer unsub()

	res1, err := sess.Send(ctx, "登记 C-101 减员 1 只", "")
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if res1.PendingApproval == nil || !res1.PendingApproval.ForceApproval {
		t.Fatalf("expected ForceApproval checkpoint, got %+v", res1.PendingApproval)
	}
	intID := res1.PendingApproval.InterruptID
	pendFile := checkpointPath(tmp, "sess-force-appr")
	if _, err := os.Stat(pendFile); err != nil {
		t.Fatalf("expected .pending.json on disk before approval, stat err=%v", err)
	}

	// Copy the checkpoint bytes to test stale-file recovery later.
	savedPendBytes, err := os.ReadFile(pendFile)
	if err != nil {
		t.Fatalf("read pending file: %v", err)
	}

	res2, err := sess.RespondApprovalWithAnswer(ctx, intID, true, "")
	if err != nil {
		t.Fatalf("RespondApprovalWithAnswer: %v", err)
	}
	if res2.PendingApproval != nil {
		t.Fatalf("expected nil PendingApproval after approval, got %+v", res2.PendingApproval)
	}
	if sess.PendingApproval() != nil {
		t.Fatal("expected sess.PendingApproval() == nil after approval")
	}
	if _, err := os.Stat(pendFile); !os.IsNotExist(err) {
		t.Fatalf("expected .pending.json removed after RespondApprovalWithAnswer, stat err=%v", err)
	}

	// Drain EventBus and confirm EventApprovalResolved was emitted.
	sawResolved := false
	deadline := time.After(time.Second)
drainLoop:
	for {
		select {
		case ev := <-ch:
			if ev.Kind == control.EventApprovalResolved && ev.InterruptID == intID && ev.Approved {
				sawResolved = true
			}
			if ev.Kind == control.EventTurnCompleted {
				break drainLoop
			}
		case <-deadline:
			break drainLoop
		}
	}
	if !sawResolved {
		t.Fatalf("expected EventApprovalResolved for interrupt %q on EventBus", intID)
	}

	// Simulate a stale .pending.json left on disk after approval_decision was written.
	if err := os.WriteFile(pendFile, savedPendBytes, 0o644); err != nil {
		t.Fatalf("write stale pending file: %v", err)
	}
	sess2, err := OpenSession(ctx, SessionConfig{
		VaultRoot: tmp,
		SessionID: "sess-force-appr",
		DocID:     "exp-q3",
		Model:     m,
		Host:      &host.Host{Workspace: ws},
	})
	if err != nil {
		t.Fatalf("OpenSession reload: %v", err)
	}
	defer sess2.Close()
	if sess2.PendingApproval() != nil {
		t.Fatalf("OpenSession must discard stale .pending.json already decided in SessionTree, got %+v", sess2.PendingApproval())
	}
	if _, err := os.Stat(pendFile); !os.IsNotExist(err) {
		t.Fatalf("OpenSession must remove stale .pending.json, stat err=%v", err)
	}
}

// TestZhouChen_ActionRegistryAndHelpClarity verifies Fix 3 & Fix 4:
//   - pantry.upsert / batch_upsert include vendor in ParamsHint
//   - vivarium.create / update / split include group in ParamsHint
//   - gallery.import is registered as WriteTierAuto on gallery://photos and executes via act()
//   - help://actions/gallery includes gallery.import
//   - help://cards and help://cards/protocol_brief clearly separate chat-only cards from .asterml syntax
//   - help://uris lists krt://, krt://table, and gallery.import
func TestZhouChen_ActionRegistryAndHelpClarity(t *testing.T) {
	ctx := context.Background()
	reg := DefaultActionRegistry()

	// 1. Pantry vendor + Vivarium group ParamsHint parity
	for _, actName := range []string{"pantry.upsert", "pantry.batch_upsert"} {
		sp, ok := reg.Lookup(actName)
		if !ok || !strings.Contains(sp.ParamsHint, "vendor") {
			t.Errorf("%q must include vendor in ParamsHint, got %+v (ok=%v)", actName, sp, ok)
		}
	}
	for _, actName := range []string{"vivarium.create", "vivarium.update", "vivarium.split"} {
		sp, ok := reg.Lookup(actName)
		if !ok || !strings.Contains(sp.ParamsHint, "group") {
			t.Errorf("%q must include group in ParamsHint, got %+v (ok=%v)", actName, sp, ok)
		}
	}

	// 2. gallery.import registration & WriteTierAuto execution
	imp, ok := reg.Lookup("gallery.import")
	if !ok {
		t.Fatal("gallery.import missing from ActionRegistry")
	}
	if imp.Domain != "gallery" || imp.WriteTier != WriteTierAuto || imp.TargetHint != "gallery://photos" {
		t.Fatalf("unexpected gallery.import spec: %+v", imp)
	}
	for _, param := range []string{"path", "rel_path", "caption", "tags", "experiment_id", "group", "timepoint"} {
		if !strings.Contains(imp.ParamsHint, param) {
			t.Errorf("gallery.import ParamsHint=%q missing %q", imp.ParamsHint, param)
		}
	}

	ws := &fakeActionWorkspaceHost{}
	actTool := buildActTool(ws)
	pw, err := actTool.PrepareWrite(ctx, "c-gal-imp", `{"action":"gallery.import","target":"gallery://photos","params":{"path":"Figures/Fig1.png","caption":"Day 7 wound","group":"GPV"}}`)
	if err != nil {
		t.Fatalf("gallery.import PrepareWrite failed: %v", err)
	}
	if pw == nil || pw.BlockedOutput == "" || len(ws.committed) != 1 || ws.committed[0].Action != "gallery.import" {
		t.Fatalf("expected WriteTierAuto immediate commit for gallery.import, got pw=%+v committed=%d", pw, len(ws.committed))
	}

	// 3. help://actions/gallery exposes gallery.import
	rt := &ReadTool{}
	galHelp, err := rt.InvokableRun(ctx, `{"uri":"help://actions/gallery"}`)
	if err != nil {
		t.Fatalf("read(help://actions/gallery): %v", err)
	}
	if !strings.Contains(galHelp, `"gallery.import"`) {
		t.Fatalf("help://actions/gallery missing gallery.import: %s", galHelp)
	}

	// 4. help://cards separates chat-only visual cards from .asterml syntax
	cardsHelp, err := rt.InvokableRun(ctx, `{"uri":"help://cards"}`)
	if err != nil {
		t.Fatalf("read(help://cards): %v", err)
	}
	var cardsPayload struct {
		ChatOnlyCards []string `json:"chat_only_cards"`
		AsterMLSyntax string   `json:"asterml_syntax"`
	}
	if err := json.Unmarshal([]byte(cardsHelp), &cardsPayload); err != nil {
		t.Fatalf("unmarshal help://cards: %v", err)
	}
	for _, chatOnly := range []string{
		"protocol_brief", "vivarium", "krt_table", "antibody",
		"calendar_agenda", "mass_volume", "ratio_dilution", "timer_plan",
	} {
		found := false
		for _, got := range cardsPayload.ChatOnlyCards {
			if got == chatOnly {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("help://cards chat_only_cards missing %q: %v", chatOnly, cardsPayload.ChatOnlyCards)
		}
	}
	for _, needle := range []string{"# / ## / ###", "asterdoc", "id:", "schema: 1", "protocol_brief"} {
		if !strings.Contains(cardsPayload.AsterMLSyntax, needle) {
			t.Errorf("help://cards asterml_syntax missing %q: %s", needle, cardsPayload.AsterMLSyntax)
		}
	}

	pbDetail, err := rt.InvokableRun(ctx, `{"uri":"help://cards/protocol_brief"}`)
	if err != nil {
		t.Fatalf("read(help://cards/protocol_brief): %v", err)
	}
	if !strings.Contains(pbDetail, "asterml_warning") || !strings.Contains(pbDetail, "protocol_brief@1") {
		t.Fatalf("help://cards/protocol_brief must warn against writing protocol_brief@1 into .asterml: %s", pbDetail)
	}

	// 5. help://uris lists krt://, krt://table, and gallery.import
	urisHelp, err := rt.InvokableRun(ctx, `{"uri":"help://uris"}`)
	if err != nil {
		t.Fatalf("read(help://uris): %v", err)
	}
	for _, needle := range []string{"krt://", "krt://table", "gallery.import"} {
		if !strings.Contains(urisHelp, needle) {
			t.Errorf("help://uris missing %q: %s", needle, urisHelp)
		}
	}
}
