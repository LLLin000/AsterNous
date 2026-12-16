package aci

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/LLLin000/AsterCore/asterdoc"
	"github.com/LLLin000/AsterNous/pkg/control"
	"github.com/cloudwego/eino/components/tool"
)

func testToolMap(ctx context.Context, svc *Service, bus *control.EventBus) map[string]tool.InvokableTool {
	var hooks *TelemetryHooks
	if bus != nil {
		hooks = &TelemetryHooks{Bus: bus}
	}
	tools := BuildTools(svc, hooks)
	byName := map[string]tool.InvokableTool{}
	for _, tl := range tools {
		info, _ := tl.Info(ctx)
		if inv, ok := tl.(tool.InvokableTool); ok {
			byName[info.Name] = inv
		}
	}
	return byName
}

func collectDraftEvents(evCh <-chan control.HarnessEvent) map[string]*DraftWidget {
	byID := map[string]*DraftWidget{}
	for len(evCh) > 0 {
		ev := <-evCh
		if ev.Kind == control.EventDraftWidgetUpdated && ev.DraftPayloadJSON != "" {
			var dw DraftWidget
			if err := json.Unmarshal([]byte(ev.DraftPayloadJSON), &dw); err == nil {
				byID[dw.DraftID] = &dw
			}
		}
	}
	return byID
}

func TestCommitDraftWidgetPreservesC1V1AndOperationTargetRef(t *testing.T) {
	ctx := context.Background()
	svc, _, readDisk := openTestService(t, baseTestDoc, false)

	cp := svc.CreatePlate(ctx, CreatePlateReq{
		Title:  "MCF7 Plate",
		Format: 24,
		Groups: []PlateGroupInput{
			{Name: "Control", Role: "vehicle", IndependentN: 3, TechnicalRepeats: 2},
			{Name: "Treated", Role: "treatment", IndependentN: 3, TechnicalRepeats: 2},
		},
	})
	if !cp.OK {
		t.Fatalf("CreatePlate failed: %+v", cp.Error)
	}
	doc, err := asterdoc.Parse(readDisk())
	if err != nil {
		t.Fatalf("asterdoc.Parse after CreatePlate: %v", err)
	}
	var plateID, treatedGroupID string
	for _, m := range doc.Modules {
		if m.Kind == "plate" {
			plateID = m.ID
		}
	}
	for _, g := range doc.GroupList() {
		if strings.EqualFold(g.Name, "Treated") {
			treatedGroupID = g.ID
		}
	}
	if plateID == "" || treatedGroupID == "" {
		t.Fatalf("expected plateID and treatedGroupID, got plate=%q group=%q", plateID, treatedGroupID)
	}

	bus := control.NewEventBus()
	defer bus.Close()
	evCh, unsub := bus.Subscribe(32)
	defer unsub()

	tools := testToolMap(ctx, svc, bus)
	argsBytes, _ := json.Marshal(map[string]any{
		"title":                "C1V1 Drug Dilution",
		"mode":                 "c1v1",
		"stock_conc":           10,
		"stock_unit":           "mM",
		"target_conc":          25,
		"target_unit":          "uM",
		"volume_per_target_ul": 200,
		"overage_pct":          10,
		"plate_id":             plateID,
		"target_scope":         "specific_groups",
		"group_ids":            []string{treatedGroupID},
		"commit":               false,
	})
	out, err := tools["prepare_solution"].InvokableRun(ctx, string(argsBytes))
	if err != nil {
		t.Fatalf("prepare_solution tool failed: %v", err)
	}
	var prepResp map[string]any
	if err := json.Unmarshal([]byte(out), &prepResp); err != nil {
		t.Fatalf("unmarshal prepare_solution output: %v", err)
	}
	draftID, _ := prepResp["draft_id"].(string)
	if draftID == "" {
		t.Fatalf("expected draft_id in prepare_solution response: %s", out)
	}

	drafts := collectDraftEvents(evCh)
	stored := drafts[draftID]
	if stored == nil || stored.TargetRef == nil {
		t.Fatalf("expected DraftWidget with TargetRef emitted to UI, got %+v", stored)
	}
	trBytes, _ := json.Marshal(stored.TargetRef)
	if !strings.Contains(string(trBytes), plateID) || !strings.Contains(string(trBytes), treatedGroupID) {
		t.Fatalf("expected DraftWidget.TargetRef to include plate %q and group %q, got %s", plateID, treatedGroupID, string(trBytes))
	}

	// Commit via CommitDraftWidget (Task 1: must preserve c1v1 mode + TargetRef, NOT hardcode ratio_dilution).
	committed := svc.CommitDraftWidget(ctx, draftID, "")
	if !committed.OK || committed.Status != StatusCommitted {
		t.Fatalf("CommitDraftWidget failed: %+v", committed.Error)
	}

	afterDoc, err := asterdoc.Parse(readDisk())
	if err != nil {
		t.Fatalf("asterdoc.Parse after CommitDraftWidget: %v", err)
	}
	var calcMod *asterdoc.Module
	for i := range afterDoc.Modules {
		if afterDoc.Modules[i].Kind == "calculator" {
			calcMod = &afterDoc.Modules[i]
		}
	}
	if calcMod == nil {
		t.Fatal("expected committed calculator module after CommitDraftWidget")
	}
	inp, _ := calcMod.Data["inputs"].(map[string]any)
	if inp == nil || inp["prep_mode"] != "c1v1" {
		t.Fatalf("expected committed calculator inputs.prep_mode='c1v1', got %+v (data=%+v)", inp, calcMod.Data)
	}
	if pr, _ := calcMod.Data["plate_ref"].(string); pr != plateID {
		t.Fatalf("expected top-level plate_ref=%q, got %q", plateID, pr)
	}
	if inp["target_scope"] != "specific_groups" {
		t.Fatalf("expected inputs.target_scope='specific_groups', got %+v", inp)
	}
	res := asterdoc.EvalCalculator(afterDoc, calcMod.Data)
	if res.Err != nil {
		t.Fatalf("EvalCalculator on committed c1v1 block failed: %v", res.Err)
	}
}

func TestStatefulDraftIDPatchInheritsParamsAndIncrementsRevision(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := openTestService(t, baseTestDoc, false)

	bus := control.NewEventBus()
	defer bus.Close()
	evCh, unsub := bus.Subscribe(32)
	defer unsub()

	tools := testToolMap(ctx, svc, bus)
	seenIDs := map[string]bool{}
	latest := map[string]*DraftWidget{}
	drain := func() {
		for id, dw := range collectDraftEvents(evCh) {
			seenIDs[id] = true
			latest[id] = dw
		}
	}

	// 1. calculate_seeding draft patch inherits target_well_count & stock_cells_per_ml.
	sOut1, err := tools["calculate_seeding"].InvokableRun(ctx, `{"target_cells_per_well":50000,"volume_per_well_ul":100,"target_well_count":24,"actual_stock_cells_per_ml":1500000,"overage_pct":10}`)
	if err != nil {
		t.Fatalf("calculate_seeding 1 err: %v", err)
	}
	drain()
	var m1 map[string]any
	_ = json.Unmarshal([]byte(sOut1), &m1)
	seedID, _ := m1["draft_id"].(string)
	if seedID == "" || latest[seedID] == nil || latest[seedID].Revision != 1 {
		t.Fatalf("expected seeding rev=1, out=%s dw=%+v", sOut1, latest[seedID])
	}
	sOut2, err := tools["calculate_seeding"].InvokableRun(ctx, `{"draft_id":"`+seedID+`","volume_per_well_ul":200}`)
	if err != nil {
		t.Fatalf("calculate_seeding 2 err: %v", err)
	}
	drain()
	dwSeed := latest[seedID]
	if dwSeed == nil || dwSeed.Revision != 2 {
		t.Fatalf("expected seeding Revision=2, out=%s dw=%+v", sOut2, dwSeed)
	}
	if !strings.Contains(string(dwSeed.InputJSON), `"TargetWellCount":24`) {
		t.Fatalf("patched seeding lost TargetWellCount=24: %s", string(dwSeed.InputJSON))
	}

	// 2. prepare_solution draft patch inherits mode=c1v1, stock_conc, target_conc.
	pOut1, err := tools["prepare_solution"].InvokableRun(ctx, `{"mode":"c1v1","stock_conc":10,"stock_unit":"mM","target_conc":100,"target_unit":"uM","final_volume":5000,"final_volume_unit":"uL"}`)
	if err != nil {
		t.Fatalf("prepare_solution 1 err: %v", err)
	}
	drain()
	var pm1 map[string]any
	_ = json.Unmarshal([]byte(pOut1), &pm1)
	prepID, _ := pm1["draft_id"].(string)
	if prepID == "" || latest[prepID] == nil || latest[prepID].Revision != 1 {
		t.Fatalf("expected prepare_solution rev=1, out=%s", pOut1)
	}
	if _, err := tools["prepare_solution"].InvokableRun(ctx, `{"draft_id":"`+prepID+`","final_volume":10000,"final_volume_unit":"uL"}`); err != nil {
		t.Fatalf("prepare_solution 2 err: %v", err)
	}
	drain()
	dwPrep := latest[prepID]
	if dwPrep == nil || dwPrep.Revision != 2 {
		t.Fatalf("expected prepare_solution Revision=2, got %+v", dwPrep)
	}

	// 3. serial_dilution draft patch inherits top_conc & dilution_factor & include_zero.
	dOut1, err := tools["serial_dilution"].InvokableRun(ctx, `{"top_conc":100,"conc_unit":"ug/mL","dilution_factor":2,"steps":6,"well_volume_ul":100,"replicates":2,"overage_pct":10,"include_zero":true}`)
	if err != nil {
		t.Fatalf("serial_dilution 1 err: %v", err)
	}
	drain()
	var dm1 map[string]any
	_ = json.Unmarshal([]byte(dOut1), &dm1)
	dilID, _ := dm1["draft_id"].(string)
	if dilID == "" || latest[dilID] == nil || latest[dilID].Revision != 1 {
		t.Fatalf("expected serial_dilution rev=1, out=%s", dOut1)
	}
	if _, err := tools["serial_dilution"].InvokableRun(ctx, `{"draft_id":"`+dilID+`","steps":8}`); err != nil {
		t.Fatalf("serial_dilution 2 err: %v", err)
	}
	drain()
	dwDil := latest[dilID]
	if dwDil == nil || dwDil.Revision != 2 {
		t.Fatalf("expected serial_dilution Revision=2, got %+v", dwDil)
	}
	if !strings.Contains(string(dwDil.InputJSON), `"IncludeZero":true`) {
		t.Fatalf("patched serial_dilution lost IncludeZero=true: %s", string(dwDil.InputJSON))
	}
	if len(seenIDs) != 3 {
		t.Fatalf("expected 3 unique DraftIDs across 6 calls (no duplicate drafts), got %d (%v)", len(seenIDs), seenIDs)
	}
}

func TestDualChannelToolResultReducesPayloadByAtLeast40Percent(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := openTestService(t, baseTestDoc, false)

	bus := control.NewEventBus()
	defer bus.Close()
	evCh, unsub := bus.Subscribe(32)
	defer unsub()

	tools := testToolMap(ctx, svc, bus)

	for _, tc := range []struct {
		name string
		tool string
		args string
	}{
		{
			name: "prepare_solution",
			tool: "prepare_solution",
			args: `{"mode":"c1v1","stock_conc":10,"stock_unit":"mM","target_conc":25,"target_unit":"uM","final_volume":10000,"final_volume_unit":"uL"}`,
		},
		{
			name: "serial_dilution",
			tool: "serial_dilution",
			args: `{"top_conc":100,"conc_unit":"ug/mL","dilution_factor":2,"steps":8,"well_volume_ul":100,"replicates":3,"overage_pct":10,"include_zero":true}`,
		},
		{
			name: "fit_standard_curve",
			tool: "fit_standard_curve",
			args: `{"model":"ols","standards":[{"conc":0,"signal":0.08},{"conc":125,"signal":0.23},{"conc":250,"signal":0.39},{"conc":500,"signal":0.71},{"conc":1000,"signal":1.28},{"conc":2000,"signal":2.21}],"unknowns":[{"sample_id":"U1","signal":0.51},{"sample_id":"U2","signal":1.05}]}`,
		},
	} {
		out, err := tools[tc.tool].InvokableRun(ctx, tc.args)
		if err != nil {
			t.Fatalf("%s tool run failed: %v", tc.name, err)
		}
		var parsed map[string]any
		if err := json.Unmarshal([]byte(out), &parsed); err != nil {
			t.Fatalf("%s tool output not valid JSON: %v", tc.name, err)
		}
		if _, hasDW := parsed["draft_widget"]; hasDW {
			t.Fatalf("%s LLM tool output must NOT include draft_widget blob: %s", tc.name, out)
		}
		if parsed["draft_id"] == nil || parsed["revision"] == nil {
			t.Fatalf("%s LLM tool output missing draft_id or revision: %s", tc.name, out)
		}

		draftID, _ := parsed["draft_id"].(string)
		drafts := collectDraftEvents(evCh)
		dw := drafts[draftID]
		if dw == nil {
			t.Fatalf("%s did not emit EventDraftWidgetUpdated for %q", tc.name, draftID)
		}

		fullResp := Response{
			OK:          true,
			Status:      dw.Status,
			Action:      tc.tool,
			Scope:       ScopeDocument,
			DraftID:     dw.DraftID,
			Revision:    dw.Revision,
			DraftStatus: dw.Status,
			DraftWidget: dw,
			Result:      json.RawMessage(dw.ResultJSON),
		}
		fullBytes := len(fullResp.JSON())
		modelBytes := len(out)
		reductionPct := float64(fullBytes-modelBytes) / float64(fullBytes) * 100.0
		t.Logf("%s payload reduction: full=%d bytes -> model=%d bytes (%.1f%% reduction)", tc.name, fullBytes, modelBytes, reductionPct)
		if reductionPct < 40.0 {
			t.Fatalf("%s expected >= 40%% payload reduction, got %.1f%% (full=%d model=%d)", tc.name, reductionPct, fullBytes, modelBytes)
		}
	}
}

func TestDiscoverCapabilitiesReturnsWave36OnDemand(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := openTestService(t, baseTestDoc, false)

	resp := svc.DiscoverCapabilities(ctx, DiscoverCapabilitiesReq{Component: "SC-04"})
	if !resp.OK {
		t.Fatalf("DiscoverCapabilities failed: %+v", resp.Error)
	}
	raw := resp.JSON()
	if !strings.Contains(raw, "SC-04") {
		t.Fatalf("expected SC-04 in DiscoverCapabilities output, got %s", raw)
	}
	if len(AllCapabilities()) < 30 {
		t.Fatalf("expected Wave 1-6 catalog >= 30 capabilities, got %d", len(AllCapabilities()))
	}
}
