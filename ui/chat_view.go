package ui

import (
	"github.com/LLLin000/AsterUI/agent"
	"github.com/LLLin000/AsterUI/components"
	"github.com/LLLin000/AsterUI/tokens"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// ChatCallbacks bundles user actions emitted from RenderChat.
type ChatCallbacks struct {
	OnSend          func(prompt string)
	OnSteer         func(prompt string)
	OnStop          func()
	OnApprove       func(interruptID string, approved bool)
	OnOpenCitation  func(agent.CitationItem)
	OnAttach        func()
	OnSelectModel   func(modelID string)
	OnNewSession    func()
	OnSwitchSession func(sessionID string)
	OnInsertAsterML func(asterml string)
	StaticOrb       bool
}

var defaultStarters = []agent.StarterPrompt{
	{
		Title:  "配液稀释计算",
		Prompt: "Calculate working buffer prep for 4 groups × 4 replicates × 100 uL with 20% overage.",
	},
	{
		Title:  "审查实验设计遗漏",
		Prompt: "Critique the current AsterML protocol for missing controls, unit errors, or timing conflicts.",
	},
	{
		Title:  "查文献 / 抗体说明书",
		Prompt: "Search PubMed and vendor datasheets for recommended IF blocking and primary antibody dilution.",
	},
}

// RenderChat renders the full Scientific Harness conversation canvas:
// WelcomeHero when empty, ScrollView conversation feed (UserBubble +
// AssistantTurn with 3D AsterOrb, vertical Trajectory, Markdown, Citations,
// semantic ApprovalCard), and elevated floating Composer capsule.
func RenderChat(store *ChatStore, cb ChatCallbacks) ui.Element {
	tok := components.Tokens()
	if cb.OnInsertAsterML != nil {
		store.OnInsertAsterML = cb.OnInsertAsterML
	}
	mdOpts := &markdown.Options{
		Reveal: &markdown.Reveal{Unit: markdown.ByWord},
	}

	return ui.Column().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Background(tok.Canvas),
	).Children(func() {
		ui.Show(func() bool { return len(store.Sessions.Get()) > 0 || cb.OnNewSession != nil }, func() {
			renderSessionStrip(tok, store, cb)
		})
		ui.Column().Style(
			s.Width(s.Fill),
			s.Grow(1),
			s.MinHeight(0),
			s.Align(s.Center),
		).Children(func() {
			ui.Show(func() bool { return len(store.Turns.Get()) == 0 }, func() {
				agent.WelcomeHero(tok, defaultStarters, cb.StaticOrb, cb.OnSend)
			}, func() {
				ui.ScrollView().Style(
					s.Width(s.Fill),
					s.Grow(1),
					s.MinHeight(0),
				).Children(func() {
					ui.Column().Style(
						s.Width(s.Fill),
						s.Align(s.Center),
						s.Padding(float32(tok.Spacing16), float32(tok.Spacing16), float32(tok.Spacing24), float32(tok.Spacing16)),
					).Children(func() {
						ui.Column().Style(
							s.Width(s.Fill),
							s.MaxWidth(760),
							s.Gap(float32(tok.Spacing16)),
						).Children(func() {
							for _, turn := range store.Turns.Get() {
								t := turn
								if t.Mine {
									agent.UserBubble(tok, t.Text)
									continue
								}
								agent.AssistantTurn(tok, t, agent.TurnOptions{
									TranscriptMode: store.Settings.Get().TranscriptMode,
									Markdown:       mdOpts,
									StaticOrb:      cb.StaticOrb,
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
							}
						})
					})
				})
			})
		})

		ui.Column().Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Padding(float32(tok.Spacing8), float32(tok.Spacing16), float32(tok.Spacing12), float32(tok.Spacing16)),
		).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.MaxWidth(760)).Children(func() {
				agent.Composer(tok, agent.ComposerOptions{
					Input:              store.Input,
					Streaming:          store.Streaming,
					Effort:             store.Effort,
					Usage:              store.Usage,
					UsageMode:          store.Settings.Get().UsageMode,
					ModelLabel:         store.Settings.Get().ModelID,
					Models:             DefaultModelCatalog(),
					SelectedModel:      store.SelectedModel,
					ModelPickerOpen:    store.ModelPickerOpen,
					OnSelectModel:      func(id string) { store.SelectModel(id); if cb.OnSelectModel != nil { cb.OnSelectModel(id) } },
					Attachments:        store.AttachmentChips,
					OnAttach:           cb.OnAttach,
					OnRemoveAttachment: store.RemoveAttachment,
					OnSend:             cb.OnSend,
					OnSteer:            cb.OnSteer,
					OnStop:             cb.OnStop,
				})
			})
		})
	})
}

func renderSessionStrip(tok tokens.Tokens, store *ChatStore, cb ChatCallbacks) {
	sessions := store.Sessions.Get()
	activeID := store.ActiveSessionID.Get()
	ui.Row().Style(
		s.Width(s.Fill),
		s.Padding(float32(tok.Spacing8), float32(tok.Spacing16)),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.Gap(float32(tok.Spacing8)),
		s.BorderWidth(1),
		s.BorderColor(tok.BorderSubtle),
	).Children(func() {
		ui.Row().Style(
			s.Align(s.Center),
			s.Gap(float32(tok.Spacing4)),
			s.Wrap(true),
		).Children(func() {
			for _, sm := range sessions {
				sess := sm
				active := sess.ID == activeID
				bg := s.Transparent
				fg := tok.TextMuted
				if active {
					bg = tok.ElementBg
					fg = tok.Text
				}
				btn := ui.ButtonBase().
					Label("Session " + sess.Title).
					Style(
						s.Padding(float32(tok.Spacing4), float32(tok.Spacing8)),
						s.Radius(float32(tok.ControlRadius)),
						s.Background(bg),
						s.Hover(s.Background(tok.GhostHover)),
						s.Cursor(s.CursorPointer),
					).
					Children(func() {
						ui.Text(sess.Title).Style(
							s.FontSize(float32(tok.TextMeta)),
							s.FontWeight(s.Medium),
							s.TextColor(fg),
							s.SingleLine(true),
						)
					})
				btn.OnClick(func() {
					store.SwitchSession(sess.ID)
					if cb.OnSwitchSession != nil {
						cb.OnSwitchSession(sess.ID)
					}
				})
			}
		})

		components.ButtonWith("+ New", components.ButtonOptions{
			Variant: components.ButtonGhost,
		}).OnClick(func() {
			if cb.OnNewSession != nil {
				cb.OnNewSession()
				return
			}
			store.NewSession("", "")
		})
	})
}
