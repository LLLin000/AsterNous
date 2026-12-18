package ui

import (
	"fmt"
	"strings"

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

func renderComposer(tok tokens.Tokens, store *ChatStore, cb ChatCallbacks, mobile bool) ui.Element {
	ph := "输入实验设计、配液或文献指令…"
	if mobile {
		ph = "输入实验设计、配液或分析问题…"
	}

	hitMin := float32(tok.ButtonHeight)
	if mobile && float32(tok.Spacing48)-float32(tok.Spacing4) > hitMin {
		hitMin = float32(tok.Spacing48) - float32(tok.Spacing4) // 44dp mobile touch target
	}

	hasPayload := func() bool {
		if strings.TrimSpace(store.Input.Get()) != "" {
			return true
		}
		return len(store.AttachmentChips.Get()) > 0
	}

	send := func() {
		txt := strings.TrimSpace(store.Input.Peek())
		hasAtts := len(store.AttachmentChips.Peek()) > 0
		if txt == "" && !hasAtts {
			return
		}
		if store.Streaming.Peek() {
			if cb.OnSteer != nil && txt != "" {
				cb.OnSteer(txt)
				store.Input.Set("")
			}
			return
		}
		if cb.OnSend != nil {
			cb.OnSend(txt)
		}
		store.Input.Set("")
	}

	return ui.Column().Style(
		craft.ElevationStyle(tok, craft.LevelFloating),
		s.Width(s.Fill),
		s.NoShrink(true),
		s.FocusWithin(s.BorderColor(tok.InfoText)),
		ui.Animate(&ui.Transition{Animation: motion.Effective(motion.Micro), Colors: true}),
		s.Padding(float32(tok.Spacing8), float32(tok.Spacing12)),
		s.Gap(float32(tok.Spacing4)),
	).Children(func() {
		models := DefaultModelCatalog()
		ui.Show(store.ModelPickerOpen, func() {
			renderComposerModelStrip(tok, store, models, cb.OnSelectModel, hitMin)
		})
		ui.Show(func() bool { return len(store.AttachmentChips.Get()) > 0 }, func() {
			renderComposerAttachments(tok, store)
		})

		inputMinH := float32(tok.Spacing32) + float32(tok.Spacing4)
		if mobile {
			inputMinH = hitMin
		}
		in := ui.TextInput(store.Input).
			Placeholder(ph).
			OnSubmit(send)
		in.Label("实验指令输入")
		in.Style(
			s.Width(s.Fill),
			s.MinHeight(inputMinH),
			s.Padding(float32(tok.Spacing4), float32(tok.Spacing4)),
			s.Background(s.Transparent),
			s.BorderWidth(0),
			s.FontSize(float32(tok.TextBody)),
			s.TextColor(tok.Text),
			s.PlaceholderColor(tok.TextPlaceholder),
		)

		ui.Row().Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(float32(tok.Spacing8)),
		).Children(func() {
			ui.Row().Style(
				s.Align(s.Center),
				s.Gap(float32(tok.Spacing4)),
				s.Shrink(0),
			).Children(func() {
				if cb.OnAttach != nil {
					components.IconButton(lucide.Paperclip(), "添加附件或图片", components.ButtonGhost).
						Style(
							s.MinWidth(hitMin),
							s.MinHeight(hitMin),
							s.FocusVisible(s.BorderWidth(1), s.BorderColor(tok.InfoText)),
						).
						OnClick(cb.OnAttach)
				}
				renderEffortPillZH(tok, store.Effort, hitMin)
				renderModelPill(tok, store, models, cb.OnSelectModel, hitMin, mobile)
			})

			ui.Row().Style(
				s.Align(s.Center),
				s.Justify(s.End),
				s.Gap(float32(tok.Spacing8)),
				s.Grow(1),
				s.MinWidth(0),
			).Children(func() {
				hideUsage := mobile
				if !hideUsage {
					if c := ui.Current(); c != nil {
						if sz := c.Size().Peek(); sz.Width > 0 && sz.Width < 420 {
							hideUsage = true
						}
					}
				}
				if !hideUsage {
					renderComposerUsage(tok, store.Usage, store.Settings.Get().UsageMode)
				}
				ui.Show(store.Streaming, func() {
					ui.Row().Style(
						s.Align(s.Center),
						s.Gap(float32(tok.Spacing8)),
						ui.Animate(&ui.Transition{Animation: motion.Snappy, Opacity: true, Pose: true}),
					).Children(func() {
						if cb.OnSteer != nil {
							components.ButtonWith("插入引导", components.ButtonOptions{
								Variant: components.ButtonOutline,
							}).Style(
								s.MinHeight(hitMin),
								s.FocusVisible(s.BorderColor(tok.InfoText)),
							).OnClick(send).Disabled(func() bool {
								return strings.TrimSpace(store.Input.Get()) == ""
							})
						}
						composerCircleAction(tok, lucide.Square(), "停止生成", tok.Accent, tok.AccentText, hitMin, func() bool { return false }, func() {
							if cb.OnStop != nil {
								cb.OnStop()
							}
						})
					})
				}, func() {
					composerCircleAction(tok, lucide.ArrowUp(), "发送", tok.Accent, tok.AccentText, hitMin, func() bool {
						return !hasPayload()
					}, send)
				})
			})
		})
	})
}

func effortLabelZH(lv agent.EffortLevel) string {
	switch lv {
	case agent.EffortOff:
		return "极简"
	case agent.EffortLow:
		return "轻量"
	case agent.EffortMedium:
		return "均衡"
	case agent.EffortHigh:
		return "深度"
	default:
		return string(lv)
	}
}

func renderEffortPillZH(tok tokens.Tokens, effort *ui.Signal[agent.EffortLevel], minH float32) {
	if effort == nil {
		return
	}
	levels := agent.EffortLevels()
	ui.ButtonBase().
		Label("切换推理深度").
		Style(
			motion.TactilePress(),
			ui.Animate(&ui.Transition{Animation: motion.Effective(motion.Micro), Colors: true}),
			s.Direction(s.Horizontal),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.MinHeight(minH),
			s.Gap(float32(tok.Spacing4)),
			s.Padding(0, float32(tok.Spacing8)),
			s.Radius(float32(tok.PillRadius)),
			s.Background(s.Transparent),
			s.BorderWidth(0),
			s.Hover(s.Background(tok.GhostHover)),
			s.Pressed(s.Background(tok.GhostActive)),
			s.FocusVisible(s.BorderWidth(1), s.BorderColor(tok.InfoText)),
			s.Cursor(s.CursorPointer),
			s.NoShrink(true),
		).
		Children(func() {
			col := tok.InfoText
			if effort.Get() == agent.EffortOff {
				col = tok.TextMuted
			}
			components.IconBoxSized(lucide.Sparkles(), tok.IconSm, col)
			ui.Text(func() string {
				return effortLabelZH(effort.Get())
			}).Style(
				s.FontSize(float32(tok.TextMeta)),
				s.FontWeight(s.Medium),
				s.TextColor(tok.Text),
				s.SingleLine(true),
			)
		}).
		OnClick(func() {
			cur := effort.Peek()
			idx := 0
			for i, cand := range levels {
				if cand == cur {
					idx = i
					break
				}
			}
			effort.Set(levels[(idx+1)%len(levels)])
		})
}

func renderComposerUsage(tok tokens.Tokens, usage *ui.Signal[agent.UsageSnapshot], mode agent.PerformanceUsageMode) {
	if usage == nil {
		return
	}
	ui.Row().Style(
		s.Align(s.Center),
		s.Gap(float32(tok.Spacing8)),
		s.Shrink(1),
		s.MinWidth(0),
	).Children(func() {
		ui.Text(func() string {
			u := usage.Get()
			total := u.InputTokens + u.OutputTokens
			if mode == agent.UsageDetailed {
				base := fmt.Sprintf("输入 %d（缓存 %d · %.0f%%）· 输出 %d · 步数 %d/%d",
					u.InputTokens, u.CachedTokens, u.CacheHitRatio()*100, u.OutputTokens, u.ToolSteps, u.MaxToolSteps)
				if u.EstimatedCostUSD > 0 {
					return fmt.Sprintf("%s · ~$%.4f", base, u.EstimatedCostUSD)
				}
				return base
			}
			if total >= 1000 {
				if u.CachedTokens > 0 {
					return fmt.Sprintf("%.1fk · 缓存 %.0f%%", float64(total)/1000.0, u.CacheHitRatio()*100)
				}
				return fmt.Sprintf("%.1fk tok", float64(total)/1000.0)
			}
			if u.CachedTokens > 0 {
				return fmt.Sprintf("%d tok · 缓存 %.0f%%", total, u.CacheHitRatio()*100)
			}
			return fmt.Sprintf("%d tok", total)
		}).Style(
			s.FontSize(float32(tok.TextMeta)),
			s.FontFeatures("tnum"),
			s.TextColor(tok.TextMuted),
			s.SingleLine(true),
			s.Ellipsis("…"),
		)
		warn := ui.NewMemo(func() bool { return usage.Get().BudgetWarning })
		ui.Show(warn, func() {
			ui.Row().Style(
				s.Align(s.Center),
				s.Padding(0, float32(tok.Spacing8)),
				s.MinHeight(float32(tok.Spacing24)),
				s.Radius(float32(tok.PillRadius)),
				s.Background(tok.InfoBg),
				s.BorderWidth(1),
				s.BorderColor(tok.InfoText.Alpha(0.28)),
			).Children(func() {
				ui.Text("额度 ≥80%").Style(
					s.FontSize(float32(tok.TextMeta)),
					s.FontWeight(s.Medium),
					s.TextColor(tok.InfoText),
					s.SingleLine(true),
				)
			})
		})
	})
}

func renderComposerAttachments(tok tokens.Tokens, store *ChatStore) {
	ui.Row().Style(
		s.Width(s.Fill),
		s.Wrap(true),
		s.Gap(float32(tok.Spacing4)),
	).Children(func() {
		for _, ch := range store.AttachmentChips.Get() {
			chip := ch
			ui.Row().Style(
				s.Align(s.Center),
				s.Gap(float32(tok.Spacing4)),
				s.Padding(float32(tok.Spacing4), float32(tok.Spacing8)),
				s.Radius(float32(tok.PillRadius)),
				s.Background(tok.ElementBg),
			).Children(func() {
				icon := lucide.FileText()
				if chip.Kind == "image" {
					icon = lucide.Image()
				}
				components.IconBoxSized(icon, tok.IconSm, tok.TextMuted)
				ui.Text(chip.Name).Style(
					s.FontSize(float32(tok.TextMeta)),
					s.FontWeight(s.Medium),
					s.TextColor(tok.Text),
					s.SingleLine(true),
				)
				btn := ui.ButtonBase().
					Label("移除附件 " + chip.Name).
					Style(
						motion.TactilePress(),
						ui.Animate(&ui.Transition{Animation: motion.Effective(motion.Micro), Colors: true}),
						s.Padding(0, float32(tok.Spacing4)),
						s.Radius(float32(tok.PillRadius)),
						s.Background(s.Transparent),
						s.Hover(s.Background(tok.GhostHover)),
						s.Cursor(s.CursorPointer),
					).
					Children(func() {
						components.IconBoxSized(lucide.X(), tok.IconSm, tok.TextMuted)
					})
				btn.OnClick(func() { store.RemoveAttachment(chip.ID) })
			})
		}
	})
}

func renderModelPill(tok tokens.Tokens, store *ChatStore, models []agent.ModelOption, onSelect func(string), minH float32, mobile bool) {
	activeID := store.SelectedModel.Get()
	activeLabel := activeID
	for _, m := range models {
		if m.ID == activeID && m.Label != "" {
			activeLabel = m.Label
			break
		}
	}
	if activeLabel == "" && len(models) > 0 {
		activeLabel = models[0].Label
	}
	if mobile && len([]rune(activeLabel)) > 12 {
		activeLabel = string([]rune(activeLabel)[:11]) + "…"
	}

	ui.ButtonBase().
		Label("切换模型").
		Style(
			motion.TactilePress(),
			ui.Animate(&ui.Transition{Animation: motion.Effective(motion.Micro), Colors: true}),
			s.Direction(s.Horizontal),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.MinHeight(minH),
			s.Gap(float32(tok.Spacing4)),
			s.Padding(0, float32(tok.Spacing8)),
			s.Radius(float32(tok.PillRadius)),
			s.Background(s.Transparent),
			s.BorderWidth(0),
			s.Hover(s.Background(tok.GhostHover)),
			s.Pressed(s.Background(tok.GhostActive)),
			s.FocusVisible(s.BorderWidth(1), s.BorderColor(tok.InfoText)),
			s.Cursor(s.CursorPointer),
			s.NoShrink(true),
		).
		Children(func() {
			ui.Text(activeLabel).Style(
				s.FontSize(float32(tok.TextMeta)),
				s.FontWeight(s.Medium),
				s.TextColor(tok.TextMuted),
				s.SingleLine(true),
			)
			components.IconBoxSized(lucide.ChevronDown(), tok.IconSm, tok.TextPlaceholder)
		}).
		OnClick(func() {
			if store.ModelPickerOpen != nil {
				store.ModelPickerOpen.Set(!store.ModelPickerOpen.Peek())
				return
			}
			cur := store.SelectedModel.Peek()
			next := models[0].ID
			for i, m := range models {
				if m.ID == cur {
					next = models[(i+1)%len(models)].ID
					break
				}
			}
			store.SelectModel(next)
			if onSelect != nil {
				onSelect(next)
			}
		})
}

func renderComposerModelStrip(tok tokens.Tokens, store *ChatStore, models []agent.ModelOption, onSelect func(string), minH float32) {
	cur := store.SelectedModel.Get()
	dialect := store.Settings.Get().Dialect
	ui.Row().Style(
		s.Width(s.Fill),
		s.Wrap(true),
		s.Gap(float32(tok.Spacing4)),
		s.Padding(float32(tok.Spacing4), 0),
	).Children(func() {
		for _, m := range models {
			mod := m
			active := mod.ID == cur
			bg := tok.ElementBg
			fg := tok.TextMuted
			bd := tok.BorderSubtle
			if active {
				bg = tok.InfoBg
				fg = tok.InfoText
				bd = tok.InfoText.Alpha(0.32)
			}
			label := mod.Label
			if label == "" {
				label = mod.ID
			}
			prof := asternous.DefaultModelProfile(dialect, mod.ID)
			ctxTag := fmt.Sprintf("%dk", prof.ContextWindow/1000)
			if prof.ContextWindow >= 1000000 {
				ctxTag = "1M"
			}
			ui.ButtonBase().
				Label("选择模型 " + label).
				Style(
					motion.TactilePress(),
					ui.Animate(&ui.Transition{Animation: motion.Effective(motion.Micro), Colors: true}),
					s.Direction(s.Horizontal),
					s.Align(s.Center),
					s.MinHeight(minH),
					s.Gap(float32(tok.Spacing4)),
					s.Padding(0, float32(tok.Spacing8)),
					s.Radius(float32(tok.PillRadius)),
					s.Background(bg),
					s.BorderWidth(1),
					s.BorderColor(bd),
					s.Hover(s.Background(tok.ElementHover)),
					s.Cursor(s.CursorPointer),
				).
				Children(func() {
					ui.Text(label).Style(
						s.FontSize(float32(tok.TextMeta)),
						s.FontWeight(s.Medium),
						s.TextColor(fg),
						s.SingleLine(true),
					)
					components.Badge(ctxTag, components.BadgeNeutral)
					if mod.SupportsVision {
						components.Badge("视觉", components.BadgeNeutral)
					}
					if mod.SupportsThinking {
						components.Badge("推理", components.BadgeNeutral)
					}
				}).
				OnClick(func() {
					store.SelectModel(mod.ID)
					if onSelect != nil {
						onSelect(mod.ID)
					}
					store.ModelPickerOpen.Set(false)
				})
		}
	})
}

func composerCircleAction(tok tokens.Tokens, icon *ui.SVG, label string, bg, fg s.Color, size float32, disabled func() bool, onClick func()) {
	btn := ui.ButtonBase().
		Label(label).
		Disabled(disabled).
		Style(
			s.Width(size),
			s.Height(size),
			s.Radius(float32(tok.PillRadius)),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Background(bg),
			s.BorderWidth(0),
			s.Hover(s.Background(tok.AccentHover)),
			s.FocusVisible(s.BorderWidth(1), s.BorderColor(tok.InfoText)),
			s.Disabled(s.Background(tok.ElementDisabled)),
			s.Cursor(s.CursorPointer),
			s.NoShrink(true),
			motion.TactilePress(),
			ui.Animate(&ui.Transition{Animation: motion.Effective(motion.Micro), Colors: true}),
		).
		Children(func() {
			col := fg
			if disabled() {
				col = tok.TextDisabled
			}
			components.IconBoxSized(icon, tok.IconSm, col)
		})
	if onClick != nil {
		btn.OnClick(onClick)
	}
}
