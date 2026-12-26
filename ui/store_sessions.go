package ui

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/LLLin000/AsterCore/vizui"
	"github.com/LLLin000/AsterCore/vizui/chatfence"
	"github.com/LLLin000/AsterUI/agent"

	asternous "github.com/LLLin000/AsterNous"
	"github.com/LLLin000/AsterNous/pkg/control"
	"github.com/LLLin000/AsterNous/pkg/runtime"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

func (s *ChatStore) resetSessionEphemeraLocked() {
	maxSteps := s.Settings.Peek().MaxToolSteps
	s.Usage.Set(agent.UsageSnapshot{MaxToolSteps: maxSteps})
	if s.CacheWriteTokens != nil {
		s.CacheWriteTokens.Set(0)
	}
	s.Trace.Set(TraceSnapshot{})
	s.Compactions.Set(nil)
	s.LastError.Set(nil)
	s.ErrorExpanded.Set(false)
	s.PendingSteerings.Set(nil)
	s.PendingFollowUps.Set(nil)
	s.GlobalStatus.Set("")
	if s.Subagents != nil {
		s.Subagents.Set(nil)
	}
	if s.ActiveSubagentID != nil {
		s.ActiveSubagentID.Set("")
	}
	if s.SubagentPanelExpanded != nil {
		s.SubagentPanelExpanded.Set(false)
	}
	if s.BranchLeaves != nil {
		s.BranchLeaves.Set(nil)
	}
	s.draftRefs = make(map[string]ReferenceCandidate)
	s.recordedUsageTurns = make(map[string]bool)
	s.syncDraftRefsLocked()
}

// NewSession adds a new session entry and switches ActiveSessionID to it.
func (s *ChatStore) NewSession(title, docID string) string {
	prevID := s.ActiveSessionID.Peek()
	prevDraft := s.Input.Peek()
	if prevID != "" {
		s.SaveSessionDraft(prevID, prevDraft)
	}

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
	s.ActiveBranch.Set("")
	s.Branches.Set(nil)
	s.Input.Set("")
	s.resetSessionEphemeraLocked()
	s.syncTurnsLocked()
	return id
}

// SwitchSession changes ActiveSessionID, preserving per-session composer drafts.
func (s *ChatStore) SwitchSession(id string) {
	sid := strings.TrimSpace(id)
	if sid == "" {
		return
	}
	prevID := s.ActiveSessionID.Peek()
	if prevID != "" && prevID != sid {
		s.SaveSessionDraft(prevID, s.Input.Peek())
	}
	s.ActiveSessionID.Set(sid)
	if prevID != sid {
		s.Input.Set(s.LoadSessionDraft(sid))
		s.ClearDraftRefs()
		s.ExitSubagentDrillDown()
	}
}

// parseApprovalDecisionAskUser parses a persisted approval_decision entry emitted
// by Session.RespondApprovalWithAnswer for ask_user prompts.
func parseApprovalDecisionAskUser(e tx.SessionEntry) (AskUserEcho, bool) {
	isAsk := strings.EqualFold(strings.TrimSpace(e.ToolName), "ask_user") ||
		strings.Contains(e.Content, "tool=ask_user")
	if !isAsk {
		return AskUserEcho{}, false
	}
	echo := AskUserEcho{}
	if e.Approved != nil && !*e.Approved {
		echo.Skipped = true
	} else if strings.Contains(e.Content, "approval=false") {
		echo.Skipped = true
	}
	if idx := strings.Index(e.Content, "interrupt="); idx >= 0 {
		rest := e.Content[idx+len("interrupt="):]
		if sp := strings.IndexAny(rest, " \t\n"); sp >= 0 {
			echo.InterruptID = rest[:sp]
		} else {
			echo.InterruptID = strings.TrimSpace(rest)
		}
	}
	if idx := strings.Index(e.Content, "answer="); idx >= 0 {
		rest := strings.TrimSpace(e.Content[idx+len("answer="):])
		if unq, err := strconv.Unquote(rest); err == nil {
			echo.Answer = unq
		} else if len(rest) >= 2 && rest[0] == '"' {
			// Handle quoted string followed by trailing fields if any.
			for end := 1; end < len(rest); end++ {
				if rest[end] == '"' && rest[end-1] != '\\' {
					if unq2, err2 := strconv.Unquote(rest[:end+1]); err2 == nil {
						echo.Answer = unq2
						break
					}
				}
			}
		} else {
			echo.Answer = rest
		}
	}
	return echo, true
}

// LoadEntries replaces ChatStore turns, tool metadata, diff previews, ask_user
// decisions, usage/telemetry, branches, and compaction dividers from persisted
// JSONL SessionEntries returned by LoadHistoryMessages.
func (s *ChatStore) LoadEntries(entries []tx.SessionEntry) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.turns = make(map[string]*agent.TurnModel)
	s.turnExt = make(map[string]*TurnExt)
	s.turnOrd = nil
	s.sceneCards = make(map[string]*vizui.SceneCardState)
	s.draftCards = make(map[string]*DraftWidgetCardState)
	s.resetSessionEphemeraLocked()

	var compactions []CompactionDivider
	var branches []BranchOption
	var lastAsst *agent.TurnModel
	var lastExt *TurnExt

	usage := agent.UsageSnapshot{MaxToolSteps: s.Settings.Peek().MaxToolSteps}
	cacheWriteTotal := 0
	trace := TraceSnapshot{}

	for _, e := range entries {
		switch e.Kind {
		case "user":
			id := e.ID
			if id == "" {
				s.nextSeq++
				id = fmt.Sprintf("hist-u-%d", s.nextSeq)
			}
			display := strings.TrimSpace(e.DisplayText)
			if display == "" {
				display = strings.TrimSpace(runtime.FormatDisplayTextWithRefs(e.Content))
			}
			if display == "" {
				display = strings.TrimSpace(runtime.StripSystemReminders(e.Content))
			}
			tm := agent.NewTurnModel(id, true, display)
			ext := s.ensureTurnExtLocked(id)
			setTurnEntryIDLocked(ext, e.ID)
			s.turns[id] = tm
			s.turnOrd = append(s.turnOrd, id)
			lastAsst = nil
			lastExt = nil
			if display != "" {
				s.lastPrompt = display
			}

		case "assistant":
			id := e.ID
			if id == "" {
				s.nextSeq++
				id = fmt.Sprintf("hist-a-%d", s.nextSeq)
			}
			cleanText := runtime.StripSystemReminders(e.Content)
			tm := agent.NewTurnModel(id, false, cleanText)
			tm.Done.Set(true)
			if e.Cancelled {
				tm.Status.Set(agent.StatusCancelled)
			} else {
				tm.Status.Set(agent.StatusCompleted)
			}
			tm.Expanded.Set(false)
			if e.Reasoning != "" {
				tm.Thinking.Set(e.Reasoning)
			}
			ext := s.ensureTurnExtLocked(id)
			setTurnEntryIDLocked(ext, e.ID)
			if e.Cancelled {
				ext.Cancelled.Set(true)
			}
			if strings.TrimSpace(e.DiffPreview) != "" {
				ext.TxDiff.Set(strings.TrimSpace(e.DiffPreview))
				if strings.TrimSpace(ext.TxSummary.Peek()) == "" {
					ext.TxSummary.Set("已写入变更")
				}
			}
			if e.Usage != nil {
				tel := TurnTelemetry{
					ModelID:          e.Usage.ModelID,
					InputTokens:      e.Usage.InputTokens,
					OutputTokens:     e.Usage.OutputTokens,
					CacheReadTokens:  e.Usage.CacheReadTokens,
					CacheWriteTokens: e.Usage.CacheWriteTokens,
					CostUSD:          e.Usage.CostUSD,
					FirstTokenMs:     e.Usage.FirstTokenMs,
					DurationMs:       e.Usage.DurationMs,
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
				ext.usageRecorded = true
				usage.InputTokens += e.Usage.InputTokens
				usage.CachedTokens += e.Usage.CacheReadTokens
				usage.OutputTokens += e.Usage.OutputTokens
				usage.EstimatedCostUSD += e.Usage.CostUSD
				cacheWriteTotal += e.Usage.CacheWriteTokens
			}
			trace.TotalTurns++
			if len(e.ToolCalls) > 0 {
				acts := make([]agent.ActivityItem, 0, len(e.ToolCalls))
				for _, tc := range e.ToolCalls {
					callID := tc.ID
					if callID == "" {
						callID = tc.Name
					}
					actLabel, actDetail := humanToolActionZH(tc.Name, tc.Arguments)
					acts = append(acts, agent.ActivityItem{
						ID:       callID,
						ToolName: tc.Name,
						Action:   actLabel,
						Detail:   actDetail,
						Status:   agent.StatusCompleted,
					})
					ext.ToolMeta[callID] = ToolCallMeta{
						CallID:   callID,
						ToolName: tc.Name,
					}
				}
				tm.Activities.Set(acts)
				trace.ToolCalls += len(e.ToolCalls)
				usage.ToolSteps += len(e.ToolCalls)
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
				trace.ToolCalls++
				usage.ToolSteps++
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
				if strings.TrimSpace(e.DiffPreview) != "" {
					meta.DiffPreview = strings.TrimSpace(e.DiffPreview)
					if lastExt.TxDiff != nil {
						prev := strings.TrimSpace(lastExt.TxDiff.Peek())
						if prev == "" {
							lastExt.TxDiff.Set(meta.DiffPreview)
						} else {
							lastExt.TxDiff.Set(prev + "\n\n" + meta.DiffPreview)
						}
					}
					if lastExt.TxSummary != nil && strings.TrimSpace(lastExt.TxSummary.Peek()) == "" {
						lastExt.TxSummary.Set("已写入变更")
					}
				}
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

		case "approval_decision":
			if echo, ok := parseApprovalDecisionAskUser(e); ok {
				targetExt := lastExt
				if targetExt == nil {
					for i := len(s.turnOrd) - 1; i >= 0; i-- {
						if cand := s.turns[s.turnOrd[i]]; cand != nil && !cand.Mine {
							targetExt = s.ensureTurnExtLocked(cand.ID)
							break
						}
					}
				}
				if targetExt != nil && targetExt.AskAnswers != nil {
					cur := append([]AskUserEcho(nil), targetExt.AskAnswers.Peek()...)
					cur = append(cur, echo)
					targetExt.AskAnswers.Set(cur)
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
				setTurnEntryIDLocked(ext, e.ID)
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

	if usage.InputTokens > 0 {
		trace.CacheHitRate = usage.CacheHitRatio()
	}
	s.Usage.Set(usage)
	if s.CacheWriteTokens != nil {
		s.CacheWriteTokens.Set(cacheWriteTotal)
	}
	s.Trace.Set(trace)
	s.Compactions.Set(compactions)
	s.Branches.Set(branches)
	if len(branches) > 0 {
		s.ActiveBranch.Set(branches[len(branches)-1].Label)
	} else {
		s.ActiveBranch.Set("")
	}
	s.syncTurnsLocked()
}

// SwitchSessionReload loads persisted JSONL history and subagent summaries for
// sessionID from vaultRoot into ChatStore and switches ActiveSessionID cleanly.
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
	if tree, terr := tx.OpenSessionTree(vaultRoot, sid); terr == nil && s.BranchLeaves != nil {
		s.BranchLeaves.Set(tree.ListLeaves())
	}
	if subs, serr := runtime.ListSubagentsForSession(vaultRoot, sid); serr == nil && len(subs) > 0 {
		s.HydrateSubagents(subs)
	}
	return nil
}

// ClearTurns drops all turns and resets session telemetry (used on session switch / /clear).
func (s *ChatStore) ClearTurns() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.turns = make(map[string]*agent.TurnModel)
	s.turnExt = make(map[string]*TurnExt)
	s.turnOrd = nil
	s.sceneCards = make(map[string]*vizui.SceneCardState)
	s.draftCards = make(map[string]*DraftWidgetCardState)
	s.ActiveBranch.Set("")
	s.Branches.Set(nil)
	s.resetSessionEphemeraLocked()
	s.syncTurnsLocked()
}
