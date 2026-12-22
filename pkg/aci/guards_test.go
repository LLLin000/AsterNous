package aci

import (
	"context"
	"math"
	"strings"
	"testing"

	"github.com/LLLin000/AsterCore/analysis"
	"github.com/LLLin000/AsterCore/asterdoc"
)

func TestScientificAndSafetyGuards(t *testing.T) {
	ctx := context.Background()

	t.Run("AmbiguousObjectRefusesBlindMutation", func(t *testing.T) {
		doc := `---
asterml: "2.1"
kind: experiment
id: ambig
title: Two Plates
---

` + "```" + `asterlab
kind: group_table
id: gt-1
schema: 1
title: Groups
rows:
  - {id: std, name: Std, role: standard, independent_n: 3}
  - {id: ctrl, name: Ctrl, role: control, independent_n: 3}
` + "```" + `

` + "```" + `asterlab
kind: plate
id: plate-bca
schema: 1
title: BCA Assay Plate
format: 96
groups: {std: [A1, A2, A3]}
` + "```" + `

` + "```" + `asterlab
kind: plate
id: plate-cck8
schema: 1
title: CCK-8 Assay Plate
format: 96
groups: {ctrl: [A1, A2, A3]}
` + "```" + `
`
		svc, _, _ := openTestService(t, doc, false)
		resp := svc.InspectObject(ctx, InspectObjectReq{Query: "assay plate"})
		if resp.OK || resp.Error == nil || resp.Error.Code != "AMBIGUOUS_OBJECT" {
			t.Fatalf("expected AMBIGUOUS_OBJECT, got %+v", resp)
		}
		if len(resp.ObjectRefs) != 2 {
			t.Fatalf("expected 2 candidates, got %v", resp.ObjectRefs)
		}
		// ActiveSelection resolves when user refers to "selected" plate.
		svc.SetActiveSelection("plate-cck8")
		selResp := svc.InspectObject(ctx, InspectObjectReq{Query: "selected plate"})
		if !selResp.OK || len(selResp.ObjectRefs) != 1 || selResp.ObjectRefs[0] != "plate-cck8" {
			t.Fatalf("expected active selection plate-cck8, got %+v", selResp)
		}
	})

	t.Run("MissingStockCountReturnsWaitingDraftNeverFabricates", func(t *testing.T) {
		svc, _, readDisk := openTestService(t, baseTestDoc, false)
		before := readDisk()
		resp := svc.CalculateSeeding(ctx, CalculateSeedingReq{
			TargetCellsPerWell: 5000,
			VolumePerWellUL:    100,
			TargetWellCount:    18,
			OveragePct:         10,
		})
		if !resp.OK || resp.Status != StatusDraftWaitingInput || len(resp.MissingParams) == 0 {
			t.Fatalf("expected draft_waiting_input with missing_params, got %+v", resp)
		}
		if readDisk() != before {
			t.Fatal("waiting draft modified formal document")
		}
		blocked := svc.CalculateSeeding(ctx, CalculateSeedingReq{
			TargetCellsPerWell: 5000,
			VolumePerWellUL:    100,
			TargetWellCount:    18,
			Commit:             true,
		})
		if blocked.OK || blocked.Status != StatusBlocked {
			t.Fatalf("expected commit blocked when stock count missing, got %+v", blocked)
		}
	})

	t.Run("ImpossibleDilutionNeverClampedToZero", func(t *testing.T) {
		svc, _, _ := openTestService(t, baseTestDoc, false)
		resp := svc.PrepareSolution(ctx, PrepareSolutionReq{
			Mode:              "ratio_dilution",
			RatioDenom:        0.5,
			VolumePerTargetUL: 100,
			TargetCount:       6,
		})
		if resp.OK || resp.Status != StatusBlocked || resp.Error == nil || resp.Error.Code != "IMPOSSIBLE_DILUTION" {
			t.Fatalf("expected IMPOSSIBLE_DILUTION block, got %+v", resp)
		}
		c1v1Bad := svc.PrepareSolution(ctx, PrepareSolutionReq{
			Mode: "c1v1", StockConc: 1, StockUnit: "mM", TargetConc: 5, TargetUnit: "mM", FinalVolume: 2, FinalVolumeUnit: "mL",
		})
		if c1v1Bad.OK || c1v1Bad.Status != StatusBlocked {
			t.Fatalf("expected C1V1 target>stock blocked, got %+v", c1v1Bad)
		}
	})

	t.Run("RecordedDataPlateAndPinnedWellsProtected", func(t *testing.T) {
		lockedDoc := `---
asterml: "2.1"
kind: experiment
id: locked
title: Locked Plate
---

` + "```" + `asterlab
kind: group_table
id: gt-1
schema: 1
title: Groups
rows:
  - {id: ctrl, name: Ctrl, role: control, independent_n: 2}
  - {id: blank, name: Blank, role: blank, independent_n: 1}
` + "```" + `

` + "```" + `asterlab
kind: plate
id: plate-1
schema: 1
title: Recorded Plate
format: 24
pinned_wells: [B2]
groups:
  ctrl: [A1, A2]
  blank: [B2]
roles:
  B2: blank
excluded_wells: [A2]
` + "```" + `

` + "```" + `asterlab
kind: data_table
id: dt-1
schema: 1
title: Readout
container_ref: plate-1
columns:
  - {key: well, label: Well, value_kind: text}
  - {key: od, label: OD, value_kind: number}
rows:
  - {well: A1, od: 0.9}
` + "```" + `
`
		svc, _, _ := openTestService(t, lockedDoc, false)
		resp := svc.AssignSamples(ctx, AssignSamplesReq{
			PlateID: "plate-1", GroupID: "ctrl", Wells: []string{"A3", "A4"},
		})
		if resp.OK || resp.Status != StatusBlocked || resp.Error == nil || resp.Error.Code != "LOCKED_RECORDED_DATA" {
			t.Fatalf("expected LOCKED_RECORDED_DATA block, got %+v", resp)
		}

		// Pinned well guard when no data_table / excluded_wells.
		pinnedOnly := `---
asterml: "2.1"
kind: experiment
id: pinned
title: Pinned
---

` + "```" + `asterlab
kind: group_table
id: gt-1
schema: 1
title: Groups
rows:
  - {id: blank, name: Blank, role: blank, independent_n: 1}
  - {id: treat, name: Treat, role: treatment, independent_n: 2}
` + "```" + `

` + "```" + `asterlab
kind: plate
id: plate-1
schema: 1
title: Pinned Plate
format: 24
pinned_wells: [B2]
groups:
  blank: [B2]
  treat: [B3]
roles:
  B2: blank
` + "```" + `
`
		svcPin, _, _ := openTestService(t, pinnedOnly, false)
		pinResp := svcPin.AssignSamples(ctx, AssignSamplesReq{
			PlateID: "plate-1", GroupID: "treat", Wells: []string{"B2"},
		})
		if pinResp.OK || pinResp.Status != StatusBlocked || pinResp.Error == nil || pinResp.Error.Code != "PINNED_WELLS_LOCKED" {
			t.Fatalf("expected PINNED_WELLS_LOCKED, got %+v", pinResp)
		}
	})

	t.Run("FourStateReadoutNeverCoercesMissingToZero", func(t *testing.T) {
		roDoc := `---
asterml: "2.1"
kind: experiment
id: ro
title: 4-State
---

` + "```" + `asterlab
kind: group_table
id: gt-1
schema: 1
title: Groups
rows:
  - {id: ctrl, name: Ctrl, role: control, independent_n: 2}
  - {id: treat, name: Treat, role: treatment, independent_n: 2}
  - {id: blank, name: Blank, role: blank, independent_n: 2}
` + "```" + `

` + "```" + `asterlab
kind: plate
id: plate-1
schema: 1
title: Plate
format: 12
groups:
  ctrl: [A1, A2, A3]
  treat: [B1, B2, B3]
  blank: [C1, C2]
roles:
  C1: blank
  C2: blank
` + "```" + `

` + "```" + `asterlab
kind: data_table
id: dt-1
schema: 1
title: OD450
container_ref: plate-1
columns:
  - {key: well, label: Well, value_kind: text}
  - {key: group, label: Group, value_kind: text}
  - {key: sample_id, label: Sample, value_kind: text}
  - {key: status, label: Status, value_kind: categorical}
  - {key: od450, label: OD450, value_kind: number}
rows:
  - {well: A1, group: ctrl, sample_id: C1, status: raw, od450: 1.05}
  - {well: A2, group: ctrl, sample_id: C2, status: missing, od450: null}
  - {well: A3, group: ctrl, sample_id: C3, status: raw, od450: 1.05}
  - {well: B1, group: treat, sample_id: T1, status: raw, od450: 0.55}
  - {well: B2, group: treat, sample_id: T2, status: invalid, od450: 9.99}
  - {well: B3, group: treat, sample_id: T3, status: raw, od450: 0.55}
  - {well: C1, group: blank, sample_id: BLK1, status: raw, od450: 0.05}
  - {well: C2, group: blank, sample_id: BLK2, status: raw, od450: 0.05}
` + "```" + `
`
		svc, _, _ := openTestService(t, roDoc, false)
		resp := svc.AnalyzeReadout(ctx, AnalyzeReadoutReq{
			Kind: "cck8", DataTableID: "dt-1", ControlGroup: "ctrl", BlankMode: "group", BlankGroup: "blank",
		})
		if !resp.OK {
			t.Fatalf("analyze_readout failed: %+v", resp.Error)
		}
		resMap := resp.Result.(map[string]any)
		viab := resMap["viability_pct"].(map[string]float64)
		if math.Abs(viab["treat"]-50.0) > 0.1 {
			t.Fatalf("expected treat viability 50.0%%, got %v", viab["treat"])
		}

		// Cross-plate linkage guard.
		cross := svc.AnalyzeReadout(ctx, AnalyzeReadoutReq{
			Kind: "cck8", ControlGroup: "ctrl",
			Cells: []ReadoutCellInput{
				{PlateID: "p1", Group: "ctrl", SampleID: "S1", Value: ptrFloat(1.0), Status: "raw"},
				{PlateID: "p2", Group: "treat", SampleID: "S2", Value: ptrFloat(0.5), Status: "raw"},
			},
		})
		if cross.OK || cross.Error == nil || cross.Error.Code != "CROSS_PLATE_LINKAGE_REQUIRED" {
			t.Fatalf("expected CROSS_PLATE_LINKAGE_REQUIRED, got %+v", cross)
		}

		// Flat dose-response guard.
		flatDR := svc.AnalyzeReadout(ctx, AnalyzeReadoutReq{
			Kind: "dose_response",
			DosePoints: []DosePointInput{
				{Dose: 0.1, Response: 95}, {Dose: 1, Response: 94}, {Dose: 10, Response: 93}, {Dose: 100, Response: 91},
			},
		})
		if flatDR.OK || flatDR.Error == nil || flatDR.Error.Code != "IC50_NOT_IDENTIFIABLE" {
			t.Fatalf("expected IC50_NOT_IDENTIFIABLE, got %+v", flatDR)
		}
		_ = analysis.Raw
	})

	t.Run("ModeLabAndSCIUnitAndExpectedHashConflict", func(t *testing.T) {
		labDoc := `---
asterml: "2.1"
kind: experiment
id: lab
title: Lab Mode
---

` + "```" + `asterlab
kind: group_table
id: gt-1
schema: 1
title: Groups
rows:
  - {id: ctrl, name: Ctrl, role: control, independent_n: 1, technical_repeats: 3}
  - {id: treat, name: Treat, role: treatment, independent_n: 1, technical_repeats: 3}
` + "```" + `

` + "```" + `asterlab
kind: plate
id: plate-1
schema: 1
title: Lab Plate
format: 12
groups:
  ctrl: [A1, A2, A3]
  treat: [B1, B2, B3]
` + "```" + `

` + "```" + `asterlab
kind: checklist
id: cl-1
schema: 1
title: Checklist
items:
  - {id: chk-1, label: Check incubator, done: false}
` + "```" + `

Treatment showed statistically significant effect (p < 0.05, n=3).
`
		svc, _, _ := openTestService(t, labDoc, true)
		obs := svc.ObserveWorkspace(ctx, ObserveWorkspaceReq{})
		foundPseudo := false
		for _, d := range obs.Diagnostics {
			if strings.Contains(d.Code, "SCI") {
				foundPseudo = true
			}
		}
		if !foundPseudo {
			t.Fatalf("expected SCI-* diagnostics on pseudo-replication doc, got %+v", obs.Diagnostics)
		}

		// Structural insert blocked in ModeLab.
		ins := svc.InsertComponent(ctx, InsertComponentReq{Kind: "param_table", Title: "Blocked"})
		if ins.OK || ins.Status != StatusBlocked || ins.Error.Code != "MODE_BLOCKED" {
			t.Fatalf("expected MODE_BLOCKED in ModeLab, got %+v", ins)
		}

		// lab.check allowed in ModeLab.
		chk := svc.UpdateComponent(ctx, UpdateComponentReq{
			ModuleID:  "cl-1",
			LabAction: "lab.check",
			Props:     map[string]any{"item_id": "chk-1", "done": true},
		})
		if !chk.OK || chk.Status != StatusCommitted {
			t.Fatalf("expected lab.check allowed in ModeLab, got %+v", chk)
		}

		// Stale expected_hash rejected.
		svcEdit, _, _ := openTestService(t, baseTestDoc, false)
		stale := svcEdit.InsertComponent(ctx, InsertComponentReq{
			Kind:         "checklist",
			Title:        "Stale",
			Props:        map[string]any{"items": []any{map[string]any{"id": "c1", "label": "Step", "done": false}}},
			ExpectedHash: "deadbeef",
		})
		if stale.OK {
			t.Fatalf("expected stale expected_hash failure, got %+v", stale)
		}
		_ = asterdoc.SeverityBlocking
	})
}

func ptrFloat(v float64) *float64 { return &v }

func TestAnalyzeReadoutRejectsAmbiguousTableAndColumn(t *testing.T) {
	ctx := context.Background()

	t.Run("ambiguous_data_table", func(t *testing.T) {
		doc := `---
asterml: "2.1"
kind: experiment
id: amb-dt
title: Ambiguous DT
---
` + "```asterlab" + `
kind: data_table
id: dt-alpha
schema: 1
columns:
  - {key: group, label: Group, value_kind: text}
  - {key: od450, label: OD450, value_kind: number}
rows:
  - {group: ctrl, od450: 1.0}
` + "```" + `
` + "```asterlab" + `
kind: data_table
id: dt-beta
schema: 1
columns:
  - {key: group, label: Group, value_kind: text}
  - {key: od450, label: OD450, value_kind: number}
rows:
  - {group: ctrl, od450: 0.8}
` + "```" + `
`
		svc, _, _ := openTestService(t, doc, false)
		resp := svc.AnalyzeReadout(ctx, AnalyzeReadoutReq{Kind: "cck8", ControlGroup: "ctrl"})
		if resp.OK || resp.Error == nil || resp.Error.Code != "AMBIGUOUS_DATA_TABLE" {
			t.Fatalf("expected AMBIGUOUS_DATA_TABLE, got %+v", resp)
		}
		if !strings.Contains(resp.Error.Message, "dt-alpha") || !strings.Contains(resp.Error.Message, "dt-beta") {
			t.Fatalf("expected candidate table IDs in error message, got %q", resp.Error.Message)
		}
	})

	t.Run("ambiguous_value_column", func(t *testing.T) {
		doc := `---
asterml: "2.1"
kind: experiment
id: amb-col
title: Ambiguous Col
---
` + "```asterlab" + `
kind: data_table
id: dt-only
schema: 1
columns:
  - {key: group, label: Group, value_kind: text}
  - {key: od450, label: OD450, value_kind: number}
  - {key: od600, label: OD600, value_kind: number}
rows:
  - {group: ctrl, od450: 1.0, od600: 0.5}
` + "```" + `
`
		svc, _, _ := openTestService(t, doc, false)
		resp := svc.AnalyzeReadout(ctx, AnalyzeReadoutReq{Kind: "cck8", ControlGroup: "ctrl"})
		if resp.OK || resp.Error == nil || resp.Error.Code != "AMBIGUOUS_VALUE_COLUMN" {
			t.Fatalf("expected AMBIGUOUS_VALUE_COLUMN, got %+v", resp)
		}
		if !strings.Contains(resp.Error.Message, "od450") || !strings.Contains(resp.Error.Message, "od600") {
			t.Fatalf("expected candidate column keys in error message, got %q", resp.Error.Message)
		}
	})

	t.Run("multi_plate_unlinked_dt_not_locking_plate", func(t *testing.T) {
		docSrc := `---
asterml: "2.1"
title: Multi Plate Unlinked
---
` + "```asterlab" + `
kind: group_table
id: gt-u
schema: 1
rows:
  - {id: g1, name: G1, role: treatment}
` + "```" + `
` + "```asterlab" + `
kind: plate
id: p1
schema: 1
format: 12
groups: {g1: [A1]}
` + "```" + `
` + "```asterlab" + `
kind: plate
id: p2
schema: 1
format: 12
groups: {g1: [B1]}
` + "```" + `
` + "```asterlab" + `
kind: data_table
id: dt-unlinked
schema: 1
columns:
  - {key: well, label: Well, value_kind: text}
  - {key: value, label: Value, value_kind: number}
rows:
  - {well: A1, value: 1.0}
` + "```" + `
`
		parsed, err := asterdoc.Parse(docSrc)
		if err != nil {
			t.Fatal(err)
		}
		if plateHasExternalRecords(parsed, "p1") || plateHasExternalRecords(parsed, "p2") {
			t.Fatalf("unlinked data_table in multi-plate doc must NOT falsely mark plates as having external records")
		}
	})
}
