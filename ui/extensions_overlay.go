package ui

import (
	"fmt"
	"strings"

	"github.com/LLLin000/AsterUI/components"
	"github.com/LLLin000/AsterUI/icons/lucide"
	"github.com/LLLin000/AsterUI/tokens"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	asternous "github.com/LLLin000/AsterNous"
)

// renderSkillsOverlay renders the lightweight read-only SOP browser for pkg/skills.
func renderSkillsOverlay(tok tokens.Tokens, store *ChatStore) {
	selectedName := ui.NewSignal("")
	renderOverlaySheet(tok, OverlaySheetOptions{
		Title:             "实验 SOP（/skills）",
		SearchPlaceholder: "搜索内置或工作区 SOP…",
		Query:             store.OverlayQuery,
		Mobile:            store.MobilePreview,
		OnClose:           store.CloseOverlay,
		Body: func(isMobile bool) {
			reg := store.SkillsRegistry()
			if reg == nil {
				ui.Text("当前技能库不可用").Style(
					s.FontSize(float32(tok.TextMeta)),
					s.TextColor(tok.TextPlaceholder),
					s.Padding(float32(tok.Spacing12)),
				)
				return
			}
			ui.Dynamic(func() {
				q := store.OverlayQuery.Get()
				sel := selectedName.Get()
				if sel != "" {
					sk, err := reg.Get(sel)
					if err == nil && sk != nil {
						ui.Column().Style(
							s.Width(s.Fill),
							s.Padding(float32(tok.Spacing8)),
							s.Gap(float32(tok.Spacing8)),
						).Children(func() {
							ui.Row().Style(
								s.Width(s.Fill),
								s.Align(s.Center),
								s.Justify(s.SpaceBetween),
							).Children(func() {
								ui.Text(sk.Name).Style(
									s.FontSize(float32(tok.TextSection)),
									s.FontWeight(s.Semibold),
									s.TextColor(tok.Text),
								)
								components.ButtonWith("返回列表", components.ButtonOptions{
									Variant: components.ButtonGhost,
								}).Style(s.Radius(float32(tok.ControlRadius))).OnClick(func() {
									selectedName.Set("")
								})
							})
							if sk.Description != "" {
								ui.Text(sk.Description).Style(
									s.FontSize(float32(tok.TextData)),
									s.TextColor(tok.TextMuted),
								)
							}
							if len(sk.References) > 0 {
								ui.Text("参考文件：" + strings.Join(sk.References, " · ")).Style(
									s.FontSize(float32(tok.TextMeta)),
									s.TextColor(tok.TextPlaceholder),
								)
							}
							components.HairlineDivider()
							ui.Text(sk.Body).Selectable().Style(
								s.FontSize(float32(tok.TextMeta)),
								s.TextColor(tok.Text),
							)
						})
						return
					}
				}

				list := reg.List()
				var matched int
				for _, m := range list {
					if !fuzzyMatch(m.Name+" "+m.Description+" "+strings.Join(m.Triggers, " "), q) {
						continue
					}
					matched++
					meta := m
					badge := ""
					tone := "neutral"
					if meta.Overridden {
						badge = "覆盖"
						tone = "info"
					} else if len(meta.References) > 0 {
						badge = fmt.Sprintf("%d 参考", len(meta.References))
					}
					renderSheetRow(tok, SheetRowOptions{
						Key:       "skill:" + meta.Name,
						Icon:      lucide.BookOpen(),
						Title:     meta.Name,
						Subtitle:  meta.Description,
						Badge:     badge,
						BadgeTone: tone,
						Mobile:    isMobile,
						OnClick: func() {
							selectedName.Set(meta.Name)
						},
					})
				}
				if matched == 0 {
					ui.Text("无匹配 SOP").Style(
						s.FontSize(float32(tok.TextMeta)),
						s.TextColor(tok.TextPlaceholder),
						s.Padding(float32(tok.Spacing12)),
					)
				}
			})
		},
	})
}

// renderMCPOverlay renders a clean MCP server status list with quick-add registration.
func renderMCPOverlay(tok tokens.Tokens, store *ChatStore) {
	nameDraft := ui.NewSignal("")
	urlDraft := ui.NewSignal("")
	errMsg := ui.NewSignal("")
	adding := ui.NewSignal(false)

	addServer := func() {
		name := strings.TrimSpace(nameDraft.Peek())
		endpoint := strings.TrimSpace(urlDraft.Peek())
		if name == "" || endpoint == "" {
			errMsg.Set("请填写服务名称和 HTTP Endpoint 地址")
			return
		}
		reg := store.MCPRegistry()
		if err := reg.Register(asternous.MCPServerCfg{
			Name:     name,
			Endpoint: endpoint,
		}); err != nil {
			errMsg.Set(err.Error())
			return
		}
		cur := append([]MCPServerEntry(nil), store.MCPConfigs.Peek()...)
		cur = append(cur, MCPServerEntry{
			Name:     name,
			Endpoint: endpoint,
			Enabled:  true,
			Status:   "lazy",
		})
		store.MCPConfigs.Set(cur)
		nameDraft.Set("")
		urlDraft.Set("")
		errMsg.Set("")
		adding.Set(false)
	}

	renderOverlaySheet(tok, OverlaySheetOptions{
		Title:        "MCP 工具服务（/mcp）",
		Mobile:       store.MobilePreview,
		OnClose:      store.CloseOverlay,
		PrimaryLabel: "添加服务",
		OnPrimary: func() {
			if adding.Peek() {
				addServer()
			} else {
				adding.Set(true)
			}
		},
		Body: func(isMobile bool) {
			ui.Show(adding, func() {
				ui.Column().Style(
					s.Width(s.Fill),
					s.Padding(float32(tok.Spacing8)),
					s.Gap(float32(tok.Spacing8)),
					s.Background(tok.Fill1),
					s.Radius(float32(tok.ControlRadius)),
				).Children(func() {
					ui.Text("快速添加远程 MCP（按需延迟加载）").Style(
						s.FontSize(float32(tok.TextMeta)),
						s.FontWeight(s.Medium),
						s.TextColor(tok.TextMuted),
					)
					components.TextBox(nameDraft, components.TextBoxOptions{Placeholder: "服务名称，例如 pubmed-tools"}).Style(s.Width(s.Fill))
					components.TextBox(urlDraft, components.TextBoxOptions{Placeholder: "https://mcp.example.org/mcp"}).Style(s.Width(s.Fill))
					ui.Show(func() bool { return errMsg.Get() != "" }, func() {
						ui.Text(errMsg).Style(s.FontSize(float32(tok.TextMeta)), s.TextColor(tok.DangerText))
					})
					ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(float32(tok.Spacing8))).Children(func() {
						components.ButtonWith("取消", components.ButtonOptions{Variant: components.ButtonGhost}).
							Style(s.Radius(float32(tok.ControlRadius))).
							OnClick(func() { adding.Set(false); errMsg.Set("") })
						components.ButtonWith("确认添加", components.ButtonOptions{Variant: components.ButtonSecondary}).
							Style(s.Radius(float32(tok.ControlRadius))).
							OnClick(addServer)
					})
				})
			})

			ui.Dynamic(func() {
				cfgs := store.MCPConfigs.Get()
				if len(cfgs) == 0 {
					// Also inspect live registry names if registered externally.
					names := store.MCPRegistry().Servers()
					if len(names) == 0 {
						ui.Text("尚未添加远程 MCP 服务（点击右下角添加）").Style(
							s.FontSize(float32(tok.TextMeta)),
							s.TextColor(tok.TextPlaceholder),
							s.Padding(float32(tok.Spacing12)),
						)
						return
					}
					for _, n := range names {
						renderSheetRow(tok, SheetRowOptions{
							Key:       "mcp:" + n,
							Icon:      lucide.Plug(),
							Title:     n,
							Subtitle:  "已注册 · 按需发现",
							Badge:     "lazy",
							BadgeTone: "neutral",
							Mobile:    isMobile,
						})
					}
					return
				}

				renderOverlayGroupHeader(tok, "已配置服务", len(cfgs))
				for _, cfg := range cfgs {
					entry := cfg
					tone := "success"
					badge := "已启用"
					if !entry.Enabled {
						tone = "muted"
						badge = "已暂停"
					}
					meta := ""
					if entry.Tools > 0 {
						meta = fmt.Sprintf("%d 工具", entry.Tools)
					}
					renderSheetRow(tok, SheetRowOptions{
						Key:       "mcp:" + entry.Name,
						Icon:      lucide.Server(),
						Title:     entry.Name,
						Subtitle:  entry.Endpoint,
						Badge:     badge,
						BadgeTone: tone,
						Meta:      meta,
						Mobile:    isMobile,
					})
				}
			})
		},
	})
}
