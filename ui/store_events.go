package ui

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/LLLin000/AsterCore/asterviz"
	"github.com/LLLin000/AsterCore/vizui"
	"github.com/LLLin000/AsterCore/vizui/chatfence"
	"github.com/LLLin000/AsterUI/agent"
	"github.com/LLLin000/AsterUI/components"

	asternous "github.com/LLLin000/AsterNous"
	"github.com/LLLin000/AsterNous/pkg/control"
)

// BeginUserTurn appends a user bubble and an empty streaming assistant turn,
// folding any previous turn when CollapseTiming == CollapseOnNextInput.
func (s *ChatStore) BeginUserTurn(prompt, assistantTurnID string) *agent.TurnModel {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.Settings.Peek().CollapseTiming == agent.CollapseOnNextInput {
		for _, id := range s.turnOrd {
			if tm := s.turns[id]; tm != nil && !tm.Mine && tm.Done.Peek() {
				tm.Expanded.Set(false)
			}
		}
	}

	s.lastPrompt = prompt
	s.LastError.Set(nil)
	s.nextSeq++
	uid := fmt.Sprintf("user-%d", s.nextSeq)
	userTurn := agent.NewTurnModel(uid, true, prompt)
	if assistantTurnID == "" {
		s.nextSeq++
		assistantTurnID = fmt.Sprintf("asst-%d", s.nextSeq)
	}
	asstTurn := agent.NewTurnModel(assistantTurnID, false, "")
	s.turns[uid] = userTurn
	s.turns[assistantTurnID] = asstTurn
	s.turnOrd = append(s.turnOrd, uid, assistantTurnID)
	s.ensureTurnExtLocked(uid)
	ext := s.ensureTurnExtLocked(assistantTurnID)
	ext.StartedAt = time.Now()
	s.syncTurnsLocked()
	s.Streaming.Set(true)
	return asstTurn
}

func (s *ChatStore) ensureAssistantTurnLocked(turnID string) *agent.TurnModel {
	if turnID == "" {
		turnID = "turn-active"
	}
	if tm, ok := s.turns[turnID]; ok {
		s.ensureTurnExtLocked(turnID)
		return tm
	}
	tm := agent.NewTurnModel(turnID, false, "")
	s.turns[turnID] = tm
	s.turnOrd = append(s.turnOrd, turnID)
	s.ensureTurnExtLocked(turnID)
	s.syncTurnsLocked()
	return tm
}

func (s *ChatStore) syncTurnsLocked() {
	list := make([]*agent.TurnModel, 0, len(s.turnOrd))
	for _, id := range s.turnOrd {
		list = append(list, s.turns[id])
	}
	s.Turns.Set(list)
}

func eventCallKey(ev control.HarnessEvent) string {
	if k := strings.TrimSpace(ev.ToolCallID); k != "" {
		return k
	}
	return strings.TrimSpace(ev.CallID)
}

// ApplyEvent projects one control.HarnessEvent into the reactive UI Signals.
// Handles ALL events including SubagentProgress, ContextCompacted, TurnCancelled,
// and Error, and matches parallel tool calls strictly by ToolCallID / CallID.
func (s *ChatStore) ApplyEvent(ev control.HarnessEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if ev.Kind == control.EventSceneUpdated {
		s.applySceneUpdatedLocked(ev)
		return
	}
	if ev.Kind == control.EventDraftWidgetUpdated {
		s.applyDraftWidgetUpdatedLocked(ev)
		return
	}
	if ev.Kind == control.EventLedgerUpdated {
		s.applyLedgerUpdatedLocked(ev.LedgerJSON)
		return
	}
	if ev.Kind == control.EventContextCompacted {
		s.applyContextCompactedLocked(ev)
		return
	}
	// Delegated subagents share the parent EventBus for tracing/observability;
	// only project EventSubagentProgress into the parent UI so child turn/tool
	// events never spawn ghost assistant turns or flip parent Streaming=false.
	if ev.Kind != control.EventSubagentProgress && (strings.TrimSpace(ev.AgentID) != "" || strings.TrimSpace(ev.ParentTurnID) != "") {
		return
	}

	turnID := ev.TurnID
	if ev.Kind == control.EventSubagentProgress && ev.ParentTurnID != "" {
		turnID = ev.ParentTurnID
	}
	if (ev.Kind == control.EventToolResult && ev.SourceURI != "" && turnID == "") ||
		((ev.Kind == control.EventError || ev.Kind == control.EventTurnCancelled) && turnID == "") {
		for i := len(s.turnOrd) - 1; i >= 0; i-- {
			if candidate := s.turns[s.turnOrd[i]]; candidate != nil && !candidate.Mine {
				turnID = candidate.ID
				break
			}
		}
	}
	tm := s.ensureAssistantTurnLocked(turnID)
	ext := s.ensureTurnExtLocked(tm.ID)

	switch ev.Kind {
	case control.EventTurnStarted:
		s.Streaming.Set(true)
		tm.Done.Set(false)
		if tm.Status.Peek() == agent.StatusWaiting {
			tm.Status.Set(agent.StatusRunning)
		}

	case control.EventTextDelta:
		if ext.ThinkingMs.Peek() == 0 && strings.TrimSpace(tm.Thinking.Peek()) != "" && !ext.StartedAt.IsZero() {
			ext.ThinkingMs.Set(time.Since(ext.StartedAt).Milliseconds())
		}
		tm.Text.Set(tm.Text.Peek() + ev.Text)

	case control.EventThinkingDelta:
		tm.Thinking.Set(tm.Thinking.Peek() + ev.Text)

	case control.EventToolStarted:
		callKey := eventCallKey(ev)
		acts := append([]agent.ActivityItem(nil), tm.Activities.Peek()...)
		id := callKey
		if id == "" {
			id = fmt.Sprintf("%s-%d", ev.ToolName, len(acts)+1)
		}
		actLabel, actDetail := humanToolActionZH(ev.ToolName, ev.ToolArgsJSON)
		acts = append(acts, agent.ActivityItem{
			ID:       id,
			ToolName: ev.ToolName,
			Action:   actLabel,
			Detail:   actDetail,
			Status:   agent.StatusRunning,
		})
		tm.Activities.Set(acts)
		if callKey != "" {
			ext.ToolMeta[callKey] = ToolCallMeta{
				CallID:   callKey,
				ToolName: ev.ToolName,
			}
		}

	case control.EventToolResult:
		callKey := eventCallKey(ev)
		acts := append([]agent.ActivityItem(nil), tm.Activities.Peek()...)
		updated := false

		// Exact ToolCallID / CallID matching first (prevents parallel read collision!).
		if callKey != "" {
			for i := len(acts) - 1; i >= 0; i-- {
				if acts[i].ID == callKey {
					s.updateActivityFromEvent(&acts[i], ev)
					updated = true
					break
				}
			}
		}
		// Fallback to ToolName matching only when no CallID was provided.
		if !updated && callKey == "" {
			for i := len(acts) - 1; i >= 0; i-- {
				if acts[i].ToolName == ev.ToolName && acts[i].Status == agent.StatusRunning {
					s.updateActivityFromEvent(&acts[i], ev)
					updated = true
					break
				}
			}
		}
		if !updated {
			st := agent.StatusCompleted
			if ev.IsError {
				st = agent.StatusFailed
			}
			id := callKey
			if id == "" {
				id = fmt.Sprintf("%s-%d", ev.ToolName, len(acts)+1)
			}
			actLabel, actDetail := humanToolActionZH(ev.ToolName, ev.ToolArgsJSON)
			item := agent.ActivityItem{
				ID:         id,
				ToolName:   ev.ToolName,
				Action:     actLabel,
				Detail:     actDetail,
				Status:     st,
				DurationMs: ev.DurationMs,
				Output:     ev.ToolOutput,
				Error:      ev.Error,
			}
			acts = append(acts, item)
		}
		tm.Activities.Set(acts)

		metaKey := callKey
		if metaKey == "" {
			metaKey = fmt.Sprintf("%s-%d", ev.ToolName, len(acts))
		}
		ext.ToolMeta[metaKey] = ToolCallMeta{
			CallID:        callKey,
			ToolName:      ev.ToolName,
			DurationMs:    ev.DurationMs,
			Output:        ev.ToolOutput,
			DiffPreview:   ev.DiffPreview,
			Spilled:       ev.Spilled,
			TxCommitted:   ev.TxCommitted,
			TxAffectedIDs: append([]string(nil), ev.TxAffectedIDs...),
			IsError:       ev.IsError,
			Error:         ev.Error,
		}
		if ev.TxCommitted {
			n := len(ev.TxAffectedIDs)
			if n > 0 {
				ext.TxSummary.Set(fmt.Sprintf("已写入 %d 个模块 · SciGraph 无异常", n))
			} else {
				ext.TxSummary.Set("已写入文档 · SciGraph 无异常")
			}
		}
		if !ev.IsError && strings.TrimSpace(ev.DiffPreview) != "" && (ev.TxCommitted || strings.EqualFold(strings.TrimSpace(ev.ToolName), "edit")) {
			if ext.TxDiff != nil {
				prev := strings.TrimSpace(ext.TxDiff.Peek())
				if prev == "" {
					ext.TxDiff.Set(strings.TrimSpace(ev.DiffPreview))
				} else {
					ext.TxDiff.Set(prev + "\n\n" + strings.TrimSpace(ev.DiffPreview))
				}
			}
			if strings.TrimSpace(ext.TxSummary.Peek()) == "" {
				ext.TxSummary.Set("已写入变更")
			}
		}
		if !ev.IsError && ext.Artifacts != nil {
			if newArts := extractMediaArtifactsFromEvent(ev); len(newArts) > 0 {
				cur := append([]chatfence.MediaArtifact(nil), ext.Artifacts.Peek()...)
				seen := make(map[string]bool, len(cur))
				for _, a := range cur {
					key := a.Path
					if key == "" {
						key = a.RelPath
					}
					seen[key] = true
				}
				changed := false
				for _, a := range newArts {
					key := a.Path
					if key == "" {
						key = a.RelPath
					}
					if key == "" || seen[key] {
						continue
					}
					seen[key] = true
					cur = append(cur, a)
					changed = true
				}
				if changed {
					ext.Artifacts.Set(cur)
				}
			}
		}

		u := s.Usage.Peek()
		u.ToolSteps++
		s.Usage.Set(u)
		if ev.SourceURI != "" && !ev.IsError {
			label := ev.SourceLabel
			if label == "" {
				label = ev.SourceURI
			}
			citations := tm.Citations.Peek()
			found := false
			for _, citation := range citations {
				if citation.ID == ev.SourceID || citation.URI == ev.SourceURI {
					found = true
					break
				}
			}
			if !found {
				citations = append(append([]agent.CitationItem(nil), citations...), agent.CitationItem{
					ID: ev.SourceID, Label: label, URI: ev.SourceURI,
				})
				tm.Citations.Set(citations)
			}
		}

	case control.EventSubagentProgress:
		aid := strings.TrimSpace(ev.AgentID)
		if aid == "" {
			aid = "subagent-default"
		}
		subs := append([]SubagentStatus(nil), ext.Subagents.Peek()...)
		text := strings.TrimSpace(ev.Text)
		done := ev.IsError ||
			strings.Contains(text, "完成") ||
			strings.Contains(strings.ToLower(text), "done") ||
			strings.Contains(strings.ToLower(text), "completed")
		if ev.IsError {
			errMsg := strings.TrimSpace(ev.Error)
			if errMsg == "" {
				errMsg = text
			}
			if errMsg == "" {
				text = "子任务执行失败"
			} else {
				text = "失败：" + errMsg
			}
		}
		replaced := false
		for i := range subs {
			if subs[i].AgentID == aid {
				subs[i].Text = text
				subs[i].UpdatedAt = time.Now()
				subs[i].Done = done
				subs[i].IsError = ev.IsError
				replaced = true
				break
			}
		}
		if !replaced {
			subs = append(subs, SubagentStatus{
				AgentID:      aid,
				ParentTurnID: ev.ParentTurnID,
				Text:         text,
				UpdatedAt:    time.Now(),
				Done:         done,
				IsError:      ev.IsError,
			})
		}
		ext.Subagents.Set(subs)

	case control.EventApprovalRequired:
		s.armApprovalIfUnset(ev.InterruptID)
		if ev.ForceApproval {
			s.SetApprovalForced(ev.InterruptID, true)
		}
		// Deduplicate if HydratePending previously mounted a restored-approval placeholder.
		if ev.InterruptID != "" && tm.ID != "restored-approval" {
			if restored := s.turns["restored-approval"]; restored != nil {
				if cur := restored.Approval.Peek(); cur != nil && cur.InterruptID == ev.InterruptID {
					restored.Approval.Set(nil)
					restored.Status.Set(agent.StatusCompleted)
				}
			}
		}
		modeLab := (s.ModeLab.Peek() || s.Settings.Peek().ModeLabShield) && isProtocolDocWriteURI(ev.URI)
		tm.Approval.Set(&agent.ApprovalSpec{
			InterruptID: ev.InterruptID,
			URI:         ev.URI,
			DiffPreview: ev.DiffPreview,
			ModeLab:     modeLab,
		})
		tm.Status.Set(agent.StatusWaiting)
		tm.Done.Set(true)
		s.Streaming.Set(false)

	case control.EventBudgetWarning:
		u := s.Usage.Peek()
		u.BudgetWarning = true
		s.Usage.Set(u)

	case control.EventDoomLoopTriggered:
		tm.Error.Set(ev.Error)
		s.setLastErrorLocked("DOOM_LOOP", ev.Error)

	case control.EventError:
		msg := ev.Error
		if msg == "" {
			msg = ev.Text
		}
		if msg == "" {
			msg = "请求发生未知错误"
		}
		tm.Error.Set(msg)
		tm.Status.Set(agent.StatusFailed)
		tm.Done.Set(true)
		s.Streaming.Set(false)
		s.setLastErrorLocked("ERROR", msg)

	case control.EventTurnCancelled:
		ext.Cancelled.Set(true)
		ext.FinishedAt = time.Now()
		tm.Status.Set(agent.StatusCancelled)
		tm.Done.Set(true)
		s.Streaming.Set(false)

	case control.EventTurnCompleted:
		ext.FinishedAt = time.Now()
		tm.Done.Set(true)
		tm.Status.Set(agent.StatusCompleted)
		if s.Settings.Peek().CollapseTiming == agent.CollapseOnCompletion {
			tm.Expanded.Set(false)
		}
		s.Streaming.Set(false)
		// Clear steering pills that were drained during the completed turn.
		if len(s.PendingSteerings.Peek()) > 0 {
			s.PendingSteerings.Set(nil)
		}
	}
}

func (s *ChatStore) updateActivityFromEvent(a *agent.ActivityItem, ev control.HarnessEvent) {
	if ev.IsError {
		a.Status = agent.StatusFailed
		a.Error = ev.Error
	} else {
		a.Status = agent.StatusCompleted
	}
	if a.Action == "" {
		actLabel, actDetail := humanToolActionZH(ev.ToolName, ev.ToolArgsJSON)
		if actLabel != "" {
			a.Action = actLabel
		}
		if a.Detail == "" && actDetail != "" {
			a.Detail = actDetail
		}
	}
	if ev.DurationMs > 0 {
		a.DurationMs = ev.DurationMs
	}
	if ev.ToolOutput != "" {
		a.Output = ev.ToolOutput
	}
}

func extractMediaArtifactsFromEvent(ev control.HarnessEvent) []chatfence.MediaArtifact {
	if len(ev.Artifacts) > 0 {
		out := make([]chatfence.MediaArtifact, 0, len(ev.Artifacts))
		for _, a := range ev.Artifacts {
			if strings.TrimSpace(a.Path) == "" && strings.TrimSpace(a.RelPath) == "" {
				continue
			}
			out = append(out, chatfence.MediaArtifact{
				Path:     a.Path,
				RelPath:  a.RelPath,
				Kind:     a.Kind,
				SizeByte: a.SizeByte,
			})
		}
		return out
	}
	if !strings.EqualFold(strings.TrimSpace(ev.ToolName), "eval") || strings.TrimSpace(ev.ToolOutput) == "" {
		return nil
	}
	var parsed asternous.EvalResult
	if err := json.Unmarshal([]byte(ev.ToolOutput), &parsed); err != nil || len(parsed.Artifacts) == 0 {
		return nil
	}
	out := make([]chatfence.MediaArtifact, 0, len(parsed.Artifacts))
	for _, a := range parsed.Artifacts {
		if strings.TrimSpace(a.Path) == "" && strings.TrimSpace(a.RelPath) == "" {
			continue
		}
		out = append(out, chatfence.MediaArtifact{
			Path:     a.Path,
			RelPath:  a.RelPath,
			Kind:     a.Kind,
			SizeByte: a.SizeByte,
		})
	}
	return out
}

func humanToolActionZH(toolName, argsJSON string) (string, string) {
	tn := strings.ToLower(strings.TrimSpace(toolName))
	if strings.TrimSpace(argsJSON) == "" {
		return "", ""
	}
	switch tn {
	case "act":
		var req struct {
			Action string `json:"action"`
			Target string `json:"target"`
		}
		if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
			return "", ""
		}
		return humanActVerbZH(req.Action), strings.TrimSpace(req.Target)
	case "eval":
		var req struct {
			Runtime string `json:"runtime"`
		}
		if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
			return "", ""
		}
		switch strings.ToLower(strings.TrimSpace(req.Runtime)) {
		case "python", "py":
			return "科学计算与绘图 · Python", ""
		case "r", "rscript":
			return "科学计算与绘图 · R", ""
		case "shell", "sh", "bash":
			return "本地脚本执行", ""
		case "js", "javascript":
			return "科学计算 · JS 沙箱", ""
		default:
			return "科学计算与绘图", ""
		}
	case "ask_user":
		var req struct {
			Question string `json:"question"`
		}
		if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
			return "", ""
		}
		q := strings.TrimSpace(req.Question)
		if r := []rune(q); len(r) > 40 {
			q = string(r[:39]) + "…"
		}
		return "向研究者确认", q
	default:
		return "", ""
	}
}

func humanActVerbZH(action string) string {
	norm := strings.ToLower(strings.TrimSpace(action))
	if norm == "" {
		return ""
	}
	switch norm {
	case "vivarium.create":
		return "新建动物笼位"
	case "vivarium.update":
		return "更新笼位信息"
	case "vivarium.delete":
		return "删除笼位记录"
	case "vivarium.split":
		return "分笼操作"
	case "vivarium.plan_batch":
		return "规划动物批次"
	case "vivarium.weigh":
		return "记录动物体重"
	case "vivarium.attrition":
		return "记录动物减员"
	case "vivarium.apply_template":
		return "应用里程碑模板"
	case "vivarium.shift_milestones":
		return "顺延动物日程"
	case "vivarium.toggle_milestone":
		return "更新动物里程碑"
	case "vivarium.assign_experiment":
		return "关联实验方案"
	case "vivarium.harvest_to_cryobox":
		return "取材入冻存盒"
	case "pantry.upsert":
		return "录入/更新试剂"
	case "pantry.batch_upsert":
		return "批量更新试剂"
	case "pantry.delete":
		return "删除试剂记录"
	case "pantry.dispense":
		return "试剂领用出库"
	case "pantry.discard":
		return "报废试剂库存"
	case "pantry.relocate":
		return "调整试剂库位"
	case "pantry.deplete":
		return "标记试剂耗尽"
	case "pantry.attach_manual":
		return "关联试剂说明书"
	case "pantry.box_upsert":
		return "更新冻存盒布局"
	case "pantry.box_delete":
		return "删除冻存盒"
	case "pantry.place_slots":
		return "放入冻存盒位"
	case "pantry.move_slot":
		return "移动冻存盒位"
	case "pantry.remove_slot":
		return "移出冻存盒位"
	case "pantry.export":
		return "导出试剂库存"
	case "calendar.create_event":
		return "新建日程事件"
	case "calendar.reschedule":
		return "调整实验日程"
	case "calendar.cascade_shift":
		return "级联顺延日程"
	case "calendar.toggle_done":
		return "更新日程状态"
	case "gallery.update":
		return "更新图库标注"
	case "gallery.batch_update":
		return "批量更新图库"
	case "gallery.pick_best":
		return "选定最佳图像"
	case "gallery.insert_to_doc":
		return "插图至实验记录"
	case "krt.upsert_row":
		return "更新关键资源表"
	case "krt.delete_row":
		return "删除关键资源行"
	case "krt.sync_pantry":
		return "同步关键资源至库存"
	case "krt.export":
		return "导出关键资源表"
	case "timer.start":
		return "启动计时器"
	case "timer.pause":
		return "暂停计时器"
	case "timer.resume":
		return "继续计时器"
	case "timer.reset":
		return "重置计时器"
	case "timer.set":
		return "设定计时器"
	case "run.check":
		return "勾选执行步骤"
	case "run.actual":
		return "记录实测参数"
	case "run.exclude_wells":
		return "排除异常孔位"
	case "run.unblind":
		return "实验揭盲"
	case "vault.create":
		return "新建实验文档"
	case "vault.mkdir":
		return "新建目录"
	case "vault.rename":
		return "重命名文件"
	case "vault.move":
		return "移动文件"
	case "vault.duplicate":
		return "复制实验文档"
	case "vault.delete":
		return "移入回收站"
	case "vault.restore_trash":
		return "从回收站恢复"
	case "vault.save_template":
		return "保存为方案模板"
	case "vault.backup_zip":
		return "导出库备份"
	case "vault.seal":
		return "签封实验记录"
	case "ui.open":
		return "打开视图"
	case "ui.select":
		return "更新界面选中"
	case "ui.prefill_new":
		return "预填新建表单"
	case "ui.set_mode":
		return "切换设计/执行模式"
	case "ui.undo":
		return "撤销操作"
	case "ui.redo":
		return "重做操作"
	case "ui.export":
		return "导出实验文档"
	case "ui.sync_lan":
		return "局域网同步"
	case "ui.pin":
		return "置顶快捷项"
	case "cfg.set":
		return "更新工作区配置"
	}
	if dot := strings.IndexByte(norm, '.'); dot > 0 {
		switch norm[:dot] {
		case "vivarium":
			return "动物房操作"
		case "pantry":
			return "试剂库存操作"
		case "calendar":
			return "日程操作"
		case "gallery":
			return "图库操作"
		case "krt":
			return "关键资源表操作"
		case "timer":
			return "计时器操作"
		case "run":
			return "台面执行操作"
		case "vault":
			return "文档库操作"
		case "ui":
			return "界面操作"
		case "cfg":
			return "配置更新"
		}
	}
	return "工作区操作"
}

func (s *ChatStore) setLastErrorLocked(code, msg string) {
	trimmed := strings.TrimSpace(msg)
	if trimmed == "" {
		return
	}
	headline := trimmed
	details := ""
	if idx := strings.IndexByte(trimmed, '\n'); idx >= 0 {
		headline = strings.TrimSpace(trimmed[:idx])
		details = trimmed
	} else if len([]rune(trimmed)) > 80 {
		headline = string([]rune(trimmed)[:79]) + "…"
		details = trimmed
	}
	s.LastError.Set(&UIError{
		Code:        code,
		Headline:    headline,
		Details:     details,
		RetryPrompt: s.lastPrompt,
		Timestamp:   time.Now(),
	})
	s.ErrorExpanded.Set(false)
}

func (s *ChatStore) applyContextCompactedLocked(ev control.HarnessEvent) {
	s.nextSeq++
	div := CompactionDivider{
		ID:                  fmt.Sprintf("compact-%d", s.nextSeq),
		CompactedCount:      ev.CompactedCount,
		PreservedInvariants: append([]string(nil), ev.PreservedInvariants...),
		Summary:             ev.Text,
		Timestamp:           time.Now(),
	}
	all := append([]CompactionDivider(nil), s.Compactions.Peek()...)
	all = append(all, div)
	s.Compactions.Set(all)

	var tm *agent.TurnModel
	if ev.TurnID != "" {
		tm = s.turns[ev.TurnID]
	}
	if tm == nil {
		for i := len(s.turnOrd) - 1; i >= 0; i-- {
			if cand := s.turns[s.turnOrd[i]]; cand != nil && !cand.Mine {
				tm = cand
				break
			}
		}
	}
	if tm == nil {
		tm = s.ensureAssistantTurnLocked("compaction-" + div.ID)
		tm.Done.Set(true)
		tm.Status.Set(agent.StatusCompleted)
	}
	ext := s.ensureTurnExtLocked(tm.ID)
	cur := append([]CompactionDivider(nil), ext.Compactions.Peek()...)
	cur = append(cur, div)
	ext.Compactions.Set(cur)
}

// applySceneUpdatedLocked projects EventSceneUpdated onto the target turn.
func (s *ChatStore) applySceneUpdatedLocked(ev control.HarnessEvent) {
	if ev.SceneJSON == "" {
		return
	}
	if s.sceneCards == nil {
		s.sceneCards = make(map[string]*vizui.SceneCardState)
	}
	if existing := s.sceneCards[ev.SceneID]; existing != nil {
		_ = existing.ApplyAuthoritativeSnapshot(ev.SceneJSON)
		return
	}
	sc, err := asterviz.ComposeInteractiveScene(ev.SceneID, []byte(ev.SceneJSON))
	if err != nil {
		return
	}
	var tm *agent.TurnModel
	if ev.TurnID != "" {
		tm = s.turns[ev.TurnID]
	}
	if tm == nil {
		for i := len(s.turnOrd) - 1; i >= 0; i-- {
			if cand := s.turns[s.turnOrd[i]]; cand != nil && !cand.Mine {
				tm = cand
				break
			}
		}
	}
	if tm == nil {
		return
	}
	cardState := NewSceneCardState(sc)
	cardState.OnPatch = s.OnPatchScene
	cardState.OnPatchState = s.OnPatchSceneState
	cardState.OnSceneMutated = s.OnMutateScene
	s.sceneCards[ev.SceneID] = cardState
	tm.UpsertPart(agent.TurnPart{
		ID:   "scene:" + ev.SceneID,
		Kind: agent.PartScene,
		Size: string(sc.Spec.WidgetSize),
		Render: func() {
			RenderInteractiveSceneCard(components.Tokens(), cardState, s.OnInsertAsterML)
		},
	})
}

func (s *ChatStore) applyLedgerUpdatedLocked(raw string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return
	}
	if strings.HasPrefix(trimmed, "[") {
		var entries []asternous.WorkspaceEntry
		if err := json.Unmarshal([]byte(trimmed), &entries); err == nil {
			s.Ledger.Set(entries)
		}
		return
	}
	var wl struct {
		Entries []asternous.WorkspaceEntry `json:"entries"`
	}
	if err := json.Unmarshal([]byte(trimmed), &wl); err == nil {
		s.Ledger.Set(wl.Entries)
	}
}

// HydrateScenes mounts restored scenes from SceneStoreHost.SnapshotScenes() JSON.
func (s *ChatStore) HydrateScenes(raw []byte) {
	if len(raw) == 0 {
		return
	}
	var scenes map[string]json.RawMessage
	if err := json.Unmarshal(raw, &scenes); err != nil || len(scenes) == 0 {
		return
	}
	ids := make([]string, 0, len(scenes))
	for id := range scenes {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	s.mu.Lock()
	defer s.mu.Unlock()
	var turnID string
	for i := len(s.turnOrd) - 1; i >= 0; i-- {
		if cand := s.turns[s.turnOrd[i]]; cand != nil && !cand.Mine {
			turnID = cand.ID
			break
		}
	}
	if turnID == "" {
		tm := s.ensureAssistantTurnLocked("restored-scenes")
		tm.Done.Set(true)
		tm.Status.Set(agent.StatusCompleted)
		turnID = tm.ID
	}
	for _, id := range ids {
		s.applySceneUpdatedLocked(control.HarnessEvent{
			Kind:      control.EventSceneUpdated,
			TurnID:    turnID,
			SceneID:   id,
			SceneJSON: string(scenes[id]),
		})
	}
}

func (s *ChatStore) applyDraftWidgetUpdatedLocked(ev control.HarnessEvent) {
	if ev.DraftPayloadJSON == "" {
		return
	}
	var w asternous.DraftWidget
	if err := json.Unmarshal([]byte(ev.DraftPayloadJSON), &w); err != nil || w.DraftID == "" {
		return
	}
	if s.draftCards == nil {
		s.draftCards = make(map[string]*DraftWidgetCardState)
	}
	if existing := s.draftCards[w.DraftID]; existing != nil {
		existing.ApplyDraftUpdate(&w)
		return
	}
	tm := s.resolveDraftTargetTurnLocked(ev.TurnID)
	if tm == nil {
		return
	}
	card := NewDraftWidgetCardState(&w)
	card.DebugMode = s.DebugMode
	card.OnPatch = func(draftID string, patch map[string]any) (*asternous.DraftWidget, error) {
		if s.OnPatchDraftWidget == nil {
			return nil, fmt.Errorf("draft patch handler not configured")
		}
		return s.OnPatchDraftWidget(draftID, patch)
	}
	card.OnCommit = func(draftID string) (asternous.ACIResponse, error) {
		if s.OnCommitDraftWidget == nil {
			return asternous.ACIResponse{}, fmt.Errorf("draft commit handler not configured")
		}
		return s.OnCommitDraftWidget(draftID)
	}
	s.draftCards[w.DraftID] = card
	tm.UpsertPart(agent.TurnPart{
		ID:   "draft:" + w.DraftID,
		Kind: agent.PartScene,
		Render: func() {
			RenderDraftWidgetCard(components.Tokens(), card, s.MobilePreview.Get())
		},
	})
}

func (s *ChatStore) resolveDraftTargetTurnLocked(turnID string) *agent.TurnModel {
	if turnID != "" {
		if tm := s.turns[turnID]; tm != nil {
			return tm
		}
	}
	for i := len(s.turnOrd) - 1; i >= 0; i-- {
		if cand := s.turns[s.turnOrd[i]]; cand != nil && !cand.Mine {
			return cand
		}
	}
	return s.ensureAssistantTurnLocked(turnID)
}

// HydrateDrafts restores session-scoped Chat draft widgets.
func (s *ChatStore) HydrateDrafts(widgets []*asternous.DraftWidget) {
	if len(widgets) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var turnID string
	for i := len(s.turnOrd) - 1; i >= 0; i-- {
		if cand := s.turns[s.turnOrd[i]]; cand != nil && !cand.Mine {
			turnID = cand.ID
			break
		}
	}
	if turnID == "" {
		tm := s.ensureAssistantTurnLocked("restored-drafts")
		tm.Done.Set(true)
		tm.Status.Set(agent.StatusCompleted)
		turnID = tm.ID
	}
	for _, w := range widgets {
		if w == nil {
			continue
		}
		raw, err := json.Marshal(w)
		if err != nil {
			continue
		}
		s.applyDraftWidgetUpdatedLocked(control.HarnessEvent{
			Kind:             control.EventDraftWidgetUpdated,
			TurnID:           turnID,
			DraftID:          w.DraftID,
			DraftComponent:   w.Component,
			DraftStatus:      w.Status,
			DraftPayloadJSON: string(raw),
			DraftAsterML:     w.AsterMLPreview,
			DraftCommitted:   w.Committed,
		})
	}
}

// AttachInteractiveScene mounts an AsterCore/asterviz.InteractiveScene card on turnID via UpsertPart.
func (s *ChatStore) AttachInteractiveScene(turnID string, sc *asterviz.InteractiveScene) {
	if sc == nil {
		return
	}
	s.mu.Lock()
	tm := s.turns[turnID]
	if s.sceneCards == nil {
		s.sceneCards = make(map[string]*vizui.SceneCardState)
	}
	cardState := NewSceneCardState(sc)
	cardState.OnPatch = s.OnPatchScene
	cardState.OnPatchState = s.OnPatchSceneState
	cardState.OnSceneMutated = s.OnMutateScene
	s.sceneCards[sc.SceneID] = cardState
	s.mu.Unlock()
	if tm == nil {
		return
	}
	tm.UpsertPart(agent.TurnPart{
		ID:   "scene:" + sc.SceneID,
		Kind: agent.PartScene,
		Size: string(sc.Spec.WidgetSize),
		Render: func() {
			RenderInteractiveSceneCard(components.Tokens(), cardState, s.OnInsertAsterML)
		},
	})
}

// AttachInteractiveSceneWithPatch is AttachInteractiveScene with OnPatchScene wired.
func (s *ChatStore) AttachInteractiveSceneWithPatch(turnID string, sc *asterviz.InteractiveScene) {
	s.AttachInteractiveScene(turnID, sc)
}

// BindBus subscribes to a control.EventBus and forwards events via postFn.
func (s *ChatStore) BindBus(bus *control.EventBus, postFn func(func())) func() {
	if bus == nil {
		return func() {}
	}
	ch, unsub := bus.Subscribe(128)
	done := make(chan struct{})
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		for {
			select {
			case <-done:
				return
			case ev, ok := <-ch:
				if !ok {
					return
				}
				e := ev
				if postFn != nil {
					postFn(func() { s.ApplyEvent(e) })
				} else {
					s.ApplyEvent(e)
				}
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			close(done)
			unsub()
			<-exited
		})
	}
}
