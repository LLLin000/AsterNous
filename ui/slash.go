package ui

import (
	"fmt"
	"strings"

	"github.com/LLLin000/AsterUI/agent"
	"github.com/LLLin000/AsterUI/craft"
	"github.com/LLLin000/AsterUI/icons/lucide"
	"github.com/LLLin000/AsterUI/motion"
	"github.com/LLLin000/AsterUI/tokens"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/LLLin000/AsterNous/pkg/model"
)

// SlashCommandSpec defines one curated AsterNous slash command.
type SlashCommandSpec struct {
	Name        string
	Description string
	Hint        string
	Icon        func() *ui.SVG
}

// CuratedSlashCommands returns the exact 12 researcher-facing slash commands.
func CuratedSlashCommands() []SlashCommandSpec {
	return []SlashCommandSpec{
		{Name: "/login", Description: "登录或配置模型服务商", Hint: "账号", Icon: lucide.LogIn},
		{Name: "/logout", Description: "断开已保存的模型服务", Hint: "退出", Icon: lucide.LogOut},
		{Name: "/model", Description: "切换模型、用途与推理深度", Hint: "模型", Icon: lucide.Cpu},
		{Name: "/effort", Description: "切换推理深度（standard / high）", Hint: "深度", Icon: lucide.Sparkles},
		{Name: "/handoff", Description: "交接关键约束并开启新会话", Hint: "--local", Icon: lucide.CornerDownLeft},
		{Name: "/compact", Description: "立即精简并锚定上下文约束", Hint: "压缩", Icon: lucide.RotateCcw},
		{Name: "/new", Description: "新建空白实验对话", Hint: "会话", Icon: lucide.Plus},
		{Name: "/clear", Description: "清空当前会话消息", Hint: "清空", Icon: lucide.X},
		{Name: "/usage", Description: "查看上下文窗口与缓存用量", Hint: "统计", Icon: lucide.Activity},
		{Name: "/mcp", Description: "查看或添加远程 MCP 工具服务", Hint: "扩展", Icon: lucide.Server},
		{Name: "/skills", Description: "浏览内置与工作区实验 SOP", Hint: "SOP", Icon: lucide.BookOpen},
		{Name: "/settings", Description: "打开安全与偏好设置", Hint: "设置", Icon: lucide.Settings},
	}
}

// FilterSlashCommands filters the 12 curated slash commands by prefix or fuzzy match.
func FilterSlashCommands(query string) []SlashCommandSpec {
	q := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(query, "/")))
	all := CuratedSlashCommands()
	if q == "" {
		return all
	}
	var out []SlashCommandSpec
	for _, cmd := range all {
		name := strings.TrimPrefix(cmd.Name, "/")
		if fuzzyMatch(name+" "+cmd.Description+" "+cmd.Hint, q) {
			out = append(out, cmd)
		}
	}
	return out
}

// RoleMentionItem represents an @ scientific role or context mention suggestion.
type RoleMentionItem struct {
	Token       string
	Label       string
	Description string
	Role        model.ModelRole
}

// ScientificRoleMentions returns the 4 canonical @ role mentions.
func ScientificRoleMentions() []RoleMentionItem {
	return []RoleMentionItem{
		{Token: "@default", Label: "默认", Description: "日常实验设计与问答", Role: model.RoleDefault},
		{Token: "@fast", Label: "快速", Description: "配液速算、格式化、润色", Role: model.RoleFast},
		{Token: "@deep", Label: "深度", Description: "复杂方案审查、统计推导", Role: model.RoleDeep},
		{Token: "@research", Label: "文献", Description: "长文档阅读与多源综合", Role: model.RoleResearch},
	}
}

// FilterAtMentions filters @ scientific role hints and active ledger items.
func FilterAtMentions(store *ChatStore, query string) []RoleMentionItem {
	q := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(query, "@")))
	var out []RoleMentionItem
	for _, r := range ScientificRoleMentions() {
		if q == "" || fuzzyMatch(r.Token+" "+r.Label+" "+r.Description, q) {
			out = append(out, r)
		}
	}
	if store != nil && store.Ledger != nil {
		for _, e := range store.Ledger.Peek() {
			if len(out) >= 8 {
				break
			}
			tok := "@" + e.ID
			if q == "" || fuzzyMatch(tok+" "+e.Summary, q) {
				out = append(out, RoleMentionItem{
					Token:       tok,
					Label:       string(e.Kind),
					Description: e.Summary,
				})
			}
		}
	}
	return out
}

// syncSlashAutocomplete updates SlashOpen/SlashMode/SlashQuery reactively when
// composer text changes. Safe to call from event handlers (never inside render).
func syncSlashAutocomplete(store *ChatStore, input string) {
	if store == nil || store.SlashOpen == nil {
		return
	}
	trimmed := strings.TrimLeft(input, " \t")
	if strings.HasPrefix(trimmed, "/") && !strings.Contains(trimmed, "\n") {
		parts := strings.Fields(trimmed)
		if len(parts) <= 1 && !strings.HasSuffix(trimmed, " ") {
			store.SlashMode.Set("/")
			store.SlashQuery.Set(trimmed)
			store.SlashOpen.Set(true)
			return
		}
	}
	// Check trailing @token for quick role/object reference.
	if idx := strings.LastIndex(input, "@"); idx >= 0 {
		tail := input[idx:]
		if !strings.ContainsAny(tail, " \t\n") && (idx == 0 || input[idx-1] == ' ' || input[idx-1] == '\n') {
			store.SlashMode.Set("@")
			store.SlashQuery.Set(tail)
			store.SlashOpen.Set(true)
			return
		}
	}
	store.SlashOpen.Set(false)
}

// ExecuteSlashCommand parses and runs any of the 12 curated slash commands.
// Returns true if raw was handled as a slash command (so caller must not send to LLM).
func ExecuteSlashCommand(store *ChatStore, cb ChatCallbacks, raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "/") {
		return false
	}
	fields := strings.Fields(trimmed)
	if len(fields) == 0 {
		return false
	}
	cmd := strings.ToLower(fields[0])
	arg := strings.TrimSpace(strings.TrimPrefix(trimmed, fields[0]))

	if store.SlashOpen != nil {
		store.SlashOpen.Set(false)
	}

	switch cmd {
	case "/login":
		store.RecordLearnedHint("slash")
		if arg != "" {
			store.OpenOverlay(OverlayLogin, arg)
		} else {
			store.OpenOverlay(OverlayLogin)
		}
		return true

	case "/logout":
		store.RecordLearnedHint("slash")
		store.OpenOverlay(OverlayLogout)
		return true

	case "/model":
		store.RecordLearnedHint("slash")
		if strings.HasPrefix(arg, "@") {
			role := model.ModelRole(strings.TrimPrefix(strings.ToLower(arg), "@"))
			if entry := model.NewDefaultRegistry().ResolveRole(role, store.SelectedModel.Peek()); entry.ID != "" {
				store.SelectModel(entry.ID)
				if cb.OnSelectModel != nil {
					cb.OnSelectModel(entry.ID)
				}
				store.GlobalStatus.Set(fmt.Sprintf("已切换至 %s（%s）", entry.Label, arg))
				return true
			}
		}
		store.OpenOverlay(OverlayModel)
		return true

	case "/effort":
		store.RecordLearnedHint("slash")
		switch strings.ToLower(arg) {
		case "high", "deep", "深度":
			store.Effort.Set(agent.EffortHigh)
		case "low", "off", "medium", "standard", "标准":
			store.Effort.Set(agent.EffortMedium)
		default:
			if store.Effort.Peek() == agent.EffortHigh {
				store.Effort.Set(agent.EffortMedium)
			} else {
				store.Effort.Set(agent.EffortHigh)
			}
		}
		store.GlobalStatus.Set("推理深度已切换：" + effortLabelZH(store.Effort.Peek()))
		return true

	case "/handoff":
		store.RecordLearnedHint("slash")
		localOnly := strings.Contains(strings.ToLower(arg), "--local")
		if store.Hooks.OnHandoff != nil {
			go func() {
				newID, _, err := store.Hooks.OnHandoff(localOnly)
				if err != nil {
					store.SetLastError("HANDOFF", err.Error())
					return
				}
				mode := "智能交接"
				if localOnly {
					mode = "离线交接"
				}
				store.GlobalStatus.Set(fmt.Sprintf("已完成%s → %s", mode, newID))
			}()
		} else {
			store.GlobalStatus.Set("当前未连接活跃会话，已创建新会话草稿")
			store.NewSession("交接会话", "")
		}
		return true

	case "/compact":
		store.RecordLearnedHint("slash")
		if store.Hooks.OnCompact != nil {
			go func() {
				if err := store.Hooks.OnCompact(); err != nil {
					store.SetLastError("COMPACT", err.Error())
					return
				}
				store.GlobalStatus.Set("上下文已精简")
			}()
		} else {
			store.SetLastError("COMPACT", "当前无活跃会话，无法压缩上下文")
		}
		return true

	case "/new":
		store.RecordLearnedHint("slash")
		if store.Hooks.OnNewSession != nil {
			store.Hooks.OnNewSession()
		} else if cb.OnNewSession != nil {
			cb.OnNewSession()
		} else {
			store.NewSession("", "")
		}
		return true

	case "/clear":
		store.RecordLearnedHint("slash")
		store.ClearTurns()
		store.GlobalStatus.Set("已清空当前会话显示")
		return true

	case "/usage":
		store.RecordLearnedHint("slash")
		store.OpenOverlay(OverlayUsage)
		return true

	case "/mcp":
		store.RecordLearnedHint("slash")
		store.OpenOverlay(OverlayMCP)
		return true

	case "/skills":
		store.RecordLearnedHint("slash")
		store.OpenOverlay(OverlaySkills)
		return true

	case "/settings":
		store.RecordLearnedHint("slash")
		store.ActiveTab.Set(1)
		return true
	}

	return false
}

// renderSlashPopover renders the drop-up `/` command or `@` role popover
// directly above the floating composer card.
func renderSlashPopover(tok tokens.Tokens, store *ChatStore, cb ChatCallbacks, isMobile func() bool) {
	if store == nil || store.SlashOpen == nil {
		return
	}
	ui.Show(store.SlashOpen, func() {
		ui.Dynamic(func() {
			mode := store.SlashMode.Get()
			query := store.SlashQuery.Get()

			ui.Column().Style(
				craft.ElevationStyle(tok, craft.LevelFloating),
				motion.DialogSurfaceTransition(),
				s.Width(s.Fill),
				s.MaxHeight(float32(tok.Spacing48*6)),
				s.Radius(float32(tok.PanelRadius)),
				s.Background(tok.Surface),
				s.BorderWidth(1),
				s.BorderColor(tok.Line2),
				s.Padding(float32(tok.Spacing4)),
				s.Gap(2),
				s.Overflow(s.Clip),
			).Children(func() {
				if mode == "@" {
					items := FilterAtMentions(store, query)
					if len(items) == 0 {
						ui.Text("无匹配用途或文档项").Style(
							s.FontSize(float32(tok.TextMeta)),
							s.TextColor(tok.TextPlaceholder),
							s.Padding(float32(tok.Spacing8), float32(tok.Spacing12)),
						)
						return
					}
					for _, it := range items {
						item := it
						renderSheetRow(tok, SheetRowOptions{
							Key:      "at:" + item.Token,
							Icon:     lucide.Sparkles(),
							Title:    item.Token,
							Subtitle: item.Description,
							Badge:    item.Label,
							Mobile:   isMobile(),
							OnClick: func() {
								store.RecordLearnedHint("at")
								if item.Role != "" {
									if entry := model.NewDefaultRegistry().ResolveRole(item.Role, store.SelectedModel.Peek()); entry.ID != "" {
										store.SelectModel(entry.ID)
										if cb.OnSelectModel != nil {
											cb.OnSelectModel(entry.ID)
										}
									}
								}
								cur := store.Input.Peek()
								if idx := strings.LastIndex(cur, "@"); idx >= 0 {
									store.Input.Set(cur[:idx] + item.Token + " ")
								}
								store.SlashOpen.Set(false)
							},
						})
					}
					return
				}

				cmds := FilterSlashCommands(query)
				if len(cmds) == 0 {
					ui.Text("无匹配命令").Style(
						s.FontSize(float32(tok.TextMeta)),
						s.TextColor(tok.TextPlaceholder),
						s.Padding(float32(tok.Spacing8), float32(tok.Spacing12)),
					)
					return
				}
				limit := len(cmds)
				if limit > 6 {
					limit = 6
				}
				for i := 0; i < limit; i++ {
					cmd := cmds[i]
					renderSheetRow(tok, SheetRowOptions{
						Key:      "slash:" + cmd.Name,
						Icon:     cmd.Icon(),
						Title:    cmd.Name,
						Subtitle: cmd.Description,
						Badge:    cmd.Hint,
						Mobile:   isMobile(),
						OnClick: func() {
							store.Input.Set("")
							ExecuteSlashCommand(store, cb, cmd.Name)
						},
					})
				}
			})
		})
	})
}
