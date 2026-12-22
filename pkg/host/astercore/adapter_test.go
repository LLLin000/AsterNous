package astercore

import (
	"errors"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LLLin000/AsterCore/asterdoc"
	"github.com/LLLin000/AsterCore/asterviz"
	"github.com/LLLin000/AsterCore/docengine"
	"github.com/LLLin000/AsterNous/pkg/host"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

func TestAsterCoreHostInspectComputeAndViz(t *testing.T) {
	dir := t.TempDir()
	docPath := filepath.Join(dir, "exp.asterml")
	docSrc := `---
asterml: "2.1"
kind: experiment
id: exp-if
title: IF 17 Samples
---

` + "```step\nid: s1\ntitle: Incubation\n```\n"

	if err := os.WriteFile(docPath, []byte(docSrc), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	doc, err := tx.OpenLiveDocument(docPath)
	if err != nil {
		t.Fatalf("OpenLiveDocument: %v", err)
	}
	gate := tx.NewHarnessGate(dir, nil)
	h := NewHost(doc, gate)

	obj, err := h.Docs.Inspect("asterml://current/objects")
	if err != nil {
		t.Fatalf("Inspect objects: %v", err)
	}
	if !strings.Contains(obj, `"astercore"`) {
		t.Fatalf("expected astercore engine tag in inspect output, got: %s", obj)
	}

	res, err := h.Compute.Eval("4 * 3 * 100 uL", nil, "mL")
	if err != nil {
		t.Fatalf("Compute.Eval unit expr: %v", err)
	}
	if res.Formatted != "1.2 mL" {
		t.Fatalf("got %q, want 1.2 mL", res.Formatted)
	}

	eq, err := h.Compute.Eval("C1*V1", map[string]host.QuantityInput{
		"C1": {Value: 10, Unit: "mg/mL"},
		"V1": {Value: 2, Unit: "mL"},
	}, "mg")
	if err != nil || eq.Formatted != "20 mg" {
		t.Fatalf("dimensional C1*V1 = %+v, %v", eq, err)
	}
	overage, err := h.Compute.Eval("total * 1.2", map[string]host.QuantityInput{
		"total": {Value: 100, Unit: "uL"},
	}, "uL")
	if err != nil || overage.Formatted != "120 uL" {
		t.Fatalf("overage = %+v, %v", overage, err)
	}
	for _, tc := range []struct {
		expr string
		vars map[string]host.QuantityInput
	}{
		{expr: "10 mL + 5 mg"},
		{expr: "a + b", vars: map[string]host.QuantityInput{"a": {Value: 10, Unit: "mL"}, "b": {Value: 5, Unit: "mg"}}},
	} {
		if _, err := h.Compute.Eval(tc.expr, tc.vars, ""); err == nil {
			t.Errorf("Eval(%q) unexpectedly accepted incompatible units", tc.expr)
		}
	}

	sres, err := h.Compute.Eval(`\frac{C_2 \times V_2}{C_1}`, map[string]host.QuantityInput{
		"C_1": {Value: 100},
		"C_2": {Value: 2},
		"V_2": {Value: 5000},
	}, "")
	if err != nil {
		t.Fatalf("Compute.Eval latex expr: %v", err)
	}
	if sres.Base != 100 {
		t.Fatalf("expected scalar 100, got %v", sres.Base)
	}

	cat, err := h.Viz.Catalog()
	if err != nil || !strings.Contains(cat, `"calculator"`) {
		t.Fatalf("Viz.Catalog failed: err=%v cat=%s", err, cat)
	}

	undeclaredBindJSON := json.RawMessage(`{"id":"d_bad","title":"Dilution","groups":["Ctrl"],"nodes":[{"id":"n1","kind":"vessel","role":"primary","label":"Total","bind":"undeclared_tot"}],"inputs":[{"id":"v","label":"Vol","value":100,"unit":"uL"}],"derived":[{"id":"tot","label":"Tot","expr":"2 * v","unit":"uL"}]}`)
	if _, err := h.Viz.Compose("d_bad", undeclaredBindJSON); err == nil || !strings.Contains(err.Error(), "not declared") {
		t.Fatalf("expected undeclared bind error, got: %v", err)
	}

	specJSON := json.RawMessage(`{"id":"d1","title":"Dilution","groups":["Ctrl"],"nodes":[{"id":"n1","kind":"vessel","role":"primary","label":"Total","bind":"tot"}],"inputs":[{"id":"v","label":"Vol","value":100,"unit":"uL"}],"derived":[{"id":"tot","label":"Tot","expr":"2 * v","unit":"uL"}],"constraints":[{"id":"positive","label":"Positive","expr":"v > 0 uL"}]}`)
	out, err := h.Viz.Compose("d1", specJSON)
	if err != nil || !strings.Contains(out, `"formatted": "200 uL"`) {
		t.Fatalf("Viz.Compose failed: err=%v out=%s", err, out)
	}
	out, err = h.Viz.Patch("d1", "v", 150)
	if err != nil || !strings.Contains(out, `"formatted": "300 uL"`) || !strings.Contains(out, `"value_label": "300 uL"`) {
		t.Fatalf("Viz.Patch failed to update derived/node: err=%v out=%s", err, out)
	}
	compiled, err := h.Viz.CompileToAsterML("d1")
	if err != nil || !strings.Contains(compiled, `expr: "2 * v"`) {
		t.Fatalf("Viz.CompileToAsterML lost formula: err=%v out=%s", err, compiled)
	}
	if _, ok := interface{}(asterviz.InteractiveScene{}).(asterviz.InteractiveScene); !ok {
		t.Fatal("unreachable")
	}
}

func TestAgentApplyOpsRespectsPolicyAbortOnPinnedAndRematerializesFillOps(t *testing.T) {
	src := `---
asterml: "2.1"
id: exp-pin-guard
title: Agent Pin Guard Test
---

` + "```asterlab" + `
kind: param_table
id: drug_params
schema: 1
rows:
  - key: top_conc
    label: Top Conc
    value: 100
    unit: uM
` + "```" + `

` + "```asterlab" + `
kind: plate
id: p_dose
schema: 1
format: 96
groups: {}
pinned_wells: [A4]
fill_ops:
  - id: op_grad
    kind: serial_dilution
    wells: [A1:A6]
    layer: concentration
    top_ref: "$param.top_conc"
    factor: 2
    unit: uM
overrides:
  - well: A4
    layer: concentration
    value: "15 uM"
    pinned: true
    reason: "human anchor"
layers:
  concentration:
    A1: "100 uM"
    A4: "15 uM"
` + "```" + `
`

	if _, err := asterdoc.Parse(src); err != nil {
		t.Fatalf("fixture must parse cleanly: %v", err)
	}
	findAnchor := func(s, needle string) (string, string) {
		lines := strings.Split(s, "\n")
		for i, line := range lines {
			if strings.Contains(line, needle) {
				return tx.HashlineTag(i+1, line), line
			}
		}
		t.Fatalf("line containing %q not found", needle)
		return "", ""
	}

	// 1. Agent mutation attempting to overwrite human-pinned A4 via hybrid edit MUST abort with ErrPinnedWellConflict.
	a4Anchor, a4Line := findAnchor(src, `A4: "15 uM"`)
	_, err := ApplyOpsWithMeta(src, []tx.EditOp{{
		Anchor:      a4Anchor,
		Replacement: strings.Replace(a4Line, `"15 uM"`, `"999 uM"`, 1),
	}}, false)
	var pinErr *docengine.ErrPinnedWellConflict
	if !errors.As(err, &pinErr) {
		t.Fatalf("expected ErrPinnedWellConflict when Agent edits pinned well A4, got %v", err)
	}

	// 2. Agent mutation changing param_table top_conc (without touching pinned A4) succeeds,
	// re-materializes A1..A6, preserves A4=15 uM, and stamps fresh CacheMeta.SolverDigest.
	valAnchor, valLine := findAnchor(src, "value: 100")
	res, err := ApplyOpsWithMeta(src, []tx.EditOp{{
		Anchor:      valAnchor,
		Replacement: strings.Replace(valLine, "100", "200", 1),
	}}, false)
	if err != nil {
		t.Fatalf("expected param_table edit preserving pin to succeed, got %v", err)
	}
	parsed, pErr := asterdoc.Parse(res.NextSource)
	if pErr != nil {
		t.Fatalf("parse rematerialized source: %v", pErr)
	}
	pl, ok := parsed.PlateByID("p_dose")
	if !ok || pl == nil {
		t.Fatalf("plate p_dose missing after ApplyOpsWithMeta")
	}
	if pl.Layers["concentration"]["A1"] != "200 uM" {
		t.Fatalf("expected A1 rematerialized to 200 uM, got %q", pl.Layers["concentration"]["A1"])
	}
	if pl.Layers["concentration"]["A4"] != "15 uM" {
		t.Fatalf("expected pinned A4 preserved at 15 uM, got %q", pl.Layers["concentration"]["A4"])
	}
	if pl.CacheMeta == nil || !strings.HasPrefix(pl.CacheMeta.SolverDigest, "sha256:") {
		t.Fatalf("expected fresh CacheMeta.SolverDigest stamped on FillOp plate, got %+v", pl.CacheMeta)
	}

	// 3. Stratum-3 sealed document blocks Design edits.
	sealedSrc := strings.Replace(src, `title: Agent Pin Guard Test`, "title: Sealed Doc\nseal:\n  design_sha256: \"abc123\"", 1)
	sValAnchor, sValLine := findAnchor(sealedSrc, "value: 100")
	_, err = ApplyOpsWithMeta(sealedSrc, []tx.EditOp{{
		Anchor:      sValAnchor,
		Replacement: strings.Replace(sValLine, "100", "50", 1),
	}}, false)
	var sealErr *docengine.ErrSealedDesign
	if !errors.As(err, &sealErr) {
		t.Fatalf("expected ErrSealedDesign on sealed doc, got %v", err)
	}
}
