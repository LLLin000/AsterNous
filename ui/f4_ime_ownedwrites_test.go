package ui

import (
	"context"
	"testing"
	"time"

	"github.com/LLLin000/AsterUI/agent"
	"github.com/LLLin000/AsterUI/components"
	"github.com/LLLin000/AsterUI/tokens"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/LLLin000/AsterNous/pkg/runtime"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

// TestComposerIMEComposingLeakedEnterAndEscapePreserveAtMention verifies Suite 1 P1-2:
// during IME composition after typing "分析@", leaked raw Enter/Escape/Backspace/Arrow/Tab
// keydowns must be consumed without inserting '\n', sending the prompt, deleting '@',
// or dismissing the '@' mention popover, and committing "生物膜" yields exact "分析@生物膜".
func TestComposerIMEComposingLeakedEnterAndEscapePreserveAtMention(t *testing.T) {
	store := NewChatStore()
	store.Hooks.OnQueryReferences = func(scope, query string) []ReferenceCandidate {
		return []ReferenceCandidate{
			{Label: "生物膜实验.md", URI: "vault://notes/biofilm.md", Kind: "note"},
			{Label: "对照组数据.csv", URI: "vault://data/control.csv", Kind: "data"},
		}
	}

	sentCount := 0
	cb := ChatCallbacks{
		OnSend: func(string) {
			sentCount++
		},
	}

	tt := ui.NewTester(func() {
		tokens.Apply(ui.Current())
		RenderChat(store, cb)
	}, 640, 560)
	tt.Frame()

	if err := tt.Focus("实验指令输入"); err != nil {
		t.Fatalf("focus composer: %v", err)
	}
	tt.Type("分析@")
	tt.Frame()

	if got := store.Input.Peek(); got != "分析@" {
		t.Fatalf("input after typing 分析@ = %q, want %q", got, "分析@")
	}
	if !store.SlashOpen.Peek() || store.SlashMode.Peek() != "@" {
		t.Fatalf("expected @ mention popover open after typing 分析@, open=%v mode=%q",
			store.SlashOpen.Peek(), store.SlashMode.Peek())
	}

	// Simulate IME composition + leaked raw Windows/Linux keydowns mid-composition.
	tt.Compose("shengwumo", 9)
	tt.KeyPress(0, ui.KeyEnter)
	tt.KeyRelease(0, ui.KeyEnter)
	if sentCount != 0 {
		t.Fatalf("leaked Enter during IME composition sent %d messages, want 0", sentCount)
	}
	if got := store.Input.Peek(); got != "分析@" {
		t.Fatalf("leaked Enter during IME composition mutated input to %q, want %q", got, "分析@")
	}
	if !store.SlashOpen.Peek() {
		t.Fatal("leaked Enter during IME composition dismissed @ mention popover")
	}

	tt.KeyPress(0, ui.KeyEscape)
	tt.KeyRelease(0, ui.KeyEscape)
	if !store.SlashOpen.Peek() {
		t.Fatal("leaked Escape during IME composition dismissed @ mention popover")
	}
	if got := store.Input.Peek(); got != "分析@" {
		t.Fatalf("leaked Escape during IME composition mutated input to %q, want %q", got, "分析@")
	}

	for _, leaked := range []ui.Key{ui.KeyBackspace, ui.KeyUp, ui.KeyDown, ui.KeyTab} {
		tt.KeyPress(0, leaked)
		tt.KeyRelease(0, leaked)
	}
	if got := store.Input.Peek(); got != "分析@" {
		t.Fatalf("leaked navigation/backspace keys during IME composition mutated input to %q, want %q", got, "分析@")
	}
	if !store.SlashOpen.Peek() {
		t.Fatal("leaked navigation keys during IME composition dismissed @ mention popover")
	}

	// Commit IME composition text.
	tt.Type("生物膜")
	tt.Frame()
	if got := store.Input.Peek(); got != "分析@生物膜" {
		t.Fatalf("input after IME commit = %q, want %q", got, "分析@生物膜")
	}
	if !store.SlashOpen.Peek() || store.SlashQuery.Peek() != "@生物膜" {
		t.Fatalf("expected @ mention popover active for @生物膜, open=%v query=%q",
			store.SlashOpen.Peek(), store.SlashQuery.Peek())
	}

	// After IME commits, Escape normally dismisses the @ mention popover.
	tt.KeyPress(0, ui.KeyEscape)
	tt.KeyRelease(0, ui.KeyEscape)
	if store.SlashOpen.Peek() {
		t.Fatal("Escape after IME commit should dismiss @ mention popover")
	}

	if writes := tt.OwnedWrites(); len(writes) > 0 {
		t.Fatalf("unexpected OwnedWrites during IME flow: %v", writes)
	}
}

// TestSessionManagerLazyInitInComponentBodyZeroOwnedWrites verifies Suite 1 P1-7 /
// Suite 2 P1-9 / Suite 4 REACT-01: lazily constructing NewSessionManager inside a
// MyGo component render body (mirroring AsterLab's renderFloatingAsterNous) with
// persisted settings, JSONL history (multi-subturn tools, usage telemetry, diff,
// narration, compaction, branch, session_meta), and subsequent tab creation /
// selection / settings sync must produce ZERO OwnedWrites().
func TestSessionManagerLazyInitInComponentBodyZeroOwnedWrites(t *testing.T) {
	vault := t.TempDir()

	// Seed persisted settings file on disk.
	prefs := DefaultSettings()
	prefs.ModelID = "claude-sonnet-4-5"
	prefs.ModeLabShield = true
	prefs.Effort = agent.EffortHigh
	if err := SaveSettingsFile(vault, prefs); err != nil {
		t.Fatalf("SaveSettingsFile: %v", err)
	}

	// Seed rich persisted JSONL history + session_meta for "default".
	tree, err := tx.OpenSessionTree(vault, "default")
	if err != nil {
		t.Fatalf("OpenSessionTree: %v", err)
	}
	if _, err := tree.Append(tx.SessionEntry{
		Kind:        "user",
		Role:        "user",
		Content:     "请分析生物膜实验的 OD600 数据",
		DisplayText: "请分析生物膜实验的 OD600 数据",
	}); err != nil {
		t.Fatalf("append user: %v", err)
	}
	if _, err := tree.Append(tx.SessionEntry{
		Kind:      "assistant",
		Role:      "assistant",
		Content:   "先读取数据文件检查分组结构。",
		Reasoning: "核对样本组与空白孔",
		ToolCalls: []tx.ToolCallRecord{{
			ID:        "tc-1",
			Name:      "read_workspace",
			Arguments: `{"path":"data/od600.csv"}`,
		}},
		Usage: &tx.TurnUsageRecord{
			ModelID:          "claude-sonnet-4-5",
			InputTokens:      1200,
			OutputTokens:     240,
			CacheReadTokens:  400,
			CacheWriteTokens: 120,
			ContextTokens:    1440,
			CostUSD:          0.012,
			FirstTokenMs:     180,
			DurationMs:       920,
		},
	}); err != nil {
		t.Fatalf("append assistant tool subturn: %v", err)
	}
	if _, err := tree.Append(tx.SessionEntry{
		Kind:        "tool",
		Role:        "tool",
		ToolCallID:  "tc-1",
		ToolName:    "read_workspace",
		Content:     "group,od600\nctrl,0.12\ntreat,0.84",
		DiffPreview: "+ added summary row",
	}); err != nil {
		t.Fatalf("append tool result: %v", err)
	}
	if _, err := tree.Append(tx.SessionEntry{
		Kind:    "assistant",
		Role:    "assistant",
		Content: "处理组 OD600 显著高于对照组（0.84 vs 0.12）。",
		Usage: &tx.TurnUsageRecord{
			ModelID:       "claude-sonnet-4-5",
			InputTokens:   1500,
			OutputTokens:  180,
			ContextTokens: 1680,
			CostUSD:       0.015,
			DurationMs:    640,
		},
	}); err != nil {
		t.Fatalf("append assistant final: %v", err)
	}
	if _, err := tree.Append(tx.SessionEntry{
		Kind:    "compaction",
		Label:   "上下文压缩",
		Content: "已完成 OD600 初步对比。",
	}); err != nil {
		t.Fatalf("append compaction: %v", err)
	}
	if _, err := tree.Append(tx.SessionEntry{
		Kind:  "branch",
		Label: "主线分析",
	}); err != nil {
		t.Fatalf("append branch: %v", err)
	}
	if err := runtime.RenameSession(vault, "default", "生物膜分析会话", "user"); err != nil {
		t.Fatalf("RenameSession: %v", err)
	}

	var mgr *SessionManager
	var secondID string

	tt := ui.NewTester(func() {
		c := ui.Current()
		tokens.Apply(c)
		tok := tokens.LightTokens()

		// Mirrors AsterLab's lazy construction of SessionManager inside a component render pass.
		if mgr == nil {
			mgr = NewSessionManager(ControllerConfig{
				VaultRoot: vault,
				SessionID: "default",
				PostFn:    c.Post,
				ActivePageContext: runtime.ActivePageContext{
					PageKind:  "editor",
					PageTitle: "生物膜实验记录",
					DocPath:   "notes/biofilm.md",
				},
			})
		}

		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Row().Style(s.Gap(8), s.Padding(4)).Children(func() {
				components.Button("新建会话", components.ButtonSecondary).OnClick(func() {
					ms := mgr.NewSessionTab("二号对话")
					if ms != nil {
						secondID = ms.ID
					}
				})
				components.Button("切回默认", components.ButtonSecondary).OnClick(func() {
					mgr.OpenOrActivateSession("default")
				})
				components.Button("同步设置", components.ButtonSecondary).OnClick(func() {
					next := prefs
					next.ModelID = "gpt-5"
					mgr.ApplySettingsAll(context.Background(), next)
					mgr.SetActivePageContext(runtime.ActivePageContext{
						PageKind:  "run",
						PageTitle: "生物膜执行台",
						DocPath:   "notes/biofilm.md",
					})
				})
			})
			RenderSessionTabBar(tok, mgr, ChatCallbacks{})
			RenderChat(mgr.ActiveStore(), ChatCallbacks{})
		})
	}, 720, 640)
	tt.Frame()

	// 1. ZERO OwnedWrites on initial lazy construction + full JSONL hydration inside render!
	if writes := tt.OwnedWrites(); len(writes) > 0 {
		t.Fatalf("expected 0 OwnedWrites after lazy NewSessionManager in component body, got %d: %v", len(writes), writes)
	}
	if mgr == nil || mgr.ActiveStore() == nil {
		t.Fatal("SessionManager or ActiveStore is nil")
	}
	st := mgr.ActiveStore()
	if got := st.ActiveSessionTitle.Peek(); got != "生物膜分析会话" {
		t.Fatalf("ActiveSessionTitle = %q, want %q", got, "生物膜分析会话")
	}
	if got := st.SelectedModel.Peek(); got != "claude-sonnet-4-5" {
		t.Fatalf("SelectedModel = %q, want %q", got, "claude-sonnet-4-5")
	}
	if !st.ModeLab.Peek() || st.Effort.Peek() != agent.EffortHigh {
		t.Fatalf("settings not hydrated: ModeLab=%v Effort=%v", st.ModeLab.Peek(), st.Effort.Peek())
	}
	if n := len(st.Turns.Peek()); n < 2 {
		t.Fatalf("expected hydrated persisted turns >= 2, got %d", n)
	}
	if got := st.ActivePageContext.Peek().PageTitle; got != "生物膜实验记录" {
		t.Fatalf("ActivePageContext.PageTitle = %q, want %q", got, "生物膜实验记录")
	}
	if tabs := mgr.OpenTabIDs.Peek(); len(tabs) != 1 || tabs[0] != "default" {
		t.Fatalf("OpenTabIDs = %v, want [default]", tabs)
	}

	// 2. Session creation, selection, and settings/context sync must also emit ZERO OwnedWrites.
	for _, btn := range []string{"新建会话", "切回默认", "同步设置"} {
		if err := tt.Click(btn); err != nil {
			t.Fatalf("click %s: %v", btn, err)
		}
		tt.Advance(100 * time.Millisecond)
	}
	if secondID == "" {
		t.Fatal("expected second session ID created")
	}
	if got := mgr.ActiveID.Peek(); got != "default" {
		t.Fatalf("ActiveID = %q, want %q", got, "default")
	}
	if got := st.ActivePageContext.Peek().PageTitle; got != "生物膜执行台" {
		t.Fatalf("updated ActivePageContext.PageTitle = %q, want %q", got, "生物膜执行台")
	}
	if writes := tt.OwnedWrites(); len(writes) > 0 {
		t.Fatalf("expected 0 OwnedWrites after session create/switch/settings sync, got %d: %v", len(writes), writes)
	}

	// 3. Also verify AsterLab's exact AttachExistingSession + nil-PostFn path inside render emits 0 OwnedWrites.
	var mgr2 *SessionManager
	tt2 := ui.NewTester(func() {
		tokens.Apply(ui.Current())
		if mgr2 == nil {
			existingStore := NewChatStore()
			existingCtrl := NewLiveController(existingStore, ControllerConfig{
				VaultRoot: vault,
				SessionID: "default",
				ActivePageContext: runtime.ActivePageContext{
					PageKind:  "editor",
					PageTitle: "预载笔记",
					DocPath:   "notes/preload.md",
				},
			})
			mgr2 = NewSessionManager(ControllerConfig{
				VaultRoot: vault,
				SessionID: "default",
				ActivePageContext: runtime.ActivePageContext{
					PageKind:  "editor",
					PageTitle: "预载笔记",
					DocPath:   "notes/preload.md",
				},
			})
			old := mgr2.GetSession("default")
			mgr2.AttachExistingSession("default", existingStore, existingCtrl)
			if old != nil && old.Controller != nil && old.Controller != existingCtrl {
				_ = old.Controller.Close()
			}
		}
		RenderSessionTabBar(tokens.LightTokens(), mgr2, ChatCallbacks{})
		RenderChat(mgr2.ActiveStore(), ChatCallbacks{})
	}, 720, 640)
	tt2.Frame()
	tt2.Advance(50 * time.Millisecond)
	if writes := tt2.OwnedWrites(); len(writes) > 0 {
		t.Fatalf("expected 0 OwnedWrites in AttachExistingSession + nil-PostFn lazy render path, got %d: %v", len(writes), writes)
	}
	if mgr2 != nil {
		_ = mgr2.CloseAll()
	}
	if mgr != nil {
		_ = mgr.CloseAll()
	}
}
