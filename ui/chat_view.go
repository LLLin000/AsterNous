package ui

import (
	"fmt"
	"strings"

	asternous "github.com/LLLin000/AsterNous"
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
		ui.Show(func() bool { return len(store.Ledger.Get()) > 0 }, func() {
			renderDesignLedgerStrip(tok, store)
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

type ledgerKindSpec struct {
	kind  asternous.InfoStateKind
	label string
	plural string
}

var ledgerStripKinds = []ledgerKindSpec{
	{asternous.StateConfirmedFact, "Fact", "facts"},
	{asternous.StateUserConstraint, "Constraint", "constraints"},
	{asternous.StateConfirmedDecision, "Decision", "decisions"},
	{asternous.StateEvidenceRef, "Evidence", "evidence"},
	{asternous.StateCandidateOption, "Candidate", "candidates"},
	{asternous.StateOpenQuestion, "Question", "questions"},
}

func ledgerPillColors(tok tokens.Tokens, kind asternous.InfoStateKind) (s.Color, s.Color) {
	switch kind {
	case asternous.StateConfirmedFact:
		return tok.NeutralBg, tok.NeutralText
	case asternous.StateUserConstraint:
		return tok.WarningBg, tok.WarningText
	case asternous.StateConfirmedDecision:
		return tok.SuccessBg, tok.SuccessText
	case asternous.StateEvidenceRef:
		return tok.InfoBg, tok.InfoText
	case asternous.StateCandidateOption:
		return tok.AccentSoftBg, tok.AccentText
	case asternous.StateOpenQuestion:
		return tok.ElementBg, tok.TextMuted
	default:
		return tok.ElementBg, tok.TextMuted
	}
}

func renderDesignLedgerStrip(tok tokens.Tokens, store *ChatStore) {
	entries := store.Ledger.Get()
	expanded := store.LedgerExpanded.Get()

	counts := make(map[asternous.InfoStateKind]int, len(ledgerStripKinds))
	for _, e := range entries {
		counts[e.Kind]++
	}
	parts := make([]string, 0, len(ledgerStripKinds))
	for _, spec := range ledgerStripKinds {
		if n := counts[spec.kind]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, spec.plural))
		}
	}
	summaryText := strings.Join(parts, " · ")
	if summaryText == "" {
		summaryText = fmt.Sprintf("%d entries", len(entries))
	}

	toggleLabel := "Show"
	if expanded {
		toggleLabel = "Hide"
	}

	ui.Column().Style(
		s.Width(s.Fill),
		s.Padding(float32(tok.Spacing4), float32(tok.Spacing16)),
		s.Background(tok.Surface),
		s.BorderWidth(1),
		s.BorderColor(tok.BorderSubtle),
		s.Gap(float32(tok.Spacing4)),
	).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(float32(tok.Spacing8)),
		).Children(func() {
			ui.Row().Style(
				s.Align(s.Center),
				s.Gap(float32(tok.Spacing8)),
			).Children(func() {
				ui.Text("Design Ledger").Style(
					s.FontSize(float32(tok.TextMeta)),
					s.FontWeight(s.Semibold),
					s.TextColor(tok.Text),
					s.SingleLine(true),
				)
				ui.Text(summaryText).Style(
					s.FontSize(float32(tok.TextMeta)),
					s.TextColor(tok.TextMuted),
					s.SingleLine(true),
				)
			})
			components.ButtonWith(toggleLabel, components.ButtonOptions{
				Variant: components.ButtonGhost,
			}).OnClick(func() {
				store.LedgerExpanded.Set(!expanded)
			})
		})

		ui.Show(func() bool { return expanded }, func() {
			ui.Row().Style(
				s.Width(s.Fill),
				s.Wrap(true),
				s.Gap(float32(tok.Spacing4)),
			).Children(func() {
				for _, spec := range ledgerStripKinds {
					for _, item := range entries {
						if item.Kind != spec.kind {
							continue
						}
						entry := item
						bg, fg := ledgerPillColors(tok, entry.Kind)
						pillText := fmt.Sprintf("%s: %s", spec.label, entry.Summary)
						if entry.Kind == asternous.StateCandidateOption {
							btn := ui.ButtonBase().
								Label("Confirm " + entry.Summary).
								Style(
									s.Padding(float32(tok.Spacing4), float32(tok.Spacing8)),
									s.Radius(float32(tok.PillRadius)),
									s.Background(bg),
									s.BorderWidth(1),
									s.BorderColor(tok.BorderSubtle),
									s.Hover(s.Background(tok.ElementHover)),
									s.Cursor(s.CursorPointer),
								).
								Children(func() {
									ui.Text(pillText).Style(
										s.FontSize(float32(tok.TextMeta)),
										s.FontWeight(s.Medium),
										s.TextColor(fg),
										s.SingleLine(true),
									)
								})
							btn.OnClick(func() {
								if store.OnUpsertLedger == nil {
									return
								}
								promoted := entry
								promoted.Kind = asternous.StateConfirmedDecision
								_ = store.OnUpsertLedger(promoted)
							})
							continue
						}
						ui.Row().Style(
							s.Padding(float32(tok.Spacing4), float32(tok.Spacing8)),
							s.Radius(float32(tok.PillRadius)),
							s.Background(bg),
							s.BorderWidth(1),
							s.BorderColor(tok.BorderSubtle),
						).Children(func() {
							ui.Text(pillText).Style(
								s.FontSize(float32(tok.TextMeta)),
								s.TextColor(fg),
								s.SingleLine(true),
							)
						})
					}
				}
			})
		})
	})
}
