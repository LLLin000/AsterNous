package ui

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/LLLin000/AsterCore/asterviz"
	"github.com/LLLin000/AsterCore/vizui"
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
		acts = append(acts, agent.ActivityItem{
			ID:       id,
			ToolName: ev.ToolName,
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
			item := agent.ActivityItem{
				ID:         id,
				ToolName:   ev.ToolName,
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
		done := strings.Contains(ev.Text, "完成") || strings.Contains(strings.ToLower(ev.Text), "done") || strings.Contains(strings.ToLower(ev.Text), "completed")
		replaced := false
		for i := range subs {
			if subs[i].AgentID == aid {
				subs[i].Text = ev.Text
				subs[i].UpdatedAt = time.Now()
				subs[i].Done = done
				replaced = true
				break
			}
		}
		if !replaced {
			subs = append(subs, SubagentStatus{
				AgentID:      aid,
				ParentTurnID: ev.ParentTurnID,
				Text:         ev.Text,
				UpdatedAt:    time.Now(),
				Done:         done,
			})
		}
		ext.Subagents.Set(subs)

	case control.EventApprovalRequired:
		if s.approvalArmedAt == nil {
			s.approvalArmedAt = make(map[string]time.Time)
		}
		s.approvalArmedAt[ev.InterruptID] = time.Now()
		tm.Approval.Set(&agent.ApprovalSpec{
			InterruptID: ev.InterruptID,
			DiffPreview: ev.DiffPreview,
			ModeLab:     s.ModeLab.Peek() || s.Settings.Peek().ModeLabShield,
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
	if ev.DurationMs > 0 {
		a.DurationMs = ev.DurationMs
	}
	if ev.ToolOutput != "" {
		a.Output = ev.ToolOutput
	}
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
	go func() {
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
	return func() {
		close(done)
		unsub()
	}
}
