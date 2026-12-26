package ui

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LLLin000/AsterUI/agent"
	"github.com/egoist/mygo/ui"

	asternous "github.com/LLLin000/AsterNous"
	"github.com/LLLin000/AsterNous/pkg/control"
)

func rectsOverlap(a, b ui.Rect) bool {
	if a.W <= 0 || a.H <= 0 || b.W <= 0 || b.H <= 0 {
		return false
	}
	return a.X < b.X+b.W && b.X < a.X+a.W && a.Y < b.Y+b.H && b.Y < a.Y+a.H
}

// TestScientificNotebookV2_ForceApprovalNarrowDrawerNoOverlap verifies Fix 1:
// At 330px (and 280px) narrow right-drawer width, the ForceApproval warning label
// ("不可逆操作 · 需手动确认") NEVER collides with "拒绝并纠偏" or "批准一次".
func TestScientificNotebookV2_ForceApprovalNarrowDrawerNoOverlap(t *testing.T) {
	for _, width := range []int{330, 280} {
		t.Run("width_"+itoa(width), func(t *testing.T) {
			store := NewChatStore()
			store.BeginUserTurn("登记 C-101 减员 1 只雄鼠", "turn-force-narrow")
			store.ApplyEvent(control.HarnessEvent{
				Kind:          control.EventApprovalRequired,
				TurnID:        "turn-force-narrow",
				ToolName:      "act",
				InterruptID:   "int-force-narrow",
				URI:           "vivarium://cage/C-101",
				ForceApproval: true,
				DiffPreview:   "将从 C-101 减员 1 只雄鼠",
			})

			tt := ui.NewTesterWith(func() {
				RenderChat(store, ChatCallbacks{StaticOrb: true})
			}, float32(width), 720, ui.TesterOptions{})
			defer tt.Close()
			tt.Frame()

			for _, want := range []string{"不可逆操作 · 需手动确认", "拒绝并纠偏", "批准一次"} {
				if !tt.HasText(want) {
					t.Fatalf("[w=%d] expected %q visible, texts=%v", width, want, tt.Texts())
				}
			}
			if tt.HasText("本会话允许") {
				t.Fatalf("[w=%d] ForceApproval MUST hide 本会话允许, texts=%v", width, tt.Texts())
			}

			warnRect, okW := tt.Find("不可逆操作 · 需手动确认")
			denyRect, okD := tt.Find("拒绝并纠偏")
			approveRect, okA := tt.Find("批准一次")
			if !okW || !okD || !okA {
				t.Fatalf("[w=%d] missing bounding boxes: warn=%v deny=%v approve=%v", width, okW, okD, okA)
			}
			if rectsOverlap(warnRect, denyRect) {
				t.Fatalf("[w=%d] ForceApproval warning collides with 拒绝并纠偏: warn=%+v deny=%+v", width, warnRect, denyRect)
			}
			if rectsOverlap(warnRect, approveRect) {
				t.Fatalf("[w=%d] ForceApproval warning collides with 批准一次: warn=%+v approve=%+v", width, warnRect, approveRect)
			}
			if rectsOverlap(denyRect, approveRect) {
				t.Fatalf("[w=%d] 拒绝并纠偏 collides with 批准一次: deny=%+v approve=%+v", width, denyRect, approveRect)
			}
			if warnRect.Y+warnRect.H > denyRect.Y+1 {
				t.Fatalf("[w=%d] expected 2-row dock with warning strictly above buttons: warn=%+v deny=%+v", width, warnRect, denyRect)
			}
			assertNoUntracked(t, "force approval narrow drawer", tt)
		})
	}
}

// TestScientificNotebookV2_CompactSuggestionThresholdAndNarrowModelChip verifies Fix 3:
//   - At 3%-4% context (even if EventBudgetWarning fired for tool steps!),
//     "建议压缩" MUST NOT appear, and the model picker pill stays readable at 330px.
//   - At >=75% real active context occupancy, "建议压缩" DOES appear cleanly.
func TestScientificNotebookV2_CompactSuggestionThresholdAndNarrowModelChip(t *testing.T) {
	store := NewChatStore()
	store.SetAPIKey("sk-test-compact-threshold")
	store.SelectModel("muse-ember-1.1") // 1,048,576 context window
	// ~3.8% occupancy (40k / 1,048,576) + simulated per-turn tool-step BudgetWarning!
	store.RecordTurnUsage(38000, 0, 2000)
	store.ApplyEvent(control.HarnessEvent{
		Kind:     control.EventBudgetWarning,
		TurnID:   "turn-low-ctx",
		ToolName: "read",
	})

	if store.ShouldSuggestCompact() {
		t.Fatalf("ShouldSuggestCompact() must be false at ~4%% context (frac=%.3f)", store.ContextFraction())
	}

	tt := ui.NewTesterWith(func() {
		RenderChat(store, ChatCallbacks{
			StaticOrb: true,
			OnAttach:  func() {},
		})
	}, 330, 720, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if tt.HasText("建议压缩") {
		t.Fatalf("建议压缩 MUST NOT show at 3%%-4%% context even after EventBudgetWarning, texts=%v", tt.Texts())
	}
	modelRect, ok := tt.Find("切换模型")
	if !ok {
		t.Fatalf("expected 切换模型 pill present at 330px, texts=%v", tt.Texts())
	}
	if modelRect.W < 72 {
		t.Fatalf("model picker pill squeezed too narrow at 330px drawer: rect=%+v", modelRect)
	}

	// Now push real active context occupancy to 76% (~800k / 1,048,576).
	store.ActiveContextTokens.Set(800000)
	tt.Frame()
	if !store.ShouldSuggestCompact() {
		t.Fatalf("ShouldSuggestCompact() must be true at >=75%% context (frac=%.3f)", store.ContextFraction())
	}
	if !tt.HasText("建议压缩") {
		t.Fatalf("expected 建议压缩 visible at 76%% context, texts=%v", tt.Texts())
	}
	assertNoUntracked(t, "compact threshold & narrow model chip", tt)
}

// TestScientificNotebookV2_ZeroEngineeringJargonLeaks verifies Fix 2:
//   - DOOM_LOOP / repeated_validation_error / INVALID_ARGS NEVER appear verbatim in rendered UI.
//   - When a turn finishes cleanly after a transient EventDoomLoopTriggered with
//     an honest assistant reply, EventTurnCompleted clears the red error banner.
func TestScientificNotebookV2_ZeroEngineeringJargonLeaks(t *testing.T) {
	rawDoom := `repeated_validation_error: tool "edit" failed argument validation 3 times consecutively; stop guessing parameters, re-check the exact tool schema or ask the user for clarification`

	store := NewChatStore()
	store.BeginUserTurn("把实验分组修改为 4 组", "turn-jargon-1")
	store.ApplyEvent(control.HarnessEvent{
		Kind:     control.EventToolStarted,
		TurnID:   "turn-jargon-1",
		ToolName: "edit",
		CallID:   "call-edit-1",
	})
	store.ApplyEvent(control.HarnessEvent{
		Kind:     control.EventToolResult,
		TurnID:   "turn-jargon-1",
		ToolName: "edit",
		CallID:   "call-edit-1",
		IsError:  true,
		Error:    `[INVALID_ARGS] missing required field "new_text" | hint: use edits:[{old_text,new_text}]`,
	})
	store.ApplyEvent(control.HarnessEvent{
		Kind:     control.EventDoomLoopTriggered,
		TurnID:   "turn-jargon-1",
		ToolName: "edit",
		Error:    rawDoom,
	})

	tt := ui.NewTesterWith(func() {
		RenderChat(store, ChatCallbacks{StaticOrb: true})
	}, 420, 720, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	joined := strings.Join(tt.Texts(), "\n")
	for _, forbidden := range []string{
		"DOOM_LOOP",
		"repeated_validation_error",
		"INVALID_ARGS",
		"stop guessing parameters",
		"failed argument validation",
	} {
		if strings.Contains(joined, forbidden) {
			t.Fatalf("engineering jargon %q leaked into rendered UI:\n%s", forbidden, joined)
		}
	}
	if !tt.HasText("已暂停重复尝试") {
		t.Fatalf("expected humanized Chinese badge 已暂停重复尝试, texts=%v", tt.Texts())
	}
	if !tt.HasText("工具参数连续未匹配") {
		t.Fatalf("expected humanized Chinese message body, texts=%v", tt.Texts())
	}

	// When forced wrap-up produces a clean assistant reply and EventTurnCompleted fires,
	// the transient doom-loop red banner MUST clear automatically.
	store.ApplyEvent(control.HarnessEvent{
		Kind:   control.EventTextDelta,
		TurnID: "turn-jargon-1",
		Text:   "已暂停自动编辑，请确认目标段落后我再为您更新。",
	})
	store.ApplyEvent(control.HarnessEvent{
		Kind:   control.EventTurnCompleted,
		TurnID: "turn-jargon-1",
	})
	tt.Advance(400 * time.Millisecond)

	if store.LastError.Peek() != nil {
		t.Fatalf("expected transient DOOM_LOOP LastError cleared after clean EventTurnCompleted, got %+v", store.LastError.Peek())
	}
	if tt.HasText("已暂停重复尝试") {
		t.Fatalf("transient error banner should not linger after clean wrap-up completion, texts=%v", tt.Texts())
	}
	assertNoUntracked(t, "zero engineering jargon", tt)
}

// TestScientificNotebookV2_InlineLaTeXAndNarrowDrawerTable verifies Fix 4:
//   - Scientific inline LaTeX converts cleanly to Unicode without raw $ or \times,
//     while preserving prices ($100, $5-$10), shell vars ($HOME), and code spans.
//   - Wide Markdown tables stay constrained cleanly inside a 330px narrow drawer
//     without horizontal overflow or Column 1 washout.
func TestScientificNotebookV2_InlineLaTeXAndNarrowDrawerTable(t *testing.T) {
	unitCases := []struct {
		in   string
		want string
	}{
		{
			in:   `细胞浓度为 $4.10\times10^9$ cells/mL。`,
			want: `细胞浓度为 4.10 × 10⁹ cells/mL。`,
		},
		{
			in:   `凝胶转变温度 $T_{\text{gel}} \approx 31\text{–}33\ ^\circ\text{C}$。`,
			want: `凝胶转变温度 T_gel ≈ 31–33 °C。`,
		},
		{
			in:   `在 $37^\circ\text{C}$ 下加入 $50\ \mu\text{g/mL}$ 溶液（$5.2 \pm 0.3$，$p \leq 0.01$，$n \geq 3$）。`,
			want: `在 37°C 下加入 50 µg/mL 溶液（5.2 ± 0.3，p ≤ 0.01，n ≥ 3）。`,
		},
		{
			in:   `参数 $\alpha, \beta, \Delta$ 与 $R^2 = 0.998$、$\text{cm}^{-1}$、$\text{H}_2\text{O}$、$\text{IC}_{50}$。`,
			want: `参数 α, β, Δ 与 R² = 0.998、cm⁻¹、H₂O、IC₅₀。`,
		},
		// Must NEVER touch prices, shell variables, or code blocks!
		{
			in:   `试剂预算约 $100（区间 $5-$10，单次 ~$0.0042），路径在 $HOME/data，代码 ` + "`$4.10\\times10^9$`" + ` 原样保留。`,
			want: `试剂预算约 $100（区间 $5-$10，单次 ~$0.0042），路径在 $HOME/data，代码 ` + "`$4.10\\times10^9$`" + ` 原样保留。`,
		},
	}
	for _, tc := range unitCases {
		got := formatChatInlineLaTeX(tc.in)
		if got != tc.want {
			t.Errorf("formatChatInlineLaTeX(%q)\n got: %q\nwant: %q", tc.in, got, tc.want)
		}
	}

	// Render inside a real 330px narrow drawer via headless ui.Tester.
	chatMD := strings.Join([]string{
		`初始浓度为 $4.10\times10^9$ cells/mL，凝胶温度 $T_{\text{gel}} \approx 31\text{–}33\ ^\circ\text{C}$，含 $50\ \mu\text{g/mL}$ 缓冲液（$\text{IC}_{50} = 2.4 \pm 0.3\ \mu\text{M}$）。`,
		``,
		`| 组别 | 浓度 | 温度 | 孔数 | 备注说明 |`,
		`| --- | --- | --- | --- | --- |`,
		`| PBS | $0\ \mu\text{g/mL}$ | $37^\circ\text{C}$ | 6 | 阴性对照 |`,
		`| GPV | $4.10\times10^9$ | $31\text{–}33\ ^\circ\text{C}$ | 6 | 水凝胶处理组 |`,
	}, "\n")

	store := NewChatStore()
	store.BeginUserTurn("汇总水凝胶参数", "turn-latex-table")
	store.ApplyEvent(control.HarnessEvent{
		Kind:   control.EventTextDelta,
		TurnID: "turn-latex-table",
		Text:   chatMD,
	})
	store.ApplyEvent(control.HarnessEvent{
		Kind:   control.EventTurnCompleted,
		TurnID: "turn-latex-table",
	})

	tt := ui.NewTesterWith(func() {
		RenderChat(store, ChatCallbacks{StaticOrb: true})
	}, 330, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Advance(500 * time.Millisecond)

	joined := strings.Join(tt.Texts(), "\n")
	for _, want := range []string{"4.10 × 10⁹", "T_gel ≈ 31–33 °C", "50 µg/mL", "IC₅₀ = 2.4 ± 0.3 µM"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected rendered LaTeX %q in chat UI, got:\n%s", want, joined)
		}
	}
	for _, raw := range []string{`\times`, `\text{gel}`, `^\circ`, `$4.10`} {
		if strings.Contains(joined, raw) {
			t.Fatalf("raw LaTeX token %q leaked into chat UI:\n%s", raw, joined)
		}
	}
	if !tt.HasText("组别") || !tt.HasText("PBS") {
		t.Fatalf("expected narrow-drawer table Column 1 visible, texts=%v", tt.Texts())
	}
	// Verify Copy Table button stays within 330px drawer bounds (proving table container did not blow out drawer width).
	copyRect, okCopy := tt.Find("复制表格")
	if !okCopy {
		t.Fatalf("expected 复制表格 button rendered above table")
	}
	if copyRect.X+copyRect.W > 330 {
		t.Fatalf("table container overflowed 330px drawer width: copyRect=%+v", copyRect)
	}
	assertNoUntracked(t, "inline latex & narrow table", tt)
}

// TestScientificNotebookV2_ApprovedToolTraceFlipsToCompleted verifies Fix 5:
// When a ForceApproval tool call (vivarium.attrition) pauses on turn-1 and later
// completes via EventToolResult on resumed turn-2, the original trace item on
// turn-1 transitions cleanly from running/waiting (hollow dot) to StatusCompleted
// (green checkmark ✓), both in unit event projection and live round-trip.
func TestScientificNotebookV2_ApprovedToolTraceFlipsToCompleted(t *testing.T) {
	// 1. Direct cross-turn EventBus projection (turn-1 paused -> turn-2 resumed).
	store := NewChatStore()
	turn1 := store.BeginUserTurn("登记 C-101 减员 1 只", "turn-attr-1")
	store.ApplyEvent(control.HarnessEvent{
		Kind:         control.EventToolStarted,
		TurnID:       "turn-attr-1",
		ToolName:     "act",
		CallID:       "call-attr-1",
		ToolArgsJSON: `{"action":"vivarium.attrition","target":"vivarium://cage/C-101","params":{"count":1}}`,
	})
	store.ApplyEvent(control.HarnessEvent{
		Kind:          control.EventApprovalRequired,
		TurnID:        "turn-attr-1",
		ToolName:      "act",
		InterruptID:   "int-attr-1",
		URI:           "vivarium://cage/C-101",
		ForceApproval: true,
		DiffPreview:   "将从 C-101 减员 1 只雄鼠",
	})
	actsBefore := turn1.Activities.Peek()
	if len(actsBefore) != 1 || (actsBefore[0].Status != agent.StatusWaiting && actsBefore[0].Status != agent.StatusRunning) {
		t.Fatalf("expected pending/waiting activity before approval, got %+v", actsBefore)
	}

	// Simulate RespondApproval resuming under a brand-new TurnID ("turn-attr-2").
	store.ApplyEvent(control.HarnessEvent{
		Kind:        control.EventApprovalResolved,
		TurnID:      "turn-attr-1",
		InterruptID: "int-attr-1",
		Approved:    true,
	})
	store.ApplyEvent(control.HarnessEvent{
		Kind:   control.EventTurnStarted,
		TurnID: "turn-attr-2",
	})
	store.ApplyEvent(control.HarnessEvent{
		Kind:         control.EventToolResult,
		TurnID:       "turn-attr-2",
		ToolName:     "act",
		CallID:       "call-attr-1",
		ToolCallID:   "call-attr-1",
		ToolArgsJSON: `{"action":"vivarium.attrition","target":"vivarium://cage/C-101","params":{"count":1}}`,
		DurationMs:   45,
		ToolOutput:   `{"ok":true}`,
	})
	store.ApplyEvent(control.HarnessEvent{
		Kind:   control.EventTextDelta,
		TurnID: "turn-attr-2",
		Text:   "已完成 C-101 减员登记。",
	})
	store.ApplyEvent(control.HarnessEvent{
		Kind:   control.EventTurnCompleted,
		TurnID: "turn-attr-2",
	})

	actsAfter := turn1.Activities.Peek()
	if len(actsAfter) != 1 || actsAfter[0].Status != agent.StatusCompleted {
		t.Fatalf("approved ForceApproval activity on turn-1 MUST flip to StatusCompleted (not stay hollow running/waiting!), got %+v", actsAfter)
	}
	// Expand turn-1 work fold and verify rendered glyph/header reflects completed state.
	turn1.Expanded.Set(true)
	tt := ui.NewTesterWith(func() {
		RenderChat(store, ChatCallbacks{StaticOrb: true})
	}, 420, 720, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if tt.HasText("执行中 · 记录动物减员") {
		t.Fatalf("WorkFold header MUST NOT stay stuck on 执行中 after approval completes, texts=%v", tt.Texts())
	}
	if !tt.HasText("记录动物减员") {
		t.Fatalf("expected 记录动物减员 timeline row visible, texts=%v", tt.Texts())
	}

	// 2. LiveController full round-trip check: zero activities left in StatusRunning/StatusWaiting.
	var callMu sync.Mutex
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callMu.Lock()
		calls++
		cur := calls
		callMu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		if cur == 1 {
			chunk1 := map[string]any{
				"id": "cmpl-trace-1",
				"choices": []map[string]any{{
					"index": 0,
					"delta": map[string]any{
						"role": "assistant",
						"tool_calls": []map[string]any{{
							"index": 0,
							"id":    "call-attr-rt-1",
							"type":  "function",
							"function": map[string]any{
								"name":      "act",
								"arguments": `{"action":"vivarium.attrition","target":"vivarium://cage/C-101","params":{"count":1,"reason":"IACUC"}}`,
							},
						}},
					},
					"finish_reason": "tool_calls",
				}},
			}
			b, _ := json.Marshal(chunk1)
			_, _ = w.Write([]byte("data: " + string(b) + "\n\ndata: [DONE]\n\n"))
			return
		}
		chunk2 := map[string]any{
			"id": "cmpl-trace-2",
			"choices": []map[string]any{{
				"index":         0,
				"delta":         map[string]any{"role": "assistant", "content": "已登记 C-101 减员 1 只。"},
				"finish_reason": "stop",
			}},
		}
		b, _ := json.Marshal(chunk2)
		_, _ = w.Write([]byte("data: " + string(b) + "\n\ndata: [DONE]\n\n"))
	}))
	defer srv.Close()

	liveStore := NewChatStore()
	st := DefaultSettings()
	st.BaseURL = srv.URL
	st.ModelID = "test-model"
	st.Dialect = asternous.DialectOpenAI
	liveStore.Settings.Set(st)
	liveStore.SetAPIKey("sk-test-trace-dot")

	var uiMu sync.Mutex
	postFn := func(fn func()) {
		uiMu.Lock()
		defer uiMu.Unlock()
		fn()
	}
	ws := &fakeForceActHost{}
	ctrl := NewLiveController(liveStore, ControllerConfig{
		VaultRoot: t.TempDir(),
		SessionID: "sess-trace-dot",
		DocID:     "exp-trace",
		Host:      &asternous.Host{Workspace: ws},
		PostFn:    postFn,
	})
	defer ctrl.Close()

	ctrl.Send("登记 C-101 减员", nil)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var ready bool
		postFn(func() { ready = liveStore.HasPendingApproval() && !liveStore.Streaming.Peek() })
		if ready {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	pend := ctrl.session().PendingApproval()
	if pend == nil {
		t.Fatal("expected pending approval on live round-trip")
	}
	ctrl.RespondApprovalWithAnswer(pend.InterruptID, true, "")
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var streaming bool
		postFn(func() { streaming = liveStore.Streaming.Peek() })
		ws.mu.Lock()
		committed := len(ws.committed)
		ws.mu.Unlock()
		if !streaming && ctrl.session().PendingApproval() == nil && committed == 1 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	_ = ctrl.Close()

	var totalActTools int
	for _, tm := range liveStore.Turns.Peek() {
		if tm == nil || tm.Mine {
			continue
		}
		for _, a := range tm.Activities.Peek() {
			if a.ToolName == "act" {
				totalActTools++
				if a.Status != agent.StatusCompleted {
					t.Fatalf("live round-trip act activity stayed %v (want StatusCompleted): %+v", a.Status, a)
				}
			}
		}
	}
	if totalActTools == 0 {
		t.Fatal("expected at least one completed act activity in live round-trip")
	}
	_ = context.Background()
}
