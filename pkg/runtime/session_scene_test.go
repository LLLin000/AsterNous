package runtime

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/LLLin000/AsterNous/pkg/control"
)

// lastUserTextOf finds the last user message in a captured prompt (the
// shared captureModel from session_test.go stores the latest prompt).
func lastUserTextOf(msgs []*schema.Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == schema.User {
			return msgs[i].Content
		}
	}
	return ""
}

const sceneSpecJSON = `{
  "id": "if-scene",
  "title": "IF Prep",
  "groups": ["Ctrl", "A", "B", "C"],
  "inputs": [
    {"id": "replicates", "label": "Replicates", "value": 3, "unit": "", "min": 1, "max": 10, "step": 1},
    {"id": "well_vol", "label": "Well Vol", "value": 100, "unit": "uL", "min": 10, "max": 500, "step": 10}
  ],
  "derived": [
    {"id": "prep_vol", "label": "Prep Vol", "expr": "replicates * well_vol * 1.2", "unit": "mL"}
  ],
  "constraints": [
    {"id": "fits", "label": "Fits vial", "expr": "prep_vol \u003c= 5 mL", "severity": "warning"}
  ]
}`

func TestVizSceneEventPersistRestoreAndNextTurn(t *testing.T) {
	vault, _, doc, gate, router := setupRuntimeEnv(t)
	ctx := context.Background()
	cap := &captureModel{}

	sess, err := OpenSession(ctx, SessionConfig{
		VaultRoot: vault, SessionID: "s-scene", DocID: "exp-01", Goal: "IF",
		Model: cap, Doc: doc, Gate: gate, Router: router,
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}

	// VizTool publishes EventSceneUpdated on compose.
	bus := control.NewEventBus()
	defer bus.Close()
	evCh, _ := bus.Subscribe(16)
	vt := &VizTool{Viz: sess.Host.Viz, Telemetry: &toolTelemetry{Bus: bus}}
	args := `{"action":"compose","scene_id":"if-scene","spec":` + sceneSpecJSON + `}`
	out, err := vt.InvokableRun(ctx, args)
	if err != nil {
		t.Fatalf("viz compose: %v", err)
	}
	if !strings.Contains(out, "0.36 mL") {
		t.Fatalf("compose out missing 0.36 mL: %s", out)
	}
	sawScene := false
	bus.Close()
	for ev := range evCh {
		if ev.Kind == control.EventSceneUpdated && ev.SceneID == "if-scene" && ev.ToolName == "viz" && strings.Contains(ev.SceneJSON, "0.36 mL") {
			sawScene = true
		}
	}
	if !sawScene {
		t.Fatal("VizTool did not publish EventSceneUpdated on compose")
	}

	// PatchScene persists .scenes.json and recomputes derived (5*100uL*1.2).
	out, err = sess.PatchScene("if-scene", "replicates", 5)
	if err != nil {
		t.Fatalf("PatchScene: %v", err)
	}
	if !strings.Contains(out, "0.6 mL") {
		t.Fatalf("patched out missing 0.6 mL: %s", out)
	}
	b, err := os.ReadFile(sess.scenesPath())
	if err != nil {
		t.Fatalf("scenes file not persisted: %v", err)
	}
	if !strings.Contains(string(b), "replicates") || !strings.Contains(string(b), "0.6 mL") {
		t.Fatalf("persisted scenes missing patched values: %s", b)
	}
	sess.Close()

	// Restart: OpenSession restores scenes; next SendContent injects them.
	sess2, err := OpenSession(ctx, SessionConfig{
		VaultRoot: vault, SessionID: "s-scene", DocID: "exp-01", Goal: "IF",
		Model: cap, Doc: doc, Gate: gate, Router: router,
	})
	if err != nil {
		t.Fatalf("OpenSession (restart): %v", err)
	}
	defer sess2.Close()
	aml, err := sess2.CompileSceneToAsterML("if-scene")
	if err != nil {
		t.Fatalf("CompileSceneToAsterML after restore: %v", err)
	}
	if !strings.Contains(aml, "0.6 mL") {
		t.Fatalf("restored scene lost patched value, aml:\n%s", aml)
	}
	if _, err := sess2.Send(ctx, "What are the current replicates and prep volume?", ""); err != nil {
		t.Fatalf("Send after restore: %v", err)
	}
	last := lastUserTextOf(cap.last)
	if !strings.Contains(last, "[Active Interactive Scenes]") {
		t.Fatalf("next-turn prompt missing [Active Interactive Scenes]: %q", last)
	}
	if !strings.Contains(last, "scene_id=if-scene") {
		t.Fatalf("next-turn prompt missing compact scene pointer: %q", last)
	}
	if strings.Contains(last, `"inputs"`) {
		t.Fatalf("hot-tail diet violated: raw full-scene JSON should not be injected every turn:\n%s", last)
	}
	// On-demand read("scene://if-scene") returns full patched IR state.
	readOut, err := (&ReadTool{Viz: sess2.Host.Viz}).InvokableRun(ctx, `{"uri":"scene://if-scene"}`)
	if err != nil || !strings.Contains(readOut, `"value":5`) || !strings.Contains(readOut, `"replicates"`) {
		t.Fatalf("on-demand read scene://if-scene failed: err=%v out=%s", err, readOut)
	}
}
