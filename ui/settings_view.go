package ui

import (
	"fmt"

	"github.com/LLLin000/AsterUI/agent"
	"github.com/LLLin000/AsterUI/components"
	"github.com/LLLin000/AsterUI/craft"
	"github.com/LLLin000/AsterUI/icons/lucide"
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
		{ID: SectionModels, Title: "模型与凭据", Icon: lucide.Cpu()},
		{ID: SectionAgentLoop, Title: "推理循环与显示", Icon: lucide.SlidersHorizontal()},
		{ID: SectionKnowledge, Title: "文献与知识检索", Icon: lucide.BookOpen()},
		{ID: SectionSafety, Title: "安全与实验锁", Icon: lucide.Shield()},
		{ID: SectionTrace, Title: "会话遥测", Icon: lucide.Activity()},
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
				active := store.SettingsPage.Get() == sc.ID
				bg := s.Transparent
				fg := tok.TextMuted
				iconCol := tok.TextMuted
				if active {
					bg = tok.SelectedRow
					fg = tok.Text
					iconCol = tok.Accent
				}
				ui.ButtonBase().
					Label(sc.Title).
					Style(
						s.Width(s.Fill),
						s.Direction(s.Horizontal),
						s.Align(s.Center),
						s.Justify(s.Start),
						s.Gap(float32(tok.Spacing8)),
						s.Padding(float32(tok.Spacing8), float32(tok.Spacing12)),
						s.Radius(float32(tok.ControlRadius)),
						s.Background(bg),
						s.Hover(s.Background(tok.GhostHover)),
						s.Cursor(s.CursorPointer),
					).
					Children(func() {
						components.IconBoxSized(sc.Icon, tok.IconSm, iconCol)
						ui.Text(sc.Title).Style(
							s.FontSize(float32(tok.TextData)),
							s.FontWeight(s.Medium),
							s.TextColor(fg),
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
				s.MaxWidth(640),
				s.Padding(float32(tok.Spacing24)),
				s.Gap(float32(tok.Spacing16)),
			).Children(func() {
				renderSectionBody(tok, store, store.SettingsPage.Get(), onSave)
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
			sec := store.SettingsPage.Get()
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
					OnCancel:    func() { store.MobileInDetail.Set(false) },
					SaveLabel:   "保存",
					OnSave: func() {
						if onSave != nil {
							onSave(store.Settings.Peek())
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
						renderSectionBody(tok, store, sec, onSave)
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

func renderSectionBody(tok tokens.Tokens, store *ChatStore, sec SettingsSection, onSave func(SettingsState)) {
	st := store.Settings.Get()
	switch sec {
	case SectionModels:
		baseURL := ui.NewSignal(st.BaseURL)
		modelID := ui.NewSignal(st.ModelID)
		failover := ui.NewSignal(st.FailoverModel)
		dialect := ui.NewSignal(string(st.Dialect))
		apiConfigured := ui.NewSignal(st.APIKeySet)
		apiDraft := ui.NewSignal("")

		settingsGroupCard(tok, "模型与只写凭据", func() {
			labeledField(tok, "服务商预设", func() {
				ui.Row().Style(s.Wrap(true), s.Gap(float32(tok.Spacing4))).Children(func() {
					for _, pr := range ProviderPresets() {
						preset := pr
						active := asternous.ModelDialect(dialect.Get()) == preset.Dialect && baseURL.Get() == preset.BaseURL
						variant := components.ButtonOutline
						if active {
							variant = components.ButtonPrimary
						}
						components.ButtonWith(preset.Name, components.ButtonOptions{
							Variant: variant,
						}).OnClick(func() {
							dialect.Set(string(preset.Dialect))
							baseURL.Set(preset.BaseURL)
							modelID.Set(preset.ModelID)
						})
					}
				})
			})
			components.HairlineDivider()
			labeledField(tok, "接口协议", func() {
				components.SelectString(dialect, []string{
					string(asternous.DialectOpenAI),
					string(asternous.DialectAnthropic),
					string(asternous.DialectGemini),
				}, "接口协议")
			})
			components.HairlineDivider()
			labeledField(tok, "接口地址", func() {
				components.TextBox(baseURL, components.TextBoxOptions{Placeholder: "https://api.openai.com/v1"}).Style(s.Grow(1))
			})
			components.HairlineDivider()
			labeledField(tok, "模型标识", func() {
				components.TextBox(modelID, components.TextBoxOptions{Placeholder: "gpt-4o / deepseek-chat"}).Style(s.Grow(1))
			})
			components.HairlineDivider()
			labeledField(tok, "备用故障转移模型", func() {
				components.TextBox(failover, components.TextBoxOptions{Placeholder: "可选备用模型"}).Style(s.Grow(1))
			})
			components.HairlineDivider()
			prof := asternous.DefaultModelProfile(asternous.ModelDialect(dialect.Get()), modelID.Get())
			labeledField(tok, "模型调度档案", func() {
				ui.Row().Style(s.Wrap(true), s.Align(s.Center), s.Gap(float32(tok.Spacing4))).Children(func() {
					components.Badge(fmt.Sprintf("%dk 上下文", prof.ContextWindow/1000), components.BadgeNeutral)
					components.Badge(fmt.Sprintf("压缩阈值 %.0f%%", prof.CompactThresholdRatio*100), components.BadgeNeutral)
					if isLocalModelEndpoint(baseURL.Get()) {
						components.Badge("本地免密可用", components.BadgeSuccess)
					}
				})
			})
			components.HairlineDivider()
			renderWriteOnlySecretFieldZH(tok, "模型 API 密钥（本地服务可留空）", apiConfigured, apiDraft, store.SetAPIKey, store.ClearAPIKey)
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
				}).OnClick(func() {
					next := store.Settings.Peek()
					next.Dialect = asternous.ModelDialect(dialect.Peek())
					next.BaseURL = baseURL.Peek()
					next.ModelID = modelID.Peek()
					if store.OnTestConnection != nil {
						store.ConnStatus.Set("testing")
						store.OnTestConnection(next)
					} else {
						store.ConnStatus.Set("error")
						store.ConnError.Set("控制器未挂载")
					}
				})
				switch store.ConnStatus.Get() {
				case "connected":
					components.Badge(fmt.Sprintf("已连接 · %d ms", store.ConnLatencyMs.Get()), components.BadgeSuccess)
				case "testing":
					components.Badge("正在测试…", components.BadgeNeutral)
				case "error":
					msg := store.ConnError.Get()
					if msg == "" {
						msg = "连接失败"
					}
					components.Badge(msg, components.BadgeWarning)
				}
			})

			components.ButtonWith("应用模型设置", components.ButtonOptions{
				Variant: components.ButtonPrimary,
			}).OnClick(func() {
				next := store.Settings.Peek()
				next.Dialect = asternous.ModelDialect(dialect.Peek())
				next.BaseURL = baseURL.Peek()
				next.ModelID = modelID.Peek()
				next.FailoverModel = failover.Peek()
				store.Settings.Set(next)
				store.SelectedModel.Set(next.ModelID)
				if onSave != nil {
					onSave(next)
				}
			})
		})

	case SectionAgentLoop:
		transcript := ui.NewSignal(string(st.TranscriptMode))
		collapse := ui.NewSignal(string(st.CollapseTiming))
		usageMode := ui.NewSignal(string(st.UsageMode))
		maxSteps := ui.NewSignal(float64(st.MaxToolSteps))
		compactMsgs := ui.NewSignal(float64(st.CompactAfterMsgs))

		settingsGroupCard(tok, "推理循环与轨迹显示", func() {
			labeledField(tok, "过程详细度", func() {
				components.SelectString(transcript, []string{
					string(agent.TranscriptCompact),
					string(agent.TranscriptStandard),
					string(agent.TranscriptDetailed),
					string(agent.TranscriptVerbose),
				}, "过程详细度")
			})
			components.HairlineDivider()
			labeledField(tok, "轨迹折叠时机", func() {
				components.SelectString(collapse, []string{
					string(agent.CollapseOnCompletion),
					string(agent.CollapseOnNextInput),
				}, "轨迹折叠时机")
			})
			components.HairlineDivider()
			labeledField(tok, "用量显示", func() {
				components.SelectString(usageMode, []string{
					string(agent.UsageCompact),
					string(agent.UsageDetailed),
				}, "用量显示")
			})
			components.HairlineDivider()
			labeledField(tok, "单轮最大工具步数", func() {
				components.NumberInput(maxSteps, 1, 100, 1)
			})
			components.HairlineDivider()
			labeledField(tok, "历史压缩阈值（消息数）", func() {
				components.NumberInput(compactMsgs, 4, 100, 2)
			})
		})

		rightAlignedAction(tok, "保存循环设置", func() {
			next := store.Settings.Peek()
			next.TranscriptMode = agent.TranscriptViewMode(transcript.Peek())
			next.CollapseTiming = agent.CollapseTiming(collapse.Peek())
			next.UsageMode = agent.PerformanceUsageMode(usageMode.Peek())
			next.MaxToolSteps = int(maxSteps.Peek())
			next.CompactAfterMsgs = int(compactMsgs.Peek())
			store.Settings.Set(next)
			u := store.Usage.Peek()
			u.MaxToolSteps = next.MaxToolSteps
			store.Usage.Set(u)
			if onSave != nil {
				onSave(next)
			}
		})

	case SectionKnowledge:
		provider := ui.NewSignal(st.SearchProvider)
		pubMed := ui.NewSignal(st.EnablePubMed)
		lazyMCP := ui.NewSignal(st.EnableLazyMCP)
		exaConfigured := ui.NewSignal(st.ExaKeySet)
		exaDraft := ui.NewSignal("")

		settingsGroupCard(tok, "知识库与科学文献检索", func() {
			labeledField(tok, "搜索引擎", func() {
				components.SelectString(provider, []string{"exa", "duckduckgo"}, "搜索引擎")
			})
			components.HairlineDivider()
			renderWriteOnlySecretFieldZH(tok, "Exa API 密钥", exaConfigured, exaDraft, store.SetExaKey, nil)
			components.HairlineDivider()
			components.Switch(pubMed, "启用 PubMed / Europe PMC / Crossref / SciCrunch / PubChem")
			components.HairlineDivider()
			components.Switch(lazyMCP, "启用按需远程 MCP 扩展（默认关闭）")
		})

		rightAlignedAction(tok, "保存检索设置", func() {
			next := store.Settings.Peek()
			next.SearchProvider = provider.Peek()
			next.EnablePubMed = pubMed.Peek()
			next.EnableLazyMCP = lazyMCP.Peek()
			store.Settings.Set(next)
			if onSave != nil {
				onSave(next)
			}
		})

	case SectionSafety:
		modeLab := ui.NewSignal(st.ModeLabShield)
		alwaysAsk := ui.NewSignal(st.AlwaysAskEdit)
		maskSec := ui.NewSignal(st.MaskSecrets)

		settingsGroupCard(tok, "安全边界与权限", func() {
			components.Switch(modeLab, "实验执行只读锁（Run 期间锁定方案文档修改）")
			components.HairlineDivider()
			components.Switch(alwaysAsk, "写入或修改方案文档前必须人工逐项确认")
			components.HairlineDivider()
			components.Switch(maskSec, "在追踪日志与导出内容中自动脱敏密钥")
		})

		rightAlignedAction(tok, "保存安全设置", func() {
			next := store.Settings.Peek()
			next.ModeLabShield = modeLab.Peek()
			next.AlwaysAskEdit = alwaysAsk.Peek()
			next.MaskSecrets = maskSec.Peek()
			store.Settings.Set(next)
			if onSave != nil {
				onSave(next)
			}
		})

	case SectionTrace:
		tr := store.Trace.Get()
		settingsGroupCard(tok, "会话遥测与缓存统计", func() {
			ui.Text(fmt.Sprintf("总轮次：%d", tr.TotalTurns)).Style(s.FontSize(float32(tok.TextBody)), s.FontFeatures("tnum"), s.TextColor(tok.Text))
			components.HairlineDivider()
			ui.Text(fmt.Sprintf("工具调用：%d（异常：%d）", tr.ToolCalls, tr.ToolErrors)).Style(s.FontSize(float32(tok.TextBody)), s.FontFeatures("tnum"), s.TextColor(tok.Text))
			components.HairlineDivider()
			ui.Text(fmt.Sprintf("Prompt 缓存命中率：%.1f%%", tr.CacheHitRate*100)).Style(s.FontSize(float32(tok.TextBody)), s.FontFeatures("tnum"), s.TextColor(tok.Text))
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
		}).OnClick(onClick)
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
			if configured != nil && configured.Get() {
				components.Badge("已配置", components.BadgeSuccess)
			} else {
				components.Badge("未配置", components.BadgeNeutral)
			}
		})
		ui.Row().Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Gap(float32(tok.Spacing8)),
		).Children(func() {
			components.TextBox(draft, components.TextBoxOptions{
				Placeholder: "输入密钥以设置或轮换（仅存内存，不回显）",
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
			if onClear != nil && configured != nil && configured.Get() {
				components.ButtonWith("清除", components.ButtonOptions{
					Variant: components.ButtonGhost,
				}).OnClick(func() {
					onClear()
					draft.Set("")
					configured.Set(false)
				})
			}
		})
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
