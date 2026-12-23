package ui

import (
	"strings"

	"github.com/LLLin000/AsterUI/components"
	"github.com/LLLin000/AsterUI/craft"
	"github.com/LLLin000/AsterUI/icons/lucide"
	"github.com/LLLin000/AsterUI/motion"
	"github.com/LLLin000/AsterUI/tokens"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/LLLin000/AsterNous/pkg/auth"
)

// OverlaySheetOptions configures the shared Tern-OMP elevated overlay sheet:
// single elevated surface (DialogRadius, concentric ControlRadius rows),
// 52px search-in-header ("the head IS the search"), and 48px sticky footer
// with one right-aligned primary CTA and zero keycap clutter.
type OverlaySheetOptions struct {
	Title             string
	SearchPlaceholder string
	Query             *ui.Signal[string]
	Mobile            *ui.Signal[bool]
	MaxWidth          float32
	MaxHeight         float32
	OnClose           func()
	BackLabel         string
	OnBack            func()
	PrimaryLabel      string
	PrimaryDisabled   func() bool
	OnPrimary         func()
	FooterLeft        func()
	Body              func(isMobile bool)
}

func overlayHeaderHeight(tok tokens.Tokens) float32 {
	// 52px exact Tern header rhythm expressed from tokens grid.
	return float32(tok.Spacing48 + tok.Spacing4)
}

func overlayFooterHeight(tok tokens.Tokens) float32 {
	return float32(tok.Spacing48)
}

func overlayRowMinHeight(tok tokens.Tokens, isMobile bool) float32 {
	if isMobile {
		return float32(tok.Spacing48 - tok.Spacing4) // 44dp mobile touch row
	}
	return float32(tok.Spacing32 + tok.Spacing4) // 36px desktop scannable row
}

// renderOverlaySheet mounts a centered modal on desktop and a bottom-docked
// sheet on narrow/mobile viewports (< 680dp or MobilePreview == true).
func renderOverlaySheet(tok tokens.Tokens, opts OverlaySheetOptions) ui.Element {
	isMobile := func() bool {
		return opts.Mobile != nil && opts.Mobile.Get()
	}
	maxW := opts.MaxWidth
	if maxW <= 0 {
		maxW = float32(tok.Spacing48 * 12) // 576px default
	}
	maxH := opts.MaxHeight
	if maxH <= 0 {
		maxH = float32(tok.Spacing48 * 11) // 528px default
	}

	backdrop := ui.Box().Style(
		s.Position(s.Absolute),
		s.Top(0), s.Right(0), s.Bottom(0), s.Left(0),
		s.ZIndex(120),
		s.Background(tok.Scrim),
		s.Padding(float32(tok.Spacing16)),
		s.Dynamic(func() s.Attr {
			if isMobile() {
				return s.Of(
					s.Align(s.Center),
					s.Justify(s.End),
					s.Padding(float32(tok.Spacing8)),
				)
			}
			return s.Of(
				s.Align(s.Center),
				s.Justify(s.Center),
			)
		}),
	)

	backdrop.Children(func() {
		if opts.OnClose != nil {
			ui.ButtonBase().
				Label("关闭弹窗").
				Style(
					s.Position(s.Absolute),
					s.Top(0), s.Right(0), s.Bottom(0), s.Left(0),
					s.ZIndex(0),
					s.Background(s.Transparent),
					s.BorderWidth(0),
					s.Radius(0),
				).
				OnClick(opts.OnClose)
		}

		sheet := ui.Column().Style(
			craft.ElevationStyle(tok, craft.LevelModal),
			motion.DialogSurfaceTransition(),
			s.ZIndex(1),
			s.Width(s.Fill),
			s.Dynamic(func() s.Attr {
				if isMobile() {
					return s.Of(
						s.MaxWidth(s.Fill),
						s.MaxHeight(maxH),
					)
				}
				return s.Of(
					s.MaxWidth(maxW),
					s.MaxHeight(maxH),
				)
			}),
			s.Radius(float32(tok.DialogRadius)),
			s.Background(tok.Surface),
			s.BorderWidth(1),
			s.BorderColor(tok.Line2),
			s.Overflow(s.Clip),
		)
		if opts.OnClose != nil {
			sheet.OnShortcut(0, ui.KeyEscape, opts.OnClose)
		}

		sheet.Children(func() {
			// Mobile grabber indicator (pill strictly on grabber, never text buttons).
			ui.Show(isMobile, func() {
				ui.Row().Style(
					s.Width(s.Fill),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Padding(float32(tok.Spacing8), 0, 0, 0),
				).Children(func() {
					ui.Box().Style(
						s.Width(float32(tok.Spacing32+tok.Spacing4)),
						s.Height(float32(tok.Spacing4)),
						s.Radius(float32(tok.PillRadius)),
						s.Background(tok.Line3),
					)
				})
			})

			// 52px Search-in-Header: Title | 1px vertical hairline | borderless search input
			ui.Row().Style(
				s.Width(s.Fill),
				s.MinHeight(overlayHeaderHeight(tok)),
				s.Align(s.Center),
				s.Gap(float32(tok.Spacing12)),
				s.Padding(0, float32(tok.Spacing12), 0, float32(tok.Spacing16)),
				s.NoShrink(true),
			).Children(func() {
				ui.Text(opts.Title).Style(
					s.FontSize(float32(tok.TextBody)),
					s.FontWeight(s.Semibold),
					s.TextColor(tok.Text),
					s.SingleLine(true),
					s.NoShrink(true),
				)

				if opts.Query != nil {
					ui.Box().Style(
						s.Width(1),
						s.Height(float32(tok.Spacing20)),
						s.Background(tok.Line2),
						s.NoShrink(true),
					)
					components.IconBoxSized(lucide.Search(), tok.IconSm, tok.TextPlaceholder)
					ph := opts.SearchPlaceholder
					if ph == "" {
						ph = "搜索…"
					}
					inp := ui.TextInput(opts.Query).
						Placeholder(ph)
					inp.Label(ph)
					inp.Style(
						s.Grow(1),
						s.MinWidth(0),
						s.Background(s.Transparent),
						s.BorderWidth(0),
						s.Padding(float32(tok.Spacing4), 0),
						s.FontSize(float32(tok.TextBody)),
						s.TextColor(tok.Text),
						s.PlaceholderColor(tok.TextPlaceholder),
					)
				} else {
					ui.Box().Style(s.Grow(1))
				}

				if opts.OnClose != nil {
					components.IconButton(lucide.X(), "关闭", components.ButtonGhost).
						OnClick(opts.OnClose)
				}
			})

			components.HairlineDivider()

			// Scrollable body with concentric inset matching ControlRadius.
			ui.ScrollView().Style(
				s.Width(s.Fill),
				s.Grow(1),
				s.MinHeight(0),
			).Children(func() {
				ui.DynamicOn(isMobile, func(mob bool) {
					ui.Column().Style(
						s.Width(s.Fill),
						s.Padding(float32(tok.Spacing8)),
						s.Gap(float32(tok.Spacing4)),
					).Children(func() {
						if opts.Body != nil {
							opts.Body(mob)
						}
					})
				})
			})

			components.HairlineDivider()

			// 48px Sticky Footer: secondary/back left, single Primary CTA right (no keycaps).
			ui.Row().Style(
				s.Width(s.Fill),
				s.MinHeight(overlayFooterHeight(tok)),
				s.Align(s.Center),
				s.Justify(s.SpaceBetween),
				s.Gap(float32(tok.Spacing8)),
				s.Padding(0, float32(tok.Spacing12)),
				s.NoShrink(true),
			).Children(func() {
				ui.Row().Style(
					s.Align(s.Center),
					s.Gap(float32(tok.Spacing8)),
				).Children(func() {
					if opts.OnBack != nil {
						lbl := opts.BackLabel
						if lbl == "" {
							lbl = "返回"
						}
						components.ButtonWith(lbl, components.ButtonOptions{
							Variant: components.ButtonGhost,
						}).Style(
							s.Radius(float32(tok.ControlRadius)),
						).OnClick(opts.OnBack)
					}
					if opts.FooterLeft != nil {
						opts.FooterLeft()
					}
				})

				ui.Row().Style(
					s.Align(s.Center),
					s.Gap(float32(tok.Spacing8)),
				).Children(func() {
					if opts.OnClose != nil && opts.PrimaryLabel != "" {
						components.ButtonWith("关闭", components.ButtonOptions{
							Variant: components.ButtonGhost,
						}).Style(
							s.Radius(float32(tok.ControlRadius)),
						).OnClick(opts.OnClose)
					}
					if opts.PrimaryLabel != "" && opts.OnPrimary != nil {
						btn := components.ButtonWith(opts.PrimaryLabel, components.ButtonOptions{
							Variant: components.ButtonPrimary,
						}).Style(
							motion.TactilePress(),
							s.Radius(float32(tok.ControlRadius)),
						).OnClick(opts.OnPrimary)
						if opts.PrimaryDisabled != nil {
							btn.Disabled(opts.PrimaryDisabled)
						}
					} else if opts.OnClose != nil {
						components.ButtonWith("关闭", components.ButtonOptions{
							Variant: components.ButtonSecondary,
						}).Style(
							s.Radius(float32(tok.ControlRadius)),
						).OnClick(opts.OnClose)
					}
				})
			})
		})
	})

	return backdrop
}

// SheetRowOptions configures a compact, concentric, side-stripe-free overlay row.
type SheetRowOptions struct {
	Key      string
	Icon     *ui.SVG
	Title    string
	Subtitle string
	Badge    string
	BadgeTone string // "neutral" | "success" | "warning" | "muted"
	Meta     string
	Selected bool
	Muted    bool
	Mobile   bool
	Trailing func()
	OnClick  func()
}

func renderSheetRow(tok tokens.Tokens, opts SheetRowOptions) ui.Element {
	rowBg := s.Transparent
	if opts.Selected {
		rowBg = tok.ElementSelected
	}
	titleColor := tok.Text
	if opts.Muted {
		titleColor = tok.TextMuted
	}
	iconColor := tok.TextMuted
	if opts.Selected {
		iconColor = tok.Text
	} else if opts.Muted {
		iconColor = tok.TextPlaceholder
	}

	btn := ui.ButtonBase().
		Label(opts.Title).
		Style(
			motion.TactilePress(),
			ui.Animate(&ui.Transition{Animation: motion.Effective(motion.Micro), Colors: true}),
			s.Width(s.Fill),
			s.MinHeight(overlayRowMinHeight(tok, opts.Mobile)),
			s.Direction(s.Horizontal),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(float32(tok.Spacing8)),
			s.Padding(float32(tok.Spacing4), float32(tok.Spacing12)),
			s.Radius(float32(tok.ControlRadius)),
			s.Background(rowBg),
			s.BorderWidth(0),
			s.Hover(s.Background(tok.ElementHover)),
			s.FocusVisible(s.BorderWidth(1), s.BorderColor(tok.Line4)),
			s.Cursor(s.CursorPointer),
		)
	if opts.Key != "" {
		btn.Key(opts.Key)
	}
	btn.Children(func() {
		ui.Row().Style(
			s.Align(s.Center),
			s.Gap(float32(tok.Spacing8)),
			s.Grow(1),
			s.MinWidth(0),
		).Children(func() {
			if opts.Icon != nil {
				components.IconBoxSized(opts.Icon, tok.IconMd, iconColor)
			}
			ui.Text(opts.Title).Style(
				s.FontSize(float32(tok.TextData)),
				s.FontWeight(func() s.Weight {
					if opts.Selected {
						return s.Semibold
					}
					return s.Medium
				}()),
				s.TextColor(titleColor),
				s.SingleLine(true),
				s.Ellipsis("…"),
				s.NoShrink(false),
			)
			if strings.TrimSpace(opts.Subtitle) != "" && !opts.Mobile {
				ui.Text(opts.Subtitle).Style(
					s.FontSize(float32(tok.TextMeta)),
					s.TextColor(tok.TextPlaceholder),
					s.SingleLine(true),
					s.Ellipsis("…"),
					s.Shrink(100),
					s.MinWidth(0),
				)
			}
		})

		ui.Row().Style(
			s.Align(s.Center),
			s.Gap(float32(tok.Spacing8)),
			s.NoShrink(true),
		).Children(func() {
			if strings.TrimSpace(opts.Meta) != "" {
				ui.Text(opts.Meta).Style(
					s.FontSize(float32(tok.TextMeta)),
					s.FontFeatures("tnum"),
					s.TextColor(tok.TextMuted),
					s.SingleLine(true),
				)
			}
			if strings.TrimSpace(opts.Badge) != "" {
				renderRinglessBadge(tok, opts.Badge, opts.BadgeTone)
			}
			if opts.Trailing != nil {
				opts.Trailing()
			}
		})
	})
	if opts.OnClick != nil {
		btn.OnClick(opts.OnClick)
	}
	return btn
}

// renderRinglessBadge draws a calm ControlRadius tag without borders or 999px capsule pills.
func renderRinglessBadge(tok tokens.Tokens, label, tone string) {
	bg := tok.Fill2
	fg := tok.TextMuted
	switch tone {
	case "success":
		bg = tok.SuccessBg
		fg = tok.SuccessText
	case "warning":
		bg = tok.WarningBg
		fg = tok.WarningText
	case "danger":
		bg = tok.DangerBg
		fg = tok.DangerText
	case "info":
		bg = tok.InfoBg
		fg = tok.InfoText
	case "muted":
		bg = tok.Fill1
		fg = tok.TextPlaceholder
	}
	ui.Box().Style(
		s.Padding(0, float32(tok.Spacing8)),
		s.MinHeight(float32(tok.Spacing20)),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Radius(float32(tok.ControlRadius)),
		s.Background(bg),
		s.BorderWidth(0),
		s.NoShrink(true),
	).Children(func() {
		ui.Text(label).Style(
			s.FontSize(float32(tok.TextMeta)),
			s.FontWeight(s.Medium),
			s.FontFeatures("tnum"),
			s.TextColor(fg),
			s.SingleLine(true),
		)
	})
}

func originBadgeLabelAndTone(origin auth.Origin) (string, string) {
	switch origin {
	case auth.OriginOAuth:
		return "login", "success"
	case auth.OriginAPIKey, auth.OriginRuntime:
		return "key", "success"
	case auth.OriginEnv:
		return "env", "info"
	case auth.OriginLocal:
		return "local", "neutral"
	default:
		return "", "muted"
	}
}

func renderOverlayGroupHeader(tok tokens.Tokens, title string, count int) {
	ui.Row().Style(
		s.Width(s.Fill),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.Padding(float32(tok.Spacing8), float32(tok.Spacing12), float32(tok.Spacing4), float32(tok.Spacing12)),
	).Children(func() {
		ui.Text(title).Style(
			s.FontSize(float32(tok.TextMeta)),
			s.FontWeight(s.Medium),
			s.TextColor(tok.TextMuted),
			s.SingleLine(true),
		)
		if count > 0 {
			ui.Text(itoa(count)).Style(
				s.FontSize(float32(tok.TextMeta)),
				s.FontFeatures("tnum"),
				s.TextColor(tok.TextPlaceholder),
				s.SingleLine(true),
			)
		}
	})
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// RenderRootOverlays mounts the single standalone Tern-OMP overlay dispatcher
// across the full root viewport (native window overlay layer with click-outside
// scrim and centered 576px card on desktop / full-width bottom sheet on mobile)
// so /login, /logout, /model, /sessions, /skills, /mcp, and /usage never
// squeeze inside a narrow drawer or stack over Settings.
func RenderRootOverlays(store *ChatStore, cb ChatCallbacks) ui.Element {
	tok := components.Tokens()
	if store == nil || store.Overlay == nil {
		return ui.Element{}
	}
	return ui.Box().IgnoreInput(true).Style(
		s.Position(s.Absolute),
		s.Top(0), s.Right(0), s.Bottom(0), s.Left(0),
	).Children(func() {
		ui.Show(func() bool {
			activeHost := ""
			if store.OverlayHost != nil {
				activeHost = store.OverlayHost.Get()
			}
			return store.Overlay.Get() != OverlayNone && activeHost == ""
		}, func() {
			ui.Overlay(func() {
				renderOverlayDispatcherFor("", tok, store, cb)
			})
		})
	})
}

// renderOverlayDispatcher mounts whichever Tern-OMP overlay sheet is active for the given host.
func renderOverlayDispatcher(tok tokens.Tokens, store *ChatStore, cb ChatCallbacks) {
	renderOverlayDispatcherFor("", tok, store, cb)
}

func renderOverlayDispatcherFor(host string, tok tokens.Tokens, store *ChatStore, cb ChatCallbacks) {
	if store == nil || store.Overlay == nil {
		return
	}
	ui.Dynamic(func() {
		kind := store.Overlay.Get()
		if kind == OverlayNone {
			return
		}
		activeHost := ""
		if store.OverlayHost != nil {
			activeHost = store.OverlayHost.Get()
		}
		if activeHost != host {
			return
		}
		switch kind {
		case OverlayLogin:
			renderLoginOverlay(tok, store, cb)
		case OverlayLogout:
			renderLogoutOverlay(tok, store)
		case OverlayModel:
			renderModelOverlay(tok, store, cb.OnSelectModel)
		case OverlaySessions:
			renderSessionPickerOverlay(tok, store, cb)
		case OverlaySkills:
			renderSkillsOverlay(tok, store)
		case OverlayMCP:
			renderMCPOverlay(tok, store)
		case OverlayUsage:
			renderUsageOverlay(tok, store)
		}
	})
}

func fuzzyMatch(haystack, query string) bool {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return true
	}
	h := strings.ToLower(haystack)
	if strings.Contains(h, q) {
		return true
	}
	// Subsequence fallback for fast keyboard filtering.
	qr := []rune(q)
	idx := 0
	for _, r := range h {
		if r == qr[idx] {
			idx++
			if idx == len(qr) {
				return true
			}
		}
	}
	return false
}
