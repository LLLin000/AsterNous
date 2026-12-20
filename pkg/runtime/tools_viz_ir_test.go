package runtime

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/LLLin000/AsterCore/asterviz/ir"
	"github.com/LLLin000/AsterNous/pkg/control"
	"github.com/LLLin000/AsterNous/pkg/host"
	astercorehost "github.com/LLLin000/AsterNous/pkg/host/astercore"
)

// bareVizHost implements only host.VizHost (NOT host.SceneIRHost) for negative tests.
type bareVizHost struct{}

func (bareVizHost) Catalog() (string, error)                      { return `{"components":[]}`, nil }
func (bareVizHost) Schema(string) (string, error)                 { return `{}`, nil }
func (bareVizHost) Compose(string, json.RawMessage) (string, error) { return `{}`, nil }
func (bareVizHost) Patch(string, string, float64) (string, error) { return `{}`, nil }
func (bareVizHost) CompileToAsterML(string) (string, error)       { return "", nil }

func setupSceneIRFixture(t *testing.T, sceneID string) (*host.Host, *VizTool, *ReadTool, *control.EventBus) {
	t.Helper()
	h := astercorehost.NewHost(nil, nil)
	bus := control.NewEventBus()
	t.Cleanup(bus.Close)
	tt := &toolTelemetry{Bus: bus}
	vt := &VizTool{Viz: h.Viz, Telemetry: tt}
	rt := &ReadTool{Docs: h.Docs, Viz: h.Viz, Workspace: h.Workspace, Telemetry: tt}

	composeArgs := map[string]any{
		"action":   "compose",
		"scene_id": sceneID,
		"spec": map[string]any{
			"title": "IR Bridge Test Scene",
			"state": []map[string]any{
				{"id": "vol", "label": "Volume", "type": "number", "value": 100, "unit": "uL"},
			},
			"derived": []map[string]any{
				{"id": "double_vol", "label": "Double", "expr": "vol * 2", "unit": "uL"},
			},
			"root": "root_col",
			"components": []map[string]any{
				{
					"id":       "root_col",
					"type":     "column",
					"label":    "Setup Column",
					"density":  "compact",
					"children": []string{"main_chart", "hero_fig", "hm_main"},
					"props": map[string]any{
						"gap": 12,
					},
				},
				{
					"id":    "main_chart",
					"type":  "chart",
					"label": "Volume Chart",
					"props": map[string]any{
						"title":   "Initial Chart",
						"x_label": "Group",
						"y_label": "uL",
					},
				},
				{
					"id":    "hero_fig",
					"type":  "figure",
					"label": "Schematic",
					"props": map[string]any{
						"id":     "hero_fig",
						"kind":   "figure",
						"schema": 1,
					},
				},
				{
					"id":    "hm_main",
					"type":  "plate_heatmap",
					"label": "Plate Readout",
				},
			},
		},
	}
	raw, err := json.Marshal(composeArgs)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := vt.InvokableRun(context.Background(), string(raw)); err != nil {
		t.Fatalf("compose scene failed: %v", err)
	}
	return h, vt, rt, bus
}

func TestReadSceneAndVizURIsAndVizGet(t *testing.T) {
	ctx := context.Background()
	h, vt, rt, _ := setupSceneIRFixture(t, "exp_scene_1")

	// 1. read scene://<id>
	outScene, err := rt.InvokableRun(ctx, `{"uri":"scene://exp_scene_1"}`)
	if err != nil {
		t.Fatalf("read scene:// failed: %v", err)
	}
	// 2. read viz://<id>
	outViz, err := rt.InvokableRun(ctx, `{"uri":"viz://exp_scene_1"}`)
	if err != nil {
		t.Fatalf("read viz:// failed: %v", err)
	}
	// 3. viz(action="get")
	outGet, err := vt.InvokableRun(ctx, `{"action":"get","scene_id":"exp_scene_1"}`)
	if err != nil {
		t.Fatalf("viz get failed: %v", err)
	}
	// 4. Production harness wiring where ReadTool has Docs/Workspace but nil Viz
	rtHarness := &ReadTool{Docs: h.Docs, Workspace: h.Workspace}
	outHarness, err := rtHarness.InvokableRun(ctx, `{"uri":"scene://exp_scene_1"}`)
	if err != nil {
		t.Fatalf("read scene:// via Docs/Workspace wiring failed: %v", err)
	}

	if outScene != outViz || outScene != outGet || outScene != outHarness {
		t.Fatalf("expected identical canonical IR across scene://, viz://, viz get, and Docs wiring\nscene=%s\nviz=%s\nget=%s", outScene, outViz, outGet)
	}

	var parsed struct {
		ir.DocumentIR
		LockedFields map[string][]string `json:"locked_fields"`
	}
	if err := json.Unmarshal([]byte(outGet), &parsed); err != nil {
		t.Fatalf("unmarshal IR: %v", err)
	}
	if parsed.SchemaVersion != ir.SchemaVersionV1 {
		t.Fatalf("unexpected schema_version %q", parsed.SchemaVersion)
	}
	if parsed.Rev == 0 {
		t.Fatalf("expected positive rev, got 0")
	}
	if parsed.Root != "root_col" {
		t.Fatalf("expected root_col, got %q", parsed.Root)
	}
	if len(parsed.LockedFields["hm_main"]) == 0 {
		t.Fatalf("expected locked_fields hint for hm_main, got %v", parsed.LockedFields)
	}

	// Negative cases: missing ID, missing scene, unsupported host
	if _, err := rt.InvokableRun(ctx, `{"uri":"scene://"}`); err == nil || !strings.Contains(err.Error(), "INVALID_URI") {
		t.Fatalf("expected INVALID_URI for empty scene://, got %v", err)
	}
	if _, err := rt.InvokableRun(ctx, `{"uri":"viz://nonexistent"}`); err == nil || !strings.Contains(err.Error(), "UNKNOWN_SCENE") {
		t.Fatalf("expected UNKNOWN_SCENE, got %v", err)
	}
	rtBare := &ReadTool{}
	if _, err := rtBare.InvokableRun(ctx, `{"uri":"scene://exp_scene_1"}`); err == nil || !strings.Contains(err.Error(), "SCENE_IR_UNAVAILABLE") {
		t.Fatalf("expected SCENE_IR_UNAVAILABLE, got %v", err)
	}
	vtBare := &VizTool{Viz: bareVizHost{}}
	if _, err := vtBare.InvokableRun(ctx, `{"action":"get","scene_id":"exp_scene_1"}`); err == nil || !strings.Contains(err.Error(), "SCENE_IR_UNAVAILABLE") {
		t.Fatalf("expected SCENE_IR_UNAVAILABLE from viz get, got %v", err)
	}
	if _, err := vtBare.InvokableRun(ctx, `{"action":"patch_ir","scene_id":"exp_scene_1","patch_batch":{"author":"agent","ops":[{"op":"set_prop","node_id":"main_chart","field":"title","value":"x"}]}}`); err == nil || !strings.Contains(err.Error(), "SCENE_IR_UNAVAILABLE") {
		t.Fatalf("expected SCENE_IR_UNAVAILABLE from viz patch_ir, got %v", err)
	}
}

func TestVizPatchIRIncrementalAndPreservesLayoutOverrides(t *testing.T) {
	ctx := context.Background()
	_, vt, rt, bus := setupSceneIRFixture(t, "exp_patch")

	ch, unsub := bus.Subscribe(8)
	defer unsub()

	// Get initial rev
	initRaw, err := rt.InvokableRun(ctx, `{"uri":"scene://exp_patch"}`)
	if err != nil {
		t.Fatal(err)
	}
	var initDoc ir.DocumentIR
	if err := json.Unmarshal([]byte(initRaw), &initDoc); err != nil {
		t.Fatal(err)
	}
	rev0 := initDoc.Rev

	// Step 1: Human sets layout overrides on main_chart.
	humanLayoutArgs := map[string]any{
		"action":   "patch_ir",
		"scene_id": "exp_patch",
		"patch_batch": map[string]any{
			"expect_rev": rev0,
			"author":     "human",
			"ops": []map[string]any{
				{
					"op":      "set_layout",
					"node_id": "main_chart",
					"value": map[string]any{
						"density":    "operate",
						"width_mode": "full",
						"col_span":   2,
						"collapsed":  false,
						"extra":      map[string]any{"pinned": true},
					},
				},
			},
		},
	}
	raw1, _ := json.Marshal(humanLayoutArgs)
	out1, err := vt.InvokableRun(ctx, string(raw1))
	if err != nil {
		t.Fatalf("human set_layout failed: %v", err)
	}
	var doc1 ir.DocumentIR
	if err := json.Unmarshal([]byte(out1), &doc1); err != nil {
		t.Fatal(err)
	}
	if doc1.Rev != rev0+1 {
		t.Fatalf("expected rev %d, got %d", rev0+1, doc1.Rev)
	}

	// Step 2: Agent patches ONLY main_chart.props.title; layout overrides & sibling props stay untouched!
	agentPropArgs := map[string]any{
		"action":   "patch_ir",
		"scene_id": "exp_patch",
		"patch_batch": map[string]any{
			"expect_rev": doc1.Rev,
			"author":     "agent",
			"ops": []map[string]any{
				{
					"op":      "set_prop",
					"node_id": "main_chart",
					"field":   "title",
					"value":   "Updated By Agent",
				},
			},
		},
	}
	raw2, _ := json.Marshal(agentPropArgs)
	out2, err := vt.InvokableRun(ctx, string(raw2))
	if err != nil {
		t.Fatalf("agent set_prop failed: %v", err)
	}
	var resp2 struct {
		ir.DocumentIR
		Summary struct {
			AppliedOps   int      `json:"applied_ops"`
			PrevRev      uint64   `json:"prev_rev"`
			Rev          uint64   `json:"rev"`
			Author       string   `json:"author"`
			ChangedNodes []string `json:"changed_nodes"`
		} `json:"summary"`
	}
	if err := json.Unmarshal([]byte(out2), &resp2); err != nil {
		t.Fatal(err)
	}
	if resp2.Rev != doc1.Rev+1 {
		t.Fatalf("expected rev %d, got %d", doc1.Rev+1, resp2.Rev)
	}
	if resp2.Summary.AppliedOps != 1 || resp2.Summary.PrevRev != doc1.Rev || resp2.Summary.Author != "agent" {
		t.Fatalf("unexpected summary: %+v", resp2.Summary)
	}
	chart := resp2.Nodes["main_chart"]
	if chart.Props["title"] != "Updated By Agent" {
		t.Fatalf("expected updated title, got %v", chart.Props["title"])
	}
	if chart.Props["y_label"] != "uL" {
		t.Fatalf("expected sibling prop y_label preserved, got %v", chart.Props["y_label"])
	}
	if chart.Layout.Density != ir.DensityOperate || chart.Layout.WidthMode != "full" || chart.Layout.ColSpan != 2 || chart.Layout.Extra["pinned"] != true {
		t.Fatalf("human layout overrides were clobbered: %+v", chart.Layout)
	}

	// Verify partial set_layout leaves sibling layout fields intact.
	partialLayoutArgs := map[string]any{
		"action":   "patch_ir",
		"scene_id": "exp_patch",
		"patch_batch": map[string]any{
			"expect_rev": resp2.Rev,
			"author":     "human",
			"ops": []map[string]any{
				{
					"op":      "set_layout",
					"node_id": "main_chart",
					"field":   "collapsed",
					"value":   true,
				},
			},
		},
	}
	raw3, _ := json.Marshal(partialLayoutArgs)
	out3, err := vt.InvokableRun(ctx, string(raw3))
	if err != nil {
		t.Fatalf("partial set_layout failed: %v", err)
	}
	var doc3 ir.DocumentIR
	if err := json.Unmarshal([]byte(out3), &doc3); err != nil {
		t.Fatal(err)
	}
	if !doc3.Nodes["main_chart"].Layout.Collapsed || doc3.Nodes["main_chart"].Layout.Density != ir.DensityOperate || doc3.Nodes["main_chart"].Layout.WidthMode != "full" {
		t.Fatalf("partial set_layout lost sibling fields: %+v", doc3.Nodes["main_chart"].Layout)
	}

	// Confirm EventSceneUpdated carried bumped rev.
	var sawUpdated bool
	for len(ch) > 0 {
		ev := <-ch
		if ev.Kind == control.EventSceneUpdated && ev.SceneID == "exp_patch" && ev.SceneRevision == doc3.Rev {
			sawUpdated = true
		}
	}
	if !sawUpdated {
		t.Fatalf("expected EventSceneUpdated with rev=%d", doc3.Rev)
	}
}

func TestVizPatchIRRejectionsAndAtomicity(t *testing.T) {
	ctx := context.Background()
	_, vt, rt, _ := setupSceneIRFixture(t, "exp_guards")

	initRaw, err := rt.InvokableRun(ctx, `{"uri":"scene://exp_guards"}`)
	if err != nil {
		t.Fatal(err)
	}
	var initDoc ir.DocumentIR
	if err := json.Unmarshal([]byte(initRaw), &initDoc); err != nil {
		t.Fatal(err)
	}
	rev := initDoc.Rev

	// 1. Stale expect_rev rejected
	_, err = vt.InvokableRun(ctx, `{"action":"patch_ir","scene_id":"exp_guards","patch_batch":{"expect_rev":999,"author":"agent","ops":[{"op":"set_prop","node_id":"main_chart","field":"title","value":"stale"}]}}`)
	if err == nil || !strings.Contains(err.Error(), "REV_CONFLICT") {
		t.Fatalf("expected REV_CONFLICT, got %v", err)
	}

	// 2. ScientificLocked field rejected (plate_heatmap.unit)
	_, err = vt.InvokableRun(ctx, `{"action":"patch_ir","scene_id":"exp_guards","patch_batch":{"author":"agent","ops":[{"op":"set_prop","node_id":"hm_main","field":"unit","value":"mL"}]}}`)
	if err == nil || !strings.Contains(err.Error(), "SCIENTIFIC_LOCKED") {
		t.Fatalf("expected SCIENTIFIC_LOCKED, got %v", err)
	}

	// 3. Unknown prop rejected
	_, err = vt.InvokableRun(ctx, `{"action":"patch_ir","scene_id":"exp_guards","patch_batch":{"author":"agent","ops":[{"op":"set_prop","node_id":"main_chart","field":"nonexistent_prop","value":"abc"}]}}`)
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "unknown prop") {
		t.Fatalf("expected unknown prop error, got %v", err)
	}

	// 4. Malformed binding rejected (zero silent rewrite)
	_, err = vt.InvokableRun(ctx, `{"action":"patch_ir","scene_id":"exp_guards","patch_batch":{"author":"agent","ops":[{"op":"rebind","node_id":"main_chart","field":"series","value":"not_a_binding"}]}}`)
	if err == nil || !strings.Contains(err.Error(), "VIZ_PATCH_ERROR") {
		t.Fatalf("expected binding validation error, got %v", err)
	}

	// 5. Unresolved $state binding rejected
	_, err = vt.InvokableRun(ctx, `{"action":"patch_ir","scene_id":"exp_guards","patch_batch":{"author":"agent","ops":[{"op":"rebind","node_id":"main_chart","field":"series","value":"$state.does_not_exist"}]}}`)
	if err == nil || !strings.Contains(err.Error(), "UNRESOLVED_BINDING_TARGET") {
		t.Fatalf("expected UNRESOLVED_BINDING_TARGET, got %v", err)
	}

	// 6. figure@1 structured scientific data binding guard
	_, err = vt.InvokableRun(ctx, `{"action":"patch_ir","scene_id":"exp_guards","patch_batch":{"author":"agent","ops":[{"op":"rebind","node_id":"hero_fig","field":"plate_layout","value":"$doc.plate_1.wells"}]}}`)
	if err == nil || !strings.Contains(err.Error(), "visual-only") {
		t.Fatalf("expected figure visual-only rejection, got %v", err)
	}

	// 7. Unknown JSON field in PatchBatch rejected (DisallowUnknownFields)
	_, err = vt.InvokableRun(ctx, `{"action":"patch_ir","scene_id":"exp_guards","patch_batch":{"author":"agent","bogus_key":true,"ops":[{"op":"set_prop","node_id":"main_chart","field":"title","value":"x"}]}}`)
	if err == nil || !strings.Contains(err.Error(), "INVALID_PATCH_BATCH") {
		t.Fatalf("expected INVALID_PATCH_BATCH for unknown field, got %v", err)
	}

	// 8. Slot cycle rejected and rolled back atomically
	_, err = vt.InvokableRun(ctx, `{"action":"patch_ir","scene_id":"exp_guards","patch_batch":{"author":"agent","ops":[
		{"op":"add_node","parent_id":"root_col","slot":"children","node":{"id":"child_card","def_id":"card","props":{"title":"Child"}}},
		{"op":"move_in_slot","node_id":"root_col","parent_id":"child_card","slot":"children","index":0}
	]}}`)
	if err == nil || !strings.Contains(err.Error(), "SLOT_CYCLE") {
		t.Fatalf("expected SLOT_CYCLE rejection, got %v", err)
	}

	// Verify none of the rejected ops mutated the document or bumped rev.
	afterRaw, err := rt.InvokableRun(ctx, `{"uri":"scene://exp_guards"}`)
	if err != nil {
		t.Fatal(err)
	}
	var afterDoc ir.DocumentIR
	if err := json.Unmarshal([]byte(afterRaw), &afterDoc); err != nil {
		t.Fatal(err)
	}
	if afterDoc.Rev != rev {
		t.Fatalf("rejected patches must not bump rev: before=%d after=%d", rev, afterDoc.Rev)
	}
	if _, leaked := afterDoc.Nodes["child_card"]; leaked {
		t.Fatalf("cyclic add_node leaked into committed document")
	}
	if afterDoc.Nodes["main_chart"].Props["title"] != "Initial Chart" {
		t.Fatalf("main_chart title unexpectedly changed: %v", afterDoc.Nodes["main_chart"].Props["title"])
	}
}

func TestVizCatalogRegistrySummaryAndTierFilters(t *testing.T) {
	ctx := context.Background()
	_, vt, _, _ := setupSceneIRFixture(t, "exp_cat")

	// Default catalog: backward-compatible + L3 default registry items + summary
	rawDefault, err := vt.InvokableRun(ctx, `{"action":"catalog"}`)
	if err != nil {
		t.Fatalf("viz catalog failed: %v", err)
	}
	var catDefault struct {
		Actions         []string         `json:"actions"`
		Components      []any            `json:"components"`
		DocModules      []any            `json:"doc_modules"`
		CatalogSummary  string           `json:"catalog_summary"`
		IncludeAdvanced bool             `json:"include_advanced"`
		RegistryItems   []map[string]any `json:"registry_items"`
	}
	if err := json.Unmarshal([]byte(rawDefault), &catDefault); err != nil {
		t.Fatalf("unmarshal default catalog: %v", err)
	}
	if len(catDefault.Components) == 0 || len(catDefault.DocModules) == 0 {
		t.Fatalf("expected backward-compatible components and doc_modules in catalog")
	}
	if !strings.Contains(catDefault.CatalogSummary, "# AsterViz Component Catalog") {
		t.Fatalf("expected CatalogPromptSummary digest, got %q", catDefault.CatalogSummary)
	}
	if catDefault.IncludeAdvanced {
		t.Fatalf("expected include_advanced=false by default")
	}
	for _, it := range catDefault.RegistryItems {
		if tier, _ := it["tier"].(string); tier == "L1" || tier == "L2" {
			origin, _ := it["origin"].(string)
			if origin == "builtin" {
				t.Fatalf("default catalog must hide builtin L1/L2 items, got %v", it)
			}
		}
	}

	// include_advanced=true includes L1/L2 builtins
	rawAdv, err := vt.InvokableRun(ctx, `{"action":"catalog","include_advanced":true}`)
	if err != nil {
		t.Fatalf("viz catalog include_advanced failed: %v", err)
	}
	var catAdv struct {
		RegistryItems []map[string]any `json:"registry_items"`
	}
	if err := json.Unmarshal([]byte(rawAdv), &catAdv); err != nil {
		t.Fatal(err)
	}
	if len(catAdv.RegistryItems) <= len(catDefault.RegistryItems) {
		t.Fatalf("expected include_advanced=true (%d) > default (%d)", len(catAdv.RegistryItems), len(catDefault.RegistryItems))
	}

	// tier="L1" returns only L1 items
	rawL1, err := vt.InvokableRun(ctx, `{"action":"catalog","tier":"L1"}`)
	if err != nil {
		t.Fatalf("viz catalog tier=L1 failed: %v", err)
	}
	var catL1 struct {
		TierFilter    string           `json:"tier_filter"`
		RegistryItems []map[string]any `json:"registry_items"`
	}
	if err := json.Unmarshal([]byte(rawL1), &catL1); err != nil {
		t.Fatal(err)
	}
	if catL1.TierFilter != "L1" || len(catL1.RegistryItems) == 0 {
		t.Fatalf("expected non-empty L1 items, got filter=%q len=%d", catL1.TierFilter, len(catL1.RegistryItems))
	}
	for _, it := range catL1.RegistryItems {
		if it["tier"] != "L1" {
			t.Fatalf("expected only L1 items, got %v", it)
		}
	}

	// Invalid tier rejected
	if _, err := vt.InvokableRun(ctx, `{"action":"catalog","tier":"L99"}`); err == nil || !strings.Contains(err.Error(), "INVALID_ARGS") {
		t.Fatalf("expected INVALID_ARGS for unsupported tier, got %v", err)
	}
}
