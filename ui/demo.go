package ui

import (
	"github.com/LLLin000/AsterUI/agent"
	"github.com/LLLin000/AsterNous/pkg/control"
)

// SeedDemoTranscript populates store with a representative scientific design
// conversation (trajectory, Markdown + Unicode math, citations, and inline
// unified-diff approval) for previews and visual tests.
func SeedDemoTranscript(store *ChatStore) {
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
			"Review and approve the proposed document update below.",
	})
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
		InputTokens:  1840,
		CachedTokens: 1420,
		OutputTokens: 195,
		ToolSteps:    2,
		MaxToolSteps: 24,
	})
	store.Trace.Set(TraceSnapshot{
		TotalTurns:   1,
		ToolCalls:    2,
		ToolErrors:   0,
		CacheHitRate: 0.772,
	})
}
