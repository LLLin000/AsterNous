package ui

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/LLLin000/AsterUI/components"
	"github.com/egoist/mygo/ui"

	asternous "github.com/LLLin000/AsterNous"
	"github.com/LLLin000/AsterNous/pkg/control"
	"github.com/LLLin000/AsterNous/pkg/runtime"
)

func TestUXPolish_CJKAtTriggerAndEmailRejection(t *testing.T) {
	store := NewChatStore()

	cases := []struct {
		name      string
		input     string
		wantOpen  bool
		wantMode  string
		wantQuery string
	}{
		{name: "cjk_direct", input: "分析@PBS", wantOpen: true, wantMode: "@", wantQuery: "@PBS"},
		{name: "cjk_comma", input: "参考，@swm", wantOpen: true, wantMode: "@", wantQuery: "@swm"},
		{name: "cjk_colon", input: "对比：@od450", wantOpen: true, wantMode: "@", wantQuery: "@od450"},
		{name: "cjk_paren", input: "查看（@cage:01", wantOpen: true, wantMode: "@", wantQuery: "@cage:01"},
		{name: "start_of_line", input: "@file:cck8", wantOpen: true, wantMode: "@", wantQuery: "@file:cck8"},
		{name: "ascii_email_rejected", input: "send to alice@example.com", wantOpen: false},
		{name: "ascii_identifier_rejected", input: "user123@pbs", wantOpen: false},
		{name: "slash_cmd", input: "/set", wantOpen: true, wantMode: "/", wantQuery: "/set"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store.SlashOpen.Set(false)
			store.SlashMode.Set("")
			store.SlashQuery.Set("")
			syncSlashAutocomplete(store, tc.input)
			if got := store.SlashOpen.Peek(); got != tc.wantOpen {
				t.Fatalf("input=%q: SlashOpen=%v, want %v", tc.input, got, tc.wantOpen)
			}
			if tc.wantOpen {
				if store.SlashMode.Peek() != tc.wantMode || store.SlashQuery.Peek() != tc.wantQuery {
					t.Fatalf("input=%q: got mode=%q query=%q, want mode=%q query=%q",
						tc.input, store.SlashMode.Peek(), store.SlashQuery.Peek(), tc.wantMode, tc.wantQuery)
				}
			}
		})
	}
}

func TestUXPolish_ReplaceAtTokenOutsideCanonical_UTF8Boundaries(t *testing.T) {
	cases := []struct {
		name string
		text string
		tok  string
		rep  string
		want string
	}{
		{
			name: "cjk_left_and_chinese_comma_right",
			text: "分析@PBS，请给出稀释比例。",
			tok:  "@PBS",
			rep:  "@[PBS](pantry://item/pbs)",
			want: "分析@[PBS](pantry://item/pbs)，请给出稀释比例。",
		},
		{
			name: "chinese_comma_left_and_period_right",
			text: "参考，@swm。",
			tok:  "@swm",
			rep:  "@[swm](vault://biofilm/swm.md)",
			want: "参考，@[swm](vault://biofilm/swm.md)。",
		},
		{
			name: "chinese_colon_and_enumeration_comma",
			text: "对比：@plate_raw.csv、@control.csv",
			tok:  "@plate_raw.csv",
			rep:  "@[plate_raw.csv](vault://data/plate_raw.csv)",
			want: "对比：@[plate_raw.csv](vault://data/plate_raw.csv)、@control.csv",
		},
		{
			name: "ascii_ref_followed_directly_by_cjk",
			text: "分析@PBS的pH缓冲能力",
			tok:  "@PBS",
			rep:  "@[PBS](pantry://item/pbs)",
			want: "分析@[PBS](pantry://item/pbs)的pH缓冲能力",
		},
		{
			name: "reject_email_address",
			text: "联系 researcher@PBS.org 确认批次",
			tok:  "@PBS",
			rep:  "@[PBS](pantry://item/pbs)",
			want: "联系 researcher@PBS.org 确认批次",
		},
		{
			name: "reject_hyphen_prefix_collision",
			text: "检查 @MTT-Assay 与 @MTT 的区别",
			tok:  "@MTT",
			rep:  "@[MTT](vault://MTT.md)",
			want: "检查 @MTT-Assay 与 @[MTT](vault://MTT.md) 的区别",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := replaceAtTokenOutsideCanonical(tc.text, tc.tok, tc.rep)
			if got != tc.want {
				t.Fatalf("replaceAtTokenOutsideCanonical(%q, %q) = %q, want %q", tc.text, tc.tok, got, tc.want)
			}
		})
	}
}

func TestUXPolish_InsertAtReferencePreservesExistingRefs(t *testing.T) {
	store := NewChatStore()
	store.InsertAtReference(ReferenceCandidate{
		Kind:  "vault",
		Label: "od450.csv",
		URI:   "vault://ExoGel/data/od450.csv",
	})
	store.SetComposerDraft(strings.TrimRight(store.Input.Peek(), " ") + " 请帮我分析：")
	// Adding a second reference while earlier draft contains an already-completed @ref MUST NOT wipe earlier text.
	store.InsertAtReference(ReferenceCandidate{
		Kind:  "vault",
		Label: "control.csv",
		URI:   "vault://ExoGel/data/control.csv",
	})
	got := store.Input.Peek()
	if !strings.Contains(got, "@od450.csv") || !strings.Contains(got, "@control.csv") {
		t.Fatalf("second InsertAtReference wiped earlier draft text: got %q", got)
	}
	mat := store.MaterializePromptWithRefs(got)
	if !strings.Contains(mat, "@[od450.csv](vault://ExoGel/data/od450.csv)") ||
		!strings.Contains(mat, "@[control.csv](vault://ExoGel/data/control.csv)") {
		t.Fatalf("expected both canonical URI refs materialized, got %q", mat)
	}
}

func TestUXPolish_SlashSettingsInvokesOnOpenSettingsOrFallback(t *testing.T) {
	// 1. With store.OnOpenSettings configured -> invokes host callback and leaves ActiveTab untouched.
	store := NewChatStore()
	called := 0
	store.OnOpenSettings = func() { called++ }
	if !ExecuteSlashCommand(store, ChatCallbacks{}, "/settings") {
		t.Fatal("expected /settings to be handled")
	}
	if called != 1 {
		t.Fatalf("expected store.OnOpenSettings called once, got %d", called)
	}
	if store.ActiveTab.Peek() != 0 {
		t.Fatalf("expected ActiveTab to remain 0 when OnOpenSettings handles /settings, got %d", store.ActiveTab.Peek())
	}

	// 2. With OnOpenSettings nil -> falls back cleanly to ActiveTab.Set(1).
	storeFallback := NewChatStore()
	if !ExecuteSlashCommand(storeFallback, ChatCallbacks{}, "/settings") {
		t.Fatal("expected /settings fallback to be handled")
	}
	if storeFallback.ActiveTab.Peek() != 1 {
		t.Fatalf("expected ActiveTab=1 fallback when OnOpenSettings is nil, got %d", storeFallback.ActiveTab.Peek())
	}
}

func TestUXPolish_PopoverKeyboardNavigation_AtAndSlash(t *testing.T) {
	store := NewChatStore()
	sentCount := 0
	openedSettings := 0
	store.OnOpenSettings = func() { openedSettings++ }

	cb := ChatCallbacks{
		StaticOrb: true,
		OnSend: func(string) {
			sentCount++
		},
		OnQueryReferences: func(_, _ string) []ReferenceCandidate {
			return []ReferenceCandidate{
				{Kind: "vault", Label: "biofilm.md", Subtitle: "项目/biofilm.md", URI: "vault://项目/biofilm.md"},
				{Kind: "pantry", Label: "PBS 1X", Subtitle: "4°C", URI: "pantry://item/pbs-1x"},
			}
		},
	}

	// 1. @ popover: ↑/↓ moves index, Enter selects highlighted candidate without sending.
	store.Input.Set("分析@")
	syncSlashAutocomplete(store, store.Input.Peek())
	if !store.SlashOpen.Peek() || store.SlashMode.Peek() != "@" {
		t.Fatalf("expected @ popover open, open=%v mode=%q", store.SlashOpen.Peek(), store.SlashMode.Peek())
	}
	if store.SlashIndex.Peek() != 0 {
		t.Fatalf("expected initial SlashIndex=0, got %d", store.SlashIndex.Peek())
	}
	if !HandleSlashPopoverKey(store, cb, ui.KeyDown, 0) {
		t.Fatal("expected Down key handled by @ popover")
	}
	if store.SlashIndex.Peek() != 1 {
		t.Fatalf("expected SlashIndex=1 after Down, got %d", store.SlashIndex.Peek())
	}
	if !HandleSlashPopoverKey(store, cb, ui.KeyUp, 0) {
		t.Fatal("expected Up key handled by @ popover")
	}
	if store.SlashIndex.Peek() != 0 {
		t.Fatalf("expected SlashIndex=0 after Up, got %d", store.SlashIndex.Peek())
	}
	// Move back to index 1 ("PBS 1X") and confirm with Enter.
	HandleSlashPopoverKey(store, cb, ui.KeyDown, 0)
	if !HandleSlashPopoverKey(store, cb, ui.KeyEnter, 0) {
		t.Fatal("expected Enter key handled by @ popover")
	}
	if sentCount != 0 {
		t.Fatalf("picking @ candidate with Enter must NOT send message, sentCount=%d", sentCount)
	}
	if store.SlashOpen.Peek() {
		t.Fatal("expected @ popover closed after Enter selection")
	}
	if got := store.Input.Peek(); got != "分析@PBS 1X " {
		t.Fatalf("expected inserted @PBS 1X token, got %q", got)
	}
	if mat := store.MaterializePromptWithRefs(store.Input.Peek()); !strings.Contains(mat, "@[PBS 1X](pantry://item/pbs-1x)") {
		t.Fatalf("expected canonical materialized ref, got %q", mat)
	}

	// 2. Esc dismisses open popover cleanly.
	store.Input.Set("/set")
	syncSlashAutocomplete(store, store.Input.Peek())
	if !store.SlashOpen.Peek() || store.SlashMode.Peek() != "/" {
		t.Fatal("expected / popover open for /set")
	}
	if !HandleSlashPopoverKey(store, cb, ui.KeyEscape, 0) {
		t.Fatal("expected Esc handled by / popover")
	}
	if store.SlashOpen.Peek() {
		t.Fatal("expected Esc to close / popover")
	}

	// 3. Tab executes highlighted slash command (/settings).
	store.Input.Set("/settings")
	syncSlashAutocomplete(store, store.Input.Peek())
	if !HandleSlashPopoverKey(store, cb, ui.KeyTab, 0) {
		t.Fatal("expected Tab handled by / popover")
	}
	if openedSettings != 1 {
		t.Fatalf("expected /settings executed via Tab, openedSettings=%d", openedSettings)
	}
	if store.Input.Peek() != "" || store.SlashOpen.Peek() {
		t.Fatalf("expected input cleared & popover closed after /settings, input=%q open=%v", store.Input.Peek(), store.SlashOpen.Peek())
	}
}

func TestUXPolish_ContextPillLabelAndScrollStatePersistence(t *testing.T) {
	// Single vault:// URI with no SelectedSummary should NOT append bogus "已选 1 项".
	lbl := FormatActivePageContextLabel(runtime.ActivePageContext{
		PageKind:     "file_preview",
		PageTitle:    "od450_raw.csv",
		SelectedURIs: []string{"vault://ExoGel/data/od450_raw.csv"},
	})
	if lbl != "od450_raw.csv" {
		t.Fatalf("expected concise file_preview label without 已选 1 项, got %q", lbl)
	}

	// ScrollState + ScrollOffset persist across RenderChat remounts (Drawer <-> TabChat).
	store := NewChatStore()
	scrollOffset := ui.NewSignal[float32](0)
	for i := 1; i <= 14; i++ {
		tid := fmt.Sprintf("t-scroll-%d", i)
		store.BeginUserTurn(fmt.Sprintf("提问 #%d", i), tid)
		store.ApplyEvent(control.HarnessEvent{
			Kind:   control.EventTextDelta,
			TurnID: tid,
			Text:   fmt.Sprintf("第 %d 轮实验回复内容用于撑开列表高度，确保滚动条可滚动。", i),
		})
		store.ApplyEvent(control.HarnessEvent{Kind: control.EventTurnCompleted, TurnID: tid})
	}

	mountFlag := ui.NewSignal(true)
	tt := ui.NewTesterWith(func() {
		ui.Show(mountFlag, func() {
			RenderChat(store, ChatCallbacks{StaticOrb: true, ScrollOffset: scrollOffset})
		}, func() {
			RenderChat(store, ChatCallbacks{StaticOrb: true, ScrollOffset: scrollOffset})
		})
	}, 420, 520, ui.TesterOptions{})
	tt.Advance(400 * time.Millisecond)

	// Scroll up away from the bottom.
	for range 5 {
		tt.Scroll(ui.Point{X: 200, Y: 220}, 0, -240)
		tt.Frame()
	}
	beforeY := scrollOffset.Peek()
	if beforeY <= 0 {
		t.Fatalf("expected positive ScrollOffset tracked after scrolling, got %v", beforeY)
	}

	// Simulate Drawer -> TabChat remount sharing the same store + ScrollOffset.
	mountFlag.Set(false)
	tt.Frame()
	tt.Frame()
	afterY := ui.Untrack(store.ChatScrollState().Y)
	if afterY <= 0 || (afterY-beforeY) > 40 || (beforeY-afterY) > 40 {
		t.Fatalf("expected scroll position preserved across remount: before=%v after=%v", beforeY, afterY)
	}
	assertNoUntracked(t, "scroll persistence remount", tt)
}

func TestUXPolish_DraftWidgetCardActionsWired(t *testing.T) {
	store := NewChatStore()
	docIR := map[string]any{
		"kind": "document_ir",
		"root": "root",
		"nodes": map[string]any{
			"root": map[string]any{
				"id":   "root",
				"kind": "column",
			},
		},
	}
	irBytes, _ := json.Marshal(docIR)
	dw := asternous.DraftWidget{
		DraftID:    "dw-ir-1",
		Component:  "document_ir",
		Title:      "IC50 拟合视图",
		Status:     "ready",
		ResultJSON: irBytes,
	}
	payload, _ := json.Marshal(dw)
	store.ApplyEvent(control.HarnessEvent{
		Kind:             control.EventDraftWidgetUpdated,
		TurnID:           "turn-ir-1",
		DraftPayloadJSON: string(payload),
	})

	card := store.draftCards["dw-ir-1"]
	if card == nil || card.OnCopy == nil || card.OnAskAI == nil || card.docIR == nil || card.docIR.OnAction == nil {
		t.Fatalf("expected DraftWidget + DocumentIR callbacks wired, card=%+v", card)
	}
	card.docIR.OnAction("copy", nil)
	if !card.Copied.Peek() {
		t.Fatal("expected docIR copy action to mark card Copied=true")
	}
	if !strings.Contains(store.GlobalStatus.Peek(), "已复制") {
		t.Fatalf("expected GlobalStatus copied feedback, got %q", store.GlobalStatus.Peek())
	}

	card.docIR.OnAction("ask_ai", nil)
	if !strings.Contains(store.Input.Peek(), "IC50 拟合视图") {
		t.Fatalf("expected ask_ai action to prefill composer draft, got %q", store.Input.Peek())
	}

	// Render card and confirm inline "已复制" badge appears when Copied=true.
	tt := ui.NewTesterWith(func() {
		RenderDraftWidgetCard(components.Tokens(), card, false)
	}, 480, 360, ui.TesterOptions{})
	tt.Frame()
	if !tt.HasText("已复制") {
		t.Fatalf("expected inline 已复制 indicator rendered on card footer, texts=%v", tt.Texts())
	}
}

func TestUXPolish_ChatBubbleContextMenus(t *testing.T) {
	rawAssistantMD := strings.Join([]string{
		"### 配液方案",
		"",
		"请按 **50 mM** `Tris-HCl`（见 [说明书](https://example.com)）配制：",
		"",
		"```python",
		"mass_g = 0.788",
		"```",
		"",
		"- 称取 *0.788 g* 固体",
		"- 定容至 ~~50~~ 100 mL",
	}, "\n")

	plain := stripMarkdownPlainText(rawAssistantMD)
	for _, want := range []string{"配液方案", "请按 50 mM Tris-HCl（见 说明书）配制：", "mass_g = 0.788", "称取 0.788 g 固体", "定容至 50 100 mL"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("stripMarkdownPlainText missing %q:\n%s", want, plain)
		}
	}
	for _, stripped := range []string{"###", "**", "```", "~~", "https://example.com"} {
		if strings.Contains(plain, stripped) {
			t.Fatalf("stripMarkdownPlainText leaked raw markdown %q:\n%s", stripped, plain)
		}
	}

	store := NewChatStore()
	userPrompt := "请计算 50 mM Tris-HCl 100 mL 配液方案"
	asst := store.BeginUserTurn(userPrompt, "turn-ctx-1")
	asst.Text.Set(rawAssistantMD)
	asst.Done.Set(true)
	store.Streaming.Set(false)

	resentPrompt := ""
	insertedMD := ""

	tt := ui.NewTesterWith(func() {
		RenderChat(store, ChatCallbacks{
			StaticOrb: true,
			OnSend: func(prompt string) {
				resentPrompt = prompt
			},
			OnInsertAsterMLChecked: func(md string) bool {
				insertedMD = md
				return true
			},
		})
	}, 900, 720, ui.TesterOptions{})
	defer tt.Close()
	tt.Advance(400 * time.Millisecond)

	// 1. Right-click user bubble -> 复制内容 & 重新发送.
	userRect, ok := tt.Find(userPrompt)
	if !ok {
		t.Fatalf("expected user bubble text rendered, texts=%v", tt.Texts())
	}
	tt.RightClickAt(userRect.Center())
	tt.Frame()
	if !tt.HasText("复制内容") || !tt.HasText("重新发送") {
		t.Fatalf("expected user bubble context menu items, texts=%v", tt.Texts())
	}
	tt.SetClipboard("")
	if err := tt.Click("复制内容"); err != nil {
		t.Fatalf("Click 复制内容 failed: %v", err)
	}
	tt.Frame()
	if got := tt.Clipboard(); got != userPrompt {
		t.Fatalf("expected copied user prompt %q, got %q", userPrompt, got)
	}

	tt.RightClickAt(userRect.Center())
	tt.Frame()
	if err := tt.Click("重新发送"); err != nil {
		t.Fatalf("Click 重新发送 failed: %v", err)
	}
	tt.Frame()
	if resentPrompt != userPrompt {
		t.Fatalf("expected OnSend called with %q, got %q", userPrompt, resentPrompt)
	}

	// 2. Right-click assistant bubble -> 复制 Markdown, 复制纯文本, 插入当前笔记.
	asstRect, ok := tt.Find("配液方案")
	if !ok {
		t.Fatalf("expected assistant markdown heading rendered, texts=%v", tt.Texts())
	}
	tt.RightClickAt(asstRect.Center())
	tt.Frame()
	for _, want := range []string{"复制 Markdown", "复制纯文本", "插入当前笔记"} {
		if !tt.HasText(want) {
			t.Fatalf("expected assistant bubble menu item %q, texts=%v", want, tt.Texts())
		}
	}

	tt.SetClipboard("")
	if err := tt.Click("复制 Markdown"); err != nil {
		t.Fatalf("Click 复制 Markdown failed: %v", err)
	}
	tt.Frame()
	if got := tt.Clipboard(); got != rawAssistantMD {
		t.Fatalf("raw markdown clipboard mismatch:\ngot:  %q\nwant: %q", got, rawAssistantMD)
	}

	tt.RightClickAt(asstRect.Center())
	tt.Frame()
	tt.SetClipboard("")
	if err := tt.Click("复制纯文本"); err != nil {
		t.Fatalf("Click 复制纯文本 failed: %v", err)
	}
	tt.Frame()
	if got := tt.Clipboard(); got != plain {
		t.Fatalf("plain text clipboard mismatch:\ngot:  %q\nwant: %q", got, plain)
	}

	tt.RightClickAt(asstRect.Center())
	tt.Frame()
	if err := tt.Click("插入当前笔记"); err != nil {
		t.Fatalf("Click 插入当前笔记 failed: %v", err)
	}
	tt.Frame()
	if insertedMD != rawAssistantMD {
		t.Fatalf("expected inserted note markdown to match, got %q", insertedMD)
	}

	assertNoUntracked(t, "chat bubble context menus", tt)
}

func TestUXPolish_SessionTabContextMenu(t *testing.T) {
	mgr := NewSessionManager(ControllerConfig{
		VaultRoot: t.TempDir(),
		SessionID: "sess-menu-1",
	})
	defer mgr.CloseAll()

	first := mgr.ActiveSession()
	if first == nil || first.Store == nil {
		t.Fatal("expected initial active managed session")
	}
	first.Title.Set("实验一会话")
	first.Store.BeginUserTurn("测试消息", "turn-tab-1")
	if len(first.Store.Turns.Peek()) == 0 {
		t.Fatal("expected initial turn present before clear")
	}

	tt := ui.NewTesterWith(func() {
		RenderSessionTabBar(components.Tokens(), mgr, ChatCallbacks{StaticOrb: true})
	}, 720, 240, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	// 1. Single tab: 新建会话 & 清空当前会话 visible; 关闭会话 hidden when showClose=false.
	tabRect, ok := tt.Find("实验一会话")
	if !ok {
		t.Fatalf("expected session tab '实验一会话', texts=%v", tt.Texts())
	}
	tt.RightClickAt(tabRect.Center())
	tt.Frame()
	if !tt.HasText("新建会话") || !tt.HasText("清空当前会话") {
		t.Fatalf("expected session tab menu items, texts=%v", tt.Texts())
	}
	if tt.HasText("关闭会话") {
		t.Fatalf("single tab must not show 关闭会话, texts=%v", tt.Texts())
	}

	// Clear current session via context menu.
	if err := tt.Click("清空当前会话"); err != nil {
		t.Fatalf("Click 清空当前会话 failed: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if len(first.Store.Turns.Peek()) == 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if got := len(first.Store.Turns.Peek()); got != 0 {
		t.Fatalf("expected turns cleared after 清空当前会话, still have %d", got)
	}

	// 2. Create new session via context menu -> 2 open tabs.
	tabRect, ok = tt.Find("实验一会话")
	if !ok {
		t.Fatalf("expected session tab '实验一会话' after clear, texts=%v", tt.Texts())
	}
	tt.RightClickAt(tabRect.Center())
	tt.Frame()
	if err := tt.Click("新建会话"); err != nil {
		t.Fatalf("Click 新建会话 failed: %v", err)
	}
	tt.Frame()
	if got := len(mgr.OpenTabIDs.Peek()); got != 2 {
		t.Fatalf("expected 2 open session tabs after 新建会话, got %d", got)
	}

	// 3. With 2 tabs open, right-clicking shows 关闭会话 and closes the tab cleanly.
	tabRect, ok = tt.Find("实验一会话")
	if !ok {
		t.Fatalf("expected session tab '实验一会话' with 2 tabs, texts=%v", tt.Texts())
	}
	tt.RightClickAt(tabRect.Center())
	tt.Frame()
	if !tt.HasText("关闭会话") {
		t.Fatalf("expected 关闭会话 when multiple tabs are open, texts=%v", tt.Texts())
	}
	if err := tt.Click("关闭会话"); err != nil {
		t.Fatalf("Click 关闭会话 failed: %v", err)
	}
	tt.Frame()
	if got := len(mgr.OpenTabIDs.Peek()); got != 1 {
		t.Fatalf("expected 1 open session tab after 关闭会话, got %d", got)
	}

	assertNoUntracked(t, "session tab context menu", tt)
}

func TestUXPolish_ChinesePrefixAtCompletionCaretAndChaining(t *testing.T) {
	store := NewChatStore()
	cands := []ReferenceCandidate{
		{Kind: "vault", Label: "exp_note.md", Subtitle: "CAR-T/exp_note.md", URI: "vault://CAR-T/exp_note.md"},
		{Kind: "vault", Label: "cart_killing_facs_20261227.csv", Subtitle: "CAR-T/data/cart_killing_facs_20261227.csv", URI: "vault://CAR-T/data/cart_killing_facs_20261227.csv"},
	}

	tt := ui.NewTesterWith(func() {
		RenderChat(store, ChatCallbacks{
			StaticOrb: true,
			OnQueryReferences: func(_, _ string) []ReferenceCandidate {
				return cands
			},
		})
	}, 720, 560, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	// Focus composer via FocusComposer() and type Chinese prefix "结合@".
	store.FocusComposer()
	tt.Frame()
	tt.Type("结合@")
	tt.Frame()
	if !store.SlashOpen.Peek() || store.SlashMode.Peek() != "@" {
		t.Fatalf("expected @ popover open after typing 结合@, open=%v mode=%q input=%q", store.SlashOpen.Peek(), store.SlashMode.Peek(), store.Input.Peek())
	}

	// Press ↓ to highlight cart_killing_facs_20261227.csv, then Tab to insert.
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	tt.Key(0, ui.KeyTab)
	tt.Frame()

	wantAfterFirst := "结合@cart_killing_facs_20261227.csv "
	if got := store.Input.Peek(); got != wantAfterFirst {
		t.Fatalf("after ↓+Tab got %q, want %q", got, wantAfterFirst)
	}
	if store.SlashOpen.Peek() {
		t.Fatal("expected @ popover closed immediately after Tab completion")
	}

	// Type "以及@" immediately without moving the cursor: caret MUST be at the end
	// after the trailing space (NEVER stuck right after "@" producing "结合@以及@cart_...").
	tt.Type("以及@")
	tt.Frame()
	wantChained := wantAfterFirst + "以及@"
	if got := store.Input.Peek(); got != wantChained {
		t.Fatalf("caret was NOT placed at end after Chinese @ completion!\ngot:  %q\nwant: %q", got, wantChained)
	}
	if !store.SlashOpen.Peek() || store.SlashMode.Peek() != "@" {
		t.Fatalf("expected @ popover to reopen for chained 以及@, open=%v mode=%q", store.SlashOpen.Peek(), store.SlashMode.Peek())
	}
	assertNoUntracked(t, "chinese @ caret chaining", tt)
}

func TestUXPolish_ContextRingSubOnePercentAndMobileIdleModelName(t *testing.T) {
	// 1. Unit assertions for formatContextPercent on 1M-window model (muse-ember-1.1).
	if got := formatContextPercent(0, 0); got != "0%" {
		t.Fatalf("zero usage got %q, want 0%%", got)
	}
	if got := formatContextPercent(float32(4800)/float32(1048576), 4800); got != "0.5%" {
		t.Fatalf("4800/1M got %q, want 0.5%%", got)
	}
	if got := formatContextPercent(float32(400)/float32(1048576), 400); got != "<0.1%" {
		t.Fatalf("400/1M got %q, want <0.1%%", got)
	}
	if got := formatContextPercent(float32(43200)/float32(1048576), 43200); got != "4%" {
		t.Fatalf("43200/1M got %q, want 4%%", got)
	}

	// 2. Render mobile idle composer (402px): Muse Ember 1.1 MUST NOT truncate to "Muse Embe…"
	// and Context Ring MUST render "0.5%" (NOT "0%").
	store := NewChatStore()
	store.SetAPIKey("sk-test-mobile-idle")
	store.SelectModel("muse-ember-1.1")
	store.MobilePreview.Set(true)
	store.ActiveContextTokens.Set(4800)

	tt := ui.NewTesterWith(func() {
		RenderChat(store, ChatCallbacks{StaticOrb: true})
	}, 402, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if !tt.HasText("0.5%") {
		t.Fatalf("expected non-zero sub-1%% context ring label '0.5%%' on 1M-window muse-ember-1.1, texts=%v", tt.Texts())
	}
	if !tt.HasText("Muse Ember 1.1") {
		t.Fatalf("expected full 'Muse Ember 1.1' in mobile idle sheet instead of premature truncation, texts=%v", tt.Texts())
	}
	if tt.HasText("Muse Embe…") {
		t.Fatalf("unexpected premature truncation 'Muse Embe…' in mobile idle sheet, texts=%v", tt.Texts())
	}
	assertNoUntracked(t, "context ring and mobile idle model name", tt)
}

func TestUXPolish_JumpToLatestCenteredInWideTabChat(t *testing.T) {
	store := NewChatStore()
	for i := 1; i <= 18; i++ {
		tid := fmt.Sprintf("t-jump-%d", i)
		store.BeginUserTurn(fmt.Sprintf("实验记录问题 #%d", i), tid)
		store.ApplyEvent(control.HarnessEvent{
			Kind:   control.EventTextDelta,
			TurnID: tid,
			Text:   fmt.Sprintf("第 %d 轮回复：CAR-T 24h 杀伤数据与对照孔 OD450 均符合预期范围。", i),
		})
		store.ApplyEvent(control.HarnessEvent{Kind: control.EventTurnCompleted, TurnID: tid})
	}

	tt := ui.NewTesterWith(func() {
		RenderChat(store, ChatCallbacks{StaticOrb: true})
	}, 1100, 560, ui.TesterOptions{})
	defer tt.Close()
	tt.Advance(400 * time.Millisecond)

	// Scroll up away from the bottom so the floating 跳至最新 ↓ pill appears.
	for range 6 {
		tt.Scroll(ui.Point{X: 550, Y: 240}, 0, -240)
		tt.Frame()
	}
	rect, ok := tt.Find("跳至最新 ↓")
	if !ok {
		t.Fatalf("expected floating '跳至最新 ↓' pill after scrolling up, texts=%v", tt.Texts())
	}
	if diff := math.Abs(float64(rect.Center().X) - 550.0); diff > 30 {
		t.Fatalf("expected '跳至最新 ↓' horizontally centered near x=550 in 1100px TabChat, got rect=%+v (centerX=%.1f)", rect, rect.Center().X)
	}
	assertNoUntracked(t, "centered jump to latest pill", tt)
}

func TestUXPolish_AssistantBubbleFullMenuOnTableAndReadOnlyNoteGuard(t *testing.T) {
	store := NewChatStore()
	mdWithTable := strings.Join([]string{
		"### 杀伤率汇总",
		"",
		"| 组别 | 效靶比 | 裂解率 |",
		"| --- | ---: | ---: |",
		"| CAR-T | 10:1 | 84.3% |",
	}, "\n")
	asst := store.BeginUserTurn("汇总 CAR-T 杀伤表", "turn-tbl-1")
	asst.Text.Set(mdWithTable)
	asst.Done.Set(true)
	store.Streaming.Set(false)
	ext := store.TurnExtOf(asst.ID)
	ext.EntryID = "entry-42"
	if ext.EntryIDSig != nil {
		ext.EntryIDSig.Set("entry-42")
	}

	branchedID := ""
	rewoundID := ""
	insertCalls := 0
	store.Hooks.OnBranch = func(entryID, _ string) (string, error) {
		branchedID = entryID
		return "branch-1", nil
	}
	store.Hooks.OnRewind = func(entryID string) error {
		rewoundID = entryID
		return nil
	}
	store.SetActivePageContext(runtime.ActivePageContext{
		PageKind:  "editor",
		PageTitle: "CAR-T实验.md",
		DocPath:   "/tmp/CAR-T实验.md",
	})

	tt := ui.NewTesterWith(func() {
		RenderChat(store, ChatCallbacks{
			StaticOrb: true,
			OnInsertAsterMLChecked: func(string) bool {
				insertCalls++
				return true
			},
		})
	}, 960, 680, ui.TesterOptions{})
	defer tt.Close()
	tt.Advance(400 * time.Millisecond)

	// Right-click INSIDE the GFM Markdown table cell ("84.3%") -> MUST show all 5 bubble actions,
	// NOT shadowed by generic EditItems ("复制 / 全选").
	cellRect, ok := tt.Find("84.3%")
	if !ok {
		t.Fatalf("expected Markdown table cell '84.3%%' rendered, texts=%v", tt.Texts())
	}
	tt.RightClickAt(cellRect.Center())
	tt.Frame()
	for _, want := range []string{"复制 Markdown", "复制纯文本", "插入当前笔记", "从此分叉", "回退到此"} {
		if !tt.HasText(want) {
			t.Fatalf("expected assistant menu item %q when right-clicking table cell, texts=%v", want, tt.Texts())
		}
	}

	// Click 插入当前笔记 on editable .md note: succeeds AND does NOT leave sticky GlobalStatus banner.
	if err := tt.Click("插入当前笔记"); err != nil {
		t.Fatalf("Click 插入当前笔记 failed: %v", err)
	}
	tt.Frame()
	if insertCalls != 1 {
		t.Fatalf("expected insertCalls=1 on editable .md note, got %d", insertCalls)
	}
	if strings.Contains(store.GlobalStatus.Peek(), "已插入当前笔记") {
		t.Fatalf("must NOT set sticky drawer banner '已插入当前笔记', got GlobalStatus=%q", store.GlobalStatus.Peek())
	}

	// Trigger 从此分叉 & 回退到此 via right-click menu.
	tt.RightClickAt(cellRect.Center())
	tt.Frame()
	if err := tt.Click("从此分叉"); err != nil {
		t.Fatalf("Click 从此分叉 failed: %v", err)
	}
	tt.Frame()
	if branchedID != "entry-42" {
		t.Fatalf("expected OnBranch called with entry-42, got %q", branchedID)
	}

	tt.RightClickAt(cellRect.Center())
	tt.Frame()
	if err := tt.Click("回退到此"); err != nil {
		t.Fatalf("Click 回退到此 failed: %v", err)
	}
	tt.Frame()
	if rewoundID != "entry-42" {
		t.Fatalf("expected OnRewind called with entry-42, got %q", rewoundID)
	}

	// Switch active page to read-only CSV file_preview: 插入当前笔记 must be disabled and NOT fire.
	store.SetActivePageContext(runtime.ActivePageContext{
		PageKind:     "file_preview",
		PageTitle:    "cart_killing_facs_20261227.csv",
		SelectedURIs: []string{"vault://data/cart_killing_facs_20261227.csv"},
	})
	tt.Frame()
	if store.CanInsertIntoActiveNote() {
		t.Fatal("expected CanInsertIntoActiveNote() == false on file_preview CSV page")
	}
	tt.RightClickAt(cellRect.Center())
	tt.Frame()
	_ = tt.Click("插入当前笔记")
	tt.Frame()
	if insertCalls != 1 {
		t.Fatalf("expected 插入当前笔记 disabled on read-only CSV page, insertCalls=%d", insertCalls)
	}

	// DraftWidgetCard.OnCommit must also refuse on read-only CSV page.
	dw := asternous.DraftWidget{DraftID: "dw-ro-1", Component: "dilution", Title: "梯度稀释", Status: "ready"}
	payload, _ := json.Marshal(dw)
	store.ApplyEvent(control.HarnessEvent{
		Kind:             control.EventDraftWidgetUpdated,
		TurnID:           asst.ID,
		DraftPayloadJSON: string(payload),
	})
	card := store.draftCards["dw-ro-1"]
	if card == nil || card.OnCommit == nil {
		t.Fatal("expected draft card OnCommit wired")
	}
	if _, err := card.OnCommit("dw-ro-1"); err == nil || !strings.Contains(err.Error(), "当前页为只读文件") {
		t.Fatalf("expected DraftWidgetCard.OnCommit to refuse on read-only CSV page, got err=%v", err)
	}
	assertNoUntracked(t, "assistant bubble full menu and read-only guard", tt)
}

func TestUXPolish_SessionTabFullMenuExpandAndInlineRename(t *testing.T) {
	mgr := NewSessionManager(ControllerConfig{
		VaultRoot: t.TempDir(),
		SessionID: "sess-rename-1",
	})
	defer mgr.CloseAll()
	first := mgr.ActiveSession()
	first.Title.Set("CAR-T初筛")

	expandedID := ""
	tt := ui.NewTesterWith(func() {
		RenderSessionTabBar(components.Tokens(), mgr, ChatCallbacks{
			StaticOrb: true,
			OnExpandSessionTab: func(sid string) {
				expandedID = sid
			},
		})
	}, 720, 240, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	tabRect, ok := tt.Find("CAR-T初筛")
	if !ok {
		t.Fatalf("expected session tab 'CAR-T初筛', texts=%v", tt.Texts())
	}
	tt.RightClickAt(tabRect.Center())
	tt.Frame()
	for _, want := range []string{"新建会话", "重命名会话", "在新标签页展开", "清空当前会话"} {
		if !tt.HasText(want) {
			t.Fatalf("expected session tab menu item %q, texts=%v", want, tt.Texts())
		}
	}
	if err := tt.Click("在新标签页展开"); err != nil {
		t.Fatalf("Click 在新标签页展开 failed: %v", err)
	}
	tt.Frame()
	if expandedID != "sess-rename-1" {
		t.Fatalf("expected OnExpandSessionTab('sess-rename-1'), got %q", expandedID)
	}

	// Open inline rename via context menu and save new title.
	tt.RightClickAt(tabRect.Center())
	tt.Frame()
	if err := tt.Click("重命名会话"); err != nil {
		t.Fatalf("Click 重命名会话 failed: %v", err)
	}
	tt.Frame()
	mgr.renameDraft.Set("CAR-T 24h 复盘")
	tt.Frame()
	if err := tt.Click("保存"); err != nil {
		t.Fatalf("Click 保存 failed: %v", err)
	}
	tt.Frame()
	if got := first.Title.Peek(); got != "CAR-T 24h 复盘" {
		t.Fatalf("expected renamed session tab title 'CAR-T 24h 复盘', got %q", got)
	}
	assertNoUntracked(t, "session tab full menu and rename", tt)
}
