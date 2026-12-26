package ui

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/LLLin000/AsterUI/agent"
	"github.com/egoist/mygo/ui"

	asternous "github.com/LLLin000/AsterNous"
	"github.com/LLLin000/AsterNous/pkg/control"
	"github.com/LLLin000/AsterNous/pkg/model"
	"github.com/LLLin000/AsterNous/pkg/runtime"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

// TestAudit106_P0_1_LiveTurnSingleAssistantBubbleAndCleanEntryID verifies:
//   - LiveController.Send + EventBus produces exactly [user, single assistant]
//     with zero phantom duplicate assistant bubble.
//   - EventTurnStarted stamps UserEntryID only (assistant EntryID remains "" until
//     assistant entry persists on EventTurnCompleted / EventTurnCancelled).
//   - Cancel and error paths never duplicate "已停止生成" or error banners when
//     both EventBus and finishTurn execute.
func TestAudit106_P0_1_LiveTurnSingleAssistantBubbleAndCleanEntryID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		chunk1 := `{"id":"c1","object":"chat.completion.chunk","model":"mock-model","choices":[{"index":0,"delta":{"role":"assistant","content":"配液方案已完成校验。"}}]}`
		chunk2 := `{"id":"c1","object":"chat.completion.chunk","model":"mock-model","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`
		_, _ = io.WriteString(w, "data: "+chunk1+"\n\n")
		_, _ = io.WriteString(w, "data: "+chunk2+"\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	}))
	defer srv.Close()

	vault := t.TempDir()
	store := NewChatStore()
	store.SetAPIKey("sk-audit106-test")
	st := store.Settings.Peek()
	st.Dialect = model.DialectOpenAI
	st.BaseURL = srv.URL
	st.ModelID = "mock-model"
	store.Settings.Set(st)

	ctrl := NewLiveController(store, ControllerConfig{
		VaultRoot: vault,
		SessionID: "sess-live-single",
	})
	defer ctrl.Close()

	// Pre-open session so we can also inspect raw EventTurnStarted on the EventBus.
	if err := ctrl.ApplySettings(context.Background(), st); err != nil {
		t.Fatalf("ApplySettings failed: %v", err)
	}
	sess := ctrl.session()
	if sess == nil {
		t.Fatal("expected live session")
	}
	busCh, unsub := sess.Harness.Bus.Subscribe(64)
	defer unsub()

	var startedEvMu sync.Mutex
	var startedEvs []control.HarnessEvent
	doneWatch := make(chan struct{})
	go func() {
		defer close(doneWatch)
		for ev := range busCh {
			if ev.Kind == control.EventTurnStarted {
				startedEvMu.Lock()
				startedEvs = append(startedEvs, ev)
				startedEvMu.Unlock()
			}
			if ev.Kind == control.EventTurnCompleted {
				return
			}
		}
	}()

	ctrl.Send("请核对 PBS 稀释比例", nil)
	ctrl.Wait()
	select {
	case <-doneWatch:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for EventTurnCompleted")
	}

	// Wait briefly for BindBus goroutine to finish delivering EventTurnCompleted.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		turns := store.Turns.Peek()
		if len(turns) == 2 && strings.Contains(turns[1].Text.Peek(), "配液方案已完成校验") && turns[1].Done.Peek() {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	turns := store.Turns.Peek()
	if len(turns) != 2 {
		ids := make([]string, 0, len(turns))
		for _, tm := range turns {
			ids = append(ids, tm.ID)
		}
		t.Fatalf("expected exactly 2 turns [user, single assistant], got %d: %v", len(turns), ids)
	}
	if !turns[0].Mine || turns[1].Mine {
		t.Fatalf("expected [user, assistant], got Mine=[%v, %v]", turns[0].Mine, turns[1].Mine)
	}
	if !strings.Contains(turns[1].Text.Peek(), "配液方案已完成校验") {
		t.Fatalf("expected assistant reply on reused bubble, got %q", turns[1].Text.Peek())
	}

	startedEvMu.Lock()
	gotStarted := append([]control.HarnessEvent(nil), startedEvs...)
	startedEvMu.Unlock()
	if len(gotStarted) != 1 {
		t.Fatalf("expected 1 EventTurnStarted, got %d", len(gotStarted))
	}
	if gotStarted[0].EntryID != "" {
		t.Fatalf("EventTurnStarted must leave EntryID empty until assistant persists, got %q", gotStarted[0].EntryID)
	}
	if gotStarted[0].UserEntryID == "" {
		t.Fatal("EventTurnStarted must populate UserEntryID")
	}

	userExt := store.TurnExtOf(turns[0].ID)
	asstExt := store.TurnExtOf(turns[1].ID)
	if userExt.EntryID == "" || asstExt.EntryID == "" {
		t.Fatalf("expected persisted EntryIDs on both turns, got user=%q asst=%q", userExt.EntryID, asstExt.EntryID)
	}
	if userExt.EntryID == asstExt.EntryID {
		t.Fatalf("assistant EntryID must NOT equal user EntryID (%q)", userExt.EntryID)
	}

	// Verify cancel & error never create duplicate phantom turns or duplicate "已停止生成".
	cancelStore := NewChatStore()
	cancelCtrl := NewLiveController(cancelStore, ControllerConfig{VaultRoot: vault, SessionID: "sess-cancel-check"})
	defer cancelCtrl.Close()

	asst := cancelStore.BeginUserTurn("中断测试", "")
	cancelStore.ApplyEvent(control.HarnessEvent{
		Kind:        control.EventTurnStarted,
		TurnID:      "turn-cancel-1",
		UserEntryID: "u-entry-1",
	})
	if len(cancelStore.Turns.Peek()) != 2 {
		t.Fatalf("expected placeholder re-keyed in place, got %d turns", len(cancelStore.Turns.Peek()))
	}
	if asst.ID != "turn-cancel-1" {
		t.Fatalf("expected placeholder asst.ID re-keyed to turn-cancel-1, got %q", asst.ID)
	}
	if cancelStore.TurnExtOf("turn-cancel-1").EntryID != "" {
		t.Fatalf("assistant EntryID should stay empty on EventTurnStarted, got %q", cancelStore.TurnExtOf("turn-cancel-1").EntryID)
	}
	cancelStore.ApplyEvent(control.HarnessEvent{
		Kind:        control.EventTurnCancelled,
		TurnID:      "turn-cancel-1",
		UserEntryID: "u-entry-1",
		Cancelled:   true,
	})
	cancelCtrl.finishTurn(asst, nil, &asternous.TurnResult{
		TurnID:       "turn-cancel-1",
		FinishReason: "cancelled",
	}, context.Canceled, "中断测试")

	if len(cancelStore.Turns.Peek()) != 2 {
		t.Fatalf("expected 2 turns after cancel + finishTurn, got %d", len(cancelStore.Turns.Peek()))
	}
	tt := ui.NewTesterWith(func() {
		RenderChat(cancelStore, ChatCallbacks{StaticOrb: true})
	}, 900, 640, ui.TesterOptions{})
	tt.Advance(200 * time.Millisecond)
	cancelCount := 0
	for _, txt := range tt.Texts() {
		if txt == "已停止生成" {
			cancelCount++
		}
	}
	if cancelCount != 1 {
		t.Fatalf("expected exactly 1 '已停止生成' label, got %d (texts=%v)", cancelCount, tt.Texts())
	}

	// Verify EventError + finishTurn produces single assistant turn and no duplicate error turn.
	errStore := NewChatStore()
	errCtrl := NewLiveController(errStore, ControllerConfig{VaultRoot: vault, SessionID: "sess-err-check"})
	defer errCtrl.Close()

	errAsst := errStore.BeginUserTurn("异常测试", "")
	errStore.ApplyEvent(control.HarnessEvent{
		Kind:   control.EventTurnStarted,
		TurnID: "turn-err-1",
	})
	errStore.ApplyEvent(control.HarnessEvent{
		Kind:   control.EventError,
		TurnID: "turn-err-1",
		Error:  "upstream 503",
	})
	errCtrl.finishTurn(errAsst, nil, &asternous.TurnResult{TurnID: "turn-err-1"}, errors.New("upstream 503"), "异常测试")
	if len(errStore.Turns.Peek()) != 2 {
		t.Fatalf("expected 2 turns after error + finishTurn, got %d", len(errStore.Turns.Peek()))
	}
	if errAsst.Status.Peek() != agent.StatusFailed || errAsst.Error.Peek() != "upstream 503" {
		t.Fatalf("expected failed status and error on single bubble, got status=%v err=%q", errAsst.Status.Peek(), errAsst.Error.Peek())
	}
}

// TestAudit106_P0_2_SessionManagerPreservesHostHooks verifies that creating a 2nd
// SessionManager tab (and calling NewLiveController on a store with pre-set host
// hooks) never wipes OnQueryReferences or OnOpenMediaArtifact.
func TestAudit106_P0_2_SessionManagerPreservesHostHooks(t *testing.T) {
	vault := t.TempDir()

	// 1. Direct NewLiveController preserves pre-populated optional hooks.
	directStore := NewChatStore()
	var refHits, mediaHits atomic.Int32
	directStore.Hooks.OnQueryReferences = func(scope, query string) []ReferenceCandidate {
		refHits.Add(1)
		return []ReferenceCandidate{{Kind: "vault", Label: "demo.asterml", URI: "vault://demo.asterml"}}
	}
	directStore.Hooks.OnOpenMediaArtifact = func(path string) {
		mediaHits.Add(1)
	}
	directCtrl := NewLiveController(directStore, ControllerConfig{VaultRoot: vault, SessionID: "direct-1"})
	defer directCtrl.Close()

	if directStore.Hooks.OnQueryReferences == nil || directStore.Hooks.OnOpenMediaArtifact == nil {
		t.Fatal("NewLiveController wiped pre-populated OnQueryReferences/OnOpenMediaArtifact")
	}
	_ = directStore.Hooks.OnQueryReferences("vault", "demo")
	directStore.Hooks.OnOpenMediaArtifact("/tmp/plot.png")
	if refHits.Load() != 1 || mediaHits.Load() != 1 {
		t.Fatalf("expected direct hooks invoked once each, got ref=%d media=%d", refHits.Load(), mediaHits.Load())
	}

	// 2. SessionManager 2nd tab & reopened tab retain host hooks.
	mgr := NewSessionManager(ControllerConfig{VaultRoot: vault, SessionID: "sess-1"})
	defer mgr.CloseAll()

	first := mgr.ActiveStore()
	first.Hooks.OnQueryReferences = func(scope, query string) []ReferenceCandidate {
		refHits.Add(1)
		return []ReferenceCandidate{{Kind: "pantry", Label: "PBS", URI: "pantry://pbs"}}
	}
	first.Hooks.OnOpenMediaArtifact = func(path string) {
		mediaHits.Add(1)
	}

	tab2 := mgr.NewSessionTab()
	if tab2 == nil || tab2.Store == nil {
		t.Fatal("expected 2nd SessionManager tab")
	}
	if tab2.Store.Hooks.OnQueryReferences == nil {
		t.Fatal("2nd SessionManager tab lost Hooks.OnQueryReferences")
	}
	if tab2.Store.Hooks.OnOpenMediaArtifact == nil {
		t.Fatal("2nd SessionManager tab lost Hooks.OnOpenMediaArtifact")
	}
	cands := tab2.Store.Hooks.OnQueryReferences("pantry", "PBS")
	tab2.Store.Hooks.OnOpenMediaArtifact("/tmp/fig2.png")
	if len(cands) != 1 || cands[0].URI != "pantry://pbs" {
		t.Fatalf("unexpected candidates from 2nd tab hook: %+v", cands)
	}
	if refHits.Load() != 2 || mediaHits.Load() != 2 {
		t.Fatalf("expected 2nd tab hooks invoked, got ref=%d media=%d", refHits.Load(), mediaHits.Load())
	}
}

// TestAudit106_P0_3_ReopenedSessionOfflineTreeOperations verifies that a reopened
// SessionManager session (with ctrl.sess == nil and no API key) still executes
// ListBranches, Branch, Rewind, and ClearHistory directly on persisted JSONL,
// and CompactNowWithFocus/Handoff attempt ensureSession() instead of returning
// "当前无活跃会话".
func TestAudit106_P0_3_ReopenedSessionOfflineTreeOperations(t *testing.T) {
	vault := t.TempDir()
	const sid = "sess-reopened-tree"

	tree, err := tx.OpenSessionTree(vault, sid)
	if err != nil {
		t.Fatalf("OpenSessionTree: %v", err)
	}
	u1, err := tree.Append(tx.SessionEntry{Kind: "user", Role: "user", Content: "第一轮问题", DisplayText: "第一轮问题"})
	if err != nil {
		t.Fatalf("append u1: %v", err)
	}
	a1, err := tree.Append(tx.SessionEntry{Kind: "assistant", Role: "assistant", Content: "第一轮回答"})
	if err != nil {
		t.Fatalf("append a1: %v", err)
	}
	if _, err := tree.Append(tx.SessionEntry{Kind: "user", Role: "user", Content: "第二轮问题", DisplayText: "第二轮问题"}); err != nil {
		t.Fatalf("append u2: %v", err)
	}
	if _, err := tree.Append(tx.SessionEntry{Kind: "assistant", Role: "assistant", Content: "第二轮回答"}); err != nil {
		t.Fatalf("append a2: %v", err)
	}
	_ = u1

	mgr := NewSessionManager(ControllerConfig{VaultRoot: vault, SessionID: "other-initial"})
	defer mgr.CloseAll()

	ms := mgr.OpenOrActivateSession(sid)
	if ms == nil || ms.Controller == nil {
		t.Fatal("expected reopened ManagedSession")
	}
	if ms.Controller.session() != nil {
		t.Fatal("precondition: reopened session should have ctrl.sess == nil before first Send")
	}
	if got := len(ms.Store.Turns.Peek()); got != 4 {
		t.Fatalf("expected 4 reloaded turns, got %d", got)
	}

	// 1. ListBranches works offline.
	leaves := ms.Controller.ListBranches()
	if len(leaves) != 1 {
		t.Fatalf("expected 1 initial branch leaf offline, got %d", len(leaves))
	}

	// 2. Branch works offline and creates a second reachable branch leaf.
	bid, err := ms.Controller.Branch(a1, "分支-优化浓度")
	if err != nil || bid == "" {
		t.Fatalf("offline Branch failed: bid=%q err=%v", bid, err)
	}
	leavesAfterBranch := ms.Controller.ListBranches()
	if len(leavesAfterBranch) < 2 {
		t.Fatalf("expected >= 2 branch leaves after offline Branch, got %d", len(leavesAfterBranch))
	}

	// 3. Rewind works offline and reloads UI turns to [u1, a1].
	if err := ms.Controller.Rewind(a1); err != nil {
		t.Fatalf("offline Rewind failed: %v", err)
	}
	if got := len(ms.Store.Turns.Peek()); got != 2 {
		t.Fatalf("expected 2 turns after offline Rewind(a1), got %d", got)
	}

	// 4. CompactNowWithFocus & Handoff call ensureSession() (fail with auth error, NOT "当前无活跃会话").
	if cerr := ms.Controller.CompactNowWithFocus(context.Background(), "保留浓度"); cerr == nil || strings.Contains(cerr.Error(), "当前无活跃会话") {
		t.Fatalf("expected CompactNowWithFocus to call ensureSession(), got err=%v", cerr)
	}
	if _, _, herr := ms.Controller.Handoff(context.Background(), true); herr == nil || strings.Contains(herr.Error(), "当前无活跃会话") {
		t.Fatalf("expected Handoff to call ensureSession(), got err=%v", herr)
	}

	// 5. ClearHistory works offline AND resets the persisted JSONL root branch so LLM history is truly cleared.
	if err := ms.Controller.ClearHistory(context.Background()); err != nil {
		t.Fatalf("offline ClearHistory failed: %v", err)
	}
	if got := len(ms.Store.Turns.Peek()); got != 0 {
		t.Fatalf("expected 0 UI turns after offline ClearHistory, got %d", got)
	}
	reloadedEntries, err := asternous.LoadHistoryMessages(vault, sid)
	if err != nil {
		t.Fatalf("LoadHistoryMessages after ClearHistory: %v", err)
	}
	for _, e := range reloadedEntries {
		if e.Kind == "user" || e.Kind == "assistant" {
			t.Fatalf("expected zero user/assistant messages in active lineage after offline ClearHistory, found %+v", e)
		}
	}
}

// TestAudit106_P1_4_MultiSessionDraftsAtomicMergeAndRestore verifies that saving
// a draft in session B preserves session A's draft in nous_drafts.json and that
// reopening session A via SessionManager restores its saved draft into Input.
func TestAudit106_P1_4_MultiSessionDraftsAtomicMergeAndRestore(t *testing.T) {
	vault := t.TempDir()
	draftFile := filepath.Join(vault, ".asterlab", "nous_drafts.json")

	mgr1 := NewSessionManager(ControllerConfig{VaultRoot: vault, SessionID: "sess-a"})
	defer mgr1.CloseAll()
	mgr1.ActiveStore().DraftStoragePath = draftFile

	mgr1.ActiveStore().SaveSessionDraft("sess-a", "草稿A：继续核对 96 孔板加样体积")

	msB := mgr1.OpenOrActivateSession("sess-b")
	if msB.Store.DraftStoragePath != draftFile {
		t.Fatalf("expected DraftStoragePath propagated to sess-b, got %q", msB.Store.DraftStoragePath)
	}
	msB.Store.SaveSessionDraft("sess-b", "草稿B：查阅小鼠品系文献")

	raw, err := os.ReadFile(draftFile)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", draftFile, err)
	}
	var onDisk map[string]string
	if err := json.Unmarshal(raw, &onDisk); err != nil {
		t.Fatalf("Unmarshal drafts: %v", err)
	}
	if onDisk["sess-a"] != "草稿A：继续核对 96 孔板加样体积" || onDisk["sess-b"] != "草稿B：查阅小鼠品系文献" {
		t.Fatalf("expected both sess-a and sess-b drafts preserved on disk, got %+v", onDisk)
	}

	// Clearing sess-b's draft (e.g., on Send) must NEVER wipe sess-a's draft.
	msB.Store.SaveSessionDraft("sess-b", "")
	raw2, err := os.ReadFile(draftFile)
	if err != nil {
		t.Fatalf("ReadFile after clear: %v", err)
	}
	onDisk = nil
	if err := json.Unmarshal(raw2, &onDisk); err != nil {
		t.Fatalf("Unmarshal after clear: %v", err)
	}
	if onDisk["sess-a"] != "草稿A：继续核对 96 孔板加样体积" {
		t.Fatalf("clearing sess-b clobbered sess-a draft: %+v", onDisk)
	}
	if _, exists := onDisk["sess-b"]; exists {
		t.Fatalf("expected cleared sess-b removed from disk map, got %+v", onDisk)
	}

	// Fresh SessionManager reopening sess-a must explicitly restore saved draft into composer Input.
	mgr2 := NewSessionManager(ControllerConfig{VaultRoot: vault, SessionID: "sess-fresh"})
	defer mgr2.CloseAll()
	mgr2.ActiveStore().DraftStoragePath = draftFile

	reopenedA := mgr2.OpenOrActivateSession("sess-a")
	if got := reopenedA.Store.Input.Peek(); got != "草稿A：继续核对 96 孔板加样体积" {
		t.Fatalf("expected reopened sess-a composer draft restored, got %q", got)
	}
}

// TestAudit106_P1_5_BranchSwitcherAndModeLabVisibleWithHideSessionHeader verifies
// that when HideSessionHeader == true (AsterLab drawer & TabChat), the Branch
// Switcher pill and ModeLab shield chip still render cleanly when active.
func TestAudit106_P1_5_BranchSwitcherAndModeLabVisibleWithHideSessionHeader(t *testing.T) {
	store := NewChatStore()
	store.HideSessionHeader = true
	store.ModeLab.Set(true)
	store.BranchLeaves.Set([]tx.BranchLeaf{
		{EntryID: "e-main", Label: "主线", Active: true, MessageCount: 4},
		{EntryID: "e-alt", Label: "备选分支", Active: false, MessageCount: 2},
	})

	tt := ui.NewTesterWith(func() {
		RenderChat(store, ChatCallbacks{StaticOrb: true})
	}, 420, 680, ui.TesterOptions{})
	tt.Advance(200 * time.Millisecond)

	if !tt.HasText("只读保护 · 实验进行中") {
		t.Fatalf("expected ModeLab shield chip visible even when HideSessionHeader==true, texts=%v", tt.Texts())
	}
	if !tt.HasText("2 分支") {
		t.Fatalf("expected Branch Switcher pill visible even when HideSessionHeader==true, texts=%v", tt.Texts())
	}

	// Clicking the Branch Switcher pill opens the inline branch switcher strip.
	tt.Click("切换分支")
	tt.Advance(100 * time.Millisecond)
	if !tt.HasText("切换对话分支") || !tt.HasText("备选分支") {
		t.Fatalf("expected Branch Switcher strip opened with branch leaves, texts=%v", tt.Texts())
	}
}

// TestAudit106_P1_7_PostReloadSubagentDrillDownLoadsTranscript verifies that a
// reloaded SubagentRun with non-empty Summary still invokes OnLoadSubagentTranscript
// on OpenSubagentDrillDown (because TranscriptLoaded == false), hydrates thinking
// and localized tool steps, and avoids duplicate loads on subsequent opens.
func TestAudit106_P1_7_PostReloadSubagentDrillDownLoadsTranscript(t *testing.T) {
	store := NewChatStore()
	store.HydrateSubagents([]runtime.SubagentSummary{
		{
			AgentID:       "sub-reload-1",
			ParentTurnID:  "turn-1",
			TaskTitle:     "检测试剂配伍核验",
			Summary:       "简短摘要已加载",
			ToolStepsUsed: 1,
			Done:          true,
		},
	})
	runs := store.Subagents.Peek()
	if len(runs) != 1 || runs[0].TranscriptLoaded {
		t.Fatalf("expected hydrated summary run with TranscriptLoaded=false, got %+v", runs)
	}

	var loadCalls atomic.Int32
	postCh := make(chan func(), 4)
	store.PostFn = func(fn func()) {
		postCh <- fn
	}
	store.Hooks.OnLoadSubagentTranscript = func(agentID string) ([]runtime.SubagentTraceEvent, error) {
		loadCalls.Add(1)
		return []runtime.SubagentTraceEvent{
			{Kind: "thinking", AgentID: agentID, StepLabel: "thinking", Reasoning: "逐步核对配方与标准曲线范围"},
			{Kind: "tool_started", AgentID: agentID, StepLabel: "tool:read", ToolName: "read"},
			{Kind: "tool_result", AgentID: agentID, StepLabel: "tool_done:read", ToolName: "read", ToolOutput: "读取完成"},
			{Kind: "text", AgentID: agentID, StepLabel: "responding", Text: "详细核验结论：无配伍禁忌。"},
			{Kind: "completed", AgentID: agentID, StepLabel: "completed", Done: true},
		}, nil
	}

	store.OpenSubagentDrillDown("sub-reload-1")
	select {
	case fn := <-postCh:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for OnLoadSubagentTranscript UI marshal")
	}

	cur := store.Subagents.Peek()
	if len(cur) != 1 || !cur[0].TranscriptLoaded {
		t.Fatalf("expected TranscriptLoaded=true after drill-down load, got %+v", cur)
	}
	if !strings.Contains(cur[0].Thinking, "逐步核对配方") {
		t.Fatalf("expected hydrated thinking trace, got %q", cur[0].Thinking)
	}
	wantReadLbl := humanToolLabelZH("read", false)
	if len(cur[0].Tools) != 1 || cur[0].Tools[0].Label != wantReadLbl {
		t.Fatalf("expected localized hydrated tool step %q, got %+v", wantReadLbl, cur[0].Tools)
	}

	// Second open must not redundantly reload transcript.
	store.ExitSubagentDrillDown()
	store.OpenSubagentDrillDown("sub-reload-1")
	time.Sleep(50 * time.Millisecond)
	if loadCalls.Load() != 1 {
		t.Fatalf("expected OnLoadSubagentTranscript called exactly once, got %d", loadCalls.Load())
	}
}

// TestAudit106_P1_8_SubagentStepLabelsZeroRawEnglish verifies Iron Law #1:
// zero raw English internal step tokens ("starting", "thinking", "responding",
// "tool:*", "tool_done:*", "started: ") ever appear in SubagentRun, SubagentStatus,
// or rendered subagent UI surfaces.
func TestAudit106_P1_8_SubagentStepLabelsZeroRawEnglish(t *testing.T) {
	cases := []struct {
		step string
		tool string
		want string
	}{
		{"starting", "", "准备中"},
		{"thinking", "", "正在思考"},
		{"responding", "", "整理结果"},
		{"tool:read", "read", humanToolLabelZH("read", false)},
		{"tool_done:read", "read", "已完成 · " + humanToolLabelZH("read", false)},
		{"tool:eval", "eval", humanToolLabelZH("eval", false)},
		{"tool_done:eval", "eval", "已完成 · " + humanToolLabelZH("eval", false)},
		{"started: 核查稀释表", "", "核查稀释表"},
		{"completed", "", "已完成"},
		{"cancelled", "", "已停止"},
		{"error", "", "执行失败"},
	}
	for _, tc := range cases {
		if got := formatSubagentStepZH(tc.step, tc.tool); got != tc.want {
			t.Errorf("formatSubagentStepZH(%q, %q) = %q, want %q", tc.step, tc.tool, got, tc.want)
		}
	}

	store := NewChatStore()
	store.BeginUserTurn("请并行审计配液方案", "turn-sub-zh")

	events := []control.HarnessEvent{
		{Kind: control.EventSubagentProgress, ParentTurnID: "turn-sub-zh", AgentID: "sub-zh-1", TaskTitle: "文献与配液审计", StepLabel: "starting", Text: "started: 核查稀释表"},
		{Kind: control.EventSubagentProgress, ParentTurnID: "turn-sub-zh", AgentID: "sub-zh-1", TaskTitle: "文献与配液审计", StepLabel: "thinking", DeltaReasoning: "核对母液浓度"},
		{Kind: control.EventSubagentProgress, ParentTurnID: "turn-sub-zh", AgentID: "sub-zh-1", TaskTitle: "文献与配液审计", StepLabel: "tool:read", ToolName: "read"},
		{Kind: control.EventSubagentProgress, ParentTurnID: "turn-sub-zh", AgentID: "sub-zh-1", TaskTitle: "文献与配液审计", StepLabel: "tool_done:read", ToolName: "read", ToolOutput: "校验通过"},
		{Kind: control.EventSubagentProgress, ParentTurnID: "turn-sub-zh", AgentID: "sub-zh-1", TaskTitle: "文献与配液审计", StepLabel: "responding", DeltaText: "审计通过，各项浓度一致。"},
	}
	for _, ev := range events {
		store.ApplyEvent(ev)
	}

	forbidden := []string{"starting", "thinking", "responding", "tool:", "tool_done:", "started:", "completed"}
	assertClean := func(where, val string) {
		low := strings.ToLower(val)
		for _, tok := range forbidden {
			if strings.Contains(low, tok) {
				t.Errorf("%s leaked raw English internal token %q in %q", where, tok, val)
			}
		}
	}

	runs := store.Subagents.Peek()
	if len(runs) != 1 {
		t.Fatalf("expected 1 SubagentRun, got %d", len(runs))
	}
	assertClean("SubagentRun.StepLabel", runs[0].StepLabel)
	for _, step := range runs[0].Tools {
		assertClean("SubagentToolStep.Label", step.Label)
	}
	for _, st := range store.TurnExtOf("turn-sub-zh").Subagents.Peek() {
		assertClean("SubagentStatus.Text", st.Text)
	}

	// Render main chat with expanded capsule & inline subagent card.
	store.SubagentPanelExpanded.Set(true)
	ttMain := ui.NewTesterWith(func() {
		RenderChat(store, ChatCallbacks{StaticOrb: true})
	}, 900, 680, ui.TesterOptions{})
	ttMain.Advance(200 * time.Millisecond)
	for _, txt := range ttMain.Texts() {
		assertClean("RenderChat", txt)
	}

	// Render drill-down view and verify clean Chinese labels there too.
	store.OpenSubagentDrillDown("sub-zh-1")
	ttDrill := ui.NewTesterWith(func() {
		RenderChat(store, ChatCallbacks{StaticOrb: true})
	}, 900, 680, ui.TesterOptions{})
	ttDrill.Advance(200 * time.Millisecond)
	for _, txt := range ttDrill.Texts() {
		assertClean("DrillDown", txt)
	}
	wantRead := humanToolLabelZH("read", false)
	if !ttDrill.HasText(wantRead) {
		t.Fatalf("expected localized tool label %q in drill-down view, texts=%v", wantRead, ttDrill.Texts())
	}
}
