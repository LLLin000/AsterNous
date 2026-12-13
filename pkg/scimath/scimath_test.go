package scimath

import (
	"strings"
	"testing"
)

func TestQuantitiesAndDimensionalSafety(t *testing.T) {
	q, err := Eval("4.5 mL - 22.5 uL", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := q.Format("uL"); err != nil || got != "4477.5 uL" {
		t.Fatalf("got %q, %v", got, err)
	}
	if _, err := Eval("4.5 mL + 10 mg", nil); err == nil {
		t.Fatal("expected incompatible dimensions to fail")
	}
	for _, expr := range []string{"100 µL", "10 µg/mL", "20%"} {
		if _, err := Eval(expr, nil); err != nil {
			t.Errorf("Eval(%q): %v", expr, err)
		}
	}
}

func TestReplicateOverageAndCompile(t *testing.T) {
	scene, err := NewRuntimeScene(SceneSpec{ID: "dose-plan", Title: "Dose plan", Groups: []string{"Control", "Low", "Mid", "High"}, Inputs: []InputDecl{{ID: "groups", Value: 4, Unit: "group"}, {ID: "replicates", Value: 3, Unit: "well"}, {ID: "vol_per_well", Value: 100, Unit: "uL"}, {ID: "overage", Value: 20, Unit: "%"}}, Derived: []DerivedDecl{{ID: "total_wells", Expr: "groups * replicates", DisplayUnit: "wells"}, {ID: "net_per_group", Expr: "replicates * vol_per_well", DisplayUnit: "uL"}, {ID: "prep_per_group", Expr: "net_per_group * (1 + overage)", DisplayUnit: "uL"}, {ID: "total_prep", Expr: "groups * prep_per_group", DisplayUnit: "mL"}}})
	if err != nil {
		t.Fatal(err)
	}
	assertFormatted(t, scene, "total_wells", "12 wells")
	assertFormatted(t, scene, "net_per_group", "300 uL")
	assertFormatted(t, scene, "prep_per_group", "360 uL")
	assertFormatted(t, scene, "total_prep", "1.44 mL")
	if len(scene.LastEval.Wells) != 12 || scene.LastEval.LLMCalls != 0 {
		t.Fatalf("unexpected eval: %+v", scene.LastEval)
	}
	if err := scene.Patch("replicates", 4); err != nil {
		t.Fatal(err)
	}
	assertFormatted(t, scene, "total_wells", "16 wells")
	assertFormatted(t, scene, "net_per_group", "400 uL")
	assertFormatted(t, scene, "prep_per_group", "480 uL")
	assertFormatted(t, scene, "total_prep", "1.92 mL")
	if len(scene.LastEval.Wells) != 16 {
		t.Fatalf("got %d wells", len(scene.LastEval.Wells))
	}
	compiled := scene.CompileToAsterML()
	for _, want := range []string{"```group_table", "```plate", "```calculator", "A01: Control", "B04: High", "total_prep: 1.92 mL"} {
		if !strings.Contains(compiled, want) {
			t.Errorf("compiled AsterML missing %q:\n%s", want, compiled)
		}
	}
}

func TestDilutionConstraint(t *testing.T) {
	scene, err := NewRuntimeScene(SceneSpec{ID: "dilution", Inputs: []InputDecl{{ID: "c1", Value: 10, Unit: "mg/mL"}, {ID: "c2", Value: 50, Unit: "ug/mL"}, {ID: "v2", Value: 4.5, Unit: "mL"}}, Derived: []DerivedDecl{{ID: "v1", Expr: "(c2 * v2) / c1", DisplayUnit: "uL"}, {ID: "v_solvent", Expr: "v2 - v1", DisplayUnit: "uL"}}, Constraints: []ConstraintDecl{{ID: "conc_order", Expr: "c2 <= c1", Message: "C2 must not exceed C1"}}})
	if err != nil {
		t.Fatal(err)
	}
	assertFormatted(t, scene, "v1", "22.5 uL")
	assertFormatted(t, scene, "v_solvent", "4477.5 uL")
	if err := scene.Patch("c2", 15000); err != nil {
		t.Fatal(err)
	}
	if len(scene.LastEval.Violations) != 1 {
		t.Fatalf("violations: %v", scene.LastEval.Violations)
	}
}

func TestCrossDayScheduleConstraint(t *testing.T) {
	scene, err := NewRuntimeScene(SceneSpec{ID: "if-schedule", Inputs: []InputDecl{{ID: "start_hour", Value: 18, Unit: "h"}, {ID: "primary_ab", Value: 12, Unit: "h"}, {ID: "secondary_ab", Value: 1.5, Unit: "h"}, {ID: "imaging_slot", Value: 44, Unit: "h"}}, Derived: []DerivedDecl{{ID: "ready_at", Expr: "start_hour + primary_ab + secondary_ab", DisplayUnit: "h"}, {ID: "slack", Expr: "imaging_slot - ready_at", DisplayUnit: "h"}}, Constraints: []ConstraintDecl{{ID: "before_slot", Expr: "ready_at <= imaging_slot", Message: "Schedule conflict"}}})
	if err != nil {
		t.Fatal(err)
	}
	assertFormatted(t, scene, "ready_at", "31.5 h")
	assertFormatted(t, scene, "slack", "12.5 h")
	if len(scene.LastEval.Violations) != 0 {
		t.Fatal(scene.LastEval.Violations)
	}
	if err := scene.Patch("primary_ab", 26); err != nil {
		t.Fatal(err)
	}
	if len(scene.LastEval.Violations) != 1 {
		t.Fatalf("violations: %v", scene.LastEval.Violations)
	}
}

func TestMoreThan96WellsMultiPlate(t *testing.T) {
	scene, err := NewRuntimeScene(SceneSpec{ID: "big-plate", Title: "Big plate", Groups: []string{"Control", "Low", "Mid", "High"}, Inputs: []InputDecl{{ID: "groups", Value: 4, Unit: "group"}, {ID: "replicates", Value: 30, Unit: "well"}}, Derived: []DerivedDecl{{ID: "total_wells", Expr: "groups * replicates", DisplayUnit: "wells"}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(scene.LastEval.Wells) != 120 {
		t.Fatalf("got %d wells, want 120", len(scene.LastEval.Wells))
	}
	if scene.LastEval.Wells[0].Well != "A01" || scene.LastEval.Wells[95].Well != "H12" {
		t.Fatalf("first/last plate-1 wells = %q/%q, want A01/H12", scene.LastEval.Wells[0].Well, scene.LastEval.Wells[95].Well)
	}
	if scene.LastEval.Wells[96].Well != "P2:A01" || scene.LastEval.Wells[119].Well != "P2:B12" {
		t.Fatalf("plate-2 wells = %q/%q, want P2:A01/P2:B12", scene.LastEval.Wells[96].Well, scene.LastEval.Wells[119].Well)
	}
	compiled := scene.CompileToAsterML()
	for _, want := range []string{"P2:A01", "96-well x 2 plates", "expr: groups * replicates", "display_unit: wells"} {
		if !strings.Contains(compiled, want) {
			t.Errorf("compiled missing %q:\n%s", want, compiled)
		}
	}
}

func TestCompilePreservesDerivedAndConstraints(t *testing.T) {
	constraintExpr := "c2 \x3c= c1"
	scene, err := NewRuntimeScene(SceneSpec{ID: "dilution", Inputs: []InputDecl{{ID: "c1", Value: 10, Unit: "mg/mL"}, {ID: "c2", Value: 50, Unit: "ug/mL"}, {ID: "v2", Value: 4.5, Unit: "mL"}}, Derived: []DerivedDecl{{ID: "v1", Expr: "(c2 * v2) / c1", DisplayUnit: "uL"}}, Constraints: []ConstraintDecl{{ID: "conc_order", Expr: constraintExpr, Message: "C2 must not exceed C1"}}})
	if err != nil {
		t.Fatal(err)
	}
	compiled := scene.CompileToAsterML()
	for _, want := range []string{"derived:", "- id: v1", "expr: (c2 * v2) / c1", "display_unit: uL", "value: 22.5 uL", "v1: 22.5 uL", "constraints:", "- id: conc_order", "expr: " + constraintExpr, "message: C2 must not exceed C1"} {
		if !strings.Contains(compiled, want) {
			t.Errorf("compiled missing %q:\n%s", want, compiled)
		}
	}
	calc := compiled[strings.Index(compiled, "```calculator"):]
	for _, want := range []string{"expr: (c2 * v2) / c1", "message: C2 must not exceed C1"} {
		if !strings.Contains(calc, want) {
			t.Errorf("calculator block missing %q:\n%s", want, calc)
		}
	}
}

func assertFormatted(t *testing.T, scene *RuntimeScene, id, want string) {
	t.Helper()
	if got := scene.LastEval.Formatted[id]; got != want {
		t.Errorf("%s = %q, want %q", id, got, want)
	}
}
