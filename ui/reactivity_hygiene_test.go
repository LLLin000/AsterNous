package ui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/LLLin000/AsterUI/agent"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	asternous "github.com/LLLin000/AsterNous"
	"github.com/LLLin000/AsterNous/pkg/control"
)

func assertNoUntracked(t *testing.T, label string, tt *ui.Tester) {
	t.Helper()
	var own []string
	var all []string
	for _, loc := range tt.Untracked() {
		all = append(all, loc)
		if strings.Contains(loc, "AsterNous/ui/") || strings.Contains(loc, `AsterNous\ui\`) {
			own = append(own, loc)
		}
	}
	if len(own) > 0 {
		t.Fatalf("%s: found untracked signal reads in AsterNous/ui:\n%s", label, strings.Join(own, "\n"))
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		var ownSE []string
		for _, loc := range se {
			if strings.Contains(loc, "AsterNous/ui/") || strings.Contains(loc, `AsterNous\ui\`) {
				ownSE = append(ownSE, loc)
			}
		}
		if len(ownSE) > 0 {
			t.Fatalf("%s: found static effects in AsterNous/ui:\n%s", label, strings.Join(ownSE, "\n"))
		}
	}
	if len(all) > 0 {
		t.Logf("%s: external untracked reads (outside AsterNous/ui): %v", label, all)
	}
}

func TestMyGo10ReactivityHygiene_ChatDynamicListAndFollowEnd(t *testing.T) {
	store := NewChatStore()
	store.Sessions.Set([]SessionMeta{
		{ID: "default", Title: "会话 A"},
		{ID: "sess-2", Title: "会话 B"},
	})
	store.ActiveSessionID.Set("default")
	store.Ledger.Set([]asternous.WorkspaceEntry{
		{ID: "l1", Kind: asternous.StateConfirmedFact, Summary: "4 组 × 4 复孔"},
		{ID: "l2", Kind: asternous.StateCandidateOption, Summary: "采用 96 孔板"},
	})

	tt := ui.NewTesterWith(func() {
		RenderChat(store, ChatCallbacks{
			StaticOrb: true,
			OnAttach:  func() {},
		})
	}, 960, 720, ui.TesterOptions{})
	tt.Frame()
	assertNoUntracked(t, "empty chat", tt)

	// Appending multiple turns dynamically must mount new turns in ui.List without manual rebuilds.
	for i := 1; i <= 12; i++ {
		turnID := fmt.Sprintf("turn-dyn-%d", i)
		asst := store.BeginUserTurn(fmt.Sprintf("动态提问 #%d：请给出第 %d 组方案。", i, i), turnID)
		store.ApplyEvent(control.HarnessEvent{
			Kind:   control.EventTextDelta,
			TurnID: turnID,
			Text:   fmt.Sprintf("这是第 **%d** 轮实验回复：体积 `100 µL/孔`，含 20%% 余量。\n\n第 %d 段补充说明用于撑开列表高度。", i, i),
		})
		asst.Citations.Set([]agent.CitationItem{
			{ID: fmt.Sprintf("cite-%d", i), Label: fmt.Sprintf("文献来源-%d", i), URI: fmt.Sprintf("doi://10.1000/%d", i)},
		})
		store.ApplyEvent(control.HarnessEvent{
			Kind:   control.EventTurnCompleted,
			TurnID: turnID,
		})
		tt.Advance(600 * time.Millisecond)
	}

	if !tt.HasText("动态提问 #12：请给出第 12 组方案。") {
		t.Fatalf("expected latest appended user turn #12 mounted in ui.List, texts=%v", tt.Texts())
	}
	if !tt.HasText("文献来源-12") {
		t.Fatalf("expected post-reveal citation chip for turn #12 after streaming finished, texts=%v", tt.Texts())
	}

	// Toggle reactive controls (ledger expand, model picker, session switch, mobile preview, debug mode).
	store.LedgerExpanded.Set(true)
	store.ModelPickerOpen.Set(true)
	store.SwitchSession("sess-2")
	store.MobilePreview.Set(true)
	store.DebugMode.Set(true)
	tt.Frame()
	assertNoUntracked(t, "chat after dynamic turns & toggles", tt)

	// Scroll up away from the end -> floating "跳至最新 ↓" pill must appear reactively,
	// and clicking it must scroll back to the end and dismiss the pill.
	store.MobilePreview.Set(false)
	store.ModelPickerOpen.Set(false)
	store.LedgerExpanded.Set(false)
	tt.Frame()

	for range 8 {
		tt.Scroll(ui.Point{X: 480, Y: 360}, 0, -400)
		tt.Frame()
	}
	if !tt.HasText("跳至最新 ↓") {
		t.Fatalf("expected floating '跳至最新 ↓' pill when scrolled away from end, texts=%v", tt.Texts())
	}
	if err := tt.Click("跳至最新"); err != nil {
		t.Fatalf("click '跳至最新' pill failed: %v", err)
	}
	tt.Advance(400 * time.Millisecond)
	if tt.HasText("跳至最新 ↓") {
		t.Fatalf("expected '跳至最新 ↓' pill hidden after scrolling back to end, texts=%v", tt.Texts())
	}
	assertNoUntracked(t, "chat after scroll-to-end", tt)
}

func TestMyGo10ReactivityHygiene_RevealedGatingAndDiffView(t *testing.T) {
	store := NewChatStore()
	asst := store.BeginUserTurn("测试流式显示与 diff 预览", "turn-stream")
	asst.Citations.Set([]agent.CitationItem{
		{ID: "c-stream", Label: "PubMed 抗体参考", URI: "pmid://123456"},
	})
	store.ApplyEvent(control.HarnessEvent{
		Kind:   control.EventTextDelta,
		TurnID: "turn-stream",
		Text:   "流式输出第一段内容，正在逐步生成实验步骤与参数建议。",
	})

	tt := ui.NewTesterWith(func() {
		RenderChat(store, ChatCallbacks{StaticOrb: true})
	}, 960, 720, ui.TesterOptions{})
	tt.Frame()

	// While still streaming (Done == false), post-response citations must stay gated.
	if tt.HasText("PubMed 抗体参考") {
		t.Fatalf("expected citation chip gated while turn is still streaming, texts=%v", tt.Texts())
	}

	// Finish turn and advance past word reveal + fade -> citations appear smoothly.
	store.ApplyEvent(control.HarnessEvent{
		Kind:   control.EventTurnCompleted,
		TurnID: "turn-stream",
	})
	tt.Advance(900 * time.Millisecond)
	if !tt.HasText("PubMed 抗体参考") {
		t.Fatalf("expected citation chip shown after md.Revealed() becomes true, texts=%v", tt.Texts())
	}

	// Hydrate both a unified diff (editor.DiffView) and a summary-only fallback diff.
	store.ApplyEvent(control.HarnessEvent{
		Kind:        control.EventApprovalRequired,
		TurnID:      "turn-stream",
		InterruptID: "int-diff-1",
		DiffPreview: "--- exp-if.asterml\n+++ exp-if.asterml\n@@ -12,1 +12,1 @@\n-replicates: 3\n+replicates: 4\n",
	})
	tt.Advance(100 * time.Millisecond)
	if !tt.HasText("文档修改确认") || !tt.HasText("批准写入") {
		t.Fatalf("expected approval card with DiffView rendered, texts=%v", tt.Texts())
	}

	// Summary-only fallback preview without +/- hunks.
	asst.Approval.Set(&agent.ApprovalSpec{
		InterruptID: "int-summary-2",
		URI:         "exp-if.asterml",
		DiffPreview: "将在步骤 2 插入配液计算器模块（无文本差异摘要）",
	})
	tt.Frame()
	if !tt.HasText("将在步骤 2 插入配液计算器模块（无文本差异摘要）") {
		t.Fatalf("expected summary-only diff fallback text, texts=%v", tt.Texts())
	}
	assertNoUntracked(t, "stream reveal & diff view", tt)
}

func TestMyGo10ReactivityHygiene_ComposerTextAreaKeys(t *testing.T) {
	store := NewChatStore()
	var sent []string
	tt := ui.NewTesterWith(func() {
		RenderChat(store, ChatCallbacks{
			StaticOrb: true,
			OnSend: func(prompt string) {
				sent = append(sent, prompt)
			},
		})
	}, 960, 720, ui.TesterOptions{})
	tt.Frame()

	if err := tt.Click("实验指令输入"); err != nil {
		t.Fatalf("focus composer textarea failed: %v", err)
	}
	tt.Type("第一行内容")
	tt.Key(ui.Shift, ui.KeyEnter)
	tt.Type("第二行内容")
	tt.Frame()

	if len(sent) != 0 {
		t.Fatalf("Shift+Enter must insert newline without sending, got sent=%v", sent)
	}
	if got := store.Input.Peek(); got != "第一行内容\n第二行内容" {
		t.Fatalf("expected multiline draft after Shift+Enter, got %q", got)
	}

	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if len(sent) != 1 || sent[0] != "第一行内容\n第二行内容" {
		t.Fatalf("Enter must send multiline prompt, got sent=%v", sent)
	}
	if got := store.Input.Peek(); got != "" {
		t.Fatalf("expected composer draft cleared after Enter send, got %q", got)
	}
	assertNoUntracked(t, "composer textarea keys", tt)
}

func TestMyGo10ReactivityHygiene_SettingsAndFloating(t *testing.T) {
	store := NewChatStore()
	SeedDemoTranscript(store)

	// Desktop Settings: cycle through all 5 sections + connection status + secret toggle.
	ttDesktop := ui.NewTesterWith(func() {
		RenderSettings(store, false, nil)
	}, 1080, 760, ui.TesterOptions{})
	ttDesktop.Frame()
	for _, sec := range []SettingsSection{SectionModels, SectionAgentLoop, SectionKnowledge, SectionSafety, SectionTrace} {
		store.SettingsPage.Set(sec)
		ttDesktop.Frame()
	}
	store.SettingsPage.Set(SectionModels)
	store.ConnStatus.Set("connected")
	store.ConnLatencyMs.Set(42)
	store.SetAPIKey("sk-test-1234")
	ttDesktop.Frame()
	if !ttDesktop.HasText("已连接 · 42 ms") || !ttDesktop.HasText("已配置") {
		t.Fatalf("expected reactive connection & secret badges in settings, texts=%v", ttDesktop.Texts())
	}
	assertNoUntracked(t, "desktop settings", ttDesktop)

	// Mobile Settings: list -> detail -> switch section -> back.
	ttMobile := ui.NewTesterWith(func() {
		RenderSettings(store, true, nil)
	}, 402, 874, ui.TesterOptions{})
	ttMobile.Frame()
	store.SettingsPage.Set(SectionSafety)
	store.MobileInDetail.Set(true)
	ttMobile.Frame()
	if !ttMobile.HasText("安全与实验锁") {
		t.Fatalf("expected mobile settings detail title, texts=%v", ttMobile.Texts())
	}
	assertNoUntracked(t, "mobile settings", ttMobile)

	// Floating Assistant: closed -> open -> streaming -> settings -> resize.
	openSig := ui.NewSignal(false)
	ttFloat := ui.NewTesterWith(func() {
		ui.Box().Style(s.Position(s.Relative), s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			RenderFloatingAssistant(store, FloatingOptions{
				Open:      openSig,
				DocLabel:  "exp-if.asterml",
				StaticOrb: true,
			})
		})
	}, 1100, 760, ui.TesterOptions{})
	ttFloat.Frame()
	openSig.Set(true)
	ttFloat.Frame()
	ttFloat.Resize(640, 480)
	ttFloat.Frame()
	store.Streaming.Set(true)
	ttFloat.Frame()
	store.Streaming.Set(false)
	ttFloat.Frame()
	assertNoUntracked(t, "floating assistant", ttFloat)
}
