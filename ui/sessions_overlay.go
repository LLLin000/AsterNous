package ui

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/LLLin000/AsterUI/components"
	"github.com/LLLin000/AsterUI/craft"
	"github.com/LLLin000/AsterUI/icons/lucide"
	"github.com/LLLin000/AsterUI/motion"
	"github.com/LLLin000/AsterUI/tokens"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/LLLin000/AsterNous/pkg/tx"
)

func renderBranchSwitcherPill(tok tokens.Tokens, store *ChatStore, branchOpen *ui.Signal[bool]) {
	ui.ButtonBase().
		Label("切换分支").
		Style(
			motion.TactilePress(),
			s.Direction(s.Horizontal),
			s.Align(s.Center),
			s.Gap(float32(tok.Spacing4)),
			s.MinHeight(float32(tok.Spacing24)),
			s.Padding(0, float32(tok.Spacing8)),
			s.Radius(float32(tok.ControlRadius)),
			s.Background(tok.Fill2),
			s.BorderWidth(0),
			s.Hover(s.Background(tok.ElementHover)),
			s.Cursor(s.CursorPointer),
			s.NoShrink(true),
		).
		Children(func() {
			components.IconBoxSized(lucide.GitBranch(), tok.IconSm, tok.TextMuted)
			ui.Text(func() string {
				if b := store.ActiveBranch.Get(); b != "" {
					return b
				}
				if store.BranchLeaves != nil {
					if n := len(store.BranchLeaves.Get()); n > 0 {
						return fmt.Sprintf("%d 分支", n)
					}
				}
				return fmt.Sprintf("%d 分支", len(store.Branches.Get()))
			}).Style(
				s.FontSize(float32(tok.TextMeta)),
				s.TextColor(tok.TextMuted),
				s.SingleLine(true),
			)
			components.IconBoxSized(lucide.ChevronDown(), tok.IconSm, tok.TextPlaceholder)
		}).
		OnClick(func() {
			next := !branchOpen.Peek()
			if next && store.Hooks.OnListBranches != nil {
				_ = store.Hooks.OnListBranches()
			}
			branchOpen.Set(next)
		})
}

func renderModeLabShieldChip(tok tokens.Tokens) {
	ui.Row().Style(
		s.Align(s.Center),
		s.Gap(float32(tok.Spacing4)),
		s.MinHeight(float32(tok.Spacing20)),
		s.Padding(0, float32(tok.Spacing8)),
		s.Radius(float32(tok.ControlRadius)),
		s.Background(tok.InfoBg),
		s.NoShrink(true),
	).Children(func() {
		components.IconBoxSized(lucide.Shield(), tok.IconSm, tok.InfoText)
		ui.Text("只读保护 · 实验进行中").Style(
			s.FontSize(float32(tok.TextMeta)),
			s.FontWeight(s.Medium),
			s.TextColor(tok.InfoText),
			s.SingleLine(true),
		)
	})
}

func isNonMainBranchLabel(label string) bool {
	b := strings.TrimSpace(label)
	return b != "" && !strings.EqualFold(b, "main") && b != "主分支"
}

// renderCompactSessionHeader renders ONE crisp session-title pill (opening the
// searchable Session Picker), a clickable Branch Switcher pill (when branches
// exist), and a subtle read-only ModeLab chip. When HideSessionHeader is true
// (e.g. inside AsterLab's multi-session tab bar or expanded TabChat), it still
// renders a compact conditional status strip whenever branches or ModeLab are active.
func renderCompactSessionHeader(tok tokens.Tokens, store *ChatStore, cb ChatCallbacks) {
	if store == nil {
		return
	}
	branchOpen := ui.NewSignal(false)
	hasBranches := ui.NewMemo(func() bool {
		if isNonMainBranchLabel(store.ActiveBranch.Get()) {
			return true
		}
		bs := store.Branches.Get()
		if len(bs) > 1 {
			return true
		}
		if len(bs) == 1 && isNonMainBranchLabel(bs[0].Label) {
			return true
		}
		return store.BranchLeaves != nil && len(store.BranchLeaves.Get()) > 1
	})

	if store.HideSessionHeader {
		showStatusStrip := ui.NewMemo(func() bool {
			return hasBranches.Get() || (store.ModeLab != nil && store.ModeLab.Get())
		})
		ui.Show(showStatusStrip, func() {
			ui.Column().Style(
				s.Width(s.Fill),
				s.NoShrink(true),
			).Children(func() {
				ui.Row().Style(
					s.Width(s.Fill),
					s.Padding(float32(tok.Spacing4), float32(tok.Spacing12)),
					s.Align(s.Center),
					s.Gap(float32(tok.Spacing8)),
					s.NoShrink(true),
				).Children(func() {
					ui.Show(hasBranches, func() {
						renderBranchSwitcherPill(tok, store, branchOpen)
					})
					ui.Show(store.ModeLab, func() {
						renderModeLabShieldChip(tok)
					})
				})
				ui.Show(branchOpen, func() {
					renderBranchSwitcherStrip(tok, store, branchOpen)
				})
				components.HairlineDivider()
			})
		})
		return
	}

	ui.Column().Style(
		s.Width(s.Fill),
		s.NoShrink(true),
	).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill),
			s.Padding(float32(tok.Spacing8), float32(tok.Spacing16)),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(float32(tok.Spacing8)),
			s.NoShrink(true),
		).Children(func() {
			ui.Row().Style(
				s.Align(s.Center),
				s.Gap(float32(tok.Spacing8)),
				s.Grow(1),
				s.MinWidth(0),
			).Children(func() {
				// Single crisp session title pill opening OverlaySessions.
				titleFn := func() string {
					if store.ActiveSessionTitle != nil {
						if t := strings.TrimSpace(store.ActiveSessionTitle.Get()); t != "" {
							return t
						}
					}
					activeID := store.ActiveSessionID.Get()
					for _, sm := range store.Sessions.Get() {
						if sm.ID == activeID && strings.TrimSpace(sm.Title) != "" {
							return sm.Title
						}
					}
					if activeID != "" && activeID != "default" {
						return activeID
					}
					return "当前会话"
				}
				ui.ButtonBase().
					Label("切换会话").
					Style(
						motion.TactilePress(),
						ui.Animate(&ui.Transition{Animation: motion.Effective(motion.Micro), Colors: true}),
						s.Direction(s.Horizontal),
						s.Align(s.Center),
						s.Gap(float32(tok.Spacing4)),
						s.MinHeight(float32(tok.Spacing24+tok.Spacing4)),
						s.Padding(0, float32(tok.Spacing8)),
						s.Radius(float32(tok.ControlRadius)),
						s.Background(s.Transparent),
						s.BorderWidth(0),
						s.Hover(s.Background(tok.ElementHover)),
						s.Cursor(s.CursorPointer),
						s.Shrink(1),
						s.MinWidth(0),
					).
					Children(func() {
						components.IconBoxSized(lucide.MessageSquare(), tok.IconSm, tok.TextMuted)
						ui.Text(titleFn).Style(
							s.FontSize(float32(tok.TextData)),
							s.FontWeight(s.Medium),
							s.TextColor(tok.Text),
							s.SingleLine(true),
							s.Ellipsis("…"),
						)
						components.IconBoxSized(lucide.ChevronDown(), tok.IconSm, tok.TextPlaceholder)
					}).
					OnClick(func() {
						if store.Hooks.OnRefreshList != nil {
							go func() {
								_, _ = store.Hooks.OnRefreshList()
							}()
						}
						store.OpenOverlay(OverlaySessions)
					})

				// Clickable Branch Switcher pill (visible when branches exist).
				ui.Show(hasBranches, func() {
					renderBranchSwitcherPill(tok, store, branchOpen)
				})

				// ModeLab read-only shield chip (visible whenever ModeLab == true).
				ui.Show(store.ModeLab, func() {
					renderModeLabShieldChip(tok)
				})
			})

			ui.Row().Style(
				s.Align(s.Center),
				s.Gap(float32(tok.Spacing4)),
				s.NoShrink(true),
			).Children(func() {
				components.IconButton(lucide.Plus(), "新建会话", components.ButtonGhost).
					OnClick(func() {
						if store.Hooks.OnNewSession != nil {
							store.Hooks.OnNewSession()
							return
						}
						if cb.OnNewSession != nil {
							cb.OnNewSession()
							return
						}
						store.NewSession("", "")
					})
			})
		})

		// Inline clickable Branch Switcher drawer.
		ui.Show(branchOpen, func() {
			renderBranchSwitcherStrip(tok, store, branchOpen)
		})

		components.HairlineDivider()
	})
}

func renderBranchSwitcherStrip(tok tokens.Tokens, store *ChatStore, openSig *ui.Signal[bool]) {
	ui.Dynamic(func() {
		var leaves []tx.BranchLeaf
		if store.BranchLeaves != nil {
			leaves = store.BranchLeaves.Get()
		}
		if len(leaves) == 0 {
			for _, b := range store.Branches.Get() {
				leaves = append(leaves, tx.BranchLeaf{
					EntryID: b.EntryID,
					Label:   b.Label,
					Active:  b.Label == store.ActiveBranch.Get(),
				})
			}
		}
		if len(leaves) == 0 {
			return
		}
		ui.Column().Style(
			craft.ElevationStyle(tok, craft.LevelFloating),
			s.Width(s.Fill),
			s.Padding(float32(tok.Spacing4), float32(tok.Spacing16), float32(tok.Spacing8), float32(tok.Spacing16)),
			s.Gap(float32(tok.Spacing4)),
			s.Background(tok.Fill1),
		).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
				ui.Text("切换对话分支").Style(
					s.FontSize(float32(tok.TextMeta)),
					s.FontWeight(s.Semibold),
					s.TextColor(tok.TextMuted),
				)
				components.IconButton(lucide.X(), "关闭分支列表", components.ButtonGhost).
					OnClick(func() { openSig.Set(false) })
			})
			for i, rawLeaf := range leaves {
				lf := rawLeaf
				lbl := strings.TrimSpace(lf.Label)
				if lbl == "" {
					lbl = fmt.Sprintf("分支 %d", i+1)
				}
				meta := ""
				if lf.MessageCount > 0 {
					meta = fmt.Sprintf("%d 条", lf.MessageCount)
				}
				if !lf.UpdatedAt.IsZero() {
					if meta != "" {
						meta += " · " + relativeTimeZH(lf.UpdatedAt)
					} else {
						meta = relativeTimeZH(lf.UpdatedAt)
					}
				}
				icon := lucide.GitBranch()
				if lf.Active {
					icon = lucide.Check()
				}
				renderSheetRow(tok, SheetRowOptions{
					Key:      "branch:" + lf.EntryID,
					Icon:     icon,
					Title:    lbl,
					Subtitle: lf.Preview,
					Meta:     meta,
					Selected: lf.Active,
					OnClick: func() {
						openSig.Set(false)
						if store.Hooks.OnSwitchBranch != nil {
							_ = store.Hooks.OnSwitchBranch(lf.EntryID)
						} else if store.Hooks.OnRewind != nil {
							_ = store.Hooks.OnRewind(lf.EntryID)
						} else {
							store.ActiveBranch.Set(lbl)
						}
					},
				})
			}
		})
	})
}

func renderSessionPickerOverlay(tok tokens.Tokens, store *ChatStore, cb ChatCallbacks) {
	editingID := ui.NewSignal("")
	renameDraft := ui.NewSignal("")
	confirmDeleteID := ui.NewSignal("")

	// Plain non-signal search cache so full-text search inside Dynamic never writes Signals.
	var searchMu sync.Mutex
	var cachedQuery string
	var cachedHits []SessionMeta

	renderOverlaySheet(tok, OverlaySheetOptions{
		Title:             "会话",
		SearchPlaceholder: "搜索会话标题或对话内容…",
		Query:             store.OverlayQuery,
		Mobile:            store.MobilePreview,
		OnClose:           store.CloseOverlay,
		PrimaryLabel:      "新建会话",
		OnPrimary: func() {
			if store.Hooks.OnNewSession != nil {
				store.Hooks.OnNewSession()
			} else if cb.OnNewSession != nil {
				cb.OnNewSession()
			} else {
				store.NewSession("", "")
			}
			store.CloseOverlay()
		},
		FooterLeft: func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(float32(tok.Spacing4))).Children(func() {
				components.ButtonWith("交接新会话 /handoff", components.ButtonOptions{
					Variant: components.ButtonGhost,
				}).Style(s.Radius(float32(tok.ControlRadius))).OnClick(func() {
					store.CloseOverlay()
					ExecuteSlashCommand(store, cb, "/handoff --local")
				})
				renderInlineCopyBtn(tok, "复制对话", func() string {
					return ExportConversationMarkdown(store)
				})
			})
		},
		Body: func(isMobile bool) {
			ui.Dynamic(func() {
				q := strings.TrimSpace(store.OverlayQuery.Get())
				sessions := store.Sessions.Get()
				activeID := store.ActiveSessionID.Get()
				editTarget := editingID.Get()
				delTarget := confirmDeleteID.Get()

				var filtered []SessionMeta
				if q != "" && store.Hooks.OnSearchSessions != nil {
					searchMu.Lock()
					if cachedQuery != q {
						if hits, err := store.Hooks.OnSearchSessions(q); err == nil {
							cachedQuery = q
							cachedHits = hits
						}
					}
					filtered = append([]SessionMeta(nil), cachedHits...)
					searchMu.Unlock()
				}
				if len(filtered) == 0 {
					for _, sm := range sessions {
						if fuzzyMatch(sm.Title+" "+sm.ID+" "+sm.DocID+" "+sm.MatchSnippet, q) {
							filtered = append(filtered, sm)
						}
					}
				}
				if len(filtered) == 0 {
					ui.Text("暂无匹配的历史会话").Style(
						s.FontSize(float32(tok.TextMeta)),
						s.TextColor(tok.TextPlaceholder),
						s.Padding(float32(tok.Spacing12)),
					)
					return
				}

				renderOverlayGroupHeader(tok, "历史会话", len(filtered))
				for _, sm := range filtered {
					sess := sm
					if editTarget == sess.ID {
						renderInlineSessionRenameRow(tok, store, sess, renameDraft, editingID)
						continue
					}
					meta := relativeTimeZH(sess.UpdatedAt)
					if sess.MessageCount > 0 {
						meta = fmt.Sprintf("%d 条 · %s", sess.MessageCount, meta)
					}
					badge := ""
					if sess.BranchCount > 1 {
						badge = fmt.Sprintf("%d 分支", sess.BranchCount)
					}
					subtitle := sess.DocID
					if strings.TrimSpace(sess.MatchSnippet) != "" {
						subtitle = sess.MatchSnippet
					}
					renderSheetRow(tok, SheetRowOptions{
						Key:       "sess-pick:" + sess.ID,
						Icon:      lucide.MessageSquare(),
						Title:     sess.Title,
						Subtitle:  subtitle,
						Badge:     badge,
						BadgeTone: "neutral",
						Meta:      meta,
						Selected:  sess.ID == activeID,
						Mobile:    isMobile,
						Trailing: func() {
							if delTarget == sess.ID {
								ui.Row().Style(s.Align(s.Center), s.Gap(float32(tok.Spacing4)), s.NoShrink(true)).Children(func() {
									components.ButtonWith("确认删除", components.ButtonOptions{
										Variant: components.ButtonSecondary,
									}).Style(s.Radius(float32(tok.ControlRadius))).OnClick(func() {
										confirmDeleteID.Set("")
										deleteSessionAction(store, sess.ID)
									})
									components.ButtonWith("取消", components.ButtonOptions{
										Variant: components.ButtonGhost,
									}).Style(s.Radius(float32(tok.ControlRadius))).OnClick(func() {
										confirmDeleteID.Set("")
									})
								})
								return
							}
							ui.Row().Style(s.Align(s.Center), s.Gap(2), s.NoShrink(true)).Children(func() {
								components.IconButton(lucide.Pencil(), "重命名会话", components.ButtonGhost).
									OnClick(func() {
										confirmDeleteID.Set("")
										renameDraft.Set(sess.Title)
										editingID.Set(sess.ID)
									})
								components.IconButton(lucide.Trash(), "删除会话", components.ButtonGhost).
									OnClick(func() {
										editingID.Set("")
										confirmDeleteID.Set(sess.ID)
									})
							})
						},
						OnClick: func() {
							if store.Hooks.OnSwitchSession != nil {
								_ = store.Hooks.OnSwitchSession(sess.ID)
							} else {
								store.SwitchSession(sess.ID)
							}
							if cb.OnSwitchSession != nil {
								cb.OnSwitchSession(sess.ID)
							}
							store.CloseOverlay()
						},
					})
				}
			})
		},
	})
}

func renderInlineSessionRenameRow(tok tokens.Tokens, store *ChatStore, sess SessionMeta, draft, editingID *ui.Signal[string]) {
	commit := func() {
		next := strings.TrimSpace(draft.Peek())
		editingID.Set("")
		if next == "" || next == sess.Title {
			return
		}
		if store.Hooks.OnRenameSession != nil {
			go func() {
				err := store.Hooks.OnRenameSession(sess.ID, next)
				if err != nil {
					store.MarshalUI(func() { store.SetLastError("RENAME", err.Error()) })
				}
			}()
			return
		}
		cur := append([]SessionMeta(nil), store.Sessions.Peek()...)
		for i := range cur {
			if cur[i].ID == sess.ID {
				cur[i].Title = next
				cur[i].TitleSource = "user"
				break
			}
		}
		store.Sessions.Set(cur)
	}

	ui.Row().Key("sess-rename:"+sess.ID).Style(
		s.Width(s.Fill),
		s.Align(s.Center),
		s.Gap(float32(tok.Spacing8)),
		s.Padding(float32(tok.Spacing4), float32(tok.Spacing8)),
		s.Radius(float32(tok.ControlRadius)),
		s.Background(tok.Fill1),
	).Children(func() {
		tb := components.TextBox(draft, components.TextBoxOptions{
			Placeholder: "输入新的会话标题…",
		}).Style(s.Grow(1), s.MinWidth(0))
		tb.OnShortcut(0, ui.KeyEnter, commit)
		tb.OnShortcut(0, ui.KeyEscape, func() { editingID.Set("") })

		components.ButtonWith("保存", components.ButtonOptions{
			Variant: components.ButtonPrimary,
		}).Style(s.Radius(float32(tok.ControlRadius))).OnClick(commit)
		components.ButtonWith("取消", components.ButtonOptions{
			Variant: components.ButtonGhost,
		}).Style(s.Radius(float32(tok.ControlRadius))).OnClick(func() { editingID.Set("") })
	})
}

func deleteSessionAction(store *ChatStore, sessionID string) {
	if store == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	if store.Hooks.OnDeleteSession != nil {
		go func() {
			if err := store.Hooks.OnDeleteSession(sessionID); err != nil {
				store.MarshalUI(func() { store.SetLastError("DELETE", err.Error()) })
			}
		}()
		return
	}
	cur := store.Sessions.Peek()
	next := make([]SessionMeta, 0, len(cur))
	for _, sm := range cur {
		if sm.ID != sessionID {
			next = append(next, sm)
		}
	}
	store.Sessions.Set(next)
	if sessionID == store.ActiveSessionID.Peek() {
		store.ClearTurns()
	}
}

func relativeTimeZH(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "刚刚"
	case d < time.Hour:
		return fmt.Sprintf("%d 分钟前", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d 小时前", int(d.Hours()))
	default:
		return fmt.Sprintf("%d 天前", int(d.Hours()/24))
	}
}
