package runtime

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/LLLin000/AsterNous/pkg/aci"
	"github.com/LLLin000/AsterNous/pkg/control"
	"github.com/LLLin000/AsterNous/pkg/host"
)

func TestApprovalAutoEdit_WorkspaceURIsAndForceApprovalGuards(t *testing.T) {
	if got := ResolveApprovalMode("", false, false); got != ApprovalAutoEdit {
		t.Fatalf("ResolveApprovalMode default = %q, want %q", got, ApprovalAutoEdit)
	}

	tmpVault := t.TempDir()
	allowed := []string{
		"asterml://current",
		"ledger://current",
		"obj://plate_1",
		"scene://sc_1",
		"viz://v1",
		"draft://d1",
		"plate://p1",
		"pantry://item/PN-001",
		"vivarium://cage/C-104",
		"calendar://events",
		"gallery://photo/PH-1",
		"krt://rows",
		"timer://bench",
		"run://current",
		"ui://state",
		"app://open",
		"cfg://settings",
		"eval://python",
		"act://pantry.dispense",
		"vault://exp.asterml",
		"vault://sub/exp.asterml",
		"exp.asterml",
	}
	for _, u := range allowed {
		if !isURIWithinVault(tmpVault, u) {
			t.Errorf("isURIWithinVault(%q) = false, want true", u)
		}
	}

	disallowed := []string{
		"vault://../secret.txt",
		"VAULT://..\\secret.txt",
		"../outside.asterml",
		"ask_user://prompt",
		"https://example.com/file",
		"http://localhost/test",
		"file:///etc/passwd",
	}
	for _, u := range disallowed {
		if isURIWithinVault(tmpVault, u) {
			t.Errorf("isURIWithinVault(%q) = true, want false", u)
		}
	}

	// Audit ActionRegistry ForceApproval invariants.
	reg := DefaultActionRegistry()
	for _, mustForce := range []string{
		"vault.seal",
		"run.unblind",
		"vault.delete",
		"pantry.delete",
		"pantry.box_delete",
		"vivarium.delete",
		"vivarium.attrition",
	} {
		sp, ok := reg.Lookup(mustForce)
		if !ok || !sp.ForceApproval {
			t.Fatalf("action %q must have ForceApproval=true, got %+v (ok=%v)", mustForce, sp, ok)
		}
	}
	for _, daily := range []string{
		"pantry.dispense",
		"vivarium.split",
		"vivarium.weigh",
		"calendar.reschedule",
		"timer.start",
		"run.actual",
		"ui.sync_lan",
	} {
		sp, ok := reg.Lookup(daily)
		if !ok || sp.ForceApproval {
			t.Fatalf("daily action %q must have ForceApproval=false, got %+v (ok=%v)", daily, sp, ok)
		}
	}

	// End-to-end: under default ApprovalAutoEdit, daily pantry.dispense executes
	// directly with zero modal pause, while pantry.delete MUST pause with
	// ForceApproval=true and refuse ApproveForSession (GrantSession).
	vault, _, doc, gate, router := setupRuntimeEnv(t)
	ws := &fakeActionWorkspaceHost{}
	ctx := context.Background()

	step := 0
	llm := &hookScriptModel{
		handler: func(_ int, _ []*schema.Message) *schema.Message {
			step++
			switch step {
			case 1:
				return schema.AssistantMessage("", []schema.ToolCall{{
					ID:   "tc-dispense",
					Type: "function",
					Function: schema.FunctionCall{
						Name:      "act",
						Arguments: `{"action":"pantry.dispense","target":"pantry://item/PN-01","params":{"qty":500,"unit":"uL"}}`,
					},
				}})
			case 2:
				return schema.AssistantMessage("", []schema.ToolCall{{
					ID:   "tc-delete",
					Type: "function",
					Function: schema.FunctionCall{
						Name:      "act",
						Arguments: `{"action":"pantry.delete","target":"pantry://item/PN-01","params":{"reason":"expired"}}`,
					},
				}})
			default:
				return schema.AssistantMessage("All done.", nil)
			}
		},
	}

	sess, err := OpenSession(ctx, SessionConfig{
		VaultRoot: vault,
		SessionID: "s-autoedit-vs-force",
		DocID:     "exp-01",
		Goal:      "auto-edit vs force approval",
		Model:     llm,
		Doc:       doc,
		Gate:      gate,
		Router:    router,
		Host:      &host.Host{Workspace: ws},
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer sess.Close()

	evCh, unsub := sess.Harness.Bus.Subscribe(64)
	defer unsub()

	res1, err := sess.Send(ctx, "Dispense then delete", "")
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	// pantry.dispense should have auto-committed without pausing!
	if len(ws.committed) != 1 || ws.committed[0].Action != "pantry.dispense" {
		t.Fatalf("expected pantry.dispense to auto-commit under default ApprovalAutoEdit, committed=%+v", ws.committed)
	}
	// pantry.delete MUST pause with ForceApproval=true.
	if res1.PendingApproval == nil || !res1.PendingApproval.ForceApproval || res1.PendingApproval.URI != "pantry://item/PN-01" {
		t.Fatalf("expected pantry.delete ForceApproval pause with URI, got %+v", res1.PendingApproval)
	}

	// Verify EventApprovalRequired published URI and ForceApproval=true.
	var sawApprEv bool
	for drain := true; drain; {
		select {
		case ev := <-evCh:
			if ev.Kind == control.EventApprovalRequired {
				sawApprEv = true
				if ev.URI != "pantry://item/PN-01" || !ev.ForceApproval {
					t.Fatalf("EventApprovalRequired missing URI/ForceApproval: %+v", ev)
				}
			}
		default:
			drain = false
		}
	}
	if !sawApprEv {
		t.Fatal("expected EventApprovalRequired on EventBus")
	}

	// ApproveForSession MUST refuse GrantSession for ForceApproval writes.
	if _, err := sess.ApproveForSession(ctx, res1.PendingApproval.InterruptID); err == nil || !strings.Contains(err.Error(), "SESSION_GRANT_FORBIDDEN") {
		t.Fatalf("expected SESSION_GRANT_FORBIDDEN on ApproveForSession for ForceApproval, got %v", err)
	}
	if sess.Harness.HasSessionGrant(approvalGrantKey("act", "pantry://item/PN-01")) {
		t.Fatal("ForceApproval action must never record a session grant")
	}
	if sess.PendingApproval() == nil {
		t.Fatal("pending approval should remain intact after refused ApproveForSession")
	}

	// Explicit one-time RespondApproval succeeds.
	res2, err := sess.RespondApproval(ctx, res1.PendingApproval.InterruptID, true)
	if err != nil {
		t.Fatalf("RespondApproval: %v", err)
	}
	if res2.PendingApproval != nil || len(ws.committed) != 2 || ws.committed[1].Action != "pantry.delete" {
		t.Fatalf("expected pantry.delete commit after explicit approval, committed=%+v", ws.committed)
	}
}

func TestAskUser_EndToEndAnswerRoundTrip(t *testing.T) {
	vault, _, doc, gate, router := setupRuntimeEnv(t)
	ctx := context.Background()

	var observedToolResult string
	step := 0
	llm := &hookScriptModel{
		handler: func(_ int, msgs []*schema.Message) *schema.Message {
			step++
			if step == 1 {
				return schema.AssistantMessage("", []schema.ToolCall{{
					ID:   "tc-ask-1",
					Type: "function",
					Function: schema.FunctionCall{
						Name:      "ask_user",
						Arguments: `{"question":"Choose blocking buffer","options":["5% BSA/PBS","5% Normal Goat Serum","1% BSA + Triton"],"default_value":"5% BSA/PBS"}`,
					},
				}})
			}
			for i := len(msgs) - 1; i >= 0; i-- {
				if msgs[i] != nil && msgs[i].Role == schema.Tool && msgs[i].ToolName == "ask_user" {
					observedToolResult = msgs[i].Content
					break
				}
			}
			return schema.AssistantMessage("Proceeding with your selected blocking buffer.", nil)
		},
	}

	sess, err := OpenSession(ctx, SessionConfig{
		VaultRoot:    vault,
		SessionID:    "s-ask-user-roundtrip",
		DocID:        "exp-01",
		Goal:         "ask_user answer delivery",
		Model:        llm,
		Doc:          doc,
		Gate:         gate,
		Router:       router,
		ApprovalMode: ApprovalAutoEdit,
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer sess.Close()

	evCh, unsub := sess.Harness.Bus.Subscribe(32)
	defer unsub()

	res1, err := sess.Send(ctx, "Configure IF blocking", "")
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if res1.PendingApproval == nil {
		t.Fatal("ask_user MUST pause even under ApprovalAutoEdit")
	}
	if res1.PendingApproval.URI != "ask_user://prompt" || !res1.PendingApproval.ForceApproval {
		t.Fatalf("unexpected ask_user PendingApproval: %+v", res1.PendingApproval)
	}

	// Verify EventApprovalRequired includes URI="ask_user://prompt".
	var sawAskEvent bool
	for drain := true; drain; {
		select {
		case ev := <-evCh:
			if ev.Kind == control.EventApprovalRequired && ev.URI == "ask_user://prompt" {
				sawAskEvent = true
			}
		default:
			drain = false
		}
	}
	if !sawAskEvent {
		t.Fatal("expected EventApprovalRequired with URI=ask_user://prompt")
	}

	// Answering via RespondApprovalWithAnswer delivers the exact chosen non-default option
	// cleanly as the ask_user tool output without touching SteeringQueue.
	res2, err := sess.RespondApprovalWithAnswer(ctx, res1.PendingApproval.InterruptID, true, "5% Normal Goat Serum")
	if err != nil {
		t.Fatalf("RespondApprovalWithAnswer: %v", err)
	}
	if res2.PendingApproval != nil {
		t.Fatalf("unexpected second pause: %+v", res2.PendingApproval)
	}
	if len(sess.PendingSteerings()) != 0 {
		t.Fatalf("ask_user answer must not pollute SteeringQueue: %v", sess.PendingSteerings())
	}

	var parsed struct {
		OK       bool   `json:"ok"`
		Question string `json:"question"`
		Answer   string `json:"answer"`
		Status   string `json:"status"`
	}
	if err := json.Unmarshal([]byte(observedToolResult), &parsed); err != nil {
		t.Fatalf("unmarshal ask_user tool result %q: %v", observedToolResult, err)
	}
	if !parsed.OK || parsed.Answer != "5% Normal Goat Serum" || parsed.Status == "skipped" {
		t.Fatalf("ask_user tool result = %+v, want ok=true answer='5%% Normal Goat Serum'", parsed)
	}

	// Fallback check: empty UserAnswer falls back to DefaultValue.
	askTool := buildAskUserTool(nil)
	pw, err := askTool.PrepareWrite(ctx, "a-def", `{"question":"Buffer?","options":["PBS","TBS"],"default_value":"TBS"}`)
	if err != nil {
		t.Fatalf("PrepareWrite: %v", err)
	}
	outDef, err := askTool.CommitWrite(ctx, pw)
	if err != nil || !strings.Contains(outDef, `"answer":"TBS"`) {
		t.Fatalf("expected fallback to default_value TBS, got out=%q err=%v", outDef, err)
	}
}

func TestEval_TimeoutClampAndRecursiveMediaScan(t *testing.T) {
	cases := []struct {
		in   int
		want time.Duration
	}{
		{-5, 15 * time.Second},
		{0, 15 * time.Second},
		{10, 10 * time.Second},
		{30, 30 * time.Second},
		{45, 30 * time.Second},
		{120, 30 * time.Second},
	}
	for _, tc := range cases {
		if got := clampEmbeddedJSTimeout(tc.in); got != tc.want {
			t.Errorf("clampEmbeddedJSTimeout(%d) = %v, want %v", tc.in, got, tc.want)
		}
	}

	root := t.TempDir()
	// Pre-existing file should not be flagged as new.
	if err := os.MkdirAll(filepath.Join(root, "figures"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "figures", "old.png"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}

	before := snapshotMediaFiles(root)

	// Write new files at root, depth 1, depth 4, depth 5 (too deep), and skipped dirs.
	mustWrite := func(rel, content string) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("top.png", "png1")
	mustWrite("exports/dose_curve.svg", "<svg/>")
	mustWrite("d1/d2/d3/d4/depth4.png", "png4")
	mustWrite("d1/d2/d3/d4/d5/depth5_skip.png", "png5")
	mustWrite(".git/ignored.png", "git")
	mustWrite("node_modules/ignored.png", "nm")
	mustWrite(".asterlab/ignored.png", "al")
	mustWrite("tool_out/ignored.png", "to")

	arts := detectNewMediaFiles(root, root, before)
	got := map[string]string{}
	for _, a := range arts {
		got[a.RelPath] = a.Kind
	}

	for _, want := range []string{"top.png", "exports/dose_curve.svg", "d1/d2/d3/d4/depth4.png"} {
		if _, ok := got[want]; !ok {
			t.Errorf("expected recursive media scan to detect %q, got %+v", want, got)
		}
	}
	for _, forbid := range []string{
		"figures/old.png",
		"d1/d2/d3/d4/d5/depth5_skip.png",
		".git/ignored.png",
		"node_modules/ignored.png",
		".asterlab/ignored.png",
		"tool_out/ignored.png",
	} {
		if _, ok := got[forbid]; ok {
			t.Errorf("media scan must NOT include %q, got %+v", forbid, got)
		}
	}
}

type capturingToolInfoModel struct {
	boundTools []*schema.ToolInfo
	step       int
	toolCalls  []schema.ToolCall
	finalText  string
}

func (m *capturingToolInfoModel) Generate(_ context.Context, _ []*schema.Message, _ ...einomodel.Option) (*schema.Message, error) {
	m.step++
	if m.step == 1 && len(m.toolCalls) > 0 {
		return schema.AssistantMessage("", m.toolCalls), nil
	}
	return schema.AssistantMessage(m.finalText, nil), nil
}

func (m *capturingToolInfoModel) Stream(_ context.Context, _ []*schema.Message, _ ...einomodel.Option) (*schema.StreamReader[*schema.Message], error) {
	return nil, nil
}

func (m *capturingToolInfoModel) WithTools(tools []*schema.ToolInfo) (einomodel.ToolCallingChatModel, error) {
	cp := *m
	cp.boundTools = append([]*schema.ToolInfo(nil), tools...)
	// Also record on parent pointer so test can inspect bound tools.
	m.boundTools = cp.boundTools
	return &cp, nil
}

func TestDelegate_InheritsSchemesAndUnifiedReadInfo_AndAdvisoryLists6Primitives(t *testing.T) {
	customCalled := false
	schemes := NewDefaultSchemeRegistry()
	schemes.Register(SchemeSpec{
		Scheme:    "customlab",
		Backing:   "runtime",
		WriteTier: WriteTierReadOnly,
		ReadHandler: func(_ context.Context, uri, _ string) (string, error) {
			customCalled = true
			return `{"custom_uri":"` + uri + `","ok":true}`, nil
		},
	})

	subModel := &capturingToolInfoModel{
		toolCalls: []schema.ToolCall{
			{ID: "sub-r1", Type: "function", Function: schema.FunctionCall{Name: "read", Arguments: `{"uri":"scheme://index"}`}},
			{ID: "sub-r2", Type: "function", Function: schema.FunctionCall{Name: "read", Arguments: `{"uri":"customlab://probe"}`}},
		},
		finalText: `{"summary":"Verified scheme index and customlab handler"}`,
	}

	h, err := NewScientificHarness(context.Background(), HarnessConfig{
		VaultRoot: t.TempDir(),
		Model:     subModel,
		Schemes:   schemes,
	})
	if err != nil {
		t.Fatalf("NewScientificHarness: %v", err)
	}

	var delegateTool LoopTool
	for _, tl := range h.Tools {
		if tl.Name == "delegate" {
			delegateTool = tl
			break
		}
	}
	if delegateTool.Run == nil {
		t.Fatal("delegate tool not found in harness")
	}

	out, err := delegateTool.Run(context.Background(), "del-1", `{"task":"Inspect schemes"}`)
	if err != nil {
		t.Fatalf("delegate failed: %v", err)
	}
	if !customCalled {
		t.Fatal("expected delegate subagent to invoke custom SchemeRegistry ReadHandler")
	}
	if !strings.Contains(out, "Verified scheme index") {
		t.Fatalf("unexpected delegate output: %s", out)
	}
	if len(subModel.boundTools) != 1 || subModel.boundTools[0] == nil {
		t.Fatalf("expected 1 read tool bound to subagent, got %+v", subModel.boundTools)
	}
	if !strings.Contains(subModel.boundTools[0].Desc, "scheme://index") || !strings.Contains(subModel.boundTools[0].Desc, "vivarium://") {
		t.Fatalf("delegate subagent received stale read ToolInfo desc: %q", subModel.boundTools[0].Desc)
	}

	// Verify buildAdvisoryReminder lists the 6 current unified primitives.
	svc := aci.NewService(aci.Config{})
	adv := buildAdvisoryReminder(context.Background(), svc, "prepare solution", ACIKeyword)
	if !strings.Contains(adv, "all 6 unified scientific primitives (read, edit, act, eval, ask_user, delegate)") {
		t.Fatalf("stale advisory reminder text: %s", adv)
	}
	if strings.Contains(adv, "compute, viz") {
		t.Fatalf("advisory reminder still mentions retired compute/viz primitives: %s", adv)
	}
}
