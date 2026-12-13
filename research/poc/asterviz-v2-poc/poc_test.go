package astervizv2

import (
	"strings"
	"testing"
)

func TestQuantityAware_DimensionalSafety(t *testing.T) {
	// Compatible mixed units: 4.5 mL - 22.5 uL = 4477.5 uL
	q, err := Eval("4.5 mL - 22.5 uL", nil)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	got, err := q.Format("uL")
	if err != nil || got != "4477.5 uL" {
		t.Fatalf("got %q err=%v, want 4477.5 uL", got, err)
	}

	// Incompatible dimensions must be rejected!
	if _, err := Eval("4.5 mL + 10 mg", nil); err == nil {
		t.Fatal("expected dimension mismatch error for 4.5 mL + 10 mg, got nil")
	} else {
		t.Logf("blocked mixed dimension as expected: %v", err)
	}
}

func TestScenario1_ReplicateOveragePlateAndCompileToAsterML(t *testing.T) {
	scene, err := NewRuntimeScene(SceneSpec{
		ID:     "dose-plan",
		Title:  "实验设计 · 交互式用量规划",
		Groups: []string{"Control", "Low", "Mid", "High"},
		Inputs: []InputDecl{
			{ID: "groups", Label: "实验组数", Value: 4, Unit: "group"},
			{ID: "replicates", Label: "每组复孔数", Value: 3, Unit: "well"},
			{ID: "vol_per_well", Label: "每孔用量", Value: 100, Unit: "uL"},
			{ID: "overage", Label: "额外配制余量", Value: 20, Unit: "%"},
		},
		Derived: []DerivedDecl{
			{ID: "total_wells", Label: "总孔数", Expr: "groups * replicates", DisplayUnit: "wells"},
			{ID: "net_per_group", Label: "每组净用量", Expr: "replicates * vol_per_well", DisplayUnit: "uL"},
			{ID: "prep_per_group", Label: "每组配制量", Expr: "net_per_group * (1 + overage)", DisplayUnit: "uL"},
			{ID: "total_prep", Label: "四组总配制量", Expr: "groups * prep_per_group", DisplayUnit: "mL"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	if scene.LastEval.LLMCalls != 0 {
		t.Fatalf("expected 0 LLM calls")
	}
	assertFormatted(t, scene, "total_wells", "12 wells")
	assertFormatted(t, scene, "net_per_group", "300 uL")
	assertFormatted(t, scene, "prep_per_group", "360 uL")
	assertFormatted(t, scene, "total_prep", "1.44 mL")
	if len(scene.LastEval.Wells) != 12 {
		t.Fatalf("got %d wells, want 12", len(scene.LastEval.Wells))
	}

	// Mutate replicates 3 -> 4 locally with 0 LLM calls.
	if err := scene.Patch("replicates", 4); err != nil {
		t.Fatal(err)
	}
	assertFormatted(t, scene, "total_wells", "16 wells")
	assertFormatted(t, scene, "net_per_group", "400 uL")
	assertFormatted(t, scene, "prep_per_group", "480 uL")
	assertFormatted(t, scene, "total_prep", "1.92 mL")
	if len(scene.LastEval.Wells) != 16 {
		t.Fatalf("got %d wells after patch, want 16", len(scene.LastEval.Wells))
	}

	compiled := scene.CompileToAsterML()
	for _, want := range []string{"```group_table", "```plate", "```calculator", "A01: Control", "B04: High", "total_prep: 1.92 mL"} {
		if !strings.Contains(compiled, want) {
			t.Fatalf("compiled .asterml missing %q:\n%s", want, compiled)
		}
	}
	t.Logf("Compiled .asterml:\n%s", compiled)
}

func TestScenario2_SolutionDilutionC1V1(t *testing.T) {
	scene, err := NewRuntimeScene(SceneSpec{
		ID:    "dilution",
		Title: "溶液配制 (C1V1 = C2V2)",
		Inputs: []InputDecl{
			{ID: "c1", Label: "母液浓度", Value: 10, Unit: "mg/mL"},
			{ID: "c2", Label: "目标浓度", Value: 50, Unit: "ug/mL"},
			{ID: "v2", Label: "目标总体积", Value: 4.5, Unit: "mL"},
		},
		Derived: []DerivedDecl{
			{ID: "v1", Label: "母液取用量", Expr: "(c2 * v2) / c1", DisplayUnit: "uL"},
			{ID: "v_solvent", Label: "溶剂用量", Expr: "v2 - v1", DisplayUnit: "uL"},
		},
		Constraints: []ConstraintDecl{
			{ID: "conc_order", Expr: "c2 <= c1", Message: "目标浓度 C2 不得高于母液浓度 C1"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	assertFormatted(t, scene, "v1", "22.5 uL")
	assertFormatted(t, scene, "v_solvent", "4477.5 uL")
	if len(scene.LastEval.Violations) != 0 {
		t.Fatalf("unexpected violations: %v", scene.LastEval.Violations)
	}

	// Mutate c2 above c1 (15 mg/mL = 15000 ug/mL > 10 mg/mL) -> constraint fires.
	if err := scene.Patch("c2", 15000); err != nil {
		t.Fatal(err)
	}
	if len(scene.LastEval.Violations) != 1 {
		t.Fatalf("expected 1 violation when C2 > C1, got %v", scene.LastEval.Violations)
	}
	t.Logf("Dilution violation triggered: %v", scene.LastEval.Violations)
}

func TestScenario3_CrossDayIFTimeConstraint(t *testing.T) {
	scene, err := NewRuntimeScene(SceneSpec{
		ID:    "if-schedule",
		Title: "免疫荧光跨天时间约束规划",
		Inputs: []InputDecl{
			{ID: "start_hour", Label: "一抗孵育开始时刻(当天)", Value: 18, Unit: "h"},
			{ID: "primary_ab", Label: "一抗过夜孵育时长", Value: 12, Unit: "h"},
			{ID: "secondary_ab", Label: "洗片与二抗/封片时长", Value: 1.5, Unit: "h"},
			{ID: "imaging_slot", Label: "已预约次日扫片时刻(相对当天0点)", Value: 44, Unit: "h"}, // Day 2 20:00
		},
		Derived: []DerivedDecl{
			{ID: "ready_at", Label: "最早可扫片时刻", Expr: "start_hour + primary_ab + secondary_ab", DisplayUnit: "h"},
			{ID: "slack", Label: "距预约扫片缓冲时间", Expr: "imaging_slot - ready_at", DisplayUnit: "h"},
		},
		Constraints: []ConstraintDecl{
			{ID: "before_slot", Expr: "ready_at <= imaging_slot", Message: "操作完成时间晚于已预约次日 20:00 扫片窗口"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	assertFormatted(t, scene, "ready_at", "31.5 h") // Day 2 07:30
	assertFormatted(t, scene, "slack", "12.5 h")
	if len(scene.LastEval.Violations) != 0 {
		t.Fatalf("unexpected violations: %v", scene.LastEval.Violations)
	}

	// Shift primary Ab incubation to 26 h (ready at 45.5 h > 44 h) -> conflict!
	if err := scene.Patch("primary_ab", 26); err != nil {
		t.Fatal(err)
	}
	if len(scene.LastEval.Violations) != 1 {
		t.Fatalf("expected schedule conflict warning, got %v", scene.LastEval.Violations)
	}
	t.Logf("Schedule conflict triggered: %v (slack=%s)", scene.LastEval.Violations, scene.LastEval.Formatted["slack"])
}

func assertFormatted(t *testing.T, rs *RuntimeScene, id, want string) {
	t.Helper()
	got := rs.LastEval.Formatted[id]
	if got != want {
		t.Fatalf("%s = %q, want %q", id, got, want)
	}
}
