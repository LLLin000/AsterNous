package ui

import (
	"fmt"
	"slices"
	"strings"

	"github.com/LLLin000/AsterUI/agent"
	"github.com/LLLin000/AsterUI/components"
	"github.com/LLLin000/AsterUI/craft"
	"github.com/LLLin000/AsterUI/geo"
	"github.com/LLLin000/AsterUI/icons/lucide"
	"github.com/LLLin000/AsterUI/motion"
	"github.com/LLLin000/AsterUI/tokens"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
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
		Reveal:         &markdown.Reveal{Unit: markdown.ByWord},
		ShareSelection: true,
	}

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
			s.Position(s.Relative),
			s.Width(s.Fill),
			s.Grow(1),
			s.MinHeight(0),
			s.Align(s.Center),
		).Children(func() {
			ui.Show(func() bool { return len(store.Turns.Get()) == 0 }, func() {
				renderWelcomeHeroZH(tok, defaultStarters, cb.StaticOrb, cb.OnSend)
			}, func() {
				ui.Column().Style(
					s.Position(s.Relative),
					s.Width(s.Fill),
					s.Grow(1),
					s.MinHeight(0),
					s.Align(s.Center),
				).Children(func() {
					list := ui.List(store.Turns, func(t *agent.TurnModel) string {
						if t == nil {
							return ""
						}
						return t.ID
					}, func(t *agent.TurnModel, _ ui.ListRow) {
						if t == nil {
							return
						}
						ui.Column().Style(
							s.Width(s.Fill),
							s.Align(s.Center),
						).Children(func() {
							ui.Column().Style(
								s.Width(s.Fill),
								s.MaxWidth(760),
							).Children(func() {
								if t.Mine {
									renderUserBubbleZH(tok, t.Text)
									return
								}
								renderAssistantTurnZH(tok, t, store, agent.TurnOptions{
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
								})
							})
						})
					}).
						FollowEnd().
						FollowAnimation(ui.Smooth).
						RowStyle(s.Of(s.Radius(0), s.Background(s.Transparent))).
						Style(
							s.Width(s.Fill),
							s.Height(s.Fill),
							s.Padding(float32(tok.Spacing12), float32(tok.Spacing16), float32(tok.Spacing48), float32(tok.Spacing16)),
							s.Gap(float32(tok.Spacing12)),
						)
					list.Element.Selectable().CopyData(markdown.CopyData)
					motion.EdgeFadeY(list.Element, false, true)

					ui.Show(func() bool {
						return !list.AtEnd() && len(store.Turns.Get()) > 0
					}, func() {
						ui.ButtonBase().
							Label("跳至最新").
							Style(
								motion.TactilePress(),
								ui.Animate(&ui.Transition{Animation: motion.Snappy, Opacity: true, Pose: true, Colors: true}),
								craft.ElevationStyle(tok, craft.LevelFloating),
								s.Position(s.Absolute),
								s.Bottom(float32(tok.Spacing12)),
								s.AlignSelf(s.Center),
								s.ZIndex(20),
								s.Direction(s.Horizontal),
								s.Align(s.Center),
								s.Justify(s.Center),
								s.Gap(float32(tok.Spacing4)),
								s.Padding(float32(tok.Spacing4), float32(tok.Spacing12)),
								s.MinHeight(float32(tok.Spacing32)),
								s.Radius(float32(tok.PillRadius)),
								s.Background(tok.Surface),
								s.BorderWidth(1),
								s.BorderColor(tok.BorderSubtle),
								s.Hover(s.Background(tok.Elevated), s.BorderColor(tok.BorderStrong)),
								s.FocusVisible(s.BorderColor(tok.InfoText)),
								s.Cursor(s.CursorPointer),
							).
							Children(func() {
								ui.Text("跳至最新 ↓").Style(
									s.FontSize(float32(tok.TextMeta)),
									s.FontWeight(s.Medium),
									s.TextColor(tok.Text),
									s.SingleLine(true),
								)
							}).
							OnClick(func() {
								list.ScrollToEnd()
							})
					})
				})
			})
		})

		ui.Column().Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Padding(float32(tok.Spacing4), float32(tok.Spacing16), float32(tok.Spacing8), float32(tok.Spacing16)),
		).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.MaxWidth(760)).Children(func() {
				renderComposer(tok, store, cb, store.MobilePreview)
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
				s.FontSize(float32(tok.TextSection)),
				s.FontWeight(s.Semibold),
				s.TextColor(tok.Text),
			)
			ui.Text("实验设计 · 配液 · 文献检索").Style(
				s.FontSize(float32(tok.TextMeta)),
				s.TextColor(tok.TextMuted),
			)
		})
		if len(starters) > 0 {
			ui.Column().Style(
				s.Width(s.Fill),
				s.MaxWidth(360),
				s.Gap(0),
			).Children(func() {
				for i, st := range starters {
					if i > 0 {
						components.HairlineDivider()
					}
					item := st
					ui.ButtonBase().
						Label(item.Title).
						Style(
							motion.TactilePress(),
							ui.Animate(&ui.Transition{Animation: motion.Effective(motion.Micro), Colors: true}),
							s.Width(s.Fill),
							s.Direction(s.Horizontal),
							s.Align(s.Center),
							s.Justify(s.SpaceBetween),
							s.Gap(float32(tok.Spacing12)),
							s.Padding(float32(tok.Spacing8), float32(tok.Spacing12)),
							s.Radius(float32(tok.ControlRadius)),
							s.Background(s.Transparent),
							s.BorderWidth(0),
							s.Hover(s.Background(tok.Fill1)),
							s.FocusVisible(s.BorderWidth(1), s.BorderColor(tok.InfoText)),
							s.Cursor(s.CursorPointer),
						).
						Children(func() {
							ui.Text(item.Title).Style(
								s.FontSize(float32(tok.TextData)),
								s.FontWeight(s.Medium),
								s.TextColor(tok.Text),
								s.SingleLine(true),
							)
							ui.Text("→").Style(
								s.FontSize(float32(tok.TextMeta)),
								s.TextColor(tok.TextMuted),
								s.NoShrink(true),
							)
						}).
						OnClick(func() {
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
			ui.Text(text).Style(
				s.FontSize(float32(tok.TextBody)),
				s.TextColor(tok.Text),
			)
		})
	})
}

func renderAssistantTurnZH(tok tokens.Tokens, turn *agent.TurnModel, store *ChatStore, opts agent.TurnOptions) {
	mdOpts := opts.Markdown
	if mdOpts == nil {
		mdOpts = &markdown.Options{ShareSelection: true}
	}
	orbPadTop := float32(tok.Spacing4) * 0.5
	ui.Row().Style(
		s.Width(s.Fill),
		s.MaxWidth(760),
		s.Align(s.Start),
		s.Gap(float32(tok.Spacing12)),
	).Children(func() {
		ui.Box().Style(s.Padding(orbPadTop, 0, 0, 0), s.NoShrink(true)).Children(func() {
			ui.DynamicOn(turn.OrbState, func(st agent.OrbState) {
				agent.AsterOrb(tok, agent.OrbOptions{
					Size:   24,
					State:  st,
					Static: opts.StaticOrb,
				})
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
				renderToolDisclosureZH(tok, turn.Thinking, turn.Activities, turn.Expanded, store)
			})

			hasText := ui.NewMemo(func() bool {
				return turn.Text.Get() != "" || !turn.Done.Get()
			})
			var md *markdown.ViewElement
			ui.Show(hasText, func() {
				md = markdown.Stream(turn.Text, turn.Done, mdOpts)
				ui.OnCleanup(func() { md = nil })
			})

			isRevealed := ui.NewMemo(func() bool {
				if !turn.Done.Get() {
					return false
				}
				if !hasText.Get() {
					return true
				}
				if md != nil {
					return md.Revealed().Get()
				}
				return true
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
				return isRevealed.Get() && len(turn.Citations.Get()) > 0
			})
			ui.Show(hasCites, func() {
				ui.Box().Style(
					s.Width(s.Fill),
					ui.Animate(&ui.Transition{Animation: motion.Snappy, Opacity: true, Pose: true}),
				).Children(func() {
					ui.Dynamic(func() {
						if cites := turn.Citations.Get(); len(cites) > 0 {
							agent.CitationBar(tok, cites, opts.OnOpenCitation)
						}
					})
				})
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
					ui.Text(turn.Error).Style(
						s.FontSize(float32(tok.TextMeta)),
						s.TextColor(tok.DangerText),
					)
				})
			})

			hasApproval := ui.NewMemo(func() bool {
				return isRevealed.Get() && turn.Approval.Get() != nil
			})
			ui.Show(hasApproval, func() {
				ui.Dynamic(func() {
					if spec := turn.Approval.Get(); spec != nil {
						sp := *spec
						renderApprovalCardZH(tok, sp, store.MobilePreview, func() {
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
	case "delegate":
		zh = "文献与审计子代理"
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
	store *ChatStore,
) {
	transcriptMode := func() agent.TranscriptViewMode {
		m := store.Settings.Get().TranscriptMode
		if m == "" {
			return agent.TranscriptDetailed
		}
		return m
	}
	showDisclosure := ui.NewMemo(func() bool {
		return transcriptMode() != agent.TranscriptCompact
	})
	ui.Show(showDisclosure, func() {
		headerLabel := func() string {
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
			if len(acts) == 0 {
				return "推理过程"
			}
			lastLabel := humanToolLabelZH(acts[len(acts)-1].ToolName, false)
			switch {
			case running > 0:
				return fmt.Sprintf("正在执行 · %s（共 %d 步）", lastLabel, len(acts))
			case failed > 0:
				return fmt.Sprintf("执行完成 · %d 项异常 · 共 %d 步", failed, len(acts))
			case totalMs > 0:
				return fmt.Sprintf("已完成 · %s等 %d 步 (%d ms)", lastLabel, len(acts), totalMs)
			default:
				return fmt.Sprintf("已完成 · %s等 %d 步", lastLabel, len(acts))
			}
		}

		headerIconKind := func() int {
			acts := activities.Get()
			running, failed := 0, 0
			for _, a := range acts {
				if a.Status == agent.StatusRunning {
					running++
				} else if a.Status == agent.StatusFailed {
					failed++
				}
			}
			if running > 0 {
				return 1
			}
			if failed > 0 {
				return 2
			}
			return 0
		}

		ui.Column().Style(
			s.Width(s.Fill),
			s.NoShrink(true),
			s.Gap(float32(tok.Spacing4)),
		).Children(func() {
			co := ui.CollapsibleBase(expanded)
			co.Trigger.Label(headerLabel).Style(
				motion.TactilePress(),
				ui.Animate(&ui.Transition{Animation: motion.Effective(motion.Micro), Colors: true}),
				s.Direction(s.Horizontal),
				s.Align(s.Center),
				s.AlignSelf(s.Start),
				s.Gap(float32(tok.Spacing8)),
				s.Padding(float32(tok.Spacing4), float32(tok.Spacing8)),
				s.Radius(float32(tok.ControlRadius)),
				s.Background(s.Transparent),
				s.BorderWidth(0),
				s.Hover(s.Background(tok.GhostHover)),
				s.FocusVisible(s.BorderWidth(1), s.BorderColor(tok.InfoText)),
				s.Cursor(s.CursorPointer),
			).Children(func() {
				ui.Show(expanded, func() {
					components.IconBoxSized(lucide.ChevronDown(), tok.IconSm, tok.TextMuted)
				}, func() {
					components.IconBoxSized(lucide.ChevronRight(), tok.IconSm, tok.TextMuted)
				})
				ui.DynamicOn(headerIconKind, func(kind int) {
					switch kind {
					case 1:
						geo.ProgressRing(
							tok,
							0.65,
							geo.WithProgressStyle(geo.StyleRing),
							geo.WithProgressSize(float32(tok.Spacing12)),
							geo.WithProgressColor(tok.InfoText),
							geo.WithProgressLabel("正在执行"),
						)
					case 2:
						geo.StatusGlyph(tok, geo.StatusDanger, geo.WithStatusSize(float32(tok.Spacing12)), geo.WithStatusLabel("执行异常"))
					default:
						geo.StatusGlyph(tok, geo.StatusDone, geo.WithSignalDone(), geo.WithStatusSize(float32(tok.Spacing12)), geo.WithStatusLabel("已完成"))
					}
				})
				ui.Text(headerLabel).Style(
					s.FontSize(float32(tok.TextMeta)),
					s.FontWeight(s.Medium),
					s.FontFeatures("tnum"),
					s.TextColor(tok.TextMuted),
					s.SingleLine(true),
				)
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
						showThinking := ui.NewMemo(func() bool {
							m := transcriptMode()
							return strings.TrimSpace(thinking.Get()) != "" && (m == agent.TranscriptDetailed || m == agent.TranscriptVerbose)
						})
						ui.Show(showThinking, func() {
							ui.Text(func() string { return strings.TrimSpace(thinking.Get()) }).Style(
								s.FontSize(float32(tok.TextMeta)),
								s.TextColor(tok.TextMuted),
							)
						})
						ui.Dynamic(func() {
							verbose := transcriptMode() == agent.TranscriptVerbose
							dbg := store.DebugMode != nil && store.DebugMode.Get()
							for _, act := range activities.Get() {
								renderTimelineRowZH(tok, act, verbose, dbg)
							}
						})
					})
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
				renderActivityGlyphZH(tok, act.Status)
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

func renderActivityGlyphZH(tok tokens.Tokens, st agent.ActivityStatus) {
	boxSz := float32(tok.IconSm)
	switch st {
	case agent.StatusRunning:
		ui.Box().Style(s.Width(boxSz), s.Height(boxSz), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
			geo.ProgressRing(
				tok,
				0.65,
				geo.WithProgressStyle(geo.StyleRing),
				geo.WithProgressSize(float32(tok.Spacing12)),
				geo.WithProgressColor(tok.InfoText),
				geo.WithProgressLabel("执行中"),
			)
		})
	case agent.StatusCompleted:
		geo.StatusGlyph(tok, geo.StatusDone, geo.WithSignalDone(), geo.WithStatusBoxSize(boxSz), geo.WithStatusLabel("已完成"))
	case agent.StatusFailed:
		geo.StatusGlyph(tok, geo.StatusDanger, geo.WithStatusBoxSize(boxSz), geo.WithStatusLabel("失败"))
	case agent.StatusWaiting:
		geo.StatusGlyph(tok, geo.StatusPlanned, geo.WithStatusColor(tok.InfoText), geo.WithStatusBoxSize(boxSz), geo.WithStatusLabel("等待中"))
	default:
		geo.StatusGlyph(tok, geo.StatusDraft, geo.WithStatusBoxSize(boxSz), geo.WithStatusLabel("就绪"))
	}
}

func renderApprovalCardZH(tok tokens.Tokens, spec agent.ApprovalSpec, mobile *ui.Signal[bool], onApprove, onDecline func()) {
	touchHeightAttr := s.Dynamic(func() s.Attr {
		touchH := float32(tok.ButtonHeight)
		if mobile != nil && mobile.Get() && float32(tok.Spacing48)-float32(tok.Spacing4) > touchH {
			touchH = float32(tok.Spacing48) - float32(tok.Spacing4)
		}
		return s.MinHeight(touchH)
	})
	ui.Column().Style(
		craft.ElevationStyle(tok, craft.LevelCard),
		s.Width(s.Fill),
		s.NoShrink(true),
		s.Radius(float32(tok.ControlRadius)),
		s.BorderWidth(1),
		s.BorderColor(tok.BorderSubtle),
		s.Padding(float32(tok.Spacing12)),
		s.Gap(float32(tok.Spacing8)),
	).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Justify(s.Start),
			s.Gap(float32(tok.Spacing8)),
		).Children(func() {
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
			}).Style(touchHeightAttr).OnClick(onDecline)
			btn := components.ButtonWith("批准写入", components.ButtonOptions{
				Variant: components.ButtonPrimary,
			}).Style(touchHeightAttr, s.FocusVisible(s.BorderColor(tok.InfoText))).OnClick(onApprove)
			if spec.ModeLab {
				btn.Disabled(true)
			}
		})
	})
}

func extractDiffOldNew(diff string) (oldText, newText string, ok bool) {
	lines := strings.Split(strings.TrimRight(diff, "\r\n"), "\n")
	var oldLines, newLines []string
	hasChange := false
	for _, ln := range lines {
		switch {
		case strings.HasPrefix(ln, "diff --git "),
			strings.HasPrefix(ln, "index "),
			strings.HasPrefix(ln, "--- "),
			strings.HasPrefix(ln, "+++ "),
			strings.HasPrefix(ln, "@@"),
			strings.HasPrefix(ln, `\ No newline`):
			continue
		case strings.HasPrefix(ln, "-"):
			oldLines = append(oldLines, ln[1:])
			hasChange = true
		case strings.HasPrefix(ln, "+"):
			newLines = append(newLines, ln[1:])
			hasChange = true
		case strings.HasPrefix(ln, " "):
			oldLines = append(oldLines, ln[1:])
			newLines = append(newLines, ln[1:])
		default:
			oldLines = append(oldLines, ln)
			newLines = append(newLines, ln)
		}
	}
	if !hasChange {
		return "", "", false
	}
	return strings.Join(oldLines, "\n"), strings.Join(newLines, "\n"), true
}

func renderSemanticDiffZH(tok tokens.Tokens, diff string) {
	var ds *editor.DiffState
	if files, err := editor.ParsePatch(diff); err == nil && len(files) > 0 && len(files[0].Hunks) > 0 {
		ds = &editor.DiffState{
			Layout:       editor.DiffUnified,
			Indicators:   editor.DiffClassic,
			FitContent:   true,
			Wrap:         true,
			NoScrollbars: true,
			NoCaretFind:  true,
			Font:         editor.Font{Size: float32(tok.TextMeta)},
		}
		ds.SetPatch(files[0])
	} else if oldText, newText, ok := extractDiffOldNew(diff); ok {
		ds = &editor.DiffState{
			Old:             editor.NewBuffer(oldText),
			New:             editor.NewBuffer(newText),
			Layout:          editor.DiffUnified,
			Indicators:      editor.DiffClassic,
			FitContent:      true,
			Wrap:            true,
			NoScrollbars:    true,
			NoCaretFind:     true,
			ExpandUnchanged: true,
			Font:            editor.Font{Size: float32(tok.TextMeta)},
		}
	}

	if ds != nil {
		ui.Box().Style(
			s.Width(s.Fill),
			s.Background(tok.CodeBg),
			s.Radius(tok.InnerPanelRadius(tok.Spacing4)),
			s.BorderWidth(1),
			s.BorderColor(tok.BorderSubtle),
			s.Overflow(s.Clip),
		).Children(func() {
			editor.DiffView(ds).Style(s.Width(s.Fill))
		})
		return
	}

	// Fallback for summary-only previews without old/new diff lines.
	lines := strings.Split(strings.TrimRight(diff, "\r\n"), "\n")
	diffPadY := float32(tok.Spacing4) * 0.25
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
			ui.Box().Style(
				s.Width(s.Fill),
				s.Padding(diffPadY, float32(tok.Spacing8)),
			).Children(func() {
				ui.Text(ln).Style(
					s.FontSize(float32(tok.TextMeta)),
					s.TextColor(tok.TextMuted),
				)
			})
		}
	})
}

func renderSessionStrip(tok tokens.Tokens, store *ChatStore, cb ChatCallbacks) {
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
			ui.For(store.Sessions, func(sm SessionMeta) string { return sm.ID }, func(sess SessionMeta) {
				isActive := func() bool { return store.ActiveSessionID.Get() == sess.ID }
				btn := ui.ButtonBase().
					Key("asternous-session:"+sess.ID).
					Label("会话 " + sess.Title).
					Style(
						motion.TactilePress(),
						ui.Animate(&ui.Transition{Animation: motion.Effective(motion.Micro), Colors: true}),
						s.Position(s.Relative),
						s.Padding(float32(tok.Spacing4), float32(tok.Spacing8)),
						s.Radius(float32(tok.ControlRadius)),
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
							ui.Show(isActive, func() {
								ui.Box().IgnoreInput(true).Style(
									s.Position(s.Absolute),
									s.Top(0), s.Right(0), s.Bottom(0), s.Left(0),
									s.Radius(float32(tok.ControlRadius)),
									s.Background(tok.InfoBg),
									motion.SharedPillTransition("asternous-session-pill"),
								)
							})
						})
						ui.Row().Style(
							s.Align(s.Center),
							s.Gap(float32(tok.Spacing4)),
						).Children(func() {
							ui.DynamicOn(isActive, func(active bool) {
								switch {
								case active:
									geo.StatusGlyph(tok, geo.StatusActive, geo.WithStatusSize(float32(tok.Spacing12)), geo.WithStatusProgress(0.6), geo.WithStatusColor(tok.InfoText), geo.WithStatusLabel("当前会话"))
								case sess.TurnCount > 0:
									geo.StatusGlyph(tok, geo.StatusDone, geo.WithStatusSize(float32(tok.Spacing12)), geo.WithStatusLabel("已有对话"))
								default:
									geo.StatusGlyph(tok, geo.StatusPlanned, geo.WithStatusSize(float32(tok.Spacing12)), geo.WithStatusLabel("空白会话"))
								}
							})
							ui.Text(sess.Title).Style(
								s.FontSize(float32(tok.TextMeta)),
								s.SingleLine(true),
								s.Dynamic(func() s.Attr {
									if isActive() {
										return s.Of(s.FontWeight(s.Semibold), s.TextColor(tok.InfoText))
									}
									return s.Of(s.FontWeight(s.Medium), s.TextColor(tok.TextMuted))
								}),
							)
						})
					})
				btn.OnClick(func() {
					store.SwitchSession(sess.ID)
					if cb.OnSwitchSession != nil {
						cb.OnSwitchSession(sess.ID)
					}
				})
			})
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

func renderLedgerStatusGlyph(tok tokens.Tokens, kind asternous.InfoStateKind, label string) {
	sz := float32(tok.Spacing12)
	switch kind {
	case asternous.StateConfirmedFact:
		geo.StatusGlyph(tok, geo.StatusDone, geo.WithStatusSize(sz), geo.WithStatusLabel(label))
	case asternous.StateUserConstraint:
		geo.StatusGlyph(tok, geo.StatusLocked, geo.WithStatusSize(sz), geo.WithStatusLabel(label))
	case asternous.StateConfirmedDecision:
		geo.StatusGlyph(tok, geo.StatusDone, geo.WithSignalDone(), geo.WithStatusSize(sz), geo.WithStatusLabel(label))
	case asternous.StateEvidenceRef:
		geo.StatusGlyph(tok, geo.StatusActive, geo.WithStatusSize(sz), geo.WithStatusProgress(1), geo.WithStatusColor(tok.InfoText), geo.WithStatusLabel(label))
	case asternous.StateCandidateOption:
		geo.StatusGlyph(tok, geo.StatusBlocked, geo.WithStatusSize(sz), geo.WithStatusLabel(label))
	case asternous.StateOpenQuestion:
		geo.StatusGlyph(tok, geo.StatusPlanned, geo.WithStatusSize(sz), geo.WithStatusLabel(label))
	default:
		geo.StatusGlyph(tok, geo.StatusDraft, geo.WithStatusSize(sz), geo.WithStatusLabel(label))
	}
}

func renderDesignLedgerStrip(tok tokens.Tokens, store *ChatStore) {
	summaryText := func() string {
		entries := store.Ledger.Get()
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
		if s := strings.Join(parts, " · "); s != "" {
			return s
		}
		return fmt.Sprintf("%d 条记录", len(entries))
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
			components.ButtonWith(func() string {
				if store.LedgerExpanded.Get() {
					return "收起"
				}
				return "展开"
			}, components.ButtonOptions{
				Variant: components.ButtonGhost,
			}).OnClick(func() {
				store.LedgerExpanded.Set(!store.LedgerExpanded.Peek())
			})
		})

		ui.Show(store.LedgerExpanded, func() {
			ui.Dynamic(func() {
				entries := store.Ledger.Get()
				ui.Column().Style(
					motion.AccordionTransition(),
					s.Width(s.Fill),
					s.Gap(0),
				).Children(func() {
					rowIdx := 0
					for _, spec := range ledgerStripKinds {
						for _, item := range entries {
							if item.Kind != spec.kind {
								continue
							}
							if rowIdx > 0 {
								components.HairlineDivider()
							}
							rowIdx++
							entry := item
							if entry.Kind == asternous.StateCandidateOption {
								btn := ui.ButtonBase().
									Label("采纳 " + entry.Summary).
									Style(
										motion.TactilePress(),
										ui.Animate(&ui.Transition{Animation: motion.Effective(motion.Micro), Colors: true}),
										s.Width(s.Fill),
										s.Direction(s.Horizontal),
										s.Align(s.Center),
										s.Justify(s.SpaceBetween),
										s.Gap(float32(tok.Spacing12)),
										s.Padding(float32(tok.Spacing4), float32(tok.Spacing8)),
										s.Radius(float32(tok.ControlRadius)),
										s.Background(s.Transparent),
										s.BorderWidth(0),
										s.Hover(s.Background(tok.GhostHover)),
										s.Cursor(s.CursorPointer),
									).
									Children(func() {
										ui.Row().Style(
											s.Align(s.Center),
											s.Gap(float32(tok.Spacing8)),
											s.Grow(1),
											s.MinWidth(0),
										).Children(func() {
											renderLedgerStatusGlyph(tok, entry.Kind, spec.label)
											ui.Text(spec.label).Style(
												s.FontSize(float32(tok.TextMeta)),
												s.TextColor(tok.TextMuted),
												s.SingleLine(true),
												s.NoShrink(true),
											)
											ui.Text(entry.Summary).Style(
												s.FontSize(float32(tok.TextData)),
												s.FontWeight(s.Medium),
												s.TextColor(tok.Text),
												s.SingleLine(true),
												s.Ellipsis("…"),
											)
										})
										ui.Text("采纳 →").Style(
											s.FontSize(float32(tok.TextMeta)),
											s.TextColor(tok.InfoText),
											s.SingleLine(true),
											s.NoShrink(true),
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
								s.Width(s.Fill),
								s.Align(s.Center),
								s.Gap(float32(tok.Spacing8)),
								s.Padding(float32(tok.Spacing4), float32(tok.Spacing8)),
							).Children(func() {
								renderLedgerStatusGlyph(tok, entry.Kind, spec.label)
								ui.Text(spec.label).Style(
									s.FontSize(float32(tok.TextMeta)),
									s.TextColor(tok.TextMuted),
									s.SingleLine(true),
									s.NoShrink(true),
								)
								ui.Text(entry.Summary).Style(
									s.FontSize(float32(tok.TextData)),
									s.TextColor(tok.Text),
									s.SingleLine(true),
									s.Ellipsis("…"),
								)
							})
						}
					}
				})
			})
		})
		components.HairlineDivider()
	})
}
