package ui

import (
	"time"

	"github.com/LLLin000/AsterCore/asterviz"
	"github.com/LLLin000/AsterUI/agent"
	"github.com/LLLin000/AsterNous/pkg/control"
)

// SeedDemoTranscript populates store with a representative scientific design
// conversation (trajectory, Markdown + Unicode math, interactive AsterViz
// reagent prep card, citations, and inline unified-diff approval).
func SeedDemoTranscript(store *ChatStore) {
	store.Sessions.Set([]SessionMeta{
		{ID: "default", Title: "IF Staining Design", DocID: "exp-if.asterml", TurnCount: 1, UpdatedAt: time.Now()},
		{ID: "sess-biofilm", Title: "Biofilm MIC Plate", DocID: "biofilm.asterml", TurnCount: 3, UpdatedAt: time.Now().Add(-2 * time.Hour)},
	})
	store.ActiveSessionID.Set("default")
	store.SelectedModel.Set("deepseek-chat")
	store.AddAttachment(PendingAttachment{
		ID:       "att-demo-1",
		Name:     "anti-CD31-datasheet.pdf",
		Kind:     "pdf",
		MIMEType: "application/pdf",
		Data:     []byte("%PDF-1.4 demo"),
	})

	asst := store.BeginUserTurn("Design 4-group IF staining (3 replicates/group, 100 uL/well, 20% overage) and update replicates to 4.", "demo-1")
	store.ApplyEvent(control.HarnessEvent{
		Kind:   control.EventThinkingDelta,
		TurnID: "demo-1",
		Text:   "Inspect active AsterML document first, then run quantity-aware calc and propose an atomic edit.",
	})
	store.ApplyEvent(control.HarnessEvent{Kind: control.EventToolStarted, TurnID: "demo-1", ToolName: "read"})
	store.ApplyEvent(control.HarnessEvent{Kind: control.EventToolResult, TurnID: "demo-1", ToolName: "read"})
	store.ApplyEvent(control.HarnessEvent{Kind: control.EventToolStarted, TurnID: "demo-1", ToolName: "calc"})
	store.ApplyEvent(control.HarnessEvent{Kind: control.EventToolResult, TurnID: "demo-1", ToolName: "calc"})

	// Enrich trajectory rows with realistic timings and targets.
	asst.Activities.Set([]agent.ActivityItem{
		{ID: "read-1", ToolName: "read", Detail: "exp-if.asterml", Status: agent.StatusCompleted, DurationMs: 38},
		{ID: "calc-2", ToolName: "calc", Detail: "16 × 100 uL × 1.2", Status: agent.StatusCompleted, DurationMs: 4},
	})

	store.ApplyEvent(control.HarnessEvent{
		Kind:   control.EventTextDelta,
		TurnID: "demo-1",
		Text: "### Reagent Prep Summary\n\n" +
			"- **Groups**: 4 groups × 4 replicates = **16 wells**\n" +
			"- **Net volume**: `16 × 100 uL = 1.60 mL`\n" +
			"- **With 20% overage**: `1.60 mL × 1.2 = 1.92 mL`\n\n" +
			"Adjust replicates below to recalculate deterministically without calling the LLM.",
	})

	demoSpec := []byte(`{
		"id": "if-reagent-prep",
		"title": "IF Reagent Dilution & Prep",
		"groups": ["Ctrl", "Treat A", "Treat B", "Treat C"],
		"inputs": [
			{"id": "replicates", "label": "Replicates / Group", "value": 4, "unit": "", "min": 1, "max": 24, "step": 1},
			{"id": "well_vol", "label": "Vol / Well", "value": 100, "unit": "uL", "min": 20, "max": 500, "step": 25},
			{"id": "overage", "label": "Overage", "value": 20, "unit": "%", "min": 0, "max": 50, "step": 5}
		],
		"derived": [
			{"id": "total_wells", "label": "Total Wells", "expr": "4 * replicates", "unit": ""},
			{"id": "net_vol", "label": "Net Volume", "expr": "4 * replicates * well_vol", "unit": "mL"},
			{"id": "prep_vol", "label": "Prep Volume", "expr": "4 * replicates * well_vol * (1 + overage)", "unit": "mL"},
			{"id": "stock_vol", "label": "Primary Ab (1:200)", "expr": "(4 * replicates * well_vol * (1 + overage)) / 200", "unit": "uL"}
		],
		"constraints": [
			{"id": "tube_cap", "label": "Fits 5 mL Tube", "expr": "prep_vol <= 5 mL"}
		],
		"nodes": [
			{"id": "master_mix", "kind": "vessel", "role": "primary", "label": "Master Mix Tube", "bind": "prep_vol", "fill_frac": 0.45},
			{"id": "ab_aliquot", "kind": "vessel", "role": "secondary", "label": "Antibody Stock", "bind": "stock_vol", "fill_frac": 0.25}
		]
	}`)
	if sc, err := asterviz.ComposeInteractiveScene("if-reagent-prep", demoSpec); err == nil {
		store.AttachInteractiveScene("demo-1", sc)
	}

	asst.Citations.Set([]agent.CitationItem{
		{ID: "c1", Label: "exp-if.asterml", URI: "asterml://current/objects"},
		{ID: "c2", Label: "Experimental Design", URI: "skill://experimental-design"},
	})
	store.ApplyEvent(control.HarnessEvent{
		Kind:        control.EventApprovalRequired,
		TurnID:      "demo-1",
		InterruptID: "demo-int-1",
		DiffPreview: "--- exp-if.asterml\n+++ exp-if.asterml\n@@ -12,1 +12,1 @@\n-replicates: 3\n+replicates: 4\n",
	})
	if ap := asst.Approval.Peek(); ap != nil {
		cp := *ap
		cp.URI = "exp-if.asterml"
		cp.ExpectedHash = "a8f3c210e4b1"
		asst.Approval.Set(&cp)
	}
	store.Usage.Set(agent.UsageSnapshot{
		InputTokens:      1840,
		CachedTokens:     1420,
		OutputTokens:     195,
		ToolSteps:        2,
		MaxToolSteps:     24,
		EstimatedCostUSD: 0.0038,
	})
	store.Trace.Set(TraceSnapshot{
		TotalTurns:   1,
		ToolCalls:    2,
		ToolErrors:   0,
		CacheHitRate: 0.772,
	})
}
