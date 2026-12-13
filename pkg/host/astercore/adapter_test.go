package astercore

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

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

	specJSON := json.RawMessage(`{"id":"d1","title":"Dilution","groups":["Ctrl"],"inputs":[{"id":"v","label":"Vol","value":100,"unit":"uL"}],"derived":[{"id":"tot","label":"Tot","expr":"2 * v","display_unit":"uL"}]}`)
	out, err := h.Viz.Compose("d1", specJSON)
	if err != nil || !strings.Contains(out, "200") {
		t.Fatalf("Viz.Compose failed: err=%v out=%s", err, out)
	}
}
