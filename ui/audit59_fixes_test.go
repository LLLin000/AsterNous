package ui

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/LLLin000/AsterCore/vizui/chatfence"
	"github.com/LLLin000/AsterUI/agent"
	"github.com/egoist/mygo/ui"

	asternous "github.com/LLLin000/AsterNous"
	"github.com/LLLin000/AsterNous/pkg/control"
)

func TestAudit59_EventApprovalRequired_Dedup_ModeLabScope_ForceApprovalUI(t *testing.T) {
	store := NewChatStore()
	store.ModeLab.Set(true)

	// 1. EventApprovalRequired with ask_user://prompt MUST NOT be blocked by ModeLab
	//    and MUST NOT render raw JSON diff preview in message stream.
	asst := store.BeginUserTurn("请帮我选择缓冲液", "turn-live-ask")
	asst.Text.Set("请选择缓冲液：")
	store.ApplyEvent(control.HarnessEvent{
		Kind:          control.EventApprovalRequired,
		TurnID:        "turn-live-ask",
		ToolName:      "ask_user",
		InterruptID:   "int-ask-live",
		URI:           "ask_user://prompt",
		ForceApproval: true,
		DiffPreview:   `{"question":"选择哪种缓冲液？","options":["PBS","TBS"]}`,
	})
	ap := asst.Approval.Peek()
	if ap == nil || ap.URI != "ask_user://prompt" {
		t.Fatalf("expected URI=ask_user://prompt on live turn approval, got %+v", ap)
	}
	if ap.ModeLab {
		t.Fatal("ModeLab shield must NOT block ask_user://prompt")
	}

	// 2. HydratePending / HydratePendingForTurn with same InterruptID MUST deduplicate
	//    and NEVER create a second phantom "restored-approval" turn!
	beforeCount := len(store.Turns.Peek())
	store.HydratePending(&asternous.ApprovalReq{
		InterruptID:   "int-ask-live",
		URI:           "ask_user://prompt",
		ForceApproval: true,
		DiffPreview:   `{"question":"选择哪种缓冲液？","options":["PBS","TBS"]}`,
	})
	if gotCount := len(store.Turns.Peek()); gotCount != beforeCount {
		t.Fatalf("HydratePending created duplicate phantom turn: before=%d after=%d", beforeCount, gotCount)
	}

	// 3. ModeLab scoping: benchtop URIs (pantry://, vivarium://, run://, timer://, eval://)
	//    and non-protocol assets are NOT blocked, while .md protocol docs ARE blocked.
	for _, benchURI := range []string{
		"pantry://item/PN-01",
		"vivarium://cage/C-104",
		"run://current",
		"timer://bench",
		"eval://python",
		"vault://assets/data.csv",
	} {
		if isProtocolDocWriteURI(benchURI) {
			t.Errorf("isProtocolDocWriteURI(%q) = true, want false", benchURI)
		}
	}
	for _, docURI := range []string{
		"asterml://current",
		"asterml://current/raw",
		"vault://protocol.md",
		"vault://sub/exp.md#L12",
		"exp.md",
	} {
		if !isProtocolDocWriteURI(docURI) {
			t.Errorf("isProtocolDocWriteURI(%q) = false, want true", docURI)
		}
	}

	// Verify live EventApprovalRequired on pantry:// under ModeLab=true leaves ModeLab=false on ApprovalSpec,
	// whereas ForceApproval=true hides "本会话允许" in the rendered Composer Approval Dock.
	store2 := NewChatStore()
	store2.ModeLab.Set(true)
	t2 := store2.BeginUserTurn("删除过期试剂", "turn-force-del")
	store2.ApplyEvent(control.HarnessEvent{
		Kind:          control.EventApprovalRequired,
		TurnID:        "turn-force-del",
		ToolName:      "act",
		InterruptID:   "int-force-del",
		URI:           "pantry://item/PN-01",
		ForceApproval: true,
		DiffPreview:   "--- before\n+++ after\n-PN-01",
	})
	if t2.Approval.Peek() == nil || t2.Approval.Peek().ModeLab {
		t.Fatalf("ModeLab must not disable pantry:// approval, got %+v", t2.Approval.Peek())
	}
	if !store2.IsApprovalForced("int-force-del") {
		t.Fatal("expected IsApprovalForced(int-force-del)=true")
	}

	ttForce := ui.NewTesterWith(func() {
		RenderChat(store2, ChatCallbacks{StaticOrb: true})
	}, 900, 680, ui.TesterOptions{})
	ttForce.Advance(600 * time.Millisecond)
	if ttForce.HasText("本会话允许") {
		t.Fatalf("ForceApproval dock MUST hide 本会话允许 button, texts=%v", ttForce.Texts())
	}
	if !ttForce.HasText("批准一次") || !ttForce.HasText("拒绝并纠偏") {
		t.Fatalf("ForceApproval dock must still show 批准一次 & 拒绝并纠偏, texts=%v", ttForce.Texts())
	}
	if ttForce.HasText("实验执行中，方案已锁定只读") {
		t.Fatalf("pantry:// action must not display ModeLab protocol lock banner, texts=%v", ttForce.Texts())
	}

	// Verify ModeLab DOES lock asterml://current edits.
	store3 := NewChatStore()
	store3.ModeLab.Set(true)
	t3 := store3.BeginUserTurn("修改实验方案", "turn-doc-edit")
	store3.ApplyEvent(control.HarnessEvent{
		Kind:        control.EventApprovalRequired,
		TurnID:      "turn-doc-edit",
		ToolName:    "edit",
		InterruptID: "int-doc-edit",
		URI:         "asterml://current",
		DiffPreview: "--- a\n+++ b\n+step",
	})
	if t3.Approval.Peek() == nil || !t3.Approval.Peek().ModeLab {
		t.Fatalf("expected ModeLab=true on asterml://current write, got %+v", t3.Approval.Peek())
	}

	// Verify reverse-order dedup: HydratePending arrives before EventApprovalRequired.
	storeRev := NewChatStore()
	storeRev.HydratePending(&asternous.ApprovalReq{
		InterruptID: "int-rev-1",
		URI:         "vault://exp.md",
		DiffPreview: "-a\n+b",
	})
	storeRev.ApplyEvent(control.HarnessEvent{
		Kind:        control.EventApprovalRequired,
		TurnID:      "turn-live-rev",
		ToolName:    "edit",
		InterruptID: "int-rev-1",
		URI:         "vault://exp.md",
		DiffPreview: "-a\n+b",
	})
	activeApprovals := 0
	for _, tm := range storeRev.Turns.Peek() {
		if tm != nil && tm.Approval.Peek() != nil {
			activeApprovals++
		}
	}
	if activeApprovals != 1 {
		t.Fatalf("expected exactly 1 active approval after reverse-order dedup, got %d", activeApprovals)
	}

	// Verify freeform custom answer typed in Composer while ask_user is pending
	// calls OnAnswerAskUser (NOT OnDenyAndSteer) and clears store.Input.
	storeFree := NewChatStore()
	tf := storeFree.BeginUserTurn("设计染色", "turn-free-ask")
	tf.Done.Set(true)
	storeFree.Streaming.Set(false)
	storeFree.ApplyEvent(control.HarnessEvent{
		Kind:          control.EventApprovalRequired,
		TurnID:        "turn-free-ask",
		ToolName:      "ask_user",
		InterruptID:   "int-free-1",
		URI:           "ask_user://prompt",
		ForceApproval: true,
		DiffPreview:   `{"question":"请输入抗体稀释比","options":["1:100","1:200"]}`,
	})
	var gotFreeID, gotFreeAns string
	var gotDeny bool
	storeFree.Hooks.OnAnswerAskUser = func(id, ans string) {
		gotFreeID, gotFreeAns = id, ans
		storeFree.ClearApproval(id)
	}
	storeFree.Hooks.OnDenyAndSteer = func(_, _ string) {
		gotDeny = true
	}
	storeFree.Input.Set("1:500 过夜 4°C")
	ttFree := ui.NewTesterWith(func() {
		RenderChat(storeFree, ChatCallbacks{StaticOrb: true})
	}, 900, 680, ui.TesterOptions{})
	ttFree.Advance(300 * time.Millisecond)
	if err := ttFree.Click("发送"); err != nil {
		t.Fatalf("click 发送 for freeform ask_user failed: %v", err)
	}
	ttFree.Frame()
	if gotDeny {
		t.Fatal("freeform ask_user submit must NOT invoke OnDenyAndSteer")
	}
	if gotFreeID != "int-free-1" || gotFreeAns != "1:500 过夜 4°C" {
		t.Fatalf("expected OnAnswerAskUser(int-free-1, 1:500 过夜 4°C), got (%q, %q)", gotFreeID, gotFreeAns)
	}
	if storeFree.Input.Peek() != "" {
		t.Fatalf("expected store.Input cleared after ask_user reply, got %q", storeFree.Input.Peek())
	}
}

func TestAudit59_EvalMobileMode_And_MediaStripProjection(t *testing.T) {
	// 1. LiveControllerOptions{EvalMobileMode: true} wires EvalPolicy.MobileMode into SessionConfig.
	store := NewChatStore()
	store.SetAPIKey("test-key")
	ctrl := NewLiveController(store, LiveControllerOptions{
		VaultRoot:      t.TempDir(),
		SessionID:      "mobile-eval-test",
		EvalMobileMode: true,
	})
	defer func() { _ = ctrl.Close() }()
	st := DefaultSettings()
	st.BaseURL = "http://127.0.0.1:11434/v1"
	st.ModelID = "qwen2.5:14b"
	if err := ctrl.ApplySettings(context.Background(), st); err != nil {
		t.Fatalf("ApplySettings: %v", err)
	}
	if sess := ctrl.session(); sess == nil || !sess.Config.EvalPolicy.MobileMode {
		t.Fatalf("expected EvalPolicy.MobileMode=true on opened session, got %+v", sess)
	}

	// 2. EventToolResult from eval surfaces artifacts onto TurnExt.Artifacts (deduplicated)
	//    and renders clickable chips via chatfence.RenderMediaStrip.
	uiStore := NewChatStore()
	tm := uiStore.BeginUserTurn("绘制剂量效应曲线", "turn-eval-media")
	uiStore.ApplyEvent(control.HarnessEvent{
		Kind:       control.EventToolResult,
		TurnID:     "turn-eval-media",
		ToolName:   "eval",
		CallID:     "ev-1",
		ToolOutput: `{"ok":true,"runtime":"python","artifacts":[{"path":"/tmp/figures/ic50.png","rel_path":"figures/ic50.png","kind":"image","size_bytes":2048}]}`,
	})
	// Duplicate artifact path should be ignored cleanly.
	uiStore.ApplyEvent(control.HarnessEvent{
		Kind:     control.EventToolResult,
		TurnID:   "turn-eval-media",
		ToolName: "eval",
		CallID:   "ev-2",
		Artifacts: []control.ToolArtifact{
			{Path: "/tmp/figures/ic50.png", RelPath: "figures/ic50.png", Kind: "image", SizeByte: 2048},
			{Path: "/tmp/figures/curve.svg", RelPath: "figures/curve.svg", Kind: "svg", SizeByte: 1024},
		},
	})
	tm.Text.Set("已生成剂量效应拟合图。")
	tm.Done.Set(true)
	uiStore.Streaming.Set(false)

	ext := uiStore.TurnExtOf("turn-eval-media")
	arts := ext.Artifacts.Peek()
	if len(arts) != 2 {
		t.Fatalf("expected 2 deduplicated eval media artifacts, got %+v", arts)
	}
	if arts[0] != (chatfence.MediaArtifact{Path: "/tmp/figures/ic50.png", RelPath: "figures/ic50.png", Kind: "image", SizeByte: 2048}) {
		t.Fatalf("unexpected first artifact: %+v", arts[0])
	}

	var openedCitation agent.CitationItem
	tt := ui.NewTesterWith(func() {
		RenderChat(uiStore, ChatCallbacks{
			StaticOrb: true,
			OnOpenCitation: func(c agent.CitationItem) {
				openedCitation = c
			},
		})
	}, 900, 680, ui.TesterOptions{})
	tt.Advance(300 * time.Millisecond)
	if !tt.HasText("figures/ic50.png") || !tt.HasText("figures/curve.svg") {
		t.Fatalf("expected RenderMediaStrip chips in chat view, texts=%v", tt.Texts())
	}
	if err := tt.Click("图像 · figures/ic50.png"); err != nil {
		t.Fatalf("click media strip chip failed: %v", err)
	}
	tt.Frame()
	if openedCitation.URI != "gallery://file/figures/ic50.png" {
		t.Fatalf("expected clicked media strip fallback URI gallery://file/figures/ic50.png, got %+v", openedCitation)
	}
}

func TestAudit59_ChineseWorkFold_Clipboard_And_SubagentErrorState(t *testing.T) {
	// 1. humanToolLabelZH localizes act, eval, ask_user (zero raw English tool names).
	for _, tc := range []struct {
		tool string
		want string
	}{
		{"act", "工作区操作"},
		{"eval", "科学计算与绘图"},
		{"ask_user", "向研究者确认"},
	} {
		got := humanToolLabelZH(tc.tool, false)
		if got != tc.want {
			t.Errorf("humanToolLabelZH(%q, false) = %q, want %q", tc.tool, got, tc.want)
		}
		if strings.EqualFold(got, tc.tool) {
			t.Errorf("humanToolLabelZH(%q, false) leaked raw English tool name", tc.tool)
		}
	}

	// 2. EventToolStarted/Result for act populates ActivityItem.Action with localized verb,
	//    and failed EventSubagentProgress marks Done=true + IsError=true with readable text.
	store := NewChatStore()
	asst := store.BeginUserTurn("领用 PBS 并检索文献", "turn-p17")
	store.ApplyEvent(control.HarnessEvent{
		Kind:         control.EventToolStarted,
		TurnID:       "turn-p17",
		ToolName:     "act",
		CallID:       "c-act-1",
		ToolArgsJSON: `{"action":"pantry.dispense","target":"pantry://item/PN-12","params":{"qty":10,"unit":"mL"}}`,
	})
	acts := asst.Activities.Peek()
	if len(acts) != 1 || acts[0].Action != "试剂领用出库" || acts[0].Detail != "pantry://item/PN-12" {
		t.Fatalf("expected localized act ActivityItem, got %+v", acts)
	}

	store.ApplyEvent(control.HarnessEvent{
		Kind:         control.EventSubagentProgress,
		ParentTurnID: "turn-p17",
		AgentID:      "sub-err-1",
		Text:         "started: audit",
	})
	store.ApplyEvent(control.HarnessEvent{
		Kind:         control.EventSubagentProgress,
		ParentTurnID: "turn-p17",
		AgentID:      "sub-err-1",
		IsError:      true,
		Error:        "upstream timeout",
	})
	ext := store.TurnExtOf("turn-p17")
	subs := ext.Subagents.Peek()
	if len(subs) != 1 || !subs[0].Done || !subs[0].IsError || !strings.Contains(subs[0].Text, "upstream timeout") {
		t.Fatalf("expected failed subagent Done=true IsError=true with error message, got %+v", subs)
	}

	// 3. Turn 复制 button writes clipboard cleanly without panic.
	asst.Text.Set("最终配液方案：PBS 10 mL")
	asst.Done.Set(true)
	store.Streaming.Set(false)
	tt := ui.NewTesterWith(func() {
		RenderChat(store, ChatCallbacks{StaticOrb: true})
	}, 900, 680, ui.TesterOptions{})
	tt.Advance(300 * time.Millisecond)
	if !tt.HasText("试剂领用出库") {
		t.Fatalf("expected localized act verb in WorkFold, texts=%v", tt.Texts())
	}
	if !tt.HasText("失败：upstream timeout") {
		t.Fatalf("expected failed subagent message in chat, texts=%v", tt.Texts())
	}
	if err := tt.Click("复制"); err != nil {
		t.Fatalf("click 复制 failed: %v", err)
	}
	tt.Frame()
	if !tt.HasText("已复制") {
		t.Fatalf("expected inline 已复制 checkmark morph after copy click, texts=%v", tt.Texts())
	}
	if store.GlobalStatus.Peek() != "" {
		t.Fatalf("expected no noisy GlobalStatus toast on routine copy, got %q", store.GlobalStatus.Peek())
	}
}
