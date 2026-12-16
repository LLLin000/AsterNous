package aci

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LLLin000/AsterCore/asterdoc"
	"github.com/LLLin000/AsterNous/pkg/control"
	astercorehost "github.com/LLLin000/AsterNous/pkg/host/astercore"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

func openTestService(t *testing.T, initial string, modeLab bool) (*Service, string, func() string) {
	t.Helper()
	vault := t.TempDir()
	docPath := filepath.Join(vault, "exp.asterml")
	if err := os.WriteFile(docPath, []byte(initial), 0o644); err != nil {
		t.Fatalf("write doc: %v", err)
	}
	doc, err := tx.OpenLiveDocument(docPath)
	if err != nil {
		t.Fatalf("OpenLiveDocument: %v", err)
	}
	gate := tx.NewHarnessGate(vault, func(string) bool { return true })
	gate.ModeLab = modeLab
	h := astercorehost.NewHost(doc, gate)
	drafts, err := OpenDraftStore(vault, "test-sess")
	if err != nil {
		t.Fatalf("OpenDraftStore: %v", err)
	}
	svc := NewService(Config{
		Host:      h,
		Doc:       doc,
		Gate:      gate,
		Drafts:    drafts,
		SessionID: "test-sess",
	})
	readDisk := func() string {
		b, err := os.ReadFile(docPath)
		if err != nil {
			t.Fatalf("read disk: %v", err)
		}
		return string(b)
	}
	return svc, docPath, readDisk
}

const baseTestDoc = `---
asterml: "2.1"
kind: experiment
id: exp-test
title: Wave 1-2 ACI Test
---

#@ 1. Setup {#step-1}

Keep this prose verbatim.
`

func TestAll12ScientificACIActionsAndDraftCommit(t *testing.T) {
	ctx := context.Background()
	svc, _, readDisk := openTestService(t, baseTestDoc, false)

	// 1. discover_tools
	disc := svc.DiscoverTools(ctx, DiscoverToolsReq{Query: "cell seeding", TopK: 3})
	if !disc.OK {
		t.Fatalf("discover_tools failed: %+v", disc.Error)
	}

	// 2. create_plate with edge_blank and groups
	cp := svc.CreatePlate(ctx, CreatePlateReq{
		Title:     "96W Assay",
		Format:    96,
		EdgeBlank: true,
		Groups: []PlateGroupInput{
			{Name: "Vehicle", Role: "vehicle", IndependentN: 4, TechnicalRepeats: 3, WellsNeeded: 12},
			{Name: "Treat", Role: "treatment", IndependentN: 4, TechnicalRepeats: 3, WellsNeeded: 12},
		},
	})
	if !cp.OK || cp.Status != StatusCommitted {
		t.Fatalf("create_plate failed: status=%s err=%+v", cp.Status, cp.Error)
	}

	// 3. observe_workspace
	obs := svc.ObserveWorkspace(ctx, ObserveWorkspaceReq{})
	if !obs.OK || len(obs.ObjectRefs) < 2 {
		t.Fatalf("observe_workspace failed: %+v", obs)
	}

	// Find created plate ID.
	doc, err := asterdoc.Parse(readDisk())
	if err != nil {
		t.Fatalf("Parse after create_plate: %v", err)
	}
	var plateID string
	for _, m := range doc.Modules {
		if m.Kind == "plate" {
			plateID = m.ID
			break
		}
	}
	if plateID == "" {
		t.Fatal("expected created plate in document")
	}

	// 4. inspect_object
	ins := svc.InspectObject(ctx, InspectObjectReq{ObjectID: plateID})
	if !ins.OK {
		t.Fatalf("inspect_object(%s) failed: %+v", plateID, ins.Error)
	}

	// 5. assign_samples (case-insensitive wells & factors)
	as := svc.AssignSamples(ctx, AssignSamplesReq{
		PlateID:          plateID,
		GroupName:        "ExtraCtrl",
		GroupRole:        "control",
		IndependentN:     3,
		TechnicalRepeats: 1,
		Wells:            []string{"e2", "e3", "e4"},
		Role:             "sample",
		Factors:          map[string]string{"dose": "0 uM"},
	})
	if !as.OK {
		t.Fatalf("assign_samples failed: %+v", as.Error)
	}

	// 6. calculate_seeding (bound to plate via OperationTargetRef -> 27 non-blank wells)
	// First check chat_draft does NOT touch disk .asterml!
	beforeDisk := readDisk()
	seed := svc.CalculateSeeding(ctx, CalculateSeedingReq{
		Title:              "HUVEC Seeding",
		PlateID:            plateID,
		TargetScope:        "cell_seeded_wells",
		TargetCellsPerWell: 5000,
		VolumePerWellUL:    100,
		OveragePct:         10,
		SquareCounts:       []int{42, 48, 45, 45},
		DeadCounts:         []int{2, 3, 2, 3},
		DilutionFactor:     2,
	})
	if !seed.OK || seed.Status != StatusDraft || seed.Scope != ScopeChatDraft || seed.DraftWidget == nil {
		t.Fatalf("calculate_seeding draft failed: %+v", seed)
	}
	if readDisk() != beforeDisk {
		t.Fatal("chat_draft seeding unexpectedly mutated formal .asterml")
	}

	// Recompute draft widget (0 LLM calls) and verify formal doc still untouched.
	patched, err := svc.RecomputeDraftWidget(seed.DraftWidget.DraftID, map[string]any{"target_cells_per_well": 10000.0})
	if err != nil || patched == nil {
		t.Fatalf("RecomputeDraftWidget failed: %v", err)
	}
	if readDisk() != beforeDisk {
		t.Fatal("RecomputeDraftWidget unexpectedly mutated formal .asterml")
	}

	// Explicit commit of draft widget -> writes calculator@1 to formal doc!
	cResp := svc.CommitDraftWidget(ctx, seed.DraftWidget.DraftID, "")
	if !cResp.OK || cResp.Status != StatusCommitted || !cResp.DraftWidget.Committed {
		t.Fatalf("CommitDraftWidget failed: %+v (err=%+v)", cResp, cResp.Error)
	}
	if readDisk() == beforeDisk {
		t.Fatal("CommitDraftWidget did not persist to formal .asterml")
	}

	// 7. prepare_solution (1:N + C1V1 with μL normalization)
	sol := svc.PrepareSolution(ctx, PrepareSolutionReq{
		Mode:              "ratio_dilution",
		RatioDenom:        200,
		VolumePerTargetUL: 100,
		TargetCount:       24,
		OveragePct:        10,
	})
	if !sol.OK || sol.DraftWidget == nil {
		t.Fatalf("prepare_solution ratio failed: %+v", sol)
	}
	c1v1 := svc.PrepareSolution(ctx, PrepareSolutionReq{
		Mode:            "c1v1",
		StockConc:       10,
		StockUnit:       "mM",
		TargetConc:      50,
		TargetUnit:      "μM",
		FinalVolume:     5,
		FinalVolumeUnit: "mL",
	})
	if !c1v1.OK {
		t.Fatalf("prepare_solution c1v1 failed: %+v", c1v1)
	}
	resMap := c1v1.Result.(map[string]any)
	if resMap["stock_volume_ul"] != 25.0 {
		t.Fatalf("expected 25 uL stock, got %v", resMap["stock_volume_ul"])
	}

	// 8. serial_dilution using Native-style T05 parameters (never double-multiplying replicates)
	ser := svc.SerialDilution(ctx, SerialDilutionReq{
		TopConcentration:           100,
		ConcentrationUnit:          "μM",
		DilutionFactor:             2,
		Steps:                      6,
		IncludeZero:                true,
		VolumePerWellUL:            100,
		ReplicatesPerConcentration: 3,
		DeadVolumePerStepUL:        50,
		Mode:                       "minimal_waste",
	})
	if !ser.OK || ser.DraftWidget == nil {
		t.Fatalf("serial_dilution failed: %+v", ser.Error)
	}
	serRes := ser.Result.(map[string]any)
	if serRes["retained_per_step_ul"] != 350.0 || serRes["total_final_retained_ul"] != 2450.0 {
		t.Fatalf("expected 350 uL/step and 2450 uL total retained, got %+v", serRes)
	}
	if serRes["initial_stock_needed_ul"] != 344.53125 || serRes["total_diluent_ul"] != 2105.46875 {
		t.Fatalf("expected exact T05 344.53125 uL stock / 2105.46875 uL diluent, got %+v", serRes)
	}

	// Verify stable draft_id allows in-place revision update across turns without duplicating drafts.
	countBeforeDraftUpdate := len(svc.Drafts().List())
	waitSeed := svc.CalculateSeeding(ctx, CalculateSeedingReq{
		Title:              "InPlace Draft Update",
		TargetCellsPerWell: 5000,
		VolumePerWellUL:    100,
		TargetWellCount:    18,
		OveragePct:         10,
	})
	if !waitSeed.OK || waitSeed.Status != StatusDraftWaitingInput || waitSeed.DraftWidget == nil {
		t.Fatalf("expected draft_waiting_input, got %+v", waitSeed)
	}
	updatedSeed := svc.CalculateSeeding(ctx, CalculateSeedingReq{
		DraftID:            waitSeed.DraftWidget.DraftID,
		Title:              "InPlace Draft Update",
		TargetCellsPerWell: 5000,
		VolumePerWellUL:    100,
		TargetWellCount:    18,
		OveragePct:         10,
		SquareCounts:       []int{42, 48, 45, 45},
		DilutionFactor:     2,
	})
	if !updatedSeed.OK || updatedSeed.DraftWidget.DraftID != waitSeed.DraftWidget.DraftID {
		t.Fatalf("expected in-place update keeping draft_id=%s, got %+v", waitSeed.DraftWidget.DraftID, updatedSeed)
	}
	if len(svc.Drafts().List()) != countBeforeDraftUpdate+1 {
		t.Fatalf("expected only +1 draft entry after in-place update, got %d -> %d", countBeforeDraftUpdate, len(svc.Drafts().List()))
	}

	// 9. fit_standard_curve
	std := svc.FitStandardCurve(ctx, FitStandardCurveReq{
		Model: "ols",
		Standards: []StandardPointInput{
			{Conc: 0, Signal: 0.085}, {Conc: 125, Signal: 0.230}, {Conc: 250, Signal: 0.390},
			{Conc: 500, Signal: 0.710}, {Conc: 1000, Signal: 1.280}, {Conc: 2000, Signal: 2.210},
		},
		Unknowns: []UnknownSampleReq{
			{SampleID: "U1", Signal: 0.510},
			{SampleID: "U2", Signal: 2.450},
		},
	})
	if !std.OK || len(std.NextSteps) == 0 {
		t.Fatalf("fit_standard_curve expected out-of-range warning for U2: %+v", std)
	}
	if stdJSON := std.JSON(); strings.Contains(stdJSON, "MARSHAL_ERROR") || !strings.Contains(stdJSON, `"R2"`) {
		t.Fatalf("fit_standard_curve Response.JSON failed with zero-conc NaN: %s", stdJSON)
	}

	// 10. analyze_readout (dose_response)
	dr := svc.AnalyzeReadout(ctx, AnalyzeReadoutReq{
		Kind: "dose_response",
		DosePoints: []DosePointInput{
			{Dose: 0.01, Response: 98}, {Dose: 0.01, Response: 96}, {Dose: 0.01, Response: 97},
			{Dose: 0.1, Response: 91}, {Dose: 0.1, Response: 89}, {Dose: 0.1, Response: 90},
			{Dose: 1, Response: 54}, {Dose: 1, Response: 52}, {Dose: 1, Response: 50},
			{Dose: 10, Response: 18}, {Dose: 10, Response: 16}, {Dose: 10, Response: 17},
			{Dose: 100, Response: 6}, {Dose: 100, Response: 5}, {Dose: 100, Response: 7},
		},
	})
	if !dr.OK {
		t.Fatalf("analyze_readout dose_response failed: %+v", dr.Error)
	}

	// 11. insert_component (param_table)
	insComp := svc.InsertComponent(ctx, InsertComponentReq{
		Kind:  "param_table",
		Title: "Incubation Params",
		Props: map[string]any{
			"rows": []any{
				map[string]any{"key": "temp", "label": "Temperature", "value": 37, "unit": "°C"},
			},
		},
	})
	if !insComp.OK || len(insComp.ObjectRefs) == 0 {
		t.Fatalf("insert_component failed: %+v", insComp.Error)
	}
	ptID := insComp.ObjectRefs[0]

	// 12. update_component preserving sibling prose
	upd := svc.UpdateComponent(ctx, UpdateComponentReq{
		ModuleID: ptID,
		Props: map[string]any{
			"rows": []any{
				map[string]any{"key": "temp", "label": "Temperature", "value": 37.5, "unit": "°C"},
			},
		},
	})
	if !upd.OK {
		t.Fatalf("update_component failed: %+v", upd.Error)
	}
	diskNow := readDisk()
	if !strings.Contains(diskNow, "Keep this prose verbatim.") || !strings.Contains(diskNow, "37.5") {
		t.Fatalf("update_component lost prose or missed update:\n%s", diskNow)
	}

	// Verify BuildTools returns all 13 tools with valid JSON schemas.
	tools := BuildTools(svc, nil)
	if len(tools) != 13 {
		t.Fatalf("expected 13 ACI tools, got %d", len(tools))
	}
	for _, tl := range tools {
		info, ierr := tl.Info(ctx)
		if ierr != nil || info == nil || info.Name == "" {
			t.Fatalf("tool info error: %v", ierr)
		}
		if _, serr := info.ParamsOneOf.ToJSONSchema(); serr != nil {
			t.Fatalf("tool %s invalid JSON schema: %v", info.Name, serr)
		}
	}
	_, _ = json.Marshal(seed)
}

func TestFlatHeadingStepResolutionTitleAndCalculatorRows(t *testing.T) {
	ctx := context.Background()
	flatDoc := "---\nasterml: \"2.1\"\nkind: experiment\nid: flat-step-test\ntitle: HUVEC VEGF Stimulation Study\n---\n\n#@ 1. Experimental Plan {#step-1}\n\nReady for design.\n"
	svc, _, readDisk := openTestService(t, flatDoc, false)

	// 1. ObserveWorkspace reads frontmatter title, clears missing-title readiness warning,
	//    and separates empty step_containers from flat heading_steps.
	obs := svc.ObserveWorkspace(ctx, ObserveWorkspaceReq{})
	if !obs.OK {
		t.Fatalf("ObserveWorkspace failed: %+v", obs.Error)
	}
	obsMap := obs.Result.(map[string]any)
	if gotTitle, _ := obsMap["title"].(string); gotTitle != "HUVEC VEGF Stimulation Study" {
		t.Fatalf("expected frontmatter title, got %q", gotTitle)
	}
	rd := obsMap["readiness"].(map[string]any)
	if reason, _ := rd["incomplete_reason"].(string); reason != "" {
		t.Fatalf("expected empty incomplete_reason when title exists, got %q", reason)
	}
	if hs, ok := obsMap["heading_steps"].([]string); !ok || len(hs) == 0 {
		t.Fatalf("expected heading_steps populated, got %#v", obsMap["heading_steps"])
	}

	// 2. CreatePlate with step_id="step-1" on a flat heading-step doc succeeds at top level.
	cp := svc.CreatePlate(ctx, CreatePlateReq{
		Title:  "HUVEC 24-Well Plate",
		StepID: "step-1",
		Format: 24,
		Groups: []PlateGroupInput{
			{Name: "Vehicle", Role: "vehicle", IndependentN: 4, TechnicalRepeats: 3},
			{Name: "VEGF", Role: "treatment", IndependentN: 4, TechnicalRepeats: 3},
		},
	})
	if !cp.OK || cp.Status != StatusCommitted {
		t.Fatalf("expected CreatePlate(step_id=step-1) on flat heading step to succeed, got %+v", cp.Error)
	}

	// 3. PrepareSolution(commit=true) commits real formula rows without "100 mg" starter residue.
	sol := svc.PrepareSolution(ctx, PrepareSolutionReq{
		Title:             "1:100 VEGF Working Solution",
		Mode:              "ratio_dilution",
		RatioDenom:        100,
		VolumePerTargetUL: 200,
		TargetCount:       12,
		OveragePct:        10,
		StepID:            "step-1",
		Commit:            true,
	})
	if !sol.OK || sol.Status != StatusCommitted {
		t.Fatalf("PrepareSolution(commit=true) failed: %+v", sol.Error)
	}
	doc, err := asterdoc.Parse(readDisk())
	if err != nil {
		t.Fatalf("asterdoc.Parse: %v", err)
	}
	var calcMod *asterdoc.Module
	for i := range doc.Modules {
		if doc.Modules[i].Kind == "calculator" {
			calcMod = &doc.Modules[i]
			break
		}
	}
	if calcMod == nil {
		t.Fatal("expected committed calculator module")
	}
	calcRes := asterdoc.EvalCalculator(doc, calcMod.Data)
	if calcRes.Err != nil {
		t.Fatalf("EvalCalculator err: %v", calcRes.Err)
	}
	if strings.Contains(calcRes.Summary, "100 mg") {
		t.Fatalf("calculator summary unexpectedly retained 100 mg starter placeholder: %q", calcRes.Summary)
	}
	foundTotal, foundStock, foundDil := false, false, false
	for _, r := range calcRes.Rows {
		switch r.Label {
		case "配制总体积":
			foundTotal = r.Amount == 2640
		case "母液体积":
			foundStock = r.Amount == 26.4
		case "稀释液体积":
			foundDil = r.Amount == 2613.6
		}
	}
	if !foundTotal || !foundStock || !foundDil {
		t.Fatalf("expected EvalCalculator rows 2640 / 26.4 / 2613.6 uL, got %+v", calcRes.Rows)
	}
}

func TestPrepareSolutionScopeConflictMissingCountAndCommitTelemetry(t *testing.T) {
	ctx := context.Background()
	svc, _, readDisk := openTestService(t, baseTestDoc, false)

	// Create 24-well plate (12 Vehicle + 12 VEGF).
	cp := svc.CreatePlate(ctx, CreatePlateReq{
		Title:  "24-Well Plate",
		Format: 24,
		Groups: []PlateGroupInput{
			{Name: "Vehicle", Role: "vehicle", IndependentN: 4, TechnicalRepeats: 3},
			{Name: "VEGF", Role: "treatment", IndependentN: 4, TechnicalRepeats: 3},
		},
	})
	if !cp.OK {
		t.Fatalf("CreatePlate failed: %+v", cp.Error)
	}
	doc, _ := asterdoc.Parse(readDisk())
	var plateID, vegfGroupID string
	for _, m := range doc.Modules {
		if m.Kind == "plate" {
			plateID = m.ID
		}
	}
	for _, g := range doc.GroupList() {
		if strings.EqualFold(g.Name, "VEGF") {
			vegfGroupID = g.ID
		}
	}
	beforeDisk := readDisk()

	// 1. Passing whole 24-well plate_id with final_volume=2640 (12 wells) MUST return SCOPE_CONFLICT without writing disk.
	conflict := svc.PrepareSolution(ctx, PrepareSolutionReq{
		Mode:              "ratio_dilution",
		RatioDenom:        100,
		PlateID:           plateID,
		VolumePerTargetUL: 200,
		OveragePct:        10,
		FinalVolume:       2640,
		FinalVolumeUnit:   "uL",
		Commit:            true,
	})
	if conflict.OK || conflict.Error == nil || conflict.Error.Code != "SCOPE_CONFLICT" {
		t.Fatalf("expected SCOPE_CONFLICT when final_volume=2640 conflicts with 24-well plate scope, got %+v", conflict)
	}
	if readDisk() != beforeDisk {
		t.Fatal("SCOPE_CONFLICT unexpectedly modified formal document")
	}

	// 2. Passing matching subset group_ids + final_volume=2640 succeeds cleanly.
	scoped := svc.PrepareSolution(ctx, PrepareSolutionReq{
		Mode:              "ratio_dilution",
		RatioDenom:        100,
		PlateID:           plateID,
		TargetScope:       "specific_groups",
		GroupIDs:          []string{vegfGroupID},
		VolumePerTargetUL: 200,
		OveragePct:        10,
		FinalVolume:       2640,
		FinalVolumeUnit:   "uL",
	})
	if !scoped.OK {
		t.Fatalf("expected matching group_ids scope to succeed, got %+v", scoped.Error)
	}

	// 3. Standalone manual ratio_dilution with volume_per_target_ul but missing target_count returns MISSING_TARGET_COUNT.
	miss := svc.PrepareSolution(ctx, PrepareSolutionReq{
		Mode:              "ratio_dilution",
		RatioDenom:        200,
		VolumePerTargetUL: 100,
	})
	if miss.OK || miss.Error == nil || miss.Error.Code != "MISSING_TARGET_COUNT" {
		t.Fatalf("expected MISSING_TARGET_COUNT when target_count omitted in per-target mode, got %+v", miss)
	}

	// 4. Standalone total-volume ratio_dilution (final_volume only, volume_per_target_ul omitted) computes 2640 / 26.4 / 2613.6.
	totOnly := svc.PrepareSolution(ctx, PrepareSolutionReq{
		Mode:            "ratio_dilution",
		RatioDenom:      100,
		FinalVolume:     2640,
		FinalVolumeUnit: "uL",
	})
	if !totOnly.OK || totOnly.DraftWidget == nil {
		t.Fatalf("expected total-volume ratio_dilution to succeed, got %+v", totOnly.Error)
	}
	if !strings.Contains(string(totOnly.DraftWidget.ResultJSON), "26.4") || !strings.Contains(string(totOnly.DraftWidget.ResultJSON), "2613.6") {
		t.Fatalf("unexpected total-volume result JSON: %s", string(totOnly.DraftWidget.ResultJSON))
	}

	// 5. BuildTools EventToolResult propagates TxCommitted=true & TxAffectedIDs for prepare_solution(commit=true) and fit_standard_curve(commit=true).
	bus := control.NewEventBus()
	defer bus.Close()
	evCh, unsub := bus.Subscribe(64)
	defer unsub()
	tools := BuildTools(svc, &TelemetryHooks{Bus: bus})
	toolByName := map[string]func(string) (string, error){}
	for _, tl := range tools {
		info, _ := tl.Info(ctx)
		tlCopy := tl
		toolByName[info.Name] = func(args string) (string, error) {
			switch rt := tlCopy.(type) {
			case *aciReadOnlyTool:
				return rt.InvokableRun(ctx, args)
			case *aciComputeTool:
				return rt.InvokableRun(ctx, args)
			default:
				return "", nil
			}
		}
	}
	if _, err := toolByName["prepare_solution"](`{"mode":"ratio_dilution","ratio_denom":100,"final_volume":2640,"final_volume_unit":"uL","commit":true}`); err != nil {
		t.Fatalf("prepare_solution tool err: %v", err)
	}
	if _, err := toolByName["fit_standard_curve"](`{"model":"ols","standards":[{"conc":0,"signal":0.085},{"conc":125,"signal":0.23},{"conc":250,"signal":0.39},{"conc":500,"signal":0.71},{"conc":1000,"signal":1.28},{"conc":2000,"signal":2.21}],"unknowns":[{"sample_id":"U1","signal":0.51},{"sample_id":"U2","signal":2.45}],"commit":true}`); err != nil {
		t.Fatalf("fit_standard_curve tool err: %v", err)
	}
	var committedTools []string
	for len(committedTools) < 2 {
		ev := <-evCh
		if ev.Kind == control.EventToolResult {
			if !ev.TxCommitted || len(ev.TxAffectedIDs) == 0 {
				t.Fatalf("expected TxCommitted=true and non-empty TxAffectedIDs for %s, got %+v", ev.ToolName, ev)
			}
			committedTools = append(committedTools, ev.ToolName)
		}
	}
}
