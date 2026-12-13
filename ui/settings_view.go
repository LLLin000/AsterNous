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
		{ID: SectionModels, Title: "Models & Credentials", Icon: lucide.Cpu()},
		{ID: SectionAgentLoop, Title: "Agent Loop & Display", Icon: lucide.SlidersHorizontal()},
		{ID: SectionKnowledge, Title: "Knowledge & Search", Icon: lucide.BookOpen()},
		{ID: SectionSafety, Title: "Safety & ModeLab", Icon: lucide.Shield()},
		{ID: SectionTrace, Title: "Session Trace", Icon: lucide.Activity()},
	}
}

// RenderSettings renders the 5-section DeepSeek-Harness-inspired settings UI.
// When compact is true (mobile 402x874 / floating drawer), it uses Obsidian-style
// 2-level navigation (grouped list -> detail with Back | Title | Save).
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
					bg = tok.AccentSoftBg
					fg = tok.Accent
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
			title := "Settings"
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
					CancelLabel: "Back",
					OnCancel:    func() { store.MobileInDetail.Set(false) },
					SaveLabel:   "Save",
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
				craft.MobileListGroup(tok, "Harness Settings", rows)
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

		settingsGroupCard(tok, "Models & Write-Only Credentials", func() {
			labeledField(tok, "Provider Preset", func() {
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
			labeledField(tok, "Dialect", func() {
				components.SelectString(dialect, []string{
					string(asternous.DialectOpenAI),
					string(asternous.DialectAnthropic),
					string(asternous.DialectGemini),
				}, "Dialect")
			})
			components.HairlineDivider()
			labeledField(tok, "Base URL", func() {
				components.TextBox(baseURL, components.TextBoxOptions{Placeholder: "https://api.openai.com/v1"}).Style(s.Grow(1))
			})
			components.HairlineDivider()
			labeledField(tok, "Model ID", func() {
				components.TextBox(modelID, components.TextBoxOptions{Placeholder: "gpt-4o / deepseek-chat"}).Style(s.Grow(1))
			})
			components.HairlineDivider()
			labeledField(tok, "Failover Model", func() {
				components.TextBox(failover, components.TextBoxOptions{Placeholder: "Optional fallback model"}).Style(s.Grow(1))
			})
			components.HairlineDivider()
			agent.WriteOnlySecretField(tok, "Model API Key", apiConfigured, apiDraft, store.SetAPIKey, store.ClearAPIKey)
		})

		ui.Row().Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(float32(tok.Spacing8)),
		).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(float32(tok.Spacing8))).Children(func() {
				components.ButtonWith("Test Connection", components.ButtonOptions{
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
						store.ConnError.Set("controller not attached")
					}
				})
				switch store.ConnStatus.Get() {
				case "connected":
					components.Badge(fmt.Sprintf("Connected · %d ms", store.ConnLatencyMs.Get()), components.BadgeSuccess)
				case "testing":
					components.Badge("Testing…", components.BadgeNeutral)
				case "error":
					msg := store.ConnError.Get()
					if msg == "" {
						msg = "Connection failed"
					}
					components.Badge(msg, components.BadgeWarning)
				}
			})

			components.ButtonWith("Apply Model Settings", components.ButtonOptions{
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

		settingsGroupCard(tok, "Agent Loop & Transcript Display", func() {
			labeledField(tok, "Transcript Density", func() {
				components.SelectString(transcript, []string{
					string(agent.TranscriptCompact),
					string(agent.TranscriptStandard),
					string(agent.TranscriptDetailed),
					string(agent.TranscriptVerbose),
				}, "Transcript Density")
			})
			components.HairlineDivider()
			labeledField(tok, "Collapse Trajectory", func() {
				components.SelectString(collapse, []string{
					string(agent.CollapseOnCompletion),
					string(agent.CollapseOnNextInput),
				}, "Collapse Timing")
			})
			components.HairlineDivider()
			labeledField(tok, "Usage Footer", func() {
				components.SelectString(usageMode, []string{
					string(agent.UsageCompact),
					string(agent.UsageDetailed),
				}, "Usage Footer")
			})
			components.HairlineDivider()
			labeledField(tok, "Max Tool Steps / Run", func() {
				components.NumberInput(maxSteps, 1, 100, 1)
			})
			components.HairlineDivider()
			labeledField(tok, "Compact History After (msgs)", func() {
				components.NumberInput(compactMsgs, 4, 100, 2)
			})
		})

		rightAlignedAction(tok, "Save Loop Settings", func() {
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

		settingsGroupCard(tok, "Knowledge & Scientific Search", func() {
			labeledField(tok, "Search Provider", func() {
				components.SelectString(provider, []string{"exa", "duckduckgo"}, "Search Provider")
			})
			components.HairlineDivider()
			agent.WriteOnlySecretField(tok, "Exa API Key", exaConfigured, exaDraft, store.SetExaKey, nil)
			components.HairlineDivider()
			components.Switch(pubMed, "Enable PubMed / Europe PMC / Crossref / SciCrunch / PubChem")
			components.HairlineDivider()
			components.Switch(lazyMCP, "Enable Lazy Remote MCP Extensions (off by default)")
		})

		rightAlignedAction(tok, "Save Knowledge Settings", func() {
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

		settingsGroupCard(tok, "Safety & Permissions", func() {
			components.Switch(modeLab, "ModeLab Read-Only Shield (lock edits during wet-lab Run)")
			components.HairlineDivider()
			components.Switch(alwaysAsk, "Require explicit human diff approval before document edits")
			components.HairlineDivider()
			components.Switch(maskSec, "Redact secrets in traces and exports")
		})

		rightAlignedAction(tok, "Save Safety Settings", func() {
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
		settingsGroupCard(tok, "Session Trace & Cache Telemetry", func() {
			ui.Text(fmt.Sprintf("Total Turns: %d", tr.TotalTurns)).Style(s.FontSize(float32(tok.TextBody)), s.TextColor(tok.Text))
			components.HairlineDivider()
			ui.Text(fmt.Sprintf("Tool Calls: %d (Errors: %d)", tr.ToolCalls, tr.ToolErrors)).Style(s.FontSize(float32(tok.TextBody)), s.TextColor(tok.Text))
			components.HairlineDivider()
			ui.Text(fmt.Sprintf("KV Prompt Cache Hit Rate: %.1f%%", tr.CacheHitRate*100)).Style(s.FontSize(float32(tok.TextBody)), s.TextColor(tok.Text))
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
			s.BorderWidth(1),
			s.BorderColor(tok.BorderSubtle),
			s.Radius(float32(tok.PanelRadius)),
			s.Padding(float32(tok.Spacing12)),
			s.Gap(float32(tok.Spacing8)),
		).Children(children)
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
