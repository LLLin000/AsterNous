package standalone

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LLLin000/AsterNous/pkg/host"
	"github.com/LLLin000/AsterNous/pkg/scimath"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

const docSrc = "# Experiment\n\nIncubate overnight at 4C.\n\n```calculator\nid: calc-1\nreplicates: 3\nvol_per_well: 100 uL\n```\n"

func setupHost(t *testing.T) (*host.Host, *tx.LiveDocument, *tx.HarnessGate, string) {
	t.Helper()
	vault := t.TempDir()
	if err := os.MkdirAll(filepath.Join(vault, ".asterlab", "cache"), 0o755); err != nil {
		t.Fatal(err)
	}
	docPath := filepath.Join(vault, "exp.asterml")
	if err := os.WriteFile(docPath, []byte(docSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := tx.OpenLiveDocument(docPath)
	if err != nil {
		t.Fatal(err)
	}
	gate := tx.NewHarnessGate(vault, func(string) bool { return true })
	return NewHost(doc, gate), doc, gate, docPath
}

func TestDocsInspectPreviewCommitRecover(t *testing.T) {
	h, doc, gate, docPath := setupHost(t)
	if h.Docs.Path() != docPath || h.Docs.DiskHash() != doc.DiskHash || h.Docs.Dirty() || h.Docs.ModeLab() {
		t.Fatalf("docs metadata: path=%q hash=%q dirty=%v modelab=%v", h.Docs.Path(), h.Docs.DiskHash(), h.Docs.Dirty(), h.Docs.ModeLab())
	}
	gate.ModeLab = true
	if !h.Docs.ModeLab() {
		t.Fatal("ModeLab should reflect gate")
	}
	gate.ModeLab = false
	if _, err := h.Docs.RefreshContext(); err != nil {
		t.Fatal(err)
	}
	out, err := h.Docs.Inspect("asterml://current/objects")
	if err != nil || !strings.Contains(out, `"calc-1"`) {
		t.Fatalf("Inspect objects = %q, %v", out, err)
	}
	lineNo, line := 0, ""
	for i, l := range strings.Split(docSrc, "\n") {
		if strings.Contains(l, "replicates: 3") {
			lineNo, line = i+1, l
		}
	}
	ops := []tx.EditOp{{Anchor: tx.HashlineTag(lineNo, line), Replacement: "replicates: 4"}}
	diff, err := h.Docs.PreviewEdit(h.Docs.DiskHash(), ops)
	if err != nil || !strings.Contains(diff, "-replicates: 3") || !strings.Contains(diff, "+replicates: 4") {
		t.Fatalf("PreviewEdit diff = %q, %v", diff, err)
	}
	if b, _ := os.ReadFile(docPath); string(b) != docSrc {
		t.Fatal("PreviewEdit must not write to disk")
	}
	if _, err := h.Docs.PreviewEdit("deadbeef", ops); err == nil {
		t.Fatal("expected conflict on wrong hash")
	}
	res, err := h.Docs.CommitEdit(h.Docs.DiskHash(), "standalone-k1", ops)
	if err != nil || res.NewHash == "" || res.Deduplicated {
		t.Fatalf("CommitEdit = %+v, %v", res, err)
	}
	if b, _ := os.ReadFile(docPath); !strings.Contains(string(b), "replicates: 4") {
		t.Fatalf("commit not written:\n%s", b)
	}
	res2, err := h.Docs.CommitEdit(res.NewHash, "standalone-k1", ops)
	if err != nil || !res2.Deduplicated {
		t.Fatalf("idempotent re-commit = %+v, %v", res2, err)
	}
	n, err := h.Docs.Recover()
	if err != nil || n != 0 {
		t.Fatalf("Recover = %d, %v", n, err)
	}
}

func TestComputeEval(t *testing.T) {
	h, _, _, _ := setupHost(t)
	got, err := h.Compute.Eval("4.5 mL - 22.5 uL", nil, "uL")
	if err != nil {
		t.Fatal(err)
	}
	if got.Formatted != "4477.5 uL" || got.Dim != "Volume" || math.Abs(got.Base-(4.5e-3-22.5e-6)) > 1e-12 {
		t.Fatalf("Eval = %+v", got)
	}
	got, err = h.Compute.Eval("c1 * v1", map[string]host.QuantityInput{
		"c1": {Value: 10, Unit: "mg/mL"},
		"v1": {Value: 22.5, Unit: "uL"},
	}, "ug")
	if err != nil || got.Formatted != "225 ug" {
		t.Fatalf("Eval with vars = %+v, %v", got, err)
	}
	if _, err := h.Compute.Eval("4.5 mL + 10 mg", nil, "uL"); err == nil {
		t.Fatal("expected dimension mismatch")
	}
}

func TestVizComposePatchCompile(t *testing.T) {
	h, _, _, _ := setupHost(t)
	cat, err := h.Viz.Catalog()
	if err != nil || !strings.Contains(cat, "calculator") || !strings.Contains(cat, "plate") {
		t.Fatalf("Catalog = %q, %v", cat, err)
	}
	schema, err := h.Viz.Schema("calculator")
	if err != nil || !strings.Contains(schema, "derived") || !strings.Contains(schema, "display_unit") || !strings.Contains(schema, "constraints") {
		t.Fatalf("Schema(calculator) = %q, %v", schema, err)
	}
	if _, err := h.Viz.Schema("nope"); err == nil {
		t.Fatal("expected unknown component error")
	}
	specJSON, err := json.Marshal(map[string]any{
		"id": "dose-plan", "title": "Dose plan",
		"groups": []string{"Control", "Low"},
		"inputs": []map[string]any{
			{"id": "groups", "value": 2, "unit": "group"},
			{"id": "replicates", "value": 30, "unit": "well"},
			{"id": "c1", "value": 10, "unit": "mg/mL"},
			{"id": "c2", "value": 50, "unit": "ug/mL"},
		},
		"derived": []map[string]any{
			{"id": "total_wells", "expr": "groups * replicates", "display_unit": "wells"},
		},
		"constraints": []map[string]any{
			{"id": "conc_order", "expr": "c2 \x3c= c1", "message": "C2 must not exceed C1"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	summary, err := h.Viz.Compose("dose-plan", specJSON)
	if err != nil || !strings.Contains(summary, `"scene_id":"dose-plan"`) || !strings.Contains(summary, `"wells":60`) {
		t.Fatalf("Compose summary = %q, %v", summary, err)
	}
	summary, err = h.Viz.Patch("dose-plan", "replicates", 4)
	if err != nil || !strings.Contains(summary, `"total_wells":"8 wells"`) {
		t.Fatalf("Patch summary = %q, %v", summary, err)
	}
	compiled, err := h.Viz.CompileToAsterML("dose-plan")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"```calculator", "expr: groups * replicates", "display_unit: wells", "- id: conc_order", "message: C2 must not exceed C1", "total_wells: 8 wells"} {
		if !strings.Contains(compiled, want) {
			t.Errorf("compiled missing %q:\n%s", want, compiled)
		}
	}
	if _, err := h.Viz.Patch("missing", "replicates", 1); err == nil {
		t.Fatal("expected unknown scene error")
	}
	// Go-field-name spec JSON (scimath.SceneSpec marshaling) composes too.
	goJSON, err := json.Marshal(scimath.SceneSpec{ID: "go-scene", Inputs: []scimath.InputDecl{{ID: "x", Value: 2, Unit: "mL"}}, Derived: []scimath.DerivedDecl{{ID: "y", Expr: "x * 2", DisplayUnit: "mL"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.Viz.Compose("go-scene", goJSON); err != nil {
		t.Fatal(err)
	}
	compiled, err = h.Viz.CompileToAsterML("go-scene")
	if err != nil || !strings.Contains(compiled, "y: 4 mL") {
		t.Fatalf("go-scene compiled = %q, %v", compiled, err)
	}
}
