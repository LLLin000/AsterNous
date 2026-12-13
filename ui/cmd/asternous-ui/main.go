package main

import (
	"log"

	"github.com/LLLin000/AsterUI/agent"
	"github.com/LLLin000/AsterUI/components"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	asternous "github.com/LLLin000/AsterNous"
	"github.com/LLLin000/AsterNous/pkg/control"
	nousui "github.com/LLLin000/AsterNous/ui"
)

func seedDemoTranscript(store *nousui.ChatStore) {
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
			"- **With 20% overage**: $$V_{prep} = 1.60\\text{ mL} \\times 1.2 = 1.92\\text{ mL}$$\n\n" +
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
	store.Trace.Set(nousui.TraceSnapshot{
		TotalTurns:   1,
		ToolCalls:    2,
		ToolErrors:   0,
		CacheHitRate: 0.772,
	})
	_ = asternous.DialectOpenAI
}

func main() {
	store := nousui.NewChatStore()
	seedDemoTranscript(store)

	mygo.App.WhenReady(func() {
		win := mygo.NewWindow(mygo.WindowOptions{
			Title:  "AsterNous · Scientific Design Harness",
			Width:  1080,
			Height: 740,
			Content: ui.View(func() {
				tok := components.Tokens()
				ui.Column().Style(
					s.Width(s.Fill),
					s.Height(s.Fill),
					s.Background(tok.Canvas),
				).Children(func() {
					ui.Row().Style(
						s.Width(s.Fill),
						s.Align(s.Center),
						s.Justify(s.SpaceBetween),
						s.Padding(float32(tok.Spacing8), float32(tok.Spacing16)),
						s.Background(tok.Surface),
					).Children(func() {
						ui.Text("AsterNous").Style(
							s.FontSize(float32(tok.TextSection)),
							s.FontWeight(s.Semibold),
							s.TextColor(tok.Text),
						)
						components.Segmented(store.ActiveTab, "Chat", "Settings")
						components.Switch(store.MobilePreview, "402×874 Mobile")
					})
					components.HairlineDivider()

					ui.Box().Style(
						s.Width(s.Fill),
						s.Grow(1),
						s.MinHeight(0),
						s.Align(s.Center),
					).Children(func() {
						ui.Box().Style(s.Dynamic(func() s.Attr {
							if store.MobilePreview.Get() {
								return s.Of(
									s.Width(402),
									s.Height(s.Fill),
									s.BorderWidth(1),
									s.BorderColor(tok.BorderStrong),
								)
							}
							return s.Of(s.Width(s.Fill), s.Height(s.Fill))
						})).Children(func() {
							ui.Show(func() bool { return store.ActiveTab.Get() == 0 }, func() {
								nousui.RenderChat(store, nousui.ChatCallbacks{
									OnSend: func(prompt string) {
										t := store.BeginUserTurn(prompt, "")
										store.ApplyEvent(control.HarnessEvent{
											Kind:   control.EventTextDelta,
											TurnID: t.ID,
											Text:   "Preview mode: configure a live model in **Settings -> Models** or embed via `asternous.OpenSession`.",
										})
										store.ApplyEvent(control.HarnessEvent{
											Kind:   control.EventTurnCompleted,
											TurnID: t.ID,
										})
									},
									OnApprove: func(id string, approved bool) {
										_ = id
										_ = approved
									},
								})
							}, func() {
								nousui.RenderSettings(store, store.MobilePreview.Get(), nil)
							})
						})
					})
				})
			}),
		})
		_ = win
	})

	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
