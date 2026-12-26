package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/LLLin000/AsterCore/vizui"
	"github.com/LLLin000/AsterCore/vizui/chatfence"
	"github.com/LLLin000/AsterUI/agent"

	asternous "github.com/LLLin000/AsterNous"
	"github.com/LLLin000/AsterNous/pkg/control"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

// NewSession adds a new session entry and switches ActiveSessionID to it.
func (s *ChatStore) NewSession(title, docID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextSeq++
	id := fmt.Sprintf("sess-%d", s.nextSeq)
	if strings.TrimSpace(title) == "" {
		title = fmt.Sprintf("会话 %d", s.nextSeq)
	}
	list := append([]SessionMeta(nil), s.Sessions.Peek()...)
	list = append([]SessionMeta{{
		ID:        id,
		Title:     title,
		DocID:     docID,
		UpdatedAt: time.Now(),
	}}, list...)
	s.Sessions.Set(list)
	s.ActiveSessionID.Set(id)
	s.turns = make(map[string]*agent.TurnModel)
	s.turnExt = make(map[string]*TurnExt)
	s.turnOrd = nil
	s.sceneCards = make(map[string]*vizui.SceneCardState)
	s.draftCards = make(map[string]*DraftWidgetCardState)
	s.Compactions.Set(nil)
	s.LastError.Set(nil)
	s.ActiveBranch.Set("")
	s.syncTurnsLocked()
	return id
}

// SwitchSession changes ActiveSessionID.
func (s *ChatStore) SwitchSession(id string) {
	if strings.TrimSpace(id) == "" {
		return
	}
	s.ActiveSessionID.Set(id)
}

// LoadEntries replaces ChatStore turns, tool metadata, branches, and compaction
// dividers from persisted JSONL SessionEntries returned by LoadHistoryMessages.
func (s *ChatStore) LoadEntries(entries []tx.SessionEntry) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.turns = make(map[string]*agent.TurnModel)
	s.turnExt = make(map[string]*TurnExt)
	s.turnOrd = nil
	s.sceneCards = make(map[string]*vizui.SceneCardState)
	s.draftCards = make(map[string]*DraftWidgetCardState)

	var compactions []CompactionDivider
	var branches []BranchOption
	var lastAsst *agent.TurnModel
	var lastExt *TurnExt

	for _, e := range entries {
		switch e.Kind {
		case "user":
			id := e.ID
			if id == "" {
				s.nextSeq++
				id = fmt.Sprintf("hist-u-%d", s.nextSeq)
			}
			tm := agent.NewTurnModel(id, true, e.Content)
			ext := s.ensureTurnExtLocked(id)
			ext.EntryID = e.ID
			s.turns[id] = tm
			s.turnOrd = append(s.turnOrd, id)
			lastAsst = nil
			lastExt = nil
			if e.Content != "" {
				s.lastPrompt = e.Content
			}

		case "assistant":
			id := e.ID
			if id == "" {
				s.nextSeq++
				id = fmt.Sprintf("hist-a-%d", s.nextSeq)
			}
			tm := agent.NewTurnModel(id, false, e.Content)
			tm.Done.Set(true)
			tm.Status.Set(agent.StatusCompleted)
			tm.Expanded.Set(false)
			if e.Reasoning != "" {
				tm.Thinking.Set(e.Reasoning)
			}
			ext := s.ensureTurnExtLocked(id)
			ext.EntryID = e.ID
			if len(e.ToolCalls) > 0 {
				acts := make([]agent.ActivityItem, 0, len(e.ToolCalls))
				for _, tc := range e.ToolCalls {
					callID := tc.ID
					if callID == "" {
						callID = tc.Name
					}
					acts = append(acts, agent.ActivityItem{
						ID:       callID,
						ToolName: tc.Name,
						Status:   agent.StatusCompleted,
					})
					ext.ToolMeta[callID] = ToolCallMeta{
						CallID:   callID,
						ToolName: tc.Name,
					}
				}
				tm.Activities.Set(acts)
			}
			s.turns[id] = tm
			s.turnOrd = append(s.turnOrd, id)
			lastAsst = tm
			lastExt = ext

		case "tool":
			if lastAsst == nil {
				continue
			}
			acts := append([]agent.ActivityItem(nil), lastAsst.Activities.Peek()...)
			matched := false
			for i := range acts {
				if e.ToolCallID != "" && acts[i].ID == e.ToolCallID {
					acts[i].Output = e.Content
					acts[i].Status = agent.StatusCompleted
					matched = true
					break
				}
			}
			if !matched && e.ToolName != "" {
				acts = append(acts, agent.ActivityItem{
					ID:       e.ToolCallID,
					ToolName: e.ToolName,
					Output:   e.Content,
					Status:   agent.StatusCompleted,
				})
			}
			lastAsst.Activities.Set(acts)
			if lastExt != nil {
				key := e.ToolCallID
				if key == "" {
					key = e.ToolName
				}
				meta := lastExt.ToolMeta[key]
				meta.CallID = e.ToolCallID
				meta.ToolName = e.ToolName
				meta.Output = e.Content
				lastExt.ToolMeta[key] = meta

				if lastExt.Artifacts != nil && strings.EqualFold(strings.TrimSpace(e.ToolName), "eval") && strings.TrimSpace(e.Content) != "" {
					if arts := extractMediaArtifactsFromEvent(control.HarnessEvent{
						ToolName:   e.ToolName,
						ToolOutput: e.Content,
					}); len(arts) > 0 {
						cur := append([]chatfence.MediaArtifact(nil), lastExt.Artifacts.Peek()...)
						seen := make(map[string]bool, len(cur))
						for _, a := range cur {
							k := a.Path
							if k == "" {
								k = a.RelPath
							}
							seen[k] = true
						}
						changed := false
						for _, a := range arts {
							k := a.Path
							if k == "" {
								k = a.RelPath
							}
							if k == "" || seen[k] {
								continue
							}
							seen[k] = true
							cur = append(cur, a)
							changed = true
						}
						if changed {
							lastExt.Artifacts.Set(cur)
						}
					}
				}
			}

		case "compaction":
			div := CompactionDivider{
				ID:                  e.ID,
				PreservedInvariants: append([]string(nil), e.Invariants...),
				Summary:             e.Content,
				Label:               e.Label,
				Timestamp:           time.Now(),
			}
			compactions = append(compactions, div)
			if lastExt != nil {
				cur := append([]CompactionDivider(nil), lastExt.Compactions.Peek()...)
				cur = append(cur, div)
				lastExt.Compactions.Set(cur)
			} else {
				id := "compaction-" + e.ID
				tm := agent.NewTurnModel(id, false, "")
				tm.Done.Set(true)
				tm.Status.Set(agent.StatusCompleted)
				ext := s.ensureTurnExtLocked(id)
				ext.EntryID = e.ID
				ext.Compactions.Set([]CompactionDivider{div})
				s.turns[id] = tm
				s.turnOrd = append(s.turnOrd, id)
			}

		case "branch":
			lbl := e.Label
			if lbl == "" {
				lbl = "分支"
			}
			branches = append(branches, BranchOption{EntryID: e.ID, Label: lbl})
		}
	}

	s.Compactions.Set(compactions)
	s.Branches.Set(branches)
	if len(branches) > 0 {
		s.ActiveBranch.Set(branches[len(branches)-1].Label)
	} else {
		s.ActiveBranch.Set("")
	}
	s.syncTurnsLocked()
}

// SwitchSessionReload loads persisted JSONL history for sessionID from vaultRoot
// into ChatStore.Turns and switches ActiveSessionID cleanly.
func (s *ChatStore) SwitchSessionReload(vaultRoot, sessionID string) error {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return fmt.Errorf("session id is required")
	}
	entries, err := asternous.LoadHistoryMessages(vaultRoot, sid)
	if err != nil {
		return err
	}
	s.SwitchSession(sid)
	s.LoadEntries(entries)
	return nil
}

// ClearTurns drops all turns (used on session switch / /clear).
func (s *ChatStore) ClearTurns() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.turns = make(map[string]*agent.TurnModel)
	s.turnExt = make(map[string]*TurnExt)
	s.turnOrd = nil
	s.sceneCards = make(map[string]*vizui.SceneCardState)
	s.draftCards = make(map[string]*DraftWidgetCardState)
	s.Compactions.Set(nil)
	s.LastError.Set(nil)
	s.syncTurnsLocked()
}
