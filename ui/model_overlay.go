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

const (
	modelHubTabList  = "models"
	modelHubTabRoles = "roles"
)

func renderModelOverlay(tok tokens.Tokens, store *ChatStore, onSelect func(string)) {
	activeTab := ui.NewSignal(modelHubTabList)
	providerFilter := ui.NewSignal("")
	roleFilter := ui.NewSignal("")
	assigningRole := ui.NewSignal("")

	renderOverlaySheet(tok, OverlaySheetOptions{
		Title:             "模型与角色",
		SearchPlaceholder: "搜索模型、服务商，或输入 @ 快速切角色…",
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
				_ = store.Settings.Get()
				entries := UnifiedModelEntries(store.ProbedModels.Get()...)
				activeModel := store.SelectedModel.Get()
				q := strings.TrimSpace(store.OverlayQuery.Get())
				tab := activeTab.Get()
				pf := providerFilter.Get()
				rf := roleFilter.Get()
				assignRole := assigningRole.Get()
				estToks := store.EstimateSessionTokens()

				// Count authenticated providers for calm status summary.
				authedProvSet := map[string]bool{}
				for _, e := range entries {
					if e.IsLocal || store.IsProviderAuthenticated(e.ProviderID) {
						authedProvSet[e.ProviderID] = true
					}
				}

				// Top segmented tabs: 模型列表 | 角色配置 (Tern Model Hub layout).
				ui.Row().Style(
					s.Width(s.Fill),
					s.Align(s.Center),
					s.Justify(s.SpaceBetween),
					s.Gap(float32(tok.Spacing8)),
					s.Padding(float32(tok.Spacing4), float32(tok.Spacing8)),
				).Children(func() {
					ui.Row().Style(
						s.Align(s.Center),
						s.Gap(float32(tok.Spacing4)),
						s.Padding(float32(tok.Spacing4)*0.5),
						s.Radius(float32(tok.ControlRadius)),
						s.Background(tok.Fill2),
					).Children(func() {
						renderHubTabButton(tok, "model-hub-tab-models", "模型列表", tab == modelHubTabList, func() {
							activeTab.Set(modelHubTabList)
						})
						renderHubTabButton(tok, "model-hub-tab-roles", "角色配置", tab == modelHubTabRoles, func() {
							assigningRole.Set("")
							activeTab.Set(modelHubTabRoles)
						})
					})
					statusLabel := fmt.Sprintf("已就绪 %d 个来源", len(authedProvSet))
					if len(authedProvSet) == 0 {
						statusLabel = "尚未登录云端服务商"
					}
					ui.Text(statusLabel).Style(
						s.FontSize(float32(tok.TextMeta)),
						s.TextColor(tok.TextMuted),
						s.SingleLine(true),
					)
				})

				// Role assignment mode banner (when picking a model for a specific @role).
				if assignRole != "" {
					spec := lookupSemanticRoleSpec(assignRole)
					renderRoleAssignBanner(tok, spec, func() {
						assigningRole.Set("")
						activeTab.Set(modelHubTabRoles)
					})
				}

				components.HairlineDivider()

				// Quick `@` search role switcher works immediately regardless of active tab.
				if strings.HasPrefix(q, "@") && assignRole == "" {
					renderAtRoleQuickSwitch(tok, store, q, isMobile, onSelect, func(roleID string) {
						assigningRole.Set(roleID)
						activeTab.Set(modelHubTabList)
						store.OverlayQuery.Set("")
					})
					return
				}

				// Tab 2: Tern-style 6-Role Assignment Table (`角色配置`).
				if tab == modelHubTabRoles && assignRole == "" {
					renderRoleConfigTab(tok, store, q, isMobile, func(roleID string) {
						assigningRole.Set(roleID)
						providerFilter.Set("")
						roleFilter.Set("")
						activeTab.Set(modelHubTabList)
					}, func(roleID, modelID string) {
						store.SelectModel(modelID)
						if onSelect != nil {
							onSelect(modelID)
						}
						store.CloseOverlay()
					})
					return
				}

				// Tab 1: Model List (`模型列表`) with auth-first grouping.
				if assignRole == "" {
					// Compact single-line semantic role quick-filter & status strip.
					ui.Row().Style(
						s.Width(s.Fill),
						s.Wrap(true),
						s.Align(s.Center),
						s.Justify(s.SpaceBetween),
						s.Gap(float32(tok.Spacing4)),
						s.Padding(float32(tok.Spacing4), float32(tok.Spacing8)),
					).Children(func() {
						ui.Row().Style(s.Wrap(true), s.Align(s.Center), s.Gap(float32(tok.Spacing4))).Children(func() {
							coreRoles := []struct {
								role  model.ModelRole
								label string
							}{
								{model.RoleDefault, "@default"},
								{model.RoleFast, "@fast"},
								{model.RoleDeep, "@deep"},
								{model.RoleResearch, "@research"},
							}
							for _, rr := range coreRoles {
								item := rr
								active := rf == string(item.role)
								ui.ButtonBase().
									Key("role-chip-" + string(item.role)).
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
						ui.ButtonBase().
							Key("jump-role-config").
							Label("配置角色映射").
							Style(
								s.MinHeight(float32(tok.Spacing24)),
								s.Padding(0, float32(tok.Spacing8)),
								s.Radius(float32(tok.ControlRadius)),
								s.Background(s.Transparent),
								s.Hover(s.Background(tok.ElementHover)),
								s.Cursor(s.CursorPointer),
							).
							Children(func() {
								ui.Text("配置角色映射 →").Style(
									s.FontSize(float32(tok.TextMeta)),
									s.FontWeight(s.Medium),
									s.TextColor(tok.InfoText),
									s.SingleLine(true),
								)
							}).
							OnClick(func() {
								activeTab.Set(modelHubTabRoles)
							})
					})
				}

				// Provider filter pills: show ONLY ready (authenticated/local) sources + optional single "未登录" chip
				// so users never face a 3-row wall of 14 locked provider chips.
				var authedProvs []string
				hasLockedProv := false
				seenProv := map[string]bool{}
				for _, e := range entries {
					p := e.Provider
					if p == "" {
						p = e.ProviderID
					}
					if p == "" || seenProv[p] {
						continue
					}
					seenProv[p] = true
					if e.IsLocal || store.IsProviderAuthenticated(e.ProviderID) {
						authedProvs = append(authedProvs, p)
					} else {
						hasLockedProv = true
					}
				}
				if len(authedProvs) > 0 {
					ui.Row().Style(
						s.Width(s.Fill),
						s.Wrap(true),
						s.Align(s.Center),
						s.Gap(float32(tok.Spacing4)),
						s.Padding(0, float32(tok.Spacing8), float32(tok.Spacing4), float32(tok.Spacing8)),
					).Children(func() {
						renderFilterChip(tok, "全部", pf == "", func() { providerFilter.Set("") })
						for _, p := range authedProvs {
							prov := p
							renderFilterChip(tok, prov, pf == prov, func() { providerFilter.Set(prov) })
						}
						if hasLockedProv {
							renderFilterChip(tok, "未登录", pf == "__locked__", func() { providerFilter.Set("__locked__") })
						}
					})
				}

				components.HairlineDivider()

				assignSpec := lookupSemanticRoleSpec(assignRole)
				assignBoundID := ""
				if assignRole != "" {
					assignBoundID = store.RoleStatus(assignRole).ModelID
				}

				// Filter entries, splitting into Available (authenticated / local) vs Unauthenticated.
				var authedEntries, lockedEntries []model.CatalogEntry
				for _, e := range entries {
					isReady := e.IsLocal || store.IsProviderAuthenticated(e.ProviderID)
					if pf == "__locked__" {
						if isReady {
							continue
						}
					} else if pf != "" && e.Provider != pf && e.ProviderID != pf {
						continue
					}
					if assignRole != "" && assignSpec.RequireVision && !e.SupportsVision && !model.SupportsVision(e.ID) {
						continue
					}
					if assignRole == "" && rf != "" && !entryHasRole(e, model.ModelRole(rf)) {
						continue
					}
					if !fuzzyMatch(e.ID+" "+e.Label+" "+e.Provider+" "+e.ProviderID, q) {
						continue
					}
					if isReady {
						authedEntries = append(authedEntries, e)
					} else {
						lockedEntries = append(lockedEntries, e)
					}
				}

				// Over-context warning banner when active session exceeds selected model window.
				if assignRole == "" && estToks > 0 {
					for _, e := range entries {
						if e.ID == activeModel && e.ContextWindow > 0 && estToks > e.ContextWindow {
							renderOverContextBanner(tok, estToks, e.ContextWindow)
							break
						}
					}
				}

				handlePick := func(entry model.CatalogEntry) {
					if assignRole != "" {
						store.SetRoleModel(assignRole, entry.ID)
						assigningRole.Set("")
						activeTab.Set(modelHubTabRoles)
						return
					}
					store.SelectModel(entry.ID)
					if onSelect != nil {
						onSelect(entry.ID)
					}
					store.CloseOverlay()
				}

				// Recent models block (only in normal browse mode with no query/filter).
				if assignRole == "" && q == "" && pf == "" && rf == "" {
					recents := store.RecentModels.Get()
					var recentEntries []model.CatalogEntry
					for _, rid := range recents {
						for _, e := range authedEntries {
							if e.ID == rid {
								recentEntries = append(recentEntries, e)
								break
							}
						}
					}
					if len(recentEntries) > 0 {
						renderOverlayGroupHeader(tok, "最近使用", len(recentEntries))
						for _, e := range recentEntries {
							renderModelRow(tok, store, e, activeModel, assignBoundID, assignRole != "", estToks, isMobile, handlePick, "recent:")
						}
						components.HairlineDivider()
					}
				}

				if len(authedEntries) == 0 && len(lockedEntries) == 0 {
					msg := "无匹配模型"
					if assignRole != "" && assignSpec.RequireVision {
						msg = "暂无支持视觉理解的模型，请先在 /login 登录支持视觉的服务商"
					}
					ui.Text(msg).Style(
						s.FontSize(float32(tok.TextMeta)),
						s.TextColor(tok.TextPlaceholder),
						s.Padding(float32(tok.Spacing12)),
					)
					return
				}

				// Group 1: Available (authenticated / local) models ALWAYS shown first.
				if len(authedEntries) > 0 {
					renderOverlayGroupHeader(tok, "可用模型", len(authedEntries))
					for _, e := range authedEntries {
						renderModelRow(tok, store, e, activeModel, assignBoundID, assignRole != "", estToks, isMobile, handlePick, "avail:")
					}
					if len(lockedEntries) > 0 {
						components.HairlineDivider()
					}
				} else if assignRole == "" && q == "" && pf == "" {
					ui.Row().Style(
						s.Width(s.Fill),
						s.Align(s.Center),
						s.Gap(float32(tok.Spacing8)),
						s.Padding(float32(tok.Spacing8), float32(tok.Spacing12)),
						s.Radius(float32(tok.ControlRadius)),
						s.Background(tok.Fill1),
					).Children(func() {
						components.IconBoxSized(lucide.Info(), tok.IconSm, tok.TextMuted)
						ui.Text("尚未登录云端服务商；点击下方任意模型即可直接配置凭据并解锁。").Style(
							s.FontSize(float32(tok.TextMeta)),
							s.TextColor(tok.TextMuted),
							s.Wrap(true),
						)
					})
				}

				// Group 2: Unauthenticated catalog models cleanly grouped below.
				if len(lockedEntries) > 0 {
					renderOverlayGroupHeader(tok, "未登录服务商", len(lockedEntries))
					for _, e := range lockedEntries {
						renderModelRow(tok, store, e, activeModel, assignBoundID, assignRole != "", estToks, isMobile, handlePick, "locked:")
					}
				}
			})
		},
	})
}

func renderHubTabButton(tok tokens.Tokens, key, label string, active bool, onClick func()) {
	bg := s.Transparent
	fg := tok.TextMuted
	wt := s.Medium
	if active {
		bg = tok.Surface
		fg = tok.Text
		wt = s.Semibold
	}
	ui.ButtonBase().
		Key(key).
		Label(label).
		Style(
			s.MinHeight(float32(tok.Spacing24)),
			s.Padding(0, float32(tok.Spacing12)),
			s.Radius(float32(tok.ControlRadius)),
			s.Background(bg),
			s.BorderWidth(0),
			s.Cursor(s.CursorPointer),
		).
		Children(func() {
			ui.Text(label).Style(
				s.FontSize(float32(tok.TextMeta)),
				s.FontWeight(wt),
				s.TextColor(fg),
				s.SingleLine(true),
			)
		}).
		OnClick(onClick)
}

func lookupSemanticRoleSpec(roleID string) SemanticRoleSpec {
	norm := strings.ToLower(strings.TrimSpace(roleID))
	for _, sp := range SemanticRoleSpecs() {
		if sp.ID == norm {
			return sp
		}
	}
	return SemanticRoleSpec{ID: norm, Tag: "@" + norm, Title: norm}
}

func renderRoleAssignBanner(tok tokens.Tokens, spec SemanticRoleSpec, onCancel func()) {
	ui.Row().Key("role-assign-banner").Style(
		s.Width(s.Fill),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.Gap(float32(tok.Spacing8)),
		s.Padding(float32(tok.Spacing8), float32(tok.Spacing12)),
		s.Radius(float32(tok.ControlRadius)),
		s.Background(tok.InfoBg),
	).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(float32(tok.Spacing4)*0.5)).Children(func() {
			title := fmt.Sprintf("正在为 %s（%s）指定模型", spec.Tag, spec.Title)
			ui.Text(title).Style(
				s.FontSize(float32(tok.TextData)),
				s.FontWeight(s.Semibold),
				s.TextColor(tok.InfoText),
			)
			hint := spec.Description
			if spec.RequireVision {
				hint += " · 仅展示支持视觉理解的模型"
			}
			ui.Text(hint).Style(
				s.FontSize(float32(tok.TextMeta)),
				s.TextColor(tok.TextMuted),
				s.Wrap(true),
			)
		})
		components.ButtonWith("取消", components.ButtonOptions{
			Variant: components.ButtonGhost,
		}).Key("role-assign-cancel").OnClick(onCancel)
	})
}

func renderRoleConfigTab(
	tok tokens.Tokens,
	store *ChatStore,
	q string,
	isMobile bool,
	onAssign func(roleID string),
	onActivate func(roleID, modelID string),
) {
	ui.Column().Key("model-hub-roles-panel").Style(
		s.Width(s.Fill),
		s.Gap(float32(tok.Spacing4)),
		s.Padding(float32(tok.Spacing4), float32(tok.Spacing4), float32(tok.Spacing8), float32(tok.Spacing4)),
	).Children(func() {
		ui.Text("为不同科研任务指定专属模型；未指定时自动匹配当前已登录的最优模型。").Style(
			s.FontSize(float32(tok.TextMeta)),
			s.TextColor(tok.TextMuted),
			s.Padding(0, float32(tok.Spacing8), float32(tok.Spacing4), float32(tok.Spacing8)),
			s.Wrap(true),
		)
		specs := SemanticRoleSpecs()
		shown := 0
		for _, sp := range specs {
			spec := sp
			if q != "" && !fuzzyMatch(spec.Tag+" "+spec.Title+" "+spec.Description, q) {
				continue
			}
			shown++
			st := store.RoleStatus(spec.ID)

			modelText := "未配置"
			if st.Incompatible {
				modelText = st.ModelLabel + "（不支持视觉）"
			} else if st.Configured {
				modelText = st.ModelLabel
			}

			badgeTxt := "未配置"
			badgeBg := tok.Fill2
			badgeFg := tok.TextMuted
			switch {
			case st.Incompatible:
				badgeTxt = "需视觉模型"
				badgeBg = tok.WarningBg
				badgeFg = tok.WarningText
			case st.Configured && st.Explicit:
				badgeTxt = "已指定"
				badgeBg = tok.InfoBg
				badgeFg = tok.InfoText
			case st.Configured:
				badgeTxt = "自动"
				badgeBg = tok.Fill2
				badgeFg = tok.TextMuted
			}

			ui.Row().Key("role-row-"+spec.ID).Style(
				s.Width(s.Fill),
				s.Padding(float32(tok.Spacing8), float32(tok.Spacing12)),
				s.Align(s.Center),
				s.Justify(s.SpaceBetween),
				s.Gap(float32(tok.Spacing8)),
				s.Wrap(isMobile),
				s.Radius(float32(tok.ControlRadius)),
				s.Background(tok.Surface),
				s.BorderWidth(1),
				s.BorderColor(tok.BorderSubtle),
			).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(float32(tok.Spacing4)*0.5)).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(float32(tok.Spacing8)), s.Wrap(true)).Children(func() {
						ui.Text(spec.Tag).Style(
							s.FontSize(float32(tok.TextMeta)),
							s.FontWeight(s.Semibold),
							s.TextColor(tok.InfoText),
							s.Padding(float32(tok.Spacing4)*0.5, float32(tok.Spacing8)*0.75),
							s.Radius(float32(tok.ControlRadius)),
							s.Background(tok.InfoBg),
							s.SingleLine(true),
						)
						ui.Text(spec.Title).Style(
							s.FontSize(float32(tok.TextData)),
							s.FontWeight(s.Semibold),
							s.TextColor(tok.Text),
							s.SingleLine(true),
						)
						ui.Text("· " + modelText).Style(
							s.FontSize(float32(tok.TextMeta)),
							s.FontWeight(s.Medium),
							s.TextColor(func() s.Color {
								if st.Configured {
									return tok.Text
								}
								return tok.TextPlaceholder
							}()),
							s.SingleLine(true),
							s.Ellipsis("…"),
						)
						ui.Text(badgeTxt).Style(
							s.FontSize(float32(tok.TextMeta)),
							s.TextColor(badgeFg),
							s.Padding(float32(tok.Spacing4)*0.5, float32(tok.Spacing8)*0.75),
							s.Radius(float32(tok.ControlRadius)),
							s.Background(badgeBg),
							s.SingleLine(true),
						)
					})
					ui.Text(spec.Description).Style(
						s.FontSize(float32(tok.TextMeta)),
						s.TextColor(tok.TextMuted),
						s.SingleLine(true),
						s.Ellipsis("…"),
					)
				})

				ui.Row().Style(s.Align(s.Center), s.Gap(float32(tok.Spacing4)), s.NoShrink(true)).Children(func() {
					if st.Configured && !spec.RequireVision && spec.ID != "translate" {
						components.ButtonWith("切换", components.ButtonOptions{
							Variant: components.ButtonGhost,
						}).Key("role-use-" + spec.ID).Label("切换至 " + spec.Tag).OnClick(func() {
							onActivate(spec.ID, st.ModelID)
						})
					}
					if st.Explicit {
						components.ButtonWith("重置", components.ButtonOptions{
							Variant: components.ButtonGhost,
						}).Key("role-reset-" + spec.ID).Label("重置 " + spec.Tag).OnClick(func() {
							store.ClearRoleModel(spec.ID)
						})
					}
					components.ButtonWith("更改模型", components.ButtonOptions{
						Variant: components.ButtonOutline,
					}).Key("role-assign-" + spec.ID).Label("更改 " + spec.Tag + " 模型").OnClick(func() {
						onAssign(spec.ID)
					})
				})
			})
		}
		if shown == 0 {
			ui.Text("无匹配角色").Style(
				s.FontSize(float32(tok.TextMeta)),
				s.TextColor(tok.TextPlaceholder),
				s.Padding(float32(tok.Spacing12)),
			)
		}
	})
}

func renderAtRoleQuickSwitch(
	tok tokens.Tokens,
	store *ChatStore,
	q string,
	isMobile bool,
	onSelect func(string),
	onAssign func(roleID string),
) {
	needle := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(q)), "@")
	renderOverlayGroupHeader(tok, "按角色快速切换", len(SemanticRoleSpecs()))
	matched := 0
	for _, sp := range SemanticRoleSpecs() {
		spec := sp
		if needle != "" && !fuzzyMatch(spec.ID+" "+spec.Title+" "+spec.Description, needle) {
			continue
		}
		matched++
		st := store.RoleStatus(spec.ID)
		sub := spec.Title + " · " + spec.Description
		meta := "未配置"
		badge := "去指定"
		tone := "muted"
		if st.Configured {
			meta = "→ " + st.ModelLabel
			if st.Explicit {
				badge = "已指定"
				tone = "accent"
			} else {
				badge = "自动推荐"
				tone = "neutral"
			}
		}
		renderSheetRow(tok, SheetRowOptions{
			Key:       "at-role:" + spec.ID,
			Icon:      lucide.Sparkles(),
			Title:     spec.Tag + "  " + spec.Title,
			Subtitle:  sub,
			Meta:      meta,
			Badge:     badge,
			BadgeTone: tone,
			Muted:     !st.Configured,
			Mobile:    isMobile,
			OnClick: func() {
				if !st.Configured {
					onAssign(spec.ID)
					return
				}
				store.SelectModel(st.ModelID)
				if onSelect != nil {
					onSelect(st.ModelID)
				}
				store.CloseOverlay()
			},
		})
	}
	if matched == 0 {
		ui.Text("无匹配角色，支持 @default / @fast / @deep / @research / @translate / @ocr").Style(
			s.FontSize(float32(tok.TextMeta)),
			s.TextColor(tok.TextPlaceholder),
			s.Padding(float32(tok.Spacing12)),
		)
	}
}

func renderModelRow(
	tok tokens.Tokens,
	store *ChatStore,
	entry model.CatalogEntry,
	activeModel string,
	assignBoundID string,
	assignMode bool,
	estToks int,
	isMobile bool,
	onPick func(model.CatalogEntry),
	keyPrefix string,
) {
	authed := entry.IsLocal || store.IsProviderAuthenticated(entry.ProviderID)
	selected := entry.ID == activeModel
	if assignMode {
		selected = assignBoundID != "" && strings.EqualFold(entry.ID, assignBoundID)
	}
	overCtx := !assignMode && estToks > 0 && entry.ContextWindow > 0 && estToks > entry.ContextWindow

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
	case assignMode && selected:
		badge = "当前绑定"
		tone = "accent"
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
			if onPick != nil {
				onPick(entry)
			}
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
