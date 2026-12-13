package ui

import (
	"testing"

	"github.com/LLLin000/AsterCore/asterviz"
	"github.com/LLLin000/AsterUI/agent"

	asternous "github.com/LLLin000/AsterNous"
	"github.com/LLLin000/AsterNous/pkg/control"
)

func TestEventBusProjectionAndUsage(t *testing.T) {
	store := NewChatStore()
	asst := store.BeginUserTurn("Calculate 4x3x100 uL", "t1")
	if asst.Done.Peek() || !store.Streaming.Peek() {
		t.Fatal("expected streaming active after BeginUserTurn")
	}

	store.ApplyEvent(control.HarnessEvent{Kind: control.EventThinkingDelta, TurnID: "t1", Text: "Use calc tool."})
	store.ApplyEvent(control.HarnessEvent{Kind: control.EventToolStarted, TurnID: "t1", ToolName: "calc"})
	store.ApplyEvent(control.HarnessEvent{Kind: control.EventToolResult, TurnID: "t1", ToolName: "calc"})
	store.ApplyEvent(control.HarnessEvent{Kind: control.EventTextDelta, TurnID: "t1", Text: "Total = 1.2 mL."})
	store.ApplyEvent(control.HarnessEvent{
		Kind:   control.EventTurnCompleted,
		TurnID: "t1",
	})
	store.RecordTurnUsage(1000, 800, 50)

	if asst.Text.Peek() != "Total = 1.2 mL." {
		t.Fatalf("unexpected text: %q", asst.Text.Peek())
	}
	if !asst.Done.Peek() || store.Streaming.Peek() {
		t.Fatal("expected turn completed and streaming stopped")
	}
	// Default CollapseTiming == CollapseOnCompletion -> folds automatically
	if asst.Expanded.Peek() {
		t.Fatal("expected trajectory folded on completion")
	}
	u := store.Usage.Peek()
	if u.ToolSteps != 1 || u.CachedTokens != 800 {
		t.Fatalf("unexpected usage: %+v", u)
	}
}

func TestCollapseTimingNextInput(t *testing.T) {
	store := NewChatStore()
	st := store.Settings.Peek()
	st.CollapseTiming = agent.CollapseOnNextInput
	store.Settings.Set(st)

	t1 := store.BeginUserTurn("first", "t1")
	store.ApplyEvent(control.HarnessEvent{Kind: control.EventTurnCompleted, TurnID: "t1"})
	if !t1.Expanded.Peek() {
		t.Fatal("CollapseOnNextInput must keep trajectory expanded after completion")
	}

	_ = store.BeginUserTurn("second", "t2")
	if t1.Expanded.Peek() {
		t.Fatal("CollapseOnNextInput must fold previous turn when next user turn begins")
	}
}

func TestPendingApprovalHydrationAndClear(t *testing.T) {
	store := NewChatStore()
	store.HydratePending(&asternous.ApprovalReq{
		InterruptID:  "int-42",
		URI:          "vault://exp.asterml",
		ExpectedHash: "abcdef1234567890",
		DiffPreview:  "--- a\n+++ b\n-replicates: 3\n+replicates: 4\n",
	})
	turns := store.Turns.Peek()
	if len(turns) != 1 || turns[0].Approval.Peek() == nil || turns[0].Approval.Peek().InterruptID != "int-42" {
		t.Fatalf("pending approval not hydrated: %+v", turns)
	}
	store.ClearApproval("int-42")
	if turns[0].Approval.Peek() != nil {
		t.Fatal("ClearApproval did not clear card")
	}
}

func TestWriteOnlySecretMasking(t *testing.T) {
	store := NewChatStore()
	store.SetAPIKey("sk-live-secret-9876")
	st := store.Settings.Peek()
	if !st.APIKeySet || st.APIKeyMasked != "••••9876" {
		t.Fatalf("unexpected masked secret state: %+v", st)
	}
	store.ClearAPIKey()
	st = store.Settings.Peek()
	if st.APIKeySet || st.APIKeyMasked != "" {
		t.Fatalf("ClearAPIKey did not clear secret flags: %+v", st)
	}
}

func TestLedgerEventProjectionAndSceneMutateWiring(t *testing.T) {
	store := NewChatStore()
	ledgerPayload := `{"doc_id":"exp-01","goal":"IF","entries":[{"id":"e1","kind":"CandidateOption","summary":"Use 96-well plate"}]}`
	store.ApplyEvent(control.HarnessEvent{
		Kind:       control.EventLedgerUpdated,
		LedgerJSON: ledgerPayload,
	})
	if len(store.Turns.Peek()) != 0 {
		t.Fatalf("EventLedgerUpdated should not create a turn, got %d", len(store.Turns.Peek()))
	}
	got := store.Ledger.Peek()
	if len(got) != 1 || got[0].ID != "e1" || got[0].Kind != asternous.StateCandidateOption {
		t.Fatalf("unexpected ledger after object payload: %+v", got)
	}

	// Array payload is also supported.
	store.ApplyEvent(control.HarnessEvent{
		Kind:       control.EventLedgerUpdated,
		LedgerJSON: `[{"id":"e1","kind":"ConfirmedDecision","summary":"Use 96-well plate"}]`,
	})
	got = store.Ledger.Peek()
	if len(got) != 1 || got[0].Kind != asternous.StateConfirmedDecision {
		t.Fatalf("unexpected ledger after array payload: %+v", got)
	}

	// Verify OnSceneMutated is wired on both EventSceneUpdated and AttachInteractiveScene.
	var mutated []string
	store.OnMutateScene = func(sceneID, snapshotJSON string) error {
		mutated = append(mutated, sceneID)
		return nil
	}
	sc1, err := asterviz.ComposeInteractiveScene("sc-ev", []byte(`{"id":"sc-ev","title":"S1","size":"small","inputs":[{"id":"n","label":"N","value":2,"step":1}]}`))
	if err != nil {
		t.Fatal(err)
	}
	j1, _ := sc1.SnapshotJSON()
	store.BeginUserTurn("hi", "t-sc")
	store.ApplyEvent(control.HarnessEvent{Kind: control.EventSceneUpdated, TurnID: "t-sc", SceneID: "sc-ev", SceneJSON: string(j1)})
	if store.sceneCards["sc-ev"] == nil || store.sceneCards["sc-ev"].OnSceneMutated == nil {
		t.Fatal("expected OnSceneMutated wired on EventSceneUpdated card")
	}
	if err := store.sceneCards["sc-ev"].OnSceneMutated("sc-ev", string(j1)); err != nil {
		t.Fatalf("OnSceneMutated failed: %v", err)
	}

	sc2, err := asterviz.ComposeInteractiveScene("sc-att", []byte(`{"id":"sc-att","title":"S2","size":"small","inputs":[{"id":"n","label":"N","value":3,"step":1}]}`))
	if err != nil {
		t.Fatal(err)
	}
	store.AttachInteractiveScene("t-sc", sc2)
	if store.sceneCards["sc-att"] == nil || store.sceneCards["sc-att"].OnSceneMutated == nil {
		t.Fatal("expected OnSceneMutated wired on AttachInteractiveScene card")
	}
	if err := store.sceneCards["sc-att"].OnSceneMutated("sc-att", "{}"); err != nil {
		t.Fatalf("OnSceneMutated failed: %v", err)
	}
	if len(mutated) != 2 || mutated[0] != "sc-ev" || mutated[1] != "sc-att" {
		t.Fatalf("unexpected mutated calls: %v", mutated)
	}
}
