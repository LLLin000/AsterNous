package ui

import (
	"errors"
	"testing"

	"github.com/LLLin000/AsterCore/asterviz"
	"github.com/LLLin000/AsterNous/pkg/control"
)

func TestChatStore_MultiSceneTurnPartsAndAuthoritativePatch(t *testing.T) {
	store := NewChatStore()
	var patchedScene string
	store.OnPatchScene = func(sceneID, inputID string, value float64) (string, error) {
		patchedScene = sceneID
		return "", errors.New("host patch failed")
	}

	store.ApplyEvent(control.HarnessEvent{Kind: control.EventTurnStarted, TurnID: "t-multi"})

	spec1 := []byte(`{"id":"sc1","title":"Scene 1","size":"small","inputs":[{"id":"n","label":"N","value":2,"step":1}],"derived":[{"id":"d","label":"D","expr":"n * 2"}]}`)
	spec2 := []byte(`{"id":"sc2","title":"Scene 2","size":"small","inputs":[{"id":"v","label":"V","value":5,"unit":"mL","step":1}],"derived":[{"id":"d2","label":"D2","expr":"v * 3","unit":"mL"}]}`)

	s1, err := asterviz.ComposeInteractiveScene("sc1", spec1)
	if err != nil {
		t.Fatal(err)
	}
	s2, err := asterviz.ComposeInteractiveScene("sc2", spec2)
	if err != nil {
		t.Fatal(err)
	}
	j1, _ := s1.SnapshotJSON()
	j2, _ := s2.SnapshotJSON()

	store.ApplyEvent(control.HarnessEvent{Kind: control.EventSceneUpdated, TurnID: "t-multi", SceneID: "sc1", SceneRevision: 1, SceneJSON: string(j1)})
	store.ApplyEvent(control.HarnessEvent{Kind: control.EventSceneUpdated, TurnID: "t-multi", SceneID: "sc2", SceneRevision: 1, SceneJSON: string(j2)})

	turns := store.Turns.Peek()
	if len(turns) != 1 {
		t.Fatalf("expected 1 turn, got %d", len(turns))
	}
	parts := turns[0].Parts.Peek()
	if len(parts) != 2 || parts[0].ID != "scene:sc1" || parts[1].ID != "scene:sc2" {
		t.Fatalf("expected 2 non-clobbering scene parts, got %+v", parts)
	}
	if parts[0].Size != "small" || parts[1].Size != "small" {
		t.Fatalf("expected small sizes preserved, got %+v", parts)
	}

	// Updating sc1 again reuses existing cardState without adding a 3rd part.
	_ = s1.PatchInput("n", 4)
	j1b, _ := s1.SnapshotJSON()
	store.ApplyEvent(control.HarnessEvent{Kind: control.EventSceneUpdated, TurnID: "t-multi", SceneID: "sc1", SceneRevision: s1.Revision, SceneJSON: string(j1b)})
	if len(turns[0].Parts.Peek()) != 2 {
		t.Fatalf("expected 2 parts after update, got %d", len(turns[0].Parts.Peek()))
	}
	if store.sceneCards["sc1"].Scene.Inputs["n"].Value != 4 {
		t.Fatalf("expected authoritative update to n=4, got %v", store.sceneCards["sc1"].Scene.Inputs["n"].Value)
	}

	// Verify OnPatch error surfaces without clobbering sceneCards["sc1"].
	_, err = store.OnPatchScene("sc1", "n", 9)
	if err == nil || patchedScene != "sc1" {
		t.Fatalf("expected OnPatch error for sc1, got err=%v scene=%q", err, patchedScene)
	}
}
