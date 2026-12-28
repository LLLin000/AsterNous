package ui

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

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

// CuratedSlashCommands returns the exact 12 core researcher-facing slash commands.
func CuratedSlashCommands() []SlashCommandSpec {
	return []SlashCommandSpec{
		{Name: "/login", Description: "登录或配置模型服务商", Hint: "账号", Icon: lucide.LogIn},
		{Name: "/logout", Description: "断开已保存的模型服务", Hint: "退出", Icon: lucide.LogOut},
		{Name: "/model", Description: "切换模型、用途与推理深度", Hint: "模型", Icon: lucide.Cpu},
		{Name: "/effort", Description: "切换推理深度（关闭 / 轻量 / 标准 / 深度）", Hint: "深度", Icon: lucide.Sparkles},
		{Name: "/handoff", Description: "交接关键约束并开启新会话", Hint: "--local", Icon: lucide.CornerDownLeft},
		{Name: "/compact", Description: "立即精简并锚定上下文约束（可附重点）", Hint: "压缩", Icon: lucide.RotateCcw},
		{Name: "/new", Description: "新建空白实验对话", Hint: "会话", Icon: lucide.Plus},
		{Name: "/clear", Description: "清空当前会话与模型历史", Hint: "清空", Icon: lucide.X},
		{Name: "/usage", Description: "查看上下文窗口与缓存用量", Hint: "统计", Icon: lucide.Activity},
		{Name: "/mcp", Description: "查看或添加远程 MCP 工具服务", Hint: "扩展", Icon: lucide.Server},
		{Name: "/skills", Description: "浏览内置与工作区实验 SOP", Hint: "SOP", Icon: lucide.BookOpen},
		{Name: "/settings", Description: "打开安全与偏好设置", Hint: "设置", Icon: lucide.Settings},
	}
}

// AllSlashCommands returns the 12 core commands plus session/export utilities
// (/rename, /delete, /copy, /export).
func AllSlashCommands() []SlashCommandSpec {
	base := CuratedSlashCommands()
	extra := []SlashCommandSpec{
		{Name: "/rename", Description: "重命名当前会话并锁定标题", Hint: "重命名", Icon: lucide.Pencil},
		{Name: "/delete", Description: "删除当前会话及历史记录", Hint: "删除", Icon: lucide.Trash},
		{Name: "/copy", Description: "复制整段对话为 Markdown", Hint: "复制", Icon: lucide.Copy},
		{Name: "/export", Description: "导出当前对话为 Markdown", Hint: "导出", Icon: lucide.Download},
	}
	return append(base, extra...)
}

// FilterSlashCommands filters all slash commands by prefix or fuzzy match.
func FilterSlashCommands(query string) []SlashCommandSpec {
	q := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(query, "/")))
	all := AllSlashCommands()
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

// ParseAtMentionQuery parses a trailing `@...` token into a normalized read-URI
// scope ("" for global search, or "vault"|"pantry"|"vivarium"|"calendar"|"gallery"|"run"|"krt"|"ledger")
// and the inner query string.
func ParseAtMentionQuery(raw string) (scope, query string) {
	trimmed := strings.TrimSpace(strings.TrimPrefix(raw, "@"))
	colon := strings.IndexByte(trimmed, ':')
	if colon > 0 {
		prefix := strings.ToLower(strings.TrimSpace(trimmed[:colon]))
		rest := strings.TrimSpace(trimmed[colon+1:])
		switch prefix {
		case "vault", "file":
			return "vault", rest
		case "pantry":
			return "pantry", rest
		case "vivarium", "cage":
			return "vivarium", rest
		case "cal", "calendar":
			return "calendar", rest
		case "gallery", "photo":
			return "gallery", rest
		case "run":
			return "run", rest
		case "krt":
			return "krt", rest
		case "ledger":
			return "ledger", rest
		case "paper", "papers", "文献":
			return "paper", rest
		}
	}
	return "", trimmed
}

// FilterAtMentions filters @ scientific role hints and active ledger items.
func FilterAtMentions(store *ChatStore, query string) []RoleMentionItem {
	scope, q := ParseAtMentionQuery(query)
	qLower := strings.ToLower(q)
	var out []RoleMentionItem
	if scope == "" {
		for _, r := range ScientificRoleMentions() {
			if qLower == "" || fuzzyMatch(r.Token+" "+r.Label+" "+r.Description, qLower) {
				out = append(out, r)
			}
		}
	}
	if store != nil && store.Ledger != nil && (scope == "" || scope == "ledger") {
		for _, e := range store.Ledger.Peek() {
			if len(out) >= 8 {
				break
			}
			tok := "@" + e.ID
			if qLower == "" || fuzzyMatch(tok+" "+e.Summary, qLower) {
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

// QueryAtReferences resolves both scientific role mentions and URI-backed
// ReferenceCandidates from cb.OnQueryReferences / store.Hooks.OnQueryReferences.
func QueryAtReferences(store *ChatStore, cb ChatCallbacks, rawQuery string) ([]RoleMentionItem, []ReferenceCandidate) {
	scope, q := ParseAtMentionQuery(rawQuery)
	qLower := strings.ToLower(q)

	var roles []RoleMentionItem
	if scope == "" {
		for _, r := range ScientificRoleMentions() {
			if qLower == "" || fuzzyMatch(r.Token+" "+r.Label+" "+r.Description, qLower) {
				roles = append(roles, r)
			}
		}
	}

	var refs []ReferenceCandidate
	queryFn := cb.OnQueryReferences
	if queryFn == nil && store != nil {
		queryFn = store.Hooks.OnQueryReferences
	}
	if queryFn != nil {
		for _, c := range queryFn(scope, q) {
			if strings.TrimSpace(c.Label) == "" || strings.TrimSpace(c.URI) == "" {
				continue
			}
			refs = append(refs, c)
		}
	}

	// Include matching active workspace ledger entries as ledger:// references.
	if store != nil && store.Ledger != nil && (scope == "" || scope == "ledger") {
		for _, e := range store.Ledger.Peek() {
			if len(refs) >= 16 {
				break
			}
			if qLower == "" || fuzzyMatch(e.ID+" "+e.Summary, qLower) {
				lbl := strings.TrimSpace(e.Summary)
				if r := []rune(lbl); len(r) > 20 {
					lbl = string(r[:19]) + "…"
				}
				if lbl == "" {
					lbl = e.ID
				}
				refs = append(refs, ReferenceCandidate{
					Kind:     "ledger",
					Label:    lbl,
					Subtitle: string(e.Kind),
					URI:      "ledger://" + e.ID,
				})
			}
		}
	}
	return roles, refs
}

func refKindGroupTitleZH(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "vault", "file":
		return "实验文档"
	case "pantry":
		return "试剂与库存"
	case "vivarium", "cage":
		return "动物笼位"
	case "calendar", "cal":
		return "实验日程"
	case "gallery", "photo":
		return "实验图库"
	case "run":
		return "台面执行"
	case "krt":
		return "关键资源表"
	case "ledger":
		return "本次设计摘要"
	case "paper", "papers":
		return "文献"
	default:
		return "工作区对象"
	}
}

func refKindIcon(kind string) *ui.SVG {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "vault", "file":
		return lucide.FileText()
	case "pantry":
		return lucide.FlaskConical()
	case "vivarium", "cage":
		return lucide.Box()
	case "calendar", "cal":
		return lucide.Calendar()
	case "gallery", "photo":
		return lucide.Image()
	case "run":
		return lucide.Play()
	case "krt":
		return lucide.Table2()
	case "ledger":
		return lucide.Bookmark()
	case "paper", "papers":
		return lucide.BookOpen()
	default:
		return lucide.AtSign()
	}
}

func isAtTriggerBoundary(r rune) bool {
	if unicode.IsSpace(r) {
		return true
	}
	if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r) {
		return true
	}
	if unicode.IsPunct(r) || strings.ContainsRune(",，。、；;：:（(【[「『《〈\"'—–-/?!？！", r) {
		return true
	}
	return false
}

// syncSlashAutocomplete updates SlashOpen/SlashMode/SlashQuery reactively when
// composer text changes. Safe to call from event handlers (never inside render).
func syncSlashAutocomplete(store *ChatStore, input string) {
	if store == nil || store.SlashOpen == nil {
		return
	}
	prevOpen := store.SlashOpen.Peek()
	prevMode := store.SlashMode.Peek()
	prevQuery := store.SlashQuery.Peek()

	resetIdxIfChanged := func(mode, query string) {
		if store.SlashIndex != nil && (!prevOpen || prevMode != mode || prevQuery != query) {
			store.SlashIndex.Set(0)
		}
	}

	trimmed := strings.TrimLeft(input, " \t")
	if strings.HasPrefix(trimmed, "/") && !strings.Contains(trimmed, "\n") {
		parts := strings.Fields(trimmed)
		if len(parts) <= 1 && !strings.HasSuffix(trimmed, " ") {
			resetIdxIfChanged("/", trimmed)
			store.SlashMode.Set("/")
			store.SlashQuery.Set(trimmed)
			store.SlashOpen.Set(true)
			return
		}
	}
	// Check trailing @token for quick role/object reference (also triggers after CJK or punctuation, e.g. 分析@PBS / 参考，@swm).
	if idx := strings.LastIndex(input, "@"); idx >= 0 {
		tail := input[idx:]
		if !strings.ContainsAny(tail, " \t\n\r") {
			triggerOK := idx == 0
			if !triggerOK {
				prevR, _ := utf8.DecodeLastRuneInString(input[:idx])
				triggerOK = isAtTriggerBoundary(prevR)
			}
			if triggerOK {
				resetIdxIfChanged("@", tail)
				store.SlashMode.Set("@")
				store.SlashQuery.Set(tail)
				store.SlashOpen.Set(true)
				return
			}
		}
	}
	store.SlashOpen.Set(false)
}

func nextEffortLevel(cur agent.EffortLevel) agent.EffortLevel {
	switch cur {
	case agent.EffortOff:
		return agent.EffortLow
	case agent.EffortLow:
		return agent.EffortMedium
	case agent.EffortMedium:
		return agent.EffortHigh
	default:
		return agent.EffortOff
	}
}

// ExecuteSlashCommand parses and runs any AsterNous slash command.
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
		case "off", "none", "关闭":
			store.Effort.Set(agent.EffortOff)
		case "low", "light", "轻量":
			store.Effort.Set(agent.EffortLow)
		case "medium", "standard", "标准":
			store.Effort.Set(agent.EffortMedium)
		case "high", "deep", "深度":
			store.Effort.Set(agent.EffortHigh)
		default:
			store.Effort.Set(nextEffortLevel(store.Effort.Peek()))
		}
		store.GlobalStatus.Set("推理深度已切换：" + effortLabelZH(store.Effort.Peek()))
		return true

	case "/handoff":
		store.RecordLearnedHint("slash")
		localOnly := strings.Contains(strings.ToLower(arg), "--local")
		if store.Hooks.OnHandoff != nil {
			go func() {
				newID, _, err := store.Hooks.OnHandoff(localOnly)
				store.MarshalUI(func() {
					if err != nil {
						store.SetLastError("HANDOFF", err.Error())
						return
					}
					mode := "智能交接"
					if localOnly {
						mode = "离线交接"
					}
					store.GlobalStatus.Set(fmt.Sprintf("已完成%s → %s", mode, newID))
				})
			}()
		} else {
			store.GlobalStatus.Set("当前未连接活跃会话，已创建新会话草稿")
			store.NewSession("交接会话", "")
		}
		return true

	case "/compact":
		store.RecordLearnedHint("slash")
		focus := arg
		if store.Hooks.OnCompactWithFocus != nil {
			go func() {
				err := store.Hooks.OnCompactWithFocus(focus)
				store.MarshalUI(func() {
					if err != nil {
						store.SetLastError("COMPACT", err.Error())
						return
					}
					if focus != "" {
						store.GlobalStatus.Set("已按重点精简上下文")
					} else {
						store.GlobalStatus.Set("上下文已精简")
					}
				})
			}()
		} else if store.Hooks.OnCompact != nil {
			go func() {
				err := store.Hooks.OnCompact()
				store.MarshalUI(func() {
					if err != nil {
						store.SetLastError("COMPACT", err.Error())
						return
					}
					store.GlobalStatus.Set("上下文已精简")
				})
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
		if store.Hooks.OnClearHistory != nil {
			go func() {
				err := store.Hooks.OnClearHistory()
				store.MarshalUI(func() {
					if err != nil {
						store.SetLastError("CLEAR", err.Error())
						return
					}
					store.GlobalStatus.Set("已清空当前会话及上下文历史")
				})
			}()
		} else {
			store.ClearTurns()
			store.GlobalStatus.Set("已清空当前会话显示")
		}
		return true

	case "/rename":
		store.RecordLearnedHint("slash")
		newTitle := strings.TrimSpace(arg)
		if newTitle == "" {
			store.OpenOverlay(OverlaySessions)
			store.GlobalStatus.Set("请在会话列表中编辑标题，或输入 /rename 新标题")
			return true
		}
		sid := store.ActiveSessionID.Peek()
		if store.Hooks.OnRenameSession != nil {
			go func() {
				err := store.Hooks.OnRenameSession(sid, newTitle)
				store.MarshalUI(func() {
					if err != nil {
						store.SetLastError("RENAME", err.Error())
						return
					}
					store.GlobalStatus.Set("已重命名会话：" + newTitle)
				})
			}()
		} else {
			cur := append([]SessionMeta(nil), store.Sessions.Peek()...)
			updated := false
			for i := range cur {
				if cur[i].ID == sid {
					cur[i].Title = newTitle
					cur[i].TitleSource = "user"
					updated = true
					break
				}
			}
			if !updated {
				cur = append([]SessionMeta{{ID: sid, Title: newTitle, TitleSource: "user"}}, cur...)
			}
			store.Sessions.Set(cur)
			store.GlobalStatus.Set("已重命名会话：" + newTitle)
		}
		return true

	case "/delete":
		store.RecordLearnedHint("slash")
		sid := store.ActiveSessionID.Peek()
		if arg != "" {
			sid = arg
		}
		if store.Hooks.OnDeleteSession != nil {
			go func() {
				err := store.Hooks.OnDeleteSession(sid)
				store.MarshalUI(func() {
					if err != nil {
						store.SetLastError("DELETE", err.Error())
						return
					}
					store.GlobalStatus.Set("已删除会话")
				})
			}()
		} else {
			cur := store.Sessions.Peek()
			next := make([]SessionMeta, 0, len(cur))
			for _, sm := range cur {
				if sm.ID != sid {
					next = append(next, sm)
				}
			}
			store.Sessions.Set(next)
			if sid == store.ActiveSessionID.Peek() {
				store.ClearTurns()
			}
			store.GlobalStatus.Set("已删除会话")
		}
		return true

	case "/copy":
		store.RecordLearnedHint("slash")
		md := ExportConversationMarkdown(store)
		if ctx := tryCurrentUIContext(); ctx != nil {
			ctx.WriteClipboard(md)
		}
		store.GlobalStatus.Set("已复制整段对话为 Markdown")
		return true

	case "/export":
		store.RecordLearnedHint("slash")
		md := ExportConversationMarkdown(store)
		if cb.OnExportMarkdown != nil {
			cb.OnExportMarkdown(md)
			store.GlobalStatus.Set("已触发导出当前对话")
			return true
		}
		if ctx := tryCurrentUIContext(); ctx != nil {
			ctx.WriteClipboard(md)
		}
		store.GlobalStatus.Set("已导出整段对话为 Markdown（已复制到剪贴板）")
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
		if store.OnOpenSettings != nil {
			store.OnOpenSettings()
		} else if cb.OnOpenSettings != nil {
			cb.OnOpenSettings()
		} else {
			store.ActiveTab.Set(1)
		}
		return true
	}

	return false
}

type slashPopoverItem struct {
	isRef  bool
	isRole bool
	isCmd  bool
	ref    ReferenceCandidate
	role   RoleMentionItem
	cmd    SlashCommandSpec
}

func groupAtReferences(refs []ReferenceCandidate) ([]string, map[string][]ReferenceCandidate) {
	groupOrder := make([]string, 0)
	grouped := make(map[string][]ReferenceCandidate)
	for _, r := range refs {
		g := refKindGroupTitleZH(r.Kind)
		if _, ok := grouped[g]; !ok {
			groupOrder = append(groupOrder, g)
		}
		grouped[g] = append(grouped[g], r)
	}
	return groupOrder, grouped
}

func buildSlashPopoverItems(store *ChatStore, cb ChatCallbacks, mode, query string) []slashPopoverItem {
	if mode == "@" {
		roles, refs := QueryAtReferences(store, cb, query)
		groupOrder, grouped := groupAtReferences(refs)
		items := make([]slashPopoverItem, 0, len(refs)+len(roles))
		for _, g := range groupOrder {
			for _, cand := range grouped[g] {
				items = append(items, slashPopoverItem{isRef: true, ref: cand})
			}
		}
		for _, r := range roles {
			items = append(items, slashPopoverItem{isRole: true, role: r})
		}
		return items
	}
	cmds := FilterSlashCommands(query)
	limit := len(cmds)
	if limit > 8 {
		limit = 8
	}
	items := make([]slashPopoverItem, 0, limit)
	for i := 0; i < limit; i++ {
		items = append(items, slashPopoverItem{isCmd: true, cmd: cmds[i]})
	}
	return items
}

func applySlashPopoverItem(store *ChatStore, cb ChatCallbacks, item slashPopoverItem) {
	if store == nil {
		return
	}
	switch {
	case item.isRef:
		store.RecordLearnedHint("at")
		store.InsertAtReference(item.ref)
		if store.SlashOpen != nil {
			store.SlashOpen.Set(false)
		}
		if store.SlashIndex != nil {
			store.SlashIndex.Set(0)
		}
		store.SaveSessionDraft(store.ActiveSessionID.Peek(), store.Input.Peek())
	case item.isRole:
		store.RecordLearnedHint("at")
		if item.role.Role != "" {
			if entry := model.NewDefaultRegistry().ResolveRole(item.role.Role, store.SelectedModel.Peek()); entry.ID != "" {
				store.SelectModel(entry.ID)
				if cb.OnSelectModel != nil {
					cb.OnSelectModel(entry.ID)
				}
			}
		}
		cur := store.Input.Peek()
		if idx := strings.LastIndex(cur, "@"); idx >= 0 && !strings.ContainsAny(cur[idx:], " \t\n\r") {
			store.Input.Set(cur[:idx] + item.role.Token + " ")
		} else if cur == "" || strings.HasSuffix(cur, " ") || strings.HasSuffix(cur, "\n") {
			store.Input.Set(cur + item.role.Token + " ")
		} else {
			store.Input.Set(cur + " " + item.role.Token + " ")
		}
		if store.SlashOpen != nil {
			store.SlashOpen.Set(false)
		}
		if store.SlashIndex != nil {
			store.SlashIndex.Set(0)
		}
		store.SaveSessionDraft(store.ActiveSessionID.Peek(), store.Input.Peek())
	case item.isCmd:
		store.Input.Set("")
		if store.SlashOpen != nil {
			store.SlashOpen.Set(false)
		}
		if store.SlashIndex != nil {
			store.SlashIndex.Set(0)
		}
		store.SaveSessionDraft(store.ActiveSessionID.Peek(), "")
		ExecuteSlashCommand(store, cb, item.cmd.Name)
	}
}

// HandleSlashPopoverKey processes ↑/↓/Enter/Tab/Esc while the `/` or `@` popover is open.
// Returns true when the key event was handled by the popover.
func HandleSlashPopoverKey(store *ChatStore, cb ChatCallbacks, key ui.Key, mods ui.Modifiers) bool {
	if store == nil || store.SlashOpen == nil || !store.SlashOpen.Peek() {
		return false
	}
	if key == ui.KeyEscape {
		store.SlashOpen.Set(false)
		if store.SlashIndex != nil {
			store.SlashIndex.Set(0)
		}
		return true
	}
	if mods != 0 {
		return false
	}
	if key != ui.KeyUp && key != ui.KeyDown && key != ui.KeyEnter && key != ui.KeyTab {
		return false
	}
	items := buildSlashPopoverItems(store, cb, store.SlashMode.Peek(), store.SlashQuery.Peek())
	if len(items) == 0 {
		return false
	}
	idx := 0
	if store.SlashIndex != nil {
		idx = store.SlashIndex.Peek()
	}
	if idx < 0 || idx >= len(items) {
		idx = 0
	}
	switch key {
	case ui.KeyUp:
		next := (idx - 1 + len(items)) % len(items)
		if store.SlashIndex != nil {
			store.SlashIndex.Set(next)
		}
		return true
	case ui.KeyDown:
		next := (idx + 1) % len(items)
		if store.SlashIndex != nil {
			store.SlashIndex.Set(next)
		}
		return true
	case ui.KeyEnter, ui.KeyTab:
		applySlashPopoverItem(store, cb, items[idx])
		return true
	}
	return false
}

// renderSlashPopover renders the drop-up `/` command or URI-native `@` picker
// directly above the floating composer card.
func renderSlashPopover(tok tokens.Tokens, store *ChatStore, cb ChatCallbacks, isMobile func() bool, onPicked func()) {
	if store == nil || store.SlashOpen == nil {
		return
	}
	ui.Show(store.SlashOpen, func() {
		ui.Dynamic(func() {
			mode := store.SlashMode.Get()
			query := store.SlashQuery.Get()
			activeIdx := 0
			if store.SlashIndex != nil {
				activeIdx = store.SlashIndex.Get()
			}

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
					roles, refs := QueryAtReferences(store, cb, query)
					if len(roles) == 0 && len(refs) == 0 {
						ui.Text("无匹配用途或工作区对象（支持 @file: @pantry: @cage: @cal: @photo: @run: @krt:）").Style(
							s.FontSize(float32(tok.TextMeta)),
							s.TextColor(tok.TextPlaceholder),
							s.Padding(float32(tok.Spacing8), float32(tok.Spacing12)),
						)
						return
					}
					totalItems := len(refs) + len(roles)
					if activeIdx < 0 || activeIdx >= totalItems {
						activeIdx = 0
					}
					ui.ScrollView().Style(
						s.Width(s.Fill),
						s.MaxHeight(float32(tok.Spacing48*5)),
					).Children(func() {
						ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
							flatIdx := 0
							// URI-backed workspace references grouped by Kind.
							if len(refs) > 0 {
								groupOrder, grouped := groupAtReferences(refs)
								for _, g := range groupOrder {
									renderOverlayGroupHeader(tok, g, len(grouped[g]))
									for _, rawCand := range grouped[g] {
										cand := rawCand
										selected := flatIdx == activeIdx
										flatIdx++
										renderSheetRow(tok, SheetRowOptions{
											Key:      "at-ref:" + cand.URI,
											Icon:     refKindIcon(cand.Kind),
											Title:    "@" + cand.Label,
											Subtitle: cand.Subtitle,
											Selected: selected,
											Mobile:   isMobile(),
											OnClick: func() {
												applySlashPopoverItem(store, cb, slashPopoverItem{isRef: true, ref: cand})
												if onPicked != nil {
													onPicked()
												}
											},
										})
									}
								}
							}

							// Scientific model role mentions (@default/@fast/@deep/@research).
							if len(roles) > 0 {
								renderOverlayGroupHeader(tok, "推理用途", len(roles))
								for _, it := range roles {
									item := it
									selected := flatIdx == activeIdx
									flatIdx++
									renderSheetRow(tok, SheetRowOptions{
										Key:      "at:" + item.Token,
										Icon:     lucide.Sparkles(),
										Title:    item.Token,
										Subtitle: item.Description,
										Badge:    item.Label,
										Selected: selected,
										Mobile:   isMobile(),
										OnClick: func() {
											applySlashPopoverItem(store, cb, slashPopoverItem{isRole: true, role: item})
											if onPicked != nil {
												onPicked()
											}
										},
									})
								}
							}
						})
					})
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
				if limit > 8 {
					limit = 8
				}
				if activeIdx < 0 || activeIdx >= limit {
					activeIdx = 0
				}
				ui.ScrollView().Style(
					s.Width(s.Fill),
					s.MaxHeight(float32(tok.Spacing48*5)),
				).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
						for i := 0; i < limit; i++ {
							cmd := cmds[i]
							renderSheetRow(tok, SheetRowOptions{
								Key:      "slash:" + cmd.Name,
								Icon:     cmd.Icon(),
								Title:    cmd.Name,
								Subtitle: cmd.Description,
								Badge:    cmd.Hint,
								Selected: i == activeIdx,
								Mobile:   isMobile(),
								OnClick: func() {
									applySlashPopoverItem(store, cb, slashPopoverItem{isCmd: true, cmd: cmd})
									if onPicked != nil {
										onPicked()
									}
								},
							})
						}
					})
				})
			})
		})
	})
}
