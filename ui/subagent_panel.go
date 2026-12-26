package ui

import (
	"fmt"
	"strings"

	"github.com/LLLin000/AsterUI/components"
	"github.com/LLLin000/AsterUI/craft"
	"github.com/LLLin000/AsterUI/geo"
	"github.com/LLLin000/AsterUI/icons/lucide"
	"github.com/LLLin000/AsterUI/motion"
	"github.com/LLLin000/AsterUI/tokens"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// subagentDisplayTitle returns a researcher-friendly Chinese title and guarantees
// raw internal identifiers like "sub-1", "subagent-default", or "agent://..."
// are never leaked into user-facing UI surfaces.
func subagentDisplayTitle(agentID, taskTitle string) string {
	t := strings.TrimSpace(taskTitle)
	if t != "" && !isInternalSubagentID(t) {
		return t
	}
	id := strings.TrimSpace(agentID)
	if id != "" && !isInternalSubagentID(id) {
		return id
	}
	return "后台文献与分析任务"
}

func isInternalSubagentID(v string) bool {
	low := strings.ToLower(strings.TrimSpace(v))
	if low == "" {
		return true
	}
	if strings.HasPrefix(low, "sub-") || strings.HasPrefix(low, "subagent-") || strings.HasPrefix(low, "agent://") {
		return true
	}
	return false
}

// formatSubagentStepZH maps internal runtime subagent step labels ("starting",
// "thinking", "responding", "tool:<name>", "tool_done:<name>", "completed",
// "cancelled", "error", "started: ...") into clean Chinese researcher-facing text.
func formatSubagentStepZH(stepLabel, toolName string) string {
	raw := strings.TrimSpace(stepLabel)
	tn := strings.TrimSpace(toolName)
	low := strings.ToLower(raw)

	switch {
	case low == "starting" || low == "started":
		return "准备中"
	case strings.HasPrefix(low, "started:"):
		rest := strings.TrimSpace(raw[len("started:"):])
		if rest != "" {
			return rest
		}
		return "准备中"
	case low == "thinking":
		return "正在思考"
	case low == "responding":
		return "整理结果"
	case low == "completed" || low == "done":
		return "已完成"
	case low == "cancelled" || low == "canceled":
		return "已停止"
	case low == "error" || low == "failed":
		return "执行失败"
	case strings.HasPrefix(low, "tool_done:"):
		name := strings.TrimSpace(raw[len("tool_done:"):])
		if name == "" {
			name = tn
		}
		return "已完成 · " + humanToolLabelZH(name, false)
	case strings.HasPrefix(low, "tool:"):
		name := strings.TrimSpace(raw[len("tool:"):])
		if name == "" {
			name = tn
		}
		return humanToolLabelZH(name, false)
	}
	if raw == "" && tn != "" {
		return humanToolLabelZH(tn, false)
	}
	return raw
}

func formatElapsedZH(ms int64) string {
	if ms <= 0 {
		return ""
	}
	if ms < 1000 {
		return fmt.Sprintf("%d ms", ms)
	}
	sec := float64(ms) / 1000.0
	if sec < 60 {
		return fmt.Sprintf("%.1fs", sec)
	}
	mins := int(sec) / 60
	rem := int(sec) % 60
	return fmt.Sprintf("%dm %ds", mins, rem)
}

// renderSubagentCapsuleAboveComposer renders Alma's calm single-shimmer capsule
// above the composer summarizing active or completed background subagents,
// expanding into a compact card (max ~220px) with per-subagent stop & drill-down.
func renderSubagentCapsuleAboveComposer(tok tokens.Tokens, store *ChatStore) {
	if store == nil || store.Subagents == nil {
		return
	}
	visible := ui.NewMemo(func() bool {
		if store.ActiveSubagentID != nil && store.ActiveSubagentID.Get() != "" {
			return false
		}
		return len(store.Subagents.Get()) > 0
	})
	ui.Show(visible, func() {
		ui.Dynamic(func() {
			runs := store.Subagents.Get()
			if len(runs) == 0 {
				return
			}
			expanded := store.SubagentPanelExpanded != nil && store.SubagentPanelExpanded.Get()

			runningCount := 0
			errorCount := 0
			firstRunningTitle := ""
			for _, r := range runs {
				if !r.Done {
					runningCount++
					if firstRunningTitle == "" {
						firstRunningTitle = subagentDisplayTitle(r.AgentID, r.TaskTitle)
					}
				} else if r.IsError {
					errorCount++
				}
			}

			ui.Column().Style(
				s.Width(s.Fill),
				s.Gap(float32(tok.Spacing4)),
				s.NoShrink(true),
			).Children(func() {
				// Expanded subagent list card (max ~220px) above the capsule.
				if expanded {
					ui.Column().Style(
						craft.ElevationStyle(tok, craft.LevelFloating),
						motion.DialogSurfaceTransition(),
						s.Width(s.Fill),
						s.MaxHeight(220),
						s.Radius(float32(tok.PanelRadius)),
						s.Background(tok.Surface),
						s.BorderWidth(1),
						s.BorderColor(tok.Line2),
						s.Overflow(s.Clip),
					).Children(func() {
						ui.ScrollView().Style(
							s.Width(s.Fill),
							s.MaxHeight(220),
						).Children(func() {
							ui.Column().Style(
								s.Width(s.Fill),
								s.Padding(float32(tok.Spacing4)),
								s.Gap(float32(tok.Spacing4)),
							).Children(func() {
								for i, rawRun := range runs {
									run := rawRun
									if i > 0 {
										components.HairlineDivider()
									}
									renderSubagentCapsuleRow(tok, store, run)
								}
							})
						})
					})
				}

				// Single-shimmer calm capsule trigger.
				var summaryText string
				switch {
				case runningCount == 1 && firstRunningTitle != "":
					summaryText = fmt.Sprintf("1 项后台分析进行中 · %s", firstRunningTitle)
				case runningCount > 1:
					summaryText = fmt.Sprintf("%d 项后台分析进行中", runningCount)
				case errorCount > 0:
					summaryText = fmt.Sprintf("%d 项后台分析已结束（%d 项异常）", len(runs), errorCount)
				default:
					summaryText = fmt.Sprintf("%d 项后台分析已完成", len(runs))
				}

				ui.ButtonBase().
					Label("查看后台分析任务").
					Style(
						motion.TactilePress(),
						ui.Animate(&ui.Transition{Animation: motion.Effective(motion.Micro), Colors: true}),
						s.Width(s.Fill),
						s.Direction(s.Horizontal),
						s.Align(s.Center),
						s.Justify(s.SpaceBetween),
						s.Gap(float32(tok.Spacing8)),
						s.MinHeight(float32(tok.Spacing24+tok.Spacing4)),
						s.Padding(float32(tok.Spacing4), float32(tok.Spacing12)),
						s.Radius(float32(tok.ControlRadius)),
						s.Background(tok.Fill1),
						s.BorderWidth(1),
						s.BorderColor(tok.Line1),
						s.Hover(s.Background(tok.Fill2), s.BorderColor(tok.Line2)),
						s.Cursor(s.CursorPointer),
					).
					Children(func() {
						ui.Row().Style(
							s.Align(s.Center),
							s.Gap(float32(tok.Spacing8)),
							s.Grow(1),
							s.MinWidth(0),
						).Children(func() {
							if runningCount > 0 {
								geo.ProgressRing(
									tok,
									0.65,
									geo.WithProgressStyle(geo.StyleRing),
									geo.WithProgressSize(float32(tok.Spacing12)),
									geo.WithProgressColor(tok.TextMuted),
									geo.WithProgressLabel("后台分析进行中"),
								)
							} else {
								// Fold completed subagents to quiet status dots.
								ui.Row().Style(s.Align(s.Center), s.Gap(float32(tok.Spacing4)), s.NoShrink(true)).Children(func() {
									dotLimit := len(runs)
									if dotLimit > 5 {
										dotLimit = 5
									}
									for j := 0; j < dotLimit; j++ {
										col := tok.Success
										if runs[j].IsError {
											col = tok.Danger
										} else if runs[j].Cancelled {
											col = tok.TextPlaceholder
										}
										ui.Box().Style(
											s.Width(float32(tok.Spacing8)),
											s.Height(float32(tok.Spacing8)),
											s.Radius(float32(tok.PillRadius)),
											s.Background(col),
										)
									}
								})
							}
							ui.Text(summaryText).Style(
								s.FontSize(float32(tok.TextMeta)),
								s.FontWeight(s.Medium),
								s.FontFeatures("tnum"),
								s.TextColor(tok.Text),
								s.SingleLine(true),
								s.Ellipsis("…"),
								s.MinWidth(0),
							)
						})

						if expanded {
							components.IconBoxSized(lucide.ChevronUp(), tok.IconSm, tok.TextMuted)
						} else {
							components.IconBoxSized(lucide.ChevronDown(), tok.IconSm, tok.TextMuted)
						}
					}).
					OnClick(func() {
						if store.SubagentPanelExpanded != nil {
							store.SubagentPanelExpanded.Set(!store.SubagentPanelExpanded.Peek())
						}
					})
			})
		})
	})
}

func renderSubagentCapsuleRow(tok tokens.Tokens, store *ChatStore, run SubagentRun) {
	title := subagentDisplayTitle(run.AgentID, run.TaskTitle)
	step := formatSubagentStepZH(run.StepLabel, "")
	if step == "" {
		switch {
		case run.Cancelled:
			step = "已停止"
		case run.IsError:
			step = "执行失败"
		case run.Done:
			step = "已完成"
		default:
			step = "后台分析中…"
		}
	}
	elapsed := formatElapsedZH(run.ElapsedMs)

	ui.Row().Key("sub-row:"+run.AgentID).Style(
		s.Width(s.Fill),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.Gap(float32(tok.Spacing8)),
		s.Padding(float32(tok.Spacing4), float32(tok.Spacing8)),
		s.Radius(float32(tok.ControlRadius)),
		s.Hover(s.Background(tok.ElementHover)),
	).Children(func() {
		ui.ButtonBase().
			Label("查看后台任务 "+title).
			Style(
				s.Direction(s.Horizontal),
				s.Align(s.Center),
				s.Gap(float32(tok.Spacing8)),
				s.Grow(1),
				s.MinWidth(0),
				s.Background(s.Transparent),
				s.BorderWidth(0),
				s.Padding(0),
				s.Cursor(s.CursorPointer),
			).
			Children(func() {
				renderSubagentStatusGlyph(tok, run)
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
					ui.Text(title).Style(
						s.FontSize(float32(tok.TextMeta)),
						s.FontWeight(s.Medium),
						s.TextColor(tok.Text),
						s.SingleLine(true),
						s.Ellipsis("…"),
					)
					ui.Text(step).Style(
						s.FontSize(float32(tok.TextMeta)),
						s.TextColor(tok.TextMuted),
						s.SingleLine(true),
						s.Ellipsis("…"),
					)
				})
			}).
			OnClick(func() {
				if store.SubagentPanelExpanded != nil {
					store.SubagentPanelExpanded.Set(false)
				}
				store.OpenSubagentDrillDown(run.AgentID)
			})

		ui.Row().Style(s.Align(s.Center), s.Gap(float32(tok.Spacing8)), s.NoShrink(true)).Children(func() {
			if elapsed != "" {
				ui.Text(elapsed).Style(
					s.FontSize(float32(tok.TextMeta)),
					s.FontFeatures("tnum"),
					s.TextColor(tok.TextPlaceholder),
					s.SingleLine(true),
				)
			}
			if !run.Done {
				components.ButtonWith("停止", components.ButtonOptions{
					Variant: components.ButtonGhost,
				}).Style(
					s.Radius(float32(tok.ControlRadius)),
				).OnClick(func() {
					store.CancelSubagent(run.AgentID)
				})
			} else {
				components.IconBoxSized(lucide.ChevronRight(), tok.IconSm, tok.TextPlaceholder)
			}
		})
	})
}

func renderSubagentStatusGlyph(tok tokens.Tokens, run SubagentRun) {
	switch {
	case run.IsError:
		geo.StatusGlyph(tok, geo.StatusDanger, geo.WithStatusSize(float32(tok.Spacing12)), geo.WithStatusLabel("执行失败"))
	case run.Cancelled:
		geo.StatusGlyph(tok, geo.StatusDraft, geo.WithStatusSize(float32(tok.Spacing12)), geo.WithStatusLabel("已停止"))
	case run.Done:
		geo.StatusGlyph(tok, geo.StatusDone, geo.WithSignalDone(), geo.WithStatusSize(float32(tok.Spacing12)), geo.WithStatusLabel("已完成"))
	default:
		geo.ProgressRing(
			tok,
			0.65,
			geo.WithProgressStyle(geo.StyleRing),
			geo.WithProgressSize(float32(tok.Spacing12)),
			geo.WithProgressColor(tok.TextMuted),
			geo.WithProgressLabel("运行中"),
		)
	}
}

// renderSubagentDrillDownView replaces the main chat feed IN-PLACE while
// store.ActiveSubagentID is non-empty, presenting Tern's crisp breadcrumb bar
// (`← 返回主对话 · [Esc]`) and the subagent's live thinking + tool timeline.
// Returning to the main chat NEVER cancels or interrupts the subagent.
func renderSubagentDrillDownView(tok tokens.Tokens, store *ChatStore, mdOpts *markdown.Options) {
	ui.Column().Style(
		s.Width(s.Fill),
		s.Grow(1),
		s.MinHeight(0),
	).Children(func() {
		ui.Dynamic(func() {
			aid := ""
			if store.ActiveSubagentID != nil {
				aid = store.ActiveSubagentID.Get()
			}
			var run SubagentRun
			found := false
			if store.Subagents != nil {
				for _, r := range store.Subagents.Get() {
					if r.AgentID == aid {
						run = r
						found = true
						break
					}
				}
			}
			if !found {
				run = SubagentRun{AgentID: aid, StepLabel: "加载后台任务详情…"}
			}
			title := subagentDisplayTitle(run.AgentID, run.TaskTitle)

			// Tern breadcrumb header bar.
			ui.Row().Style(
				s.Width(s.Fill),
				s.Padding(float32(tok.Spacing8), float32(tok.Spacing16)),
				s.Align(s.Center),
				s.Justify(s.SpaceBetween),
				s.Gap(float32(tok.Spacing8)),
				s.Background(tok.Surface),
				s.NoShrink(true),
			).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(float32(tok.Spacing8)), s.Grow(1), s.MinWidth(0)).Children(func() {
					ui.ButtonBase().
						Label("返回主对话").
						Style(
							motion.TactilePress(),
							s.Direction(s.Horizontal),
							s.Align(s.Center),
							s.Gap(float32(tok.Spacing4)),
							s.MinHeight(float32(tok.Spacing24+tok.Spacing4)),
							s.Padding(0, float32(tok.Spacing8)),
							s.Radius(float32(tok.ControlRadius)),
							s.Background(tok.Fill1),
							s.BorderWidth(0),
							s.Hover(s.Background(tok.ElementHover)),
							s.Cursor(s.CursorPointer),
							s.NoShrink(true),
						).
						Children(func() {
							components.IconBoxSized(lucide.ArrowLeft(), tok.IconSm, tok.Text)
							ui.Text("返回主对话 · [Esc]").Style(
								s.FontSize(float32(tok.TextMeta)),
								s.FontWeight(s.Medium),
								s.TextColor(tok.Text),
								s.SingleLine(true),
							)
						}).
						OnClick(func() {
							store.ExitSubagentDrillDown()
						})

					renderSubagentStatusGlyph(tok, run)
					ui.Text(title).Style(
						s.FontSize(float32(tok.TextData)),
						s.FontWeight(s.Semibold),
						s.TextColor(tok.Text),
						s.SingleLine(true),
						s.Ellipsis("…"),
						s.MinWidth(0),
					)
				})

				ui.Row().Style(s.Align(s.Center), s.Gap(float32(tok.Spacing8)), s.NoShrink(true)).Children(func() {
					if elapsed := formatElapsedZH(run.ElapsedMs); elapsed != "" {
						ui.Text(elapsed).Style(
							s.FontSize(float32(tok.TextMeta)),
							s.FontFeatures("tnum"),
							s.TextColor(tok.TextMuted),
							s.SingleLine(true),
						)
					}
					if total := run.InputTokens + run.OutputTokens; total > 0 {
						ui.Text(formatTokenCount(total)+" token").Style(
							s.FontSize(float32(tok.TextMeta)),
							s.FontFeatures("tnum"),
							s.TextColor(tok.TextPlaceholder),
							s.SingleLine(true),
						)
					}
					if !run.Done {
						components.ButtonWith("停止", components.ButtonOptions{
							Variant: components.ButtonGhost,
						}).Style(
							s.Radius(float32(tok.ControlRadius)),
						).OnClick(func() {
							store.CancelSubagent(run.AgentID)
						})
					}
				})
			})
			components.HairlineDivider()

			// Scrollable live thinking + tool timeline + streamed result.
			ui.ScrollView().Style(
				s.Width(s.Fill),
				s.Grow(1),
				s.MinHeight(0),
			).Children(func() {
				ui.Column().Style(
					s.Width(s.Fill),
					s.Align(s.Center),
					s.Padding(float32(tok.Spacing12), float32(tok.Spacing16)),
				).Children(func() {
					ui.Column().Style(
						s.Width(s.Fill),
						s.MaxWidth(760),
						s.Gap(float32(tok.Spacing12)),
					).Children(func() {
						// Live thinking trace.
						if strings.TrimSpace(run.Thinking) != "" {
							thinkText := strings.TrimSpace(run.Thinking)
							ui.Column().Style(
								s.Width(s.Fill),
								s.Padding(float32(tok.Spacing8), float32(tok.Spacing12)),
								s.Gap(float32(tok.Spacing4)),
								s.Radius(float32(tok.ControlRadius)),
								s.Background(tok.Fill1),
							).Children(func() {
								ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
									ui.Text("推理过程").Style(
										s.FontSize(float32(tok.TextMeta)),
										s.FontWeight(s.Semibold),
										s.TextColor(tok.TextMuted),
									)
									renderInlineCopyBtn(tok, "复制", func() string { return thinkText })
								})
								ui.Text(thinkText).Selectable().Style(
									s.FontSize(float32(tok.TextMeta)),
									s.TextColor(tok.TextMuted),
								)
							})
						}

						// Tool timeline.
						if len(run.Tools) > 0 {
							ui.Column().Style(
								s.Width(s.Fill),
								s.Gap(float32(tok.Spacing4)),
							).Children(func() {
								ui.Text(fmt.Sprintf("执行步骤（%d 步）", len(run.Tools))).Style(
									s.FontSize(float32(tok.TextMeta)),
									s.FontWeight(s.Semibold),
									s.TextColor(tok.TextMuted),
								)
								for _, step := range run.Tools {
									st := step
									ui.Column().Style(
										s.Width(s.Fill),
										s.Padding(float32(tok.Spacing4), float32(tok.Spacing8)),
										s.Gap(2),
										s.Radius(float32(tok.ControlRadius)),
										s.Background(tok.Fill1),
									).Children(func() {
										ui.Row().Style(s.Align(s.Center), s.Gap(float32(tok.Spacing8))).Children(func() {
											switch st.Status {
											case "error":
												geo.StatusGlyph(tok, geo.StatusDanger, geo.WithStatusSize(float32(tok.Spacing12)), geo.WithStatusLabel("失败"))
											case "done":
												geo.StatusGlyph(tok, geo.StatusDone, geo.WithSignalDone(), geo.WithStatusSize(float32(tok.Spacing12)), geo.WithStatusLabel("已完成"))
											default:
												geo.ProgressRing(tok, 0.6, geo.WithProgressStyle(geo.StyleRing), geo.WithProgressSize(float32(tok.Spacing12)), geo.WithProgressColor(tok.TextMuted), geo.WithProgressLabel("执行中"))
											}
											ui.Text(formatSubagentStepZH(st.Label, st.ToolName)).Style(
												s.FontSize(float32(tok.TextMeta)),
												s.FontWeight(s.Medium),
												s.TextColor(tok.Text),
												s.SingleLine(true),
											)
										})
										if strings.TrimSpace(st.Output) != "" {
											ui.Text(strings.TrimSpace(st.Output)).Selectable().Style(
												s.FontSize(float32(tok.TextMeta)),
												s.TextColor(tok.TextMuted),
											)
										}
									})
								}
							})
						}

						// Streamed / completed text output.
						if strings.TrimSpace(run.Text) != "" {
							body := strings.TrimSpace(run.Text)
							ui.Column().Style(s.Width(s.Fill), s.Gap(float32(tok.Spacing4))).Children(func() {
								ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
									ui.Text("分析结论").Style(
										s.FontSize(float32(tok.TextMeta)),
										s.FontWeight(s.Semibold),
										s.TextColor(tok.TextMuted),
									)
									renderInlineCopyBtn(tok, "复制", func() string { return body })
								})
								if mdOpts != nil {
									markdown.View(body, mdOpts)
								} else {
									ui.Text(body).Selectable().Style(
										s.FontSize(float32(tok.TextBody)),
										s.TextColor(tok.Text),
									)
								}
							})
						} else if !run.Done {
							ui.Text(formatSubagentStepZH(run.StepLabel, "")).Style(
								s.FontSize(float32(tok.TextMeta)),
								s.TextColor(tok.TextPlaceholder),
							)
						}

						if run.Cancelled {
							ui.Text("已停止该后台任务").Style(
								s.FontSize(float32(tok.TextMeta)),
								s.TextColor(tok.TextPlaceholder),
							)
						}
						if run.IsError && strings.TrimSpace(run.Error) != "" {
							ui.Text(run.Error).Selectable().Style(
								s.FontSize(float32(tok.TextMeta)),
								s.TextColor(tok.DangerText),
							)
						}
					})
				})
			})
		})
	})
}
