package ui

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LLLin000/AsterUI/agent"
	"github.com/egoist/mygo/ui"

	asternous "github.com/LLLin000/AsterNous"
	"github.com/LLLin000/AsterNous/pkg/auth"
	"github.com/LLLin000/AsterNous/pkg/control"
	"github.com/LLLin000/AsterNous/pkg/model"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

func TestTernOMP_1_DynamicLoginAndLogoutOverlays(t *testing.T) {
	store := NewChatStore()
	as, err := auth.OpenStore(filepath.Join(t.TempDir(), "auth.enc.json"))
	if err != nil {
		t.Fatal(err)
	}
	store.SetAuthStore(as)
	store.SelectedModel.Set("")

	// Verify /login renders dynamically straight from auth.LoginGroups() without hardcoding.
	store.OpenOverlay(OverlayLogin)
	tt := ui.NewTesterWith(func() {
		RenderChat(store, ChatCallbacks{StaticOrb: true})
	}, 1080, 760, ui.TesterOptions{})
	tt.Frame()

	for _, g := range auth.LoginGroups() {
		if !tt.HasText(g.Title) {
			t.Fatalf("expected dynamic login group %q rendered in /login overlay", g.Title)
		}
	}

	// Open a specific API key provider dialog directly.
	store.OpenOverlay(OverlayLogin, "deepseek")
	tt.Frame()
	if !tt.HasText("DeepSeek") || !tt.HasText("连接") || !tt.HasText("获取密钥") {
		t.Fatalf("expected DeepSeek API key dialog with 获取密钥 link, texts=%v", tt.Texts())
	}

	// Save encrypted credential & verify safe post-login default model adoption.
	if err := as.SaveAPIKey("deepseek", "sk-ds-encrypted-test", "DeepSeek"); err != nil {
		t.Fatal(err)
	}
	store.BumpAuthVersion()
	adopted := store.AdoptProviderDefaultModel("deepseek", false)
	if adopted == "" {
		t.Fatal("expected post-login default model adoption when no model was active")
	}

	// Now saving a second provider must NOT overwrite the already-authenticated active model.
	if err := as.SaveAPIKey("openai", "sk-oa-encrypted-test", "OpenAI"); err != nil {
		t.Fatal(err)
	}
	kept := store.AdoptProviderDefaultModel("openai", false)
	if kept != adopted {
		t.Fatalf("expected active authenticated model %q preserved, got %q", adopted, kept)
	}

	// /logout lists configured providers only.
	store.OpenOverlay(OverlayLogout)
	tt.Frame()
	if !tt.HasText("DeepSeek") || !tt.HasText("OpenAI API Key") {
		t.Fatalf("expected configured providers listed in /logout, texts=%v", tt.Texts())
	}

	// Mobile viewport renders grabber sheet cleanly without untracked reads.
	store.MobilePreview.Set(true)
	store.OpenOverlay(OverlayLogin)
	tt.Resize(402, 874)
	tt.Frame()
	assertNoUntracked(t, "dynamic login/logout overlays", tt)
}

func TestTernOMP_2_ModelOverlayRolesLockAndOverContext(t *testing.T) {
	store := NewChatStore()
	as, err := auth.OpenStore(filepath.Join(t.TempDir(), "auth.enc.json"))
	if err != nil {
		t.Fatal(err)
	}
	store.SetAuthStore(as)

	// Force high session token load so a 128k model triggers over-context warning.
	store.SelectedModel.Set("gpt-4o")
	store.RecordTurnUsage(200000, 0, 10000)

	store.OpenOverlay(OverlayModel)
	tt := ui.NewTesterWith(func() {
		RenderChat(store, ChatCallbacks{StaticOrb: true})
	}, 1080, 760, ui.TesterOptions{})
	tt.Frame()

	for _, role := range []string{"@default", "@fast", "@deep", "@research"} {
		if !tt.HasText(role) {
			t.Fatalf("expected role chip %q in /model overlay", role)
		}
	}
	if !tt.HasText("需压缩") {
		t.Fatalf("expected over-context badge when estimated tokens exceed model window, texts=%v", tt.Texts())
	}
	// Clicking an unauthenticated provider's model jumps straight into /login <provider>.
	lockedModel := model.CatalogEntry{}
	for _, e := range model.NewDefaultRegistry().ListModels() {
		if !e.IsLocal && !store.IsProviderAuthenticated(e.ProviderID) {
			lockedModel = e
			break
		}
	}
	if lockedModel.ID != "" {
		if err := tt.Click(lockedModel.Label); err == nil {
			tt.Frame()
			if store.Overlay.Peek() != OverlayLogin {
				t.Fatalf("expected clicking locked model %q to open OverlayLogin, got %q", lockedModel.ID, store.Overlay.Peek())
			}
			if !strings.EqualFold(store.LoginTargetID.Peek(), lockedModel.ProviderID) {
				t.Fatalf("expected LoginTargetID=%q, got %q", lockedModel.ProviderID, store.LoginTargetID.Peek())
			}
		}
	}
	assertNoUntracked(t, "model overlay", tt)
}

func TestTernOMP_3_Slash12ComposerQueuePasteContextAndErrorBanner(t *testing.T) {
	cmds := CuratedSlashCommands()
	if len(cmds) != 12 {
		t.Fatalf("expected exactly 12 curated slash commands, got %d", len(cmds))
	}
	wantNames := []string{"/login", "/logout", "/model", "/effort", "/handoff", "/compact", "/new", "/clear", "/usage", "/mcp", "/skills", "/settings"}
	for i, w := range wantNames {
		if cmds[i].Name != w {
			t.Fatalf("slash command[%d]: want %q, got %q", i, w, cmds[i].Name)
		}
	}

	store := NewChatStore()
	// Real window check: Gemini 2.5 Pro must NOT use hardcoded 128k denominator.
	store.SelectModel("gemini-2.5-pro")
	if cw := store.ContextWindow(); cw < 1000000 {
		t.Fatalf("expected real 1M context window for gemini-2.5-pro, got %d", cw)
	}
	store.RecordTurnUsage(250000, 50000, 0)
	if frac := store.ContextFraction(); frac > 0.30 || frac < 0.20 {
		t.Fatalf("expected real fraction ~0.25 on 1M window (not 1.0 on 128k!), got %.3f", frac)
	}

	// Paste-to-chip collapse (>12 lines or >1200 chars).
	longPaste := strings.Repeat("line\n", 14)
	if collapsed, _ := store.PasteMaybeCollapse(longPaste); !collapsed {
		t.Fatal("expected >12-line paste to collapse into removable chip")
	}
	if chips := store.AttachmentChips.Peek(); len(chips) != 1 || !strings.Contains(chips[0].Name, "长文本片段") {
		t.Fatalf("unexpected paste chip: %+v", chips)
	}

	// Dual queue pills + non-focus-stealing error banner (>80 chars splits Headline/Details).
	store.BeginUserTurn("重试测试指令", "t-err")
	store.PushSteering("立刻补充阴性对照")
	store.PushFollowUp("完成后生成配液表")
	store.SetLastError("HTTP_500", strings.Repeat("服务器内部错误详情", 12))
	if !ExecuteSlashCommand(store, ChatCallbacks{}, "/effort high") || store.Effort.Peek() != agent.EffortHigh {
		t.Fatal("expected /effort high to switch Effort signal")
	}

	// Unauthenticated model chip displays "未登录 · /login".
	tt := ui.NewTesterWith(func() {
		RenderChat(store, ChatCallbacks{StaticOrb: true})
	}, 960, 720, ui.TesterOptions{})
	tt.Frame()
	for _, want := range []string{"立即插话", "回合后执行", "详情", "重试", "切换模型", "未登录 · /login"} {
		if !tt.HasText(want) {
			t.Fatalf("expected %q visible in composer stack, texts=%v", want, tt.Texts())
		}
	}
	assertNoUntracked(t, "composer stack", tt)
}

func TestTernOMP_4_AllDroppedEventsAndCallIDMatching(t *testing.T) {
	store := NewChatStore()
	asst := store.BeginUserTurn("运行并行读取与子代理", "turn-w2")

	// Two parallel "read" calls distinguished strictly by ToolCallID / CallID.
	store.ApplyEvent(control.HarnessEvent{Kind: control.EventToolStarted, TurnID: "turn-w2", ToolName: "read", ToolCallID: "c1"})
	store.ApplyEvent(control.HarnessEvent{Kind: control.EventToolStarted, TurnID: "turn-w2", ToolName: "read", CallID: "c2"})
	store.ApplyEvent(control.HarnessEvent{
		Kind: control.EventToolResult, TurnID: "turn-w2", ToolName: "read", CallID: "c1",
		DurationMs: 42, ToolOutput: "out-1", Spilled: true,
	})
	store.ApplyEvent(control.HarnessEvent{
		Kind: control.EventToolResult, TurnID: "turn-w2", ToolName: "read", ToolCallID: "c2",
		DurationMs: 88, ToolOutput: "out-2", TxCommitted: true, TxAffectedIDs: []string{"b1", "b2"},
	})

	acts := asst.Activities.Peek()
	if len(acts) != 2 || acts[0].Output != "out-1" || acts[1].Output != "out-2" {
		t.Fatalf("expected exact CallID matching without collision, got %+v", acts)
	}
	ext := store.TurnExtOf("turn-w2")
	if !ext.ToolMeta["c1"].Spilled || !ext.ToolMeta["c2"].TxCommitted || len(ext.ToolMeta["c2"].TxAffectedIDs) != 2 {
		t.Fatalf("expected Spilled/TxCommitted/TxAffectedIDs preserved in ToolMeta: %+v", ext.ToolMeta)
	}

	// SubagentProgress (cap 4 test with 5 subagents).
	for i := 1; i <= 5; i++ {
		store.ApplyEvent(control.HarnessEvent{
			Kind:         control.EventSubagentProgress,
			ParentTurnID: "turn-w2",
			AgentID:      "agent-" + itoa(i),
			Text:         "检索中…",
		})
	}
	if len(ext.Subagents.Peek()) != 5 {
		t.Fatalf("expected 5 subagent statuses recorded, got %d", len(ext.Subagents.Peek()))
	}

	// ContextCompacted.
	store.ApplyEvent(control.HarnessEvent{
		Kind:                control.EventContextCompacted,
		TurnID:              "turn-w2",
		CompactedCount:      8,
		PreservedInvariants: []string{"100 µL/孔", "含 20% 余量"},
		Text:                "已保留关键参数",
	})
	if len(store.Compactions.Peek()) != 1 || len(ext.Compactions.Peek()) != 1 {
		t.Fatal("expected EventContextCompacted projected to store and turn divider")
	}

	// TurnCancelled & EventError.
	store.ApplyEvent(control.HarnessEvent{Kind: control.EventTurnCancelled, TurnID: "turn-w2"})
	if !ext.Cancelled.Peek() || asst.Status.Peek() != agent.StatusCancelled {
		t.Fatal("expected EventTurnCancelled handled")
	}
	store.ApplyEvent(control.HarnessEvent{Kind: control.EventError, TurnID: "turn-w2", Error: "网络断开"})
	if asst.Error.Peek() != "网络断开" || store.LastError.Peek() == nil {
		t.Fatal("expected EventError projected to turn and LastError banner")
	}

	// Verify ModeLab badge, cap-4 subagents (+ 1 个子任务…), compaction divider, and 500ms arming.
	store.ModeLab.Set(true)
	asst.Approval.Set(&agent.ApprovalSpec{
		InterruptID: "int-arm",
		URI:         "exp.asterml",
		DiffPreview: "-a\n+b\n",
	})
	store.SetApprovalArmedAt("int-arm", time.Now())
	if store.IsApprovalArmed("int-arm", time.Now()) {
		t.Fatal("approval must NOT be armed immediately at mount (500ms guard)")
	}
	if !store.IsApprovalArmed("int-arm", time.Now().Add(600*time.Millisecond)) {
		t.Fatal("approval MUST be armed after 500ms delay")
	}

	tt := ui.NewTesterWith(func() {
		RenderChat(store, ChatCallbacks{StaticOrb: true})
	}, 960, 760, ui.TesterOptions{})
	tt.Advance(800 * time.Millisecond)
	for _, want := range []string{"只读保护 · 实验进行中", "+ 1 个子任务…", "已精简 8 条早期消息", "批准一次", "本会话允许", "拒绝并纠偏"} {
		if !tt.HasText(want) {
			t.Fatalf("expected %q visible in calm transcript, texts=%v", want, tt.Texts())
		}
	}
	assertNoUntracked(t, "calm transcript w2", tt)
}

func TestTernOMP_5_SessionReloadSkillsMCPOverlays(t *testing.T) {
	vault := t.TempDir()
	// Persist a real JSONL session via asternous.OpenSession / LoadHistoryMessages test path using LoadEntries.
	store := NewChatStore()
	store.LoadEntries([]tx.SessionEntry{
		{ID: "e1", Kind: "user", Content: "历史用户问题"},
		{ID: "e2", Kind: "assistant", Content: "历史助手回复"},
		{ID: "e3", Kind: "compaction", Content: "压缩摘要内容", Invariants: []string{"4 复孔"}},
		{ID: "e4", Kind: "branch", Label: "备选方案 B"},
	})
	if len(store.Turns.Peek()) != 2 {
		t.Fatalf("expected 2 reloaded turns, got %d", len(store.Turns.Peek()))
	}
	if store.ActiveBranch.Peek() != "备选方案 B" || len(store.Compactions.Peek()) != 1 {
		t.Fatalf("expected branch and compaction divider hydrated from JSONL entries")
	}
	_ = vault

	// /skills & /mcp overlays render cleanly.
	tt := ui.NewTesterWith(func() {
		RenderChat(store, ChatCallbacks{StaticOrb: true})
	}, 960, 720, ui.TesterOptions{})
	store.OpenOverlay(OverlaySkills)
	tt.Frame()
	if !tt.HasText("实验 SOP（/skills）") {
		t.Fatalf("expected /skills overlay title, texts=%v", tt.Texts())
	}
	store.OpenOverlay(OverlayMCP)
	tt.Frame()
	if !tt.HasText("MCP 工具服务（/mcp）") {
		t.Fatalf("expected /mcp overlay title, texts=%v", tt.Texts())
	}
	store.OpenOverlay(OverlaySessions)
	tt.Frame()
	if !tt.HasText("交接新会话 /handoff") {
		t.Fatalf("expected session picker /handoff button, texts=%v", tt.Texts())
	}
	assertNoUntracked(t, "sessions/skills/mcp overlays", tt)
}

func TestTernOMP_6_UltraThinSettingsNoDuplicatesAndDefaultAutoEdit(t *testing.T) {
	store := NewChatStore()
	def := DefaultSettings()
	if def.ApprovalMode != asternous.ApprovalAutoEdit {
		t.Fatalf("expected default ApprovalMode=auto-edit, got %q", def.ApprovalMode)
	}

	tt := ui.NewTesterWith(func() {
		RenderSettings(store, false, nil)
	}, 1080, 760, ui.TesterOptions{})
	tt.Frame()

	// Duplicated provider/key/model/test-connection forms must NOT exist in Settings.
	for _, banned := range []string{"测试连接", "接口地址", "备用模型", "单轮最大工具步数", "历史压缩阈值（消息数）"} {
		if tt.HasText(banned) {
			t.Fatalf("duplicated/internal form %q must be removed from ultra-thin SettingsView", banned)
		}
	}
	if !tt.HasText("管理登录 /login") {
		t.Fatalf("expected single login management button in SettingsView, texts=%v", tt.Texts())
	}

	// Switch to 安全与确认 and verify 3-tier ApprovalMode.
	store.SettingsPage.Set(SectionSafety)
	tt.Frame()
	for _, want := range []string{"默认直接执行（推荐）", "按类记住一次", "每次操作前确认"} {
		if !tt.HasText(want) {
			t.Fatalf("expected approval tier %q in 安全与确认, texts=%v", want, tt.Texts())
		}
	}
	for _, banned := range []string{"(auto-edit)", "(session-smart)", "(ask-every-time)", "500ms 延迟保护"} {
		if tt.HasText(banned) {
			t.Fatalf("raw engineering enum/jargon %q must not appear in 安全与确认, texts=%v", banned, tt.Texts())
		}
	}

	// Expand 高级 shows optional Exa key.
	store.SettingsPage.Set(SectionModels)
	store.AdvancedSettingsOpen.Set(true)
	tt.Frame()
	if !tt.HasText("Exa 搜索密钥（可选）") {
		t.Fatalf("expected Exa key under collapsed 高级 disclosure, texts=%v", tt.Texts())
	}
	assertNoUntracked(t, "ultra-thin settings", tt)

	_ = context.Background()
}
