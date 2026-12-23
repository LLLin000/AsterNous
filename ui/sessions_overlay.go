package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/LLLin000/AsterUI/components"
	"github.com/LLLin000/AsterUI/icons/lucide"
	"github.com/LLLin000/AsterUI/motion"
	"github.com/LLLin000/AsterUI/tokens"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// renderCompactSessionHeader replaces the bulky multi-line wrapping session strip
// with ONE crisp session-title pill (opening the searchable Session Picker),
// a compact branch pill (when branches exist), and a subtle read-only ModeLab chip.
func renderCompactSessionHeader(tok tokens.Tokens, store *ChatStore, cb ChatCallbacks) {
	ui.Row().Style(
		s.Width(s.Fill),
		s.Padding(float32(tok.Spacing8), float32(tok.Spacing16)),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.Gap(float32(tok.Spacing8)),
		s.NoShrink(true),
	).Children(func() {
		ui.Row().Style(
			s.Align(s.Center),
			s.Gap(float32(tok.Spacing8)),
			s.Grow(1),
			s.MinWidth(0),
		).Children(func() {
			// Single crisp session title pill opening OverlaySessions.
			titleFn := func() string {
				activeID := store.ActiveSessionID.Get()
				for _, sm := range store.Sessions.Get() {
					if sm.ID == activeID && strings.TrimSpace(sm.Title) != "" {
						return sm.Title
					}
				}
				if activeID != "" && activeID != "default" {
					return activeID
				}
				return "当前会话"
			}
			ui.ButtonBase().
				Label("切换会话").
				Style(
					motion.TactilePress(),
					ui.Animate(&ui.Transition{Animation: motion.Effective(motion.Micro), Colors: true}),
					s.Direction(s.Horizontal),
					s.Align(s.Center),
					s.Gap(float32(tok.Spacing4)),
					s.MinHeight(float32(tok.Spacing24+tok.Spacing4)),
					s.Padding(0, float32(tok.Spacing8)),
					s.Radius(float32(tok.ControlRadius)),
					s.Background(s.Transparent),
					s.BorderWidth(0),
					s.Hover(s.Background(tok.ElementHover)),
					s.Cursor(s.CursorPointer),
					s.Shrink(1),
					s.MinWidth(0),
				).
				Children(func() {
					components.IconBoxSized(lucide.MessageSquare(), tok.IconSm, tok.TextMuted)
					ui.Text(titleFn).Style(
						s.FontSize(float32(tok.TextData)),
						s.FontWeight(s.Medium),
						s.TextColor(tok.Text),
						s.SingleLine(true),
						s.Ellipsis("…"),
					)
					components.IconBoxSized(lucide.ChevronDown(), tok.IconSm, tok.TextPlaceholder)
				}).
				OnClick(func() {
					if store.Hooks.OnRefreshList != nil {
						go func() {
							_, _ = store.Hooks.OnRefreshList()
						}()
					}
					store.OpenOverlay(OverlaySessions)
				})

			// Compact branch pill (visible only when ActiveBranch or Branches non-empty).
			ui.Show(func() bool {
				return store.ActiveBranch.Get() != "" || len(store.Branches.Get()) > 0
			}, func() {
				ui.Row().Style(
					s.Align(s.Center),
					s.Gap(float32(tok.Spacing4)),
					s.MinHeight(float32(tok.Spacing20)),
					s.Padding(0, float32(tok.Spacing8)),
					s.Radius(float32(tok.ControlRadius)),
					s.Background(tok.Fill2),
					s.NoShrink(true),
				).Children(func() {
					components.IconBoxSized(lucide.GitBranch(), tok.IconSm, tok.TextMuted)
					ui.Text(func() string {
						if b := store.ActiveBranch.Get(); b != "" {
							return b
						}
						return fmt.Sprintf("%d 分支", len(store.Branches.Get()))
					}).Style(
						s.FontSize(float32(tok.TextMeta)),
						s.TextColor(tok.TextMuted),
						s.SingleLine(true),
					)
				})
			})

			// ModeLab read-only shield chip (visible whenever ModeLab == true).
			ui.Show(store.ModeLab, func() {
				ui.Row().Style(
					s.Align(s.Center),
					s.Gap(float32(tok.Spacing4)),
					s.MinHeight(float32(tok.Spacing20)),
					s.Padding(0, float32(tok.Spacing8)),
					s.Radius(float32(tok.ControlRadius)),
					s.Background(tok.InfoBg),
					s.NoShrink(true),
				).Children(func() {
					components.IconBoxSized(lucide.Shield(), tok.IconSm, tok.InfoText)
					ui.Text("只读保护 · 实验进行中").Style(
						s.FontSize(float32(tok.TextMeta)),
						s.FontWeight(s.Medium),
						s.TextColor(tok.InfoText),
						s.SingleLine(true),
					)
				})
			})
		})

		ui.Row().Style(
			s.Align(s.Center),
			s.Gap(float32(tok.Spacing4)),
			s.NoShrink(true),
		).Children(func() {
			components.IconButton(lucide.Plus(), "新建会话", components.ButtonGhost).
				OnClick(func() {
					if store.Hooks.OnNewSession != nil {
						store.Hooks.OnNewSession()
						return
					}
					if cb.OnNewSession != nil {
						cb.OnNewSession()
						return
					}
					store.NewSession("", "")
				})
		})
	})
	components.HairlineDivider()
}

func renderSessionPickerOverlay(tok tokens.Tokens, store *ChatStore, cb ChatCallbacks) {
	renderOverlaySheet(tok, OverlaySheetOptions{
		Title:             "会话",
		SearchPlaceholder: "搜索会话标题…",
		Query:             store.OverlayQuery,
		Mobile:            store.MobilePreview,
		OnClose:           store.CloseOverlay,
		PrimaryLabel:      "新建会话",
		OnPrimary: func() {
			if store.Hooks.OnNewSession != nil {
				store.Hooks.OnNewSession()
			} else if cb.OnNewSession != nil {
				cb.OnNewSession()
			} else {
				store.NewSession("", "")
			}
			store.CloseOverlay()
		},
		FooterLeft: func() {
			components.ButtonWith("交接新会话 /handoff", components.ButtonOptions{
				Variant: components.ButtonGhost,
			}).Style(s.Radius(float32(tok.ControlRadius))).OnClick(func() {
				store.CloseOverlay()
				ExecuteSlashCommand(store, cb, "/handoff --local")
			})
		},
		Body: func(isMobile bool) {
			ui.Dynamic(func() {
				q := store.OverlayQuery.Get()
				sessions := store.Sessions.Get()
				activeID := store.ActiveSessionID.Get()

				var filtered []SessionMeta
				for _, sm := range sessions {
					if fuzzyMatch(sm.Title+" "+sm.ID+" "+sm.DocID, q) {
						filtered = append(filtered, sm)
					}
				}
				if len(filtered) == 0 {
					ui.Text("暂无匹配的历史会话").Style(
						s.FontSize(float32(tok.TextMeta)),
						s.TextColor(tok.TextPlaceholder),
						s.Padding(float32(tok.Spacing12)),
					)
					return
				}

				renderOverlayGroupHeader(tok, "历史会话", len(filtered))
				for _, sm := range filtered {
					sess := sm
					meta := relativeTimeZH(sess.UpdatedAt)
					if sess.MessageCount > 0 {
						meta = fmt.Sprintf("%d 条 · %s", sess.MessageCount, meta)
					}
					badge := ""
					if sess.BranchCount > 1 {
						badge = fmt.Sprintf("%d 分支", sess.BranchCount)
					}
					renderSheetRow(tok, SheetRowOptions{
						Key:       "sess-pick:" + sess.ID,
						Icon:      lucide.MessageSquare(),
						Title:     sess.Title,
						Subtitle:  sess.DocID,
						Badge:     badge,
						BadgeTone: "neutral",
						Meta:      meta,
						Selected:  sess.ID == activeID,
						Mobile:    isMobile,
						OnClick: func() {
							if store.Hooks.OnSwitchSession != nil {
								_ = store.Hooks.OnSwitchSession(sess.ID)
							} else {
								store.SwitchSession(sess.ID)
							}
							if cb.OnSwitchSession != nil {
								cb.OnSwitchSession(sess.ID)
							}
							store.CloseOverlay()
						},
					})
				}
			})
		},
	})
}

func relativeTimeZH(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "刚刚"
	case d < time.Hour:
		return fmt.Sprintf("%d 分钟前", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d 小时前", int(d.Hours()))
	default:
		return fmt.Sprintf("%d 天前", int(d.Hours()/24))
	}
}
