package ui

import (
	"fmt"
	"strings"

	"github.com/LLLin000/AsterUI/components"
	"github.com/LLLin000/AsterUI/icons/lucide"
	"github.com/LLLin000/AsterUI/motion"
	"github.com/LLLin000/AsterUI/tokens"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/LLLin000/AsterNous/pkg/model"
)

func renderModelOverlay(tok tokens.Tokens, store *ChatStore, onSelect func(string)) {
	providerFilter := ui.NewSignal("")
	roleFilter := ui.NewSignal("")

	renderOverlaySheet(tok, OverlaySheetOptions{
		Title:             "选择模型",
		SearchPlaceholder: "搜索模型或服务商…",
		Query:             store.OverlayQuery,
		Mobile:            store.MobilePreview,
		OnClose:           store.CloseOverlay,
		FooterLeft: func() {
			components.ButtonWith("管理登录 /login", components.ButtonOptions{
				Variant: components.ButtonGhost,
			}).Style(s.Radius(float32(tok.ControlRadius))).OnClick(func() {
				store.OpenOverlay(OverlayLogin)
			})
		},
		Body: func(isMobile bool) {
			ui.Dynamic(func() {
				_ = store.AuthVersion.Get()
				entries := UnifiedModelEntries(store.ProbedModels.Get()...)
				activeModel := store.SelectedModel.Get()
				q := store.OverlayQuery.Get()
				pf := providerFilter.Get()
				rf := roleFilter.Get()
				estToks := store.EstimateSessionTokens()

				// 4 scientific role chips (@default / @fast / @deep / @research).
				ui.Row().Style(
					s.Width(s.Fill),
					s.Wrap(true),
					s.Align(s.Center),
					s.Gap(float32(tok.Spacing4)),
					s.Padding(float32(tok.Spacing4), float32(tok.Spacing8)),
				).Children(func() {
					roles := []struct {
						role  model.ModelRole
						label string
					}{
						{model.RoleDefault, "@default"},
						{model.RoleFast, "@fast"},
						{model.RoleDeep, "@deep"},
						{model.RoleResearch, "@research"},
					}
					for _, rr := range roles {
						item := rr
						active := rf == string(item.role)
						ui.ButtonBase().
							Label("用途 " + item.label).
							Style(
								motion.TactilePress(),
								s.MinHeight(float32(tok.Spacing24)),
								s.Padding(0, float32(tok.Spacing8)),
								s.Radius(float32(tok.ControlRadius)),
								s.BorderWidth(0),
								s.Background(func() s.Color {
									if active {
										return tok.InfoBg
									}
									return tok.Fill2
								}()),
								s.Cursor(s.CursorPointer),
							).
							Children(func() {
								ui.Text(item.label).Style(
									s.FontSize(float32(tok.TextMeta)),
									s.FontWeight(s.Medium),
									s.TextColor(func() s.Color {
										if active {
											return tok.InfoText
										}
										return tok.TextMuted
									}()),
									s.SingleLine(true),
								)
							}).
							OnClick(func() {
								if active {
									roleFilter.Set("")
								} else {
									roleFilter.Set(string(item.role))
								}
							})
					}
				})

				// Provider filter pills.
				var provs []string
				seenProv := map[string]bool{}
				for _, e := range entries {
					p := e.Provider
					if p == "" {
						p = e.ProviderID
					}
					if p != "" && !seenProv[p] {
						seenProv[p] = true
						provs = append(provs, p)
					}
				}
				if len(provs) > 1 {
					ui.Row().Style(
						s.Width(s.Fill),
						s.Wrap(true),
						s.Align(s.Center),
						s.Gap(float32(tok.Spacing4)),
						s.Padding(0, float32(tok.Spacing8), float32(tok.Spacing4), float32(tok.Spacing8)),
					).Children(func() {
						renderFilterChip(tok, "全部", pf == "", func() { providerFilter.Set("") })
						for _, p := range provs {
							prov := p
							renderFilterChip(tok, prov, pf == prov, func() { providerFilter.Set(prov) })
						}
					})
				}

				components.HairlineDivider()

				// Recent models block (only when no search query & no active filter).
				if q == "" && pf == "" && rf == "" {
					recents := store.RecentModels.Get()
					var recentEntries []model.CatalogEntry
					for _, rid := range recents {
						for _, e := range entries {
							if e.ID == rid {
								recentEntries = append(recentEntries, e)
								break
							}
						}
					}
					if len(recentEntries) > 0 {
						renderOverlayGroupHeader(tok, "最近使用", len(recentEntries))
						for _, e := range recentEntries {
							renderModelRow(tok, store, e, activeModel, estToks, isMobile, onSelect, "recent:")
						}
						components.HairlineDivider()
					}
				}

				// Filtered full catalog (locked/unconfigured remain discoverable in muted state).
				var filtered []model.CatalogEntry
				for _, e := range entries {
					if pf != "" && e.Provider != pf && e.ProviderID != pf {
						continue
					}
					if rf != "" && !entryHasRole(e, model.ModelRole(rf)) {
						continue
					}
					if !fuzzyMatch(e.ID+" "+e.Label+" "+e.Provider+" "+e.ProviderID, q) {
						continue
					}
					filtered = append(filtered, e)
				}

				// Over-context warning banner when active session exceeds selected/matching model windows.
				if estToks > 0 {
					for _, e := range filtered {
						if e.ID == activeModel && e.ContextWindow > 0 && estToks > e.ContextWindow {
							renderOverContextBanner(tok, estToks, e.ContextWindow)
							break
						}
					}
				}

				if len(filtered) == 0 {
					ui.Text("无匹配模型").Style(
						s.FontSize(float32(tok.TextMeta)),
						s.TextColor(tok.TextPlaceholder),
						s.Padding(float32(tok.Spacing12)),
					)
					return
				}

				renderOverlayGroupHeader(tok, "全部模型", len(filtered))
				for _, e := range filtered {
					renderModelRow(tok, store, e, activeModel, estToks, isMobile, onSelect, "all:")
				}
			})
		},
	})
}

func renderModelRow(
	tok tokens.Tokens,
	store *ChatStore,
	entry model.CatalogEntry,
	activeModel string,
	estToks int,
	isMobile bool,
	onSelect func(string),
	keyPrefix string,
) {
	authed := entry.IsLocal || store.IsProviderAuthenticated(entry.ProviderID)
	selected := entry.ID == activeModel
	overCtx := estToks > 0 && entry.ContextWindow > 0 && estToks > entry.ContextWindow

	ctxTag := formatContextWindow(entry.ContextWindow)
	caps := []string{ctxTag}
	if entry.SupportsVision {
		caps = append(caps, "视觉")
	}
	if entry.SupportsThinking {
		caps = append(caps, "推理")
	}
	meta := strings.Join(caps, " · ")

	badge := ""
	tone := "neutral"
	switch {
	case overCtx:
		badge = "需压缩"
		tone = "warning"
	case !authed:
		badge = "未登录"
		tone = "muted"
	case entry.IsLocal:
		badge = "local"
		tone = "neutral"
	default:
		orig := store.ProviderOriginOf(entry.ProviderID)
		badge, tone = originBadgeLabelAndTone(orig)
	}

	icon := lucide.Cpu()
	if !authed {
		icon = lucide.Lock()
	} else if selected {
		icon = lucide.Check()
	} else if entry.IsLocal {
		icon = lucide.Laptop()
	}

	renderSheetRow(tok, SheetRowOptions{
		Key:       keyPrefix + entry.ID,
		Icon:      icon,
		Title:     entry.Label,
		Subtitle:  entry.Provider,
		Meta:      meta,
		Badge:     badge,
		BadgeTone: tone,
		Selected:  selected,
		Muted:     !authed,
		Mobile:    isMobile,
		OnClick: func() {
			if !authed {
				store.OpenOverlay(OverlayLogin, entry.ProviderID)
				return
			}
			store.SelectModel(entry.ID)
			if onSelect != nil {
				onSelect(entry.ID)
			}
			store.CloseOverlay()
		},
	})
}

func renderOverContextBanner(tok tokens.Tokens, estToks, window int) {
	ui.Row().Style(
		s.Width(s.Fill),
		s.Align(s.Center),
		s.Gap(float32(tok.Spacing8)),
		s.Padding(float32(tok.Spacing8), float32(tok.Spacing12)),
		s.Radius(float32(tok.ControlRadius)),
		s.Background(tok.WarningBg),
	).Children(func() {
		components.IconBoxSized(lucide.Info(), tok.IconSm, tok.WarningText)
		ui.Text(fmt.Sprintf("当前会话约 %s，超过该模型窗口 %s，切换后建议执行 /compact。", formatTokenCount(estToks), formatTokenCount(window))).Style(
			s.FontSize(float32(tok.TextMeta)),
			s.TextColor(tok.WarningText),
		)
	})
}

func renderFilterChip(tok tokens.Tokens, label string, active bool, onClick func()) {
	bg := s.Transparent
	fg := tok.TextMuted
	if active {
		bg = tok.ElementSelected
		fg = tok.Text
	}
	ui.ButtonBase().
		Label(label).
		Style(
			s.MinHeight(float32(tok.Spacing24)),
			s.Padding(0, float32(tok.Spacing8)),
			s.Radius(float32(tok.ControlRadius)),
			s.Background(bg),
			s.BorderWidth(0),
			s.Hover(s.Background(tok.ElementHover)),
			s.Cursor(s.CursorPointer),
		).
		Children(func() {
			ui.Text(label).Style(
				s.FontSize(float32(tok.TextMeta)),
				s.FontWeight(func() s.Weight {
					if active {
						return s.Semibold
					}
					return s.Medium
				}()),
				s.TextColor(fg),
				s.SingleLine(true),
			)
		}).
		OnClick(onClick)
}

func formatContextWindow(cw int) string {
	switch {
	case cw >= 1000000:
		return fmt.Sprintf("%dM", cw/1000000)
	case cw >= 1000:
		return fmt.Sprintf("%dk", cw/1000)
	case cw > 0:
		return itoa(cw)
	default:
		return "128k"
	}
}

func entryHasRole(e model.CatalogEntry, role model.ModelRole) bool {
	for _, r := range e.Roles {
		if r == role {
			return true
		}
	}
	return false
}
