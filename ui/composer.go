package ui

import (
	"fmt"
	"strings"

	"github.com/LLLin000/AsterUI/agent"
	"github.com/LLLin000/AsterUI/components"
	"github.com/LLLin000/AsterUI/geo"
	"github.com/LLLin000/AsterUI/icons/lucide"
	"github.com/LLLin000/AsterUI/motion"
	"github.com/LLLin000/AsterUI/tokens"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	asternous "github.com/LLLin000/AsterNous"
)

func renderComposer(tok tokens.Tokens, store *ChatStore, cb ChatCallbacks, mobile *ui.Signal[bool]) ui.Element {
	isMobile := func() bool {
		return mobile != nil && mobile.Get()
	}
	hitMin := func() float32 {
		h := float32(tok.ButtonHeight)
		if isMobile() && float32(tok.Spacing48)-float32(tok.Spacing4) > h {
			h = float32(tok.Spacing48) - float32(tok.Spacing4) // 44dp mobile touch target
		}
		return h
	}
	minHeightAttr := s.Dynamic(func() s.Attr {
		return s.MinHeight(hitMin())
	})
	minHitBoxAttr := s.Dynamic(func() s.Attr {
		h := hitMin()
		return s.Of(s.MinWidth(h), s.MinHeight(h))
	})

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

	composerBox := tokens.ApplyComposerFrost(ui.Column(), tok).Style(
		s.Width(s.Fill),
		s.NoShrink(true),
		s.FocusWithin(s.BorderColor(tok.InfoText)),
		ui.Animate(&ui.Transition{Animation: motion.Effective(motion.Micro), Colors: true}),
		s.Padding(float32(tok.Spacing8), float32(tok.Spacing12)),
		s.Gap(float32(tok.Spacing4)),
	)
	composerSize := composerBox.Size()

	return composerBox.Children(func() {
		models := DefaultModelCatalog()
		ui.Show(store.ModelPickerOpen, func() {
			renderComposerModelStrip(tok, store, models, cb.OnSelectModel, minHeightAttr)
		})
		ui.Show(func() bool { return len(store.AttachmentChips.Get()) > 0 }, func() {
			renderComposerAttachments(tok, store)
		})

		var ta *ui.TextAreaElement
		ta = ui.TextArea(store.Input).
			Lines(1, 8).
			Placeholder(func() string {
				if isMobile() {
					return "输入实验设计、配液或分析问题…"
				}
				return "输入实验设计、配液或文献指令…"
			}).
			OnSubmit(send).
			OnTextKey(func(k ui.TextKey) bool {
				if k.Key != ui.KeyEnter || k.Mods != 0 {
					return false
				}
				if ta != nil && ta.Composing() {
					return false
				}
				send()
				return true
			})
		ta.Label("实验指令输入")
		ta.Style(
			s.Width(s.Fill),
			s.Dynamic(func() s.Attr {
				inputMinH := float32(tok.Spacing32) + float32(tok.Spacing4)
				if isMobile() {
					inputMinH = hitMin()
				}
				return s.MinHeight(inputMinH)
			}),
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
							minHitBoxAttr,
							s.FocusVisible(s.BorderWidth(1), s.BorderColor(tok.InfoText)),
						).
						OnClick(cb.OnAttach)
				}
				renderEffortPillZH(tok, store.Effort, minHeightAttr)
				renderModelPill(tok, store, models, cb.OnSelectModel, minHeightAttr, isMobile)
			})

			ui.Row().Style(
				s.Align(s.Center),
				s.Justify(s.End),
				s.Gap(float32(tok.Spacing8)),
				s.Grow(1),
				s.MinWidth(0),
			).Children(func() {
				showUsage := ui.NewMemo(func() bool {
					if isMobile() {
						return false
					}
					w := composerSize.Get().Width
					return w == 0 || w >= 420
				})
				ui.Show(showUsage, func() {
					renderComposerUsage(tok, store.Usage, store.Settings)
				})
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
								minHeightAttr,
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
	case agent.EffortHigh:
		return "深度思考"
	default:
		return "标准"
	}
}

func renderEffortPillZH(tok tokens.Tokens, effort *ui.Signal[agent.EffortLevel], minHAttr s.Attr) {
	if effort == nil {
		return
	}
	isDeep := func() bool { return effort.Get() == agent.EffortHigh }
	ui.ButtonBase().
		Label("切换推理深度").
		Style(
			motion.TactilePress(),
			ui.Animate(&ui.Transition{Animation: motion.Effective(motion.Micro), Colors: true}),
			s.Direction(s.Horizontal),
			s.Align(s.Center),
			s.Justify(s.Center),
			minHAttr,
			s.Gap(float32(tok.Spacing4)),
			s.Padding(0, float32(tok.Spacing8)),
			s.Radius(float32(tok.PillRadius)),
			s.BorderWidth(0),
			s.Dynamic(func() s.Attr {
				if isDeep() {
					return s.Background(tok.InfoBg)
				}
				return s.Background(s.Transparent)
			}),
			s.Hover(s.Background(tok.GhostHover)),
			s.Pressed(s.Background(tok.GhostActive)),
			s.FocusVisible(s.BorderWidth(1), s.BorderColor(tok.InfoText)),
			s.Cursor(s.CursorPointer),
			s.NoShrink(true),
		).
		Children(func() {
			ui.Show(isDeep, func() {
				components.IconBoxSized(lucide.Sparkles(), tok.IconSm, tok.InfoText)
			}, func() {
				components.IconBoxSized(lucide.Sparkles(), tok.IconSm, tok.TextMuted)
			})
			ui.Text(func() string {
				return effortLabelZH(effort.Get())
			}).Style(
				s.FontSize(float32(tok.TextMeta)),
				s.FontWeight(s.Medium),
				s.Dynamic(func() s.Attr {
					if isDeep() {
						return s.TextColor(tok.InfoText)
					}
					return s.TextColor(tok.TextMuted)
				}),
				s.SingleLine(true),
			)
		}).
		OnClick(func() {
			if effort.Peek() == agent.EffortHigh {
				effort.Set(agent.EffortMedium)
			} else {
				effort.Set(agent.EffortHigh)
			}
		})
}

func renderComposerUsage(tok tokens.Tokens, usage *ui.Signal[agent.UsageSnapshot], settings *ui.Signal[SettingsState]) {
	if usage == nil {
		return
	}
	usageFrac := ui.NewMemo(func() float32 {
		u := usage.Get()
		var frac float32
		if u.MaxToolSteps > 0 && u.ToolSteps > 0 {
			frac = float32(u.ToolSteps) / float32(u.MaxToolSteps)
		} else if total := u.InputTokens + u.OutputTokens; total > 0 {
			frac = float32(total) / 128000.0
			if frac < 0.04 {
				frac = 0.04
			}
		}
		if u.BudgetWarning && frac < 0.85 {
			frac = 0.85
		}
		if frac > 1 {
			frac = 1
		}
		return frac
	})
	ui.Row().Style(
		s.Align(s.Center),
		s.Gap(float32(tok.Spacing8)),
		s.Shrink(1),
		s.MinWidth(0),
	).Children(func() {
		ui.DynamicOn(usageFrac.Get, func(frac float32) {
			geo.ProgressRing(
				tok,
				frac,
				geo.WithProgressStyle(geo.StyleRing),
				geo.WithProgressSize(13),
				geo.WithCountdownWarn(frac >= 0.85),
				geo.WithProgressLabel("上下文与步数用量"),
			)
		})
		ui.Text(func() string {
			u := usage.Get()
			mode := agent.UsageCompact
			if settings != nil {
				mode = settings.Get().UsageMode
			}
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
		ui.For(store.AttachmentChips, func(ch agent.AttachmentChip) string { return ch.ID }, func(chip agent.AttachmentChip) {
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
		})
	})
}

func renderModelPill(tok tokens.Tokens, store *ChatStore, models []agent.ModelOption, onSelect func(string), minHAttr s.Attr, isMobile func() bool) {
	activeLabelFn := func() string {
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
		if isMobile() && len([]rune(activeLabel)) > 12 {
			activeLabel = string([]rune(activeLabel)[:11]) + "…"
		}
		return activeLabel
	}

	ui.ButtonBase().
		Label("切换模型").
		Style(
			motion.TactilePress(),
			ui.Animate(&ui.Transition{Animation: motion.Effective(motion.Micro), Colors: true}),
			s.Direction(s.Horizontal),
			s.Align(s.Center),
			s.Justify(s.Center),
			minHAttr,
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
			ui.Text(activeLabelFn).Style(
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

func renderComposerModelStrip(tok tokens.Tokens, store *ChatStore, models []agent.ModelOption, onSelect func(string), minHAttr s.Attr) {
	ui.Row().Style(
		s.Width(s.Fill),
		s.Wrap(true),
		s.Gap(float32(tok.Spacing4)),
		s.Padding(float32(tok.Spacing4), 0),
	).Children(func() {
		for _, m := range models {
			mod := m
			label := mod.Label
			if label == "" {
				label = mod.ID
			}
			isActive := func() bool { return store.SelectedModel.Get() == mod.ID }
			metaTextFn := func() string {
				prof := asternous.DefaultModelProfile(store.Settings.Get().Dialect, mod.ID)
				ctxTag := fmt.Sprintf("%dk", prof.ContextWindow/1000)
				if prof.ContextWindow >= 1000000 {
					ctxTag = "1M"
				}
				parts := []string{ctxTag}
				if mod.SupportsVision {
					parts = append(parts, "视觉")
				}
				if mod.SupportsThinking {
					parts = append(parts, "推理")
				}
				return strings.Join(parts, " · ")
			}
			ui.ButtonBase().
				Label("选择模型 " + label).
				Style(
					motion.TactilePress(),
					ui.Animate(&ui.Transition{Animation: motion.Effective(motion.Micro), Colors: true}),
					s.Direction(s.Horizontal),
					s.Align(s.Center),
					minHAttr,
					s.Gap(float32(tok.Spacing8)),
					s.Padding(0, float32(tok.Spacing8)),
					s.Radius(float32(tok.ControlRadius)),
					s.BorderWidth(1),
					s.Dynamic(func() s.Attr {
						if isActive() {
							return s.Of(s.Background(tok.InfoBg), s.BorderColor(tok.InfoText.Alpha(0.32)))
						}
						return s.Of(s.Background(tok.ElementBg), s.BorderColor(tok.BorderSubtle))
					}),
					s.Hover(s.Background(tok.ElementHover)),
					s.Cursor(s.CursorPointer),
				).
				Children(func() {
					ui.Text(label).Style(
						s.FontSize(float32(tok.TextMeta)),
						s.FontWeight(s.Medium),
						s.Dynamic(func() s.Attr {
							if isActive() {
								return s.TextColor(tok.InfoText)
							}
							return s.TextColor(tok.Text)
						}),
						s.SingleLine(true),
					)
					ui.Text(metaTextFn).Style(
						s.FontSize(float32(tok.TextMeta)),
						s.FontFeatures("tnum"),
						s.TextColor(tok.TextMuted),
						s.SingleLine(true),
					)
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

func composerCircleAction(tok tokens.Tokens, icon *ui.SVG, label string, bg, fg s.Color, sizeFn func() float32, disabled func() bool, onClick func()) {
	btn := ui.ButtonBase().
		Label(label).
		Disabled(disabled).
		Style(
			s.Dynamic(func() s.Attr {
				sz := sizeFn()
				return s.Of(s.Width(sz), s.Height(sz))
			}),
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
			ui.Show(disabled, func() {
				components.IconBoxSized(icon, tok.IconSm, tok.TextDisabled)
			}, func() {
				components.IconBoxSized(icon, tok.IconSm, fg)
			})
		})
	if onClick != nil {
		btn.OnClick(onClick)
	}
}
