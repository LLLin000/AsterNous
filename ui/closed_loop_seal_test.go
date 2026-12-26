package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/LLLin000/AsterCore/vizui/chatfence"
	"github.com/LLLin000/AsterUI/agent"
	"github.com/egoist/mygo/ui"

	asternous "github.com/LLLin000/AsterNous"
	"github.com/LLLin000/AsterNous/pkg/auth"
	"github.com/LLLin000/AsterNous/pkg/control"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

func TestClosedLoopUI_OpenCodeGoLoginAndModelUnlock(t *testing.T) {
	t.Setenv("OPENCODE_API_KEY", "")
	as, err := auth.OpenStore(filepath.Join(t.TempDir(), "auth.enc.json"))
	if err != nil {
		t.Fatalf("OpenStore failed: %v", err)
	}

	store := NewChatStore()
	store.SetAuthStore(as)
	if store.IsProviderAuthenticated("opencode-go") {
		t.Fatal("expected opencode-go unauthenticated before OPENCODE_API_KEY")
	}

	// Opening /login directly targeting opencode-go renders OpenCode Go dialog (not top-level list fallback).
	store.OpenOverlay(OverlayLogin, "opencode-go")
	ttLogin := ui.NewTesterWith(func() {
		RenderChat(store, ChatCallbacks{StaticOrb: true})
	}, 960, 720, ui.TesterOptions{})
	ttLogin.Frame()
	if !ttLogin.HasText("OpenCode Go") {
		t.Fatalf("expected OpenCode Go direct login dialog, texts=%v", ttLogin.Texts())
	}

	// Setting OPENCODE_API_KEY unlocks both deepseek-v4.1-flash and muse-ember-1.1.
	t.Setenv("OPENCODE_API_KEY", "oc-live-key")
	store.BumpAuthVersion()
	if !store.IsProviderAuthenticated("opencode-go") {
		t.Fatal("expected opencode-go authenticated when OPENCODE_API_KEY is set")
	}

	store.OpenOverlay(OverlayModel)
	ttModel := ui.NewTesterWith(func() {
		RenderChat(store, ChatCallbacks{StaticOrb: true})
	}, 960, 720, ui.TesterOptions{})
	ttModel.Frame()
	if !ttModel.HasText("DeepSeek V4.1 Flash 1214") || !ttModel.HasText("Muse Ember 1.1") {
		t.Fatalf("expected opencode-go models in /model overlay, texts=%v", ttModel.Texts())
	}
}

func TestClosedLoopUI_OnOpenMediaArtifact_OnInsertAsterMLChecked_And_LoadImage(t *testing.T) {
	// 1. OnOpenMediaArtifact receives exact path when clicking RenderMediaStrip chip.
	store := NewChatStore()
	store.BeginUserTurn("画图", "turn-media")
	store.ApplyEvent(control.HarnessEvent{
		Kind:     control.EventToolResult,
		TurnID:   "turn-media",
		ToolName: "eval",
		CallID:   "call-eval-1",
		Artifacts: []control.ToolArtifact{
			{Path: "/tmp/vault/figures/dose.png", RelPath: "figures/dose.png", Kind: "image", SizeByte: 1024},
		},
	})
	var openedPath string
	var citationCalled bool
	tt := ui.NewTesterWith(func() {
		RenderChat(store, ChatCallbacks{
			StaticOrb: true,
			OnOpenMediaArtifact: func(path string) {
				openedPath = path
			},
			OnOpenCitation: func(agent.CitationItem) {
				citationCalled = true
			},
		})
	}, 900, 680, ui.TesterOptions{})
	tt.Advance(250 * time.Millisecond)
	if err := tt.Click("图像 · figures/dose.png"); err != nil {
		t.Fatalf("click media chip failed: %v", err)
	}
	tt.Frame()
	if openedPath != "/tmp/vault/figures/dose.png" {
		t.Fatalf("expected OnOpenMediaArtifact(/tmp/vault/figures/dose.png), got %q", openedPath)
	}
	if citationCalled {
		t.Fatal("OnOpenCitation must not be called when OnOpenMediaArtifact handles the click")
	}

	// Fallback URI never emits vault://<png>.
	fb := mediaFallbackCitationURI(chatfence.MediaArtifact{Path: "/abs/out.png", RelPath: "figures/out.png"})
	if fb != "gallery://file/figures/out.png" {
		t.Fatalf("expected gallery://file/figures/out.png, got %q", fb)
	}
	fbAbs := mediaFallbackCitationURI(chatfence.MediaArtifact{Path: "/outside/out.png"})
	if fbAbs != "file:///outside/out.png" {
		t.Fatalf("expected file:///outside/out.png, got %q", fbAbs)
	}

	// 2. OnInsertAsterMLChecked returning false must NOT flip button to "✓ 已插入".
	storeInsert := NewChatStore()
	turnIns := storeInsert.BeginUserTurn("给一段实验设计", "turn-insert")
	turnIns.Text.Set("```asterlab\nkind: protocol_brief\ntitle: 测试方案\nobjective: 验证受控插入\n```")
	turnIns.Done.Set(true)
	checkedCalled := false
	ttIns := ui.NewTesterWith(func() {
		RenderChat(storeInsert, ChatCallbacks{
			StaticOrb: true,
			OnInsertAsterMLChecked: func(aml string) bool {
				checkedCalled = true
				return false // simulate ModeLab / sealed rejection
			},
		})
	}, 900, 680, ui.TesterOptions{})
	ttIns.Advance(400 * time.Millisecond)
	if err := ttIns.Click("插入笔记"); err != nil {
		t.Fatalf("click 插入笔记 failed: %v (texts=%v)", err, ttIns.Texts())
	}
	ttIns.Frame()
	if !checkedCalled {
		t.Fatal("expected OnInsertAsterMLChecked to be invoked")
	}
	if ttIns.HasText("✓ 已插入") {
		t.Fatalf("button must NOT flip to ✓ 已插入 when OnInsertAsterMLChecked returns false, texts=%v", ttIns.Texts())
	}

	// 3. loadLocalMarkdownImage decodes local PNG and SVG safely.
	dir := t.TempDir()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.Set(0, 0, color.RGBA{R: 120, G: 80, B: 200, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	pngPath := filepath.Join(dir, "plot.png")
	if err := os.WriteFile(pngPath, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	srcPNG, err := loadLocalMarkdownImage(dir, "plot.png")
	if err != nil || srcPNG == nil {
		t.Fatalf("expected loadLocalMarkdownImage(plot.png) to succeed, got src=%v err=%v", srcPNG, err)
	}
	svgPath := filepath.Join(dir, "chart.svg")
	if err := os.WriteFile(svgPath, []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16"><rect width="16" height="16"/></svg>`), 0o644); err != nil {
		t.Fatal(err)
	}
	srcSVG, err := loadLocalMarkdownImage(dir, "vault://chart.svg")
	if err != nil || srcSVG == nil {
		t.Fatalf("expected loadLocalMarkdownImage(vault://chart.svg) to succeed, got src=%v err=%v", srcSVG, err)
	}
}

func TestClosedLoopUI_StreamingResume_AskUserPolish_ForceBanner_And_PostCommitDiff(t *testing.T) {
	// 1. EventTurnStarted sets Streaming=true immediately.
	store := NewChatStore()
	store.Streaming.Set(false)
	store.ApplyEvent(control.HarnessEvent{
		Kind:   control.EventTurnStarted,
		TurnID: "turn-resume-1",
	})
	if !store.Streaming.Peek() {
		t.Fatal("expected EventTurnStarted to set Streaming=true")
	}

	// 2. ask_user with allow_freeform:false hides freeform TextArea and allows Esc to skip.
	askStore := NewChatStore()
	askStore.BeginUserTurn("选择孔板规格", "turn-ask")
	askStore.ApplyEvent(control.HarnessEvent{
		Kind:          control.EventApprovalRequired,
		TurnID:        "turn-ask",
		ToolName:      "ask_user",
		InterruptID:   "int-ask-strict",
		URI:           askUserPromptURI,
		ForceApproval: true,
		DiffPreview:   `{"question":"请选择孔板规格","options":["96 孔板","384 孔板"],"allow_freeform":false}`,
	})
	var approvedVal *bool
	ttAsk := ui.NewTesterWith(func() {
		RenderChat(askStore, ChatCallbacks{
			StaticOrb: true,
			OnApprove: func(_ string, approved bool) {
				v := approved
				approvedVal = &v
			},
		})
	}, 900, 680, ui.TesterOptions{})
	ttAsk.Frame()
	if !ttAsk.HasText("请从上方选项中选择（按 Esc 可跳过）") {
		t.Fatalf("expected freeform-hidden hint when allow_freeform=false, texts=%v", ttAsk.Texts())
	}
	if ttAsk.HasText("或直接输入自定义回复…") {
		t.Fatal("freeform placeholder must not appear when allow_freeform=false")
	}

	// Clicking an option echoes the answer in the chat feed.
	if err := ttAsk.Click("96 孔板"); err != nil {
		t.Fatalf("click 96 孔板 failed: %v", err)
	}
	ttAsk.Frame()
	if approvedVal == nil || !*approvedVal {
		t.Fatalf("expected option click to approve ask_user, got %v", approvedVal)
	}
	ext := askStore.TurnExtOf("turn-ask")
	echoes := ext.AskAnswers.Peek()
	if len(echoes) != 1 || echoes[0].Answer != "96 孔板" || echoes[0].Skipped {
		t.Fatalf("expected echoed answer 96 孔板, got %+v", echoes)
	}
	if !ttAsk.HasText("已回复") {
		t.Fatalf("expected echoed answer rendered in chat feed, texts=%v", ttAsk.Texts())
	}

	// 3. ForceApproval banner renders Chinese irreversible title + human target label.
	forceStore := NewChatStore()
	forceStore.BeginUserTurn("删除笼位", "turn-force")
	forceStore.ApplyEvent(control.HarnessEvent{
		Kind:          control.EventApprovalRequired,
		TurnID:        "turn-force",
		ToolName:      "act",
		InterruptID:   "int-force-viv",
		URI:           "vivarium://cage/C-104",
		ForceApproval: true,
		DiffPreview:   "将永久归档笼位 C-104",
	})
	ttForce := ui.NewTesterWith(func() {
		RenderChat(forceStore, ChatCallbacks{StaticOrb: true})
	}, 900, 680, ui.TesterOptions{})
	ttForce.Frame()
	if !ttForce.HasText("不可逆操作 · 需手动确认") {
		t.Fatalf("expected Chinese irreversible banner title, texts=%v", ttForce.Texts())
	}
	if !ttForce.HasText("动物笼位 · C-104") {
		t.Fatalf("expected human Chinese target pill 动物笼位 · C-104, texts=%v", ttForce.Texts())
	}
	if ttForce.HasText("vivarium://cage/C-104") {
		t.Fatalf("raw URI must not appear in ForceApproval pill, texts=%v", ttForce.Texts())
	}

	// 4. Collapsible post-commit diff preview on auto-committed edit receipt.
	diffStore := NewChatStore()
	diffStore.BeginUserTurn("把复孔改为 4", "turn-diff")
	diffStore.ApplyEvent(control.HarnessEvent{
		Kind:          control.EventToolResult,
		TurnID:        "turn-diff",
		ToolName:      "edit",
		CallID:        "c-diff-1",
		TxCommitted:   true,
		TxAffectedIDs: []string{"calc-1"},
		DiffPreview:   "@@ -1,1 +1,1 @@\n-replicates: 3\n+replicates: 4",
	})
	ttDiff := ui.NewTesterWith(func() {
		RenderChat(diffStore, ChatCallbacks{StaticOrb: true})
	}, 900, 680, ui.TesterOptions{})
	ttDiff.Frame()
	if !ttDiff.HasText("查看变更") {
		t.Fatalf("expected collapsible 查看变更 toggle on committed edit receipt, texts=%v", ttDiff.Texts())
	}
	if err := ttDiff.Click("查看变更"); err != nil {
		t.Fatalf("click 查看变更 failed: %v", err)
	}
	ttDiff.Frame()
	if !ttDiff.HasText("+replicates: 4") || !ttDiff.HasText("收起变更") {
		t.Fatalf("expected expanded diff line +replicates: 4 and 收起变更, texts=%v", ttDiff.Texts())
	}

	// 5. LoadEntries (used by SwitchSessionReload) restores eval MediaArtifacts from persisted tool entries.
	evalOut, _ := json.Marshal(asternous.EvalResult{
		OK:      true,
		Runtime: "python",
		Artifacts: []asternous.EvalArtifact{
			{Path: "/tmp/reloaded/volcano.png", RelPath: "figures/volcano.png", Kind: "image", SizeByte: 4096},
		},
	})
	reloadStore := NewChatStore()
	reloadStore.LoadEntries([]tx.SessionEntry{
		{ID: "e1", Kind: "user", Content: "画火山图"},
		{ID: "e2", Kind: "assistant", Content: "已生成火山图。", ToolCalls: []tx.ToolCallRecord{{ID: "tc-eval", Name: "eval"}}},
		{ID: "e3", Kind: "tool", ToolCallID: "tc-eval", ToolName: "eval", Content: string(evalOut)},
	})
	var restoredArts []chatfence.MediaArtifact
	for _, tm := range reloadStore.Turns.Peek() {
		if !tm.Mine {
			restoredArts = append(restoredArts, reloadStore.TurnExtOf(tm.ID).Artifacts.Peek()...)
		}
	}
	if len(restoredArts) != 1 || restoredArts[0].RelPath != "figures/volcano.png" {
		t.Fatalf("expected restored eval MediaArtifact figures/volcano.png on SwitchSessionReload, got %+v", restoredArts)
	}
}

func TestClosedLoopUI_LiveControllerSetsStreamingOnApprovalResume(t *testing.T) {
	srv := openAIMock(t, false, nil)
	defer srv.Close()

	var postMu sync.Mutex
	var sawStreaming bool
	store := NewChatStore()
	store.SetAPIKey("test-key")
	ctrl := NewLiveController(store, ControllerConfig{
		VaultRoot: t.TempDir(),
		SessionID: "test-resume-streaming",
		PostFn: func(fn func()) {
			postMu.Lock()
			defer postMu.Unlock()
			fn()
			if store.Streaming.Peek() {
				sawStreaming = true
			}
		},
	})
	defer ctrl.Close()

	st := DefaultSettings()
	st.BaseURL = srv.URL + "/v1"
	st.ModelID = "mock-model"
	if err := ctrl.ApplySettings(context.Background(), st); err != nil {
		t.Fatalf("ApplySettings failed: %v", err)
	}

	store.BeginUserTurn("继续", "turn-ctrl")
	store.ApplyEvent(control.HarnessEvent{
		Kind:        control.EventApprovalRequired,
		TurnID:      "turn-ctrl",
		ToolName:    "ask_user",
		InterruptID: "int-ctrl-1",
		URI:         askUserPromptURI,
		DiffPreview: `{"question":"选择温度","options":["4°C","37°C"]}`,
	})
	if store.Streaming.Peek() {
		t.Fatal("expected Streaming=false while waiting for ask_user")
	}

	postMu.Lock()
	sawStreaming = false
	postMu.Unlock()
	ctrl.RespondApprovalWithAnswer("int-ctrl-1", true, "37°C")
	ctrl.Wait()

	postMu.Lock()
	gotStreaming := sawStreaming
	postMu.Unlock()
	if !gotStreaming {
		t.Fatal("expected Streaming=true immediately on RespondApprovalWithAnswer resume")
	}
	if store.Streaming.Peek() {
		t.Fatal("expected Streaming=false once resumed turn completes")
	}
	if len(store.TurnExtOf("turn-ctrl").AskAnswers.Peek()) != 1 {
		t.Fatalf("expected echoed ask_user answer recorded on resume, got %+v", store.TurnExtOf("turn-ctrl").AskAnswers.Peek())
	}

	// Verify ApproveForSession also sets Streaming=true immediately on resume.
	store.ApplyEvent(control.HarnessEvent{
		Kind:        control.EventApprovalRequired,
		TurnID:      "turn-ctrl",
		ToolName:    "edit",
		InterruptID: "int-ctrl-2",
		URI:         "asterml://current",
		DiffPreview: "+line",
	})
	postMu.Lock()
	sawStreaming = false
	postMu.Unlock()
	ctrl.ApproveForSession("int-ctrl-2")
	ctrl.Wait()

	postMu.Lock()
	gotSessionStreaming := sawStreaming
	postMu.Unlock()
	if !gotSessionStreaming {
		t.Fatal("expected Streaming=true immediately on ApproveForSession resume")
	}
}

func TestClosedLoopUI_AskUserEscapeSkipsPendingPrompt(t *testing.T) {
	store := NewChatStore()
	turn := store.BeginUserTurn("请确认孵育时间", "turn-esc")
	store.ApplyEvent(control.HarnessEvent{
		Kind:          control.EventApprovalRequired,
		TurnID:        "turn-esc",
		ToolName:      "ask_user",
		InterruptID:   "int-esc-1",
		URI:           askUserPromptURI,
		ForceApproval: true,
		DiffPreview:   `{"question":"选择孵育时间","options":["30 min","60 min"],"allow_freeform":true}`,
	})

	var gotID string
	var gotApproved *bool
	tt := ui.NewTesterWith(func() {
		RenderChat(store, ChatCallbacks{
			StaticOrb: true,
			OnApprove: func(id string, approved bool) {
				gotID = id
				v := approved
				gotApproved = &v
			},
		})
	}, 900, 680, ui.TesterOptions{})
	tt.Frame()
	if err := tt.Focus("实验指令输入"); err != nil {
		t.Fatalf("focus composer failed: %v", err)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if gotID != "int-esc-1" || gotApproved == nil || *gotApproved {
		t.Fatalf("expected KeyEscape to skip ask_user (approved=false), got id=%q approved=%v", gotID, gotApproved)
	}
	if turn.Approval.Peek() != nil {
		t.Fatal("expected pending ask_user approval cleared after KeyEscape")
	}
	echoes := store.TurnExtOf("turn-esc").AskAnswers.Peek()
	if len(echoes) != 1 || !echoes[0].Skipped {
		t.Fatalf("expected skipped echo recorded after KeyEscape, got %+v", echoes)
	}
	if !tt.HasText("已跳过提问") {
		t.Fatalf("expected 已跳过提问 rendered in chat feed, texts=%v", tt.Texts())
	}
}
