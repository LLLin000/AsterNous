package ui

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/LLLin000/AsterCore/mermaid"
	"github.com/LLLin000/AsterCore/vizui/chatfence"
	"github.com/LLLin000/AsterUI/agent"
	"github.com/LLLin000/AsterUI/components"
	"github.com/LLLin000/AsterUI/craft"
	"github.com/LLLin000/AsterUI/geo"
	"github.com/LLLin000/AsterUI/icons/lucide"
	"github.com/LLLin000/AsterUI/motion"
	"github.com/LLLin000/AsterUI/tokens"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"

	asternous "github.com/LLLin000/AsterNous"
)

// ChatCallbacks bundles user actions emitted from RenderChat.
type ChatCallbacks struct {
	OnSend                 func(prompt string)
	OnSteer                func(prompt string)
	OnStop                 func()
	OnApprove              func(interruptID string, approved bool)
	OnOpenCitation         func(agent.CitationItem)
	OnOpenMediaArtifact    func(path string)
	OnAttach               func()
	OnSelectModel          func(modelID string)
	OnNewSession           func()
	OnSwitchSession        func(sessionID string)
	OnExpandSessionTab     func(sessionID string)
	OnQueryReferences      func(scope, query string) []ReferenceCandidate
	OnExportMarkdown       func(markdown string)
	OnOpenSettings         func()
	OnInsertAsterML        func(asterml string)
	OnInsertAsterMLChecked func(asterml string) bool
	OnZoomSVG              func(svgSource string)
	OnExpandMermaid        func(sg *mermaid.SceneGraph, pal mermaid.Palette, source string)
	OnToast                func(message string)
	MermaidContainerWidth  float32
	OnAct                  func(action, targetURI string, params map[string]any)
	LoadImage              func(url string) (ui.ImageSource, error)
	ScrollOffset           *ui.Signal[float32]
	StaticOrb              bool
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

// RenderChat renders the calm Tern-OMP Scientific Harness conversation canvas:
// crisp session header + ModeLab badge, Ledger strip, ScrollView feed with
// ThinkingPill, Work Fold, GroupedReadRow, ActionReceiptRow, SubagentCard (cap 4),
// Compaction Divider, DraftWidget cards, inline diff preview figures, in-place
// Subagent Drill-Down, Floating Composer Island with 500ms-armed Action Dock,
// and active Overlay Sheet dispatcher.
func RenderChat(store *ChatStore, cb ChatCallbacks) ui.Element {
	tok := components.Tokens()
	if cb.OnInsertAsterML != nil {
		store.OnInsertAsterML = cb.OnInsertAsterML
	}
	if cb.OnInsertAsterMLChecked != nil {
		store.OnInsertAsterMLChecked = cb.OnInsertAsterMLChecked
	}
	if cb.OnOpenSettings != nil {
		store.OnOpenSettings = cb.OnOpenSettings
	}
	if cb.ScrollOffset != nil {
		store.ScrollOffset = cb.ScrollOffset
	}
	insertChecked := cb.OnInsertAsterMLChecked
	if insertChecked == nil {
		insertChecked = store.OnInsertAsterMLChecked
	}
	imgLoader := cb.LoadImage
	if imgLoader == nil {
		imgLoader = func(rawURL string) (ui.ImageSource, error) {
			return loadLocalMarkdownImage(store.VaultRoot, rawURL)
		}
	}
	insertFn := cb.OnInsertAsterML
	if insertFn == nil && store != nil {
		insertFn = store.OnInsertAsterML
	}
	mermaidAssetsDir := ""
	if store != nil && strings.TrimSpace(store.VaultRoot) != "" {
		mermaidAssetsDir = filepath.Join(store.VaultRoot, "assets")
	}
	var insertMermaid func(string)
	if insertFn != nil {
		insertMermaid = func(md string) {
			if store != nil && !store.CanInsertIntoActiveNote() {
				return
			}
			insertFn(md)
		}
	}
	var insertMermaidChecked func(string) bool
	if insertChecked != nil {
		insertMermaidChecked = func(md string) bool {
			if store != nil && !store.CanInsertIntoActiveNote() {
				return false
			}
			return insertChecked(md)
		}
	}
	expandMermaid := cb.OnExpandMermaid
	if expandMermaid == nil && cb.OnZoomSVG != nil {
		zoomSVG := cb.OnZoomSVG
		expandMermaid = func(sg *mermaid.SceneGraph, pal mermaid.Palette, _ string) {
			if sg != nil {
				zoomSVG(sg.ToSVG(pal))
			}
		}
	}
	mdOpts := chatfence.Apply(&markdown.Options{
		Theme: &markdown.Theme{
			TableBorder:      tok.Line1,
			TableHeader:      tok.Fill2,
			TableStripe:      tok.Fill1.Alpha(0.45),
			TableCellPadding: [2]float32{0.55, 0.4},
			TableMaxColumn:   16,
		},
		Block: func(d *parser.Document, i int) bool {
			if d == nil || i < 0 || i >= d.Len() {
				return false
			}
			if d.Block(i).Kind != parser.Table {
				return false
			}
			return renderCalmMarkdownTable(tok, d, i)
		},
		Math: func(tex string) {
			formatted := formatLaTeXExprToUnicode(tex)
			if strings.TrimSpace(formatted) == "" {
				return
			}
			ui.Box().Style(
				s.Width(s.Fill),
				s.MinWidth(0),
				s.Padding(float32(tok.Spacing8), float32(tok.Spacing12)),
				s.Radius(float32(tok.ControlRadius)),
				s.Background(tok.Fill1),
			).Children(func() {
				ui.Text(formatted).Style(
					s.FontSize(float32(tok.TextBody)),
					s.FontFeatures("tnum"),
					s.TextColor(tok.Text),
				)
			})
		},
		Reveal:         &markdown.Reveal{Unit: markdown.ByWord},
		ShareSelection: true,
	}, chatfence.Config{
		Tokens: tok,
		OnInsertAsterML: func(md string) {
			if store != nil && !store.CanInsertIntoActiveNote() {
				return
			}
			if insertFn != nil {
				insertFn(md)
			}
		},
		OnInsertAsterMLChecked: insertChecked,
		OnZoomSVG:              cb.OnZoomSVG,
		OnAct:                  cb.OnAct,
		LoadImage:              imgLoader,
		MermaidAssetsDir:       mermaidAssetsDir,
		MermaidShowDotGrid:     true,
		MermaidContainerWidth:  cb.MermaidContainerWidth,
		OnExpandMermaid:        expandMermaid,
		OnInsertMermaid:        insertMermaid,
		OnInsertMermaidChecked: insertMermaidChecked,
		OnToast:                cb.OnToast,
		OnOpenLink: func(dest string) {
			if cb.OnOpenCitation != nil {
				cb.OnOpenCitation(agent.CitationItem{
					ID:    dest,
					Label: dest,
					URI:   dest,
				})
			}
		},
	})

	inSubagentDrillDown := ui.NewMemo(func() bool {
		return store.ActiveSubagentID != nil && store.ActiveSubagentID.Get() != ""
	})

	rootBox := ui.Box().Style(
		s.Position(s.Relative),
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Background(tok.Canvas),
	)
	rootBox.OnShortcut(0, ui.KeyEscape, func() {
		if store.ActiveSubagentID != nil && store.ActiveSubagentID.Peek() != "" {
			store.ExitSubagentDrillDown()
			return
		}
		if store.ContextPopoverOpen != nil && store.ContextPopoverOpen.Peek() {
			store.ContextPopoverOpen.Set(false)
			return
		}
		if store.Overlay != nil && store.Overlay.Peek() != OverlayNone {
			store.CloseOverlay()
			return
		}
		if store.Streaming.Peek() && !store.HasPendingApproval() && cb.OnStop != nil {
			cb.OnStop()
		}
	})
	return rootBox.Children(func() {
		ui.Column().Style(
			s.Width(s.Fill),
			s.Height(s.Fill),
		).Children(func() {
			renderCompactSessionHeader(tok, store, cb)

			ui.Show(inSubagentDrillDown, func() {
				renderSubagentDrillDownView(tok, store, mdOpts)
			}, func() {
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
						scrollState := store.ChatScrollState()
						scrollOffset := cb.ScrollOffset
						if scrollOffset == nil {
							scrollOffset = store.ScrollOffset
						}
						forceBottom := false
						if store.ScrollToBottomSeq != nil {
							if seq := store.ScrollToBottomSeq.Peek(); seq > 0 && int64(seq) != store.lastHandledScrollBottomSeq.Load() {
								store.lastHandledScrollBottomSeq.Store(int64(seq))
								forceBottom = true
							}
						}
						prevY := ui.Untrack(scrollState.Y)
						prevMaxY := ui.Untrack(scrollState.MaxY)
						restoreY := prevY
						if restoreY <= 0 && scrollOffset != nil {
							restoreY = scrollOffset.Peek()
						}
						restoreMidFeed := !forceBottom && restoreY > 0 && (prevMaxY <= 0 || restoreY < prevMaxY-32)

						list := ui.List(store.Turns, func(t *agent.TurnModel) string {
							if t == nil {
								return ""
							}
							return t.ID
						}, func(t *agent.TurnModel, _ ui.ListRow) {
							if t == nil {
								return
							}
							ext := store.TurnExtOf(t.ID)
							rowWrap := ui.Column().Style(
								s.Width(s.Fill),
								s.MinWidth(0),
								s.Align(s.Center),
								s.Dynamic(func() s.Attr {
									turns := store.Turns.Get()
									if len(turns) > 0 && turns[len(turns)-1] == t {
										return s.Padding(0, 0, float32(tok.Spacing24), 0)
									}
									return s.Padding(0)
								}),
							)
							if !t.Mine {
								attachAssistantTurnMenu(tok, rowWrap, t, ext, store, cb)
							}
							rowWrap.Children(func() {
								ui.Column().Style(
									s.Width(s.Fill),
									s.MinWidth(0),
									s.MaxWidth(760),
									s.Gap(float32(tok.Spacing4)),
								).Children(func() {
									if t.Mine {
										renderUserBubbleZH(tok, t, ext, store, cb)
										return
									}
									renderAssistantTurnZH(tok, t, ext, store, cb, agent.TurnOptions{
										Markdown:       mdOpts,
										StaticOrb:      cb.StaticOrb,
										OnOpenCitation: cb.OnOpenCitation,
									}, cb.OnOpenMediaArtifact)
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
								s.Gap(float32(tok.Spacing16)),
							)
						if restoreMidFeed {
							list.HoldPlace()
						}
						list.Element.TrackScroll(scrollState)
						if restoreMidFeed {
							scrollState.ScrollTo(0, restoreY)
						} else if c := tryCurrentUIContext(); c != nil {
							c.Post(func() {
								if list.Valid() {
									list.ScrollToEnd()
								}
							})
						}
						if store.ScrollToBottomSeq != nil {
							ui.Effect(func() {
								seq := store.ScrollToBottomSeq.Get()
								if seq <= 0 || int64(seq) == store.lastHandledScrollBottomSeq.Load() {
									return
								}
								store.lastHandledScrollBottomSeq.Store(int64(seq))
								if list.Valid() {
									list.ScrollToEnd()
								}
								if c := tryCurrentUIContext(); c != nil {
									c.Post(func() {
										if list.Valid() {
											list.ScrollToEnd()
										}
									})
								}
							})
						}
						if scrollOffset != nil {
							ui.Watch(scrollState.Y, func(y, _ float32) {
								scrollOffset.Set(y)
							})
						}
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
									s.Attach(s.AnchorBottom, s.AnchorBottom),
									s.Bottom(float32(tok.Spacing12)),
									s.ZIndex(20),
									s.Direction(s.Horizontal),
									s.Align(s.Center),
									s.Justify(s.Center),
									s.Gap(float32(tok.Spacing4)),
									s.Padding(float32(tok.Spacing4), float32(tok.Spacing12)),
									s.MinHeight(float32(tok.Spacing32)),
									s.Radius(float32(tok.ControlRadius)),
									s.Background(tok.Surface),
									s.BorderWidth(1),
									s.BorderColor(tok.Line2),
									s.Hover(s.Background(tok.Elevated), s.BorderColor(tok.Line3)),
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

		// Tern-OMP Overlay Sheet dispatcher (/login, /logout, /model, sessions, /skills, /mcp, /usage).
		if !store.RootOverlayMounted {
			renderOverlayDispatcher(tok, store, cb)
		}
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
							s.FocusVisible(s.BorderWidth(1), s.BorderColor(tok.Line4)),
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

var (
	reChatMDHeading    = regexp.MustCompile(`^\s{0,3}#{1,6}[ \t]+`)
	reChatMDBlockquote = regexp.MustCompile(`^\s*>[ \t]?`)
	reChatMDTaskList   = regexp.MustCompile(`^\s*[-*+][ \t]+\[[ xX]\][ \t]+`)
	reChatMDUnordered  = regexp.MustCompile(`^\s*[-*+][ \t]+`)
	reChatMDHRule      = regexp.MustCompile(`^\s*(?:[-*_]\s*){3,}$`)
	reChatMDTableDelim = regexp.MustCompile(`^\s*\|?(?:\s*:?-{1,}:?\s*\|)+\s*:?-{1,}:?\s*\|?\s*$`)
	reChatMDImage      = regexp.MustCompile(`!\[([^\]]*)\]\([^)]*\)`)
	reChatMDLink       = regexp.MustCompile(`\[([^\]]+)\]\([^)]*\)`)
	reChatMDInlineCode = regexp.MustCompile("`([^`\r\n]+)`")
	reChatMDBoldStar   = regexp.MustCompile(`\*\*([^*\r\n]+?)\*\*`)
	reChatMDBoldUnder  = regexp.MustCompile(`__([^_\r\n]+?)__`)
	reChatMDStrike     = regexp.MustCompile(`~~([^~\r\n]+?)~~`)
	reChatMDItalicStar = regexp.MustCompile(`\*([^*\r\n]+?)\*`)
	reChatMDMultiBlank = regexp.MustCompile(`\n{3,}`)
)

func writeChatClipboard(fallbackCtx *ui.Context, text string) {
	if ctx := tryCurrentUIContext(); ctx != nil {
		ctx.WriteClipboard(text)
		return
	}
	if fallbackCtx != nil {
		fallbackCtx.WriteClipboard(text)
	}
}

// stripMarkdownPlainText removes Markdown fences, headings, emphasis, links,
// and table delimiters while preserving readable plain text and code contents.
func stripMarkdownPlainText(md string) string {
	norm := strings.ReplaceAll(strings.ReplaceAll(md, "\r\n", "\n"), "\r", "\n")
	if strings.TrimSpace(norm) == "" {
		return ""
	}
	stripInline := func(line string) string {
		s := reChatMDImage.ReplaceAllString(line, "$1")
		s = reChatMDLink.ReplaceAllString(s, "$1")
		s = reChatMDInlineCode.ReplaceAllString(s, "$1")
		s = reChatMDBoldStar.ReplaceAllString(s, "$1")
		s = reChatMDBoldUnder.ReplaceAllString(s, "$1")
		s = reChatMDStrike.ReplaceAllString(s, "$1")
		s = reChatMDItalicStar.ReplaceAllString(s, "$1")
		return s
	}

	rawLines := strings.Split(norm, "\n")
	out := make([]string, 0, len(rawLines))
	inFence := false
	fenceChar := byte(0)

	for _, line := range rawLines {
		trimmed := strings.TrimSpace(line)
		if !inFence {
			if strings.HasPrefix(trimmed, "```") {
				inFence = true
				fenceChar = '`'
				continue
			}
			if strings.HasPrefix(trimmed, "~~~") {
				inFence = true
				fenceChar = '~'
				continue
			}
		} else {
			if (fenceChar == '`' && strings.HasPrefix(trimmed, "```")) ||
				(fenceChar == '~' && strings.HasPrefix(trimmed, "~~~")) {
				inFence = false
				fenceChar = 0
				continue
			}
			out = append(out, line)
			continue
		}

		if trimmed == "" {
			out = append(out, "")
			continue
		}
		if reChatMDHRule.MatchString(trimmed) || reChatMDTableDelim.MatchString(trimmed) {
			continue
		}
		if strings.HasPrefix(trimmed, "|") && strings.Count(trimmed, "|") >= 2 {
			body := strings.Trim(trimmed, "|")
			parts := strings.Split(body, "|")
			cells := make([]string, len(parts))
			for i, p := range parts {
				cells[i] = strings.TrimSpace(stripInline(p))
			}
			out = append(out, strings.Join(cells, "\t"))
			continue
		}

		clean := reChatMDBlockquote.ReplaceAllString(line, "")
		clean = reChatMDHeading.ReplaceAllString(clean, "")
		clean = reChatMDTaskList.ReplaceAllString(clean, "")
		clean = reChatMDUnordered.ReplaceAllString(clean, "")
		clean = stripInline(clean)
		out = append(out, strings.TrimRight(clean, " \t"))
	}

	joined := strings.Join(out, "\n")
	joined = reChatMDMultiBlank.ReplaceAllString(joined, "\n\n")
	return strings.TrimSpace(joined)
}

func renderUserBubbleZH(tok tokens.Tokens, turn *agent.TurnModel, ext *TurnExt, store *ChatStore, cb ChatCallbacks) {
	c := tryCurrentUIContext()
	ui.Column().Style(s.Width(s.Fill), s.Align(s.End), s.Gap(float32(tok.Spacing4))).Children(func() {
		bubbleEl := ui.Box().Style(
			s.Padding(float32(tok.Spacing8), float32(tok.Spacing16)),
			s.Radius(float32(tok.PanelRadius)),
			s.Background(tok.Fill2),
			s.BorderWidth(0),
			s.MaxWidth(520),
		)
		craft.ContextMenu(tok, bubbleEl, func(m *craft.Menu) {
			txt := strings.TrimRight(turn.Text.Peek(), "\r\n")
			empty := strings.TrimSpace(txt) == ""
			m.Item("复制内容").Disabled(empty).OnClick(func() {
				if empty {
					return
				}
				writeChatClipboard(c, txt)
			})
			canResend := cb.OnSend != nil || (store != nil && store.Hooks.OnRetryLast != nil)
			if canResend {
				m.Item("重新发送").Disabled(empty).OnClick(func() {
					if empty {
						return
					}
					if store != nil && store.Hooks.OnRetryLast != nil {
						store.Hooks.OnRetryLast(txt)
						return
					}
					if cb.OnSend != nil {
						cb.OnSend(txt)
					}
				})
			}
		})
		bubbleEl.Children(func() {
			// Omit per-Text .Selectable() because list.Element already owns shared
			// selection and Text.Selectable() attaches its own EditItems ContextMenu
			// that would shadow bubbleEl's craft.ContextMenu.
			ui.Text(turn.Text).Style(
				s.FontSize(float32(tok.TextBody)),
				s.TextColor(tok.Text),
			)
		})
		renderQuietTurnActions(tok, turn, ext, store, true)
	})
}

func resolveTurnEntryID(ext *TurnExt) string {
	if ext == nil {
		return ""
	}
	if ext.EntryIDSig != nil {
		if sigID := strings.TrimSpace(ext.EntryIDSig.Peek()); sigID != "" {
			return sigID
		}
	}
	return strings.TrimSpace(ext.EntryID)
}

func attachAssistantTurnMenu(tok tokens.Tokens, target ui.Element, turn *agent.TurnModel, ext *TurnExt, store *ChatStore, cb ChatCallbacks) {
	c := tryCurrentUIContext()
	insertChecked := cb.OnInsertAsterMLChecked
	if insertChecked == nil && store != nil {
		insertChecked = store.OnInsertAsterMLChecked
	}
	insertFn := cb.OnInsertAsterML
	if insertFn == nil && store != nil {
		insertFn = store.OnInsertAsterML
	}
	craft.ContextMenu(tok, target, func(m *craft.Menu) {
		rawMD := strings.TrimRight(turn.Text.Peek(), "\r\n")
		empty := strings.TrimSpace(rawMD) == ""
		m.Item("复制 Markdown").Disabled(empty).OnClick(func() {
			if empty {
				return
			}
			writeChatClipboard(c, rawMD)
		})
		m.Item("复制纯文本").Disabled(empty).OnClick(func() {
			plain := stripMarkdownPlainText(rawMD)
			if plain == "" {
				return
			}
			writeChatClipboard(c, plain)
		})
		if insertChecked != nil || insertFn != nil {
			canInsert := !empty && (store == nil || store.CanInsertIntoActiveNote())
			m.Separator()
			m.Item("插入当前笔记").Disabled(!canInsert).OnClick(func() {
				trimmed := strings.TrimSpace(rawMD)
				if trimmed == "" {
					return
				}
				if store != nil && !store.CanInsertIntoActiveNote() {
					return
				}
				if insertChecked != nil {
					_ = insertChecked(trimmed)
					return
				}
				insertFn(trimmed)
			})
		}
		entryID := resolveTurnEntryID(ext)
		canBranch := store != nil && store.Hooks.OnBranch != nil && entryID != ""
		canRewind := store != nil && store.Hooks.OnRewind != nil && entryID != ""
		m.Separator()
		m.Item("从此分叉").Disabled(!canBranch).OnClick(func() {
			if canBranch {
				_, _ = store.Hooks.OnBranch(entryID, "分叉试验")
			}
		})
		m.Item("回退到此").Disabled(!canRewind).OnClick(func() {
			if canRewind {
				_ = store.Hooks.OnRewind(entryID)
			}
		})
	})
}

func renderAssistantTurnZH(tok tokens.Tokens, turn *agent.TurnModel, ext *TurnExt, store *ChatStore, cb ChatCallbacks, opts agent.TurnOptions, onOpenMedia func(string)) {
	mdOpts := opts.Markdown
	if mdOpts == nil {
		mdOpts = &markdown.Options{ShareSelection: true}
	}
	orbPadTop := float32(tok.Spacing4) * 0.5
	turnRow := ui.Row().Style(
		s.Width(s.Fill),
		s.MaxWidth(760),
		s.Align(s.Start),
		s.Gap(float32(tok.Spacing12)),
	)
	attachAssistantTurnMenu(tok, turnRow, turn, ext, store, cb)
	turnRow.Children(func() {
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
			// Separate ThinkingPill with live/settled timer.
			hasThinking := ui.NewMemo(func() bool {
				return strings.TrimSpace(turn.Thinking.Get()) != ""
			})
			ui.Show(hasThinking, func() {
				renderThinkingPillZH(tok, turn, ext)
			})

			// Calm frameless Work Fold (groups read calls, folded pre-tool narrations, action receipts & tool timeline).
			hasActivities := ui.NewMemo(func() bool {
				return len(turn.Activities.Get()) > 0
			})
			ui.Show(hasActivities, func() {
				renderWorkFoldZH(tok, turn.Activities, turn.Expanded, turn.Done, ext, store)
			})

			// Dedicated SubagentCards (cap 4 visible).
			if ext != nil {
				hasSubs := ui.NewMemo(func() bool { return len(ext.Subagents.Get()) > 0 })
				ui.Show(hasSubs, func() {
					renderSubagentCardsZH(tok, ext.Subagents, store)
				})
				hasTx := ui.NewMemo(func() bool { return strings.TrimSpace(ext.TxSummary.Get()) != "" })
				ui.Show(hasTx, func() {
					renderActionReceiptLine(tok, ext.TxSummary, ext.TxDiff)
				})
				if ext.AskAnswers != nil {
					hasAnswers := ui.NewMemo(func() bool { return len(ext.AskAnswers.Get()) > 0 })
					ui.Show(hasAnswers, func() {
						ui.Dynamic(func() {
							renderAskUserAnswerEchoes(tok, ext.AskAnswers.Get())
						})
					})
				}
			}

			hasText := ui.NewMemo(func() bool {
				return turn.Text.Get() != "" || !turn.Done.Get()
			})
			formattedText := ui.NewMemo(func() string {
				return formatChatInlineLaTeX(turn.Text.Get())
			})
			var md *markdown.ViewElement
			ui.Show(hasText, func() {
				md = markdown.Stream(formattedText, turn.Done, mdOpts)
				md.Style(s.Width(s.Fill), s.MinWidth(0))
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

			if ext != nil && ext.Artifacts != nil {
				hasArtifacts := ui.NewMemo(func() bool {
					return len(ext.Artifacts.Get()) > 0
				})
				ui.Show(hasArtifacts, func() {
					ui.Dynamic(func() {
						if arts := ext.Artifacts.Get(); len(arts) > 0 {
							chatfence.RenderMediaStrip(tok, arts, func(art chatfence.MediaArtifact) {
								dispatchMediaArtifactOpen(art, onOpenMedia, store.Hooks.OnOpenMediaArtifact, opts.OnOpenCitation)
							})
						}
					})
				})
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

			if ext != nil {
				hasCancelled := ui.NewMemo(func() bool { return ext.Cancelled.Get() })
				ui.Show(hasCancelled, func() {
					ui.Text("已停止生成").Style(
						s.FontSize(float32(tok.TextMeta)),
						s.TextColor(tok.TextPlaceholder),
					)
				})
			}

			hasErr := ui.NewMemo(func() bool {
				return strings.TrimSpace(turn.Error.Get()) != ""
			})
			ui.Show(hasErr, func() {
				ui.Row().Style(
					s.Width(s.Fill),
					s.Align(s.Center),
					s.Justify(s.SpaceBetween),
					s.Gap(float32(tok.Spacing8)),
					s.Background(tok.DangerBg),
					s.BorderWidth(0),
					s.Radius(float32(tok.ControlRadius)),
					s.Padding(float32(tok.Spacing8), float32(tok.Spacing12)),
				).Children(func() {
					ui.Text(func() string {
						return humanizeTurnErrorText("", turn.Error.Get())
					}).Style(
						s.FontSize(float32(tok.TextMeta)),
						s.TextColor(tok.DangerText),
						s.Grow(1),
						s.MinWidth(0),
					)
					components.ButtonWith("切换模型", components.ButtonOptions{
						Variant: components.ButtonGhost,
					}).Style(s.Radius(float32(tok.ControlRadius))).OnClick(func() {
						store.OpenOverlay(OverlayModel)
					})
				})
			})

			hasPendingDiff := ui.NewMemo(func() bool {
				if !isRevealed.Get() {
					return false
				}
				spec := turn.Approval.Get()
				return spec != nil && spec.URI != askUserPromptURI && strings.TrimSpace(spec.DiffPreview) != ""
			})
			ui.Show(hasPendingDiff, func() {
				ui.Dynamic(func() {
					if spec := turn.Approval.Get(); spec != nil {
						renderPendingDiffPreviewZH(tok, *spec)
					}
				})
			})

			// Quiet turn actions after response finishes.
			ui.Show(func() bool { return turn.Done.Get() && strings.TrimSpace(turn.Text.Get()) != "" }, func() {
				renderQuietTurnActions(tok, turn, ext, store, false)
			})

			// Inline 1px hairline Compaction Dividers anchored to this turn.
			if ext != nil {
				hasComp := ui.NewMemo(func() bool { return len(ext.Compactions.Get()) > 0 })
				ui.Show(hasComp, func() {
					ui.Dynamic(func() {
						for _, cd := range ext.Compactions.Get() {
							renderCompactionDivider(tok, cd)
						}
					})
				})
			}
		})
	})
}

func renderThinkingPillZH(tok tokens.Tokens, turn *agent.TurnModel, ext *TurnExt) {
	open := ui.NewSignal(false)
	labelFn := func() string {
		if !turn.Done.Get() {
			return "思考中…"
		}
		if ext != nil {
			if ms := ext.ThinkingMs.Get(); ms > 0 {
				return fmt.Sprintf("已思考 %.1fs", float64(ms)/1000.0)
			}
		}
		return "已思考"
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(float32(tok.Spacing4))).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(float32(tok.Spacing8)),
		).Children(func() {
			ui.ButtonBase().
				Label("推理过程").
				Style(
					s.Direction(s.Horizontal),
					s.Align(s.Center),
					s.AlignSelf(s.Start),
					s.Gap(float32(tok.Spacing4)),
					s.Padding(float32(tok.Spacing4), float32(tok.Spacing8)),
					s.Radius(float32(tok.ControlRadius)),
					s.Background(s.Transparent),
					s.BorderWidth(0),
					s.Hover(s.Background(tok.GhostHover)),
					s.Cursor(s.CursorPointer),
				).
				Children(func() {
					ui.Show(open, func() {
						components.IconBoxSized(lucide.ChevronDown(), tok.IconSm, tok.TextPlaceholder)
					}, func() {
						components.IconBoxSized(lucide.ChevronRight(), tok.IconSm, tok.TextPlaceholder)
					})
					components.IconBoxSized(lucide.Sparkles(), tok.IconSm, tok.TextMuted)
					ui.Text(labelFn).Style(
						s.FontSize(float32(tok.TextMeta)),
						s.FontWeight(s.Medium),
						s.FontFeatures("tnum"),
						s.TextColor(tok.TextMuted),
						s.SingleLine(true),
					)
				}).
				OnClick(func() { open.Set(!open.Peek()) })

			ui.Show(open, func() {
				renderInlineCopyBtn(tok, "复制推理", func() string {
					return strings.TrimSpace(turn.Thinking.Peek())
				})
			})
		})

		ui.Show(open, func() {
			ui.Row().Style(
				s.Width(s.Fill),
				s.Padding(float32(tok.Spacing4), 0, float32(tok.Spacing4), float32(tok.Spacing12)),
				s.Gap(float32(tok.Spacing8)),
			).Children(func() {
				ui.Box().Style(s.Width(1), s.Background(tok.Line2))
				ui.Text(func() string { return strings.TrimSpace(turn.Thinking.Get()) }).Style(
					s.FontSize(float32(tok.TextMeta)),
					s.TextColor(tok.TextMuted),
					s.Grow(1),
				)
			})
		})
	})
}

func renderSubagentCardsZH(tok tokens.Tokens, subsSig *ui.Signal[[]SubagentStatus], store *ChatStore) {
	showAll := ui.NewSignal(false)
	ui.Dynamic(func() {
		subs := subsSig.Get()
		if len(subs) == 0 {
			return
		}
		limit := len(subs)
		if !showAll.Get() && limit > CollapsedSubagentLimit {
			limit = CollapsedSubagentLimit
		}
		ui.Column().Style(s.Width(s.Fill), s.Gap(float32(tok.Spacing4))).Children(func() {
			for i := 0; i < limit; i++ {
				sub := subs[i]
				title := subagentDisplayTitle(sub.AgentID, sub.TaskTitle)
				ui.ButtonBase().
					Label("查看后台分析 " + title).
					Style(
						s.Width(s.Fill),
						s.Direction(s.Horizontal),
						s.Align(s.Center),
						s.Justify(s.SpaceBetween),
						s.Gap(float32(tok.Spacing8)),
						s.Padding(float32(tok.Spacing4), float32(tok.Spacing8)),
						s.Radius(float32(tok.ControlRadius)),
						s.Background(tok.Fill1),
						s.BorderWidth(0),
						s.Hover(s.Background(tok.Fill2)),
						s.Cursor(s.CursorPointer),
					).
					Children(func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(float32(tok.Spacing8)), s.Grow(1), s.MinWidth(0)).Children(func() {
							if sub.IsError {
								geo.StatusGlyph(tok, geo.StatusDanger, geo.WithStatusSize(float32(tok.Spacing12)), geo.WithStatusLabel("执行失败"))
							} else if sub.Cancelled {
								geo.StatusGlyph(tok, geo.StatusDraft, geo.WithStatusSize(float32(tok.Spacing12)), geo.WithStatusLabel("已停止"))
							} else if sub.Done {
								geo.StatusGlyph(tok, geo.StatusDone, geo.WithSignalDone(), geo.WithStatusSize(float32(tok.Spacing12)), geo.WithStatusLabel("已完成"))
							} else {
								geo.ProgressRing(tok, 0.6, geo.WithProgressStyle(geo.StyleRing), geo.WithProgressSize(float32(tok.Spacing12)), geo.WithProgressColor(tok.TextMuted), geo.WithProgressLabel("子任务运行中"))
							}
							ui.Text(title).Style(
								s.FontSize(float32(tok.TextMeta)),
								s.FontWeight(s.Medium),
								s.TextColor(tok.Text),
								s.SingleLine(true),
								s.NoShrink(true),
							)
							ui.Text(formatSubagentStepZH(sub.Text, "")).Style(
								s.FontSize(float32(tok.TextMeta)),
								s.TextColor(tok.TextMuted),
								s.SingleLine(true),
								s.Ellipsis("…"),
								s.MinWidth(0),
							)
						})
						components.IconBoxSized(lucide.ChevronRight(), tok.IconSm, tok.TextPlaceholder)
					}).
					OnClick(func() {
						if store != nil {
							store.OpenSubagentDrillDown(sub.AgentID)
						}
					})
			}
			if !showAll.Get() && len(subs) > CollapsedSubagentLimit {
				rem := len(subs) - CollapsedSubagentLimit
				ui.ButtonBase().
					Label(fmt.Sprintf("展开其余 %d 个子任务", rem)).
					Style(
						s.AlignSelf(s.Start),
						s.Padding(float32(tok.Spacing4), float32(tok.Spacing8)),
						s.Background(s.Transparent),
						s.BorderWidth(0),
						s.Cursor(s.CursorPointer),
					).
					Children(func() {
						ui.Text(fmt.Sprintf("+ %d 个子任务…", rem)).Style(
							s.FontSize(float32(tok.TextMeta)),
							s.TextColor(tok.TextMuted),
						)
					}).
					OnClick(func() { showAll.Set(true) })
			}
		})
	})
}

func renderActionReceiptLine(tok tokens.Tokens, summary *ui.Signal[string], diffSig *ui.Signal[string]) {
	diffOpen := ui.NewSignal(false)
	hasDiff := ui.NewMemo(func() bool {
		return diffSig != nil && strings.TrimSpace(diffSig.Get()) != ""
	})
	ui.Column().Style(
		s.Width(s.Fill),
		s.Gap(float32(tok.Spacing4)),
	).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(float32(tok.Spacing8)),
			s.Padding(float32(tok.Spacing4), float32(tok.Spacing8)),
		).Children(func() {
			ui.Row().Style(
				s.Align(s.Center),
				s.Gap(float32(tok.Spacing8)),
				s.Grow(1),
				s.MinWidth(0),
			).Children(func() {
				ui.Box().Style(s.Width(1), s.Height(float32(tok.Spacing16)), s.Background(tok.Line2))
				components.IconBoxSized(lucide.Check(), tok.IconSm, tok.SuccessText)
				ui.Text(summary).Style(
					s.FontSize(float32(tok.TextMeta)),
					s.FontWeight(s.Medium),
					s.TextColor(tok.TextMuted),
					s.SingleLine(true),
					s.Ellipsis("…"),
					s.MinWidth(0),
				)
			})
			ui.Show(hasDiff, func() {
				ui.ButtonBase().
					Label("查看变更").
					Style(
						s.Direction(s.Horizontal),
						s.Align(s.Center),
						s.Gap(float32(tok.Spacing4)),
						s.Padding(float32(tok.Spacing4), float32(tok.Spacing8)),
						s.Radius(float32(tok.ControlRadius)),
						s.Background(s.Transparent),
						s.Hover(s.Background(tok.Fill1)),
						s.BorderWidth(0),
						s.Cursor(s.CursorPointer),
						s.NoShrink(true),
					).
					Children(func() {
						ui.Text(func() string {
							if diffOpen.Get() {
								return "收起变更"
							}
							return "查看变更"
						}).Style(
							s.FontSize(float32(tok.TextMeta)),
							s.TextColor(tok.TextMuted),
							s.SingleLine(true),
						)
						ui.Show(diffOpen, func() {
							components.IconBoxSized(lucide.ChevronDown(), tok.IconSm, tok.TextMuted)
						}, func() {
							components.IconBoxSized(lucide.ChevronRight(), tok.IconSm, tok.TextMuted)
						})
					}).
					OnClick(func() { diffOpen.Set(!diffOpen.Peek()) })
			})
		})

		ui.Show(func() bool { return hasDiff.Get() && diffOpen.Get() }, func() {
			ui.Dynamic(func() {
				raw := strings.TrimSpace(diffSig.Get())
				if raw == "" {
					return
				}
				renderCollapsibleDiffBox(tok, raw)
			})
		})
	})
}

func renderCollapsibleDiffBox(tok tokens.Tokens, diffText string) {
	lines := strings.Split(diffText, "\n")
	truncated := false
	const maxDiffLines = 60
	if len(lines) > maxDiffLines {
		lines = lines[:maxDiffLines]
		truncated = true
	}
	ui.Column().Style(
		s.Width(s.Fill),
		s.Padding(float32(tok.Spacing8), float32(tok.Spacing12)),
		s.Gap(2),
		s.Radius(float32(tok.ControlRadius)),
		s.Background(tok.Fill1),
		s.BorderWidth(1),
		s.BorderColor(tok.Line1),
	).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Padding(0, 0, float32(tok.Spacing4), 0),
		).Children(func() {
			ui.Text("变更详情").Style(
				s.FontSize(float32(tok.TextMeta)),
				s.FontWeight(s.Medium),
				s.TextColor(tok.TextMuted),
			)
			renderInlineCopyBtn(tok, "复制变更", func() string { return diffText })
		})
		for _, line := range lines {
			col := tok.TextMuted
			bg := s.Transparent
			switch {
			case strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++"):
				col = tok.SuccessText
				bg = tok.SuccessBg
			case strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---"):
				col = tok.DangerText
				bg = tok.DangerBg
			case strings.HasPrefix(line, "@@"):
				col = tok.InfoText
			}
			ui.Box().Style(
				s.Width(s.Fill),
				s.Padding(0, float32(tok.Spacing4)),
				s.Radius(float32(tok.Spacing4)/2),
				s.Background(bg),
			).Children(func() {
				ui.Text(line).Style(
					s.FontSize(float32(tok.TextMeta)),
					s.TextColor(col),
				)
			})
		}
		if truncated {
			ui.Text("… 仅展示前 60 行变更").Style(
				s.FontSize(float32(tok.TextMeta)),
				s.TextColor(tok.TextPlaceholder),
			)
		}
	})
}

func renderAskUserAnswerEchoes(tok tokens.Tokens, echoes []AskUserEcho) {
	ui.Column().Style(
		s.Width(s.Fill),
		s.Gap(float32(tok.Spacing4)),
	).Children(func() {
		for _, ec := range echoes {
			prefix := "已回复"
			body := ec.Answer
			if ec.Skipped {
				prefix = "已跳过提问"
				if ec.Question != "" {
					body = ec.Question
				} else {
					body = "使用默认策略继续"
				}
			} else if ec.Question != "" {
				body = ec.Question + " → " + ec.Answer
			}
			ui.Row().Style(
				s.Width(s.Fill),
				s.Align(s.Center),
				s.Gap(float32(tok.Spacing8)),
				s.Padding(float32(tok.Spacing4), float32(tok.Spacing8)),
				s.Radius(float32(tok.ControlRadius)),
				s.Background(tok.Fill1),
				s.BorderWidth(1),
				s.BorderColor(tok.Line1),
			).Children(func() {
				components.IconBoxSized(lucide.Check(), tok.IconSm, tok.TextMuted)
				ui.Text(prefix).Style(
					s.FontSize(float32(tok.TextMeta)),
					s.FontWeight(s.Semibold),
					s.TextColor(tok.TextMuted),
					s.SingleLine(true),
					s.NoShrink(true),
				)
				ui.Text(body).Style(
					s.FontSize(float32(tok.TextMeta)),
					s.TextColor(tok.Text),
					s.Grow(1),
					s.MinWidth(0),
				)
			})
		}
	})
}

func dispatchMediaArtifactOpen(
	art chatfence.MediaArtifact,
	onOpenMedia func(string),
	hookOpenMedia func(string),
	onOpenCitation func(agent.CitationItem),
) {
	targetPath := strings.TrimSpace(art.Path)
	if targetPath == "" {
		targetPath = strings.TrimSpace(art.RelPath)
	}
	if onOpenMedia != nil && targetPath != "" {
		onOpenMedia(targetPath)
		return
	}
	if hookOpenMedia != nil && targetPath != "" {
		hookOpenMedia(targetPath)
		return
	}
	if onOpenCitation == nil {
		return
	}
	lbl := art.RelPath
	if lbl == "" {
		lbl = art.Path
	}
	onOpenCitation(agent.CitationItem{
		ID:    art.Path,
		Label: lbl,
		URI:   mediaFallbackCitationURI(art),
	})
}

// mediaFallbackCitationURI produces a safe fallback URI for media artifacts
// when OnOpenMediaArtifact is unset — routing through gallery://file/... or
// file://... instead of vault://<png> so binary charts are never sent into
// the .md text editor.
func mediaFallbackCitationURI(art chatfence.MediaArtifact) string {
	rel := strings.TrimLeft(filepath.ToSlash(strings.TrimSpace(art.RelPath)), "/")
	if rel != "" && !strings.HasPrefix(rel, "..") {
		return "gallery://file/" + rel
	}
	p := filepath.ToSlash(strings.TrimSpace(art.Path))
	if p == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(p), "file://") {
		return p
	}
	if strings.HasPrefix(p, "/") {
		return "file://" + p
	}
	return "file:///" + p
}

const maxMarkdownLocalImageBytes = 24 << 20 // 24 MiB safety cap

// loadLocalMarkdownImage resolves local filesystem or vault-relative image
// paths inside Markdown ![alt](src) tags safely for chatfence.Config.LoadImage.
func loadLocalMarkdownImage(vaultRoot, rawURL string) (ui.ImageSource, error) {
	ref := strings.TrimSpace(rawURL)
	if ref == "" {
		return nil, fmt.Errorf("empty image path")
	}
	low := strings.ToLower(ref)
	if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") || strings.HasPrefix(low, "data:") {
		return nil, fmt.Errorf("unsupported remote image url %q", ref)
	}
	localPath := ref
	if strings.HasPrefix(low, "file://") {
		if u, err := url.Parse(ref); err == nil {
			p := u.Path
			if u.Host != "" {
				p = "//" + u.Host + p
			}
			// Handle Windows drive letter form /C:/...
			if len(p) >= 3 && p[0] == '/' && ((p[1] >= 'A' && p[1] <= 'Z') || (p[1] >= 'a' && p[1] <= 'z')) && p[2] == ':' {
				p = p[1:]
			}
			localPath = filepath.FromSlash(p)
		}
	} else if strings.HasPrefix(low, "vault://") {
		rel := strings.TrimPrefix(ref[len("vault://"):], "file/")
		rel = strings.TrimLeft(rel, "/")
		if strings.TrimSpace(vaultRoot) == "" {
			return nil, fmt.Errorf("vault root unavailable for %q", ref)
		}
		localPath = filepath.Join(vaultRoot, filepath.FromSlash(rel))
	} else if !filepath.IsAbs(localPath) {
		if strings.TrimSpace(vaultRoot) != "" {
			cand := filepath.Join(vaultRoot, filepath.FromSlash(localPath))
			if _, err := os.Stat(cand); err == nil {
				localPath = cand
			}
		}
	}
	info, err := os.Stat(localPath)
	if err != nil {
		return nil, err
	}
	if info.IsDir() || info.Size() <= 0 || info.Size() > maxMarkdownLocalImageBytes {
		return nil, fmt.Errorf("invalid image file %q", localPath)
	}
	data, err := os.ReadFile(localPath)
	if err != nil {
		return nil, err
	}
	ext := strings.ToLower(filepath.Ext(localPath))
	if ext == ".svg" || strings.Contains(strings.ToLower(string(data[:min(len(data), 512)])), "<svg") {
		svg, _, err := chatfence.PrepareSVGSrc(string(data))
		if err != nil {
			return nil, err
		}
		return svg, nil
	}
	bmp, err := ui.DecodeBitmapScaled(data, 1280)
	if err != nil {
		return nil, err
	}
	return bmp, nil
}

func renderCompactionDivider(tok tokens.Tokens, div CompactionDivider) {
	expanded := ui.NewSignal(false)
	label := "已精简早期对话"
	if div.CompactedCount > 0 {
		label = fmt.Sprintf("已精简 %d 条早期消息", div.CompactedCount)
	}
	if len(div.PreservedInvariants) > 0 {
		label += fmt.Sprintf(" · 保留 %d 项实验约束", len(div.PreservedInvariants))
	}
	if div.Label != "" {
		label = div.Label
	}

	ui.Column().Style(s.Width(s.Fill), s.Gap(float32(tok.Spacing4)), s.Padding(float32(tok.Spacing4), 0)).Children(func() {
		ui.ButtonBase().
			Label(label).
			Style(
				s.Width(s.Fill),
				s.Direction(s.Horizontal),
				s.Align(s.Center),
				s.Gap(float32(tok.Spacing8)),
				s.Padding(float32(tok.Spacing4), 0),
				s.Background(s.Transparent),
				s.BorderWidth(0),
				s.Cursor(s.CursorPointer),
			).
			Children(func() {
				ui.Box().Style(s.Grow(1), s.Height(1), s.Background(tok.Line1))
				ui.Text(label).Style(
					s.FontSize(float32(tok.TextMeta)),
					s.TextColor(tok.TextPlaceholder),
					s.SingleLine(true),
					s.NoShrink(true),
				)
				ui.Show(expanded, func() {
					components.IconBoxSized(lucide.ChevronDown(), tok.IconSm, tok.TextPlaceholder)
				}, func() {
					components.IconBoxSized(lucide.ChevronRight(), tok.IconSm, tok.TextPlaceholder)
				})
				ui.Box().Style(s.Grow(1), s.Height(1), s.Background(tok.Line1))
			}).
			OnClick(func() { expanded.Set(!expanded.Peek()) })

		ui.Show(expanded, func() {
			ui.Column().Style(
				s.Width(s.Fill),
				s.Padding(float32(tok.Spacing8), float32(tok.Spacing12)),
				s.Gap(float32(tok.Spacing4)),
				s.Radius(float32(tok.ControlRadius)),
				s.Background(tok.Fill1),
			).Children(func() {
				if len(div.PreservedInvariants) > 0 {
					ui.Text("保留约束：" + strings.Join(div.PreservedInvariants, "；")).Style(
						s.FontSize(float32(tok.TextMeta)),
						s.FontWeight(s.Medium),
						s.TextColor(tok.Text),
					)
				}
				if strings.TrimSpace(div.Summary) != "" {
					ui.Text(div.Summary).Style(
						s.FontSize(float32(tok.TextMeta)),
						s.TextColor(tok.TextMuted),
					)
				}
			})
		})
	})
}

// renderInlineCopyBtn implements Alma's calm 2-second inline Copy -> ✓ icon morph
// with zero noisy toast banners and automatic timer cleanup on unmount.
func renderInlineCopyBtn(tok tokens.Tokens, label string, getText func() string) {
	copied := ui.NewSignal(false)
	c := tryCurrentUIContext()
	var cancelReset func()
	ui.OnCleanup(func() {
		if cancelReset != nil {
			cancelReset()
			cancelReset = nil
		}
	})

	ui.Dynamic(func() {
		isCopied := copied.Get()
		btnIcon := lucide.Copy()
		btnLabel := label
		txtColor := tok.TextPlaceholder
		bg := s.Transparent
		if isCopied {
			btnIcon = lucide.Check()
			btnLabel = "已复制"
			txtColor = tok.SuccessText
			bg = tok.SuccessBg
		}
		ui.ButtonBase().
			Label(btnLabel).
			Style(
				s.Direction(s.Horizontal),
				s.Align(s.Center),
				s.Gap(float32(tok.Spacing4)),
				s.Padding(float32(tok.Spacing4)*0.5, float32(tok.Spacing8)),
				s.Radius(float32(tok.ControlRadius)),
				s.Background(bg),
				s.BorderWidth(0),
				s.Hover(s.Background(tok.GhostHover)),
				s.Cursor(s.CursorPointer),
				s.NoShrink(true),
			).
			Children(func() {
				components.IconBoxSized(btnIcon, tok.IconSm, txtColor)
				ui.Text(btnLabel).Style(
					s.FontSize(float32(tok.TextMeta)),
					s.TextColor(txtColor),
					s.SingleLine(true),
				)
			}).
			OnClick(func() {
				txt := ""
				if getText != nil {
					txt = strings.TrimRight(getText(), "\r\n")
				}
				if ctx := tryCurrentUIContext(); ctx != nil {
					ctx.WriteClipboard(txt)
				} else if c != nil {
					c.WriteClipboard(txt)
				}
				copied.Set(true)
				if cancelReset != nil {
					cancelReset()
					cancelReset = nil
				}
				if c != nil {
					cancelReset = c.After(2*time.Second, func() {
						copied.Set(false)
					})
				}
			})
	})
}

func formatTurnTelemetrySummaryZH(tel TurnTelemetry) string {
	var parts []string
	if strings.TrimSpace(tel.ModelID) != "" {
		parts = append(parts, "模型 "+tel.ModelID)
	}
	if tel.FirstTokenMs > 0 {
		if tel.FirstTokenMs >= 1000 {
			parts = append(parts, fmt.Sprintf("首字延迟 %.1fs", float64(tel.FirstTokenMs)/1000.0))
		} else {
			parts = append(parts, fmt.Sprintf("首字延迟 %dms", tel.FirstTokenMs))
		}
	}
	if tel.TPS > 0 {
		parts = append(parts, fmt.Sprintf("生成速度 %.1f token/s", tel.TPS))
	}
	if tel.InputTokens > 0 && tel.CacheReadTokens > 0 {
		pct := float64(tel.CacheReadTokens) / float64(tel.InputTokens) * 100
		if pct > 100 {
			pct = 100
		}
		parts = append(parts, fmt.Sprintf("缓存命中 %.0f%%", pct))
	}
	if tel.CostUSD > 0 {
		parts = append(parts, fmt.Sprintf("估算费用 ~$%.4f", tel.CostUSD))
	}
	return strings.Join(parts, " · ")
}

func renderQuietTurnActions(tok tokens.Tokens, turn *agent.TurnModel, ext *TurnExt, store *ChatStore, isUser bool) {
	if ext == nil || turn == nil {
		return
	}
	telemetryOpen := ui.NewSignal(false)
	align := s.Start
	if isUser {
		align = s.End
	}
	ui.Column().Style(
		s.Width(s.Fill),
		s.Gap(float32(tok.Spacing4)),
	).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill),
			s.Justify(align),
			s.Align(s.Center),
			s.Wrap(true),
			s.Gap(float32(tok.Spacing4)),
		).Children(func() {
			renderInlineCopyBtn(tok, "复制", func() string {
				return turn.Text.Peek()
			})

			ui.Dynamic(func() {
				eid := ext.EntryID
				if ext.EntryIDSig != nil {
					if sigID := ext.EntryIDSig.Get(); sigID != "" {
						eid = sigID
					}
				}
				if eid == "" {
					return
				}
				entryID := eid
				quietActionBtn(tok, lucide.GitBranch(), "从此分叉", func() {
					if store.Hooks.OnBranch != nil {
						_, _ = store.Hooks.OnBranch(entryID, "分叉试验")
					}
				})
				quietActionBtn(tok, lucide.RotateCcw(), "回退到此", func() {
					if store.Hooks.OnRewind != nil {
						_ = store.Hooks.OnRewind(entryID)
					}
				})
			})

			// Subtle muted duration pill expandable to plain Chinese telemetry breakdown.
			if !isUser && ext.Telemetry != nil {
				ui.Dynamic(func() {
					tel := ext.Telemetry.Get()
					durMs := tel.DurationMs
					if durMs <= 0 && !ext.FinishedAt.IsZero() && !ext.StartedAt.IsZero() {
						durMs = ext.FinishedAt.Sub(ext.StartedAt).Milliseconds()
					}
					durLabel := formatElapsedZH(durMs)
					detail := formatTurnTelemetrySummaryZH(tel)
					if durLabel == "" && detail == "" {
						return
					}
					if durLabel == "" {
						durLabel = "耗时详情"
					}
					ui.ButtonBase().
						Label("查看模型耗时与用量").
						Style(
							s.Direction(s.Horizontal),
							s.Align(s.Center),
							s.Gap(float32(tok.Spacing4)),
							s.Padding(float32(tok.Spacing4)*0.5, float32(tok.Spacing8)),
							s.Radius(float32(tok.ControlRadius)),
							s.Background(s.Transparent),
							s.BorderWidth(0),
							s.Hover(s.Background(tok.GhostHover)),
							s.Cursor(s.CursorPointer),
						).
						Children(func() {
							ui.Text(durLabel).Style(
								s.FontSize(float32(tok.TextMeta)),
								s.FontFeatures("tnum"),
								s.TextColor(tok.TextPlaceholder),
								s.SingleLine(true),
							)
						}).
						OnClick(func() {
							if detail != "" {
								telemetryOpen.Set(!telemetryOpen.Peek())
							}
						})
				})
			}
		})

		if !isUser && ext.Telemetry != nil {
			ui.Show(telemetryOpen, func() {
				ui.Dynamic(func() {
					summary := formatTurnTelemetrySummaryZH(ext.Telemetry.Get())
					if summary == "" {
						return
					}
					ui.Text(summary).Style(
						s.FontSize(float32(tok.TextMeta)),
						s.FontFeatures("tnum"),
						s.TextColor(tok.TextPlaceholder),
						s.Padding(0, float32(tok.Spacing8)),
					)
				})
			})
		}
	})
}

func quietActionBtn(tok tokens.Tokens, icon *ui.SVG, label string, onClick func()) {
	ui.ButtonBase().
		Label(label).
		Style(
			s.Direction(s.Horizontal),
			s.Align(s.Center),
			s.Gap(float32(tok.Spacing4)),
			s.Padding(float32(tok.Spacing4)*0.5, float32(tok.Spacing8)),
			s.Radius(float32(tok.ControlRadius)),
			s.Background(s.Transparent),
			s.BorderWidth(0),
			s.Hover(s.Background(tok.GhostHover)),
			s.Cursor(s.CursorPointer),
		).
		Children(func() {
			components.IconBoxSized(icon, tok.IconSm, tok.TextPlaceholder)
			ui.Text(label).Style(
				s.FontSize(float32(tok.TextMeta)),
				s.TextColor(tok.TextPlaceholder),
				s.SingleLine(true),
			)
		}).
		OnClick(onClick)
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

func isReadToolName(name string) bool {
	switch strings.TrimSpace(strings.ToLower(name)) {
	case "read", "observe_workspace", "discover_capabilities", "inspect_object":
		return true
	default:
		return false
	}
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
	case "act":
		zh = "工作区操作"
	case "eval":
		zh = "科学计算与绘图"
	case "ask_user":
		zh = "向研究者确认"
	case "compute":
		zh = "科学计算"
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

func renderWorkFoldZH(
	tok tokens.Tokens,
	activities *ui.Signal[[]agent.ActivityItem],
	expanded *ui.Signal[bool],
	turnDone *ui.Signal[bool],
	ext *TurnExt,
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
			stepCount := 0
			var lastTool *agent.ActivityItem
			for i := range acts {
				a := acts[i]
				if a.ToolName == "narration" {
					continue
				}
				stepCount++
				lastTool = &acts[i]
				totalMs += a.DurationMs
				if a.Status == agent.StatusRunning {
					running++
				} else if a.Status == agent.StatusFailed {
					failed++
				}
			}
			if stepCount == 0 {
				return "已执行"
			}
			lastLabel := ""
			if lastTool != nil {
				lastLabel = strings.TrimSpace(lastTool.Action)
				if lastLabel == "" {
					lastLabel = humanToolLabelZH(lastTool.ToolName, false)
				}
			}
			switch {
			case running > 0:
				return fmt.Sprintf("执行中 · %s（%d 步）", lastLabel, stepCount)
			case failed > 0:
				return fmt.Sprintf("已完成 · %d 项异常 · %d 步", failed, stepCount)
			case totalMs >= 1000:
				return fmt.Sprintf("已完成 · %.1fs ›", float64(totalMs)/1000.0)
			case totalMs > 0:
				return fmt.Sprintf("已完成 · %d ms", totalMs)
			default:
				return fmt.Sprintf("已完成 · %d 步", stepCount)
			}
		}

		headerIconKind := func() int {
			acts := activities.Get()
			for _, a := range acts {
				if a.ToolName == "narration" {
					continue
				}
				if a.Status == agent.StatusRunning {
					return 1
				}
			}
			for _, a := range acts {
				if a.ToolName == "narration" {
					continue
				}
				if a.Status == agent.StatusFailed {
					return 2
				}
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
							geo.WithProgressColor(tok.TextMuted),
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
						s.Width(1),
						s.Background(tok.Line2),
					)
					ui.Column().Style(
						s.Grow(1),
						s.Gap(float32(tok.Spacing4)),
					).Children(func() {
						ui.Dynamic(func() {
							verbose := transcriptMode() == agent.TranscriptVerbose
							dbg := store.DebugMode != nil && store.DebugMode.Get()
							acts := activities.Get()
							isLive := turnDone != nil && !turnDone.Get()
							startIdx := 0
							// Alma live sliding tail: while streaming, show the most recent 4 items
							// to keep vertical rhythm calm; full trace is shown once expanded after completion.
							if isLive && len(acts) > 4 {
								startIdx = len(acts) - 4
								ui.Text(fmt.Sprintf("已折叠较早 %d 项过程记录", startIdx)).Style(
									s.FontSize(float32(tok.TextMeta)),
									s.TextColor(tok.TextPlaceholder),
								)
							}
							// Group consecutive read calls into calm GroupedReadRow ("已查阅 N 项").
							for i := startIdx; i < len(acts); {
								if acts[i].ToolName == "narration" {
									renderNarrationRowZH(tok, acts[i])
									i++
									continue
								}
								if isReadToolName(acts[i].ToolName) {
									j := i
									var reads []agent.ActivityItem
									for j < len(acts) && isReadToolName(acts[j].ToolName) {
										reads = append(reads, acts[j])
										j++
									}
									if len(reads) > 1 {
										renderGroupedReadRowZH(tok, reads, dbg)
										i = j
										continue
									}
								}
								var meta ToolCallMeta
								if ext != nil {
									meta = ext.ToolMeta[acts[i].ID]
								}
								renderTimelineRowZH(tok, acts[i], meta, verbose, dbg)
								i++
							}
						})
					})
				})
			})
		})
	})
}

func renderNarrationRowZH(tok tokens.Tokens, act agent.ActivityItem) {
	body := strings.TrimSpace(act.Output)
	if body == "" {
		body = strings.TrimSpace(act.Detail)
	}
	if body == "" {
		return
	}
	ui.Row().Style(
		s.Width(s.Fill),
		s.Padding(float32(tok.Spacing4)*0.5, 0),
		s.Gap(float32(tok.Spacing8)),
	).Children(func() {
		ui.Box().Style(
			s.Width(2),
			s.Background(tok.Line2),
			s.NoShrink(true),
		)
		ui.Text(body).Style(
			s.FontSize(float32(tok.TextMeta)),
			s.TextColor(tok.TextMuted),
			s.Grow(1),
			s.MinWidth(0),
		)
	})
}

// renderCalmMarkdownTable renders a GFM Markdown table inside a calm,
// horizontally scrollable viewport with wrap-first, scroll-second column
// sizing and edge-fade cues so wide scientific tables (5–6+ columns) never
// clip on 402px mobile viewports and stay 1-click TSV copyable for Excel/Prism.
func renderCalmMarkdownTable(tok tokens.Tokens, d *parser.Document, idx int) bool {
	b := d.Block(idx)
	cols := len(b.Align)
	if cols <= 0 {
		return false
	}
	type tableRowData struct {
		header bool
		cells  []string
	}
	var rows []tableRowData
	for k := idx + 1; k < b.Next; k = d.Block(k).Next {
		rb := d.Block(k)
		if rb.Kind != parser.TableRow {
			continue
		}
		cells := make([]string, 0, cols)
		for cell := k + 1; cell < rb.Next && len(cells) < cols; cell = d.Block(cell).Next {
			cells = append(cells, strings.TrimSpace(parser.PlainText(d.Inlines(cell))))
		}
		for len(cells) < cols {
			cells = append(cells, "")
		}
		rows = append(rows, tableRowData{header: rb.Header, cells: cells})
	}
	if len(rows) == 0 {
		return false
	}

	// Compute calm wrap-first, scroll-second column widths on the 4px grid.
	colWidths := make([]float32, cols)
	colMinWidths := make([]float32, cols)
	for c := 0; c < cols; c++ {
		maxUnits := 0
		for _, r := range rows {
			units := 0
			for _, ch := range r.cells[c] {
				if ch > 127 {
					units += 2
				} else {
					units++
				}
			}
			if units > maxUnits {
				maxUnits = units
			}
		}
		// Natural width: ~7px per ASCII unit + 20px cell padding, clamped to [64, 176]px on 4px grid.
		w := float32(maxUnits*7 + 20)
		if w < 64 {
			w = 64
		}
		if w > 176 {
			w = 176
		}
		w = float32(int((w+3)/4) * 4)
		colWidths[c] = w

		// Wrap-first minimum width before activating horizontal scroll, clamped to [56, 108]px.
		mw := w
		if mw > 108 {
			mw = 108
		}
		if mw < 56 {
			mw = 56
		}
		if mw > w {
			mw = w
		}
		colMinWidths[c] = mw
	}

	var tsvLines []string
	for _, r := range rows {
		tsvLines = append(tsvLines, strings.Join(r.cells, "\t"))
	}
	tsvPayload := strings.Join(tsvLines, "\n")

	ui.Column().Style(
		s.Width(s.Fill),
		s.MinWidth(0),
		s.Gap(float32(tok.Spacing4)),
		s.Padding(float32(tok.Spacing4), 0),
	).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill),
			s.MinWidth(0),
			s.Align(s.Center),
			s.Justify(s.End),
		).Children(func() {
			renderInlineCopyBtn(tok, "复制表格", func() string { return tsvPayload })
		})

		scrollState := ui.NewScrollState()
		outer := ui.Box().Style(
			s.Position(s.Relative),
			s.Width(s.Fill),
			s.MinWidth(0),
			s.Radius(float32(tok.ControlRadius)),
			s.BorderWidth(1),
			s.BorderColor(tok.Line1),
			s.Background(tok.Surface),
			s.Overflow(s.Clip),
		)
		outerSize := outer.Size()

		type resolvedChatTable struct {
			cols      []float32
			totalW    float32
			overflows bool
		}
		resolved := ui.NewMemoFunc(func() resolvedChatTable {
			availW := outerSize.Get().Width - 2
			cw, tw, over := resolveChatTableColWidths(colWidths, colMinWidths, availW)
			return resolvedChatTable{cols: cw, totalW: tw, overflows: over}
		}, func(a, b resolvedChatTable) bool {
			return a.totalW == b.totalW && a.overflows == b.overflows && slices.Equal(a.cols, b.cols)
		})

		outer.Children(func() {
			scrollEl := ui.ScrollView().
				TrackScroll(scrollState).
				ScrollbarAxes(true, false).
				KeepScrollbars(true).
				ScrollbarStyle(ui.ScrollbarStyle{
					TrackWidth: 8,
					ThumbWidth: 4,
					MinLength:  24,
					Thumb:      tok.Text.Alpha(0.30),
					Hover:      tok.Text.Alpha(0.50),
					Active:     tok.Text.Alpha(0.70),
				}).
				Style(
					s.Direction(s.Horizontal),
					s.Overflow(s.ScrollX),
					s.Width(s.Fill),
					s.MinWidth(0),
					s.AlignSelf(s.Stretch),
					s.Align(s.Start),
				)
			scrollEl.Children(func() {
				ui.Column().Role(ui.RoleTable).Style(s.Dynamic(func() s.Attr {
					st := resolved.Get()
					attrs := s.Of(s.Width(st.totalW), s.NoShrink(true))
					if st.overflows || scrollState.MaxX() > 1 {
						attrs = s.Of(attrs, s.Padding(0, 0, float32(tok.Spacing8), 0))
					}
					return attrs
				})).Children(func() {
					for rIdx, r := range rows {
						if rIdx > 0 {
							ruleCol := tok.Line1
							if rows[rIdx-1].header {
								ruleCol = tok.Line2
							}
							ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(ruleCol))
						}
						rowBg := s.Transparent
						if r.header {
							rowBg = tok.Fill2
						} else if rIdx%2 == 0 {
							rowBg = tok.Fill1.Alpha(0.45)
						}
						ui.Row().Role(ui.RoleRow).Style(
							s.Width(s.Fill),
							s.Align(s.Stretch),
							s.Background(rowBg),
						).Children(func() {
							for cIdx, cellText := range r.cells {
								cIdx := cIdx
								if cIdx > 0 {
									ui.Box().Style(s.Width(1), s.NoShrink(true), s.Background(tok.Line1))
								}
								role := ui.RoleCell
								if r.header {
									role = ui.RoleColumnHeader
								}
								align := s.Start
								if cIdx < len(b.Align) {
									switch b.Align[cIdx] {
									case parser.AlignCenter:
										align = s.Center
									case parser.AlignRight:
										align = s.End
									}
								}
								ui.Box().Role(role).Style(s.Dynamic(func() s.Attr {
									st := resolved.Get()
									cw := colWidths[cIdx]
									if cIdx < len(st.cols) {
										cw = st.cols[cIdx]
									}
									return s.Of(
										s.Width(cw),
										s.NoShrink(true),
										s.Padding(float32(tok.Spacing8), float32(tok.Spacing8)),
									)
								})).Children(func() {
									txtCol := tok.Text
									weight := s.Regular
									fontSz := float32(tok.TextData)
									if r.header {
										txtCol = tok.TextMuted
										weight = s.Semibold
										fontSz = float32(tok.TextMeta)
									}
									ui.Text(cellText).Style(
										s.FontSize(fontSz),
										s.FontWeight(weight),
										s.FontFeatures("tnum"),
										s.TextColor(txtCol),
										s.TextAlign(align),
									)
								})
							}
						})
					}
				})
			})

			// Subtle left-edge fade cue ONLY when scrolled right (MaxX > 1 && X > 1)
			// so Column 1 at scrollX == 0 is never washed out.
			ui.Show(func() bool {
				showLeft, _ := markdownTableFadeVisibility(scrollState.X(), scrollState.MaxX())
				return showLeft
			}, func() {
				ui.Box().
					IgnoreInput(true).
					AccessHidden(true).
					Style(
						s.Position(s.Absolute),
						s.Top(0),
						s.Bottom(0),
						s.Left(0),
						s.Width(markdownTableFadeScrimWidth),
					).
					Draw(func(p *ui.Painter, b ui.Rect) {
						showLeft, _ := markdownTableFadeVisibility(scrollState.X(), scrollState.MaxX())
						if !showLeft {
							return
						}
						paintMarkdownTableEdgeFade(p, b, tok.Surface, true)
					})
			})

			// Subtle right-edge fade cue ONLY when content overflows horizontally and
			// has remaining off-screen columns (MaxX > 1 && X < MaxX - 1).
			ui.Show(func() bool {
				_, showRight := markdownTableFadeVisibility(scrollState.X(), scrollState.MaxX())
				return showRight
			}, func() {
				ui.Box().
					IgnoreInput(true).
					AccessHidden(true).
					Style(
						s.Position(s.Absolute),
						s.Top(0),
						s.Bottom(0),
						s.Right(0),
						s.Width(markdownTableFadeScrimWidth),
					).
					Draw(func(p *ui.Painter, b ui.Rect) {
						_, showRight := markdownTableFadeVisibility(scrollState.X(), scrollState.MaxX())
						if !showRight {
							return
						}
						paintMarkdownTableEdgeFade(p, b, tok.Surface, false)
					})
			})
		})
	})
	return true
}

const markdownTableFadeScrimWidth float32 = 20

// resolveChatTableColWidths computes wrap-first, scroll-second column widths
// accounting for 1px vertical rules between columns so narrow chat drawers
// (330px–380px) wrap fitting tables cleanly and scroll overflowing tables
// without overflowing drawer bounds.
func resolveChatTableColWidths(widths, mins []float32, availW float32) (resolved []float32, totalW float32, overflows bool) {
	cols := len(widths)
	if cols == 0 {
		return nil, 0, false
	}
	rules := float32(0)
	if cols > 1 {
		rules = float32(cols - 1)
	}
	var sumW, sumMin float32
	for i := 0; i < cols; i++ {
		sumW += widths[i]
		sumMin += mins[i]
	}
	out := make([]float32, cols)
	if availW <= 0 {
		copy(out, widths)
		return out, sumW + rules, false
	}
	contentAvail := availW - rules
	if contentAvail <= 0 {
		copy(out, mins)
		return out, sumMin + rules, true
	}
	if sumW <= contentAvail {
		if sumW <= 0 {
			each := contentAvail / float32(cols)
			for i := range out {
				out[i] = each
			}
			return out, availW, false
		}
		scale := contentAvail / sumW
		var acc float32
		for i := range out {
			if i == cols-1 {
				out[i] = contentAvail - acc
			} else {
				w := float32(int(widths[i] * scale))
				out[i] = w
				acc += w
			}
		}
		return out, availW, false
	}
	if sumMin <= contentAvail {
		denom := sumW - sumMin
		ratio := float32(0)
		if denom > 0 {
			ratio = (contentAvail - sumMin) / denom
		}
		var acc float32
		for i := range out {
			if i == cols-1 {
				out[i] = contentAvail - acc
			} else {
				w := float32(int(mins[i] + ratio*(widths[i]-mins[i])))
				out[i] = w
				acc += w
			}
		}
		return out, availW, false
	}
	copy(out, mins)
	return out, sumMin + rules, true
}

// markdownTableFadeVisibility gates horizontal table edge scrims strictly on
// real scroll state (matching AsterCore/vizui/chatfence/table_scroll.go):
// left fade ONLY when scrolled right (X > 1), right fade ONLY when overflowing
// with remaining columns to the right (MaxX > 1 && X < MaxX - 1).
func markdownTableFadeVisibility(scrollX, maxX float32) (showLeft, showRight bool) {
	showLeft = maxX > 1 && scrollX > 1
	showRight = maxX > 1 && scrollX < maxX-1
	return showLeft, showRight
}

func paintMarkdownTableEdgeFade(p *ui.Painter, b ui.Rect, base s.Color, fromLeft bool) {
	if b.W <= 0 || b.H <= 0 {
		return
	}
	const steps = 10
	stepW := b.W / float32(steps)
	for i := 0; i < steps; i++ {
		t := float32(i+1) / float32(steps)
		if fromLeft {
			t = float32(steps-i) / float32(steps)
		}
		alpha := t * t * 0.90
		x := b.X + float32(i)*stepW
		w := stepW + 0.5
		if i == steps-1 {
			w = b.X + b.W - x
		}
		p.Fill(ui.Rect{X: x, Y: b.Y, W: w, H: b.H}, base.Alpha(alpha), 0)
	}
}

func renderGroupedReadRowZH(tok tokens.Tokens, reads []agent.ActivityItem, debugOn bool) {
	open := ui.NewSignal(false)
	worst := agent.StatusCompleted
	var totalMs int64
	for _, r := range reads {
		totalMs += r.DurationMs
		if r.Status == agent.StatusFailed {
			worst = agent.StatusFailed
		} else if r.Status == agent.StatusRunning && worst != agent.StatusFailed {
			worst = agent.StatusRunning
		}
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
		ui.ButtonBase().
			Label(fmt.Sprintf("已查阅 %d 项", len(reads))).
			Style(
				s.Width(s.Fill),
				s.Direction(s.Horizontal),
				s.Align(s.Center),
				s.Justify(s.SpaceBetween),
				s.Gap(float32(tok.Spacing8)),
				s.Padding(float32(tok.Spacing4)*0.5, 0),
				s.Background(s.Transparent),
				s.BorderWidth(0),
				s.Cursor(s.CursorPointer),
			).
			Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(float32(tok.Spacing8))).Children(func() {
					renderActivityGlyphZH(tok, worst)
					ui.Text(fmt.Sprintf("已查阅 %d 项", len(reads))).Style(
						s.FontSize(float32(tok.TextMeta)),
						s.FontWeight(s.Medium),
						s.TextColor(tok.Text),
						s.SingleLine(true),
					)
				})
				if totalMs > 0 {
					ui.Text(fmt.Sprintf("%d ms", totalMs)).Style(
						s.FontSize(float32(tok.TextMeta)),
						s.FontFeatures("tnum"),
						s.TextColor(tok.TextPlaceholder),
					)
				}
			}).
			OnClick(func() { open.Set(!open.Peek()) })

		ui.Show(open, func() {
			ui.Column().Style(
				s.Width(s.Fill),
				s.Padding(0, 0, 0, float32(tok.Spacing16)),
				s.Gap(2),
			).Children(func() {
				for _, r := range reads {
					renderTimelineRowZH(tok, r, ToolCallMeta{}, false, debugOn)
				}
			})
		})
	})
}

func renderTimelineRowZH(tok tokens.Tokens, act agent.ActivityItem, meta ToolCallMeta, showOutput, debugOn bool) {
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
				if meta.Spilled {
					renderRinglessBadge(tok, "已截断输出", "muted")
				}
				if meta.TxCommitted {
					renderRinglessBadge(tok, "已写入", "success")
				}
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
			errTxt := humanizeToolErrorZH(act.Error)
			ui.Text(errTxt).Style(
				s.FontSize(float32(tok.TextMeta)),
				s.TextColor(tok.DangerText),
			)
		} else if showOutput && strings.TrimSpace(act.Output) != "" {
			ui.Row().Style(
				s.Width(s.Fill),
				s.Padding(float32(tok.Spacing4), 0, float32(tok.Spacing4), float32(tok.Spacing8)),
				s.Gap(float32(tok.Spacing8)),
			).Children(func() {
				ui.Box().Style(s.Width(1), s.Background(tok.Line2))
				ui.Text(act.Output).Style(
					s.FontSize(float32(tok.TextMeta)),
					s.TextColor(tok.TextMuted),
					s.Grow(1),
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
				geo.WithProgressColor(tok.TextMuted),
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

const askUserPromptURI = "ask_user://prompt"

func renderPendingDiffPreviewZH(tok tokens.Tokens, spec agent.ApprovalSpec) {
	if spec.URI == askUserPromptURI || strings.TrimSpace(spec.DiffPreview) == "" {
		return
	}
	ui.Column().Style(
		s.Width(s.Fill),
		s.NoShrink(true),
		s.Gap(float32(tok.Spacing4)),
	).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(float32(tok.Spacing8)),
			s.Padding(0, float32(tok.Spacing4)),
		).Children(func() {
			ui.Row().Style(
				s.Align(s.Center),
				s.Gap(float32(tok.Spacing8)),
				s.Grow(1),
				s.MinWidth(0),
			).Children(func() {
				components.IconBoxSized(lucide.FileDiff(), tok.IconSm, tok.TextMuted)
				ui.Text("变更预览").Style(
					s.FontSize(float32(tok.TextMeta)),
					s.FontWeight(s.Medium),
					s.TextColor(tok.TextMuted),
					s.SingleLine(true),
					s.NoShrink(true),
				)
				if targetLabel := humanApprovalTargetZH(spec.URI); targetLabel != "" {
					ui.Text(targetLabel).Style(
						s.FontSize(float32(tok.TextMeta)),
						s.TextColor(tok.TextPlaceholder),
						s.SingleLine(true),
						s.Ellipsis("…"),
						s.MinWidth(0),
					)
				}
			})
			renderInlineCopyBtn(tok, "复制变更", func() string { return spec.DiffPreview })
		})
		chatfence.RenderDiffBlock(tok, spec.DiffPreview)
	})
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
