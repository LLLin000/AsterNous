package ui

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/LLLin000/AsterUI/agent"
	"github.com/LLLin000/AsterUI/components"
	"github.com/LLLin000/AsterUI/craft"
	"github.com/LLLin000/AsterUI/geo"
	"github.com/LLLin000/AsterUI/icons/lucide"
	"github.com/LLLin000/AsterUI/motion"
	"github.com/LLLin000/AsterUI/tokens"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/LLLin000/AsterNous/pkg/runtime"
)

// renderComposer builds the complete Tern-OMP floating composer stack:
//  1. Activity HUD line (1-line subtle status while running / notice)
//  2. Dual Queue Pills (立即插话 steering & 回合后执行 follow-up)
//  3. Docked Non-Focus-Stealing ErrorBanner (重试 / 切换模型 / 详情 toggle)
//  4. Drop-up `/` command & `@` role autocomplete popover
//  5. Floating Composer Card with 1px->2px real-window top-edge context meter,
//     paste-to-chip collapse, model chip (showing 未登录 · /login when unauthed),
//     geometric Effort Ring chip, tappable context %, and Send/Stop + Steer/Queue.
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
		if store.DraftRefTokens != nil && len(store.DraftRefTokens.Get()) > 0 {
			return true
		}
		return len(store.AttachmentChips.Get()) > 0
	}

	activeApproval := ui.NewMemo(func() activeApprovalState {
		turns := store.Turns.Get()
		for i := len(turns) - 1; i >= 0; i-- {
			if t := turns[i]; t != nil {
				if ap := t.Approval.Get(); ap != nil {
					return activeApprovalState{
						has:    true,
						spec:   *ap,
						forced: store.IsApprovalForced(ap.InterruptID),
					}
				}
			}
		}
		return activeApprovalState{}
	})

	pendingApprovalPeek := func() *agent.ApprovalSpec {
		turns := store.Turns.Peek()
		for i := len(turns) - 1; i >= 0; i-- {
			if t := turns[i]; t != nil {
				if ap := t.Approval.Peek(); ap != nil {
					cp := *ap
					return &cp
				}
			}
		}
		return nil
	}

	queueFollowUp := func() {
		txt := strings.TrimSpace(store.Input.Peek())
		if txt == "" {
			return
		}
		if store.Hooks.OnQueueFollowUp != nil {
			store.Hooks.OnQueueFollowUp(txt)
		} else {
			store.PushFollowUp(txt)
		}
		store.Input.Set("")
		if store.SlashOpen != nil {
			store.SlashOpen.Set(false)
		}
	}

	skipAskUser := func(ap *agent.ApprovalSpec) {
		if ap == nil {
			return
		}
		store.RecordAskUserAnswer(ap.InterruptID, "", true)
		if cb.OnApprove != nil {
			cb.OnApprove(ap.InterruptID, false)
		}
		store.ClearApproval(ap.InterruptID)
	}

	send := func() {
		txt := strings.TrimSpace(store.Input.Peek())
		hasAtts := len(store.AttachmentChips.Peek()) > 0
		hasRefs := store.DraftRefTokens != nil && len(store.DraftRefTokens.Peek()) > 0
		if txt == "" && !hasAtts && !hasRefs {
			return
		}
		// Intercept slash commands before sending to LLM.
		if ExecuteSlashCommand(store, cb, txt) {
			store.Input.Set("")
			store.SaveSessionDraft(store.ActiveSessionID.Peek(), "")
			return
		}
		// Answer ask_user directly or deny-and-steer when an approval is pending.
		if ap := pendingApprovalPeek(); ap != nil && txt != "" {
			if ap.URI == askUserPromptURI {
				if !askUserAllowsFreeform(ap.DiffPreview) {
					return
				}
				store.RecordAskUserAnswer(ap.InterruptID, txt, false)
				if store.Hooks.OnAnswerAskUser != nil {
					store.Hooks.OnAnswerAskUser(ap.InterruptID, txt)
				} else {
					if cb.OnApprove != nil {
						cb.OnApprove(ap.InterruptID, true)
					}
					store.ClearApproval(ap.InterruptID)
				}
				store.Input.Set("")
				store.SaveSessionDraft(store.ActiveSessionID.Peek(), "")
				return
			}
			if store.Hooks.OnDenyAndSteer != nil {
				store.Hooks.OnDenyAndSteer(ap.InterruptID, txt)
			} else {
				if cb.OnApprove != nil {
					cb.OnApprove(ap.InterruptID, false)
				}
				store.ClearApproval(ap.InterruptID)
				if cb.OnSteer != nil {
					cb.OnSteer(txt)
				}
			}
			store.Input.Set("")
			store.SaveSessionDraft(store.ActiveSessionID.Peek(), "")
			return
		}
		if store.Streaming.Peek() {
			if txt != "" {
				if cb.OnSteer != nil {
					cb.OnSteer(txt)
				} else {
					store.PushSteering(txt)
				}
				store.Input.Set("")
				store.SaveSessionDraft(store.ActiveSessionID.Peek(), "")
			}
			return
		}
		store.RecordPromptHistory(txt)
		materialized := store.MaterializePromptWithRefs(txt)
		store.ClearDraftRefs()
		if cb.OnSend != nil {
			cb.OnSend(materialized)
		}
		store.Input.Set("")
		store.SaveSessionDraft(store.ActiveSessionID.Peek(), "")
		if store.SlashOpen != nil {
			store.SlashOpen.Set(false)
		}
	}

	askFreeformHidden := ui.NewMemo(func() bool {
		st := activeApproval.Get()
		return st.has && st.spec.URI == askUserPromptURI && !askUserAllowsFreeform(st.spec.DiffPreview)
	})

	var ta *ui.TextAreaElement
	restoreComposerFocus := func() {
		if ta == nil {
			return
		}
		cur := store.Input.Peek()
		endRune := utf8.RuneCountInString(cur)
		ta.Focus()
		// Flush the new text synchronously into MyGo's textEdit buffer before
		// placing the caret; otherwise the Signal->textEdit Effect runs later
		// and clamps caret to the pre-completion rune count (e.g. right after "@").
		ta.ReplaceText(0, 1<<30, cur)
		ta.SetTextSelection(endRune, endRune)
		if c := tryCurrentUIContext(); c != nil {
			c.Post(func() {
				if ta == nil || store.Input.Peek() != cur {
					return
				}
				ta.Focus()
				ta.SetTextSelection(endRune, endRune)
			})
		}
	}

	return ui.Column().Style(
		s.Width(s.Fill),
		s.Gap(float32(tok.Spacing4)),
		s.NoShrink(true),
	).Children(func() {
		// 0. Alma single-shimmer Subagent Capsule (when delegated subagents exist).
		renderSubagentCapsuleAboveComposer(tok, store)

		// 1. Activity HUD line (subtle 1-line status while running / retry / brief feedback).
		renderComposerHUDLine(tok, store)

		// 2. Dual Queue Pills (steering & follow-up; clicking recalls into composer).
		renderComposerQueuePills(tok, store)

		// 3. Docked Non-Focus-Stealing Error Banner.
		renderComposerErrorBanner(tok, store, cb)

		// 4. KV-Cache-Safe Active Page Context Pill (visible on BOTH desktop AND mobile).
		renderActivePageContextPill(tok, store)

		// 5. Alma Context Ring Popover (~234px right-aligned breakdown + real threshold tick).
		renderContextRingPopover(tok, store, cb)

		// 6. Drop-up `/` command & URI-native `@` reference picker popover.
		renderSlashPopover(tok, store, cb, isMobile, restoreComposerFocus)

		// 7. Floating Composer Card with 1px->2px real-window top-edge context meter
		//    and integrated Obsidian-calm Action Dock (Approval / ask_user).
		composerBox := tokens.ApplyComposerFrost(ui.Column(), tok).Style(
			s.Position(s.Relative),
			s.Width(s.Fill),
			s.NoShrink(true),
			s.FocusWithin(s.BorderColor(tok.Line4)),
			ui.Animate(&ui.Transition{Animation: motion.Effective(motion.Micro), Colors: true}),
			s.Padding(0),
			s.Gap(0),
			s.Overflow(s.Clip),
		)
		composerBox.OnFileDrop(func(files []string) {
			for _, f := range files {
				if err := store.AddFileAttachment(f); err != nil {
					store.GlobalStatus.Set("附件读取失败：" + err.Error())
				}
			}
		})
		composerBox.OnShortcut(0, ui.KeyEscape, func() {
			if store.SlashOpen != nil && store.SlashOpen.Peek() {
				store.SlashOpen.Set(false)
				return
			}
			if store.ContextPopoverOpen != nil && store.ContextPopoverOpen.Peek() {
				store.ContextPopoverOpen.Set(false)
				return
			}
			if store.ActiveSubagentID != nil && store.ActiveSubagentID.Peek() != "" {
				store.ExitSubagentDrillDown()
				return
			}
			if ap := pendingApprovalPeek(); ap != nil && ap.URI == askUserPromptURI {
				skipAskUser(ap)
				return
			}
			if store.Overlay != nil && store.Overlay.Peek() != OverlayNone {
				store.CloseOverlay()
				return
			}
			if store.Streaming.Peek() && cb.OnStop != nil {
				cb.OnStop()
			}
		})

		composerBox.Children(func() {
			// 1px -> 2px Top-Edge Real-Window Context Meter (NO hardcoded 128000!).
			renderTopEdgeContextMeter(tok, store)

			// Integrated Composer Action Dock (Mode A: Approval, Mode B: ask_user).
			renderComposerActionDock(tok, store, cb, activeApproval, minHeightAttr)

			// Composer input + bottom controls bay.
			ui.Column().Style(
				s.Width(s.Fill),
				s.Padding(float32(tok.Spacing8), float32(tok.Spacing12)),
				s.Gap(float32(tok.Spacing4)),
			).Children(func() {
				ui.Show(func() bool { return len(store.Attachments.Get()) > 0 }, func() {
					renderComposerAttachments(tok, store, cb)
				})
				ui.Show(func() bool { return store.DraftRefTokens != nil && len(store.DraftRefTokens.Get()) > 0 }, func() {
					renderComposerDraftRefs(tok, store)
				})

				ui.Show(func() bool { return !askFreeformHidden.Get() }, func() {
					ta = ui.TextArea(store.Input).
						Lines(1, 8).
						Placeholder(func() string {
							if st := activeApproval.Get(); st.has {
								if st.spec.URI == askUserPromptURI {
									return "或直接输入自定义回复…"
								}
								return "输入修改意见将拒绝并引导重写…"
							}
							if store.LearnedHints != nil && store.LearnedHints.Get()["slash"] < 3 {
								return "输入指令，/ 命令，@ 引用..."
							}
							if isMobile() {
								return "输入指令，/ 命令，@ 引用..."
							}
							return "输入实验指令，/ 命令，@ 引用..."
						}).
						OnChange(func() {
							cur := store.Input.Peek()
							syncSlashAutocomplete(store, cur)
							store.ResetPromptHistoryNav()
							store.SaveSessionDraft(store.ActiveSessionID.Peek(), cur)
						}).
						OnPaste(func(text string) bool {
							collapsed, _ := store.PasteMaybeCollapse(text)
							return collapsed
						}).
						OnSubmit(send).
						OnTextKey(func(k ui.TextKey) bool {
							if ta != nil && ta.Composing() {
								if k.Mods&(ui.Cmd|ui.Ctrl|ui.Super) == 0 {
									switch k.Key {
									case ui.KeyEnter, ui.KeyEscape, ui.KeyTab, ui.KeyBackspace, ui.KeyDelete,
										ui.KeyUp, ui.KeyDown, ui.KeyLeft, ui.KeyRight,
										ui.KeyHome, ui.KeyEnd, ui.KeyPageUp, ui.KeyPageDown:
										return true
									}
								}
								return false
							}
							if k.Key == ui.KeyEscape {
								if store.SlashOpen != nil && store.SlashOpen.Peek() {
									store.SlashOpen.Set(false)
									return true
								}
								if store.ContextPopoverOpen != nil && store.ContextPopoverOpen.Peek() {
									store.ContextPopoverOpen.Set(false)
									return true
								}
								if store.ActiveSubagentID != nil && store.ActiveSubagentID.Peek() != "" {
									store.ExitSubagentDrillDown()
									return true
								}
								if ap := pendingApprovalPeek(); ap != nil && ap.URI == askUserPromptURI {
									skipAskUser(ap)
									return true
								}
								if store.Overlay != nil && store.Overlay.Peek() != OverlayNone {
									store.CloseOverlay()
									return true
								}
								if store.Streaming.Peek() && cb.OnStop != nil {
									cb.OnStop()
									return true
								}
								return false
							}
							// `/` and `@` popover keyboard navigation (↑/↓ moves selection, Enter/Tab picks without sending).
							if (ta == nil || !ta.Composing()) && store.SlashOpen != nil && store.SlashOpen.Peek() {
								if HandleSlashPopoverKey(store, cb, k.Key, k.Mods) {
									if k.Key == ui.KeyEnter || k.Key == ui.KeyTab {
										restoreComposerFocus()
									}
									return true
								}
							}
							// ↑ / ↓ prompt history navigation when input is empty or on first/last line.
							if k.Mods == 0 && (k.Key == ui.KeyUp || k.Key == ui.KeyDown) {
								if (ta != nil && ta.Composing()) || (store.SlashOpen != nil && store.SlashOpen.Peek()) {
									return false
								}
								cur := store.Input.Peek()
								runes := []rune(cur)
								if k.Key == ui.KeyUp {
									atFirstLine := cur == "" || !strings.Contains(cur, "\n")
									if !atFirstLine && ta != nil {
										start, _ := ta.TextSelection()
										if start >= 0 && start <= len(runes) {
											atFirstLine = !strings.Contains(string(runes[:start]), "\n")
										}
									}
									if atFirstLine {
										_, ok := store.NavigatePromptHistory(-1)
										return ok
									}
								} else if k.Key == ui.KeyDown && store.IsNavigatingHistory() {
									atLastLine := cur == "" || !strings.Contains(cur, "\n")
									if !atLastLine && ta != nil {
										_, end := ta.TextSelection()
										if end >= 0 && end <= len(runes) {
											atLastLine = !strings.Contains(string(runes[end:]), "\n")
										}
									}
									if atLastLine {
										_, ok := store.NavigatePromptHistory(1)
										return ok
									}
								}
								return false
							}
							if k.Key != ui.KeyEnter {
								return false
							}
							if ta != nil && ta.Composing() {
								return true
							}
							if k.Mods == ui.Ctrl && store.Streaming.Peek() {
								queueFollowUp()
								return true
							}
							if k.Mods != 0 {
								return false
							}
							send()
							return true
						})
					ta.OnKey(func(k ui.KeyEvent) bool {
						if ta == nil || !ta.Composing() {
							return false
						}
						// Intercept leaked raw control/edit keys during IME composition BEFORE
						// TextArea's default editKey (which otherwise inserts '\n' on Enter,
						// deletes committed prefix on Backspace, or lets Escape dismiss popups).
						if k.Mods&(ui.Cmd|ui.Ctrl|ui.Super) != 0 {
							return false
						}
						switch k.Key {
						case ui.KeyEnter, ui.KeyEscape, ui.KeyTab, ui.KeyBackspace, ui.KeyDelete,
							ui.KeyUp, ui.KeyDown, ui.KeyLeft, ui.KeyRight,
							ui.KeyHome, ui.KeyEnd, ui.KeyPageUp, ui.KeyPageDown:
							return true
						}
						return false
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
					if store.FocusComposerSeq != nil {
						ui.Effect(func() {
							seq := store.FocusComposerSeq.Get()
							if seq <= 0 || int64(seq) == store.lastHandledFocusSeq.Load() || ta == nil {
								return
							}
							store.lastHandledFocusSeq.Store(int64(seq))
							restoreComposerFocus()
						})
					}
				}, func() {
					ui.Text("请从上方选项中选择（按 Esc 可跳过）").Style(
						s.FontSize(float32(tok.TextMeta)),
						s.TextColor(tok.TextPlaceholder),
						s.Padding(float32(tok.Spacing4), float32(tok.Spacing4)),
					)
				})

				ui.Row().Style(
					s.Width(s.Fill),
					s.Align(s.Center),
					s.Justify(s.SpaceBetween),
					s.Gap(float32(tok.Spacing4)),
				).Children(func() {
					ui.Row().Style(
						s.Align(s.Center),
						s.Gap(float32(tok.Spacing4)),
						s.Shrink(1),
						s.MinWidth(0),
					).Children(func() {
						if cb.OnAttach != nil {
							components.IconButton(lucide.Paperclip(), "添加附件或图片", components.ButtonGhost).
								Style(
									minHitBoxAttr,
									s.FocusVisible(s.BorderWidth(1), s.BorderColor(tok.Line4)),
								).
								OnClick(cb.OnAttach)
						}
						// Tern combined [深度环 | 模型名 ▾] chip.
						renderCombinedEffortModelChip(tok, store, minHeightAttr, isMobile)
					})

					ui.Row().Style(
						s.Align(s.Center),
						s.Justify(s.End),
						s.Gap(float32(tok.Spacing4)),
						s.NoShrink(true),
					).Children(func() {
						// Alma calm muted-earth Context Ring chip (toggles compact ~234px popover).
						renderAlmaContextRingChip(tok, store, minHeightAttr, isMobile)

						ui.Show(store.Streaming, func() {
							ui.Row().Style(
								s.Align(s.Center),
								s.Gap(float32(tok.Spacing4)),
								ui.Animate(&ui.Transition{Animation: motion.Snappy, Opacity: true, Pose: true}),
							).Children(func() {
								ui.Show(func() bool { return strings.TrimSpace(store.Input.Get()) != "" }, func() {
									mobileCompactPad := s.Dynamic(func() s.Attr {
										if isMobile() {
											return s.Padding(0, float32(tok.Spacing8))
										}
										return s.Padding(0, float32(tok.Spacing12))
									})
									components.ButtonWith("插话", components.ButtonOptions{
										Variant: components.ButtonOutline,
									}).Style(
										minHeightAttr,
										mobileCompactPad,
										s.Radius(float32(tok.ControlRadius)),
									).OnClick(send)
									// "排队" visible on BOTH desktop AND mobile!
									components.ButtonWith("排队", components.ButtonOptions{
										Variant: components.ButtonGhost,
									}).Style(
										minHeightAttr,
										mobileCompactPad,
										s.Radius(float32(tok.ControlRadius)),
									).OnClick(queueFollowUp)
								})
								composerCircleAction(tok, lucide.Square(), "停止生成", tok.DangerBg, tok.Danger.Alpha(0.24), tok.DangerText, hitMin, func() bool { return false }, func() {
									if cb.OnStop != nil {
										cb.OnStop()
									}
								})
							})
						}, func() {
							composerCircleAction(tok, lucide.ArrowUp(), "发送", tok.Accent, tok.AccentHover, tok.AccentText, hitMin, func() bool {
								return !hasPayload()
							}, send)
						})
					})
				})
			})
		})
	})
}

type activeApprovalState struct {
	has    bool
	spec   agent.ApprovalSpec
	forced bool
}

type askUserPromptSpec struct {
	Question      string   `json:"question"`
	Options       []string `json:"options"`
	MultiSelect   bool     `json:"multi_select"`
	AllowFreeform *bool    `json:"allow_freeform,omitempty"`
	DefaultValue  string   `json:"default_value"`
}

func parseAskUserPrompt(raw string) askUserPromptSpec {
	var p askUserPromptSpec
	if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &p); err == nil {
		p.Question = strings.TrimSpace(p.Question)
		p.DefaultValue = strings.TrimSpace(p.DefaultValue)
		if len(p.Options) > 0 {
			clean := make([]string, 0, len(p.Options))
			for _, o := range p.Options {
				if t := strings.TrimSpace(o); t != "" {
					clean = append(clean, t)
				}
			}
			p.Options = clean
		}
	}
	if p.Question == "" {
		if t := strings.TrimSpace(raw); t != "" && !strings.HasPrefix(t, "{") {
			p.Question = t
		} else {
			p.Question = "请选择或补充说明"
		}
	}
	return p
}

func askUserAllowsFreeform(raw string) bool {
	p := parseAskUserPrompt(raw)
	if p.AllowFreeform != nil {
		return *p.AllowFreeform
	}
	return true
}

func humanApprovalTargetZH(rawURI string) string {
	u := strings.TrimSpace(rawURI)
	if u == "" {
		return ""
	}
	low := strings.ToLower(u)
	switch {
	case strings.HasPrefix(low, "asterml://"):
		return "当前实验文档"
	case strings.HasPrefix(low, "vault://"):
		rel := strings.TrimPrefix(strings.TrimPrefix(u[len("vault://"):], "file/"), "/")
		if rel == "" || rel == "files" || rel == "index" {
			return "工作区文件"
		}
		return "实验文件 · " + rel
	case strings.HasPrefix(low, "vivarium://"):
		rest := strings.TrimLeft(u[len("vivarium://"):], "/")
		rest = strings.TrimPrefix(rest, "cage/")
		rest = strings.TrimPrefix(rest, "cages/")
		if rest == "" || rest == "cages" {
			return "动物房记录"
		}
		return "动物笼位 · " + rest
	case strings.HasPrefix(low, "pantry://"):
		rest := strings.TrimLeft(u[len("pantry://"):], "/")
		rest = strings.TrimPrefix(rest, "item/")
		rest = strings.TrimPrefix(rest, "items/")
		rest = strings.TrimPrefix(rest, "box/")
		rest = strings.TrimPrefix(rest, "boxes/")
		if rest == "" || rest == "items" || rest == "boxes" {
			return "储藏室库存"
		}
		return "储藏室 · " + rest
	case strings.HasPrefix(low, "run://"):
		return "实验执行记录"
	case strings.HasPrefix(low, "calendar://"):
		return "实验日程"
	case strings.HasPrefix(low, "gallery://"):
		return "实验图库"
	case strings.HasPrefix(low, "krt://"):
		return "关键资源表"
	case strings.HasPrefix(low, "cfg://"):
		return "工作区配置"
	case strings.HasPrefix(low, "eval://"):
		return "脚本执行"
	default:
		return u
	}
}

func renderComposerActionDock(
	tok tokens.Tokens,
	store *ChatStore,
	cb ChatCallbacks,
	activeApproval *ui.Memo[activeApprovalState],
	minHeightAttr s.Attr,
) {
	hasApproval := ui.NewMemo(func() bool {
		return activeApproval.Get().has
	})
	ui.Show(hasApproval, func() {
		ui.Dynamic(func() {
			st := activeApproval.Get()
			if !st.has {
				return
			}
			sp := st.spec
			ui.Column().Style(
				s.Width(s.Fill),
				s.NoShrink(true),
				s.Background(tok.Fill1),
			).Children(func() {
				if sp.URI == askUserPromptURI {
					renderComposerAskUserDock(tok, store, cb, sp, minHeightAttr)
				} else {
					renderComposerApprovalDock(tok, store, cb, sp, st.forced, minHeightAttr)
				}
				components.HairlineDivider()
			})
		})
	})
}

func renderComposerApprovalDock(
	tok tokens.Tokens,
	store *ChatStore,
	cb ChatCallbacks,
	sp agent.ApprovalSpec,
	forced bool,
	minHeightAttr s.Attr,
) {
	onApproveOnce := func() {
		if sp.ModeLab || !store.IsApprovalArmed(sp.InterruptID, time.Now()) {
			return
		}
		if cb.OnApprove != nil {
			cb.OnApprove(sp.InterruptID, true)
		}
		store.ClearApproval(sp.InterruptID)
	}
	onApproveSession := func() {
		if forced || sp.ModeLab || !store.IsApprovalArmed(sp.InterruptID, time.Now()) {
			return
		}
		if store.Hooks.OnApproveSession != nil {
			store.Hooks.OnApproveSession(sp.InterruptID)
			return
		}
		if cb.OnApprove != nil {
			cb.OnApprove(sp.InterruptID, true)
		}
		store.ClearApproval(sp.InterruptID)
	}
	onDeny := func() {
		if cb.OnApprove != nil {
			cb.OnApprove(sp.InterruptID, false)
		}
		store.ClearApproval(sp.InterruptID)
	}

	ui.Column().Style(
		s.Width(s.Fill),
		s.Gap(float32(tok.Spacing8)),
		s.Padding(float32(tok.Spacing8), float32(tok.Spacing12)),
	).Children(func() {
		// Row 1: calm warning/status line + optional target pill (full width, never collides with buttons).
		ui.Row().Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Gap(float32(tok.Spacing8)),
			s.MinWidth(0),
		).Children(func() {
			if sp.ModeLab {
				components.IconBoxSized(lucide.ShieldAlert(), tok.IconSm, tok.InfoText)
				ui.Text("实验执行中，方案已锁定只读").Style(
					s.FontSize(float32(tok.TextMeta)),
					s.FontWeight(s.Medium),
					s.TextColor(tok.InfoText),
					s.SingleLine(true),
					s.Ellipsis("…"),
					s.Shrink(1),
					s.MinWidth(0),
				)
			} else if forced {
				components.IconBoxSized(lucide.ShieldAlert(), tok.IconSm, tok.WarningText)
				ui.Text("不可逆操作 · 需手动确认").Style(
					s.FontSize(float32(tok.TextMeta)),
					s.FontWeight(s.Semibold),
					s.TextColor(tok.WarningText),
					s.SingleLine(true),
					s.NoShrink(true),
				)
			} else {
				components.IconBoxSized(lucide.FileDiff(), tok.IconSm, tok.TextMuted)
				ui.Text("等待确认").Style(
					s.FontSize(float32(tok.TextMeta)),
					s.FontWeight(s.Semibold),
					s.TextColor(tok.Text),
					s.SingleLine(true),
					s.NoShrink(true),
				)
			}
			if targetLabel := humanApprovalTargetZH(sp.URI); targetLabel != "" {
				ui.Box().Style(
					s.Padding(0, float32(tok.Spacing8)),
					s.MinHeight(float32(tok.Spacing20)),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Radius(float32(tok.ControlRadius)),
					s.Background(tok.Surface),
					s.BorderWidth(1),
					s.BorderColor(tok.Line1),
					s.Shrink(1),
					s.MinWidth(0),
					s.Overflow(s.Clip),
				).Children(func() {
					ui.Text(targetLabel).Style(
						s.FontSize(float32(tok.TextMeta)),
						s.TextColor(tok.TextMuted),
						s.SingleLine(true),
						s.Ellipsis("…"),
						s.MinWidth(0),
					)
				})
			}
		})

		// Row 2: action buttons right-aligned with clean Spacing8 gap, zero overlap at 280px-340px width.
		ui.Row().Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Justify(s.End),
			s.Wrap(true),
			s.Gap(float32(tok.Spacing8)),
		).Children(func() {
			components.ButtonWith("拒绝并纠偏", components.ButtonOptions{
				Variant: components.ButtonGhost,
			}).Style(
				minHeightAttr,
				s.Radius(float32(tok.ControlRadius)),
			).OnClick(onDeny)

			if !forced {
				sessionBtn := components.ButtonWith("本会话允许", components.ButtonOptions{
					Variant: components.ButtonSecondary,
				}).Style(
					minHeightAttr,
					s.Radius(float32(tok.ControlRadius)),
				).OnClick(onApproveSession)
				if sp.ModeLab {
					sessionBtn.Disabled(true)
				}
			}

			onceBtn := components.ButtonWith("批准一次", components.ButtonOptions{
				Variant: components.ButtonPrimary,
			}).Style(
				minHeightAttr,
				s.Radius(float32(tok.ControlRadius)),
			).OnClick(onApproveOnce)

			if sp.ModeLab {
				onceBtn.Disabled(true)
			}
		})
	})
}

func renderComposerAskUserDock(
	tok tokens.Tokens,
	store *ChatStore,
	cb ChatCallbacks,
	sp agent.ApprovalSpec,
	minHeightAttr s.Attr,
) {
	prompt := parseAskUserPrompt(sp.DiffPreview)

	submitAnswer := func(answer string) {
		ans := strings.TrimSpace(answer)
		if ans == "" {
			return
		}
		store.RecordAskUserAnswer(sp.InterruptID, ans, false)
		if store.Hooks.OnAnswerAskUser != nil {
			store.Hooks.OnAnswerAskUser(sp.InterruptID, ans)
			return
		}
		if cb.OnApprove != nil {
			cb.OnApprove(sp.InterruptID, true)
		}
		store.ClearApproval(sp.InterruptID)
	}

	onSkip := func() {
		store.RecordAskUserAnswer(sp.InterruptID, "", true)
		if cb.OnApprove != nil {
			cb.OnApprove(sp.InterruptID, false)
		}
		store.ClearApproval(sp.InterruptID)
	}

	ui.Column().Style(
		s.Width(s.Fill),
		s.Padding(float32(tok.Spacing8), float32(tok.Spacing12)),
		s.Gap(float32(tok.Spacing8)),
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
				components.IconBoxSized(lucide.CircleQuestionMark(), tok.IconSm, tok.TextMuted)
				ui.Text(prompt.Question).Style(
					s.FontSize(float32(tok.TextData)),
					s.FontWeight(s.Semibold),
					s.TextColor(tok.Text),
					s.Grow(1),
					s.MinWidth(0),
				)
			})
			components.ButtonWith("跳过", components.ButtonOptions{
				Variant: components.ButtonGhost,
			}).Style(
				minHeightAttr,
				s.Radius(float32(tok.ControlRadius)),
				s.NoShrink(true),
			).OnClick(onSkip)
		})

		if len(prompt.Options) > 0 {
			if prompt.MultiSelect {
				initial := make(map[string]bool)
				if prompt.DefaultValue != "" {
					initial[prompt.DefaultValue] = true
				}
				selected := ui.NewSignalFunc(initial, nil)

				ui.Row().Style(
					s.Width(s.Fill),
					s.Wrap(true),
					s.Align(s.Center),
					s.Gap(float32(tok.Spacing8)),
				).Children(func() {
					for _, rawOpt := range prompt.Options {
						opt := rawOpt
						isSel := func() bool {
							return selected.Get()[opt]
						}
						ui.ButtonBase().
							Label(opt).
							Style(
								motion.TactilePress(),
								ui.Animate(&ui.Transition{Animation: motion.Effective(motion.Micro), Colors: true}),
								s.Direction(s.Horizontal),
								s.Align(s.Center),
								s.Justify(s.Center),
								minHeightAttr,
								s.Gap(float32(tok.Spacing4)),
								s.Padding(0, float32(tok.Spacing12)),
								s.Radius(float32(tok.PillRadius)),
								s.BorderWidth(1),
								s.Dynamic(func() s.Attr {
									if isSel() {
										return s.Of(s.Background(tok.SelectedRow), s.BorderColor(tok.Line4))
									}
									return s.Of(s.Background(tok.Surface), s.BorderColor(tok.Line2))
								}),
								s.Hover(s.Background(tok.Elevated), s.BorderColor(tok.Line3)),
								s.FocusVisible(s.BorderWidth(1), s.BorderColor(tok.Line4)),
								s.Cursor(s.CursorPointer),
							).
							Children(func() {
								ui.Show(isSel, func() {
									components.IconBoxSized(lucide.Check(), tok.IconSm, tok.Text)
								})
								ui.Text(opt).Style(
									s.FontSize(float32(tok.TextMeta)),
									s.Dynamic(func() s.Attr {
										if isSel() {
											return s.Of(s.FontWeight(s.Semibold), s.TextColor(tok.Text))
										}
										return s.Of(s.FontWeight(s.Medium), s.TextColor(tok.Text))
									}),
									s.SingleLine(true),
								)
							}).
							OnClick(func() {
								cur := selected.Peek()
								next := make(map[string]bool, len(cur)+1)
								for k, v := range cur {
									next[k] = v
								}
								if next[opt] {
									delete(next, opt)
								} else {
									next[opt] = true
								}
								selected.Set(next)
							})
					}

					components.ButtonWith("确认选择", components.ButtonOptions{
						Variant: components.ButtonPrimary,
					}).Style(
						minHeightAttr,
						s.Radius(float32(tok.PillRadius)),
					).Disabled(func() bool {
						return len(selected.Get()) == 0
					}).OnClick(func() {
						cur := selected.Peek()
						var chosen []string
						for _, opt := range prompt.Options {
							if cur[opt] {
								chosen = append(chosen, opt)
							}
						}
						submitAnswer(strings.Join(chosen, "、"))
					})
				})
			} else {
				ui.Row().Style(
					s.Width(s.Fill),
					s.Wrap(true),
					s.Align(s.Center),
					s.Gap(float32(tok.Spacing8)),
				).Children(func() {
					for _, rawOpt := range prompt.Options {
						opt := rawOpt
						isDefault := prompt.DefaultValue != "" && opt == prompt.DefaultValue
						bg := tok.Surface
						border := tok.Line2
						weight := s.Medium
						if isDefault {
							bg = tok.SelectedRow
							border = tok.Line4
							weight = s.Semibold
						}
						ui.ButtonBase().
							Label(opt).
							Style(
								motion.TactilePress(),
								ui.Animate(&ui.Transition{Animation: motion.Effective(motion.Micro), Colors: true}),
								s.Direction(s.Horizontal),
								s.Align(s.Center),
								s.Justify(s.Center),
								minHeightAttr,
								s.Gap(float32(tok.Spacing4)),
								s.Padding(0, float32(tok.Spacing12)),
								s.Radius(float32(tok.PillRadius)),
								s.Background(bg),
								s.BorderWidth(1),
								s.BorderColor(border),
								s.Hover(s.Background(tok.Elevated), s.BorderColor(tok.Line3)),
								s.FocusVisible(s.BorderWidth(1), s.BorderColor(tok.Line4)),
								s.Cursor(s.CursorPointer),
							).
							Children(func() {
								if isDefault {
									components.IconBoxSized(lucide.Check(), tok.IconSm, tok.Text)
								}
								ui.Text(opt).Style(
									s.FontSize(float32(tok.TextMeta)),
									s.FontWeight(weight),
									s.TextColor(tok.Text),
									s.SingleLine(true),
								)
							}).
							OnClick(func() {
								submitAnswer(opt)
							})
					}
				})
			}
		}
	})
}

func renderComposerHUDLine(tok tokens.Tokens, store *ChatStore) {
	hasHUD := ui.NewMemo(func() bool {
		return store.Streaming.Get() || strings.TrimSpace(store.GlobalStatus.Get()) != ""
	})
	ui.Show(hasHUD, func() {
		ui.Row().Style(
			s.Width(s.Fill),
			s.MinHeight(float32(tok.Spacing24)),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Padding(0, float32(tok.Spacing8)),
			s.Gap(float32(tok.Spacing8)),
		).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(float32(tok.Spacing8)), s.Grow(1), s.MinWidth(0)).Children(func() {
				ui.Show(store.Streaming, func() {
					geo.ProgressRing(
						tok,
						0.62,
						geo.WithProgressStyle(geo.StyleRing),
						geo.WithProgressSize(float32(tok.Spacing12)),
						geo.WithProgressColor(tok.TextMuted),
						geo.WithProgressLabel("执行中"),
					)
				})
				ui.Text(func() string {
					if store.Streaming.Get() {
						if st := strings.TrimSpace(store.GlobalStatus.Get()); st != "" {
							return st
						}
						return "正在分析并生成响应…"
					}
					return store.GlobalStatus.Get()
				}).Style(
					s.FontSize(float32(tok.TextMeta)),
					s.FontFeatures("tnum"),
					s.TextColor(tok.TextMuted),
					s.SingleLine(true),
					s.Ellipsis("…"),
				)
			})
			ui.Show(func() bool { return !store.Streaming.Get() && store.GlobalStatus.Get() != "" }, func() {
				ui.ButtonBase().
					Label("清除提示").
					Style(
						s.Padding(0, float32(tok.Spacing4)),
						s.Background(s.Transparent),
						s.BorderWidth(0),
						s.Cursor(s.CursorPointer),
					).
					Children(func() {
						components.IconBoxSized(lucide.X(), tok.IconSm, tok.TextPlaceholder)
					}).
					OnClick(func() { store.GlobalStatus.Set("") })
			})
		})
	})
}

func renderComposerQueuePills(tok tokens.Tokens, store *ChatStore) {
	hasQueue := ui.NewMemo(func() bool {
		return len(store.PendingSteerings.Get()) > 0 || len(store.PendingFollowUps.Get()) > 0
	})
	ui.Show(hasQueue, func() {
		ui.Column().Style(
			s.Width(s.Fill),
			s.Gap(float32(tok.Spacing4)),
		).Children(func() {
			ui.Dynamic(func() {
				for i, msg := range store.PendingSteerings.Get() {
					idx, txt := i, msg
					remove := func() {
						if store.Hooks.OnRemoveSteering != nil {
							store.Hooks.OnRemoveSteering(idx)
						} else {
							store.RemoveSteering(idx)
						}
					}
					renderQueueChipRow(tok, "立即插话", txt, lucide.CornerDownLeft(), func() {
						remove()
						store.Input.Set(txt)
					}, remove)
				}
				for i, msg := range store.PendingFollowUps.Get() {
					idx, txt := i, msg
					remove := func() {
						if store.Hooks.OnRemoveFollowUp != nil {
							store.Hooks.OnRemoveFollowUp(idx)
						} else {
							store.RemoveFollowUp(idx)
						}
					}
					renderQueueChipRow(tok, "回合后执行", txt, lucide.Clock(), func() {
						remove()
						store.Input.Set(txt)
					}, remove)
				}
			})
		})
	})
}

func renderQueueChipRow(tok tokens.Tokens, kindLabel, text string, icon *ui.SVG, onRecall, onRemove func()) {
	ui.Row().Style(
		s.Width(s.Fill),
		s.MinHeight(float32(tok.Spacing24+tok.Spacing4)),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.Gap(float32(tok.Spacing8)),
		s.Padding(0, float32(tok.Spacing8)),
		s.Radius(float32(tok.ControlRadius)),
		s.Background(tok.Fill2),
	).Children(func() {
		ui.ButtonBase().
			Label("编辑排队消息 " + text).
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
				components.IconBoxSized(icon, tok.IconSm, tok.TextMuted)
				ui.Text(kindLabel).Style(
					s.FontSize(float32(tok.TextMeta)),
					s.FontWeight(s.Medium),
					s.TextColor(tok.TextMuted),
					s.SingleLine(true),
					s.NoShrink(true),
				)
				ui.Text(text).Style(
					s.FontSize(float32(tok.TextMeta)),
					s.TextColor(tok.Text),
					s.SingleLine(true),
					s.Ellipsis("…"),
					s.MinWidth(0),
				)
			}).
			OnClick(onRecall)

		ui.ButtonBase().
			Label("移除排队消息").
			Style(
				s.Padding(0, float32(tok.Spacing4)),
				s.Radius(float32(tok.ControlRadius)),
				s.Background(s.Transparent),
				s.BorderWidth(0),
				s.Hover(s.Background(tok.ElementHover)),
				s.Cursor(s.CursorPointer),
				s.NoShrink(true),
			).
			Children(func() {
				components.IconBoxSized(lucide.X(), tok.IconSm, tok.TextMuted)
			}).
			OnClick(onRemove)
	})
}

func renderComposerErrorBanner(tok tokens.Tokens, store *ChatStore, cb ChatCallbacks) {
	if store.LastError == nil {
		return
	}
	ui.Show(func() bool { return store.LastError.Get() != nil }, func() {
		ui.Dynamic(func() {
			errObj := store.LastError.Get()
			if errObj == nil {
				return
			}
			badge, headline, details := humanizeRuntimeError(errObj.Code, errObj.Headline)
			if errObj.Details != "" && details == "" {
				_, _, d2 := humanizeRuntimeError(errObj.Code, errObj.Details)
				if d2 != "" {
					details = d2
				} else if !containsEngineeringJargon(errObj.Details) {
					details = errObj.Details
				}
			}
			ui.Column().Style(
				s.Width(s.Fill),
				s.Padding(float32(tok.Spacing8), float32(tok.Spacing12)),
				s.Gap(float32(tok.Spacing4)),
				s.Radius(float32(tok.ControlRadius)),
				s.Background(tok.DangerBg),
				s.BorderWidth(1),
				s.BorderColor(tok.Danger.Alpha(0.22)),
			).Children(func() {
				ui.Row().Style(
					s.Width(s.Fill),
					s.Align(s.Center),
					s.Justify(s.SpaceBetween),
					s.Gap(float32(tok.Spacing8)),
					s.Wrap(true),
				).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(float32(tok.Spacing8)), s.Grow(1), s.MinWidth(0)).Children(func() {
						if badge != "" {
							renderRinglessBadge(tok, badge, "danger")
						}
						ui.Text(headline).Style(
							s.FontSize(float32(tok.TextMeta)),
							s.FontWeight(s.Medium),
							s.TextColor(tok.DangerText),
							s.SingleLine(true),
							s.Ellipsis("…"),
						)
					})
					ui.Row().Style(s.Align(s.Center), s.Gap(float32(tok.Spacing4)), s.NoShrink(true)).Children(func() {
						if details != "" {
							components.ButtonWith(func() string {
								if store.ErrorExpanded.Get() {
									return "收起"
								}
								return "详情"
							}, components.ButtonOptions{Variant: components.ButtonGhost}).
								Style(s.Radius(float32(tok.ControlRadius))).
								OnClick(func() { store.ErrorExpanded.Set(!store.ErrorExpanded.Peek()) })
						}
						if errObj.RetryPrompt != "" {
							components.ButtonWith("重试", components.ButtonOptions{Variant: components.ButtonSecondary}).
								Style(s.Radius(float32(tok.ControlRadius))).
								OnClick(func() {
									prompt := errObj.RetryPrompt
									store.ClearLastError()
									if store.Hooks.OnRetryLast != nil {
										store.Hooks.OnRetryLast(prompt)
									} else if cb.OnSend != nil {
										cb.OnSend(prompt)
									}
								})
						}
						components.ButtonWith("切换模型", components.ButtonOptions{Variant: components.ButtonGhost}).
							Style(s.Radius(float32(tok.ControlRadius))).
							OnClick(func() {
								store.OpenOverlay(OverlayModel)
							})
						components.IconButton(lucide.X(), "关闭错误提示", components.ButtonGhost).
							OnClick(store.ClearLastError)
					})
				})

				ui.Show(func() bool { return details != "" && store.ErrorExpanded.Get() }, func() {
					ui.Text(details).Selectable().Style(
						s.FontSize(float32(tok.TextMeta)),
						s.TextColor(tok.DangerText),
					)
				})
			})
		})
	})
}

func renderTopEdgeContextMeter(tok tokens.Tokens, store *ChatStore) {
	fracMemo := ui.NewMemo(func() float32 {
		_ = store.SelectedModel.Get()
		_ = store.Usage.Get()
		if store.ActiveContextTokens != nil {
			_ = store.ActiveContextTokens.Get()
		}
		_ = store.Streaming.Get()
		_ = store.Settings.Get()
		_ = store.Turns.Get()
		return store.ContextFraction()
	})

	ui.Box().Style(
		s.Position(s.Absolute),
		s.Top(0),
		s.Left(float32(tok.Spacing12)),
		s.Right(float32(tok.Spacing12)),
		s.ZIndex(2),
		s.Height(1),
		s.Background(tok.Line1),
		s.Hover(s.Height(2)),
		s.Overflow(s.Clip),
	).Children(func() {
		ui.Dynamic(func() {
			frac := fracMemo.Get()
			streaming := store.Streaming.Get()
			pct := frac * 100
			if streaming && pct < 24 {
				pct = 24
			} else if frac > 0 && pct < 1 {
				pct = 1
			}
			col := tok.Text.Alpha(0.42)
			if streaming {
				col = tok.Text
			} else if frac >= 0.85 {
				col = tok.Danger
			} else if frac >= 0.60 {
				col = tok.Warning
			}
			ui.Box().Style(
				s.Height(s.Fill),
				s.Width(s.Percent(pct)),
				s.Background(col),
				ui.Animate(&ui.Transition{Animation: motion.Effective(motion.Micro), Colors: true}),
			)
		})
	})
}

func isSelfPageContextURI(pageKind, rawURI string) bool {
	k := strings.ToLower(strings.TrimSpace(pageKind))
	switch k {
	case "editor", "run", "doc", "file_preview", "krt", "home", "settings":
		return true
	}
	u := strings.ToLower(strings.TrimSpace(rawURI))
	return strings.HasPrefix(u, "vault://") || strings.HasPrefix(u, "krt://")
}

// FormatActivePageContextLabel builds a concise, pure Chinese researcher label
// for the KV-cache-safe Active Page Context Pill above the composer.
func FormatActivePageContextLabel(page runtime.ActivePageContext) string {
	if page.IsZero() {
		return ""
	}
	base := strings.TrimSpace(page.PageTitle)
	if base == "" && strings.TrimSpace(page.DocPath) != "" {
		p := strings.ReplaceAll(strings.TrimSpace(page.DocPath), "\\", "/")
		if idx := strings.LastIndexByte(p, '/'); idx >= 0 {
			base = p[idx+1:]
		} else {
			base = p
		}
	}
	if base == "" {
		switch strings.ToLower(strings.TrimSpace(page.PageKind)) {
		case "vivarium", "cage":
			base = "动物房"
		case "pantry":
			base = "试剂库"
		case "calendar":
			base = "实验日程"
		case "gallery":
			base = "实验图库"
		case "krt":
			base = "关键资源表"
		case "run":
			base = "台面执行"
		case "file_preview":
			base = "文件预览"
		default:
			base = "当前页面"
		}
	}
	var parts []string
	parts = append(parts, base)
	if sum := strings.TrimSpace(page.SelectedSummary); sum != "" {
		parts = append(parts, sum)
	} else if len(page.SelectedURIs) > 1 || (len(page.SelectedURIs) == 1 && !isSelfPageContextURI(page.PageKind, page.SelectedURIs[0])) {
		parts = append(parts, fmt.Sprintf("已选 %d 项", len(page.SelectedURIs)))
	}
	if step := strings.TrimSpace(page.FocusStep); step != "" {
		parts = append(parts, step)
	}
	return strings.Join(parts, " · ")
}

func activePageContextIcon(page runtime.ActivePageContext) *ui.SVG {
	switch strings.ToLower(strings.TrimSpace(page.PageKind)) {
	case "pantry":
		return lucide.FlaskConical()
	case "vivarium", "cage":
		return lucide.Box()
	case "calendar":
		return lucide.Calendar()
	case "gallery":
		return lucide.Image()
	case "krt":
		return lucide.Table2()
	case "run":
		return lucide.Play()
	case "file_preview":
		return lucide.FileText()
	default:
		return lucide.FileText()
	}
}

func renderActivePageContextPill(tok tokens.Tokens, store *ChatStore) {
	if store == nil || store.ActivePageContext == nil {
		return
	}
	showPill := ui.NewMemo(func() bool {
		if store.ContextDetached != nil && store.ContextDetached.Get() {
			return false
		}
		page := store.ActivePageContext.Get()
		if page.IsZero() {
			return false
		}
		// Avoid showing the same filename twice within 100px when SendFileToNous
		// has already staged this exact file URI as a DraftRefTokens chip.
		if store.DraftRefTokens != nil && strings.TrimSpace(page.SelectedSummary) == "" && strings.TrimSpace(page.FocusStep) == "" && len(page.SelectedURIs) == 1 {
			pageURI := strings.TrimSpace(page.SelectedURIs[0])
			if pageURI != "" {
				for _, ref := range store.DraftRefTokens.Get() {
					if strings.EqualFold(strings.TrimSpace(ref.URI), pageURI) {
						return false
					}
				}
			}
		}
		return true
	})
	ui.Show(showPill, func() {
		ui.Dynamic(func() {
			page := store.ActivePageContext.Get()
			lbl := FormatActivePageContextLabel(page)
			if lbl == "" {
				return
			}
			ui.Row().Style(
				s.Width(s.Fill),
				s.Align(s.Center),
				s.Justify(s.Start),
				s.NoShrink(true),
			).Children(func() {
				ui.Row().Style(
					s.Align(s.Center),
					s.Gap(float32(tok.Spacing4)),
					s.MinHeight(float32(tok.Spacing24)),
					s.Padding(0, float32(tok.Spacing4), 0, float32(tok.Spacing8)),
					s.Radius(float32(tok.ControlRadius)),
					s.Background(tok.Fill1),
					s.BorderWidth(1),
					s.BorderColor(tok.Line1),
					s.Shrink(1),
					s.MinWidth(0),
				).Children(func() {
					components.IconBoxSized(activePageContextIcon(page), tok.IconSm, tok.TextMuted)
					ui.Text("当前页 ·").Style(
						s.FontSize(float32(tok.TextMeta)),
						s.TextColor(tok.TextPlaceholder),
						s.SingleLine(true),
						s.NoShrink(true),
					)
					ui.Text(lbl).Style(
						s.FontSize(float32(tok.TextMeta)),
						s.FontWeight(s.Medium),
						s.TextColor(tok.TextMuted),
						s.SingleLine(true),
						s.Ellipsis("…"),
						s.Shrink(1),
						s.MinWidth(0),
					)
					ui.ButtonBase().
						Label("本次不附带当前页面上下文").
						Style(
							s.Padding(float32(tok.Spacing4)*0.5),
							s.Radius(float32(tok.ControlRadius)),
							s.Background(s.Transparent),
							s.BorderWidth(0),
							s.Hover(s.Background(tok.ElementHover)),
							s.Cursor(s.CursorPointer),
							s.NoShrink(true),
						).
						Children(func() {
							components.IconBoxSized(lucide.X(), tok.IconSm, tok.TextPlaceholder)
						}).
						OnClick(func() {
							store.DetachPageContext()
						})
				})
			})
		})
	})
}

func renderContextRingPopover(tok tokens.Tokens, store *ChatStore, cb ChatCallbacks) {
	if store == nil || store.ContextPopoverOpen == nil {
		return
	}
	ui.Show(store.ContextPopoverOpen, func() {
		ui.Dynamic(func() {
			u := store.Usage.Get()
			if store.ActiveContextTokens != nil {
				_ = store.ActiveContextTokens.Get()
			}
			_ = store.Streaming.Get()
			cw := store.ContextWindow()
			used := store.EstimateSessionTokens()
			frac := store.ContextFraction()
			pctLabel := formatContextPercent(frac, used)
			threshPct := store.EffectiveCompactThresholdPct()
			thresh := int(float64(cw) * float64(threshPct) / 100.0)
			cacheWrite := 0
			if store.CacheWriteTokens != nil {
				cacheWrite = store.CacheWriteTokens.Get()
			}

			barCol := tok.TextMuted
			if frac >= 0.85 {
				barCol = tok.Danger
			} else if frac >= 0.65 {
				barCol = tok.Warning
			}

			ui.Row().Style(
				s.Width(s.Fill),
				s.Justify(s.End),
				s.NoShrink(true),
			).Children(func() {
				ui.Column().Style(
					craft.ElevationStyle(tok, craft.LevelFloating),
					motion.DialogSurfaceTransition(),
					s.Width(234),
					s.Padding(float32(tok.Spacing12)),
					s.Gap(float32(tok.Spacing8)),
					s.Radius(float32(tok.PanelRadius)),
					s.Background(tok.Surface),
					s.BorderWidth(1),
					s.BorderColor(tok.Line2),
				).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
						ui.Text("上下文容量").Style(
							s.FontSize(float32(tok.TextMeta)),
							s.FontWeight(s.Semibold),
							s.TextColor(tok.Text),
						)
						ui.Text(pctLabel).Style(
							s.FontSize(float32(tok.TextMeta)),
							s.FontWeight(s.Semibold),
							s.FontFeatures("tnum"),
							s.TextColor(tok.TextMuted),
						)
					})

					// Progress bar with vertical tick at Alma's effective auto-compact threshold:
					// min(userThresholdPct, floor((window - outputReserve) / window * 100)).
					ui.Box().Style(
						s.Position(s.Relative),
						s.Width(s.Fill),
						s.Height(float32(tok.Spacing8)),
						s.Radius(float32(tok.ControlRadius)),
						s.Background(tok.Fill2),
						s.Overflow(s.Clip),
					).Children(func() {
						ui.Box().Style(
							s.Height(s.Fill),
							s.Width(s.Percent(frac*100)),
							s.Background(barCol),
						)
						// Effective auto-compact threshold vertical tick mark.
						ui.Box().Style(
							s.Position(s.Absolute),
							s.Top(0),
							s.Bottom(0),
							s.Left(s.Percent(threshPct)),
							s.Width(1),
							s.Background(tok.Text),
						)
					})

					contextPopoverStatRow(tok, "当前上下文", fmt.Sprintf("%s / %s", formatTokenCount(used), formatTokenCount(cw)))
					if thresh > 0 {
						contextPopoverStatRow(tok, "自动精简阈值", fmt.Sprintf("%s（%.0f%%）", formatTokenCount(thresh), threshPct))
					}
					contextPopoverStatRow(tok, "缓存命中率", fmt.Sprintf("%.1f%%", u.CacheHitRatio()*100))
					contextPopoverStatRow(tok, "累计输入 / 输出", fmt.Sprintf("%s / %s", formatTokenCount(u.InputTokens), formatTokenCount(u.OutputTokens)))
					if cacheWrite > 0 {
						contextPopoverStatRow(tok, "缓存写入", formatTokenCount(cacheWrite))
					}
					if u.EstimatedCostUSD > 0 {
						contextPopoverStatRow(tok, "估算费用", fmt.Sprintf("~$%.4f", u.EstimatedCostUSD))
					}

					components.HairlineDivider()
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(float32(tok.Spacing4))).Children(func() {
						components.ButtonWith("立即精简上下文", components.ButtonOptions{
							Variant: components.ButtonSecondary,
						}).Style(
							s.Radius(float32(tok.ControlRadius)),
							s.Grow(1),
						).OnClick(func() {
							store.ContextPopoverOpen.Set(false)
							ExecuteSlashCommand(store, cb, "/compact")
						})
					})
				})
			})
		})
	})
}

func contextPopoverStatRow(tok tokens.Tokens, label, val string) {
	ui.Row().Style(
		s.Width(s.Fill),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.Gap(float32(tok.Spacing8)),
	).Children(func() {
		ui.Text(label).Style(
			s.FontSize(float32(tok.TextMeta)),
			s.TextColor(tok.TextMuted),
			s.SingleLine(true),
		)
		ui.Text(val).Style(
			s.FontSize(float32(tok.TextMeta)),
			s.FontWeight(s.Medium),
			s.FontFeatures("tnum"),
			s.TextColor(tok.Text),
			s.SingleLine(true),
		)
	})
}

func renderAlmaContextRingChip(tok tokens.Tokens, store *ChatStore, minHAttr s.Attr, isMobile func() bool) {
	mobileStreaming := ui.NewMemo(func() bool {
		return isMobile() && store.Streaming.Get()
	})
	fracMemo := ui.NewMemo(func() float32 {
		_ = store.SelectedModel.Get()
		_ = store.Usage.Get()
		if store.ActiveContextTokens != nil {
			_ = store.ActiveContextTokens.Get()
		}
		_ = store.Streaming.Get()
		_ = store.Settings.Get()
		_ = store.Turns.Get()
		return store.ContextFraction()
	})
	pctMemo := ui.NewMemo(func() int {
		return int(fracMemo.Get() * 100)
	})
	pctLabelMemo := ui.NewMemo(func() string {
		f := fracMemo.Get()
		return formatContextPercent(f, store.EstimateSessionTokens())
	})
	warnMemo := ui.NewMemo(func() bool {
		if mobileStreaming.Get() {
			return false
		}
		return fracMemo.Get() >= SuggestCompactContextRatio
	})

	ui.Row().Style(s.Align(s.Center), s.Gap(float32(tok.Spacing4)), s.NoShrink(true)).Children(func() {
		ui.Show(warnMemo, func() {
			ui.ButtonBase().
				Label("建议压缩").
				Style(
					s.Padding(0, float32(tok.Spacing8)),
					s.MinHeight(float32(tok.Spacing24)),
					s.Radius(float32(tok.ControlRadius)),
					s.Background(tok.WarningBg),
					s.BorderWidth(0),
					s.Cursor(s.CursorPointer),
				).
				Children(func() {
					ui.Text("建议压缩").Style(
						s.FontSize(float32(tok.TextMeta)),
						s.FontWeight(s.Medium),
						s.TextColor(tok.WarningText),
						s.SingleLine(true),
					)
				}).
				OnClick(func() {
					ExecuteSlashCommand(store, ChatCallbacks{}, "/compact")
				})
		})

		ui.ButtonBase().
			Label("用量与上下文").
			Style(
				motion.TactilePress(),
				s.Direction(s.Horizontal),
				s.Align(s.Center),
				s.Justify(s.Center),
				minHAttr,
				s.Gap(float32(tok.Spacing4)),
				s.Dynamic(func() s.Attr {
					if mobileStreaming.Get() {
						return s.Of(s.Padding(0, float32(tok.Spacing4)), s.MinWidth(float32(tok.Spacing32)))
					}
					return s.Padding(0, float32(tok.Spacing4))
				}),
				s.Radius(float32(tok.ControlRadius)),
				s.Background(s.Transparent),
				s.BorderWidth(0),
				s.Hover(s.Background(tok.GhostHover)),
				s.Cursor(s.CursorPointer),
			).
			Children(func() {
				ui.Dynamic(func() {
					f := fracMemo.Get()
					col := tok.TextMuted
					if f >= 0.85 {
						col = tok.Danger
					} else if f >= 0.65 {
						col = tok.Warning
					}
					ringVal := f
					if ringVal < 0.06 {
						ringVal = 0.06
					}
					geo.ProgressRing(
						tok,
						ringVal,
						geo.WithProgressStyle(geo.StyleRing),
						geo.WithProgressSize(float32(tok.Spacing12)),
						geo.WithProgressColor(col),
						geo.WithProgressLabel("上下文用量环"),
					)
				})
				ui.Show(func() bool { return !mobileStreaming.Get() }, func() {
					ui.Text(pctLabelMemo).Style(
						s.FontSize(float32(tok.TextMeta)),
						s.FontFeatures("tnum"),
						s.Dynamic(func() s.Attr {
							p := pctMemo.Get()
							if p >= 85 {
								return s.TextColor(tok.DangerText)
							}
							if p >= 65 {
								return s.TextColor(tok.WarningText)
							}
							return s.TextColor(tok.TextMuted)
						}),
						s.SingleLine(true),
					)
				})
			}).
			OnClick(func() {
				if store.ContextPopoverOpen != nil {
					store.ContextPopoverOpen.Set(!store.ContextPopoverOpen.Peek())
					return
				}
				store.OpenOverlay(OverlayUsage)
			})
	})
}

func effortLabelZH(lv agent.EffortLevel) string {
	switch lv {
	case agent.EffortOff:
		return "关闭"
	case agent.EffortLow:
		return "轻量"
	case agent.EffortHigh:
		return "深度"
	default:
		return "标准"
	}
}

func effortRingFrac(lv agent.EffortLevel) float32 {
	switch lv {
	case agent.EffortOff:
		return 0.08
	case agent.EffortLow:
		return 0.34
	case agent.EffortHigh:
		return 0.94
	default:
		return 0.62
	}
}

// compactMobileModelAlias returns a concise model alias for narrow mobile
// composer widths while streaming (with 插话 + 排队 + Stop sharing the row)
// so the combined [深度环 | 模型名 ▾] chip stays readable instead of collapsing
// to an empty `◯ | ▾`. When idle, keep the full model name so flexbox only
// ellipsizes if space genuinely runs out (never prematurely chopping
// "Muse Ember 1.1" to "Muse Embe…").
func compactMobileModelAlias(label string, streaming bool) string {
	trimmed := strings.TrimSpace(label)
	if trimmed == "" {
		return ""
	}
	if !streaming {
		return trimmed
	}
	runes := []rune(trimmed)
	if len(runes) <= 7 {
		return trimmed
	}
	fields := strings.Fields(trimmed)
	first := trimmed
	if len(fields) > 0 {
		first = fields[0]
	}
	fr := []rune(first)
	if len(fr) > 8 {
		return string(fr[:7]) + "…"
	}
	return first
}

// renderCombinedEffortModelChip renders Tern's combined [深度环 | 模型名 ▾] pill:
// left ring cycles all 4 effort levels (关闭/轻量/标准/深度); right model name opens /model (or /login).
func renderCombinedEffortModelChip(tok tokens.Tokens, store *ChatStore, minHAttr s.Attr, isMobile func() bool) {
	isAuthed := ui.NewMemo(func() bool {
		_ = store.AuthVersion.Get()
		_ = store.Settings.Get()
		_ = store.SelectedModel.Get()
		return store.HasAuthenticatedModel()
	})
	mobileStreaming := ui.NewMemo(func() bool {
		return isMobile() && store.Streaming.Get()
	})
	activeLabelFn := func() string {
		if !isAuthed.Get() {
			if mobileStreaming.Get() {
				return "未登录"
			}
			return "未登录 · /login"
		}
		models := DefaultModelCatalog()
		activeID := store.SelectedModel.Get()
		activeLabel := activeID
		for _, m := range models {
			if m.ID == activeID && m.Label != "" {
				activeLabel = m.Label
				break
			}
		}
		if isMobile() {
			return compactMobileModelAlias(activeLabel, store.Streaming.Get())
		}
		return activeLabel
	}

	ui.Row().Style(
		s.Align(s.Center),
		minHAttr,
		s.Radius(float32(tok.ControlRadius)),
		s.Dynamic(func() s.Attr {
			if !isAuthed.Get() {
				return s.Background(tok.WarningBg)
			}
			return s.Background(tok.Fill2)
		}),
		s.Overflow(s.Clip),
		s.Shrink(1),
		s.MinWidth(0),
	).Children(func() {
		// Left half: Effort Ring cycling 关闭 -> 轻量 -> 标准 -> 深度.
		if store.Effort != nil {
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
					s.Padding(0, float32(tok.Spacing4)),
					s.Background(s.Transparent),
					s.BorderWidth(0),
					s.Hover(s.Background(tok.ElementHover)),
					s.Cursor(s.CursorPointer),
					s.NoShrink(true),
				).
				Children(func() {
					ui.Dynamic(func() {
						lv := store.Effort.Get()
						col := tok.TextMuted
						if lv == agent.EffortHigh {
							col = tok.Text
						} else if lv == agent.EffortOff {
							col = tok.TextPlaceholder
						}
						geo.ProgressRing(
							tok,
							effortRingFrac(lv),
							geo.WithProgressStyle(geo.StyleRing),
							geo.WithProgressSize(float32(tok.Spacing12)),
							geo.WithProgressColor(col),
							geo.WithProgressLabel("推理深度 "+effortLabelZH(lv)),
						)
					})
					ui.Show(func() bool { return !isMobile() }, func() {
						ui.Text(func() string {
							return effortLabelZH(store.Effort.Get())
						}).Style(
							s.FontSize(float32(tok.TextMeta)),
							s.FontWeight(s.Medium),
							s.Dynamic(func() s.Attr {
								if store.Effort.Get() == agent.EffortHigh {
									return s.TextColor(tok.Text)
								}
								return s.TextColor(tok.TextMuted)
							}),
							s.SingleLine(true),
						)
					})
				}).
				OnClick(func() {
					store.Effort.Set(nextEffortLevel(store.Effort.Peek()))
				})

			ui.Box().Style(
				s.Width(1),
				s.Height(float32(tok.Spacing16)),
				s.Background(tok.Line2),
				s.NoShrink(true),
			)
		}

		// Right half: Model selector opening /model (or /login when unauthed).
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
				s.Dynamic(func() s.Attr {
					if mobileStreaming.Get() {
						return s.Padding(0, float32(tok.Spacing4))
					}
					return s.Padding(0, float32(tok.Spacing8))
				}),
				s.Background(s.Transparent),
				s.BorderWidth(0),
				s.Hover(s.Background(tok.ElementHover)),
				s.Cursor(s.CursorPointer),
				s.Shrink(1),
				s.MinWidth(0),
			).
			Children(func() {
				ui.Show(func() bool { return !isAuthed.Get() && !mobileStreaming.Get() }, func() {
					components.IconBoxSized(lucide.Lock(), tok.IconSm, tok.WarningText)
				})
				ui.Text(activeLabelFn).Style(
					s.FontSize(float32(tok.TextMeta)),
					s.FontWeight(s.Medium),
					s.Dynamic(func() s.Attr {
						if !isAuthed.Get() {
							return s.TextColor(tok.WarningText)
						}
						return s.TextColor(tok.Text)
					}),
					s.SingleLine(true),
					s.Ellipsis("…"),
					s.Shrink(1),
					s.MinWidth(0),
				)
				components.IconBoxSized(lucide.ChevronDown(), tok.IconSm, tok.TextPlaceholder)
			}).
			OnClick(func() {
				if !isAuthed.Peek() {
					store.OpenOverlay(OverlayLogin)
					return
				}
				store.OpenOverlay(OverlayModel)
			})
	})
}

func renderComposerDraftRefs(tok tokens.Tokens, store *ChatStore) {
	if store == nil || store.DraftRefTokens == nil {
		return
	}
	ui.Row().Style(
		s.Width(s.Fill),
		s.Wrap(true),
		s.Gap(float32(tok.Spacing4)),
	).Children(func() {
		ui.Dynamic(func() {
			for _, rawRef := range store.DraftRefTokens.Get() {
				ref := rawRef
				ui.Row().Key("draft-ref:" + ref.URI).Style(
					s.Align(s.Center),
					s.Gap(float32(tok.Spacing4)),
					s.Padding(float32(tok.Spacing4)*0.5, float32(tok.Spacing4), float32(tok.Spacing4)*0.5, float32(tok.Spacing8)),
					s.Radius(float32(tok.ControlRadius)),
					s.Background(tok.InfoBg),
				).Children(func() {
					components.IconBoxSized(refKindIcon(ref.Kind), tok.IconSm, tok.InfoText)
					ui.Text("@" + ref.Label).Style(
						s.FontSize(float32(tok.TextMeta)),
						s.FontWeight(s.Medium),
						s.TextColor(tok.InfoText),
						s.SingleLine(true),
					)
					ui.ButtonBase().
						Label("移除引用 " + ref.Label).
						Style(
							s.Padding(0, float32(tok.Spacing4)*0.5),
							s.Radius(float32(tok.ControlRadius)),
							s.Background(s.Transparent),
							s.BorderWidth(0),
							s.Cursor(s.CursorPointer),
						).
						Children(func() {
							components.IconBoxSized(lucide.X(), tok.IconSm, tok.InfoText)
						}).
						OnClick(func() {
							store.RemoveDraftRef(ref.Label)
						})
				})
			}
		})
	})
}

// renderComposerAttachments renders Tern-style safe attachment chips:
// images show a miniature thumbnail + W×H dimensions; clicking the image body
// calls OnOpenMediaArtifact to preview and NEVER deletes; deletion requires
// clicking the separate × button.
func renderComposerAttachments(tok tokens.Tokens, store *ChatStore, cb ChatCallbacks) {
	ui.Row().Style(
		s.Width(s.Fill),
		s.Wrap(true),
		s.Gap(float32(tok.Spacing4)),
	).Children(func() {
		ui.Dynamic(func() {
			for _, rawAtt := range store.Attachments.Get() {
				att := rawAtt
				ui.Row().Key("att-chip:" + att.ID).Style(
					s.Align(s.Center),
					s.Gap(float32(tok.Spacing4)),
					s.Padding(float32(tok.Spacing4), float32(tok.Spacing4), float32(tok.Spacing4), float32(tok.Spacing8)),
					s.Radius(float32(tok.ControlRadius)),
					s.Background(tok.Fill2),
				).Children(func() {
					// Clicking body previews (for images/files with path); NEVER deletes!
					ui.ButtonBase().
						Label("预览附件 " + att.Name).
						Style(
							s.Direction(s.Horizontal),
							s.Align(s.Center),
							s.Gap(float32(tok.Spacing4)),
							s.Background(s.Transparent),
							s.BorderWidth(0),
							s.Padding(0),
							s.Cursor(s.CursorPointer),
						).
						Children(func() {
							if att.Kind == "image" {
								var thumb *ui.Bitmap
								if len(att.Data) > 0 {
									if bmp, err := ui.DecodeBitmapScaled(att.Data, 64); err == nil {
										thumb = bmp
									}
								}
								if thumb != nil {
									ui.Image(thumb).Style(
										s.Width(float32(tok.Spacing24)),
										s.Height(float32(tok.Spacing24)),
										s.Radius(float32(tok.ControlRadius)),
										s.NoShrink(true),
									)
								} else {
									components.IconBoxSized(lucide.Image(), tok.IconSm, tok.TextMuted)
								}
							} else {
								components.IconBoxSized(lucide.FileText(), tok.IconSm, tok.TextMuted)
							}
							ui.Text(att.Name).Style(
								s.FontSize(float32(tok.TextMeta)),
								s.FontWeight(s.Medium),
								s.TextColor(tok.Text),
								s.SingleLine(true),
							)
							if att.Kind == "image" && att.Width > 0 && att.Height > 0 {
								ui.Text(fmt.Sprintf("%d×%d", att.Width, att.Height)).Style(
									s.FontSize(float32(tok.TextMeta)),
									s.FontFeatures("tnum"),
									s.TextColor(tok.TextPlaceholder),
									s.SingleLine(true),
								)
							}
						}).
						OnClick(func() {
							target := strings.TrimSpace(att.Path)
							if target == "" {
								target = att.Name
							}
							if cb.OnOpenMediaArtifact != nil {
								cb.OnOpenMediaArtifact(target)
							} else if store.Hooks.OnOpenMediaArtifact != nil {
								store.Hooks.OnOpenMediaArtifact(target)
							}
						})

					// Separate × button is the ONLY delete trigger.
					btn := ui.ButtonBase().
						Label("移除附件 " + att.Name).
						Style(
							motion.TactilePress(),
							s.Padding(0, float32(tok.Spacing4)),
							s.Radius(float32(tok.ControlRadius)),
							s.Background(s.Transparent),
							s.BorderWidth(0),
							s.Hover(s.Background(tok.GhostHover)),
							s.Cursor(s.CursorPointer),
							s.NoShrink(true),
						).
						Children(func() {
							components.IconBoxSized(lucide.X(), tok.IconSm, tok.TextMuted)
						})
					btn.OnClick(func() { store.RemoveAttachment(att.ID) })
				})
			}
		})
	})
}

func composerCircleAction(tok tokens.Tokens, icon *ui.SVG, label string, bg, hoverBg, fg s.Color, sizeFn func() float32, disabled func() bool, onClick func()) {
	btn := ui.ButtonBase().
		Label(label).
		Disabled(disabled).
		Style(
			s.Dynamic(func() s.Attr {
				sz := sizeFn()
				return s.Of(s.Width(sz), s.Height(sz))
			}),
			s.Radius(float32(tok.ControlRadius)),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Background(bg),
			s.BorderWidth(0),
			s.Hover(s.Background(hoverBg)),
			s.FocusVisible(s.BorderWidth(1), s.BorderColor(tok.Line4)),
			s.Disabled(s.Background(tok.ElementDisabled)),
			s.Cursor(s.CursorPointer),
			s.NoShrink(true),
			motion.TactilePress(),
			ui.Animate(&ui.Transition{Animation: motion.Effective(motion.Micro), Colors: true}),
		).
		Children(func() {
			ui.Show(disabled, func() {
				components.IconBoxSized(icon, tok.IconSm, tok.TextMuted.Alpha(0.65))
			}, func() {
				components.IconBoxSized(icon, tok.IconSm, fg)
			})
		})
	if onClick != nil {
		btn.OnClick(onClick)
	}
}
