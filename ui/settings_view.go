package ui

import (
	"fmt"

	"github.com/LLLin000/AsterUI/components"
	"github.com/LLLin000/AsterUI/craft"
	"github.com/LLLin000/AsterUI/icons/lucide"
	"github.com/LLLin000/AsterUI/motion"
	"github.com/LLLin000/AsterUI/tokens"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	asternous "github.com/LLLin000/AsterNous"
)

type sectionMeta struct {
	ID    SettingsSection
	Title string
	Icon  *ui.SVG
}

// settingsSections keeps Settings ultra-thin with ZERO duplication against
// /login, /model, /skills, and /mcp overlays.
func settingsSections() []sectionMeta {
	return []sectionMeta{
		{ID: SectionModels, Title: "模型账号", Icon: lucide.Cpu()},
		{ID: SectionSafety, Title: "安全与确认", Icon: lucide.Shield()},
		{ID: SectionTrace, Title: "用量与统计", Icon: lucide.Activity()},
	}
}

// RenderSettings renders the ultra-thin AsterNous settings surface.
// Duplicated provider/key/model/test-connection forms are removed in favor of
// one crisp row linking straight to /login (plus /model, /skills, /mcp overlays).
func RenderSettings(store *ChatStore, compact bool, onSave func(SettingsState)) ui.Element {
	tok := components.Tokens()
	return ui.Box().Style(
		s.Position(s.Relative),
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Background(tok.Canvas),
	).Children(func() {
		if compact {
			renderMobileSettings(tok, store, onSave)
		} else {
			renderDesktopSettings(tok, store, onSave)
		}
		if !store.RootOverlayMounted {
			renderOverlayDispatcherFor("settings", tok, store, ChatCallbacks{})
		}
	})
}

func openSettingsOverlay(store *ChatStore, kind OverlayKind) {
	if store == nil {
		return
	}
	if store.RootOverlayMounted {
		if store.OnRequestCloseHostSettings != nil {
			store.OnRequestCloseHostSettings()
		}
		store.OpenOverlay(kind)
		return
	}
	store.OpenOverlayFrom("settings", kind)
}

func renderDesktopSettings(tok tokens.Tokens, store *ChatStore, onSave func(SettingsState)) ui.Element {
	return ui.Row().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Background(tok.Canvas),
	).Children(func() {
		ui.Column().Style(
			s.Width(float32(tok.Spacing48*4+tok.Spacing32)),
			s.Height(s.Fill),
			s.Background(tok.SidebarBackground),
			s.Padding(float32(tok.Spacing12)),
			s.Gap(float32(tok.Spacing4)),
		).Children(func() {
			for _, sec := range settingsSections() {
				sc := sec
				isActive := func() bool { return store.SettingsPage.Get() == sc.ID }
				ui.ButtonBase().
					Label(sc.Title).
					Style(
						motion.TactilePress(),
						ui.Animate(&ui.Transition{Animation: motion.Effective(motion.Micro), Colors: true}),
						s.Width(s.Fill),
						s.Direction(s.Horizontal),
						s.Align(s.Center),
						s.Justify(s.Start),
						s.Gap(float32(tok.Spacing8)),
						s.Padding(float32(tok.Spacing8), float32(tok.Spacing12)),
						s.Radius(float32(tok.ControlRadius)),
						s.Dynamic(func() s.Attr {
							if isActive() {
								return s.Background(tok.ElementSelected)
							}
							return s.Background(s.Transparent)
						}),
						s.Hover(s.Background(tok.GhostHover)),
						s.Cursor(s.CursorPointer),
					).
					Children(func() {
						ui.Show(isActive, func() {
							components.IconBoxSized(sc.Icon, tok.IconSm, tok.Text)
						}, func() {
							components.IconBoxSized(sc.Icon, tok.IconSm, tok.TextMuted)
						})
						ui.Text(sc.Title).Style(
							s.FontSize(float32(tok.TextData)),
							s.FontWeight(s.Medium),
							s.Dynamic(func() s.Attr {
								if isActive() {
									return s.TextColor(tok.Text)
								}
								return s.TextColor(tok.TextMuted)
							}),
							s.SingleLine(true),
						)
					}).
					OnClick(func() {
						store.SettingsPage.Set(sc.ID)
					})
			}
		})

		ui.Box().Style(s.Width(1), s.Height(s.Fill), s.Background(tok.BorderSubtle))

		ui.ScrollView().Style(
			s.Grow(1),
			s.Height(s.Fill),
		).Children(func() {
			ui.Column().Style(
				s.Width(s.Fill),
				s.Align(s.Center),
				s.Padding(float32(tok.Spacing24)),
			).Children(func() {
				ui.Column().Style(
					s.Width(s.Fill),
					s.MaxWidth(float32(tok.Spacing48*14)),
					s.Gap(float32(tok.Spacing16)),
				).Children(func() {
					ui.DynamicOn(store.SettingsPage.Get, func(sec SettingsSection) {
						renderSectionBody(tok, store, sec, false, onSave)
					})
				})
			})
		})
	})
}

func renderMobileSettings(tok tokens.Tokens, store *ChatStore, onSave func(SettingsState)) ui.Element {
	return ui.Column().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Background(tok.Canvas),
	).Children(func() {
		ui.Show(store.MobileInDetail, func() {
			ui.DynamicOn(store.SettingsPage.Get, func(sec SettingsSection) {
				title := "设置"
				for _, sMeta := range settingsSections() {
					if sMeta.ID == sec {
						title = sMeta.Title
						break
					}
				}
				ui.Column().Style(
					s.Width(s.Fill),
					s.Height(s.Fill),
					s.Background(tok.Canvas),
				).Children(func() {
					craft.MobileNavBar(tok, craft.MobileNavBarOptions{
						Title:       title,
						CancelLabel: "返回",
						OnCancel: func() {
							store.ResetSettingsDraft()
							store.MobileInDetail.Set(false)
						},
						SaveLabel: "保存",
						OnSave: func() {
							saved := store.CommitSettingsDraft()
							if onSave != nil {
								onSave(saved)
							}
							store.MobileInDetail.Set(false)
						},
					})
					ui.ScrollView().Style(s.Grow(1)).Children(func() {
						ui.Column().Style(
							s.Width(s.Fill),
							s.Padding(float32(tok.Spacing16)),
							s.Gap(float32(tok.Spacing16)),
						).Children(func() {
							renderSectionBody(tok, store, sec, true, onSave)
						})
					})
				})
			})
		}, func() {
			rows := make([]craft.MobileListRow, 0, len(settingsSections()))
			for _, sec := range settingsSections() {
				sc := sec
				rows = append(rows, craft.MobileListRow{
					Title:      sc.Title,
					Label:      sc.Title,
					Leading:    func() { components.IconBoxSized(sc.Icon, tok.IconSm, tok.TextMuted) },
					Disclosure: true,
					OnClick: func() {
						store.SettingsPage.Set(sc.ID)
						store.MobileInDetail.Set(true)
					},
				})
			}
			ui.Column().Style(
				s.Width(s.Fill),
				s.Height(s.Fill),
				s.Background(tok.Canvas),
				s.Padding(float32(tok.Spacing16)),
				s.Gap(float32(tok.Spacing16)),
			).Children(func() {
				craft.MobileListGroup(tok, "助手设置", rows)
			})
		})
	})
}

func renderSectionBody(tok tokens.Tokens, store *ChatStore, sec SettingsSection, compact bool, onSave func(SettingsState)) {
	d := store.EnsureSettingsDraft()
	commit := func() {
		saved := store.CommitSettingsDraft()
		if onSave != nil {
			onSave(saved)
		}
	}

	switch sec {
	case SectionModels, SectionAgentLoop, SectionKnowledge:
		settingsGroupCard(tok, "模型账号", func() {
			ui.Row().Style(
				s.Width(s.Fill),
				s.Align(s.Center),
				s.Justify(s.SpaceBetween),
				s.Gap(float32(tok.Spacing12)),
				s.Wrap(true),
			).Children(func() {
				ui.Text(func() string {
					_ = store.AuthVersion.Get()
					return fmt.Sprintf("模型账号 · 已连接 %d 个", store.ConfiguredProviderCount())
				}).Style(
					s.FontSize(float32(tok.TextBody)),
					s.FontFeatures("tnum"),
					s.TextColor(tok.Text),
				)
				components.ButtonWith("管理登录 /login", components.ButtonOptions{
					Variant: components.ButtonSecondary,
				}).Style(
					motion.TactilePress(),
					s.Radius(float32(tok.ControlRadius)),
				).OnClick(func() {
					openSettingsOverlay(store, OverlayLogin)
				})
			})
			components.HairlineDivider()
			ui.Row().Style(
				s.Width(s.Fill),
				s.Align(s.Center),
				s.Justify(s.SpaceBetween),
				s.Gap(float32(tok.Spacing12)),
			).Children(func() {
				ui.Text(func() string {
					return "当前模型 · " + store.SelectedModel.Get()
				}).Style(
					s.FontSize(float32(tok.TextData)),
					s.TextColor(tok.TextMuted),
				)
				components.ButtonWith("选择模型 /model", components.ButtonOptions{
					Variant: components.ButtonGhost,
				}).Style(s.Radius(float32(tok.ControlRadius))).OnClick(func() {
					openSettingsOverlay(store, OverlayModel)
				})
			})
			components.HairlineDivider()
			ui.Row().Style(
				s.Width(s.Fill),
				s.Align(s.Center),
				s.Justify(s.SpaceBetween),
				s.Gap(float32(tok.Spacing8)),
			).Children(func() {
				ui.Text("扩展与 SOP").Style(
					s.FontSize(float32(tok.TextData)),
					s.TextColor(tok.TextMuted),
				)
				ui.Row().Style(s.Align(s.Center), s.Gap(float32(tok.Spacing4))).Children(func() {
					components.ButtonWith("/skills", components.ButtonOptions{Variant: components.ButtonGhost}).
						Style(s.Radius(float32(tok.ControlRadius))).
						OnClick(func() { openSettingsOverlay(store, OverlaySkills) })
					components.ButtonWith("/mcp", components.ButtonOptions{Variant: components.ButtonGhost}).
						Style(s.Radius(float32(tok.ControlRadius))).
						OnClick(func() { openSettingsOverlay(store, OverlayMCP) })
				})
			})
		})

		// Collapsed "高级" disclosure (Exa search key only).
		advOpen := store.AdvancedSettingsOpen
		if advOpen == nil {
			advOpen = ui.NewSignal(false)
		}
		ui.Column().Style(
			s.Width(s.Fill),
			s.Background(tok.Surface),
			tokens.TopLitBorder(tok, 1),
			s.Radius(float32(tok.PanelRadius)),
			s.Padding(float32(tok.Spacing12)),
			s.Gap(float32(tok.Spacing8)),
		).Children(func() {
			ui.ButtonBase().
				Label("高级").
				Style(
					s.Width(s.Fill),
					s.Direction(s.Horizontal),
					s.Align(s.Center),
					s.Justify(s.SpaceBetween),
					s.Padding(float32(tok.Spacing4), 0),
					s.Background(s.Transparent),
					s.BorderWidth(0),
					s.Cursor(s.CursorPointer),
				).
				Children(func() {
					ui.Text("高级").Style(
						s.FontSize(float32(tok.TextData)),
						s.FontWeight(s.Medium),
						s.TextColor(tok.TextMuted),
					)
					ui.Show(advOpen, func() {
						components.IconBoxSized(lucide.ChevronDown(), tok.IconSm, tok.TextMuted)
					}, func() {
						components.IconBoxSized(lucide.ChevronRight(), tok.IconSm, tok.TextMuted)
					})
				}).
				OnClick(func() {
					advOpen.Set(!advOpen.Peek())
				})

			ui.Show(advOpen, func() {
				components.HairlineDivider()
				renderWriteOnlySecretFieldZH(tok, "Exa 搜索密钥（可选）", d.ExaKeySet, d.ExaKeyDraft, func(raw string) {
					store.SetExaKey(raw)
					if as := store.AuthStore(); as != nil {
						_ = as.SaveAPIKey("exa", raw, "Exa Search")
					}
				}, func() {
					store.ClearExaKey()
					if as := store.AuthStore(); as != nil {
						_ = as.Delete("exa")
					}
				})
			})
		})

	case SectionSafety:
		settingsGroupCard(tok, "安全与确认", func() {
			ui.Text("默认写入权限").Style(
				s.FontSize(float32(tok.TextData)),
				s.FontWeight(s.Medium),
				s.TextColor(tok.TextMuted),
			)
			tiers := []struct {
				mode  asternous.ApprovalMode
				title string
				desc  string
			}{
				{asternous.ApprovalAutoEdit, "工作目录完全权限 (auto-edit)", "默认无审批：工作目录内日常操作直接执行，保留不可逆破坏操作与实验执行只读保护"},
				{asternous.ApprovalSessionSmart, "本会话记忆 (session-smart)", "首次写入确认一次，本会话内同类操作自动放行"},
				{asternous.ApprovalAskEveryTime, "逐项确认 (ask-every-time)", "每次文档修改均弹出 500ms 延迟保护的确认卡"},
			}
			for i, tr := range tiers {
				if i > 0 {
					components.HairlineDivider()
				}
				tier := tr
				isSelected := func() bool { return d.ApprovalMode.Get() == string(tier.mode) }
				ui.ButtonBase().
					Label(tier.title).
					Style(
						s.Width(s.Fill),
						s.Direction(s.Horizontal),
						s.Align(s.Center),
						s.Justify(s.SpaceBetween),
						s.Gap(float32(tok.Spacing12)),
						s.Padding(float32(tok.Spacing8), float32(tok.Spacing8)),
						s.Radius(float32(tok.ControlRadius)),
						s.Dynamic(func() s.Attr {
							if isSelected() {
								return s.Background(tok.ElementSelected)
							}
							return s.Background(s.Transparent)
						}),
						s.BorderWidth(0),
						s.Hover(s.Background(tok.ElementHover)),
						s.Cursor(s.CursorPointer),
					).
					Children(func() {
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
							ui.Text(tier.title).Style(
								s.FontSize(float32(tok.TextData)),
								s.FontWeight(s.Medium),
								s.TextColor(tok.Text),
							)
							ui.Text(tier.desc).Style(
								s.FontSize(float32(tok.TextMeta)),
								s.TextColor(tok.TextMuted),
							)
						})
						ui.Show(isSelected, func() {
							components.IconBoxSized(lucide.Check(), tok.IconSm, tok.Text)
						})
					}).
					OnClick(func() {
						d.ApprovalMode.Set(string(tier.mode))
						d.AlwaysAskEdit.Set(tier.mode == asternous.ApprovalAskEveryTime)
					})
			}
			components.HairlineDivider()
			statusDotText(tok, tok.Success, "敏感密钥掩码与脱敏保护已始终启用")
		})

		if !compact {
			rightAlignedAction(tok, "保存安全设置", commit)
		}

	case SectionTrace:
		settingsGroupCard(tok, "用量与统计", func() {
			ui.Text(func() string {
				return fmt.Sprintf("总轮次：%d", store.Trace.Get().TotalTurns)
			}).Style(s.FontSize(float32(tok.TextBody)), s.FontFeatures("tnum"), s.TextColor(tok.Text))
			components.HairlineDivider()
			ui.Text(func() string {
				tr := store.Trace.Get()
				return fmt.Sprintf("工具调用：%d（异常：%d）", tr.ToolCalls, tr.ToolErrors)
			}).Style(s.FontSize(float32(tok.TextBody)), s.FontFeatures("tnum"), s.TextColor(tok.Text))
			components.HairlineDivider()
			ui.Text(func() string {
				return fmt.Sprintf("Prompt 缓存命中率：%.1f%%", store.Trace.Get().CacheHitRate*100)
			}).Style(s.FontSize(float32(tok.TextBody)), s.FontFeatures("tnum"), s.TextColor(tok.Text))
			components.HairlineDivider()
			ui.Text(func() string {
				return fmt.Sprintf("当前模型上下文窗口：%s", formatTokenCount(store.ContextWindow()))
			}).Style(s.FontSize(float32(tok.TextBody)), s.FontFeatures("tnum"), s.TextColor(tok.Text))
		})
	}
}

func rightAlignedAction(tok tokens.Tokens, label string, onClick func()) {
	ui.Row().Style(
		s.Width(s.Fill),
		s.Justify(s.End),
	).Children(func() {
		components.ButtonWith(label, components.ButtonOptions{
			Variant: components.ButtonPrimary,
		}).Style(
			motion.TactilePress(),
			s.Radius(float32(tok.ControlRadius)),
		).OnClick(onClick)
	})
}

func settingsGroupCard(tok tokens.Tokens, title string, children func()) {
	ui.Column().Style(
		s.Width(s.Fill),
		s.Gap(float32(tok.Spacing8)),
	).Children(func() {
		ui.Text(title).Style(
			s.FontSize(float32(tok.TextSection)),
			s.FontWeight(s.Semibold),
			s.TextColor(tok.Text),
		)
		ui.Column().Style(
			s.Width(s.Fill),
			s.Background(tok.Surface),
			tokens.TopLitBorder(tok, 1),
			s.Radius(float32(tok.PanelRadius)),
			s.Padding(float32(tok.Spacing12)),
			s.Gap(float32(tok.Spacing8)),
		).Children(children)
	})
}

func renderWriteOnlySecretFieldZH(
	tok tokens.Tokens,
	label string,
	configured *ui.Signal[bool],
	draft *ui.Signal[string],
	onSave func(string),
	onClear func(),
) {
	ui.Column().Style(
		s.Width(s.Fill),
		s.Gap(float32(tok.Spacing8)),
	).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(float32(tok.Spacing8)),
		).Children(func() {
			ui.Text(label).Style(
				s.FontSize(float32(tok.TextBody)),
				s.TextColor(tok.Text),
			)
			ui.Show(func() bool { return configured != nil && configured.Get() }, func() {
				statusDotText(tok, tok.Success, "已配置")
			}, func() {
				statusDotText(tok, tok.BorderStrong, "未配置")
			})
		})
		ui.Row().Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Gap(float32(tok.Spacing8)),
		).Children(func() {
			components.TextBox(draft, components.TextBoxOptions{
				Placeholder: "输入密钥（仅加密保存在本地）",
				Password:    true,
			}).Style(s.Grow(1), s.MinWidth(0))
			components.ButtonWith("保存", components.ButtonOptions{
				Variant: components.ButtonSecondary,
			}).Style(s.Radius(float32(tok.ControlRadius))).OnClick(func() {
				if draft == nil {
					return
				}
				val := draft.Peek()
				if val == "" {
					return
				}
				if onSave != nil {
					onSave(val)
				}
				draft.Set("")
				if configured != nil {
					configured.Set(true)
				}
			})
			ui.Show(func() bool { return onClear != nil && configured != nil && configured.Get() }, func() {
				components.ButtonWith("清除", components.ButtonOptions{
					Variant: components.ButtonGhost,
				}).Style(s.Radius(float32(tok.ControlRadius))).OnClick(func() {
					onClear()
					draft.Set("")
					configured.Set(false)
				})
			})
		})
	})
}

func statusDotText[V ui.StringValue](tok tokens.Tokens, dotColor s.Color, text V) {
	ui.Row().Style(
		s.Align(s.Center),
		s.Gap(float32(tok.Spacing8)),
		s.NoShrink(true),
	).Children(func() {
		ui.Box().Style(
			s.Width(float32(tok.Spacing8)),
			s.Height(float32(tok.Spacing8)),
			s.Radius(float32(tok.PillRadius)),
			s.Background(dotColor),
			s.NoShrink(true),
		)
		ui.Text(text).Style(
			s.FontSize(float32(tok.TextMeta)),
			s.FontFeatures("tnum"),
			s.TextColor(tok.TextMuted),
			s.SingleLine(true),
		)
	})
}

func labeledField(tok tokens.Tokens, label string, ctrl func()) {
	ui.Row().Style(
		s.Width(s.Fill),
		s.Wrap(true),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.Gap(float32(tok.Spacing12)),
	).Children(func() {
		ui.Text(label).Style(
			s.FontSize(float32(tok.TextBody)),
			s.TextColor(tok.Text),
			s.MinWidth(float32(tok.Spacing48*3)),
		)
		ctrl()
	})
}
