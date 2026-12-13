package ui

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/LLLin000/AsterCore/asterviz"

	asternous "github.com/LLLin000/AsterNous"
	"github.com/LLLin000/AsterNous/pkg/host"
)

type snapInput struct {
	ID    string  `json:"id"`
	Value float64 `json:"value"`
}

func snapshotSceneInputs(t *testing.T, sess *asternous.Session) (string, map[string]float64) {
	t.Helper()
	st, ok := sess.Host.Viz.(host.SceneStoreHost)
	if !ok {
		t.Fatal("host Viz does not implement SceneStoreHost")
	}
	raw, err := st.SnapshotScenes()
	if err != nil || len(raw) == 0 {
		t.Fatalf("SnapshotScenes: err=%v len=%d", err, len(raw))
	}
	var scenes map[string]struct {
		Inputs []snapInput `json:"inputs"`
	}
	if err := json.Unmarshal(raw, &scenes); err != nil {
		t.Fatalf("unmarshal snapshot: %v\n%s", err, raw)
	}
	t.Logf("snapshotScenes raw: %s", string(raw))
	for id, sc := range scenes {
		m := map[string]float64{}
		for _, in := range sc.Inputs {
			m[in.ID] = in.Value
		}
		return id, m
	}
	t.Fatal("no scenes in snapshot")
	return "", nil
}

func waitCtrl(t *testing.T, ctrl *LiveController) {
	t.Helper()
	var finished atomic.Bool
	go func() {
		ctrl.Wait()
		finished.Store(true)
	}()
	deadline := time.Now().Add(600 * time.Second)
	for !finished.Load() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for live controller turn")
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// TestLiveOpenRouterRC1ClosedLoop is an opt-in live E2E test: skipped unless
// OPENROUTER_API_KEY is set. Model override via ASTERNOUS_LIVE_MODEL.
func TestLiveOpenRouterRC1ClosedLoop(t *testing.T) {
	key := os.Getenv("OPENROUTER_API_KEY")
	if key == "" {
		t.Skip("OPENROUTER_API_KEY not set; skipping live RC1 closed-loop E2E")
	}
	modelID := os.Getenv("ASTERNOUS_LIVE_MODEL")
	if modelID == "" {
		modelID = "meta/muse-ember-1.1:free"
	}

	vault := t.TempDir()
	docPath := filepath.Join(vault, "exp-if.asterml")
	docBody := "# IF reagent prep\n\n```calculator\nid: calc-1\nreplicates: 3\nwell_vol: 100 uL\noverage: 20%\n```\n"
	if err := os.WriteFile(docPath, []byte(docBody), 0o644); err != nil {
		t.Fatal(err)
	}

	store := NewChatStore()
	store.SetAPIKey(key)
	ctrl := NewLiveController(store, ControllerConfig{
		VaultRoot: vault, SessionID: "rc1-live", DocID: "exp-if", Goal: "IF dilution and prep",
		DocPath: docPath,
	})
	st := DefaultSettings()
	st.Dialect = asternous.DialectOpenAI
	st.BaseURL = "https://openrouter.ai/api/v1"
	st.ModelID = modelID
	if err := ctrl.ApplySettings(context.Background(), st); err != nil {
		t.Fatalf("ApplySettings: %v", err)
	}

	// Turn 1: model inspects the doc and composes the interactive scene.
	prompt1 := "Inspect exp-if.asterml (current values: replicates=3, well_vol=100 uL, overage=20%). " +
		"Then call viz with action=\"compose\", scene_id=\"if-prep\", to build an interactive IF reagent prep scene " +
		"for 4 groups (Ctrl, Treatment A, Treatment B, Treatment C). Include in spec: " +
		"inputs: [replicates (value 3, unit \"\", min 1, max 24, step 1), well_vol (value 100, unit \"uL\"), overage (value 20, unit \"%\")]; " +
		"derived: [prep_vol (expr \"4 * replicates * well_vol * (1 + overage)\", unit \"mL\")]; " +
		"constraints: [fits_5ml (expr \"prep_vol <= 5 mL\", severity \"warning\")]; " +
		"nodes: [master_mix (kind \"vessel\", role \"primary\", label \"Master Mix\", bind \"prep_vol\")]. " +
		"After composing, briefly report the prep volume."
	ctrl.Send(prompt1, nil)
	waitCtrl(t, ctrl)

	// Live scene card must be attached via EventSceneUpdated.
	hasEmbed := false
	for _, tm := range store.Turns.Peek() {
		if !tm.Mine && (len(tm.Parts.Peek()) > 0 || tm.EmbedView != nil) {
			hasEmbed = true
		}
	}
	if !hasEmbed {
		for i, tm := range store.Turns.Peek() {
			t.Logf("turn[%d] mine=%v status=%v err=%q text=%q acts=%+v", i, tm.Mine, tm.Status.Peek(), tm.Error.Peek(), tm.Text.Peek(), tm.Activities.Peek())
		}
		t.Fatalf("no assistant turn got scene part or EmbedView after viz compose")
	}

	sess := ctrl.session()
	if sess == nil {
		t.Fatal("controller session is nil")
	}
	sceneID, inputs := snapshotSceneInputs(t, sess)
	if _, ok := inputs["replicates"]; !ok {
		t.Fatalf("scene %q missing replicates input: %v", sceneID, inputs)
	}

	// Human local patch (0 LLM calls): replicates 3 → 5.
	if _, err := ctrl.PatchScene(sceneID, "replicates", 5); err != nil {
		t.Fatalf("PatchScene: %v", err)
	}
	_, inputs = snapshotSceneInputs(t, sess)
	if inputs["replicates"] != 5 {
		t.Fatalf("after patch replicates=%v, want 5 (%v)", inputs["replicates"], inputs)
	}

	// Turn 2: model must see the patched value via [Active Interactive Scenes].
	ctrl.Send("The user just adjusted the interactive scene locally: replicates is now 5. What are the current updated replicates value and prep volume?", nil)
	waitCtrl(t, ctrl)
	joined := ""
	for _, tm := range store.Turns.Peek() {
		if !tm.Mine {
			joined += tm.Text.Peek() + "\n"
		}
	}
	if !strings.Contains(joined, "5") {
		t.Fatalf("turn-2 response does not reflect replicates=5:\n%s", joined)
	}

	// Lossless round-trip: compile → parse back, replicates still 5.
	aml, err := sess.CompileSceneToAsterML(sceneID)
	if err != nil {
		t.Fatalf("CompileSceneToAsterML: %v", err)
	}
	parsed, err := asterviz.ParseInteractiveSceneFromAsterML(aml)
	if err != nil {
		t.Fatalf("ParseInteractiveSceneFromAsterML: %v\naml:\n%s", err, aml)
	}
	if got := parsed.Inputs["replicates"].Value; got != 5 {
		t.Fatalf("round-tripped replicates=%v, want 5\naml:\n%s", got, aml)
	}

	// Restart recovery: close controller, open a fresh session on same vault.
	if err := ctrl.Close(); err != nil {
		t.Fatalf("close controller: %v", err)
	}
	doc2, err := asternous.OpenLiveDocument(docPath)
	if err != nil {
		t.Fatal(err)
	}
	gate2 := asternous.NewHarnessGate(vault, nil)
	host2 := asternous.NewAsterCoreHost(doc2, gate2)
	primary, err := asternous.NewModel(asternous.ModelConfig{
		Dialect: asternous.DialectOpenAI, BaseURL: "https://openrouter.ai/api/v1",
		APIKey: key, Model: modelID,
	})
	if err != nil {
		t.Fatal(err)
	}
	sess2, err := asternous.OpenSession(context.Background(), asternous.SessionConfig{
		VaultRoot: vault, SessionID: "rc1-live", DocID: "exp-if", Goal: "IF dilution and prep",
		Model: primary, Host: host2, Doc: doc2, Gate: gate2,
		Router: asternous.NewSourceRouter(asternous.SourceConfig{VaultRoot: vault}),
	})
	if err != nil {
		t.Fatalf("reopen session: %v", err)
	}
	defer sess2.Close()
	_, inputs = snapshotSceneInputs(t, sess2)
	if inputs["replicates"] != 5 {
		t.Fatalf("restored scene replicates=%v, want 5 (%v)", inputs["replicates"], inputs)
	}
}
