package ui

import (
	"context"
	"encoding/json"
	"image"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	asternous "github.com/LLLin000/AsterNous"
	"github.com/LLLin000/AsterNous/pkg/control"
	"github.com/LLLin000/AsterNous/pkg/host"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

func regionLumaSpread(img image.Image, r ui.Rect) int {
	if img == nil || r.W <= 0 || r.H <= 0 {
		return 0
	}
	ib := img.Bounds()
	x0 := max(ib.Min.X, int(r.X))
	y0 := max(ib.Min.Y, int(r.Y))
	x1 := min(ib.Max.X, int(r.X+r.W))
	y1 := min(ib.Max.Y, int(r.Y+r.H))
	if x0 >= x1 || y0 >= y1 {
		return 0
	}
	minLuma := 255
	maxLuma := 0
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			cr, cg, cb, _ := img.At(x, y).RGBA()
			luma := int((299*(cr>>8) + 587*(cg>>8) + 114*(cb>>8)) / 1000)
			if luma < minLuma {
				minLuma = luma
			}
			if luma > maxLuma {
				maxLuma = luma
			}
		}
	}
	if maxLuma < minLuma {
		return 0
	}
	return maxLuma - minLuma
}

// TestZhouChen_MarkdownTableNoLeftEdgeFadeAtRest verifies Fix 1:
//   - markdownTableFadeVisibility hides left fade whenever scrollX <= 1 (including scrollX == 0)
//     and hides both fades whenever maxX <= 1 (non-overflowing table).
//   - Real headless MyGo render of both narrow and overflowing chat Markdown tables
//     at scrollX == 0 renders Column 1 ("试剂"/"笼号") with full contrast and ZERO
//     left-edge scrim washout in both light and dark themes.
func TestZhouChen_MarkdownTableNoLeftEdgeFadeAtRest(t *testing.T) {
	cases := []struct {
		name      string
		scrollX   float32
		maxX      float32
		wantLeft  bool
		wantRight bool
	}{
		{"no_overflow_at_rest", 0, 0, false, false},
		{"no_overflow_subpixel", 0, 0.8, false, false},
		{"overflow_at_rest", 0, 240, false, true},
		{"overflow_within_1px", 0.9, 240, false, true},
		{"overflow_scrolled_mid", 60, 240, true, true},
		{"overflow_at_right_end", 240, 240, true, false},
		{"overflow_near_right_end", 239.5, 240, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotLeft, gotRight := markdownTableFadeVisibility(tc.scrollX, tc.maxX)
			if gotLeft != tc.wantLeft || gotRight != tc.wantRight {
				t.Fatalf("markdownTableFadeVisibility(%v, %v) = (%v, %v), want (%v, %v)",
					tc.scrollX, tc.maxX, gotLeft, gotRight, tc.wantLeft, tc.wantRight)
			}
		})
	}

	tableMD := strings.Join([]string{
		"以下是试剂与动物房汇总：",
		"",
		"| 试剂 | 编号 | 供应商 |",
		"| --- | --- | --- |",
		"| GelMA | PN-001 | EFL |",
		"| 万古霉素 | PN-003 | Sigma |",
		"",
		"| 笼号 | 品系 | 实验分组 | 性别 | 周龄 | 体重(g) | 备注说明 |",
		"| --- | --- | --- | --- | --- | --- | --- |",
		"| C-101 | C57BL/6J | PBS 对照组 | 雄性 | 8 wk | 23.4 | Day 1 硅胶环固定完成 |",
		"| C-102 | C57BL/6J | GPV 水凝胶组 | 雄性 | 8 wk | 23.8 | 创面愈合状态良好 |",
	}, "\n")

	for _, dark := range []bool{false, true} {
		modeName := "light"
		if dark {
			modeName = "dark"
		}
		t.Run(modeName, func(t *testing.T) {
			store := NewChatStore()
			store.BeginUserTurn("汇总试剂与笼位表", "turn-tbl-"+modeName)
			store.ApplyEvent(control.HarnessEvent{
				Kind:   control.EventTextDelta,
				TurnID: "turn-tbl-" + modeName,
				Text:   tableMD,
			})
			store.ApplyEvent(control.HarnessEvent{
				Kind:   control.EventTurnCompleted,
				TurnID: "turn-tbl-" + modeName,
			})

			tt := ui.NewTesterWith(func() {
				RenderChat(store, ChatCallbacks{StaticOrb: true})
			}, 640, 760, ui.TesterOptions{Dark: dark})
			tt.Advance(400 * time.Millisecond)

			for _, col1 := range []string{"试剂", "GelMA", "笼号", "C-101"} {
				if !tt.HasText(col1) {
					t.Fatalf("[%s] missing Column 1 text %q in rendered Markdown table, texts=%v", modeName, col1, tt.Texts())
				}
			}

			img := tt.Image()
			if img == nil {
				t.Fatalf("[%s] Image() returned nil", modeName)
			}

			// Verify Column 1 pixel contrast on BOTH the compact table ("试剂" vs "编号")
			// and the wide overflowing table ("笼号" vs "品系"): zero left-edge scrim washout!
			for _, pair := range [][2]string{{"试剂", "编号"}, {"笼号", "品系"}} {
				r1, ok1 := tt.Find(pair[0])
				r2, ok2 := tt.Find(pair[1])
				if !ok1 || !ok2 {
					t.Fatalf("[%s] expected bounding boxes for %q and %q (ok1=%v ok2=%v)", modeName, pair[0], pair[1], ok1, ok2)
				}
				c1 := regionLumaSpread(img, r1)
				c2 := regionLumaSpread(img, r2)
				if c1 < 25 {
					t.Fatalf("[%s] Column 1 (%q) contrast too low (%d); left-edge fade scrim is washing out Column 1", modeName, pair[0], c1)
				}
				if c2 > 0 && c1*100 < c2*75 {
					t.Fatalf("[%s] Column 1 (%q) contrast (%d) washed out vs Column 2 (%q, %d)", modeName, pair[0], c1, pair[1], c2)
				}
			}
		})
	}
}

// TestZhouChen_ForceApprovalClearsOnResolveTurnCompleteAndReload verifies Fix 2:
//  1. Live EventApprovalResolved immediately clears ForceApproval banner and prevents
//     late EventApprovalRequired / HydratePending from resurrecting it.
//  2. EventTurnCompleted on a subsequent resumed turn clears any lingering approval
//     banner left on an earlier turn.
//  3. User clicking "批准一次" / "拒绝并纠偏" clears the banner immediately.
//  4. LoadEntries marks persisted approval_decision interrupt IDs as resolved so
//     subsequent HydratePending calls NEVER resurface a stale ForceApproval banner.
func TestZhouChen_ForceApprovalClearsOnResolveTurnCompleteAndReload(t *testing.T) {
	// 1. Live EventApprovalResolved + late EventApprovalRequired/HydratePending guard
	store := NewChatStore()
	store.BeginUserTurn("登记 C-101-M5 安乐死减员", "turn-q3-1")
	store.ApplyEvent(control.HarnessEvent{
		Kind:          control.EventApprovalRequired,
		TurnID:        "turn-q3-1",
		ToolName:      "act",
		InterruptID:   "int-2",
		URI:           "vivarium://cage/C-101",
		ForceApproval: true,
		DiffPreview:   "将从 C-101 减员 1 只雄鼠",
	})
	tt := ui.NewTesterWith(func() {
		RenderChat(store, ChatCallbacks{StaticOrb: true})
	}, 900, 680, ui.TesterOptions{})
	tt.Frame()
	if !store.HasPendingApproval() || !tt.HasText("不可逆操作 · 需手动确认") {
		t.Fatalf("expected ForceApproval banner visible before resolution, has=%v texts=%v", store.HasPendingApproval(), tt.Texts())
	}

	// Simulate backend resolving int-2 and finishing reply on a NEW turn ID.
	store.ApplyEvent(control.HarnessEvent{
		Kind:        control.EventApprovalResolved,
		TurnID:      "turn-q3-1",
		InterruptID: "int-2",
		Approved:    true,
	})
	store.ApplyEvent(control.HarnessEvent{
		Kind:   control.EventTextDelta,
		TurnID: "turn-q3-resumed",
		Text:   "已完成 C-101 减员记录（5→4）。",
	})
	store.ApplyEvent(control.HarnessEvent{
		Kind:   control.EventTurnCompleted,
		TurnID: "turn-q3-resumed",
	})
	tt.Frame()
	if store.HasPendingApproval() {
		t.Fatal("expected HasPendingApproval() == false after EventApprovalResolved + EventTurnCompleted")
	}
	if tt.HasText("不可逆操作 · 需手动确认") {
		t.Fatalf("stale ForceApproval banner must NOT linger after approval, texts=%v", tt.Texts())
	}

	// Late duplicate EventApprovalRequired or HydratePending for int-2 MUST NOT resurrect it.
	store.ApplyEvent(control.HarnessEvent{
		Kind:          control.EventApprovalRequired,
		TurnID:        "turn-q3-1",
		InterruptID:   "int-2",
		URI:           "vivarium://cage/C-101",
		ForceApproval: true,
	})
	store.HydratePending(&asternous.ApprovalReq{
		InterruptID:   "int-2",
		URI:           "vivarium://cage/C-101",
		ForceApproval: true,
	})
	tt.Frame()
	if store.HasPendingApproval() || tt.HasText("不可逆操作 · 需手动确认") {
		t.Fatal("late EventApprovalRequired/HydratePending must NEVER resurrect resolved int-2")
	}

	// 2. Even without EventApprovalResolved, EventTurnCompleted clears stale prior-turn approval.
	storeTC := NewChatStore()
	storeTC.BeginUserTurn("登记减员", "turn-a")
	storeTC.ApplyEvent(control.HarnessEvent{
		Kind:          control.EventApprovalRequired,
		TurnID:        "turn-a",
		InterruptID:   "int-99",
		URI:           "vivarium://cage/C-101",
		ForceApproval: true,
	})
	if !storeTC.HasPendingApproval() {
		t.Fatal("expected pending approval on turn-a")
	}
	storeTC.ApplyEvent(control.HarnessEvent{
		Kind:   control.EventTurnCompleted,
		TurnID: "turn-b",
	})
	if storeTC.HasPendingApproval() {
		t.Fatal("expected EventTurnCompleted to clear stale pending approval on turn-a")
	}

	// 3. Reload via LoadEntries checks approval_decision entries and never resurfaces resolved approval.
	approved := true
	reloaded := NewChatStore()
	reloaded.LoadEntries([]tx.SessionEntry{
		{ID: "e1", Kind: "user", Role: "user", Content: "登记 C-101 减员"},
		{ID: "e2", Kind: "assistant", Role: "assistant", Content: "", ToolCalls: []tx.ToolCallRecord{{ID: "c1", Name: "act", Arguments: `{}`}}},
		{ID: "e3", Kind: "approval_decision", Role: "user", ToolName: "act", Approved: &approved, Content: "approval=true tool=act interrupt=int-2"},
		{ID: "e4", Kind: "tool", Role: "tool", ToolCallID: "c1", ToolName: "act", Content: `{"ok":true}`},
		{ID: "e5", Kind: "assistant", Role: "assistant", Content: "已完成减员登记。"},
	})
	if !reloaded.IsApprovalResolved("int-2") {
		t.Fatal("LoadEntries must mark interrupt=int-2 resolved from approval_decision")
	}
	reloaded.HydratePending(&asternous.ApprovalReq{
		InterruptID:   "int-2",
		URI:           "vivarium://cage/C-101",
		ForceApproval: true,
		DiffPreview:   "stale pending",
	})
	if reloaded.HasPendingApproval() {
		t.Fatal("LoadEntries + HydratePending must NEVER resurface resolved ForceApproval int-2")
	}

	// 4. Denying a ForceApproval via UI button clears the banner immediately.
	denyStore := NewChatStore()
	denyStore.BeginUserTurn("删除试剂", "turn-deny")
	denyStore.ApplyEvent(control.HarnessEvent{
		Kind:          control.EventApprovalRequired,
		TurnID:        "turn-deny",
		InterruptID:   "int-deny-1",
		URI:           "pantry://item/PN-001",
		ForceApproval: true,
	})
	denyStore.SetApprovalArmedAt("int-deny-1", time.Now().Add(-time.Second))
	var denied bool
	ttDeny := ui.NewTesterWith(func() {
		RenderChat(denyStore, ChatCallbacks{
			StaticOrb: true,
			OnApprove: func(id string, ok bool) {
				if id == "int-deny-1" && !ok {
					denied = true
				}
			},
		})
	}, 900, 680, ui.TesterOptions{})
	ttDeny.Frame()
	if !ttDeny.HasText("不可逆操作 · 需手动确认") {
		t.Fatal("expected ForceApproval banner before deny click")
	}
	if err := ttDeny.Click("拒绝并纠偏"); err != nil {
		t.Fatalf("click 拒绝并纠偏 failed: %v", err)
	}
	ttDeny.Frame()
	if !denied || denyStore.HasPendingApproval() || ttDeny.HasText("不可逆操作 · 需手动确认") {
		t.Fatalf("expected ForceApproval banner cleared after deny click (denied=%v hasPending=%v)", denied, denyStore.HasPendingApproval())
	}
}

type fakeForceActHost struct {
	mu        sync.Mutex
	committed []string
}

func (f *fakeForceActHost) ReadWorkspace(_ string, _ string, _, _ int) (string, error) {
	return `{"ok":true}`, nil
}

func (f *fakeForceActHost) PrepareWorkspaceAction(_ context.Context, req host.ActionRequest) (*host.WorkspaceEditPrepared, error) {
	return &host.WorkspaceEditPrepared{
		Action:          req.Action,
		Target:          req.Target,
		Summary:         "irreversible " + req.Action,
		DiffPreview:     "将执行 " + req.Action,
		RequireApproval: true,
	}, nil
}

func (f *fakeForceActHost) CommitWorkspaceAction(_ context.Context, prepared *host.WorkspaceEditPrepared) (*host.WorkspaceEditResult, error) {
	f.mu.Lock()
	f.committed = append(f.committed, prepared.Action)
	f.mu.Unlock()
	return &host.WorkspaceEditResult{OK: true, Action: prepared.Action, Target: prepared.Target}, nil
}

// TestZhouChen_LiveControllerForceApprovalFullRoundTrip verifies the full live
// LiveController -> Session -> EventBus -> ChatStore -> UI render -> reload loop
// for ForceApproval (`vivarium.attrition`), proving zero lingering banner and
// deleted `.pending.json`.
func TestZhouChen_LiveControllerForceApprovalFullRoundTrip(t *testing.T) {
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
				"id": "cmpl-1",
				"choices": []map[string]any{{
					"index": 0,
					"delta": map[string]any{
						"role": "assistant",
						"tool_calls": []map[string]any{{
							"index": 0,
							"id":    "call-attr-live",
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
			"id": "cmpl-2",
			"choices": []map[string]any{{
				"index":         0,
				"delta":         map[string]any{"role": "assistant", "content": "已按 IACUC 规范完成 C-101 减员登记。"},
				"finish_reason": "stop",
			}},
		}
		b, _ := json.Marshal(chunk2)
		_, _ = w.Write([]byte("data: " + string(b) + "\n\ndata: [DONE]\n\n"))
	}))
	defer srv.Close()

	tmp := t.TempDir()
	ws := &fakeForceActHost{}
	store := NewChatStore()
	st := DefaultSettings()
	st.BaseURL = srv.URL
	st.ModelID = "test-model"
	st.Dialect = asternous.DialectOpenAI
	store.Settings.Set(st)
	store.SetAPIKey("sk-test-force")

	var uiMu sync.Mutex
	postFn := func(fn func()) {
		uiMu.Lock()
		defer uiMu.Unlock()
		fn()
	}

	ctrl := NewLiveController(store, ControllerConfig{
		VaultRoot: tmp,
		SessionID: "sess-live-force",
		DocID:     "exp-q3",
		Host:      &asternous.Host{Workspace: ws},
		PostFn:    postFn,
	})
	defer ctrl.Close()

	ctrl.Send("登记 C-101 减员 1 只", nil)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var ready bool
		postFn(func() {
			ready = store.HasPendingApproval() && !store.Streaming.Peek()
		})
		if ready {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	var hasPending bool
	postFn(func() { hasPending = store.HasPendingApproval() })
	if !hasPending {
		t.Fatal("expected pending ForceApproval after turn 1")
	}
	pend := ctrl.session().PendingApproval()
	if pend == nil || !pend.ForceApproval {
		t.Fatalf("expected session ForceApproval, got %+v", pend)
	}

	// Approve via LiveController and wait for completion.
	ctrl.RespondApprovalWithAnswer(pend.InterruptID, true, "")
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var streaming bool
		postFn(func() { streaming = store.Streaming.Peek() })
		if !streaming && ctrl.session().PendingApproval() == nil {
			ws.mu.Lock()
			n := len(ws.committed)
			ws.mu.Unlock()
			if n == 1 {
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	// Close controller cleanly so all background goroutines & EventBus pumps settle.
	_ = ctrl.Close()

	postFn(func() { hasPending = store.HasPendingApproval() })
	if hasPending {
		t.Fatal("ForceApproval banner MUST be cleared after RespondApprovalWithAnswer completes")
	}
	pendPath := filepath.Join(tmp, ".asterlab", "sessions", "sess-live-force.pending.json")
	if _, err := os.Stat(pendPath); !os.IsNotExist(err) {
		t.Fatalf("expected .pending.json deleted, stat err=%v", err)
	}

	// Render the chat UI and verify zero ForceApproval banner text remains.
	tt := ui.NewTesterWith(func() {
		RenderChat(store, ChatCallbacks{StaticOrb: true})
	}, 900, 680, ui.TesterOptions{})
	tt.Frame()
	if tt.HasText("不可逆操作 · 需手动确认") {
		t.Fatalf("ForceApproval banner still rendered after completion, texts=%v", tt.Texts())
	}

	// Reload into a brand-new ChatStore via SwitchSessionReload and verify still zero pending banner.
	store2 := NewChatStore()
	if err := store2.SwitchSessionReload(tmp, "sess-live-force"); err != nil {
		t.Fatalf("SwitchSessionReload: %v", err)
	}
	if store2.HasPendingApproval() {
		t.Fatal("reloaded ChatStore must have zero pending approvals")
	}
	// Even if a stale ApprovalReq is passed to HydratePending, it must be rejected.
	store2.HydratePending(pend)
	if store2.HasPendingApproval() {
		t.Fatal("reloaded ChatStore must reject stale HydratePending for already-approved interrupt")
	}
}
