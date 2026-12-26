package ui

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/LLLin000/AsterUI/agent"
	"github.com/egoist/mygo/ui"

	"github.com/LLLin000/AsterNous/pkg/control"
	"github.com/LLLin000/AsterNous/pkg/runtime"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

func TestActiveContextOccupancyVsCumulativeBillingAndReloadTitleSync(t *testing.T) {
	store := NewChatStore()
	store.SelectModel("gpt-4o") // 128k context window

	// 4 consecutive turns each with 20,000 prompt + 500 output:
	// Cumulative billing = 80,000 input + 2,000 output,
	// Active context occupancy = 20,500 (~16% of 128k, NEVER 64%!).
	for i := 1; i <= 4; i++ {
		tid := "t-" + string(rune('0'+i))
		store.BeginUserTurn("Turn prompt", tid)
		store.ApplyEvent(control.HarnessEvent{
			Kind:          control.EventContextUsage,
			TurnID:        tid,
			InputTokens:   20000,
			OutputTokens:  500,
			ContextTokens: 20500,
		})
		store.ApplyEvent(control.HarnessEvent{
			Kind:          control.EventTurnCompleted,
			TurnID:        tid,
			InputTokens:   20000,
			OutputTokens:  500,
			ContextTokens: 20500,
		})
	}

	u := store.Usage.Peek()
	if u.InputTokens != 80000 || u.OutputTokens != 2000 {
		t.Fatalf("expected cumulative billing 80000/2000, got %+v", u)
	}
	if active := store.ActiveContextTokens.Peek(); active != 20500 {
		t.Fatalf("expected ActiveContextTokens=20500 (not cumulative 82000!), got %d", active)
	}
	frac := store.ContextFraction()
	if frac < 0.14 || frac > 0.18 {
		t.Fatalf("expected ContextFraction ~0.16 on 128k window (not 0.64!), got %.3f", frac)
	}

	// Compaction seeds ActiveContextTokens from summary estimate (far below pre-compaction 20500)
	// and EstimateSessionTokens() stays low instead of rebounding to pre-compaction scrollback!
	store.ApplyEvent(control.HarnessEvent{
		Kind:           control.EventContextCompacted,
		TurnID:         "t-4",
		CompactedCount: 6,
		Text:           "## Active Work\nCompacted.",
	})
	if got := store.ActiveContextTokens.Peek(); got <= 0 || got >= 100 {
		t.Fatalf("expected ActiveContextTokens seeded to small summary estimate after compaction, got %d", got)
	}
	if est := store.EstimateSessionTokens(); est != store.ActiveContextTokens.Peek() {
		t.Fatalf("expected EstimateSessionTokens() to stay at post-compaction seed %d, got %d", store.ActiveContextTokens.Peek(), est)
	}

	// Verify Alma EffectiveCompactThresholdPct: min(userThresholdPct, floor((window - outputReserve)/window * 100)).
	if pct := store.EffectiveCompactThresholdPct(); pct < 50 || pct > 87 {
		t.Fatalf("unexpected EffectiveCompactThresholdPct on 128k window: %.1f", pct)
	}

	// Reload anchor test (OMP session-stats rule):
	// pre-compaction 90k -> compaction -> post-compaction 14,200 -> cancelled turn (ignored!).
	store.LoadEntries([]tx.SessionEntry{
		{ID: "u1", Kind: "user", Role: "user", Content: "Old"},
		{ID: "a1", Kind: "assistant", Role: "assistant", Content: "Old reply", Usage: &tx.TurnUsageRecord{InputTokens: 88000, OutputTokens: 2000, ContextTokens: 90000}},
		{ID: "c1", Kind: "compaction", Role: "system", Content: "## Active Work\nCompacted"},
		{ID: "u2", Kind: "user", Role: "user", Content: "New"},
		{ID: "a2", Kind: "assistant", Role: "assistant", Content: "New reply", Usage: &tx.TurnUsageRecord{InputTokens: 13800, OutputTokens: 400, ContextTokens: 14200}},
		{ID: "u3", Kind: "user", Role: "user", Content: "Cancelled req"},
		{ID: "a3", Kind: "assistant", Role: "assistant", Content: "", Cancelled: true, Usage: &tx.TurnUsageRecord{InputTokens: 50000, OutputTokens: 0, ContextTokens: 0}},
	})
	if got := store.ActiveContextTokens.Peek(); got != 14200 {
		t.Fatalf("expected post-compaction non-cancelled anchor 14200, got %d", got)
	}
	turns := store.Turns.Peek()
	lastTurn := turns[len(turns)-1]
	if lastTurn.Status.Peek() != agent.StatusCancelled || !store.TurnExtOf(lastTurn.ID).Cancelled.Peek() {
		t.Fatalf("expected 0-byte pre-TTFT cancelled tombstone restored as StatusCancelled")
	}

	// Reload Title Sync: persisted session_meta title must show immediately after SwitchSessionReload.
	vault := t.TempDir()
	sid := "sess-reload-title"
	tree, err := tx.OpenSessionTree(vault, sid)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = tree.Append(tx.SessionEntry{Kind: "user", Role: "user", Content: "计算 5% BSA 封闭液配制"})
	_, _ = tree.Append(tx.SessionEntry{Kind: "assistant", Role: "assistant", Content: "称取 2.2 g BSA 溶于 TBST 定容至 44 mL。"})
	if err := runtime.RenameSession(vault, sid, "WB 5% BSA 封闭液配制", "user"); err != nil {
		t.Fatal(err)
	}

	fresh := NewChatStore()
	if err := fresh.SwitchSessionReload(vault, sid); err != nil {
		t.Fatalf("SwitchSessionReload failed: %v", err)
	}
	if fresh.ActiveSessionTitle.Peek() != "WB 5% BSA 封闭液配制" {
		t.Fatalf("expected ActiveSessionTitle hydrated on reload, got %q", fresh.ActiveSessionTitle.Peek())
	}

	tt := ui.NewTesterWith(func() {
		RenderChat(fresh, ChatCallbacks{StaticOrb: true})
	}, 900, 680, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	if !tt.HasText("WB 5% BSA 封闭液配制") {
		t.Fatalf("expected session header to show real title on reload instead of 当前会话, texts=%v", tt.Texts())
	}
	if tt.HasText("当前会话") {
		t.Fatalf("unexpected fallback 当前会话 shown when real title exists, texts=%v", tt.Texts())
	}
	assertNoUntracked(t, "reload title sync", tt)
}

func TestSubTurnNarrationFoldingAndArtifactPathDedup(t *testing.T) {
	store := NewChatStore()
	asst := store.BeginUserTurn("执行配液并绘图", "turn-fold-1")

	// Live sub-turn 1: preamble narration followed by tool call -> folds preamble into WorkFold & clears tm.Text!
	store.ApplyEvent(control.HarnessEvent{Kind: control.EventTextDelta, TurnID: "turn-fold-1", Text: "让我先运行脚本检查浓度梯度并生成图表…"})
	store.ApplyEvent(control.HarnessEvent{Kind: control.EventToolStarted, TurnID: "turn-fold-1", CallID: "eval-1", ToolName: "eval"})

	if asst.Text.Peek() != "" {
		t.Fatalf("expected pre-tool narration cleared from main bubble on EventToolStarted, got %q", asst.Text.Peek())
	}
	ext := store.TurnExtOf("turn-fold-1")
	if narrs := ext.PreToolNarrations.Peek(); len(narrs) != 1 || !strings.Contains(narrs[0], "让我先运行脚本") {
		t.Fatalf("expected folded pre-tool narration recorded, got %+v", narrs)
	}

	// Tool result 1 emits ./figures/curve.png (1000 bytes), tool result 2 overwrites figures/curve.png (2500 bytes).
	p1 := filepath.Join(".", "figures", "curve.png")
	p2 := filepath.Join("figures", "curve.png")
	store.ApplyEvent(control.HarnessEvent{
		Kind:       control.EventToolResult,
		TurnID:     "turn-fold-1",
		CallID:     "eval-1",
		ToolName:   "eval",
		ToolOutput: `{"ok":true}`,
		Artifacts:  []control.ToolArtifact{{Path: p1, RelPath: "figures/curve.png", Kind: "image", SizeByte: 1000}},
	})
	store.ApplyEvent(control.HarnessEvent{Kind: control.EventToolStarted, TurnID: "turn-fold-1", CallID: "eval-2", ToolName: "eval"})
	store.ApplyEvent(control.HarnessEvent{
		Kind:       control.EventToolResult,
		TurnID:     "turn-fold-1",
		CallID:     "eval-2",
		ToolName:   "eval",
		ToolOutput: `{"ok":true}`,
		Artifacts:  []control.ToolArtifact{{Path: p2, RelPath: "./figures/curve.png", Kind: "image", SizeByte: 2500}},
	})
	store.ApplyEvent(control.HarnessEvent{Kind: control.EventTextDelta, TurnID: "turn-fold-1", Text: "最终结果：IC50 = 12.4 µM。"})
	store.ApplyEvent(control.HarnessEvent{Kind: control.EventTurnCompleted, TurnID: "turn-fold-1"})

	if asst.Text.Peek() != "最终结果：IC50 = 12.4 µM。" {
		t.Fatalf("expected clean final answer in main bubble, got %q", asst.Text.Peek())
	}
	if arts := ext.Artifacts.Peek(); len(arts) != 1 || arts[0].SizeByte != 2500 {
		t.Fatalf("expected normalized-path deduplication with latest-wins SizeByte=2500, got %+v", arts)
	}

	// Reload parity: multi-subturn persisted entries merge cleanly into 1 assistant turn with folded narration.
	reloadStore := NewChatStore()
	reloadStore.LoadEntries([]tx.SessionEntry{
		{ID: "u1", Kind: "user", Role: "user", Content: "计算配液"},
		{ID: "a1", Kind: "assistant", Role: "assistant", Content: "让我先读取实验方案参数…", ToolCalls: []tx.ToolCallRecord{
			{ID: "c1", Name: "read", Arguments: `{"uri":"asterml://current"}`},
		}},
		{ID: "t1", Kind: "tool", Role: "tool", ToolCallID: "c1", ToolName: "read", Content: `{"ok":true}`},
		{ID: "a2", Kind: "assistant", Role: "assistant", Content: "最终配液方案：2.2 g BSA + 44 mL TBST。"},
	})
	if turns := reloadStore.Turns.Peek(); len(turns) != 2 {
		t.Fatalf("expected merged [user, assistant] turns on reload, got %d", len(turns))
	} else {
		if turns[1].Text.Peek() != "最终配液方案：2.2 g BSA + 44 mL TBST。" {
			t.Fatalf("expected clean final answer on reload, got %q", turns[1].Text.Peek())
		}
		if narrs := reloadStore.TurnExtOf(turns[1].ID).PreToolNarrations.Peek(); len(narrs) != 1 || !strings.Contains(narrs[0], "让我先读取实验方案参数") {
			t.Fatalf("expected pre-tool narration folded on reload, got %+v", narrs)
		}
	}
}

func TestEstimateSessionTokens_NoReboundAfterCompactionLiveAndReload(t *testing.T) {
	bigProse := strings.Repeat("大量压缩前历史对话内容与实验记录数据。", 400) // ~7,600 runes -> ~3,800 tokens if summed!

	// 1. Live /compact with summary text
	store := NewChatStore()
	store.SelectModel("gpt-4o")
	asst1 := store.BeginUserTurn(bigProse, "t-pre-1")
	store.ApplyEvent(control.HarnessEvent{Kind: control.EventTextDelta, TurnID: "t-pre-1", Text: bigProse})
	store.ApplyEvent(control.HarnessEvent{Kind: control.EventTurnCompleted, TurnID: "t-pre-1", ContextTokens: 90000, InputTokens: 88000, OutputTokens: 2000})
	if asst1 == nil || store.EstimateSessionTokens() != 90000 {
		t.Fatalf("expected pre-compaction 90000, got %d", store.EstimateSessionTokens())
	}

	store.ApplyEvent(control.HarnessEvent{
		Kind:           control.EventContextCompacted,
		TurnID:         "t-pre-1",
		CompactedCount: 4,
		Text:           "## Active Work\nKeep 5% BSA protocol.",
	})
	afterLive := store.EstimateSessionTokens()
	if afterLive <= 0 || afterLive >= 200 {
		t.Fatalf("expected low post-compaction estimate (<200) instead of rebounding to pre-compaction turns (~7600), got %d", afterLive)
	}

	// 2. Live /compact fallback when ActiveContextTokens == 0 (empty summary): MUST NOT scan pre-compaction scrollback!
	store.ActiveContextTokens.Set(0)
	if fallbackZero := store.EstimateSessionTokens(); fallbackZero != 0 {
		t.Fatalf("expected fallback EstimateSessionTokens() == 0 right after CompactionDivider with no post-compaction turns, got %d", fallbackZero)
	}
	// Adding a short post-compaction turn scans ONLY turns strictly after the latest CompactionDivider.
	store.BeginUserTurn("继续配液", "t-post-1")
	if postOnly := store.EstimateSessionTokens(); postOnly <= 0 || postOnly >= 50 {
		t.Fatalf("expected post-compaction fallback to scan only turns after CompactionDivider (<50), got %d", postOnly)
	}

	// 3. Reload ending right at a compaction boundary (both with summary and with explicit OutputTokens / empty summary)
	reloadStore := NewChatStore()
	reloadStore.SelectModel("gpt-4o")
	reloadStore.LoadEntries([]tx.SessionEntry{
		{ID: "u1", Kind: "user", Role: "user", Content: bigProse},
		{ID: "a1", Kind: "assistant", Role: "assistant", Content: bigProse, Usage: &tx.TurnUsageRecord{InputTokens: 85000, OutputTokens: 5000, ContextTokens: 90000}},
		{ID: "c1", Kind: "compaction", Role: "system", Content: "## Active Work\nCompacted summary."},
	})
	if got := reloadStore.EstimateSessionTokens(); got <= 0 || got >= 200 {
		t.Fatalf("expected low post-compaction estimate on reload (<200), got %d", got)
	}

	// Reload with empty summary (ActiveContextTokens == 0) must still return 0, never rebounding to bigProse!
	reloadEmpty := NewChatStore()
	reloadEmpty.LoadEntries([]tx.SessionEntry{
		{ID: "u1", Kind: "user", Role: "user", Content: bigProse},
		{ID: "a1", Kind: "assistant", Role: "assistant", Content: bigProse, Usage: &tx.TurnUsageRecord{InputTokens: 85000, OutputTokens: 5000, ContextTokens: 90000}},
		{ID: "c1", Kind: "compaction", Role: "system", Content: ""},
	})
	if got := reloadEmpty.EstimateSessionTokens(); got != 0 {
		t.Fatalf("expected 0 when reloading at empty compaction boundary, got %d (rebounded to pre-compaction scrollback!)", got)
	}
}

func TestMultiSubturnReloadChronologyPostToolCancelMergeAndEmptyFinalTextPromotion(t *testing.T) {
	// 1. Multi-subturn reload chronology: [narr1, tc1, narr2, tc2] + clean final text.
	s1 := NewChatStore()
	s1.LoadEntries([]tx.SessionEntry{
		{ID: "u1", Kind: "user", Role: "user", Content: "做两步检查"},
		{ID: "a1", Kind: "assistant", Role: "assistant", Content: "第一步：读取文档参数", ToolCalls: []tx.ToolCallRecord{
			{ID: "tc-1", Name: "read", Arguments: `{"uri":"asterml://current"}`},
		}},
		{ID: "t1", Kind: "tool", Role: "tool", ToolCallID: "tc-1", ToolName: "read", Content: `{"ok":true}`},
		{ID: "a2", Kind: "assistant", Role: "assistant", Content: "第二步：运行 Python 校验浓度", ToolCalls: []tx.ToolCallRecord{
			{ID: "tc-2", Name: "eval", Arguments: `{"runtime":"js","code":"2+2"}`},
		}},
		{ID: "t2", Kind: "tool", Role: "tool", ToolCallID: "tc-2", ToolName: "eval", Content: `{"result":4}`},
		{ID: "a3", Kind: "assistant", Role: "assistant", Content: "最终结论：参数与计算全部一致。"},
	})
	turns1 := s1.Turns.Peek()
	if len(turns1) != 2 {
		t.Fatalf("expected 2 turns [user, merged assistant], got %d", len(turns1))
	}
	asst1 := turns1[1]
	if asst1.Text.Peek() != "最终结论：参数与计算全部一致。" {
		t.Fatalf("unexpected final text: %q", asst1.Text.Peek())
	}
	acts1 := asst1.Activities.Peek()
	if len(acts1) != 4 {
		t.Fatalf("expected 4 chronological activities [narr1, tc1, narr2, tc2], got %d: %+v", len(acts1), acts1)
	}
	if acts1[0].ToolName != "narration" || !strings.Contains(acts1[0].Output, "第一步") ||
		acts1[1].ID != "tc-1" ||
		acts1[2].ToolName != "narration" || !strings.Contains(acts1[2].Output, "第二步") ||
		acts1[3].ID != "tc-2" {
		t.Fatalf("activities out of chronological order [narr1, tc1, narr2, tc2]: %+v", acts1)
	}

	// 2. Post-tool cancel continuation merges into a SINGLE assistant bubble (not split!).
	s2 := NewChatStore()
	s2.LoadEntries([]tx.SessionEntry{
		{ID: "u1", Kind: "user", Role: "user", Content: "运行分析"},
		{ID: "a1", Kind: "assistant", Role: "assistant", Content: "先读取数据…", ToolCalls: []tx.ToolCallRecord{
			{ID: "tc-1", Name: "read", Arguments: `{}`},
		}},
		{ID: "t1", Kind: "tool", Role: "tool", ToolCallID: "tc-1", ToolName: "read", Content: `{"ok":true}`},
		{ID: "a2", Kind: "assistant", Role: "assistant", Content: "已读到一半，正在输出", Cancelled: true},
	})
	turns2 := s2.Turns.Peek()
	if len(turns2) != 2 {
		t.Fatalf("expected post-tool cancelled continuation merged into 1 assistant bubble (2 turns total), got %d", len(turns2))
	}
	asst2 := turns2[1]
	if asst2.Status.Peek() != agent.StatusCancelled || !s2.TurnExtOf(asst2.ID).Cancelled.Peek() {
		t.Fatalf("expected merged cancelled turn to carry StatusCancelled + ext.Cancelled=true")
	}
	if asst2.Text.Peek() != "已读到一半，正在输出" {
		t.Fatalf("expected partial text preserved on merged cancelled turn, got %q", asst2.Text.Peek())
	}
	if len(asst2.Activities.Peek()) != 2 {
		t.Fatalf("expected [narr1, tc1] preserved on merged cancelled turn, got %+v", asst2.Activities.Peek())
	}

	// 3. Empty final text fallback (LIVE EventTurnCompleted AND EventTurnCancelled):
	// promotes last folded narration back into tm.Text so reply & Markdown export are never hidden!
	sLive := NewChatStore()
	tmLive := sLive.BeginUserTurn("执行并写入", "t-empty-final")
	sLive.ApplyEvent(control.HarnessEvent{Kind: control.EventTextDelta, TurnID: "t-empty-final", Text: "第一段说明"})
	sLive.ApplyEvent(control.HarnessEvent{Kind: control.EventToolStarted, TurnID: "t-empty-final", CallID: "c1", ToolName: "read"})
	sLive.ApplyEvent(control.HarnessEvent{Kind: control.EventToolResult, TurnID: "t-empty-final", CallID: "c1", ToolName: "read", ToolOutput: "ok"})
	sLive.ApplyEvent(control.HarnessEvent{Kind: control.EventTextDelta, TurnID: "t-empty-final", Text: "已完成方案更新，详见工作区变更。"})
	sLive.ApplyEvent(control.HarnessEvent{Kind: control.EventToolStarted, TurnID: "t-empty-final", CallID: "c2", ToolName: "edit"})
	sLive.ApplyEvent(control.HarnessEvent{Kind: control.EventToolResult, TurnID: "t-empty-final", CallID: "c2", ToolName: "edit", ToolOutput: "ok"})
	// Model finishes with NO trailing text after c2:
	sLive.ApplyEvent(control.HarnessEvent{Kind: control.EventTurnCompleted, TurnID: "t-empty-final"})

	if tmLive.Text.Peek() != "已完成方案更新，详见工作区变更。" {
		t.Fatalf("expected last folded narration promoted into tm.Text on live empty completion, got %q", tmLive.Text.Peek())
	}
	if md := ExportConversationMarkdown(sLive); !strings.Contains(md, "已完成方案更新，详见工作区变更。") {
		t.Fatalf("expected promoted reply included in Markdown export, got:\n%s", md)
	}
	// Earlier narration stays folded while promoted one is removed to avoid duplication.
	if narrs := sLive.TurnExtOf("t-empty-final").PreToolNarrations.Peek(); len(narrs) != 1 || narrs[0] != "第一段说明" {
		t.Fatalf("expected only earlier narration left folded, got %+v", narrs)
	}

	// Live post-tool cancel with empty trailing text also promotes last folded narration.
	tmCancel := sLive.BeginUserTurn("中断测试", "t-empty-cancel")
	sLive.ApplyEvent(control.HarnessEvent{Kind: control.EventTextDelta, TurnID: "t-empty-cancel", Text: "已开始检索文献…"})
	sLive.ApplyEvent(control.HarnessEvent{Kind: control.EventToolStarted, TurnID: "t-empty-cancel", CallID: "c3", ToolName: "read"})
	sLive.ApplyEvent(control.HarnessEvent{Kind: control.EventTurnCancelled, TurnID: "t-empty-cancel", Cancelled: true})
	if tmCancel.Text.Peek() != "已开始检索文献…" {
		t.Fatalf("expected last folded narration promoted on live post-tool cancel, got %q", tmCancel.Text.Peek())
	}

	// 4. Empty final text fallback on RELOAD (both explicit empty a3 and EOF right after tool result):
	sReloadEmpty := NewChatStore()
	sReloadEmpty.LoadEntries([]tx.SessionEntry{
		{ID: "u1", Kind: "user", Role: "user", Content: "执行写入"},
		{ID: "a1", Kind: "assistant", Role: "assistant", Content: "第一段说明", ToolCalls: []tx.ToolCallRecord{{ID: "c1", Name: "read", Arguments: `{}`}}},
		{ID: "t1", Kind: "tool", Role: "tool", ToolCallID: "c1", ToolName: "read", Content: `{"ok":true}`},
		{ID: "a2", Kind: "assistant", Role: "assistant", Content: "已将 5% BSA 配液写入实验记录。", ToolCalls: []tx.ToolCallRecord{{ID: "c2", Name: "edit", Arguments: `{}`}}},
		{ID: "t2", Kind: "tool", Role: "tool", ToolCallID: "c2", ToolName: "edit", Content: `{"ok":true}`},
		{ID: "a3", Kind: "assistant", Role: "assistant", Content: ""},
	})
	turnsRE := sReloadEmpty.Turns.Peek()
	if len(turnsRE) != 2 || turnsRE[1].Text.Peek() != "已将 5% BSA 配液写入实验记录。" {
		t.Fatalf("expected reload empty final text to promote last folded narration, turns=%d text=%q", len(turnsRE), turnsRE[len(turnsRE)-1].Text.Peek())
	}
	if md := ExportConversationMarkdown(sReloadEmpty); !strings.Contains(md, "已将 5% BSA 配液写入实验记录。") {
		t.Fatalf("expected reloaded promoted reply in Markdown export, got:\n%s", md)
	}
}

func TestMobile402WideMarkdownTable_ScrollableAndCopyable(t *testing.T) {
	store := NewChatStore()
	store.MobilePreview.Set(true)
	asst := store.BeginUserTurn("给出 6 列配液对照表", "t-table")
	asst.Text.Set("| 组别 | 终浓度 (µM) | 复孔数 | 每孔体积 (µL) | 母液用量 (µL) | 稀释液用量 (µL) |\n" +
		"| --- | ---: | ---: | ---: | ---: | ---: |\n" +
		"| 空白对照 | 0 | 4 | 100 | 0.0 | 480.0 |\n" +
		"| 低剂量组 | 10 | 4 | 100 | 4.8 | 475.2 |\n" +
		"| 高剂量组 | 50 | 4 | 100 | 24.0 | 456.0 |\n")
	asst.Done.Set(true)
	store.Streaming.Set(false)

	tt := ui.NewTesterWith(func() {
		RenderChat(store, ChatCallbacks{StaticOrb: true})
	}, 402, 844, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	for _, want := range []string{"组别", "终浓度 (µM)", "复孔数", "母液用量 (µL)", "稀释液用量 (µL)", "复制表格", "475.2"} {
		if !tt.HasText(want) {
			t.Fatalf("expected wide GFM table text %q rendered on 402px mobile viewport, texts=%v", want, tt.Texts())
		}
	}
	assertNoUntracked(t, "mobile 402 wide markdown table", tt)
}
