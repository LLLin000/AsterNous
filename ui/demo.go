package ui

import (
	"github.com/LLLin000/AsterNous/pkg/control"
	"github.com/LLLin000/AsterUI/agent"
)

// SeedDemoTranscript seeds a self-contained demo conversation (thinking,
// tools, citations, approval card, usage/trace) for preview windows and
// screenshot tests. No network or session required.
func SeedDemoTranscript(store *ChatStore) {
	if store == nil {
		return
	}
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
	store.ApplyEvent(control.HarnessEvent{
		Kind:   control.EventTextDelta,
		TurnID: "demo-1",
		Text: "### Reagent Prep Summary\n\n" +
			"- **Groups**: 4 groups × 4 replicates = **16 wells**\n" +
			"- **Net volume**: `16 × 100 uL = 1.60 mL`\n" +
			"- **With 20% overage**: `1.60 mL × 1.2 = 1.92 mL`\n\n" +
			"$$V_{prep} = 1.60\\text{ mL} \\times 1.2 = 1.92\\text{ mL}$$\n\n" +
			"Please review and approve the proposed document update below.",
	})
	asst.Citations.Set([]agent.CitationItem{
		{ID: "c1", Label: "asterml://current/objects", URI: "asterml://current/objects"},
		{ID: "c2", Label: "skill://experimental-design", URI: "skill://experimental-design"},
	})
	store.ApplyEvent(control.HarnessEvent{
		Kind:        control.EventApprovalRequired,
		TurnID:      "demo-1",
		InterruptID: "demo-int-1",
		DiffPreview: "--- exp-if.asterml\n+++ exp-if.asterml\n@@ -12,1 +12,1 @@\n-replicates: 3\n+replicates: 4\n",
	})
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
