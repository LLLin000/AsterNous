package ui

import (
	"fmt"
	"slices"
	"strings"

	"github.com/LLLin000/AsterUI/agent"
	"github.com/LLLin000/AsterUI/components"
	"github.com/LLLin000/AsterUI/craft"
	"github.com/LLLin000/AsterUI/icons/lucide"
	"github.com/LLLin000/AsterUI/motion"
	"github.com/LLLin000/AsterUI/tokens"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	asternous "github.com/LLLin000/AsterNous"
)

// ChatCallbacks bundles user actions emitted from RenderChat.
type ChatCallbacks struct {
	OnSend          func(prompt string)
	OnSteer         func(prompt string)
	OnStop          func()
	OnApprove       func(interruptID string, approved bool)
	OnOpenCitation  func(agent.CitationItem)
	OnAttach        func()
	OnSelectModel   func(modelID string)
	OnNewSession    func()
	OnSwitchSession func(sessionID string)
	OnInsertAsterML func(asterml string)
	StaticOrb       bool
}

var defaultStarters = []agent.StarterPrompt{
	{
		Title:  "配液稀释计算",
		Prompt: "按 4 组 × 4 复孔 × 100 µL/孔（含 20% 余量）计算工作液配制方案。",
	},
	{
		Title:  "审查实验设计遗漏",
		Prompt: "审查当前实验方案是否缺少对照设置、存在单位量纲错误或时间冲突。",
	},
	{
		Title:  "查文献 / 抗体说明书",
		Prompt: "检索 PubMed 与抗体说明书，给出免疫荧光封闭条件及一抗稀释推荐比例。",
	},
}

// RenderChat renders the full Scientific Harness conversation canvas:
// WelcomeHero when empty, ScrollView conversation feed (UserBubble +
// AssistantTurn with 3D AsterOrb, human-readable tool disclosure, Markdown,
// Citations, semantic ApprovalCard), and elevated floating Composer capsule.
func RenderChat(store *ChatStore, cb ChatCallbacks) ui.Element {
	tok := components.Tokens()
	if cb.OnInsertAsterML != nil {
		store.OnInsertAsterML = cb.OnInsertAsterML
	}
	mdOpts := &markdown.Options{
		Reveal: &markdown.Reveal{Unit: markdown.ByWord},
	}
	mobile := store.MobilePreview.Get()
	debugOn := store.DebugMode != nil && store.DebugMode.Get()

	return ui.Column().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Background(tok.Canvas),
	).Children(func() {
		ui.Show(func() bool { return len(store.Sessions.Get()) > 0 || cb.OnNewSession != nil }, func() {
			renderSessionStrip(tok, store, cb)
		})
		ui.Show(func() bool { return len(store.Ledger.Get()) > 0 }, func() {
			renderDesignLedgerStrip(tok, store)
		})
		ui.Column().Style(
			s.Width(s.Fill),
			s.Grow(1),
			s.MinHeight(0),
			s.Align(s.Center),
		).Children(func() {
			ui.Show(func() bool { return len(store.Turns.Get()) == 0 }, func() {
				renderWelcomeHeroZH(tok, defaultStarters, cb.StaticOrb, cb.OnSend)
			}, func() {
				sv := ui.ScrollView().Style(
					s.Width(s.Fill),
					s.Grow(1),
					s.MinHeight(0),
				).Children(func() {
					ui.Column().Style(
						s.Width(s.Fill),
						s.Align(s.Center),
						s.Padding(float32(tok.Spacing12), float32(tok.Spacing16), float32(tok.Spacing48)*1.5, float32(tok.Spacing16)),
					).Children(func() {
						ui.Column().Style(
							s.Width(s.Fill),
							s.MaxWidth(760),
							s.Gap(float32(tok.Spacing12)),
						).Children(func() {
							for _, turn := range store.Turns.Get() {
								t := turn
								if t.Mine {
									renderUserBubbleZH(tok, t.Text)
									continue
								}
								renderAssistantTurnZH(tok, t, agent.TurnOptions{
									TranscriptMode: store.Settings.Get().TranscriptMode,
									Markdown:       mdOpts,
									StaticOrb:      cb.StaticOrb,
									OnOpenCitation: cb.OnOpenCitation,
									OnApprove: func(sp agent.ApprovalSpec) {
										if cb.OnApprove != nil {
											cb.OnApprove(sp.InterruptID, true)
										}
										store.ClearApproval(sp.InterruptID)
									},
									OnDecline: func(sp agent.ApprovalSpec) {
										if cb.OnApprove != nil {
											cb.OnApprove(sp.InterruptID, false)
										}
										store.ClearApproval(sp.InterruptID)
									},
								}, debugOn, mobile)
							}
						})
					})
				})
				motion.EdgeFadeY(sv, false, true)
			})
		})

		ui.Column().Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Padding(float32(tok.Spacing4), float32(tok.Spacing16), float32(tok.Spacing8), float32(tok.Spacing16)),
		).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.MaxWidth(760)).Children(func() {
				renderComposer(tok, store, cb, mobile)
			})
		})
		components.HairlineDivider()
	})
}

func renderWelcomeHeroZH(tok tokens.Tokens, starters []agent.StarterPrompt, staticOrb bool, onSelect func(string)) {
	ui.Column().Style(
		s.Grow(1),
		s.Width(s.Fill),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Gap(float32(tok.Spacing16)),
		s.Padding(float32(tok.Spacing24)),
	).Children(func() {
		agent.AsterOrb(tok, agent.OrbOptions{
			Size:   56,
			State:  agent.OrbIdle,
			Static: staticOrb,
		})
		ui.Column().Style(
			s.Align(s.Center),
			s.Gap(float32(tok.Spacing4)),
		).Children(func() {
			ui.Text("AsterNous").Style(
				s.FontSize(float32(tok.TextPage)),
				s.FontWeight(s.Semibold),
				s.TextColor(tok.Text),
			)
			ui.Text("实验设计、精准配液与文献检索助手").Style(
				s.FontSize(float32(tok.TextBody)),
				s.TextColor(tok.TextMuted),
			)
		})
		if len(starters) > 0 {
			ui.Row().Style(
				s.MaxWidth(640),
				s.Wrap(true),
				s.Justify(s.Center),
				s.Gap(float32(tok.Spacing8)),
			).Children(func() {
				for _, st := range starters {
					item := st
					components.ButtonWith(item.Title, components.ButtonOptions{
						Variant: components.ButtonSecondary,
					}).Style(
						motion.TactilePress(),
						ui.Animate(&ui.Transition{Animation: motion.Effective(motion.Micro), Colors: true}),
						s.Radius(float32(tok.PillRadius)),
						s.Background(tok.Surface),
						s.BorderColor(tok.BorderSubtle),
						s.Hover(s.Background(tok.InfoBg), s.BorderColor(tok.InfoText.Alpha(0.4))),
						s.FocusVisible(s.BorderColor(tok.InfoText)),
					).OnClick(func() {
						if onSelect != nil {
							onSelect(item.Prompt)
						}
					})
				}
			})
		}
	})
}

func renderUserBubbleZH(tok tokens.Tokens, text *ui.Signal[string]) {
	ui.Row().Style(
		s.Width(s.Fill),
		s.Justify(s.End),
	).Children(func() {
		ui.Box().Style(
			s.Padding(float32(tok.Spacing8), float32(tok.Spacing16)),
			s.Radius(float32(tok.PanelRadius)),
			s.Background(tok.Elevated),
			s.BorderWidth(0),
			s.MaxWidth(520),
		).Children(func() {
			ui.Text(text).Selectable().Style(
				s.FontSize(float32(tok.TextBody)),
				s.TextColor(tok.Text),
			)
		})
	})
}

func renderAssistantTurnZH(tok tokens.Tokens, turn *agent.TurnModel, opts agent.TurnOptions, debugOn, mobile bool) {
	mode := opts.TranscriptMode
	if mode == "" {
		mode = agent.TranscriptDetailed
	}
	mdOpts := opts.Markdown
	if mdOpts == nil {
		mdOpts = &markdown.Options{}
	}
	orbPadTop := float32(tok.Spacing4) * 0.5
	ui.Row().Style(
		s.Width(s.Fill),
		s.MaxWidth(760),
		s.Align(s.Start),
		s.Gap(float32(tok.Spacing12)),
	).Children(func() {
		ui.Box().Style(s.Padding(orbPadTop, 0, 0, 0), s.NoShrink(true)).Children(func() {
			agent.AsterOrb(tok, agent.OrbOptions{
				Size:   24,
				State:  turn.OrbState(),
				Static: opts.StaticOrb,
			})
		})

		ui.Column().Style(
			s.Grow(1),
			s.MinWidth(0),
			s.Gap(float32(tok.Spacing8)),
		).Children(func() {
			hasTrace := ui.NewMemo(func() bool {
				return strings.TrimSpace(turn.Thinking.Get()) != "" || len(turn.Activities.Get()) > 0
			})
			ui.Show(hasTrace, func() {
				renderToolDisclosureZH(tok, turn.Thinking, turn.Activities, turn.Expanded, mode, debugOn)
			})

			hasText := ui.NewMemo(func() bool {
				return turn.Text.Get() != "" || !turn.Done.Get()
			})
			ui.Show(hasText, func() {
				markdown.Stream(turn.Text, turn.Done, mdOpts)
			})

			if turn.Parts != nil {
				hasParts := ui.NewMemo(func() bool {
					return len(turn.Parts.Get()) > 0
				})
				ui.Show(hasParts, func() {
					ui.Dynamic(func() {
						renderTurnPartsZH(tok, turn.Parts.Get())
					})
				})
			}

			if turn.EmbedView != nil {
				turn.EmbedView()
			}

			hasCites := ui.NewMemo(func() bool {
				return len(turn.Citations.Get()) > 0
			})
			ui.Show(hasCites, func() {
				agent.CitationBar(tok, turn.Citations.Get(), opts.OnOpenCitation)
			})

			hasErr := ui.NewMemo(func() bool {
				return strings.TrimSpace(turn.Error.Get()) != ""
			})
			ui.Show(hasErr, func() {
				ui.Box().Style(
					s.Width(s.Fill),
					s.Background(tok.DangerBg),
					s.BorderWidth(0),
					s.Radius(float32(tok.ControlRadius)),
					s.Padding(float32(tok.Spacing8), float32(tok.Spacing12)),
				).Children(func() {
					ui.Text(turn.Error).Selectable().Style(
						s.FontSize(float32(tok.TextMeta)),
						s.TextColor(tok.DangerText),
					)
				})
			})

			hasApproval := ui.NewMemo(func() bool {
				return turn.Approval.Get() != nil
			})
			ui.Show(hasApproval, func() {
				if spec := turn.Approval.Get(); spec != nil {
					sp := *spec
					renderApprovalCardZH(tok, sp, mobile, func() {
						if opts.OnApprove != nil {
							opts.OnApprove(sp)
						}
					}, func() {
						if opts.OnDecline != nil {
							opts.OnDecline(sp)
						}
					})
				}
			})
		})
	})
}

func renderTurnPartsZH(tok tokens.Tokens, parts []agent.TurnPart) {
	var small []agent.TurnPart
	flushSmall := func() {
		if len(small) == 0 {
			return
		}
		group := slices.Clone(small)
		small = small[:0]
		ui.Row().Style(
			s.Width(s.Fill),
			s.Wrap(true),
			s.Gap(float32(tok.Spacing8)),
		).Children(func() {
			for _, p := range group {
				if p.Render != nil {
					p.Render()
				}
			}
		})
	}
	for _, p := range parts {
		if p.Size == "small" {
			small = append(small, p)
			continue
		}
		flushSmall()
		if p.Render != nil {
			p.Render()
		}
	}
	flushSmall()
}

func humanToolLabelZH(toolName string, debugOn bool) string {
	var zh string
	switch strings.TrimSpace(strings.ToLower(toolName)) {
	case "read":
		zh = "读取文档与检索"
	case "calc":
		zh = "科学量纲计算"
	case "edit":
		zh = "实验方案编辑"
	case "viz":
		zh = "可视化场景"
	case "calculate_seeding":
		zh = "细胞计数与接种试算"
	case "prepare_solution":
		zh = "工作液配制试算"
	case "serial_dilution":
		zh = "系列稀释计算"
	case "fit_standard_curve":
		zh = "标准曲线拟合"
	case "analyze_readout":
		zh = "孔板与读数分析"
	case "insert_component":
		zh = "插入实验模块"
	case "create_plate":
		zh = "创建孔板布局"
	case "inspect_object":
		zh = "检视实验对象"
	case "observe_workspace":
		zh = "阅读当前工作区"
	case "discover_capabilities":
		zh = "查找实验工具"
	case "lab.check":
		zh = "实验完整性核查"
	default:
		zh = toolName
	}
	if debugOn && toolName != "" && zh != toolName {
		return zh + " (" + toolName + ")"
	}
	return zh
}

func renderToolDisclosureZH(
	tok tokens.Tokens,
	thinking *ui.Signal[string],
	activities *ui.Signal[[]agent.ActivityItem],
	expanded *ui.Signal[bool],
	mode agent.TranscriptViewMode,
	debugOn bool,
) {
	if mode == agent.TranscriptCompact {
		return
	}
	ui.Column().Style(
		s.Width(s.Fill),
		s.NoShrink(true),
		s.Gap(float32(tok.Spacing4)),
	).Children(func() {
		acts := activities.Get()
		var totalMs int64
		running := 0
		failed := 0
		for _, a := range acts {
			totalMs += a.DurationMs
			if a.Status == agent.StatusRunning {
				running++
			} else if a.Status == agent.StatusFailed {
				failed++
			}
		}

		headerLabel := "推理过程"
		if len(acts) > 0 {
			lastLabel := humanToolLabelZH(acts[len(acts)-1].ToolName, false)
			switch {
			case running > 0:
				headerLabel = fmt.Sprintf("正在执行 · %s（共 %d 步）", lastLabel, len(acts))
			case failed > 0:
				headerLabel = fmt.Sprintf("执行完成 · %d 项异常 · 共 %d 步", failed, len(acts))
			case totalMs > 0:
				headerLabel = fmt.Sprintf("已完成 · %s等 %d 步 (%d ms)", lastLabel, len(acts), totalMs)
			default:
				headerLabel = fmt.Sprintf("已完成 · %s等 %d 步", lastLabel, len(acts))
			}
		}

		co := ui.CollapsibleBase(expanded)
		co.Trigger.Label(headerLabel).Style(
			motion.TactilePress(),
			ui.Animate(&ui.Transition{Animation: motion.Effective(motion.Micro), Colors: true}),
			s.Direction(s.Horizontal),
			s.Align(s.Center),
			s.AlignSelf(s.Start),
			s.Gap(float32(tok.Spacing8)),
			s.Padding(float32(tok.Spacing4), float32(tok.Spacing12)),
			s.Radius(float32(tok.PillRadius)),
			s.Background(tok.Elevated),
			s.BorderWidth(0),
			s.Hover(s.Background(tok.SelectedRow)),
			s.FocusVisible(s.BorderWidth(1), s.BorderColor(tok.InfoText)),
			s.Cursor(s.CursorPointer),
		).Children(func() {
			icon := lucide.Sparkles()
			iconCol := tok.InfoText
			if running > 0 {
				icon = lucide.Loader()
			} else if failed > 0 {
				icon = lucide.CircleAlert()
				iconCol = tok.Danger
			}
			components.IconBoxSized(icon, tok.IconSm, iconCol)
			ui.Text(headerLabel).Style(
				s.FontSize(float32(tok.TextMeta)),
				s.FontWeight(s.Medium),
				s.FontFeatures("tnum"),
				s.TextColor(tok.TextMuted),
				s.SingleLine(true),
			)
			chev := lucide.ChevronRight()
			if expanded.Get() {
				chev = lucide.ChevronDown()
			}
			components.IconBoxSized(chev, tok.IconSm, tok.TextMuted)
		})

		ui.Show(expanded, func() {
			ui.Row().Style(
				motion.AccordionTransition(),
				s.Width(s.Fill),
				s.Padding(float32(tok.Spacing4), 0, float32(tok.Spacing4), float32(tok.Spacing8)),
				s.Gap(float32(tok.Spacing12)),
			).Children(func() {
				ui.Box().Style(
					s.Width(2),
					s.Background(tok.HairlineDivider),
					s.Radius(float32(tok.PillRadius)),
				)
				ui.Column().Style(
					s.Grow(1),
					s.Gap(float32(tok.Spacing4)),
				).Children(func() {
					th := strings.TrimSpace(thinking.Get())
					if th != "" && (mode == agent.TranscriptDetailed || mode == agent.TranscriptVerbose) {
						ui.Text(th).Selectable().Style(
							s.FontSize(float32(tok.TextMeta)),
							s.TextColor(tok.TextMuted),
						)
					}
					for _, act := range acts {
						renderTimelineRowZH(tok, act, mode == agent.TranscriptVerbose, debugOn)
					}
				})
			})
		})
	})
}

func renderTimelineRowZH(tok tokens.Tokens, act agent.ActivityItem, showOutput, debugOn bool) {
	rowPadY := float32(tok.Spacing4) * 0.5
	ui.Column().Style(
		s.Width(s.Fill),
		s.Padding(rowPadY, 0),
		s.Gap(2),
	).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(float32(tok.Spacing8)),
		).Children(func() {
			ui.Row().Style(
				s.Align(s.Center),
				s.Gap(float32(tok.Spacing8)),
				s.Grow(1),
				s.MinWidth(0),
			).Children(func() {
				icon, col := activityIconZH(tok, act.Status)
				components.IconBoxSized(icon, tok.IconSm, col)
				label := humanToolLabelZH(act.ToolName, debugOn)
				if act.Action != "" {
					label = act.Action
				}
				ui.Text(label).Style(
					s.FontSize(float32(tok.TextMeta)),
					s.FontWeight(s.Medium),
					s.TextColor(tok.Text),
					s.SingleLine(true),
				)
				if act.Detail != "" {
					ui.Text(act.Detail).Style(
						s.FontSize(float32(tok.TextMeta)),
						s.TextColor(tok.TextMuted),
						s.SingleLine(true),
						s.Ellipsis("…"),
					)
				}
			})
			if act.DurationMs > 0 {
				ui.Text(fmt.Sprintf("%d ms", act.DurationMs)).Style(
					s.FontSize(float32(tok.TextMeta)),
					s.FontFeatures("tnum"),
					s.TextColor(tok.TextPlaceholder),
					s.SingleLine(true),
				)
			}
		})
		if act.Error != "" {
			ui.Text(act.Error).Selectable().Style(
				s.FontSize(float32(tok.TextMeta)),
				s.TextColor(tok.DangerText),
			)
		} else if showOutput && strings.TrimSpace(act.Output) != "" {
			ui.Box().Style(
				s.Width(s.Fill),
				s.Background(tok.CodeBg),
				s.Radius(float32(tok.ControlRadius)),
				s.Padding(float32(tok.Spacing8)),
			).Children(func() {
				ui.Text(act.Output).Selectable().Style(
					s.FontSize(float32(tok.TextMeta)),
					s.TextColor(tok.TextMuted),
				)
			})
		}
	})
}

func activityIconZH(tok tokens.Tokens, st agent.ActivityStatus) (*ui.SVG, s.Color) {
	switch st {
	case agent.StatusRunning:
		return lucide.Loader(), tok.InfoText
	case agent.StatusCompleted:
		return lucide.Check(), tok.Success
	case agent.StatusFailed:
		return lucide.CircleAlert(), tok.Danger
	case agent.StatusWaiting:
		return lucide.Clock(), tok.InfoText
	default:
		return lucide.Circle(), tok.TextMuted
	}
}

func renderApprovalCardZH(tok tokens.Tokens, spec agent.ApprovalSpec, mobile bool, onApprove, onDecline func()) {
	shortHash := spec.ExpectedHash
	if len(shortHash) > 8 {
		shortHash = shortHash[:8]
	}
	touchH := float32(tok.ButtonHeight)
	if mobile && float32(tok.Spacing48)-float32(tok.Spacing4) > touchH {
		touchH = float32(tok.Spacing48) - float32(tok.Spacing4)
	}
	ui.Column().Style(
		craft.ElevationStyle(tok, craft.LevelCard),
		s.Width(s.Fill),
		s.NoShrink(true),
		s.Padding(float32(tok.Spacing12)),
		s.Gap(float32(tok.Spacing8)),
	).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(float32(tok.Spacing8)),
		).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(float32(tok.Spacing8)), s.Grow(1), s.MinWidth(0)).Children(func() {
				components.IconBoxSized(lucide.FileDiff(), tok.IconSm, tok.InfoText)
				ui.Text("文档修改确认").Style(
					s.FontSize(float32(tok.TextBody)),
					s.FontWeight(s.Semibold),
					s.TextColor(tok.Text),
					s.SingleLine(true),
				)
				if spec.URI != "" {
					ui.Text(spec.URI).Style(
						s.FontSize(float32(tok.TextMeta)),
						s.TextColor(tok.TextMuted),
						s.SingleLine(true),
						s.Ellipsis("…"),
					)
				}
			})
			if shortHash != "" {
				components.Badge(shortHash, components.BadgeNeutral)
			}
		})

		if spec.ModeLab {
			ui.Row().Style(
				s.Width(s.Fill),
				s.Align(s.Center),
				s.Gap(float32(tok.Spacing8)),
				s.Padding(float32(tok.Spacing8), float32(tok.Spacing12)),
				s.Background(tok.InfoBg),
				s.BorderWidth(0),
				s.Radius(tok.InnerPanelRadius(tok.Spacing4)),
			).Children(func() {
				components.IconBoxSized(lucide.ShieldAlert(), tok.IconSm, tok.InfoText)
				ui.Text("实验执行中，方案已锁定只读").Style(
					s.FontSize(float32(tok.TextMeta)),
					s.TextColor(tok.InfoText),
				)
			})
		}

		if strings.TrimSpace(spec.DiffPreview) != "" {
			renderSemanticDiffZH(tok, spec.DiffPreview)
		}

		ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(tok.HairlineDivider))

		ui.Row().Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Justify(s.End),
			s.Gap(float32(tok.Spacing8)),
		).Children(func() {
			components.ButtonWith("拒绝", components.ButtonOptions{
				Variant: components.ButtonGhost,
			}).Style(s.MinHeight(touchH)).OnClick(onDecline)
			btn := components.ButtonWith("批准写入", components.ButtonOptions{
				Variant: components.ButtonPrimary,
			}).Style(s.MinHeight(touchH), s.FocusVisible(s.BorderColor(tok.InfoText))).OnClick(onApprove)
			if spec.ModeLab {
				btn.Disabled(true)
			}
		})
	})
}

func renderSemanticDiffZH(tok tokens.Tokens, diff string) {
	lines := strings.Split(strings.TrimRight(diff, "\r\n"), "\n")
	half := tok.Spacing4 / 2
	diffPadY := float32(tok.Spacing4) * 0.25
	diffRad := tok.InnerControlRadius(half)

	ui.Column().Style(
		s.Width(s.Fill),
		s.Background(tok.CodeBg),
		s.Radius(tok.InnerPanelRadius(tok.Spacing4)),
		s.BorderWidth(1),
		s.BorderColor(tok.BorderSubtle),
		s.Padding(float32(tok.Spacing8)),
		s.Gap(2),
	).Children(func() {
		for _, ln := range lines {
			bg := s.Transparent
			fg := tok.TextMuted
			switch {
			case strings.HasPrefix(ln, "+") && !strings.HasPrefix(ln, "+++"):
				bg = tok.SuccessBg
				fg = tok.SuccessText
			case strings.HasPrefix(ln, "-") && !strings.HasPrefix(ln, "---"):
				bg = tok.DangerBg
				fg = tok.DangerText
			case strings.HasPrefix(ln, "@@"):
				fg = tok.Accent
			}
			ui.Box().Style(
				s.Width(s.Fill),
				s.Background(bg),
				s.Radius(diffRad),
				s.Padding(diffPadY, float32(tok.Spacing8)),
			).Children(func() {
				ui.Text(ln).Selectable().Style(
					s.FontSize(float32(tok.TextMeta)),
					s.TextColor(fg),
				)
			})
		}
	})
}

func renderSessionStrip(tok tokens.Tokens, store *ChatStore, cb ChatCallbacks) {
	sessions := store.Sessions.Get()
	activeID := store.ActiveSessionID.Get()
	ui.Row().Style(
		s.Width(s.Fill),
		s.Padding(float32(tok.Spacing8), float32(tok.Spacing16)),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.Gap(float32(tok.Spacing8)),
	).Children(func() {
		ui.Row().Style(
			s.Align(s.Center),
			s.Gap(float32(tok.Spacing4)),
			s.Wrap(true),
		).Children(func() {
			for _, sm := range sessions {
				sess := sm
				active := sess.ID == activeID
				fg := tok.TextMuted
				fw := s.Medium
				if active {
					fg = tok.InfoText
					fw = s.Semibold
				}
				btn := ui.ButtonBase().
					Key("asternous-session:"+sess.ID).
					Label("会话 " + sess.Title).
					Style(
						motion.TactilePress(),
						ui.Animate(&ui.Transition{Animation: motion.Effective(motion.Micro), Colors: true}),
						s.Position(s.Relative),
						s.Padding(float32(tok.Spacing4), float32(tok.Spacing8)),
						s.Radius(float32(tok.PillRadius)),
						s.Background(s.Transparent),
						s.BorderWidth(0),
						s.Hover(s.Background(tok.GhostHover)),
						s.Cursor(s.CursorPointer),
					).
					Children(func() {
						ui.Box().IgnoreInput(true).Style(
							s.Position(s.Absolute),
							s.Top(0), s.Right(0), s.Bottom(0), s.Left(0),
						).Children(func() {
							ui.Show(func() bool { return active }, func() {
								ui.Box().IgnoreInput(true).Style(
									s.Position(s.Absolute),
									s.Top(0), s.Right(0), s.Bottom(0), s.Left(0),
									s.Radius(float32(tok.PillRadius)),
									s.Background(tok.InfoBg),
									motion.SharedPillTransition("asternous-session-pill"),
								)
							})
						})
						ui.Text(sess.Title).Style(
							s.FontSize(float32(tok.TextMeta)),
							s.FontWeight(fw),
							s.TextColor(fg),
							s.SingleLine(true),
						)
					})
				btn.OnClick(func() {
					store.SwitchSession(sess.ID)
					if cb.OnSwitchSession != nil {
						cb.OnSwitchSession(sess.ID)
					}
				})
			}
		})

		components.ButtonWith("+ 新建会话", components.ButtonOptions{
			Variant: components.ButtonGhost,
		}).OnClick(func() {
			if cb.OnNewSession != nil {
				cb.OnNewSession()
				return
			}
			store.NewSession("", "")
		})
	})
	components.HairlineDivider()
}

type ledgerKindSpec struct {
	kind  asternous.InfoStateKind
	label string
}

var ledgerStripKinds = []ledgerKindSpec{
	{asternous.StateConfirmedFact, "已确认事实"},
	{asternous.StateUserConstraint, "研究约束"},
	{asternous.StateConfirmedDecision, "已定方案"},
	{asternous.StateEvidenceRef, "文献证据"},
	{asternous.StateCandidateOption, "候选方案"},
	{asternous.StateOpenQuestion, "待决问题"},
}

func ledgerPillColors(tok tokens.Tokens, kind asternous.InfoStateKind) (s.Color, s.Color) {
	switch kind {
	case asternous.StateConfirmedFact:
		return tok.NeutralBg, tok.NeutralText
	case asternous.StateUserConstraint:
		return tok.Elevated, tok.Text
	case asternous.StateConfirmedDecision:
		return tok.SuccessBg, tok.SuccessText
	case asternous.StateEvidenceRef:
		return tok.InfoBg, tok.InfoText
	case asternous.StateCandidateOption:
		return tok.SelectedRow, tok.Text
	case asternous.StateOpenQuestion:
		return tok.ElementBg, tok.TextMuted
	default:
		return tok.ElementBg, tok.TextMuted
	}
}

func renderDesignLedgerStrip(tok tokens.Tokens, store *ChatStore) {
	entries := store.Ledger.Get()
	expanded := store.LedgerExpanded.Get()

	counts := make(map[asternous.InfoStateKind]int, len(ledgerStripKinds))
	for _, e := range entries {
		counts[e.Kind]++
	}
	parts := make([]string, 0, len(ledgerStripKinds))
	for _, spec := range ledgerStripKinds {
		if n := counts[spec.kind]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d 项%s", n, spec.label))
		}
	}
	summaryText := strings.Join(parts, " · ")
	if summaryText == "" {
		summaryText = fmt.Sprintf("%d 条记录", len(entries))
	}

	toggleLabel := "展开"
	if expanded {
		toggleLabel = "收起"
	}

	ui.Column().Style(
		s.Width(s.Fill),
		s.Padding(float32(tok.Spacing4), float32(tok.Spacing16)),
		s.Background(tok.Surface),
		s.Gap(float32(tok.Spacing4)),
	).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(float32(tok.Spacing8)),
		).Children(func() {
			ui.Row().Style(
				s.Align(s.Center),
				s.Gap(float32(tok.Spacing8)),
			).Children(func() {
				ui.Text("本次设计摘要").Style(
					s.FontSize(float32(tok.TextMeta)),
					s.FontWeight(s.Semibold),
					s.TextColor(tok.Text),
					s.SingleLine(true),
				)
				ui.Text(summaryText).Style(
					s.FontSize(float32(tok.TextMeta)),
					s.FontFeatures("tnum"),
					s.TextColor(tok.TextMuted),
					s.SingleLine(true),
				)
			})
			components.ButtonWith(toggleLabel, components.ButtonOptions{
				Variant: components.ButtonGhost,
			}).OnClick(func() {
				store.LedgerExpanded.Set(!expanded)
			})
		})

		ui.Show(func() bool { return expanded }, func() {
			ui.Row().Style(
				motion.AccordionTransition(),
				s.Width(s.Fill),
				s.Wrap(true),
				s.Gap(float32(tok.Spacing4)),
			).Children(func() {
				for _, spec := range ledgerStripKinds {
					for _, item := range entries {
						if item.Kind != spec.kind {
							continue
						}
						entry := item
						bg, fg := ledgerPillColors(tok, entry.Kind)
						pillText := fmt.Sprintf("%s：%s", spec.label, entry.Summary)
						if entry.Kind == asternous.StateCandidateOption {
							btn := ui.ButtonBase().
								Label("采纳 " + entry.Summary).
								Style(
									motion.TactilePress(),
									ui.Animate(&ui.Transition{Animation: motion.Effective(motion.Micro), Colors: true}),
									s.Padding(float32(tok.Spacing4), float32(tok.Spacing8)),
									s.Radius(float32(tok.PillRadius)),
									s.Background(bg),
									s.BorderWidth(0),
									s.Hover(s.Background(tok.ElementHover)),
									s.Cursor(s.CursorPointer),
								).
								Children(func() {
									ui.Text(pillText).Style(
										s.FontSize(float32(tok.TextMeta)),
										s.FontWeight(s.Medium),
										s.TextColor(fg),
										s.SingleLine(true),
									)
								})
							btn.OnClick(func() {
								if store.OnUpsertLedger == nil {
									return
								}
								promoted := entry
								promoted.Kind = asternous.StateConfirmedDecision
								_ = store.OnUpsertLedger(promoted)
							})
							continue
						}
						ui.Row().Style(
							s.Padding(float32(tok.Spacing4), float32(tok.Spacing8)),
							s.Radius(float32(tok.PillRadius)),
							s.Background(bg),
							s.BorderWidth(0),
						).Children(func() {
							ui.Text(pillText).Style(
								s.FontSize(float32(tok.TextMeta)),
								s.TextColor(fg),
								s.SingleLine(true),
							)
						})
					}
				}
			})
		})
		components.HairlineDivider()
	})
}
