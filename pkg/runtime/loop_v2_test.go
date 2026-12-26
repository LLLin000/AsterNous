package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/LLLin000/AsterNous/pkg/control"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

type hookScriptModel struct {
	mu      sync.Mutex
	step    int
	handler func(step int, msgs []*schema.Message) *schema.Message
}

func (m *hookScriptModel) WithTools(_ []*schema.ToolInfo) (einomodel.ToolCallingChatModel, error) {
	return m, nil
}
func (m *hookScriptModel) Generate(_ context.Context, msgs []*schema.Message, _ ...einomodel.Option) (*schema.Message, error) {
	m.mu.Lock()
	s := m.step
	m.step++
	m.mu.Unlock()
	return m.handler(s, msgs), nil
}
func (m *hookScriptModel) Stream(ctx context.Context, msgs []*schema.Message, opts ...einomodel.Option) (*schema.StreamReader[*schema.Message], error) {
	msg, err := m.Generate(ctx, msgs, opts...)
	if err != nil {
		return nil, err
	}
	sr, sw := schema.Pipe[*schema.Message](1)
	sw.Send(msg, nil)
	sw.Close()
	return sr, nil
}

func TestV2_TrueMidTurnSteering_InjectedBeforeNextLLMStep(t *testing.T) {
	vault, _, doc, gate, router := setupRuntimeEnv(t)
	ctx := context.Background()

	var sess *Session
	sawSteeringInSameTurn := false
	llm := &hookScriptModel{
		handler: func(step int, msgs []*schema.Message) *schema.Message {
			if step == 0 {
				return schema.AssistantMessage("", []schema.ToolCall{
					{ID: "tc-1", Type: "function", Function: schema.FunctionCall{Name: "read", Arguments: `{"uri":"asterml://current/outline"}`}},
				})
			}
			for _, m := range msgs {
				if m != nil && m.Role == schema.User && strings.Contains(m.Content, "请改用 48 孔板") {
					sawSteeringInSameTurn = true
				}
			}
			return schema.AssistantMessage("收到引导，已按 48 孔板方案总结。", nil)
		},
	}
	var err error
	sess, err = OpenSession(ctx, SessionConfig{
		VaultRoot: vault, SessionID: "s-mid-steer", DocID: "exp-01", Goal: "mid-turn steer",
		Model: llm, Doc: doc, Gate: gate, Router: router,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	// Subscribe and push a steering message RIGHT AFTER the tool finishes inside the active turn.
	evCh, unsub := sess.Harness.Bus.Subscribe(32)
	defer unsub()
	go func() {
		for ev := range evCh {
			if ev.Kind == control.EventToolStarted {
				sess.Steer("请改用 48 孔板")
			}
		}
	}()

	res, err := sess.Send(ctx, "帮我查看当前方案", "")
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if !sawSteeringInSameTurn {
		t.Fatal("mid-turn steering message was NOT injected before the next LLM call in the same turn")
	}
	if !strings.Contains(res.Text, "48 孔板") {
		t.Fatalf("unexpected reply: %q", res.Text)
	}
}

func TestV2_SessionTreePersistentCompaction_ReusedWithoutRecompacting(t *testing.T) {
	vault, _, doc, gate, router := setupRuntimeEnv(t)
	ctx := context.Background()

	var seenSystemMsgs []string
	llm := &hookScriptModel{
		handler: func(_ int, msgs []*schema.Message) *schema.Message {
			for _, m := range msgs {
				if m != nil && m.Role == schema.System && strings.Contains(m.Content, "Compacted Scientific State Digest") {
					seenSystemMsgs = append(seenSystemMsgs, m.Content)
				}
			}
			return schema.AssistantMessage("ok", nil)
		},
	}
	sess, err := OpenSession(ctx, SessionConfig{
		VaultRoot: vault, SessionID: "s-compact-persist", DocID: "exp-01", Goal: "compaction",
		Model: llm, Doc: doc, Gate: gate, Router: router,
		MaxMessagesBeforeCompact: 6,
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = sess.Workspace.Upsert(WorkspaceEntry{ID: "c1", Kind: StateUserConstraint, Summary: "50 ug/mL max concentration"})

	var compactedTurn int
	for i := 1; i <= 5; i++ {
		res, err := sess.Send(ctx, fmt.Sprintf("Turn %d: preparing 100 uL PBS dilution series across biological replicates for western blot validation and fluorescence imaging check.", i), "")
		if err != nil {
			t.Fatalf("turn %d failed: %v", i, err)
		}
		if res.Compacted && compactedTurn == 0 {
			compactedTurn = i
		}
	}
	if compactedTurn == 0 {
		t.Fatal("expected compaction to trigger within 5 turns at MaxMessagesBeforeCompact=6")
	}
	// Verify JSONL contains a real compaction node with summary + pinned invariants.
	hist, err := sess.History()
	if err != nil {
		t.Fatal(err)
	}
	var compEntry *tx.SessionEntry
	for i := range hist {
		if hist[i].Kind == "compaction" {
			e := hist[i]
			compEntry = &e
		}
	}
	if compEntry == nil || !strings.Contains(compEntry.Content, "Compacted Scientific State Digest") || len(compEntry.Invariants) == 0 {
		t.Fatalf("expected persisted real compaction entry with invariants, got %+v", compEntry)
	}
	sess.Close()

	// Reopen from disk and send ONE more turn: must NOT re-compact AND must reuse the persisted summary!
	seenSystemMsgs = nil
	sess2, err := OpenSession(ctx, SessionConfig{
		VaultRoot: vault, SessionID: "s-compact-persist", DocID: "exp-01", Goal: "compaction",
		Model: llm, Doc: doc, Gate: gate, Router: router,
		MaxMessagesBeforeCompact: 12,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess2.Close()
	resNext, err := sess2.Send(ctx, "follow up question", "")
	if err != nil {
		t.Fatal(err)
	}
	if resNext.Compacted {
		t.Fatal("reopened session should reuse persisted compaction node without re-compacting")
	}
	if len(seenSystemMsgs) == 0 || !strings.Contains(seenSystemMsgs[0], "50 ug/mL") {
		t.Fatalf("reconstructed messages did not include persisted compaction summary + invariants: %v", seenSystemMsgs)
	}
}

func TestV2_EmptyReplyRetryAndMalformedToolJSONRepair(t *testing.T) {
	vault, _, doc, gate, router := setupRuntimeEnv(t)
	ctx := context.Background()

	var toolArgsSeen bool
	llm := &hookScriptModel{
		handler: func(step int, msgs []*schema.Message) *schema.Message {
			switch step {
			case 0:
				// Malformed JSON tool call: unquoted key + trailing comma.
				return &schema.Message{
					Role: schema.Assistant,
					ToolCalls: []schema.ToolCall{
						{ID: "tc-badjson", Type: "function", Function: schema.FunctionCall{Name: "read", Arguments: `{uri: "asterml://current/outline",}`}},
					},
				}
			case 1:
				for _, m := range msgs {
					if m != nil && m.Role == schema.Tool && strings.Contains(m.Content, `"ok":true`) {
						toolArgsSeen = true
					}
				}
				// Reasoning-only empty reply -> loop must retry cleanly once!
				return &schema.Message{Role: schema.Assistant, ReasoningContent: "internal thought without visible output"}
			default:
				return schema.AssistantMessage("已成功修复参数并完成总结。", nil)
			}
		},
	}

	sess, err := OpenSession(ctx, SessionConfig{
		VaultRoot: vault, SessionID: "s-resilience", DocID: "exp-01", Goal: "resilience",
		Model: llm, Doc: doc, Gate: gate, Router: router,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	res, err := sess.Send(ctx, "inspect outline", "")
	if err != nil {
		t.Fatalf("Send failed: %v", err)
	}
	if !toolArgsSeen {
		t.Fatal("malformed JSON tool call was not repaired and executed successfully")
	}
	if !strings.Contains(res.Text, "已成功修复参数") {
		t.Fatalf("empty reasoning-only reply did not retry cleanly: %+v", res)
	}
}

func TestV2_DelegateSubagentReusesLoopAndPersistsAgentURI(t *testing.T) {
	vault, _, doc, gate, router := setupRuntimeEnv(t)
	ctx := context.Background()

	subModel := &hookScriptModel{
		handler: func(step int, _ []*schema.Message) *schema.Message {
			if step == 0 {
				return schema.AssistantMessage("", []schema.ToolCall{
					{ID: "sr1", Type: "function", Function: schema.FunctionCall{Name: "read", Arguments: `{"uri":"vault://exp.asterml"}`}},
				})
			}
			return schema.AssistantMessage(`{"summary":"Verified replicates=3","findings":["calc-1 uses 100 uL"],"citations":["vault://exp.asterml"]}`, nil)
		},
	}

	h, err := NewScientificHarness(ctx, HarnessConfig{
		VaultRoot: vault, SessionID: "s-delegate", Model: subModel, Doc: doc, Gate: gate, Router: router,
	})
	if err != nil {
		t.Fatal(err)
	}
	evCh, unsub := h.Bus.Subscribe(32)
	defer unsub()

	out, err := RunDelegateSubagent(ctx, DelegateConfig{
		ParentSessionID: "s-delegate",
		ParentTurnID:    "parent-turn-1",
		Model:           subModel,
		Router:          router,
		Skills:          h.Skills,
		ACI:             h.ACI,
		Agents:          h.Agents,
		Bus:             h.Bus,
		Trace:           h.Trace,
		MaxToolSteps:    4,
		Query:           "audit exp.asterml",
	})
	if err != nil {
		t.Fatalf("RunDelegateSubagent: %v", err)
	}
	if out.Summary != "Verified replicates=3" || out.ToolStepsUsed != 1 || !strings.HasPrefix(out.URI, "agent://") {
		t.Fatalf("unexpected DelegateOutput: %+v", out)
	}

	// Verify read("agent://<id>") fetches the structured output cleanly.
	fetched, err := runUnifiedRead(ctx, h, &ReadTool{Router: router}, fmt.Sprintf(`{"uri":%q}`, out.URI))
	if err != nil || !strings.Contains(fetched, "Verified replicates=3") {
		t.Fatalf("read(%s) failed: err=%v out=%s", out.URI, err, fetched)
	}

	// Verify EventSubagentProgress emitted with parent attribution.
	h.Bus.Close()
	sawSubStart, sawSubDone := false, false
	for ev := range evCh {
		if ev.Kind == control.EventSubagentProgress && ev.ParentTurnID == "parent-turn-1" && ev.AgentID == out.AgentID {
			if strings.Contains(ev.Text, "started") {
				sawSubStart = true
			}
			if ev.Text == "completed" {
				sawSubDone = true
			}
		}
	}
	if !sawSubStart || !sawSubDone {
		t.Fatalf("expected EventSubagentProgress started & completed, got start=%v done=%v", sawSubStart, sawSubDone)
	}
}

func TestV2_PostWriteAutoSciGraphDiagnostics(t *testing.T) {
	vault := t.TempDir()
	docPath := filepath.Join(vault, "diag.asterml")
	// Pseudo-replication document (independent_n=1, technical_repeats=3, p < 0.05, n=3)
	// guarantees SciGraph / SCI-UNIT diagnostics are emitted on write.
	src := "---\nasterml: \"2.1\"\nkind: experiment\nid: d1\ntitle: Diag\n---\n\n#@ 1. Step {#s1}\n\n" +
		"```asterlab\nkind: group_table\nid: gt-1\nschema: 1\ntitle: Groups\nrows:\n" +
		"  - {id: ctrl, name: Ctrl, role: control, independent_n: 1, technical_repeats: 3}\n" +
		"  - {id: treat, name: Treat, role: treatment, independent_n: 1, technical_repeats: 3}\n```\n\n" +
		"```asterlab\nkind: plate\nid: plate-1\nschema: 1\ntitle: Lab Plate\nformat: 12\ngroups:\n" +
		"  ctrl: [A1, A2, A3]\n  treat: [B1, B2, B3]\n```\n\n" +
		"Treatment showed statistically significant effect (p < 0.05, n=3).\n"
	if err := os.WriteFile(docPath, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := tx.OpenLiveDocument(docPath)
	if err != nil {
		t.Fatal(err)
	}
	gate := tx.NewHarnessGate(vault, func(string) bool { return true })
	var toolResp string
	llm := &hookScriptModel{
		handler: func(step int, msgs []*schema.Message) *schema.Message {
			if step == 0 {
				return schema.AssistantMessage("", []schema.ToolCall{
					{
						ID: "tc-edit", Type: "function",
						Function: schema.FunctionCall{
							Name:      "edit",
							Arguments: `{"action":"insert","kind":"timer","title":"Incubate","props":{"mode":"countdown","duration":{"value":30,"unit":"min"}}}`,
						},
					},
				})
			}
			for _, m := range msgs {
				if m != nil && m.Role == schema.Tool {
					toolResp = m.Content
				}
			}
			return schema.AssistantMessage("inserted", nil)
		},
	}
	sess, err := OpenSession(context.Background(), SessionConfig{
		VaultRoot: vault, SessionID: "s-diag", DocID: "d1", Goal: "diag",
		Model: llm, Doc: doc, Gate: gate, AutoApproveEdit: true, AlwaysAskEdit: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	if _, err := sess.Send(context.Background(), "add a 30 min incubation timer", ""); err != nil {
		t.Fatalf("Send: %v", err)
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(toolResp), &obj); err != nil {
		t.Fatalf("invalid tool JSON: %v (%s)", err, toolResp)
	}
	diags, ok := obj["diagnostics"].([]any)
	if !ok || len(diags) == 0 {
		t.Fatalf("expected non-empty post-write SciGraph diagnostics attached automatically, got: %s", toolResp)
	}
}

func TestV2_ZeroValueDefaultIsUnified_LegacyIsExplicit(t *testing.T) {
	vault, _, doc, gate, router := setupRuntimeEnv(t)
	hDefault, err := NewScientificHarness(context.Background(), HarnessConfig{
		VaultRoot: vault, SessionID: "s-def", Model: &hookScriptModel{handler: func(_ int, _ []*schema.Message) *schema.Message { return schema.AssistantMessage("ok", nil) }},
		Doc: doc, Gate: gate, Router: router,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(hDefault.Tools) != 6 {
		t.Fatalf("zero-value ACIMode must default to 6 unified scientific primitives, got %d", len(hDefault.Tools))
	}
	names := map[string]bool{}
	for _, tl := range hDefault.Tools {
		names[tl.Name] = true
	}
	for _, retired := range []string{"calc", "compute", "viz"} {
		if names[retired] {
			t.Fatalf("retired tool %q must NOT be in default unified toolset", retired)
		}
	}
	for _, want := range []string{"read", "edit", "act", "eval", "delegate", "ask_user"} {
		if !names[want] {
			t.Fatalf("missing expected unified primitive %q in %v", want, names)
		}
	}

	// Deprecated ACILegacy alias now resolves to the exact same 6-primitive unified surface.
	hLegacy, err := NewScientificHarness(context.Background(), HarnessConfig{
		VaultRoot: vault, SessionID: "s-leg", Model: &hookScriptModel{handler: func(_ int, _ []*schema.Message) *schema.Message { return schema.AssistantMessage("ok", nil) }},
		Doc: doc, Gate: gate, Router: router, ACIMode: ACILegacy,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(hLegacy.Tools) != 6 {
		t.Fatalf("deprecated ACILegacy alias must map to the 6 unified primitives, got %d", len(hLegacy.Tools))
	}
}

func TestV2_UnifiedJSONApproval_RemainingCallsInBatch(t *testing.T) {
	vault, docPath, doc, gate, router := setupRuntimeEnv(t)
	ctx := context.Background()
	editArgs := fmt.Sprintf(`{"uri":"vault://exp.asterml","expected_hash":%q,"idempotency_key":"idem-batch-1","ops":[{"target_block_id":"calc-1","field":"replicates","value":"5"}]}`, doc.DiskHash)
	var sawRemainingRead bool
	llm := &hookScriptModel{
		handler: func(step int, msgs []*schema.Message) *schema.Message {
			if step == 0 {
				return schema.AssistantMessage("", []schema.ToolCall{
					{ID: "tc-edit", Type: "function", Function: schema.FunctionCall{Name: "edit", Arguments: editArgs}},
					{ID: "tc-read", Type: "function", Function: schema.FunctionCall{Name: "read", Arguments: `{"uri":"asterml://current/outline"}`}},
				})
			}
			for _, m := range msgs {
				if m != nil && m.Role == schema.Tool && m.ToolCallID == "tc-read" {
					sawRemainingRead = true
				}
			}
			return schema.AssistantMessage("batch complete", nil)
		},
	}
	sess, err := OpenSession(ctx, SessionConfig{
		VaultRoot: vault, SessionID: "s-batch-appr", DocID: "exp-01", Goal: "batch",
		Model: llm, Doc: doc, Gate: gate, Router: router, AlwaysAskEdit: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	res1, err := sess.Send(ctx, "edit and inspect", "")
	if err != nil {
		t.Fatal(err)
	}
	if res1.PendingApproval == nil {
		t.Fatal("expected PendingApproval checkpoint")
	}
	// Verify checkpoint is pure human-readable JSON (no gob binary header).
	raw, err := os.ReadFile(checkpointPath(vault, "s-batch-appr"))
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(raw) {
		t.Fatalf("expected pure JSON checkpoint, got %q", string(raw))
	}
	res2, err := sess.RespondApproval(ctx, res1.PendingApproval.InterruptID, true)
	if err != nil {
		t.Fatal(err)
	}
	if !sawRemainingRead || !strings.Contains(res2.Text, "batch complete") {
		t.Fatalf("resume failed to run batch: sawRead=%v res=%+v", sawRemainingRead, res2)
	}
	got, _ := os.ReadFile(docPath)
	if !strings.Contains(string(got), "replicates: 5") {
		t.Fatalf("file not updated: %s", got)
	}
}

func TestV2_ParallelToolCallIDPropagation(t *testing.T) {
	vault, _, doc, gate, router := setupRuntimeEnv(t)
	ctx := context.Background()

	llm := &hookScriptModel{
		handler: func(step int, _ []*schema.Message) *schema.Message {
			if step == 0 {
				return schema.AssistantMessage("", []schema.ToolCall{
					{ID: "par-1", Type: "function", Function: schema.FunctionCall{Name: "read", Arguments: `{"uri":"asterml://current/outline"}`}},
					{ID: "par-2", Type: "function", Function: schema.FunctionCall{Name: "read", Arguments: `{"uri":"vault://exp.asterml"}`}},
					{ID: "par-3", Type: "function", Function: schema.FunctionCall{Name: "read", Arguments: `{"uri":"ledger://current"}`}},
				})
			}
			return schema.AssistantMessage("done parallel reads", nil)
		},
	}

	sess, err := OpenSession(ctx, SessionConfig{
		VaultRoot: vault, SessionID: "s-par-id", DocID: "exp-01", Goal: "parallel",
		Model: llm, Doc: doc, Gate: gate, Router: router,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	evCh, unsub := sess.Harness.Bus.Subscribe(64)
	defer unsub()

	res, err := sess.Send(ctx, "read all", "")
	if err != nil {
		t.Fatalf("Send failed: %v", err)
	}
	if !strings.Contains(res.Text, "done") {
		t.Fatalf("unexpected reply: %q", res.Text)
	}
	sess.Harness.Bus.Close()

	startedIDs := map[string]bool{}
	resultIDs := map[string]bool{}
	for ev := range evCh {
		switch ev.Kind {
		case control.EventToolStarted:
			if ev.ToolCallID == "" || ev.ToolCallID != ev.CallID {
				t.Fatalf("ToolStarted missing matching ToolCallID: call=%q tool_call=%q", ev.CallID, ev.ToolCallID)
			}
			startedIDs[ev.ToolCallID] = true
		case control.EventToolResult:
			if ev.ToolCallID == "" || ev.ToolCallID != ev.CallID {
				t.Fatalf("ToolResult missing matching ToolCallID: call=%q tool_call=%q", ev.CallID, ev.ToolCallID)
			}
			if ev.DurationMs < 0 {
				t.Fatalf("negative DurationMs: %d", ev.DurationMs)
			}
			resultIDs[ev.ToolCallID] = true
		}
	}
	for _, want := range []string{"par-1", "par-2", "par-3"} {
		if !startedIDs[want] || !resultIDs[want] {
			t.Fatalf("missing call ID %q: started=%v result=%v", want, startedIDs, resultIDs)
		}
	}
}

func TestV2_ApprovalModes_DefaultAutoEdit_SessionSmart_ModeLabShield(t *testing.T) {
	vault, docPath, doc, gate, router := setupRuntimeEnv(t)
	ctx := context.Background()

	// 1. Default (neither AlwaysAskEdit nor ApprovalMode set) -> ApprovalAutoEdit!
	editArgs := fmt.Sprintf(`{"uri":"vault://exp.asterml","expected_hash":%q,"idempotency_key":"idem-auto-1","ops":[{"target_block_id":"calc-1","field":"replicates","value":"4"}]}`, doc.DiskHash)
	llmAuto := &hookScriptModel{
		handler: func(step int, _ []*schema.Message) *schema.Message {
			if step == 0 {
				return schema.AssistantMessage("", []schema.ToolCall{
					{ID: "tc-auto", Type: "function", Function: schema.FunctionCall{Name: "edit", Arguments: editArgs}},
				})
			}
			return schema.AssistantMessage("auto applied", nil)
		},
	}
	sessAuto, err := OpenSession(ctx, SessionConfig{
		VaultRoot: vault, SessionID: "s-auto-default", DocID: "exp-01", Goal: "auto-edit default",
		Model: llmAuto, Doc: doc, Gate: gate, Router: router,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sessAuto.Close()
	if sessAuto.Config.ApprovalMode != ApprovalAutoEdit {
		t.Fatalf("expected default ApprovalMode=%q, got %q", ApprovalAutoEdit, sessAuto.Config.ApprovalMode)
	}
	resAuto, err := sessAuto.Send(ctx, "set replicates to 4", "")
	if err != nil {
		t.Fatalf("auto-edit Send failed: %v", err)
	}
	if resAuto.PendingApproval != nil {
		t.Fatalf("expected default ApprovalAutoEdit to auto-apply without prompt, got %+v", resAuto.PendingApproval)
	}
	updated, _ := os.ReadFile(docPath)
	if !strings.Contains(string(updated), "replicates: 4") {
		t.Fatalf("expected disk updated under default ApprovalAutoEdit:\n%s", string(updated))
	}

	// 2. ModeLab read-only shield MUST still block writes under ApprovalAutoEdit!
	docLab, err := tx.OpenLiveDocument(docPath)
	if err != nil {
		t.Fatal(err)
	}
	gateLab := tx.NewHarnessGate(vault, nil)
	gateLab.ModeLab = true
	var labErrSeen bool
	editArgsLab := fmt.Sprintf(`{"uri":"vault://exp.asterml","expected_hash":%q,"idempotency_key":"idem-lab-1","ops":[{"target_block_id":"calc-1","field":"replicates","value":"6"}]}`, docLab.DiskHash)
	llmLab := &hookScriptModel{
		handler: func(step int, msgs []*schema.Message) *schema.Message {
			if step == 0 {
				return schema.AssistantMessage("", []schema.ToolCall{
					{ID: "tc-lab", Type: "function", Function: schema.FunctionCall{Name: "edit", Arguments: editArgsLab}},
				})
			}
			for _, m := range msgs {
				if m != nil && m.Role == schema.Tool && strings.Contains(m.Content, tx.ErrModeLabShield.Error()) {
					labErrSeen = true
				}
			}
			return schema.AssistantMessage("blocked by ModeLab", nil)
		},
	}
	sessLab, err := OpenSession(ctx, SessionConfig{
		VaultRoot: vault, SessionID: "s-auto-lab", DocID: "exp-01", Goal: "modelab",
		Model: llmLab, Doc: docLab, Gate: gateLab, Router: router,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sessLab.Close()
	if _, err := sessLab.Send(ctx, "try edit in lab mode", ""); err != nil {
		t.Fatalf("ModeLab Send returned err: %v", err)
	}
	if !labErrSeen {
		t.Fatal("expected ModeLab shield to block edit even under ApprovalAutoEdit")
	}
	afterLab, _ := os.ReadFile(docPath)
	if strings.Contains(string(afterLab), "replicates: 6") {
		t.Fatal("ModeLab shield was bypassed!")
	}

	// 3. ApprovalSessionSmart: prompts once, then ApproveForSession caches grant!
	docSmart, err := tx.OpenLiveDocument(docPath)
	if err != nil {
		t.Fatal(err)
	}
	gateSmart := tx.NewHarnessGate(vault, nil)
	editArgsSmart1 := fmt.Sprintf(`{"uri":"vault://exp.asterml","expected_hash":%q,"idempotency_key":"idem-smart-1","ops":[{"target_block_id":"calc-1","field":"replicates","value":"5"}]}`, docSmart.DiskHash)
	stepNum := 0
	llmSmart := &hookScriptModel{
		handler: func(_ int, _ []*schema.Message) *schema.Message {
			stepNum++
			switch stepNum {
			case 1:
				return schema.AssistantMessage("", []schema.ToolCall{
					{ID: "tc-s1", Type: "function", Function: schema.FunctionCall{Name: "edit", Arguments: editArgsSmart1}},
				})
			case 2:
				return schema.AssistantMessage("first edit approved for session", nil)
			case 3:
				args2 := fmt.Sprintf(`{"uri":"vault://exp.asterml","expected_hash":%q,"idempotency_key":"idem-smart-2","ops":[{"target_block_id":"calc-1","field":"replicates","value":"8"}]}`, docSmart.DiskHash)
				return schema.AssistantMessage("", []schema.ToolCall{
					{ID: "tc-s2", Type: "function", Function: schema.FunctionCall{Name: "edit", Arguments: args2}},
				})
			default:
				return schema.AssistantMessage("second edit auto-granted", nil)
			}
		},
	}
	sessSmart, err := OpenSession(ctx, SessionConfig{
		VaultRoot: vault, SessionID: "s-smart", DocID: "exp-01", Goal: "session-smart",
		Model: llmSmart, Doc: docSmart, Gate: gateSmart, Router: router,
		ApprovalMode: ApprovalSessionSmart,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sessSmart.Close()
	r1, err := sessSmart.Send(ctx, "first smart edit", "")
	if err != nil {
		t.Fatal(err)
	}
	if r1.PendingApproval == nil {
		t.Fatal("expected first edit in ApprovalSessionSmart to prompt")
	}
	if _, err := sessSmart.ApproveForSession(ctx, r1.PendingApproval.InterruptID); err != nil {
		t.Fatalf("ApproveForSession: %v", err)
	}
	r2, err := sessSmart.Send(ctx, "second smart edit", "")
	if err != nil {
		t.Fatal(err)
	}
	if r2.PendingApproval != nil {
		t.Fatalf("expected second edit in same category to auto-apply via session grant, got %+v", r2.PendingApproval)
	}
	afterSmart, _ := os.ReadFile(docPath)
	if !strings.Contains(string(afterSmart), "replicates: 8") {
		t.Fatalf("expected second smart edit committed:\n%s", string(afterSmart))
	}

	// 4. AlwaysAskEdit=true overrides even ApprovalAutoEdit.
	if ResolveApprovalMode(ApprovalAutoEdit, true, true) != ApprovalAskEveryTime {
		t.Fatal("AlwaysAskEdit=true must always resolve to ApprovalAskEveryTime")
	}
}

func TestV2_HandoffLocal_ListSessions_LoadHistory_Branch_Rewind_CompactNow(t *testing.T) {
	vault, _, doc, gate, router := setupRuntimeEnv(t)
	ctx := context.Background()

	llm := &hookScriptModel{
		handler: func(_ int, _ []*schema.Message) *schema.Message {
			return schema.AssistantMessage("已确认 100 uL 反应体系，3 个生物学重复。", nil)
		},
	}

	sess, err := OpenSession(ctx, SessionConfig{
		VaultRoot: vault, SessionID: "s-life-1", DocID: "exp-life", Goal: "WB 定量实验设计",
		Model: llm, Doc: doc, Gate: gate, Router: router,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	_ = sess.Workspace.Upsert(WorkspaceEntry{ID: "uc-1", Kind: StateUserConstraint, Summary: "总体积不超过 100 uL"})
	if _, err := sess.Send(ctx, "帮我规划 3 组生物学重复", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := sess.Send(ctx, "继续核对抗体稀释比例", ""); err != nil {
		t.Fatal(err)
	}

	// Test Branch + Rewind non-destructive history.
	hist1, err := LoadHistoryMessages(vault, "s-life-1")
	if err != nil || len(hist1) < 2 {
		t.Fatalf("LoadHistoryMessages failed: len=%d err=%v", len(hist1), err)
	}
	bID, err := sess.Branch(hist1[0].ID, "alt-dilution")
	if err != nil || bID == "" {
		t.Fatalf("Branch failed: id=%q err=%v", bID, err)
	}
	if err := sess.Rewind(hist1[0].ID); err != nil {
		t.Fatalf("Rewind failed: %v", err)
	}

	// Test CompactNow emits EventContextCompacted with metadata.
	evCh, unsub := sess.Harness.Bus.Subscribe(16)
	defer unsub()
	compRes, err := sess.CompactNow(ctx)
	if err != nil {
		t.Fatalf("CompactNow failed: %v", err)
	}
	if compRes == nil || len(compRes.Anchored) == 0 {
		t.Fatalf("expected anchored invariants from CompactNow, got %+v", compRes)
	}
	sawCompactEv := false
	for len(evCh) > 0 {
		ev := <-evCh
		if ev.Kind == control.EventContextCompacted {
			sawCompactEv = true
			if len(ev.PreservedInvariants) == 0 {
				t.Fatalf("expected PreservedInvariants on EventContextCompacted, got %+v", ev)
			}
		}
	}
	if !sawCompactEv {
		t.Fatal("CompactNow did not emit EventContextCompacted")
	}

	// Test Handoff --local (zero LLM calls).
	noLLM := &hookScriptModel{
		handler: func(_ int, _ []*schema.Message) *schema.Message {
			t.Fatal("local handoff MUST NOT call LLM")
			return nil
		},
	}
	sess.Config.Model = noLLM
	newID, summary, err := sess.Handoff(ctx, true)
	if err != nil {
		t.Fatalf("Handoff(local=true) failed: %v", err)
	}
	if !strings.HasPrefix(newID, "handoff-") {
		t.Fatalf("unexpected handoff session ID: %q", newID)
	}
	if !strings.Contains(summary, "WB 定量实验设计") || !strings.Contains(summary, "100 uL") {
		t.Fatalf("local handoff summary missing goal/constraint:\n%s", summary)
	}

	newHist, err := LoadHistoryMessages(vault, newID)
	if err != nil || len(newHist) != 1 || newHist[0].Kind != "compaction" {
		t.Fatalf("expected single compaction handoff entry in new session, got %+v err=%v", newHist, err)
	}

	// Test ListSessions returns both sessions with metadata.
	list, err := ListSessions(vault)
	if err != nil {
		t.Fatalf("ListSessions failed: %v", err)
	}
	if len(list) < 2 {
		t.Fatalf("expected at least 2 sessions in ListSessions, got %+v", list)
	}
	foundOrig := false
	for _, s := range list {
		if s.ID == "s-life-1" {
			foundOrig = true
			if s.BranchCount < 1 {
				t.Fatalf("expected BranchCount >= 1 for s-life-1, got %+v", s)
			}
			if !strings.Contains(s.Title, "生物学重复") {
				t.Fatalf("expected Title derived from first user prompt, got %q", s.Title)
			}
		}
	}
	if !foundOrig {
		t.Fatalf("s-life-1 missing from ListSessions: %+v", list)
	}
}
