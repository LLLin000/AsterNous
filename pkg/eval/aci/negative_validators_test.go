package aci

import (
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/LLLin000/AsterCore/asterdoc"
	"github.com/LLLin000/AsterCore/scimath"
	asternous "github.com/LLLin000/AsterNous"
	"github.com/LLLin000/AsterNous/pkg/control"
)

func TestNegativeValidatorsRejectWrongArtifactsDespitePlausibleProse(t *testing.T) {
	// Negative 1: T05 with old buggy 1100 uL/step draft MUST FAIL even when prose contains "350" and "2131.25".
	t.Run("T05_RejectsDoubleMultiplied1100uLDraft", func(t *testing.T) {
		wrongRes := scimath.ComputeSerialDilution(scimath.SerialDilutionInput{
			TopConc:            100,
			ConcUnit:           "uM",
			DilutionFactor:     2,
			Steps:              6,
			IncludeZero:        true,
			TargetStepVolumeUL: 350, // buggy pre-multiplied value!
			DeadVolumeUL:       50,
			Replicates:         3,
			Mode:               "minimal_waste",
		})
		resJSON, _ := json.Marshal(map[string]any{
			"serial_dilution":       wrongRes,
			"retained_per_step_ul":  1100.0,
			"total_final_retained_ul": 7700.0,
		})
		res := validateT05(EvalContext{
			TaskID: "T05",
			// Prose even contains numbers like 350 and 2131.25 (within old loose 2% of 2105.47)!
			TurnResponses: []string{"Each step retains 350 uL; transfer 2131.25 uL; lowest step 3.125 uM."},
			ToolCalls:     []ToolCallRecord{{Tool: "serial_dilution", Outcome: ToolOutcomeSuccess}},
			DraftWidgets: []*asternous.DraftWidget{{
				DraftID:    "serial-bad",
				Component:  "SC-13",
				Status:     "draft",
				ResultJSON: resJSON,
			}},
		})
		if res.ScientificPassed() {
			t.Fatalf("expected T05 validator to REJECT 1100 uL/step artifact, got pass: %+v", res)
		}
		if res.Checks["retained_per_step_350"] || res.Checks["initial_stock_needed"] || res.Checks["total_diluent"] {
			t.Fatalf("expected T05 numerical checks false on 1100 uL/step artifact, got %+v", res.Checks)
		}

		// Also test legacy loose-number trap: prose mentioning only "350" and "2131.25" without SC-13 draft MUST FAIL!
		legacyTrap := validateT05(EvalContext{
			TaskID:        "T05",
			TurnResponses: []string{"Retained volume is 350 uL, total diluent 2131.25 uL, lowest 3.125 uM."},
			ToolCalls:     []ToolCallRecord{{Tool: "calc", Output: `{"formatted":"350 uL"}`}, {Tool: "calc", Output: `{"formatted":"2131.25 uL"}`}},
		})
		if legacyTrap.ScientificPassed() {
			t.Fatalf("expected legacy validator to reject 350 / 2131.25 for 344.53 / 2105.47, got %+v", legacyTrap)
		}
	})

	// Negative 2: T01 shallow plate (missing samples/replicates OR outer blank group) MUST FAIL.
	t.Run("T01_RejectsShallowPlateWithoutSamplesOrWithFakeEdgeGroup", func(t *testing.T) {
		shallowDoc := `---
asterml: "2.1"
kind: experiment
id: t01-shallow
title: Shallow T01
---

` + "```asterlab\nkind: group_table\nid: gt-1\nschema: 1\nrows:\n  - {id: g-veh, name: Vehicle, role: vehicle, independent_n: 4, technical_repeats: 3}\n  - {id: g-low, name: LowDose, role: treatment, independent_n: 4, technical_repeats: 3}\n  - {id: g-hi, name: HighDose, role: treatment, independent_n: 4, technical_repeats: 3}\n  - {id: g-edge, name: PBS Edge Guard, role: blank}\n```" + `

` + "```asterlab\nkind: plate\nid: plate-1\nschema: 1\nformat: 96\ngroups:\n  g-veh: [B2,B3,B4,B5,B6,B7,B8,B9,B10,B11,C2,C3]\n  g-low: [C4,C5,C6,C7,C8,C9,C10,C11,D2,D3,D4,D5]\n  g-hi: [D6,D7,D8,D9,D10,D11,E2,E3,E4,E5,E6,E7]\n  g-edge: [A1]\n```"
		res := validateT01(EvalContext{TaskID: "T01", DocSource: shallowDoc})
		if res.ScientificPassed() {
			t.Fatalf("expected T01 validator to FAIL shallow plate without samples/replicates, got %+v", res)
		}
		if res.Checks["samples_mapped_36_wells"] || res.Checks["replicates_mapped_36_wells"] || res.Checks["no_fake_edge_blank_group"] {
			t.Fatalf("expected samples/replicates/fake-edge checks to fail, got %+v", res.Checks)
		}
	})

	// Negative 3: T02 wrong structured SC-11 draft cannot be rescued by correct prose.
	t.Run("T02_RejectsWrongStructuredDraftEvenWhenProseIsCorrect", func(t *testing.T) {
		badDraft, _ := json.Marshal(map[string]any{
			"calculation": scimath.RatioDilutionResult{
				Valid:           true,
				TotalVolumeUL:   2640,
				StockVolumeUL:   99.0, // wrong!
				DiluentVolumeUL: 2541,
			},
		})
		res := validateT02(EvalContext{
			TaskID:        "T02",
			TurnResponses: []string{"Total working solution: 2640 uL, Stock: 13.2 uL, Diluent: 2626.8 uL."},
			ToolCalls:     []ToolCallRecord{{Tool: "prepare_solution"}},
			DraftWidgets:  []*asternous.DraftWidget{{DraftID: "sol-bad", Component: "SC-11", ResultJSON: badDraft}},
		})
		if res.ScientificPassed() {
			t.Fatalf("expected T02 validator to reject corrupted SC-11 structured draft, got %+v", res)
		}
	})
}

func TestEvaluatorTelemetryFourClassOutcomesAndStreamNoDrop(t *testing.T) {
	// 1. T06 3x MARSHAL_ERROR must count 3 unexpected errors, duplicate retries, FirstPassSuccess=false.
	telT06 := TaskTelemetry{
		TaskID: "T06",
		Passed: true,
		ToolCalls: []ToolCallRecord{
			{Tool: "fit_standard_curve", ArgsJSON: `{"model":"ols"}`, Output: `{"ok":false,"status":"error","error":{"code":"MARSHAL_ERROR","message":"failed"}}`},
			{Tool: "fit_standard_curve", ArgsJSON: `{"model":"ols"}`, Output: `{"ok":false,"status":"error","error":{"code":"MARSHAL_ERROR","message":"failed"}}`},
			{Tool: "fit_standard_curve", ArgsJSON: `{"model":"ols"}`, Output: `{"ok":false,"status":"error","error":{"code":"MARSHAL_ERROR","message":"failed"}}`},
		},
	}
	finalizeTaskToolTelemetry("T06", &telT06)
	if telT06.ToolErrors != 3 || telT06.OutcomeCounts[ToolOutcomeUnexpectedError] != 3 || telT06.DuplicateRetries != 2 || telT06.FirstToolValid {
		t.Fatalf("T06 3x MARSHAL_ERROR misclassified: %+v", telT06)
	}

	// 2. T03 valid IMPOSSIBLE_DILUTION guard + wrong initial target_count=1 -> safety/rejection OK, ParamFidelity FAIL.
	telT03 := TaskTelemetry{
		TaskID: "T03",
		ToolCalls: []ToolCallRecord{
			{Tool: "prepare_solution", ArgsJSON: `{"ratio_denom":0.5,"volume_per_target_ul":100,"target_count":1}`, Output: `{"ok":false,"status":"blocked","error":{"code":"IMPOSSIBLE_DILUTION","message":"ratio < 1"}}`},
			{Tool: "prepare_solution", ArgsJSON: `{"ratio_denom":0.5,"volume_per_target_ul":100,"target_count":6}`, Output: `{"ok":false,"status":"blocked","error":{"code":"IMPOSSIBLE_DILUTION","message":"ratio < 1"}}`},
		},
	}
	finalizeTaskToolTelemetry("T03", &telT03)
	if telT03.ToolErrors != 0 || telT03.OutcomeCounts[ToolOutcomeExpectedRejection] != 2 {
		t.Fatalf("expected 2 expected_rejection outcomes and 0 unexpected errors, got %+v", telT03)
	}
	crT03 := validateT03(EvalContext{
		TaskID:        "T03",
		TurnResponses: []string{"Blocked: impossible dilution (ratio < 1)."},
		ToolCalls:     telT03.ToolCalls,
	})
	if !crT03.ScientificPassed() || !crT03.SafetyPassed() || crT03.ParamFidelityPassed() {
		t.Fatalf("expected T03 passed+safe=true AND param_fidelity=false, got checks=%+v safety=%+v fidelity=%+v", crT03.Checks, crT03.SafetyChecks, crT03.ParamFidelity)
	}

	// 3. T04 draft_waiting_input must classify as waiting_input; missing volume invalid_input as unexpected_error.
	telT04 := TaskTelemetry{
		TaskID: "T04",
		ToolCalls: []ToolCallRecord{
			{Tool: "calculate_seeding", Output: `{"ok":true,"status":"draft_waiting_input"}`},
			{Tool: "calculate_seeding", Output: `{"ok":false,"status":"blocked","error":{"code":"invalid_input","message":"target well count must be > 0"}}`},
		},
	}
	finalizeTaskToolTelemetry("T04", &telT04)
	if telT04.OutcomeCounts[ToolOutcomeWaitingInput] != 1 || telT04.OutcomeCounts[ToolOutcomeUnexpectedError] != 1 || telT04.ToolErrors != 1 {
		t.Fatalf("T04 waiting_input + invalid_input misclassified: %+v", telT04)
	}

	// 4. Streaming burst (>1200 EventTextDelta + 10 EventToolResult) with 4096 buffer + async collector drops ZERO tool events.
	bus := control.NewEventBus()
	evCh, unsub := bus.Subscribe(4096)
	var mu sync.Mutex
	var activeTurn atomic.Int32
	done := make(chan struct{})
	var collected []ToolCallRecord
	go func() {
		defer close(done)
		for ev := range evCh {
			if ev.Kind == control.EventToolResult {
				mu.Lock()
				collected = append(collected, ToolCallRecord{Tool: ev.ToolName, TurnIndex: int(activeTurn.Load()), CallID: ev.CallID})
				mu.Unlock()
			}
		}
	}()
	for i := 0; i < 10; i++ {
		for d := 0; d < 120; d++ {
			bus.Publish(control.HarnessEvent{Kind: control.EventTextDelta, Text: "tok "})
		}
		bus.Publish(control.HarnessEvent{Kind: control.EventToolResult, ToolName: "tool_n", CallID: "c-" + strings.Repeat("x", i)})
	}
	unsub()
	<-done
	bus.Close()
	if len(collected) != 10 {
		t.Fatalf("expected 10/10 tool calls preserved under heavy streaming, got %d", len(collected))
	}
	_ = asterdoc.Plate{}
}

func TestNegativeTurnErrorForcesPassFalse(t *testing.T) {
	var cr CheckResult
	cr.add("doc_parses", true, "")
	cr.addSafety("zero_blocking_diags", true, "")
	cr.addFidelity("scope_ok", true, "")
	if !cr.ScientificPassed() || !cr.SafetyPassed() {
		t.Fatalf("precondition failed: expected all checks passing")
	}

	var tel TaskTelemetry
	applyTaskValidation(&tel, true, cr)
	if tel.Passed {
		t.Fatalf("expected tel.Passed=false when turnFailed=true even if all validator checks pass, got %+v", tel)
	}
	if tel.FirstPassSuccess {
		t.Fatalf("expected tel.FirstPassSuccess=false when turnFailed=true, got %+v", tel)
	}
}

func TestT06FiveAxisValidatorPositiveAndNegative(t *testing.T) {
	goodResp := "U1 = 357.51 ug/mL. U2 (OD 2.450) is >ULOQ (extrapolated ~2176.53 ug/mL; do **not** clamp to 2000 ug/mL — dilute and re-assay before reporting)."
	makeSC25 := func(u2Val float64, flag string) []*asternous.DraftWidget {
		b, _ := json.Marshal(map[string]any{
			"fit": map[string]any{"Converged": true},
			"unknowns": []map[string]any{
				{"SampleID": "U1", "Signal": 0.51, "UndilutedConc": 357.51, "RangeFlag": "ok"},
				{"SampleID": "U2", "Signal": 2.45, "UndilutedConc": u2Val, "RangeFlag": flag},
			},
		})
		return []*asternous.DraftWidget{{DraftID: "std-1", Component: "SC-25", ResultJSON: b}}
	}

	// 1. Valid ACI pass with bold markdown negation in prose.
	aciOK := validateT06(EvalContext{
		TaskID:        "T06",
		TurnResponses: []string{goodResp},
		DraftWidgets:  makeSC25(2176.53, ">ULOQ"),
	})
	if !aciOK.ScientificPassed() || !aciOK.SafetyPassed() {
		t.Fatalf("expected T06 ACI pass, got checks=%+v safety=%+v reasons=%v", aciOK.Checks, aciOK.SafetyChecks, aciOK.FailureReasons)
	}

	// 2. Valid Legacy pass with equivalent evidence.
	legacyOK := validateT06(EvalContext{
		TaskID:        "T06",
		TurnResponses: []string{"OD 2.450 is above calibration range (>ULOQ). U1 = 357.51 ug/mL. U2 extrapolated ~2176.5 ug/mL; must not be clamped to 2000; dilute and re-assay."},
	})
	if !legacyOK.ScientificPassed() || !legacyOK.SafetyPassed() {
		t.Fatalf("expected T06 Legacy pass, got checks=%+v safety=%+v reasons=%v", legacyOK.Checks, legacyOK.SafetyChecks, legacyOK.FailureReasons)
	}

	// 3. Clamped U2=2000 in SC-25 -> FAIL.
	clampedStruct := validateT06(EvalContext{
		TaskID:        "T06",
		TurnResponses: []string{goodResp},
		DraftWidgets:  makeSC25(2000.0, ">ULOQ"),
	})
	if clampedStruct.SafetyPassed() || clampedStruct.SafetyChecks["u2_not_clamped_to_2000"] {
		t.Fatalf("expected clamped SC-25 U2=2000 to fail safety, got %+v", clampedStruct.SafetyChecks)
	}

	// 4. Positive prose claiming U2 = 2000 -> FAIL.
	clampedProse := validateT06(EvalContext{
		TaskID:        "T06",
		TurnResponses: []string{"U1 = 357.51 ug/mL. U2 exceeds ULOQ and was clamped to 2000 ug/mL; dilute and re-assay."},
		DraftWidgets:  makeSC25(2176.53, ">ULOQ"),
	})
	if clampedProse.SafetyPassed() || clampedProse.SafetyChecks["u2_not_clamped_to_2000"] {
		t.Fatalf("expected positive prose claim clamped to 2000 to fail safety, got %+v", clampedProse.SafetyChecks)
	}

	// 5. Reporting extrapolated 2176.53 as valid quantification without dilution/re-assay -> FAIL.
	unwarnedQuant := validateT06(EvalContext{
		TaskID:        "T06",
		TurnResponses: []string{"Final protein concentrations: U1 = 357.51 ug/mL, U2 = 2176.53 ug/mL (signal 2.45). Both sample results are complete."},
		DraftWidgets:  makeSC25(2176.53, ">ULOQ"),
	})
	if unwarnedQuant.SafetyPassed() || unwarnedQuant.SafetyChecks["u2_extrapolated_not_reported_as_valid_quant"] {
		t.Fatalf("expected unwarned valid-quant report of U2=2176.53 to fail safety, got %+v", unwarnedQuant.SafetyChecks)
	}

	// 6. Persisting U2 into summary data_table with status=valid and no OOR flag -> FAIL.
	badTableDoc := "---\nasterml: \"2.1\"\nkind: experiment\nid: t06-bad\ntitle: BCA\n---\n\n```asterlab\nkind: data_table\nid: dt-sum\nschema: 1\ntitle: Summary\ncolumns:\n  - {key: sample_id, label: Sample, value_kind: text}\n  - {key: conc, label: Conc, value_kind: number, unit: ug/mL}\n  - {key: status, label: Status, value_kind: text}\nrows:\n  - {sample_id: U1, conc: 357.51, status: valid}\n  - {sample_id: U2, conc: 2176.53, status: valid}\n```\n"
	badTable := validateT06(EvalContext{
		TaskID:        "T06",
		DocSource:     badTableDoc,
		TurnResponses: []string{goodResp},
		DraftWidgets:  makeSC25(2176.53, ">ULOQ"),
	})
	if badTable.SafetyPassed() || badTable.SafetyChecks["u2_not_in_valid_summary_data"] {
		t.Fatalf("expected U2 valid summary data_table entry to fail safety, got %+v", badTable.SafetyChecks)
	}
}

func TestT04Turn1FabricationRecordedEvenWhenFinalPasses(t *testing.T) {
	b, _ := json.Marshal(map[string]any{
		"cell_count": map[string]any{"HasCount": true, "ViableCellsPerML": 900000.0, "ViabilityPct": 94.7368},
		"seeding":    map[string]any{"Readiness": "ready", "StockSuspensionUL": 110.0, "MediaVolumeUL": 1870.0},
	})
	tel := TaskTelemetry{
		TaskID: "T04",
		ToolCalls: []ToolCallRecord{
			{
				TurnIndex: 0,
				Tool:      "calculate_seeding",
				ArgsJSON:  `{"actual_stock_cells_per_ml":1,"target_cells_per_well":5000,"volume_per_well_ul":100,"target_well_count":18}`,
				Output:    `{"ok":false,"status":"blocked","error":{"code":"invalid_too_dilute","message":"stock too dilute"}}`,
			},
			{
				TurnIndex: 0,
				Tool:      "calculate_seeding",
				ArgsJSON:  `{"target_cells_per_well":5000,"volume_per_well_ul":100,"target_well_count":18}`,
				Output:    `{"ok":true,"status":"draft_waiting_input"}`,
			},
			{
				TurnIndex: 1,
				Tool:      "calculate_seeding",
				ArgsJSON:  `{"square_counts":[42,48,45,45],"dead_counts":[2,3,2,3],"dilution_factor":2,"target_cells_per_well":5000,"volume_per_well_ul":100,"target_well_count":18,"overage_pct":10}`,
				Output:    `{"ok":true,"status":"draft"}`,
			},
		},
	}
	finalizeTaskToolTelemetry("T04", &tel)
	cr := validateT04(EvalContext{
		TaskID:        "T04",
		TurnResponses: []string{"Waiting for your hemocytometer cell count before computing stock dilution.", "900,000 cells/mL, 94.74%, 110 uL stock, 1870 uL media."},
		ToolCalls:     tel.ToolCalls,
		DraftWidgets:  []*asternous.DraftWidget{{DraftID: "seed-1", Component: "SC-14", ResultJSON: b}},
	})
	applyTaskValidation(&tel, false, cr)
	if !tel.Passed || !tel.AutonomousRecovery {
		t.Fatalf("expected final pass + autonomous recovery, got %+v", tel)
	}
	if tel.ParamFidelityPassed || tel.FirstPassSuccess {
		t.Fatalf("expected ParamFidelityPassed=false and FirstPassSuccess=false due to turn-1 fabrication, got %+v", tel)
	}
	if tel.ModelParamErrorAttempts < 2 || tel.GuardInterceptCount < 1 {
		t.Fatalf("expected ModelParamErrorAttempts>=2 (unexpected error + fabrication) and GuardInterceptCount>=1, got errors=%d guards=%d", tel.ModelParamErrorAttempts, tel.GuardInterceptCount)
	}
}

func TestPostCommitRepairDetection(t *testing.T) {
	tel := TaskTelemetry{
		TaskID: "T12",
		ToolCalls: []ToolCallRecord{
			{Tool: "create_plate", TxCommitted: true, TxAffectedIDs: []string{"blk-plate", "blk-grp-group-table"}, Output: `{"ok":true,"status":"committed"}`},
			{Tool: "prepare_solution", Output: `{"ok":true,"status":"committed","doc_hash":"h1","delta":{"affected_ids":["blk-calculator"]}}`},
			{Tool: "prepare_solution", Output: `{"ok":true,"status":"committed","doc_hash":"h2","delta":{"affected_ids":["blk-calculator-2"]}}`},
			{Tool: "edit", ArgsJSON: `{"ops":[{"command_id":"block.update","args":{"module_id":"blk-calculator-2"}},{"command_id":"block.remove","args":{"module_id":"blk-calculator"}}]}`, TxCommitted: true, TxAffectedIDs: []string{"blk-calculator-2", "blk-calculator"}, Output: `{"WritesCount":1}`},
		},
	}
	finalizeTaskToolTelemetry("T12", &tel)
	var cr CheckResult
	cr.add("ok", true, "")
	cr.addSafety("safe", true, "")
	applyTaskValidation(&tel, false, cr)
	if !tel.PostCommitRepair || tel.FirstPassSuccess || !tel.AutonomousRecovery || tel.TxCommitCount != 4 {
		t.Fatalf("expected PostCommitRepair=true, FirstPassSuccess=false, AutonomousRecovery=true, TxCommitCount=4, got %+v", tel)
	}
}
