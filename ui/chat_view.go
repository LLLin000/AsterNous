package ui

import (
	"github.com/LLLin000/AsterUI/agent"
	"github.com/LLLin000/AsterUI/components"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// ChatCallbacks bundles user actions emitted from RenderChat.
type ChatCallbacks struct {
	OnSend         func(prompt string)
	OnSteer        func(prompt string)
	OnStop         func()
	OnApprove      func(interruptID string, approved bool)
	OnOpenCitation func(agent.CitationItem)
}

// RenderChat renders the full Scientific Harness conversation canvas:
// virtualized Turn list (UserBubble + AssistantTurn with Trajectory,
// streaming Markdown, CitationBar, ApprovalCard) and Composer + UsageBar.
func RenderChat(store *ChatStore, cb ChatCallbacks) ui.Element {
	tok := components.Tokens()
	mdOpts := &markdown.Options{
		Reveal: &markdown.Reveal{Unit: markdown.ByWord},
	}

	var list *ui.ListElement[*agent.TurnModel, string]
	return ui.Column().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Background(tok.Canvas),
	).Children(func() {
		ui.Column().Style(
			s.Width(s.Fill),
			s.Grow(1),
			s.MinHeight(0),
			s.Align(s.Center),
		).Children(func() {
			ui.Show(func() bool { return len(store.Turns.Get()) == 0 }, func() {
				ui.Column().Style(
					s.Grow(1),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Gap(float32(tok.Spacing8)),
					s.Padding(float32(tok.Spacing24)),
				).Children(func() {
					ui.Text("AsterNous Scientific Harness").Style(
						s.FontSize(float32(tok.TextSection)),
						s.FontWeight(s.Semibold),
						s.TextColor(tok.Text),
					)
					ui.Text("Ask about experimental design, protocols, dilutions, or literature.").Style(
						s.FontSize(float32(tok.TextBody)),
						s.TextColor(tok.TextMuted),
					)
				})
			}, func() {
				list = ui.List(store.Turns, func(t *agent.TurnModel) string { return t.ID }, func(t *agent.TurnModel, _ ui.ListRow) {
					ui.Column().Style(
						s.Width(s.Fill),
						s.Align(s.Center),
					).Children(func() {
						ui.Column().Style(
							s.Width(s.Fill),
							s.MaxWidth(760),
						).Children(func() {
							if t.Mine {
								agent.UserBubble(tok, t.Text)
								return
							}
							agent.AssistantTurn(tok, t, agent.TurnOptions{
								TranscriptMode: store.Settings.Get().TranscriptMode,
								Markdown:       mdOpts,
								OnOpenCitation: cb.OnOpenCitation,
								OnApprove: func(sp agent.ApprovalSpec) {
									if cb.OnApprove != nil {
										cb.OnApprove(sp.InterruptID, true)
									}
									store.ClearApproval(sp.InterruptID)
								},
								OnDecline: func(sp agent.ApprovalSpec) {
									if cb.OnApprove != nil {
										cb.OnApprove(sp.InterruptID, false)
									}
									store.ClearApproval(sp.InterruptID)
								},
							})
						})
					})
				}).RowStyle(s.Padding(float32(tok.Spacing8), float32(tok.Spacing16))).Style(
					s.Width(s.Fill),
					s.Grow(1),
				)
				_ = list
			})
		})

		components.HairlineDivider()

		ui.Column().Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Padding(float32(tok.Spacing12), float32(tok.Spacing16)),
		).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.MaxWidth(760)).Children(func() {
				agent.Composer(tok, agent.ComposerOptions{
					Input:     store.Input,
					Streaming: store.Streaming,
					Effort:    store.Effort,
					Usage:     store.Usage,
					UsageMode: store.Settings.Get().UsageMode,
					OnSend:    cb.OnSend,
					OnSteer:   cb.OnSteer,
					OnStop:    cb.OnStop,
				})
			})
		})
	})
}
