package ui

import (
	"fmt"

	"github.com/LLLin000/AsterUI/agent"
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

func settingsSections() []sectionMeta {
	return []sectionMeta{
		{ID: SectionModels, Title: "模型与密钥", Icon: lucide.Cpu()},
		{ID: SectionAgentLoop, Title: "思考与显示", Icon: lucide.SlidersHorizontal()},
		{ID: SectionKnowledge, Title: "文献与知识检索", Icon: lucide.BookOpen()},
		{ID: SectionSafety, Title: "安全与实验锁", Icon: lucide.Shield()},
		{ID: SectionTrace, Title: "用量与统计", Icon: lucide.Activity()},
	}
}

// RenderSettings renders the 5-section scientific harness settings UI.
// When compact is true (mobile 402x874 / floating drawer), it uses Obsidian-style
// 2-level navigation (grouped list -> detail with 返回 | 标题 | 保存).
func RenderSettings(store *ChatStore, compact bool, onSave func(SettingsState)) ui.Element {
	tok := components.Tokens()
	if compact {
		return renderMobileSettings(tok, store, onSave)
	}
	return renderDesktopSettings(tok, store, onSave)
}

func renderDesktopSettings(tok tokens.Tokens, store *ChatStore, onSave func(SettingsState)) ui.Element {
	return ui.Row().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Background(tok.Canvas),
	).Children(func() {
		ui.Column().Style(
			s.Width(232),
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
								return s.Background(tok.InfoBg)
							}
							return s.Background(s.Transparent)
						}),
						s.Hover(s.Background(tok.GhostHover)),
						s.Cursor(s.CursorPointer),
					).
					Children(func() {
						ui.Show(isActive, func() {
							components.IconBoxSized(sc.Icon, tok.IconSm, tok.InfoText)
						}, func() {
							components.IconBoxSized(sc.Icon, tok.IconSm, tok.TextMuted)
						})
						ui.Text(sc.Title).Style(
							s.FontSize(float32(tok.TextData)),
							s.FontWeight(s.Medium),
							s.Dynamic(func() s.Attr {
								if isActive() {
									return s.TextColor(tok.InfoText)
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
					s.MaxWidth(680),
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
	case SectionModels:
		settingsGroupCard(tok, "模型与密钥", func() {
			labeledField(tok, "服务商预设", func() {
				ui.Row().Style(
					s.Wrap(true),
					s.Align(s.Center),
					s.Gap(float32(tok.Spacing4)),
					s.Padding(float32(tok.Spacing4)),
					s.Radius(float32(tok.ControlRadius)),
					s.Background(tok.RecessedWell),
					s.BorderWidth(0),
				).Children(func() {
					for _, pr := range ProviderPresets() {
						preset := pr
						isActive := func() bool {
							return asternous.ModelDialect(d.Dialect.Get()) == preset.Dialect && d.BaseURL.Get() == preset.BaseURL
						}
						ui.ButtonBase().
							Key("asternous-provider:"+preset.Name).
							Label(preset.Name).
							Style(
								motion.TactilePress(),
								s.Position(s.Relative),
								s.Padding(float32(tok.Spacing4), float32(tok.Spacing8)),
								s.Radius(tok.InnerControlRadius(tok.Spacing4)),
								s.BorderWidth(0),
								s.Align(s.Center),
								s.Justify(s.Center),
								s.Cursor(s.CursorPointer),
								s.Dynamic(func() s.Attr {
									if !isActive() {
										return s.Hover(s.Background(tok.GhostHover))
									}
									return s.Of()
								}),
							).
							Children(func() {
								ui.Box().IgnoreInput(true).Style(
									s.Position(s.Absolute),
									s.Top(0), s.Right(0), s.Bottom(0), s.Left(0),
								).Children(func() {
									ui.Show(isActive, func() {
										ui.Box().IgnoreInput(true).Style(
											s.Position(s.Absolute),
											s.Top(0), s.Right(0), s.Bottom(0), s.Left(0),
											s.Radius(tok.InnerControlRadius(tok.Spacing4)),
											s.Background(tok.Surface),
											s.Shadow(s.BoxShadow{Y: 1, Blur: 3, Color: tok.ShadowAmbient}),
											motion.SharedPillTransition("asternous-provider-pill"),
										)
									})
								})
								ui.Text(preset.Name).Style(
									s.FontSize(float32(tok.TextMeta)),
									s.SingleLine(true),
									s.Dynamic(func() s.Attr {
										if isActive() {
											return s.Of(s.FontWeight(s.Semibold), s.TextColor(tok.InfoText))
										}
										return s.Of(s.FontWeight(s.Medium), s.TextColor(tok.TextMuted))
									}),
								)
							}).
							OnClick(func() {
								d.Dialect.Set(string(preset.Dialect))
								d.BaseURL.Set(preset.BaseURL)
								d.ModelID.Set(preset.ModelID)
							})
					}
				})
			})
			components.HairlineDivider()
			labeledField(tok, "接口协议", func() {
				components.Select(d.Dialect, []components.SelectOption[string]{
					{Value: string(asternous.DialectOpenAI), Label: "OpenAI 兼容"},
					{Value: string(asternous.DialectAnthropic), Label: "Anthropic"},
					{Value: string(asternous.DialectGemini), Label: "Gemini"},
				}, "接口协议")
			})
			components.HairlineDivider()
			labeledField(tok, "接口地址", func() {
				components.TextBox(d.BaseURL, components.TextBoxOptions{Placeholder: "https://api.openai.com/v1"}).Style(s.Grow(1))
			})
			components.HairlineDivider()
			labeledField(tok, "模型标识", func() {
				components.TextBox(d.ModelID, components.TextBoxOptions{Placeholder: "gpt-4o / deepseek-chat"}).Style(s.Grow(1))
			})
			components.HairlineDivider()
			labeledField(tok, "备用模型", func() {
				components.TextBox(d.FailoverModel, components.TextBoxOptions{Placeholder: "可选备用模型"}).Style(s.Grow(1))
			})
			components.HairlineDivider()
			labeledField(tok, "上下文规格", func() {
				ui.Row().Style(s.Wrap(true), s.Align(s.Center), s.Gap(float32(tok.Spacing12))).Children(func() {
					ui.Text(func() string {
						prof := asternous.DefaultModelProfile(asternous.ModelDialect(d.Dialect.Get()), d.ModelID.Get())
						return fmt.Sprintf("%dk 上下文 · %.0f%%", prof.ContextWindow/1000, prof.CompactThresholdRatio*100)
					}).Style(
						s.FontSize(float32(tok.TextMeta)),
						s.FontFeatures("tnum"),
						s.TextColor(tok.TextMuted),
						s.SingleLine(true),
					)
					ui.Show(func() bool { return isLocalModelEndpoint(d.BaseURL.Get()) }, func() {
						statusDotText(tok, tok.Success, "本地免密可用")
					})
				})
			})
			components.HairlineDivider()
			renderWriteOnlySecretFieldZH(tok, "模型 API 密钥（本地服务可留空）", d.APIKeySet, d.APIKeyDraft, store.SetAPIKey, store.ClearAPIKey)
		})

		ui.Row().Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(float32(tok.Spacing8)),
		).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(float32(tok.Spacing8))).Children(func() {
				components.ButtonWith("测试连接", components.ButtonOptions{
					Variant: components.ButtonOutline,
				}).Style(motion.TactilePress()).OnClick(func() {
					next := store.Settings.Peek()
					next.Dialect = asternous.ModelDialect(d.Dialect.Peek())
					next.BaseURL = d.BaseURL.Peek()
					next.ModelID = d.ModelID.Peek()
					if store.OnTestConnection != nil {
						store.ConnStatus.Set("testing")
						store.OnTestConnection(next)
					} else {
						store.ConnStatus.Set("error")
						store.ConnError.Set("助手服务尚未就绪")
					}
				})
				ui.DynamicOn(store.ConnStatus.Get, func(status string) {
					switch status {
					case "connected":
						statusDotText(tok, tok.Success, func() string {
							return fmt.Sprintf("已连接 · %d ms", store.ConnLatencyMs.Get())
						})
					case "testing":
						statusDotText(tok, tok.TextMuted, "正在测试…")
					case "error":
						statusDotText(tok, tok.Warning, func() string {
							msg := store.ConnError.Get()
							if msg == "" {
								return "连接失败"
							}
							return msg
						})
					}
				})
			})

			if !compact {
				components.ButtonWith("应用模型设置", components.ButtonOptions{
					Variant: components.ButtonPrimary,
				}).Style(motion.TactilePress()).OnClick(commit)
			}
		})

	case SectionAgentLoop:
		settingsGroupCard(tok, "思考与显示", func() {
			labeledField(tok, "过程详细度", func() {
				components.Select(d.TranscriptMode, []components.SelectOption[string]{
					{Value: string(agent.TranscriptCompact), Label: "精简"},
					{Value: string(agent.TranscriptStandard), Label: "标准"},
					{Value: string(agent.TranscriptDetailed), Label: "详细"},
					{Value: string(agent.TranscriptVerbose), Label: "完整输出"},
				}, "过程详细度")
			})
			components.HairlineDivider()
			labeledField(tok, "折叠时机", func() {
				components.Select(d.CollapseTiming, []components.SelectOption[string]{
					{Value: string(agent.CollapseOnCompletion), Label: "完成后自动折叠"},
					{Value: string(agent.CollapseOnNextInput), Label: "下次提问时折叠"},
				}, "折叠时机")
			})
			components.HairlineDivider()
			labeledField(tok, "用量显示", func() {
				components.Select(d.UsageMode, []components.SelectOption[string]{
					{Value: string(agent.UsageCompact), Label: "简洁用量"},
					{Value: string(agent.UsageDetailed), Label: "详细用量"},
				}, "用量显示")
			})
			components.HairlineDivider()
			labeledField(tok, "单轮最大工具步数", func() {
				components.NumberInput(d.MaxToolSteps, 1, 100, 1)
			})
			components.HairlineDivider()
			labeledField(tok, "历史压缩阈值（消息数）", func() {
				components.NumberInput(d.CompactAfterMsgs, 4, 100, 2)
			})
		})

		if !compact {
			rightAlignedAction(tok, "保存显示设置", commit)
		}

	case SectionKnowledge:
		settingsGroupCard(tok, "文献与知识检索", func() {
			labeledField(tok, "搜索引擎", func() {
				components.Select(d.SearchProvider, []components.SelectOption[string]{
					{Value: "exa", Label: "Exa 科学搜索"},
					{Value: "duckduckgo", Label: "DuckDuckGo"},
				}, "搜索引擎")
			})
			components.HairlineDivider()
			renderWriteOnlySecretFieldZH(tok, "Exa API 密钥", d.ExaKeySet, d.ExaKeyDraft, store.SetExaKey, nil)
			components.HairlineDivider()
			components.Switch(d.EnablePubMed, "启用 PubMed / Europe PMC / Crossref / SciCrunch / PubChem")
			components.HairlineDivider()
			components.Switch(d.EnableLazyMCP, "启用按需远程 MCP 扩展（默认关闭）")
		})

		if !compact {
			rightAlignedAction(tok, "保存检索设置", commit)
		}

	case SectionSafety:
		settingsGroupCard(tok, "安全与实验锁", func() {
			components.Switch(d.ModeLabShield, "实验执行只读锁（执行期间锁定方案文档修改）")
			components.HairlineDivider()
			components.Switch(d.AlwaysAskEdit, "写入或修改方案文档前必须人工逐项确认")
			components.HairlineDivider()
			components.Switch(d.MaskSecrets, "在追踪日志与导出内容中自动脱敏密钥")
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
		}).Style(motion.TactilePress()).OnClick(onClick)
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
				Placeholder: "输入 API 密钥（仅保存在本地内存）",
				Password:    true,
			}).Style(s.Grow(1), s.MinWidth(0))
			components.ButtonWith("保存", components.ButtonOptions{
				Variant: components.ButtonSecondary,
			}).OnClick(func() {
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
				}).OnClick(func() {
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
			s.Width(6),
			s.Height(6),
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
			s.MinWidth(160),
		)
		ctrl()
	})
}
