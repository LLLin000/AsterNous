package ui

import (
	"github.com/LLLin000/AsterUI/agent"
	"github.com/LLLin000/AsterUI/components"
	"github.com/LLLin000/AsterUI/icons/lucide"
	"github.com/LLLin000/AsterUI/motion"
	"github.com/LLLin000/AsterUI/tokens"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// FloatingOptions configures the floating 3D AsterOrb + glass assistant popover.
type FloatingOptions struct {
	Open        *ui.Signal[bool]
	DocLabel    string
	Callbacks   ChatCallbacks
	OnSave      func(SettingsState)
	StaticOrb   bool
	RightOffset float32 // Distance from right edge (defaults to 22; e.g., 58 when right rail is present)
}

// RenderFloatingAssistant renders a bottom-right floating 3D AsterOrb launcher.
// When Open is true, an elevated floating panel (436x620) appears above
// the orb with Chat / compact Settings views.
func RenderFloatingAssistant(store *ChatStore, opts FloatingOptions) ui.Element {
	tok := components.Tokens()
	open := opts.Open
	if open == nil {
		open = ui.NewSignal(false)
	}
	inSettings := ui.NewSignal(false)
	rightOffset := opts.RightOffset
	if rightOffset <= 0 {
		rightOffset = 22
	}

	orbState := func() agent.OrbState {
		if store.Streaming.Get() {
			return agent.OrbThinking
		}
		for _, t := range store.Turns.Get() {
			if t != nil && t.Approval.Get() != nil {
				return agent.OrbApproval
			}
		}
		if open.Get() {
			return agent.OrbOpen
		}
		return agent.OrbIdle
	}()

	return ui.Column().Style(
		s.Position(s.Absolute),
		s.Right(rightOffset),
		s.Bottom(44),
		s.Align(s.End),
		s.Gap(float32(tok.Spacing12)),
		s.ZIndex(90),
	).Children(func() {
		ui.Show(open, func() {
			renderFloatingPanel(tok, store, open, inSettings, opts)
		})

		agent.FloatingOrbButton(tok, agent.OrbOptions{
			Size:   60,
			State:  orbState,
			Static: opts.StaticOrb,
		}, func() {
			open.Set(!open.Peek())
		})
	})
}

func renderFloatingPanel(
	tok tokens.Tokens,
	store *ChatStore,
	open *ui.Signal[bool],
	inSettings *ui.Signal[bool],
	opts FloatingOptions,
) {
	ui.Column().Style(
		motion.DialogSurfaceTransition(),
		s.Width(436),
		s.Height(620),
		s.Background(tok.Canvas),
		tokens.TopLitBorder(tok, 1),
		s.Radius(float32(tok.DialogRadius)),
		s.Overflow(s.Clip),
		s.Shadow(
			s.BoxShadow{Y: 4, Blur: float32(tok.Spacing16), Color: tok.ShadowAmbient},
			s.BoxShadow{Y: float32(tok.Spacing16), Blur: float32(tok.Spacing32), Color: tok.ShadowColor},
		),
	).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Padding(float32(tok.Spacing8), float32(tok.Spacing12)),
			s.Background(tok.Surface),
		).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(float32(tok.Spacing8))).Children(func() {
				agent.AsterOrb(tok, agent.OrbOptions{Size: 22, State: agent.OrbOpen, Static: opts.StaticOrb})
				ui.Text("AsterNous").Style(
					s.FontSize(float32(tok.TextBody)),
					s.FontWeight(s.Semibold),
					s.TextColor(tok.Text),
				)
				if opts.DocLabel != "" {
					components.Badge(opts.DocLabel, components.BadgeNeutral)
				}
			})

			ui.Row().Style(s.Align(s.Center), s.Gap(float32(tok.Spacing4))).Children(func() {
				components.IconButton(lucide.Settings(), "助手设置", components.ButtonGhost).OnClick(func() {
					inSettings.Set(!inSettings.Peek())
				})
				components.IconButton(lucide.X(), "收起助手", components.ButtonGhost).OnClick(func() {
					open.Set(false)
				})
			})
		})

		components.HairlineDivider()

		ui.Box().Style(
			s.Width(s.Fill),
			s.Grow(1),
			s.MinHeight(0),
		).Children(func() {
			ui.Show(inSettings, func() {
				RenderSettings(store, true, opts.OnSave)
			}, func() {
				cb := opts.Callbacks
				cb.StaticOrb = opts.StaticOrb
				RenderChat(store, cb)
			})
		})
	})
}
