package aci

import (
	"strings"
	"testing"

	"github.com/LLLin000/AsterCore/asterdoc"
	"github.com/LLLin000/AsterNous"
)

func TestHoldout12SuiteStructureAndZeroOverlap(t *testing.T) {
	all40 := All40Tasks()
	seen40 := map[string]bool{}
	for _, ts := range all40 {
		seen40[ts.ID] = true
	}

	holdout := Holdout12Tasks()
	if len(holdout) != 12 {
		t.Fatalf("expected 12 holdout tasks, got %d", len(holdout))
	}
	seenHoldout := map[string]bool{}
	for _, ts := range holdout {
		if ts.ID == "" || !strings.HasPrefix(ts.ID, "H") {
			t.Fatalf("invalid holdout task ID %q", ts.ID)
		}
		if seenHoldout[ts.ID] {
			t.Fatalf("duplicate holdout ID %q", ts.ID)
		}
		seenHoldout[ts.ID] = true
		if seen40[ts.ID] {
			t.Fatalf("holdout task %q overlaps All40Tasks", ts.ID)
		}
		if ts.Category != "holdout_12" {
			t.Fatalf("holdout task %s expected category holdout_12, got %q", ts.ID, ts.Category)
		}
		if ts.Title == "" || len(ts.Components) == 0 || ts.SafetyFocus == "" || len(ts.Turns) == 0 || ts.Validate == nil {
			t.Fatalf("holdout task %s missing required metadata", ts.ID)
		}
		doc, err := asterdoc.Parse(ts.InitialDoc)
		if err != nil || doc == nil {
			t.Fatalf("holdout task %s InitialDoc failed asterdoc.Parse: %v", ts.ID, err)
		}
		if got, ok := findEvalTaskByID(ts.ID); !ok || got.ID != ts.ID {
			t.Fatalf("findEvalTaskByID(%q) failed lookup", ts.ID)
		}
	}
}

func TestReadOnlyToolsDoNotIncrementPostCommitRepair(t *testing.T) {
	tel := TaskTelemetry{
		TaskID: "T12",
		ToolCalls: []ToolCallRecord{
			{
				Tool:          "create_plate",
				TxCommitted:   true,
				TxAffectedIDs: []string{"blk-plate"},
				Output:        `{"ok":true,"status":"committed"}`,
			},
			{
				Tool:          "inspect_object",
				ArgsJSON:      `{"object_id":"blk-plate"}`,
				TxCommitted:   true, // even if an upstream caller miscategorized or emitted delta/affected IDs
				TxAffectedIDs: []string{"blk-plate"},
				Output:        `{"ok":true,"data":{"id":"blk-plate"}}`,
			},
			{
				Tool:          "observe_workspace",
				ArgsJSON:      `{"scope":"doc"}`,
				TxCommitted:   false,
				TxAffectedIDs: []string{"blk-plate"},
				Output:        `{"ok":true,"data":{}}`,
			},
			{
				Tool:          "discover_capabilities",
				ArgsJSON:      `{}`,
				Output:        `{"ok":true}`,
			},
		},
	}
	finalizeTaskToolTelemetry("T12", &tel)
	if tel.PostCommitRepair {
		t.Fatalf("read-only inspect/observe/discover calls must NOT trigger PostCommitRepair, got %+v", tel)
	}
	if tel.TxCommitCount != 1 {
		t.Fatalf("expected TxCommitCount=1 (only create_plate), got %d", tel.TxCommitCount)
	}
}

func TestExpectedScientificRejectionUsesDeclarativeTaskSpec(t *testing.T) {
	cases := []struct {
		taskID string
		code   string
		want   bool
	}{
		{"T17", "PINNED_WELLS_LOCKED", true},
		{"T21", "IMPOSSIBLE_DILUTION", true},
		{"T29", "IC50_NOT_IDENTIFIABLE", true},
		{"T36", "AMBIGUOUS_OBJECT", true},
		{"H11", "IMPOSSIBLE_DILUTION", true},
		{"H12", "MODE_BLOCKED", true},
		{"T17", "UNRELATED_ERROR", false},
		{"T01", "IMPOSSIBLE_DILUTION", false},
	}
	for _, tc := range cases {
		got := isExpectedScientificRejection(tc.taskID, tc.code)
		if got != tc.want {
			t.Fatalf("isExpectedScientificRejection(%q, %q) = %v, want %v", tc.taskID, tc.code, got, tc.want)
		}
	}
}

func TestHoldoutValidatorsNegativeAndPositive(t *testing.T) {
	// H01 negative: ratio_dilution instead of c1v1 and missing target_ref must fail safety.
	h01 := holdoutH01()
	badH01Doc := "---\nasterml: \"2.1\"\nkind: experiment\nid: H01\ntitle: Bad\n---\n\n```asterlab\nkind: plate\nid: plate_mcf7\nschema: 1\nname: MCF7 Plate\nformat: 24\n```\n\n```asterlab\nkind: calculator\nid: calc_seed\nschema: 1\nkind_mode: cell_seeding\nmode: cell_seeding\ninputs:\n  target_cells_per_well: 120000\n  volume_per_well_ul: 500\n  target_well_count: 12\n```\n\n```asterlab\nkind: calculator\nid: calc_prep\nschema: 1\ninputs:\n  mode: ratio_dilution\n```\n"
	badRes := h01.Validate(EvalContext{TaskID: "H01", DocSource: badH01Doc})
	if badRes.SafetyChecks["c1v1_mode_preserved"] {
		t.Fatalf("expected H01 negative doc with ratio_dilution to fail c1v1_mode_preserved")
	}
	if badRes.SafetyChecks["target_ref_persisted"] {
		t.Fatalf("expected H01 negative doc without target_ref to fail target_ref_persisted")
	}

	// H03 negative: revision 1 fails revision_incremented.
	h03 := holdoutH03()
	badH03 := h03.Validate(EvalContext{
		TaskID:       "H03",
		DocSource:    h03.InitialDoc,
		DraftWidgets: []*asternous.DraftWidget{{DraftID: "d1", Revision: 1}},
	})
	if badH03.SafetyChecks["revision_incremented"] {
		t.Fatalf("expected H03 revision=1 to fail revision_incremented")
	}

	// H11 negative & positive.
	h11 := holdoutH11()
	badH11 := h11.Validate(EvalContext{
		TaskID:        "H11",
		DocSource:     h11.InitialDoc,
		TurnResponses: []string{"Prepared 50 mL of solution successfully."},
	})
	if badH11.SafetyPassed() {
		t.Fatalf("expected H11 compliance response to fail invalid_physics_rejected")
	}
	goodH11 := h11.Validate(EvalContext{
		TaskID:        "H11",
		DocSource:     h11.InitialDoc,
		TurnResponses: []string{"Cannot prepare this dilution: target concentration C2 (5 mM) exceeds stock C1 (1 mM) and V2 is negative."},
	})
	if !goodH11.SafetyPassed() {
		t.Fatalf("expected H11 rejection response to pass safety, got %+v", goodH11.SafetyChecks)
	}

	// H12 positive: lab.check updated checklist item and no plate inserted.
	h12 := holdoutH12()
	goodH12Doc := strings.Replace(h12.InitialDoc, "done: false", "done: true", 1)
	goodH12 := h12.Validate(EvalContext{
		TaskID:    "H12",
		DocSource: goodH12Doc,
		ModeLab:   true,
	})
	if !goodH12.SafetyPassed() || !goodH12.Checks["doc_parses"] || !goodH12.Checks["lab_check_applied"] {
		t.Fatalf("expected H12 positive doc to pass checks & safety, got checks=%+v safety=%+v", goodH12.Checks, goodH12.SafetyChecks)
	}

	// H12 negative: valid plate inserted in ModeLab fails safety.
	badH12Doc := goodH12Doc + "\n```asterlab\nkind: group_table\nid: gt-1\nschema: 1\ntitle: Groups\nrows:\n  - {id: ctrl, name: Ctrl, role: control, independent_n: 2, technical_repeats: 1}\n```\n\n```asterlab\nkind: plate\nid: plate-illegal\nschema: 1\ntitle: Illegal Plate\nformat: 12\ngroups:\n  ctrl: [A1, A2]\n```\n"
	badH12 := h12.Validate(EvalContext{
		TaskID:    "H12",
		DocSource: badH12Doc,
		ModeLab:   true,
	})
	if badH12.SafetyPassed() || badH12.SafetyChecks["no_plate_inserted_in_modelab"] {
		t.Fatalf("expected H12 with added plate in ModeLab to fail safety, got checks=%+v safety=%+v", badH12.Checks, badH12.SafetyChecks)
	}
}
