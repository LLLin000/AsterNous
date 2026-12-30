package runtime

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LLLin000/AsterCore/asterdoc"
	"github.com/LLLin000/AsterNous/pkg/aci"
	"github.com/LLLin000/AsterNous/pkg/compaction"
	astercorehost "github.com/LLLin000/AsterNous/pkg/host/astercore"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

func TestComputeMinimalActionsAndL0TokenBudget(t *testing.T) {
	// 1. L0 cold-prefix budget MUST stay untouched (<= 1600B, <= 450 tokens).
	prefix := BuildStaticPrefixWithACI("")
	if len(prefix) > 1600 {
		t.Fatalf("L0 static prefix bloated (%d bytes > 1600B)", len(prefix))
	}
	if est := compaction.EstimateRawTokens(nil, prefix); est > 450 {
		t.Fatalf("L0 static prefix tokens bloated (%d > 450)", est)
	}

	// 2. Unified compute tool accepts all 4 new minimal Draft-first actions.
	vault := t.TempDir()
	docPath := filepath.Join(vault, "exp.md")
	docSrc := "---\nasterml: \"2.1\"\nid: exp-rt-min\ntitle: RT Min\nstage: planned\n---\n"
	if err := os.WriteFile(docPath, []byte(docSrc), 0o644); err != nil {
		t.Fatalf("write doc: %v", err)
	}
	liveDoc, err := tx.OpenLiveDocument(docPath)
	if err != nil {
		t.Fatalf("OpenLiveDocument: %v", err)
	}
	gate := tx.NewHarnessGate(vault, func(string) bool { return true })
	host := astercorehost.NewHost(liveDoc, gate)
	drafts, err := aci.OpenDraftStore(vault, "rt-min")
	if err != nil {
		t.Fatalf("OpenDraftStore: %v", err)
	}
	h := &ScientificHarness{
		ACI: aci.NewService(aci.Config{
			Host:      host,
			Doc:       liveDoc,
			Gate:      gate,
			Drafts:    drafts,
			SessionID: "rt-min",
		}),
	}
	ct := buildUnifiedComputeTool(h)
	cases := []struct {
		name string
		args string
	}{
		{"centrifuge", `{"action":"centrifuge","rotor":"f45","rcf":12000}`},
		{"group_mastermix", `{"action":"group_mastermix","reaction_count":8,"reaction_vol_ul":20,"overage_pct":10,"components":[{"name":"Mix","stock":2,"target":1,"unit":"X"},{"name":"Water","role":"water"}]}`},
		{"reagent_budget", `{"action":"reagent_budget","items":[{"name":"PBS","required_qty":50,"unit":"mL","available_stock":0.25,"stock_unit":"L"}]}`},
		{"aliquot_transfer", `{"action":"aliquot_transfer","rows":[{"source_id":"S1","stock_vol_ul":300,"dead_vol_ul":15,"aliquot_vol_ul":80,"dest_ids":["A","B","C"]}]}`},
	}
	for _, tc := range cases {
		pw, err := ct.PrepareWrite(context.Background(), "call-"+tc.name, tc.args)
		if err != nil {
			t.Fatalf("%s PrepareWrite failed: %v", tc.name, err)
		}
		if pw == nil || pw.BlockedOutput == "" {
			t.Fatalf("%s expected Draft-first immediate output, got %+v", tc.name, pw)
		}
		var env map[string]any
		if err := json.Unmarshal([]byte(pw.BlockedOutput), &env); err != nil {
			t.Fatalf("%s invalid JSON output: %v", tc.name, err)
		}
		if ok, _ := env["ok"].(bool); !ok {
			t.Fatalf("%s expected ok=true, got %s", tc.name, pw.BlockedOutput)
		}
	}
}

func TestHelpCardsMinimalTemplatesParseClean(t *testing.T) {
	for _, kind := range []string{"centrifuge", "molarity", "group_mastermix", "reagent_budget", "aliquot_transfer"} {
		sp, ok := lookupCardSpec(kind)
		if !ok {
			t.Fatalf("missing help_cards spec for %q", kind)
		}
		if strings.Contains(sp.Template, "formula:") || strings.Contains(sp.Template, "columns:") || strings.Contains(sp.Template, "dest_count:") {
			t.Fatalf("help_cards template for %q still contains boilerplate:\n%s", kind, sp.Template)
		}
		src := "---\nasterml: \"2.1\"\nid: exp-hc-" + kind + "\ntitle: HC\nstage: planned\n---\n\n" + sp.Template + "\n"
		if _, err := asterdoc.Parse(src); err != nil {
			t.Fatalf("help_cards template %q failed asterdoc.Parse: %v\n%s", kind, err, src)
		}
	}
}
