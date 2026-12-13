package ui

import (
	"fmt"

	"github.com/LLLin000/AsterCore/asterviz"
	"github.com/LLLin000/AsterUI/components"
	"github.com/LLLin000/AsterUI/icons/lucide"
	"github.com/LLLin000/AsterUI/tokens"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// SceneCardState holds persistent reactive signals for an embedded AsterViz
// InteractiveScene card so signal identity survives MyGo re-renders.
type SceneCardState struct {
	Scene    *asterviz.InteractiveScene
	Rev      *ui.Signal[int]
	Inserted *ui.Signal[bool]
	// OnPatch, if non-nil, fires after a local stepper patch succeeds so the
	// host can persist/broadcast the new value (session PatchScene).
	OnPatch func(sceneID, inputID string, value float64)
}

// NewSceneCardState wraps an evaluated AsterCore/asterviz.InteractiveScene.
func NewSceneCardState(sc *asterviz.InteractiveScene) *SceneCardState {
	return &SceneCardState{
		Scene:    sc,
		Rev:      ui.NewSignal(0),
		Inserted: ui.NewSignal(false),
	}
}

// RenderInteractiveSceneCard renders a monochrome interactive scientific artifact
// inside TurnModel.EmbedView. Parameter steppers mutate sc.PatchInput locally
// with zero LLM calls and deterministically recompute derived values, vessel
// nodes, and dimensional constraints.
func RenderInteractiveSceneCard(tok tokens.Tokens, st *SceneCardState, onInsert func(asterml string)) ui.Element {
	if st == nil || st.Scene == nil {
		return ui.Box()
	}
	sc := st.Scene

	return ui.Column().Style(
		s.Width(s.Fill),
		s.Padding(float32(tok.Spacing12)),
		s.Gap(float32(tok.Spacing12)),
		s.Radius(float32(tok.PanelRadius)),
		s.Background(tok.Surface),
		s.BorderWidth(1),
		s.BorderColor(tok.BorderSubtle),
	).Children(func() {
		renderBody := func() {
			// Header: Title + Engine Badge + Insert into AsterML CTA
			ui.Row().Style(
				s.Width(s.Fill),
				s.Align(s.Center),
				s.Justify(s.SpaceBetween),
				s.Gap(float32(tok.Spacing8)),
			).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(float32(tok.Spacing8))).Children(func() {
					components.IconBoxSized(lucide.FlaskConical(), tok.IconSm, tok.Text)
					title := sc.Spec.Title
					if title == "" {
						title = sc.SceneID
					}
					ui.Text(title).Style(
						s.FontSize(float32(tok.TextData)),
						s.FontWeight(s.Semibold),
						s.TextColor(tok.Text),
						s.SingleLine(true),
					)
					components.Badge("Live SciMath", components.BadgeNeutral)
				})

				if onInsert != nil {
					lbl := "Insert into AsterML"
					variant := components.ButtonOutline
					if st.Inserted.Get() {
						lbl = "Inserted"
						variant = components.ButtonPrimary
					}
					components.ButtonWith(lbl, components.ButtonOptions{
						Variant: variant,
					}).OnClick(func() {
						if aml, err := sc.CompileToAsterML(); err == nil {
							st.Inserted.Set(true)
							onInsert(aml)
						}
					})
				}
			})

			// Interactive Parameter Steppers (Inputs)
			if len(sc.Spec.Inputs) > 0 {
				ui.Row().Style(
					s.Width(s.Fill),
					s.Wrap(true),
					s.Gap(float32(tok.Spacing8)),
				).Children(func() {
					for _, decl := range sc.Spec.Inputs {
						in := sc.Inputs[decl.ID]
						step := in.Step
						if step <= 0 {
							step = 1
						}
						ui.Column().Style(
							s.Padding(float32(tok.Spacing8)),
							s.Gap(float32(tok.Spacing4)),
							s.Radius(float32(tok.ControlRadius)),
							s.Background(tok.Elevated),
							s.BorderWidth(1),
							s.BorderColor(tok.BorderSubtle),
						).Children(func() {
							ui.Text(in.Label).Style(
								s.FontSize(float32(tok.TextMeta)),
								s.TextColor(tok.TextMuted),
								s.SingleLine(true),
							)
							ui.Row().Style(
								s.Align(s.Center),
								s.Gap(float32(tok.Spacing8)),
							).Children(func() {
								decBtn := ui.ButtonBase().
									Label("Decrease "+in.Label).
									Style(
										s.Width(24),
										s.Height(24),
										s.Radius(float32(tok.ControlRadius)),
										s.Background(tok.Surface),
										s.BorderWidth(1),
										s.BorderColor(tok.BorderSubtle),
										s.Align(s.Center),
										s.Justify(s.Center),
										s.Cursor(s.CursorPointer),
									).
									Children(func() {
										components.IconBoxSized(lucide.Minus(), tok.IconSm, tok.Text)
									})
								decBtn.OnClick(func() {
									next := in.Value - step
									if err := sc.PatchInput(in.ID, next); err == nil {
										st.Rev.Set(st.Rev.Peek() + 1)
										if st.OnPatch != nil {
											st.OnPatch(sc.SceneID, in.ID, next)
										}
									}
								})

								valTxt := fmt.Sprintf("%g", in.Value)
								if in.Unit != "" {
									valTxt += " " + in.Unit
								}
								ui.Text(valTxt).Style(
									s.FontSize(float32(tok.TextData)),
									s.FontWeight(s.Semibold),
									s.TextColor(tok.Text),
									s.SingleLine(true),
								)

								incBtn := ui.ButtonBase().
									Label("Increase "+in.Label).
									Style(
										s.Width(24),
										s.Height(24),
										s.Radius(float32(tok.ControlRadius)),
										s.Background(tok.Surface),
										s.BorderWidth(1),
										s.BorderColor(tok.BorderSubtle),
										s.Align(s.Center),
										s.Justify(s.Center),
										s.Cursor(s.CursorPointer),
									).
									Children(func() {
										components.IconBoxSized(lucide.Plus(), tok.IconSm, tok.Text)
									})
								incBtn.OnClick(func() {
									next := in.Value + step
									if err := sc.PatchInput(in.ID, next); err == nil {
										st.Rev.Set(st.Rev.Peek() + 1)
										if st.OnPatch != nil {
											st.OnPatch(sc.SceneID, in.ID, next)
										}
									}
								})
							})
						})
					}
				})
			}

			// Derived Metric Tiles
			if len(sc.Derived) > 0 {
				ui.Row().Style(
					s.Width(s.Fill),
					s.Wrap(true),
					s.Gap(float32(tok.Spacing8)),
				).Children(func() {
					for _, d := range sc.Derived {
						dr := d
						exprTxt := ""
						for _, dd := range sc.Spec.Derived {
							if dd.ID == dr.ID {
								exprTxt = dd.Expr
								break
							}
						}
						ui.Column().Style(
							s.Grow(1),
							s.MinWidth(116),
							s.Padding(float32(tok.Spacing8)),
							s.Gap(2),
							s.Radius(float32(tok.ControlRadius)),
							s.Background(tok.Canvas),
							s.BorderWidth(1),
							s.BorderColor(tok.BorderSubtle),
						).Children(func() {
							ui.Text(dr.Label).Style(
								s.FontSize(float32(tok.TextMeta)),
								s.TextColor(tok.TextMuted),
								s.SingleLine(true),
							)
							ui.Text(dr.Formatted).Style(
								s.FontSize(float32(tok.TextSection)),
								s.FontWeight(s.Bold),
								s.TextColor(tok.Text),
								s.SingleLine(true),
							)
							if exprTxt != "" {
								ui.Text(exprTxt).Style(
									s.FontSize(float32(tok.TextMeta)),
									s.TextColor(tok.TextPlaceholder),
									s.SingleLine(true),
								)
							}
						})
					}
				})
			}

			// Bound Visual Vessel / Node Strip
			if len(sc.Nodes) > 0 {
				ui.Row().Style(
					s.Width(s.Fill),
					s.Wrap(true),
					s.Gap(float32(tok.Spacing8)),
				).Children(func() {
					for _, nd := range sc.Nodes {
						node := nd
						frac := node.FillFrac
						if frac <= 0 {
							frac = 0.55
						}
						if frac > 1 {
							frac = 1
						}
						ui.Row().Style(
							s.Align(s.Center),
							s.Gap(float32(tok.Spacing8)),
							s.Padding(float32(tok.Spacing4), float32(tok.Spacing8)),
							s.Radius(float32(tok.ControlRadius)),
							s.Background(tok.Elevated),
						).Children(func() {
							// Mini monochrome vessel fill bar
							ui.Box().Style(
								s.Width(8),
								s.Height(22),
								s.Radius(float32(tok.ControlRadius)),
								s.Background(tok.Surface),
								s.BorderWidth(1),
								s.BorderColor(tok.BorderSubtle),
								s.Justify(s.End),
							).Children(func() {
								ui.Box().Style(
									s.Width(s.Fill),
									s.Height(float32(20*frac)),
									s.Background(tok.Accent),
								)
							})
							ui.Column().Style(s.Gap(1)).Children(func() {
								ui.Text(node.Label).Style(
									s.FontSize(float32(tok.TextMeta)),
									s.TextColor(tok.TextMuted),
									s.SingleLine(true),
								)
								if node.ValueLabel != "" {
									ui.Text(node.ValueLabel).Style(
										s.FontSize(float32(tok.TextData)),
										s.FontWeight(s.Semibold),
										s.TextColor(tok.Text),
										s.SingleLine(true),
									)
								}
							})
						})
					}
				})
			}

			// Constraint Strip
			if len(sc.Constraints) > 0 {
				ui.Row().Style(
					s.Width(s.Fill),
					s.Wrap(true),
					s.Gap(float32(tok.Spacing8)),
				).Children(func() {
					for _, c := range sc.Constraints {
						cr := c
						variant := components.BadgeSuccess
						prefix := "✓ "
						if !cr.Passed {
							variant = components.BadgeWarning
							prefix = "⚠ "
						}
						components.Badge(prefix+cr.Label, variant)
					}
				})
			}
		}
		ui.Show(func() bool { return st.Rev.Get()%2 == 0 }, renderBody, renderBody)
	})
}
