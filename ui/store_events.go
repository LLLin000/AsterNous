package ui

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/LLLin000/AsterCore/asterviz"
	"github.com/LLLin000/AsterCore/vizui"
	"github.com/LLLin000/AsterCore/vizui/chatfence"
	"github.com/LLLin000/AsterUI/agent"
	"github.com/LLLin000/AsterUI/components"
	"github.com/egoist/mygo/ui"

	asternous "github.com/LLLin000/AsterNous"
	"github.com/LLLin000/AsterNous/pkg/control"
	"github.com/LLLin000/AsterNous/pkg/runtime"
)

// BeginUserTurn appends a user bubble and an empty streaming assistant turn,
// folding any previous turn when CollapseTiming == CollapseOnNextInput.
func (s *ChatStore) BeginUserTurn(prompt, assistantTurnID string) *agent.TurnModel {
	s.mu.Lock()
	if s.Settings.Peek().CollapseTiming == agent.CollapseOnNextInput {
		for _, id := range s.turnOrd {
			if tm := s.turns[id]; tm != nil && !tm.Mine && tm.Done.Peek() {
				tm.Expanded.Set(false)
			}
		}
	}

	displayPrompt := runtime.FormatDisplayTextWithRefs(prompt)
	if strings.TrimSpace(displayPrompt) == "" {
		displayPrompt = prompt
	}
	s.lastPrompt = prompt
	if p := strings.TrimSpace(displayPrompt); p != "" {
		if len(s.promptHistory) == 0 || s.promptHistory[len(s.promptHistory)-1] != p {
			s.promptHistory = append(s.promptHistory, p)
			if len(s.promptHistory) > 100 {
				s.promptHistory = append([]string(nil), s.promptHistory[len(s.promptHistory)-100:]...)
			}
		}
		s.historyIdx = -1
		s.historySavedDraft = ""
	}
	s.LastError.Set(nil)
	if u := s.Usage.Peek(); u.BudgetWarning {
		u.BudgetWarning = false
		s.Usage.Set(u)
	}
	s.nextSeq++
	uid := fmt.Sprintf("user-%d", s.nextSeq)
	userTurn := agent.NewTurnModel(uid, true, displayPrompt)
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
	s.mu.Unlock()
	s.notifyAttention()
	return asstTurn
}

func isEmptyPlaceholderAssistantTurnLocked(id string, tm *agent.TurnModel) bool {
	if tm == nil || tm.Mine || !strings.HasPrefix(id, "asst-") || tm.Done.Peek() {
		return false
	}
	return tm.Text.Peek() == "" &&
		tm.Thinking.Peek() == "" &&
		len(tm.Activities.Peek()) == 0 &&
		tm.Error.Peek() == "" &&
		tm.Approval.Peek() == nil
}

func (s *ChatStore) rekeyTurnLocked(oldID, newID string) *agent.TurnModel {
	if oldID == "" || newID == "" || oldID == newID {
		return s.turns[newID]
	}
	tm, ok := s.turns[oldID]
	if !ok || tm == nil {
		return nil
	}
	if existing, dup := s.turns[newID]; dup && existing != nil {
		return existing
	}
	delete(s.turns, oldID)
	tm.ID = newID
	s.turns[newID] = tm
	for i := len(s.turnOrd) - 1; i >= 0; i-- {
		if s.turnOrd[i] == oldID {
			s.turnOrd[i] = newID
			break
		}
	}
	if ext, hasExt := s.turnExt[oldID]; hasExt {
		delete(s.turnExt, oldID)
		s.turnExt[newID] = ext
	} else {
		s.ensureTurnExtLocked(newID)
	}
	s.syncTurnsLocked()
	return tm
}

// rekeyPlaceholderTurn ensures a placeholder asst-* turn created by BeginUserTurn
// is aligned with the backend TurnID even if finishTurn runs before EventTurnStarted.
func (s *ChatStore) rekeyPlaceholderTurn(asst *agent.TurnModel, backendTurnID string) string {
	if s == nil || asst == nil {
		return strings.TrimSpace(backendTurnID)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	curID := asst.ID
	target := strings.TrimSpace(backendTurnID)
	if target == "" || curID == target {
		return curID
	}
	if strings.HasPrefix(curID, "asst-") {
		if s.turns[curID] == asst {
			if _, exists := s.turns[target]; !exists {
				s.rekeyTurnLocked(curID, target)
				return target
			}
		}
	}
	return curID
}

func (s *ChatStore) ensureAssistantTurnLocked(turnID string) *agent.TurnModel {
	if turnID == "" {
		turnID = "turn-active"
	}
	if tm, ok := s.turns[turnID]; ok {
		s.ensureTurnExtLocked(turnID)
		return tm
	}
	if n := len(s.turnOrd); n > 0 {
		lastID := s.turnOrd[n-1]
		if isEmptyPlaceholderAssistantTurnLocked(lastID, s.turns[lastID]) {
			if reused := s.rekeyTurnLocked(lastID, turnID); reused != nil {
				return reused
			}
		}
	}
	tm := agent.NewTurnModel(turnID, false, "")
	s.turns[turnID] = tm
	s.turnOrd = append(s.turnOrd, turnID)
	s.ensureTurnExtLocked(turnID)
	s.syncTurnsLocked()
	return tm
}

func (s *ChatStore) setPrecedingUserEntryIDLocked(asstTurnID, userEntryID string) {
	if strings.TrimSpace(userEntryID) == "" {
		return
	}
	idx := -1
	for i := len(s.turnOrd) - 1; i >= 0; i-- {
		if s.turnOrd[i] == asstTurnID {
			idx = i
			break
		}
	}
	if idx < 0 {
		idx = len(s.turnOrd)
	}
	for i := idx - 1; i >= 0; i-- {
		id := s.turnOrd[i]
		if tm := s.turns[id]; tm != nil && tm.Mine {
			setTurnEntryIDLocked(s.ensureTurnExtLocked(id), userEntryID)
			return
		}
	}
}

func (s *ChatStore) clearRetryStatusLocked() {
	if s.GlobalStatus == nil {
		return
	}
	if strings.HasPrefix(strings.TrimSpace(s.GlobalStatus.Peek()), "连接波动") {
		s.GlobalStatus.Set("")
	}
}

func (s *ChatStore) syncTurnsLocked() {
	list := make([]*agent.TurnModel, 0, len(s.turnOrd))
	for _, id := range s.turnOrd {
		list = append(list, s.turns[id])
	}
	setStoreSignalFunc(s, &s.Turns, list)
}

func eventCallKey(ev control.HarnessEvent) string {
	if k := strings.TrimSpace(ev.ToolCallID); k != "" {
		return k
	}
	return strings.TrimSpace(ev.CallID)
}

// ApplyEvent projects one control.HarnessEvent into the reactive UI Signals.
// Handles ALL events including SubagentProgress, ContextCompacted, Retry,
// SteeringDrained, TurnCancelled, and Error, matching parallel tool calls by ID.
func (s *ChatStore) ApplyEvent(ev control.HarnessEvent) {
	var needAttention bool
	defer func() {
		if needAttention {
			s.notifyAttention()
		}
	}()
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
	if ev.Kind == control.EventContextUsage {
		if ev.ContextTokens > 0 && s.ActiveContextTokens != nil {
			s.ActiveContextTokens.Set(ev.ContextTokens)
		}
		return
	}
	if ev.Kind == control.EventContextCompacted {
		s.applyContextCompactedLocked(ev)
		return
	}
	if ev.Kind == control.EventSteeringDrained {
		if s.PendingSteerings != nil && len(s.PendingSteerings.Peek()) > 0 {
			s.PendingSteerings.Set(nil)
		}
		return
	}
	if ev.Kind == control.EventRetry {
		sec := int(math.Ceil(float64(ev.RetryWaitMs) / 1000.0))
		if sec < 1 {
			sec = 1
		}
		if ev.RetryMax > 0 && ev.RetryAttempt > 0 {
			s.GlobalStatus.Set(fmt.Sprintf("连接波动，%d 秒后重试 (%d/%d)…", sec, ev.RetryAttempt, ev.RetryMax))
		} else {
			s.GlobalStatus.Set(fmt.Sprintf("连接波动，%d 秒后重试…", sec))
		}
		return
	}
	if ev.Kind == control.EventApprovalResolved {
		s.clearApprovalLocked(ev.InterruptID)
		needAttention = true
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
		((ev.Kind == control.EventError || ev.Kind == control.EventTurnCancelled || ev.Kind == control.EventTurnCompleted) && turnID == "") {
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
		if !tm.Done.Peek() {
			s.Streaming.Set(true)
			if tm.Status.Peek() == agent.StatusWaiting {
				tm.Status.Set(agent.StatusRunning)
			}
		}
		setTurnEntryIDLocked(ext, ev.EntryID)
		s.setPrecedingUserEntryIDLocked(tm.ID, ev.UserEntryID)
		needAttention = true

	case control.EventTextDelta:
		s.clearRetryStatusLocked()
		if ext.ThinkingMs.Peek() == 0 && strings.TrimSpace(tm.Thinking.Peek()) != "" && !ext.StartedAt.IsZero() {
			ext.ThinkingMs.Set(time.Since(ext.StartedAt).Milliseconds())
		}
		tm.Text.Set(tm.Text.Peek() + ev.Text)

	case control.EventThinkingDelta:
		s.clearRetryStatusLocked()
		tm.Thinking.Set(tm.Thinking.Peek() + ev.Text)

	case control.EventToolStarted:
		callKey := eventCallKey(ev)
		// Sub-turn intermediate narration folding (Alma/Tern): if prose was streamed
		// right before a tool call, fold it into WorkFold / PreToolNarrations and
		// clear tm.Text so the main bubble keeps only the clean final answer.
		if preamble := strings.TrimSpace(tm.Text.Peek()); preamble != "" {
			foldPreToolNarrationLocked(tm, ext, preamble)
			tm.Text.Set("")
		}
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
		metaTargetExt := ext
		metaTargetLen := len(acts)

		// Exact ToolCallID / CallID matching on current turn first (prevents parallel read collision!).
		if callKey != "" {
			for i := len(acts) - 1; i >= 0; i-- {
				if acts[i].ID == callKey {
					s.updateActivityFromEvent(&acts[i], ev)
					updated = true
					break
				}
			}
			if updated {
				tm.Activities.Set(acts)
			}
		}
		// Cross-turn CallID matching: when an approval-paused tool resumes under
		// a brand-new turnID (e.g. ForceApproval vivarium.attrition), update the
		// original ActivityItem on the paused turn so its trace dot flips from
		// hollow gray running/waiting to green checkmark ✓ instead of staying stuck!
		if !updated && callKey != "" {
			for ti := len(s.turnOrd) - 1; ti >= 0; ti-- {
				prevID := s.turnOrd[ti]
				if prevID == tm.ID {
					continue
				}
				prevTurn := s.turns[prevID]
				if prevTurn == nil || prevTurn.Mine {
					continue
				}
				prevActs := append([]agent.ActivityItem(nil), prevTurn.Activities.Peek()...)
				for j := len(prevActs) - 1; j >= 0; j-- {
					if prevActs[j].ID == callKey {
						s.updateActivityFromEvent(&prevActs[j], ev)
						prevTurn.Activities.Set(prevActs)
						metaTargetExt = s.ensureTurnExtLocked(prevTurn.ID)
						metaTargetLen = len(prevActs)
						updated = true
						break
					}
				}
				if updated {
					break
				}
			}
		}
		// Fallback to ToolName matching only when no CallID was provided.
		if !updated && callKey == "" {
			for i := len(acts) - 1; i >= 0; i-- {
				if acts[i].ToolName == ev.ToolName && (acts[i].Status == agent.StatusRunning || acts[i].Status == agent.StatusWaiting) {
					s.updateActivityFromEvent(&acts[i], ev)
					tm.Activities.Set(acts)
					updated = true
					break
				}
			}
		}
		if !updated && callKey == "" {
			for ti := len(s.turnOrd) - 1; ti >= 0; ti-- {
				prevID := s.turnOrd[ti]
				if prevID == tm.ID {
					continue
				}
				prevTurn := s.turns[prevID]
				if prevTurn == nil || prevTurn.Mine {
					continue
				}
				prevActs := append([]agent.ActivityItem(nil), prevTurn.Activities.Peek()...)
				for j := len(prevActs) - 1; j >= 0; j-- {
					if prevActs[j].ToolName == ev.ToolName && (prevActs[j].Status == agent.StatusRunning || prevActs[j].Status == agent.StatusWaiting) {
						s.updateActivityFromEvent(&prevActs[j], ev)
						prevTurn.Activities.Set(prevActs)
						metaTargetExt = s.ensureTurnExtLocked(prevTurn.ID)
						metaTargetLen = len(prevActs)
						updated = true
						break
					}
				}
				if updated {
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
			tm.Activities.Set(acts)
			metaTargetLen = len(acts)
		}

		metaKey := callKey
		if metaKey == "" {
			metaKey = fmt.Sprintf("%s-%d", ev.ToolName, metaTargetLen)
		}
		meta := ToolCallMeta{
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
		metaTargetExt.ToolMeta[metaKey] = meta
		if metaTargetExt != ext {
			ext.ToolMeta[metaKey] = meta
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
				if next, changed := mergeDeduplicatedMediaArtifacts(ext.Artifacts.Peek(), newArts); changed {
					ext.Artifacts.Set(next)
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
		rawText := strings.TrimSpace(ev.Text)
		rawStep := strings.TrimSpace(ev.StepLabel)
		done := ev.Done || ev.Cancelled || ev.IsError ||
			strings.Contains(rawText, "完成") ||
			strings.Contains(strings.ToLower(rawText), "done") ||
			strings.Contains(strings.ToLower(rawText), "completed")
		text := formatSubagentStepZH(rawText, ev.ToolName)
		if text == "" {
			text = formatSubagentStepZH(rawStep, ev.ToolName)
		}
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
		} else if ev.Cancelled && (text == "" || strings.EqualFold(rawText, "cancelled") || strings.EqualFold(rawText, "canceled")) {
			text = "已停止"
		}
		replaced := false
		for i := range subs {
			if subs[i].AgentID == aid {
				if strings.TrimSpace(ev.TaskTitle) != "" {
					subs[i].TaskTitle = strings.TrimSpace(ev.TaskTitle)
				}
				if text != "" {
					subs[i].Text = text
				}
				subs[i].UpdatedAt = time.Now()
				subs[i].Done = done
				subs[i].Cancelled = ev.Cancelled
				subs[i].IsError = ev.IsError
				replaced = true
				break
			}
		}
		if !replaced {
			subs = append(subs, SubagentStatus{
				AgentID:      aid,
				ParentTurnID: ev.ParentTurnID,
				TaskTitle:    strings.TrimSpace(ev.TaskTitle),
				Text:         text,
				UpdatedAt:    time.Now(),
				Done:         done,
				Cancelled:    ev.Cancelled,
				IsError:      ev.IsError,
			})
		}
		ext.Subagents.Set(subs)
		s.applySubagentRunLocked(aid, ev, done)
		needAttention = true

	case control.EventApprovalRequired:
		if ev.InterruptID != "" && s.IsApprovalResolved(ev.InterruptID) {
			return
		}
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
		// Mark any running activity awaiting this approval as StatusWaiting so
		// it visually reflects pending confirmation until EventToolResult arrives.
		if curActs := tm.Activities.Peek(); len(curActs) > 0 {
			updatedAct := false
			nextActs := append([]agent.ActivityItem(nil), curActs...)
			for i := len(nextActs) - 1; i >= 0; i-- {
				if nextActs[i].Status == agent.StatusRunning && (ev.ToolName == "" || nextActs[i].ToolName == ev.ToolName) {
					nextActs[i].Status = agent.StatusWaiting
					updatedAct = true
					break
				}
			}
			if updatedAct {
				tm.Activities.Set(nextActs)
			}
		}
		tm.Status.Set(agent.StatusWaiting)
		tm.Done.Set(true)
		s.Streaming.Set(false)
		needAttention = true

	case control.EventBudgetWarning:
		u := s.Usage.Peek()
		u.BudgetWarning = true
		s.Usage.Set(u)

	case control.EventDoomLoopTriggered:
		_, headline, _ := humanizeRuntimeError("DOOM_LOOP", ev.Error)
		tm.Error.Set(headline)
		ext.softDoomError = true
		s.setLastErrorLocked("DOOM_LOOP", ev.Error)

	case control.EventError:
		s.clearRetryStatusLocked()
		msg := ev.Error
		if msg == "" {
			msg = ev.Text
		}
		if msg == "" {
			msg = "请求发生未知错误"
		}
		_, headline, _ := humanizeRuntimeError("ERROR", msg)
		tm.Error.Set(headline)
		ext.softDoomError = false
		tm.Status.Set(agent.StatusFailed)
		tm.Done.Set(true)
		s.Streaming.Set(false)
		if s.PendingSteerings != nil && len(s.PendingSteerings.Peek()) > 0 {
			s.PendingSteerings.Set(nil)
		}
		s.setLastErrorLocked("ERROR", msg)
		needAttention = true

	case control.EventTurnCancelled:
		s.clearRetryStatusLocked()
		setTurnEntryIDLocked(ext, ev.EntryID)
		s.setPrecedingUserEntryIDLocked(tm.ID, ev.UserEntryID)
		promoteLastFoldedNarrationLocked(tm, ext)
		ext.Cancelled.Set(true)
		ext.FinishedAt = time.Now()
		tm.Status.Set(agent.StatusCancelled)
		tm.Done.Set(true)
		s.Streaming.Set(false)
		if s.PendingSteerings != nil && len(s.PendingSteerings.Peek()) > 0 {
			s.PendingSteerings.Set(nil)
		}
		needAttention = true

	case control.EventTurnCompleted:
		s.clearRetryStatusLocked()
		s.clearApprovalLocked("")
		setTurnEntryIDLocked(ext, ev.EntryID)
		s.setPrecedingUserEntryIDLocked(tm.ID, ev.UserEntryID)
		promoteLastFoldedNarrationLocked(tm, ext)
		// Settle any lingering running/waiting activity dot on this completed turn.
		if curActs := tm.Activities.Peek(); len(curActs) > 0 {
			settled := false
			nextActs := append([]agent.ActivityItem(nil), curActs...)
			for i := range nextActs {
				if nextActs[i].Status == agent.StatusRunning || nextActs[i].Status == agent.StatusWaiting {
					nextActs[i].Status = agent.StatusCompleted
					settled = true
				}
			}
			if settled {
				tm.Activities.Set(nextActs)
			}
		}
		// If a turn completed cleanly with an honest assistant reply after a
		// transient doom-loop / validation breaker wrap-up, clear the red banner.
		if strings.TrimSpace(tm.Text.Peek()) != "" {
			if ext.softDoomError {
				tm.Error.Set("")
				ext.softDoomError = false
			}
			if le := s.LastError.Peek(); le != nil && (le.Code == "DOOM_LOOP" || le.Code == "已暂停重复尝试") {
				s.LastError.Set(nil)
			}
		}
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
		if s.ActiveContextTokens != nil {
			if ev.ContextTokens > 0 {
				s.ActiveContextTokens.Set(ev.ContextTokens)
			} else if ev.InputTokens+ev.OutputTokens > 0 {
				s.ActiveContextTokens.Set(ev.InputTokens + ev.OutputTokens)
			}
		}
		if ev.InputTokens > 0 || ev.OutputTokens > 0 || ev.CostUSD > 0 || ev.FirstTokenMs > 0 || ev.DurationMs > 0 || ev.CachedTokens > 0 || ev.CacheWriteTokens > 0 || ev.ContextTokens > 0 {
			durMs := ev.DurationMs
			if durMs <= 0 && !ext.StartedAt.IsZero() {
				durMs = time.Since(ext.StartedAt).Milliseconds()
			}
			tel := TurnTelemetry{
				ModelID:          s.SelectedModel.Peek(),
				InputTokens:      ev.InputTokens,
				OutputTokens:     ev.OutputTokens,
				CacheReadTokens:  ev.CachedTokens,
				CacheWriteTokens: ev.CacheWriteTokens,
				ContextTokens:    ev.ContextTokens,
				CostUSD:          ev.CostUSD,
				FirstTokenMs:     ev.FirstTokenMs,
				DurationMs:       durMs,
			}
			if tel.OutputTokens > 0 {
				genMs := tel.DurationMs - tel.FirstTokenMs
				if genMs <= 0 {
					genMs = tel.DurationMs
				}
				if genMs > 0 {
					tel.TPS = float64(tel.OutputTokens) / (float64(genMs) / 1000.0)
				}
			}
			if ext.Telemetry != nil {
				ext.Telemetry.Set(tel)
			}
			if !ext.usageRecorded && (tel.InputTokens > 0 || tel.OutputTokens > 0 || tel.CostUSD > 0 || tel.CacheReadTokens > 0 || tel.CacheWriteTokens > 0) {
				if s.recordedUsageTurns == nil {
					s.recordedUsageTurns = make(map[string]bool)
				}
				if ev.TurnID == "" || !s.recordedUsageTurns[ev.TurnID] {
					ext.usageRecorded = true
					s.recordedUsageTurns[tm.ID] = true
					if ev.TurnID != "" {
						s.recordedUsageTurns[ev.TurnID] = true
					}
					u := s.Usage.Peek()
					u.InputTokens += tel.InputTokens
					u.CachedTokens += tel.CacheReadTokens
					u.OutputTokens += tel.OutputTokens
					u.EstimatedCostUSD += tel.CostUSD
					s.Usage.Set(u)
					if s.CacheWriteTokens != nil && tel.CacheWriteTokens > 0 {
						s.CacheWriteTokens.Set(s.CacheWriteTokens.Peek() + tel.CacheWriteTokens)
					}
				}
			}
		}
		needAttention = true
	}
}

func (s *ChatStore) applySubagentRunLocked(aid string, ev control.HarnessEvent, done bool) {
	if s.Subagents == nil {
		return
	}
	runs := append([]SubagentRun(nil), s.Subagents.Peek()...)
	idx := -1
	for i := range runs {
		if runs[i].AgentID == aid {
			idx = i
			break
		}
	}
	now := time.Now()
	var run SubagentRun
	if idx >= 0 {
		run = runs[idx]
	} else {
		run = SubagentRun{
			AgentID:      aid,
			ParentTurnID: ev.ParentTurnID,
			StartedAt:    now,
		}
	}
	if strings.TrimSpace(ev.TaskTitle) != "" {
		run.TaskTitle = strings.TrimSpace(ev.TaskTitle)
	}
	if strings.TrimSpace(ev.StepLabel) != "" {
		run.StepLabel = formatSubagentStepZH(ev.StepLabel, ev.ToolName)
	} else if strings.TrimSpace(ev.Text) != "" && ev.DeltaText == "" {
		run.StepLabel = formatSubagentStepZH(ev.Text, ev.ToolName)
	}
	if ev.DeltaReasoning != "" {
		run.Thinking += ev.DeltaReasoning
	}
	if ev.DeltaText != "" {
		run.Text += ev.DeltaText
	} else if done && !ev.IsError && !ev.Cancelled && strings.TrimSpace(ev.Text) != "" && run.Text == "" {
		trimmed := strings.TrimSpace(ev.Text)
		low := strings.ToLower(trimmed)
		if low != "completed" && low != "done" {
			run.Text = trimmed
		}
	}
	if ev.ToolStepsUsed > run.ToolStepsUsed {
		run.ToolStepsUsed = ev.ToolStepsUsed
	}
	if ev.InputTokens > run.InputTokens {
		run.InputTokens = ev.InputTokens
	}
	if ev.OutputTokens > run.OutputTokens {
		run.OutputTokens = ev.OutputTokens
	}
	if ev.ElapsedMs > run.ElapsedMs {
		run.ElapsedMs = ev.ElapsedMs
	} else if !run.StartedAt.IsZero() {
		run.ElapsedMs = now.Sub(run.StartedAt).Milliseconds()
	}
	if tn := strings.TrimSpace(ev.ToolName); tn != "" {
		lbl := humanToolLabelZH(tn, false)
		if ev.ToolOutput != "" || ev.IsError {
			st := "done"
			if ev.IsError {
				st = "error"
			}
			updated := false
			for j := len(run.Tools) - 1; j >= 0; j-- {
				if run.Tools[j].ToolName == tn && run.Tools[j].Status == "running" {
					run.Tools[j].Status = st
					run.Tools[j].Output = ev.ToolOutput
					updated = true
					break
				}
			}
			if !updated {
				run.Tools = append(run.Tools, SubagentToolStep{
					ToolName: tn,
					Label:    lbl,
					Status:   st,
					Output:   ev.ToolOutput,
				})
			}
		} else {
			run.Tools = append(run.Tools, SubagentToolStep{
				ToolName: tn,
				Label:    lbl,
				Status:   "running",
			})
		}
	}
	run.UpdatedAt = now
	run.Done = done
	run.Cancelled = ev.Cancelled
	run.IsError = ev.IsError
	run.TranscriptLoaded = true
	if ev.Error != "" {
		run.Error = ev.Error
	}
	if done {
		if run.Cancelled {
			run.StepLabel = "已停止"
		} else if run.IsError {
			run.StepLabel = "执行失败"
		} else if run.StepLabel == "" {
			run.StepLabel = "已完成"
		}
	}
	if idx >= 0 {
		runs[idx] = run
	} else {
		runs = append(runs, run)
	}
	s.Subagents.Set(runs)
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
	case "gallery.import":
		return "导入图片至图库"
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
	case "vault.import_asset":
		return "导入数据/附件至实验库"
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
	badge, headline, details := humanizeRuntimeError(code, trimmed)
	s.LastError.Set(&UIError{
		Code:        badge,
		Headline:    headline,
		Details:     details,
		RetryPrompt: s.lastPrompt,
		Timestamp:   time.Now(),
	})
	s.ErrorExpanded.Set(false)
}

func containsCJK(s string) bool {
	for _, r := range s {
		if r >= 0x4E00 && r <= 0x9FFF {
			return true
		}
	}
	return false
}

func containsEngineeringJargon(msg string) bool {
	low := strings.ToLower(strings.TrimSpace(msg))
	if low == "" {
		return false
	}
	for _, tok := range []string{
		"doom_loop",
		"doom loop",
		"repeated_validation_error",
		"failed argument validation",
		"stop guessing parameters",
		"invalid_args",
		"invalid_asterml",
		"unknown_tool",
		"stale_hash",
		"mode_lab_write_shield",
		"locked_recorded_data",
		"pinned_wells_locked",
		"unsaved_draft",
		"runaway_tool_args",
		"reasoning_loop",
		"session_grant_forbidden",
		"interrupt_mismatch",
		"no_pending_approval",
		"invalid_filter",
		"workspace_unavailable",
		"tool_error",
		"circuit breaker",
		"re-check the exact tool schema",
		"| hint:",
	} {
		if strings.Contains(low, tok) {
			return true
		}
	}
	return false
}

// humanErrorBadgeLabelZH translates internal error codes into calm, researcher-facing
// Chinese pill labels (zero raw DOOM_LOOP / HTTP_500 / INVALID_ARGS tokens).
func humanErrorBadgeLabelZH(code string) string {
	trimmed := strings.TrimSpace(code)
	if trimmed == "" {
		return "执行异常"
	}
	if containsCJK(trimmed) {
		return trimmed
	}
	switch strings.ToUpper(trimmed) {
	case "DOOM_LOOP", "REPEATED_VALIDATION_ERROR":
		return "已暂停重复尝试"
	case "INVALID_ARGS", "VALIDATION":
		return "参数需调整"
	case "AUTH", "HTTP_401", "HTTP_403":
		return "认证异常"
	case "HTTP_429", "RATE_LIMIT":
		return "请求限流"
	case "HTTP_500", "HTTP_502", "HTTP_503", "HTTP_504":
		return "服务异常"
	case "SESSION":
		return "会话提示"
	case "COMPACT":
		return "精简失败"
	case "HANDOFF":
		return "交接失败"
	case "CLEAR":
		return "清空失败"
	case "RENAME", "DELETE":
		return "操作失败"
	case "ERROR", "ERR":
		return "执行异常"
	default:
		return "执行异常"
	}
}

// humanizeRuntimeError converts raw runtime/tool/circuit-breaker error codes and
// messages into calm, concise Chinese researcher language without leaking internal
// codes (DOOM_LOOP, repeated_validation_error, INVALID_ARGS, English stack hints).
func humanizeRuntimeError(code, msg string) (badgeLabel, headline, details string) {
	trimmed := strings.TrimSpace(msg)
	upperCode := strings.ToUpper(strings.TrimSpace(code))
	low := strings.ToLower(trimmed)

	switch {
	case upperCode == "DOOM_LOOP" ||
		strings.Contains(low, "repeated_validation_error") ||
		strings.Contains(low, "failed argument validation") ||
		strings.Contains(low, "stop guessing parameters") ||
		strings.Contains(low, "doom loop") ||
		strings.Contains(low, "doom_loop"):
		return "已暂停重复尝试", "工具参数连续未匹配，已停止自动重试；请补充说明或重试", ""

	case strings.Contains(low, "runaway_tool_args") ||
		strings.Contains(low, "reasoning_loop") ||
		strings.Contains(low, "repetitive loop"):
		return "已暂停重复尝试", "检测到重复生成循环，已自动中止；请简化指令或重试", ""

	case upperCode == "INVALID_ARGS" || strings.Contains(low, "invalid_args"):
		return "参数需调整", "部分工具参数格式未匹配，请补充具体条件后重试", ""

	case strings.Contains(low, "mode_lab_write_shield"):
		return "只读保护", "当前处于实验执行模式，方案文档已锁定只读", ""

	case strings.Contains(low, "locked_recorded_data"):
		return "记录已锁定", "已记录的实验数据受完整性保护，无法直接覆盖", ""

	case strings.Contains(low, "pinned_wells_locked"):
		return "孔位已锁定", "已锁定的孔位分组不可被自动覆盖，请先确认后再修改", ""

	case strings.Contains(low, "unsaved_draft"):
		return "未保存草稿", "当前文档有未保存修改，请先保存后再继续操作", ""

	case strings.Contains(low, "stale_hash") || strings.Contains(low, "invalid_asterml"):
		return "文档已更新", "文档内容已发生变化或格式待校正，已取消本次写入；请重试", ""

	case strings.Contains(low, "unknown_tool") || strings.Contains(low, "unknown tool"):
		return "操作受限", "当前操作暂不支持，请换一种表达或直接指定目标", ""

	case strings.Contains(low, "watchdog") || strings.Contains(low, "deadline exceeded"):
		return "响应超时", "模型响应超时，请稍后重试或切换模型", ""
	}

	badgeLabel = humanErrorBadgeLabelZH(code)
	if trimmed == "" {
		return badgeLabel, "请求执行未完成，请稍后重试", ""
	}

	clean := trimmed
	if idx := strings.Index(strings.ToLower(clean), "| hint:"); idx >= 0 {
		clean = strings.TrimSpace(clean[:idx])
	}
	if strings.HasPrefix(clean, "[") {
		if end := strings.IndexByte(clean, ']'); end > 1 && end < 40 {
			tag := clean[1:end]
			if !containsCJK(tag) {
				clean = strings.TrimSpace(clean[end+1:])
			}
		}
	}
	if clean == "" || containsEngineeringJargon(clean) {
		return badgeLabel, "操作执行未完成，请补充说明或重试", ""
	}

	headline = clean
	if idx := strings.IndexByte(clean, '\n'); idx >= 0 {
		headline = strings.TrimSpace(clean[:idx])
		details = clean
	} else if len([]rune(clean)) > 80 {
		headline = string([]rune(clean)[:79]) + "…"
		details = clean
	}
	return badgeLabel, headline, details
}

func humanizeTurnErrorText(code, msg string) string {
	if strings.TrimSpace(msg) == "" {
		return ""
	}
	_, headline, _ := humanizeRuntimeError(code, msg)
	return headline
}

func humanizeToolErrorZH(msg string) string {
	if strings.TrimSpace(msg) == "" {
		return ""
	}
	_, headline, _ := humanizeRuntimeError("", msg)
	return headline
}

func truncateRunesUI(s string, maxRunes int) string {
	r := []rune(s)
	if maxRunes <= 0 || len(r) <= maxRunes {
		return s
	}
	if maxRunes == 1 {
		return string(r[:1])
	}
	return string(r[:maxRunes-1]) + "…"
}

func normalizedArtifactKeys(a chatfence.MediaArtifact) (primary string, secondary string) {
	norm := func(p string) string {
		t := strings.TrimSpace(p)
		if t == "" {
			return ""
		}
		t = strings.ReplaceAll(t, "\\", "/")
		t = strings.TrimPrefix(t, "./")
		return strings.ToLower(t)
	}
	p := norm(a.Path)
	r := norm(a.RelPath)
	if p != "" {
		return p, r
	}
	return r, ""
}

// mergeDeduplicatedMediaArtifacts merges incoming media artifacts into existing
// deduplicated by normalized Path / RelPath, with latest wins so retrying eval
// to overwrite the same figure/CSV updates in place without duplicate cards.
func mergeDeduplicatedMediaArtifacts(existing, incoming []chatfence.MediaArtifact) ([]chatfence.MediaArtifact, bool) {
	if len(incoming) == 0 {
		return existing, false
	}
	out := append([]chatfence.MediaArtifact(nil), existing...)
	indexByKey := make(map[string]int, len(out)*2)
	for i, a := range out {
		k1, k2 := normalizedArtifactKeys(a)
		if k1 != "" {
			indexByKey[k1] = i
		}
		if k2 != "" {
			indexByKey[k2] = i
		}
	}
	changed := false
	for _, a := range incoming {
		k1, k2 := normalizedArtifactKeys(a)
		if k1 == "" && k2 == "" {
			continue
		}
		matchIdx := -1
		if k1 != "" {
			if idx, ok := indexByKey[k1]; ok {
				matchIdx = idx
			}
		}
		if matchIdx < 0 && k2 != "" {
			if idx, ok := indexByKey[k2]; ok {
				matchIdx = idx
			}
		}
		if matchIdx >= 0 {
			if out[matchIdx] != a {
				out[matchIdx] = a
				changed = true
			}
			if k1 != "" {
				indexByKey[k1] = matchIdx
			}
			if k2 != "" {
				indexByKey[k2] = matchIdx
			}
			continue
		}
		idx := len(out)
		out = append(out, a)
		if k1 != "" {
			indexByKey[k1] = idx
		}
		if k2 != "" {
			indexByKey[k2] = idx
		}
		changed = true
	}
	return out, changed
}

func foldPreToolNarrationLocked(tm *agent.TurnModel, ext *TurnExt, preamble string) {
	foldPreToolNarration(tm, ext, preamble, false)
}

func foldPreToolNarrationInitLocked(tm *agent.TurnModel, ext *TurnExt, preamble string) {
	foldPreToolNarration(tm, ext, preamble, true)
}

func foldPreToolNarration(tm *agent.TurnModel, ext *TurnExt, preamble string, fresh bool) {
	if tm == nil {
		return
	}
	preamble = strings.TrimSpace(preamble)
	if preamble == "" {
		return
	}
	if ext != nil && ext.PreToolNarrations != nil {
		curN := append([]string(nil), ext.PreToolNarrations.Peek()...)
		curN = append(curN, preamble)
		if fresh {
			ext.PreToolNarrations = ui.NewSignalFunc(curN, nil)
		} else {
			ext.PreToolNarrations.Set(curN)
		}
	}
	acts := append([]agent.ActivityItem(nil), tm.Activities.Peek()...)
	acts = append(acts, agent.ActivityItem{
		ID:       fmt.Sprintf("narr-%d", len(acts)+1),
		ToolName: "narration",
		Action:   "过程说明",
		Detail:   truncateRunesUI(strings.ReplaceAll(preamble, "\n", " "), 64),
		Output:   preamble,
		Status:   agent.StatusCompleted,
	})
	if fresh {
		tm.Activities = ui.NewSignalFunc(acts, nil)
	} else {
		tm.Activities.Set(acts)
	}
}

// promoteLastFoldedNarrationLocked restores the last folded pre-tool narration
// back into tm.Text whenever a tool-calling turn finishes (or cancels) with
// empty visible final text, so replies, quiet turn actions, and Markdown export
// are never silently hidden inside a collapsed WorkFold.
func promoteLastFoldedNarrationLocked(tm *agent.TurnModel, ext *TurnExt) {
	promoteLastFoldedNarration(tm, ext, false)
}

func promoteLastFoldedNarrationInitLocked(tm *agent.TurnModel, ext *TurnExt) {
	promoteLastFoldedNarration(tm, ext, true)
}

func promoteLastFoldedNarration(tm *agent.TurnModel, ext *TurnExt, fresh bool) {
	if tm == nil || strings.TrimSpace(tm.Text.Peek()) != "" {
		return
	}
	promoted := ""
	if ext != nil && ext.PreToolNarrations != nil {
		curN := append([]string(nil), ext.PreToolNarrations.Peek()...)
		for i := len(curN) - 1; i >= 0; i-- {
			if cand := strings.TrimSpace(curN[i]); cand != "" {
				promoted = cand
				curN = append(curN[:i], curN[i+1:]...)
				if fresh {
					ext.PreToolNarrations = ui.NewSignalFunc(curN, nil)
				} else {
					ext.PreToolNarrations.Set(curN)
				}
				break
			}
		}
	}
	acts := append([]agent.ActivityItem(nil), tm.Activities.Peek()...)
	removedAct := false
	for i := len(acts) - 1; i >= 0; i-- {
		if acts[i].ToolName != "narration" {
			continue
		}
		if promoted == "" {
			if cand := strings.TrimSpace(acts[i].Output); cand != "" {
				promoted = cand
			} else if cand := strings.TrimSpace(acts[i].Detail); cand != "" {
				promoted = cand
			}
		}
		acts = append(acts[:i], acts[i+1:]...)
		removedAct = true
		break
	}
	if removedAct {
		if fresh {
			tm.Activities = ui.NewSignalFunc(acts, nil)
		} else {
			tm.Activities.Set(acts)
		}
	}
	if promoted != "" {
		if fresh {
			tm.Text = ui.NewSignal(promoted)
		} else {
			tm.Text.Set(promoted)
		}
	}
}

func (s *ChatStore) applyContextCompactedLocked(ev control.HarnessEvent) {
	if s.ActiveContextTokens != nil {
		s.ActiveContextTokens.Set(estimateCompactionTokens(ev.Text, ev.OutputTokens))
	}
	if u := s.Usage.Peek(); u.BudgetWarning {
		u.BudgetWarning = false
		s.Usage.Set(u)
	}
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
	s.setLastCompactionTurnID(tm.ID)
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
			RenderInteractiveSceneCard(components.Tokens(), cardState, s.safeSceneInsertFn())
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
		if !s.CanInsertIntoActiveNote() {
			return asternous.ACIResponse{}, fmt.Errorf("当前页为只读文件，请先切换到实验笔记再插入")
		}
		if s.OnCommitDraftWidget == nil {
			return asternous.ACIResponse{}, fmt.Errorf("draft commit handler not configured")
		}
		return s.OnCommitDraftWidget(draftID)
	}
	card.OnCopy = func(_ string) {
		if s.GlobalStatus != nil {
			s.GlobalStatus.Set("已复制方案结果到剪贴板")
		}
	}
	card.OnAskAI = func() {
		cur := card.Widget.Peek()
		title := ""
		if cur != nil {
			title = strings.TrimSpace(stripDraftDebugTags(cur.Title, false))
		}
		if title == "" {
			title = "该草稿方案"
		}
		s.SetComposerDraft("请帮我修改「" + title + "」：")
		if s.GlobalStatus != nil {
			s.GlobalStatus.Set("已填入修改草稿，可补充要求后发送")
		}
	}
	card.OnDocIRAction = func(actionID string, payload map[string]any) {
		act := strings.ToLower(strings.TrimSpace(actionID))
		switch act {
		case "toggle_expand", "view.toggle_expand", "expand", "view.expand", "collapse", "view.collapse":
			return
		case "copy", "copy_summary", "copy_result":
			cur := card.Widget.Peek()
			summary := FormatDraftSummary(card, cur)
			if c := tryCurrentUIContext(); c != nil {
				c.WriteClipboard(summary)
			}
			card.Copied.Set(true)
			if card.OnCopy != nil {
				card.OnCopy(summary)
			}
		case "ask_ai", "edit_with_ai":
			if card.OnAskAI != nil {
				card.OnAskAI()
			}
		case "commit", "apply":
			cur := card.Widget.Peek()
			if cur != nil && card.OnCommit != nil && !cur.Committed {
				resp, err := card.OnCommit(cur.DraftID)
				if err != nil {
					card.ErrMsg.Set(err.Error())
					return
				}
				if !resp.OK {
					if resp.Error != nil && resp.Error.Message != "" {
						card.ErrMsg.Set(resp.Error.Message)
					} else {
						card.ErrMsg.Set("写入文档被拦截，请检查实验状态与参数")
					}
					return
				}
				cp := *cur
				cp.Committed = true
				cp.Status = "committed"
				card.ApplyDraftUpdate(&cp)
				if s.GlobalStatus != nil {
					s.GlobalStatus.Set("已写入当前实验文档")
				}
			}
		default:
			if len(payload) > 0 && card.OnPatch != nil {
				if updated, err := card.OnPatch(card.DraftID, payload); err == nil && updated != nil {
					card.ApplyDraftUpdate(updated)
					if s.GlobalStatus != nil {
						s.GlobalStatus.Set("已更新交互视图")
					}
					return
				}
			}
			if act != "" && s.GlobalStatus != nil {
				s.GlobalStatus.Set("已执行视图操作")
			}
		}
	}
	card.BindDocIRAction()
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
			RenderInteractiveSceneCard(components.Tokens(), cardState, s.safeSceneInsertFn())
		},
	})
}

func (s *ChatStore) safeSceneInsertFn() func(string) {
	if s == nil || (s.OnInsertAsterMLChecked == nil && s.OnInsertAsterML == nil) {
		return nil
	}
	return func(aml string) {
		if s.OnInsertAsterMLChecked != nil {
			_ = s.OnInsertAsterMLChecked(aml)
			return
		}
		if !s.CanInsertIntoActiveNote() {
			return
		}
		if s.OnInsertAsterML != nil {
			s.OnInsertAsterML(aml)
		}
	}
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
