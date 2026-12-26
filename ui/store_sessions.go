package ui

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/LLLin000/AsterCore/vizui"
	"github.com/LLLin000/AsterUI/agent"

	asternous "github.com/LLLin000/AsterNous"
	"github.com/LLLin000/AsterNous/pkg/control"
	"github.com/LLLin000/AsterNous/pkg/runtime"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

func (s *ChatStore) resetSessionEphemeraLocked() {
	maxSteps := s.Settings.Peek().MaxToolSteps
	s.Usage.Set(agent.UsageSnapshot{MaxToolSteps: maxSteps})
	if s.ActiveContextTokens != nil {
		s.ActiveContextTokens.Set(0)
	}
	if s.CacheWriteTokens != nil {
		s.CacheWriteTokens.Set(0)
	}
	s.Trace.Set(TraceSnapshot{})
	s.Compactions.Set(nil)
	s.setLastCompactionTurnID("")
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
	s.resetApprovalMeta()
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
	if s.ActiveSessionTitle != nil {
		s.ActiveSessionTitle.Set(title)
	}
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
	if s.ActiveSessionTitle != nil {
		resolvedTitle := ""
		for _, sm := range s.Sessions.Peek() {
			if sm.ID == sid && strings.TrimSpace(sm.Title) != "" {
				resolvedTitle = strings.TrimSpace(sm.Title)
				break
			}
		}
		s.ActiveSessionTitle.Set(resolvedTitle)
	}
	if prevID != sid {
		s.Input.Set(s.LoadSessionDraft(sid))
		s.ClearDraftRefs()
		s.ExitSubagentDrillDown()
	}
}

func parseApprovalDecisionInterruptID(content string) string {
	idx := strings.Index(content, "interrupt=")
	if idx < 0 {
		return ""
	}
	rest := content[idx+len("interrupt="):]
	if sp := strings.IndexAny(rest, " \t\r\n"); sp >= 0 {
		return strings.TrimSpace(rest[:sp])
	}
	return strings.TrimSpace(rest)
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
// decisions, usage/telemetry, active context anchor, branches, and compaction
// dividers from persisted JSONL SessionEntries returned by LoadHistoryMessages.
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
	lastAsstHadTools := false

	usage := agent.UsageSnapshot{MaxToolSteps: s.Settings.Peek().MaxToolSteps}
	cacheWriteTotal := 0
	activeCtxTokens := 0
	trace := TraceSnapshot{}

	applyUsageToTurn := func(ext *TurnExt, e tx.SessionEntry) {
		if e.Usage == nil {
			return
		}
		if e.Usage.InputTokens > 0 || e.Usage.OutputTokens > 0 || e.Usage.CostUSD > 0 || e.Usage.FirstTokenMs > 0 || e.Usage.DurationMs > 0 || e.Usage.CacheReadTokens > 0 || e.Usage.CacheWriteTokens > 0 || e.Usage.ContextTokens > 0 {
			tel := TurnTelemetry{
				ModelID:          e.Usage.ModelID,
				InputTokens:      e.Usage.InputTokens,
				OutputTokens:     e.Usage.OutputTokens,
				CacheReadTokens:  e.Usage.CacheReadTokens,
				CacheWriteTokens: e.Usage.CacheWriteTokens,
				ContextTokens:    e.Usage.ContextTokens,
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
			if ext.Telemetry != nil && (tel.InputTokens > 0 || tel.OutputTokens > 0 || tel.CostUSD > 0 || tel.DurationMs > 0 || tel.ModelID != "") {
				ext.Telemetry.Set(tel)
			}
			ext.usageRecorded = true
			usage.InputTokens += e.Usage.InputTokens
			usage.CachedTokens += e.Usage.CacheReadTokens
			usage.OutputTokens += e.Usage.OutputTokens
			usage.EstimatedCostUSD += e.Usage.CostUSD
			cacheWriteTotal += e.Usage.CacheWriteTokens
			// OMP session-stats anchor rule: only non-cancelled assistant turns after
			// the latest compaction act as the active context occupancy anchor.
			if !e.Cancelled {
				if e.Usage.ContextTokens > 0 {
					activeCtxTokens = e.Usage.ContextTokens
				} else if e.Usage.InputTokens+e.Usage.OutputTokens > 0 {
					activeCtxTokens = e.Usage.InputTokens + e.Usage.OutputTokens
				}
			}
		}
	}

	finalizeLastAsst := func() {
		if lastAsst != nil && lastExt != nil {
			promoteLastFoldedNarrationLocked(lastAsst, lastExt)
		}
	}

	for _, e := range entries {
		switch e.Kind {
		case "user":
			finalizeLastAsst()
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
			lastAsstHadTools = false
			if display != "" {
				s.lastPrompt = display
			}

		case "assistant":
			cleanText := runtime.StripSystemReminders(e.Content)
			// Merge multi-subturn continuation of the same assistant turn cleanly
			// (including post-tool cancelled continuations belonging to the same turn):
			// fold each tool-calling sub-turn's cleanText as a chronological narration
			// right before appending its own ToolCalls so reload matches live order
			// [narr1, tc1, narr2, tc2] identically.
			if lastAsst != nil && lastExt != nil && lastAsstHadTools {
				if e.Reasoning != "" {
					prevR := strings.TrimSpace(lastAsst.Thinking.Peek())
					if prevR != "" {
						lastAsst.Thinking.Set(prevR + "\n\n" + e.Reasoning)
					} else {
						lastAsst.Thinking.Set(e.Reasoning)
					}
				}
				setTurnEntryIDLocked(lastExt, e.ID)
				if strings.TrimSpace(e.DiffPreview) != "" {
					lastExt.TxDiff.Set(strings.TrimSpace(e.DiffPreview))
					if strings.TrimSpace(lastExt.TxSummary.Peek()) == "" {
						lastExt.TxSummary.Set("已写入变更")
					}
				}
				applyUsageToTurn(lastExt, e)
				if len(e.ToolCalls) > 0 {
					foldPreToolNarrationLocked(lastAsst, lastExt, cleanText)
					lastAsst.Text.Set("")
					acts := append([]agent.ActivityItem(nil), lastAsst.Activities.Peek()...)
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
						lastExt.ToolMeta[callID] = ToolCallMeta{
							CallID:   callID,
							ToolName: tc.Name,
						}
					}
					lastAsst.Activities.Set(acts)
					trace.ToolCalls += len(e.ToolCalls)
					usage.ToolSteps += len(e.ToolCalls)
					if e.Cancelled {
						lastAsst.Status.Set(agent.StatusCancelled)
						lastExt.Cancelled.Set(true)
						lastAsstHadTools = false
						finalizeLastAsst()
					} else {
						lastAsstHadTools = true
					}
				} else {
					lastAsst.Text.Set(cleanText)
					if e.Cancelled {
						lastAsst.Status.Set(agent.StatusCancelled)
						lastExt.Cancelled.Set(true)
					}
					lastAsstHadTools = false
					finalizeLastAsst()
				}
				continue
			}

			finalizeLastAsst()
			id := e.ID
			if id == "" {
				s.nextSeq++
				id = fmt.Sprintf("hist-a-%d", s.nextSeq)
			}
			initialText := cleanText
			if len(e.ToolCalls) > 0 {
				initialText = ""
			}
			tm := agent.NewTurnModel(id, false, initialText)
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
			applyUsageToTurn(ext, e)
			trace.TotalTurns++
			if len(e.ToolCalls) > 0 {
				foldPreToolNarrationLocked(tm, ext, cleanText)
				acts := append([]agent.ActivityItem(nil), tm.Activities.Peek()...)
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
			lastAsstHadTools = len(e.ToolCalls) > 0 && !e.Cancelled
			if !lastAsstHadTools {
				finalizeLastAsst()
			}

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
						if next, changed := mergeDeduplicatedMediaArtifacts(lastExt.Artifacts.Peek(), arts); changed {
							lastExt.Artifacts.Set(next)
						}
					}
				}
			}

		case "approval_decision":
			if intID := parseApprovalDecisionInterruptID(e.Content); intID != "" {
				s.MarkApprovalResolved(intID)
			}
			if echo, ok := parseApprovalDecisionAskUser(e); ok {
				if echo.InterruptID != "" {
					s.MarkApprovalResolved(echo.InterruptID)
				}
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

		case "confirmed_decision":
			// Persisted ask_user decision anchor for compaction; already echoed via approval_decision.

		case "compaction":
			finalizeLastAsst()
			lastAsstHadTools = false
			// Seed active context anchor at compaction boundary from summary estimate
			// (or persisted OutputTokens) so reloading at a compaction boundary drops
			// cleanly to real post-compaction occupancy instead of rebounding to scrollback.
			outToks := 0
			if e.Usage != nil {
				outToks = e.Usage.OutputTokens
			}
			activeCtxTokens = estimateCompactionTokens(e.Content, outToks)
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
				if lastAsst != nil {
					s.setLastCompactionTurnID(lastAsst.ID)
				}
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
				s.setLastCompactionTurnID(id)
			}

		case "branch":
			lbl := e.Label
			if lbl == "" {
				lbl = "分支"
			}
			branches = append(branches, BranchOption{EntryID: e.ID, Label: lbl})
		}
	}
	finalizeLastAsst()

	if usage.InputTokens > 0 {
		trace.CacheHitRate = usage.CacheHitRatio()
	}
	s.Usage.Set(usage)
	if s.ActiveContextTokens != nil {
		s.ActiveContextTokens.Set(activeCtxTokens)
	}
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

// SwitchSessionReload loads persisted JSONL history, session title metadata,
// and subagent summaries for sessionID from vaultRoot into ChatStore and
// switches ActiveSessionID cleanly.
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
	// Hydrate persisted session title from session_meta so the header immediately
	// displays the real session title on reload instead of "当前会话".
	if title, titleSrc, docID, merr := tx.ReadSessionMeta(vaultRoot, sid); merr == nil && strings.TrimSpace(title) != "" {
		cleanTitle := strings.TrimSpace(title)
		if s.ActiveSessionTitle != nil {
			s.ActiveSessionTitle.Set(cleanTitle)
		}
		cur := append([]SessionMeta(nil), s.Sessions.Peek()...)
		updated := false
		for i := range cur {
			if cur[i].ID == sid {
				cur[i].Title = cleanTitle
				if titleSrc != "" {
					cur[i].TitleSource = titleSrc
				}
				if docID != "" && cur[i].DocID == "" {
					cur[i].DocID = docID
				}
				updated = true
				break
			}
		}
		if !updated {
			cur = append([]SessionMeta{{
				ID:          sid,
				Title:       cleanTitle,
				TitleSource: titleSrc,
				DocID:       docID,
				UpdatedAt:   time.Now(),
			}}, cur...)
		}
		s.Sessions.Set(cur)
	}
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
